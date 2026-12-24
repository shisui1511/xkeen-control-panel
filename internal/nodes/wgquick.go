package nodes

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// wgQuickOnly содержит ключи интерфейса, которые не относятся к туннелю клиента.
// Их наличие не превращает обычный WireGuard в AmneziaWG.
var wgQuickOnly = map[string]bool{
	"table": true, "preup": true, "postup": true, "predown": true, "postdown": true,
	"saveconfig": true, "listenport": true, "fwmark": true,
}

var wgQuickClashKey = regexp.MustCompile(`(?m)^(?:proxies|proxy-providers):`)

// ParseWgQuickConf разбирает один блок [Interface] с его секциями [Peer].
// Для нескольких интерфейсов и диагностики по строкам используется ParseWG.
func ParseWgQuickConf(content string) ([]Node, error) {
	peers, err := parseWgQuickPeers(content)
	if err != nil {
		return nil, err
	}
	out := make([]Node, 0, len(peers))
	for i, peer := range peers {
		host, portText, err := net.SplitHostPort(peer.Endpoint)
		port, portErr := strconv.Atoi(portText)
		if err != nil || portErr != nil || host == "" || port < 1 || port > 65535 {
			return nil, fmt.Errorf("wg-quick conf: peer #%d has invalid Endpoint", i+1)
		}
		wg := &WireGuard{
			PrivateKey:              normWGKeyStdBase64(peer.PrivateKey),
			PeerPublicKey:           normWGKeyStdBase64(peer.PublicKey),
			PreSharedKey:            normWGKeyStdBase64(peer.PreSharedKey),
			Address:                 peer.Address,
			DNS:                     peer.DNS,
			MTU:                     peer.MTU,
			AllowedIPs:              peer.AllowedIPs,
			KeepAlive:               peer.KeepAlive,
			IPStack:                 peer.IPStack,
			CongestionController:    peer.CongestionController,
			RemoteDNSResolve:        peer.RemoteDNSResolve,
			RefreshServerIPInterval: peer.RefreshServerIPInterval,
			AWGVersion:              InferAWGVersion(peer.AWG),
		}
		if !peer.AWG.IsEmpty() {
			opt := awgOptionsMap(peer.AWG, wg.AWGVersion)
			if conflict := ValidateAWGConflict(opt, peer.AWG.Version); conflict != nil {
				return nil, conflict
			}
			wg.AWG = opt
		}
		isAWG := len(wg.AWG) > 0 || strings.TrimSpace(wg.AWGVersion) != ""
		out = append(out, Node{
			Name:     orDefault(peer.Name, TunnelPeerName(host, i, len(peers), isAWG)),
			Protocol: "wireguard",
			Host:     host,
			Port:     port,
			WG:       wg,
			Origin:   OriginWGConf,
			Text:     content,
			Format:   "wg",
		})
	}
	return out, nil
}

// TunnelPeerName строит дефолтное имя безымянного пира WireGuard/AmneziaWG:
// "AmneziaWG-<host>" при isAWG == true и "WireGuard-<host>" иначе
// (с суффиксом "-<index+1>" при total > 1).
func TunnelPeerName(host string, index, total int, isAWG bool) string {
	name := "WireGuard"
	if isAWG {
		name = "AmneziaWG"
	}
	if host != "" {
		name += "-" + host
	}
	if total > 1 {
		name += "-" + strconv.Itoa(index+1)
	}
	return name
}

// WgQuickPeerName строит имя для обычного пира WireGuard без комментария.
func WgQuickPeerName(host string, index, total int) string {
	return TunnelPeerName(host, index, total, false)
}

func parseWGKeepAliveInt(v int64) (int, bool) {
	if v < 0 || v > 65535 {
		return 0, false
	}
	return int(v), true
}

func parseWGKeepAliveString(raw string) (int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, true
	}
	if loStr, hiStr, ok := strings.Cut(s, "-"); ok {
		lo, err1 := strconv.Atoi(strings.TrimSpace(loStr))
		hi, err2 := strconv.Atoi(strings.TrimSpace(hiStr))
		if err1 != nil || err2 != nil || lo < 1 || hi < lo || hi > 65535 {
			return 0, false
		}
		return lo, true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 65535 {
		return 0, false
	}
	return n, true
}

// parseWGKeepAlive разбирает PersistentKeepalive (число, целую строку или
// диапазон "A-B" вида "25-35" из amnezia-client 5.1.x). Для диапазона
// 1 <= A <= B <= 65535 возвращает нижнюю границу A; для nil/""/0 — (0, true).
func parseWGKeepAlive(raw any) (int, bool) {
	switch v := raw.(type) {
	case nil:
		return 0, true
	case int:
		return parseWGKeepAliveInt(int64(v))
	case int64:
		return parseWGKeepAliveInt(v)
	case uint64:
		if v > 65535 {
			return 0, false
		}
		return int(v), true
	case float64:
		n := int64(v)
		if float64(n) != v {
			return 0, false
		}
		return parseWGKeepAliveInt(n)
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return parseWGKeepAliveInt(i)
		}
		return 0, false
	case string:
		return parseWGKeepAliveString(v)
	default:
		return 0, false
	}
}

