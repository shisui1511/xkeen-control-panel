package routing

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
	"gopkg.in/yaml.v3"

	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/sources"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// speedMihomoProduction — продуктовый выпуск loopback-слушателя xcp-spd-in и
// скрытой служебной группы xcp-spd-grp (temp_process: no) для Mihomo >= 1.19.31.
// В состоянии покоя xcp-spd-grp замкнута на REJECT; Open переключает её на
// измеряемый узел, а Close возвращает в REJECT, не трогая пользовательские группы.
// Двойное исключение из квот выполняется в TrafficQuotaService.processConnSnapshot
// и LimitsService.ObserveMihomo по conn.Metadata.InboundName == "xcp-spd-in".
const speedMihomoProduction = true

const (
	speedMihomoListener   = "xcp-spd-in"
	speedMihomoGroup      = "xcp-spd-grp"
	speedMihomoStateFile  = "speed-mihomo.json"
	reasonMihomoClash     = "mihomo_listener_unsupported"
	reasonMihomoAmbiguous = "mihomo_route_ambiguous"
	reasonMihomoCollision = "mihomo_listener_collision"
	reasonMihomoState     = "mihomo_state_unavailable"
	reasonMihomoAPI       = "mihomo_api_unavailable"
	reasonMihomoVersion   = "mihomo_version_unknown"
	reasonMihomoProcess   = "mihomo_process_unproven"
	reasonMihomoExternal  = "mihomo_listener_exposed"
)

// speedMihomoEmit — слушатель и скрытая группа, которые генератор добавляет в профиль.
type speedMihomoEmit struct {
	Generation string
	Name       string
	GroupName  string
	Port       int
	User       string
	Pass       string
}

func (e speedMihomoEmit) ready() bool {
	return e.Port > 0 && e.Name != "" && e.GroupName != "" && e.User != "" && e.Pass != ""
}

// speedMihomoState — приватное состояние одного подготовленного слушателя Mihomo.
// Пароль нужен ядру и набору соединения; в журнал он не пишется.
type speedMihomoState struct {
	Owner      string `json:"owner"`
	Generation string `json:"generation"`
	GroupName  string `json:"group_name"`
	Listener   string `json:"listener"`
	Port       int    `json:"port"`
	User       string `json:"user"`
	Pass       string `json:"pass"`
}

type pendingSpeedMihomo struct {
	state   speedMihomoState
	drop    bool
	refusal string
}

type speedMihomoBaseProof struct {
	Evidence speedtest.RouteEvidence
	Reason   string
	Proven   bool
	State    speedMihomoState
	PID      int
	Start    string
	Now      string
}

type speedMihomoProof struct {
	Evidence speedtest.RouteEvidence
	Reason   string
	Proven   bool
	State    speedMihomoState
	PID      int
	Start    string
	Now      string
	NodeName string
}

// speedMihomoLifetimeProven — подтверждено двойное исключение соединений
// слушателя xcp-spd-in до агрегации статистики и квот (traffic.go и limits_mihomo.go).
func speedMihomoLifetimeProven() bool { return true }

// speedMihomoVersionToken извлекает релизный номер из строки версии или вывода
// `mihomo -v`. Alpha-сборки и пустая строка возвращают пустую строку.
func speedMihomoVersionToken(raw string) string {
	line := strings.TrimSpace(raw)
	if nl := strings.IndexByte(line, '\n'); nl >= 0 {
		line = strings.TrimSpace(line[:nl])
	}
	if line == "" {
		return ""
	}
	lower := strings.ToLower(line)
	if strings.HasPrefix(lower, "alpha") || strings.Contains(lower, " alpha") {
		return ""
	}
	if _, st := configlayer.ParseKernelVersion(line); st == configlayer.VersionOK {
		tok := strings.Fields(line)[0]
		return strings.TrimPrefix(strings.TrimPrefix(tok, "v"), "V")
	}
	for _, field := range strings.Fields(line) {
		if _, st := configlayer.ParseKernelVersion(field); st == configlayer.VersionOK {
			return strings.TrimPrefix(strings.TrimPrefix(field, "v"), "V")
		}
	}
	return ""
}

