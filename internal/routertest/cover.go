//go:build router

package routertest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const (
	coverTmpRoot      = "/opt/tmp/"
	coverAckTimeout   = 10 * time.Second
	coverPollInterval = 25 * time.Millisecond
)

var (
	coverMu      sync.Mutex
	coverStarted = map[string]bool{}
	coverSeq     uint64
	coverUnitRe  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,180}$`)
)

func coverTarget(t testing.TB) (covDir, root, unit string, ok bool) {
	t.Helper()
	rawDir := strings.TrimSpace(os.Getenv("XCP_RT_COVDIR"))
	if rawDir == "" {
		return "", "", "", false
	}
	root, _, _ = strings.Cut(t.Name(), "/")
	if root == "" || root == "TestRouterZZFamilyCleanup" || !strings.HasPrefix(root, "TestRouter") {
		return "", "", "", false
	}
	covDir = filepath.Clean(rawDir)
	if !coverValidDir(covDir) {
		t.Logf("cover: недопустимый XCP_RT_COVDIR=%q", rawDir)
		return "", "", "", false
	}
	core := strings.TrimSpace(os.Getenv("XCP_RT_CORE"))
	if core == "" {
		core = "unknown"
	}
	unit = fmt.Sprintf("go.%s.%s", core, root)
	if !coverValidUnit(unit) {
		t.Logf("cover: недопустимое имя единицы покрытия %q", unit)
		return "", "", "", false
	}
	return covDir, root, unit, true
}

// coverBegin сбрасывает счётчики Go-покрытия живого процесса xcp в начале
// корневого TestRouter* и регистрирует выгрузку в t.Cleanup (D-26).
// Активна только при непустом XCP_RT_COVDIR; идемпотентна по корневому имени
// теста (подтесты и повторные входы в Current/NewPanel/Family.Enter/RealTime
// повторный сброс не выполняют).
func coverBegin(t testing.TB) {
	t.Helper()
	covDir, root, unit, ok := coverTarget(t)
	if !ok {
		return
	}

	coverMu.Lock()
	if coverStarted[root] {
		coverMu.Unlock()
		return
	}
	coverStarted[root] = true
	coverMu.Unlock()

	coverSignal(t, covDir, unit, syscall.SIGUSR1, "reset")
	t.Cleanup(func() {
		coverSignal(t, covDir, unit, syscall.SIGUSR2, "dump")
	})
}

// coverResetIfActive повторно сбрасывает счётчики активного корневого теста после уборки
// чужих семейств в ExitFamiliesExcept, если окно покрытия уже было открыто до неё
// (например, через Current(t) или CoreSpecific(t)).
func coverResetIfActive(t testing.TB) {
	t.Helper()
	covDir, root, unit, ok := coverTarget(t)
	if !ok {
		return
	}
	coverMu.Lock()
	active := coverStarted[root]
	coverMu.Unlock()
	if !active {
		return
	}
	coverSignal(t, covDir, unit, syscall.SIGUSR1, "reset")
}

func coverValidDir(clean string) bool {
	base, ok := strings.CutPrefix(clean, coverTmpRoot)
	if !ok || base == "" {
		return false
	}
	return !strings.HasPrefix(base, ".") &&
		!strings.Contains(base, "..") &&
		!strings.Contains(base, "/")
}

func coverValidUnit(unit string) bool {
	return coverUnitRe.MatchString(unit) &&
		!strings.HasPrefix(unit, ".") &&
		!strings.Contains(unit, "..") &&
		!strings.Contains(unit, "/")
}

func coverNextSeq() string {
	coverMu.Lock()
	coverSeq++
	n := coverSeq
	coverMu.Unlock()
	return fmt.Sprintf("go-%d-%d", os.Getpid(), n)
}

func coverWriteUnit(covDir, seq, unit string) error {
	tmp := filepath.Join(covDir, fmt.Sprintf(".unit.tmp.%d", os.Getpid()))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, werr := fmt.Fprintf(f, "%s\t%s\n", seq, unit)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil {
		_ = os.Remove(tmp)
		return werr
	}
	if serr != nil {
		_ = os.Remove(tmp)
		return serr
	}
	if cerr != nil {
		_ = os.Remove(tmp)
		return cerr
	}
	if err := os.Rename(tmp, filepath.Join(covDir, "unit")); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func coverProcHasCovDir(pid int, covDir string) bool {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err != nil {
		return false
	}
	want := "XCP_RT_COVDIR=" + covDir
	for _, entry := range strings.Split(string(raw), "\x00") {
		if entry == want {
			return true
		}
	}
	return false
}

func coverCheckAck(t testing.TB, ackPath, seq, unit, op string) (bool, error) {
	t.Helper()
	data, err := os.ReadFile(ackPath)
	if err != nil {
		return false, err
	}
	line := strings.TrimSpace(string(data))
	switch {
	case strings.HasPrefix(line, seq+"\tok\t"):
		return true, nil
	case strings.HasPrefix(line, seq+"\terr\t"):
		t.Logf("cover %s (%s): rtcover err: %s", op, unit, strings.TrimPrefix(line, seq+"\terr\t"))
		return true, nil
	case strings.HasPrefix(line, seq+"\t"):
		t.Logf("cover %s (%s): неожиданный ack: %s", op, unit, line)
		return true, nil
	}
	return false, nil
}

func coverWaitAck(t testing.TB, covDir, seq, unit, op string) {
	t.Helper()
	ackPath := filepath.Join(covDir, "ack")
	deadline := time.Now().Add(coverAckTimeout)
	for {
		done, err := coverCheckAck(t, ackPath, seq, unit, op)
		if done {
			return
		}
		if time.Now().After(deadline) {
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Logf("cover %s (%s): чтение ack: %v", op, unit, err)
			} else {
				t.Logf("cover %s (%s): таймаут ожидания ack (%s)", op, unit, coverAckTimeout)
			}
			return
		}
		time.Sleep(coverPollInterval)
	}
}

func coverSignal(t testing.TB, covDir, unit string, sig syscall.Signal, op string) {
	t.Helper()
	seq := coverNextSeq()
	if err := coverWriteUnit(covDir, seq, unit); err != nil {
		t.Logf("cover %s (%s): запись unit: %v", op, unit, err)
		return
	}

	pids, out := PanelPIDs()
	if len(pids) != 1 {
		t.Logf("cover %s (%s): процессов xcp %d (pidof: %s)", op, unit, len(pids), out)
		return
	}
	if !coverProcHasCovDir(pids[0], covDir) {
		t.Logf("cover %s (%s): PID %d запущен без XCP_RT_COVDIR=%s, сигнал пропущен", op, unit, pids[0], covDir)
		return
	}
	if err := syscall.Kill(pids[0], sig); err != nil {
		t.Logf("cover %s (%s): сигнал PID %d: %v", op, unit, pids[0], err)
		return
	}
	coverWaitAck(t, covDir, seq, unit, op)
}
