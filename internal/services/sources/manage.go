package sources

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
)

// Пределы значений настроек источника (U-04, D-04, D-05, D-06).
const (
	maxNameRunes     = 128
	maxExcludeCount  = 100
	maxExcludeRunes  = 200
	maxHWIDLen       = 128
	maxSourceURLLen  = 2048
	maxExcludeIntake = 1000
)

// allowedIntervalHours — допустимые значения интервала обновления в часах.
var allowedIntervalHours = map[int]bool{1: true, 3: true, 6: true, 12: true, 24: true}

// Patch — правка настроек источника. Заданные поля заменяют прежние значения,
// остальные не меняются. У источника «Мои узлы» допустимо только Enabled. Ни
// флажков ядер, ни настроек sockopt, ни фильтров кроме исключения по имени в
// правке нет (U-03, D-04, D-09).
type Patch struct {
	Name     *string   `json:"name,omitempty"`
	Enabled  *bool     `json:"enabled,omitempty"`
	Exclude  *[]string `json:"exclude,omitempty"`
	Interval *Interval `json:"interval,omitempty"`
	HWID     *string   `json:"hwid,omitempty"`
	URL      *string   `json:"url,omitempty"`
}

func (p Patch) empty() bool {
	return p.Name == nil && p.Enabled == nil && p.Exclude == nil && p.Interval == nil && p.HWID == nil && p.URL == nil
}

// InvalidInputError — детализированная ошибка валидации настроек источника.
// Обёртывает ErrInvalidInput (errors.Is(err, ErrInvalidInput) == true), несёт
// машинные поля (Field, Reason, Params) и безопасный человекочитаемый текст без
// секретов и фрагментов ввода, чтобы обработчик передавал причину в ответе API.
type InvalidInputError struct {
	Field   string
	Reason  string
	Params  map[string]string
	Message string
}

func (e *InvalidInputError) Error() string {
	return fmt.Sprintf("%s: %s", ErrInvalidInput.Error(), e.Message)
}

func (e *InvalidInputError) Unwrap() error { return ErrInvalidInput }

func invalidField(field, reason, msg string, kv ...string) error {
	params := map[string]string{}
	if field != "" {
		params["field"] = field
	}
	if reason != "" {
		params["reason"] = reason
	}
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i] != "" && kv[i+1] != "" {
			params[kv[i]] = kv[i+1]
		}
	}
	return &InvalidInputError{
		Field:   field,
		Reason:  reason,
		Params:  params,
		Message: msg,
	}
}

// cleanName проверяет имя источника: до 128 рун, без управляющих символов. Пустое
// имя допустимо — представление возьмёт название из ответа провайдера или домен.
func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > maxNameRunes {
		return "", invalidField("name", "too_long", fmt.Sprintf("имя длиннее %d символов", maxNameRunes), "limit", strconv.Itoa(maxNameRunes))
	}
	for _, r := range name {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return "", invalidField("name", "invalid_chars", "имя содержит недопустимые символы")
		}
	}
	return name, nil
}

// sanitizeName приводит имя, взятое из текста узла (ремарка ссылки, имя в
// YAML), к виду, который проходит cleanName: управляющие символы и переводы
// строк заменяются пробелом, длина обрезается до maxNameRunes. Имя попадает в
// файл провайдера Mihomo и в ссылки групп, а модаль «Изменить» отправляет его
// обратно как есть.
func sanitizeName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > maxNameRunes {
		name = strings.TrimSpace(string(r[:maxNameRunes]))
	}
	return name
}

// entryName — имя записи «Моих узлов» из текста узла: displayName, приведённое
// sanitizeName; имя только из управляющих символов заменяется адресом host:port.
func entryName(n nodes.Node) string {
	if name := sanitizeName(displayName(n)); name != "" {
		return name
	}
	return net.JoinHostPort(n.Host, strconv.Itoa(n.Port))
}

// cleanExclude обрезает шаблоны исключения, отбрасывает пустые и проверяет пределы.
func cleanExclude(list []string) ([]string, error) {
	if len(list) > maxExcludeIntake {
		return nil, invalidField("exclude", "too_many", "слишком много шаблонов исключения", "limit", strconv.Itoa(maxExcludeCount))
	}
	out := make([]string, 0, len(list))
	for _, p := range list {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if utf8.RuneCountInString(p) > maxExcludeRunes {
			return nil, invalidField("exclude", "pattern_too_long", fmt.Sprintf("шаблон исключения длиннее %d символов", maxExcludeRunes), "limit", strconv.Itoa(maxExcludeRunes))
		}
		for _, r := range p {
			if unicode.IsControl(r) || r == utf8.RuneError {
				return nil, invalidField("exclude", "invalid_chars", "шаблон исключения содержит недопустимые символы")
			}
		}
		out = append(out, p)
	}
	if len(out) > maxExcludeCount {
		return nil, invalidField("exclude", "too_many", fmt.Sprintf("больше %d шаблонов исключения", maxExcludeCount), "limit", strconv.Itoa(maxExcludeCount))
	}
	return out, nil
}

