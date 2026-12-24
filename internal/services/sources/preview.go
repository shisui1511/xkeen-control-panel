package sources

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
)

// Пределы кэша токенов предпросмотра (T-145-19).
const (
	previewTTL        = 10 * time.Minute
	maxPreviewEntries = 8
)

// Метки узла в предпросмотре.
const (
	// MarkDupExists — такой узел уже есть в «Моих узлах»: он не добавляется (D-14).
	MarkDupExists = "dup_exists"
	// MarkDupInSub — узел есть в подписке (добавить можно); имя подписки — в DupSubName.
	MarkDupInSub = "dup_in_sub"
)

// KernelCounts — число узлов по ядрам.
type KernelCounts struct {
	Xray   int `json:"xray"`
	Mihomo int `json:"mihomo"`
}

// SupportPair — вердикты матрицы возможностей для обоих ядер.
type SupportPair struct {
	Xray   nodes.Verdict `json:"xray"`
	Mihomo nodes.Verdict `json:"mihomo"`
}

// PreviewNode — узел в предпросмотре. В нём только маска учётных данных и адрес:
// исходный текст отдаёт один NodeRaw по явному действию (T-145-18).
type PreviewNode struct {
	Key        string      `json:"key"`
	Name       string      `json:"name"`
	Protocol   string      `json:"protocol"`
	Address    string      `json:"address"`
	CredMask   string      `json:"cred_mask"`
	Support    SupportPair `json:"support"`
	Marks      []string    `json:"marks"`
	DupSubName string      `json:"dup_sub_name,omitempty"`
}

// PreviewMyNodes — сводка по узлам, которые уйдут в «Мои узлы». Only — число
// узлов только для одного ядра; Skipped — узлы, которых не умеет ни одно ядро.
type PreviewMyNodes struct {
	Nodes   []PreviewNode `json:"nodes"`
	Count   int           `json:"count"`
	Only    KernelCounts  `json:"only"`
	Skipped int           `json:"skipped"`
}

// PreviewLineError — ошибка строки или документа ввода.
type PreviewLineError struct {
	Line     int                `json:"line"`
	File     string             `json:"file,omitempty"`
	Fragment string             `json:"fragment"`
	Error    *nodes.SourceError `json:"error"`
}

// PreviewKernel — результат запроса подписки под одно ядро: сколько рабочих
// узлов, заглушек и пропущенных прокси; Error — причина отказа (D-32).
type PreviewKernel struct {
	Installed bool               `json:"installed"`
	Count     int                `json:"count"`
	Stubs     int                `json:"stubs"`
	Skipped   int                `json:"skipped"`
	Error     *nodes.SourceError `json:"error,omitempty"`
}

// PreviewSubscription — подписка в предпросмотре. Kernels содержит ровно ключи
// "xray" и "mihomo"; Warnings — не nil (например, expired); Error — отказ,
// общий для всех установленных ядер. Подписку можно добавить и при ошибке (D-18).
type PreviewSubscription struct {
	Line      int                      `json:"line"`
	Name      string                   `json:"name"`
	URLMasked string                   `json:"url_masked"`
	Kernels   map[string]PreviewKernel `json:"kernels"`
	Warnings  []*nodes.SourceError     `json:"warnings"`
	Error     *nodes.SourceError       `json:"error,omitempty"`
}

// PreviewView — предпросмотр ввода поля «Добавить». Ключи JSON совпадают с
// контрактом frontend/src/lib/configSources.ts.
type PreviewView struct {
	Token         string                `json:"token"`
	ExpiresAt     time.Time             `json:"expires_at"`
	Subscriptions []PreviewSubscription `json:"subscriptions"`
	MyNodes       *PreviewMyNodes       `json:"my_nodes"`
	Errors        []PreviewLineError    `json:"errors"`
	Addable       int                   `json:"addable"`
	NodesOnly     bool                  `json:"nodes_only"`
	Collapsed     int                   `json:"collapsed"`
}

