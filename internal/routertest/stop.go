//go:build router

package routertest

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const (
	// StopFileName — имя файла-флага мягкой остановки сессии в $XCP_RT_WORKDIR (D-14).
	StopFileName = "stop"
	// StopSkipMessage — текст пропуска следующих тестов при мягкой остановке сессии.
	// По нему scripts/router/session.mjs отличает штатный пропуск после флага stop
	// от неожиданного SKIP.
	StopSkipMessage = "сессия остановлена"
)

var (
	stopMu       sync.Mutex
	startedRoots = map[string]bool{}
)

// stopRequested проверяет файл-флаг мягкой остановки сессии $XCP_RT_WORKDIR/stop (D-14).
// Уже начатый корневой тест (и все его подтесты и t.Cleanup) защищён картой startedRoots,
// чтобы появившийся на диске флаг не обрывал уборку текущего теста. Новые корневые тесты
// пропускаются через t.Skip(StopSkipMessage); TestRouterZZFamilyCleanup эту проверку не зовёт.
func stopRequested(t testing.TB) {
	t.Helper()
	root, _, _ := strings.Cut(t.Name(), "/")

	stopMu.Lock()
	if startedRoots[root] {
		stopMu.Unlock()
		return
	}
	dir := os.Getenv("XCP_RT_WORKDIR")
	if dir != "" {
		if _, err := os.Stat(filepath.Join(dir, StopFileName)); err == nil {
			stopMu.Unlock()
			t.Skip(StopSkipMessage)
			return
		}
	}
	startedRoots[root] = true
	stopMu.Unlock()
}
