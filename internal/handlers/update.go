package handlers

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"math"
	"math/bits"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/config"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const (
	githubAPIReleases = "https://api.github.com/repos/shisui1511/xkeen-control-panel/releases"
	githubDownloadURL = "https://github.com/shisui1511/xkeen-control-panel/releases/download"

	lastUpdateResultFile    = "update-last-result.json"
	lastUpdateResultTTL     = 300 // секунд (5 минут)
	releaseRegressionPrefix = "> На стенде найдена регрессия"

	updateDiskSafetyReserve uint64 = 8 << 20  // 8 MiB
	minEstimatedBinarySize  uint64 = 24 << 20 // 24 MiB
)

var strictSemverRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)

func isValidPanelSemver(v string) bool {
	return v != "" && len(v) <= 64 && !strings.Contains(v, "..") && strictSemverRe.MatchString(v)
}

type UpdateInfo struct {
	CurrentVersion  string        `json:"current_version"`
	LatestVersion   string        `json:"latest_version"`
	HasUpdate       bool          `json:"has_update"`
	ChannelSwitch   bool          `json:"channel_switch"`
	AheadOfChannel  bool          `json:"ahead_of_channel"`
	NoPrereleaseYet bool          `json:"no_prerelease_yet"`
	Channel         string        `json:"channel"`
	DownloadURL     string        `json:"download_url,omitempty"`
	DownloadSize    int64         `json:"download_size,omitempty"` // байт, .gz если есть
	PlainSize       int64         `json:"-"`                       // размер несжатого бинарника для проверки места
	ExpectedSHA256  string        `json:"-"`                       // sha256 несжатого ассета из assets[].digest
	Prerelease      bool          `json:"prerelease"`
	PublishedAt     string        `json:"published_at,omitempty"`
	Changelog       string        `json:"changelog,omitempty"`
	Releases        []ReleaseNote `json:"releases,omitempty"` // от новой версии к текущей
	// Urgent и Hold — блок xcp-release первой строки тела релиза: срочный релиз
	// снимает задержку Основного канала, стоп держит автоустановку.
	Urgent bool `json:"urgent"`
	Hold   bool `json:"hold"`
	// AutoReleases — релизы канала новее текущей версии: из них планировщик
	// выбирает кандидата автоустановки (он может быть старше LatestVersion).
	AutoReleases []autoRelease `json:"-"`
}

// autoRelease — факты релиза канала, нужные для выбора кандидата автоустановки.
type autoRelease struct {
	Version     string
	PublishedAt string
	Urgent      bool
}

// ReleaseNote — описание одного релиза между текущей и доступной версией.
type ReleaseNote struct {
	Version     string `json:"version"`
	Prerelease  bool   `json:"prerelease"`
	PublishedAt string `json:"published_at,omitempty"`
	URL         string `json:"url,omitempty"`
	Body        string `json:"body"`
}

type UpdateStatus struct {
	Status string `json:"status"` // idle, checking, downloading, installing, restarting, restoring, done, failed
	// Message — для логов; UI переводит по MessageCode.
	Message string `json:"message"`
	// MessageCode — машинный код шага или сбоя из закрытого перечня; Params —
	// плоские параметры подписи (version, detail).
	MessageCode string            `json:"message_code,omitempty"`
	Params      map[string]string `json:"params,omitempty"`
	Progress    int               `json:"progress"` // 0-100
	Downloaded  int64             `json:"downloaded,omitempty"`
	Total       int64             `json:"total,omitempty"`
	Timestamp   int64             `json:"timestamp"`
}

var (
	updateState   = UpdateStatus{Status: "idle"}
	updateStateMu sync.RWMutex
)

func getUpdateState() UpdateStatus {
	updateStateMu.RLock()
	defer updateStateMu.RUnlock()
	return updateState
}

func setUpdateState(s UpdateStatus) {
	updateStateMu.Lock()
	defer updateStateMu.Unlock()
	updateState = s
}

// Швы для тестов, в продакшене не меняются: сеть и путь к бинарнику панели.
// releasesFetcher и verifyChecksumFn в продакшене nil — их перехватывают хелперы
// loadReleases и verifyDownloadedChecksum (в Go функции сравнимы только с nil).
var (
	releasesFetcher  func() ([]githubRelease, error)
	downloadBinaryFn = downloadBinary
	verifyChecksumFn func(filePath, binaryName, checksumURL string) error
	binaryPathFn     = func() string {
		binPath := "/opt/sbin/xcp"
		if exe, err := os.Executable(); err == nil {
			if realPath, err := filepath.EvalSymlinks(exe); err == nil {
				binPath = realPath
			} else {
				binPath = exe
			}
		}
		return binPath
	}
)

func makeUpdateStatus(status string, progress int, code string, params map[string]string, message string) UpdateStatus {
	var p map[string]string
	if len(params) > 0 {
		p = maps.Clone(params)
	}
	return UpdateStatus{
		Status:      status,
		Message:     message,
		MessageCode: code,
		Params:      p,
		Progress:    progress,
		Timestamp:   time.Now().Unix(),
	}
}

// setUpdateStep публикует шаг обновления целиком: статус, прогресс, код и
// параметры подписи. Карта params копируется и после публикации не мутируется
// (getUpdateState копирует структуру, но не карту), поэтому код и параметры
// прошлого шага не переходят в следующий.
func setUpdateStep(status string, progress int, code string, params map[string]string, message string) {
	setUpdateState(makeUpdateStatus(status, progress, code, params, message))
}

func lastUpdateResultPath(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, lastUpdateResultFile)
}

// saveLastUpdateResult атомарно сохраняет исход аварийного отката на диск
// (0600) до запуска откатившегося процесса, чтобы клиент увидел реальный код
// auto_rollback_done / restart_failed / auto_rollback_failed после srv.Shutdown.
func saveLastUpdateResult(dataDir string, st UpdateStatus) {
	p := lastUpdateResultPath(dataDir)
	if p == "" {
		return
	}
	data, err := json.Marshal(st)
	if err != nil {
		return
	}
	if err := utils.AtomicWriteFile(p, data, 0o600); err != nil {
		log.Printf("Update: failed to persist last update result %s: %v", p, err)
	}
}

// clearLastUpdateResult удаляет одноразовый файл результата аварийного отката.
func clearLastUpdateResult(dataDir string) {
	p := lastUpdateResultPath(dataDir)
	if p == "" {
		return
	}
	_ = os.Remove(p)
}

// loadLastUpdateResult читает и немедленно удаляет одноразовый файл результата
// аварийного отката при запуске процесса, восстанавливая статус failed, если он
// не старше lastUpdateResultTTL (5 мин).
func loadLastUpdateResult(dataDir string) {
	p := lastUpdateResultPath(dataDir)
	if p == "" {
		return
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return
	}
	_ = os.Remove(p)
	var st UpdateStatus
	if err := json.Unmarshal(data, &st); err != nil {
		return
	}
	if st.Status != "failed" || st.Timestamp <= 0 {
		return
	}
	age := time.Now().Unix() - st.Timestamp
	if age < -60 || age > lastUpdateResultTTL {
		return
	}
	setUpdateState(st)
}

