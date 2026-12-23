package routing

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routing/lists"
	"github.com/shisui1511/xkeen-control-panel/internal/services/sources"
	"github.com/shisui1511/xkeen-control-panel/internal/xrayapi"
)

// Имена групп по умолчанию (D-09). Это данные пользователя, не строки
// интерфейса: группы можно переименовать и удалить (D-37).
const (
	defaultAutoGroupName  = "Авто"
	defaultProxyGroupName = "Прокси"
)

// defaultWatchInterval — период опроса dat наблюдателем, если Deps.WatchInterval
// не задан (D-22).
const defaultWatchInterval = 60 * time.Second

// MihomoAPI — часть Clash API Mihomo, которая нужна выбору участника и пингу
// (используют 146-14 и 146-15).
type MihomoAPI interface {
	// ParseControllerConfig читает тип контроллера активного профиля.
	ParseControllerConfig() (services.ControllerInfo, error)
	// HasController сообщает, настроен ли Unix-контроллер Mihomo.
	HasController() bool
	// ProxyNow возвращает выбранного участника группы.
	ProxyNow(ctx context.Context, group string) (string, error)
	// SelectProxy выбирает участника группы.
	SelectProxy(ctx context.Context, group, name string) error
	// ProxyDelay измеряет задержку узла.
	ProxyDelay(ctx context.Context, name, testURL string, timeout time.Duration) (int, error)
	// ProviderProxyDelay измеряет задержку узла через его провайдер.
	ProviderProxyDelay(ctx context.Context, provider, name, testURL string, timeout time.Duration) (int, error)
	// ProxiesState читает текущий выбор и историю всех узлов одним запросом.
	ProxiesState(ctx context.Context) (map[string]services.ClashProxyState, error)
}

// Deps — зависимости сервиса. Создаются в cmd/xcp/main.go.
type Deps struct {
	// DataDir — каталог данных панели.
	DataDir string
	// Layer — слой «Конфигурация»: черновик, живые данные, реестр проверок.
	Layer *configlayer.Layer
	// Sources — сервис источников: каталог узлов и хук групп по умолчанию.
	Sources *sources.Service
	// Lists — индекс списков dat XKeen.
	Lists *lists.Index
	// Geodata — запись geodata в xkeen.json.
	Geodata *lists.GeodataStore
	// Installed — какие ядра установлены сейчас (обязательно).
	Installed func() configlayer.InstalledKernels
	// KernelVersion — сырая версия ядра ("xray" или "mihomo"); пустая строка —
	// версия не определена (функции считаются доступными).
	KernelVersion func(kernel string) string
	// Running сообщает, запущено ли ядро.
	Running func(kernel string) bool
	// KernelState подключает main.go; nil — ядра остановлены, активное неизвестно.
	KernelState func() services.ActiveKernelState
	// XrayBalancer подключает main.go; nil — API текущей цели недоступен.
	XrayBalancer func(ctx context.Context, tag string) (target string, known bool, err error)
	// XrayClient подключает main.go (общий gRPC-сервис); при nil в тестах
	// используется прямое подключение к XrayAPIPort.
	XrayClient func(ctx context.Context) (*xrayapi.Client, func(), error)
	// InRestart подключает main.go; nil — перезапуск не известен.
	InRestart func() bool
	// Probe подключает main.go к общему раннеру. Пустая функция оставляет прежнюю
	// проверку узлов. Результат nil от подключённой функции откладывает repick.
	Probe func(ctx context.Context, req proxyping.Request) map[string]proxyping.PingResult
	// XrayAPIPort — порт API Xray из настроек панели: блок api панели слушает
	// 127.0.0.1:<порт>. nil или значение не больше нуля — 10085.
	XrayAPIPort func() int
	// XrayBin — путь к бинарнику для горячей замены исходящих.
	XrayBin func() string
	// Mihomo — Clash API Mihomo.
	Mihomo MihomoAPI
	// Ping проверяет доступность узла (TLS-проверка, пока нет пинга через туннель).
	Ping func(ctx context.Context, n nodes.Node) error
	// WatchInterval — как часто наблюдатель dat сверяет размер и время файлов,
	// на которые ссылаются применённые правила (0 — 60 с).
	WatchInterval time.Duration
	// GOARCH — архитектура для значений проверки по умолчанию (D-12); пусто —
	// runtime.GOARCH.
	GOARCH string
	// Now — источник времени (nil — time.Now).
	Now func() time.Time
	// Rand — источник случайности для ID (nil — crypto/rand).
	Rand io.Reader
}

