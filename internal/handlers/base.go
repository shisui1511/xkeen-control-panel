package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/config"
	"github.com/shisui1511/xkeen-control-panel/internal/i18n"
	"github.com/shisui1511/xkeen-control-panel/internal/server"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/assets"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/cores"
	"github.com/shisui1511/xkeen-control-panel/internal/services/dnstakeover"
	"github.com/shisui1511/xkeen-control-panel/internal/services/geodata"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routerprofile"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routing"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routing/lists"
	"github.com/shisui1511/xkeen-control-panel/internal/services/setupwizard"
	"github.com/shisui1511/xkeen-control-panel/internal/services/sources"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

type API struct {
	cfg *config.Config
	// logsRescanInterval — период проверки новых файлов в запасном потоке
	// логов; ноль — defaultLogsRescanInterval
	logsRescanInterval  time.Duration
	srv                 *server.Server
	xkeenSvc            *services.XKeenService
	mihomoSvc           *services.MihomoService
	configSvc           *services.ConfigService
	kernelSvc           *services.KernelService
	kernelApplier       *services.KernelApplier
	kernelSwitcher      *services.KernelSwitcher
	networkSvc          *services.NetworkToolsService
	xkeenSettingsSvc    *services.XKeenSettingsService
	xkeenFlagsSvc       *services.XKeenFlagsService
	mihomoProfileSvc    *services.MihomoProfileService
	xrayAccessLogSvc    *services.XrayAccessLogService
	trafficQuotaSvc     *services.TrafficQuotaService
	limitsSvc           *services.LimitsService
	routerProfileSvc    *routerprofile.Service
	watchdogSvc         *services.WatchdogService
	xkeenStatus         *services.XKeenStatusCache
	updateScheduler     *UpdateScheduler
	xrayGRPCSvc         *services.XrayGRPCService
	snapshotSvc         *services.SnapshotService
	consoleSvc          *services.ConsoleService
	ptySvc              *services.PTYService
	xkeenInstaller      *services.XKeenInstaller
	templateSvc         *services.TemplateService
	logDispatcher       *services.LogDispatcher
	routeTracerSvc      *services.RouteTracerService
	clientResolver      *services.ClientResolver
	assetsSvc           *assets.AssetsService
	pathVal             *utils.PathValidator
	xrayNames           *utils.RootNameValidator // имена не латиницей в корне каталога Xray
	delayGuard          *DelayGuard
	configValCache      bool
	configValCacheTime  time.Time
	configValCacheMutex sync.Mutex
	capsCache           interface{}
	capsCacheTime       time.Time
	capsCacheMutex      sync.Mutex
	sslDaysCache        int
	sslDaysCacheTime    time.Time
	sslDaysCacheMutex   sync.Mutex
	lastRestartLogger   time.Time
	restartLoggerMutex  sync.Mutex

	// lifecycleMu — одна операция жизненного цикла ядра за раз. Один замок на все
	// пути «перезапустить ядро»: ServiceControl (start, stop, restart,
	// switch_kernel, apply) и обходные обработчики (gRPC-мониторинг Xray,
	// снимки, профили Mihomo, миграция сокета, DNS-перехват) берут его через
	// tryLifecycleLock (занят — 409 kernel_op_in_progress); KernelApplier.Apply
	// для фоновых вызывающих (подписки) ждёт его блокирующе.
	lifecycleMu sync.Mutex

	// configLayer — слой «Конфигурация» (D-01); nil, пока main.go его не подключил.
	configLayer *configlayer.Layer
	// sources — сервис источников (подписки и «Мои узлы»); nil, пока main.go его
	// не подключил: маршруты /api/configlayer/sources* отвечают 404.
	sources *sources.Service
	// routing — сервис маршрутизации (группы, правила, владение); nil, пока
	// main.go его не подключил: маршруты /api/configlayer/routing* отвечают 404.
	routing *routing.Service
	// ping — общий раннер пинга страницы «Прокси»; жизненным циклом владеет main.go.
	ping  *proxyping.Runner
	speed *speedtest.Service
	// cores — сервис секций ядер (владение, форма и «Дополнительно», пресеты); nil,
	// пока main.go его не подключил: маршруты /api/configlayer/cores* отвечают 404.
	cores *cores.Service
	// dns — служба перехвата DNS роутера; nil, пока main.go её не подключил:
	// маршруты /api/configlayer/dns* отвечают 404.
	dns *dnstakeover.Service
	// wizard — служба мастера первого запуска; nil, пока main.go её не подключил:
	// маршруты /api/configlayer/wizard* отвечают 404.
	wizard *setupwizard.Service
	// geodata — менеджер geodata XKeen (источники, обновление баз, расписание); nil,
	// пока main.go его не подключил: маршруты /api/configlayer/geodata* отвечают 404.
	geodata *geodata.Service
	// geodataIndex — индекс dat-файлов каталога XKeen для инспектора тегов и поиска.
	geodataIndex *lists.Index
	// stopAllFn — единая LIFO-остановка всех фоновых сервисов (передаётся из main.go)
	// для вызова в restartProcess строго до запуска нового процесса.
	stopAllFn func()
	// logFlushFn — синхронная дозапись буфера AsyncWriter перед os.Exit (WR-06).
	logFlushFn func()
}

