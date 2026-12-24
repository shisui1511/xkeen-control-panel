package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// DefaultXKeenConfigDir is where XKeen keeps its own settings on Entware.
const DefaultXKeenConfigDir = "/opt/etc/xkeen"

// XKeen settings file kinds exposed to the UI.
const (
	XKeenPortProxying = "port_proxying"
	XKeenPortExclude  = "port_exclude"
	XKeenIPExclude    = "ip_exclude"
	XKeenConfigJSON   = "xkeen_json"
)

var xkeenSettingsFiles = map[string]string{
	XKeenPortProxying: "port_proxying.lst",
	XKeenPortExclude:  "port_exclude.lst",
	XKeenIPExclude:    "ip_exclude.lst",
	XKeenConfigJSON:   "xkeen.json",
}

// xkeenSettingsOrder fixes the order in which files are listed in the UI.
var xkeenSettingsOrder = []string{XKeenPortProxying, XKeenPortExclude, XKeenIPExclude, XKeenConfigJSON}

// MaxXKeenSettingsSize bounds a single settings file (ip_exclude can hold
// thousands of subnets, but anything beyond this is a mistake).
const MaxXKeenSettingsSize = 512 * 1024

const (
	maxXKeenSettingsSize = MaxXKeenSettingsSize
	maxXKeenJSONDepth    = 64
	maxXKeenArrayEntries = 512
	maxXKeenIssues       = 256
)

// xkeenBackupsKept is how many previous versions of each file are retained.
const xkeenBackupsKept = 5

// ErrUnknownXKeenSetting is returned for an unsupported settings kind.
var ErrUnknownXKeenSetting = errors.New("unknown xkeen settings kind")

// ErrXKeenConfigDirMissing is returned when XKeen's config directory does not
// exist, i.e. XKeen is not installed yet.
var ErrXKeenConfigDirMissing = errors.New("xkeen config directory not found")

// XKeenSettingsIssue describes one problem found during validation.
// Severity is "error" (XKeen would drop or reject it) or "warning".
type XKeenSettingsIssue struct {
	Line     int    `json:"line,omitempty"`
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Value    string `json:"value,omitempty"`
}

// XKeenSettingsFile is one settings file with its validation summary.
type XKeenSettingsFile struct {
	Kind    string               `json:"kind"`
	Path    string               `json:"path"`
	Exists  bool                 `json:"exists"`
	Content string               `json:"content"`
	Entries int                  `json:"entries"`
	Issues  []XKeenSettingsIssue `json:"issues"`
}

// XKeenSettingsService reads, validates and writes XKeen's own settings:
// proxied/excluded ports, excluded IPs and xkeen.json.
type XKeenSettingsService struct {
	dir       string
	backupDir string
	validator *utils.PathValidator
	now       func() time.Time
}

func NewXKeenSettingsService(dir, dataDir string, allowedRoots []string) *XKeenSettingsService {
	if dir == "" {
		dir = DefaultXKeenConfigDir
	}
	return &XKeenSettingsService{
		dir:       dir,
		backupDir: filepath.Join(dataDir, "backup", "xkeen"),
		validator: utils.NewPathValidator(allowedRoots),
		now:       time.Now,
	}
}

func (s *XKeenSettingsService) pathFor(kind string) (string, error) {
	name, ok := xkeenSettingsFiles[kind]
	if !ok {
		return "", ErrUnknownXKeenSetting
	}
	return s.validator.Validate(filepath.Join(s.dir, name))
}

