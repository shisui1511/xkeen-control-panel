package cores

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
)

// Перенос профиля Mihomo по секциям панели (D-06, D-26, MIHO-01) и сборка частей
// профиля панели из секций. Профиль панели собирает routing/mihomo_gen.go: части
// из MihomoProfileParts дописываются в корень, затем идёт маршрутизация.

// mihomoPartOrder — порядок частей профиля панели.
var mihomoPartOrder = []string{mihomoMain, mihomoSniffer, mihomoDNS, mihomoInbounds, mihomoOther}

// mihomoIsNull сообщает, что значение JSON — null.
func mihomoIsNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// mihomoIsObject сообщает, что значение JSON — объект.
func mihomoIsObject(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) > 0 && t[0] == '{'
}

// mihomoHasTransparentListener сообщает, есть ли среди listeners входящий типа
// redir или tproxy: порт прозрачного прокси XKeen берёт из него (143 Q7), а
// порт из базы привязался бы второй раз.
func mihomoHasTransparentListener(listeners json.RawMessage) bool {
	var list []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(listeners, &list) != nil {
		return false
	}
	for _, l := range list {
		if l.Type == "redir" || l.Type == "tproxy" {
			return true
		}
	}
	return false
}

// mihomoSnifferRuleSetKeys — ключи секции sniffer, элементы которых могут
// ссылаться на rule-providers через «rule-set:<имя>». Поскольку SeedMihomo не
// переносит rule-providers в профиль панели, такие ссылки приводят к отказу
// mihomo -t («not found rule-set»).
var mihomoSnifferRuleSetKeys = []string{
	"skip-dst-address",
	"skip-src-address",
	"force-domain",
	"skip-domain",
}

// sanitizeSeedSniffer удаляет из списков секции sniffer элементы с префиксом
// «rule-set:» (регистронезависимо), сохраняя остальные IP/CIDR/домены и порядок
// ключей. Опустевший после очистки ключ удаляется из объекта.
func sanitizeSeedSniffer(raw json.RawMessage) json.RawMessage {
	obj, err := configlayer.ParseOrderedObject(raw)
	if err != nil {
		return raw
	}
	if !sanitizeRuleSetStringLists(obj, mihomoSnifferRuleSetKeys) {
		return raw
	}
	return mihomoObjectRaw(obj)
}

var (
	mihomoDNSRuleSetListKeys   = []string{"fake-ip-filter"}
	mihomoDNSRuleSetPolicyKeys = []string{"nameserver-policy", "proxy-server-nameserver-policy"}
)

func hasRuleSetPrefix(s string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(s)), "rule-set:")
}

func sanitizeRuleSetStringLists(obj *configlayer.OrderedObject, keys []string) bool {
	changed := false
	for _, key := range keys {
		val, ok := obj.Get(key)
		if !ok {
			continue
		}
		var items []json.RawMessage
		if json.Unmarshal(val, &items) != nil {
			continue
		}
		kept := make([]json.RawMessage, 0, len(items))
		removed := false
		for _, item := range items {
			var s string
			if json.Unmarshal(item, &s) == nil && hasRuleSetPrefix(s) {
				removed = true
				continue
			}
			kept = append(kept, item)
		}
		if !removed {
			continue
		}
		changed = true
		if len(kept) == 0 {
			obj.Delete(key)
		} else if encoded, err := json.Marshal(kept); err == nil {
			obj.Set(key, encoded)
		}
	}
	return changed
}

