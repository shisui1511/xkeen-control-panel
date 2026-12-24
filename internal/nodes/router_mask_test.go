//go:build router

// router-area: sources

package nodes

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// Проверка заглушек и маскирования на устройстве: утверждения о свойствах
// функций на данных проверки (ссылки testdata/links), без ядер и без
// эталонных файлов.

func TestRouterStubs(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")
	base := rtCapLink(t, "vless_ws")
	if IsStub(base) {
		t.Fatalf("рабочий узел распознан заглушкой")
	}
	mutate := func(f func(n *Node)) Node {
		n := base
		f(&n)
		return n
	}
	cases := []struct {
		name string
		node Node
		stub bool
	}{
		{"empty-host", mutate(func(n *Node) { n.Host = "" }), true},
		{"unspecified-host", mutate(func(n *Node) { n.Host = "0.0.0.0" }), true},
		{"loopback-host", mutate(func(n *Node) { n.Host = "127.0.0.1" }), true},
		{"port-0", mutate(func(n *Node) { n.Port = 0 }), true},
		{"port-1", mutate(func(n *Node) { n.Port = 1 }), true},
		{"port-2", mutate(func(n *Node) { n.Port = 2 }), false},
		{"zero-uuid", mutate(func(n *Node) { n.UUID = "00000000-0000-0000-0000-000000000000" }), true},
		{"zero-uuid-password", mutate(func(n *Node) { n.UUID, n.Password = "", "00000000-0000-0000-0000-000000000000" }), true},
		{"talking-name", mutate(func(n *Node) { n.Name = "Истекла подписка" }), false},
	}
	for _, c := range cases {
		if got := IsStub(c.node); got != c.stub {
			t.Errorf("%s: IsStub = %v, ожидалось %v", c.name, got, c.stub)
		}
	}

	list := []Node{base, cases[0].node, base, cases[4].node, base}
	list[2].Port = 8443
	working, stubs := SplitStubs(list)
	if len(working) != 3 || stubs != 2 {
		t.Fatalf("SplitStubs: рабочих %d, заглушек %d (ожидалось 3 и 2)", len(working), stubs)
	}
	if working[1].Port != 8443 {
		t.Errorf("SplitStubs изменил порядок рабочих узлов")
	}
}

