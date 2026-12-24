package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// DefaultPanelPort и DefaultLoopbackPort — дефолтные HTTP/HTTPS-порты панели.
// Именованные константы вместо литералов там, где панель ссылается на свой
// собственный дефолтный адрес (например, в mihomo proxy-provider блоке
// подписки, subscription.go), чтобы рассинхронизация с Default() ниже была
// невозможна при смене дефолтного порта (IN-02 из код-ревью фазы 133).
const (
	DefaultPanelPort    = 8090
	DefaultLoopbackPort = 8091
)

// Диапазоны и дефолты TTL сессии (D-05, D-06). Диапазоны — решение
// планировщика (Claude's Discretion, 134-RESEARCH.md A5): idle 1ч..30д
// (720ч), absolute 1..365 дней.
const (
	DefaultSessionIdleTTLHours    = 24
	DefaultSessionAbsoluteTTLDays = 30
	MinSessionIdleTTLHours        = 1
	MaxSessionIdleTTLHours        = 720
	MinSessionAbsoluteTTLDays     = 1
	MaxSessionAbsoluteTTLDays     = 365
)

// Config represents the main application configuration structure.
//
// After Load(), a single *Config is shared between the HTTP handler
// goroutines (internal/handlers) and the SIGHUP hot-password-reload
// goroutine (cmd/xcp/main.go, D-22): several of its fields are mutated at
// runtime by any of these goroutines and read back wholesale by Save()'s
// reflection-based json.Marshal. mu guards every such read/write so that
// concurrent field writes never race with each other or with Save's marshal
// (134-REVIEW CR-01). mu is unexported and excluded from JSON (un-exported
// fields are never marshaled) — callers outside this package use the
// Lock/Unlock/RLock/RUnlock wrappers below.
type Config struct {
	mu sync.RWMutex

	Port            int         `json:"port"`
	LoopbackPort    int         `json:"loopback_port"`
	XRayConfigDir   string      `json:"xray_config_dir"`
	XRayAPIPort     int         `json:"xray_api_port"`
	XKeenBinary     string      `json:"xkeen_binary"`
	MihomoConfigDir string      `json:"mihomo_config_dir"`
	MihomoBinary    string      `json:"mihomo_binary"`
	XrayBinary      string      `json:"xray_binary"`
	MihomoAPIURL    string      `json:"mihomo_api_url"`
	AllowedRoots    []string    `json:"allowed_roots"`
	LogLevel        string      `json:"log_level"`
	LogPath         string      `json:"log_path"`
	XCPLogPath      string      `json:"xcp_log_path"`
	LogSources      []string    `json:"log_sources"`
	DataDir         string      `json:"data_dir"`
	Auth            AuthConfig  `json:"auth"`
	HTTPS           HTTPSConfig `json:"https"`
	MihomoSecret    string      `json:"mihomo_secret"`
	UpdateChannel   string      `json:"update_channel"` // stable, beta
	// Фоновая проверка обновлений (уведомления) и автоустановка в окно времени
	UpdateAutoCheck     bool             `json:"update_auto_check"`
	UpdateAutoInstall   bool             `json:"update_auto_install"`
	UpdateInstallWindow string           `json:"update_install_window"` // "HH:MM-HH:MM", местное время роутера
	DevMode             bool             `json:"dev_mode"`
	DashboardLayout     *DashboardLayout `json:"dashboard_layout,omitempty"`
	ConfigPath          string           `json:"-"`

	// NeedsSave и Migrations — служебные поля, не сериализуются. Load()
	// выставляет их, когда конфиг на диске содержит устаревшие ключи
	// (session_timeout_hours, secure_cookie) или значения вне допустимого
	// диапазона; main.go пишет Migrations в xcp.log и пересохраняет конфиг
	// при NeedsSave (лог-файл на момент самого Load() ещё не настроен).
	NeedsSave  bool     `json:"-"`
	Migrations []string `json:"-"`
}

// AuthConfig represents the configuration settings for authentication and session management.
type AuthConfig struct {
	PasswordHash           string `json:"password_hash"`
	SessionIdleTTLHours    int    `json:"session_idle_ttl_hours"`
	SessionAbsoluteTTLDays int    `json:"session_absolute_ttl_days"`
	MaxLoginAttempts       int    `json:"max_login_attempts"`
	LockoutDuration        int    `json:"lockout_duration_minutes"`
}

