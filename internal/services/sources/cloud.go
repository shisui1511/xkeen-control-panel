package sources

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
)

// CloudSubscriptionConfig — параметры динамического облачного профиля API v2
// (config_version: 2), хранимые внутри секции подписки src_<id> в state.json.
// Приватный ключ X25519 (44-символьный base64 от 32 байт) и ClientUUID
// сохраняются между обновлениями, чтобы при Refresh детерминированно
// восстанавливать public_key и подставлять $WIREGUARD_CLIENT_PRIVATE_KEY /
// $XRAY_CLIENT_UUID в полученный контейнер.
type CloudSubscriptionConfig struct {
	ServiceType         string         `json:"service_type,omitempty"`
	ServiceProtocol     string         `json:"service_protocol,omitempty"`
	UserCountryCode     string         `json:"user_country_code,omitempty"`
	ServerCountryCode   string         `json:"server_country_code,omitempty"`
	ServerCountryName   string         `json:"server_country_name,omitempty"`
	SubscriptionEndDate string         `json:"subscription_end_date,omitempty"`
	Name                string         `json:"name,omitempty"`
	AuthData            map[string]any `json:"auth_data,omitempty"`
	APIKey              string         `json:"api_key,omitempty"`
	PrivateKey          string         `json:"private_key,omitempty"`
	ClientUUID          string         `json:"client_uuid,omitempty"`
}

// cloudConfigFromAPI переносит параметры облачного профиля из распознанного
// контейнера vpn:// / .vpn в конфигурацию источника с глубокой копией AuthData.
func cloudConfigFromAPI(api *nodes.CloudAPIConfig) *CloudSubscriptionConfig {
	if api == nil {
		return nil
	}
	return &CloudSubscriptionConfig{
		ServiceType:         strings.TrimSpace(api.ServiceType),
		ServiceProtocol:     strings.TrimSpace(api.ServiceProtocol),
		UserCountryCode:     strings.TrimSpace(api.UserCountryCode),
		ServerCountryCode:   strings.TrimSpace(api.ServerCountryCode),
		ServerCountryName:   strings.TrimSpace(api.ServerCountryName),
		SubscriptionEndDate: strings.TrimSpace(api.SubscriptionEndDate),
		Name:                strings.TrimSpace(api.Name),
		AuthData:            deepCopyJSONMap(api.AuthData),
		APIKey:              strings.TrimSpace(api.APIKey),
	}
}

// cloneCloudConfig возвращает независимую копию конфигурации облачного профиля.
func cloneCloudConfig(cfg *CloudSubscriptionConfig) *CloudSubscriptionConfig {
	if cfg == nil {
		return nil
	}
	cp := *cfg
	cp.AuthData = deepCopyJSONMap(cfg.AuthData)
	return &cp
}

func deepCopyJSONMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		out := make(map[string]any, len(m))
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		out = make(map[string]any, len(m))
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// cloudConfigPrint возвращает канонический sha256-отпечаток облачной конфигурации
// для candidatePrint и metaFor. Пустая конфигурация даёт пустую строку.
func cloudConfigPrint(cfg *CloudSubscriptionConfig) string {
	if cfg == nil {
		return ""
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return hash(cfg.ServiceType, cfg.ServiceProtocol, cfg.ServerCountryCode, cfg.APIKey, cfg.PrivateKey, cfg.ClientUUID)
	}
	return hash(string(raw))
}

// sameCloudConfig сравнивает две конфигурации облачного профиля через
// канонический JSON (устойчиво к различию int/float64 в AuthData).
func sameCloudConfig(a, b *CloudSubscriptionConfig) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	ra, errA := json.Marshal(a)
	rb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	return bytes.Equal(ra, rb)
}

