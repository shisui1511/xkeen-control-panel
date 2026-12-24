package routing

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/fnv"
	"log"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/cores"
	"github.com/shisui1511/xkeen-control-panel/internal/services/sources"
)

// Идентификатор генератора в реестре слоя и файлы панели в каталоге Xray.
const (
	xrayGenID = "routing_xray"
	// xrayGroupsFile — исходящие панели: xcp-direct, xcp-block и ручные группы.
	// «.tail» обязателен: без него исходящие встают в начало и первый из них
	// становится исходящим по умолчанию (RESEARCH, Pattern 4).
	xrayGroupsFile = "04_outbounds.xcp-groups.tail.json"
	// xrayRoutingFile — routing панели (заменяет чужой routing целиком).
	xrayRoutingFile = "99_xcp-routing.json"
	// xrayObservatoryFile — burstObservatory; файл есть только при balancer.
	xrayObservatoryFile = "99_xcp-observatory.json"
	// xrayDNSInboundsFile — слушатель перехвата DNS роутера (файл есть только при
	// перехвате на Xray). Входящие сливаются по тегу, XKeen такой входящий не
	// берёт: у него нет флага прозрачного перенаправления.
	xrayDNSInboundsFile = "03_inbounds.xcp-dns.json"
	// xrayDNSFile — объект dns при перехвате: заменяет dns чужих файлов целиком,
	// поэтому серверы перехвата входят в него, а не в отдельный фрагмент.
	xrayDNSFile = configlayer.PanelXrayDNSFile
	// defaultXrayAPIPort — порт API Xray, когда настройка панели не задана.
	defaultXrayAPIPort = 10085
)

// Теги исходящих панели в Xray.
const (
	// TagDirect — прямой выход с меткой 255: цепочка _out XKeen пропускает её мимо
	// прозрачного перенаправления.
	TagDirect = "xcp-direct"
	// TagBlock — blackhole: соединение закрывается.
	TagBlock = "xcp-block"
	// Теги перехвата DNS роутера — в пространстве панели: Xray сливает входящие и
	// исходящие фрагментов -confdir по тегу, и тег без префикса панели совпал бы с
	// одноимённым тегом чужого файла (исходящий DNS в типовых шаблонах назван без
	// префикса) — фрагмент панели молча удалился бы или заменил чужой.
	// TagDNSIn и TagDNSIn6 — входящие слушателя :53 (второй — только при втором
	// адресе слушателя), TagDNSOut — исходящий dns.
	TagDNSIn  = "xcp-dns-in"
	TagDNSIn6 = "xcp-dns-in6"
	TagDNSOut = "xcp-dns-out"
	// TagDNSQuery — тег объекта dns: запросы DNS-модуля к серверам без своего
	// тега идут с ним, правило ведёт их в группу-цель (D-20).
	TagDNSQuery = "xcp-dns"
	// TagDNSDirect — тег серверов, которые идут напрямую: локальные зоны, имена
	// узлов, домены direct-правил.
	TagDNSDirect = "xcp-dns-direct"
	// loopbackTagPrefix — префикс inboundTag loopback ручной группы.
	loopbackTagPrefix = "xcp-lb-"
)

// xrayMark — метка сокета исходящих панели (см. nodes.XrayOutbound).
const xrayMark = 255

// Коды ошибок генератора (начало текста ошибки; слой отдаёт их в Detail
// проблемы generator_failed).
const (
	genErrSelectorPrefix = "xray_selector_prefix"
	// genErrCondConflict — два условия правила ложатся в одно поле правила Xray
	// (например, домен и geosite): пересечение двух списков «ИЛИ» в одном поле не
	// выражается, а объединение расширило бы правило.
	genErrCondConflict = "xray_cond_conflict"
	genErrRawInvalid   = "xray_raw_invalid"
)

// maxGenMemo — предел мемоизации результатов генераторов маршрутизации.
const maxGenMemo = 32

// Префиксы участников группы в Live[selection] и в effectiveSelection.
const (
	memberNode   = "node:"
	memberGroup  = "group:"
	memberDirect = "direct"
	memberReject = "reject"
)

// genError — ошибка генератора с кодом в начале текста.
type genError struct{ code, detail string }

func (e *genError) Error() string {
	if e.detail == "" {
		return e.code
	}
	return e.code + ": " + e.detail
}

func genErr(code, detail string) error { return &genError{code: code, detail: detail} }

// xrayGen — генератор файлов Xray: группы, balancer, routing, observatory.
type xrayGen struct{ s *Service }

// ID — идентификатор генератора в реестре.
func (xrayGen) ID() string { return xrayGenID }

