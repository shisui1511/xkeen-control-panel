package nodes

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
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
// (в том числе формат маскировки mKCP finalmask для разных веток Xray).
func EmitXrayWithCaps(n Node, c Caps) (map[string]any, error) {
	proto := normProtocol(n.Protocol)
	var settings map[string]any
	switch proto {
	case "vless":
		user := map[string]any{"id": n.UUID, "encryption": orDefault(n.Encryption, "none")}
		if n.Flow != "" {
			user["flow"] = n.Flow
		}
		settings = vnextSettings(n, user)
	case "vmess":
		user := map[string]any{
			"id":       n.UUID,
			"alterId":  n.AlterID,
			"security": orDefault(n.Security, "auto"),
		}
		settings = vnextSettings(n, user)
	case "trojan":
		settings = serversSettings(n, map[string]any{"password": n.Password})
	case "shadowsocks":
		if n.Plugin != "" {
			return nil, NewError(CodeSSPluginXray, "plugin", n.Plugin)
		}
		settings = serversSettings(n, map[string]any{"method": n.Method, "password": n.Password})
	case "socks", "http":
		extra := map[string]any{}
		if n.UUID != "" || n.Password != "" {
			extra["users"] = []any{map[string]any{"user": n.UUID, "pass": n.Password}}
		}
		settings = serversSettings(n, extra)
	case "wireguard":
		var err error
		if settings, err = wireguardSettings(n); err != nil {
			return nil, err
		}
	case "tuic":
		return nil, NewError(CodeTUICXray)
	case "hysteria2":
		return nil, NewError(CodeHysteria2Xray)
	default:
		return nil, NewError(CodeUnsupportedType, "type", n.Protocol)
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

// pinLostInsecure — проверка сертификата отключена, а заданное закрепление ядро
// не выражает (открытый ключ или значение не sha256). Без закрепления ядро с
// отключённой проверкой доверяло бы любому серверу, поэтому узел не уходит ни в
// одно ядро. Reality сертификат не проверяет, правило к нему не применяется.
func pinLostInsecure(n Node) bool {
	return n.Reality == nil && n.TLS != nil && n.TLS.Enabled && n.TLS.Insecure &&
		pinsRequested(n.TLS) && len(normPins(n.TLS.PinSHA256)) == 0
}

// pinsDropped — узел принимается ядром, но часть заданных закреплений в файл не
// попала: открытый ключ не выражается, значение не sha256, а Mihomo пишет только
// первое из нескольких. Ядро проверяет сертификат цепочкой доверия.
func pinsDropped(n Node, kernel string) bool {
	if n.Reality != nil || n.TLS == nil || !n.TLS.Enabled {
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
	case "h2", "http", "quic":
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
	return n.Reality == nil && n.TLS != nil && n.TLS.Enabled && n.TLS.Insecure && len(normPins(n.TLS.PinSHA256)) == 0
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
	ss, _ := raw["streamSettings"].(map[string]any)
	if ss == nil {
		return nil
	}
	if _, ok := ss["transport"]; ok {
		return NewError(CodeXrayForbiddenKey, "key", "transport")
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
	for _, k := range []string{"httpSettings", "quicSettings"} {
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
		if strings.TrimSpace(strOf(ks["seed"])) != "" {
			return NewError(CodeXrayForbiddenKey, "key", "kcpSettings.seed")
		}
		if hdr := mapOf(ks["header"]); hdr != nil && normKCPHeaderType(strOf(hdr["type"])) != "" {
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
	case "h2", "http", "quic":
		return true
	}
	return false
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
