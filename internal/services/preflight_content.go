package services

import (
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"gopkg.in/yaml.v3"
)

// isMihomoAwg31Supported checks if Mihomo core version supports AmneziaWG 3.1 options.
// Minimum required version is 1.19.30.
func isMihomoAwg31Supported(version string) bool {
	if version == "" {
		return false
	}
	clean := strings.TrimSpace(version)
	clean = strings.TrimPrefix(clean, "v")
	clean = strings.TrimPrefix(clean, "V")

	parts := strings.Split(clean, ".")
	if len(parts) < 2 {
		return false
	}
	major, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	minor, err := strconv.Atoi(parts[1])
	if err != nil {
		return false
	}
	patch := 0
	if len(parts) > 2 {
		patchStr := parts[2]
		for i, r := range patchStr {
			if r < '0' || r > '9' {
				patchStr = patchStr[:i]
				break
			}
		}
		if p, err := strconv.Atoi(patchStr); err == nil {
			patch = p
		}
	}

	if major > 1 {
		return true
	}
	if major == 1 {
		if minor > 19 {
			return true
		}
		if minor == 19 {
			return patch >= 30
		}
	}
	return false
}

// ValidateConfigContent performs 6-stage semantic preflight validation over raw config content.
// It is a pure function: no file I/O, no network calls, no subprocess execution.
// Soft gate: Valid is always true, Errors is always empty, issues are collected in Warnings.
func ValidateConfigContent(kernel string, filename string, content string, kernelVersion ...string) PreflightResult {
	result := PreflightResult{
		Valid:    true,
		Errors:   []PreflightIssue{},
		Warnings: []PreflightIssue{},
	}

	var installedVersion string
	if len(kernelVersion) > 0 {
		installedVersion = strings.TrimSpace(kernelVersion[0])
	}

	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		result.Warnings = append(result.Warnings, PreflightIssue{
			Code:    "preflight.syntax",
			Message: "Configuration content is empty",
		})
		return result
	}

	kernel = strings.ToLower(kernel)
	baseFilename := filename
	if idx := strings.LastIndex(filename, "/"); idx >= 0 {
		baseFilename = filename[idx+1:]
	}

	var data map[string]interface{}

	// -------------------------------------------------------------------------
	// Step 1: Syntax Validation (preflight.syntax)
	// -------------------------------------------------------------------------
	if kernel == "mihomo" {
		err := yaml.Unmarshal([]byte(content), &data)
		if err != nil || data == nil {
			result.Warnings = append(result.Warnings, PreflightIssue{
				Code:    "preflight.syntax",
				Message: "Syntax error in YAML configuration",
			})
			return result
		}
	} else if kernel == "xray" {
		// Xray reads its configs as JSONC: the syntax check must accept comments too.
		err := json.Unmarshal([]byte(StripJSONComments(content)), &data)
		if err != nil || data == nil {
			result.Warnings = append(result.Warnings, PreflightIssue{
				Code:    "preflight.syntax",
				Message: "Syntax error in JSON configuration",
			})
			return result
		}
	} else {
		// Unknown kernel
		return result
	}

	// -------------------------------------------------------------------------
	// Step 2: Remnawave Headers must be list (preflight.header_not_list) [Mihomo only]
	// -------------------------------------------------------------------------
	if kernel == "mihomo" {
		validateRemnawaveHeaders(data, &result)
	}

	// -------------------------------------------------------------------------
	// Step 3: DNS Loop Protection (preflight.dns_loop) [Mihomo only]
	// -------------------------------------------------------------------------
	if kernel == "mihomo" {
		validateDNSLoop(data, &result)
	}

	// -------------------------------------------------------------------------
	// Step 4: DNS-over-VLESS Bypass (preflight.dns_over_vless)
	// -------------------------------------------------------------------------
	validateDNSOverVless(kernel, baseFilename, data, &result)

	// -------------------------------------------------------------------------
	// Step 5: LAN and RDP Bypass (preflight.lan_rdp)
	// -------------------------------------------------------------------------
	validateLanRdp(kernel, baseFilename, data, &result)

	// -------------------------------------------------------------------------
	// Step 6: Service Port Conflicts & TProxy/Hybrid Mode (preflight.port_conflict)
	// -------------------------------------------------------------------------
	validatePortConflicts(kernel, baseFilename, data, &result)

	// -------------------------------------------------------------------------
	// Step 7: AmneziaWG obfuscation options check (preflight.awg_flat_fields) [Mihomo only]
	// -------------------------------------------------------------------------
	if kernel == "mihomo" {
		validateAmneziaWgOptions(data, &result, installedVersion)
	}

	return result
}

