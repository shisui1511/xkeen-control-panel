//go:build router

// router-area: profiles

package handlers

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	xkeencontrolpanel "github.com/shisui1511/xkeen-control-panel"
	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
)

// Профиль из шаблона на настоящей панели устройства (PART-02, D-01…D-03): панель
// дописывает недостающие ключи, подставляет файлы источников и проверяет итог тем же
// `mihomo -t` в зеркале корня, что и сохранение. Вердикт — ответ панели, байты файла
// профиля на диске и повторный запуск настоящего mihomo -t по корню Mihomo. Файлы
// rt-tpl-* убираются в t.Cleanup, ядро стенда не перезапускается самим сценарием
// (перезапуск идёт только от применения узла «Моих узлов» слоя).

const rtTplPrefix = "rt-tpl-"

// rtTplProfilePath — путь файла профиля в корне Mihomo устройства.
func rtTplProfilePath(name string) string {
	return filepath.Join(rtRtMihomoDir, "profiles", name+".yaml")
}

// rtTplRemoveProfiles удаляет профили rt-tpl-* (остатки прошлого прогона и свои).
func rtTplRemoveProfiles() {
	files, _ := filepath.Glob(filepath.Join(rtRtMihomoDir, "profiles", rtTplPrefix+"*.yaml"))
	for _, f := range files {
		_ = os.Remove(f)
	}
}

// rtTplContents читает содержимое шаблонов каталога панели (файл → текст). Отдельного
// маршрута списка шаблонов у панели нет: каталог встроен в бинарник, и тест собирается
// из того же дерева, что и развёрнутая панель, поэтому читает тот же встроенный каталог.
func (e *rtSrc) rtTplContents() map[string]string {
	e.t.Helper()
	templatesFS, err := xkeencontrolpanel.GetTemplatesFS()
	if err != nil {
		e.t.Fatalf("встроенный каталог шаблонов: %v", err)
	}
	out := map[string]string{}
	for _, t := range services.NewTemplateService(templatesFS, "").List() {
		if t.Type == "mihomo" {
			out[t.Filename] = t.Content
		}
	}
	if len(out) == 0 {
		e.t.Fatal("во встроенном каталоге нет шаблонов Mihomo")
	}
	return out
}

// rtTplCreate создаёт профиль из шаблона (запрос идёт вместе с `mihomo -t`).
func (e *rtSrc) rtTplCreate(name, template string) rtSrcResp {
	e.t.Helper()
	return e.callSlow(http.MethodPost, "/api/mihomo/profiles/create", map[string]string{"name": name, "template": template})
}

// rtTplRealCheck — повторный запуск настоящего `mihomo -t` по корню Mihomo устройства.
func rtTplRealCheck(t *testing.T, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	stdout, stderr, code := routertest.Exec(ctx, rtSaveBinary, "-t", "-d", rtRtMihomoDir, "-f", rtTplProfilePath(name))
	if code != 0 {
		t.Errorf("mihomo -t отверг %s: код %d\n%s%s", name, code, stdout, stderr)
	}
}

// rtTplReadProfile читает файл профиля с диска.
func rtTplReadProfile(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(rtTplProfilePath(name))
	if err != nil {
		t.Fatalf("профиль %s не читается: %v", name, err)
	}
	return string(raw)
}

