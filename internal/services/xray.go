package services

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// TLSPingResult holds the outcome and cryptographic diagnostics of a TLS handshake ping.
type TLSPingResult struct {
	OK              bool     `json:"ok"`
	TLSVersion      string   `json:"tls_version,omitempty"`
	CipherSuite     string   `json:"cipher_suite,omitempty"`
	ALPN            string   `json:"alpn,omitempty"`
	PeerCN          string   `json:"peer_cn,omitempty"`
	DNSNames        []string `json:"dns_names,omitempty"`
	NotBefore       string   `json:"not_before,omitempty"`
	NotAfter        string   `json:"not_after,omitempty"`
	DaysUntilExpiry int      `json:"days_until_expiry,omitempty"`
	ChainLength     int      `json:"chain_length,omitempty"`
	HandshakeMs     int64    `json:"handshake_ms"`
	Error           string   `json:"error,omitempty"`
}

// ValidateTLSTarget checks if the target destination is safe to connect to,
// preventing SSRF, port scanning against the panel, and loopback/private IP connections.
// It resolves domain names once, validates all returned IPs, and returns the concrete
// vetted dial address (ip:port) and the server name (SNI), mitigating DNS-rebinding TOCTOU attacks.
func ValidateTLSTarget(dest string, panelPort int) (string, string, error) {
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return "", "", errors.New("destination cannot be empty")
	}

	for _, r := range dest {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", "", errors.New("destination contains invalid or control characters")
		}
	}

	host := dest
	port := 443

	if strings.Contains(dest, ":") {
		if h, p, err := net.SplitHostPort(dest); err == nil {
			host = h
			parsedPort, err := strconv.Atoi(p)
			if err != nil || parsedPort < 1 || parsedPort > 65535 {
				return "", "", errors.New("port must be between 1 and 65535")
			}
			port = parsedPort
		} else if ip := net.ParseIP(dest); ip != nil {
			// Bare IPv6 literal (e.g. "::1" or "2001:db8::1")
			host = dest
			port = 443
		} else {
			return "", "", fmt.Errorf("invalid host:port format: %w", err)
		}
	}

	if host == "" {
		return "", "", errors.New("host cannot be empty")
	}
	if len(host) > 253 {
		return "", "", errors.New("host exceeds maximum length of 253 characters")
	}

	if panelPort > 0 && port == panelPort {
		return "", "", errors.New("destination port matches control panel port")
	}

	lowerHost := strings.ToLower(host)
	if lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal") || strings.HasSuffix(lowerHost, ".lan") {
		return "", "", errors.New("loopback or local domain destination is prohibited")
	}

	if ip := net.ParseIP(host); ip != nil {
		if err := isProhibitedIP(ip); err != nil {
			return "", "", err
		}
		return net.JoinHostPort(ip.String(), strconv.Itoa(port)), host, nil
	}

	ips, err := net.LookupIP(host)
	if err != nil {
		return "", "", fmt.Errorf("failed to resolve host: %w", err)
	}
	if len(ips) == 0 {
		return "", "", errors.New("no IP addresses resolved for host")
	}

	var chosen net.IP
	for _, resolvedIP := range ips {
		if err := isProhibitedIP(resolvedIP); err != nil {
			return "", "", fmt.Errorf("domain resolves to a prohibited IP: %w", err)
		}
		if chosen == nil {
			chosen = resolvedIP
		}
	}

	return net.JoinHostPort(chosen.String(), strconv.Itoa(port)), host, nil
}

func isProhibitedIP(ip net.IP) error {
	if ip.IsUnspecified() {
		return errors.New("unspecified destination IP is prohibited")
	}
	if ip.IsLoopback() {
		return errors.New("loopback destination IP is prohibited")
	}
	if ip.IsPrivate() {
		return errors.New("private network destination IP is prohibited")
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return errors.New("link-local destination IP is prohibited")
	}
	if ip.IsMulticast() {
		return errors.New("multicast destination IP is prohibited")
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 0 {
			return errors.New("unspecified destination IP is prohibited")
		}
		// CGNAT 100.64.0.0/10
		if v4[0] == 100 && (v4[1]&0xc0) == 64 {
			return errors.New("carrier-grade NAT destination IP is prohibited")
		}
		// Benchmarking 198.18.0.0/15
		if v4[0] == 198 && (v4[1]&0xfe) == 18 {
			return errors.New("benchmarking network destination IP is prohibited")
		}
		// Reserved 240.0.0.0/4 (240..255)
		if v4[0] >= 240 {
			return errors.New("reserved network destination IP is prohibited")
		}
	}
	return nil
}