// WgQuickPeer содержит параметры пира, включая общие настройки интерфейса.
type WgQuickPeer struct {
	Name                    string
	Endpoint                string
	PrivateKey              string
	PublicKey               string
	PreSharedKey            string
	Address                 []string
	DNS                     []string
	MTU                     int
	AllowedIPs              []string
	KeepAlive               int
	IPStack                 string
	CongestionController    string
	RemoteDNSResolve        bool
	RefreshServerIPInterval int
	AWG                     *AWGOptions
}

func validWgQuickKey(key string) bool {
	b, err := decodeBase64Any(key)
	return err == nil && len(b) == 32
}

// normWGKeyStdBase64 приводит 32-байтовый ключ WireGuard/AWG (в том числе
// URL-safe или без выравнивания '=') к каноническому 44-символьному
// base64.StdEncoding, которого требует Mihomo (adapter/outbound/wireguard.go).
func normWGKeyStdBase64(key string) string {
	s := strings.TrimSpace(key)
	if s == "" {
		return ""
	}
	b, err := decodeBase64Any(s)
	if err != nil || len(b) != 32 {
		return s
	}
	return base64.StdEncoding.EncodeToString(b)
}

// LooksLikeWgQuickConf возвращает true, если содержимое напоминает wg-quick .conf конфигурацию.
func LooksLikeWgQuickConf(content string) bool {
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "{") {
		return false
	}
	if !strings.HasPrefix(trimmed, "[") && wgQuickClashKey.MatchString(trimmed) {
		return false
	}
	lower := strings.ToLower(trimmed)
	if !strings.Contains(lower, "[interface]") {
		return false
	}
	return strings.Contains(lower, "privatekey") ||
		strings.Contains(lower, "address") ||
		strings.Contains(lower, "[peer]") ||
		strings.Contains(lower, "endpoint") ||
		strings.Contains(lower, "jc") ||
		strings.Contains(lower, "s1")
}

// AWGOptions содержит параметры обфускации протокола AmneziaWG (1.0/1.5/2.0/3.1).
type AWGOptions struct {
	Jc                     *int   `json:"jc,omitempty"`
	Jmin                   *int   `json:"jmin,omitempty"`
	Jmax                   *int   `json:"jmax,omitempty"`
	S1                     *int   `json:"s1,omitempty"`
	S2                     *int   `json:"s2,omitempty"`
	S3                     *int   `json:"s3,omitempty"`
	S4                     *int   `json:"s4,omitempty"`
	H1                     string `json:"h1,omitempty"` // число или min-max
	H2                     string `json:"h2,omitempty"`
	H3                     string `json:"h3,omitempty"`
	H4                     string `json:"h4,omitempty"`
	Version                string `json:"version,omitempty"`
	HeaderProtectionKey    string `json:"header_protection_key,omitempty"`
	I1                     string `json:"i1,omitempty"` // uppercase
	I2                     string `json:"i2,omitempty"`
	I3                     string `json:"i3,omitempty"`
	I4                     string `json:"i4,omitempty"`
	I5                     string `json:"i5,omitempty"`
	ContentPaddingAddition string `json:"content_padding_addition,omitempty"` // число или min-max
	RandomTrailers         *bool  `json:"random_trailers,omitempty"`
	DisableCookies         *bool  `json:"disable_cookies,omitempty"`
	RekeyAfterTime         string `json:"rekey_after_time,omitempty"` // число или min-max
	// AWG 1.5 fields
	J1    string `json:"j1,omitempty"` // CPS-выражение или число
	J2    string `json:"j2,omitempty"`
	J3    string `json:"j3,omitempty"`
	Itime *int   `json:"itime,omitempty"`
	// AWG 3.1 timing fields (UintRange: число или min-max)
	RekeyTimeout         string                 `json:"rekey_timeout,omitempty"`
	RejectAfterTime      string                 `json:"reject_after_time,omitempty"`
	KeepaliveTimeout     string                 `json:"keepalive_timeout,omitempty"`
	MaxHandshakeAttempts string                 `json:"max_handshake_attempts,omitempty"`
	RawOptions           map[string]interface{} `json:"raw_options,omitempty"`
}