func (a *API) UpdateCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	q := r.URL.Query()
	channel := q.Get("channel")
	if channel == "" {
		channel = "stable"
	}
	if channel != "stable" && channel != "beta" {
		JSONErrorCode(w, http.StatusBadRequest, "update_channel_invalid", a.t(r, "update.channel_invalid"))
		return
	}
	force := q.Get("force") == "1" || q.Get("force") == "true"

	currentVersion := strings.TrimPrefix(a.srv.GetVersion(), "v")

	releases, err := loadReleases(force)
	if err != nil {
		JSONErrorCodeDetail(w, http.StatusInternalServerError, "update_check_failed", a.t(r, "update.check_failed"), err.Error())
		return
	}
	info, err := pickLatestRelease(releases, channel)
	if err != nil {
		JSONErrorCodeDetail(w, http.StatusInternalServerError, "update_check_failed", a.t(r, "update.check_failed"), err.Error())
		return
	}

	populateUpdateCheckInfo(releases, info, channel, currentVersion)
	a.cfg.RLock()
	sameChannel := channel == normalizeChannel(a.cfg.UpdateChannel)
	a.cfg.RUnlock()
	if a.updateScheduler != nil && sameChannel {
		// Ручная проверка обновляет и уведомления
		a.updateScheduler.Record(channel, currentVersion, info, nil)
	}

	JSONSuccess(w, info)
}

func populateUpdateCheckInfo(releases []githubRelease, info *UpdateInfo, channel, currentVersion string) {
	cmp := compareSemver(info.LatestVersion, currentVersion)
	info.CurrentVersion = currentVersion
	info.Channel = channel
	info.HasUpdate = cmp > 0
	info.AheadOfChannel = cmp < 0
	info.ChannelSwitch = cmp < 0
	info.NoPrereleaseYet = channel == "beta" && !info.Prerelease && cmp == 0 && !isAlphaBuild(currentVersion)
	info.AutoReleases = channelReleasesAbove(releases, channel, currentVersion)

	if !info.HasUpdate && !info.ChannelSwitch {
		return
	}
	binaryName := fmt.Sprintf("xcp_v%s_%s", info.LatestVersion, releaseArch())
	info.DownloadURL = fmt.Sprintf("%s/v%s/%s", githubDownloadURL, info.LatestVersion, binaryName)
	info.DownloadSize, info.PlainSize, info.ExpectedSHA256 = releaseAssetMeta(releases, info.LatestVersion, binaryName)
	if info.HasUpdate {
		info.Releases = releaseNotesBetween(releases, channel, currentVersion, info.LatestVersion)
	} else {
		info.Releases = releaseNoteForVersion(releases, channel, info.LatestVersion)
	}
}

func parseUpdateInstallRequest(r *http.Request) (channel, want string, allowSwitch bool, errCode, errKey string) {
	channel = strings.TrimSpace(r.URL.Query().Get("channel"))
	var req struct {
		Channel        string `json:"channel"`
		Version        string `json:"version"`
		SwitchChannel  bool   `json:"switch_channel"`
		AllowDowngrade bool   `json:"allow_downgrade"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			return "", "", false, "invalid_request_body", "error.invalid_request"
		}
	}
	if ch := strings.TrimSpace(req.Channel); ch != "" {
		channel = ch
	}
	if channel == "" {
		channel = "stable"
	}
	if channel != "stable" && channel != "beta" {
		return "", "", false, "update_channel_invalid", "update.channel_invalid"
	}

	want = strings.TrimPrefix(strings.TrimSpace(req.Version), "v")
	if want != "" && !isValidPanelSemver(want) {
		return "", "", false, "invalid_request_body", "error.invalid_request"
	}
	allowSwitch = req.SwitchChannel || req.AllowDowngrade
	if allowSwitch && want == "" {
		return "", "", false, "update_version_required", "update.version_required"
	}
	return channel, want, allowSwitch, "", ""
}

func (a *API) UpdateInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	channel, want, allowSwitch, errCode, errKey := parseUpdateInstallRequest(r)
	if errCode != "" {
		JSONErrorCode(w, http.StatusBadRequest, errCode, a.t(r, errKey))
		return
	}

	if !a.startUpdate(channel, want, allowSwitch) {
		JSONErrorCode(w, http.StatusConflict, "update_in_progress", a.t(r, "update.in_progress"))
		return
	}
	JSONSuccess(w, getUpdateState())
}

// startUpdate запускает обновление, если другое не идёт: проверка и захват
// состояния — под одной блокировкой, чтобы кнопка и автоустановка не стартовали
// обновление дважды. want — целевая версия (фоновая установка или ручная смена
// ветки); пусто — новейший релиз канала (обычная ручная установка вверх).
// allowSwitch разрешает явный ручной переход на версию ниже текущей.
func (a *API) startUpdate(channel, want string, allowSwitch bool) bool {
	updateStateMu.Lock()
	if updateState.Status != "idle" && updateState.Status != "failed" && updateState.Status != "done" {
		updateStateMu.Unlock()
		return false
	}
	updateState = UpdateStatus{Status: "checking", MessageCode: "checking", Progress: 5, Timestamp: time.Now().Unix()}
	updateStateMu.Unlock()

	clearLastUpdateResult(a.cfg.DataDir)
	go a.performUpdate(channel, want, allowSwitch)
	return true
}

// restoreBinaryAtomic атомарно восстанавливает бинарник binPath из резервной
// копии srcPath через уникальный временный файл atomic-xcp-copy-* с правами 0755.
// При ошибке временный файл гарантированно удаляется, а резервная копия srcPath
// сохраняется.
func restoreBinaryAtomic(srcPath, binPath string) error {
	return copyFileAtomic(srcPath, binPath, 0o755)
}

func (a *API) UpdateRollback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	backupDir := filepath.Join(a.cfg.DataDir, "backup")
	binPath := binaryPathFn()

	// Тело необязательно: {"backup": "xcp.bak.<unix>[.<версия>]"}, без него — самая новая копия
	var req struct {
		Backup string `json:"backup"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			JSONErrorCode(w, http.StatusBadRequest, "invalid_request_body", a.t(r, "error.invalid_request"))
			return
		}
	}

	// Атомарная проверка и захват состояния под одной блокировкой (без TOCTOU).
	updateStateMu.Lock()
	if updateState.Status != "idle" && updateState.Status != "failed" && updateState.Status != "done" {
		updateStateMu.Unlock()
		JSONErrorCode(w, http.StatusConflict, "update_in_progress", a.t(r, "update.in_progress"))
		return
	}
	prevState := updateState
	updateState = UpdateStatus{
		Status:      "restoring",
		MessageCode: "rollback_restoring",
		Progress:    10,
		Timestamp:   time.Now().Unix(),
	}
	updateStateMu.Unlock()

	latestBackup, err := resolveBackup(backupDir, req.Backup)
	if err != nil {
		setUpdateState(prevState)
		JSONErrorCode(w, http.StatusNotFound, "update_no_backup", a.t(r, "update.no_backup"))
		return
	}

	// Версия копии — вторая группа имени xcp.bak.<unix>[.<версия>]
	versionParams := map[string]string{}
	if m := backupNameRe.FindStringSubmatch(filepath.Base(latestBackup)); m != nil && m[2] != "" {
		versionParams["version"] = m[2]
	}

	clearLastUpdateResult(a.cfg.DataDir)
	setUpdateStep("restoring", 10, "rollback_restoring", versionParams, "")

	if err := restoreBinaryAtomic(latestBackup, binPath); err != nil {
		msg := "Rollback failed: " + err.Error()
		setUpdateStep("failed", 0, "rollback_failed", map[string]string{"detail": err.Error()}, msg)
		JSONErrorCodeDetail(w, http.StatusInternalServerError, "update_rollback_failed", a.t(r, "update.rollback_failed"), err.Error())
		return
	}

	// Restart (короткая задержка 500ms, чтобы клиент гарантированно получил 200 OK до srv.Shutdown)
	setUpdateStep("restarting", 90, "restarting", versionParams, "Restarting...")

	go func() {
		time.Sleep(500 * time.Millisecond)
		a.restartProcess(binPath, latestBackup, a.cfg.DataDir, "")
	}()

	JSONSuccess(w, getUpdateState())
}