// speedMihomoVersionOK — релиз Mihomo не ниже FeatureMihomoSpeedtest (1.19.31).
// Alpha и пустая строка отклоняются.
func speedMihomoVersionOK(raw string) bool {
	tok := speedMihomoVersionToken(raw)
	if tok == "" {
		return false
	}
	return configlayer.FeatureAvailable(configlayer.KernelMihomo, tok, configlayer.FeatureMihomoSpeedtest) == configlayer.Available
}

// speedMihomoInboundSerialized — то же условие для учёта по имени входа.
func speedMihomoInboundSerialized(raw string) bool { return speedMihomoVersionOK(raw) }

func (s *Service) speedMihomoAllowed() bool {
	return speedMihomoProduction || s.speedMihomoFixture.Load()
}

func (s *Service) enableSpeedMihomoFixture() { s.speedMihomoFixture.Store(true) }

// bindSpeedMihomoQuota связывает учёт с очисткой задания (для стендовых тестов).
func (s *Service) bindSpeedMihomoQuota(_ func(services.MeasurementBinding), clear func(string)) {
	s.speedMu.Lock()
	s.speedMihomoClear = clear
	s.speedMu.Unlock()
}

func (s *Service) clearSpeedMihomoJob() {
	s.speedMu.Lock()
	clear := s.speedMihomoClear
	s.speedMu.Unlock()
	if clear != nil {
		clear("")
	}
}