// Clone возвращает глубокую копию AWGOptions.
func (o *AWGOptions) Clone() *AWGOptions {
	if o == nil {
		return nil
	}
	res := *o
	if o.Jc != nil {
		v := *o.Jc
		res.Jc = &v
	}
	if o.Jmin != nil {
		v := *o.Jmin
		res.Jmin = &v
	}
	if o.Jmax != nil {
		v := *o.Jmax
		res.Jmax = &v
	}
	if o.S1 != nil {
		v := *o.S1
		res.S1 = &v
	}
	if o.S2 != nil {
		v := *o.S2
		res.S2 = &v
	}
	if o.S3 != nil {
		v := *o.S3
		res.S3 = &v
	}
	if o.S4 != nil {
		v := *o.S4
		res.S4 = &v
	}
	if o.RandomTrailers != nil {
		v := *o.RandomTrailers
		res.RandomTrailers = &v
	}
	if o.DisableCookies != nil {
		v := *o.DisableCookies
		res.DisableCookies = &v
	}
	if o.Itime != nil {
		v := *o.Itime
		res.Itime = &v
	}
	if o.RawOptions != nil {
		res.RawOptions = make(map[string]interface{}, len(o.RawOptions))
		for k, v := range o.RawOptions {
			res.RawOptions[k] = v
		}
	}
	return &res
}

// IsEmpty проверяет, задан ли хотя бы один параметр обфускации AWG.
func (o *AWGOptions) IsEmpty() bool {
	if o == nil {
		return true
	}
	return o.Jc == nil && o.Jmin == nil && o.Jmax == nil &&
		o.S1 == nil && o.S2 == nil && o.S3 == nil && o.S4 == nil &&
		o.H1 == "" && o.H2 == "" && o.H3 == "" && o.H4 == "" &&
		o.Version == "" && o.HeaderProtectionKey == "" &&
		o.I1 == "" && o.I2 == "" && o.I3 == "" && o.I4 == "" && o.I5 == "" &&
		o.ContentPaddingAddition == "" && o.RandomTrailers == nil &&
		o.DisableCookies == nil && o.RekeyAfterTime == "" &&
		o.J1 == "" && o.J2 == "" && o.J3 == "" && o.Itime == nil &&
		o.RekeyTimeout == "" && o.RejectAfterTime == "" &&
		o.KeepaliveTimeout == "" && o.MaxHandshakeAttempts == "" &&
		len(o.RawOptions) == 0
}

// WireGuardDialect представляет тип/диалект конфигурации WireGuard/AmneziaWG.
type WireGuardDialect string

const (
	DialectPlain   WireGuardDialect = "plain"
	DialectClassic WireGuardDialect = "classic"
	Dialect15      WireGuardDialect = "1.5"
	Dialect20      WireGuardDialect = "2.0"
	Dialect30      WireGuardDialect = "3.0"
	Dialect31      WireGuardDialect = "3.1"
)

// isAWGHRange возвращает true, если значение H1..H4 задано диапазоном «min-max».
func isAWGHRange(s string) bool {
	s = strings.TrimSpace(s)
	left, right, ok := strings.Cut(s, "-")
	if !ok {
		return false
	}
	left, right = strings.TrimSpace(left), strings.TrimSpace(right)
	if left == "" || right == "" {
		return false
	}
	if _, err := strconv.ParseUint(left, 10, 64); err != nil {
		return false
	}
	if _, err := strconv.ParseUint(right, 10, 64); err != nil {
		return false
	}
	return true
}

func normAWGKey(k string) string {
	return strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(k), "_", ""), "-", ""))
}

var awgV3OnlyStringKeys = map[string]struct{}{
	"headerprotectionkey":    {},
	"contentpaddingaddition": {},
	"cpa":                    {},
	"rekeyaftertime":         {},
	"rekey":                  {},
	"rekeytimeout":           {},
	"rejectaftertime":        {},
	"keepalivetimeout":       {},
	"maxhandshakeattempts":   {},
}

func classifyAWGConflictEntry(k string, v any) (ver string, v3Only, v15Only bool) {
	if v == nil {
		return "", false, false
	}
	nk := normAWGKey(k)
	if nk == "version" || nk == "protocolversion" {
		return strings.TrimSpace(strOf(v)), false, false
	}
	if _, ok := awgV3OnlyStringKeys[nk]; ok {
		return "", strings.TrimSpace(strOf(v)) != "", false
	}
	switch nk {
	case "randomtrailers", "disablecookies":
		_, isBool := v.(bool)
		return "", isBool || strings.TrimSpace(strOf(v)) != "", false
	case "j1", "j2", "j3":
		return "", false, strings.TrimSpace(strOf(v)) != ""
	case "itime":
		return "", false, strings.TrimSpace(strOf(v)) != "" && intOf(v) != 0
	default:
		return "", false, false
	}
}

func classifyAWGVersion(ver string) (explicitV3, explicitPreV3 bool) {
	vl := strings.ToLower(strings.TrimSpace(ver))
	if vl == "" {
		return false, false
	}
	if strings.HasPrefix(vl, "3") || strings.HasPrefix(vl, "v3") {
		return true, false
	}
	for _, p := range []string{"1", "v1", "2", "v2"} {
		if strings.HasPrefix(vl, p) {
			return false, true
		}
	}
	return false, false
}

