package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// Имена 5 поддерживаемых прикладных флагов XKeen (белый список).
const (
	XKeenFlagGeoCron       = "geo_cron"
	XKeenFlagPBR           = "pbr"
	XKeenFlagKillswitch    = "killswitch"
	XKeenFlagSpeedBalancer = "speed_balancer"
	XKeenFlagDSCP          = "dscp"
)

const (
	defaultXKeenCronFile = "/opt/var/spool/cron/crontabs/root"
	defaultXKeenCronDir  = "/opt/etc/cron.d"

	xkeenFlagExecTimeout    = 60 * time.Second
	xkeenFlagStatusTimeout  = 10 * time.Second
	xkeenFlagErrMaxLines    = 8
	xkeenFlagErrMaxBytes    = 2048
	xkeenFlagOutputBufLimit = 64 << 10
)

var (
	// ErrInvalidXKeenFlag возвращается при неизвестном имени флага или действии.
	ErrInvalidXKeenFlag = errors.New("invalid xkeen flag or action")
	// ErrXKeenFlagFailed возвращается при ненулевом завершении команды xkeen.
	ErrXKeenFlagFailed = errors.New("xkeen flag command failed")
)

// XKeenFlagState описывает состояние одного прикладного флага XKeen.
type XKeenFlagState struct {
	Supported bool   `json:"supported"`
	Enabled   *bool  `json:"enabled"`
	Raw       string `json:"raw,omitempty"`
}

// XKeenFlagsStatus — сводное состояние всех прикладных флагов XKeen.
type XKeenFlagsStatus struct {
	Installed bool                      `json:"installed"`
	Flags     map[string]XKeenFlagState `json:"flags"`
}

// XKeenFlagToggleResult — результат POST /api/xkeen/flags.
type XKeenFlagToggleResult struct {
	Flag   string           `json:"flag"`
	Output string           `json:"output,omitempty"`
	NoOp   bool             `json:"noop,omitempty"`
	Status XKeenFlagsStatus `json:"status"`
}

// XKeenFlagCommandError несёт очищенный и усечённый вывод неудачной команды xkeen.
type XKeenFlagCommandError struct {
	Detail string
	Err    error
}

func (e *XKeenFlagCommandError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("%s: %s", ErrXKeenFlagFailed.Error(), e.Detail)
	}
	if e.Err != nil {
		return fmt.Sprintf("%s: %v", ErrXKeenFlagFailed.Error(), e.Err)
	}
	return ErrXKeenFlagFailed.Error()
}

func (e *XKeenFlagCommandError) Unwrap() error { return ErrXKeenFlagFailed }

// XKeenFlagsService читает и безопасно переключает прикладные флаги XKeen
// строго по белому списку аргументов без shell-интерпретатора.
type XKeenFlagsService struct {
	xkeenSvc   *XKeenService
	binaryPath string
	configDir  string
	initScript string
	cronFile   string
	cronDir    string
}

// NewXKeenFlagsService создаёт сервис прикладных флагов XKeen.
func NewXKeenFlagsService(xkeenSvc *XKeenService, binaryPath, configDir string) *XKeenFlagsService {
	if binaryPath == "" && xkeenSvc != nil {
		binaryPath = xkeenSvc.BinaryPath
	}
	if binaryPath == "" {
		binaryPath = "xkeen"
	}
	if configDir == "" {
		configDir = DefaultXKeenConfigDir
	}
	initScript := defaultXKeenInitScript
	if xkeenSvc != nil && xkeenSvc.InitScript != "" {
		initScript = xkeenSvc.InitScript
	}
	return &XKeenFlagsService{
		xkeenSvc:   xkeenSvc,
		binaryPath: binaryPath,
		configDir:  configDir,
		initScript: initScript,
		cronFile:   defaultXKeenCronFile,
		cronDir:    defaultXKeenCronDir,
	}
}

// IsValidXKeenFlag проверяет принадлежность имени флага белому списку.
func IsValidXKeenFlag(flag string) bool {
	switch flag {
	case XKeenFlagGeoCron, XKeenFlagPBR, XKeenFlagKillswitch, XKeenFlagSpeedBalancer, XKeenFlagDSCP:
		return true
	default:
		return false
	}
}

