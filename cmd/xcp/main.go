package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	xkeencontrolpanel "github.com/shisui1511/xkeen-control-panel"
	"github.com/shisui1511/xkeen-control-panel/internal/config"
	"github.com/shisui1511/xkeen-control-panel/internal/handlers"
	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/rtenv"
	"github.com/shisui1511/xkeen-control-panel/internal/server"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/cores"
	"github.com/shisui1511/xkeen-control-panel/internal/services/dnstakeover"
	"github.com/shisui1511/xkeen-control-panel/internal/services/geodata"
	"github.com/shisui1511/xkeen-control-panel/internal/services/legacyarchive"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routerprofile"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routing"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routing/lists"
	"github.com/shisui1511/xkeen-control-panel/internal/services/setupwizard"
	"github.com/shisui1511/xkeen-control-panel/internal/services/sources"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

var (
	Version           = "dev"
	configPath        = flag.String("config", "/opt/etc/xcp/config.json", "Path to config file")
	resetPasswordFlag = flag.Bool("reset-password", false, "Reset the admin password from the router (SSH), no restart required")
	passwordStdinFlag = flag.Bool("password-stdin", false, "Read the new password from the first line of stdin (for scripts), requires --reset-password")
	setupCodeFlag     = flag.Bool("setup-code", false, "Print the current first-run setup code (only while no password is set)")
)

// resolveBinaryPath возвращает путь к исполняемому файлу из настроек: в config.json
// бывает имя без каталога («xkeen»), для которого os.Stat относительно рабочего каталога
// файла не находит. Имя без каталога ищется в PATH, остальное возвращается как есть.
func resolveBinaryPath(path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	if found, err := exec.LookPath(path); err == nil {
		return found
	}
	return path
}

