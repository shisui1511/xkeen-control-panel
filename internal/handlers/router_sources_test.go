//go:build router

// router-area: sources

package handlers

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
)

// Проверка API источников на настоящей панели устройства: маршруты
// /api/configlayer/sources* вызываются по HTTPS с сессией, созданной на ПК
// (routertest.Panel). Вердикт — коды и тела ответов панели, контракт ключей —
// frontend/src/lib/sourcesContract.json. Черновик перед сценариями и после них
// сбрасывается. Подписка идёт из XCP_RT_SUBSCRIPTION_URL, полный адрес в
// сообщения не попадает.

const rtSourcesBase = "/api/configlayer/sources"

// rtSrcResp — разобранный ответ API.
type rtSrcResp struct {
	Status  int
	Raw     []byte
	Success bool              `json:"success"`
	Data    json.RawMessage   `json:"data"`
	Error   string            `json:"error"`
	Code    string            `json:"code"`
	Detail  string            `json:"detail"`
	Params  map[string]string `json:"params"`
}

// object разбирает data ответа в объект.
func (r rtSrcResp) object(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.Data, &m); err != nil {
		t.Fatalf("data ответа %d не объект: %v", r.Status, err)
	}
	return m
}

type rtSrc struct {
	t *testing.T
	p *routertest.Panel
}

func rtNewSrc(t *testing.T) *rtSrc {
	t.Helper()
	return &rtSrc{t: t, p: routertest.NewPanel(t)}
}

// rtNewSrcIn создаёт клиент панели для теста из семейства family: снимает общую
// подготовку всех прочих семейств, сохраняя подготовку family.
func rtNewSrcIn(t *testing.T, family string) *rtSrc {
	t.Helper()
	return &rtSrc{t: t, p: routertest.NewPanelForFamily(t, family)}
}

func (e *rtSrc) decode(status int, raw []byte) rtSrcResp {
	r := rtSrcResp{Status: status, Raw: raw}
	_ = json.Unmarshal(raw, &r)
	return r
}

func (e *rtSrc) call(method, path string, in any) rtSrcResp {
	e.t.Helper()
	status, raw, err := e.p.Call(method, path, in)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	return e.decode(status, raw)
}

// callSlow — как call, но с увеличенным пределом ожидания ответа (запрос идёт
// вместе с перезапуском ядра на панели).
func (e *rtSrc) callSlow(method, path string, in any) rtSrcResp {
	e.t.Helper()
	status, raw, err := e.p.CallSlow(method, path, in)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	return e.decode(status, raw)
}

// revision читает ревизию черновика из представления источников.
func (e *rtSrc) revision() int64 {
	e.t.Helper()
	r := e.call(http.MethodGet, rtSourcesBase, nil)
	if r.Status != http.StatusOK {
		e.t.Fatalf("GET %s: %d %s", rtSourcesBase, r.Status, r.Code)
	}
	rev, _ := r.object(e.t)["draft_revision"].(float64)
	return int64(rev)
}

// resetDraft сбрасывает черновик к применённому состоянию.
func (e *rtSrc) resetDraft() {
	e.t.Helper()
	rev := e.revision()
	r := e.call(http.MethodPost, "/api/configlayer/draft/reset", map[string]int64{"revision": rev})
	if r.Status != http.StatusOK {
		e.t.Fatalf("сброс черновика: %d %s", r.Status, r.Code)
	}
}

// freshDraft готовит постоянный слой к сценарию: черновик приводится к
// применённому состоянию, сброс повторяется при выходе из теста.
func (e *rtSrc) freshDraft() {
	e.t.Helper()
	e.resetDraft()
	e.t.Cleanup(func() { e.resetDraft() })
	// Сценарий мог запустить фоновую сборку, она перезапускает ядро уже после теста:
	// без ожидания следующий тест или проверка конца сессии застают ядро остановленным.
	e.t.Cleanup(func() { e.rtRstIdle() })
}

func rtLinkText(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(routertest.LinksDir(t), name+".txt"))
	if err != nil {
		t.Fatalf("данные ссылки %s: %v", name, err)
	}
	return strings.TrimSpace(string(data))
}

// rtReadLogFrom читает журнал с заданного смещения. Файл меньше смещения — ошибка
// (журнал ротирован).
func rtReadLogFrom(path string, offset int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	if st.Size() < offset {
		return "", io.ErrUnexpectedEOF
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return "", err
	}
	raw, err := io.ReadAll(io.LimitReader(f, 8<<20))
	return string(raw), err
}

