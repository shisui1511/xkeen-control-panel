//go:build router

package routertest

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// ErrFamilySkip — sentinel-ошибка для штатных блокировок ядра (stopped, conflict) по D-16:
// Enter вызывает t.Skip без повторной переподготовки и без записи family-<name>.failed.
var ErrFamilySkip = errors.New("пропуск подготовки семейства")

// Family — общая идемпотентная подготовка семейства роутерных тестов (D-10, D-12, D-16).
// Verify, Prepare и Cleanup возвращают error и НЕ вызывают t.Fatal, чтобы Enter мог
// выполнить ровно одну переподготовку (Cleanup + Prepare) и записать family-<name>.failed
// после двух неудач подряд.
type Family struct {
	Name    string
	Verify  func(t testing.TB) error
	Prepare func(t testing.TB) error
	Cleanup func(t testing.TB) error

	active bool
	dirty  bool
}

var (
	familyMu        sync.Mutex
	familyRegistry  []*Family
	familyByName    = map[string]*Family{}
	familyInCleanup bool
)

// RegisterFamily регистрирует семейство в общем реестре (идемпотентно по имени).
func RegisterFamily(f *Family) {
	if f == nil || f.Name == "" {
		return
	}
	familyMu.Lock()
	defer familyMu.Unlock()
	if _, exists := familyByName[f.Name]; exists {
		return
	}
	familyByName[f.Name] = f
	familyRegistry = append(familyRegistry, f)
}

// FamilyStatePath возвращает путь к файлу состояния семейства $XCP_RT_WORKDIR/family-<name>.json.
func FamilyStatePath(t testing.TB, name string) string {
	t.Helper()
	return familyFilePath(t, name, ".json")
}

// FamilyFailedPath возвращает путь к маркеру двойного сбоя $XCP_RT_WORKDIR/family-<name>.failed.
func FamilyFailedPath(t testing.TB, name string) string {
	t.Helper()
	return familyFilePath(t, name, ".failed")
}

// ReadFamilyState читает JSON-состояние семейства из $XCP_RT_WORKDIR/family-<name>.json.
// При отсутствии файла возвращает (false, nil).
func ReadFamilyState[T any](t testing.TB, name string, out *T) (bool, error) {
	t.Helper()
	path := FamilyStatePath(t, name)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("чтение состояния семейства %s: %w", name, err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return false, fmt.Errorf("разбор состояния семейства %s: %w", name, err)
	}
	return true, nil
}

// WriteFamilyState атомарно записывает JSON-состояние семейства в $XCP_RT_WORKDIR/family-<name>.json.
func WriteFamilyState(t testing.TB, name string, v any) error {
	t.Helper()
	path := FamilyStatePath(t, name)
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("кодирование состояния семейства %s: %w", name, err)
	}
	return writeAtomicFile(path, raw)
}

// RemoveFamilyState удаляет файл состояния семейства $XCP_RT_WORKDIR/family-<name>.json.
func RemoveFamilyState(t testing.TB, name string) {
	t.Helper()
	_ = os.Remove(FamilyStatePath(t, name))
}

// MarkDirty помечает текущую подготовку семейства как нарушенную: следующий Enter
// выполнит Cleanup и повторную Prepare перед запуском теста.
func (f *Family) MarkDirty() {
	familyMu.Lock()
	f.dirty = true
	familyMu.Unlock()
}

// Enter обеспечивает готовность стенда для семейства f перед тестом (D-10, D-12, D-14, D-16).
func (f *Family) Enter(t *testing.T) {
	t.Helper()
	if f == nil || !validFamilyName(f.Name) {
		t.Fatalf("некорректное семейство подготовки")
	}
	stopRequested(t)
	RegisterFamily(f)
	ExitFamiliesExcept(t, f.Name)
	coverBegin(t)

	failedPath := FamilyFailedPath(t, f.Name)
	if reason, failed := readFailedReason(failedPath); failed {
		t.Fatalf("подготовка не сработала: %s — проверить состояние стенда и повторить после устранения блокировки", reason)
	}

	stateExists := fileExists(FamilyStatePath(t, f.Name))
	active, dirty := f.status()
	if f.tryReuse(t, active, dirty, stateExists) {
		return
	}

	err := f.runAttempt(t, dirty || active || stateExists)
	if f.finishAttempt(t, err) {
		return
	}

	t.Logf("семейство %s: подготовка не сработала (%v), повтор после уборки", f.Name, err)
	err = f.runAttempt(t, true)
	if f.finishAttempt(t, err) {
		return
	}

	if werr := writeFailedReason(failedPath, err); werr != nil {
		t.Logf("семейство %s: маркер %s не записан: %v", f.Name, failedPath, werr)
	}
	f.bestEffortCleanup(t)
	t.Fatalf("подготовка не сработала: %v — проверить состояние стенда и повторить после устранения блокировки", err)
}