// ValidateXKeenFlagRequest валидирует имя флага и параметры действия/enabled
// до захвата LifecycleLock и без запуска внешних процессов.
func ValidateXKeenFlagRequest(flag, action string, enabled *bool) error {
	if !IsValidXKeenFlag(flag) {
		return ErrInvalidXKeenFlag
	}
	if action != "" {
		switch action {
		case "on", "off":
			return nil
		case "status":
			if flag == XKeenFlagSpeedBalancer {
				return nil
			}
			return ErrInvalidXKeenFlag
		case "toggle":
			switch flag {
			case XKeenFlagPBR, XKeenFlagKillswitch, XKeenFlagDSCP:
				return nil
			default:
				return ErrInvalidXKeenFlag
			}
		default:
			return ErrInvalidXKeenFlag
		}
	}
	if enabled == nil {
		return errors.New("missing enabled or action")
	}
	return nil
}

func desiredXKeenFlagState(action string, enabled *bool) *bool {
	switch action {
	case "on":
		v := true
		return &v
	case "off":
		v := false
		return &v
	case "":
		return enabled
	default:
		return nil
	}
}

func xkeenFlagAlreadyMatches(want, currentEnabled *bool) bool {
	return want != nil && currentEnabled != nil && *currentEnabled == *want
}

func resolveBinaryXKeenFlagArgs(want, currentEnabled *bool, onArgs, offArgs []string, affectsKernel bool) ([]string, bool, bool, error) {
	if want == nil {
		return nil, false, false, ErrInvalidXKeenFlag
	}
	if xkeenFlagAlreadyMatches(want, currentEnabled) {
		return nil, false, true, nil
	}
	if *want {
		return onArgs, affectsKernel, false, nil
	}
	return offArgs, affectsKernel, false, nil
}

// resolveXKeenFlagArgs строит строго константный набор аргументов для
// exec.CommandContext без использования shell. Ни одна строка из запроса
// напрямую в аргументы не попадает.
func resolveXKeenFlagArgs(flag, action string, enabled *bool, currentEnabled *bool) (args []string, affectsKernel bool, noop bool, err error) {
	if err = ValidateXKeenFlagRequest(flag, action, enabled); err != nil {
		return nil, false, false, err
	}
	want := desiredXKeenFlagState(action, enabled)

	switch flag {
	case XKeenFlagGeoCron:
		return resolveBinaryXKeenFlagArgs(want, currentEnabled, []string{"-ugc"}, []string{"-dgc"}, false)
	case XKeenFlagPBR:
		return resolveToggleXKeenFlagArgs(want, currentEnabled, []string{"-pbr"})
	case XKeenFlagKillswitch:
		return resolveToggleXKeenFlagArgs(want, currentEnabled, []string{"-killswitch"})
	case XKeenFlagDSCP:
		return resolveToggleXKeenFlagArgs(want, currentEnabled, []string{"-dscp"})
	case XKeenFlagSpeedBalancer:
		if action == "status" {
			return []string{"-sb", "status"}, false, false, nil
		}
		return resolveBinaryXKeenFlagArgs(want, currentEnabled, []string{"-sb", "on"}, []string{"-sb", "off"}, true)
	}

	return nil, false, false, ErrInvalidXKeenFlag
}

func resolveToggleXKeenFlagArgs(want, currentEnabled *bool, toggleArgs []string) ([]string, bool, bool, error) {
	if xkeenFlagAlreadyMatches(want, currentEnabled) {
		return nil, false, true, nil
	}
	return toggleArgs, true, false, nil
}

// Installed сообщает, найден ли бинарник xkeen в системе.
func (s *XKeenFlagsService) Installed() bool {
	return binaryAvailable(s.binaryPath)
}

// Status читает текущее состояние 5 прикладных флагов XKeen без захвата
// LifecycleLock (чтение cron/xkeen.json/init-скрипта и неблокирующий вызов
// `xkeen -sb status` под TryAcquireKernelHelper).
func (s *XKeenFlagsService) Status(ctx context.Context) XKeenFlagsStatus {
	return s.statusWithSpeedBalancer(ctx, nil)
}