// rtNoSecrets проверяет, что в теле нет ни одной из секретных строк. Сами строки
// в сообщение не попадают.
func rtNoSecrets(t *testing.T, label string, raw []byte, secrets ...string) {
	t.Helper()
	for i, s := range secrets {
		if s != "" && bytes.Contains(raw, []byte(s)) {
			t.Errorf("%s: в ответе есть секрет №%d", label, i+1)
		}
	}
}

// --- контракт ключей --------------------------------------------------------

type rtContractType struct {
	Required []string          `json:"required"`
	Optional []string          `json:"optional"`
	Children map[string]string `json:"children"`
}

func rtLoadContract(t *testing.T) map[string]rtContractType {
	t.Helper()
	return rtLoadContractFile(t, routertest.ContractFile(t))
}

// rtLoadContractFile читает файл контракта ключей по пути (источники и маршрутизация).
func rtLoadContractFile(t *testing.T, path string) map[string]rtContractType {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("контракт ответов: %v", err)
	}
	var c map[string]rtContractType
	if err := json.Unmarshal(raw, &c); err != nil {
		t.Fatalf("контракт ответов не JSON: %v", err)
	}
	return c
}

// rtAssertContractKeys обходит значение по контракту рекурсивно: у каждого объекта
// есть все обязательные ключи и нет ключей вне обязательных и необязательных.
// Нарушение называет путь и ключ.
func rtAssertContractKeys(t *testing.T, c map[string]rtContractType, value any, typeName, path string) {
	t.Helper()
	spec, ok := c[typeName]
	if !ok {
		t.Fatalf("%s: в контракте нет типа %s", path, typeName)
	}
	obj, ok := value.(map[string]any)
	if !ok {
		t.Errorf("%s: ожидался объект типа %s", path, typeName)
		return
	}
	allowed := map[string]bool{}
	for _, k := range spec.Required {
		allowed[k] = true
		if _, present := obj[k]; !present {
			t.Errorf("%s: нет обязательного ключа %q", path, k)
		}
	}
	for _, k := range spec.Optional {
		allowed[k] = true
	}
	for k := range obj {
		if !allowed[k] {
			t.Errorf("%s: лишний ключ %q", path, k)
		}
	}
	for key, child := range spec.Children {
		val, present := obj[key]
		if !present || val == nil {
			continue
		}
		switch {
		case strings.HasSuffix(child, "[]"):
			list, ok := val.([]any)
			if !ok {
				t.Errorf("%s.%s: ожидался массив", path, key)
				continue
			}
			for i, item := range list {
				rtAssertContractKeys(t, c, item, strings.TrimSuffix(child, "[]"), path+"."+key+"["+strconv.Itoa(i)+"]")
			}
		case strings.HasSuffix(child, "{}"):
			m, ok := val.(map[string]any)
			if !ok {
				t.Errorf("%s.%s: ожидалась карта", path, key)
				continue
			}
			for k, item := range m {
				rtAssertContractKeys(t, c, item, strings.TrimSuffix(child, "{}"), path+"."+key+"."+k)
			}
		default:
			rtAssertContractKeys(t, c, val, child, path+"."+key)
		}
	}
}

// --- маршруты -----------------------------------------------------------------

var rtSourceRoutes = []struct{ method, path string }{
	{http.MethodGet, rtSourcesBase},
	{http.MethodPost, rtSourcesBase + "/preview"},
	{http.MethodPost, rtSourcesBase + "/add"},
	{http.MethodPost, rtSourcesBase + "/update"},
	{http.MethodPost, rtSourcesBase + "/delete"},
	{http.MethodPost, rtSourcesBase + "/refresh"},
	{http.MethodPost, rtSourcesBase + "/reveal"},
	{http.MethodGet, rtSourcesBase + "/diagnostics?id=0&kernel=xray"},
	{http.MethodPost, rtSourcesBase + "/nodes/preview"},
	{http.MethodPost, rtSourcesBase + "/nodes/raw"},
	{http.MethodPost, rtSourcesBase + "/nodes/save"},
	{http.MethodPost, rtSourcesBase + "/nodes/delete"},
}

func rtBody(method string) any {
	if method == http.MethodPost {
		return map[string]any{}
	}
	return nil
}