// -----------------------------------------------------------------------------
// Step 2: Remnawave Headers
// -----------------------------------------------------------------------------
func validateRemnawaveHeaders(data map[string]interface{}, res *PreflightResult) {
	rawProviders, ok := data["proxy-providers"]
	if !ok || rawProviders == nil {
		return
	}
	providersMap, ok := rawProviders.(map[string]interface{})
	if !ok {
		return
	}

	// Sort keys for deterministic output
	providerNames := make([]string, 0, len(providersMap))
	for name := range providersMap {
		providerNames = append(providerNames, name)
	}
	sort.Strings(providerNames)

	for _, name := range providerNames {
		pObj, ok := providersMap[name].(map[string]interface{})
		if !ok {
			continue
		}
		rawHeader, ok := pObj["header"]
		if !ok || rawHeader == nil {
			continue
		}
		if _, isString := rawHeader.(string); isString {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.header_not_list",
				Message: fmt.Sprintf("Proxy provider %q header is a string; Mihomo requires a map of string lists", name),
			})
			continue
		}
		headerMap, ok := rawHeader.(map[string]interface{})
		if !ok {
			continue
		}

		headerKeys := make([]string, 0, len(headerMap))
		for k := range headerMap {
			headerKeys = append(headerKeys, k)
		}
		sort.Strings(headerKeys)

		for _, hName := range headerKeys {
			val := headerMap[hName]
			if _, isString := val.(string); isString {
				res.Warnings = append(res.Warnings, PreflightIssue{
					Code:    "preflight.header_not_list",
					Message: fmt.Sprintf("Proxy provider %q header %q is a string; Mihomo requires list of strings", name, hName),
				})
			}
		}
	}
}

// -----------------------------------------------------------------------------
// Step 3: DNS Loop Protection
// -----------------------------------------------------------------------------
func validateDNSLoop(data map[string]interface{}, res *PreflightResult) {
	rawDNS, ok := data["dns"]
	if !ok || rawDNS == nil {
		return
	}
	dnsMap, ok := rawDNS.(map[string]interface{})
	if !ok {
		return
	}

	listenAddr := ""
	if rawListen, ok := dnsMap["listen"]; ok {
		listenAddr = fmt.Sprintf("%v", rawListen)
	}

	var upstreams []string
	for _, key := range []string{"nameserver", "fallback", "default-nameserver"} {
		if rawList, ok := dnsMap[key].([]interface{}); ok {
			for _, item := range rawList {
				s := fmt.Sprintf("%v", item)
				if s != "" {
					upstreams = append(upstreams, s)
				}
			}
		}
	}

	if len(upstreams) == 0 {
		return
	}

	allLoopback := true
	for _, u := range upstreams {
		if !isLoopbackUpstream(u, listenAddr) {
			allLoopback = false
			break
		}
	}

	if allLoopback {
		res.Warnings = append(res.Warnings, PreflightIssue{
			Code:    "preflight.dns_loop",
			Message: "All configured DNS upstreams point to loopback or proxy's own listen port, causing a DNS loop",
		})
	}
}