func main() {
	// Handle version flag before flag.Parse
	for _, arg := range os.Args[1:] {
		if arg == "-v" || arg == "-version" || arg == "--version" {
			fmt.Println(Version)
			os.Exit(0)
		}
	}

	flag.Usage = func() { printUsage(os.Stderr) }
	flag.Parse()

	// Keenetic/Netcraze firmware keeps the timezone as a POSIX string Go cannot read on its own;
	// without this every schedule and timestamp runs in UTC. Applied before the CLI modes
	// below too: --reset-password appends to the same xcp.log as the daemon.
	appliedTZ := utils.ApplySystemTimezone()

	// --reset-password/--setup-code (134-10) — CLI-режимы, работающие с
	// config.json напрямую, без запуска демона панели вообще. Обрабатываются
	// сразу после flag.Parse(), до любой инициализации демона (лог-файл,
	// sysctl, фоновые сервисы) — они не зависят от неё и не должны её
	// запускать.
	if *passwordStdinFlag && !*resetPasswordFlag {
		fmt.Fprintln(os.Stderr, "--password-stdin требует --reset-password")
		os.Exit(2)
	}
	if *resetPasswordFlag {
		os.Exit(runResetPassword(*configPath, *passwordStdinFlag, defaultCLIDeps()))
	}
	if *setupCodeFlag {
		os.Exit(runSetupCode(*configPath, defaultCLIDeps()))
	}

	// Router-grade RAM/GC limits (STAB-06): Keenetic/Netcraze devices typically have
	// 128-256 MB total RAM shared with the kernel and other services. A
	// soft-memory-limit plus a moderately aggressive GC target keeps XCP's
	// own footprint predictable instead of relying on the Go runtime's
	// default heap-doubling behavior, which can otherwise contribute to
	// OOM-killer intervention on a loaded router (see Phase 99 analysis).
	//
	// 96 MiB (not a tighter 45 MiB) leaves headroom for existing code paths
	// that already buffer multi-MB payloads fully in memory in a single
	// allocation — DAT geodata updates and diagnostics snapshot .tar.gz
	// creation — so a single such operation doesn't push the soft limit into
	// territory (SetMemoryLimit trades memory for CPU once resident heap
	// approaches it; on low-power router CPUs that trade can itself produce
	// the sluggishness this phase is meant to prevent). GOGC=50 is a milder
	// target than the previous 30 for the same reason — enough headroom
	// between collections to avoid GC thrashing under normal operation,
	// while SetMemoryLimit remains the hard backstop against unbounded
	// growth.
	//
	// Both knobs are env-overridable, but by different mechanisms:
	//   - GOMEMLIMIT: when present in the environment (e.g. via xcp.env),
	//     debug.SetMemoryLimit is skipped entirely and the Go runtime honors
	//     the env value directly.
	//   - GOGC: an explicit numeric value is validated and re-applied via
	//     debug.SetGCPercent; "off" is left for the runtime to honor; an
	//     invalid value is rejected with a log line and replaced by the
	//     hardcoded router default (50).
	// Setting only one knob leaves the other at its hardcoded router default.
	// GOEXPERIMENT (e.g. nogreenteagc) is likewise a pure-runtime escape hatch.
	memLimit := os.Getenv("GOMEMLIMIT")
	if memLimit == "" {
		debug.SetMemoryLimit(96 * 1024 * 1024) // 96 MiB default
	}
	gcPercent := os.Getenv("GOGC")
	if n, err := strconv.Atoi(strings.TrimSpace(gcPercent)); err == nil {
		debug.SetGCPercent(n) // honor an explicit numeric GOGC
	} else if gcPercent == "off" {
		// GC disabled explicitly via env; the runtime already honors it.
	} else {
		if gcPercent != "" {
			log.Printf("Ignoring invalid GOGC=%q, applying router default 50", gcPercent)
		}
		debug.SetGCPercent(50) // 50 default
		gcPercent = ""         // fall back to default reporting below
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Printf("Failed to load config: %v. Creating default...", err)
		cfg = config.Default()
		cfg.ConfigPath = *configPath
		if os.IsNotExist(err) {
			config.ApplyChannelFromFile(cfg, *configPath)
		}
		if err := os.MkdirAll(filepath.Dir(*configPath), 0755); err == nil {
			_ = config.Save(*configPath, cfg)
		}
	}

	effectiveMemLimit := memLimit
	if effectiveMemLimit == "" {
		effectiveMemLimit = "96MiB (default)"
	}
	effectiveGC := gcPercent
	if effectiveGC == "" {
		effectiveGC = "50 (default)"
	}
	goExp := os.Getenv("GOEXPERIMENT")
	if goExp == "" {
		goExp = "none (greenteagc default)"
	}

	// Журнал в файл: ротация по размеру (1 МБ), схлопывание повторов (D-16, D-38) и
	// асинхронная запись через ограниченную очередь (utils.AsyncWriter): строку
	// журнала — в том числе журнала доступа (middleware.Logging) и строки остановки
	// по сигналу — не ждёт ни обработчик запроса, ни поток остановки. Под застоем
	// журнала ext4 на флешке запись строки стояла 12–17 с. Закрытие — последним
	// отложенным шагом: дописать очередь не дольше shutdownLogDrain.
	var logWriter *utils.AsyncWriter
	if cfg.XCPLogPath != "" {
		rotator, err := utils.NewRotateWriter(cfg.XCPLogPath, 1*1024*1024)
		if err == nil {
			logWriter = utils.NewAsyncWriter(utils.NewDeduplicatingWriter(rotator), utils.AsyncWriterLimit)
			log.SetOutput(logWriter)
			defer func() { _ = logWriter.Close(shutdownLogDrain) }()
		} else {
			log.Printf("Failed to initialize log rotator for %s: %v", cfg.XCPLogPath, err)
		}
	}
	flushLogs := makeLogFlusher(logWriter)
	cleanupStaleDataFiles(cfg)
	legacyResult, err := legacyarchive.Run(cfg.DataDir)
	if err != nil {
		log.Printf("Архив старых данных: %s", legacyResult.Warning)
	}
	if appliedTZ != "" {
		log.Printf("Timezone: applied system timezone %s", appliedTZ)
	}

	// Config.Load() не логирует сама (лог-файл на тот момент ещё не
	// настроен, см. выше) — записи миграции TTL сессии (D-06, legacy
	// session_timeout_hours → session_idle_ttl_hours) пишутся сюда, теперь,
	// когда xcp.log уже подключён.
	for _, m := range cfg.Migrations {
		log.Printf("config migration: %s", m)
	}
	if cfg.NeedsSave {
		if err := config.Save(cfg.ConfigPath, cfg); err != nil {
			log.Printf("Failed to save migrated config: %v", err)
		}
	}

	// Аварийный выход сам на носитель не пишет: строка ставится в очередь журнала и
	// ждёт записи не дольше shutdownLogDrain (раньше Flush/Printf/Close xcp.log шли
	// синхронно и под застоем журнала ФС стояли секундами — уже после срока).
	fatalf := func(format string, v ...interface{}) {
		log.Printf(format, v...)
		flushLogs()
		os.Exit(1)
	}
	// Единый LIFO-стек остановки сервисов (используется и при SIGTERM/SIGINT, и
	// перед запуском нового бинарника при self-update) и сброс буфера журнала.
	stops := &shutdownSteps{}
	defer func() {
		stops.stopAll()
		flushLogs()
	}()
	defer rtcoverStart()()

	// System sysctl profile (STAB-06): no-op on non-Entware machines (see
	// DeploySysctlProfile's "/opt/etc missing" detection), so this is safe
	// to always call, including during local development.
	if err := services.DeploySysctlProfile(""); err != nil {
		log.Printf("Failed to deploy sysctl profile: %v", err)
	}

	// Auto-recover a missing Mihomo config.yaml so the kernel has something
	// valid to start with instead of crash-looping (STAB-04).
	if err := services.EnsureDefaultMihomoConfig(cfg.MihomoConfigDir); err != nil {
		log.Printf("Failed to ensure default Mihomo config: %v", err)
	}

	srvCfg := &server.Config{
		Port:               cfg.Port,
		LoopbackPort:       cfg.LoopbackPort,
		XRayConfigDir:      cfg.XRayConfigDir,
		XKeenBinary:        cfg.XKeenBinary,
		MihomoConfigDir:    cfg.MihomoConfigDir,
		MihomoBinary:       cfg.MihomoBinary,
		AllowedRoots:       cfg.AllowedRoots,
		LogLevel:           cfg.LogLevel,
		DataDir:            cfg.DataDir,
		PasswordHash:       cfg.Auth.PasswordHash,
		MaxLoginAttempts:   cfg.Auth.MaxLoginAttempts,
		LockoutDuration:    time.Duration(cfg.Auth.LockoutDuration) * time.Minute,
		SessionIdleTTL:     time.Duration(cfg.Auth.SessionIdleTTLHours) * time.Hour,
		SessionAbsoluteTTL: time.Duration(cfg.Auth.SessionAbsoluteTTLDays) * 24 * time.Hour,
		HTTPS: server.HTTPSConfig{
			CertPath: cfg.HTTPS.CertPath,
			KeyPath:  cfg.HTTPS.KeyPath,
		},
		SavePasswordHash: func(hash string) error {
			return cfg.SavePasswordHash(cfg.ConfigPath, hash)
		},
	}

	webFS, err := xkeencontrolpanel.GetWebFS()
	if err != nil {
		fatalf("failed to load embedded web assets: %v", err)
	}
	srv, err := server.New(srvCfg, Version, webFS)
	if err != nil {
		fatalf("Failed to create server: %v", err)
	}

	// Auth endpoints (public)
	authSvc := srv.GetAuthService()
	// Финальная запись сессий — со своим бюджетом (shutdownSteps.save).
	stops.addSave("auth", authSvc.Stop)

	// SIGHUP триггерит горячую перезагрузку пароля (D-22): xcp --reset-password
	// (134-10) меняет password_hash в config.json, пока панель уже запущена —
	// без этого обработчика SIGHUP завершил бы процесс (поведение Go по
	// умолчанию), а не применил новый пароль без рестарта.
	hupCh := make(chan os.Signal, 1)
	signal.Notify(hupCh, syscall.SIGHUP)
	defer signal.Stop(hupCh)
	go func() {
		for range hupCh {
			if err := reloadAuthFromConfig(*configPath, cfg, authSvc); err != nil {
				log.Printf("[auth] password reload failed: %v", err)
			}
		}
	}()

	srv.Handle("/api/auth/login", authSvc.HandleLogin)
	srv.HandleProtected("/api/auth/logout", authSvc.HandleLogout)
	srv.Handle("/api/auth/me", authSvc.HandleMe)
	srv.Handle("/api/auth/setup", authSvc.HandleSetup)

	// API handlers
	api := handlers.NewAPI(cfg, srv)
	api.SetStopAllFunc(stops.stopAll)
	api.SetLogFlushFunc(flushLogs)
	profileSvc := routerprofile.New()
	api.SetRouterProfileService(profileSvc)
	// Гейт по активному ядру для всех защищённых маршрутов ядер (таблица в
	// handlers/kernel_gate.go); вызывать до регистрации защищённых маршрутов.
	srv.SetProtectedWrapper(api.KernelRouteWrapper)

	// Кэш статуса XKeen: единственный владелец опроса `xkeen -status` / `-v`,
	// обработчики отвечают из его снимка
	xkeenStatusCache := services.NewXKeenStatusCache(api.XKeenService())
	xkeenStatusCache.Start()
	api.SetXKeenStatusCache(xkeenStatusCache)
	stops.addRun("xkeen-status-cache", xkeenStatusCache.Stop)
	srv.HandleProtected("/api/auth/change-password", api.ChangePassword)
	srv.HandleProtected("/api/auth/sessions", api.AuthSessions)
	srv.HandleProtected("/api/auth/sessions/terminate", api.AuthSessionTerminate)
	srv.HandleProtected("/api/auth/sessions/terminate-others", api.AuthSessionsTerminateOthers)

	// Profiling endpoints (protected)
	srv.HandleProtected("/debug/pprof/", pprof.Index)
	srv.HandleProtected("/debug/pprof/cmdline", pprof.Cmdline)
	srv.HandleProtected("/debug/pprof/profile", pprof.Profile)
	srv.HandleProtected("/debug/pprof/symbol", pprof.Symbol)
	srv.HandleProtected("/debug/pprof/trace", pprof.Trace)

	// Public endpoints
	srv.Handle("/api/version", api.Version)
	srv.HandleProtected("/api/capabilities", api.Capabilities)

	// Protected endpoints
	srv.HandleProtected("/api/config/list", api.ConfigList)
	srv.HandleProtected("/api/config/read", api.ConfigRead)
	srv.HandleProtected("/api/config/save", api.ConfigSave)
	srv.HandleProtected("/api/config/backups", api.ConfigBackups)
	srv.HandleProtected("/api/config/create", api.ConfigCreate)
	srv.HandleProtected("/api/config/delete", api.ConfigDelete)
	srv.HandleProtected("/api/config/rename", api.ConfigRename)
	srv.HandleProtected("/api/config/validate", api.ConfigValidate)
	srv.HandleProtected("/api/config/preflight", api.ConfigPreflight)
	srv.HandleProtected("/api/rules/test", api.RouteTest)
	srv.HandleProtected("/api/routing/diagnose", api.RoutingDiagnose)
	srv.HandleProtected("/api/rule-providers/info", api.RuleProvidersInfo)
	srv.HandleProtected("/api/rule-providers/content", api.RuleProviderContent)
	srv.HandleProtected("/api/rule-providers/check-url", api.RuleProviderCheckURL)
	srv.HandleProtected("/api/settings", api.SettingsHandler)
	srv.HandleProtected("/api/settings/dev-mode", api.SettingsDevMode)
	srv.HandleProtected("/api/settings/session", api.SessionSettings)

	// XKeen own settings: proxied/excluded ports, excluded IPs, xkeen.json
	xkeenSettingsSvc := services.NewXKeenSettingsService(services.DefaultXKeenConfigDir, cfg.DataDir, cfg.AllowedRoots)
	api.SetXKeenSettingsService(xkeenSettingsSvc)
	srv.HandleProtected("/api/xkeen/settings", api.XKeenSettingsList)
	srv.HandleProtected("/api/xkeen/settings/validate", api.XKeenSettingsValidate)
	srv.HandleProtected("/api/xkeen/settings/save", api.XKeenSettingsSave)

	// XKeen runtime flags: geo_cron, pbr, killswitch, speed_balancer, dscp
	xkeenFlagsSvc := services.NewXKeenFlagsService(api.XKeenService(), cfg.XKeenBinary, services.DefaultXKeenConfigDir)
	api.SetXKeenFlagsService(xkeenFlagsSvc)
	srv.HandleProtected("/api/xkeen/flags", api.XKeenFlags)

	// Mihomo profiles: profiles/<name>.yaml with config.yaml as a symlink
	mihomoProfileSvc := services.NewMihomoProfileService(cfg.MihomoConfigDir, cfg.DataDir)
	api.SetMihomoProfileService(mihomoProfileSvc)
	srv.HandleProtected("/api/mihomo/profiles", api.MihomoProfiles)
	srv.HandleProtected("/api/mihomo/profiles/preview", api.MihomoProfilePreview)
	srv.HandleProtected("/api/mihomo/profiles/deps", api.MihomoProfileDeps)
	for _, action := range []string{"create", "rename", "delete", "activate"} {
		srv.HandleProtected("/api/mihomo/profiles/"+action, api.MihomoProfileAction)
	}

	// Xray access log by device
	api.SetXrayAccessLogService(services.NewXrayAccessLogService(cfg.XRayConfigDir))
	srv.HandleProtected("/api/xray/access-log", api.XrayAccessLog)
	srv.HandleProtected("/api/service/status", api.ServiceStatus)
	srv.HandleProtected("/api/service/control", api.ServiceControl)
	srv.HandleProtected("/api/service/restart-log", api.ServiceRestartLog)
	srv.HandleProtected("/api/service/watchdog/reset", api.WatchdogReset)
	srv.HandleProtected("/api/logs/ws", api.LogsWebSocket)
	srv.HandleProtected("/api/logs/history", api.LogsHistory)
	srv.HandleProtected("/api/logs/flash-health", api.LogsFlashHealth)
	srv.HandleProtected("/api/logs/level", api.LogsSetLevel)
	srv.HandleProtected("/api/logs/clear", api.LogsClear)
	srv.HandleProtected("/api/logs/download", api.LogsDownload)
	srv.HandleProtected("/api/mihomo/status", api.MihomoStatus)
	srv.HandleProtected("/api/mihomo/dns/query", api.MihomoDNSQuery)
	srv.HandleProtected("/api/mihomo/cache/fakeip/flush", api.MihomoFlushFakeIP)
	srv.HandleProtected("/api/mihomo/proxy/", api.MihomoProxy)
	srv.HandleProtected("/api/xray/stats", api.XrayStats)
	srv.HandleProtected("/api/xray/grpc/monitoring", api.XrayGRPCMonitoring)
	srv.HandleProtected("/api/xray/test-route", api.XrayTestRoute)
	srv.HandleProtected("/api/xray/restart-logger", api.XrayRestartLogger)
	srv.HandleProtected("/api/xray/tls-ping", api.XrayTLSPing)
	srv.HandleProtected("/api/system/stats", api.SystemStats)
	srv.HandleProtected("/api/system/clients", api.SystemClients)
	srv.HandleProtected("/api/system/diagnostics", api.DiagnosticsDownload)

	// Update endpoints
	srv.HandleProtected("/api/update/check", api.UpdateCheck)
	srv.HandleProtected("/api/update/install", api.UpdateInstall)
	srv.HandleProtected("/api/update/rollback", api.UpdateRollback)
	srv.HandleProtected("/api/update/backups", api.UpdateBackups)
	srv.HandleProtected("/api/update/state", api.UpdateStateHandler)
	srv.HandleProtected("/api/update/settings", api.UpdateSettingsHandler)
	srv.HandleProtected("/api/update/status", api.UpdateStatusEndpoint)
	srv.HandleProtected("/api/update/events", api.UpdateEventsSSE)
	srv.HandleProtected("/api/update/channel", api.UpdateChannelHandler)

	// Network IP endpoint (Router WAN IP detection)
	srv.HandleProtected("/api/network/ip", api.NetworkIP)

	// Статистика и потоки трафика
	srv.HandleProtected("/api/traffic/ws", api.TrafficWebSocket)
	srv.HandleProtected("/api/traffic/reset", api.TrafficReset)
	// Лимиты трафика: служба нейтральна к ядру, маршруты работают при любом ядре.
	srv.HandleProtected("/api/traffic/limits", api.TrafficLimitsList)
	srv.HandleProtected("/api/traffic/limits/save", api.TrafficLimitsSave)
	srv.HandleProtected("/api/traffic/limits/delete", api.TrafficLimitsDelete)
	srv.HandleProtected("/api/traffic/limits/enabled", api.TrafficLimitsEnabled)
	srv.HandleProtected("/api/traffic/limits/reset", api.TrafficLimitsReset)
	srv.HandleProtected("/api/traffic/limits/alerts", api.TrafficLimitsAlerts)
	srv.HandleProtected("/api/traffic/limits/alerts/clear", api.TrafficLimitsAlertsClear)
	srv.HandleProtected("/api/mihomo/connections/ws", api.ConnectionsWebSocket)

	// Kernel service must exist before background services that query it
	// (traffic quota liveness check) are started.
	kernelSvc := services.NewKernelService(cfg.DataDir)
	kernelSvc.SetMihomoConfigDir(cfg.MihomoConfigDir)
	api.SetKernelService(kernelSvc)
	// Подключаем источник процессов /proc и проверку готовности сокета контроллера
	// для сверки целевого ядра/смены PID в runArgs и досрочного снятия InRestart().
	api.XKeenService().SetProcessStates(kernelSvc.ProcessStates)
	api.XKeenService().SetControllerReady(func() bool {
		mSvc := api.MihomoService()
		if mSvc == nil {
			return true
		}
		info, err := mSvc.UnixController()
		if err != nil {
			return errors.Is(err, services.ErrMihomoNoSocket)
		}
		conn, err := net.DialTimeout("unix", info.Target, 200*time.Millisecond)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	})
	// После start/stop/restart/switch кэш статуса и активного ядра обновляются
	// сразу, без ожидания. Тот же сигнал обновляет потоки контроллера Mihomo.
	api.XKeenService().SetLifecycleHook(func() {
		xkeenStatusCache.Invalidate()
		kernelSvc.InvalidateActiveState()
		api.MihomoService().NotifyControllerChanged()
	})

	// Лимиты трафика, потоки Mihomo и gRPC Xray создаются и связываются единым
	// wireTelemetryHooks до Start(), чтобы исключить гонки при первом снимке.
	limitsSvc := services.NewLimitsService(cfg.DataDir)
	trafficQuotaSvc := services.NewTrafficQuotaService(cfg.DataDir, cfg.MihomoSecret, api.MihomoService())
	xrayGRPCSvc := services.NewXrayGRPCService(fmt.Sprintf("127.0.0.1:%d", cfg.XRayAPIPort))
	xrayGRPCSvc.SetAddrResolver(func() string {
		return services.FindXrayAPIFragment(cfg.XRayConfigDir).Addr
	})
	wireTelemetryHooks(api, kernelSvc, limitsSvc, trafficQuotaSvc, xrayGRPCSvc)

	limitsSvc.Start()
	api.SetLimitsService(limitsSvc)
	// Финальная запись счётчиков лимитов — со своим бюджетом (shutdownSteps.save).
	stops.addSave("traffic-limits", limitsSvc.Stop)

	trafficQuotaSvc.Start()
	api.SetTrafficQuotaService(trafficQuotaSvc)
	// Финальная запись счётчиков трафика — со своим бюджетом (shutdownSteps.save).
	stops.addSave("traffic-quota", trafficQuotaSvc.Stop)

	xrayGRPCSvc.Start()
	api.SetXrayGRPCService(xrayGRPCSvc)
	stops.addRun("xray-grpc", xrayGRPCSvc.Stop)

	// Watchdog / circuit breaker (STAB-05): supervises the active kernel and
	// disarms the XKEEN_TPROXY iptables interception after 3 consecutive
	// failed health checks, so a wedged proxy kernel doesn't leave the LAN
	// without internet access.
	watchdogSvc := services.NewWatchdogService(api.XKeenService(), cfg.MihomoConfigDir, cfg.XRayConfigDir)
	// Пока идёт установка, откат или загрузка ядра, проверки здоровья
	// приостановлены: замена бинарника под нагрузкой не должна снимать TPROXY (KERN-03).
	watchdogSvc.SetKernelBusyFunc(kernelSvc.Busy)
	// Проверять теги 05_routing.json только при активном ядре Xray, чтобы не
	// писать ложные ошибки Xray в xcp.log при работающем Mihomo.
	watchdogSvc.SetActiveKernelFunc(func() string { return kernelSvc.ActiveState().Kernel })
	// Если аварийное снятие удалило правила перехвата, после восстановления ядра
	// watchdog один раз возвращает их перезапуском XKeen под LifecycleLock (KERN-03).
	watchdogSvc.SetLifecycleLock(func() func() {
		mu := api.LifecycleLock()
		mu.Lock()
		return mu.Unlock
	})
	if xSvc := api.XKeenService(); xSvc != nil {
		watchdogSvc.SetRearmFunc(func() error {
			_, err := xSvc.Restart()
			return err
		})
	}
	watchdogSvc.Start()
	api.SetWatchdogService(watchdogSvc)
	stops.addRun("watchdog", watchdogSvc.Stop)

	// Фоновая проверка обновлений (уведомления) и автоустановка в окно времени
	updateScheduler := handlers.NewUpdateScheduler(api)
	updateScheduler.Start()
	api.SetUpdateScheduler(updateScheduler)
	stops.addSave("update-scheduler", updateScheduler.Stop)

	// Unified Log Dispatcher (LOGHUB-04, LOGHUB-05, LOGHUB-06)
	logDir := filepath.Dir(cfg.XCPLogPath)
	if logDir == "" || logDir == "." {
		logDir = "/opt/var/log"
	}
	logDispatcher := services.NewLogDispatcher(cfg.LogSources, logDir, cfg.MihomoAPIURL)
	logDispatcher.Start()
	stops.addRun("log-dispatcher", logDispatcher.Stop)
	api.SetLogDispatcher(logDispatcher)

	// Config Snapshots
	xrayDir := filepath.Dir(cfg.XRayConfigDir)                            // e.g. /opt/etc/xray
	xkeenDir := filepath.Join(filepath.Dir(cfg.MihomoConfigDir), "xkeen") // e.g. /opt/etc/xkeen
	snapshotSvc := services.NewSnapshotService(cfg.DataDir, []string{
		xrayDir,
		cfg.MihomoConfigDir,
		xkeenDir,
		cfg.DataDir,
	})
	snapshotSvc.SetXrayRoot(cfg.XRayConfigDir)
	api.SetSnapshotService(snapshotSvc)
	srv.HandleProtected("/api/snapshots/list", api.SnapshotList)
	srv.HandleProtected("/api/snapshots/create", api.SnapshotCreate)
	srv.HandleProtected("/api/snapshots/upload", api.SnapshotUpload)
	srv.HandleProtected("/api/snapshots/", api.SnapshotRouter)

	// Xkeen Console
	consoleSvc := services.NewConsoleService(cfg.XKeenBinary)
	api.SetConsoleService(consoleSvc)
	srv.HandleProtected("/api/console/commands", api.ConsoleListCommands)
	srv.HandleProtected("/api/console/execute", api.ConsoleExecute)

	// Interactive PTY Terminal
	ptySvc := services.NewPTYService()
	api.SetPTYService(ptySvc)
	stops.addRun("pty", ptySvc.CloseAll)
	api.SetXKeenInstaller(services.NewXKeenInstaller())
	srv.HandleProtected("/api/terminal/ws", api.TerminalWebSocket)

	// Assets Service
	srv.HandleProtected("/api/assets/definition", api.AssetsDefinition)

	// Route Tracer Service (ROUTE-04)
	routeTracerSvc := services.NewRouteTracerService(api.MihomoService(), cfg.MihomoConfigDir)
	routeTracerSvc.SetRuleEvaluation(services.MihomoGeoTagLookup(cfg.MihomoConfigDir), cfg.MihomoBinary, filepath.Join(cfg.DataDir, "cache", "rulesets"))
	api.SetRouteTracerService(routeTracerSvc)

	// Templates
	templatesFS, err := xkeencontrolpanel.GetTemplatesFS()
	if err != nil {
		fatalf("failed to load embedded templates: %v", err)
	}
	templateSvc := services.NewTemplateService(templatesFS, cfg.DataDir)
	api.SetTemplateService(templateSvc)

	// Network Tools
	networkSvc := services.NewNetworkToolsService(cfg.MihomoAPIURL)
	networkSvc.SetMihomoService(api.MihomoService())
	api.SetNetworkToolsService(networkSvc)

	// Kernels
	srv.HandleProtected("/api/kernels", api.KernelList)
	srv.HandleProtected("/api/kernels/{name}/check", api.KernelCheck)
	srv.HandleProtected("/api/kernels/{name}/install", api.KernelInstall)
	srv.HandleProtected("/api/kernels/{name}/status", api.KernelStatus)
	srv.HandleProtected("/api/kernels/{name}/channel", api.KernelChannel)
	srv.HandleProtected("/api/kernels/{name}/rollback", api.KernelRollback)
	srv.HandleProtected("/api/kernels/{name}/upload", api.KernelUpload)

	// Остатки временных пачек пинга прошлого запуска (каталоги с учётными данными
	// узлов, живой xcp-pingcore) убираются до создания слоя и маршрутизации: и
	// тогда, когда раннер пинга в этом запуске не поднимется.
	if err := proxyping.SweepStaleAt(proxyping.DefaultTmpRoot); err != nil {
		log.Printf("Уборка остатков раннера пинга: %v", err)
	}

	// Слой «Конфигурация» (фаза 144): создаётся и запускается здесь, Stop — через
	// defer. Замок жизненного цикла — тот же, что у KernelApplier и обработчиков.
	// Не создался — слой не подключается, маршруты отвечают 404.
	configRoots := configlayer.Roots{Xray: cfg.XRayConfigDir, Mihomo: cfg.MihomoConfigDir}
	configBinaries := func() configlayer.Binaries {
		return configlayer.Binaries{
			Xray:   installedKernelBinary(kernelSvc, "xray"),
			Mihomo: installedKernelBinary(kernelSvc, "mihomo"),
		}
	}
	xrayEnv := func(dir string) []string { return utils.XrayAssetEnv(os.Environ(), dir) }
	legacyCleanup := &legacyarchive.Cleanup{
		DataDir: cfg.DataDir, Roots: configRoots, Binaries: configBinaries, XrayEnv: xrayEnv,
	}
	configLayer, err := configlayer.New(configlayer.Options{
		DataDir: cfg.DataDir,
		Roots:   configRoots,
		DevMode: func() bool {
			cfg.RLock()
			defer cfg.RUnlock()
			return cfg.DevMode
		},
		Binaries:      configBinaries,
		XrayEnv:       xrayEnv,
		LegacyStartup: legacyCleanup.Startup,
		LegacyClean:   legacyCleanup.Clean,
		LegacyNotices: legacyCleanup.Notices,
		LegacyArchive: legacyCleanup,
		KernelVersions: func() []configlayer.KernelVersionInput {
			cfg.RLock()
			xkeenBin := resolveBinaryPath(cfg.XKeenBinary)
			cfg.RUnlock()
			_, statErr := os.Stat(xkeenBin)
			inputs := []configlayer.KernelVersionInput{{
				Name:      "xkeen",
				Installed: xkeenBin != "" && statErr == nil,
				Version:   xkeenStatusCache.Snapshot().Version,
			}}
			// Здесь нужна версия (версионные ворота): при пустом кеше List ждёт конца
			// операции XKeen, не дольше kernelHelperWait.
			for _, info := range kernelSvc.List() {
				inputs = append(inputs, configlayer.KernelVersionInput{
					Name:      info.Name,
					Installed: info.ProcessStatus != "not_installed",
					Version:   info.CurrentVersion,
				})
			}
			return inputs
		},
		Applier:       api.KernelApplier(),
		ProcessStates: kernelSvc.ProcessStates,
		Mihomo:        api.MihomoService(),
		MihomoAPIReady: func() bool {
			reachable, _ := api.MihomoService().ProbeAPI(api.ResolveMihomoSecret())
			return reachable
		},
		Lifecycle: api.LifecycleLock(),
	})
	if err != nil {
		log.Printf("Слой конфигурации не создан, маршруты /api/configlayer/* отвечают 404: %v", err)
	} else {
		if legacyResult.Warning != "" {
			const archiveNotice = "legacy_archive_failed"
			configLayer.SetNotices(archiveNotice, []configlayer.NoticeView{{
				ID: archiveNotice, Kind: "warning", Reason: legacyResult.Warning,
			}})
		}
		// Сервис источников (фаза 145): создаётся только здесь. Генераторы, хук
		// фиксации живых данных и колбэк «дрейф решён» регистрируются до Start слоя
		// (после него слой их не принимает). Не создался или не подключился —
		// маршруты /api/configlayer/sources* отвечают 404.
		// Одни и те же источники сведений о ядрах у сервисов источников и
		// маршрутизации.
		installedKernels := func() configlayer.InstalledKernels {
			return configlayer.InstalledKernels{
				Xray:   installedKernelBinary(kernelSvc, "xray") != "",
				Mihomo: installedKernelBinary(kernelSvc, "mihomo") != "",
			}
		}
		// Нужна версия (UA подписки Mihomo, ворота функций): при пустом кеше Version
		// ждёт конца операции XKeen, не дольше kernelHelperWait, без обхода /proc и бэкапов.
		kernelVersion := func(kernel string) string {
			v := kernelSvc.Version(kernel)
			// Служебные значения вместо версии — версия не определена.
			switch v {
			case "not installed", "error", "unknown":
				return ""
			}
			return v
		}
		kernelRunning := func(kernel string) bool {
			for _, st := range kernelSvc.ProcessStates() {
				if st.Name == kernel && st.Status == "running" {
					return true
				}
			}
			return false
		}
		sourcesSvc, srcErr := sources.New(sources.Deps{
			DataDir:       cfg.DataDir,
			Layer:         configLayer,
			Installed:     installedKernels,
			KernelVersion: kernelVersion,
			ActiveKernel:  func() string { return kernelSvc.ActiveState().Kernel },
			Running:       kernelRunning,
		})
		if srcErr != nil {
			log.Printf("Сервис источников не создан, маршруты /api/configlayer/sources* отвечают 404: %v", srcErr)
			sourcesSvc = nil
		}
		if sourcesSvc != nil {
			// Подключение целиком или никак: при ошибке в слое не остаётся
			// генераторов сервиса, которого нет.
			srcErr = configLayer.Register(configlayer.Hooks{
				Generators:      sourcesSvc.Generators(),
				LiveCommitter:   sourcesSvc.CommitLive,
				OnDriftResolved: sourcesSvc.OnDriftResolved,
				Describer:       sourcesSvc.Describer(),
			})
			if srcErr != nil {
				log.Printf("Сервис источников не подключён к слою, маршруты /api/configlayer/sources* отвечают 404: %v", srcErr)
				// Контекст сервиса не должен остаться живым без владельца.
				sourcesSvc.Stop()
				sourcesSvc = nil
			}
		}
		// Сервис маршрутизации (фаза 146) создаётся только здесь, после сервиса
		// источников: генераторы файлов ядер и проверка регистрируются до Start
		// слоя. Не создался или не подключился — маршруты
		// /api/configlayer/routing* отвечают 404, панель работает без них.
		var routingSvc *routing.Service
		var pingRunner *proxyping.Runner
		var speedSvc *speedtest.Service
		var geoSvc *geodata.Service
		// Индекс dat и хранилище записей geodata — одни на сервисы маршрутизации и
		// менеджера. Хранилище создаётся без собственного запуска `xkeen -ug`: единственный
		// вход запуска из панели — сервис менеджера под замком применения.
		datIndex := lists.NewIndex(lists.DefaultDatDir)
		geoStore := lists.NewGeodataStore(xkeenSettingsSvc, exec.LookPath)
		if sourcesSvc != nil {
			var routeErr error
			routingSvc, routeErr = routing.New(routing.Deps{
				DataDir:       cfg.DataDir,
				Layer:         configLayer,
				Sources:       sourcesSvc,
				Lists:         datIndex,
				Geodata:       geoStore,
				Installed:     installedKernels,
				KernelVersion: kernelVersion,
				Running:       kernelRunning,
				KernelState:   kernelSvc.ActiveState,
				XrayBalancer:  xrayGRPCSvc.BalancerTarget,
				XrayClient:    xrayGRPCSvc.Acquire,
				InRestart:     api.XKeenService().InRestart,
				XrayBin:       func() string { return installedKernelBinary(kernelSvc, "xray") },
				XrayAPIPort:   func() int { return cfg.XRayAPIPort },
				Mihomo:        api.MihomoService(),
				Ping:          pingNodeTLS,
				// Раннер создаётся ниже; повторный выбор вызывается после старта сервисов.
				Probe: func(ctx context.Context, req proxyping.Request) map[string]proxyping.PingResult {
					if pingRunner == nil {
						return nil
					}
					return pingRunner.Probe(ctx, req)
				},
				GOARCH: runtime.GOARCH,
			})
			// Генераторы, проверка и хуки выбора участника (D-36, D-39) подключаются
			// одним вызовом: при ошибке в слое не остаётся ничего от остановленного
			// сервиса. Фиксатор выбора идёт после фиксатора источников (каталог
			// узлов считается по уже зафиксированным источникам), сверка now и
			// повторный выбор — после каждого применения.
			if routeErr == nil {
				routeErr = configLayer.Register(configlayer.Hooks{
					Generators:    routingSvc.Generators(),
					Checker:       routingSvc.Checker(),
					LiveCommitter: routingSvc.CommitLive,
					AfterApply:    routingSvc.AfterApply,
					Describer:     routingSvc.Describer(),
				})
			}
			if routeErr == nil {
				// Хук групп по умолчанию ставится только после полной регистрации.
				routingSvc.Attach()
				heavyGuard := routerprofile.NewGuard(configLayer.PublishProxies)
				speedSvc = speedtest.New(speedtest.Deps{
					Profile: profileSvc.Snapshot, Guard: heavyGuard,
					KernelHelper: services.TryAcquireKernelHelper, Publish: configLayer.PublishProxies,
					DataDir: cfg.DataDir, Catalog: routingSvc.SpeedCatalog,
					Adapters: map[string]speedtest.Adapter{
						// Xray 26.11.9 (arm64, manual_node) прошёл физический gate 153-21;
						// проверка версии, формы и живого маршрута выполняется в адаптере.
						configlayer.KernelXray: routingSvc.XraySpeedAdapter(),
						// Mihomo 1.19.34 (arm64) завершил gate 153-22 с verdict=unavailable
						// (adapter_unverified) и регистрируется в закрытом режиме.
						configlayer.KernelMihomo: routingSvc.MihomoSpeedAdapter(),
					},
				})
				var pingErr error
				pingRunner, pingErr = proxyping.New(proxyping.Deps{
					Publish:      configLayer.PublishProxies,
					ActiveKernel: func() string { return kernelSvc.ActiveState().Kernel },
					Mihomo:       api.MihomoService(),
					TLSPing:      pingNodeTLS,
					XrayBin:      func() string { return installedKernelBinary(kernelSvc, "xray") },
					Fingerprints: routingSvc.NodeFingerprints,
					KernelHelper: services.TryAcquireKernelHelper,
					Profile:      profileSvc.Snapshot,
					Guard:        heavyGuard,
				})
				if pingErr != nil {
					log.Printf("Раннер пинга не создан, маршруты /api/configlayer/proxies/ping* отвечают 404: %v", pingErr)
					pingRunner = nil
				}
				// Менеджер geodata (фаза 146.1) создаётся только здесь, после сервиса
				// маршрутизации: его хук AfterApply (удаление источника после «Применить»)
				// регистрируется до Start слоя. Не создался или не подключился — маршруты
				// /api/configlayer/geodata* отвечают 404.
				var geoErr error
				geoSvc, geoErr = geodata.New(geodata.Deps{
					DataDir:      cfg.DataDir,
					Layer:        configLayer,
					Store:        geoStore,
					Index:        datIndex,
					Routing:      routingSvc,
					XKeenBin:     resolveBinaryPath(cfg.XKeenBinary),
					MihomoDir:    cfg.MihomoConfigDir,
					XrayConfDir:  cfg.XRayConfigDir,
					AllowedRoots: cfg.AllowedRoots,
				})
				if geoErr == nil {
					geoErr = configLayer.Register(configlayer.Hooks{AfterApply: geoSvc.AfterApply})
					if geoErr != nil {
						// Контекст сервиса не должен остаться живым без владельца.
						geoSvc.Stop()
					}
				}
				if geoErr != nil {
					log.Printf("Менеджер geodata не подключён, маршруты /api/configlayer/geodata* отвечают 404: %v", geoErr)
					geoSvc = nil
				}
			} else {
				log.Printf("Сервис маршрутизации не подключён к слою, маршруты /api/configlayer/routing* отвечают 404: %v", routeErr)
				if routingSvc != nil {
					// Контекст сервиса не должен остаться живым без владельца.
					routingSvc.Stop()
				}
				routingSvc = nil
			}
		}
		// Сервис секций ядер (фаза 147) создаётся только здесь, после сервиса
		// маршрутизации и независимо от него: генератор cores_xray и проверка
		// cores_check регистрируются до Start слоя (после него слой их не
		// принимает), иначе «Применить» не пишет файлы секций и не блокирует
		// панельные ключи и открытый API Mihomo. Не создался или не подключился —
		// маршруты /api/configlayer/cores* отвечают 404, панель работает без них.
		coresSvc, coresErr := cores.New(cores.Deps{
			Layer:     configLayer,
			Installed: installedKernels,
			Running:   kernelRunning,
		})
		if coresErr == nil {
			coresErr = configLayer.Register(configlayer.Hooks{
				Generators: coresSvc.Generators(),
				Checker:    coresSvc.Checker(),
			})
		}
		if coresErr != nil {
			log.Printf("Сервис секций ядер не подключён к слою, маршруты /api/configlayer/cores* отвечают 404: %v", coresErr)
			if coresSvc != nil {
				coresSvc.Stop()
			}
			coresSvc = nil
		}
		// Служба перехвата DNS роутера (фаза 148) создаётся только здесь: проверка
		// параметров перехвата регистрируется до Start слоя. Сервис маршрутизации
		// может быть nil — тогда имена из direct-правил идут по пути группы. Не
		// создалась или не подключилась — маршруты /api/configlayer/dns* отвечают 404.
		dnsSvc, dnsErr := dnstakeover.New(dnstakeover.Deps{
			DataDir:   cfg.DataDir,
			Layer:     configLayer,
			XKeen:     api.XKeenService(),
			Kernel:    kernelSvc,
			Applier:   api.KernelApplier(),
			Lifecycle: api.LifecycleLock(),
			Device:    services.NewDeviceInfo(),
			Routing:   routingSvc,
		})
		if dnsErr == nil {
			dnsErr = configLayer.Register(dnsSvc.Hooks())
		}
		if dnsErr != nil {
			log.Printf("Служба перехвата DNS не подключена к слою, маршруты /api/configlayer/dns* отвечают 404: %v", dnsErr)
			if dnsSvc != nil {
				dnsSvc.Stop()
			}
			dnsSvc = nil
		}
		// Служба мастера первого запуска (фаза 149.1) создаётся только здесь, после
		// служб источников и секций ядер: один серверный расчёт шагов для мастера и
		// карточки дашборда. Не создалась — маршруты /api/configlayer/wizard*
		// отвечают 404.
		wizSvc, wizErr := setupwizard.New(setupwizard.Deps{
			Layer:     configLayer,
			Installed: installedKernels,
			XKeenInstalled: func() bool {
				cfg.RLock()
				xkeenBin := resolveBinaryPath(cfg.XKeenBinary)
				cfg.RUnlock()
				if xkeenBin == "" {
					return false
				}
				_, statErr := os.Stat(xkeenBin)
				return statErr == nil
			},
			Kernels: func() setupwizard.KernelState {
				st := kernelSvc.ActiveState()
				return setupwizard.KernelState{Kernel: st.Kernel, Running: st.Running, Conflict: st.Conflict}
			},
			XrayTakeable: func() (int, bool) { return wizardXrayTakeable(configLayer, coresSvc) },
		})
		if wizErr == nil {
			// Хук после применения — до Start слоя: после него слой хуков не принимает.
			wizErr = configLayer.Register(wizSvc.Hooks())
		}
		if wizErr != nil {
			log.Printf("Служба мастера не создана, маршруты /api/configlayer/wizard* отвечают 404: %v", wizErr)
			if wizSvc != nil {
				wizSvc.Stop()
			}
			wizSvc = nil
		}
		mihomoProfileSvc.PanelManaged = func() bool {
			if configLayer.MihomoTaken() {
				return true
			}
			st, err := configLayer.ReadState()
			return err == nil && configlayer.DesiredRouting(st.Draft).ManagedFor(configlayer.KernelMihomo)
		}
		configLayer.Start()
		api.SetConfigLayer(configLayer)
		stops.addSave("config-layer", configLayer.Stop)
		if sourcesSvc != nil {
			// Планировщик подписок стартует после слоя; шаг остановки идёт после слоя,
			// поэтому сервис останавливается раньше слоя (LIFO).
			sourcesSvc.Start()
			api.SetSourcesService(sourcesSvc)
			stops.addSave("sources", sourcesSvc.Stop)
		}
		if routingSvc != nil {
			// Как и сервис источников: стартует после слоя, останавливается раньше него.
			routingSvc.Start()
			api.SetRoutingService(routingSvc)
			// Удаление файлов секретов замера на носителе — со своим бюджетом
			// (shutdownSteps.save), чтобы заморозка раздела не блокировала главный поток.
			stops.addSave("routing-speed", routingSvc.CleanupSpeedState)
			stops.addRun("routing", routingSvc.Stop)
			// Наблюдатель выбора (D-39): при каждом новом процессе Mihomo ставит
			// выбор групп из State.Live. Создаётся только здесь; шаг остановки идёт после
			// сервиса маршрутизации, поэтому наблюдатель останавливается первым (LIFO).
			selWatch := routing.NewSelectionWatcher(routingSvc, func(kernel string) int {
				for _, st := range kernelSvc.ProcessStates() {
					if st.Name == kernel && st.Status == "running" {
						return st.PID
					}
				}
				return 0
			}, 0)
			selWatch.Start()
			stops.addRun("routing-selection", selWatch.Stop)
			// Арбитр окон расписания (SPX-01): ставит узел ручной группы тем же выбором,
			// что и клик. Шаг остановки идёт после наблюдателя — арбитр останавливается первым.
			arb := routing.NewArbiter(routingSvc)
			arb.Start()
			stops.addRun("routing-arbiter", arb.Stop)
			// Лимиты держат группы через тот же арбитр (SPX-01): цели учёта — из
			// применённого состояния маршрутизации, удержания — источник арбитра, каждая
			// смена удержаний будит арбитр. Порядок важен: без источника удержаний сверка
			// служебного хвоста профиля Mihomo не идёт, поэтому SetHoldSource раньше Kick.
			// Kick сразу после проводки — первая сверка удержаний и хвоста с лимитами,
			// прочитанными с диска. Арбитр останавливается раньше службы лимитов: его
			// шаг зарегистрирован позже. Без сервиса маршрутизации лимиты работают без
			// целей групп.
			limitsSvc.SetTargets(routingSvc.TrafficTargets)
			arb.SetHoldSource(limitsSvc)
			limitsSvc.SetOnHoldsChanged(arb.Kick)
			arb.Kick()
			if pingRunner != nil {
				pingRunner.Start()
				api.SetPingRunner(pingRunner)
				stops.addRun("proxy-ping", pingRunner.Stop)
			}
			if speedSvc != nil {
				speedSvc.Start()
				api.SetSpeedtest(speedSvc)
				// Финальная запись состояния замера — со своим бюджетом (shutdownSteps.save).
				stops.addSave("speedtest", speedSvc.Stop)
			}
		}
		if coresSvc != nil {
			// Как и остальные сервисы: стартует после слоя, останавливается раньше него.
			coresSvc.Start()
			api.SetCoresService(coresSvc)
			stops.addRun("cores", coresSvc.Stop)
		}
		if geoSvc != nil {
			// Менеджер geodata: стартует после слоя и сервиса маршрутизации; шаг остановки
			// идёт после обоих, поэтому останавливается раньше обоих (LIFO).
			geoSvc.Start()
			api.SetGeodataService(geoSvc, datIndex)
			stops.addRun("geodata", geoSvc.Stop)
		}
		if dnsSvc != nil {
			// Как и остальные сервисы: стартует после слоя, останавливается раньше него.
			dnsSvc.Start()
			api.SetDNSTakeoverService(dnsSvc)
			stops.addRun("dns-takeover", dnsSvc.Stop)
		}
		if wizSvc != nil {
			// Последней: наблюдатель стартует после слоя и служб, шаг остановки идёт
			// последним, поэтому служба мастера останавливается первой (LIFO).
			wizSvc.Start()
			api.SetSetupWizardService(wizSvc)
			stops.addRun("setup-wizard", wizSvc.Stop)
		}
	}
	srv.HandleProtected("/api/configlayer/state", api.ConfigLayerState)
	srv.HandleProtected("/api/configlayer/events", api.ConfigLayerEvents)
	srv.HandleProtected("/api/configlayer/draft", api.ConfigLayerDraft)
	srv.HandleProtected("/api/configlayer/draft/reset", api.ConfigLayerDraftReset)
	srv.HandleProtected("/api/configlayer/apply", api.ConfigLayerApply)
	srv.HandleProtected("/api/configlayer/apply/preview", api.ConfigLayerApplyPreview)
	srv.HandleProtected("/api/configlayer/files/rebuild", api.ConfigLayerFilesRebuild)
	srv.HandleProtected("/api/configlayer/files/release", api.ConfigLayerFilesRelease)
	srv.HandleProtected("/api/configlayer/files/diff", api.ConfigLayerFilesDiff)
	srv.HandleProtected("/api/configlayer/files/applies", api.ConfigLayerFilesApplies)
	srv.HandleProtected("/api/configlayer/notices/dismiss", api.ConfigLayerNoticesDismiss)
	srv.HandleProtected("/api/configlayer/diag", api.ConfigLayerDiag)
	srv.HandleProtected("/api/configlayer/sources", api.ConfigSources)
	srv.HandleProtected("/api/configlayer/sources/preview", api.ConfigSourcesPreview)
	srv.HandleProtected("/api/configlayer/sources/add", api.ConfigSourcesAdd)
	srv.HandleProtected("/api/configlayer/sources/update", api.ConfigSourcesUpdate)
	srv.HandleProtected("/api/configlayer/sources/delete", api.ConfigSourcesDelete)
	srv.HandleProtected("/api/configlayer/sources/refresh", api.ConfigSourcesRefresh)
	srv.HandleProtected("/api/configlayer/sources/reveal", api.ConfigSourcesReveal)
	srv.HandleProtected("/api/configlayer/sources/diagnostics", api.ConfigSourcesDiagnostics)
	srv.HandleProtected("/api/configlayer/sources/nodes/preview", api.ConfigSourcesNodePreview)
	srv.HandleProtected("/api/configlayer/sources/nodes/raw", api.ConfigSourcesNodeRaw)
	srv.HandleProtected("/api/configlayer/sources/nodes/save", api.ConfigSourcesNodeSave)
	srv.HandleProtected("/api/configlayer/sources/nodes/delete", api.ConfigSourcesNodeDelete)
	srv.HandleProtected("/api/configlayer/routing", api.ConfigRouting)
	srv.HandleProtected("/api/configlayer/proxies", api.ConfigProxies)
	srv.HandleProtected("/api/configlayer/proxies/now", api.ConfigProxiesNow)
	srv.HandleProtected("/api/configlayer/proxies/results", api.ConfigProxiesResults)
	srv.HandleProtected("/api/configlayer/proxies/ping", api.ConfigProxiesPing)
	srv.HandleProtected("/api/configlayer/proxies/ping/cancel", api.ConfigProxiesPingCancel)
	srv.HandleProtected("/api/configlayer/proxies/speedtest", api.ConfigSpeedtest)
	srv.HandleProtected("/api/configlayer/proxies/speedtest/start", api.ConfigSpeedtestStart)
	srv.HandleProtected("/api/configlayer/proxies/speedtest/cancel", api.ConfigSpeedtestCancel)
	srv.HandleProtected("/api/configlayer/proxies/speedtest/settings", api.ConfigSpeedtestSettings)
	srv.HandleProtected("/api/configlayer/proxies/confirm", api.ConfigProxiesConfirm)
	srv.HandleProtected("/api/configlayer/routing/groups/save", api.ConfigRoutingGroupsSave)
	srv.HandleProtected("/api/configlayer/routing/groups/preview", api.ConfigRoutingGroupsPreview)
	srv.HandleProtected("/api/configlayer/routing/groups/delete", api.ConfigRoutingGroupsDelete)
	srv.HandleProtected("/api/configlayer/routing/impact", api.ConfigRoutingImpact)
	srv.HandleProtected("/api/configlayer/routing/rules/save", api.ConfigRoutingRulesSave)
	srv.HandleProtected("/api/configlayer/routing/rules/delete", api.ConfigRoutingRulesDelete)
	srv.HandleProtected("/api/configlayer/routing/rules/move", api.ConfigRoutingRulesMove)
	srv.HandleProtected("/api/configlayer/routing/rules/enable", api.ConfigRoutingRulesEnable)
	srv.HandleProtected("/api/configlayer/routing/final", api.ConfigRoutingFinal)
	srv.HandleProtected("/api/configlayer/routing/probe", api.ConfigRoutingProbe)
	srv.HandleProtected("/api/configlayer/routing/take", api.ConfigRoutingTake)
	srv.HandleProtected("/api/configlayer/routing/release", api.ConfigRoutingRelease)
	srv.HandleProtected("/api/configlayer/routing/takeover", api.ConfigRoutingTakeover)
	srv.HandleProtected("/api/configlayer/routing/reclaim", api.ConfigRoutingReclaim)
	srv.HandleProtected("/api/configlayer/routing/mihomo", api.ConfigRoutingMihomo)
	srv.HandleProtected("/api/configlayer/routing/select", api.ConfigRoutingSelect)
	srv.HandleProtected("/api/configlayer/routing/schedule/save", api.ConfigRoutingScheduleSave)
	srv.HandleProtected("/api/configlayer/routing/schedule/delete", api.ConfigRoutingScheduleDelete)
	srv.HandleProtected("/api/configlayer/routing/schedule/enabled", api.ConfigRoutingScheduleEnabled)
	srv.HandleProtected("/api/configlayer/routing/schedule/restore", api.ConfigRoutingScheduleRestore)
	srv.HandleProtected("/api/configlayer/routing/lists", api.ConfigRoutingLists)
	srv.HandleProtected("/api/configlayer/routing/presets", api.ConfigRoutingPresets)
	srv.HandleProtected("/api/configlayer/routing/presets/plan", api.ConfigRoutingPresetsPlan)
	srv.HandleProtected("/api/configlayer/routing/presets/apply", api.ConfigRoutingPresetsApply)
	srv.HandleProtected("/api/configlayer/cores", api.ConfigCores)
	srv.HandleProtected("/api/configlayer/cores/takeover", api.ConfigCoresTakeover)
	srv.HandleProtected("/api/configlayer/cores/take", api.ConfigCoresTake)
	srv.HandleProtected("/api/configlayer/cores/save", api.ConfigCoresSave)
	srv.HandleProtected("/api/configlayer/cores/preset", api.ConfigCoresPreset)
	srv.HandleProtected("/api/configlayer/cores/release", api.ConfigCoresRelease)
	srv.HandleProtected("/api/configlayer/cores/force-proxy", api.ConfigCoresForceProxy)
	srv.HandleProtected("/api/configlayer/cores/raw/parse", api.ConfigCoresRawParse)
	srv.HandleProtected("/api/configlayer/cores/reclaim", api.ConfigCoresReclaim)
	srv.HandleProtected("/api/configlayer/cores/access-log", api.ConfigCoresAccessLog)
	srv.HandleProtected("/api/configlayer/cores/fill", api.ConfigCoresFill)
	srv.HandleProtected("/api/configlayer/dns", api.ConfigDNS)
	srv.HandleProtected("/api/configlayer/dns/", api.ConfigDNSAction)
	srv.HandleProtected("/api/configlayer/legacy", api.ConfigLayerLegacy)
	srv.HandleProtected("/api/configlayer/legacy/close", api.LegacyClose)
	srv.HandleProtected("/api/configlayer/legacy/clean", api.LegacyClean)
	srv.HandleProtected("/api/configlayer/wizard", api.ConfigLayerWizard)
	srv.HandleProtected("/api/configlayer/wizard/close", api.ConfigLayerWizardClose)
	srv.HandleProtected("/api/configlayer/wizard/hide", api.ConfigLayerWizardHide)
	srv.HandleProtected("/api/configlayer/wizard/reset", api.ConfigLayerWizardReset)
	srv.HandleProtected("/api/configlayer/geodata", api.ConfigGeodata)
	srv.HandleProtected("/api/configlayer/geodata/output", api.ConfigGeodataOutput)
	srv.HandleProtected("/api/configlayer/geodata/run", api.ConfigGeodataRun)
	srv.HandleProtected("/api/configlayer/geodata/jq", api.ConfigGeodataJQ)
	srv.HandleProtected("/api/configlayer/geodata/schedule", api.ConfigGeodataSchedule)
	srv.HandleProtected("/api/configlayer/geodata/cron", api.ConfigGeodataCron)
	srv.HandleProtected("/api/configlayer/geodata/probe", api.ConfigGeodataProbe)
	srv.HandleProtected("/api/configlayer/geodata/preview", api.ConfigGeodataPreview)
	srv.HandleProtected("/api/configlayer/geodata/write", api.ConfigGeodataWrite)
	srv.HandleProtected("/api/configlayer/geodata/impact", api.ConfigGeodataImpact)
	srv.HandleProtected("/api/configlayer/geodata/drop", api.ConfigGeodataDrop)
	srv.HandleProtected("/api/configlayer/geodata/restore", api.ConfigGeodataRestore)
	srv.HandleProtected("/api/configlayer/geodata/tags", api.ConfigGeodataTags)
	srv.HandleProtected("/api/configlayer/geodata/entries", api.ConfigGeodataEntries)
	srv.HandleProtected("/api/configlayer/geodata/lookup", api.ConfigGeodataLookup)

	log.Printf("XKeen Control Panel v%s starting... (Go: %s, GOMEMLIMIT: %s, GOGC: %s, GOEXPERIMENT: %s)",
		strings.TrimPrefix(Version, "v"), runtime.Version(), effectiveMemLimit, effectiveGC, goExp)
	// Сроки, сокращённые обвязкой стенда (XCP_RT_*): смоук читает эти строки после
	// последнего баннера старта. Без переменных строк нет.
	for _, n := range rtenv.Notes() {
		log.Printf("xcp-rt: %s", n)
	}
	if cfg.Auth.PasswordHash == "" {
		log.Printf("⚠️  No password set. Please visit https://<router-ip>:%d to complete setup.", cfg.Port)
	}

	// Graceful shutdown on SIGINT/SIGTERM
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	srvErrCh := make(chan error, 1)
	go func() {
		if err := srv.Start(); err != nil {
			srvErrCh <- err
		}
	}()

	select {
	case sig := <-sigCh:
		// Срок — до первой строки журнала: остановку ничто не задерживает до него.
		stops.arm(shutdownDeadline, fatalf)
		log.Printf("Received signal %s, shutting down...", sig)
		stops.enter("http")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownHTTPTimeout)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("Shutdown error: %v", err)
		}
	case err := <-srvErrCh:
		if !errors.Is(err, http.ErrServerClosed) {
			fatalf("Server error: %v", err)
		}
		// If the server was closed (e.g. during update restart), wait for either a signal
		// or for the update process to call os.Exit().
		sig := <-sigCh
		stops.arm(shutdownDeadline, fatalf)
		log.Printf("Received signal %s during restart, exiting...", sig)
	}
	log.Println("Server stopped.")
}

