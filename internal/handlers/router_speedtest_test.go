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
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/shisui1511/xkeen-control-panel/internal/config"
	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routerprofile"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
	"github.com/shisui1511/xkeen-control-panel/internal/xrayapi"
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
	return rtSpeedWaitTimeout(t, e, id, 10*time.Second)
}

func rtSpeedWaitTimeout(t *testing.T, e *rtSrc, id string, limit time.Duration) speedtest.Snapshot {
	t.Helper()
	var got speedtest.Snapshot
	routertest.WaitCond(t, limit, "завершение замера", func() bool {
		got = rtSpeedSnapshot(t, e.p)
		return got.Batch != nil && got.Batch.ID == id && got.Batch.State != "running"
	})
	return got
}

func TestRouterSpeedtestAPI(t *testing.T) {
	core := routertest.OneCore(t, "настройки, прямой замер, отмена и лимиты API speedtest не зависят от активного ядра; активный путь узлов обоих ядер покрывает TestRouterSpeedtestActiveCoreAPI", "TestRouterSpeedtestActiveCoreAPI").Core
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
	_, mihomoAllowed := rtSpeedCheckRegistry(t, before, "mihomo")
	allowedByKernel := map[string]bool{"xray": xrayAllowed, "mihomo": mihomoAllowed}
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
			if !allowedByKernel[kernel] || core != kernel || reason != "" || routeGen == "" {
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
			if row.ExpectedBytes != snap.Profile.Limits.Speed.Bytes || row.Kernel != core {
				t.Fatalf("доступный узел %s в плане: expected=%d kernel=%s want=%s", row.Ref, row.ExpectedBytes, row.Kernel, core)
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
	finished := rtSpeedWaitTimeout(t, e, start.BatchID, 90*time.Second)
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
		if row.Status == "ok" && (row.Bytes == 0 || row.Kernel != core || row.QuotaAccounting != speedtest.QuotaExcluded) {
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
			if result.Ref == speedtest.Direct || result.Status != "ok" || result.Kernel != core {
				t.Fatalf("недоказанный поток помечен исключением из квот: %+v", result)
			}
		}
	}
	if !ready || after.Batch == nil || after.Batch.State != "cancelled" || after.Heavy.Kind != "" || !reflect.DeepEqual(selection, rtSpeedSelection(t, e)) {
		t.Fatal("отмена группы не сохранила готовый прямой результат или сменила маршрут")
	}
	rtSpeedSet(t, e, input.DirectURL)
	restart := rtSpeedStartScope(t, e, speedtest.Request{Scope: speedtest.ScopeGroup, Group: groupID, Confirmed: true})
	if state := rtSpeedWaitTimeout(t, e, restart.BatchID, 90*time.Second).Batch.State; state != "completed" && state != "failed" {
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

func rtSpeedHasExternalDriver(input rtSpeedInput) bool {
	if input.Driver == "" || !filepath.IsAbs(input.Driver) {
		return false
	}
	driver, err := os.Lstat(input.Driver)
	return err == nil && driver.Mode().IsRegular() && driver.Mode().Perm()&0o122 == 0o100
}

func rtSpeedCheckDriver(t *testing.T, input rtSpeedInput) {
	t.Helper()
	if !rtSpeedHasExternalDriver(input) {
		t.Skip("missing-evidence: нет клиентского адаптера стенда с защищёнными правами")
	}
}

// rtSpeedStartLocalSource поднимает локальный HTTP-источник потока прямо на
// роутере (без внешнего скрипта) для самодостаточного замера влияния direct на
// клиентский поток через реальный локальный прокси-вход активного ядра.
func rtSpeedStartLocalSource(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("локальный HTTP-источник клиента: %v", err)
	}
	chunk := bytes.Repeat([]byte("XCP-CLIENT-IMPACT-FLOW-0123456789"), 256) // ~8.4 КБ
	const blobTotal = 256 << 10
	mux := http.NewServeMux()
	mux.HandleFunc("/ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/blob", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(blobTotal))
		w.WriteHeader(http.StatusOK)
		rem := blobTotal
		for rem > 0 {
			n := min(len(chunk), rem)
			if _, err := w.Write(chunk[:n]); err != nil {
				return
			}
			rem -= n
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
	})
	return "http://" + ln.Addr().String()
}

// rtSpeedDiscoverLocalProxy подбирает локальный прокси-вход без пароля у
// активного ядра роутера из настроек стенда или из конфигурации ядра через API панели.
func rtSpeedDiscoverLocalProxy(t *testing.T, e *rtSrc, core string, input rtSpeedInput) string {
	t.Helper()
	if input.MainProxy != "" {
		return input.MainProxy
	}
	switch core {
	case "mihomo":
		mView := e.rtCoresView("mihomo")
		if mainSec := rtCoresSection(mView, "main"); mainSec != nil {
			if val, ok := mainSec["value"].(map[string]any); ok {
				for _, pair := range []struct{ key, scheme string }{
					{"mixed-port", "http"},
					{"port", "http"},
					{"socks-port", "socks5"},
				} {
					if p := rtCoresLiveInt(val[pair.key]); p > 0 {
						return fmt.Sprintf("%s://127.0.0.1:%d", pair.scheme, p)
					}
				}
			}
		}
		if inbSec := rtCoresSection(mView, "inbounds"); inbSec != nil {
			if val, ok := inbSec["value"].(map[string]any); ok {
				listeners, _ := val["listeners"].([]any)
				for _, it := range listeners {
					m, _ := it.(map[string]any)
					if m == nil {
						continue
					}
					if name, _ := m["name"].(string); strings.HasPrefix(name, "xcp-spd") {
						continue
					}
					if users, _ := m["users"].([]any); len(users) > 0 {
						continue
					}
					p := rtCoresLiveInt(m["port"])
					listen, _ := m["listen"].(string)
					if p <= 0 || !rtSpeedMihomoLoopbackListen(listen) {
						continue
					}
					switch strings.ToLower(fmt.Sprint(m["type"])) {
					case "socks":
						return fmt.Sprintf("socks5://127.0.0.1:%d", p)
					case "http", "mixed":
						return fmt.Sprintf("http://127.0.0.1:%d", p)
					}
				}
			}
		}
	case "xray":
		if inbSec := rtCoresSection(e.rtCoresView("xray"), "inbounds"); inbSec != nil {
			if rows, ok := inbSec["value"].([]any); ok {
				for _, it := range rows {
					m, _ := it.(map[string]any)
					if m == nil {
						continue
					}
					if tag, _ := m["tag"].(string); strings.HasPrefix(tag, "xcp-spd") {
						continue
					}
					if settings, _ := m["settings"].(map[string]any); settings != nil {
						if auth, _ := settings["auth"].(string); auth != "" && !strings.EqualFold(auth, "noauth") {
							continue
						}
					}
					proto, _ := m["protocol"].(string)
					p := rtCoresLiveInt(m["port"])
					if p <= 0 {
						continue
					}
					switch strings.ToLower(proto) {
					case "socks":
						return fmt.Sprintf("socks5://127.0.0.1:%d", p)
					case "http":
						return fmt.Sprintf("http://127.0.0.1:%d", p)
					}
				}
			}
		}
	}
	return ""
}

type rtSpeedLocalWindow struct {
	Bytes   int64
	Errors  int
	Latency []float64
	Elapsed time.Duration
}

// rtSpeedObserveLocal гоняет дозированный клиентский поток и замеры RTT через
// реальный локальный прокси-вход активного ядра роутера в окне duration.
func rtSpeedObserveLocal(ctx context.Context, proxyAddr, blobURL, pingURL string, duration time.Duration) <-chan rtSpeedLocalWindow {
	done := make(chan rtSpeedLocalWindow, 1)
	go func() {
		started := time.Now()
		deadline := started.Add(duration)
		var out rtSpeedLocalWindow
		lastPing := time.Time{}
		for time.Now().Before(deadline) && ctx.Err() == nil {
			n, _, err := rtSpeedFetchViaProxyOnce(proxyAddr, blobURL, 256<<10, 5*time.Second)
			if err != nil || n == 0 {
				out.Errors++
			} else {
				out.Bytes += n
			}
			if lastPing.IsZero() || time.Since(lastPing) >= 250*time.Millisecond {
				_, rtt, perr := rtSpeedFetchViaProxyOnce(proxyAddr, pingURL, 4<<10, 3*time.Second)
				if perr != nil {
					out.Errors++
				} else if ms := float64(rtt.Microseconds()) / 1000.0; ms > 0 {
					out.Latency = append(out.Latency, ms)
				}
				lastPing = time.Now()
			}
			// Дозируем клиентский поток, чтобы измерять конкуренцию с direct без
			// насыщения 100% CPU на одном loopback-потоке.
			timer := time.NewTimer(40 * time.Millisecond)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
			}
		}
		out.Elapsed = time.Since(started)
		done <- out
	}()
	return done
}

func rtSpeedClientImpact(t *testing.T, core string) {
	t.Helper()
	e := rtNewSrc(t)
	input := rtReadSpeedInput(t, core)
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

	if rtSpeedHasExternalDriver(input) {
		fingerprint := rtSpeedFingerprint(t, input)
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
			t.Logf("FACT product_impact_%s_%s_mbps=%.3f p95_ms=%.3f errors=%d restarts=0 pair=%s job=%s mode=external_driver", core, name, out.mbps, out.p95, got.Errors, pair, jobID)
			return out
		}
		baseline, during, after := observe("before"), observe("during"), observe("after")
		for _, item := range []rates{during, after} {
			if item.mbps < baseline.mbps*.8 || item.p95-baseline.p95 > max(20, baseline.p95*.25) {
				t.Fatal("клиентский поток вышел из допустимого окна пропускной способности или задержки")
			}
		}
		return
	}

	// Самодостаточный контур измерения влияния на клиентский поток на самом роутере
	// без внешнего драйвера/телефона: локальный HTTP-источник потока + реальный
	// локальный прокси-вход активного рабочего ядра роутера (если в шаблоне ядра
	// только прозрачный TPROXY/redirect — поднимается временный контрольный вход
	// rt-speed-ctrl на 127.0.0.1 с откатом в Cleanup до замера базовой линии).
	proxyAddr := rtSpeedDiscoverLocalProxy(t, e, core, input)
	if proxyAddr == "" {
		probeLn, lnErr := net.Listen("tcp", "127.0.0.1:0")
		if lnErr != nil {
			t.Fatalf("выделение loopback-порта контрольного прокси %s: %v", core, lnErr)
		}
		ctrlPort := probeLn.Addr().(*net.TCPAddr).Port
		_ = probeLn.Close()
		proxyAddr = fmt.Sprintf("socks5://127.0.0.1:%d", ctrlPort)
		ctrlInput := input
		ctrlInput.MainProxy = proxyAddr
		rtSpeedApplyReadyManualControls(t, e, core, ctrlInput)
		pids, _ = rtRstKernelPIDs(core)
		if len(pids) != 1 {
			t.Fatalf("рабочее ядро %s не поднялось с контрольным входом %s", core, proxyAddr)
		}
		selection = rtSpeedSelection(t, e)
	}
	localBase := rtSpeedStartLocalSource(t)
	blobURL := localBase + "/blob"
	pingURL := localBase + "/ping"
	// Пробный запрос через реальный локальный прокси-вход активного ядра.
	if _, _, err := rtSpeedFetchViaProxy(proxyAddr, pingURL, 4<<10, 5*time.Second); err != nil {
		// Если правила ядра не пропускают 127.0.0.1, пробуем внешний URL из входов стенда.
		blobURL = rtSpeedNodeURL(input)
		pingURL = blobURL
		if _, _, fallbackErr := rtSpeedFetchViaProxy(proxyAddr, pingURL, 16<<10, 10*time.Second); fallbackErr != nil {
			t.Fatalf("локальный прокси-вход %s активного ядра %s недоступен: local=%v fallback=%v", proxyAddr, core, err, fallbackErr)
		}
	}

	const localWindow = 6 * time.Second
	observeLocal := func(name string) rates {
		ctx, cancel := context.WithTimeout(t.Context(), localWindow+45*time.Second)
		defer cancel()
		done := rtSpeedObserveLocal(ctx, proxyAddr, blobURL, pingURL, localWindow)
		jobID := ""
		if name == "during" {
			job := rtSpeedStart(t, e)
			jobID = job.BatchID
			completed := rtSpeedWaitTimeout(t, e, jobID, 30*time.Second)
			if completed.Batch == nil || completed.Batch.State != "completed" || completed.Batch.ActualBytes == 0 {
				t.Fatalf("в окне клиента продуктовый direct-замер не передал данные: %+v", completed.Batch)
			}
		}
		got := <-done
		if got.Errors != 0 {
			t.Fatalf("окно %s: клиентские ошибки через %s: errors=%d", name, proxyAddr, got.Errors)
		}
		if got.Bytes <= 0 || len(got.Latency) < 3 {
			t.Fatalf("окно %s: недостаточно наблюдений клиента: bytes=%d samples=%d", name, got.Bytes, len(got.Latency))
		}
		for _, ms := range got.Latency {
			if math.IsNaN(ms) || math.IsInf(ms, 0) || ms <= 0 {
				t.Fatalf("окно %s: некорректная задержка клиента: %v", name, ms)
			}
		}
		slices.Sort(got.Latency)
		elapsed := got.Elapsed.Seconds()
		if elapsed <= 0 {
			elapsed = localWindow.Seconds()
		}
		out := rates{
			mbps: 8 * float64(got.Bytes) / elapsed / 1e6,
			p95:  got.Latency[int(math.Ceil(.95*float64(len(got.Latency))))-1],
		}
		current, _ := rtRstKernelPIDs(core)
		if !slices.Equal(pids, current) || !reflect.DeepEqual(selection, rtSpeedSelection(t, e)) {
			t.Fatalf("окно %s: перезапуск рабочего ядра или изменение выбора групп", name)
		}
		t.Logf("FACT product_impact_%s_%s_mbps=%.3f p95_ms=%.3f errors=%d restarts=0 pair=%s job=%s mode=local_router",
			core, name, out.mbps, out.p95, got.Errors, pair, jobID)
		return out
	}

	baseline, during, after := observeLocal("before"), observeLocal("during"), observeLocal("after")
	for _, item := range []struct {
		name string
		r    rates
	}{{"during", during}, {"after", after}} {
		if item.r.mbps < baseline.mbps*.5 || item.r.p95-baseline.p95 > max(50, baseline.p95*.5) {
			t.Fatalf("окно %s: клиентский поток вышел из допустимого окна (before=%.3fMbps/%.3fms, %s=%.3fMbps/%.3fms)",
				item.name, baseline.mbps, baseline.p95, item.name, item.r.mbps, item.r.p95)
		}
	}
}

