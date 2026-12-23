package utils

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// LogRoot is the only directory the panel reads core logs from.
const LogRoot = "/opt/var/log"

// maxSymlinkHops limits recursive symlink expansion (including dangling links)
// to prevent symlink loops from stalling or bypassing PathValidator.
const maxSymlinkHops = 16

// ErrSymlinkLoop is returned when symlink expansion exceeds maxSymlinkHops.
var ErrSymlinkLoop = errors.New("too many levels of symbolic links")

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
		if rr, err := resolveExisting(absRoot); err == nil {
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
	// Симлинки (живые и битые) в узкой проверке имени не допускаются.
	if fi, lerr := os.Lstat(joined); lerr == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return "", errName
		}
	} else if !os.IsNotExist(lerr) {
		return "", errName
	}
	// codeql[go/path-injection] - name is a single path element (no separators, "..",
	// NUL or backslash, Unicode letters/digits only) joined to the fixed root that passed
	// PathValidator.Validate; symlinks are rejected above and the parent is re-checked below.
	resolved, err := filepath.EvalSymlinks(joined)
	switch {
	case err == nil:
	case os.IsNotExist(err):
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

// ValidateUnderPath checks that userPath (which may contain non-ASCII characters
// such as localized config or profile names in snapshots) has no NUL byte or
// ".." segments, resolves symlinks including dangling targets, and lies within
// both root and v.AllowedRoots.
func (v *PathValidator) ValidateUnderPath(userPath, root string) (string, error) {
	errDenied := errors.New("path traversal detected or path not allowed")
	if v == nil || userPath == "" || root == "" {
		return "", errDenied
	}
	if strings.ContainsRune(userPath, 0) || strings.ContainsRune(root, 0) {
		return "", errDenied
	}
	if hasDotDotSegment(userPath) || hasDotDotSegment(root) {
		return "", errDenied
	}

	absPath, err := filepath.Abs(filepath.Clean(userPath))
	if err != nil {
		return "", errDenied
	}
	resolved, err := resolveExisting(absPath)
	if err != nil {
		return "", errDenied
	}

	absRoot, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return "", errDenied
	}
	resolvedRoot, err := resolveExisting(absRoot)
	if err != nil {
		return "", errDenied
	}
	if !withinDirectory(resolvedRoot, resolved) {
		return "", errDenied
	}

	for _, allowedRoot := range v.AllowedRoots {
		absAllowed, err := filepath.Abs(filepath.Clean(allowedRoot))
		if err != nil {
			continue
		}
		resolvedAllowed := absAllowed
		if rr, err := resolveExisting(absAllowed); err == nil {
			resolvedAllowed = rr
		}
		if withinDirectory(resolvedAllowed, resolved) {
			return resolved, nil
		}
	}
	return "", errDenied
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool {
		return r == '/' || r == '\\'
	}) {
		if seg == ".." {
			return true
		}
	}
	return false
}

// resolveExisting resolves symlinks of the longest existing prefix of absPath
// and appends the missing tail. When a segment is a dangling symlink (so
// EvalSymlinks reports os.ErrNotExist), it inspects the segment with os.Lstat,
// reads the link target via os.Readlink, and recursively expands the chain up
// to maxSymlinkHops hops.
func resolveExisting(absPath string) (string, error) {
	return resolveExistingDepth(absPath, 0)
}