// Service — сервис маршрутизации: правки секций groups, rules и probe черновика
// одной ревизией, состав группы и проверка до записи. Создаётся один раз в
// cmd/xcp/main.go.
type Service struct {
	d Deps

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	// lmu защищает stopped: после Stop горутины не запускаются.
	lmu      sync.Mutex
	stopped  bool
	stopOnce sync.Once
	// startOnce — Start запускает наблюдателя dat один раз.
	startOnce sync.Once

	// Мемоизация генераторов: Registry.Build вызывается постоянно (Snapshot,
	// «Применить», фон), а вывод зависит только от входа.
	gmu      sync.Mutex
	gens     map[string][]configlayer.GeneratedFile
	genOrder []string

	// Мемоизация текста провайдеров списков dat для Mihomo (выгрузка большого
	// списка не повторяется на каждый вызов генератора).
	pmu       sync.Mutex
	provs     map[string][]byte
	provOrder []string
	provBytes int

	// Выбор участника ручной группы (146-14). selMu — общий замок ветки Mihomo в
	// Select и сверки reconcileMihomo: выбор пользователя и сверка не перетирают
	// друг друга. reconcilePending взводит markReconcile (сбой выбора в Mihomo),
	// забирает SelectionWatcher через Swap(false). repickMu — один проход замены
	// пропавшего узла за раз; repick — уведомления routing_repick по группам.
	selMu      sync.Mutex
	inflightMu sync.Mutex
	// inflight — ID группы → вид идущей операции (inflightSelect, inflightConfirm).
	inflight map[string]string
	// targets — ID группы → участник, уже поставленный в Mihomo ранним PUT быстрого
	// пути выбора и ещё не записанный в Live фоновым проходом (под inflightMu).
	targets map[string]string
	// xrun — один запуск выбора Xray за раз (G-150-3, D-17): независимые выборы
	// собираются в пачку одного прохода xcp-groups. Порядок замков: ход выбора →
	// applyMu → lifecycleMu.
	xrun             xrayRunGate
	reconcilePending atomic.Bool
	repickMu         sync.Mutex
	repick           groupNotes
	// selNotes — уведомления routing_select по группам (отказ фонового прохода
	// выбора); selNoticeSeq — номер идентификатора, новый на каждый отказ (D-11).
	selNotes     groupNotes
	selNoticeSeq atomic.Uint64

	// arb — арбитр окон расписания и лимитов (NewArbiter в cmd/xcp/main.go); nil —
	// арбитра нет, правка окон его не будит, клик идёт без его проверки.
	arb *Arbiter
	// schedNotes — уведомления арбитра routing_schedule по группам (узел окна
	// пропал, ядро не приняло выбор).
	schedNotes groupNotes

	// speedXrayFixture / speedMihomoFixture — закрытые флаги стендовых gate-тестов
	// для обхода версионного фильтра при проверке на изолированном ядре.
	// speedMu защищает файлы состояния speed-*.json, pending-состояние и причины отказа;
	// speedOwner — токен владельца текущего процесса панели;
	// speedXraySlot / speedMihomoSlot сериализуют владение измерительным слотом ядра.
	speedXrayFixture   atomic.Bool
	speedMihomoFixture atomic.Bool
	speedMu            sync.Mutex
	speedOwner         string
	speedRefusal       string
	pendingSpeedXray   *pendingSpeedXray
	speedMihomoRefusal string
	pendingSpeedMihomo *pendingSpeedMihomo
	speedMihomoClear   func(string)
	speedXraySlot      chan struct{}
	speedMihomoSlot    chan struct{}
}

