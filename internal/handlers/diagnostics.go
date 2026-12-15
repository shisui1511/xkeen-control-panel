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
	"secret":                true,
	"mihomo_secret":         true,
	"mihomo-secret":         true,
	"mihomosecret":          true,
	"uuid":                  true,
	"url":                   true,
	"shortid":               true,
	"short_id":              true,
	"short-id":              true,
	"shortids":              true,
	"short_ids":             true,
	"short-ids":             true,
	"obfs-password":         true,
	"obfs_password":         true,
	"obfspassword":          true,
	"auth-str":              true,
	"auth_str":              true,
	"authstr":               true,
	"auth":                  true,
	"secret-key":            true,
	"secret_key":            true,
	"secretkey":             true,
	"username":              true,
	"user":                  true,
	"public-key":            true,
	"publickey":             true,
	"private-key":           true,
	"private_key":           true,
	"privatekey":            true,
	"token":                 true,
	"header-protection-key": true,
	"header_protection_key": true,
	"headerprotectionkey":   true,
	"pre-shared-key":        true,
	"pre_shared_key":        true,
	"presharedkey":          true,
	"psk":                   true,
}

// sensitiveJSONKeys stores all keys in lower case; lookups lower-case the key
// first (see sanitizeJSONNode), so camelCase / PascalCase / kebab / snake forms
// are all covered by a single entry.
var sensitiveJSONKeys = map[string]bool{
	"id":                    true,
	"secret":                true,
	"mihomo_secret":         true,
	"mihomo-secret":         true,
	"mihomosecret":          true,
	"password":              true,
	"url":                   true,
	"shortid":               true,
	"short_id":              true,
	"short-id":              true,
	"shortids":              true,
	"short_ids":             true,
	"short-ids":             true,
	"obfs-password":         true,
	"obfs_password":         true,
	"obfspassword":          true,
	"auth-str":              true,
	"auth_str":              true,
	"authstr":               true,
	"auth":                  true,
	"secret-key":            true,
	"secret_key":            true,
	"secretkey":             true,
	"username":              true,
	"user":                  true,
	"publickey":             true,
	"public_key":            true,
	"public-key":            true,
	"privatekey":            true,
	"private_key":           true,
	"private-key":           true,
	"token":                 true,
	"password_hash":         true,
	"passwordhash":          true,
	"header-protection-key": true,
	"header_protection_key": true,
	"headerprotectionkey":   true,
	"pre-shared-key":        true,
	"pre_shared_key":        true,
	"presharedkey":          true,
	"psk":                   true,
}

// sanitizeYAML parses YAML data, recursively replaces sensitive values with *REDACTED*,
// redacts string leaves via utils.RedactSensitiveText, and marshals it back.
func sanitizeYAML(data []byte) ([]byte, error) {
	var root interface{}
	if err := yaml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	root = sanitizeNode(root)
	return yaml.Marshal(root)
}

func sanitizeNode(v interface{}) interface{} {
	switch node := v.(type) {
	case string:
		return utils.RedactSensitiveText(node)
	case map[string]interface{}:
		for k, val := range node {
			if sensitiveYAMLKeys[strings.ToLower(k)] {
				node[k] = "*REDACTED*"
			} else {
				node[k] = sanitizeNode(val)
			}
		}
		return node
	case map[interface{}]interface{}:
		sanitizeYAMLAnyMap(node)
		return node
	case []interface{}:
		for i, item := range node {
			node[i] = sanitizeNode(item)
		}
		return node
	default:
		return v
	}
}

func sanitizeYAMLAnyMap(node map[interface{}]interface{}) {
	for k, val := range node {
		if strK, ok := k.(string); ok && sensitiveYAMLKeys[strings.ToLower(strK)] {
			node[k] = "*REDACTED*"
			continue
		}
		node[k] = sanitizeNode(val)
	}
}

// sanitizeJSON strips JSONC comments and trailing commas, parses JSON data,
// recursively replaces sensitive values with *REDACTED*, redacts string leaves
// via utils.RedactSensitiveText, and marshals it back.
func sanitizeJSON(data []byte) ([]byte, error) {
	stripped := stripJSONTrailingCommas(services.StripJSONComments(string(data)))
	var root interface{}
	if err := json.Unmarshal([]byte(stripped), &root); err != nil {
		return nil, err
	}
	root = sanitizeJSONNode(root)
	return json.MarshalIndent(root, "", "  ")
}

// stripJSONTrailingCommas удаляет висячие запятые перед '}' и ']' вне строковых
// литералов, чтобы Xray JSONC с trailing comma разбирался структурно в sanitizeJSON.
func stripJSONTrailingCommas(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			out.WriteByte(c)
			continue
		}
		if c == ',' && nextNonSpaceClosesJSON(s, i+1) {
			continue
		}
		out.WriteByte(c)
	}
	return out.String()
}

