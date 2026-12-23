//go:build router

// router-area: sources

package sources

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// Инварианты подписок, которые дёшево проверить без провайдера: классификация
// отказов D-32, разбор ответа и заглушек, метаданные, снимки, наборы по ядрам и
// фиксация ожидающих снимков. Данные узлов — ссылки из testdata/links; вердикт —
// настоящие эмиттеры узлов и настоящая файловая система устройства.

// rtNodes читает узлы из ссылок testdata/links по именам файлов.
func rtNodes(t *testing.T, names ...string) []nodes.Node {
	t.Helper()
	out := make([]nodes.Node, 0, len(names))
	for _, name := range names {
		rec := nodes.Recognize(inputOf(rtLink(t, name)))
		if len(rec.Nodes) != 1 {
			t.Fatalf("ссылка %s: узлов %d", name, len(rec.Nodes))
		}
		out = append(out, rec.Nodes[0])
	}
	return out
}

// Счётчик «рабочих узлов» ответа считает полные дубли один раз: тот же узел в
// нескольких конфигурациях Xray-JSON не раздувает «N для Xray» против карточки.
func TestRouterUsableCountCollapsesDuplicates(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	one := rtNodes(t, "vless_ws")
	two := rtNodes(t, "vless_ws", "trojan_grpc")
	list := append(append(append([]nodes.Node{}, one...), one...), two...)
	if got := usableCount(list); got != 2 {
		t.Fatalf("узлов в ответе %d (с дублями), счётчик %d, нужно 2", len(list), got)
	}
}

func TestRouterClassifyTransportErrors(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	const token = "pathtoken9999"
	u := &url.URL{Scheme: "https", Host: "provider.invalid", Path: "/" + token}
	wrap := func(err error) error { return &url.Error{Op: "Get", URL: u.String(), Err: err} }
	cases := []struct {
		name      string
		err       error
		connected bool
		dnsOK     bool
		code      string
	}{
		{"dns", wrap(&net.DNSError{Err: "no such host", Name: "provider.invalid", IsNotFound: true}), false, false, nodes.CodeDNSFailed},
		{"tls", wrap(x509.UnknownAuthorityError{}), true, true, nodes.CodeTLSError},
		{"ssrf", wrap(fmt.Errorf("dial: %w", utils.ErrPrivateNetwork)), false, false, nodes.CodeSSRFBlocked},
		{"timeout after response started", wrap(context.DeadlineExceeded), true, true, nodes.CodeTimeout},
		{"timeout before dns", wrap(context.DeadlineExceeded), false, false, nodes.CodeTimeout},
		{"timeout after dns without connection", wrap(context.DeadlineExceeded), false, true, nodes.CodeUnreachableDirect},
		{"refused", wrap(&net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}), false, true, nodes.CodeUnreachableDirect},
		{"broken after connect", wrap(io.ErrUnexpectedEOF), true, true, nodes.CodeServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyTransportErr(tc.err, u, tc.connected, tc.dnsOK)
			if got == nil || got.Code != tc.code {
				t.Fatalf("код %v, нужен %s", got, tc.code)
			}
			if strings.Contains(got.Error(), token) || strings.Contains(got.Detail, token) {
				t.Error("токен из пути адреса попал в ошибку")
			}
			if strings.Contains(got.Detail, "https://provider.invalid/") {
				t.Error("в Detail остался исходный адрес")
			}
		})
	}

	for status, code := range map[int]string{401: nodes.CodeHTTPAuth, 403: nodes.CodeHTTPAuth, 404: nodes.CodeHTTPAuth, 500: nodes.CodeServerError, 502: nodes.CodeServerError} {
		got := classifyStatus(status)
		if got == nil || got.Code != code || got.HTTPStatus != status || got.Params["status"] != fmt.Sprint(status) {
			t.Errorf("статус %d: %+v", status, got)
		}
		if g := statusGroup(got.Code); (code == nodes.CodeHTTPAuth) != (g == StatusRejected) || (code == nodes.CodeServerError) != (g == StatusNetwork) {
			t.Errorf("группа статуса %d: %s", status, g)
		}
	}
	if classifyStatus(200) != nil {
		t.Error("200 не должен быть ошибкой")
	}
}

func TestRouterEvaluateBody(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	proxy := func(name, server string, port int, extra string) string {
		return fmt.Sprintf("  - {name: %s, type: ss, server: %s, port: %d, cipher: aes-128-gcm, password: secret-%s%s}\n", name, server, port, name, extra)
	}
	clash := func(parts ...string) []byte { return []byte("proxies:\n" + strings.Join(parts, "")) }

	t.Run("all stubs", func(t *testing.T) {
		p, serr := evaluateBody(clash(proxy("a", "0.0.0.0", 1, ""), proxy("b", "127.0.0.1", 443, "")), "")
		if serr == nil || serr.Code != nodes.CodeAllStubs || p.Stubs != 2 || len(p.Working) != 0 {
			t.Fatalf("одни заглушки: %+v %+v", serr, p)
		}
		if g := statusGroup(serr.Code); g != StatusRejected {
			t.Errorf("группа: %s", g)
		}
	})
	t.Run("working among stubs", func(t *testing.T) {
		p, serr := evaluateBody(clash(proxy("w1", "203.0.113.5", 8388, ""), proxy("w2", "203.0.113.6", 8388, ""),
			proxy("s1", "0.0.0.0", 1, ""), proxy("s2", "127.0.0.1", 443, ""), proxy("s3", "203.0.113.7", 1, "")), "")
		if serr != nil || len(p.Working) != 2 || p.Stubs != 3 || p.Total != 5 {
			t.Fatalf("рабочие среди заглушек: %+v %+v", serr, p)
		}
	})
	t.Run("empty", func(t *testing.T) {
		_, serr := evaluateBody([]byte("  \n"), "")
		if serr == nil || serr.Code != nodes.CodeEmptyResponse || statusGroup(serr.Code) != StatusProviderError {
			t.Fatalf("пустой ответ: %+v", serr)
		}
	})
	t.Run("html", func(t *testing.T) {
		for _, tc := range []struct{ body, ct string }{
			{"<!DOCTYPE html><html></html>", ""},
			{"<head><title>x</title></head>", ""},
			{"proxies:\n", "text/html; charset=utf-8"},
		} {
			_, serr := evaluateBody([]byte(tc.body), tc.ct)
			if serr == nil || serr.Code != nodes.CodeHTMLResponse || statusGroup(serr.Code) != StatusProviderError {
				t.Errorf("HTML %q: %+v", tc.ct, serr)
			}
		}
	})
}

