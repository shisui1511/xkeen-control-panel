package nodes

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"math"
	"net"
	"strconv"
	"strings"
)

// xrayMark — метка исходящих пакетов, обязательная для XKeen (D-09).
const xrayMark = 255

// EmitXray строит outbound Xray из узла (без тега и метки) для актуальной
// версии ядра (CapsLatest). Всё, что Xray не выражает, возвращается как
// *SourceError с кодом причины: узел не исчезает молча.
func EmitXray(n Node) (map[string]any, error) {
	return EmitXrayWithCaps(n, CapsLatest())
}

// EmitXrayWithCaps строит outbound Xray с учётом версионных возможностей ядра
// (в том числе формат маскировки mKCP finalmask и плоский формат settings).
func EmitXrayWithCaps(n Node, c Caps) (map[string]any, error) {
	proto := normProtocol(n.Protocol)
	switch proto {
	case "tuic":
		return nil, NewError(CodeTUICXray)
	case "anytls":
		return nil, NewError(CodeAnyTLSXray)
	case "ssr", "shadowsocksr":
		return nil, NewError(CodeSSRRemoved, "scheme", "ssr")
	case "hysteria2":
		return xrayHysteria2Outbound(n, c)
	}
	settings, err := emitXrayProxySettings(proto, n, c.XrayFlatOutbound.OK)
	if err != nil {
		return nil, err
	}
	if n.TLS != nil && n.TLS.LegacyXTLS {
		return nil, NewError(CodeXrayRemovedXTLS)
	}
	if n.TLS != nil && n.TLS.SubTLS != "" {
		return nil, NewError(CodeUnsupportedType, "type", n.TLS.SubTLS)
	}
	ob := map[string]any{"protocol": proto, "settings": settings}
	if proto == "wireguard" {
		return ob, nil
	}
	ss, err := xrayStream(n, c)
	if err != nil {
		return nil, err
	}
	if ss != nil {
		ob["streamSettings"] = ss
	}
	return ob, nil
}

func emitXrayProxySettings(proto string, n Node, flat bool) (map[string]any, error) {
	switch proto {
	case "vless":
		return emitXrayVLESSSettings(n, flat)
	case "vmess":
		return emitXrayVMessSettings(n, flat), nil
	case "trojan":
		return emitXrayTrojanSettings(n, flat), nil
	case "shadowsocks":
		return emitXrayShadowsocksSettings(n, flat)
	case "socks", "http":
		return emitXraySocksHTTPSettings(n, flat), nil
	case "wireguard":
		return wireguardSettings(n)
	default:
		return nil, NewError(CodeUnsupportedType, "type", n.Protocol)
	}
}

func emitXrayVLESSSettings(n Node, flat bool) (map[string]any, error) {
	if isLegacyXTLSFlow(n.Flow) {
		return nil, NewError(CodeXrayRemovedXTLS)
	}
	if flat {
		s := map[string]any{
			"address":    n.Host,
			"port":       n.Port,
			"id":         n.UUID,
			"encryption": orDefault(n.Encryption, "none"),
		}
		if n.Flow != "" {
			s["flow"] = n.Flow
		}
		return s, nil
	}
	user := map[string]any{"id": n.UUID, "encryption": orDefault(n.Encryption, "none")}
	if n.Flow != "" {
		user["flow"] = n.Flow
	}
	return vnextSettings(n, user), nil
}

func emitXrayVMessSettings(n Node, flat bool) map[string]any {
	if flat {
		return map[string]any{
			"address":  n.Host,
			"port":     n.Port,
			"id":       n.UUID,
			"security": orDefault(n.Security, "auto"),
		}
	}
	return vnextSettings(n, map[string]any{
		"id":       n.UUID,
		"alterId":  n.AlterID,
		"security": orDefault(n.Security, "auto"),
	})
}

func emitXrayTrojanSettings(n Node, flat bool) map[string]any {
	if flat {
		return map[string]any{
			"address":  n.Host,
			"port":     n.Port,
			"password": n.Password,
		}
	}
	return serversSettings(n, map[string]any{"password": n.Password})
}

func emitXrayShadowsocksSettings(n Node, flat bool) (map[string]any, error) {
	if !isXrayAllowedSSCipher(n.Method) {
		return nil, NewError(CodeSSCipherRemoved, "type", n.Method)
	}
	if n.Plugin != "" {
		return nil, NewError(CodeSSPluginXray, "plugin", n.Plugin)
	}
	if flat {
		return map[string]any{
			"address":  n.Host,
			"port":     n.Port,
			"method":   n.Method,
			"password": n.Password,
		}, nil
	}
	return serversSettings(n, map[string]any{"method": n.Method, "password": n.Password}), nil
}

func emitXraySocksHTTPSettings(n Node, flat bool) map[string]any {
	if flat {
		s := map[string]any{
			"address": n.Host,
			"port":    n.Port,
		}
		if n.UUID != "" {
			s["user"] = n.UUID
		}
		if n.Password != "" {
			s["pass"] = n.Password
		}
		return s
	}
	extra := map[string]any{}
	if n.UUID != "" || n.Password != "" {
		extra["users"] = []any{map[string]any{"user": n.UUID, "pass": n.Password}}
	}
	return serversSettings(n, extra)
}

func vnextSettings(n Node, user map[string]any) map[string]any {
	return map[string]any{"vnext": []any{map[string]any{
		"address": n.Host,
		"port":    n.Port,
		"users":   []any{user},
	}}}
}

