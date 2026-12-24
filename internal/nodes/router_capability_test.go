//go:build router

// router-area: sources

package nodes

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
)

// Проверка матрицы возможностей на устройстве. Вердикт — свойства модели:
// Support обязан совпадать с тем, что умеют эмиттеры, и с порогами версий из
// Caps. Ядра здесь не запускаются: их вердикт для тех же узлов даёт
// TestRouterNodeLinks и TestRouterParse*. Эталонных файлов нет.

// rtCapLink разбирает ссылку из файла данных по имени схемы.
func rtCapLink(t *testing.T, scheme string) Node {
	t.Helper()
	n, err := ParseLink(rtFirstLink(t, filepath.Join(routertest.LinksDir(t), scheme+".txt")))
	if err != nil {
		t.Fatalf("ParseLink(%s): %v", scheme, err)
	}
	return n
}

// rtCapInput разбирает входной файл и возвращает его узлы.
func rtCapInput(t *testing.T, name string) []Node {
	t.Helper()
	res, err := ParseBody(rtInput(t, name))
	if err != nil {
		t.Fatalf("ParseBody(%s): %v", name, err)
	}
	return res.Nodes
}

// rtCapAll — все узлы данных проверки: ссылки и входные тела.
func rtCapAll(t *testing.T) []Node {
	t.Helper()
	var out []Node
	links, _ := filepath.Glob(filepath.Join(routertest.LinksDir(t), "*.txt"))
	sort.Strings(links)
	for _, f := range links {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("файл данных не читается: %v", err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if line = strings.TrimSpace(line); line == "" {
				continue
			}
			if n, err := ParseLink(line); err == nil {
				out = append(out, n)
			}
		}
	}
	inputs, _ := filepath.Glob(filepath.Join(routertest.InputsDir(t), "*"))
	sort.Strings(inputs)
	for _, f := range inputs {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("входной файл не читается: %v", err)
		}
		if res, err := ParseBody(raw); err == nil {
			out = append(out, res.Nodes...)
		}
	}
	if len(out) == 0 {
		t.Fatal("в данных проверки нет узлов")
	}
	return out
}

func rtCapExpect(t *testing.T, what string, v Verdict, ok bool, code string, params map[string]string) {
	t.Helper()
	if v.OK != ok || v.Code != code {
		t.Errorf("%s: вердикт ok=%v code=%q, ожидалось ok=%v code=%q", what, v.OK, v.Code, ok, code)
		return
	}
	for k, want := range params {
		if v.Params[k] != want {
			t.Errorf("%s: параметр %s=%q, ожидалось %q", what, k, v.Params[k], want)
		}
	}
}

// TestRouterCapabilityTracer: tuic и xhttp не пропадают молча — умеющее ядро
// получает узел, другое — причину с кодом и порогом версии.
func TestRouterCapabilityTracer(t *testing.T) {
	routertest.CoreSpecific(t)
	latest := CapsLatest()

	tuic := rtCapLink(t, "tuic")
	rtCapExpect(t, "tuic/xray", Support(tuic, "xray", latest), false, CodeTUICXray, nil)
	rtCapExpect(t, "tuic/mihomo", Support(tuic, "mihomo", latest), true, "", nil)
	if px, err := ClashProxy(tuic, tuic.Name); err != nil || px["type"] != "tuic" {
		t.Errorf("tuic в Clash: type %v, ошибка %v", px["type"], err)
	}

	xh := rtCapLink(t, "vless_xhttp")
	if xh.Transport.Network != "xhttp" {
		t.Fatalf("данные vless_xhttp: транспорт %q", xh.Transport.Network)
	}
	rtCapExpect(t, "xhttp/xray/latest", Support(xh, "xray", latest), true, "", nil)
	rtCapExpect(t, "xhttp/mihomo/latest", Support(xh, "mihomo", latest), true, "", nil)

	old := latest
	old.MihomoXHTTP = Gate{OK: false, Min: "1.19.22"}
	rtCapExpect(t, "xhttp/mihomo/old", Support(xh, "mihomo", old), false, CodeNeedsMihomo, map[string]string{"kernel_min": "1.19.22"})
	rtCapExpect(t, "xhttp/xray/old-mihomo", Support(xh, "xray", old), true, "", nil)

	old = latest
	old.XrayXHTTP = Gate{OK: false, Min: "24.11.21"}
	rtCapExpect(t, "xhttp/xray/old", Support(xh, "xray", old), false, CodeNeedsXray, map[string]string{"kernel_min": "24.11.21"})
	rtCapExpect(t, "xhttp/mihomo/old-xray", Support(xh, "mihomo", old), true, "", nil)

	// reuse-settings (xmux) требует Mihomo не ниже 1.19.23, sessionID* — Xray не ниже 26.6.22.
	plain := xh
	plain.Transport.XHTTP = nil
	withMux := xh
	withMux.Transport.XHTTP = map[string]any{"xmux": map[string]any{"maxConcurrency": "16-32"}, "sessionIDKey": "sid"}
	old = latest
	old.MihomoXHTTPReuse = Gate{OK: false, Min: "1.19.23"}
	rtCapExpect(t, "xhttp-reuse/mihomo", Support(withMux, "mihomo", old), false, CodeNeedsMihomo, map[string]string{"kernel_min": "1.19.23"})
	rtCapExpect(t, "xhttp-reuse/mihomo-no-mux", Support(plain, "mihomo", old), true, "", nil)
	old = latest
	old.XraySessionID = Gate{OK: false, Min: "26.6.22"}
	rtCapExpect(t, "xhttp-session/xray", Support(withMux, "xray", old), false, CodeNeedsXray, map[string]string{"kernel_min": "26.6.22"})
	rtCapExpect(t, "xhttp-session/xray-plain", Support(plain, "xray", old), true, "", nil)

	// KRN2-05: версионная эмиссия EmitXrayWithCaps всех 6 proxy-протоколов при
	// XrayFlatOutbound.OK == true (>= 25.10.15) и false (< 25.10.15).
	t.Run("xray_flat_outbound_caps", func(t *testing.T) {
		flat := CapsLatest()
		legacy := CapsLatest()
		legacy.XrayFlatOutbound = Gate{OK: false, Min: "25.10.15"}

		protoNodes := []Node{
			{Protocol: "vless", Host: "node1.example", Port: 443, UUID: "11111111-1111-4111-8111-111111111111", Encryption: "none", Flow: "xtls-rprx-vision", Transport: Transport{Network: "tcp"}},
			{Protocol: "vmess", Host: "node2.example", Port: 443, UUID: "22222222-2222-4222-8222-222222222222", AlterID: 16, Security: "auto", Transport: Transport{Network: "tcp"}},
			{Protocol: "trojan", Host: "node3.example", Port: 443, Password: "tr-pw", Flow: "ignored", Transport: Transport{Network: "tcp"}},
			{Protocol: "shadowsocks", Host: "node4.example", Port: 8388, Method: "aes-256-gcm", Password: "ss-pw", Transport: Transport{Network: "tcp"}},
			{Protocol: "socks", Host: "node5.example", Port: 1080, UUID: "sk-user", Password: "sk-pass", Transport: Transport{Network: "tcp"}},
			{Protocol: "http", Host: "node6.example", Port: 8080, UUID: "ht-user", Password: "ht-pass", Transport: Transport{Network: "tcp"}},
		}
		for _, pn := range protoNodes {
			obFlat, err := EmitXrayWithCaps(pn, flat)
			if err != nil {
				t.Fatalf("EmitXrayWithCaps(%s, flat): %v", pn.Protocol, err)
			}
			sf := mapOf(obFlat["settings"])
			if sf["vnext"] != nil || sf["servers"] != nil || strOf(sf["address"]) != pn.Host || intOf(sf["port"]) != pn.Port {
				t.Errorf("%s flat settings: %#v", pn.Protocol, sf)
			}
			switch pn.Protocol {
			case "vless":
				if sf["id"] != pn.UUID || sf["encryption"] != "none" || sf["flow"] != "xtls-rprx-vision" {
					t.Errorf("vless flat fields: %#v", sf)
				}
			case "vmess":
				if sf["id"] != pn.UUID || sf["security"] != "auto" || sf["alterId"] != nil {
					t.Errorf("vmess flat fields (без alterId): %#v", sf)
				}
			case "trojan":
				if sf["password"] != pn.Password || sf["flow"] != nil {
					t.Errorf("trojan flat fields (без flow): %#v", sf)
				}
			case "shadowsocks":
				if sf["method"] != pn.Method || sf["password"] != pn.Password {
					t.Errorf("shadowsocks flat fields: %#v", sf)
				}
			case "socks", "http":
				if sf["user"] != pn.UUID || sf["pass"] != pn.Password || sf["users"] != nil {
					t.Errorf("%s flat fields (скалярные user/pass): %#v", pn.Protocol, sf)
				}
			}

			obOld, err := EmitXrayWithCaps(pn, legacy)
			if err != nil {
				t.Fatalf("EmitXrayWithCaps(%s, legacy): %v", pn.Protocol, err)
			}
			so := mapOf(obOld["settings"])
			if so["address"] != nil {
				t.Errorf("%s legacy settings не должны содержать плоский address: %#v", pn.Protocol, so)
			}
			if pn.Protocol == "vless" || pn.Protocol == "vmess" {
				vn := listOf(so["vnext"])
				if len(vn) != 1 || strOf(mapOf(vn[0])["address"]) != pn.Host {
					t.Errorf("%s legacy vnext: %#v", pn.Protocol, so)
				}
			} else {
				sv := listOf(so["servers"])
				if len(sv) != 1 || strOf(mapOf(sv[0])["address"]) != pn.Host {
					t.Errorf("%s legacy servers: %#v", pn.Protocol, so)
				}
			}
		}
	})
}

