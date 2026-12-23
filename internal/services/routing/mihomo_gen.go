package routing

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/cores"
	"github.com/shisui1511/xkeen-control-panel/internal/services/sources"
)

// mihomoGenID — идентификатор генератора Mihomo в реестре слоя.
const mihomoGenID = "routing_mihomo"

// Значения групп профиля панели. Основное, sniffer, dns, входящие и «Прочие
// ключи» профиля берутся из секций Mihomo (cores.MihomoProfileParts), здесь
// остаются только значения групп.
const (
	// mihomoTolerance — допуск url-test в миллисекундах: группа не перескакивает
	// на узел, выигрывающий меньше.
	mihomoTolerance = 50
	// mihomoEmptyFallback — куда уходит трафик пустой группы: пустая группа Mihomo
	// без этого ключа отдаёт трафик в COMPATIBLE (DIRECT), RESEARCH Pitfall 2.
	mihomoEmptyFallback = mihomoReject
	// proxyProviderDir — каталог провайдеров узлов в каталоге Mihomo.
	proxyProviderDir = "proxy_providers"
)

// hiddenGroupSuffix — суффикс скрытой группы основных узлов «резерва».
const hiddenGroupSuffix = "-main"

// LiveKeyHiddenTail — ключ State.Live со снимком служебного хвоста DIRECT/REJECT
// групп только из провайдера (D-13): JSON {"all": bool, "groups": [ID…]} с ID по
// возрастанию; пустой снимок — ключа нет. Пишет его только сверка хвоста арбитра
// (Arbiter.syncTail) одной записью с манифестом; генератор, модели выбора, вид и
// предпросмотр читают его отсюда, поэтому модель выбора совпадает с профилем ядра.
// В selectionLiveKeys ключ не входит: смена снимка меняет форму профиля.
const LiveKeyHiddenTail = "hidden_tail"

// hiddenTail — снимок служебного хвоста: All — хвост пишется всем ручным группам
// (включён общий лимит block/direct), Groups — ID групп со своим таким лимитом.
type hiddenTail struct {
	All    bool     `json:"all"`
	Groups []string `json:"groups"`
}

// has — группе gid только из провайдера пишется служебный хвост.
func (t hiddenTail) has(gid string) bool {
	return t.All || slices.Contains(t.Groups, gid)
}

// readHiddenTail разбирает снимок LiveKeyHiddenTail; нет ключа или значение
// повреждено — пустой снимок. ID приводятся к порядку по возрастанию без повторов.
func readHiddenTail(live configlayer.Sections) hiddenTail {
	raw, ok := live[LiveKeyHiddenTail]
	if !ok || isEmptyRaw(raw) {
		return hiddenTail{}
	}
	var t hiddenTail
	if err := json.Unmarshal(raw, &t); err != nil {
		return hiddenTail{}
	}
	sort.Strings(t.Groups)
	t.Groups = slices.Compact(t.Groups)
	return t
}

// mihomoGen — генератор профиля Mihomo: секции ядра, провайдеры, группы и правила.
type mihomoGen struct{ s *Service }

// ID — идентификатор генератора в реестре.
func (mihomoGen) ID() string { return mihomoGenID }

// Generate выдаёт профиль панели и файлы провайдеров списков. Mihomo не
// установлен или панель не держит Mihomo (routing.managed=false или mihomo=false) —
// файлов нет (D-01, D-11 из 147.1).
func (g mihomoGen) Generate(in configlayer.Input, installed configlayer.InstalledKernels) ([]configlayer.GeneratedFile, error) {
	if !installed.Mihomo || !configlayer.DesiredRouting(in.Sections).ManagedFor(configlayer.KernelMihomo) {
		return nil, nil
	}
	return g.s.generateMihomo(in, installed)
}

// mihomoGroup — материализованная группа: что стоит в proxy-groups.
type mihomoGroup struct {
	g Group
	// proxies — итоговый упорядоченный список proxies ручной группы: участник по
	// умолчанию первым, затем выпущенные вложенные группы и DIRECT/REJECT с первого
	// места, копии узлов, DIRECT/REJECT не с первого места и в самом конце
	// служебный хвост DIRECT/REJECT (D-13).
	proxies []string
	// names — ручная группа: ссылка узла состава → его имя в группе профиля (имя
	// копии или имя в файле провайдера); по ним идут выбор и сверка Mihomo.
	names map[string]string
	// copies — имена копий отдельных узлов в proxies групп «авто» и «резерв».
	copies []string
	// use и filter — провайдеры источников и точные имена узлов из них
	// (exactFilter); пустой filter — берутся все узлы провайдеров.
	use    []string
	filter string
	// reserve — имя копии резервного узла; пусто — REJECT.
	reserve string
}