// List returns every settings file with content and validation issues.
// Cross-file checks (proxied and excluded ports both set) are included.
func (s *XKeenSettingsService) List() ([]XKeenSettingsFile, error) {
	if _, err := os.Stat(s.dir); errors.Is(err, os.ErrNotExist) {
		return nil, ErrXKeenConfigDirMissing
	}
	files := make([]XKeenSettingsFile, 0, len(xkeenSettingsOrder))
	for _, kind := range xkeenSettingsOrder {
		f, err := s.Get(kind)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, nil
}

// Get reads one settings file. A missing file is reported with Exists=false.
func (s *XKeenSettingsService) Get(kind string) (XKeenSettingsFile, error) {
	path, err := s.pathFor(kind)
	if err != nil {
		return XKeenSettingsFile{}, err
	}
	f := XKeenSettingsFile{Kind: kind, Path: path}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		f.Exists = true
		f.Content = string(data)
	case errors.Is(err, os.ErrNotExist):
	default:
		return XKeenSettingsFile{}, err
	}
	f.Entries, f.Issues = s.Validate(kind, f.Content)
	return f, nil
}

// Validate checks content for the given kind. It returns the number of
// effective entries and the issues found, including the conflict between
// proxied and excluded ports which XKeen resolves by ignoring exclusions.
func (s *XKeenSettingsService) Validate(kind, content string) (int, []XKeenSettingsIssue) {
	if len(content) > maxXKeenSettingsSize {
		return 0, []XKeenSettingsIssue{{Severity: "error", Code: "invalid_structure", Value: "content exceeds 512 KiB"}}
	}
	var entries int
	var issues []XKeenSettingsIssue
	switch kind {
	case XKeenPortProxying, XKeenPortExclude:
		entries, issues = ValidateXKeenPorts(content)
		if entries > 0 {
			other := XKeenPortExclude
			code := "ports_exclude_ignored"
			if kind == XKeenPortExclude {
				other = XKeenPortProxying
				code = "ports_exclude_overridden"
			}
			if otherPath, err := s.pathFor(other); err == nil {
				if data, err := os.ReadFile(otherPath); err == nil {
					if n, _ := ValidateXKeenPorts(string(data)); n > 0 {
						issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: code})
					}
				}
			}
		}
	case XKeenIPExclude:
		entries, issues = ValidateXKeenIPs(content)
	case XKeenConfigJSON:
		entries, issues = ValidateXKeenJSON(content)
	}
	if issues == nil {
		issues = []XKeenSettingsIssue{}
	}
	return entries, issues
}

// Save validates and atomically writes a settings file, keeping a backup of
// the previous version. Content with errors is rejected and nothing is written.
func (s *XKeenSettingsService) Save(kind, content string) (XKeenSettingsFile, error) {
	path, err := s.pathFor(kind)
	if err != nil {
		return XKeenSettingsFile{}, err
	}
	if len(content) > maxXKeenSettingsSize {
		return XKeenSettingsFile{}, fmt.Errorf("content exceeds %d bytes", maxXKeenSettingsSize)
	}
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}

	entries, issues := s.Validate(kind, content)
	for _, is := range issues {
		if is.Severity == "error" {
			return XKeenSettingsFile{Kind: kind, Path: path, Content: content, Entries: entries, Issues: issues}, ErrXKeenSettingsInvalid
		}
	}

	if prev, err := os.ReadFile(path); err == nil {
		if string(prev) == content {
			return XKeenSettingsFile{Kind: kind, Path: path, Exists: true, Content: content, Entries: entries, Issues: issues}, nil
		}
		s.backup(kind, prev)
	}

	perm := os.FileMode(0o644)
	if kind == XKeenConfigJSON {
		perm = 0o600
	} else if st, err := os.Stat(path); err == nil {
		perm = st.Mode().Perm()
	}
	if err := utils.AtomicWriteFile(path, []byte(content), perm); err != nil {
		return XKeenSettingsFile{}, err
	}
	return XKeenSettingsFile{Kind: kind, Path: path, Exists: true, Content: content, Entries: entries, Issues: issues}, nil
}

// ErrXKeenSettingsInvalid is returned by Save when validation found errors.
var ErrXKeenSettingsInvalid = errors.New("xkeen settings contain errors")