func (a *API) UpdateStatusEndpoint(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	JSONSuccess(w, getUpdateState())
}

func (a *API) UpdateEventsSSE(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	flusher, ok := w.(http.Flusher)
	if !ok {
		a.errorResponse(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	// Сразу отправляем текущий статус
	state := getUpdateState()
	data, err := json.Marshal(state)
	if err == nil {
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	lastState := state
	stopping := a.srv.Stopping()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-stopping:
			return
		case <-ticker.C:
			currentState := getUpdateState()
			if currentState.Status != lastState.Status || currentState.Progress != lastState.Progress || currentState.Message != lastState.Message ||
				currentState.MessageCode != lastState.MessageCode || !maps.Equal(currentState.Params, lastState.Params) {
				data, err := json.Marshal(currentState)
				if err == nil {
					fmt.Fprintf(w, "data: %s\n\n", data)
					flusher.Flush()
				}
				lastState = currentState
			}
			if currentState.Status == "done" || currentState.Status == "failed" {
				return
			}
		}
	}
}

// UpdateChannelHandler маршрутизирует GET → UpdateChannelGet, POST → UpdateChannelSet.
func (a *API) UpdateChannelHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.UpdateChannelGet(w, r)
	case http.MethodPost:
		a.UpdateChannelSet(w, r)
	default:
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
	}
}

// UpdateChannelGet возвращает сохранённый канал обновлений (stable/beta);
// пустое и устаревшее значение читаются как stable.
func (a *API) UpdateChannelGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	a.cfg.RLock()
	ch := normalizeChannel(a.cfg.UpdateChannel)
	a.cfg.RUnlock()
	JSONSuccess(w, map[string]string{"channel": ch})
}