func isLoopbackUpstream(upstream string, listenAddr string) bool {
	u := strings.TrimSpace(upstream)
	// Remove scheme if present (e.g. tls://, https://, quic://)
	if idx := strings.Index(u, "://"); idx != -1 {
		u = u[idx+3:]
	}
	// Remove path (e.g. /dns-query)
	if idx := strings.Index(u, "/"); idx != -1 {
		u = u[:idx]
	}

	host := u
	port := ""
	if h, p, err := net.SplitHostPort(u); err == nil {
		host = h
		port = p
	}

	// Host check
	if host == "127.0.0.1" || host == "::1" || host == "localhost" {
		return true
	}

	// Compare with listen address
	if listenAddr != "" {
		lHost := listenAddr
		lPort := ""
		if h, p, err := net.SplitHostPort(listenAddr); err == nil {
			lHost = h
			lPort = p
		}
		if (lHost == "" || lHost == "0.0.0.0" || lHost == host) && lPort == port && port != "" {
			return true
		}
	}

	return false
}

// -----------------------------------------------------------------------------
// Step 4: DNS-over-VLESS Bypass (127.0.0.53 -> DIRECT)
// -----------------------------------------------------------------------------
func validateDNSOverVless(kernel string, filename string, data map[string]interface{}, res *PreflightResult) {
	if kernel == "mihomo" {
		rules, ok := data["rules"].([]interface{})
		if !ok || len(rules) == 0 {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.dns_over_vless",
				Message: "Missing rule routing 127.0.0.53 to DIRECT to protect system resolver",
			})
			return
		}

		hasDirect53 := false
		for _, r := range rules {
			str, ok := r.(string)
			if !ok {
				continue
			}
			parts := strings.Split(str, ",")
			if len(parts) < 3 {
				continue
			}
			ruleType := strings.ToUpper(strings.TrimSpace(parts[0]))
			payload := strings.TrimSpace(parts[1])
			target := strings.ToUpper(strings.TrimSpace(parts[2]))

			if target == "DIRECT" {
				if (ruleType == "IP-CIDR" || ruleType == "IP-CIDR6") &&
					(payload == "127.0.0.53/32" || payload == "127.0.0.53" || payload == "127.0.0.0/8") {
					hasDirect53 = true
					break
				}
				if ruleType == "DST-PORT" && (payload == "53" || payload == "53/53") {
					hasDirect53 = true
					break
				}
			}
		}

		if !hasDirect53 {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.dns_over_vless",
				Message: "Missing rule routing 127.0.0.53 to DIRECT to protect system resolver",
			})
		}
	} else if kernel == "xray" {
		if !strings.Contains(filename, "routing") {
			return
		}
		routingObj, ok := data["routing"].(map[string]interface{})
		if !ok {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.dns_over_vless",
				Message: "Missing routing section with 127.0.0.53 bypass to direct outbound",
			})
			return
		}
		rules, ok := routingObj["rules"].([]interface{})
		if !ok || len(rules) == 0 {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.dns_over_vless",
				Message: "Missing routing rule directing 127.0.0.53 to direct outbound",
			})
			return
		}

		hasDirect53 := false
		for _, r := range rules {
			ruleMap, ok := r.(map[string]interface{})
			if !ok {
				continue
			}
			outbound := fmt.Sprintf("%v", ruleMap["outboundTag"])
			if strings.EqualFold(outbound, "direct") || strings.EqualFold(outbound, "freedom") {
				if ipList, ok := ruleMap["ip"].([]interface{}); ok {
					for _, ipItem := range ipList {
						ipStr := fmt.Sprintf("%v", ipItem)
						if ipStr == "127.0.0.53" || ipStr == "127.0.0.53/32" || ipStr == "127.0.0.0/8" {
							hasDirect53 = true
							break
						}
					}
				}
				if portVal, exists := ruleMap["port"]; exists {
					portStr := fmt.Sprintf("%v", portVal)
					if portStr == "53" || strings.HasPrefix(portStr, "53,") || strings.HasSuffix(portStr, ",53") || strings.Contains(portStr, ",53,") {
						hasDirect53 = true
						break
					}
				}
			}
			if hasDirect53 {
				break
			}
		}

		if !hasDirect53 {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.dns_over_vless",
				Message: "Missing routing rule directing 127.0.0.53 to direct outbound",
			})
		}
	}
}