// subscriptionCloudKey формирует ключ обнаружения дубликатов подписки.
// Для обычных подписок совпадает с subscriptionKey(rawURL); для облачных
// профилей добавляет отпечаток параметров профиля без сгенерированных
// PrivateKey/ClientUUID, чтобы разные профили на одном шлюзе не склеивались,
// а повторный импорт того же профиля определялся как дубликат.
func subscriptionCloudKey(rawURL string, cloud *CloudSubscriptionConfig) string {
	base := subscriptionKey(rawURL)
	if cloud == nil {
		return base
	}
	id := struct {
		ServiceType       string         `json:"service_type,omitempty"`
		ServiceProtocol   string         `json:"service_protocol,omitempty"`
		UserCountryCode   string         `json:"user_country_code,omitempty"`
		ServerCountryCode string         `json:"server_country_code,omitempty"`
		ServerCountryName string         `json:"server_country_name,omitempty"`
		AuthData          map[string]any `json:"auth_data,omitempty"`
		APIKey            string         `json:"api_key,omitempty"`
	}{
		ServiceType:       cloud.ServiceType,
		ServiceProtocol:   cloud.ServiceProtocol,
		UserCountryCode:   cloud.UserCountryCode,
		ServerCountryCode: cloud.ServerCountryCode,
		ServerCountryName: cloud.ServerCountryName,
		AuthData:          cloud.AuthData,
		APIKey:            cloud.APIKey,
	}
	raw, err := json.Marshal(id)
	if err != nil {
		return base + "|cloud:" + hash(cloud.ServiceType, cloud.ServiceProtocol, cloud.ServerCountryCode, cloud.APIKey)
	}
	return base + "|cloud:" + hash(string(raw))
}

// ensureCloudKeys гарантирует наличие приватного ключа X25519 (и ClientUUID для
// VLESS) в cfg, вычисляет публичный ключ X25519 в base64.StdEncoding и возвращает
// карту подстановок переменных шаблона ($WIREGUARD_CLIENT_PRIVATE_KEY, $XRAY_CLIENT_UUID).
func ensureCloudKeys(r io.Reader, cfg *CloudSubscriptionConfig) (pubKey string, vars map[string]string, err error) {
	if cfg == nil {
		return "", nil, fmt.Errorf("%w: пустая облачная конфигурация", ErrInvalidInput)
	}
	if r == nil {
		r = rand.Reader
	}
	var priv *ecdh.PrivateKey
	if raw := strings.TrimSpace(cfg.PrivateKey); raw != "" {
		rawBytes, decErr := decodeX25519Key(raw)
		if decErr != nil {
			return "", nil, fmt.Errorf("%w: приватный ключ X25519: %v", ErrInvalidInput, decErr)
		}
		priv, err = ecdh.X25519().NewPrivateKey(rawBytes)
		if err != nil {
			return "", nil, fmt.Errorf("%w: приватный ключ X25519: %v", ErrInvalidInput, err)
		}
		norm := base64.StdEncoding.EncodeToString(priv.Bytes())
		if cfg.PrivateKey != norm {
			cfg.PrivateKey = norm
		}
	} else {
		priv, err = ecdh.X25519().GenerateKey(r)
		if err != nil {
			return "", nil, fmt.Errorf("sources: генерация ключа X25519: %w", err)
		}
		cfg.PrivateKey = base64.StdEncoding.EncodeToString(priv.Bytes())
	}
	pubKey = base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes())

	if strings.EqualFold(strings.TrimSpace(cfg.ServiceProtocol), "vless") && strings.TrimSpace(cfg.ClientUUID) == "" {
		var u [16]byte
		if _, err := io.ReadFull(r, u[:]); err != nil {
			return "", nil, fmt.Errorf("sources: случайность недоступна: %w", err)
		}
		u[6] = (u[6] & 0x0f) | 0x40
		u[8] = (u[8] & 0x3f) | 0x80
		cfg.ClientUUID = fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
	}

	vars = map[string]string{
		"$WIREGUARD_CLIENT_PRIVATE_KEY": cfg.PrivateKey,
	}
	if cfg.ClientUUID != "" {
		vars["$XRAY_CLIENT_UUID"] = cfg.ClientUUID
	}
	return pubKey, vars, nil
}

func decodeX25519Key(s string) ([]byte, error) {
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding,
	} {
		b, err := enc.DecodeString(s)
		if err == nil && len(b) == 32 {
			return b, nil
		}
	}
	return nil, errors.New("ожидается 32-байтовый ключ в base64")
}

// ensureCloudKeys вызывает чистую ensureCloudKeys под randMu, сериализуя чтение
// из s.d.Rand при параллельном предпросмотре нескольких URL.
func (s *Service) ensureCloudKeys(cfg *CloudSubscriptionConfig) (string, map[string]string, error) {
	randMu.Lock()
	defer randMu.Unlock()
	return ensureCloudKeys(s.d.Rand, cfg)
}

