package services

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

var snapshotIDRx = regexp.MustCompile(`^[a-zA-Z0-9-]+$`)

const (
	// maxSnapshotFileSize — предел размера одного файла в снимке. Restore отвергает
	// архив с файлом крупнее предела, поэтому Create такие файлы в снимок не кладёт:
	// иначе снимок создаётся, а восстановить его нельзя (например, из-за бэкапов
	// бинарника панели в каталоге данных после обновления).
	maxSnapshotFileSize = 10 << 20 // 10 MB
	// maxSnapshotArchiveBytes — предел размера загружаемого .tar.gz архива.
	maxSnapshotArchiveBytes = 10 << 20 // 10 MB
	// maxSnapshotExtractBytes — суммарный предел распакованных данных одного снимка.
	maxSnapshotExtractBytes = 50 << 20 // 50 MB
	// maxSnapshotEntries — максимальное число записей в tar-архиве снимка.
	maxSnapshotEntries = 2000
)

// SnapshotMeta describes a stored config snapshot.
type SnapshotMeta struct {
	ID        string `json:"id"`
	Label     string `json:"label"`
	CreatedAt int64  `json:"created_at"`
	SizeBytes int64  `json:"size_bytes"`
}

// SnapshotService manages tar.gz snapshots of config directories.
type SnapshotService struct {
	dataDir    string
	configDirs []string // directories to include in snapshot
	// xrayRoot — каталог конфигураций Xray, где XKeen ищет файлы со
	// стоп-списочными именами. Пусто — проверка при восстановлении отключена.
	xrayRoot string
	mu       sync.Mutex
}

func NewSnapshotService(dataDir string, configDirs []string) *SnapshotService {
	return &SnapshotService{dataDir: dataDir, configDirs: configDirs}
}

// SetXrayRoot задаёт каталог конфигураций Xray: Restore не пересоздаёт в нём
// файлы, чьё имя входит в стоп-список XKeen (см. guardXrayRootName).
func (s *SnapshotService) SetXrayRoot(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.xrayRoot = dir
}

// canonicalDir приводит каталог к каноническому виду (Clean + EvalSymlinks,
// при ошибке — только Clean), как xrayRootDir в обработчиках.
func canonicalDir(dir string) string {
	dir = filepath.Clean(dir)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return dir
}

func (s *SnapshotService) snapshotsDir() string {
	return filepath.Join(s.dataDir, "snapshots")
}

func (s *SnapshotService) ensureDir() error {
	if utils.IsLegacyArchivePath(s.dataDir, s.snapshotsDir()) {
		return fmt.Errorf("invalid snapshots directory")
	}
	return os.MkdirAll(s.snapshotsDir(), 0750)
}

// Create builds a tar.gz snapshot of all config dirs and saves it.
// label is an optional human-readable name.
func (s *SnapshotService) Create(label string) (SnapshotMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureDir(); err != nil {
		return SnapshotMeta{}, fmt.Errorf("snapshots dir: %w", err)
	}

	id := time.Now().Format("20060102-150405")
	baseID := id
	for i := 1; ; i++ {
		if _, err := os.Lstat(s.archivePath(id)); os.IsNotExist(err) {
			break
		}
		id = fmt.Sprintf("%s-%d", baseID, i)
	}
	archivePath := filepath.Join(s.snapshotsDir(), id+".tar.gz")

	f, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return SnapshotMeta{}, fmt.Errorf("create archive: %w", err)
	}
	closed := false
	defer func() {
		// Аварийный путь: ошибка записи уже возвращена вызывающему, повторное закрытие её не меняет.
		if !closed {
			_ = f.Close()
		}
	}()

	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)

	for _, dir := range s.configDirs {
		dir = filepath.Clean(dir)
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		base := filepath.Base(dir)
		err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil // skip unreadable entries
			}
			return s.writeSnapshotEntry(tw, dir, base, path, d)
		})
		if err != nil {
			tw.Close()
			gw.Close()
			os.Remove(archivePath)
			return SnapshotMeta{}, fmt.Errorf("walk %s: %w", dir, err)
		}
	}

	if err := tw.Close(); err != nil {
		gw.Close()
		os.Remove(archivePath)
		return SnapshotMeta{}, err
	}
	if err := gw.Close(); err != nil {
		os.Remove(archivePath)
		return SnapshotMeta{}, err
	}
	// Flush and stat to get size
	closed = true
	if err := f.Close(); err != nil {
		os.Remove(archivePath)
		return SnapshotMeta{}, fmt.Errorf("close archive: %w", err)
	}

	fi, err := os.Stat(archivePath)
	if err != nil {
		return SnapshotMeta{}, err
	}

	meta := SnapshotMeta{
		ID:        id,
		Label:     label,
		CreatedAt: time.Now().Unix(),
		SizeBytes: fi.Size(),
	}

	// Persist metadata
	if err := s.saveMeta(id, meta); err != nil {
		return meta, err
	}
	return meta, nil
}