func (s *Service) acquireMihomoSlot(ctx context.Context) error {
	if s.speedMihomoSlot == nil {
		return nil
	}
	select {
	case s.speedMihomoSlot <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) releaseMihomoSlot() {
	if s.speedMihomoSlot == nil {
		return
	}
	select {
	case <-s.speedMihomoSlot:
	default:
	}
}

// MihomoSpeedAdapter возвращает продуктовый адаптер active-core speedtest Mihomo.
func (s *Service) MihomoSpeedAdapter() speedtest.Adapter { return mihomoSpeedAdapter{s: s} }

func (s *Service) mihomoSpeedAdapter() speedtest.Adapter { return s.MihomoSpeedAdapter() }

type mihomoSpeedAdapter struct{ s *Service }

func (a mihomoSpeedAdapter) Status() speedtest.AdapterStatus {
	version := ""
	if a.s.d.KernelVersion != nil {
		version = strings.TrimSpace(a.s.d.KernelVersion(configlayer.KernelMihomo))
	}
	if !speedMihomoProduction || (!a.s.speedMihomoFixture.Load() && !speedMihomoVersionOK(version)) {
		return speedtest.AdapterStatus{
			State:  speedtest.Unverified,
			Reason: speedtest.ReasonAdapterUnverified,
		}
	}
	if a.s.d.Mihomo == nil || !a.s.d.Mihomo.HasController() {
		return speedtest.AdapterStatus{
			State:  speedtest.Unavailable,
			Reason: speedtest.ReasonRouteUnverified,
		}
	}
	return speedtest.AdapterStatus{State: speedtest.Approved}
}

func (a mihomoSpeedAdapter) Inspect(ctx context.Context, ref string) (speedtest.RouteEvidence, speedtest.Availability, error) {
	proof, err := a.s.assessSpeedMihomo(ctx, ref)
	if err != nil {
		return speedtest.RouteEvidence{}, speedtest.Availability{}, err
	}
	compatible := a.s.speedMihomoFixture.Load() || speedMihomoVersionOK(proof.Evidence.Version)
	available := proof.Proven && proof.Evidence.QuotaExcluded && speedMihomoLifetimeProven() && compatible
	reason := ""
	if !available {
		if proof.Proven && !compatible {
			reason = speedtest.ReasonAdapterUnverified
		} else {
			reason = publicSpeedReason(proof.Reason)
		}
	}
	return proof.Evidence, speedtest.Availability{
		Available:       available,
		Reason:          reason,
		Kernel:          configlayer.KernelMihomo,
		RouteGeneration: proof.Evidence.Generation,
	}, nil
}

func (a mihomoSpeedAdapter) Open(ctx context.Context, ref string) (speedtest.RouteLease, error) {
	if err := a.s.acquireMihomoSlot(ctx); err != nil {
		return nil, err
	}
	releaseOnErr := true
	defer func() {
		if releaseOnErr {
			a.s.releaseMihomoSlot()
		}
	}()

	proof, err := a.s.assessSpeedMihomo(ctx, ref)
	if err != nil {
		return nil, err
	}
	compatible := a.s.speedMihomoFixture.Load() || speedMihomoVersionOK(proof.Evidence.Version)
	if !proof.Proven || !proof.Evidence.QuotaExcluded || !speedMihomoLifetimeProven() || !compatible {
		reason := publicSpeedReason(proof.Reason)
		if proof.Proven && !compatible {
			reason = speedtest.ReasonAdapterUnverified
		}
		return nil, &speedtest.UnavailableError{Reason: reason}
	}
	if err := a.s.d.Mihomo.SelectProxy(ctx, speedMihomoGroup, proof.NodeName); err != nil {
		a.s.resetSpeedMihomoGroup()
		return nil, &speedtest.UnavailableError{Reason: publicSpeedReason(reasonMihomoAPI)}
	}
	now, err := a.s.d.Mihomo.ProxyNow(ctx, speedMihomoGroup)
	if err != nil || now != proof.NodeName {
		a.s.resetSpeedMihomoGroup()
		reason := speedtest.ReasonRouteUnverified
		if err != nil {
			reason = reasonMihomoAPI
		}
		return nil, &speedtest.UnavailableError{Reason: publicSpeedReason(reason)}
	}

	releaseOnErr = false
	return &mihomoSpeedLease{
		s: a.s, state: proof.State, pid: proof.PID, start: proof.Start,
		version: proof.Evidence.Version, ref: proof.Evidence.Ref,
		nodeName: proof.NodeName, fingerprint: proof.Evidence.Fingerprint,
		generation: proof.Evidence.Generation,
	}, nil
}

func (s *Service) resetSpeedMihomoGroup() {
	if s.d.Mihomo == nil || !s.d.Mihomo.HasController() {
		return
	}
	rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.d.Mihomo.SelectProxy(rctx, speedMihomoGroup, mihomoReject)
}

type mihomoSpeedLease struct {
	s           *Service
	state       speedMihomoState
	pid         int
	start       string
	version     string
	ref         string
	nodeName    string
	fingerprint string
	generation  string

	mu     sync.Mutex
	closed bool
	conns  []net.Conn
}

func (l *mihomoSpeedLease) Monitor(ctx context.Context) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		if err := l.check(ctx); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (l *mihomoSpeedLease) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" {
		return nil, &speedtest.UnavailableError{Reason: speedtest.ReasonRouteUnverified}
	}
	if err := l.check(ctx); err != nil {
		return nil, err
	}
	l.mu.Lock()
	closed := l.closed
	st := l.state
	l.mu.Unlock()
	if closed {
		return nil, net.ErrClosed
	}
	dialer, err := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(st.Port)), &proxy.Auth{User: st.User, Password: st.Pass}, &net.Dialer{Timeout: 1500 * time.Millisecond})
	if err != nil {
		return nil, &speedtest.UnavailableError{Reason: publicSpeedReason(reasonMihomoAPI)}
	}
	cd, ok := dialer.(proxy.ContextDialer)
	if !ok {
		return nil, &speedtest.UnavailableError{Reason: speedtest.ReasonRouteUnverified}
	}
	conn, err := cd.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	wrapped := &speedMihomoConn{Conn: conn, lease: l}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = conn.Close()
		return nil, net.ErrClosed
	}
	l.conns = append(l.conns, wrapped)
	l.mu.Unlock()
	return wrapped, nil
}

