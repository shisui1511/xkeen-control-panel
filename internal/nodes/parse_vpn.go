package nodes

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// UnpackVPNPayload безопасно декодирует контейнер vpn:// или содержимое .vpn:
// принимает открытый JSON, ссылку vpn://<base64> либо чистый base64-блок Qt
// qCompress (4-байтовый big-endian размер или сигнатура API v2 0x000000ff +
// zlib-поток), с фолбэком на сырой zlib. Обе разновидности zip-bomb (заголовок
// больше limit и поддельный малый заголовок со сжатым потоком больше limit)
// отсекаются через io.LimitReader(zr, limit+1).
func UnpackVPNPayload(rawText string, limit int64) ([]byte, *SourceError) {
	if limit <= 0 {
		limit = MaxInputBytes
	}
	s := strings.TrimPrefix(rawText, "\xef\xbb\xbf")
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, NewError(CodeEmptyResponse)
	}
	if s[0] == '{' {
		if int64(len(s)) > limit {
			return nil, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(limit)))
		}
		return []byte(s), nil
	}
	if hasPrefixFold(s, "vpn://") {
		s = s[len("vpn://"):]
	}
	s = strings.Join(strings.Fields(s), "")
	if s == "" {
		return nil, NewError(CodeUnrecognized)
	}
	raw, err := decodeVPNBase64(s)
	if err != nil {
		return nil, NewError(CodeBadBase64)
	}
	return unpackVPNBinary(raw, limit, true)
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

// unpackVPNBinary распаковывает бинарный блок после Base64. При strictVPN == false
// (автодетект сырого base64 без префикса vpn://) проверяет zlib-заголовок до
// проверки 4-байтового размера, чтобы случайный мусор не давал ложный too_large.
func unpackVPNBinary(raw []byte, limit int64, strictVPN bool) ([]byte, *SourceError) {
	if limit <= 0 {
		limit = MaxInputBytes
	}
	if int64(len(raw)) > limit {
		return nil, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(limit)))
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '{' {
		return trimmed, nil
	}
	if len(raw) > 4 {
		if strictVPN || looksLikeZlibHeader(raw[4:]) {
			declared := binary.BigEndian.Uint32(raw[:4])
			if int64(declared) > limit {
				return nil, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(limit)))
			}
			if zr, zerr := zlib.NewReader(bytes.NewReader(raw[4:])); zerr == nil {
				unpacked, rerr := readAllLimited(zr, limit)
				_ = zr.Close()
				if rerr != nil {
					return nil, rerr
				}
				return unpacked, nil
			}
		}
	}
	if strictVPN || looksLikeZlibHeader(raw) {
		if zr, zerr := zlib.NewReader(bytes.NewReader(raw)); zerr == nil {
			unpacked, rerr := readAllLimited(zr, limit)
			_ = zr.Close()
			if rerr != nil {
				return nil, rerr
			}
			return unpacked, nil
		}
	}
	return nil, NewError(CodeUnrecognized)
}

func readAllLimited(r io.Reader, limit int64) ([]byte, *SourceError) {
	unpacked, err := io.ReadAll(io.LimitReader(r, limit+1))
	if int64(len(unpacked)) > limit {
		return nil, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(int(limit)))
	}
	if err != nil {
		return nil, NewError(CodeUnrecognized)
	}
	return unpacked, nil
}

