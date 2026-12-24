package nodes

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// maxVPNPayloads — предел числа сжатых контейнеров vpn:// в одном многострочном
	// вводе или теле подписки (защита от мульти-payload zip-bomb на MIPSLE 128 МБ).
	maxVPNPayloads = 16
	// maxRecognizeVPNBytes — кумулятивный бюджет распакованных байт vpn:// на один вызов Recognize.
	maxRecognizeVPNBytes int64 = 2 * MaxInputBytes
	// maxParseBodyVPNBytes — кумулятивный бюджет распакованных байт vpn:// на один вызов ParseBody.
	maxParseBodyVPNBytes int64 = 4 * MaxInputBytes
	// maxVPNWrapDepth — предел вложенности обёрток serverConfig внутри .vpn/vpn://.
	maxVPNWrapDepth = 4
)

// UnpackVPNPayload безопасно декодирует контейнер vpn:// или содержимое .vpn:
// принимает открытый JSON, ссылку vpn://<base64> либо чистый base64-блок Qt
// qCompress (4-байтовый big-endian размер или сигнатура API v2 0x000000ff +
// zlib-поток), с фолбэком на сырой zlib. Обе разновидности zip-bomb (заголовок
// больше limit и поддельный малый заголовок со сжатым потоком больше limit)
// отсекаются через io.LimitReader(zr, limit+1).
func UnpackVPNPayload(rawText string, limit int64) ([]byte, *SourceError) {
	unpacked, _, serr := unpackVPNPayloadCounted(rawText, limit)
	return unpacked, serr
}

func unpackVPNPayloadCounted(rawText string, limit int64) ([]byte, int64, *SourceError) {
	if limit <= 0 {
		limit = MaxInputBytes
	}
	s := strings.TrimPrefix(rawText, "\xef\xbb\xbf")
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, 0, NewError(CodeEmptyResponse)
	}
	if s[0] == '{' {
		if int64(len(s)) > limit {
			return nil, limit, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(limit)))
		}
		return []byte(s), int64(len(s)), nil
	}
	if hasPrefixFold(s, "vpn://") {
		s = s[len("vpn://"):]
	}
	maxEnc := int64(base64.StdEncoding.EncodedLen(int(limit))) + 16
	compact, tooBig := stripWhitespaceLimited(s, maxEnc)
	if tooBig {
		return nil, limit, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(limit)))
	}
	if compact == "" {
		return nil, 0, NewError(CodeUnrecognized)
	}
	raw, err := decodeVPNBase64(compact)
	if err != nil {
		return nil, 0, NewError(CodeBadBase64)
	}
	return unpackVPNBinaryCounted(raw, limit, true)
}

// stripWhitespaceLimited удаляет пробельные символы потоково без аллокации []string
// (в отличие от strings.Fields) и немедленно останавливается при превышении maxLen.
func stripWhitespaceLimited(s string, maxLen int64) (string, bool) {
	if maxLen <= 0 {
		return "", len(s) > 0
	}
	var b strings.Builder
	initCap := len(s)
	if int64(initCap) > maxLen {
		initCap = int(maxLen)
	}
	b.Grow(initCap)
	var written int64
	for i := 0; i < len(s); {
		c := s[i]
		if c < 0x80 {
			i++
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f' {
				continue
			}
			written++
			if written > maxLen {
				return "", true
			}
			b.WriteByte(c)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if unicode.IsSpace(r) {
			continue
		}
		written += int64(size)
		if written > maxLen {
			return "", true
		}
		b.WriteRune(r)
	}
	return b.String(), false
}

// decodeVPNBase64 пробует варианты Base64 в порядке приоритета контейнеров vpn://.
func decodeVPNBase64(s string) ([]byte, error) {
	var lastErr error
	for _, enc := range []*base64.Encoding{
		base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding,
	} {
		data, err := enc.DecodeString(s)
		if err == nil {
			return data, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// looksLikeZlibHeader проверяет 2-байтовый заголовок RFC 1950 (deflate, окно <= 32K,
// контрольная сумма CMF*256+FLG кратна 31).
func looksLikeZlibHeader(b []byte) bool {
	if len(b) < 2 {
		return false
	}
	cmf, flg := b[0], b[1]
	if (cmf&0x0f) != 8 || (cmf>>4) > 7 {
		return false
	}
	return (int(cmf)*256+int(flg))%31 == 0
}

func looksLikeZlibPayload(raw []byte) bool {
	if len(raw) > 4 && looksLikeZlibHeader(raw[4:]) {
		return true
	}
	return looksLikeZlibHeader(raw)
}

// unpackVPNBinary распаковывает бинарный блок после Base64. Поддерживает:
//   - открытый JSON (начинающийся с '{');
//   - Qt qCompress (4-байтовый big-endian размер или сигнатура API v2 0x000000ff + zlib);
//   - сырой RFC 1950 zlib-поток без 4-байтового префикса.
func unpackVPNBinary(raw []byte, limit int64, strictVPN bool) ([]byte, *SourceError) {
	unpacked, _, serr := unpackVPNBinaryCounted(raw, limit, strictVPN)
	return unpacked, serr
}

func inflateZlibLimited(data []byte, limit int64) ([]byte, int64, *SourceError, bool) {
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, 0, nil, false
	}
	unpacked, spent, rerr := readAllLimited(zr, limit)
	_ = zr.Close()
	return unpacked, spent, rerr, true
}

func unpackFramedZlib(raw []byte, limit int64) ([]byte, int64, *SourceError, bool) {
	if len(raw) <= 4 || !looksLikeZlibHeader(raw[4:]) {
		return nil, 0, nil, false
	}
	if int64(binary.BigEndian.Uint32(raw[:4])) > limit {
		var totalRead int64
		// В редком случае (≈1/500) у сырого zlib без 4B-заголовка байты raw[4:6]
		// случайно похожи на заголовок zlib, а raw[0] >= 0x08 даёт declared >= 128 МиБ.
		if looksLikeZlibHeader(raw) {
			if unpacked, spent, rerr, ok := inflateZlibLimited(raw, limit); ok {
				totalRead += spent
				if rerr == nil {
					return unpacked, totalRead, nil, true
				}
				if rerr.Code == CodeTooLarge {
					return nil, max(totalRead, limit), rerr, true
				}
			}
		}
		return nil, max(totalRead, limit), NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(limit))), true
	}
	return inflateZlibLimited(raw[4:], limit)
}

func unpackVPNBinaryCounted(raw []byte, limit int64, strictVPN bool) ([]byte, int64, *SourceError) {
	_ = strictVPN
	if limit <= 0 {
		limit = MaxInputBytes
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if int64(len(raw)) > limit {
			return nil, limit, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(limit)))
		}
		return trimmed, int64(len(trimmed)), nil
	}
	if int64(len(raw)) > limit+64 {
		return nil, limit, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(limit)))
	}
	if unpacked, spent, rerr, ok := unpackFramedZlib(raw, limit); ok {
		return unpacked, spent, rerr
	}
	if looksLikeZlibHeader(raw) {
		if unpacked, spent, rerr, ok := inflateZlibLimited(raw, limit); ok {
			return unpacked, spent, rerr
		}
	}
	if int64(len(raw)) > limit {
		return nil, limit, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(limit)))
	}
	if len(trimmed) > 0 && isPrintableText(raw) {
		return trimmed, int64(len(trimmed)), nil
	}
	return nil, 0, NewError(CodeUnrecognized)
}

func readAllLimited(r io.Reader, limit int64) ([]byte, int64, *SourceError) {
	unpacked, err := io.ReadAll(io.LimitReader(r, limit+1))
	spent := int64(len(unpacked))
	if spent > limit {
		return nil, spent, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(limit)))
	}
	if err != nil {
		return nil, spent, NewError(CodeUnrecognized)
	}
	return unpacked, spent, nil
}

// looksVPNJSON определяет, является ли разобранный JSON контейнером .vpn / vpn://.
func looksVPNJSON(v any) bool {
	m := mapOf(v)
	if m == nil {
		return false
	}
	if m["containers"] != nil || m["config_version"] != nil ||
		m["api_config"] != nil || m["defaultContainer"] != nil ||
		m["serverConfig"] != nil || m["Servers/serversList"] != nil ||
		m["serversList"] != nil {
		return true
	}
	if m["api_endpoint"] != nil && (m["auth_data"] != nil || m["api_key"] != nil) {
		return true
	}
	return false
}

// isWrappedVPNToken распознаёт многострочный токен vpn://..., перенесённый по ширине.
func isWrappedVPNToken(trimmed string) (string, bool) {
	if !hasPrefixFold(trimmed, "vpn://") || !strings.ContainsAny(trimmed, "\r\n") {
		return "", false
	}
	rest := strings.TrimSpace(trimmed[len("vpn://"):])
	if !base64BodyRE.MatchString(rest) {
		return "", false
	}
	return "vpn://" + strings.Join(strings.Fields(rest), ""), true
}

// ParseVPN разбирает контейнер vpn:// или .vpn без внешних подстановок.
func ParseVPN(rawText string, limit int64) (ParseResult, *CloudAPIConfig, []string, error) {
	return ParseVPNWithVars(rawText, limit, nil)
}

