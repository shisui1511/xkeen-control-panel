package proxyping

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routerprofile"
)

type DelayAPI interface {
	ProxyDelay(ctx context.Context, name, testURL string, timeout time.Duration) (int, error)
	ProviderProxyDelay(ctx context.Context, provider, name, testURL string, timeout time.Duration) (int, error)
}

type Deps struct {
	Publish      func(kind string)
	ActiveKernel func() string
	Mihomo       DelayAPI
	TLSPing      func(ctx context.Context, n nodes.Node) error
	XrayBin      func() string
	XrayCaps     func() nodes.Caps
	Fingerprints func() (map[string]string, error)
	Limits       func() Limits
	Profile      func() routerprofile.Profile
	Guard        *routerprofile.Guard
	MemAvailable func() (uint64, bool)
	TmpRoot      string
	KernelHelper func() (release func(), ok bool)
	Now          func() time.Time
}

type cachedResult struct {
	result      PingResult
	fingerprint string
}

type batchRun struct {
	batch     PingBatch
	ctx       context.Context
	cancel    context.CancelFunc
	done      chan struct{}
	terminal  string
	targets   map[string]Target
	excluded  map[string]bool
	completed map[string]bool
	inflight  map[string]context.CancelFunc
	results   map[string]PingResult
	// fpReady — отпечатки прочитаны после запуска пачки; до этого узлы не исключаются.
	fpReady bool
}

// Runner создаётся в main; Start не запускает замеров. Сетевую работу
// инициируют только Launch и Probe, независимо от жизни HTTP-запроса.
type Runner struct {
	d        Deps
	ctx      context.Context
	cancel   context.CancelFunc
	started  atomic.Bool
	mu       sync.Mutex
	wg       sync.WaitGroup
	active   *batchRun
	last     *PingBatch
	results  map[string]cachedResult
	lastPing time.Time
	fpMu     sync.Mutex
	fpAt     time.Time
	fp       map[string]string
	fpOK     bool
}

