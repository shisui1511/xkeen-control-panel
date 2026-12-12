//go:build router

// router-area: routing

package routing

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// Физический gate кандидата Xray. Процесс ядра изолированный: рабочее ядро
// стенда не переключается. Подготовка пути включается только закрытым флагом
// этого испытания. Обычная служба флаг не ставит, поэтому пользовательский
// каталог остаётся недоступным. Неполученные обязательные наблюдения — провал,
// а не пропуск. Безопасный отказ до передачи — verdict=unavailable и approval=false.

func TestRouterSpeedtestXrayGate(t *testing.T) {
	routertest.Tier(t, routertest.Full, "внесение сбоя: потеря API, внешний выбор узла, перезапуск процесса и обрыв потока")
	routertest.OneCore(t, "запускает изолированный процесс Xray, не зависит от активного ядра стенда", "TestRouterSpeedtestMihomoGate")
	rtNeedBins(t, rtXrayBin)

	ctx := context.Background()
	target, targetHits := rtlmTarget(t)
	u, err := url.Parse(target.URL)
	if err != nil {
		t.Fatal(err)
	}
	blobURL := target.URL + rtlmBlobPath
	proxyA, hitsA := rtxaConnectProxy(t, u.Host)
	proxyB, hitsB := rtxaConnectProxy(t, u.Host)
	version := rtxaRun(t, "version")
	apiPort := rtFreePort(t)
	var apiOverride atomic.Int64
	apiOverride.Store(int64(apiPort))
	core := rtNewMihomoCore(t)
	e := rtNewEnv(t, rtWithMihomoCore(core), rtWithDeps(func(d *Deps) {
		d.XrayAPIPort = func() int { return int(apiOverride.Load()) }
		d.XrayBin = func() string { return rtXrayBin }
		d.KernelVersion = func(string) string { return version }
	}))
	e.svc.enableSpeedXrayFixture()
	e.writeUserProfile(t)
	e.addMyRaw(t, proxyA+"#rtsp-a", proxyB+"#rtsp-b")
	nodeA := rtsNode(t, e.catalog(t).Xray, "rtsp-a")
	nodeB := rtsNode(t, e.catalog(t).Xray, "rtsp-b")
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

	gate := &rtxspGate{
		e: e, group: g.ID, ref: nodeA.Ref, other: nodeB.Ref, memberA: memberA, memberB: memberB,
		blobURL: blobURL, host: u.Host, hitsA: hitsA, hitsB: hitsB, targetHits: targetHits,
		adapter: e.svc.xraySpeedAdapter(), version: version, api: &apiOverride,
	}
	if !rtlmUntil(15*time.Second, func() bool {
		st, err := e.svc.readSpeedXrayState()
		return err == nil && st.Ref == nodeA.Ref && st.Port > 0
	}) {
		gate.refused = true
		gate.reason = e.svc.currentRefusal()
		if gate.reason == "" {
			gate.reason = speedtest.ReasonMeasurementPathMissing
		}
	} else if st, err := e.svc.readSpeedXrayState(); err == nil {
		gate.speedPort = st.Port
		gate.generation = st.Generation
	}

	dir := rtxaCopyDir(t, e.xrayDir())
	gate.clientPort = rtFreePort(t)
	rtxspWriteClient(t, dir, gate.clientPort, GroupTag(g.ID))
	rtxsPreflight(t, dir)
	gate.proc = rtStartProc(t, rtXrayBin, []string{"run", "-confdir", dir}, utils.XrayAssetEnv(os.Environ(), ""), gate.clientPort)
	gate.pid = gate.proc.cmd.Process.Pid
	if !gate.refused {
		if !rtlmUntil(10*time.Second, func() bool {
			bind := speedXrayBindOf(gate.speedPort)
			return bind.Loopback > 0 && bind.Other == 0
		}) {
			t.Fatalf("подготовленный слушатель не открылся только на loopback")
		}
	}

	var kernel atomic.Value
	kernel.Store(configlayer.KernelXray)
	gate.limits, _ = rtlmWiring(t, e, &kernel)
	gate.grpc = services.NewXrayGRPCService(net.JoinHostPort("127.0.0.1", strconv.Itoa(apiPort)))
	gate.grpc.Start()
	t.Cleanup(gate.grpc.Stop)
	gate.limits.SetXrayCounters(gate.grpc)
	gate.groupLimit = rtlmSave(t, gate.limits, services.TrafficLimit{
		Name: "rtsp группа", TargetType: services.LimitTargetGroup, TargetID: g.ID,
		LimitBytes: rtlmBigLimit, Action: services.LimitActionNotify,
	})
	gate.allLimit = rtlmSave(t, gate.limits, services.TrafficLimit{
		Name: "rtsp общий", TargetType: services.LimitTargetAll,
		LimitBytes: rtlmBigLimit, Action: services.LimitActionNotify,
	})
	if n, err := rtlmFetch(gate.clientPort, blobURL, 5*time.Second); err != nil || n != rtlmBlobSize {
		t.Fatalf("подготовка: независимый клиент не прошёл: %v байт=%d", err, n)
	}
	gate.selection = rtlmSel(t, e, g.ID)

	t.Run("route_quota", func(t *testing.T) { gate.routeQuota(t) })
	t.Run("failures_recovery", func(t *testing.T) { gate.failures(t) })
	verdict, approval := "approved", "true"
	if gate.refused {
		verdict, approval = "unavailable", "false"
	}
	if t.Failed() {
		verdict, approval = "fail", "false"
	}
	t.Logf("FACT adapter=xray core=xray version=%s shape=manual_node PID_stable=%s route_identity=%s group_quota_excluded=%s global_quota_excluded=%s client_control=%s cleanup=%s verdict=%s approval=%s reason=%s",
		rtxspToken(version), rtxYesNo(gate.pidStable), rtxYesNo(gate.routeIdentity), rtxYesNo(gate.groupExcluded),
		rtxYesNo(gate.globalExcluded), rtxYesNo(gate.clientOK), rtxYesNo(gate.cleanupOK), verdict, approval, gate.reason)
}

