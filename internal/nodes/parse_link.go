package nodes

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// maxLinkBytes — предел длины одной ссылки (T-145-01).
const maxLinkBytes = 8192

// ParseLink разбирает share-ссылку в узел. Любая ошибка — *SourceError; текст
// ссылки в ошибку не попадает: он содержит секреты.
func ParseLink(line string) (Node, error) {
	line = strings.TrimSpace(line)
	scheme, _, ok := strings.Cut(line, "://")
	if !ok || scheme == "" {
		if len(line) > maxLinkBytes {
			return Node{}, NewError(CodeTooLarge)
		}
		return Node{}, NewError(CodeUnrecognized)
	}
	scheme = strings.ToLower(scheme)
	if !validScheme(scheme) {
		if len(line) > maxLinkBytes {
			return Node{}, NewError(CodeTooLarge)
		}
		return Node{}, NewError(CodeUnrecognized)
	}
	if scheme == "vpn" {
		if len(line) > MaxInputBytes {
			return Node{}, NewError(CodeTooLarge, "unit", "bytes", "limit", itoa(MaxInputBytes))
		}
		res, cloudCfg, _, err := ParseVPN(line, MaxInputBytes)
		if err != nil {
			return Node{}, err
		}
		if cloudCfg != nil {
			return Node{}, NewError(CodeVPNCloudActivationRequired)
		}
		if len(res.Nodes) == 0 {
			return Node{}, NewError(CodeVPNMissingClientConfig)
		}
		if len(res.Nodes) > 1 {
			return Node{}, NewError(CodeEditSingleNode)
		}
		return res.Nodes[0], nil
	}
	if len(line) > maxLinkBytes {
		return Node{}, NewError(CodeTooLarge)
	}

	var (
		n   Node
		err error
	)
	switch scheme {
	case "vless":
		n, err = parseVless(line)
	case "vmess":
		n, err = parseVmess(line)
	case "trojan":
		n, err = parseTrojan(line)
	case "ss":
		n, err = parseShadowsocks(line)
	case "hysteria2", "hy2":
		n, err = parseHysteria(line, "hysteria2")
	case "hysteria":
		n, err = parseHysteria(line, "hysteria")
	case "tuic":
		n, err = parseTUIC(line)
	case "anytls":
		n, err = parseAnyTLS(line)
	case "ssr", "ssd":
		return Node{}, NewError(CodeSSRRemoved, "scheme", scheme)
	case "socks", "socks5":
		n, err = parseSocksHTTP(line, "socks")
	case "http", "http-proxy":
		n, err = parseSocksHTTP(line, "http")
	case "wireguard", "wg", "awg":
		n, err = parseWireGuard(line)
	default:
		return Node{}, NewError(CodeUnknownScheme, "scheme", scheme)
	}
	if err != nil {
		return Node{}, err
	}
	n.Origin = OriginLink
	n.Format = "link"
	n.Text = line
	return n, nil
}

func validScheme(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '+' && r != '.' && r != '-' {
			return false
		}
	}
	return true
}

// splitFragment отделяет имя узла (фрагмент после #) от тела ссылки. Имя
// декодируется вручную: битая процентная последовательность в имени не должна
// ронять разбор всей ссылки.
func splitFragment(line string) (body, name string) {
	body, frag, found := strings.Cut(line, "#")
	if !found {
		return line, ""
	}
	if dec, err := url.PathUnescape(frag); err == nil {
		return body, dec
	}
	return body, frag
}

// linkURL разбирает тело ссылки и возвращает адрес и порт.
func linkURL(body string) (*url.URL, string, int, error) {
	u, err := url.Parse(body)
	if err != nil {
		return nil, "", 0, NewError(CodeUnrecognized)
	}
	host := u.Hostname()
	port, err := strconv.Atoi(u.Port())
	if host == "" || err != nil || port < 1 || port > 65535 {
		return nil, "", 0, NewError(CodeUnrecognized)
	}
	return u, host, port, nil
}