// TestRouterCapabilityConsistent: вердикт ядра совпадает с эмиттером — если
// XrayOutbound или ClashProxy отказали, Support отдаёт тот же код и параметры;
// вердикт OK возможен только при успешной эмиссии.
func TestRouterCapabilityConsistent(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	latest := CapsLatest()
	for i, n := range rtCapAll(t) {
		_, xerr := XrayOutbound(n, "xcp-probe")
		rtCapSame(t, i, n, "xray", Support(n, "xray", latest), xerr)
		_, merr := ClashProxy(n, "probe")
		rtCapSame(t, i, n, "mihomo", Support(n, "mihomo", latest), merr)
	}
}

func rtCapSame(t *testing.T, i int, n Node, kernel string, v Verdict, err error) {
	t.Helper()
	what := kernel + "/" + n.Protocol
	if err == nil {
		if !v.OK {
			t.Errorf("узел %d (%s): эмиттер принял, а вердикт не OK: %s", i, what, v.Code)
		}
		return
	}
	var se *SourceError
	if v.OK {
		t.Errorf("узел %d (%s): эмиттер отказал (%v), а вердикт OK", i, what, err)
		return
	}
	if !errors.As(err, &se) || v.Code != se.Code {
		t.Errorf("узел %d (%s): код вердикта %q не совпал с ошибкой эмиттера %v", i, what, v.Code, err)
		return
	}
	for k, want := range se.Params {
		if v.Params[k] != want {
			t.Errorf("узел %d (%s): параметр %s=%q, у эмиттера %q", i, what, k, v.Params[k], want)
		}
	}
}

// TestRouterVerdictJSON: ключи вердикта — контракт клиента.
func TestRouterVerdictJSON(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	keys := func(v Verdict) []string {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("вердикт не объект: %v", err)
		}
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	full := keys(Verdict{OK: false, Code: CodeNeedsMihomo, Params: map[string]string{"kernel_min": "1.19.22"}, Notes: []string{CodeNoteUDPDropped}})
	if strings.Join(full, ",") != "code,notes,ok,params" {
		t.Errorf("ключи вердикта с отказом: %v", full)
	}
	if got := keys(Verdict{OK: true}); strings.Join(got, ",") != "ok" {
		t.Errorf("ключи вердикта OK: %v", got)
	}
}

// rtCapCase — строка матрицы: узел и ожидаемые вердикты обоих ядер при CapsLatest.
type rtCapCase struct {
	name       string
	node       func(t *testing.T) Node
	xrayCode   string
	xrayParams map[string]string
	mihomoCode string
}

func rtCapFromLink(scheme string, mutate func(n *Node)) func(t *testing.T) Node {
	return func(t *testing.T) Node {
		n := rtCapLink(t, scheme)
		if mutate != nil {
			mutate(&n)
		}
		return n
	}
}

// rtCapFromInput берёт узел входного файла по порядковому номеру.
func rtCapFromInput(file string, idx int, mutate func(n *Node)) func(t *testing.T) Node {
	return func(t *testing.T) Node {
		nodes := rtCapInput(t, file)
		if idx >= len(nodes) {
			t.Fatalf("в %s нет узла %d", file, idx)
		}
		n := nodes[idx]
		if mutate != nil {
			mutate(&n)
		}
		return n
	}
}

// TestRouterCapabilityMatrix: протоколы, транспорты, TLS, родные узлы Xray-JSON.
func TestRouterCapabilityMatrix(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	latest := CapsLatest()

	cases := []rtCapCase{
		{name: "vless_ws", node: rtCapFromLink("vless_ws", nil)},
		{name: "vless_reality", node: rtCapFromLink("vless_reality", nil)},
		{name: "vless_grpc", node: rtCapFromLink("vless_grpc", nil)},
		{name: "vless_httpupgrade", node: rtCapFromLink("vless_httpupgrade", nil)},
		{name: "vless_tls_alpn", node: rtCapFromLink("vless_tls_alpn", nil)},
		{name: "vmess_ws_tls", node: rtCapFromLink("vmess_ws_tls", nil)},
		// port в JSON ссылки vmess — число: разбор принимает и число, и строку.
		{name: "vmess_grpc_numeric_port", node: func(t *testing.T) Node {
			n := rtCapLink(t, "vmess_grpc")
			if n.Port <= 0 {
				t.Fatalf("vmess с числовым port: порт %d", n.Port)
			}
			return n
		}},
		{name: "trojan_grpc", node: rtCapFromLink("trojan_grpc", nil)},
		{name: "ss_plain", node: rtCapFromLink("ss_plain", nil)},
		{name: "socks", node: rtCapFromLink("socks", nil)},
		{name: "http_proxy", node: rtCapFromLink("http_proxy", nil)},
		{name: "wireguard", node: rtCapFromLink("wireguard", nil)},
		{name: "ss_plugin", node: rtCapFromLink("ss_plugin", nil), xrayCode: CodeSSPluginXray},
		{name: "hysteria2", node: rtCapFromLink("hysteria2", nil)},
		{name: "hy2_alias", node: rtCapFromLink("hy2_alias", nil)},
		{name: "tuic", node: rtCapFromLink("tuic", nil), xrayCode: CodeTUICXray},
		{name: "hysteria_v1", node: rtCapFromLink("hysteria_v1", nil), xrayCode: CodeUnsupportedType, mihomoCode: CodeUnsupportedType},
		{name: "vmess_h2", node: rtCapFromLink("vmess_h2", nil), xrayCode: CodeXrayNoHTTPTransport,
			xrayParams: map[string]string{"network": "h2"}},
		{name: "insecure_without_pin", node: rtCapFromLink("trojan_ws", nil), xrayCode: CodeXrayNoInsecure},
		{name: "insecure_with_pin", node: rtCapFromLink("trojan_ws", func(n *Node) {
			n.TLS.Insecure = true
			n.TLS.PinSHA256 = []string{"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
		})},
		{name: "kcp", node: rtCapFromLink("vless_kcp", nil), mihomoCode: CodeKCPMihomo},
		{name: "xhttp_download_settings_link", node: rtCapFromLink("vless_xhttp", func(n *Node) {
			n.Transport.XHTTP = map[string]any{"downloadSettings": map[string]any{"address": "x.example"}}
		}), xrayCode: CodeXHTTPDownloadSettings, mihomoCode: CodeXHTTPDownloadSettings},
		{name: "clash_anytls_passthrough", node: func(t *testing.T) Node {
			for _, n := range rtCapInput(t, "clash_passthrough.yaml") {
				if n.Protocol == "anytls" {
					return n
				}
			}
			t.Fatal("в clash_passthrough.yaml нет узла anytls")
			return Node{}
		}, xrayCode: CodeAnyTLSXray},
		// Родные узлы Xray-JSON: оригинал уходит ядру как есть, поэтому запреты
		// Xray 26.x проверяет пробная эмиссия оригинала.
		{name: "raw_allow_insecure_with_pin", node: rtCapFromInput("xray_forbidden_fields.json", 0, nil), xrayCode: CodeXrayNoInsecure},
		{name: "raw_h2", node: rtCapFromInput("xray_forbidden_fields.json", 1, nil), xrayCode: CodeXrayNoHTTPTransport},
		{name: "raw_http_settings_tcp", node: rtCapFromInput("xray_forbidden_fields.json", 2, nil), xrayCode: CodeXrayNoHTTPTransport},
		{name: "raw_xhttp_headers_host", node: rtCapFromInput("xray_forbidden_fields.json", 3, nil), xrayCode: CodeXrayForbiddenKey,
			xrayParams: map[string]string{"key": "xhttpSettings.headers.Host"}},
		{name: "raw_clean_vless", node: rtCapFromInput("xray_outbounds.json", 0, nil)},
		{name: "raw_pins_array", node: func(t *testing.T) Node {
			h := hex.EncodeToString(rtCapPin("a"))
			return rtCapRawTLS(t, []any{h, h}, true)
		}, xrayCode: CodeXrayForbiddenKey, xrayParams: map[string]string{"key": "tlsSettings.pinnedPeerCertSha256"}},
		{name: "raw_pins_bad_length", node: func(t *testing.T) Node {
			return rtCapRawTLS(t, hex.EncodeToString(rtCapPin("a"))[:62], true)
		}, xrayCode: CodeXrayForbiddenKey, xrayParams: map[string]string{"key": "tlsSettings.pinnedPeerCertSha256"}},
		{name: "raw_xhttp_download_settings", node: rtCapFromInput("xray_xhttp.json", 0, func(n *Node) {
			n.Transport.XHTTP["downloadSettings"] = map[string]any{"address": "x.example"}
		}), mihomoCode: CodeXHTTPDownloadSettings},
		{name: "clash_xhttp_download_settings", node: rtCapFromInput("clash_xhttp.yaml", 0, func(n *Node) {
			n.Transport.XHTTP["download-settings"] = map[string]any{"server": "x.example"}
		}), xrayCode: CodeXHTTPDownloadSettings},
	}
	if len(cases) < 19 {
		t.Fatalf("в матрице %d строк, нужно не меньше 19", len(cases))
	}
	raw := 0
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := c.node(t)
			if n.Origin == OriginXrayJSON {
				raw++
			}
			rtCapExpect(t, "xray", Support(n, "xray", latest), c.xrayCode == "", c.xrayCode, c.xrayParams)
			rtCapExpect(t, "mihomo", Support(n, "mihomo", latest), c.mihomoCode == "", c.mihomoCode, nil)
		})
	}
	if raw < 5 {
		t.Errorf("родных узлов Xray-JSON в матрице %d, нужно не меньше 5", raw)
	}
}