// rtTplHasKey — ключ верхнего уровня есть в тексте профиля.
func rtTplHasKey(content, key string) bool {
	return regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:`).MatchString(content)
}

// rtTplPrepare сбрасывает черновик, убирает узел прошлого прогона из «Моих узлов» и
// применяет узел из ссылки: файл провайдера xcp-my.yaml оказывается на диске.
func (e *rtSrc) rtTplPrepare(link string) {
	e.t.Helper()
	e.freshDraft()
	// Узел «Моих узлов» из прогона не остаётся в применённом состоянии: уборка идёт
	// до сброса черновика.
	// Уборка идёт в обратном порядке: сначала узел, затем сброс слоя, чтобы штатные группы
	// «Прокси» и «Авто» не остались для следующих сценариев.
	e.t.Cleanup(e.rtRtPurge)
	e.t.Cleanup(e.rtTplDropNode)
	// Слой начинает с чистого состояния: группы и секции, оставшиеся от других тестов
	// (например «Прокси» из сценариев перехвата DNS), дали бы в профиле дубль группы,
	// и «Применить» отказал бы.
	e.rtRtPurge()
	e.rtRstIdle()
	e.rtTplDropNode()
	e.rtRstAddMyNode(link)
	before := e.rtRstStartApply()
	rtRstExpectApplied(e.t, e.rtRstWaitApply(before))
	if p := e.rtRstLayerFile("proxy_providers/xcp-my.yaml"); p == "" || !rtRstExists(p) {
		e.t.Fatalf("файл провайдера xcp-my.yaml не записан на диск (путь %q)", p)
	}
}

// rtTplDropNode убирает узел «Моих узлов» из применённого состояния.
func (e *rtSrc) rtTplDropNode() {
	e.t.Helper()
	if id := e.rtRstMyEntry(); id != "" {
		e.rtRstDeleteMyNode(id)
		before := e.rtRstStartApply()
		e.rtRstWaitApply(before)
		e.rtRstIdle()
	}
}

// rtTplPreview читает GET /api/mihomo/profiles/preview для файла шаблона.
func (e *rtSrc) rtTplPreview(template string) rtSrcResp {
	e.t.Helper()
	return e.call(http.MethodGet, "/api/mihomo/profiles/preview?template="+url.QueryEscape(template), nil)
}

// rtTplProfileCount — число файлов в profiles/ (предпросмотр ничего не пишет).
func rtTplProfileCount() int {
	files, _ := filepath.Glob(filepath.Join(rtRtMihomoDir, "profiles", "*"))
	return len(files)
}

// Трасса: «Мои узлы» с узлом применены → POST create по каждому из восьми шаблонов →
// профиль на диске с файлом источника, ключами для XKeen, комментариями шаблона и без
// заглушки подписки, настоящий mihomo -t принял; затем предпросмотр, занятое имя (409),
// шаблон вне списка (400) и профиль без единого источника.
func TestRouterProfileTemplates(t *testing.T) {
	routertest.OneCore(t, "создание профилей из шаблонов и проверка mihomo -t не зависят от активного ядра; применение профиля на обоих ядрах покрывает TestRouterProfileActivatePID", "TestRouterProfileActivatePID")
	if _, err := os.Stat(rtSaveBinary); err != nil {
		t.Skip("Mihomo не установлен на стенде")
	}
	root := rtNewSrc(t)
	link := rtLinkText(t, "vless_ws")
	rtTplRemoveProfiles()
	t.Cleanup(rtTplRemoveProfiles)
	root.rtTplPrepare(link)
	templates := root.rtTplContents()

	for _, file := range services.ProfileTemplateFiles {
		t.Run(file, func(t *testing.T) {
			e := root.with(t)
			tpl := templates[file]
			if tpl == "" {
				t.Fatalf("шаблон %s не найден в каталоге панели", file)
			}
			name := rtTplPrefix + strings.TrimSuffix(file, ".yaml")
			r := e.rtTplCreate(name, file)
			if r.Status != http.StatusOK {
				t.Fatalf("создание из %s: %d %s %s", file, r.Status, r.Code, r.Detail)
			}
			got := rtTplReadProfile(t, name)
			rtTplRealCheck(t, name)

			if !strings.Contains(got, "xcp-my:") || !strings.Contains(got, "./proxy_providers/xcp-my.yaml") {
				t.Errorf("в профиле из %s нет файла источника xcp-my", file)
			}
			if strings.Contains(got, "https://example.com") {
				t.Errorf("в профиле из %s осталась заглушка подписки", file)
			}
			for _, key := range []string{"routing-mark", "redir-port", "tproxy-port"} {
				if !rtTplHasKey(got, key) {
					t.Errorf("в профиле из %s нет ключа %s", file, key)
				}
			}
			if !rtTplHasKey(got, "external-controller-unix") {
				t.Errorf("в профиле из %s нет external-controller-unix", file)
			}
			if first := strings.SplitN(tpl, "\n", 2)[0]; !strings.Contains(got, first) {
				t.Errorf("первая строка шаблона %s пропала из профиля", file)
			}
			switch file {
			case "rule-based.yaml":
				if !strings.Contains(got, "routing-mark: 255") {
					t.Errorf("в профиле из %s нет routing-mark: 255", file)
				}
			case "zkeen.yaml":
				if a, b := strings.Count(got, "&"), strings.Count(tpl, "&"); a != b {
					t.Errorf("zkeen: якорей %d, в шаблоне %d", a, b)
				}
				if a, b := strings.Count(got, "<<: *"), strings.Count(tpl, "<<: *"); a != b {
					t.Errorf("zkeen: слияний %d, в шаблоне %d", a, b)
				}
			case "smart-antifilter.yaml", "split-services.yaml":
				if !strings.Contains(tpl, "https://example.com") {
					t.Errorf("шаблон %s больше не содержит заглушки: сценарий устарел", file)
				}
			}
		})
	}

	t.Run("errors", func(t *testing.T) {
		e := root.with(t)
		if r := e.rtTplCreate(rtTplPrefix+"rule-based", "rule-based.yaml"); r.Status != http.StatusConflict || r.Code != "profile_exists" {
			t.Errorf("повторное создание: %d %q, ожидалось 409 profile_exists", r.Status, r.Code)
		}
		for _, bad := range []string{"awg-antifilter.yaml", "multi-sub-hwid.yaml", "../rule-based.yaml"} {
			name := rtTplPrefix + "bad"
			if r := e.rtTplCreate(name, bad); r.Status != http.StatusBadRequest || r.Code != "template_unknown" {
				t.Errorf("шаблон %s: %d %q, ожидалось 400 template_unknown", bad, r.Status, r.Code)
			}
			if _, err := os.Stat(rtTplProfilePath(name)); err == nil {
				t.Errorf("отказанный шаблон %s оставил файл профиля", bad)
			}
		}
	})

	t.Run("preview", func(t *testing.T) {
		e := root.with(t)
		before := rtTplProfileCount()
		r := e.rtTplPreview("rule-based.yaml")
		if r.Status != http.StatusOK {
			t.Fatalf("предпросмотр rule-based.yaml: %d %s", r.Status, r.Code)
		}
		o := r.object(t)
		added, _ := o["added"].([]any)
		if !rtTplContainsKey(added, "external-controller-unix") {
			t.Errorf("предпросмотр rule-based.yaml: added без external-controller-unix: %v", added)
		}
		if o["kind"] != "template" || o["no_sources"] != false {
			t.Errorf("предпросмотр rule-based.yaml: kind=%v no_sources=%v", o["kind"], o["no_sources"])
		}
		if n, _ := o["sources"].(float64); n < 1 {
			t.Errorf("предпросмотр: источников %v, ожидался хотя бы один", o["sources"])
		}
		if n, _ := o["nodes"].(float64); n < 1 {
			t.Errorf("предпросмотр: узлов %v, ожидался хотя бы один", o["nodes"])
		}
		for _, key := range []string{"redir", "tproxy"} {
			if n, _ := o[key].(float64); n <= 0 {
				t.Errorf("предпросмотр: порт %s = %v", key, o[key])
			}
		}
		if _, ok := o["unix_unsupported"].(bool); !ok {
			t.Errorf("предпросмотр: нет булева unix_unsupported: %.200s", r.Data)
		}

		z := e.rtTplPreview("zkeen.yaml")
		if z.Status != http.StatusOK {
			t.Fatalf("предпросмотр zkeen.yaml: %d %s", z.Status, z.Code)
		}
		zAdded, _ := z.object(t)["added"].([]any)
		if rtTplContainsKey(zAdded, "external-controller-unix") {
			t.Errorf("предпросмотр zkeen.yaml: сокет уже есть в шаблоне, added = %v", zAdded)
		}

		if bad := e.rtTplPreview("awg-antifilter.yaml"); bad.Status != http.StatusBadRequest || bad.Code != "template_unknown" {
			t.Errorf("предпросмотр шаблона вне списка: %d %q, ожидалось 400 template_unknown", bad.Status, bad.Code)
		}
		if after := rtTplProfileCount(); after != before {
			t.Errorf("предпросмотр изменил profiles/: было %d файлов, стало %d", before, after)
		}
	})

	// Без источников профиль создаётся с пустым proxy-providers. Если ядро отвергает
	// группы include-all без единого провайдера, это находка по шаблону.
	t.Run("no_sources", func(t *testing.T) {
		e := root.with(t)
		e.rtTplDropNode()
		const name = rtTplPrefix + "no-sources"
		r := e.rtTplCreate(name, "rule-based.yaml")
		if r.Status != http.StatusOK {
			t.Fatalf("шаблон rule-based.yaml без источников отвергнут: %d %s %s", r.Status, r.Code, r.Detail)
		}
		got := rtTplReadProfile(t, name)
		if !strings.Contains(got, "proxy-providers: {}") {
			t.Errorf("без источников в профиле ожидался proxy-providers: {}")
		}
		rtTplRealCheck(t, name)
		p := e.rtTplPreview("rule-based.yaml")
		if p.Status != http.StatusOK {
			t.Fatalf("предпросмотр без источников: %d %s", p.Status, p.Code)
		}
		if o := p.object(t); o["no_sources"] != true || o["sources"] != float64(0) {
			t.Errorf("предпросмотр без источников: no_sources=%v sources=%v", o["no_sources"], o["sources"])
		}
	})
}

// rtTplContainsKey — среди added есть ключ.
func rtTplContainsKey(added []any, key string) bool {
	for _, v := range added {
		if s, _ := v.(string); s == key {
			return true
		}
	}
	return false
}

// --- копия профиля панели (D-04, D-11) -----------------------------------------------

const (
	rtCpCopy = "rt-copy"
	rtCpBad  = "rt-copy-bad"
	rtCpUser = "rt-copy-user"
	rtCpConf = "rt-copy-conf"
	rtCpSrc  = "rt-cp-src"
)

// rtCpRemove убирает профили и копии списков сценария (остатки прошлого прогона и свои).
func rtCpRemove() {
	for _, pat := range []string{
		filepath.Join(rtRtMihomoDir, "profiles", "rt-copy*.yaml"),
		filepath.Join(rtRtMihomoDir, "profiles", rtCpSrc+".yaml"),
		filepath.Join(rtRtMihomoDir, "rule_providers", "rt-copy*.txt"),
	} {
		files, _ := filepath.Glob(pat)
		for _, f := range files {
			_ = os.Remove(f)
		}
	}
}

// rtCpListPaths — пути списков правил профиля панели вида ./rule_providers/xcp-<имя>.txt.
func rtCpListPaths(text string) []string {
	return regexp.MustCompile(`\./rule_providers/xcp-[a-z0-9][a-z0-9-]*\.txt`).FindAllString(text, -1)
}

// rtCpDuplicateKey — строка верхнего уровня, которую ядро считает известным ключом:
// её повтор в конце файла ядро отвергает (поле задано дважды).
func rtCpDuplicateKey(t *testing.T, content string) string {
	t.Helper()
	for _, key := range []string{"mode", "log-level", "mixed-port", "allow-lan", "ipv6"} {
		if m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(key) + `:[ \t]+\S.*$`).FindString(content); m != "" {
			return m
		}
	}
	t.Fatal("в профиле панели нет известного скалярного ключа верхнего уровня для повтора")
	return ""
}

// rtCpExists — файл есть на диске.
func rtCpExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Трасса: маршрутизация Mihomo взята (группа и правило со списком dat, поэтому у профиля
// панели есть свои файлы списков) → копия xcp-main: ссылок на rule_providers/xcp- нет,
// рядом rule_providers/rt-copy-*.txt побайтно равные оригиналам, узлы по-прежнему из
// proxy_providers/xcp-*; отказ `mihomo -t` не оставляет ни профиля, ни копий; отпускание
// удаляет файлы xcp-* списков, копия и её списки остаются и принимаются mihomo -t;
// при отпущенном — 409 panel_absent; копия профиля пользователя и обычного config.yaml
// побайтная. Метка OneCore (покрытие CoreSpecific — TestRouterProfileActivatePID):
// взятие и копирование профиля не зависят от активного ядра.
func TestRouterProfileCopyPanel(t *testing.T) {
	routertest.Slow(t, "взятие маршрутизации Mihomo с «Применить», перезапуском и проверками mihomo -t")
	tg := routertest.OneCore(t, "копирование профиля панели Mihomo и проверка mihomo -t не зависят от активного ядра; применение профиля на обоих ядрах покрывает TestRouterProfileActivatePID", "TestRouterProfileActivatePID")
	if _, err := os.Stat(rtSaveBinary); err != nil {
		t.Skip("Mihomo не установлен на стенде")
	}
	e := rtNewSrc(t)
	e.freshDraft()
	e.rtRstIdle()
	rtCpRemove()
	t.Cleanup(rtCpRemove)

	// Список dat: самый короткий доменный список из каталога панели.
	lr := e.call(http.MethodGet, rtRoutingBase+"/lists", nil)
	if lr.Status != http.StatusOK {
		t.Fatalf("GET lists: %d %s", lr.Status, lr.Code)
	}
	var ref map[string]any
	best := 0.0
	entries, _ := lr.object(t)["lists"].([]any)
	for _, it := range entries {
		m, _ := it.(map[string]any)
		n, _ := m["count"].(float64)
		if m != nil && m["kind"] == "site" && n > 0 && (ref == nil || n < best) {
			ref, best = m, n
		}
	}
	if ref == nil {
		t.Fatal("в каталоге списков нет доменного списка dat")
	}

	m := rtCoresLiveMihomoTakeDraft(t, e, tg)
	save := e.call(http.MethodPost, rtRoutingBase+"/groups/save", map[string]any{
		"revision": e.rtRtRevision(),
		"group": map[string]any{
			"name": "rt-copy-group", "mode": "manual",
			"sources": map[string]any{"all": true},
			"members": []map[string]string{{"kind": "direct"}},
		},
	})
	if save.Status != http.StatusOK {
		t.Fatalf("groups/save: %d %s", save.Status, save.Code)
	}
	gid, _ := save.object(t)["group"].(map[string]any)["id"].(string)
	rule := e.call(http.MethodPost, rtRoutingBase+"/rules/save", map[string]any{
		"revision": e.rtRtRevision(),
		"rule": map[string]any{
			"enabled": true,
			"conds": []map[string]any{{
				"type": "geosite", "values": []string{},
				"lists": []map[string]any{{"file": ref["file"], "tag": ref["tag"], "kind": ref["kind"]}},
			}},
			"target": map[string]string{"kind": "group", "id": gid},
		},
	})
	if rule.Status != http.StatusOK {
		t.Fatalf("rules/save со списком: %d %s", rule.Status, rule.Code)
	}
	e.rtRtApplyOK("взятие маршрутизации Mihomo со списком")

	panelFile := rtTplProfilePath("xcp-main")
	panel, err := os.ReadFile(panelFile)
	if err != nil {
		t.Fatalf("профиль панели не записан: %v", err)
	}
	panelSum := rtRtSum(panel)
	paths := rtCpListPaths(string(panel))
	if len(paths) == 0 {
		t.Fatal("в профиле панели нет файлов списков rule_providers/xcp-*: сценарию нечего копировать")
	}
	originals := map[string][]byte{}
	for _, p := range paths {
		list := strings.TrimSuffix(strings.TrimPrefix(p, "./rule_providers/xcp-"), ".txt")
		raw, rerr := os.ReadFile(filepath.Join(rtRtMihomoDir, "rule_providers", "xcp-"+list+".txt"))
		if rerr != nil {
			t.Fatalf("файл списка %s не записан панелью: %v", p, rerr)
		}
		originals[list] = raw
	}

	// Предпросмотр и копия при профиле панели на диске.
	if pv := e.call(http.MethodGet, "/api/mihomo/profiles/preview?from=xcp-main", nil); pv.Status != http.StatusOK || pv.object(t)["kind"] != "copy_panel" {
		t.Errorf("предпросмотр xcp-main: %d %q, ожидалось kind copy_panel", pv.Status, pv.Code)
	}
	r := e.callSlow(http.MethodPost, "/api/mihomo/profiles/create", map[string]string{"name": rtCpCopy, "from": "xcp-main"})
	if r.Status != http.StatusOK {
		t.Fatalf("копия xcp-main: %d %s %s", r.Status, r.Code, r.Detail)
	}
	got := rtTplReadProfile(t, rtCpCopy)
	if strings.Contains(got, "rule_providers/xcp-") {
		t.Error("в копии остались ссылки на rule_providers/xcp-*")
	}
	if !strings.Contains(got, "proxy_providers/xcp-my.yaml") {
		t.Error("в копии нет ссылки на proxy_providers/xcp-my.yaml: узлы должны оставаться ссылками")
	}
	for list, want := range originals {
		path := filepath.Join(rtRtMihomoDir, "rule_providers", rtCpCopy+"-"+list+".txt")
		have, rerr := os.ReadFile(path)
		if rerr != nil {
			t.Errorf("копия списка %s не записана: %v", list, rerr)
			continue
		}
		if !bytes.Equal(have, want) {
			t.Errorf("копия списка %s отличается от оригинала", list)
		}
		if !strings.Contains(got, "./rule_providers/"+rtCpCopy+"-"+list+".txt") {
			t.Errorf("в копии не переписан путь списка %s", list)
		}
	}
	rtTplRealCheck(t, rtCpCopy)
	if after, _ := os.ReadFile(panelFile); rtRtSum(after) != panelSum {
		t.Error("копирование изменило профиль панели")
	}

	// Отказ mihomo -t: у настоящего файла панели его не воспроизвести, поэтому в файл
	// дописывается повтор известного ключа; панельный файл возвращается сразу же.
	info, err := os.Stat(panelFile)
	if err != nil {
		t.Fatal(err)
	}
	restore := func() { _ = os.WriteFile(panelFile, panel, info.Mode().Perm()) }
	t.Cleanup(restore)
	broken := append(append([]byte{}, panel...), []byte("\n"+rtCpDuplicateKey(t, string(panel))+"\n")...)
	if err := os.WriteFile(panelFile, broken, info.Mode().Perm()); err != nil {
		t.Fatalf("профиль панели не изменён: %v", err)
	}
	bad := e.callSlow(http.MethodPost, "/api/mihomo/profiles/create", map[string]string{"name": rtCpBad, "from": "xcp-main"})
	restore()
	if bad.Status != http.StatusUnprocessableEntity || bad.Code != "profile_invalid" {
		t.Errorf("копия с отказом ядра: %d %q, ожидалось 422 profile_invalid", bad.Status, bad.Code)
	}
	if rtCpExists(rtTplProfilePath(rtCpBad)) {
		t.Error("отказ ядра оставил файл профиля")
	}
	if left, _ := filepath.Glob(filepath.Join(rtRtMihomoDir, "rule_providers", rtCpBad+"-*.txt")); len(left) > 0 {
		t.Errorf("отказ ядра оставил копий списков: %d", len(left))
	}

	// Имя <профиль>-<список> неоднозначно: уже лежащий чужой файл с другим содержимым
	// не затирается копией и не удаляется при её откате (CR-01 ревью фазы).
	for list := range originals {
		foreign := filepath.Join(rtRtMihomoDir, "rule_providers", rtCpBad+"-"+list+".txt")
		foreignBody := []byte("rt-foreign.example\n")
		if err := os.WriteFile(foreign, foreignBody, 0o600); err != nil {
			t.Fatalf("чужой файл списка не записан: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(foreign) })
		clash := e.callSlow(http.MethodPost, "/api/mihomo/profiles/create", map[string]string{"name": rtCpBad, "from": "xcp-main"})
		if clash.Status != http.StatusConflict || clash.Code != "profile_exists" {
			t.Errorf("копия поверх чужого файла списка: %d %q, ожидалось 409 profile_exists", clash.Status, clash.Code)
		}
		if have, rerr := os.ReadFile(foreign); rerr != nil || !bytes.Equal(have, foreignBody) {
			t.Error("копия затёрла или удалила чужой файл списка")
		}
		if rtCpExists(rtTplProfilePath(rtCpBad)) {
			t.Error("отказ из-за занятого имени списка оставил файл профиля")
		}
		_ = os.Remove(foreign)
		break
	}

	// Отпустить и применить: файлы списков панели удалены, копия самостоятельна.
	if !m.rtCoresLiveRelease(t) {
		t.FailNow()
	}
	for _, p := range paths {
		if rtCpExists(filepath.Join(rtRtMihomoDir, strings.TrimPrefix(p, "./"))) {
			t.Errorf("после отпускания остался файл списка панели %s", p)
		}
	}
	for list, want := range originals {
		have, rerr := os.ReadFile(filepath.Join(rtRtMihomoDir, "rule_providers", rtCpCopy+"-"+list+".txt"))
		if rerr != nil || !bytes.Equal(have, want) {
			t.Errorf("после отпускания копия списка %s потеряна или изменена", list)
		}
	}
	rtTplRealCheck(t, rtCpCopy)

	// Профиля панели нет: копия и предпросмотр отвечают 409 panel_absent.
	if rtCpExists(panelFile) {
		t.Fatal("после отпускания файл профиля панели остался")
	}
	if r := e.callSlow(http.MethodPost, "/api/mihomo/profiles/create", map[string]string{"name": rtCpBad, "from": "xcp-main"}); r.Status != http.StatusConflict || r.Code != "panel_absent" {
		t.Errorf("копия xcp-main без файла: %d %q, ожидалось 409 panel_absent", r.Status, r.Code)
	}
	if r := e.call(http.MethodGet, "/api/mihomo/profiles/preview?from=xcp-main", nil); r.Status != http.StatusConflict || r.Code != "panel_absent" {
		t.Errorf("предпросмотр xcp-main без файла: %d %q, ожидалось 409 panel_absent", r.Status, r.Code)
	}

	// Копия профиля пользователя и обычного config.yaml — побайтная.
	srcText := "mixed-port: 7891\nmode: rule\nproxies: []\nproxy-groups: []\nrules:\n  - MATCH,DIRECT\n"
	if err := os.WriteFile(rtTplProfilePath(rtCpSrc), []byte(srcText), 0o600); err != nil {
		t.Fatalf("профиль-источник не записан: %v", err)
	}
	if pv := e.call(http.MethodGet, "/api/mihomo/profiles/preview?from="+rtCpSrc, nil); pv.Status != http.StatusOK || pv.object(t)["kind"] != "copy_user" {
		t.Errorf("предпросмотр профиля пользователя: %d %q, ожидалось kind copy_user", pv.Status, pv.Code)
	}
	if r := e.callSlow(http.MethodPost, "/api/mihomo/profiles/create", map[string]string{"name": rtCpUser, "from": rtCpSrc}); r.Status != http.StatusOK {
		t.Fatalf("копия профиля пользователя: %d %s", r.Status, r.Code)
	}
	if rtTplReadProfile(t, rtCpUser) != srcText || rtTplReadProfile(t, rtCpSrc) != srcText {
		t.Error("копия профиля пользователя не побайтная или источник изменён")
	}
	conf, err := os.ReadFile(filepath.Join(rtRtMihomoDir, "config.yaml"))
	if err != nil {
		t.Fatalf("config.yaml не читается: %v", err)
	}
	if pv := e.call(http.MethodGet, "/api/mihomo/profiles/preview?from=config.yaml", nil); pv.Status != http.StatusOK || pv.object(t)["kind"] != "copy_user" {
		t.Errorf("предпросмотр config.yaml: %d %q, ожидалось kind copy_user", pv.Status, pv.Code)
	}
	if r := e.callSlow(http.MethodPost, "/api/mihomo/profiles/create", map[string]string{"name": rtCpConf, "from": "config.yaml"}); r.Status != http.StatusOK {
		t.Fatalf("копия config.yaml: %d %s", r.Status, r.Code)
	}
	if rtTplReadProfile(t, rtCpConf) != string(conf) {
		t.Error("копия config.yaml не побайтная")
	}
}

// --- зависимые профили (D-05) --------------------------------------------------------

const rtDepPrefix = "rt-dep-"

const (
	rtDepA = "mixed-port: 7891\nmode: rule\nproxy-providers:\n  own:\n    type: file\n    path: ./proxy_providers/xcp-my.yaml\nproxies: []\nproxy-groups: []\nrules:\n  - MATCH,DIRECT\n"
	rtDepB = "mixed-port: 7891\nmode: rule\nproxy-providers:\n  own:\n    type: file\n    path: ./proxy_providers/own.yaml\nproxies: []\nproxy-groups: []\nrules:\n  - MATCH,DIRECT\n"
	// Битый YAML: разбор не удаётся, ссылку находит запасной поиск по тексту.
	rtDepBad = "proxy-providers: [\n  own:\n    path: proxy_providers/xcp-my.yaml\n"
)

// rtDepRemove убирает профили rt-dep-* (остатки прошлого прогона и свои).
func rtDepRemove() {
	files, _ := filepath.Glob(filepath.Join(rtRtMihomoDir, "profiles", rtDepPrefix+"*.yaml"))
	for _, f := range files {
		_ = os.Remove(f)
	}
}

// rtDepNames разбирает ответ deps и оставляет профили сценария (на стенде могут быть
// чужие профили пользователя).
func rtDepNames(t *testing.T, r rtSrcResp) []string {
	t.Helper()
	if r.Status != http.StatusOK {
		t.Fatalf("deps: %d %s", r.Status, r.Code)
	}
	list, _ := r.object(t)["profiles"].([]any)
	names := []string{}
	for _, it := range list {
		if s, _ := it.(string); strings.HasPrefix(s, rtDepPrefix) {
			names = append(names, s)
		}
	}
	return names
}

// Трасса: профили rt-dep-a (ссылка на xcp-my), rt-dep-b (без неё) и профиль с битым
// YAML со строкой path proxy_providers/xcp-my.yaml → deps?source=my называет a и битый,
// all=1 — тех же, неверный source — 400; источник «Мои узлы» удаляется и применяется,
// удаление не блокируется, файл rt-dep-a не меняется побайтно. Метка OneCore
// (покрытие CoreSpecific — TestRouterProfileActivatePID): поиск только читает файлы профилей.
func TestRouterProfileDeps(t *testing.T) {
	routertest.OneCore(t, "проверка зависимостей профилей Mihomo по файлам не зависит от активного ядра; применение профиля на обоих ядрах покрывает TestRouterProfileActivatePID", "TestRouterProfileActivatePID")
	if _, err := os.Stat(rtSaveBinary); err != nil {
		t.Skip("Mihomo не установлен на стенде")
	}
	e := rtNewSrc(t)
	rtDepRemove()
	t.Cleanup(rtDepRemove)
	if err := os.MkdirAll(filepath.Join(rtRtMihomoDir, "profiles"), 0o755); err != nil {
		t.Fatalf("каталог profiles/: %v", err)
	}
	profiles := map[string]string{
		rtDepPrefix + "a":   rtDepA,
		rtDepPrefix + "b":   rtDepB,
		rtDepPrefix + "bad": rtDepBad,
	}
	for name, text := range profiles {
		if err := os.WriteFile(rtTplProfilePath(name), []byte(text), 0o600); err != nil {
			t.Fatalf("профиль %s не записан: %v", name, err)
		}
	}
	want := []string{rtDepPrefix + "a", rtDepPrefix + "bad"}

	if got := rtDepNames(t, e.call(http.MethodGet, "/api/mihomo/profiles/deps?source=my", nil)); !slices.Equal(got, want) {
		t.Errorf("source=my: %v, ожидалось %v", got, want)
	}
	if got := rtDepNames(t, e.call(http.MethodGet, "/api/mihomo/profiles/deps?all=1", nil)); !slices.Equal(got, want) {
		t.Errorf("all=1: %v, ожидалось %v", got, want)
	}
	if got := rtDepNames(t, e.call(http.MethodGet, "/api/mihomo/profiles/deps?source=0123abcd", nil)); len(got) != 0 {
		t.Errorf("source=0123abcd: %v, ожидался пустой список", got)
	}
	for _, bad := range []string{"source=..%2Fmy", "source=MY", "source=0123ABCD", "source=my%0A", ""} {
		if r := e.call(http.MethodGet, "/api/mihomo/profiles/deps?"+bad, nil); r.Status != http.StatusBadRequest {
			t.Errorf("deps?%s: %d, ожидалось 400", bad, r.Status)
		}
	}

	// Удаление источника не блокируется, файлы пользователя не меняются.
	before := map[string]string{}
	for name := range profiles {
		before[name] = rtTplReadProfile(t, name)
	}
	e.rtTplPrepare(rtLinkText(t, "vless_ws"))
	e.rtTplDropNode()
	if rtCpExists(filepath.Join(rtRtMihomoDir, "proxy_providers", "xcp-my.yaml")) {
		t.Error("после удаления источника файл proxy_providers/xcp-my.yaml остался")
	}
	for name, text := range before {
		if got := rtTplReadProfile(t, name); got != text {
			t.Errorf("удаление источника изменило профиль %s", name)
		}
	}
	if got := rtDepNames(t, e.call(http.MethodGet, "/api/mihomo/profiles/deps?source=my", nil)); !slices.Equal(got, want) {
		t.Errorf("после удаления источника source=my: %v, ожидалось %v", got, want)
	}
}

// --- заполнение секций профиля панели (D-18 фазы 147) --------------------------------

// rtFillSniffer — значение секции sniffer из вида Mihomo.
func (e *rtSrc) rtFillSniffer() (value map[string]any, dirty bool) {
	e.t.Helper()
	sec := rtCoresSection(e.rtCoresView("mihomo"), "sniffer")
	if sec == nil {
		e.t.Fatal("в виде Mihomo нет секции sniffer")
	}
	value, _ = sec["value"].(map[string]any)
	dirty, _ = sec["dirty"].(bool)
	return value, dirty
}

// rtFillPresetSniffer сбрасывает в черновике только секцию sniffer Mihomo на
// встроенный пресет без «Применить» (работает в состояниях pending и panel),
// сохраняя родные main/inbounds/dns/other стенда (порты, tun, listeners).
func (e *rtSrc) rtFillPresetSniffer() {
	e.t.Helper()
	r := e.rtCoresPost("/preset", map[string]any{"kernel": "mihomo", "section": "sniffer"})
	if r.Status != http.StatusOK {
		e.t.Fatalf("пресет секции Mihomo sniffer: %d %s", r.Status, r.Code)
	}
}

// rtFillSnapshot сохраняет form и advanced всех 5 секций Mihomo из одного вида
// для последующего возврата в черновик через /cores/save.
func (e *rtSrc) rtFillSnapshot() map[string]rtCoresCtlPart {
	e.t.Helper()
	view := e.rtCoresView("mihomo")
	snap := make(map[string]rtCoresCtlPart, len(configlayer.MihomoSectionIDs))
	for _, id := range configlayer.MihomoSectionIDs {
		sec := rtCoresSection(view, id)
		if sec == nil {
			e.t.Fatalf("в виде Mihomo нет секции %s", id)
		}
		form := sec["form"]
		if form == nil {
			form = map[string]any{}
		}
		adv, _ := sec["advanced"].(string)
		snap[id] = rtCoresCtlPart{form: form, advanced: adv}
	}
	return snap
}

// rtFillRestoreDraft возвращает в черновик сохранённые секции Mihomo без «Применить».
// Ошибки отмечает через Errorf, чтобы сбой одной секции не прерывал остальные
// и не срывал rtCoresLiveCleanup.
func (e *rtSrc) rtFillRestoreDraft(snap map[string]rtCoresCtlPart) {
	e.t.Helper()
	for _, id := range configlayer.MihomoSectionIDs {
		p, ok := snap[id]
		if !ok {
			continue
		}
		r := e.rtCoresPost("/save", map[string]any{
			"kernel": "mihomo", "section": id, "form": p.form, "advanced": p.advanced,
		})
		if r.Status != http.StatusOK {
			e.t.Errorf("возврат секции Mihomo %s: %d %s", id, r.Status, r.Code)
		}
	}
}

// rtFillHasSkip — в секции sniffer есть skip-domain с записью шаблона.
func rtFillHasSkip(sniffer map[string]any) bool {
	list, _ := sniffer["skip-domain"].([]any)
	for _, it := range list {
		if s, _ := it.(string); s == "Mijia Cloud" {
			return true
		}
	}
	return false
}

// Трасса: Mihomo взят → POST fill {template} → секция sniffer в черновике получила ключи
// шаблона, файл панели не менялся → «Применить»: mihomo -t принял профиль панели, в нём
// sniffer шаблона и нет его proxy-providers (заглушка подписки) → неизвестный шаблон,
// профиль и пустой запрос — 400 invalid_input → Mihomo отпущен: fill — 409
// section_not_managed. Взят шаблон smart-antifilter: у zkeen в sniffer есть ссылка на
// набор правил rule-set:..., которого в профиле панели нет. Метка OneCore (покрытие
// CoreSpecific — TestRouterProfileActivatePID): заполнение секций не зависит от активного ядра.
func TestRouterCoresFill(t *testing.T) {
	routertest.Slow(t, "«Применить» с перезапуском Mihomo после fill шаблона и отпускание")
	tg := routertest.OneCore(t, "заполнение секций Mihomo из шаблона и проверка mihomo -t не зависят от активного ядра; применение профиля на обоих ядрах покрывает TestRouterProfileActivatePID", "TestRouterProfileActivatePID")
	if _, err := os.Stat(rtSaveBinary); err != nil {
		t.Skip("Mihomo не установлен на стенде")
	}
	const file = "smart-antifilter.yaml"
	e := rtNewSrc(t)
	e.freshDraft()
	e.rtRstIdle()
	tpl := e.rtTplContents()[file]
	if !strings.Contains(tpl, "https://example.com") || !strings.Contains(tpl, "Mijia Cloud") {
		t.Fatalf("шаблон %s больше не содержит заглушки подписки или skip-domain: сценарий устарел", file)
	}

	// Значения секций Mihomo переживают отпускание (D-09): сбрасываем на пресет
	// только секцию sniffer, чтобы убрать чужие ссылки rule-set из config.yaml стенда,
	// не затирая родные порты и tun/listeners в main/inbounds/dns/other. После
	// применения запоминаем снимок всех 5 секций и возвращаем его в черновик перед
	// отпусканием и в t.Cleanup.
	m := rtCoresLiveMihomoTakeDraft(t, e, tg)
	e.rtFillPresetSniffer()
	e.rtRtApplyOK("взятие маршрутизации Mihomo с пресетом sniffer")
	saved := e.rtFillSnapshot()
	t.Cleanup(func() {
		if !m.taken {
			return
		}
		c := e.with(t)
		c.rtRstIdle()
		c.rtFillRestoreDraft(saved)
	})
	panelFile := rtTplProfilePath("xcp-main")
	before, err := os.ReadFile(panelFile)
	if err != nil {
		t.Fatalf("профиль панели не записан: %v", err)
	}
	if v, _ := e.rtFillSniffer(); rtFillHasSkip(v) {
		t.Fatal("в секции sniffer до заполнения уже есть skip-domain шаблона: сценарий ничего бы не доказал")
	}

	r := e.rtCoresPost("/fill", map[string]any{"template": file})
	if r.Status != http.StatusOK {
		t.Fatalf("fill из шаблона: %d %s", r.Status, r.Code)
	}
	value, dirty := e.rtFillSniffer()
	if !dirty {
		t.Error("после fill секция sniffer не помечена изменённой")
	}
	if !rtFillHasSkip(value) || value["sniff"] == nil {
		t.Errorf("секция sniffer после fill без ключей шаблона: %v", value)
	}
	if after, _ := os.ReadFile(panelFile); !bytes.Equal(after, before) {
		t.Error("fill изменил файл профиля панели до «Применить»")
	}

	e.rtRtApplyOK("заполнение секций из шаблона")
	got := rtTplReadProfile(t, "xcp-main")
	rtTplRealCheck(t, "xcp-main")
	if !rtTplHasKey(got, "sniffer") || !strings.Contains(got, "Mijia Cloud") {
		t.Error("в профиле панели после применения нет sniffer шаблона")
	}
	if strings.Contains(got, "https://example.com") {
		t.Error("в профиль панели попали proxy-providers шаблона")
	}
	if !strings.Contains(got, "proxy_providers/xcp-my.yaml") {
		t.Error("в профиле панели пропал файл источника xcp-my")
	}

	for name, body := range map[string]map[string]any{
		"неизвестный шаблон":  {"template": "awg-antifilter.yaml"},
		"путь вместо шаблона": {"template": "../" + file},
		"профиля нет":         {"profile": "rt-fill-absent"},
		"профиль панели":      {"profile": "xcp-main"},
		"оба источника":       {"template": file, "profile": "rt-fill-absent"},
		"пустой запрос":       {},
	} {
		bad := e.rtCoresPost("/fill", body)
		if bad.Status != http.StatusBadRequest || bad.Code != "invalid_input" || bad.Params["key"] != "source" {
			t.Errorf("fill (%s): %d %q %v, ожидалось 400 invalid_input key=source", name, bad.Status, bad.Code, bad.Params)
		}
	}

	e.rtRstIdle()
	e.rtFillRestoreDraft(saved)
	if !m.rtCoresLiveRelease(t) {
		t.FailNow()
	}
	if r := e.rtCoresPost("/fill", map[string]any{"template": file}); r.Status != http.StatusConflict || r.Code != "section_not_managed" {
		t.Errorf("fill при отпущенном Mihomo: %d %q, ожидалось 409 section_not_managed", r.Status, r.Code)
	}
}