// sanitizeSeedDNS удаляет из секции dns ссылки на rule-set:<имя> (в списках
// fake-ip-filter и ключах nameserver-policy / proxy-server-nameserver-policy,
// включая составные ключи через запятую), чтобы профиль панели без rule-providers
// проходил проверку mihomo -t.
func sanitizeSeedDNS(raw json.RawMessage) json.RawMessage {
	obj, err := configlayer.ParseOrderedObject(raw)
	if err != nil {
		return raw
	}
	changed := sanitizeRuleSetStringLists(obj, mihomoDNSRuleSetListKeys)
	for _, pKey := range mihomoDNSRuleSetPolicyKeys {
		val, ok := obj.Get(pKey)
		if !ok || !mihomoIsObject(val) {
			continue
		}
		pol, err := configlayer.ParseOrderedObject(val)
		if err != nil {
			continue
		}
		cleanedPol := configlayer.NewOrderedObject()
		polChanged := false
		for _, k := range pol.Keys() {
			pv, _ := pol.Get(k)
			parts := strings.Split(k, ",")
			keptParts := make([]string, 0, len(parts))
			for _, part := range parts {
				if hasRuleSetPrefix(part) {
					polChanged = true
					continue
				}
				if trimmed := strings.TrimSpace(part); trimmed != "" {
					keptParts = append(keptParts, trimmed)
				}
			}
			if len(keptParts) == 0 {
				polChanged = true
				continue
			}
			newKey := k
			if len(keptParts) != len(parts) {
				newKey = strings.Join(keptParts, ",")
			}
			cleanedPol.Set(newKey, pv)
		}
		if !polChanged {
			continue
		}
		changed = true
		if cleanedPol.Len() == 0 {
			obj.Delete(pKey)
		} else {
			obj.Set(pKey, mihomoObjectRaw(cleanedPol))
		}
	}
	if !changed {
		return raw
	}
	return mihomoObjectRaw(obj)
}

// withoutNonSeedKeys возвращает копию корня профиля без ключей, которые не
// переносятся в секции (маршрутизация и закреплённое): они не переводятся в JSON
// и не тратят бюджет узлов maxYAMLNodes. Якоря на пропущенные узлы остаются
// рабочими: алиас держит ссылку на узел, а не на ключ.
func withoutNonSeedKeys(root *yaml.Node) *yaml.Node {
	kept := make([]*yaml.Node, 0, len(root.Content))
	for i := 0; i+1 < len(root.Content); i += 2 {
		if k := root.Content[i]; k.Kind == yaml.ScalarNode && mihomoSectionOfKey(k.Value) == "" {
			continue
		}
		kept = append(kept, root.Content[i], root.Content[i+1])
	}
	out := *root
	out.Content = kept
	return &out
}

// SeedMihomo раскладывает ключи верхнего уровня профиля по секциям панели.
// Маршрутизация (proxies, proxy-groups, rules, providers) и закреплённые ключи
// (routing-mark, external-controller-unix, profile.store-selected) не
// переносятся; подключи profile, кроме store-selected, уходят в «Основное»;
// всё, что не относится к другим секциям (hosts, ntp, sub-rules, secret и др.),
// попадает в «Прочие ключи» в прежнем порядке. Встроенная база дополняет только
// отсутствующие ключи (D-06). Пустой профиль или nil — все секции из пресетов.
// Результат: id секции → значение; секций всегда пять.
func SeedMihomo(profile []byte, ports configlayer.MihomoPorts) (map[string]json.RawMessage, error) {
	top := configlayer.NewOrderedObject()
	root, _, err := parseYAMLRootLimit(profile, maxProfileBytes)
	if err != nil {
		return nil, fmt.Errorf("профиль Mihomo: %w", err)
	}
	if root != nil {
		if root.Kind != yaml.MappingNode {
			return nil, errors.New("профиль Mihomo: корень документа должен быть отображением")
		}
		root = withoutNonSeedKeys(root)
		raw, err := YAMLToOrderedJSON(root)
		if err != nil {
			return nil, fmt.Errorf("профиль Mihomo: %w", err)
		}
		if top, err = configlayer.ParseOrderedObject(raw); err != nil {
			return nil, fmt.Errorf("профиль Mihomo: %w", err)
		}
	}

	mainObj := configlayer.NewOrderedObject()
	profileRest := configlayer.NewOrderedObject()
	inbounds := configlayer.NewOrderedObject()
	other := configlayer.NewOrderedObject()
	var dnsVal, snifferVal json.RawMessage

	for _, key := range top.Keys() {
		val, _ := top.Get(key)
		switch mihomoSectionOfKey(key) {
		case "":
			// Маршрутизация и закреплённое ведёт панель.
		case mihomoMain:
			if key != "profile" {
				mainObj.Set(key, val)
				continue
			}
			// Подключи profile, кроме закреплённого store-selected, остаются в
			// «Основном»; profile не объект (или пуст) — переносить нечего.
			if mihomoIsObject(val) {
				if po, err := configlayer.ParseOrderedObject(val); err == nil {
					for _, pk := range po.Keys() {
						if pk == "store-selected" {
							continue
						}
						pv, _ := po.Get(pk)
						profileRest.Set(pk, pv)
					}
				}
			}
		case mihomoDNS:
			// dns: без значения (или не объект) — остаётся пресет.
			if mihomoIsObject(val) {
				dnsVal = sanitizeSeedDNS(val)
			}
		case mihomoSniffer:
			if mihomoIsObject(val) {
				snifferVal = sanitizeSeedSniffer(val)
			}
		case mihomoInbounds:
			if !mihomoIsNull(val) {
				inbounds.Set(key, val)
			}
		default:
			other.Set(key, val)
		}
	}

	// База дополняет только отсутствующие ключи (D-06).
	listeners, _ := inbounds.Get("listeners")
	transparent := mihomoHasTransparentListener(listeners)
	preserveLoopbackAllowLAN := shouldPreserveLoopbackAllowLAN(root != nil && top.Len() > 0, mainObj, other, transparent)
	if preset, err := configlayer.ParseOrderedObject(MihomoPreset(mihomoMain, ports)); err == nil {
		fillMihomoMainFromPreset(mainObj, preset, transparent, preserveLoopbackAllowLAN)
	}
	if profileRest.Len() > 0 {
		mainObj.Set("profile", mihomoObjectRaw(profileRest))
	}
	if dnsVal == nil {
		dnsVal = MihomoPreset(mihomoDNS, ports)
	}
	if snifferVal == nil {
		snifferVal = MihomoPreset(mihomoSniffer, ports)
	}

	return map[string]json.RawMessage{
		mihomoMain:     mihomoObjectRaw(mainObj),
		mihomoDNS:      dnsVal,
		mihomoInbounds: mihomoObjectRaw(inbounds),
		mihomoSniffer:  snifferVal,
		mihomoOther:    mihomoObjectRaw(other),
	}, nil
}