// rtCapAWG — узел AmneziaWG из входного файла wg.conf.
func rtCapAWG(t *testing.T, file, version string) Node {
	t.Helper()
	nodes := rtCapInput(t, file)
	if len(nodes) != 1 || nodes[0].WG == nil {
		t.Fatalf("%s: ожидался один узел wireguard", file)
	}
	if version == "1.0" {
		// Классический диалект: те же опции, версия задана явно (в Clash —
		// amnezia-wg-option без признаков 1.5+).
		wg := *nodes[0].WG
		wg.AWGVersion = version
		nodes[0].WG = &wg
	}
	if nodes[0].WG.AWGVersion != version {
		t.Fatalf("%s: версия AWG %q, ожидалась %q", file, nodes[0].WG.AWGVersion, version)
	}
	return nodes[0]
}

// TestRouterCapabilityAWG: пороги диалектов AmneziaWG в Mihomo; в Xray AWG нет.
func TestRouterCapabilityAWG(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	latest := CapsLatest()

	plain := rtCapLink(t, "wireguard")
	rtCapExpect(t, "wg/xray", Support(plain, "xray", Caps{}), true, "", nil)
	rtCapExpect(t, "wg/mihomo", Support(plain, "mihomo", Caps{}), true, "", nil)
	// wg.conf без опций AmneziaWG (ключи wg-quick не делают его AWG) — обычный wireguard.
	for _, n := range rtCapInput(t, "wg_classic.conf") {
		rtCapExpect(t, "wg_classic/xray", Support(n, "xray", Caps{}), true, "", nil)
		rtCapExpect(t, "wg_classic/mihomo", Support(n, "mihomo", Caps{}), true, "", nil)
	}

	cases := []struct {
		file, version, min string
		gate               func(c *Caps, g Gate)
	}{
		{"wg_awg15.conf", "1.0", "1.18.9", func(c *Caps, g Gate) { c.MihomoAWG = g }},
		{"wg_awg15.conf", "1.5", "1.19.13", func(c *Caps, g Gate) { c.MihomoAWG15 = g }},
		{"wg_awg20.conf", "2.0", "1.19.14", func(c *Caps, g Gate) { c.MihomoAWG20 = g }},
		{"wg_awg31.conf", "3.1", "1.19.30", func(c *Caps, g Gate) { c.MihomoAWG3 = g }},
	}
	for _, c := range cases {
		t.Run(c.version, func(t *testing.T) {
			n := rtCapAWG(t, c.file, c.version)
			rtCapExpect(t, "xray", Support(n, "xray", latest), false, CodeAWGXray, nil)
			rtCapExpect(t, "mihomo/latest", Support(n, "mihomo", latest), true, "", nil)

			caps := latest
			c.gate(&caps, Gate{OK: false, Min: c.min})
			rtCapExpect(t, "mihomo/below", Support(n, "mihomo", caps), false, CodeNeedsMihomo, map[string]string{"kernel_min": c.min})

			// Порог чужого диалекта версию не затрагивает.
			other := latest
			for _, o := range cases {
				if o.version != c.version {
					o.gate(&other, Gate{OK: false, Min: o.min})
				}
			}
			rtCapExpect(t, "mihomo/other-gates-closed", Support(n, "mihomo", other), true, "", nil)
		})
	}

	// AWG2-01: классификация диалектов 1.0/1.5/2.0/3.1, строгий int(3) для version,
	// конфликт v3 + v1.5 (CodeAWGV3Conflict) и вложенный ip-stack.
	t.Run("dialects_and_v3_rules", func(t *testing.T) {
		jc, s1, s3, itime := 4, 20, 17, 60
		rt := true
		if got := DetectWireGuardDialect(&AWGOptions{Jc: &jc, S1: &s1, H1: "111"}); got != DialectClassic {
			t.Errorf("DialectClassic: получено %s", got)
		}
		if got := DetectWireGuardDialect(&AWGOptions{I1: "<b 0x01>", Jc: &jc}); got != Dialect15 {
			t.Errorf("Dialect15 (I1): получено %s", got)
		}
		if got := DetectWireGuardDialect(&AWGOptions{J1: "100", Itime: &itime}); got != Dialect15 {
			t.Errorf("Dialect15 (J1/Itime): получено %s", got)
		}
		if got := DetectWireGuardDialect(&AWGOptions{S3: &s3, I1: "<b 0x01>"}); got != Dialect20 {
			t.Errorf("Dialect20 (S3): получено %s", got)
		}
		if got := DetectWireGuardDialect(&AWGOptions{H1: "100-200"}); got != Dialect20 {
			t.Errorf("Dialect20 (H1 range): получено %s", got)
		}
		if got := DetectWireGuardDialect(&AWGOptions{Version: "3.1", Jc: &jc}); got != Dialect31 {
			t.Errorf("Dialect31 (Version): получено %s", got)
		}
		if got := DetectWireGuardDialect(&AWGOptions{HeaderProtectionKey: "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="}); got != Dialect31 {
			t.Errorf("Dialect31 (HPK): получено %s", got)
		}
		if got := DetectWireGuardDialect(&AWGOptions{ContentPaddingAddition: "0-32", RandomTrailers: &rt, RekeyAfterTime: "100-140"}); got != Dialect31 {
			t.Errorf("Dialect31 (CPA/timers): получено %s", got)
		}

		// Строгий int(3) только для 3.x и отсутствие version для 1.0/1.5/2.0.
		for _, tc := range []struct {
			file, ver string
			wantV3    bool
		}{
			{"wg_awg15.conf", "1.0", false},
			{"wg_awg15.conf", "1.5", false},
			{"wg_awg20.conf", "2.0", false},
			{"wg_awg31.conf", "3.1", true},
		} {
			n := rtCapAWG(t, tc.file, tc.ver)
			px, err := ClashProxy(n, "AWG-"+tc.ver)
			if err != nil {
				t.Fatalf("ClashProxy(%s): %v", tc.ver, err)
			}
			opt, _ := px["amnezia-wg-option"].(map[string]any)
			v, has := opt["version"]
			if tc.wantV3 {
				if iv, ok := v.(int); !has || !ok || iv != 3 {
					t.Errorf("версия %s: ожидался int(3), получено %T(%v)", tc.ver, v, v)
				}
			} else if has {
				t.Errorf("версия %s: ключ version не должен писаться, получено %v", tc.ver, v)
			}
		}

		// Конфликты v3 + v1.5: version:3 + j1/itime, HPK + j1/itime, version:1.5 + HPK.
		const privKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
		const pubKey = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
		const hpk = "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="
		conflicts := []struct {
			name string
			opt  map[string]any
			ver  string
		}{
			{"v3_plus_j1", map[string]any{"version": 3, "j1": "100"}, "3.1"},
			{"awgver31_without_map_ver_plus_j1", map[string]any{"jc": 4, "j1": "100"}, "3.1"},
			{"hpk_plus_itime", map[string]any{"header-protection-key": hpk, "itime": 60}, "3.1"},
			{"v15_plus_hpk", map[string]any{"version": "1.5", "header-protection-key": hpk}, "1.5"},
		}
		for _, c := range conflicts {
			if serr := ValidateAWGConflict(c.opt, c.ver); serr == nil || serr.Code != CodeAWGV3Conflict {
				t.Errorf("ValidateAWGConflict(%s): %v, ожидался %s", c.name, serr, CodeAWGV3Conflict)
			}
			badNode := Node{
				Protocol: "wireguard", Host: "node13.example", Port: 51820,
				WG: &WireGuard{
					PrivateKey: privKey, PeerPublicKey: pubKey, Address: []string{"10.0.0.2/32"},
					AWG: c.opt, AWGVersion: c.ver,
				},
			}
			rtCapExpect(t, "conflict/"+c.name, Support(badNode, "mihomo", latest), false, CodeAWGV3Conflict, nil)
		}

		// Вложенный ip-stack (нормализация system -> mips), persistent-keepalive,
		// remote-dns-resolve и refresh-server-ip-interval.
		wgExt := Node{
			Protocol: "wireguard", Host: "node13.example", Port: 51820,
			WG: &WireGuard{
				PrivateKey: privKey, PeerPublicKey: pubKey, Address: []string{"10.0.0.2/32"},
				KeepAlive:               25,
				IPStack:                 "system",
				CongestionController:    "bbr",
				RemoteDNSResolve:        true,
				RefreshServerIPInterval: 300,
			},
		}
		px, err := ClashProxy(wgExt, "WG-Ext")
		if err != nil {
			t.Fatalf("ClashProxy wgExt: %v", err)
		}
		stack, _ := px["ip-stack"].(map[string]any)
		if stack == nil || stack["mode"] != "mips" || stack["congestion-controller"] != "bbr" {
			t.Errorf("ip-stack ожидался {mode:mips, congestion-controller:bbr}, получено %#v", px["ip-stack"])
		}
		if px["persistent-keepalive"] != 25 || px["remote-dns-resolve"] != true || px["refresh-server-ip-interval"] != 300 {
			t.Errorf("расширенные поля WG: keepalive=%v rdns=%v refresh=%v",
				px["persistent-keepalive"], px["remote-dns-resolve"], px["refresh-server-ip-interval"])
		}

		// Clash YAML с underscore-ключами AWG v3 (header_protection_key, rekey) и peers[]:
		// корректные ворота MihomoAWG3, отсутствие ложного awg_v3_conflict и канонизация ключей.
		clashUnderYAML := "proxies:\n" +
			"  - name: awg-under\n" +
			"    type: wireguard\n" +
			"    private-key: " + privKey + "\n" +
			"    ip: 10.0.0.2/32\n" +
			"    peers:\n" +
			"      - server: node13.example\n" +
			"        port: 51820\n" +
			"        public-key: AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE\n" +
			"    amnezia-wg-option:\n" +
			"      jc: 4\n" +
			"      header_protection_key: " + hpk + "\n" +
			"      rekey: 100-140\n"
		prUnder, err := ParseClash([]byte(clashUnderYAML))
		if err != nil || len(prUnder.Nodes) != 1 {
			t.Fatalf("ParseClash underscore AWG: err=%v nodes=%d", err, len(prUnder.Nodes))
		}
		rtCapExpect(t, "clash-under/mihomo-latest", Support(prUnder.Nodes[0], "mihomo", latest), true, "", nil)
		noV3 := latest
		noV3.MihomoAWG3 = Gate{OK: false, Min: "1.19.30"}
		rtCapExpect(t, "clash-under/mihomo-old", Support(prUnder.Nodes[0], "mihomo", noV3), false, CodeNeedsMihomo, map[string]string{"kernel_min": "1.19.30"})
		pxUnder, err := ClashProxy(prUnder.Nodes[0], "awg-under")
		if err != nil {
			t.Fatalf("ClashProxy underscore AWG: %v", err)
		}
		optUnder := mapOf(pxUnder["amnezia-wg-option"])
		if optUnder["version"] != 3 || optUnder["header-protection-key"] != hpk || optUnder["rekey-after-time"] != "100-140" {
			t.Errorf("канонизация amnezia-wg-option: %#v", optUnder)
		}
		peersUnder := listOf(pxUnder["peers"])
		if len(peersUnder) != 1 || strOf(mapOf(peersUnder[0])["public-key"]) != pubKey {
			t.Errorf("нормализация peers[0].public-key: %#v", peersUnder)
		}
	})

	// AWG2-04: Hysteria2 Xray >= 26.11.9, round-trip, AnyTLS, VLESS PQ, TLS ECH,
	// native-транспорты (xdrive, masque, shadow-tls-opts/restls-opts) и hellochrome_155.
	t.Run("awg2_04_matrix", func(t *testing.T) {
		hy2, err := ParseLink("hysteria2://hy2-pass@node5.example:443?obfs=salamander&obfs-password=obfs-pw&mport=20000-30000&upmbps=100&downmbps=200&sni=cdn.example#Hy2Full")
		if err != nil {
			t.Fatalf("ParseLink hy2: %v", err)
		}
		ob, err := XrayOutboundWithCaps(hy2, "xcp-hy2", latest)
		if err != nil {
			t.Fatalf("XrayOutboundWithCaps hy2: %v", err)
		}
		if ob["protocol"] != "hysteria" || rtDig(ob, "settings", "version") != 2 || rtDig(ob, "streamSettings", "network") != "hysteria" {
			t.Errorf("hy2 outbound protocol/version/network: %#v", ob)
		}
		udpMasks := listOf(rtDig(ob, "streamSettings", "finalmask", "udp"))
		var hasSalamander, hasUDPHop bool
		for _, item := range udpMasks {
			m := mapOf(item)
			switch strOf(m["type"]) {
			case "salamander":
				if strOf(rtDig(m, "settings", "password")) == "obfs-pw" {
					hasSalamander = true
				}
			case "udphop":
				if strOf(rtDig(m, "settings", "mode")) == "intervalRemote" && strOf(rtDig(m, "settings", "remotePorts")) == "20000-30000" {
					hasUDPHop = true
				}
			}
		}
		if !hasSalamander || !hasUDPHop {
			t.Errorf("hy2 finalmask.udp: salamander=%v udphop(intervalRemote)=%v (%#v)", hasSalamander, hasUDPHop, udpMasks)
		}
		if rtDig(ob, "streamSettings", "finalmask", "quicParams", "brutalUp") != "100 mbps" ||
			rtDig(ob, "streamSettings", "finalmask", "quicParams", "brutalDown") != "200 mbps" {
			t.Errorf("hy2 quicParams brutal: %#v", rtDig(ob, "streamSettings", "finalmask", "quicParams"))
		}

		// Ворота Xray < 26.11.9 -> CodeNeedsXray (включая OriginXrayJSON).
		oldHy2 := latest
		oldHy2.XrayHysteria2 = Gate{OK: false, Min: "26.11.9"}
		rtCapExpect(t, "hy2/xray-old", Support(hy2, "xray", oldHy2), false, CodeNeedsXray, map[string]string{"kernel_min": "26.11.9"})

		// Round-trip ParseXray -> EmitClash без ложного CodeFinalmaskMihomo.
		file, err := XrayFile([]map[string]any{ob})
		if err != nil {
			t.Fatalf("XrayFile hy2: %v", err)
		}
		back, err := ParseXray(file)
		if err != nil || len(back.Nodes) != 1 {
			t.Fatalf("ParseXray hy2: %v, узлов %d", err, len(back.Nodes))
		}
		rtCapExpect(t, "hy2-raw/xray-old", Support(back.Nodes[0], "xray", oldHy2), false, CodeNeedsXray, map[string]string{"kernel_min": "26.11.9"})
		rtCapExpect(t, "hy2-raw/mihomo", Support(back.Nodes[0], "mihomo", latest), true, "", nil)
		if back.Nodes[0].Transport.Finalmask {
			t.Errorf("round-trip hy2 выставил Finalmask=true")
		}
		if px, err := EmitClash(back.Nodes[0]); err != nil || px["type"] != "hysteria2" || px["obfs"] != "salamander" || px["ports"] != "20000-30000" {
			t.Errorf("round-trip hy2 EmitClash: %v, %#v", err, px)
		}

		// AnyTLS: дефолтный порт 443, фильтр IP-SNI, Clash, sing-box, ворота MihomoAnyTLS, отказ Xray.
		anyLink, err := ParseLink("anytls://any-pass@203.0.113.10?sni=203.0.113.10&alpn=h2#AnyDefaultPort")
		if err != nil {
			t.Fatalf("ParseLink anytls: %v", err)
		}
		if anyLink.Protocol != "anytls" || anyLink.Port != 443 || (anyLink.TLS != nil && anyLink.TLS.SNI != "") {
			t.Errorf("anytls дефолтный порт/IP-SNI: port=%d tls=%+v", anyLink.Port, anyLink.TLS)
		}
		rtCapExpect(t, "anytls/xray", Support(anyLink, "xray", latest), false, CodeAnyTLSXray, nil)
		rtCapExpect(t, "anytls/mihomo", Support(anyLink, "mihomo", latest), true, "", nil)
		oldAny := latest
		oldAny.MihomoAnyTLS = Gate{OK: false, Min: "1.19.15"}
		rtCapExpect(t, "anytls/mihomo-old", Support(anyLink, "mihomo", oldAny), false, CodeNeedsMihomo, map[string]string{"kernel_min": "1.19.15"})

		sbAny, err := ParseSingbox([]byte(`{"outbounds":[{"type":"anytls","tag":"a","server":"node4.example","server_port":8443,"password":"p","idle_session_check_interval":"30s","idle_session_timeout":"45s","min_idle_session":2,"tls":{"enabled":true,"server_name":"cdn.example"}}]}`))
		if err != nil || len(sbAny.Nodes) != 1 || sbAny.Nodes[0].AnyTLS == nil || sbAny.Nodes[0].AnyTLS.MinIdleSession != 2 {
			t.Fatalf("ParseSingbox anytls: %v, %+v", err, sbAny.Nodes)
		}
		if px, err := ClashProxy(sbAny.Nodes[0], "any"); err != nil || px["type"] != "anytls" || px["min-idle-session"] != 2 {
			t.Errorf("ClashProxy anytls: %v, %#v", err, px)
		}

		// VLESS PQ encryption + TLS ECH round-trip (echConfigList <-> ech-opts) + hellochrome_155.
		pqLink := "vless://11111111-1111-4111-8111-111111111111@node1.example:443?encryption=mlkem768x25519plus.native.0rtt.pub&security=tls&sni=cdn.example&fp=hellochrome_155&ech=AEX%2BBAAA#VLESSPQ"
		pqNode, err := ParseLink(pqLink)
		if err != nil {
			t.Fatalf("ParseLink VLESS PQ+ECH: %v", err)
		}
		if !strings.HasPrefix(pqNode.Encryption, "mlkem768x25519plus") || pqNode.TLS == nil || !pqNode.TLS.ECHEnabled || pqNode.TLS.ECHConfig == "" {
			t.Errorf("VLESS PQ/ECH IR: enc=%q tls=%+v", pqNode.Encryption, pqNode.TLS)
		}
		obPQ, err := XrayOutbound(pqNode, "xcp-pq")
		if err != nil {
			t.Fatalf("XrayOutbound VLESS PQ+ECH: %v", err)
		}
		if rtDig(obPQ, "streamSettings", "tlsSettings", "echConfigList") != pqNode.TLS.ECHConfig ||
			rtDig(obPQ, "streamSettings", "tlsSettings", "fingerprint") != "hellochrome_155" {
			t.Errorf("Xray ECH/fp: %#v", rtDig(obPQ, "streamSettings", "tlsSettings"))
		}
		pxPQ, err := ClashProxy(pqNode, "PQ")
		if err != nil {
			t.Fatalf("ClashProxy VLESS PQ+ECH: %v", err)
		}
		echOpts := mapOf(pxPQ["ech-opts"])
		if echOpts["enable"] != true || echOpts["config"] != pqNode.TLS.ECHConfig || pxPQ["encryption"] != pqNode.Encryption {
			t.Errorf("Clash ECH/encryption: ech=%#v enc=%v", echOpts, pxPQ["encryption"])
		}
		// hellochrome_155: нативный в Xray (без note_fingerprint_dropped), в Mihomo заменяется с note.
		if v := Support(pqNode, "xray", latest); !v.OK || rtCapHasNote(v, CodeNoteFingerprintDropped) {
			t.Errorf("hellochrome_155 в Xray не должен давать note_fingerprint_dropped: %+v", v)
		}
		if v := Support(pqNode, "mihomo", latest); !v.OK || !rtCapHasNote(v, CodeNoteFingerprintDropped) {
			t.Errorf("hellochrome_155 в Mihomo должен давать note_fingerprint_dropped: %+v", v)
		}

		// ECH DoH-строка domain+https://... (сохранность '+'), ech=false (выключено) и detour в sing-box.
		echDoH, err := ParseLink("vless://11111111-1111-4111-8111-111111111111@node1.example:443?security=tls&sni=cdn.example&ech=ech.example+https://192.0.2.1/dns-query#DoH")
		if err != nil || echDoH.TLS == nil || echDoH.TLS.ECHConfig != "ech.example+https://192.0.2.1/dns-query" {
			t.Fatalf("ParseLink ECH DoH: err=%v tls=%+v", err, echDoH.TLS)
		}
		if pxDoH, err := ClashProxy(echDoH, "DoH"); err != nil || mapOf(pxDoH["ech-opts"])["query-server-name"] != "ech.example" {
			t.Errorf("ClashProxy ECH DoH query-server-name: err=%v ech=%#v", err, pxDoH["ech-opts"])
		}
		echOff, err := ParseLink("vless://11111111-1111-4111-8111-111111111111@node1.example:443?security=tls&sni=cdn.example&ech=false#NoECH")
		if err != nil || echOff.TLS == nil || echOff.TLS.ECHEnabled || echOff.TLS.ECHConfig != "" {
			t.Errorf("ech=false не должен включать ECH: err=%v tls=%+v", err, echOff.TLS)
		}
		sbDetour, err := ParseSingbox([]byte(`{"outbounds":[{"type":"shadowsocks","tag":"d","server":"node4.example","server_port":8388,"method":"aes-128-gcm","password":"p","detour":"shadowtls-out"}]}`))
		if err != nil || len(sbDetour.Nodes) != 1 {
			t.Fatalf("ParseSingbox detour: %v", err)
		}
		rtCapExpect(t, "detour/xray", Support(sbDetour.Nodes[0], "xray", latest), false, CodeUnsupportedType, nil)
		rtCapExpect(t, "detour/mihomo", Support(sbDetour.Nodes[0], "mihomo", latest), false, CodeUnsupportedType, nil)
		for rawBW, wantBW := range map[string]string{
			"-10 mbps":                   "",
			"1_000":                      "",
			"1e2":                        "",
			"0x1p4":                      "",
			"999999999999999999999 mbps": "",
			"100":                        "100 mbps",
			"0.5":                        "500 kbps",
			"1.5 mbps":                   "1500 kbps",
			"100 MBPS":                   "100 mbps",
			"100 MBps":                   "800 mbps",
			"100 MB/S":                   "800 mbps",
		} {
			if got := normXrayBandwidth(rawBW); got != wantBW {
				t.Errorf("normXrayBandwidth(%q) = %q, ожидалось %q", rawBW, got, wantBW)
			}
		}
		// Регистронезависимая канонизация ключей amnezia-wg-option в ClashProxy (HeaderProtectionKey, CPA, Rekey, Version).
		mixedAWG := "proxies:\n  - name: awg-mixed\n    type: wireguard\n    server: node13.example\n    port: 51820\n    private-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n    public-key: AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=\n    ip: 10.8.0.2/32\n    amnezia-wg-option:\n      Version: \"3.1\"\n      HeaderProtectionKey: AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE\n      CPA: 16\n      Rekey: 120\n"
		if pr, err := ParseClash([]byte(mixedAWG)); err != nil || len(pr.Nodes) != 1 {
			t.Fatalf("ParseClash mixed AWG: %v", err)
		} else if px, err := ClashProxy(pr.Nodes[0], "awg-mixed"); err != nil {
			t.Fatalf("ClashProxy mixed AWG: %v", err)
		} else {
			opt := mapOf(px["amnezia-wg-option"])
			if opt["version"] != 3 || opt["content-padding-addition"] != 16 || opt["rekey-after-time"] != 120 ||
				opt["header-protection-key"] != "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=" {
				t.Errorf("clashAWGOptions не канонизировал смешанный регистр: %#v", opt)
			}
			for _, stale := range []string{"Version", "HeaderProtectionKey", "CPA", "Rekey"} {
				if _, exists := opt[stale]; exists {
					t.Errorf("clashAWGOptions оставил неканонический ключ %q: %#v", stale, opt)
				}
			}
		}

		// Native-транспорты: xdrive (Xray), masque и shadow-tls-opts/restls-opts (Clash).
		xdriveJSON := `{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"xdrive","security":"tls","tlsSettings":{"serverName":"cdn.example"}}}`
		if pr, err := ParseXray([]byte(xdriveJSON)); err != nil || len(pr.Nodes) != 1 {
			t.Fatalf("ParseXray xdrive: %v", err)
		} else {
			rtCapExpect(t, "xdrive/xray", Support(pr.Nodes[0], "xray", latest), true, "", nil)
			rtCapExpect(t, "xdrive/mihomo", Support(pr.Nodes[0], "mihomo", latest), false, CodeUnsupportedType, nil)
		}
		nativeClashYAML := "proxies:\n" +
			"  - {name: m1, type: masque, server: node5.example, port: 443, private-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=, public-key: AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=}\n" +
			"  - {name: st1, type: ss, server: node4.example, port: 8388, cipher: aes-128-gcm, password: p, shadow-tls-opts: {host: cdn.example, password: sp, version: 3}}\n" +
			"  - {name: rt1, type: vless, server: node1.example, port: 443, uuid: 11111111-1111-4111-8111-111111111111, restls-opts: {host: cdn.example, password: rp}}\n"
		if pr, err := ParseClash([]byte(nativeClashYAML)); err != nil || len(pr.Nodes) != 3 {
			t.Fatalf("ParseClash masque/shadow-tls/restls: %v, узлов %d", err, len(pr.Nodes))
		} else {
			for _, n := range pr.Nodes {
				rtCapExpect(t, "native-clash/"+n.Name+"/mihomo", Support(n, "mihomo", latest), true, "", nil)
				rtCapExpect(t, "native-clash/"+n.Name+"/xray", Support(n, "xray", latest), false, CodeUnsupportedType, nil)
			}
		}
	})

	// AWG2-05: отказы удалённых транспортов/XTLS/SSR/SS-шифров и неблокирующие заметки.
	t.Run("awg2_05_removals_and_notes", func(t *testing.T) {
		// h3 и domainsocket/ds (dsSettings) -> CodeXrayNoHTTPTransport.
		for _, raw := range []string{
			`{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"h3","security":"tls","tlsSettings":{"serverName":"cdn.example"}}}`,
			`{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"ds","dsSettings":{"path":"/tmp/x.sock"}}}`,
		} {
			pr, err := ParseXray([]byte(raw))
			if err != nil || len(pr.Nodes) != 1 {
				t.Fatalf("ParseXray removed transport: %v", err)
			}
			rtCapExpect(t, "removed-transport/"+pr.Nodes[0].Transport.Network, Support(pr.Nodes[0], "xray", latest), false, CodeXrayNoHTTPTransport, nil)
		}

		// security: "xtls", xtlsSettings, flow: xtls-rprx-direct -> CodeXrayRemovedXTLS.
		for _, raw := range []string{
			`{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"tcp","security":"xtls","xtlsSettings":{"serverName":"cdn.example"}}}`,
			`{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none","flow":"xtls-rprx-direct"}]}]},"streamSettings":{"network":"tcp","security":"tls","tlsSettings":{"serverName":"cdn.example"}}}`,
		} {
			pr, err := ParseXray([]byte(raw))
			if err != nil || len(pr.Nodes) != 1 {
				t.Fatalf("ParseXray xtls: %v", err)
			}
			rtCapExpect(t, "xtls", Support(pr.Nodes[0], "xray", latest), false, CodeXrayRemovedXTLS, nil)
		}

		// ssr:// и ssd:// -> CodeSSRRemoved.
		for _, link := range []string{
			"ssr://bm9kZTEuZXhhbXBsZTo4Mzg4Om9yaWdpbjphZXMtMjU2LWNmYjpwbGFpbjpiV1Z6YzJGbQ",
			"ssd://eyJhaXJwb3J0IjoiZXhhbXBsZSIsInBvcnQiOjgzODh9",
		} {
			if _, err := ParseLink(link); err == nil {
				t.Errorf("ParseLink(%s) не отказал", link[:6])
			} else {
				rtMustCode(t, err, CodeSSRRemoved)
			}
		}

		// Устаревшие stream-шифры Shadowsocks -> CodeSSCipherRemoved.
		for _, cipher := range []string{"rc4-md5", "aes-256-cfb", "chacha20"} {
			n := Node{Protocol: "shadowsocks", Host: "node4.example", Port: 8388, Method: cipher, Password: "pw"}
			rtCapExpect(t, "ss-cipher/"+cipher+"/xray", Support(n, "xray", latest), false, CodeSSCipherRemoved, nil)
			rtCapExpect(t, "ss-cipher/"+cipher+"/mihomo", Support(n, "mihomo", latest), false, CodeSSCipherRemoved, nil)
		}

		// Неблокирующие заметки Xray: ws/grpc/httpupgrade -> CodeNoteXrayDeprecatedTransport,
		// vmess с alterId > 0 -> CodeNoteVMessAlterID (при OK == true).
		for _, scheme := range []string{"vless_ws", "vless_grpc", "vless_httpupgrade"} {
			n := rtCapLink(t, scheme)
			v := Support(n, "xray", latest)
			if !v.OK || !rtCapHasNote(v, CodeNoteXrayDeprecatedTransport) {
				t.Errorf("%s: ожидался OK + %s, получено %+v", scheme, CodeNoteXrayDeprecatedTransport, v)
			}
		}
		vmAid := rtCapLink(t, "vmess_ws_tls")
		vmAid.AlterID = 16
		vAid := Support(vmAid, "xray", latest)
		if !vAid.OK || !rtCapHasNote(vAid, CodeNoteVMessAlterID) || !rtCapHasNote(vAid, CodeNoteXrayDeprecatedTransport) {
			t.Errorf("vmess alterId=16: ожидался OK + обе заметки, получено %+v", vAid)
		}
	})
}

