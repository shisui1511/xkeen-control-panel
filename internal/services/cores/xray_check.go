package cores

import (
	"bytes"
	"encoding/json"
	"net"
	"net/netip"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// Проверка значений секций Xray до записи (D-08, D-10, SEC-02). Быстрая,
// диск не читает и терпит любой вход.

// XrayValueIssues проверяет значение секции id; keep — теги входящих, которые
// читает XKeen (CoreSection.Keep). Пустое значение допустимо: вместо него
// берётся пресет. Значение не того типа — core_section_invalid с пустым ключом.
func XrayValueIssues(id string, value json.RawMessage, keep []string) []configlayer.KeyIssue {
	if isEmptyValue(value) {
		return nil
	}
	if id == "inbounds" {
		items, ok := xrayInbounds(value)
		if !ok {
			return []configlayer.KeyIssue{{Code: configlayer.IssueCoreSectionInvalid}}
		}
		return inboundsIssues(items, keep)
	}
	obj, err := configlayer.ParseOrderedObject(value)
	if err != nil {
		return []configlayer.KeyIssue{{Code: configlayer.IssueCoreSectionInvalid}}
	}
	switch id {
	case "log":
		return logIssues(obj)
	case "other":
		return otherIssues(obj)
	case "policy":
		return policyIssues(obj)
	}
	return nil
}

// logIssues проверяет пути log.access и log.error на принадлежность
// utils.LogRoot (/opt/var/log) без сегментов "..", крайних пробелов,
// неканонического регистра JSON-ключей и обхода корня.
// Пустое значение и "none" (без крайних пробелов) допустимы.
func logIssues(obj *configlayer.OrderedObject) []configlayer.KeyIssue {
	var out []configlayer.KeyIssue
	for _, key := range obj.Keys() {
		isAccess := strings.EqualFold(key, "access")
		isError := strings.EqualFold(key, "error")
		if !isAccess && !isError {
			continue
		}
		if key != "access" && key != "error" {
			out = append(out, configlayer.KeyIssue{Key: key, Code: configlayer.IssueCoreSectionInvalid})
			continue
		}
		raw, ok := obj.Get(key)
		if !ok || isEmptyValue(raw) {
			continue
		}
		var path string
		if json.Unmarshal(raw, &path) != nil {
			out = append(out, configlayer.KeyIssue{Key: key, Code: configlayer.IssueCoreSectionInvalid})
			continue
		}
		if path != strings.TrimSpace(path) {
			out = append(out, configlayer.KeyIssue{Key: key, Code: configlayer.IssueCoreSectionInvalid})
			continue
		}
		if path == "" || strings.EqualFold(path, "none") {
			continue
		}
		if !isSafeLogPath(path) {
			out = append(out, configlayer.KeyIssue{Key: key, Code: configlayer.IssueCoreSectionInvalid})
		}
	}
	return out
}

// isSafeLogPath проверяет путь к файлу лога без чтения ФС: путь должен быть
// абсолютным, без управляющих символов, обратных слэшей и сегментов "..", и
// лежать строго внутри utils.LogRoot (/opt/var/log).
func isSafeLogPath(p string) bool {
	if !strings.HasPrefix(p, "/") {
		return false
	}
	for _, r := range p {
		if r == '\\' || unicode.IsControl(r) {
			return false
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	clean := filepath.Clean(p)
	root := filepath.Clean(utils.LogRoot)
	return strings.HasPrefix(clean, root+string(filepath.Separator))
}

// otherIssues отклоняет в «Прочих ключах» ключи других частей панели и ключи
// собственных секций (D-08).
func otherIssues(obj *configlayer.OrderedObject) []configlayer.KeyIssue {
	var out []configlayer.KeyIssue
	for _, k := range obj.Keys() {
		if configlayer.XraySectionOfKey(k) != "other" || slices.Contains(xrayReservedOther, k) {
			out = append(out, configlayer.KeyIssue{Key: k, Code: configlayer.IssueRawReserved})
		}
	}
	return out
}

// policyIssues отклоняет выключение закреплённых счётчиков policy.system (D-10).
func policyIssues(policy *configlayer.OrderedObject) []configlayer.KeyIssue {
	raw, ok := policy.Get("system")
	if !ok || isEmptyValue(raw) {
		return nil
	}
	system, err := configlayer.ParseOrderedObject(raw)
	if err != nil {
		return []configlayer.KeyIssue{{Key: "system", Code: configlayer.IssueCoreSectionInvalid}}
	}
	var out []configlayer.KeyIssue
	for _, c := range xrayStatsCounters {
		if v, ok := system.Get(c); ok && bytes.Equal(bytes.TrimSpace(v), []byte("false")) {
			out = append(out, configlayer.KeyIssue{Key: "system." + c, Code: configlayer.IssueRawPinned})
		}
	}
	return out
}

// xrayInboundAccount — учётная запись входящего socks/http/mixed.
type xrayInboundAccount struct {
	User string `json:"user"`
	Pass string `json:"pass"`
}

// xrayInbound — поля входящего, нужные проверке.
type xrayInbound struct {
	tag          string
	listen       string
	rawListen    string
	protocol     string
	port         json.RawMessage
	single       int
	networks     []string
	auth         string
	accounts     []xrayInboundAccount
	mptcpRaw     json.RawMessage
	mptcpPresent bool
	raw          json.RawMessage
}

// inboundID возвращает имя входящего для ключа проблемы: тег или «#индекс».
func inboundID(tag string, idx int) string {
	if tag != "" {
		return tag
	}
	return "#" + strconv.Itoa(idx)
}

// parseXrayInbound достаёт поля входящего.
func parseXrayInbound(raw json.RawMessage) xrayInbound {
	var in struct {
		Tag      string          `json:"tag"`
		Listen   string          `json:"listen"`
		Port     json.RawMessage `json:"port"`
		Protocol string          `json:"protocol"`
		Settings struct {
			Network        *json.RawMessage     `json:"network"`
			AllowedNetwork *json.RawMessage     `json:"allowedNetwork"`
			Auth           string               `json:"auth"`
			Accounts       []xrayInboundAccount `json:"accounts"`
		} `json:"settings"`
		StreamSettings struct {
			Sockopt map[string]json.RawMessage `json:"sockopt"`
		} `json:"streamSettings"`
	}
	_ = json.Unmarshal(raw, &in)
	out := xrayInbound{
		tag:       in.Tag,
		listen:    in.Listen,
		rawListen: in.Listen,
		protocol:  strings.ToLower(strings.TrimSpace(in.Protocol)),
		port:      in.Port,
		auth:      strings.TrimSpace(in.Settings.Auth),
		accounts:  in.Settings.Accounts,
		raw:       raw,
	}
	if mptcp, ok := in.StreamSettings.Sockopt["mptcp"]; ok {
		out.mptcpRaw = mptcp
		out.mptcpPresent = true
	}
	if out.listen == "" {
		out.listen = "0.0.0.0"
	}
	out.single, _ = parsePort(in.Port)
	// Xray отдаёт приоритет прежнему network, если заданы оба поля.
	network := in.Settings.Network
	if network == nil && (in.Protocol == "tunnel" || in.Protocol == "dokodemo-door") {
		network = in.Settings.AllowedNetwork
	}
	var networks []string
	if network != nil && json.Unmarshal(*network, &networks) != nil {
		var list string
		if json.Unmarshal(*network, &list) == nil {
			networks = strings.Split(list, ",")
		}
	}
	for _, n := range networks {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" {
			out.networks = append(out.networks, n)
		}
	}
	if len(out.networks) == 0 {
		out.networks = []string{"tcp"}
	}
	return out
}

// xrayListenExposed сообщает, слушает ли входящий Xray вне loopback и вне unix-сокета.
func xrayListenExposed(listen string) bool {
	l := strings.TrimSpace(listen)
	if l == "" {
		return true
	}
	// Unix domain socket: абсолютный путь /... или абстрактный @...
	if strings.HasPrefix(l, "/") || strings.HasPrefix(l, "@") {
		return false
	}
	host := l
	if h, _, err := net.SplitHostPort(l); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return !ip.Unmap().IsLoopback()
	}
	return true
}

// xrayAccountsValid сообщает, что список учётных записей непуст и каждая запись
// имеет непустые user и pass.
func xrayAccountsValid(list []xrayInboundAccount) bool {
	if len(list) == 0 {
		return false
	}
	for _, a := range list {
		if strings.TrimSpace(a.User) == "" || strings.TrimSpace(a.Pass) == "" {
			return false
		}
	}
	return true
}

// xrayProxyInboundAuthOK проверяет наличие парольной авторизации для открытого
// в LAN прокси-входящего socks/http/mixed (в Xray-core входящие socks/http/mixed
// читают учётные данные исключительно из settings.accounts).
func xrayProxyInboundAuthOK(in xrayInbound) bool {
	hasCreds := xrayAccountsValid(in.accounts)
	switch in.protocol {
	case "socks", "mixed":
		return in.auth == "password" && hasCreds
	case "http":
		return hasCreds
	default:
		return true
	}
}

func inboundSecurityIssues(id string, in xrayInbound) []configlayer.KeyIssue {
	var out []configlayer.KeyIssue
	if (in.protocol == "socks" || in.protocol == "http" || in.protocol == "mixed") &&
		xrayListenExposed(in.rawListen) && !xrayProxyInboundAuthOK(in) {
		out = append(out, configlayer.KeyIssue{Key: id + ".settings.auth", Code: configlayer.IssueInboundLANNoAuth})
	}
	if in.mptcpPresent {
		t := bytes.TrimSpace(in.mptcpRaw)
		if len(t) > 0 && !bytes.Equal(t, []byte("null")) &&
			!bytes.Equal(t, []byte("true")) && !bytes.Equal(t, []byte("false")) {
			out = append(out, configlayer.KeyIssue{Key: id + ".streamSettings.sockopt.mptcp", Code: configlayer.IssueCoreSectionInvalid})
		}
	}
	return out
}

// inboundsIssues проверяет порты, повторы, авторизацию открытых в LAN прокси,
// тип streamSettings.sockopt.mptcp и сохранность входящих XKeen.
func inboundsIssues(items []json.RawMessage, keep []string) []configlayer.KeyIssue {
	var out []configlayer.KeyIssue
	parsed := make([]xrayInbound, len(items))
	seenTag := map[string]bool{}
	for i, it := range items {
		in := parseXrayInbound(it)
		parsed[i] = in
		id := inboundID(in.tag, i)
		if _, valid := parsePort(in.port); !valid {
			out = append(out, configlayer.KeyIssue{Key: id + ".port", Code: configlayer.IssueInboundPort})
		}
		if in.tag != "" {
			if seenTag[in.tag] {
				out = append(out, configlayer.KeyIssue{Key: id + ".tag", Code: configlayer.IssueInboundDuplicate})
			}
			seenTag[in.tag] = true
		}
		for _, prev := range parsed[:i] {
			if in.single > 0 && prev.single == in.single && prev.listen == in.listen && sharesNetwork(prev.networks, in.networks) {
				out = append(out, configlayer.KeyIssue{Key: id + ".port", Code: configlayer.IssueInboundDuplicate})
				break
			}
		}
		out = append(out, inboundSecurityIssues(id, in)...)
	}
	return append(out, keepIssues(parsed, keep)...)
}

// sharesNetwork — у двух входящих есть общий транспорт (tcp, udp).
func sharesNetwork(a, b []string) bool {
	for _, n := range a {
		if slices.Contains(b, n) {
			return true
		}
	}
	return false
}

// keepIssues отклоняет пропажу и смену вида входящих, которые читает XKeen, и
// новые прозрачные входящие: их задаёт XKeen, второй файл с ними панель не
// создаёт (143 Q7).
func keepIssues(items []xrayInbound, keep []string) []configlayer.KeyIssue {
	var out []configlayer.KeyIssue
	byTag := map[string]xrayInbound{}
	for _, in := range items {
		if _, dup := byTag[in.tag]; !dup && in.tag != "" {
			byTag[in.tag] = in
		}
	}
	for _, tag := range keep {
		in, ok := byTag[tag]
		if !ok {
			out = append(out, configlayer.KeyIssue{Key: tag, Code: configlayer.IssueRawPinned})
			continue
		}
		if configlayer.IsForceProxyTag(tag) {
			continue
		}
		mode, transparent := configlayer.IsTransparentInbound(in.raw)
		if !transparent || ((tag == "redirect" || tag == "tproxy") && mode != tag) {
			out = append(out, configlayer.KeyIssue{Key: tag, Code: configlayer.IssueRawPinned})
		}
	}
	for i, in := range items {
		if slices.Contains(keep, in.tag) {
			continue
		}
		if _, transparent := configlayer.IsTransparentInbound(in.raw); transparent {
			out = append(out, configlayer.KeyIssue{Key: inboundID(in.tag, i), Code: configlayer.IssueRawPinned})
		}
	}
	return out
}

// parsePort разбирает порт входящего: число 1–65535 или строка диапазонов вида
// "1000-2000,3000". single — порт, если он один (число или строка из одного
// числа), иначе 0.
func parsePort(raw json.RawMessage) (single int, ok bool) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 {
		return 0, false
	}
	var text string
	if t[0] == '"' {
		if json.Unmarshal(t, &text) != nil {
			return 0, false
		}
	} else {
		text = string(t)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, false
	}
	parts := strings.Split(text, ",")
	for _, p := range parts {
		lo, hi, isRange := strings.Cut(strings.TrimSpace(p), "-")
		a, err := strconv.Atoi(strings.TrimSpace(lo))
		if err != nil || a < 1 || a > 65535 {
			return 0, false
		}
		if isRange {
			b, err := strconv.Atoi(strings.TrimSpace(hi))
			if err != nil || b < a || b > 65535 {
				return 0, false
			}
		} else if len(parts) == 1 {
			single = a
		}
	}
	return single, true
}

// CheckXray проверяет секции Xray черновика до записи. Xray не установлен —
// проблем нет. Секция черновика, которая не разбирается, — core_section_invalid;
// для секции с managed=true проверяется значение (XrayValueIssues). Ключ
// проблемы — имя секции черновика, ключ поля — в Params["key"].
func CheckXray(in configlayer.Input, installed configlayer.InstalledKernels) []configlayer.BuildIssue {
	if !installed.Xray {
		return nil
	}
	var out []configlayer.BuildIssue
	for _, spec := range XraySpecs {
		cs, err := configlayer.ParseCoreSection(in.Sections[spec.Section])
		if err != nil {
			out = append(out, configlayer.BuildIssue{Key: spec.Section, Code: configlayer.IssueCoreSectionInvalid, Detail: err.Error()})
			continue
		}
		if !cs.Managed {
			continue
		}
		for _, is := range XrayValueIssues(spec.ID, cs.Value, cs.Keep) {
			out = append(out, configlayer.BuildIssue{
				Key:    spec.Section,
				Code:   is.Code,
				Detail: is.Key,
				Params: map[string]string{"key": is.Key},
			})
		}
	}
	return out
}