func TestRouterSpeedtestLifecycle(t *testing.T) {
	core := routertest.OneCore(t, "валидация параметров и отказ при невалидном запросе замера скорости одинаковы для обоих ядер; оба ядра покрывает TestRouterSpeedtestActiveCoreAPI", "TestRouterSpeedtestActiveCoreAPI").Core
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

// rtSpeedCheckRegistry сверяет статусы адаптеров в снимке с политикой допуска
// обоих продуктовых active-core адаптеров (Xray >= 26.11.9, Mihomo >= 1.19.31).
// Подмена регистра или тестовый обход защиты не допускаются.
func rtSpeedCheckRegistry(t *testing.T, snap speedtest.Snapshot, core string) (speedtest.AdapterStatus, bool) {
	t.Helper()
	st, ok := snap.Adapters[core]
	if !ok {
		t.Fatalf("в снимке нет статуса адаптера %s", core)
	}
	if core != "xray" && core != "mihomo" {
		t.Fatalf("неизвестное ядро для проверки адаптера: %s", core)
	}
	switch st.State {
	case speedtest.Approved:
		if st.Reason != "" {
			t.Fatalf("подтверждённый адаптер %s не должен нести причину отказа: %+v", core, st)
		}
		return st, true
	case speedtest.Unverified, speedtest.Unavailable:
		if st.Reason == "" {
			t.Fatalf("неподтверждённый адаптер %s без причины отказа: %+v", core, st)
		}
		return st, false
	default:
		t.Fatalf("неизвестное состояние адаптера %s: %+v", core, st)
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

type rtSpeedProxyMember struct {
	Kind   string `json:"kind"`
	Member string `json:"member"`
	Ref    string `json:"ref"`
}

type rtSpeedProxyGroup struct {
	ID      string               `json:"id"`
	Mode    string               `json:"mode"`
	Current string               `json:"current"`
	Members []rtSpeedProxyMember `json:"members"`
}

type rtSpeedActiveEnv struct {
	core          string
	allowed       bool
	adapter       speedtest.AdapterStatus
	snap          speedtest.Snapshot
	groupID       string
	activeRef     string
	activeNode    speedtest.CatalogNode
	inactiveRef   string
	inactiveNode  speedtest.CatalogNode
	inactiveAvail speedtest.Availability
	deniedRef     string
	deniedAvail   speedtest.Availability
	currentMember string
	otherMember   string
}

func rtSpeedProxyGroups(t *testing.T, e *rtSrc) (string, []rtSpeedProxyGroup) {
	t.Helper()
	res := e.call(http.MethodGet, "/api/configlayer/proxies", nil)
	if res.Status != http.StatusOK {
		t.Fatalf("вид прокси: %d %s", res.Status, res.Code)
	}
	var view struct {
		State  string              `json:"state"`
		Groups []rtSpeedProxyGroup `json:"groups"`
	}
	if json.Unmarshal(res.Data, &view) != nil {
		t.Fatal("не читается вид прокси")
	}
	return view.State, view.Groups
}

func rtSpeedSetNodeURL(t *testing.T, e *rtSrc, address string) {
	t.Helper()
	res := e.call(http.MethodPut, rtSpeedPath+"/settings", map[string]string{"node_url": address})
	if res.Status != http.StatusOK {
		t.Fatalf("настройка node_url: %d %s", res.Status, res.Code)
	}
}

func rtSpeedRestoreSettings(t *testing.T, e *rtSrc, before speedtest.Settings) {
	t.Helper()
	nodeURL := before.NodeURL
	if nodeURL == speedtest.DefaultNodeURL {
		nodeURL = ""
	}
	res := e.call(http.MethodPut, rtSpeedPath+"/settings", map[string]string{
		"direct_url": before.DirectURL,
		"node_url":   nodeURL,
	})
	if res.Status != http.StatusOK {
		t.Errorf("восстановление настроек замера: %d %s", res.Status, res.Code)
	}
}

func rtSpeedSelectMember(t *testing.T, e *rtSrc, groupID, member string) {
	t.Helper()
	deadline := time.Now().Add(45 * time.Second)
	for {
		res := e.call(http.MethodPost, "/api/configlayer/routing/select", map[string]string{
			"group":  groupID,
			"member": member,
		})
		if res.Status == http.StatusOK {
			break
		}
		retryable := res.Status == http.StatusConflict && (res.Code == "select_busy" || res.Code == "apply_busy" || res.Code == "kernel_restarting" || res.Code == "kernel_op_in_progress")
		if !retryable || time.Now().After(deadline) {
			t.Fatalf("выбор узла в группе %s: %d %s", groupID, res.Status, res.Code)
		}
		time.Sleep(time.Second)
	}
	if !e.rtRtWaitSettled(groupID) {
		t.Fatalf("выбор в группе %s не установился", groupID)
	}
}

func rtSpeedNodeURL(in rtSpeedInput) string {
	if in.Download != "" {
		return in.Download
	}
	return in.DirectURL
}

func rtSpeedStandNodeText(t *testing.T, in rtSpeedInput) (string, string) {
	t.Helper()
	if in.Links == "" || in.Links == ".." || filepath.Base(in.Links) != in.Links || in.Line < 1 {
		return "", ""
	}
	raw, err := os.ReadFile(filepath.Join(routertest.LinksDir(t), in.Links))
	if err != nil {
		return "", ""
	}
	if in.NodeFormat == "clash_yaml" {
		parsed, err := nodes.ParseClash(raw)
		if err != nil || in.Line > len(parsed.Nodes) {
			return "", ""
		}
		node := parsed.Nodes[in.Line-1]
		text := strings.TrimSpace(node.Text)
		if text == "" {
			return "", ""
		}
		return text, proxyping.Fingerprint(node)
	}
	lines := bytes.Split(raw, []byte{'\n'})
	if in.Line > len(lines) {
		return "", ""
	}
	line := strings.TrimSpace(string(lines[in.Line-1]))
	if line == "" {
		return "", ""
	}
	node, err := nodes.ParseLink(line)
	if err != nil {
		return "", ""
	}
	return line, proxyping.Fingerprint(node)
}

func rtSpeedTryFingerprint(t *testing.T, in rtSpeedInput) string {
	t.Helper()
	_, fp := rtSpeedStandNodeText(t, in)
	return fp
}

func rtSpeedMyEntryIDs(t *testing.T, e *rtSrc) map[string]bool {
	t.Helper()
	r := e.call(http.MethodGet, rtSourcesBase, nil)
	if r.Status != http.StatusOK {
		t.Fatalf("GET %s: %d %s", rtSourcesBase, r.Status, r.Code)
	}
	var view struct {
		Sources []struct {
			ID    string `json:"id"`
			Nodes []struct {
				EntryID string `json:"entry_id"`
			} `json:"nodes"`
		} `json:"sources"`
	}
	if json.Unmarshal(r.Data, &view) != nil {
		t.Fatal("не читается список источников")
	}
	out := map[string]bool{}
	for _, s := range view.Sources {
		if s.ID != "my" {
			continue
		}
		for _, n := range s.Nodes {
			if n.EntryID != "" {
				out[n.EntryID] = true
			}
		}
	}
	return out
}

func rtSpeedActiveKernelFromAPI(t *testing.T, e *rtSrc) string {
	t.Helper()
	res := e.call(http.MethodGet, "/api/service/status", nil)
	if res.Status != http.StatusOK {
		t.Fatalf("статус службы: %d %s", res.Status, res.Code)
	}
	var st struct {
		ActiveKernel string `json:"active_kernel"`
	}
	if json.Unmarshal(res.Data, &st) != nil || (st.ActiveKernel != "xray" && st.ActiveKernel != "mihomo") {
		t.Fatalf("активное ядро стенда не определено: %q", st.ActiveKernel)
	}
	return st.ActiveKernel
}

func rtSpeedKernelVersion(t *testing.T, e *rtSrc, core string) string {
	t.Helper()
	res := e.call(http.MethodGet, "/api/kernels", nil)
	if res.Status != http.StatusOK {
		return ""
	}
	var list []struct {
		Name           string `json:"name"`
		CurrentVersion string `json:"current_version"`
		Version        string `json:"version"`
	}
	if json.Unmarshal(res.Data, &list) != nil {
		return ""
	}
	for _, k := range list {
		if k.Name != core {
			continue
		}
		v := strings.TrimSpace(k.CurrentVersion)
		if v == "" {
			v = strings.TrimSpace(k.Version)
		}
		if v != "" {
			return strings.TrimSpace(strings.SplitN(v, "\n", 2)[0])
		}
	}
	return ""
}

func rtSpeedFindCatalogNode(snap speedtest.Snapshot, ref string) (speedtest.CatalogNode, bool) {
	for _, n := range snap.Catalog.Nodes {
		if n.Ref == ref {
			return n, true
		}
	}
	return speedtest.CatalogNode{}, false
}

func rtSpeedParseMainProxy(addr string) (proto string, port int, ok bool) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "", 0, false
	}
	if !strings.Contains(addr, "://") {
		addr = "socks5://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil || u.Host == "" {
		return "", 0, false
	}
	_, portStr, err := net.SplitHostPort(u.Host)
	p, convErr := strconv.Atoi(portStr)
	if err != nil || convErr != nil || p <= 0 || p > 65535 {
		return "", 0, false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return "http", p, true
	case "socks5", "socks5h", "socks":
		return "socks", p, true
	default:
		return "", 0, false
	}
}

func rtSpeedXrayHasListener(rawVal any, proto string, port int) bool {
	items, _ := rawVal.([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m == nil || rtCoresLiveInt(m["port"]) != port {
			continue
		}
		p, _ := m["protocol"].(string)
		if p != proto && p != "mixed" {
			continue
		}
		listen, _ := m["listen"].(string)
		if listen == "" || listen == "0.0.0.0" || listen == "127.0.0.1" {
			return true
		}
	}
	return false
}

func rtSpeedMihomoLoopbackListen(listen string) bool {
	switch listen {
	case "", "0.0.0.0", "127.0.0.1", "*":
		return true
	default:
		return false
	}
}

func rtSpeedMihomoMainHasPort(mainSec map[string]any, proto string, port int) bool {
	if mainSec == nil {
		return false
	}
	mv, _ := mainSec["value"].(map[string]any)
	if mv == nil {
		return false
	}
	return rtCoresLiveInt(mv["mixed-port"]) == port ||
		(proto == "socks" && rtCoresLiveInt(mv["socks-port"]) == port) ||
		(proto == "http" && rtCoresLiveInt(mv["port"]) == port)
}

func rtSpeedMihomoListenerMatches(it any, proto string, port int) bool {
	m, _ := it.(map[string]any)
	if m == nil || rtCoresLiveInt(m["port"]) != port {
		return false
	}
	tp, _ := m["type"].(string)
	if tp != proto && tp != "mixed" {
		return false
	}
	listen, _ := m["listen"].(string)
	return rtSpeedMihomoLoopbackListen(listen)
}

func rtSpeedMihomoHasPort(mainSec, inbSec map[string]any, proto string, port int) bool {
	if rtSpeedMihomoMainHasPort(mainSec, proto, port) {
		return true
	}
	if inbSec == nil {
		return false
	}
	iv, _ := inbSec["value"].(map[string]any)
	listeners, _ := iv["listeners"].([]any)
	for _, it := range listeners {
		if rtSpeedMihomoListenerMatches(it, proto, port) {
			return true
		}
	}
	return false
}

func rtSpeedXraySectionReady(t *testing.T, e *rtSrc, name string) map[string]any {
	t.Helper()
	sec := rtCoresSection(e.rtCoresView("xray"), name)
	if sec == nil {
		e.resetDraft()
		t.Fatalf("в виде Xray нет секции %s", name)
	}
	if sec["owner"] == "drift" {
		if rc := e.call(http.MethodPost, rtCoresBase+"/reclaim", map[string]any{"kernel": "xray", "section": name}); rc.Status != http.StatusOK {
			e.resetDraft()
			t.Fatalf("reclaim xray %s: %d %s", name, rc.Status, rc.Code)
		}
		sec = rtCoresSection(e.rtCoresView("xray"), name)
	}
	return sec
}

func rtSpeedXrayPolicyHasStats(polSec map[string]any) bool {
	polVal, _ := polSec["value"].(map[string]any)
	sys, _ := polVal["system"].(map[string]any)
	up, _ := sys["statsOutboundUplink"].(bool)
	down, _ := sys["statsOutboundDownlink"].(bool)
	return up && down
}

func rtSpeedEnsureXrayPolicyDraft(t *testing.T, e *rtSrc) bool {
	t.Helper()
	polSec := rtSpeedXraySectionReady(t, e, "policy")
	polOwner, _ := polSec["owner"].(string)
	if polOwner == "panel" || polOwner == "pending" || rtSpeedXrayPolicyHasStats(polSec) {
		return false
	}
	if r := e.rtCoresPost("/take", map[string]any{"kernel": "xray", "sections": []string{"policy"}, "ack_comments": true}); r.Status != http.StatusOK {
		e.resetDraft()
		t.Fatalf("взятие секции policy Xray для счётчиков active-core: %d %s", r.Status, r.Code)
	}
	return true
}

func rtSpeedXrayCtrlRows(oldRows []any, proto string, port int) []any {
	newRows := make([]any, 0, len(oldRows)+1)
	for _, rawRow := range oldRows {
		if rm, _ := rawRow.(map[string]any); rm != nil && rm["tag"] == "rt-speed-ctrl" {
			continue
		}
		newRows = append(newRows, rawRow)
	}
	return append(newRows, map[string]any{
		"tag":      "rt-speed-ctrl",
		"protocol": proto,
		"listen":   "127.0.0.1",
		"port":     port,
	})
}

func rtSpeedRestoreXrayInbounds(c *rtSrc, tookInbounds bool, origForm any, origAdv string) {
	if tookInbounds {
		if rl := c.rtCoresPost("/release", map[string]any{"kernel": "xray", "section": "inbounds"}); rl.Status != http.StatusOK {
			c.t.Errorf("очистка active-core: release xray inbounds: %d %s", rl.Status, rl.Code)
		}
		return
	}
	if sv := c.rtCoresPost("/save", map[string]any{
		"kernel":   "xray",
		"section":  "inbounds",
		"form":     origForm,
		"advanced": origAdv,
	}); sv.Status != http.StatusOK {
		c.t.Errorf("очистка active-core: возврат xray inbounds: %d %s", sv.Status, sv.Code)
	}
}

func rtSpeedEnsureXrayInboundsDraft(t *testing.T, e *rtSrc, input rtSpeedInput) func(c *rtSrc) {
	t.Helper()
	proto, port, ok := rtSpeedParseMainProxy(input.MainProxy)
	if !ok {
		return func(*rtSrc) {}
	}
	inbSec := rtSpeedXraySectionReady(t, e, "inbounds")
	inbOwner, _ := inbSec["owner"].(string)
	if inbOwner != "releasing" && rtSpeedXrayHasListener(inbSec["value"], proto, port) {
		return func(*rtSrc) {}
	}
	var tookInbounds bool
	var origForm any
	var origAdv string
	if inbOwner != "panel" && inbOwner != "pending" {
		if r := e.rtCoresPost("/take", map[string]any{"kernel": "xray", "sections": []string{"inbounds"}, "ack_comments": true}); r.Status != http.StatusOK {
			e.resetDraft()
			t.Fatalf("взятие секции inbounds Xray для контрольного прокси: %d %s", r.Status, r.Code)
		}
		tookInbounds = true
		inbSec = rtCoresSection(e.rtCoresView("xray"), "inbounds")
	} else {
		origForm = inbSec["form"]
		origAdv, _ = inbSec["advanced"].(string)
	}
	oldRows, _ := inbSec["form"].([]any)
	advText, _ := inbSec["advanced"].(string)
	if sv := e.rtCoresPost("/save", map[string]any{
		"kernel":   "xray",
		"section":  "inbounds",
		"form":     rtSpeedXrayCtrlRows(oldRows, proto, port),
		"advanced": advText,
	}); sv.Status != http.StatusOK {
		e.resetDraft()
		t.Fatalf("сохранение контрольного слушателя xray: %d %s", sv.Status, sv.Code)
	}
	return func(c *rtSrc) { rtSpeedRestoreXrayInbounds(c, tookInbounds, origForm, origAdv) }
}

func rtSpeedEnsureXrayControlsDraft(t *testing.T, e *rtSrc, input rtSpeedInput) func(c *rtSrc) {
	t.Helper()
	tookPolicy := rtSpeedEnsureXrayPolicyDraft(t, e)
	restoreInbounds := rtSpeedEnsureXrayInboundsDraft(t, e, input)
	return func(c *rtSrc) {
		if tookPolicy {
			if rl := c.rtCoresPost("/release", map[string]any{"kernel": "xray", "section": "policy"}); rl.Status != http.StatusOK {
				c.t.Errorf("очистка active-core: release xray policy: %d %s", rl.Status, rl.Code)
			}
		}
		restoreInbounds(c)
	}
}

func rtSpeedMihomoCtrlForm(origForm any, proto string, port int) map[string]any {
	newForm := map[string]any{}
	var listeners []any
	if fm, ok := origForm.(map[string]any); ok {
		if tun, ok := fm["tun"]; ok {
			newForm["tun"] = tun
		}
		oldList, _ := fm["listeners"].([]any)
		for _, it := range oldList {
			if lm, _ := it.(map[string]any); lm != nil && lm["name"] == "rt-speed-ctrl" {
				continue
			}
			listeners = append(listeners, it)
		}
	}
	newForm["listeners"] = append(listeners, map[string]any{
		"name":   "rt-speed-ctrl",
		"type":   proto,
		"listen": "127.0.0.1",
		"port":   port,
	})
	return newForm
}

func rtSpeedRestoreMihomoInbounds(c *rtSrc, tookRouting bool, origForm any, origAdv string) {
	if tookRouting {
		r := c.call(http.MethodPost, "/api/configlayer/draft", map[string]any{
			"revision": c.rtRtRevision(),
			"section":  "mihomo_inbounds",
			"value":    nil,
		})
		if r.Status != http.StatusOK {
			c.t.Errorf("очистка active-core: сброс mihomo_inbounds: %d %s", r.Status, r.Code)
		}
		return
	}
	if sv := c.rtCoresPost("/save", map[string]any{
		"kernel":   "mihomo",
		"section":  "inbounds",
		"form":     origForm,
		"advanced": origAdv,
	}); sv.Status != http.StatusOK {
		c.t.Errorf("очистка active-core: возврат mihomo inbounds: %d %s", sv.Status, sv.Code)
	}
}

func rtSpeedEnsureMihomoControlsDraft(t *testing.T, e *rtSrc, input rtSpeedInput, tookRouting bool) func(c *rtSrc) {
	t.Helper()
	proto, port, ok := rtSpeedParseMainProxy(input.MainProxy)
	if !ok {
		return func(*rtSrc) {}
	}
	mView := e.rtCoresView("mihomo")
	mainSec := rtCoresSection(mView, "main")
	inbSec := rtCoresSection(mView, "inbounds")
	if inbSec == nil || rtSpeedMihomoHasPort(mainSec, inbSec, proto, port) {
		return func(*rtSrc) {}
	}
	origForm := inbSec["form"]
	origAdv, _ := inbSec["advanced"].(string)
	cs := e.rtCoresPost("/save", map[string]any{
		"kernel":   "mihomo",
		"section":  "inbounds",
		"form":     rtSpeedMihomoCtrlForm(origForm, proto, port),
		"advanced": origAdv,
	})
	if cs.Status != http.StatusOK {
		e.resetDraft()
		t.Fatalf("сохранение контрольного socks-слушателя mihomo: %d %s", cs.Status, cs.Code)
	}
	return func(c *rtSrc) { rtSpeedRestoreMihomoInbounds(c, tookRouting, origForm, origAdv) }
}

func rtSpeedEnsureCoreControlsDraft(t *testing.T, e *rtSrc, core string, input rtSpeedInput, tookRouting bool) func(c *rtSrc) {
	t.Helper()
	switch core {
	case "xray":
		return rtSpeedEnsureXrayControlsDraft(t, e, input)
	case "mihomo":
		return rtSpeedEnsureMihomoControlsDraft(t, e, input, tookRouting)
	default:
		return func(*rtSrc) {}
	}
}

func rtSpeedManualGroupReady(g rtSpeedProxyGroup, snap speedtest.Snapshot, wantFP string, allowed bool) bool {
	if g.Mode != "manual" {
		return false
	}
	nodeCount := 0
	hasWant := wantFP == "" || !allowed
	for _, m := range g.Members {
		if m.Kind != "node" || m.Ref == "" {
			continue
		}
		nodeCount++
		if !hasWant {
			if cn, ok := rtSpeedFindCatalogNode(snap, m.Ref); ok && cn.Fingerprint == wantFP {
				hasWant = true
			}
		}
	}
	return nodeCount >= 2 && hasWant
}

func rtSpeedHasReadyManualGroup(viewState string, groups []rtSpeedProxyGroup, snap speedtest.Snapshot, wantFP string, allowed bool) bool {
	if viewState != "panel" {
		return false
	}
	for _, g := range groups {
		if rtSpeedManualGroupReady(g, snap, wantFP, allowed) {
			return true
		}
	}
	return false
}

func rtSpeedApplyReadyManualControls(t *testing.T, e *rtSrc, core string, input rtSpeedInput) {
	t.Helper()
	e.rtRstIdle()
	e.resetDraft()
	// Страховка черновика на случай частичного сбоя до регистрации основного cleanup.
	t.Cleanup(func() {
		c := e.with(t)
		c.rtRstIdle()
		c.resetDraft()
	})
	restoreCores := rtSpeedEnsureCoreControlsDraft(t, e, core, input, false)
	if e.rtRtDraftChanges() == 0 {
		return
	}
	t.Cleanup(func() {
		c := e.with(t)
		c.rtRstIdle()
		c.resetDraft()
		restoreCores(c)
		if c.rtRtDraftChanges() > 0 {
			c.rtRtApplyOK("очистка active-core: возврат секций ядра")
		}
		c.rtRstIdle()
	})
	e.rtRtApplyOK("подготовка секций ядра active-core замера")
	e.rtRstIdle()
}

func rtSpeedSeedStandNodes(t *testing.T, e *rtSrc, realText string) {
	t.Helper()
	// Добавляем реальный узел (если есть) и второй узел для проверки inactiveRef / смены выбора.
	if realText != "" {
		e.rtRstAddMyNode(realText)
	} else {
		hole1 := rtRtBlackhole(t)
		e.rtRstAddMyNode(rtRtLinkAt(t, "vless_ws", hole1))
	}
	hole2 := rtRtBlackhole(t)
	e.rtRstAddMyNode(rtRtLinkAt(t, "trojan_grpc", hole2))
}

func rtSpeedFindManualGroupID(e *rtSrc) string {
	rGroups, _ := e.rtRtView()["groups"].([]any)
	for _, rawG := range rGroups {
		gm, _ := rawG.(map[string]any)
		if gm["mode"] == "manual" {
			if id, _ := gm["id"].(string); id != "" {
				return id
			}
		}
	}
	return ""
}

func rtSpeedEnsureManualGroupFinal(t *testing.T, e *rtSrc) string {
	t.Helper()
	// Проверяем, есть ли уже ручная группа (например, созданная по умолчанию);
	// не плодим вторую ручную группу, чтобы resolveSpeedXray не считал форму неоднозначной.
	targetGroupID := rtSpeedFindManualGroupID(e)
	var createdGroupID string
	if targetGroupID == "" {
		saved := e.call(http.MethodPost, rtRoutingBase+"/groups/save", map[string]any{
			"revision": e.rtRtRevision(),
			"group": map[string]any{
				"name":    "Активный путь замера",
				"mode":    "manual",
				"sources": map[string]bool{"all": true},
				"members": []map[string]string{},
			},
		})
		if saved.Status != http.StatusOK {
			t.Fatalf("создание ручной группы замера: %d %s", saved.Status, saved.Code)
		}
		targetGroupID, _ = saved.object(t)["group"].(map[string]any)["id"].(string)
		createdGroupID = targetGroupID
	}
	if targetGroupID != "" {
		if fin := e.call(http.MethodPost, rtRoutingBase+"/final", map[string]any{
			"revision": e.rtRtRevision(),
			"target":   map[string]string{"kind": "group", "id": targetGroupID},
		}); fin.Status != http.StatusOK {
			t.Fatalf("назначение final на группу замера: %d %s", fin.Status, fin.Code)
		}
	}
	return createdGroupID
}

func rtSpeedCleanupActiveStand(t *testing.T, e *rtSrc, restoreCores func(*rtSrc), took, wasDesired bool, createdGroupID string, beforeMy map[string]bool) {
	c := e.with(t)
	c.rtRstIdle()
	c.resetDraft()
	restoreCores(c)
	if took {
		if rl := c.call(http.MethodPost, rtRoutingBase+"/release", map[string]int64{"revision": c.rtRtRevision()}); rl.Status != http.StatusOK {
			c.t.Errorf("очистка active-core: release: %d %s", rl.Status, rl.Code)
		} else {
			c.rtRtApplyOK("очистка active-core: возврат маршрутизации")
		}
	}
	if len(beforeMy) == 0 && !wasDesired {
		c.rtRtPurge()
		return
	}
	if createdGroupID != "" {
		_ = c.call(http.MethodPost, rtRoutingBase+"/groups/delete", map[string]any{
			"revision": c.rtRtRevision(), "id": createdGroupID, "cascade": map[string]string{"mode": ""},
		})
	}
	for id := range rtSpeedMyEntryIDs(t, c) {
		if !beforeMy[id] {
			c.rtRstDeleteMyNode(id)
		}
	}
	if c.rtRtDraftChanges() > 0 {
		c.rtRtApplyOK("очистка active-core: уборка узлов")
	}
	c.rtRstIdle()
}

// rtSpeedEnsureActiveStand берёт управление маршрутизацией и засевает реальный
// рабочий узел стенда + запасной узел в ручную группу с final-правилом, если на
// стенде ещё нет управляемой ручной группы с нужными узлами. В cleanup возвращает
// стенд в исходное состояние.
func rtSpeedEnsureActiveStand(t *testing.T, e *rtSrc, core string, input rtSpeedInput, allowed bool) {
	t.Helper()
	realText, wantFP := rtSpeedStandNodeText(t, input)
	viewState, groups := rtSpeedProxyGroups(t, e)
	snap := rtSpeedSnapshot(t, e.p)
	if rtSpeedHasReadyManualGroup(viewState, groups, snap, wantFP, allowed) {
		rtSpeedApplyReadyManualControls(t, e, core, input)
		return
	}
	if allowed && realText == "" {
		t.Fatal("missing-evidence: не удалось загрузить реальный узел стенда для active-core замера")
	}

	e.rtRstIdle()
	e.resetDraft()
	// Страховка черновика на случай частичного сбоя до регистрации основного cleanup.
	t.Cleanup(func() {
		c := e.with(t)
		c.rtRstIdle()
		c.resetDraft()
	})
	wasDesired, _ := e.rtRtOwnership(core)
	beforeMy := rtSpeedMyEntryIDs(t, e)

	rtSpeedSeedStandNodes(t, e, realText)
	createdGroupID := rtSpeedEnsureManualGroupFinal(t, e)
	took := false
	if !wasDesired {
		if tk := e.call(http.MethodPost, rtRoutingBase+"/take", map[string]int64{"revision": e.rtRtRevision()}); tk.Status != http.StatusOK {
			t.Fatalf("взятие маршрутизации для active-core: %d %s", tk.Status, tk.Code)
		}
		took = true
	}
	restoreCores := rtSpeedEnsureCoreControlsDraft(t, e, core, input, took)
	t.Cleanup(func() {
		rtSpeedCleanupActiveStand(t, e, restoreCores, took, wasDesired, createdGroupID, beforeMy)
	})

	if e.rtRtDraftChanges() > 0 {
		e.rtRtApplyOK("подготовка стенда active-core замера")
	}
	e.rtRtRebuildReleased()
	e.rtRstIdle()
}

// rtSpeedPrepareActivePath готовит рабочий ручной маршрут через штатный Apply/Select
// без тестового включения регистра. На закрытом адаптере Apply замера не запускает.
func rtSpeedPrepareActivePath(t *testing.T, e *rtSrc, core string, input rtSpeedInput) rtSpeedActiveEnv {
	t.Helper()
	initialSnap := rtSpeedSnapshot(t, e.p)
	_, allowed := rtSpeedCheckRegistry(t, initialSnap, core)
	rtSpeedEnsureActiveStand(t, e, core, input, allowed)
	snap := rtSpeedSnapshot(t, e.p)
	st, allowed := rtSpeedCheckRegistry(t, snap, core)
	env := rtSpeedActiveEnv{core: core, allowed: allowed, adapter: st, snap: snap}

	_, groups := rtSpeedProxyGroups(t, e)
	findGroup := func(ref string) (rtSpeedProxyGroup, string, string, bool) {
		for _, g := range groups {
			if g.Mode != "manual" {
				continue
			}
			var matched, other string
			for _, m := range g.Members {
				if m.Kind != "node" || m.Ref == "" {
					continue
				}
				if m.Ref == ref {
					matched = m.Member
				} else if other == "" {
					other = m.Member
				}
			}
			if matched != "" {
				return g, matched, other, true
			}
		}
		return rtSpeedProxyGroup{}, "", "", false
	}

	if !allowed {
		wantFP := rtSpeedTryFingerprint(t, input)
		for _, n := range snap.Catalog.Nodes {
			if n.Availability.Available {
				t.Fatalf("закрытый адаптер %s пометил узел %s доступным", core, n.Ref)
			}
			if env.activeRef == "" {
				env.activeRef = n.Ref
				env.activeNode = n
			}
		}
		for _, g := range groups {
			if g.Mode != "manual" {
				continue
			}
			var cur, curRef, fpMember, fpRef, firstMember, firstRef string
			for _, m := range g.Members {
				if m.Kind != "node" || m.Ref == "" {
					continue
				}
				if firstRef == "" {
					firstMember, firstRef = m.Member, m.Ref
				}
				if m.Member == g.Current {
					cur, curRef = m.Member, m.Ref
				}
				if wantFP != "" {
					if cn, ok := rtSpeedFindCatalogNode(snap, m.Ref); ok && cn.Fingerprint == wantFP {
						fpMember, fpRef = m.Member, m.Ref
					}
				}
			}
			chosen, chosenRef := cur, curRef
			if fpRef != "" {
				chosen, chosenRef = fpMember, fpRef
			} else if chosenRef == "" {
				chosen, chosenRef = firstMember, firstRef
			}
			if chosenRef == "" {
				continue
			}
			if chosen != "" && g.Current != chosen {
				origCurrent := g.Current
				if origCurrent != "" {
					t.Cleanup(func() {
						rtSpeedSelectMember(t, e.with(t), g.ID, origCurrent)
					})
				}
				rtSpeedSelectMember(t, e, g.ID, chosen)
				snap = rtSpeedSnapshot(t, e.p)
				env.snap = snap
			}
			var other string
			for _, m := range g.Members {
				if m.Kind == "node" && m.Ref != "" && m.Member != chosen {
					other = m.Member
					break
				}
			}
			env.groupID = g.ID
			env.currentMember = chosen
			env.otherMember = other
			if n, ok := rtSpeedFindCatalogNode(snap, chosenRef); ok {
				env.activeRef = n.Ref
				env.activeNode = n
			}
			break
		}
		return env
	}

	// Проверяем, не готов ли уже живой маршрут в текущем процессе панели.
	wantFP := rtSpeedTryFingerprint(t, input)
	for _, n := range snap.Catalog.Nodes {
		if n.Availability.Available && (wantFP == "" || n.Fingerprint == wantFP) {
			env.activeRef = n.Ref
			env.activeNode = n
			if g, cur, other, ok := findGroup(n.Ref); ok {
				env.groupID = g.ID
				env.currentMember = cur
				env.otherMember = other
			}
			break
		}
	}

	if env.activeRef == "" {
		// Готовим живой ручной путь штатным Select + Apply (после перезапуска/деплоя
		// у нового процесса панели свой токен владельца speed-xray.json).
		var pickedGroup rtSpeedProxyGroup
		var targetMember, targetRef, otherMember string
		for _, g := range groups {
			if g.Mode != "manual" {
				continue
			}
			var firstMember, firstRef, curMember, curRef, fpMember, fpRef string
			for _, m := range g.Members {
				if m.Kind != "node" || m.Ref == "" {
					continue
				}
				if firstMember == "" {
					firstMember, firstRef = m.Member, m.Ref
				}
				if m.Member == g.Current {
					curMember, curRef = m.Member, m.Ref
				}
				if wantFP != "" {
					if cn, ok := rtSpeedFindCatalogNode(snap, m.Ref); ok && cn.Fingerprint == wantFP {
						fpMember, fpRef = m.Member, m.Ref
					}
				}
			}
			switch {
			case fpRef != "":
				pickedGroup, targetMember, targetRef = g, fpMember, fpRef
			case curRef != "":
				pickedGroup, targetMember, targetRef = g, curMember, curRef
			case firstRef != "":
				pickedGroup, targetMember, targetRef = g, firstMember, firstRef
			}
			if targetRef != "" {
				for _, m := range g.Members {
					if m.Kind == "node" && m.Ref != "" && m.Member != targetMember {
						otherMember = m.Member
						break
					}
				}
				break
			}
		}
		if pickedGroup.ID == "" || targetRef == "" {
			t.Fatal("missing-evidence: на стенде нет ручной группы с узлом для штатной подготовки active-core пути")
		}
		origCurrent := pickedGroup.Current
		if origCurrent != "" && origCurrent != targetMember {
			t.Cleanup(func() {
				c := e.with(t)
				rtSpeedSelectMember(t, c, pickedGroup.ID, origCurrent)
			})
			rtSpeedSelectMember(t, e, pickedGroup.ID, targetMember)
		}
		snap = rtSpeedSnapshot(t, e.p)
		if curNode, ok := rtSpeedFindCatalogNode(snap, targetRef); !ok || !curNode.Availability.Available {
			e.rtRstIdle()
			e.resetDraft()
			e.rtRtApplyOK("подготовка active-core пути замера")
			e.rtRstIdle()
		}
		routertest.WaitCond(t, 25*time.Second, "готовность подготовленного active-core пути", func() bool {
			snap = rtSpeedSnapshot(t, e.p)
			n, ok := rtSpeedFindCatalogNode(snap, targetRef)
			return ok && n.Availability.Available
		})
		n, ok := rtSpeedFindCatalogNode(snap, targetRef)
		if !ok || !n.Availability.Available {
			t.Fatalf("подготовленный active-core путь не стал доступен после штатного Apply (reason=%q)", n.Availability.Reason)
		}
		env.snap = snap
		env.groupID = pickedGroup.ID
		env.activeRef = targetRef
		env.activeNode = n
		env.currentMember = targetMember
		env.otherMember = otherMember
	}

	// Выбираем второй (неактивный) узел каталога для проверки замера без смены
	// выбора клиентской группы и, если есть, недоступный узел для проверки 409.
	for _, n := range env.snap.Catalog.Nodes {
		if n.Ref == env.activeRef {
			continue
		}
		if env.inactiveRef == "" && n.Availability.Available && n.Availability.Kernel == core {
			env.inactiveRef = n.Ref
			env.inactiveNode = n
			env.inactiveAvail = n.Availability
		}
		if env.deniedRef == "" && !n.Availability.Available {
			env.deniedRef = n.Ref
			env.deniedAvail = n.Availability
		}
	}
	return env
}

func rtSpeedXrayOutboundStats(t *testing.T, e *rtSrc) (map[string]int64, bool) {
	t.Helper()
	res := e.call(http.MethodGet, "/api/xray/stats", nil)
	if res.Status != http.StatusOK {
		return nil, false
	}
	var stats xrayapi.TrafficStats
	if json.Unmarshal(res.Data, &stats) != nil {
		return nil, false
	}
	out := make(map[string]int64, len(stats.Outbounds))
	for tag, cur := range stats.Outbounds {
		out[tag] = cur.Uplink + cur.Downlink
	}
	return out, true
}

func rtSpeedCreateControlLimits(t *testing.T, e *rtSrc, groupID string) (groupLimitID, allLimitID string) {
	t.Helper()
	save := func(l services.TrafficLimit) string {
		res := e.call(http.MethodPost, "/api/traffic/limits/save", l)
		if res.Status != http.StatusOK {
			t.Fatalf("создание контрольного лимита %s: %d %s", l.TargetType, res.Status, res.Code)
		}
		var saved services.TrafficLimit
		if json.Unmarshal(res.Data, &saved) != nil || saved.ID == "" {
			t.Fatalf("контрольный лимит %s без идентификатора", l.TargetType)
		}
		t.Cleanup(func() {
			_ = e.with(t).call(http.MethodPost, "/api/traffic/limits/delete", map[string]string{"id": saved.ID})
		})
		return saved.ID
	}
	const bigLimit int64 = 1 << 40
	if groupID != "" {
		groupLimitID = save(services.TrafficLimit{
			Name:       "rtsp-active-group",
			TargetType: services.LimitTargetGroup,
			TargetID:   groupID,
			LimitBytes: bigLimit,
			Period:     "monthly",
			Threshold:  80,
			Action:     services.LimitActionNotify,
			Enabled:    true,
		})
	}
	allLimitID = save(services.TrafficLimit{
		Name:       "rtsp-active-all",
		TargetType: services.LimitTargetAll,
		LimitBytes: bigLimit,
		Period:     "monthly",
		Threshold:  80,
		Action:     services.LimitActionNotify,
		Enabled:    true,
	})
	return groupLimitID, allLimitID
}

func rtSpeedLimitUsed(t *testing.T, e *rtSrc, id string) (int64, string, bool) {
	t.Helper()
	if id == "" {
		return 0, "", false
	}
	res := e.call(http.MethodGet, "/api/traffic/limits", nil)
	if res.Status != http.StatusOK {
		return 0, "", false
	}
	var view services.LimitsView
	if json.Unmarshal(res.Data, &view) != nil {
		return 0, "", false
	}
	for _, l := range view.Limits {
		if l.ID == id {
			return l.UsedBytes, view.Data, true
		}
	}
	return 0, view.Data, false
}

func rtSpeedFetchViaProxy(proxyAddr, targetURL string, maxBytes int64, timeout time.Duration) (int64, time.Duration, error) {
	n, d, err := rtSpeedFetchViaProxyOnce(proxyAddr, targetURL, maxBytes, timeout)
	if err == nil && n > 0 {
		return n, d, nil
	}
	time.Sleep(500 * time.Millisecond)
	return rtSpeedFetchViaProxyOnce(proxyAddr, targetURL, maxBytes, timeout)
}

func rtSpeedFetchViaProxyOnce(proxyAddr, targetURL string, maxBytes int64, timeout time.Duration) (int64, time.Duration, error) {
	u, err := url.Parse(proxyAddr)
	if err != nil || u.Host == "" {
		u, err = url.Parse("socks5://" + proxyAddr)
		if err != nil || u.Host == "" {
			return 0, 0, fmt.Errorf("некорректный адрес прокси")
		}
	}
	tr := &http.Transport{DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		tr.Proxy = http.ProxyURL(u)
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if u.User != nil {
			pass, _ := u.User.Password()
			auth = &proxy.Auth{User: u.User.Username(), Password: pass}
		}
		d, err := proxy.SOCKS5("tcp", u.Host, auth, &net.Dialer{Timeout: 3 * time.Second})
		if err != nil {
			return 0, 0, err
		}
		cd, ok := d.(proxy.ContextDialer)
		if !ok {
			return 0, 0, fmt.Errorf("socks5 без контекста")
		}
		tr.DialContext = cd.DialContext
	default:
		return 0, 0, fmt.Errorf("неподдерживаемая схема прокси %s", u.Scheme)
	}
	client := &http.Client{Transport: tr, Timeout: timeout}
	started := time.Now()
	resp, err := client.Get(targetURL)
	if err != nil {
		return 0, time.Since(started), err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, time.Since(started), fmt.Errorf("статус %d", resp.StatusCode)
	}
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, maxBytes))
	return n, time.Since(started), err
}