func rtCapHasNote(v Verdict, code string) bool {
	for _, n := range v.Notes {
		if n == code {
			return true
		}
	}
	return false
}

// TestRouterCapabilityLevelB: потери уровня B не меняют вердикт, а добавляют
// примечания note_*.
func TestRouterCapabilityLevelB(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	latest := CapsLatest()
	off := false

	type probe struct {
		name   string
		node   Node
		kernel string
		note   string
		want   bool
	}
	ws := rtCapLink(t, "vless_ws")
	ws.UDP = &off
	pe := rtCapLink(t, "vless_ws")
	pe.PacketEncoding = "xudp"
	reality := rtCapLink(t, "vless_reality")
	reality.Reality.SpiderX = "/"
	plainReality := rtCapLink(t, "vless_reality")
	plainReality.TLS.Fingerprint = ""
	withFP := func(fp string) Node {
		n := rtCapLink(t, "vless_tls_alpn")
		n.TLS.Fingerprint = fp
		return n
	}
	clash := rtCapInput(t, "clash_xhttp.yaml")[0]
	clash.UDP = &off
	clash.PacketEncoding = "xudp"

	probes := []probe{
		{"udp/xray", ws, "xray", CodeNoteUDPDropped, true},
		{"udp/mihomo", ws, "mihomo", CodeNoteUDPDropped, false},
		{"packet-encoding/xray", pe, "xray", CodeNotePacketEncDropped, true},
		{"packet-encoding/mihomo", pe, "mihomo", CodeNotePacketEncDropped, false},
		{"spiderx/mihomo", reality, "mihomo", CodeNoteSpiderXDropped, true},
		{"spiderx/xray", reality, "xray", CodeNoteSpiderXDropped, false},
		{"fingerprint-hellochrome133/mihomo", withFP("hellochrome_133"), "mihomo", CodeNoteFingerprintDropped, true},
		{"fingerprint-hellochrome133/xray", withFP("hellochrome_133"), "xray", CodeNoteFingerprintDropped, false},
		{"fingerprint-unknown/xray", withFP("weird"), "xray", CodeNoteFingerprintDropped, true},
		{"fingerprint-chrome120/xray", withFP("chrome120"), "xray", CodeNoteFingerprintDropped, false},
		{"fingerprint-chrome120/mihomo", withFP("chrome120"), "mihomo", CodeNoteFingerprintDropped, false},
		{"reality-without-fingerprint/mihomo", plainReality, "mihomo", CodeNoteFingerprintDropped, false},
		// Родное ядро получает оригинал без потерь: примечаний нет.
		{"native-clash/mihomo-udp", clash, "mihomo", CodeNoteUDPDropped, false},
		{"native-clash/xray-udp", clash, "xray", CodeNoteUDPDropped, true},
		{"native-clash/xray-packet-encoding", clash, "xray", CodeNotePacketEncDropped, true},
	}
	for _, p := range probes {
		t.Run(p.name, func(t *testing.T) {
			v := Support(p.node, p.kernel, latest)
			if !v.OK {
				t.Fatalf("вердикт не OK (%s): потери уровня B не должны менять вердикт", v.Code)
			}
			if got := rtCapHasNote(v, p.note); got != p.want {
				t.Errorf("примечание %s: есть %v, ожидалось %v (все: %v)", p.note, got, p.want, v.Notes)
			}
		})
	}
}

