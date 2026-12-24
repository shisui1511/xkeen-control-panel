package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const (
	// defaultConsoleTimeout — таймаут обычных команд Консоли (60 с).
	defaultConsoleTimeout = 60 * time.Second
	// longConsoleTimeout — расширенный таймаут для команд обновления и бэкапа/восстановления XKeen (180 с).
	longConsoleTimeout = 180 * time.Second
	// maxConsoleOutputBytes — верхний предел буферизации stdout/stderr команды консоли (512 КиБ).
	maxConsoleOutputBytes = 512 << 10
)

// longConsoleCommands — команды обновления/бэкапа/восстановления XKeen, которым
// требуется расширенный таймаут (180 с) на загрузку архивов и запись на флеш.
var longConsoleCommands = map[string]bool{
	"-uk auto": true,
	"-ug":      true,
	"-ux auto": true,
	"-um auto": true,
	"-channel": true,
	"-kb":      true,
	"-kbr":     true,
	"-xb":      true,
	"-xbr":     true,
	"-mb":      true,
	"-mbr":     true,
}

func consoleCommandTimeout(command string) time.Duration {
	if longConsoleCommands[command] {
		return longConsoleTimeout
	}
	return defaultConsoleTimeout
}

// CommandCategory represents a group of related commands
type CommandCategory struct {
	Name     string       `json:"name"`
	Commands []CommandDef `json:"commands"`
}

// CommandDef represents a single console command
type CommandDef struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Command     string   `json:"command"`
	Dangerous   bool     `json:"dangerous"`
	args        []string `json:"-"`
}

// diagCmd holds a hardcoded diagnostic command (binary + fixed args).
// Using a separate type prevents any user-supplied data from reaching exec.
type diagCmd struct {
	binary string
	args   []string
}

// diagnosticCommands maps internal diag keys to safe, hardcoded exec calls.
var diagnosticCommands = map[string]diagCmd{
	"__diag:ping":     {binary: "ping", args: []string{"-c", "4", "cloudflare.com"}},
	"__diag:curl":     {binary: "curl", args: []string{"-s", "--max-time", "5", "ifconfig.me"}},
	"__diag:tracert":  {binary: "traceroute", args: []string{"-m", "15", "cloudflare.com"}},
	"__diag:nslookup": {binary: "nslookup", args: []string{"openai.com"}},
}

// kernelLifecycleCommands — команды xkeen, которые запускают, останавливают,
// перезапускают или переключают ядро, меняют перехват DNS/IPv6/порты (скрипт
// перезапускает прокси) либо заменяют бинарники ядер. Они не должны идти
// параллельно с операциями жизненного цикла ядра из «Сервисов».
var kernelLifecycleCommands = map[string]bool{
	"-start":   true,
	"-stop":    true,
	"-restart": true,
	"-xray":    true,
	"-mihomo":  true,
	"-dns":     true,
	"-ipv6":    true,
	"-tp":      true,
	"-uk auto": true,
	"-ux auto": true,
	"-um auto": true,
	"-kbr":     true,
	"-xbr":     true,
	"-mbr":     true,
	// -ug перезапускает ядро и правит dat-файлы: не должна идти параллельно с
	// «Применить» и операциями ядра (в панели запуск из менеджера geodata идёт под
	// замком применения; консольная команда мимо менеджера берёт замок ядра).
	"-ug": true,
}

// IsKernelLifecycleCommand сообщает, что команда меняет состояние ядер и
// выполняется под общим замком жизненного цикла.
func IsKernelLifecycleCommand(command string) bool {
	return kernelLifecycleCommands[command]
}

// CommandResult represents the result of a command execution
type CommandResult struct {
	Success bool   `json:"success"`
	Output  string `json:"output"`
	Error   string `json:"error,omitempty"`
}

// ConsoleService executes XKeen commands and manages available commands
type ConsoleService struct {
	xkeenPath string
	mu        sync.Mutex
}

func NewConsoleService(xkeenPath string) *ConsoleService {
	return &ConsoleService{
		xkeenPath: xkeenPath,
	}
}