// ParseVPNWithVars распаковывает и разбирает контейнер vpn:// или .vpn с
// подстановкой проверенных IP $PRIMARY_DNS/$SECONDARY_DNS и адресной подстановкой
// переменных vars ($WIREGUARD_CLIENT_PRIVATE_KEY строго в поля приватного ключа,
// $XRAY_CLIENT_UUID строго в users[].id / clients[].id).
// Возвращает ParseResult, опциональный *CloudAPIConfig (для динамического
// открытого HTTPS api_endpoint без локальных containers), список секретов
// контейнера для маскирования и ошибку.
func ParseVPNWithVars(rawText string, limit int64, vars map[string]string) (ParseResult, *CloudAPIConfig, []string, error) {
	res, cloudCfg, secrets, _, err := parseVPNCounted(rawText, limit, vars)
	return res, cloudCfg, secrets, err
}

func parseVPNCounted(rawText string, limit int64, vars map[string]string) (ParseResult, *CloudAPIConfig, []string, int64, error) {
	unpacked, spent, serr := unpackVPNPayloadCounted(rawText, limit)
	if serr != nil {
		if serr.Code == CodeTooLarge && limit > 0 && spent < limit {
			spent = limit
		}
		return ParseResult{Format: "vpn"}, nil, nil, spent, serr
	}
	if int64(len(unpacked)) > spent {
		spent = int64(len(unpacked))
	}
	res, cloudCfg, secrets, err := parseVPNUnpacked(unpacked, vars)
	return res, cloudCfg, secrets, spent, err
}

var openvpnExactTags = map[string]bool{
	"<ca>": true, "<cert>": true, "<key>": true,
	"<tls-auth>": true, "<tls-crypt>": true, "<tls-crypt-v2>": true,
}

var openvpnAuxPrefixes = []string{
	"proto ", "nobind", "resolv-retry", "persist-key", "persist-tun", "remote-cert-tls",
}

func classifyOpenVPNLine(l string) (instant, anchor, aux bool) {
	if openvpnExactTags[l] || strings.HasPrefix(l, "-----begin openvpn static key") {
		return true, false, false
	}
	if l == "client" || strings.HasPrefix(l, "remote ") ||
		strings.HasPrefix(l, "dev tun") || strings.HasPrefix(l, "dev tap") {
		return false, true, false
	}
	for _, p := range openvpnAuxPrefixes {
		if strings.HasPrefix(l, p) {
			return false, false, true
		}
	}
	return false, false, false
}

func looksLikeOpenVPN(text string) bool {
	directives := 0
	hasAnchor := false
	lines := strings.Split(text, "\n")
	if len(lines) > 200 {
		lines = lines[:200]
	}
	for _, raw := range lines {
		l := strings.ToLower(strings.TrimSpace(raw))
		if l == "" || l[0] == '#' || l[0] == ';' {
			continue
		}
		instant, anchor, aux := classifyOpenVPNLine(l)
		if instant {
			return true
		}
		if anchor {
			hasAnchor = true
			directives++
		} else if aux {
			directives++
		}
	}
	return hasAnchor && directives >= 2
}

func parseVPNRawWgQuick(text string, vars map[string]string, dns1, dns2 string) (ParseResult, []string, error) {
	if strings.Count(text, "\n")+1 > MaxInputLines {
		return ParseResult{Format: "vpn"}, nil, NewError(CodeTooLarge, "unit", "lines", "limit", itoa(MaxInputLines))
	}
	iniText := substituteVPNDNS(text, dns1, dns2)
	iniText = substituteWGQuickPrivateKey(iniText, lookupVPNVar(vars, "WIREGUARD_CLIENT_PRIVATE_KEY"))
	secrets := extractWgQuickSecrets(iniText)
	if hasUnresolvedVPNPlaceholder(iniText) {
		res := ParseResult{Format: "vpn", SkippedSecrets: secrets}
		return res, secrets, NewError(CodeVPNMissingClientConfig)
	}
	res, err := ParseWG(iniText)
	res.Format = "vpn"
	allSecrets := collectVPNSecrets(nil, res.Nodes, secrets...)
	res.SkippedSecrets = allSecrets
	return res, allSecrets, err
}

func parseVPNRawClash(text string) (ParseResult, []string, error) {
	data := text
	if yamlKind(text) == yamlKindSingle {
		lines := strings.Split(text, "\n")
		seen := false
		for i, l := range lines {
			t := strings.TrimSpace(l)
			if !seen && t != "" && !strings.HasPrefix(t, "#") {
				lines[i] = "- " + l
				seen = true
				continue
			}
			if seen && l != "" {
				lines[i] = "  " + l
			}
		}
		data = strings.Join(lines, "\n")
	}
	res, err := ParseClash([]byte(data))
	res.Format = "vpn"
	secrets := collectVPNSecrets(nil, res.Nodes, res.SkippedSecrets...)
	res.SkippedSecrets = secrets
	return res, secrets, err
}

func parseVPNLinkListNoRecurse(text string) (ParseResult, []string, error) {
	if strings.Count(text, "\n")+1 > MaxInputLines {
		return ParseResult{Format: "vpn"}, nil, NewError(CodeTooLarge, "unit", "lines", "limit", itoa(MaxInputLines))
	}
	res := ParseResult{Format: "vpn"}
	for i, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if scheme, _, ok := strings.Cut(line, "://"); ok && strings.EqualFold(scheme, "vpn") {
			// Защита от рекурсивного входа во вложенные vpn://.
			res.Skipped = append(res.Skipped, skippedFrom(NewError(CodeUnrecognized), i+1, "", "vpn://"))
			if len(res.Skipped) > maxNodes {
				return res, nil, NewError(CodeTooLarge)
			}
			continue
		}
		if err := appendRegularLinkLine(line, i+1, &res); err != nil {
			secrets := collectVPNSecrets(nil, res.Nodes, res.SkippedSecrets...)
			res.SkippedSecrets = secrets
			return res, secrets, err
		}
	}
	secrets := collectVPNSecrets(nil, res.Nodes, res.SkippedSecrets...)
	res.SkippedSecrets = secrets
	if len(res.Nodes) == 0 {
		return res, secrets, NewError(CodeUnrecognized)
	}
	return res, secrets, nil
}

func parseVPNPlainJSONConfig(v any, vars map[string]string, dns1, dns2 string) (ParseResult, []string, error) {
	m := mapOf(v)
	if m != nil && m["outbounds"] == nil && m["protocol"] == nil && m["type"] != nil {
		res, err := parseSingboxValue([]any{m})
		res.Format = "vpn"
		secrets := collectVPNSecrets(nil, res.Nodes, res.SkippedSecrets...)
		res.SkippedSecrets = secrets
		return res, secrets, err
	}
	if looksSingbox(v) {
		res, err := parseSingboxValue(v)
		res.Format = "vpn"
		secrets := collectVPNSecrets(nil, res.Nodes, res.SkippedSecrets...)
		res.SkippedSecrets = secrets
		return res, secrets, err
	}
	sub := substituteVPNDNSInValue(deepCopy(v), dns1, dns2, 0)
	substituteXrayClientUUID(sub, lookupVPNVar(vars, "XRAY_CLIENT_UUID"), 0)
	extraSec := credentialValues(sub)
	if hasUnresolvedVPNPlaceholderInValue(sub, 0) {
		res := ParseResult{Format: "vpn", SkippedSecrets: extraSec}
		return res, extraSec, NewError(CodeVPNMissingClientConfig)
	}
	res, err := parseXrayValue(sub)
	res.Format = "vpn"
	secrets := collectVPNSecrets(nil, res.Nodes, append(extraSec, res.SkippedSecrets...)...)
	res.SkippedSecrets = secrets
	return res, secrets, err
}

func parseVPNUnpacked(unpacked []byte, vars map[string]string) (ParseResult, *CloudAPIConfig, []string, error) {
	text := strings.TrimSpace(strings.TrimPrefix(string(unpacked), "\xef\xbb\xbf"))
	if text == "" {
		return ParseResult{Format: "vpn"}, nil, nil, NewError(CodeEmptyResponse)
	}
	switch {
	case LooksLikeWgQuickConf(text):
		res, secrets, err := parseVPNRawWgQuick(text, vars, "1.1.1.1", "1.0.0.1")
		return res, nil, secrets, err
	case text[0] == '{' || text[0] == '[':
		v, jerr := decodeJSON([]byte(text))
		if jerr != nil {
			return ParseResult{Format: "vpn"}, nil, nil, jerr
		}
		if looksVPNJSON(v) {
			return parseVPNValue(v, vars)
		}
		res, secrets, err := parseVPNPlainJSONConfig(v, vars, "1.1.1.1", "1.0.0.1")
		return res, nil, secrets, err
	case looksLikeOpenVPN(text):
		return ParseResult{Format: "vpn"}, nil, nil, NewError(CodeVPNUnsupportedContainer, "type", "openvpn")
	case yamlKind(text) != yamlKindNone:
		res, secrets, err := parseVPNRawClash(text)
		return res, nil, secrets, err
	case strings.Contains(text, "://"):
		res, secrets, err := parseVPNLinkListNoRecurse(text)
		return res, nil, secrets, err
	default:
		return ParseResult{Format: "vpn"}, nil, nil, NewError(CodeUnrecognized)
	}
}

type vpnExtracted struct {
	node     Node
	protoTag string
}

type vpnDocMeta struct {
	hostName        string
	dns1            string
	dns2            string
	configVersion   int
	apiConfig       map[string]any
	apiEndpoint     string
	authDataMap     map[string]any
	authDataStr     string
	apiKey          string
	userName        string
	password        string
	serviceType     string
	serviceProtocol string
	userCountryCode string
	countryCode     string
	countryName     string
	subEndDate      string
	cloudMeta       *CloudMeta
	profileName     string
	extraSecrets    []string
}

