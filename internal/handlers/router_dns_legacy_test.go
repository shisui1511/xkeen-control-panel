//go:build router

// router-area: dns

package handlers

import (
	"net/http"
	"testing"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services/dnstakeover"
)

// Стык перехвата DNS роутера со старым перенаправлением XKeen (D-33, D-35, D-36)
// на настоящей панели устройства. Вердикт — факты устройства: строка proxy_dns
// init-скрипта XKeen, действующий перехват XKeen с :53 (правила iptables, набор
// сверяется с набором до включения), кто держит порт 53 (/proc), override в рабочей
// конфигурации прошивки. Стенд готовит и возвращает rtDNSPrepare
// (router_dns_enable_test.go); строка proxy_dns возвращается к значению до теста.

// rtDNSLegacyOffPath — «Выключить старое перенаправление».
const rtDNSLegacyOffPath = rtDNSBase + "/legacy-off"

// rtDNSLegacyFlag — legacy.proxy_dns из вида.
func rtDNSLegacyFlag(v map[string]any) bool {
	l, _ := v["legacy"].(map[string]any)
	on, _ := l["proxy_dns"].(bool)
	return on
}

// rtDNSRestoreProxyLine — t.Cleanup: перехват выключен, строка proxy_dns равна
// before; если её пришлось менять, запущенное ядро перезапускается, чтобы XKeen
// перестроил правила по строке.
func rtDNSRestoreProxyLine(t *testing.T, e *rtSrc, before bool) {
	t.Helper()
	t.Cleanup(func() {
		c := e.with(t)
		c.rtDNSEnsureOff()
		if rtDNSProxyOn(t) == before {
			return
		}
		arg := "off"
		if before {
			arg = "on"
		}
		rtDNSXKeen(t, "-dns", arg)
		c.rtDNSServiceControl("restart")
		rtCoresLiveWaitStatus(t)
	})
}

