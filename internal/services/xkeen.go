package services

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// RestartLogEntry records one service lifecycle event.
type RestartLogEntry struct {
	Timestamp int64  `json:"timestamp"`
	Action    string `json:"action"` // "start", "stop", "restart", "switch_kernel"
	Success   bool   `json:"success"`
	ExitCode  int    `json:"exit_code"`
	Output    string `json:"output"` // last 50 lines of combined stdout+stderr
}

// xkeenRestartWindow is the grace window during Restart and SwitchKernel (D-06).
const xkeenRestartWindow = 60 * time.Second

type XKeenService struct {
	BinaryPath string
	// InitScript — init-скрипт XKeen; пусто — /opt/etc/init.d/S05xkeen
	InitScript string
	dataDir    string
	logMu      sync.Mutex
	restartLog []RestartLogEntry

	stateMu             sync.Mutex
	intentionalStop     bool
	inRestartUntil      time.Time
	restartPrevPID      int
	restartTargetKernel string
	// processStates возвращает состояния процессов ядер из /proc (подключается в
	// main.go к kernelSvc.ProcessStates) для сверки целевого ядра и смены PID.
	processStates func() []KernelProcessState
	// controllerReady проверяет готовность сокета контроллера активного ядра
	// (для досрочного снятия окна InRestart при подтверждённом новом PID).
	controllerReady func() bool
	// beforeLifecycleHook вызывается строго до Stop/Restart/SwitchKernel
	// (например, чтобы успеть снять финальную дельту счётчиков Xray).
	beforeLifecycleHook func()
	// lifecycleHook вызывается после любого Start/Stop/Restart/SwitchKernel
	// (при любом исходе): кэш статуса помечается устаревшим
	lifecycleHook func()
	now           func() time.Time

	// statusRun — замок (семафор на один слот), который сериализует
	// `xkeen -status` во всём процессе: цикл кэша, сторожевой таймер и
	// пост-проверки start/restart не порождают второй процесс, пока предыдущий
	// не завершился. Канал, а не sync.Mutex: ожидание замка прерывается отменой
	// ctx (StatusContext). Под замком не вызывать ничего, что снова зовёт Status.
	statusRun chan struct{}
}

// ErrXKeenNotInstalled — бинарник XKeen не найден, `xkeen -status` не запускался.
var ErrXKeenNotInstalled = errors.New("xkeen is not installed")

func NewXKeenService(binary, dataDir string) *XKeenService {
	svc := &XKeenService{
		BinaryPath: binary,
		dataDir:    dataDir,
		now:        time.Now,
		statusRun:  make(chan struct{}, 1),
	}
	svc.loadRestartLog()
	return svc
}

// --- Restart log ---

func (s *XKeenService) restartLogPath() string {
	dir := filepath.Join(s.dataDir, "data")
	_ = os.MkdirAll(dir, 0755)
	return filepath.Join(dir, "restart_log.json")
}

func (s *XKeenService) loadRestartLog() {
	if s.dataDir == "" {
		return
	}
	data, err := os.ReadFile(s.restartLogPath())
	if err != nil {
		return
	}
	var entries []RestartLogEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return
	}
	s.restartLog = entries
}

func (s *XKeenService) saveRestartLog() {
	if s.dataDir == "" {
		return
	}
	data, err := json.Marshal(s.restartLog)
	if err != nil {
		return
	}
	if err := utils.AtomicWriteFile(s.restartLogPath(), data, 0600); err != nil {
		log.Printf("xkeen: failed to save restart log: %v", err)
	}
}

func (s *XKeenService) RecordAction(action, output string, err error) {
	exitCode := 0
	if err != nil {
		exitCode = 1
	}
	entry := RestartLogEntry{
		Timestamp: time.Now().Unix(),
		Action:    action,
		Success:   err == nil,
		ExitCode:  exitCode,
		Output:    lastNLines(output, 50),
	}
	s.logMu.Lock()
	s.restartLog = append(s.restartLog, entry)
	// Keep only last 100 entries
	if len(s.restartLog) > 100 {
		s.restartLog = s.restartLog[len(s.restartLog)-100:]
	}
	s.saveRestartLog()
	s.logMu.Unlock()
}

