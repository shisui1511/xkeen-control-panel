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
)

// longConsoleCommands — команды обновления/бэкапа/восстановления XKeen, которым
// требуется расширенный таймаут (180 с) на загрузку архивов и запись на флеш.
var longConsoleCommands = map[string]bool{
	"-uk":      true,
	"-ug":      true,
	"-ux":      true,
	"-um":      true,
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
	Name        string `json:"name"`
	Description string `json:"description"`
	Command     string `json:"command"`
	Dangerous   bool   `json:"dangerous"`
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
	"-ux":      true,
	"-um":      true,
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
				{Name: "Start", Description: "Запуск прокси-клиента", Command: "-start"},
				{Name: "Stop", Description: "Остановка прокси-клиента", Command: "-stop", Dangerous: true},
				{Name: "Restart", Description: "Перезапуск прокси-клиента", Command: "-restart"},
				{Name: "Status", Description: "Статус работы", Command: "-status"},
				{Name: "Toggle Auto", Description: "Вкл/Выкл автозапуск", Command: "-auto"},
				{Name: "Diag", Description: "Выполнить диагностику", Command: "-diag"},
				{Name: "Switch Xray", Description: "Переключить на ядро Xray", Command: "-xray", Dangerous: true},
				{Name: "Switch Mihomo", Description: "Переключить на ядро Mihomo", Command: "-mihomo", Dangerous: true},
			},
		},
		{
			Name: "update",
			Commands: []CommandDef{
				{Name: "Update XKeen", Description: "Обновление XKeen", Command: "-uk", Dangerous: true},
				{Name: "Update Geo", Description: "Обновление GeoFile/GeoIPSET", Command: "-ug", Dangerous: true},
				{Name: "Update Xray", Description: "Обновление Xray", Command: "-ux", Dangerous: true},
				{Name: "Update Mihomo", Description: "Обновление Mihomo", Command: "-um", Dangerous: true},
				{Name: "Channel", Description: "Переключить канал (Stable/Dev)", Command: "-channel", Dangerous: true},
			},
		},
		{
			Name: "backup",
			Commands: []CommandDef{
				{Name: "Backup XKeen", Description: "Создать резервную копию XKeen", Command: "-kb"},
				{Name: "Restore XKeen", Description: "Восстановить XKeen", Command: "-kbr", Dangerous: true},
				{Name: "Backup Xray", Description: "Создать резервную копию Xray", Command: "-xb"},
				{Name: "Restore Xray", Description: "Восстановить Xray", Command: "-xbr", Dangerous: true},
				{Name: "Backup Mihomo", Description: "Создать резервную копию Mihomo", Command: "-mb"},
				{Name: "Restore Mihomo", Description: "Восстановить Mihomo", Command: "-mbr", Dangerous: true},
			},
		},
		{
			Name: "network",
			Commands: []CommandDef{
				{Name: "Ports & Gateway", Description: "Порты, шлюз и протокол", Command: "-tp"},
				{Name: "Toggle IPv6", Description: "Вкл/Выкл протокол IPv6", Command: "-ipv6", Dangerous: true},
				{Name: "Toggle DNS", Description: "Вкл/Выкл перенаправление DNS", Command: "-dns", Dangerous: true},
				{Name: "View Ports", Description: "Посмотреть проксируемые порты", Command: "-cp"},
				{Name: "View Excl. Ports", Description: "Посмотреть исключенные порты", Command: "-cpe"},
			},
		},
		{
			Name: "system",
			Commands: []CommandDef{
				{Name: "Version", Description: "Версия XKeen", Command: "-v"},
				{Name: "Help", Description: "Справка XKeen", Command: "-h"},
				{Name: "About", Description: "О программе", Command: "-about"},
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

// optBinTarPath — путь к GNU tar из Entware; если существует, для `xkeen -uk`
// каталог /opt/bin ставится перед /opt/usr/bin в PATH, чтобы избежать сбоя BusyBox tar.
var optBinTarPath = "/opt/bin/tar"

const busyboxTarHint = "Подсказка: распаковка архива завершилась с ошибкой BusyBox tar. Установите GNU tar командой `opkg update && opkg install tar` и повторите обновление XKeen (-uk)."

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

// ExecuteContext запускает разрешённую команду XKeen или диагностики в
// собственной группе процессов (Setpgid: true) с таймаутом (60 с для обычных
// команд, 180 с для команд обновления/бэкапа). При таймауте или отмене ctx
// принудительно завершает всю группу процессов (-pgid, SIGKILL) и не держит
// мьютекс консоли навечно.
func (s *ConsoleService) ExecuteContext(ctx context.Context, command string) (*CommandResult, error) {
	if !s.isAllowedCommand(command) {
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

	cmd := s.buildConsoleCommand(cmdCtx, command)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	result := formatConsoleCommandResult(cmdCtx, command, timeout, stdout.String(), stderr.String(), err)
	appendBusyboxTarHint(command, result)
	return result, nil
}

func (s *ConsoleService) buildConsoleCommand(cmdCtx context.Context, command string) *exec.Cmd {
	var cmd *exec.Cmd
	if dc, ok := diagnosticCommands[command]; ok {
		cmd = exec.CommandContext(cmdCtx, dc.binary, dc.args...)
	} else {
		cmd = exec.CommandContext(cmdCtx, s.xkeenPath, command)
		if command == "-uk" {
			if _, statErr := os.Stat(optBinTarPath); statErr == nil {
				cmd.Env = consoleEnvWithOptBinFirst(os.Environ())
			}
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	return cmd
}

func formatConsoleCommandResult(cmdCtx context.Context, command string, timeout time.Duration, stdout, stderr string, err error) *CommandResult {
	result := &CommandResult{
		Output: utils.StripANSI(stdout),
	}
	if err == nil {
		result.Success = true
		if stderr != "" {
			result.Output += "\n" + utils.StripANSI(stderr)
		}
		return result
	}
	result.Success = false
	result.Error = utils.StripANSI(formatConsoleExecError(cmdCtx.Err(), command, timeout, stderr, err))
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
		return fmt.Sprintf("%s\n%s", err.Error(), stderr)
	}
	if stderr != "" {
		msg += "\n" + stderr
	}
	return msg
}

func appendBusyboxTarHint(command string, result *CommandResult) {
	if command != "-uk" || !hasBusyboxTarArchiveError(result.Output+"\n"+result.Error) {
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

// isAllowedCommand checks if a command is in the whitelist
func (s *ConsoleService) isAllowedCommand(command string) bool {
	for _, cat := range s.GetCommands() {
		for _, cmd := range cat.Commands {
			if cmd.Command == command {
				return true
			}
		}
	}
	return false
}
