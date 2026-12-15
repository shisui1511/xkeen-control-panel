package utils

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CleanupStaleTempFiles удаляет осиротевшие временные файлы atomic-* старше
// atomicMaxAge из перечисленных каталогов и временные каталоги restore-* старше
// restoreMaxAge из tmpDir. Вызывается однократно при старте панели.
func CleanupStaleTempFiles(dirs []string, tmpDir string, atomicMaxAge, restoreMaxAge time.Duration) {
	now := time.Now()
	removedFiles := 0
	for _, dir := range dirs {
		removedFiles += cleanupAtomicFilesInDir(dir, now, atomicMaxAge)
	}
	removedDirs := cleanupRestoreDirsInDir(tmpDir, now, restoreMaxAge)
	if removedFiles > 0 || removedDirs > 0 {
		log.Printf("Startup cleanup: removed %d stale atomic-* files and %d restore-* dirs", removedFiles, removedDirs)
	}
}

func cleanupAtomicFilesInDir(dir string, now time.Time, maxAge time.Duration) int {
	if dir == "" {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "atomic-") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if now.Sub(info.ModTime()) <= maxAge {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err == nil {
			removed++
		}
	}
	return removed
}

func cleanupRestoreDirsInDir(tmpDir string, now time.Time, maxAge time.Duration) int {
	if tmpDir == "" {
		return 0
	}
	entries, err := os.ReadDir(tmpDir)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "restore-") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.IsDir() {
			continue
		}
		if now.Sub(info.ModTime()) <= maxAge {
			continue
		}
		if err := os.RemoveAll(filepath.Join(tmpDir, entry.Name())); err == nil {
			removed++
		}
	}
	return removed
}