// rtCapPin — SHA-256 постоянной строки теста: реальных сертификатов в данных нет.
func rtCapPin(seed string) []byte {
	sum := sha256.Sum256([]byte("xcp-router-test-pin/" + seed))
	return sum[:]
}

// rtCapColon — hex с двоеточиями в верхнем регистре (так пишут отпечаток в ссылках).
func rtCapColon(h string) string {
	parts := make([]string, 0, len(h)/2)
	for i := 0; i+1 < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.ToUpper(strings.Join(parts, ":"))
}

// rtCapRawTLS — родной узел Xray-JSON с TLS: первый узел xray_outbounds.json с
// tlsSettings, а если такого нет, первый vless с переписанным на TLS транспортом.
// Закрепление записывается в Raw как есть (hasPins=false — ключа нет).
func rtCapRawTLS(t *testing.T, pins any, hasPins bool) Node {
	t.Helper()
	nodes := rtCapInput(t, "xray_outbounds.json")
	var base *Node
	for i := range nodes {
		ss, _ := nodes[i].Raw["streamSettings"].(map[string]any)
		if _, ok := ss["tlsSettings"]; ok && nodes[i].Origin == OriginXrayJSON {
			base = &nodes[i]
			break
		}
	}
	if base == nil {
		for i := range nodes {
			if nodes[i].Origin == OriginXrayJSON && nodes[i].Raw["protocol"] == "vless" {
				base = &nodes[i]
				break
			}
		}
	}
	if base == nil {
		t.Fatal("в xray_outbounds.json нет родного узла vless")
	}
	n := *base
	n.Raw = deepCopyMap(base.Raw)
	ss, _ := n.Raw["streamSettings"].(map[string]any)
	if ss == nil {
		ss = map[string]any{"network": "tcp"}
		n.Raw["streamSettings"] = ss
	}
	ts, _ := ss["tlsSettings"].(map[string]any)
	if ts == nil {
		delete(ss, "realitySettings")
		ss["security"] = "tls"
		ts = map[string]any{"serverName": orDefault(n.Host, "node.example")}
		ss["tlsSettings"] = ts
	}
	delete(ts, "pinnedPeerCertSha256")
	if hasPins {
		ts["pinnedPeerCertSha256"] = pins
	}
	return n
}

