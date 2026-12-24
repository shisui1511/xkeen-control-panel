package routing

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/sources"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
	"github.com/shisui1511/xkeen-control-panel/internal/xrayapi"
)

// speedXrayProduction — продуктовый выпуск постоянного loopback-слота замера
// Xray (temp_process: no, без запуска второго экземпляра ядра) разрешён для
// Xray >= 26.11.9 на любой целевой архитектуре. В состоянии покоя слот
// xcp-spd-out замкнут на blackhole; во время замера Open подменяет его через
// HandlerService (rmo + ado), а Close возвращает обратно в blackhole.
const speedXrayProduction = true

const (
	speedXrayTagPrefix   = "xcp-spd-"
	speedXrayInboundTag  = "xcp-spd-in"
	speedXrayOutboundTag = "xcp-spd-out"
	speedXrayInboundFile = "03_inbounds.xcp-speed.json"
	speedXrayStateFile   = "speed-xray.json"
	reasonSpeedClash     = "xray_route_unsupported"
	reasonSpeedAmbiguous = "xray_route_ambiguous"
	reasonSpeedClone     = "xray_clone_mismatch"
	reasonSpeedCollision = "xray_listener_collision"
	reasonSpeedState     = "xray_state_unavailable"
	reasonSpeedAPI       = "xray_api_unavailable"
	reasonSpeedVersion   = "xray_version_unknown"
	reasonSpeedProcess   = "xray_process_unproven"
	reasonSpeedExternal  = "xray_listener_exposed"
)

// speedXrayEmit — то, что генератор вставляет в файлы. Секрет уже выбран.
type speedXrayEmit struct {
	Generation  string
	InboundTag  string
	OutboundTag string
	Port        int
	User        string
	Pass        string
	Outbound    map[string]any
}

func (e speedXrayEmit) ready() bool {
	return e.Port > 0 && e.Outbound != nil && e.User != "" && e.Pass != "" && e.InboundTag != "" && e.OutboundTag != ""
}

func (e speedXrayEmit) inbound() map[string]any {
	return map[string]any{
		"tag":      e.InboundTag,
		"listen":   "127.0.0.1",
		"port":     e.Port,
		"protocol": "socks",
		"settings": map[string]any{
			"auth": "password",
			"accounts": []any{map[string]any{
				"user": e.User,
				"pass": e.Pass,
			}},
			"udp": false,
		},
	}
}

// speedXrayState — приватное состояние постоянного loopback-слота замера Xray.
// Пароль нужен ядру и набору соединения; в журнал он не пишется.
type speedXrayState struct {
	Owner       string `json:"owner"`
	Generation  string `json:"generation"`
	InboundTag  string `json:"inbound_tag"`
	OutboundTag string `json:"outbound_tag"`
	Port        int    `json:"port"`
	User        string `json:"user"`
	Pass        string `json:"pass"`
}

type speedXrayBaseProof struct {
	Evidence speedtest.RouteEvidence
	Reason   string
	Proven   bool
	State    speedXrayState
	PID      int
	Start    string
}

type speedXrayProof struct {
	Evidence  speedtest.RouteEvidence
	Reason    string
	Proven    bool
	State     speedXrayState
	PID       int
	Start     string
	Outbound  map[string]any
	Canonical string
}

// speedXrayPolicyCompatible допускает продуктовый active-core speedtest Xray
// на любой целевой архитектуре при определённой версии (VersionOK) не ниже
// FeatureXraySpeedtest (26.11.9).
func speedXrayPolicyCompatible(version string) bool {
	tok := speedXrayVersionToken(version)
	if tok == "" {
		return false
	}
	return configlayer.FeatureAvailable(configlayer.KernelXray, tok, configlayer.FeatureXraySpeedtest) == configlayer.Available
}

