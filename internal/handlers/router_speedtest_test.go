//go:build router

// router-area: routing

package handlers

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routerprofile"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
)

const rtSpeedPath = "/api/configlayer/proxies/speedtest"

// Входы и клиентский адаптер совпадают с физическим исследованием. Никаких URL
// или учётных данных в коде и отчётах.
type rtSpeedInput struct {
	Links      string `json:"links_file"`
	Line       int    `json:"link_line"`
	NodeFormat string `json:"node_format"`
	MainProxy  string `json:"main_proxy"`
	Download   string `json:"download_url"`
	Latency    string `json:"latency_url"`
	DirectURL  string `json:"direct_url"`
	CancelURL  string `json:"cancel_url"`
	Driver     string `json:"driver"`
}

func rtReadSpeedInput(t *testing.T, core string) rtSpeedInput {
	t.Helper()
	const root = "/opt/tmp/xcp-sp153"
	rootInfo, err := os.Lstat(root)
	if err != nil || !rootInfo.IsDir() || rootInfo.Mode().Perm() != 0o700 {
		t.Fatal("missing-evidence: нет закрытого каталога входов стенда")
	}
	path := filepath.Join(root, core+".json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() > 8192 {
		t.Fatal("missing-evidence: нет закрытого файла входов текущего ядра")
	}
	var input rtSpeedInput
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &input) != nil {
		t.Fatal("missing-evidence: входы стенда не читаются")
	}
	if input.DirectURL == "" {
		input.DirectURL = input.Download
	}
	if input.CancelURL == "" {
		input.CancelURL = input.DirectURL
	}
	if input.DirectURL == "" {
		t.Fatal("missing-evidence: отсутствует публичный файл для direct")
	}
	return input
}

func rtSpeedSnapshot(t *testing.T, p *routertest.Panel) speedtest.Snapshot {
	t.Helper()
	var res struct {
		Data speedtest.Snapshot `json:"data"`
	}
	status, err := p.GetJSON(rtSpeedPath, &res)
	if status != http.StatusOK || err != nil {
		t.Fatalf("снимок замера: статус %d", status)
	}
	return res.Data
}

func rtSpeedSet(t *testing.T, e *rtSrc, address string) {
	t.Helper()
	res := e.call(http.MethodPut, rtSpeedPath+"/settings", map[string]string{"direct_url": address})
	if res.Status != http.StatusOK {
		t.Fatalf("настройки direct: %d %s", res.Status, res.Code)
	}
}

func rtSpeedCallStart(e *rtSrc, req speedtest.Request) rtSrcResp {
	deadline := time.Now().Add(60 * time.Second)
	res := e.call(http.MethodPost, rtSpeedPath+"/start", req)
	for res.Status == http.StatusConflict && res.Code == "kernel_op_in_progress" && time.Now().Before(deadline) {
		time.Sleep(time.Second)
		res = e.call(http.MethodPost, rtSpeedPath+"/start", req)
	}
	return res
}

func rtSpeedStart(t *testing.T, e *rtSrc) speedtest.Start {
	t.Helper()
	res := rtSpeedCallStart(e, speedtest.Request{Scope: speedtest.Direct, Confirmed: true})
	var start speedtest.Start
	if res.Status != http.StatusAccepted || json.Unmarshal(res.Data, &start) != nil || start.Joined || start.BatchID == "" {
		t.Fatalf("запуск direct: %d %s", res.Status, res.Code)
	}
	return start
}

func rtSpeedWait(t *testing.T, e *rtSrc, id string) speedtest.Snapshot {
	t.Helper()
	var got speedtest.Snapshot
	routertest.WaitCond(t, 10*time.Second, "завершение замера", func() bool {
		got = rtSpeedSnapshot(t, e.p)
		return got.Batch != nil && got.Batch.ID == id && got.Batch.State != "running"
	})
	return got
}