// TestRouterCapabilityRawPins: вердикт матрицы для каждой формы
// tlsSettings.pinnedPeerCertSha256 родного узла Xray-JSON совпадает с кодом
// выхода `xray run -test` на устройстве. Отвергнутая форма даёт
// xray_forbidden_key и в файл Xray не попадает.
func TestRouterCapabilityRawPins(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	latest := CapsLatest()
	h1 := hex.EncodeToString(rtCapPin("a"))
	h2 := hex.EncodeToString(rtCapPin("b"))
	colon := rtCapColon
	forms := []struct {
		name string
		pins any
	}{
		{"single_lower", h1},
		{"two_comma", h1 + "," + h2},
		{"colons_upper", colon(h1)},
		{"spaces_and_empty_parts", " " + h1 + " , ," + h2 + ","},
		{"empty_string", ""},
		{"array_two", []any{h1, h2}},
		{"short_62", h1[:62]},
		{"long_66", h1 + "ab"},
		{"not_hex_64", strings.Repeat("zz", 32)},
		{"number", json.Number("12345")},
	}
	for i, f := range forms {
		t.Run(f.name, func(t *testing.T) {
			n := rtCapRawTLS(t, f.pins, true)
			v := Support(n, "xray", latest)

			ob := deepCopyMap(n.Raw)
			normalizeXrayRawOutbound(ob, rtXrayCaps(t))
			ob["tag"] = rtNodeTag(i)
			setSockoptMark(ob)
			file, err := XrayFile([]map[string]any{ob, {"protocol": "freedom", "tag": "direct"}})
			if err != nil {
				t.Fatalf("XrayFile: %v", err)
			}
			dir := filepath.Join(rtParseWork(t), "xray-rawpins-"+f.name)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "outbounds.json"), file, 0o600); err != nil {
				t.Fatal(err)
			}
			code, tail := rtRunKernel(rtXrayBin, rtRedactNodes(n), "run", "-test", "-confdir", dir)

			if v.OK != (code == 0) {
				t.Fatalf("форма %s: матрица ok=%v (code %q), xray run -test вернул %d: %s", f.name, v.OK, v.Code, code, tail)
			}
			if !v.OK {
				rtCapExpect(t, f.name, v, false, CodeXrayForbiddenKey, map[string]string{"key": "tlsSettings.pinnedPeerCertSha256"})
				if _, err := XrayOutbound(n, rtNodeTag(i)); err == nil {
					t.Errorf("форма %s: XrayOutbound пропустил отвергнутую форму в файл", f.name)
				}
			}
		})
	}
}

