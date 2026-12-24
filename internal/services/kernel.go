package services

import (
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

var procDir = "/proc"

// kernelPathRegex — допустимые символы пути ядра: буквы и цифры любого алфавита
// (имена временных каталогов бывают не ASCII), «_», «-», «.», «/», «+».
var kernelPathRegex = regexp.MustCompile(`^[\p{L}\p{N}_\-./+]+$`)

// allowedKernelRoots are the only directories where kernel binaries and backups may live.
var allowedKernelRoots = []string{
	"/opt/sbin/",
	"/opt/bin/",
	"/opt/etc/",
	os.TempDir() + "/",
}

// xrayProbePaths and mihomoProbePaths list directories to search for each kernel binary.
// These are package-level variables so tests can override them.
var xrayProbePaths = []string{
	"/opt/sbin/xray",
	"/opt/bin/xray",
	"/opt/xray/xray",
	"/usr/sbin/xray",
	"/usr/local/bin/xray",
	"/usr/bin/xray",
}

var mihomoProbePaths = []string{
	"/opt/sbin/mihomo",
	"/opt/bin/mihomo",
	"/opt/mihomo/mihomo",
	"/usr/sbin/mihomo",
	"/usr/local/bin/mihomo",
	"/usr/bin/mihomo",
}

// findKernelBinary searches known paths for the kernel binary named `name`.
// Returns the first found path, or "" if not found anywhere.
func findKernelBinary(name string) string {
	var paths []string
	switch name {
	case "xray":
		paths = xrayProbePaths
	case "mihomo":
		paths = mihomoProbePaths
	default:
		paths = []string{
			"/opt/sbin/" + name,
			"/opt/bin/" + name,
			"/usr/sbin/" + name,
			"/usr/local/bin/" + name,
			"/usr/bin/" + name,
		}
	}

	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}

	// Fallback: use PATH lookup
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

// sanitizeKernelPath возвращает очищенный путь, лежащий внутри allowedKernelRoots.
// Файловые операции должны использовать именно возвращённое значение, а не исходное:
// иначе проверка не видна анализаторам потока данных и не считается защитой.
func sanitizeKernelPath(path string) (string, error) {
	if path == "" {
		return "", errors.New("empty path")
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("path must be absolute")
	}
	// Reject raw paths containing ".." components to prevent traversal regardless of Clean result.
	for _, part := range strings.Split(path, "/") {
		if part == ".." {
			return "", errors.New("path traversal detected")
		}
	}
	clean := filepath.Clean(path)
	// Ensure the cleaned path actually starts with one of the allowed roots
	for _, root := range allowedKernelRoots {
		if strings.HasPrefix(clean+"/", root) || strings.HasPrefix(clean, root) {
			return clean, nil
		}
	}
	return "", errors.New("path is outside allowed directories")
}

// canonicalKernelName сводит имя ядра из запроса к литералу: дальше в путях
// используется только константа, а не пришедшая извне строка.
func canonicalKernelName(name string) (string, error) {
	switch name {
	case "xray":
		return "xray", nil
	case "mihomo":
		return "mihomo", nil
	default:
		return "", fmt.Errorf("invalid kernel name: %s", name)
	}
}

// versionCache holds the detected version string and its expiry time.
// Access must be protected by the KernelService mutex (or the caller's lock).
type versionCache struct {
	mu      sync.Mutex
	value   string
	expires time.Time
}

var semverRegexp = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:-([^+]+))?(?:\+(.+))?$`)

func isValidSemver(v string) bool {
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	return semverRegexp.MatchString(v)
}

func comparePrerelease(pre1, pre2 string) int {
	parts1 := strings.Split(pre1, ".")
	parts2 := strings.Split(pre2, ".")

	isNumeric := func(s string) bool {
		if s == "" {
			return false
		}
		for _, r := range s {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}

	minLen := len(parts1)
	if len(parts2) < minLen {
		minLen = len(parts2)
	}

	for i := 0; i < minLen; i++ {
		p1 := parts1[i]
		p2 := parts2[i]

		if p1 == p2 {
			continue
		}

		num1 := isNumeric(p1)
		num2 := isNumeric(p2)

		if num1 && num2 {
			val1, _ := strconv.Atoi(p1)
			val2, _ := strconv.Atoi(p2)
			if val1 != val2 {
				if val1 > val2 {
					return 1
				}
				return -1
			}
		} else if num1 {
			return -1
		} else if num2 {
			return 1
		} else {
			res := strings.Compare(p1, p2)
			if res != 0 {
				return res
			}
		}
	}

	if len(parts1) > len(parts2) {
		return 1
	} else if len(parts1) < len(parts2) {
		return -1
	}
	return 0
}

func compareSemver(v1, v2 string) int {
	v1 = strings.TrimPrefix(strings.TrimPrefix(v1, "v"), "V")
	v2 = strings.TrimPrefix(strings.TrimPrefix(v2, "v"), "V")

	m1 := semverRegexp.FindStringSubmatch(v1)
	m2 := semverRegexp.FindStringSubmatch(v2)

	if m1 == nil && m2 == nil {
		return 0
	}
	if m1 == nil {
		return -1
	}
	if m2 == nil {
		return 1
	}

	// Compare major
	major1, _ := strconv.Atoi(m1[1])
	major2, _ := strconv.Atoi(m2[1])
	if major1 != major2 {
		if major1 > major2 {
			return 1
		}
		return -1
	}

	// Compare minor
	minor1, _ := strconv.Atoi(m1[2])
	minor2, _ := strconv.Atoi(m2[2])
	if minor1 != minor2 {
		if minor1 > minor2 {
			return 1
		}
		return -1
	}

	// Compare patch
	patch1, _ := strconv.Atoi(m1[3])
	patch2, _ := strconv.Atoi(m2[3])
	if patch1 != patch2 {
		if patch1 > patch2 {
			return 1
		}
		return -1
	}

	// Compare prerelease
	pre1 := m1[4]
	pre2 := m2[4]

	if pre1 != "" && pre2 == "" {
		return -1
	}
	if pre1 == "" && pre2 != "" {
		return 1
	}
	if pre1 != "" && pre2 != "" {
		return comparePrerelease(pre1, pre2)
	}

	return 0
}

// KernelInfo holds info about an installed kernel
type KernelInfo struct {
	Name           string `json:"name"`
	DisplayName    string `json:"display_name"`
	BinaryPath     string `json:"binary_path"`
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	// LatestTag — тег релиза с LatestVersion. У плавающих pre-release (mihomo
	// Prerelease-Alpha) он не совпадает с "v"+версия
	LatestTag string `json:"latest_tag,omitempty"`
	HasUpdate bool   `json:"has_update"`
	// AheadOfLatest — установленная сборка новее последнего stable-релиза
	// (например, pre-release на канале «Стабильный»): обновлений нет, но и
	// «актуально» это не значит.
	AheadOfLatest bool   `json:"ahead_of_latest"`
	HasBackup     bool   `json:"has_backup"`
	Channel       string `json:"channel"` // stable, preview
	Repo          string `json:"repo"`
	Status        string `json:"status"`         // idle, checking, downloading, installing, done, failed
	ProcessStatus string `json:"process_status"` // running, stopped, not_installed, not_accessible, unknown
	Message       string `json:"message"`
	PID           int    `json:"pid,omitempty"`
	Uptime        string `json:"uptime,omitempty"`
	APIAddr       string `json:"api_addr,omitempty"`

	// Stage — этап установки внутри status downloading/installing: starting,
	// downloading, extracting, replacing. Коды, а не текст: подписи переводит фронтенд.
	Stage string `json:"stage,omitempty"`
	// ResultKind и ResultVersion — итог последней операции (установка, откат,
	// загрузка файла): installed, updated, reinstalled, rolled_back, uploaded и
	// версия, которая теперь стоит. Message остаётся английским для логов.
	ResultKind    string `json:"result_kind,omitempty"`
	ResultVersion string `json:"result_version,omitempty"`
	// ErrorKind — код вида ошибки установки при status failed (D-10): по нему
	// фронтенд подбирает перевод. Пусто вне failed и для сбоев без своего кода
	// (скачивание, распаковка, замена) — их показывает текст Message.
	ErrorKind string `json:"error_kind,omitempty"`
	// NoteKind — код информационной заметки проверки канала (например,
	// no_prerelease_yet на канале preview при отсутствии актуального пре-релиза).
	// Фронтенд переводит его без сырого английского текста в Message.
	NoteKind string `json:"note_kind,omitempty"`
	// BackupVersion — версия последнего бэкапа («Откатить на vX»). Читается из
	// имени файла в .backup, без запуска бинарников; пусто, если версия в имени
	// не закодирована.
	BackupVersion string `json:"backup_version,omitempty"`
	// CompatWarning — предупреждение о совместимости архитектуры/ядра ОС
	// (например, MIPSLE на Linux 4.9).
	CompatWarning string `json:"compat_warning,omitempty"`

	// binaryPathCachedAt records when BinaryPath was last resolved via auto-detection.
	// Access must be protected by the KernelService mutex.
	binaryPathCachedAt time.Time

	// latestCheckedAt — когда последний раз запускалась проверка релиза (ручная
	// или автоматическая из списка ядер). Не сериализуется; доступ под s.mu.
	latestCheckedAt time.Time

	// cachedReleaseTag и cachedReleaseAssets — ассеты последнего проверенного
	// релиза (для сверки SHA-256 при установке). Не сериализуется; доступ под s.mu.
	cachedReleaseTag    string
	cachedReleaseAssets []githubKernelAsset

	// verCache caches the result of detectVersion for 60 seconds to avoid
	// repeatedly spawning a subprocess on every status poll.
	// Must be a pointer so that copying KernelInfo does not copy the embedded mutex.
	verCache *versionCache
}

func isShortLivedOrHelperProcess(pidStr string) bool {
	cmdlinePath := filepath.Join(procDir, pidStr, "cmdline")
	data, err := os.ReadFile(cmdlinePath)
	if err != nil {
		return true
	}
	args := strings.Split(string(data), "\x00")
	blacklist := map[string]bool{
		"version":   true,
		"-v":        true,
		"-t":        true,
		"-test":     true,
		"--version": true,
		"-version":  true,
		"-h":        true,
		"--help":    true,
		// Разовая конвертация MRS, которую панель сама запускает (route_matcher):
		// не ядро и не должна давать ложный конфликт.
		"convert-ruleset": true,
	}
	for _, arg := range args {
		if blacklist[strings.TrimSpace(arg)] {
			return true
		}
	}
	return false
}

func kernelProcessStatusDetailed(binaryPath string) (status string, pid int, uptime string) {
	if _, err := os.Stat(binaryPath); os.IsNotExist(err) {
		return "not_installed", 0, ""
	}

	// Check if the binary is accessible (readable/executable)
	f, err := os.Open(binaryPath)
	if err != nil {
		return "not_accessible", 0, ""
	}
	f.Close()

	base := filepath.Base(binaryPath)

	// Method 1: procDir/*/exe readlink (no external tools required)
	matches, _ := filepath.Glob(filepath.Join(procDir, "*/exe"))
	for _, link := range matches {
		target, err := os.Readlink(link)
		if err == nil {
			target = strings.TrimSuffix(target, " (deleted)")
			if filepath.Base(target) == base {
				pidStr := filepath.Base(filepath.Dir(link))
				if isShortLivedOrHelperProcess(pidStr) {
					continue
				}
				if p, err := strconv.Atoi(pidStr); err == nil {
					uptimeStr := getProcUptime(pidStr)
					return "running", p, uptimeStr
				}
				return "running", 0, ""
			}
		}
	}

	// Method 2: pidof fallback when procDir gives no entries
	if len(matches) == 0 {
		out, err := exec.Command("pidof", base).Output()
		if err == nil {
			pids := strings.Fields(strings.TrimSpace(string(out)))
			for _, pidStr := range pids {
				if !isShortLivedOrHelperProcess(pidStr) {
					if p, err := strconv.Atoi(pidStr); err == nil {
						uptimeStr := getProcUptime(pidStr)
						return "running", p, uptimeStr
					}
				}
			}
		}
	}

	return "stopped", 0, ""
}

// clockTicksPerSecond is USER_HZ, 100 on every Linux architecture routers use.
const clockTicksPerSecond = 100

// getProcUptime returns how long a process has been running. The mtime of
// /proc/<pid> is when procfs instantiated the entry, not when the process
// started, so the start time is taken from /proc/<pid>/stat (field 22,
// clock ticks since boot) and compared with /proc/uptime.
func getProcUptime(pidStr string) string {
	d, ok := procAge(pidStr)
	if !ok {
		return ""
	}
	return formatUptimeRu(d)
}

func procAge(pidStr string) (time.Duration, bool) {
	stat, err := os.ReadFile(filepath.Join(procDir, pidStr, "stat"))
	if err != nil {
		return 0, false
	}
	// comm (field 2) may contain spaces and parentheses: fields after the
	// last ')' start at field 3.
	rest := string(stat)
	if i := strings.LastIndexByte(rest, ')'); i >= 0 {
		rest = rest[i+1:]
	}
	fields := strings.Fields(rest)
	const startTimeIdx = 22 - 3
	if len(fields) <= startTimeIdx {
		return 0, false
	}
	startTicks, err := strconv.ParseFloat(fields[startTimeIdx], 64)
	if err != nil {
		return 0, false
	}
	up, err := os.ReadFile(filepath.Join(procDir, "uptime"))
	if err != nil {
		return 0, false
	}
	upFields := strings.Fields(string(up))
	if len(upFields) == 0 {
		return 0, false
	}
	sysUp, err := strconv.ParseFloat(upFields[0], 64)
	if err != nil {
		return 0, false
	}
	age := sysUp - startTicks/clockTicksPerSecond
	if age < 0 {
		age = 0
	}
	return time.Duration(age * float64(time.Second)), true
}

func formatUptimeRu(d time.Duration) string {
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	minutes := int(d.Minutes()) % 60

	if days > 0 {
		return fmt.Sprintf("%dд %dч %dм", days, hours, minutes)
	}
	if hours > 0 {
		return fmt.Sprintf("%dч %dм", hours, minutes)
	}
	return fmt.Sprintf("%dм", minutes)
}

// Этапы установки ядра (KernelInfo.Stage).
const (
	KernelStageStarting    = "starting"
	KernelStageDownloading = "downloading"
	KernelStageExtracting  = "extracting"
	KernelStageReplacing   = "replacing"
)

// Итоги операций над ядром (KernelInfo.ResultKind).
const (
	KernelResultInstalled   = "installed"
	KernelResultUpdated     = "updated"
	KernelResultReinstalled = "reinstalled"
	KernelResultRolledBack  = "rolled_back"
	KernelResultUploaded    = "uploaded"
)

// Виды ошибки установки (KernelInfo.ErrorKind, D-10).
const (
	// KernelErrorReleaseLookup — проверка релиза не удалась (лимит GitHub, таймаут, блокировка).
	KernelErrorReleaseLookup = "release_lookup_failed"
	// KernelErrorNoRelease — проверка прошла, но релиза для канала нет.
	KernelErrorNoRelease = "no_release"
	// KernelErrorUnsupportedArch — версия известна, а сборки для архитектуры нет.
	KernelErrorUnsupportedArch = "unsupported_arch"
)

// Информационные заметки проверки канала ядра (KernelInfo.NoteKind).
const (
	// KernelNoteNoPrereleaseYet — на канале preview нет пре-релиза новее
	// последнего стабильного релиза (или пре-релизов в окне нет совсем).
	KernelNoteNoPrereleaseYet = "no_prerelease_yet"
)

// ErrKernelBusy — над ядром уже идёт установка, откат или загрузка файла.
// Текст сохранён: на него смотрят обработчики и тесты.
var ErrKernelBusy = errors.New("install already in progress")

// ErrKernelNotFound — ядра с таким именем нет.
var ErrKernelNotFound = errors.New("kernel not found")

// ErrInvalidChannel — канал обновлений не stable и не preview.
var ErrInvalidChannel = errors.New("invalid channel: must be 'stable' or 'preview'")

// KernelService manages proxy kernels (xray, mihomo)
type KernelService struct {
	kernels      map[string]*KernelInfo
	mu           sync.RWMutex
	installLocks sync.Map // per-kernel install lock; key: string, value: *sync.Mutex
	dataDir      string

	// persistMu сериализует сохранение каналов: снимок каналов снимается внутри
	// него, поэтому запись со старым снимком не затирает более новую.
	// Порядок замков: persistMu → s.mu; обратного порядка в коде нет.
	persistMu sync.Mutex

	// opsActive — число идущих операций над ядрами (установка, откат, загрузка
	// файла) по всем ядрам; читается без замков (Busy). busyKernels — те же
	// операции по именам ядер, под s.mu.
	opsActive   atomic.Int32
	busyKernels map[string]bool

	// mihomoConfigDir — каталог конфигурации Mihomo, создаваемый при установке ядра.
	mihomoConfigDir string

	// activeMu защищает запасные источники активного ядра (ActiveState).
	// Замки не вкладываются: ActiveState отпускает activeMu до вызова
	// ProcessStates (он берёт s.mu), поэтому порядок activeMu/s.mu не важен.
	activeMu sync.Mutex
	// freshRawFn — свежий снимок `xkeen -status` (текст, свежесть); configuredFn —
	// ядро из name_client init-скрипта. Подключаются SetActiveFallbacks.
	freshRawFn   func() (string, bool)
	configuredFn func() string
	// Кэш ActiveState: activeCache действителен, пока activeFresh и не истёк
	// activeStateTTL. activeGen растёт при сбросе, чтобы расчёт, начатый до
	// сброса, не записал устаревшее состояние в кэш.
	activeCache ActiveKernelState
	activeAt    time.Time
	activeFresh bool
	activeGen   uint64
}

// SetMihomoConfigDir задаёт каталог конфигурации Mihomo, который создаётся
// пустым после успешной установки ядра (D-11). Пустая строка — не создавать.
func (s *KernelService) SetMihomoConfigDir(dir string) {
	s.mu.Lock()
	s.mihomoConfigDir = dir
	s.mu.Unlock()
}

// ensureMihomoConfigDir создаёт пустой каталог конфигурации Mihomo (0755): у
// свежей установки он должен существовать, но конфиг появляется только из
// конструктора или Редактора, поэтому ничего в него не пишется. Путь идёт через
// sanitizeKernelPath; отказ и ошибка создания логируются и установку не проваливают.
func (s *KernelService) ensureMihomoConfigDir() {
	s.mu.RLock()
	dir := s.mihomoConfigDir
	s.mu.RUnlock()
	if dir == "" {
		return
	}
	clean, err := sanitizeKernelPath(dir)
	if err != nil {
		log.Printf("Kernel: mihomo config dir rejected: %s", utils.SanitizeLogInput(dir))
		return
	}
	_, statErr := os.Stat(clean)
	if statErr == nil {
		return
	}
	if err := os.MkdirAll(clean, 0755); err != nil {
		log.Printf("Kernel: failed to create mihomo config dir %s: %v", utils.SanitizeLogInput(clean), err)
		return
	}
	// umask не должен урезать права нового каталога.
	if err := os.Chmod(clean, 0755); err != nil {
		log.Printf("Kernel: failed to set mode of mihomo config dir %s: %v", utils.SanitizeLogInput(clean), err)
	}
}

// kernelChannelStore is the on-disk format used to persist per-kernel update
// channel selection (SRV channel setting survives xcp restarts/deploys).
type kernelChannelStore struct {
	Channels map[string]string `json:"channels"`
}

func NewKernelService(dataDir string) *KernelService {
	svc := &KernelService{
		kernels:     make(map[string]*KernelInfo),
		busyKernels: make(map[string]bool),
		dataDir:     dataDir,
	}

	now := time.Now()

	// Register known kernels with auto-detected binary paths
	xrayPath := findKernelBinary("xray")
	if xrayPath == "" {
		log.Printf("Kernel: Xray binary not found (not installed yet); checked: %s", strings.Join(xrayProbePaths, ", "))
		xrayPath = "/opt/sbin/xray" // fallback default for display and install
	}
	svc.kernels["xray"] = &KernelInfo{
		Name:               "xray",
		DisplayName:        "Xray Core",
		BinaryPath:         xrayPath,
		Channel:            "stable",
		Repo:               "XTLS/Xray-core",
		binaryPathCachedAt: now,
		verCache:           &versionCache{},
	}

	mihomoPath := findKernelBinary("mihomo")
	if mihomoPath == "" {
		log.Printf("Kernel: Mihomo binary not found (not installed yet); checked: %s", strings.Join(mihomoProbePaths, ", "))
		mihomoPath = "/opt/sbin/mihomo" // fallback default for display and install
	}
	svc.kernels["mihomo"] = &KernelInfo{
		Name:               "mihomo",
		DisplayName:        "Mihomo (Clash.Meta)",
		BinaryPath:         mihomoPath,
		Channel:            "stable",
		Repo:               "MetaCubeX/mihomo",
		binaryPathCachedAt: now,
		verCache:           &versionCache{},
	}

	// Restore persisted channel selection (falls back to "stable" defaults above
	// if no store exists yet, e.g. first run or an xcp build predating this feature).
	svc.loadChannels()

	// Detect current versions (outside lock — no concurrent calls yet)
	for _, k := range svc.kernels {
		k.CurrentVersion = svc.detectVersionNoWait(k)
	}

	return svc
}

// channelStorePath returns the path to the on-disk kernel channel store,
// creating its parent directory if needed.
func (s *KernelService) channelStorePath() string {
	dir := filepath.Join(s.dataDir, "kernels")
	_ = os.MkdirAll(dir, 0755)
	return filepath.Join(dir, "channels.json")
}

// loadChannels restores previously persisted channel selections. Missing or
// unreadable stores are silently ignored — kernels keep their "stable" default.
func (s *KernelService) loadChannels() {
	data, err := os.ReadFile(s.channelStorePath())
	if err != nil {
		return
	}
	var store kernelChannelStore
	if err := json.Unmarshal(data, &store); err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, channel := range store.Channels {
		if channel != "stable" && channel != "preview" {
			continue
		}
		if k, ok := s.kernels[name]; ok {
			k.Channel = channel
		}
	}
}

// persistChannels writes the given name->channel map to disk atomically.
func (s *KernelService) persistChannels(channels map[string]string) error {
	data, err := json.MarshalIndent(kernelChannelStore{Channels: channels}, "", "  ")
	if err != nil {
		return err
	}
	return utils.AtomicWriteFile(s.channelStorePath(), data, 0600)
}

// resolveBinaryPath refreshes k.BinaryPath via auto-detection if the 60s TTL has expired.
// Must be called while holding s.mu (write lock).
func (s *KernelService) resolveBinaryPath(k *KernelInfo) {
	if time.Since(k.binaryPathCachedAt) <= 60*time.Second {
		return
	}
	found := ""
	var paths []string
	switch k.Name {
	case "xray":
		paths = xrayProbePaths
	case "mihomo":
		paths = mihomoProbePaths
	default:
		// Других ядер не бывает: путь из имени не собираем, чтобы имя из запроса не попадало в файловые операции
		return
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			found = p
			break
		}
	}
	// Fallback to exec.LookPath if probing known paths didn't find anything
	if found == "" {
		if p, err := exec.LookPath(k.Name); err == nil {
			found = p
		}
	}
	// Only update if a path was found; preserve previous working path otherwise
	if found != "" {
		k.BinaryPath = found
	}
	k.binaryPathCachedAt = time.Now()
}

// List — снимки всех ядер с версиями. Версию определяет detectVersion: при пустом
// кеше и идущей операции XKeen вызов ждёт её конца (не дольше kernelHelperWait), не
// держа s.mu. Кому нужен только путь к бинарнику или состояние процесса —
// BinaryPath и ProcessStates, они версию не определяют и XKeen не ждут.
func (s *KernelService) List() []KernelInfo {
	// Resolve binary paths under write lock before taking snapshots
	s.mu.Lock()
	for _, k := range s.kernels {
		s.resolveBinaryPath(k)
	}
	order := []string{"xray", "mihomo"}
	snapshots := make([]KernelInfo, 0, len(order))
	for _, name := range order {
		if k, ok := s.kernels[name]; ok {
			snapshots = append(snapshots, *k)
		}
	}
	s.mu.Unlock()

	// Resolve live data outside the global lock to avoid blocking Install/CheckLatest
	for i := range snapshots {
		snapshots[i].CurrentVersion = s.detectVersion(&snapshots[i])
		snapshots[i].recomputeUpdateFlags()
		status, pid, uptime := kernelProcessStatusDetailed(snapshots[i].BinaryPath)
		snapshots[i].ProcessStatus = status
		snapshots[i].PID = pid
		snapshots[i].Uptime = uptime
		snapshots[i].fillBackup()
		snapshots[i].CompatWarning = mipsleKernel49Warning(snapshots[i].Name)
	}
	return snapshots
}

// recomputeUpdateFlags пересчитывает HasUpdate и AheadOfLatest по полям снимка.
// Вызывается после detectVersion: хранимая версия могла остаться нераспознанной
// (error после таймаута при старте), и флаги, посчитанные по ней, устарели.
func (k *KernelInfo) recomputeUpdateFlags() {
	k.HasUpdate = kernelHasUpdate(k.LatestVersion, k.CurrentVersion)
	k.AheadOfLatest = kernelAheadOfLatest(k.Channel, k.LatestVersion, k.CurrentVersion)
}

// fillBackup заполняет HasBackup и BackupVersion по каталогу .backup (без exec).
func (k *KernelInfo) fillBackup() {
	_, version, ok := latestBackup(k.Name, k.BinaryPath)
	k.HasBackup = ok
	k.BackupVersion = version
}

// BinaryPath — путь к бинарнику ядра без определения версии и без ожидания операций
// XKeen; неизвестное ядро — "". Для кода, который держит замок вспомогательных
// запусков или которому версия не нужна.
func (s *KernelService) BinaryPath(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.kernels[name]
	if !ok {
		return ""
	}
	s.resolveBinaryPath(k)
	return k.BinaryPath
}

// Get — снимок ядра с версией (см. List: ожидание конца операции XKeen при пустом кеше).
func (s *KernelService) Get(name string) *KernelInfo {
	// Resolve binary path under write lock before taking snapshot
	s.mu.Lock()
	k, ok := s.kernels[name]
	var snap KernelInfo
	if ok {
		s.resolveBinaryPath(k)
		snap = *k
	}
	s.mu.Unlock()

	if !ok {
		return nil
	}
	// Refresh version and process status outside global lock
	snap.CurrentVersion = s.detectVersion(&snap)
	snap.recomputeUpdateFlags()
	status, pid, uptime := kernelProcessStatusDetailed(snap.BinaryPath)
	snap.ProcessStatus = status
	snap.PID = pid
	snap.Uptime = uptime
	snap.fillBackup()
	snap.CompatWarning = mipsleKernel49Warning(snap.Name)
	return &snap
}

// Version возвращает установленную версию ядра из версионного кеша (см. Get),
// не сканируя /proc и каталог резервных копий.
func (s *KernelService) Version(name string) string {
	s.mu.Lock()
	k, ok := s.kernels[name]
	var snap KernelInfo
	if ok {
		s.resolveBinaryPath(k)
		snap = *k
	}
	s.mu.Unlock()
	if !ok {
		return ""
	}
	return s.detectVersion(&snap)
}

// SetChannel переключает канал обновлений ядра (stable/preview) и сохраняет выбор
// на диск, чтобы он пережил рестарт xcp (T-CH-02). Ошибки: ErrInvalidChannel,
// ErrKernelNotFound, ErrKernelBusy (над ядром идёт установка, откат или загрузка
// файла: URL скачивания строится из канала, смена дала бы сборку другого канала).
func (s *KernelService) SetChannel(name, channel string) error {
	if channel != "stable" && channel != "preview" {
		return ErrInvalidChannel
	}
	s.mu.Lock()
	k, ok := s.kernels[name]
	if !ok {
		s.mu.Unlock()
		return ErrKernelNotFound
	}
	if s.busyLocked(name) {
		s.mu.Unlock()
		return ErrKernelBusy
	}
	k.Channel = channel
	// Latest* принадлежали прежнему каналу: сбрасываем, пока перепроверка
	// нового канала не вернёт результат.
	k.LatestVersion = ""
	k.LatestTag = ""
	k.cachedReleaseTag = ""
	k.cachedReleaseAssets = nil
	k.HasUpdate = false
	k.AheadOfLatest = false
	k.Message = ""
	k.ErrorKind = ""
	k.NoteKind = ""
	k.Status = "checking"
	s.mu.Unlock()

	// Снимок каналов снимается внутри persistMu: иначе поздняя запись со старым
	// снимком затёрла бы выбор, сделанный параллельным SetChannel.
	s.persistMu.Lock()
	s.mu.RLock()
	channels := make(map[string]string, len(s.kernels))
	for n, kk := range s.kernels {
		channels[n] = kk.Channel
	}
	s.mu.RUnlock()
	err := s.persistChannels(channels)
	s.persistMu.Unlock()
	if err != nil {
		log.Printf("WARNING: failed to persist kernel channel selection: %v", err)
	}
	return nil
}

// kernelVersionTimeout — предел ожидания `<ядро> version`. Пакетная переменная:
// тест понижает её, чтобы не ждать секунды.
var kernelVersionTimeout = 5 * time.Second

// versionCacheTTL is the duration for which a detected version string is considered valid.
const versionCacheTTL = 60 * time.Second

// detectVersion — версия ядра для List() и Get(): запускает бинарник с флагом версии и
// кеширует результат на versionCacheTTL (60 с), чтобы не порождать процесс на каждый
// опрос.
//
// Пока XKeen запускает или перезапускает ядро, `<ядро> -v` не запускается: XKeen
// принял бы его за само ядро и пропустил запуск (kernel_exec_gate.go). Если в кеше есть
// прежняя версия, она и отдаётся (опрос не ждёт). Если кеш пуст, вызов ждёт конца
// операции XKeen через WaitKernelHelper — вне verCache.mu и вне KernelService.mu
// (вызывающие List/Get их не держат), опросом, без блокирующего RLock: так нет
// взаимной блокировки с `xkeen -restart` (CR-01). Ждать больше kernelHelperWait
// нельзя: за сроком, если команда XKeen держит замок, отдаётся "unknown" без кеша.
//
// Порядок замков: замок вспомогательных запусков -> verCache.mu; под verCache.mu
// замок берётся только неблокирующе.
func (s *KernelService) detectVersion(k *KernelInfo) string {
	if k.verCache == nil {
		k.verCache = &versionCache{}
	}
	cache := k.verCache
	cache.mu.Lock()
	if v, done := s.cachedOrMissingVersionLocked(k); done {
		cache.mu.Unlock()
		return v
	}
	if release, ok := TryAcquireKernelHelper(); ok {
		v := s.runVersionLocked(k)
		release()
		cache.mu.Unlock()
		return v
	}
	if cache.value != "" {
		v := cache.value
		cache.mu.Unlock()
		return v
	}
	cache.mu.Unlock()

	release, ok := WaitKernelHelper(context.Background())
	if !ok {
		return "unknown"
	}
	defer release()

	cache.mu.Lock()
	defer cache.mu.Unlock()
	// Пока вызов ждал, параллельный мог определить версию.
	if v, done := s.cachedOrMissingVersionLocked(k); done {
		return v
	}
	return s.runVersionLocked(k)
}

// detectVersionNoWait — то же без ожидания: занятый операцией XKeen замок даёт прежнюю
// версию из кеша, а без неё "" (версия ещё не определена; не "unknown", чтобы
// вызывающие, хранящие версию или действующие по ней, не приняли служебную строку за
// настоящую). Без кеширования.
// Для конструктора (старт панели не ждёт XKeen: на холодном старте роутера init XKeen
// идёт одновременно с xcp), checkLatest (проверка релиза не ждёт операции XKeen).
func (s *KernelService) detectVersionNoWait(k *KernelInfo) string {
	if k.verCache == nil {
		k.verCache = &versionCache{}
	}
	k.verCache.mu.Lock()
	defer k.verCache.mu.Unlock()

	if v, done := s.cachedOrMissingVersionLocked(k); done {
		return v
	}
	release, ok := TryAcquireKernelHelper()
	if !ok {
		return k.verCache.value
	}
	defer release()
	return s.runVersionLocked(k)
}

// cachedOrMissingVersionLocked отдаёт версию без запуска бинарника: свежую из кеша или
// "not installed". Вызывается под k.verCache.mu.
func (s *KernelService) cachedOrMissingVersionLocked(k *KernelInfo) (string, bool) {
	if k.verCache.value != "" && time.Now().Before(k.verCache.expires) {
		return k.verCache.value, true
	}
	if _, err := os.Stat(k.BinaryPath); os.IsNotExist(err) {
		return "not installed", true
	}
	return "", false
}

// runVersionLocked запускает бинарник с флагом версии и кеширует разобранный результат.
// Вызывается под k.verCache.mu и под замком вспомогательных запусков (RLock).
func (s *KernelService) runVersionLocked(k *KernelInfo) string {
	// Зависший бинарник не должен держать List()/Get() (и мьютекс версии) бесконечно.
	ctx, cancel := context.WithTimeout(context.Background(), kernelVersionTimeout)
	defer cancel()

	var cmd *exec.Cmd
	switch k.Name {
	case "xray":
		cmd = exec.CommandContext(ctx, k.BinaryPath, "version")
	case "mihomo":
		cmd = exec.CommandContext(ctx, k.BinaryPath, "-v")
	default:
		return "unknown"
	}
	// Пайп вывода может унаследовать внук процесса: без WaitDelay CombinedOutput
	// ждал бы его закрытия даже после убийства бинарника по таймауту.
	cmd.WaitDelay = time.Second

	out, err := cmd.CombinedOutput()
	output := utils.StripANSI(string(out))
	if err != nil {
		return "error"
	}

	result := s.parseVersion(k.Name, output)
	k.verCache.value = result
	k.verCache.expires = time.Now().Add(versionCacheTTL)
	return result
}

// versionRe is a generic version pattern that matches semver-like strings with an
// optional leading 'v' or 'V' prefix, including pre-release suffixes (e.g. v1.8.24-rc1).
var versionRe = regexp.MustCompile(`[vV]?(\d+\.\d+\.\d+[^\s]*)`)

// mihomoAlphaVersionRe — версия alpha-сборки в выводе `mihomo -v`.
var mihomoAlphaVersionRe = regexp.MustCompile(`\b(alpha-[0-9a-f]{7,})\b`)

func (s *KernelService) parseVersion(name, output string) string {
	output = strings.TrimSpace(output)
	switch name {
	case "xray":
		// Xray 1.8.24 (Xray, Penetrates Everything.) ...
		re := regexp.MustCompile(`Xray\s+` + versionRe.String())
		if m := re.FindStringSubmatch(output); len(m) > 1 {
			return m[1]
		}
		// Fallback: generic version pattern
		if m := versionRe.FindStringSubmatch(output); len(m) > 1 {
			return m[1]
		}
	case "mihomo":
		// Alpha-сборка: Mihomo Meta alpha-f103639 linux arm64 ...
		if m := mihomoAlphaVersionRe.FindStringSubmatch(output); m != nil {
			return m[1]
		}
		// Mihomo Version: v1.18.0 ...
		re := regexp.MustCompile(`(?:Mihomo\s+)?Version[:\s]*` + versionRe.String())
		if m := re.FindStringSubmatch(output); len(m) > 1 {
			return m[1]
		}
		// Fallback: generic version pattern
		if m := versionRe.FindStringSubmatch(output); len(m) > 1 {
			return m[1]
		}
	}
	return "unknown"
}

// githubKernelAsset — один ассет релиза ядра в ответе GitHub API.
type githubKernelAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Digest             string `json:"digest"`
}

// githubKernelRelease — релиз ядра в ответе GitHub API.
type githubKernelRelease struct {
	TagName    string              `json:"tag_name"`
	Prerelease bool                `json:"prerelease"`
	Draft      bool                `json:"draft"`
	Assets     []githubKernelAsset `json:"assets"`
}

// isValidStableRelease проверяет, что релиз пригоден для канала stable:
// не draft, не prerelease, не плавающий тег Prerelease-Alpha и валидный SemVer.
func isValidStableRelease(rel githubKernelRelease) bool {
	if rel.Draft || rel.Prerelease || rel.TagName == "" {
		return false
	}
	if strings.EqualFold(rel.TagName, "Prerelease-Alpha") {
		return false
	}
	return isValidSemver(strings.TrimPrefix(rel.TagName, "v"))
}

// selectBestStableRelease выбирает из списка релизов максимальный по SemVer,
// прошедший фильтр isValidStableRelease.
func selectBestStableRelease(releases []githubKernelRelease) (githubKernelRelease, bool) {
	var (
		best    githubKernelRelease
		bestVer string
		found   bool
	)
	for _, rel := range releases {
		if !isValidStableRelease(rel) {
			continue
		}
		ver := strings.TrimPrefix(rel.TagName, "v")
		if !found || compareSemver(ver, bestVer) > 0 {
			best = rel
			bestVer = ver
			found = true
		}
	}
	return best, found
}

// mihomoAlphaAssetRe — ассет плавающего pre-release mihomo: mihomo-linux-<arch>-alpha-<sha>.gz
var mihomoAlphaAssetRe = regexp.MustCompile(`^mihomo-linux-[a-z0-9-]+-(alpha-[0-9a-f]+)\.gz$`)

// previewVersion — версия pre-release: semver из тега, а для плавающего тега
// mihomo (Prerelease-Alpha) — alpha-<sha> из имени ассета (приоритетно для
// целевой архитектуры роутера).
func previewVersion(name string, rel githubKernelRelease) string {
	v := strings.TrimPrefix(rel.TagName, "v")
	if isValidSemver(v) {
		return v
	}
	if name == "mihomo" {
		archPrefix := "mihomo-linux-" + kernelAssetArch(runtime.GOARCH) + "-"
		for _, a := range rel.Assets {
			if strings.HasPrefix(a.Name, archPrefix) {
				if m := mihomoAlphaAssetRe.FindStringSubmatch(a.Name); m != nil {
					return m[1]
				}
			}
		}
		for _, a := range rel.Assets {
			if m := mihomoAlphaAssetRe.FindStringSubmatch(a.Name); m != nil {
				return m[1]
			}
		}
	}
	return ""
}

// isRollingBuild — версия плавающей сборки (alpha-<sha>), не semver.
func isRollingBuild(v string) bool {
	return strings.HasPrefix(v, "alpha-")
}

// kernelHasUpdate — предлагать ли latest вместо current. У плавающей сборки нет
// порядка версий: обновление — любой другой коммит, а при переходе с alpha на
// стабильный SemVer флаг HasUpdate выключен (работает AheadOfLatest).
func kernelHasUpdate(latest, current string) bool {
	switch {
	case latest == "":
		return false
	case current == "error" || current == "unknown" || current == "":
		// Нераспознанная версия не должна превращаться в предложение обновления:
		// установленная pre-release при таймауте старта выглядела бы «старой» (G2).
		return false
	case isRollingBuild(latest):
		return latest != current
	case isValidSemver(current):
		return compareSemver(latest, current) > 0
	case isRollingBuild(current):
		return false
	default:
		return true
	}
}

// kernelAheadOfLatest — установленная сборка новее последнего stable-релиза
// (включая плавающую alpha-сборку, оставшуюся после переключения на канал stable).
func kernelAheadOfLatest(channel, latest, current string) bool {
	if channel != "stable" || latest == "" || isRollingBuild(latest) {
		return false
	}
	return isRollingBuild(current) || (isValidSemver(current) && compareSemver(current, latest) > 0)
}

// probeInstalledVersion определяет версию после замены бинарника (установка, откат,
// загрузка). Вызывается БЕЗ s.mu: определение версии ждёт конца операции XKeen
// (detectVersion), а под s.mu это завесило бы опрос статуса. Кеш версии не берётся от
// прежнего бинарника: он держит его версию до 60 с, и новое ядро считалось старым —
// «v26.9.9 → v26.9.9, Обновить». Возвращает версию и заполненный кеш пробника.
// Замок операции ядра (lockKernel) держит вызывающий, поэтому бинарник между пробой и
// setInstalledVersionLocked не меняется.
func (s *KernelService) probeInstalledVersion(name string) (string, *versionCache) {
	s.mu.Lock()
	kk := s.kernels[name]
	if kk == nil {
		s.mu.Unlock()
		return "", &versionCache{}
	}
	// Сбросить кеш пути, чтобы фактическое место установки определилось заново
	kk.binaryPathCachedAt = time.Time{}
	s.resolveBinaryPath(kk)
	probe := KernelInfo{Name: name, BinaryPath: kk.BinaryPath, verCache: &versionCache{}}
	s.mu.Unlock()

	ver := s.detectVersion(&probe)
	return ver, probe.verCache
}

// setInstalledVersionLocked записывает результат probeInstalledVersion и пересчитывает
// HasUpdate. «unknown», «error» и «not installed» не сохраняются: CurrentVersion
// остаётся пустым, а кеш новым и пустым — первая List/Get определит версию заново.
// Вызывается под s.mu.
func (s *KernelService) setInstalledVersionLocked(kk *KernelInfo, ver string, cache *versionCache) {
	if knownKernelVersion(ver) {
		kk.verCache = cache
		kk.CurrentVersion = ver
	} else {
		kk.verCache = &versionCache{}
		kk.CurrentVersion = ""
	}
	kk.HasUpdate = kernelHasUpdate(kk.LatestVersion, kk.CurrentVersion)
	kk.AheadOfLatest = kernelAheadOfLatest(kk.Channel, kk.LatestVersion, kk.CurrentVersion)
}

// versionMessage — «<глагол> [<предлог>] <версия>»; без известной версии — один глагол
// (без хвостового пробела и «unknown»).
func versionMessage(verb, prep, version string) string {
	if !knownKernelVersion(version) {
		return verb
	}
	if prep != "" {
		return verb + " " + prep + " " + version
	}
	return verb + " " + version
}

// githubReleaseBodyLimit — предел тела ответа GitHub: с запасом для списка 30
// релизов со всеми ассетами (обрезанный JSON дал бы ошибку разбора, а не «актуально»).
const githubReleaseBodyLimit = 16 << 20

// ClaimLatestCheck атомарно занимает автоматическую проверку релиза: true, если
// ядро известно, latest пуст и проверка не запускалась дольше ttl. Метка времени
// ставится сразу, поэтому параллельные и повторные вызовы в пределах ttl не
// порождают лишних запросов к GitHub (лимит анонимного API).
func (s *KernelService) ClaimLatestCheck(name string, ttl time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := s.kernels[name]
	if k == nil || k.LatestVersion != "" {
		return false
	}
	if !k.latestCheckedAt.IsZero() && time.Since(k.latestCheckedAt) < ttl {
		return false
	}
	k.latestCheckedAt = time.Now()
	return true
}

// CheckLatest queries GitHub API for latest release (использует общий кеш freshTTL).
// ctx is used to cancel the HTTP request (e.g. on service shutdown).
func (s *KernelService) CheckLatest(ctx context.Context, name string) error {
	return s.checkLatest(ctx, name, false, false)
}

// CheckLatestForce принудительно обновляет сведения о последнем релизе ядра
// через условный запрос GitHub API (If-None-Match / ETag) в обход freshTTL.
func (s *KernelService) CheckLatestForce(ctx context.Context, name string) error {
	return s.checkLatest(ctx, name, false, true)
}

// checkLatest — проверка последнего релиза. При quiet=true Status и Message не
// меняются ни при старте, ни при ошибке, ни при успехе (вызов из установки, где
// статус ведёт сам установщик); Latest*, HasUpdate, AheadOfLatest и NoteKind
// пишутся как обычно.
func (s *KernelService) checkLatest(ctx context.Context, name string, quiet, forceRefresh bool) error {
	s.mu.Lock()
	k := s.kernels[name]
	if k == nil {
		s.mu.Unlock()
		return fmt.Errorf("kernel not found: %s", name)
	}
	k.latestCheckedAt = time.Now()
	// Занятому ядру статус не меняем: им управляет установщик (G5-WR01).
	if !quiet && !s.busyLocked(name) {
		k.Status = "checking"
		k.Message = "Checking for updates..."
		k.ErrorKind = ""
		k.NoteKind = ""
	}
	// Snapshot fields needed for the HTTP call
	repo := k.Repo
	channel := k.Channel
	// Копия записи и указатель кэша версии: свежую версию читаем вне s.mu.
	verSnap := *k
	verCacheAtStart := k.verCache
	s.mu.Unlock()

	// fail фиксирует ошибку проверки в статусе ядра, если канал не сменился
	// (результат устаревшей проверки не должен портить состояние нового канала).
	fail := func(message string, err error) error {
		if quiet {
			return err
		}
		s.mu.Lock()
		if kk := s.kernels[name]; kk != nil && kk.Channel == channel && !s.busyLocked(name) {
			kk.Status = "failed"
			kk.Message = message
			kk.ErrorKind = ""
			kk.NoteKind = ""
		}
		s.mu.Unlock()
		return err
	}

	const githubBase = "https://api.github.com"

	// previewReleaseWindow bounds how many recent releases are scanned for a
	// prerelease tag on the "preview" channel. 5 was too narrow: both Xray-core
	// and mihomo can publish several stable point releases between prereleases,
	// which produced a false "up to date" instead of surfacing the real preview.
	const previewReleaseWindow = 30

	client := safeHTTPSClient(15 * time.Second)
	var (
		latestVersion, latestTag string
		releaseAssets            []githubKernelAsset
		noteKind                 string
		fetchMsg                 string
		fetchErr                 error
	)
	if channel == "stable" {
		latestVersion, latestTag, releaseAssets, fetchMsg, fetchErr = fetchStableKernelRelease(ctx, client, githubBase, repo, previewReleaseWindow, forceRefresh)
	} else {
		latestVersion, latestTag, releaseAssets, noteKind, fetchMsg, fetchErr = fetchPreviewKernelRelease(ctx, client, githubBase, repo, name, channel, previewReleaseWindow, forceRefresh)
	}
	if fetchErr != nil {
		return fail(fetchMsg, fetchErr)
	}

	// Когда на канале preview выставлен код noteKind == KernelNoteNoPrereleaseYet,
	// фронтенд показывает локализованную подсказку без сырого английского текста.
	resultMessage := ""
	if channel != "stable" && latestVersion == "" && noteKind != KernelNoteNoPrereleaseYet {
		resultMessage = fmt.Sprintf("No prerelease found in the last %d releases of %s", previewReleaseWindow, repo)
	}

	// Свежая версия бинарника вне s.mu: хранимая могла остаться нераспознанной
	// (error после таймаута при старте), и флаги по ней ложны (G2).
	freshVersion := s.detectVersionNoWait(&verSnap)

	s.mu.Lock()
	// Канал сменился, пока шёл запрос: результат относится к прежнему каналу.
	if kk := s.kernels[name]; kk != nil && kk.Channel == channel {
		// Указатель verCache меняет только setInstalledVersionLocked (установка,
		// откат, загрузка): совпадение значит «бинарник не менялся за время
		// проверки», и прочитанная до замены версия не затрёт новую.
		if knownKernelVersion(freshVersion) && kk.verCache == verCacheAtStart {
			kk.CurrentVersion = freshVersion
		}
		kk.LatestVersion = latestVersion
		kk.LatestTag = latestTag
		kk.NoteKind = noteKind
		if latestTag != "" && len(releaseAssets) > 0 {
			kk.cachedReleaseTag = latestTag
			kk.cachedReleaseAssets = append([]githubKernelAsset(nil), releaseAssets...)
		} else {
			kk.cachedReleaseTag = ""
			kk.cachedReleaseAssets = nil
		}
		kk.HasUpdate = kernelHasUpdate(latestVersion, kk.CurrentVersion)
		kk.AheadOfLatest = kernelAheadOfLatest(channel, latestVersion, kk.CurrentVersion)
		if !quiet && !s.busyLocked(name) {
			kk.Status = "idle"
			kk.Message = resultMessage
			kk.ErrorKind = ""
		}
	}
	s.mu.Unlock()
	return nil
}

func fetchKernelReleasesList(ctx context.Context, client *http.Client, listURL string, forceRefresh bool) ([]githubKernelRelease, string, error) {
	data, status, err := utils.DefaultGitHubCache.Get(ctx, client, listURL, forceRefresh, githubReleaseBodyLimit)
	if err != nil {
		if status != 0 && status != http.StatusOK {
			return nil, fmt.Sprintf("GitHub API HTTP %d", status), fmt.Errorf("github api: HTTP %d", status)
		}
		return nil, "GitHub API error: " + err.Error(), err
	}
	var releases []githubKernelRelease
	if err := json.Unmarshal(data, &releases); err != nil {
		return nil, "Parse error: " + err.Error(), err
	}
	return releases, "", nil
}

func fetchStableKernelRelease(ctx context.Context, client *http.Client, githubBase, repo string, window int, forceRefresh bool) (string, string, []githubKernelAsset, string, error) {
	latestURL := fmt.Sprintf("%s/repos/%s/releases/latest", githubBase, repo)
	data, status, err := utils.DefaultGitHubCache.Get(ctx, client, latestURL, forceRefresh, githubReleaseBodyLimit)
	if err == nil {
		var release githubKernelRelease
		if decErr := json.Unmarshal(data, &release); decErr != nil {
			return "", "", nil, "Parse error: " + decErr.Error(), decErr
		}
		if isValidStableRelease(release) {
			return strings.TrimPrefix(release.TagName, "v"), release.TagName, release.Assets, "", nil
		}
	} else if status != http.StatusNotFound {
		if status != 0 && status != http.StatusOK {
			return "", "", nil, fmt.Sprintf("GitHub API HTTP %d", status), fmt.Errorf("github api: HTTP %d", status)
		}
		return "", "", nil, "GitHub API error: " + err.Error(), err
	}

	listURL := fmt.Sprintf("%s/repos/%s/releases?per_page=%d", githubBase, repo, window)
	releases, msg, err := fetchKernelReleasesList(ctx, client, listURL, forceRefresh)
	if err != nil {
		return "", "", nil, msg, err
	}
	best, ok := selectBestStableRelease(releases)
	if !ok {
		return "", "", nil, "GitHub API: no valid stable release found", errors.New("github api: no valid stable release found")
	}
	return strings.TrimPrefix(best.TagName, "v"), best.TagName, best.Assets, "", nil
}

// selectPreviewKernelRelease выбирает релиз канала preview из окна релизов GitHub:
// для mihomo приоритетно берётся не-черновой плавающий релиз alpha-<sha>; для
// SemVer-релизов выбирается максимальный по compareSemver пре-релиз строго новее
// максимального стабильного, иначе — стабильный с кодом KernelNoteNoPrereleaseYet.
func selectPreviewKernelRelease(name string, releases []githubKernelRelease) (ver, tag string, assets []githubKernelAsset, noteKind string, needStableFallback bool) {
	if name == "mihomo" {
		for _, rel := range releases {
			if rel.Draft || !rel.Prerelease {
				continue
			}
			if v := previewVersion(name, rel); isRollingBuild(v) {
				return v, rel.TagName, rel.Assets, "", false
			}
		}
	}

	var (
		bestPre       *githubKernelRelease
		bestPreVer    string
		bestStable    *githubKernelRelease
		bestStableVer string
	)
	for i := range releases {
		rel := releases[i]
		if rel.Draft {
			continue
		}
		if rel.Prerelease {
			v := previewVersion(name, rel)
			if v != "" && isValidSemver(v) {
				if bestPre == nil || compareSemver(v, bestPreVer) > 0 {
					r := rel
					bestPre = &r
					bestPreVer = v
				}
			}
			continue
		}
		if isValidStableRelease(rel) {
			v := strings.TrimPrefix(rel.TagName, "v")
			if bestStable == nil || compareSemver(v, bestStableVer) > 0 {
				r := rel
				bestStable = &r
				bestStableVer = v
			}
		}
	}

	if bestPre != nil && (bestStable == nil || compareSemver(bestPreVer, bestStableVer) > 0) {
		return bestPreVer, bestPre.TagName, bestPre.Assets, "", false
	}
	if bestStable != nil {
		return bestStableVer, bestStable.TagName, bestStable.Assets, KernelNoteNoPrereleaseYet, false
	}
	return "", "", nil, KernelNoteNoPrereleaseYet, true
}

func fetchPreviewKernelRelease(ctx context.Context, client *http.Client, githubBase, repo, name, channel string, window int, forceRefresh bool) (string, string, []githubKernelAsset, string, string, error) {
	listURL := fmt.Sprintf("%s/repos/%s/releases?per_page=%d", githubBase, repo, window)
	releases, msg, err := fetchKernelReleasesList(ctx, client, listURL, forceRefresh)
	if err != nil {
		return "", "", nil, "", msg, err
	}
	if channel != "preview" {
		return "", "", nil, "", "", nil
	}

	ver, tag, assets, noteKind, needStableFallback := selectPreviewKernelRelease(name, releases)
	if !needStableFallback {
		return ver, tag, assets, noteKind, "", nil
	}

	stableVer, stableTag, stableAssets, _, stableErr := fetchStableKernelRelease(ctx, client, githubBase, repo, window, forceRefresh)
	if stableErr == nil && stableVer != "" {
		return stableVer, stableTag, stableAssets, KernelNoteNoPrereleaseYet, "", nil
	}
	return "", "", nil, KernelNoteNoPrereleaseYet, "", nil
}

// lockKernel берёт замок операций над ядром (установка, откат, загрузка файла).
// Занят — ErrKernelBusy. Единственный вход в замок: проверка «идёт ли операция»
// отдельно от захвата давала гонку. Возвращает release — идемпотентную функцию
// снятия замка (sync.Once): повторный вызов не уводит счётчик Busy() ниже нуля.
//
// Порядок замков: мьютекс ядра берётся через TryLock до s.mu и отпускается после
// снятия отметки под s.mu, поэтому взаимоблокировки между ними нет.
func (s *KernelService) lockKernel(name string) (release func(), err error) {
	actual, _ := s.installLocks.LoadOrStore(name, &sync.Mutex{})
	installMu := actual.(*sync.Mutex)
	if !installMu.TryLock() {
		return nil, ErrKernelBusy
	}

	s.mu.Lock()
	s.busyKernels[name] = true
	s.mu.Unlock()
	s.opsActive.Add(1)

	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			delete(s.busyKernels, name)
			s.mu.Unlock()
			s.opsActive.Add(-1)
			installMu.Unlock()
		})
	}, nil
}

// Busy сообщает, идёт ли хоть одна операция над ядрами (установка, откат,
// загрузка файла). Без замков: вызывается сторожевым таймером на каждой проверке.
func (s *KernelService) Busy() bool {
	return s.opsActive.Load() > 0
}

// busyLocked сообщает, идёт ли операция над конкретным ядром; вызывающий должен держать s.mu.
func (s *KernelService) busyLocked(name string) bool {
	return s.busyKernels[name]
}

// setStage обновляет статус, этап и сообщение ядра под замком s.mu.
func (s *KernelService) setStage(name, status, stage, message string) {
	s.mu.Lock()
	if kk := s.kernels[name]; kk != nil {
		kk.Status = status
		kk.Stage = stage
		kk.Message = message
		kk.ErrorKind = ""
	}
	s.mu.Unlock()
}

// setFailed переводит ядро в failed с сообщением и видом ошибки (пустой вид —
// сбой без собственного кода, см. KernelInfo.ErrorKind).
func (s *KernelService) setFailed(name, message, kind string) {
	s.mu.Lock()
	if kk := s.kernels[name]; kk != nil {
		kk.Status = "failed"
		kk.Stage = ""
		kk.Message = message
		kk.ErrorKind = kind
	}
	s.mu.Unlock()
}

// beginInstallLocked синхронно переводит ядро в «Старт…». Вызывается с уже
// взятым замком ядра: ответ клиенту уходит только после этого, поэтому первый же
// опрос статуса видит переходное состояние, а не прежний idle.
func (s *KernelService) beginInstallLocked(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kk := s.kernels[name]
	if kk == nil {
		return fmt.Errorf("kernel not found: %s", name)
	}
	kk.Status = "downloading"
	kk.Stage = KernelStageStarting
	kk.ResultKind = ""
	kk.ResultVersion = ""
	kk.ErrorKind = ""
	kk.NoteKind = ""
	kk.Message = "Starting..."
	return nil
}

// BeginInstall запускает установку ядра в фоне. Замок берётся и статус
// downloading/starting выставляется синхронно, до возврата: при занятом замке —
// ErrKernelBusy. onDone (если задан) вызывается по завершении с итоговой ошибкой.
func (s *KernelService) BeginInstall(name string, onDone func(error)) error {
	name, err := canonicalKernelName(name)
	if err != nil {
		return err
	}
	s.mu.RLock()
	_, kernelExists := s.kernels[name]
	s.mu.RUnlock()
	if !kernelExists {
		return fmt.Errorf("kernel not found: %s", name)
	}

	release, err := s.lockKernel(name)
	if err != nil {
		return err
	}
	if err := s.beginInstallLocked(name); err != nil {
		release()
		return err
	}

	go func() {
		defer release()
		err := s.runInstall(name)
		if onDone != nil {
			onDone(err)
		}
	}()
	return nil
}

// knownKernelVersion — версия, которую удалось определить (не служебная строка).
func knownKernelVersion(v string) bool {
	switch v {
	case "", "error", "unknown", "not installed":
		return false
	}
	return true
}

// procOSReleasePath — путь к файлу версии ядра Linux для проверки совместимости MIPSLE 4.9.
var procOSReleasePath = "/proc/sys/kernel/osrelease"

func isMIPSLEKernel49For(goarch, osrelease string) bool {
	if goarch != "mipsle" {
		return false
	}
	rel := strings.TrimSpace(osrelease)
	return rel == "4.9" || strings.HasPrefix(rel, "4.9.") || strings.HasPrefix(rel, "4.9-")
}

func mipsleKernel49Warning(kernelName string) string {
	if runtime.GOARCH != "mipsle" {
		return ""
	}
	raw, err := os.ReadFile(procOSReleasePath)
	if err != nil {
		return ""
	}
	if !isMIPSLEKernel49For(runtime.GOARCH, string(raw)) {
		return ""
	}
	if kernelName == "xray" {
		return "MIPSLE Linux 4.9: свежие сборки Xray-core могут падать с SIGSEGV; при сбое используйте совместимую сборку или откат"
	}
	return "MIPSLE Linux 4.9: при падении нового бинарника ядра с SIGSEGV используйте совместимую сборку или откат"
}

// verifyKernelBinary выполняет пробный запуск нового бинарника ядра (`xray version`
// или `mihomo -v`) с таймаутом kernelVersionTimeout (5 с) до финальной фиксации
// установки, чтобы битые или несовместимые сборки (например, SIGSEGV на MIPSLE 4.9)
// отклонялись до замены рабочего бинарника.
func verifyKernelBinary(ctx context.Context, binPath, kernelName string) error {
	var arg string
	switch kernelName {
	case "xray":
		arg = "version"
	case "mihomo":
		arg = "-v"
	default:
		return fmt.Errorf("unknown kernel: %s", kernelName)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, kernelVersionTimeout)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, binPath, arg)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		detail := err.Error()
		if errors.Is(probeCtx.Err(), context.DeadlineExceeded) {
			detail = fmt.Sprintf("probe %q timed out after %v", arg, kernelVersionTimeout)
		} else {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					detail = fmt.Sprintf("terminated by signal %s (%v)", ws.Signal(), err)
				}
			}
		}
		if snippet := strings.TrimSpace(utils.StripANSI(string(out))); snippet != "" {
			if len(snippet) > 200 {
				snippet = snippet[:200]
			}
			detail += ": " + snippet
		}
		if warn := mipsleKernel49Warning(kernelName); warn != "" {
			detail += " (" + warn + ")"
		}
		return errors.New(detail)
	}
	return nil
}

// restoreKernelFromLatestBackup атомарно восстанавливает рабочий бинарник из
// последнего бэкапа, если пост-проверка после замены выявила неработоспособность.
func restoreKernelFromLatestBackup(name, safeBinaryPath string) error {
	backup, ok := latestBackupEntry(name, safeBinaryPath)
	if !ok {
		return fmt.Errorf("no backup available for %s", name)
	}
	tempDest, err := sanitizeKernelPath(filepath.Join(filepath.Dir(safeBinaryPath), filepath.Base(safeBinaryPath)+".rollback"))
	if err != nil {
		return err
	}
	if err := copyKernelFile(backup.path, tempDest); err != nil {
		_ = os.Remove(tempDest)
		return err
	}
	if err := os.Chmod(tempDest, 0755); err != nil {
		_ = os.Remove(tempDest)
		return err
	}
	if err := os.Rename(tempDest, safeBinaryPath); err != nil {
		_ = os.Remove(tempDest)
		return err
	}
	return nil
}

// runInstall — исполняющая часть установки; вызывается с уже взятым замком ядра.
// Порядок: скачивание → распаковка → бэкап → замена. Проверка релиза внутри —
// тихая (checkLatest quiet): она не возвращает статус в idle посреди скачивания.
func (s *KernelService) runInstall(name string) error {
	fail := func(message string, err error) error {
		s.setFailed(name, message, "")
		return err
	}
	// failKind — сбой с кодом вида: фронтенд переводит его по error_kind.
	failKind := func(message, kind string, err error) error {
		s.setFailed(name, message, kind)
		return err
	}

	s.setStage(name, "downloading", KernelStageDownloading, "Downloading...")

	s.mu.Lock()
	k := s.kernels[name]
	if k == nil {
		s.mu.Unlock()
		return fmt.Errorf("kernel not found: %s", name)
	}
	s.resolveBinaryPath(k)
	binaryPath := k.BinaryPath
	latestVersion := k.LatestVersion
	s.mu.Unlock()

	// If latestVersion is unknown, check latest or fallback to current version
	// locally for reinstall without mutating kk.LatestVersion.
	var (
		checkErr        error
		overrideForSelf bool
	)
	if latestVersion == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		checkErr = s.checkLatest(ctx, name, true, false)
		cancel()
		s.mu.RLock()
		if kk := s.kernels[name]; kk != nil {
			latestVersion = kk.LatestVersion
			if latestVersion == "" && knownKernelVersion(kk.CurrentVersion) {
				cur := strings.TrimPrefix(kk.CurrentVersion, "v")
				if !isRollingBuild(cur) {
					latestVersion = cur
					overrideForSelf = true
				}
			}
		}
		s.mu.RUnlock()
	}
	// Версии нет: причина — сбой проверки релиза или отсутствие релиза канала,
	// а не архитектура (G5-WR02).
	if latestVersion == "" {
		s.mu.RLock()
		channel := s.kernels[name].Channel
		s.mu.RUnlock()
		if checkErr != nil {
			return failKind("Release lookup failed: "+checkErr.Error(), KernelErrorReleaseLookup, checkErr)
		}
		return failKind("No release found for channel "+channel, KernelErrorNoRelease,
			fmt.Errorf("no release found for channel %s", channel))
	}

	arch := kernelAssetArch(runtime.GOARCH)

	// Build a temporary KernelInfo for buildDownloadURL (only needs Name, Repo, LatestVersion, Channel)
	s.mu.RLock()
	snap := *s.kernels[name]
	s.mu.RUnlock()

	// На канале preview не допускаем скрытого отката при нажатии «Переустановить»,
	// если установленный SemVer уже выше latestVersion и обновления нет.
	if !overrideForSelf &&
		snap.Channel == "preview" &&
		!snap.HasUpdate &&
		knownKernelVersion(snap.CurrentVersion) &&
		isValidSemver(snap.CurrentVersion) &&
		isValidSemver(latestVersion) &&
		compareSemver(snap.CurrentVersion, latestVersion) > 0 {
		latestVersion = strings.TrimPrefix(snap.CurrentVersion, "v")
		overrideForSelf = true
	}

	snap.LatestVersion = latestVersion
	if overrideForSelf {
		snap.LatestTag = ""
		snap.cachedReleaseTag = ""
		snap.cachedReleaseAssets = nil
	}

	releaseTag := kernelReleaseTag(snap.Name, snap.LatestTag, snap.LatestVersion)
	if !isValidKernelReleaseTag(releaseTag) {
		return fail("Invalid release tag", fmt.Errorf("invalid release tag: %q", releaseTag))
	}

	downloadURL, filename := s.buildDownloadURL(&snap, arch)
	if downloadURL == "" {
		return failKind("Unsupported architecture: "+arch, KernelErrorUnsupportedArch, fmt.Errorf("unsupported architecture: %s", arch))
	}

	tempFile, actualHash, dlMsg, dlErr := s.downloadAndVerifyKernelArchive(&snap, filename, downloadURL)
	if dlErr != nil {
		return fail(dlMsg, dlErr)
	}
	defer os.Remove(tempFile) // Cleanup archive if extraction or early step exits

	// Extract if needed
	extractedPath := tempFile
	if strings.HasSuffix(filename, ".zip") {
		s.setStage(name, "installing", KernelStageExtracting, "Extracting...")
		extracted, err := s.extractZip(tempFile, name)
		if err != nil {
			return fail("Extract failed: "+err.Error(), err)
		}
		_ = os.Remove(tempFile)
		extractedPath = extracted
	} else if strings.HasSuffix(filename, ".gz") {
		s.setStage(name, "installing", KernelStageExtracting, "Extracting...")
		extracted, err := s.extractGz(tempFile)
		if err != nil {
			return fail("Extract failed: "+err.Error(), err)
		}
		_ = os.Remove(tempFile)
		extractedPath = extracted
	}
	_ = actualHash

	// Ensure extracted file is cleaned up if rename fails or it's not moved
	if extractedPath != tempFile {
		defer os.Remove(extractedPath)
	}

	s.setStage(name, "installing", KernelStageReplacing, "Replacing...")

	safeBinaryPath, err := sanitizeKernelPath(binaryPath)
	if err != nil {
		return fail("Invalid binary path: "+err.Error(), err)
	}

	// Итог считается до замены: был ли бинарник и какой версии.
	hadBinary, prevVersion := s.inspectInstalled(name, safeBinaryPath)

	// Бэкап прежнего бинарника. Не удался — замены нет: без копии откат невозможен.
	if hadBinary {
		if err := backupKernelBinary(name, safeBinaryPath, prevVersion); err != nil {
			return fail("Backup failed: "+err.Error(), err)
		}
	}

	// Make executable and replace
	safeExtracted, err := sanitizeKernelPath(extractedPath)
	if err != nil {
		return fail("Invalid extracted path: "+err.Error(), err)
	}
	if err := os.Chmod(safeExtracted, 0755); err != nil {
		return fail("Chmod failed: "+err.Error(), err)
	}

	// Atomic replace with pre-rename probe verification
	tempDest, err := sanitizeKernelPath(filepath.Join(filepath.Dir(safeBinaryPath), filepath.Base(safeBinaryPath)+".new"))
	if err != nil {
		return fail("Invalid temp dest path: "+err.Error(), err)
	}
	if err := moveKernelFile(safeExtracted, tempDest); err != nil {
		return fail("Replace failed: "+err.Error(), err)
	}
	if err := os.Chmod(tempDest, 0755); err != nil {
		_ = os.Remove(tempDest)
		return fail("Chmod failed: "+err.Error(), err)
	}
	if err := verifyKernelBinary(context.Background(), tempDest, name); err != nil {
		_ = os.Remove(tempDest)
		return fail("Binary verification failed: "+err.Error(), err)
	}
	if err := os.Rename(tempDest, safeBinaryPath); err != nil {
		// Rename в пределах каталога атомарен: при ошибке рабочее ядро не
		// тронуто, откатывать нечего — убрать только недоустановленный файл
		_ = os.Remove(tempDest)
		return fail("Replace failed: "+err.Error(), err)
	}

	if name == "mihomo" {
		s.ensureMihomoConfigDir()
	}

	// Версия нового бинарника определяется вне s.mu (может ждать конца операции XKeen),
	// пока статус остаётся на этапе «Replacing…»; итог записывается под s.mu.
	newVersion, newCache := s.probeInstalledVersion(name)
	if newVersion == "error" {
		if hadBinary {
			if rbErr := restoreKernelFromLatestBackup(name, safeBinaryPath); rbErr != nil {
				log.Printf("Kernel: auto-rollback after failed post-probe for %s failed: %v", utils.SanitizeLogInput(name), rbErr)
			}
		} else {
			_ = os.Remove(safeBinaryPath)
		}
		err := fmt.Errorf("installed %s binary failed post-install version probe", name)
		if warn := mipsleKernel49Warning(name); warn != "" {
			err = fmt.Errorf("%w (%s)", err, warn)
		}
		return fail("Binary verification failed: "+err.Error(), err)
	}
	s.mu.Lock()
	if kk := s.kernels[name]; kk != nil {
		s.setInstalledVersionLocked(kk, newVersion, newCache)
		var kind, message string
		switch {
		case !hadBinary:
			kind, message = KernelResultInstalled, versionMessage("Installed", "", kk.CurrentVersion)
		case knownKernelVersion(prevVersion) && prevVersion == kk.CurrentVersion:
			kind, message = KernelResultReinstalled, versionMessage("Reinstalled", "", kk.CurrentVersion)
		default:
			kind, message = KernelResultUpdated, versionMessage("Updated", "to", kk.CurrentVersion)
		}
		kk.Status = "done"
		kk.Stage = ""
		kk.ResultKind = kind
		kk.ResultVersion = kk.CurrentVersion
		kk.ErrorKind = ""
		kk.Message = message
	}
	s.mu.Unlock()

	return nil
}

// backupsKept — сколько последних бэкапов хранится на ядро.
const backupsKept = 3

// backupVersionMaxLen — предел длины версии в имени бэкапа.
const backupVersionMaxLen = 64

// backupVersionRe — допустимая версия в имени бэкапа: semver или alpha-<hex>,
// только символы [0-9A-Za-z.-]. Имя файла попадает в путь, поэтому всё прочее
// («error», «unknown», обход пути, произвольный текст) в него не пускается.
var backupVersionRe = regexp.MustCompile(`^(?:\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?|alpha-[0-9a-f]+)$`)

// validBackupVersion возвращает версию, если её можно записать в имя бэкапа, иначе "".
func validBackupVersion(v string) string {
	if len(v) > backupVersionMaxLen || !backupVersionRe.MatchString(v) {
		return ""
	}
	return v
}

// backupFileName — имя бэкапа `<ядро>.bak.<unix>[.<версия>]`. Версия — после
// десятизначной метки, поэтому порядок по метке не зависит от неё.
func backupFileName(kernel string, ts int64, version string) string {
	name := fmt.Sprintf("%s.bak.%d", kernel, ts)
	if v := validBackupVersion(version); v != "" {
		name += "." + v
	}
	return name
}

// parseBackupName разбирает имя бэкапа. Невалидная версия отбрасывается (файл
// остаётся бэкапом без версии); чужое ядро и нечисловая метка — ok=false.
func parseBackupName(fileName, kernel string) (ts int64, version string, ok bool) {
	prefix := kernel + ".bak."
	if !strings.HasPrefix(fileName, prefix) {
		return 0, "", false
	}
	tsPart, verPart := fileName[len(prefix):], ""
	if i := strings.IndexByte(tsPart, '.'); i >= 0 {
		tsPart, verPart = tsPart[:i], tsPart[i+1:]
	}
	if tsPart == "" || len(tsPart) > 18 {
		return 0, "", false
	}
	for _, r := range tsPart {
		if r < '0' || r > '9' {
			return 0, "", false
		}
	}
	ts, err := strconv.ParseInt(tsPart, 10, 64)
	if err != nil {
		return 0, "", false
	}
	return ts, validBackupVersion(verPart), true
}

// kernelBackup — бэкап ядра в каталоге .backup рядом с бинарником.
type kernelBackup struct {
	path    string
	version string
	ts      int64
}

// kernelBackups читает каталог .backup рядом с binaryPath, без exec. Учитываются
// только обычные файлы с корректно разобранным именем этого ядра. Порядок —
// от старых к новым (по метке, при равенстве — по имени).
func kernelBackups(name, binaryPath string) []kernelBackup {
	if binaryPath == "" {
		return nil
	}
	dir, err := sanitizeKernelPath(filepath.Join(filepath.Dir(binaryPath), ".backup"))
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var backups []kernelBackup
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		ts, version, ok := parseBackupName(e.Name(), name)
		if !ok {
			continue
		}
		path, err := sanitizeKernelPath(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		backups = append(backups, kernelBackup{path: path, version: version, ts: ts})
	}
	sort.Slice(backups, func(i, j int) bool {
		if backups[i].ts != backups[j].ts {
			return backups[i].ts < backups[j].ts
		}
		return backups[i].path < backups[j].path
	})
	return backups
}

// latestBackupEntry — самый новый бэкап ядра.
func latestBackupEntry(name, binaryPath string) (kernelBackup, bool) {
	backups := kernelBackups(name, binaryPath)
	if len(backups) == 0 {
		return kernelBackup{}, false
	}
	return backups[len(backups)-1], true
}

// latestBackup — путь и версия последнего бэкапа ядра (версия может быть пустой).
func latestBackup(name, binaryPath string) (path, version string, ok bool) {
	b, ok := latestBackupEntry(name, binaryPath)
	return b.path, b.version, ok
}

// inspectInstalled определяет, стоит ли бинарник ядра, и его версию. Версия — свежим
// запуском, в обход кеша: кеш мог пережить замену файла извне. Вызывается вне s.mu
// (только короткий RLock на копирование): определение версии ждёт конца операции XKeen.
// Версия — известная или "": «unknown» и «error» в бэкап не идут (validBackupVersion).
func (s *KernelService) inspectInstalled(name, safeBinaryPath string) (bool, string) {
	if _, err := os.Stat(safeBinaryPath); err != nil {
		return false, ""
	}
	s.mu.RLock()
	var probe KernelInfo
	if k := s.kernels[name]; k != nil {
		probe = *k
	}
	s.mu.RUnlock()
	probe.Name = name
	probe.BinaryPath = safeBinaryPath
	probe.verCache = &versionCache{}
	ver := s.detectVersion(&probe)
	if !knownKernelVersion(ver) {
		ver = ""
	}
	return true, ver
}

// backupKernelBinary копирует действующий бинарник в .backup рядом с ним: имя
// несёт версию (D-12), права копии — как у оригинала. Копия не создаётся, если
// последний бэкап уже той же известной версии. Хранятся backupsKept последних.
// Ошибка означает, что бинарник заменять нельзя. Вызывается под замком ядра.
func backupKernelBinary(name, safeBinaryPath, prevVersion string) error {
	version := validBackupVersion(prevVersion)
	last, hasLast := latestBackupEntry(name, safeBinaryPath)
	if hasLast && version != "" && last.version == version {
		return nil
	}
	backupDir, err := sanitizeKernelPath(filepath.Join(filepath.Dir(safeBinaryPath), ".backup"))
	if err != nil {
		return fmt.Errorf("invalid backup dir: %w", err)
	}
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		return fmt.Errorf("backup dir: %w", err)
	}
	// Метка строго растёт: две замены в одну секунду не должны смешать порядок.
	ts := time.Now().Unix()
	if hasLast && ts <= last.ts {
		ts = last.ts + 1
	}
	backupPath, err := sanitizeKernelPath(filepath.Join(backupDir, backupFileName(name, ts, version)))
	if err != nil {
		return fmt.Errorf("invalid backup path: %w", err)
	}
	if err := copyKernelFile(safeBinaryPath, backupPath); err != nil {
		return err
	}
	pruneBackups(name, safeBinaryPath, backupsKept)
	return nil
}

// Rollback восстанавливает бинарник из последнего бэкапа. Берёт тот же замок, что
// установка и загрузка файла (занят — ErrKernelBusy). Применённый бэкап
// расходуется: следующий откат идёт к более старой копии.
func (s *KernelService) Rollback(name string) error {
	name, err := canonicalKernelName(name)
	if err != nil {
		return err
	}
	s.mu.RLock()
	_, kernelExists := s.kernels[name]
	s.mu.RUnlock()
	if !kernelExists {
		return fmt.Errorf("kernel not found: %s", name)
	}

	// lockKernel делает TryLock(): при идущей установке — сразу ErrKernelBusy, без ожидания.
	release, err := s.lockKernel(name)
	if err != nil {
		return err
	}
	defer release()

	s.mu.Lock()
	k := s.kernels[name]
	s.resolveBinaryPath(k)
	binaryPath := k.BinaryPath
	s.mu.Unlock()

	backup, ok := latestBackupEntry(name, binaryPath)
	if !ok {
		return fmt.Errorf("no backup found for kernel %s", name)
	}

	safeBinaryPath, err := sanitizeKernelPath(binaryPath)
	if err != nil {
		return fmt.Errorf("invalid binary path: %w", err)
	}
	// Atomic replace
	tempDest, err := sanitizeKernelPath(filepath.Join(filepath.Dir(safeBinaryPath), filepath.Base(safeBinaryPath)+".new"))
	if err != nil {
		return err
	}
	if err := copyKernelFile(backup.path, tempDest); err != nil {
		_ = os.Remove(tempDest)
		return fmt.Errorf("copy backup: %w", err)
	}
	if err := os.Chmod(tempDest, 0755); err != nil {
		_ = os.Remove(tempDest)
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := os.Rename(tempDest, safeBinaryPath); err != nil {
		_ = os.Remove(tempDest)
		return fmt.Errorf("rename to target path: %w", err)
	}
	// Применённая копия израсходована: повторный откат не вернёт ту же версию.
	if err := os.Remove(backup.path); err != nil {
		log.Printf("Kernel: failed to remove applied backup %s: %v", utils.SanitizeLogInput(backup.path), err)
	}

	newVersion, newCache := s.probeInstalledVersion(name)
	s.mu.Lock()
	if kk := s.kernels[name]; kk != nil {
		s.setInstalledVersionLocked(kk, newVersion, newCache)
		kk.Status = "done"
		kk.Stage = ""
		kk.ResultKind = KernelResultRolledBack
		kk.ResultVersion = kk.CurrentVersion
		kk.ErrorKind = ""
		kk.Message = versionMessage("Rolled back", "to", kk.CurrentVersion)
	}
	s.mu.Unlock()

	return nil
}

// pruneBackups удаляет самые старые бэкапы ядра, оставляя keep последних. Порядок
// — по метке из имени, а не по строке имени: версия в имени его не определяет.
// Ошибки удаления логируются и не проваливают вызывающего.
func pruneBackups(name, binaryPath string, keep int) {
	backups := kernelBackups(name, binaryPath)
	if len(backups) <= keep {
		return
	}
	for _, old := range backups[:len(backups)-keep] {
		if err := os.Remove(old.path); err != nil {
			log.Printf("pruneBackups: failed to remove %s: %v", utils.SanitizeLogInput(old.path), err)
		}
	}
}

// kernelAssetArch переводит GOARCH панели в суффикс архитектуры релизных
// ассетов ядер. Роутеры Keenetic/Netcraze на MIPS не имеют FPU, поэтому для mips/mipsle
// выбираются softfloat-сборки.
func kernelAssetArch(goarch string) string {
	switch goarch {
	case "mipsle":
		return "mipsle-softfloat"
	case "mips":
		return "mips-softfloat"
	}
	return goarch
}

// zipPreferSoftfloat: на MIPS из архива Xray берётся xray_softfloat, если он есть.
var zipPreferSoftfloat = runtime.GOARCH == "mips" || runtime.GOARCH == "mipsle"

func kernelReleaseTag(name, latestTag, version string) string {
	if latestTag != "" {
		return latestTag
	}
	if name == "mihomo" && isRollingBuild(version) {
		return "Prerelease-Alpha"
	}
	return "v" + version
}

// isValidKernelReleaseTag проверяет тег релиза перед подстановкой в URL загрузки
// и GitHub API: запрещает пустую строку, обходы путей (/, \, ..), query/fragment
// (?, #), пробелы и управляющие/не-ASCII символы.
func isValidKernelReleaseTag(tag string) bool {
	if tag == "" || strings.Contains(tag, "..") {
		return false
	}
	for i := 0; i < len(tag); i++ {
		c := tag[i]
		if c <= 0x20 || c >= 0x7f {
			return false
		}
		switch c {
		case '/', '\\', '?', '#':
			return false
		}
	}
	return true
}

func (s *KernelService) buildDownloadURL(k *KernelInfo, arch string) (string, string) {
	version := k.LatestVersion
	if version == "" {
		return "", ""
	}

	// Тег релиза: у плавающих pre-release он свой, иначе "v"+версия
	releaseTag := kernelReleaseTag(k.Name, k.LatestTag, version)
	if !isValidKernelReleaseTag(releaseTag) {
		return "", ""
	}
	escapedTag := url.PathEscape(releaseTag)

	switch k.Name {
	case "xray":
		// Xray: Xray-linux-arm64-v8a.zip, Xray-linux-mips32le.zip or Xray-linux-mips32.zip
		// (MIPS-архивы содержат и xray, и xray_softfloat — выбор в extractZip)
		var file string
		switch arch {
		case "arm64":
			file = "Xray-linux-arm64-v8a.zip"
		case "mipsle-softfloat":
			file = "Xray-linux-mips32le.zip"
		case "mips-softfloat":
			file = "Xray-linux-mips32.zip"
		default:
			return "", ""
		}
		return fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", k.Repo, escapedTag, file), file

	case "mihomo":
		// Mihomo: mihomo-linux-arm64-v1.18.0.gz or mihomo-linux-mipsle-softfloat-v1.18.0.gz
		var file string
		switch arch {
		case "arm64", "mipsle-softfloat", "mips-softfloat":
			if isRollingBuild(version) {
				// Alpha: mihomo-linux-arm64-alpha-f103639.gz
				file = fmt.Sprintf("mihomo-linux-%s-%s.gz", arch, version)
			} else {
				file = fmt.Sprintf("mihomo-linux-%s-v%s.gz", arch, version)
			}
		default:
			return "", ""
		}
		return fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", k.Repo, escapedTag, file), file
	}

	return "", ""
}

const (
	// maxKernelArchiveBytes ограничивает размер скачиваемого архива ядра (100 МиБ).
	maxKernelArchiveBytes = 100 << 20
	// maxChecksumFileBytes ограничивает размер файла контрольных сумм (.dgst / checksums.txt, 1 МиБ).
	maxChecksumFileBytes = 1 << 20
)

func isHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// parseAssetDigest разбирает поле digest ассета GitHub Releases вида "sha256:<64hex>".
func parseAssetDigest(digest string) (hash string, present bool, valid bool) {
	d := strings.TrimSpace(digest)
	if d == "" {
		return "", false, false
	}
	algo, val, ok := strings.Cut(d, ":")
	if !ok || !strings.EqualFold(strings.TrimSpace(algo), "sha256") {
		return "", false, false
	}
	val = strings.TrimSpace(val)
	if !isHexSHA256(val) {
		return "", true, false
	}
	return strings.ToLower(val), true, true
}

// parseXrayDgst извлекает контрольную сумму из файла .dgst Xray-core (строка "SHA2-256= <64hex>").
func parseXrayDgst(data []byte) (string, error) {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "SHA2-256") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, "SHA2-256"))
		if !strings.HasPrefix(rest, "=") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(rest, "="))
		if fields := strings.Fields(val); len(fields) > 0 {
			val = fields[0]
		}
		if isHexSHA256(val) {
			return strings.ToLower(val), nil
		}
	}
	return "", errors.New("SHA2-256 entry not found in .dgst")
}

// parseChecksumsTxt извлекает SHA-256 целевого файла из checksums.txt Mihomo
// ("<64hex>  [./|*]<filename>").
func parseChecksumsTxt(data []byte, filename string) (string, error) {
	want := filepath.Base(filename)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || !isHexSHA256(fields[0]) {
			continue
		}
		token := strings.TrimPrefix(fields[1], "*")
		if filepath.Base(token) == want {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", fmt.Errorf("SHA-256 for %s not found in checksums.txt", want)
}

func safeHTTPSClient(timeout time.Duration) *http.Client {
	c := utils.SafeHTTPClient(timeout)
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if len(via) > 0 && strings.EqualFold(via[0].URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return errors.New("HTTPS downgrade redirect blocked")
		}
		return nil
	}
	return c
}

func isTrustedGitHubDownloadURL(rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "github.com" || h == "api.github.com" || strings.HasSuffix(h, ".githubusercontent.com")
}

func fetchLimitedBytes(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	client := safeHTTPSClient(15 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes limit", limit)
	}
	return data, nil
}

func (s *KernelService) fetchReleaseByTag(ctx context.Context, repo, tag string) (*githubKernelRelease, error) {
	if !isValidKernelReleaseTag(tag) {
		return nil, fmt.Errorf("invalid release tag: %q", tag)
	}
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/releases/tags/%s", repo, url.PathEscape(tag))
	client := safeHTTPSClient(15 * time.Second)
	data, status, err := utils.DefaultGitHubCache.Get(ctx, client, apiURL, false, githubReleaseBodyLimit)
	if err != nil {
		if status != 0 && status != http.StatusOK {
			return nil, fmt.Errorf("github release %s: HTTP %d", tag, status)
		}
		return nil, err
	}
	var rel githubKernelRelease
	if err := json.Unmarshal(data, &rel); err != nil {
		return nil, fmt.Errorf("github release %s: %w", tag, err)
	}
	return &rel, nil
}

func lookupDigestInReleaseAssets(assets []githubKernelAsset, filename string) (hash, checksumsURL string, found bool, err error) {
	for _, a := range assets {
		if a.Name == filename {
			if h, present, valid := parseAssetDigest(a.Digest); valid {
				return h, "", true, nil
			} else if present {
				return "", "", false, fmt.Errorf("invalid sha256 digest in GitHub release metadata for %s", filename)
			}
		}
		if a.Name == "checksums.txt" && isTrustedGitHubDownloadURL(a.BrowserDownloadURL) {
			checksumsURL = a.BrowserDownloadURL
		}
	}
	return "", checksumsURL, false, nil
}

func fallbackChecksumFileSHA256(ctx context.Context, snap *KernelInfo, tag, filename, downloadURL, checksumsURL string, releaseErr error) (string, error) {
	wrapFetchErr := func(label string, err error) error {
		if releaseErr != nil {
			return fmt.Errorf("release metadata failed (%v) and %s download failed: %w", releaseErr, label, err)
		}
		return fmt.Errorf("%s download failed: %w", label, err)
	}
	switch snap.Name {
	case "xray":
		data, err := fetchLimitedBytes(ctx, downloadURL+".dgst", maxChecksumFileBytes)
		if err != nil {
			return "", wrapFetchErr(".dgst", err)
		}
		hash, err := parseXrayDgst(data)
		if err != nil {
			return "", fmt.Errorf(".dgst parse failed: %w", err)
		}
		return hash, nil
	case "mihomo":
		if checksumsURL == "" {
			if !isValidKernelReleaseTag(tag) {
				return "", fmt.Errorf("invalid release tag: %q", tag)
			}
			checksumsURL = fmt.Sprintf("https://github.com/%s/releases/download/%s/checksums.txt", snap.Repo, url.PathEscape(tag))
		}
		data, err := fetchLimitedBytes(ctx, checksumsURL, maxChecksumFileBytes)
		if err != nil {
			return "", wrapFetchErr("checksums.txt", err)
		}
		hash, err := parseChecksumsTxt(data, filename)
		if err != nil {
			return "", fmt.Errorf("checksums.txt parse failed: %w", err)
		}
		return hash, nil
	default:
		return "", fmt.Errorf("checksum verification unsupported for kernel %s", snap.Name)
	}
}

// expectedAssetSHA256 получает ожидаемый SHA-256 архива ядра:
//  1. Приоритетно из assets[].digest ("sha256:<64hex>") кэшированного релиза или
//     GET /repos/{repo}/releases/tags/{tag};
//  2. Фолбэк при пустом digest (лимит 1 МиБ, таймаут контекста): для xray —
//     <downloadURL>.dgst ("SHA2-256= <64hex>"), для mihomo — checksums.txt того
//     же релиза.
func (s *KernelService) expectedAssetSHA256(ctx context.Context, snap *KernelInfo, tag, filename, downloadURL string) (string, error) {
	var (
		assets     []githubKernelAsset
		releaseErr error
	)
	if snap.cachedReleaseTag == tag && len(snap.cachedReleaseAssets) > 0 {
		assets = snap.cachedReleaseAssets
	} else if rel, err := s.fetchReleaseByTag(ctx, snap.Repo, tag); err != nil {
		releaseErr = err
	} else {
		assets = rel.Assets
	}

	hash, checksumsURL, found, err := lookupDigestInReleaseAssets(assets, filename)
	if err != nil || found {
		return hash, err
	}
	return fallbackChecksumFileSHA256(ctx, snap, tag, filename, downloadURL, checksumsURL, releaseErr)
}

func (s *KernelService) downloadAndVerifyKernelArchive(snap *KernelInfo, filename, downloadURL string) (tempPath, actualHash, failMsg string, err error) {
	releaseTag := kernelReleaseTag(snap.Name, snap.LatestTag, snap.LatestVersion)
	verifyCtx, verifyCancel := context.WithTimeout(context.Background(), 30*time.Second)
	expectedHash, hashErr := s.expectedAssetSHA256(verifyCtx, snap, releaseTag, filename, downloadURL)
	verifyCancel()
	if hashErr != nil {
		return "", "", "Checksum lookup failed: " + hashErr.Error(), hashErr
	}

	ext := filepath.Ext(filename)
	tmp, tmpErr := os.CreateTemp(os.TempDir(), fmt.Sprintf("kernel-dl-%s-*%s", snap.Name, ext))
	if tmpErr != nil {
		return "", "", "Temp file error: " + tmpErr.Error(), tmpErr
	}
	tempPath = tmp.Name()
	_ = tmp.Close()

	actualHash, dlErr := s.downloadFileWithSHA256(context.Background(), downloadURL, tempPath)
	if dlErr != nil {
		_ = os.Remove(tempPath)
		return "", "", "Download failed: " + dlErr.Error(), dlErr
	}
	if subtle.ConstantTimeCompare([]byte(strings.ToLower(actualHash)), []byte(strings.ToLower(expectedHash))) != 1 {
		_ = os.Remove(tempPath)
		mismatch := fmt.Errorf("SHA-256 mismatch for %s: expected %s, got %s", filename, expectedHash, actualHash)
		return "", "", "Checksum verification failed: " + mismatch.Error(), mismatch
	}
	return tempPath, actualHash, "", nil
}

func (s *KernelService) downloadFileWithSHA256(ctx context.Context, rawURL, filePath string) (string, error) {
	client := safeHTTPSClient(120 * time.Second)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	safePath, err := sanitizeKernelPath(filePath)
	if err != nil {
		return "", err
	}
	out, err := os.OpenFile(safePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}

	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, h), io.LimitReader(resp.Body, maxKernelArchiveBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(safePath)
		return "", copyErr
	}
	if n > maxKernelArchiveBytes {
		_ = os.Remove(safePath)
		return "", fmt.Errorf("downloaded archive exceeds %d MiB limit", maxKernelArchiveBytes>>20)
	}
	if closeErr != nil {
		_ = os.Remove(safePath)
		return "", closeErr
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// maxKernelExtractBytes caps the size of decompressed kernel binaries (100 MB).
const maxKernelExtractBytes = 100 * 1024 * 1024

func extractStreamToTemp(prefix string, src io.Reader) (string, error) {
	out, err := os.CreateTemp(os.TempDir(), "kernel-extract-"+prefix+"-*")
	if err != nil {
		return "", err
	}
	outPath := out.Name()
	n, copyErr := io.Copy(out, io.LimitReader(src, maxKernelExtractBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(outPath)
		return "", copyErr
	}
	if n > maxKernelExtractBytes {
		_ = os.Remove(outPath)
		return "", fmt.Errorf("extracted binary exceeds %d MiB limit", maxKernelExtractBytes>>20)
	}
	if closeErr != nil {
		_ = os.Remove(outPath)
		return "", closeErr
	}
	return sanitizeKernelPath(outPath)
}

func (s *KernelService) extractZip(zipPath, binaryName string) (string, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", err
	}
	defer r.Close()

	var match *zip.File
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		baseName := filepath.Base(f.Name)
		if zipPreferSoftfloat && baseName == binaryName+"_softfloat" {
			match = f
			break
		}
		if match == nil && (f.Name == binaryName || f.Name == binaryName+"-linux-"+runtime.GOARCH ||
			baseName == binaryName || strings.HasPrefix(baseName, binaryName+"-linux-")) {
			match = f
		}
	}

	if match == nil {
		return "", fmt.Errorf("binary not found in archive")
	}

	rc, err := match.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()

	return extractStreamToTemp(binaryName, rc)
}

func (s *KernelService) extractGz(gzPath string) (string, error) {
	f, err := os.Open(gzPath)
	if err != nil {
		return "", err
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	defer gr.Close()

	return extractStreamToTemp("gz", gr)
}

func isELF(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return magic == [4]byte{0x7f, 'E', 'L', 'F'}
}

func copyKernelFile(src, dst string) (err error) {
	safeSrc, err := sanitizeKernelPath(src)
	if err != nil {
		return fmt.Errorf("invalid src path: %w", err)
	}
	safeDst, err := sanitizeKernelPath(dst)
	if err != nil {
		return fmt.Errorf("invalid dst path: %w", err)
	}

	s, err := os.Open(safeSrc)
	if err != nil {
		return err
	}
	defer s.Close()

	info, err := s.Stat()
	if err != nil {
		return err
	}
	// Те же проверки, что и в sanitizeKernelPath, повторены на месте записи:
	// статический анализатор не переносит гарантию через границу функции, а
	// запись — самая опасная операция. Порядок: «..», набор символов, корень.
	if strings.Contains(safeDst, "..") || !kernelPathRegex.MatchString(safeDst) {
		return fmt.Errorf("invalid dst path: %s", safeDst)
	}
	if !strings.HasPrefix(safeDst, "/opt/sbin/") && !strings.HasPrefix(safeDst, "/opt/bin/") &&
		!strings.HasPrefix(safeDst, "/opt/etc/") && !strings.HasPrefix(safeDst, os.TempDir()+"/") {
		return fmt.Errorf("invalid dst path: %s is outside allowed directories", safeDst)
	}
	// Права источника (в т.ч. бит исполнения) переносятся на копию: иначе
	// os.Create дал бы 0666 и скопированное ядро не запустилось бы
	d, err := os.OpenFile(safeDst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
	if err != nil {
		return err
	}
	// Ошибка Close записываемого файла означает недописанную копию ядра —
	// её нельзя терять, иначе moveKernelFile удалит исходник
	defer func() {
		if cerr := d.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	if _, err := io.Copy(d, s); err != nil {
		return err
	}
	if err := d.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	return d.Sync()
}

// moveKernelFile переносит файл: rename, а если источник на другой файловой
// системе (/tmp — tmpfs, /opt — накопитель на роутере) — копирование.
func moveKernelFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyKernelFile(src, dst); err != nil {
		return err
	}
	return os.Remove(src)
}

// kernelUploadMaxBytes — предел загружаемого ядра или архива с ним.
const kernelUploadMaxBytes = 100 << 20

// UploadBinary saves an uploaded kernel binary or archive (.zip/.gz) to the router,
// validates that it is a valid Linux ELF executable, creates a backup of the current binary,
// and replaces the kernel binary atomically.
func (s *KernelService) UploadBinary(requestedName string, src io.Reader, filename string) error {
	name, err := canonicalKernelName(requestedName)
	if err != nil {
		return err
	}

	s.mu.RLock()
	k, kernelExists := s.kernels[name]
	s.mu.RUnlock()
	if !kernelExists {
		return fmt.Errorf("kernel not found: %s", name)
	}

	release, err := s.lockKernel(name)
	if err != nil {
		return err
	}
	defer release()

	s.mu.Lock()
	s.resolveBinaryPath(k)
	binaryPath := k.BinaryPath
	s.mu.Unlock()

	// Create temp file for upload streaming
	tempFile, err := os.CreateTemp(os.TempDir(), fmt.Sprintf("upload-%s-*.tmp", name))
	if err != nil {
		return fmt.Errorf("failed to create temp upload file: %w", err)
	}
	tempUploadPath := tempFile.Name()
	defer os.Remove(tempUploadPath)

	// Лимит проверяется явно: молча обрезанный файл с заголовком ELF
	// прошёл бы проверку isELF и встал бы ядром, которое не запустится
	n, err := io.Copy(tempFile, io.LimitReader(src, kernelUploadMaxBytes+1))
	_ = tempFile.Close()
	if err != nil {
		return fmt.Errorf("failed to save upload: %w", err)
	}
	if n > kernelUploadMaxBytes {
		return fmt.Errorf("uploaded file exceeds %d MB", kernelUploadMaxBytes>>20)
	}

	extractedPath := tempUploadPath
	lowerFilename := strings.ToLower(filename)
	if strings.HasSuffix(lowerFilename, ".zip") {
		extracted, err := s.extractZip(tempUploadPath, name)
		if err != nil {
			return fmt.Errorf("extract zip failed: %w", err)
		}
		_ = os.Remove(tempUploadPath)
		extractedPath = extracted
		defer os.Remove(extractedPath)
	} else if strings.HasSuffix(lowerFilename, ".gz") {
		extracted, err := s.extractGz(tempUploadPath)
		if err != nil {
			return fmt.Errorf("extract gz failed: %w", err)
		}
		_ = os.Remove(tempUploadPath)
		extractedPath = extracted
		defer os.Remove(extractedPath)
	}

	// Validate that extractedPath is a Linux ELF binary
	if !isELF(extractedPath) {
		return fmt.Errorf("uploaded file is not a valid Linux ELF binary")
	}

	safeBinaryPath, err := sanitizeKernelPath(binaryPath)
	if err != nil {
		return fmt.Errorf("invalid binary path: %w", err)
	}

	// Backup current binary if exists. Ошибка копирования прерывает замену: без
	// копии откат невозможен (так же, как при установке).
	hadBinary, prevVersion := s.inspectInstalled(name, safeBinaryPath)
	if hadBinary {
		if err := backupKernelBinary(name, safeBinaryPath, prevVersion); err != nil {
			return fmt.Errorf("backup failed: %w", err)
		}
	}

	safeExtracted, err := sanitizeKernelPath(extractedPath)
	if err != nil {
		return fmt.Errorf("invalid extracted path: %w", err)
	}
	if err := os.Chmod(safeExtracted, 0755); err != nil {
		return fmt.Errorf("chmod failed: %w", err)
	}

	// Atomic replace with pre-rename probe verification
	tempDest, err := sanitizeKernelPath(filepath.Join(filepath.Dir(binaryPath), filepath.Base(binaryPath)+".new"))
	if err != nil {
		return err
	}
	if err := moveKernelFile(safeExtracted, tempDest); err != nil {
		return fmt.Errorf("replace failed: %w", err)
	}
	if err := os.Chmod(tempDest, 0755); err != nil {
		_ = os.Remove(tempDest)
		return fmt.Errorf("chmod failed: %w", err)
	}
	if err := verifyKernelBinary(context.Background(), tempDest, name); err != nil {
		_ = os.Remove(tempDest)
		return fmt.Errorf("binary verification failed: %w", err)
	}
	if err := os.Rename(tempDest, safeBinaryPath); err != nil {
		// Рабочее ядро не тронуто (rename атомарен) — убрать только .new
		_ = os.Remove(tempDest)
		return fmt.Errorf("final replace failed: %w", err)
	}

	if name == "mihomo" {
		s.ensureMihomoConfigDir()
	}

	newVersion, newCache := s.probeInstalledVersion(name)
	if newVersion == "error" {
		if hadBinary {
			if rbErr := restoreKernelFromLatestBackup(name, safeBinaryPath); rbErr != nil {
				log.Printf("Kernel: auto-rollback after failed upload post-probe for %s failed: %v", utils.SanitizeLogInput(name), rbErr)
			}
		} else {
			_ = os.Remove(safeBinaryPath)
		}
		err := fmt.Errorf("uploaded %s binary failed post-install version probe", name)
		if warn := mipsleKernel49Warning(name); warn != "" {
			err = fmt.Errorf("%w (%s)", err, warn)
		}
		return err
	}
	s.mu.Lock()
	if kk := s.kernels[name]; kk != nil {
		s.setInstalledVersionLocked(kk, newVersion, newCache)
		kk.Status = "done"
		kk.Stage = ""
		kk.ResultKind = KernelResultUploaded
		kk.ResultVersion = kk.CurrentVersion
		kk.ErrorKind = ""
		kk.Message = versionMessage("Uploaded", "", kk.CurrentVersion)
	}
	s.mu.Unlock()

	return nil
}