// -----------------------------------------------------------------------------
// Step 5: LAN and RDP Bypass
// -----------------------------------------------------------------------------
func validateLanRdp(kernel string, filename string, data map[string]interface{}, res *PreflightResult) {
	if kernel == "mihomo" {
		rules, ok := data["rules"].([]interface{})
		if !ok || len(rules) == 0 {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.lan_rdp",
				Message: "Missing direct bypass for private networks (geoip:private) or remote desktop port (3389)",
			})
			return
		}

		hasPrivateDirect := false
		hasRdpDirect := false

		for _, r := range rules {
			str, ok := r.(string)
			if !ok {
				continue
			}
			parts := strings.Split(str, ",")
			if len(parts) < 3 {
				continue
			}
			ruleType := strings.ToUpper(strings.TrimSpace(parts[0]))
			payload := strings.TrimSpace(parts[1])
			target := strings.ToUpper(strings.TrimSpace(parts[2]))

			if target == "DIRECT" {
				if (ruleType == "GEOIP" && strings.EqualFold(payload, "private")) ||
					(ruleType == "RULE-SET" && strings.Contains(strings.ToLower(payload), "private")) ||
					((ruleType == "IP-CIDR" || ruleType == "IP-CIDR6") && (payload == "192.168.0.0/16" || payload == "10.0.0.0/8" || payload == "172.16.0.0/12" || strings.HasPrefix(payload, "192.168.") || strings.HasPrefix(payload, "10.") || strings.HasPrefix(payload, "172.16."))) {
					hasPrivateDirect = true
				}
				if ruleType == "DST-PORT" && (payload == "3389" || strings.Contains(payload, "3389")) {
					hasRdpDirect = true
				}
			}
		}

		if !hasPrivateDirect || !hasRdpDirect {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.lan_rdp",
				Message: "Missing direct bypass for private networks (geoip:private) or remote desktop port (3389)",
			})
		}
	} else if kernel == "xray" {
		if !strings.Contains(filename, "routing") {
			return
		}
		routingObj, ok := data["routing"].(map[string]interface{})
		if !ok {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.lan_rdp",
				Message: "Missing direct bypass for private networks (geoip:private) or remote desktop port (3389)",
			})
			return
		}
		rules, ok := routingObj["rules"].([]interface{})
		if !ok || len(rules) == 0 {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.lan_rdp",
				Message: "Missing direct bypass for private networks (geoip:private) or remote desktop port (3389)",
			})
			return
		}

		hasPrivateDirect := false
		hasRdpDirect := false

		for _, r := range rules {
			ruleMap, ok := r.(map[string]interface{})
			if !ok {
				continue
			}
			outbound := fmt.Sprintf("%v", ruleMap["outboundTag"])
			if strings.EqualFold(outbound, "direct") || strings.EqualFold(outbound, "freedom") {
				if ipList, ok := ruleMap["ip"].([]interface{}); ok {
					for _, ipItem := range ipList {
						ipStr := fmt.Sprintf("%v", ipItem)
						if ipStr == "geoip:private" || ipStr == "192.168.0.0/16" || ipStr == "10.0.0.0/8" || ipStr == "172.16.0.0/12" {
							hasPrivateDirect = true
						}
					}
				}
				portVal := fmt.Sprintf("%v", ruleMap["port"])
				if portVal == "3389" || strings.Contains(portVal, "3389") {
					hasRdpDirect = true
				}
			}
		}

		if !hasPrivateDirect || !hasRdpDirect {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.lan_rdp",
				Message: "Missing direct bypass for private networks (geoip:private) or remote desktop port (3389)",
			})
		}
	}
}