// mihomoBuild — расчёт профиля для одного входа. Только чтение и память.
type mihomoBuild struct {
	groups   []Group
	rules    RulesConfig
	probe    ProbeConfig
	catalog  []sources.CatalogNode
	ports    configlayer.MihomoPorts
	groupsOK bool
	// sections — секции черновика или применённого состояния: из них профиль
	// берёт ключи секций Mihomo (основное, sniffer, dns, входящие, прочие ключи).
	sections configlayer.Sections
	// live — живые данные входа: из Live[dns_takeover] часть dns узнаёт, что
	// перехват DNS роутера включён и где резолвер прошивки (takeoverDNS).
	live configlayer.Sections
	// tail — снимок служебного хвоста групп только из провайдера (LiveKeyHiddenTail
	// входа): его задают все построения — генератор из in.Live, модели выбора из
	// Live применённого состояния.
	tail hiddenTail
	// forceNames — имена listeners force-proxy* (D-12); forceGroup — группа, в
	// которую их ведут строки IN-NAME первыми. Пусто или nil — строк нет.
	forceNames []string
	forceGroup *Group
	// speed — слушатель и скрытая группа замера xcp-spd-grp. nil — обычный профиль.
	speed          *speedMihomoEmit
	speedProxies   []string
	speedUse       []string
	speedNodeNames map[string]string

	byID      map[string]*Group
	nodeByRef map[string]sources.CatalogNode
	res       map[string]Resolved
	emit      map[string]bool
	visiting  map[string]bool
	// pick — участник по умолчанию ручной группы в Mihomo (D-36): ID группы →
	// результат effectiveSelection с пустым выбором; пусто — группа не выпущена.
	pick map[string]string

	lists     map[string]*mihomoList
	providers []mihomoProvider

	shapes []*mihomoGroup
	// shapeByID — форма выпущенной группы по её ID.
	shapeByID map[string]*mihomoGroup
	used      map[string]bool
	copyName  map[string]string
	copies    []*yaml.Node
}

// newMihomoBuild готовит расчёт: состав каждой группы по списку узлов Mihomo.
func newMihomoBuild(b mihomoBuild) *mihomoBuild {
	b.byID = make(map[string]*Group, len(b.groups))
	b.nodeByRef = make(map[string]sources.CatalogNode, len(b.catalog))
	b.res = make(map[string]Resolved, len(b.groups))
	b.emit = map[string]bool{}
	b.visiting = map[string]bool{}
	b.pick = map[string]string{}
	b.shapeByID = map[string]*mihomoGroup{}
	b.used = map[string]bool{}
	b.copyName = map[string]string{}
	for i := range b.groups {
		b.byID[b.groups[i].ID] = &b.groups[i]
	}
	for _, n := range b.catalog {
		b.nodeByRef[n.Ref] = n
	}
	for _, g := range b.groups {
		b.res[g.ID] = Resolve(g, b.catalog, b.groups)
	}
	return &b
}

// hiddenName — имя скрытой группы основных узлов «резерва».
func hiddenName(id string) string { return GroupTag(id) + hiddenGroupSuffix }

// mains — основные узлы группы: состав без резервного узла «резерва».
func (b *mihomoBuild) mains(g Group) []sources.CatalogNode {
	all := b.res[g.ID].Nodes
	if g.Mode != ModeFallback || g.Reserve == "" {
		return all
	}
	return withoutRef(all, g.Reserve)
}

// withoutRef возвращает узлы без узла с такой ссылкой.
func withoutRef(list []sources.CatalogNode, ref string) []sources.CatalogNode {
	out := make([]sources.CatalogNode, 0, len(list))
	for _, n := range list {
		if n.Ref != ref {
			out = append(out, n)
		}
	}
	return out
}

// manualPick возвращает участника по умолчанию ручной группы в Mihomo — тот же
// расчёт D-36, что у Xray (xrayBuild.selection): effectiveSelection с пустым выбором
// по участникам группы и узлам её состава по каталогу Mihomo. DIRECT и REJECT
// берутся, только если стоят первыми; вложенная группа — если она выпущена. Пусто —
// действующего участника нет.
func (b *mihomoBuild) manualPick(g Group) string {
	avail := func(member string) bool {
		if id, ok := strings.CutPrefix(member, memberGroup); ok {
			return b.byID[id] != nil && b.isEmitted(id)
		}
		// DIRECT и REJECT допустимы всегда, ссылки узлов приходят из состава группы.
		return true
	}
	return effectiveSelection(g, "", avail, nodeRefs(b.res[g.ID].Nodes)...)
}