// Generate выдаёт файлы маршрутизации Xray. Xray не установлен или желаемое
// routing не под управлением панели для Xray (ManagedFor) — файлов нет (D-01, D-06).
func (g xrayGen) Generate(in configlayer.Input, installed configlayer.InstalledKernels) ([]configlayer.GeneratedFile, error) {
	if !installed.Xray || !configlayer.DesiredRouting(in.Sections).ManagedFor(configlayer.KernelXray) {
		return nil, nil
	}
	return g.s.generateXray(in, installed)
}

// memberString превращает участника группы в строку выбора.
func memberString(m Member) string {
	switch m.Kind {
	case KindGroup:
		return memberGroup + m.ID
	case KindDirect:
		return memberDirect
	case KindReject:
		return memberReject
	}
	return ""
}

// effectiveSelection возвращает участника ручной группы, на которого смотрит
// ядро. Выбор sel (из Live[selection]) действует, если такой участник есть в
// группе и avail(участник) истинно; иначе — первый допустимый по порядку:
// сначала участники Members, затем узлы состава Resolve (nodeRefs — их ссылки в
// порядке состава). DIRECT и REJECT берутся по умолчанию, только если стоят
// первыми (D-36). Явный выбор служебного варианта DIRECT или REJECT ручной группы
// (его ставит только арбитр при удержании лимитом, D-13) действует и вне состава
// группы, если avail его допускает. Пусто — допустимых участников нет. Общий для
// генераторов и представления (146-14, 146-15): они передают ссылки узлов своего
// ядра.
func effectiveSelection(g Group, sel string, avail func(member string) bool, nodeRefs ...string) string {
	cands := make([]string, 0, len(g.Members))
	for _, m := range g.Members {
		if s := memberString(m); s != "" {
			cands = append(cands, s)
		}
	}
	for _, ref := range nodeRefs {
		cands = append(cands, memberNode+ref)
	}
	if sel != "" {
		for _, c := range cands {
			if c == sel && avail(c) {
				return c
			}
		}
		if g.Mode == ModeManual && hiddenMember(sel) && avail(sel) {
			return sel
		}
	}
	for i, c := range cands {
		if (c == memberDirect || c == memberReject) && i != 0 {
			continue
		}
		if avail(c) {
			return c
		}
	}
	return ""
}

// nodeRefs — ссылки узлов в порядке состава.
func nodeRefs(list []sources.CatalogNode) []string {
	out := make([]string, 0, len(list))
	for _, n := range list {
		out = append(out, n.Ref)
	}
	return out
}

// xrayBalancer — balancer «авто» или «резерва».
type xrayBalancer struct {
	tag      string
	selector []string
	fallback string
}

// xrayBuild — расчёт файлов Xray для одного входа. Только чтение и память: диск,
// сеть и время не используются (вывод детерминирован).
type xrayBuild struct {
	groups  []Group
	rules   RulesConfig
	probe   ProbeConfig
	catalog []sources.CatalogNode
	// live — выбор участников ручных групп: ID группы → участник.
	live map[string]string
	// autoOK и fallbackOK — режимы «авто» и «резерв» доступны на версии Xray.
	autoOK, fallbackOK bool
	apiInbound         bool
	// forceTags — теги входящих force-proxy* (D-12); forceGroup — группа, в которую
	// их ведёт правило первым. Пусто или nil — правила нет.
	forceTags  []string
	forceGroup *Group
	// foreignAPI — ключ api уже есть в чужих файлах configs/ (у ключа один
	// владелец, файл api панель не пишет); foreignObservatory — в чужих файлах
	// есть observatory или burstObservatory (ObservatoryService без наблюдения
	// Xray не стартует); apiOK — версия Xray умеет api.listen
	// (FeatureXrayHotSwapAPI); apiPort — порт API из настроек панели.
	foreignAPI, foreignObservatory, apiOK bool
	apiPort                               int
	// sections — секции входа (параметры перехвата DNS, секция DNS Xray, правила
	// для direct-доменов); dnsLive и dnsOn — живые данные перехвата DNS роутера и
	// признак, что его ведёт Xray (cores.XrayDNSTakeover).
	sections configlayer.Sections
	dnsLive  configlayer.DNSTakeoverLive
	dnsOn    bool
	nodeCaps nodes.Caps
	hasCaps  bool
	// freedomBlock включает блокирующий исходящий через freedom.firewall
	// с logLevel: "none" (Xray >= 26.12.22, PR #7281) вместо blackhole.
	freedomBlock bool

	byID      map[string]*Group
	nodeByRef map[string]sources.CatalogNode
	res       map[string]Resolved
	balancers map[string]*xrayBalancer
	sel       map[string]string
	visiting  map[string]bool
	// loopRules — правила loopback ручных групп, выбравших «авто»/«резерв».
	loopRules []any
	// speed — заранее подготовленный путь замера. nil — обычные файлы без него.
	// Само поле расчёта диск не трогает: секрет и порт готовит служба до сборки
	// и только когда закрытая подготовка разрешена.
	speed *speedXrayEmit
}