func extractVPNAuthFields(doc, apiConfig map[string]any) (authMap map[string]any, authStr, apiKey string) {
	authMap = mapOf(doc["auth_data"])
	if authMap == nil {
		authStr = strings.TrimSpace(strOf(doc["auth_data"]))
	}
	if authMap == nil && apiConfig != nil {
		authMap = mapOf(apiConfig["auth_data"])
		if authMap == nil && authStr == "" {
			authStr = strings.TrimSpace(strOf(apiConfig["auth_data"]))
		}
	}
	apiKey = strings.TrimSpace(strOf(doc["api_key"]))
	if apiKey == "" && authMap != nil {
		apiKey = strings.TrimSpace(strOf(authMap["api_key"]))
	}
	if apiKey == "" && apiConfig != nil {
		apiKey = strings.TrimSpace(strOf(apiConfig["api_key"]))
	}
	return authMap, authStr, apiKey
}

func extractVPNSubEndDate(doc, apiConfig map[string]any) string {
	if apiConfig != nil {
		if sub := mapOf(apiConfig["subscription"]); sub != nil {
			if s := strings.TrimSpace(strOf(sub["end_date"])); s != "" {
				return s
			}
		}
		if s := strings.TrimSpace(strOf(apiConfig["subscription_end_date"])); s != "" {
			return s
		}
	}
	if s := strings.TrimSpace(strOf(doc["subscription_end_date"])); s != "" {
		return s
	}
	if sub := mapOf(doc["subscription"]); sub != nil {
		return strings.TrimSpace(strOf(sub["end_date"]))
	}
	return ""
}

func parseVPNDocMeta(doc map[string]any) vpnDocMeta {
	apiConfig := mapOf(doc["api_config"])
	apiEndpoint := strings.TrimSpace(strOf(doc["api_endpoint"]))
	if apiEndpoint == "" && apiConfig != nil {
		apiEndpoint = strings.TrimSpace(strOf(apiConfig["api_endpoint"]))
	}
	authMap, authStr, apiKey := extractVPNAuthFields(doc, apiConfig)

	m := vpnDocMeta{
		hostName:      strings.TrimSpace(pickStr(doc, "hostName", "host_name", "host")),
		dns1:          cleanVPNDNS(strOf(doc["dns1"]), "1.1.1.1"),
		dns2:          cleanVPNDNS(strOf(doc["dns2"]), "1.0.0.1"),
		configVersion: intOf(doc["config_version"]),
		apiConfig:     apiConfig,
		apiEndpoint:   apiEndpoint,
		authDataMap:   authMap,
		authDataStr:   authStr,
		apiKey:        apiKey,
		userName:      strings.TrimSpace(strOf(doc["userName"])),
		password:      strings.TrimSpace(strOf(doc["password"])),
		subEndDate:    extractVPNSubEndDate(doc, apiConfig),
	}
	if apiConfig != nil {
		m.serviceType = strings.TrimSpace(strOf(apiConfig["service_type"]))
		m.serviceProtocol = strings.TrimSpace(strOf(apiConfig["service_protocol"]))
		m.userCountryCode = strings.TrimSpace(strOf(apiConfig["user_country_code"]))
		m.countryCode = strings.TrimSpace(orDefault(strOf(apiConfig["server_country_code"]), strOf(apiConfig["country_code"])))
		m.countryName = strings.TrimSpace(orDefault(strOf(apiConfig["server_country_name"]), strOf(apiConfig["country_name"])))
	}
	if m.serviceType != "" || m.countryCode != "" || m.countryName != "" || m.subEndDate != "" {
		m.cloudMeta = &CloudMeta{
			ServiceType:         m.serviceType,
			CountryCode:         m.countryCode,
			CountryName:         m.countryName,
			SubscriptionEndDate: m.subEndDate,
		}
	}
	name := strings.TrimSpace(strOf(doc["name"]))
	desc := strings.TrimSpace(strOf(doc["description"]))
	m.profileName = buildVPNProfileName(name, desc, m.countryName, m.countryCode)
	m.extraSecrets = collectVPNDocExtraSecrets(doc, apiConfig, apiKey, m.password)
	return m
}

func collectVPNDocExtraSecrets(doc, apiConfig map[string]any, apiKey, password string) []string {
	out := collectAuthSecrets(doc["auth_data"])
	if apiConfig != nil {
		out = append(out, collectAuthSecrets(apiConfig["auth_data"])...)
	}
	if apiKey != "" {
		out = append(out, apiKey)
	}
	if password != "" {
		out = append(out, password)
	}
	return out
}

func extractKnownVPNContainer(cm map[string]any, ctype string, meta vpnDocMeta, vars map[string]string) ([]Node, string, []string, bool, *SourceError, bool) {
	switch ctype {
	case "amnezia-awg", "amnezia-awg2", "awg":
		ns, sec, miss, err := extractVPNAWGContainer(cm, ctype, meta.hostName, meta.dns1, meta.dns2, vars, true)
		return ns, "AWG", sec, miss, err, true
	case "amnezia-wireguard", "wireguard":
		ns, sec, miss, err := extractVPNAWGContainer(cm, ctype, meta.hostName, meta.dns1, meta.dns2, vars, false)
		return ns, "WG", sec, miss, err, true
	case "amnezia-xray", "xray":
		ns, sec, miss, err := extractVPNXrayContainer(cm, ctype, meta.dns1, meta.dns2, vars)
		return ns, "Xray", sec, miss, err, true
	case "amnezia-ssxray", "ssxray", "amnezia-shadowsocks", "shadowsocks":
		ns, sec, miss, err := extractVPNSSContainer(cm, ctype, meta.hostName, meta.dns1, meta.dns2, vars)
		return ns, "SS", sec, miss, err, true
	default:
		return nil, "", nil, false, nil, false
	}
}

func finalizeVPNContainerNodes(meta vpnDocMeta, extracted []vpnExtracted, multiContainer bool, res *ParseResult) *SourceError {
	for i := range extracted {
		item := &extracted[i]
		n := item.node
		if meta.profileName != "" {
			n.Name = meta.profileName
			if multiContainer {
				n.Name += " (" + item.protoTag + ")"
			}
		} else if multiContainer && n.Name != "" {
			n.Name += " (" + item.protoTag + ")"
		}
		if meta.cloudMeta != nil {
			cp := *meta.cloudMeta
			n.Cloud = &cp
		}
		if n.Format == "wg" {
			n.Text = renderWgQuickConf(n)
		} else if n.Format == "link" && n.Protocol == "shadowsocks" {
			n.Text = renderSSLink(n)
		}
		res.Nodes = append(res.Nodes, n)
		if len(res.Nodes) > maxNodes {
			return NewError(CodeTooLarge)
		}
	}
	return nil
}

func resolveEmptyVPNContainersErr(firstHardErr *SourceError, missingClientCfg bool, meta vpnDocMeta, unsupportedVPN, unsupportedService string) *SourceError {
	if firstHardErr != nil {
		return firstHardErr
	}
	if missingClientCfg || (meta.userName != "" && meta.password != "") {
		return NewError(CodeVPNMissingClientConfig)
	}
	if unsupportedVPN != "" {
		return NewError(CodeVPNUnsupportedContainer, "type", unsupportedVPN)
	}
	if unsupportedService != "" {
		return NewError(CodeVPNUnsupportedContainer, "type", unsupportedService)
	}
	return NewError(CodeVPNMissingClientConfig)
}

type vpnContainerScan struct {
	extracted          []vpnExtracted
	extraSecrets       []string
	containerHits      int
	missingClientCfg   bool
	firstHardErr       *SourceError
	unsupportedVPN     string
	unsupportedService string
}

func (s *vpnContainerScan) recordUnsupported(ctype string) {
	short := shortVPNContainerType(ctype)
	if isAuxiliaryVPNService(short) {
		if s.unsupportedService == "" {
			s.unsupportedService = short
		}
	} else if s.unsupportedVPN == "" {
		s.unsupportedVPN = short
	}
}

func (s *vpnContainerScan) processEntry(entry any, meta vpnDocMeta, vars map[string]string, res *ParseResult) bool {
	cm := mapOf(entry)
	if cm == nil {
		return true
	}
	ctype := strings.ToLower(strings.TrimSpace(strOf(cm["container"])))
	if ctype == "" {
		return true
	}
	nodesOut, tag, cSecrets, missing, hardErr, known := extractKnownVPNContainer(cm, ctype, meta, vars)
	if !known {
		s.recordUnsupported(ctype)
		return true
	}
	s.extraSecrets = append(s.extraSecrets, cSecrets...)
	s.missingClientCfg = s.missingClientCfg || missing
	if hardErr != nil {
		if s.firstHardErr == nil {
			s.firstHardErr = hardErr
		}
		res.Skipped = append(res.Skipped, skippedFrom(hardErr, 0, meta.profileName, ctype))
		return true
	}
	if len(nodesOut) > 0 {
		s.containerHits++
		for _, n := range nodesOut {
			s.extracted = append(s.extracted, vpnExtracted{node: n, protoTag: tag})
		}
	}
	return len(s.extracted) <= maxNodes
}

