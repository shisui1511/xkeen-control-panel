// Package speedtest выполняет ограниченные замеры скорости на роутере.
package speedtest

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log"
	"net"
	"regexp"
	"sync"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/services/routerprofile"
)

const (
	Direct      = "direct"
	Unverified  = "unverified"
	Approved    = "approved"
	Unavailable = "unavailable"
)

var (
	ErrInvalidRequest = errors.New("invalid_request")
	ErrInvalidURL     = errors.New("invalid_url")
	ErrURLRequired    = errors.New("direct_url_required")
	ErrUnverified     = errors.New("route_unverified")
	ErrUnknownRef     = errors.New("unknown_ref")
	ErrUnknownGroup   = errors.New("unknown_group")
	ErrKernelBusy     = errors.New("kernel_op_in_progress")
	ErrBatchMismatch  = errors.New("batch_mismatch")
	ErrStopped        = errors.New("speedtest_unavailable")
	errCancelled      = errors.New("speedtest_cancelled")
	errRouteChanged   = errors.New("route_changed")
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
	Reason string `json:"reason,omitempty"`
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
	CurrentMbps   *float64   `json:"current_mbps,omitempty"`
	MemoryCheck   string     `json:"memory_check"`
	Rows          []QueueRow `json:"rows,omitempty"`
}

// QueueRow — строка плана очереди. Недоступная цель хранит причину и не является успешным замером.
type QueueRow struct {
	Ref             string `json:"ref"`
	Status          string `json:"status"`
	Reason          string `json:"reason,omitempty"`
	Fingerprint     string `json:"fingerprint,omitempty"`
	Generation      string `json:"generation,omitempty"`
	Kernel          string `json:"kernel,omitempty"`
	Bytes           uint64 `json:"bytes,omitempty"`
	ExpectedBytes   uint64 `json:"expected_bytes,omitempty"`
	QuotaAccounting string `json:"quota_accounting,omitempty"`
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
	Generation      string              `json:"generation,omitempty"`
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
	// Adapters — адаптеры ядер. Пустая карта оставляет узлы недоступными,
	// пока отдельная проверка не передаст подтверждённую реализацию.
	Adapters map[string]Adapter
}

type job struct {
	batch        Batch
	url          string
	nodeURL      string
	generation   string
	class        routerprofile.Class
	cancel       context.CancelCauseFunc
	done         chan struct{}
	targets      []queueTarget
	baseBytes    uint64
	partial      *Result
	coreEvidence map[string]RouteEvidence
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
	persistCh     chan struct{}
	persistDone   chan struct{}
	recoveryError bool
}

func New(d Deps) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{d: d, ctx: ctx, stop: cancel, persistCh: make(chan struct{}, 1)}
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
	s.persistDone = make(chan struct{})
	go s.persistLoop()
}

func (s *Service) Stop() {
	s.mu.Lock()
	s.stop()
	done := s.persistDone
	s.mu.Unlock()
	s.wg.Wait()
	if done != nil {
		<-done
	}
	s.mu.Lock()
	hasState := s.last != nil || len(s.results) != 0 || s.settings.DirectURL != "" || s.settings.NodeURL != ""
	s.mu.Unlock()
	if hasState {
		s.persist()
	}
}

func (s *Service) persistLoop() {
	defer close(s.persistDone)
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.persistCh:
			s.persist()
		}
	}
}