func (s *SnapshotService) metaPath(id string) string {
	return filepath.Join(s.snapshotsDir(), filepath.Base(filepath.Clean(id))+".json")
}

func (s *SnapshotService) archivePath(id string) string {
	return filepath.Join(s.snapshotsDir(), filepath.Base(filepath.Clean(id))+".tar.gz")
}

func (s *SnapshotService) saveMeta(id string, meta SnapshotMeta) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return utils.AtomicWriteFile(s.metaPath(id), data, 0600)
}

// List returns all snapshots sorted newest-first.
func (s *SnapshotService) List() ([]SnapshotMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureDir(); err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(s.snapshotsDir())
	if err != nil {
		return nil, err
	}
	var metas []SnapshotMeta
	for _, e := range entries {
		path := filepath.Join(s.snapshotsDir(), e.Name())
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || utils.IsLegacyArchivePath(s.dataDir, path) {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var m SnapshotMeta
		if err := json.Unmarshal(data, &m); err != nil {
			continue
		}
		metas = append(metas, m)
	}
	sort.Slice(metas, func(i, j int) bool {
		return metas[i].CreatedAt > metas[j].CreatedAt
	})
	return metas, nil
}

// ArchivePath returns the absolute path to the tar.gz for streaming.
// Returns error if the archive does not exist.
func (s *SnapshotService) ArchivePath(id string) (string, error) {
	if !snapshotIDRx.MatchString(id) {
		return "", fmt.Errorf("invalid snapshot id")
	}
	p := s.archivePath(id)
	if utils.IsLegacyArchivePath(s.dataDir, p) {
		return "", fmt.Errorf("snapshot not found")
	}
	if _, err := os.Stat(p); err != nil {
		return "", fmt.Errorf("snapshot not found")
	}
	return p, nil
}

// Restore extracts a snapshot archive back to the original config dirs.
// Only files whose path prefix matches a known config dir base name are restored.
// Файлы со стоп-списочным именем XKeen в корне каталога Xray не восстанавливаются
// (иначе XKeen откажется запускать Xray): их имена возвращаются списком skipped.
func (s *SnapshotService) Restore(id string) (skipped []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !snapshotIDRx.MatchString(id) {
		return nil, fmt.Errorf("invalid snapshot id")
	}
	archPath, err := s.ArchivePath(id)
	if err != nil {
		return nil, err
	}

	f, err := os.Open(archPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gr.Close()

	tr := tar.NewReader(gr)

	// 1. Create temporary restore directory
	tmpParentDir := filepath.Join(s.dataDir, "tmp")
	if utils.IsLegacyArchivePath(s.dataDir, tmpParentDir) {
		return nil, fmt.Errorf("invalid snapshot restore directory")
	}
	if err := os.MkdirAll(tmpParentDir, 0750); err != nil {
		return nil, fmt.Errorf("create temp parent dir: %w", err)
	}
	tmpRestoreDir, err := os.MkdirTemp(tmpParentDir, "restore-*")
	if err != nil {
		return nil, fmt.Errorf("create temp restore dir: %w", err)
	}
	defer os.RemoveAll(tmpRestoreDir) // 6. Always clean up

	// Build map: base name → full path
	dirMap := make(map[string]string)
	targetRoots := make([]string, 0, len(s.configDirs))
	for _, d := range s.configDirs {
		if !utils.IsLegacyArchivePath(s.dataDir, d) {
			cleanDir := filepath.Clean(d)
			dirMap[filepath.Base(cleanDir)] = cleanDir
			targetRoots = append(targetRoots, cleanDir)
		}
	}

	// Phase 1a: extract to tmpRestoreDir with strict entry/size/path/symlink checks.
	cleanTmp := filepath.Clean(tmpRestoreDir)
	if err := s.extractSnapshotArchive(tr, cleanTmp, dirMap); err != nil {
		return nil, err
	}

	// Phase 1b: validate archive structure and every target path on disk
	// strictly BEFORE pruneExtraTargetFiles or any disk mutation.
	if err := s.validateRestoreTargets(cleanTmp, dirMap, targetRoots); err != nil {
		return nil, err
	}

	// Phase 2: apply validated snapshot directories to target locations.
	xrayRoot := ""
	if s.xrayRoot != "" {
		xrayRoot = canonicalDir(s.xrayRoot)
	}
	for name, targetDir := range dirMap {
		srcSubDir := filepath.Join(tmpRestoreDir, name)
		info, err := os.Stat(srcSubDir)
		if err != nil {
			if os.IsNotExist(err) {
				continue // this directory wasn't in the snapshot, skip
			}
			return nil, err
		}
		if !info.IsDir() {
			continue
		}
		if err := s.applySnapshotDir(srcSubDir, targetDir, xrayRoot, &skipped); err != nil {
			return nil, fmt.Errorf("restore directory %s: %w", name, err)
		}
	}

	sort.Strings(skipped)
	return skipped, nil
}

// sanitizeTarPerm ограничивает права из tar-заголовка: сбрасывает setuid/setgid,
// sticky и биты записи для группы/остальных; для файлов в DataDir принудительно
// 0600 (для каталогов — 0700), для остальных файлов — perm & 0644 (минимум 0600),
// для остальных каталогов — 0755/0700.
func sanitizeTarPerm(mode fs.FileMode, isDir, isDataDir bool) fs.FileMode {
	if isDir {
		if isDataDir {
			return 0700
		}
		return (mode.Perm() & 0755) | 0700
	}
	if isDataDir {
		return 0600
	}
	return (mode.Perm() & 0644) | 0600
}

func validateTarEntryPath(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("invalid path in archive: empty path")
	}
	if strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("invalid path in archive: NUL byte not allowed")
	}
	if strings.ContainsRune(name, '\\') {
		return "", fmt.Errorf("invalid path in archive: backslash not allowed")
	}
	if strings.HasPrefix(name, "/") || filepath.IsAbs(name) {
		return "", fmt.Errorf("invalid path in archive: absolute path not allowed")
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == ".." {
			return "", fmt.Errorf("invalid path in archive (Zip Slip prevention)")
		}
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == "" || clean == "." || clean == ".." || filepath.IsAbs(clean) ||
		strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid path in archive (Zip Slip prevention)")
	}
	return clean, nil
}