func parseVPNContainersBranch(doc map[string]any, meta vpnDocMeta, containers []any, vars map[string]string) (ParseResult, []string, error) {
	res := ParseResult{Format: "vpn"}
	scan := vpnContainerScan{extraSecrets: append([]string(nil), meta.extraSecrets...)}
	for _, entry := range containers {
		if !scan.processEntry(entry, meta, vars, &res) {
			secrets := collectVPNSecrets(doc, nil, scan.extraSecrets...)
			res.SkippedSecrets = secrets
			return res, secrets, NewError(CodeTooLarge)
		}
	}
	if err := finalizeVPNContainerNodes(meta, scan.extracted, scan.containerHits > 1, &res); err != nil {
		secrets := collectVPNSecrets(doc, res.Nodes, scan.extraSecrets...)
		res.SkippedSecrets = secrets
		return res, secrets, err
	}
	secrets := collectVPNSecrets(doc, res.Nodes, scan.extraSecrets...)
	res.SkippedSecrets = secrets
	if len(res.Nodes) > 0 {
		return res, secrets, nil
	}
	return res, secrets, resolveEmptyVPNContainersErr(scan.firstHardErr, scan.missingClientCfg, meta, scan.unsupportedVPN, scan.unsupportedService)
}

func parseVPNCloudOrAdminBranch(doc map[string]any, meta vpnDocMeta) (ParseResult, *CloudAPIConfig, []string, error) {
	res := ParseResult{Format: "vpn"}
	secrets := collectVPNSecrets(doc, nil, meta.extraSecrets...)
	res.SkippedSecrets = secrets

	if meta.configVersion == 1 {
		return res, nil, secrets, NewError(CodeVPNLegacyAPIV1EOL)
	}
	if meta.configVersion == 2 || meta.apiConfig != nil || doc["auth_data"] != nil || meta.apiEndpoint != "" {
		if !isOpenHTTPSURL(meta.apiEndpoint) {
			return res, nil, secrets, NewError(CodeVPNCloudActivationRequired)
		}
		var authCopy map[string]any
		if meta.authDataMap != nil {
			authCopy = deepCopyMap(meta.authDataMap)
		} else if meta.authDataStr != "" {
			authCopy = map[string]any{"raw": meta.authDataStr}
		}
		cloudCfg := &CloudAPIConfig{
			APIEndpoint:         meta.apiEndpoint,
			ServiceType:         meta.serviceType,
			ServiceProtocol:     meta.serviceProtocol,
			UserCountryCode:     meta.userCountryCode,
			ServerCountryCode:   meta.countryCode,
			ServerCountryName:   meta.countryName,
			SubscriptionEndDate: meta.subEndDate,
			Name:                meta.profileName,
			AuthData:            authCopy,
			APIKey:              meta.apiKey,
		}
		return res, cloudCfg, secrets, nil
	}
	if (meta.userName != "" && meta.password != "") || meta.hostName != "" {
		return res, nil, secrets, NewError(CodeVPNMissingClientConfig)
	}
	return res, nil, secrets, NewError(CodeUnrecognized)
}

func decodeVPNServersListRaw(raw any) ([]any, *SourceError) {
	switch x := raw.(type) {
	case []any:
		return x, nil
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return nil, NewError(CodeEmptyResponse)
		}
		dec, jerr := decodeJSON([]byte(s))
		if jerr != nil {
			return nil, jerr
		}
		if list, ok := dec.([]any); ok {
			return list, nil
		}
		return nil, NewError(CodeUnrecognized)
	default:
		return nil, NewError(CodeUnrecognized)
	}
}

func parseVPNServersBackup(doc map[string]any, rawList any, vars map[string]string) (ParseResult, []string, error) {
	res := ParseResult{Format: "vpn"}
	items, serr := decodeVPNServersListRaw(rawList)
	if serr != nil {
		secrets := collectVPNSecrets(doc, nil)
		res.SkippedSecrets = secrets
		return res, secrets, serr
	}
	if len(items) > maxNodes {
		secrets := collectVPNSecrets(doc, nil)
		res.SkippedSecrets = secrets
		return res, secrets, NewError(CodeTooLarge)
	}
	var (
		allSecrets []string
		firstErr   *SourceError
	)
	for _, entry := range items {
		srvDoc := mapOf(entry)
		if srvDoc == nil {
			continue
		}
		subRes, _, subSec, err := parseVPNValueNoBackup(srvDoc, vars, 0)
		allSecrets = append(allSecrets, subSec...)
		res.Skipped = append(res.Skipped, subRes.Skipped...)
		if len(res.Skipped) > maxNodes {
			secrets := collectVPNSecrets(doc, res.Nodes, allSecrets...)
			res.SkippedSecrets = secrets
			return res, secrets, NewError(CodeTooLarge)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = asSourceError(err)
			}
			continue
		}
		res.Nodes = append(res.Nodes, subRes.Nodes...)
		if len(res.Nodes) > maxNodes {
			secrets := collectVPNSecrets(doc, res.Nodes, allSecrets...)
			res.SkippedSecrets = secrets
			return res, secrets, NewError(CodeTooLarge)
		}
	}
	secrets := collectVPNSecrets(doc, res.Nodes, allSecrets...)
	res.SkippedSecrets = secrets
	if len(res.Nodes) > 0 {
		return res, secrets, nil
	}
	if firstErr != nil {
		return res, secrets, firstErr
	}
	return res, secrets, NewError(CodeVPNMissingClientConfig)
}

func applyVPNMetaToNodes(meta vpnDocMeta, list []Node) {
	for i := range list {
		if meta.profileName != "" && (list[i].Name == "" || isDefaultTunnelPeerName(list[i])) {
			list[i].Name = meta.profileName
		}
		if meta.cloudMeta != nil {
			cp := *meta.cloudMeta
			list[i].Cloud = &cp
		}
		if list[i].Format == "wg" {
			list[i].Text = renderWgQuickConf(list[i])
		}
	}
}

func parseVPNServerConfigString(raw string, meta vpnDocMeta, vars map[string]string, depth int) (ParseResult, *CloudAPIConfig, []string, error) {
	s := strings.TrimSpace(raw)
	switch {
	case s == "":
		return ParseResult{Format: "vpn"}, nil, nil, NewError(CodeVPNMissingClientConfig)
	case LooksLikeWgQuickConf(s):
		res, secrets, err := parseVPNRawWgQuick(s, vars, meta.dns1, meta.dns2)
		return res, nil, secrets, err
	case looksLikeOpenVPN(s):
		return ParseResult{Format: "vpn"}, nil, nil, NewError(CodeVPNUnsupportedContainer, "type", "openvpn")
	case s[0] == '{' || s[0] == '[':
		v, jerr := decodeJSON([]byte(s))
		if jerr != nil {
			return ParseResult{Format: "vpn"}, nil, nil, jerr
		}
		if looksVPNJSON(v) {
			return parseVPNValueNoBackup(mapOf(v), vars, depth)
		}
		res, secrets, err := parseVPNPlainJSONConfig(v, vars, meta.dns1, meta.dns2)
		return res, nil, secrets, err
	default:
		return ParseResult{Format: "vpn"}, nil, nil, NewError(CodeUnrecognized)
	}
}

func parseVPNServerConfigField(doc map[string]any, meta vpnDocMeta, rawSC any, vars map[string]string, depth int) (ParseResult, *CloudAPIConfig, []string, error) {
	res := ParseResult{Format: "vpn"}
	var (
		cloudCfg *CloudAPIConfig
		secrets  []string
		err      error
	)
	switch sc := rawSC.(type) {
	case string:
		res, cloudCfg, secrets, err = parseVPNServerConfigString(sc, meta, vars, depth)
	case map[string]any:
		if looksVPNJSON(sc) {
			res, cloudCfg, secrets, err = parseVPNValueNoBackup(sc, vars, depth)
		} else {
			res, secrets, err = parseVPNPlainJSONConfig(sc, vars, meta.dns1, meta.dns2)
		}
	default:
		err = NewError(CodeUnrecognized)
	}
	if err == nil && len(res.Nodes) > 0 {
		applyVPNMetaToNodes(meta, res.Nodes)
	}
	allSecrets := collectVPNSecrets(doc, res.Nodes, append(meta.extraSecrets, secrets...)...)
	res.SkippedSecrets = allSecrets
	return res, cloudCfg, allSecrets, err
}

func parseVPNValueNoBackup(doc map[string]any, vars map[string]string, depth int) (ParseResult, *CloudAPIConfig, []string, error) {
	if doc == nil || depth > maxVPNWrapDepth {
		return ParseResult{Format: "vpn"}, nil, nil, NewError(CodeUnrecognized)
	}
	meta := parseVPNDocMeta(doc)
	if containers := listOf(doc["containers"]); len(containers) > 0 {
		res, secrets, err := parseVPNContainersBranch(doc, meta, containers, vars)
		return res, nil, secrets, err
	}
	if doc["serverConfig"] != nil {
		return parseVPNServerConfigField(doc, meta, doc["serverConfig"], vars, depth+1)
	}
	return parseVPNCloudOrAdminBranch(doc, meta)
}

func parseVPNValue(v any, vars map[string]string) (ParseResult, *CloudAPIConfig, []string, error) {
	doc := mapOf(v)
	if doc == nil {
		return ParseResult{Format: "vpn"}, nil, nil, NewError(CodeUnrecognized)
	}
	if rawList := pickAny(doc, "Servers/serversList", "serversList"); rawList != nil {
		res, secrets, err := parseVPNServersBackup(doc, rawList, vars)
		return res, nil, secrets, err
	}
	return parseVPNValueNoBackup(doc, vars, 0)
}

func isOpenHTTPSURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && strings.EqualFold(u.Scheme, "https") && u.Hostname() != ""
}

