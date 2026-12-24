//go:build router

// router-area: configlayer

package configlayer

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
)

// Проверка уведомлений сервиса источников, события sources и порогов версий
// функций узлов на устройстве: настоящие хранилище, шина событий и таблица порогов.

func rtNewNoticeLayer(t *testing.T) *Layer {
	t.Helper()
	dir := rtLiveDir(t)
	layer, err := New(Options{
		DataDir: dir,
		Roots:   Roots{Xray: filepath.Join(dir, "xray"), Mihomo: filepath.Join(dir, "mihomo")},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(layer.Stop)
	return layer
}

// rtNextEvent ждёт событие заданного типа до таймаута; прочие события пропускает.
func rtNextEvent(ch <-chan Event, typ string, wait time.Duration) (Event, bool) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				return Event{}, false
			}
			if ev.Type == typ {
				return ev, true
			}
		case <-timer.C:
			return Event{}, false
		}
	}
}

func rtNoticeIDs(views []NoticeView) []string {
	ids := make([]string, 0, len(views))
	for _, n := range views {
		ids = append(ids, n.ID)
	}
	return ids
}

func rtHasNotice(views []NoticeView, id string) (NoticeView, bool) {
	for _, n := range views {
		if n.ID == id {
			return n, true
		}
	}
	return NoticeView{}, false
}

func TestRouterSourceNotices(t *testing.T) {
	routertest.OneCore(t, "логика слоя конфигурации и черновика не зависит от активного ядра стенда", "TestRouterInertPlan")
	layer := rtNewNoticeLayer(t)
	events, cancel, err := layer.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()

	const id = "source_rejected:ab12cd34:mihomo"
	note := NoticeView{ID: id, Kind: noticeWarning, Kernel: KernelMihomo, Params: map[string]string{"name": "Имя", "date": "2026-10-05"}}

	layer.SetNotices("source_", []NoticeView{note})
	ev, ok := rtNextEvent(events, EventNotices, 2*time.Second)
	if !ok {
		t.Fatal("SetNotices не опубликовал событие notices")
	}
	if data, _ := ev.Data.(NoticesEvent); len(data.Notices) != 1 || data.Notices[0].Params["name"] != "Имя" {
		t.Errorf("событие notices: %+v", ev.Data)
	}
	got, found := rtHasNotice(layer.Snapshot().Notices, id)
	if !found || got.Params["date"] != "2026-10-05" || got.Kernel != KernelMihomo {
		t.Fatalf("уведомление в снимке слоя: %+v (есть: %v)", got, found)
	}

	// Тот же список — события нет.
	layer.SetNotices("source_", []NoticeView{note})
	if _, again := rtNextEvent(events, EventNotices, 300*time.Millisecond); again {
		t.Error("повтор того же списка опубликовал событие")
	}

	// Закрытие: уведомление пропадает и не возвращается тем же списком.
	views, err := layer.DismissNotice(id)
	if err != nil {
		t.Fatalf("DismissNotice: %v", err)
	}
	if _, still := rtHasNotice(views, id); still {
		t.Error("закрытое уведомление осталось в ответе")
	}
	if _, ok := rtNextEvent(events, EventNotices, 2*time.Second); !ok {
		t.Error("закрытие не опубликовало событие notices")
	}
	layer.SetNotices("source_", []NoticeView{note})
	if _, back := rtHasNotice(layer.Snapshot().Notices, id); back {
		t.Error("закрытое уведомление вернулось, пока условие не исчезло")
	}
	if _, again := rtNextEvent(events, EventNotices, 300*time.Millisecond); again {
		t.Error("повтор закрытого уведомления опубликовал событие")
	}

	// Условие исчезло и появилось снова — уведомление видно.
	layer.SetNotices("source_", nil)
	layer.SetNotices("source_", []NoticeView{note})
	if _, back := rtHasNotice(layer.Snapshot().Notices, id); !back {
		t.Error("уведомление не вернулось после исчезновения и повторного появления условия")
	}

	// Пустой список убирает уведомление.
	layer.SetNotices("source_", nil)
	if ids := rtNoticeIDs(layer.Snapshot().Notices); len(ids) != 0 {
		t.Errorf("после пустого списка остались уведомления: %v", ids)
	}

	// Неизвестный идентификатор без внешнего источника.
	if _, err := layer.DismissNotice("source_rejected:00000000:xray"); !errors.Is(err, ErrUnknownNotice) {
		t.Errorf("неизвестный идентификатор: %v", err)
	}
	if _, err := layer.DismissNotice("no_such_notice"); !errors.Is(err, ErrUnknownNotice) {
		t.Errorf("идентификатор без префикса: %v", err)
	}
}

