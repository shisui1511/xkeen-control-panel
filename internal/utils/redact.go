package utils

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	// pemPrivateKeyRegex matches PEM private keys and OpenVPN static/tls-crypt-v2 keys (including truncated blocks).
	pemPrivateKeyRegex = regexp.MustCompile(`(?is)-----BEGIN\s+(?:[A-Z0-9 ]*PRIVATE KEY|OpenVPN Static key V1|OpenVPN tls-crypt-v2 (?:client|server) key)-----[\s\S]*?(?:-----END\s+(?:[A-Z0-9 ]*PRIVATE KEY|OpenVPN Static key V1|OpenVPN tls-crypt-v2 (?:client|server) key)-----|$)`)

	// openvpnXMLTagOpenRegex matches opening OpenVPN XML secret tags (<key>, <tls-auth>, <tls-crypt>, <tls-crypt-v2>).
	openvpnXMLTagOpenRegex = regexp.MustCompile(`(?i)<(key|tls-auth|tls-crypt|tls-crypt-v2)\b[^>]*>`)

	// urlUserinfoRegex matches scheme://userinfo@host credentials in URLs.
	urlUserinfoRegex = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)([^\s"'<>/@]+)@`)

	// proxyShareLinkRegex matches proxy share links across supported protocols.
	proxyShareLinkRegex = regexp.MustCompile(`(?i)\b(vpn|vless|vmess|trojan|ss|ssr|ssd|hy2|hysteria2|hysteria|tuic|anytls|wireguard|wg|awg)://([^\s"'<>]+)`)

	// subURLPathTokenRegex masks subscription/auth token tails in http(s) URL paths.
	subURLPathTokenRegex = regexp.MustCompile(`(?i)(https?://[^\s"'<>?#]+/(?:sub|subscribe|subscription|subscriptions|link|token|key|auth)/)([^\s"'<>?#…]+)`)

	// subURLShortPathTokenRegex masks short-prefix /s/<token> subscription paths with tokens >= 8 chars.
	subURLShortPathTokenRegex = regexp.MustCompile(`(?i)(https?://[^\s"'<>?#]+/s/)([A-Za-z0-9_\-]{8,}[^\s"'<>?#…]*)`)

	// urlTokenRegex matches sensitive URL query parameters.
	urlTokenRegex = regexp.MustCompile(`(?i)(\b(?:rci[-_]?token|x[-_]?ndma[-_]?tkn|header[-_]?protection[-_]?key|auth[-_]?data|auth[-_]?payload|vpn[-_]?key|access_token|api_key|apikey|token|secret|key|password|passwd|pwd|auth[-_]?str|obfs[-_]?password|auth|pbk|public[-_]?key|private[-_]?key|pre[-_]?shared[-_]?key|psk|sid|short[-_]?id|uuid|sub|subscription)=)([^&\s"'<>#]+)`)

	// bearerRegex matches Authorization Bearer tokens.
	bearerRegex = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9_\-\.+=/]+`)

	// idUUIDRegex matches UUID values assigned to "id" fields (including JSON-escaped \"id\":\"...\").
	idUUIDRegex = regexp.MustCompile(`(?i)((?:\\*["'])?\bid\b(?:\\*["'])?\s*[:=]\s*(?:\\*["'])?)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}(\\*["']?)`)

	// authDataObjectRegex matches JSON/config object values assigned to auth_data (including JSON-escaped \"auth_data\":{...}).
	authDataObjectRegex = regexp.MustCompile(`(?i)((?:\\*["'])?\b(?:auth_data|auth-data|authData)\b(?:\\*["'])?\s*:\s*)\{`)

	// sensitiveKeyAlt is the shared alternation of sensitive key names.
	sensitiveKeyAlt = `(?:rci_token|rci-token|rciToken|rcitoken|x-ndma-tkn|x_ndma_tkn|xNdmaTkn|xndmatkn|mihomo_secret|mihomo-secret|mihomoSecret|obfs-password|obfs_password|obfsPassword|auth-str|auth_str|authStr|auth_data|auth-data|authData|auth-payload|auth_payload|authPayload|authentication|vpn_key|vpn-key|vpnKey|echServerKeys|ech_server_keys|ech-server-keys|ech_key|ech-key|echKey|mldsa65Seed|mldsa65_seed|mldsa65-seed|decryption|secret-key|secret_key|secretKey|shortIds|short_ids|short-ids|shortId|short_id|short-id|password_hash|password-hash|passwordHash|access_token|access-token|accessToken|api_key|api-key|apiKey|client_priv_key|client-priv-key|clientPrivKey|client_private_key|client-private-key|clientPrivateKey|server_priv_key|server-priv-key|serverPrivKey|server_private_key|server-private-key|serverPrivateKey|privateKey|private_key|private-key|publicKey|public_key|public-key|pre-shared-key|pre_shared_key|preSharedKey|preshared_key|preshared-key|presharedKey|psk_key|psk-key|pskKey|header-protection-key|header_protection_key|headerProtectionKey|client_uuid|client-uuid|clientUuid|clientUUID|psk|password|passwd|pass|pwd|secret|seed|uuid|token|auth)`

	// sensitiveKVArrayPrefixRegex matches the key and opening '[' of sensitive JSON/YAML/header array values
	// (shortIds, echServerKeys, auth_data, authentication, X-Ndma-Tkn, rci_token, etc.),
	// including multi-line, JSON-escaped, and truncated arrays.
	sensitiveKVArrayPrefixRegex = regexp.MustCompile(`(?i)((?:\\*["'])?\b` + sensitiveKeyAlt + `\b(?:\\*["'])?\s*[:=]\s*)\[`)

	// sensitiveKVQuotedPrefixRegex matches the key/separator and opening quote (including multi-escaped \", \\\" etc.) of quoted sensitive values.
	sensitiveKVQuotedPrefixRegex = regexp.MustCompile(`(?i)((?:\\*["'])?\b` + sensitiveKeyAlt + `\b(?:\\*["'])?\s*[:=]\s*)(\\*["'])`)

	// sensitiveKVUnquotedPrefixRegex matches the key and separator of unquoted sensitive key-value pairs.
	sensitiveKVUnquotedPrefixRegex = regexp.MustCompile(`(?i)((?:\\*["'])?\b` + sensitiveKeyAlt + `\b(?:\\*["'])?\s*[:=]\s*)`)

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

func isRedactedMarker(val string) bool {
	v := strings.Trim(strings.TrimSpace(val), `"'`)
	return v == "[REDACTED]" || v == "*REDACTED*" || v == "[*REDACTED*]"
}

func isValidCipherName(s string) bool {
	if s == "" || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			continue
		}
		return false
	}
	return true
}