// Без сессии маршруты отвечают 401, изменяющие без X-CSRF-Token — 403; метод не
// из контракта — 405.
func TestRouterSourcesProtected(t *testing.T) {
	routertest.CoreSpecific(t)
	e := rtNewSrc(t)
	e.freshDraft()
	for _, rt := range rtSourceRoutes {
		var body []byte
		if rt.method == http.MethodPost {
			body = []byte("{}")
		}
		status, _, err := e.p.Request(rt.method, rt.path, body, routertest.AuthNone)
		if err != nil {
			t.Fatalf("%s %s без сессии: %v", rt.method, rt.path, err)
		}
		if status != http.StatusUnauthorized {
			t.Errorf("%s %s без сессии: статус %d, ожидался 401", rt.method, rt.path, status)
		}
		if rt.method != http.MethodPost {
			continue
		}
		status, _, err = e.p.Request(rt.method, rt.path, body, routertest.AuthNoCSRF)
		if err != nil {
			t.Fatalf("%s %s без CSRF: %v", rt.method, rt.path, err)
		}
		if status != http.StatusForbidden {
			t.Errorf("%s %s без X-CSRF-Token: статус %d, ожидался 403", rt.method, rt.path, status)
		}
	}
	for _, rt := range rtSourceRoutes {
		other := http.MethodGet
		if rt.method == http.MethodGet {
			other = http.MethodPost
		}
		r := e.call(other, rt.path, rtBody(other))
		if r.Status != http.StatusMethodNotAllowed {
			t.Errorf("%s %s: статус %d, ожидался 405", other, rt.path, r.Status)
		}
	}
}

