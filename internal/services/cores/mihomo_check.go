package cores

import (
	"bytes"
	"encoding/json"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
)

// Проверка значений секций Mihomo до записи (D-08, D-11). Значения секретов не
// читаются и не выводятся: в проблемах только имя ключа.

// mihomoPortKeys — ключи основных портов секции «Основное».
var mihomoPortKeys = []string{"mixed-port", "port", "socks-port", "redir-port", "tproxy-port"}

// mihomoPortInvalid сообщает, что значение порта не целое число в диапазоне
// min–max. Строка из цифр принимается как число; диапазон портов строкой
// (в listeners) не проверяется.
func mihomoPortInvalid(raw json.RawMessage, lo, hi int) bool {
	t := bytes.TrimSpace(raw)
	if len(t) > 0 && t[0] == '"' {
		var s string
		if json.Unmarshal(t, &s) != nil {
			return true
		}
		if strings.ContainsAny(s, "-,") {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(s))
		return err != nil || n < lo || n > hi
	}
	n, err := strconv.Atoi(string(t))
	return err != nil || n < lo || n > hi
}

// mihomoControllerKeys — ключи, открывающие API ядра по TCP (D-11).
var mihomoControllerKeys = []string{"external-controller", "external-controller-tls"}

// mihomoTopIDs — секции, ключи которых ложатся в корень профиля
// (MihomoProfileParts). dns и sniffer — значение одного ключа, верхнеуровневых
// ключей не несут.
var mihomoTopIDs = []string{mihomoMain, mihomoInbounds, mihomoOther}

// mihomoControllerSet сообщает, задан ли адрес контроллера: значение не null;
// строка — непуста после TrimSpace. Любое другое значение JSON считается
// заданным, так строже.
func mihomoControllerSet(raw json.RawMessage) bool {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s) != ""
	}
	return !mihomoIsNull(raw)
}

// mihomoSecretOK сообщает, что в собранном корне профиля secret задан ровно
// один раз и непуст: строка непуста после TrimSpace, не строка — не null.
// Повтор secret в разных секциях корень не принимает (root_key_duplicate), поэтому
// «задан дважды» считается так же, как «не задан».
func mihomoSecretOK(tops []*configlayer.OrderedObject) bool {
	count, filled := 0, false
	for _, o := range tops {
		if o == nil {
			continue
		}
		raw, ok := o.Get("secret")
		if !ok {
			continue
		}
		count++
		var s string
		if json.Unmarshal(raw, &s) == nil {
			filled = strings.TrimSpace(s) != ""
		} else {
			filled = !mihomoIsNull(raw)
		}
	}
	return count == 1 && filled
}

// mihomoSiblingTops возвращает значения секций mihomoTopIDs, кроме except, как их
// увидит профиль: только управляемые и непустые. Неуправляемая секция уходит в
// профиль пресетом, а в пресете secret нет. Ошибку разбора пропускает: её отдаёт
// проверка самой секции.
func mihomoSiblingTops(s configlayer.Sections, except string) []*configlayer.OrderedObject {
	var out []*configlayer.OrderedObject
	for _, id := range mihomoTopIDs {
		if id == except {
			continue
		}
		cs, err := configlayer.ParseCoreSection(s[configlayer.CoreSectionName(configlayer.KernelMihomo, id)])
		if err != nil || !cs.Managed || len(bytes.TrimSpace(cs.Value)) == 0 {
			continue
		}
		if o, perr := configlayer.ParseOrderedObject(cs.Value); perr == nil {
			out = append(out, o)
		}
	}
	return out
}

