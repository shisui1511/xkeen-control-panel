package nodes

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// yamlStringKeys — ключи Clash, значения которых всегда строки. Скаляр без
// кавычек, похожий на число (short-id: 12345678, пароль 0123), читается как
// текст в том виде, в каком записан: yaml.v3 превратил бы его в int, а «0123» —
// в восьмеричное число (RESEARCH, Pitfall 11).
var yamlStringKeys = map[string]bool{
	"name": true, "server": true, "uuid": true, "password": true, "username": true,
	"short-id": true, "public-key": true, "private-key": true, "pre-shared-key": true,
	"servername": true, "sni": true, "flow": true, "cipher": true, "encryption": true,
	"packet-encoding": true, "path": true, "host": true, "network": true, "type": true,
	"client-fingerprint": true, "fingerprint": true, "grpc-service-name": true,
	"obfs": true, "obfs-password": true, "plugin": true, "up": true, "down": true,
	"ports": true, "ip": true, "ipv6": true, "auth": true, "auth-str": true, "token": true,
	"mode": true, "method": true, "service-name": true,
	"h1": true, "h2": true, "h3": true, "h4": true,
	"i1": true, "i2": true, "i3": true, "i4": true, "i5": true,
	"j1": true, "j2": true, "j3": true,
	"header-protection-key": true, "header_protection_key": true,
	"content-padding-addition": true, "content_padding_addition": true, "cpa": true,
	"rekey-after-time": true, "rekey_after_time": true, "rekey": true,
	"rekey-timeout": true, "rekey_timeout": true,
	"reject-after-time": true, "reject_after_time": true,
	"keepalive-timeout": true, "keepalive_timeout": true,
	"max-handshake-attempts": true, "max_handshake_attempts": true,
	"congestion-controller": true, "query-server-name": true,
}

// maxYAMLDepth — предел вложенности при разворачивании дерева YAML.
const maxYAMLDepth = 64

var yamlLineRE = regexp.MustCompile(`line (\d+)`)

// yamlSourceError переводит ошибку yaml.v3 в yaml_error с номером строки.
func yamlSourceError(err error) *SourceError {
	if m := yamlLineRE.FindStringSubmatch(err.Error()); m != nil {
		e := NewError(CodeYAMLError, "line", m[1])
		e.Line, _ = strconv.Atoi(m[1])
		return e
	}
	return NewError(CodeYAMLError)
}