// checkNoSymlinkSegments проверяет через os.Lstat, что между root и targetPath
// на диске нет промежуточных симлинков (а при checkLeaf=true — что и сам
// конечный сегмент не является симлинком).
func checkNoSymlinkSegments(root, targetPath string, checkLeaf bool) error {
	cleanRoot := filepath.Clean(root)
	cleanTarget := filepath.Clean(targetPath)
	prefix := cleanRoot + string(os.PathSeparator)
	if cleanTarget != cleanRoot && !strings.HasPrefix(cleanTarget, prefix) {
		return fmt.Errorf("restore path escapes target root")
	}
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("restore path escapes target root")
	}
	if rel == "." {
		return nil
	}
	parts := strings.Split(rel, string(filepath.Separator))
	limit := len(parts) - 1
	if checkLeaf {
		limit = len(parts)
	}
	cur := cleanRoot
	for _, seg := range parts[:limit] {
		cur = filepath.Join(cur, seg)
		if !strings.HasPrefix(cur, prefix) {
			return fmt.Errorf("restore path escapes target root")
		}
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("intermediate symlink not allowed in restore path")
		}
	}
	return nil
}

func (s *SnapshotService) extractSnapshotArchive(tr *tar.Reader, cleanTmp string, dirMap map[string]string) error {
	tmpVal := utils.NewPathValidator([]string{cleanTmp})
	entryCount := 0
	var totalExtracted int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read tar: %w", err)
		}
		entryCount++
		if entryCount > maxSnapshotEntries {
			return fmt.Errorf("archive exceeds maximum allowed entries (%d)", maxSnapshotEntries)
		}
		if err := s.extractSnapshotEntry(tr, hdr, cleanTmp, dirMap, tmpVal, &totalExtracted); err != nil {
			return err
		}
	}
}