// shouldPreserveLoopbackAllowLAN определяет, работал ли исходный непустой профиль
// Mihomo без явного allow-lan в дефолтном петлевом режиме (allow-lan: false) с
// ненулевым прокси-портом без authentication и без прозрачных портов.
func shouldPreserveLoopbackAllowLAN(nonEmpty bool, mainObj, other *configlayer.OrderedObject, transparent bool) bool {
	if !nonEmpty || transparent {
		return false
	}
	if _, hasAllowLAN := mainObj.Get("allow-lan"); hasAllowLAN {
		return false
	}
	if !mihomoObjHasPositivePort(mainObj, "mixed-port", "port", "socks-port") {
		return false
	}
	if mihomoRootAuthValid(other, mainObj) {
		return false
	}
	return !mihomoObjHasPositivePort(mainObj, "redir-port", "tproxy-port")
}

func fillMihomoMainFromPreset(mainObj, preset *configlayer.OrderedObject, transparent, preserveLoopbackAllowLAN bool) {
	for _, k := range preset.Keys() {
		if _, has := mainObj.Get(k); has {
			continue
		}
		if transparent && (k == "redir-port" || k == "tproxy-port") {
			continue
		}
		if k == "allow-lan" && preserveLoopbackAllowLAN {
			mainObj.Set(k, json.RawMessage("false"))
			continue
		}
		v, _ := preset.Get(k)
		mainObj.Set(k, v)
	}
}

// mihomoSectionValue возвращает значение секции для профиля: взятое под
// управление или, если секции нет, пресет.
func mihomoSectionValue(cores map[string]configlayer.CoreSection, id string, ports configlayer.MihomoPorts) json.RawMessage {
	cs := cores[configlayer.CoreSectionName(configlayer.KernelMihomo, id)]
	if cs.Managed && len(bytes.TrimSpace(cs.Value)) > 0 {
		return cs.Value
	}
	return MihomoPreset(id, ports)
}

// mihomoObjectOf разбирает значение секции как объект.
func mihomoObjectOf(id string, value json.RawMessage) (*configlayer.OrderedObject, error) {
	o, err := configlayer.ParseOrderedObject(value)
	if err != nil {
		return nil, fmt.Errorf("секция mihomo_%s: ожидался объект", id)
	}
	return o, nil
}