// TLSPing performs a native TLS handshake against the target destination.
// Certificate trust chain verification is performed by default unless insecure is explicitly true.
func TLSPing(dest string, serverName string, alpn []string, insecure bool) (*TLSPingResult, error) {
	dest = strings.TrimSpace(dest)
	targetAddr := dest
	if !strings.Contains(targetAddr, ":") {
		targetAddr = net.JoinHostPort(targetAddr, "443")
	}

	host, _, err := net.SplitHostPort(targetAddr)
	if err != nil {
		host = targetAddr
	}

	if serverName == "" {
		serverName = host
	}

	d := &net.Dialer{Timeout: 5 * time.Second}
	start := time.Now()

	tlsConfig := &tls.Config{
		ServerName:         serverName,
		NextProtos:         alpn,
		InsecureSkipVerify: insecure,
		MinVersion:         tls.VersionTLS12,
	}

	conn, err := tls.DialWithDialer(d, "tcp", targetAddr, tlsConfig)
	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		return &TLSPingResult{
			OK:          false,
			HandshakeMs: elapsed,
			Error:       err.Error(),
		}, nil
	}
	defer conn.Close()

	state := conn.ConnectionState()
	res := &TLSPingResult{
		OK:          true,
		TLSVersion:  tls.VersionName(state.Version),
		CipherSuite: tls.CipherSuiteName(state.CipherSuite),
		ALPN:        state.NegotiatedProtocol,
		HandshakeMs: elapsed,
	}

	if len(state.PeerCertificates) > 0 {
		cert := state.PeerCertificates[0]
		res.PeerCN = cert.Subject.CommonName
		res.DNSNames = cert.DNSNames
		res.NotBefore = cert.NotBefore.Format(time.RFC3339)
		res.NotAfter = cert.NotAfter.Format(time.RFC3339)
		res.DaysUntilExpiry = int(time.Until(cert.NotAfter).Hours() / 24)
		res.ChainLength = len(state.PeerCertificates)
	}

	return res, nil
}

// XrayAPIFragmentInfo describes where the Xray API inbound is located in a config directory.
type XrayAPIFragmentInfo struct {
	// Path is the full path to the file containing the API inbound, or the recommended path if none exists.
	Path string
	// APIPresent indicates whether a top-level "api" object was found.
	APIPresent bool
	// FileExists indicates whether the file at Path exists on disk.
	FileExists bool
	// IsModular indicates whether the directory uses a modular multi-file layout.
	IsModular bool
	// HasAnyJSON indicates whether any JSON files exist in the configuration directory.
	HasAnyJSON bool
	// Addr is the address the Xray gRPC API actually listens on: api.listen of the
	// file with the api object, or the listen address and port of an inbound tagged
	// "api" in any file. Empty when the api object exists but nothing listens.
	Addr string
}

// FindXrayAPIFragment scans the given Xray config directory to find which JSON fragment
// holds the top-level "api" object. Xray merges fragments in name order and the later
// file wins as a whole, so among several files with "api" the last one by name is
// returned. Comments (JSONC) are stripped before parsing. If no file has the key, it
// returns 00_api.json for modular deployments or config.json for monolithic ones.
func FindXrayAPIFragment(configDir string) XrayAPIFragmentInfo {
	return findXrayAPIFragment(configDir, true)
}

// FindXrayAPIFragmentLegacy is FindXrayAPIFragment for the legacy gRPC monitoring
// toggle. JSONC comments are stripped so an existing commented api block is not
// missed and duplicated in a separate 00_api.json fragment.
func FindXrayAPIFragmentLegacy(configDir string) XrayAPIFragmentInfo {
	return findXrayAPIFragment(configDir, true)
}

