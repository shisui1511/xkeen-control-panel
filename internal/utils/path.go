package utils

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode/utf8"
)

// maxSymlinkHops ограничивает число переходов по битым симлинкам в resolveExisting
// для защиты от циклических ссылок (ELOOP).
const maxSymlinkHops = 16

// LogRoot is the only directory the panel reads core logs from.
const LogRoot = "/opt/var/log"

// PathValidator validates file paths against allowed root directories to prevent path traversal attacks.
type PathValidator struct {
	AllowedRoots []string
}

// NewPathValidator creates a new PathValidator instance with the specified allowed root paths.
func NewPathValidator(roots []string) *PathValidator {
	return &PathValidator{AllowedRoots: roots}
}

// Validate resolves symlinks and cleans the input path, checking if it resides within the allowed roots.
func (v *PathValidator) Validate(path string) (string, error) {
	if path == "" {
		return "", errors.New("path traversal detected or path not allowed")
	}

	// Strict validation against path traversal and characters to satisfy static analyzers (CWE-22)
	if strings.Contains(path, "..") {
		return "", errors.New("path traversal detected or path not allowed")
	}
	if matched, _ := regexp.MatchString(`^[a-zA-Z0-9_\-\.\/]+$`, path); !matched {
		return "", errors.New("path traversal detected or path not allowed")
	}

	cleanPath := filepath.Clean(path)
	absPath, err := filepath.Abs(cleanPath)
	if err != nil {
		return "", errors.New("path traversal detected or path not allowed")
	}

	// Resolve symlinks for the target path. If it does not exist, resolve the
	// nearest existing ancestor and append the missing tail: missing components
	// cannot be symlinks. So a file in a directory that is yet to be created
	// (/opt/etc/mihomo/config.yaml before the first save) validates too.
	resolved, err := resolveExisting(absPath)
	if err != nil {
		return "", errors.New("path traversal detected or path not allowed")
	}

	for _, root := range v.AllowedRoots {
		cleanRoot := filepath.Clean(root)
		absRoot, err := filepath.Abs(cleanRoot)
		if err != nil {
			continue
		}

		resolvedRoot := absRoot
		if rr, err := filepath.EvalSymlinks(absRoot); err == nil {
			resolvedRoot = rr
		}

		rel, err := filepath.Rel(resolvedRoot, resolved)
		if err == nil && !strings.HasPrefix(rel, "..") && rel != ".." {
			return filepath.Join(resolvedRoot, rel), nil
		}
	}
	return "", errors.New("path traversal detected or path not allowed")
}

// RootNameValidator — узкая проверка одного имени файла в корне, закреплённом при
// создании (каталог конфигураций Xray). Нужна для файлов, имя которых не проходит
// латинскую регулярку Validate (кириллица, пробел, скобки): их видно, можно
// прочитать, удалить и переименовать в допустимое имя. Validate при этом не
// ослабляется, а вызывающий передаёт только имя и не может подставить другой
// каталог.
type RootNameValidator struct {
	root string
	base *PathValidator
}

// NewRootNameValidator создаёт проверку имён для корня root; сам корень обязан
// проходить base.Validate.
func NewRootNameValidator(root string, base *PathValidator) *RootNameValidator {
	return &RootNameValidator{root: root, base: base}
}

// rootNameRE — допустимые символы имени: буквы и цифры Unicode, пробел, точка,
// подчёркивание, дефис и круглые скобки.
var rootNameRE = regexp.MustCompile(`^[\p{L}\p{N} ._()\-]+$`)

// ValidateRootName проверяет одно имя файла в закреплённом корне и возвращает
// путь к нему. Имя — без разделителей, «..», NUL и обратной косой черты; корень
// проходит Validate; итоговый путь после разворачивания симлинков обязан лежать
// прямо в корне (родитель равен корню).
func (v *RootNameValidator) ValidateRootName(name string) (string, error) {
	errName := errors.New("file name not allowed")
	if v == nil || v.base == nil || name == "" || name == "." || filepath.Base(name) != name {
		return "", errName
	}
	if strings.Contains(name, "..") || strings.ContainsAny(name, "/\\\x00") {
		return "", errName
	}
	if !utf8.ValidString(name) || !rootNameRE.MatchString(name) {
		return "", errName
	}
	cleanRoot, err := v.base.Validate(v.root)
	if err != nil {
		return "", errName
	}
	joined := filepath.Join(cleanRoot, name)
	if filepath.Dir(joined) != cleanRoot {
		return "", errName
	}
	// codeql[go/path-injection] - name is a single path element (no separators, "..",
	// NUL or backslash, Unicode letters/digits only) joined to the fixed root that passed
	// PathValidator.Validate; the parent is re-checked against the root below.
	resolved, err := filepath.EvalSymlinks(joined)
	switch {
	case err == nil:
	case os.IsNotExist(err):
		if _, lerr := os.Readlink(joined); lerr == nil {
			return "", errName
		}
		resolved = joined
	default:
		return "", errName
	}
	if filepath.Dir(resolved) != cleanRoot {
		return "", errName
	}
	return resolved, nil
}