func (s *XKeenService) GetRestartLog() []RestartLogEntry {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	result := make([]RestartLogEntry, len(s.restartLog))
	copy(result, s.restartLog)
	return result
}

func lastNLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) <= n {
		return strings.TrimSpace(s)
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

// --- Service control ---

func (s *XKeenService) GetVersion() string {
	return s.GetVersionContext(context.Background())
}

// envWithXKeenForeground возвращает копию окружения с XKEEN_FOREGROUND=1.
// Если base == nil, используется os.Environ(). Существующие записи
// XKEEN_FOREGROUND=... заменяются без дублирования, чтобы XKeen 2.1/2.2 без TTY
// выполнял -start/-stop/-restart синхронно, без self-detach через start-stop-daemon -b.
func envWithXKeenForeground(base []string) []string {
	if base == nil {
		base = os.Environ()
	}
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, entry := range base {
		if strings.HasPrefix(entry, "XKEEN_FOREGROUND=") {
			if !replaced {
				out = append(out, "XKEEN_FOREGROUND=1")
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, "XKEEN_FOREGROUND=1")
	}
	return out
}

func trimRunePrefix(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[i:]
		}
		n--
	}
	return ""
}

// parseXKeenVersion извлекает короткий номер версии из вывода `xkeen -v`,
// поддерживая формат XKeen 2.0 ("  Версия XKeen 2.0 Beta (время сборки: ...)")
// и XKeen 2.1/2.2 с ANSI-последовательностями ("\n  XKeen 2.2 (время сборки: ...)").
func parseXKeenVersion(raw string) string {
	cleaned := utils.StripANSI(raw)
	var firstLine string
	for _, line := range strings.Split(cleaned, "\n") {
		trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if trimmed != "" {
			firstLine = trimmed
			break
		}
	}
	if firstLine == "" {
		return "unknown"
	}
	prefixes := []struct {
		lower string
		runes int
	}{
		{"версия xkeen ", len([]rune("версия xkeen "))},
		{"version xkeen ", len([]rune("version xkeen "))},
		{"версия ", len([]rune("версия "))},
		{"version ", len([]rune("version "))},
		{"xkeen ", len([]rune("xkeen "))},
	}
	for {
		lower := strings.ToLower(firstLine)
		matched := false
		for _, p := range prefixes {
			if strings.HasPrefix(lower, p.lower) {
				firstLine = strings.TrimSpace(trimRunePrefix(firstLine, p.runes))
				matched = true
				break
			}
		}
		if !matched {
			break
		}
	}
	if idx := strings.Index(firstLine, " ("); idx != -1 {
		firstLine = firstLine[:idx]
	}
	firstLine = strings.TrimSpace(firstLine)
	if firstLine == "" || strings.HasPrefix(firstLine, "(") {
		return "unknown"
	}
	return firstLine
}

// GetVersionContext — GetVersion с отменой: отмена ctx убивает `xkeen -v` и
// возвращает "unknown", не дожидаясь выхода процесса (остановка панели).
func (s *XKeenService) GetVersionContext(ctx context.Context) string {
	out, err := s.runArgs(ctx, 5*time.Second, "-v")
	if err != nil {
		return "unknown"
	}
	return parseXKeenVersion(out)
}

// Status запускает `xkeen -status` с таймаутом 5 с (сторожевой таймер и
// пост-проверки start/restart).
func (s *XKeenService) Status() (string, error) {
	return s.StatusWithTimeout(5 * time.Second)
}

// StatusWithTimeout запускает `xkeen -status` с заданным таймаутом. Одновременно
// выполняется не больше одного такого процесса: остальные вызовы ждут замок.
func (s *XKeenService) StatusWithTimeout(d time.Duration) (string, error) {
	return s.StatusContext(context.Background(), d)
}