// AddResult — итог «Добавить»: событие черновика и число добавленного.
type AddResult struct {
	configlayer.DraftEvent
	Subscriptions int `json:"subscriptions"`
	Nodes         int `json:"nodes"`
}

// previewEntry — запомненный результат предпросмотра под токеном: URL и узлы не
// распознаются и не запрашиваются повторно при «Добавить».
type previewEntry struct {
	created time.Time
	nodes   []nodes.Node
	urls    []nodes.URLItem
	// subs — подписки из ввода с ответами провайдера по ядрам: «Добавить» берёт
	// снимки отсюда и не повторяет запрос (Pitfall 8, T-145-24).
	subs []*subCandidate
}

// Preview распознаёт ввод и строит предпросмотр с одноразовым токеном.
func (s *Service) Preview(ctx context.Context, in nodes.Input) (PreviewView, error) {
	if err := ctx.Err(); err != nil {
		return PreviewView{}, err
	}
	rec := nodes.Recognize(in)
	st, err := s.d.Layer.ReadState()
	if err != nil {
		return PreviewView{}, err
	}
	cfg, err := parseMy(st.Draft[MySection])
	if err != nil {
		return PreviewView{}, err
	}
	existing := s.dupIndex(cfg, "")
	view, addable := s.buildView(rec, existing)
	subs, err := s.previewSubscriptions(ctx, rec.URLs)
	if err != nil {
		return PreviewView{}, err
	}
	if len(subs) > 0 {
		// Снимки и диагностика кандидатов удержаны с момента записи; после
		// регистрации токена их держит токен, без токена — никто.
		defer func() {
			releaseAll(subs)
			s.collectGarbage()
		}()
	}
	known := subscriptionURLs(st)
	for _, c := range subs {
		// Адрес уже есть среди источников: «Добавить» создаст второй источник с теми
		// же узлами и вторым набором запросов к провайдеру — только предупреждение,
		// как пометка dup_exists у узлов.
		if name, ok := known[subscriptionCloudKey(c.url, c.cloud)]; ok {
			c.view.Warnings = append(c.view.Warnings, nodes.NewError(nodes.CodeDupSubscription, "name", name))
		}
		view.Subscriptions = append(view.Subscriptions, c.view)
	}
	addable += len(subs)
	view.Addable = addable
	if addable > 0 {
		token, expires, err := s.putPreview(&previewEntry{nodes: rec.Nodes, urls: rec.URLs, subs: subs})
		if err != nil {
			return PreviewView{}, err
		}
		view.Token, view.ExpiresAt = token, expires
	}
	return view, nil
}

// subscriptionURLs — адреса подписок черновика (их увидит «Применить»; подписка,
// удалённая в черновике, повтором не считается) по ключу subscriptionKey с
// именами. При нескольких источниках с одним адресом имя берётся у источника с
// наименьшим id. Пустое имя заменяется доменом адреса.
func subscriptionURLs(st configlayer.StateView) map[string]string {
	sections := make([]string, 0, len(st.Draft))
	for section := range st.Draft {
		sections = append(sections, section)
	}
	sort.Strings(sections)
	out := map[string]string{}
	for _, section := range sections {
		raw := st.Draft[section]
		if id, ok := sourceID(section); !ok || id == MySourceID || kindOf(raw) != KindSubscription {
			continue
		}
		cfg, err := parseSubscription(raw)
		if err != nil || cfg.URL == "" {
			continue
		}
		key := subscriptionCloudKey(cfg.URL, cfg.Cloud)
		if _, seen := out[key]; seen {
			continue
		}
		name := cfg.Name
		if name == "" {
			name = hostOf(cfg.URL)
		}
		out[key] = name
	}
	return out
}

// subscriptionKey — адрес подписки для сравнения повторов: схема и хост без
// учёта регистра, без «/» в конце пути. Неразбираемый адрес сравнивается как есть.
func subscriptionKey(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return raw
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = strings.TrimRight(u.RawPath, "/")
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}