// ValidateUnder is Validate plus a check that the resolved path is root itself
// or lies under it (symlinks of both sides resolved), so an allowed root that is
// wider than root (a config directory next to the logs) does not let the path out.
func (v *PathValidator) ValidateUnder(path, root string) (string, error) {
	clean, err := v.Validate(path)
	if err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return "", errors.New("path traversal detected or path not allowed")
	}
	resolvedRoot, err := resolveExisting(absRoot)
	if err != nil {
		return "", errors.New("path traversal detected or path not allowed")
	}
	rel, err := filepath.Rel(resolvedRoot, clean)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("path traversal detected or path not allowed")
	}
	return clean, nil
}

// ValidateUnderPath checks that path lies within root and within one of AllowedRoots
// without restricting filenames to ASCII (allowing Unicode, spaces, parentheses, etc.
// in router config directories), while rejecting NUL bytes, ".." traversal, and
// symlink escapes.
func (v *PathValidator) ValidateUnderPath(path, root string) (string, error) {
	errDenied := errors.New("path traversal detected or path not allowed")
	if !isSafePathInput(path) || !isSafePathInput(root) {
		return "", errDenied
	}
	resolvedRoot, err := resolveAbsExisting(root)
	if err != nil {
		return "", errDenied
	}
	resolvedTarget, err := resolveAbsExisting(path)
	if err != nil {
		return "", errDenied
	}
	relRoot, err := filepath.Rel(resolvedRoot, resolvedTarget)
	if err != nil || (relRoot != "." && !filepath.IsLocal(relRoot)) {
		return "", errDenied
	}
	if !v.isWithinAllowedRoots(resolvedTarget) {
		return "", errDenied
	}
	return resolvedTarget, nil
}

func isSafePathInput(p string) bool {
	if p == "" || strings.ContainsAny(p, "\x00") || !utf8.ValidString(p) {
		return false
	}
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return false
		}
	}
	return true
}

func resolveAbsExisting(p string) (string, error) {
	absPath, err := filepath.Abs(filepath.Clean(p))
	if err != nil {
		return "", err
	}
	return resolveExisting(absPath)
}

func (v *PathValidator) isWithinAllowedRoots(resolved string) bool {
	for _, root := range v.AllowedRoots {
		resolvedRoot, err := resolveAbsExisting(root)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(resolvedRoot, resolved)
		if err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return true
		}
	}
	return false
}

// resolveExisting resolves symlinks of the longest existing prefix of absPath
// and appends the rest unchanged. Broken symlinks are dereferenced via os.Readlink
// (up to maxSymlinkHops) so a broken link pointing outside AllowedRoots cannot bypass validation.
func resolveExisting(absPath string) (string, error) {
	tail := ""
	cur := absPath
	hops := 0
	for {
		rp, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return filepath.Join(rp, tail), nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		if link, lerr := os.Readlink(cur); lerr == nil {
			hops++
			if hops > maxSymlinkHops {
				return "", syscall.ELOOP
			}
			cur = resolveSymlinkHop(cur, link, tail)
			tail = ""
			continue
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", os.ErrNotExist
		}
		tail = filepath.Join(filepath.Base(cur), tail)
		cur = parent
	}
}

func resolveSymlinkHop(cur, link, tail string) string {
	if !filepath.IsAbs(link) {
		dir := filepath.Dir(cur)
		if resolvedDir, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolvedDir
		}
		link = filepath.Join(dir, link)
	}
	return filepath.Clean(filepath.Join(link, tail))
}

// LegacyArchiveDirectory is the private archive directory in DataDir.
const LegacyArchiveDirectory = "legacy"

