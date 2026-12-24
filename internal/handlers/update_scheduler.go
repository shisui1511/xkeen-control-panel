package handlers

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/config"
	"github.com/shisui1511/xkeen-control-panel/internal/rtenv"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const (
	updateCheckInterval = 6 * time.Hour
	updateTickInterval  = 15 * time.Minute
	updateFirstCheck    = 2 * time.Minute
	autoUpdateFile      = "update-auto.json"

	// mainChannelDelay — выдержка релиза на Основном канале до автоустановки.
	// Правило панели, не настройка config.json: срок меняет только срочный релиз
	// (D-26).
	mainChannelDelay = 7 * 24 * time.Hour
)

// Коды auto_state в GET /api/update/state.
const (
	autoStateNone          = "none"
	autoStateDelayed       = "delayed"
	autoStateScheduled     = "scheduled"
	autoStateUrgent        = "urgent"
	autoStateHeld          = "held"
	autoStateDevBuild      = "dev_build"
	autoStateFailedVersion = "failed_version"
)

// AutoInstallRecord — попытка автоустановки: From → Version.
type AutoInstallRecord struct {
	Version   string `json:"version"`
	From      string `json:"from"`
	StartedAt int64  `json:"started_at"`
	OK        bool   `json:"ok"`
	DoneAt    int64  `json:"done_at,omitempty"`
}

// autoUpdateJournal переживает перезапуск панели: после автоустановки новый
// процесс узнаёт по Pending, удалась ли она, а неудачная версия больше не ставится.
type autoUpdateJournal struct {
	Pending       *AutoInstallRecord `json:"pending,omitempty"`
	Last          *AutoInstallRecord `json:"last,omitempty"`
	FailedVersion string             `json:"failed_version,omitempty"`
}

// UpdateCheckState — результат последней проверки и настройки автообновления
// (GET /api/update/state): по нему фронт показывает уведомления.
type UpdateCheckState struct {
	CheckedAt       int64              `json:"checked_at,omitempty"`
	Channel         string             `json:"channel"`
	CurrentVersion  string             `json:"current_version"`
	LatestVersion   string             `json:"latest_version,omitempty"`
	HasUpdate       bool               `json:"has_update"`
	Prerelease      bool               `json:"prerelease"`
	Error           string             `json:"error,omitempty"`
	AutoCheck       bool               `json:"auto_check"`
	AutoInstall     bool               `json:"auto_install"`
	InstallWindow   string             `json:"install_window"`
	FailedVersion   string             `json:"auto_failed_version,omitempty"`
	LastAutoInstall *AutoInstallRecord `json:"last_auto_install,omitempty"`

	// Факты последней успешной проверки о новейшем релизе канала (уведомление):
	// срок и блок xcp-release. Стоп (hold) берётся отсюда: блок новейшего
	// релиза обновляется при каждом прогоне выпуска.
	LatestPublishedAt string `json:"latest_published_at,omitempty"`
	LatestUrgent      bool   `json:"latest_urgent"`
	LatestHold        bool   `json:"latest_hold"`
	// AutoState, AutoInstallOn и AutoVersion считаются в State() при каждом
	// запросе из фактов и настроек; итог не хранится. AutoVersion — версия,
	// которую поставит фоновая установка (кандидат; может быть старше
	// LatestVersion), только вместе с AutoInstallOn.
	AutoState     string `json:"auto_state"`
	AutoInstallOn string `json:"auto_install_on,omitempty"` // YYYY-MM-DD в поясе роутера
	AutoVersion   string `json:"auto_version,omitempty"`

	// autoReleases — релизы канала новее текущей версии из последней успешной
	// проверки; срез заменяется целиком и не изменяется на месте.
	autoReleases []autoRelease
}

// autoDecisionInput — всё, от чего зависит решение об автоустановке.
type autoDecisionInput struct {
	Current       string
	Channel       string
	AutoInstall   bool
	Window        string
	HasUpdate     bool
	Releases      []autoRelease // релизы канала новее текущей версии
	FailedVersion string
	Hold          bool
	Now           time.Time
}