func buildVPNProfileName(name, desc, countryName, countryCode string) string {
	base := orDefault(name, desc)
	loc := orDefault(countryName, countryCode)
	if loc == "" {
		return base
	}
	if base == "" {
		return loc
	}
	lowerBase := strings.ToLower(base)
	if countryName != "" && strings.Contains(lowerBase, strings.ToLower(countryName)) {
		return base
	}
	if countryCode != "" && strings.Contains(lowerBase, strings.ToLower(countryCode)) {
		return base
	}
	return base + " (" + loc + ")"
}

func shortVPNContainerType(ctype string) string {
	s := strings.TrimPrefix(ctype, "amnezia-")
	if s == "" {
		return ctype
	}
	return s
}

func isAuxiliaryVPNService(short string) bool {
	switch short {
	case "dns", "sftp", "torwebsite":
		return true
	}
	return false
}

func pickContainerObj(cm map[string]any, keys ...string) map[string]any {
	for _, k := range keys {
		if m := mapOf(cm[k]); m != nil {
			return m
		}
	}
	return cm
}

func cleanVPNDNS(raw, fallback string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return fallback
	}
	if ip := net.ParseIP(s); ip != nil {
		return ip.String()
	}
	return fallback
}

func substituteVPNDNS(s, dns1, dns2 string) string {
	if s == "" {
		return s
	}
	out := strings.ReplaceAll(s, "$PRIMARY_DNS", dns1)
	out = strings.ReplaceAll(out, "$SECONDARY_DNS", dns2)
	return out
}

func substituteVPNDNSInValue(v any, dns1, dns2 string, depth int) any {
	if depth > maxJSONDepth || v == nil {
		return v
	}
	switch x := v.(type) {
	case string:
		return substituteVPNDNS(x, dns1, dns2)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = substituteVPNDNSInValue(val, dns1, dns2, depth+1)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = substituteVPNDNSInValue(val, dns1, dns2, depth+1)
		}
		return out
	default:
		return v
	}
}

func lookupVPNVar(vars map[string]string, name string) string {
	if len(vars) == 0 {
		return ""
	}
	name = strings.TrimPrefix(name, "$")
	if v := strings.TrimSpace(vars["$"+name]); v != "" {
		return v
	}
	return strings.TrimSpace(vars[name])
}

func substituteExactVar(val, placeholder, secret string) string {
	if val == "" || secret == "" {
		return val
	}
	if strings.TrimSpace(val) == placeholder {
		return secret
	}
	return val
}

// substituteWGQuickPrivateKey подставляет $WIREGUARD_CLIENT_PRIVATE_KEY строго
// при точном совпадении значения ключа PrivateKey / SecretKey в секции [Interface]
// wg-quick INI, никогда не раскрывая приватный ключ в префиксах/суффиксах,
// комментариях, секции [Peer] или иных полях.
func substituteWGQuickPrivateKey(iniText, privKey string) string {
	if iniText == "" || privKey == "" || !strings.Contains(iniText, "$WIREGUARD_CLIENT_PRIVATE_KEY") {
		return iniText
	}
	lines := strings.Split(iniText, "\n")
	section := ""
	for i, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			continue
		}
		if section != "interface" {
			continue
		}
		eq := strings.IndexByte(rawLine, '=')
		if eq <= 0 {
			continue
		}
		key := normAWGKey(rawLine[:eq])
		if key != "privatekey" && key != "secretkey" {
			continue
		}
		rhs := strings.TrimSpace(stripWgInlineComment(strings.TrimSpace(rawLine[eq+1:])))
		if rhs == "$WIREGUARD_CLIENT_PRIVATE_KEY" {
			lines[i] = rawLine[:eq+1] + " " + privKey
		}
	}
	return strings.Join(lines, "\n")
}

// extractWgQuickExplicitVersion возвращает явно заданное значение ключа Version
// из текста wg-quick INI (пустую строку, если ключ Version не был указан явно).
func extractWgQuickExplicitVersion(iniText string) string {
	ver := ""
	for _, rawLine := range strings.Split(iniText, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		nk := normAWGKey(k)
		if nk == "version" || nk == "protocolversion" {
			if clean := strings.TrimSpace(stripWgInlineComment(strings.TrimSpace(v))); clean != "" {
				ver = clean
			}
		}
	}
	return ver
}