// -----------------------------------------------------------------------------
// Step 6: Port Conflicts & TProxy/Hybrid Mode
// -----------------------------------------------------------------------------
func validatePortConflicts(kernel string, filename string, data map[string]interface{}, res *PreflightResult) {
	if kernel == "mihomo" {
		portKeys := []string{"port", "socks-port", "redir-port", "tproxy-port", "mixed-port"}
		ports := make(map[string]int)

		for _, k := range portKeys {
			if v, ok := data[k]; ok {
				if p, err := strconv.Atoi(fmt.Sprintf("%v", v)); err == nil && p > 0 {
					ports[k] = p
				}
			}
		}

		if rawExt, ok := data["external-controller"]; ok {
			extStr := fmt.Sprintf("%v", rawExt)
			if _, pStr, err := net.SplitHostPort(extStr); err == nil {
				if p, err := strconv.Atoi(pStr); err == nil && p > 0 {
					ports["external-controller"] = p
				}
			}
		}

		if rawDNS, ok := data["dns"].(map[string]interface{}); ok {
			if rawListen, ok := rawDNS["listen"]; ok {
				listenStr := fmt.Sprintf("%v", rawListen)
				if _, pStr, err := net.SplitHostPort(listenStr); err == nil {
					if p, err := strconv.Atoi(pStr); err == nil && p > 0 {
						ports["dns.listen"] = p
					}
				}
			}
		}

		// 1. Check duplicates among defined ports
		seenPorts := make(map[int]string)
		keys := make([]string, 0, len(ports))
		for k := range ports {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, k := range keys {
			p := ports[k]
			if existingKey, exists := seenPorts[p]; exists {
				res.Warnings = append(res.Warnings, PreflightIssue{
					Code:    "preflight.port_conflict",
					Message: fmt.Sprintf("Port conflict: %s and %s both use port %d", existingKey, k, p),
				})
			} else {
				seenPorts[p] = k
			}
		}

		// 2. Check reserved project ports: 5000 (redir), 5001 (tproxy), 1053 (dns)
		for _, k := range keys {
			p := ports[k]
			if p == 5000 && k != "redir-port" {
				res.Warnings = append(res.Warnings, PreflightIssue{
					Code:    "preflight.port_conflict",
					Message: fmt.Sprintf("Port %d configured in %q is reserved for transparent redir-port", p, k),
				})
			} else if p == 5001 && k != "tproxy-port" {
				res.Warnings = append(res.Warnings, PreflightIssue{
					Code:    "preflight.port_conflict",
					Message: fmt.Sprintf("Port %d configured in %q is reserved for transparent tproxy-port", p, k),
				})
			} else if p == 1053 && k != "dns.listen" {
				res.Warnings = append(res.Warnings, PreflightIssue{
					Code:    "preflight.port_conflict",
					Message: fmt.Sprintf("Port %d configured in %q is reserved for router DNS listener", p, k),
				})
			}
		}

		// 3. Information notice about mixed mode
		if ports["redir-port"] > 0 && ports["tproxy-port"] > 0 {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.port_conflict",
				Message: "Mixed TProxy and Redir mode active: both redir-port and tproxy-port are configured",
			})
		}
	} else if kernel == "xray" {
		if !strings.Contains(filename, "inbounds") {
			return
		}
		inbounds, ok := data["inbounds"].([]interface{})
		if !ok || len(inbounds) == 0 {
			return
		}

		seenPorts := make(map[int]string)
		for idx, inb := range inbounds {
			inbMap, ok := inb.(map[string]interface{})
			if !ok {
				continue
			}
			tag := fmt.Sprintf("%v", inbMap["tag"])
			if tag == "" || tag == "<nil>" {
				tag = fmt.Sprintf("inbound[%d]", idx)
			}
			if portRaw, ok := inbMap["port"]; ok {
				if p, err := strconv.Atoi(fmt.Sprintf("%v", portRaw)); err == nil && p > 0 {
					if prevTag, exists := seenPorts[p]; exists {
						res.Warnings = append(res.Warnings, PreflightIssue{
							Code:    "preflight.port_conflict",
							Message: fmt.Sprintf("Port conflict: inbounds %q and %q both use port %d", prevTag, tag, p),
						})
					} else {
						seenPorts[p] = tag
					}
				}
			}
		}
	}
}