// mihomoControllerIssues отклоняет TCP-контроллер без непустого secret в собранном
// корне профиля (объект секции плюс соседние секции) и ключ корня, который уже
// есть в соседней управляемой секции (root_key_duplicate): секции ложатся в один
// корень, а Mihomo отвергает документ с повторным ключом. В проблемах только имя
// ключа, значения не выводятся.
//
// Ключ «<<» в значении секции отклоняется как зарезервированный: глубокая
// защита (T-147-19). Настоящие слияния YAML уже раскрыты при разборе, поэтому
// «<<» здесь бывает только буквальным ключом в кавычках, а в профиле он без
// кавычек стал бы слиянием и подмешал бы вложенный external-controller в корень
// без secret. Проверка здесь, потому что функцию зовут все пути корневых ключей
// main, inbounds и other: mihomoValueIssues (save через mergeForm, raw/parse
// main и other через addValueIssues, CheckMihomo после переноса) и raw.go
// (raw/parse «Входящих» мимо mihomoValueIssues).
func mihomoControllerIssues(obj *configlayer.OrderedObject, siblings []*configlayer.OrderedObject) []configlayer.KeyIssue {
	var out []configlayer.KeyIssue
	if _, ok := obj.Get(yamlMergeKey); ok {
		out = append(out, configlayer.KeyIssue{Key: yamlMergeKey, Code: configlayer.IssueRawReserved})
	}
	tops := append([]*configlayer.OrderedObject{obj}, siblings...)
	for _, k := range mihomoControllerKeys {
		raw, ok := obj.Get(k)
		if !ok || !mihomoControllerSet(raw) {
			continue
		}
		if !mihomoSecretOK(tops) {
			out = append(out, configlayer.KeyIssue{Key: k, Code: configlayer.IssueControllerNoSecret})
		}
	}
	// Повтор ключа корня идёт после контроллера: проблема контроллера важнее.
	for _, k := range obj.Keys() {
		if k == yamlMergeKey {
			continue
		}
		for _, sib := range siblings {
			if sib == nil {
				continue
			}
			if _, dup := sib.Get(k); dup {
				out = append(out, configlayer.KeyIssue{Key: k, Code: configlayer.IssueRootKeyDuplicate})
				break
			}
		}
	}
	return out
}

// mihomoInboundsForeignKey сообщает, что ключ «Входящим» не принадлежит, но
// принадлежит другой секции (порты и поля «Основного», profile, dns, sniffer).
// Такой ключ в «Дополнительно» «Входящих» отклоняется, как в «Прочих ключах»:
// порты задаются только в «Основном», иначе расчёт перезапуска их пропустит.
func mihomoInboundsForeignKey(k string) bool {
	return mihomoOwnKeys[k] && k != "listeners" && k != "tun"
}

// MihomoValueIssues проверяет значение секции Mihomo до записи и возвращает
// проблемы по ключам. Значение, не являющееся объектом, — core_section_invalid.
// secret контроллера ищется только в самой секции; по всем секциям профиля
// проверяют CheckMihomo, Service.Save и Service.ParseRaw.
func MihomoValueIssues(id string, value json.RawMessage) []configlayer.KeyIssue {
	return mihomoValueIssues(id, value, nil)
}