func (s *XKeenFlagsService) statusWithSpeedBalancer(ctx context.Context, sbOverride *XKeenFlagState) XKeenFlagsStatus {
	if !s.Installed() {
		return XKeenFlagsStatus{
			Installed: false,
			Flags:     map[string]XKeenFlagState{},
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	xkeenJSON := s.readXKeenJSONFields()
	initData := s.readInitScript()
	var sbState XKeenFlagState
	if sbOverride != nil {
		sbState = *sbOverride
	} else {
		sbState = s.readSpeedBalancerState(ctx)
	}

	return XKeenFlagsStatus{
		Installed: true,
		Flags: map[string]XKeenFlagState{
			XKeenFlagGeoCron:       s.readGeoCronState(),
			XKeenFlagPBR:           s.readPBRState(xkeenJSON, initData),
			XKeenFlagKillswitch:    s.readKillswitchState(xkeenJSON, initData),
			XKeenFlagSpeedBalancer: sbState,
			XKeenFlagDSCP:          s.readDSCPState(xkeenJSON, initData),
		},
	}
}

// Toggle выполняет переключение одного прикладного флага XKeen строго по
// белому списку аргументов. Вызывающий обязан держать api.LifecycleLock().
func (s *XKeenFlagsService) Toggle(ctx context.Context, flag, action string, enabled *bool) (XKeenFlagToggleResult, error) {
	if err := ValidateXKeenFlagRequest(flag, action, enabled); err != nil {
		return XKeenFlagToggleResult{}, err
	}
	if !s.Installed() {
		return XKeenFlagToggleResult{}, ErrXKeenNotInstalled
	}
	if ctx == nil {
		ctx = context.Background()
	}

	var currentEnabled *bool
	if action != "status" && action != "toggle" {
		cur := s.readSingleFlagState(ctx, flag)
		currentEnabled = cur.Enabled
	}

	args, affectsKernel, noop, err := resolveXKeenFlagArgs(flag, action, enabled, currentEnabled)
	if err != nil {
		return XKeenFlagToggleResult{}, err
	}
	if noop {
		return XKeenFlagToggleResult{Flag: flag, NoOp: true, Status: s.Status(ctx)}, nil
	}

	out, executed, runErr := s.runFlagCommand(ctx, flag, action, affectsKernel, args)
	if runErr != nil {
		if executed {
			s.maybeClearRestartWindowOnFlagErr(ctx, affectsKernel, runErr)
		}
		return XKeenFlagToggleResult{}, &XKeenFlagCommandError{Detail: formatXKeenFlagError(out, runErr), Err: runErr}
	}

	var sbOverride *XKeenFlagState
	if flag == XKeenFlagSpeedBalancer && action == "status" {
		st := parseSpeedBalancerStateOutput(out, nil)
		sbOverride = &st
	}

	return XKeenFlagToggleResult{
		Flag:   flag,
		Output: out,
		Status: s.statusWithSpeedBalancer(ctx, sbOverride),
	}, nil
}

func (s *XKeenFlagsService) runFlagCommand(ctx context.Context, flag, action string, affectsKernel bool, args []string) (string, bool, error) {
	var unlock func()
	if affectsKernel {
		var lockErr error
		unlock, lockErr = lockKernelLifecycleExec(ctx)
		if lockErr != nil {
			return "", false, lockErr
		}
		if s.xkeenSvc != nil {
			s.xkeenSvc.MarkRestartWindow()
		}
	} else if flag == XKeenFlagSpeedBalancer && action == "status" {
		unlock = AcquireKernelHelper(ctx)
	}

	timeout := xkeenFlagExecTimeout
	if action == "status" {
		timeout = xkeenFlagStatusTimeout
	}

	out, runErr := s.execXKeenArgs(ctx, timeout, affectsKernel, args...)
	if unlock != nil {
		// ВАЖНО: освобождаем kernelExecGate строго до вызова s.Status(ctx),
		// иначе вложенное чтение статуса с RLock вызовет self-deadlock RWMutex.
		unlock()
	}
	return out, true, runErr
}

func (s *XKeenFlagsService) maybeClearRestartWindowOnFlagErr(ctx context.Context, affectsKernel bool, runErr error) {
	if !affectsKernel || s.xkeenSvc == nil || ctx.Err() != nil {
		return
	}
	if errors.Is(runErr, context.DeadlineExceeded) || errors.Is(cmdErrCause(ctx, runErr), context.DeadlineExceeded) || xkeenLifecycleRunning() {
		return
	}
	s.xkeenSvc.ClearRestartWindow()
}

func (s *XKeenFlagsService) readSingleFlagState(ctx context.Context, flag string) XKeenFlagState {
	switch flag {
	case XKeenFlagGeoCron:
		return s.readGeoCronState()
	case XKeenFlagPBR:
		return s.readPBRState(s.readXKeenJSONFields(), s.readInitScript())
	case XKeenFlagKillswitch:
		return s.readKillswitchState(s.readXKeenJSONFields(), s.readInitScript())
	case XKeenFlagSpeedBalancer:
		return s.readSpeedBalancerState(ctx)
	case XKeenFlagDSCP:
		return s.readDSCPState(s.readXKeenJSONFields(), s.readInitScript())
	default:
		return XKeenFlagState{}
	}
}

func (s *XKeenFlagsService) execXKeenArgs(ctx context.Context, timeout time.Duration, affectsKernel bool, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if affectsKernel {
		return execXKeenLifecycleFlagArgs(cmdCtx, s.binaryPath, args...)
	}

	// INVARIANT: аргументы приходят исключительно из жёсткого белого списка
	// resolveXKeenFlagArgs / readSpeedBalancerState, без shell ("sh -c").
	cmd := exec.CommandContext(cmdCtx, s.binaryPath, args...)
	cmd.Env = envWithXKeenForeground(nil)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}

	stdout := &xkeenTailBuffer{limit: xkeenFlagOutputBufLimit}
	stderr := &xkeenTailBuffer{limit: xkeenFlagOutputBufLimit}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) && err != nil {
		err = fmt.Errorf("%w: %v", context.DeadlineExceeded, err)
	}
	combined := strings.TrimSpace(utils.StripANSI(stdout.String()))
	errOut := strings.TrimSpace(utils.StripANSI(stderr.String()))
	if errOut != "" {
		if combined != "" {
			combined += "\n" + errOut
		} else {
			combined = errOut
		}
	}
	return combined, err
}