func New(d Deps) (*Runner, error) {
	if d.ActiveKernel == nil || d.TLSPing == nil {
		return nil, errors.New("ping_missing_dependency")
	}
	if d.TmpRoot == "" {
		d.TmpRoot = DefaultTmpRoot
	}
	if d.Profile == nil {
		d.Profile = func() routerprofile.Profile { return routerprofile.Detect(runtime.GOARCH, runtime.NumCPU()) }
	}
	if d.Guard == nil {
		d.Guard = routerprofile.NewGuard(d.Publish)
	}
	if d.MemAvailable == nil {
		d.MemAvailable = MemAvailable
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.XrayCaps == nil {
		d.XrayCaps = nodes.CapsLatest
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Runner{d: d, ctx: ctx, cancel: cancel, results: make(map[string]cachedResult)}, nil
}

func (r *Runner) Start() { r.started.CompareAndSwap(false, true) }

func (r *Runner) Stop() {
	r.mu.Lock()
	r.cancel()
	if r.active != nil {
		r.active.cancel()
	}
	r.mu.Unlock()
	r.wg.Wait()
}

func (r *Runner) Launch(req Request) (PingStart, error) {
	return r.launch(req, nil)
}

// onStart передаёт Probe собственную пачку под тем же замком, что и Launch.
func (r *Runner) launch(req Request, onStart func(*batchRun)) (PingStart, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.started.Load() || r.ctx.Err() != nil {
		return PingStart{}, ErrStopped
	}
	if r.active != nil {
		// Пользовательский запуск присоединяется только к такой же проверке
		// (тот же охват и группа). Автоматический выбор откладывается.
		if onStart != nil || !sameCheck(r.active.batch, req) {
			return PingStart{}, &BusyError{Operation: r.d.Guard.Snapshot()}
		}
		start := PingStart{BatchID: r.active.batch.ID, Joined: true, Batch: r.active.batch}
		return start, nil
	}
	if len(req.Targets) == 0 {
		return PingStart{}, ErrNoTargets
	}
	if req.Kernel == "" {
		req.Kernel = r.d.ActiveKernel()
	}
	if req.Method == "" {
		req.Method = MethodXray
	}
	if req.Scope == "" {
		req.Scope = ScopeAll
	}
	if req.Method != MethodXray && req.Method != MethodMihomo && req.Method != MethodTLS {
		return PingStart{}, errors.New("ping_invalid_method")
	}
	id, err := randomID()
	if err != nil {
		return PingStart{}, errors.New(ReasonStart)
	}
	release, current := r.d.Guard.TryAcquire(routerprofile.OperationPing, id)
	if release == nil {
		return PingStart{}, &BusyError{Operation: current}
	}
	launched := false
	defer func() {
		if !launched {
			release()
		}
	}()
	profile := r.d.Profile()
	l := r.limits(profile)
	class := routerprofile.Class(l.Class)
	if onStart == nil && !req.Confirmed && (class == routerprofile.Weak || class == routerprofile.Minimal) {
		return PingStart{}, &ConfirmationError{Profile: profile}
	}
	if onStart != nil {
		l = conservativeLimits(l)
	}
	l, memoryCheck, memErr := r.checkMemory(l)
	if memErr != nil {
		return PingStart{}, memErr
	}
	bin := ""
	if req.Method == MethodXray && r.d.XrayBin != nil {
		bin = r.d.XrayBin()
		if st, err := os.Stat(bin); err != nil || st.IsDir() || st.Mode()&0o111 == 0 {
			bin = ""
		}
	}
	if bin != "" {
		releaseHelper, ok := r.tryHelper()
		if !ok {
			return PingStart{}, ErrKernelBusy
		}
		releaseHelper()
	}
	req.Targets = append([]Target(nil), req.Targets...)
	targetMap := make(map[string]Target, len(req.Targets))
	for i := range req.Targets {
		t := &req.Targets[i]
		if t.Ref == "" {
			return PingStart{}, errors.New("ping_invalid_target")
		}
		if _, exists := targetMap[t.Ref]; exists {
			return PingStart{}, errors.New("ping_duplicate_target")
		}
		if t.Fingerprint == "" {
			t.Fingerprint = Fingerprint(t.Node)
		}
		targetMap[t.Ref] = *t
	}
	ctx, cancel := context.WithCancel(r.ctx)
	b := &batchRun{
		batch: PingBatch{
			ID: id, State: StateRunning, Scope: req.Scope, Group: req.Group, Kernel: req.Kernel,
			Method: req.Method, Total: len(req.Targets), StartedAt: r.d.Now(), MemoryCheck: memoryCheck,
		},
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
	}
	b.targets, b.excluded, b.completed, b.inflight, b.results = targetMap, make(map[string]bool), make(map[string]bool), make(map[string]context.CancelFunc), make(map[string]PingResult)
	r.active = b
	if onStart != nil {
		onStart(b)
	}
	start := PingStart{BatchID: id, Batch: b.batch}
	r.wg.Add(1)
	launched = true
	go r.run(b, req, l, bin, release)
	r.publish("batch")
	return start, nil
}

func (r *Runner) publish(kind string) {
	if r.d.Publish != nil {
		r.d.Publish(kind)
	}
}

func (r *Runner) limits(profile routerprofile.Profile) Limits {
	l := limitsFor(profile)
	if r.d.Limits != nil {
		l = r.d.Limits()
	}
	if l.Parallel < 1 {
		l.Parallel = 1
	}
	if l.Parallel > 8 {
		l.Parallel = 8
	}
	if l.ChunkSize < 1 || l.ChunkSize > 96 {
		l.ChunkSize = 12
	}
	return l
}

func conservativeLimits(l Limits) Limits {
	safe := limitsFor(routerprofile.Profile{Class: routerprofile.Minimal, Limits: routerprofile.MinimalLimits()})
	safe.Parallel = min(l.Parallel, safe.Parallel)
	safe.ChunkSize = min(l.ChunkSize, safe.ChunkSize)
	return safe
}

func (r *Runner) checkMemory(l Limits) (Limits, string, *MemoryError) {
	available, ok := r.d.MemAvailable()
	if !ok {
		return conservativeLimits(l), "unknown", nil
	}
	if available < l.MinMemAvail {
		return l, "known", &MemoryError{
			NeedMiB: (l.MinMemAvail + routerprofile.MiB - 1) / routerprofile.MiB,
			FreeMiB: available / routerprofile.MiB,
		}
	}
	return l, "known", nil
}

func (r *Runner) run(b *batchRun, req Request, l Limits, bin string, release func()) {
	defer r.wg.Done()
	defer b.cancel()
	state, reason := StateDone, ""
	defer func() {
		r.mu.Lock()
		if b.terminal != "" {
			state = b.terminal
		} else if b.ctx.Err() != nil {
			state = StateCancelled
		}
		// Сбой старта из-за отмены — не причина пачки: отменённая или прерванная
		// сменой ядра пачка идёт без reason_code.
		if state == StateCancelled || state == StateKernelChanged {
			reason = ""
		}
		now := r.d.Now()
		b.batch.State, b.batch.ReasonCode, b.batch.FinishedAt = state, reason, &now
		last := b.batch
		r.last, r.active = &last, nil
		release()
		close(b.done)
		r.mu.Unlock()
		r.publish("batch")
	}()
	watchCtx, stopWatch := context.WithCancel(b.ctx)
	watchDone := make(chan struct{})
	go func() { defer close(watchDone); r.watch(watchCtx, b, req.Kernel) }()
	defer func() { stopWatch(); <-watchDone }()
	r.syncFingerprints(true)
	method := req.Method
	if method == MethodXray && bin == "" {
		method = MethodTLS
		r.mu.Lock()
		b.batch.FallbackReason = FallbackNoXrayBinary
		r.mu.Unlock()
	}
	for from := 0; from < len(req.Targets) && b.ctx.Err() == nil; {
		var releaseHelper func()
		if method == MethodXray {
			var ok bool
			releaseHelper, ok = r.tryHelper()
			if !ok {
				state, reason = StateFailed, ReasonKernelBusy
				return
			}
		}
		var memoryCheck string
		var memErr *MemoryError
		l, memoryCheck, memErr = r.checkMemory(l)
		if memoryCheck == "unknown" || memErr != nil {
			r.mu.Lock()
			if memoryCheck == "unknown" {
				b.batch.MemoryCheck = memoryCheck
			}
			b.batch.MemoryError = memErr
			r.mu.Unlock()
		}
		if memErr != nil {
			if releaseHelper != nil {
				releaseHelper()
			}
			state, reason = StateFailed, ReasonLowMemory
			return
		}
		to := min(from+l.ChunkSize, len(req.Targets))
		targets := req.Targets[from:to]
		from = to
		if method != MethodXray {
			r.workDirect(b, req, targets, l.Parallel, method)
			continue
		}
		caps := r.xrayCaps()
		var xrayTargets, tlsTargets, badTargets []Target
		for _, target := range targets {
			switch {
			case !target.Xray:
				tlsTargets = append(tlsTargets, target)
			case !xrayEmitsWithCaps(target, caps):
				// Исходящее узла не собрать: узел не валит кусок, у него свой отказ.
				badTargets = append(badTargets, target)
			default:
				xrayTargets = append(xrayTargets, target)
			}
		}
		p, err := r.startChunk(b, bin, xrayTargets, caps, releaseHelper)
		if p != nil {
			r.workXray(b, req, p, xrayTargets, l.Parallel)
		}
		r.workDirect(b, req, tlsTargets, l.Parallel, MethodTLS)
		r.work(b, badTargets, l.Parallel, func(context.Context, int) PingResult {
			return PingResult{Kernel: req.Kernel, Method: MethodXray, Status: StatusError, Reason: ReasonStart, At: r.d.Now()}
		})
		if errors.Is(err, errXrayRejected) {
			// Временный Xray отверг конфиг куска (исходящее одного из узлов):
			// это не сбой всей пачки. Узлы куска проверяются по TLS, следующие
			// куски — своим процессом.
			r.mu.Lock()
			if b.batch.FallbackReason == "" {
				b.batch.FallbackReason = FallbackXrayRejected
			}
			r.mu.Unlock()
			r.workDirect(b, req, xrayTargets, l.Parallel, MethodTLS)
			continue
		}
		if err != nil {
			state, reason = StateFailed, ReasonStart
			if req.Scope == ScopeRepick && b.ctx.Err() == nil {
				r.probeMissing(b, req, l.Parallel)
			}
			return
		}
	}
}

func (r *Runner) tryHelper() (func(), bool) {
	if r.d.KernelHelper == nil {
		return func() {}, true
	}
	return r.d.KernelHelper()
}

func (r *Runner) xrayCaps() nodes.Caps {
	if r.d.XrayCaps != nil {
		return r.d.XrayCaps()
	}
	return nodes.CapsLatest()
}

func (r *Runner) startChunk(b *batchRun, bin string, targets []Target, caps nodes.Caps, release func()) (*tempXray, error) {
	defer release()
	if len(targets) == 0 || b.ctx.Err() != nil {
		return nil, b.ctx.Err()
	}
	return startTempXrayWithCaps(b.ctx, bin, r.d.TmpRoot, targets, caps)
}

func (r *Runner) workXray(b *batchRun, req Request, p *tempXray, targets []Target, parallel int) {
	defer p.stop()
	r.work(b, targets, parallel, func(ctx context.Context, i int) PingResult { return r.measure(ctx, req, p.ports[i]) })
}

func (r *Runner) workDirect(b *batchRun, req Request, targets []Target, parallel int, method string) {
	r.work(b, targets, parallel, func(ctx context.Context, i int) PingResult {
		return r.directMeasure(ctx, req, targets[i], method)
	})
}

func (r *Runner) work(b *batchRun, targets []Target, parallel int, measure func(context.Context, int) PingResult) {
	var wg sync.WaitGroup
	jobs := make(chan int)
	for range min(parallel, len(targets)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if b.ctx.Err() != nil {
					return
				}
				r.refreshFingerprints()
				r.mu.Lock()
				r.excludeChangedLocked(b, targets[i])
				if b.excluded[targets[i].Ref] {
					r.mu.Unlock()
					continue
				}
				ctx, cancel := context.WithCancel(b.ctx)
				b.inflight[targets[i].Ref] = cancel
				r.mu.Unlock()
				result := measure(ctx, i)
				if ctx.Err() == nil {
					r.save(b, targets[i], result)
				}
				cancel()
				r.mu.Lock()
				delete(b.inflight, targets[i].Ref)
				r.mu.Unlock()
			}
		}()
	}
dispatch:
	for i := range targets {
		select {
		case <-b.ctx.Done():
			break dispatch
		case jobs <- i:
		}
	}
	close(jobs)
	wg.Wait()
}