// buildView строит представление по результату распознавания; existing — уже
// имеющиеся в «Моих узлах» узлы (DupKey → id записи). Возвращает также число
// добавляемых узлов.
func (s *Service) buildView(rec nodes.Recognition, existing map[string]string) (PreviewView, int) {
	view := PreviewView{
		Subscriptions: []PreviewSubscription{},
		Errors:        make([]PreviewLineError, 0, len(rec.Errors)),
		NodesOnly:     rec.NodesOnly,
		Collapsed:     rec.Collapsed,
	}
	for _, le := range rec.Errors {
		view.Errors = append(view.Errors, PreviewLineError{Line: le.Line, File: le.File, Fragment: le.Fragment, Error: le.Err})
	}
	if len(rec.Nodes) == 0 {
		return view, 0
	}
	caps := s.caps(s.d.Installed())
	inSub := s.subscriptionIndex()
	my := &PreviewMyNodes{Nodes: make([]PreviewNode, 0, len(rec.Nodes))}
	addable := 0
	usedKeys := make(map[string]bool, len(rec.Nodes))
	for i, n := range rec.Nodes {
		pn := previewNode(n, caps)
		// Ключ строки уникален в предпросмотре: узлы с одной идентичностью и разным
		// транспортом иначе совпали бы, а интерфейс использует ключ в keyed-блоке.
		if usedKeys[pn.Key] {
			pn.Key += "~" + strconv.Itoa(i)
		}
		usedKeys[pn.Key] = true
		if _, dup := existing[n.DupKey()]; dup {
			pn.Marks = append(pn.Marks, MarkDupExists)
		} else {
			addable++
		}
		// Узел подписки не мешает добавить его в «Мои узлы»: только пометка (D-14).
		if name, ok := inSub[n.Identity()]; ok {
			pn.Marks = append(pn.Marks, MarkDupInSub)
			pn.DupSubName = name
		}
		my.Nodes = append(my.Nodes, pn)
		x, m := pn.Support.Xray.OK, pn.Support.Mihomo.OK
		switch {
		case x && !m:
			my.Only.Xray++
		case m && !x:
			my.Only.Mihomo++
		case !x && !m:
			my.Skipped++
		}
	}
	my.Count = len(my.Nodes)
	view.MyNodes = my
	return view, addable
}

// previewNode — представление узла: адрес, маска секрета и вердикты ядер.
func previewNode(n nodes.Node, caps nodes.Caps) PreviewNode {
	mask := ""
	if secrets := nodes.Secrets(n); len(secrets) > 0 {
		mask = nodes.MaskSecret(secrets[0])
	}
	return PreviewNode{
		Key:      n.Key(MySourceID),
		Name:     n.Name,
		Protocol: n.DisplayProtocol(),
		Address:  net.JoinHostPort(n.Host, strconv.Itoa(n.Port)),
		CredMask: mask,
		Support: SupportPair{
			Xray:   nodes.Support(n, kernelXray, caps),
			Mihomo: nodes.Support(n, kernelMihomo, caps),
		},
		Marks: []string{},
	}
}

// dupIndex — узлы записей «Моих узлов»: DupKey → id записи. Запись с id except
// (правимая) в индекс не входит.
func (s *Service) dupIndex(cfg MySourceConfig, except string) map[string]string {
	idx := make(map[string]string, len(cfg.Entries))
	for _, e := range cfg.Entries {
		if e.ID == except {
			continue
		}
		n, serr := s.parseRaw(e.Raw)
		if serr != nil {
			continue
		}
		idx[n.DupKey()] = e.ID
	}
	return idx
}

// putPreview запоминает предпросмотр под новым токеном (128 бит из источника
// случайности), вытесняя старейший сверх предела.
func (s *Service) putPreview(e *previewEntry) (string, time.Time, error) {
	var b [16]byte
	randMu.Lock()
	_, err := io.ReadFull(s.d.Rand, b[:])
	randMu.Unlock()
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sources: случайность недоступна: %w", err)
	}
	token := hex.EncodeToString(b[:])
	now := s.d.Now()
	e.created = now

	s.pmu.Lock()
	defer s.pmu.Unlock()
	s.pruneLocked(now)
	s.previews[token] = e
	s.order = append(s.order, token)
	for len(s.order) > maxPreviewEntries {
		delete(s.previews, s.order[0])
		s.order = s.order[1:]
	}
	return token, now.Add(previewTTL), nil
}

