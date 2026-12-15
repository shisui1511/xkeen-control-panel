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

// maxSnapshotFileSize — предел размера одного файла в снимке. Restore отвергает
// архив с файлом крупнее предела, поэтому Create такие файлы в снимок не кладёт:
// иначе снимок создаётся, а восстановить его нельзя (например, из-за бэкапов
// бинарника панели в каталоге данных после обновления).
const maxSnapshotFileSize = 10 * 1024 * 1024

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

	f, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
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
	for _, d := range s.configDirs {
		if !utils.IsLegacyArchivePath(s.dataDir, d) {
			dirMap[filepath.Base(d)] = filepath.Clean(d)
		}
	}

	// 3. Extract to tmpRestoreDir with Zip Slip check
	cleanTmp := filepath.Clean(tmpRestoreDir)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar: %w", err)
		}
		if err := s.extractSnapshotEntry(tr, hdr, cleanTmp, dirMap); err != nil {
			return nil, err
		}
	}

	// 4. Validate structure: check that we have at least one valid folder
	entries, err := os.ReadDir(tmpRestoreDir)
	if err != nil {
		return nil, fmt.Errorf("read temp restore dir: %w", err)
	}
	hasValidFolder := false
	for _, entry := range entries {
		if entry.IsDir() {
			name := entry.Name()
			if _, ok := dirMap[name]; ok {
				hasValidFolder = true
				break
			}
		}
	}
	if !hasValidFolder {
		return nil, fmt.Errorf("invalid backup structure: no valid configuration directories found")
	}

	// 5. Copy files from temp directory to target directories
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
		if err := s.applySnapshotDir(name, srcSubDir, targetDir, xrayRoot, &skipped); err != nil {
			return nil, fmt.Errorf("restore directory %s: %w", name, err)
		}
	}

	sort.Strings(skipped)
	return skipped, nil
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

func (s *SnapshotService) extractSnapshotEntry(tr *tar.Reader, hdr *tar.Header, cleanTmp string, dirMap map[string]string) error {
	if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeDir && hdr.Typeflag != tar.TypeSymlink {
		return nil
	}
	if strings.Contains(hdr.Name, "..") {
		return fmt.Errorf("invalid path in archive (Zip Slip prevention)")
	}
	destPath := filepath.Join(cleanTmp, filepath.FromSlash(hdr.Name))
	cleanDest := filepath.Clean(destPath)
	if !strings.HasPrefix(cleanDest, cleanTmp+string(filepath.Separator)) && cleanDest != cleanTmp {
		return fmt.Errorf("invalid path in archive (Zip Slip prevention)")
	}
	rel, err := filepath.Rel(cleanTmp, cleanDest)
	if err != nil {
		return err
	}
	base, rest, _ := strings.Cut(rel, string(filepath.Separator))
	if target, ok := dirMap[base]; ok && utils.IsLegacyArchivePath(s.dataDir, filepath.Join(target, rest)) {
		return nil
	}
	switch hdr.Typeflag {
	case tar.TypeDir:
		if err := os.MkdirAll(destPath, 0750); err != nil {
			return fmt.Errorf("create temp dir %s: %w", destPath, err)
		}
		return nil
	case tar.TypeSymlink:
		return s.extractSnapshotSymlink(hdr, cleanTmp, destPath, base, dirMap)
	default:
		return extractSnapshotRegFile(tr, hdr, destPath)
	}
}

func (s *SnapshotService) extractSnapshotSymlink(hdr *tar.Header, cleanTmp, destPath, base string, dirMap map[string]string) error {
	if hdr.Linkname == "" || filepath.IsAbs(hdr.Linkname) || base == "" {
		return fmt.Errorf("invalid symlink in archive (Zip Slip prevention)")
	}
	subRoot := filepath.Join(cleanTmp, base)
	linkDest := filepath.Clean(filepath.Join(filepath.Dir(destPath), filepath.FromSlash(hdr.Linkname)))
	if !strings.HasPrefix(linkDest, subRoot+string(filepath.Separator)) {
		return fmt.Errorf("invalid symlink in archive (Zip Slip prevention)")
	}
	if target, ok := dirMap[base]; ok {
		if relTarget, err := filepath.Rel(subRoot, linkDest); err == nil {
			if utils.IsLegacyArchivePath(s.dataDir, filepath.Join(target, relTarget)) {
				return nil
			}
		}
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0750); err != nil {
		return fmt.Errorf("create temp subdir: %w", err)
	}
	_ = os.Remove(destPath)
	if err := os.Symlink(filepath.FromSlash(hdr.Linkname), destPath); err != nil {
		return fmt.Errorf("create temp symlink: %w", err)
	}
	return nil
}

