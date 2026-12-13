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

// speedXrayProduction — выпуск подготовленного пути разрешён по итогам
// физического gate 153-21 (arm64, Xray 26.11.9, форма manual_node).
// При обычном Apply выпуск идёт только при совпадении узкой политики версии
// и архитектуры; для неподтверждённой версии или mipsle путь не создаётся.
// Публичного переключателя или чтения локальных отчётов нет.
const (
	speedXrayProduction      = true
	speedXrayVerifiedVersion = "26.11.9"
	speedXrayVerifiedArch    = "arm64"
)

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

// speedXrayState — приватное состояние одного подготовленного пути.
// Пароль нужен ядру и набору соединения; в журнал он не пишется.
type speedXrayState struct {
	Owner       string `json:"owner"`
	Generation  string `json:"generation"`
	GroupID     string `json:"group_id"`
	Ref         string `json:"ref"`
	Fingerprint string `json:"fingerprint"`
	Selection   string `json:"selection"`
	InboundTag  string `json:"inbound_tag"`
	OutboundTag string `json:"outbound_tag"`
	Port        int    `json:"port"`
	User        string `json:"user"`
	Pass        string `json:"pass"`
	Canonical   string `json:"canonical"`
}

type speedXrayProof struct {
	Evidence speedtest.RouteEvidence
	Reason   string
	Proven   bool
	State    speedXrayState
	PID      int
	Start    string
}

