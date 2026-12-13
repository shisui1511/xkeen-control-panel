package routing

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/sources"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// speedMihomoProduction — отключено по итогам физического gate 153-22
// (arm64, Mihomo 1.19.34: verdict=unavailable, approval=false, reason=adapter_unverified).
// Обычное применение не готовит измерительный слушатель. Закрытый флаг испытания
// включает тот же генератор только для стендового gate. Публичного переключателя нет.
// Пользовательский замер слушатель не создаёт и выбор группы не переписывает.
const speedMihomoProduction = false

const (
	speedMihomoListener   = "xcp-spd-in"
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

// speedMihomoEmit — слушатель, который генератор дописывает в профиль.
// Секрет уже выбран. Привязка — имя группы, не общее правило и не общий порт.
type speedMihomoEmit struct {
	Generation string
	Name       string
	GroupName  string
	NodeName   string
	Port       int
	User       string
	Pass       string
}

func (e speedMihomoEmit) ready() bool {
	return e.Port > 0 && e.Name != "" && e.GroupName != "" && e.NodeName != "" && e.User != "" && e.Pass != ""
}

// speedMihomoState — приватное состояние одного подготовленного слушателя.
// Пароль нужен ядру. В журнал он не пишется.
type speedMihomoState struct {
	Owner       string `json:"owner"`
	Generation  string `json:"generation"`
	GroupID     string `json:"group_id"`
	GroupName   string `json:"group_name"`
	Ref         string `json:"ref"`
	NodeName    string `json:"node_name"`
	Fingerprint string `json:"fingerprint"`
	Selection   string `json:"selection"`
	Listener    string `json:"listener"`
	Port        int    `json:"port"`
	User        string `json:"user"`
	Pass        string `json:"pass"`
}

type speedMihomoProof struct {
	Evidence speedtest.RouteEvidence
	Reason   string
	State    speedMihomoState
	PID      int
	Start    string
}

type speedMihomoCandidate struct {
	GroupID     string
	GroupName   string
	Ref         string
	NodeName    string
	Fingerprint string
	Selection   string
}

// speedMihomoLifetimeProven — снимки /connections приходят с интервалом и теряют
// соединения, которые успели закрыться между ними. Ни одна разобранная версия
// ядра не даёт доказанного непрерывного контракта личности и конечного учёта
// короткого потока. Пока это так, узловой доступ не открывается.
func speedMihomoLifetimeProven() bool { return false }

// speedMihomoVersionOK — релиз не ниже минимума панели. Alpha и пустая строка
// не доказывают сериализацию имени входа, поэтому слушатель не готовится.
func speedMihomoVersionOK(raw string) bool {
	v, st := configlayer.ParseKernelVersion(raw)
	if st != configlayer.VersionOK {
		return false
	}
	floor, fst := configlayer.ParseKernelVersion(configlayer.MinMihomoVersion)
	if fst != configlayer.VersionOK {
		return false
	}
	return configlayer.CompareVersions(v, floor) >= 0
}

// speedMihomoInboundSerialized — то же условие для учёта: без доказанной
// сериализации имя входа из снимка не становится признаком замера.
func speedMihomoInboundSerialized(raw string) bool { return speedMihomoVersionOK(raw) }

func (s *Service) speedMihomoAllowed() bool {
	return speedMihomoProduction || s.speedMihomoFixture.Load()
}

func (s *Service) enableSpeedMihomoFixture() { s.speedMihomoFixture.Store(true) }

// bindSpeedMihomoQuota связывает учёт с личностью задания. Вызывающий не должен
// брать замок службы маршрутизации. Пустые функции допустимы.
// В cmd/xcp/main.go метод намеренно не подключён до подтверждения непрерывной
// модели учёта Mihomo и используется только физическим роутерным тестом
// router_speedtest_mihomo_test.go; регистрация измерения не выполняется, пока
// speedMihomoLifetimeProven остаётся false.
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

// MihomoSpeedAdapter возвращает безопасный закрытый адаптер Mihomo для сборки
// процесса. После отрицательного gate 153-22 (adapter_unverified) он всегда
// остаётся unavailable и не открывает измерительную передачу.
func (s *Service) MihomoSpeedAdapter() speedtest.Adapter { return mihomoSpeedAdapter{s: s} }

func (s *Service) mihomoSpeedAdapter() speedtest.Adapter { return s.MihomoSpeedAdapter() }

type mihomoSpeedAdapter struct{ s *Service }

func (a mihomoSpeedAdapter) Status() speedtest.AdapterStatus {
	return speedtest.AdapterStatus{
		State:  speedtest.Unavailable,
		Reason: speedtest.ReasonAdapterUnverified,
	}
}

func (a mihomoSpeedAdapter) Inspect(ctx context.Context, ref string) (speedtest.RouteEvidence, speedtest.Availability, error) {
	proof, err := a.s.assessSpeedMihomo(ctx, ref)
	if err != nil {
		return speedtest.RouteEvidence{}, speedtest.Availability{}, err
	}
	return proof.Evidence, speedtest.Availability{
		Available:       false,
		Reason:          publicSpeedReason(proof.Reason),
		Kernel:          configlayer.KernelMihomo,
		RouteGeneration: proof.Evidence.Generation,
	}, nil
}

// Open не открывает передачу. Непрерывный контракт не доказан, поэтому владение
// не выдаётся и выбор группы не меняется.
func (a mihomoSpeedAdapter) Open(ctx context.Context, ref string) (speedtest.RouteLease, error) {
	proof, err := a.s.assessSpeedMihomo(ctx, ref)
	if err != nil {
		return nil, err
	}
	a.s.clearSpeedMihomoJob()
	reason := proof.Reason
	if reason == "" {
		reason = speedtest.ReasonAdapterUnverified
	}
	return nil, &speedtest.UnavailableError{Reason: publicSpeedReason(reason)}
}

func (s *Service) syncSpeedMihomo(
	groups []Group, catalog []sources.CatalogNode, live map[string]string, listenerNames []string, in configlayer.Input,
) speedMihomoEmit {
	s.speedMu.Lock()
	defer s.speedMu.Unlock()
	readOnly := in.Preview || (in.Kernel != "" && in.Kernel != configlayer.KernelMihomo)
	version := ""
	if s.d.KernelVersion != nil {
		version = s.d.KernelVersion(configlayer.KernelMihomo)
	}
	if !speedMihomoVersionOK(version) {
		if !readOnly {
			s.dropSpeedMihomoLocked()
			s.speedMihomoRefusal = reasonMihomoVersion
		}
		return speedMihomoEmit{}
	}
	cand, reason := resolveSpeedMihomo(groups, catalog, live, listenerNames, s.mihomoGroupsAvailable())
	if reason != "" {
		if !readOnly {
			s.dropSpeedMihomoLocked()
			s.speedMihomoRefusal = reason
		}
		return speedMihomoEmit{}
	}
	prev, _ := s.loadSpeedMihomoLocked()
	owner := s.ownerLocked()
	if readOnly {
		if prev.Port <= 0 || prev.User == "" || prev.Pass == "" {
			return speedMihomoEmit{}
		}
		gen := hashParts("preserved", cand.GroupID, cand.GroupName, cand.Ref, cand.NodeName, cand.Fingerprint, cand.Selection, strconv.Itoa(prev.Port), prev.User)
		return speedMihomoEmit{
			Generation: gen, Name: speedMihomoListener, GroupName: cand.GroupName, NodeName: cand.NodeName,
			Port: prev.Port, User: prev.User, Pass: prev.Pass,
		}
	}
	reuse := prev.Owner == owner && prev.GroupID == cand.GroupID && prev.GroupName == cand.GroupName &&
		prev.Ref == cand.Ref && prev.NodeName == cand.NodeName && prev.Fingerprint == cand.Fingerprint &&
		prev.Selection == cand.Selection && prev.Listener == speedMihomoListener &&
		prev.Port > 0 && prev.User != "" && prev.Pass != "" && speedXrayPortReusable(prev.Port)
	port, user, pass := prev.Port, prev.User, prev.Pass
	if !reuse {
		var err error
		port, err = speedXrayAllocatePort()
		if err != nil {
			s.dropSpeedMihomoLocked()
			s.speedMihomoRefusal = reasonMihomoCollision
			return speedMihomoEmit{}
		}
		user, pass, err = speedXrayCreds()
		if err != nil {
			s.dropSpeedMihomoLocked()
			s.speedMihomoRefusal = reasonMihomoState
			return speedMihomoEmit{}
		}
	}
	generation := hashParts(cand.GroupID, cand.GroupName, cand.Ref, cand.NodeName, cand.Fingerprint, cand.Selection, strconv.Itoa(port), user)
	st := speedMihomoState{
		Owner: owner, Generation: generation, GroupID: cand.GroupID, GroupName: cand.GroupName,
		Ref: cand.Ref, NodeName: cand.NodeName, Fingerprint: cand.Fingerprint, Selection: cand.Selection,
		Listener: speedMihomoListener, Port: port, User: user, Pass: pass,
	}
	if err := s.storeSpeedMihomoLocked(st); err != nil {
		s.dropSpeedMihomoLocked()
		s.speedMihomoRefusal = reasonMihomoState
		return speedMihomoEmit{}
	}
	s.speedMihomoRefusal = ""
	return speedMihomoEmit{
		Generation: generation, Name: st.Listener, GroupName: st.GroupName, NodeName: st.NodeName,
		Port: port, User: user, Pass: pass,
	}
}

func resolveSpeedMihomo(groups []Group, catalog []sources.CatalogNode, live map[string]string, listenerNames []string, groupsOK bool) (speedMihomoCandidate, string) {
	if !groupsOK {
		return speedMihomoCandidate{}, speedtest.ReasonMeasurementPathMissing
	}
	for _, name := range listenerNames {
		if name == speedMihomoListener {
			return speedMihomoCandidate{}, reasonMihomoCollision
		}
	}
	for _, g := range groups {
		if g.Name == speedMihomoListener {
			return speedMihomoCandidate{}, reasonMihomoCollision
		}
	}
	b := newMihomoBuild(mihomoBuild{groups: groups, catalog: catalog, groupsOK: true})
	b.prepare()
	byRef := b.nodeByRef
	var found []speedMihomoCandidate
	for _, g := range groups {
		if g.Mode != ModeManual || g.Name == "" || g.Name == speedMihomoListener {
			continue
		}
		shape := b.shapeByID[g.ID]
		if shape == nil {
			continue
		}
		sel := effectiveSelection(g, live[g.ID], func(member string) bool {
			switch {
			case member == memberDirect || member == memberReject:
				return true
			case strings.HasPrefix(member, memberNode):
				_, ok := byRef[strings.TrimPrefix(member, memberNode)]
				return ok
			case strings.HasPrefix(member, memberGroup):
				return b.byID[strings.TrimPrefix(member, memberGroup)] != nil
			default:
				return false
			}
		}, nodeRefs(b.res[g.ID].Nodes)...)
		ref, ok := strings.CutPrefix(sel, memberNode)
		if !ok {
			// Вложенная группа, DIRECT и REJECT этим слушателем не измеряются.
			continue
		}
		n, ok := byRef[ref]
		if !ok {
			continue
		}
		nodeName := shape.names[ref]
		if nodeName == "" || nodeName == mihomoDirect || nodeName == mihomoReject || nodeName == speedMihomoListener {
			return speedMihomoCandidate{}, reasonMihomoClash
		}
		found = append(found, speedMihomoCandidate{
			GroupID: g.ID, GroupName: g.Name, Ref: ref, NodeName: nodeName,
			Fingerprint: proxyping.Fingerprint(n.Node), Selection: sel,
		})
	}
	if len(found) == 0 {
		return speedMihomoCandidate{}, speedtest.ReasonMeasurementPathMissing
	}
	if len(found) != 1 {
		return speedMihomoCandidate{}, reasonMihomoAmbiguous
	}
	return found[0], ""
}

func (s *Service) assessSpeedMihomo(ctx context.Context, ref string) (speedMihomoProof, error) {
	ev := speedtest.RouteEvidence{Kernel: configlayer.KernelMihomo, Attribution: "unproven"}
	if !s.speedMihomoAllowed() {
		if !speedMihomoLifetimeProven() {
			return speedMihomoProof{Evidence: ev, Reason: speedtest.ReasonAdapterUnverified}, nil
		}
		return speedMihomoProof{Evidence: ev, Reason: speedtest.ReasonMeasurementPathMissing}, nil
	}
	version := ""
	if s.d.KernelVersion != nil {
		version = strings.TrimSpace(s.d.KernelVersion(configlayer.KernelMihomo))
	}
	if !speedMihomoVersionOK(version) {
		ev.Version = version
		return speedMihomoProof{Evidence: ev, Reason: reasonMihomoVersion}, nil
	}
	ev.Version = version
	view, err := s.d.Layer.ReadState()
	if err != nil {
		return speedMihomoProof{}, err
	}
	saved, loadErr := s.readSpeedMihomoState()
	owner := s.speedOwnerToken()
	if loadErr != nil || saved.Owner != owner || saved.Port <= 0 || saved.Listener != speedMihomoListener {
		reason := s.currentMihomoRefusal()
		if reason == "" {
			reason = speedtest.ReasonMeasurementPathMissing
		}
		return speedMihomoProof{Evidence: ev, Reason: reason}, nil
	}
	ev.Generation = saved.Generation
	ev.Ref = saved.Ref
	ev.Fingerprint = saved.Fingerprint
	ev.Route = saved.GroupName
	if ref != saved.Ref {
		return speedMihomoProof{Evidence: ev, Reason: speedtest.ReasonNotActiveRoute, State: saved}, nil
	}
	if !configlayer.DesiredRouting(view.Applied).ManagedFor(configlayer.KernelMihomo) || !s.d.Installed().Mihomo {
		return speedMihomoProof{Evidence: ev, Reason: speedtest.ReasonRouteUnverified, State: saved}, nil
	}
	groups, err := parseGroups(view.Applied[GroupsSection])
	if err != nil {
		return speedMihomoProof{}, err
	}
	cat, err := s.d.Sources.Catalog(appliedInput(view), s.d.Installed())
	if err != nil {
		return speedMihomoProof{}, err
	}
	cand, reason := resolveSpeedMihomo(groups.Items, cat.Mihomo, liveSelection(view.Live), nil, s.mihomoGroupsAvailable())
	if reason != "" || cand.Ref != saved.Ref || cand.GroupID != saved.GroupID || cand.NodeName != saved.NodeName || cand.Fingerprint != saved.Fingerprint || cand.Selection != saved.Selection {
		if reason == "" {
			reason = speedtest.ReasonRouteUnverified
		}
		return speedMihomoProof{Evidence: ev, Reason: reason, State: saved}, nil
	}
	bind := speedXrayBindOf(saved.Port)
	if bind.Other > 0 {
		return speedMihomoProof{Evidence: ev, Reason: reasonMihomoExternal, State: saved}, nil
	}
	if bind.Loopback == 0 {
		return speedMihomoProof{Evidence: ev, Reason: speedtest.ReasonKernelStopped, State: saved}, nil
	}
	pid, start := speedXrayPID(bind.Inodes)
	if pid <= 0 || start == "" || !speedMihomoIsMihomo(pid) {
		return speedMihomoProof{Evidence: ev, Reason: reasonMihomoProcess, State: saved}, nil
	}
	ev.PID = pid
	ev.StartTime = start
	if s.d.Mihomo == nil || !s.d.Mihomo.HasController() {
		return speedMihomoProof{Evidence: ev, Reason: reasonMihomoAPI, State: saved}, nil
	}
	now, apiErr := s.d.Mihomo.ProxyNow(ctx, saved.GroupName)
	if apiErr != nil || now == "" {
		return speedMihomoProof{Evidence: ev, Reason: reasonMihomoAPI, State: saved}, nil
	}
	if now == mihomoDirect || now == mihomoReject || now != saved.NodeName {
		return speedMihomoProof{Evidence: ev, Reason: speedtest.ReasonRouteUnverified, State: saved}, nil
	}
	// Локальные условия сошлись, но короткий поток между снимками ненаблюдаем.
	// Исключение из квот не заявляется, передача не открывается.
	ev.QuotaExcluded = false
	ev.Attribution = "unproven"
	return speedMihomoProof{Evidence: ev, Reason: speedtest.ReasonAdapterUnverified, State: saved, PID: pid, Start: start}, nil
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

// attachSpeedMihomoListener дописывает SOCKS на loopback к уже существующим
// слушателям. Общий mixed-порт не используется. Если ключ listeners не
// последовательность, слушатель не подменяется: применение пользователя не ломается.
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