func serversSettings(n Node, server map[string]any) map[string]any {
	server["address"] = n.Host
	server["port"] = n.Port
	return map[string]any{"servers": []any{server}}
}

// wireguardSettings строит settings outbound wireguard; AWG Xray не выражает.
func wireguardSettings(n Node) (map[string]any, error) {
	wg := n.WG
	if wg == nil {
		return nil, NewError(CodeUnsupportedType, "type", n.Protocol)
	}
	if len(wg.AWG) > 0 || wg.AWGVersion != "" {
		return nil, NewError(CodeAWGXray)
	}
	peer := map[string]any{
		"publicKey": wg.PeerPublicKey,
		"endpoint":  net.JoinHostPort(n.Host, strconv.Itoa(n.Port)),
	}
	if wg.PreSharedKey != "" {
		peer["preSharedKey"] = wg.PreSharedKey
	}
	if len(wg.AllowedIPs) > 0 {
		peer["allowedIPs"] = stringsToAny(wg.AllowedIPs)
	} else {
		peer["allowedIPs"] = []any{"0.0.0.0/0", "::/0"}
	}
	// noKernelTun: userspace-стек вместо настоящего TUN — панель не создаёт
	// интерфейсов на роутере, а на mipsle проверка конфигурации не падает.
	s := map[string]any{"secretKey": wg.PrivateKey, "peers": []any{peer}, "noKernelTun": true}
	if len(wg.Address) > 0 {
		s["address"] = stringsToAny(wg.Address)
	}
	if wg.MTU > 0 {
		s["mtu"] = wg.MTU
	}
	if len(wg.Reserved) > 0 {
		r := make([]any, len(wg.Reserved))
		for i, v := range wg.Reserved {
			r[i] = v
		}
		s["reserved"] = r
	}
	return s, nil
}

// normPins приводит закрепления сертификата к виду, который принимают оба ядра:
// sha256 из 64 hex-символов в нижнем регистре. Двоеточия и пробелы (так пишут
// отпечаток в ссылках hysteria) убираются; значение другой длины или не hex
// отбрасывается: ядро отвергает такой файл целиком и ломает всё применение.
func normPins(in []string) []string {
	var out []string
	for _, p := range in {
		p = strings.ToLower(strings.NewReplacer(":", "", " ", "").Replace(strings.TrimSpace(p)))
		if len(p) != 64 {
			continue
		}
		if _, err := hex.DecodeString(p); err != nil {
			continue
		}
		out = append(out, p)
	}
	return out
}

// pinsRequested — пользователь (или провайдер) задал закрепление сертификата или
// открытого ключа.
func pinsRequested(t *TLS) bool {
	return t != nil && (len(t.PinSHA256) > 0 || len(t.PinPubKeySHA256) > 0)
}

// tlsAlwaysEnabled — протоколы, у которых TLS всегда включён.
func tlsAlwaysEnabled(n Node) bool {
	switch normProtocol(n.Protocol) {
	case "hysteria2", "tuic", "anytls":
		return true
	}
	return false
}

// pinLostInsecure — проверка сертификата отключена, а заданное закрепление ядро
// не выражает (открытый ключ или значение не sha256). Без закрепления ядро с
// отключённой проверкой доверяло бы любому серверу, поэтому узел не уходит ни в
// одно ядро. Reality сертификат не проверяет, правило к нему не применяется.
func pinLostInsecure(n Node) bool {
	return n.Reality == nil && n.TLS != nil && (n.TLS.Enabled || tlsAlwaysEnabled(n)) && n.TLS.Insecure &&
		pinsRequested(n.TLS) && len(normPins(n.TLS.PinSHA256)) == 0
}

// pinsDropped — узел принимается ядром, но часть заданных закреплений в файл не
// попала: открытый ключ не выражается, значение не sha256, а Mihomo пишет только
// первое из нескольких. Ядро проверяет сертификат цепочкой доверия.
func pinsDropped(n Node, kernel string) bool {
	if n.Reality != nil || n.TLS == nil || (!n.TLS.Enabled && !tlsAlwaysEnabled(n)) {
		return false
	}
	if len(n.TLS.PinPubKeySHA256) > 0 {
		return true
	}
	pins := normPins(n.TLS.PinSHA256)
	if len(pins) < len(n.TLS.PinSHA256) {
		return true
	}
	return kernel == kernelMihomo && len(pins) > 1
}