// GetCommands returns available commands grouped by category
func (s *ConsoleService) GetCommands() []CommandCategory {
	return []CommandCategory{
		{
			Name: "service",
			Commands: []CommandDef{
				{Name: "Start", Description: "Запуск прокси-клиента", Command: "-start", args: []string{"-start"}},
				{Name: "Stop", Description: "Остановка прокси-клиента", Command: "-stop", Dangerous: true, args: []string{"-stop"}},
				{Name: "Restart", Description: "Перезапуск прокси-клиента", Command: "-restart", args: []string{"-restart"}},
				{Name: "Status", Description: "Статус работы", Command: "-status", args: []string{"-status"}},
				{Name: "Toggle Auto", Description: "Вкл/Выкл автозапуск", Command: "-auto", args: []string{"-auto"}},
				{Name: "Diag", Description: "Выполнить диагностику", Command: "-diag", args: []string{"-diag"}},
				{Name: "Test Xray Config", Description: "Проверка конфигурации Xray", Command: "-xtest", args: []string{"-xtest"}},
				{Name: "Test Mihomo Config", Description: "Проверка конфигурации Mihomo", Command: "-mtest", args: []string{"-mtest"}},
				{Name: "Speed Balancer", Description: "Статус балансировщика скорости", Command: "-sb status", args: []string{"-sb", "status"}},
				{Name: "Switch Xray", Description: "Переключить на ядро Xray", Command: "-xray", Dangerous: true, args: []string{"-xray"}},
				{Name: "Switch Mihomo", Description: "Переключить на ядро Mihomo", Command: "-mihomo", Dangerous: true, args: []string{"-mihomo"}},
			},
		},
		{
			Name: "update",
			Commands: []CommandDef{
				{Name: "Update XKeen", Description: "Обновление XKeen (auto)", Command: "-uk auto", Dangerous: true, args: []string{"-uk", "auto"}},
				{Name: "Update Geo", Description: "Обновление GeoFile/GeoIPSET", Command: "-ug", Dangerous: true, args: []string{"-ug"}},
				{Name: "Update Xray", Description: "Обновление Xray (auto)", Command: "-ux auto", Dangerous: true, args: []string{"-ux", "auto"}},
				{Name: "Update Mihomo", Description: "Обновление Mihomo (auto)", Command: "-um auto", Dangerous: true, args: []string{"-um", "auto"}},
				{Name: "Channel", Description: "Переключить канал (Stable/Dev)", Command: "-channel", Dangerous: true, args: []string{"-channel"}},
			},
		},
		{
			Name: "backup",
			Commands: []CommandDef{
				{Name: "Backup XKeen", Description: "Создать резервную копию XKeen", Command: "-kb", args: []string{"-kb"}},
				{Name: "Restore XKeen", Description: "Восстановить XKeen", Command: "-kbr", Dangerous: true, args: []string{"-kbr"}},
				{Name: "Backup Xray", Description: "Создать резервную копию Xray", Command: "-xb", args: []string{"-xb"}},
				{Name: "Restore Xray", Description: "Восстановить Xray", Command: "-xbr", Dangerous: true, args: []string{"-xbr"}},
				{Name: "Backup Mihomo", Description: "Создать резервную копию Mihomo", Command: "-mb", args: []string{"-mb"}},
				{Name: "Restore Mihomo", Description: "Восстановить Mihomo", Command: "-mbr", Dangerous: true, args: []string{"-mbr"}},
			},
		},
		{
			Name: "network",
			Commands: []CommandDef{
				{Name: "Ports & Gateway", Description: "Порты, шлюз и протокол", Command: "-tp", args: []string{"-tp"}},
				{Name: "Toggle IPv6", Description: "Вкл/Выкл протокол IPv6", Command: "-ipv6", Dangerous: true, args: []string{"-ipv6"}},
				{Name: "Toggle DNS", Description: "Вкл/Выкл перенаправление DNS", Command: "-dns", Dangerous: true, args: []string{"-dns"}},
				{Name: "View Ports", Description: "Посмотреть проксируемые порты", Command: "-cp", args: []string{"-cp"}},
				{Name: "View Excl. Ports", Description: "Посмотреть исключенные порты", Command: "-cpe", args: []string{"-cpe"}},
				{Name: "PBR Status", Description: "Статус маршрутизации PBR", Command: "-pbr status", args: []string{"-pbr", "status"}},
				{Name: "PBR Codes", Description: "Коды и таблицы PBR", Command: "-pbr codes", args: []string{"-pbr", "codes"}},
				{Name: "Killswitch Status", Description: "Статус Killswitch", Command: "-killswitch status", args: []string{"-killswitch", "status"}},
			},
		},
		{
			Name: "system",
			Commands: []CommandDef{
				{Name: "Version", Description: "Версия XKeen", Command: "-v", args: []string{"-v"}},
				{Name: "Help", Description: "Справка XKeen", Command: "-h", args: []string{"-h"}},
				{Name: "About", Description: "О программе", Command: "-about", args: []string{"-about"}},
				{Name: "Entware Health", Description: "Проверка окружения Entware", Command: "-health", args: []string{"-health"}},
				{Name: "Open FDs", Description: "Открытые файловые дескрипторы", Command: "-cfd", args: []string{"-cfd"}},
			},
		},
		{
			Name: "diagnostic",
			Commands: []CommandDef{
				{Name: "Ping", Description: "ping cloudflare.com", Command: "__diag:ping"},
				{Name: "Public IP", Description: "curl ifconfig.me", Command: "__diag:curl"},
				{Name: "Traceroute", Description: "traceroute cloudflare.com", Command: "__diag:tracert"},
				{Name: "DNS Lookup", Description: "nslookup openai.com", Command: "__diag:nslookup"},
			},
		},
	}
}

