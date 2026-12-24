package sources

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// maxDiagBody — предел тела ответа в файле диагностики (2 МиБ).
const maxDiagBody = 2 << 20

// diagHeader — заголовок ответа провайдера.
type diagHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// diagReport — отчёт о разборе ответа: сколько узлов разобрано, сколько из них
// уникальных и схлопнутых дублей, сколько заглушек и какие прокси пропущены с
// причинами. Скрытых пропусков нет.
type diagReport struct {
	Parsed    int             `json:"parsed"`
	Unique    int             `json:"unique"`
	Collapsed int             `json:"collapsed"`
	Stubs     int             `json:"stubs"`
	Skipped   []nodes.Skipped `json:"skipped"`
}

// diagRecord — диагностика одного запроса подписки под одно ядро (D-07). Хранится
// в <data_dir>/config_layer/diag/<id источника>.<ядро>.json (0600) уже
// замаскированной (D-33, D-34); читает её 145-10 и отдаёт интерфейсу как есть.
type diagRecord struct {
	Kernel     string       `json:"kernel"`
	FetchedAt  time.Time    `json:"fetched_at"`
	HTTPStatus int          `json:"http_status"`
	Headers    []diagHeader `json:"headers"`
	Body       string       `json:"body"`
	Truncated  bool         `json:"truncated"`
	Report     diagReport   `json:"report"`
}

// sensitiveHeaders — заголовки, значения которых не записываются вовсе.
var sensitiveHeaders = map[string]bool{
	"authorization":       true,
	"cookie":              true,
	"set-cookie":          true,
	"proxy-authorization": true,
}

// diagPath — путь файла диагностики. id и ядро проверяются до построения пути:
// из них строится имя файла. Ядро в имя попадает константой, не строкой запроса.
func (b blobStore) diagPath(id, kernel string) (string, bool) {
	var k string
	switch kernel {
	case kernelXray:
		k = kernelXray
	case kernelMihomo:
		k = kernelMihomo
	default:
		return "", false
	}
	if !idRE.MatchString(id) || id == MySourceID {
		return "", false
	}
	return filepath.Join(b.diagDir, id+"."+k+".json"), true
}

// writeDiag записывает диагностику запроса подписки под ядро: заголовки, тело до
// 2 МиБ и отчёт разбора. Всё маскируется до записи: секреты всех узлов ответа и
// адреса запроса заменяются на маску, адреса http(s) сокращаются до домена,
// значения Authorization, Cookie, Set-Cookie и Proxy-Authorization не хранятся.
// Каталог создаётся при первой записи (0700), файл — 0600. Сбой записи только
// в журнал: диагностика не должна ронять обновление.
func (s *Service) writeDiag(id, kernel string, fr fetchResult, pr nodes.ParseResult) {
	path, ok := s.blobs.diagPath(id, kernel)
	if !ok {
		return
	}
	secrets := append([]string(nil), fr.Secrets...)
	secrets = append(secrets, pr.SkippedSecrets...)
	stubs := 0
	for _, n := range pr.Nodes {
		secrets = append(secrets, nodes.Secrets(n)...)
		if nodes.IsStub(n) {
			stubs++
		}
	}

	deduped := nodes.CollapseDuplicates(pr.Nodes)
	unique := len(deduped)
	collapsed := len(pr.Nodes) - unique

	rec := diagRecord{
		Kernel:     kernel,
		FetchedAt:  s.d.Now(),
		HTTPStatus: fr.Status,
		Headers:    maskHeaders(fr.Header, secrets),
		Report: diagReport{
			Parsed:    len(pr.Nodes),
			Unique:    unique,
			Collapsed: collapsed,
			Stubs:     stubs,
			Skipped:   maskSkipped(pr.Skipped, secrets),
		},
	}
	body := string(fr.Body)
	if expanded, extraSecrets, ok := expandDiagVPNBody(fr.Body, pr.Format); ok {
		// Контейнеры vpn:// (включая поле "config": "vpn://..." в ответе облачного
		// шлюза) раскрываются в читаемый JSON до маскирования, чтобы на диск
		// попадала диагностируемая структура без сырых токенов и ключей.
		body = expanded
		secrets = append(secrets, extraSecrets...)
	} else if pr.Format == "base64" {
		// Тело в base64 прячет учётные данные узлов от маскирования: хранится
		// расшифрованный текст, уже замаскированный.
		if dec, ok := decodeBase64Body(fr.Body); ok {
			body = dec
		}
	}
	// Усечение до маскирования ограничивает его стоимость на слабом роутере; срез
	// идёт по границе строки, чтобы секрет не оказался разрезанным. После маскирования
	// предел проверяется ещё раз: замены могут удлинить текст.
	body, cut := capLines(body, maxDiagBody)
	masked, cutMasked := capText(nodes.MaskText(body, secrets), maxDiagBody)
	rec.Body, rec.Truncated = masked, cut || cutMasked

	data, err := json.Marshal(rec)
	if err != nil {
		log.Printf("[sources] диагностика источника %q не сериализована", utils.SanitizeLogInput(id))
		return
	}
	if err := os.MkdirAll(s.blobs.diagDir, 0o700); err != nil {
		log.Printf("[sources] каталог диагностики не создан")
		return
	}
	if err := utils.AtomicWriteFile(path, data, 0o600); err != nil {
		log.Printf("[sources] диагностика источника %q не записана", utils.SanitizeLogInput(id))
	}
}