// UpdateChannelSet сохраняет выбранный канал обновлений в config.json.
func (a *API) UpdateChannelSet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Channel string `json:"channel"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		JSONErrorCode(w, http.StatusBadRequest, "invalid_request_body", a.t(r, "error.invalid_request"))
		return
	}
	switch body.Channel {
	case "stable", "beta":
	default:
		JSONErrorCode(w, http.StatusBadRequest, "update_channel_invalid", a.t(r, "update.channel_invalid"))
		return
	}
	// Lock/Unlock bracket only the field write (134-REVIEW CR-01);
	// config.Save below takes its own RLock for the marshal, so it must run
	// unlocked here to avoid deadlocking against that RLock.
	a.cfg.Lock()
	a.cfg.UpdateChannel = body.Channel
	dataDir := a.cfg.DataDir
	cfgPath := a.cfg.ConfigPath
	a.cfg.Unlock()
	if err := config.Save(cfgPath, a.cfg); err != nil {
		JSONErrorCodeDetail(w, http.StatusInternalServerError, "update_save_failed", a.t(r, "update.save_failed"), err.Error())
		return
	}
	if a.updateScheduler != nil {
		a.updateScheduler.InvalidateChannel(body.Channel)
	}
	if dataDir == "" && cfgPath != "" {
		dataDir = filepath.Dir(cfgPath)
	}
	if dataDir != "" {
		a.cfg.RLock()
		currentChannel := a.cfg.UpdateChannel
		a.cfg.RUnlock()
		channelPath := filepath.Join(dataDir, "channel")
		if err := utils.AtomicWriteFile(channelPath, []byte(currentChannel+"\n"), 0o644); err != nil {
			log.Printf("Update: failed to sync channel file %s: %v", channelPath, err)
		}
	}
	JSONSuccess(w, map[string]string{"channel": body.Channel})
}

// downloadAndVerifyUpdateBinary скачивает целевой бинарник в уникальный временный
// файл внутри binDir (os.CreateTemp без следования симлинкам), проверяет SHA-256
// и выставляет права 0755. При ошибке временный файл удаляется до возврата.
func downloadAndVerifyUpdateBinary(binDir string, info *UpdateInfo) (tempFile, errCode, errMsg string) {
	binaryName := fmt.Sprintf("xcp_v%s_%s", info.LatestVersion, releaseArch())
	downloadURL := fmt.Sprintf("%s/v%s/%s", githubDownloadURL, info.LatestVersion, binaryName)

	tmpF, err := os.CreateTemp(binDir, "atomic-xcp-new-*")
	if err != nil {
		return "", "download_failed", "Download failed: " + err.Error()
	}
	tempPath := tmpF.Name()
	_ = tmpF.Close()

	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tempPath)
		}
	}()

	if err := downloadBinaryFn(downloadURL, tempPath, reportDownloadProgress); err != nil {
		return "", "download_failed", "Download failed: " + err.Error()
	}
	if err := verifyDownloadedChecksum(tempPath, binaryName, info.ExpectedSHA256, downloadURL+".sha256"); err != nil {
		return "", "checksum_failed", "Checksum verification failed: " + err.Error()
	}
	if err := os.Chmod(tempPath, 0o755); err != nil {
		return "", "chmod_failed", "Failed to set permissions: " + err.Error()
	}
	ok = true
	return tempPath, "", ""
}

// performUpdate ставит want (фоновая установка или явная смена ветки) либо
// новейший релиз канала, если want пуст (обычная ручная установка вверх).
// При allowSwitch == true допускается установка релиза с версией ниже текущей
// (переключение канала с обязательным бэкапом текущего бинарника).
func (a *API) performUpdate(channel, want string, allowSwitch bool) {
	defer func() {
		if r := recover(); r != nil {
			setUpdateStep("failed", 0, "panic", map[string]string{"detail": fmt.Sprint(r)}, fmt.Sprintf("Panic: %v", r))
		}
	}()

	// Step 1: Check target release
	setUpdateStep("checking", 10, "checking", nil, "Checking for updates...")

	info, err := fetchUpdateTarget(channel, want)
	if err != nil {
		setUpdateStep("failed", 0, "check_failed", map[string]string{"detail": err.Error()}, "Failed to check updates: "+err.Error())
		return
	}

	currentVersion := strings.TrimPrefix(a.srv.GetVersion(), "v")
	if compareSemver(info.LatestVersion, currentVersion) == 0 || (!allowSwitch && !updateAvailable(info.LatestVersion, currentVersion)) {
		setUpdateStep("done", 100, "up_to_date", nil, "Already up to date")
		return
	}

	// Determine binary path early so temp file is on the same filesystem
	binPath := binaryPathFn()
	backupDir := filepath.Join(a.cfg.DataDir, "backup")
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		setUpdateStep("failed", 0, "backup_failed", map[string]string{"detail": err.Error()}, "Backup dir failed: "+err.Error())
		return
	}

	var curBinSize int64
	if fi, err := os.Stat(binPath); err == nil {
		curBinSize = fi.Size()
	}
	if err := checkUpdateDiskSpace(filepath.Dir(binPath), backupDir, info.PlainSize, info.DownloadSize, curBinSize); err != nil {
		setUpdateStep("failed", 0, "disk_full", map[string]string{"detail": err.Error()}, "Insufficient disk space: "+err.Error())
		return
	}

	// Step 2: Download & verify SHA-256
	setUpdateStep("downloading", 30, "downloading", map[string]string{"version": info.LatestVersion}, "Downloading update...")

	tempFile, dlCode, dlMsg := downloadAndVerifyUpdateBinary(filepath.Dir(binPath), info)
	if dlCode != "" {
		detail := dlMsg
		if _, after, ok := strings.Cut(dlMsg, ": "); ok {
			detail = after
		}
		setUpdateStep("failed", 0, dlCode, map[string]string{"detail": detail}, dlMsg)
		return
	}
	keepTemp := false
	defer func() {
		if !keepTemp {
			_ = os.Remove(tempFile)
		}
	}()

	// Step 3: Backup current binary (атомарно, без обрезанных файлов при ENOSPC)
	setUpdateStep("installing", 60, "backup_creating", map[string]string{"version": currentVersion}, "Creating backup...")

	backupPath := filepath.Join(backupDir, backupFileName(time.Now(), currentVersion))
	if err := copyFileAtomic(binPath, backupPath, 0o755); err != nil {
		setUpdateStep("failed", 0, "backup_failed", map[string]string{"detail": err.Error()}, "Backup failed: "+err.Error())
		return
	}

	// Step 4: Atomic replace
	setUpdateStep("installing", 75, "installing", map[string]string{"version": info.LatestVersion}, "Installing update...")

	if err := os.Rename(tempFile, binPath); err != nil {
		_ = restoreBinaryAtomic(backupPath, binPath)
		setUpdateStep("failed", 0, "install_failed", map[string]string{"detail": err.Error()}, "Install failed: "+err.Error())
		return
	}
	keepTemp = true

	// Prune old backups, keep latest 5
	if err := pruneBackupsDir(backupDir, 5); err != nil {
		log.Printf("Update: pruneBackups warning: %v", err)
	}

	// Step 5: Restart
	setUpdateStep("restarting", 90, "restarting", map[string]string{"version": info.LatestVersion}, "Restarting...")

	time.Sleep(500 * time.Millisecond)

	go a.restartProcess(binPath, backupPath, a.cfg.DataDir, info.LatestVersion)
}

func (a *API) restartProcess(binPath string, backupPath string, dataDir string, expectedVersion string) {
	// Shutdown the server listener so the new process can bind to the port
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("Update: shutdown error: %v", err)
	}

	// Обновляем устаревший init-скрипт S99xcp (если ещё без xcp_stop(), WR-05).
	if updated, err := EnsureUpdatedInitScript(defaultInitScriptPath); err != nil {
		log.Printf("Update: failed to update %s: %v", defaultInitScriptPath, err)
	} else if updated {
		log.Printf("Update: updated %s with xcp_stop() exit wait", defaultInitScriptPath)
	}

	// Останавливаем ВСЕ фоновые сервисы (включая auth, configlayer, sources,
	// traffic, limits) строго ДО запуска нового процесса: исключает split-brain
	// и перезапись файлов состояния старым процессом поверх нового.
	if a.stopAllFn != nil {
		a.stopAll()
	} else {
		if authSvc := a.srv.GetAuthService(); authSvc != nil {
			authSvc.Stop()
		}
		if a.configLayer != nil {
			a.configLayer.Stop()
		}
	}

	// Fork new process с тем же конфигом, с которым запущен текущий: data_dir
	// может не совпадать с каталогом config.json
	configPath := filepath.Join(dataDir, "config.json")
	if a.cfg != nil && a.cfg.ConfigPath != "" {
		configPath = a.cfg.ConfigPath
	}
	cmd := exec.Command(binPath, "-config", configPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}

	if err := cmd.Start(); err != nil {
		a.rollbackAfterStartFailure(binPath, backupPath, configPath, dataDir, err)
		return
	}

	// Health check
	time.Sleep(2 * time.Second)
	if waitNewProcessHealthy(a.cfg.Port, a.cfg.HTTPS.Enabled, expectedVersion) {
		var doneParams map[string]string
		if expectedVersion != "" {
			doneParams = map[string]string{"version": expectedVersion}
		}
		setUpdateStep("done", 100, "complete", doneParams, "Update complete")
		time.Sleep(1 * time.Second)
		a.flushLogs()
		os.Exit(0)
	}

	a.rollbackAfterHealthFailure(cmd, binPath, backupPath, configPath, dataDir)
}

func waitNewProcessHealthy(port int, httpsEnabled bool, expectedVersion string) bool {
	scheme := "http"
	client := &http.Client{Timeout: 5 * time.Second}
	if httpsEnabled {
		scheme = "https"
		client.Transport = &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // localhost-only health check
		}
	}
	healthURL := fmt.Sprintf("%s://localhost:%d/api/version", scheme, port)
	wantVer := strings.TrimPrefix(expectedVersion, "v")

	for i := 0; i < 10; i++ {
		if checkLocalPanelVersion(client, healthURL, wantVer) {
			return true
		}
		time.Sleep(1 * time.Second)
	}
	return false
}

func checkLocalPanelVersion(client *http.Client, healthURL, wantVer string) bool {
	resp, err := client.Get(healthURL)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	if wantVer == "" {
		return true
	}
	var versionResp struct {
		PanelVersion string `json:"panel_version"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&versionResp)
	return wantVer == strings.TrimPrefix(versionResp.PanelVersion, "v")
}

// rollbackAfterStartFailure атомарно откатывает бинарник при сбое cmd.Start(),
// сохраняет исход в update-last-result.json строго до запуска откатившегося
// процесса, перезапускает прежнюю версию, сбрасывает буфер журнала (WR-06) и
// завершает процесс.
func (a *API) rollbackAfterStartFailure(binPath, backupPath, configPath, dataDir string, startErr error) {
	msg := "Restart failed: " + startErr.Error()
	code := "restart_failed"
	params := map[string]string{"detail": startErr.Error()}
	log.Printf("Update: %s", msg)
	if backupPath != "" {
		if err := restoreBinaryAtomic(backupPath, binPath); err != nil {
			log.Printf("Update: atomic rollback after start failure failed: %v", err)
			msg = "Restart failed, rollback failed: " + err.Error()
			code = "auto_rollback_failed"
			params = map[string]string{"detail": err.Error()}
			saveLastUpdateResult(dataDir, makeUpdateStatus("failed", 0, code, params, msg))
		} else {
			doneMsg := "Restart failed, automatic rollback to the backup performed"
			saveLastUpdateResult(dataDir, makeUpdateStatus("failed", 0, "auto_rollback_done", nil, doneMsg))
			rollbackCmd := exec.Command(binPath, "-config", configPath)
			rollbackCmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := rollbackCmd.Start(); err == nil {
				msg = doneMsg
				code = "auto_rollback_done"
				params = nil
				log.Printf("Update: %s", msg)
			} else {
				log.Printf("Update: rollback process start failed: %v", err)
				msg = "Restart failed, automatic rollback could not start: " + err.Error()
				code = "auto_rollback_start_failed"
				params = map[string]string{"detail": err.Error()}
				saveLastUpdateResult(dataDir, makeUpdateStatus("failed", 0, code, params, msg))
			}
		}
	} else {
		saveLastUpdateResult(dataDir, makeUpdateStatus("failed", 0, code, params, msg))
	}
	setUpdateStep("failed", 0, code, params, msg)
	time.Sleep(1 * time.Second)
	a.flushLogs()
	os.Exit(1)
}