func speedXrayVersionToken(raw string) string {
	line := strings.TrimSpace(raw)
	if nl := strings.IndexByte(line, '\n'); nl >= 0 {
		line = strings.TrimSpace(line[:nl])
	}
	if line == "" {
		return ""
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	tok := fields[0]
	if strings.EqualFold(tok, "xray") && len(fields) >= 2 {
		tok = fields[1]
	}
	tok = strings.TrimPrefix(tok, "v")
	tok = strings.TrimPrefix(tok, "V")
	return tok
}

func publicSpeedReason(reason string) string {
	switch reason {
	case speedtest.ReasonKernelStopped,
		speedtest.ReasonNotActiveRoute,
		speedtest.ReasonRouteUnverified,
		speedtest.ReasonQuotaUnverified,
		speedtest.ReasonAdapterUnverified,
		speedtest.ReasonMeasurementPathMissing,
		speedtest.ReasonUnsupported,
		speedtest.ReasonNeedXray,
		speedtest.ReasonNeedMihomo:
		return reason
	case reasonSpeedVersion, reasonMihomoVersion:
		return speedtest.ReasonAdapterUnverified
	case reasonSpeedState, reasonMihomoState:
		return speedtest.ReasonMeasurementPathMissing
	default:
		return speedtest.ReasonRouteUnverified
	}
}

// speedXrayAllowed сообщает, можно ли готовить путь этим процессом.
func (s *Service) speedXrayAllowed() bool {
	return speedXrayProduction || s.speedXrayFixture.Load()
}

// enableSpeedXrayFixture включает подготовку и обходит версионный порог только
// для изолированного стендового gate.
func (s *Service) enableSpeedXrayFixture() { s.speedXrayFixture.Store(true) }

// xrayNodeCaps возвращает версионные ворота эмиссии узлов для установленного Xray.
func (s *Service) xrayNodeCaps() nodes.Caps {
	ver := ""
	if s.d.KernelVersion != nil {
		ver = s.d.KernelVersion(configlayer.KernelXray)
	}
	return configlayer.XrayNodeCaps(ver)
}

// xrayFreedomBlock сообщает, что установленный Xray гарантированно поддерживает
// блокировку через freedom.firewall (строго >= 26.12.22; для < 26.12.22 и
// неопределённой версии возвращает false, сохраняя совместимый blackhole).
func (s *Service) xrayFreedomBlock() bool {
	if s.d.KernelVersion == nil {
		return false
	}
	return configlayer.FeatureAvailable(configlayer.KernelXray, s.d.KernelVersion(configlayer.KernelXray), configlayer.FeatureXrayFreedomBlock) == configlayer.Available
}

func (s *Service) acquireXraySlot(ctx context.Context) error {
	if s.speedXraySlot == nil {
		return nil
	}
	select {
	case s.speedXraySlot <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) releaseXraySlot() {
	if s.speedXraySlot == nil {
		return
	}
	select {
	case <-s.speedXraySlot:
	default:
	}
}

// XraySpeedAdapter возвращает продуктовый адаптер active-core speedtest Xray.
func (s *Service) XraySpeedAdapter() speedtest.Adapter { return xraySpeedAdapter{s: s} }

func (s *Service) xraySpeedAdapter() speedtest.Adapter { return s.XraySpeedAdapter() }

type xraySpeedAdapter struct{ s *Service }

func (a xraySpeedAdapter) Status() speedtest.AdapterStatus {
	version := ""
	if a.s.d.KernelVersion != nil {
		version = strings.TrimSpace(a.s.d.KernelVersion(configlayer.KernelXray))
	}
	if speedXrayProduction && (a.s.speedXrayFixture.Load() || speedXrayPolicyCompatible(version)) {
		return speedtest.AdapterStatus{State: speedtest.Approved}
	}
	return speedtest.AdapterStatus{State: speedtest.Unverified, Reason: speedtest.ReasonAdapterUnverified}
}

func (a xraySpeedAdapter) Inspect(ctx context.Context, ref string) (speedtest.RouteEvidence, speedtest.Availability, error) {
	proof, err := a.s.assessSpeedXray(ctx, ref)
	if err != nil {
		return speedtest.RouteEvidence{}, speedtest.Availability{}, err
	}
	compatible := a.s.speedXrayFixture.Load() || speedXrayPolicyCompatible(proof.Evidence.Version)
	available := proof.Proven && proof.Evidence.QuotaExcluded && compatible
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
		Kernel:          configlayer.KernelXray,
		RouteGeneration: proof.Evidence.Generation,
	}, nil
}

func (a xraySpeedAdapter) Open(ctx context.Context, ref string) (speedtest.RouteLease, error) {
	if err := a.s.acquireXraySlot(ctx); err != nil {
		return nil, err
	}
	releaseOnErr := true
	defer func() {
		if releaseOnErr {
			a.s.releaseXraySlot()
		}
	}()

	proof, err := a.s.assessSpeedXray(ctx, ref)
	if err != nil {
		return nil, err
	}
	compatible := a.s.speedXrayFixture.Load() || speedXrayPolicyCompatible(proof.Evidence.Version)
	if !proof.Proven || !proof.Evidence.QuotaExcluded || !compatible {
		reason := publicSpeedReason(proof.Reason)
		if proof.Proven && !compatible {
			reason = speedtest.ReasonAdapterUnverified
		}
		return nil, &speedtest.UnavailableError{Reason: reason}
	}
	if err := a.s.speedXrayInstallOutbound(ctx, proof.Outbound); err != nil {
		a.s.speedXrayResetBlackhole(proof.State.Port)
		return nil, &speedtest.UnavailableError{Reason: publicSpeedReason(reasonSpeedAPI)}
	}
	route, routeErr := a.s.speedXrayTestRoute(ctx, proof.State.InboundTag)
	if routeErr != nil || route != proof.State.OutboundTag {
		a.s.speedXrayResetBlackhole(proof.State.Port)
		reason := speedtest.ReasonRouteUnverified
		if routeErr != nil {
			reason = reasonSpeedAPI
		}
		return nil, &speedtest.UnavailableError{Reason: publicSpeedReason(reason)}
	}
	if err := a.s.speedXrayCounters(ctx); err != nil {
		a.s.speedXrayResetBlackhole(proof.State.Port)
		return nil, &speedtest.UnavailableError{Reason: publicSpeedReason(reasonSpeedAPI)}
	}

	releaseOnErr = false
	return &xraySpeedLease{
		s: a.s, state: proof.State, pid: proof.PID, start: proof.Start,
		version: proof.Evidence.Version, ref: proof.Evidence.Ref,
		fingerprint: proof.Evidence.Fingerprint, generation: proof.Evidence.Generation,
	}, nil
}

func (s *Service) speedXrayBinAndAddr() (string, string, error) {
	if s.d.XrayBin == nil {
		return "", "", errors.New("xray binary unavailable")
	}
	bin := s.d.XrayBin()
	if bin == "" {
		return "", "", errors.New("xray binary empty")
	}
	if info, err := os.Stat(bin); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", "", errors.New("xray binary not executable")
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(s.xrayAPIPort()))
	return bin, addr, nil
}