func (s *XKeenSettingsService) backup(kind string, data []byte) {
	if err := os.MkdirAll(s.backupDir, 0o755); err != nil {
		return
	}
	name := xkeenSettingsFiles[kind]
	stamp := s.now().Format("20060102-150405")
	_ = os.WriteFile(filepath.Join(s.backupDir, name+"."+stamp), data, 0o600)

	matches, _ := filepath.Glob(filepath.Join(s.backupDir, name+".*"))
	if len(matches) <= xkeenBackupsKept {
		return
	}
	sort.Strings(matches)
	for _, old := range matches[:len(matches)-xkeenBackupsKept] {
		_ = os.Remove(old)
	}
}

// xkeenListLines yields the meaningful part of each line the way XKeen's
// init script reads them: CR and "#" comments stripped, blanks skipped.
func xkeenListLines(content string, fn func(lineNo int, value string)) {
	for i, raw := range strings.Split(content, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		if idx := strings.IndexByte(line, '#'); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if line != "" {
			fn(i+1, line)
		}
	}
}

// ValidateXKeenPorts checks a port list: single ports or ranges written as
// "a:b" or "a-b", separated by newlines or commas. XKeen silently drops
// invalid values, so every one of them is reported as an error.
func ValidateXKeenPorts(content string) (int, []XKeenSettingsIssue) {
	var issues []XKeenSettingsIssue
	entries := 0
	xkeenListLines(content, func(lineNo int, line string) {
		for _, token := range strings.Split(line, ",") {
			token = strings.Join(strings.Fields(token), "")
			if token == "" {
				continue
			}
			if !validPortToken(token) {
				issues = append(issues, XKeenSettingsIssue{Line: lineNo, Severity: "error", Code: "invalid_port", Value: token})
				continue
			}
			entries++
		}
	})
	return entries, issues
}

