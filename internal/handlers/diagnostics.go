package handlers

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
	"gopkg.in/yaml.v3"
)

const maxLogSize = 512 * 1024 // 512 KB

var sensitiveYAMLKeys = map[string]bool{
	"password":              true,
	"password_hash":         true,
	"password-hash":         true,
	"passwordhash":          true,
	"secret":                true,
	"mihomo_secret":         true,
	"mihomo-secret":         true,
	"mihomosecret":          true,
	"secret-key":            true,
	"secret_key":            true,
	"secretkey":             true,
	"obfs-password":         true,
	"obfs_password":         true,
	"obfspassword":          true,
	"auth-str":              true,
	"auth_str":              true,
	"authstr":               true,
	"auth":                  true,
	"shortid":               true,
	"short_id":              true,
	"short-id":              true,
	"shortids":              true,
	"short_ids":             true,
	"short-ids":             true,
	"url":                   true,
	"username":              true,
	"user":                  true,
	"uuid":                  true,
	"public-key":            true,
	"public_key":            true,
	"publickey":             true,
	"private-key":           true,
	"private_key":           true,
	"privatekey":            true,
	"client_priv_key":       true,
	"client-priv-key":       true,
	"clientprivkey":         true,
	"client_private_key":    true,
	"client-private-key":    true,
	"clientprivatekey":      true,
	"client_uuid":           true,
	"client-uuid":           true,
	"clientuuid":            true,
	"token":                 true,
	"access_token":          true,
	"access-token":          true,
	"accesstoken":           true,
	"api_key":               true,
	"api-key":               true,
	"apikey":                true,
	"auth_data":             true,
	"auth-data":             true,
	"authdata":              true,
	"vpn_key":               true,
	"vpn-key":               true,
	"vpnkey":                true,
	"ech-key":               true,
	"ech_key":               true,
	"echkey":                true,
	"echserverkeys":         true,
	"ech_server_keys":       true,
	"ech-server-keys":       true,
	"header-protection-key": true,
	"header_protection_key": true,
	"headerprotectionkey":   true,
	"pre-shared-key":        true,
	"pre_shared_key":        true,
	"presharedkey":          true,
	"preshared_key":         true,
	"preshared-key":         true,
	"psk_key":               true,
	"psk-key":               true,
	"pskkey":                true,
	"psk":                   true,
}

// sensitiveJSONKeys stores all keys in lower case; lookups lower-case the key
// first (see sanitizeJSONNode), so camelCase / PascalCase / kebab / snake forms
// are all covered by a single entry.
var sensitiveJSONKeys = map[string]bool{
	"id":                    true,
	"uuid":                  true,
	"secret":                true,
	"mihomo_secret":         true,
	"mihomo-secret":         true,
	"mihomosecret":          true,
	"secret-key":            true,
	"secret_key":            true,
	"secretkey":             true,
	"password":              true,
	"password_hash":         true,
	"password-hash":         true,
	"passwordhash":          true,
	"obfs-password":         true,
	"obfs_password":         true,
	"obfspassword":          true,
	"auth-str":              true,
	"auth_str":              true,
	"authstr":               true,
	"auth":                  true,
	"shortid":               true,
	"short_id":              true,
	"short-id":              true,
	"shortids":              true,
	"short_ids":             true,
	"short-ids":             true,
	"url":                   true,
	"username":              true,
	"user":                  true,
	"publickey":             true,
	"public_key":            true,
	"public-key":            true,
	"privatekey":            true,
	"private_key":           true,
	"private-key":           true,
	"client_priv_key":       true,
	"client-priv-key":       true,
	"clientprivkey":         true,
	"client_private_key":    true,
	"client-private-key":    true,
	"clientprivatekey":      true,
	"client_uuid":           true,
	"client-uuid":           true,
	"clientuuid":            true,
	"token":                 true,
	"access_token":          true,
	"access-token":          true,
	"accesstoken":           true,
	"api_key":               true,
	"api-key":               true,
	"apikey":                true,
	"auth_data":             true,
	"auth-data":             true,
	"authdata":              true,
	"vpn_key":               true,
	"vpn-key":               true,
	"vpnkey":                true,
	"ech-key":               true,
	"ech_key":               true,
	"echkey":                true,
	"echserverkeys":         true,
	"ech_server_keys":       true,
	"ech-server-keys":       true,
	"header-protection-key": true,
	"header_protection_key": true,
	"headerprotectionkey":   true,
	"pre-shared-key":        true,
	"pre_shared_key":        true,
	"presharedkey":          true,
	"preshared_key":         true,
	"preshared-key":         true,
	"psk_key":               true,
	"psk-key":               true,
	"pskkey":                true,
	"psk":                   true,
}