func TestRouterMask(t *testing.T) {
	routertest.OneCore(t, "разбор, маскирование и распознавание ссылок узлов не зависят от активного ядра", "TestRouterCapabilityTracer")

	urls := []struct{ in, want string }{
		{"https://sub.example/api/sub/AbCdEf123456?token=zzz", "https://sub.example/…/AbCd…"},
		{"https://user:pass@sub.example/api/sub/AbCdEf123456", "https://sub.example/…/AbCd…"},
		{"https://sub.example", "https://sub.example/…"},
		{"https://sub.example/", "https://sub.example/…"},
		{"https://sub.example/tok", "https://sub.example/…/…"},
		{"not a url", "…"},
		{"", "…"},
	}
	for _, c := range urls {
		got := MaskURL(c.in)
		if got != c.want {
			t.Errorf("MaskURL(%q) = %q, ожидалось %q", c.in, got, c.want)
		}
		for _, leak := range []string{"token=", "zzz", "user", "pass@", "123456"} {
			if strings.Contains(got, leak) {
				t.Errorf("MaskURL(%q) оставил %q", c.in, leak)
			}
		}
	}

	for in, want := range map[string]string{"abcdef": "abcd…", "abcde": "abcd…", "abcd": "…", "abc": "…", "": ""} {
		if got := MaskSecret(in); got != want {
			t.Errorf("MaskSecret(%q) = %q, ожидалось %q", in, got, want)
		}
	}

	// Секреты узлов из данных проверки.
	vless := rtCapLink(t, "vless_reality")
	trojan := rtCapLink(t, "trojan_grpc")
	wg := rtCapLink(t, "wireguard")
	hy2 := rtCapLink(t, "hysteria2")
	has := func(list []string, want string) bool {
		for _, s := range list {
			if s == want {
				return true
			}
		}
		return false
	}
	if s := Secrets(vless); !has(s, vless.UUID) || !has(s, vless.Reality.ShortID) {
		t.Errorf("Secrets(vless) без UUID или shortId: %d значений", len(s))
	}
	if s := Secrets(trojan); !has(s, trojan.Password) || len(s) != 1 {
		t.Errorf("Secrets(trojan): ожидался один пароль, получено %d значений", len(s))
	}
	if s := Secrets(wg); !has(s, wg.WG.PrivateKey) || wg.WG.PreSharedKey != "" && !has(s, wg.WG.PreSharedKey) {
		t.Errorf("Secrets(wireguard) без ключей: %d значений", len(s))
	}
	if s := Secrets(hy2); !has(s, hy2.Password) || hy2.Hy2.ObfsPassword == "" || !has(s, hy2.Hy2.ObfsPassword) {
		t.Errorf("Secrets(hysteria2) без пароля или пароля обфускации: %d значений", len(s))
	}
	ss := rtCapLink(t, "ss_plugin")
	ss.PluginOpts = map[string]any{"password": "plugin-secret-1", "host": "cdn.example", "psk": "plugin-psk-2"}
	if s := Secrets(ss); !has(s, "plugin-secret-1") || !has(s, "plugin-psk-2") || has(s, "cdn.example") {
		t.Errorf("Secrets(ss) параметры плагина: %v", len(s))
	}

	// Текст диагностики: ни один секрет, токен и путь подписки не переживает маску.
	secrets := append(append(Secrets(vless), Secrets(trojan)...), "tiny")
	text := "tiny uuid " + vless.UUID + " shortId " + vless.Reality.ShortID + " пароль " + trojan.Password +
		" источник https://sub.example/api/sub/SecretPathToken9?token=abcdef123 (ответ 500), password=hunter22secret"
	got := MaskText(text, secrets)
	for _, leak := range []string{vless.UUID, trojan.Password, "SecretPathToken9", "abcdef123", "hunter22secret", "/api/sub/"} {
		if strings.Contains(got, leak) {
			t.Errorf("MaskText оставил секрет %q: %s", MaskSecret(leak), got)
		}
	}
	if !strings.Contains(got, "https://sub.example/…/Secr…") || !strings.Contains(got, "(ответ 500)") {
		t.Errorf("MaskText повредил адрес или окружающий текст: %s", got)
	}
	if !strings.Contains(got, "tiny") {
		t.Errorf("MaskText заменил секрет короче шести символов: %s", got)
	}

	// Учётные данные в base64 (блок vmess, userinfo ss SIP002, ss целиком) и пароль в
	// percent-кодировании: ни закодированной, ни раскодированной формы в выходе.
	vmessLink := rtFirstLink(t, filepath.Join(routertest.LinksDir(t), "vmess_ws_tls.txt"))
	sipLink := rtFirstLink(t, filepath.Join(routertest.LinksDir(t), "ss_sip002.txt"))
	legacyLink := rtFirstLink(t, filepath.Join(routertest.LinksDir(t), "ss_legacy.txt"))
	plainLink := rtFirstLink(t, filepath.Join(routertest.LinksDir(t), "ss_plain.txt"))
	vmess, sip, legacy, plain := rtCapLink(t, "vmess_ws_tls"), rtCapLink(t, "ss_sip002"), rtCapLink(t, "ss_legacy"), rtCapLink(t, "ss_plain")
	const escaped = "p@ss/word:42"
	escapedLink := "trojan://" + url.QueryEscape(escaped) + "@node3.example:443#t"
	text = strings.Join([]string{vmessLink, sipLink, legacyLink, plainLink, escapedLink}, "\n")
	secrets = append(append(append(Secrets(vmess), Secrets(sip)...), append(Secrets(legacy), Secrets(plain)...)...), escaped)
	got = MaskText(text, secrets)
	sipUser, _, _ := strings.Cut(strings.TrimPrefix(sipLink, "ss://"), "@")
	leaks := append([]string{
		strings.TrimPrefix(vmessLink, "vmess://"), sipUser,
		strings.TrimPrefix(strings.SplitN(legacyLink, "#", 2)[0], "ss://"), url.QueryEscape(escaped),
	}, secrets...)
	for _, leak := range leaks {
		if len(leak) >= minMaskedSecret && strings.Contains(got, leak) {
			t.Errorf("MaskText оставил закодированный секрет %q…: %s", leak[:4], got)
		}
	}
	for _, keep := range []string{"vmess://", "@node4.example:8388", "@node3.example:443", "ss://chacha20-ietf-poly1305:"} {
		if !strings.Contains(got, keep) {
			t.Errorf("MaskText повредил ссылку (нет %q): %s", keep, got)
		}
	}

	// Частные сети RFC 1918, loopback и link-local в диагностике ответа Mihomo
	// (например route-exclude-address) сохраняются читаемыми, а секреты и
	// учётные данные при публичных IP маскируются.
	diagYAML := strings.Join([]string{
		"route-exclude-address:",
		"  - 10.0.0.0/8",
		"  - 172.16.0.0/12",
		"  - 192.168.0.0/16",
		"  - 192.168.1.0/24",
		"  - 127.0.0.0/8",
		"  - 169.254.0.0/16",
		"  - ::1/128",
		"  - fe80::/10",
		"mihomo_secret: SuperControllerKey99",
		"obfs-password: ObfsSecretValue88",
		"auth-str: HyAuthSecret77",
		"secret-key: WgSecretKey66",
		"shortIds: [\"a1b2c3d4\"]",
		`{"id": "12345678-1234-1234-1234-123456789abc", "server": "203.0.113.5"}`,
		"proxy: socks5://admin:PubPass55@203.0.113.5:1080",
	}, "\n")
	maskedDiag := MaskText(diagYAML, nil)
	for _, keep := range []string{
		"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "192.168.1.0/24",
		"127.0.0.0/8", "169.254.0.0/16", "::1/128", "fe80::/10",
	} {
		if !strings.Contains(maskedDiag, keep) {
			t.Errorf("MaskText замаскировал частную подсеть %q: %s", keep, maskedDiag)
		}
	}
	for _, leak := range []string{
		"SuperControllerKey99", "ObfsSecretValue88", "HyAuthSecret77",
		"WgSecretKey66", "a1b2c3d4", "12345678-1234-1234-1234-123456789abc",
		"PubPass55",
	} {
		if strings.Contains(maskedDiag, leak) {
			t.Errorf("MaskText оставил секрет %q: %s", MaskSecret(leak), maskedDiag)
		}
	}

	// AWG2-02 / AWG2-03: сквозное маскирование vpn://, awg://, wireguard://,
	// anytls://, ssd://, auth_data (строка и объект), api_key, header-protection-key
	// и echServerKeys в nodes.MaskText, nodes.Secrets, Fragment и utils.RedactSensitiveText.
	const (
		vpnBody   = "eJzT0yMAAGTvBe8SuperSecretVPNPayloadXYZ"
		awgPriv   = "AwgPrivateSecretKeyValue1234567890abcdef="
		wgPriv    = "WgPrivateSecretKeyValue1234567890abcdefg="
		anyPass   = "AnyTLSSecretPass9988"
		ssdBody   = "eyJhaXJwb3J0IjoiU2VjcmV0U1NEUGF5bG9hZCJ9"
		authStr   = "AuthDataStringSecret7766"
		authObj   = "AuthDataObjectSecret5544"
		apiKeySec = "CloudApiKeySecret3322"
		hpkSec    = "HeaderProtectionKeySecretValue1234567890="
		echSrvKey = "ECHServerPrivateKeySecretValue1234567890="
	)
	awgNode := Node{
		Protocol: "wireguard", Host: "node13.example", Port: 51820,
		WG: &WireGuard{
			PrivateKey:    awgPriv,
			PeerPublicKey: "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=",
			AWG:           map[string]any{"header-protection-key": hpkSec},
		},
	}
	if s := Secrets(awgNode); !has(s, awgPriv) || !has(s, hpkSec) {
		t.Errorf("Secrets(awgNode) не содержит PrivateKey или header-protection-key: %d значений", len(s))
	}

	sensitiveBlock := strings.Join([]string{
		"vpn://" + vpnBody,
		"awg://" + awgPriv + "@node13.example:51820?header_protection_key=" + hpkSec + "#a",
		"wireguard://" + wgPriv + "@node10.example:51820#w",
		"anytls://" + anyPass + "@node4.example:443?sni=cdn.example#any",
		"ssd://" + ssdBody,
		`{"auth_data": "` + authStr + `", "api_key": "` + apiKeySec + `"}`,
		`{"auth_data": {"token": "` + authObj + `"}, "header-protection-key": "` + hpkSec + `", "echServerKeys": "` + echSrvKey + `"}`,
		`{"client_priv_key": "` + awgPriv + `", "psk_key": "` + wgPriv + `", "client_uuid": "33333333-3333-4333-8333-333333333333"}`,
	}, "\n")
	extraSec := []string{authObj}
	maskedNodes := MaskText(sensitiveBlock, extraSec)
	redactedUtils := utils.RedactSensitiveText(sensitiveBlock)
	allNewLeaks := []string{
		vpnBody, vpnBody[:8], awgPriv, wgPriv, anyPass, ssdBody, ssdBody[:8],
		authStr, apiKeySec, hpkSec, echSrvKey, "33333333-3333-4333-8333-333333333333",
	}
	for _, leak := range allNewLeaks {
		if strings.Contains(maskedNodes, leak) {
			t.Errorf("MaskText оставил секрет %q…", leak[:min(4, len(leak))])
		}
		if strings.Contains(redactedUtils, leak) {
			t.Errorf("RedactSensitiveText оставил секрет %q…", leak[:min(4, len(leak))])
		}
	}
	if strings.Contains(maskedNodes, authObj) {
		t.Errorf("MaskText оставил auth_data.token")
	}
	if strings.Contains(redactedUtils, authObj) {
		t.Errorf("RedactSensitiveText оставил auth_data.token")
	}
	// Fragment в Recognize для битой/отвергнутой ssd://, vpn:// и awg:// со '/' в ключе не раскрывает секреты.
	const slashAwgKey = "ZxCvBn/AsDfGh+JkLqWeRtYuIoP1234567890zxcvbN="
	const multiAtPass = "Tr0j@n/Sl4shSecretPass"
	recMask := Recognize(Input{Text: strings.Join([]string{
		"ssd://" + ssdBody,
		"vpn://" + vpnBody,
		"awg://" + slashAwgKey + "@node13.example:51820?publickey=bad",
		"wireguard://" + slashAwgKey,
		"trojan://" + multiAtPass + "@node2.example:443?security=bad",
	}, "\n") + "\n"})
	for _, e := range recMask.Errors {
		for _, leak := range []string{ssdBody[:8], vpnBody[:8], "ZxCvBn", "AsDfGh", "Tr0j", "Sl4shSecret"} {
			if strings.Contains(e.Fragment, leak) {
				t.Errorf("Fragment строки %d раскрыл секрет: %q", e.Line, e.Fragment)
			}
		}
	}
	redactedSlash := utils.RedactSensitiveText("awg://" + slashAwgKey + "\ntrojan://" + multiAtPass + "@node2.example:443\n")
	for _, leak := range []string{"ZxCvBn", "AsDfGh", "Tr0j", "Sl4shSecret"} {
		if strings.Contains(redactedSlash, leak) {
			t.Errorf("RedactSensitiveText оставил часть ключа/пароля со '/' или '@': %q", leak[:4])
		}
	}

	// Неэкранированные '#'/'?' в пароле перед '@', битый trojan без '@', многострочный
	// перенесённый vpn:// и экранированный JSON (\"id\", \"secretKey\", \"pass\", \"auth_data\").
	const (
		dotHashPass = "Secret.Pass1#TailOne"
		qMarkPass   = "SecretPass2?TailTwo"
		noAtPass    = "BareTrojan.SecretPass3"
		wrapLine2   = "SecondLineSecretVPNPayload9876543210abcdef"
		escWGSec    = "EscapedXrayWGSecretKey1234567890abcdefg="
		escAuthTok  = "EscapedAuthDataToken9911"
		escSocksPw  = "EscapedSocksPass8822"
		escIDUUID   = "44444444-4444-4444-8444-444444444444"
	)
	edgeInput := strings.Join([]string{
		"trojan://" + dotHashPass + "@node2.example:443",
		"anytls://" + qMarkPass + "@node4.example:443",
		"trojan://" + noAtPass,
		"vpn://" + vpnBody + "   \t\n" + wrapLine2,
		`{"last_config":"{\"id\":\"` + escIDUUID + `\",\"secretKey\":\"` + escWGSec + `\",\"pass\":\"` + escSocksPw + `\\\\\",\"auth_data\":{\"token\":\"` + escAuthTok + `\\\\\"},\"host\":\"node1.example\"}"}`,
		`{"password":"RealLongSecretValue11[REDACTED]","token":"RealLongSecretValue22…"}`,
	}, "\n")
	recEdge := Recognize(Input{Text: strings.Join([]string{
		"trojan://" + dotHashPass + "@node2.example:443",
		"anytls://" + qMarkPass + "@node4.example:443",
		"trojan://" + noAtPass,
	}, "\n") + "\n"})
	for _, e := range recEdge.Errors {
		for _, leak := range []string{"Secret.Pass1", "TailOne", "SecretPass2", "TailTwo", "BareTrojan", "SecretPass3"} {
			if strings.Contains(e.Fragment, leak) {
				t.Errorf("Fragment строки %d раскрыл пароль с '#'/'?' или без '@': %q", e.Line, e.Fragment)
			}
		}
	}
	maskedEdge := MaskText(edgeInput, nil)
	redactedEdge := utils.RedactSensitiveText(edgeInput)
	for _, leak := range []string{
		"Secret.Pass1", "TailOne", "SecretPass2", "TailTwo", "BareTrojan", "SecretPass3",
		wrapLine2[:10], escWGSec, escAuthTok, escSocksPw, escIDUUID,
		"RealLongSecretValue11", "RealLongSecretValue22",
	} {
		if strings.Contains(maskedEdge, leak) {
			t.Errorf("MaskText оставил краевой секрет %q…", leak[:min(6, len(leak))])
		}
		if strings.Contains(redactedEdge, leak) {
			t.Errorf("RedactSensitiveText оставил краевой секрет %q…", leak[:min(6, len(leak))])
		}
	}
	if !strings.Contains(redactedEdge, `\"host\":\"node1.example\"`) {
		t.Errorf("RedactSensitiveText повредил соседнее поле после '\\\\\"': %s", redactedEdge)
	}

	// Несколько неэкранированных пар на одной строке после ?token=, flow-map и усечённые незакрытые кавычки.
	multiAndTrunc := strings.Join([]string{
		"GET https://sub.example/api?token=UrlTokSecret33&v=1 password=AfterUrlPassword44",
		"password: *REDACTED*PrefixedUnquotedSecret55",
		"{auth: *REDACTED*, private_key: FlowMapPrivSecret66}",
		`{"last_config":"{\"password\":\"TruncatedEscapedSecret77"}`,
		`"password":"TruncatedEofSecret88`,
	}, "\n")
	redactedMulti := utils.RedactSensitiveText(multiAndTrunc)
	for _, leak := range []string{
		"UrlTokSecret33", "AfterUrlPassword44", "PrefixedUnquotedSecret55",
		"FlowMapPrivSecret66", "TruncatedEscapedSecret77", "TruncatedEofSecret88",
	} {
		if strings.Contains(redactedMulti, leak) {
			t.Errorf("RedactSensitiveText оставил секрет %q…: %s", leak[:8], redactedMulti)
		}
	}
	if !strings.Contains(redactedMulti, "&v=1") {
		t.Errorf("RedactSensitiveText затёр безопасный хвост URL '&v=1': %s", redactedMulti)
	}

	// Многострочные и усечённые массивы shortIds/echServerKeys, двойное JSON-экранирование,
	// auth_payload, anytls/hy2 без '@', перенесённый vpn:// с закрывающей пунктуацией
	// и регистронезависимый HeaderProtectionKey в Secrets(n).
	const (
		mlShort1     = "MultiShortIdSecret01"
		mlEchKey1    = "MultiECHServerKeySecret02="
		truncEchKey  = "TruncatedECHArraySecret03="
		dblEscPass   = "DoubleEscapedPassSecret04"
		dblEscAuth   = "DoubleEscapedAuthObjSecret05"
		authPayVal   = "AuthPayloadSecret06"
		bareAnyPass  = "AnyTLS.NoAtSecret07"
		bareHy2Pass  = "Hy2.NoAtSecret08"
		punctVPNTail = "LastLineWrappedVPNTokenSecret09"
		mixedHPKSec  = "MixedCaseHeaderProtKeySecret10=="
	)
	mixedAWGNode := Node{
		Protocol: "wireguard", Host: "node13.example", Port: 51820,
		WG: &WireGuard{
			PrivateKey: awgPriv,
			AWG:        map[string]any{"HeaderProtectionKey": mixedHPKSec},
		},
	}
	if s := Secrets(mixedAWGNode); !has(s, mixedHPKSec) {
		t.Errorf("Secrets не извлёк HeaderProtectionKey в смешанном регистре")
	}
	deepRedactInput := strings.Join([]string{
		"\"shortIds\": [\n  \"" + mlShort1 + "\"\n]",
		"\"echServerKeys\": [\n  \"" + mlEchKey1 + "\"\n]",
		`"echServerKeys":["` + truncEchKey,
		`{"outer":"{\\\"password\\\":\\\"` + dblEscPass + `\\\",\\\"auth_data\\\":{\\\"k\\\":\\\"` + dblEscAuth + `\\\"},\\\"ok\\\":true}"}`,
		`{"auth_payload":"` + authPayVal + `"}`,
		"anytls://" + bareAnyPass,
		"hy2://" + bareHy2Pass,
		"{\"tok\":\"vpn://" + vpnBody + "\n" + punctVPNTail + "\"}",
	}, "\n")
	redactedDeep := utils.RedactSensitiveText(deepRedactInput)
	maskedDeep := MaskText(deepRedactInput, nil)
	for _, leak := range []string{
		mlShort1, mlEchKey1, truncEchKey, dblEscPass, dblEscAuth, authPayVal,
		bareAnyPass, bareHy2Pass, punctVPNTail[:10],
	} {
		if strings.Contains(redactedDeep, leak) {
			t.Errorf("RedactSensitiveText оставил секрет %q…", leak[:min(8, len(leak))])
		}
		if strings.Contains(maskedDeep, leak) {
			t.Errorf("MaskText оставил секрет %q…", leak[:min(8, len(leak))])
		}
	}
	if !strings.Contains(redactedDeep, `\"ok\":true`) {
		t.Errorf("RedactSensitiveText повредил соседнее поле в двойном экранировании: %s", redactedDeep)
	}
	if !strings.Contains(redactedDeep, `{"tok":"vpn://[REDACTED]"}`) {
		t.Errorf("RedactSensitiveText повредил закрывающую пунктуацию после wrapped vpn://: %s", redactedDeep)
	}

	// KRN2-02: редактирование rci_token (со спецсимволами ._~+/=-) и HTTP-заголовка
	// X-Ndma-Tkn в utils.RedactSensitiveText, utils.RedactSensitiveTextPreservePrivate и nodes.MaskText.
	const (
		rciTokVal = "Ab12._~+/=-SecretRciToken99"
		ndmaHdr   = "Ndma._~+/=-SecretHeader88"
	)
	rciInput := strings.Join([]string{
		`{"xkeen":{"rci_token":"` + rciTokVal + `","verify_downloads":"strict"}}`,
		`{"headers":{"X-Ndma-Tkn":["` + ndmaHdr + `"]},"authentication":["admin:SecretAuthPass77"]}`,
		"rci_token: " + rciTokVal,
		"X-Ndma-Tkn: " + ndmaHdr,
		"x-ndma-tkn=" + ndmaHdr + " lan=192.168.1.1",
	}, "\n")
	for name, out := range map[string]string{
		"RedactSensitiveText":                utils.RedactSensitiveText(rciInput),
		"RedactSensitiveTextPreservePrivate": utils.RedactSensitiveTextPreservePrivate(rciInput),
		"MaskText":                           MaskText(rciInput, nil),
	} {
		for _, leak := range []string{rciTokVal, "SecretRciToken99", ndmaHdr, "SecretHeader88", "SecretAuthPass77"} {
			if strings.Contains(out, leak) {
				t.Errorf("%s оставил секрет %q…: %s", name, leak[:min(8, len(leak))], out)
			}
		}
		if name != "RedactSensitiveText" && !strings.Contains(out, "192.168.1.1") {
			t.Errorf("%s затёр частный LAN-адрес 192.168.1.1: %s", name, out)
		}
	}
}