// mihomoValueIssues — MihomoValueIssues с соседними секциями, из которых берётся
// secret контроллера.
func mihomoValueIssues(id string, value json.RawMessage, siblings []*configlayer.OrderedObject) []configlayer.KeyIssue {
	obj, err := configlayer.ParseOrderedObject(value)
	if err != nil {
		return []configlayer.KeyIssue{{Code: configlayer.IssueCoreSectionInvalid}}
	}
	var out []configlayer.KeyIssue
	add := func(key, code string) { out = append(out, configlayer.KeyIssue{Key: key, Code: code}) }

	switch id {
	case mihomoOther:
		for _, k := range obj.Keys() {
			if mihomoRoutingKeys[k] || mihomoPinnedTop[k] || mihomoOwnKeys[k] {
				add(k, configlayer.IssueRawReserved)
			}
		}
	case mihomoMain:
		for _, k := range obj.Keys() {
			switch {
			case mihomoPinnedTop[k]:
				add(k, configlayer.IssueRawPinned)
			case mihomoRoutingKeys[k] || k == "dns" || k == "sniffer" || k == "listeners" || k == "tun":
				add(k, configlayer.IssueRawReserved)
			}
		}
		if raw, ok := obj.Get("profile"); ok && mihomoIsObject(raw) {
			if po, perr := configlayer.ParseOrderedObject(raw); perr == nil {
				if sel, has := po.Get("store-selected"); has && string(bytes.TrimSpace(sel)) == "false" {
					add("profile.store-selected", configlayer.IssueRawPinned)
				}
			}
		}
		for _, k := range mihomoPortKeys {
			if raw, ok := obj.Get(k); ok && mihomoPortInvalid(raw, 0, 65535) {
				add(k, configlayer.IssueInboundPort)
			}
		}
	case mihomoDNS:
		if raw, ok := obj.Get("fake-ip-disable-mapping"); ok && !mihomoIsNull(raw) {
			t := bytes.TrimSpace(raw)
			if !bytes.Equal(t, []byte("true")) && !bytes.Equal(t, []byte("false")) {
				add("fake-ip-disable-mapping", configlayer.IssueCoreSectionInvalid)
			}
		}
	case mihomoInbounds:
		for _, k := range obj.Keys() {
			if mihomoRoutingKeys[k] || mihomoPinnedTop[k] || mihomoInboundsForeignKey(k) {
				add(k, configlayer.IssueRawReserved)
			}
		}
		if raw, ok := obj.Get("listeners"); ok && !mihomoIsNull(raw) {
			var list []map[string]json.RawMessage
			if json.Unmarshal(raw, &list) != nil {
				add("listeners", configlayer.IssueCoreSectionInvalid)
				break
			}
			seen := map[string]bool{}
			for _, l := range list {
				var name string
				if nr, ok := l["name"]; ok {
					_ = json.Unmarshal(nr, &name)
				}
				if name != "" {
					if seen[name] {
						add("listeners[].name", configlayer.IssueInboundDuplicate)
					}
					seen[name] = true
				}
				if pr, ok := l["port"]; ok && mihomoPortInvalid(pr, 1, 65535) {
					add("listeners[].port", configlayer.IssueInboundPort)
				}
			}
		}
		if raw, ok := obj.Get("tun"); ok && !mihomoIsNull(raw) {
			if !mihomoIsObject(raw) {
				add("tun", configlayer.IssueCoreSectionInvalid)
			} else if tunObj, terr := configlayer.ParseOrderedObject(raw); terr == nil {
				if dmRaw, has := tunObj.Get("dns-mode"); has && !mihomoIsNull(dmRaw) {
					var dm string
					if json.Unmarshal(dmRaw, &dm) != nil || !slices.Contains([]string{"", "disabled", "native", "hijack"}, dm) {
						add("tun.dns-mode", configlayer.IssueCoreSectionInvalid)
					}
				}
			}
		}
	}
	// API Mihomo по TCP открыт в LAN: без непустого secret в собранном корне
	// профиля «Применить» блокируется (D-11). Панель сама ходит через
	// unix-сокет. Проверка после switch: break в ветке «Входящих» не должен её
	// пропускать.
	if slices.Contains(mihomoTopIDs, id) {
		out = append(out, mihomoControllerIssues(obj, siblings)...)
	}
	return out
}

// mihomoProxyPortKeys — верхнеуровневые порты HTTP/SOCKS/Mixed прокси Mihomo.
var mihomoProxyPortKeys = []string{"mixed-port", "port", "socks-port"}

// mihomoPortPositive сообщает, что значение ключа — положительный порт (1..65535).
func mihomoPortPositive(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || bytes.Equal(t, []byte("null")) {
		return false
	}
	if t[0] == '"' {
		var s string
		if json.Unmarshal(t, &s) != nil {
			return false
		}
		n, err := strconv.Atoi(strings.TrimSpace(s))
		return err == nil && n > 0 && n <= 65535
	}
	n, err := strconv.Atoi(string(t))
	return err == nil && n > 0 && n <= 65535
}

// mihomoObjHasPositivePort сообщает, задан ли хотя бы один из keys с портом > 0.
func mihomoObjHasPositivePort(obj *configlayer.OrderedObject, keys ...string) bool {
	if obj == nil {
		return false
	}
	for _, k := range keys {
		if raw, ok := obj.Get(k); ok && mihomoPortPositive(raw) {
			return true
		}
	}
	return false
}