// rollbackAfterHealthFailure завершает не прошедший health-check дочерний процесс,
// ждёт его выхода до 3 с, атомарно откатывает бинарник, сохраняет исход в
// update-last-result.json строго до запуска прежней версии, запускает её,
// сбрасывает буфер журнала (WR-06) и выходит с кодом 1.
func (a *API) rollbackAfterHealthFailure(cmd *exec.Cmd, binPath, backupPath, configPath, dataDir string) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		waitDone := make(chan error, 1)
		go func() {
			waitDone <- cmd.Wait()
		}()
		select {
		case <-waitDone:
		case <-time.After(3 * time.Second):
			log.Printf("Update: killed child process did not exit within 3s")
		}
	}

	msg := "Health check failed"
	code := "health_check_failed"
	var params map[string]string
	log.Printf("Update: %s", msg)
	if backupPath != "" {
		if err := restoreBinaryAtomic(backupPath, binPath); err != nil {
			msg = "Health check failed, rollback failed: " + err.Error()
			code = "auto_rollback_failed"
			params = map[string]string{"detail": err.Error()}
			log.Printf("Update: %s", msg)
			saveLastUpdateResult(dataDir, makeUpdateStatus("failed", 0, code, params, msg))
		} else {
			doneMsg := "Health check failed, automatic rollback to the backup performed"
			saveLastUpdateResult(dataDir, makeUpdateStatus("failed", 0, "auto_rollback_done", nil, doneMsg))
			rollbackCmd := exec.Command(binPath, "-config", configPath)
			rollbackCmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := rollbackCmd.Start(); err == nil {
				msg = doneMsg
				code = "auto_rollback_done"
				log.Printf("Update: %s", msg)
			} else {
				msg = "Health check failed, automatic rollback could not start: " + err.Error()
				code = "auto_rollback_start_failed"
				params = map[string]string{"detail": err.Error()}
				log.Printf("Update: %s", msg)
				saveLastUpdateResult(dataDir, makeUpdateStatus("failed", 0, code, params, msg))
			}
		}
	} else {
		saveLastUpdateResult(dataDir, makeUpdateStatus("failed", 0, code, params, msg))
	}

	setUpdateStep("failed", 0, code, params, msg)
	time.Sleep(1 * time.Second)
	a.flushLogs()
	os.Exit(1)
}

// compareSemver сравнивает две версии без префикса "v".
// Возвращает -1 (a < b), 0 (a == b), 1 (a > b).
// Pre-release суффикс (через "-") считается меньше стабильной версии.
// compareSemver compares two versions per SemVer 2.0: numeric core, then
// pre-release identifiers (numeric ones numerically, "dev.9" < "dev.17"),
// a release ranks above its pre-releases, build metadata is ignored.
func compareSemver(a, b string) int {
	a, _, _ = strings.Cut(a, "+")
	b, _, _ = strings.Cut(b, "+")
	aCore, aPre, aHasPre := strings.Cut(a, "-")
	bCore, bPre, bHasPre := strings.Cut(b, "-")

	if c := compareSemverCore(aCore, bCore); c != 0 {
		return c
	}

	switch {
	case aHasPre && !bHasPre:
		return -1
	case !aHasPre && bHasPre:
		return 1
	case !aHasPre && !bHasPre:
		return 0
	default:
		return compareSemverPre(aPre, bPre)
	}
}

func compareSemverCore(aCore, bCore string) int {
	aNums := strings.Split(aCore, ".")
	bNums := strings.Split(bCore, ".")
	for i := 0; i < max(len(aNums), len(bNums)); i++ {
		var an, bn int
		if i < len(aNums) {
			an, _ = strconv.Atoi(aNums[i])
		}
		if i < len(bNums) {
			bn, _ = strconv.Atoi(bNums[i])
		}
		if an < bn {
			return -1
		}
		if an > bn {
			return 1
		}
	}
	return 0
}

func compareSemverPre(aPre, bPre string) int {
	aIDs := strings.Split(aPre, ".")
	bIDs := strings.Split(bPre, ".")
	for i := 0; i < min(len(aIDs), len(bIDs)); i++ {
		if c := compareSemverPreID(aIDs[i], bIDs[i]); c != 0 {
			return c
		}
	}
	switch {
	case len(aIDs) < len(bIDs):
		return -1
	case len(aIDs) > len(bIDs):
		return 1
	default:
		return 0
	}
}

func compareSemverPreID(aID, bID string) int {
	an, aErr := strconv.Atoi(aID)
	bn, bErr := strconv.Atoi(bID)
	switch {
	case aErr == nil && bErr == nil:
		switch {
		case an < bn:
			return -1
		case an > bn:
			return 1
		default:
			return 0
		}
	case aErr == nil:
		return -1 // numeric identifiers rank below alphanumeric ones
	case bErr == nil:
		return 1
	default:
		return strings.Compare(aID, bID)
	}
}

type githubReleaseAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

type githubRelease struct {
	TagName     string               `json:"tag_name"`
	Draft       bool                 `json:"draft"`
	Prerelease  bool                 `json:"prerelease"`
	Body        string               `json:"body"`
	PublishedAt string               `json:"published_at"`
	HTMLURL     string               `json:"html_url"`
	Assets      []githubReleaseAsset `json:"assets"`
}

// loadReleases возвращает релизы через тестовый шов (если задан) или через
// utils.DefaultGitHubCache с учётом force.
func loadReleases(force bool) ([]githubRelease, error) {
	if releasesFetcher != nil {
		return releasesFetcher()
	}
	return fetchReleasesWithForce(force)
}

// fetchUpdateTarget — релиз, который ставит performUpdate: want из релизов
// канала или, при пустом want, новейший релиз канала. Нет want среди релизов
// канала — ошибка: установка не подменяет выбранную версию другой.
func fetchUpdateTarget(channel, want string) (*UpdateInfo, error) {
	releases, err := loadReleases(false)
	if err != nil {
		return nil, err
	}
	var info *UpdateInfo
	if want == "" {
		info, err = pickLatestRelease(releases, channel)
		if err != nil {
			return nil, err
		}
	} else {
		for _, rel := range releases {
			if rel.Draft || rel.TagName == "" {
				continue
			}
			if rel.Prerelease && channel != "beta" {
				continue
			}
			relVer := strings.TrimPrefix(rel.TagName, "v")
			if relVer == want {
				info = &UpdateInfo{
					LatestVersion: relVer,
					Prerelease:    rel.Prerelease,
					PublishedAt:   rel.PublishedAt,
				}
				break
			}
		}
		if info == nil {
			return nil, fmt.Errorf("release v%s not found for channel %s", want, channel)
		}
	}
	if !isValidPanelSemver(info.LatestVersion) {
		return nil, fmt.Errorf("invalid release version %q", info.LatestVersion)
	}
	binaryName := fmt.Sprintf("xcp_v%s_%s", info.LatestVersion, releaseArch())
	info.DownloadSize, info.PlainSize, info.ExpectedSHA256 = releaseAssetMeta(releases, info.LatestVersion, binaryName)
	return info, nil
}

