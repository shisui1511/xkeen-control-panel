//go:build router

// router-area: dns

package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"gopkg.in/yaml.v3"

	"github.com/shisui1511/xkeen-control-panel/internal/config"
	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/dnstakeover"
)

// Включение и выключение перехвата DNS роутера на настоящей панели устройства
// (DNSF-02, DNSF-03): POST /api/configlayer/dns/enable|disable, ход транзакции в
// GET /api/configlayer/dns. Вердикт — факты устройства: кто держит порт 53
// (/proc), ответ DNS через 127.0.0.1:53, слушатель панели в файлах ядра,
// override в рабочей конфигурации прошивки, строка proxy_dns init-скрипта XKeen.
// Подготовка: подписка стенда в источниках, маршрутизация и
// DNS-секция активного ядра у панели, группа «Прокси» с узлами подписки. Стенд
// возвращается в t.Cleanup при любом исходе: перехват выключен, override как до
// теста, взятое отпущено, подписка удалена, черновик сброшен. Адреса и имена узлов
// в журнал теста не попадают.

const (
	rtDNSEnable   = rtDNSBase + "/enable"
	rtDNSDisable  = rtDNSBase + "/disable"
	rtDNSKeepPath = rtDNSBase + "/keep"
	// rtDNSStateWait — сколько ждать конца транзакции перехвата.
	rtDNSStateWait = 180 * time.Second
	// rtDNSXrayListenerFile — файл слушателя :53 панели в каталоге Xray (148-11).
	rtDNSXrayListenerFile = "03_inbounds.xcp-dns.json"
	// rtDNSOverrideLine — строка override в рабочей конфигурации прошивки.
	rtDNSOverrideLine = "opkg dns-override"
	// rtDNSProxyGroup — группа-цель перехвата по умолчанию (D-09).
	rtDNSProxyGroup = "Прокси"
)

// rtDNSNdmcErr выполняет константную команду прошивки без оболочки и возвращает ошибку.
func rtDNSNdmcErr(cmd string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	stdout, stderr, code := routertest.Exec(ctx, "ndmc", "-c", cmd)
	if code != 0 {
		return "", fmt.Errorf("ndmc -c %q: код %d: %s", cmd, code, strings.TrimSpace(stderr))
	}
	return stdout, nil
}

// rtDNSNdmc выполняет константную команду прошивки без оболочки.
func rtDNSNdmc(t *testing.T, cmd string) string {
	t.Helper()
	stdout, err := rtDNSNdmcErr(cmd)
	if err != nil {
		t.Fatal(err)
	}
	return stdout
}

// rtDNSOverrideOnErr читает override из рабочей конфигурации прошивки без t.Fatal.
func rtDNSOverrideOnErr() (bool, error) {
	out, err := rtDNSNdmcErr("show running-config")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(out, "\n") {
		switch strings.TrimSpace(line) {
		case rtDNSOverrideLine, "dns-override":
			return true, nil
		}
	}
	return false, nil
}

// rtDNSOverrideOn читает override из рабочей конфигурации прошивки (строка
// плоская или внутри раздела opkg).
func rtDNSOverrideOn(t *testing.T) bool {
	t.Helper()
	on, err := rtDNSOverrideOnErr()
	if err != nil {
		t.Fatal(err)
	}
	return on
}

// rtDNSKernelHasListener — в файлах ядра есть слушатель :53 панели: у Xray —
// файл входящего перехвата в каталоге конфигурации, у Mihomo — dns.listen на :53
// в профиле панели.
func rtDNSKernelHasListener(kernel string) bool {
	switch kernel {
	case configlayer.KernelXray:
		_, err := os.Stat(filepath.Join(rtRtXrayDir, rtDNSXrayListenerFile))
		return err == nil
	case configlayer.KernelMihomo:
		return rtDNSMihomoFileListens(filepath.Join(rtRtMihomoDir, rtRtPanelProfile))
	}
	return false
}

// rtDNSResolves — имя разрешается через 127.0.0.1:53 (с повторами в окне пробы).
func rtDNSResolves(name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := dnstakeover.Resolve(ctx, name, dnsmessage.TypeA)
	return err == nil
}

// rtDNSFamilyState — состояние общей подготовки семейства DNS, сохраняемое в
// $XCP_RT_WORKDIR/family-dns.json (D-10). URL подписки и узлы сюда не попадают.
type rtDNSFamilyState struct {
	Kernel         string `json:"kernel"`
	OverrideBefore bool   `json:"override_before"`
	SubID          string `json:"sub_id"`
	RoutingTaken   bool   `json:"routing_taken"`
	XrayDNSTaken   bool   `json:"xray_dns_taken"`
	Level2On       bool   `json:"level2_on"`
}

var (
	rtDNSTargetKernel string
	rtDNSWantOn       bool
	rtDNSFamily       = &routertest.Family{
		Name:    "dns",
		Verify:  rtDNSVerify,
		Prepare: rtDNSPrepareOnce,
		Cleanup: rtDNSCleanupOnce,
	}
)

func init() {
	routertest.RegisterFamily(rtDNSFamily)
}

// rtDNSClient — обёртка поверх routertest.Panel без t.Fatal: используется только
// внутри Verify/Prepare/Cleanup семейства DNS, чтобы Family.Enter мог выполнить
// однократную переподготовку (D-12) и обработать ErrFamilySkip (D-16).
type rtDNSClient struct {
	p *routertest.Panel
}

func (c *rtDNSClient) call(method, path string, in any) (rtSrcResp, error) {
	status, raw, err := c.p.Call(method, path, in)
	if err != nil {
		return rtSrcResp{}, fmt.Errorf("%s %s: %w", method, path, err)
	}
	r := rtSrcResp{Status: status, Raw: raw}
	_ = json.Unmarshal(raw, &r)
	return r, nil
}

func rtDNSObj(r rtSrcResp) (map[string]any, error) {
	var m map[string]any
	if err := json.Unmarshal(r.Data, &m); err != nil {
		return nil, fmt.Errorf("data ответа %d не объект: %w", r.Status, err)
	}
	return m, nil
}

func (c *rtDNSClient) getObj(path string) (map[string]any, error) {
	r, err := c.call(http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if r.Status != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %d %s", path, r.Status, r.Code)
	}
	return rtDNSObj(r)
}

func (c *rtDNSClient) revision() (int64, error) {
	m, err := c.getObj(rtSourcesBase)
	if err != nil {
		return 0, err
	}
	rev, _ := m["draft_revision"].(float64)
	return int64(rev), nil
}

func (c *rtDNSClient) rtRevision() (int64, error) {
	m, err := c.getObj(rtRoutingBase)
	if err != nil {
		return 0, err
	}
	rev, _ := m["revision"].(float64)
	return int64(rev), nil
}

func (c *rtDNSClient) resetDraft() error {
	rev, err := c.revision()
	if err != nil {
		return err
	}
	r, err := c.call(http.MethodPost, "/api/configlayer/draft/reset", map[string]int64{"revision": rev})
	if err != nil {
		return err
	}
	if r.Status != http.StatusOK {
		return fmt.Errorf("сброс черновика: %d %s", r.Status, r.Code)
	}
	return nil
}

func (c *rtDNSClient) draftChanges() (int, error) {
	m, err := c.getObj("/api/configlayer/state")
	if err != nil {
		return 0, err
	}
	n, _ := m["draft_changes"].(float64)
	return int(n), nil
}

func (c *rtDNSClient) applyView() (map[string]any, error) {
	m, err := c.getObj("/api/configlayer/state")
	if err != nil {
		return nil, err
	}
	apply, _ := m["apply"].(map[string]any)
	if apply == nil {
		return nil, errors.New("в состоянии слоя нет apply")
	}
	return apply, nil
}

func (c *rtDNSClient) waitIdle() error {
	deadline := time.Now().Add(rtRstApplyTimeout)
	calm := 0
	for calm < 3 {
		if time.Now().After(deadline) {
			return fmt.Errorf("фоновое применение не закончилось за %v", rtRstApplyTimeout)
		}
		a, err := c.applyView()
		if err != nil {
			return err
		}
		if running, _ := a["running"].(bool); running {
			calm = 0
		} else {
			calm++
		}
		time.Sleep(time.Second)
	}
	return nil
}

func (c *rtDNSClient) startApply() (map[string]any, error) {
	before, err := c.applyView()
	if err != nil {
		return nil, err
	}
	r, err := c.call(http.MethodPost, "/api/configlayer/apply", nil)
	if err != nil {
		return nil, err
	}
	if r.Status != http.StatusOK {
		return nil, fmt.Errorf("POST /api/configlayer/apply: %d %s %.600s%s", r.Status, r.Code, r.Data, rtRstApplyIssues(r))
	}
	obj, err := rtDNSObj(r)
	if err != nil {
		return nil, err
	}
	if started, _ := obj["started"].(bool); !started {
		return nil, fmt.Errorf("POST /api/configlayer/apply: started=false: %.200s", r.Data)
	}
	return before, nil
}