func rtSpeedFindResult(results []speedtest.Result, ref string) (speedtest.Result, bool) {
	for _, r := range results {
		if r.Ref == ref {
			return r, true
		}
	}
	return speedtest.Result{}, false
}

// TestRouterSpeedtestActiveCoreAPI проверяет конечный продуктовый путь active-core:
// обязательный прямой контрольный замер, отказ закрытого/неактивного адаптера без сети,
// положительный замер разрешённого адаптера с квотами/клиентом и сценарии восстановления.
func TestRouterSpeedtestActiveCoreAPI(t *testing.T) {
	core := routertest.CoreSpecific(t).Core
	routertest.Slow(t, "продуктовый active-core замер скорости, контроль квот и восстановление")
	e := rtNewSrc(t)
	input := rtReadSpeedInput(t, core)
	before := rtSpeedSnapshot(t, e.p)
	t.Cleanup(func() { rtSpeedRestoreSettings(t, e.with(t), before.Settings) })
	env := rtSpeedPrepareActivePath(t, e, core, input)
	t.Run("product_path", func(t *testing.T) { rtSpeedActiveProductPath(t, core, e, input, env, before.Settings) })
	t.Run("failures_recovery", func(t *testing.T) { rtSpeedActiveFailuresRecovery(t, core, e, input, env, before.Settings) })
}