// cleanInterval проверяет интервал: provider, off или hours из допустимого набора.
func cleanInterval(iv Interval) (Interval, error) {
	switch iv.Mode {
	case IntervalProvider, IntervalOff:
		return Interval{Mode: iv.Mode}, nil
	case IntervalHours:
		if !allowedIntervalHours[iv.Hours] {
			return Interval{}, invalidField("interval", "invalid_hours", "интервал в часах: допустимо 1, 3, 6, 12, 24")
		}
		return Interval{Mode: IntervalHours, Hours: iv.Hours}, nil
	}
	return Interval{}, invalidField("interval", "invalid_mode", "недопустимый режим интервала")
}

// cleanHWID проверяет свой HWID источника: печатные ASCII без пробелов, до 128
// знаков; пустое значение снимает свой HWID (действует общий).
func cleanHWID(h string) (string, error) {
	h = strings.TrimSpace(h)
	if len(h) > maxHWIDLen {
		return "", invalidField("hwid", "too_long", fmt.Sprintf("HWID длиннее %d символов", maxHWIDLen), "limit", strconv.Itoa(maxHWIDLen))
	}
	for i := 0; i < len(h); i++ {
		if h[i] <= 0x20 || h[i] >= 0x7f {
			return "", invalidField("hwid", "invalid_chars", "HWID содержит недопустимые символы")
		}
	}
	return h, nil
}

// cleanURL проверяет ссылку подписки: http или https с хостом.
func cleanURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxSourceURLLen {
		return "", invalidField("url", "empty_or_too_long", fmt.Sprintf("ссылка подписки пуста или длиннее %d символов", maxSourceURLLen), "limit", strconv.Itoa(maxSourceURLLen))
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", invalidField("url", "invalid_chars", "ссылка подписки содержит недопустимые символы")
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", invalidField("url", "invalid_scheme", "ссылка подписки: нужен адрес http или https")
	}
	return raw, nil
}

// Update правит настройки источника в черновике с проверкой ревизии: устаревшая
// ревизия — configlayer.ErrDraftConflict без записи. Значения проверяются по
// пределам; неизвестный источник — ErrSourceNotFound. Смена URL сохраняет
// идентификатор источника и снимает ожидающий снимок: набор из прежнего адреса к
// новому не относится. Смена HWID снимает его у подписки, которой нет в
// применённом состоянии. Метаданные прежнего провайдера здесь не сбрасываются:
// они хранят отпечаток адреса и HWID (Meta.Print) и к новой настройке не
// относятся сами (metaFor); живые данные применённой подписки правка черновика
// не трогает, планировщик работает по применённой конфигурации.
func (s *Service) Update(rev int64, id string, p Patch) (configlayer.DraftEvent, error) {
	if p.empty() {
		return configlayer.DraftEvent{}, invalidField("patch", "empty", "нечего менять")
	}
	if !idRE.MatchString(id) {
		return configlayer.DraftEvent{}, ErrSourceNotFound
	}
	st, err := s.d.Layer.ReadState()
	if err != nil {
		return configlayer.DraftEvent{}, err
	}
	raw, ok := st.Draft[sectionName(id)]
	if !ok {
		return configlayer.DraftEvent{}, ErrSourceNotFound
	}
	if st.DraftRevision != rev {
		return configlayer.DraftEvent{}, configlayer.ErrDraftConflict
	}

	var section json.RawMessage
	// urlChanged и hwidChanged — изменился адрес или HWID: набор, полученный под
	// прежним адресом или HWID, к новой настройке не относится.
	urlChanged, hwidChanged := false, false
	if id == MySourceID {
		cfg, err := parseMy(raw)
		if err != nil {
			return configlayer.DraftEvent{}, err
		}
		if p.Enabled == nil || p.Name != nil || p.Exclude != nil || p.Interval != nil || p.HWID != nil || p.URL != nil {
			return configlayer.DraftEvent{}, invalidField("patch", "my_only_enabled", "у источника «Мои узлы» меняется только включение")
		}
		cfg.Enabled = *p.Enabled
		if section, err = encodeMy(cfg); err != nil {
			return configlayer.DraftEvent{}, err
		}
	} else {
		cfg, err := parseSubscription(raw)
		if err != nil {
			return configlayer.DraftEvent{}, err
		}
		cfg.ID = id
		if p.Name != nil {
			if cfg.Name, err = cleanName(*p.Name); err != nil {
				return configlayer.DraftEvent{}, err
			}
		}
		if p.Enabled != nil {
			cfg.Enabled = *p.Enabled
		}
		if p.Exclude != nil {
			if cfg.Exclude, err = cleanExclude(*p.Exclude); err != nil {
				return configlayer.DraftEvent{}, err
			}
		}
		if p.Interval != nil {
			if cfg.Interval, err = cleanInterval(*p.Interval); err != nil {
				return configlayer.DraftEvent{}, err
			}
		}
		if p.HWID != nil {
			hwid, err := cleanHWID(*p.HWID)
			if err != nil {
				return configlayer.DraftEvent{}, err
			}
			hwidChanged = hwid != cfg.HWID
			cfg.HWID = hwid
		}
		if p.URL != nil {
			u, err := cleanURL(*p.URL)
			if err != nil {
				return configlayer.DraftEvent{}, err
			}
			urlChanged = u != cfg.URL
			cfg.URL = u
			if urlChanged {
				// При ручной смене адреса сбрасываем учётные данные облачного профиля,
				// чтобы AuthData/APIKey не ушли POST-запросом на новый сторонний домен.
				cfg.Cloud = nil
			}
		}
		if cfg.Exclude == nil {
			cfg.Exclude = []string{}
		}
		if section, err = json.Marshal(cfg); err != nil {
			return configlayer.DraftEvent{}, err
		}
	}

	// Ожидающий набор снимается при смене адреса и при смене HWID у подписки только
	// в черновике. У применённой подписки при смене одного HWID он остаётся: это
	// отложенная запись действующего адреса, а ответ под новым HWID придёт при
	// следующем обновлении, срок которого наступит сразу (Meta.Print не совпадёт).
	_, inApplied := st.Applied[sectionName(id)]
	var liveFn func(configlayer.Sections) error
	if urlChanged || (hwidChanged && !inApplied) {
		liveFn = func(l configlayer.Sections) error {
			cur, err := readLive(l)
			if err != nil {
				return err
			}
			if src := cur[id]; src != nil {
				for _, kl := range src.Kernels {
					kl.Pending = nil
				}
			}
			return writeLive(l, cur)
		}
	}
	return s.d.Layer.EditDraftBatch(rev, map[string]json.RawMessage{sectionName(id): section}, liveFn)
}