func probeTimeout(req Request) time.Duration { return max(5*time.Second, req.Timeout) }

func failure(err error, reason string) (string, string) {
	var ne net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return StatusTimeout, ReasonTimeout
	}
	return StatusError, reason
}

func (r *Runner) measure(ctx context.Context, req Request, port int) PingResult {
	proxyURL := &url.URL{Scheme: "socks5h", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: probeTimeout(req)}
	result := PingResult{Kernel: req.Kernel, Method: MethodXray, Status: StatusError, Reason: ReasonTunnel}
	var sum, good int
	for i := 0; i < 3 && ctx.Err() == nil; i++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
		if err != nil {
			break
		}
		start := time.Now()
		resp, err := client.Do(request)
		if err != nil {
			result.Status, result.Reason = failure(err, ReasonTunnel)
			continue
		}
		_ = resp.Body.Close()
		// Страница блокировки или 5xx промежуточного прокси — не живой узел
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			result.Status, result.Reason = StatusError, ReasonTunnel
			continue
		}
		if i > 0 {
			sum += max(1, int(time.Since(start).Milliseconds()))
			good++
		}
	}
	if good > 0 {
		result.MS, result.Status, result.Reason = sum/good, StatusOK, ""
	}
	result.At = r.d.Now()
	return result
}