// IsLegacyArchivePath исключает каталог архива по исходному и разрешённому пути.
// Это сохраняет исключение и для прямых обращений через файловые алиасы.
func IsLegacyArchivePath(dataDir, path string) bool {
	if dataDir == "" || path == "" {
		return false
	}
	legacy, err := filepath.Abs(filepath.Join(dataDir, LegacyArchiveDirectory))
	if err != nil {
		return false
	}
	candidate, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	if withinDirectory(legacy, candidate) {
		return true
	}
	if data, err := filepath.EvalSymlinks(filepath.Dir(legacy)); err == nil {
		legacy = filepath.Join(data, LegacyArchiveDirectory)
	}
	if withinDirectory(legacy, candidate) {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(legacy); err == nil {
		legacy = resolved
	}
	// Restore проверяет и пути будущих файлов под существующим алиасом.
	return withinDirectory(legacy, resolveArchiveAlias(candidate))
}

func resolveArchiveAlias(path string) string {
	// Путь абсолютен: очистка с корневым префиксом сворачивает «..» и не меняет уже очищенный путь.
	path = filepath.Clean("/" + path)
	// EvalSymlinks не возвращает цель оборванной ссылки. При восстановлении
	// снимка отсутствующая цель может появиться, поэтому разворачиваем её тоже.
	for links := 0; links < 40; links++ {
		for parent := path; ; parent = filepath.Dir(parent) {
			tail, _ := filepath.Rel(parent, path)
			if resolved, err := filepath.EvalSymlinks(parent); err == nil {
				return filepath.Join(resolved, tail)
			}
			if link, err := os.Readlink(parent); err == nil {
				if !filepath.IsAbs(link) {
					link = filepath.Join(filepath.Dir(parent), link)
				}
				path = filepath.Join(link, tail)
				break
			}
			if parent == filepath.Dir(parent) {
				return path
			}
		}
	}
	return path
}

func withinDirectory(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

var (
	protectedPanelDataFiles = map[string]bool{
		"config.json":             true,
		"sessions.json":           true,
		"ratelimit.json":          true,
		"setup_code":              true,
		"update-auto.json":        true,
		"traffic-limits.json":     true,
		"config_layer_state.json": true,
	}
	protectedPanelDataDirs = map[string]bool{
		"ssl":          true,
		"backup":       true,
		"snapshots":    true,
		"legacy":       true,
		"config_layer": true,
		"traffic":      true,
		"tmp":          true,
		"cache":        true,
	}
)

// IsProtectedPanelDataPath сообщает, что path (в исходном виде или после
// разворота симлинков/алиасов) указывает на приватный файл или каталог внутри
// dataDir панели. Легитимные каталоги конфигов (XRayConfigDir, MihomoConfigDir,
// /opt/etc/xkeen, /opt/var/log) и корень самого dataDir сюда не попадают.
func IsProtectedPanelDataPath(dataDir, path string) bool {
	if dataDir == "" || path == "" {
		return false
	}
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return false
	}
	candidate, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	resolvedCandidate := resolveArchiveAlias(candidate)

	dataRoots := []string{absData}
	if resolvedData, err := filepath.EvalSymlinks(absData); err == nil && resolvedData != absData {
		dataRoots = append(dataRoots, resolvedData)
	}
	for _, root := range dataRoots {
		if matchesProtectedPanelEntry(root, candidate) || matchesProtectedPanelEntry(root, resolvedCandidate) {
			return true
		}
	}
	return matchesResolvedProtectedTarget(dataRoots[len(dataRoots)-1], resolvedCandidate)
}

func matchesProtectedPanelEntry(base, cand string) bool {
	rel, err := filepath.Rel(base, cand)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return false
	}
	first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	return protectedPanelDataDirs[first] || protectedPanelDataFiles[first]
}

func matchesResolvedProtectedTarget(base, resolvedCandidate string) bool {
	for dir := range protectedPanelDataDirs {
		if resolvedSub, err := filepath.EvalSymlinks(filepath.Join(base, dir)); err == nil && withinDirectory(resolvedSub, resolvedCandidate) {
			return true
		}
	}
	for file := range protectedPanelDataFiles {
		if resolvedFile, err := filepath.EvalSymlinks(filepath.Join(base, file)); err == nil && resolvedCandidate == resolvedFile {
			return true
		}
	}
	return false
}