// normXrayBandwidth приводит скорость Hysteria2 к формату Xray finalmask.quicParams:
// голые числа ("100") трактуются как Мбит/с (Xray Bandwidth.Bps трактует число
// без суффикса как биты/с и отвергает скорости < 65536 Bps), единицы в байтах/с
// ("100 MBps", "100 MB/s", "100 MB") переводятся в биты/с (*8), сплошной верхний
// регистр ("100 MBPS") остаётся в битах/с, а итоговое значение округляется до
// целого беззнакового числа (Xray StringToBps принимает только ^([0-9]+)\s*([a-zA-Z]+)$).
// Go-литералы (1_000, 1e2, 0x1p4), NaN/Inf, неизвестные суффиксы, значения < 65536 бит/с
// и переполнение (> 1 Pbps) отбрасываются.
func parseXrayBandwidthNumber(s string) (float64, int, bool) {
	if s == "" || strings.HasPrefix(s, "-") {
		return 0, 0, false
	}
	numEnd := 0
	if s[0] == '+' {
		numEnd = 1
	}
	dots, digits := 0, 0
	for numEnd < len(s) {
		c := s[numEnd]
		if c >= '0' && c <= '9' {
			digits++
			numEnd++
		} else if c == '.' && dots == 0 {
			dots++
			numEnd++
		} else {
			break
		}
	}
	if digits == 0 {
		return 0, 0, false
	}
	val, err := strconv.ParseFloat(s[:numEnd], 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val <= 0 {
		return 0, 0, false
	}
	return val, numEnd, true
}

func xrayBandwidthUnitMultiplier(rawUnit string) (mult float64, isBytes bool, ok bool) {
	if len(rawUnit) >= 2 && strings.EqualFold(rawUnit[len(rawUnit)-2:], "/s") {
		rawUnit = strings.TrimSpace(rawUnit[:len(rawUnit)-2])
	}
	if rawUnit == "" {
		return 1e6, false, true
	}
	// Байты/с только при явном регистре "B" (MBps, Bps, MB, KB, B и т.д.),
	// но не при сплошном верхнем регистре "MBPS"/"KBPS"/"BPS"/"GBPS"/"TBPS".
	isAllUpperPS := rawUnit == strings.ToUpper(rawUnit) && len(rawUnit) >= 3 && strings.HasSuffix(rawUnit, "PS")
	isBytes = !isAllUpperPS && strings.Contains(rawUnit, "B") && !strings.Contains(rawUnit, "b")
	switch strings.ToLower(rawUnit) {
	case "b", "bps":
		return 1, isBytes, true
	case "k", "kb", "kbps":
		return 1e3, isBytes, true
	case "m", "mb", "mbps":
		return 1e6, isBytes, true
	case "g", "gb", "gbps":
		return 1e9, isBytes, true
	case "t", "tb", "tbps":
		return 1e12, isBytes, true
	default:
		return 0, false, false
	}
}

func formatXrayBps(u uint64) string {
	switch {
	case u%1_000_000 == 0:
		return strconv.FormatUint(u/1_000_000, 10) + " mbps"
	case u%1_000 == 0:
		return strconv.FormatUint(u/1_000, 10) + " kbps"
	default:
		return strconv.FormatUint(u, 10) + " bps"
	}
}

func normXrayBandwidth(raw string) string {
	const (
		minXrayBps = 65536.0
		maxXrayBps = 1e15 // 1 Pbps, заведомо меньше math.MaxUint64
	)
	s := strings.TrimSpace(raw)
	val, numEnd, ok := parseXrayBandwidthNumber(s)
	if !ok {
		return ""
	}
	mult, isBytes, ok := xrayBandwidthUnitMultiplier(strings.TrimSpace(s[numEnd:]))
	if !ok {
		return ""
	}
	if isBytes {
		val *= 8
	}
	bps := math.Round(val * mult)
	if math.IsNaN(bps) || math.IsInf(bps, 0) || bps < minXrayBps || bps > maxXrayBps {
		return ""
	}
	return formatXrayBps(uint64(bps))
}

// xrayECHConfigList возвращает значение tlsSettings.echConfigList для Xray:
// DoH-строка «domain+https://...» передаётся как есть, а статический ECHConfigList
// (URL-safe/unpadded base64 или PEM) приводится к base64.StdEncoding.
func xrayECHConfigList(t *TLS) string {
	if t == nil {
		return ""
	}
	s := strings.TrimSpace(t.ECHConfig)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		return s
	}
	cfg, _ := normECHConfigStdBase64(s)
	return cfg
}

func validateXrayHy2(n Node, c Caps) error {
	if !c.XrayHysteria2.OK {
		return NewError(CodeNeedsXray, "kernel_min", orDefault(c.XrayHysteria2.Min, "26.11.9"))
	}
	if n.TLS != nil && n.TLS.LegacyXTLS {
		return NewError(CodeXrayRemovedXTLS)
	}
	if n.TLS != nil && n.TLS.SubTLS != "" {
		return NewError(CodeUnsupportedType, "type", n.TLS.SubTLS)
	}
	if pinLostInsecure(n) {
		return NewError(CodePinNotExpressible)
	}
	if xrayInsecureForbidden(n) {
		return NewError(CodeXrayNoInsecure)
	}
	if n.Hy2 != nil && n.Hy2.Obfs != "" && !strings.EqualFold(n.Hy2.Obfs, "salamander") {
		return NewError(CodeUnsupportedType, "type", n.Hy2.Obfs)
	}
	return nil
}

func buildXrayHy2TLS(t *TLS) map[string]any {
	ts := map[string]any{}
	var alpn []string
	if t != nil {
		if t.SNI != "" {
			ts["serverName"] = t.SNI
		}
		alpn = t.ALPN
		if fp, _ := XrayFingerprint(t.Fingerprint, false); fp != "" {
			ts["fingerprint"] = fp
		}
		if pins := normPins(t.PinSHA256); len(pins) > 0 {
			ts["pinnedPeerCertSha256"] = strings.Join(pins, ",")
		}
		if ech := xrayECHConfigList(t); ech != "" {
			ts["echConfigList"] = ech
		}
	}
	if len(alpn) == 0 {
		alpn = []string{"h3"}
	}
	ts["alpn"] = stringsToAny(alpn)
	return ts
}

