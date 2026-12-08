// Package speedtest выполняет ограниченные замеры скорости на роутере.
package speedtest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"regexp"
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
	ErrUnknownRef     = errors.New("unknown_ref")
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

// DefaultNodeURL — адрес публичного сервера замера для узла, пока свой адрес не задан.
const DefaultNodeURL = "https://speed.cloudflare.com/__down?bytes=20000000"

var nodeRefRE = regexp.MustCompile(`^(?:my|[0-9a-f]{8})/[0-9a-f]{8}$`)

type Settings struct {
	DirectURL string `json:"direct_url"`
	NodeURL   string `json:"node_url"`
}

type AdapterStatus struct {
	State  string `json:"state"`
	Reason string `json:"reason"`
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
	Stale           bool                `json:"stale,omitempty"`
}

type Snapshot struct {
	Profile       routerprofile.Profile    `json:"profile"`
	Heavy         routerprofile.Operation  `json:"heavy"`
	Settings      Settings                 `json:"settings"`
	Catalog       Catalog                  `json:"catalog"`
	Batch         *Batch                   `json:"batch"`
	Results       []Result                 `json:"results"`
	Adapters      map[string]AdapterStatus `json:"adapters"`
	RecoveryError bool                     `json:"recovery_error,omitempty"`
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
	Catalog      func() (Catalog, error)
}

type job struct {
	batch  Batch
	url    string
	class  routerprofile.Class
	cancel context.CancelCauseFunc
	done   chan struct{}
}

type Service struct {
	d             Deps
	ctx           context.Context
	stop          context.CancelFunc
	mu            sync.Mutex
	wg            sync.WaitGroup
	started       bool
	settings      Settings
	active        *job
	last          *Batch
	results       []Result
	persistMu     sync.Mutex
	recoveryError bool
}

func New(d Deps) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{d: d, ctx: ctx, stop: cancel}
}

func (s *Service) Start() {
	state, err := loadState(s.d.DataDir)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return
	}
	s.settings, s.last, s.results = state.Settings, state.Batch, state.Results
	s.recoveryError = err != nil
	s.started = true
}

func (s *Service) Stop() {
	s.mu.Lock()
	s.stop()
	s.mu.Unlock()
	s.wg.Wait()
	s.mu.Lock()
	hasState := s.last != nil || len(s.results) != 0 || s.settings.DirectURL != "" || s.settings.NodeURL != ""
	s.mu.Unlock()
	if hasState {
		s.persist()
	}
}