// autoDecisionResult — итог решения: код состояния, дата первого окна
// установки (YYYY-MM-DD) и версия, которую поставит фоновая установка. Дата и
// версия — только для delayed, scheduled и urgent.
type autoDecisionResult struct {
	State     string
	InstallOn string
	Version   string
}

// autoTarget выбирает кандидата автоустановки среди релизов канала новее
// текущей версии. ready — кандидат готов к установке сейчас, иначе notBefore —
// его срок. ok=false — ставить нечего и срок не определить.
//
// Предварительный канал: кандидат — новейший релиз, ближайшее окно.
// Основной канал: кандидат — новейший stable, выдержанный mainChannelDelay от
// published_at или срочный; свежий невыдержанный stable не блокирует более
// старый выдержанный. Нет такого — срок от самого раннего невыдержанного
// (при равных сроках — более новый); он и станет кандидатом в этот срок.
func newerAutoCandidate(best, cand *autoRelease) *autoRelease {
	if best == nil || compareSemver(cand.Version, best.Version) > 0 {
		return cand
	}
	return best
}

func autoTarget(releases []autoRelease, channel string, now time.Time) (target autoRelease, ready bool, notBefore time.Time, ok bool) {
	var best, next *autoRelease
	var nextDue time.Time
	for i := range releases {
		r := &releases[i]
		if channel == "beta" || r.Urgent {
			best = newerAutoCandidate(best, r)
			continue
		}
		published, err := time.Parse(time.RFC3339, r.PublishedAt)
		if err != nil {
			// Срок не определить — на Основном такой релиз не ставится
			continue
		}
		due := published.Add(mainChannelDelay)
		if !due.After(now) {
			best = newerAutoCandidate(best, r)
			continue
		}
		if next == nil || due.Before(nextDue) || (due.Equal(nextDue) && compareSemver(r.Version, next.Version) > 0) {
			next, nextDue = r, due
		}
	}
	switch {
	case best != nil:
		return *best, true, now, true
	case next != nil:
		return *next, false, nextDue, true
	}
	return autoRelease{}, false, time.Time{}, false
}

// autoDecision — единственное решение об автоустановке: его читают и ответ API
// (State), и фоновая установка (tick). Приоритет: dev_build > failed_version >
// held > urgent > scheduled > delayed. failed_version — кандидат совпал с
// версией, на которой автоустановка уже упала.
func autoDecision(in autoDecisionInput) autoDecisionResult {
	if isAlphaBuild(in.Current) {
		return autoDecisionResult{State: autoStateDevBuild}
	}
	if !in.AutoInstall || !in.HasUpdate {
		return autoDecisionResult{State: autoStateNone}
	}
	target, ready, notBefore, ok := autoTarget(in.Releases, in.Channel, in.Now)
	if ok && in.FailedVersion != "" && target.Version == in.FailedVersion {
		return autoDecisionResult{State: autoStateFailedVersion}
	}
	if in.Hold {
		return autoDecisionResult{State: autoStateHeld}
	}
	if !ok {
		return autoDecisionResult{State: autoStateNone}
	}
	res := autoDecisionResult{State: autoStateDelayed, Version: target.Version}
	if ready {
		res.State = autoStateScheduled
		if target.Urgent {
			res.State = autoStateUrgent
		}
	}
	if day, ok := nextWindowDay(notBefore.In(time.Local), in.Window); ok {
		res.InstallOn = day.Format("2006-01-02")
	}
	return res
}

// nextWindowDay — день начала первого окна установки, конец которого позже
// notBefore: окно уже идёт (оно может начаться вчера) или ещё впереди. Окно
// через полночь заканчивается на следующие сутки. Дни строятся через
// time.Date, не прибавлением 24 часов, чтобы переход часов не сдвигал дату.
func nextWindowDay(notBefore time.Time, window string) (time.Time, bool) {
	start, end, err := parseInstallWindow(window)
	if err != nil {
		return time.Time{}, false
	}
	loc := notBefore.Location()
	y, mo, d := notBefore.Date()
	for i := -1; i <= 1; i++ {
		day := time.Date(y, mo, d+i, 0, 0, 0, 0, loc)
		endDay := d + i
		if end <= start {
			endDay++
		}
		windowEnd := time.Date(y, mo, endDay, end/60, end%60, 0, 0, loc)
		if windowEnd.After(notBefore) {
			return day, true
		}
	}
	return time.Time{}, false
}