// isEmitted сообщает, что группа материализуется в профиле Mihomo. Ручная группа
// выпускается по тому же правилу D-36, что xrayBuild.selection: только если у неё
// есть участник по умолчанию (manualPick); иначе она не выпускается, а цели правил
// на неё — REJECT (mihomoTarget), как xcp-block у Xray (D-13). Группы «авто» и
// «резерв» без основных узлов не выпускаются; ниже порога FeatureMihomoGroups
// группы не выпускаются вовсе (D-45).
func (b *mihomoBuild) isEmitted(id string) bool {
	if !b.groupsOK {
		return false
	}
	if v, ok := b.emit[id]; ok {
		return v
	}
	g := b.byID[id]
	if g == nil || b.visiting[id] {
		// Цикл вложенности блокирует проверка; генератор не зацикливается.
		return false
	}
	b.visiting[id] = true
	var ok bool
	if g.Mode == ModeManual {
		p := b.manualPick(*g)
		b.pick[id] = p
		ok = p != ""
	} else {
		ok = len(b.mains(*g)) > 0
	}
	delete(b.visiting, id)
	b.emit[id] = ok
	return ok
}

// split делит узлы группы на покрытые провайдерами с фильтрами (use) и отдельные
// узлы (Picks), которых use+filter не выбирают.
func (b *mihomoBuild) split(g Group) (base, picks []sources.CatalogNode) {
	plain := g
	plain.Picks = nil
	inBase := make(map[string]bool)
	for _, n := range Resolve(plain, b.catalog, nil).Nodes {
		inBase[n.Ref] = true
	}
	for _, n := range b.res[g.ID].Nodes {
		if inBase[n.Ref] {
			base = append(base, n)
		} else {
			picks = append(picks, n)
		}
	}
	return base, picks
}

// sourcesOf — источники узлов по порядку идентификаторов, без повторов.
func sourcesOf(list []sources.CatalogNode) []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range list {
		if !seen[n.Source] {
			seen[n.Source] = true
			out = append(out, n.Source)
		}
	}
	sort.Strings(out)
	return out
}

// exactFilter возвращает filter Mihomo для use=sourcesOf(list), который выбирает
// из провайдеров ровно узлы list; пусто — фильтр не нужен (в источниках нет других
// узлов). Состав группы считает только Resolve: по именам для показа и движком Go,
// а Mihomo фильтровал бы имена файла провайдера (после uniqueName) своим движком,
// поэтому фильтры группы в профиль не переносятся, а пишется список точных имён.
// ok=false — так выбрать нельзя: разные узлы списка (разные Ref, обычно из
// разных источников) носят одно имя, либо узел тех же источников вне списка
// носит имя узла списка. Имя уникально только внутри провайдера источника, а
// выбор, сверка и «Сейчас» идут по имени, поэтому группа пишется копиями с
// различимыми именами (copyOf/freeName). Повтор одного Ref неоднозначностью не
// считается. Обратная кавычка в filter Mihomo разделяет выражения и
// записывается кодом.
func (b *mihomoBuild) exactFilter(list []sources.CatalogNode) (filter string, ok bool) {
	use := sourcesOf(list)
	in := make(map[string]bool, len(list))
	names := make(map[string]bool, len(list))
	owner := make(map[string]string, len(list))
	for _, n := range list {
		if ref, seen := owner[n.MihomoName]; seen && ref != n.Ref {
			return "", false
		}
		owner[n.MihomoName] = n.Ref
		in[n.Ref] = true
		names[n.MihomoName] = true
	}
	other := false
	for _, n := range b.catalog {
		if in[n.Ref] || !slices.Contains(use, n.Source) {
			continue
		}
		if names[n.MihomoName] {
			return "", false
		}
		other = true
	}
	if !other {
		return "", true
	}
	parts := make([]string, 0, len(names))
	for name := range names {
		parts = append(parts, strings.ReplaceAll(regexp.QuoteMeta(name), "`", `\x60`))
	}
	sort.Strings(parts)
	return "^(?:" + strings.Join(parts, "|") + ")$", true
}

// freeName подбирает имя, которого нет среди занятых (группы, скрытые группы,
// зарезервированные слова и другие копии): дубли получают суффикс « 2», « 3».
func (b *mihomoBuild) freeName(base string) string {
	if strings.HasPrefix(strings.ToLower(base), "xcp-spd-") {
		base = "node-" + base
	}
	taken := func(s string) bool {
		if b.used[s] || strings.HasPrefix(strings.ToLower(s), "xcp-spd-") {
			return true
		}
		for _, r := range reservedNames {
			if strings.EqualFold(s, r) {
				return true
			}
		}
		return false
	}
	name := base
	for i := 2; taken(name); i++ {
		name = base + " " + strconv.Itoa(i)
	}
	b.used[name] = true
	return name
}

// clashProxyNode строит YAML-узел копии узла под заданным именем: тот же вид, что
// у файла провайдера источника (порядок ключей и кавычки задаёт nodes.ClashFile).
func clashProxyNode(n nodes.Node, name string) (*yaml.Node, error) {
	p, err := nodes.ClashProxy(n, name)
	if err != nil {
		return nil, err
	}
	data, err := nodes.ClashFile([]map[string]any{p})
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) != 1 || len(doc.Content[0].Content) != 2 || len(doc.Content[0].Content[1].Content) != 1 {
		return nil, errors.New("routing: неожиданный вид прокси")
	}
	return doc.Content[0].Content[1].Content[0], nil
}