func execXKeenLifecycleFlagArgs(cmdCtx context.Context, binaryPath string, args ...string) (string, error) {
	// INVARIANT: аргументы приходят исключительно из белого списка resolveXKeenFlagArgs, без shell.
	// Группу процессов не создаём и не убиваем по -pgid, чтобы не завершить перезапущенное ядро.
	cmd := exec.CommandContext(cmdCtx, binaryPath, args...)
	cmd.Env = envWithXKeenForeground(nil)
	out, err := attachLifecycleOutput(cmd)
	if err != nil {
		return "", err
	}
	defer out.close()

	if err := cmd.Start(); err != nil {
		out.started()
		return "", err
	}
	out.started()

	waitErr := cmd.Wait()
	if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) && waitErr != nil {
		waitErr = fmt.Errorf("%w: %v", context.DeadlineExceeded, waitErr)
	}
	raw := out.readTail(cmdCtx, xkeenFlagOutputBufLimit)
	return strings.TrimSpace(utils.StripANSI(raw)), waitErr
}

func cmdErrCause(ctx context.Context, err error) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// xkeenTailBuffer удерживает только последние limit байт вывода процесса,
// защищая ОЗУ роутера от аномально большого stdout/stderr.
type xkeenTailBuffer struct {
	buf   []byte
	limit int
}

func (b *xkeenTailBuffer) Write(p []byte) (int, error) {
	total := len(p)
	if b.limit <= 0 || total == 0 {
		return total, nil
	}
	if total >= b.limit {
		b.buf = append(b.buf[:0], p[total-b.limit:]...)
		return total, nil
	}
	if overflow := len(b.buf) + total - b.limit; overflow > 0 {
		copy(b.buf, b.buf[overflow:])
		b.buf = b.buf[:len(b.buf)-overflow]
	}
	b.buf = append(b.buf, p...)
	return total, nil
}

func (b *xkeenTailBuffer) String() string {
	return string(b.buf)
}

func boolPtr(v bool) *bool { return &v }

// --- Чтение состояния флагов ---