// rtCapSingbox разбирает trojan из JSON sing-box с заданным блоком tls.
func rtCapSingbox(t *testing.T, tls map[string]any) Node {
	t.Helper()
	body, err := json.Marshal(map[string]any{"outbounds": []any{map[string]any{
		"type": "trojan", "tag": "pin-probe", "server": "node.example", "server_port": 443,
		"password": "probe-pass", "tls": tls,
	}}})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	res, err := ParseBody(body)
	if err != nil || len(res.Nodes) != 1 {
		t.Fatalf("ParseBody sing-box: узлов %d, ошибка %v", len(res.Nodes), err)
	}
	return res.Nodes[0]
}

// rtCapRefused: эмиттеры отказывают узлу с кодом pin_not_expressible, а вердикты
// обоих ядер совпадают с этим отказом: в файл ядра ничего не уходит.
func rtCapRefused(t *testing.T, n Node, code string) {
	t.Helper()
	latest := CapsLatest()
	rtCapExpect(t, "xray", Support(n, "xray", latest), false, code, nil)
	rtCapExpect(t, "mihomo", Support(n, "mihomo", latest), false, code, nil)
	_, xerr := XrayOutbound(n, rtNodeTag(0))
	rtCapSame(t, 0, n, "xray", Support(n, "xray", latest), xerr)
	_, merr := ClashProxy(n, "pin-probe")
	rtCapSame(t, 0, n, "mihomo", Support(n, "mihomo", latest), merr)
	if xerr == nil || merr == nil {
		t.Errorf("узел без выражаемого закрепления при отключённой проверке ушёл в ядро: xray=%v mihomo=%v", xerr, merr)
	}
}

// rtCapKernels отдаёт узел обоим ядрам устройства и возвращает outbound Xray и
// прокси Mihomo, которые ядра приняли.
func rtCapKernels(t *testing.T, name string, n Node) (map[string]any, map[string]any) {
	t.Helper()
	ob, err := XrayOutbound(n, rtNodeTag(0))
	if err != nil {
		t.Fatalf("XrayOutbound: %v", err)
	}
	px, err := ClashProxy(n, "pin-probe")
	if err != nil {
		t.Fatalf("ClashProxy: %v", err)
	}
	work := rtParseWork(t)
	rtXrayKernel(t, name, work, rtRedactNodes(n), ob)
	rtMihomoKernel(t, name, work, rtRedactNodes(n), px)
	return ob, px
}