// maskHeaders — заголовки ответа в стабильном порядке; значения чувствительных
// заголовков заменены на «…», остальные замаскированы.
func maskHeaders(h http.Header, secrets []string) []diagHeader {
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]diagHeader, 0, len(names))
	for _, name := range names {
		if sensitiveHeaders[strings.ToLower(name)] {
			out = append(out, diagHeader{Name: name, Value: "…"})
			continue
		}
		out = append(out, diagHeader{Name: name, Value: nodes.MaskText(strings.Join(h[name], ", "), secrets)})
	}
	return out
}

// maskSkipped возвращает копию пропусков с замаскированными текстами; срез не nil.
func maskSkipped(list []nodes.Skipped, secrets []string) []nodes.Skipped {
	out := make([]nodes.Skipped, 0, len(list))
	for _, sk := range list {
		sk.Name = nodes.MaskText(sk.Name, secrets)
		sk.Fragment = nodes.MaskText(sk.Fragment, secrets)
		if len(sk.Params) > 0 {
			params := make(map[string]string, len(sk.Params))
			for k, v := range sk.Params {
				params[k] = nodes.MaskText(v, secrets)
			}
			sk.Params = params
		}
		out = append(out, sk)
	}
	return out
}

// capText обрезает текст до limit байт по границе символа; второе значение —
// текст был усечён.
func capText(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut], true
}

// capLines обрезает текст до limit байт по границе строки (если перевод строки
// есть в последних 4 КиБ), иначе по границе символа.
func capLines(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, false
	}
	head, _ := capText(text, limit)
	if i := strings.LastIndexByte(head, '\n'); i >= 0 && len(head)-i <= 4096 {
		return head[:i], true
	}
	return head, true
}

// decodeBase64Body расшифровывает тело подписки в base64 (алфавиты Std и URL, с
// выравниванием и без, возможны переносы строк).
func decodeBase64Body(body []byte) (string, bool) {
	compact := strings.Join(strings.Fields(string(body)), "")
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if raw, err := enc.DecodeString(compact); err == nil {
			return string(raw), true
		}
	}
	return "", false
}

// maxDiagJSONDepth — предел вложенности JSON в диагностике (защита от OOM на
// патологических глубоко вложенных массивах/объектах).
const maxDiagJSONDepth = 64

func formatDiagRedactedDoc(doc map[string]any, extra []string) (string, []string, bool) {
	if pretty, ok := nodes.FormatJSONLimited(doc, maxDiagBody); ok {
		return pretty, extra, true
	}
	return `{"config":"vpn://[REDACTED]"}`, extra, true
}