// fetchReleasesWithForce запрашивает последние 50 релизов через общий
// utils.DefaultGitHubCache; если среди них нет ни одного стабильного не-чернового
// релиза (например, при >= 30 пре-релизах вехи), догружает /releases/latest.
func fetchReleasesWithForce(force bool) ([]githubRelease, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := utils.SafeHTTPSClient(15 * time.Second)
	data, _, err := utils.DefaultGitHubCache.Get(ctx, client, githubAPIReleases+"?per_page=50", force, 16<<20)
	if err != nil {
		return nil, err
	}
	var releases []githubRelease
	if err := json.Unmarshal(data, &releases); err != nil {
		return nil, err
	}
	hasStable := false
	for _, rel := range releases {
		if !rel.Draft && !rel.Prerelease && rel.TagName != "" {
			hasStable = true
			break
		}
	}
	if !hasStable {
		if latestData, _, latestErr := utils.DefaultGitHubCache.Get(ctx, client, githubAPIReleases+"/latest", force, 4<<20); latestErr == nil {
			var latest githubRelease
			if err := json.Unmarshal(latestData, &latest); err == nil && !latest.Draft && !latest.Prerelease && latest.TagName != "" {
				releases = append(releases, latest)
			}
		}
	}
	return releases, nil
}

// releaseArch — суффикс архитектуры в именах ассетов релиза.
func releaseArch() string {
	if runtime.GOARCH == "mipsle" || runtime.GOARCH == "mipsel" {
		return "mipsle"
	}
	return runtime.GOARCH
}

// parseSHA256Digest разбирает поле assets[].digest GitHub формата "sha256:<64hex>".
func parseSHA256Digest(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	const prefix = "sha256:"
	if !strings.HasPrefix(strings.ToLower(raw), prefix) {
		return "", false
	}
	hexPart := strings.ToLower(raw[len(prefix):])
	if len(hexPart) != sha256.Size*2 {
		return "", false
	}
	if _, err := hex.DecodeString(hexPart); err != nil {
		return "", false
	}
	return hexPart, true
}

// releaseAssetMeta возвращает размер скачиваемого файла (.gz или фолбэк plain),
// размер несжатого бинарника и SHA-256 несжатого ассета binaryName (не .gz,
// поскольку downloadBinary распаковывает .gz на лету в tempFile).
func releaseAssetMeta(releases []githubRelease, version, binaryName string) (downloadSize, plainSize int64, expectedSHA256 string) {
	for _, rel := range releases {
		if rel.Draft || strings.TrimPrefix(rel.TagName, "v") != version {
			continue
		}
		var gzSize int64
		for _, a := range rel.Assets {
			switch a.Name {
			case binaryName + ".gz":
				gzSize = a.Size
			case binaryName:
				plainSize = a.Size
				if digest, ok := parseSHA256Digest(a.Digest); ok {
					expectedSHA256 = digest
				}
			}
		}
		downloadSize = gzSize
		if downloadSize == 0 {
			downloadSize = plainSize
		}
		return downloadSize, plainSize, expectedSHA256
	}
	return 0, 0, ""
}

// releaseNoteForVersion возвращает заметку целевого релиза version канала (для
// показа состава выпуска при ручной смене ветки).
func releaseNoteForVersion(releases []githubRelease, channel, version string) []ReleaseNote {
	for _, rel := range releases {
		if rel.Draft || rel.TagName == "" {
			continue
		}
		if rel.Prerelease && channel != "beta" {
			continue
		}
		v := strings.TrimPrefix(rel.TagName, "v")
		if v == version {
			return []ReleaseNote{{
				Version:     v,
				Prerelease:  rel.Prerelease,
				PublishedAt: rel.PublishedAt,
				URL:         rel.HTMLURL,
				Body:        rel.Body,
			}}
		}
	}
	return nil
}

// releaseNotesBetween — релизы канала новее current и не новее latest, от новых к старым.
func releaseNotesBetween(releases []githubRelease, channel, current, latest string) []ReleaseNote {
	const maxNotes = 15
	var notes []ReleaseNote
	for _, rel := range releases {
		if rel.Draft || rel.TagName == "" {
			continue
		}
		if rel.Prerelease && channel != "beta" {
			continue
		}
		v := strings.TrimPrefix(rel.TagName, "v")
		if compareSemver(v, current) <= 0 || compareSemver(v, latest) > 0 {
			continue
		}
		notes = append(notes, ReleaseNote{
			Version:     v,
			Prerelease:  rel.Prerelease,
			PublishedAt: rel.PublishedAt,
			URL:         rel.HTMLURL,
			Body:        rel.Body,
		})
	}
	sort.SliceStable(notes, func(i, j int) bool {
		return compareSemver(notes[i].Version, notes[j].Version) > 0
	})
	if len(notes) > maxNotes {
		notes = notes[:maxNotes]
	}
	return notes
}

// releaseMarkerRe — первая строка тела релиза с блоком xcp-release; формат
// пишет .github/scripts/auto_release.sh (шапка и запись блока в finalize).
var releaseMarkerRe = regexp.MustCompile(`^<!-- xcp-release: (\{.*\}) -->$`)

// releaseMarker — разобранный блок xcp-release.
type releaseMarker struct {
	Urgent bool
	Hold   bool
}

// parseReleaseMarker читает блок xcp-release только из первой строки тела.
// Нет блока — found=false. Блок есть, но не разобрался (не JSON, значения не
// булевы, нет ключа) — found=true, bad=true и нулевой результат. Лишние ключи
// игнорируются.
func parseReleaseMarker(body string) (m releaseMarker, found, bad bool) {
	first, _, _ := strings.Cut(body, "\n")
	first = strings.TrimSuffix(first, "\r")
	match := releaseMarkerRe.FindStringSubmatch(first)
	if match == nil {
		return releaseMarker{}, false, false
	}
	var raw struct {
		Urgent *bool `json:"urgent"`
		Hold   *bool `json:"hold"`
	}
	if err := json.Unmarshal([]byte(match[1]), &raw); err != nil || raw.Urgent == nil || raw.Hold == nil {
		return releaseMarker{}, true, true
	}
	return releaseMarker{Urgent: *raw.Urgent, Hold: *raw.Hold}, true, false
}

// warnOnce пишет предупреждение один раз на значение: повтор того же значения
// подряд не заливает журнал.
type warnOnce struct {
	mu   sync.Mutex
	last string
}

func (w *warnOnce) first(v string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.last == v {
		return false
	}
	w.last = v
	return true
}

var (
	badMarkerWarn     warnOnce
	unknownChannelLog warnOnce
)

// hasRegressionLine проверяет, содержит ли описание релиза пометку стенда о
// регрессии (REGRESSION_LINE), запрещающую фоновую автоустановку этой версии.
func hasRegressionLine(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), releaseRegressionPrefix) {
			return true
		}
	}
	return false
}

