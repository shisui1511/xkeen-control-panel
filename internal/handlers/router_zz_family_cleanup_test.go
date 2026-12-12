//go:build router

// router-area: dns

package handlers

import (
	"testing"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
)

// TestRouterZZFamilyCleanup снимает оставшуюся общую подготовку семейств в конце
// запуска пакета handlers (D-10, D-14). Флаг остановки сессии не проверяет.
func TestRouterZZFamilyCleanup(t *testing.T) {
	routertest.Slow(t, "снятие общей подготовки семейств (перезапуск ядра при выходе)")
	routertest.CleanupAllFamilies(t)
}