type rtxspGate struct {
	e              *rtEnv
	group          string
	ref            string
	other          string
	memberA        string
	memberB        string
	blobURL        string
	host           string
	hitsA          *atomic.Int64
	hitsB          *atomic.Int64
	targetHits     *atomic.Int64
	adapter        speedtest.Adapter
	version        string
	clientPort     int
	speedPort      int
	generation     string
	pid            int
	selection      string
	proc           *rtProc
	limits         *services.LimitsService
	grpc           *services.XrayGRPCService
	groupLimit     services.TrafficLimit
	allLimit       services.TrafficLimit
	refused        bool
	reason         string
	pidStable      bool
	routeIdentity  bool
	groupExcluded  bool
	globalExcluded bool
	clientOK       bool
	cleanupOK      bool
	api            *atomic.Int64
}

func (g *rtxspGate) routeQuota(t *testing.T) {
	t.Helper()
	if g.refused {
		g.safeRefusal(t, "route_quota")
		return
	}
	ctx := context.Background()
	ev, av, err := g.adapter.Inspect(ctx, g.ref)
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	wantAvail := speedXrayPolicyCompatible(g.version, g.e.svc.d.GOARCH)
	if av.Available != wantAvail {
		t.Fatalf("каталоговая доступность=%v не совпала с политикой допуска=%v", av.Available, wantAvail)
	}
	if !ev.QuotaExcluded || ev.PID != g.pid || ev.StartTime == "" || ev.Ref != g.ref || ev.Route != speedXrayOutboundTag {
		g.failClosed(t, "inspect_incomplete")
		return
	}
	if ev.Generation != g.generation {
		t.Fatalf("поколение Inspect не совпало с подготовленным")
	}
	g.routeIdentity = g.sameOutbound(t)
	if !g.routeIdentity {
		t.Fatalf("клон не эквивалентен исходящему выбранного узла")
	}
	targets, err := g.e.svc.TrafficTargets()
	if err != nil {
		t.Fatalf("цели учёта: %v", err)
	}
	if speedXrayTargetsContain(targets, speedXrayOutboundTag) || speedXrayTargetsContain(targets, speedXrayInboundTag) {
		t.Fatalf("теги пути попали в квоты")
	}
	g.groupExcluded = true
	g.globalExcluded = true

	if !g.waitUsed(t, 0, 0) {
		t.Fatalf("базовая линия группы не снята по кумулятивным счётчикам")
	}
	before := rtxsCounters(t, g.grpc)
	usedG, usedAll := rtlmUsed(g.limits, g.groupLimit.ID), rtlmUsed(g.limits, g.allLimit.ID)
	g.transfer(t, true, true)
	g.observe(t, "оба потока", before, usedG, usedAll, true, true)

	before = rtxsCounters(t, g.grpc)
	usedG, usedAll = rtlmUsed(g.limits, g.groupLimit.ID), rtlmUsed(g.limits, g.allLimit.ID)
	g.transfer(t, false, true)
	g.observe(t, "только замер", before, usedG, usedAll, false, true)

	before = rtxsCounters(t, g.grpc)
	usedG, usedAll = rtlmUsed(g.limits, g.groupLimit.ID), rtlmUsed(g.limits, g.allLimit.ID)
	g.transfer(t, true, false)
	g.observe(t, "только клиент", before, usedG, usedAll, true, false)
	g.pidStable = g.sameProc()
	g.clientOK = g.clientWorks(t)
	if !g.pidStable || rtlmSel(t, g.e, g.group) != g.selection {
		t.Fatalf("замер изменил процесс или выбор")
	}
}