// ValidateAWGConflict проверяет несовместимую комбинацию параметров AmneziaWG:
// - явная version 3*/v3* ИЛИ любое v3-поле одновременно с v1.5-only (j1..j3, ненулевой itime);
// - явная version 1*/2* одновременно с v3-полями.
func ValidateAWGConflict(opt map[string]any, explicitVer string) *SourceError {
	if len(opt) == 0 && strings.TrimSpace(explicitVer) == "" {
		return nil
	}
	var hasV3Only, hasV15Only bool
	ver := strings.TrimSpace(explicitVer)
	for k, v := range opt {
		ev, v3, v15 := classifyAWGConflictEntry(k, v)
		if ver == "" && ev != "" {
			ver = ev
		}
		hasV3Only = hasV3Only || v3
		hasV15Only = hasV15Only || v15
	}
	explicitV3, explicitPreV3 := classifyAWGVersion(ver)
	if (explicitV3 || hasV3Only) && hasV15Only {
		return NewError(CodeAWGV3Conflict)
	}
	if explicitPreV3 && hasV3Only {
		return NewError(CodeAWGV3Conflict)
	}
	return nil
}

// DetectWireGuardDialect определяет диалект WireGuard/AmneziaWG узла:
//   - "plain": чистый WireGuard без параметров обфускации;
//   - "classic": AmneziaWG 1.0 (Jc, Jmin, Jmax, S1, S2, числовые H1-H4);
//   - "1.5": AmneziaWG 1.5 (I1-I5 или J1-J3 / ненулевой Itime);
//   - "2.0": AmneziaWG 2.0 (S3, S4 или диапазоны min-max в H1-H4);
//   - "3.1": AmneziaWG 3.1 (явная Version 3*/v3* или v3-поля: HeaderProtectionKey,
//     ContentPaddingAddition, RandomTrailers, DisableCookies, RekeyAfterTime,
//     RekeyTimeout, RejectAfterTime, KeepaliveTimeout, MaxHandshakeAttempts).
func DetectWireGuardDialect(awg *AWGOptions) WireGuardDialect {
	if awg.IsEmpty() {
		return DialectPlain
	}

	// Явная версия в AWGOptions (если указана)
	ver := strings.ToLower(strings.TrimSpace(awg.Version))
	if strings.HasPrefix(ver, "3.0") || strings.HasPrefix(ver, "v3.0") {
		if awg.RandomTrailers != nil || awg.DisableCookies != nil {
			return Dialect31
		}
		return Dialect30
	}
	if strings.HasPrefix(ver, "3") || strings.HasPrefix(ver, "v3") {
		return Dialect31
	}
	if strings.HasPrefix(ver, "2") || strings.HasPrefix(ver, "v2") {
		return Dialect20
	}
	if strings.HasPrefix(ver, "1.5") || strings.HasPrefix(ver, "v1.5") {
		return Dialect15
	}
	if strings.HasPrefix(ver, "1") || strings.HasPrefix(ver, "v1") {
		return DialectClassic
	}

	// 1. Параметры диалекта 3.1 (RandomTrailers/DisableCookies — строго 3.1;
	// остальные v3-поля без явной версии относятся к 3.1, оба эмитят version: 3).
	if awg.RandomTrailers != nil || awg.DisableCookies != nil ||
		awg.HeaderProtectionKey != "" ||
		awg.ContentPaddingAddition != "" ||
		awg.RekeyAfterTime != "" ||
		awg.RekeyTimeout != "" ||
		awg.RejectAfterTime != "" ||
		awg.KeepaliveTimeout != "" ||
		awg.MaxHandshakeAttempts != "" {
		return Dialect31
	}

	// 2. Параметры диалекта 2.0 (S3, S4 или диапазоны min-max в H1..H4)
	if awg.S3 != nil || awg.S4 != nil ||
		isAWGHRange(awg.H1) || isAWGHRange(awg.H2) || isAWGHRange(awg.H3) || isAWGHRange(awg.H4) {
		return Dialect20
	}

	// 3. Параметры диалекта 1.5 (I1..I5, J1..J3, ненулевой Itime)
	if awg.I1 != "" || awg.I2 != "" || awg.I3 != "" || awg.I4 != "" || awg.I5 != "" ||
		awg.J1 != "" || awg.J2 != "" || awg.J3 != "" || (awg.Itime != nil && *awg.Itime != 0) {
		return Dialect15
	}

	// 4. Параметры диалекта Classic (1.0)
	if awg.Jc != nil || awg.Jmin != nil || awg.Jmax != nil ||
		awg.S1 != nil || awg.S2 != nil ||
		awg.H1 != "" || awg.H2 != "" || awg.H3 != "" || awg.H4 != "" ||
		awg.Itime != nil || len(awg.RawOptions) > 0 {
		return DialectClassic
	}

	return DialectPlain
}