func cleanVPNHost(raw string) (string, bool) {
	h := strings.TrimSpace(raw)
	if h == "" {
		return "", false
	}
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		inner := h[1 : len(h)-1]
		if ip := net.ParseIP(inner); ip != nil && ip.To4() == nil {
			return inner, true
		}
		return "", false
	}
	for _, r := range h {
		if r <= 0x20 || r == 0x7f || strings.ContainsRune(`/?#@[]='"=\`, r) {
			return "", false
		}
	}
	return h, true
}

func parseVPNWGPrefix(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if strings.Contains(s, "/") {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return "", false
		}
		return p.String(), true
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return "", false
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String() + "/32", true
	}
	return addr.String() + "/128", true
}

func parseVPNWGPrefixList(raw any) ([]string, bool) {
	items := strListOf(raw)
	if len(items) == 0 {
		return nil, true
	}
	out := make([]string, 0, len(items))
	for _, it := range items {
		norm, ok := parseVPNWGPrefix(it)
		if !ok {
			return nil, false
		}
		out = append(out, norm)
	}
	return out, true
}

func sanitizeINILine(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// extractWgQuickSecrets собирает секреты из строкового wg-quick INI до разбора,
// чтобы при сбое ParseWgQuickConf они попадали в SkippedSecrets и маскировались.
func extractWgQuickSecrets(iniText string) []string {
	var out []string
	for _, rawLine := range strings.Split(iniText, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch normAWGKey(k) {
		case "privatekey", "secretkey", "presharedkey", "headerprotectionkey":
			val := strings.TrimSpace(stripWgInlineComment(strings.TrimSpace(v)))
			if val != "" && !strings.HasPrefix(val, "$") {
				out = append(out, val)
			}
		}
	}
	return out
}

// substituteXrayClientUUID подставляет $XRAY_CLIENT_UUID строго в поле "id"
// элементов массивов "users" и "clients" внутри JSON-дерева Xray.
func substituteXrayClientUUID(v any, clientUUID string, depth int) {
	if depth > maxJSONDepth || v == nil || clientUUID == "" {
		return
	}
	switch x := v.(type) {
	case map[string]any:
		for _, arrKey := range []string{"users", "clients"} {
			for _, item := range listOf(x[arrKey]) {
				if u := mapOf(item); u != nil {
					if idStr, ok := u["id"].(string); ok && strings.Contains(idStr, "$XRAY_CLIENT_UUID") {
						u["id"] = substituteExactVar(idStr, "$XRAY_CLIENT_UUID", clientUUID)
					}
				}
			}
		}
		for _, child := range x {
			substituteXrayClientUUID(child, clientUUID, depth+1)
		}
	case []any:
		for _, item := range x {
			substituteXrayClientUUID(item, clientUUID, depth+1)
		}
	}
}

var unresolvedVPNPlaceholderRE = regexp.MustCompile(
	`\$(?:WIREGUARD_|XRAY_|AWG_|JUNK_|INIT_PACKET_|RESPONSE_PACKET_|UNDERLOAD_PACKET_|TRANSPORT_PACKET_|SERVER_IP_ADDRESS|PRIMARY_DNS|SECONDARY_DNS)[A-Z0-9_]*`,
)

func hasUnresolvedVPNPlaceholder(s string) bool {
	return unresolvedVPNPlaceholderRE.MatchString(s)
}

func hasUnresolvedVPNPlaceholderInValue(v any, depth int) bool {
	if depth > maxJSONDepth || v == nil {
		return false
	}
	switch x := v.(type) {
	case string:
		return hasUnresolvedVPNPlaceholder(x)
	case map[string]any:
		for _, child := range x {
			if hasUnresolvedVPNPlaceholderInValue(child, depth+1) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if hasUnresolvedVPNPlaceholderInValue(item, depth+1) {
				return true
			}
		}
	}
	return false
}

func decodeVPNAWGLastConfig(rawLC any, dns1, dns2, wgPrivVar string) (lcMap map[string]any, iniText string, secrets []string, missing bool, serr *SourceError) {
	switch v := rawLC.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil, "", nil, true, nil
		}
		s = substituteVPNDNS(s, dns1, dns2)
		if s[0] == '{' {
			decoded, jerr := decodeJSON([]byte(s))
			if jerr != nil {
				return nil, "", nil, false, jerr
			}
			lcMap = mapOf(decoded)
			secrets = append(secrets, credentialValues(lcMap)...)
		} else if LooksLikeWgQuickConf(s) {
			s = substituteWGQuickPrivateKey(s, wgPrivVar)
			secrets = append(secrets, extractWgQuickSecrets(s)...)
			if hasUnresolvedVPNPlaceholder(s) {
				return nil, "", secrets, true, nil
			}
			iniText = s
		} else if hasUnresolvedVPNPlaceholder(s) {
			return nil, "", nil, true, nil
		} else {
			return nil, "", nil, false, NewError(CodeUnrecognized)
		}
	case map[string]any:
		lcMap, _ = substituteVPNDNSInValue(deepCopyMap(v), dns1, dns2, 0).(map[string]any)
		secrets = append(secrets, credentialValues(lcMap)...)
	default:
		return nil, "", nil, false, NewError(CodeUnrecognized)
	}
	if lcMap != nil {
		if cfg := strings.TrimSpace(strOf(lcMap["config"])); cfg != "" {
			cfg = substituteWGQuickPrivateKey(substituteVPNDNS(cfg, dns1, dns2), wgPrivVar)
			secrets = append(secrets, extractWgQuickSecrets(cfg)...)
			if hasUnresolvedVPNPlaceholder(cfg) {
				return nil, "", secrets, true, nil
			}
			iniText = cfg
		}
	}
	return lcMap, iniText, secrets, false, nil
}

func isVPNAWGObfsDisabled(isAWG bool, sub, lcMap map[string]any) bool {
	if isAWG {
		return false
	}
	if b, ok := boolOf(sub["isObfuscationEnabled"]); ok && !b {
		return true
	}
	if lcMap != nil {
		if b, ok := boolOf(lcMap["isObfuscationEnabled"]); ok && !b {
			return true
		}
	}
	return false
}

func resolveVPNCascadeEndpoint(lcMap, sub map[string]any) (string, int, bool) {
	ep := strings.TrimSpace(orDefault(
		pickStr(lcMap, "cascade_endpoint", "cascade-endpoint", "cascadeEndpoint"),
		pickStr(sub, "cascade_endpoint", "cascade-endpoint", "cascadeEndpoint"),
	))
	cPort := pickPositiveInt(lcMap, "cascade_port", "cascade-port", "cascadePort")
	if cPort == 0 {
		cPort = pickPositiveInt(sub, "cascade_port", "cascade-port", "cascadePort")
	}
	if ep == "" {
		return "", 0, false
	}
	if h, pStr, err := net.SplitHostPort(ep); err == nil {
		p, pErr := strconv.Atoi(pStr)
		ch, okH := cleanVPNHost(h)
		if okH && pErr == nil && p >= 1 && p <= 65535 {
			return ch, p, true
		}
		return "", 0, false
	}
	ch, okH := cleanVPNHost(ep)
	if okH && cPort >= 1 && cPort <= 65535 {
		return ch, cPort, true
	}
	return "", 0, false
}

func parseVPNAWGFromINI(iniText string, lcMap, sub map[string]any, dns1, dns2 string, obfsDisabled bool) ([]Node, *SourceError) {
	explicitVer := extractWgQuickExplicitVersion(iniText)
	parsed, err := ParseWgQuickConf(iniText)
	if err != nil {
		var se *SourceError
		if errors.As(err, &se) && se != nil {
			return nil, se
		}
		return nil, NewError(CodeUnrecognized)
	}
	cHost, cPort, hasCascade := resolveVPNCascadeEndpoint(lcMap, sub)
	for i := range parsed {
		wasDefault := isDefaultTunnelPeerName(parsed[i])
		cleanHost, okHost := cleanVPNHost(parsed[i].Host)
		if !okHost {
			return nil, NewError(CodeUnrecognized)
		}
		parsed[i].Host = cleanHost
		if hasCascade {
			parsed[i].Host = cHost
			parsed[i].Port = cPort
		}
		if serr := enrichWGNodeFromMaps(&parsed[i], lcMap, sub, dns1, dns2, obfsDisabled, explicitVer); serr != nil {
			return nil, serr
		}
		if wasDefault {
			parsed[i].Name = TunnelPeerName(parsed[i].Host, i, len(parsed), parsed[i].IsAWG())
		}
		if len(parsed[i].WG.Address) == 0 {
			return nil, wgMissing("Address", "Interface")
		}
	}
	return parsed, nil
}

func resolveVPNAWGMapDNS(lcMap map[string]any, dns1, dns2 string) []string {
	var dnsList []string
	for _, item := range strListOf(lcMap["dns"]) {
		if ip := net.ParseIP(strings.TrimSpace(item)); ip != nil {
			dnsList = append(dnsList, ip.String())
		}
	}
	if len(dnsList) > 0 {
		return dnsList
	}
	d1 := cleanVPNDNS(strOf(lcMap["dns1"]), dns1)
	d2 := cleanVPNDNS(strOf(lcMap["dns2"]), dns2)
	if d1 != "" {
		dnsList = append(dnsList, d1)
	}
	if d2 != "" && d2 != d1 {
		dnsList = append(dnsList, d2)
	}
	return dnsList
}

func pickVPNAWGPrefixes(lcMap, sub map[string]any, keys ...string) ([]string, bool) {
	rawVal := pickAny(lcMap, keys...)
	if rawVal == nil {
		rawVal = pickAny(sub, keys...)
	}
	return parseVPNWGPrefixList(rawVal)
}

func anyUnresolvedVPNPlaceholder(vals ...string) bool {
	for _, s := range vals {
		if hasUnresolvedVPNPlaceholder(s) {
			return true
		}
	}
	return false
}

func extractVPNAWGCredsAndEndpoint(lcMap, sub map[string]any, rootHost, wgPrivVar string) (priv, pub, psk, host string, port int, missing bool, serr *SourceError) {
	priv = substituteExactVar(
		strings.TrimSpace(pickStr(lcMap, "client_priv_key", "client_private_key", "private_key", "privateKey")),
		"$WIREGUARD_CLIENT_PRIVATE_KEY",
		wgPrivVar,
	)
	pub = strings.TrimSpace(pickStr(lcMap, "server_pub_key", "server_public_key", "public_key", "publicKey"))
	psk = strings.TrimSpace(pickStr(lcMap, "psk_key", "preshared_key", "pre_shared_key", "preSharedKey"))
	rawHost := strings.TrimSpace(orDefault(pickStr(lcMap, "hostName", "host_name", "host", "server"), rootHost))
	if priv == "" || pub == "" || anyUnresolvedVPNPlaceholder(priv, pub, psk, rawHost) {
		return "", "", "", "", 0, true, nil
	}
	if !validWgQuickKey(priv) || !validWgQuickKey(pub) || (psk != "" && !validWgQuickKey(psk)) {
		return "", "", "", "", 0, false, NewError(CodeUnrecognized)
	}
	if cHost, cPort, ok := resolveVPNCascadeEndpoint(lcMap, sub); ok {
		return priv, pub, psk, cHost, cPort, false, nil
	}
	cleanH, okHost := cleanVPNHost(rawHost)
	port = intOf(lcMap["port"])
	if port == 0 {
		port = intOf(sub["port"])
	}
	if !okHost || port < 1 || port > 65535 {
		return "", "", "", "", 0, false, NewError(CodeUnrecognized)
	}
	return priv, pub, psk, cleanH, port, false, nil
}

func buildVPNAWGFromMap(lcMap, sub map[string]any, rootHost, dns1, dns2, wgPrivVar string, obfsDisabled bool) ([]Node, bool, *SourceError) {
	if lcMap == nil {
		return nil, true, nil
	}
	priv, pub, psk, host, port, missing, serr := extractVPNAWGCredsAndEndpoint(lcMap, sub, rootHost, wgPrivVar)
	if missing || serr != nil {
		return nil, missing, serr
	}
	if wgPrivVar == "" && hasUnresolvedVPNPlaceholderInValue(lcMap, 0) {
		return nil, true, nil
	}
	if wgPrivVar != "" {
		cp := deepCopyMap(lcMap)
		for _, k := range []string{"client_priv_key", "client_private_key", "private_key", "privateKey"} {
			delete(cp, k)
		}
		if hasUnresolvedVPNPlaceholderInValue(cp, 0) {
			return nil, true, nil
		}
	}
	addrs, okAddrs := pickVPNAWGPrefixes(lcMap, sub, "client_ip", "client_address", "address", "addresses")
	if !okAddrs {
		return nil, false, NewError(CodeUnrecognized)
	}
	if len(addrs) == 0 {
		return nil, false, wgMissing("Address", "Interface")
	}
	allowedIPs, okAllowed := pickVPNAWGPrefixes(lcMap, sub, "allowed_ips", "allowedIPs")
	if !okAllowed {
		return nil, false, NewError(CodeUnrecognized)
	}
	if len(allowedIPs) == 0 {
		allowedIPs = []string{"0.0.0.0/0", "::/0"}
	}
	n := Node{
		Protocol: "wireguard",
		Host:     host,
		Port:     port,
		WG: &WireGuard{
			PrivateKey:    normWGKeyStdBase64(priv),
			PeerPublicKey: normWGKeyStdBase64(pub),
			PreSharedKey:  normWGKeyStdBase64(psk),
			Address:       addrs,
			DNS:           resolveVPNAWGMapDNS(lcMap, dns1, dns2),
			AllowedIPs:    allowedIPs,
		},
		Origin: OriginWGConf,
		Format: "wg",
	}
	if serr := enrichWGNodeFromMaps(&n, lcMap, sub, dns1, dns2, obfsDisabled, ""); serr != nil {
		return nil, false, serr
	}
	n.Name = TunnelPeerName(host, 0, 1, n.IsAWG())
	return []Node{n}, false, nil
}

// extractVPNAWGContainer извлекает узлы из контейнеров amnezia-awg, amnezia-awg2
// и amnezia-wireguard.
func extractVPNAWGContainer(
	cm map[string]any,
	ctype, rootHost, dns1, dns2 string,
	vars map[string]string,
	isAWG bool,
) ([]Node, []string, bool, *SourceError) {
	var sub map[string]any
	if isAWG {
		sub = pickContainerObj(cm, "awg", "amnezia-awg", "amnezia-awg2", ctype)
	} else {
		sub = pickContainerObj(cm, "wireguard", "amnezia-wireguard", ctype)
	}
	rawLC := sub["last_config"]
	if rawLC == nil {
		rawLC = cm["last_config"]
	}
	if rawLC == nil {
		return nil, nil, true, nil
	}

	wgPrivVar := lookupVPNVar(vars, "WIREGUARD_CLIENT_PRIVATE_KEY")
	lcMap, iniText, secrets, missing, serr := decodeVPNAWGLastConfig(rawLC, dns1, dns2, wgPrivVar)
	if missing || serr != nil {
		return nil, secrets, missing, serr
	}
	obfsDisabled := isVPNAWGObfsDisabled(isAWG, sub, lcMap)
	if iniText != "" {
		parsed, err := parseVPNAWGFromINI(iniText, lcMap, sub, dns1, dns2, obfsDisabled)
		return parsed, secrets, false, err
	}
	parsed, missing, serr := buildVPNAWGFromMap(lcMap, sub, rootHost, dns1, dns2, wgPrivVar, obfsDisabled)
	return parsed, secrets, missing, serr
}

var awgJSONKeys = []string{
	"Jc", "jc", "Jmin", "jmin", "Jmax", "jmax",
	"S1", "s1", "S2", "s2", "S3", "s3", "S4", "s4",
	"H1", "h1", "H2", "h2", "H3", "h3", "H4", "h4",
	"I1", "i1", "I2", "i2", "I3", "i3", "I4", "i4", "I5", "i5",
	"J1", "j1", "J2", "j2", "J3", "j3", "Itime", "itime",
	"version", "Version", "protocol_version", "protocol-version", "protocolVersion",
	"header_protection_key", "header-protection-key", "HeaderProtectionKey",
	"content_padding_addition", "content-padding-addition", "ContentPaddingAddition", "cpa", "CPA",
	"random_trailers", "random-trailers", "RandomTrailers",
	"disable_cookies", "disable-cookies", "DisableCookies",
	"rekey_after_time", "rekey-after-time", "RekeyAfterTime", "rekey", "Rekey",
	"rekey_timeout", "rekey-timeout", "RekeyTimeout",
	"reject_after_time", "reject-after-time", "RejectAfterTime",
	"keepalive_timeout", "keepalive-timeout", "KeepaliveTimeout",
	"max_handshake_attempts", "max-handshake-attempts", "MaxHandshakeAttempts",
}

func canonAWGNormKey(nk string) string {
	switch nk {
	case "cpa":
		return "contentpaddingaddition"
	case "rekey":
		return "rekeyaftertime"
	case "protocolversion":
		return "version"
	default:
		return nk
	}
}

func pickPositiveInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if v := intOf(m[k]); v > 0 {
			return v
		}
	}
	return 0
}

func pickTrueBool(m map[string]any, keys ...string) bool {
	for _, k := range keys {
		if b, ok := boolOf(m[k]); ok && b {
			return true
		}
	}
	return false
}

func applySanitizedINIField(dst *string, m map[string]any, keys ...string) *SourceError {
	if *dst != "" {
		return nil
	}
	v := strings.TrimSpace(pickStr(m, keys...))
	if v == "" {
		return nil
	}
	if strings.ContainsAny(v, "\r\n") {
		return NewError(CodeUnrecognized)
	}
	*dst = sanitizeINILine(v)
	return nil
}

func enrichWGNetworkFields(wg *WireGuard, m map[string]any) *SourceError {
	if m == nil {
		return nil
	}
	if len(wg.Address) == 0 {
		if rawAddr := pickAny(m, "client_ip", "client_address", "address", "addresses"); rawAddr != nil {
			addrs, ok := parseVPNWGPrefixList(rawAddr)
			if !ok {
				return NewError(CodeUnrecognized)
			}
			if len(addrs) > 0 {
				wg.Address = addrs
			}
		}
	}
	if wg.MTU == 0 {
		wg.MTU = intOf(m["mtu"])
	}
	if wg.KeepAlive == 0 {
		if rawKA := pickAny(m, "persistent_keep_alive", "persistent_keepalive", "persistent-keepalive", "PersistentKeepalive", "keepalive"); rawKA != nil {
			if ka, ok := parseWGKeepAlive(rawKA); ok && ka > 0 {
				wg.KeepAlive = ka
			}
		}
	}
	if err := applySanitizedINIField(&wg.IPStack, m, "ip_stack", "ip-stack"); err != nil {
		return err
	}
	if err := applySanitizedINIField(&wg.CongestionController, m, "congestion_controller", "congestion-controller"); err != nil {
		return err
	}
	if !wg.RemoteDNSResolve {
		wg.RemoteDNSResolve = pickTrueBool(m, "remote_dns_resolve", "remote-dns-resolve")
	}
	if wg.RefreshServerIPInterval == 0 {
		wg.RefreshServerIPInterval = pickPositiveInt(m, "refresh_server_ip_interval", "refresh-server-ip-interval")
	}
	return nil
}

func seedAWGOptionsFromNode(wg *WireGuard, explicitVer string) (*AWGOptions, map[string]bool) {
	// Переносим существующие AWG-поля узла в AWGOptions и дополняем из JSON.
	// Синтетический ключ "version": 3 из awgOptionsMap не копируем в awg.Version
	// и existing, чтобы не затереть явную версию INI (например "3.1") и не скрыть
	// конфликтную версию ("1.5" / "2.0") из JSON-дополнения.
	awg := &AWGOptions{RawOptions: map[string]any{}}
	existing := make(map[string]bool)
	if explicitVer != "" {
		awg.Version = explicitVer
		existing["version"] = true
	}
	for k, v := range wg.AWG {
		nk := canonAWGNormKey(normAWGKey(k))
		if nk == "version" {
			continue
		}
		existing[nk] = true
		s := strings.TrimSpace(strOf(v))
		if s != "" && !awg.Set(k, s) {
			awg.RawOptions[k] = v
		}
	}
	return awg, existing
}

func mergeAWGJSONMap(awg *AWGOptions, existing map[string]bool, m map[string]any) *SourceError {
	if m == nil {
		return nil
	}
	for _, k := range awgJSONKeys {
		val, ok := m[k]
		if !ok || val == nil {
			continue
		}
		nk := canonAWGNormKey(normAWGKey(k))
		if existing[nk] {
			continue
		}
		s := strings.TrimSpace(strOf(val))
		if s == "" {
			continue
		}
		if strings.ContainsAny(s, "\r\n") {
			return NewError(CodeUnrecognized)
		}
		if awg.Set(k, sanitizeINILine(s)) {
			existing[nk] = true
		}
	}
	return nil
}

// enrichWGNodeFromMaps дополняет WireGuard-узел параметрами Address, MTU, keepalive,
// стека и AmneziaWG из JSON-полей last_config и объекта контейнера.
func enrichWGNodeFromMaps(n *Node, lcMap, sub map[string]any, dns1, dns2 string, obfsDisabled bool, explicitVer string) *SourceError {
	if n.WG == nil {
		return nil
	}
	sources := []map[string]any{lcMap, sub}
	for _, m := range sources {
		if err := enrichWGNetworkFields(n.WG, m); err != nil {
			return err
		}
	}
	if len(n.WG.DNS) == 0 && dns1 != "" {
		n.WG.DNS = []string{dns1}
		if dns2 != "" && dns2 != dns1 {
			n.WG.DNS = append(n.WG.DNS, dns2)
		}
	}
	if obfsDisabled {
		return nil
	}
	awg, existing := seedAWGOptionsFromNode(n.WG, explicitVer)
	for _, m := range sources {
		if err := mergeAWGJSONMap(awg, existing, m); err != nil {
			return err
		}
	}
	if !awg.IsEmpty() {
		n.WG.AWGVersion = InferAWGVersion(awg)
		opt := awgOptionsMap(awg, n.WG.AWGVersion)
		if conflict := ValidateAWGConflict(opt, awg.Version); conflict != nil {
			return conflict
		}
		n.WG.AWG = opt
	}
	return nil
}

// extractVPNXrayContainer извлекает узлы из контейнера amnezia-xray / xray.
func extractVPNXrayContainer(
	cm map[string]any,
	ctype, dns1, dns2 string,
	vars map[string]string,
) ([]Node, []string, bool, *SourceError) {
	sub := pickContainerObj(cm, "xray", "amnezia-xray", ctype)
	rawLC := sub["last_config"]
	if rawLC == nil {
		rawLC = cm["last_config"]
	}
	if rawLC == nil {
		return nil, nil, true, nil
	}

	var lcVal any
	switch v := rawLC.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil, nil, true, nil
		}
		s = substituteVPNDNS(s, dns1, dns2)
		dec, jerr := decodeJSON([]byte(s))
		if jerr != nil {
			if hasUnresolvedVPNPlaceholder(s) {
				return nil, nil, true, nil
			}
			return nil, nil, false, jerr
		}
		lcVal = dec
	case map[string]any:
		lcVal = substituteVPNDNSInValue(deepCopyMap(v), dns1, dns2, 0)
	default:
		return nil, nil, false, NewError(CodeUnrecognized)
	}

	substituteXrayClientUUID(lcVal, lookupVPNVar(vars, "XRAY_CLIENT_UUID"), 0)
	secrets := credentialValues(lcVal)
	if hasUnresolvedVPNPlaceholderInValue(lcVal, 0) {
		return nil, secrets, true, nil
	}

	xres, err := parseXrayValue(lcVal)
	secrets = append(secrets, xres.SkippedSecrets...)
	if err != nil {
		return nil, secrets, false, asSourceError(err)
	}
	if len(xres.Nodes) == 0 {
		return nil, secrets, true, nil
	}
	return xres.Nodes, secrets, false, nil
}

func decodeVPNJSONLastConfig(rawLC any, dns1, dns2 string) (any, bool, *SourceError) {
	switch v := rawLC.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil, true, nil
		}
		s = substituteVPNDNS(s, dns1, dns2)
		dec, jerr := decodeJSON([]byte(s))
		if jerr != nil {
			if hasUnresolvedVPNPlaceholder(s) {
				return nil, true, nil
			}
			return nil, false, jerr
		}
		return dec, false, nil
	case map[string]any:
		return substituteVPNDNSInValue(deepCopyMap(v), dns1, dns2, 0), false, nil
	default:
		return nil, false, NewError(CodeUnrecognized)
	}
}

func buildVPNSSNodeFromMap(lcMap, sub map[string]any, rootHost string) ([]Node, bool, *SourceError) {
	method := strings.TrimSpace(orDefault(pickStr(lcMap, "cipher", "method"), pickStr(sub, "cipher", "method")))
	if method != "" && isRemovedStreamSSCipher(method) {
		return nil, false, NewError(CodeSSCipherRemoved, "type", method)
	}
	pass := strings.TrimSpace(pickStr(lcMap, "password", "pass"))
	if method == "" || pass == "" {
		return nil, true, nil
	}
	rawHost := strings.TrimSpace(orDefault(pickStr(lcMap, "hostName", "host_name", "host", "server"), rootHost))
	host, okHost := cleanVPNHost(rawHost)
	port := intOf(lcMap["port"])
	if port == 0 {
		port = intOf(sub["port"])
	}
	if !okHost || port < 1 || port > 65535 {
		return nil, false, NewError(CodeUnrecognized)
	}
	n := Node{
		Name:     defaultName(host, port),
		Protocol: "shadowsocks",
		Host:     host,
		Port:     port,
		Method:   method,
		Password: pass,
		Origin:   OriginLink,
		Format:   "link",
	}
	n.Text = renderSSLink(n)
	return []Node{n}, false, nil
}

// extractVPNSSContainer извлекает узлы из amnezia-ssxray / amnezia-shadowsocks.
func extractVPNSSContainer(
	cm map[string]any,
	ctype, rootHost, dns1, dns2 string,
	vars map[string]string,
) ([]Node, []string, bool, *SourceError) {
	sub := pickContainerObj(cm, "shadowsocks", "ssxray", "amnezia-shadowsocks", "amnezia-ssxray", ctype)
	rawLC := sub["last_config"]
	if rawLC == nil {
		rawLC = cm["last_config"]
	}
	if rawLC == nil {
		return nil, nil, true, nil
	}
	lcVal, missing, serr := decodeVPNJSONLastConfig(rawLC, dns1, dns2)
	if missing || serr != nil {
		return nil, nil, missing, serr
	}

	substituteXrayClientUUID(lcVal, lookupVPNVar(vars, "XRAY_CLIENT_UUID"), 0)
	secrets := credentialValues(lcVal)
	if hasUnresolvedVPNPlaceholderInValue(lcVal, 0) {
		return nil, secrets, true, nil
	}
	lcMap := mapOf(lcVal)
	if lcMap == nil {
		return nil, secrets, false, NewError(CodeUnrecognized)
	}
	if lcMap["outbounds"] != nil || lcMap["protocol"] != nil {
		xres, err := parseXrayValue(lcVal)
		secrets = append(secrets, xres.SkippedSecrets...)
		if err != nil {
			return nil, secrets, false, asSourceError(err)
		}
		return xres.Nodes, secrets, len(xres.Nodes) == 0, nil
	}
	nodesOut, missing, serr := buildVPNSSNodeFromMap(lcMap, sub, rootHost)
	return nodesOut, secrets, missing, serr
}

// collectAuthSecrets собирает все строковые значения внутри auth_data любой
// вложенности (включая произвольные имена полей в JSON-объекте).
func collectAuthSecrets(v any) []string {
	var out []string
	var walk func(any, int)
	walk = func(cur any, depth int) {
		if depth > maxJSONDepth || cur == nil {
			return
		}
		switch x := cur.(type) {
		case string:
			if s := strings.TrimSpace(x); s != "" {
				out = append(out, s)
			}
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(x[k], depth+1)
			}
		case []any:
			for _, e := range x {
				walk(e, depth+1)
			}
		}
	}
	walk(v, 0)
	return out
}

func collectVPNSecrets(doc map[string]any, extracted []Node, extra ...string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(s string) {
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, s := range credentialValues(doc) {
		add(s)
	}
	for _, s := range extra {
		add(s)
	}
	for _, n := range extracted {
		for _, s := range Secrets(n) {
			add(s)
		}
	}
	return out
}

var wgQuickAWGOrder = []string{
	"version",
	"jc", "jmin", "jmax",
	"s1", "s2", "s3", "s4",
	"h1", "h2", "h3", "h4",
	"i1", "i2", "i3", "i4", "i5",
	"j1", "j2", "j3", "itime",
	"header-protection-key",
	"content-padding-addition",
	"random-trailers",
	"disable-cookies",
	"rekey-after-time",
	"rekey-timeout",
	"reject-after-time",
	"keepalive-timeout",
	"max-handshake-attempts",
}

func cleanINISlice(in []string) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		if c := sanitizeINILine(v); c != "" {
			out = append(out, c)
		}
	}
	return out
}

func writeINILine(b *strings.Builder, key, val string) {
	if val == "" {
		return
	}
	b.WriteString(key)
	b.WriteString(" = ")
	b.WriteString(val)
	b.WriteByte('\n')
}

func writeWgQuickInterfaceHeader(b *strings.Builder, wg *WireGuard) {
	b.WriteString("[Interface]\n")
	writeINILine(b, "PrivateKey", sanitizeINILine(wg.PrivateKey))
	if addrs := cleanINISlice(wg.Address); len(addrs) > 0 {
		writeINILine(b, "Address", strings.Join(addrs, ", "))
	}
	if dns := cleanINISlice(wg.DNS); len(dns) > 0 {
		writeINILine(b, "DNS", strings.Join(dns, ", "))
	}
	if wg.MTU > 0 {
		writeINILine(b, "MTU", strconv.Itoa(wg.MTU))
	}
	writeINILine(b, "ip-stack", sanitizeINILine(wg.IPStack))
	writeINILine(b, "congestion-controller", sanitizeINILine(wg.CongestionController))
	if wg.RemoteDNSResolve {
		b.WriteString("remote-dns-resolve = true\n")
	}
	if wg.RefreshServerIPInterval > 0 {
		writeINILine(b, "refresh-server-ip-interval", strconv.Itoa(wg.RefreshServerIPInterval))
	}
}

func writeWgQuickAWGKV(b *strings.Builder, k string, v any) {
	ck := sanitizeINILine(strings.ReplaceAll(k, "=", ""))
	cs := sanitizeINILine(strOf(v))
	if ck == "" || cs == "" || strings.HasPrefix(ck, "[") || strings.HasPrefix(ck, "#") || strings.HasPrefix(ck, ";") {
		return
	}
	writeINILine(b, ck, cs)
}

func writeWgQuickAWGSection(b *strings.Builder, wg *WireGuard) {
	if len(wg.AWG) == 0 && wg.AWGVersion == "" {
		return
	}
	written := make(map[string]bool)
	if sanitizeINILine(wg.AWGVersion) != "" {
		writeWgQuickAWGKV(b, "version", wg.AWGVersion)
		written["version"] = true
	}
	for _, k := range wgQuickAWGOrder {
		if v, ok := wg.AWG[k]; ok && !written[k] {
			writeWgQuickAWGKV(b, k, v)
			written[k] = true
		}
	}
	var rest []string
	for k := range wg.AWG {
		if !written[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		writeWgQuickAWGKV(b, k, wg.AWG[k])
	}
}

func writeWgQuickPeerSection(b *strings.Builder, n Node) {
	wg := n.WG
	b.WriteString("\n[Peer]\n")
	if name := sanitizeINILine(n.Name); name != "" {
		b.WriteString("# ")
		b.WriteString(name)
		b.WriteByte('\n')
	}
	writeINILine(b, "PublicKey", sanitizeINILine(wg.PeerPublicKey))
	writeINILine(b, "PresharedKey", sanitizeINILine(wg.PreSharedKey))
	allowed := cleanINISlice(wg.AllowedIPs)
	if len(allowed) == 0 {
		allowed = []string{"0.0.0.0/0", "::/0"}
	}
	writeINILine(b, "AllowedIPs", strings.Join(allowed, ", "))
	writeINILine(b, "Endpoint", net.JoinHostPort(sanitizeINILine(n.Host), strconv.Itoa(n.Port)))
	if wg.KeepAlive > 0 {
		writeINILine(b, "PersistentKeepalive", strconv.Itoa(wg.KeepAlive))
	}
}

// renderWgQuickConf строит самодостаточный канонический wg-quick INI для узла
// WireGuard/AmneziaWG, чтобы сохранённый в «Моих узлах» текст содержал все
// дополненные параметры контейнера и редактировался через NodeRaw/PreviewNode.
// Все ключи и значения очищаются от управляющих символов и переводов строк.
func renderWgQuickConf(n Node) string {
	if n.WG == nil {
		return n.Text
	}
	var b strings.Builder
	writeWgQuickInterfaceHeader(&b, n.WG)
	writeWgQuickAWGSection(&b, n.WG)
	writeWgQuickPeerSection(&b, n)
	return strings.TrimRight(b.String(), "\n")
}

func renderSSLink(n Node) string {
	creds := base64.RawURLEncoding.EncodeToString([]byte(n.Method + ":" + n.Password))
	link := "ss://" + creds + "@" + net.JoinHostPort(n.Host, strconv.Itoa(n.Port))
	if n.Name != "" {
		link += "#" + url.PathEscape(n.Name)
	}
	return link
}
