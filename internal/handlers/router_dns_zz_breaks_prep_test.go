//go:build router

// router-area: dns

package handlers

import (
	"net/http"
	"testing"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
)

// Трасса: открытый черновик → 409 draft_open; ядро остановлено через API службы
// → 409 kernel_stopped, и ядро после отказа не запущено (D-04); маршрутизация
// Xray отпущена и применена → 409 routing_not_managed, в блокировках карточки
// routing, override не включался (слушатель :53 выпускает генератор маршрутизации,
// без него включение оставило бы DNS LAN без слушателя); у Mihomo сервер DNS-секции
// с LAN-адресом самого роутера → 409 self_server, override не включался (IN-08).
// Ядро возвращается
// запущенным, маршрутизация — взятой в t.Cleanup. Метка ядра: ядро останавливается.
func TestRouterDNSEnableRefused(t *testing.T) {
	routertest.Slow(t, "остановка и запуск ядра через API служб, отпускание и возврат маршрутизации")
	tg := routertest.CoreSpecific(t)
	kernel := tg.Core
	e := rtNewSrcIn(t, "dns")
	rtDNSPrepare(t, e, kernel)

	t.Run("draft_open", func(t *testing.T) {
		c := e.with(t)
		c.rtDNSDraft(map[string]any{"group": "", "zones": []string{"xcp-rt.test"}})
		t.Cleanup(func() { c.resetDraft() })
		r := c.rtDNSPost(rtDNSEnable)
		if r.Status != http.StatusConflict || r.Code != "draft_open" {
			t.Errorf("включение при открытом черновике: %d %q, ожидалось 409 draft_open", r.Status, r.Code)
		}
	})

	t.Run("kernel_stopped", func(t *testing.T) {
		c := e.with(t)
		c.rtDNSServiceControl("stop")
		t.Cleanup(func() {
			c.rtDNSServiceControl("start")
			rtCoresLiveWaitStatus(t)
		})
		r := c.rtDNSPost(rtDNSEnable)
		if r.Status != http.StatusConflict || r.Code != "kernel_stopped" {
			t.Errorf("включение при остановленном ядре: %d %q, ожидалось 409 kernel_stopped", r.Status, r.Code)
		}
		time.Sleep(5 * time.Second)
		if pids, _ := rtRstKernelPIDs(kernel); len(pids) != 0 {
			t.Errorf("после отказа kernel_stopped процессов %s: %d, ядро не должно запускаться", kernel, len(pids))
		}
		if v := c.rtDNSView(); v["desired"] == true {
			t.Error("после отказа kernel_stopped desired=true")
		}
	})

	t.Run("self_server", func(t *testing.T) {
		if kernel != configlayer.KernelMihomo {
			t.Skip("сверка серверов с адресами интерфейсов роутера — у DNS-секции Mihomo")
		}
		lan := rtDNSRouterLANAddr(t)
		c := e.with(t)
		form, advanced := c.rtDNSSectionForm(kernel)
		form[rtDNSServersKey(kernel)] = []string{lan}
		if r := c.rtCoresPost("/save", map[string]any{"kernel": kernel, "section": "dns", "form": form, "advanced": advanced}); r.Status != http.StatusOK {
			t.Fatalf("save dns (%s): %d %s", kernel, r.Status, r.Code)
		}
		t.Cleanup(func() {
			defer func() {
				if t.Failed() {
					rtDNSFamily.MarkDirty()
				}
			}()
			c.rtDNSSetSection(kernel, "preset")
		})
		c.rtRtApplyOK("DNS-секция Mihomo с адресом самого роутера")

		overrideBefore := rtDNSOverrideOn(t)
		r := c.rtDNSPost(rtDNSEnable)
		if r.Status != http.StatusConflict || r.Code != "self_server" {
			t.Errorf("включение с LAN-адресом роутера в DNS-секции: %d %q, ожидалось 409 self_server", r.Status, r.Code)
		}
		if now := rtDNSOverrideOn(t); now != overrideBefore {
			t.Errorf("отказ self_server тронул override: было %v, стало %v", overrideBefore, now)
		}
		if v := c.rtDNSView(); v["desired"] == true {
			t.Error("после отказа self_server desired=true")
		}
	})

	t.Run("routing_not_managed", func(t *testing.T) {
		if kernel != configlayer.KernelXray {
			t.Skip("маршрутизацию Mihomo отпускает вместе с DNS-секцией профиля: до проверки маршрутизации включение отказывает section_foreign")
		}
		c := e.with(t)
		overrideBefore := rtDNSOverrideOn(t)
		rel := c.call(http.MethodPost, rtRoutingBase+"/release", map[string]int64{"revision": c.rtRtRevision()})
		if rel.Status != http.StatusOK {
			t.Fatalf("routing/release: %d %s", rel.Status, rel.Code)
		}
		t.Cleanup(func() {
			defer func() {
				if t.Failed() {
					rtDNSFamily.MarkDirty()
				}
			}()
			if take := c.call(http.MethodPost, rtRoutingBase+"/take", map[string]int64{"revision": c.rtRtRevision()}); take.Status != http.StatusOK {
				t.Errorf("очистка: routing/take: %d %s", take.Status, take.Code)
				rtDNSFamily.MarkDirty()
			}
			if c.rtRtDraftChanges() > 0 {
				c.rtRtApplyOK("очистка: маршрутизация возвращена панели")
			}
		})
		c.rtRtApplyOK("маршрутизация отпущена до включения перехвата")

		if !c.rtDNSBlocks()["routing"] {
			t.Errorf("при отпущенной маршрутизации блокировки включения %v без routing", c.rtDNSView()["blocks"])
		}
		r := c.rtDNSPost(rtDNSEnable)
		if r.Status != http.StatusConflict || r.Code != "routing_not_managed" {
			t.Errorf("включение при отпущенной маршрутизации: %d %q, ожидалось 409 routing_not_managed", r.Status, r.Code)
		}
		if now := rtDNSOverrideOn(t); now != overrideBefore {
			t.Errorf("отказ routing_not_managed тронул override: было %v, стало %v", overrideBefore, now)
		}
		if v := c.rtDNSView(); v["desired"] == true {
			t.Error("после отказа routing_not_managed desired=true")
		}
	})
}