// pickLatestRelease выбирает самый новый по semver релиз канала: GitHub сортирует
// релизы по дате публикации, и пересобранный pre-release оказывается выше более
// нового stable. Канал beta включает stable, иначе после релиза, когда пре-релизы
// закончились, beta остаётся без версий.
func pickLatestRelease(releases []githubRelease, channel string) (*UpdateInfo, error) {
	var best *githubRelease
	for i := range releases {
		rel := &releases[i]
		if rel.Draft || rel.TagName == "" {
			continue
		}
		if rel.Prerelease && channel != "beta" {
			continue
		}
		if best == nil || compareSemver(strings.TrimPrefix(rel.TagName, "v"), strings.TrimPrefix(best.TagName, "v")) > 0 {
			best = rel
		}
	}

	if best == nil {
		return nil, fmt.Errorf("no release found for channel %s", channel)
	}
	marker, _, bad := parseReleaseMarker(best.Body)
	if bad && badMarkerWarn.first(best.TagName) {
		log.Printf("Update: release %s: unreadable xcp-release block, using urgent=false hold=false", best.TagName)
	}
	return &UpdateInfo{
		LatestVersion: strings.TrimPrefix(best.TagName, "v"),
		Changelog:     best.Body,
		Prerelease:    best.Prerelease,
		PublishedAt:   best.PublishedAt,
		Urgent:        marker.Urgent,
		Hold:          marker.Hold,
	}, nil
}

// channelReleasesAbove — релизы канала новее current с фактами для выбора
// кандидата автоустановки (published_at и urgent из блока xcp-release).
// Черновики, релизы с индивидуальным hold:true и пометкой о регрессии стенда
// исключаются из кандидатов автоустановки.
func channelReleasesAbove(releases []githubRelease, channel, current string) []autoRelease {
	var out []autoRelease
	for _, rel := range releases {
		if rel.Draft || rel.TagName == "" {
			continue
		}
		if rel.Prerelease && channel != "beta" {
			continue
		}
		v := strings.TrimPrefix(rel.TagName, "v")
		if !updateAvailable(v, current) {
			continue
		}
		marker, _, _ := parseReleaseMarker(rel.Body)
		if marker.Hold || hasRegressionLine(rel.Body) {
			continue
		}
		out = append(out, autoRelease{Version: v, PublishedAt: rel.PublishedAt, Urgent: marker.Urgent})
	}
	return out
}

// updateAvailable решает, предлагать ли обновление. Порядок alpha < beta < stable
// даёт SemVer, понижение версии не предлагается.
func updateAvailable(latest, current string) bool {
	if latest == "" {
		return false
	}
	return compareSemver(latest, current) > 0
}

// isAlphaBuild сообщает, что v — сборка разработки scripts/version.sh вида
// X.Y.Z-alpha.N+g<sha>[.dirty]: такая сборка автоматически не обновляется.
func isAlphaBuild(v string) bool {
	v, _, _ = strings.Cut(v, "+")
	_, pre, ok := strings.Cut(v, "-")
	return ok && (pre == "alpha" || strings.HasPrefix(pre, "alpha."))
}

// normalizeChannel приводит сохранённый канал к допустимому: stable и beta как
// есть, пустое — stable, любое другое (старое значение конфига) — stable с одной
// записью в журнал на значение.
func normalizeChannel(ch string) string {
	switch ch {
	case "stable", "beta":
		return ch
	case "":
		return "stable"
	}
	if unknownChannelLog.first(ch) {
		log.Printf("Update: unknown update channel %q in config, using stable", ch)
	}
	return "stable"
}

// maxBinarySize ограничивает распакованный бинарник: повреждённый или подменённый
// .gz не должен заполнить диск роутера до проверки SHA-256.
var maxBinarySize int64 = 128 << 20 // переменная: тест подменяет лимит

var errDownloadNotFound = errors.New("not found")

// downloadBinary скачивает сжатый ассет url+".gz" и распаковывает его в destPath.
// Релизы, опубликованные до появления .gz, отдают только несжатый бинарник.
func downloadBinary(url, destPath string, progress progressFunc) error {
	return downloadBinaryWithClient(utils.SafeHTTPSClient(300*time.Second), url, destPath, progress)
}

func downloadBinaryWithClient(client *http.Client, url, destPath string, progress progressFunc) error {
	err := downloadTo(client, url+".gz", destPath, true, progress)
	if errors.Is(err, errDownloadNotFound) {
		log.Printf("Update: %s.gz not found, downloading uncompressed binary", utils.SanitizeLogInput(url))
		err = downloadTo(client, url, destPath, false, progress)
	}
	return err
}

// progressFunc получает число скачанных байт (сжатых, если это .gz) и общий
// размер из Content-Length (0 — неизвестен).
type progressFunc func(done, total int64)

// progressReader сообщает о прогрессе не чаще, чем раз в progressStep байт.
type progressReader struct {
	r        io.Reader
	done     int64
	reported int64
	total    int64
	fn       progressFunc
}

const progressStep = 256 << 10

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if p.done-p.reported >= progressStep || (err == io.EOF && p.done != p.reported) {
		p.reported = p.done
		p.fn(p.done, p.total)
	}
	return n, err
}

// reportDownloadProgress переводит байты в этап «скачивание» (30–55%).
func reportDownloadProgress(done, total int64) {
	st := getUpdateState()
	st.Status = "downloading"
	st.Downloaded = done
	st.Total = total
	st.Progress = 30
	if total > 0 {
		st.Progress = 30 + int(25*done/total)
	}
	setUpdateState(st)
}

func downloadTo(client *http.Client, url, destPath string, gzipped bool, progress progressFunc) error {
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return errDownloadNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed: %s", resp.Status)
	}

	// Ограничиваем и сжатый сетевой поток до gzip.NewReader (защита от OOM на
	// неограниченных заголовках gzip и бесконечных multistream-секциях).
	var body io.Reader = io.LimitReader(resp.Body, maxBinarySize+(64<<10))
	if progress != nil {
		body = &progressReader{r: body, total: max(resp.ContentLength, 0), fn: progress}
	}
	if gzipped {
		zr, err := gzip.NewReader(body)
		if err != nil {
			return fmt.Errorf("gzip: %w", err)
		}
		zr.Multistream(false)
		defer zr.Close()
		body = zr
	}

	return writeLimitedStreamAtomic(body, destPath, maxBinarySize)
}

func writeLimitedStreamAtomic(r io.Reader, destPath string, limit int64) error {
	out, err := os.CreateTemp(filepath.Dir(destPath), "atomic-xcp-dl-*")
	if err != nil {
		return err
	}
	tmpPath := out.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()

	n, copyErr := io.Copy(out, io.LimitReader(r, limit+1))
	if copyErr == nil && n > limit {
		copyErr = fmt.Errorf("binary exceeds %d MB", limit>>20)
	}
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		return err
	}
	keep = true
	return nil
}

func copyFileAtomic(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.CreateTemp(filepath.Dir(dst), "atomic-xcp-copy-*")
	if err != nil {
		return err
	}
	tmpPath := out.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpPath, perm); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	keep = true
	return nil
}

func satAdd64(a, b uint64) uint64 {
	sum, carry := bits.Add64(a, b, 0)
	if carry != 0 {
		return math.MaxUint64
	}
	return sum
}

func satMul64(a, b uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	if hi != 0 {
		return math.MaxUint64
	}
	return lo
}