func NewAPI(cfg *config.Config, srv *server.Server) *API {
	loadLastUpdateResult(cfg.DataDir)
	assetsSvc := assets.NewService(cfg.DataDir)
	pathVal := utils.NewPathValidator(cfg.AllowedRoots)
	return &API{
		cfg:            cfg,
		srv:            srv,
		xkeenSvc:       services.NewXKeenService(cfg.XKeenBinary, cfg.DataDir),
		mihomoSvc:      services.NewMihomoService(cfg.MihomoBinary, cfg.XKeenBinary, cfg.MihomoConfigDir),
		configSvc:      services.NewConfigService(cfg.XRayConfigDir, cfg.AllowedRoots, cfg.DataDir, cfg.XRayConfigDir, cfg.MihomoConfigDir),
		clientResolver: services.NewClientResolver(),
		assetsSvc:      assetsSvc,
		pathVal:        pathVal,
		xrayNames:      utils.NewRootNameValidator(cfg.XRayConfigDir, pathVal),
		delayGuard:     NewDelayGuard(32, 15*time.Second),
	}
}

func (a *API) SetTrafficQuotaService(svc *services.TrafficQuotaService) {
	a.trafficQuotaSvc = svc
}

// SetLimitsService подключает службу лимитов трафика (маршруты /api/traffic/limits*).
func (a *API) SetLimitsService(svc *services.LimitsService) {
	a.limitsSvc = svc
}

func (a *API) SetWatchdogService(svc *services.WatchdogService) {
	a.watchdogSvc = svc
}

// SetXKeenStatusCache подключает кэш статуса XKeen; создаётся и останавливается в main.
func (a *API) SetXKeenStatusCache(c *services.XKeenStatusCache) {
	a.xkeenStatus = c
}

// xkeenStatusSnapshot — последнее известное состояние XKeen. Без кэша (тестовые
// сборки API) делает один прямой опрос: это запасной путь, а не ленивая
// инициализация сервиса.
func (a *API) xkeenStatusSnapshot() services.XKeenStatusSnapshot {
	if a.xkeenStatus != nil {
		return a.xkeenStatus.Snapshot()
	}
	if a.xkeenSvc == nil {
		return services.XKeenStatusSnapshot{Stale: true}
	}
	out, err := a.xkeenSvc.Status()
	if err != nil {
		return services.XKeenStatusSnapshot{Stale: true, LastErr: err.Error()}
	}
	return services.XKeenStatusSnapshot{Raw: out, UpdatedAt: time.Now()}
}

// xkeenStatusAge — возраст снимка по часам кэша (или системным без кэша).
func (a *API) xkeenStatusAge(snap services.XKeenStatusSnapshot) (int, bool) {
	if a.xkeenStatus != nil {
		return a.xkeenStatus.AgeSeconds(snap)
	}
	return snap.AgeSeconds(time.Now())
}

// xkeenVersion — версия XKeen из кэша (без запуска xkeen на запросе);
// без кэша — прямое чтение `xkeen -v`.
func (a *API) xkeenVersion() string {
	if a.xkeenStatus != nil {
		if v := a.xkeenStatus.Snapshot().Version; v != "" {
			return v
		}
		return "unknown"
	}
	return a.xkeenSvc.GetVersion()
}

// invalidateXKeenVersion помечает устаревшими статус и версию XKeen
// (после установщика XKeen); nil-безопасно.
func (a *API) invalidateXKeenVersion() {
	if a.xkeenStatus != nil {
		a.xkeenStatus.InvalidateVersion()
	}
}

// invalidateXKeenStatus помечает кэш статуса устаревшим (nil-безопасно).
func (a *API) invalidateXKeenStatus() {
	if a.xkeenStatus != nil {
		a.xkeenStatus.Invalidate()
	}
}

// refreshXKeenStatus — внеочередной опрос кэша статуса: ждёт его завершения или
// ctx. Без кэша ничего не делает (прямой Status() здесь не нужен).
func (a *API) refreshXKeenStatus(ctx context.Context) {
	if a.xkeenStatus != nil {
		a.xkeenStatus.RefreshNow(ctx)
	}
}