// Трасса: вставка ссылки → предпросмотр → «Добавить» → представление; затем
// остальные маршруты «Моих узлов» и коды ошибок.
func TestRouterSourcesMyNodesFlow(t *testing.T) {
	e := rtNewSrc(t)
	e.freshDraft()
	t.Cleanup(func() { e.with(t).resetDraft() })
	contract := rtLoadContract(t)
	link := rtLinkText(t, "vless_ws")
	secret := "11111111-1111-4111-8111-111111111111"
	other := rtLinkText(t, "trojan_ws")

	// preview
	pv := e.call(http.MethodPost, rtSourcesBase+"/preview", map[string]any{"text": link})
	if pv.Status != http.StatusOK {
		t.Fatalf("preview: %d %s", pv.Status, pv.Code)
	}
	rtNoSecrets(t, "preview", pv.Raw, secret)
	pvObj := pv.object(t)
	rtAssertContractKeys(t, contract, pvObj, "PreviewView", "data")
	token, _ := pvObj["token"].(string)
	my, _ := pvObj["my_nodes"].(map[string]any)
	if token == "" || my == nil || my["count"] != float64(1) {
		t.Fatalf("preview: токен %q, my_nodes %v", token, my)
	}

	// add
	rev := e.revision()
	add := e.call(http.MethodPost, rtSourcesBase+"/add", map[string]any{"revision": rev, "token": token})
	if add.Status != http.StatusOK {
		t.Fatalf("add: %d %s", add.Status, add.Code)
	}
	rtNoSecrets(t, "add", add.Raw, secret)
	if got, _ := add.object(t)["draft_revision"].(float64); int64(got) <= rev {
		t.Errorf("add: ревизия %v не выросла с %d", got, rev)
	}
	if again := e.call(http.MethodPost, rtSourcesBase+"/add", map[string]any{"revision": e.revision(), "token": token}); again.Status != http.StatusGone || again.Code != "preview_expired" {
		t.Errorf("повторный add: %d %q, ожидалось 410 preview_expired", again.Status, again.Code)
	}
	if bad := e.call(http.MethodPost, rtSourcesBase+"/add", map[string]any{"revision": rev, "token": "0000"}); bad.Status != http.StatusGone || bad.Code != "preview_expired" {
		t.Errorf("add с неизвестным токеном: %d %q", bad.Status, bad.Code)
	}

	// представление
	view := e.call(http.MethodGet, rtSourcesBase, nil)
	if view.Status != http.StatusOK {
		t.Fatalf("GET sources: %d", view.Status)
	}
	rtNoSecrets(t, "sources", view.Raw, secret)
	entryID := ""
	for _, s := range view.object(t)["sources"].([]any) {
		src := s.(map[string]any)
		if src["kind"] != "my" {
			continue
		}
		nodesList, _ := src["nodes"].([]any)
		if len(nodesList) != 1 {
			t.Fatalf("«Мои узлы»: узлов %d, ожидался 1", len(nodesList))
		}
		entryID, _ = nodesList[0].(map[string]any)["entry_id"].(string)
	}
	if entryID == "" {
		t.Fatal("в представлении нет узла «Моих узлов» с entry_id")
	}

	// nodes/raw отдаёт исходный текст целиком
	raw := e.call(http.MethodPost, rtSourcesBase+"/nodes/raw", map[string]string{"entry_id": entryID})
	if raw.Status != http.StatusOK || raw.object(t)["raw"] != link {
		t.Errorf("nodes/raw: статус %d, текст совпал: %v", raw.Status, raw.Status == http.StatusOK && raw.object(t)["raw"] == link)
	}
	if nf := e.call(http.MethodPost, rtSourcesBase+"/nodes/raw", map[string]string{"entry_id": "ffffffff"}); nf.Status != http.StatusNotFound || nf.Code != "node_not_found" {
		t.Errorf("nodes/raw неизвестной записи: %d %q", nf.Status, nf.Code)
	}

	// nodes/preview: тот же текст и запись; два узла — edit_single_node
	np := e.call(http.MethodPost, rtSourcesBase+"/nodes/preview", map[string]string{"text": link, "entry_id": entryID})
	if np.Status != http.StatusOK {
		t.Fatalf("nodes/preview: %d %s", np.Status, np.Code)
	}
	rtNoSecrets(t, "nodes/preview", np.Raw, secret)
	rtAssertContractKeys(t, contract, np.object(t), "PreviewView", "data")
	two := e.call(http.MethodPost, rtSourcesBase+"/nodes/preview", map[string]string{"text": link + "\n" + other})
	if two.Status != http.StatusBadRequest || two.Code != "edit_single_node" {
		t.Errorf("nodes/preview двух ссылок: %d %q", two.Status, two.Code)
	}
	// Нераспознанная строка: тот же отказ, а в data — предпросмотр с причиной по строке.
	broken := e.call(http.MethodPost, rtSourcesBase+"/nodes/preview", map[string]string{"text": "foo://broken"})
	if broken.Status != http.StatusBadRequest || broken.Code != "edit_single_node" {
		t.Errorf("nodes/preview нераспознанной строки: %d %q", broken.Status, broken.Code)
	} else {
		bv := broken.object(t)
		rtAssertContractKeys(t, contract, bv, "PreviewView", "data")
		if errs, _ := bv["errors"].([]any); len(errs) != 1 {
			t.Errorf("предпросмотр отказа без причины по строке: %v", bv["errors"])
		}
	}

	// nodes/save: устаревшая ревизия, две ссылки, успех
	if st := e.call(http.MethodPost, rtSourcesBase+"/nodes/save", map[string]any{"revision": 0, "entry_id": entryID, "name": "x", "text": link}); st.Status != http.StatusConflict || st.Code != "draft_conflict" {
		t.Errorf("nodes/save со старой ревизией: %d %q", st.Status, st.Code)
	}
	if sv := e.call(http.MethodPost, rtSourcesBase+"/nodes/save", map[string]any{"revision": e.revision(), "entry_id": entryID, "name": "x", "text": link + "\n" + other}); sv.Status != http.StatusBadRequest || sv.Code != "edit_single_node" {
		t.Errorf("nodes/save двух ссылок: %d %q", sv.Status, sv.Code)
	}
	ok := e.call(http.MethodPost, rtSourcesBase+"/nodes/save", map[string]any{"revision": e.revision(), "entry_id": entryID, "name": "Переименован", "text": link})
	if ok.Status != http.StatusOK {
		t.Fatalf("nodes/save: %d %s", ok.Status, ok.Code)
	}
	rtNoSecrets(t, "nodes/save", ok.Raw, secret)

	// update «Моих узлов»: выключить и включить; лишнее поле — 400
	for _, enabled := range []bool{false, true} {
		up := e.call(http.MethodPost, rtSourcesBase+"/update", map[string]any{"revision": e.revision(), "id": "my", "patch": map[string]any{"enabled": enabled}})
		if up.Status != http.StatusOK {
			t.Errorf("update enabled=%v: %d %s", enabled, up.Status, up.Code)
		}
	}
	if up := e.call(http.MethodPost, rtSourcesBase+"/update", map[string]any{"revision": e.revision(), "id": "my", "patch": map[string]any{"name": "x"}}); up.Status != http.StatusBadRequest || up.Code != "invalid_request" {
		t.Errorf("update имени «Моих узлов»: %d %q", up.Status, up.Code)
	}
	if up := e.call(http.MethodPost, rtSourcesBase+"/update", map[string]any{"revision": e.revision(), "id": "ffffffff", "patch": map[string]any{"enabled": false}}); up.Status != http.StatusNotFound || up.Code != "source_not_found" {
		t.Errorf("update неизвестного источника: %d %q", up.Status, up.Code)
	}

	// диагностика: неизвестный источник и «Мои узлы» (ответа провайдера нет)
	if d := e.call(http.MethodGet, rtSourcesBase+"/diagnostics?id=nope&kernel=xray", nil); d.Status != http.StatusNotFound || d.Code != "source_not_found" {
		t.Errorf("diagnostics неизвестного источника: %d %q", d.Status, d.Code)
	}
	if d := e.call(http.MethodGet, rtSourcesBase+"/diagnostics?id=my&kernel=xray", nil); d.Status != http.StatusBadRequest || d.Code != "invalid_request" {
		t.Errorf("diagnostics «Моих узлов»: %d %q", d.Status, d.Code)
	}

	// ввод больше 1 МиБ доходит до распознавателя и получает too_large, а не
	// безликий invalid_request; тело больше общего предела API (2 МиБ) отсекает
	// middleware.MaxBytes ответом 413 до обработчика
	big := []byte(`{"text":"` + strings.Repeat("a", (1<<20)+4096) + `"}`)
	status, bigRaw, err := e.p.Request(http.MethodPost, rtSourcesBase+"/preview", big, routertest.AuthFull)
	if err != nil {
		t.Fatalf("большой ввод: %v", err)
	}
	if br := e.decode(status, bigRaw); br.Status != http.StatusOK {
		t.Errorf("ввод больше 1 МиБ: %d %q", br.Status, br.Code)
	} else if errs, _ := br.object(t)["errors"].([]any); len(errs) != 1 ||
		!strings.Contains(string(br.Data), `"too_large"`) {
		t.Errorf("ввод больше 1 МиБ без too_large: %.200s", br.Data)
	}
	huge := []byte(`{"text":"` + strings.Repeat("a", (3<<20)) + `"}`)
	status, hugeRaw, err := e.p.Request(http.MethodPost, rtSourcesBase+"/preview", huge, routertest.AuthFull)
	if err != nil {
		t.Fatalf("большое тело: %v", err)
	}
	if hr := e.decode(status, hugeRaw); hr.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("тело больше общего предела API: %d %q", hr.Status, hr.Code)
	}

	// nodes/delete: запись удаляется, повторное удаление — 404
	del := e.call(http.MethodPost, rtSourcesBase+"/nodes/delete", map[string]any{"revision": e.revision(), "entry_id": entryID})
	if del.Status != http.StatusOK {
		t.Fatalf("nodes/delete: %d %s", del.Status, del.Code)
	}
	if again := e.call(http.MethodPost, rtSourcesBase+"/nodes/delete", map[string]any{"revision": e.revision(), "entry_id": entryID}); again.Status != http.StatusNotFound || again.Code != "node_not_found" {
		t.Errorf("повторное nodes/delete: %d %q", again.Status, again.Code)
	}

	// AWG2-01..AWG2-05 по живому HTTP API панели: предпросмотр контейнера vpn://
	// (AWG 3.1 + AnyTLS), маскирование секретов и точные коды отказов
	// (awg_v3_conflict, ssr_removed, vpn_legacy_api_v1_eol).
	const (
		vpnPriv = "aGVsbG93b3JsZHRoaXNpc2EzdHdvYnl0ZWtleTAwMDE="
		vpnPub  = "cGVlcnB1YmxpY2tleXRoaXNpc2EzdHdvYnl0ZWtleTA="
		vpnHPK  = "aGVhZGVycHJvdGVjdGlvbmtleTMyYnl0ZXM5ODc2NTQ="
		anyPass = "AnyTLSLiveHttpSecret99"
	)
	wgAWG31 := "[Interface]\nPrivateKey = " + vpnPriv + "\nAddress = 10.66.66.2/32\nDNS = $PRIMARY_DNS, $SECONDARY_DNS\nVersion = 3.1\nJc = 4\nJmin = 10\nJmax = 50\nS1 = 20\nS2 = 30\nH1 = 101-109\nH2 = 201-209\nH3 = 301-309\nH4 = 401-409\nHeaderProtectionKey = " + vpnHPK + "\nCPA = 8-32\nip-stack = system\ncongestion-controller = bbr\n\n[Peer]\nPublicKey = " + vpnPub + "\nEndpoint = node11.example:51820\nAllowedIPs = 0.0.0.0/0\nPersistentKeepalive = 25\n"
	vpnDoc, err := json.Marshal(map[string]any{
		"config_version": 2,
		"description":    "RT VPN Profile",
		"dns1":           "192.0.2.53",
		"dns2":           "198.51.100.53",
		"containers": []any{
			map[string]any{
				"container": "amnezia-awg2",
				"awg":       map[string]any{"last_config": wgAWG31},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	packVPN := func(raw []byte) string {
		var zbuf bytes.Buffer
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(raw)))
		zbuf.Write(hdr[:])
		zw := zlib.NewWriter(&zbuf)
		if _, werr := zw.Write(raw); werr != nil {
			t.Fatal(werr)
		}
		if cerr := zw.Close(); cerr != nil {
			t.Fatal(cerr)
		}
		return "vpn://" + base64.RawURLEncoding.EncodeToString(zbuf.Bytes())
	}
	vpnLink := packVPN(vpnDoc)
	anyLink := "anytls://" + anyPass + "@node12.example/?sni=sni12.example#RT-AnyTLS"
	pvS07 := e.call(http.MethodPost, rtSourcesBase+"/preview", map[string]any{
		"text": vpnLink + "\n" + anyLink,
	})
	if pvS07.Status != http.StatusOK {
		t.Fatalf("preview vpn:// + anytls://: %d %s", pvS07.Status, pvS07.Code)
	}
	rtNoSecrets(t, "preview vpn:// + anytls://", pvS07.Raw, vpnPriv, vpnHPK, anyPass, vpnLink)
	pvS07Obj := pvS07.object(t)
	rtAssertContractKeys(t, contract, pvS07Obj, "PreviewView", "data")
	if myS07, _ := pvS07Obj["my_nodes"].(map[string]any); myS07 == nil || myS07["count"] != float64(2) {
		t.Errorf("preview vpn:// + anytls://: my_nodes=%v, ожидалось count=2", myS07)
	}

	// Негативные коды по HTTP API: awg_v3_conflict, ssr_removed, vpn_legacy_api_v1_eol
	conflictAWG := "awg://" + url.QueryEscape(vpnPriv) + "@node11.example:51820?publickey=" + url.QueryEscape(vpnPub) + "&version=3&j1=bad"
	v1VPN := packVPN([]byte(`{"config_version":1,"api_endpoint":"https://gw.example/v1","auth_data":"LegacyHttpSecret88"}`))
	pvNeg := e.call(http.MethodPost, rtSourcesBase+"/preview", map[string]any{
		"text": strings.Join([]string{conflictAWG, "ssr://c2VydmVy", v1VPN}, "\n"),
	})
	if pvNeg.Status != http.StatusOK {
		t.Fatalf("preview негативных входов S07: %d %s", pvNeg.Status, pvNeg.Code)
	}
	rtNoSecrets(t, "preview негативных входов S07", pvNeg.Raw, vpnPriv, "LegacyHttpSecret88", v1VPN)
	negRaw := string(pvNeg.Data)
	for _, wantCode := range []string{`"awg_v3_conflict"`, `"ssr_removed"`, `"vpn_legacy_api_v1_eol"`} {
		if !strings.Contains(negRaw, wantCode) {
			t.Errorf("preview негативных входов S07 не содержит код %s: %.300s", wantCode, negRaw)
		}
	}
}

// Предпросмотр смешанного ввода: ссылка узла, адрес подписки из окружения и
// строка, которую панель не распознаёт. Ключи ответа сверяются с контрактом на
// каждом уровне. Подписка настоящая: без XCP_RT_SUBSCRIPTION_URL тест пропущен.
func TestRouterSourcesSubscriptionFlow(t *testing.T) {
	routertest.OneCore(t, "поток добавления и обновления подписки через API источников не зависит от активного ядра", "TestRouterSourcesProtected")
	subURL := os.Getenv("XCP_RT_SUBSCRIPTION_URL")
	if subURL == "" {
		t.Skip("нет XCP_RT_SUBSCRIPTION_URL: настоящая подписка не задана")
	}
	e := rtNewSrc(t)
	e.freshDraft()
	t.Cleanup(func() { e.with(t).resetDraft() })
	contract := rtLoadContract(t)
	link := rtLinkText(t, "vless_ws")
	secrets := []string{subURL, url.QueryEscape(subURL)}
	if u, err := url.Parse(subURL); err == nil {
		secrets = append(secrets, strings.Trim(u.Path, "/"), u.RawQuery)
	}

	pv := e.call(http.MethodPost, rtSourcesBase+"/preview", map[string]any{"text": link + "\n" + subURL + "\nfoo://x"})
	if pv.Status != http.StatusOK {
		t.Fatalf("preview: %d %s", pv.Status, pv.Code)
	}
	rtNoSecrets(t, "preview", pv.Raw, secrets...)
	pvObj := pv.object(t)
	rtAssertContractKeys(t, contract, pvObj, "PreviewView", "data")
	subs, _ := pvObj["subscriptions"].([]any)
	if len(subs) != 1 {
		t.Fatalf("preview: подписок %d, ожидалась 1", len(subs))
	}
	kernels, _ := subs[0].(map[string]any)["kernels"].(map[string]any)
	for _, k := range []string{"xray", "mihomo"} {
		if _, ok := kernels[k]; !ok {
			t.Errorf("preview: у подписки нет ядра %s", k)
		}
	}
	if errs, _ := pvObj["errors"].([]any); len(errs) == 0 {
		t.Error("preview: строка foo://x не дала ошибки")
	}
	token, _ := pvObj["token"].(string)

	add := e.call(http.MethodPost, rtSourcesBase+"/add", map[string]any{"revision": e.revision(), "token": token})
	if add.Status != http.StatusOK {
		t.Fatalf("add: %d %s", add.Status, add.Code)
	}
	rtNoSecrets(t, "add", add.Raw, secrets...)

	view := e.call(http.MethodGet, rtSourcesBase, nil)
	rtNoSecrets(t, "sources", view.Raw, secrets...)
	subID := ""
	for _, s := range view.object(t)["sources"].([]any) {
		src := s.(map[string]any)
		if src["kind"] != "my" {
			subID, _ = src["id"].(string)
		}
	}
	if subID == "" {
		t.Fatal("в представлении нет подписки")
	}

	// reveal отдаёт адрес целиком, и только он
	rv := e.call(http.MethodPost, rtSourcesBase+"/reveal", map[string]string{"id": subID})
	if rv.Status != http.StatusOK || rv.object(t)["url"] != subURL {
		t.Errorf("reveal: статус %d, адрес совпал: %v", rv.Status, rv.Status == http.StatusOK && rv.object(t)["url"] == subURL)
	}

	// диагностика и правка не раскрывают адрес
	for _, k := range []string{"xray", "mihomo"} {
		d := e.call(http.MethodGet, rtSourcesBase+"/diagnostics?id="+subID+"&kernel="+k, nil)
		if d.Status != http.StatusOK {
			t.Errorf("diagnostics %s: %d %s", k, d.Status, d.Code)
			continue
		}
		rtNoSecrets(t, "diagnostics "+k, d.Raw, secrets...)
	}
	up := e.call(http.MethodPost, rtSourcesBase+"/update", map[string]any{"revision": e.revision(), "id": subID, "patch": map[string]any{"name": "Проверка"}})
	if up.Status != http.StatusOK {
		t.Errorf("update: %d %s", up.Status, up.Code)
	}
	rtNoSecrets(t, "update", up.Raw, secrets...)

	// refresh: итог совпадает с контрактом; адрес не раскрыт
	rf := e.call(http.MethodPost, rtSourcesBase+"/refresh", map[string]string{"id": subID})
	if rf.Status != http.StatusOK {
		t.Fatalf("refresh: %d %s", rf.Status, rf.Code)
	}
	rtNoSecrets(t, "refresh", rf.Raw, secrets...)
	rtAssertContractKeys(t, contract, rf.object(t), "RefreshOutcome", "data")

	// delete подписки
	del := e.call(http.MethodPost, rtSourcesBase+"/delete", map[string]any{"revision": e.revision(), "id": subID})
	if del.Status != http.StatusOK {
		t.Errorf("delete: %d %s", del.Status, del.Code)
	}
	rtNoSecrets(t, "delete", del.Raw, secrets...)
	e.resetDraft()
}