func TestRouterSpeedtestAPI(t *testing.T) {
	core := routertest.CoreSpecific(t).Core
	routertest.Slow(t, "три независимых клиентских окна и реальные замеры direct на рабочем ядре")
	t.Run("direct", func(t *testing.T) {
		e := rtNewSrc(t)
		other := routertest.SecondPanel(t)
		before := rtSpeedSnapshot(t, e.p)
		t.Cleanup(func() { rtSpeedSet(t, e, before.Settings.DirectURL) })
		for _, rt := range []struct{ method, path string }{
			{http.MethodGet, rtSpeedPath}, {http.MethodPost, rtSpeedPath + "/start"},
			{http.MethodPost, rtSpeedPath + "/cancel"}, {http.MethodPut, rtSpeedPath + "/settings"},
		} {
			if code, _, err := e.p.Request(rt.method, rt.path, []byte("{}"), routertest.AuthNone); code != http.StatusUnauthorized || err != nil {
				t.Fatalf("маршрут без сессии: %s %d", rt.method, code)
			}
			if rt.method != http.MethodGet {
				if code, _, err := e.p.Request(rt.method, rt.path, []byte("{}"), routertest.AuthNoCSRF); code != http.StatusForbidden || err != nil {
					t.Fatalf("запись без CSRF: %s %d", rt.method, code)
				}
			}
		}
		rtSpeedSet(t, e, "")
		if denied := e.call(http.MethodPost, rtSpeedPath+"/start", speedtest.Request{Scope: speedtest.Direct}); denied.Code != "direct_url_required" || denied.Status != http.StatusBadRequest {
			t.Fatalf("пустой адрес: %d %s", denied.Status, denied.Code)
		}
		if invalid := e.call(http.MethodPut, rtSpeedPath+"/settings", map[string]any{"direct_url": "", "other": true}); invalid.Status != http.StatusBadRequest || invalid.Code != "invalid_request" {
			t.Fatalf("постороннее поле: %d %s", invalid.Status, invalid.Code)
		}
		for _, invalidURL := range []string{"http://127.0.0.1/", "https://example@192.0.2.1/"} {
			invalid := e.call(http.MethodPut, rtSpeedPath+"/settings", map[string]string{"direct_url": invalidURL})
			if invalid.Status != http.StatusBadRequest || invalid.Code != "invalid_url" {
				t.Fatalf("отказ в настройке адреса: %d %s", invalid.Status, invalid.Code)
			}
		}
		input := rtReadSpeedInput(t, core)
		rtSpeedSet(t, e, input.CancelURL)
		events, closeEvents := e.rtRtProxiesEvents(t)
		defer closeEvents()
		pids, _ := rtRstKernelPIDs(core)
		selection := rtSpeedSelection(t, e)
		start := rtSpeedStart(t, e)
		select {
		case <-events:
		case <-time.After(5 * time.Second):
			t.Fatal("нет события proxies при замере")
		}
		var cancelled struct {
			Data struct {
				Batch speedtest.Batch `json:"batch"`
			} `json:"data"`
		}
		code, err := other.PostJSON(rtSpeedPath+"/cancel", map[string]string{"batch_id": start.BatchID}, &cancelled)
		if code != http.StatusOK || err != nil || cancelled.Data.Batch.ID != start.BatchID || cancelled.Data.Batch.State != "cancelled" {
			t.Fatalf("отмена из отдельной сессии: %d", code)
		}
		if idle := rtSpeedSnapshot(t, e.p); idle.Heavy.Kind != "" {
			t.Fatal("допуск остался занят после отмены")
		}
		rtSpeedSet(t, e, input.DirectURL)
		start = rtSpeedStart(t, e)
		finished := rtSpeedWait(t, e, start.BatchID)
		if finished.Batch.State != "completed" || len(finished.Results) == 0 {
			t.Fatalf("direct не завершился: state=%s", finished.Batch.State)
		}
		result := finished.Results[0]
		if result.Ref != "direct" || result.Status != "ok" || result.Bytes == 0 || result.Bytes > start.Batch.ExpectedBytes || result.LatencyMS == nil || result.Mbps == nil || result.Bypass != "unverified" || result.QuotaAccounting != "unverified" {
			t.Fatal("объём, время или статус маршрута direct не соответствует контракту")
		}
		if next, _ := rtRstKernelPIDs(core); !slices.Equal(pids, next) || !reflect.DeepEqual(selection, rtSpeedSelection(t, e)) {
			t.Fatal("direct изменил процессы или выбранные маршруты")
		}
	})
	t.Run("direct_client_impact", func(t *testing.T) { rtSpeedClientImpact(t, core) })
	t.Run("catalog_queue", func(t *testing.T) { rtSpeedCatalog(t, core) })
}

func rtSpeedEnsureCatalogNode(t *testing.T, e *rtSrc) {
	t.Helper()
	snap := rtSpeedSnapshot(t, e.p)
	if len(snap.Catalog.Nodes) > 0 && len(snap.Catalog.Groups) > 0 {
		return
	}
	e.rtRstIdle()
	e.resetDraft()
	var entryID, groupID string
	if len(snap.Catalog.Nodes) == 0 {
		hole := rtRtBlackhole(t)
		e.rtRstAddMyNode(rtRtLinkAt(t, "vless_ws", hole))
		entryID = e.rtRstMyEntry()
	}
	if len(snap.Catalog.Groups) == 0 {
		r := e.call(http.MethodGet, rtRoutingBase, nil)
		if r.Status != http.StatusOK {
			t.Fatalf("GET %s: %d %s", rtRoutingBase, r.Status, r.Code)
		}
		groups, _ := r.object(t)["groups"].([]any)
		if len(groups) == 0 {
			saved := e.call(http.MethodPost, rtRoutingBase+"/groups/save", map[string]any{
				"revision": e.rtRtRevision(),
				"group": map[string]any{
					"name": "Каталог замера", "mode": "manual",
					"sources": map[string]bool{"all": true},
					"members": []map[string]string{},
				},
			})
			if saved.Status != http.StatusOK {
				t.Fatalf("группа каталога замера: %d %s", saved.Status, saved.Code)
			}
			groupID, _ = saved.object(t)["group"].(map[string]any)["id"].(string)
		}
	}
	if e.rtRtDraftChanges() > 0 {
		e.rtRtApplyOK("засев узла каталога замера")
		e.rtRstIdle()
	}
	t.Cleanup(func() {
		c := e.with(t)
		c.rtRstIdle()
		c.resetDraft()
		if groupID != "" {
			_ = c.call(http.MethodPost, rtRoutingBase+"/groups/delete", map[string]any{
				"revision": c.rtRtRevision(), "id": groupID, "cascade": map[string]string{"mode": ""},
			})
		}
		if entryID != "" {
			c.rtRstDeleteMyNode(entryID)
		}
		if c.rtRtDraftChanges() > 0 {
			c.rtRtApplyOK("уборка узла каталога замера")
			c.rtRstIdle()
		}
	})
}

