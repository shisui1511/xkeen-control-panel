package services

import (
	"context"
	"log"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/xrayapi"
)

// Учёт лимитов на Xray (D-02, D-03): счётчики исходящих StatsService
// (outbound>>>tag>>>traffic>>>uplink/downlink), запрос с шаблоном outbound>>> без
// сброса. Расход — дельты между опросами:
//   - первое чтение после старта панели или смены активного ядра — только базовая
//     линия, без прибавления;
//   - значение меньше прежнего — сброс счётчика ядра (перезапуск Xray): дельта равна
//     текущему значению;
//   - тег, которого нет в ответе (счётчик ещё не создан), пропускается без сдвига
//     базовой линии; тег, появившийся после базовой линии, считается с нуля.
//
// Ручная группа считается по своему тегу xcp-g-<id>, «авто»/«резерв» — по тегам
// узлов балансировщика (цели — TrafficTargets маршрутизации). Нет счётчиков (нет
// блока API панели, чужой api, ошибка gRPC, пустой ответ) — состояние no_counters,
// а не ложный ноль.

// xrayPollInterval — базовый период опроса счётчиков Xray (только при активном Xray).
const xrayPollInterval = 10 * time.Second

// xrayNoCountersBackoff — ступенчатый интервал опроса при последовательных
// ответах LimitDataNoCounters (10s -> 20s -> 40s -> 60s), чтобы не спамить
// gRPC-диалами при выключенной статистике Xray.
var xrayNoCountersBackoff = []time.Duration{
	10 * time.Second,
	20 * time.Second,
	40 * time.Second,
	60 * time.Second,
}

func xrayBackoffDelay(streak int) time.Duration {
	if streak <= 0 {
		return xrayNoCountersBackoff[0]
	}
	if streak >= len(xrayNoCountersBackoff) {
		return xrayNoCountersBackoff[len(xrayNoCountersBackoff)-1]
	}
	return xrayNoCountersBackoff[streak]
}

// xrayPollTimeout — предел одного опроса: подключение и запрос (сам запрос — 3 с).
const xrayPollTimeout = 5 * time.Second

// xrayFlushTimeout — короткий предел внеочередного снятия финальной дельты
// счётчиков Xray перед Stop/Restart/SwitchKernel.
const xrayFlushTimeout = 2 * time.Second

// XrayCounterSource — источник клиента gRPC Xray (его реализует *XrayGRPCService).
// release вызывается после запроса.
type XrayCounterSource interface {
	Acquire(ctx context.Context) (*xrayapi.Client, func(), error)
}

var _ XrayCounterSource = (*XrayGRPCService)(nil)

// SetXrayCounters задаёт источник счётчиков Xray. nil — опрос не идёт, при активном
// Xray состояние данных no_counters.
func (s *LimitsService) SetXrayCounters(src XrayCounterSource) {
	s.mu.Lock()
	s.xraySrc = src
	s.mu.Unlock()
}

// SetXrayPIDFunc задаёт источник текущего PID процесса Xray (0 — не запущен).
// Смена ненулевого PID позволяет точно отличить перезапуск Xray с накоплением
// трафика >= прошлой базы от обычного прироста в том же процессе.
func (s *LimitsService) SetXrayPIDFunc(fn func() int) {
	s.mu.Lock()
	s.xrayPIDF = fn
	s.mu.Unlock()
}

func (s *LimitsService) xrayPID() int {
	s.mu.RLock()
	fn := s.xrayPIDF
	s.mu.RUnlock()
	if fn == nil {
		return 0
	}
	return fn()
}

// xrayPollState — базовая линия опроса; защищена s.xrayPollMu.
type xrayPollState struct {
	// base — последнее значение uplink+downlink по тегу исходящего.
	base map[string]int64
	// primed — базовая линия снята: следующее чтение даёт дельты.
	primed bool
	// lastPID — последний ненулевой PID процесса Xray, с которого снята база.
	lastPID int
	// lastData — последнее записанное состояние данных (для журнала переходов).
	lastData string
	// noCountersStreak — число последовательных ответов LimitDataNoCounters.
	noCountersStreak int
	// lastSeenPID — последний наблюдаемый PID процесса Xray (включая ветку
	// no_counters), чтобы смена процесса сбрасывала backoff к 10 с.
	lastSeenPID int
}