func expandDiagVPNJSONEnvelope(trimmed, format string) (string, []string, bool) {
	if len(trimmed) > maxDiagBody || !nodes.WithinJSONDepth([]byte(trimmed), maxDiagJSONDepth) {
		if format == "vpn" || looksLikeCloudConfigEnvelope(trimmed) {
			return `{"config":"vpn://[REDACTED]"}`, nil, true
		}
		return "", nil, false
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(trimmed), &doc); err != nil || doc == nil {
		return "", nil, false
	}
	cfgStr, ok := doc["config"].(string)
	if !ok {
		return "", nil, false
	}
	cs := strings.TrimSpace(cfgStr)
	if cs == "" || (!hasVPNPrefix(cs) && strings.HasPrefix(cs, "{")) {
		return "", nil, false
	}
	unpacked, serr := nodes.UnpackVPNPayload(cs, maxDiagBody)
	if serr != nil || !nodes.WithinJSONDepth(unpacked, maxDiagJSONDepth) {
		doc["config"] = "vpn://[REDACTED]"
		return formatDiagRedactedDoc(doc, collectDiagJSONSecrets(doc))
	}
	var inner any
	if err := json.Unmarshal(unpacked, &inner); err != nil {
		// Распакованное поле не является валидным JSON: не оставляем сырую
		// строку внутри doc["config"] (чтобы избежать двойного экранирования
		// секретов), а закрываем контейнер fail-closed.
		doc["config"] = "vpn://[REDACTED]"
		extra := append(collectDiagJSONSecrets(doc), collectDiagTextSecrets(string(unpacked))...)
		return formatDiagRedactedDoc(doc, extra)
	}
	// Собираем секреты внешнего doc и вложенного inner раздельно с depth=0,
	// чтобы суммарная глубина > maxDiagJSONDepth после объединения не скрывала
	// вложенные учётные данные.
	doc["config"] = nil
	extra := append(collectDiagJSONSecrets(doc), collectDiagJSONSecrets(inner)...)
	doc["config"] = inner
	if pretty, ok := nodes.FormatJSONLimited(doc, maxDiagBody); ok {
		return pretty, extra, true
	}
	return string(unpacked), extra, true
}

func expandDiagVPNStandalone(trimmed string) (string, []string, bool) {
	unpacked, serr := nodes.UnpackVPNPayload(trimmed, maxDiagBody)
	if serr != nil || !nodes.WithinJSONDepth(unpacked, maxDiagJSONDepth) {
		return "vpn://[REDACTED]", nil, true
	}
	var inner any
	if err := json.Unmarshal(unpacked, &inner); err == nil {
		extra := collectDiagJSONSecrets(inner)
		if pretty, ok := nodes.FormatJSONLimited(inner, maxDiagBody); ok {
			return pretty, extra, true
		}
		return string(unpacked), extra, true
	}
	return string(unpacked), collectDiagTextSecrets(string(unpacked)), true
}

// expandDiagVPNBody раскрывает контейнер vpn:// (как самостоятельный, так и
// вложенный в поле "config" JSON-ответа облачного шлюза, с префиксом vpn:// или
// в виде чистого base64 qCompress) в форматированный JSON в пределах maxDiagBody
// и собирает встреченные чувствительные поля для последующего MaskText. При сбое
// распаковки или превышении лимита нераспакованный контейнер заменяется на
// "vpn://[REDACTED]", чтобы сырой токен или сжатый base64 не попадал на диск.
func expandDiagVPNBody(raw []byte, format string) (string, []string, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "", nil, false
	}
	if strings.HasPrefix(trimmed, "{") {
		if body, extra, ok := expandDiagVPNJSONEnvelope(trimmed, format); ok {
			return body, extra, true
		}
	}
	if format == "vpn" || hasVPNPrefix(trimmed) {
		return expandDiagVPNStandalone(trimmed)
	}
	return "", nil, false
}

// looksLikeCloudConfigEnvelope проверяет, содержит ли крупный/глубокий JSON-объект
// строковое поле "config" со сжатым/закодированным контейнером (fail-closed защита
// от записи сырого base64 qCompress в диагностику без префикса vpn://).
func looksLikeCloudConfigEnvelope(trimmed string) bool {
	const needle = `"config"`
	for off := 0; off < len(trimmed); {
		rel := strings.Index(trimmed[off:], needle)
		if rel < 0 {
			return false
		}
		pos := off + rel + len(needle)
		rest := strings.TrimSpace(trimmed[pos:])
		if strings.HasPrefix(rest, ":") {
			rest = strings.TrimSpace(rest[1:])
			if strings.HasPrefix(rest, `"`) {
				return true
			}
		}
		off = pos
	}
	return false
}

func hasVPNPrefix(s string) bool {
	return len(s) >= 6 && strings.EqualFold(s[:6], "vpn://")
}