// speedXrayPolicyCompatible фиксирует узкую политику допуска по gate 153-21:
// подтверждена только версия Xray 26.11.9 на arm64. Другие версии, pre-release
// и другие архитектуры (включая mipsle) остаются adapter_unverified.
func speedXrayPolicyCompatible(version, goarch string) bool {
	return goarch == speedXrayVerifiedArch && speedXrayVersionToken(version) == speedXrayVerifiedVersion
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

// enableSpeedXrayFixture включает подготовку только для физического gate.
func (s *Service) enableSpeedXrayFixture() { s.speedXrayFixture.Store(true) }

// XraySpeedAdapter возвращает адаптер Xray для сборки процесса. Доступность
// открывается только для подтверждённых версии, архитектуры и живого маршрута.
func (s *Service) XraySpeedAdapter() speedtest.Adapter { return xraySpeedAdapter{s: s} }

func (s *Service) xraySpeedAdapter() speedtest.Adapter { return s.XraySpeedAdapter() }

type xraySpeedAdapter struct{ s *Service }

func (a xraySpeedAdapter) Status() speedtest.AdapterStatus {
	version := ""
	if a.s.d.KernelVersion != nil {
		version = strings.TrimSpace(a.s.d.KernelVersion(configlayer.KernelXray))
	}
	if speedXrayProduction && speedXrayPolicyCompatible(version, a.s.d.GOARCH) {
		return speedtest.AdapterStatus{State: speedtest.Approved}
	}
	return speedtest.AdapterStatus{State: speedtest.Unverified, Reason: speedtest.ReasonAdapterUnverified}
}

func (a xraySpeedAdapter) Inspect(ctx context.Context, ref string) (speedtest.RouteEvidence, speedtest.Availability, error) {
	proof, err := a.s.assessSpeedXray(ctx, ref)
	if err != nil {
		return speedtest.RouteEvidence{}, speedtest.Availability{}, err
	}
	compatible := speedXrayPolicyCompatible(proof.Evidence.Version, a.s.d.GOARCH)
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
	proof, err := a.s.assessSpeedXray(ctx, ref)
	if err != nil {
		return nil, err
	}
	compatible := speedXrayPolicyCompatible(proof.Evidence.Version, a.s.d.GOARCH)
	if !proof.Proven || !proof.Evidence.QuotaExcluded || (!a.s.speedXrayFixture.Load() && !compatible) {
		reason := publicSpeedReason(proof.Reason)
		if proof.Proven && !compatible {
			reason = speedtest.ReasonAdapterUnverified
		}
		return nil, &speedtest.UnavailableError{Reason: reason}
	}
	return &xraySpeedLease{
		s: a.s, state: proof.State, pid: proof.PID, start: proof.Start,
		version: proof.Evidence.Version, ref: proof.State.Ref,
		fingerprint: proof.State.Fingerprint, generation: proof.State.Generation,
	}, nil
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
		return nil, &speedtest.UnavailableError{Reason: reasonSpeedAPI}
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
	l.mu.Unlock()
	var err error
	for _, c := range conns {
		if e := c.Close(); e != nil && err == nil {
			err = e
		}
	}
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
	compatible := l.s.speedXrayFixture.Load() || speedXrayPolicyCompatible(proof.Evidence.Version, l.s.d.GOARCH)
	if !proof.Proven || !proof.Evidence.QuotaExcluded || !compatible ||
		proof.PID != l.pid || proof.Start != l.start ||
		proof.Evidence.Version != l.version ||
		proof.State.Generation != l.generation ||
		proof.State.Ref != l.ref ||
		proof.State.Fingerprint != l.fingerprint ||
		proof.State.Selection != l.state.Selection {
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

// syncSpeedXray готовит или переиспользует путь под текущий вход генератора.
// Несовместимый маршрут не меняет остальные файлы: возвращается пустой набор.
// Вне разрешённых триггеров применения Xray (предпросмотр, сверка дрейфа, diff,
// стартовая сверка, Select, DNS-перехват, фоновые проходы Mihomo) и до фиксации
// в commitSpeedLive speed-xray.json и s.speedRefusal не меняются: при !readOnly
// планируемое состояние откладывается в памяти до успешного применения ядра.
// При !canMint присутствие 03_inbounds.xcp-speed.json, правила xcp-spd-in и тега
// xcp-spd-out строго повторяет наличие слушателя на диске, чтобы Select не
// добавлял и не удалял файлы/теги и не срывал горячую замену Xray.
func (s *Service) syncSpeedXray(groups []Group, catalog []sources.CatalogNode, live map[string]string, in configlayer.Input) speedXrayEmit {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	canMint := speedXrayCanMint(in, s.speedXrayFixture.Load())
	selectOnly := !in.Preview && in.Trigger == configlayer.TriggerSelect && (in.Kernel == "" || in.Kernel == configlayer.KernelXray)
	diskPort, diskUser, diskPass, onDisk := s.readSpeedXrayInboundLocked()

	version := ""
	if s.d.KernelVersion != nil {
		version = strings.TrimSpace(s.d.KernelVersion(configlayer.KernelXray))
	}
	var cand speedXrayCandidate
	reason := speedtest.ReasonAdapterUnverified
	if s.speedXrayFixture.Load() || speedXrayPolicyCompatible(version, s.d.GOARCH) {
		cand, reason = resolveSpeedXray(groups, catalog, live)
	}
	if !canMint {
		return s.syncSpeedXrayPreserved(selectOnly, onDisk, diskPort, diskUser, diskPass, cand, reason)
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
	generation := hashParts(cand.GroupID, cand.Ref, cand.Fingerprint, cand.Selection, strconv.Itoa(port), user)
	st := speedXrayState{
		Owner: owner, Generation: generation, GroupID: cand.GroupID, Ref: cand.Ref,
		Fingerprint: cand.Fingerprint, Selection: cand.Selection,
		InboundTag: speedXrayInboundTag, OutboundTag: speedXrayOutboundTag,
		Port: port, User: user, Pass: pass, Canonical: cand.Canonical,
	}
	s.pendingSpeedXray = &pendingSpeedXray{state: st}
	return speedXrayEmit{
		Generation: generation, InboundTag: st.InboundTag, OutboundTag: st.OutboundTag,
		Port: port, User: user, Pass: pass, Outbound: cand.Outbound,
	}
}

func (s *Service) syncSpeedXrayPreserved(
	selectOnly, onDisk bool, diskPort int, diskUser, diskPass string, cand speedXrayCandidate, reason string,
) speedXrayEmit {
	if !onDisk {
		if selectOnly {
			refusal := reason
			if refusal == "" {
				refusal = speedtest.ReasonMeasurementPathMissing
			}
			s.pendingSpeedXray = &pendingSpeedXray{drop: true, refusal: refusal}
		}
		return speedXrayEmit{}
	}
	if reason != "" {
		if selectOnly {
			s.pendingSpeedXray = &pendingSpeedXray{drop: true, refusal: reason}
		}
		return speedXrayEmit{
			Generation:  hashParts("idle", strconv.Itoa(diskPort), diskUser),
			InboundTag:  speedXrayInboundTag,
			OutboundTag: speedXrayOutboundTag,
			Port:        diskPort,
			User:        diskUser,
			Pass:        diskPass,
			Outbound:    map[string]any{"tag": speedXrayOutboundTag, "protocol": "blackhole"},
		}
	}
	prev, prevErr := s.loadSpeedStateLocked()
	owner := s.ownerLocked()
	sameListener := prevErr == nil && prev.Owner == owner &&
		prev.Port == diskPort && prev.User == diskUser && prev.Pass == diskPass &&
		speedXrayPortReusable(diskPort)
	preservedGen := hashParts("preserved", cand.GroupID, cand.Ref, cand.Fingerprint, cand.Selection, strconv.Itoa(diskPort), diskUser)
	if !selectOnly {
		gen := preservedGen
		if sameListener && prev.GroupID == cand.GroupID && prev.Ref == cand.Ref &&
			prev.Fingerprint == cand.Fingerprint && prev.Selection == cand.Selection {
			gen = prev.Generation
		}
		return speedXrayEmit{
			Generation: gen, InboundTag: speedXrayInboundTag, OutboundTag: speedXrayOutboundTag,
			Port: diskPort, User: diskUser, Pass: diskPass, Outbound: cand.Outbound,
		}
	}
	if !sameListener {
		// Select после перезапуска панели (до штатного Apply) не выпускает новый
		// speed-xray.json и не меняет прежний 03_inbounds.xcp-speed.json на диске.
		s.pendingSpeedXray = nil
		return speedXrayEmit{
			Generation: preservedGen, InboundTag: speedXrayInboundTag, OutboundTag: speedXrayOutboundTag,
			Port: diskPort, User: diskUser, Pass: diskPass, Outbound: cand.Outbound,
		}
	}
	generation := hashParts(cand.GroupID, cand.Ref, cand.Fingerprint, cand.Selection, strconv.Itoa(diskPort), diskUser)
	st := speedXrayState{
		Owner: owner, Generation: generation, GroupID: cand.GroupID, Ref: cand.Ref,
		Fingerprint: cand.Fingerprint, Selection: cand.Selection,
		InboundTag: speedXrayInboundTag, OutboundTag: speedXrayOutboundTag,
		Port: diskPort, User: diskUser, Pass: diskPass, Canonical: cand.Canonical,
	}
	s.pendingSpeedXray = &pendingSpeedXray{state: st}
	return speedXrayEmit{
		Generation: generation, InboundTag: st.InboundTag, OutboundTag: st.OutboundTag,
		Port: diskPort, User: diskUser, Pass: diskPass, Outbound: cand.Outbound,
	}
}

// commitSpeedLive фиксирует отложенное в syncSpeedXray состояние speed-xray.json
// и причину отказа после успешной записи конфигов и применения ядра.
func (s *Service) commitSpeedLive(_ *configlayer.State, req configlayer.ApplyRequest, used configlayer.Input) error {
	if used.Preview {
		return nil
	}
	if req.Kernel != "" && req.Kernel != configlayer.KernelXray {
		return nil
	}
	if len(req.BuildOnly) > 0 && !slices.Contains(req.BuildOnly, xrayGenID) {
		return nil
	}
	canMint := speedXrayCanMint(used, s.speedXrayFixture.Load())
	selectOnly := !used.Preview && used.Trigger == configlayer.TriggerSelect && (used.Kernel == "" || used.Kernel == configlayer.KernelXray)
	if !canMint && !selectOnly {
		return nil
	}
	if len(req.Only) > 0 &&
		!slices.Contains(req.Only, configlayer.ManifestKey(configlayer.KernelXray, speedXrayInboundFile)) &&
		!slices.Contains(req.Only, configlayer.ManifestKey(configlayer.KernelXray, xrayGroupsFile)) {
		return nil
	}
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	pend := s.pendingSpeedXray
	s.pendingSpeedXray = nil
	if pend == nil {
		return nil
	}
	if !s.d.Installed().Xray || !configlayer.DesiredRouting(used.Sections).ManagedFor(configlayer.KernelXray) {
		return nil
	}
	if pend.drop {
		s.dropSpeedStateLocked()
		s.speedRefusal = pend.refusal
		return nil
	}
	if err := s.storeSpeedStateLocked(pend.state); err != nil {
		s.dropSpeedStateLocked()
		s.speedRefusal = reasonSpeedState
		return nil
	}
	s.speedRefusal = ""
	return nil
}

type speedXrayCandidate struct {
	GroupID     string
	Ref         string
	Fingerprint string
	Selection   string
	Canonical   string
	Outbound    map[string]any
}

func resolveSpeedXray(groups []Group, catalog []sources.CatalogNode, live map[string]string) (speedXrayCandidate, string) {
	byRef := make(map[string]sources.CatalogNode, len(catalog))
	var tags []string
	for _, n := range catalog {
		byRef[n.Ref] = n
		if n.XrayTag != "" {
			tags = append(tags, n.XrayTag)
		}
	}
	index := make(map[string]Group, len(groups))
	for _, g := range groups {
		index[g.ID] = g
		tags = append(tags, GroupTag(g.ID), loopbackTagPrefix+g.ID)
	}
	tags = append(tags, TagDirect, TagBlock, TagDNSIn, TagDNSIn6, TagDNSOut, TagDNSQuery, TagDNSDirect)
	if speedXrayPrefixClash(tags) {
		return speedXrayCandidate{}, reasonSpeedClash
	}
	avail := func(member string) bool {
		switch {
		case member == memberDirect || member == memberReject:
			return true
		case strings.HasPrefix(member, memberNode):
			_, ok := byRef[strings.TrimPrefix(member, memberNode)]
			return ok
		case strings.HasPrefix(member, memberGroup):
			_, ok := index[strings.TrimPrefix(member, memberGroup)]
			return ok
		default:
			return false
		}
	}
	var found []speedXrayCandidate
	for _, g := range groups {
		if g.Mode != ModeManual {
			continue
		}
		sel := effectiveSelection(g, live[g.ID], avail, nodeRefs(Resolve(g, catalog, groups).Nodes)...)
		if !strings.HasPrefix(sel, memberNode) {
			continue
		}
		ref := strings.TrimPrefix(sel, memberNode)
		n, ok := byRef[ref]
		if !ok {
			continue
		}
		clone, err := nodes.XrayOutbound(n.Node, speedXrayOutboundTag)
		if err != nil || speedXrayForbidden(clone) {
			return speedXrayCandidate{}, reasonSpeedClash
		}
		active, err := nodes.XrayOutbound(n.Node, GroupTag(g.ID))
		if err != nil {
			return speedXrayCandidate{}, reasonSpeedClone
		}
		canonical, err := speedXrayCanonical(clone)
		if err != nil {
			return speedXrayCandidate{}, reasonSpeedClone
		}
		activeCanonical, err := speedXrayCanonical(active)
		if err != nil || canonical != activeCanonical {
			return speedXrayCandidate{}, reasonSpeedClone
		}
		found = append(found, speedXrayCandidate{
			GroupID: g.ID, Ref: ref, Fingerprint: proxyping.Fingerprint(n.Node),
			Selection: sel, Canonical: canonical, Outbound: clone,
		})
	}
	if len(found) == 0 {
		return speedXrayCandidate{}, speedtest.ReasonMeasurementPathMissing
	}
	for _, other := range found[1:] {
		if other.Ref != found[0].Ref || other.Canonical != found[0].Canonical {
			return speedXrayCandidate{}, reasonSpeedAmbiguous
		}
	}
	return found[0], ""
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

func speedXrayForbidden(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			switch k {
			case "mux", "proxySettings", "dialerProxy":
				return true
			}
			if speedXrayForbidden(child) {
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

func (s *Service) assessSpeedXray(ctx context.Context, ref string) (speedXrayProof, error) {
	ev := speedtest.RouteEvidence{Kernel: configlayer.KernelXray}
	if !s.speedXrayAllowed() {
		return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonMeasurementPathMissing}, nil
	}
	if s.d.KernelState != nil {
		active := s.d.KernelState()
		if !kernelProcessUp(active, configlayer.KernelXray) {
			return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonKernelStopped}, nil
		}
		if active.Conflict || active.Kernel != configlayer.KernelXray {
			return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonRouteUnverified}, nil
		}
	}
	rawVersion := ""
	if s.d.KernelVersion != nil {
		rawVersion = strings.TrimSpace(s.d.KernelVersion(configlayer.KernelXray))
	}
	if rawVersion == "" {
		return speedXrayProof{Evidence: ev, Reason: reasonSpeedVersion}, nil
	}
	if tok := speedXrayVersionToken(rawVersion); tok != "" {
		ev.Version = tok
	} else {
		ev.Version = rawVersion
	}
	if !s.speedXrayFixture.Load() && !speedXrayPolicyCompatible(rawVersion, s.d.GOARCH) {
		return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonAdapterUnverified}, nil
	}
	view, err := s.d.Layer.ReadState()
	if err != nil {
		return speedXrayProof{}, err
	}
	if !configlayer.DesiredRouting(view.Applied).ManagedFor(configlayer.KernelXray) || !view.Routing.XrayTaken || !s.d.Installed().Xray {
		return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonRouteUnverified}, nil
	}
	groups, err := parseGroups(view.Applied[GroupsSection])
	if err != nil {
		return speedXrayProof{}, err
	}
	cat, err := s.d.Sources.Catalog(appliedInput(view), s.d.Installed())
	if err != nil {
		return speedXrayProof{}, err
	}
	cand, candReason := resolveSpeedXray(groups.Items, cat.Xray, liveSelection(view.Live))
	if candReason != "" {
		return speedXrayProof{Evidence: ev, Reason: candReason}, nil
	}
	if ref != cand.Ref {
		return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonNotActiveRoute}, nil
	}
	saved, loadErr := s.readSpeedXrayState()
	if loadErr != nil || saved.Owner != s.speedOwnerToken() || saved.Port <= 0 || saved.OutboundTag == "" {
		reason := s.currentRefusal()
		if reason == "" {
			reason = speedtest.ReasonMeasurementPathMissing
		}
		return speedXrayProof{Evidence: ev, Reason: reason}, nil
	}
	ev.Generation = saved.Generation
	ev.Ref = saved.Ref
	ev.Fingerprint = saved.Fingerprint
	if saved.Ref != cand.Ref || saved.Fingerprint != cand.Fingerprint || saved.Selection != cand.Selection || saved.GroupID != cand.GroupID || saved.Canonical != cand.Canonical {
		return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonMeasurementPathMissing, State: saved}, nil
	}
	bind := speedXrayBindOf(saved.Port)
	if bind.Other > 0 {
		return speedXrayProof{Evidence: ev, Reason: reasonSpeedExternal, State: saved}, nil
	}
	if bind.Loopback == 0 {
		return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonKernelStopped, State: saved}, nil
	}
	pid, start := speedXrayPID(bind.Inodes)
	if pid <= 0 || start == "" || !speedXrayIsXray(pid) {
		return speedXrayProof{Evidence: ev, Reason: reasonSpeedProcess, State: saved}, nil
	}
	ev.PID = pid
	ev.StartTime = start
	targets, err := s.TrafficTargets()
	if err != nil || speedXrayTargetsContain(targets, saved.OutboundTag) || speedXrayTargetsContain(targets, saved.InboundTag) {
		return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonQuotaUnverified, State: saved}, nil
	}
	route, apiErr := s.speedXrayTestRoute(ctx, saved.InboundTag)
	ev.Route = route
	if apiErr != nil {
		ev.Attribution = "testroute_unavailable"
		return speedXrayProof{Evidence: ev, Reason: reasonSpeedAPI, State: saved}, nil
	}
	ev.Attribution = "testroute"
	if route != saved.OutboundTag {
		return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonRouteUnverified, State: saved}, nil
	}
	if err := s.speedXrayCounters(ctx); err != nil {
		ev.Attribution = "counters_unavailable"
		return speedXrayProof{Evidence: ev, Reason: reasonSpeedAPI, State: saved}, nil
	}
	ev.QuotaExcluded = true
	return speedXrayProof{Evidence: ev, Proven: true, State: saved, PID: pid, Start: start}, nil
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
// сборка и предпросмотр не вносили diff и не перезапускали ядро Xray.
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

func speedXrayPortReusable(port int) bool {
	bind := speedXrayBindOf(port)
	return bind.Other == 0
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