// HTTPSConfig represents the settings for enabling/configuring HTTPS on the control panel.
type HTTPSConfig struct {
	// Enabled принудительно true после Load() (D-12, 134-06): панель
	// работает только по HTTPS, флаг из файла больше не отключает TLS.
	// Поле оставлено в конфиге и структуре: старый бинарник при откате,
	// прочитав "enabled": true из уже смигрированного файла, тоже
	// останется на HTTPS.
	Enabled  bool   `json:"enabled"`
	CertPath string `json:"cert_path"`
	KeyPath  string `json:"key_path"`
}

// DashboardLayout хранит пользовательский порядок и скрытые карточки дашборда.
type DashboardLayout struct {
	Order  []string `json:"order,omitempty"`
	Hidden []string `json:"hidden,omitempty"`
}

// Белый список идентификаторов карточек дашборда и критичные карточки,
// которые нельзя скрывать.
var (
	DashboardWidgetIDs = []string{
		"problems",
		"services",
		"resources",
		"traffic",
		"quick_actions",
		"system_info",
	}
	DashboardCriticalWidgets = []string{
		"problems",
		"services",
	}

	ErrInvalidDashboardLayout  = errors.New("invalid dashboard_layout")
	ErrDashboardCriticalWidget = errors.New("critical dashboard widget cannot be hidden")
)

// ValidateDashboardLayout проверяет раскладку карточек дашборда: допустимы
// только известные ID из DashboardWidgetIDs без дубликатов, а критичные
// карточки (DashboardCriticalWidgets) не могут быть скрыты.
func ValidateDashboardLayout(layout *DashboardLayout) error {
	if layout == nil {
		return nil
	}
	if len(layout.Order) > len(DashboardWidgetIDs) {
		return fmt.Errorf("%w: too many entries in order", ErrInvalidDashboardLayout)
	}
	if len(layout.Hidden) > len(DashboardWidgetIDs) {
		return fmt.Errorf("%w: too many entries in hidden", ErrInvalidDashboardLayout)
	}

	seenOrder := make(map[string]struct{}, len(layout.Order))
	for _, id := range layout.Order {
		if !slices.Contains(DashboardWidgetIDs, id) {
			return fmt.Errorf("%w: unknown widget %q in order", ErrInvalidDashboardLayout, id)
		}
		if _, dup := seenOrder[id]; dup {
			return fmt.Errorf("%w: duplicate widget %q in order", ErrInvalidDashboardLayout, id)
		}
		seenOrder[id] = struct{}{}
	}

	seenHidden := make(map[string]struct{}, len(layout.Hidden))
	for _, id := range layout.Hidden {
		if !slices.Contains(DashboardWidgetIDs, id) {
			return fmt.Errorf("%w: unknown widget %q in hidden", ErrInvalidDashboardLayout, id)
		}
		if _, dup := seenHidden[id]; dup {
			return fmt.Errorf("%w: duplicate widget %q in hidden", ErrInvalidDashboardLayout, id)
		}
		if slices.Contains(DashboardCriticalWidgets, id) {
			return fmt.Errorf("%w: widget %q cannot be hidden", ErrDashboardCriticalWidget, id)
		}
		seenHidden[id] = struct{}{}
	}

	return nil
}

// CloneDashboardLayout возвращает глубокую копию DashboardLayout (или nil).
func CloneDashboardLayout(layout *DashboardLayout) *DashboardLayout {
	if layout == nil {
		return nil
	}
	clone := &DashboardLayout{}
	if layout.Order != nil {
		clone.Order = append([]string(nil), layout.Order...)
	}
	if layout.Hidden != nil {
		clone.Hidden = append([]string(nil), layout.Hidden...)
	}
	return clone
}