// pingNodeTLS проверяет доступность сервера узла по TLS (рукопожатие по адресу,
// порту и SNI узла). Проверка сертификата не нужна: важна достижимость сервера.
// Узел без TLS и Reality (Shadowsocks, VMess и подобные) TLS не отвечает никогда,
// поэтому для него проверяется TCP-соединение с адресом и портом. Протоколы
// поверх UDP (hysteria2, tuic, wireguard) проверяются по TLS через TCP, но их
// серверы QUIC/WireGuard на TCP-порту не отвечают: такая проверка заведомо
// неуспешна, и без запущенного Mihomo (пинг через его API) повторный выбор не
// считает UDP-узел «ответившим»: он остаётся в выборе лишь как первый по порядку,
// когда не ответил никто (answered=false, уведомление честно говорит «ни один узел
// не ответил»). Срок ожидания задаёт ctx; сама проверка ограничена пятью секундами.
func pingNodeTLS(ctx context.Context, n nodes.Node) error {
	if n.TLS == nil && n.Reality == nil && !nodeOverUDP(n.Protocol) {
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var d net.Dialer
		conn, err := d.DialContext(dctx, "tcp", net.JoinHostPort(n.Host, strconv.Itoa(n.Port)))
		if err != nil {
			return err
		}
		return conn.Close()
	}
	sni := ""
	if n.TLS != nil {
		sni = n.TLS.SNI
	}
	dest := net.JoinHostPort(n.Host, strconv.Itoa(n.Port))
	type result struct {
		res *services.TLSPingResult
		err error
	}
	ch := make(chan result, 1)
	go func() {
		res, err := services.TLSPing(dest, sni, nil, true)
		ch <- result{res, err}
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case out := <-ch:
		if out.err != nil {
			return out.err
		}
		if out.res == nil || !out.res.OK {
			return errors.New("сервер узла недоступен по TLS")
		}
		return nil
	}
}