// pruneLocked убирает просроченные токены.
func (s *Service) pruneLocked(now time.Time) {
	kept := s.order[:0]
	for _, t := range s.order {
		e, ok := s.previews[t]
		if !ok {
			continue
		}
		if now.Sub(e.created) > previewTTL {
			delete(s.previews, t)
			continue
		}
		kept = append(kept, t)
	}
	s.order = kept
}

// claimPreview забирает предпросмотр: токен одноразовый. Неизвестный или
// просроченный — ErrPreviewExpired. Снимки и диагностика предпросмотра удерживаются
// ещё до того, как токен исчезнет из кэша, поэтому между «забран» и «записан в
// Live» уборка их не заберёт. release (идемпотентный) вызывает вызывающий после
// записи или возврата токена.
func (s *Service) claimPreview(token string) (*previewEntry, func(), error) {
	s.pmu.Lock()
	e, ok := s.previews[token]
	s.pmu.Unlock()
	if !ok {
		return nil, nil, ErrPreviewExpired
	}
	release := s.holdEntry(e)

	s.pmu.Lock()
	defer s.pmu.Unlock()
	if cur, ok := s.previews[token]; !ok || cur != e {
		release()
		return nil, nil, ErrPreviewExpired
	}
	delete(s.previews, token)
	for i, t := range s.order {
		if t == token {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	if s.d.Now().Sub(e.created) > previewTTL {
		release()
		return nil, nil, ErrPreviewExpired
	}
	return e, release, nil
}

// holdEntry удерживает снимки и диагностику предпросмотра в реестре «в полёте».
func (s *Service) holdEntry(e *previewEntry) func() {
	var hashes, ids []string
	for _, c := range e.subs {
		hashes = append(hashes, c.hashes()...)
		if c.diagID != "" {
			ids = append(ids, c.diagID)
		}
	}
	relSnap := s.blobs.hold(hashes...)
	relDiag := s.blobs.holdDiag(ids...)
	return func() {
		relSnap()
		relDiag()
	}
}

// previewKeep добавляет в набор уборки снимки и диагностику живых токенов.
func (s *Service) previewKeep(k *gcKeep) {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	now := s.d.Now()
	for _, e := range s.previews {
		if now.Sub(e.created) > previewTTL {
			continue
		}
		for _, c := range e.subs {
			for _, h := range c.hashes() {
				k.Snapshots[h] = true
			}
			if c.diagID != "" {
				k.Diag[c.diagID] = true
			}
		}
	}
}

// restorePreview возвращает забранный предпросмотр: «Добавить» не удалось
// (конфликт ревизии), токен остаётся действительным.
func (s *Service) restorePreview(token string, e *previewEntry) {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	s.previews[token] = e
	s.order = append(s.order, token)
	for len(s.order) > maxPreviewEntries {
		delete(s.previews, s.order[0])
		s.order = s.order[1:]
	}
}

// Add кладёт результат предпросмотра в черновик: узлы — в секцию src_my. rev —
// ревизия черновика, на которой клиент строил вид; при расхождении
// configlayer.ErrDraftConflict, токен остаётся действительным.
func (s *Service) Add(rev int64, token string) (AddResult, error) {
	entry, release, err := s.claimPreview(token)
	if err != nil {
		return AddResult{}, err
	}
	res, err := s.addEntry(rev, entry)
	if err != nil {
		// Токен возвращается до отпускания удержания: снимки не остаются без хозяина.
		s.restorePreview(token, entry)
		release()
		return AddResult{}, err
	}
	release()
	s.collectGarbage()
	return res, nil
}

func (s *Service) addEntry(rev int64, entry *previewEntry) (AddResult, error) {
	st, err := s.d.Layer.ReadState()
	if err != nil {
		return AddResult{}, err
	}
	if st.DraftRevision != rev {
		return AddResult{}, configlayer.ErrDraftConflict
	}
	cfg, err := parseMy(st.Draft[MySection])
	if err != nil {
		return AddResult{}, err
	}
	existing := s.dupIndex(cfg, "")
	taken := make(map[string]bool, len(cfg.Entries))
	for _, e := range cfg.Entries {
		taken[e.ID] = true
	}
	added := 0
	for _, n := range entry.nodes {
		if _, dup := existing[n.DupKey()]; dup || n.Text == "" {
			continue
		}
		id, err := s.uniqueID(taken)
		if err != nil {
			return AddResult{}, err
		}
		taken[id] = true
		existing[n.DupKey()] = id
		cfg.Entries = append(cfg.Entries, MyEntry{ID: id, Name: entryName(n), Format: n.Format, Raw: n.Text})
		added++
	}
	if added == 0 && len(entry.subs) == 0 {
		return AddResult{}, fmt.Errorf("%w: нечего добавлять", ErrInvalidInput)
	}
	sections := map[string]json.RawMessage{}
	if added > 0 {
		section, err := encodeMy(cfg)
		if err != nil {
			return AddResult{}, err
		}
		sections[MySection] = section
	}
	now := s.d.Now()
	srcIDs := takenSourceIDs(st)
	live := make(LiveSources, len(entry.subs))
	for _, c := range entry.subs {
		// Идентификатор источника — идентификатор диагностики кандидата, если он
		// свободен: файлы диагностики остаются на месте. Занят (случайное
		// совпадение 8 hex) — берётся новый, диагностика кандидата уберётся
		// уборкой, следующий запрос напишет свою.
		id := c.diagID
		if id == "" || srcIDs[id] {
			var err error
			if id, err = s.uniqueID(srcIDs); err != nil {
				return AddResult{}, err
			}
		}
		srcIDs[id] = true
		section, err := json.Marshal(SubscriptionConfig{
			Kind: KindSubscription, ID: id, Name: c.name, URL: c.url, Enabled: true,
			Exclude: []string{}, Interval: Interval{Mode: IntervalProvider}, AddedAt: now,
			Cloud: c.cloud,
		})
		if err != nil {
			return AddResult{}, err
		}
		sections[sectionName(id)] = section
		live[id] = c.liveSource(now)
	}
	// Хук draftExtras (SetDraftExtras): его секции идут в ту же правку черновика, что
	// источники (группы по умолчанию при первом источнике, D-09).
	if hook := s.extrasHook(); hook != nil {
		var addedIDs []string
		if added > 0 && !SourcePresent(MySection, st.Draft[MySection]) {
			addedIDs = append(addedIDs, MySourceID)
		}
		for id := range live {
			addedIDs = append(addedIDs, id)
		}
		sort.Strings(addedIDs)
		extra, err := hook(st, addedIDs)
		if err != nil {
			return AddResult{}, err
		}
		if sections, err = mergeExtra(sections, extra); err != nil {
			return AddResult{}, err
		}
	}
	var liveFn func(configlayer.Sections) error
	if len(live) > 0 {
		liveFn = func(l configlayer.Sections) error {
			cur, err := readLive(l)
			if err != nil {
				return err
			}
			for id, src := range live {
				cur[id] = src
			}
			return writeLive(l, cur)
		}
	}
	ev, err := s.d.Layer.EditDraftBatch(rev, sections, liveFn)
	if err != nil {
		return AddResult{}, err
	}
	return AddResult{DraftEvent: ev, Subscriptions: len(entry.subs), Nodes: added}, nil
}

// takenSourceIDs — идентификаторы источников, которые уже заняты секциями
// черновика, применённого состояния или живыми данными.
func takenSourceIDs(st configlayer.StateView) map[string]bool {
	taken := map[string]bool{}
	for _, secs := range []configlayer.Sections{st.Draft, st.Applied} {
		for name := range secs {
			if id, ok := sourceID(name); ok {
				taken[id] = true
			}
		}
	}
	if ls, err := readLive(st.Live); err == nil {
		for id := range ls {
			taken[id] = true
		}
	}
	return taken
}
