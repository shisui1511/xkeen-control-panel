package utils

import (
	"regexp"
	"strings"
)

var (
	// urlUserinfoRegex matches scheme://userinfo@host credentials in URLs.
	urlUserinfoRegex = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)([^\s"'<>/@]+)@`)

	// proxyShareLinkRegex matches proxy share links across supported protocols.
	proxyShareLinkRegex = regexp.MustCompile(`(?i)\b(vpn|vless|vmess|trojan|ss|ssr|ssd|hy2|hysteria2|hysteria|tuic|anytls|wireguard|wg|awg)://([^\s"'<>]+)`)

	// subURLPathTokenRegex masks subscription/auth token tails in http(s) URL paths.
	subURLPathTokenRegex = regexp.MustCompile(`(?i)(https?://[^\s"'<>?#]+/(?:sub|subscribe|subscription|subscriptions|link|token|key|auth)/)([^\s"'<>?#…]+)`)

	// subURLShortPathTokenRegex masks short-prefix /s/<token> subscription paths with tokens >= 8 chars.
	subURLShortPathTokenRegex = regexp.MustCompile(`(?i)(https?://[^\s"'<>?#]+/s/)([A-Za-z0-9_\-]{8,}[^\s"'<>?#…]*)`)

	// urlTokenRegex matches sensitive URL query parameters.
	urlTokenRegex = regexp.MustCompile(`(?i)(\b(?:header[-_]?protection[-_]?key|auth[-_]?data|vpn[-_]?key|access_token|api_key|apikey|token|secret|key|password|passwd|pwd|auth[-_]?str|obfs[-_]?password|auth|pbk|public[-_]?key|private[-_]?key|pre[-_]?shared[-_]?key|psk|sid|short[-_]?id|uuid|sub|subscription)=)([^&\s"'<>#]+)`)

	// bearerRegex matches Authorization Bearer tokens.
	bearerRegex = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9_\-\.+=/]+`)

	// idUUIDRegex matches UUID values assigned to "id" fields (e.g. Xray VLESS/VMess client id).
	idUUIDRegex = regexp.MustCompile(`(?i)(["']?\bid\b["']?\s*[:=]\s*["']?)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}(["']?)`)

	// authDataObjectRegex matches JSON/config object values assigned to auth_data.
	authDataObjectRegex = regexp.MustCompile(`(?i)(["']?\b(?:auth_data|auth-data|authData)\b["']?\s*:\s*)\{`)

	// sensitiveKeyAlt is the shared alternation of sensitive key names.
	sensitiveKeyAlt = `(?:mihomo_secret|mihomo-secret|mihomoSecret|obfs-password|obfs_password|obfsPassword|auth-str|auth_str|authStr|auth_data|auth-data|authData|vpn_key|vpn-key|vpnKey|echServerKeys|ech_server_keys|ech-key|secret-key|secret_key|secretKey|shortIds|short_ids|short-ids|shortId|short_id|short-id|password_hash|password-hash|passwordHash|access_token|access-token|accessToken|api_key|api-key|apiKey|client_priv_key|client-priv-key|clientPrivKey|client_private_key|client-private-key|clientPrivateKey|server_priv_key|server-priv-key|privateKey|private_key|private-key|publicKey|public_key|public-key|pre-shared-key|pre_shared_key|preSharedKey|preshared_key|preshared-key|presharedKey|psk_key|psk-key|pskKey|header-protection-key|header_protection_key|headerProtectionKey|client_uuid|client-uuid|clientUuid|clientUUID|psk|password|secret|uuid|token|auth)`

	// sensitiveKVArrayRegex masks inline JSON/YAML array values for shortIds without breaking brackets.
	sensitiveKVArrayRegex = regexp.MustCompile(`(?i)(["']?\b(?:shortIds|short_ids|short-ids)\b["']?\s*[:=]\s*\[)([^\]\r\n]*)(\])`)

	// sensitiveKVQuotedRegex matches quoted sensitive values ("...", '...'); the
	// value may contain spaces and commas — capture up to the closing quote.
	sensitiveKVQuotedRegex = regexp.MustCompile(`(?i)(["']?\b` + sensitiveKeyAlt + `\b["']?\s*[:=]\s*)(["'])([^"'\r\n]*)(["'])`)

	// sensitiveKVRegex matches unquoted sensitive values in logs/configs. The
	// value must not start with whitespace, quote, or '[' so quoted values,
	// arrays, and [*REDACTED*] markers are preserved intact.
	sensitiveKVRegex = regexp.MustCompile(`(?i)(["']?\b` + sensitiveKeyAlt + `\b["']?\s*[:=]\s*)([^\s"'\[\r\n}][^"'\r\n}]*)`)

	// lanIPRegex matches private IPv4 addresses (RFC 1918).
	lan192Regex = regexp.MustCompile(`\b192\.168\.(\d{1,3})\.(\d{1,3})\b`)
	lan172Regex = regexp.MustCompile(`\b172\.(1[6-9]|2[0-9]|3[0-1])\.(\d{1,3})\.(\d{1,3})\b`)
	lan10Regex  = regexp.MustCompile(`\b10\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b`)

	// timestamp1970Regex matches 1970/01/01 or 1970-01-01 timestamps produced before NTP sync.
	timestamp1970Regex = regexp.MustCompile(`\b1970[-/](?:01|1)[-/](?:01|1)`)
)

// StripCarriageReturns removes carriage returns (\r) often emitted by progress bars.
func StripCarriageReturns(s string) string {
	return strings.ReplaceAll(s, "\r", "")
}

// NormalizeTimestamps replaces 1970-era timestamps with an explicit NTP-sync marker.
func NormalizeTimestamps(s string) string {
	return timestamp1970Regex.ReplaceAllString(s, "[NTP:1970]")
}

// RedactSensitiveText replaces passwords, tokens, Reality keys, proxy share links,
// URL credentials/tokens, LAN IPs and cleans control characters.
func RedactSensitiveText(s string) string {
	return redactSensitiveText(s, true)
}

// RedactSensitiveTextPreservePrivate redacts all secrets, credentials, tokens,
// and proxy share links like RedactSensitiveText, while keeping private network
// addresses (RFC 1918 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, loopback
// 127.0.0.0/8, ::1, and link-local 169.254.0.0/16, fe80::/10) readable.
func RedactSensitiveTextPreservePrivate(s string) string {
	return redactSensitiveText(s, false)
}

func isAlreadyMasked(val string) bool {
	return strings.Contains(val, "REDACTED") || strings.Contains(val, "…")
}

func redactProxyShareLinks(s string) string {
	idx := proxyShareLinkRegex.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, m := range idx {
		b.WriteString(s[last:m[0]])
		scheme := s[m[2]:m[3]]
		rest := s[m[4]:m[5]]
		lowerScheme := strings.ToLower(scheme)

		if lowerScheme == "vpn" || lowerScheme == "ssd" {
			if isAlreadyMasked(rest) {
				b.WriteString(scheme)
				b.WriteString("://")
				b.WriteString(rest)
			} else {
				b.WriteString(scheme)
				b.WriteString("://[REDACTED]")
			}
			last = m[1]
			continue
		}

		authPart := rest
		tail := ""
		if cut := strings.IndexAny(rest, "?#"); cut >= 0 {
			authPart = rest[:cut]
			tail = rest[cut:]
		}
		if at := strings.LastIndexByte(authPart, '@'); at >= 0 {
			userinfo := authPart[:at]
			after := authPart[at:] + tail
			if isAlreadyMasked(userinfo) {
				b.WriteString(scheme)
				b.WriteString("://")
				b.WriteString(rest)
			} else {
				b.WriteString(scheme)
				b.WriteString("://[REDACTED]")
				b.WriteString(after)
			}
		} else {
			// Base64-encoded links (vmess://, ssr://, legacy ss://, awg:///wireguard:// without @)
			// or opaque payloads without @.
			body := authPart
			suffix := tail
			isOpaque := lowerScheme == "vmess" || lowerScheme == "ssr" || lowerScheme == "ss" ||
				lowerScheme == "awg" || lowerScheme == "wireguard" || lowerScheme == "wg" ||
				(!strings.ContainsAny(body, ".:") && len(body) > 0)
			if isOpaque && !isAlreadyMasked(body) {
				b.WriteString(scheme)
				b.WriteString("://[REDACTED]")
				b.WriteString(suffix)
			} else {
				b.WriteString(scheme)
				b.WriteString("://")
				b.WriteString(rest)
			}
		}
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func redactURLUserinfo(s string) string {
	idx := urlUserinfoRegex.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, m := range idx {
		b.WriteString(s[last:m[0]])
		scheme := s[m[2]:m[3]]
		userinfo := s[m[4]:m[5]]
		if isAlreadyMasked(userinfo) {
			b.WriteString(s[m[0]:m[1]])
		} else {
			b.WriteString(scheme)
			b.WriteString("[REDACTED]@")
		}
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func redactSubPathRegex(re *regexp.Regexp, s string) string {
	idx := re.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, m := range idx {
		b.WriteString(s[last:m[0]])
		prefix := s[m[2]:m[3]]
		token := s[m[4]:m[5]]
		if isAlreadyMasked(token) {
			b.WriteString(s[m[0]:m[1]])
		} else {
			b.WriteString(prefix)
			b.WriteString("*REDACTED*")
		}
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func redactURLTokens(s string) string {
	idx := urlTokenRegex.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, m := range idx {
		b.WriteString(s[last:m[0]])
		prefix := s[m[2]:m[3]]
		val := s[m[4]:m[5]]
		if strings.Contains(val, "REDACTED") {
			b.WriteString(s[m[0]:m[1]])
		} else {
			b.WriteString(prefix)
			b.WriteString("*REDACTED*")
		}
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

// redactSensitiveJSONObjects replaces nested JSON objects assigned to auth_data
// (both compact and pretty-printed) with "[*REDACTED*]".
func redactSensitiveJSONObjects(s string) string {
	var b strings.Builder
	last := 0
	for {
		loc := authDataObjectRegex.FindStringSubmatchIndex(s[last:])
		if loc == nil {
			break
		}
		matchStart := last + loc[0]
		bracePos := last + loc[1] - 1
		b.WriteString(s[last:bracePos])

		depth := 0
		inStr := false
		escaped := false
		end := len(s)
		for i := bracePos; i < len(s); i++ {
			c := s[i]
			if inStr {
				if escaped {
					escaped = false
				} else if c == '\\' {
					escaped = true
				} else if c == '"' {
					inStr = false
				}
				continue
			}
			switch c {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					end = i + 1
					goto done
				}
			}
		}
	done:
		_ = matchStart
		b.WriteString(`"[*REDACTED*]"`)
		last = end
		if last >= len(s) {
			break
		}
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func redactSensitiveKVQuoted(s string) string {
	idx := sensitiveKVQuotedRegex.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, m := range idx {
		b.WriteString(s[last:m[0]])
		prefix := s[m[2]:m[3]]
		qOpen := s[m[4]:m[5]]
		val := s[m[6]:m[7]]
		qClose := s[m[8]:m[9]]
		if strings.Contains(val, "REDACTED") {
			b.WriteString(s[m[0]:m[1]])
		} else {
			b.WriteString(prefix)
			b.WriteString(qOpen)
			b.WriteString("*REDACTED*")
			b.WriteString(qClose)
		}
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func redactSensitiveKVArrays(s string) string {
	idx := sensitiveKVArrayRegex.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, m := range idx {
		b.WriteString(s[last:m[0]])
		prefix := s[m[2]:m[3]]
		inner := strings.TrimSpace(s[m[4]:m[5]])
		suffix := s[m[6]:m[7]]
		if inner == "" || isAlreadyMasked(inner) {
			b.WriteString(s[m[0]:m[1]])
		} else {
			b.WriteString(prefix)
			b.WriteString(`"*REDACTED*"`)
			b.WriteString(suffix)
		}
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func redactSensitiveUnquotedKV(s string) string {
	idx := sensitiveKVRegex.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, m := range idx {
		b.WriteString(s[last:m[0]])
		prefix := s[m[2]:m[3]]
		val := s[m[4]:m[5]]
		if strings.HasPrefix(val, "*REDACTED*") || strings.HasPrefix(val, "[REDACTED]") {
			b.WriteString(s[m[0]:m[1]])
		} else {
			b.WriteString(prefix)
			b.WriteString("*REDACTED*")
		}
		last = m[1]
	}
	b.WriteString(s[last:])
	return b.String()
}

func redactSensitiveText(s string, maskLAN bool) string {
	// 1. Strip ANSI and carriage returns
	cleaned := StripANSI(s)
	cleaned = StripCarriageReturns(cleaned)
	cleaned = NormalizeTimestamps(cleaned)

	// 2. Redact proxy share links and URL credentials/tokens
	cleaned = redactProxyShareLinks(cleaned)
	cleaned = redactURLUserinfo(cleaned)
	cleaned = redactSubPathRegex(subURLPathTokenRegex, cleaned)
	cleaned = redactSubPathRegex(subURLShortPathTokenRegex, cleaned)
	cleaned = redactURLTokens(cleaned)

	// 3. Redact Bearer tokens
	cleaned = bearerRegex.ReplaceAllString(cleaned, "${1}*REDACTED*")

	// 4. Redact UUID values in "id" fields
	cleaned = idUUIDRegex.ReplaceAllString(cleaned, "${1}*REDACTED*${2}")

	// 5. Redact Key-Value pairs (nested auth_data objects, arrays, quoted values, then unquoted)
	cleaned = redactSensitiveJSONObjects(cleaned)
	cleaned = redactSensitiveKVArrays(cleaned)
	cleaned = redactSensitiveKVQuoted(cleaned)
	cleaned = redactSensitiveUnquotedKV(cleaned)

	// 6. Mask LAN IPs (RFC 1918) unless private networks should remain readable
	if maskLAN {
		cleaned = lan192Regex.ReplaceAllString(cleaned, "192.168.***.***")
		cleaned = lan172Regex.ReplaceAllString(cleaned, "172.${1}.***.***")
		cleaned = lan10Regex.ReplaceAllString(cleaned, "10.***.***.***")
	}

	return cleaned
}