func resolveExistingDepth(absPath string, hops int) (string, error) {
	if hops > maxSymlinkHops {
		return "", ErrSymlinkLoop
	}
	tail := ""
	// Путь абсолютен: очистка с корневым префиксом сворачивает «..» и не меняет уже очищенный путь.
	cur := filepath.Clean("/" + absPath)
	for {
		if rp, err := filepath.EvalSymlinks(cur); err == nil {
			if tail == "" {
				return rp, nil
			}
			return filepath.Join(rp, tail), nil
		} else if !os.IsNotExist(err) {
			return "", err
		}

		// EvalSymlinks returns os.ErrNotExist both for missing segments and for
		// dangling symlinks; follow dangling symlinks explicitly so a target
		// outside allowed roots cannot slip past validation.
		if fi, lerr := os.Lstat(cur); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
			target, rerr := os.Readlink(cur)
			if rerr != nil {
				return "", rerr
			}
			if !filepath.IsAbs(target) {
				parentDir := filepath.Dir(cur)
				if rp, perr := filepath.EvalSymlinks(parentDir); perr == nil {
					parentDir = rp
				}
				target = filepath.Join(parentDir, target)
			}
			nextPath := filepath.Clean("/" + target)
			if tail != "" {
				nextPath = filepath.Join(nextPath, tail)
			}
			return resolveExistingDepth(nextPath, hops+1)
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return "", os.ErrNotExist
		}
		if tail == "" {
			tail = filepath.Base(cur)
		} else {
			tail = filepath.Join(filepath.Base(cur), tail)
		}
		cur = parent
	}
}

type resolvedDirPair struct {
	abs      string
	resolved string
}

func (p resolvedDirPair) contains(candidate string) bool {
	return withinDirectory(p.abs, candidate) || withinDirectory(p.resolved, candidate)
}

func (p resolvedDirPair) matchesRoot(other resolvedDirPair) bool {
	return other.abs == p.abs || other.resolved == p.resolved || other.abs == p.resolved || other.resolved == p.abs
}

func makeResolvedDirPair(dir string) (resolvedDirPair, error) {
	abs, err := filepath.Abs(filepath.Clean(dir))
	if err != nil {
		return resolvedDirPair{}, err
	}
	resolved := abs
	if rd, err := resolveExisting(abs); err == nil {
		resolved = rd
	}
	return resolvedDirPair{abs: abs, resolved: resolved}, nil
}

func collectAllowedDataExceptions(dataPair resolvedDirPair, allowedDirs []string) []resolvedDirPair {
	var exceptions []resolvedDirPair
	for _, ad := range allowedDirs {
		if ad == "" {
			continue
		}
		adPair, err := makeResolvedDirPair(ad)
		if err != nil || dataPair.matchesRoot(adPair) {
			continue
		}
		if !dataPair.contains(adPair.abs) && !dataPair.contains(adPair.resolved) {
			continue
		}
		exceptions = append(exceptions, adPair)
	}
	return exceptions
}

func withinAnyDirPair(pairs []resolvedDirPair, candidate string) bool {
	for _, pair := range pairs {
		if pair.contains(candidate) {
			return true
		}
	}
	return false
}

// IsProtectedPanelDataPath реализует default-deny изоляцию каталога данных
// панели dataDir: блокирует сам корень dataDir и любые пути внутри него (как по
// очищенному пути, так и после разворачивания симлинков, включая битые).
// Исключение допускается только для путей, строго лежащих внутри переданных
// непустых подкаталогов конфигов ядер allowedDirs (если они являются
// собственными подкаталогами dataDir, отличными от самого dataDir), при условии
// что развёрнутая цель симлинка не возвращается в защищённую часть dataDir.
func IsProtectedPanelDataPath(dataDir, candidate string, allowedDirs ...string) bool {
	if dataDir == "" || candidate == "" {
		return false
	}
	dataPair, err := makeResolvedDirPair(dataDir)
	if err != nil {
		return false
	}
	absCand, err := filepath.Abs(filepath.Clean(candidate))
	if err != nil {
		return true
	}
	resolvedCand, resolveErr := resolveExisting(absCand)

	absInData := dataPair.contains(absCand)
	resInData := resolveErr == nil && dataPair.contains(resolvedCand)
	if !absInData && !resInData {
		return resolveErr != nil && dataPair.contains(resolveArchiveAlias(absCand))
	}

	exceptions := collectAllowedDataExceptions(dataPair, allowedDirs)
	if absInData && !withinAnyDirPair(exceptions, absCand) {
		return true
	}
	if resolveErr != nil {
		return true
	}
	return resInData && !withinAnyDirPair(exceptions, resolvedCand)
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