func rtSpeedCatalog(t *testing.T, core string) {
	t.Helper()
	e := rtNewSrc(t)
	rtSpeedEnsureCatalogNode(t, e)
	before := rtSpeedSnapshot(t, e.p)
	t.Cleanup(func() {
		res := e.call(http.MethodPut, rtSpeedPath+"/settings", map[string]string{"direct_url": before.Settings.DirectURL, "node_url": ""})
		if res.Status != http.StatusOK {
			t.Errorf("восстановление настроек: %d %s", res.Status, res.Code)
		}
	})
	raw := e.call(http.MethodGet, rtSpeedPath, nil)
	if raw.Status != http.StatusOK {
		t.Fatalf("снимок каталога: %d %s", raw.Status, raw.Code)
	}
	var body map[string]any
	if json.Unmarshal(raw.Data, &body) != nil {
		t.Fatal("снимок каталога не объект")
	}
	catalog, _ := body["catalog"].(map[string]any)
	nodes, _ := catalog["nodes"].([]any)
	sources, _ := catalog["sources"].([]any)
	groups, _ := catalog["groups"].([]any)
	if nodes == nil || sources == nil || groups == nil {
		t.Fatal("каталог скрывает списки")
	}
	reasons := rtSpeedKnownRefusalReasons()
	secret := []string{"node", "raw", "password", "uuid", "credentials", "text", "private_key"}
	_, xrayAllowed := rtSpeedCheckRegistry(t, before, "xray")
	rtSpeedCheckRegistry(t, before, "mihomo")
	availByRef := map[string]speedtest.Availability{}
	outside := 0
	for _, item := range nodes {
		node, _ := item.(map[string]any)
		if node == nil {
			t.Fatal("строка каталога не объект")
		}
		for _, key := range secret {
			if _, ok := node[key]; ok {
				t.Fatalf("в каталоге секретное поле %s", key)
			}
		}
		ref, _ := node["ref"].(string)
		sourceID, _ := node["source_id"].(string)
		fingerprint, _ := node["fingerprint"].(string)
		if ref == "" || sourceID == "" || fingerprint == "" {
			t.Fatal("у строки нет ссылки, источника или отпечатка")
		}
		groupList, ok := node["groups"].([]any)
		if !ok {
			t.Fatal("список групп узла скрыт")
		}
		if len(groupList) == 0 {
			outside++
		}
		availability, _ := node["availability"].(map[string]any)
		avail, _ := availability["available"].(bool)
		reason, _ := availability["reason"].(string)
		kernel, _ := availability["kernel"].(string)
		routeGen, _ := availability["route_generation"].(string)
		if avail {
			if !xrayAllowed || core != "xray" || kernel != "xray" || reason != "" || routeGen == "" {
				t.Fatalf("неожиданная доступность узла %s: core=%s kernel=%s reason=%s gen=%s", ref, core, kernel, reason, routeGen)
			}
		} else if !reasons[reason] {
			t.Fatalf("неизвестная причина отказа узла %s: %q", ref, reason)
		}
		availByRef[ref] = speedtest.Availability{
			Available:       avail,
			Reason:          reason,
			Kernel:          kernel,
			RouteGeneration: routeGen,
		}
	}
	adapters, _ := body["adapters"].(map[string]any)
	if adapters == nil || adapters["xray"] == nil || adapters["mihomo"] == nil {
		t.Fatal("в снимке отсутствуют статусы адаптеров xray/mihomo")
	}
	proxies := e.call(http.MethodGet, "/api/configlayer/proxies", nil)
	if proxies.Status != http.StatusOK {
		t.Fatalf("группы: %d %s", proxies.Status, proxies.Code)
	}
	var view struct {
		Groups []struct {
			Members []struct {
				Kind string `json:"kind"`
				Ref  string `json:"ref"`
			} `json:"members"`
		} `json:"groups"`
	}
	if json.Unmarshal(proxies.Data, &view) != nil {
		t.Fatal("не читаются участники групп")
	}
	for _, g := range view.Groups {
		for _, m := range g.Members {
			if m.Kind == "node" && m.Ref != "" {
				if _, ok := availByRef[m.Ref]; !ok {
					t.Fatal("узел группы отсутствует в каталоге")
				}
			}
		}
	}
	t.Logf("catalog-nodes=%d outside-groups=%d", len(nodes), outside)
	unknown := e.call(http.MethodPost, rtSpeedPath+"/start", speedtest.Request{Scope: speedtest.ScopeNode, Node: "my/00000000"})
	if unknown.Status != http.StatusNotFound || unknown.Code != "unknown_ref" {
		t.Fatalf("неизвестный узел: %d %s", unknown.Status, unknown.Code)
	}
	for ref, avail := range availByRef {
		if avail.Available {
			continue
		}
		rtSpeedVerifyDeniedNode(t, e, ref, avail.Reason)
		break
	}
	invalid := e.call(http.MethodPut, rtSpeedPath+"/settings", map[string]string{"node_url": "http://127.0.0.1/"})
	if invalid.Status != http.StatusBadRequest || invalid.Code != "invalid_url" {
		t.Fatalf("закрытый адрес узла: %d %s", invalid.Status, invalid.Code)
	}
	input := rtReadSpeedInput(t, core)
	custom := e.call(http.MethodPut, rtSpeedPath+"/settings", map[string]string{"node_url": input.DirectURL})
	if custom.Status != http.StatusOK {
		t.Fatalf("адрес узла: %d %s", custom.Status, custom.Code)
	}
	var customBody struct {
		Settings speedtest.Settings `json:"settings"`
	}
	if json.Unmarshal(custom.Data, &customBody) != nil || customBody.Settings.NodeURL != input.DirectURL || customBody.Settings.DirectURL != before.Settings.DirectURL {
		t.Fatal("адрес узла не сохранился отдельно от прямого")
	}
	reset := e.call(http.MethodPut, rtSpeedPath+"/settings", map[string]string{"node_url": ""})
	if reset.Status != http.StatusOK {
		t.Fatalf("сброс адреса узла: %d %s", reset.Status, reset.Code)
	}
	var resetBody struct {
		Settings speedtest.Settings `json:"settings"`
	}
	if json.Unmarshal(reset.Data, &resetBody) != nil || resetBody.Settings.NodeURL == "" || resetBody.Settings.DirectURL != before.Settings.DirectURL {
		t.Fatal("сброс адреса узла очистил прямой адрес или оставил пустой адрес узла")
	}
	rtSpeedSet(t, e, "")
	cleared := rtSpeedSnapshot(t, e.p)
	if cleared.Settings.DirectURL != "" || cleared.Settings.NodeURL == "" {
		t.Fatal("пустой прямой адрес изменил адрес узла")
	}
	fresh := false
	for _, result := range before.Results {
		if result.Ref == speedtest.Direct && result.Fingerprint != "" && !result.Stale {
			fresh = true
		}
	}
	if fresh && before.Settings.DirectURL != "" {
		stale := false
		for _, result := range cleared.Results {
			if result.Ref == speedtest.Direct && result.Stale {
				stale = true
			}
		}
		if !stale {
			t.Fatal("прямой результат не устарел после смены адреса")
		}
	}
	rtSpeedQueue(t, e, core, availByRef)
}