func (c *rtDNSClient) waitApply(before map[string]any) (map[string]any, error) {
	prev, _ := json.Marshal(before)
	start := time.Now()
	seen := false
	for {
		a, err := c.applyView()
		if err != nil {
			return nil, err
		}
		if running, _ := a["running"].(bool); running {
			seen = true
		} else if a["result"] != nil {
			cur, _ := json.Marshal(a)
			if seen || string(cur) != string(prev) || time.Since(start) > 5*time.Second {
				return a, nil
			}
		}
		if time.Since(start) > rtRstApplyTimeout {
			return nil, fmt.Errorf("итог применения не получен за %v: %s", rtRstApplyTimeout, rtRstDescribe(a))
		}
		time.Sleep(time.Second)
	}
}

func (c *rtDNSClient) applyOK(label string) error {
	before, err := c.startApply()
	if err != nil {
		return err
	}
	a, err := c.waitApply(before)
	if err != nil {
		return err
	}
	if ok, code := rtRstResult(a); !ok {
		return fmt.Errorf("«Применить» (%s): код %q: %s", label, code, rtRstDescribe(a))
	}
	return nil
}

func (c *rtDNSClient) dnsWaitDone() (map[string]any, error) {
	deadline := time.Now().Add(rtDNSStateWait)
	for {
		v, err := c.getObj(rtDNSBase)
		if err != nil {
			return nil, err
		}
		if st, _ := v["state"].(string); st != "applying" {
			return v, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("транзакция перехвата не закончилась за %v: шаги %v", rtDNSStateWait, v["steps"])
		}
		time.Sleep(time.Second)
	}
}

func (c *rtDNSClient) dnsDisableBusyLoop() (rtSrcResp, error) {
	deadline := time.Now().Add(90 * time.Second)
	for {
		r, err := c.call(http.MethodPost, rtDNSDisable, map[string]any{})
		if err != nil {
			return rtSrcResp{}, err
		}
		if r.Status != http.StatusConflict || r.Code != "busy" || time.Now().After(deadline) {
			return r, nil
		}
		time.Sleep(3 * time.Second)
		if _, err := c.dnsWaitDone(); err != nil {
			return rtSrcResp{}, err
		}
	}
}

func (c *rtDNSClient) dnsEnsureOff() error {
	v, err := c.dnsWaitDone()
	if err != nil {
		return err
	}
	if st, _ := v["state"].(string); st == "window" {
		r, err := c.call(http.MethodPost, rtDNSKeepPath, map[string]any{})
		if err != nil {
			return err
		}
		if r.Status != http.StatusOK && r.Code != "no_window" {
			return fmt.Errorf("подтверждение окна перед выключением: %d %s %s", r.Status, r.Code, r.Detail)
		}
		v, err = c.dnsWaitDone()
		if err != nil {
			return err
		}
	}
	if desired, _ := v["desired"].(bool); !desired {
		return nil
	}
	r, err := c.dnsDisableBusyLoop()
	if err != nil {
		return err
	}
	if r.Status != http.StatusOK {
		return fmt.Errorf("выключение перехвата: %d %s %s", r.Status, r.Code, r.Detail)
	}
	v, err = c.dnsWaitDone()
	if err != nil {
		return err
	}
	if st, _ := v["state"].(string); st != "off" {
		return fmt.Errorf("после выключения state %q, ожидалось off", st)
	}
	return nil
}

func (c *rtDNSClient) subscriptionID() (string, error) {
	m, err := c.getObj(rtSourcesBase)
	if err != nil {
		return "", err
	}
	srcs, _ := m["sources"].([]any)
	for _, it := range srcs {
		src, _ := it.(map[string]any)
		if src["kind"] != "my" {
			id, _ := src["id"].(string)
			return id, nil
		}
	}
	return "", nil
}

func (c *rtDNSClient) hasSubscription(id string) (bool, error) {
	m, err := c.getObj(rtSourcesBase)
	if err != nil {
		return false, err
	}
	srcs, _ := m["sources"].([]any)
	for _, it := range srcs {
		src, _ := it.(map[string]any)
		if sid, _ := src["id"].(string); sid == id {
			return true, nil
		}
	}
	return false, nil
}

func (c *rtDNSClient) myEntryID() (string, error) {
	m, err := c.getObj(rtSourcesBase)
	if err != nil {
		return "", err
	}
	srcs, _ := m["sources"].([]any)
	for _, s := range srcs {
		src, _ := s.(map[string]any)
		if src["kind"] != "my" {
			continue
		}
		nodes, _ := src["nodes"].([]any)
		if len(nodes) > 0 {
			id, _ := nodes[0].(map[string]any)["entry_id"].(string)
			return id, nil
		}
	}
	return "", nil
}

func (c *rtDNSClient) deleteMyNodes() error {
	for {
		id, err := c.myEntryID()
		if err != nil || id == "" {
			return err
		}
		rev, err := c.revision()
		if err != nil {
			return err
		}
		r, err := c.call(http.MethodPost, rtSourcesBase+"/nodes/delete", map[string]any{"revision": rev, "entry_id": id})
		if err != nil {
			return err
		}
		if r.Status != http.StatusOK {
			return fmt.Errorf("nodes/delete: %d %s", r.Status, r.Code)
		}
	}
}

func (c *rtDNSClient) clearDraftSections(sections []string) error {
	for _, section := range sections {
		rev, err := c.revision()
		if err != nil {
			return err
		}
		r, err := c.call(http.MethodPost, "/api/configlayer/draft", map[string]any{
			"revision": rev, "section": section, "value": nil,
		})
		if err != nil {
			return err
		}
		if r.Status != http.StatusOK {
			return fmt.Errorf("удаление секции %s черновика: %d %s", section, r.Status, r.Code)
		}
	}
	return nil
}

func (c *rtDNSClient) purgeRouting() error {
	if err := c.deleteMyNodes(); err != nil {
		return err
	}
	sections := []string{"dns_takeover", "groups", "rules", "probe", "routing"}
	if err := c.clearDraftSections(sections); err != nil {
		return err
	}
	n, err := c.draftChanges()
	if err != nil {
		return err
	}
	if n > 0 {
		if err := c.applyOK("очистка"); err != nil {
			return err
		}
	}
	return c.waitIdle()
}

func (c *rtDNSClient) deleteLeftoverSubs(t testing.TB) error {
	for i := 0; i < 5; i++ {
		id, err := c.subscriptionID()
		if err != nil || id == "" {
			return err
		}
		t.Logf("подготовка перехвата: удаляется подписка, оставшаяся от прежнего прогона")
		rev, err := c.revision()
		if err != nil {
			return err
		}
		r, err := c.call(http.MethodPost, rtSourcesBase+"/delete", map[string]any{"revision": rev, "id": id})
		if err != nil {
			return err
		}
		if r.Status != http.StatusOK {
			return fmt.Errorf("удаление оставшейся подписки: %d %s", r.Status, r.Code)
		}
	}
	return nil
}

func (c *rtDNSClient) addSubscription(subURL string) (string, error) {
	pv, err := c.call(http.MethodPost, rtSourcesBase+"/preview", map[string]any{"text": subURL})
	if err != nil {
		return "", err
	}
	if pv.Status != http.StatusOK {
		return "", fmt.Errorf("sources/preview: %d %s", pv.Status, pv.Code)
	}
	obj, err := rtDNSObj(pv)
	if err != nil {
		return "", err
	}
	token, _ := obj["token"].(string)
	rev, err := c.revision()
	if err != nil {
		return "", err
	}
	add, err := c.call(http.MethodPost, rtSourcesBase+"/add", map[string]any{"revision": rev, "token": token})
	if err != nil {
		return "", err
	}
	if add.Status != http.StatusOK {
		return "", fmt.Errorf("sources/add: %d %s", add.Status, add.Code)
	}
	subID, err := c.subscriptionID()
	if err != nil {
		return "", err
	}
	if subID == "" {
		return "", errors.New("подписки стенда нет в источниках после добавления")
	}
	return subID, nil
}