// newXrayBuild готовит расчёт: состав каждой группы по списку узлов Xray и
// balancer доступных режимов.
func newXrayBuild(b xrayBuild) *xrayBuild {
	if !b.hasCaps {
		b.nodeCaps = nodes.CapsLatest()
		b.hasCaps = true
	}
	b.byID = make(map[string]*Group, len(b.groups))
	b.nodeByRef = make(map[string]sources.CatalogNode, len(b.catalog))
	b.res = make(map[string]Resolved, len(b.groups))
	b.balancers = map[string]*xrayBalancer{}
	b.sel = map[string]string{}
	b.visiting = map[string]bool{}
	for i := range b.groups {
		b.byID[b.groups[i].ID] = &b.groups[i]
	}
	for _, n := range b.catalog {
		b.nodeByRef[n.Ref] = n
	}
	for _, g := range b.groups {
		b.res[g.ID] = Resolve(g, b.catalog, b.groups)
	}
	for _, g := range b.groups {
		if bal := b.balancerOf(g); bal != nil {
			b.balancers[g.ID] = bal
		}
	}
	return &b
}

// balancerOf строит balancer группы «авто» или «резерв»; nil — группа в Xray не
// материализуется как balancer: режим недоступен на версии ядра (D-42) или нет
// основных узлов (D-13). Резервный узел в основные не входит.
func (b *xrayBuild) balancerOf(g Group) *xrayBalancer {
	switch {
	case g.Mode == ModeAuto && b.autoOK:
	case g.Mode == ModeFallback && b.fallbackOK:
	default:
		return nil
	}
	fallback := TagBlock
	if g.Mode == ModeFallback {
		if r, ok := b.nodeByRef[g.Reserve]; ok && r.XrayTag != "" {
			fallback = r.XrayTag
		}
	}
	seen := map[string]bool{}
	var selector []string
	for _, n := range b.res[g.ID].Nodes {
		if g.Mode == ModeFallback && n.Ref == g.Reserve {
			continue
		}
		if n.XrayTag == "" || seen[n.XrayTag] {
			continue
		}
		seen[n.XrayTag] = true
		selector = append(selector, n.XrayTag)
	}
	if len(selector) == 0 {
		return nil
	}
	sort.Strings(selector)
	return &xrayBalancer{tag: GroupTag(g.ID), selector: selector, fallback: fallback}
}

// avail сообщает, что участник группы существует и пригоден в Xray.
func (b *xrayBuild) avail(member string) bool {
	switch {
	case member == memberDirect || member == memberReject:
		return true
	case strings.HasPrefix(member, memberNode):
		_, ok := b.nodeByRef[strings.TrimPrefix(member, memberNode)]
		return ok
	case strings.HasPrefix(member, memberGroup):
		g := b.byID[strings.TrimPrefix(member, memberGroup)]
		if g == nil {
			return false
		}
		if g.Mode == ModeManual {
			return b.selection(*g) != ""
		}
		return b.balancers[g.ID] != nil
	}
	return false
}

// selection возвращает выбранного участника ручной группы (результат
// effectiveSelection с выбором из Live[selection]); пусто — допустимых нет.
func (b *xrayBuild) selection(g Group) string {
	if v, ok := b.sel[g.ID]; ok {
		return v
	}
	if b.visiting[g.ID] {
		// Цикл вложенности: его блокирует проверка, генератор не зацикливается.
		return ""
	}
	b.visiting[g.ID] = true
	v := effectiveSelection(g, b.live[g.ID], b.avail, nodeRefs(b.res[g.ID].Nodes)...)
	delete(b.visiting, g.ID)
	b.sel[g.ID] = v
	return v
}

// freedomOutbound — прямой выход с меткой сокета 255.
func freedomOutbound(tag string) map[string]any {
	return map[string]any{
		"tag":      tag,
		"protocol": "freedom",
		"streamSettings": map[string]any{
			"sockopt": map[string]any{"mark": xrayMark},
		},
	}
}

// blackholeOutbound — обрыв соединения (для Xray < 26.12.22 и неопределённой версии).
func blackholeOutbound(tag string) map[string]any {
	return map[string]any{"tag": tag, "protocol": "blackhole"}
}