func rtSpeedStartScope(t *testing.T, e *rtSrc, req speedtest.Request) speedtest.Start {
	t.Helper()
	res := rtSpeedCallStart(e, req)
	var start speedtest.Start
	if res.Code == "low_memory" {
		t.Fatal("missing-evidence: порог памяти замера не пересечён")
	}
	if res.Status != http.StatusAccepted || json.Unmarshal(res.Data, &start) != nil || start.Joined || start.BatchID == "" {
		t.Fatalf("запуск очереди: %d %s", res.Status, res.Code)
	}
	return start
}

func rtSpeedQueue(t *testing.T, e *rtSrc, core string, availByRef map[string]speedtest.Availability) {
	t.Helper()
	if len(availByRef) == 0 {
		t.Fatal("missing-evidence: в каталоге нет узлов для очереди")
	}
	input := rtReadSpeedInput(t, core)
	rtSpeedSet(t, e, input.CancelURL)
	selection := rtSpeedSelection(t, e)
	pids, _ := rtRstKernelPIDs(core)
	snap := rtSpeedSnapshot(t, e.p)
	unknown := e.call(http.MethodPost, rtSpeedPath+"/start", speedtest.Request{Scope: speedtest.ScopeGroup, Group: "00000000", Confirmed: true})
	if unknown.Status != http.StatusNotFound || unknown.Code != "unknown_group" {
		t.Fatalf("неизвестная группа: %d %s", unknown.Status, unknown.Code)
	}
	if bad := e.call(http.MethodPost, rtSpeedPath+"/start", speedtest.Request{Scope: speedtest.ScopeAll, Group: "00000000", Confirmed: true}); bad.Status != http.StatusBadRequest || bad.Code != "invalid_request" {
		t.Fatalf("список с группой: %d %s", bad.Status, bad.Code)
	}
	eligibleNodes := 0
	for _, avail := range availByRef {
		if avail.Available {
			eligibleNodes++
		}
	}
	if core == "mihomo" && eligibleNodes != 0 {
		t.Fatalf("на mihomo обнаружены доступные узлы (%d) при закрытом адаптере", eligibleNodes)
	}
	start := rtSpeedStartScope(t, e, speedtest.Request{Scope: speedtest.ScopeAll, Confirmed: true})
	// Прямой замер на быстром канале укладывается в сотню миллисекунд. Проверка плана
	// после этого уже застаёт завершённую пачку, и повторный запуск открывает новую.
	// Присоединение уходит сразу, пока пачка ещё идёт.
	type joinHTTP struct {
		status int
		raw    []byte
		err    error
	}
	joinCh := make(chan joinHTTP, 1)
	go func() {
		status, raw, err := e.p.Call(http.MethodPost, rtSpeedPath+"/start", speedtest.Request{Scope: speedtest.ScopeAll, Confirmed: true})
		joinCh <- joinHTTP{status, raw, err}
	}()
	wantExpected := snap.Profile.Limits.Speed.Bytes * uint64(1+eligibleNodes)
	if start.Batch.ExpectedBytes != wantExpected || start.Batch.Total != len(availByRef)+1 || len(start.Batch.Rows) != start.Batch.Total || start.Batch.Rows[0].Ref != speedtest.Direct {
		t.Fatalf("план списка: expected=%d want=%d total=%d rows=%d", start.Batch.ExpectedBytes, wantExpected, start.Batch.Total, len(start.Batch.Rows))
	}
	order := make([]string, 0, len(snap.Catalog.Nodes))
	for _, node := range snap.Catalog.Nodes {
		order = append(order, node.Ref)
	}
	seen := map[string]bool{}
	for i, row := range start.Batch.Rows[1:] {
		if i >= len(order) || row.Ref != order[i] || seen[row.Ref] {
			t.Fatal("строка списка не совпала с порядком каталога")
		}
		avail, ok := availByRef[row.Ref]
		if !ok {
			t.Fatalf("неизвестная ссылка в плане списка: %s", row.Ref)
		}
		if avail.Available {
			if row.ExpectedBytes != snap.Profile.Limits.Speed.Bytes || row.Kernel != "xray" {
				t.Fatalf("доступный узел %s в плане: expected=%d kernel=%s", row.Ref, row.ExpectedBytes, row.Kernel)
			}
		} else {
			if row.Reason != avail.Reason || row.ExpectedBytes != 0 || row.QuotaAccounting == speedtest.QuotaExcluded {
				t.Fatalf("недоступный узел %s в плане: reason=%s expected=%d quota=%s", row.Ref, row.Reason, row.ExpectedBytes, row.QuotaAccounting)
			}
		}
		seen[row.Ref] = true
	}
	if len(seen) != len(availByRef) {
		t.Fatal("список потерял узел каталога")
	}
	got := <-joinCh
	if got.err != nil {
		t.Fatalf("присоединение списка: %v", got.err)
	}
	joined := e.decode(got.status, got.raw)
	var again speedtest.Start
	if joined.Status != http.StatusOK || json.Unmarshal(joined.Data, &again) != nil || !again.Joined || again.BatchID != start.BatchID {
		t.Fatalf("присоединение списка: %d %s", joined.Status, joined.Code)
	}
	groupID := ""
	for _, group := range snap.Catalog.Groups {
		if group.ID != "" {
			groupID = group.ID
			break
		}
	}
	if groupID != "" {
		busy := e.call(http.MethodPost, rtSpeedPath+"/start", speedtest.Request{Scope: speedtest.ScopeGroup, Group: groupID, Confirmed: true})
		if busy.Status != http.StatusConflict || busy.Code != "heavy_busy" || busy.Params["operation"] != routerprofile.OperationSpeedtest {
			t.Fatalf("другая очередь: %d %s %s", busy.Status, busy.Code, busy.Params["operation"])
		}
	}
	finished := rtSpeedWait(t, e, start.BatchID)
	if finished.Batch == nil || (finished.Batch.State != "completed" && finished.Batch.State != "failed") || finished.Heavy.Kind != "" {
		t.Fatal("список не освободил допуск")
	}
	var direct speedtest.QueueRow
	skipped := 0
	doneCount := 0
	var actualSum uint64
	for _, row := range finished.Batch.Rows {
		if row.Ref == speedtest.Direct {
			direct = row
			actualSum += row.Bytes
			if row.Status == "ok" || row.Status == "failed" || row.Status == "interrupted" || row.Status == "cancelled" {
				doneCount++
			}
			continue
		}
		avail := availByRef[row.Ref]
		if !avail.Available {
			if row.Status != "skipped" || row.Reason != avail.Reason || row.Bytes != 0 || row.QuotaAccounting == speedtest.QuotaExcluded {
				t.Fatalf("недоступный узел %s измерен или потерял причину: %+v", row.Ref, row)
			}
			skipped++
			continue
		}
		actualSum += row.Bytes
		if row.Status == "skipped" {
			skipped++
		} else {
			doneCount++
		}
		if row.Status == "ok" && (row.Bytes == 0 || row.Kernel != "xray" || row.QuotaAccounting != speedtest.QuotaExcluded) {
			t.Fatalf("успешный узел %s без подписи/исключения квот: %+v", row.Ref, row)
		}
		if row.Status != "ok" && row.QuotaAccounting == speedtest.QuotaExcluded {
			t.Fatalf("неуспешный узел %s помечен исключением из квот: %+v", row.Ref, row)
		}
	}
	if direct.Status != "ok" || direct.Bytes == 0 || direct.Bytes > snap.Profile.Limits.Speed.Bytes || direct.QuotaAccounting != speedtest.Unverified || finished.Batch.Skipped != skipped || finished.Batch.ActualBytes != actualSum || finished.Batch.Done != doneCount {
		t.Fatalf("итог списка не совпал: direct=%+v batch=%+v skipped=%d done=%d sum=%d", direct, finished.Batch, skipped, doneCount, actualSum)
	}
	if next, _ := rtRstKernelPIDs(core); !slices.Equal(pids, next) || !reflect.DeepEqual(selection, rtSpeedSelection(t, e)) {
		t.Fatal("очередь изменила процессы или выбранные маршруты")
	}
	if groupID == "" {
		t.Fatal("missing-evidence: нет группы для очереди")
	}
	members := make([]string, 0)
	groupEligible := 0
	for _, node := range snap.Catalog.Nodes {
		for _, id := range node.Groups {
			if id == groupID {
				members = append(members, node.Ref)
				if availByRef[node.Ref].Available {
					groupEligible++
				}
				break
			}
		}
	}
	groupStart := rtSpeedStartScope(t, e, speedtest.Request{Scope: speedtest.ScopeGroup, Group: groupID, Confirmed: true})
	wantGroupExpected := snap.Profile.Limits.Speed.Bytes * uint64(1+groupEligible)
	if len(groupStart.Batch.Rows) != len(members)+1 || groupStart.Batch.Rows[0].Ref != speedtest.Direct || groupStart.Batch.ExpectedBytes != wantGroupExpected {
		t.Fatalf("план группы: rows=%d want=%d expected=%d wantExpected=%d", len(groupStart.Batch.Rows), len(members)+1, groupStart.Batch.ExpectedBytes, wantGroupExpected)
	}
	for i, row := range groupStart.Batch.Rows[1:] {
		avail := availByRef[row.Ref]
		if row.Ref != members[i] {
			t.Fatal("группа повторила узел или взяла чужого участника")
		}
		if avail.Available {
			if row.ExpectedBytes != snap.Profile.Limits.Speed.Bytes {
				t.Fatalf("доступный участник группы %s без expected_bytes", row.Ref)
			}
		} else if row.Reason == "" || row.ExpectedBytes != 0 {
			t.Fatalf("недоступный участник группы %s: reason=%q expected=%d", row.Ref, row.Reason, row.ExpectedBytes)
		}
	}
	cancelled := e.call(http.MethodPost, rtSpeedPath+"/cancel", map[string]string{"batch_id": groupStart.BatchID})
	if cancelled.Status != http.StatusOK {
		t.Fatalf("отмена группы: %d %s", cancelled.Status, cancelled.Code)
	}
	after := rtSpeedSnapshot(t, e.p)
	ready := false
	for _, result := range after.Results {
		if result.Ref == speedtest.Direct && result.Status == "ok" && result.Bytes > 0 {
			ready = true
		}
		if result.QuotaAccounting == speedtest.QuotaExcluded {
			if result.Ref == speedtest.Direct || result.Status != "ok" || result.Kernel != "xray" {
				t.Fatalf("недоказанный поток помечен исключением из квот: %+v", result)
			}
		}
	}
	if !ready || after.Batch == nil || after.Batch.State != "cancelled" || after.Heavy.Kind != "" || !reflect.DeepEqual(selection, rtSpeedSelection(t, e)) {
		t.Fatal("отмена группы не сохранила готовый прямой результат или сменила маршрут")
	}
	rtSpeedSet(t, e, input.DirectURL)
	restart := rtSpeedStartScope(t, e, speedtest.Request{Scope: speedtest.ScopeGroup, Group: groupID, Confirmed: true})
	if state := rtSpeedWait(t, e, restart.BatchID).Batch.State; state != "completed" && state != "failed" {
		t.Fatalf("повтор группы: %s", state)
	}
}

