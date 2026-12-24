//go:build router

// router-area: sources

package nodes

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
)

// Проверка разборщиков на устройстве. Вход — обезличенные тела ответов из
// testdata/inputs; вердикт — код выхода `xray run -test` и `mihomo -t` ядер
// устройства плюс свойства модели (оригинал уходит родному ядру без потерь,
// круговые конвертации сохраняют важные поля). Эталонных файлов нет.

// rtParseMarks — метки известных падений: ключ «имя проверки/шаг» (xray, mihomo).
var rtParseMarks = map[string]routertest.KnownMark{}

func rtInput(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(routertest.InputsDir(t), name))
	if err != nil {
		t.Fatalf("входной файл %s не читается: %v", name, err)
	}
	return data
}

// rtParseWork — рабочий каталог проверки на устройстве.
func rtParseWork(t *testing.T) string {
	t.Helper()
	tg := routertest.Current(t)
	if tg.WorkDir == "" {
		return t.TempDir()
	}
	d, err := os.MkdirTemp(tg.WorkDir, "parse-")
	if err != nil {
		t.Fatalf("рабочий каталог: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

// rtRedactNodes очищает вывод ядра от значений всех перечисленных узлов.
func rtRedactNodes(nodes ...Node) func(string) string {
	fs := make([]func(string) string, 0, len(nodes))
	for _, n := range nodes {
		fs = append(fs, rtRedactor(n))
	}
	return func(s string) string {
		for _, f := range fs {
			s = f(s)
		}
		return s
	}
}

// rtXrayKernel отдаёт outbound'ы ядру Xray устройства (`xray run -test`).
func rtXrayKernel(t *testing.T, name, work string, redact func(string) string, obs ...map[string]any) {
	t.Helper()
	list := append(append([]map[string]any{}, obs...), map[string]any{"protocol": "freedom", "tag": "direct"})
	file, err := XrayFile(list)
	if err != nil {
		t.Fatalf("XrayFile: %v", err)
	}
	dir := filepath.Join(work, "xray-"+name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "outbounds.json"), file, 0o600); err != nil {
		t.Fatal(err)
	}
	code, tail := rtRunKernel(rtXrayBin, redact, "run", "-test", "-confdir", dir)
	routertest.Verdict(t, code == 0, rtParseMarks[name+"/xray"], "xray run -test отверг %s: код %d: %s", name, code, tail)
}

// rtMihomoKernel отдаёт прокси ядру Mihomo устройства (`mihomo -t`).
func rtMihomoKernel(t *testing.T, name, work string, redact func(string) string, proxies ...map[string]any) {
	t.Helper()
	file, err := ClashFile(proxies)
	if err != nil {
		t.Fatalf("ClashFile: %v", err)
	}
	var section struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(file, &section); err != nil || len(section.Proxies) != len(proxies) {
		t.Fatalf("файл Mihomo не разбирается: %v", err)
	}
	names := make([]string, 0, len(proxies))
	for _, p := range proxies {
		names = append(names, strOf(p["name"]))
	}
	cfg := map[string]any{
		"mode":    "rule",
		"proxies": section.Proxies,
		"proxy-groups": []any{
			map[string]any{"name": "PROXY", "type": "select", "proxies": names},
		},
		"rules": []string{"MATCH,PROXY"},
	}
	cfgYAML, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("сериализация конфига Mihomo: %v", err)
	}
	dir := filepath.Join(work, "mihomo-"+name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(cfgPath, cfgYAML, 0o600); err != nil {
		t.Fatal(err)
	}
	code, tail := rtRunKernel(rtMihomoBin, redact, "-t", "-d", dir, "-f", cfgPath)
	routertest.Verdict(t, code == 0, rtParseMarks[name+"/mihomo"], "mihomo -t отверг %s: код %d: %s", name, code, tail)
}

// rtDig идёт по вложенным картам: пустой результат — пути нет.
func rtDig(m map[string]any, path ...string) any {
	var cur any = m
	for _, k := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

// rtStrings приводит список из эмиттера (в любом виде) к []string.
func rtStrings(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			out = append(out, strOf(e))
		}
		return out
	}
	return nil
}

// rtEqField сравнивает поле двух карт по текстовому виду (число и строка с
// одним значением равны: 0 из YAML и "0" из JSON — одно и то же поле).
func rtEqField(t *testing.T, what string, a, b any) {
	t.Helper()
	if strOf(a) != strOf(b) && !reflect.DeepEqual(a, b) {
		t.Errorf("%s: %v ≠ %v", what, a, b)
	}
}

func rtMustCode(t *testing.T, err error, want string) {
	t.Helper()
	var se *SourceError
	if !errors.As(err, &se) || se.Code != want {
		t.Fatalf("ожидалась ошибка с кодом %s, получено: %v", want, err)
	}
}

// TestRouterParseClashXHTTP — tracer: Clash YAML с vless xhttp → IR и Raw →
// Mihomo получает оригинал, Xray — полный xhttpSettings; круговые конвертации
// сохраняют alpn, flow, xhttp, udp, packet-encoding, encryption (SRC-05, SRC-06).
func TestRouterParseClashXHTTP(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	data := rtInput(t, "clash_xhttp.yaml")
	res, err := ParseClash(data)
	if err != nil || len(res.Nodes) != 1 || len(res.Skipped) != 0 {
		t.Fatalf("ParseClash: узлов %d, пропусков %d, ошибка %v", len(res.Nodes), len(res.Skipped), err)
	}
	n := res.Nodes[0]
	if n.Origin != OriginClash || n.Format != "yaml" || n.Raw == nil || n.Protocol != "vless" {
		t.Fatalf("узел: origin %s, format %s, protocol %s, Raw %v", n.Origin, n.Format, n.Protocol, n.Raw != nil)
	}
	if n.Transport.Network != "xhttp" || n.Transport.Path != "/xh" || n.Transport.Host != "cdn.example" || n.Transport.Mode != "stream-up" {
		t.Errorf("транспорт xhttp не разобран: %+v", n.Transport)
	}
	if _, ok := n.Transport.XHTTP["x-padding-bytes"]; !ok {
		t.Errorf("в Transport.XHTTP нет x-padding-bytes: %v", n.Transport.XHTTP)
	}
	if _, ok := mapOf(n.Transport.XHTTP["reuse-settings"])["max-concurrency"]; !ok {
		t.Errorf("в Transport.XHTTP нет reuse-settings.max-concurrency: %v", n.Transport.XHTTP)
	}
	if n.TLS == nil || !reflect.DeepEqual(n.TLS.ALPN, []string{"h2", "http/1.1"}) {
		t.Errorf("TLS.ALPN: %+v", n.TLS)
	}
	if n.UDP == nil || !*n.UDP || n.PacketEncoding != "xudp" || n.Encryption != "none" {
		t.Errorf("udp/packet-encoding/encryption не перенесены: udp %v, pe %q, enc %q", n.UDP, n.PacketEncoding, n.Encryption)
	}
	if n.Text == "" || !strings.Contains(n.Text, "xhttp-opts") {
		t.Errorf("Text узла не содержит YAML прокси")
	}

	// Mihomo получает оригинал: меняется только name.
	px, err := ClashProxy(n, n.Name)
	if err != nil {
		t.Fatalf("ClashProxy: %v", err)
	}
	if !reflect.DeepEqual(px, n.Raw) {
		t.Errorf("ClashProxy родного узла отличается от Raw")
	}
	// Xray получает эмиттер: xhttpSettings полностью.
	ob, err := XrayOutbound(n, "xcp-ab12cd34-00000001")
	if err != nil {
		t.Fatalf("XrayOutbound: %v", err)
	}
	xs, _ := rtDig(ob, "streamSettings", "xhttpSettings").(map[string]any)
	for k, want := range map[string]string{"path": "/xh", "host": "cdn.example", "mode": "stream-up", "xPaddingBytes": "100-1000"} {
		if strOf(xs[k]) != want {
			t.Errorf("xhttpSettings.%s = %v, ожидалось %s", k, xs[k], want)
		}
	}
	if b, _ := xs["noGRPCHeader"].(bool); !b {
		t.Errorf("xhttpSettings.noGRPCHeader: %v", xs["noGRPCHeader"])
	}
	if strOf(rtDig(xs, "xmux", "maxConcurrency")) != "16-32" || rtDig(xs, "xmux", "maxConnections") == nil {
		t.Errorf("xhttpSettings.xmux: %v", xs["xmux"])
	}
	if got := rtStrings(rtDig(ob, "streamSettings", "tlsSettings", "alpn")); !reflect.DeepEqual(got, []string{"h2", "http/1.1"}) {
		t.Errorf("tlsSettings.alpn: %v", got)
	}

	// Clash → IR → Xray → IR → Clash.
	file, err := XrayFile([]map[string]any{ob})
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseXray(file)
	if err != nil || len(back.Nodes) != 1 {
		t.Fatalf("ParseXray результата эмиттера: %v", err)
	}
	xn := back.Nodes[0]
	cp, err := ClashProxy(xn, xn.Name)
	if err != nil {
		t.Fatalf("ClashProxy после круга: %v", err)
	}
	if _, has := cp["cipher"]; has {
		t.Errorf("круг Clash→Xray→Clash: у vless появился cipher")
	}
	if got := rtStrings(cp["alpn"]); !reflect.DeepEqual(got, []string{"h2", "http/1.1"}) {
		t.Errorf("круг Clash→Xray→Clash: alpn %v", got)
	}
	if strOf(cp["flow"]) != strOf(n.Raw["flow"]) || strOf(cp["network"]) != "xhttp" {
		t.Errorf("круг Clash→Xray→Clash: flow %q, network %q", cp["flow"], cp["network"])
	}
	if u, _ := cp["udp"].(bool); !u {
		t.Errorf("круг Clash→Xray→Clash: udp %v", cp["udp"])
	}
	src := mapOf(n.Raw["xhttp-opts"])
	dst := mapOf(cp["xhttp-opts"])
	for _, k := range []string{"path", "host", "mode", "x-padding-bytes", "no-grpc-header"} {
		rtEqField(t, "круг Clash→Xray→Clash: xhttp-opts."+k, src[k], dst[k])
	}
	for _, k := range []string{"max-concurrency", "max-connections"} {
		rtEqField(t, "круг Clash→Xray→Clash: reuse-settings."+k,
			rtDig(src, "reuse-settings", k), rtDig(dst, "reuse-settings", k))
	}

	// Clash → IR → Clash (эмиттер, не Raw): udp true и false, packet-encoding, alpn, flow, encryption.
	for _, udp := range []bool{true, false} {
		m := n
		m.UDP = &udp
		m.Flow = "xtls-rprx-vision"
		em, err := EmitClash(m)
		if err != nil {
			t.Fatalf("EmitClash: %v", err)
		}
		if u, _ := em["udp"].(bool); u != udp {
			t.Errorf("круг Clash→IR→Clash: udp %v → %v", udp, em["udp"])
		}
		if em["packet-encoding"] != "xudp" || em["encryption"] != "none" || em["flow"] != "xtls-rprx-vision" {
			t.Errorf("круг Clash→IR→Clash: packet-encoding %v, encryption %v, flow %v", em["packet-encoding"], em["encryption"], em["flow"])
		}
		if got := rtStrings(em["alpn"]); !reflect.DeepEqual(got, []string{"h2", "http/1.1"}) {
			t.Errorf("круг Clash→IR→Clash: alpn %v", got)
		}
	}

	// Вердикт ядер: Mihomo принимает оригинал, Xray — результат эмиттера.
	work := rtParseWork(t)
	redact := rtRedactNodes(n)
	rtMihomoKernel(t, "clash_xhttp", work, redact, px)
	rtXrayKernel(t, "clash_xhttp", work, redact, ob)
}

// TestRouterParseClashRoundTripXray — Xray → IR → Clash → IR → Xray сохраняет
// alpn, flow, xhttp (path, host, mode, extra-поля); vless не получает cipher.
func TestRouterParseClashRoundTripXray(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	res, err := ParseXray(rtInput(t, "xray_xhttp.json"))
	if err != nil || len(res.Nodes) != 1 {
		t.Fatalf("ParseXray: узлов %d, ошибка %v", len(res.Nodes), err)
	}
	n := res.Nodes[0]
	if n.Origin != OriginXrayJSON || n.Format != "json" || n.Protocol != "vless" || n.Transport.Network != "xhttp" {
		t.Fatalf("узел: origin %s, format %s, protocol %s, network %s", n.Origin, n.Format, n.Protocol, n.Transport.Network)
	}
	// Родной узел Xray уходит оригиналом (с тегом и меткой).
	ob, err := XrayOutbound(n, "xcp-ab12cd34-00000002")
	if err != nil {
		t.Fatalf("XrayOutbound: %v", err)
	}
	if !reflect.DeepEqual(rtDig(ob, "streamSettings", "xhttpSettings"), rtDig(n.Raw, "streamSettings", "xhttpSettings")) {
		t.Errorf("родной xhttpSettings изменён при передаче Xray")
	}

	cp, err := ClashProxy(n, "Узел")
	if err != nil {
		t.Fatalf("ClashProxy: %v", err)
	}
	if _, has := cp["cipher"]; has {
		t.Errorf("vless получил cipher")
	}
	file, err := ClashFile([]map[string]any{cp})
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseClash(file)
	if err != nil || len(back.Nodes) != 1 {
		t.Fatalf("ParseClash результата эмиттера: %v", err)
	}
	ob2, err := XrayOutbound(back.Nodes[0], "xcp-ab12cd34-00000002")
	if err != nil {
		t.Fatalf("XrayOutbound после круга: %v", err)
	}
	if !reflect.DeepEqual(rtStrings(rtDig(ob2, "streamSettings", "tlsSettings", "alpn")), rtStrings(rtDig(n.Raw, "streamSettings", "tlsSettings", "alpn"))) {
		t.Errorf("круг Xray→Clash→Xray: alpn изменился")
	}
	if rtDig(ob2, "settings", "vnext") != nil {
		t.Errorf("круг Xray→Clash→Xray: ожидался плоский settings без vnext: %#v", ob2["settings"])
	}
	if strOf(rtDig(ob2, "settings", "address")) != n.Host || strOf(rtDig(ob2, "settings", "id")) != n.UUID {
		t.Errorf("круг Xray→Clash→Xray: плоские address/id: %#v", ob2["settings"])
	}
	if strOf(rtDig(ob2, "settings", "flow")) != "" {
		t.Errorf("круг Xray→Clash→Xray: flow %v", rtDig(ob2, "settings", "flow"))
	}
	src := mapOf(rtDig(n.Raw, "streamSettings", "xhttpSettings"))
	dst := mapOf(rtDig(ob2, "streamSettings", "xhttpSettings"))
	for _, k := range []string{"path", "host", "mode", "xPaddingBytes", "noGRPCHeader"} {
		rtEqField(t, "круг Xray→Clash→Xray: xhttpSettings."+k, src[k], dst[k])
	}
	for _, k := range []string{"maxConcurrency", "maxConnections"} {
		rtEqField(t, "круг Xray→Clash→Xray: xmux."+k, rtDig(src, "xmux", k), rtDig(dst, "xmux", k))
	}

	// Двусторонняя нормализация XrayOutboundWithCaps для OriginXrayJSON (KRN2-05).
	t.Run("krn2_05_raw_flat_normalization", func(t *testing.T) {
		flatCaps := CapsLatest()
		legacyCaps := CapsLatest()
		legacyCaps.XrayFlatOutbound = Gate{OK: false, Min: "25.10.15"}

		// 1. Разворачивание legacy vnext/servers в плоский settings (включая socks/http users[0],
		// удаление alterId у vmess и flow у trojan, сохранение settings.multiplex).
		legacyBody := `{"outbounds":[
			{"tag":"vl","protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none","flow":"xtls-rprx-vision"}]}],"multiplex":{"maxInnerConns":4,"xudpMaxInnerConns":8}}},
			{"tag":"vm","protocol":"vmess","settings":{"vnext":[{"address":"node2.example","port":443,"users":[{"id":"22222222-2222-4222-8222-222222222222","alterId":16,"security":"auto"}]}]}},
			{"tag":"tr","protocol":"trojan","settings":{"servers":[{"address":"node3.example","port":443,"password":"tr-pw","flow":"xtls-rprx-vision"}]}},
			{"tag":"sk","protocol":"socks","settings":{"servers":[{"address":"node5.example","port":1080,"users":[{"user":"u-sk","pass":"p-sk"}]}]}},
			{"tag":"ht","protocol":"http","settings":{"servers":[{"address":"node6.example","port":8080,"users":[{"user":"u-ht","pass":"p-ht"}]}]}}
		]}`
		prLegacy, err := ParseXray([]byte(legacyBody))
		if err != nil || len(prLegacy.Nodes) != 5 {
			t.Fatalf("ParseXray legacy: узлов %d, err=%v", len(prLegacy.Nodes), err)
		}
		vlFlat, err := XrayOutboundWithCaps(prLegacy.Nodes[0], "xcp-vl", flatCaps)
		if err != nil {
			t.Fatalf("XrayOutboundWithCaps vless flat: %v", err)
		}
		if rtDig(vlFlat, "settings", "vnext") != nil || strOf(rtDig(vlFlat, "settings", "address")) != "node1.example" ||
			strOf(rtDig(vlFlat, "settings", "id")) != "11111111-1111-4111-8111-111111111111" ||
			strOf(rtDig(vlFlat, "settings", "multiplex", "maxInnerConns")) != "4" {
			t.Errorf("vless flat normalization: %#v", vlFlat["settings"])
		}
		vmFlat, err := XrayOutboundWithCaps(prLegacy.Nodes[1], "xcp-vm", flatCaps)
		if err != nil {
			t.Fatalf("XrayOutboundWithCaps vmess flat: %v", err)
		}
		if rtDig(vmFlat, "settings", "vnext") != nil || rtDig(vmFlat, "settings", "alterId") != nil ||
			strOf(rtDig(vmFlat, "settings", "address")) != "node2.example" {
			t.Errorf("vmess flat normalization (без alterId): %#v", vmFlat["settings"])
		}
		trFlat, err := XrayOutboundWithCaps(prLegacy.Nodes[2], "xcp-tr", flatCaps)
		if err != nil {
			t.Fatalf("XrayOutboundWithCaps trojan flat: %v", err)
		}
		if rtDig(trFlat, "settings", "servers") != nil || rtDig(trFlat, "settings", "flow") != nil ||
			strOf(rtDig(trFlat, "settings", "password")) != "tr-pw" {
			t.Errorf("trojan flat normalization (без flow): %#v", trFlat["settings"])
		}
		skFlat, err := XrayOutboundWithCaps(prLegacy.Nodes[3], "xcp-sk", flatCaps)
		if err != nil {
			t.Fatalf("XrayOutboundWithCaps socks flat: %v", err)
		}
		if rtDig(skFlat, "settings", "servers") != nil || rtDig(skFlat, "settings", "users") != nil ||
			strOf(rtDig(skFlat, "settings", "user")) != "u-sk" || strOf(rtDig(skFlat, "settings", "pass")) != "p-sk" {
			t.Errorf("socks flat normalization: %#v", skFlat["settings"])
		}
		htFlat, err := XrayOutboundWithCaps(prLegacy.Nodes[4], "xcp-ht", flatCaps)
		if err != nil {
			t.Fatalf("XrayOutboundWithCaps http flat: %v", err)
		}
		if rtDig(htFlat, "settings", "servers") != nil || rtDig(htFlat, "settings", "users") != nil ||
			strOf(rtDig(htFlat, "settings", "user")) != "u-ht" || strOf(rtDig(htFlat, "settings", "pass")) != "p-ht" {
			t.Errorf("http flat normalization: %#v", htFlat["settings"])
		}

		// 2. Обратное сворачивание плоского settings -> vnext/servers при XrayFlatOutbound.OK == false.
		prFlat, err := ParseXray(rtInput(t, "xray_flat_outbounds.json"))
		if err != nil || len(prFlat.Nodes) != 6 {
			t.Fatalf("ParseXray flat: узлов %d, err=%v", len(prFlat.Nodes), err)
		}
		for _, fn := range prFlat.Nodes {
			obOld, err := XrayOutboundWithCaps(fn, "xcp-old-"+fn.Protocol, legacyCaps)
			if err != nil {
				t.Fatalf("XrayOutboundWithCaps(%s, legacy): %v", fn.Protocol, err)
			}
			s := mapOf(obOld["settings"])
			if _, hasAddr := s["address"]; hasAddr {
				t.Errorf("%s legacy wrap оставил верхнеуровневый address: %#v", fn.Protocol, s)
			}
			if fn.Protocol == "vless" || fn.Protocol == "vmess" {
				vn := listOf(s["vnext"])
				if len(vn) != 1 || strOf(mapOf(vn[0])["address"]) != fn.Host {
					t.Errorf("%s legacy wrap vnext: %#v", fn.Protocol, s)
				}
			} else {
				sv := listOf(s["servers"])
				if len(sv) != 1 || strOf(mapOf(sv[0])["address"]) != fn.Host {
					t.Errorf("%s legacy wrap servers: %#v", fn.Protocol, s)
				}
				if fn.Protocol == "socks" || fn.Protocol == "http" {
					us := listOf(mapOf(sv[0])["users"])
					if len(us) != 1 || strOf(mapOf(us[0])["user"]) != fn.UUID || strOf(mapOf(us[0])["pass"]) != fn.Password {
						t.Errorf("%s legacy wrap users: %#v", fn.Protocol, sv[0])
					}
				}
			}
		}

		// 3. Негативный тест: намеренно повреждённый "servers": "rejected" не трогается нормализатором.
		corruptNode := Node{
			Origin:   OriginXrayJSON,
			Protocol: "socks",
			Host:     "node5.example",
			Port:     1080,
			Raw: map[string]any{
				"protocol": "socks",
				"settings": map[string]any{"servers": "rejected"},
			},
		}
		obCorrupt, err := XrayOutboundWithCaps(corruptNode, "xcp-bad", flatCaps)
		if err != nil {
			t.Fatalf("XrayOutboundWithCaps corrupt: %v", err)
		}
		if rtDig(obCorrupt, "settings", "servers") != "rejected" {
			t.Errorf("намеренно повреждённый servers был изменён: %#v", obCorrupt["settings"])
		}
	})

	work := rtParseWork(t)
	redact := rtRedactNodes(n)
	rtXrayKernel(t, "xray_xhttp", work, redact, ob)
	rtMihomoKernel(t, "xray_xhttp", work, redact, cp)
}

// TestRouterParseClashAnchors — merge-ключ раскрыт, short-id без кавычек остаётся
// строкой, оба узла принимаются ядрами.
func TestRouterParseClashAnchors(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	res, err := ParseClash(rtInput(t, "clash_anchors.yaml"))
	if err != nil || len(res.Nodes) != 2 || len(res.Skipped) != 0 {
		t.Fatalf("ParseClash: узлов %d, пропусков %d, ошибка %v", len(res.Nodes), len(res.Skipped), err)
	}
	a, b := res.Nodes[0], res.Nodes[1]
	if _, has := a.Raw["<<"]; has || a.Raw["type"] != "vless" || a.Raw["servername"] != "cdn.example" {
		t.Errorf("merge-ключ не раскрыт в Raw: %v", a.Raw)
	}
	if a.Transport.Network != "ws" || a.Transport.Path != "/w" || a.Transport.Host != "cdn.example" {
		t.Errorf("транспорт ws из якоря: %+v", a.Transport)
	}
	if a.UDP == nil || *a.UDP {
		t.Errorf("udp: false из якоря потерян: %v", a.UDP)
	}
	if b.Reality == nil || b.Reality.ShortID != "12345678" {
		t.Errorf("short-id: %+v", b.Reality)
	}
	if sid, ok := rtDig(b.Raw, "reality-opts", "short-id").(string); !ok || sid != "12345678" {
		t.Errorf("short-id в Raw не строка: %#v", rtDig(b.Raw, "reality-opts", "short-id"))
	}
	if b.UUID != "33333333-3333-4333-8333-333333333333" {
		t.Errorf("uuid: %q", b.UUID)
	}

	work := rtParseWork(t)
	redact := rtRedactNodes(a, b)
	pa, err := ClashProxy(a, "A")
	if err != nil {
		t.Fatal(err)
	}
	pb, err := ClashProxy(b, "B")
	if err != nil {
		t.Fatal(err)
	}
	rtMihomoKernel(t, "clash_anchors", work, redact, pa, pb)
	oa, err := XrayOutbound(a, "xcp-ab12cd34-0000000a")
	if err != nil {
		t.Fatal(err)
	}
	ob, err := XrayOutbound(b, "xcp-ab12cd34-0000000b")
	if err != nil {
		t.Fatal(err)
	}
	rtXrayKernel(t, "clash_anchors", work, redact, oa, ob)
}

// TestRouterParseClashPassthrough — тип Clash, которого модель не знает, проходит
// насквозь; прокси без адреса попадает в Skipped, встроенное действие — нет.
func TestRouterParseClashPassthrough(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	res, err := ParseClash(rtInput(t, "clash_passthrough.yaml"))
	if err != nil {
		t.Fatalf("ParseClash: %v", err)
	}
	if len(res.Nodes) != 2 || len(res.Skipped) != 1 {
		t.Fatalf("узлов %d (ожидалось 2), пропусков %d (ожидался 1)", len(res.Nodes), len(res.Skipped))
	}
	if res.Skipped[0].Code != CodeUnrecognized || res.Skipped[0].Line == 0 {
		t.Errorf("пропуск без адреса: %+v", res.Skipped[0])
	}
	var proxies []map[string]any
	for _, n := range res.Nodes {
		if n.Protocol != strOf(n.Raw["type"]) || n.Host == "" || n.Port == 0 {
			t.Errorf("тип %q не прошёл насквозь: protocol %q, %s:%d", n.Raw["type"], n.Protocol, n.Host, n.Port)
		}
		px, err := ClashProxy(n, n.Name)
		if err != nil {
			t.Errorf("ClashProxy узла типа %s: %v", n.Protocol, err)
			continue
		}
		proxies = append(proxies, px)
		// В Xray такой узел не выражается: причина — код, а не молчание.
		wantXray := CodeUnsupportedType
		if n.Protocol == "anytls" {
			wantXray = CodeAnyTLSXray
		}
		if _, xerr := XrayOutbound(n, "xcp-ab12cd34-0000000c"); xerr == nil {
			t.Errorf("тип %s ушёл в Xray", n.Protocol)
		} else {
			rtMustCode(t, xerr, wantXray)
		}
	}
	rtMihomoKernel(t, "clash_passthrough", rtParseWork(t), rtRedactNodes(res.Nodes...), proxies...)
}

// TestRouterParseClashErrors — ошибки YAML несут номер строки, алиас-бомба
// отклоняется (T-145-04), список прокси сверх предела — too_large.
func TestRouterParseClashErrors(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")

	rtTestParseClashSyntaxAndLimits(t)
	rtTestCore202MKCPFinalmask(t)
	rtTestCore202FinalmaskParseAndSupport(t)
	rtTestCore202TLSRealityAndXHTTP(t)
	rtTestCore202TUICAndLowerQuery(t)

	// --- AWG2-02 и офлайн-часть AWG2-03: контейнеры vpn:// / .vpn и ссылки awg:///wireguard:// ---
	t.Run("awg2_02_vpn_containers_and_awg_links", func(t *testing.T) {
		rtTestAWG202MultiAndBombs(t)
		rtTestAWG202LinksAndRejections(t)
		rtTestAWG202ThreatSurface(t)
		rtTestAWG202RawZlibAndBudgets(t)
	})

	t.Run("awg2_06_identity_keepalive_wrappers", func(t *testing.T) {
		rtTestAWG206IdentityAndDialects(t)
		rtTestAWG206KeepAliveAllSix(t)
		rtTestAWG206VPNWrappers51(t)
	})
}

func rtTestParseClashSyntaxAndLimits(t *testing.T) {
	t.Helper()
	_, err := ParseClash([]byte("proxies:\n  - name: a\n    type: vless\n   server: [broken\n"))
	rtMustCode(t, err, CodeYAMLError)
	var se *SourceError
	if errors.As(err, &se) && (se.Line < 1 || se.Params["line"] == "") {
		t.Errorf("yaml_error без номера строки: %+v", se)
	}

	var b strings.Builder
	b.WriteString("a0: &a0 [x, x, x, x, x, x, x, x, x]\n")
	for i := 1; i < 10; i++ {
		prev := "*a" + string(rune('0'+i-1))
		b.WriteString("a" + string(rune('0'+i)) + ": &a" + string(rune('0'+i)) + " [")
		b.WriteString(strings.TrimSuffix(strings.Repeat(prev+", ", 9), ", "))
		b.WriteString("]\n")
	}
	b.WriteString("proxies: *a9\n")
	_, err = ParseClash([]byte(b.String()))
	rtMustCode(t, err, CodeYAMLError)

	var many strings.Builder
	many.WriteString("proxies:\n")
	for i := 0; i < maxNodes+1; i++ {
		many.WriteString("  - {name: n, type: ss, server: node1.example, port: 1, cipher: aes-128-gcm, password: p}\n")
	}
	_, err = ParseClash([]byte(many.String()))
	rtMustCode(t, err, CodeTooLarge)

	_, err = ParseClash([]byte("   \n"))
	rtMustCode(t, err, CodeEmptyResponse)
}

func rtTestCore202MKCPFinalmask(t *testing.T) {
	t.Helper()
	kcpNode, err := ParseLink("vless://11111111-1111-4111-8111-111111111111@node1.example:443?security=none&type=kcp&headerType=wechat-video&seed=kcp-seed#KCP")
	if err != nil {
		t.Fatalf("ParseLink kcp: %v", err)
	}
	if kcpNode.Transport.HeaderType != "wechat" || kcpNode.Transport.Path != "kcp-seed" {
		t.Errorf("нормализация mKCP: header=%q path=%q", kcpNode.Transport.HeaderType, kcpNode.Transport.Path)
	}
	kcpNone, err := ParseLink("vless://11111111-1111-4111-8111-111111111111@node1.example:443?security=none&type=kcp&headerType=none#KCPNone")
	if err != nil || kcpNone.Transport.HeaderType != "" {
		t.Errorf("headerType=none должен нормализоваться в пустую строку: %q, err=%v", kcpNone.Transport.HeaderType, err)
	}
	rtVerifyMKCPVersions(t, kcpNode, kcpNone)
}

func rtVerifyMKCPVersions(t *testing.T, kcpNode, kcpNone Node) {
	t.Helper()
	latest := CapsLatest()
	obLatest, err := EmitXrayWithCaps(kcpNode, latest)
	if err != nil {
		t.Fatalf("EmitXrayWithCaps latest kcp: %v", err)
	}
	udpLatest := listOf(rtDig(obLatest, "streamSettings", "finalmask", "udp"))
	if len(udpLatest) != 1 || strOf(mapOf(udpLatest[0])["type"]) != "mkcp-legacy" {
		t.Errorf("mKCP >= 26.6.22 ожидался mkcp-legacy: %#v", udpLatest)
	}
	if strOf(rtDig(mapOf(udpLatest[0]), "settings", "header")) != "wechat" ||
		strOf(rtDig(mapOf(udpLatest[0]), "settings", "value")) != "kcp-seed" {
		t.Errorf("mKCP >= 26.6.22 настройки mkcp-legacy: %#v", udpLatest)
	}
	rtVerifyMKCPMidAndOld(t, kcpNode, kcpNone, latest)
}

func rtVerifyMKCPMidAndOld(t *testing.T, kcpNode, kcpNone Node, latest Caps) {
	t.Helper()
	midCaps := latest
	midCaps.XrayMKCPLegacy.OK = false
	obMid, err := EmitXrayWithCaps(kcpNode, midCaps)
	if err != nil {
		t.Fatalf("EmitXrayWithCaps mid kcp: %v", err)
	}
	udpMid := listOf(rtDig(obMid, "streamSettings", "finalmask", "udp"))
	if len(udpMid) != 2 || strOf(mapOf(udpMid[0])["type"]) != "header-wechat" {
		t.Errorf("mKCP 26.2.6..26.6.21 ожидался header-wechat: %#v", udpMid)
	} else if strOf(mapOf(udpMid[1])["type"]) != "mkcp-aes128gcm" ||
		strOf(rtDig(mapOf(udpMid[1]), "settings", "password")) != "kcp-seed" {
		t.Errorf("mKCP 26.2.6..26.6.21 ожидался mkcp-aes128gcm: %#v", udpMid)
	}
	obMidNoSeed, err := EmitXrayWithCaps(kcpNone, midCaps)
	if err != nil {
		t.Fatalf("EmitXrayWithCaps mid kcp no seed: %v", err)
	}
	udpMidNoSeed := listOf(rtDig(obMidNoSeed, "streamSettings", "finalmask", "udp"))
	if len(udpMidNoSeed) != 1 || strOf(mapOf(udpMidNoSeed[0])["type"]) != "mkcp-original" {
		t.Errorf("mKCP 26.2.6..26.6.21 без seed ожидался mkcp-original: %#v", udpMidNoSeed)
	}

	oldCaps := midCaps
	oldCaps.XrayFinalmask.OK = false
	obOld, err := EmitXrayWithCaps(kcpNode, oldCaps)
	if err != nil {
		t.Fatalf("EmitXrayWithCaps old kcp: %v", err)
	}
	if strOf(rtDig(obOld, "streamSettings", "kcpSettings", "seed")) != "kcp-seed" ||
		strOf(rtDig(obOld, "streamSettings", "kcpSettings", "header", "type")) != "wechat-video" ||
		rtDig(obOld, "streamSettings", "finalmask") != nil {
		t.Errorf("mKCP < 26.2.6 ожидался классический kcpSettings: %#v", obOld["streamSettings"])
	}
}

func rtVerifyOneFinalmaskCase(t *testing.T, name, raw string, latest, midCaps, oldCaps Caps) {
	t.Helper()
	pr, perr := ParseXray([]byte(raw))
	if perr != nil || len(pr.Nodes) != 1 {
		t.Fatalf("ParseXray(%s): %v", name, perr)
	}
	fn := pr.Nodes[0]
	if !fn.Transport.Finalmask {
		t.Errorf("%s: Transport.Finalmask не выставлен", name)
	}
	if name == "mkcp-legacy" && (fn.Transport.HeaderType != "wechat" || fn.Transport.Path != "s1") {
		t.Errorf("mkcp-legacy IR: header=%q path=%q", fn.Transport.HeaderType, fn.Transport.Path)
	}
	if v := Support(fn, "mihomo", latest); v.OK || v.Code != CodeFinalmaskMihomo {
		t.Errorf("%s: Support(mihomo) = %+v, ожидался %s", name, v, CodeFinalmaskMihomo)
	}
	if v := Support(fn, "xray", oldCaps); v.OK || v.Code != CodeNeedsXray {
		t.Errorf("%s: Support(xray <26.2.6) = %+v, ожидался %s", name, v, CodeNeedsXray)
	}
	if name == "mkcp-legacy" {
		if v := Support(fn, "xray", midCaps); v.OK || v.Code != CodeNeedsXray {
			t.Errorf("mkcp-legacy: Support(xray 26.2.6) = %+v, ожидался %s", v, CodeNeedsXray)
		}
	}
}

func rtTestCore202FinalmaskParseAndSupport(t *testing.T) {
	t.Helper()
	latest := CapsLatest()
	midCaps := latest
	midCaps.XrayMKCPLegacy.OK = false
	oldCaps := midCaps
	oldCaps.XrayFinalmask.OK = false

	for _, tc := range []struct{ name, raw string }{
		{
			name: "mkcp-legacy",
			raw:  `{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"kcp","kcpSettings":{},"finalmask":{"udp":[{"type":"mkcp-legacy","settings":{"header":"wechat","value":"s1"}}]}}}`,
		},
		{
			name: "salamander",
			raw:  `{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"tcp","finalmask":{"udp":[{"type":"salamander","settings":{"password":"p"}}]}}}`,
		},
		{
			name: "quicParams",
			raw:  `{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"tcp","finalmask":{"quicParams":{"congestion":"bbr"}}}}`,
		},
	} {
		rtVerifyOneFinalmaskCase(t, tc.name, tc.raw, latest, midCaps, oldCaps)
	}
	legacyKCPRaw := `{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"kcp","kcpSettings":{"seed":"s","header":{"type":"wechat-video"}}}}`
	if pr, perr := ParseXray([]byte(legacyKCPRaw)); perr != nil || len(pr.Nodes) != 1 {
		t.Fatalf("ParseXray legacy kcp: %v", perr)
	} else if v := Support(pr.Nodes[0], "xray", midCaps); v.OK || v.Code != CodeXrayForbiddenKey {
		t.Errorf("сырой kcpSettings на 26.2.6: %+v, ожидался %s", v, CodeXrayForbiddenKey)
	}
}

func rtTestCore202EmptyRealityPBK(t *testing.T) {
	t.Helper()
	latest := CapsLatest()
	emptyPBKLink, err := ParseLink("vless://11111111-1111-4111-8111-111111111111@node1.example:443?security=reality&sni=cdn.example&pbk=#NoPBK")
	if err != nil {
		t.Fatalf("ParseLink reality no pbk: %v", err)
	}
	_, xerr := EmitXray(emptyPBKLink)
	rtMustCode(t, xerr, CodeRealityNoPublicKey)
	_, cerr := ClashProxy(emptyPBKLink, "NoPBK")
	rtMustCode(t, cerr, CodeRealityNoPublicKey)
	if v := Support(emptyPBKLink, "xray", latest); v.OK || v.Code != CodeRealityNoPublicKey {
		t.Errorf("Support(xray) пустой pbk: %+v", v)
	}
	if v := Support(emptyPBKLink, "mihomo", latest); v.OK || v.Code != CodeRealityNoPublicKey {
		t.Errorf("Support(mihomo) пустой pbk: %+v", v)
	}
	clashRealityCases, err := ParseClash([]byte("proxies:\n  - name: plain\n    type: vless\n    server: node1.example\n    port: 80\n    uuid: 11111111-1111-4111-8111-111111111111\n    tls: false\n    reality-opts: {}\n  - name: badreal\n    type: vless\n    server: node1.example\n    port: 443\n    uuid: 11111111-1111-4111-8111-111111111111\n    tls: true\n    reality-opts: {}\n"))
	if err != nil || len(clashRealityCases.Nodes) != 2 {
		t.Fatalf("ParseClash reality-opts: %v, узлов %d", err, len(clashRealityCases.Nodes))
	}
	if clashRealityCases.Nodes[0].TLS != nil || clashRealityCases.Nodes[0].Reality != nil {
		t.Errorf("tls:false + reality-opts:{} активировал TLS/Reality: %+v", clashRealityCases.Nodes[0])
	}
	if v := Support(clashRealityCases.Nodes[1], "mihomo", latest); v.OK || v.Code != CodeRealityNoPublicKey {
		t.Errorf("tls:true + reality-opts:{}: %+v, ожидался %s", v, CodeRealityNoPublicKey)
	}
}

func rtTestCore202TLSRealityAndXHTTP(t *testing.T) {
	t.Helper()
	noTLSJSON := `{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":80,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"tcp","security":"none","tlsSettings":{}}}`
	if pr, perr := ParseXray([]byte(noTLSJSON)); perr != nil || len(pr.Nodes) != 1 {
		t.Fatalf("ParseXray security=none: %v", perr)
	} else if pr.Nodes[0].TLS != nil {
		t.Errorf("security=none с tlsSettings:{} включил TLS: %+v", pr.Nodes[0].TLS)
	}
	rtTestCore202EmptyRealityPBK(t)

	xhttpSSE, err := xhttpSettings(Transport{Network: "xhttp", Path: "/x", XHTTP: map[string]any{"noSSEHeader": true}}, true)
	if err != nil || xhttpSSE["no-sse-header"] != true {
		t.Errorf("noSSEHeader → Mihomo: %#v, err=%v", xhttpSSE, err)
	}
	xhttpSSEBack, err := xhttpSettings(Transport{Network: "xhttp", Path: "/x", XHTTP: map[string]any{"no-sse-header": true}}, false)
	if err != nil || xhttpSSEBack["noSSEHeader"] != true {
		t.Errorf("no-sse-header → Xray: %#v, err=%v", xhttpSSEBack, err)
	}
	splitHostJSON := `{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"splithttp","splithttpSettings":{"path":"/x","headers":{"Host":"cdn.example"}}}}`
	prSplit, perr := ParseXray([]byte(splitHostJSON))
	if perr != nil || len(prSplit.Nodes) != 1 {
		t.Fatalf("ParseXray splithttp Host: %v", perr)
	}
	_, xerr := XrayOutbound(prSplit.Nodes[0], "xcp-t")
	rtMustCode(t, xerr, CodeXrayForbiddenKey)

	vmPayload := base64.StdEncoding.EncodeToString([]byte(`{"v":"2","ps":"vm-xhttp","add":"node1.example","port":"443","id":"11111111-1111-4111-8111-111111111111","aid":"0","net":"xhttp","type":"stream-up","path":"/xh","tls":"tls","sni":"cdn.example","allow_insecure":"1","extra":{"noSSEHeader":true}}`))
	vmNode, err := ParseLink("vmess://" + vmPayload)
	if err != nil || vmNode.Transport.XHTTP["noSSEHeader"] != true || vmNode.TLS == nil || !vmNode.TLS.Insecure {
		t.Errorf("vmess extra/allow_insecure: err=%v xhttp=%#v tls=%+v", err, vmNode.Transport.XHTTP, vmNode.TLS)
	}
}

func rtTestCore202TUICAndLowerQuery(t *testing.T) {
	t.Helper()
	pin := strings.Repeat("a", 64)
	tuicNode, err := ParseLink("tuic://11111111-1111-4111-8111-111111111111%3Atuic-pw@node7.example:443?sni=cdn.example&pin_sha256=" + pin + "&allow_insecure=1#TUIC")
	if err != nil {
		t.Fatalf("ParseLink tuic %%3A: %v", err)
	}
	if tuicNode.UUID != "11111111-1111-4111-8111-111111111111" || tuicNode.Password != "tuic-pw" {
		t.Errorf("parseTUIC %%3A: uuid=%q pw=%q", tuicNode.UUID, tuicNode.Password)
	}
	if tuicNode.TLS == nil || !tuicNode.TLS.Insecure || len(tuicNode.TLS.PinSHA256) != 1 || tuicNode.TLS.PinSHA256[0] != pin {
		t.Errorf("parseTUIC pin/insecure: tls=%+v", tuicNode.TLS)
	}
	for range 20 {
		q := lowerQuery(url.Values{"sni": {"lower.example"}, "SNI": {"upper.example"}})
		if q["sni"] != "upper.example" {
			t.Fatalf("lowerQuery недетерминирован: получено %q, ожидалось upper.example", q["sni"])
		}
	}
	if q := lowerQuery(url.Values{"SNI": {""}, "sni": {"nonempty.example"}}); q["sni"] != "nonempty.example" {
		t.Errorf("lowerQuery затёр непустой параметр пустым верхнерегистровым дубликатом: %q", q["sni"])
	}
	midCapsCheck := CapsLatest()
	midCapsCheck.XrayMKCPLegacy = Gate{OK: false, Min: "26.6.22"}
	kcpNoneRaw := `{"protocol":"vless","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"kcp","kcpSettings":{"header":{"type":"none"}}}}`
	prKcp, perr := ParseXray([]byte(kcpNoneRaw))
	if perr != nil || len(prKcp.Nodes) != 1 {
		t.Fatalf("ParseXray kcp header none: %v", perr)
	}
	_, xerr := XrayOutboundWithCaps(prKcp.Nodes[0], "xcp-kcp", midCapsCheck)
	rtMustCode(t, xerr, CodeXrayForbiddenKey)
}

func rtTestAWG202MultiAndBombs(t *testing.T) {
	t.Helper()
	const (
		privKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
		pubKey  = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
		hpk     = "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI="
	)
	wgINI := "[Interface]\nPrivateKey = " + privKey + "\nAddress = 10.0.0.2/32\nDNS = $PRIMARY_DNS, $SECONDARY_DNS\nVersion = 3.1\nJc = 4\nJmin = 10\nJmax = 50\nS1 = 20\nS2 = 30\nH1 = 111\nH2 = 222\nH3 = 333\nH4 = 444\nHeaderProtectionKey = " + hpk + "\nContentPaddingAddition = 0-32\nRandomTrailers = on\n\n[Peer]\nPublicKey = " + pubKey + "\nEndpoint = node13.example:51820\nAllowedIPs = 0.0.0.0/0\n"
	wgPlainINI := "[Interface]\nPrivateKey = " + privKey + "\nAddress = 10.0.0.3/32\nDNS = $PRIMARY_DNS\n\n[Peer]\nPublicKey = " + pubKey + "\nEndpoint = node10.example:51820\nAllowedIPs = 0.0.0.0/0\n"
	xrayLC := `{"outbounds":[{"protocol":"vless","tag":"proxy","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]},"streamSettings":{"network":"tcp","security":"tls","tlsSettings":{"serverName":"cdn.example"}}}]}`
	ssLC := `{"cipher":"aes-128-gcm","password":"ss-vpn-password-1","port":"8388","server":"node4.example"}`

	multiJSON := `{"config_version":2,"description":"Cloud Profile","dns1":"192.0.2.53","dns2":"198.51.100.53","hostName":"node13.example",` +
		`"api_config":{"service_type":"vpn","server_country_code":"NL","server_country_name":"Netherlands","subscription":{"end_date":"2027-01-15T00:00:00Z"}},` +
		`"containers":[` +
		`{"container":"amnezia-awg2","awg":{"last_config":` + rtJSONQuote(wgINI) + `}},` +
		`{"container":"amnezia-wireguard","wireguard":{"last_config":` + rtJSONQuote(wgPlainINI) + `}},` +
		`{"container":"amnezia-xray","xray":{"last_config":` + rtJSONQuote(xrayLC) + `}},` +
		`{"container":"amnezia-ssxray","shadowsocks":{"last_config":` + rtJSONQuote(ssLC) + `}},` +
		`{"container":"amnezia-dns","dns":{"port":"53"}}` +
		`]}`
	if len(multiJSON) <= 500 {
		t.Fatalf("тестовый JSON должен быть > 500 байт, сейчас %d", len(multiJSON))
	}
	for name, hdr := range map[string]uint32{
		"qCompress": uint32(len(multiJSON)),
		"api_v2_ff": 0x000000ff,
	} {
		rtVerifyAWG202MultiPayload(t, name, rtPackVPN(t, hdr, []byte(multiJSON)))
	}

	bombHdr := rtPackVPN(t, uint32(MaxInputBytes+4096), []byte(`{"containers":[]}`))
	if _, serr := UnpackVPNPayload(bombHdr, MaxInputBytes); serr == nil || serr.Code != CodeTooLarge {
		t.Errorf("zip-bomb (header > limit): получено %v, ожидался %s", serr, CodeTooLarge)
	}
	const smallLimit = 4096
	bombStream := rtPackVPN(t, 0x000000ff, bytes.Repeat([]byte("A"), smallLimit+1024))
	if _, serr := UnpackVPNPayload(bombStream, smallLimit); serr == nil || serr.Code != CodeTooLarge {
		t.Errorf("zip-bomb (stream > limit): получено %v, ожидался %s", serr, CodeTooLarge)
	}
}

func rtVerifyAWG202MultiPayload(t *testing.T, name, tok string) {
	t.Helper()
	res, cloudCfg, _, err := ParseVPN(tok, MaxInputBytes)
	if err != nil || cloudCfg != nil || len(res.Nodes) != 4 || len(res.Skipped) != 0 {
		t.Fatalf("%s: узлов %d, пропусков %d, cloudCfg %v, ошибка %v", name, len(res.Nodes), len(res.Skipped), cloudCfg != nil, err)
	}
	awgNode := res.Nodes[0]
	if awgNode.WG == nil || awgNode.WG.AWGVersion != "3.1" {
		t.Errorf("%s: первый узел должен быть AWG 3.1: %+v", name, awgNode.WG)
	}
	if !reflect.DeepEqual(awgNode.WG.DNS, []string{"192.0.2.53", "198.51.100.53"}) {
		t.Errorf("%s: подстановка $PRIMARY_DNS/$SECONDARY_DNS: %v", name, awgNode.WG.DNS)
	}
	if awgNode.Cloud == nil || awgNode.Cloud.CountryCode != "NL" || awgNode.Cloud.SubscriptionEndDate != "2027-01-15T00:00:00Z" {
		t.Errorf("%s: метаданные Cloud не сохранены: %+v", name, awgNode.Cloud)
	}
	if res.Nodes[1].Protocol != "wireguard" || res.Nodes[2].Protocol != "vless" || res.Nodes[3].Protocol != "shadowsocks" {
		t.Errorf("%s: порядок/протоколы контейнеров: %s, %s, %s", name, res.Nodes[1].Protocol, res.Nodes[2].Protocol, res.Nodes[3].Protocol)
	}
}

func rtTestAWG202LinksAndRejections(t *testing.T) {
	t.Helper()
	urlPriv := strings.TrimRight(base64.URLEncoding.EncodeToString(bytes.Repeat([]byte{0xfb}, 32)), "=")
	urlPub := strings.TrimRight(base64.URLEncoding.EncodeToString(bytes.Repeat([]byte{0xff}, 32)), "=")
	urlHPK := strings.TrimRight(base64.URLEncoding.EncodeToString(bytes.Repeat([]byte{0xfe}, 32)), "=")
	for _, scheme := range []string{"awg", "wireguard"} {
		uri := scheme + "://" + urlPriv + "@node13.example:51820?publickey=" + urlPub +
			"&address=10.0.0.2/32&version=3.1&header_protection_key=" + urlHPK +
			"&cpa=0-32&random_trailers=on&rekey_after_time=100-140#AWGLink"
		n, err := ParseLink(uri)
		if err != nil {
			t.Fatalf("ParseLink(%s://): %v", scheme, err)
		}
		if n.WG == nil || n.WG.AWGVersion != "3.1" || n.WG.AWG["content-padding-addition"] != "0-32" {
			t.Errorf("%s:// AWG 3.1 поля: %+v", scheme, n.WG)
		}
		if n.WG.AWG["random-trailers"] != true || n.WG.AWG["rekey-after-time"] != "100-140" {
			t.Errorf("%s:// AWG 3.1 trailers/rekey: %+v", scheme, n.WG)
		}
		if strings.ContainsAny(n.WG.PrivateKey, "-_") || len(n.WG.PrivateKey) != 44 {
			t.Errorf("%s:// PrivateKey не нормализован в StdBase64: %q", scheme, n.WG.PrivateKey)
		}
	}

	for _, nc := range []struct{ name, json, code string }{
		{"api_v1_eol", `{"config_version":1,"api_endpoint":"https://gw.example/v1","auth_data":"legacy-secret-1"}`, CodeVPNLegacyAPIV1EOL},
		{"cloud_activation_required", `{"config_version":2,"api_config":{"service_type":"vpn"}}`, CodeVPNCloudActivationRequired},
		{"unsupported_openvpn", `{"containers":[{"container":"amnezia-openvpn","openvpn":{"last_config":"client\n"}}]}`, CodeVPNUnsupportedContainer},
		{"missing_client_config", `{"hostName":"node13.example","userName":"root","password":"admin-secret-9","containers":[{"container":"amnezia-awg2","awg":{}}]}`, CodeVPNMissingClientConfig},
	} {
		tok := rtPackVPN(t, uint32(len(nc.json)), []byte(nc.json))
		_, _, _, err := ParseVPN(tok, MaxInputBytes)
		rtMustCode(t, err, nc.code)
	}
}

func rtTestAWG202ThreatSurface(t *testing.T) {
	t.Helper()
	const (
		privKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
		pubKey  = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
		dynPriv = "AwgDynClientPrivKeySecretValue1234567890abM="
		dynUUID = "22222222-2222-4222-8222-222222222222"
	)
	vars := map[string]string{
		"$WIREGUARD_CLIENT_PRIVATE_KEY": dynPriv,
		"$XRAY_CLIENT_UUID":             dynUUID,
	}
	injJSON := `{"config_version":2,"dns1":"1.1.1.1\nPostUp = /bin/sh","dns2":"1.0.0.1\",\"tag\":\"inj",` +
		`"containers":[` +
		`{"container":"amnezia-awg2","awg":{"last_config":"[Interface]\nPrivateKey = $WIREGUARD_CLIENT_PRIVATE_KEY\nAddress = 10.0.0.2/32\nDNS = $PRIMARY_DNS, $SECONDARY_DNS\n\n[Peer]\nPublicKey = ` + pubKey + `\nEndpoint = node13.example:51820\nAllowedIPs = 0.0.0.0/0\n"}},` +
		`{"container":"amnezia-xray","xray":{"last_config":"{\"outbounds\":[{\"protocol\":\"vless\",\"tag\":\"proxy\",\"settings\":{\"vnext\":[{\"address\":\"node1.example\",\"port\":443,\"users\":[{\"id\":\"$XRAY_CLIENT_UUID\",\"encryption\":\"none\"}]}]}}]}"}}` +
		`]}`
	injRes, _, _, err := ParseVPNWithVars(rtPackVPN(t, 0x000000ff, []byte(injJSON)), MaxInputBytes, vars)
	if err != nil || len(injRes.Nodes) != 2 {
		t.Fatalf("ParseVPNWithVars (clean DNS + exact vars): узлов %d, ошибка %v", len(injRes.Nodes), err)
	}
	if !reflect.DeepEqual(injRes.Nodes[0].WG.DNS, []string{"1.1.1.1", "1.0.0.1"}) ||
		strings.Contains(injRes.Nodes[0].Text, "PostUp") ||
		injRes.Nodes[0].WG.PrivateKey != dynPriv {
		t.Errorf("фильтрация DNS / подстановка WG ключа: dns=%v priv=%q", injRes.Nodes[0].WG.DNS, injRes.Nodes[0].WG.PrivateKey)
	}
	if injRes.Nodes[1].UUID != dynUUID {
		t.Errorf("адресная подстановка XRAY UUID: got %q, want %q", injRes.Nodes[1].UUID, dynUUID)
	}

	for _, badLeakJSON := range []string{
		`{"containers":[{"container":"amnezia-awg2","awg":{"last_config":"[Interface]\nPrivateKey = ` + privKey + `\nAddress = 10.0.0.2/32\n\n[Peer]\n# $WIREGUARD_CLIENT_PRIVATE_KEY\nPublicKey = ` + pubKey + `\nEndpoint = node13.example:51820\nAllowedIPs = 0.0.0.0/0\n"}}]}`,
		`{"containers":[{"container":"amnezia-awg2","awg":{"last_config":"[Interface]\nPrivateKey = ` + privKey + `\nAddress = 10.0.0.2/32\n\n[Peer]\nPrivateKey = $WIREGUARD_CLIENT_PRIVATE_KEY\nPublicKey = ` + pubKey + `\nEndpoint = node13.example:51820\nAllowedIPs = 0.0.0.0/0\n"}}]}`,
		`{"containers":[{"container":"amnezia-xray","xray":{"last_config":"{\"outbounds\":[{\"protocol\":\"vless\",\"tag\":\"$XRAY_CLIENT_UUID\",\"settings\":{\"vnext\":[{\"address\":\"node1.example\",\"port\":443,\"users\":[{\"id\":\"11111111-1111-4111-8111-111111111111\",\"encryption\":\"none\"}]}]}}]}"}}]}`,
		`{"containers":[{"container":"amnezia-xray","xray":{"last_config":"{\"outbounds\":[{\"protocol\":\"vless\",\"tag\":\"p\",\"settings\":{\"vnext\":[{\"address\":\"node1.example\",\"port\":443,\"users\":[{\"id\":\"prefix-$XRAY_CLIENT_UUID\",\"encryption\":\"none\"}]}]}}]}"}}]}`,
	} {
		_, _, _, lerr := ParseVPNWithVars(badLeakJSON, MaxInputBytes, vars)
		rtMustCode(t, lerr, CodeVPNMissingClientConfig)
	}

	deepJSON := `{"x":` + strings.Repeat("[", maxJSONDepth+8) + "1" + strings.Repeat("]", maxJSONDepth+8) + `}`
	_, derr := ParseXray([]byte(deepJSON))
	rtMustCode(t, derr, CodeJSONError)
}

func rtTestAWG202RawZlibAndBudgets(t *testing.T) {
	t.Helper()
	const (
		privKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
		pubKey  = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
	)
	var rawZlibBuf bytes.Buffer
	zwRaw := zlib.NewWriter(&rawZlibBuf)
	_, _ = zwRaw.Write([]byte(`{"containers":[{"container":"amnezia-awg","awg":{"last_config":{"client_priv_key":"` + privKey + `","server_pub_key":"` + pubKey + `","hostName":"node13.example","port":51820,"address":["10.0.0.2/32"],"version":"2.0","Jc":4,"S1":20,"H1":"111"}}}]}`))
	_ = zwRaw.Close()
	rawZlibVPN := "vpn://" + base64.RawURLEncoding.EncodeToString(rawZlibBuf.Bytes())
	rawZlibRes, _, _, err := ParseVPN(rawZlibVPN, MaxInputBytes)
	if err != nil || len(rawZlibRes.Nodes) != 1 || rawZlibRes.Nodes[0].WG == nil || rawZlibRes.Nodes[0].WG.AWGVersion != "2.0" {
		t.Fatalf("ParseVPN raw zlib + JSON address[] + version=2.0: узлов %d, err=%v", len(rawZlibRes.Nodes), err)
	}
	recRound := RecognizeNode(rawZlibRes.Nodes[0].Text)
	if len(recRound.Nodes) != 1 || len(recRound.Errors) != 0 || recRound.Nodes[0].WG == nil || recRound.Nodes[0].WG.AWGVersion != "2.0" {
		t.Errorf("round-trip RecognizeNode(n.Text) потерял узел или AWGVersion=2.0: nodes=%+v errs=%+v", recRound.Nodes, recRound.Errors)
	}

	noAddrJSON := `{"containers":[{"container":"amnezia-wireguard","wireguard":{"last_config":{"client_priv_key":"` + privKey + `","server_pub_key":"` + pubKey + `","hostName":"node10.example","port":51820}}}]}`
	_, _, _, nerr := ParseVPN(noAddrJSON, MaxInputBytes)
	rtMustCode(t, nerr, CodeWGMissingKey)

	for _, crlfJSON := range []string{
		`{"containers":[{"container":"amnezia-awg","awg":{"last_config":{"client_priv_key":"` + privKey + `","server_pub_key":"` + pubKey + `","hostName":"node13.example","port":51820,"client_ip":"10.0.0.2/32\nPostUp = /bin/sh"}}}]}`,
		`{"containers":[{"container":"amnezia-awg","awg":{"last_config":{"client_priv_key":"` + privKey + `","server_pub_key":"` + pubKey + `","hostName":"node13.example","port":51820,"client_ip":"10.0.0.2/32","ip_stack":"gvisor\n[Peer]\nEndpoint = node10.example:1"}}}]}`,
		`{"containers":[{"container":"amnezia-ssxray","shadowsocks":{"last_config":{"cipher":"aes-128-gcm","password":"pw","port":8388,"server":"node4.example\nvless://x"}}}]}`,
	} {
		if _, _, _, cerr := ParseVPN(crlfJSON, MaxInputBytes); cerr == nil {
			t.Errorf("CRLF-инъекция в JSON контейнера не отклонена")
		}
	}

	rtTestAWG202LargeBase64AndPayloads(t)
}

func rtTestAWG202LargeBase64AndPayloads(t *testing.T) {
	t.Helper()
	oneLine := "vless://11111111-1111-4111-8111-111111111111@node1.example:443?security=tls&sni=cdn.example#Node\n"
	padComment := "# " + strings.Repeat("x", 200) + "\n"
	bigSubPlain := oneLine + strings.Repeat(padComment, (MaxInputBytes/len(padComment))+100)
	bigSubB64 := base64.StdEncoding.EncodeToString([]byte(bigSubPlain))
	if bigRes, berr := ParseBody([]byte(bigSubB64)); berr != nil || bigRes.Format != "base64" || len(bigRes.Nodes) != 1 {
		t.Errorf("ParseBody текстовой base64-подписки >1 МиБ: format=%q nodes=%d err=%v", bigRes.Format, len(bigRes.Nodes), berr)
	}

	oversizeB64 := "vpn://" + strings.Repeat("A", 4096)
	if _, serr := UnpackVPNPayload(oversizeB64, 512); serr == nil || serr.Code != CodeTooLarge {
		t.Errorf("UnpackVPNPayload oversize base64: получено %v, ожидался %s", serr, CodeTooLarge)
	}
	smallTok := rtPackVPN(t, 0x000000ff, []byte(`{"containers":[{"container":"amnezia-ssxray","shadowsocks":{"last_config":"{\"cipher\":\"aes-128-gcm\",\"password\":\"pw\",\"port\":8388,\"server\":\"node4.example\"}"}}]}`))
	manyLines := strings.Repeat(smallTok+"\n", maxVPNPayloads+2)
	_, merr := ParseBody([]byte(manyLines))
	rtMustCode(t, merr, CodeTooLarge)
}

func rtTestAWG206IdentityAndDialects(t *testing.T) {
	t.Helper()
	const privKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	const pubKey = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
	plain := Node{
		Protocol: "wireguard", Host: "198.51.100.10", Port: 51820,
		WG: &WireGuard{PrivateKey: privKey, PeerPublicKey: pubKey},
	}
	awg := Node{
		Protocol: "wireguard", Host: "198.51.100.10", Port: 51820,
		WG: &WireGuard{PrivateKey: privKey, PeerPublicKey: pubKey, AWG: map[string]any{"jc": 4}, AWGVersion: "3.0"},
	}
	if plain.IsAWG() || plain.DisplayProtocol() != "wireguard" {
		t.Errorf("plain WG: IsAWG=%v Display=%q", plain.IsAWG(), plain.DisplayProtocol())
	}
	if !awg.IsAWG() || awg.DisplayProtocol() != "amneziawg" {
		t.Errorf("AWG: IsAWG=%v Display=%q", awg.IsAWG(), awg.DisplayProtocol())
	}
	if plain.Identity() != awg.Identity() {
		t.Errorf("Identity изменилась между WG (%s) и AWG (%s)", plain.Identity(), awg.Identity())
	}
	if normProtocol("amneziawg") != "wireguard" || normProtocol("awg") != "wireguard" {
		t.Errorf("normProtocol не приводит amneziawg/awg к wireguard")
	}
	if got := TunnelPeerName("198.51.100.10", 0, 1, true); got != "AmneziaWG-198.51.100.10" {
		t.Errorf("TunnelPeerName AWG: got %q", got)
	}
	if got := TunnelPeerName("198.51.100.10", 1, 2, false); got != "WireGuard-198.51.100.10-2" {
		t.Errorf("TunnelPeerName WG multi: got %q", got)
	}
	jc := 4
	rt := true
	if got := DetectWireGuardDialect(&AWGOptions{Version: "3.0", Jc: &jc}); got != Dialect30 {
		t.Errorf("Dialect30: got %s", got)
	}
	if got := DetectWireGuardDialect(&AWGOptions{Version: "3.0", Jc: &jc, RandomTrailers: &rt}); got != Dialect31 {
		t.Errorf("Dialect31 with RandomTrailers: got %s", got)
	}
	px, err := ClashProxy(awg, "AWG-30")
	if err != nil {
		t.Fatalf("ClashProxy AWG 3.0: %v", err)
	}
	opt, _ := px["amnezia-wg-option"].(map[string]any)
	if v, ok := opt["version"].(int); !ok || v != 3 {
		t.Errorf("AWG 3.0 в Mihomo должен давать version=3, получено %T(%v)", opt["version"], opt["version"])
	}
}

func rtTestAWG206KeepAliveAllSix(t *testing.T) {
	t.Helper()
	rtTestAWG206KeepAliveParsers(t)
	rtTestAWG206KeepAliveClashAndSingbox(t)
}

func rtTestAWG206KeepAliveParsers(t *testing.T) {
	t.Helper()
	const privKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	const pubKey = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
	for _, bad := range []any{"40-20", "0-10", "abc", -1, 70000} {
		if _, ok := parseWGKeepAlive(bad); ok {
			t.Errorf("parseWGKeepAlive(%v) должен вернуть ok=false", bad)
		}
	}
	if ka, ok := parseWGKeepAlive("25-35"); !ok || ka != 25 {
		t.Fatalf("parseWGKeepAlive(25-35): ka=%d ok=%v", ka, ok)
	}
	rtTestAWG206KeepAliveWGAndLink(t, privKey, pubKey)
	vpnJSON := `{"containers":[{"container":"amnezia-awg","awg":{"last_config":{"client_priv_key":"` + privKey + `","server_pub_key":"` + pubKey + `","hostName":"198.51.100.10","port":51820,"client_ip":"10.8.1.2/32","Jc":4,"persistent_keep_alive":"25-35"}}}]}`
	vpnRes, _, _, err := ParseVPN(vpnJSON, MaxInputBytes)
	if err != nil || len(vpnRes.Nodes) != 1 || vpnRes.Nodes[0].WG.KeepAlive != 25 {
		t.Fatalf("2) ParseVPN 25-35: nodes=%+v err=%v", vpnRes.Nodes, err)
	}
}

func rtTestAWG206KeepAliveWGAndLink(t *testing.T, privKey, pubKey string) {
	t.Helper()
	conf := "[Interface]\nPrivateKey = " + privKey + "\nAddress = 10.8.1.2/32\nJc = 4\n[Peer]\nPublicKey = " + pubKey + "\nEndpoint = 198.51.100.10:51820\nPersistentKeepalive = 25-35\n"
	wgNodes, err := ParseWgQuickConf(conf)
	if err != nil || len(wgNodes) != 1 || wgNodes[0].WG.KeepAlive != 25 || wgNodes[0].Name != "AmneziaWG-198.51.100.10" {
		t.Fatalf("1) ParseWgQuickConf 25-35: nodes=%+v err=%v", wgNodes, err)
	}
	link := "awg://" + url.PathEscape(privKey) + "@198.51.100.10:51820?publickey=" + url.QueryEscape(pubKey) + "&jc=4&persistentkeepalive=25-35"
	lnkNode, err := ParseLink(link)
	if err != nil || lnkNode.WG.KeepAlive != 25 || lnkNode.Name != "AmneziaWG-198.51.100.10" {
		t.Fatalf("3) ParseLink 25-35: node=%+v err=%v", lnkNode, err)
	}
	if _, lerr := ParseLink(strings.Replace(link, "25-35", "40-20", 1)); lerr == nil {
		t.Errorf("3) ParseLink с диапазоном 40-20 должен отклоняться")
	}
}

func rtTestAWG206KeepAliveClashAndSingbox(t *testing.T) {
	t.Helper()
	const privKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	const pubKey = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
	// 4 & 6. parse_clash.go + emit_clash.go (normalizeRawClashWG на корне и peers[])
	clashYAML := "proxies:\n  - name: AWG-Clash\n    type: wireguard\n    server: 198.51.100.10\n    port: 51820\n    private-key: " + privKey + "\n    public-key: " + pubKey + "\n    ip: 10.8.1.2/32\n    persistent-keepalive: \"25-35\"\n    peers:\n      - server: 198.51.100.10\n        port: 51820\n        public-key: " + pubKey + "\n        persistent-keepalive: \"25-35\"\n    amnezia-wg-option:\n      jc: 4\n"
	cRes, err := ParseClash([]byte(clashYAML))
	if err != nil || len(cRes.Nodes) != 1 || cRes.Nodes[0].WG.KeepAlive != 25 {
		t.Fatalf("4) ParseClash 25-35: nodes=%+v err=%v", cRes.Nodes, err)
	}
	px, err := ClashProxy(cRes.Nodes[0], "AWG-Clash")
	if err != nil {
		t.Fatalf("6) ClashProxy OriginClash 25-35: %v", err)
	}
	if ka, ok := px["persistent-keepalive"].(int); !ok || ka != 25 {
		t.Errorf("6) normalizeRawClashWG root: got %T(%v), want int(25)", px["persistent-keepalive"], px["persistent-keepalive"])
	}
	if peers, _ := px["peers"].([]any); len(peers) != 1 || mapOf(peers[0])["persistent-keepalive"] != 25 {
		t.Errorf("6) normalizeRawClashWG peers[0]: got %+v", px["peers"])
	}
	// 5. parse_singbox.go
	sbJSON := `{"outbounds":[{"type":"wireguard","tag":"sb-awg","server":"198.51.100.10","server_port":51820,"private_key":"` + privKey + `","peer_public_key":"` + pubKey + `","local_address":["10.8.1.2/32"],"persistent_keepalive_interval":"25-35","jc":4}]}`
	sbRes, err := ParseSingbox([]byte(sbJSON))
	if err != nil || len(sbRes.Nodes) != 1 || sbRes.Nodes[0].WG.KeepAlive != 25 {
		t.Fatalf("5) ParseSingbox 25-35: nodes=%+v err=%v", sbRes.Nodes, err)
	}
}

func rtTestAWG206VPNWrappers51(t *testing.T) {
	t.Helper()
	uncompVPN := rtTestAWG206VPNWrappersPositive(t)
	rtTestAWG206VPNWrappersNegative(t, uncompVPN)
}

func rtTestAWG206VPNWrappersPositive(t *testing.T) string {
	t.Helper()
	const privKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	const pubKey = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="

	// Несжатый Base64 vpn:// с INI, protocol_version = 3.0 и KeepAlive 25-35 + сырой qCompress base64 без префикса vpn://.
	iniRaw := "[Interface]\nPrivateKey = " + privKey + "\nAddress = 10.8.1.2/32\nJc = 4\nprotocol_version = 3.0\n[Peer]\nPublicKey = " + pubKey + "\nEndpoint = 198.51.100.10:51820\nPersistentKeepalive = 25-35\n"
	uncompVPN := "vpn://" + base64.RawURLEncoding.EncodeToString([]byte(iniRaw))
	rINI, _, _, err := ParseVPN(uncompVPN, MaxInputBytes)
	if err != nil || len(rINI.Nodes) != 1 || rINI.Nodes[0].WG.KeepAlive != 25 || rINI.Nodes[0].DisplayProtocol() != "amneziawg" {
		t.Fatalf("uncompressed vpn:// INI: nodes=%+v err=%v", rINI.Nodes, err)
	}
	rawPackedNoPrefix := strings.TrimPrefix(rtPackVPN(t, uint32(len(iniRaw)), []byte(iniRaw)), "vpn://")
	if bRes, bErr := ParseBody([]byte(rawPackedNoPrefix)); bErr != nil || len(bRes.Nodes) != 1 {
		t.Fatalf("ParseBody сырого qCompress INI без vpn://: nodes=%d err=%v", len(bRes.Nodes), bErr)
	}

	// Обёртка {"serverConfig": {"outbounds": [...]}}.
	scDoc := `{"name":"XrayWrap","serverConfig":{"outbounds":[{"protocol":"vless","tag":"p","settings":{"vnext":[{"address":"node1.example","port":443,"users":[{"id":"11111111-1111-4111-8111-111111111111","encryption":"none"}]}]}}]}}`
	rSC, _, _, err := ParseVPN(rtPackVPN(t, uint32(len(scDoc)), []byte(scDoc)), MaxInputBytes)
	if err != nil || len(rSC.Nodes) != 1 || rSC.Nodes[0].Protocol != "vless" {
		t.Fatalf("vpn:// serverConfig Xray: nodes=%+v err=%v", rSC.Nodes, err)
	}

	rtTestAWG206ServersBackup(t, privKey, pubKey)
	rtTestAWG206VPNUnpackedFormats(t)
	return uncompVPN
}

func rtTestAWG206VPNUnpackedFormats(t *testing.T) {
	t.Helper()
	sbDoc := `{"outbounds":[{"type":"vless","tag":"sb1","server":"node2.example","server_port":443,"uuid":"11111111-1111-4111-8111-111111111111"}]}`
	if rSB, _, _, err := ParseVPN(rtPackVPN(t, uint32(len(sbDoc)), []byte(sbDoc)), MaxInputBytes); err != nil || len(rSB.Nodes) != 1 || rSB.Nodes[0].Protocol != "vless" {
		t.Fatalf("vpn:// sing-box JSON: nodes=%+v err=%v", rSB.Nodes, err)
	}
	clashDoc := "proxies:\n  - name: C1\n    type: socks5\n    server: node3.example\n    port: 1080\n"
	if rCL, _, _, err := ParseVPN("vpn://"+base64.RawURLEncoding.EncodeToString([]byte(clashDoc)), MaxInputBytes); err != nil || len(rCL.Nodes) != 1 || rCL.Nodes[0].Protocol != "socks" {
		t.Fatalf("vpn:// Clash YAML: nodes=%+v err=%v", rCL.Nodes, err)
	}
	linksDoc := "vless://11111111-1111-4111-8111-111111111111@node4.example:443?security=none#L1\n"
	if rLN, _, _, err := ParseVPN(rtPackVPN(t, uint32(len(linksDoc)), []byte(linksDoc)), MaxInputBytes); err != nil || len(rLN.Nodes) != 1 || rLN.Nodes[0].Name != "L1" {
		t.Fatalf("vpn:// share links: nodes=%+v err=%v", rLN.Nodes, err)
	}
}

func rtTestAWG206ServersBackup(t *testing.T, privKey, pubKey string) {
	t.Helper()
	srvA := `{"description":"NL-Srv","containers":[{"container":"amnezia-awg","awg":{"last_config":{"client_priv_key":"` + privKey + `","server_pub_key":"` + pubKey + `","hostName":"198.51.100.20","port":51820,"client_ip":"10.8.1.2/32","Jc":4}}}]}`
	srvB := `{"description":"DE-Srv","containers":[{"container":"amnezia-awg2","awg":{"last_config":{"client_priv_key":"` + privKey + `","server_pub_key":"` + pubKey + `","hostName":"198.51.100.21","port":51821,"client_ip":"10.8.1.3/32","protocol_version":"3.1","cascade_endpoint":"203.0.113.9","cascade_port":443,"Jc":4}}}]}`
	backupDoc := `{"Servers/serversList":` + rtJSONQuote("["+srvA+","+srvB+"]") + `}`
	rBak, _, _, err := ParseVPN(rtPackVPN(t, 0x000000ff, []byte(backupDoc)), MaxInputBytes)
	if err != nil || len(rBak.Nodes) != 2 {
		t.Fatalf("vpn:// Servers/serversList: nodes=%d err=%v", len(rBak.Nodes), err)
	}
	if rBak.Nodes[1].Host != "203.0.113.9" || rBak.Nodes[1].Port != 443 || rBak.Nodes[1].WG.AWGVersion != "3.1" {
		t.Errorf("protocol_version + cascade_endpoint: host=%s port=%d ver=%s", rBak.Nodes[1].Host, rBak.Nodes[1].Port, rBak.Nodes[1].WG.AWGVersion)
	}
	px, perr := ClashProxy(rBak.Nodes[1], "DE-Srv")
	if perr != nil {
		t.Fatalf("ClashProxy protocol_version 3.1: %v", perr)
	}
	if opt := mapOf(px["amnezia-wg-option"]); opt["version"] != 3 || opt["protocol_version"] != nil {
		t.Errorf("ClashProxy protocol_version leak: %+v", opt)
	}
}

func rtTestAWG206VPNWrappersNegative(t *testing.T, uncompVPN string) {
	t.Helper()
	// Облачный токен 0x000000ff без открытого api_endpoint -> CodeVPNCloudActivationRequired.
	cloudClosed := `{"config_version":2,"api_config":{"service_type":"amnezia_premium"},"auth_data":{"token":"secret_cloud_tok"}}`
	if _, _, _, cerr := ParseVPN(rtPackVPN(t, 0x000000ff, []byte(cloudClosed)), MaxInputBytes); cerr == nil {
		t.Errorf("ожидался %s для закрытого 0x000000ff токена", CodeVPNCloudActivationRequired)
	} else {
		rtMustCode(t, cerr, CodeVPNCloudActivationRequired)
	}

	// Сырой OpenVPN внутри vpn:// -> CodeVPNUnsupportedContainer(type=openvpn).
	ovpn := "client\ndev tun\nremote 198.51.100.30 1194\n<key>\n-----BEGIN PRIVATE KEY-----\nOVPN_SECRET_KEY_MATERIAL\n-----END PRIVATE KEY-----\n</key>\n"
	if _, _, _, oerr := ParseVPN("vpn://"+base64.RawURLEncoding.EncodeToString([]byte(ovpn)), MaxInputBytes); oerr == nil {
		t.Errorf("ожидался %s для сырого OpenVPN", CodeVPNUnsupportedContainer)
	} else {
		rtMustCode(t, oerr, CodeVPNUnsupportedContainer)
		var se *SourceError
		if !errors.As(oerr, &se) || se.Params["type"] != "openvpn" {
			t.Errorf("params.type=%v, want openvpn", oerr)
		}
	}

	// Негативный тест: вложенный vpn:// в списке ссылок не рекурсируется.
	nestedList := "vpn://" + base64.RawURLEncoding.EncodeToString([]byte(uncompVPN+"\n"))
	_, _, _, nerr := ParseVPN(nestedList, MaxInputBytes)
	rtMustCode(t, nerr, CodeUnrecognized)

	// Шаблонные плейсхолдеры $JUNK_PACKET_COUNT / $INIT_PACKET_MAGIC_HEADER и глубокий serverConfig.
	const privKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	const pubKey = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
	tmplINI := "[Interface]\nPrivateKey = " + privKey + "\nAddress = 10.8.1.2/32\nJc = $JUNK_PACKET_COUNT\nH1 = $INIT_PACKET_MAGIC_HEADER\n[Peer]\nPublicKey = " + pubKey + "\nEndpoint = 198.51.100.10:51820\n"
	_, _, _, terr := ParseVPN("vpn://"+base64.RawURLEncoding.EncodeToString([]byte(tmplINI)), MaxInputBytes)
	rtMustCode(t, terr, CodeVPNMissingClientConfig)

	deepSC := `{"containers":[]}`
	for range maxVPNWrapDepth + 3 {
		deepSC = `{"serverConfig":` + deepSC + `}`
	}
	_, _, _, derr := ParseVPN(rtPackVPN(t, uint32(len(deepSC)), []byte(deepSC)), MaxInputBytes)
	rtMustCode(t, derr, CodeUnrecognized)
}

// rtPackVPN упаковывает payload в vpn://<raw-url-base64(4B header + zlib(payload))>.
func rtPackVPN(t *testing.T, header uint32, raw []byte) string {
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

func rtJSONQuote(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return `"` + s + `"`
}