// reset сбрасывает базовую линию и backoff: следующее чтение — с базового периода.
func (p *xrayPollState) reset() {
	p.base = nil
	p.primed = false
	p.lastPID = 0
	p.noCountersStreak = 0
	p.lastSeenPID = 0
}

// computeXrayDeltas вычисляет дельты по тегам исходящих Xray и обновляет p.
// При первом чтении (!p.primed) только фиксирует базовую линию и возвращает nil.
// При смене ненулевого PID (pid != p.lastPID) считает базу обнулённой и начисляет
// полное cur[tag] даже если v >= last.
func computeXrayDeltas(cur map[string]int64, pid int, p *xrayPollState) map[string]int64 {
	if !p.primed {
		base := make(map[string]int64, len(cur))
		for tag, v := range cur {
			base[tag] = v
		}
		p.base = base
		p.primed = true
		if pid > 0 {
			p.lastPID = pid
		}
		return nil
	}

	delta := make(map[string]int64, len(cur))
	pidChanged := pid > 0 && p.lastPID > 0 && pid != p.lastPID
	if pidChanged {
		// Процесс Xray перезапустился: счётчики нового процесса начинаются с 0,
		// поэтому все текущие значения — новая дельта, даже если v >= прошлой базы.
		p.base = make(map[string]int64, len(cur))
		for tag, v := range cur {
			delta[tag] = v
			p.base[tag] = v
		}
		p.lastPID = pid
		return delta
	}

	if p.base == nil {
		p.base = make(map[string]int64, len(cur))
	}
	for tag, v := range cur {
		last := p.base[tag]
		if v >= last {
			delta[tag] = v - last
		} else {
			// Счётчик уменьшился — ядро сбросило его (перезапуск Xray).
			delta[tag] = v
		}
		p.base[tag] = v
	}
	if pid > 0 {
		p.lastPID = pid
	}
	return delta
}

// xrayLoop опрашивает счётчики Xray раз в xrayPollInterval до Stop, применяя
// ступенчатый backoff (10s -> 20s -> 40s -> 60s) при последовательных ответах
// LimitDataNoCounters со сбросом на первом успехе или при смене PID Xray.
func (s *LimitsService) xrayLoop() {
	defer close(s.xrayDone)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-s.stopCh:
			cancel()
		case <-ctx.Done():
		}
	}()
	t := time.NewTicker(xrayPollInterval)
	defer t.Stop()
	skipTicks := 0
	for {
		select {
		case <-s.stopCh:
			return
		case <-t.C:
			if skipTicks > 0 && s.shouldKeepXrayBackoff() {
				skipTicks--
				continue
			}
			delay := s.pollXray(ctx, xrayPollTimeout)
			if delay > xrayPollInterval {
				skipTicks = int(delay/xrayPollInterval) - 1
			} else {
				skipTicks = 0
			}
		}
	}
}

// shouldKeepXrayBackoff возвращает true, если активный backoff ещё действует.
// Смена активного ядра или смена PID процесса Xray сбрасывают backoff сразу,
// чтобы новый процесс Xray опрашивался с базового периода 10 с.
func (s *LimitsService) shouldKeepXrayBackoff() bool {
	if s.activeKernel() != "xray" {
		s.xrayPollMu.Lock()
		s.xrayPoll.reset()
		s.xrayPollMu.Unlock()
		return false
	}
	pid := s.xrayPID()
	s.xrayPollMu.Lock()
	changed := false
	if pid <= 0 {
		s.xrayPoll.lastSeenPID = 0
	} else if pid != s.xrayPoll.lastSeenPID {
		s.xrayPoll.noCountersStreak = 0
		s.xrayPoll.lastSeenPID = pid
		changed = true
	}
	s.xrayPollMu.Unlock()
	return !changed
}

// FlushXrayCounters внеочередно снимает финальную дельту счётчиков Xray с коротким
// таймаутом перед остановкой, перезапуском или сменой ядра.
func (s *LimitsService) FlushXrayCounters(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	flushCtx, cancel := context.WithTimeout(ctx, xrayFlushTimeout)
	defer cancel()
	_ = s.pollXray(flushCtx, xrayFlushTimeout)
}