func parseCloudTargetURL(target string) (*url.URL, *nodes.SourceError) {
	u, err := url.Parse(strings.TrimSpace(target))
	if err != nil || u.Hostname() == "" || !strings.EqualFold(u.Scheme, "https") {
		return nil, nodes.NewError(nodes.CodeInvalidURL)
	}
	if u.Path == "" || strings.HasSuffix(u.Path, "/") {
		trimmed := strings.TrimRight(u.Path, "/")
		if strings.HasSuffix(trimmed, "/v1/config") {
			u.Path = trimmed
		} else {
			u.Path = trimmed + "/v1/config"
		}
		u.RawPath = ""
	}
	return u, nil
}

func buildCloudRequestPayload(cfg CloudSubscriptionConfig, pubKey string) map[string]any {
	payload := map[string]any{
		"os_version": "Linux",
	}
	for _, kv := range [][2]string{
		{"service_type", cfg.ServiceType},
		{"service_protocol", cfg.ServiceProtocol},
		{"user_country_code", cfg.UserCountryCode},
		{"server_country_code", cfg.ServerCountryCode},
		{"public_key", pubKey},
		{"api_key", cfg.APIKey},
	} {
		if kv[1] != "" {
			payload[kv[0]] = kv[1]
		}
	}
	if len(cfg.AuthData) > 0 {
		if raw, ok := cfg.AuthData["raw"].(string); ok && len(cfg.AuthData) == 1 {
			payload["auth_data"] = raw
		} else {
			payload["auth_data"] = cfg.AuthData
		}
	}
	return payload
}

