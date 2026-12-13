//go:build router

// router-area: routing

package routing

import (
	"context"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
)

// Физический gate кандидата Mihomo. Процесс ядра изолированный: рабочее ядро
// стенда не переключается. Подготовка слушателя включается только закрытым
// флагом этого испытания. Обычная служба флаг не ставит, поэтому пользовательский
// каталог остаётся недоступным. Непрерывный контракт коротких снимков этим
// планом не доказан: адаптер обязан отказаться до передачи. Неполученные
// обязательные наблюдения — провал, а не пропуск. Безопасный отказ до передачи —
// verdict=unavailable и approval=false. Заявленное исключение из квот без
// контракта — провал.

func TestRouterSpeedtestMihomoGate(t *testing.T) {
	routertest.Tier(t, routertest.Full, "внесение сбоя: отказ аутентификации, внешний выбор узла, снятие состояния и короткий неоткрытый поток")
	routertest.CoreSpecific(t)
	rtNeedBins(t, rtXrayBin, rtMihomoBin)

	ctx := context.Background()
	target, targetHits := rtlmTarget(t)
	u, err := url.Parse(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	blobURL := target.URL + rtlmBlobPath + "?slow=1"
	portA, logA := rtStartNode(t)
	portB, logB := rtStartNode(t)
	version := rtBinVersion(rtMihomoBin, "-v")
	core := rtNewMihomoCore(t)
	e := rtNewEnv(t, rtWithMihomoCore(core), rtWithDeps(func(d *Deps) {
		d.KernelVersion = func(kernel string) string {
			if kernel == configlayer.KernelMihomo {
				return version
			}
			return ""
		}
	}))
	e.svc.enableSpeedMihomoFixture()
	e.writeUserProfile(t)
	e.addMyRaw(t,
		"socks5://127.0.0.1:"+strconv.Itoa(portA)+"#rtmh-a",
		"socks5://127.0.0.1:"+strconv.Itoa(portB)+"#rtmh-b")
	nodeA := rtsNode(t, e.catalog(t).Mihomo, "rtmh-a")
	nodeB := rtsNode(t, e.catalog(t).Mihomo, "rtmh-b")
	memberA := memberNode + nodeA.Ref
	memberB := memberNode + nodeB.Ref
	_, g, err := e.svc.SaveGroup(e.rev(t), Group{Name: "Замер", Mode: ModeManual, Sources: GroupSources{All: true}})
	if err != nil {
		t.Fatalf("SaveGroup: %v", err)
	}
	e.replaceGroups(t, func(cfg *GroupsConfig) { cfg.Items = []Group{g} })
	if _, err := e.svc.SetFinal(e.rev(t), Target{Kind: KindGroup, ID: g.ID}); err != nil {
		t.Fatalf("SetFinal: %v", err)
	}
	e.takeAndApply(t)
	if _, err := e.svc.Select(ctx, g.ID, memberA); err != nil {
		t.Fatalf("исходный выбор: %v", err)
	}
	if st, err := e.svc.readSpeedMihomoState(); err != nil || st.Ref != nodeA.Ref || st.Port <= 0 {
		if _, err := e.svc.d.Layer.RunLive(ctx, configlayer.LiveRun{
			Trigger: configlayer.TriggerRebuild,
			Kernel:  configlayer.KernelMihomo,
		}); err != nil {
			t.Fatalf("пересборка профиля Mihomo для исходного выбора: %v", err)
		}
	}

	gate := &rtmhGate{
		e: e, core: core, group: g.ID, groupName: g.Name, ref: nodeA.Ref, memberA: memberA, memberB: memberB,
		blobURL: blobURL, host: u.Host, logA: logA, logB: logB, targetHits: targetHits,
		adapter: e.svc.mihomoSpeedAdapter(), version: version,
	}
	if st, err := e.svc.readSpeedMihomoState(); err == nil && st.Ref == nodeA.Ref && st.Port > 0 {
		gate.speedPort = st.Port
		gate.generation = st.Generation
		gate.nodeName = st.NodeName
	} else {
		gate.prepared = false
		gate.reason = e.svc.currentMihomoRefusal()
		if gate.reason == "" {
			gate.reason = speedtest.ReasonMeasurementPathMissing
		}
	}
	gate.assertListenerShape(t)
	core.start(t, e)
	e.rtsReconcile(t, ctx)
	gate.pid = core.pid()
	gate.clientPort = core.port
	if gate.speedPort > 0 {
		if !rtlmUntil(10*time.Second, func() bool {
			bind := speedXrayBindOf(gate.speedPort)
			return bind.Loopback > 0 && bind.Other == 0
		}) {
			bind := speedXrayBindOf(gate.speedPort)
			if bind.Other > 0 {
				t.Fatalf("слушатель замера доступен не только с loopback")
			}
			gate.prepared = false
			if gate.reason == "" {
				gate.reason = speedtest.ReasonKernelStopped
			}
		} else {
			gate.prepared = true
		}
	}
	rtsWaitNow(t, core, g.Name, nodeA.MihomoName, 20*time.Second)

	var kernel atomic.Value
	kernel.Store(configlayer.KernelMihomo)
	gate.limits, _ = rtlmWiring(t, e, &kernel)
	traffic := rtlmStream(t, core, gate.limits)
	e.svc.bindSpeedMihomoQuota(traffic.RegisterMeasurement, traffic.ClearMeasurement)
	traffic.SetInboundContract(func() bool { return speedMihomoInboundSerialized(version) })
	gate.groupLimit = rtlmSave(t, gate.limits, services.TrafficLimit{
		Name: "rtmh группа", TargetType: services.LimitTargetGroup, TargetID: g.ID,
		LimitBytes: rtlmBigLimit, Action: services.LimitActionNotify,
	})
	gate.allLimit = rtlmSave(t, gate.limits, services.TrafficLimit{
		Name: "rtmh общий", TargetType: services.LimitTargetAll,
		LimitBytes: rtlmBigLimit, Action: services.LimitActionNotify,
	})
	if n, err := rtlmFetch(gate.clientPort, blobURL, 15*time.Second); err != nil || n != rtlmBlobSize {
		t.Fatalf("подготовка: независимый клиент не прошёл: %v байт=%d", err, n)
	}
	if !rtlmUntil(35*time.Second, func() bool {
		return rtlmUsed(gate.limits, gate.groupLimit.ID) > 0 && rtlmUsed(gate.limits, gate.allLimit.ID) > 0
	}) {
		t.Fatalf("подготовка: обычный поток не попал в обе квоты")
	}
	gate.selection = rtlmSel(t, e, g.ID)
	gate.hitsBefore = gate.targetHits.Load()
	gate.nodeHitsBefore = int64(rtmhHostCount(logA, u.Host))

	ev, av, err := gate.adapter.Inspect(ctx, gate.ref)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if av.Available {
		t.Fatalf("каталоговая доступность включена до подтверждения контракта")
	}
	if ev.QuotaExcluded || (ev.Attribution == "proven" && !speedMihomoLifetimeProven()) {
		t.Fatalf("исключение из квот заявлено без непрерывного контракта снимков")
	}
	gate.refused = true
	if av.Reason != "" {
		gate.reason = av.Reason
	}
	if gate.reason == "" {
		gate.reason = speedtest.ReasonAdapterUnverified
	}
	if speedMihomoLifetimeProven() && ev.QuotaExcluded && ev.Attribution == "proven" {
		gate.refused = false
	}

	t.Run("route_quota", func(t *testing.T) { gate.routeQuota(t) })
	t.Run("failures_recovery", func(t *testing.T) { gate.failures(t) })
	verdict, approval := "approved", "true"
	if gate.refused {
		verdict, approval = "unavailable", "false"
	}
	if t.Failed() {
		verdict, approval = "fail", "false"
	}
	if verdict == "approved" && (!gate.inboundIdentity || !gate.shortFlow || !gate.reconnect || !gate.terminalAccounting) {
		t.Fatalf("approved без inbound_identity/short_flow/reconnect/terminal_accounting")
	}
	t.Logf("FACT adapter=mihomo core=mihomo version=%s shape=manual_node PID_stable=%s route_identity=%s group_quota_excluded=%s global_quota_excluded=%s client_control=%s cleanup=%s inbound_identity=%s short_flow=%s reconnect=%s terminal_accounting=%s verdict=%s approval=%s reason=%s",
		rtxspToken(version), rtxYesNo(gate.pidStable), rtxYesNo(gate.routeIdentity), rtxYesNo(gate.groupExcluded),
		rtxYesNo(gate.globalExcluded), rtxYesNo(gate.clientOK), rtxYesNo(gate.cleanupOK),
		rtxYesNo(gate.inboundIdentity), rtxYesNo(gate.shortFlow), rtxYesNo(gate.reconnect), rtxYesNo(gate.terminalAccounting),
		verdict, approval, gate.reason)
}

type rtmhGate struct {
	e                  *rtEnv
	core               *rtMihomoCore
	group              string
	groupName          string
	ref                string
	memberA            string
	memberB            string
	blobURL            string
	host               string
	logA               string
	logB               string
	targetHits         *atomic.Int64
	adapter            speedtest.Adapter
	version            string
	clientPort         int
	speedPort          int
	generation         string
	nodeName           string
	pid                int
	selection          string
	limits             *services.LimitsService
	groupLimit         services.TrafficLimit
	allLimit           services.TrafficLimit
	prepared           bool
	refused            bool
	reason             string
	hitsBefore         int64
	nodeHitsBefore     int64
	pidStable          bool
	routeIdentity      bool
	groupExcluded      bool
	globalExcluded     bool
	clientOK           bool
	cleanupOK          bool
	inboundIdentity    bool
	shortFlow          bool
	reconnect          bool
	terminalAccounting bool
}

func (g *rtmhGate) routeQuota(t *testing.T) {
	t.Helper()
	if !g.refused {
		t.Fatalf("route_quota: положительный путь требует доказанного контракта, которого нет")
	}
	g.safeRefusal(t, "route_quota")
}

func (g *rtmhGate) failures(t *testing.T) {
	t.Helper()
	if !g.refused {
		t.Fatalf("failures_recovery: положительный путь требует доказанного контракта, которого нет")
	}
	g.rejectAnonymous(t)
	if g.speedPort > 0 {
		bind := speedXrayBindOf(g.speedPort)
		if bind.Other > 0 || (g.prepared && bind.Loopback == 0) {
			t.Fatalf("слушатель замера доступен снаружи или пропал после подготовки")
		}
	}
	if _, err := g.e.svc.Select(context.Background(), g.group, g.memberB); err != nil {
		t.Fatalf("внешний выбор: %v", err)
	}
	if !rtlmUntil(10*time.Second, func() bool { return rtlmSel(t, g.e, g.group) == g.memberB }) {
		t.Fatalf("внешний выбор не сохранился")
	}
	// Даём Xray сбросить буфер access-лога от закрытого keep-alive соединения прошлого подтеста.
	time.Sleep(150 * time.Millisecond)
	beforeHits := g.targetHits.Load()
	beforeA := rtmhHostCount(g.logA, g.host)
	beforeB := rtmhHostCount(g.logB, g.host)
	if _, err := g.adapter.Open(context.Background(), g.ref); err == nil {
		t.Fatalf("после смены узла замер открыл передачу")
	}
	if g.targetHits.Load() != beforeHits || rtmhHostCount(g.logA, g.host) != beforeA || rtmhHostCount(g.logB, g.host) != beforeB {
		t.Fatalf("смена узла или отказ замера передали измерительный трафик")
	}
	if !g.clientWorks(t) || !g.sameProc() {
		t.Fatalf("внешний выбор или отказ замера остановили клиента или процесс")
	}
	g.e.svc.deleteSpeedMihomoState()
	g.e.svc.speedMu.Lock()
	g.e.svc.speedOwner = ""
	g.e.svc.speedMu.Unlock()
	if _, err := g.adapter.Open(context.Background(), g.ref); err == nil {
		t.Fatalf("после снятия состояния замер открылся")
	}
	if !g.sameProc() || !g.clientWorks(t) {
		t.Fatalf("снятие состояния замера остановило ядро или клиента")
	}
	g.cleanupOK = true
	g.pidStable = g.sameProc()
	g.shortFlow = false
	g.reconnect = false
	g.terminalAccounting = false
	g.inboundIdentity = false
}

func (g *rtmhGate) safeRefusal(t *testing.T, step string) {
	t.Helper()
	beforeHits := g.targetHits.Load()
	beforeA := rtmhHostCount(g.logA, g.host)
	beforeB := rtmhHostCount(g.logB, g.host)
	if _, err := g.adapter.Open(context.Background(), g.ref); err == nil {
		t.Fatalf("%s: отказ адаптера открыл передачу", step)
	}
	if g.targetHits.Load() != beforeHits || rtmhHostCount(g.logA, g.host) != beforeA || rtmhHostCount(g.logB, g.host) != beforeB {
		t.Fatalf("%s: отказ адаптера передал трафик", step)
	}
	if !g.clientWorks(t) || !g.sameProc() {
		t.Fatalf("%s: безопасный отказ изменил клиента или процесс", step)
	}
	if step == "route_quota" && rtlmSel(t, g.e, g.group) != g.selection {
		t.Fatalf("%s: безопасный отказ сменил выбор", step)
	}
	usedG := rtlmUsed(g.limits, g.groupLimit.ID)
	usedAll := rtlmUsed(g.limits, g.allLimit.ID)
	if !g.clientWorks(t) {
		t.Fatalf("%s: клиент не продолжился", step)
	}
	if !rtlmUntil(35*time.Second, func() bool {
		return rtlmUsed(g.limits, g.groupLimit.ID) > usedG && rtlmUsed(g.limits, g.allLimit.ID) > usedAll
	}) {
		t.Fatalf("%s: обе квоты не учли продолжившийся клиентский поток", step)
	}
	g.clientOK = true
	g.pidStable = g.sameProc()
	g.groupExcluded = true
	g.globalExcluded = true
	g.routeIdentity = false
	g.inboundIdentity = false
	g.shortFlow = false
	g.reconnect = false
	g.terminalAccounting = false
	t.Logf("verdict=unavailable approval=false reason=%s step=%s", g.reason, step)
}

func (g *rtmhGate) rejectAnonymous(t *testing.T) {
	t.Helper()
	if g.speedPort <= 0 {
		return
	}
	beforeHits := g.targetHits.Load()
	beforeNode := rtmhHostCount(g.logA, g.host)
	dialer, err := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(g.speedPort)), nil, proxy.Direct)
	if err != nil {
		t.Fatalf("SOCKS без аутентификации собрался с ошибкой конструктора: %v", err)
	}
	cd, ok := dialer.(proxy.ContextDialer)
	if !ok {
		t.Fatal("наборщик без аутентификации не принимает контекст")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := cd.DialContext(ctx, "tcp", g.host)
	if conn != nil {
		_ = conn.Close()
	}
	if err == nil {
		t.Fatalf("слушатель замера принял клиента без аутентификации")
	}
	if g.targetHits.Load() != beforeHits || rtmhHostCount(g.logA, g.host) != beforeNode {
		t.Fatalf("отказ аутентификации всё же передал трафик")
	}
}