func (a *API) SetXrayGRPCService(svc *services.XrayGRPCService) {
	a.xrayGRPCSvc = svc
}

func (a *API) SetSnapshotService(svc *services.SnapshotService) {
	a.snapshotSvc = svc
}

func (a *API) SetConsoleService(svc *services.ConsoleService) {
	a.consoleSvc = svc
}

func (a *API) SetPTYService(svc *services.PTYService) {
	a.ptySvc = svc
}

func (a *API) SetXKeenInstaller(svc *services.XKeenInstaller) {
	a.xkeenInstaller = svc
}

func (a *API) SetTemplateService(svc *services.TemplateService) {
	a.templateSvc = svc
}

func (a *API) SetLogDispatcher(svc *services.LogDispatcher) {
	a.logDispatcher = svc
}

func (a *API) SetRouteTracerService(svc *services.RouteTracerService) {
	a.routeTracerSvc = svc
}

func (a *API) MihomoService() *services.MihomoService {
	return a.mihomoSvc
}

func (a *API) XKeenService() *services.XKeenService {
	return a.xkeenSvc
}

func (a *API) SetKernelService(svc *services.KernelService) {
	a.kernelSvc = svc
	// Применение конфигурации решает по статусам ядер: собираем его здесь, при
	// старте, а не лениво в обработчике.
	if svc == nil {
		a.kernelApplier = nil
		a.kernelSwitcher = nil
		return
	}
	// Запасные источники активного ядра (когда процессов ядер нет): свежий снимок
	// статуса XKeen и name_client init-скрипта.
	svc.SetActiveFallbacks(a.freshKernelStatusRaw, a.configuredKernel)
	a.kernelApplier = services.NewKernelApplier(svc, a.xkeenSvc).WithLifecycleLock(&a.lifecycleMu)
	a.kernelSwitcher = services.NewKernelSwitcher(svc)
}

// SetConfigLayer подключает слой «Конфигурация»; создаётся, запускается и
// останавливается в main.go.
func (a *API) SetConfigLayer(l *configlayer.Layer) {
	a.configLayer = l
}

// SetSourcesService подключает сервис источников; создаётся, запускается и
// останавливается в main.go.
func (a *API) SetSourcesService(s *sources.Service) {
	a.sources = s
}

// SetRoutingService подключает сервис маршрутизации; создаётся, запускается и
// останавливается в main.go.
func (a *API) SetRoutingService(s *routing.Service) {
	a.routing = s
}

// SetPingRunner подключает раннер, созданный и запущенный в main.go.
func (a *API) SetPingRunner(r *proxyping.Runner) {
	a.ping = r
}

func (a *API) SetSpeedtest(s *speedtest.Service) { a.speed = s }

// SetCoresService подключает сервис секций ядер; создаётся, запускается и
// останавливается в main.go.
func (a *API) SetCoresService(s *cores.Service) {
	a.cores = s
}

// SetDNSTakeoverService подключает службу перехвата DNS; создаётся, запускается
// и останавливается в main.go.
func (a *API) SetDNSTakeoverService(s *dnstakeover.Service) {
	a.dns = s
}

// SetGeodataService подключает менеджер geodata и индекс dat-файлов; создаются,
// запускаются и останавливаются в main.go.
func (a *API) SetGeodataService(s *geodata.Service, ix *lists.Index) {
	a.geodata = s
	a.geodataIndex = ix
}

// LifecycleLock — тот же замок жизненного цикла ядра, что берут обработчики и
// KernelApplier; main.go отдаёт его слою (Options.Lifecycle). Порядок замков в
// слое: applyMu, затем lifecycleMu.
func (a *API) LifecycleLock() *sync.Mutex {
	return &a.lifecycleMu
}

// tryLifecycleLock берёт замок жизненного цикла без ожидания. Занят — пишет 409
// kernel_op_in_progress и возвращает false; при успехе вызывающий делает
// `defer a.lifecycleMu.Unlock()`.
func (a *API) tryLifecycleLock(w http.ResponseWriter, r *http.Request) bool {
	if !a.lifecycleMu.TryLock() {
		JSONErrorCode(w, http.StatusConflict, "kernel_op_in_progress", a.t(r, "kernel.op_in_progress"))
		return false
	}
	return true
}

// freshKernelStatusRaw — текст `xkeen -status` и его свежесть. Устаревший снимок
// (после switch_kernel или при зависшем опросе) хранит прежнее ядро и за факт не
// принимается.
func (a *API) freshKernelStatusRaw() (string, bool) {
	if a.xkeenSvc == nil {
		return "", false
	}
	snap := a.xkeenStatusSnapshot()
	return snap.Raw, !snap.Stale && snap.Raw != ""
}

