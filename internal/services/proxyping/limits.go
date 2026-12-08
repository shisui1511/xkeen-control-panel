package proxyping

import "github.com/shisui1511/xkeen-control-panel/internal/services/routerprofile"

type Limits struct {
	Parallel    int
	MinMemAvail uint64
	ChunkSize   int
	Class       string
}

// DefaultLimits сохраняет контракт прежних потребителей пинга.
func DefaultLimits(goarch string, ncpu int) Limits {
	return limitsFor(routerprofile.Detect(goarch, ncpu))
}

func limitsFor(profile routerprofile.Profile) Limits {
	l := profile.Limits
	return Limits{
		Parallel: l.Ping.Parallel, ChunkSize: l.Ping.Chunk, Class: string(profile.Class),
		MinMemAvail: (l.Ping.NeedMiB + l.ReserveMiB) * routerprofile.MiB,
	}
}

// MemAvailable возвращает доступную память в байтах.
func MemAvailable() (uint64, bool) { return routerprofile.MemAvailable() }