func bytesToMiBCeil(b uint64) uint64 {
	const mib = uint64(1 << 20)
	q := b / mib
	if b%mib != 0 {
		return satAdd64(q, 1)
	}
	return q
}

func sameFilesystem(dirA, dirB string, stA, stB syscall.Statfs_t) bool {
	if fiA, errA := os.Stat(dirA); errA == nil {
		if fiB, errB := os.Stat(dirB); errB == nil {
			if sysA, okA := fiA.Sys().(*syscall.Stat_t); okA {
				if sysB, okB := fiB.Sys().(*syscall.Stat_t); okB {
					return sysA.Dev == sysB.Dev
				}
			}
		}
	}
	return stA.Fsid != (syscall.Fsid{}) && stA.Fsid == stB.Fsid
}

func estimateNewBinaryBytes(plainSize, downloadSize int64) (uint64, error) {
	if plainSize > maxBinarySize || downloadSize > maxBinarySize {
		return 0, fmt.Errorf("release asset exceeds %d MiB limit", maxBinarySize>>20)
	}
	if plainSize > 0 {
		return uint64(plainSize), nil
	}
	var est uint64
	if downloadSize > 0 {
		est = satMul64(uint64(downloadSize), 3)
	}
	if est < minEstimatedBinarySize {
		est = minEstimatedBinarySize
	}
	return est, nil
}

// checkUpdateDiskSpace проверяет наличие свободного места под новый бинарник
// и резервную копию с запасом безопасности до старта скачивания. При совпадении
// файловых систем требования binDir и backupDir суммируются.
func checkUpdateDiskSpace(binDir, backupDir string, plainSize, downloadSize, curBinSize int64) error {
	needNew, err := estimateNewBinaryBytes(plainSize, downloadSize)
	if err != nil {
		return err
	}
	var needBak uint64
	if curBinSize > 0 {
		needBak = uint64(curBinSize)
	}

	var stBin, stBak syscall.Statfs_t
	if err := syscall.Statfs(binDir, &stBin); err != nil {
		return fmt.Errorf("statfs %s: %w", binDir, err)
	}
	if err := syscall.Statfs(backupDir, &stBak); err != nil {
		return fmt.Errorf("statfs %s: %w", backupDir, err)
	}
	if stBin.Bsize <= 0 || stBak.Bsize <= 0 {
		return nil
	}
	availBin := satMul64(uint64(stBin.Bavail), uint64(stBin.Bsize))
	availBak := satMul64(uint64(stBak.Bavail), uint64(stBak.Bsize))

	if sameFilesystem(binDir, backupDir, stBin, stBak) {
		need := satAdd64(satAdd64(needNew, needBak), updateDiskSafetyReserve)
		if availBin < need {
			return fmt.Errorf("insufficient space on %s: available %d MiB, required %d MiB",
				binDir, availBin>>20, bytesToMiBCeil(need))
		}
		return nil
	}
	if need := satAdd64(needNew, updateDiskSafetyReserve); availBin < need {
		return fmt.Errorf("insufficient space on %s: available %d MiB, required %d MiB",
			binDir, availBin>>20, bytesToMiBCeil(need))
	}
	if need := satAdd64(needBak, updateDiskSafetyReserve); availBak < need {
		return fmt.Errorf("insufficient space on %s: available %d MiB, required %d MiB",
			backupDir, availBak>>20, bytesToMiBCeil(need))
	}
	return nil
}

// verifyDownloadedChecksum проверяет SHA-256 скачанного бинарника: приоритетно
// через тестовый шов (если задан), затем по expectedSHA256 из assets[].digest
// несжатого ассета (0 сетевых запросов), иначе по файлу .sha256 релиза.
func verifyDownloadedChecksum(filePath, binaryName, expectedSHA256, checksumURL string) error {
	if verifyChecksumFn != nil {
		return verifyChecksumFn(filePath, binaryName, checksumURL)
	}
	if expectedSHA256 != "" {
		return verifyFileSHA256(filePath, binaryName, expectedSHA256)
	}
	return verifyFileChecksum(filePath, binaryName, checksumURL)
}

// verifyFileSHA256 вычисляет SHA-256 файла filePath и сверяет с expectedHash
// в постоянном времени (subtle.ConstantTimeCompare).
func verifyFileSHA256(filePath, binaryName, expectedHash string) error {
	expectedHash = strings.ToLower(strings.TrimSpace(expectedHash))
	if len(expectedHash) != sha256.Size*2 {
		return fmt.Errorf("invalid expected checksum for %s", binaryName)
	}
	if _, err := hex.DecodeString(expectedHash); err != nil {
		return fmt.Errorf("invalid expected checksum for %s: %w", binaryName, err)
	}

	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("open binary for checksum: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("compute sha256: %w", err)
	}
	actualHash := hex.EncodeToString(h.Sum(nil))

	if subtle.ConstantTimeCompare([]byte(actualHash), []byte(expectedHash)) != 1 {
		return fmt.Errorf("SHA-256 mismatch: expected %s, got %s", expectedHash, actualHash)
	}

	log.Printf("Update: SHA-256 checksum verified OK for %s", utils.SanitizeLogInput(binaryName))
	return nil
}

// verifyFileChecksum downloads the sha256sum-format checksum file of the release
// asset (xcp_vX.Y.Z_arch.sha256) and verifies filePath against the entry for
// binaryName. Любая невозможность проверить (сеть, HTTP-ошибка, нет записи)
// — ошибка: неподтверждённый бинарник не устанавливается.
func verifyFileChecksum(filePath, binaryName, checksumURL string) error {
	return verifyFileChecksumWithClient(filePath, binaryName, checksumURL, utils.SafeHTTPSClient(30*time.Second))
}

// verifyFileChecksumWithClient is the testable variant that accepts an explicit *http.Client.
func verifyFileChecksumWithClient(filePath, binaryName, checksumURL string, client *http.Client) error {
	resp, err := client.Get(checksumURL)
	if err != nil {
		return fmt.Errorf("download checksum: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download checksum: HTTP %d", resp.StatusCode)
	}

	// Parse "sha256sum  filename" lines
	expectedHash := ""
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 64<<10))
	for scanner.Scan() {
		parts := strings.Fields(scanner.Text())
		if len(parts) < 2 {
			continue
		}
		name := strings.TrimPrefix(parts[1], "*") // sha256sum -b помечает имя звёздочкой
		if name == binaryName || strings.HasSuffix(name, "/"+binaryName) {
			expectedHash = strings.ToLower(parts[0])
			break
		}
	}

	if len(expectedHash) != sha256.Size*2 {
		return fmt.Errorf("no checksum for %s", binaryName)
	}

	return verifyFileSHA256(filePath, binaryName, expectedHash)
}

// pruneBackupsDir сохраняет keep новейших резервных копий (по CreatedAt, только
// файлы подходящие под backupNameRe) и удаляет более старые.
func pruneBackupsDir(dir string, keep int) error {
	if keep < 0 {
		keep = 0
	}
	backups, err := listBackups(dir)
	if err != nil {
		return err
	}
	if len(backups) <= keep {
		return nil
	}
	for _, b := range backups[keep:] {
		p := filepath.Join(dir, b.Name)
		if err := os.Remove(p); err != nil {
			log.Printf("Update: failed to remove old backup %s: %v", p, err)
		}
	}
	return nil
}