// TestRouterCapabilityPins: закрепление сертификата переносится в оба ядра без
// потерь, а закрепление, которое ядро не выражает, не теряется молча: при
// отключённой проверке сертификата узел отвергается с причиной, без неё идёт с
// примечанием note_pin_dropped. Вердикт ядер — xray run -test и mihomo -t.
func TestRouterCapabilityPins(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	latest := CapsLatest()
	certRaw := rtCapPin("cert")
	certHex := hex.EncodeToString(certRaw)
	certB64 := base64.StdEncoding.EncodeToString(certRaw)
	keyB64 := base64.StdEncoding.EncodeToString(rtCapPin("spki"))

	t.Run("pubkey_insecure", func(t *testing.T) {
		rtCapRefused(t, rtCapSingbox(t, map[string]any{
			"enabled": true, "server_name": "node.example", "insecure": true,
			"certificate_public_key_sha256": []any{keyB64},
		}), CodePinNotExpressible)
	})

	t.Run("pubkey_secure", func(t *testing.T) {
		n := rtCapSingbox(t, map[string]any{
			"enabled": true, "server_name": "node.example",
			"certificate_public_key_sha256": []any{keyB64},
		})
		if len(n.TLS.PinPubKeySHA256) != 1 || len(n.TLS.PinSHA256) != 0 {
			t.Fatalf("закрепление открытого ключа в IR: pubkey=%v cert=%v", n.TLS.PinPubKeySHA256, n.TLS.PinSHA256)
		}
		for _, k := range []string{"xray", "mihomo"} {
			v := Support(n, k, latest)
			if !v.OK || !rtCapHasNote(v, CodeNotePinDropped) {
				t.Errorf("%s: вердикт %+v, ожидался OK с примечанием %s", k, v, CodeNotePinDropped)
			}
		}
		ob, px := rtCapKernels(t, "pins-pubkey-secure", n)
		if _, has := px["skip-cert-verify"]; has {
			t.Errorf("прокси Mihomo содержит skip-cert-verify при включённой проверке")
		}
		if _, has := px["fingerprint"]; has {
			t.Errorf("прокси Mihomo содержит fingerprint, хотя закрепление открытого ключа не выражается")
		}
		if rtDig(ob, "streamSettings", "tlsSettings", "pinnedPeerCertSha256") != nil {
			t.Errorf("в файле Xray есть pinnedPeerCertSha256 для закрепления открытого ключа")
		}
	})

	t.Run("cert_sha256_insecure", func(t *testing.T) {
		n := rtCapSingbox(t, map[string]any{
			"enabled": true, "server_name": "node.example", "insecure": true,
			"certificate_sha256": []any{certB64},
		})
		if len(n.TLS.PinSHA256) != 1 || n.TLS.PinSHA256[0] != certHex {
			t.Fatalf("certificate_sha256 не переведён в hex: %v", n.TLS.PinSHA256)
		}
		for _, k := range []string{"xray", "mihomo"} {
			v := Support(n, k, latest)
			if !v.OK || rtCapHasNote(v, CodeNotePinDropped) {
				t.Errorf("%s: вердикт %+v, ожидался OK без примечания %s", k, v, CodeNotePinDropped)
			}
		}
		ob, px := rtCapKernels(t, "pins-cert-insecure", n)
		if got := rtDig(ob, "streamSettings", "tlsSettings", "pinnedPeerCertSha256"); got != certHex {
			t.Errorf("pinnedPeerCertSha256 в файле Xray не равен hex закрепления: %v", got)
		}
		if px["fingerprint"] != certHex {
			t.Errorf("fingerprint прокси Mihomo не равен hex закрепления: %v", px["fingerprint"])
		}
	})

	t.Run("link_colons_upper", func(t *testing.T) {
		n := rtCapLink(t, "trojan_ws")
		n.TLS.Insecure = true
		n.TLS.PinSHA256 = []string{rtCapColon(certHex)}
		for _, k := range []string{"xray", "mihomo"} {
			if v := Support(n, k, latest); !v.OK || rtCapHasNote(v, CodeNotePinDropped) {
				t.Errorf("%s: вердикт %+v, ожидался OK без примечания", k, v)
			}
		}
		ob, px := rtCapKernels(t, "pins-link-colons", n)
		if got := rtDig(ob, "streamSettings", "tlsSettings", "pinnedPeerCertSha256"); got != certHex {
			t.Errorf("pinnedPeerCertSha256 в файле Xray: %v, ожидался hex в нижнем регистре без двоеточий", got)
		}
		if px["fingerprint"] != certHex {
			t.Errorf("fingerprint прокси Mihomo: %v, ожидался тот же hex", px["fingerprint"])
		}
	})

	t.Run("link_short_pin_insecure", func(t *testing.T) {
		n := rtCapLink(t, "trojan_ws")
		n.TLS.Insecure = true
		n.TLS.PinSHA256 = []string{certHex[:62]}
		rtCapRefused(t, n, CodePinNotExpressible)
	})

	t.Run("two_pins_mihomo_note", func(t *testing.T) {
		n := rtCapLink(t, "trojan_ws")
		n.TLS.Insecure = false
		n.TLS.PinSHA256 = []string{certHex, hex.EncodeToString(rtCapPin("other"))}
		if v := Support(n, "xray", latest); !v.OK || rtCapHasNote(v, CodeNotePinDropped) {
			t.Errorf("xray: вердикт %+v, ожидался OK без примечания (пишутся оба хеша)", v)
		}
		if v := Support(n, "mihomo", latest); !v.OK || !rtCapHasNote(v, CodeNotePinDropped) {
			t.Errorf("mihomo: вердикт %+v, ожидался OK с примечанием (пишется первый хеш)", v)
		}
		rtCapKernels(t, "pins-two", n)
	})

	t.Run("hysteria2_link", func(t *testing.T) {
		n := rtCapLink(t, "hysteria2")
		px, err := ClashProxy(n, "pin-probe")
		if err != nil {
			t.Fatalf("ClashProxy: %v", err)
		}
		fp, _ := px["fingerprint"].(string)
		if b, err := hex.DecodeString(fp); err != nil || len(b) != 32 || fp != strings.ToLower(fp) {
			t.Errorf("fingerprint прокси Mihomo не 64 hex в нижнем регистре: %q", fp)
		}
		rtMihomoKernel(t, "pins-hysteria2", rtParseWork(t), rtRedactNodes(n), px)
	})

	t.Run("http_tls_insecure", func(t *testing.T) {
		n := rtCapLink(t, "http_proxy")
		n.TLS = &TLS{Enabled: true, SNI: "node.example", Insecure: true, PinSHA256: []string{certHex}}
		px, err := ClashProxy(n, "pin-probe")
		if err != nil {
			t.Fatalf("ClashProxy: %v", err)
		}
		if px["fingerprint"] != certHex {
			t.Errorf("fingerprint http-прокси Mihomo: %v, ожидался hex закрепления", px["fingerprint"])
		}
		rtMihomoKernel(t, "pins-http-tls", rtParseWork(t), rtRedactNodes(n), px)
		n.TLS.PinSHA256 = nil
		n.TLS.PinPubKeySHA256 = []string{keyB64}
		if _, err := ClashProxy(n, "pin-probe"); err == nil {
			t.Errorf("http-прокси с отключённой проверкой и закреплением открытого ключа ушёл в Mihomo")
		}
	})
}

// TestRouterCapabilityPinnedInsecure: узел с «insecure» и закреплённым
// сертификатом уходит в Xray без allowInsecure (ключ удалён в Xray 26.x), с
// pinnedPeerCertSha256; вердикт ядра устройства — код выхода `xray run -test`.
func TestRouterCapabilityPinnedInsecure(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	n := rtCapLink(t, "trojan_ws")
	n.TLS.Insecure = true
	n.TLS.PinSHA256 = []string{"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}
	ob, err := XrayOutbound(n, rtNodeTag(0))
	if err != nil {
		t.Fatalf("XrayOutbound отказал узлу с закреплённым сертификатом: %v", err)
	}
	file, err := XrayFile([]map[string]any{ob})
	if err != nil {
		t.Fatalf("XrayFile: %v", err)
	}
	for _, banned := range []string{`"allowInsecure"`} {
		if strings.Contains(string(file), banned) {
			t.Errorf("файл Xray содержит запрещённый ключ %s", banned)
		}
	}
	if !strings.Contains(string(file), `"pinnedPeerCertSha256"`) {
		t.Errorf("в файле Xray нет pinnedPeerCertSha256")
	}
	rtXrayKernel(t, "pinned-insecure", rtParseWork(t), rtRedactNodes(n), ob)
}