func (l *mihomoSpeedLease) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	conns := l.conns
	l.conns = nil
	l.mu.Unlock()

	defer l.s.releaseMihomoSlot()
	var err error
	for _, c := range conns {
		if e := c.Close(); e != nil && err == nil {
			err = e
		}
	}
	l.s.resetSpeedMihomoGroup()
	l.s.clearSpeedMihomoJob()
	return err
}

func (l *mihomoSpeedLease) forget(c net.Conn) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	for i, cur := range l.conns {
		if cur == c {
			l.conns = append(l.conns[:i], l.conns[i+1:]...)
			return
		}
	}
}

func (l *mihomoSpeedLease) check(ctx context.Context) error {
	proof, err := l.s.assessSpeedMihomo(ctx, l.ref)
	if err != nil {
		return err
	}
	compatible := l.s.speedMihomoFixture.Load() || speedMihomoVersionOK(proof.Evidence.Version)
	if !proof.Proven || !proof.Evidence.QuotaExcluded || !compatible ||
		proof.PID != l.pid || proof.Start != l.start ||
		proof.Evidence.Version != l.version ||
		proof.Evidence.Generation != l.generation ||
		proof.Evidence.Ref != l.ref ||
		proof.Evidence.Fingerprint != l.fingerprint ||
		proof.NodeName != l.nodeName ||
		proof.Now != l.nodeName ||
		proof.State.Port != l.state.Port ||
		proof.State.User != l.state.User ||
		proof.State.Pass != l.state.Pass {
		reason := publicSpeedReason(proof.Reason)
		if proof.Proven {
			reason = speedtest.ReasonRouteUnverified
			if !compatible {
				reason = speedtest.ReasonAdapterUnverified
			}
		}
		return &speedtest.UnavailableError{Reason: reason}
	}
	return nil
}

type speedMihomoConn struct {
	net.Conn
	lease *mihomoSpeedLease
	once  sync.Once
}

func (c *speedMihomoConn) Close() error {
	var err error
	c.once.Do(func() {
		err = c.Conn.Close()
		c.lease.forget(c)
	})
	return err
}

// speedMihomoCanMint разрешает планирование нового speed-mihomo.json только при
// явных штатных триггерах применения Mihomo (в фикстуре gate допускается пустой
// триггер прямого вызова генератора). Предпросмотр, Check, TriggerStartup, Select
// и проходы по Xray не меняют pendingSpeedMihomo и не пишут на диск.
func speedMihomoCanMint(in configlayer.Input, fixture bool) bool {
	if in.Preview {
		return false
	}
	if in.Kernel != "" && in.Kernel != configlayer.KernelMihomo {
		return false
	}
	switch in.Trigger {
	case configlayer.TriggerUser, configlayer.TriggerRebuild, configlayer.TriggerKernelInstalled, configlayer.TriggerSourceRefresh:
		return true
	case "":
		return fixture
	default:
		return false
	}
}

func speedMihomoCheckClash(groups []Group, listenerNames []string, groupsOK bool) string {
	if !groupsOK {
		return speedtest.ReasonMeasurementPathMissing
	}
	for _, name := range listenerNames {
		if name == speedMihomoListener || name == speedMihomoGroup {
			return reasonMihomoCollision
		}
	}
	for _, g := range groups {
		if g.Name == speedMihomoListener || g.Name == speedMihomoGroup {
			return reasonMihomoCollision
		}
	}
	return ""
}

