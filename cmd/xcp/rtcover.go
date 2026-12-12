//go:build rtcover

package main

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime/coverage"
	"strings"
	"sync"
	"syscall"
)

const rtcoverTmpRoot = "/opt/tmp/"

var (
	rtcoverUnitRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,180}$`)
	rtcoverSeqRe  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

func init() {
	signal.Ignore(syscall.SIGUSR1, syscall.SIGUSR2)
}

func rtcoverInitDirs(clean string) (string, bool) {
	metaDir := filepath.Join(clean, "meta")
	unitsDir := filepath.Join(clean, "units")
	if err := os.MkdirAll(metaDir, 0o700); err != nil {
		log.Printf("xcp-rt-cover: meta dir unavailable, disabled")
		return "", false
	}
	if err := os.MkdirAll(unitsDir, 0o700); err != nil {
		log.Printf("xcp-rt-cover: units dir unavailable, disabled")
		return "", false
	}
	if err := coverage.WriteMetaDir(metaDir); err != nil {
		log.Printf("xcp-rt-cover: meta unavailable, disabled")
		return "", false
	}
	return unitsDir, true
}

// rtcoverStart включает выгрузку и сброс счётчиков Go-покрытия по сигналам
// SIGUSR1 (reset) и SIGUSR2 (dump), когда задана переменная XCP_RT_COVDIR.
// Возвращает функцию остановки для defer в main(), сохраняющую накопленные
// счётчики активной единицы при перезапуске процесса.
func rtcoverStart() func() {
	rawDir := strings.TrimSpace(os.Getenv("XCP_RT_COVDIR"))
	if rawDir == "" {
		return func() {}
	}

	clean := filepath.Clean(rawDir)
	if !rtcoverValidCovDir(clean) {
		log.Printf("xcp-rt-cover: invalid dir, disabled")
		return func() {}
	}

	unitsDir, ok := rtcoverInitDirs(clean)
	if !ok {
		return func() {}
	}

	log.Printf("xcp-rt-cover: active dir=%s", clean)

	var mu sync.Mutex
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGUSR1, syscall.SIGUSR2)
	done := make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			case sig := <-sigCh:
				switch sig {
				case syscall.SIGUSR1:
					rtcoverHandleReset(&mu, clean)
				case syscall.SIGUSR2:
					rtcoverHandleDump(&mu, clean, unitsDir)
				}
			}
		}
	}()

	return func() {
		signal.Stop(sigCh)
		signal.Ignore(syscall.SIGUSR1, syscall.SIGUSR2)
		close(done)
		wg.Wait()
		rtcoverFlushOnShutdown(&mu, clean, unitsDir)
	}
}

func rtcoverValidCovDir(clean string) bool {
	base, ok := strings.CutPrefix(clean, rtcoverTmpRoot)
	if !ok || base == "" {
		return false
	}
	return !strings.HasPrefix(base, ".") &&
		!strings.Contains(base, "..") &&
		!strings.Contains(base, "/")
}

func rtcoverValidUnit(unit string) bool {
	return rtcoverUnitRe.MatchString(unit) &&
		!strings.HasPrefix(unit, ".") &&
		!strings.Contains(unit, "..") &&
		!strings.Contains(unit, "/")
}

func rtcoverValidSeq(seq string) bool {
	return rtcoverSeqRe.MatchString(seq)
}

func rtcoverUnitDir(unitsDir, unit string) (string, bool) {
	if !rtcoverValidUnit(unit) {
		return "", false
	}
	dir := filepath.Clean(filepath.Join(unitsDir, unit))
	prefix := filepath.Clean(unitsDir) + string(filepath.Separator)
	if !strings.HasPrefix(dir, prefix) {
		return "", false
	}
	return dir, true
}

func rtcoverReadUnit(clean string) (string, string, error) {
	data, err := os.ReadFile(filepath.Join(clean, "unit"))
	if err != nil {
		return "", "", err
	}
	line := strings.TrimSpace(string(data))
	seq, unit, ok := strings.Cut(line, "\t")
	if !ok {
		return "", "", fmt.Errorf("malformed unit")
	}
	if !rtcoverValidSeq(seq) {
		return "", "", fmt.Errorf("invalid seq")
	}
	if !rtcoverValidUnit(unit) {
		return seq, "", fmt.Errorf("invalid unit")
	}
	return seq, unit, nil
}

func rtcoverFallbackSeq(seq string) string {
	if rtcoverValidSeq(seq) {
		return seq
	}
	return "-"
}

func rtcoverSanitizeField(s string) string {
	r := strings.NewReplacer("\r", " ", "\n", " ", "\t", " ")
	return strings.TrimSpace(r.Replace(s))
}

func rtcoverWriteAck(clean, seq, status, detail string) {
	tmp := filepath.Join(clean, ".ack.tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	_, werr := fmt.Fprintf(f, "%s\t%s\t%s\n",
		rtcoverFallbackSeq(seq),
		rtcoverSanitizeField(status),
		rtcoverSanitizeField(detail),
	)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = os.Remove(tmp)
		return
	}
	_ = os.Rename(tmp, filepath.Join(clean, "ack"))
}

func rtcoverHandleReset(mu *sync.Mutex, clean string) {
	mu.Lock()
	defer mu.Unlock()

	seq, _, err := rtcoverReadUnit(clean)
	if err != nil {
		rtcoverWriteAck(clean, seq, "err", err.Error())
		return
	}
	if err := coverage.ClearCounters(); err != nil {
		rtcoverWriteAck(clean, seq, "err", err.Error())
		return
	}
	rtcoverWriteAck(clean, seq, "ok", "reset")
}

func rtcoverHandleDump(mu *sync.Mutex, clean, unitsDir string) {
	mu.Lock()
	defer mu.Unlock()

	seq, unit, err := rtcoverReadUnit(clean)
	if err != nil {
		rtcoverWriteAck(clean, seq, "err", err.Error())
		return
	}
	unitDir, ok := rtcoverUnitDir(unitsDir, unit)
	if !ok {
		rtcoverWriteAck(clean, seq, "err", "invalid unit path")
		return
	}
	if err := os.MkdirAll(unitDir, 0o700); err != nil {
		rtcoverWriteAck(clean, seq, "err", err.Error())
		return
	}
	if err := coverage.WriteCountersDir(unitDir); err != nil {
		rtcoverWriteAck(clean, seq, "err", err.Error())
		return
	}
	_ = os.Remove(filepath.Join(clean, "unit"))
	rtcoverWriteAck(clean, seq, "ok", "dump")
}

func rtcoverFlushOnShutdown(mu *sync.Mutex, clean, unitsDir string) {
	mu.Lock()
	defer mu.Unlock()

	_, unit, err := rtcoverReadUnit(clean)
	if err != nil {
		return
	}
	unitDir, ok := rtcoverUnitDir(unitsDir, unit)
	if !ok {
		return
	}
	if err := os.MkdirAll(unitDir, 0o700); err != nil {
		return
	}
	_ = coverage.WriteCountersDir(unitDir)
}