// InferAWGVersion возвращает заданную или определённую по опциям версию AWG.
func InferAWGVersion(awg *AWGOptions) string {
	if awg.IsEmpty() {
		return ""
	}
	if awg.Version != "" {
		return awg.Version
	}
	switch DetectWireGuardDialect(awg) {
	case Dialect31:
		return "3.1"
	case Dialect30:
		return "3.0"
	case Dialect20:
		return "2.0"
	case Dialect15:
		return "1.5"
	case DialectClassic:
		return "1.0"
	default:
		return ""
	}
}

// parseBoolValue парсит булевы флаги из различных текстовых представлений.
func parseBoolValue(val string) (bool, error) {
	v := strings.ToLower(strings.TrimSpace(val))
	switch v {
	case "1", "true", "yes", "on", "t":
		return true, nil
	case "0", "false", "no", "off", "f":
		return false, nil
	default:
		return strconv.ParseBool(v)
	}
}

// NormalizeAWGInitPacket нормализует значение init packet (I1..I5).
// Если значение содержит CPS-теги генератора (<c>, <b 0x...>, <r N>, <t>), сохраняет исходный регистр,
// иначе приводит hex-строку к верхнему регистру.
func NormalizeAWGInitPacket(val string) string {
	trimmed := strings.TrimSpace(val)
	if strings.Contains(trimmed, "<") {
		return trimmed
	}
	return strings.ToUpper(trimmed)
}

// Set разбирает известный параметр AWG и сообщает, удалось ли его применить.
func (awg *AWGOptions) Set(key, val string) bool {
	if awg == nil {
		return false
	}
	cleanKey := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(key), "_", ""), "-", ""))
	val = strings.TrimSpace(val)

	switch cleanKey {
	case "jc":
		if n, err := strconv.Atoi(val); err == nil {
			awg.Jc = &n
			return true
		}
	case "jmin":
		if n, err := strconv.Atoi(val); err == nil {
			awg.Jmin = &n
			return true
		}
	case "jmax":
		if n, err := strconv.Atoi(val); err == nil {
			awg.Jmax = &n
			return true
		}
	case "s1":
		if n, err := strconv.Atoi(val); err == nil {
			awg.S1 = &n
			return true
		}
	case "s2":
		if n, err := strconv.Atoi(val); err == nil {
			awg.S2 = &n
			return true
		}
	case "s3":
		if n, err := strconv.Atoi(val); err == nil {
			awg.S3 = &n
			return true
		}
	case "s4":
		if n, err := strconv.Atoi(val); err == nil {
			awg.S4 = &n
			return true
		}
	case "h1":
		awg.H1 = val
		return true
	case "h2":
		awg.H2 = val
		return true
	case "h3":
		awg.H3 = val
		return true
	case "h4":
		awg.H4 = val
		return true
	case "i1":
		awg.I1 = NormalizeAWGInitPacket(val)
		return true
	case "i2":
		awg.I2 = NormalizeAWGInitPacket(val)
		return true
	case "i3":
		awg.I3 = NormalizeAWGInitPacket(val)
		return true
	case "i4":
		awg.I4 = NormalizeAWGInitPacket(val)
		return true
	case "i5":
		awg.I5 = NormalizeAWGInitPacket(val)
		return true
	case "version", "protocolversion":
		awg.Version = val
		return true
	case "headerprotectionkey":
		awg.HeaderProtectionKey = normWGKeyStdBase64(val)
		return true
	case "contentpaddingaddition", "cpa":
		awg.ContentPaddingAddition = val
		return true
	case "randomtrailers":
		if b, err := parseBoolValue(val); err == nil {
			awg.RandomTrailers = &b
			return true
		}
	case "disablecookies":
		if b, err := parseBoolValue(val); err == nil {
			awg.DisableCookies = &b
			return true
		}
	case "rekeyaftertime", "rekey":
		awg.RekeyAfterTime = val
		return true
	case "j1":
		awg.J1 = val
		return true
	case "j2":
		awg.J2 = val
		return true
	case "j3":
		awg.J3 = val
		return true
	case "itime":
		if n, err := strconv.Atoi(val); err == nil {
			awg.Itime = &n
			return true
		}
	case "rekeytimeout":
		awg.RekeyTimeout = val
		return true
	case "rejectaftertime":
		awg.RejectAfterTime = val
		return true
	case "keepalivetimeout":
		awg.KeepaliveTimeout = val
		return true
	case "maxhandshakeattempts":
		awg.MaxHandshakeAttempts = val
		return true
	}
	return false
}