func (s *Service) schedulePersist() {
	if s.persistCh == nil {
		return
	}
	select {
	case s.persistCh <- struct{}{}:
	default:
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
		Profile:       profile,
		Heavy:         s.d.Guard.Snapshot(),
		Settings:      presentSettings(s.settings),
		Catalog:       catalog,
		Adapters:      s.adapterStatuses(),
		Results:       append([]Result{}, s.results...),
		RecoveryError: s.recoveryError,
	}
	if s.active != nil {
		batch := cloneBatch(s.active.batch)
		out.Batch = &batch
	} else if s.last != nil {
		batch := cloneBatch(*s.last)
		out.Batch = &batch
	}
	byRef := make(map[string]CatalogNode, len(out.Catalog.Nodes))
	for _, node := range out.Catalog.Nodes {
		byRef[node.Ref] = node
	}
	fingerprint := directFingerprint(out.Settings.DirectURL)
	for i := range out.Results {
		result := &out.Results[i]
		if result.Ref == Direct {
			result.Stale = result.Fingerprint != fingerprint
			continue
		}
		node, ok := byRef[result.Ref]
		if !ok || node.Fingerprint != result.Fingerprint || (result.Generation != "" && node.Availability.RouteGeneration != result.Generation) || (result.Kernel != "" && node.Availability.Kernel != "" && result.Kernel != node.Availability.Kernel) {
			result.Stale = true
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
		return s.launchNode(req)
	case ScopeGroup, ScopeAll:
		return s.launchQueue(req)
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
		s.publish()
		go run()
		s.schedulePersist()
	}
	return start, err
}

func (s *Service) prepare(req Request, profile routerprofile.Profile) (Start, func(), error) {
	if !s.started || s.ctx.Err() != nil {
		return Start{}, nil, ErrStopped
	}
	if s.active != nil {
		if s.active.batch.Scope == Direct && s.active.url == s.settings.DirectURL {
			return Start{BatchID: s.active.batch.ID, Joined: true, Batch: cloneBatch(s.active.batch)}, nil, nil
		}
		return Start{}, nil, &BusyError{Operation: s.d.Guard.Snapshot()}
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
			return cloneBatch(*last), nil
		}
		return Batch{}, ErrBatchMismatch
	}
	j.cancel(errCancelled)
	s.mu.Unlock()
	<-j.done
	s.mu.Lock()
	batch := cloneBatch(j.batch)
	s.mu.Unlock()
	return batch, nil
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
		j.batch.CurrentMbps = nil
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
		close(j.done)
		s.publish()
		s.schedulePersist()
	}()
	var lastCheckpoint time.Time
	measureDirect(ctx, j.url, limits, &result, func(bytes uint64, mbps float64) {
		s.mu.Lock()
		j.batch.ActualBytes = bytes
		v := mbps
		j.batch.CurrentMbps = &v
		s.mu.Unlock()
		if time.Since(lastCheckpoint) >= 5*time.Second {
			s.schedulePersist()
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

func (s *Service) launchQueue(req Request) (Start, error) {
	if req.Node != "" || (req.Scope == ScopeAll && req.Group != "") || (req.Scope == ScopeGroup && !groupIDRE.MatchString(req.Group)) {
		return Start{}, ErrInvalidRequest
	}
	s.mu.Lock()
	if !s.started || s.ctx.Err() != nil {
		s.mu.Unlock()
		return Start{}, ErrStopped
	}
	if s.active != nil {
		job := s.active
		settings := s.settings
		if job.batch.Scope == req.Scope && job.batch.Group == req.Group && job.url == settings.DirectURL && job.nodeURL == settings.NodeURL {
			start := Start{BatchID: job.batch.ID, Joined: true, Batch: cloneBatch(job.batch)}
			s.mu.Unlock()
			return start, nil
		}
		busy := s.d.Guard.Snapshot()
		s.mu.Unlock()
		return Start{}, &BusyError{Operation: busy}
	}
	if busy := s.d.Guard.Snapshot(); busy.Kind != "" {
		s.mu.Unlock()
		return Start{}, &BusyError{Operation: busy}
	}
	s.mu.Unlock()
	cat, err := s.catalog()
	if err != nil {
		return Start{}, err
	}
	profile := s.d.Profile()
	s.mu.Lock()
	settings := s.settings
	plan, err := resolveQueue(cat, req, settings, profile.Limits, s.d.Adapters)
	if err != nil {
		s.mu.Unlock()
		return Start{}, err
	}
	start, run, err := s.prepareQueue(req, profile, settings, plan)
	s.mu.Unlock()
	if err != nil {
		return start, err
	}
	if start.Joined {
		return start, nil
	}
	s.publish()
	if run != nil {
		go run()
	}
	s.schedulePersist()
	return start, nil
}

func (s *Service) prepareQueue(req Request, profile routerprofile.Profile, settings Settings, plan queuePlan) (Start, func(), error) {
	if !s.started || s.ctx.Err() != nil {
		return Start{}, nil, ErrStopped
	}
	if s.active != nil {
		job := s.active
		if sameQueueRequest(job, req, settings, plan.Generation) {
			return Start{BatchID: job.batch.ID, Joined: true, Batch: cloneBatch(job.batch)}, nil, nil
		}
		return Start{}, nil, &BusyError{Operation: s.d.Guard.Snapshot()}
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
	eligible := plan.hasEligible()
	if eligible && !req.Confirmed && (profile.Class == routerprofile.Weak || profile.Class == routerprofile.Minimal) {
		return Start{}, nil, &ConfirmationError{Profile: profile}
	}
	memoryCheck := ""
	var limits routerprofile.Limits
	if eligible {
		if s.d.KernelHelper != nil {
			unlock, ok := s.d.KernelHelper()
			if !ok {
				return Start{}, nil, ErrKernelBusy
			}
			unlock()
		}
		var err error
		limits, memoryCheck, err = speedLimits(profile.Limits)
		if err != nil {
			return Start{}, nil, err
		}
		if limits.Speed.Bytes != profile.Limits.Speed.Bytes {
			var expected uint64
			for i := range plan.Targets {
				if plan.Targets[i].Eligible {
					plan.Targets[i].ExpectedBytes = limits.Speed.Bytes
					expected += limits.Speed.Bytes
				}
			}
			plan.ExpectedBytes = expected
		}
	}
	now := time.Now()
	batch := Batch{
		ID: id, State: "running", Scope: req.Scope, Group: req.Group, Total: len(plan.Targets),
		ExpectedBytes: plan.ExpectedBytes, StartedAt: now, MemoryCheck: memoryCheck, Rows: queueRows(plan.Targets),
	}
	if len(plan.Targets) == 0 {
		batch.State = "completed"
		batch.FinishedAt = &now
		s.last = &batch
		launched = true
		release()
		return Start{BatchID: id, Batch: cloneBatch(batch)}, nil, nil
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	var partial *Result
	for _, target := range plan.Targets {
		if !target.Eligible {
			continue
		}
		item := Result{Ref: target.Ref, Kernel: target.Kernel, Fingerprint: target.Fingerprint, Generation: target.Generation, RouterClass: profile.Class, Status: "running"}
		if target.Direct {
			item = directResult(settings.DirectURL, profile.Class)
			item.Status = "running"
		}
		partial = &item
		break
	}
	j := &job{
		url: settings.DirectURL, nodeURL: settings.NodeURL, generation: plan.Generation, class: profile.Class,
		cancel: cancel, done: make(chan struct{}), targets: plan.Targets, batch: batch, partial: partial,
		coreEvidence: map[string]RouteEvidence{},
	}
	s.active = j
	s.wg.Add(1)
	launched = true
	return Start{BatchID: id, Batch: cloneBatch(batch)}, func() { s.runQueue(ctx, j, limits, release) }, nil
}

func (s *Service) runQueue(ctx context.Context, j *job, limits routerprofile.Limits, release func()) {
	defer s.wg.Done()
	defer j.cancel(nil)
	final := "completed"
	defer func() {
		s.finishQueue(j, final)
		release()
		close(j.done)
		s.publish()
		s.schedulePersist()
	}()
	for i := range j.targets {
		if errors.Is(context.Cause(ctx), errCancelled) {
			s.sealRest(j, i, true)
			final = "cancelled"
			return
		}
		if ctx.Err() != nil {
			s.sealRest(j, i, false)
			final = "interrupted"
			return
		}
		target := j.targets[i]
		if !target.Eligible {
			s.recordSkip(j, i, target)
			continue
		}
		s.mu.Lock()
		j.batch.CurrentRef = target.Ref
		if i < len(j.batch.Rows) {
			j.batch.Rows[i].Status = "running"
		}
		partial := Result{Ref: target.Ref, Kernel: target.Kernel, Fingerprint: target.Fingerprint, Generation: target.Generation, RouterClass: j.class, Status: "running"}
		if target.Direct {
			partial = directResult(j.url, j.class)
			partial.Status = "running"
		}
		j.partial = &partial
		s.mu.Unlock()
		s.publish()
		if target.Direct {
			s.measureQueuedDirect(ctx, j, i, limits)
		} else if s.measureQueuedNode(ctx, j, i, limits, target) {
			s.sealRest(j, i+1, false)
			final = "interrupted"
			return
		}
		if errors.Is(context.Cause(ctx), errCancelled) {
			s.sealRest(j, i+1, true)
			final = "cancelled"
			return
		}
		if ctx.Err() != nil {
			s.sealRest(j, i+1, false)
			final = "interrupted"
			return
		}
	}
	if final == "completed" && queueHasFailure(j) {
		final = "failed"
	}
}

func queueHasFailure(j *job) bool {
	ok := false
	failed := false
	for _, row := range j.batch.Rows {
		switch row.Status {
		case "ok":
			ok = true
		case "failed":
			failed = true
		}
	}
	return failed && !ok
}

func (s *Service) measureQueuedDirect(ctx context.Context, j *job, index int, limits routerprofile.Limits) {
	result := directResult(j.url, j.class)
	s.measureQueued(ctx, j, index, limits, j.url, &result, nil, nil)
}

// measureQueuedNode меряет узел только через владение адаптера.
// Отказ или смена маршрута не переключается на прямой замер и не меняет выбор.
// true означает, что оставшиеся цели нужно прервать.
func (s *Service) measureQueuedNode(ctx context.Context, j *job, index int, limits routerprofile.Limits, target queueTarget) bool {
	evidence, err := s.recheckTarget(ctx, j, target)
	if err != nil {
		if errors.Is(context.Cause(ctx), errCancelled) {
			s.recordTerminal(j, index, target, "cancelled", "cancelled", 0)
			return false
		}
		reason := "interrupted"
		if errors.Is(err, errRouteChanged) {
			reason = "route_changed"
		}
		s.recordTerminal(j, index, target, "interrupted", reason, 0)
		return true
	}
	adapter := s.d.Adapters[target.Kernel]
	if adapter == nil || adapter.Status().State != Approved {
		s.recordTerminal(j, index, target, "skipped", ReasonAdapterUnverified, 0)
		return false
	}
	lease, err := adapter.Open(ctx, target.Ref)
	if err != nil || lease == nil {
		if errors.Is(context.Cause(ctx), errCancelled) {
			s.recordTerminal(j, index, target, "cancelled", "cancelled", 0)
			return false
		}
		reason := ReasonRouteUnverified
		var unavail *UnavailableError
		if errors.As(err, &unavail) && unavail.Reason != "" {
			reason = unavail.Reason
		}
		if j.batch.Scope == ScopeNode {
			s.recordTerminal(j, index, target, "interrupted", reason, 0)
			return true
		}
		s.recordTerminal(j, index, target, "skipped", reason, 0)
		return false
	}
	defer lease.Close()
	measureCtx, cancel := context.WithCancelCause(ctx)
	monitorDone := make(chan struct{})
	defer func() {
		cancel(nil)
		<-monitorDone
	}()
	go func() {
		defer close(monitorDone)
		monitorErr := lease.Monitor(measureCtx)
		if measureCtx.Err() != nil {
			return
		}
		if monitorErr == nil || !errors.Is(monitorErr, context.Canceled) {
			cancel(errRouteChanged)
			_ = lease.Close()
		}
	}()
	quota := Unverified
	if evidence.QuotaExcluded {
		quota = QuotaExcluded
	}
	result := Result{
		Ref: target.Ref, Kernel: evidence.Kernel, KernelVersion: evidence.Version,
		Fingerprint: target.Fingerprint, Generation: evidence.Generation, RouterClass: j.class,
		Bypass: Unverified, QuotaAccounting: quota,
	}
	address := j.nodeURL
	if address == "" {
		address = DefaultNodeURL
	}
	before := func(string) error { _, err := s.recheckTarget(measureCtx, j, target); return err }
	s.measureQueued(measureCtx, j, index, limits, address, &result, lease.DialContext, before)
	// Смена маршрута, поколения или ядра обрывает хвост очереди. Отмена пользователя
	// помечает текущую строку сама и оставляет хвост на отмену в runQueue.
	return result.Status == "interrupted" && !errors.Is(context.Cause(ctx), errCancelled)
}

func (s *Service) measureQueued(ctx context.Context, j *job, index int, limits routerprofile.Limits, address string, result *Result, dial func(context.Context, string, string) (net.Conn, error), before func(string) error) {
	var last time.Time
	measureDownload(ctx, address, limits, result, func(bytes uint64, mbps float64) {
		s.mu.Lock()
		result.Bytes = bytes
		if index < len(j.batch.Rows) {
			j.batch.Rows[index].Bytes = bytes
			j.batch.Rows[index].Status = "running"
		}
		j.batch.ActualBytes = j.baseBytes + bytes
		v := mbps
		j.batch.CurrentMbps = &v
		cp := *result
		cp.Status = "running"
		cp.Bytes = bytes
		j.partial = &cp
		s.mu.Unlock()
		if time.Since(last) >= 5*time.Second {
			s.schedulePersist()
			last = time.Now()
		}
		s.publish()
	}, dial, before)
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, errCancelled):
		result.Status, result.Reason, result.Mbps = "cancelled", "cancelled", nil
	case errors.Is(cause, errRouteChanged):
		result.Status, result.Reason, result.Mbps = "interrupted", "route_changed", nil
	case cause != nil:
		result.Status, result.Reason, result.Mbps = "interrupted", "interrupted", nil
	}
	if result.Status == "" {
		result.Status = "failed"
		if result.Reason == "" {
			result.Reason = "download_failed"
		}
	}
	if result.QuotaAccounting == QuotaExcluded && result.Status != "ok" {
		result.QuotaAccounting = Unverified
	}
	s.recordRow(j, index, *result)
}

func (s *Service) recheckTarget(ctx context.Context, j *job, target queueTarget) (RouteEvidence, error) {
	cat, err := s.catalog()
	if err != nil {
		return RouteEvidence{}, errRouteChanged
	}
	scopeKey := j.batch.Group
	if j.batch.Scope == ScopeNode && len(j.targets) == 1 {
		scopeKey = j.targets[0].Ref
	}
	if queueGeneration(cat, Settings{DirectURL: j.url, NodeURL: j.nodeURL}, j.batch.Scope, scopeKey) != j.generation {
		return RouteEvidence{}, errRouteChanged
	}
	var node *CatalogNode
	for i := range cat.Nodes {
		if cat.Nodes[i].Ref == target.Ref {
			node = &cat.Nodes[i]
			break
		}
	}
	if node == nil || node.Fingerprint != target.Fingerprint || node.Availability.RouteGeneration != target.Generation || !node.Availability.Available || node.Availability.Kernel != target.Kernel {
		return RouteEvidence{}, errRouteChanged
	}
	adapter := s.d.Adapters[target.Kernel]
	if adapter == nil || adapter.Status().State != Approved {
		return RouteEvidence{}, errRouteChanged
	}
	evidence, availability, err := adapter.Inspect(ctx, target.Ref)
	if err != nil || !availability.Available || !evidence.QuotaExcluded {
		return RouteEvidence{}, errRouteChanged
	}
	if evidence.PID <= 0 || evidence.StartTime == "" || evidence.Version == "" || evidence.Generation == "" || evidence.Route == "" || evidence.Attribution == "" {
		return RouteEvidence{}, errRouteChanged
	}
	if evidence.Fingerprint != target.Fingerprint || evidence.Generation != target.Generation || evidence.Ref != target.Ref || evidence.Kernel != target.Kernel {
		return RouteEvidence{}, errRouteChanged
	}
	s.mu.Lock()
	prev, ok := j.coreEvidence[target.Ref]
	if !ok {
		j.coreEvidence[target.Ref] = evidence
	} else if prev.PID != evidence.PID || prev.StartTime != evidence.StartTime || prev.Version != evidence.Version || prev.Generation != evidence.Generation || prev.Route != evidence.Route || prev.Attribution != evidence.Attribution || prev.Kernel != evidence.Kernel || prev.Fingerprint != evidence.Fingerprint {
		s.mu.Unlock()
		return RouteEvidence{}, errRouteChanged
	}
	s.mu.Unlock()
	return evidence, nil
}

func (s *Service) recordSkip(j *job, index int, target queueTarget) {
	reason := target.Reason
	if reason == "" {
		reason = ReasonAdapterUnverified
	}
	s.recordTerminal(j, index, target, "skipped", reason, 0)
}

func (s *Service) recordTerminal(j *job, index int, target queueTarget, status, reason string, bytes uint64) {
	result := Result{
		Ref: target.Ref, Kernel: target.Kernel, Fingerprint: target.Fingerprint, Generation: target.Generation,
		RouterClass: j.class, Status: status, Reason: reason, Bytes: bytes,
	}
	if target.Direct {
		result.Kernel = Direct
		result.Fingerprint = directFingerprint(j.url)
		result.Bypass = Unverified
		result.QuotaAccounting = Unverified
	}
	s.recordRow(j, index, result)
}

func (s *Service) recordRow(j *job, index int, result Result) {
	s.mu.Lock()
	result.At = time.Now()
	if index < len(j.batch.Rows) {
		row := &j.batch.Rows[index]
		row.Status = result.Status
		row.Reason = result.Reason
		row.Bytes = result.Bytes
		row.QuotaAccounting = result.QuotaAccounting
		if row.Fingerprint == "" {
			row.Fingerprint = result.Fingerprint
		}
	}
	switch result.Status {
	case "skipped":
		j.batch.Skipped++
	case "ok":
		j.batch.Done++
	}
	j.baseBytes += result.Bytes
	j.batch.ActualBytes = j.baseBytes
	j.batch.CurrentRef = ""
	j.batch.CurrentMbps = nil
	j.partial = nil
	// Пропуски живут в строках пачки целиком. Журнал хранит только состоявшиеся замеры,
	// иначе длинный список вытеснит готовый прямой результат.
	if result.Status != "skipped" {
		s.results = appendResult(s.results, result)
	}
	s.mu.Unlock()
	s.publish()
}

func (s *Service) sealRest(j *job, from int, cancelled bool) {
	s.mu.Lock()
	now := time.Now()
	for i := from; i < len(j.targets); i++ {
		if i < len(j.batch.Rows) {
			status := j.batch.Rows[i].Status
			if status != "pending" && status != "running" && status != "" {
				continue
			}
		}
		target := j.targets[i]
		result := Result{
			Ref: target.Ref, Kernel: target.Kernel, Fingerprint: target.Fingerprint, Generation: target.Generation,
			RouterClass: j.class, At: now,
		}
		if target.Direct {
			result.Kernel = Direct
			result.Fingerprint = directFingerprint(j.url)
			result.Bypass = Unverified
			result.QuotaAccounting = Unverified
		}
		switch {
		case !target.Eligible:
			result.Status = "skipped"
			result.Reason = target.Reason
			if result.Reason == "" {
				result.Reason = ReasonAdapterUnverified
			}
			j.batch.Skipped++
		case cancelled:
			result.Status = "cancelled"
			result.Reason = "cancelled"
		default:
			result.Status = "interrupted"
			result.Reason = "interrupted"
		}
		if i < len(j.batch.Rows) {
			j.batch.Rows[i].Status = result.Status
			j.batch.Rows[i].Reason = result.Reason
		}
		if result.Status != "skipped" {
			s.results = appendResult(s.results, result)
		}
	}
	s.mu.Unlock()
}

func (s *Service) finishQueue(j *job, state string) {
	s.mu.Lock()
	now := time.Now()
	j.batch.FinishedAt = &now
	j.batch.CurrentRef = ""
	j.batch.CurrentMbps = nil
	j.batch.State = state
	j.partial = nil
	s.last = &j.batch
	s.active = nil
	s.mu.Unlock()
}

func cloneBatch(batch Batch) Batch {
	if batch.Rows != nil {
		batch.Rows = append([]QueueRow(nil), batch.Rows...)
	}
	if batch.CurrentMbps != nil {
		v := *batch.CurrentMbps
		batch.CurrentMbps = &v
	}
	return batch
}

func (s *Service) adapterStatuses() map[string]AdapterStatus {
	out := map[string]AdapterStatus{
		"xray":   {State: Unverified, Reason: ReasonAdapterUnverified},
		"mihomo": {State: Unverified, Reason: ReasonAdapterUnverified},
	}
	for name, adapter := range s.d.Adapters {
		if adapter == nil {
			continue
		}
		st := adapter.Status()
		if st.State == "" {
			st.State = Unverified
		}
		if st.State != Approved && st.Reason == "" {
			st.Reason = ReasonAdapterUnverified
		}
		out[name] = st
	}
	return out
}

func sameQueueRequest(job *job, req Request, settings Settings, generation string) bool {
	if job.batch.Scope != req.Scope || job.batch.Group != req.Group || job.url != settings.DirectURL || job.nodeURL != settings.NodeURL {
		return false
	}
	if req.Scope == ScopeNode {
		if len(job.targets) != 1 || job.targets[0].Ref != req.Node {
			return false
		}
	}
	if generation != "" && job.generation != generation {
		return false
	}
	return true
}

func (s *Service) launchNode(req Request) (Start, error) {
	if req.Group != "" || !nodeRefRE.MatchString(req.Node) {
		return Start{}, ErrInvalidRequest
	}
	s.mu.Lock()
	if !s.started || s.ctx.Err() != nil {
		s.mu.Unlock()
		return Start{}, ErrStopped
	}
	if s.active != nil {
		if sameQueueRequest(s.active, req, s.settings, "") {
			start := Start{BatchID: s.active.batch.ID, Joined: true, Batch: cloneBatch(s.active.batch)}
			s.mu.Unlock()
			return start, nil
		}
		busy := s.d.Guard.Snapshot()
		s.mu.Unlock()
		return Start{}, &BusyError{Operation: busy}
	}
	if busy := s.d.Guard.Snapshot(); busy.Kind != "" {
		s.mu.Unlock()
		return Start{}, &BusyError{Operation: busy}
	}
	s.mu.Unlock()
	if s.d.Catalog == nil {
		return Start{}, &UnavailableError{Reason: ReasonAdapterUnverified}
	}
	cat, err := s.catalog()
	if err != nil {
		return Start{}, err
	}
	var node *CatalogNode
	for i := range cat.Nodes {
		if cat.Nodes[i].Ref == req.Node {
			node = &cat.Nodes[i]
			break
		}
	}
	if node == nil {
		return Start{}, ErrUnknownRef
	}
	if !node.Availability.Available {
		reason := node.Availability.Reason
		if reason == "" {
			reason = ReasonAdapterUnverified
		}
		return Start{}, &UnavailableError{Reason: reason}
	}
	var adapter Adapter
	if s.d.Adapters != nil {
		adapter = s.d.Adapters[node.Availability.Kernel]
	}
	if adapter == nil || adapter.Status().State != Approved {
		return Start{}, &UnavailableError{Reason: ReasonAdapterUnverified}
	}
	inspectCtx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	evidence, avail, err := adapter.Inspect(inspectCtx, node.Ref)
	cancel()
	if err != nil {
		return Start{}, &UnavailableError{Reason: ReasonRouteUnverified}
	}
	if !avail.Available || !evidence.QuotaExcluded || evidence.PID <= 0 || evidence.StartTime == "" || evidence.Version == "" || evidence.Generation == "" || evidence.Route == "" || evidence.Attribution == "" || evidence.Ref != node.Ref || evidence.Fingerprint != node.Fingerprint || evidence.Kernel != node.Availability.Kernel {
		reason := avail.Reason
		if reason == "" {
			if !evidence.QuotaExcluded {
				reason = ReasonQuotaUnverified
			} else {
				reason = ReasonRouteUnverified
			}
		}
		return Start{}, &UnavailableError{Reason: reason}
	}
	profile := s.d.Profile()
	s.mu.Lock()
	settings := s.settings
	target := nodeTarget(*node, s.d.Adapters, profile.Limits.Speed.Bytes)
	target.Generation = evidence.Generation
	if !target.Eligible {
		s.mu.Unlock()
		return Start{}, &UnavailableError{Reason: target.Reason}
	}
	plan := queuePlan{
		Generation:    queueGeneration(cat, settings, ScopeNode, node.Ref),
		Targets:       []queueTarget{target},
		ExpectedBytes: target.ExpectedBytes,
	}
	start, run, err := s.prepareQueue(req, profile, settings, plan)
	s.mu.Unlock()
	if err != nil {
		return start, err
	}
	if start.Joined {
		return start, nil
	}
	s.publish()
	if run != nil {
		go run()
	}
	s.schedulePersist()
	return start, nil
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