// blockOutbound возвращает блокирующий исходящий для указанного тега.
// Для Xray >= 26.12.22 (freedomBlock == true, PR #7281) использует freedom с
// settings.firewall и обязательным "logLevel": "none" (без спама в лог на
// каждый заблокированный пакет), иначе — классический blackhole.
func blockOutbound(tag string, freedomBlock bool) map[string]any {
	if freedomBlock {
		return map[string]any{
			"tag":      tag,
			"protocol": "freedom",
			"settings": map[string]any{
				"firewall": []map[string]any{
					{"action": "block", "logLevel": "none"},
				},
			},
		}
	}
	return blackholeOutbound(tag)
}

// groupOutbound строит исходящий ручной группы под её тегом: копия выбранного
// узла, freedom для DIRECT, blockOutbound для REJECT и пустой группы, для
// вложенной ручной группы — её выбранный участник, для «авто»/«резерва» —
// loopback и правило на balancer (D-08).
func (b *xrayBuild) groupOutbound(top Group) map[string]any {
	tag := GroupTag(top.ID)
	cur := top
	for range len(b.groups) + 1 {
		sel := b.selection(cur)
		switch {
		case sel == memberDirect:
			return freedomOutbound(tag)
		case strings.HasPrefix(sel, memberNode):
			n, ok := b.nodeByRef[strings.TrimPrefix(sel, memberNode)]
			if !ok {
				return blockOutbound(tag, b.freedomBlock)
			}
			ob, err := nodes.XrayOutboundWithCaps(n.Node, tag, b.nodeCaps)
			if err != nil {
				// Узел каталога прошёл пробную эмиссию; сюда не доходим. Закрытый
				// выход надёжнее, чем исходящий по умолчанию.
				log.Printf("[routing] узел %s не записан для Xray в группу %s", n.XrayTag, tag)
				return blockOutbound(tag, b.freedomBlock)
			}
			return ob
		case strings.HasPrefix(sel, memberGroup):
			h := b.byID[strings.TrimPrefix(sel, memberGroup)]
			if h == nil {
				return blockOutbound(tag, b.freedomBlock)
			}
			if h.Mode == ModeManual {
				cur = *h
				continue
			}
			bal := b.balancers[h.ID]
			if bal == nil {
				return blockOutbound(tag, b.freedomBlock)
			}
			lb := loopbackTagPrefix + top.ID
			b.loopRules = append(b.loopRules, map[string]any{
				"inboundTag":  []string{lb},
				"balancerTag": bal.tag,
			})
			return map[string]any{
				"tag":      tag,
				"protocol": "loopback",
				"settings": map[string]any{"inboundTag": lb},
			}
		}
		// REJECT и пустая группа.
		return blockOutbound(tag, b.freedomBlock)
	}
	return blockOutbound(tag, b.freedomBlock)
}