// yamlToAny разворачивает узел YAML в карты, списки и скаляры: якоря и
// merge-ключи раскрываются, вложенность любой глубины сохраняется.
func yamlToAny(n *yaml.Node, key string, depth int) (any, error) {
	if depth > maxYAMLDepth {
		return nil, fmt.Errorf("слишком глубокая вложенность")
	}
	switch n.Kind {
	case yaml.AliasNode:
		return yamlToAny(n.Alias, key, depth+1)
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return yamlToAny(n.Content[0], key, depth+1)
	case yaml.ScalarNode:
		return yamlScalarToAny(n, key)
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, c := range n.Content {
			v, err := yamlToAny(c, key, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.MappingNode:
		m := make(map[string]any, len(n.Content)/2)
		var merges []*yaml.Node
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			for k.Kind == yaml.AliasNode {
				k = k.Alias
			}
			if k.Kind != yaml.ScalarNode {
				continue
			}
			if k.ShortTag() == "!!merge" {
				merges = append(merges, v)
				continue
			}
			val, err := yamlToAny(v, k.Value, depth+1)
			if err != nil {
				return nil, err
			}
			m[k.Value] = val
		}
		// Merge-ключи: явные ключи сильнее, ранний источник сильнее позднего.
		for _, mv := range merges {
			for mv.Kind == yaml.AliasNode {
				mv = mv.Alias
			}
			srcs := []*yaml.Node{mv}
			if mv.Kind == yaml.SequenceNode {
				srcs = mv.Content
			}
			for _, s := range srcs {
				sub, err := yamlToAny(s, key, depth+1)
				if err != nil {
					return nil, err
				}
				sm, ok := sub.(map[string]any)
				if !ok {
					continue
				}
				for k, v := range sm {
					if _, exists := m[k]; !exists {
						m[k] = v
					}
				}
			}
		}
		return m, nil
	}
	return nil, nil
}

func yamlScalarToAny(n *yaml.Node, key string) (any, error) {
	tag := n.ShortTag()
	if tag == "!!null" {
		if yamlStringKeys[key] {
			return "", nil
		}
		return nil, nil
	}
	switch tag {
	case "!!int", "!!float":
		if yamlStringKeys[key] {
			return n.Value, nil
		}
	case "!!str", "!!timestamp", "!!binary":
		return n.Value, nil
	}
	var v any
	if err := n.Decode(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// clashItems находит список прокси: ключ proxies верхнего уровня либо сам
// документ-список.
func clashItems(doc *yaml.Node) ([]*yaml.Node, *SourceError) {
	root := doc
	for root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = root.Content[0]
	}
	for root.Kind == yaml.AliasNode {
		root = root.Alias
	}
	switch root.Kind {
	case yaml.SequenceNode:
		return root.Content, nil
	case yaml.MappingNode:
		for i := 0; i+1 < len(root.Content); i += 2 {
			if root.Content[i].Value != "proxies" {
				continue
			}
			v := root.Content[i+1]
			for v.Kind == yaml.AliasNode {
				v = v.Alias
			}
			if v.Kind == yaml.SequenceNode {
				return v.Content, nil
			}
			return nil, nil
		}
	}
	return nil, NewError(CodeUnrecognized)
}

// ParseClash разбирает Clash YAML (документ с ключом proxies или список
// прокси). Узел хранит оригинал в Raw: Mihomo получает его без изменений.
func ParseClash(data []byte) (ParseResult, error) {
	res := ParseResult{Format: "clash"}
	if len(bytes.TrimSpace(data)) == 0 {
		return res, NewError(CodeEmptyResponse)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return res, yamlSourceError(err)
	}
	// Полное декодирование отсекает алиас-бомбы и повторные ключи (T-145-04):
	// развёртка алиасов ниже безопасна только после этой проверки.
	var probe any
	if err := yaml.Unmarshal(data, &probe); err != nil {
		return res, yamlSourceError(err)
	}
	items, serr := clashItems(&doc)
	if serr != nil {
		return res, serr
	}
	if len(items) > maxNodes {
		return res, NewError(CodeTooLarge)
	}
	for i, it := range items {
		for it.Kind == yaml.AliasNode {
			it = it.Alias
		}
		if it.Kind != yaml.MappingNode {
			res.Skipped = append(res.Skipped, Skipped{Line: it.Line, Code: CodeUnrecognized,
				Params: map[string]string{"index": strconv.Itoa(i + 1)}})
			continue
		}
		v, err := yamlToAny(it, "", 0)
		if err != nil {
			return res, NewError(CodeYAMLError, "line", strconv.Itoa(it.Line))
		}
		raw, _ := v.(map[string]any)
		n, ignore, nerr := clashProxyNode(raw)
		if ignore {
			continue
		}
		if nerr != nil {
			res.Skipped = append(res.Skipped, skippedFrom(nerr, it.Line, strOf(raw["name"]), strOf(raw["type"])))
			res.SkippedSecrets = append(res.SkippedSecrets, credentialValues(raw)...)
			continue
		}
		res.Nodes = append(res.Nodes, n)
	}
	return res, nil
}

// clashProxyText — YAML одного прокси (ключи в порядке name, type, server, port,
// затем остальные по алфавиту): исходный текст узла для правки (D-13).
func clashProxyText(raw map[string]any) string {
	node, err := yamlMap(raw, clashHead)
	if err != nil {
		return ""
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(node); err != nil {
		return ""
	}
	_ = enc.Close()
	return strings.TrimRight(buf.String(), "\n")
}

// clashPassThrough — типы «прокси», которые не узлы (встроенные действия).
func clashPassThrough(typ string) bool {
	switch typ {
	case "direct", "reject", "reject-drop", "dns", "pass", "compatible":
		return true
	}
	return false
}

// clashProxyNode переводит прокси Clash в узел. ignore == true — запись не
// является узлом (встроенное действие), в Skipped её не заносят.
func clashProxyNode(raw map[string]any) (n Node, ignore bool, err *SourceError) {
	typ := strings.ToLower(strings.TrimSpace(strOf(raw["type"])))
	if typ == "" {
		return Node{}, false, NewError(CodeUnrecognized)
	}
	if clashPassThrough(typ) {
		return Node{}, true, nil
	}
	host, port := strOf(raw["server"]), intOf(raw["port"])
	if peers := listOf(raw["peers"]); typ == "wireguard" && (host == "" || port == 0) && len(peers) > 0 {
		if p := mapOf(peers[0]); p != nil {
			host, port = strOf(p["server"]), intOf(p["port"])
		}
	}
	if host == "" || port < 1 || port > 65535 {
		return Node{}, false, NewError(CodeUnrecognized, "type", fragmentOf(typ))
	}
	n = Node{
		Name:   strOf(raw["name"]),
		Host:   host,
		Port:   port,
		Origin: OriginClash,
		Raw:    raw,
		Format: "yaml",
	}
	if n.Name == "" {
		n.Name = defaultName(host, port)
	}
	udp := func() {
		if p := boolPtrOf(raw["udp"]); p != nil {
			n.UDP = p
			return
		}
		// Mihomo без udp не ретранслирует UDP: отсутствие ключа — false.
		f := false
		n.UDP = &f
	}
	switch typ {
	case "vless":
		n.Protocol = "vless"
		n.UUID = strOf(raw["uuid"])
		n.Flow = strOf(raw["flow"])
		n.Encryption = strOf(raw["encryption"])
		n.PacketEncoding = strOf(raw["packet-encoding"])
		udp()
		clashStreamIR(&n, raw, false)
		if isLegacyXTLSFlow(n.Flow) {
			if n.TLS == nil {
				n.TLS = &TLS{}
			}
			n.TLS.LegacyXTLS = true
		}
	case "vmess":
		n.Protocol = "vmess"
		n.UUID = strOf(raw["uuid"])
		n.AlterID = intOf(raw["alterId"])
		if n.AlterID == 0 {
			n.AlterID = intOf(raw["alter-id"])
		}
		n.Security = strOf(raw["cipher"])
		n.PacketEncoding = strOf(raw["packet-encoding"])
		udp()
		clashStreamIR(&n, raw, false)
	case "trojan":
		n.Protocol = "trojan"
		n.Password = strOf(raw["password"])
		udp()
		clashStreamIR(&n, raw, true)
	case "ss":
		n.Protocol = "shadowsocks"
		n.Method = strOf(raw["cipher"])
		n.Password = strOf(raw["password"])
		n.Plugin = strOf(raw["plugin"])
		if opts := mapOf(raw["plugin-opts"]); len(opts) > 0 {
			n.PluginOpts = deepCopyMap(opts)
		}
		udp()
	case "socks5", "http":
		n.Protocol = normProtocol(typ)
		n.UUID = strOf(raw["username"])
		n.Password = strOf(raw["password"])
		if typ == "socks5" {
			udp()
		}
		if on, _ := boolOf(raw["tls"]); on {
			n.TLS = &TLS{
				Enabled:  true,
				SNI:      pickStr(raw, "sni", "servername"),
				Insecure: truthyOf(raw["skip-cert-verify"]),
			}
			if fp := strOf(raw["fingerprint"]); fp != "" {
				n.TLS.PinSHA256 = []string{fp}
			}
			applyClashECH(n.TLS, raw)
		}
	case "hysteria2":
		n.Protocol = "hysteria2"
		n.Password = pickStr(raw, "password", "auth")
		n.Hy2 = &Hysteria2{
			Obfs:         strOf(raw["obfs"]),
			ObfsPassword: strOf(raw["obfs-password"]),
			Up:           strOf(raw["up"]),
			Down:         strOf(raw["down"]),
			Ports:        strOf(raw["ports"]),
		}
		n.TLS = clashPlainTLS2IR(raw)
	case "tuic":
		n.Protocol = "tuic"
		n.UUID = strOf(raw["uuid"])
		n.Password = strOf(raw["password"])
		n.TUIC = &TUIC{
			CongestionControl: strOf(raw["congestion-controller"]),
			UDPRelayMode:      strOf(raw["udp-relay-mode"]),
			ReduceRTT:         truthyOf(raw["reduce-rtt"]),
		}
		n.TLS = clashPlainTLS2IR(raw)
	case "anytls":
		n.Protocol = "anytls"
		n.Password = strOf(raw["password"])
		udp()
		n.TLS = clashPlainTLS2IR(raw)
		n.TLS.Fingerprint = strOf(raw["client-fingerprint"])
		check := intOf(raw["idle-session-check-interval"])
		timeout := intOf(raw["idle-session-timeout"])
		minIdle := intOf(raw["min-idle-session"])
		if check > 0 || timeout > 0 || minIdle > 0 {
			n.AnyTLS = &AnyTLSOpts{
				IdleSessionCheckInterval: check,
				IdleSessionTimeout:       timeout,
				MinIdleSession:           minIdle,
			}
		}
	case "wireguard":
		n.Protocol = "wireguard"
		var wgErr *SourceError
		n.WG, wgErr = clashWireGuardIR(raw)
		if wgErr != nil {
			return Node{}, false, wgErr
		}
		udp()
	default:
		// Тип, которого модель не знает (ssh, mieru, snell, hysteria, masque, shadowtls…),
		// проходит насквозь: протокол — сам type, адрес и порт из Raw.
		n.Protocol = typ
	}
	if sub := clashSubTLS(raw); sub != "" {
		if n.TLS == nil {
			n.TLS = &TLS{}
		}
		n.TLS.SubTLS = sub
	}
	n.Text = clashProxyText(raw)
	// Ссылка на чужой прокси (dialer-proxy) висит в файле провайдера без цели: узел
	// работает без цепочки (уровень B), факт — в Notes, как у Xray. Метка и
	// интерфейс из чужого ответа перебили бы маршрутизацию XKeen (петля TPROXY).
	if removeClashChain(raw) {
		n.Notes = append(n.Notes, CodeNoteChainRemoved)
	}
	return n, false, nil
}

// removeClashChain удаляет из родного прокси Clash цепочку (dialer-proxy) и
// привязку маршрутизации (routing-mark, interface-name); true — убрана цепочка.
// Исходный текст узла (Text) снимается до удаления и остаётся прежним.
func removeClashChain(raw map[string]any) bool {
	_, chained := raw["dialer-proxy"]
	delete(raw, "dialer-proxy")
	delete(raw, "routing-mark")
	delete(raw, "interface-name")
	return chained
}

func truthyOf(v any) bool {
	b, _ := boolOf(v)
	return b
}

// clashPlainTLS2IR — TLS протоколов, у которых он всегда включён (hysteria2, tuic, anytls).
func clashPlainTLS2IR(raw map[string]any) *TLS {
	t := &TLS{
		Enabled:  true,
		SNI:      pickStr(raw, "sni", "servername"),
		ALPN:     strListOf(raw["alpn"]),
		Insecure: truthyOf(raw["skip-cert-verify"]),
	}
	if fp := strOf(raw["fingerprint"]); fp != "" {
		t.PinSHA256 = []string{fp}
	}
	applyClashECH(t, raw)
	return t
}

// applyClashECH переносит блок ech-opts прокси Clash в поля TLS.ECH*.
func applyClashECH(t *TLS, raw map[string]any) {
	if t == nil {
		return
	}
	ech := mapOf(raw["ech-opts"])
	if len(ech) == 0 {
		return
	}
	cfg := strings.TrimSpace(strOf(ech["config"]))
	qsn := strings.TrimSpace(strOf(ech["query-server-name"]))
	if truthyOf(ech["enable"]) || cfg != "" || qsn != "" {
		t.ECHEnabled = true
		t.ECHConfig = cfg
		t.ECHQueryServerName = qsn
	}
}

// clashSubTLS определяет вложенную TLS-обёртку Mihomo, которую Xray не выражает.
func clashSubTLS(raw map[string]any) string {
	switch {
	case len(mapOf(raw["shadow-tls-opts"])) > 0:
		return "shadowtls"
	case len(mapOf(raw["restls-opts"])) > 0:
		return "restls"
	case len(mapOf(raw["jls-opts"])) > 0:
		return "jls"
	case len(mapOf(raw["tlsmirror-opts"])) > 0:
		return "tlsmirror"
	}
	return ""
}

func clashWireGuardIR(raw map[string]any) (*WireGuard, *SourceError) {
	src := raw
	if peers := listOf(raw["peers"]); len(peers) > 0 {
		if p := mapOf(peers[0]); p != nil {
			src = p
		}
	}
	wg := &WireGuard{
		PrivateKey:              normWGKeyStdBase64(strOf(raw["private-key"])),
		PeerPublicKey:           normWGKeyStdBase64(pickStr(src, "public-key")),
		PreSharedKey:            normWGKeyStdBase64(pickStr(src, "pre-shared-key")),
		DNS:                     strListOf(raw["dns"]),
		MTU:                     intOf(raw["mtu"]),
		AllowedIPs:              strListOf(src["allowed-ips"]),
		RemoteDNSResolve:        truthyOf(raw["remote-dns-resolve"]),
		RefreshServerIPInterval: intOf(raw["refresh-server-ip-interval"]),
	}
	if rawKA := pickAny(src, "persistent-keepalive", "keepalive"); rawKA != nil {
		if ka, ok := parseWGKeepAlive(rawKA); ok && ka > 0 {
			wg.KeepAlive = ka
		}
	}
	if wg.KeepAlive == 0 {
		if rawKA := pickAny(raw, "persistent-keepalive", "keepalive"); rawKA != nil {
			if ka, ok := parseWGKeepAlive(rawKA); ok && ka > 0 {
				wg.KeepAlive = ka
			}
		}
	}
	if wg.PeerPublicKey == "" {
		wg.PeerPublicKey = normWGKeyStdBase64(strOf(raw["public-key"]))
	}
	if stack := mapOf(raw["ip-stack"]); stack != nil {
		wg.IPStack = strOf(stack["mode"])
		wg.CongestionController = strOf(stack["congestion-controller"])
	} else if s := strOf(raw["ip-stack"]); s != "" {
		wg.IPStack = s
	}
	if wg.CongestionController == "" {
		wg.CongestionController = strOf(raw["congestion-controller"])
	}
	for _, k := range []string{"ip", "ipv6"} {
		if a := strOf(raw[k]); a != "" {
			wg.Address = append(wg.Address, a)
		}
	}
	for _, v := range listOf(src["reserved"]) {
		wg.Reserved = append(wg.Reserved, intOf(v))
	}
	if opt := mapOf(raw["amnezia-wg-option"]); len(opt) > 0 {
		if conflict := ValidateAWGConflict(opt, ""); conflict != nil {
			return nil, conflict
		}
		wg.AWG = deepCopyMap(opt)
		wg.AWGVersion = awgVersionOf(wg.AWG)
	}
	return wg, nil
}

// awgVersionOf определяет версию AmneziaWG по ключам карты опций в соответствии
// со схемой MetaCubeX/mihomo v1.19.35 (явная версия → v3-поля → 2.0 → 1.5 → 1.0).
// Ключи сравниваются в нормализованном виде (без учёта регистра, '-' и '_').
func awgVersionOf(opt map[string]any) string {
	norm := make(map[string]any, len(opt))
	for k, v := range opt {
		nk := normAWGKey(k)
		if _, exists := norm[nk]; !exists || v != nil {
			norm[nk] = v
		}
	}
	if v := strings.TrimSpace(strOf(norm["version"])); v != "" {
		return v
	}
	if v := strings.TrimSpace(strOf(norm["protocolversion"])); v != "" {
		return v
	}
	hasNonEmpty := func(keys ...string) bool {
		for _, k := range keys {
			v, ok := norm[k]
			if !ok || v == nil {
				continue
			}
			if _, isBool := v.(bool); isBool {
				return true
			}
			if strings.TrimSpace(strOf(v)) != "" {
				return true
			}
		}
		return false
	}
	hasHRange := func() bool {
		for _, k := range []string{"h1", "h2", "h3", "h4"} {
			if isAWGHRange(strOf(norm[k])) {
				return true
			}
		}
		return false
	}
	switch {
	case hasNonEmpty("headerprotectionkey", "contentpaddingaddition", "cpa",
		"randomtrailers", "disablecookies", "rekeyaftertime", "rekey", "rekeytimeout",
		"rejectaftertime", "keepalivetimeout", "maxhandshakeattempts"):
		return "3.1"
	case hasNonEmpty("s3", "s4") || hasHRange():
		return "2.0"
	case hasNonEmpty("i1", "i2", "i3", "i4", "i5", "j1", "j2", "j3") ||
		(norm["itime"] != nil && intOf(norm["itime"]) != 0):
		return "1.5"
	case hasNonEmpty("jc", "jmin", "jmax", "s1", "s2", "h1", "h2", "h3", "h4", "itime"):
		return "1.0"
	}
	return ""
}

// clashStreamIR переносит транспорт, TLS и Reality прокси vless/vmess/trojan в узел.
func clashStreamIR(n *Node, raw map[string]any, trojan bool) {
	t := &n.Transport
	network := strings.ToLower(strOf(raw["network"]))
	switch network {
	case "", "tcp":
		t.Network = "tcp"
	case "http":
		// network: http у Clash — TCP с заголовком HTTP (http-opts).
		t.Network = "tcp"
		t.HeaderType = "http"
		if o := mapOf(raw["http-opts"]); o != nil {
			t.Path = firstStr(o["path"])
			host, rest := headersOf(o["headers"])
			t.Host, t.Headers = host, rest
		}
	case "ws":
		t.Network = "ws"
		if o := mapOf(raw["ws-opts"]); o != nil {
			t.Path = strOf(o["path"])
			host, rest := headersOf(o["headers"])
			t.Host, t.Headers = host, rest
			if truthyOf(o["v2ray-http-upgrade"]) {
				t.Network = "httpupgrade"
			}
		}
	case "grpc":
		t.Network = "grpc"
		if o := mapOf(raw["grpc-opts"]); o != nil {
			t.ServiceName = strOf(o["grpc-service-name"])
		}
	case "h2":
		t.Network = "h2"
		if o := mapOf(raw["h2-opts"]); o != nil {
			t.Path = strOf(o["path"])
			t.Host = firstStr(o["host"])
		}
	case "xhttp":
		t.Network = "xhttp"
		if o := mapOf(raw["xhttp-opts"]); o != nil {
			clashXHTTPIR(t, o)
		}
	default:
		t.Network = network
	}

	reality := mapOf(raw["reality-opts"])
	tlsOn, tlsSet := boolOf(raw["tls"])
	if trojan && !tlsSet {
		tlsOn = true
	}
	if reality != nil && len(reality) == 0 && !tlsOn {
		// Пустой reality-opts: {} при выключенном TLS не активирует ни TLS, ни Reality.
		reality = nil
	}
	if !tlsOn && reality == nil {
		return
	}
	tls := &TLS{
		Enabled:     true,
		SNI:         pickStr(raw, "servername", "sni"),
		ALPN:        strListOf(raw["alpn"]),
		Fingerprint: strOf(raw["client-fingerprint"]),
		Insecure:    truthyOf(raw["skip-cert-verify"]),
	}
	if fp := strOf(raw["fingerprint"]); fp != "" {
		tls.PinSHA256 = []string{fp}
	}
	applyClashECH(tls, raw)
	n.TLS = tls
	if reality != nil {
		n.Reality = &Reality{
			PublicKey: strings.TrimSpace(strOf(reality["public-key"])),
			ShortID:   strOf(reality["short-id"]),
		}
	}
}

// clashXHTTPIR переносит xhttp-opts в транспорт: известные поля — в Path, Host,
// Mode, Headers; остальные (в том числе вложенные reuse-settings) — в XHTTP.
func clashXHTTPIR(t *Transport, opts map[string]any) {
	for k, v := range opts {
		switch k {
		case "path":
			t.Path = strOf(v)
		case "host":
			t.Host = strOf(v)
		case "mode":
			t.Mode = strOf(v)
		case "headers":
			host, rest := headersOf(v)
			if t.Host == "" {
				t.Host = host
			}
			t.Headers = rest
		default:
			if t.XHTTP == nil {
				t.XHTTP = map[string]any{}
			}
			t.XHTTP[k] = deepCopy(v)
		}
	}
}
