// Package speedtest выполняет ограниченные замеры скорости на роутере.
package speedtest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/services/routerprofile"
)

const (
	Direct     = "direct"
	Unverified = "unverified"
)

var (
	ErrInvalidRequest = errors.New("invalid_request")
	ErrInvalidURL     = errors.New("invalid_url")
	ErrURLRequired    = errors.New("direct_url_required")
	ErrUnverified     = errors.New("route_unverified")
	ErrKernelBusy     = errors.New("kernel_op_in_progress")
	ErrBatchMismatch  = errors.New("batch_mismatch")
	ErrStopped        = errors.New("speedtest_unavailable")
	errCancelled      = errors.New("speedtest_cancelled")
)

type ConfirmationError struct{ Profile routerprofile.Profile }

func (*ConfirmationError) Error() string { return "confirmation_required" }

type BusyError struct{ Operation routerprofile.Operation }

func (*BusyError) Error() string { return "heavy_busy" }

type MemoryError struct{ NeedMiB, FreeMiB uint64 }

func (*MemoryError) Error() string { return "low_memory" }

type Settings struct {
	DirectURL string `json:"direct_url"`
}

type Adapter struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
}

type Catalog struct {
	Sources []any `json:"sources"`
	Groups  []any `json:"groups"`
	Nodes   []any `json:"nodes"`
}

type Request struct {
	Scope     string `json:"scope"`
	Node      string `json:"node,omitempty"`
	Group     string `json:"group,omitempty"`
	Confirmed bool   `json:"confirmed,omitempty"`
}