// nodeOverUDP сообщает, что протокол узла работает поверх UDP: TCP-соединение с
// его портом ничего не доказывает.
func nodeOverUDP(protocol string) bool {
	switch protocol {
	case "hysteria2", "hysteria", "tuic", "wireguard":
		return true
	}
	return false
}

// installedKernelBinary — путь бинарника ядра, если он есть на диске; иначе
// пустая строка (ядро не установлено). Версия не определяется (BinaryPath, не Get):
// путь нужен слою «Конфигурация» и сервису источников, ждать операции XKeen им незачем.
func installedKernelBinary(kernelSvc *services.KernelService, name string) string {
	path := kernelSvc.BinaryPath(name)
	if path == "" {
		return ""
	}
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}

// wizardXrayTakeable — сколько секций Xray мастер ещё может взять в черновик
// (знаменатель «частично, N из M»: M = N + результат). Признак — «секция в
// черновике» (DesiredCores черновика), тот же, что у счётчика взятых секций слоя
// и у поля cores.xray[id].desired снимка; по нему же диалог шага 2 отбирает
// секции. Владелец секции не годится: дрейф ставит владельца drift и взятой в
// черновик секции, и отпущенной, их по нему не различить. Взятая в черновик
// секция в результат не входит при любом владельце, отпущенная в черновике
// входит — диалог берёт её снова. Заблокированные секции не входят: их взять
// нельзя. false — вид секций или состояние прочитать не удалось.
func wizardXrayTakeable(layer *configlayer.Layer, svc *cores.Service) (int, bool) {
	if layer == nil || svc == nil {
		return 0, false
	}
	view, err := svc.View(configlayer.KernelXray)
	if err != nil {
		return 0, false
	}
	st, err := layer.ReadState()
	if err != nil {
		return 0, false
	}
	desired := configlayer.DesiredCores(st.Draft)
	n := 0
	for _, sec := range view.Sections {
		if sec.Blocked != "" {
			continue
		}
		if desired[configlayer.CoreSectionName(configlayer.KernelXray, sec.ID)].Managed {
			continue
		}
		n++
	}
	return n, true
}