func buildXrayHy2Finalmask(hy2 *Hysteria2) map[string]any {
	if hy2 == nil {
		return nil
	}
	fm := map[string]any{}
	var udp []any
	if strings.EqualFold(hy2.Obfs, "salamander") {
		udp = append(udp, map[string]any{
			"type":     "salamander",
			"settings": map[string]any{"password": hy2.ObfsPassword},
		})
	}
	if ports := strings.TrimSpace(hy2.Ports); ports != "" {
		udp = append(udp, map[string]any{
			"type": "udphop",
			"settings": map[string]any{
				"mode":        "intervalRemote",
				"remotePorts": ports,
			},
		})
	}
	up := normXrayBandwidth(hy2.Up)
	down := normXrayBandwidth(hy2.Down)
	if up != "" || down != "" {
		qp := map[string]any{"congestion": "brutal"}
		if up != "" {
			qp["brutalUp"] = up
		}
		if down != "" {
			qp["brutalDown"] = down
		}
		fm["quicParams"] = qp
	}
	if len(udp) > 0 {
		fm["udp"] = udp
	}
	return fm
}

// xrayHysteria2Outbound строит нативный outbound Hysteria2 для Xray-core >= 26.11.9
// (protocol: "hysteria", version: 2, finalmask для salamander/udphop/brutal).
func xrayHysteria2Outbound(n Node, c Caps) (map[string]any, error) {
	if err := validateXrayHy2(n, c); err != nil {
		return nil, err
	}
	settings := map[string]any{
		"version": 2,
		"address": n.Host,
		"port":    n.Port,
	}
	hs := map[string]any{"version": 2}
	if n.Password != "" {
		hs["auth"] = n.Password
	}
	ss := map[string]any{
		"network":          "hysteria",
		"hysteriaSettings": hs,
		"security":         "tls",
		"tlsSettings":      buildXrayHy2TLS(n.TLS),
	}
	if fm := buildXrayHy2Finalmask(n.Hy2); len(fm) > 0 {
		ss["finalmask"] = fm
	}
	return map[string]any{
		"protocol":       "hysteria",
		"settings":       settings,
		"streamSettings": ss,
	}, nil
}

func stringsToAny(in []string) []any {
	out := make([]any, len(in))
	for i, v := range in {
		out[i] = v
	}
	return out
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// normKCPHeaderType приводит тип заголовка mKCP к каноническому виду для
// finalmask: «none» → пусто, «wechat-video» → «wechat».
func normKCPHeaderType(s string) string {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "", "none":
		return ""
	case "wechat-video", "wechat":
		return "wechat"
	default:
		return s
	}
}

// legacyKCPHeaderType возвращает имя заголовка mKCP для старого kcpSettings.header.type
// (< 26.2.6): «wechat» переводится обратно в «wechat-video».
func legacyKCPHeaderType(s string) string {
	switch s = normKCPHeaderType(s); s {
	case "":
		return ""
	case "wechat":
		return "wechat-video"
	default:
		return s
	}
}

// xrayStream строит streamSettings: транспорт, TLS и Reality.
func xrayStream(n Node, c Caps) (map[string]any, error) {
	network := normNetwork(n.Transport.Network)
	ss := map[string]any{"network": network}
	t := n.Transport
	switch network {
	case "tcp":
		if t.HeaderType == "http" {
			req := map[string]any{"path": []any{orDefault(t.Path, "/")}}
			if t.Host != "" {
				req["headers"] = map[string]any{"Host": []any{t.Host}}
			}
			ss["tcpSettings"] = map[string]any{"header": map[string]any{"type": "http", "request": req}}
		}
	case "ws":
		ws := map[string]any{}
		if t.Path != "" {
			ws["path"] = t.Path
		}
		host := t.Host
		headers := map[string]any{}
		for k, v := range t.Headers {
			if strings.EqualFold(k, "host") {
				if host == "" {
					host = v
				}
				continue
			}
			headers[k] = v
		}
		if host != "" {
			ws["host"] = host
		}
		if len(headers) > 0 {
			ws["headers"] = headers
		}
		ss["wsSettings"] = ws
	case "grpc":
		g := map[string]any{}
		if t.ServiceName != "" {
			g["serviceName"] = t.ServiceName
		}
		if t.Mode == "multi" {
			g["multiMode"] = true
		}
		ss["grpcSettings"] = g
	case "httpupgrade":
		h := map[string]any{}
		if t.Path != "" {
			h["path"] = t.Path
		}
		if t.Host != "" {
			h["host"] = t.Host
		}
		ss["httpupgradeSettings"] = h
	case "xhttp":
		x, err := xhttpSettings(t, false)
		if err != nil {
			return nil, err
		}
		ss["xhttpSettings"] = x
	case "kcp":
		hdr := normKCPHeaderType(t.HeaderType)
		seed := t.Path
		switch {
		case c.XrayMKCPLegacy.OK:
			ss["kcpSettings"] = map[string]any{}
			entry := map[string]any{"type": "mkcp-legacy"}
			settings := map[string]any{}
			if hdr != "" {
				settings["header"] = hdr
			}
			if seed != "" {
				settings["value"] = seed
			}
			if len(settings) > 0 {
				entry["settings"] = settings
			}
			ss["finalmask"] = map[string]any{"udp": []any{entry}}
		case c.XrayFinalmask.OK:
			ss["kcpSettings"] = map[string]any{}
			var udp []any
			if hdr != "" {
				udp = append(udp, map[string]any{"type": "header-" + hdr})
			}
			if seed != "" {
				udp = append(udp, map[string]any{
					"type":     "mkcp-aes128gcm",
					"settings": map[string]any{"password": seed},
				})
			} else {
				udp = append(udp, map[string]any{"type": "mkcp-original"})
			}
			ss["finalmask"] = map[string]any{"udp": udp}
		default:
			k := map[string]any{}
			if seed != "" {
				k["seed"] = seed
			}
			if legacyHdr := legacyKCPHeaderType(hdr); legacyHdr != "" {
				k["header"] = map[string]any{"type": legacyHdr}
			}
			ss["kcpSettings"] = k
		}
	case "h2", "h3", "http", "quic", "domainsocket", "ds":
		return nil, NewError(CodeXrayNoHTTPTransport, "network", network)
	default:
		return nil, NewError(CodeUnsupportedType, "type", network)
	}

	switch {
	case n.Reality != nil:
		pbk := strings.TrimSpace(n.Reality.PublicKey)
		if pbk == "" {
			return nil, NewError(CodeRealityNoPublicKey)
		}
		rs := map[string]any{"publicKey": pbk}
		if n.Reality.ShortID != "" {
			rs["shortId"] = n.Reality.ShortID
		}
		if n.Reality.SpiderX != "" {
			rs["spiderX"] = n.Reality.SpiderX
		}
		if n.TLS != nil {
			if n.TLS.SNI != "" {
				rs["serverName"] = n.TLS.SNI
			}
			if fp, _ := XrayFingerprint(n.TLS.Fingerprint, true); fp != "" {
				rs["fingerprint"] = fp
			}
		}
		ss["security"] = "reality"
		ss["realitySettings"] = rs
	case n.TLS != nil && n.TLS.Enabled:
		if n.TLS.LegacyXTLS {
			return nil, NewError(CodeXrayRemovedXTLS)
		}
		if pinLostInsecure(n) {
			return nil, NewError(CodePinNotExpressible)
		}
		if xrayInsecureForbidden(n) {
			return nil, NewError(CodeXrayNoInsecure)
		}
		ts := map[string]any{}
		if n.TLS.SNI != "" {
			ts["serverName"] = n.TLS.SNI
		}
		if len(n.TLS.ALPN) > 0 {
			ts["alpn"] = stringsToAny(n.TLS.ALPN)
		}
		if fp, _ := XrayFingerprint(n.TLS.Fingerprint, false); fp != "" {
			ts["fingerprint"] = fp
		}
		if pins := normPins(n.TLS.PinSHA256); len(pins) > 0 {
			// Xray 26.x: строка, несколько хешей — через запятую (массив отвергается)
			ts["pinnedPeerCertSha256"] = strings.Join(pins, ",")
		}
		if ech := xrayECHConfigList(n.TLS); ech != "" {
			ts["echConfigList"] = ech
		}
		ss["security"] = "tls"
		ss["tlsSettings"] = ts
	}
	return ss, nil
}