// StatusContext — StatusWithTimeout с отменой: отмена ctx прерывает ожидание
// замка и убивает идущий `xkeen -status`, не дожидаясь выхода процесса. Так
// остановка панели не ждёт скрипт XKeen, который под записью на флешку читается
// с носителя секундами (сторожевой таймер и кэш статуса передают сюда ctx своего
// Stop). Замок после отмены освобождается сразу, хотя убитый процесс ещё может
// выходить: отмена бывает только при остановке сервиса.
func (s *XKeenService) StatusContext(ctx context.Context, d time.Duration) (string, error) {
	select {
	case s.statusRun <- struct{}{}:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	defer func() { <-s.statusRun }()
	out, err := s.runArgs(ctx, d, "-status")
	output := utils.StripANSI(out)
	if err != nil {
		return output, err
	}
	return strings.TrimSpace(output), nil
}

func (s *XKeenService) Start() (string, error) {
	s.stateMu.Lock()
	s.intentionalStop = false
	s.stateMu.Unlock()

	out, err := s.runWithTimeout("-start", 60*time.Second)
	s.RecordAction("start", out, err)
	s.runLifecycleHook()
	return out, err
}

func (s *XKeenService) Stop() (string, error) {
	s.runBeforeLifecycleHook()

	s.stateMu.Lock()
	s.intentionalStop = true
	s.inRestartUntil = time.Time{}
	s.restartPrevPID = 0
	s.restartTargetKernel = ""
	s.stateMu.Unlock()

	out, err := s.runWithTimeout("-stop", 60*time.Second)
	s.RecordAction("stop", out, err)
	s.runLifecycleHook()
	return out, err
}

func (s *XKeenService) Restart() (string, error) {
	s.runBeforeLifecycleHook()

	s.markRestartWindowFor("")

	out, err := s.runWithTimeout("-restart", 60*time.Second)
	s.RecordAction("restart", out, err)
	s.runLifecycleHook()
	return out, err
}

func (s *XKeenService) SwitchKernel(name string) (string, error) {
	if name != "xray" && name != "mihomo" {
		return "", fmt.Errorf("invalid kernel: %s", name)
	}

	s.runBeforeLifecycleHook()

	s.markRestartWindowFor(name)

	// В отличие от отвязанных -start/-stop/-restart, команды -xray/-mihomo
	// выполняются синхронно и сами останавливают прежнее ядро и выгружают правила.
	var out string
	var err error
	if name == "xray" {
		out, err = s.runWithTimeout("-xray", 90*time.Second)
	} else {
		out, err = s.runWithTimeout("-mihomo", 90*time.Second)
	}
	s.RecordAction("switch_kernel:"+name, out, err)
	s.runLifecycleHook()
	return out, err
}

// SetProcessStates подключает источник состояний процессов ядер из /proc
// (в main.go — kernelSvc.ProcessStates) для сверки целевого ядра и смены PID.
func (s *XKeenService) SetProcessStates(fn func() []KernelProcessState) {
	s.stateMu.Lock()
	s.processStates = fn
	s.stateMu.Unlock()
}

// SetControllerReady подключает проверку готовности сокета контроллера ядра
// для досрочного снятия окна InRestart при подтверждённом новом PID.
func (s *XKeenService) SetControllerReady(fn func() bool) {
	s.stateMu.Lock()
	s.controllerReady = fn
	s.stateMu.Unlock()
}

// currentRunningKernelSnapshot возвращает имя единственного запущенного ядра и
// его PID по processStates; при конфликте или отсутствии процессов возвращает "", 0.
func (s *XKeenService) currentRunningKernelSnapshot(target string) (kernel string, pid int, hasSource bool) {
	s.stateMu.Lock()
	fn := s.processStates
	s.stateMu.Unlock()
	if fn == nil {
		return "", 0, false
	}
	states := fn()
	var running []KernelProcessState
	for _, st := range states {
		if st.Status == "running" && st.PID > 0 {
			running = append(running, st)
		}
	}
	if target != "" {
		for _, st := range running {
			if st.Name == target {
				return st.Name, st.PID, true
			}
		}
		return target, 0, true
	}
	if len(running) == 1 {
		return running[0].Name, running[0].PID, true
	}
	return "", 0, true
}

func (s *XKeenService) markRestartWindowFor(target string) {
	resolvedTarget := target
	if resolvedTarget == "" {
		resolvedTarget = s.ConfiguredKernel()
	}
	kernel, prevPID, _ := s.currentRunningKernelSnapshot(resolvedTarget)
	if resolvedTarget == "" {
		resolvedTarget = kernel
	}
	s.stateMu.Lock()
	s.intentionalStop = false
	s.inRestartUntil = s.now().Add(xkeenRestartWindow)
	s.restartPrevPID = prevPID
	s.restartTargetKernel = resolvedTarget
	s.stateMu.Unlock()
}

// MarkRestartWindow открывает окно планового перезапуска ядра (до
// xkeenRestartWindow = 60 с) с фиксацией прежнего PID — для консольных команд
// и переключения прикладных флагов XKeen, перезапускающих ядро.
func (s *XKeenService) MarkRestartWindow() {
	s.markRestartWindowFor("")
}

// MarkRestartWindowFor открывает окно планового перезапуска с явно заданным
// целевым ядром ("xray" или "mihomo") — для консольных команд переключения
// ядра (-xray / -mihomo), где ConfiguredKernel() до запуска ещё хранит прежнее ядро.
func (s *XKeenService) MarkRestartWindowFor(target string) {
	s.markRestartWindowFor(target)
}

// ClearRestartWindow досрочно закрывает окно планового перезапуска (например,
// при немедленной ошибке команды до перезапуска ядра).
func (s *XKeenService) ClearRestartWindow() {
	s.stateMu.Lock()
	s.inRestartUntil = time.Time{}
	s.restartPrevPID = 0
	s.restartTargetKernel = ""
	s.stateMu.Unlock()
}

// SetBeforeLifecycleHook задаёт колбэк, вызываемый перед Stop, Restart и
// SwitchKernel строго до запуска xkeen. Колбэк вызывается вне stateMu.
func (s *XKeenService) SetBeforeLifecycleHook(fn func()) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.beforeLifecycleHook = fn
}