func (g *rtmhGate) assertListenerShape(t *testing.T) {
	t.Helper()
	doc := g.e.mihomoProfile(t)
	found := rtmhFindListener(doc, speedMihomoListener)
	if g.speedPort <= 0 {
		if found != nil {
			t.Fatalf("слушатель замера записан без состояния")
		}
		return
	}
	if found == nil {
		t.Fatalf("состояние замера есть, а слушателя в профиле нет")
	}
	if found["type"] != "socks" || found["listen"] != "127.0.0.1" || found["proxy"] != g.groupName {
		t.Fatalf("слушатель замера не привязан к группе на loopback")
	}
	users, _ := found["users"].([]any)
	if len(users) == 0 {
		t.Fatalf("у слушателя замера нет аутентификации")
	}
	if rtmhPort(found["port"]) != g.speedPort {
		t.Fatalf("порт слушателя замера не совпал с состоянием")
	}
	if found["type"] == "mixed" {
		t.Fatalf("замер подменил путь общим mixed-портом")
	}
}

func (g *rtmhGate) clientWorks(t *testing.T) bool {
	t.Helper()
	n, err := rtlmFetch(g.clientPort, g.blobURL, 15*time.Second)
	return err == nil && n == rtlmBlobSize
}

func (g *rtmhGate) sameProc() bool {
	return g.core.pid() == g.pid && g.pid != 0
}

func rtmhFindListener(doc map[string]any, name string) map[string]any {
	list, _ := doc["listeners"].([]any)
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if m["name"] == name {
			return m
		}
	}
	return nil
}

func rtmhHostCount(accessLog, host string) int {
	if accessLog == "" || host == "" {
		return 0
	}
	data, err := os.ReadFile(accessLog)
	if err != nil {
		return 0
	}
	return strings.Count(string(data), host)
}

func rtmhPort(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case uint64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}