func TestRouterFetchRequestHeaders(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	e := rtNewEnvWith(t, false, false, func(d *Deps) {
		d.Device = rtDevice
		d.HWID = func() string { return "A1B2C3D4E5F6" }
		d.KernelVersion = func(k string) string {
			if k == kernelMihomo {
				return "v1.19.38"
			}
			return ""
		}
	})
	ctx := context.Background()
	const target = "https://provider.invalid/sub"
	x, serr := e.svc.newFetchRequest(ctx, target, kernelXray, "A1B2C3D4E5F6", false)
	if serr != nil {
		t.Fatal(serr)
	}
	m, serr := e.svc.newFetchRequest(ctx, target, kernelMihomo, "A1B2C3D4E5F6", false)
	if serr != nil {
		t.Fatal(serr)
	}
	if x.Header.Get("User-Agent") != uaXray || m.Header.Get("User-Agent") != "ClashMeta/1.19.38; mihomo/1.19.38" {
		t.Errorf("User-Agent: %q и %q", x.Header.Get("User-Agent"), m.Header.Get("User-Agent"))
	}
	for _, h := range []string{"x-hwid", "x-device-os", "x-device-model", "x-ver-os"} {
		if x.Header.Get(h) == "" || x.Header.Get(h) != m.Header.Get(h) {
			t.Errorf("заголовок %s: %q и %q", h, x.Header.Get(h), m.Header.Get(h))
		}
	}
	locked, _ := e.svc.newFetchRequest(ctx, target, kernelXray, "A1B2C3D4E5F6", true)
	if locked.Header.Get("x-hwid") != "" || locked.Header.Get("x-device-os") == "" {
		t.Errorf("источник с x-hwid-not-supported: %v", locked.Header)
	}
	for _, bad := range []string{"ftp://provider.invalid/x", "file:///etc/passwd", "http:///x", "::"} {
		if _, serr := e.svc.newFetchRequest(ctx, bad, kernelXray, "", false); serr == nil || serr.Code != nodes.CodeInvalidURL {
			t.Errorf("адрес %q принят: %+v", bad, serr)
		}
	}

	// Свой HWID источника заменяет общий; x-hwid-not-supported отключает HWID.
	if h, lk := e.svc.sourceHWID(SubscriptionConfig{HWID: " CUSTOM0001 "}, Meta{}); h != "CUSTOM0001" || lk {
		t.Errorf("свой HWID: %q %v", h, lk)
	}
	if h, lk := e.svc.sourceHWID(SubscriptionConfig{}, Meta{}); h != "A1B2C3D4E5F6" || lk {
		t.Errorf("общий HWID: %q %v", h, lk)
	}
	if h, lk := e.svc.sourceHWID(SubscriptionConfig{HWID: "CUSTOM0001"}, Meta{HWIDLocked: true}); h != "" || !lk {
		t.Errorf("HWID при x-hwid-not-supported: %q %v", h, lk)
	}
}

// zeroReader бесконечно отдаёт нули и считает прочитанное.
type zeroReader struct{ n int64 }

func (z *zeroReader) Read(p []byte) (int, error) {
	z.n += int64(len(p))
	return len(p), nil
}

func TestRouterReadBodyLimit(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	const limit = 1 << 16
	zr := &zeroReader{}
	body, serr := readBody(zr, limit)
	if body != nil || serr == nil || serr.Code != nodes.CodeTooLarge {
		t.Fatalf("тело без конца: %+v", serr)
	}
	if zr.n > limit+8192 {
		t.Errorf("прочитано %d байт при пределе %d", zr.n, limit)
	}
	if got, serr := readBody(strings.NewReader(strings.Repeat("a", limit)), limit); serr != nil || len(got) != limit {
		t.Errorf("тело ровно в предел: %v", serr)
	}
	if maxFetchBody != 10<<20 {
		t.Errorf("предел тела: %d", maxFetchBody)
	}
}

func TestRouterParseMeta(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	now := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	h := http.Header{}
	h.Set("Subscription-Userinfo", "upload=1; download=2; total=3; expire=1893456000")
	h.Set("Profile-Title", "base64:0JjQvNGP")
	h.Set("Profile-Update-Interval", "6")
	h.Set("Support-Url", "javascript:alert(1)")
	h.Set("Profile-Web-Page-Url", "https://cab.example/")
	h.Set("Announce", "base64:0JLQvdC40LzQsNC90LjQtQ==")
	h.Set("X-Hwid-Not-Supported", "true")
	m := parseMeta(h, now)
	if m.Upload != 1 || m.Download != 2 || m.Total != 3 || m.Expire != 1893456000 {
		t.Errorf("трафик и срок: %+v", m)
	}
	if m.Title != "Имя" || m.IntervalH != 6 || m.SupportURL != "" || m.WebURL != "https://cab.example/" || m.Announce != "Внимание" || !m.HWIDLocked || !m.UpdatedAt.Equal(now) {
		t.Errorf("метаданные: %+v", m)
	}

	h = http.Header{}
	h.Set("Profile-Title", "Name\x00\x1b[31m"+strings.Repeat("я", 300))
	h.Set("Support-Url", "data:text/html,x")
	h.Set("Profile-Web-Page-Url", "ftp://x.example/")
	h.Set("Profile-Update-Interval", "-3")
	m = parseMeta(h, now)
	if strings.ContainsAny(m.Title, "\x00\x1b") || len([]rune(m.Title)) > maxTitleRunes || m.SupportURL != "" || m.WebURL != "" || m.IntervalH != 0 || m.HWIDLocked {
		t.Errorf("недоверенные заголовки: %+v", m)
	}
	if m := parseMeta(nil, now); m.Title != "" || !m.UpdatedAt.Equal(now) {
		t.Errorf("без заголовков: %+v", m)
	}

	// previewMeta: ответы 500/404/429 не переносят метаданные, а доверенные
	// отказы (401/403/all_stubs) дают только отображаемые поля без HWIDLocked/IntervalH.
	errMeta := Meta{Title: "Провайдер", WebURL: "https://cab.example/", IntervalH: 6, HWIDLocked: true}
	if got := previewMeta(now, map[string]*kernelOutcome{
		kernelXray:   {Err: classifyStatus(http.StatusInternalServerError), Meta: errMeta},
		kernelMihomo: {Err: classifyStatus(http.StatusNotFound), Meta: errMeta},
	}); got != (Meta{}) {
		t.Errorf("previewMeta для 500/404 должен игнорировать метаданные, получили %+v", got)
	}
	gotRej := previewMeta(now, map[string]*kernelOutcome{
		kernelXray: {Err: classifyStatus(http.StatusForbidden), Meta: errMeta},
	})
	if gotRej.Title != "Провайдер" || gotRej.WebURL != "https://cab.example/" || gotRej.HWIDLocked || gotRej.IntervalH != 0 {
		t.Errorf("previewMeta для 403 должен брать только displayOnly, получили %+v", gotRej)
	}
	gotStubs := previewMeta(now, map[string]*kernelOutcome{
		kernelXray: {Err: nodes.NewError(nodes.CodeAllStubs), Meta: errMeta},
	})
	if gotStubs.Title != "Провайдер" || gotStubs.HWIDLocked || gotStubs.IntervalH != 0 {
		t.Errorf("previewMeta для all_stubs должен брать только displayOnly, получили %+v", gotStubs)
	}
}

