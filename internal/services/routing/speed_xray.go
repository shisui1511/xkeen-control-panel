package routing

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/proxy"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/sources"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
	"github.com/shisui1511/xkeen-control-panel/internal/xrayapi"
)

// speedXrayProduction — обычное применение не готовит измерительный путь,
// пока отдельная проверка не подтвердит версию и форму ядра. Закрытый флаг
// испытания включает тот же генератор заранее. Публичного переключателя нет.
const speedXrayProduction = false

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

// speedXrayAllowed сообщает, можно ли готовить путь этим процессом.
func (s *Service) speedXrayAllowed() bool {
	return speedXrayProduction || s.speedXrayFixture.Load()
}

// enableSpeedXrayFixture включает подготовку только для физического gate.
func (s *Service) enableSpeedXrayFixture() { s.speedXrayFixture.Store(true) }

// xraySpeedAdapter — адаптер Xray. Сборка процесса его пока не регистрирует:
// до подтверждения версии строка каталога остаётся недоступной.
func (s *Service) xraySpeedAdapter() speedtest.Adapter { return xraySpeedAdapter{s: s} }

type xraySpeedAdapter struct{ s *Service }

func (a xraySpeedAdapter) Inspect(ctx context.Context, ref string) (speedtest.RouteEvidence, speedtest.Availability, error) {
	proof, err := a.s.assessSpeedXray(ctx, ref)
	if err != nil {
		return speedtest.RouteEvidence{}, speedtest.Availability{}, err
	}
	reason := proof.Reason
	if proof.Proven {
		// Путь доказан для gate, но пользователю ещё не отдаётся.
		reason = speedtest.ReasonAdapterUnverified
	}
	return proof.Evidence, speedtest.Availability{
		Available:       false,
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
	if !proof.Proven {
		return nil, &speedtest.UnavailableError{Reason: proof.Reason}
	}
	return &xraySpeedLease{s: a.s, state: proof.State, pid: proof.PID, start: proof.Start, ref: proof.State.Ref, fingerprint: proof.State.Fingerprint, generation: proof.State.Generation}, nil
}

type xraySpeedLease struct {
	s           *Service
	state       speedXrayState
	pid         int
	start       string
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
	dialer, err := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(st.Port)), &proxy.Auth{User: st.User, Password: st.Pass}, proxy.Direct)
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
	if !proof.Proven || proof.PID != l.pid || proof.Start != l.start || proof.State.Generation != l.generation || proof.State.Ref != l.ref || proof.State.Fingerprint != l.fingerprint {
		reason := proof.Reason
		if reason == "" || proof.Proven {
			reason = speedtest.ReasonRouteUnverified
		}
		return &speedtest.UnavailableError{Reason: reason}
	}
	if err := l.s.speedXrayCounters(ctx); err != nil {
		return &speedtest.UnavailableError{Reason: reasonSpeedAPI}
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

// syncSpeedXray готовит или переиспользует путь под текущий вход генератора.
// Несовместимый маршрут не меняет остальные файлы: возвращается пустой набор.
func (s *Service) syncSpeedXray(groups []Group, catalog []sources.CatalogNode, live map[string]string) speedXrayEmit {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	cand, reason := resolveSpeedXray(groups, catalog, live)
	if reason != "" {
		s.dropSpeedStateLocked()
		s.speedRefusal = reason
		return speedXrayEmit{}
	}
	prev, _ := s.loadSpeedStateLocked()
	owner := s.ownerLocked()
	reuse := prev.Owner == owner && prev.GroupID == cand.GroupID && prev.Ref == cand.Ref &&
		prev.Fingerprint == cand.Fingerprint && prev.Selection == cand.Selection &&
		prev.Canonical == cand.Canonical && prev.Port > 0 && prev.User != "" && prev.Pass != "" &&
		speedXrayPortReusable(prev.Port)
	port, user, pass := prev.Port, prev.User, prev.Pass
	if !reuse {
		var err error
		port, err = speedXrayAllocatePort()
		if err != nil {
			s.dropSpeedStateLocked()
			s.speedRefusal = reasonSpeedCollision
			return speedXrayEmit{}
		}
		user, pass, err = speedXrayCreds()
		if err != nil {
			s.dropSpeedStateLocked()
			s.speedRefusal = reasonSpeedState
			return speedXrayEmit{}
		}
	}
	generation := hashParts(cand.GroupID, cand.Ref, cand.Fingerprint, cand.Selection, cand.Canonical, strconv.Itoa(port), user, pass)
	st := speedXrayState{
		Owner: owner, Generation: generation, GroupID: cand.GroupID, Ref: cand.Ref,
		Fingerprint: cand.Fingerprint, Selection: cand.Selection,
		InboundTag: speedXrayInboundTag, OutboundTag: speedXrayOutboundTag,
		Port: port, User: user, Pass: pass, Canonical: cand.Canonical,
	}
	if err := s.storeSpeedStateLocked(st); err != nil {
		s.dropSpeedStateLocked()
		s.speedRefusal = reasonSpeedState
		return speedXrayEmit{}
	}
	s.speedRefusal = ""
	return speedXrayEmit{
		Generation: generation, InboundTag: st.InboundTag, OutboundTag: st.OutboundTag,
		Port: port, User: user, Pass: pass, Outbound: cand.Outbound,
	}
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
	tags := make([]string, 0, len(catalog)+len(groups)+8)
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
	view, err := s.d.Layer.ReadState()
	if err != nil {
		return speedXrayProof{}, err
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
	if ref != saved.Ref {
		return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonNotActiveRoute, State: saved}, nil
	}
	if !configlayer.DesiredRouting(view.Applied).ManagedFor(configlayer.KernelXray) || !s.d.Installed().Xray {
		return speedXrayProof{Evidence: ev, Reason: speedtest.ReasonRouteUnverified, State: saved}, nil
	}
	groups, err := parseGroups(view.Applied[GroupsSection])
	if err != nil {
		return speedXrayProof{}, err
	}
	cat, err := s.d.Sources.Catalog(appliedInput(view), s.d.Installed())
	if err != nil {
		return speedXrayProof{}, err
	}
	cand, reason := resolveSpeedXray(groups.Items, cat.Xray, liveSelection(view.Live))
	if reason != "" || cand.Ref != saved.Ref || cand.Fingerprint != saved.Fingerprint || cand.Selection != saved.Selection || cand.GroupID != saved.GroupID || cand.Canonical != saved.Canonical {
		if reason == "" {
			reason = speedtest.ReasonRouteUnverified
		}
		return speedXrayProof{Evidence: ev, Reason: reason, State: saved}, nil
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
	version := ""
	if s.d.KernelVersion != nil {
		version = strings.TrimSpace(s.d.KernelVersion(configlayer.KernelXray))
	}
	if version == "" {
		return speedXrayProof{Evidence: ev, Reason: reasonSpeedVersion, State: saved}, nil
	}
	ev.Version = version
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
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(s.xrayAPIPort()))
	svc := services.NewXrayGRPCService(addr)
	client, release, err := svc.Acquire(ctx)
	if err != nil {
		svc.Stop()
		return nil, nil, err
	}
	return client, func() {
		release()
		svc.Stop()
	}, nil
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
	_ = os.Remove(path)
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