// copyOf возвращает имя копии отдельного узла в proxies профиля; копия одна на
// узел и общая для всех групп. Пусто — узел не записывается для Mihomo, группа
// на него не ссылается.
func (b *mihomoBuild) copyOf(n sources.CatalogNode) string {
	if name, ok := b.copyName[n.Ref]; ok {
		return name
	}
	base := n.MihomoName
	if base == "" {
		base = n.Display
	}
	name := b.freeName(base)
	node, err := clashProxyNode(n.Node, name)
	if err != nil {
		// Вердикт каталога OK означает, что пробная эмиссия прошла; сюда не доходим.
		log.Printf("[routing] узел %s не записан копией для Mihomo", n.Ref)
		b.copyName[n.Ref] = ""
		return ""
	}
	b.copyName[n.Ref] = name
	b.copies = append(b.copies, node)
	return name
}

// copiesOf возвращает имена копий узлов списка.
func (b *mihomoBuild) copiesOf(list []sources.CatalogNode) []string {
	var out []string
	for _, n := range list {
		if name := b.copyOf(n); name != "" {
			out = append(out, name)
		}
	}
	return out
}

// prepare считает материализацию групп: состав, провайдеры, фильтры и копии узлов.
func (b *mihomoBuild) prepare() {
	for _, g := range b.groups {
		b.used[g.Name] = true
		b.used[hiddenName(g.ID)] = true
	}
	// Всегда резервируем служебные имена контура замера скорости независимо от
	// наличия b.speed, чтобы имена пользовательских копий (b.copyName) были 100%
	// одинаковыми в generateMihomo (speed != nil) и selection/runtime (speed == nil).
	b.used[speedMihomoGroup] = true
	b.used[speedMihomoListener] = true
	if !b.groupsOK {
		return
	}
	for _, g := range b.groups {
		if b.isEmitted(g.ID) {
			mg := b.shapeOf(g)
			b.shapes = append(b.shapes, mg)
			b.shapeByID[g.ID] = mg
		}
	}
	if b.speed != nil && b.speed.ready() {
		b.prepareSpeedGroup()
	}
}

type speedNameSeen struct {
	ref    string
	source string
}

// prepareSpeedGroup собирает скрытую служебную группу xcp-spd-grp: первым
// элементом всегда стоит REJECT, провайдеры со строго уникальными во всём
// каталоге именами подключаются через use, а источники с коллизиями имён узлов
// (оба источника пары, либо пересечение с именами групп / зарезервированными
// именами) материализуются через выделенные служебные копии xcp-spd-n-<ref>,
// не мутируя b.copyName и имена пользовательских групп.
func (b *mihomoBuild) prepareSpeedGroup() {
	b.speedNodeNames = make(map[string]string, len(b.catalog))
	b.speedProxies = []string{mihomoReject}

	groupOrReserved := b.speedBlockedNames()
	badSource := b.detectBadSpeedSources(groupOrReserved)
	b.speedUse = uses(b.goodSpeedSources(badSource))
	b.assignSpeedNodes(badSource, groupOrReserved)
}

func (b *mihomoBuild) speedBlockedNames() map[string]bool {
	blocked := make(map[string]bool)
	for _, g := range b.groups {
		blocked[g.Name] = true
		blocked[hiddenName(g.ID)] = true
	}
	blocked[speedMihomoGroup] = true
	blocked[speedMihomoListener] = true
	return blocked
}

func isSpeedBlockedName(s string, blocked map[string]bool) bool {
	if s == "" || blocked[s] || strings.HasPrefix(strings.ToLower(s), "xcp-spd-") {
		return true
	}
	for _, r := range reservedNames {
		if strings.EqualFold(s, r) {
			return true
		}
	}
	return false
}

// detectBadSpeedSources определяет источники с дублирующимися в каталоге
// именами или пересечениями с именами групп / зарезервированными именами
// (помечаются оба источника конфликтной пары, чтобы top-level proxies не перекрыл use:).
func (b *mihomoBuild) detectBadSpeedSources(blocked map[string]bool) map[string]bool {
	nameOwner := make(map[string]speedNameSeen, len(b.catalog))
	badSource := make(map[string]bool)
	for _, n := range b.catalog {
		if isSpeedBlockedName(n.MihomoName, blocked) {
			badSource[n.Source] = true
			continue
		}
		if prev, seen := nameOwner[n.MihomoName]; seen && prev.ref != n.Ref {
			badSource[prev.source] = true
			badSource[n.Source] = true
		} else if !seen {
			nameOwner[n.MihomoName] = speedNameSeen{ref: n.Ref, source: n.Source}
		}
	}
	return badSource
}