func isAlreadyMasked(val string) bool {
	v := strings.Trim(strings.TrimSpace(val), `"'`)
	if isRedactedMarker(v) {
		return true
	}
	if !strings.HasSuffix(v, "…") {
		return false
	}
	prefix := strings.TrimSuffix(v, "…")
	if utf8.RuneCountInString(prefix) <= 4 {
		return true
	}
	if method, rest, ok := strings.Cut(prefix, ":"); ok && isValidCipherName(method) && utf8.RuneCountInString(rest) <= 4 {
		return true
	}
	return false
}

func isRedactedB64Byte(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
		c == '+' || c == '/' || c == '=' || c == '_' || c == '-'
}

func isRedactedVPNTrailingPunct(c byte) bool {
	switch c {
	case '"', '\'', '\\', '.', ',', ';', ')', ']', '}':
		return true
	}
	return false
}

func skipLineBreak(s string, cur, limit int) (int, bool) {
	nl := cur
	for nl < limit && (s[nl] == ' ' || s[nl] == '\t') {
		nl++
	}
	if nl < limit && s[nl] == '\r' {
		nl++
	}
	if nl >= limit || s[nl] != '\n' || nl+1 >= limit {
		return cur, false
	}
	return nl + 1, true
}

func isAllRedactedB64(s string, start, end int) bool {
	for i := start; i < end; i++ {
		if !isRedactedB64Byte(s[i]) {
			return false
		}
	}
	return true
}

func consumeWrappedVPNLine(s string, cur, limit int) (nextCur int, cont bool) {
	ls, ok := skipLineBreak(s, cur, limit)
	if !ok {
		return cur, false
	}
	le := ls
	for le < limit && s[le] != '\r' && s[le] != '\n' {
		le++
	}
	line := s[ls:le]
	trimmed := strings.Trim(line, " \t")
	if trimmed == "" {
		return cur, false
	}
	trimEnd := ls + len(strings.TrimRight(line, " \t"))
	start := trimEnd - len(trimmed)
	b64End := trimEnd
	for b64End > start && isRedactedVPNTrailingPunct(s[b64End-1]) {
		b64End--
	}
	if b64End <= start || !isAllRedactedB64(s, start, b64End) {
		return cur, false
	}
	if b64End < trimEnd {
		return b64End, false
	}
	return le, true
}