func (s *XKeenService) runBeforeLifecycleHook() {
	s.stateMu.Lock()
	hook := s.beforeLifecycleHook
	s.stateMu.Unlock()
	if hook != nil {
		hook()
	}
}

// SetLifecycleHook задаёт колбэк, вызываемый после Start, Stop, Restart и
// SwitchKernel независимо от результата. Колбэк вызывается вне stateMu.
func (s *XKeenService) SetLifecycleHook(fn func()) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.lifecycleHook = fn
}

func (s *XKeenService) runLifecycleHook() {
	s.stateMu.Lock()
	hook := s.lifecycleHook
	s.stateMu.Unlock()
	if hook != nil {
		hook()
	}
}

// MarkIntentionalStop помечает остановку ядра намеренной без вызова `xkeen -stop`
// (остановка конкретного ядра сигналом или консольная команда -stop). Сторожевой
// таймер считает такую остановку плановой, а при активных правилах TPROXY —
// инцидентом, как и после Stop().
func (s *XKeenService) MarkIntentionalStop() {
	s.stateMu.Lock()
	s.intentionalStop = true
	s.inRestartUntil = time.Time{}
	s.restartPrevPID = 0
	s.restartTargetKernel = ""
	s.stateMu.Unlock()
}

// NotifyLifecycle вызывает хук жизненного цикла (сброс кэшей статуса и активного
// ядра) для действий, выполненных мимо Start/Stop/Restart/SwitchKernel.
func (s *XKeenService) NotifyLifecycle() {
	s.runLifecycleHook()
}

// IntentionalStop reports whether the kernel was stopped intentionally via panel Stop() (D-01).
// Read by WatchdogService to distinguish planned downtime from crashes.
func (s *XKeenService) IntentionalStop() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.intentionalStop
}

// InRestart reports whether a planned restart window (Restart / SwitchKernel /
// MarkRestartWindow) is currently active (D-06). Верхняя граница — 60 с
// (xkeenRestartWindow); если подключён processStates, операция XKeen уже
// завершилась, подтверждён новый PID целевого ядра и (для Mihomo) готов сокет
// контроллера, окно снимается досрочно.
func (s *XKeenService) InRestart() bool {
	s.stateMu.Lock()
	until := s.inRestartUntil
	if until.IsZero() || !s.now().Before(until) {
		s.stateMu.Unlock()
		return false
	}
	procStates := s.processStates
	ctrlReady := s.controllerReady
	target := s.restartTargetKernel
	prevPID := s.restartPrevPID
	s.stateMu.Unlock()

	if procStates == nil || xkeenLifecycleRunning() {
		return true
	}
	if !restartTargetReady(procStates(), ctrlReady, target, prevPID) {
		return true
	}

	// Новый PID целевого ядра подтверждён и контроллер готов: снимаем окно досрочно,
	// не затирая возможное новое окно, открытое параллельно.
	s.stateMu.Lock()
	if s.inRestartUntil.Equal(until) {
		s.inRestartUntil = time.Time{}
		s.restartPrevPID = 0
		s.restartTargetKernel = ""
	}
	s.stateMu.Unlock()
	return false
}