// mihomoLookupKey ищет ключ по порядку в переданных объектах секций корня.
func mihomoLookupKey(key string, objs ...*configlayer.OrderedObject) (json.RawMessage, bool) {
	for _, o := range objs {
		if o == nil {
			continue
		}
		if raw, ok := o.Get(key); ok && !mihomoIsNull(raw) {
			return raw, true
		}
	}
	return nil, false
}

// mihomoRootAuthValid сообщает, задан ли непустой список строк authentication
// вида "user:pass" с непустыми логином и паролем.
func mihomoRootAuthValid(objs ...*configlayer.OrderedObject) bool {
	raw, ok := mihomoLookupKey("authentication", objs...)
	if !ok {
		return false
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
		return false
	}
	for _, entry := range list {
		user, pass, sep := strings.Cut(entry, ":")
		if !sep || strings.TrimSpace(user) == "" || strings.TrimSpace(pass) == "" {
			return false
		}
	}
	return true
}

// mihomoAddrIsLoopback сообщает, что адрес указывает исключительно на loopback
// (127.0.0.0/8, ::1, localhost).
func mihomoAddrIsLoopback(addr string) bool {
	a := strings.TrimSpace(addr)
	if a == "" || a == "*" {
		return false
	}
	if h, _, err := net.SplitHostPort(a); err == nil {
		a = h
	}
	a = strings.Trim(a, "[]")
	if strings.EqualFold(a, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(a)
	if err != nil {
		return false
	}
	return ip.Unmap().IsLoopback()
}

// mihomoLANAllowedOnlyLoopback сообщает, что lan-allowed-ips непуст и содержит
// исключительно loopback CIDR/адреса (например 127.0.0.0/8, ::1/128).
func mihomoLANAllowedOnlyLoopback(objs ...*configlayer.OrderedObject) bool {
	raw, ok := mihomoLookupKey("lan-allowed-ips", objs...)
	if !ok {
		return false
	}
	var list []string
	if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
		return false
	}
	for _, entry := range list {
		s := strings.TrimSpace(entry)
		if pfx, err := netip.ParsePrefix(s); err == nil {
			addr := pfx.Masked().Addr()
			if addr.Is4() {
				if pfx.Bits() < 8 || !addr.IsLoopback() {
					return false
				}
			} else {
				if pfx.Bits() != 128 || !addr.Unmap().IsLoopback() {
					return false
				}
			}
			continue
		}
		ip, err := netip.ParseAddr(s)
		if err != nil || !ip.Unmap().IsLoopback() {
			return false
		}
	}
	return true
}

// mihomoListenerUsersValid проверяет наличие непустого списка users у listener
// (объекты с непустыми username и password).
func mihomoListenerUsersValid(raw json.RawMessage) bool {
	if len(bytes.TrimSpace(raw)) == 0 || mihomoIsNull(raw) {
		return false
	}
	var users []struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if json.Unmarshal(raw, &users) != nil || len(users) == 0 {
		return false
	}
	for _, u := range users {
		if strings.TrimSpace(u.Username) == "" || strings.TrimSpace(u.Password) == "" {
			return false
		}
	}
	return true
}