// Трасса: подготовка → rollback_restores: proxy_dns=on → включение → «Откатить
// сейчас» → строка снова on и набор правил XKeen с :53 равен набору до включения;
// txn_off: переиспользует уже включённый proxy_dns=on (при одиночном запуске
// включает сам), вид legacy.proxy_dns=true → включение и «Оставить» → строка off,
// правил XKeen с :53 нет → выключение перехвата → строка остаётся off (D-33: её
// возвращает откат); drift: перехват включён, `xkeen -dns on` мимо панели с
// перезапуском ядра → вид legacy.proxy_dns=true, правила XKeen с :53 есть →
// legacy-off → строка off, перехват включён, :53 у ядра, правил XKeen с :53 нет.
// Метка ядра: перехват ведёт активное ядро, правила XKeen строятся при его старте.
func TestRouterDNSLegacyProxyDNS(t *testing.T) {
	routertest.Slow(t, "три подсценария перехвата DNS: перезапуск ядра на каждом шаге и xkeen -dns on")
	tg := routertest.OneCore(t, "стык с proxy_dns прошивки одинаков для обоих ядер; включение и выключение на обоих ядрах покрывает TestRouterDNSKernelStop", "TestRouterDNSKernelStop")
	kernel := tg.Core
	e := rtNewSrcIn(t, "dns")
	rtDNSPrepare(t, e, kernel)
	rtDNSRestoreProxyLine(t, e, rtDNSProxyOn(t))

	t.Run("rollback_restores", func(t *testing.T) {
		c := e.with(t)
		baseline := rtDNSLegacyEnable(t, c)
		c.rtDNSRequireClosedDraft()
		overrideBefore := rtDNSOverrideOn(t)
		c.rtDNSEnableWindow()
		t.Cleanup(func() { c.rtDNSEnsureOff() })
		if rtDNSProxyOn(t) {
			t.Error("в окне подтверждения строка proxy_dns осталась on")
		}
		c.rtDNSStart(rtDNSRollbackPath)
		off := c.rtDNSWaitState("off", rtDNSStateWait)
		if code, detail := rtDNSFailure(off); code != "" {
			t.Errorf("после «Откатить сейчас» сбой %q: %.300s", code, detail)
		}
		c.rtDNSExpectRolledBack(off, kernel, overrideBefore)
		if !rtDNSProxyOn(t) {
			t.Error("после отката строка proxy_dns не вернулась в on")
		}
		if !rtDNSLegacyFlag(off) {
			t.Error("после отката вид legacy.proxy_dns=false")
		}
		// Прежнее перенаправление действует, а не только строка.
		rtDNSWaitXKeenRules53(t, baseline)
	})

	t.Run("txn_off", func(t *testing.T) {
		c := e.with(t)
		if !rtDNSProxyOn(t) {
			rtDNSLegacyEnable(t, c)
		}
		if v := c.rtDNSView(); !rtDNSLegacyFlag(v) {
			t.Errorf("при proxy_dns=on вид legacy.proxy_dns=false: %v", v["legacy"])
		}
		c.rtDNSRequireClosedDraft()
		on := c.rtDNSEnableOK()
		t.Cleanup(func() { c.rtDNSEnsureOff() })
		if rtDNSProxyOn(t) {
			t.Error("после включения перехвата строка proxy_dns осталась on")
		}
		if rtDNSLegacyFlag(on) {
			t.Error("после включения перехвата вид legacy.proxy_dns=true")
		}
		rtDNSWaitXKeenRules53(t, nil)

		c.rtDNSStart(rtDNSDisable)
		off := c.rtDNSWaitDone()
		if st, _ := off["state"].(string); st != "off" {
			code, detail := rtDNSFailure(off)
			t.Fatalf("после выключения state %q, ожидалось off: сбой %q %.300s", st, code, detail)
		}
		if rtDNSProxyOn(t) {
			t.Error("выключение перехвата вернуло строку proxy_dns в on: её возвращает только откат")
		}
	})

	t.Run("drift", func(t *testing.T) {
		c := e.with(t)
		c.rtDNSRequireClosedDraft()
		c.rtDNSEnableOK()
		t.Cleanup(func() { c.rtDNSEnsureOff() })
		// proxy_dns включили мимо панели; перезапуск ядра делает перенаправление
		// действующим — второй механизм на :53.
		if baseline := rtDNSLegacyEnable(t, c); len(baseline) == 0 {
			t.Fatal("после xkeen -dns on и перезапуска ядра правил XKeen с :53 нет")
		}
		drift := c.rtDNSView()
		if !rtDNSLegacyFlag(drift) {
			t.Errorf("дрейф proxy_dns=on: вид legacy.proxy_dns=false: %v", drift["legacy"])
		}
		if st, _ := drift["state"].(string); st != "on" {
			t.Errorf("при дрейфе state %q: панель сама перехват не меняет, ожидалось on", st)
		}

		r := c.rtDNSPost(rtDNSLegacyOffPath)
		if r.Status != http.StatusOK {
			t.Fatalf("POST %s: %d %s %s", rtDNSLegacyOffPath, r.Status, r.Code, r.Detail)
		}
		v := r.object(t)
		if rtDNSLegacyFlag(v) {
			t.Error("после legacy-off вид legacy.proxy_dns=true")
		}
		if rtDNSProxyOn(t) {
			t.Error("после legacy-off строка proxy_dns осталась on")
		}
		if st, _ := v["state"].(string); st != "on" {
			code, detail := rtDNSFailure(v)
			t.Errorf("после legacy-off state %q, ожидалось on: сбой %q %.300s", st, code, detail)
		}
		if got := dnstakeover.PortOwner(); got.Kind != dnstakeover.OwnerKernel || got.Kernel != kernel {
			t.Errorf("после legacy-off порт 53 держит %q/%q, ожидалось ядро %s", got.Kind, got.Kernel, kernel)
		}
		if !rtDNSResolves(dnstakeover.DefaultCheckName) {
			t.Error("после legacy-off внешнее имя не разрешается через 127.0.0.1:53")
		}
		rtDNSWaitXKeenRules53(t, nil)

		// Повтор при выключенной строке — тот же вид без перезапуска.
		pid := rtRstKernelPID(t, kernel)
		switch again := c.rtDNSPost(rtDNSLegacyOffPath); {
		case again.Status != http.StatusOK:
			t.Errorf("повторный legacy-off: %d %s %s", again.Status, again.Code, again.Detail)
		case rtDNSLegacyFlag(again.object(t)):
			t.Error("повторный legacy-off: вид legacy.proxy_dns=true")
		}
		if got := rtRstKernelPID(t, kernel); got != pid {
			t.Errorf("повторный legacy-off при строке off перезапустил %s: PID %d -> %d", kernel, pid, got)
		}
	})
}

// rtDNSPanelFiles — пути файлов панели из снимка слоя (owner panel).
func (e *rtSrc) rtDNSPanelFiles() []string {
	e.t.Helper()
	r := e.call(http.MethodGet, "/api/configlayer/state", nil)
	if r.Status != http.StatusOK {
		e.t.Fatalf("GET /api/configlayer/state: %d %s", r.Status, r.Code)
	}
	files, _ := r.object(e.t)["files"].([]any)
	var out []string
	for _, it := range files {
		f, _ := it.(map[string]any)
		if p, _ := f["path"].(string); p != "" && f["owner"] == "panel" {
			out = append(out, p)
		}
	}
	return out
}