// build собирает файлы: исходящие панели, routing и, если есть balancer,
// observatory.
func (b *xrayBuild) build() ([]configlayer.GeneratedFile, error) {
	if err := b.checkSelectors(); err != nil {
		return nil, err
	}
	dns, err := b.dnsTakeover()
	if err != nil {
		return nil, err
	}

	outbounds := []map[string]any{freedomOutbound(TagDirect), blockOutbound(TagBlock, b.freedomBlock)}
	for _, g := range b.groups {
		if g.Mode == ModeManual {
			outbounds = append(outbounds, b.groupOutbound(g))
		}
	}
	if b.speed != nil {
		// Клон стоит среди исходящих панели, но не первым в файле: первым остаётся
		// прямой выход, а файл .tail и так не становится исходящим по умолчанию.
		outbounds = append(outbounds, b.speed.Outbound)
	}
	if dns != nil {
		// Исходящий dns — в конце файла .tail: исходящим по умолчанию он не станет.
		outbounds = append(outbounds, dns.outbound)
	}
	groupsJSON, err := xrayJSON(map[string]any{"outbounds": outbounds})
	if err != nil {
		return nil, err
	}

	rules := make([]any, 0, len(b.rules.Items))
	if b.apiInbound {
		// D-43: правило api первым, входящий api остаётся в чужом файле.
		rules = append(rules, map[string]any{"inboundTag": []string{"api"}, "outboundTag": "api"})
	}
	if dns != nil {
		// Правила перехвата DNS — сразу после api, раньше force-proxy и правил
		// пользователя: соединение DoH к IP апстрима не должно попасть под
		// пользовательское правило.
		rules = append(rules, dns.rules...)
	}
	if len(b.forceTags) > 0 && b.forceGroup != nil {
		// D-12: входящие force-proxy* XKeen идут в выбранную группу раньше правил
		// пользователя. Нет группы — правила нет, «Применить» блокирует проверка
		// force_proxy_group_missing.
		field, tag := b.xrayTarget(Target{Kind: KindGroup, ID: b.forceGroup.ID})
		rules = append(rules, map[string]any{"inboundTag": b.forceTags, field: tag})
	}
	if b.speed != nil {
		// Правило только на свой входящий и раньше правил пользователя: чужое
		// правило без входящего не должно забрать измерительный поток, а само
		// правило не совпадает ни с одним клиентским входящим.
		rules = append(rules, map[string]any{
			"inboundTag":  []string{b.speed.InboundTag},
			"outboundTag": b.speed.OutboundTag,
		})
	}
	rules = append(rules, b.loopRules...)
	for i, r := range b.rules.Items {
		rule, ok, err := b.xrayRule(r)
		if err != nil {
			var ge *genError
			if errors.As(err, &ge) {
				return nil, genErr(ge.code, "правило "+strconv.Itoa(i+1))
			}
			return nil, err
		}
		if ok {
			rules = append(rules, rule)
		}
	}
	// Явное «Остальное» (D-17): не зависит от порядка исходящих.
	field, tag := b.xrayTarget(b.rules.Final)
	rules = append(rules, map[string]any{"network": "tcp,udp", field: tag})

	routing := map[string]any{"domainStrategy": "AsIs", "rules": rules}
	var balancers []any
	var subjects []string
	subjectSeen := map[string]bool{}
	for _, g := range b.groups {
		bal := b.balancers[g.ID]
		if bal == nil {
			continue
		}
		balancers = append(balancers, map[string]any{
			"tag":         bal.tag,
			"selector":    bal.selector,
			"strategy":    map[string]any{"type": "leastPing"},
			"fallbackTag": bal.fallback,
		})
		for _, t := range bal.selector {
			if !subjectSeen[t] {
				subjectSeen[t] = true
				subjects = append(subjects, t)
			}
		}
	}
	if len(balancers) > 0 {
		routing["balancers"] = balancers
	}
	routingJSON, err := xrayJSON(map[string]any{"routing": routing})
	if err != nil {
		return nil, err
	}

	files := []configlayer.GeneratedFile{
		{Kernel: configlayer.KernelXray, RelPath: xrayGroupsFile, Kind: configlayer.KindXrayJSON, Content: groupsJSON},
		{Kernel: configlayer.KernelXray, RelPath: xrayRoutingFile, Kind: configlayer.KindXrayJSON, Content: routingJSON},
	}
	if len(balancers) > 0 {
		sort.Strings(subjects)
		ping, err := b.pingConfig()
		if err != nil {
			return nil, err
		}
		obsJSON, err := xrayJSON(map[string]any{"burstObservatory": map[string]any{
			"subjectSelector": subjects,
			"pingConfig":      ping,
		}})
		if err != nil {
			return nil, err
		}
		files = append(files, configlayer.GeneratedFile{
			Kernel: configlayer.KernelXray, RelPath: xrayObservatoryFile, Kind: configlayer.KindXrayJSON, Content: obsJSON,
		})
	}
	if !b.foreignAPI && b.apiOK {
		apiJSON, err := b.apiFile(len(balancers) > 0)
		if err != nil {
			return nil, err
		}
		files = append(files, configlayer.GeneratedFile{
			Kernel: configlayer.KernelXray, RelPath: configlayer.PanelXrayAPIFile, Kind: configlayer.KindXrayJSON, Content: apiJSON,
		})
	}
	if dns != nil {
		inJSON, err := xrayJSON(map[string]any{"inbounds": dns.inbounds})
		if err != nil {
			return nil, err
		}
		files = append(files,
			configlayer.GeneratedFile{Kernel: configlayer.KernelXray, RelPath: xrayDNSInboundsFile, Kind: configlayer.KindXrayJSON, Content: inJSON},
			configlayer.GeneratedFile{Kernel: configlayer.KernelXray, RelPath: xrayDNSFile, Kind: configlayer.KindXrayJSON, Content: dns.dnsFile},
		)
	}
	if b.speed != nil {
		inJSON, err := xrayJSON(map[string]any{"inbounds": []any{b.speed.inbound()}})
		if err != nil {
			return nil, err
		}
		files = append(files, configlayer.GeneratedFile{
			Kernel: configlayer.KernelXray, RelPath: speedXrayInboundFile, Kind: configlayer.KindXrayJSON, Content: inJSON,
		})
	}
	return files, nil
}