func isGeoCronUGLine(line string) bool {
	trimmed := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return false
	}
	if idx := strings.IndexByte(trimmed, '#'); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	fields := strings.Fields(trimmed)
	hasXKeen, hasUG := false, false
	for _, f := range fields {
		base := filepath.Base(f)
		if base == "xkeen" {
			hasXKeen = true
		}
		if f == "-ug" {
			hasUG = true
		}
	}
	return hasXKeen && hasUG
}

func (s *XKeenFlagsService) readGeoCronState() XKeenFlagState {
	candidates := []string{s.cronFile}
	if entries, err := os.ReadDir(s.cronDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			candidates = append(candidates, filepath.Join(s.cronDir, e.Name()))
		}
	}
	for _, path := range candidates {
		if path == "" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			if isGeoCronUGLine(line) {
				return XKeenFlagState{
					Supported: true,
					Enabled:   boolPtr(true),
					Raw:       strings.TrimSpace(line),
				}
			}
		}
	}
	return XKeenFlagState{
		Supported: true,
		Enabled:   boolPtr(false),
	}
}

type xkeenJSONFlagFields struct {
	hasPBR        bool
	pbr           bool
	hasPolicy     bool
	hasKillswitch bool
	killswitch    bool
	hasDSCP       bool
	dscp          bool
}

func parseFlexibleBool(raw json.RawMessage) (val bool, ok bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false, false
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err == nil {
		return b, true
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		switch strings.ToLower(strings.TrimSpace(s)) {
		case "on", "true", "1", "yes", "enabled":
			return true, true
		case "off", "false", "0", "no", "disabled":
			return false, true
		}
	}
	return false, false
}

func (s *XKeenFlagsService) readXKeenJSONFields() xkeenJSONFlagFields {
	var out xkeenJSONFlagFields
	data, err := os.ReadFile(filepath.Join(s.configDir, "xkeen.json"))
	if err != nil {
		return out
	}
	stripped := strings.TrimSpace(StripJSONComments(string(data)))
	if stripped == "" {
		return out
	}
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stripped), &root); err != nil {
		return out
	}
	raw, ok := root["xkeen"]
	if !ok {
		return out
	}
	var xk struct {
		PBR        json.RawMessage   `json:"pbr"`
		Policy     []json.RawMessage `json:"policy"`
		Killswitch json.RawMessage   `json:"killswitch"`
		DSCP       json.RawMessage   `json:"dscp"`
	}
	if err := json.Unmarshal(raw, &xk); err != nil {
		return out
	}
	if v, ok := parseFlexibleBool(xk.PBR); ok {
		out.hasPBR = true
		out.pbr = v
	}
	if len(xk.Policy) > 0 {
		out.hasPolicy = true
	}
	if v, ok := parseFlexibleBool(xk.Killswitch); ok {
		out.hasKillswitch = true
		out.killswitch = v
	}
	if v, ok := parseFlexibleBool(xk.DSCP); ok {
		out.hasDSCP = true
		out.dscp = v
	}
	return out
}

func (s *XKeenFlagsService) readInitScript() string {
	if s.initScript == "" {
		return ""
	}
	data, err := os.ReadFile(s.initScript)
	if err != nil {
		return ""
	}
	return string(data)
}

func parseShellOnOffVar(script string, names ...string) (val bool, raw string, ok bool) {
	if script == "" {
		return false, "", false
	}
	for _, name := range names {
		re := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(name) + `=["']?(on|off|true|false|1|0)["']?\s*(?:#.*)?$`)
		if m := re.FindStringSubmatch(script); len(m) > 1 {
			v := strings.ToLower(m[1])
			switch v {
			case "on", "true", "1":
				return true, m[1], true
			case "off", "false", "0":
				return false, m[1], true
			}
		}
	}
	return false, "", false
}

func (s *XKeenFlagsService) readPBRState(xj xkeenJSONFlagFields, initData string) XKeenFlagState {
	if xj.hasPBR {
		return XKeenFlagState{Supported: true, Enabled: boolPtr(xj.pbr)}
	}
	if v, raw, ok := parseShellOnOffVar(initData, "pbr", "use_pbr", "policy_routing"); ok {
		return XKeenFlagState{Supported: true, Enabled: boolPtr(v), Raw: raw}
	}
	if xj.hasPolicy {
		return XKeenFlagState{Supported: true, Enabled: boolPtr(true)}
	}
	return XKeenFlagState{Supported: true, Enabled: nil}
}