// Execute runs an XKeen or diagnostic command with the default timeout and returns its output.
func (s *ConsoleService) Execute(command string) (*CommandResult, error) {
	return s.ExecuteContext(context.Background(), command)
}

// optBinTarPath — путь к GNU tar из Entware; если существует, для `xkeen -uk auto`
// каталог /opt/bin ставится перед /opt/usr/bin в PATH, чтобы избежать сбоя BusyBox tar.
var optBinTarPath = "/opt/bin/tar"

const busyboxTarHint = "Подсказка: распаковка архива завершилась с ошибкой BusyBox tar. Установите GNU tar командой `opkg update && opkg install tar` и повторите обновление XKeen (-uk auto)."

func consoleEnvWithOptBinFirst(baseEnv []string) []string {
	out := make([]string, 0, len(baseEnv)+1)
	foundPath := false
	for _, entry := range baseEnv {
		if strings.HasPrefix(entry, "PATH=") {
			foundPath = true
			raw := strings.TrimPrefix(entry, "PATH=")
			parts := strings.Split(raw, ":")
			rebuilt := []string{"/opt/bin"}
			for _, p := range parts {
				if p == "" || p == "/opt/bin" {
					continue
				}
				rebuilt = append(rebuilt, p)
			}
			out = append(out, "PATH="+strings.Join(rebuilt, ":"))
		} else {
			out = append(out, entry)
		}
	}
	if !foundPath {
		out = append(out, "PATH=/opt/bin:/opt/sbin:/opt/usr/bin:/usr/sbin:/usr/bin:/sbin:/bin")
	}
	return out
}

func hasBusyboxTarArchiveError(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "not found in archive") ||
		strings.Contains(lower, "нет ожидаемых xkeen/_xkeen")
}

type limitedConsoleBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedConsoleBuffer) Write(p []byte) (int, error) {
	total := len(p)
	rem := b.limit - b.buf.Len()
	if rem <= 0 {
		b.truncated = true
		return total, nil
	}
	if len(p) > rem {
		_, _ = b.buf.Write(p[:rem])
		b.truncated = true
		return total, nil
	}
	_, _ = b.buf.Write(p)
	return total, nil
}

func (b *limitedConsoleBuffer) String() string {
	s := b.buf.String()
	if b.truncated {
		return strings.TrimRight(s, "\n") + "\n...[output truncated]"
	}
	return s
}

type resolvedConsoleExec struct {
	binary        string
	args          []string
	isXKeen       bool
	prioritizeTar bool
}

func (s *ConsoleService) resolveConsoleExec(command string) (resolvedConsoleExec, bool) {
	if dc, ok := diagnosticCommands[command]; ok {
		return resolvedConsoleExec{
			binary: dc.binary,
			args:   append([]string(nil), dc.args...),
		}, true
	}
	args, ok := s.resolveXKeenArgs(command)
	if !ok {
		return resolvedConsoleExec{}, false
	}
	return resolvedConsoleExec{
		binary:        s.xkeenPath,
		args:          args,
		isXKeen:       true,
		prioritizeTar: command == "-uk auto",
	}, true
}

// ExecuteContext запускает разрешённую команду XKeen или диагностики в
// собственной группе процессов (Setpgid: true) с таймаутом (60 с для обычных
// команд, 180 с для команд обновления/бэкапа). При таймауте или отмене ctx
// принудительно завершает всю группу процессов (-pgid, SIGKILL) и не держит
// мьютекс консоли навечно.
func (s *ConsoleService) ExecuteContext(ctx context.Context, command string) (*CommandResult, error) {
	spec, ok := s.resolveConsoleExec(command)
	if !ok {
		return &CommandResult{
			Success: false,
			Error:   fmt.Sprintf("command %q is not allowed", command),
		}, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return &CommandResult{
			Success: false,
			Error:   err.Error(),
		}, nil
	}

	timeout := consoleCommandTimeout(command)
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var outStr, errStr string
	var err error
	if spec.isXKeen && IsKernelLifecycleCommand(command) {
		outStr, err = runConsoleLifecycleCommand(cmdCtx, spec)
	} else {
		cmd := buildConsoleCommand(cmdCtx, spec, false)
		stdout := &limitedConsoleBuffer{limit: maxConsoleOutputBytes}
		stderr := &limitedConsoleBuffer{limit: maxConsoleOutputBytes}
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		err = cmd.Run()
		outStr = stdout.String()
		errStr = stderr.String()
	}
	result := formatConsoleCommandResult(cmdCtx, command, timeout, outStr, errStr, err)
	appendBusyboxTarHint(command, result)
	return result, nil
}