// normalizeWgQuickAddress ensures local CIDR mask (/32 for IPv4, /128 for IPv6).
func normalizeWgQuickAddress(addr string) string {
	clean := strings.TrimSpace(addr)
	if clean == "" {
		return ""
	}
	if strings.Contains(clean, "/") {
		return clean
	}
	ip := net.ParseIP(clean)
	if ip == nil {
		return clean
	}
	if ip.To4() != nil {
		return clean + "/32"
	}
	return clean + "/128"
}

type parsedWgInterface struct {
	privateKey              string
	addresses               []string
	dns                     []string
	mtu                     int
	ipStack                 string
	congestionController    string
	remoteDNSResolve        *bool
	refreshServerIPInterval int
	awg                     *AWGOptions
}

type parsedWgPeer struct {
	publicKey               string
	presharedKey            string
	endpoint                string
	allowedIPs              []string
	keepAlive               int
	ipStack                 string
	congestionController    string
	remoteDNSResolve        *bool
	refreshServerIPInterval int
	awg                     *AWGOptions
	comment                 string
}

func stripWgInlineComment(val string) string {
	for _, sep := range []string{" #", " ;", "\t#", "\t;"} {
		if idx := strings.Index(val, sep); idx != -1 {
			return strings.TrimSpace(val[:idx])
		}
	}
	return val
}

func appendWgCSV(dst []string, val string) []string {
	for _, part := range strings.Split(val, ",") {
		if clean := strings.TrimSpace(part); clean != "" {
			dst = append(dst, clean)
		}
	}
	return dst
}

func applyWgInterfaceField(iface *parsedWgInterface, key, lowerKey, val string) {
	switch normAWGKey(lowerKey) {
	case "privatekey", "secretkey":
		iface.privateKey = val
	case "address":
		iface.addresses = appendWgCSV(iface.addresses, val)
	case "dns":
		iface.dns = appendWgCSV(iface.dns, val)
	case "mtu":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			iface.mtu = n
		}
	case "ipstack":
		iface.ipStack = val
	case "congestioncontroller":
		iface.congestionController = val
	case "remotednsresolve":
		if b, err := parseBoolValue(val); err == nil {
			iface.remoteDNSResolve = &b
		}
	case "refreshserveripinterval":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			iface.refreshServerIPInterval = n
		}
	default:
		if !iface.awg.Set(key, val) {
			// Неизвестная/пользовательская опция сохраняется в RawOptions (AWGIN-03)
			iface.awg.RawOptions[key] = val
		}
	}
}

func applyWgPeerField(peer *parsedWgPeer, key, lowerKey, val string) {
	switch normAWGKey(lowerKey) {
	case "publickey":
		peer.publicKey = val
	case "presharedkey":
		peer.presharedKey = val
	case "endpoint":
		peer.endpoint = val
	case "allowedips":
		peer.allowedIPs = appendWgCSV(peer.allowedIPs, val)
	case "persistentkeepalive", "keepalive":
		if n, ok := parseWGKeepAlive(val); ok && n > 0 {
			peer.keepAlive = n
		}
	case "ipstack":
		peer.ipStack = val
	case "congestioncontroller":
		peer.congestionController = val
	case "remotednsresolve":
		if b, err := parseBoolValue(val); err == nil {
			peer.remoteDNSResolve = &b
		}
	case "refreshserveripinterval":
		if n, err := strconv.Atoi(val); err == nil && n > 0 {
			peer.refreshServerIPInterval = n
		}
	default:
		if !peer.awg.Set(key, val) {
			peer.awg.RawOptions[key] = val
		}
	}
}

func pickAWGPtr[T any](base, over *T) *T {
	if over != nil {
		return over
	}
	return base
}

func pickAWGStr(base, over string) string {
	if over != "" {
		return over
	}
	return base
}

