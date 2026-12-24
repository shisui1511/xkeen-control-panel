package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// scriptOutputLimit ограничивает сохраняемый вывод скрипта: остальное
// дочитывается и отбрасывается.
const scriptOutputLimit = 1 << 20

// scriptOutputGrace — сколько ждать остаток вывода после выхода скрипта,
// прежде чем снять снимок.
const scriptOutputGrace = 2 * time.Second

const (
	// lifecycleOutputIdleMaxBytes — порог фонового усечения файла вывода ядра в tmpfs,
	// если S05xkeen запустил ядро с start_verbose="on" и оно пишет логи в stdout/stderr.
	lifecycleOutputIdleMaxBytes = 64 << 10
	lifecycleOutputFileName     = "xkeen-lifecycle.out"
)

// scriptOutput собирает общий stdout/stderr скрипта через собственный пайп.
// Скрипты xkeen запускают ядро в фоне, и оно может унаследовать вывод:
// закрыть читающий конец нельзя (Go-бинарник ядра умрёт от SIGPIPE при
// записи в fd 1/2), держать всё в памяти тоже. Поэтому после снимка пайп
// дочитывается в io.Discard, пока его не закроет последний потомок.
type scriptOutput struct {
	mu     sync.Mutex
	buf    []byte
	sealed bool
	done   chan struct{}
	w      *os.File
}

func (o *scriptOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.sealed {
		if room := scriptOutputLimit - len(o.buf); room > 0 {
			o.buf = append(o.buf, p[:min(room, len(p))]...)
		}
	}
	return len(p), nil
}

// attachScriptOutput подключает пайп к stdout/stderr cmd. Вызывать до Start.
func attachScriptOutput(cmd *exec.Cmd) (*scriptOutput, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	o := &scriptOutput{done: make(chan struct{}), w: w}
	cmd.Stdout = w
	cmd.Stderr = w
	go func() {
		_, _ = io.Copy(o, r)
		_ = r.Close()
		close(o.done)
	}()
	return o, nil
}

// started закрывает пишущий конец в родителе: иначе EOF не наступит никогда.
// Вызывать сразу после Start (и при его ошибке).
func (o *scriptOutput) started() {
	_ = o.w.Close()
}

// seal атомарно запрещает дальнейшее накопление вывода в буфере и освобождает
// накопленный буфер: фоновая горутина io.Copy продолжает дочитывать пайп до EOF,
// отбрасывая данные, чтобы при отмене ctx или таймауте не удерживать до 1 МиБ.
func (o *scriptOutput) seal() {
	o.mu.Lock()
	o.sealed = true
	o.buf = nil
	o.mu.Unlock()
}

// snapshot ждёт EOF не дольше grace после выхода скрипта (и не дольше отмены
// ctx) и возвращает собранный вывод; всё, что придёт позже, отбрасывается.
func (o *scriptOutput) snapshot(ctx context.Context, grace time.Duration) string {
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-o.done:
	case <-timer.C:
	case <-ctx.Done():
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sealed = true
	return string(o.buf)
}

// lifecycleOutput перехватывает stdout/stderr команд жизненного цикла xkeen
// через обычный файл в приватном каталоге tmpfs с флагом O_APPEND (с фолбэком
// на scriptOutput). При XKEEN_FOREGROUND=1 и start_verbose="on" в S05xkeen
// фоновое ядро (mihomo/xray) наследует fd 1 и fd 2 процесса xkeen: обычный файл
// с O_APPEND позволяет cmd.Wait завершиться сразу после выхода xkeen и исключает
// гибель ядра от SIGPIPE после выхода вызывающего процесса или рестарта панели.
type lifecycleOutput struct {
	file *os.File
	pipe *scriptOutput
}

func ensurePrivateRuntimeDir(dir string) bool {
	clean := filepath.Clean(dir)
	if err := os.MkdirAll(clean, 0700); err != nil {
		return false
	}
	fi, err := os.Lstat(clean)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return false
	}
	if fi.Mode().Perm() != 0700 {
		if err := os.Chmod(clean, 0700); err != nil {
			return false
		}
	}
	return true
}