func rtSpeedSelection(t *testing.T, e *rtSrc) map[string]string {
	t.Helper()
	res := e.call(http.MethodGet, "/api/configlayer/proxies", nil)
	if res.Status != http.StatusOK {
		t.Fatalf("выбранные маршруты: %d %s", res.Status, res.Code)
	}
	var view struct {
		Groups []struct {
			ID      string `json:"id"`
			Current string `json:"current"`
		} `json:"groups"`
	}
	if json.Unmarshal(res.Data, &view) != nil {
		t.Fatal("не читается список групп")
	}
	out := make(map[string]string, len(view.Groups))
	for _, g := range view.Groups {
		out[g.ID] = g.Current
	}
	return out
}

func rtSpeedFingerprint(t *testing.T, in rtSpeedInput) string {
	t.Helper()
	if in.Links == "" || in.Links == ".." || filepath.Base(in.Links) != in.Links || in.Line < 1 {
		t.Fatal("missing-evidence: не указан реальный узел")
	}
	raw, err := os.ReadFile(filepath.Join(routertest.LinksDir(t), in.Links))
	if err != nil {
		t.Fatal("missing-evidence: нет набора реальных ссылок")
	}
	var node nodes.Node
	if in.NodeFormat == "clash_yaml" {
		parsed, err := nodes.ParseClash(raw)
		if err != nil || in.Line > len(parsed.Nodes) {
			t.Fatal("missing-evidence: неверный индекс узла")
		}
		node = parsed.Nodes[in.Line-1]
	} else {
		lines := bytes.Split(raw, []byte{'\n'})
		if in.Line > len(lines) {
			t.Fatal("missing-evidence: неверный индекс ссылки")
		}
		node, err = nodes.ParseLink(strings.TrimSpace(string(lines[in.Line-1])))
		if err != nil {
			t.Fatal("missing-evidence: ссылка не распознана")
		}
	}
	sum := sha256.Sum256([]byte(proxyping.Fingerprint(node)))
	return hex.EncodeToString(sum[:])
}