// apiFile — блок api панели (143 Q5): api.listen на loopback и нужные services,
// stats {} для счётчиков. Без входящего dokodemo-door, правила api, policy и
// routing: замена объекта целиком стёрла бы ключи чужих файлов. ObservatoryService
// входит, только если наблюдение есть в итоговой раскладке: панель пишет файл
// наблюдения или он лежит в чужих файлах.
func (b *xrayBuild) apiFile(ownObservatory bool) ([]byte, error) {
	services := []string{"HandlerService", "LoggerService", "RoutingService", "StatsService"}
	if ownObservatory || b.foreignObservatory {
		services = append(services, "ObservatoryService")
	}
	sort.Strings(services)
	port := b.apiPort
	if port <= 0 {
		port = defaultXrayAPIPort
	}
	return xrayJSON(map[string]any{
		"api": map[string]any{
			"tag":      "api",
			"listen":   "127.0.0.1:" + strconv.Itoa(port),
			"services": services,
		},
		"stats": map[string]any{},
	})
}

// pingConfig собирает pingConfig из настроек проб: поля формы, затем остальные
// ключи Extra (D-13). Ключи, которыми управляют форма и группы, из Extra не
// берутся: их отсекает проверка до записи, здесь защита от черновика в обход неё.
func (b *xrayBuild) pingConfig() (map[string]any, error) {
	sampling := b.probe.Sampling
	if sampling == 0 {
		sampling = ProbeSampling
	}
	ping := map[string]any{}
	if !isEmptyRaw(b.probe.Extra) {
		var extra map[string]json.RawMessage
		if err := json.Unmarshal(b.probe.Extra, &extra); err != nil {
			return nil, invalid(ProbeSection, reasonSectionInvalid)
		}
		for k, v := range extra {
			ping[k] = v
		}
	}
	for _, k := range probeReservedKeys {
		delete(ping, k)
	}
	ping["destination"] = b.probe.URL
	ping["connectivity"] = b.probe.Connectivity
	ping["interval"] = strconv.Itoa(b.probe.IntervalS) + "s"
	ping["timeout"] = strconv.Itoa(b.probe.TimeoutS) + "s"
	ping["sampling"] = sampling
	return ping, nil
}

// checkSelectors проверяет, что тег узла в selector не является началом другого
// тега: selector Xray работает по префиксу, и тег «a» захватил бы «a-2».
// Теги с суффиксом из nodeIDs именно такие. Проверка идёт по тегам всего
// каталога и по тегам панели.
func (b *xrayBuild) checkSelectors() error {
	if len(b.balancers) == 0 {
		return nil
	}
	all := make([]string, 0, len(b.catalog))
	for _, n := range b.catalog {
		if n.XrayTag != "" {
			all = append(all, n.XrayTag)
		}
	}
	for _, g := range b.groups {
		all = append(all, GroupTag(g.ID))
	}
	all = append(all, TagDirect, TagBlock)
	sort.Strings(all)
	all = slices.Compact(all)
	for _, g := range b.groups {
		bal := b.balancers[g.ID]
		if bal == nil {
			continue
		}
		for _, t := range bal.selector {
			i := sort.SearchStrings(all, t)
			if i+1 < len(all) && all[i] == t && strings.HasPrefix(all[i+1], t) {
				return genErr(genErrSelectorPrefix, t)
			}
		}
	}
	return nil
}

// xrayJSON сериализует файл Xray: ключи карт сортируются, отступы два пробела,
// в конце перевод строки (как nodes.XrayFile).
func xrayJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// xrayModeAvailable — функция доступна на установленной версии Xray;
// неопределённая версия функции не выключает (T-144-05).
func (s *Service) xrayModeAvailable(f configlayer.Feature) bool {
	return configlayer.FeatureAvailable(configlayer.KernelXray, s.d.KernelVersion(configlayer.KernelXray), f) != configlayer.Unavailable
}

// xrayAPIPort — порт API Xray из настроек панели.
func (s *Service) xrayAPIPort() int {
	if s.d.XrayAPIPort != nil {
		if p := s.d.XrayAPIPort(); p > 0 {
			return p
		}
	}
	return defaultXrayAPIPort
}

// liveSelection читает Live[selection]: ID группы → участник. Порча живых данных
// выбор не отменяет, группы просто выбирают по умолчанию.
func liveSelection(live configlayer.Sections) map[string]string {
	out := map[string]string{}
	raw, ok := live[LiveKeySelection]
	if !ok || isEmptyRaw(raw) {
		return out
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]string{}
	}
	return out
}