// xrayInsecureForbidden — отключение проверки сертификата, которое Xray 26.x не
// выражает: allowInsecure удалён, поэтому узел с «insecure» без закрепления
// сертификата уйти в Xray не может. С закреплением (pinnedPeerCertSha256)
// узел принимается: поле allowInsecure не пишется, сертификат сверяется по хешу.
// Reality сертификат не проверяет вовсе.
func xrayInsecureForbidden(n Node) bool {
	return n.Reality == nil && n.TLS != nil && (n.TLS.Enabled || tlsAlwaysEnabled(n)) && n.TLS.Insecure && len(normPins(n.TLS.PinSHA256)) == 0
}

// xrayPinsValid повторяет разбор tlsSettings.pinnedPeerCertSha256 в Xray 26.x:
// значение обязано быть строкой; она делится по запятой, части обрезаются,
// пустые пропускаются, двоеточия удаляются, остаток — hex ровно из 32 байт.
// Любое другое значение (массив, число, другая длина, не hex) Xray отвергает
// вместе со всем файлом. Двоеточия и верхний регистр он принимает.
func xrayPinsValid(v any) bool {
	s, ok := v.(string)
	if !ok {
		return false
	}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		b, err := hex.DecodeString(strings.ReplaceAll(part, ":", ""))
		if err != nil || len(b) != 32 {
			return false
		}
	}
	return true
}