func extractSnapshotRegFile(tr *tar.Reader, hdr *tar.Header, destPath string) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0750); err != nil {
		return fmt.Errorf("create temp subdir: %w", err)
	}
	if hdr.Size > maxSnapshotFileSize {
		return fmt.Errorf("file %s exceeds maximum allowed size of 10 MB", hdr.Name)
	}
	if lfi, lerr := os.Lstat(destPath); lerr == nil && lfi.Mode()&fs.ModeSymlink != 0 {
		_ = os.Remove(destPath)
	}
	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, hdr.FileInfo().Mode().Perm())
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	if _, err := io.Copy(out, io.LimitReader(tr, maxSnapshotFileSize)); err != nil {
		_ = out.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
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

func (s *SnapshotService) applySnapshotDir(name, srcSubDir, targetDir, xrayRoot string, skipped *[]string) error {
	if filepath.Clean(targetDir) != filepath.Clean(s.dataDir) {
		if err := s.pruneExtraTargetFiles(srcSubDir, targetDir, xrayRoot); err != nil {
			return err
		}
	}
	isDataDir := name == filepath.Base(s.dataDir)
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
		return nil
	}
	if d.IsDir() {
		return ensureRestoredDir(targetPath)
	}
	if xrayRoot != "" && canonicalDir(filepath.Dir(targetPath)) == xrayRoot && guardXrayRootName(targetPath) != nil {
		*skipped = append(*skipped, filepath.Base(targetPath))
		return nil
	}
	if d.Type()&fs.ModeSymlink != 0 {
		return writeRestoredSymlink(path, targetPath)
	}
	fi, err := d.Info()
	if err != nil {
		return err
	}
	return writeRestoredFile(path, targetPath, fi.Mode().Perm())
}

func ensureRestoredDir(targetPath string) error {
	if lfi, lerr := os.Lstat(targetPath); lerr == nil && !lfi.IsDir() {
		if err := os.Remove(targetPath); err != nil {
			return err
		}
	}
	return os.MkdirAll(targetPath, 0750)
}

func writeRestoredSymlink(srcPath, targetPath string) error {
	linkTarget, err := os.Readlink(srcPath)
	if err != nil {
		return err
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

// writeRestoredFile копирует файл из архива снимка в targetPath. Если на месте
// цели сейчас симлинк (например, config.yaml -> profiles/xcp.yaml), он
// снимается перед открытием, чтобы не перезаписать целевой файл и не оставить
// симлинк вместо обычного файла.
func writeRestoredFile(srcPath, targetPath string, perm fs.FileMode) error {
	if lfi, lerr := os.Lstat(targetPath); lerr == nil && lfi.Mode()&fs.ModeSymlink != 0 {
		if err := os.Remove(targetPath); err != nil {
			return err
		}
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

// SaveUploaded receives a reader for a tar.gz upload, limits it to 15 MB,
// and saves it to the snapshots directory.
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

	f, err := os.OpenFile(archivePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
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

	// Limit to 15 MB
	limitReader := io.LimitReader(r, 15*1024*1024)
	written, err := io.Copy(f, limitReader)
	if err != nil {
		os.Remove(archivePath)
		return SnapshotMeta{}, fmt.Errorf("write archive: %w", err)
	}

	// Check if we hit the limit: if there is more data in r
	var oneByte [1]byte
	if n, _ := r.Read(oneByte[:]); n > 0 {
		os.Remove(archivePath)
		return SnapshotMeta{}, fmt.Errorf("uploaded file exceeds maximum size of 15 MB")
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
