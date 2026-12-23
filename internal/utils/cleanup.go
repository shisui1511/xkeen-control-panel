package utils

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultMaxAtomicAge — возраст осиротевшего временного файла atomic-*,
	// после которого он безопасно удаляется при старте панели.
	DefaultMaxAtomicAge = 10 * time.Minute
	// DefaultMaxRestoreAge — возраст осиротевшего каталога restore-* во временной
	// директории, после которого он удаляется при старте панели.
	DefaultMaxRestoreAge = time.Hour
)

func cleanupAtomicFilesInDir(dir string, now time.Time, maxAge time.Duration) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "atomic-") {
			continue
		}
		// Не трогаем каталоги и симлинки: только обычные файлы atomic-*.
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || now.Sub(info.ModTime()) <= maxAge {
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err == nil {
			removed++
		}
	}
	return removed
}

func cleanupRestoreDirs(tmpDir string, now time.Time, maxAge time.Duration) int {
	if tmpDir == "" {
		return 0
	}
	cleanTmp := filepath.Clean(tmpDir)
	entries, err := os.ReadDir(cleanTmp)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "restore-") {
			continue
		}
		// Только реальные каталоги (не симлинки и не файлы).
		if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || now.Sub(info.ModTime()) <= maxAge {
			continue
		}
		if err := os.RemoveAll(filepath.Join(cleanTmp, name)); err == nil {
			removed++
		}
	}
	return removed
}

// CleanupStaleTempFiles удаляет при старте панели осиротевшие временные артефакты:
//   - обычные файлы с префиксом "atomic-" старше maxAtomicAge в переданных рабочих
//     каталогах dirs (остаются, если процесс погиб по дедлайну остановки на fsync);
//   - каталоги с префиксом "restore-" старше maxRestoreAge в tmpDir (остаются
//     после аварийно прерванного восстановления снимка).
//
// Симлинки и свежие файлы не трогаются; ошибки чтения отдельных каталогов не
// прерывают обход. Возвращает число удалённых артефактов.
func CleanupStaleTempFiles(dirs []string, tmpDir string, maxAtomicAge, maxRestoreAge time.Duration) int {
	if maxAtomicAge <= 0 {
		maxAtomicAge = DefaultMaxAtomicAge
	}
	if maxRestoreAge <= 0 {
		maxRestoreAge = DefaultMaxRestoreAge
	}

	now := time.Now()
	removed := 0
	seen := make(map[string]bool, len(dirs))

	for _, rawDir := range dirs {
		if rawDir == "" {
			continue
		}
		dir := filepath.Clean(rawDir)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		removed += cleanupAtomicFilesInDir(dir, now, maxAtomicAge)
	}

	removed += cleanupRestoreDirs(tmpDir, now, maxRestoreAge)

	if removed > 0 {
		log.Printf("[cleanup] removed %d stale temp artifact(s)", removed)
	}
	return removed
}