// mergeExtra объединяет секции правки источника с секциями, которые передал
// вызывающий (каскад групп, SRC-07): секции источников в extra запрещены, имена
// остальных проверяет слой при записи, значение nil удаляет секцию.
func mergeExtra(base, extra map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage)
	for name, v := range extra {
		if strings.HasPrefix(name, SectionPrefix) {
			return nil, invalidField("extra", "source_section_forbidden", "секции источников нельзя менять дополнительными секциями")
		}
		out[name] = v
	}
	for name, v := range base {
		out[name] = v
	}
	return out, nil
}

// Delete убирает подписку из черновика без правок других секций (DeleteWith).
func (s *Service) Delete(rev int64, id string) (configlayer.DraftEvent, error) {
	return s.DeleteWith(rev, id, nil)
}

// DeleteWith убирает подписку из черновика и одной правкой (одна ревизия) меняет
// секции extra — ссылки групп на её узлы (SRC-07). Живые данные и файлы источника
// удаляются при «Применить»; подписка, которой нет в применённом состоянии,
// теряет живые данные сразу. Источник «Мои узлы» не удаляется: узлы убираются по
// одному (DeleteNodeWith). Секции src_* в extra недопустимы (ErrInvalidInput),
// недопустимое имя секции отвергает слой (ErrInvalidSection); при любой ошибке
// черновик прежний. Значение nil в extra удаляет секцию.
func (s *Service) DeleteWith(rev int64, id string, extra map[string]json.RawMessage) (configlayer.DraftEvent, error) {
	sections, err := mergeExtra(map[string]json.RawMessage{sectionName(id): nil}, extra)
	if err != nil {
		return configlayer.DraftEvent{}, err
	}
	if id == MySourceID {
		return configlayer.DraftEvent{}, invalidField("id", "my_undeletable", "источник «Мои узлы» не удаляется")
	}
	if !idRE.MatchString(id) {
		return configlayer.DraftEvent{}, ErrSourceNotFound
	}
	st, err := s.d.Layer.ReadState()
	if err != nil {
		return configlayer.DraftEvent{}, err
	}
	if _, ok := st.Draft[sectionName(id)]; !ok {
		return configlayer.DraftEvent{}, ErrSourceNotFound
	}
	if st.DraftRevision != rev {
		return configlayer.DraftEvent{}, configlayer.ErrDraftConflict
	}
	_, applied := st.Applied[sectionName(id)]
	var liveFn func(configlayer.Sections) error
	if !applied {
		liveFn = func(l configlayer.Sections) error {
			cur, err := readLive(l)
			if err != nil {
				return err
			}
			delete(cur, id)
			return writeLive(l, cur)
		}
	}
	return s.d.Layer.EditDraftBatch(rev, sections, liveFn)
}

// Reveal возвращает полный URL подписки по явному действию пользователя (D-33):
// из черновика, а если источника там нет — из применённого состояния. В журнал
// адрес не пишется.
func (s *Service) Reveal(id string) (string, error) {
	if id == MySourceID {
		return "", invalidField("id", "my_no_url", "у источника «Мои узлы» нет ссылки")
	}
	if !idRE.MatchString(id) {
		return "", ErrSourceNotFound
	}
	st, err := s.d.Layer.ReadState()
	if err != nil {
		return "", err
	}
	raw, ok := st.Draft[sectionName(id)]
	if !ok {
		raw, ok = st.Applied[sectionName(id)]
	}
	if !ok {
		return "", ErrSourceNotFound
	}
	cfg, err := parseSubscription(raw)
	if err != nil {
		return "", err
	}
	return cfg.URL, nil
}
