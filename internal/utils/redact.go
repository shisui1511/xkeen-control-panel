package utils

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	// urlTokenRegex matches sensitive URL query parameters.
	urlTokenRegex = regexp.MustCompile(`(?i)\b(token|access_token|api_key|apikey|secret|key|password|pass|auth|pbk|sid|spx|obfs-password|short_id|short-id|shortid)=([^&\s"'<>#]+)`)

	// urlSubPathRegex matches token segments in HTTP(S) subscription paths.
	urlSubPathRegex = regexp.MustCompile(`(?i)(https?://[^\s"'<>/?#]+/(?:api/)?(?:sub|subscribe|subscription|link)/)([^\s"'<>/?#]+)`)

	// urlUserinfoRegex matches credentials in URL userinfo (scheme://user:pass@host).
	urlUserinfoRegex = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)([^\s"'<>/?#@]+)@`)

	// shareLinkRegex matches proxy share links with embedded credentials/keys.
	shareLinkRegex = regexp.MustCompile(`(?i)\b(vless|vmess|trojan|ss|ssr|hysteria2|hysteria|tuic|wireguard)://[^\s"'<>]+`)

	// bearerRegex matches Authorization Bearer tokens.
	bearerRegex = regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9_\-\.+=/]+`)

	// sensitiveKeyAlt is the shared alternation of sensitive key names.
	sensitiveKeyAlt = `(?:mihomo_secret|mihomo-secret|mihomoSecret|obfs-password|obfs_password|obfsPassword|password_hash|password-hash|passwordHash|access_token|access-token|accessToken|api_key|api-key|apiKey|auth-str|auth_str|authStr|secret-key|secret_key|secretKey|privateKey|private_key|private-key|publicKey|public_key|public-key|shortIds|short_ids|short-ids|shortId|short_id|short-id|pre-shared-key|pre_shared_key|preSharedKey|header-protection-key|header_protection_key|headerProtectionKey|psk|password|secret|uuid|token|auth)`

	// sensitiveUUIDFieldRegex matches JSON/YAML "id" fields carrying a UUID value
	// (e.g. Xray user IDs when JSONC falls back to text redaction).
	sensitiveUUIDFieldRegex = regexp.MustCompile(`(?i)(["']?\bid\b["']?\s*[:=]\s*)(["']?)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}(["']?)`)

	// sensitiveKVArrayRegex matches inline array values for sensitive keys (e.g. "shortIds": ["a1b2"]).
	sensitiveKVArrayRegex = regexp.MustCompile(`(?i)(["']?\b` + sensitiveKeyAlt + `\b["']?\s*[:=]\s*)\[[^\]\r\n]*\]`)

	// sensitiveKVQuotedRegex matches quoted sensitive values ("...", '...'); the
	// value may contain spaces and commas — capture up to the closing quote.
	sensitiveKVQuotedRegex = regexp.MustCompile(`(?i)(["']?\b` + sensitiveKeyAlt + `\b["']?\s*[:=]\s*)(["'])[^"'\r\n]*(["'])`)

	// sensitiveKVRegex matches unquoted sensitive values in logs/configs. The
	// value class is widened to the end of the line (minus quotes and closing
	// brace) so secrets containing spaces/commas are fully redacted rather than
	// truncated at the first whitespace. The value must start with a
	// non-space/non-quote/non-bracket char so quoted or array values (already
	// handled above) are not re-matched.
	sensitiveKVRegex = regexp.MustCompile(`(?i)(["']?\b` + sensitiveKeyAlt + `\b["']?\s*[:=]\s*)[^\s"'\[\r\n}][^"'\r\n}]*`)

	// lanIPRegex matches private IPv4 addresses.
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

// RedactSensitiveText replaces passwords, tokens, Reality keys, URL credentials,
// proxy share links, LAN IPs and cleans control characters.
func RedactSensitiveText(s string) string {
	return redactSensitiveText(s, true)
}

// RedactSensitiveTextPreservePrivate replaces all secrets, tokens, URL credentials
// and proxy share links like RedactSensitiveText, while preserving private RFC 1918,
// loopback and link-local IP addresses (used in raw subscription diagnostics).
func RedactSensitiveTextPreservePrivate(s string) string {
	return redactSensitiveText(s, false)
}

func redactSensitiveText(s string, maskLAN bool) string {
	// 1. Strip ANSI and carriage returns
	cleaned := StripANSI(s)
	cleaned = StripCarriageReturns(cleaned)
	cleaned = NormalizeTimestamps(cleaned)

	// 2. Redact proxy share links, URL userinfo and subscription path/query tokens
	cleaned = redactShareLinks(cleaned)
	cleaned = redactURLUserinfo(cleaned)
	cleaned = urlSubPathRegex.ReplaceAllString(cleaned, "${1}[REDACTED]")
	cleaned = urlTokenRegex.ReplaceAllString(cleaned, "${1}=*REDACTED*")

	// 3. Redact Bearer tokens
	cleaned = bearerRegex.ReplaceAllString(cleaned, "${1}*REDACTED*")

	// 4. Redact Key-Value pairs (UUID id fields, arrays and quoted values first, then unquoted-to-EOL)
	cleaned = sensitiveUUIDFieldRegex.ReplaceAllString(cleaned, "${1}${2}*REDACTED*${3}")
	cleaned = sensitiveKVArrayRegex.ReplaceAllString(cleaned, "${1}[*REDACTED*]")
	cleaned = sensitiveKVQuotedRegex.ReplaceAllString(cleaned, "${1}${2}*REDACTED*${3}")
	cleaned = sensitiveKVRegex.ReplaceAllString(cleaned, "${1}*REDACTED*")

	// 5. Mask LAN IPs when requested
	if maskLAN {
		cleaned = lan192Regex.ReplaceAllString(cleaned, "192.168.***.***")
		cleaned = lan172Regex.ReplaceAllString(cleaned, "172.${1}.***.***")
		cleaned = lan10Regex.ReplaceAllString(cleaned, "10.***.***.***")
	}

	return cleaned
}

// isPreMaskedCredential сообщает, что учётные данные уже сокращены до формата
// MaskSecret («abcd…» или «method:abcd…») из пакета nodes.
func isPreMaskedCredential(cred string) bool {
	if !strings.HasSuffix(cred, "…") {
		return false
	}
	if _, secret, ok := strings.Cut(cred, ":"); ok {
		cred = secret
	}
	return utf8.RuneCountInString(cred) <= 5
}

func redactShareLinks(s string) string {
	return shareLinkRegex.ReplaceAllStringFunc(s, func(m string) string {
		scheme, rest, ok := strings.Cut(m, "://")
		if !ok {
			return m
		}
		authority := rest
		if idx := strings.IndexAny(authority, "?#"); idx >= 0 {
			authority = authority[:idx]
		}
		if userinfo, _, hasAt := strings.Cut(authority, "@"); hasAt {
			if isPreMaskedCredential(userinfo) {
				return m
			}
		} else if isPreMaskedCredential(authority) {
			return m
		}
		return scheme + "://[REDACTED]"
	})
}

func redactURLUserinfo(s string) string {
	return urlUserinfoRegex.ReplaceAllStringFunc(s, func(m string) string {
		scheme, rest, ok := strings.Cut(m, "://")
		if !ok {
			return m
		}
		userinfo := strings.TrimSuffix(rest, "@")
		if isPreMaskedCredential(userinfo) {
			return m
		}
		return scheme + "://[REDACTED]@"
	})
}
