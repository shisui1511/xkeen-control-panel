package nodes

import "strings"

var awgNormToClashKey = map[string]string{
	"headerprotectionkey":    "header-protection-key",
	"contentpaddingaddition": "content-padding-addition",
	"cpa":                    "content-padding-addition",
	"randomtrailers":         "random-trailers",
	"disablecookies":         "disable-cookies",
	"rekeyaftertime":         "rekey-after-time",
	"rekey":                  "rekey-after-time",
	"rekeytimeout":           "rekey-timeout",
	"rejectaftertime":        "reject-after-time",
	"keepalivetimeout":       "keepalive-timeout",
	"maxhandshakeattempts":   "max-handshake-attempts",
}

// clashAWGOptions готовит карту amnezia-wg-option для Mihomo v1.19.35.
// Проверяет конфликт параметров v3 и v1.5 (CodeAWGV3Conflict), регистронезависимо
// канонизирует имена ключей с подчёркиваниями/CamelCase и алиасы (cpa, rekey),
// нормализует header-protection-key в канонический base64.StdEncoding и пишет
// целочисленный version: 3 строго для диалекта 3.x; для 1.0/1.5/2.0 ключ version удаляется.
func clashAWGOptions(opt map[string]any, awgVersion string) (map[string]any, error) {
	if err := ValidateAWGConflict(opt, awgVersion); err != nil {
		return nil, err
	}
	ver := strings.ToLower(strings.TrimSpace(awgVersion))
	if ver == "" {
		ver = strings.ToLower(strings.TrimSpace(awgVersionOf(opt)))
	}
	out := make(map[string]any, len(opt))
	for k, v := range opt {
		nk := normAWGKey(k)
		if nk == "version" || nk == "protocolversion" {
			continue
		}
		target := k
		if canon, ok := awgNormToClashKey[nk]; ok {
			target = canon
			if _, exists := out[target]; exists && k != target {
				continue
			}
		}
		out[target] = deepCopy(v)
	}
	if hpk := strOf(out["header-protection-key"]); hpk != "" {
		out["header-protection-key"] = normWGKeyStdBase64(hpk)
	}
	if strings.HasPrefix(ver, "3") || strings.HasPrefix(ver, "v3") {
		out["version"] = 3
	}
	return out, nil
}
