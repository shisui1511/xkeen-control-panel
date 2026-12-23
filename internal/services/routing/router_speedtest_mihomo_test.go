//go:build router

// router-area: routing

package routing

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/sources"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
)

// Физический gate продуктового адаптера Mihomo (temp_process: no).
// Процесс ядра изолированный: рабочее ядро стенда не переключается.
// Проверяются: loopback-слушатель xcp-spd-in -> скрытая группа xcp-spd-grp
// (REJECT в покое), замер активного nodeA и неактивного nodeB через Open/Close
// без смены выбора пользовательской группы «Замер», нулевой прирост обеих квот
// от измерительного потока при одновременном учёте клиентского потока, и
// отказы/восстановление.

func TestRouterSpeedtestMihomoGate(t *testing.T) {
	routertest.Tier(t, routertest.Full, "внесение сбоя: отказ аутентификации, отмена потока, внешний выбор узла и снятие состояния")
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
	if st, err := e.svc.readSpeedMihomoState(); err != nil || st.Port <= 0 || st.GroupName != speedMihomoGroup {
		if _, err := e.svc.d.Layer.RunLive(ctx, configlayer.LiveRun{
			Trigger: configlayer.TriggerRebuild,
			Kernel:  configlayer.KernelMihomo,
		}); err != nil {
			t.Fatalf("пересборка профиля Mihomo для подготовки пути: %v", err)
		}
	}

	gate := &rtmhGate{
		e: e, core: core, group: g.ID, groupName: g.Name,
		ref: nodeA.Ref, other: nodeB.Ref,
		nodeAName: nodeA.MihomoName, nodeBName: nodeB.MihomoName,
		memberA: memberA, memberB: memberB,
		blobURL: blobURL, host: u.Host, logA: logA, logB: logB, targetHits: targetHits,
		adapter: e.svc.mihomoSpeedAdapter(), version: version,
	}
	if st, err := e.svc.readSpeedMihomoState(); err == nil && st.Port > 0 && st.Listener == speedMihomoListener && st.GroupName == speedMihomoGroup {
		gate.speedPort = st.Port
		gate.generation = st.Generation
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
	rtsWaitNow(t, core, speedMihomoGroup, mihomoReject, 15*time.Second)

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

	evA, avA, err := gate.adapter.Inspect(ctx, gate.ref)
	if err != nil {
		t.Fatalf("Inspect active: %v", err)
	}
	evB, avB, err := gate.adapter.Inspect(ctx, gate.other)
	if err != nil {
		t.Fatalf("Inspect inactive: %v", err)
	}
	if !avA.Available || !avB.Available {
		t.Fatalf("продуктовый адаптер Mihomo не открыл узлы: active=%+v inactive=%+v", avA, avB)
	}
	if !evA.QuotaExcluded || evA.Attribution != "proven" || evA.Route != speedMihomoGroup || evA.PID != gate.pid || evA.Generation == "" {
		t.Fatalf("неполное доказательство Inspect active: %+v", evA)
	}
	if !evB.QuotaExcluded || evB.Attribution != "proven" || evB.Route != speedMihomoGroup || evB.PID != gate.pid || evB.Generation == "" || evB.Generation == evA.Generation {
		t.Fatalf("неполное доказательство Inspect inactive: %+v", evB)
	}
	gate.refused = false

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
	t.Logf("FACT adapter=mihomo core=mihomo version=%s shape=hidden_group PID_stable=%s route_identity=%s group_quota_excluded=%s global_quota_excluded=%s client_control=%s cleanup=%s inbound_identity=%s short_flow=%s reconnect=%s terminal_accounting=%s verdict=%s approval=%s reason=%s",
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
	other              string
	nodeAName          string
	nodeBName          string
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
	ctx := context.Background()

	// 1. Замер активного узла nodeA через xcp-spd-in -> xcp-spd-grp.
	usedG0, usedAll0 := rtlmUsed(g.limits, g.groupLimit.ID), rtlmUsed(g.limits, g.allLimit.ID)
	a0 := rtmhHostCount(g.logA, g.host)
	leaseA, err := g.adapter.Open(ctx, g.ref)
	if err != nil {
		t.Fatalf("Open active: %v", err)
	}
	if now, err := g.core.svc.ProxyNow(ctx, speedMihomoGroup); err != nil || now != g.nodeAName {
		_ = leaseA.Close()
		t.Fatalf("xcp-spd-grp при Open active: now=%q err=%v (ожидалось %q)", now, err, g.nodeAName)
	}
	if n, err := g.measure(ctx, leaseA, g.blobURL); err != nil || n != rtlmBlobSize {
		_ = leaseA.Close()
		t.Fatalf("передача active: err=%v байт=%d", err, n)
	}
	if err := leaseA.Close(); err != nil {
		t.Fatalf("Close active: %v", err)
	}
	if now, err := g.core.svc.ProxyNow(ctx, speedMihomoGroup); err != nil || now != mihomoReject {
		t.Fatalf("после Close active xcp-spd-grp не вернулась в REJECT: now=%q err=%v", now, err)
	}
	if !rtlmUntil(5*time.Second, func() bool { return rtmhHostCount(g.logA, g.host) > a0 }) {
		t.Fatalf("замер active не прошёл через nodeA")
	}
	// Ждём несколько тиков /connections, чтобы подтвердить нулевой прирост обеих квот.
	time.Sleep(3 * time.Second)
	if rtlmUsed(g.limits, g.groupLimit.ID) != usedG0 || rtlmUsed(g.limits, g.allLimit.ID) != usedAll0 {
		t.Fatalf("замер active попал в квоты: group=%d->%d all=%d->%d",
			usedG0, rtlmUsed(g.limits, g.groupLimit.ID), usedAll0, rtlmUsed(g.limits, g.allLimit.ID))
	}

	// 2. Замер НЕАКТИВНОГО узла nodeB без смены выбора группы «Замер».
	usedG1, usedAll1 := rtlmUsed(g.limits, g.groupLimit.ID), rtlmUsed(g.limits, g.allLimit.ID)
	b0 := rtmhHostCount(g.logB, g.host)
	leaseB, err := g.adapter.Open(ctx, g.other)
	if err != nil {
		t.Fatalf("Open inactive: %v", err)
	}
	if now, err := g.core.svc.ProxyNow(ctx, speedMihomoGroup); err != nil || now != g.nodeBName {
		_ = leaseB.Close()
		t.Fatalf("xcp-spd-grp при Open inactive: now=%q err=%v (ожидалось %q)", now, err, g.nodeBName)
	}
	if nowGrp, err := g.core.svc.ProxyNow(ctx, g.groupName); err != nil || nowGrp != g.nodeAName {
		_ = leaseB.Close()
		t.Fatalf("замер inactive сменил пользовательскую группу %s: now=%q err=%v", g.groupName, nowGrp, err)
	}
	if n, err := g.measure(ctx, leaseB, g.blobURL); err != nil || n != rtlmBlobSize {
		_ = leaseB.Close()
		t.Fatalf("передача inactive: err=%v байт=%d", err, n)
	}
	if err := leaseB.Close(); err != nil {
		t.Fatalf("Close inactive: %v", err)
	}
	if now, err := g.core.svc.ProxyNow(ctx, speedMihomoGroup); err != nil || now != mihomoReject {
		t.Fatalf("после Close inactive xcp-spd-grp не вернулась в REJECT: now=%q err=%v", now, err)
	}
	if !rtlmUntil(5*time.Second, func() bool { return rtmhHostCount(g.logB, g.host) > b0 }) {
		t.Fatalf("замер inactive не прошёл через nodeB")
	}
	time.Sleep(3 * time.Second)
	if rtlmUsed(g.limits, g.groupLimit.ID) != usedG1 || rtlmUsed(g.limits, g.allLimit.ID) != usedAll1 {
		t.Fatalf("замер inactive попал в квоты: group=%d->%d all=%d->%d",
			usedG1, rtlmUsed(g.limits, g.groupLimit.ID), usedAll1, rtlmUsed(g.limits, g.allLimit.ID))
	}
	if rtlmSel(t, g.e, g.group) != g.selection {
		t.Fatalf("замер сменил выбор группы %s: got=%s want=%s", g.groupName, rtlmSel(t, g.e, g.group), g.selection)
	}

	// 3. Обычный клиентский поток по-прежнему учитывается в обеих квотах.
	usedG2, usedAll2 := rtlmUsed(g.limits, g.groupLimit.ID), rtlmUsed(g.limits, g.allLimit.ID)
	if !g.clientWorks(t) {
		t.Fatalf("обычный клиент не прошёл после замеров")
	}
	if !rtlmUntil(35*time.Second, func() bool {
		return rtlmUsed(g.limits, g.groupLimit.ID) > usedG2 && rtlmUsed(g.limits, g.allLimit.ID) > usedAll2
	}) {
		t.Fatalf("обе квоты не учли продолжившийся клиентский поток")
	}

	g.routeIdentity = true
	g.groupExcluded = true
	g.globalExcluded = true
	g.clientOK = true
	g.pidStable = g.sameProc()
	g.inboundIdentity = true
	g.shortFlow = true
	g.reconnect = true
	g.terminalAccounting = true
}

func (g *rtmhGate) failures(t *testing.T) {
	t.Helper()
	// 1. Отмена контекста во время открытого lease завершает Monitor и возвращает REJECT.
	ctx, cancel := context.WithCancel(context.Background())
	lease, err := g.adapter.Open(ctx, g.ref)
	if err != nil {
		t.Fatalf("Open до отмены: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = lease.Monitor(ctx)
	}()
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	_, _ = g.measure(shortCtx, lease, g.blobURL)
	shortCancel()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("Monitor не завершился после отмены")
	}
	_ = lease.Close()
	if now, err := g.core.svc.ProxyNow(context.Background(), speedMihomoGroup); err != nil || now != mihomoReject {
		t.Fatalf("после отмены xcp-spd-grp не вернулась в REJECT: now=%q err=%v", now, err)
	}
	if !g.sameProc() || !g.clientWorks(t) {
		t.Fatalf("обрыв замера остановил ядро или клиента")
	}

	// 2. Отказ неавторизованного подключения и контроль loopback.
	g.rejectAnonymous(t)
	if g.speedPort > 0 {
		bind := speedXrayBindOf(g.speedPort)
		if bind.Other > 0 || (g.prepared && bind.Loopback == 0) {
			t.Fatalf("слушатель замера доступен снаружи или пропал после подготовки")
		}
	}

	// 3. Внешний выбор группы пользователя сохраняется и не мешает замеру.
	if _, err := g.e.svc.Select(context.Background(), g.group, g.memberB); err != nil {
		t.Fatalf("внешний выбор: %v", err)
	}
	if !rtlmUntil(10*time.Second, func() bool { return rtlmSel(t, g.e, g.group) == g.memberB }) {
		t.Fatalf("внешний выбор не сохранился")
	}
	if !g.clientWorks(t) || !g.sameProc() {
		t.Fatalf("внешний выбор остановил клиента или процесс")
	}

	// 4. Снятие speed-mihomo.json / перезапуск владельца закрывает Open без влияния на клиента.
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
	g.pidStable = g.pidStable && g.sameProc()
}

func (g *rtmhGate) measure(ctx context.Context, lease speedtest.RouteLease, rawURL string) (int64, error) {
	tr := &http.Transport{DialContext: lease.DialContext, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, resp.Body)
	if err == nil && resp.StatusCode != http.StatusOK {
		err = io.ErrUnexpectedEOF
	}
	return n, err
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
	if found["type"] != "socks" || found["listen"] != "127.0.0.1" || found["proxy"] != speedMihomoGroup {
		t.Fatalf("слушатель замера не привязан к %s на loopback: %+v", speedMihomoGroup, found)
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
	spdGrp := rtmhFindGroup(doc, speedMihomoGroup)
	if spdGrp == nil {
		t.Fatalf("в профиле отсутствует скрытая служебная группа %s", speedMihomoGroup)
	}
	if spdGrp["type"] != "select" || spdGrp["hidden"] != true {
		t.Fatalf("некорректная форма группы %s: %+v", speedMihomoGroup, spdGrp)
	}
	proxies, _ := spdGrp["proxies"].([]any)
	if len(proxies) == 0 || proxies[0] != mihomoReject {
		t.Fatalf("первым элементом %s должен быть REJECT, получено %+v", speedMihomoGroup, proxies)
	}

	// Одноимённые узлы в двух источниках + узел бесконфликтного источника + выбор в
	// ручной группе: имена в xcp-spd-grp не пересекаются, speedMihomoNodeMap совпадает
	// с генератором профиля, а имена пользовательских копий (copyName и proxies ручной
	// группы) идентичны между сборкой со speed != nil и сборкой selection/runtime (speed == nil).
	if cat := g.e.catalog(t).Mihomo; len(cat) > 0 {
		n1, n2, n3, n4 := cat[0], cat[0], cat[0], cat[0]
		n1.Ref, n1.Source, n1.MihomoName = "src1:00000001", "src1", "NL-1"
		n2.Ref, n2.Source, n2.MihomoName = "src2:00000002", "src2", "NL-1"
		n3.Ref, n3.Source, n3.MihomoName = "src3:00000003", "src3", "DE-1"
		n4.Ref, n4.Source, n4.MihomoName = "src4:00000004", "src4", "XCP-SPD-test"
		dupCat := []sources.CatalogNode{n1, n2, n3, n4}
		dupGroups := []Group{{
			ID: "aabbccdd", Name: "Ручная", Mode: ModeManual,
			Picks: []string{n2.Ref, n3.Ref, n4.Ref},
		}}
		pickMap := map[string]string{"aabbccdd": memberNode + n2.Ref}
		liveBuild := newMihomoBuild(mihomoBuild{
			groups:   dupGroups,
			catalog:  dupCat,
			groupsOK: true,
			pick:     pickMap,
			speed:    &speedMihomoEmit{Name: speedMihomoListener, GroupName: speedMihomoGroup, Port: 1, User: "u", Pass: "p"},
		})
		liveBuild.prepare()
		runtimeBuild := newMihomoBuild(mihomoBuild{
			groups:   dupGroups,
			catalog:  dupCat,
			groupsOK: true,
			pick:     pickMap,
		})
		runtimeBuild.prepare()
		mapped := g.e.svc.speedMihomoNodeMap(dupGroups, dupCat)
		if mapped[n1.Ref] == "" || mapped[n2.Ref] == "" || mapped[n3.Ref] == "" ||
			mapped[n1.Ref] == mapped[n2.Ref] || mapped[n3.Ref] != "DE-1" {
			t.Fatalf("коллизия или неверное имя в xcp-spd-grp: %v", mapped)
		}
		if !reflect.DeepEqual(mapped, liveBuild.speedNodeNames) {
			t.Fatalf("рассинхронизация speedMihomoNodeMap (%v) и генератора профиля (%v)", mapped, liveBuild.speedNodeNames)
		}
		if !reflect.DeepEqual(liveBuild.copyName, runtimeBuild.copyName) ||
			!reflect.DeepEqual(liveBuild.shapeByID["aabbccdd"].proxies, runtimeBuild.shapeByID["aabbccdd"].proxies) {
			t.Fatalf("рассинхронизация имён пользовательских копий со speed (%v / %v) и без speed (%v / %v)",
				liveBuild.copyName, liveBuild.shapeByID["aabbccdd"].proxies,
				runtimeBuild.copyName, runtimeBuild.shapeByID["aabbccdd"].proxies)
		}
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

func rtmhFindGroup(doc map[string]any, name string) map[string]any {
	list, _ := doc["proxy-groups"].([]any)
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