func findXKeen() string {
	paths := []string{
		"/opt/sbin/xkeen",
		"/opt/bin/xkeen",
		"/usr/local/bin/xkeen",
		"/usr/bin/xkeen",
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	// Try which
	if path, err := exec.LookPath("xkeen"); err == nil {
		return path
	}
	return "/opt/sbin/xkeen" // fallback
}

// Default returns the default configuration for the application.
func Default() *Config {
	return &Config{
		Port:            DefaultPanelPort,
		LoopbackPort:    DefaultLoopbackPort,
		XRayConfigDir:   "/opt/etc/xray/configs",
		XRayAPIPort:     10085,
		XKeenBinary:     findXKeen(),
		MihomoConfigDir: "/opt/etc/mihomo",
		MihomoBinary:    "/opt/sbin/mihomo",
		XrayBinary:      "/opt/sbin/xray",
		MihomoAPIURL:    "http://127.0.0.1:9090",
		DataDir:         "/opt/etc/xcp",
		LogLevel:        "info",
		LogPath:         "/opt/var/log/xkeen.log",
		XCPLogPath:      "/opt/var/log/xcp.log",
		LogSources:      []string{"/opt/var/log/xkeen.log", "/opt/var/log/xcp.log"},
		AllowedRoots: []string{
			"/opt/etc/xray",
			"/opt/etc/xkeen",
			"/opt/etc/mihomo",
			"/opt/etc/xcp",
			"/opt/var/log",
			"/opt/sbin",
			"/opt/bin",
		},
		Auth: AuthConfig{
			PasswordHash:           "",
			SessionIdleTTLHours:    DefaultSessionIdleTTLHours,
			SessionAbsoluteTTLDays: DefaultSessionAbsoluteTTLDays,
			MaxLoginAttempts:       5,
			LockoutDuration:        5,
		},
		HTTPS: HTTPSConfig{
			Enabled:  true,
			CertPath: "",
			KeyPath:  "",
		},
		UpdateChannel:       "stable",
		UpdateAutoCheck:     true,
		UpdateAutoInstall:   false,
		UpdateInstallWindow: "03:00-05:00",
	}
}

// Load reads and parses the configuration file from the given path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cfg := Default()
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, err
	}
	cfg.ConfigPath = path

	if cfg.XRayAPIPort == 0 {
		cfg.XRayAPIPort = 10085
	}

	if cfg.XCPLogPath == "" {
		cfg.XCPLogPath = "/opt/var/log/xcp.log"
	}

	if len(cfg.LogSources) == 0 {
		sources := []string{}
		if cfg.LogPath != "" {
			sources = append(sources, cfg.LogPath)
		} else {
			sources = append(sources, "/opt/var/log/xkeen.log")
		}
		sources = append(sources, cfg.XCPLogPath)
		cfg.LogSources = sources
	} else {
		found := false
		for _, s := range cfg.LogSources {
			if s == cfg.XCPLogPath {
				found = true
				break
			}
		}
		if !found {
			cfg.LogSources = append(cfg.LogSources, cfg.XCPLogPath)
		}
	}

	migrateSessionTTL(cfg, data)
	migrateHTTPSEnabled(cfg, data)
	migrateUpdateChannelFromFile(cfg, data, path)
	if cfg.DashboardLayout != nil {
		if err := ValidateDashboardLayout(cfg.DashboardLayout); err != nil {
			cfg.Migrations = append(cfg.Migrations, fmt.Sprintf(
				"dashboard_layout invalid (%v), reset to default", err))
			cfg.DashboardLayout = nil
			cfg.NeedsSave = true
		}
	}

	return cfg, nil
}

// validIdleHours/validAbsoluteDays — диапазоны допустимых значений TTL
// сессии (см. константы выше).
func validIdleHours(h int) bool {
	return h >= MinSessionIdleTTLHours && h <= MaxSessionIdleTTLHours
}

func validAbsoluteDays(d int) bool {
	return d >= MinSessionAbsoluteTTLDays && d <= MaxSessionAbsoluteTTLDays
}

// ValidSessionTTL проверяет, что оба TTL сессии (idle-часы, absolute-дни)
// находятся в допустимых диапазонах.
func ValidSessionTTL(idleHours, absDays int) bool {
	return validIdleHours(idleHours) && validAbsoluteDays(absDays)
}

// authTTLProbe читает сырой JSON конфига отдельно от основного Unmarshal —
// нужно различить «ключа нет в файле» (nil-указатель) от «ключ есть и равен
// нулю», что обычный Unmarshal в cfg такого различия не даёт (отсутствующее
// поле и нулевое значение неразличимы после заполнения из Default()).
type authTTLProbe struct {
	Auth struct {
		IdleHours            *int `json:"session_idle_ttl_hours"`
		AbsoluteDays         *int `json:"session_absolute_ttl_days"`
		LegacySessionTimeout *int `json:"session_timeout_hours"`
	} `json:"auth"`
}