// pollXray — один опрос. Возвращает рекомендуемый интервал до следующего опроса.
// Активное ядро не Xray — базовая линия и backoff сбрасываются, данные не
// трогаются (состояние списка при другом ядре считает List).
func (s *LimitsService) pollXray(ctx context.Context, timeout time.Duration) time.Duration {
	s.xrayPollMu.Lock()
	defer s.xrayPollMu.Unlock()
	p := &s.xrayPoll

	if s.activeKernel() != "xray" {
		p.reset()
		return xrayPollInterval
	}

	pid := s.xrayPID()
	trackXraySeenPID(p, pid)

	t, ok := s.readTargets()
	if !ok {
		// Цели неизвестны: прибавлять некуда. Базовая линия остаётся — накопленное
		// посчитается следующим удачным опросом.
		return s.recordXrayNoCounters(p)
	}
	if !t.XrayManaged {
		// Маршрутизацией Xray не управляет панель: тегов групп нет.
		p.base = nil
		p.primed = false
		p.lastPID = 0
		return s.recordXrayNoCounters(p)
	}
	cur, err := s.readXrayCounters(ctx, timeout)
	if err != nil || len(cur) == 0 {
		return s.recordXrayNoCounters(p)
	}
	p.noCountersStreak = 0
	delta := computeXrayDeltas(cur, pid, p)
	if delta == nil {
		s.xrayData(p, LimitDataOK)
		return xrayPollInterval
	}

	groupBytes, all := aggregateXrayUsage(t, delta)
	s.xrayData(p, LimitDataOK)
	if all > 0 || len(groupBytes) > 0 {
		s.AddUsage(groupBytes, all)
	}
	return xrayPollInterval
}

func trackXraySeenPID(p *xrayPollState, pid int) {
	if pid <= 0 {
		p.lastSeenPID = 0
		return
	}
	if pid != p.lastSeenPID {
		p.noCountersStreak = 0
	}
	p.lastSeenPID = pid
}

func (s *LimitsService) recordXrayNoCounters(p *xrayPollState) time.Duration {
	s.xrayData(p, LimitDataNoCounters)
	if p.noCountersStreak < len(xrayNoCountersBackoff)-1 {
		p.noCountersStreak++
	}
	return xrayBackoffDelay(p.noCountersStreak)
}

func aggregateXrayUsage(t TrafficTargets, delta map[string]int64) (map[string]int64, int64) {
	groupBytes := map[string]int64{}
	for gid, g := range t.Groups {
		if g.Direct {
			continue
		}
		var sum int64
		for _, tag := range g.XrayTags {
			sum += delta[tag]
		}
		if sum > 0 {
			groupBytes[gid] = sum
		}
	}
	var all int64
	for _, tag := range t.XrayGlobalTags {
		all += delta[tag]
	}
	return groupBytes, all
}

// readXrayCounters читает счётчики исходящих: тег → uplink+downlink.
func (s *LimitsService) readXrayCounters(ctx context.Context, timeout time.Duration) (map[string]int64, error) {
	s.mu.RLock()
	src := s.xraySrc
	s.mu.RUnlock()
	if src == nil {
		return nil, nil
	}
	if timeout <= 0 {
		timeout = xrayPollTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client, release, err := src.Acquire(callCtx)
	if err != nil {
		return nil, err
	}
	defer release()
	pairs, err := client.OutboundCounters(callCtx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(pairs))
	for tag, p := range pairs {
		out[tag] = p.Uplink + p.Downlink
	}
	return out, nil
}

// xrayData записывает состояние данных опроса; переход в no_counters и обратно —
// одна строка журнала без подробностей ошибки.
func (s *LimitsService) xrayData(p *xrayPollState, state string) {
	s.setDataState(state)
	if p.lastData == state {
		return
	}
	switch {
	case state == LimitDataNoCounters:
		log.Printf("limits: счётчики Xray недоступны, учёт Xray приостановлен")
	case p.lastData == LimitDataNoCounters:
		log.Printf("limits: счётчики Xray снова доступны")
	}
	p.lastData = state
}