func restartTargetReady(states []KernelProcessState, ctrlReady func() bool, target string, prevPID int) bool {
	var running []KernelProcessState
	for _, st := range states {
		if st.Status == "running" && st.PID > 0 {
			running = append(running, st)
		}
	}
	// Конфликт или процесс ещё не запущен — окно остаётся активным.
	if len(running) != 1 {
		return false
	}
	cur := running[0]
	if target != "" && cur.Name != target {
		return false
	}
	if prevPID > 0 && cur.PID == prevPID {
		return false
	}
	return cur.Name != "mihomo" || (ctrlReady != nil && ctrlReady())
}

// ClearIntentionalStop resets the intentional stop flag (D-03, D-07).
// Called by WatchdogService when interception rules are detected during stopped state
// or when the kernel recovers to healthy state.
func (s *XKeenService) ClearIntentionalStop() {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	s.intentionalStop = false
}

// ValidateXrayConfig inspects the Xray config directory for outbound configuration quality.
// It scans 04_outbounds*.json files and warns if no real proxy protocols are found.
// Always returns Valid=true and nil error (Xray has only warnings per design).
func (s *XKeenService) ValidateXrayConfig(configDir string) (PreflightResult, error) {
	realProtocols := map[string]bool{
		"vless":       true,
		"vmess":       true,
		"trojan":      true,
		"shadowsocks": true,
		"socks":       true,
		"hysteria":    true,
		"http":        true,
		"wireguard":   true,
		"masque":      true,
	}

	pattern := filepath.Join(configDir, "04_outbounds*.json")
	files, err := filepath.Glob(pattern)
	if err != nil || len(files) == 0 {
		// No files found or glob error — treat as no real outbounds.
		return PreflightResult{
			Valid: true,
			Warnings: []PreflightIssue{
				{Code: "no_real_outbounds", Message: "no real proxy outbounds found in Xray config"},
			},
		}, nil
	}

	hasReal := false
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue // skip unreadable files silently
		}
		stripped := StripJSONComments(string(data))
		var obj map[string]interface{}
		if err := json.Unmarshal([]byte(stripped), &obj); err != nil {
			continue // skip unparseable files silently
		}
		outbounds, ok := obj["outbounds"].([]interface{})
		if !ok {
			continue
		}
		for _, item := range outbounds {
			entry, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			protocol, _ := entry["protocol"].(string)
			if realProtocols[protocol] {
				hasReal = true
				break
			}
		}
		if hasReal {
			break
		}
	}

	var warnings []PreflightIssue
	if !hasReal {
		warnings = append(warnings, PreflightIssue{
			Code:    "no_real_outbounds",
			Message: "no real proxy outbounds found in Xray config",
		})
	}

	return PreflightResult{
		Valid:    true,
		Warnings: warnings,
	}, nil
}

const defaultXKeenInitScript = "/opt/etc/init.d/S05xkeen"

var nameClientRe = regexp.MustCompile(`(?m)^\s*name_client="?(xray|mihomo)"?\s*$`)