func validPortToken(token string) bool {
	token = strings.ReplaceAll(token, "-", ":")
	parts := strings.Split(token, ":")
	if len(parts) > 2 {
		return false
	}
	for _, p := range parts {
		if p == "" || strings.TrimLeft(p, "0123456789") != "" {
			return false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	return true
}

// ValidateXKeenIPs checks the excluded address list: one IPv4/IPv6 address
// or CIDR subnet per line. Local and private networks are flagged because
// they never reach the proxy anyway and only bloat the ipset.
func ValidateXKeenIPs(content string) (int, []XKeenSettingsIssue) {
	var issues []XKeenSettingsIssue
	entries := 0
	xkeenListLines(content, func(lineNo int, line string) {
		prefix, err := parseAddrOrPrefix(line)
		if err != nil {
			issues = append(issues, XKeenSettingsIssue{Line: lineNo, Severity: "error", Code: "invalid_ip", Value: line})
			return
		}
		entries++
		addr := prefix.Addr()
		if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsUnspecified() {
			issues = append(issues, XKeenSettingsIssue{Line: lineNo, Severity: "warning", Code: "local_ip", Value: line})
		}
		if prefix.Masked() != prefix {
			issues = append(issues, XKeenSettingsIssue{Line: lineNo, Severity: "warning", Code: "host_bits_set", Value: line})
		}
	})
	return entries, issues
}

func parseAddrOrPrefix(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		return netip.ParsePrefix(s)
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	if addr.Zone() != "" {
		return netip.Prefix{}, errors.New("zoned address")
	}
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// ValidateXKeenJSON checks xkeen.json (JSON with comments) against the full
// XKeen 2.1/2.2 schema. Unknown future keys are tolerated, and null or empty
// strings "" on optional scalar fields are treated as unset per the official
// XKeen template.
func ValidateXKeenJSON(content string) (int, []XKeenSettingsIssue) {
	if len(content) > maxXKeenSettingsSize {
		return 0, []XKeenSettingsIssue{{Severity: "error", Code: "invalid_structure", Value: "content exceeds 512 KiB"}}
	}
	stripped := strings.TrimSpace(StripJSONComments(content))
	if stripped == "" {
		return 0, nil
	}
	if !utils.WithinJSONDepth([]byte(stripped), maxXKeenJSONDepth) {
		return 0, []XKeenSettingsIssue{{Severity: "error", Code: "invalid_json", Value: "JSON nesting exceeds maximum depth"}}
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stripped), &root); err != nil {
		issue := XKeenSettingsIssue{Severity: "error", Code: "invalid_json", Value: err.Error()}
		var syntaxErr *json.SyntaxError
		if errors.As(err, &syntaxErr) {
			issue.Line = 1 + strings.Count(stripped[:min(int(syntaxErr.Offset), len(stripped))], "\n")
		}
		return 0, []XKeenSettingsIssue{issue}
	}

	raw, ok := root["xkeen"]
	if !ok || isJSONNull(raw) {
		return len(root), nil
	}
	var xk map[string]json.RawMessage
	if err := json.Unmarshal(raw, &xk); err != nil || xk == nil {
		val := "xkeen"
		if err != nil {
			val = err.Error()
		}
		return len(root), []XKeenSettingsIssue{{Severity: "error", Code: "invalid_structure", Value: val}}
	}

	var issues []XKeenSettingsIssue
	issues = append(issues, validateXKeenTopScalars(xk)...)
	issues = append(issues, validateXKeenPolicyNames(xk)...)
	issues = append(issues, validateXKeenPolicies(xk["policy"])...)
	issues = append(issues, validateXKeenXray(xk["xray"])...)
	issues = append(issues, validateXKeenMihomo(xk["mihomo"])...)
	if len(issues) > maxXKeenIssues {
		issues = issues[:maxXKeenIssues]
	}
	return len(root), issues
}

func isJSONNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func parseJSONString(raw json.RawMessage) (string, bool) {
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func parseJSONBoolOrEmpty(raw json.RawMessage) (val, set, ok bool) {
	if isJSONNull(raw) {
		return false, false, true
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b, true, true
	}
	if s, isStr := parseJSONString(raw); isStr && s == "" {
		return false, false, true
	}
	return false, false, false
}

func parseJSONIntOrStr(raw json.RawMessage) (val int, set bool, rawVal string, ok bool) {
	if isJSONNull(raw) {
		return 0, false, "", true
	}
	if s, isStr := parseJSONString(raw); isStr {
		if s == "" {
			return 0, false, "", true
		}
		n, err := strconv.Atoi(s)
		if err != nil {
			return 0, true, s, false
		}
		return n, true, s, true
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var num json.Number
	if err := dec.Decode(&num); err == nil {
		numStr := num.String()
		n, err := strconv.Atoi(numStr)
		if err != nil {
			return 0, true, numStr, false
		}
		return n, true, numStr, true
	}
	return 0, true, strings.TrimSpace(string(raw)), false
}

func parseJSONFloatOrStr(raw json.RawMessage) (val float64, set bool, rawVal string, ok bool) {
	if isJSONNull(raw) {
		return 0, false, "", true
	}
	if s, isStr := parseJSONString(raw); isStr {
		if s == "" {
			return 0, false, "", true
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, true, s, false
		}
		return f, true, s, true
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
		return f, true, strconv.FormatFloat(f, 'f', -1, 64), true
	}
	return 0, true, strings.TrimSpace(string(raw)), false
}

func isValidRCIToken(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		isAlphaNum := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		isPunct := c == '.' || c == '_' || c == '~' || c == '+' || c == '/' || c == '=' || c == '-'
		if !isAlphaNum && !isPunct {
			return false
		}
	}
	return true
}

func isValidHTTPURL(s string) bool {
	for _, r := range s {
		if r <= 0x20 || r == 0x7f {
			return false
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}

var forbiddenBackupsDirs = map[string]bool{
	"/":               true,
	"/bin":            true,
	"/dev":            true,
	"/etc":            true,
	"/lib":            true,
	"/proc":           true,
	"/sbin":           true,
	"/sys":            true,
	"/usr":            true,
	"/opt":            true,
	"/opt/bin":        true,
	"/opt/etc":        true,
	"/opt/etc/xkeen":  true,
	"/opt/etc/xray":   true,
	"/opt/etc/mihomo": true,
	"/opt/etc/xcp":    true,
	"/opt/sbin":       true,
	"/opt/tmp":        true,
	"/opt/var":        true,
}

func isBackupsDirChar(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
		c == '.' || c == '_' || c == '/' || c == '-'
}

func hasDotPathSegment(s string) bool {
	for _, seg := range strings.Split(s, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func isValidBackupsDir(s string) bool {
	if s == "" {
		return true
	}
	if !strings.HasPrefix(s, "/") || hasDotPathSegment(s) {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isBackupsDirChar(s[i]) {
			return false
		}
	}
	return !forbiddenBackupsDirs[path.Clean(s)]
}

func hasPolicyNameInvalidChars(s string) bool {
	for _, r := range s {
		if r == '|' || r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func isSafeBaseFileName(s string) bool {
	if s == "" || s == "." || s == ".." || strings.TrimSpace(s) != s {
		return false
	}
	if strings.ContainsAny(s, `/\`) || strings.Contains(s, "..") {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

func validPolicyPortList(portStr string) bool {
	s := strings.TrimSpace(portStr)
	if s == "" || strings.HasPrefix(s, "!!") {
		return false
	}
	s = strings.TrimPrefix(s, "!")
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	parts := strings.Split(s, ",")
	for _, rawTok := range parts {
		tok := strings.TrimSpace(rawTok)
		if tok == "" || strings.HasPrefix(tok, "!!") {
			return false
		}
		tok = strings.TrimPrefix(tok, "!")
		tok = strings.Join(strings.Fields(tok), "")
		if tok == "" || !validPortToken(tok) {
			return false
		}
	}
	return true
}

func validateXKeenTopScalars(xk map[string]json.RawMessage) []XKeenSettingsIssue {
	var issues []XKeenSettingsIssue
	issues = append(issues, validateXKeenAuthAndDownload(xk)...)
	issues = append(issues, validateXKeenPathsAndKillswitch(xk)...)
	return issues
}

func validateXKeenAuthAndDownload(xk map[string]json.RawMessage) []XKeenSettingsIssue {
	var issues []XKeenSettingsIssue
	// rci_token: строго не эхоируем секретное значение в Issue.Value!
	if raw, ok := xk["rci_token"]; ok && !isJSONNull(raw) {
		if s, isStr := parseJSONString(raw); !isStr || !isValidRCIToken(s) {
			issues = append(issues, XKeenSettingsIssue{Severity: "error", Code: "rci_token_invalid"})
		}
	}
	if raw, ok := xk["verify_downloads"]; ok && !isJSONNull(raw) {
		issues = append(issues, validateVerifyDownloadsField(raw)...)
	}
	for _, pair := range [][2]string{
		{"retries_download", "retries_download_range"},
		{"retry_delay_download", "retry_delay_download_range"},
	} {
		if raw, ok := xk[pair[0]]; ok && !isJSONNull(raw) {
			if n, set, rawVal, valid := parseJSONIntOrStr(raw); !valid || (set && n < 1) {
				issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: pair[1], Value: rawVal})
			}
		}
	}
	return issues
}

func validateVerifyDownloadsField(raw json.RawMessage) []XKeenSettingsIssue {
	s, isStr := parseJSONString(raw)
	if !isStr {
		return []XKeenSettingsIssue{{Severity: "error", Code: "invalid_structure", Value: "verify_downloads"}}
	}
	if s != "" && s != "strict" && s != "warn" && s != "off" {
		return []XKeenSettingsIssue{{Severity: "warning", Code: "verify_downloads_value", Value: s}}
	}
	return nil
}

func validateXKeenPathsAndKillswitch(xk map[string]json.RawMessage) []XKeenSettingsIssue {
	var issues []XKeenSettingsIssue
	if raw, ok := xk["gh_proxy"]; ok && !isJSONNull(raw) {
		if s, isStr := parseJSONString(raw); !isStr {
			issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "gh_proxy_invalid", Value: strings.TrimSpace(string(raw))})
		} else if s != "" && !isValidHTTPURL(s) {
			issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "gh_proxy_invalid", Value: s})
		}
	}
	if raw, ok := xk["backups_dir"]; ok && !isJSONNull(raw) {
		if s, isStr := parseJSONString(raw); !isStr {
			issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "backups_dir_invalid", Value: strings.TrimSpace(string(raw))})
		} else if !isValidBackupsDir(s) {
			issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "backups_dir_invalid", Value: s})
		}
	}
	if raw, ok := xk["killswitch"]; ok && !isJSONNull(raw) {
		issues = append(issues, validateKillswitchField(raw)...)
	}
	return issues
}

func validateKillswitchField(raw json.RawMessage) []XKeenSettingsIssue {
	if _, _, isBoolOrEmpty := parseJSONBoolOrEmpty(raw); isBoolOrEmpty {
		return nil
	}
	s, isStr := parseJSONString(raw)
	if isStr && (s == "on" || s == "off") {
		return nil
	}
	val := s
	if !isStr {
		val = strings.TrimSpace(string(raw))
	}
	return []XKeenSettingsIssue{{Severity: "warning", Code: "killswitch_value", Value: val}}
}

func validateXKeenPolicyNames(xk map[string]json.RawMessage) []XKeenSettingsIssue {
	var issues []XKeenSettingsIssue
	effName := "xkeen"
	effFullName := "xkeen_full"

	if raw, ok := xk["policy_name"]; ok && !isJSONNull(raw) {
		s, isStr := parseJSONString(raw)
		if !isStr || hasPolicyNameInvalidChars(s) {
			issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "policy_name_invalid", Value: "policy_name"})
		} else if trimmed := strings.TrimSpace(s); trimmed != "" {
			effName = trimmed
		}
	}

	if raw, ok := xk["policy_full_name"]; ok && !isJSONNull(raw) {
		s, isStr := parseJSONString(raw)
		if !isStr || hasPolicyNameInvalidChars(s) {
			issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "policy_name_invalid", Value: "policy_full_name"})
		} else if trimmed := strings.TrimSpace(s); trimmed != "" {
			effFullName = trimmed
		}
	}

	if strings.EqualFold(effName, effFullName) {
		issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "policy_names_duplicate", Value: effName})
	}
	return issues
}

func parsePolicyPBR(raw json.RawMessage) bool {
	if isJSONNull(raw) {
		return false
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return b
	}
	if s, isStr := parseJSONString(raw); isStr {
		return strings.EqualFold(strings.TrimSpace(s), "true")
	}
	return false
}

func extractPolicyPortStr(rawPort json.RawMessage) string {
	if s, isStr := parseJSONString(rawPort); isStr {
		return strings.TrimSpace(s)
	}
	if n, set, numStr, isNum := parseJSONIntOrStr(rawPort); isNum && set && n >= 1 && n <= 65535 {
		return strings.TrimSpace(numStr)
	}
	return strings.TrimSpace(string(rawPort))
}

func validateXKeenPolicyItem(i int, p map[string]json.RawMessage) []XKeenSettingsIssue {
	var issues []XKeenSettingsIssue
	idxLabel := strconv.Itoa(i + 1)
	name, nameOK := parseJSONString(p["name"])
	switch {
	case !nameOK || strings.TrimSpace(name) == "":
		issues = append(issues, XKeenSettingsIssue{Severity: "error", Code: "policy_without_name", Value: idxLabel})
	case hasPolicyNameInvalidChars(name):
		issues = append(issues, XKeenSettingsIssue{Severity: "error", Code: "policy_name_invalid", Value: "policy[" + idxLabel + "].name"})
	}

	rawPort, hasPort := p["port"]
	if !hasPort || isJSONNull(rawPort) {
		return issues
	}
	portStr := extractPolicyPortStr(rawPort)
	if portStr == "" {
		return issues
	}
	if parsePolicyPBR(p["pbr"]) {
		label := strings.TrimSpace(name)
		if label == "" {
			label = idxLabel
		}
		issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "policy_pbr_ports_ignored", Value: label})
	} else if !validPolicyPortList(portStr) {
		issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "policy_port_invalid", Value: portStr})
	}
	return issues
}

func validateXKeenPolicies(raw json.RawMessage) []XKeenSettingsIssue {
	if isJSONNull(raw) {
		return nil
	}
	var policies []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &policies); err != nil {
		return []XKeenSettingsIssue{{Severity: "error", Code: "policy_not_array"}}
	}
	if len(policies) > maxXKeenArrayEntries {
		return []XKeenSettingsIssue{{Severity: "error", Code: "invalid_structure", Value: "policy exceeds 512 entries"}}
	}
	var issues []XKeenSettingsIssue
	for i, p := range policies {
		if p == nil {
			return []XKeenSettingsIssue{{Severity: "error", Code: "policy_not_array"}}
		}
		issues = append(issues, validateXKeenPolicyItem(i, p)...)
	}
	return issues
}

func validateXKeenXray(raw json.RawMessage) []XKeenSettingsIssue {
	if isJSONNull(raw) {
		return nil
	}
	var xobj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &xobj); err != nil || xobj == nil {
		return []XKeenSettingsIssue{{Severity: "error", Code: "invalid_structure", Value: "xray"}}
	}

	var issues []XKeenSettingsIssue
	for _, boolKey := range []string{"geofile_update", "geofile_symlinks"} {
		if v, exists := xobj[boolKey]; exists && !isJSONNull(v) {
			if _, _, ok := parseJSONBoolOrEmpty(v); !ok {
				issues = append(issues, XKeenSettingsIssue{Severity: "error", Code: "invalid_structure", Value: "xray." + boolKey})
			}
		}
	}

	if rawGeo, hasGeo := xobj["geodata"]; hasGeo {
		issues = append(issues, validateXKeenGeodata(rawGeo)...)
	}
	if rawSB, hasSB := xobj["speed_balancer"]; hasSB && !isJSONNull(rawSB) {
		issues = append(issues, validateXKeenSpeedBalancer(rawSB)...)
	}
	return issues
}

func validateXKeenGeodata(raw json.RawMessage) []XKeenSettingsIssue {
	if isJSONNull(raw) {
		return []XKeenSettingsIssue{{Severity: "error", Code: "geodata_invalid"}}
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil || len(entries) > maxXKeenArrayEntries {
		return []XKeenSettingsIssue{{Severity: "error", Code: "geodata_invalid"}}
	}
	var issues []XKeenSettingsIssue
	for i, itemRaw := range entries {
		var item map[string]json.RawMessage
		if err := json.Unmarshal(itemRaw, &item); err != nil || item == nil {
			issues = append(issues, XKeenSettingsIssue{Severity: "error", Code: "geodata_entry_invalid", Value: strconv.Itoa(i + 1)})
			continue
		}
		fileStr, fileOK := parseJSONString(item["file"])
		urlStr, urlOK := parseJSONString(item["url"])
		if !fileOK || !isSafeBaseFileName(fileStr) || !urlOK || !isValidHTTPURL(urlStr) {
			issues = append(issues, XKeenSettingsIssue{Severity: "error", Code: "geodata_entry_invalid", Value: strconv.Itoa(i + 1)})
		}
	}
	return issues
}

func validateXKeenSpeedBalancer(raw json.RawMessage) []XKeenSettingsIssue {
	var sb map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sb); err != nil || sb == nil {
		return []XKeenSettingsIssue{{Severity: "error", Code: "speed_balancer_invalid"}}
	}
	var issues []XKeenSettingsIssue
	issues = append(issues, validateSpeedBalancerBoolsAndInts(sb)...)
	issues = append(issues, validateSpeedBalancerStrings(sb)...)
	return issues
}

func validateSpeedBalancerBoolsAndInts(sb map[string]json.RawMessage) []XKeenSettingsIssue {
	var issues []XKeenSettingsIssue
	for _, k := range []string{"enabled", "log"} {
		if v, exists := sb[k]; exists && !isJSONNull(v) {
			if _, _, ok := parseJSONBoolOrEmpty(v); !ok {
				issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "speed_balancer_value", Value: k})
			}
		}
	}
	for _, spec := range []struct {
		key string
		min int
	}{
		{"interval", 1},
		{"max_time", 1},
		{"hysteresis", 0},
	} {
		if v, exists := sb[spec.key]; exists && !isJSONNull(v) {
			if n, set, _, ok := parseJSONIntOrStr(v); !ok || (set && n < spec.min) {
				issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "speed_balancer_value", Value: spec.key})
			}
		}
	}
	return issues
}

func validateSpeedBalancerStrings(sb map[string]json.RawMessage) []XKeenSettingsIssue {
	var issues []XKeenSettingsIssue
	if v, exists := sb["balancer"]; exists && !isJSONNull(v) {
		if _, ok := parseJSONString(v); !ok {
			issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "speed_balancer_value", Value: "balancer"})
		}
	}
	if v, exists := sb["test_url"]; exists && !isJSONNull(v) {
		if s, ok := parseJSONString(v); !ok || (s != "" && !isValidHTTPURL(s)) {
			issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "speed_balancer_value", Value: "test_url"})
		}
	}
	for _, k := range []string{"routing_file", "outbounds_file"} {
		if v, exists := sb[k]; exists && !isJSONNull(v) {
			if s, ok := parseJSONString(v); !ok || (s != "" && !isSafeBaseFileName(s)) {
				issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "speed_balancer_value", Value: k})
			}
		}
	}
	return issues
}

func validateXKeenMihomo(raw json.RawMessage) []XKeenSettingsIssue {
	if isJSONNull(raw) {
		return nil
	}
	var mobj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &mobj); err != nil || mobj == nil {
		return []XKeenSettingsIssue{{Severity: "error", Code: "invalid_structure", Value: "mihomo"}}
	}
	var issues []XKeenSettingsIssue
	if v, exists := mobj["gomemlimit_percent"]; exists && !isJSONNull(v) {
		if f, set, rawVal, ok := parseJSONFloatOrStr(v); !ok || (set && (f < 1 || f > 90)) {
			issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "gomemlimit_percent_range", Value: rawVal})
		}
	}
	if v, exists := mobj["gomemlimit_mb"]; exists && !isJSONNull(v) {
		if f, set, rawVal, ok := parseJSONFloatOrStr(v); !ok || (set && f < 64) {
			issues = append(issues, XKeenSettingsIssue{Severity: "warning", Code: "gomemlimit_mb_range", Value: rawVal})
		}
	}
	return issues
}

// StripJSONComments removes // and /* */ comments outside of string literals,
// keeping newlines so that line numbers of the remaining JSON are preserved.
func StripJSONComments(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inString, escaped := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			b.WriteByte(c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			b.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(s) {
			switch s[i+1] {
			case '/':
				for i < len(s) && s[i] != '\n' {
					i++
				}
				if i < len(s) {
					b.WriteByte('\n')
				}
				continue
			case '*':
				i += 2
				for i < len(s) && !(s[i] == '*' && i+1 < len(s) && s[i+1] == '/') {
					if s[i] == '\n' {
						b.WriteByte('\n')
					}
					i++
				}
				i++
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

// IsXKeenSettingsKind reports whether kind names a supported settings file.
func IsXKeenSettingsKind(kind string) bool {
	_, ok := xkeenSettingsFiles[kind]
	return ok
}