// xrayAPIInboundAddr returns the listen address and port of the inbound tagged
// "api" in the parsed fragment; empty when there is none.
func xrayAPIInboundAddr(root map[string]interface{}) string {
	inbs, _ := root["inbounds"].([]interface{})
	for _, inb := range inbs {
		m, ok := inb.(map[string]interface{})
		if !ok {
			continue
		}
		if tag, _ := m["tag"].(string); tag != "api" {
			continue
		}
		var port int
		switch p := m["port"].(type) {
		case float64:
			port = int(p)
		case string:
			port, _ = strconv.Atoi(strings.TrimSpace(p))
		}
		if port <= 0 || port > 65535 {
			continue
		}
		host, _ := m["listen"].(string)
		if host == "" {
			host = "127.0.0.1"
		}
		return net.JoinHostPort(host, strconv.Itoa(port))
	}
	return ""
}

type xrayFileStatSig struct {
	name    string
	size    int64
	modNano int64
}

type xrayAPIFragmentCacheEntry struct {
	files []xrayFileStatSig
	info  XrayAPIFragmentInfo
}

var (
	xrayAPIFragmentCacheMu sync.Mutex
	xrayAPIFragmentCache   = make(map[string]xrayAPIFragmentCacheEntry)
)

func xrayFileSigsEqual(a, b []xrayFileStatSig) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func findXrayAPIFragment(configDir string, allowComments bool) XrayAPIFragmentInfo {
	if configDir == "" {
		return XrayAPIFragmentInfo{Path: "config.json"}
	}

	entries, err := os.ReadDir(configDir)
	if err != nil {
		p := filepath.Join(configDir, "config.json")
		_, statErr := os.Stat(p)
		return XrayAPIFragmentInfo{
			Path:       p,
			FileExists: statErr == nil,
			HasAnyJSON: statErr == nil,
		}
	}

	var jsonFiles []string
	var sigs []xrayFileStatSig
	hasConfigJSON := false
	hasModularAPI := false

	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") {
			name := entry.Name()
			jsonFiles = append(jsonFiles, name)
			if name == "config.json" {
				hasConfigJSON = true
			}
			if name == "00_api.json" {
				hasModularAPI = true
			}
			if fi, statErr := os.Stat(filepath.Join(configDir, name)); statErr == nil {
				sigs = append(sigs, xrayFileStatSig{
					name:    name,
					size:    fi.Size(),
					modNano: fi.ModTime().UnixNano(),
				})
			} else {
				sigs = append(sigs, xrayFileStatSig{name: name, size: -1})
			}
		}
	}

	if len(jsonFiles) == 0 {
		return XrayAPIFragmentInfo{
			Path:       filepath.Join(configDir, "config.json"),
			APIPresent: false,
			FileExists: false,
			IsModular:  false,
			HasAnyJSON: false,
		}
	}

	cacheKey := configDir
	if allowComments {
		cacheKey += "#jsonc"
	}
	xrayAPIFragmentCacheMu.Lock()
	if cached, ok := xrayAPIFragmentCache[cacheKey]; ok && xrayFileSigsEqual(cached.files, sigs) {
		xrayAPIFragmentCacheMu.Unlock()
		return cached.info
	}
	xrayAPIFragmentCacheMu.Unlock()

	storeCache := func(res XrayAPIFragmentInfo) XrayAPIFragmentInfo {
		xrayAPIFragmentCacheMu.Lock()
		if len(xrayAPIFragmentCache) >= 16 {
			clear(xrayAPIFragmentCache)
		}
		xrayAPIFragmentCache[cacheKey] = xrayAPIFragmentCacheEntry{
			files: sigs,
			info:  res,
		}
		xrayAPIFragmentCacheMu.Unlock()
		return res
	}

	isModular := len(jsonFiles) > 1 || (len(jsonFiles) == 1 && !hasConfigJSON)

	// Scan all JSON files for the top-level "api" object; the last one by name wins.
	apiPath := ""
	apiListen := ""
	inboundAddr := ""
	for _, name := range jsonFiles {
		filePath := filepath.Join(configDir, name)
		data, readErr := os.ReadFile(filePath)
		if readErr != nil {
			continue
		}
		text := string(data)
		if allowComments {
			text = StripXrayJSONComments(text)
		}
		var root map[string]interface{}
		if json.Unmarshal([]byte(text), &root) != nil || root == nil {
			continue
		}
		if api, ok := root["api"].(map[string]interface{}); ok {
			apiPath = filePath
			apiListen, _ = api["listen"].(string)
			apiListen = strings.TrimSpace(apiListen)
		}
		if addr := xrayAPIInboundAddr(root); addr != "" {
			inboundAddr = addr
		}
	}
	if apiPath != "" {
		addr := apiListen
		if addr == "" {
			addr = inboundAddr
		}
		return storeCache(XrayAPIFragmentInfo{
			Path:       apiPath,
			APIPresent: true,
			FileExists: true,
			IsModular:  isModular,
			HasAnyJSON: true,
			Addr:       addr,
		})
	}

	// Not found in any file: determine target path
	if isModular {
		targetPath := filepath.Join(configDir, "00_api.json")
		return storeCache(XrayAPIFragmentInfo{
			Path:       targetPath,
			APIPresent: false,
			FileExists: hasModularAPI,
			IsModular:  true,
			HasAnyJSON: true,
		})
	}

	targetPath := filepath.Join(configDir, "config.json")
	return storeCache(XrayAPIFragmentInfo{
		Path:       targetPath,
		APIPresent: false,
		FileExists: hasConfigJSON,
		IsModular:  false,
		HasAnyJSON: true,
	})
}

