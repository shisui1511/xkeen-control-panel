package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const (
	consoleDefaultTimeout = 60 * time.Second
	consoleLongTimeout    = 180 * time.Second
	consoleWaitDelay      = 2 * time.Second
)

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

// consoleCommandTimeout возвращает лимит выполнения консольной команды:
// для обновлений и диагностики 180 с, для остальных команд 60 с.
func consoleCommandTimeout(command string) time.Duration {
	switch command {
	case "-uk", "-ug", "-ux", "-um", "-diag":
		return consoleLongTimeout
	default:
		return consoleDefaultTimeout
	}
}

// Execute runs an XKeen or diagnostic command and returns its output.
func (s *ConsoleService) Execute(command string) (*CommandResult, error) {
	return s.ExecuteContext(context.Background(), command)
}

// ExecuteContext запускает разрешённую команду XKeen или диагностики с учётом
// контекста и таймаута, изолируя её в собственной группе процессов (-pgid).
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

	cmdCtx, cancel := context.WithTimeout(ctx, consoleCommandTimeout(command))
	defer cancel()

	cmd := s.buildCommand(cmdCtx, command)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	return formatCommandResult(stdout.String(), stderr.String(), err, cmdCtx.Err()), nil
}

func (s *ConsoleService) buildCommand(ctx context.Context, command string) *exec.Cmd {
	var cmd *exec.Cmd
	if dc, ok := diagnosticCommands[command]; ok {
		cmd = exec.CommandContext(ctx, dc.binary, dc.args...)
	} else {
		cmd = exec.CommandContext(ctx, s.xkeenPath, command)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = consoleWaitDelay
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	return cmd
}

func formatCommandResult(stdout, stderr string, runErr, ctxErr error) *CommandResult {
	result := &CommandResult{
		Output: utils.StripANSI(stdout),
	}
	if runErr == nil {
		result.Success = true
		if stderr != "" {
			result.Output += "\n" + utils.StripANSI(stderr)
		}
		return result
	}

	result.Success = false
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		if stderr != "" {
			if result.Output != "" {
				result.Output += "\n"
			}
			result.Output += utils.StripANSI(stderr)
		}
		result.Error = "command timed out"
		return result
	}

	result.Error = utils.StripANSI(fmt.Sprintf("%s\n%s", runErr.Error(), stderr))
	return result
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