func nextNonSpaceClosesJSON(s string, start int) bool {
	for i := start; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			continue
		case '}', ']':
			return true
		default:
			return false
		}
	}
	return false
}

func sanitizeJSONNode(v interface{}) interface{} {
	switch node := v.(type) {
	case string:
		return utils.RedactSensitiveText(node)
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
	default:
		return v
	}
}

// sanitizeDiagnosticFile санитизирует файл перед добавлением в архив диагностики.
// Для JSON/JSONC и YAML применяет структурную очистку, а при любой ошибке разбора
// или для прочих файлов гарантированно прогоняет содержимое через RedactSensitiveText.
func sanitizeDiagnosticFile(name string, data []byte) []byte {
	lower := strings.ToLower(filepath.Base(name))
	var (
		sanitized []byte
		err       error
	)
	switch {
	case strings.Contains(lower, ".json"):
		sanitized, err = sanitizeJSON(data)
	case strings.Contains(lower, ".yaml"), strings.Contains(lower, ".yml"):
		sanitized, err = sanitizeYAML(data)
	default:
		return []byte(utils.RedactSensitiveText(string(data)))
	}
	if err != nil {
		return []byte(utils.RedactSensitiveText(string(data)))
	}
	return sanitized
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
		if _, err := os.Stat(path); err == nil {
			f, err := os.Open(path)
			if err == nil {
				redactedReader := services.NewRedactionReader(io.LimitReader(f, maxLogSize))
				content, readErr := io.ReadAll(redactedReader)
				f.Close()
				if readErr == nil {
					_ = addFileToTar(tw, "logs/"+filepath.Base(path), content)
				}
			}
		}
	}

	// 2. iptables-save
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "iptables-save").Output()
	if err != nil {
		out = []byte("iptables-save unavailable: " + err.Error())
	}
	_ = addFileToTar(tw, "iptables-rules.txt", sanitizeDiagnosticFile("iptables-rules.txt", out))

	// 3. Config Files
	walkConfigDir := func(dir string, prefix string) {
		if dir == "" {
			return
		}
		cleanDir, err := a.pathVal.Validate(dir)
		if err != nil {
			return
		}

		subDir := filepath.Join(a.cfg.DataDir, "subscriptions")
		cleanSubDir, _ := a.pathVal.Validate(subDir)

		_ = filepath.WalkDir(cleanDir, func(path string, d os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if utils.IsLegacyArchivePath(a.cfg.DataDir, path) ||
				utils.IsProtectedPanelDataPath(a.cfg.DataDir, path, a.cfg.XRayConfigDir, a.cfg.MihomoConfigDir) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}

			cleanPath, valErr := a.pathVal.Validate(path)
			if valErr != nil ||
				utils.IsLegacyArchivePath(a.cfg.DataDir, cleanPath) ||
				utils.IsProtectedPanelDataPath(a.cfg.DataDir, cleanPath, a.cfg.XRayConfigDir, a.cfg.MihomoConfigDir) {
				return nil
			}

			if cleanSubDir != "" && (cleanPath == cleanSubDir || strings.HasPrefix(cleanPath, cleanSubDir+string(filepath.Separator))) {
				return nil
			}

			if shouldExcludeFromDiagnostics(cleanPath) {
				return nil
			}

			data, readErr := os.ReadFile(cleanPath)
			if readErr != nil {
				return nil
			}

			sanitized := sanitizeDiagnosticFile(cleanPath, data)

			rel, relErr := filepath.Rel(cleanDir, cleanPath)
			if relErr != nil {
				rel = filepath.Base(cleanPath)
			}
			_ = addFileToTar(tw, "configs/"+prefix+"/"+rel, sanitized)
			return nil
		})
	}

	walkConfigDir(a.cfg.MihomoConfigDir, "mihomo")
	walkConfigDir(a.cfg.XRayConfigDir, "xray")

	// 4. XCP Config
	if a.cfg.ConfigPath != "" && !utils.IsLegacyArchivePath(a.cfg.DataDir, a.cfg.ConfigPath) {
		if cleanXcpPath, err := a.pathVal.Validate(a.cfg.ConfigPath); err == nil && !utils.IsLegacyArchivePath(a.cfg.DataDir, cleanXcpPath) {
			if _, statErr := os.Stat(cleanXcpPath); statErr == nil {
				if xcpData, readErr := os.ReadFile(cleanXcpPath); readErr == nil {
					_ = addFileToTar(tw, "configs/xcp-config.json", sanitizeDiagnosticFile("xcp-config.json", xcpData))
				}
			}
		}
	}
}