// newCloudRequest собирает защищённый HTTPS POST-запрос к шлюзу API v2.
// Разрешается только схема https:// с непустым хостом; при пустом пути или пути
// на «/» добавляется сегмент /v1/config. Тело формируется строго через json.Marshal.
func newCloudRequest(ctx context.Context, target string, cfg CloudSubscriptionConfig, pubKey string) (*http.Request, *url.URL, *nodes.SourceError) {
	u, serr := parseCloudTargetURL(target)
	if serr != nil {
		return nil, nil, serr
	}
	body, err := json.Marshal(buildCloudRequestPayload(cfg, pubKey))
	if err != nil {
		return nil, nil, nodes.NewError(nodes.CodeInvalidURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, nil, nodes.NewError(nodes.CodeInvalidURL)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	return req, u, nil
}

// cloudHTTPClient возвращает поверхностную копию клиента с запретом следования
// за HTTP-редиректами (http.ErrUseLastResponse), чтобы при ответах 301/302/307/308
// POST-тело с auth_data/api_key/public_key никогда не ретранслировалось на
// открытый http:// или сторонний домен.
func cloudHTTPClient(base *http.Client) *http.Client {
	if base == nil {
		base = &http.Client{}
	}
	c := *base
	c.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &c
}

// maxCloudFetchBody — предел сырого ответа облачного шлюза API v2 (4 МиБ):
// вмещает base64-кодированный контейнер до maxDiagBody (2 МиБ) и JSON-конверт,
// защищая роутеры MIPSLE 128 МБ от OOM при json.Unmarshal.
const maxCloudFetchBody = 4 << 20

// fetchCloudRaw выполняет один HTTPS POST-запрос к шлюзу API v2 через SafeHTTPClient
// с защитой от SSRF, запретом редиректов и ограничением тела maxCloudFetchBody. Тело
// читается для любых статусов ответа (включая 402 и 422), чтобы классифицировать
// CAPTCHA и истечение.
func (s *Service) fetchCloudRaw(ctx context.Context, target string, cfg CloudSubscriptionConfig, pubKey string) fetchResult {
	timeout := s.d.FetchTimeout
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var ts traceState
	req, u, serr := newCloudRequest(httptrace.WithClientTrace(ctx, ts.trace()), target, cfg, pubKey)
	if serr != nil {
		return fetchResult{Err: serr, Secrets: cloudConfigSecrets(cfg)}
	}
	secrets := append(urlSecrets(u), cloudConfigSecrets(cfg)...)
	client := cloudHTTPClient(s.d.Client(timeout))
	defer client.CloseIdleConnections()

	resp, err := client.Do(req)
	if err != nil {
		connected, dnsOK := ts.snapshot(u.Hostname())
		return fetchResult{Err: classifyTransportErr(err, u, connected, dnsOK), Secrets: secrets}
	}
	defer resp.Body.Close()

	res := fetchResult{Header: resp.Header, Status: resp.StatusCode, Secrets: secrets}
	body, rerr := readBody(resp.Body, maxCloudFetchBody)
	if rerr != nil {
		res.Err = rerr
		return res
	}
	res.Body = body
	return res
}

func isCloudHTMLResponse(status int, header http.Header, body []byte) bool {
	if status < 200 || status >= 300 {
		return false
	}
	ct := strings.ToLower(header.Get("Content-Type"))
	if strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml+xml") {
		return true
	}
	head := strings.ToLower(strings.TrimSpace(string(body[:min(len(body), 512)])))
	if strings.HasPrefix(head, "<!doctype html") || strings.HasPrefix(head, "<html") {
		return true
	}
	for _, p := range htmlPrefixes {
		if strings.HasPrefix(head, p) {
			return true
		}
	}
	return false
}

func parseCloudJSONEnvelope(trimmed []byte) (map[string]any, *nodes.SourceError) {
	if len(trimmed) > maxCloudFetchBody {
		return nil, nodes.NewError(nodes.CodeTooLarge, "unit", "bytes", "limit", strconv.Itoa(maxCloudFetchBody))
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, nil
	}
	if !nodes.WithinJSONDepth(trimmed, maxDiagJSONDepth) {
		return nil, nodes.NewError(nodes.CodeJSONError)
	}
	var doc map[string]any
	_ = json.Unmarshal(trimmed, &doc)
	return doc, nil
}

func classifyCloudStatus(status int, doc map[string]any, cfg CloudSubscriptionConfig, now time.Time) *nodes.SourceError {
	effStatus := status
	if doc != nil {
		if js := cloudJSONInt(doc["http_status"]); js >= 100 && js < 600 && (effStatus < 400 || js >= 400) {
			effStatus = js
		}
	}
	if effStatus == http.StatusPaymentRequired && isCloudCaptcha(doc) {
		e := nodes.NewError(nodes.CodeCaptchaRequired)
		e.HTTPStatus = effStatus
		return e
	}
	if effStatus == http.StatusUnprocessableEntity && isCloudExpired(doc) {
		e := nodes.NewError(nodes.CodeExpired, "date", cloudExpiredDate(doc, cfg, now))
		e.HTTPStatus = effStatus
		return e
	}
	return classifyStatus(effStatus)
}

func extractCloudRawConfig(doc map[string]any, trimmed []byte) (string, *nodes.SourceError) {
	if len(trimmed) == 0 {
		return "", nodes.NewError(nodes.CodeEmptyResponse)
	}
	if doc == nil {
		if len(trimmed) >= 6 && strings.EqualFold(string(trimmed[:6]), "vpn://") {
			return string(trimmed), nil
		}
		return "", nodes.NewError(nodes.CodeUnrecognized)
	}
	switch v := doc["config"].(type) {
	case string:
		raw := strings.TrimSpace(v)
		if raw == "" {
			return "", nodes.NewError(nodes.CodeEmptyResponse)
		}
		return raw, nil
	case map[string]any:
		formatted, ok := nodes.FormatJSONLimited(v, maxDiagBody)
		if !ok {
			return "", nodes.NewError(nodes.CodeTooLarge, "unit", "bytes", "limit", strconv.Itoa(maxDiagBody))
		}
		return formatted, nil
	default:
		if doc["containers"] != nil {
			return string(trimmed), nil
		}
		if len(doc) == 0 {
			return "", nodes.NewError(nodes.CodeEmptyResponse)
		}
		return "", nodes.NewError(nodes.CodeUnrecognized)
	}
}

func buildCloudParsedOutcome(res nodes.ParseResult) (parsed, *nodes.SourceError) {
	working, stubs := nodes.SplitStubs(res.Nodes)
	out := parsed{
		Format:  res.Format,
		Working: working,
		Total:   len(res.Nodes),
		Stubs:   stubs,
		Skipped: len(res.Skipped),
		Result:  res,
	}
	if len(working) > 0 {
		return out, nil
	}
	switch {
	case stubs > 0:
		return out, nodes.NewError(nodes.CodeAllStubs)
	case len(res.Skipped) > 0:
		return out, skippedSourceError(res.Skipped[0])
	default:
		return out, nodes.NewError(nodes.CodeEmptyResponse)
	}
}

// evaluateCloudResponse разбирает ответ облачного шлюза API v2: классифицирует
// HTTP-статус и вложенный JSON http_status (402 CAPTCHA, 422 истекшая подписка
// с датой YYYY-MM-DD, 401/403 auth, 5xx), распаковывает поле config через
// nodes.ParseVPNWithVars с подстановкой приватного ключа и собирает Meta.
// Чистая функция: сеть и диск не трогает.
func evaluateCloudResponse(
	status int,
	header http.Header,
	body []byte,
	cfg CloudSubscriptionConfig,
	vars map[string]string,
	now time.Time,
) (parsed, Meta, *nodes.SourceError) {
	if isCloudHTMLResponse(status, header, body) {
		return parsed{}, Meta{}, nodes.NewError(nodes.CodeHTMLResponse)
	}

	trimmed := bytes.TrimSpace(body)
	doc, serr := parseCloudJSONEnvelope(trimmed)
	if serr != nil {
		return parsed{}, Meta{}, serr
	}
	if serr := classifyCloudStatus(status, doc, cfg, now); serr != nil {
		return parsed{}, Meta{}, serr
	}
	rawConfig, serr := extractCloudRawConfig(doc, trimmed)
	if serr != nil {
		return parsed{}, Meta{}, serr
	}

	res, nestedCloud, _, err := nodes.ParseVPNWithVars(rawConfig, maxDiagBody, vars)
	if err != nil {
		var se *nodes.SourceError
		if errors.As(err, &se) && se != nil {
			return parsed{Format: "vpn", Result: res}, Meta{}, se
		}
		return parsed{Format: "vpn", Result: res}, Meta{}, nodes.NewError(nodes.CodeUnrecognized)
	}
	if nestedCloud != nil && len(res.Nodes) == 0 {
		return parsed{Format: "vpn", Result: res}, Meta{}, nodes.NewError(nodes.CodeVPNCloudActivationRequired)
	}

	out, serr := buildCloudParsedOutcome(res)
	if serr != nil {
		return out, Meta{}, serr
	}
	return out, buildCloudMeta(header, doc, out.Working, cfg, now), nil
}

// fetchCloudAll выполняет ровно один HTTP POST к облачному шлюзу API v2 и
// раскладывает разобранный набор узлов по всем запрошенным ядрам, чтобы не
// расходовать двойную квоту issued_configs при наличии Xray и Mihomo.
func (s *Service) fetchCloudAll(ctx context.Context, target string, cfg *CloudSubscriptionConfig, kernels []string) (map[string]*kernelOutcome, error) {
	out := make(map[string]*kernelOutcome, len(kernels))
	if len(kernels) == 0 {
		return out, nil
	}
	pubKey, vars, err := s.ensureCloudKeys(cfg)
	if err != nil {
		return nil, err
	}
	fr := s.fetchCloudRaw(ctx, target, *cfg, pubKey)
	now := s.d.Now()
	if fr.Err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		meta := parseMeta(fr.Header, now)
		for _, k := range kernels {
			out[k] = &kernelOutcome{Header: fr.Header, Meta: meta, Err: fr.Err, fetch: fr}
		}
		return out, nil
	}
	p, meta, serr := evaluateCloudResponse(fr.Status, fr.Header, fr.Body, *cfg, vars, now)
	if serr != nil {
		for _, k := range kernels {
			out[k] = &kernelOutcome{
				Header:  fr.Header,
				Meta:    meta,
				Err:     serr,
				Stubs:   p.Stubs,
				Skipped: p.Skipped,
				fetch:   fr,
				report:  p.Result,
			}
		}
		return out, nil
	}
	// Снимок пишется на диск один раз, а каждое ядро получает собственное удержание
	// и независимую копию Ref, чтобы free() каждого kernelOutcome корректно
	// уменьшал счётчик inflight.
	blobHash, baseRelease, err := s.blobs.putHeld(p.Working)
	if err != nil {
		return nil, err
	}
	usable := usableCount(p.Working)
	for i, k := range kernels {
		rel := baseRelease
		if i > 0 {
			rel = s.blobs.hold(blobHash)
		}
		out[k] = &kernelOutcome{
			Ref: &Ref{
				Hash:      blobHash,
				FetchedAt: now,
				Format:    p.Format,
				Total:     p.Total,
				Usable:    usable,
				Stubs:     p.Stubs,
				Skipped:   p.Skipped,
			},
			Header:  fr.Header,
			Meta:    meta,
			Stubs:   p.Stubs,
			Skipped: p.Skipped,
			Nodes:   p.Working,
			fetch:   fr,
			report:  p.Result,
			release: rel,
		}
	}
	return out, nil
}