// UpdateScheduler — фоновая проверка обновлений и автоустановка в окно времени.
// Создаётся в main.go, останавливается через Stop().
type UpdateScheduler struct {
	api     *API
	now     func() time.Time
	version func() string
	check   func(channel, current string) (*UpdateInfo, error)
	install func(channel, version string) bool

	mu      sync.Mutex
	state   UpdateCheckState
	journal autoUpdateJournal

	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

func NewUpdateScheduler(api *API) *UpdateScheduler {
	return &UpdateScheduler{
		api: api,
		now: time.Now,
		version: func() string {
			if api.srv == nil {
				return ""
			}
			return strings.TrimPrefix(api.srv.GetVersion(), "v")
		},
		check: checkLatestRelease,
		install: func(ch, ver string) bool {
			return api.startUpdate(ch, ver, false)
		},
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
}

func checkLatestRelease(channel, current string) (*UpdateInfo, error) {
	releases, err := loadReleases(false)
	if err != nil {
		return nil, err
	}
	info, err := pickLatestRelease(releases, channel)
	if err != nil {
		return nil, err
	}
	info.HasUpdate = updateAvailable(info.LatestVersion, current)
	info.AutoReleases = channelReleasesAbove(releases, channel, current)
	return info, nil
}

func (s *UpdateScheduler) journalPath() string {
	return filepath.Join(s.api.cfg.DataDir, autoUpdateFile)
}

// Start подводит итог автоустановки, прерванной перезапуском, и запускает цикл.
func (s *UpdateScheduler) Start() {
	cur := s.version()
	s.mu.Lock()
	s.loadJournal()
	s.resolvePending(cur)
	s.clearFailedIfReachedLocked(cur)
	s.mu.Unlock()

	go s.loop()
}

func (s *UpdateScheduler) Stop() {
	s.stopOnce.Do(func() {
		close(s.stop)
		<-s.done
	})
}

func (s *UpdateScheduler) loop() {
	defer close(s.done)
	first := time.NewTimer(updateFirstCheck)
	defer first.Stop()
	ticker := time.NewTicker(updateTickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-first.C:
			s.tick()
		case <-ticker.C:
			s.tick()
		}
	}
}

// tick: проверка раз в updateCheckInterval (или при смене канала), затем решение
// об автоустановке.
func (s *UpdateScheduler) tick() {
	cfg := s.api.cfg
	now := s.now()
	current := s.version()

	// Snapshot the mutable cfg fields under cfg.RLock() BEFORE taking s.mu:
	// s.mu only protects s.state/s.journal, not *config.Config, which is
	// shared with UpdateChannelSet/UpdateSettingsHandler writing under
	// cfg.Lock() from arbitrary HTTP-handler goroutines (134-REVIEW CR-01).
	cfg.RLock()
	channel, autoCheck, autoInstall, installWindow := normalizeChannel(cfg.UpdateChannel), cfg.UpdateAutoCheck, cfg.UpdateAutoInstall, cfg.UpdateInstallWindow
	cfg.RUnlock()

	stale := s.prepareTickState(current, channel, now)
	if (autoCheck || autoInstall) && stale {
		info, err := s.check(channel, current)
		s.Record(channel, current, info, err)
	}

	// Сборка разработки и стендовое окружение (XCP_RT_*) не обновляются фоном:
	// проверка для уведомлений и расчёт состояния в GET /api/update/state остаются.
	if isAlphaBuild(current) || !autoInstall || !inInstallWindow(now, installWindow) || rtenv.Active() {
		return
	}
	if _, ready := s.autoInstallCandidate(current, channel, installWindow, autoInstall, now); !ready {
		return
	}

	// Стоп или срочное могли появиться после последней проверки: перед установкой
	// факты релиза читаются заново, решение принимается по свежему блоку.
	info, err := s.check(channel, current)
	s.Record(channel, current, info, err)
	if err != nil {
		log.Printf("Update: auto-install postponed: release check failed: %v", err)
		return
	}
	res, ready := s.autoInstallCandidate(current, channel, installWindow, autoInstall, now)
	if !ready {
		log.Printf("Update: auto-install skipped: %s (candidate %q)", res.State, utils.SanitizeLogInput(res.Version))
		return
	}
	s.startPendingAutoInstall(channel, current, res.Version, installWindow, now)
}

func (s *UpdateScheduler) prepareTickState(current, channel string, now time.Time) (stale bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Автоустановка упала до перезапуска (скачивание, контрольная сумма)
	if s.journal.Pending != nil && getUpdateState().Status == "failed" {
		s.finishPending(false, now)
	}
	s.clearFailedIfReachedLocked(current)
	return s.state.CheckedAt == 0 ||
		s.state.Channel != channel ||
		now.Sub(time.Unix(s.state.CheckedAt, 0)) >= updateCheckInterval
}

func (s *UpdateScheduler) autoInstallCandidate(current, channel, installWindow string, autoInstall bool, now time.Time) (autoDecisionResult, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res := autoDecision(autoDecisionInput{
		Current:       current,
		Channel:       channel,
		AutoInstall:   autoInstall,
		Window:        installWindow,
		HasUpdate:     s.state.HasUpdate,
		Releases:      s.state.autoReleases,
		FailedVersion: s.journal.FailedVersion,
		Hold:          s.state.LatestHold,
		Now:           now,
	})
	ready := s.state.Channel == channel && s.journal.Pending == nil && res.Version != "" &&
		(res.State == autoStateScheduled || res.State == autoStateUrgent)
	return res, ready
}

func (s *UpdateScheduler) startPendingAutoInstall(channel, current, target, installWindow string, now time.Time) {
	s.mu.Lock()
	s.journal.Pending = &AutoInstallRecord{Version: target, From: current, StartedAt: now.Unix()}
	s.saveJournal()
	s.mu.Unlock()

	// Ставится ровно кандидат решения, а не то, что вернёт следующий запрос к GitHub
	if !s.install(channel, target) {
		// Идёт ручное обновление или откат — попробуем в следующий тик
		s.mu.Lock()
		s.journal.Pending = nil
		s.saveJournal()
		s.mu.Unlock()
		return
	}
	log.Printf("Update: auto-install %s → %s started (window %s)",
		utils.SanitizeLogInput(current), utils.SanitizeLogInput(target), utils.SanitizeLogInput(installWindow))
}

// InvalidateChannel немедленно очищает снимок чужого канала после смены
// update_channel, чтобы /api/update/state не возвращал факты предыдущей ветки.
func (s *UpdateScheduler) InvalidateChannel(channel string) {
	ch := normalizeChannel(channel)
	cur := s.version()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state.Channel != ch {
		s.state = UpdateCheckState{
			Channel:        ch,
			CurrentVersion: cur,
		}
	}
}

// clearFailedIfReachedLocked сбрасывает FailedVersion, если панель уже
// работает на этой версии или новее (например, после ручного обновления).
// Вызывается под s.mu.
func (s *UpdateScheduler) clearFailedIfReachedLocked(current string) {
	if s.journal.FailedVersion == "" || current == "" {
		return
	}
	cur := strings.TrimPrefix(current, "v")
	if isAlphaBuild(cur) {
		return
	}
	failed := strings.TrimPrefix(s.journal.FailedVersion, "v")
	if compareSemver(cur, failed) >= 0 {
		log.Printf("Update: clearing failed auto-install version %s (running %s)", s.journal.FailedVersion, cur)
		s.journal.FailedVersion = ""
		s.saveJournal()
	}
}

// Record сохраняет результат проверки — фоновой или ручной (/api/update/check).
func (s *UpdateScheduler) Record(channel, current string, info *UpdateInfo, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.CheckedAt = s.now().Unix()
	s.state.Channel = channel
	s.state.CurrentVersion = current
	if err != nil {
		s.state.Error = err.Error()
		return
	}
	s.state.Error = ""
	s.state.LatestVersion = info.LatestVersion
	s.state.HasUpdate = info.HasUpdate
	s.state.Prerelease = info.Prerelease
	s.state.LatestPublishedAt = info.PublishedAt
	s.state.LatestUrgent = info.Urgent
	s.state.LatestHold = info.Hold
	s.state.autoReleases = info.AutoReleases
}

// State — копия состояния с актуальными настройками из конфига.
func (s *UpdateScheduler) State() UpdateCheckState {
	// Snapshot cfg fields under cfg.RLock() before taking s.mu, not nested
	// inside it: s.mu only guards s.state/s.journal, cfg has its own lock
	// (134-REVIEW CR-01, same class as tick() above).
	cfg := s.api.cfg
	cfg.RLock()
	channel, autoCheck, autoInstall, installWindow := normalizeChannel(cfg.UpdateChannel), cfg.UpdateAutoCheck, cfg.UpdateAutoInstall, cfg.UpdateInstallWindow
	cfg.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.state
	if st.Channel == "" {
		st.Channel = channel
	}
	if st.CurrentVersion == "" {
		st.CurrentVersion = s.version()
	}
	s.clearFailedIfReachedLocked(st.CurrentVersion)
	// Результат другого канала не показываем как доступное обновление
	if st.Channel != channel {
		st.HasUpdate = false
	}
	st.AutoCheck = autoCheck
	st.AutoInstall = autoInstall
	st.InstallWindow = installWindow
	st.FailedVersion = s.journal.FailedVersion
	if s.journal.Last != nil {
		last := *s.journal.Last
		st.LastAutoInstall = &last
	}
	res := autoDecision(autoDecisionInput{
		Current:       st.CurrentVersion,
		Channel:       channel,
		AutoInstall:   autoInstall,
		Window:        installWindow,
		HasUpdate:     st.HasUpdate,
		Releases:      st.autoReleases,
		FailedVersion: st.FailedVersion,
		Hold:          st.LatestHold,
		Now:           s.now(),
	})
	st.AutoState, st.AutoInstallOn, st.AutoVersion = res.State, res.InstallOn, res.Version
	return st
}

// resolvePending: процесс поднялся после автоустановки. Всё ещё старая версия —
// сработал откат, версия помечается неудачной.
func (s *UpdateScheduler) resolvePending(current string) {
	p := s.journal.Pending
	if p == nil {
		return
	}
	ok := current != "" && strings.TrimPrefix(p.From, "v") != strings.TrimPrefix(current, "v")
	if ok {
		// В журнал идёт версия, на которой панель реально поднялась
		installed := strings.TrimPrefix(current, "v")
		if installed != strings.TrimPrefix(p.Version, "v") {
			log.Printf("Update: auto-install target was %s, running %s", p.Version, installed)
		}
		p.Version = installed
	}
	s.finishPending(ok, s.now())
	if ok {
		log.Printf("Update: auto-install %s → %s succeeded", p.From, current)
	} else {
		log.Printf("Update: auto-install %s → %s failed, still on %s", p.From, p.Version, current)
	}
}

func (s *UpdateScheduler) finishPending(ok bool, now time.Time) {
	rec := *s.journal.Pending
	rec.OK = ok
	rec.DoneAt = now.Unix()
	s.journal.Pending = nil
	s.journal.Last = &rec
	if ok {
		s.journal.FailedVersion = ""
	} else {
		s.journal.FailedVersion = rec.Version
	}
	s.saveJournal()
}

func (s *UpdateScheduler) loadJournal() {
	data, err := os.ReadFile(s.journalPath())
	if err != nil {
		return
	}
	if err := json.Unmarshal(data, &s.journal); err != nil {
		log.Printf("Update: broken %s: %v", autoUpdateFile, err)
		s.journal = autoUpdateJournal{}
	}
}

func (s *UpdateScheduler) saveJournal() {
	data, err := json.Marshal(s.journal)
	if err != nil {
		return
	}
	if err := utils.AtomicWriteFile(s.journalPath(), data, 0o600); err != nil {
		log.Printf("Update: save %s: %v", autoUpdateFile, err)
	}
}

// parseInstallWindow разбирает "HH:MM-HH:MM" в минуты от полуночи.
func parseInstallWindow(window string) (start, end int, err error) {
	from, to, ok := strings.Cut(window, "-")
	if !ok {
		return 0, 0, fmt.Errorf("window must be HH:MM-HH:MM")
	}
	if start, err = parseClock(from); err != nil {
		return 0, 0, err
	}
	if end, err = parseClock(to); err != nil {
		return 0, 0, err
	}
	if start == end {
		return 0, 0, fmt.Errorf("window start and end must differ")
	}
	return start, end, nil
}

func parseClock(v string) (int, error) {
	h, m, ok := strings.Cut(strings.TrimSpace(v), ":")
	if !ok || len(h) != 2 || len(m) != 2 {
		return 0, fmt.Errorf("invalid time %q", v)
	}
	hh, err1 := strconv.Atoi(h)
	mm, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return 0, fmt.Errorf("invalid time %q", v)
	}
	return hh*60 + mm, nil
}