func rtSpeedCleanupActiveSubtest(t *testing.T, e *rtSrc, beforeSettings speedtest.Settings) {
	t.Helper()
	if t.Failed() {
		if snap := rtSpeedSnapshot(t, e.p); snap.Batch != nil && snap.Batch.State == "running" {
			_ = e.call(http.MethodPost, rtSpeedPath+"/cancel", map[string]string{"batch_id": snap.Batch.ID})
		}
	}
	rtSpeedRestoreSettings(t, e, beforeSettings)
}

func rtSpeedActiveProductPath(t *testing.T, core string, e *rtSrc, input rtSpeedInput, env rtSpeedActiveEnv, beforeSettings speedtest.Settings) {
	t.Helper()
	e = e.with(t)
	t.Cleanup(func() { rtSpeedCleanupActiveSubtest(t, e, beforeSettings) })

	// 1. Защита сессии, CSRF, запрет скрытого включения адаптера и безопасного URL.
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
	if override := e.call(http.MethodPut, rtSpeedPath+"/settings", map[string]any{"node_url": "", "enable_adapter": true}); override.Status != http.StatusBadRequest || override.Code != "invalid_request" {
		t.Fatalf("попытка постороннего флага настроек: %d %s", override.Status, override.Code)
	}
	for _, badURL := range []string{"http://127.0.0.1/", "http://169.254.169.254/", "https://user@192.0.2.1/"} {
		if denied := e.call(http.MethodPut, rtSpeedPath+"/settings", map[string]string{"node_url": badURL}); denied.Status != http.StatusBadRequest || denied.Code != "invalid_url" {
			t.Fatalf("небезопасный node_url принят: %d %s", denied.Status, denied.Code)
		}
	}

	version := rtSpeedKernelVersion(t, e, core)
	pidsBefore, _ := rtRstKernelPIDs(core)
	if len(pidsBefore) != 1 {
		t.Fatalf("рабочее ядро %s не определено: %v", core, pidsBefore)
	}
	selBefore := rtSpeedSelection(t, e)

	// 2. Обязательный прямой контрольный замер работает при любом состоянии адаптеров.
	rtSpeedSet(t, e, input.DirectURL)
	directStart := rtSpeedStart(t, e)
	directDone := rtSpeedWaitTimeout(t, e, directStart.BatchID, 30*time.Second)
	if directDone.Batch == nil || directDone.Batch.State != "completed" {
		t.Fatalf("обязательный direct замер не завершился: batch=%+v results=%+v", directDone.Batch, directDone.Results)
	}
	directRes, ok := rtSpeedFindResult(directDone.Results, speedtest.Direct)
	if !ok || directRes.Status != "ok" || directRes.Bytes == 0 || directRes.Bytes > directStart.Batch.ExpectedBytes ||
		directRes.LatencyMS == nil || directRes.Mbps == nil ||
		directRes.Bypass != speedtest.Unverified || directRes.QuotaAccounting != speedtest.Unverified {
		t.Fatalf("нарушен контракт direct результата: %+v", directRes)
	}
	if next, _ := rtRstKernelPIDs(core); !slices.Equal(pidsBefore, next) || !reflect.DeepEqual(selBefore, rtSpeedSelection(t, e)) {
		t.Fatal("direct изменил процессы или выбор клиента")
	}

	// 3. Ветка закрытого/неподтверждённого адаптера: тест НЕ пропускается целиком,
	// проверяются отказ 409 без сети, direct, очереди group/all и отметка not-supported.
	if !env.allowed {
		if env.activeRef == "" {
			t.Fatal("missing-evidence: нет узла каталога для проверки отказа адаптера")
		}
		rtSpeedVerifyDeniedNode(t, e, env.activeRef, env.activeNode.Availability.Reason)
		for _, scopeReq := range []speedtest.Request{
			{Scope: speedtest.ScopeGroup, Group: env.groupID, Confirmed: true},
			{Scope: speedtest.ScopeAll, Confirmed: true},
		} {
			if scopeReq.Scope == speedtest.ScopeGroup && scopeReq.Group == "" {
				continue
			}
			qStart := rtSpeedStartScope(t, e, scopeReq)
			if qStart.Batch.ExpectedBytes != env.snap.Profile.Limits.Speed.Bytes {
				t.Fatalf("ожидаемый объём %s при закрытом адаптере: %d != %d", scopeReq.Scope, qStart.Batch.ExpectedBytes, env.snap.Profile.Limits.Speed.Bytes)
			}
			qDone := rtSpeedWaitTimeout(t, e, qStart.BatchID, 30*time.Second)
			if qDone.Batch == nil || qDone.Batch.State != "completed" || qDone.Heavy.Kind != "" {
				t.Fatalf("очередь %s не завершилась штатно: %+v", scopeReq.Scope, qDone.Batch)
			}
			for _, row := range qDone.Batch.Rows {
				if row.Ref == speedtest.Direct {
					if row.Status != "ok" || row.Bytes == 0 || row.QuotaAccounting != speedtest.Unverified {
						t.Fatalf("direct в очереди %s нарушил контракт: %+v", scopeReq.Scope, row)
					}
					continue
				}
				if row.Status != "skipped" || row.Reason != env.adapter.Reason || row.Bytes != 0 || row.QuotaAccounting == speedtest.QuotaExcluded {
					t.Fatalf("узел %s в очереди %s при закрытом адаптере: %+v", row.Ref, scopeReq.Scope, row)
				}
			}
		}
		clientState := "no_proxy_fixture"
		if input.MainProxy != "" {
			if n, _, err := rtSpeedFetchViaProxy(input.MainProxy, rtSpeedNodeURL(input), 128<<10, 10*time.Second); err != nil || n == 0 {
				t.Fatalf("независимый клиент не прошёл при закрытом адаптере: %v", err)
			}
			clientState = "ok"
		}
		if next, _ := rtRstKernelPIDs(core); !slices.Equal(pidsBefore, next) || !reflect.DeepEqual(selBefore, rtSpeedSelection(t, e)) {
			t.Fatal("отказ адаптера изменил процессы или выбор клиента")
		}
		t.Logf("FACT adapter=%s core=%s state=%s version=%q product_path=not-supported positive_coverage=false direct_ok=true negative_409=true group_quota_excluded=not-supported global_quota_excluded=not-supported client_control=%s gate_reason=%s",
			core, core, env.adapter.State, version, clientState, env.adapter.Reason)
		return
	}

	// 4. Ветка разрешённого адаптера (Xray >= 26.11.9 и Mihomo >= 1.19.31).
	if env.deniedRef != "" {
		rtSpeedVerifyDeniedNode(t, e, env.deniedRef, env.deniedAvail.Reason)
	}
	nodeURL := rtSpeedNodeURL(input)
	rtSpeedSetNodeURL(t, e, nodeURL)
	groupLimitID, allLimitID := rtSpeedCreateControlLimits(t, e, env.groupID)

	// Контроль «только замер»: реальный scope=node + SSE + квоты (+ счётчики Xray).
	var statsBefore map[string]int64
	if core == "xray" {
		var hasStats bool
		statsBefore, hasStats = rtSpeedXrayOutboundStats(t, e)
		if !hasStats {
			t.Fatal("GET /api/xray/stats недоступен на подтверждённом адаптере xray")
		}
	}
	groupUsedBefore, limitsState, hasGroupLim := rtSpeedLimitUsed(t, e, groupLimitID)
	allUsedBefore, _, hasAllLim := rtSpeedLimitUsed(t, e, allLimitID)
	if !hasGroupLim || !hasAllLim {
		t.Fatalf("контрольные лимиты недоступны (data=%s)", limitsState)
	}

	events, closeEvents := e.rtRtProxiesEvents(t)
	defer closeEvents()
	nodeStart := rtSpeedStartScope(t, e, speedtest.Request{
		Scope:     speedtest.ScopeNode,
		Node:      env.activeRef,
		Confirmed: true,
	})
	if nodeStart.Batch.Scope != speedtest.ScopeNode || nodeStart.Batch.Total != 1 || nodeStart.Batch.ExpectedBytes != env.snap.Profile.Limits.Speed.Bytes {
		t.Fatalf("план замера узла: %+v", nodeStart.Batch)
	}
	select {
	case <-events:
	case <-time.After(10 * time.Second):
		t.Fatal("нет события SSE proxies при активном замере узла")
	}
	nodeDone := rtSpeedWaitTimeout(t, e, nodeStart.BatchID, 60*time.Second)
	if nodeDone.Batch == nil || nodeDone.Batch.State != "completed" || nodeDone.Batch.Done != 1 || nodeDone.Batch.Skipped != 0 ||
		nodeDone.Batch.ActualBytes == 0 || nodeDone.Batch.ActualBytes > nodeStart.Batch.ExpectedBytes || nodeDone.Heavy.Kind != "" {
		t.Fatalf("замер узла не завершился штатно: %+v", nodeDone.Batch)
	}
	nodeRes, ok := rtSpeedFindResult(nodeDone.Results, env.activeRef)
	if !ok {
		t.Fatal("в снимке нет результата завершённого замера узла")
	}
	rtSpeedVerifyAllowedNodeResult(t, nodeRes, core, env.activeRef, env.activeNode.Fingerprint, env.activeNode.Availability.RouteGeneration)
	if nodeRes.LatencyMS == nil || *nodeRes.LatencyMS <= 0 || nodeRes.Bytes != nodeDone.Batch.ActualBytes {
		t.Fatalf("некорректные latency/bytes узла: latency=%v bytes=%d actual=%d", nodeRes.LatencyMS, nodeRes.Bytes, nodeDone.Batch.ActualBytes)
	}
	if next, _ := rtRstKernelPIDs(core); !slices.Equal(pidsBefore, next) || !reflect.DeepEqual(selBefore, rtSpeedSelection(t, e)) {
		t.Fatal("замер узла изменил процессы или выбор клиента")
	}

	// Ждём полный цикл опроса LimitsService (10 с + запас) для проверки исключения из обеих квот.
	time.Sleep(12 * time.Second)
	var measureTagDelta, groupTagDelta int64
	if core == "xray" {
		statsAfter, hasStatsAfter := rtSpeedXrayOutboundStats(t, e)
		if !hasStatsAfter {
			t.Fatal("GET /api/xray/stats пропал после замера узла")
		}
		groupTag := "xcp-g-" + env.groupID
		measureTagDelta = statsAfter["xcp-spd-out"] - statsBefore["xcp-spd-out"]
		groupTagDelta = statsAfter[groupTag] - statsBefore[groupTag]
		if measureTagDelta <= 0 {
			t.Fatalf("счётчик xcp-spd-out не вырос после продуктового замера узла (delta=%d)", measureTagDelta)
		}
	}
	groupUsedAfter, _, _ := rtSpeedLimitUsed(t, e, groupLimitID)
	allUsedAfter, _, _ := rtSpeedLimitUsed(t, e, allLimitID)
	groupQuotaDelta := groupUsedAfter - groupUsedBefore
	allQuotaDelta := allUsedAfter - allUsedBefore
	halfMeasured := int64(nodeRes.Bytes / 2)
	if groupTagDelta >= halfMeasured || groupQuotaDelta >= halfMeasured || allQuotaDelta >= halfMeasured {
		t.Fatalf("трафик замера узла (%d Б) попал в учёт: тег группы=%d, квота группы=%d, общая квота=%d",
			nodeRes.Bytes, groupTagDelta, groupQuotaDelta, allQuotaDelta)
	}

	// 4b. Продуктовый замер НЕАКТИВНОГО узла каталога без смены выбора клиентских групп.
	if env.inactiveRef != "" && env.inactiveAvail.Available {
		gIn0, _, _ := rtSpeedLimitUsed(t, e, groupLimitID)
		aIn0, _, _ := rtSpeedLimitUsed(t, e, allLimitID)
		inStart := rtSpeedStartScope(t, e, speedtest.Request{
			Scope:     speedtest.ScopeNode,
			Node:      env.inactiveRef,
			Confirmed: true,
		})
		inDone := rtSpeedWaitTimeout(t, e, inStart.BatchID, 60*time.Second)
		if inDone.Batch == nil || inDone.Batch.State != "completed" || inDone.Batch.Done != 1 || inDone.Batch.ActualBytes == 0 {
			t.Fatalf("замер неактивного узла %s не завершился штатно: %+v", env.inactiveRef, inDone.Batch)
		}
		inRes, ok := rtSpeedFindResult(inDone.Results, env.inactiveRef)
		if !ok {
			t.Fatalf("в снимке нет результата замера неактивного узла %s", env.inactiveRef)
		}
		rtSpeedVerifyAllowedNodeResult(t, inRes, core, env.inactiveRef, env.inactiveNode.Fingerprint, env.inactiveAvail.RouteGeneration)
		if next, _ := rtRstKernelPIDs(core); !slices.Equal(pidsBefore, next) || !reflect.DeepEqual(selBefore, rtSpeedSelection(t, e)) {
			t.Fatalf("замер неактивного узла %s изменил PID ядра или выбор клиентских групп", env.inactiveRef)
		}
		time.Sleep(12 * time.Second)
		gIn1, _, _ := rtSpeedLimitUsed(t, e, groupLimitID)
		aIn1, _, _ := rtSpeedLimitUsed(t, e, allLimitID)
		inHalf := int64(inRes.Bytes / 2)
		if gIn1-gIn0 >= inHalf || aIn1-aIn0 >= inHalf {
			t.Fatalf("трафик замера неактивного узла (%d Б) попал в квоты: group=%d all=%d", inRes.Bytes, gIn1-gIn0, aIn1-aIn0)
		}
	}

	// 5. Независимый клиент before/during/after и подтверждение учёта обычного потока.
	clientBefore, clientDuring, clientAfter := "no_proxy_fixture", "no_proxy_fixture", "no_proxy_fixture"
	ordinaryQuotaOK := "not_exercised"
	if input.MainProxy != "" {
		// before: клиентский поток работает и учитывается в обеих квотах, не трогая xcp-spd-out.
		var s0 map[string]int64
		if core == "xray" {
			s0, _ = rtSpeedXrayOutboundStats(t, e)
		}
		g0, _, _ := rtSpeedLimitUsed(t, e, groupLimitID)
		a0, _, _ := rtSpeedLimitUsed(t, e, allLimitID)
		nBefore, _, err := rtSpeedFetchViaProxy(input.MainProxy, nodeURL, 256<<10, 15*time.Second)
		if err != nil || nBefore == 0 {
			t.Fatalf("клиентское окно before не прошло: bytes=%d err=%v", nBefore, err)
		}
		clientBefore = "ok"
		retried := false
		startedPoll := time.Now()
		if !rtRtPoll(30*time.Second, func() bool {
			gNow, _, _ := rtSpeedLimitUsed(t, e, groupLimitID)
			aNow, _, _ := rtSpeedLimitUsed(t, e, allLimitID)
			if gNow > g0 && aNow > a0 {
				return true
			}
			// Первое наблюдение нового счётчика Xray может снять базовую линию (delta=0):
			// подаём второй короткий клиентский запрос после первого тика LimitsService.
			if !retried && time.Since(startedPoll) >= 11*time.Second {
				retried = true
				_, _, _ = rtSpeedFetchViaProxy(input.MainProxy, nodeURL, 128<<10, 10*time.Second)
			}
			return false
		}) {
			t.Fatal("обычный клиентский поток не учтён в групповой и общей квотах")
		}
		if core == "xray" {
			if s1, ok := rtSpeedXrayOutboundStats(t, e); ok && s1["xcp-spd-out"]-s0["xcp-spd-out"] > 0 {
				t.Fatalf("обычный клиентский поток попал в тег замера xcp-spd-out (delta=%d)", s1["xcp-spd-out"]-s0["xcp-spd-out"])
			}
		}
		ordinaryQuotaOK = "true"

		// during: параллельный продуктовый замер узла + независимый клиент.
		concStart := rtSpeedStartScope(t, e, speedtest.Request{Scope: speedtest.ScopeNode, Node: env.activeRef, Confirmed: true})
		nDuring, _, errDuring := rtSpeedFetchViaProxy(input.MainProxy, nodeURL, 256<<10, 15*time.Second)
		concDone := rtSpeedWaitTimeout(t, e, concStart.BatchID, 60*time.Second)
		if errDuring != nil || nDuring == 0 {
			t.Fatalf("клиентское окно during не прошло во время замера: bytes=%d err=%v", nDuring, errDuring)
		}
		if concDone.Batch == nil || concDone.Batch.State != "completed" {
			t.Fatalf("совместный замер узла не завершился: %+v", concDone.Batch)
		}
		clientDuring = "ok"

		// after: независимый клиент продолжает работать после cleanup замера.
		nAfter, _, errAfter := rtSpeedFetchViaProxy(input.MainProxy, nodeURL, 256<<10, 15*time.Second)
		if errAfter != nil || nAfter == 0 {
			t.Fatalf("клиентское окно after не прошло: bytes=%d err=%v", nAfter, errAfter)
		}
		clientAfter = "ok"
	}

	// 6. Очередь группы с разрешёнными узлами активного ядра.
	if env.groupID != "" {
		gStart := rtSpeedStartScope(t, e, speedtest.Request{Scope: speedtest.ScopeGroup, Group: env.groupID, Confirmed: true})
		gDone := rtSpeedWaitTimeout(t, e, gStart.BatchID, 90*time.Second)
		if gDone.Batch == nil || gDone.Batch.State != "completed" || gDone.Heavy.Kind != "" {
			t.Fatalf("очередь группы с разрешёнными узлами: %+v", gDone.Batch)
		}
		var sawDirect, sawActive bool
		var rowSum uint64
		for _, row := range gDone.Batch.Rows {
			rowSum += row.Bytes
			switch row.Ref {
			case speedtest.Direct:
				sawDirect = true
				if row.Status != "ok" || row.Bytes == 0 || row.QuotaAccounting != speedtest.Unverified {
					t.Fatalf("direct в очереди группы: %+v", row)
				}
			case env.activeRef:
				sawActive = true
				if row.Status != "ok" || row.Bytes == 0 || row.Kernel != core || row.QuotaAccounting != speedtest.QuotaExcluded {
					t.Fatalf("активный узел в очереди группы: %+v", row)
				}
			default:
				if row.Status == "ok" {
					if row.Bytes == 0 || row.Kernel != core || row.QuotaAccounting != speedtest.QuotaExcluded {
						t.Fatalf("совместимый узел в очереди группы нарушил контракт: %+v", row)
					}
				} else if row.Status == "skipped" {
					if row.Bytes != 0 || row.QuotaAccounting == speedtest.QuotaExcluded || row.Reason == "" {
						t.Fatalf("пропущенный узел в очереди группы нарушил контракт: %+v", row)
					}
				} else if row.Status != "failed" {
					t.Fatalf("неожиданный статус узла в очереди группы: %+v", row)
				}
			}
		}
		if !sawDirect || !sawActive || gDone.Batch.ActualBytes != rowSum {
			t.Fatalf("итог очереди группы не совпал: direct=%v active=%v actual=%d sum=%d", sawDirect, sawActive, gDone.Batch.ActualBytes, rowSum)
		}
	}

	if next, _ := rtRstKernelPIDs(core); !slices.Equal(pidsBefore, next) || !reflect.DeepEqual(selBefore, rtSpeedSelection(t, e)) {
		t.Fatal("продуктовый путь изменил процессы или выбор клиента")
	}
	t.Logf("FACT adapter=%s core=%s state=%s version=%q product_path=ok positive_coverage=true direct_ok=true node_bytes=%d node_mbps=%.2f latency_ms=%d cpu_peak=%.1f measure_tag_delta=%d group_tag_delta=%d group_quota_delta=%d all_quota_delta=%d group_quota_excluded=true global_quota_excluded=true ordinary_quota_ok=%s client_before=%s client_during=%s client_after=%s lan_impact=missing-evidence pid_stable=true selection_stable=true",
		core, core, env.adapter.State, version, nodeRes.Bytes, *nodeRes.Mbps, *nodeRes.LatencyMS, *nodeRes.CPUPeakPct,
		measureTagDelta, groupTagDelta, groupQuotaDelta, allQuotaDelta, ordinaryQuotaOK, clientBefore, clientDuring, clientAfter)
}