// mihomoAppendKeys дописывает ключи объекта в отображение, пропуская skip.
func mihomoAppendKeys(part *yaml.Node, o *configlayer.OrderedObject, skip func(string) bool) error {
	for _, k := range o.Keys() {
		if skip != nil && skip(k) {
			continue
		}
		v, _ := o.Get(k)
		vn, err := OrderedJSONToYAML(v)
		if err != nil {
			return fmt.Errorf("ключ %s: %w", k, err)
		}
		part.Content = append(part.Content, yamlStrNode(k), vn)
	}
	return nil
}

// MihomoProfileParts возвращает пять частей профиля панели в порядке main,
// sniffer, dns, inbounds, other. Каждая часть — отображение, чьё содержимое
// дописывается в корень профиля. Секция, которой нет в состоянии или которая
// не под управлением, берётся из пресета (с портами ports). В main закреплённые
// значения (routing-mark, external-controller-unix панели, profile.store-selected)
// дописываются после ключей секции; закреплённые ключи из значений не берутся.
func MihomoProfileParts(s configlayer.Sections, ports configlayer.MihomoPorts) (parts []*yaml.Node, err error) {
	cores := configlayer.DesiredCores(s)
	for _, id := range mihomoPartOrder {
		value := mihomoSectionValue(cores, id, ports)
		part := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		switch id {
		case mihomoMain:
			obj, err := mihomoObjectOf(id, value)
			if err != nil {
				return nil, err
			}
			skip := func(k string) bool { return k == "profile" || mihomoPinnedTop[k] }
			if err := mihomoAppendKeys(part, obj, skip); err != nil {
				return nil, fmt.Errorf("секция mihomo_%s: %w", id, err)
			}
			part.Content = append(part.Content,
				yamlStrNode("routing-mark"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(mihomoPanelRoutingMark)},
				yamlStrNode("external-controller-unix"), yamlStrNode(services.DefaultMihomoSocketPath),
			)
			prof := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			if pv, ok := obj.Get("profile"); ok && mihomoIsObject(pv) {
				po, perr := mihomoObjectOf(id, pv)
				if perr != nil {
					return nil, perr
				}
				if err := mihomoAppendKeys(prof, po, func(k string) bool { return k == "store-selected" }); err != nil {
					return nil, fmt.Errorf("секция mihomo_%s: profile: %w", id, err)
				}
			}
			prof.Content = append(prof.Content,
				yamlStrNode("store-selected"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
			part.Content = append(part.Content, yamlStrNode("profile"), prof)
		case mihomoSniffer, mihomoDNS:
			if !mihomoIsObject(value) {
				return nil, fmt.Errorf("секция mihomo_%s: ожидался объект", id)
			}
			vn, err := OrderedJSONToYAML(value)
			if err != nil {
				return nil, fmt.Errorf("секция mihomo_%s: %w", id, err)
			}
			part.Content = append(part.Content, yamlStrNode(id), vn)
		default:
			obj, err := mihomoObjectOf(id, value)
			if err != nil {
				return nil, err
			}
			// Маршрутизацию и закреплённое ведёт генератор: проверка до записи
			// такие ключи отклоняет, здесь они не должны задвоиться.
			skip := func(k string) bool { return mihomoRoutingKeys[k] || mihomoPinnedTop[k] }
			if err := mihomoAppendKeys(part, obj, skip); err != nil {
				return nil, fmt.Errorf("секция mihomo_%s: %w", id, err)
			}
		}
		parts = append(parts, part)
	}
	return parts, nil
}

// MihomoListenerNames возвращает имена listeners секции «Входящие» (если она под
// управлением) в порядке значения; по ним генератор проверяет ссылки правил.
func MihomoListenerNames(s configlayer.Sections) []string {
	cs := configlayer.DesiredCores(s)[configlayer.SectionMihomoInbounds]
	if !cs.Managed {
		return nil
	}
	obj, err := configlayer.ParseOrderedObject(cs.Value)
	if err != nil {
		return nil
	}
	raw, ok := obj.Get("listeners")
	if !ok {
		return nil
	}
	var list []struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(raw, &list) != nil {
		return nil
	}
	var out []string
	for _, l := range list {
		if l.Name != "" {
			out = append(out, l.Name)
		}
	}
	return out
}