func TestRouterExpiredWarning(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	expired := Meta{Expire: time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC).Unix()}
	w := expiredWarning(expired, time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC))
	if w == nil || w.Code != nodes.CodeExpired || w.Params["date"] != "2026-09-01" {
		t.Errorf("истекла подписка: %+v", w)
	}
	// Часы без NTP: «истекла» было бы ложным.
	if w := expiredWarning(expired, time.Date(1970, 1, 2, 0, 0, 0, 0, time.UTC)); w != nil {
		t.Errorf("при часах 1970 года предупреждение: %+v", w)
	}
	if w := expiredWarning(Meta{Expire: 1893456000}, time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)); w != nil {
		t.Errorf("срок не вышел, а предупреждение есть: %+v", w)
	}
	if w := expiredWarning(Meta{}, time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC)); w != nil {
		t.Errorf("срока нет, а предупреждение есть: %+v", w)
	}
}

func TestRouterBlobStore(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	e := rtNewEnv(t, false, false)
	b := e.svc.blobs
	list := rtNodes(t, "vless_ws", "vless_reality", "trojan_ws")
	hash, err := b.put(list)
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	// Порядок узлов в ответе провайдера на имя снимка не влияет.
	rev := []nodes.Node{list[2], list[1], list[0]}
	if h2, err := b.put(rev); err != nil || h2 != hash {
		t.Fatalf("put в другом порядке: %v %v", h2, err)
	}
	got, err := b.get(hash)
	if err != nil || len(got) != 3 {
		t.Fatalf("get: %v, узлов %d", err, len(got))
	}
	// Снимок после чтения даёт тот же узел и те же файлы ядер.
	for i, want := range list {
		var n nodes.Node
		for _, c := range got {
			if c.DupKey() == want.DupKey() {
				n = c
			}
		}
		if n.Host == "" {
			t.Fatalf("узел %d не найден в снимке", i)
		}
		wo, err1 := nodes.XrayOutbound(want, "xcp-t")
		gotOut, err2 := nodes.XrayOutbound(n, "xcp-t")
		wj, _ := json.Marshal(wo)
		gj, _ := json.Marshal(gotOut)
		if (err1 == nil) != (err2 == nil) || string(wj) != string(gj) {
			t.Errorf("узел %d: outbound после снимка изменился", i)
		}
	}
	path := filepath.Join(b.dir, hash+".json")
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("права снимка: %v %v", st, err)
	}

	// Испорченный снимок и пропавший снимок — ошибки, а не пустой набор.
	if err := os.WriteFile(path, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.get(hash); !errors.Is(err, errSnapshotCorrupt) {
		t.Errorf("испорченный снимок: %v", err)
	}
	if h3, err := b.put(list); err != nil || h3 != hash {
		t.Fatalf("put поверх испорченного: %v %v", h3, err)
	}
	if _, err := b.get(hash); err != nil {
		t.Errorf("снимок не восстановлен записью: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := b.get(hash); !errors.Is(err, errSnapshotMissing) {
		t.Errorf("пропавший снимок: %v", err)
	}
	for _, bad := range []string{"", "../x", strings.Repeat("g", 64), strings.Repeat("a", 63)} {
		if _, err := b.get(bad); err == nil {
			t.Errorf("имя снимка %q принято", bad)
		}
	}
}

// subSection — секция подписки для проверок генератора.
func rtSubSection(t *testing.T, id string, enabled bool) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(SubscriptionConfig{
		Kind: KindSubscription, ID: id, Name: "Подписка", URL: "https://provider.invalid/sub", Enabled: enabled,
		Exclude: []string{}, Interval: Interval{Mode: IntervalProvider},
	})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func rtLiveInput(t *testing.T, mode configlayer.SourceKind, sections map[string]json.RawMessage, ls LiveSources, cands Candidates) configlayer.Input {
	t.Helper()
	live := configlayer.Sections{}
	if err := writeLive(live, ls); err != nil {
		t.Fatal(err)
	}
	cfgs := map[string]SubscriptionConfig{}
	for id := range cands {
		if raw, ok := sections[sectionName(id)]; ok {
			cfg, err := parseSubscription(raw)
			if err != nil {
				t.Fatal(err)
			}
			cfgs[id] = cfg
		}
	}
	if err := writeCandidates(live, cands, cfgs); err != nil {
		t.Fatal(err)
	}
	return configlayer.Input{Sections: configlayer.Sections(sections), Live: live, Mode: mode}
}

func rtPut(t *testing.T, e *rtEnv, names ...string) *Ref {
	t.Helper()
	list := rtNodes(t, names...)
	hash, err := e.svc.blobs.put(list)
	if err != nil {
		t.Fatal(err)
	}
	return &Ref{Hash: hash, FetchedAt: e.clock.Now(), Format: "links", Total: len(list), Usable: len(list)}
}

func rtSubXrayTags(t *testing.T, files []configlayer.GeneratedFile, id string) []string {
	t.Helper()
	if len(files) == 0 {
		return nil
	}
	if len(files) != 1 || files[0].RelPath != "04_outbounds.xcp-"+id+".tail.json" {
		t.Fatalf("файлы Xray: %+v", files)
	}
	var f struct {
		Outbounds []struct {
			Tag string `json:"tag"`
		} `json:"outbounds"`
	}
	if err := json.Unmarshal(files[0].Content, &f); err != nil {
		t.Fatal(err)
	}
	var tags []string
	for _, o := range f.Outbounds {
		tags = append(tags, o.Tag)
	}
	sort.Strings(tags)
	return tags
}

func TestRouterGenerateSubscriptionPerKernel(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	e := rtNewEnv(t, false, false)
	const id = "a1b2c3d4"
	xrayRef := rtPut(t, e, "vless_ws", "vless_reality")
	mihomoRef := rtPut(t, e, "vless_ws", "tuic", "trojan_ws")
	oldXray := rtPut(t, e, "ss_plain")
	ls := LiveSources{id: {Kernels: map[string]*KernelLive{
		kernelXray:   {Pending: xrayRef, Applied: oldXray, Status: Status{Code: StatusOK}},
		kernelMihomo: {Pending: mihomoRef, Status: Status{Code: StatusOK}},
	}}}
	sections := map[string]json.RawMessage{sectionName(id): rtSubSection(t, id, true)}

	// Черновик: ожидающий снимок каждого ядра, наборы не дополняют друг друга.
	in := rtLiveInput(t, configlayer.SourceDraft, sections, ls, nil)
	xrayTags := rtSubXrayTags(t, rtGenerate(t, e.svc, kernelXray, in, rtBoth), id)
	wantTags := []string{}
	uniq, _ := nodes.Uniq(id, rtNodes(t, "vless_ws", "vless_reality"))
	for _, k := range uniq {
		wantTags = append(wantTags, nodes.XrayTag(id, k.Key))
	}
	sort.Strings(wantTags)
	if strings.Join(xrayTags, ",") != strings.Join(wantTags, ",") {
		t.Errorf("теги Xray: %v, нужны %v", xrayTags, wantTags)
	}
	mfiles := rtGenerate(t, e.svc, kernelMihomo, in, rtBoth)
	if len(mfiles) != 1 || mfiles[0].RelPath != "proxy_providers/xcp-"+id+".yaml" || !mfiles[0].Inert {
		t.Fatalf("файлы Mihomo: %+v", mfiles)
	}
	text := string(mfiles[0].Content)
	if !strings.Contains(text, "tuic") || strings.Contains(text, "reality") {
		t.Errorf("набор Mihomo должен быть из своего ответа (tuic есть, reality нет):\n%s", text)
	}

	// Применённое состояние без кандидата: применённый снимок; без него файла нет.
	in = rtLiveInput(t, configlayer.SourceApplied, sections, ls, nil)
	if got := rtSubXrayTags(t, rtGenerate(t, e.svc, kernelXray, in, rtBoth), id); len(got) != 1 {
		t.Errorf("теги применённого Xray: %v", got)
	}
	if files := rtGenerate(t, e.svc, kernelMihomo, in, rtBoth); len(files) != 0 {
		t.Errorf("у Mihomo нет применённого снимка, а файл есть: %+v", files)
	}
	// Кандидат оверлея перекрывает применённый снимок.
	in = rtLiveInput(t, configlayer.SourceApplied, sections, ls, Candidates{id: {kernelXray: *xrayRef}})
	if got := rtSubXrayTags(t, rtGenerate(t, e.svc, kernelXray, in, rtBoth), id); strings.Join(got, ",") != strings.Join(wantTags, ",") {
		t.Errorf("теги Xray с кандидатом: %v", got)
	}
	// Кандидат с отпечатком другой конфигурации (подписку применили с новым адресом,
	// пока он ждал конвейер) не используется: файл из применённого снимка.
	stale := configlayer.Sections{}
	if err := writeLive(stale, ls); err != nil {
		t.Fatal(err)
	}
	if err := writeCandidates(stale, Candidates{id: {kernelXray: *xrayRef}}, map[string]SubscriptionConfig{id: {URL: "https://old-provider.invalid/sub"}}); err != nil {
		t.Fatal(err)
	}
	in = configlayer.Input{Sections: configlayer.Sections(sections), Live: stale, Mode: configlayer.SourceApplied}
	if got := rtSubXrayTags(t, rtGenerate(t, e.svc, kernelXray, in, rtBoth), id); len(got) != 1 {
		t.Errorf("теги Xray с кандидатом прежнего адреса: %v", got)
	}

	// Выключенный источник файла не даёт.
	in = rtLiveInput(t, configlayer.SourceDraft, map[string]json.RawMessage{sectionName(id): rtSubSection(t, id, false)}, ls, nil)
	if files := rtGenerate(t, e.svc, kernelXray, in, rtBoth); len(files) != 0 {
		t.Errorf("выключенный источник дал файл: %+v", files)
	}

	// Пропавший снимок — ошибка генератора, а не пустой набор.
	if err := os.Remove(filepath.Join(e.svc.blobs.dir, xrayRef.Hash+".json")); err != nil {
		t.Fatal(err)
	}
	e.svc.mmu.Lock()
	e.svc.gens = map[string]memoFile{}
	e.svc.genOrder = nil
	e.svc.mmu.Unlock()
	in = rtLiveInput(t, configlayer.SourceDraft, sections, ls, nil)
	for _, g := range e.svc.Generators() {
		if g.ID() != xrayGenID {
			continue
		}
		files, err := g.Generate(in, rtBoth)
		if err == nil || len(files) != 0 || !errors.Is(err, errSnapshotMissing) {
			t.Errorf("пропавший снимок: файлы %d, ошибка %v", len(files), err)
		}
	}
}

func TestRouterCommitLive(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	e := rtNewEnv(t, false, false)
	const id, orphan = "a1b2c3d4", "0f0f0f0f"
	oldRef := rtPut(t, e, "vless_ws", "trojan_ws")
	newRef := rtPut(t, e, "vless_ws", "vmess_ws_tls", "ss_plain")
	otherRef := rtPut(t, e, "tuic")
	sections := configlayer.Sections{sectionName(id): rtSubSection(t, id, true)}

	// Каждая фиксация запускает уборку снимков по настоящему состоянию слоя, а не по
	// State теста: без записи в слое уборка удаляет файлы снимков раньше, чем их
	// читает расчёт разницы.
	if err := e.layer.UpdateLive(func(l configlayer.Sections) error {
		return writeLive(l, LiveSources{"c0ffee00": {Kernels: map[string]*KernelLive{
			kernelXray:   {Applied: oldRef, Pending: newRef},
			kernelMihomo: {Applied: otherRef},
		}}})
	}); err != nil {
		t.Fatal(err)
	}

	mk := func() LiveSources {
		return LiveSources{
			id: {Kernels: map[string]*KernelLive{
				kernelXray:   {Applied: oldRef, Pending: newRef, Status: Status{Code: StatusNetwork, ErrorCode: nodes.CodeTimeout}},
				kernelMihomo: {Pending: newRef, Status: Status{Code: StatusOK}},
			}},
			orphan: {Kernels: map[string]*KernelLive{kernelXray: {Applied: oldRef}}},
		}
	}
	state := func(ls LiveSources) *configlayer.State {
		st := &configlayer.State{Draft: sections.Clone(), Applied: configlayer.Sections{}, Live: configlayer.Sections{}}
		if err := writeLive(st.Live, ls); err != nil {
			t.Fatal(err)
		}
		if err := writeCandidates(st.Live, Candidates{"x": {}}, map[string]SubscriptionConfig{"x": {}}); err != nil {
			t.Fatal(err)
		}
		return st
	}
	read := func(st *configlayer.State) LiveSources {
		ls, err := readLive(st.Live)
		if err != nil {
			t.Fatal(err)
		}
		return ls
	}

	// «Применить» из черновика: ожидающие снимки становятся применёнными,
	// CommitLive публикует событие sources и сохраняет информационные Params
	// прежнего StatusOK, сбрасывая Params ошибок.
	events, cancelEvents, err := e.layer.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer cancelEvents()
	mkWithParams := mk()
	mkWithParams[id].Kernels[kernelMihomo].Status.Params = map[string]string{"note": "keep"}
	mkWithParams[id].Kernels[kernelXray].Status.Params = map[string]string{"host": "err.invalid"}
	st := state(mkWithParams)
	used := configlayer.Input{Sections: sections, Live: state(mkWithParams).Live, Mode: configlayer.SourceDraft}
	req := configlayer.ApplyRequest{Trigger: configlayer.TriggerUser, Source: configlayer.SourceDraft}
	if err := e.svc.CommitLive(st, req, used); err != nil {
		t.Fatalf("CommitLive: %v", err)
	}
	ls := read(st)
	x, m := ls[id].Kernels[kernelXray], ls[id].Kernels[kernelMihomo]
	if x.Applied.Hash != newRef.Hash || x.Pending != nil || x.Status.Code != StatusOK || x.Delta != (Delta{Added: 2, Removed: 1}) {
		t.Errorf("Xray после фиксации: applied %v pending %v статус %s разница %+v", x.Applied.Hash == newRef.Hash, x.Pending != nil, x.Status.Code, x.Delta)
	}
	if len(x.Status.Params) != 0 {
		t.Errorf("параметры ошибочного статуса не сброшены при promote: %+v", x.Status.Params)
	}
	if m.Applied == nil || m.Applied.Hash != newRef.Hash || m.Pending != nil || m.Delta != (Delta{Added: 3}) {
		t.Errorf("Mihomo после фиксации: %+v", m)
	}
	if m.Status.Params["note"] != "keep" {
		t.Errorf("информационные Params прежнего StatusOK потеряны при promote: %+v", m.Status.Params)
	}
	// Событие sources должно прийти после CommitLive.
	gotSourcesEv := false
	evDeadline := time.After(5 * time.Second)
	for !gotSourcesEv {
		select {
		case ev := <-events:
			if ev.Type == configlayer.EventSources {
				gotSourcesEv = true
			}
		case <-evDeadline:
			t.Fatal("CommitLive не опубликовал событие EventSources")
		}
	}
	// Фоновая уборка с grace-окном сохраняет свежий снимок, ещё не привязанный в Live.
	freshRef := rtPut(t, e, "vless_reality")
	e.svc.collectGarbageBackground()
	if _, err := os.Stat(filepath.Join(e.svc.blobs.dir, freshRef.Hash+".json")); err != nil {
		t.Errorf("фоновая уборка удалила свежий снимок внутри grace-окна: %v", err)
	}
	if _, ok := ls[orphan]; ok {
		t.Error("источник без секции остался в живых данных")
	}
	if _, ok := st.Live[LiveKeyCandidates]; ok {
		t.Error("ключ candidates сохранён в состоянии")
	}
	if _, ok := st.Live[LiveKeyCandidatePrints]; ok {
		t.Error("ключ candidate_prints сохранён в состоянии")
	}

	// Ожидающий снимок заменился после сборки файлов: фиксируется только собранный.
	changed := mk()
	changed[id].Kernels[kernelXray].Pending = otherRef
	st = state(changed)
	if err := e.svc.CommitLive(st, req, used); err != nil {
		t.Fatal(err)
	}
	x = read(st)[id].Kernels[kernelXray]
	if x.Applied.Hash != oldRef.Hash || x.Pending == nil || x.Pending.Hash != otherRef.Hash {
		t.Errorf("более свежий ожидающий снимок затронут: %+v", x)
	}

	// Запуск ограничен ядром: другое ядро не фиксируется.
	st = state(mk())
	if err := e.svc.CommitLive(st, configlayer.ApplyRequest{Trigger: configlayer.TriggerKernelInstalled, Source: configlayer.SourceDraft, Kernel: kernelMihomo}, used); err != nil {
		t.Fatal(err)
	}
	ls = read(st)
	if ls[id].Kernels[kernelXray].Pending == nil || ls[id].Kernels[kernelMihomo].Applied == nil {
		t.Errorf("запуск под одно ядро: %+v", ls[id])
	}

	// Фоновое обновление: кандидаты оверлея становятся применёнными.
	cfg, err := parseSubscription(sections[sectionName(id)])
	if err != nil {
		t.Fatal(err)
	}
	refreshReq := func(c SubscriptionConfig) configlayer.ApplyRequest {
		overlay := configlayer.Sections{}
		if err := writeCandidates(overlay, Candidates{id: {kernelXray: *otherRef}}, map[string]SubscriptionConfig{id: c}); err != nil {
			t.Fatal(err)
		}
		return configlayer.ApplyRequest{Trigger: configlayer.TriggerSourceRefresh, Source: configlayer.SourceApplied, LiveOverlay: overlay}
	}
	usedApplied := configlayer.Input{Sections: sections, Mode: configlayer.SourceApplied}
	st = state(mk())
	if err := e.svc.CommitLive(st, refreshReq(cfg), usedApplied); err != nil {
		t.Fatal(err)
	}
	x = read(st)[id].Kernels[kernelXray]
	if x.Applied.Hash != otherRef.Hash || x.Pending != nil || x.Delta != (Delta{Added: 1, Removed: 2}) {
		t.Errorf("Xray после обновления: %+v", x)
	}

	// Кандидат получен под прежним адресом, а конвейер собран из секции с новым:
	// он не фиксируется, применённый снимок и ожидающий остаются прежними.
	stale := cfg
	stale.URL = "https://old-provider.invalid/sub"
	st = state(mk())
	if err := e.svc.CommitLive(st, refreshReq(stale), usedApplied); err != nil {
		t.Fatal(err)
	}
	x = read(st)[id].Kernels[kernelXray]
	if x.Applied.Hash != oldRef.Hash || x.Pending == nil || x.Pending.Hash != newRef.Hash {
		t.Errorf("кандидат прежнего адреса зафиксирован: %+v", x)
	}
}

// Повторное добавление той же подписки: предпросмотр помечает её предупреждением
// dup_subscription с именем существующего источника. Провайдер недоступен (зона
// .invalid): пометка от ответа не зависит.
func TestRouterPreviewDupSubscription(t *testing.T) {
	routertest.OneCore(t, "обновление, фильтрация и хранение источников узлов не зависят от активного ядра", "TestRouterRefreshOutcomeJSONKeys")
	e, _ := rtSubscriptionEnv(t, true, false, false)
	ref := rtPut(t, e, "vless_ws")
	rtSeedApplied(t, e, "a1b2c3d4", rtDeadURL, Interval{Mode: IntervalProvider}, true,
		&LiveSource{Kernels: map[string]*KernelLive{kernelXray: rtAppliedRef(e, ref)}})

	view, err := e.svc.Preview(context.Background(), inputOf(rtDeadURL))
	if err != nil {
		t.Fatalf("Preview: %v", err)
	}
	if len(view.Subscriptions) != 1 {
		t.Fatalf("подписок в предпросмотре: %d", len(view.Subscriptions))
	}
	found := false
	for _, w := range view.Subscriptions[0].Warnings {
		if w.Code == nodes.CodeDupSubscription && w.Params["name"] == "Провайдер" {
			found = true
		}
	}
	if !found {
		t.Errorf("нет предупреждения dup_subscription: %+v", view.Subscriptions[0].Warnings)
	}

	other, err := e.svc.Preview(context.Background(), inputOf("https://xcp-other.invalid/sub"))
	if err != nil {
		t.Fatalf("Preview другого адреса: %v", err)
	}
	for _, s := range other.Subscriptions {
		for _, w := range s.Warnings {
			if w.Code == nodes.CodeDupSubscription {
				t.Errorf("новый адрес помечен как повтор: %+v", w)
			}
		}
	}

	dupOf := func(text string) bool {
		t.Helper()
		v, err := e.svc.Preview(context.Background(), inputOf(text))
		if err != nil || len(v.Subscriptions) != 1 {
			t.Fatalf("Preview %q: %v", text, err)
		}
		for _, w := range v.Subscriptions[0].Warnings {
			if w.Code == nodes.CodeDupSubscription {
				return true
			}
		}
		return false
	}
	// Регистр хоста и «/» в конце пути повтора не скрывают.
	if !dupOf(strings.Replace(rtDeadURL, "xcp-provider", "XCP-Provider", 1) + "/") {
		t.Error("адрес в другом регистре и с «/» в конце не помечен как повтор")
	}
	// Подписка, удалённая в черновике, повтором не считается: «Применить» её уберёт.
	if _, err := e.svc.Delete(e.rev(t), "a1b2c3d4"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if dupOf(rtDeadURL) {
		t.Error("подписка, удалённая в черновике, помечена как повтор")
	}

	// AWG2-03: облачные профили API v2 (X25519, newCloudRequest, evaluateCloudResponse,
	// Meta.Print в View() после Add, сброс Cloud при смене URL в Update, writeDiag 0600,
	// и SSRF через настоящий utils.SafeHTTPClient).
	t.Run("cloud_api_v2", func(t *testing.T) {
		// 1. ensureCloudKeys: генерация 32B X25519 (44 char StdBase64) и детерминированное
		// восстановление того же pubKey при повторном вызове.
		cfg := &CloudSubscriptionConfig{
			ServiceType:         "vpn",
			ServiceProtocol:     "awg",
			ServerCountryCode:   "NL",
			ServerCountryName:   "Netherlands",
			SubscriptionEndDate: "2027-02-01T00:00:00Z",
			Name:                "Cloud AWG",
			AuthData:            map[string]any{"token": "CloudAuthSecretTok11"},
			APIKey:              "CloudApiKeySecret22",
		}
		pub1, vars1, err := ensureCloudKeys(nil, cfg)
		if err != nil {
			t.Fatalf("ensureCloudKeys #1: %v", err)
		}
		if len(cfg.PrivateKey) != 44 || len(pub1) != 44 || vars1["$WIREGUARD_CLIENT_PRIVATE_KEY"] != cfg.PrivateKey {
			t.Fatalf("X25519 ключи: privLen=%d pubLen=%d vars=%v", len(cfg.PrivateKey), len(pub1), len(vars1))
		}
		if rawPriv, err := base64.StdEncoding.DecodeString(cfg.PrivateKey); err != nil || len(rawPriv) != 32 {
			t.Errorf("PrivateKey не 32B StdBase64: err=%v len=%d", err, len(rawPriv))
		}
		savedPriv := cfg.PrivateKey
		pub2, vars2, err := ensureCloudKeys(nil, cfg)
		if err != nil || pub2 != pub1 || cfg.PrivateKey != savedPriv || vars2["$WIREGUARD_CLIENT_PRIVATE_KEY"] != savedPriv {
			t.Errorf("повторный ensureCloudKeys изменил ключи: err=%v samePub=%v samePriv=%v", err, pub2 == pub1, cfg.PrivateKey == savedPriv)
		}

		// 2. newCloudRequest: дописывание /v1/config и отказ CodeInvalidURL на http://.
		req, u, serr := newCloudRequest(context.Background(), "https://gw.example/api/", *cfg, pub1)
		if serr != nil || req == nil || u.Path != "/api/v1/config" || req.Method != http.MethodPost {
			t.Fatalf("newCloudRequest https: serr=%v path=%v", serr, u)
		}
		if _, _, serr := newCloudRequest(context.Background(), "http://gw.example/api/", *cfg, pub1); serr == nil || serr.Code != nodes.CodeInvalidURL {
			t.Errorf("newCloudRequest http:// должен отказать CodeInvalidURL, получено %v", serr)
		}

		// 3. evaluateCloudResponse: 200 с vpn:// и подстановкой $WIREGUARD_CLIENT_PRIVATE_KEY + Meta.
		const peerPub = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
		const hpk = "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="
		wgConf := "[Interface]\nPrivateKey = $WIREGUARD_CLIENT_PRIVATE_KEY\nAddress = 10.0.0.2/32\nVersion = 3.1\nJc = 4\nJmin = 10\nJmax = 50\nS1 = 20\nS2 = 30\nH1 = 111\nH2 = 222\nH3 = 333\nH4 = 444\nHeaderProtectionKey = " + hpk + "\n\n[Peer]\nPublicKey = " + peerPub + "\nEndpoint = node13.example:51820\nAllowedIPs = 0.0.0.0/0\n"
		innerJSON, err := json.Marshal(map[string]any{
			"config_version": 2,
			"description":    "Cloud AWG",
			"containers": []any{
				map[string]any{
					"container": "amnezia-awg2",
					"awg":       map[string]any{"last_config": wgConf},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		vpnTok := rtPackCloudVPN(t, 0x000000ff, innerJSON)
		okResp, err := json.Marshal(map[string]any{
			"config":                vpnTok,
			"server_country_name":   "Netherlands",
			"server_country_code":   "NL",
			"subscription_end_date": "2027-02-01T00:00:00Z",
		})
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
		p, meta, serr := evaluateCloudResponse(http.StatusOK, http.Header{"Content-Type": {"application/json"}}, okResp, *cfg, vars1, now)
		if serr != nil || len(p.Working) != 1 || p.Working[0].WG == nil || p.Working[0].WG.PrivateKey != cfg.PrivateKey {
			t.Fatalf("evaluateCloudResponse 200: serr=%v working=%d", serr, len(p.Working))
		}
		if !strings.Contains(meta.Title, "Cloud AWG") || !strings.Contains(meta.Title, "Netherlands") || meta.Expire <= 0 {
			t.Errorf("Meta облачного ответа: title=%q expire=%d", meta.Title, meta.Expire)
		}

		// 4. evaluateCloudResponse: 402 и внутренний http_status: 402 с captcha_id ->
		// CodeCaptchaRequired в StatusProviderError без RetryAt.
		for _, tc := range []struct {
			name   string
			status int
			body   string
		}{
			{"http_402", http.StatusPaymentRequired, `{"captcha_id":"cap-123"}`},
			{"json_402", http.StatusOK, `{"http_status":402,"data":{"captcha_id":"cap-456"}}`},
		} {
			_, _, cerr := evaluateCloudResponse(tc.status, http.Header{}, []byte(tc.body), *cfg, vars1, now)
			if cerr == nil || cerr.Code != nodes.CodeCaptchaRequired || statusGroup(cerr.Code) != StatusProviderError {
				t.Errorf("%s: ожидался %s в StatusProviderError, получено %+v", tc.name, nodes.CodeCaptchaRequired, cerr)
				continue
			}
			var kl KernelLive
			e.svc.setFailure(&kl, cerr, now)
			if kl.Status.Code != StatusProviderError || !kl.Status.RetryAt.IsZero() {
				t.Errorf("%s: статус %+v не должен назначать RetryAt", tc.name, kl.Status)
			}
		}

		// 5. evaluateCloudResponse: 422 subscription_expired_by_server ->
		// CodeExpired с параметром "date" в StatusProviderError без RetryAt.
		_, _, expErr := evaluateCloudResponse(http.StatusUnprocessableEntity, http.Header{},
			[]byte(`{"subscription_expired_by_server":true,"subscription":{"end_date":"2026-11-30T00:00:00Z"}}`), *cfg, vars1, now)
		if expErr == nil || expErr.Code != nodes.CodeExpired || expErr.Params["date"] != "2026-11-30" || statusGroup(expErr.Code) != StatusProviderError {
			t.Fatalf("422 expired: получено %+v", expErr)
		}
		var klExp KernelLive
		e.svc.setFailure(&klExp, expErr, now)
		if klExp.Status.Code != StatusProviderError || !klExp.Status.RetryAt.IsZero() {
			t.Errorf("422 expired: статус %+v не должен назначать RetryAt", klExp.Status)
		}

		// 6. Сохранность Meta в View() после Add (liveSource Meta.Print) и сброс
		// cfg.Cloud = nil при смене URL в Service.Update.
		eCloud, _ := rtSubscriptionEnv(t, true, true, false)
		blobHash, err := eCloud.svc.blobs.put(p.Working)
		if err != nil {
			t.Fatal(err)
		}
		ref := &Ref{Hash: blobHash, FetchedAt: now, Format: p.Format, Total: 1, Usable: 1}
		cand := &subCandidate{
			line:  1,
			url:   "https://gw.example/api/",
			name:  meta.Title,
			meta:  meta,
			cloud: cloneCloudConfig(cfg),
			kernels: map[string]*kernelOutcome{
				kernelXray:   {Ref: ref, Meta: meta, Nodes: p.Working},
				kernelMihomo: {Ref: ref, Meta: meta, Nodes: p.Working},
			},
			diagID: "c1d2e3f4",
		}
		tok, _, err := eCloud.svc.putPreview(&previewEntry{subs: []*subCandidate{cand}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := eCloud.svc.Add(eCloud.rev(t), tok); err != nil {
			t.Fatalf("Add cloud: %v", err)
		}
		view, err := eCloud.svc.View()
		if err != nil {
			t.Fatalf("View cloud: %v", err)
		}
		var cloudSrc *SourceView
		for i := range view.Sources {
			if view.Sources[i].ID == "c1d2e3f4" {
				cloudSrc = &view.Sources[i]
				break
			}
		}
		if cloudSrc == nil || cloudSrc.Meta == nil || cloudSrc.Meta.Title != meta.Title || cloudSrc.Meta.Expire != meta.Expire {
			t.Fatalf("View() после Add потерял облачную Meta (Meta.Print): %+v", cloudSrc)
		}
		// Правка имени сохраняет cfg.Cloud.
		newName := "Renamed Cloud"
		if _, err := eCloud.svc.Update(eCloud.rev(t), "c1d2e3f4", Patch{Name: &newName}); err != nil {
			t.Fatalf("Update name: %v", err)
		}
		_, savedCfg, _ := rtDraftSubscription(t, eCloud)
		if savedCfg.Cloud == nil || savedCfg.Cloud.PrivateKey != cfg.PrivateKey {
			t.Errorf("Update Name сбросил Cloud: %+v", savedCfg.Cloud)
		}
		// Смена URL сбрасывает cfg.Cloud = nil.
		newURL := "https://other-sub.example/list"
		if _, err := eCloud.svc.Update(eCloud.rev(t), "c1d2e3f4", Patch{URL: &newURL}); err != nil {
			t.Fatalf("Update URL: %v", err)
		}
		_, updatedCfg, _ := rtDraftSubscription(t, eCloud)
		if updatedCfg.Cloud != nil || updatedCfg.URL != newURL {
			t.Errorf("Update URL не сбросил Cloud: cloud=%+v url=%q", updatedCfg.Cloud, updatedCfg.URL)
		}

		// 7. writeDiag 0600 маскирует облачные секреты (PrivateKey, AuthData, APIKey, vpn://).
		frDiag := fetchResult{
			Body:    okResp,
			Status:  http.StatusOK,
			Header:  http.Header{"Content-Type": {"application/json"}},
			Secrets: cloudConfigSecrets(*cfg),
		}
		eCloud.svc.writeDiag("c1d2e3f4", kernelMihomo, frDiag, p.Result)
		diagPath := filepath.Join(eCloud.dir, "config_layer", "diag", "c1d2e3f4."+kernelMihomo+".json")
		st, err := os.Stat(diagPath)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("cloud diag file mode: %v %v", st, err)
		}
		diagBytes, err := os.ReadFile(diagPath)
		if err != nil {
			t.Fatal(err)
		}
		vpnPayload := strings.TrimPrefix(vpnTok, "vpn://")
		for _, leak := range []string{cfg.PrivateKey, cfg.APIKey, "CloudAuthSecretTok11", vpnPayload[:min(12, len(vpnPayload))]} {
			if strings.Contains(string(diagBytes), leak) {
				t.Errorf("cloud writeDiag оставил секрет %q…", leak[:4])
			}
		}

		// 8. SSRF на приватный IP через настоящий utils.SafeHTTPClient -> CodeSSRFBlocked.
		ssrfRes := eCloud.svc.fetchCloudRaw(context.Background(), "https://127.0.0.1:1/v1/config", *cfg, pub1)
		if ssrfRes.Err == nil || ssrfRes.Err.Code != nodes.CodeSSRFBlocked {
			t.Errorf("fetchCloudRaw на 127.0.0.1: ожидался %s, получено %+v", nodes.CodeSSRFBlocked, ssrfRes.Err)
		}

		// 9. Запрет HTTP-редиректов (301/302/307/308) для credential-bearing POST
		// в cloudHTTPClient без мутации базового клиента.
		baseCl := utils.SafeHTTPClient(5 * time.Second)
		cloudCl := cloudHTTPClient(baseCl)
		if baseCl.CheckRedirect != nil {
			t.Error("cloudHTTPClient мутировал базовый SafeHTTPClient")
		}
		if cloudCl.CheckRedirect == nil || !errors.Is(cloudCl.CheckRedirect(req, nil), http.ErrUseLastResponse) {
			t.Error("cloudHTTPClient должен запрещать редиректы через http.ErrUseLastResponse")
		}
		for _, redirStatus := range []int{http.StatusMovedPermanently, http.StatusTemporaryRedirect, http.StatusPermanentRedirect} {
			if _, _, rerr := evaluateCloudResponse(redirStatus, http.Header{"Location": {"http://gw.example/leak"}}, nil, *cfg, vars1, now); rerr == nil || rerr.HTTPStatus != redirStatus {
				t.Errorf("evaluateCloudResponse(%d): ожидался отказ со статусом %d, получено %+v", redirStatus, redirStatus, rerr)
			}
		}

		// 10. Защита MIPSLE от OOM: глубоко вложенный JSON и превышение maxCloudFetchBody
		// отклоняются до json.Unmarshal.
		deepCloudBody := []byte(`{"a":` + strings.Repeat("[", maxDiagJSONDepth+16) + "1" + strings.Repeat("]", maxDiagJSONDepth+16) + `}`)
		if _, _, derr := evaluateCloudResponse(http.StatusOK, http.Header{"Content-Type": {"application/json"}}, deepCloudBody, *cfg, vars1, now); derr == nil || derr.Code != nodes.CodeJSONError {
			t.Errorf("evaluateCloudResponse(deep JSON): ожидался %s, получено %+v", nodes.CodeJSONError, derr)
		}
		if _, _, berr := evaluateCloudResponse(http.StatusOK, http.Header{"Content-Type": {"application/json"}}, bytes.Repeat([]byte("{"), maxCloudFetchBody+1), *cfg, vars1, now); berr == nil || berr.Code != nodes.CodeTooLarge {
			t.Errorf("evaluateCloudResponse(>maxCloudFetchBody): ожидался %s, получено %+v", nodes.CodeTooLarge, berr)
		}
	})
}

func rtPackCloudVPN(t *testing.T, header uint32, raw []byte) string {
	t.Helper()
	var zbuf bytes.Buffer
	zw := zlib.NewWriter(&zbuf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], header)
	blob := append(hdr[:], zbuf.Bytes()...)
	return "vpn://" + base64.RawURLEncoding.EncodeToString(blob)
}