func (s *Service) Snapshot() Snapshot {
	profile := s.d.Profile()
	catalog, catErr := s.catalog()
	if catErr != nil {
		catalog = EmptyCatalog()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Snapshot{
		Profile: profile, Heavy: s.d.Guard.Snapshot(), Settings: presentSettings(s.settings),
		Catalog: catalog,
		Adapters: map[string]AdapterStatus{
			"xray":   {State: Unverified, Reason: ReasonAdapterUnverified},
			"mihomo": {State: Unverified, Reason: ReasonAdapterUnverified},
		},
		Results:       append([]Result{}, s.results...),
		RecoveryError: s.recoveryError,
	}
	if s.active != nil {
		batch := s.active.batch
		out.Batch = &batch
	} else if s.last != nil {
		batch := *s.last
		out.Batch = &batch
	}
	fingerprint := directFingerprint(out.Settings.DirectURL)
	for i := range out.Results {
		if out.Results[i].Ref == Direct {
			out.Results[i].Stale = out.Results[i].Fingerprint != fingerprint
		}
	}
	return out
}

func (s *Service) UpdateSettings(ctx context.Context, directURL, nodeURL *string) (Settings, error) {
	if directURL == nil && nodeURL == nil {
		return Settings{}, ErrInvalidRequest
	}
	var directValue, nodeValue string
	var err error
	if directURL != nil {
		directValue, err = validateSetting(ctx, *directURL)
		if err != nil {
			return Settings{}, err
		}
	}
	if nodeURL != nil {
		// Пустая строка сбрасывает адрес узла к встроенному. Прямой адрес при этом не меняется.
		nodeValue, err = validateSetting(ctx, *nodeURL)
		if err != nil {
			return Settings{}, err
		}
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.mu.Lock()
	state := s.stateLocked()
	s.mu.Unlock()
	next := state.Settings
	if directURL != nil {
		next.DirectURL = directValue
	}
	if nodeURL != nil {
		next.NodeURL = nodeValue
	}
	// Уже запущенный замер хранит свой адрес в задаче и этот снимок не подхватывает.
	if state.Settings == next {
		return presentSettings(state.Settings), nil
	}
	state.Settings = next
	err = saveState(s.d.DataDir, state)
	s.mu.Lock()
	s.recoveryError = err != nil
	if err == nil {
		s.settings = state.Settings
	}
	settings := s.settings
	s.mu.Unlock()
	s.publish()
	if err != nil {
		return Settings{}, errState
	}
	return presentSettings(settings), nil
}

func (s *Service) Launch(req Request) (Start, error) {
	switch req.Scope {
	case "":
		return Start{}, ErrInvalidRequest
	case ScopeNode:
		return Start{}, s.refuseNode(req)
	case Direct:
	default:
		return Start{}, ErrUnverified
	}
	if req.Group != "" || req.Node != "" {
		return Start{}, ErrInvalidRequest
	}
	profile := s.d.Profile()
	s.mu.Lock()
	start, run, err := s.prepare(req, profile)
	s.mu.Unlock()
	if run != nil {
		s.persist()
		s.publish()
		go run()
	}
	return start, err
}

func (s *Service) prepare(req Request, profile routerprofile.Profile) (Start, func(), error) {
	if !s.started || s.ctx.Err() != nil {
		return Start{}, nil, ErrStopped
	}
	if s.active != nil && s.active.url == s.settings.DirectURL {
		return Start{BatchID: s.active.batch.ID, Joined: true, Batch: s.active.batch}, nil, nil
	}
	if s.settings.DirectURL == "" {
		return Start{}, nil, ErrURLRequired
	}
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return Start{}, nil, ErrStopped
	}
	id := hex.EncodeToString(token[:])
	release, busy := s.d.Guard.TryAcquire(routerprofile.OperationSpeedtest, id)
	if release == nil {
		return Start{}, nil, &BusyError{Operation: busy}
	}
	launched := false
	defer func() {
		if !launched {
			release()
		}
	}()
	if !req.Confirmed && (profile.Class == routerprofile.Weak || profile.Class == routerprofile.Minimal) {
		return Start{}, nil, &ConfirmationError{Profile: profile}
	}
	if s.d.KernelHelper != nil {
		unlock, ok := s.d.KernelHelper()
		if !ok {
			return Start{}, nil, ErrKernelBusy
		}
		// Direct использует допуск при старте и не держит замок ядра во время HTTP.
		unlock()
	}
	limits, memoryCheck, err := speedLimits(profile.Limits)
	if err != nil {
		return Start{}, nil, err
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	j := &job{url: s.settings.DirectURL, class: profile.Class, cancel: cancel, done: make(chan struct{}), batch: Batch{
		ID: id, State: "running", Scope: Direct, Total: 1, ExpectedBytes: limits.Speed.Bytes,
		StartedAt: time.Now(), CurrentRef: Direct, MemoryCheck: memoryCheck,
	}}
	s.active = j
	s.wg.Add(1)
	launched = true
	return Start{BatchID: id, Batch: j.batch}, func() { s.run(ctx, j, limits, release) }, nil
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

func (s *Service) run(ctx context.Context, j *job, limits routerprofile.Limits, release func()) {
	defer s.wg.Done()
	defer j.cancel(nil)
	result := directResult(j.url, j.class)
	defer func() {
		s.mu.Lock()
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
		s.results, s.last, s.active = appendResult(s.results, result), &j.batch, nil
		release()
		s.mu.Unlock()
		s.persist()
		close(j.done)
		s.publish()
	}()
	var lastCheckpoint time.Time
	measureDirect(ctx, j.url, limits, &result, func(bytes uint64) {
		s.mu.Lock()
		j.batch.ActualBytes = bytes
		s.mu.Unlock()
		if time.Since(lastCheckpoint) >= 5*time.Second {
			s.persist()
			lastCheckpoint = time.Now()
		}
		s.publish()
	})
}

func directResult(address string, class routerprofile.Class) Result {
	return Result{Ref: Direct, Kernel: Direct, RouterClass: class, Bypass: Unverified, QuotaAccounting: Unverified, Fingerprint: directFingerprint(address)}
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

func (s *Service) catalog() (Catalog, error) {
	if s.d.Catalog == nil {
		return EmptyCatalog(), nil
	}
	loaded, err := s.d.Catalog()
	if err != nil {
		log.Printf("speedtest: каталог недоступен")
		return EmptyCatalog(), err
	}
	return normalizeCatalog(loaded), nil
}

func (s *Service) refuseNode(req Request) error {
	if req.Group != "" || !nodeRefRE.MatchString(req.Node) {
		return ErrInvalidRequest
	}
	if s.d.Catalog == nil {
		return &UnavailableError{Reason: ReasonAdapterUnverified}
	}
	cat, err := s.catalog()
	if err != nil {
		return err
	}
	for _, n := range cat.Nodes {
		if n.Ref != req.Node {
			continue
		}
		reason := n.Availability.Reason
		if n.Availability.Available || reason == "" {
			reason = ReasonAdapterUnverified
		}
		return &UnavailableError{Reason: reason}
	}
	return ErrUnknownRef
}

func presentSettings(settings Settings) Settings {
	if settings.NodeURL == "" {
		settings.NodeURL = DefaultNodeURL
	}
	return settings
}

func normalizeCatalog(cat Catalog) Catalog {
	if cat.Sources == nil {
		cat.Sources = []CatalogSource{}
	}
	if cat.Groups == nil {
		cat.Groups = []CatalogGroup{}
	}
	if cat.Nodes == nil {
		cat.Nodes = []CatalogNode{}
	}
	for i := range cat.Nodes {
		if cat.Nodes[i].Groups == nil {
			cat.Nodes[i].Groups = []string{}
		}
	}
	return cat
}