func mergePeerAWGOptions(ifaceAWG, peerAWG *AWGOptions) *AWGOptions {
	var nodeAWG *AWGOptions
	if ifaceAWG != nil && !ifaceAWG.IsEmpty() {
		nodeAWG = ifaceAWG.Clone()
	}
	if peerAWG != nil && !peerAWG.IsEmpty() {
		if nodeAWG == nil {
			nodeAWG = peerAWG.Clone()
		} else {
			pc := peerAWG.Clone()
			nodeAWG.Jc = pickAWGPtr(nodeAWG.Jc, pc.Jc)
			nodeAWG.Jmin = pickAWGPtr(nodeAWG.Jmin, pc.Jmin)
			nodeAWG.Jmax = pickAWGPtr(nodeAWG.Jmax, pc.Jmax)
			nodeAWG.S1 = pickAWGPtr(nodeAWG.S1, pc.S1)
			nodeAWG.S2 = pickAWGPtr(nodeAWG.S2, pc.S2)
			nodeAWG.S3 = pickAWGPtr(nodeAWG.S3, pc.S3)
			nodeAWG.S4 = pickAWGPtr(nodeAWG.S4, pc.S4)
			nodeAWG.H1 = pickAWGStr(nodeAWG.H1, pc.H1)
			nodeAWG.H2 = pickAWGStr(nodeAWG.H2, pc.H2)
			nodeAWG.H3 = pickAWGStr(nodeAWG.H3, pc.H3)
			nodeAWG.H4 = pickAWGStr(nodeAWG.H4, pc.H4)
			nodeAWG.I1 = pickAWGStr(nodeAWG.I1, pc.I1)
			nodeAWG.I2 = pickAWGStr(nodeAWG.I2, pc.I2)
			nodeAWG.I3 = pickAWGStr(nodeAWG.I3, pc.I3)
			nodeAWG.I4 = pickAWGStr(nodeAWG.I4, pc.I4)
			nodeAWG.I5 = pickAWGStr(nodeAWG.I5, pc.I5)
			nodeAWG.HeaderProtectionKey = pickAWGStr(nodeAWG.HeaderProtectionKey, pc.HeaderProtectionKey)
			nodeAWG.Version = pickAWGStr(nodeAWG.Version, pc.Version)
			nodeAWG.ContentPaddingAddition = pickAWGStr(nodeAWG.ContentPaddingAddition, pc.ContentPaddingAddition)
			nodeAWG.RandomTrailers = pickAWGPtr(nodeAWG.RandomTrailers, pc.RandomTrailers)
			nodeAWG.DisableCookies = pickAWGPtr(nodeAWG.DisableCookies, pc.DisableCookies)
			nodeAWG.RekeyAfterTime = pickAWGStr(nodeAWG.RekeyAfterTime, pc.RekeyAfterTime)
			nodeAWG.J1 = pickAWGStr(nodeAWG.J1, pc.J1)
			nodeAWG.J2 = pickAWGStr(nodeAWG.J2, pc.J2)
			nodeAWG.J3 = pickAWGStr(nodeAWG.J3, pc.J3)
			nodeAWG.Itime = pickAWGPtr(nodeAWG.Itime, pc.Itime)
			nodeAWG.RekeyTimeout = pickAWGStr(nodeAWG.RekeyTimeout, pc.RekeyTimeout)
			nodeAWG.RejectAfterTime = pickAWGStr(nodeAWG.RejectAfterTime, pc.RejectAfterTime)
			nodeAWG.KeepaliveTimeout = pickAWGStr(nodeAWG.KeepaliveTimeout, pc.KeepaliveTimeout)
			nodeAWG.MaxHandshakeAttempts = pickAWGStr(nodeAWG.MaxHandshakeAttempts, pc.MaxHandshakeAttempts)
			for rk, rv := range pc.RawOptions {
				nodeAWG.RawOptions[rk] = rv
			}
		}
	}
	if nodeAWG != nil && nodeAWG.IsEmpty() {
		return nil
	}
	return nodeAWG
}

func buildWgQuickPeer(idx int, peer parsedWgPeer, iface parsedWgInterface, normAddresses []string) (WgQuickPeer, error) {
	if peer.endpoint == "" {
		return WgQuickPeer{}, fmt.Errorf("wg-quick conf: peer #%d is missing Endpoint", idx+1)
	}
	if peer.publicKey == "" {
		return WgQuickPeer{}, fmt.Errorf("wg-quick conf: peer #%d is missing PublicKey", idx+1)
	}
	if !validWgQuickKey(peer.publicKey) {
		return WgQuickPeer{}, fmt.Errorf("wg-quick conf: peer #%d has invalid PublicKey", idx+1)
	}
	remoteDNS := false
	if peer.remoteDNSResolve != nil {
		remoteDNS = *peer.remoteDNSResolve
	} else if iface.remoteDNSResolve != nil {
		remoteDNS = *iface.remoteDNSResolve
	}
	refreshInterval := iface.refreshServerIPInterval
	if peer.refreshServerIPInterval > 0 {
		refreshInterval = peer.refreshServerIPInterval
	}
	return WgQuickPeer{
		Name:                    peer.comment,
		Endpoint:                peer.endpoint,
		PrivateKey:              iface.privateKey,
		PublicKey:               peer.publicKey,
		PreSharedKey:            peer.presharedKey,
		Address:                 normAddresses,
		DNS:                     iface.dns,
		MTU:                     iface.mtu,
		AllowedIPs:              peer.allowedIPs,
		KeepAlive:               peer.keepAlive,
		IPStack:                 pickAWGStr(iface.ipStack, peer.ipStack),
		CongestionController:    pickAWGStr(iface.congestionController, peer.congestionController),
		RemoteDNSResolve:        remoteDNS,
		RefreshServerIPInterval: refreshInterval,
		AWG:                     mergePeerAWGOptions(iface.awg, peer.awg),
	}, nil
}