func rtSpeedActiveFailuresRecovery(t *testing.T, core string, e *rtSrc, input rtSpeedInput, env rtSpeedActiveEnv, beforeSettings speedtest.Settings) {
	t.Helper()
	e = e.with(t)
	other := routertest.SecondPanel(t)
	t.Cleanup(func() { rtSpeedCleanupActiveSubtest(t, e, beforeSettings) })

	version := rtSpeedKernelVersion(t, e, core)
	pidsBefore, _ := rtRstKernelPIDs(core)
	if len(pidsBefore) != 1 {
		t.Fatalf("рабочее ядро %s не определено: %v", core, pidsBefore)
	}
	selBefore := rtSpeedSelection(t, e)

	// Базовый завершённый direct результат перед отказами.
	rtSpeedSet(t, e, input.DirectURL)
	baseStart := rtSpeedStart(t, e)
	baseDone := rtSpeedWaitTimeout(t, e, baseStart.BatchID, 30*time.Second)
	if baseDone.Batch == nil || baseDone.Batch.State != "completed" {
		t.Fatalf("базовый direct перед отказами: %+v", baseDone.Batch)
	}
	baseDirect, ok := rtSpeedFindResult(baseDone.Results, speedtest.Direct)
	if !ok || baseDirect.Status != "ok" {
		t.Fatal("нет базового direct результата")
	}

	// 1. Отмена / частичный поток (для разрешённого — на узле; для закрытого — на direct + 409 на узле).
	if env.allowed {
		rtSpeedSetNodeURL(t, e, input.CancelURL)
		ev1, closeEv1 := e.rtRtProxiesEvents(t)
		job := rtSpeedStartScope(t, e, speedtest.Request{Scope: speedtest.ScopeNode, Node: env.activeRef, Confirmed: true})
		select {
		case <-ev1:
		case <-time.After(5 * time.Second):
		}
		// Потеря SSE-потока и переподключение до отмены.
		closeEv1()
		ev2, closeEv2 := e.rtRtProxiesEvents(t)
		defer closeEv2()
		var cancelled struct {
			Data struct {
				Batch speedtest.Batch `json:"batch"`
			} `json:"data"`
		}
		code, err := other.PostJSON(rtSpeedPath+"/cancel", map[string]string{"batch_id": job.BatchID}, &cancelled)
		if code != http.StatusOK || err != nil || cancelled.Data.Batch.ID != job.BatchID {
			t.Fatalf("отмена узлового замера из отдельной сессии: %d %v", code, err)
		}
		select {
		case <-ev2:
		case <-time.After(5 * time.Second):
		}
		afterCancel := rtSpeedSnapshot(t, e.p)
		if afterCancel.Heavy.Kind != "" || afterCancel.Batch == nil || (afterCancel.Batch.State != "cancelled" && afterCancel.Batch.State != "completed") {
			t.Fatalf("после отмены узла не освобождён допуск: %+v", afterCancel.Batch)
		}
		if afterCancel.Batch.State == "cancelled" {
			if nr, ok := rtSpeedFindResult(afterCancel.Results, env.activeRef); !ok || nr.Status != "cancelled" || nr.Mbps != nil || nr.QuotaAccounting == speedtest.QuotaExcluded {
				t.Fatalf("отменённый результат узла нарушил контракт: %+v", nr)
			}
		}
		if dr, ok := rtSpeedFindResult(afterCancel.Results, speedtest.Direct); !ok || dr.Fingerprint != baseDirect.Fingerprint || dr.Status != "ok" {
			t.Fatal("отмена узла затёрла прежний direct результат")
		}
	} else {
		rtSpeedSet(t, e, input.CancelURL)
		ev1, closeEv1 := e.rtRtProxiesEvents(t)
		job := rtSpeedStart(t, e)
		select {
		case <-ev1:
		case <-time.After(5 * time.Second):
		}
		closeEv1()
		ev2, closeEv2 := e.rtRtProxiesEvents(t)
		defer closeEv2()
		code, _, err := other.Call(http.MethodPost, rtSpeedPath+"/cancel", map[string]string{"batch_id": job.BatchID})
		if code != http.StatusOK || err != nil {
			t.Fatalf("отмена direct при закрытом адаптере: %d %v", code, err)
		}
		select {
		case <-ev2:
		case <-time.After(5 * time.Second):
		}
		afterCancel := rtSpeedWaitTimeout(t, e, job.BatchID, 20*time.Second)
		if afterCancel.Heavy.Kind != "" || afterCancel.Batch == nil || (afterCancel.Batch.State != "cancelled" && afterCancel.Batch.State != "completed") {
			t.Fatalf("после отмены direct при закрытом адаптере не освобождён допуск: %+v", afterCancel.Batch)
		}
		rtSpeedSet(t, e, input.DirectURL)
		reBase := rtSpeedStart(t, e)
		reDone := rtSpeedWaitTimeout(t, e, reBase.BatchID, 30*time.Second)
		if reDone.Batch == nil || reDone.Batch.State != "completed" {
			t.Fatalf("восстановление direct результата после отмены при закрытом адаптере: %+v", reDone.Batch)
		}
		if env.activeRef != "" {
			rtSpeedVerifyDeniedNode(t, e, env.activeRef, env.activeNode.Availability.Reason)
		}
	}

	// 2. Внешняя смена выбора маршрута / поколения: без отката нового выбора, без рестарта ядра, без direct fallback.
	externalChecked := false
	if env.groupID != "" && env.otherMember != "" && env.currentMember != "" {
		origCurrent := env.currentMember
		t.Cleanup(func() {
			rtSpeedSelectMember(t, e.with(t), env.groupID, origCurrent)
		})
		if env.allowed {
			rtSpeedSetNodeURL(t, e, input.CancelURL)
			job := rtSpeedStartScope(t, e, speedtest.Request{Scope: speedtest.ScopeNode, Node: env.activeRef, Confirmed: true})
			rtSpeedSelectMember(t, e, env.groupID, env.otherMember)
			done := rtSpeedWaitTimeout(t, e, job.BatchID, 30*time.Second)
			if done.Heavy.Kind != "" {
				t.Fatalf("допуск остался занят после внешней смены маршрута: %+v", done.Heavy)
			}
			if done.Batch.State == "interrupted" {
				if nr, ok := rtSpeedFindResult(done.Results, env.activeRef); !ok || nr.Status != "interrupted" || nr.Mbps != nil || nr.QuotaAccounting == speedtest.QuotaExcluded {
					t.Fatalf("прерванный сменой маршрута результат нарушил контракт: %+v", nr)
				}
			}
			// Внешний выбор сохранён и не откатился; замер неактивного узла остаётся
			// независимым от пользовательского выбора и не переписывает его.
			curSel := rtSpeedSelection(t, e)
			if curSel[env.groupID] != env.otherMember {
				t.Fatalf("внешний выбор откатился: got=%s want=%s", curSel[env.groupID], env.otherMember)
			}
			snapChanged := rtSpeedSnapshot(t, e.p)
			if n, ok := rtSpeedFindCatalogNode(snapChanged, env.activeRef); !ok || !n.Availability.Available {
				t.Fatalf("после внешней смены выбора группы совместимый узел перестал быть доступен: %+v", n.Availability)
			}
		} else {
			rtSpeedSelectMember(t, e, env.groupID, env.otherMember)
			if curSel := rtSpeedSelection(t, e); curSel[env.groupID] != env.otherMember {
				t.Fatalf("внешний выбор не сохранился при закрытом адаптере: %s", curSel[env.groupID])
			}
			if env.activeRef != "" {
				rtSpeedVerifyDeniedNode(t, e, env.activeRef, env.adapter.Reason)
			}
		}
		if next, _ := rtRstKernelPIDs(core); !slices.Equal(pidsBefore, next) {
			t.Fatal("внешняя смена маршрута во время проверки вызвала перезапуск рабочего ядра")
		}
		rtSpeedSelectMember(t, e, env.groupID, origCurrent)
		externalChecked = true
	}

	// 3. Потеря и возврат состояния/телеметрии подготовленного пути на разрешённом адаптере.
	stateRecoveryChecked := false
	if env.allowed {
		stateFile := "speed-xray.json"
		if core == "mihomo" {
			stateFile = "speed-mihomo.json"
		}
		statePath := filepath.Join(config.Default().DataDir, stateFile)
		bakPath := statePath + ".rtbak"
		if err := os.Rename(statePath, bakPath); err == nil {
			restoredFile := false
			t.Cleanup(func() {
				if !restoredFile {
					_ = os.Rename(bakPath, statePath)
				}
			})
			lostSnap := rtSpeedSnapshot(t, e.p)
			if n, ok := rtSpeedFindCatalogNode(lostSnap, env.activeRef); !ok || n.Availability.Available || n.Availability.Reason != speedtest.ReasonMeasurementPathMissing {
				t.Fatalf("потеря %s не закрыла путь с measurement_path_missing: %+v", stateFile, n.Availability)
			}
			rtSpeedVerifyDeniedNode(t, e, env.activeRef, speedtest.ReasonMeasurementPathMissing)
			if err := os.Rename(bakPath, statePath); err != nil {
				t.Fatalf("возврат %s: %v", stateFile, err)
			}
			restoredFile = true
			routertest.WaitCond(t, 10*time.Second, "восстановление подготовленного пути после возврата состояния", func() bool {
				s := rtSpeedSnapshot(t, e.p)
				n, ok := rtSpeedFindCatalogNode(s, env.activeRef)
				return ok && n.Availability.Available
			})
			rtSpeedSetNodeURL(t, e, rtSpeedNodeURL(input))
			var recDone speedtest.Snapshot
			for attempt := 1; attempt <= 2; attempt++ {
				recStart := rtSpeedStartScope(t, e, speedtest.Request{Scope: speedtest.ScopeNode, Node: env.activeRef, Confirmed: true})
				recDone = rtSpeedWaitTimeout(t, e, recStart.BatchID, 60*time.Second)
				if recDone.Batch != nil && recDone.Batch.State == "completed" {
					break
				}
				if attempt == 1 && recDone.Batch != nil && recDone.Batch.State == "failed" &&
					len(recDone.Batch.Rows) == 1 && recDone.Batch.Rows[0].Reason == "timeout" {
					t.Logf("повтор узлового замера после одиночного таймаута внешнего узла")
					continue
				}
				break
			}
			if recDone.Batch == nil || recDone.Batch.State != "completed" {
				t.Fatalf("замер после восстановления состояния не прошёл: %+v", recDone.Batch)
			}
			stateRecoveryChecked = true
		}
	}

	// 4. Перезапуск панели той же версии, reopen настроек и результатов.
	old := rtPanelCurrent(t, e.p)
	restart := rtPanelRestart(t, e.p, old, nil)
	rtPanelRestartVerdict(t, old, restart, "перезапуск панели в active-core failures_recovery")
	reopened := rtSpeedSnapshot(t, e.p)
	if reopened.Settings.DirectURL != input.DirectURL || reopened.Heavy.Kind != "" {
		t.Fatalf("после перезапуска панели настройки или допуск не восстановились: settings=%+v heavy=%+v", reopened.Settings, reopened.Heavy)
	}
	if dr, ok := rtSpeedFindResult(reopened.Results, speedtest.Direct); !ok || dr.Status != "ok" {
		t.Fatal("после перезапуска панели потерян прежний direct результат")
	}
	if next, _ := rtRstKernelPIDs(core); !slices.Equal(pidsBefore, next) || !reflect.DeepEqual(selBefore, rtSpeedSelection(t, e)) {
		t.Fatal("перезапуск панели затронул рабочее ядро или выбор клиента")
	}
	if env.allowed {
		// Новый процесс панели имеет новый токен владельца — прежний подготовленный путь
		// обязан оставаться закрытым; после прогрева кэша статуса ядра причина — measurement_path_missing.
		if n, ok := rtSpeedFindCatalogNode(reopened, env.activeRef); !ok || n.Availability.Available {
			t.Fatalf("после перезапуска панели старый путь остался открыт: %+v", n.Availability)
		}
		routertest.WaitCond(t, 15*time.Second, "причина measurement_path_missing после прогрева статуса ядра", func() bool {
			s := rtSpeedSnapshot(t, e.p)
			n, ok := rtSpeedFindCatalogNode(s, env.activeRef)
			if !ok || n.Availability.Available {
				t.Fatalf("после перезапуска панели старый путь открылся без Apply: %+v", n.Availability)
			}
			return n.Availability.Reason == speedtest.ReasonMeasurementPathMissing
		})
		rtSpeedVerifyDeniedNode(t, e, env.activeRef, speedtest.ReasonMeasurementPathMissing)
	} else {
		rtSpeedCheckRegistry(t, reopened, core)
		if env.activeRef != "" {
			rtSpeedVerifyDeniedNode(t, e, env.activeRef, env.adapter.Reason)
		}
	}
	// После перезапуска direct остаётся рабочим.
	afterDirect := rtSpeedStart(t, e)
	if st := rtSpeedWaitTimeout(t, e, afterDirect.BatchID, 30*time.Second).Batch.State; st != "completed" {
		t.Fatalf("direct после перезапуска панели: %s", st)
	}

	// 5. Независимый клиент и обычный учёт после cleanup.
	clientAfter := "no_proxy_fixture"
	ordinaryAfter := "not_exercised"
	if input.MainProxy != "" {
		groupLimitID, allLimitID := rtSpeedCreateControlLimits(t, e, env.groupID)
		g0, _, _ := rtSpeedLimitUsed(t, e, groupLimitID)
		a0, _, _ := rtSpeedLimitUsed(t, e, allLimitID)
		if n, _, err := rtSpeedFetchViaProxy(input.MainProxy, rtSpeedNodeURL(input), 256<<10, 15*time.Second); err != nil || n == 0 {
			t.Fatalf("независимый клиент после cleanup не прошёл: %v", err)
		}
		clientAfter = "ok"
		retriedAfter := false
		startedAfter := time.Now()
		if !rtRtPoll(30*time.Second, func() bool {
			gNow, _, _ := rtSpeedLimitUsed(t, e, groupLimitID)
			aNow, _, _ := rtSpeedLimitUsed(t, e, allLimitID)
			if gNow > g0 && aNow > a0 {
				return true
			}
			if !retriedAfter && time.Since(startedAfter) >= 11*time.Second {
				retriedAfter = true
				_, _, _ = rtSpeedFetchViaProxy(input.MainProxy, rtSpeedNodeURL(input), 128<<10, 10*time.Second)
			}
			return false
		}) {
			t.Fatal("обычный учёт клиента не восстановился после cleanup")
		}
		ordinaryAfter = "true"
	}

	t.Logf("FACT adapter=%s core=%s state=%s version=%q failures_recovery=ok positive_coverage=%v external_select=%v state_recovery=%v panel_restart=ok direct_after_restart=ok client_after=%s ordinary_quota_after=%s pid_stable=true selection_stable=true reason=%s",
		core, core, env.adapter.State, version, env.allowed, externalChecked, stateRecoveryChecked, clientAfter, ordinaryAfter, env.adapter.Reason)
}