// looksVPNJSON определяет, является ли разобранный JSON контейнером .vpn / vpn://.
func looksVPNJSON(v any) bool {
	m := mapOf(v)
	if m == nil {
		return false
	}
	if m["containers"] != nil || m["config_version"] != nil ||
		m["api_config"] != nil || m["defaultContainer"] != nil {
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
// подстановкой $PRIMARY_DNS, $SECONDARY_DNS и переданных переменных vars
// ($WIREGUARD_CLIENT_PRIVATE_KEY, $XRAY_CLIENT_UUID и т.д.).
// Возвращает ParseResult, опциональный *CloudAPIConfig (для динамического
// открытого HTTPS api_endpoint без локальных containers), список секретов
// контейнера для маскирования и ошибку.
func ParseVPNWithVars(rawText string, limit int64, vars map[string]string) (ParseResult, *CloudAPIConfig, []string, error) {
	unpacked, serr := UnpackVPNPayload(rawText, limit)
	if serr != nil {
		return ParseResult{Format: "vpn"}, nil, nil, serr
	}
	v, jerr := decodeJSON(unpacked)
	if jerr != nil {
		return ParseResult{Format: "vpn"}, nil, nil, jerr
	}
	return parseVPNValue(v, vars)
}

type vpnExtracted struct {
	node     Node
	protoTag string
}

func parseVPNValue(v any, vars map[string]string) (ParseResult, *CloudAPIConfig, []string, error) {
	res := ParseResult{Format: "vpn"}
	doc := mapOf(v)
	if doc == nil {
		return res, nil, nil, NewError(CodeUnrecognized)
	}

	name := strings.TrimSpace(strOf(doc["name"]))
	desc := strings.TrimSpace(strOf(doc["description"]))
	hostName := strings.TrimSpace(pickStr(doc, "hostName", "host_name", "host"))
	dns1 := orDefault(strings.TrimSpace(strOf(doc["dns1"])), "1.1.1.1")
	dns2 := orDefault(strings.TrimSpace(strOf(doc["dns2"])), "1.0.0.1")
	configVersion := intOf(doc["config_version"])
	apiConfig := mapOf(doc["api_config"])

	apiEndpoint := strings.TrimSpace(strOf(doc["api_endpoint"]))
	if apiEndpoint == "" && apiConfig != nil {
		apiEndpoint = strings.TrimSpace(strOf(apiConfig["api_endpoint"]))
	}

	authDataMap := mapOf(doc["auth_data"])
	authDataStr := ""
	if authDataMap == nil {
		authDataStr = strings.TrimSpace(strOf(doc["auth_data"]))
	}
	if authDataMap == nil && apiConfig != nil {
		authDataMap = mapOf(apiConfig["auth_data"])
		if authDataMap == nil && authDataStr == "" {
			authDataStr = strings.TrimSpace(strOf(apiConfig["auth_data"]))
		}
	}

	apiKey := strings.TrimSpace(strOf(doc["api_key"]))
	if apiKey == "" && authDataMap != nil {
		apiKey = strings.TrimSpace(strOf(authDataMap["api_key"]))
	}
	if apiKey == "" && apiConfig != nil {
		apiKey = strings.TrimSpace(strOf(apiConfig["api_key"]))
	}

	userName := strings.TrimSpace(strOf(doc["userName"]))
	password := strings.TrimSpace(strOf(doc["password"]))
	containers := listOf(doc["containers"])

	// Сбор облачных метаданных (CloudMeta).
	serviceType := ""
	serviceProtocol := ""
	userCountryCode := ""
	countryCode := ""
	countryName := ""
	subEndDate := ""
	if apiConfig != nil {
		serviceType = strings.TrimSpace(strOf(apiConfig["service_type"]))
		serviceProtocol = strings.TrimSpace(strOf(apiConfig["service_protocol"]))
		userCountryCode = strings.TrimSpace(strOf(apiConfig["user_country_code"]))
		countryCode = strings.TrimSpace(orDefault(strOf(apiConfig["server_country_code"]), strOf(apiConfig["country_code"])))
		countryName = strings.TrimSpace(orDefault(strOf(apiConfig["server_country_name"]), strOf(apiConfig["country_name"])))
		if sub := mapOf(apiConfig["subscription"]); sub != nil {
			subEndDate = strings.TrimSpace(strOf(sub["end_date"]))
		}
		if subEndDate == "" {
			subEndDate = strings.TrimSpace(strOf(apiConfig["subscription_end_date"]))
		}
	}
	if subEndDate == "" {
		subEndDate = strings.TrimSpace(strOf(doc["subscription_end_date"]))
	}
	if subEndDate == "" {
		if sub := mapOf(doc["subscription"]); sub != nil {
			subEndDate = strings.TrimSpace(strOf(sub["end_date"]))
		}
	}

	var cloudMeta *CloudMeta
	if serviceType != "" || countryCode != "" || countryName != "" || subEndDate != "" {
		cloudMeta = &CloudMeta{
			ServiceType:         serviceType,
			CountryCode:         countryCode,
			CountryName:         countryName,
			SubscriptionEndDate: subEndDate,
		}
	}

	profileName := buildVPNProfileName(name, desc, countryName, countryCode)
	extraSecrets := collectAuthSecrets(doc["auth_data"])
	if apiConfig != nil {
		extraSecrets = append(extraSecrets, collectAuthSecrets(apiConfig["auth_data"])...)
	}
	if apiKey != "" {
		extraSecrets = append(extraSecrets, apiKey)
	}
	if password != "" {
		extraSecrets = append(extraSecrets, password)
	}

	// Ветка A: контейнер с локальными tunnels в containers[].
	if len(containers) > 0 {
		var (
			extracted          []vpnExtracted
			containerHits      int
			missingClientCfg   bool
			firstHardErr       *SourceError
			unsupportedVPN     string
			unsupportedService string
		)
		for _, entry := range containers {
			cm := mapOf(entry)
			if cm == nil {
				continue
			}
			ctype := strings.ToLower(strings.TrimSpace(strOf(cm["container"])))
			if ctype == "" {
				continue
			}
			switch ctype {
			case "amnezia-awg", "amnezia-awg2", "awg":
				nodesOut, cSecrets, missing, hardErr := extractVPNAWGContainer(cm, ctype, hostName, dns1, dns2, vars, true)
				extraSecrets = append(extraSecrets, cSecrets...)
				if missing {
					missingClientCfg = true
				}
				if hardErr != nil {
					if firstHardErr == nil {
						firstHardErr = hardErr
					}
					res.Skipped = append(res.Skipped, skippedFrom(hardErr, 0, profileName, ctype))
					continue
				}
				if len(nodesOut) > 0 {
					containerHits++
					for _, n := range nodesOut {
						extracted = append(extracted, vpnExtracted{node: n, protoTag: "AWG"})
					}
				}
			case "amnezia-wireguard", "wireguard":
				nodesOut, cSecrets, missing, hardErr := extractVPNAWGContainer(cm, ctype, hostName, dns1, dns2, vars, false)
				extraSecrets = append(extraSecrets, cSecrets...)
				if missing {
					missingClientCfg = true
				}
				if hardErr != nil {
					if firstHardErr == nil {
						firstHardErr = hardErr
					}
					res.Skipped = append(res.Skipped, skippedFrom(hardErr, 0, profileName, ctype))
					continue
				}
				if len(nodesOut) > 0 {
					containerHits++
					for _, n := range nodesOut {
						extracted = append(extracted, vpnExtracted{node: n, protoTag: "WG"})
					}
				}
			case "amnezia-xray", "xray":
				nodesOut, cSecrets, missing, hardErr := extractVPNXrayContainer(cm, ctype, dns1, dns2, vars)
				extraSecrets = append(extraSecrets, cSecrets...)
				if missing {
					missingClientCfg = true
				}
				if hardErr != nil {
					if firstHardErr == nil {
						firstHardErr = hardErr
					}
					res.Skipped = append(res.Skipped, skippedFrom(hardErr, 0, profileName, ctype))
					continue
				}
				if len(nodesOut) > 0 {
					containerHits++
					for _, n := range nodesOut {
						extracted = append(extracted, vpnExtracted{node: n, protoTag: "Xray"})
					}
				}
			case "amnezia-ssxray", "ssxray", "amnezia-shadowsocks", "shadowsocks":
				nodesOut, cSecrets, missing, hardErr := extractVPNSSContainer(cm, ctype, hostName, dns1, dns2, vars)
				extraSecrets = append(extraSecrets, cSecrets...)
				if missing {
					missingClientCfg = true
				}
				if hardErr != nil {
					if firstHardErr == nil {
						firstHardErr = hardErr
					}
					res.Skipped = append(res.Skipped, skippedFrom(hardErr, 0, profileName, ctype))
					continue
				}
				if len(nodesOut) > 0 {
					containerHits++
					for _, n := range nodesOut {
						extracted = append(extracted, vpnExtracted{node: n, protoTag: "SS"})
					}
				}
			default:
				short := shortVPNContainerType(ctype)
				if isAuxiliaryVPNService(short) {
					if unsupportedService == "" {
						unsupportedService = short
					}
				} else if unsupportedVPN == "" {
					unsupportedVPN = short
				}
			}
		}

		multiContainer := containerHits > 1
		for i := range extracted {
			item := &extracted[i]
			n := item.node
			if profileName != "" {
				n.Name = profileName
				if multiContainer {
					n.Name += " (" + item.protoTag + ")"
				}
			} else if multiContainer && n.Name != "" {
				n.Name += " (" + item.protoTag + ")"
			}
			if cloudMeta != nil {
				cp := *cloudMeta
				n.Cloud = &cp
			}
			switch n.Format {
			case "wg":
				n.Text = renderWgQuickConf(n)
			case "link":
				if n.Protocol == "shadowsocks" {
					n.Text = renderSSLink(n)
				}
			}
			res.Nodes = append(res.Nodes, n)
			if len(res.Nodes) > maxNodes {
				secrets := collectVPNSecrets(doc, res.Nodes, extraSecrets...)
				res.SkippedSecrets = secrets
				return res, nil, secrets, NewError(CodeTooLarge)
			}
		}

		secrets := collectVPNSecrets(doc, res.Nodes, extraSecrets...)
		res.SkippedSecrets = secrets
		if len(res.Nodes) > 0 {
			return res, nil, secrets, nil
		}
		if firstHardErr != nil {
			return res, nil, secrets, firstHardErr
		}
		if missingClientCfg || (userName != "" && password != "") {
			return res, nil, secrets, NewError(CodeVPNMissingClientConfig)
		}
		if unsupportedVPN != "" {
			return res, nil, secrets, NewError(CodeVPNUnsupportedContainer, "type", unsupportedVPN)
		}
		if unsupportedService != "" {
			return res, nil, secrets, NewError(CodeVPNUnsupportedContainer, "type", unsupportedService)
		}
		return res, nil, secrets, NewError(CodeVPNMissingClientConfig)
	}

	// Ветка B: без containers[] — облачные токены API v1/v2 или админ-шаблон.
	secrets := collectVPNSecrets(doc, nil, extraSecrets...)
	res.SkippedSecrets = secrets

	if configVersion == 1 {
		return res, nil, secrets, NewError(CodeVPNLegacyAPIV1EOL)
	}
	if configVersion == 2 || apiConfig != nil || doc["auth_data"] != nil || apiEndpoint != "" {
		if isOpenHTTPSURL(apiEndpoint) {
			var authCopy map[string]any
			if authDataMap != nil {
				authCopy = deepCopyMap(authDataMap)
			} else if authDataStr != "" {
				authCopy = map[string]any{"raw": authDataStr}
			}
			cloudCfg := &CloudAPIConfig{
				APIEndpoint:         apiEndpoint,
				ServiceType:         serviceType,
				ServiceProtocol:     serviceProtocol,
				UserCountryCode:     userCountryCode,
				ServerCountryCode:   countryCode,
				ServerCountryName:   countryName,
				SubscriptionEndDate: subEndDate,
				Name:                profileName,
				AuthData:            authCopy,
				APIKey:              apiKey,
			}
			return res, cloudCfg, secrets, nil
		}
		return res, nil, secrets, NewError(CodeVPNCloudActivationRequired)
	}
	if userName != "" && password != "" {
		return res, nil, secrets, NewError(CodeVPNMissingClientConfig)
	}
	if hostName != "" {
		return res, nil, secrets, NewError(CodeVPNMissingClientConfig)
	}
	return res, nil, secrets, NewError(CodeUnrecognized)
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

func substituteVPNVars(s, dns1, dns2 string, vars map[string]string) string {
	if s == "" {
		return s
	}
	out := strings.ReplaceAll(s, "$PRIMARY_DNS", dns1)
	out = strings.ReplaceAll(out, "$SECONDARY_DNS", dns2)
	if len(vars) == 0 {
		return out
	}
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	for _, k := range keys {
		placeholder := k
		if !strings.HasPrefix(placeholder, "$") {
			placeholder = "$" + placeholder
		}
		out = strings.ReplaceAll(out, placeholder, vars[k])
	}
	return out
}

func hasUnresolvedVPNPlaceholder(s string) bool {
	return strings.Contains(s, "$WIREGUARD_CLIENT_PRIVATE_KEY") ||
		strings.Contains(s, "$XRAY_CLIENT_UUID")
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

	var (
		lcMap   map[string]any
		iniText string
		secrets []string
	)
	switch v := rawLC.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil, nil, true, nil
		}
		s = substituteVPNVars(s, dns1, dns2, vars)
		if hasUnresolvedVPNPlaceholder(s) {
			return nil, nil, true, nil
		}
		if s[0] == '{' {
			decoded, jerr := decodeJSON([]byte(s))
			if jerr != nil {
				return nil, nil, false, jerr
			}
			lcMap = mapOf(decoded)
			secrets = append(secrets, credentialValues(lcMap)...)
		} else if LooksLikeWgQuickConf(s) {
			iniText = s
		} else {
			return nil, nil, false, NewError(CodeUnrecognized)
		}
	case map[string]any:
		lcMap = v
		secrets = append(secrets, credentialValues(lcMap)...)
	default:
		return nil, nil, false, NewError(CodeUnrecognized)
	}

	if lcMap != nil {
		if cfg := strings.TrimSpace(strOf(lcMap["config"])); cfg != "" {
			cfg = substituteVPNVars(cfg, dns1, dns2, vars)
			if hasUnresolvedVPNPlaceholder(cfg) {
				return nil, secrets, true, nil
			}
			iniText = cfg
		}
	}

	// Явный флаг отключения обфускации для чистого wireguard.
	obfsDisabled := false
	if !isAWG {
		if b, ok := boolOf(sub["isObfuscationEnabled"]); ok && !b {
			obfsDisabled = true
		}
		if lcMap != nil {
			if b, ok := boolOf(lcMap["isObfuscationEnabled"]); ok && !b {
				obfsDisabled = true
			}
		}
	}

	if iniText != "" {
		parsed, err := ParseWgQuickConf(iniText)
		if err != nil {
			var se *SourceError
			if errors.As(err, &se) && se != nil {
				return nil, secrets, false, se
			}
			return nil, secrets, false, NewError(CodeUnrecognized)
		}
		for i := range parsed {
			if serr := enrichWGNodeFromMaps(&parsed[i], lcMap, sub, dns1, dns2, obfsDisabled); serr != nil {
				return nil, secrets, false, serr
			}
		}
		return parsed, secrets, false, nil
	}

	// Прямая сборка из структурных полей last_config без wg-quick INI.
	if lcMap == nil {
		return nil, secrets, true, nil
	}
	priv := substituteVPNVars(strings.TrimSpace(pickStr(lcMap, "client_priv_key", "client_private_key", "private_key", "privateKey")), dns1, dns2, vars)
	pub := substituteVPNVars(strings.TrimSpace(pickStr(lcMap, "server_pub_key", "server_public_key", "public_key", "publicKey")), dns1, dns2, vars)
	psk := substituteVPNVars(strings.TrimSpace(pickStr(lcMap, "psk_key", "preshared_key", "pre_shared_key", "preSharedKey")), dns1, dns2, vars)
	if hasUnresolvedVPNPlaceholder(priv) || priv == "" || pub == "" {
		return nil, secrets, true, nil
	}
	if !validWgQuickKey(priv) || !validWgQuickKey(pub) || (psk != "" && !validWgQuickKey(psk)) {
		return nil, secrets, false, NewError(CodeUnrecognized)
	}
	host := strings.TrimSpace(orDefault(pickStr(lcMap, "hostName", "host_name", "host", "server"), rootHost))
	port := intOf(lcMap["port"])
	if port == 0 {
		port = intOf(sub["port"])
	}
	if host == "" || port < 1 || port > 65535 {
		return nil, secrets, false, NewError(CodeUnrecognized)
	}

	var addrs []string
	for _, rawAddr := range splitList(pickStr(lcMap, "client_ip", "client_address", "address")) {
		if norm := normalizeWgQuickAddress(rawAddr); norm != "" {
			addrs = append(addrs, norm)
		}
	}
	allowedIPs := strListOf(lcMap["allowed_ips"])
	if len(allowedIPs) == 0 {
		allowedIPs = []string{"0.0.0.0/0", "::/0"}
	}
	var dnsList []string
	if d := strListOf(lcMap["dns"]); len(d) > 0 {
		dnsList = d
	} else {
		d1 := orDefault(strings.TrimSpace(strOf(lcMap["dns1"])), dns1)
		d2 := orDefault(strings.TrimSpace(strOf(lcMap["dns2"])), dns2)
		if d1 != "" {
			dnsList = append(dnsList, d1)
		}
		if d2 != "" && d2 != d1 {
			dnsList = append(dnsList, d2)
		}
	}

	n := Node{
		Name:     WgQuickPeerName(host, 0, 1),
		Protocol: "wireguard",
		Host:     host,
		Port:     port,
		WG: &WireGuard{
			PrivateKey:    normWGKeyStdBase64(priv),
			PeerPublicKey: normWGKeyStdBase64(pub),
			PreSharedKey:  normWGKeyStdBase64(psk),
			Address:       addrs,
			DNS:           dnsList,
			AllowedIPs:    allowedIPs,
		},
		Origin: OriginWGConf,
		Format: "wg",
	}
	if serr := enrichWGNodeFromMaps(&n, lcMap, sub, dns1, dns2, obfsDisabled); serr != nil {
		return nil, secrets, false, serr
	}
	return []Node{n}, secrets, false, nil
}

// enrichWGNodeFromMaps дополняет WireGuard-узел параметрами MTU, keepalive,
// стека и AmneziaWG из JSON-полей last_config и объекта контейнера.
func enrichWGNodeFromMaps(n *Node, lcMap, sub map[string]any, dns1, dns2 string, obfsDisabled bool) *SourceError {
	if n.WG == nil {
		return nil
	}
	sources := []map[string]any{lcMap, sub}
	for _, m := range sources {
		if m == nil {
			continue
		}
		if n.WG.MTU == 0 {
			if mtu := intOf(m["mtu"]); mtu > 0 {
				n.WG.MTU = mtu
			}
		}
		if n.WG.KeepAlive == 0 {
			for _, k := range []string{"persistent_keep_alive", "persistent_keepalive", "persistent-keepalive", "keepalive"} {
				if ka := intOf(m[k]); ka > 0 {
					n.WG.KeepAlive = ka
					break
				}
			}
		}
		if n.WG.IPStack == "" {
			n.WG.IPStack = strings.TrimSpace(pickStr(m, "ip_stack", "ip-stack"))
		}
		if n.WG.CongestionController == "" {
			n.WG.CongestionController = strings.TrimSpace(pickStr(m, "congestion_controller", "congestion-controller"))
		}
		if !n.WG.RemoteDNSResolve {
			for _, k := range []string{"remote_dns_resolve", "remote-dns-resolve"} {
				if b, ok := boolOf(m[k]); ok && b {
					n.WG.RemoteDNSResolve = true
					break
				}
			}
		}
		if n.WG.RefreshServerIPInterval == 0 {
			for _, k := range []string{"refresh_server_ip_interval", "refresh-server-ip-interval"} {
				if v := intOf(m[k]); v > 0 {
					n.WG.RefreshServerIPInterval = v
					break
				}
			}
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

	// Переносим существующие AWG-поля узла в AWGOptions и дополняем из JSON.
	awg := &AWGOptions{RawOptions: map[string]any{}}
	for k, v := range n.WG.AWG {
		s := strings.TrimSpace(strOf(v))
		if s == "" {
			continue
		}
		if !awg.Set(k, s) {
			awg.RawOptions[k] = v
		}
	}
	if awg.Version == "" && n.WG.AWGVersion != "" {
		// Не фиксируем выведенную версию поверх новых JSON-полей, чтобы DetectWireGuardDialect
		// пересчитал диалект, если JSON добавил v2/v3 поля.
	}

	awgJSONKeys := []string{
		"Jc", "jc", "Jmin", "jmin", "Jmax", "jmax",
		"S1", "s1", "S2", "s2", "S3", "s3", "S4", "s4",
		"H1", "h1", "H2", "h2", "H3", "h3", "H4", "h4",
		"I1", "i1", "I2", "i2", "I3", "i3", "I4", "i4", "I5", "i5",
		"J1", "j1", "J2", "j2", "J3", "j3", "Itime", "itime",
		"version", "Version",
		"header_protection_key", "header-protection-key", "HeaderProtectionKey",
		"content_padding_addition", "content-padding-addition", "ContentPaddingAddition", "cpa", "CPA",
		"random_trailers", "random-trailers", "RandomTrailers",
		"disable_cookies", "disable-cookies", "DisableCookies",
		"rekey_after_time", "rekey-after-time", "RekeyAfterTime",
		"rekey_timeout", "rekey-timeout", "RekeyTimeout",
		"reject_after_time", "reject-after-time", "RejectAfterTime",
		"keepalive_timeout", "keepalive-timeout", "KeepaliveTimeout",
		"max_handshake_attempts", "max-handshake-attempts", "MaxHandshakeAttempts",
	}
	existing := make(map[string]bool, len(n.WG.AWG))
	for k := range n.WG.AWG {
		existing[normAWGKey(k)] = true
	}
	for _, m := range sources {
		if m == nil {
			continue
		}
		for _, k := range awgJSONKeys {
			val, ok := m[k]
			if !ok || val == nil {
				continue
			}
			nk := normAWGKey(k)
			if existing[nk] {
				continue
			}
			s := strings.TrimSpace(strOf(val))
			if s == "" {
				continue
			}
			if awg.Set(k, s) {
				existing[nk] = true
			}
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

	var data []byte
	switch v := rawLC.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil, nil, true, nil
		}
		s = substituteVPNVars(s, dns1, dns2, vars)
		if hasUnresolvedVPNPlaceholder(s) {
			return nil, nil, true, nil
		}
		data = []byte(s)
	case map[string]any:
		raw := marshalIndent(v)
		raw = substituteVPNVars(raw, dns1, dns2, vars)
		if hasUnresolvedVPNPlaceholder(raw) {
			return nil, nil, true, nil
		}
		data = []byte(raw)
	default:
		return nil, nil, false, NewError(CodeUnrecognized)
	}

	xres, err := ParseXray(data)
	secrets := append([]string(nil), xres.SkippedSecrets...)
	if err != nil {
		return nil, secrets, false, asSourceError(err)
	}
	if len(xres.Nodes) == 0 {
		return nil, secrets, true, nil
	}
	return xres.Nodes, secrets, false, nil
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

	var (
		rawStr string
		lcVal  any
	)
	switch v := rawLC.(type) {
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil, nil, true, nil
		}
		s = substituteVPNVars(s, dns1, dns2, vars)
		if hasUnresolvedVPNPlaceholder(s) {
			return nil, nil, true, nil
		}
		rawStr = s
		dec, jerr := decodeJSON([]byte(s))
		if jerr != nil {
			return nil, nil, false, jerr
		}
		lcVal = dec
	case map[string]any:
		rawStr = substituteVPNVars(marshalIndent(v), dns1, dns2, vars)
		if hasUnresolvedVPNPlaceholder(rawStr) {
			return nil, nil, true, nil
		}
		dec, jerr := decodeJSON([]byte(rawStr))
		if jerr != nil {
			return nil, nil, false, jerr
		}
		lcVal = dec
	default:
		return nil, nil, false, NewError(CodeUnrecognized)
	}

	secrets := credentialValues(lcVal)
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
		if len(xres.Nodes) == 0 {
			return nil, secrets, true, nil
		}
		return xres.Nodes, secrets, false, nil
	}

	method := strings.TrimSpace(pickStr(lcMap, "cipher", "method"))
	if method == "" {
		method = strings.TrimSpace(pickStr(sub, "cipher", "method"))
	}
	if method != "" && isRemovedStreamSSCipher(method) {
		return nil, secrets, false, NewError(CodeSSCipherRemoved, "type", method)
	}
	pass := strings.TrimSpace(pickStr(lcMap, "password", "pass"))
	if method == "" || pass == "" {
		return nil, secrets, true, nil
	}
	host := strings.TrimSpace(orDefault(pickStr(lcMap, "hostName", "host_name", "host", "server"), rootHost))
	port := intOf(lcMap["port"])
	if port == 0 {
		port = intOf(sub["port"])
	}
	if host == "" || port < 1 || port > 65535 {
		return nil, secrets, false, NewError(CodeUnrecognized)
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
	return []Node{n}, secrets, false, nil
}

// collectAuthSecrets собирает все строковые значения внутри auth_data любой
// вложенности (включая произвольные имена полей в JSON-объекте).
func collectAuthSecrets(v any) []string {
	var out []string
	var walk func(any, int)
	walk = func(cur any, depth int) {
		if depth > 8 || cur == nil {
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

// renderWgQuickConf строит самодостаточный канонический wg-quick INI для узла
// WireGuard/AmneziaWG, чтобы сохранённый в «Моих узлах» текст содержал все
// дополненные параметры контейнера и редактировался через NodeRaw/PreviewNode.
func renderWgQuickConf(n Node) string {
	if n.WG == nil {
		return n.Text
	}
	wg := n.WG
	var b strings.Builder
	b.WriteString("[Interface]\n")
	if wg.PrivateKey != "" {
		b.WriteString("PrivateKey = ")
		b.WriteString(wg.PrivateKey)
		b.WriteByte('\n')
	}
	if len(wg.Address) > 0 {
		b.WriteString("Address = ")
		b.WriteString(strings.Join(wg.Address, ", "))
		b.WriteByte('\n')
	}
	if len(wg.DNS) > 0 {
		b.WriteString("DNS = ")
		b.WriteString(strings.Join(wg.DNS, ", "))
		b.WriteByte('\n')
	}
	if wg.MTU > 0 {
		b.WriteString("MTU = ")
		b.WriteString(strconv.Itoa(wg.MTU))
		b.WriteByte('\n')
	}
	if wg.IPStack != "" {
		b.WriteString("ip-stack = ")
		b.WriteString(wg.IPStack)
		b.WriteByte('\n')
	}
	if wg.CongestionController != "" {
		b.WriteString("congestion-controller = ")
		b.WriteString(wg.CongestionController)
		b.WriteByte('\n')
	}
	if wg.RemoteDNSResolve {
		b.WriteString("remote-dns-resolve = true\n")
	}
	if wg.RefreshServerIPInterval > 0 {
		b.WriteString("refresh-server-ip-interval = ")
		b.WriteString(strconv.Itoa(wg.RefreshServerIPInterval))
		b.WriteByte('\n')
	}
	if len(wg.AWG) > 0 {
		order := []string{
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
		written := make(map[string]bool, len(wg.AWG))
		writeKV := func(k string, v any) {
			s := strings.TrimSpace(strOf(v))
			if s == "" {
				return
			}
			b.WriteString(k)
			b.WriteString(" = ")
			b.WriteString(s)
			b.WriteByte('\n')
		}
		for _, k := range order {
			if v, ok := wg.AWG[k]; ok {
				writeKV(k, v)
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
			writeKV(k, wg.AWG[k])
		}
	}

	b.WriteString("\n[Peer]\n")
	if n.Name != "" {
		b.WriteString("# ")
		b.WriteString(strings.ReplaceAll(strings.ReplaceAll(n.Name, "\r", " "), "\n", " "))
		b.WriteByte('\n')
	}
	if wg.PeerPublicKey != "" {
		b.WriteString("PublicKey = ")
		b.WriteString(wg.PeerPublicKey)
		b.WriteByte('\n')
	}
	if wg.PreSharedKey != "" {
		b.WriteString("PresharedKey = ")
		b.WriteString(wg.PreSharedKey)
		b.WriteByte('\n')
	}
	allowed := wg.AllowedIPs
	if len(allowed) == 0 {
		allowed = []string{"0.0.0.0/0", "::/0"}
	}
	b.WriteString("AllowedIPs = ")
	b.WriteString(strings.Join(allowed, ", "))
	b.WriteByte('\n')
	b.WriteString("Endpoint = ")
	b.WriteString(net.JoinHostPort(n.Host, strconv.Itoa(n.Port)))
	b.WriteByte('\n')
	if wg.KeepAlive > 0 {
		b.WriteString("PersistentKeepalive = ")
		b.WriteString(strconv.Itoa(wg.KeepAlive))
		b.WriteByte('\n')
	}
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