func (s *Service) speedXrayInstallOutbound(ctx context.Context, ob map[string]any) error {
	bin, addr, err := s.speedXrayBinAndAddr()
	if err != nil {
		return err
	}
	body, err := json.Marshal(ob)
	if err != nil {
		return err
	}
	_, _ = hotCommand(ctx, bin, addr, "rmo", speedXrayOutboundTag)
	return hotAdd(ctx, bin, addr, body)
}

func (s *Service) speedXrayResetBlackhole(port int) {
	bin, addr, err := s.speedXrayBinAndAddr()
	if err != nil {
		return
	}
	if port > 0 && speedXrayBindOf(port).Loopback == 0 {
		return
	}
	bh, err := json.Marshal(blockOutbound(speedXrayOutboundTag, s.xrayFreedomBlock()))
	if err != nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = hotCommand(rctx, bin, addr, "rmo", speedXrayOutboundTag)
	_ = hotAdd(rctx, bin, addr, bh)
}

type xraySpeedLease struct {
	s           *Service
	state       speedXrayState
	pid         int
	start       string
	version     string
	ref         string
	fingerprint string
	generation  string

	mu     sync.Mutex
	closed bool
	conns  []net.Conn
}

func (l *xraySpeedLease) Monitor(ctx context.Context) error {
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

func (l *xraySpeedLease) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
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
		return nil, &speedtest.UnavailableError{Reason: publicSpeedReason(reasonSpeedAPI)}
	}
	cd, ok := dialer.(proxy.ContextDialer)
	if !ok {
		return nil, &speedtest.UnavailableError{Reason: speedtest.ReasonRouteUnverified}
	}
	conn, err := cd.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	wrapped := &speedXrayConn{Conn: conn, lease: l}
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

func (l *xraySpeedLease) Close() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	l.closed = true
	conns := l.conns
	l.conns = nil
	port := l.state.Port
	l.mu.Unlock()

	defer l.s.releaseXraySlot()
	var err error
	for _, c := range conns {
		if e := c.Close(); e != nil && err == nil {
			err = e
		}
	}
	l.s.speedXrayResetBlackhole(port)
	return err
}