// ExitFamiliesExcept снимает подготовку всех зарегистрированных семейств, кроме keep.
func ExitFamiliesExcept(t testing.TB, keep string) {
	t.Helper()
	targets := beginFamilyCleanup(keep)
	if targets == nil {
		return
	}
	defer endFamilyCleanup()

	cleaned := false
	for _, f := range targets {
		if f.exitIfActive(t) {
			cleaned = true
		}
	}
	if cleaned {
		coverResetIfActive(t)
	}
}

// CleanupAllFamilies снимает подготовку всех зарегистрированных семейств (вызывается из
// TestRouterZZFamilyCleanup). Флаг остановки сессии stop НЕ проверяет (D-14).
func CleanupAllFamilies(t *testing.T) {
	t.Helper()
	ExitFamiliesExcept(t, "")
}

func (f *Family) status() (active, dirty bool) {
	familyMu.Lock()
	active, dirty = f.active, f.dirty
	familyMu.Unlock()
	return active, dirty
}

func (f *Family) markActive(t *testing.T) {
	familyMu.Lock()
	f.active = true
	f.dirty = false
	familyMu.Unlock()
	t.Cleanup(func() {
		if t.Failed() {
			f.MarkDirty()
		}
	})
}

func (f *Family) tryReuse(t *testing.T, active, dirty, stateExists bool) bool {
	if (!active && !stateExists) || dirty || f.Verify == nil {
		return false
	}
	if err := f.Verify(t); err != nil {
		if errors.Is(err, ErrFamilySkip) {
			t.Skip(err.Error())
			return true
		}
		t.Logf("семейство %s: проверка готовности не прошла (%v), переподготовка", f.Name, err)
		return false
	}
	f.markActive(t)
	return true
}

func (f *Family) runAttempt(t *testing.T, cleanFirst bool) error {
	if cleanFirst {
		f.bestEffortCleanup(t)
	}
	if f.Prepare == nil {
		return nil
	}
	return f.Prepare(t)
}

func (f *Family) finishAttempt(t *testing.T, err error) bool {
	if err == nil {
		f.markActive(t)
		return true
	}
	if errors.Is(err, ErrFamilySkip) {
		t.Skip(err.Error())
		return true
	}
	return false
}

func (f *Family) bestEffortCleanup(t testing.TB) {
	if f.Cleanup != nil {
		if err := f.Cleanup(t); err != nil {
			t.Logf("семейство %s: уборка перед переподготовкой: %v", f.Name, err)
		}
	}
	RemoveFamilyState(t, f.Name)
	familyMu.Lock()
	f.active = false
	f.dirty = false
	familyMu.Unlock()
}

func (f *Family) exitIfActive(t testing.TB) bool {
	active, _ := f.status()
	statePath := optionalFamilyStatePath(f.Name)
	stateExists := statePath != "" && fileExists(statePath)
	if !active && !stateExists {
		return false
	}
	if f.Cleanup != nil {
		if err := f.Cleanup(t); err != nil {
			t.Errorf("уборка семейства %s: %v", f.Name, err)
		}
	}
	if statePath != "" {
		_ = os.Remove(statePath)
	}
	familyMu.Lock()
	f.active = false
	f.dirty = false
	familyMu.Unlock()
	return true
}

func beginFamilyCleanup(keep string) []*Family {
	familyMu.Lock()
	defer familyMu.Unlock()
	if familyInCleanup {
		return nil
	}
	familyInCleanup = true
	targets := make([]*Family, 0, len(familyRegistry))
	for _, f := range familyRegistry {
		if f.Name != keep {
			targets = append(targets, f)
		}
	}
	return targets
}

func endFamilyCleanup() {
	familyMu.Lock()
	familyInCleanup = false
	familyMu.Unlock()
}

func familyFilePath(t testing.TB, name, ext string) string {
	t.Helper()
	dir := os.Getenv("XCP_RT_WORKDIR")
	if dir == "" {
		t.Fatal("нет XCP_RT_WORKDIR: тест запускается только через make router-test")
	}
	if !validFamilyName(name) {
		t.Fatalf("недопустимое имя семейства %q: нужен [a-z0-9][a-z0-9_-]*", name)
	}
	return filepath.Join(dir, "family-"+name+ext)
}

func optionalFamilyStatePath(name string) string {
	dir := os.Getenv("XCP_RT_WORKDIR")
	if dir == "" || !validFamilyName(name) {
		return ""
	}
	return filepath.Join(dir, "family-"+name+".json")
}

func validFamilyName(name string) bool {
	if name == "" || name[0] == '-' || name[0] == '_' {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlpha := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '-' && c != '_' {
			return false
		}
	}
	return true
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func readFailedReason(path string) (string, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	reason := strings.TrimSpace(string(raw))
	if reason == "" {
		reason = "причина не записана"
	}
	return reason, true
}

func writeFailedReason(path string, cause error) error {
	msg := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(cause.Error()))
	if msg == "" {
		msg = "неизвестная ошибка"
	}
	return writeAtomicFile(path, []byte(msg+"\n"))
}

func writeAtomicFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".family-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(0o600)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmpName, path)
	}
	if err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}