// syncSpeedMihomo работает по двухфазной модели (как syncSpeedXray): во время
// Generate никогда не пишет и не удаляет speed-mihomo.json на диске; при canMint
// откладывает новое состояние в s.pendingSpeedMihomo до фиксации в commitSpeedLive.
// При Preview существующее состояние prev используется только при prev.Owner == owner.
func (s *Service) syncSpeedMihomo(
	groups []Group, _ []sources.CatalogNode, listenerNames []string, in configlayer.Input,
) speedMihomoEmit {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()

	canMint := speedMihomoCanMint(in, s.speedMihomoFixture.Load())
	version := ""
	if s.d.KernelVersion != nil {
		version = s.d.KernelVersion(configlayer.KernelMihomo)
	}
	reason := ""
	if !s.speedMihomoFixture.Load() && !speedMihomoVersionOK(version) {
		reason = reasonMihomoVersion
	} else {
		reason = speedMihomoCheckClash(groups, listenerNames, s.mihomoGroupsAvailable())
	}

	prev, prevErr := s.loadSpeedMihomoLocked()
	owner := s.ownerLocked()

	if in.Preview {
		if reason != "" {
			return speedMihomoEmit{}
		}
		if prevErr == nil && prev.Owner == owner &&
			prev.Port > 0 && prev.User != "" && prev.Pass != "" &&
			prev.Listener == speedMihomoListener && prev.GroupName == speedMihomoGroup {
			return speedMihomoEmit{
				Generation: prev.Generation, Name: speedMihomoListener, GroupName: speedMihomoGroup,
				Port: prev.Port, User: prev.User, Pass: prev.Pass,
			}
		}
		if port, user, pass, ok := s.readSpeedMihomoListenerLocked(); ok {
			return speedMihomoEmit{
				Generation: hashParts("slot-mihomo", strconv.Itoa(port), user),
				Name:       speedMihomoListener, GroupName: speedMihomoGroup,
				Port: port, User: user, Pass: pass,
			}
		}
		return speedMihomoEmit{}
	}

	if !canMint {
		if reason != "" {
			return speedMihomoEmit{}
		}
		if prevErr == nil && prev.Owner == owner &&
			prev.Listener == speedMihomoListener && prev.GroupName == speedMihomoGroup &&
			prev.Port > 0 && prev.User != "" && prev.Pass != "" && speedMihomoPortReusable(prev.Port) {
			return speedMihomoEmit{
				Generation: prev.Generation, Name: speedMihomoListener, GroupName: speedMihomoGroup,
				Port: prev.Port, User: prev.User, Pass: prev.Pass,
			}
		}
		if port, user, pass, ok := s.readSpeedMihomoListenerLocked(); ok {
			return speedMihomoEmit{
				Generation: hashParts("slot-mihomo", strconv.Itoa(port), user),
				Name:       speedMihomoListener, GroupName: speedMihomoGroup,
				Port: port, User: user, Pass: pass,
			}
		}
		return speedMihomoEmit{}
	}

	if reason != "" {
		s.pendingSpeedMihomo = &pendingSpeedMihomo{drop: true, refusal: reason}
		return speedMihomoEmit{}
	}

	reuse := prevErr == nil && prev.Owner == owner &&
		prev.Listener == speedMihomoListener && prev.GroupName == speedMihomoGroup &&
		prev.Port > 0 && prev.User != "" && prev.Pass != "" && speedMihomoPortReusable(prev.Port)
	port, user, pass := prev.Port, prev.User, prev.Pass
	if !reuse {
		if pend := s.pendingSpeedMihomo; pend != nil && !pend.drop && pend.state.Owner == owner &&
			pend.state.Port > 0 && pend.state.User != "" && pend.state.Pass != "" &&
			speedMihomoPortReusable(pend.state.Port) {
			port, user, pass = pend.state.Port, pend.state.User, pend.state.Pass
		} else {
			var err error
			port, err = speedXrayAllocatePort()
			if err != nil {
				s.pendingSpeedMihomo = &pendingSpeedMihomo{drop: true, refusal: reasonMihomoCollision}
				return speedMihomoEmit{}
			}
			user, pass, err = speedXrayCreds()
			if err != nil {
				s.pendingSpeedMihomo = &pendingSpeedMihomo{drop: true, refusal: reasonMihomoState}
				return speedMihomoEmit{}
			}
		}
	}
	generation := hashParts("slot-mihomo", strconv.Itoa(port), user)
	st := speedMihomoState{
		Owner: owner, Generation: generation,
		GroupName: speedMihomoGroup, Listener: speedMihomoListener,
		Port: port, User: user, Pass: pass,
	}
	s.pendingSpeedMihomo = &pendingSpeedMihomo{state: st}
	return speedMihomoEmit{
		Generation: generation, Name: st.Listener, GroupName: st.GroupName,
		Port: port, User: user, Pass: pass,
	}
}