// makeLogFlusher возвращает замыкание, синхронно дописывающее очередь
// AsyncWriter в пределах shutdownLogDrain (WR-06).
func makeLogFlusher(logWriter *utils.AsyncWriter) func() {
	return func() {
		if logWriter != nil {
			logWriter.Flush(shutdownLogDrain)
		}
	}
}

// cleanupStaleDataFiles удаляет осиротевшие временные файлы atomic-* и каталоги
// restore-* из рабочих директорий панели при старте процесса (WR-07).
func cleanupStaleDataFiles(cfg *config.Config) {
	if cfg == nil {
		return
	}
	dirs := []string{
		cfg.DataDir,
		cfg.XRayConfigDir,
		cfg.MihomoConfigDir,
	}
	if cfg.XRayConfigDir != "" {
		dirs = append(dirs, filepath.Join(cfg.XRayConfigDir, "backups"))
	}
	if cfg.MihomoConfigDir != "" {
		dirs = append(dirs,
			filepath.Join(cfg.MihomoConfigDir, "profiles"),
			filepath.Join(cfg.MihomoConfigDir, "backups"),
		)
	}
	if cfg.DataDir != "" {
		dirs = append(dirs,
			filepath.Join(cfg.DataDir, "config_layer", "snapshots"),
			filepath.Join(cfg.DataDir, "config_layer", "diag"),
			filepath.Join(cfg.DataDir, "snapshots"),
			filepath.Join(cfg.DataDir, "kernels"),
			filepath.Join(cfg.DataDir, "backup", "config-layer", "state"),
		)
	}
	if cfg.ConfigPath != "" {
		dirs = append(dirs, filepath.Dir(cfg.ConfigPath))
	}
	tmpDir := ""
	if cfg.DataDir != "" {
		tmpDir = filepath.Join(cfg.DataDir, "tmp")
	}
	utils.CleanupStaleTempFiles(dirs, tmpDir, utils.DefaultMaxAtomicAge, utils.DefaultMaxRestoreAge)
}