func resolveLifecycleOutputPath() (string, bool) {
	candidates := []string{
		"/var/run/xcp",
		filepath.Join(os.TempDir(), fmt.Sprintf("xcp-stdio-%d", os.Getuid())),
	}
	for _, dir := range candidates {
		if ensurePrivateRuntimeDir(dir) {
			return filepath.Join(filepath.Clean(dir), lifecycleOutputFileName), true
		}
	}
	return "", false
}

func openLifecycleOutputFile() (*os.File, error) {
	path, ok := resolveLifecycleOutputPath()
	if !ok {
		return nil, errors.New("no private runtime directory available")
	}
	flags := syscall.O_RDWR | syscall.O_CREAT | syscall.O_APPEND | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	fd, err := syscall.Open(path, flags, 0600)
	if err != nil {
		return nil, err
	}
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil || (st.Mode&syscall.S_IFMT) != syscall.S_IFREG {
		_ = syscall.Close(fd)
		return nil, errors.New("lifecycle output target is not a regular file")
	}
	_ = syscall.Ftruncate(fd, 0)
	return os.NewFile(uintptr(fd), path), nil
}

func attachLifecycleOutput(cmd *exec.Cmd) (*lifecycleOutput, error) {
	if f, err := openLifecycleOutputFile(); err == nil && f != nil {
		cmd.Stdout = f
		cmd.Stderr = f
		return &lifecycleOutput{file: f}, nil
	}
	pipe, err := attachScriptOutput(cmd)
	if err != nil {
		return nil, err
	}
	return &lifecycleOutput{pipe: pipe}, nil
}

func attachXKeenOutput(cmd *exec.Cmd, isLifecycle bool) (*lifecycleOutput, error) {
	if isLifecycle {
		return attachLifecycleOutput(cmd)
	}
	pipe, err := attachScriptOutput(cmd)
	if err != nil {
		return nil, err
	}
	return &lifecycleOutput{pipe: pipe}, nil
}

func (o *lifecycleOutput) started() {
	if o.pipe != nil {
		o.pipe.started()
	}
}

func (o *lifecycleOutput) closeFile() {
	if o.file == nil {
		return
	}
	_ = o.file.Truncate(0)
	_ = o.file.Close()
	o.file = nil
}

func (o *lifecycleOutput) close() {
	o.closeFile()
	if o.pipe != nil {
		o.pipe.seal()
	}
}

func (o *lifecycleOutput) readHead(ctx context.Context, limit int) (string, bool) {
	if o.file != nil {
		data, _ := io.ReadAll(io.NewSectionReader(o.file, 0, int64(limit)+1))
		o.closeFile()
		if len(data) > limit {
			return string(data[:limit]), true
		}
		return string(data), false
	}
	if o.pipe != nil {
		s := o.pipe.snapshot(ctx, scriptOutputGrace)
		if len(s) > limit {
			return s[:limit], true
		}
		return s, false
	}
	return "", false
}

func (o *lifecycleOutput) readTail(ctx context.Context, limit int) string {
	if o.file != nil {
		var data []byte
		if fi, err := o.file.Stat(); err == nil && fi.Size() > 0 {
			size := fi.Size()
			offset := max(int64(0), size-int64(limit))
			data, _ = io.ReadAll(io.NewSectionReader(o.file, offset, int64(limit)))
		}
		o.closeFile()
		return string(data)
	}
	if o.pipe != nil {
		s := o.pipe.snapshot(ctx, scriptOutputGrace)
		if len(s) > limit {
			return s[len(s)-limit:]
		}
		return s
	}
	return ""
}

// trimLifecycleOutputFile усекает файл stdout/stderr фонового ядра в tmpfs,
// если при start_verbose="on" его размер превысил lifecycleOutputIdleMaxBytes.
func trimLifecycleOutputFile() {
	path, ok := resolveLifecycleOutputPath()
	if !ok {
		return
	}
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() <= lifecycleOutputIdleMaxBytes {
		return
	}
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return
	}
	_ = syscall.Ftruncate(fd, 0)
	_ = syscall.Close(fd)
}