// readSpeedMihomoListenerLocked читает параметры уже записанного на диск
// слушателя xcp-spd-in из профиля панели (без создания speed-mihomo.json),
// чтобы TriggerStartup/Select не создавали лишний diff до штатного Apply.
func (s *Service) readSpeedMihomoListenerLocked() (int, string, string, bool) {
	if s.d.Layer == nil {
		return 0, "", "", false
	}
	dir := s.d.Layer.Roots().Mihomo
	if dir == "" {
		return 0, "", "", false
	}
	path, err := utils.NewPathValidator([]string{dir}).ValidateUnder(dir+"/"+configlayer.PanelMihomoProfile, dir)
	if err != nil {
		return 0, "", "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, "", "", false
	}
	var doc struct {
		Listeners []struct {
			Name   string `yaml:"name"`
			Type   string `yaml:"type"`
			Listen string `yaml:"listen"`
			Port   int    `yaml:"port"`
			Proxy  string `yaml:"proxy"`
			Users  []struct {
				Username string `yaml:"username"`
				Password string `yaml:"password"`
			} `yaml:"users"`
		} `yaml:"listeners"`
	}
	if yaml.Unmarshal(data, &doc) != nil {
		return 0, "", "", false
	}
	for _, l := range doc.Listeners {
		if l.Name != speedMihomoListener || l.Type != "socks" || l.Listen != "127.0.0.1" ||
			l.Proxy != speedMihomoGroup || l.Port <= 0 || len(l.Users) != 1 {
			continue
		}
		u := l.Users[0]
		if u.Username != "" && u.Password != "" {
			return l.Port, u.Username, u.Password, true
		}
	}
	return 0, "", "", false
}

// speedMihomoNodeMap вычисляет отображение ref -> имя узла в скрытой группе
// xcp-spd-grp тем же расчётом, что и генератор профиля.
func (s *Service) speedMihomoNodeMap(groups []Group, catalog []sources.CatalogNode) map[string]string {
	b := newMihomoBuild(mihomoBuild{
		groups:   groups,
		catalog:  catalog,
		groupsOK: s.mihomoGroupsAvailable(),
		speed:    &speedMihomoEmit{Name: speedMihomoListener, GroupName: speedMihomoGroup, Port: 1, User: "u", Pass: "p"},
	})
	b.prepare()
	return b.speedNodeNames
}

