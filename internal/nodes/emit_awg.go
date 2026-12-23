package nodes

import "strings"

var awgCanonicalClashKeys = map[string]string{
	"header_protection_key":    "header-protection-key",
	"content_padding_addition": "content-padding-addition",
	"cpa":                      "content-padding-addition",
	"random_trailers":          "random-trailers",
	"disable_cookies":          "disable-cookies",
	"rekey_after_time":         "rekey-after-time",
	"rekey":                    "rekey-after-time",
	"rekey_timeout":            "rekey-timeout",
	"reject_after_time":        "reject-after-time",
	"keepalive_timeout":        "keepalive-timeout",
	"max_handshake_attempts":   "max-handshake-attempts",
}

// clashAWGOptions готовит карту amnezia-wg-option для Mihomo v1.19.35.
// Проверяет конфликт параметров v3 и v1.5 (CodeAWGV3Conflict), канонизирует
// имена ключей с подчёркиваниями и алиасы (cpa, rekey), нормализует
// header-protection-key в канонический base64.StdEncoding и пишет целочисленный
// version: 3 строго для диалекта 3.x; для 1.0/1.5/2.0 ключ version удаляется.
func clashAWGOptions(opt map[string]any, awgVersion string) (map[string]any, error) {
	if err := ValidateAWGConflict(opt, awgVersion); err != nil {
		return nil, err
	}
	out := deepCopyMap(opt)
	for alias, canonical := range awgCanonicalClashKeys {
		if val, hasAlias := out[alias]; hasAlias {
			if _, hasCanonical := out[canonical]; !hasCanonical {
				out[canonical] = val
			}
			delete(out, alias)
		}
	}
	if hpk := strOf(out["header-protection-key"]); hpk != "" {
		out["header-protection-key"] = normWGKeyStdBase64(hpk)
	}
	ver := strings.ToLower(strings.TrimSpace(awgVersion))
	if ver == "" {
		ver = strings.ToLower(strings.TrimSpace(awgVersionOf(out)))
	}
	if strings.HasPrefix(ver, "3") || strings.HasPrefix(ver, "v3") {
		out["version"] = 3
	} else {
		delete(out, "version")
	}
	return out, nil
}