// checkXrayRaw проверяет родной outbound Xray на ключи и формы, которые Xray
// отвергает на текущей версии Caps. Raw — оригинал с правками, обязательными
// для роутера (noKernelTun, без sendThrough и sockopt.interface; их вносит
// разбор); здесь только запреты Xray и версионная совместимость mKCP/finalmask.
// Нарушение исключает узел из файла Xray с кодом причины, остальные узлы
// применяются: иначе xray run -test откатит всё.
func checkXrayRaw(raw map[string]any, c Caps) *SourceError {
	if _, ok := raw["transport"]; ok {
		return NewError(CodeXrayForbiddenKey, "key", "transport")
	}
	proto := strings.ToLower(strings.TrimSpace(strOf(raw["protocol"])))
	switch proto {
	case "hysteria", "hysteria2":
		if !c.XrayHysteria2.OK {
			return NewError(CodeNeedsXray, "kernel_min", orDefault(c.XrayHysteria2.Min, "26.11.9"))
		}
	case "anytls":
		return NewError(CodeAnyTLSXray)
	case "ssr", "shadowsocksr":
		return NewError(CodeSSRRemoved, "scheme", "ssr")
	case "shadowsocks":
		srv := xrayServer(mapOf(raw["settings"]))
		if method := strOf(srv["method"]); !isXrayAllowedSSCipher(method) {
			return NewError(CodeSSCipherRemoved, "type", method)
		}
	case "vless":
		_, user := xrayVnext(mapOf(raw["settings"]))
		if isLegacyXTLSFlow(strOf(user["flow"])) {
			return NewError(CodeXrayRemovedXTLS)
		}
	}
	ss, _ := raw["streamSettings"].(map[string]any)
	if ss == nil {
		return nil
	}
	if _, ok := ss["transport"]; ok {
		return NewError(CodeXrayForbiddenKey, "key", "transport")
	}
	if strings.EqualFold(strings.TrimSpace(strOf(ss["security"])), "xtls") || ss["xtlsSettings"] != nil {
		return NewError(CodeXrayRemovedXTLS)
	}
	if tls, ok := ss["tlsSettings"].(map[string]any); ok {
		if rawTruthy(tls["allowInsecure"]) {
			return NewError(CodeXrayNoInsecure)
		}
		if fp, _ := tls["fingerprint"].(string); fp != "" && !validXrayFingerprint(fp, false) {
			return NewError(CodeXrayForbiddenKey, "key", "tlsSettings.fingerprint")
		}
		if pins, ok := tls["pinnedPeerCertSha256"]; ok && !xrayPinsValid(pins) {
			return NewError(CodeXrayForbiddenKey, "key", "tlsSettings.pinnedPeerCertSha256")
		}
	}
	if strings.EqualFold(strings.TrimSpace(strOf(ss["security"])), "reality") {
		rs := mapOf(ss["realitySettings"])
		if rs == nil || (strings.TrimSpace(strOf(rs["publicKey"])) == "" && strings.TrimSpace(strOf(rs["password"])) == "") {
			return NewError(CodeRealityNoPublicKey)
		}
	}
	if rs, ok := ss["realitySettings"].(map[string]any); ok {
		if fp, _ := rs["fingerprint"].(string); fp != "" && !validXrayFingerprint(fp, true) {
			return NewError(CodeXrayForbiddenKey, "key", "realitySettings.fingerprint")
		}
	}
	for _, k := range []string{"network", "method"} {
		if v, _ := ss[k].(string); isRemovedTransport(v) {
			return NewError(CodeXrayNoHTTPTransport, "network", strings.ToLower(v))
		}
	}
	for _, k := range []string{"httpSettings", "quicSettings", "dsSettings"} {
		if _, ok := ss[k]; ok {
			return NewError(CodeXrayNoHTTPTransport, "key", k)
		}
	}
	for _, key := range []string{"xhttpSettings", "splithttpSettings"} {
		if xs, ok := ss[key].(map[string]any); ok {
			if rawHasHostHeader(xs["headers"]) {
				return NewError(CodeXrayForbiddenKey, "key", key+".headers.Host")
			}
			if extra, ok := xs["extra"].(map[string]any); ok && rawHasHostHeader(extra["headers"]) {
				return NewError(CodeXrayForbiddenKey, "key", key+".headers.Host")
			}
		}
	}
	if ks, ok := ss["kcpSettings"].(map[string]any); ok && c.XrayFinalmask.OK && !c.XrayMKCPLegacy.OK {
		if v, has := ks["seed"]; has && v != nil {
			return NewError(CodeXrayForbiddenKey, "key", "kcpSettings.seed")
		}
		if v, has := ks["header"]; has && v != nil {
			return NewError(CodeXrayForbiddenKey, "key", "kcpSettings.header")
		}
	}
	if fm, ok := ss["finalmask"].(map[string]any); ok && len(fm) > 0 {
		if !c.XrayFinalmask.OK {
			return NewError(CodeNeedsXray, "kernel_min", orDefault(c.XrayFinalmask.Min, "26.2.6"))
		}
		for _, e := range listOf(fm["udp"]) {
			item := mapOf(e)
			if item != nil && strings.EqualFold(strings.TrimSpace(strOf(item["type"])), "mkcp-legacy") && !c.XrayMKCPLegacy.OK {
				return NewError(CodeNeedsXray, "kernel_min", orDefault(c.XrayMKCPLegacy.Min, "26.6.22"))
			}
		}
	}
	return nil
}

func isRemovedTransport(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "h2", "h3", "http", "quic", "domainsocket", "ds":
		return true
	}
	return false
}

// isLegacyXTLSFlow сообщает, что flow относится к удалённому в Xray 26.x
// режиму XTLS (direct/splice/origin); актуальный xtls-rprx-vision разрешён.
func isLegacyXTLSFlow(flow string) bool {
	switch strings.ToLower(strings.TrimSpace(flow)) {
	case "xtls-rprx-direct", "xtls-rprx-direct-udp443",
		"xtls-rprx-splice", "xtls-rprx-splice-udp443",
		"xtls-rprx-origin", "xtls-rprx-origin-udp443":
		return true
	}
	return false
}

// xrayAllowedSSCiphers — единственный набор шифров Shadowsocks (AEAD + SS-2022),
// поддерживаемый в Xray-core v26.11.9.
var xrayAllowedSSCiphers = setOf(
	"none", "plain",
	"aes-128-gcm", "aead_aes_128_gcm",
	"aes-256-gcm", "aead_aes_256_gcm",
	"chacha20-poly1305", "aead_chacha20_poly1305", "chacha20-ietf-poly1305",
	"xchacha20-poly1305", "aead_xchacha20_poly1305", "xchacha20-ietf-poly1305",
	"2022-blake3-aes-128-gcm",
	"2022-blake3-aes-256-gcm",
	"2022-blake3-chacha20-poly1305",
)