func TestRouterPublishSources(t *testing.T) {
	routertest.OneCore(t, "логика слоя конфигурации и черновика не зависит от активного ядра стенда", "TestRouterInertPlan")
	layer := rtNewNoticeLayer(t)
	events, cancel, err := layer.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()

	if _, err := layer.EditDraft(0, "other", rtRaw(`{"a":1}`)); err != nil {
		t.Fatalf("EditDraft: %v", err)
	}
	layer.PublishSources()
	ev, ok := rtNextEvent(events, EventSources, 2*time.Second)
	if !ok {
		t.Fatal("событие sources не получено")
	}
	if data, _ := ev.Data.(SourcesEvent); data.Revision != 1 {
		t.Errorf("ревизия в событии sources: %+v", ev.Data)
	}
}

func TestRouterFeatureThresholdsNodes(t *testing.T) {
	routertest.OneCore(t, "логика слоя конфигурации и черновика не зависит от активного ядра стенда", "TestRouterInertPlan")
	cases := []struct {
		kernel, version string
		f               Feature
		want            Availability
	}{
		{"mihomo", "v1.19.21", FeatureMihomoXHTTP, Unavailable},
		{"mihomo", "v1.19.22", FeatureMihomoXHTTP, Available},
		{"mihomo", "alpha-abc", FeatureMihomoXHTTP, Undetermined},
		{"xray", "24.11.20", FeatureXrayXHTTP, Unavailable},
		{"xray", "24.11.21", FeatureXrayXHTTP, Available},
		{"xray", "26.2.5", FeatureXrayFinalmask, Unavailable},
		{"xray", "26.2.6", FeatureXrayFinalmask, Available},
		{"xray", "26.6.21", FeatureXrayMKCPLegacy, Unavailable},
		{"xray", "26.6.22", FeatureXrayMKCPLegacy, Available},
		{"xray", "26.6.21", FeatureXraySessionIDFields, Unavailable},
		{"xray", "26.6.22", FeatureXraySessionIDFields, Available},
		{"xray", "26.11.8", FeatureXrayHysteria2, Unavailable},
		{"xray", "26.11.9", FeatureXrayHysteria2, Available},
		{"xray", "25.10.14", FeatureXrayFlatOutbound, Unavailable},
		{"xray", "25.10.15", FeatureXrayFlatOutbound, Available},
		{"xray", "26.12.21", FeatureXrayFreedomBlock, Unavailable},
		{"xray", "26.12.22", FeatureXrayFreedomBlock, Available},
		{"xray", "26.1.22", FeatureXrayListRules, Unavailable},
		{"xray", "26.1.23", FeatureXrayListRules, Available},
		{"mihomo", "1.19.14", FeatureMihomoAnyTLS, Unavailable},
		{"mihomo", "1.19.15", FeatureMihomoAnyTLS, Available},
		{"mihomo", "1.19.22", FeatureMihomoXHTTPReuse, Unavailable},
		{"mihomo", "1.19.23", FeatureMihomoXHTTPReuse, Available},
		{"mihomo", "1.18.8", FeatureMihomoAWG, Unavailable},
		{"mihomo", "1.18.9", FeatureMihomoAWG, Available},
		{"mihomo", "1.19.12", FeatureMihomoAWG15, Unavailable},
		{"mihomo", "1.19.13", FeatureMihomoAWG15, Available},
		{"mihomo", "1.19.13", FeatureMihomoAWG20, Unavailable},
		{"mihomo", "1.19.14", FeatureMihomoAWG20, Available},
		{"mihomo", "1.19.29", FeatureMihomoAWG3, Unavailable},
		{"mihomo", "1.19.30", FeatureMihomoAWG3, Available},
		{"mihomo", "1.19.32", FeatureMihomoTunDNSMode, Unavailable},
		{"mihomo", "1.19.33", FeatureMihomoTunDNSMode, Available},
		{"mihomo", "1.19.34", FeatureMihomoFakeIPDisableMapping, Unavailable},
		{"mihomo", "1.19.35", FeatureMihomoFakeIPDisableMapping, Available},
		// Функция ядра, которого здесь нет, недоступна.
		{"xray", "26.9.9", FeatureMihomoXHTTP, Unavailable},
	}
	for _, c := range cases {
		if got := FeatureAvailable(c.kernel, c.version, c.f); got != c.want {
			t.Errorf("FeatureAvailable(%s, %s, %s) = %s, нужно %s", c.kernel, c.version, c.f, got, c.want)
		}
	}
	if got := FeatureMinVersion(FeatureMihomoAWG3); got != "1.19.30" {
		t.Errorf("FeatureMinVersion(AWG 3.x) = %q", got)
	}
	if got := FeatureMinVersion(Feature("no_such_feature")); got != "" {
		t.Errorf("FeatureMinVersion неизвестной функции = %q", got)
	}

	features := FeatureMap([]KernelVersionInput{
		{Name: "xray", Installed: true, Version: "26.12.22"},
		{Name: "mihomo", Installed: true, Version: "1.19.35"},
	})
	for _, f := range []Feature{
		FeatureXrayXHTTP, FeatureXrayFinalmask, FeatureXrayMKCPLegacy, FeatureXraySessionIDFields, FeatureXrayHysteria2,
		FeatureXrayFlatOutbound, FeatureXrayFreedomBlock, FeatureXrayListRules,
		FeatureMihomoXHTTP, FeatureMihomoXHTTPReuse, FeatureMihomoAnyTLS,
		FeatureMihomoAWG, FeatureMihomoAWG15, FeatureMihomoAWG20, FeatureMihomoAWG3,
		FeatureMihomoTunDNSMode, FeatureMihomoFakeIPDisableMapping,
	} {
		if features[f] != Available {
			t.Errorf("FeatureMap[%s] = %q на свежих ядрах", f, features[f])
		}
	}

	// KRN2-05: канонические конструкторы XrayNodeCaps и NodeCaps.
	if c := XrayNodeCaps("25.10.14"); c.XrayFlatOutbound.OK || c.XrayFlatOutbound.Min != "25.10.15" {
		t.Errorf("XrayNodeCaps(25.10.14): %+v", c.XrayFlatOutbound)
	}
	for _, ver := range []string{"25.10.15", "26.12.22", "", "alpha-test"} {
		if c := XrayNodeCaps(ver); !c.XrayFlatOutbound.OK {
			t.Errorf("XrayNodeCaps(%q): XrayFlatOutbound.OK = false", ver)
		}
	}
	nc := NodeCaps("25.10.14", "1.19.29")
	if nc.XrayFlatOutbound.OK || nc.MihomoAWG3.OK {
		t.Errorf("NodeCaps(25.10.14, 1.19.29): flat=%v awg3=%v", nc.XrayFlatOutbound.OK, nc.MihomoAWG3.OK)
	}

	// KRN2-02: редактирование rci_token и X-Ndma-Tkn в configlayer/mask.go.
	const (
		oldRCI = "OldRci._~+/=-Token11"
		newRCI = "NewRci._~+/=-Token22"
		hdrTkn = "NdmaHdr._~+/=-Secret33"
	)
	before := `{"rci_token":"` + oldRCI + `","X-Ndma-Tkn":"` + hdrTkn + `"}`
	after := `{"rci_token":"` + newRCI + `","X-Ndma-Tkn":"` + hdrTkn + `"}`
	mb, ma, changed := maskPair(before, after)
	for _, leak := range []string{oldRCI, newRCI, hdrTkn} {
		if strings.Contains(mb, leak) || strings.Contains(ma, leak) {
			t.Errorf("maskPair оставил секрет %q…", leak[:6])
		}
	}
	if changed != 1 || !strings.Contains(ma, SecretMaskChanged) {
		t.Errorf("maskPair: changed=%d after=%s", changed, ma)
	}

	// KRN2-05: condenseOutput вырезает стартовый баннер Xray и сохраняет фолбэк.
	bannerOut := strings.Join([]string{
		"Xray 26.12.22 (Xray, Penetrates Everything.) cb0b20e (go1.27.5 linux/arm64)",
		"A unified platform for anti-censorship.",
		"2026/12/23 17:10:58.197665 Using confdir from arg: /opt/etc/xray/configs",
		"2026/12/23 17:10:58.198000 Reading config: /opt/etc/xray/configs/04_outbounds.json",
		`2026/12/23 17:10:58.200100 Failed to start: main: unknown field "vnext"`,
	}, "\n")
	condensed := condenseOutput(bannerOut)
	for _, noise := range []string{"Xray 26.12.22", "A unified platform", "Using confdir", "Reading config:"} {
		if strings.Contains(condensed, noise) {
			t.Errorf("condenseOutput оставил шум %q: %s", noise, condensed)
		}
	}
	if !strings.Contains(condensed, `Failed to start: main: unknown field "vnext"`) {
		t.Errorf("condenseOutput потерял ошибку: %s", condensed)
	}
	// Фолбэк: если после фильтрации ничего не осталось, вывод возвращается целиком.
	onlyBanner := "Xray 26.12.22 (Xray, Penetrates Everything.)"
	if got := condenseOutput(onlyBanner); got != onlyBanner {
		t.Errorf("condenseOutput фолбэк при одном баннере: %q", got)
	}
}