// assessSpeedMihomoBase проверяет готовность слота xcp-spd-in -> xcp-spd-grp
// один раз на пакет (SpeedCatalog) или на один вызов Inspect/Open.
func (s *Service) assessSpeedMihomoBase(ctx context.Context, view configlayer.StateView) (speedMihomoBaseProof, error) {
	ev := speedtest.RouteEvidence{Kernel: configlayer.KernelMihomo, Attribution: "unproven"}
	if !s.speedMihomoAllowed() {
		if !speedMihomoLifetimeProven() {
			return speedMihomoBaseProof{Evidence: ev, Reason: speedtest.ReasonAdapterUnverified}, nil
		}
		return speedMihomoBaseProof{Evidence: ev, Reason: speedtest.ReasonMeasurementPathMissing}, nil
	}
	if s.d.KernelState != nil {
		active := s.d.KernelState()
		if !kernelProcessUp(active, configlayer.KernelMihomo) {
			return speedMihomoBaseProof{Evidence: ev, Reason: speedtest.ReasonKernelStopped}, nil
		}
		if active.Conflict || active.Kernel != configlayer.KernelMihomo {
			return speedMihomoBaseProof{Evidence: ev, Reason: speedtest.ReasonRouteUnverified}, nil
		}
	}
	rawVersion := ""
	if s.d.KernelVersion != nil {
		rawVersion = strings.TrimSpace(s.d.KernelVersion(configlayer.KernelMihomo))
	}
	if tok := speedMihomoVersionToken(rawVersion); tok != "" {
		ev.Version = tok
	} else {
		ev.Version = rawVersion
	}
	if !s.speedMihomoFixture.Load() && !speedMihomoVersionOK(rawVersion) {
		return speedMihomoBaseProof{Evidence: ev, Reason: reasonMihomoVersion}, nil
	}
	if !configlayer.DesiredRouting(view.Applied).ManagedFor(configlayer.KernelMihomo) || !view.Routing.MihomoTaken || !s.d.Installed().Mihomo {
		return speedMihomoBaseProof{Evidence: ev, Reason: speedtest.ReasonRouteUnverified}, nil
	}
	saved, loadErr := s.readSpeedMihomoState()
	owner := s.speedOwnerToken()
	if loadErr != nil || saved.Owner != owner || saved.Port <= 0 ||
		saved.Listener != speedMihomoListener || saved.GroupName != speedMihomoGroup ||
		saved.User == "" || saved.Pass == "" {
		reason := s.currentMihomoRefusal()
		if reason == "" {
			reason = speedtest.ReasonMeasurementPathMissing
		}
		return speedMihomoBaseProof{Evidence: ev, Reason: reason}, nil
	}
	ev.Route = saved.GroupName
	bind := speedXrayBindOf(saved.Port)
	if bind.Other > 0 {
		return speedMihomoBaseProof{Evidence: ev, Reason: reasonMihomoExternal, State: saved}, nil
	}
	if bind.Loopback == 0 {
		return speedMihomoBaseProof{Evidence: ev, Reason: speedtest.ReasonKernelStopped, State: saved}, nil
	}
	pid, start := speedXrayPID(bind.Inodes)
	if pid <= 0 || start == "" || !speedMihomoIsMihomo(pid) {
		return speedMihomoBaseProof{Evidence: ev, Reason: reasonMihomoProcess, State: saved}, nil
	}
	ev.PID = pid
	ev.StartTime = start
	if s.d.Mihomo == nil || !s.d.Mihomo.HasController() {
		return speedMihomoBaseProof{Evidence: ev, Reason: reasonMihomoAPI, State: saved}, nil
	}
	now, apiErr := s.d.Mihomo.ProxyNow(ctx, speedMihomoGroup)
	if apiErr != nil || now == "" {
		return speedMihomoBaseProof{Evidence: ev, Reason: reasonMihomoAPI, State: saved}, nil
	}
	ev.QuotaExcluded = true
	ev.Attribution = "proven"
	return speedMihomoBaseProof{
		Evidence: ev, Proven: true, State: saved,
		PID: pid, Start: start, Now: now,
	}, nil
}

func assessSpeedMihomoNode(base speedMihomoBaseProof, ref string, byRef map[string]sources.CatalogNode, speedNames map[string]string) speedMihomoProof {
	if !base.Proven {
		return speedMihomoProof{Evidence: base.Evidence, Reason: base.Reason, State: base.State}
	}
	n, ok := byRef[ref]
	if !ok {
		return speedMihomoProof{Evidence: base.Evidence, Reason: speedtest.ReasonUnsupported, State: base.State}
	}
	nodeName := speedNames[ref]
	if nodeName == "" || nodeName == mihomoDirect || nodeName == mihomoReject ||
		nodeName == speedMihomoListener || nodeName == speedMihomoGroup {
		return speedMihomoProof{Evidence: base.Evidence, Reason: reasonMihomoClash, State: base.State}
	}
	fp := proxyping.Fingerprint(n.Node)
	ev := base.Evidence
	ev.Ref = ref
	ev.Fingerprint = fp
	ev.Generation = hashParts(base.State.Generation, ref, fp, nodeName)
	return speedMihomoProof{
		Evidence: ev, Proven: true, State: base.State,
		PID: base.PID, Start: base.Start, Now: base.Now, NodeName: nodeName,
	}
}