func consumeWrappedVPNLines(s string, end, limit int) int {
	cur := end
	for cur < limit {
		nextCur, cont := consumeWrappedVPNLine(s, cur, limit)
		cur = nextCur
		if !cont {
			break
		}
	}
	return cur
}

var opaqueShareSchemes = map[string]struct{}{
	"vmess": {}, "ssr": {}, "ss": {}, "awg": {}, "wireguard": {}, "wg": {},
	"vless": {}, "trojan": {}, "tuic": {}, "anytls": {}, "hy2": {}, "hysteria2": {}, "hysteria": {},
}

func isOpaqueShareScheme(lowerScheme, body string) bool {
	if _, ok := opaqueShareSchemes[lowerScheme]; ok {
		return true
	}
	return !strings.ContainsAny(body, ".:") && len(body) > 0
}

func writeRedactedUserinfoLink(b *strings.Builder, scheme, rest, userinfo, after string) {
	if isAlreadyMasked(userinfo) {
		b.WriteString(scheme)
		b.WriteString("://")
		b.WriteString(rest)
		return
	}
	b.WriteString(scheme)
	b.WriteString("://[REDACTED]")
	b.WriteString(after)
}

func writeRedactedProxyLink(b *strings.Builder, scheme, lowerScheme, rest string) {
	authPart, tail := rest, ""
	if cut := strings.IndexAny(rest, "?#"); cut >= 0 {
		authPart = rest[:cut]
		tail = rest[cut:]
	}
	if at := strings.LastIndexByte(authPart, '@'); at >= 0 {
		writeRedactedUserinfoLink(b, scheme, rest, authPart[:at], authPart[at:]+tail)
		return
	}
	if lowerScheme != "vmess" && lowerScheme != "ssr" {
		if at := strings.LastIndexByte(rest, '@'); at >= 0 {
			// Unescaped '?' or '#' inside password before '@host:port'.
			writeRedactedUserinfoLink(b, scheme, rest, rest[:at], rest[at:])
			return
		}
	}
	// Base64-encoded links (vmess://, ssr://, legacy ss://, awg:///wireguard:// without @)
	// or malformed credential-bearing schemes without @.
	if isOpaqueShareScheme(lowerScheme, authPart) && !isAlreadyMasked(authPart) {
		b.WriteString(scheme)
		b.WriteString("://[REDACTED]")
		b.WriteString(tail)
		return
	}
	b.WriteString(scheme)
	b.WriteString("://")
	b.WriteString(rest)
}