// rtSpeedActiveRestart выполняется как подтест TestRouterPanelRestartWithOpenStreams/speedtest_active_restart.
// Ядро читается из API панели, чтобы канарейка области server не зависела от метки CoreSpecific.
func rtSpeedActiveRestart(t *testing.T) {
	e := rtNewSrc(t)
	core := rtSpeedActiveKernelFromAPI(t, e)
	input := rtReadSpeedInput(t, core)
	before := rtSpeedSnapshot(t, e.p)
	t.Cleanup(func() { rtSpeedRestoreSettings(t, e, before.Settings) })

	env := rtSpeedPrepareActivePath(t, e, core, input)
	version := rtSpeedKernelVersion(t, e, core)
	pidsBefore, _ := rtRstKernelPIDs(core)
	if len(pidsBefore) != 1 {
		t.Fatalf("рабочее ядро %s не определено: %v", core, pidsBefore)
	}
	selBefore := rtSpeedSelection(t, e)

	// Базовый завершённый direct результат до перезапуска панели.
	rtSpeedSet(t, e, input.DirectURL)
	baseStart := rtSpeedStart(t, e)
	baseDone := rtSpeedWaitTimeout(t, e, baseStart.BatchID, 30*time.Second)
	if baseDone.Batch == nil || baseDone.Batch.State != "completed" {
		t.Fatalf("direct до перезапуска: %+v", baseDone.Batch)
	}
	baseDirect, ok := rtSpeedFindResult(baseDone.Results, speedtest.Direct)
	if !ok || baseDirect.Status != "ok" {
		t.Fatal("нет завершённого direct результата до перезапуска")
	}

	_, closeStream := e.rtRtProxiesEvents(t)
	defer closeStream()

	if !env.allowed {
		// Закрытый адаптер: подтверждаем отказ до и после перезапуска, сохранение direct
		// и не выдаём это за положительное восстановление узла.
		if env.activeRef != "" {
			rtSpeedVerifyDeniedNode(t, e, env.activeRef, env.adapter.Reason)
		}
		old := rtPanelCurrent(t, e.p)
		restart := rtPanelRestart(t, e.p, old, nil)
		rtPanelRestartVerdict(t, old, restart, "перезапуск панели при закрытом адаптере замера")
		restored := rtSpeedSnapshot(t, e.p)
		rtSpeedCheckRegistry(t, restored, core)
		if restored.Settings.DirectURL != input.DirectURL || restored.Heavy.Kind != "" {
			t.Fatalf("настройки или допуск после перезапуска при закрытом адаптере: %+v", restored.Heavy)
		}
		if dr, ok := rtSpeedFindResult(restored.Results, speedtest.Direct); !ok || dr.Status != "ok" || dr.Fingerprint != baseDirect.Fingerprint {
			t.Fatal("после перезапуска потерян прежний direct результат")
		}
		if env.activeRef != "" {
			rtSpeedVerifyDeniedNode(t, e, env.activeRef, env.adapter.Reason)
		}
		if next, _ := rtRstKernelPIDs(core); !slices.Equal(pidsBefore, next) || !reflect.DeepEqual(selBefore, rtSpeedSelection(t, e)) {
			t.Fatal("перезапуск панели затронул рабочее ядро или выбор")
		}
		nextDirect := rtSpeedStart(t, e)
		if st := rtSpeedWaitTimeout(t, e, nextDirect.BatchID, 30*time.Second).Batch.State; st != "completed" {
			t.Fatalf("direct после перезапуска: %s", st)
		}
		t.Logf("FACT subtest=speedtest_active_restart adapter=%s core=%s state=%s version=%q node_recovery=not-supported positive_coverage=false unavailable_preserved=true direct_preserved=true direct_after_restart=ok pid_stable=true selection_stable=true reason=%s",
			core, core, env.adapter.State, version, env.adapter.Reason)
		return
	}

	// Разрешённый адаптер: прерываем настоящий active-core замер узла перезапуском панели.
	rtSpeedSetNodeURL(t, e, input.CancelURL)
	old := rtPanelCurrent(t, e.p)
	job := rtSpeedStartScope(t, e, speedtest.Request{
		Scope:     speedtest.ScopeNode,
		Node:      env.activeRef,
		Confirmed: true,
	})
	restart := rtPanelRestart(t, e.p, old, nil)
	rtPanelRestartVerdict(t, old, restart, "прерван active-core замер узла")
	restored := rtSpeedSnapshot(t, e.p)
	if restored.Settings.DirectURL != input.DirectURL || restored.Settings.NodeURL != input.CancelURL ||
		restored.Heavy.Kind != "" || restored.Batch == nil || restored.Batch.ID != job.BatchID {
		t.Fatalf("после перезапуска не восстановлены настройки/пачка узла: settings=%+v heavy=%+v batch=%+v", restored.Settings, restored.Heavy, restored.Batch)
	}
	if restored.Batch.State != "interrupted" && restored.Batch.State != "completed" {
		t.Fatalf("неожиданное состояние пачки узла после перезапуска: %s", restored.Batch.State)
	}
	if restored.Batch.State == "interrupted" {
		nr, ok := rtSpeedFindResult(restored.Results, env.activeRef)
		if !ok || nr.Status != "interrupted" || nr.Mbps != nil || nr.QuotaAccounting == speedtest.QuotaExcluded {
			t.Fatalf("прерванный перезапуском результат узла нарушил контракт: %+v", nr)
		}
	}
	if dr, ok := rtSpeedFindResult(restored.Results, speedtest.Direct); !ok || dr.Status != "ok" || dr.Fingerprint != baseDirect.Fingerprint {
		t.Fatal("после перезапуска во время узлового замера потерян прежний direct результат")
	}
	if next, _ := rtRstKernelPIDs(core); !slices.Equal(pidsBefore, next) || !reflect.DeepEqual(selBefore, rtSpeedSelection(t, e)) {
		t.Fatal("перезапуск панели во время узлового замера затронул рабочее ядро или выбор")
	}
	// После перезапуска старый подготовленный путь не принимается без нового штатного Apply.
	if n, ok := rtSpeedFindCatalogNode(restored, env.activeRef); !ok || n.Availability.Available {
		t.Fatalf("старый путь остался доступен после перезапуска панели: %+v", n.Availability)
	}
	routertest.WaitCond(t, 15*time.Second, "причина measurement_path_missing после прогрева статуса ядра", func() bool {
		s := rtSpeedSnapshot(t, e.p)
		n, ok := rtSpeedFindCatalogNode(s, env.activeRef)
		if !ok || n.Availability.Available {
			t.Fatalf("старый путь открылся после перезапуска панели без Apply: %+v", n.Availability)
		}
		return n.Availability.Reason == speedtest.ReasonMeasurementPathMissing
	})
	rtSpeedVerifyDeniedNode(t, e, env.activeRef, speedtest.ReasonMeasurementPathMissing)
	nextDirect := rtSpeedStart(t, e)
	if st := rtSpeedWaitTimeout(t, e, nextDirect.BatchID, 30*time.Second).Batch.State; st != "completed" {
		t.Fatalf("direct после перезапуска панели: %s", st)
	}
	t.Logf("FACT subtest=speedtest_active_restart adapter=%s core=%s state=%s version=%q batch_state=%s positive_coverage=true direct_preserved=true direct_after_restart=ok pid_stable=true selection_stable=true",
		core, core, env.adapter.State, version, restored.Batch.State)
}