// xrayValidateTimeout — жёсткий предел времени на один запуск `xray -test`
// в ValidateXrayConfigDir.
const xrayValidateTimeout = 30 * time.Second

// SanitizeXrayMirrorLogs обходит все *.json верхнего уровня во временном
// зеркале dir и нейтрализует пути log.access и log.error на "none" (с учётом
// регистронезависимого сопоставления JSON-ключей в encoding/json самого Xray),
// чтобы запуск `xray run -test` (начиная с Xray 26.11.9) не открывал и не создавал
// файлы логов на реальной ФС. Синтаксически битые файлы и нестроковые значения
// log / log.access / log.error не затираются — их проверку оставляет сам `xray -test`.
func SanitizeXrayMirrorLogs(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		if err := sanitizeXrayMirrorFile(filepath.Join(dir, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

func sanitizeXrayMirrorFile(p string) error {
	data, readErr := os.ReadFile(p)
	if readErr != nil {
		if errors.Is(readErr, os.ErrNotExist) {
			return nil
		}
		return readErr
	}
	cleaned := StripXrayJSONComments(string(data))
	var root map[string]json.RawMessage
	dec := json.NewDecoder(strings.NewReader(cleaned))
	if dec.Decode(&root) != nil || root == nil {
		return nil
	}
	fileChanged, err := sanitizeXrayRootLogs(root)
	if err != nil || !fileChanged {
		return err
	}
	out, marshalErr := json.MarshalIndent(root, "", "  ")
	if marshalErr != nil {
		return marshalErr
	}
	return writeMirrorFileReplacingSymlink(p, out)
}

func sanitizeXrayRootLogs(root map[string]json.RawMessage) (bool, error) {
	fileChanged := false
	for k, logRaw := range root {
		if !strings.EqualFold(k, "log") {
			continue
		}
		var logObj map[string]json.RawMessage
		if json.Unmarshal(logRaw, &logObj) != nil || logObj == nil {
			continue
		}
		changedObj, ok := sanitizeSingleXrayLogObject(logObj)
		if !ok {
			continue
		}
		safeLog, marshalErr := json.Marshal(changedObj)
		if marshalErr != nil {
			return false, marshalErr
		}
		root[k] = safeLog
		fileChanged = true
	}
	return fileChanged, nil
}

// writeMirrorFileReplacingSymlink удаляет симлинк до записи, чтобы никогда
// не перезаписать исходный конфиг.
func writeMirrorFileReplacingSymlink(p string, out []byte) error {
	if fi, lerr := os.Lstat(p); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
		if rmErr := os.Remove(p); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			return rmErr
		}
	}
	return os.WriteFile(p, out, 0o600)
}

func advanceJSONStringState(c byte, escaped bool) (inString bool, nextEscaped bool) {
	if escaped {
		return true, false
	}
	if c == '\\' {
		return true, true
	}
	return c != '"', false
}

func skipJSONLineComment(s string, i int, b *strings.Builder) int {
	for i < len(s) && s[i] != '\n' {
		i++
	}
	if i < len(s) {
		b.WriteByte('\n')
	}
	return i
}

func skipJSONBlockComment(s string, i int, b *strings.Builder) int {
	i += 2
	for i < len(s) && !(s[i] == '*' && i+1 < len(s) && s[i+1] == '/') {
		if s[i] == '\n' {
			b.WriteByte('\n')
		}
		i++
	}
	return i + 1
}

// StripXrayJSONComments очищает расширения JSON-ридера Xray-core (infra/conf/json):
// ведущий UTF-8 BOM, комментарии //, /* */ и # вне строковых литералов, а также
// висячие запятые перед '}' и ']'.
func StripXrayJSONComments(s string) string {
	s = strings.TrimPrefix(s, "\xef\xbb\xbf")
	var b strings.Builder
	b.Grow(len(s))
	inString, escaped := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			b.WriteByte(c)
			inString, escaped = advanceJSONStringState(c, escaped)
			continue
		}
		if c == '"' {
			inString = true
			b.WriteByte(c)
			continue
		}
		if c == '#' {
			i = skipJSONLineComment(s, i, &b)
			continue
		}
		if next, skipped := trySkipSlashComment(s, i, &b); skipped {
			i = next
			continue
		}
		b.WriteByte(c)
	}
	return stripJSONTrailingCommas(b.String())
}