func (s *XKeenFlagsService) readKillswitchState(xj xkeenJSONFlagFields, initData string) XKeenFlagState {
	if xj.hasKillswitch {
		return XKeenFlagState{Supported: true, Enabled: boolPtr(xj.killswitch)}
	}
	if v, raw, ok := parseShellOnOffVar(initData, "killswitch", "use_killswitch"); ok {
		return XKeenFlagState{Supported: true, Enabled: boolPtr(v), Raw: raw}
	}
	return XKeenFlagState{Supported: true, Enabled: nil}
}

func (s *XKeenFlagsService) readDSCPState(xj xkeenJSONFlagFields, initData string) XKeenFlagState {
	if xj.hasDSCP {
		return XKeenFlagState{Supported: true, Enabled: boolPtr(xj.dscp)}
	}
	if v, raw, ok := parseShellOnOffVar(initData, "dscp", "use_dscp", "dscp_mark"); ok {
		return XKeenFlagState{Supported: true, Enabled: boolPtr(v), Raw: raw}
	}
	if data, err := os.ReadFile(filepath.Join(s.configDir, "dscp.lst")); err == nil {
		count := 0
		xkeenListLines(string(data), func(_ int, _ string) { count++ })
		return XKeenFlagState{Supported: true, Enabled: boolPtr(count > 0)}
	}
	return XKeenFlagState{Supported: true, Enabled: nil}
}

func (s *XKeenFlagsService) readSpeedBalancerState(ctx context.Context) XKeenFlagState {
	release, ok := TryAcquireKernelHelper()
	if !ok {
		return XKeenFlagState{Supported: true, Enabled: nil}
	}
	defer release()

	out, err := s.execXKeenArgs(ctx, xkeenFlagStatusTimeout, false, "-sb", "status")
	return parseSpeedBalancerStateOutput(out, err)
}

func parseSpeedBalancerStateOutput(out string, err error) XKeenFlagState {
	cleaned := truncateXKeenFlagText(out, xkeenFlagErrMaxLines, xkeenFlagErrMaxBytes)
	lower := strings.ToLower(cleaned)

	for _, unsup := range []string{
		"unknown option",
		"invalid option",
		"неизвестн",
		"не поддержива",
	} {
		if strings.Contains(lower, unsup) {
			return XKeenFlagState{Supported: false, Enabled: nil, Raw: cleaned}
		}
	}

	if enabled, ok := parseSpeedBalancerStatus(lower); ok {
		return XKeenFlagState{Supported: true, Enabled: boolPtr(enabled), Raw: cleaned}
	}
	if err != nil {
		return XKeenFlagState{Supported: true, Enabled: nil, Raw: cleaned}
	}
	return XKeenFlagState{Supported: true, Enabled: nil, Raw: cleaned}
}

func parseSpeedBalancerStatus(lower string) (bool, bool) {
	if lower == "" {
		return false, false
	}
	for _, neg := range []string{
		"не актив", "неактив", "выключ", "отключ", "не включ", "остановлен",
		"not running", "inactive", "disabled", "stopped", "status: off", "состояние: off",
	} {
		if strings.Contains(lower, neg) {
			return false, true
		}
	}
	for _, pos := range []string{
		"актив", "включ", "запущен", "работает",
		"running", "active", "enabled", "status: on", "состояние: on",
	} {
		if strings.Contains(lower, pos) {
			return true, true
		}
	}
	return false, false
}

func formatXKeenFlagError(output string, err error) string {
	text := strings.TrimSpace(output)
	if text == "" && err != nil {
		text = err.Error()
	}
	text = utils.StripANSI(text)
	return truncateXKeenFlagText(text, xkeenFlagErrMaxLines, xkeenFlagErrMaxBytes)
}

func truncateXKeenFlagText(s string, maxLines, maxBytes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	out := strings.Join(lines, "\n")
	if len(out) > maxBytes {
		out = out[len(out)-maxBytes:]
		out = strings.ToValidUTF8(out, "")
	}
	return out
}