func (g *rtxspGate) failures(t *testing.T) {
	t.Helper()
	if g.refused {
		g.safeRefusal(t, "failures_recovery")
		return
	}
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
	_, _ = g.measure(shortCtx, lease, g.blobURL+"?slow=1")
	shortCancel()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("Monitor не завершился после отмены")
	}
	_ = lease.Close()
	if !g.sameProc() || !g.clientWorks(t) {
		t.Fatalf("обрыв замера остановил ядро или клиента")
	}

	a0, d0 := g.hitsA.Load(), g.targetHits.Load()
	g.reject(t, "", "")
	g.reject(t, "nope", "nope")
	if g.hitsA.Load() != a0 || g.targetHits.Load() != d0 {
		t.Fatalf("неавторизованный доступ передал трафик")
	}
	if bind := speedXrayBindOf(g.speedPort); bind.Other > 0 || bind.Loopback == 0 {
		t.Fatalf("слушатель замера доступен снаружи или пропал")
	}

	closed := rtFreePort(t)
	apiWas := g.speedAPI()
	g.setAPI(int64(closed))
	if _, err := g.adapter.Open(context.Background(), g.ref); err == nil {
		t.Fatalf("при недоступном API замер открылся")
	}
	if !g.clientWorks(t) || !g.sameProc() {
		t.Fatalf("потеря API замера задела клиента или процесс")
	}
	g.setAPI(apiWas)
	if _, err := g.adapter.Open(context.Background(), g.ref); err != nil {
		t.Fatalf("после восстановления API путь не открылся: %v", err)
	}

	if _, err := g.e.svc.Select(context.Background(), g.group, g.memberB); err != nil {
		t.Fatalf("внешний выбор: %v", err)
	}
	if rtlmSel(t, g.e, g.group) != g.memberB {
		t.Fatalf("внешний выбор не сохранился")
	}
	if _, err := g.adapter.Open(context.Background(), g.ref); err == nil {
		t.Fatalf("после смены узла прежний путь ещё открывается")
	}
	if !g.sameProc() {
		t.Fatalf("внешний выбор перезапустил ядро из-за замера")
	}
	if !g.clientWorks(t) {
		t.Fatalf("клиент не продолжился после внешнего выбора")
	}

	g.e.svc.deleteSpeedXrayState()
	g.e.svc.speedMu.Lock()
	g.e.svc.speedOwner = ""
	g.e.svc.speedMu.Unlock()
	if _, err := g.adapter.Open(context.Background(), g.ref); err == nil {
		t.Fatalf("после перезапуска панели старый путь ещё открывается")
	}
	if !g.sameProc() || !g.clientWorks(t) {
		t.Fatalf("перезапуск панели снял ядро или клиента")
	}

	g.cleanupOK = g.sameProc() && g.clientWorks(t)
	g.pidStable = g.pidStable && g.sameProc()
	usedG, usedAll := rtlmUsed(g.limits, g.groupLimit.ID), rtlmUsed(g.limits, g.allLimit.ID)
	if !g.clientWorks(t) || !g.waitUsed(t, usedG, usedAll) {
		t.Fatalf("после cleanup учёт клиента не продолжился")
	}
	g.groupExcluded = g.groupExcluded && !speedXrayTargetsContain(mustTargets(t, g.e), speedXrayOutboundTag)
	g.globalExcluded = g.globalExcluded && g.groupExcluded
}

