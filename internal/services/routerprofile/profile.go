// Package routerprofile определяет возможности роутера и пределы тяжёлых операций.
package routerprofile

import (
	"bufio"
	"os"
	"runtime"
	"strconv"
	"strings"
)

type Class string

const (
	Unknown Class = "unknown"
	Minimal Class = "minimal"
	Weak    Class = "weak"
	Medium  Class = "medium"
	Strong  Class = "strong"
)

const MiB = 1 << 20

type PingLimits struct {
	Parallel int    `json:"parallel"`
	Chunk    int    `json:"chunk"`
	NeedMiB  uint64 `json:"mem_need_mb"`
}

type SpeedLimits struct {
	Bytes      uint64 `json:"bytes"`
	Seconds    int    `json:"seconds"`
	NeedMiB    uint64 `json:"mem_need_mb"`
	RateCapBPS uint64 `json:"rate_cap_bps"`
	Nice       int    `json:"nice"`
}

type Limits struct {
	Ping        PingLimits  `json:"ping"`
	Speed       SpeedLimits `json:"speed"`
	ReserveMiB  uint64      `json:"memory_reserve_mb"`
	CPUBoundPct int         `json:"cpu_bound_pct"`
}

type Profile struct {
	Class       Class   `json:"class"`
	Arch        string  `json:"arch"`
	CPUs        int     `json:"cpus"`
	MemTotalMiB *uint64 `json:"mem_total_mb"`
	MemoryKnown bool    `json:"memory_known"`
	Limits      Limits  `json:"limits"`
	Estimated   bool    `json:"estimated"`
}

type Service struct{}

func New() *Service { return &Service{} }

func (s *Service) Snapshot() Profile {
	return Detect(runtime.GOARCH, runtime.NumCPU())
}

func Detect(arch string, cpus int) Profile {
	profile := Profile{Arch: arch, CPUs: cpus, Class: Unknown, Limits: MinimalLimits(), Estimated: true}
	total, ok := readMemory("MemTotal:")
	if !ok || total == 0 {
		return profile
	}
	mib := total / MiB
	if total%MiB >= MiB/2 {
		mib++
	}
	profile.MemTotalMiB = &mib
	profile.MemoryKnown = true
	rank := min(cpuRank(arch, cpus), memoryRank(total))
	profile.Class = classes[rank]
	profile.Limits = limitsByRank[rank]
	profile.Estimated = profile.Class != Medium
	return profile
}

func MinimalLimits() Limits { return limitsByRank[0] }

var classes = [...]Class{Minimal, Weak, Medium, Strong}

// Средний класс калиброван по замерам SPD-02. Остальные строки масштабируют
// его пределы по ресурсам. Порог CPU используется только для подсказки.
var limitsByRank = [...]Limits{
	{Ping: PingLimits{Parallel: 1, Chunk: 12, NeedMiB: 11}, Speed: SpeedLimits{Bytes: MiB / 4, Seconds: 1, NeedMiB: 25}, ReserveMiB: 16, CPUBoundPct: 95},
	{Ping: PingLimits{Parallel: 2, Chunk: 24, NeedMiB: 22}, Speed: SpeedLimits{Bytes: MiB / 2, Seconds: 2, NeedMiB: 50}, ReserveMiB: 32, CPUBoundPct: 95},
	{Ping: PingLimits{Parallel: 4, Chunk: 48, NeedMiB: 43}, Speed: SpeedLimits{Bytes: MiB, Seconds: 3, NeedMiB: 100}, ReserveMiB: 64, CPUBoundPct: 95},
	{Ping: PingLimits{Parallel: 8, Chunk: 96, NeedMiB: 86}, Speed: SpeedLimits{Bytes: 2 * MiB, Seconds: 6, NeedMiB: 200}, ReserveMiB: 128, CPUBoundPct: 95},
}

func cpuRank(arch string, cpus int) int {
	if cpus < 2 {
		return 0
	}
	switch arch {
	case "arm64":
		if cpus >= 3 {
			return 3
		}
		return 2
	case "mips", "mipsle":
		return 1
	default:
		return 0
	}
}

func memoryRank(total uint64) int {
	switch {
	case total >= 900*MiB:
		return 3
	case total >= 400*MiB:
		return 2
	case total >= 200*MiB:
		return 1
	default:
		return 0
	}
}

// MemAvailable читает фактический запас ОЗУ в байтах перед запуском операции.
func MemAvailable() (uint64, bool) { return readMemory("MemAvailable:") }

func readMemory(field string) (uint64, bool) {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		value, found := strings.CutPrefix(scanner.Text(), field)
		if !found {
			continue
		}
		fields := strings.Fields(value)
		if len(fields) != 2 || fields[1] != "kB" {
			return 0, false
		}
		kib, err := strconv.ParseUint(fields[0], 10, 54)
		return kib * 1024, err == nil
	}
	return 0, false
}