// configuredKernel — ядро из name_client init-скрипта XKeen; nil-безопасно.
func (a *API) configuredKernel() string {
	if a.xkeenSvc == nil {
		return ""
	}
	return a.xkeenSvc.ConfiguredKernel()
}

// activeKernelState — единое определение активного ядра для обработчиков.
// Без kernelSvc (тестовые сборки API) процессов нет: решают запасные источники.
func (a *API) activeKernelState() services.ActiveKernelState {
	if a.kernelSvc != nil {
		return a.kernelSvc.ActiveState()
	}
	return services.ResolveActiveState(nil, a.freshKernelStatusRaw, a.configuredKernel)
}

// KernelApplier — общий исполнитель «применить конфиг к ядру»; nil до
// SetKernelService.
func (a *API) KernelApplier() *services.KernelApplier {
	return a.kernelApplier
}

func (a *API) SetNetworkToolsService(svc *services.NetworkToolsService) {
	a.networkSvc = svc
}

// SetStopAllFunc подключает единый LIFO-стек остановки сервисов из main.go.
func (a *API) SetStopAllFunc(fn func()) {
	a.stopAllFn = fn
}

// SetLogFlushFunc подключает функцию сброса буфера журнала перед os.Exit.
func (a *API) SetLogFlushFunc(fn func()) {
	a.logFlushFn = fn
}

// stopAll останавливает все фоновые сервисы панели, если стек подключён.
func (a *API) stopAll() {
	if a.stopAllFn != nil {
		a.stopAllFn()
	}
}

// flushLogs сбрасывает буфер журнала на диск, если флашер подключён.
func (a *API) flushLogs() {
	if a.logFlushFn != nil {
		a.logFlushFn()
	}
}

func (a *API) ClearCapabilitiesCache() {
	a.capsCacheMutex.Lock()
	defer a.capsCacheMutex.Unlock()
	a.capsCache = nil
	// Вместе с capabilities сбрасывается и кэш активного ядра.
	if a.kernelSvc != nil {
		a.kernelSvc.InvalidateActiveState()
	}
}

// ResolveMihomoSecret возвращает секрет Clash API: сначала из конфига панели,
// при его отсутствии — fallback на secret из config.yaml Mihomo (ParseConfig).
// Используется всеми потребителями Clash API.
func (a *API) ResolveMihomoSecret() string {
	secret := a.cfg.MihomoSecret
	if secret == "" && a.mihomoSvc != nil {
		if _, parsedSecret, err := a.mihomoSvc.ParseConfig(); err == nil && parsedSecret != "" {
			secret = parsedSecret
		}
	}
	return secret
}

func (a *API) t(r *http.Request, key string) string {
	return i18n.T(i18n.LangFromContext(r.Context()), key)
}

func (a *API) jsonResponse(w http.ResponseWriter, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (a *API) errorResponse(w http.ResponseWriter, message string, status int) {
	JSONError(w, status, message)
}

// setupXrayCmdEnv configures XRAY_LOCATION_ASSET environment variable for xray -test commands
// to ensure Xray can find geodata (.dat) files during syntax validation.
func setupXrayCmdEnv(cmd *exec.Cmd, configDir string) {
	cmd.Env = utils.XrayAssetEnv(os.Environ(), configDir)
}

// runSanitizedXrayDirTest копирует *.json верхнего уровня из configDir во
// временное зеркало, санитизирует пути log.access и log.error на "none"
// (SanitizeXrayMirrorLogs) и выполняет `xray run -test -confdir <tmp>`, чтобы
// проверка конфигурации Xray >= 26.11.9 никогда не создавала файлы логов на ФС.
func runSanitizedXrayDirTest(ctx context.Context, xrayBin, configDir string) (string, error) {
	tmpDir, err := os.MkdirTemp("", "xcp-xray-chk-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)

	entries, err := os.ReadDir(configDir)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, fileErr := os.ReadFile(filepath.Join(configDir, entry.Name()))
		if fileErr != nil {
			if errors.Is(fileErr, os.ErrNotExist) {
				continue
			}
			return "", fileErr
		}
		if writeErr := os.WriteFile(filepath.Join(tmpDir, entry.Name()), data, 0o600); writeErr != nil {
			return "", writeErr
		}
	}
	if err := services.SanitizeXrayMirrorLogs(tmpDir); err != nil {
		return "", err
	}

	cmd := exec.CommandContext(ctx, xrayBin, "run", "-test", "-confdir", tmpDir)
	setupXrayCmdEnv(cmd, configDir)
	cmd.WaitDelay = configlayer.ValidateWaitDelay
	out, runErr := cmd.CombinedOutput()
	return strings.ReplaceAll(string(out), tmpDir, configDir), runErr
}