func (r *Runner) save(b *batchRun, target Target, result PingResult) {
	r.refreshFingerprints()
	r.mu.Lock()
	r.excludeChangedLocked(b, target)
	if b.ctx.Err() != nil || b.excluded[target.Ref] {
		r.mu.Unlock()
		return
	}
	previous := r.results[target.Ref]
	if previous.fingerprint != target.Fingerprint {
		previous = cachedResult{}
	}
	history := append(previous.result.History, PingPoint{MS: result.MS, Status: result.Status, At: result.At})
	if len(history) > 20 {
		history = append([]PingPoint(nil), history[len(history)-20:]...)
	}
	result.History = history
	r.results[target.Ref] = cachedResult{result, target.Fingerprint}
	b.results[target.Ref], b.completed[target.Ref] = result, true
	b.batch.Done++
	now := time.Now()
	notify := now.Sub(r.lastPing) >= 500*time.Millisecond
	if notify {
		r.lastPing = now
	}
	r.mu.Unlock()
	if notify {
		r.publish("ping")
	}
}

func (r *Runner) Snapshot() PingSnapshot {
	r.refreshFingerprints()
	r.mu.Lock()
	defer r.mu.Unlock()
	out := PingSnapshot{Profile: r.d.Profile(), Heavy: r.d.Guard.Snapshot(), Results: make(map[string]PingResult, len(r.results))}
	if r.active != nil {
		b := r.active.batch
		out.Batch = &b
	} else if r.last != nil {
		b := *r.last
		out.Batch = &b
	}
	for ref, c := range r.results {
		result := c.result
		result.History = append([]PingPoint(nil), result.History[max(0, len(result.History)-10):]...)
		out.Results[ref] = result
	}
	return out
}