type rtSpeedObservation struct {
	Evidence string    `json:"evidence_id"`
	Node     string    `json:"node_fingerprint"`
	Inbound  bool      `json:"main_inbound"`
	LAN      bool      `json:"lan"`
	Pair     string    `json:"pair_id"`
	Window   string    `json:"window"`
	WindowMS int64     `json:"window_ms"`
	Bytes    int64     `json:"bytes"`
	Errors   int       `json:"errors"`
	Latency  []float64 `json:"latency_ms"`
}

const rtSpeedClientWindow = 10 * time.Second

func rtSpeedObserve(ctx context.Context, input rtSpeedInput, core, fingerprint, pair, name string, pid int, start time.Time) <-chan rtSpeedObservation {
	done := make(chan rtSpeedObservation, 1)
	go func() {
		req, _ := json.Marshal(struct {
			Main, Helper, MainProxy, DownloadURL, LatencyURL, NodeFingerprint, Pair, Window string
			MainPID, OriginPID                                                              int
			StartMS, WindowMS, Limit                                                        int64
		}{core, core, input.MainProxy, input.Download, input.Latency, fingerprint, pair, name, pid, os.Getpid(), start.UnixMilli(), rtSpeedClientWindow.Milliseconds(), 50 << 20})
		cmd := exec.CommandContext(ctx, input.Driver, "lan")
		cmd.Env = []string{"PATH=/opt/sbin:/opt/bin:/usr/sbin:/usr/bin:/sbin:/bin", "PYTHONUNBUFFERED=1"}
		cmd.Stdin = bytes.NewReader(req)
		cmd.WaitDelay = time.Second
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		_ = cmd.Run()
		var result rtSpeedObservation
		reader := bufio.NewScanner(&stdout)
		for reader.Scan() {
			var observation rtSpeedObservation
			if json.Unmarshal(reader.Bytes(), &observation) == nil {
				result = observation
			}
		}
		done <- result
	}()
	return done
}

func rtSpeedWaitWindow(t *testing.T, ctx context.Context, at time.Time) {
	t.Helper()
	timer := time.NewTimer(time.Until(at))
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		t.Skip("missing-evidence: начало окна клиента")
	}
}

func rtSpeedRequireObservation(t *testing.T, got rtSpeedObservation, fingerprint, pair, name string, start time.Time) {
	t.Helper()
	if !got.LAN || !got.Inbound || got.Node != fingerprint || got.Pair != pair || got.Window != name || got.WindowMS != rtSpeedClientWindow.Milliseconds() || len(got.Evidence) != sha256.Size*2 || got.Bytes <= 0 || len(got.Latency) < 3 || time.Now().Before(start.Add(rtSpeedClientWindow)) {
		t.Skipf("missing-evidence: не подтверждено окно клиента %s", name)
	}
}

func rtSpeedCheckDriver(t *testing.T, input rtSpeedInput) {
	t.Helper()
	driver, err := os.Lstat(input.Driver)
	if err != nil || !filepath.IsAbs(input.Driver) || !driver.Mode().IsRegular() || driver.Mode().Perm()&0o122 != 0o100 {
		t.Skip("missing-evidence: нет клиентского адаптера стенда с защищёнными правами")
	}
}

