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

		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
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
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			if now.Sub(info.ModTime()) <= maxAtomicAge {
				continue
			}
			if err := os.Remove(filepath.Join(dir, name)); err == nil {
				removed++
			}
		}
	}

	if tmpDir != "" {
		cleanTmp := filepath.Clean(tmpDir)
		if entries, err := os.ReadDir(cleanTmp); err == nil {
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
				if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
					continue
				}
				if now.Sub(info.ModTime()) <= maxRestoreAge {
					continue
				}
				if err := os.RemoveAll(filepath.Join(cleanTmp, name)); err == nil {
					removed++
				}
			}
		}
	}

	if removed > 0 {
		log.Printf("[cleanup] removed %d stale temp artifact(s)", removed)
	}
	return removed
}
