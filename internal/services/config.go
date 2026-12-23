package services

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

func (s *ConfigService) resolvePath(path string) (string, error) {
	if s.validator == nil {
		return "", errors.New("path validator not configured")
	}
	// Strict validation against path traversal and characters to satisfy static analyzers (CWE-22)
	if strings.Contains(path, "..") {
		return "", errors.New("path traversal detected")
	}
	if matched, _ := regexp.MatchString(`^[a-zA-Z0-9_\-\.\/]+$`, path); !matched {
		return "", errors.New("invalid characters in path")
	}

	// Explicit clean + validate: strips traversal and checks against allowed roots.
	clean := filepath.Clean(path)
	validated, err := s.validator.Validate(clean)
	if err != nil {
		return "", err
	}
	if s.inLegacyArchive(clean, validated) {
		return "", ErrLegacyArchivePath
	}
	if s.isProtectedPath(path, clean, validated) {
		return "", ErrProtectedPanelDataPath
	}
	// Extra guard: path must be within one of the known allowed roots (CWE-22).
	for _, root := range s.validator.AllowedRoots {
		bases := []string{filepath.Clean(root)}
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			bases = append(bases, filepath.Clean(resolved))
		}
		for _, base := range bases {
			if validated == base || strings.HasPrefix(validated, base+string(filepath.Separator)) {
				return validated, nil
			}
		}
	}
	return "", errors.New("path not within allowed configuration roots")
}

// ErrLegacyArchivePath — путь ведёт в закрытый каталог архива прежних данных
// (utils.LegacyArchiveDirectory в каталоге данных панели). Архив выдаётся только
// окном закрытия, общий файловый API его не читает и не правит.
var ErrLegacyArchivePath = errors.New("path not allowed: legacy archive")

// ErrProtectedPanelDataPath — путь ведёт в защищённый каталог данных панели
// (DataDir) вне разрешённых каталогов конфигов ядер.
var ErrProtectedPanelDataPath = errors.New("path not allowed: protected panel data")

type ConfigService struct {
	ConfigDir string
	validator *utils.PathValidator
	// dataDir — каталог данных панели; по умолчанию закрыт для общего файлового API.
	dataDir string
	// allowedDataDirs — разрешённые каталоги конфигов ядер (XRayConfigDir, MihomoConfigDir).
	allowedDataDirs []string
}

func NewConfigService(dir string, roots []string, dataDir string, allowedDataDirs ...string) *ConfigService {
	allowed := make([]string, 0, len(allowedDataDirs))
	for _, d := range allowedDataDirs {
		if d != "" {
			allowed = append(allowed, d)
		}
	}
	return &ConfigService{
		ConfigDir:       dir,
		validator:       utils.NewPathValidator(roots),
		dataDir:         dataDir,
		allowedDataDirs: allowed,
	}
}

// inLegacyArchive сообщает, что хотя бы один из путей (исходный или
// развёрнутый) лежит в каталоге архива прежних данных.
func (s *ConfigService) inLegacyArchive(paths ...string) bool {
	for _, p := range paths {
		if utils.IsLegacyArchivePath(s.dataDir, p) {
			return true
		}
	}
	return false
}

// isProtectedPath сообщает, что хотя бы один из путей ведёт в защищённую часть
// каталога данных панели DataDir вне разрешённых каталогов конфигов ядер.
func (s *ConfigService) isProtectedPath(paths ...string) bool {
	for _, p := range paths {
		if utils.IsProtectedPanelDataPath(s.dataDir, p, s.allowedDataDirs...) {
			return true
		}
	}
	return false
}

func (s *ConfigService) List(dir string) ([]string, error) {
	if dir == "" {
		dir = s.ConfigDir
	}
	safeDir, err := s.resolvePath(dir)
	if err != nil {
		return nil, err
	}
	var allFiles []string
	extensions := []string{"*.json", "*.yaml", "*.yml", "*.conf"}
	for _, ext := range extensions {
		pattern := filepath.Join(safeDir, ext)
		files, err := filepath.Glob(pattern)
		if err != nil {
			continue
		}
		for _, f := range files {
			if s.inLegacyArchive(f) || s.isProtectedPath(f) {
				continue
			}
			allFiles = append(allFiles, f)
		}
	}
	sort.Strings(allFiles)
	return allFiles, nil
}

func (s *ConfigService) Read(path string) ([]byte, error) {
	safePath, err := s.resolvePath(path)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(safePath)
}

func (s *ConfigService) Save(path string, data []byte) error {
	safePath, err := s.resolvePath(path)
	if err != nil {
		return err
	}

	// Build backup paths entirely from the validated safePath.
	backupDir := filepath.Join(filepath.Dir(safePath), "backups")
	backupName := filepath.Base(safePath) + ".backup-" + time.Now().Format("20060102-150405")
	backupPath := filepath.Join(backupDir, backupName)

	if s.Exists(safePath) {
		oldData, err := os.ReadFile(safePath)
		if err == nil {
			if err := os.MkdirAll(backupDir, 0755); err != nil {
				return err
			}
			if err := utils.AtomicWriteFile(backupPath, oldData, 0600); err != nil {
				return err
			}
		}
	}

	// Rotate backups - keep only last 5
	if err := s.rotateBackups(safePath, 5); err != nil {
		return err
	}

	return utils.AtomicReplaceFile(safePath, data)
}

func (s *ConfigService) Exists(path string) bool {
	safePath, err := s.resolvePath(path)
	if err != nil {
		return false
	}
	_, err = os.Stat(safePath)
	return !os.IsNotExist(err)
}