// -----------------------------------------------------------------------------
// Step 7: AmneziaWG obfuscation options check (AWGVAL-01..AWGVAL-05)
// -----------------------------------------------------------------------------

type hFieldInfo struct {
	raw string
	min int64
	max int64
}

func parseHField(val interface{}) (hFieldInfo, bool) {
	if val == nil {
		return hFieldInfo{}, false
	}
	s := strings.TrimSpace(fmt.Sprintf("%v", val))
	if s == "" || s == "<nil>" {
		return hFieldInfo{}, false
	}

	if strings.Contains(s, "-") {
		parts := strings.SplitN(s, "-", 2)
		minVal, err1 := strconv.ParseInt(strings.TrimSpace(parts[0]), 10, 64)
		maxVal, err2 := strconv.ParseInt(strings.TrimSpace(parts[1]), 10, 64)
		if err1 == nil && err2 == nil {
			// Normalize reversed ranges ("40-10") so downstream min/max and
			// overlap checks stay correct.
			if minVal > maxVal {
				minVal, maxVal = maxVal, minVal
			}
			return hFieldInfo{raw: s, min: minVal, max: maxVal}, true
		}
	}

	n, err := strconv.ParseInt(s, 10, 64)
	if err == nil {
		return hFieldInfo{raw: s, min: n, max: n}, true
	}
	return hFieldInfo{raw: s, min: 0, max: 0}, false
}

var flatAwgKeys = []string{
	"version",
	"jc", "jmin", "jmax", "s1", "s2", "s3", "s4",
	"j1", "j2", "j3", "itime",
	"h1", "h2", "h3", "h4",
	"header-protection-key", "i1", "i2", "i3", "i4", "i5",
	"content-padding-addition", "cpa", "random-trailers", "disable-cookies",
	"rekey-after-time", "rekey", "rekey-timeout", "reject-after-time", "keepalive-timeout", "max-handshake-attempts",
}

var awg31Keys = []string{
	"header-protection-key",
	"content-padding-addition",
	"cpa",
	"random-trailers",
	"disable-cookies",
	"rekey-after-time",
	"rekey",
	"rekey-timeout",
	"reject-after-time",
	"keepalive-timeout",
	"max-handshake-attempts",
}

func hasFlatAwgFields(pMap map[string]interface{}) bool {
	for _, fk := range flatAwgKeys {
		if _, exists := pMap[fk]; exists {
			return true
		}
	}
	return false
}