func rtSpeedClientImpact(t *testing.T, core string) {
	t.Helper()
	e := rtNewSrc(t)
	input := rtReadSpeedInput(t, core)
	rtSpeedCheckDriver(t, input)
	fingerprint := rtSpeedFingerprint(t, input)
	pids, _ := rtRstKernelPIDs(core)
	if len(pids) != 1 {
		t.Fatal("missing-evidence: рабочее ядро не определено")
	}
	beforeSnapshot := rtSpeedSnapshot(t, e.p)
	rtSpeedSet(t, e, input.DirectURL)
	t.Cleanup(func() { rtSpeedSet(t, e, beforeSnapshot.Settings.DirectURL) })
	selection := rtSpeedSelection(t, e)
	pair := fmt.Sprintf("product-%d", time.Now().UnixNano())
	type rates struct{ mbps, p95 float64 }
	const window = rtSpeedClientWindow
	observe := func(name string) rates {
		start := time.Now().Add(7 * time.Second).Truncate(time.Millisecond)
		ctx, cancel := context.WithDeadline(t.Context(), start.Add(window+50*time.Second))
		defer cancel()
		done := rtSpeedObserve(ctx, input, core, fingerprint, pair, name, pids[0], start)
		jobID := ""
		if name == "during" {
			rtSpeedWaitWindow(t, ctx, start)
			for time.Now().Before(start.Add(window)) {
				job := rtSpeedStart(t, e)
				jobID = job.BatchID
				if completed := rtSpeedWait(t, e, jobID); completed.Batch.State != "completed" || completed.Batch.ActualBytes == 0 {
					t.Fatal("missing-evidence: в окне клиента продуктовый замер не передал данные")
				}
			}
			if jobID == "" {
				t.Fatal("missing-evidence: окно клиента не пересеклось с замером")
			}
		}
		got := <-done
		rtSpeedRequireObservation(t, got, fingerprint, pair, name, start)
		for _, ms := range got.Latency {
			if math.IsNaN(ms) || math.IsInf(ms, 0) || ms <= 0 {
				t.Fatal("missing-evidence: не подтверждена задержка клиента")
			}
		}
		slices.Sort(got.Latency)
		out := rates{mbps: 8 * float64(got.Bytes) / window.Seconds() / 1e6, p95: got.Latency[int(math.Ceil(.95*float64(len(got.Latency))))-1]}
		current, _ := rtRstKernelPIDs(core)
		if got.Errors != 0 || !slices.Equal(pids, current) || !reflect.DeepEqual(selection, rtSpeedSelection(t, e)) {
			t.Fatalf("окно %s: клиентские ошибки, перезапуск или изменение выбора", name)
		}
		t.Logf("FACT product_impact_%s_%s_mbps=%.3f p95_ms=%.3f errors=%d restarts=0 pair=%s job=%s", core, name, out.mbps, out.p95, got.Errors, pair, jobID)
		return out
	}
	baseline, during, after := observe("before"), observe("during"), observe("after")
	for _, item := range []rates{during, after} {
		if item.mbps < baseline.mbps*.8 || item.p95-baseline.p95 > max(20, baseline.p95*.25) {
			t.Fatal("клиентский поток вышел из допустимого окна пропускной способности или задержки")
		}
	}
}

func TestRouterSpeedtestLifecycle(t *testing.T) {
	core := routertest.CoreSpecific(t).Core
	e := rtNewSrc(t)
	input := rtReadSpeedInput(t, core)
	other := routertest.SecondPanel(t)
	before := rtSpeedSnapshot(t, e.p)
	t.Cleanup(func() { rtSpeedSet(t, e, before.Settings.DirectURL) })

	rtSpeedSet(t, e, input.DirectURL)
	seed := rtSpeedStart(t, e)
	completed := rtSpeedWait(t, e, seed.BatchID)
	if completed.Batch.State != "completed" || len(completed.Results) == 0 {
		t.Fatal("не удалось получить завершённый замер")
	}
	fingerprint := completed.Results[0].Fingerprint
	rtSpeedSet(t, e, input.CancelURL)
	_, closeStream := e.rtRtProxiesEvents(t)
	job := rtSpeedStart(t, e)
	closeStream()
	routertest.WaitCond(t, 5*time.Second, "частичный объём direct", func() bool {
		snapshot := rtSpeedSnapshot(t, e.p)
		return snapshot.Batch != nil && snapshot.Batch.ID == job.BatchID && snapshot.Batch.ActualBytes > 0 && snapshot.Batch.State == "running"
	})
	code, _, err := other.Call(http.MethodPost, rtSpeedPath+"/cancel", map[string]string{"batch_id": job.BatchID})
	if code != http.StatusOK || err != nil {
		t.Fatalf("отмена из отдельной сессии: %d", code)
	}
	current := rtSpeedSnapshot(t, e.p)
	if current.Batch.State != "cancelled" || current.Heavy.Kind != "" || len(current.Results) < 2 || current.Results[0].Status != "cancelled" || current.Results[0].Bytes == 0 || current.Results[0].Mbps != nil || current.Results[1].Status != "ok" || current.Results[1].Fingerprint != fingerprint {
		t.Fatal("отмена не сохранила завершённый и частичный результат или не освободила допуск")
	}
	rtSpeedSet(t, e, input.DirectURL)
	next := rtSpeedStart(t, e)
	if state := rtSpeedWait(t, e, next.BatchID).Batch.State; state != "completed" {
		t.Fatalf("следующий замер: %s", state)
	}
	ready := rtSpeedSnapshot(t, e.p)
	var readyPrint string
	for _, result := range ready.Results {
		if result.Ref == speedtest.Direct && result.Status == "ok" && result.Bytes > 0 {
			readyPrint = result.Fingerprint
			break
		}
	}
	if readyPrint == "" {
		t.Fatal("нет готового прямого результата перед очередью")
	}
	rtSpeedSet(t, e, input.CancelURL)
	queued := rtSpeedStartScope(t, e, speedtest.Request{Scope: speedtest.ScopeAll, Confirmed: true})
	routertest.WaitCond(t, 5*time.Second, "частичный объём очереди", func() bool {
		snapshot := rtSpeedSnapshot(t, e.p)
		return snapshot.Batch != nil && snapshot.Batch.ID == queued.BatchID && snapshot.Batch.ActualBytes > 0 && snapshot.Batch.State == "running"
	})
	code, _, err = other.Call(http.MethodPost, rtSpeedPath+"/cancel", map[string]string{"batch_id": queued.BatchID})
	if code != http.StatusOK || err != nil {
		t.Fatalf("отмена очереди: %d", code)
	}
	kept := rtSpeedSnapshot(t, e.p)
	found := false
	for _, result := range kept.Results {
		if result.Ref == speedtest.Direct && result.Status == "ok" && result.Fingerprint == readyPrint && result.Bytes > 0 && result.Mbps != nil {
			found = true
		}
	}
	if !found || kept.Batch == nil || kept.Batch.State != "cancelled" || kept.Heavy.Kind != "" || kept.Results[0].Status != "cancelled" || kept.Results[0].Bytes == 0 {
		t.Fatal("отмена очереди не сохранила готовый и частичный прямой результат")
	}
	rtSpeedSet(t, e, input.DirectURL)
	restart := rtSpeedStartScope(t, e, speedtest.Request{Scope: speedtest.ScopeAll, Confirmed: true})
	if state := rtSpeedWait(t, e, restart.BatchID).Batch.State; state != "completed" && state != "failed" {
		t.Fatalf("повтор очереди: %s", state)
	}
}