// sanitizeYAML parses YAML data, recursively replaces sensitive keys with
// *REDACTED* and redacts all string leaves via utils.RedactSensitiveText.
func sanitizeYAML(data []byte) ([]byte, error) {
	var root interface{}
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if root == nil {
		return []byte(utils.RedactSensitiveText(string(data))), nil
	}
	root = sanitizeYAMLNode(root)
	return yaml.Marshal(root)
}

func sanitizeYAMLNode(v interface{}) interface{} {
	switch node := v.(type) {
	case map[string]interface{}:
		for k, val := range node {
			if sensitiveYAMLKeys[strings.ToLower(k)] {
				node[k] = "*REDACTED*"
			} else {
				node[k] = sanitizeYAMLNode(val)
			}
		}
		return node
	case map[interface{}]interface{}:
		for k, val := range node {
			if strK, ok := k.(string); ok && sensitiveYAMLKeys[strings.ToLower(strK)] {
				node[k] = "*REDACTED*"
			} else {
				node[k] = sanitizeYAMLNode(val)
			}
		}
		return node
	case []interface{}:
		for i, item := range node {
			node[i] = sanitizeYAMLNode(item)
		}
		return node
	case string:
		return utils.RedactSensitiveText(node)
	default:
		return v
	}
}

// stripJSONTrailingCommas removes trailing commas before '}' or ']' outside
// JSON string literals so JSONC/relaxed JSON configs parse cleanly.
func stripJSONTrailingCommas(s string) string {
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
		if c == ',' {
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\n' || s[j] == '\r') {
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

// sanitizeJSON strips JSONC comments and trailing commas, parses JSON data,
// recursively replaces sensitive keys with *REDACTED* and redacts all string leaves.
func sanitizeJSON(data []byte) ([]byte, error) {
	stripped := stripJSONTrailingCommas(services.StripJSONComments(string(data)))
	var root interface{}
	if err := json.Unmarshal([]byte(stripped), &root); err != nil {
		return nil, err
	}
	root = sanitizeJSONNode(root)
	return json.MarshalIndent(root, "", "  ")
}

func sanitizeJSONNode(v interface{}) interface{} {
	switch node := v.(type) {
	case map[string]interface{}:
		for k, val := range node {
			if sensitiveJSONKeys[strings.ToLower(k)] {
				node[k] = "*REDACTED*"
			} else {
				node[k] = sanitizeJSONNode(val)
			}
		}
		return node
	case []interface{}:
		for i, item := range node {
			node[i] = sanitizeJSONNode(item)
		}
		return node
	case string:
		return utils.RedactSensitiveText(node)
	default:
		return v
	}
}

// sanitizeDiagnosticFile sanitizes a diagnostic file according to its extension,
// always falling back to utils.RedactSensitiveText on any JSON/YAML parse error
// and for all plain-text artifacts so unredacted secrets can never leak.
func sanitizeDiagnosticFile(name string, data []byte) []byte {
	lower := strings.ToLower(filepath.Base(name))
	switch {
	case strings.Contains(lower, ".json"):
		if sanitized, err := sanitizeJSON(data); err == nil {
			return sanitized
		}
	case strings.Contains(lower, ".yaml") || strings.Contains(lower, ".yml"):
		if sanitized, err := sanitizeYAML(data); err == nil {
			return sanitized
		}
	}
	return []byte(utils.RedactSensitiveText(string(data)))
}

// shouldExcludeFromDiagnostics returns true if the path contains a "subscriptions" segment
// or ends with a case-insensitive ".txt" suffix.
func shouldExcludeFromDiagnostics(path string) bool {
	if strings.HasSuffix(strings.ToLower(path), ".txt") {
		return true
	}
	clean := filepath.Clean(path)
	clean = strings.ReplaceAll(clean, "\\", "/")
	parts := strings.Split(clean, "/")
	for _, part := range parts {
		if part == "subscriptions" {
			return true
		}
	}
	return false
}

// isPrivatePanelEntry matches private panel files and directories inside DataDir
// when a config directory is configured to coincide with DataDir.
func isPrivatePanelEntry(name string) bool {
	lower := strings.ToLower(name)
	switch lower {
	case "config.json", "sessions.json", "ratelimit.json", "setup_code", "xcp.env",
		"dns_takeover.json", "config_layer_state.json", "geodata_state.json",
		"update-auto.json", "restart_log.json", "channels.json", "channel",
		"xcp_hwid.txt", "templates.json", "assets-definition.json",
		"cert.pem", "key.pem",
		"config_layer", "configlayer", "sources", "geodata", "kernels", "diag",
		"mihomo-profiles", "tmp", "cache",
		"ssl", "subscriptions", "snapshots", "backups", "backup", "legacy":
		return true
	}
	return strings.HasPrefix(lower, "traffic") ||
		strings.HasPrefix(lower, "speed-") ||
		strings.HasPrefix(lower, "speedtest-") ||
		strings.HasPrefix(lower, "atomic-") ||
		strings.HasPrefix(lower, "restore-") ||
		strings.HasSuffix(lower, ".pem") ||
		strings.HasSuffix(lower, ".key")
}

// isPrivatePanelPathInDataDir checks both the basename and the top-level
// relative path segment under DataDir (raw and symlink-resolved), preventing
// symlinks inside DataDir from leaking nested private panel artifacts.
func isPrivatePanelPathInDataDir(cleanData, resolvedData, candidate string) bool {
	if candidate == "" {
		return false
	}
	cleanCand := filepath.Clean(candidate)
	if isPrivatePanelEntry(filepath.Base(cleanCand)) {
		return true
	}
	for _, root := range []string{cleanData, resolvedData} {
		if root == "" {
			continue
		}
		rel, err := filepath.Rel(root, cleanCand)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		firstSeg, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		if isPrivatePanelEntry(firstSeg) {
			return true
		}
	}
	return false
}

// addFileToTar builds a tar header and writes the file content into the tar writer.
func addFileToTar(tw *tar.Writer, name string, content []byte) error {
	hdr := &tar.Header{
		Name:    name,
		Mode:    0644,
		Size:    int64(len(content)),
		ModTime: time.Now(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := tw.Write(content)
	return err
}

func (a *API) collectDiagnosticLogs(tw *tar.Writer) {
	var logPaths []string
	seenLogs := make(map[string]bool)
	addLog := func(p string) {
		if p == "" || utils.IsLegacyArchivePath(a.cfg.DataDir, p) {
			return
		}
		clean, err := a.pathVal.Validate(p)
		if err != nil || utils.IsLegacyArchivePath(a.cfg.DataDir, clean) {
			return
		}
		if !seenLogs[clean] {
			seenLogs[clean] = true
			logPaths = append(logPaths, clean)
		}
	}

	for _, src := range a.cfg.LogSources {
		addLog(src)
	}
	addLog(a.cfg.LogPath)
	for _, p := range []string{
		"/opt/var/log/xray/access.log",
		"/opt/var/log/xray/error.log",
		"/opt/var/log/xkeen-detached.log",
		"/opt/var/log/mihomo.log",
	} {
		addLog(p)
	}

	for _, path := range logPaths {
		if _, err := os.Stat(path); err != nil {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		redactedReader := services.NewRedactionReader(io.LimitReader(f, maxLogSize))
		content, readErr := io.ReadAll(redactedReader)
		f.Close()
		if readErr == nil {
			_ = addFileToTar(tw, "logs/"+filepath.Base(path), content)
		}
	}
}

func (a *API) diagnosticPathProtector(cleanDir string) func(string) bool {
	// Если каталог конфигов ядра совпадает с DataDir (нестандартная/тестовая
	// конфигурация), защищаем известные приватные файлы/подкаталоги панели; во
	// всех остальных случаях действует строгий default-deny IsProtectedPanelDataPath.
	dirIsDataDir := false
	var cleanData, resolvedData string
	if a.cfg.DataDir != "" {
		cleanData = filepath.Clean(a.cfg.DataDir)
		resolvedData = cleanData
		if rd, rerr := filepath.EvalSymlinks(cleanData); rerr == nil {
			resolvedData = rd
		}
		dirIsDataDir = cleanDir == cleanData || cleanDir == resolvedData
	}

	return func(p string) bool {
		if utils.IsLegacyArchivePath(a.cfg.DataDir, p) {
			return true
		}
		if dirIsDataDir {
			return isPrivatePanelPathInDataDir(cleanData, resolvedData, p)
		}
		return utils.IsProtectedPanelDataPath(a.cfg.DataDir, p, a.cfg.XRayConfigDir, a.cfg.MihomoConfigDir)
	}
}

func (a *API) addDiagnosticConfigFile(tw *tar.Writer, cleanDir, cleanSubDir, prefix, path string, isProtected func(string) bool) {
	cleanPath, valErr := a.pathVal.Validate(path)
	if valErr != nil || isProtected(cleanPath) {
		return
	}
	if cleanSubDir != "" && (cleanPath == cleanSubDir || strings.HasPrefix(cleanPath, cleanSubDir+string(filepath.Separator))) {
		return
	}
	if shouldExcludeFromDiagnostics(cleanPath) {
		return
	}

	data, readErr := os.ReadFile(cleanPath)
	if readErr != nil {
		return
	}

	sanitized := sanitizeDiagnosticFile(cleanPath, data)
	rel, relErr := filepath.Rel(cleanDir, cleanPath)
	if relErr != nil {
		rel = filepath.Base(cleanPath)
	}
	_ = addFileToTar(tw, "configs/"+prefix+"/"+rel, sanitized)
}

func (a *API) walkDiagnosticConfigDir(tw *tar.Writer, dir, prefix string) {
	if dir == "" || utils.IsLegacyArchivePath(a.cfg.DataDir, dir) {
		return
	}
	cleanDir, err := a.pathVal.Validate(dir)
	if err != nil || utils.IsLegacyArchivePath(a.cfg.DataDir, cleanDir) {
		return
	}

	subDir := filepath.Join(a.cfg.DataDir, "subscriptions")
	cleanSubDir, _ := a.pathVal.Validate(subDir)
	isProtected := a.diagnosticPathProtector(cleanDir)

	_ = filepath.WalkDir(cleanDir, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if path != cleanDir && isProtected(path) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		a.addDiagnosticConfigFile(tw, cleanDir, cleanSubDir, prefix, path, isProtected)
		return nil
	})
}

func (a *API) addDiagnosticXCPConfig(tw *tar.Writer) {
	if a.cfg.ConfigPath == "" || utils.IsLegacyArchivePath(a.cfg.DataDir, a.cfg.ConfigPath) {
		return
	}
	cleanXcpPath, err := a.pathVal.Validate(a.cfg.ConfigPath)
	if err != nil || utils.IsLegacyArchivePath(a.cfg.DataDir, cleanXcpPath) {
		return
	}
	if _, statErr := os.Stat(cleanXcpPath); statErr != nil {
		return
	}
	xcpData, readErr := os.ReadFile(cleanXcpPath)
	if readErr != nil {
		return
	}
	_ = addFileToTar(tw, "configs/xcp-config.json", sanitizeDiagnosticFile("xcp-config.json", xcpData))
}

// DiagnosticsDownload streams a .tar.gz archive containing sanitized configurations, logs, and iptables rules.
func (a *API) DiagnosticsDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	timestamp := time.Now().Format("20060102-150405")
	filename := "xcp-diagnostics-" + timestamp + ".tar.gz"
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", "attachment; filename="+filename)

	gw := gzip.NewWriter(w)
	defer gw.Close()
	tw := tar.NewWriter(gw)
	defer tw.Close()

	// 1. Collect Logs
	a.collectDiagnosticLogs(tw)

	// 2. iptables-save (redacted via sanitizeDiagnosticFile)
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	iptCmd := exec.CommandContext(ctx, "iptables-save")
	iptCmd.WaitDelay = 2 * time.Second
	out, err := iptCmd.Output()
	if err != nil {
		out = []byte("iptables-save unavailable: " + err.Error())
	}
	_ = addFileToTar(tw, "iptables-rules.txt", sanitizeDiagnosticFile("iptables-rules.txt", out))

	// 3. Config Files
	a.walkDiagnosticConfigDir(tw, a.cfg.MihomoConfigDir, "mihomo")
	a.walkDiagnosticConfigDir(tw, a.cfg.XRayConfigDir, "xray")

	// 4. XCP Config
	a.addDiagnosticXCPConfig(tw)
}