func (l *xraySpeedLease) forget(c net.Conn) {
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

func (l *xraySpeedLease) check(ctx context.Context) error {
	proof, err := l.s.assessSpeedXray(ctx, l.ref)
	if err != nil {
		return err
	}
	compatible := l.s.speedXrayFixture.Load() || speedXrayPolicyCompatible(proof.Evidence.Version)
	if !proof.Proven || !proof.Evidence.QuotaExcluded || !compatible ||
		proof.PID != l.pid || proof.Start != l.start ||
		proof.Evidence.Version != l.version ||
		proof.Evidence.Generation != l.generation ||
		proof.Evidence.Ref != l.ref ||
		proof.Evidence.Fingerprint != l.fingerprint ||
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

type speedXrayConn struct {
	net.Conn
	lease *xraySpeedLease
	once  sync.Once
}

func (c *speedXrayConn) Close() error {
	var err error
	c.once.Do(func() {
		err = c.Conn.Close()
		c.lease.forget(c)
	})
	return err
}

// speedXrayCanMint разрешает выпуск нового speed-xray.json только при явных
// штатных триггерах применения Xray (в фикстуре gate допускается пустой триггер
// прямого вызова генератора). Предпросмотр, фоновая сверка дрейфа, diff,
// стартовая сверка, Select и проходы, ограниченные другим ядром, не выпускают путь.
func speedXrayCanMint(in configlayer.Input, fixture bool) bool {
	if in.Preview {
		return false
	}
	if in.Kernel != "" && in.Kernel != configlayer.KernelXray {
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

type pendingSpeedXray struct {
	state   speedXrayState
	drop    bool
	refusal string
}

// syncSpeedXray готовит или переиспользует постоянный loopback-слот замера
// Xray (03_inbounds.xcp-speed.json + правило xcp-spd-in -> xcp-spd-out +
// заглушка blackhole в 04_outbounds.xcp-groups.tail.json).
// Вне разрешённых триггеров применения Xray и до фиксации в commitSpeedLive
// speed-xray.json на диске не меняется; при !canMint присутствие слота строго
// повторяет наличие слушателя на диске, чтобы Select, Preview и стартовая
// сверка не меняли набор тегов и не срывали горячую замену Xray.
func (s *Service) syncSpeedXray(groups []Group, catalog []sources.CatalogNode, in configlayer.Input) speedXrayEmit {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	canMint := speedXrayCanMint(in, s.speedXrayFixture.Load())
	diskPort, diskUser, diskPass, onDisk := s.readSpeedXrayInboundLocked()

	version := ""
	if s.d.KernelVersion != nil {
		version = strings.TrimSpace(s.d.KernelVersion(configlayer.KernelXray))
	}
	reason := speedtest.ReasonAdapterUnverified
	if s.speedXrayFixture.Load() || speedXrayPolicyCompatible(version) {
		reason = speedXrayCheckClash(groups, catalog)
	}
	if !canMint {
		return s.syncSpeedXrayPreserved(onDisk, diskPort, diskUser, diskPass)
	}
	if reason != "" {
		s.pendingSpeedXray = &pendingSpeedXray{drop: true, refusal: reason}
		return speedXrayEmit{}
	}
	prev, prevErr := s.loadSpeedStateLocked()
	owner := s.ownerLocked()
	reuseListener := prevErr == nil && prev.Owner == owner && prev.Port > 0 && prev.User != "" && prev.Pass != "" &&
		(!onDisk || (diskPort == prev.Port && diskUser == prev.User && diskPass == prev.Pass)) &&
		speedXrayPortReusable(prev.Port)
	port, user, pass := prev.Port, prev.User, prev.Pass
	if !reuseListener {
		if pend := s.pendingSpeedXray; pend != nil && !pend.drop && pend.state.Owner == owner &&
			pend.state.Port > 0 && pend.state.User != "" && pend.state.Pass != "" &&
			speedXrayPortReusable(pend.state.Port) {
			port, user, pass = pend.state.Port, pend.state.User, pend.state.Pass
		} else {
			var err error
			port, err = speedXrayAllocatePort()
			if err != nil {
				s.pendingSpeedXray = &pendingSpeedXray{drop: true, refusal: reasonSpeedCollision}
				return speedXrayEmit{}
			}
			user, pass, err = speedXrayCreds()
			if err != nil {
				s.pendingSpeedXray = &pendingSpeedXray{drop: true, refusal: reasonSpeedState}
				return speedXrayEmit{}
			}
		}
	}
	generation := hashParts("slot-xray", strconv.Itoa(port), user)
	st := speedXrayState{
		Owner: owner, Generation: generation,
		InboundTag: speedXrayInboundTag, OutboundTag: speedXrayOutboundTag,
		Port: port, User: user, Pass: pass,
	}
	s.pendingSpeedXray = &pendingSpeedXray{state: st}
	return speedXrayEmit{
		Generation: generation, InboundTag: st.InboundTag, OutboundTag: st.OutboundTag,
		Port: port, User: user, Pass: pass, Outbound: blockOutbound(speedXrayOutboundTag, s.xrayFreedomBlock()),
	}
}

func (s *Service) syncSpeedXrayPreserved(onDisk bool, diskPort int, diskUser, diskPass string) speedXrayEmit {
	if !onDisk {
		return speedXrayEmit{}
	}
	return speedXrayEmit{
		Generation:  hashParts("slot-xray", strconv.Itoa(diskPort), diskUser),
		InboundTag:  speedXrayInboundTag,
		OutboundTag: speedXrayOutboundTag,
		Port:        diskPort,
		User:        diskUser,
		Pass:        diskPass,
		Outbound:    blockOutbound(speedXrayOutboundTag, s.xrayFreedomBlock()),
	}
}

// commitSpeedLive фиксирует отложенные состояния speed-xray.json и
// speed-mihomo.json после успешной записи конфигов и применения ядра, а при
// отпускании маршрутизации ядра удаляет его файл состояния с диска.
func (s *Service) commitSpeedLive(_ *configlayer.State, req configlayer.ApplyRequest, used configlayer.Input) error {
	if used.Preview {
		return nil
	}
	installed := s.d.Installed()
	desired := configlayer.DesiredRouting(used.Sections)
	clearMihomoJob := false

	s.speedMu.Lock()

	// Ветка Xray.
	if (req.Kernel == "" || req.Kernel == configlayer.KernelXray) &&
		(len(req.BuildOnly) == 0 || slices.Contains(req.BuildOnly, xrayGenID)) {
		if !installed.Xray || !desired.ManagedFor(configlayer.KernelXray) {
			if len(req.Only) == 0 {
				s.dropSpeedStateLocked()
				s.pendingSpeedXray = nil
				s.speedRefusal = speedtest.ReasonMeasurementPathMissing
			}
		} else if speedXrayCanMint(used, s.speedXrayFixture.Load()) &&
			(len(req.Only) == 0 ||
				slices.Contains(req.Only, configlayer.ManifestKey(configlayer.KernelXray, speedXrayInboundFile)) ||
				slices.Contains(req.Only, configlayer.ManifestKey(configlayer.KernelXray, xrayGroupsFile))) {
			pend := s.pendingSpeedXray
			s.pendingSpeedXray = nil
			if pend != nil {
				if pend.drop {
					s.dropSpeedStateLocked()
					s.speedRefusal = pend.refusal
				} else if err := s.storeSpeedStateLocked(pend.state); err != nil {
					s.dropSpeedStateLocked()
					s.speedRefusal = reasonSpeedState
				} else {
					s.speedRefusal = ""
				}
			}
		}
	}

	// Ветка Mihomo.
	if (req.Kernel == "" || req.Kernel == configlayer.KernelMihomo) &&
		(len(req.BuildOnly) == 0 || slices.Contains(req.BuildOnly, mihomoGenID)) {
		if !installed.Mihomo || !desired.ManagedFor(configlayer.KernelMihomo) {
			if len(req.Only) == 0 {
				s.dropSpeedMihomoLocked()
				s.pendingSpeedMihomo = nil
				s.speedMihomoRefusal = speedtest.ReasonMeasurementPathMissing
				clearMihomoJob = true
			}
		} else if speedMihomoCanMint(used, s.speedMihomoFixture.Load()) &&
			(len(req.Only) == 0 ||
				slices.Contains(req.Only, configlayer.ManifestKey(configlayer.KernelMihomo, configlayer.PanelMihomoProfile))) {
			pend := s.pendingSpeedMihomo
			s.pendingSpeedMihomo = nil
			if pend != nil {
				if pend.drop {
					s.dropSpeedMihomoLocked()
					s.speedMihomoRefusal = pend.refusal
					clearMihomoJob = true
				} else if err := s.storeSpeedMihomoLocked(pend.state); err != nil {
					s.dropSpeedMihomoLocked()
					s.speedMihomoRefusal = reasonMihomoState
					clearMihomoJob = true
				} else {
					s.speedMihomoRefusal = ""
				}
			}
		}
	}

	s.speedMu.Unlock()
	if clearMihomoJob {
		s.clearSpeedMihomoJob()
	}
	return nil
}

func speedXrayCheckClash(groups []Group, catalog []sources.CatalogNode) string {
	var tags []string
	for _, n := range catalog {
		if n.XrayTag != "" {
			tags = append(tags, n.XrayTag)
		}
	}
	for _, g := range groups {
		tags = append(tags, GroupTag(g.ID), loopbackTagPrefix+g.ID)
	}
	tags = append(tags, TagDirect, TagBlock, TagDNSIn, TagDNSIn6, TagDNSOut, TagDNSQuery, TagDNSDirect)
	if speedXrayPrefixClash(tags) {
		return reasonSpeedClash
	}
	return ""
}

func speedXrayPrefixClash(tags []string) bool {
	ours := []string{speedXrayInboundTag, speedXrayOutboundTag}
	for _, tag := range tags {
		if tag == "" {
			continue
		}
		for _, own := range ours {
			if tag == own || strings.HasPrefix(tag, own) || strings.HasPrefix(own, tag) {
				return true
			}
		}
	}
	return false
}

func speedXrayPositiveNumber(v any) bool {
	switch n := v.(type) {
	case int:
		return n > 0
	case int64:
		return n > 0
	case uint:
		return n > 0
	case uint64:
		return n > 0
	case float64:
		return n > 0
	case json.Number:
		if f, err := n.Float64(); err == nil {
			return f > 0
		}
	}
	return false
}

// speedXrayMultiplexActive сообщает, включён ли перенесённый в settings.multiplex
// режим мультиплексирования Xray >= 26.12.22 (PR #7364).
func speedXrayMultiplexActive(v any) bool {
	m, ok := v.(map[string]any)
	if !ok {
		return false
	}
	return speedXrayPositiveNumber(m["maxInnerConns"]) || speedXrayPositiveNumber(m["xudpMaxInnerConns"])
}

func speedXrayForbiddenEntry(k string, child any) bool {
	switch k {
	case "mux", "proxySettings", "dialerProxy":
		return true
	case "multiplex":
		return speedXrayMultiplexActive(child)
	case "streamSettings":
		if ss, ok := child.(map[string]any); ok {
			if netName, ok := ss["network"].(string); ok {
				return strings.EqualFold(strings.TrimSpace(netName), "xdrive")
			}
		}
	}
	return false
}

func speedXrayForbidden(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if speedXrayForbiddenEntry(k, child) || speedXrayForbidden(child) {
				return true
			}
		}
	case []any:
		for _, child := range x {
			if speedXrayForbidden(child) {
				return true
			}
		}
	case []map[string]any:
		for _, child := range x {
			if speedXrayForbidden(child) {
				return true
			}
		}
	}
	return false
}

func speedXrayCanonical(ob map[string]any) (string, error) {
	raw, err := json.Marshal(ob)
	if err != nil {
		return "", err
	}
	var copy map[string]any
	if err := json.Unmarshal(raw, &copy); err != nil {
		return "", err
	}
	copy["tag"] = "_"
	body, err := xrayJSON(copy)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func speedXrayExcludedTag(tag string) bool {
	return strings.HasPrefix(tag, speedXrayTagPrefix)
}

func speedXrayDropTags(tags []string) []string {
	for _, tag := range tags {
		if !speedXrayExcludedTag(tag) {
			continue
		}
		out := make([]string, 0, len(tags))
		for _, cur := range tags {
			if !speedXrayExcludedTag(cur) {
				out = append(out, cur)
			}
		}
		return out
	}
	return tags
}

// assessSpeedXrayBase проверяет готовность постоянного слота Xray один раз на
// пакет (SpeedCatalog) или на один вызов Inspect/Open.
func (s *Service) assessSpeedXrayBase(ctx context.Context, view configlayer.StateView) (speedXrayBaseProof, error) {
	ev := speedtest.RouteEvidence{Kernel: configlayer.KernelXray}
	if reason := s.assessSpeedXrayKernel(&ev); reason != "" {
		return speedXrayBaseProof{Evidence: ev, Reason: reason}, nil
	}
	saved, reason := s.assessSpeedXraySlot(view)
	if reason != "" {
		return speedXrayBaseProof{Evidence: ev, Reason: reason}, nil
	}
	pid, start, reason := verifySpeedXrayProcess(saved.Port)
	if reason != "" {
		return speedXrayBaseProof{Evidence: ev, Reason: reason, State: saved}, nil
	}
	ev.PID = pid
	ev.StartTime = start
	if reason := s.assessSpeedXrayTelemetry(ctx, saved, &ev); reason != "" {
		return speedXrayBaseProof{Evidence: ev, Reason: reason, State: saved}, nil
	}
	ev.QuotaExcluded = true
	return speedXrayBaseProof{Evidence: ev, Proven: true, State: saved, PID: pid, Start: start}, nil
}

func (s *Service) assessSpeedXrayKernel(ev *speedtest.RouteEvidence) string {
	if !s.speedXrayAllowed() {
		return speedtest.ReasonMeasurementPathMissing
	}
	if s.d.KernelState != nil {
		active := s.d.KernelState()
		if !kernelProcessUp(active, configlayer.KernelXray) {
			return speedtest.ReasonKernelStopped
		}
		if active.Conflict || active.Kernel != configlayer.KernelXray {
			return speedtest.ReasonRouteUnverified
		}
	}
	rawVersion := ""
	if s.d.KernelVersion != nil {
		rawVersion = strings.TrimSpace(s.d.KernelVersion(configlayer.KernelXray))
	}
	if rawVersion == "" {
		return reasonSpeedVersion
	}
	if tok := speedXrayVersionToken(rawVersion); tok != "" {
		ev.Version = tok
	} else {
		ev.Version = rawVersion
	}
	if !s.speedXrayFixture.Load() && !speedXrayPolicyCompatible(rawVersion) {
		return speedtest.ReasonAdapterUnverified
	}
	return ""
}

func (s *Service) assessSpeedXraySlot(view configlayer.StateView) (speedXrayState, string) {
	if !configlayer.DesiredRouting(view.Applied).ManagedFor(configlayer.KernelXray) || !view.Routing.XrayTaken || !s.d.Installed().Xray {
		return speedXrayState{}, speedtest.ReasonRouteUnverified
	}
	if view.Routing.XrayForeignAPI {
		return speedXrayState{}, reasonSpeedAPI
	}
	if _, _, err := s.speedXrayBinAndAddr(); err != nil {
		return speedXrayState{}, reasonSpeedAPI
	}
	saved, loadErr := s.readSpeedXrayState()
	if loadErr != nil || !s.validSpeedXrayState(saved) {
		reason := s.currentRefusal()
		if reason == "" {
			reason = speedtest.ReasonMeasurementPathMissing
		}
		return speedXrayState{}, reason
	}
	return saved, ""
}

func (s *Service) validSpeedXrayState(saved speedXrayState) bool {
	return saved.Owner == s.speedOwnerToken() && saved.Port > 0 &&
		saved.InboundTag == speedXrayInboundTag && saved.OutboundTag == speedXrayOutboundTag &&
		saved.User != "" && saved.Pass != ""
}

func verifySpeedXrayProcess(port int) (int, string, string) {
	bind := speedXrayBindOf(port)
	if bind.Other > 0 {
		return 0, "", reasonSpeedExternal
	}
	if bind.Loopback == 0 {
		return 0, "", speedtest.ReasonKernelStopped
	}
	pid, start := speedXrayPID(bind.Inodes)
	if pid <= 0 || start == "" || !speedXrayIsXray(pid) {
		return 0, "", reasonSpeedProcess
	}
	return pid, start, ""
}

func (s *Service) assessSpeedXrayTelemetry(ctx context.Context, saved speedXrayState, ev *speedtest.RouteEvidence) string {
	targets, err := s.TrafficTargets()
	if err != nil || speedXrayTargetsContain(targets, saved.OutboundTag) || speedXrayTargetsContain(targets, saved.InboundTag) {
		return speedtest.ReasonQuotaUnverified
	}
	route, apiErr := s.speedXrayTestRoute(ctx, saved.InboundTag)
	ev.Route = route
	if apiErr != nil {
		ev.Attribution = "testroute_unavailable"
		return reasonSpeedAPI
	}
	ev.Attribution = "testroute"
	if route != saved.OutboundTag {
		return speedtest.ReasonRouteUnverified
	}
	if err := s.speedXrayCounters(ctx); err != nil {
		ev.Attribution = "counters_unavailable"
		return reasonSpeedAPI
	}
	return ""
}

func assessSpeedXrayNode(base speedXrayBaseProof, ref string, byRef map[string]sources.CatalogNode, caps nodes.Caps) speedXrayProof {
	if !base.Proven {
		return speedXrayProof{Evidence: base.Evidence, Reason: base.Reason, State: base.State}
	}
	n, ok := byRef[ref]
	if !ok {
		return speedXrayProof{Evidence: base.Evidence, Reason: speedtest.ReasonUnsupported, State: base.State}
	}
	ob, err := nodes.XrayOutboundWithCaps(n.Node, speedXrayOutboundTag, caps)
	if err != nil || speedXrayForbidden(ob) {
		return speedXrayProof{Evidence: base.Evidence, Reason: reasonSpeedClash, State: base.State}
	}
	canonical, err := speedXrayCanonical(ob)
	if err != nil {
		return speedXrayProof{Evidence: base.Evidence, Reason: reasonSpeedClone, State: base.State}
	}
	fp := proxyping.Fingerprint(n.Node)
	ev := base.Evidence
	ev.Ref = ref
	ev.Fingerprint = fp
	ev.Generation = hashParts(base.State.Generation, ref, fp, canonical)
	return speedXrayProof{
		Evidence: ev, Proven: true, State: base.State,
		PID: base.PID, Start: base.Start, Outbound: ob, Canonical: canonical,
	}
}

func (s *Service) assessSpeedXray(ctx context.Context, ref string) (speedXrayProof, error) {
	view, err := s.d.Layer.ReadState()
	if err != nil {
		return speedXrayProof{}, err
	}
	base, err := s.assessSpeedXrayBase(ctx, view)
	if err != nil || !base.Proven {
		return speedXrayProof{Evidence: base.Evidence, Reason: base.Reason, State: base.State}, err
	}
	groups, err := parseGroups(view.Applied[GroupsSection])
	if err != nil {
		return speedXrayProof{}, err
	}
	cat, err := s.d.Sources.Catalog(appliedInput(view), s.d.Installed())
	if err != nil {
		return speedXrayProof{}, err
	}
	if clash := speedXrayCheckClash(groups.Items, cat.Xray); clash != "" {
		return speedXrayProof{Evidence: base.Evidence, Reason: clash, State: base.State}, nil
	}
	byRef := make(map[string]sources.CatalogNode, len(cat.Xray))
	for _, n := range cat.Xray {
		byRef[n.Ref] = n
	}
	return assessSpeedXrayNode(base, ref, byRef, s.xrayNodeCaps()), nil
}

func speedXrayTargetsContain(t services.TrafficTargets, tag string) bool {
	if tag == "" {
		return false
	}
	for _, g := range t.Groups {
		for _, cur := range g.XrayTags {
			if cur == tag {
				return true
			}
		}
	}
	for _, cur := range t.XrayGlobalTags {
		if cur == tag {
			return true
		}
	}
	return false
}

func (s *Service) speedXrayTestRoute(ctx context.Context, inbound string) (string, error) {
	client, release, err := s.speedXrayClient(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	res, err := client.TestRoute(ctx, xrayapi.RouteTestInput{
		InboundTag: inbound, Network: "tcp", Port: 443, Domain: "example.com",
	})
	if err != nil {
		return "", err
	}
	return res.OutboundTag, nil
}

func (s *Service) speedXrayCounters(ctx context.Context) error {
	client, release, err := s.speedXrayClient(ctx)
	if err != nil {
		return err
	}
	defer release()
	_, err = client.OutboundTraffic(ctx)
	return err
}

func (s *Service) speedXrayClient(ctx context.Context) (*xrayapi.Client, func(), error) {
	if s.d.XrayClient != nil {
		return s.d.XrayClient(ctx)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(s.xrayAPIPort()))
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, nil, err
	}
	return xrayapi.NewClient(conn), func() { _ = conn.Close() }, nil
}

func (s *Service) currentRefusal() string {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	return s.speedRefusal
}

func (s *Service) readSpeedXrayState() (speedXrayState, error) {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	return s.loadSpeedStateLocked()
}

func (s *Service) deleteSpeedXrayState() {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	s.dropSpeedStateLocked()
	s.pendingSpeedXray = nil
	s.speedRefusal = speedtest.ReasonMeasurementPathMissing
}

func (s *Service) speedOwnerToken() string {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	return s.ownerLocked()
}

func (s *Service) ownerLocked() string {
	if s.speedOwner != "" {
		return s.speedOwner
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	s.speedOwner = hex.EncodeToString(b[:])
	return s.speedOwner
}

func (s *Service) speedXrayStatePath() (string, error) {
	if s.d.DataDir == "" {
		return "", errors.New("routing: нет каталога данных")
	}
	path := s.d.DataDir + "/" + speedXrayStateFile
	return utils.NewPathValidator([]string{s.d.DataDir}).ValidateUnder(path, s.d.DataDir)
}

func (s *Service) loadSpeedStateLocked() (speedXrayState, error) {
	path, err := s.speedXrayStatePath()
	if err != nil {
		return speedXrayState{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return speedXrayState{}, err
	}
	var st speedXrayState
	if err := json.Unmarshal(data, &st); err != nil {
		return speedXrayState{}, err
	}
	return st, nil
}

func (s *Service) storeSpeedStateLocked(st speedXrayState) error {
	path, err := s.speedXrayStatePath()
	if err != nil {
		return err
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return utils.AtomicWriteFile(path, append(data, '\n'), 0o600)
}

func (s *Service) dropSpeedStateLocked() {
	path, err := s.speedXrayStatePath()
	if err != nil {
		return
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return
	}
	_ = os.Remove(path)
}

// readSpeedXrayInboundLocked читает параметры уже лежащего на диске слушателя
// 03_inbounds.xcp-speed.json (без создания speed-xray.json), чтобы стартовая
// сборка, Select и предпросмотр не вносили diff и не перезапускали ядро Xray.
func (s *Service) readSpeedXrayInboundLocked() (int, string, string, bool) {
	if s.d.Layer == nil {
		return 0, "", "", false
	}
	dir := s.d.Layer.Roots().Xray
	if dir == "" {
		return 0, "", "", false
	}
	path, err := utils.NewPathValidator([]string{dir}).ValidateUnder(dir+"/"+speedXrayInboundFile, dir)
	if err != nil {
		return 0, "", "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, "", "", false
	}
	var doc struct {
		Inbounds []struct {
			Tag      string `json:"tag"`
			Listen   string `json:"listen"`
			Port     int    `json:"port"`
			Protocol string `json:"protocol"`
			Settings struct {
				Auth     string `json:"auth"`
				Accounts []struct {
					User string `json:"user"`
					Pass string `json:"pass"`
				} `json:"accounts"`
			} `json:"settings"`
		} `json:"inbounds"`
	}
	if json.Unmarshal(data, &doc) != nil || len(doc.Inbounds) != 1 {
		return 0, "", "", false
	}
	inb := doc.Inbounds[0]
	if inb.Tag != speedXrayInboundTag || inb.Listen != "127.0.0.1" || inb.Protocol != "socks" ||
		inb.Port <= 0 || inb.Settings.Auth != "password" || len(inb.Settings.Accounts) != 1 {
		return 0, "", "", false
	}
	acc := inb.Settings.Accounts[0]
	if acc.User == "" || acc.Pass == "" {
		return 0, "", "", false
	}
	return inb.Port, acc.User, acc.Pass, true
}

func speedXrayCreds() (string, string, error) {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", err
	}
	return hex.EncodeToString(b[:12]), hex.EncodeToString(b[12:]), nil
}

type speedXrayBind struct {
	Loopback int
	Other    int
	Inodes   []string
}

func speedXrayBindOf(port int) speedXrayBind {
	var out speedXrayBind
	for _, name := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, err := os.ReadFile(name)
		if err != nil {
			continue
		}
		v6 := strings.HasSuffix(name, "6")
		lines := strings.Split(string(data), "\n")
		for _, line := range lines[1:] {
			fields := strings.Fields(line)
			if len(fields) < 10 || fields[3] != "0A" {
				continue
			}
			localPort, ok := speedXrayHexPort(fields[1])
			if !ok || localPort != port {
				continue
			}
			if speedXrayLoopback(fields[1], v6) {
				out.Loopback++
			} else {
				out.Other++
			}
			out.Inodes = append(out.Inodes, fields[9])
		}
	}
	return out
}

func speedPortReusableBy(port int, isOwner func(pid int) bool) bool {
	bind := speedXrayBindOf(port)
	if bind.Other > 0 {
		return false
	}
	if bind.Loopback == 0 {
		return true
	}
	pid, _ := speedXrayPID(bind.Inodes)
	return pid > 0 && isOwner != nil && isOwner(pid)
}

func speedXrayPortReusable(port int) bool {
	return speedPortReusableBy(port, speedXrayIsXray)
}

func speedMihomoPortReusable(port int) bool {
	return speedPortReusableBy(port, speedMihomoIsMihomo)
}

func speedXrayAllocatePort() (int, error) {
	for range 8 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return 0, err
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		bind := speedXrayBindOf(port)
		if bind.Loopback == 0 && bind.Other == 0 {
			return port, nil
		}
	}
	return 0, errors.New("routing: нет свободного порта loopback")
}

func speedXrayHexPort(addr string) (int, bool) {
	_, portHex, ok := strings.Cut(addr, ":")
	if !ok {
		return 0, false
	}
	port, err := strconv.ParseUint(portHex, 16, 16)
	if err != nil {
		return 0, false
	}
	return int(port), true
}

func speedXrayLoopback(addr string, v6 bool) bool {
	ip, _, ok := strings.Cut(addr, ":")
	if !ok {
		return false
	}
	if !v6 {
		return ip == "0100007F"
	}
	return ip == "00000000000000000000000001000000" || ip == "0000000000000000FFFF00000100007F"
}

func speedXrayPID(inodes []string) (int, string) {
	want := make(map[string]bool, len(inodes))
	for _, inode := range inodes {
		if inode != "" && inode != "0" {
			want[inode] = true
		}
	}
	if len(want) == 0 {
		return 0, ""
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, ""
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		fds, err := os.ReadDir("/proc/" + entry.Name() + "/fd")
		if err != nil {
			continue
		}
		for _, fd := range fds {
			target, err := os.Readlink("/proc/" + entry.Name() + "/fd/" + fd.Name())
			if err != nil || !strings.HasPrefix(target, "socket:[") || !strings.HasSuffix(target, "]") {
				continue
			}
			inode := strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")
			if want[inode] {
				return pid, speedXrayStart(pid)
			}
		}
	}
	return 0, ""
}

func speedXrayStart(pid int) string {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 || end+1 >= len(data) {
		return ""
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 20 {
		return ""
	}
	return fields[19]
}

func speedXrayIsXray(pid int) bool {
	comm, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/comm")
	if err != nil {
		return false
	}
	if strings.TrimSpace(string(comm)) == "xray" {
		return true
	}
	cmd, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return false
	}
	return strings.Contains(string(cmd), "xray")
}