func (g *rtxspGate) safeRefusal(t *testing.T, step string) {
	t.Helper()
	a0, b0, d0 := g.hitsA.Load(), g.hitsB.Load(), g.targetHits.Load()
	if _, err := g.adapter.Open(context.Background(), g.ref); err == nil {
		t.Fatalf("%s: отказ адаптера открыл передачу", step)
	}
	if g.hitsA.Load() != a0 || g.hitsB.Load() != b0 || g.targetHits.Load() != d0 {
		t.Fatalf("%s: отказ адаптера передал трафик", step)
	}
	if !g.clientWorks(t) || !g.sameProc() || rtlmSel(t, g.e, g.group) != g.selection {
		t.Fatalf("%s: безопасный отказ изменил клиента, процесс или выбор", step)
	}
	usedG, usedAll := rtlmUsed(g.limits, g.groupLimit.ID), rtlmUsed(g.limits, g.allLimit.ID)
	if !g.waitUsed(t, usedG, usedAll) {
		t.Fatalf("%s: учёт клиента не продолжился при отказе пути", step)
	}
	g.clientOK = true
	g.pidStable = true
	g.cleanupOK = true
	g.routeIdentity = false
	g.groupExcluded = true
	g.globalExcluded = true
	t.Logf("verdict=unavailable approval=false reason=%s step=%s", g.reason, step)
}

func (g *rtxspGate) failClosed(t *testing.T, reason string) {
	t.Helper()
	g.refused = true
	g.reason = reason
	g.safeRefusal(t, reason)
}

func (g *rtxspGate) transfer(t *testing.T, client, measure bool) {
	t.Helper()
	var lease speedtest.RouteLease
	if measure {
		var err error
		lease, err = g.adapter.Open(context.Background(), g.ref)
		if err != nil {
			t.Fatalf("Open замера: %v", err)
		}
		defer lease.Close()
	}
	var wg sync.WaitGroup
	if client {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = rtlmFetch(g.clientPort, g.blobURL, 8*time.Second)
		}()
	}
	if measure {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = g.measure(context.Background(), lease, g.blobURL)
		}()
	}
	wg.Wait()
}

func (g *rtxspGate) observe(t *testing.T, step string, before map[string]int64, usedG, usedAll int64, wantClient, wantMeasure bool) {
	t.Helper()
	groupTag := GroupTag(g.group)
	// Два цикла опроса по 10 с. Доказательство — дельты кумулятивных счётчиков,
	// а не равенство пауз: клиентский тег и квоты отдельно от тега клона.
	time.Sleep(20 * time.Second)
	last := rtxsCounters(t, g.grpc)
	clientDelta := last[groupTag] - before[groupTag]
	measureDelta := last[speedXrayOutboundTag] - before[speedXrayOutboundTag]
	usedGDelta := rtlmUsed(g.limits, g.groupLimit.ID) - usedG
	usedAllDelta := rtlmUsed(g.limits, g.allLimit.ID) - usedAll
	if wantClient && (clientDelta <= 0 || usedGDelta <= 0 || usedAllDelta <= 0) {
		t.Fatalf("%s: обычный поток не учтён: тег %d, группа %d, общий %d", step, clientDelta, usedGDelta, usedAllDelta)
	}
	if !wantClient && (clientDelta > 0 || usedGDelta > 0 || usedAllDelta > 0) {
		t.Fatalf("%s: измерительные байты попали в учёт: тег %d, группа %d, общий %d", step, clientDelta, usedGDelta, usedAllDelta)
	}
	if wantMeasure && measureDelta <= 0 {
		t.Fatalf("%s: отдельный счётчик замера не вырос", step)
	}
	if !wantMeasure && measureDelta > 0 {
		t.Fatalf("%s: клиентский поток попал в тег замера", step)
	}
}