func isXrayAllowedSSCipher(method string) bool {
	return xrayAllowedSSCiphers[strings.ToLower(strings.TrimSpace(method))]
}

// removedStreamSSCiphers — удалённые небезопасные stream-шифры Shadowsocks,
// отклоняемые парсером ссылок и эмиттером Clash.
var removedStreamSSCiphers = setOf(
	"rc4", "rc4-md5", "rc4-md5-6",
	"aes-128-cfb", "aes-192-cfb", "aes-256-cfb",
	"aes-128-ctr", "aes-192-ctr", "aes-256-ctr",
	"bf-cfb",
	"camellia-128-cfb", "camellia-192-cfb", "camellia-256-cfb",
	"des-cfb",
	"salsa20", "chacha20", "chacha20-ietf",
	"seed-cfb", "idea-cfb", "cast5-cfb",
	"table",
)

func isRemovedStreamSSCipher(method string) bool {
	m := strings.ToLower(strings.TrimSpace(method))
	if removedStreamSSCiphers[m] {
		return true
	}
	return strings.HasPrefix(m, "rc4-md5") || strings.HasSuffix(m, "-cfb") || strings.HasSuffix(m, "-ctr")
}

// rawTruthy — значение флага из JSON: bool или строка.
func rawTruthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return truthy(x)
	}
	return false
}

func rawHasHostHeader(v any) bool {
	h, ok := v.(map[string]any)
	if !ok {
		return false
	}
	for k := range h {
		if strings.EqualFold(k, "host") {
			return true
		}
	}
	return false
}

// XrayOutbound — outbound с тегом, меткой sockopt.mark и стратегией резолва
// sockopt.domainStrategy=UseIP (если не задана в исходном Raw) для CapsLatest.
func XrayOutbound(n Node, tag string) (map[string]any, error) {
	return XrayOutboundWithCaps(n, tag, CapsLatest())
}

// XrayOutboundWithCaps строит outbound с тегом, меткой sockopt.mark и стратегией
// резолва с учётом версионных возможностей установленного Xray. Родной узел
// Xray-JSON (Origin xray_json с Raw) идёт копией оригинала после проверки
// запретов, остальные — через EmitXrayWithCaps.
func XrayOutboundWithCaps(n Node, tag string, c Caps) (map[string]any, error) {
	var ob map[string]any
	if n.Origin == OriginXrayJSON && n.Raw != nil {
		if e := checkXrayRaw(n.Raw, c); e != nil {
			return nil, e
		}
		ob = deepCopyMap(n.Raw)
		normalizeXrayRawOutbound(ob, c)
	} else {
		var err error
		if ob, err = EmitXrayWithCaps(n, c); err != nil {
			return nil, err
		}
	}
	ob["tag"] = tag
	if proto, _ := ob["protocol"].(string); proto != "blackhole" && proto != "loopback" {
		setSockoptMark(ob)
	}
	return ob, nil
}

// normalizeXrayRawOutbound приводит settings родного proxy outbound (OriginXrayJSON)
// к формату целевой версии Xray: при XrayFlatOutbound.OK (>= 25.10.15) разворачивает
// валидные вложенные vnext/servers в плоские поля settings, сохраняя дополнительные
// ключи (multiplex, reverse, uot, UoTVersion, headers, email, level, testpre, testseed,
// experiments) и не трогая намеренно битые vnext/servers; при !XrayFlatOutbound.OK
// (< 25.10.15) сворачивает плоский settings обратно во вложенные vnext/servers.
func normalizeXrayRawOutbound(ob map[string]any, c Caps) {
	settings, ok := ob["settings"].(map[string]any)
	if !ok || settings == nil {
		return
	}
	proto := strings.ToLower(strings.TrimSpace(strOf(ob["protocol"])))
	switch proto {
	case "vless", "vmess":
		if c.XrayFlatOutbound.OK {
			flattenXrayVnext(settings, proto)
		} else {
			wrapXrayVnext(settings)
		}
	case "trojan", "shadowsocks", "socks", "http":
		if c.XrayFlatOutbound.OK {
			flattenXrayServers(settings, proto)
		} else {
			wrapXrayServers(settings, proto)
		}
	}
}

func copyMissingFields(dst, src map[string]any, skipKey string) {
	for k, v := range src {
		if skipKey != "" && k == skipKey {
			continue
		}
		if _, exists := dst[k]; !exists {
			dst[k] = v
		}
	}
}

func flattenNestedUsers(settings map[string]any, rawUsers any, copyFn func(map[string]any, map[string]any)) {
	if rawUsers == nil {
		return
	}
	us, ok := rawUsers.([]any)
	if !ok {
		copyMissingFields(settings, map[string]any{"users": rawUsers}, "")
		return
	}
	if len(us) == 0 {
		return
	}
	if u := mapOf(us[0]); u != nil {
		copyFn(settings, u)
		return
	}
	copyMissingFields(settings, map[string]any{"users": rawUsers}, "")
}

func flattenTopUsers(settings map[string]any, copyFn func(map[string]any, map[string]any)) {
	rawUsers, hasUsers := settings["users"]
	if !hasUsers {
		return
	}
	us, ok := rawUsers.([]any)
	if !ok {
		return
	}
	if len(us) == 0 {
		delete(settings, "users")
		return
	}
	if u := mapOf(us[0]); u != nil {
		delete(settings, "users")
		copyFn(settings, u)
	}
}