// wireTelemetryHooks связывает сервисы телеметрии, лимитов и жизненного цикла
// ядер до вызова их Start():
//   - TrafficQuotaService проверяет живость Mihomo без конфликта ядер;
//   - LimitsService отслеживает PID процесса Xray и сбрасывает счётчики перед
//     рестартом/переключением ядра;
//   - XrayGRPCService и LimitsService используют единый ActiveState().
func wireTelemetryHooks(
	api *handlers.API,
	kernelSvc *services.KernelService,
	limitsSvc *services.LimitsService,
	trafficQuotaSvc *services.TrafficQuotaService,
	xrayGRPCSvc *services.XrayGRPCService,
) {
	limitsSvc.SetActiveKernel(func() string { return kernelSvc.ActiveState().Kernel })
	limitsSvc.SetXrayPIDFunc(func() int {
		for _, st := range kernelSvc.ProcessStates() {
			if st.Name == "xray" && st.Status == "running" {
				return st.PID
			}
		}
		return 0
	})
	limitsSvc.SetXrayCounters(xrayGRPCSvc)

	trafficQuotaSvc.SetKernelAliveCheck(func() bool {
		st := kernelSvc.ActiveState()
		return !st.Conflict && st.Kernel == "mihomo" && slices.Contains(st.Running, "mihomo")
	})
	trafficQuotaSvc.SetConnDeltaHook(limitsSvc.ObserveMihomo)
	limitsSvc.SetMihomoState(trafficQuotaSvc.StreamState)

	xrayGRPCSvc.SetActiveKernelFunc(func() string { return kernelSvc.ActiveState().Kernel })

	if xSvc := api.XKeenService(); xSvc != nil {
		xSvc.SetBeforeLifecycleHook(func() {
			limitsSvc.FlushXrayCounters(context.Background())
		})
	}
}