func (s *SnapshotService) validateRestoreTargets(cleanTmp string, dirMap map[string]string, targetRoots []string) error {
	entries, err := os.ReadDir(cleanTmp)
	if err != nil {
		return fmt.Errorf("read temp restore dir: %w", err)
	}
	hasValidFolder := false
	for _, entry := range entries {
		if entry.IsDir() {
			if _, ok := dirMap[entry.Name()]; ok {
				hasValidFolder = true
				break
			}
		}
	}
	if !hasValidFolder {
		return fmt.Errorf("invalid backup structure: no valid configuration directories found")
	}

	targetVal := utils.NewPathValidator(targetRoots)
	for name, targetDir := range dirMap {
		srcSubDir := filepath.Join(cleanTmp, name)
		info, err := os.Stat(srcSubDir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if !info.IsDir() {
			continue
		}
		if err := s.validateRestoreDir(srcSubDir, targetDir, targetVal); err != nil {
			return fmt.Errorf("validate restore directory %s: %w", name, err)
		}
	}
	return nil
}

func (s *SnapshotService) validateRestoreDir(srcSubDir, targetDir string, targetVal *utils.PathValidator) error {
	isDataDir := filepath.Clean(targetDir) == filepath.Clean(s.dataDir)
	return filepath.WalkDir(srcSubDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcSubDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			_, err := targetVal.ValidateUnderPath(targetDir, targetDir)
			return err
		}
		targetPath := filepath.Join(targetDir, rel)
		if utils.IsLegacyArchivePath(s.dataDir, targetPath) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if isDataDir && isProtectedDataRel(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if err := checkNoSymlinkSegments(targetDir, targetPath, d.IsDir()); err != nil {
			return err
		}
		if _, err := targetVal.ValidateUnderPath(targetPath, targetDir); err != nil {
			return fmt.Errorf("invalid restore target %s: %w", rel, err)
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return s.validateRestoredSymlink(path, targetDir, targetPath, isDataDir, targetVal)
		}
		return nil
	})
}

func (s *SnapshotService) validateRestoredSymlink(srcPath, targetDir, targetPath string, isDataDir bool, targetVal *utils.PathValidator) error {
	linkTarget, err := os.Readlink(srcPath)
	if err != nil {
		return err
	}
	if linkTarget == "" || strings.ContainsRune(linkTarget, 0) || strings.ContainsRune(linkTarget, '\\') ||
		strings.HasPrefix(linkTarget, "/") || filepath.IsAbs(linkTarget) {
		return fmt.Errorf("invalid symlink target in archive")
	}
	resolvedDest := filepath.Clean(filepath.Join(filepath.Dir(targetPath), linkTarget))
	if utils.IsLegacyArchivePath(s.dataDir, resolvedDest) {
		return nil
	}
	if _, err := targetVal.ValidateUnderPath(resolvedDest, targetDir); err != nil {
		return fmt.Errorf("symlink target escapes restore root: %w", err)
	}
	if err := checkNoSymlinkSegments(targetDir, resolvedDest, false); err != nil {
		return err
	}
	if isDataDir {
		relDest, err := filepath.Rel(targetDir, resolvedDest)
		if err != nil || isProtectedDataRel(relDest) {
			return fmt.Errorf("symlink target points to protected data directory")
		}
	}
	return nil
}

func (s *SnapshotService) isExcludedDataSubdir(path string) bool {
	return path == filepath.Join(s.dataDir, "snapshots") ||
		path == filepath.Join(s.dataDir, "tmp") ||
		path == filepath.Join(s.dataDir, "cache")
}