// migrateSessionTTL реализует D-06: legacy session_timeout_hours переносится
// в session_idle_ttl_hours и удаляется из файла вместе с secure_cookie;
// значения TTL вне допустимого диапазона заменяются дефолтами. Не логирует
// сама (лог-файл на этом этапе main() ещё не настроен) — только копит
// cfg.Migrations и выставляет cfg.NeedsSave, чтобы main.go записал строки в
// xcp.log и пересохранил конфиг уже после настройки логирования.
func migrateSessionTTL(cfg *Config, data []byte) {
	var probe authTTLProbe
	if err := json.Unmarshal(data, &probe); err != nil {
		return
	}

	if probe.Auth.IdleHours == nil {
		if probe.Auth.LegacySessionTimeout != nil && validIdleHours(*probe.Auth.LegacySessionTimeout) {
			cfg.Auth.SessionIdleTTLHours = *probe.Auth.LegacySessionTimeout
			cfg.NeedsSave = true
			cfg.Migrations = append(cfg.Migrations, fmt.Sprintf(
				"auth.session_timeout_hours=%d migrated to auth.session_idle_ttl_hours",
				*probe.Auth.LegacySessionTimeout))
		}
		// Иначе новый ключ отсутствует, а legacy нет или вне диапазона —
		// в cfg.Auth.SessionIdleTTLHours уже лежит дефолт из Default().
	}

	if probe.Auth.LegacySessionTimeout != nil {
		cfg.NeedsSave = true // legacy-ключ должен исчезнуть из файла при Save
	}
	// secure_cookie не пробится отдельно: поле убрано из AuthConfig целиком,
	// поэтому Save() уже не пишет его — переписывать файл специально ради
	// этого ключа не нужно (в отличие от session_timeout_hours, чьё СТАРОЕ
	// значение нужно было прочитать перед тем, как оно перестанет
	// парситься).

	if !validIdleHours(cfg.Auth.SessionIdleTTLHours) {
		cfg.Migrations = append(cfg.Migrations, fmt.Sprintf(
			"auth.session_idle_ttl_hours=%d out of range, reset to default %d",
			cfg.Auth.SessionIdleTTLHours, DefaultSessionIdleTTLHours))
		cfg.Auth.SessionIdleTTLHours = DefaultSessionIdleTTLHours
		cfg.NeedsSave = true
	}
	if !validAbsoluteDays(cfg.Auth.SessionAbsoluteTTLDays) {
		cfg.Migrations = append(cfg.Migrations, fmt.Sprintf(
			"auth.session_absolute_ttl_days=%d out of range, reset to default %d",
			cfg.Auth.SessionAbsoluteTTLDays, DefaultSessionAbsoluteTTLDays))
		cfg.Auth.SessionAbsoluteTTLDays = DefaultSessionAbsoluteTTLDays
		cfg.NeedsSave = true
	}
}

// httpsProbe читает сырой JSON конфига отдельно от основного Unmarshal, тем
// же приёмом, что и authTTLProbe: указатель различает «ключа нет в файле» от
// «ключ есть и равен false» — обычный Unmarshal в cfg этого не различает,
// потому что Default() уже заполнил поле значением true.
type httpsProbe struct {
	HTTPS struct {
		Enabled *bool `json:"enabled"`
	} `json:"https"`
}

// migrateHTTPSEnabled реализует D-12: панель работает только по HTTPS,
// флаг https.enabled из файла больше не может её отключить.
// "enabled": false в файле мигрирует в true с записью в cfg.Migrations и
// cfg.NeedsSave (лог-файл на этом этапе main() ещё не настроен — как и
// migrateSessionTTL, эта функция не логирует сама). После неё
// cfg.HTTPS.Enabled всегда true, независимо от того, что было в файле или в
// probe.
func migrateHTTPSEnabled(cfg *Config, data []byte) {
	var probe httpsProbe
	if err := json.Unmarshal(data, &probe); err == nil {
		if probe.HTTPS.Enabled != nil && !*probe.HTTPS.Enabled {
			cfg.Migrations = append(cfg.Migrations,
				"https.enabled=false is ignored: panel is HTTPS-only, migrated to true")
			cfg.NeedsSave = true
		}
	}
	cfg.HTTPS.Enabled = true
}