// ConfiguredKernel — ядро, которое запускает XKeen (name_client в init-скрипте;
// `xkeen -xray`/`-mihomo` переписывают его). Пусто, если XKeen не настроен.
func (s *XKeenService) ConfiguredKernel() string {
	path := s.InitScript
	if path == "" {
		path = defaultXKeenInitScript
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if m := nameClientRe.FindSubmatch(data); m != nil {
		return string(m[1])
	}
	return ""
}

// SetProxyDNSLine меняет только строку proxy_dns init-скрипта XKeen
// (`xkeen -dns on|off`): ядро не перезапускается, правила перехвата XKeen
// перестраиваются при следующем старте ядра. Отмена ctx прерывает команду.
// Истории не пишет: её ведёт вызывающий (транзакция перехвата DNS).
func (s *XKeenService) SetProxyDNSLine(ctx context.Context, enabled bool) (string, error) {
	arg := "off"
	if enabled {
		arg = "on"
	}
	return s.runArgs(ctx, 30*time.Second, "-dns", arg)
}

func (s *XKeenService) runWithTimeout(action string, timeout time.Duration) (string, error) {
	return s.runWithTimeoutArgs(timeout, action)
}

// Installed сообщает, установлен ли XKeen (бинарник находится в PATH).
func (s *XKeenService) Installed() bool {
	return binaryAvailable(s.BinaryPath)
}

// binaryAvailable resolves a bare name ("xkeen" in config.json) through PATH
// exactly like exec.Command does; os.Stat would look in the working directory.
func binaryAvailable(path string) bool {
	_, err := exec.LookPath(path)
	return err == nil
}

func (s *XKeenService) isLocalhost() bool {
	// 1. If binary cannot be found
	if !binaryAvailable(s.BinaryPath) {
		// If we are running unit tests, only bypass if the path explicitly contains "xkeen-control-panel" or "local_dev"
		if flag.Lookup("test.v") != nil {
			return strings.Contains(s.BinaryPath, "xkeen-control-panel") || strings.Contains(s.BinaryPath, "local_dev")
		}
		return true
	}
	// 2. If binary path contains development directory names
	if strings.Contains(s.BinaryPath, "xkeen-control-panel") || strings.Contains(s.BinaryPath, "local_dev") {
		return true
	}
	return false
}

// Окно ожидания после таймаута start/restart: на нагруженном роутере (сразу
// после деплоя) скрипт XKeen укладывается в таймаут не всегда, а ядро при этом
// поднимается в фоне. Одиночная проверка статуса в этот момент давала ложную ошибку.
var (
	startGraceWindow   = 20 * time.Second
	startGraceInterval = 2 * time.Second
)

// kernelStartExpectation хранит снимок состояния ядра до запуска команды
// жизненного цикла (-start/-restart/-xray/-mihomo) для верификации итога.
type kernelStartExpectation struct {
	check         bool
	hasProcStates bool
	targetKernel  string
	prevPID       int
	requireNewPID bool
}

func (s *XKeenService) captureStartExpectation(args []string) kernelStartExpectation {
	var exp kernelStartExpectation
	for _, arg := range args {
		switch arg {
		case "-start":
			exp.check = true
		case "-restart":
			exp.check = true
			exp.requireNewPID = true
		case "-xray":
			exp.check = true
			exp.targetKernel = "xray"
		case "-mihomo":
			exp.check = true
			exp.targetKernel = "mihomo"
		}
	}
	if !exp.check {
		return exp
	}
	if exp.targetKernel == "" {
		exp.targetKernel = s.ConfiguredKernel()
	}
	kernel, prevPID, hasSource := s.currentRunningKernelSnapshot(exp.targetKernel)
	exp.hasProcStates = hasSource
	exp.prevPID = prevPID
	if exp.targetKernel == "" {
		exp.targetKernel = kernel
	}
	return exp
}

// confirmTargetKernelStarted проверяет по /proc и `xkeen -status`, что запущено
// именно целевое ядро (без конфликта двух ядер) и для `-restart` его PID
// действительно сменился. Без processStates подтверждение невозможно (false):
// ошибка или таймаут команды никогда не маскируются на nil без факта.
func (s *XKeenService) confirmTargetKernelStarted(ctx context.Context, exp kernelStartExpectation) bool {
	if !exp.check || !exp.hasProcStates {
		return false
	}
	s.stateMu.Lock()
	fn := s.processStates
	s.stateMu.Unlock()
	if fn == nil {
		return false
	}
	states := fn()
	var running []KernelProcessState
	for _, st := range states {
		if st.Status == "running" && st.PID > 0 {
			running = append(running, st)
		}
	}
	if len(running) != 1 {
		return false
	}
	cur := running[0]
	target := exp.targetKernel
	if target == "" {
		target = s.ConfiguredKernel()
	}
	if target != "" && cur.Name != target {
		return false
	}
	if exp.requireNewPID && exp.prevPID > 0 && cur.PID == exp.prevPID {
		return false
	}
	status, err := s.StatusContext(ctx, 5*time.Second)
	return err == nil && IsKernelStatusHealthy(status)
}

// waitTargetKernelHealthy опрашивает /proc и `xkeen -status` в пределах window,
// пока не будет подтверждено целевое ядро (и новый PID для -restart).
func (s *XKeenService) waitTargetKernelHealthy(ctx context.Context, exp kernelStartExpectation, window, interval time.Duration) bool {
	if !exp.check || !exp.hasProcStates {
		return false
	}
	deadline := time.Now().Add(window)
	for {
		if ctx.Err() != nil {
			return false
		}
		if s.confirmTargetKernelStarted(ctx, exp) {
			return true
		}
		if !time.Now().Add(interval).Before(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(interval):
		}
	}
}

func (s *XKeenService) runWithTimeoutArgs(timeout time.Duration, args ...string) (string, error) {
	return s.runArgs(context.Background(), timeout, args...)
}

// runArgs запускает xkeen с аргументами args и таймаутом timeout. Отмена ctx
// убивает процесс и сразу возвращает ctx.Err(): выхода процесса не ждёт — скрипт
// в непрерываемом ожидании носителя умрёт, когда чтение вернётся, а Wait в фоне
// его подберёт. Вывод при отмене не собирается, а scriptOutput запечатывается
// при любом выходе из runArgs. Отмена действует и после таймаута и выхода
// скрипта: ожидание выхода убитого процесса и остатка вывода (scriptOutputGrace)
// прерывается.
func (s *XKeenService) runArgs(ctx context.Context, timeout time.Duration, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if s.isLocalhost() {
		// For commands starting, stopping, or restarting services, return mock success
		isLifecycleCmd := false
		for _, arg := range args {
			if arg == "-start" || arg == "-stop" || arg == "-restart" || arg == "-xray" || arg == "-mihomo" {
				isLifecycleCmd = true
				break
			}
		}
		if isLifecycleCmd {
			log.Printf("xkeen: bypassing service lifecycle command %v on localhost (Rule #3)", args)
			return fmt.Sprintf("Bypassed service command %q on localhost (Rule #3)", strings.Join(args, " ")), nil
		}
	}

	// Команда жизненного цикла не начинается, пока работает вспомогательный запуск
	// бинарника ядра (XKeen принял бы его за запущенное ядро) или предыдущая
	// операция XKeen, ушедшая в фон (kernel_exec_gate.go).
	if isXKeenLifecycleCmdline(append([]string{"xkeen"}, args...)) {
		unlock, err := lockKernelLifecycleExec(ctx)
		if err != nil {
			return "", err
		}
		defer unlock()
	}

	// Фиксируем целевое ядро и прежний PID строго до старта команды, чтобы
	// никогда не маскировать ошибку/таймаут на nil без факта смены PID и целевого ядра.
	startExp := s.captureStartExpectation(args)

	// INVARIANT: no shell interpreter — exec.Command receives the binary path directly,
	// never via "sh -c", so action cannot trigger shell injection.
	cmd := exec.Command(s.BinaryPath, args...)
	cmd.Env = envWithXKeenForeground(nil)
	// Вывод идёт через собственный пайп: Wait не ждёт фоновое ядро,
	// унаследовавшее stdout, а ядро не получает SIGPIPE после выхода скрипта
	out, err := attachScriptOutput(cmd)
	if err != nil {
		return "", err
	}
	defer out.seal()

	err = cmd.Start()
	out.started()
	if err != nil {
		return "", err
	}

	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
	}()

	select {
	case <-ctx.Done():
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return "", ctx.Err()
	case <-time.After(timeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-done:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		output := utils.StripANSI(out.snapshot(ctx, scriptOutputGrace))
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if startExp.check && s.waitTargetKernelHealthy(ctx, startExp, startGraceWindow, startGraceInterval) {
			return output, nil
		}
		return output, fmt.Errorf("timeout exceeded")
	case err := <-done:
		output := utils.StripANSI(out.snapshot(ctx, scriptOutputGrace))
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		if err != nil && startExp.check && s.confirmTargetKernelStarted(ctx, startExp) {
			return output, nil
		}
		return output, err
	}
}