// cloudFallbackName возвращает отображаемое имя облачного профиля из названия
// и локации, когда ответ шлюза не пришёл или не содержит имени.
func cloudFallbackName(cfg *CloudSubscriptionConfig) string {
	if cfg == nil {
		return ""
	}
	return cleanText(formatCloudTitle(cfg.Name, cfg.ServerCountryName, cfg.ServerCountryCode), maxTitleRunes, false)
}

func buildCloudMeta(header http.Header, doc map[string]any, working []nodes.Node, cfg CloudSubscriptionConfig, now time.Time) Meta {
	m := parseMeta(header, now)
	m.UpdatedAt = now
	if m.Title == "" {
		baseName := firstNonEmpty(
			cloudJSONStr(doc, "name"),
			cloudJSONStr(doc, "description"),
			cfg.Name,
		)
		countryName := firstNonEmpty(
			cloudJSONStr(doc, "server_country_name"),
			cloudJSONStr(doc, "country_name"),
			cloudNodeCountryName(working),
			cfg.ServerCountryName,
		)
		countryCode := firstNonEmpty(
			cloudJSONStr(doc, "server_country_code"),
			cloudJSONStr(doc, "country_code"),
			cloudNodeCountryCode(working),
			cfg.ServerCountryCode,
		)
		m.Title = cleanText(formatCloudTitle(baseName, countryName, countryCode), maxTitleRunes, false)
	}
	if m.Expire == 0 {
		rawDate := firstNonEmpty(
			extractCloudEndDate(doc),
			cloudNodeEndDate(working),
			cfg.SubscriptionEndDate,
		)
		if exp := parseCloudExpire(rawDate); exp > 0 {
			m.Expire = exp
		}
	}
	return m
}