func (b *mihomoBuild) goodSpeedSources(badSource map[string]bool) []string {
	var useSrc []string
	for _, srcID := range sourcesOf(b.catalog) {
		if !badSource[srcID] {
			useSrc = append(useSrc, srcID)
		}
	}
	return useSrc
}

func (b *mihomoBuild) assignSpeedNodes(badSource, groupOrReserved map[string]bool) {
	speedUsed := make(map[string]bool)
	for k := range groupOrReserved {
		speedUsed[k] = true
	}
	for _, n := range b.catalog {
		if !badSource[n.Source] {
			speedUsed[n.MihomoName] = true
			b.speedNodeNames[n.Ref] = n.MihomoName
		}
	}
	for _, n := range b.catalog {
		if !badSource[n.Source] {
			continue
		}
		name := b.speedCopyOf(n, speedUsed)
		if name == "" {
			continue
		}
		b.speedNodeNames[n.Ref] = name
		if !slices.Contains(b.speedProxies, name) {
			b.speedProxies = append(b.speedProxies, name)
		}
	}
}

func (b *mihomoBuild) speedCopyOf(n sources.CatalogNode, speedUsed map[string]bool) string {
	base := "xcp-spd-n-" + n.Ref
	name := base
	for i := 2; speedUsed[name]; i++ {
		name = base + "-" + strconv.Itoa(i)
	}
	node, err := clashProxyNode(n.Node, name)
	if err != nil {
		log.Printf("[routing] узел %s не записан служебной копией замера для Mihomo", n.Ref)
		return ""
	}
	speedUsed[name] = true
	b.used[name] = true
	b.copies = append(b.copies, node)
	return name
}

// shapeOf описывает материализацию одной группы.
func (b *mihomoBuild) shapeOf(g Group) *mihomoGroup {
	if g.Mode == ModeManual {
		return b.manualShape(g)
	}
	mg := &mihomoGroup{g: g}
	base, picks := b.split(g)

	if g.Mode == ModeFallback {
		var reserve *sources.CatalogNode
		if n, ok := b.nodeByRef[g.Reserve]; ok && g.Reserve != "" {
			reserve = &n
		}
		// Основные узлы — без резервного: если он входит в источник группы,
		// точный фильтр его не выбирает, а при совпадении имён основные узлы
		// пишутся копиями.
		baseMains := withoutRef(base, g.Reserve)
		if filter, ok := b.exactFilter(baseMains); !ok {
			mg.copies = append(mg.copies, b.copiesOf(baseMains)...)
		} else if len(baseMains) > 0 {
			mg.use, mg.filter = sourcesOf(baseMains), filter
		}
		mg.copies = append(mg.copies, b.copiesOf(withoutRef(picks, g.Reserve))...)
		if reserve != nil {
			mg.reserve = b.copyOf(*reserve)
		}
		return mg
	}

	if filter, ok := b.exactFilter(base); !ok {
		mg.copies = b.copiesOf(base)
	} else if len(base) > 0 {
		mg.use, mg.filter = sourcesOf(base), filter
	}
	mg.copies = append(mg.copies, b.copiesOf(picks)...)
	return mg
}