// checkMihomoLANProxyAuth выполняет кросс-секционную проверку собранного профиля
// Mihomo на открытые в LAN socks/http/mixed прокси без авторизации.
func checkMihomoLANProxyAuth(in configlayer.Input) []configlayer.BuildIssue {
	parseManaged := func(id string) (*configlayer.OrderedObject, bool) {
		name := configlayer.CoreSectionName(configlayer.KernelMihomo, id)
		cs, err := configlayer.ParseCoreSection(in.Sections[name])
		if err != nil || !cs.Managed || len(bytes.TrimSpace(cs.Value)) == 0 {
			return nil, false
		}
		o, perr := configlayer.ParseOrderedObject(cs.Value)
		if perr != nil {
			return nil, false
		}
		return o, true
	}

	mainObj, mainManaged := parseManaged(mihomoMain)
	inboundsObj, inboundsManaged := parseManaged(mihomoInbounds)
	otherObj, otherManaged := parseManaged(mihomoOther)

	panelManaged := configlayer.DesiredRouting(in.Sections).ManagedFor(configlayer.KernelMihomo) ||
		mainManaged || inboundsManaged || otherManaged
	if !panelManaged {
		return nil
	}
	if !mainManaged {
		if preset, err := configlayer.ParseOrderedObject(MihomoPreset(mihomoMain, in.Routing.Mihomo)); err == nil {
			mainObj = preset
		}
	}

	hasRootAuth := mihomoRootAuthValid(otherObj, mainObj, inboundsObj)
	var out []configlayer.BuildIssue

	// (a) Верхнеуровневые mixed-port / port / socks-port при allow-lan: true.
	allowLAN := false
	if raw, ok := mihomoLookupKey("allow-lan", mainObj, otherObj); ok {
		var b bool
		if json.Unmarshal(raw, &b) == nil {
			allowLAN = b
		}
	}
	bindAddr := "*"
	if raw, ok := mihomoLookupKey("bind-address", mainObj, otherObj); ok {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			bindAddr = s
		}
	}
	if allowLAN && !mihomoAddrIsLoopback(bindAddr) &&
		!mihomoLANAllowedOnlyLoopback(otherObj, mainObj, inboundsObj) &&
		!hasRootAuth {
		for _, portKey := range mihomoProxyPortKeys {
			if raw, ok := mihomoLookupKey(portKey, mainObj, otherObj); ok && mihomoPortPositive(raw) {
				out = append(out, configlayer.BuildIssue{
					Key:    configlayer.SectionMihomoMain,
					Code:   configlayer.IssueInboundLANNoAuth,
					Params: map[string]string{"key": portKey},
				})
			}
		}
	}

	// (b) listeners[] в управляемой секции inbounds с type ∈ socks|http|mixed.
	if inboundsManaged && inboundsObj != nil {
		if raw, ok := inboundsObj.Get("listeners"); ok && !mihomoIsNull(raw) {
			var list []map[string]json.RawMessage
			if json.Unmarshal(raw, &list) == nil {
				for _, l := range list {
					var typ string
					if tr, ok := l["type"]; ok {
						_ = json.Unmarshal(tr, &typ)
					}
					typ = strings.ToLower(strings.TrimSpace(typ))
					if typ != "socks" && typ != "http" && typ != "mixed" {
						continue
					}
					var listen string
					if lr, ok := l["listen"]; ok {
						_ = json.Unmarshal(lr, &listen)
					}
					if mihomoAddrIsLoopback(listen) {
						continue
					}
					if hasRootAuth || mihomoListenerUsersValid(l["users"]) {
						continue
					}
					out = append(out, configlayer.BuildIssue{
						Key:    configlayer.SectionMihomoInbounds,
						Code:   configlayer.IssueInboundLANNoAuth,
						Params: map[string]string{"key": "listeners[].users"},
					})
				}
			}
		}
	}

	return out
}

// CheckMihomo проверяет секции Mihomo черновика до записи. Mihomo не
// установлен — проблем нет. Диск не читается. Проверка идёт до записи при любом
// триггере и источнике, поэтому профиль с открытым контроллером или открытым
// в LAN прокси без авторизации не пишется; secret контроллера и authentication
// разрешаются по всем управляемым секциям main, inbounds, other.
func CheckMihomo(in configlayer.Input, installed configlayer.InstalledKernels) []configlayer.BuildIssue {
	if !installed.Mihomo {
		return nil
	}
	var out []configlayer.BuildIssue
	for _, id := range configlayer.MihomoSectionIDs {
		name := configlayer.CoreSectionName(configlayer.KernelMihomo, id)
		cs, err := configlayer.ParseCoreSection(in.Sections[name])
		if err != nil {
			out = append(out, configlayer.BuildIssue{Key: name, Code: configlayer.IssueCoreSectionInvalid})
			continue
		}
		if !cs.Managed || len(bytes.TrimSpace(cs.Value)) == 0 {
			continue
		}
		for _, is := range mihomoValueIssues(id, cs.Value, mihomoSiblingTops(in.Sections, id)) {
			bi := configlayer.BuildIssue{Key: name, Code: is.Code}
			if is.Key != "" {
				bi.Params = map[string]string{"key": is.Key}
			}
			out = append(out, bi)
		}
	}
	out = append(out, checkMihomoLANProxyAuth(in)...)
	return out
}