func (c *rtDNSClient) coresOwner(kernel string) (string, error) {
	r, err := c.call(http.MethodGet, "/api/configlayer/cores?kernel="+kernel, nil)
	if err != nil {
		return "", err
	}
	if r.Status != http.StatusOK {
		return "", fmt.Errorf("GET /api/configlayer/cores?kernel=%s: %d %s", kernel, r.Status, r.Code)
	}
	var view struct {
		Sections []struct {
			ID    string `json:"id"`
			Owner string `json:"owner"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(r.Data, &view); err != nil {
		return "", fmt.Errorf("секции ядра %s: %w", kernel, err)
	}
	for _, sec := range view.Sections {
		if sec.ID == "dns" {
			return sec.Owner, nil
		}
	}
	return "", fmt.Errorf("у ядра %s нет секции dns", kernel)
}

func (c *rtDNSClient) coresPost(path string, body map[string]any) (rtSrcResp, error) {
	rev, err := c.revision()
	if err != nil {
		return rtSrcResp{}, err
	}
	body["revision"] = rev
	return c.call(http.MethodPost, rtCoresBase+path, body)
}

func rtDNSExtractBlocks(v map[string]any) []string {
	list, _ := v["blocks"].([]any)
	codes := make([]string, 0, len(list))
	for _, it := range list {
		if code, ok := it.(string); ok && code != "" {
			codes = append(codes, code)
		}
	}
	return codes
}

// rtDNSCheckBlocks проверяет блокировки включения перехвата по D-16:
// при skipOnKernel=true блокировки ядра (stopped, conflict) возвращают ErrFamilySkip,
// прочие блокировки (draft, section, routing, group, busy, window) — обычную ошибку.
func rtDNSCheckBlocks(v map[string]any, skipOnKernel bool) error {
	codes := rtDNSExtractBlocks(v)
	if len(codes) == 0 {
		return nil
	}
	if skipOnKernel {
		for _, code := range codes {
			if code == "stopped" || code == "conflict" {
				return fmt.Errorf("%w: блокировка ядра %v", routertest.ErrFamilySkip, codes)
			}
		}
	}
	return fmt.Errorf("блокировки включения %v", codes)
}

// rtDNSVerify проверяет готовность общей подготовки Уровня 1 только GET-запросами (D-10).
func rtDNSVerify(t testing.TB) error {
	var st rtDNSFamilyState
	ok, err := routertest.ReadFamilyState(t, "dns", &st)
	if err != nil {
		return err
	}
	if !ok || st.Kernel != rtDNSTargetKernel || st.SubID == "" {
		return fmt.Errorf("состояние family-dns.json не подходит: ok=%v kernel=%q/%q sub=%q", ok, st.Kernel, rtDNSTargetKernel, st.SubID)
	}
	c := &rtDNSClient{p: routertest.NewPanelNoStop(t)}
	if has, err := c.hasSubscription(st.SubID); err != nil || !has {
		return fmt.Errorf("подписка %s отсутствует: err=%v", st.SubID, err)
	}
	if n, err := c.draftChanges(); err != nil || n != 0 {
		return fmt.Errorf("черновик не чист: changes=%d err=%v", n, err)
	}
	if owner, err := c.coresOwner(st.Kernel); err != nil || owner != "panel" {
		return fmt.Errorf("владелец DNS-секции %s = %q (ожидалась panel): err=%v", st.Kernel, owner, err)
	}
	return rtDNSVerifyRoutingAndState(c, st)
}

func rtDNSVerifyRoutingAndState(c *rtDNSClient, st rtDNSFamilyState) error {
	rtView, err := c.getObj(rtRoutingBase)
	if err != nil {
		return err
	}
	if rtRtFindGroup(rtView, rtDNSProxyGroup) == nil {
		return fmt.Errorf("нет группы %q в маршрутизации", rtDNSProxyGroup)
	}
	dnsView, err := c.getObj(rtDNSBase)
	if err != nil {
		return err
	}
	if err := rtDNSCheckBlocks(dnsView, true); err != nil {
		return err
	}
	state, _ := dnsView["state"].(string)
	desired, _ := dnsView["desired"].(bool)
	if rtDNSWantOn {
		if state == "on" {
			owner := dnstakeover.PortOwner()
			if desired && st.Level2On && owner.Kind == dnstakeover.OwnerKernel && owner.Kernel == st.Kernel {
				return nil
			}
			return fmt.Errorf("состояние перехвата on не готово для уровня 2: desired=%v level2=%v port53=%q/%q",
				desired, st.Level2On, owner.Kind, owner.Kernel)
		}
		if state == "off" {
			return nil
		}
		return fmt.Errorf("состояние перехвата %q, для уровня 2 ожидалось on или off", state)
	}
	if state == "on" && st.Level2On {
		return nil
	}
	if state != "off" {
		return fmt.Errorf("состояние перехвата %q, ожидалось off", state)
	}
	return nil
}

func rtDNSResetBeforePrepare(t testing.TB, c *rtDNSClient) error {
	if err := c.resetDraft(); err != nil {
		return err
	}
	if err := c.waitIdle(); err != nil {
		return err
	}
	if err := c.dnsEnsureOff(); err != nil {
		return err
	}
	if err := c.purgeRouting(); err != nil {
		return err
	}
	if err := c.deleteLeftoverSubs(t); err != nil {
		return err
	}
	n, err := c.draftChanges()
	if err != nil {
		return err
	}
	if n > 0 {
		return c.applyOK("подготовка перехвата: оставшаяся подписка")
	}
	return nil
}

func rtDNSTakeRoutingAndSection(c *rtDNSClient, kernel string) (bool, error) {
	rtRev, err := c.rtRevision()
	if err != nil {
		return false, err
	}
	take, err := c.call(http.MethodPost, rtRoutingBase+"/take", map[string]int64{"revision": rtRev})
	if err != nil {
		return false, err
	}
	if take.Status != http.StatusOK {
		return false, fmt.Errorf("routing/take: %d %s", take.Status, take.Code)
	}
	if kernel != configlayer.KernelXray {
		return false, nil
	}
	r, err := c.coresPost("/take", map[string]any{"kernel": "xray", "sections": []string{"dns"}, "ack_comments": true})
	if err != nil {
		return false, err
	}
	if r.Status != http.StatusOK {
		return false, fmt.Errorf("take dns (xray): %d %s", r.Status, r.Code)
	}
	return true, nil
}

// rtDNSCheckKernelBlocks заранее отсекает штатные блокировки ядра (stopped, conflict)
// до сброса стенда, добавления подписки и записи family-dns.json (D-16).
func rtDNSCheckKernelBlocks(c *rtDNSClient) error {
	dnsView, err := c.getObj(rtDNSBase)
	if err != nil {
		return nil
	}
	for _, code := range rtDNSExtractBlocks(dnsView) {
		if code == "stopped" || code == "conflict" {
			return fmt.Errorf("%w: блокировка ядра [%s]", routertest.ErrFamilySkip, code)
		}
	}
	return nil
}

// rtDNSPrepareOnce выполняет идемпотентную подготовку Уровня 1 семейства DNS (D-10, D-12, D-16).
func rtDNSPrepareOnce(t testing.TB) error {
	subURL := os.Getenv("XCP_RT_SUBSCRIPTION_URL")
	if subURL == "" {
		return fmt.Errorf("%w: нет XCP_RT_SUBSCRIPTION_URL: группе-цели нужен узел подписки стенда", routertest.ErrFamilySkip)
	}
	kernel := rtDNSTargetKernel
	if kernel == "" {
		return errors.New("целевое ядро семейства DNS не задано")
	}
	c := &rtDNSClient{p: routertest.NewPanelNoStop(t)}
	if err := rtDNSCheckKernelBlocks(c); err != nil {
		return err
	}
	if err := rtDNSResetBeforePrepare(t, c); err != nil {
		return err
	}
	overrideBefore, err := rtDNSOverrideOnErr()
	if err != nil {
		return err
	}
	subID, err := c.addSubscription(subURL)
	if err != nil {
		return err
	}
	xrayDNSTaken, err := rtDNSTakeRoutingAndSection(c, kernel)
	if err != nil {
		return err
	}
	st := rtDNSFamilyState{
		Kernel:         kernel,
		OverrideBefore: overrideBefore,
		SubID:          subID,
		RoutingTaken:   true,
		XrayDNSTaken:   xrayDNSTaken,
		Level2On:       false,
	}
	if err := routertest.WriteFamilyState(t, "dns", st); err != nil {
		return err
	}
	return rtDNSFinalizePrepare(c, kernel)
}

func rtDNSFinalizePrepare(c *rtDNSClient, kernel string) error {
	if err := c.applyOK("подготовка перехвата DNS"); err != nil {
		return err
	}
	owner, err := c.coresOwner(kernel)
	if err != nil {
		return err
	}
	if owner != "panel" {
		return fmt.Errorf("DNS-секция %s после подготовки у %q, ожидалась panel", kernel, owner)
	}
	rtView, err := c.getObj(rtRoutingBase)
	if err != nil {
		return err
	}
	if rtRtFindGroup(rtView, rtDNSProxyGroup) == nil {
		return fmt.Errorf("после подготовки нет группы %q", rtDNSProxyGroup)
	}
	dnsView, err := c.getObj(rtDNSBase)
	if err != nil {
		return err
	}
	if err := rtDNSCheckBlocks(dnsView, true); err != nil {
		return err
	}
	if st, _ := dnsView["state"].(string); st != "off" {
		return fmt.Errorf("после подготовки state %q, ожидалось off", st)
	}
	return nil
}

func rtDNSLoadCleanupState(t testing.TB, c *rtDNSClient) (rtDNSFamilyState, bool) {
	var st rtDNSFamilyState
	ok, err := routertest.ReadFamilyState(t, "dns", &st)
	if err == nil && ok {
		return st, true
	}
	st.RoutingTaken = true
	if owner, oerr := c.coresOwner(configlayer.KernelXray); oerr == nil && owner == "panel" {
		st.XrayDNSTaken = true
	}
	st.SubID, _ = c.subscriptionID()
	return st, false
}

// rtDNSCleanupOverride восстанавливает opkg dns-override в обе стороны только если
// исходное состояние OverrideBefore известно из family-dns.json.
func rtDNSCleanupOverride(st rtDNSFamilyState, hasState bool) error {
	if !hasState {
		return nil
	}
	on, err := rtDNSOverrideOnErr()
	if err != nil {
		return err
	}
	switch {
	case on && !st.OverrideBefore:
		_, err = rtDNSNdmcErr("no " + rtDNSOverrideLine)
		return err
	case !on && st.OverrideBefore:
		_, err = rtDNSNdmcErr(rtDNSOverrideLine)
		return err
	default:
		return nil
	}
}

func rtDNSCleanupRelease(c *rtDNSClient, st rtDNSFamilyState) []error {
	var errs []error
	if st.XrayDNSTaken {
		if owner, err := c.coresOwner(configlayer.KernelXray); err == nil && owner == "panel" {
			r, rerr := c.coresPost("/release", map[string]any{"kernel": "xray", "section": "dns"})
			if rerr != nil {
				errs = append(errs, rerr)
			} else if r.Status != http.StatusOK {
				errs = append(errs, fmt.Errorf("очистка: release dns (xray): %d %s", r.Status, r.Code))
			}
		}
	}
	if st.RoutingTaken {
		if rtRev, err := c.rtRevision(); err != nil {
			errs = append(errs, err)
		} else if r, rerr := c.call(http.MethodPost, rtRoutingBase+"/release", map[string]int64{"revision": rtRev}); rerr != nil {
			errs = append(errs, rerr)
		} else if r.Status != http.StatusOK {
			errs = append(errs, fmt.Errorf("очистка: routing/release: %d %s", r.Status, r.Code))
		}
	}
	return errs
}

func rtDNSCleanupDeleteSub(c *rtDNSClient, subID string) error {
	if subID == "" {
		var err error
		subID, err = c.subscriptionID()
		if err != nil || subID == "" {
			return err
		}
	} else if has, err := c.hasSubscription(subID); err != nil || !has {
		return err
	}
	rev, err := c.revision()
	if err != nil {
		return err
	}
	r, err := c.call(http.MethodPost, rtSourcesBase+"/delete", map[string]any{"revision": rev, "id": subID})
	if err != nil {
		return err
	}
	if r.Status != http.StatusOK {
		return fmt.Errorf("очистка: удаление подписки: %d %s", r.Status, r.Code)
	}
	return nil
}

// rtDNSCleanupOnce идемпотентно снимает общую подготовку семейства DNS через NewPanelNoStop.
func rtDNSCleanupOnce(t testing.TB) error {
	c := &rtDNSClient{p: routertest.NewPanelNoStop(t)}
	st, hasState := rtDNSLoadCleanupState(t, c)
	var errs []error
	appendErr := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	appendErr(c.waitIdle())
	appendErr(c.resetDraft())
	appendErr(c.dnsEnsureOff())
	appendErr(rtDNSCleanupOverride(st, hasState))
	errs = append(errs, rtDNSCleanupRelease(c, st)...)
	appendErr(rtDNSCleanupDeleteSub(c, st.SubID))
	appendErr(c.clearDraftSections([]string{configlayer.SectionDNSTakeover}))
	if n, err := c.draftChanges(); err != nil {
		appendErr(err)
	} else if n > 0 {
		appendErr(c.applyOK("очистка перехвата DNS"))
	}
	appendErr(c.purgeRouting())
	routertest.RemoveFamilyState(t, "dns")
	return errors.Join(errs...)
}

// rtDNSStand — подготовленный стенд перехвата и то, что надо вернуть.
type rtDNSStand struct {
	e              *rtSrc
	kernel         string
	overrideBefore bool
	subID          string
	routingTaken   bool
	xrayDNSTaken   bool
	leaveOn        bool
}

func rtDNSSetLevel2On(t testing.TB, on bool) error {
	t.Helper()
	var st rtDNSFamilyState
	ok, err := routertest.ReadFamilyState(t, "dns", &st)
	if err != nil {
		return err
	}
	if !ok {
		if on {
			return errors.New("файл состояния family-dns.json отсутствует")
		}
		return nil
	}
	if st.Level2On == on {
		return nil
	}
	st.Level2On = on
	return routertest.WriteFamilyState(t, "dns", st)
}

// rtDNSLeaveOn переводит стенд семейства DNS в состояние Уровня 2 (state=on)
// для следующего теста цепочки, если текущий тест завершился без ошибок (D-11).
// При провале теста сбрасывает флаг, выключает перехват и помечает семейство грязным.
func rtDNSLeaveOn(t *testing.T, s *rtDNSStand) {
	t.Helper()
	if t.Failed() || t.Skipped() {
		s.leaveOn = false
		s.e.with(t).rtDNSEnsureOff()
		_ = rtDNSSetLevel2On(t, false)
		if t.Failed() {
			rtDNSFamily.MarkDirty()
		}
		return
	}
	s.leaveOn = true
	if err := rtDNSSetLevel2On(t, true); err != nil {
		s.leaveOn = false
		t.Errorf("уровень 2 DNS: запись level2_on=true: %v", err)
		s.e.with(t).rtDNSEnsureOff()
		rtDNSFamily.MarkDirty()
	}
}

// rtDNSPrepare обеспечивает общую идемпотентную подготовку Уровня 1 семейства DNS
// для ядра kernel (D-10, D-12, D-16). Без подписки стенда — пропуск: узла для
// группы-цели нет. При выходе из теста сбрасывает только черновик, ждёт простоя
// и выключает перехват (если тест не передал state=on через rtDNSLeaveOn);
// снятие общей подготовки выполняется при выходе из семейства или в
// TestRouterZZFamilyCleanup.
func rtDNSPrepare(t *testing.T, e *rtSrc, kernel string) *rtDNSStand {
	t.Helper()
	if os.Getenv("XCP_RT_SUBSCRIPTION_URL") == "" {
		t.Skip("нет XCP_RT_SUBSCRIPTION_URL: группе-цели нужен узел подписки стенда")
	}
	rtDNSTargetKernel = kernel
	rtDNSWantOn = false
	rtDNSFamily.Enter(t)
	var st rtDNSFamilyState
	ok, err := routertest.ReadFamilyState(t, "dns", &st)
	if err != nil || !ok {
		t.Fatalf("состояние семейства dns не читается после Enter: ok=%v err=%v", ok, err)
	}
	if st.Level2On {
		e.rtDNSEnsureOff()
		if t.Failed() {
			rtDNSFamily.MarkDirty()
			t.Fatalf("сход с уровня 2 DNS: перехват не выключился")
		}
		if cur, _ := e.rtDNSView()["state"].(string); cur != "off" {
			rtDNSFamily.MarkDirty()
			t.Fatalf("сход с уровня 2 DNS: после выключения state %q, ожидалось off", cur)
		}
		if werr := rtDNSSetLevel2On(t, false); werr != nil {
			t.Fatalf("сброс level2_on в family-dns.json: %v", werr)
		}
		st.Level2On = false
	}
	s := &rtDNSStand{
		e:              e,
		kernel:         kernel,
		overrideBefore: st.OverrideBefore,
		subID:          st.SubID,
		routingTaken:   st.RoutingTaken,
		xrayDNSTaken:   st.XrayDNSTaken,
	}
	t.Cleanup(func() {
		c := e.with(t)
		c.rtRstIdle()
		c.resetDraft()
		if !t.Failed() && !t.Skipped() && s.leaveOn {
			return
		}
		c.rtDNSEnsureOff()
		_ = rtDNSSetLevel2On(t, false)
	})
	return s
}

// rtDNSPrepareOn обеспечивает общую подготовку Уровня 2 семейства DNS (state=on)
// для ядра kernel (D-11). Если перехват уже включён предыдущим тестом цепочки
// (Level2On=true, state=on, порт :53 у ядра kernel), повторного включения и
// перезапуска ядра не происходит. Если leaveOn=true и тест завершился без сбоя,
// перехват остаётся в state=on для следующего теста; при сбое или leaveOn=false
// перехват выключается и флаг Level2On снимается.
func rtDNSPrepareOn(t *testing.T, e *rtSrc, kernel string, leaveOn bool) *rtDNSStand {
	t.Helper()
	if os.Getenv("XCP_RT_SUBSCRIPTION_URL") == "" {
		t.Skip("нет XCP_RT_SUBSCRIPTION_URL: группе-цели нужен узел подписки стенда")
	}
	rtDNSTargetKernel = kernel
	rtDNSWantOn = true
	rtDNSFamily.Enter(t)
	var st rtDNSFamilyState
	ok, err := routertest.ReadFamilyState(t, "dns", &st)
	if err != nil || !ok {
		t.Fatalf("состояние семейства dns не читается после Enter: ok=%v err=%v", ok, err)
	}
	s := &rtDNSStand{
		e:              e,
		kernel:         kernel,
		overrideBefore: st.OverrideBefore,
		subID:          st.SubID,
		routingTaken:   st.RoutingTaken,
		xrayDNSTaken:   st.XrayDNSTaken,
		leaveOn:        leaveOn,
	}
	t.Cleanup(func() {
		c := e.with(t)
		c.rtRstIdle()
		c.resetDraft()
		if !t.Failed() && !t.Skipped() && s.leaveOn {
			return
		}
		c.rtDNSEnsureOff()
		_ = rtDNSSetLevel2On(t, false)
		if t.Failed() {
			rtDNSFamily.MarkDirty()
		}
	})
	if cur, _ := e.rtDNSView()["state"].(string); cur == "on" {
		t.Logf("уровень 2 DNS: переиспользовано состояние state=on на %s", kernel)
	} else {
		if e.rtRtDraftChanges() > 0 {
			e.resetDraft()
		}
		e.rtDNSEnableOK()
		if werr := rtDNSSetLevel2On(t, true); werr != nil {
			t.Fatalf("уровень 2 DNS: запись level2_on=true: %v", werr)
		}
	}
	return s
}

// rtDNSSubscriptionID — id первой подписки (не «Моих узлов») в источниках.
func (e *rtSrc) rtDNSSubscriptionID() string {
	e.t.Helper()
	view := e.call(http.MethodGet, rtSourcesBase, nil)
	if view.Status != http.StatusOK {
		e.t.Fatalf("GET %s: %d %s", rtSourcesBase, view.Status, view.Code)
	}
	srcs, _ := view.object(e.t)["sources"].([]any)
	for _, it := range srcs {
		src, _ := it.(map[string]any)
		if src["kind"] != "my" {
			id, _ := src["id"].(string)
			return id
		}
	}
	return ""
}

// rtDNSPost — действие службы перехвата с телом {}.
func (e *rtSrc) rtDNSPost(path string) rtSrcResp {
	e.t.Helper()
	return e.call(http.MethodPost, path, map[string]any{})
}

// rtDNSStart запускает транзакцию (enable или disable) и требует {started:true}.
func (e *rtSrc) rtDNSStart(path string) {
	e.t.Helper()
	r := e.rtDNSPost(path)
	if r.Status != http.StatusOK {
		e.t.Fatalf("POST %s: %d %s %s", path, r.Status, r.Code, r.Detail)
	}
	if started, _ := r.object(e.t)["started"].(bool); !started {
		e.t.Fatalf("POST %s: started=false", path)
	}
}

// rtDNSWaitDone ждёт конца транзакции (state не applying) и возвращает вид.
func (e *rtSrc) rtDNSWaitDone() map[string]any {
	e.t.Helper()
	deadline := time.Now().Add(rtDNSStateWait)
	for {
		v := e.rtDNSView()
		if st, _ := v["state"].(string); st != "applying" {
			return v
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("транзакция перехвата не закончилась за %v: шаги %v", rtDNSStateWait, v["steps"])
		}
		time.Sleep(time.Second)
	}
}

// rtDNSFailure — код и деталь сбоя из вида ("" — сбоя нет).
func rtDNSFailure(v map[string]any) (code, detail string) {
	f, _ := v["failure"].(map[string]any)
	code, _ = f["code"].(string)
	detail, _ = f["detail"].(string)
	return code, detail
}

// rtDNSEnableWindow включает перехват и ждёт окна подтверждения (DNSF-05):
// state window, window.kind=enable; сбой — провал с кодом.
func (e *rtSrc) rtDNSEnableWindow() map[string]any {
	e.t.Helper()
	e.rtDNSStart(rtDNSEnable)
	v := e.rtDNSWaitDone()
	if st, _ := v["state"].(string); st != "window" {
		code, detail := rtDNSFailure(v)
		e.t.Fatalf("после включения state %q, ожидалось window: сбой %q %.300s; шаги %v", st, code, detail, v["steps"])
	}
	if kind, _ := rtDNSWindow(v)["kind"].(string); kind != "enable" {
		e.t.Fatalf("после включения window.kind %q, ожидалось enable: %v", kind, v["window"])
	}
	return v
}

// rtDNSWindow — окно подтверждения из вида (nil — окна нет).
func rtDNSWindow(v map[string]any) map[string]any {
	w, _ := v["window"].(map[string]any)
	return w
}

// rtDNSKeep — «Оставить»: 200 и state on; возвращает вид из ответа.
func (e *rtSrc) rtDNSKeep() map[string]any {
	e.t.Helper()
	r := e.rtDNSPost(rtDNSKeepPath)
	if r.Status != http.StatusOK {
		e.t.Fatalf("POST %s: %d %s %s", rtDNSKeepPath, r.Status, r.Code, r.Detail)
	}
	v := r.object(e.t)
	if st, _ := v["state"].(string); st != "on" {
		e.t.Fatalf("после «Оставить» state %q, ожидалось on", st)
	}
	if w := rtDNSWindow(v); w != nil {
		e.t.Errorf("после «Оставить» окно осталось: %v", w)
	}
	return v
}

// rtDNSEnableOK включает перехват, ждёт окна подтверждения и подтверждает его
// («Оставить»): итог — state on; сбой — провал с кодом.
func (e *rtSrc) rtDNSEnableOK() map[string]any {
	e.t.Helper()
	e.rtDNSEnableWindow()
	return e.rtDNSKeep()
}

// rtDNSEnsureOff выключает перехват, если он включён, и ждёт off. Открытое окно
// подтверждения сначала подтверждается: выключение в окне — 409 window_active.
func (e *rtSrc) rtDNSEnsureOff() {
	e.t.Helper()
	v := e.rtDNSWaitDone()
	if st, _ := v["state"].(string); st == "window" {
		if r := e.rtDNSPost(rtDNSKeepPath); r.Status != http.StatusOK && r.Code != "no_window" {
			e.t.Errorf("подтверждение окна перед выключением: %d %s %s", r.Status, r.Code, r.Detail)
		}
		v = e.rtDNSWaitDone()
	}
	if desired, _ := v["desired"].(bool); !desired {
		return
	}
	// Сразу после перезапуска панели (routertest.RealTime) стартовая сверка службы ещё
	// держит операцию: выключение отвечает 409 busy. Это ожидаемое занятое состояние,
	// а не сбой — повторяем до конца операции.
	var r rtSrcResp
	busyDeadline := time.Now().Add(90 * time.Second)
	for {
		r = e.rtDNSPost(rtDNSDisable)
		if r.Status != http.StatusConflict || r.Code != "busy" || time.Now().After(busyDeadline) {
			break
		}
		time.Sleep(3 * time.Second)
		e.rtDNSWaitDone()
	}
	if r.Status != http.StatusOK {
		e.t.Errorf("выключение перехвата: %d %s %s", r.Status, r.Code, r.Detail)
		return
	}
	if st, _ := e.rtDNSWaitDone()["state"].(string); st != "off" {
		e.t.Errorf("после выключения state %q, ожидалось off", st)
	}
}

// rtDNSExpectOn проверяет действующий перехват: порт 53 держит ядро kernel,
// внешнее имя разрешается через 127.0.0.1:53, проба включения прошла по двум
// группам, в файлах ядра слушатель панели.
func (e *rtSrc) rtDNSExpectOn(v map[string]any, kernel string) {
	e.t.Helper()
	owner, _ := v["owner"].(map[string]any)
	if kind, _ := owner["kind"].(string); kind != "kernel" || owner["kernel"] != kernel {
		e.t.Errorf("владелец :53 %v, ожидалось ядро %s", owner, kernel)
	}
	if got := dnstakeover.PortOwner(); got.Kind != dnstakeover.OwnerKernel || got.Kernel != kernel {
		e.t.Errorf("по /proc порт 53 держит %q/%q, ожидалось ядро %s", got.Kind, got.Kernel, kernel)
	}
	if !rtDNSResolves(dnstakeover.DefaultCheckName) {
		e.t.Error("внешнее имя не разрешается через 127.0.0.1:53 под перехватом")
	}
	lc, _ := v["last_check"].(map[string]any)
	if src, _ := lc["source"].(string); src != "auto" {
		e.t.Errorf("last_check.source %q, ожидалось auto", src)
	}
	groups, _ := lc["groups"].([]any)
	if len(groups) != 2 {
		e.t.Errorf("групп пробы %d, ожидалось две (external, local)", len(groups))
	}
	for _, it := range groups {
		g, _ := it.(map[string]any)
		if ok, _ := g["ok"].(bool); !ok {
			e.t.Errorf("проба %v не прошла: %v", g["label"], g["reason"])
		}
	}
	if !rtDNSKernelHasListener(kernel) {
		e.t.Errorf("в файлах %s нет слушателя :53 панели", kernel)
	}
}

// rtDNSUserServer — сервер «значения пользователя» в подтесте умолчаний: DoH по
// IP, не совпадающий с умолчаниями D-17.
const rtDNSUserServer = "https://9.9.9.9/dns-query"

// rtDNSDoH и rtDNSBootstrap — умолчания перехвата D-17/D-18 (cores.DNSTakeoverDefaults).
var (
	rtDNSDoH       = []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query"}
	rtDNSBootstrap = []string{"1.1.1.1", "8.8.8.8"}
)

// rtDNSServersKey — ключ списка серверов DNS-секции ядра.
func rtDNSServersKey(kernel string) string {
	if kernel == configlayer.KernelMihomo {
		return "nameserver"
	}
	return "servers"
}

// rtDNSSectionForm — форма DNS-секции ядра из вида секций.
func (e *rtSrc) rtDNSSectionForm(kernel string) (form map[string]any, advanced string) {
	e.t.Helper()
	sec := rtCoresSection(e.rtCoresView(kernel), "dns")
	if sec == nil {
		e.t.Fatalf("в виде %s нет секции dns", kernel)
	}
	form, _ = sec["form"].(map[string]any)
	if form == nil {
		form = map[string]any{}
	}
	advanced, _ = sec["advanced"].(string)
	return form, advanced
}

// rtDNSSetSection готовит DNS-секцию ядра к подтесту умолчаний и применяет:
// preset — значения пресета (серверы — локальные адреса пресета), user — свой
// сервер в списке серверов, остальные поля DNS через прокси убраны.
func (e *rtSrc) rtDNSSetSection(kernel, run string) {
	e.t.Helper()
	switch run {
	case "preset":
		r := e.rtCoresPost("/preset", map[string]any{"kernel": kernel, "section": "dns"})
		if r.Status != http.StatusOK {
			e.t.Fatalf("preset dns (%s): %d %s", kernel, r.Status, r.Code)
		}
	case "user":
		form, advanced := e.rtDNSSectionForm(kernel)
		form[rtDNSServersKey(kernel)] = []string{rtDNSUserServer}
		delete(form, "proxy-server-nameserver")
		delete(form, "default-nameserver")
		r := e.rtCoresPost("/save", map[string]any{"kernel": kernel, "section": "dns", "form": form, "advanced": advanced})
		if r.Status != http.StatusOK {
			e.t.Fatalf("save dns (%s): %d %s", kernel, r.Status, r.Code)
		}
	}
	if e.rtRtDraftChanges() > 0 {
		e.rtRtApplyOK("DNS-секция перед включением (" + run + ")")
	}
}

// rtDNSExpectDefaults сверяет форму DNS-секции после включения: preset —
// серверы D-17 (у Mihomo ещё proxy-server-nameserver, default-nameserver и
// enhanced-mode redir-host); user — свой сервер не изменён, а пустой
// proxy-server-nameserver Mihomo дополнен. Черновик закрыт: дописанное слито в него.
func (e *rtSrc) rtDNSExpectDefaults(kernel, run string) {
	e.t.Helper()
	form, _ := e.rtDNSSectionForm(kernel)
	servers := rtDNSMihomoStrings(form[rtDNSServersKey(kernel)])
	switch run {
	case "preset":
		if !slices.Equal(servers, rtDNSDoH) {
			e.t.Errorf("пресет: серверы после включения %v, ожидались умолчания %v", servers, rtDNSDoH)
		}
		if kernel == configlayer.KernelMihomo {
			if got := rtDNSMihomoStrings(form["default-nameserver"]); !slices.Equal(got, rtDNSBootstrap) {
				e.t.Errorf("пресет: default-nameserver %v, ожидалось %v", got, rtDNSBootstrap)
			}
			if got, _ := form["enhanced-mode"].(string); got != "redir-host" {
				e.t.Errorf("пресет: enhanced-mode %q, ожидалось redir-host", got)
			}
		}
	case "user":
		if !slices.Equal(servers, []string{rtDNSUserServer}) {
			e.t.Errorf("значение пользователя изменено включением: серверы %v", servers)
		}
	}
	if kernel == configlayer.KernelMihomo {
		if got := rtDNSMihomoStrings(form["proxy-server-nameserver"]); !slices.Equal(got, rtDNSDoH) {
			e.t.Errorf("%s: proxy-server-nameserver %v, ожидалось %v", run, got, rtDNSDoH)
		}
	}
	if n := e.rtRtDraftChanges(); n != 0 {
		e.t.Errorf("%s: после включения в черновике %d изменений, ожидался закрытый черновик", run, n)
	}
}

// Трасса: подготовка → умолчания секции DNS (пресет и значение пользователя:
// включение → форма → выключение) → POST enable {started} → state on → :53 у
// активного ядра, внешнее имя отвечает через 127.0.0.1:53, проба auto по двум
// группам, слушатель в файлах ядра → выключение: :53 у прошивки, слушателя нет,
// desired=false. Метка ядра: перехват ведёт активное ядро.
func TestRouterDNSEnableDisable(t *testing.T) {
	routertest.Quarantine(t, "dns-enable-disable-probe-external-refused")
	routertest.Slow(t, "включение и выключение перехвата DNS с перезапуском ядра на каждом шаге")
	tg := routertest.CoreSpecific(t)
	kernel := tg.Core
	e := rtNewSrcIn(t, "dns")
	rtDNSPrepare(t, e, kernel)

	t.Run("defaults", func(t *testing.T) {
		for _, run := range []string{"preset", "user"} {
			t.Run(run, func(t *testing.T) {
				c := e.with(t)
				c.rtDNSSetSection(kernel, run)
				c.rtDNSEnableOK()
				t.Cleanup(func() { c.rtDNSEnsureOff() })
				c.rtDNSExpectDefaults(kernel, run)
			})
		}
	})

	start := time.Now().Unix()
	v := e.rtDNSEnableOK()
	t.Cleanup(func() { e.with(t).rtDNSEnsureOff() })
	e.rtDNSExpectOn(v, kernel)

	// Одна запись истории на транзакцию, и последний запуск конвейера — завершающий
	// проход включения, а не отменённый.
	t.Run("one_record", func(t *testing.T) {
		c := e.with(t)
		ok, failed := c.rtDNSHistorySince(start)
		if ok != 1 {
			t.Errorf("успешных записей %s после включения %d, ожидалась одна", "dns_takeover_enable", ok)
		}
		if failed != 0 {
			t.Errorf("неудачных записей dns_takeover* после включения %d, ожидалось 0", failed)
		}
		a := c.rtRstApplyView()
		if trig, _ := a["trigger"].(string); trig != "dns_takeover" {
			t.Errorf("apply.trigger %q, ожидалось dns_takeover", trig)
		}
		if res, _ := rtRstResult(a); !res {
			t.Errorf("apply.result.ok=false: %s", rtRstDescribe(a))
		}
	})

	t.Run("disable", func(t *testing.T) {
		c := e.with(t)
		c.rtDNSStart(rtDNSDisable)
		off := c.rtDNSWaitDone()
		if st, _ := off["state"].(string); st != "off" {
			code, detail := rtDNSFailure(off)
			t.Fatalf("после выключения state %q, ожидалось off: сбой %q %.300s", st, code, detail)
		}
		if desired, _ := off["desired"].(bool); desired {
			t.Error("после выключения desired=true")
		}
		if got := dnstakeover.PortOwner(); got.Kind != dnstakeover.OwnerFirmware {
			t.Errorf("после выключения порт 53 держит %q/%q, ожидалась прошивка", got.Kind, got.Kernel)
		}
		if rtDNSKernelHasListener(kernel) {
			t.Errorf("после выключения в файлах %s остался слушатель :53", kernel)
		}
		if !rtDNSResolves(dnstakeover.DefaultCheckName) {
			t.Error("после выключения прошивка не отвечает через 127.0.0.1:53")
		}
	})

	// D-33: включение из proxy_dns=on снимает второй механизм на :53 — правил XKeen
	// с портом 53 нет, строка proxy_dns выключена.
	t.Run("legacy_off", func(t *testing.T) {
		c := e.with(t)
		rtDNSLegacyOn(t, c)
		c.rtDNSRequireClosedDraft()
		c.rtDNSEnableOK()
		t.Cleanup(func() { c.rtDNSEnsureOff() })
		rtDNSWaitXKeenRules53(t, nil)
		if rtDNSProxyOn(t) {
			t.Error("после включения перехвата proxy_dns остался on")
		}
	})
}

// rtDNSHistorySince считает записи истории действий XKeen с меткой времени не
// раньше since: ok — успешные dns_takeover_enable, failed — неудачные dns_takeover*.
func (e *rtSrc) rtDNSHistorySince(since int64) (ok, failed int) {
	e.t.Helper()
	r := e.call(http.MethodGet, "/api/service/restart-log", nil)
	if r.Status != http.StatusOK {
		e.t.Fatalf("GET /api/service/restart-log: %d", r.Status)
	}
	var entries []struct {
		Timestamp int64  `json:"timestamp"`
		Action    string `json:"action"`
		Success   bool   `json:"success"`
	}
	if err := json.Unmarshal(r.Raw, &entries); err != nil {
		e.t.Fatalf("история действий не разбирается: %v", err)
	}
	for _, en := range entries {
		if en.Timestamp < since || !strings.HasPrefix(en.Action, "dns_takeover") {
			continue
		}
		switch {
		case !en.Success:
			failed++
		case en.Action == "dns_takeover_enable":
			ok++
		}
	}
	return ok, failed
}

// --- перехват XKeen с :53 и гашение процессов --------------------------------

// rtDNSDport53Re — порт 53 в правиле: --dport 53 (и с !) или 53 в списке --dports.
var rtDNSDport53Re = regexp.MustCompile(`--dports?\s+(?:\S*[,:])?53(?:[,:]\S*)?(?:\s|$)`)

// rtDNSXKeenRules53 — правила XKeen с портом 53 (iptables -t nat и -t mangle,
// строки с «xkeen»), с таблицей впереди, отсортированные.
func rtDNSXKeenRules53(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, table := range []string{"nat", "mangle"} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		stdout, stderr, code := routertest.Exec(ctx, "iptables", "-w", "-t", table, "-S")
		cancel()
		if code != 0 {
			t.Fatalf("iptables -t %s: код %d %s", table, code, strings.TrimSpace(stderr))
		}
		for _, line := range strings.Split(stdout, "\n") {
			if strings.Contains(line, "xkeen") && rtDNSDport53Re.MatchString(line) {
				out = append(out, table+": "+strings.TrimSpace(line))
			}
		}
	}
	sort.Strings(out)
	return out
}

// rtDNSWaitXKeenRules53 ждёт, пока набор правил XKeen с портом 53 совпадёт с want
// (XKeen ставит правила уже после возврата запуска); не совпал — провал с обоими
// наборами.
func rtDNSWaitXKeenRules53(t *testing.T, want []string) {
	t.Helper()
	deadline := time.Now().Add(rtCoresLiveRulesWait)
	for {
		got := rtDNSXKeenRules53(t)
		if slices.Equal(got, want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("правила XKeen с :53 за %v не совпали с ожидаемыми:\nесть %q\nожидалось %q", rtCoresLiveRulesWait, got, want)
		}
		time.Sleep(2 * time.Second)
	}
}

// rtDNSXKeen выполняет XKeen с аргументами-константами.
func rtDNSXKeen(t *testing.T, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, stderr, code := routertest.Exec(ctx, config.Default().XKeenBinary, args...)
	if code != 0 {
		t.Fatalf("xkeen %s: код %d %s", strings.Join(args, " "), code, strings.TrimSpace(stderr))
	}
}

// rtDNSLegacyEnable включает старое перенаправление DNS XKeen (proxy_dns=on),
// перезапускает запущенное ядро через API панели и ждёт появления правил XKeen
// с :53. Возврат строки proxy_dns не регистрирует — за него отвечает вызывающий тест.
func rtDNSLegacyEnable(t *testing.T, e *rtSrc) (baseline []string) {
	t.Helper()
	rtDNSXKeen(t, "-dns", "on")
	e.rtDNSServiceControl("restart")
	rtCoresLiveWaitStatus(t)
	deadline := time.Now().Add(rtCoresLiveRulesWait)
	for {
		baseline = rtDNSXKeenRules53(t)
		if len(baseline) > 0 {
			return baseline
		}
		if time.Now().After(deadline) {
			t.Fatalf("no_xkeen_dns_rules: XKeen за %v не построил перехват :53 при proxy_dns=on", rtCoresLiveRulesWait)
		}
		time.Sleep(2 * time.Second)
	}
}

// rtDNSLegacyOn включает старое перенаправление DNS XKeen (proxy_dns=on) и
// перезапускает запущенное ядро через API панели: XKeen строит перехват с :53 при
// старте ядра. baseline — правила XKeen с :53; пусто — находка стенда. t.Cleanup
// возвращает строку и снова перезапускает ядро.
func rtDNSLegacyOn(t *testing.T, e *rtSrc) (baseline []string) {
	t.Helper()
	before := rtDNSProxyOn(t)
	t.Cleanup(func() {
		if before || !rtDNSProxyOn(t) {
			return
		}
		rtDNSXKeen(t, "-dns", "off")
		e.with(t).rtDNSServiceControl("restart")
		rtCoresLiveWaitStatus(t)
	})
	return rtDNSLegacyEnable(t, e)
}

// rtDNSKillWhile — горутина сценария: раз в 10 мс вызывает match и гасит
// найденные PID сигналом SIGKILL (настоящий сбой на роутере: так же процесс
// гасит нехватка памяти). killed — сколько процессов погашено. Горутина
// останавливается в t.Cleanup раньше возврата стенда.
func rtDNSKillWhile(t *testing.T, match func() []int) (killed func() int) {
	t.Helper()
	var n atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			for _, pid := range match() {
				if syscall.Kill(pid, syscall.SIGKILL) == nil {
					n.Add(1)
				}
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		wg.Wait()
	})
	return func() int { return int(n.Load()) }
}

// rtDNSProcArgs — argv процесса; процесса нет — nil.
func rtDNSProcArgs(pid string) []string {
	raw, err := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
	if err != nil || len(raw) == 0 {
		return nil
	}
	return strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
}

// rtDNSArgAfter — значение аргумента после флага flag; нет — "".
func rtDNSArgAfter(args []string, flag string) string {
	for i := 1; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

// rtDNSValidatePIDs — процессы проверки конфигурации ядром kernel (Xray —
// «run -test -confdir», Mihomo — «-t -f»), в проверяемой копии которых есть
// слушатель :53 панели: такой конфиг собирается только при включении перехвата.
func rtDNSValidatePIDs(kernel string) []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var out []int
	for _, ent := range entries {
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || !ent.IsDir() {
			continue
		}
		args := rtDNSProcArgs(ent.Name())
		if len(args) < 2 || filepath.Base(args[0]) != kernel {
			continue
		}
		switch kernel {
		case configlayer.KernelXray:
			dir := rtDNSArgAfter(args, "-confdir")
			if !slices.Contains(args, "-test") || dir == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(dir, rtDNSXrayListenerFile)); err != nil {
				continue
			}
		case configlayer.KernelMihomo:
			file := rtDNSArgAfter(args, "-f")
			if !slices.Contains(args, "-t") || file == "" || !rtDNSMihomoFileListens(file) {
				continue
			}
		default:
			continue
		}
		out = append(out, pid)
	}
	return out
}

// rtDNSMihomoFileListens — в профиле Mihomo dns.listen на :53.
func rtDNSMihomoFileListens(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var top struct {
		DNS struct {
			Listen string `yaml:"listen"`
		} `yaml:"dns"`
	}
	if yaml.Unmarshal(data, &top) != nil {
		return false
	}
	return strings.HasSuffix(strings.TrimSpace(top.DNS.Listen), ":53")
}

// rtDNSKernelFiles — суммы файлов ядра: у Xray — файлы каталога конфигурации, у
// Mihomo — профиль панели.
func rtDNSKernelFiles(t *testing.T, kernel string) map[string]string {
	t.Helper()
	if kernel == configlayer.KernelXray {
		return rtCoresDirSums(t)
	}
	data, err := os.ReadFile(filepath.Join(rtRtMihomoDir, rtRtPanelProfile))
	if err != nil {
		t.Fatalf("профиль панели Mihomo не читается: %v", err)
	}
	return map[string]string{"profile": rtRtSum(data)}
}

// rtDNSStepStatus — статус шага транзакции из вида ("" — шага нет).
func rtDNSStepStatus(v map[string]any, id string) string {
	steps, _ := v["steps"].([]any)
	for _, it := range steps {
		s, _ := it.(map[string]any)
		if s["id"] == id {
			st, _ := s["status"].(string)
			return st
		}
	}
	return ""
}

// rtDNSRequireClosedDraft — черновик закрыт (включение требует его, D-01).
func (e *rtSrc) rtDNSRequireClosedDraft() {
	e.t.Helper()
	if n := e.rtRtDraftChanges(); n != 0 {
		e.t.Fatalf("перед включением в черновике %d изменений, ожидался закрытый черновик", n)
	}
}

// rtDNSEnableFails включает перехват и ждёт сбоя с кодом want (откат выполнен).
func (e *rtSrc) rtDNSEnableFails(want string) map[string]any {
	e.t.Helper()
	e.rtDNSStart(rtDNSEnable)
	v := e.rtDNSWaitDone()
	code, detail := rtDNSFailure(v)
	if st, _ := v["state"].(string); st != "off" || code != want {
		e.t.Fatalf("включение со сбоем: state %q, код %q (%.300s), ожидалось off и %s; шаги %v", st, code, detail, want, v["steps"])
	}
	f, _ := v["failure"].(map[string]any)
	if rb, _ := f["rolled_back"].(bool); !rb {
		e.t.Errorf("сбой %s: rolled_back=false", want)
	}
	return v
}

// rtDNSExpectRestored — после отката: override как до включения, строка
// proxy_dns on и прошивка отвечает. Набор правил XKeen с :53 сверяет сам подтест.
func rtDNSExpectRestored(t *testing.T, overrideBefore bool) {
	t.Helper()
	if got := rtDNSOverrideOn(t); got != overrideBefore {
		t.Errorf("после отката override=%v, до включения был %v", got, overrideBefore)
	}
	if !rtDNSProxyOn(t) {
		t.Error("после отката proxy_dns не вернулся в on")
	}
	if !rtDNSResolves(dnstakeover.DefaultCheckName) {
		t.Error("после отката DNS роутера не отвечает через 127.0.0.1:53")
	}
}

// rtDNSDeadGroup — группа-цель с единственным мёртвым узлом (адрес loopback без
// слушателя), применённая обычным «Применить» как группа перехвата. t.Cleanup
// убирает группу, узел и параметры перехвата тем же «Применить».
func (e *rtSrc) rtDNSDeadGroup(t *testing.T) {
	t.Helper()
	link := rtLinkText(t, "vless_ws")
	re := regexp.MustCompile(`@[^:/?#]+:\d+`)
	if !re.MatchString(link) {
		t.Fatal("в ссылке фикстуры нет адреса с портом")
	}
	e.rtRstAddMyNode(re.ReplaceAllString(link, "@127.0.0.1:"+rtRpClosedPort(t)))
	myID := ""
	view := e.call(http.MethodGet, rtSourcesBase, nil)
	srcs, _ := view.object(t)["sources"].([]any)
	for _, it := range srcs {
		src, _ := it.(map[string]any)
		if src["kind"] == "my" {
			myID, _ = src["id"].(string)
		}
	}
	if myID == "" {
		t.Fatal("источника «Мои узлы» нет после добавления узла")
	}
	save := e.call(http.MethodPost, rtRoutingBase+"/groups/save", map[string]any{
		"revision": e.rtRtRevision(),
		"group": map[string]any{
			"name": "DNS-мёртвая", "mode": "manual",
			"sources": map[string]any{"all": false, "ids": []string{myID}},
			"members": []map[string]string{},
		},
	})
	if save.Status != http.StatusOK {
		t.Fatalf("groups/save: %d %s", save.Status, save.Code)
	}
	gid, _ := save.object(t)["group"].(map[string]any)["id"].(string)
	t.Cleanup(func() {
		c := e.with(t)
		c.rtRstIdle()
		c.rtDNSDraft(map[string]any{"group": "", "zones": []string{}})
		if r := c.call(http.MethodPost, rtRoutingBase+"/groups/delete", map[string]any{"revision": c.rtRtRevision(), "id": gid, "cascade": map[string]any{"mode": ""}}); r.Status != http.StatusOK {
			t.Errorf("очистка: groups/delete: %d %s", r.Status, r.Code)
		}
		for id := c.rtRstMyEntry(); id != ""; id = c.rtRstMyEntry() {
			c.rtRstDeleteMyNode(id)
		}
		c.rtRtApplyOK("очистка: мёртвая группа перехвата")
	})
	e.rtDNSDraft(map[string]any{"group": gid, "zones": []string{}})
	e.rtRtApplyOK("мёртвая группа перехвата")
}

// Трасса: подготовка → proxy_dns=on и действующий перехват XKeen с :53 → три
// сбоя включения при закрытом черновике, каждый достижим только под перехватом:
// validate — гашение процесса проверки конфигурации со слушателем панели
// (check_failed, прошивка не тронута); restart — гашение ядра, пока в его файлах
// слушатель (restart_failed, ядро снова на прежних файлах); probe — группа-цель с
// мёртвым узлом (probe_external, Applied — снимок). После каждого: override как
// до включения, proxy_dns on, прежний перехват XKeen с :53. Метка ядра: сбой
// вызывается на процессах активного ядра.
func TestRouterDNSTxnRollback(t *testing.T) {
	routertest.Tier(t, routertest.Full, "внесение сбоя: гашение процессов и мёртвый узел обрывают включение перехвата DNS")
	tg := routertest.OneCore(t, "откат сбойной транзакции DNS и инъекция отказа — общий автомат; оба ядра покрывает TestRouterDNSKernelStop", "TestRouterDNSKernelStop")
	kernel := tg.Core
	e := rtNewSrcIn(t, "dns")
	rtDNSPrepare(t, e, kernel)
	baseline := rtDNSLegacyOn(t, e)

	t.Run("validate", func(t *testing.T) {
		c := e.with(t)
		c.rtDNSRequireClosedDraft()
		overrideBefore := rtDNSOverrideOn(t)
		files := rtDNSKernelFiles(t, kernel)
		killed := rtDNSKillWhile(t, func() []int { return rtDNSValidatePIDs(kernel) })
		t.Cleanup(func() { c.rtDNSEnsureOff() })
		v := c.rtDNSEnableFails("check_failed")
		if killed() < 1 {
			t.Error("процесс проверки конфигурации со слушателем панели не погашен")
		}
		for _, id := range []string{"write", "restart"} {
			if st := rtDNSStepStatus(v, id); st != "pending" && st != "skipped" {
				t.Errorf("шаг %s после отказа проверки: %q, ожидалось — не начинался", id, st)
			}
		}
		if !rtCoresSumsEqual(files, rtDNSKernelFiles(t, kernel)) {
			t.Error("файлы ядра изменились при отказе проверки")
		}
		rtDNSExpectRestored(t, overrideBefore)
		rtDNSWaitXKeenRules53(t, baseline)
	})

	t.Run("restart", func(t *testing.T) {
		c := e.with(t)
		c.rtDNSRequireClosedDraft()
		overrideBefore := rtDNSOverrideOn(t)
		// Гасится только процесс, поднятый перезапуском: прежний, убитый до шага
		// перезапуска, конвейер считает остановленным ядром (FND-05) и не поднимает.
		old, _ := rtRstKernelPIDs(kernel)
		killed := rtDNSKillWhile(t, func() []int {
			if !rtDNSKernelHasListener(kernel) {
				return nil
			}
			pids, _ := rtRstKernelPIDs(kernel)
			if !rtDNSKernelHasListener(kernel) {
				return nil
			}
			return slices.DeleteFunc(pids, func(pid int) bool { return slices.Contains(old, pid) })
		})
		t.Cleanup(func() { c.rtDNSEnsureOff() })
		c.rtDNSEnableFails("restart_failed")
		if killed() < 1 {
			t.Error("ядро со слушателем панели не погашено")
		}
		if rtDNSKernelHasListener(kernel) {
			t.Errorf("после отката в файлах %s остался слушатель :53", kernel)
		}
		rtRstHoldPID(t, kernel, rtRstKernelPID(t, kernel))
		rtDNSExpectRestored(t, overrideBefore)
		rtDNSWaitXKeenRules53(t, baseline)
	})

	t.Run("probe", func(t *testing.T) {
		c := e.with(t)
		c.rtDNSDeadGroup(t)
		c.rtDNSRequireClosedDraft()
		overrideBefore := rtDNSOverrideOn(t)
		files := rtDNSKernelFiles(t, kernel)
		t.Cleanup(func() { c.rtDNSEnsureOff() })
		v := c.rtDNSEnableFails("probe_external")
		if desired, _ := v["desired"].(bool); desired {
			t.Error("после отката по пробе desired=true")
		}
		if n := c.rtRtDraftChanges(); n != 0 {
			t.Errorf("после отката по пробе в черновике %d изменений", n)
		}
		if !rtCoresSumsEqual(files, rtDNSKernelFiles(t, kernel)) {
			t.Error("файлы ядра после отката по пробе не равны снимку")
		}
		if got := dnstakeover.PortOwner(); got.Kind == dnstakeover.OwnerKernel {
			t.Errorf("после отката по пробе порт 53 держит ядро %q", got.Kernel)
		}
		rtDNSExpectRestored(t, overrideBefore)
		rtDNSWaitXKeenRules53(t, baseline)
	})
}

// rtDNSRouterLANAddr — первый не loopback IPv4-адрес интерфейсов роутера (LAN). Адрес
// стенда в сообщения тестов не выводится: отчёты и PR его не содержат.
func rtDNSRouterLANAddr(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatalf("адреса интерфейсов роутера не прочитаны: %v", err)
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() {
			return ipn.IP.String()
		}
	}
	t.Skip("у роутера нет не loopback адреса IPv4")
	return ""
}

// rtDNSServiceControl — POST /api/service/control?action=<действие>; ответ не 200 — провал.
func (e *rtSrc) rtDNSServiceControl(action string) {
	e.t.Helper()
	r := e.callSlow(http.MethodPost, "/api/service/control?action="+action, nil)
	if r.Status != http.StatusOK {
		e.t.Fatalf("service/control %s: %d %s", action, r.Status, r.Code)
	}
}