// manualShape описывает ручную группу (select) по правилу D-36. Первым в proxies
// стоит участник по умолчанию p (manualPick), затем выпущенные вложенные группы и
// DIRECT/REJECT с первого места, копии узлов и в конце DIRECT/REJECT не с первого
// места: DIRECT и REJECT по умолчанию не выбираются, пока не стоят первыми среди
// участников, и идут после узлов группы. Mihomo перечисляет узлы use после
// proxies, поэтому при узле по умолчанию и таких участниках (или копиях Picks)
// узлы группы пишутся копиями без use: ни DIRECT, ни REJECT не оказываются перед
// узлами, а Mihomo до первой сверки выбирает p.
//
// Служебный хвост (D-13, гибрид по Open Question 1): в самом конце proxies стоят
// DIRECT и REJECT, которых ещё нет в группе, — на них арбитр ставит группу при
// удержании лимитом block/direct (PUT /proxies/<группа> принимается, только если
// вариант стоит в proxies). Варианты невидимы пользователю: в состав и вид они не
// входят, по умолчанию не выбираются и первыми не стоят. Особая форма «только
// провайдер» — узел по умолчанию из провайдера без копий (pIsBase && !copyAll):
// proxies без хвоста пуст, и хвост вынудил бы копии узлов вместо use (иначе первым
// оказался бы служебный вариант). Такой группе хвост и копии пишутся, только пока
// её включает снимок Live hidden_tail (b.tail, свой или общий включённый лимит
// block/direct); иначе группа прежняя — use и filter без хвоста. Снимок пишет
// только сверка арбитра, все построения читают его из Live.
func (b *mihomoBuild) manualShape(g Group) *mihomoGroup {
	mg := &mihomoGroup{g: g, names: map[string]string{}}
	base, picks := b.split(g)
	p := b.pick[g.ID]

	var lead, tail []string
	idx := 0
	for _, m := range g.Members {
		if memberString(m) == "" {
			continue
		}
		first := idx == 0
		idx++
		switch m.Kind {
		case KindDirect, KindReject:
			name := mihomoDirect
			if m.Kind == KindReject {
				name = mihomoReject
			}
			if first {
				lead = append(lead, name)
			} else {
				tail = append(tail, name)
			}
		case KindGroup:
			if x := b.byID[m.ID]; x != nil && b.isEmitted(m.ID) {
				lead = append(lead, x.Name)
			}
		}
	}

	pRef, pIsNode := strings.CutPrefix(p, memberNode)
	pIsBase := false
	if pIsNode {
		for _, n := range base {
			pIsBase = pIsBase || n.Ref == pRef
		}
	}
	filter, exact := b.exactFilter(base)
	copyAll := len(base) > 0 && (!exact || (pIsNode && (len(tail) > 0 || (pIsBase && len(picks) > 0))))
	if !copyAll && len(base) > 0 {
		// Копия отдельного узла может получить имя узла провайдера из состава
		// (одноимённые узлы разных источников): тогда в группе два участника с
		// одним именем, и выбор по имени ставит не тот узел. Копии одни на узел
		// (copyOf), поэтому ранний расчёт имени не меняет итог.
		inBase := make(map[string]bool, len(base))
		for _, n := range base {
			inBase[n.MihomoName] = true
		}
		for _, n := range picks {
			if name := b.copyOf(n); name != "" && inBase[name] {
				copyAll = true
				break
			}
		}
	}

	// Особая форма «только провайдер»: lead, копии и tail пусты (узел по умолчанию
	// из провайдера исключает и первые DIRECT/REJECT и группы, и отдельные узлы, и
	// DIRECT/REJECT не с первого места — они дали бы copyAll выше).
	hidden := true
	if pIsBase && !copyAll {
		hidden = b.tail.has(g.ID)
		copyAll = hidden
	}

	var copies []string
	if copyAll {
		for _, n := range b.res[g.ID].Nodes {
			name := b.copyOf(n)
			mg.names[n.Ref] = name
			if name != "" {
				copies = append(copies, name)
			}
		}
	} else {
		if len(base) > 0 {
			mg.use, mg.filter = sourcesOf(base), filter
		}
		for _, n := range base {
			mg.names[n.Ref] = n.MihomoName
		}
		for _, n := range picks {
			name := b.copyOf(n)
			mg.names[n.Ref] = name
			if name != "" {
				copies = append(copies, name)
			}
		}
	}

	pName := ""
	switch {
	case p == memberDirect:
		pName = mihomoDirect
	case p == memberReject:
		pName = mihomoReject
	case pIsNode:
		pName = mg.names[pRef]
		if pIsBase && !copyAll {
			// Узел провайдера в proxies не пишется: Mihomo берёт первый узел use.
			pName = ""
		}
	case strings.HasPrefix(p, memberGroup):
		if x := b.byID[strings.TrimPrefix(p, memberGroup)]; x != nil {
			pName = x.Name
		}
	}
	if pName != "" {
		mg.proxies = append(mg.proxies, pName)
	}
	for _, list := range [][]string{lead, copies, tail} {
		for _, name := range list {
			if name != pName {
				mg.proxies = append(mg.proxies, name)
			}
		}
	}
	// Служебный хвост D-13 — после всех участников; пустой proxies (копии не
	// записались) хвост не получает: служебный вариант не может стать первым.
	if hidden && len(mg.proxies) > 0 {
		for _, name := range []string{mihomoDirect, mihomoReject} {
			if !slices.Contains(mg.proxies, name) {
				mg.proxies = append(mg.proxies, name)
			}
		}
	}
	return mg
}

// --- YAML ---

func yKey(k string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k} }

// yStr — строка: yaml.v3 сам берёт кавычки там, где обычная запись читалась бы
// как другой тип или ломала бы разбор (двоеточие, решётка, апостроф).
func yStr(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }

func yInt(i int) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(i)}
}

func yBool(v bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(v)}
}

// ySeq — последовательность строк; flow — в одну строку.
func ySeq(items []string, flow bool) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode}
	if flow {
		n.Style = yaml.FlowStyle
	}
	for _, s := range items {
		n.Content = append(n.Content, yStr(s))
	}
	return n
}

// yMap — отображение из пар «ключ, значение» в заданном порядке.
func yMap(pairs ...any) *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	for i := 0; i+1 < len(pairs); i += 2 {
		n.Content = append(n.Content, yKey(pairs[i].(string)), pairs[i+1].(*yaml.Node))
	}
	return n
}