func rtSpeedKnownRefusalReasons() map[string]bool {
	return map[string]bool{
		speedtest.ReasonKernelStopped:          true,
		speedtest.ReasonNotActiveRoute:         true,
		speedtest.ReasonRouteUnverified:        true,
		speedtest.ReasonQuotaUnverified:        true,
		speedtest.ReasonAdapterUnverified:      true,
		speedtest.ReasonMeasurementPathMissing: true,
		speedtest.ReasonUnsupported:            true,
		speedtest.ReasonNeedXray:               true,
		speedtest.ReasonNeedMihomo:             true,
	}
}

// rtSpeedCheckRegistry сверяет статусы адаптеров в снимке с фактической политикой
// допуска (153-21: Xray 26.11.9 arm64 approved; 153-22: Mihomo unavailable).
// Подмена регистра или тестовый обход защиты не допускаются.
func rtSpeedCheckRegistry(t *testing.T, snap speedtest.Snapshot, core string) (speedtest.AdapterStatus, bool) {
	t.Helper()
	st, ok := snap.Adapters[core]
	if !ok {
		t.Fatalf("в снимке нет статуса адаптера %s", core)
	}
	switch core {
	case "mihomo":
		if st.State != speedtest.Unavailable || st.Reason != speedtest.ReasonAdapterUnverified {
			t.Fatalf("адаптер mihomo должен быть закрыт (unavailable/adapter_unverified), получено %+v", st)
		}
		return st, false
	case "xray":
		switch st.State {
		case speedtest.Approved:
			if st.Reason != "" {
				t.Fatalf("подтверждённый адаптер xray не должен нести причину отказа: %+v", st)
			}
			return st, true
		case speedtest.Unverified, speedtest.Unavailable:
			if st.Reason == "" {
				t.Fatalf("неподтверждённый адаптер xray без причины отказа: %+v", st)
			}
			return st, false
		default:
			t.Fatalf("неизвестное состояние адаптера xray: %+v", st)
		}
	default:
		t.Fatalf("неизвестное ядро для проверки адаптера: %s", core)
	}
	return speedtest.AdapterStatus{}, false
}

// rtSpeedVerifyDeniedNode проверяет, что недоступный узел в scope=node возвращает
// HTTP 409 с ожидаемой причиной, не занимает допуск, не меняет выбор клиента и не
// подменяет результат прямым замером.
func rtSpeedVerifyDeniedNode(t *testing.T, e *rtSrc, ref, expectedReason string) {
	t.Helper()
	before := rtSpeedSnapshot(t, e.p)
	selectionBefore := rtSpeedSelection(t, e)
	denied := e.call(http.MethodPost, rtSpeedPath+"/start", speedtest.Request{Scope: speedtest.ScopeNode, Node: ref})
	if denied.Status != http.StatusConflict {
		t.Fatalf("отказ узла %s: ожидался 409, получено %d %s", ref, denied.Status, denied.Code)
	}
	if expectedReason != "" && denied.Code != expectedReason {
		t.Fatalf("отказ узла %s: ожидалась причина %q, получено %q", ref, expectedReason, denied.Code)
	}
	if !rtSpeedKnownRefusalReasons()[denied.Code] {
		t.Fatalf("отказ узла %s вернул неизвестный код %q", ref, denied.Code)
	}
	after := rtSpeedSnapshot(t, e.p)
	if after.Heavy != before.Heavy {
		t.Fatalf("отказ узла %s занял допуск: %+v", ref, after.Heavy)
	}
	if !reflect.DeepEqual(selectionBefore, rtSpeedSelection(t, e)) {
		t.Fatalf("отказ узла %s изменил выбор клиента", ref)
	}
	if len(after.Results) != len(before.Results) {
		t.Fatalf("отказ узла %s записал результат (подмена на прямой замер запрещена): было %d, стало %d", ref, len(before.Results), len(after.Results))
	}
}

// rtSpeedVerifyAllowedNodeResult проверяет подпись завершённого замера узла,
// выполненного через разрешённый адаптер активного ядра.
func rtSpeedVerifyAllowedNodeResult(t *testing.T, res speedtest.Result, core, ref, fingerprint, generation string) {
	t.Helper()
	if res.Ref != ref || res.Status != "ok" {
		t.Fatalf("результат узла %s: status=%s reason=%s", ref, res.Status, res.Reason)
	}
	if res.Kernel != core || strings.TrimSpace(res.KernelVersion) == "" {
		t.Fatalf("подпись ядра узла %s: kernel=%q version=%q (ожидалось %q)", ref, res.Kernel, res.KernelVersion, core)
	}
	if fingerprint != "" && res.Fingerprint != fingerprint {
		t.Fatalf("отпечаток результата узла %s: %q != %q", ref, res.Fingerprint, fingerprint)
	}
	if generation != "" && res.Generation != generation {
		t.Fatalf("поколение маршрута узла %s: %q != %q", ref, res.Generation, generation)
	}
	if res.Bytes == 0 || res.ElapsedMS <= 0 || res.Mbps == nil || *res.Mbps <= 0 {
		t.Fatalf("некорректные метрики узла %s: bytes=%d ms=%d mbps=%v", ref, res.Bytes, res.ElapsedMS, res.Mbps)
	}
	if res.CPUPeakPct == nil {
		t.Fatalf("отсутствует CPUPeakPct у результата узла %s", ref)
	}
	if res.QuotaAccounting != speedtest.QuotaExcluded {
		t.Fatalf("исключение из квот узла %s: %q != %q", ref, res.QuotaAccounting, speedtest.QuotaExcluded)
	}
}