func isProtectedDataRel(rel string) bool {
	for _, dir := range []string{"snapshots", "tmp", "cache"} {
		if rel == dir || strings.HasPrefix(rel, dir+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// internalSymlinkRel проверяет, что цель симлинка path лежит строго внутри dir
// (с учётом как исходного, так и канонического корня), и возвращает переносимый
// относительный путь ссылки от каталога path.
func internalSymlinkRel(dir, path string) (string, bool) {
	link, err := os.Readlink(path)
	if err != nil {
		return "", false
	}
	target := link
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	target = filepath.Clean(target)

	cleanDir := filepath.Clean(dir)
	roots := []string{cleanDir}
	if canon := canonicalDir(dir); canon != cleanDir {
		roots = append(roots, canon)
	}
	for _, root := range roots {
		relToRoot, err := filepath.Rel(root, target)
		if err != nil || relToRoot == "." || relToRoot == ".." || strings.HasPrefix(relToRoot, ".."+string(filepath.Separator)) {
			continue
		}
		pathDirRel, perr := filepath.Rel(cleanDir, filepath.Dir(path))
		if perr != nil {
			pathDirRel, perr = filepath.Rel(root, filepath.Dir(path))
		}
		if perr != nil {
			continue
		}
		parentInRoot := filepath.Join(root, pathDirRel)
		relLink, rerr := filepath.Rel(parentInRoot, target)
		if rerr == nil && relLink != "" {
			return filepath.ToSlash(relLink), true
		}
	}
	return "", false
}

func (s *SnapshotService) writeSnapshotEntry(tw *tar.Writer, dir, base, path string, d fs.DirEntry) error {
	if utils.IsLegacyArchivePath(s.dataDir, path) {
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}
	if d.IsDir() && s.isExcludedDataSubdir(path) {
		return filepath.SkipDir
	}
	if !d.IsDir() && strings.HasSuffix(strings.ToLower(d.Name()), ".dat") {
		return nil // skip heavy geoip/geosite files
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return nil
	}
	arcName := filepath.ToSlash(filepath.Join(base, rel))
	fi, err := d.Info()
	if err != nil {
		return nil
	}
	if d.Type()&fs.ModeSymlink != 0 {
		return s.writeSnapshotSymlink(tw, dir, path, arcName, fi)
	}
	if !d.IsDir() && fi.Size() > maxSnapshotFileSize {
		log.Printf("snapshots: файл %s пропущен: %d байт больше предела %d", arcName, fi.Size(), int64(maxSnapshotFileSize))
		return nil
	}
	hdr, err := tar.FileInfoHeader(fi, "")
	if err != nil {
		return nil
	}
	hdr.Name = arcName
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	if d.IsDir() {
		return nil
	}
	sf, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer sf.Close()
	_, err = io.Copy(tw, sf)
	return err
}

func (s *SnapshotService) writeSnapshotSymlink(tw *tar.Writer, dir, path, arcName string, fi fs.FileInfo) error {
	relLink, ok := internalSymlinkRel(dir, path)
	if !ok {
		return nil
	}
	resolvedTarget := filepath.Clean(filepath.Join(filepath.Dir(path), filepath.FromSlash(relLink)))
	if utils.IsLegacyArchivePath(s.dataDir, resolvedTarget) {
		return nil
	}
	hdr, err := tar.FileInfoHeader(fi, relLink)
	if err != nil {
		return nil
	}
	hdr.Name = arcName
	return tw.WriteHeader(hdr)
}

func (s *SnapshotService) classifyExtractEntry(cleanRel string, dirMap map[string]string) (base string, isDataDir bool, skip bool) {
	base, rest, _ := strings.Cut(cleanRel, string(filepath.Separator))
	targetDir, knownBase := dirMap[base]
	isDataDir = knownBase && filepath.Clean(targetDir) == filepath.Clean(s.dataDir)
	if knownBase && rest != "" && utils.IsLegacyArchivePath(s.dataDir, filepath.Join(targetDir, rest)) {
		return base, isDataDir, true
	}
	if isDataDir && rest != "" && isProtectedDataRel(rest) {
		return base, isDataDir, true
	}
	return base, isDataDir, false
}

func (s *SnapshotService) extractSnapshotEntry(tr *tar.Reader, hdr *tar.Header, cleanTmp string, dirMap map[string]string, tmpVal *utils.PathValidator, totalExtracted *int64) error {
	switch hdr.Typeflag {
	case tar.TypeReg, tar.TypeDir, tar.TypeSymlink:
	default:
		return fmt.Errorf("unsupported tar entry type %q for %s", hdr.Typeflag, hdr.Name)
	}
	cleanRel, err := validateTarEntryPath(hdr.Name)
	if err != nil {
		return err
	}
	destPath := filepath.Join(cleanTmp, cleanRel)
	if !strings.HasPrefix(destPath, cleanTmp+string(os.PathSeparator)) {
		return fmt.Errorf("invalid path in archive (Zip Slip prevention)")
	}
	if _, err := tmpVal.ValidateUnderPath(destPath, cleanTmp); err != nil {
		return fmt.Errorf("invalid path in archive (Zip Slip prevention)")
	}
	if err := checkNoSymlinkSegments(cleanTmp, destPath, hdr.Typeflag == tar.TypeDir); err != nil {
		return fmt.Errorf("invalid path in archive: %w", err)
	}

	base, isDataDir, skip := s.classifyExtractEntry(cleanRel, dirMap)
	if skip {
		return nil
	}

	switch hdr.Typeflag {
	case tar.TypeDir:
		perm := sanitizeTarPerm(hdr.FileInfo().Mode(), true, isDataDir)
		if err := os.MkdirAll(destPath, perm); err != nil {
			return fmt.Errorf("create temp dir %s: %w", destPath, err)
		}
		return nil
	case tar.TypeSymlink:
		return s.extractSnapshotSymlink(hdr, cleanTmp, destPath, base, dirMap, tmpVal)
	default:
		return extractSnapshotRegFile(tr, hdr, destPath, isDataDir, totalExtracted)
	}
}

func (s *SnapshotService) extractSnapshotSymlink(hdr *tar.Header, cleanTmp, destPath, base string, dirMap map[string]string, tmpVal *utils.PathValidator) error {
	if hdr.Linkname == "" || strings.ContainsRune(hdr.Linkname, 0) || strings.ContainsRune(hdr.Linkname, '\\') ||
		strings.HasPrefix(hdr.Linkname, "/") || filepath.IsAbs(hdr.Linkname) || base == "" {
		return fmt.Errorf("invalid symlink in archive (Zip Slip prevention)")
	}
	subRoot := filepath.Join(cleanTmp, base)
	linkDest := filepath.Clean(filepath.Join(filepath.Dir(destPath), filepath.FromSlash(hdr.Linkname)))
	if _, err := tmpVal.ValidateUnderPath(linkDest, subRoot); err != nil {
		return fmt.Errorf("invalid symlink in archive (Zip Slip prevention)")
	}
	if target, ok := dirMap[base]; ok {
		if relTarget, err := filepath.Rel(subRoot, linkDest); err == nil {
			if utils.IsLegacyArchivePath(s.dataDir, filepath.Join(target, relTarget)) {
				return nil
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0700); err != nil {
		return fmt.Errorf("create temp subdir: %w", err)
	}
	_ = os.Remove(destPath)
	if err := os.Symlink(filepath.FromSlash(hdr.Linkname), destPath); err != nil {
		return fmt.Errorf("create temp symlink: %w", err)
	}
	return nil
}

func extractSnapshotRegFile(tr *tar.Reader, hdr *tar.Header, destPath string, isDataDir bool, totalExtracted *int64) error {
	if hdr.Size < 0 || hdr.Size > maxSnapshotFileSize {
		return fmt.Errorf("file %s exceeds maximum allowed size of %d MB", hdr.Name, maxSnapshotFileSize>>20)
	}
	remaining := maxSnapshotExtractBytes - *totalExtracted
	if remaining < 0 {
		return fmt.Errorf("archive exceeds maximum extracted size of %d MB", maxSnapshotExtractBytes>>20)
	}
	fileLimit := int64(maxSnapshotFileSize)
	if remaining < fileLimit {
		fileLimit = remaining
	}

	if err := os.MkdirAll(filepath.Dir(destPath), 0700); err != nil {
		return fmt.Errorf("create temp subdir: %w", err)
	}
	if lfi, lerr := os.Lstat(destPath); lerr == nil && lfi.Mode()&fs.ModeSymlink != 0 {
		_ = os.Remove(destPath)
	}
	perm := sanitizeTarPerm(hdr.FileInfo().Mode(), false, isDataDir)
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	written, copyErr := io.Copy(out, io.LimitReader(tr, fileLimit+1))
	closeErr := out.Close()
	if copyErr != nil {
		return fmt.Errorf("write temp file: %w", copyErr)
	}
	if written > maxSnapshotFileSize {
		return fmt.Errorf("file %s exceeds maximum allowed size of %d MB", hdr.Name, maxSnapshotFileSize>>20)
	}
	*totalExtracted += written
	if *totalExtracted > maxSnapshotExtractBytes {
		return fmt.Errorf("archive exceeds maximum extracted size of %d MB", maxSnapshotExtractBytes>>20)
	}
	if closeErr != nil {
		return fmt.Errorf("close temp file: %w", closeErr)
	}
	return nil
}

func (s *SnapshotService) shouldKeepExtraTargetFile(targetDir, targetPath, xrayRoot string, d fs.DirEntry) bool {
	lower := strings.ToLower(d.Name())
	if strings.HasSuffix(lower, ".dat") || strings.HasSuffix(lower, ".mmdb") || strings.HasSuffix(lower, ".metadb") {
		return true
	}
	if xrayRoot != "" && canonicalDir(filepath.Dir(targetPath)) == xrayRoot && guardXrayRootName(targetPath) != nil {
		return true
	}
	if d.Type()&fs.ModeSymlink != 0 {
		_, ok := internalSymlinkRel(targetDir, targetPath)
		return !ok
	}
	if fi, err := d.Info(); err == nil && fi.Size() > maxSnapshotFileSize {
		return true
	}
	return false
}

// pruneExtraTargetFiles удаляет из каталога конфигурации ядра обычные файлы и
// внутренние симлинки, которых не было в снимке (например, 05_routing.json или
// profiles/xcp-main.yaml, появившиеся после создания снимка). Защищённые базы
// данных, внешние симлинки, крупные файлы и стоп-список Xray не трогаются.
func (s *SnapshotService) pruneExtraTargetFiles(srcSubDir, targetDir, xrayRoot string) error {
	if _, err := os.Stat(targetDir); os.IsNotExist(err) {
		return nil
	}
	return filepath.WalkDir(targetDir, func(targetPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if utils.IsLegacyArchivePath(s.dataDir, targetPath) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if s.shouldKeepExtraTargetFile(targetDir, targetPath, xrayRoot, d) {
			return nil
		}
		rel, err := filepath.Rel(targetDir, targetPath)
		if err != nil {
			return nil
		}
		if _, lerr := os.Lstat(filepath.Join(srcSubDir, rel)); os.IsNotExist(lerr) {
			if rmErr := os.Remove(targetPath); rmErr != nil && !os.IsNotExist(rmErr) {
				return rmErr
			}
		}
		return nil
	})
}

func (s *SnapshotService) applySnapshotDir(srcSubDir, targetDir, xrayRoot string, skipped *[]string) error {
	if filepath.Clean(targetDir) != filepath.Clean(s.dataDir) {
		if err := s.pruneExtraTargetFiles(srcSubDir, targetDir, xrayRoot); err != nil {
			return err
		}
	}
	isDataDir := filepath.Clean(targetDir) == filepath.Clean(s.dataDir)
	return filepath.WalkDir(srcSubDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return s.applySnapshotEntry(srcSubDir, targetDir, xrayRoot, isDataDir, path, d, skipped)
	})
}

func (s *SnapshotService) applySnapshotEntry(srcSubDir, targetDir, xrayRoot string, isDataDir bool, path string, d fs.DirEntry, skipped *[]string) error {
	rel, err := filepath.Rel(srcSubDir, path)
	if err != nil {
		return err
	}
	targetPath := filepath.Join(targetDir, rel)
	if utils.IsLegacyArchivePath(s.dataDir, targetPath) {
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}
	if isDataDir && isProtectedDataRel(rel) {
		if d.IsDir() {
			return filepath.SkipDir
		}
		return nil
	}
	if d.IsDir() {
		fi, infoErr := d.Info()
		mode := fs.FileMode(0755)
		if infoErr == nil {
			mode = fi.Mode()
		}
		perm := sanitizeTarPerm(mode, true, isDataDir)
		if rel == "." {
			return os.MkdirAll(targetPath, perm)
		}
		return ensureRestoredDir(targetPath, perm)
	}
	if xrayRoot != "" && canonicalDir(filepath.Dir(targetPath)) == xrayRoot && guardXrayRootName(targetPath) != nil {
		*skipped = append(*skipped, filepath.Base(targetPath))
		return nil
	}
	parentPerm := fs.FileMode(0755)
	if isDataDir {
		parentPerm = 0700
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), parentPerm); err != nil {
		return err
	}
	if d.Type()&fs.ModeSymlink != 0 {
		return s.writeRestoredSymlink(path, targetPath)
	}
	fi, err := d.Info()
	if err != nil {
		return err
	}
	return writeRestoredFile(path, targetPath, sanitizeTarPerm(fi.Mode(), false, isDataDir))
}

func ensureRestoredDir(targetPath string, perm fs.FileMode) error {
	if lfi, lerr := os.Lstat(targetPath); lerr == nil && !lfi.IsDir() {
		if err := os.Remove(targetPath); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(targetPath, perm); err != nil {
		return err
	}
	return os.Chmod(targetPath, perm)
}

func (s *SnapshotService) writeRestoredSymlink(srcPath, targetPath string) error {
	linkTarget, err := os.Readlink(srcPath)
	if err != nil {
		return err
	}
	resolvedDest := filepath.Clean(filepath.Join(filepath.Dir(targetPath), linkTarget))
	if utils.IsLegacyArchivePath(s.dataDir, resolvedDest) {
		return nil
	}
	if lfi, lerr := os.Lstat(targetPath); lerr == nil {
		if lfi.IsDir() {
			return fmt.Errorf("target %s is a directory", targetPath)
		}
		if err := os.Remove(targetPath); err != nil {
			return err
		}
	}
	return os.Symlink(linkTarget, targetPath)
}

// writeRestoredFile атомарно переносит файл из архива снимка в targetPath.
// Если на месте цели сейчас симлинк (например, config.yaml -> profiles/xcp.yaml),
// он снимается до вызова AtomicWriteFile, чтобы не перезаписать целевой файл
// симлинка и не оставить симлинк вместо обычного файла.
func writeRestoredFile(srcPath, targetPath string, perm fs.FileMode) error {
	if lfi, lerr := os.Lstat(targetPath); lerr == nil && lfi.Mode()&fs.ModeSymlink != 0 {
		if err := os.Remove(targetPath); err != nil {
			return err
		}
	}
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return err
	}
	return utils.AtomicWriteFile(targetPath, data, perm)
}

// SaveUploaded receives a reader for a tar.gz upload, limits it to 10 MB,
// and saves it to the snapshots directory with 0600 permissions.
func (s *SnapshotService) SaveUploaded(r io.Reader, filename string) (SnapshotMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.ensureDir(); err != nil {
		return SnapshotMeta{}, fmt.Errorf("snapshots dir: %w", err)
	}

	id := time.Now().Format("20060102-150405")
	baseID := id
	for i := 1; ; i++ {
		if _, err := os.Lstat(s.archivePath(id)); os.IsNotExist(err) {
			break
		}
		id = fmt.Sprintf("%s-%d", baseID, i)
	}
	archivePath := s.archivePath(id)

	f, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return SnapshotMeta{}, fmt.Errorf("create archive: %w", err)
	}
	closed := false
	defer func() {
		// Аварийный путь: ошибка записи уже возвращена вызывающему, повторное закрытие её не меняет.
		if !closed {
			_ = f.Close()
		}
	}()

	// Limit to maxSnapshotArchiveBytes (10 MB)
	limitReader := io.LimitReader(r, maxSnapshotArchiveBytes)
	written, err := io.Copy(f, limitReader)
	if err != nil {
		closed = true
		_ = f.Close()
		os.Remove(archivePath)
		return SnapshotMeta{}, fmt.Errorf("write archive: %w", err)
	}

	// Check if we hit the limit: if there is more data in r
	var oneByte [1]byte
	if n, _ := r.Read(oneByte[:]); n > 0 {
		closed = true
		_ = f.Close()
		os.Remove(archivePath)
		return SnapshotMeta{}, fmt.Errorf("uploaded file exceeds maximum size of %d MB", maxSnapshotArchiveBytes>>20)
	}

	closed = true
	if err := f.Close(); err != nil {
		os.Remove(archivePath)
		return SnapshotMeta{}, fmt.Errorf("close archive: %w", err)
	}

	meta := SnapshotMeta{
		ID:        id,
		Label:     "Загружен: " + filename,
		CreatedAt: time.Now().Unix(),
		SizeBytes: written,
	}

	if err := s.saveMeta(id, meta); err != nil {
		os.Remove(archivePath)
		return SnapshotMeta{}, err
	}

	return meta, nil
}

// Delete removes a snapshot archive and its metadata.
func (s *SnapshotService) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Sanitize id: only alphanumeric + dash
	for _, c := range id {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '-') {
			return fmt.Errorf("invalid snapshot id")
		}
	}
	if _, err := s.ArchivePath(id); err != nil {
		return err
	}
	os.Remove(s.archivePath(id))
	os.Remove(s.metaPath(id))
	return nil
}
