//go:build router

// router-area: sources

package nodes

import (
	"testing"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
)

// Обезличенные ответы провайдеров (testdata/inputs/real_*): тело через ParseBody
// в узлы, узлы — в оба ядра. Вердикт — код выхода `xray run -test` и `mihomo -t`
// ядер устройства; число узлов закреплено по самому файлу, эталонных выходов нет.
// Файлы синтетические: собраны по форме реальных ответов (полные конфиги Xray с
// vless Reality tcp и grpc и hysteria версии 2; Clash с теми же узлами), все
// адреса — в зоне .example; сверку обезличивания делает scripts/check-fixtures-anonymized.js.
func TestRouterParseFixtures(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")

	caps := rtXrayCaps(t)
	var hy2OldXray map[string]string
	linksXrayNo := map[string]string{
		"*/" + CodeUnsupportedType: "x", "*/" + CodeSSPluginXray: "x",
		"*/" + CodeXrayNoInsecure: "x", "*/" + CodeTUICXray: "x",
		"*/" + CodeXrayNoHTTPTransport: "x", "*/" + CodePinNotExpressible: "x",
	}
	if !caps.XrayHysteria2.OK {
		hy2OldXray = map[string]string{"hysteria2/" + CodeNeedsXray: "x"}
		linksXrayNo["hysteria2/"+CodeNeedsXray] = "x"
	}

	cases := []struct {
		file     string
		format   string
		nodes    int
		full     bool
		kernel   bool
		xrayNo   map[string]string
		mihomoNo map[string]string
	}{
		{file: "real_xray.json", format: "xray_json", nodes: 21, full: true, kernel: true, xrayNo: hy2OldXray},
		{file: "real_clash.yaml", format: "clash", nodes: 10, kernel: true, xrayNo: hy2OldXray},
		// Схемы ссылок по одной проверены ядрами в TestRouterNodeLinks.
		{file: "real_links.b64", format: "base64", nodes: 24,
			xrayNo: linksXrayNo,
			// hysteria2 с insecure и закреплением «AA:BB:CC» (не sha256): ядро его не
			// выражает, а проверка отключена — узел отвергается, а не уходит с
			// skip-cert-verify без закрепления
			mihomoNo: map[string]string{"*/" + CodeUnsupportedType: "x", "*/" + CodeKCPMihomo: "x", "*/" + CodePinNotExpressible: "x"}},
	}
	work := rtParseWork(t)
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			res, err := ParseBody(rtInput(t, c.file))
			if err != nil {
				t.Fatalf("ParseBody: %v", err)
			}
			if res.Format != c.format || len(res.Nodes) != c.nodes || len(res.Skipped) != 0 || res.FullConfig != c.full {
				t.Fatalf("format %q (ожидался %s), узлов %d (ожидалось %d), пропусков %d, full %v",
					res.Format, c.format, len(res.Nodes), c.nodes, len(res.Skipped), res.FullConfig)
			}
			obs, px := rtEmitAll(t, res.Nodes, c.xrayNo, c.mihomoNo)
			if c.xrayNo == nil && len(obs) != c.nodes || c.mihomoNo == nil && len(px) != c.nodes {
				t.Errorf("outbound Xray %d, прокси Mihomo %d из %d узлов", len(obs), len(px), c.nodes)
			}
			if !c.kernel {
				return
			}
			redact := rtRedactNodes(res.Nodes...)
			rtXrayKernel(t, c.file, work, redact, obs...)
			rtMihomoKernel(t, c.file, work, redact, px...)
		})
	}

	// clash_passthrough.yaml: anytls возвращает CodeAnyTLSXray в Xray (а ssh — CodeUnsupportedType).
	t.Run("clash_passthrough.yaml", func(t *testing.T) {
		res, err := ParseBody(rtInput(t, "clash_passthrough.yaml"))
		if err != nil || len(res.Nodes) != 2 {
			t.Fatalf("clash_passthrough.yaml: узлов %d, ошибка %v", len(res.Nodes), err)
		}
		for _, n := range res.Nodes {
			want := CodeUnsupportedType
			if n.Protocol == "anytls" {
				want = CodeAnyTLSXray
			}
			_, xerr := XrayOutbound(n, rtNodeTag(0))
			rtMustCode(t, xerr, want)
		}
	})

	// AWG фикстуры: wg_awg31.conf эмитит целочисленный version: 3, а wg_awg15.conf
	// и wg_awg20.conf не содержат ключа version в amnezia-wg-option.
	t.Run("awg_version_field", func(t *testing.T) {
		for file, wantV3 := range map[string]bool{
			"wg_awg15.conf": false,
			"wg_awg20.conf": false,
			"wg_awg31.conf": true,
		} {
			res, err := ParseBody(rtInput(t, file))
			if err != nil || len(res.Nodes) != 1 {
				t.Fatalf("%s: узлов %d, ошибка %v", file, len(res.Nodes), err)
			}
			px, err := ClashProxy(res.Nodes[0], "AWG")
			if err != nil {
				t.Fatalf("%s: ClashProxy: %v", file, err)
			}
			opt, _ := px["amnezia-wg-option"].(map[string]any)
			if len(opt) == 0 {
				t.Fatalf("%s: пустой amnezia-wg-option", file)
			}
			ver, hasVer := opt["version"]
			if wantV3 {
				if vInt, ok := ver.(int); !hasVer || !ok || vInt != 3 {
					t.Errorf("%s: ожидался int(3) в amnezia-wg-option.version, получено %T(%v)", file, ver, ver)
				}
			} else if hasVer {
				t.Errorf("%s: лишний ключ version=%v в amnezia-wg-option", file, ver)
			}
		}
	})
}