// collectDiagJSONSecrets собирает значения чувствительных полей внутри
// раскрытого JSON-контейнера диагностики (все ключи из nodes.IsCredentialKey,
// а также секреты внутри строкового last_config/config любой допустимой глубины).
func collectDiagJSONSecrets(v any) []string {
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
	var walk func(any, bool, int)
	walk = func(cur any, forceAll bool, depth int) {
		if depth > maxDiagJSONDepth || cur == nil {
			return
		}
		switch x := cur.(type) {
		case string:
			if forceAll {
				add(x)
				return
			}
			st := strings.TrimSpace(x)
			if len(st) > 2 && (st[0] == '{' || st[0] == '[') && nodes.WithinJSONDepth([]byte(st), maxDiagJSONDepth) {
				var nested any
				if err := json.Unmarshal([]byte(st), &nested); err == nil {
					walk(nested, false, depth+1)
					return
				}
			}
			for _, sec := range collectDiagTextSecrets(st) {
				add(sec)
			}
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				sensitive := forceAll || nodes.IsCredentialKey(k)
				walk(x[k], sensitive, depth+1)
			}
		case []any:
			for _, item := range x {
				walk(item, forceAll, depth+1)
			}
		}
	}
	walk(v, false, 0)
	return out
}

// collectDiagTextSecrets извлекает секретные значения из строковых INI-полей
// (wg-quick last_config/config), чтобы MaskText буквально заменял их даже внутри
// экранированных JSON-строк диагностики.
func collectDiagTextSecrets(text string) []string {
	if !strings.Contains(text, "=") {
		return nil
	}
	var out []string
	for _, rawLine := range strings.Split(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if nodes.IsCredentialKey(strings.TrimSpace(k)) {
			val := strings.Trim(strings.TrimSpace(v), `"'`)
			if val != "" && !strings.HasPrefix(val, "$") {
				out = append(out, val)
			}
		}
	}
	return out
}

// DiagView — диагностика ответа подписки по ядру для интерфейса (D-07): файл,
// записанный при запросе, отдаётся как есть, он уже замаскирован.
type DiagView struct {
	Kernel     string       `json:"kernel"`
	Empty      bool         `json:"empty"`
	FetchedAt  *time.Time   `json:"fetched_at,omitempty"`
	HTTPStatus int          `json:"http_status,omitempty"`
	Headers    []diagHeader `json:"headers"`
	Body       string       `json:"body"`
	Truncated  bool         `json:"truncated"`
	Report     diagReport   `json:"report"`
}

// Diagnostics читает диагностику подписки по ядру. Ядро вне xray и mihomo —
// ErrInvalidInput; источник без секции в черновике и применённом состоянии —
// ErrSourceNotFound; нет записанной диагностики — признак Empty.
func (s *Service) Diagnostics(id, kernel string) (DiagView, error) {
	if kernel != kernelXray && kernel != kernelMihomo {
		return DiagView{}, ErrInvalidInput
	}
	if id == MySourceID {
		return DiagView{}, ErrInvalidInput
	}
	if !idRE.MatchString(id) {
		return DiagView{}, ErrSourceNotFound
	}
	st, err := s.d.Layer.ReadState()
	if err != nil {
		return DiagView{}, err
	}
	_, inDraft := st.Draft[sectionName(id)]
	_, inApplied := st.Applied[sectionName(id)]
	if !inDraft && !inApplied {
		return DiagView{}, ErrSourceNotFound
	}
	empty := DiagView{Kernel: kernel, Empty: true, Headers: []diagHeader{}, Report: diagReport{Skipped: []nodes.Skipped{}}}
	path, ok := s.blobs.diagPath(id, kernel)
	if !ok {
		return empty, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return empty, nil
		}
		return DiagView{}, err
	}
	var rec diagRecord
	if err := json.Unmarshal(data, &rec); err != nil {
		log.Printf("[sources] диагностика источника %q повреждена", utils.SanitizeLogInput(id))
		return empty, nil
	}
	v := DiagView{
		Kernel:     kernel,
		HTTPStatus: rec.HTTPStatus,
		Headers:    rec.Headers,
		Body:       rec.Body,
		Truncated:  rec.Truncated,
		Report:     rec.Report,
	}
	if !rec.FetchedAt.IsZero() {
		t := rec.FetchedAt
		v.FetchedAt = &t
	}
	if v.Headers == nil {
		v.Headers = []diagHeader{}
	}
	if v.Report.Skipped == nil {
		v.Report.Skipped = []nodes.Skipped{}
	}
	return v, nil
}