type Batch struct {
	ID            string     `json:"id"`
	State         string     `json:"state"`
	Scope         string     `json:"scope"`
	Group         string     `json:"group,omitempty"`
	Total         int        `json:"total"`
	Done          int        `json:"done"`
	Skipped       int        `json:"skipped"`
	ExpectedBytes uint64     `json:"expected_bytes"`
	ActualBytes   uint64     `json:"actual_bytes"`
	StartedAt     time.Time  `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	CurrentRef    string     `json:"current_ref,omitempty"`
	MemoryCheck   string     `json:"memory_check"`
}

type Result struct {
	Ref             string              `json:"ref"`
	Kernel          string              `json:"kernel"`
	KernelVersion   string              `json:"kernel_version"`
	Fingerprint     string              `json:"fingerprint"`
	At              time.Time           `json:"at"`
	RouterClass     routerprofile.Class `json:"router_class"`
	Bytes           uint64              `json:"bytes"`
	ElapsedMS       int64               `json:"elapsed_ms"`
	Mbps            *float64            `json:"mbps,omitempty"`
	LatencyMS       *int64              `json:"latency_ms,omitempty"`
	CPUPeakPct      *float64            `json:"cpu_peak_pct,omitempty"`
	CPUBound        bool                `json:"cpu_bound"`
	Bypass          string              `json:"bypass"`
	QuotaAccounting string              `json:"quota_accounting"`
	Status          string              `json:"status"`
	Reason          string              `json:"reason,omitempty"`
}

type Snapshot struct {
	Profile  routerprofile.Profile   `json:"profile"`
	Heavy    routerprofile.Operation `json:"heavy"`
	Settings Settings                `json:"settings"`
	Catalog  Catalog                 `json:"catalog"`
	Batch    *Batch                  `json:"batch"`
	Results  []Result                `json:"results"`
	Adapters map[string]Adapter      `json:"adapters"`
}

type Start struct {
	BatchID string `json:"batch_id"`
	Joined  bool   `json:"joined"`
	Batch   Batch  `json:"batch"`
}

type Deps struct {
	Profile      func() routerprofile.Profile
	Guard        *routerprofile.Guard
	KernelHelper func() (func(), bool)
	Publish      func(string)
	DataDir      string
}

type job struct {
	batch  Batch
	url    string
	cancel context.CancelCauseFunc
	done   chan struct{}
}

type Service struct {
	d        Deps
	ctx      context.Context
	stop     context.CancelFunc
	mu       sync.Mutex
	wg       sync.WaitGroup
	started  bool
	settings Settings
	active   *job
	last     *Batch
	latest   *Result
}

func New(d Deps) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{d: d, ctx: ctx, stop: cancel}
}

func (s *Service) Start() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.started = true
}

func (s *Service) Stop() {
	s.mu.Lock()
	s.stop()
	s.mu.Unlock()
	s.wg.Wait()
}

func (s *Service) Snapshot() Snapshot {
	profile := s.d.Profile()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Snapshot{
		Profile: profile, Heavy: s.d.Guard.Snapshot(), Settings: s.settings,
		Catalog: Catalog{Sources: []any{}, Groups: []any{}, Nodes: []any{}},
		Adapters: map[string]Adapter{
			"xray":   {State: Unverified, Reason: "adapter_unverified"},
			"mihomo": {State: Unverified, Reason: "adapter_unverified"},
		},
		Results: []Result{},
	}
	if s.active != nil {
		batch := s.active.batch
		out.Batch = &batch
	} else if s.last != nil {
		batch := *s.last
		out.Batch = &batch
	}
	if s.latest != nil {
		out.Results = append(out.Results, *s.latest)
	}
	return out
}

func (s *Service) UpdateSettings(ctx context.Context, directURL *string) (Settings, error) {
	if directURL == nil {
		return Settings{}, ErrInvalidRequest
	}
	value, err := validateSetting(ctx, *directURL)
	if err != nil {
		return Settings{}, err
	}
	s.mu.Lock()
	s.settings.DirectURL = value
	settings := s.settings
	s.mu.Unlock()
	s.publish()
	return settings, nil
}

func (s *Service) Launch(req Request) (Start, error) {
	if req.Scope == "" {
		return Start{}, ErrInvalidRequest
	}
	if req.Scope != Direct {
		return Start{}, ErrUnverified
	}
	if req.Group != "" || req.Node != "" {
		return Start{}, ErrInvalidRequest
	}
	profile := s.d.Profile()
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started || s.ctx.Err() != nil {
		return Start{}, ErrStopped
	}
	if s.active != nil && s.active.url == s.settings.DirectURL {
		return Start{BatchID: s.active.batch.ID, Joined: true, Batch: s.active.batch}, nil
	}
	if s.settings.DirectURL == "" {
		return Start{}, ErrURLRequired
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return Start{}, ErrStopped
	}
	id := hex.EncodeToString(token[:])
	release, busy := s.d.Guard.TryAcquire(routerprofile.OperationSpeedtest, id)
	if release == nil {
		return Start{}, &BusyError{Operation: busy}
	}
	launched := false
	defer func() {
		if !launched {
			release()
		}
	}()
	if !req.Confirmed && (profile.Class == routerprofile.Weak || profile.Class == routerprofile.Minimal) {
		return Start{}, &ConfirmationError{Profile: profile}
	}
	if s.d.KernelHelper != nil {
		unlock, ok := s.d.KernelHelper()
		if !ok {
			return Start{}, ErrKernelBusy
		}
		// Direct использует допуск при старте и не держит замок ядра во время HTTP.
		unlock()
	}
	limits, memoryCheck, err := speedLimits(profile.Limits)
	if err != nil {
		return Start{}, err
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	j := &job{url: s.settings.DirectURL, cancel: cancel, done: make(chan struct{}), batch: Batch{
		ID: id, State: "running", Scope: Direct, Total: 1, ExpectedBytes: limits.Speed.Bytes,
		StartedAt: time.Now(), CurrentRef: Direct, MemoryCheck: memoryCheck,
	}}
	s.active = j
	s.wg.Add(1)
	launched = true
	go s.run(ctx, j, profile.Class, limits, release)
	s.publish()
	return Start{BatchID: id, Batch: j.batch}, nil
}

func speedLimits(limits routerprofile.Limits) (routerprofile.Limits, string, error) {
	free, known := routerprofile.MemAvailable()
	if !known {
		return routerprofile.MinimalLimits(), "unknown", nil
	}
	need := limits.ReserveMiB + limits.Speed.NeedMiB
	if free < need*routerprofile.MiB {
		return limits, "known", &MemoryError{NeedMiB: need, FreeMiB: free / routerprofile.MiB}
	}
	return limits, "known", nil
}

func (s *Service) Cancel(id string) (Batch, error) {
	if id == "" {
		return Batch{}, ErrInvalidRequest
	}
	s.mu.Lock()
	j := s.active
	if j == nil || j.batch.ID != id {
		last := s.last
		s.mu.Unlock()
		if last != nil && last.ID == id {
			return *last, nil
		}
		return Batch{}, ErrBatchMismatch
	}
	j.cancel(errCancelled)
	s.mu.Unlock()
	<-j.done
	return j.batch, nil
}

func (s *Service) run(ctx context.Context, j *job, class routerprofile.Class, limits routerprofile.Limits, release func()) {
	defer s.wg.Done()
	defer j.cancel(nil)
	result := Result{Ref: Direct, Kernel: Direct, RouterClass: class, Bypass: Unverified, QuotaAccounting: Unverified, Fingerprint: directFingerprint(j.url)}
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		now := time.Now()
		result.At = now
		j.batch.FinishedAt = &now
		j.batch.ActualBytes = result.Bytes
		j.batch.CurrentRef = ""
		switch cause := context.Cause(ctx); {
		case errors.Is(cause, errCancelled):
			result.Status, result.Reason, result.Mbps, j.batch.State = "cancelled", "cancelled", nil, "cancelled"
		case cause != nil:
			result.Status, result.Reason, result.Mbps, j.batch.State = "interrupted", "interrupted", nil, "interrupted"
		case result.Status == "ok":
			j.batch.State, j.batch.Done = "completed", 1
		default:
			j.batch.State = "failed"
		}
		s.latest, s.last, s.active = &result, &j.batch, nil
		release()
		close(j.done)
		s.publish()
	}()
	measureDirect(ctx, j.url, limits, &result, func(bytes uint64) {
		s.mu.Lock()
		j.batch.ActualBytes = bytes
		s.mu.Unlock()
		s.publish()
	})
}

func directFingerprint(rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	return hex.EncodeToString(sum[:])
}

func (s *Service) publish() {
	if s.d.Publish != nil {
		s.d.Publish("speedtest")
	}
}