// channelProbe читает сырой JSON конфига отдельно от основного Unmarshal —
// указатель различает «ключа update_channel нет в файле (или пустой)» от
// «ключ явно задан» (Default() уже заполнил поле значением "stable").
type channelProbe struct {
	UpdateChannel *string `json:"update_channel"`
	DataDir       *string `json:"data_dir"`
}

// readValidChannelFile читает файл channel в каталоге dir и возвращает
// значение строго по белому списку ("stable" | "beta"), иначе "".
func readValidChannelFile(dir string) string {
	if dir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(dir, "channel"))
	if err != nil {
		return ""
	}
	ch := strings.TrimSpace(string(raw))
	if ch == "stable" || ch == "beta" {
		return ch
	}
	return ""
}

// migrateUpdateChannelFromFile синхронизирует cfg.UpdateChannel с файлом
// $DataDir/channel, если поле update_channel отсутствует или пусто в сыром
// JSON config.json (например, после установки без этого поля). Не логирует
// сама (лог-файл на этапе Load() ещё не настроен) — копит cfg.Migrations и
// выставляет cfg.NeedsSave = true.
func migrateUpdateChannelFromFile(cfg *Config, data []byte, configPath string) {
	var probe channelProbe
	if err := json.Unmarshal(data, &probe); err == nil {
		if probe.UpdateChannel != nil && strings.TrimSpace(*probe.UpdateChannel) != "" {
			return
		}
	}

	dir := ""
	if probe.DataDir != nil && strings.TrimSpace(*probe.DataDir) != "" {
		dir = cfg.DataDir
	} else if configPath != "" {
		dir = filepath.Dir(configPath)
	}
	if dir == "" {
		dir = cfg.DataDir
	}

	ch := readValidChannelFile(dir)
	if ch == "" && probe.DataDir != nil && configPath != "" {
		if cfgDir := filepath.Dir(configPath); cfgDir != "" && cfgDir != dir {
			ch = readValidChannelFile(cfgDir)
			if ch != "" {
				dir = cfgDir
			}
		}
	}
	if ch == "" {
		if strings.TrimSpace(cfg.UpdateChannel) == "" {
			cfg.UpdateChannel = "stable"
		}
		return
	}

	if cfg.UpdateChannel != ch {
		cfg.Migrations = append(cfg.Migrations, fmt.Sprintf(
			"update_channel=%s synced from %s", ch, filepath.Join(dir, "channel")))
	}
	cfg.UpdateChannel = ch
	cfg.NeedsSave = true
}

// ApplyChannelFromFile подхватывает канал из файла channel в каталоге конфига
// (или DataDir), когда config.json ещё отсутствует на диске и создаётся из Default().
func ApplyChannelFromFile(cfg *Config, configPath string) {
	if cfg == nil {
		return
	}
	dir := ""
	if configPath != "" {
		dir = filepath.Dir(configPath)
	}
	if dir == "" {
		dir = cfg.DataDir
	}
	ch := readValidChannelFile(dir)
	if ch == "" && cfg.DataDir != "" && cfg.DataDir != dir {
		ch = readValidChannelFile(cfg.DataDir)
	}
	if ch != "" {
		cfg.UpdateChannel = ch
	}
}

// Lock/Unlock/RLock/RUnlock guard concurrent access to the runtime-mutable
// fields of a shared *Config (134-REVIEW CR-01). Every direct field write
// made after Load() from a goroutine that may run concurrently with other
// requests or with Save must be bracketed with Lock/Unlock; Save takes
// RLock for the duration of its marshal so writers and the marshal never
// observe each other's torn writes.
func (c *Config) Lock()    { c.mu.Lock() }
func (c *Config) Unlock()  { c.mu.Unlock() }
func (c *Config) RLock()   { c.mu.RLock() }
func (c *Config) RUnlock() { c.mu.RUnlock() }

// Save writes the given configuration to the specified path atomically.
func Save(path string, cfg *Config) error {
	cfg.mu.RLock()
	data, _ := json.MarshalIndent(cfg, "", "  ")
	cfg.mu.RUnlock()
	os.MkdirAll(filepath.Dir(path), 0755)
	return utils.AtomicWriteFile(path, data, 0600)
}

// SavePasswordHash updates the password hash in the configuration and saves it to the specified path.
func (c *Config) SavePasswordHash(path string, hash string) error {
	c.mu.Lock()
	c.Auth.PasswordHash = hash
	c.mu.Unlock()
	return Save(path, c)
}