// inInstallWindow — попадает ли now в окно; окно может переходить через полночь.
func inInstallWindow(now time.Time, window string) bool {
	start, end, err := parseInstallWindow(window)
	if err != nil {
		return false
	}
	m := now.Hour()*60 + now.Minute()
	if start < end {
		return m >= start && m < end
	}
	return m >= start || m < end
}

func (a *API) SetUpdateScheduler(s *UpdateScheduler) {
	a.updateScheduler = s
}

// UpdateStateHandler — GET /api/update/state: результат последней проверки
// для уведомлений и настройки автообновления.
func (a *API) UpdateStateHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	JSONSuccess(w, a.updateCheckState())
}

func (a *API) updateCheckState() UpdateCheckState {
	if a.updateScheduler == nil {
		// RLock: a.cfg is shared with the SIGHUP password-reload goroutine
		// and other handlers that write to it concurrently (134-REVIEW CR-01).
		a.cfg.RLock()
		defer a.cfg.RUnlock()
		return UpdateCheckState{
			Channel:       normalizeChannel(a.cfg.UpdateChannel),
			AutoState:     autoStateNone,
			AutoCheck:     a.cfg.UpdateAutoCheck,
			AutoInstall:   a.cfg.UpdateAutoInstall,
			InstallWindow: a.cfg.UpdateInstallWindow,
		}
	}
	return a.updateScheduler.State()
}