func parseAwgIntField(awgMap map[string]interface{}, key string) (int, bool) {
	v, exists := awgMap[key]
	if !exists || v == nil {
		return 0, false
	}
	s := strings.TrimSpace(fmt.Sprintf("%v", v))
	if s == "" || s == "<nil>" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

func parseProxyMTU(pMap map[string]interface{}, fallback int) int {
	rawMtu, exists := pMap["mtu"]
	if !exists || rawMtu == nil {
		return fallback
	}
	if parsedMtu, err := strconv.Atoi(fmt.Sprintf("%v", rawMtu)); err == nil && parsedMtu > 0 {
		return parsedMtu
	}
	return fallback
}

func hasNonEmptyAwgValue(awgMap map[string]interface{}, key string) bool {
	val, exists := awgMap[key]
	if !exists || val == nil {
		return false
	}
	s := strings.TrimSpace(fmt.Sprintf("%v", val))
	return s != "" && s != "<nil>"
}

func validateAwgNumericBounds(pName string, pMap, awgMap map[string]interface{}, res *PreflightResult) {
	jmin, hasJmin := parseAwgIntField(awgMap, "jmin")
	jmax, hasJmax := parseAwgIntField(awgMap, "jmax")
	s1, hasS1 := parseAwgIntField(awgMap, "s1")
	s2, hasS2 := parseAwgIntField(awgMap, "s2")

	// 1. Jmin < Jmax
	if hasJmin && hasJmax && jmin >= jmax {
		res.Warnings = append(res.Warnings, PreflightIssue{
			Code:    "preflight.awg_jmin_jmax",
			Message: fmt.Sprintf("Proxy %q: AmneziaWG jmin (%d) must be strictly less than jmax (%d)", pName, jmin, jmax),
		})
	}

	// 2. S1 + 56 != S2
	if hasS1 && hasS2 && (s1+56) == s2 {
		res.Warnings = append(res.Warnings, PreflightIssue{
			Code:    "preflight.awg_s1_s2",
			Message: fmt.Sprintf("Proxy %q: AmneziaWG constraint s1 + 56 != s2 violated (s1=%d, s2=%d)", pName, s1, s2),
		})
	}

	// 3. Jmax + 80 > MTU
	mtu := parseProxyMTU(pMap, 1280)
	if hasJmax && (jmax+80) > mtu {
		res.Warnings = append(res.Warnings, PreflightIssue{
			Code:    "preflight.awg_junk_mtu",
			Message: fmt.Sprintf("Proxy %q: AmneziaWG jmax + 80 (%d) exceeds interface MTU (%d), risk of packet fragmentation", pName, jmax+80, mtu),
		})
	}

	// 4. Header-protection-key requires S1..S4 >= 12
	if hasNonEmptyAwgValue(awgMap, "header-protection-key") {
		var smallS []string
		for _, sk := range []string{"s1", "s2", "s3", "s4"} {
			if val, ok := parseAwgIntField(awgMap, sk); ok && val < 12 {
				smallS = append(smallS, fmt.Sprintf("%s=%d", sk, val))
			}
		}
		if len(smallS) > 0 {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.awg_s_header_protection",
				Message: fmt.Sprintf("Proxy %q: AmneziaWG header-protection-key requires S parameters >= 12 (violated: %s)", pName, strings.Join(smallS, ", ")),
			})
		}
	}
}

func hasOverlappingHFields(parsedH []hFieldInfo) bool {
	for i := 0; i < len(parsedH); i++ {
		for j := i + 1; j < len(parsedH); j++ {
			if parsedH[i].min <= parsedH[j].max && parsedH[j].min <= parsedH[i].max {
				return true
			}
		}
	}
	return false
}

func validateAwgHeaders(pName string, awgMap map[string]interface{}, res *PreflightResult) {
	// 5. H1-H4 > 4 and uniqueness (supporting both numbers and ranges min-max)
	var parsedH []hFieldInfo
	hasHMinViol := false
	for _, hk := range []string{"h1", "h2", "h3", "h4"} {
		v, exists := awgMap[hk]
		if !exists {
			continue
		}
		hInfo, ok := parseHField(v)
		if !ok {
			continue
		}
		if hInfo.min <= 4 || hInfo.max <= 4 {
			hasHMinViol = true
		}
		parsedH = append(parsedH, hInfo)
	}
	if hasHMinViol {
		res.Warnings = append(res.Warnings, PreflightIssue{
			Code:    "preflight.awg_h_min",
			Message: fmt.Sprintf("Proxy %q: AmneziaWG parameters h1, h2, h3, h4 must all be > 4", pName),
		})
	}
	// H uniqueness check — flag exact duplicates AND overlapping intervals [min,max]
	if hasOverlappingHFields(parsedH) {
		res.Warnings = append(res.Warnings, PreflightIssue{
			Code:    "preflight.awg_h_unique",
			Message: fmt.Sprintf("Proxy %q: AmneziaWG parameters h1, h2, h3, h4 must all be unique", pName),
		})
	}
}

func hasAwgCPSCounterToken(awgMap map[string]interface{}) bool {
	for _, ik := range []string{"i1", "i2", "i3", "i4", "i5"} {
		if iv, exists := awgMap[ik]; exists && iv != nil {
			if strings.Contains(strings.ToLower(fmt.Sprintf("%v", iv)), "<c>") {
				return true
			}
		}
	}
	return false
}