// providersSection — провайдеры узлов источников: файлы proxy_providers/xcp-<id>.yaml
// панели. nil — источников с узлами Mihomo нет.
func providersSection(srcs []string) *yaml.Node {
	if len(srcs) == 0 {
		return nil
	}
	m := &yaml.Node{Kind: yaml.MappingNode}
	for _, id := range srcs {
		name := providerName(id)
		m.Content = append(m.Content, yKey(name), yMap(
			"type", yStr("file"),
			"path", yStr("./"+proxyProviderDir+"/"+name+".yaml"),
			"health-check", yMap("enable", yBool(false)),
		))
	}
	return yMap("proxy-providers", m)
}

// ruleProvidersSection — текстовые провайдеры правил из списков dat. nil —
// списков нет.
func ruleProvidersSection(ps []mihomoProvider) *yaml.Node {
	if len(ps) == 0 {
		return nil
	}
	m := &yaml.Node{Kind: yaml.MappingNode}
	for _, p := range ps {
		m.Content = append(m.Content, yKey(p.name), yMap(
			"type", yStr("file"),
			"behavior", yStr(p.behavior),
			"format", yStr("text"),
			"path", yStr("./"+mihomoRuleProviderDir+"/"+p.name+".txt"),
		))
	}
	return yMap("rule-providers", m)
}

// proxiesSection — копии отдельных и резервных узлов. nil — копий нет.
func proxiesSection(b *mihomoBuild) *yaml.Node {
	if len(b.copies) == 0 {
		return nil
	}
	return yMap("proxies", &yaml.Node{Kind: yaml.SequenceNode, Content: b.copies})
}

// groupNode собирает группу Mihomo. Ключи идут в постоянном порядке; фильтры
// пишутся только вместе с use.
func (b *mihomoBuild) groupNode(name, typ string, hidden bool, proxies, use []string, filter string, probe bool) *yaml.Node {
	if len(proxies) == 0 && len(use) == 0 {
		// Копии узлов не записались: группа без участников ушла бы в COMPATIBLE.
		proxies = []string{mihomoReject}
	}
	n := &yaml.Node{Kind: yaml.MappingNode}
	add := func(k string, v *yaml.Node) { n.Content = append(n.Content, yKey(k), v) }
	add("name", yStr(name))
	add("type", yStr(typ))
	if hidden {
		add("hidden", yBool(true))
	}
	if len(proxies) > 0 {
		add("proxies", ySeq(proxies, false))
	}
	if len(use) > 0 {
		add("use", ySeq(use, false))
		if filter != "" {
			add("filter", yStr(filter))
		}
	}
	if probe {
		add("url", yStr(b.probe.URL))
		add("interval", yInt(b.probe.IntervalS))
		add("timeout", yInt(b.probe.TimeoutS*1000))
		if typ == "url-test" {
			add("tolerance", yInt(mihomoTolerance))
			add("lazy", yBool(true))
		}
	}
	add("empty-fallback", yStr(mihomoEmptyFallback))
	return n
}

// providerName — имя провайдера профиля с узлами источника id.
func providerName(id string) string { return "xcp-" + id }

// uses приводит имена источников к именам провайдеров профиля.
func uses(srcs []string) []string {
	out := make([]string, 0, len(srcs))
	for _, id := range srcs {
		out = append(out, providerName(id))
	}
	return out
}

// groupsSection — proxy-groups: ручная группа — select, «авто» — url-test,
// «резерв» — fallback из скрытой url-test по основным узлам и резервного узла
// (без резерва — REJECT). Первым в proxies select стоит участник по умолчанию D-36,
// DIRECT и REJECT не с первого места идут после узлов группы, служебный хвост
// DIRECT/REJECT (D-13) — в самом конце (manualShape). У
// каждой группы empty-fallback: REJECT. nil — групп нет.
func groupsSection(b *mihomoBuild) *yaml.Node {
	hasSpeed := b.groupsOK && b.speed != nil && b.speed.ready() && (len(b.speedProxies) > 0 || len(b.speedUse) > 0)
	if len(b.shapes) == 0 && !hasSpeed {
		return nil
	}
	seq := &yaml.Node{Kind: yaml.SequenceNode}
	for _, mg := range b.shapes {
		g := mg.g
		switch g.Mode {
		case ModeManual:
			seq.Content = append(seq.Content, b.groupNode(g.Name, "select", false, mg.proxies, uses(mg.use), mg.filter, false))
		case ModeAuto:
			seq.Content = append(seq.Content, b.groupNode(g.Name, "url-test", false, mg.copies, uses(mg.use), mg.filter, true))
		case ModeFallback:
			hidden := hiddenName(g.ID)
			seq.Content = append(seq.Content, b.groupNode(hidden, "url-test", true, mg.copies, uses(mg.use), mg.filter, true))
			reserve := mg.reserve
			if reserve == "" {
				reserve = mihomoReject
			}
			seq.Content = append(seq.Content, b.groupNode(g.Name, "fallback", false, []string{hidden, reserve}, nil, "", true))
		}
	}
	if hasSpeed {
		seq.Content = append(seq.Content, b.groupNode(speedMihomoGroup, "select", true, b.speedProxies, b.speedUse, "", false))
	}
	return yMap("proxy-groups", seq)
}