// hashParts — 128-битный отпечаток FNV-1a от частей, разделённых нулевым байтом.
// Используется только для ключей мемоизации и эфемерных поколений в памяти, не
// для защиты секретов.
func hashParts(parts ...string) string {
	h := fnv.New128a()
	for _, p := range parts {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Service) genGet(key string) ([]configlayer.GeneratedFile, bool) {
	s.gmu.Lock()
	defer s.gmu.Unlock()
	f, ok := s.gens[key]
	return f, ok
}

func (s *Service) genPut(key string, files []configlayer.GeneratedFile) {
	s.gmu.Lock()
	defer s.gmu.Unlock()
	if _, exists := s.gens[key]; !exists {
		s.genOrder = append(s.genOrder, key)
		for len(s.genOrder) > maxGenMemo {
			delete(s.gens, s.genOrder[0])
			s.genOrder = s.genOrder[1:]
		}
	}
	s.gens[key] = files
}

// generateXray разбирает секции, считает файлы и мемоизирует результат по
// хэшу входа: секции, выбор участников, узлы каталога Xray, факты слоя и
// доступность режимов.
func (s *Service) generateXray(in configlayer.Input, installed configlayer.InstalledKernels) ([]configlayer.GeneratedFile, error) {
	groups, err := parseGroups(in.Sections[GroupsSection])
	if err != nil {
		return nil, err
	}
	rules, err := parseRules(in.Sections[RulesSection])
	if err != nil {
		return nil, err
	}
	probe, err := parseProbe(in.Sections[ProbeSection], s.d.GOARCH)
	if err != nil {
		return nil, err
	}
	if err := validateProbe(probe); err != nil {
		return nil, err
	}
	cat, err := s.d.Sources.Catalog(in, installed)
	if err != nil {
		return nil, err
	}

	autoOK := s.xrayModeAvailable(configlayer.FeatureXrayAutoGroup)
	fallbackOK := s.xrayModeAvailable(configlayer.FeatureXrayFallbackGroup)
	apiOK := s.xrayModeAvailable(configlayer.FeatureXrayHotSwapAPI)
	nodeCaps := s.xrayNodeCaps()
	freedomBlock := s.xrayFreedomBlock()
	apiPort := s.xrayAPIPort()
	apiInbound := xrayAPIInboundPresent(in)
	forceTags := xrayForceProxyTags(in)
	var forceGroup *Group
	if g, ok := forceProxyTarget(in, groups.Items, configlayer.KernelXray); ok && len(forceTags) > 0 {
		forceGroup = &g
	}

	parts := []string{
		xrayGenID, string(in.Mode), s.d.GOARCH,
		strconv.FormatBool(autoOK), strconv.FormatBool(fallbackOK),
		strconv.FormatBool(nodeCaps.XrayXHTTP.OK),
		strconv.FormatBool(nodeCaps.XrayFinalmask.OK),
		strconv.FormatBool(nodeCaps.XrayMKCPLegacy.OK),
		strconv.FormatBool(nodeCaps.XraySessionID.OK),
		strconv.FormatBool(nodeCaps.XrayHysteria2.OK),
		strconv.FormatBool(nodeCaps.XrayFlatOutbound.OK),
		strconv.FormatBool(freedomBlock),
		strconv.FormatBool(apiInbound),
		strconv.FormatBool(in.Routing.XrayForeignAPI), strconv.FormatBool(in.Routing.XrayObservatory),
		strconv.FormatBool(apiOK), strconv.Itoa(apiPort),
		string(in.Sections[GroupsSection]), string(in.Sections[RulesSection]), string(in.Sections[ProbeSection]),
		string(in.Live[LiveKeySelection]),
		strings.Join(forceTags, ","), forceGroupID(forceGroup),
		// Перехват DNS: живые данные, параметры и секция DNS Xray (её значение —
		// часть объекта dns при перехвате). Смена любого пересобирает файлы.
		string(in.Live[configlayer.LiveKeyDNSTakeover]),
		string(in.Sections[configlayer.SectionDNSTakeover]),
		string(in.Sections[configlayer.SectionXrayDNS]),
	}
	for _, n := range cat.Xray {
		parts = append(parts, n.Ref, n.XrayTag, n.Node.Name, n.Node.Text)
	}
	// Подготовка постоянного loopback-слота замера (xcp-spd-in -> xcp-spd-out).
	// Отказ подготовки (версия ниже порога, коллизия тегов) не валит «Применить»:
	// путь просто не пишется.
	var speedEmit speedXrayEmit
	if s.speedXrayAllowed() {
		speedEmit = s.syncSpeedXray(groups.Items, cat.Xray, in)
		parts = append(parts, "speed-xray", speedEmit.Generation)
	}
	key := hashParts(parts...)
	if files, ok := s.genGet(key); ok {
		return slices.Clone(files), nil
	}

	dnsLive, dnsOn := cores.XrayDNSTakeover(in)
	b := newXrayBuild(xrayBuild{
		groups: groups.Items, rules: rules, probe: probe, catalog: cat.Xray,
		live: liveSelection(in.Live), autoOK: autoOK, fallbackOK: fallbackOK,
		apiInbound: apiInbound,
		forceTags:  forceTags, forceGroup: forceGroup,
		foreignAPI: in.Routing.XrayForeignAPI, foreignObservatory: in.Routing.XrayObservatory,
		apiOK: apiOK, apiPort: apiPort,
		sections: in.Sections, dnsLive: dnsLive, dnsOn: dnsOn,
		nodeCaps: nodeCaps, hasCaps: true, freedomBlock: freedomBlock,
	})
	if speedEmit.ready() {
		b.speed = &speedEmit
	}
	files, err := b.build()
	if err != nil {
		return nil, err
	}
	s.genPut(key, files)
	return slices.Clone(files), nil
}

// forceProxyTarget возвращает группу, в которую идут входящие force-proxy*:
// force_proxy_group секции «Входящие» ядра, а если не задана — группа «Прокси».
// false — выбранной группы нет (удалена или не создана).
func forceProxyTarget(in configlayer.Input, groups []Group, kernel string) (Group, bool) {
	section := configlayer.SectionXrayInbounds
	if kernel == configlayer.KernelMihomo {
		section = configlayer.SectionMihomoInbounds
	}
	if id := configlayer.DesiredCores(in.Sections)[section].ForceProxyGroup; id != "" {
		for _, g := range groups {
			if g.ID == id {
				return g, true
			}
		}
		return Group{}, false
	}
	if g := findGroupByName(groups, defaultProxyGroupName); g != nil {
		return *g, true
	}
	return Group{}, false
}

// forceGroupID — ID выбранной группы для ключа кэша; пусто, если правила нет.
func forceGroupID(g *Group) string {
	if g == nil {
		return ""
	}
	return g.ID
}

// xrayAPIInboundPresent сообщает, есть ли входящий с тегом "api" в итоговой
// раскладке Xray: либо в чужих файлах (in.Routing.XrayAPIInbound), либо во
// взятой панелью секции inbounds (ScanXrayKeyFiles пропускает файлы панели,
// поэтому после взятия inbounds чужой флаг сбрасывается, а входящий остаётся
// в 03_inbounds.xcp-inbounds.json).
func xrayAPIInboundPresent(in configlayer.Input) bool {
	if in.Routing.XrayAPIInbound {
		return true
	}
	cs := configlayer.DesiredCores(in.Sections)[configlayer.SectionXrayInbounds]
	if !cs.Managed || len(bytes.TrimSpace(cs.Value)) == 0 {
		return false
	}
	var items []struct {
		Tag string `json:"tag"`
	}
	if json.Unmarshal(cs.Value, &items) != nil {
		return false
	}
	for _, it := range items {
		if it.Tag == "api" {
			return true
		}
	}
	return false
}

// xrayForceProxyTags возвращает теги входящих force-proxy* Xray: из чужих файлов
// configs/ (факты слоя) и из взятой секции «Входящие»; без повторов, по алфавиту.
// Только точные теги force-proxy (configlayer.IsForceProxyTag): чужие файлы не подменяют другие правила
// (T-147-41).
func xrayForceProxyTags(in configlayer.Input) []string {
	var out []string
	add := func(tag string) {
		if configlayer.IsForceProxyTag(tag) && !slices.Contains(out, tag) {
			out = append(out, tag)
		}
	}
	for _, tag := range in.Routing.XrayForceProxyTags {
		add(tag)
	}
	if cs := configlayer.DesiredCores(in.Sections)[configlayer.SectionXrayInbounds]; cs.Managed {
		for _, tag := range cores.XrayKeepTags(cs.Value) {
			add(tag)
		}
	}
	sort.Strings(out)
	return out
}

// mihomoForceProxyNames возвращает имена listeners force-proxy* взятой секции
// «Входящие» Mihomo в порядке значения.
func mihomoForceProxyNames(s configlayer.Sections) []string {
	var out []string
	for _, name := range cores.MihomoListenerNames(s) {
		if configlayer.IsForceProxyTag(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}