func trySkipSlashComment(s string, i int, b *strings.Builder) (int, bool) {
	if s[i] != '/' || i+1 >= len(s) {
		return i, false
	}
	switch s[i+1] {
	case '/':
		return skipJSONLineComment(s, i, b), true
	case '*':
		return skipJSONBlockComment(s, i, b), true
	default:
		return i, false
	}
}

func stripJSONTrailingCommas(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inString, escaped := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			b.WriteByte(c)
			inString, escaped = advanceJSONStringState(c, escaped)
			continue
		}
		if c == '"' {
			inString = true
			b.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

type xrayLogFieldScan struct {
	keys         []string
	hasNonString bool
	canonNone    bool
}

func (f *xrayLogFieldScan) record(lk string, raw json.RawMessage, canon string) {
	trimmed := bytes.TrimSpace(raw)
	isNull := bytes.Equal(trimmed, []byte("null"))
	var s string
	if !isNull && json.Unmarshal(trimmed, &s) != nil {
		f.hasNonString = true
		return
	}
	f.keys = append(f.keys, lk)
	if lk == canon && !isNull && s == "none" {
		f.canonNone = true
	}
}

func (f *xrayLogFieldScan) needsRewrite() bool {
	return !f.hasNonString && (!f.canonNone || len(f.keys) != 1)
}

func (f *xrayLogFieldScan) apply(logObj map[string]json.RawMessage, canon string) {
	for _, lk := range f.keys {
		delete(logObj, lk)
	}
	logObj[canon] = json.RawMessage(`"none"`)
}

// sanitizeSingleXrayLogObject приводит строковые/null ключи access и error (в
// любом регистре) к каноническим `"access": "none"` и `"error": "none"`, не
// затирая нестроковые типы (чтобы xray -test не пропускал ошибки схемы).
func sanitizeSingleXrayLogObject(logObj map[string]json.RawMessage) (map[string]json.RawMessage, bool) {
	var accessScan, errorScan xrayLogFieldScan
	hasLevel := false

	for lk, raw := range logObj {
		switch {
		case strings.EqualFold(lk, "access"):
			accessScan.record(lk, raw, "access")
		case strings.EqualFold(lk, "error"):
			errorScan.record(lk, raw, "error")
		case strings.EqualFold(lk, "loglevel"):
			hasLevel = true
		}
	}

	needAccess := accessScan.needsRewrite()
	needError := errorScan.needsRewrite()
	if !needAccess && !needError {
		return nil, false
	}

	if needAccess {
		accessScan.apply(logObj, "access")
	}
	if needError {
		errorScan.apply(logObj, "error")
	}
	if !hasLevel {
		logObj["loglevel"] = json.RawMessage(`"warning"`)
	}
	return logObj, true
}

func findXrayBinary() string {
	candidates := []string{"xray", "/opt/sbin/xray", "/opt/bin/xray", "/usr/bin/xray", "/usr/local/bin/xray"}
	for _, c := range candidates {
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}

func copyXrayDirToMirror(configPath, tmpDir string) string {
	entries, readErr := os.ReadDir(configPath)
	if readErr != nil {
		return fmt.Sprintf("failed to read Xray config dir: %v", readErr)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, fileErr := os.ReadFile(filepath.Join(configPath, entry.Name()))
		if fileErr != nil {
			if errors.Is(fileErr, os.ErrNotExist) {
				continue
			}
			return fmt.Sprintf("failed to copy Xray config %s: %v", entry.Name(), fileErr)
		}
		if writeErr := os.WriteFile(filepath.Join(tmpDir, entry.Name()), data, 0o600); writeErr != nil {
			return fmt.Sprintf("failed to write temp Xray config %s: %v", entry.Name(), writeErr)
		}
	}
	if sanErr := SanitizeXrayMirrorLogs(tmpDir); sanErr != nil {
		return fmt.Sprintf("failed to sanitize Xray mirror logs: %v", sanErr)
	}
	return ""
}

func prepareXrayValidationMirror(configPath, tmpDir string, isDir bool) ([]string, string) {
	if isDir {
		if errMsg := copyXrayDirToMirror(configPath, tmpDir); errMsg != "" {
			return nil, errMsg
		}
		return []string{"run", "-test", "-confdir", tmpDir}, ""
	}
	data, fileErr := os.ReadFile(configPath)
	if fileErr != nil {
		return nil, fmt.Sprintf("failed to read Xray config file: %v", fileErr)
	}
	baseName := filepath.Base(configPath)
	if !strings.HasSuffix(baseName, ".json") {
		baseName += ".json"
	}
	dstFile := filepath.Join(tmpDir, baseName)
	if writeErr := os.WriteFile(dstFile, data, 0o600); writeErr != nil {
		return nil, fmt.Sprintf("failed to write temp Xray config: %v", writeErr)
	}
	if sanErr := SanitizeXrayMirrorLogs(tmpDir); sanErr != nil {
		return nil, fmt.Sprintf("failed to sanitize Xray mirror logs: %v", sanErr)
	}
	return []string{"run", "-test", "-config", dstFile}, ""
}

func buildXrayValidationEnv(configPath string, isDir bool) []string {
	env := os.Environ()
	for _, e := range env {
		if strings.HasPrefix(e, "XRAY_LOCATION_ASSET=") {
			return env
		}
	}
	assetCandidates := []string{"/opt/etc/xray/dat", "/opt/share/xray", "/opt/etc/xray", filepath.Dir(configPath)}
	if isDir {
		assetCandidates = append(assetCandidates, configPath)
	}
	for _, dir := range assetCandidates {
		if dSt, dErr := os.Stat(dir); dErr == nil && dSt.IsDir() {
			return append(env, "XRAY_LOCATION_ASSET="+dir)
		}
	}
	return env
}

// ValidateXrayConfigDir validates an Xray configuration directory or file using `xray -test`
// inside an isolated temporary mirror with sanitized log paths (access/error = "none") and a
// hard timeout. If xray binary is not found on the system, it returns (true, "") to allow
// environments without Entware (such as CI or local dev) to pass. If validation fails, it
// returns (false, combinedOutput).
func ValidateXrayConfigDir(configPath string) (bool, string) {
	if configPath == "" {
		return true, ""
	}
	xrayBin := findXrayBinary()
	if xrayBin == "" {
		return true, ""
	}
	st, err := os.Stat(configPath)
	if err != nil {
		return false, fmt.Sprintf("failed to stat Xray config path: %v", err)
	}
	tmpDir, err := os.MkdirTemp("", "xcp-xray-val-*")
	if err != nil {
		return false, fmt.Sprintf("failed to create temp validation dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	args, errMsg := prepareXrayValidationMirror(configPath, tmpDir, st.IsDir())
	if errMsg != "" {
		return false, errMsg
	}

	// Проверка не идёт во время операции XKeen над ядром (kernel_exec_gate.go);
	// ожидание замка не съедает таймаут самой проверки.
	release := AcquireKernelHelper(context.Background())
	defer release()

	ctx, cancel := context.WithTimeout(context.Background(), xrayValidateTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, xrayBin, args...)
	cmd.Env = buildXrayValidationEnv(configPath, st.IsDir())
	cmd.WaitDelay = 2 * time.Second
	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return false, fmt.Sprintf("Xray config validation timed out after %ds", int(xrayValidateTimeout.Seconds()))
		}
		return false, strings.ReplaceAll(string(out), tmpDir, configPath)
	}
	return true, ""
}