func (g *rtxspGate) waitUsed(t *testing.T, floorG, floorAll int64) bool {
	t.Helper()
	return rtlmTraffic(35*time.Second, func() {
		_, _ = rtlmFetch(g.clientPort, g.blobURL, 5*time.Second)
	}, func() bool {
		return rtlmUsed(g.limits, g.groupLimit.ID) > floorG && rtlmUsed(g.limits, g.allLimit.ID) > floorAll
	})
}

func (g *rtxspGate) measure(ctx context.Context, lease speedtest.RouteLease, rawURL string) (int64, error) {
	tr := &http.Transport{DialContext: lease.DialContext, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 8 * time.Second}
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

func (g *rtxspGate) clientWorks(t *testing.T) bool {
	t.Helper()
	n, err := rtlmFetch(g.clientPort, g.blobURL, 5*time.Second)
	return err == nil && n == rtlmBlobSize
}

func (g *rtxspGate) sameProc() bool {
	return g.proc.alive() && g.proc.cmd.Process.Pid == g.pid
}

func (g *rtxspGate) sameOutbound(t *testing.T) bool {
	t.Helper()
	doc := g.e.xrayDoc(t, xrayGroupsFile)
	obs := rtxOutbounds(t, doc)
	clone := obs[speedXrayOutboundTag]
	active := obs[GroupTag(g.group)]
	if clone == nil || active == nil {
		return false
	}
	left, err1 := speedXrayCanonical(clone)
	right, err2 := speedXrayCanonical(active)
	return err1 == nil && err2 == nil && left == right
}

func (g *rtxspGate) reject(t *testing.T, user, pass string) {
	t.Helper()
	var auth *proxy.Auth
	if user != "" || pass != "" {
		auth = &proxy.Auth{User: user, Password: pass}
	}
	dialer, err := proxy.SOCKS5("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(g.speedPort)), auth, proxy.Direct)
	if err != nil {
		return
	}
	cd, ok := dialer.(proxy.ContextDialer)
	if !ok {
		t.Fatalf("набор socks без контекста")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := cd.DialContext(ctx, "tcp", g.host)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("слушатель принял соединение без верных учётных данных")
	}
}

func (g *rtxspGate) speedAPI() int64 { return int64(g.e.svc.xrayAPIPort()) }

func (g *rtxspGate) setAPI(port int64) { g.api.Store(port) }

func rtxspWriteClient(t *testing.T, dir string, port int, groupTag string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, xrayRoutingFile))
	if err != nil {
		t.Fatalf("routing панели: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("routing панели не JSON: %v", err)
	}
	routing := rtxRouting(t, doc)
	copied := make(map[string]any, len(routing))
	for k, v := range routing {
		copied[k] = v
	}
	rules, _ := routing["rules"].([]any)
	copied["rules"] = append([]any{map[string]any{
		"type": "field", "inboundTag": []string{"rt-spd-client"}, "outboundTag": groupTag,
	}}, rules...)
	extra := map[string]any{
		"inbounds": []any{map[string]any{
			"tag": "rt-spd-client", "listen": "127.0.0.1", "port": port, "protocol": "socks",
			"settings": map[string]any{"auth": "noauth", "udp": false},
		}},
		"routing": copied,
		"policy": map[string]any{"system": map[string]any{
			"statsOutboundUplink": true, "statsOutboundDownlink": true,
		}},
	}
	body, err := json.Marshal(extra)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "99_zz_rt_speed.json"), body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func rtxspToken(s string) string {
	s = strings.TrimSpace(strings.SplitN(strings.TrimSpace(s), "\n", 2)[0])
	if len(s) > 80 {
		s = s[:80]
	}
	return strconv.Quote(s)
}

func mustTargets(t *testing.T, e *rtEnv) services.TrafficTargets {
	t.Helper()
	targets, err := e.svc.TrafficTargets()
	if err != nil {
		t.Fatalf("цели учёта: %v", err)
	}
	return targets
}