// parseWgQuickPeers разбирает пиры wg-quick; ключи интерфейса из wgQuickOnly
// к туннелю клиента не относятся и пропускаются.
func parseWgQuickPeers(content string) ([]WgQuickPeer, error) {
	scanner := bufio.NewScanner(strings.NewReader(content))
	currentSection := "" // "interface", "peer"
	var iface parsedWgInterface
	iface.awg = &AWGOptions{
		RawOptions: make(map[string]interface{}),
	}
	var peers []parsedWgPeer
	var currentPeer *parsedWgPeer
	lastComment := ""

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		// Комментарии всей строки
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			commentText := strings.TrimSpace(strings.TrimLeft(line, "#; "))
			if currentSection == "peer" && currentPeer != nil && currentPeer.comment == "" && currentPeer.publicKey == "" && currentPeer.endpoint == "" {
				currentPeer.comment = commentText
				lastComment = ""
			} else {
				lastComment = commentText
			}
			continue
		}

		// Заголовок секции [Interface] / [Peer]
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			secName := strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			if secName == "peer" {
				if currentPeer != nil {
					peers = append(peers, *currentPeer)
				}
				currentPeer = &parsedWgPeer{
					comment: lastComment,
					awg:     &AWGOptions{RawOptions: make(map[string]interface{})},
				}
			}
			currentSection = secName
			lastComment = ""
			continue
		}

		// Разбор пары Ключ = Значение
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key := strings.TrimSpace(parts[0])
		lowerKey := strings.ToLower(key)
		if currentSection == "interface" {
			if wgQuickOnly[lowerKey] {
				continue
			}
			lastComment = ""
		}
		val := stripWgInlineComment(strings.TrimSpace(parts[1]))

		switch currentSection {
		case "interface":
			applyWgInterfaceField(&iface, key, lowerKey, val)
		case "peer":
			if currentPeer == nil {
				currentPeer = &parsedWgPeer{
					awg: &AWGOptions{RawOptions: make(map[string]interface{})},
				}
			}
			applyWgPeerField(currentPeer, key, lowerKey, val)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("wg-quick conf: read error: %w", err)
	}
	if currentPeer != nil {
		peers = append(peers, *currentPeer)
	}
	if iface.privateKey == "" {
		return nil, fmt.Errorf("wg-quick conf: missing PrivateKey in [Interface]")
	}
	if !validWgQuickKey(iface.privateKey) {
		return nil, fmt.Errorf("wg-quick conf: invalid PrivateKey: expected 32-byte base64")
	}
	if len(peers) == 0 {
		return nil, fmt.Errorf("wg-quick conf: no [Peer] section found")
	}

	var normAddresses []string
	for _, a := range iface.addresses {
		if norm := normalizeWgQuickAddress(a); norm != "" {
			normAddresses = append(normAddresses, norm)
		}
	}

	out := make([]WgQuickPeer, 0, len(peers))
	for i, peer := range peers {
		built, err := buildWgQuickPeer(i, peer, iface, normAddresses)
		if err != nil {
			return nil, err
		}
		out = append(out, built)
	}
	return out, nil
}

// awgOptionsMap переводит опции AmneziaWG в карту с ключами Mihomo
// (amnezia-wg-option): только заданные поля.
func awgOptionsMap(o *AWGOptions, version string) map[string]any {
	m := map[string]any{}
	ints := map[string]*int{
		"jc": o.Jc, "jmin": o.Jmin, "jmax": o.Jmax, "s1": o.S1, "s2": o.S2, "s3": o.S3, "s4": o.S4,
		"itime": o.Itime,
	}
	for k, p := range ints {
		if p != nil {
			m[k] = *p
		}
	}
	strs := map[string]string{
		"h1": o.H1, "h2": o.H2, "h3": o.H3, "h4": o.H4,
		"i1": o.I1, "i2": o.I2, "i3": o.I3, "i4": o.I4, "i5": o.I5,
		"j1": o.J1, "j2": o.J2, "j3": o.J3,
		"header-protection-key":    normWGKeyStdBase64(o.HeaderProtectionKey),
		"content-padding-addition": o.ContentPaddingAddition,
		"rekey-after-time":         o.RekeyAfterTime,
		"rekey-timeout":            o.RekeyTimeout,
		"reject-after-time":        o.RejectAfterTime,
		"keepalive-timeout":        o.KeepaliveTimeout,
		"max-handshake-attempts":   o.MaxHandshakeAttempts,
	}
	for k, v := range strs {
		if v != "" {
			m[k] = v
		}
	}
	verLower := strings.ToLower(strings.TrimSpace(version))
	if strings.HasPrefix(verLower, "3") || strings.HasPrefix(verLower, "v3") {
		m["version"] = 3
	}
	if o.RandomTrailers != nil {
		m["random-trailers"] = *o.RandomTrailers
	}
	if o.DisableCookies != nil {
		m["disable-cookies"] = *o.DisableCookies
	}
	for k, v := range o.RawOptions {
		m[strings.ToLower(k)] = v
	}
	return m
}