func (r *Runner) directMeasure(ctx context.Context, req Request, target Target, method string) PingResult {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout(req))
	defer cancel()
	result := PingResult{Kernel: req.Kernel, Method: method}
	start := time.Now()
	var err error
	reason := ReasonTLS
	if method == MethodMihomo {
		reason = ReasonDelay
		switch {
		case r.d.Mihomo == nil:
			err = errors.New(ReasonDelay)
		case target.MihomoProvider != "":
			result.MS, err = r.d.Mihomo.ProviderProxyDelay(ctx, target.MihomoProvider, target.MihomoName, req.URL, probeTimeout(req))
		default:
			result.MS, err = r.d.Mihomo.ProxyDelay(ctx, target.MihomoName, req.URL, probeTimeout(req))
		}
	} else {
		err = r.d.TLSPing(ctx, target.Node)
		result.MS = max(1, int(time.Since(start).Milliseconds()))
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) {
			reason = ReasonResolve
		}
	}
	if err == nil {
		result.Status = StatusOK
	} else {
		result.MS = 0
		result.Status, result.Reason = failure(err, reason)
	}
	result.At = r.d.Now()
	return result
}

// Cancel ждёт уборки, чтобы следующий Launch не пересёкся с ещё живым процессом.
func (r *Runner) Cancel() (PingBatch, error) {
	r.mu.Lock()
	b := r.active
	if b == nil {
		var last PingBatch
		if r.last != nil {
			last = *r.last
		}
		r.mu.Unlock()
		return last, nil
	}
	if b.terminal == "" {
		b.terminal = StateCancelled
	}
	b.cancel()
	r.mu.Unlock()
	<-b.done
	r.mu.Lock()
	out := b.batch
	r.mu.Unlock()
	return out, nil
}

func (r *Runner) watch(ctx context.Context, b *batchRun, kernel string) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if r.d.ActiveKernel() != kernel {
				r.mu.Lock()
				if b.terminal == "" {
					b.terminal = StateKernelChanged
				}
				b.cancel()
				r.mu.Unlock()
				return
			}
			r.refreshFingerprints()
		}
	}
}