func formatCloudTitle(base, countryName, countryCode string) string {
	base = strings.TrimSpace(base)
	loc := firstNonEmpty(strings.TrimSpace(countryName), strings.TrimSpace(countryCode))
	if loc == "" {
		return base
	}
	if base == "" {
		return loc
	}
	lowerBase := strings.ToLower(base)
	if countryName != "" && strings.Contains(lowerBase, strings.ToLower(strings.TrimSpace(countryName))) {
		return base
	}
	if countryCode != "" && strings.Contains(lowerBase, strings.ToLower(strings.TrimSpace(countryCode))) {
		return base
	}
	return base + " (" + loc + ")"
}

func cloudNodeCountryName(working []nodes.Node) string {
	for _, n := range working {
		if n.Cloud != nil && strings.TrimSpace(n.Cloud.CountryName) != "" {
			return strings.TrimSpace(n.Cloud.CountryName)
		}
	}
	return ""
}

func cloudNodeCountryCode(working []nodes.Node) string {
	for _, n := range working {
		if n.Cloud != nil && strings.TrimSpace(n.Cloud.CountryCode) != "" {
			return strings.TrimSpace(n.Cloud.CountryCode)
		}
	}
	return ""
}

func cloudNodeEndDate(working []nodes.Node) string {
	for _, n := range working {
		if n.Cloud != nil && strings.TrimSpace(n.Cloud.SubscriptionEndDate) != "" {
			return strings.TrimSpace(n.Cloud.SubscriptionEndDate)
		}
	}
	return ""
}

func isCloudCaptcha(doc map[string]any) bool {
	if doc == nil {
		return false
	}
	for _, m := range cloudNestedMaps(doc) {
		if hasNonEmptyField(m, "captcha_id") || hasNonEmptyField(m, "captcha_image") || hasTruthyOrNonEmptyField(m, "refresh_captcha") {
			return true
		}
		if strings.EqualFold(strings.TrimSpace(cloudStrVal(m["error_code"])), "rate_limit_exceeded") {
			return true
		}
	}
	return false
}