// rulesSection — rules профиля.
func rulesSection(lines []string) *yaml.Node {
	return yMap("rules", ySeq(lines, false))
}

// profile собирает профиль панели: пять частей секций Mihomo (основное, sniffer,
// dns, входящие, прочие ключи; части без секции берутся из пресетов с портами
// прежнего профиля), затем маршрутизация панели: провайдеры, копии узлов,
// группы и правила. Ключи пользователя (hosts, ntp, sub-rules и др.) остаются в
// прежнем порядке, закреплённые значения дописаны в основное.
func (b *mihomoBuild) profile() ([]byte, error) {
	lines := []string{}
	if len(b.forceNames) > 0 && b.forceGroup != nil {
		// D-12: XKeen читает входящие force-proxy* и в Mihomo — строки идут раньше
		// правил пользователя. Группа не выпущена — цель REJECT (fail-closed).
		target := b.mihomoTarget(Target{Kind: KindGroup, ID: b.forceGroup.ID})
		for _, name := range b.forceNames {
			lines = append(lines, "IN-NAME,"+name+","+target)
		}
	}
	for i, r := range b.rules.Items {
		ls, err := b.mihomoLines(r)
		if err != nil {
			var ge *genError
			if errors.As(err, &ge) {
				return nil, genErr(ge.code, "правило "+strconv.Itoa(i+1))
			}
			return nil, err
		}
		lines = append(lines, ls...)
	}
	lines = append(lines, b.mihomoFinalLine())

	parts, err := cores.MihomoProfileParts(b.sections, b.ports)
	if err != nil {
		return nil, err
	}
	// Перехват DNS роутера (фаза 148): слушатель :53, серверы через группу-цель,
	// имена узлов и локальные зоны до туннеля. Без перехвата часть dns не меняется.
	if err := b.takeoverDNS(parts); err != nil {
		return nil, err
	}
	root := &yaml.Node{Kind: yaml.MappingNode}
	for _, part := range parts {
		root.Content = append(root.Content, part.Content...)
	}
	for _, sec := range []*yaml.Node{
		providersSection(sourcesOf(b.catalog)),
		ruleProvidersSection(b.providers),
		proxiesSection(b),
		groupsSection(b),
		rulesSection(lines),
	} {
		if sec != nil {
			root.Content = append(root.Content, sec.Content...)
		}
	}
	if b.speed != nil && b.speed.ready() {
		attachSpeedMihomoListener(root, *b.speed)
	}
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{root}}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// mihomoGroupsAvailable — группы, которые строит панель, доступны на версии
// Mihomo (D-45); неопределённая версия функции не выключает (T-144-05).
func (s *Service) mihomoGroupsAvailable() bool {
	return configlayer.FeatureAvailable(configlayer.KernelMihomo, s.d.KernelVersion(configlayer.KernelMihomo),
		configlayer.FeatureMihomoGroups) != configlayer.Unavailable
}

// generateMihomo разбирает секции и считает файлы: профиль панели и текстовые
// провайдеры списков dat.
func (s *Service) generateMihomo(in configlayer.Input, installed configlayer.InstalledKernels) ([]configlayer.GeneratedFile, error) {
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
	forceNames := mihomoForceProxyNames(in.Sections)
	var forceGroup *Group
	if g, ok := forceProxyTarget(in, groups.Items, configlayer.KernelMihomo); ok && len(forceNames) > 0 {
		forceGroup = &g
	}
	// Подготовка loopback-слушателя и скрытой группы замера xcp-spd-grp.
	// Отказ подготовки (версия ниже порога, коллизия имён) не валит «Применить».
	var speedEmit speedMihomoEmit
	if s.speedMihomoAllowed() {
		speedEmit = s.syncSpeedMihomo(groups.Items, cat.Mihomo, cores.MihomoListenerNames(in.Sections), in)
	}
	b := newMihomoBuild(mihomoBuild{
		groups: groups.Items, rules: rules, probe: probe, catalog: cat.Mihomo,
		ports: in.Routing.Mihomo, groupsOK: s.mihomoGroupsAvailable(),
		sections: in.Sections, live: in.Live, tail: readHiddenTail(in.Live),
		forceNames: forceNames, forceGroup: forceGroup,
	})
	if speedEmit.ready() {
		b.speed = &speedEmit
	}
	if err := b.collectLists(s.d.Lists); err != nil {
		return nil, err
	}
	b.prepare()
	profile, err := b.profile()
	if err != nil {
		return nil, err
	}
	files := []configlayer.GeneratedFile{{
		Kernel:  configlayer.KernelMihomo,
		RelPath: configlayer.PanelMihomoProfile,
		Kind:    configlayer.KindMihomoProfile,
		Content: profile,
	}}
	return append(files, s.providerFiles(b.providers)...), nil
}