// UpdateSettingsHandler — POST /api/update/settings: включение фоновой проверки,
// автоустановки и окна времени. Поля необязательны.
func (a *API) UpdateSettingsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		AutoCheck     *bool   `json:"auto_check"`
		AutoInstall   *bool   `json:"auto_install"`
		InstallWindow *string `json:"install_window"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		JSONErrorCode(w, http.StatusBadRequest, "invalid_request_body", a.t(r, "error.invalid_request"))
		return
	}
	if body.InstallWindow != nil {
		if _, _, err := parseInstallWindow(*body.InstallWindow); err != nil {
			JSONErrorCodeDetail(w, http.StatusBadRequest, "update_window_invalid", a.t(r, "update.window_invalid"), err.Error())
			return
		}
	}
	// Lock/Unlock bracket only the field writes (134-REVIEW CR-01);
	// config.Save below takes its own RLock for the marshal, so it must run
	// unlocked here to avoid deadlocking against that RLock.
	a.cfg.Lock()
	if body.InstallWindow != nil {
		a.cfg.UpdateInstallWindow = *body.InstallWindow
	}
	if body.AutoCheck != nil {
		a.cfg.UpdateAutoCheck = *body.AutoCheck
	}
	if body.AutoInstall != nil {
		a.cfg.UpdateAutoInstall = *body.AutoInstall
	}
	a.cfg.Unlock()
	if err := config.Save(a.cfg.ConfigPath, a.cfg); err != nil {
		JSONErrorCodeDetail(w, http.StatusInternalServerError, "update_save_failed", a.t(r, "update.save_failed"), err.Error())
		return
	}
	JSONSuccess(w, a.updateCheckState())
}