func redactProxyShareLinks(s string) string {
	idx := proxyShareLinkRegex.FindAllStringSubmatchIndex(s, -1)
	if len(idx) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for i, m := range idx {
		if m[0] < last {
			continue
		}
		b.WriteString(s[last:m[0]])
		scheme := s[m[2]:m[3]]
		end := m[1]
		rest := s[m[4]:m[5]]
		lowerScheme := strings.ToLower(scheme)

		if lowerScheme == "vpn" || lowerScheme == "ssd" {
			if lowerScheme == "vpn" {
				nextLimit := len(s)
				if i+1 < len(idx) {
					nextLimit = idx[i+1][0]
				}
				end = consumeWrappedVPNLines(s, end, nextLimit)
				rest = s[m[4]:end]
			}
			if isAlreadyMasked(rest) && !strings.ContainsAny(rest, "\r\n") {
				b.WriteString(scheme)
				b.WriteString("://")
				b.WriteString(rest)
			} else {
				b.WriteString(scheme)
				b.WriteString("://[REDACTED]")
			}
			last = end
			continue
		}

		writeRedactedProxyLink(&b, scheme, lowerScheme, rest)
		last = end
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
		if isAlreadyMasked(val) {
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

// detectJSONQuoteToken extracts the quote token (`"`, `\"`, `\\\"`, ...) and its
// backslash count from a matched key prefix (e.g. `\"auth_data\":`).
func detectJSONQuoteToken(prefix string) (qTok string, bsCount int) {
	idx := strings.IndexByte(prefix, '"')
	if idx < 0 {
		return `"`, 0
	}
	for idx-1-bsCount >= 0 && prefix[idx-1-bsCount] == '\\' {
		bsCount++
	}
	if bsCount == 0 {
		return `"`, 0
	}
	return strings.Repeat(`\`, bsCount) + `"`, bsCount
}

func advanceBalancedQuote(inStr bool, k, bsCount, unit, pos int) (nextInStr bool, stopPos int, stop bool) {
	if !inStr {
		if k == bsCount {
			return true, 0, false
		}
		if k < bsCount {
			return false, pos - k, true
		}
		return false, 0, false
	}
	if k < bsCount {
		return false, pos - k, true
	}
	rem := (k - bsCount) % (2 * unit)
	if rem == 0 {
		return false, 0, false
	}
	if rem == unit {
		return true, 0, false
	}
	return false, pos, true
}

// scanBalancedDelim scans a JSON object ({...}) or array ([...]) starting at
// openPos, handling arbitrary JSON string escaping depths (bsCount = 0, 1, 3, ...).
// Returns end offset and closed=true if balanced, or the truncation offset and
// closed=false if terminated early by EOF, outer quote, or raw EOL inside escaped JSON.
func scanBalancedDelim(s string, openPos int, openCh, closeCh byte, bsCount int) (end int, closed bool) {
	unit := bsCount + 1
	depth := 0
	inStr := false
	bsRun := 0
	for i := openPos; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			bsRun++
			continue
		}
		if c == '"' {
			var stopPos int
			var stop bool
			inStr, stopPos, stop = advanceBalancedQuote(inStr, bsRun, bsCount, unit, i)
			bsRun = 0
			if stop {
				return stopPos, false
			}
			continue
		}
		bsRun = 0
		if bsCount > 0 && (c == '\r' || c == '\n') {
			return i, false
		}
		if inStr {
			continue
		}
		if c == openCh {
			depth++
		} else if c == closeCh {
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	return len(s), false
}

// redactSensitiveJSONObjects replaces nested JSON objects assigned to auth_data
// (compact, pretty-printed, single/multi-level JSON-escaped, or truncated) with "[*REDACTED*]".
func redactSensitiveJSONObjects(s string) string {
	var b strings.Builder
	last := 0
	for {
		loc := authDataObjectRegex.FindStringSubmatchIndex(s[last:])
		if loc == nil {
			break
		}
		prefix := s[last+loc[2] : last+loc[3]]
		qTok, bsCount := detectJSONQuoteToken(prefix)
		bracePos := last + loc[1] - 1
		b.WriteString(s[last:bracePos])

		end, _ := scanBalancedDelim(s, bracePos, '{', '}', bsCount)
		b.WriteString(qTok)
		b.WriteString("[*REDACTED*]")
		b.WriteString(qTok)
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

func findSingleQuoteEnd(s string, valStart int) (int, int, bool) {
	for i := valStart; i < len(s); i++ {
		if s[i] == '\r' || s[i] == '\n' {
			return i, i, false
		}
		if s[i] == '\'' {
			if i+1 < len(s) && s[i+1] == '\'' {
				i++
				continue
			}
			return i, i + 1, true
		}
	}
	return len(s), len(s), false
}

func classifyEscapedQuote(k, bsCount, unit, pos int) (closeStart, closeEnd int, done, closed bool) {
	if k < bsCount {
		return pos - k, pos - k, true, false
	}
	rem := (k - bsCount) % (2 * unit)
	if rem == 0 {
		return pos - bsCount, pos + 1, true, true
	}
	if rem == unit {
		return 0, 0, false, false
	}
	return pos, pos, true, false
}

// findMatchingQuoteEnd returns the start/end indices of the closing quote matching
// qOpen on the same line and closed=true; if the value is truncated by EOL, EOF,
// or an outer quote (fewer backslashes than qOpen), returns the truncation offset
// and closed=false so callers redact fail-closed instead of leaking truncated secrets.
func findMatchingQuoteEnd(s string, valStart int, qOpen string) (closeStart, closeEnd int, closed bool) {
	if len(qOpen) == 0 {
		return len(s), len(s), false
	}
	quoteChar := qOpen[len(qOpen)-1]
	bsCount := len(qOpen) - 1
	if quoteChar == '\'' && bsCount == 0 {
		return findSingleQuoteEnd(s, valStart)
	}
	if quoteChar != '"' && quoteChar != '\'' {
		return len(s), len(s), false
	}
	unit := bsCount + 1
	bsRun := 0
	for i := valStart; i < len(s); i++ {
		c := s[i]
		if c == '\\' {
			bsRun++
			continue
		}
		if c == quoteChar {
			cs, ce, done, cl := classifyEscapedQuote(bsRun, bsCount, unit, i)
			bsRun = 0
			if done {
				return cs, ce, cl
			}
			continue
		}
		bsRun = 0
		if c == '\r' || c == '\n' {
			return i, i, false
		}
	}
	return len(s), len(s), false
}

func redactSensitiveKVQuoted(s string) string {
	var b strings.Builder
	last := 0
	searchFrom := 0
	for searchFrom < len(s) {
		loc := sensitiveKVQuotedPrefixRegex.FindStringSubmatchIndex(s[searchFrom:])
		if loc == nil {
			break
		}
		matchStart := searchFrom + loc[0]
		prefix := s[searchFrom+loc[2] : searchFrom+loc[3]]
		qOpen := s[searchFrom+loc[4] : searchFrom+loc[5]]
		valStart := searchFrom + loc[1]

		closeStart, closeEnd, closed := findMatchingQuoteEnd(s, valStart, qOpen)
		val := s[valStart:closeStart]
		b.WriteString(s[last:matchStart])
		if closed && isAlreadyMasked(val) {
			b.WriteString(s[matchStart:closeEnd])
		} else {
			b.WriteString(prefix)
			b.WriteString(qOpen)
			b.WriteString("*REDACTED*")
			if closed {
				b.WriteString(qOpen)
			}
		}
		last = closeEnd
		searchFrom = closeEnd
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func isAlreadyMaskedArrayInner(inner, qTok string) bool {
	t := strings.TrimSpace(inner)
	if t == "" {
		return true
	}
	if qTok != "" && strings.HasPrefix(t, qTok) && strings.HasSuffix(t, qTok) && len(t) >= 2*len(qTok) {
		t = t[len(qTok) : len(t)-len(qTok)]
	}
	return isAlreadyMasked(t)
}

func redactSensitiveKVArrays(s string) string {
	var b strings.Builder
	last := 0
	for {
		loc := sensitiveKVArrayPrefixRegex.FindStringSubmatchIndex(s[last:])
		if loc == nil {
			break
		}
		prefix := s[last+loc[2] : last+loc[3]]
		qTok, bsCount := detectJSONQuoteToken(prefix)
		bracketPos := last + loc[1] - 1
		end, closed := scanBalancedDelim(s, bracketPos, '[', ']', bsCount)

		if closed && isAlreadyMaskedArrayInner(s[bracketPos+1:end-1], qTok) {
			b.WriteString(s[last:end])
		} else {
			b.WriteString(s[last:bracketPos])
			b.WriteByte('[')
			b.WriteString(qTok)
			b.WriteString("*REDACTED*")
			b.WriteString(qTok)
			if closed {
				b.WriteByte(']')
			}
		}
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

func isUnquotedValueDelim(c byte) bool {
	switch c {
	case ' ', '\t', '&', ',', ';', ')', ']', '}', '\r', '\n':
		return true
	}
	return false
}

func leadingMaskedTokenLen(s string) int {
	for _, tok := range []string{"[*REDACTED*]", "*REDACTED*", "[REDACTED]"} {
		if strings.HasPrefix(s, tok) {
			if len(s) == len(tok) || isUnquotedValueDelim(s[len(tok)]) {
				return len(tok)
			}
		}
	}
	return 0
}

func isUnquotedKVSkipStart(c byte) bool {
	switch c {
	case '\r', '\n', '"', '\'', '\\', '[', '{', '}':
		return true
	}
	return false
}

func findLineEnd(s string, from int) int {
	for from < len(s) && s[from] != '\r' && s[from] != '\n' {
		from++
	}
	return from
}

func findUnquotedKVEnd(s, prefix string, valStart, lineEnd int) int {
	valEnd := lineEnd
	if br := strings.IndexByte(s[valStart:lineEnd], '}'); br >= 0 {
		valEnd = valStart + br
	}
	if strings.HasSuffix(prefix, "=") {
		// Compact key=value pairs in URLs and log lines end at token delimiters.
		for i := valStart; i < valEnd; i++ {
			if isUnquotedValueDelim(s[i]) || s[i] == '"' || s[i] == '\'' {
				return i
			}
		}
		return valEnd
	}
	if nextLoc := sensitiveKVUnquotedPrefixRegex.FindStringSubmatchIndex(s[valStart:valEnd]); nextLoc != nil && nextLoc[0] > 0 {
		cut := valStart + nextLoc[0]
		for cut > valStart && (s[cut-1] == ' ' || s[cut-1] == '\t' || s[cut-1] == ',' || s[cut-1] == ';') {
			cut--
		}
		if cut > valStart {
			return cut
		}
	}
	return valEnd
}

func redactSensitiveUnquotedKV(s string) string {
	var b strings.Builder
	last := 0
	searchFrom := 0
	for searchFrom < len(s) {
		loc := sensitiveKVUnquotedPrefixRegex.FindStringSubmatchIndex(s[searchFrom:])
		if loc == nil {
			break
		}
		matchStart := searchFrom + loc[0]
		prefix := s[searchFrom+loc[2] : searchFrom+loc[3]]
		valStart := searchFrom + loc[1]
		if valStart >= len(s) {
			break
		}
		if isUnquotedKVSkipStart(s[valStart]) {
			searchFrom = valStart
			continue
		}
		lineEnd := findLineEnd(s, valStart)
		if mlen := leadingMaskedTokenLen(s[valStart:lineEnd]); mlen > 0 {
			searchFrom = valStart + mlen
			continue
		}
		valEnd := findUnquotedKVEnd(s, prefix, valStart, lineEnd)
		if valEnd <= valStart {
			searchFrom = valStart + 1
			continue
		}
		if isAlreadyMasked(s[valStart:valEnd]) {
			searchFrom = valEnd
			continue
		}
		b.WriteString(s[last:matchStart])
		b.WriteString(prefix)
		b.WriteString("*REDACTED*")
		last = valEnd
		searchFrom = valEnd
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if ca == cb {
			continue
		}
		if ca >= 'A' && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if cb >= 'A' && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// findClosingTagCaseFold ищет закрывающий ASCII-тег closeTag (в нижнем регистре)
// напрямую по байтам s[from:] за O(N) без аллокаций и без сдвига UTF-8 индексов.
func findClosingTagCaseFold(s string, from int, closeTag string) int {
	n := len(closeTag)
	if n == 0 || from+n > len(s) {
		return -1
	}
	for i := from; i <= len(s)-n; {
		rel := strings.IndexByte(s[i:len(s)-n+1], '<')
		if rel < 0 {
			return -1
		}
		pos := i + rel
		if asciiEqualFold(s[pos:pos+n], closeTag) {
			return pos
		}
		i = pos + 1
	}
	return -1
}

// redactOpenVPNAndPEM redacts OpenVPN XML secret blocks (<key>, <tls-auth>,
// <tls-crypt>, <tls-crypt-v2>) and PEM private/static key blocks (fail-closed
// for truncated blocks).
func redactOpenVPNAndPEM(s string) string {
	idx := openvpnXMLTagOpenRegex.FindAllStringSubmatchIndex(s, -1)
	out := s
	if len(idx) > 0 {
		var b strings.Builder
		b.Grow(len(s))
		last := 0
		for _, m := range idx {
			if m[0] < last {
				continue
			}
			tagName := strings.ToLower(s[m[2]:m[3]])
			closeTag := "</" + tagName + ">"
			b.WriteString(s[last:m[1]])
			b.WriteString("[REDACTED]")
			closePos := findClosingTagCaseFold(s, m[1], closeTag)
			if closePos < 0 {
				b.WriteString(closeTag)
				last = len(s)
				break
			}
			b.WriteString(s[closePos : closePos+len(closeTag)])
			last = closePos + len(closeTag)
		}
		if last < len(s) {
			b.WriteString(s[last:])
		}
		out = b.String()
	}
	return pemPrivateKeyRegex.ReplaceAllString(out, "[REDACTED_PEM]")
}

func redactSensitiveText(s string, maskLAN bool) string {
	// 1. Strip ANSI and carriage returns
	cleaned := StripANSI(s)
	cleaned = StripCarriageReturns(cleaned)
	cleaned = NormalizeTimestamps(cleaned)

	// 1.5. Redact OpenVPN XML secret blocks and PEM private/static keys
	cleaned = redactOpenVPNAndPEM(cleaned)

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