func flattenXrayVnext(settings map[string]any, proto string) {
	copyVnextUser := func(dst, u map[string]any) { copyMissingFields(dst, u, "") }
	if vn := listOf(settings["vnext"]); len(vn) > 0 {
		if srv := mapOf(vn[0]); srv != nil {
			delete(settings, "vnext")
			copyMissingFields(settings, srv, "users")
			flattenNestedUsers(settings, srv["users"], copyVnextUser)
		}
	}
	flattenTopUsers(settings, copyVnextUser)
	if proto == "vmess" {
		delete(settings, "alterId")
	}
}

func flattenXrayServers(settings map[string]any, proto string) {
	isSocksHTTP := proto == "socks" || proto == "http"
	if sv := listOf(settings["servers"]); len(sv) > 0 {
		if srv := mapOf(sv[0]); srv != nil {
			delete(settings, "servers")
			skip := ""
			if isSocksHTTP {
				skip = "users"
			}
			copyMissingFields(settings, srv, skip)
			if isSocksHTTP {
				flattenNestedUsers(settings, srv["users"], copyFlatSocksHTTPUser)
			}
		}
	}
	if isSocksHTTP {
		flattenTopUsers(settings, copyFlatSocksHTTPUser)
	}
	if proto == "trojan" {
		delete(settings, "flow")
	}
}

func copyFlatSocksHTTPUser(settings, u map[string]any) {
	for k, v := range u {
		if (k == "user" || k == "pass") && strOf(v) == "" {
			continue
		}
		if _, exists := settings[k]; !exists {
			settings[k] = v
		}
	}
}

func wrapXrayVnext(settings map[string]any) {
	if _, hasVnext := settings["vnext"]; hasVnext {
		return
	}
	if _, hasAddr := settings["address"]; !hasAddr {
		return
	}
	delete(settings, "multiplex")
	srv := map[string]any{}
	moveKeys(settings, srv, "address", "port")
	user := map[string]any{}
	moveKeys(settings, user, "id", "encryption", "flow", "security", "alterId", "level", "email", "testpre", "testseed", "experiments")
	if len(user) > 0 {
		srv["users"] = []any{user}
	}
	settings["vnext"] = []any{srv}
}

func wrapXrayServers(settings map[string]any, proto string) {
	if _, hasServers := settings["servers"]; hasServers {
		return
	}
	if _, hasAddr := settings["address"]; !hasAddr {
		return
	}
	delete(settings, "multiplex")
	srv := map[string]any{}
	moveKeys(settings, srv, "address", "port")
	switch proto {
	case "trojan":
		moveKeys(settings, srv, "password", "email", "level", "flow")
	case "shadowsocks":
		moveKeys(settings, srv, "method", "password", "email", "level", "uot", "UoTVersion", "ivCheck")
	case "socks", "http":
		wrapSocksHTTPAuth(settings, srv)
	}
	settings["servers"] = []any{srv}
}

func wrapSocksHTTPAuth(settings, srv map[string]any) {
	uStr, pStr := strOf(settings["user"]), strOf(settings["pass"])
	if uStr != "" || pStr != "" {
		user := map[string]any{}
		if uStr != "" {
			user["user"] = uStr
		}
		if pStr != "" {
			user["pass"] = pStr
		}
		moveKeys(settings, user, "level", "email")
		srv["users"] = []any{user}
	} else if rawUsers, hasUsers := settings["users"]; hasUsers {
		srv["users"] = rawUsers
	}
	delete(settings, "user")
	delete(settings, "pass")
	delete(settings, "users")
}

func moveKeys(src, dst map[string]any, keys ...string) {
	for _, k := range keys {
		if v, ok := src[k]; ok {
			dst[k] = v
			delete(src, k)
		}
	}
}

// setSockoptMark ставит streamSettings.sockopt.mark = 255 и, если стратегия
// резолва ещё не задана, domainStrategy = "UseIP": под перехватом DNS исходящий
// резолвит домен своего сервера внутренним dnsClient Xray (dnsFront с DoH и
// резервом прошивки), минуя системный /etc/resolv.conf с таймаутом 1 с. Без
// секции dns стратегия UseIP безопасно откатывается на системный резолвер.
func setSockoptMark(ob map[string]any) {
	ss, ok := ob["streamSettings"].(map[string]any)
	if !ok {
		ss = map[string]any{}
		ob["streamSettings"] = ss
	}
	so, ok := ss["sockopt"].(map[string]any)
	if !ok {
		so = map[string]any{}
		ss["sockopt"] = so
	}
	so["mark"] = xrayMark
	if _, has := so["domainStrategy"]; !has {
		so["domainStrategy"] = "UseIP"
	}
}

// XrayFile сериализует outbounds в файл конфигурации Xray. Ключи карт
// сортируются, числа json.Number сохраняются, в конце перевод строки.
func XrayFile(outbounds []map[string]any) ([]byte, error) {
	if outbounds == nil {
		outbounds = []map[string]any{}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(map[string]any{"outbounds": outbounds}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// deepCopyMap копирует вложенные карты и списки: исходный Raw не меняется.
func deepCopyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = deepCopy(v)
	}
	return out
}

func deepCopy(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return deepCopyMap(x)
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = deepCopy(x[i])
		}
		return out
	case []string:
		return append([]string(nil), x...)
	case []map[string]any:
		out := make([]map[string]any, len(x))
		for i := range x {
			out[i] = deepCopyMap(x[i])
		}
		return out
	}
	return v
}