// refreshFingerprints сериализует чтение каталога, не держит mu во время I/O
// и сохраняет новые отпечатки атомарно с удалением устаревших результатов.
func (r *Runner) refreshFingerprints() { r.syncFingerprints(false) }

// syncFingerprints с force читает каталог без двухсекундного кэша: так пачка
// начинает с отпечатков не старше себя. Пачка исключает узлы только по
// отпечаткам, чтение которых началось после её запуска (fpReady): карта,
// прочитанная до «Применить», не знает новых и изменённых узлов.
func (r *Runner) syncFingerprints(force bool) {
	if r.d.Fingerprints == nil {
		return
	}
	r.fpMu.Lock()
	defer r.fpMu.Unlock()
	if !force && time.Since(r.fpAt) < 2*time.Second {
		return
	}
	r.fpAt = time.Now()
	r.mu.Lock()
	readFor := r.active
	r.mu.Unlock()
	fp, err := r.d.Fingerprints()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fpOK = err == nil
	if err != nil {
		return
	}
	if readFor != nil && readFor == r.active {
		readFor.fpReady = true
	}
	r.fp = make(map[string]string, len(fp))
	for ref, fingerprint := range fp {
		r.fp[ref] = fingerprint
	}
	for ref, c := range r.results {
		if current, ok := r.fp[ref]; !ok || current != c.fingerprint {
			delete(r.results, ref)
		}
	}
	if b := r.active; b != nil {
		for _, target := range b.targets {
			r.excludeChangedLocked(b, target)
		}
	}
}

func (r *Runner) excludeChangedLocked(b *batchRun, target Target) {
	if !r.fpOK || !b.fpReady || b.excluded[target.Ref] {
		return
	}
	if current, ok := r.fp[target.Ref]; ok && current == target.Fingerprint {
		return
	}
	ref := target.Ref
	b.excluded[ref] = true
	b.batch.Excluded++
	delete(r.results, ref)
	delete(b.results, ref)
	if b.completed[ref] {
		b.batch.Done--
		delete(b.completed, ref)
	}
	if cancel := b.inflight[ref]; cancel != nil {
		cancel()
	}
}

// sameCheck — идущая пачка отвечает на тот же запрос: совпадают охват и группа.
func sameCheck(b PingBatch, req Request) bool {
	scope := req.Scope
	if scope == "" {
		scope = ScopeAll
	}
	return b.Scope == scope && b.Group == req.Group
}

// Probe возвращает nil, когда повторный выбор надо отложить. Пустая карта
// означает завершённую проверку без кандидатов.
func (r *Runner) Probe(ctx context.Context, req Request) map[string]PingResult {
	if ctx.Err() != nil || !r.started.Load() || r.ctx.Err() != nil {
		return nil
	}
	if len(req.Targets) == 0 {
		return map[string]PingResult{}
	}
	req.Scope = ScopeRepick
	var own *batchRun
	if _, err := r.launch(req, func(b *batchRun) { own = b }); err != nil {
		return nil
	}
	select {
	case <-ctx.Done():
		own.cancel()
		return nil
	case <-r.ctx.Done():
		return nil
	case <-own.done:
		r.mu.Lock()
		defer r.mu.Unlock()
		if own.batch.State != StateDone && own.batch.ReasonCode != ReasonStart {
			return nil
		}
		out := make(map[string]PingResult, len(own.results))
		for ref, result := range own.results {
			result.History = append([]PingPoint(nil), result.History[max(0, len(result.History)-10):]...)
			out[ref] = result
		}
		return out
	}
}

// Запасная проверка после сбоя процесса остаётся внутри той же пачки и допуска.
func (r *Runner) probeMissing(b *batchRun, req Request, parallel int) {
	var missing []Target
	r.mu.Lock()
	for _, target := range req.Targets {
		if !b.completed[target.Ref] && !b.excluded[target.Ref] {
			missing = append(missing, target)
		}
	}
	r.mu.Unlock()
	r.workDirect(b, req, missing, parallel, MethodTLS)
}