func runConsoleLifecycleCommand(cmdCtx context.Context, spec resolvedConsoleExec) (string, error) {
	unlock, lockErr := lockKernelLifecycleExec(cmdCtx)
	if lockErr != nil {
		return "", lockErr
	}
	defer unlock()

	cmd := buildConsoleCommand(cmdCtx, spec, true)
	out, attachErr := attachLifecycleOutput(cmd)
	if attachErr != nil {
		return "", attachErr
	}
	defer out.close()

	if err := cmd.Start(); err != nil {
		out.started()
		return "", err
	}
	out.started()

	waitErr := cmd.Wait()
	rawOut, truncated := out.readHead(cmdCtx, maxConsoleOutputBytes)
	if truncated {
		rawOut = strings.TrimRight(rawOut, "\n") + "\n...[output truncated]"
	}
	return rawOut, waitErr
}

func buildConsoleCommand(cmdCtx context.Context, spec resolvedConsoleExec, isLifecycle bool) *exec.Cmd {
	// INVARIANT: binary и args берутся исключительно из фиксированного белого списка
	// diagnosticCommands / GetCommands(), без shell-интерполяции ("sh -c").
	cmd := exec.CommandContext(cmdCtx, spec.binary, spec.args...)
	if spec.isXKeen {
		var baseEnv []string
		if spec.prioritizeTar {
			if _, statErr := os.Stat(optBinTarPath); statErr == nil {
				baseEnv = consoleEnvWithOptBinFirst(os.Environ())
			}
		}
		cmd.Env = envWithXKeenForeground(baseEnv)
	}
	if !isLifecycle {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.WaitDelay = 2 * time.Second
		cmd.Cancel = func() error {
			if cmd.Process == nil {
				return nil
			}
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}
	return cmd
}

func formatConsoleCommandResult(cmdCtx context.Context, command string, timeout time.Duration, stdout, stderr string, err error) *CommandResult {
	cleanOut := utils.RedactSensitiveTextPreservePrivate(utils.StripANSI(stdout))
	cleanErr := utils.RedactSensitiveTextPreservePrivate(utils.StripANSI(stderr))
	result := &CommandResult{
		Output: cleanOut,
	}
	if err == nil {
		result.Success = true
		if cleanErr != "" {
			result.Output += "\n" + cleanErr
		}
		return result
	}
	result.Success = false
	result.Error = utils.RedactSensitiveTextPreservePrivate(utils.StripANSI(formatConsoleExecError(cmdCtx.Err(), command, timeout, cleanErr, err)))
	return result
}

func formatConsoleExecError(ctxErr error, command string, timeout time.Duration, stderr string, err error) string {
	var msg string
	switch {
	case errors.Is(ctxErr, context.DeadlineExceeded):
		msg = fmt.Sprintf("command %q timed out after %s", command, timeout)
	case errors.Is(ctxErr, context.Canceled):
		msg = fmt.Sprintf("command %q canceled", command)
	default:
		if stderr == "" {
			return err.Error()
		}
		return fmt.Sprintf("%s\n%s", err.Error(), stderr)
	}
	if stderr != "" {
		msg += "\n" + stderr
	}
	return msg
}

func appendBusyboxTarHint(command string, result *CommandResult) {
	if command != "-uk auto" || !hasBusyboxTarArchiveError(result.Output+"\n"+result.Error) {
		return
	}
	if result.Error != "" {
		result.Error = strings.TrimRight(result.Error, "\n") + "\n" + busyboxTarHint
	}
	if result.Output != "" {
		result.Output = strings.TrimRight(result.Output, "\n") + "\n" + busyboxTarHint
	} else if result.Error == "" {
		result.Output = busyboxTarHint
	}
}

func (s *ConsoleService) resolveXKeenArgs(command string) ([]string, bool) {
	for _, cat := range s.GetCommands() {
		for _, cmd := range cat.Commands {
			if cmd.Command == command && len(cmd.args) > 0 {
				return append([]string(nil), cmd.args...), true
			}
		}
	}
	return nil, false
}

// isAllowedCommand checks if a command is in the whitelist
func (s *ConsoleService) isAllowedCommand(command string) bool {
	if _, ok := diagnosticCommands[command]; ok {
		return true
	}
	_, ok := s.resolveXKeenArgs(command)
	return ok
}