// lowerQuery приводит имена параметров к нижнему регистру детерминированно
// (исходные ключи сортируются лексикографически перед приведением к нижнему
// регистру, чтобы при дубликатах вроде sni/SNI выбор не зависел от порядка map).
func lowerQuery(q url.Values) map[string]string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]string, len(q))
	for _, rawKey := range keys {
		v := q[rawKey]
		if len(v) == 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(rawKey))
		val := strings.TrimSpace(v[0])
		if cur, dup := out[k]; !dup || (cur == "" && val != "") {
			out[k] = val
		}
	}
	return out
}

// queryInsecure проверяет все распространённые флаги отключения проверки
// сертификата TLS в параметрах share-ссылок.
func queryInsecure(q map[string]string) bool {
	for _, k := range []string{"allow_insecure", "allowinsecure", "insecure", "skip-cert-verify", "skip_cert_verify"} {
		if truthy(q[k]) {
			return true
		}
	}
	return false
}

// pick возвращает первое непустое значение из перечисленных параметров.
func pick(q map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := q[k]; v != "" {
			return v
		}
	}
	return ""
}

func truthy(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func splitList(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// normNetwork приводит имя транспорта к каноническому виду.
func normNetwork(s string) string {
	switch s = strings.ToLower(strings.TrimSpace(s)); s {
	case "", "raw", "tcp":
		return "tcp"
	case "splithttp":
		return "xhttp"
	case "mkcp":
		return "kcp"
	}
	return s
}

// applyStream переносит транспорт и TLS/Reality из параметров ссылки в узел.
func applyStream(n *Node, q map[string]string, defaultSecurity string) error {
	n.Transport.Network = normNetwork(q["type"])
	n.Transport.Path = q["path"]
	n.Transport.Host = q["host"]
	n.Transport.ServiceName = pick(q, "servicename", "service_name")
	n.Transport.Mode = q["mode"]
	n.Transport.HeaderType = pick(q, "headertype", "header_type")
	if n.Transport.Network == "kcp" {
		n.Transport.HeaderType = normKCPHeaderType(n.Transport.HeaderType)
		if n.Transport.Path == "" {
			n.Transport.Path = q["seed"]
		}
	}
	if extra := q["extra"]; extra != "" {
		dec := json.NewDecoder(bytes.NewReader([]byte(extra)))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			return NewError(CodeJSONError, "field", "extra")
		}
		n.Transport.XHTTP = m
	}

	security := strings.ToLower(q["security"])
	if security == "" {
		security = defaultSecurity
	}
	tls := &TLS{
		Enabled:     true,
		SNI:         pick(q, "sni", "peer", "servername"),
		ALPN:        splitList(q["alpn"]),
		Fingerprint: q["fp"],
		Insecure:    queryInsecure(q),
		PinSHA256:   splitList(pick(q, "pcs", "pinsha256", "pin_sha256")),
	}
	applyQueryECH(tls, q["ech"])
	switch security {
	case "tls":
		n.TLS = tls
	case "xtls":
		tls.LegacyXTLS = true
		n.TLS = tls
	case "reality":
		n.TLS = tls
		n.Reality = &Reality{PublicKey: strings.TrimSpace(q["pbk"]), ShortID: q["sid"], SpiderX: q["spx"]}
	}
	return nil
}

// applyQueryECH разбирает параметр ech из share-ссылки: доменное имя попадает в
// ECHQueryServerName, base64/Xray-строка (в том числе domain+https://...) — в ECHConfig.
func applyQueryECH(t *TLS, raw string) {
	if t == nil {
		return
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return
	}
	switch strings.ToLower(s) {
	case "0", "false", "no", "off", "none":
		return
	}
	t.ECHEnabled = true
	if truthy(s) {
		return
	}
	if strings.Contains(s, "://") {
		if before, after, ok := strings.Cut(s, " "); ok && isECHDomainName(strings.TrimSpace(before)) && strings.Contains(after, "://") {
			s = strings.TrimSpace(before) + "+" + strings.TrimSpace(after)
		}
		t.ECHConfig = s
		return
	}
	if isECHDomainName(s) {
		t.ECHQueryServerName = s
		return
	}
	// В net/url.ParseQuery неэкранированный '+' в base64 превращается в пробел.
	if strings.Contains(s, " ") {
		if fixed := strings.ReplaceAll(s, " ", "+"); func() bool { _, err := decodeBase64Any(fixed); return err == nil }() {
			t.ECHConfig = fixed
			return
		}
	}
	t.ECHConfig = s
}

func isECHDomainName(s string) bool {
	if !strings.Contains(s, ".") || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func defaultName(host string, port int) string {
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func parseVless(line string) (Node, error) {
	body, name := splitFragment(line)
	u, host, port, err := linkURL(body)
	if err != nil {
		return Node{}, err
	}
	if u.User == nil || u.User.Username() == "" {
		return Node{}, NewError(CodeUnrecognized)
	}
	q := lowerQuery(u.Query())
	n := Node{
		Name:           name,
		Protocol:       "vless",
		Host:           host,
		Port:           port,
		UUID:           u.User.Username(),
		Flow:           q["flow"],
		Encryption:     q["encryption"],
		PacketEncoding: pick(q, "packetencoding", "packet_encoding"),
	}
	if n.Encryption == "" {
		n.Encryption = "none"
	}
	if n.Name == "" {
		n.Name = defaultName(host, port)
	}
	if err := applyStream(&n, q, ""); err != nil {
		return Node{}, err
	}
	if isLegacyXTLSFlow(n.Flow) {
		if n.TLS == nil {
			n.TLS = &TLS{}
		}
		n.TLS.LegacyXTLS = true
	}
	return n, nil
}

// decodeBase64Any пробует четыре варианта base64: со значением и без
// заполнения, стандартный и URL-алфавит.
func decodeBase64Any(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	var lastErr error
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding,
	} {
		data, err := enc.DecodeString(s)
		if err == nil {
			return data, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// jsonString приводит значение из JSON к строке (vmess-ссылки пишут числа и
// строкой, и числом).
func jsonString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		if x {
			return "true"
		}
	}
	return ""
}

func parseVmess(line string) (Node, error) {
	body, _ := splitFragment(line)
	_, payload, _ := strings.Cut(body, "://")
	data, err := decodeBase64Any(payload)
	if err != nil {
		return Node{}, NewError(CodeBadBase64)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return Node{}, NewError(CodeJSONError)
	}
	host := strings.TrimSpace(jsonString(m["add"]))
	port, perr := strconv.Atoi(jsonString(m["port"]))
	id := jsonString(m["id"])
	if host == "" || perr != nil || port < 1 || port > 65535 || id == "" {
		return Node{}, NewError(CodeUnrecognized)
	}
	aid, _ := strconv.Atoi(jsonString(m["aid"]))
	n := Node{
		Name:     jsonString(m["ps"]),
		Protocol: "vmess",
		Host:     host,
		Port:     port,
		UUID:     id,
		AlterID:  aid,
		Security: orDefault(jsonString(m["scy"]), "auto"),
	}
	if n.Name == "" {
		n.Name = defaultName(host, port)
	}
	tr := &n.Transport
	tr.Network = normNetwork(jsonString(m["net"]))
	tr.Host = jsonString(m["host"])
	typ := jsonString(m["type"])
	if typ == "none" {
		typ = ""
	}
	switch tr.Network {
	case "grpc":
		tr.ServiceName = jsonString(m["path"])
		tr.Mode = typ
	case "xhttp":
		tr.Path = jsonString(m["path"])
		tr.Mode = typ
		if extra, has := m["extra"]; has && extra != nil {
			switch ex := extra.(type) {
			case map[string]any:
				if len(ex) > 0 {
					tr.XHTTP = deepCopyMap(ex)
				}
			case string:
				if s := strings.TrimSpace(ex); s != "" {
					dec := json.NewDecoder(bytes.NewReader([]byte(s)))
					dec.UseNumber()
					var em map[string]any
					if err := dec.Decode(&em); err != nil {
						return Node{}, NewError(CodeJSONError, "field", "extra")
					}
					tr.XHTTP = em
				}
			}
		}
	case "kcp":
		tr.Path = jsonString(m["path"])
		tr.HeaderType = normKCPHeaderType(typ)
	default:
		tr.Path = jsonString(m["path"])
		tr.HeaderType = typ
	}
	if strings.EqualFold(jsonString(m["tls"]), "tls") {
		vmQ := map[string]string{
			"allow_insecure":   jsonString(m["allow_insecure"]),
			"allowinsecure":    orDefault(jsonString(m["allowInsecure"]), jsonString(m["allowinsecure"])),
			"insecure":         jsonString(m["insecure"]),
			"skip-cert-verify": jsonString(m["skip-cert-verify"]),
			"skip_cert_verify": jsonString(m["skip_cert_verify"]),
		}
		n.TLS = &TLS{
			Enabled:     true,
			SNI:         orDefault(jsonString(m["sni"]), tr.Host),
			ALPN:        splitList(jsonString(m["alpn"])),
			Fingerprint: jsonString(m["fp"]),
			Insecure:    queryInsecure(vmQ),
		}
		applyQueryECH(n.TLS, jsonString(m["ech"]))
	}
	return n, nil
}

// userPassword возвращает userinfo ссылки целиком: пароль может содержать ":".
func userPassword(u *url.URL) string {
	if u.User == nil {
		return ""
	}
	pw := u.User.Username()
	if p, ok := u.User.Password(); ok {
		pw += ":" + p
	}
	return pw
}

func parseTrojan(line string) (Node, error) {
	body, name := splitFragment(line)
	u, host, port, err := linkURL(body)
	if err != nil {
		return Node{}, err
	}
	pw := userPassword(u)
	if pw == "" {
		return Node{}, NewError(CodeUnrecognized)
	}
	n := Node{Name: name, Protocol: "trojan", Host: host, Port: port, Password: pw}
	if n.Name == "" {
		n.Name = defaultName(host, port)
	}
	if err := applyStream(&n, lowerQuery(u.Query()), "tls"); err != nil {
		return Node{}, err
	}
	return n, nil
}

func parseShadowsocks(line string) (Node, error) {
	body, name := splitFragment(line)
	_, rest, _ := strings.Cut(body, "://")
	rest, query, _ := strings.Cut(rest, "?")
	rest = strings.TrimSuffix(rest, "/")

	var creds, hostport string
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		// SIP002: userinfo@host:port, userinfo — base64(method:password) или открытый текст.
		ui, err := url.PathUnescape(rest[:at])
		if err != nil {
			return Node{}, NewError(CodeUnrecognized)
		}
		creds, hostport = ui, rest[at+1:]
		if !strings.Contains(creds, ":") {
			data, err := decodeBase64Any(creds)
			if err != nil {
				return Node{}, NewError(CodeBadBase64)
			}
			creds = string(data)
		}
	} else {
		// Старый формат: base64(method:password@host:port).
		data, err := decodeBase64Any(rest)
		if err != nil {
			return Node{}, NewError(CodeBadBase64)
		}
		at := strings.LastIndex(string(data), "@")
		if at < 0 {
			return Node{}, NewError(CodeUnrecognized)
		}
		creds, hostport = string(data[:at]), string(data[at+1:])
	}
	method, password, ok := strings.Cut(creds, ":")
	if !ok || method == "" {
		return Node{}, NewError(CodeUnrecognized)
	}
	if isRemovedStreamSSCipher(method) {
		return Node{}, NewError(CodeSSCipherRemoved, "type", method)
	}
	host, portStr, err := net.SplitHostPort(hostport)
	port, perr := strconv.Atoi(portStr)
	if err != nil || perr != nil || host == "" || port < 1 || port > 65535 {
		return Node{}, NewError(CodeUnrecognized)
	}
	n := Node{Name: name, Protocol: "shadowsocks", Host: host, Port: port, Method: method, Password: password}
	if n.Name == "" {
		n.Name = defaultName(host, port)
	}
	if q, err := url.ParseQuery(query); err == nil {
		if plugin := q.Get("plugin"); plugin != "" {
			parts := strings.Split(plugin, ";")
			n.Plugin = parts[0]
			if len(parts) > 1 {
				n.PluginOpts = make(map[string]any, len(parts)-1)
				for _, p := range parts[1:] {
					if p == "" {
						continue
					}
					if k, v, found := strings.Cut(p, "="); found {
						n.PluginOpts[k] = v
					} else {
						n.PluginOpts[k] = true
					}
				}
			}
		}
	}
	return n, nil
}

// hyPortsRE находит список портов вида host:443,10000-20000 в адресе.
var hyPortsRE = regexp.MustCompile(`^([A-Za-z0-9]+://(?:[^@/?#]*@)?)(\[[^\]]+\]|[^/?#:\[\]]+):(\d+)((?:[,-]\d+)+)`)

func parseHysteria(line, protocol string) (Node, error) {
	body, name := splitFragment(line)
	ports := ""
	if m := hyPortsRE.FindStringSubmatch(body); m != nil {
		ports = m[3] + m[4]
		body = m[1] + m[2] + ":" + m[3] + body[len(m[0]):]
	}
	u, host, port, err := linkURL(body)
	if err != nil {
		return Node{}, err
	}
	q := lowerQuery(u.Query())
	pw := userPassword(u)
	if pw == "" {
		pw = pick(q, "auth", "auth_str", "auth-str", "password")
	}
	n := Node{
		Name:     name,
		Protocol: protocol,
		Host:     host,
		Port:     port,
		Password: pw,
		Hy2: &Hysteria2{
			Obfs:         q["obfs"],
			ObfsPassword: pick(q, "obfs-password", "obfs_password", "obfs-pass", "obfsparam", "obfs_param"),
			Up:           pick(q, "up", "upmbps", "up_mbps"),
			Down:         pick(q, "down", "downmbps", "down_mbps"),
			Ports:        orDefault(pick(q, "mport", "ports"), ports),
		},
		TLS: &TLS{
			Enabled:   true,
			SNI:       pick(q, "sni", "peer"),
			ALPN:      splitList(q["alpn"]),
			Insecure:  queryInsecure(q),
			PinSHA256: splitList(pick(q, "pinsha256", "pin_sha256")),
		},
	}
	applyQueryECH(n.TLS, q["ech"])
	if n.Name == "" {
		n.Name = defaultName(host, port)
	}
	return n, nil
}

func parseTUIC(line string) (Node, error) {
	body, name := splitFragment(line)
	u, host, port, err := linkURL(body)
	if err != nil {
		return Node{}, err
	}
	if u.User == nil || u.User.Username() == "" {
		return Node{}, NewError(CodeUnrecognized)
	}
	uuid := u.User.Username()
	pw, hasPass := u.User.Password()
	if !hasPass {
		// В ссылках tuic://uuid%3Apass@host двоеточие экранировано, и net/url
		// отдаёт всю пару в Username() уже после процентного декодирования.
		if id, p, ok := strings.Cut(uuid, ":"); ok {
			uuid, pw = id, p
		}
	}
	if uuid == "" {
		return Node{}, NewError(CodeUnrecognized)
	}
	q := lowerQuery(u.Query())
	n := Node{
		Name:     name,
		Protocol: "tuic",
		Host:     host,
		Port:     port,
		UUID:     uuid,
		Password: pw,
		TUIC: &TUIC{
			CongestionControl: pick(q, "congestion_control", "congestion-control", "congestion", "congestion_controller"),
			UDPRelayMode:      pick(q, "udp_relay_mode", "udp-relay-mode"),
			ReduceRTT:         truthy(pick(q, "reduce_rtt", "reduce-rtt")),
		},
		TLS: &TLS{
			Enabled:   true,
			SNI:       pick(q, "sni", "peer"),
			ALPN:      splitList(q["alpn"]),
			Insecure:  queryInsecure(q),
			PinSHA256: splitList(pick(q, "pinsha256", "pin_sha256")),
		},
	}
	applyQueryECH(n.TLS, q["ech"])
	if n.Name == "" {
		n.Name = defaultName(host, port)
	}
	return n, nil
}

// parseAnyTLS разбирает URI anytls://[password@]host[:port]/?sni=...&insecure=1&fp=...&alpn=...&ech=...#Name.
// При опущенном порте используется 443; литеральный IP в sni игнорируется (RFC 6066 / anytls-go).
func parseAnyTLS(line string) (Node, error) {
	body, name := splitFragment(line)
	u, err := url.Parse(body)
	if err != nil {
		return Node{}, NewError(CodeUnrecognized)
	}
	host := u.Hostname()
	if host == "" {
		return Node{}, NewError(CodeUnrecognized)
	}
	port := 443
	if ps := u.Port(); ps != "" {
		p, perr := strconv.Atoi(ps)
		if perr != nil || p < 1 || p > 65535 {
			return Node{}, NewError(CodeUnrecognized)
		}
		port = p
	}
	q := lowerQuery(u.Query())
	sni := pick(q, "sni", "peer", "servername")
	if net.ParseIP(strings.Trim(sni, "[]")) != nil {
		sni = ""
	}
	tls := &TLS{
		Enabled:     true,
		SNI:         sni,
		ALPN:        splitList(q["alpn"]),
		Fingerprint: q["fp"],
		Insecure:    queryInsecure(q),
		PinSHA256:   splitList(pick(q, "pcs", "pinsha256", "pin_sha256")),
	}
	applyQueryECH(tls, q["ech"])
	n := Node{
		Name:     name,
		Protocol: "anytls",
		Host:     host,
		Port:     port,
		Password: userPassword(u),
		TLS:      tls,
	}
	check := intOf(pick(q, "idle_session_check_interval", "idle-session-check-interval"))
	timeout := intOf(pick(q, "idle_session_timeout", "idle-session-timeout"))
	minIdle := intOf(pick(q, "min_idle_session", "min-idle-session"))
	if check > 0 || timeout > 0 || minIdle > 0 {
		n.AnyTLS = &AnyTLSOpts{
			IdleSessionCheckInterval: check,
			IdleSessionTimeout:       timeout,
			MinIdleSession:           minIdle,
		}
	}
	if n.Name == "" {
		n.Name = defaultName(host, port)
	}
	return n, nil
}

func parseSocksHTTP(line, protocol string) (Node, error) {
	body, name := splitFragment(line)
	u, host, port, err := linkURL(body)
	if err != nil {
		return Node{}, err
	}
	n := Node{Name: name, Protocol: protocol, Host: host, Port: port}
	if u.User != nil {
		user := u.User.Username()
		pass, hasPass := u.User.Password()
		if !hasPass && user != "" {
			// socks://base64(user:pass)@host:port
			if data, err := decodeBase64Any(user); err == nil {
				if du, dp, ok := strings.Cut(string(data), ":"); ok {
					user, pass = du, dp
				}
			}
		}
		n.UUID, n.Password = user, pass
	}
	if n.Name == "" {
		n.Name = defaultName(host, port)
	}
	return n, nil
}

// parseWGKey проверяет 32-байтовый ключ WireGuard/AmneziaWG в любом варианте
// base64 (Std/URL, с '=' и без) и нормализует его к 44-символьному StdEncoding.
func parseWGKey(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	b, err := decodeBase64Any(s)
	if err != nil && strings.Contains(s, " ") {
		// В net/url.ParseQuery неэкранированный '+' превращается в пробел.
		b, err = decodeBase64Any(strings.ReplaceAll(s, " ", "+"))
	}
	if err != nil || len(b) != 32 {
		return "", false
	}
	return base64.StdEncoding.EncodeToString(b), true
}

// awgQueryKeys — полный список нормализованных имён query-параметров AWG 1.0–3.1.
var awgQueryKeys = []string{
	"jc", "jmin", "jmax",
	"s1", "s2", "s3", "s4",
	"h1", "h2", "h3", "h4",
	"i1", "i2", "i3", "i4", "i5",
	"j1", "j2", "j3", "itime",
	"version", "protocolversion",
	"contentpaddingaddition", "cpa",
	"randomtrailers", "disablecookies",
	"rekeyaftertime", "rekey",
	"rekeytimeout", "rejectaftertime",
	"keepalivetimeout", "maxhandshakeattempts",
}

func normalizeWGLinkQuery(rawQ url.Values) map[string]string {
	keys := make([]string, 0, len(rawQ))
	for k := range rawQ {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	q := make(map[string]string, len(rawQ))
	for _, rawKey := range keys {
		v := rawQ[rawKey]
		if len(v) == 0 {
			continue
		}
		k := normAWGKey(rawKey)
		val := strings.TrimSpace(v[0])
		if cur, dup := q[k]; !dup || (cur == "" && val != "") {
			q[k] = val
		}
	}
	return q
}

func parseWGLinkKeys(u *url.URL, q map[string]string) (privNorm, pubNorm, pskNorm string, err error) {
	priv := ""
	if u.User != nil {
		priv = u.User.Username()
	}
	if priv == "" {
		priv = pick(q, "privatekey", "secretkey")
	}
	pub := pick(q, "publickey", "peerpublickey")
	if priv == "" || pub == "" {
		return "", "", "", NewError(CodeWGMissingKey)
	}
	var okPriv, okPub bool
	privNorm, okPriv = parseWGKey(priv)
	pubNorm, okPub = parseWGKey(pub)
	if !okPriv || !okPub {
		return "", "", "", NewError(CodeUnrecognized)
	}
	if psk := pick(q, "presharedkey", "psk"); psk != "" {
		var okPSK bool
		pskNorm, okPSK = parseWGKey(psk)
		if !okPSK {
			return "", "", "", NewError(CodeUnrecognized)
		}
	}
	return privNorm, pubNorm, pskNorm, nil
}

func parseNonNegWGInt(raw string) (int, bool) {
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

func applyWGLinkOptions(wg *WireGuard, q map[string]string) error {
	if mtu := q["mtu"]; mtu != "" {
		v, ok := parseNonNegWGInt(mtu)
		if !ok {
			return NewError(CodeUnrecognized)
		}
		wg.MTU = v
	}
	if ka := pick(q, "persistentkeepalive", "keepalive"); ka != "" {
		v, ok := parseWGKeepAlive(ka)
		if !ok {
			return NewError(CodeUnrecognized)
		}
		wg.KeepAlive = v
	}
	if v := q["remotednsresolve"]; v != "" {
		b, err := parseBoolValue(v)
		if err != nil {
			return NewError(CodeUnrecognized)
		}
		wg.RemoteDNSResolve = b
	}
	if v := q["refreshserveripinterval"]; v != "" {
		n, ok := parseNonNegWGInt(v)
		if !ok {
			return NewError(CodeUnrecognized)
		}
		wg.RefreshServerIPInterval = n
	}
	for _, r := range splitList(q["reserved"]) {
		v, err := strconv.Atoi(r)
		if err != nil || v < 0 || v > 255 {
			return NewError(CodeUnrecognized)
		}
		wg.Reserved = append(wg.Reserved, v)
	}
	return nil
}

func applyWGLinkAWG(wg *WireGuard, q map[string]string) error {
	awg := &AWGOptions{RawOptions: map[string]any{}}
	if hpk := q["headerprotectionkey"]; hpk != "" {
		hpkNorm, ok := parseWGKey(hpk)
		if !ok {
			return NewError(CodeUnrecognized)
		}
		awg.HeaderProtectionKey = hpkNorm
	}
	for _, k := range awgQueryKeys {
		if val := q[k]; val != "" && !awg.Set(k, val) {
			return NewError(CodeUnrecognized)
		}
	}
	if !awg.IsEmpty() {
		wg.AWGVersion = InferAWGVersion(awg)
		opt := awgOptionsMap(awg, wg.AWGVersion)
		if conflict := ValidateAWGConflict(opt, awg.Version); conflict != nil {
			return conflict
		}
		wg.AWG = opt
	}
	return nil
}

func parseWireGuard(line string) (Node, error) {
	body, name := splitFragment(line)
	u, host, port, err := linkURL(body)
	if err != nil {
		return Node{}, err
	}
	q := normalizeWGLinkQuery(u.Query())
	privNorm, pubNorm, pskNorm, err := parseWGLinkKeys(u, q)
	if err != nil {
		return Node{}, err
	}
	wg := &WireGuard{
		PrivateKey:           privNorm,
		PeerPublicKey:        pubNorm,
		PreSharedKey:         pskNorm,
		Address:              splitList(pick(q, "address", "ip")),
		DNS:                  splitList(q["dns"]),
		AllowedIPs:           splitList(q["allowedips"]),
		IPStack:              q["ipstack"],
		CongestionController: q["congestioncontroller"],
	}
	if err := applyWGLinkOptions(wg, q); err != nil {
		return Node{}, err
	}
	if err := applyWGLinkAWG(wg, q); err != nil {
		return Node{}, err
	}

	n := Node{Name: name, Protocol: "wireguard", Host: host, Port: port, WG: wg}
	if n.Name == "" {
		n.Name = TunnelPeerName(host, 0, 1, n.IsAWG())
	}
	return n, nil
}
