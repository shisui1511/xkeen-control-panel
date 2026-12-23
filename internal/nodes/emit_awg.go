package nodes

import "strings"

// clashAWGOptions готовит карту amnezia-wg-option для Mihomo v1.19.35.
// Проверяет конфликт параметров v3 и v1.5 (CodeAWGV3Conflict), нормализует
// header-protection-key в канонический base64.StdEncoding и пишет целочисленный
// version: 3 строго для диалекта 3.x; для 1.0/1.5/2.0 ключ version удаляется.
func clashAWGOptions(opt map[string]any, awgVersion string) (map[string]any, error) {
	if err := ValidateAWGConflict(opt, awgVersion); err != nil {
		return nil, err
	}
	out := deepCopyMap(opt)
	if hpkUnder, hasUnder := out["header_protection_key"]; hasUnder {
		if _, hasDash := out["header-protection-key"]; !hasDash {
			out["header-protection-key"] = hpkUnder
		}
		delete(out, "header_protection_key")
	}
	if hpk := strOf(out["header-protection-key"]); hpk != "" {
		out["header-protection-key"] = normWGKeyStdBase64(hpk)
	}
	if cpa, hasCPA := out["cpa"]; hasCPA {
		if _, hasFull := out["content-padding-addition"]; !hasFull {
			out["content-padding-addition"] = cpa
		}
		delete(out, "cpa")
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
