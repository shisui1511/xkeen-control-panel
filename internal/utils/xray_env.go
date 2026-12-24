package utils

import (
	"os"
	"path/filepath"
	"strings"
)

// XrayAssetEnv возвращает окружение для запуска xray, в котором задана
// XRAY_LOCATION_ASSET: без неё xray не находит geodata (.dat) при проверке
// конфигурации. Если переменная уже есть в environ, окружение возвращается как
// есть; иначе к копии environ добавляется первый существующий каталог из
// системных мест Entware, родителя configDir и самого configDir. Нет ни одного
// подходящего каталога — environ возвращается без изменений. Исходный срез не
// меняется.
func XrayAssetEnv(environ []string, configDir string) []string {
	for _, e := range environ {
		if strings.HasPrefix(e, "XRAY_LOCATION_ASSET=") {
			return environ
		}
	}
	candidates := []string{
		"/opt/etc/xray/dat",
		"/opt/share/xray",
		"/opt/etc/xray",
	}
	if configDir != "" {
		candidates = append(candidates, filepath.Dir(configDir), configDir)
	}
	for _, dir := range candidates {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			out := make([]string, 0, len(environ)+1)
			out = append(out, environ...)
			return append(out, "XRAY_LOCATION_ASSET="+dir)
		}
	}
	return environ
}

// EnvWithXKeenForeground возвращает копию окружения с XKEEN_FOREGROUND=1.
// Если base == nil, используется os.Environ(). Существующие записи
// XKEEN_FOREGROUND=... заменяются без дублирования, чтобы XKeen 2.1/2.2 без TTY
// выполнял операции синхронно, без фонового self-detach через start-stop-daemon -b.
func EnvWithXKeenForeground(base []string) []string {
	if base == nil {
		base = os.Environ()
	}
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, entry := range base {
		if strings.HasPrefix(entry, "XKEEN_FOREGROUND=") {
			if !replaced {
				out = append(out, "XKEEN_FOREGROUND=1")
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, "XKEEN_FOREGROUND=1")
	}
	return out
}

// WithinJSONDepth проверяет за O(N) без аллокаций, не превышает ли глубина
// вложенности '{'/'[' вне строковых литералов порог maxDepth.
func WithinJSONDepth(data []byte, maxDepth int) bool {
	depth := 0
	inStr := false
	for i := 0; i < len(data); i++ {
		c := data[i]
		if inStr {
			if c == '\\' {
				i++
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{', '[':
			depth++
			if depth > maxDepth {
				return false
			}
		case '}', ']':
			if depth > 0 {
				depth--
			}
		}
	}
	return true
}