func isCloudExpired(doc map[string]any) bool {
	if doc == nil {
		return false
	}
	for _, m := range cloudNestedMaps(doc) {
		if cloudBool(m["subscription_expired_by_server"]) || cloudBool(m["subscription_expired"]) {
			return true
		}
		ec := strings.ToLower(strings.TrimSpace(cloudStrVal(m["error_code"])))
		if ec == "expired" || ec == "subscription_expired" || strings.Contains(ec, "expired") {
			return true
		}
		if sub, ok := m["subscription"].(map[string]any); ok {
			if strings.EqualFold(strings.TrimSpace(cloudStrVal(sub["status"])), "expired") {
				return true
			}
			if cloudBool(sub["expired"]) {
				return true
			}
		}
	}
	return false
}

func cloudExpiredDate(doc map[string]any, cfg CloudSubscriptionConfig, now time.Time) string {
	for _, raw := range []string{extractCloudEndDate(doc), cfg.SubscriptionEndDate} {
		if d := formatCloudDateYYYYMMDD(raw); d != "" {
			return d
		}
	}
	if now.IsZero() {
		now = time.Now()
	}
	return now.UTC().Format("2006-01-02")
}

func extractCloudEndDate(doc map[string]any) string {
	if doc == nil {
		return ""
	}
	for _, m := range cloudNestedMaps(doc) {
		if sub, ok := m["subscription"].(map[string]any); ok {
			if s := firstNonEmpty(cloudStrVal(sub["end_date"]), cloudStrVal(sub["subscription_end_date"]), cloudStrVal(sub["expire_date"])); s != "" {
				return s
			}
		}
		if s := firstNonEmpty(cloudStrVal(m["subscription_end_date"]), cloudStrVal(m["end_date"]), cloudStrVal(m["expired_at"]), cloudStrVal(m["expire_date"])); s != "" {
			return s
		}
	}
	return ""
}

func parseCloudExpire(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if unix, err := strconv.ParseInt(raw, 10, 64); err == nil && unix > 0 {
		return unix
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC().Unix()
		}
	}
	return 0
}

func formatCloudDateYYYYMMDD(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if ts := parseCloudExpire(raw); ts > 0 {
		return time.Unix(ts, 0).UTC().Format("2006-01-02")
	}
	if len(raw) >= 10 {
		if t, err := time.Parse("2006-01-02", raw[:10]); err == nil {
			return t.UTC().Format("2006-01-02")
		}
	}
	return ""
}

func cloudNestedMaps(doc map[string]any) []map[string]any {
	out := []map[string]any{doc}
	for _, key := range []string{"api_config", "data", "error", "subscription"} {
		if sub, ok := doc[key].(map[string]any); ok {
			out = append(out, sub)
		}
	}
	return out
}

func cloudJSONStr(doc map[string]any, key string) string {
	if doc == nil {
		return ""
	}
	for _, m := range cloudNestedMaps(doc) {
		if s := strings.TrimSpace(cloudStrVal(m[key])); s != "" {
			return s
		}
	}
	return ""
}

func cloudStrVal(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case json.Number:
		return x.String()
	}
	return ""
}

func cloudJSONInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	}
	return 0
}

func cloudBool(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.EqualFold(strings.TrimSpace(x), "true") || strings.TrimSpace(x) == "1"
	case float64:
		return x != 0
	}
	return false
}

func hasNonEmptyField(m map[string]any, key string) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x) != ""
	default:
		return true
	}
}

func hasTruthyOrNonEmptyField(m map[string]any, key string) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.TrimSpace(x) != ""
	default:
		return true
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// cloudConfigSecrets собирает все секретные значения облачной конфигурации
// (AuthData любой вложенности, APIKey, PrivateKey, ClientUUID) для маскирования
// в диагностике и причинах отказов.
func cloudConfigSecrets(cfg CloudSubscriptionConfig) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	add(cfg.PrivateKey)
	add(cfg.ClientUUID)
	add(cfg.APIKey)
	collectAnyStrings(cfg.AuthData, 0, add)
	return out
}

func collectAnyStrings(v any, depth int, add func(string)) {
	if depth > 64 || v == nil {
		return
	}
	switch x := v.(type) {
	case string:
		add(x)
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			collectAnyStrings(x[k], depth+1, add)
		}
	case []any:
		for _, item := range x {
			collectAnyStrings(item, depth+1, add)
		}
	}
}