func (s *Service) assessSpeedMihomo(ctx context.Context, ref string) (speedMihomoProof, error) {
	view, err := s.d.Layer.ReadState()
	if err != nil {
		return speedMihomoProof{}, err
	}
	base, err := s.assessSpeedMihomoBase(ctx, view)
	if err != nil || !base.Proven {
		return speedMihomoProof{Evidence: base.Evidence, Reason: base.Reason, State: base.State}, err
	}
	groups, err := parseGroups(view.Applied[GroupsSection])
	if err != nil {
		return speedMihomoProof{}, err
	}
	cat, err := s.d.Sources.Catalog(appliedInput(view), s.d.Installed())
	if err != nil {
		return speedMihomoProof{}, err
	}
	byRef := make(map[string]sources.CatalogNode, len(cat.Mihomo))
	for _, n := range cat.Mihomo {
		byRef[n.Ref] = n
	}
	speedNames := s.speedMihomoNodeMap(groups.Items, cat.Mihomo)
	return assessSpeedMihomoNode(base, ref, byRef, speedNames), nil
}

func (s *Service) currentMihomoRefusal() string {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	return s.speedMihomoRefusal
}

func (s *Service) readSpeedMihomoState() (speedMihomoState, error) {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	return s.loadSpeedMihomoLocked()
}

func (s *Service) deleteSpeedMihomoState() {
	s.speedMu.Lock()
	clear := s.speedMihomoClear
	s.dropSpeedMihomoLocked()
	s.pendingSpeedMihomo = nil
	s.speedMihomoRefusal = speedtest.ReasonMeasurementPathMissing
	s.speedMu.Unlock()
	if clear != nil {
		clear("")
	}
}

func (s *Service) speedMihomoStatePath() (string, error) {
	if s.d.DataDir == "" {
		return "", errors.New("routing: нет каталога данных")
	}
	path := s.d.DataDir + "/" + speedMihomoStateFile
	return utils.NewPathValidator([]string{s.d.DataDir}).ValidateUnder(path, s.d.DataDir)
}

func (s *Service) loadSpeedMihomoLocked() (speedMihomoState, error) {
	path, err := s.speedMihomoStatePath()
	if err != nil {
		return speedMihomoState{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return speedMihomoState{}, err
	}
	var st speedMihomoState
	if err := json.Unmarshal(data, &st); err != nil {
		return speedMihomoState{}, err
	}
	return st, nil
}

func (s *Service) storeSpeedMihomoLocked(st speedMihomoState) error {
	path, err := s.speedMihomoStatePath()
	if err != nil {
		return err
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return utils.AtomicWriteFile(path, append(data, '\n'), 0o600)
}

func (s *Service) dropSpeedMihomoLocked() {
	path, err := s.speedMihomoStatePath()
	if err != nil {
		return
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return
	}
	_ = os.Remove(path)
}

func speedMihomoIsMihomo(pid int) bool {
	comm, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return false
	}
	if strings.TrimSpace(string(comm)) == "mihomo" {
		return true
	}
	cmd, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return false
	}
	return strings.Contains(string(cmd), "mihomo")
}

// attachSpeedMihomoListener дописывает loopback SOCKS5-слушатель xcp-spd-in,
// привязанный к скрытой служебной группе xcp-spd-grp. Общий mixed-порт не
// используется. Если ключ listeners не последовательность, профиль не ломается.
func attachSpeedMihomoListener(root *yaml.Node, e speedMihomoEmit) {
	if root == nil || !e.ready() {
		return
	}
	item := yMap(
		"name", yStr(e.Name),
		"type", yStr("socks"),
		"listen", yStr("127.0.0.1"),
		"port", yInt(e.Port),
		"udp", yBool(false),
		"proxy", yStr(e.GroupName),
		"users", &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{
			yMap("username", yStr(e.User), "password", yStr(e.Pass)),
		}},
	)
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "listeners" {
			continue
		}
		if root.Content[i+1].Kind != yaml.SequenceNode {
			return
		}
		root.Content[i+1].Content = append(root.Content[i+1].Content, item)
		return
	}
	seq := &yaml.Node{Kind: yaml.SequenceNode, Content: []*yaml.Node{item}}
	root.Content = append(root.Content, yKey("listeners"), seq)
}