func hasAwg31Options(awgMap map[string]interface{}) bool {
	if v, ok := awgMap["version"]; ok && v != nil {
		verLower := strings.ToLower(strings.TrimSpace(fmt.Sprintf("%v", v)))
		if strings.HasPrefix(verLower, "3") || strings.HasPrefix(verLower, "v3") {
			return true
		}
	}
	for _, k := range awg31Keys {
		if hasNonEmptyAwgValue(awgMap, k) {
			return true
		}
	}
	return false
}

func isAwgRandomTrailersEnabled(awgMap map[string]interface{}) bool {
	rtVal, exists := awgMap["random-trailers"]
	if !exists || rtVal == nil {
		return false
	}
	rtStr := strings.ToLower(strings.TrimSpace(fmt.Sprintf("%v", rtVal)))
	return rtStr == "true" || rtStr == "yes" || rtStr == "1"
}

func validateAwgTokensAndV31(pName string, awgMap map[string]interface{}, installedVersion string, res *PreflightResult) {
	// 6. CPS <c> token check in I1..I5
	if hasAwgCPSCounterToken(awgMap) {
		res.Warnings = append(res.Warnings, PreflightIssue{
			Code:    "preflight.awg_i_token",
			Message: fmt.Sprintf("Proxy %q: CPS token <c> in I1-I5 is not supported by client", pName),
		})
	}

	// 6.5. AWG 3.1 kernel version compatibility & v3/v1.5 conflict check
	if nodes.ValidateAWGConflict(awgMap, "") != nil {
		res.Warnings = append(res.Warnings, PreflightIssue{
			Code:    "preflight.awg_v3_conflict",
			Message: fmt.Sprintf("Proxy %q: AmneziaWG 3 options cannot be combined with v1.5 parameters (j1-j3, itime)", pName),
		})
	}
	if hasAwg31Options(awgMap) && installedVersion != "" && !isMihomoAwg31Supported(installedVersion) {
		res.Warnings = append(res.Warnings, PreflightIssue{
			Code:    "preflight.awg_version_incompatible",
			Message: fmt.Sprintf("Proxy %q: AmneziaWG 3.1 options require Mihomo >= 1.19.30 (current: %s)", pName, installedVersion),
		})
	}

	// 7. Random trailers informational warning
	if isAwgRandomTrailersEnabled(awgMap) {
		res.Warnings = append(res.Warnings, PreflightIssue{
			Code:    "preflight.awg_random_trailers",
			Message: fmt.Sprintf("Proxy %q: AmneziaWG random-trailers enabled; server must support this mode", pName),
		})
	}
}

func validateAmneziaWgOptions(data map[string]interface{}, res *PreflightResult, installedVersion string) {
	rawProxies, ok := data["proxies"]
	if !ok || rawProxies == nil {
		return
	}
	proxiesList, ok := rawProxies.([]interface{})
	if !ok {
		return
	}

	for _, p := range proxiesList {
		pMap, ok := p.(map[string]interface{})
		if !ok {
			continue
		}
		if !strings.EqualFold(fmt.Sprintf("%v", pMap["type"]), "wireguard") {
			continue
		}
		pName := fmt.Sprintf("%v", pMap["name"])

		// 1. Check for flat fields on root proxy level
		if hasFlatAwgFields(pMap) {
			res.Warnings = append(res.Warnings, PreflightIssue{
				Code:    "preflight.awg_flat_fields",
				Message: fmt.Sprintf("Proxy %q has AmneziaWG parameters at root level instead of nested amnezia-wg-option block", pName),
			})
			continue
		}

		// 2. If amnezia-wg-option is present, check constraints
		rawAwg, ok := pMap["amnezia-wg-option"]
		if !ok || rawAwg == nil {
			continue
		}
		awgMap, ok := rawAwg.(map[string]interface{})
		if !ok {
			continue
		}
		validateAwgNumericBounds(pName, pMap, awgMap, res)
		validateAwgHeaders(pName, awgMap, res)
		validateAwgTokensAndV31(pName, awgMap, installedVersion, res)
	}
}