func (s *ConfigService) ListBackups(path string) ([]string, error) {
	safePath, err := s.resolvePath(path)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(safePath)
	backupDir := filepath.Join(dir, "backups")
	base := filepath.Base(safePath)
	pattern := filepath.Join(backupDir, base+".backup-*")

	backups, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}

	// Validate and filter backups to ensure they are within config dir.
	var valid []string
	for _, b := range backups {
		if _, err := s.resolvePath(b); err != nil {
			continue
		}
		valid = append(valid, b)
	}
	backups = valid

	// Sort by modification time (newest first)
	sort.Slice(backups, func(i, j int) bool {
		iInfo, _ := os.Stat(backups[i])
		jInfo, _ := os.Stat(backups[j])
		if iInfo == nil || jInfo == nil {
			return false
		}
		return iInfo.ModTime().After(jInfo.ModTime())
	})

	return backups, nil
}

func (s *ConfigService) rotateBackups(path string, keep int) error {
	safePath, err := s.resolvePath(path)
	if err != nil {
		return err
	}
	backups, err := s.ListBackups(safePath)
	if err != nil || len(backups) <= keep {
		return err
	}

	// Delete old backups — each entry was validated by ListBackups/resolvePath.
	for i := keep; i < len(backups); i++ {
		safeBackup, err := s.resolvePath(backups[i])
		if err != nil {
			continue
		}
		if err := os.Remove(safeBackup); err != nil {
			return err
		}
	}
	return nil
}

func (s *ConfigService) Create(path string) error {
	safePath, err := s.resolvePath(path)
	if err != nil {
		return err
	}
	if s.Exists(safePath) {
		return os.ErrExist
	}
	return os.WriteFile(safePath, []byte("{}"), 0644)
}

func (s *ConfigService) Delete(path string) error {
	safePath, err := s.resolvePath(path)
	if err != nil {
		return err
	}
	if !s.Exists(safePath) {
		return os.ErrNotExist
	}
	return os.Remove(safePath)
}

// withinRoots — абсолютный путь path без «..» и NUL лежит внутри одного из
// разрешённых корней (в исходном или развёрнутом по симлинкам виде). Только для
// путей, уже проверенных utils.RootNameValidator.ValidateRootName: латинская
// регулярка resolvePath для них не повторяется.
func (s *ConfigService) withinRoots(path string) (string, error) {
	if s.validator == nil {
		return "", errors.New("path validator not configured")
	}
	if path == "" || !filepath.IsAbs(path) || strings.Contains(path, "..") || strings.ContainsRune(path, 0) {
		return "", errors.New("path traversal detected")
	}
	clean := filepath.Clean(path)
	if s.inLegacyArchive(clean) {
		return "", ErrLegacyArchivePath
	}
	if s.isProtectedPath(path, clean) {
		return "", ErrProtectedPanelDataPath
	}
	for _, root := range s.validator.AllowedRoots {
		bases := []string{filepath.Clean(root)}
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			bases = append(bases, filepath.Clean(resolved))
		}
		for _, base := range bases {
			if strings.HasPrefix(clean, base+string(filepath.Separator)) {
				return clean, nil
			}
		}
	}
	return "", errors.New("path not within allowed configuration roots")
}

// ReadValidated читает файл по пути, уже проверенному ValidateRootName.
func (s *ConfigService) ReadValidated(path string) ([]byte, error) {
	safePath, err := s.withinRoots(path)
	if err != nil {
		return nil, err
	}
	// codeql[go/path-injection] - safePath passed RootNameValidator.ValidateRootName
	// (single name in the fixed Xray root) and the allowed-roots prefix check above.
	return os.ReadFile(safePath)
}

// DeleteValidated удаляет файл по пути, уже проверенному ValidateRootName.
func (s *ConfigService) DeleteValidated(path string) error {
	safePath, err := s.withinRoots(path)
	if err != nil {
		return err
	}
	// codeql[go/path-injection] - safePath passed RootNameValidator.ValidateRootName
	// (single name in the fixed Xray root) and the allowed-roots prefix check above.
	if _, err := os.Lstat(safePath); err != nil {
		return err
	}
	// codeql[go/path-injection] - same validated safePath as above.
	return os.Remove(safePath)
}

// RenameValidatedFrom переименовывает файл oldAbs (уже проверен ValidateRootName)
// в newPath; новое имя проходит обычную проверку resolvePath.
func (s *ConfigService) RenameValidatedFrom(oldAbs, newPath string) error {
	safeOld, err := s.withinRoots(oldAbs)
	if err != nil {
		return err
	}
	safeNew, err := s.resolvePath(newPath)
	if err != nil {
		return err
	}
	// codeql[go/path-injection] - safeOld passed RootNameValidator.ValidateRootName
	// (single name in the fixed Xray root) and the allowed-roots prefix check above.
	if _, err := os.Lstat(safeOld); err != nil {
		return err
	}
	if s.Exists(safeNew) {
		return os.ErrExist
	}
	// codeql[go/path-injection] - safeOld validated above, safeNew via resolvePath.
	return os.Rename(safeOld, safeNew)
}

func (s *ConfigService) Rename(oldPath, newPath string) error {
	safeOld, err := s.resolvePath(oldPath)
	if err != nil {
		return err
	}
	safeNew, err := s.resolvePath(newPath)
	if err != nil {
		return err
	}
	if !s.Exists(safeOld) {
		return os.ErrNotExist
	}
	if s.Exists(safeNew) {
		return os.ErrExist
	}
	return os.Rename(safeOld, safeNew)
}