// New создаёт сервис. Слой, сервис источников и источник «установленных ядер»
// обязательны. Хук групп по умолчанию у сервиса источников ставит Attach.
func New(d Deps) (*Service, error) {
	if d.Layer == nil {
		return nil, errors.New("routing: не задан слой конфигурации")
	}
	if d.Sources == nil {
		return nil, errors.New("routing: не задан сервис источников")
	}
	if d.Installed == nil {
		return nil, errors.New("routing: не задан источник установленных ядер")
	}
	if d.KernelVersion == nil {
		d.KernelVersion = func(string) string { return "" }
	}
	if d.Running == nil {
		d.Running = func(string) bool { return false }
	}
	if d.GOARCH == "" {
		d.GOARCH = runtime.GOARCH
	}
	if d.WatchInterval <= 0 {
		d.WatchInterval = defaultWatchInterval
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Rand == nil {
		d.Rand = rand.Reader
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{d: d, ctx: ctx, cancel: cancel, gens: map[string][]configlayer.GeneratedFile{}, provs: map[string][]byte{},
		repick: groupNotes{prefix: noticeRepickPrefix}, selNotes: groupNotes{prefix: noticeSelectPrefix},
		schedNotes:    groupNotes{prefix: noticeSchedulePrefix},
		speedXraySlot: make(chan struct{}, 1), speedMihomoSlot: make(chan struct{}, 1)}
	return s, nil
}

// Attach подключает сервис к сервису источников: хук групп по умолчанию при
// первом источнике (D-09). Вызывается из cmd/xcp/main.go после успешной
// регистрации генераторов, проверки и хуков слоя: сервис, не подключённый к слою
// целиком, в «Добавить» источника не участвует.
func (s *Service) Attach() { s.d.Sources.SetDraftExtras(s.draftExtras) }

// Generators возвращает генераторы файлов ядер для Layer.RegisterGenerator:
// routing_xray (146-07) и routing_mihomo (146-11).
func (s *Service) Generators() []configlayer.Generator {
	return []configlayer.Generator{xrayGen{s: s}, mihomoGen{s: s}}
}

// Start запускает фоновые задачи сервиса: наблюдателя dat (D-22). Повторный вызов
// ничего не делает. SelectionWatcher (146-14) создаётся и останавливается в
// cmd/xcp/main.go.
func (s *Service) Start() {
	s.startOnce.Do(func() {
		s.startDatWatcher()
		// Снимок старта: поздний запуск горутины не должен подхватить маркер
		// уже начавшегося пользовательского выбора.
		if st, err := s.d.Layer.ReadState(); err == nil {
			for _, kernel := range readUnconfirmed(st.Live) {
				if kernel == configlayer.KernelXray {
					s.Go(func() { s.reconcileXray(s.ctx) })
					break
				}
			}
		}
	})
}

// Stop останавливает фоновые задачи без дисковых операций и ждёт их
// завершения. Идемпотентен. Удаление файлов секретов замера выполняется
// отдельно через CleanupSpeedState (под бюджетом записи при остановке панели).
func (s *Service) Stop() {
	s.stopOnce.Do(func() {
		s.lmu.Lock()
		s.stopped = true
		s.lmu.Unlock()
		s.cancel()
	})
	s.wg.Wait()
}

// CleanupSpeedState удаляет файлы секретов пути замера с диска и сбрасывает
// их состояние в памяти.
func (s *Service) CleanupSpeedState() {
	// Секреты пути замера живут только вместе со службой. Объекты уже
	// запущенного ядра здесь не снимаются: их убирает следующий штатный Apply.
	s.deleteSpeedXrayState()
	s.deleteSpeedMihomoState()
}

// ResetPendingSpeed сбрасывает некоммитнутое отложенное состояние путей замера
// Xray и Mihomo после ошибки или отката Pipeline.Run.
func (s *Service) ResetPendingSpeed() {
	s.speedMu.Lock()
	s.pendingSpeedXray = nil
	s.pendingSpeedMihomo = nil
	s.speedMu.Unlock()
}

// Context — контекст жизни сервиса: отменяется Stop.
func (s *Service) Context() context.Context { return s.ctx }

// Go запускает фоновую задачу сервиса под учётом Stop; после Stop задача не
// запускается и Go возвращает false.
func (s *Service) Go(fn func()) bool {
	s.lmu.Lock()
	if s.stopped {
		s.lmu.Unlock()
		return false
	}
	s.wg.Add(1)
	s.lmu.Unlock()
	go func() {
		defer s.wg.Done()
		fn()
	}()
	return true
}

// inputOf — входные данные генераторов и проверок для черновика.
func inputOf(st configlayer.StateView) configlayer.Input {
	return configlayer.Input{Sections: st.Draft, Live: st.Live, Mode: configlayer.SourceDraft}
}

// newUniqueID возвращает ID, которого нет среди занятых.
func (s *Service) newUniqueID(taken map[string]bool) (string, error) {
	for range 16 {
		id, err := newID(s.d.Rand)
		if err != nil {
			return "", err
		}
		if !taken[id] {
			return id, nil
		}
	}
	return "", errors.New("routing: не удалось подобрать уникальный идентификатор")
}

// takenIDs — ID групп и правил, уже занятые в секциях.
func takenIDs(groups []Group, rules []Rule) map[string]bool {
	taken := make(map[string]bool, len(groups)+len(rules))
	for _, g := range groups {
		taken[g.ID] = true
	}
	for _, r := range rules {
		taken[r.ID] = true
	}
	return taken
}

// draftSourceIDs — идентификаторы источников, секции которых есть в черновике.
func draftSourceIDs(draft configlayer.Sections) map[string]bool {
	out := map[string]bool{}
	for name := range draft {
		if id, ok := strings.CutPrefix(name, sources.SectionPrefix); ok && id != "" {
			out[id] = true
		}
	}
	return out
}

// draftExtras — хук «Добавить» сервиса источников: когда в черновике появляется
// первый источник, той же правкой создаются группы «Авто» (все источники, режим
// «авто») и «Прокси» (ручная, участник «Авто» и все узлы). Один раз:
// defaults_done не даёт создать их снова, а группы, удалённые пользователем,
// не возвращаются (D-09, D-37). Источники, добавленные до этой фазы, групп по
// умолчанию не получают: до 1.0.0 без миграций (U-07). «Мои узлы» без записей
// источником не считаются (sources.SourcePresent).
func (s *Service) draftExtras(st configlayer.StateView, added []string) (map[string]json.RawMessage, error) {
	if len(added) == 0 || draftHasAnySource(st.Draft) {
		return nil, nil
	}
	cfg, err := parseGroups(st.Draft[GroupsSection])
	if err != nil || cfg.DefaultsDone {
		// Испорченную секцию сообщает проверка; добавлению источника она не мешает.
		return nil, nil
	}
	rules, err := parseRules(st.Draft[RulesSection])
	if err != nil {
		rules = RulesConfig{}
	}
	if err := s.appendDefaultGroups(&cfg, takenIDs(cfg.Items, rules.Items)); err != nil {
		return nil, err
	}
	cfg.DefaultsDone = true
	raw, err := encodeGroups(cfg)
	if err != nil {
		return nil, err
	}
	return map[string]json.RawMessage{GroupsSection: raw}, nil
}

func draftHasAnySource(draft map[string]json.RawMessage) bool {
	for name, raw := range draft {
		if sources.SourcePresent(name, raw) {
			return true
		}
	}
	return false
}

func findDefaultGroups(items []Group) (autoID string, hasAuto, hasProxy bool) {
	for _, g := range items {
		name := strings.TrimSpace(g.Name)
		if strings.EqualFold(name, defaultAutoGroupName) {
			hasAuto = true
			if autoID == "" {
				autoID = g.ID
			}
		} else if strings.EqualFold(name, defaultProxyGroupName) {
			hasProxy = true
		}
	}
	return autoID, hasAuto, hasProxy
}

func (s *Service) appendDefaultGroups(cfg *GroupsConfig, taken map[string]bool) error {
	autoID, hasAuto, hasProxy := findDefaultGroups(cfg.Items)
	if !hasAuto {
		id, err := s.newUniqueID(taken)
		if err != nil {
			return err
		}
		autoID = id
		taken[autoID] = true
		cfg.Items = append(cfg.Items,
			Group{ID: autoID, Name: defaultAutoGroupName, Mode: ModeAuto, Sources: GroupSources{All: true}},
		)
	}
	if !hasProxy {
		proxyID, err := s.newUniqueID(taken)
		if err != nil {
			return err
		}
		var members []Member
		if autoID != "" {
			members = []Member{{Kind: KindGroup, ID: autoID}}
		}
		cfg.Items = append(cfg.Items,
			Group{ID: proxyID, Name: defaultProxyGroupName, Mode: ModeManual, Sources: GroupSources{All: true},
				Members: members},
		)
	}
	return nil
}

// edit читает состояние, проверяет ревизию и записывает секции, которые вернул
// fn, одной правкой черновика. Конфликт ревизий — configlayer.ErrDraftConflict
// без записи.
func (s *Service) edit(rev int64, fn func(st configlayer.StateView) (map[string]json.RawMessage, error)) (configlayer.DraftEvent, error) {
	st, err := s.d.Layer.ReadState()
	if err != nil {
		return configlayer.DraftEvent{}, err
	}
	if st.DraftRevision != rev {
		return configlayer.DraftEvent{}, configlayer.ErrDraftConflict
	}
	sections, err := fn(st)
	if err != nil {
		return configlayer.DraftEvent{}, err
	}
	return s.d.Layer.EditDraftBatch(rev, sections, nil)
}

// SaveGroup сохраняет группу в черновик. Пустой ID — новая группа.
func (s *Service) SaveGroup(rev int64, g Group) (configlayer.DraftEvent, Group, error) {
	var saved Group
	ev, err := s.edit(rev, func(st configlayer.StateView) (map[string]json.RawMessage, error) {
		cfg, err := parseGroups(st.Draft[GroupsSection])
		if err != nil {
			return nil, err
		}
		rules, err := parseRules(st.Draft[RulesSection])
		if err != nil {
			return nil, err
		}
		idx := -1
		if g.ID != "" {
			for i := range cfg.Items {
				if cfg.Items[i].ID == g.ID {
					idx = i
				}
			}
			if idx < 0 {
				return nil, ErrGroupNotFound
			}
		}
		others := make([]Group, 0, len(cfg.Items))
		for i, o := range cfg.Items {
			if i != idx {
				others = append(others, o)
			}
		}
		if idx < 0 && len(cfg.Items) >= maxGroups {
			return nil, invalid("groups", reasonTooMany)
		}
		if err := validateGroup(&g, others, draftSourceIDs(st.Draft)); err != nil {
			return nil, err
		}
		if idx < 0 {
			if g.ID, err = s.newUniqueID(takenIDs(cfg.Items, rules.Items)); err != nil {
				return nil, err
			}
			cfg.Items = append(cfg.Items, g)
		} else {
			cfg.Items[idx] = g
		}
		for _, id := range groupCycles(cfg.Items) {
			if id == g.ID {
				return nil, &GroupCycleError{Group: g.Name}
			}
		}
		raw, err := encodeGroups(cfg)
		if err != nil {
			return nil, err
		}
		saved = g
		return map[string]json.RawMessage{GroupsSection: raw}, nil
	})
	if err != nil {
		return configlayer.DraftEvent{}, Group{}, err
	}
	return ev, saved, nil
}

// editRules правит секцию rules (и читает группы для проверки целей) одной
// правкой черновика.
func (s *Service) editRules(rev int64, fn func(cfg *RulesConfig, groups []Group, st configlayer.StateView) error) (configlayer.DraftEvent, error) {
	return s.edit(rev, func(st configlayer.StateView) (map[string]json.RawMessage, error) {
		groups, err := parseGroups(st.Draft[GroupsSection])
		if err != nil {
			return nil, err
		}
		cfg, err := parseRules(st.Draft[RulesSection])
		if err != nil {
			return nil, err
		}
		if err := fn(&cfg, groups.Items, st); err != nil {
			return nil, err
		}
		raw, err := encodeRules(cfg)
		if err != nil {
			return nil, err
		}
		return map[string]json.RawMessage{RulesSection: raw}, nil
	})
}

// ruleIndex возвращает позицию правила по ID (-1 — нет).
func ruleIndex(items []Rule, id string) int {
	for i := range items {
		if items[i].ID == id {
			return i
		}
	}
	return -1
}

// ruleBody — часть правила, правка которой превращает правило пресета в
// правило пользователя: условия, цель и своё правило ядра (D-24).
func ruleBody(r Rule) string {
	b, err := json.Marshal(struct {
		Conds  []Cond   `json:"conds"`
		Target Target   `json:"target"`
		Raw    *RawRule `json:"raw"`
	}{r.Conds, r.Target, r.Raw})
	if err != nil {
		return ""
	}
	return string(b)
}

// SaveRule сохраняет правило в черновик. Пустой ID — новое правило (в конец
// списка, перед «Остальным»). Правка условий, цели или своего правила ядра у
// правила «из пресета» снимает пометку; выключение и перемещение — нет (D-24).
// Пометку «из пресета» через SaveRule поставить нельзя.
func (s *Service) SaveRule(rev int64, r Rule) (configlayer.DraftEvent, Rule, error) {
	var saved Rule
	ev, err := s.editRules(rev, func(cfg *RulesConfig, groups []Group, _ configlayer.StateView) error {
		idx := -1
		if r.ID != "" {
			if idx = ruleIndex(cfg.Items, r.ID); idx < 0 {
				return ErrRuleNotFound
			}
		} else if len(cfg.Items) >= maxRules {
			return invalid("rules", reasonTooMany)
		}
		if err := validateRule(&r, groups); err != nil {
			return err
		}
		if idx < 0 {
			id, err := s.newUniqueID(takenIDs(groups, cfg.Items))
			if err != nil {
				return err
			}
			r.ID, r.Origin = id, ""
			cfg.Items = append(cfg.Items, r)
		} else {
			old := cfg.Items[idx]
			r.Origin = old.Origin
			normalizeRule(&old)
			if r.Origin == OriginPreset && ruleBody(old) != ruleBody(r) {
				r.Origin = ""
			}
			cfg.Items[idx] = r
		}
		saved = r
		return nil
	})
	if err != nil {
		return configlayer.DraftEvent{}, Rule{}, err
	}
	return ev, saved, nil
}

// MoveRule переставляет правило на позицию to (с нуля). «Остальное» не
// двигается: оно всегда последнее. Пометка «из пресета» сохраняется.
func (s *Service) MoveRule(rev int64, id string, to int) (configlayer.DraftEvent, error) {
	return s.editRules(rev, func(cfg *RulesConfig, _ []Group, _ configlayer.StateView) error {
		from := ruleIndex(cfg.Items, id)
		if from < 0 {
			return ErrRuleNotFound
		}
		if to < 0 || to >= len(cfg.Items) {
			return invalid("to", reasonOutOfRange)
		}
		item := cfg.Items[from]
		rest := append(append(make([]Rule, 0, len(cfg.Items)), cfg.Items[:from]...), cfg.Items[from+1:]...)
		cfg.Items = append(append(rest[:to:to], item), rest[to:]...)
		return nil
	})
}

// SetRuleEnabled включает или выключает правило, не удаляя его.
func (s *Service) SetRuleEnabled(rev int64, id string, on bool) (configlayer.DraftEvent, error) {
	return s.editRules(rev, func(cfg *RulesConfig, _ []Group, _ configlayer.StateView) error {
		i := ruleIndex(cfg.Items, id)
		if i < 0 {
			return ErrRuleNotFound
		}
		cfg.Items[i].Enabled = on
		return nil
	})
}

// DeleteRule удаляет правило. На правило никто не ссылается, каскада нет.
func (s *Service) DeleteRule(rev int64, id string) (configlayer.DraftEvent, error) {
	return s.editRules(rev, func(cfg *RulesConfig, _ []Group, _ configlayer.StateView) error {
		i := ruleIndex(cfg.Items, id)
		if i < 0 {
			return ErrRuleNotFound
		}
		cfg.Items = append(cfg.Items[:i:i], cfg.Items[i+1:]...)
		return nil
	})
}

// SetFinal задаёт цель «Остального» (в Mihomo MATCH). Цель обязательна: группа,
// DIRECT или REJECT.
func (s *Service) SetFinal(rev int64, t Target) (configlayer.DraftEvent, error) {
	return s.editRules(rev, func(cfg *RulesConfig, groups []Group, _ configlayer.StateView) error {
		if err := validateTarget("final", &t, groups); err != nil {
			return err
		}
		cfg.Final = t
		return nil
	})
}

// SaveProbe сохраняет параметры проверки узлов (одни на панель, D-12).
func (s *Service) SaveProbe(rev int64, p ProbeConfig) (configlayer.DraftEvent, error) {
	p.V = sectionVersion
	if err := validateProbe(p); err != nil {
		return configlayer.DraftEvent{}, err
	}
	raw, err := encodeProbe(p)
	if err != nil {
		return configlayer.DraftEvent{}, err
	}
	return s.edit(rev, func(configlayer.StateView) (map[string]json.RawMessage, error) {
		return map[string]json.RawMessage{ProbeSection: raw}, nil
	})
}

// Probe возвращает параметры проверки узлов из черновика; нет секции — значения
// по умолчанию для архитектуры.
func (s *Service) Probe() (ProbeConfig, error) {
	st, err := s.d.Layer.ReadState()
	if err != nil {
		return ProbeConfig{}, err
	}
	return parseProbe(st.Draft[ProbeSection], s.d.GOARCH)
}

// TakeScope — область взятия маршрутизации (D-07 из 147.1): какие ядра берёт
// панель. Область не выходит за пределы того, что диалог показал владельцу.
type TakeScope string

const (
	// ScopeAll — оба ядра, как раньше.
	ScopeAll TakeScope = "all"
	// ScopeMihomo — только Mihomo; Xray за XKeen остаётся.
	ScopeMihomo TakeScope = "mihomo"
	// ScopeXray — только Xray; Mihomo на своём профиле не трогается.
	ScopeXray TakeScope = "xray"
)

// desiredAfterTake — секция routing после взятия с областью. all: Managed, решение
// «Mihomo под панелью» снимается (Mihomo следует за Managed), «Mihomo на своём
// профиле» остаётся (D-07). xray: Managed; Mihomo остаётся как есть, а если сейчас
// не под управлением — фиксируется «на своём профиле». mihomo: только Mihomo, Xray
// не меняется.
func desiredAfterTake(cur configlayer.RoutingDesired, scope TakeScope) configlayer.RoutingDesired {
	next := cur
	next.V = sectionVersion
	switch scope {
	case ScopeMihomo:
		return next.WithMihomo(true, "")
	case ScopeXray:
		wasMihomo := cur.ManagedFor(configlayer.KernelMihomo)
		next.Managed = true
		if !wasMihomo {
			off := false
			next.Mihomo = &off
		}
		return next
	default:
		next.Managed = true
		if next.Mihomo != nil && *next.Mihomo {
			next.Mihomo = nil
			next.MihomoProfile = ""
		}
		return next
	}
}

// desiredAfterRelease — секция routing после «Отпустить»: оба ядра отпущены, но
// решение «Mihomo на своём профиле» с именем профиля сохраняется (D-07): вернуть
// Mihomo панели можно только с плашки или из «Профилей».
func desiredAfterRelease(cur configlayer.RoutingDesired) configlayer.RoutingDesired {
	next := cur
	next.V = sectionVersion
	next.Managed = false
	if cur.Mihomo == nil || *cur.Mihomo {
		next.Mihomo = nil
		next.MihomoProfile = ""
	}
	return next
}

// takeSections собирает правку черновика для взятия: секция routing, «Остальное →
// DIRECT» при пустых правилах (D-04, для всех областей) и перенос настроек
// прежней конфигурации по области.
func (s *Service) takeSections(st configlayer.StateView, scope TakeScope, next configlayer.RoutingDesired) (map[string]json.RawMessage, error) {
	raw, err := json.Marshal(next)
	if err != nil {
		return nil, err
	}
	sections := map[string]json.RawMessage{configlayer.RoutingSection: raw}
	if isEmptyRaw(st.Draft[RulesSection]) {
		// «Начать с пустого» (D-04): «Остальное → DIRECT» явное.
		rules, err := encodeRules(RulesConfig{Final: Target{Kind: KindDirect}})
		if err != nil {
			return nil, err
		}
		sections[RulesSection] = rules
	}
	seeded, err := s.takeSeeds(st, scope, next)
	if err != nil {
		return nil, err
	}
	for name, v := range seeded {
		sections[name] = v
	}
	return sections, nil
}

// TakeScoped записывает в черновик желание управлять маршрутизацией ядер области
// и переносит настройки прежней конфигурации: ключи профиля Mihomo в секции
// (только если Mihomo берётся и сохранённых значений нет), поля чужого
// burstObservatory в пробы (только если берётся Xray). Фактическое взятие делает
// «Применить» (146-06).
func (s *Service) TakeScoped(rev int64, scope TakeScope) (configlayer.DraftEvent, error) {
	return s.edit(rev, func(st configlayer.StateView) (map[string]json.RawMessage, error) {
		next := desiredAfterTake(configlayer.DesiredRouting(st.Draft), scope)
		return s.takeSections(st, scope, next)
	})
}

// Take — взятие обоих ядер (область all).
func (s *Service) Take(rev int64) (configlayer.DraftEvent, error) {
	return s.TakeScoped(rev, ScopeAll)
}

// Release записывает в черновик отказ от управления маршрутизацией. Секции Mihomo
// остаются со значениями, но без управления (D-09): проверка перестаёт блокировать
// «Применить только узлы», а config.yaml после «Применить» возвращается к прежнему
// профилю. Решение «Mihomo на своём профиле» не снимается (D-07).
func (s *Service) Release(rev int64) (configlayer.DraftEvent, error) {
	return s.edit(rev, func(st configlayer.StateView) (map[string]json.RawMessage, error) {
		cur := configlayer.DesiredRouting(st.Draft)
		raw, err := json.Marshal(desiredAfterRelease(cur))
		if err != nil {
			return nil, err
		}
		sections := map[string]json.RawMessage{configlayer.RoutingSection: raw}
		if !cur.ManagedFor(configlayer.KernelMihomo) {
			return sections, nil
		}
		released, err := releaseMihomoSections(st.Draft)
		if err != nil {
			return nil, err
		}
		for name, v := range released {
			sections[name] = v
		}
		return sections, nil
	})
}
