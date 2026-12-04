package handlers

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routerprofile"
)

type SystemStats struct {
	Memory struct {
		Total uint64 `json:"total"`
		Used  uint64 `json:"used"`
		Free  uint64 `json:"free"`
	} `json:"memory"`
	Disk struct {
		Total uint64 `json:"total"`
		Used  uint64 `json:"used"`
		Free  uint64 `json:"free"`
	} `json:"disk"`
	Load   [3]float64 `json:"load"`
	Uptime struct {
		Seconds float64 `json:"seconds"`
		Days    int     `json:"days"`
		Hours   int     `json:"hours"`
		Minutes int     `json:"minutes"`
	} `json:"uptime"`
	GoRuntime struct {
		Goroutines int    `json:"goroutines"`
		HeapAlloc  uint64 `json:"heap_alloc"`
		HeapSys    uint64 `json:"heap_sys"`
		NumGC      uint32 `json:"num_gc"`
		GoVersion  string `json:"go_version"`
		GOMAXPROCS int    `json:"gomaxprocs"`
		GOARCH     string `json:"goarch"`
	} `json:"go_runtime"`
	RouterModel    string   `json:"router_model"`
	Hostname       string   `json:"hostname"`
	WANStatus      string   `json:"wan_status"`
	DefaultGateway string   `json:"default_gateway"`
	DNSServers     []string `json:"dns_servers"`
	DNSResolving   bool     `json:"dns_resolving"`
	InvalidConfig  bool     `json:"invalid_config"`
	// New fields for reference-matching System Info card
	Platform      string                 `json:"platform"`
	KernelVersion string                 `json:"kernel_version"`
	IPInterface   string                 `json:"ip_interface"`
	Timezone      string                 `json:"timezone"`
	ConfigPath    string                 `json:"config_path"`
	ConfigLines   int                    `json:"config_lines"`
	BootTime      string                 `json:"boot_time"`
	SSLCertDays   int                    `json:"ssl_cert_days"`
	RouterProfile *routerprofile.Profile `json:"router_profile,omitempty"`
}

func (a *API) SetRouterProfileService(svc *routerprofile.Service) {
	a.routerProfileSvc = svc
}

func (a *API) SystemStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	stats := SystemStats{}
	if a.routerProfileSvc != nil {
		profile := a.routerProfileSvc.Snapshot()
		stats.RouterProfile = &profile
	}

	// Memory from /proc/meminfo
	if data, err := os.ReadFile("/proc/meminfo"); err == nil {
		scanner := bufio.NewScanner(strings.NewReader(string(data)))
		for scanner.Scan() {
			line := scanner.Text()
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			key := strings.TrimSuffix(fields[0], ":")
			val, _ := strconv.ParseUint(fields[1], 10, 64)
			val *= 1024 // kB to bytes

			switch key {
			case "MemTotal":
				stats.Memory.Total = val
			case "MemAvailable":
				stats.Memory.Free = val
			}
		}
		stats.Memory.Used = stats.Memory.Total - stats.Memory.Free
	}

	// Load average from /proc/loadavg
	if data, err := os.ReadFile("/proc/loadavg"); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) >= 3 {
			stats.Load[0], _ = strconv.ParseFloat(fields[0], 64)
			stats.Load[1], _ = strconv.ParseFloat(fields[1], 64)
			stats.Load[2], _ = strconv.ParseFloat(fields[2], 64)
		}
	}

	// Uptime from /proc/uptime
	if data, err := os.ReadFile("/proc/uptime"); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) >= 1 {
			seconds, _ := strconv.ParseFloat(fields[0], 64)
			stats.Uptime.Seconds = seconds
			stats.Uptime.Days = int(seconds) / 86400
			stats.Uptime.Hours = (int(seconds) % 86400) / 3600
			stats.Uptime.Minutes = (int(seconds) % 3600) / 60
		}
	}

	// Go runtime stats
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	stats.GoRuntime.Goroutines = runtime.NumGoroutine()
	stats.GoRuntime.HeapAlloc = m.HeapAlloc
	stats.GoRuntime.HeapSys = m.HeapSys
	stats.GoRuntime.NumGC = m.NumGC
	stats.GoRuntime.GoVersion = runtime.Version()
	stats.GoRuntime.GOMAXPROCS = runtime.GOMAXPROCS(0)
	stats.GoRuntime.GOARCH = runtime.GOARCH

	// Router telemetry and network diagnostic fields
	stats.RouterModel = getRouterModel()
	stats.Hostname, _ = os.Hostname()
	stats.WANStatus, stats.DefaultGateway = getWANStats()
	stats.DNSServers = getDNSServers()
	stats.DNSResolving = dnsResolvingCached()
	stats.InvalidConfig = a.checkActiveConfigsInvalid()

	// Extended system info for reference-matching UI
	stats.Platform = runtime.GOOS + "/" + runtime.GOARCH
	stats.KernelVersion = getKernelVersion()
	stats.IPInterface = getPrimaryLANIP()
	stats.Timezone = getSystemTimezone()
	stats.ConfigPath = "/opt/etc/xkeen/"
	stats.ConfigLines = countDirLines(a.cfg.XRayConfigDir) + countDirLines(a.cfg.MihomoConfigDir)
	if stats.Uptime.Seconds > 0 {
		bootTime := time.Now().Add(-time.Duration(stats.Uptime.Seconds) * time.Second)
		stats.BootTime = bootTime.Format("02.01.06 15:04:05") + " " + getUTCOffset()
	}

	// Disk space calculation using Statfs
	var stat syscall.Statfs_t
	var diskErr error
	if diskErr = syscall.Statfs("/opt", &stat); diskErr != nil {
		diskErr = syscall.Statfs("/", &stat)
	}

	if diskErr != nil {
		// Mock fallback (512 MB total, 100 MB free)
		stats.Disk.Total = 512 * 1024 * 1024
		stats.Disk.Free = 100 * 1024 * 1024
		stats.Disk.Used = stats.Disk.Total - stats.Disk.Free
	} else {
		stats.Disk.Total = stat.Blocks * uint64(stat.Bsize)
		stats.Disk.Free = stat.Bavail * uint64(stat.Bsize)
		stats.Disk.Used = stats.Disk.Total - stats.Disk.Free
	}

	stats.SSLCertDays = a.getSSLCertDays()

	a.jsonResponse(w, stats)
}

func (a *API) getSSLCertDays() int {
	if !a.cfg.HTTPS.Enabled {
		return -1
	}

	a.sslDaysCacheMutex.Lock()
	if time.Since(a.sslDaysCacheTime) < 1*time.Minute {
		days := a.sslDaysCache
		a.sslDaysCacheMutex.Unlock()
		return days
	}
	a.sslDaysCacheMutex.Unlock()

	certPath := a.cfg.HTTPS.CertPath
	if certPath == "" {
		certPath = filepath.Join(a.cfg.DataDir, "ssl", "cert.pem")
	}

	days := a.calculateSSLCertDays(certPath)

	a.sslDaysCacheMutex.Lock()
	a.sslDaysCache = days
	a.sslDaysCacheTime = time.Now()
	a.sslDaysCacheMutex.Unlock()

	return days
}

func (a *API) calculateSSLCertDays(certPath string) int {
	certBytes, err := os.ReadFile(certPath)
	if err != nil {
		return -1
	}

	block, _ := pem.Decode(certBytes)
	if block == nil || block.Type != "CERTIFICATE" {
		return -1
	}

	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return -1
	}

	days := int(time.Until(cert.NotAfter).Hours() / 24)
	if days < 0 {
		return 0
	}
	return days
}

func getRouterModel() string {
	for _, path := range []string{"/proc/device-tree/model", "/sys/firmware/devicetree/base/model"} {
		if data, err := os.ReadFile(path); err == nil {
			return strings.TrimSpace(strings.ReplaceAll(string(data), "\x00", ""))
		}
	}
	return "Router"
}

func getWANStats() (string, string) {
	file, err := os.Open("/proc/net/route")
	if err != nil {
		return "offline", ""
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	if scanner.Scan() {
		_ = scanner.Text() // skip header
	}

	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 3 {
			continue
		}
		dest := fields[1]
		gatewayHex := fields[2]
		iface := fields[0]

		if dest == "00000000" {
			ip, err := parseHexIP(gatewayHex)
			if err == nil {
				// If gateway is 0.0.0.0, we just return the interface name
				if ip == "0.0.0.0" {
					return "online", iface
				}
				return "online", fmt.Sprintf("%s (%s)", ip, iface)
			}
			return "online", iface
		}
	}
	return "offline", ""
}

func parseHexIP(hexStr string) (string, error) {
	if len(hexStr) != 8 {
		return "", fmt.Errorf("invalid hex IP length")
	}
	val, err := strconv.ParseUint(hexStr, 16, 32)
	if err != nil {
		return "", err
	}

	b0 := byte(val & 0xff)
	b1 := byte((val >> 8) & 0xff)
	b2 := byte((val >> 16) & 0xff)
	b3 := byte((val >> 24) & 0xff)

	return fmt.Sprintf("%d.%d.%d.%d", b0, b1, b2, b3), nil
}

func getDNSServers() []string {
	var dns []string
	paths := []string{"/etc/resolv.conf", "/opt/etc/resolv.conf"}
	for _, path := range paths {
		if file, err := os.Open(path); err == nil {
			scanner := bufio.NewScanner(file)
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if strings.HasPrefix(line, "nameserver ") {
					fields := strings.Fields(line)
					if len(fields) >= 2 {
						dns = append(dns, fields[1])
					}
				}
			}
			file.Close()
			if len(dns) > 0 {
				break
			}
		}
	}
	return dns
}

func testDNSResolving() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	r := &net.Resolver{}
	addrs, err := r.LookupHost(ctx, "cloudflare.com")
	return err == nil && len(addrs) > 0
}

// dnsCheckTTL — как долго держится результат проверки DNS. Опрос статистики
// идёт раз в 5 с; настоящий запрос имени чаще раза в 30 с не нужен.
const dnsCheckTTL = 30 * time.Second

var (
	dnsCheckMu         sync.Mutex
	dnsCheckOK         bool
	dnsCheckAt         time.Time
	dnsCheckRefreshing bool
)

// dnsResolvingCached отдаёт последний результат testDNSResolving. Первый вызов
// ждёт проверку, дальше устаревший результат обновляется в фоне: ответ
// /api/system/stats не задерживается на время запроса DNS (до 2 с).
func dnsResolvingCached() bool {
	dnsCheckMu.Lock()
	if dnsCheckAt.IsZero() {
		dnsCheckMu.Unlock()
		ok := testDNSResolving()
		dnsCheckMu.Lock()
		dnsCheckOK, dnsCheckAt = ok, time.Now()
		dnsCheckMu.Unlock()
		return ok
	}
	ok := dnsCheckOK
	if time.Since(dnsCheckAt) >= dnsCheckTTL && !dnsCheckRefreshing {
		dnsCheckRefreshing = true
		go func() {
			res := testDNSResolving()
			dnsCheckMu.Lock()
			dnsCheckOK, dnsCheckAt, dnsCheckRefreshing = res, time.Now(), false
			dnsCheckMu.Unlock()
		}()
	}
	dnsCheckMu.Unlock()
	return ok
}

func (a *API) checkActiveConfigsInvalid() bool {
	a.configValCacheMutex.Lock()
	defer a.configValCacheMutex.Unlock()

	// Cache validation status for 30 seconds to avoid high CPU load
	if time.Since(a.configValCacheTime) < 30*time.Second {
		return a.configValCache
	}
	// Пути к бинарникам и состояние ядра берутся ДО замка: код под замком не должен
	// вызывать сервисы, которые сами берут читательский замок вспомогательных запусков.
	// Вложенный RLock при ожидающем писателе (`xkeen -restart`) встаёт в очередь за
	// ним, а писатель ждёт внешний RLock: взаимная блокировка (kernel_exec_gate.go).
	// getBinaryPath версию не определяет (KernelService.BinaryPath).
	xrayBin := a.getBinaryPath("xray")
	mihomoBin := a.getBinaryPath("mihomo")
	st := a.activeKernelState()

	// Пока XKeen запускает или перезапускает ядро, проверка не запускается: XKeen
	// принял бы `xray -test` / `mihomo -t` за само ядро и пропустил запуск
	// (services.TryAcquireKernelHelper). Опрос статуса не ждёт: прежний итог.
	// Под замком нельзя вызывать ничего, что берёт этот замок или ждёт сервисы ядра.
	release, ok := services.TryAcquireKernelHelper()
	if !ok {
		return a.configValCache
	}
	defer release()

	invalid := false

	checkXray := func() bool {
		if xrayBin != "" {
			if _, err := os.Stat(a.cfg.XRayConfigDir); err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, xrayBin, "-test", "-confdir", a.cfg.XRayConfigDir)
				setupXrayCmdEnv(cmd, a.cfg.XRayConfigDir)
				if err := cmd.Run(); err != nil {
					return true
				}
			}
		}
		return false
	}

	checkMihomo := func() bool {
		if mihomoBin != "" {
			if _, err := os.Stat(a.cfg.MihomoConfigDir); err == nil {
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, mihomoBin, "-t", "-d", a.cfg.MihomoConfigDir)
				if err := cmd.Run(); err != nil {
					return true
				}
			}
		}
		return false
	}

	switch {
	case st.Conflict:
		// Запущены оба ядра: проверяются оба конфига
		invalid = checkXray() || checkMihomo()
	case st.Kernel == "xray":
		invalid = checkXray()
	case st.Kernel == "mihomo":
		invalid = checkMihomo()
	default:
		// If no kernel is currently running, validate installed kernels that have configs
		if _, err := os.Stat(a.cfg.MihomoConfigDir); err == nil {
			if checkMihomo() {
				invalid = true
			}
		}
		if !invalid {
			if _, err := os.Stat(a.cfg.XRayConfigDir); err == nil {
				if checkXray() {
					invalid = true
				}
			}
		}
	}

	a.configValCache = invalid
	a.configValCacheTime = time.Now()
	return invalid
}

func getKernelVersion() string {
	if data, err := os.ReadFile("/proc/version"); err == nil {
		fields := strings.Fields(string(data))
		if len(fields) >= 3 {
			return fields[2]
		}
	}
	return ""
}

func getPrimaryLANIP() string {
	// Prefer the LAN bridge interface of Keenetic/Netcraze firmware
	for _, name := range []string{"br0", "br-lan", "eth0"} {
		if iface, err := net.InterfaceByName(name); err == nil {
			if addrs, err := iface.Addrs(); err == nil {
				for _, addr := range addrs {
					if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.To4() != nil && !ipNet.IP.IsLoopback() {
						return ipNet.IP.String()
					}
				}
			}
		}
	}
	// Fallback: first non-loopback IPv4
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
				continue
			}
			if addrs, err := iface.Addrs(); err == nil {
				for _, addr := range addrs {
					if ipNet, ok := addr.(*net.IPNet); ok && ipNet.IP.To4() != nil {
						return ipNet.IP.String()
					}
				}
			}
		}
	}
	return ""
}

// posixTZOffsetRe matches the "std offset" portion of a POSIX TZ string,
// e.g. the "-3" in "MSK-3", "<+03>-3", or the "6" in "CST6CDT".
var posixTZOffsetRe = regexp.MustCompile(`^(?:<[^>]+>|[A-Za-z]+)([+-]?\d+)`)

// posixTZOffsetHours extracts the UTC offset in hours encoded in a POSIX TZ
// string such as "MSK-3" (used by /etc/TZ on OpenWrt/Keenetic/Netcraze/Entware).
// POSIX offsets are inverted relative to everyday usage — the offset is the
// amount added to local time to reach UTC, so local = UTC - offset. That
// makes "MSK-3" (offset -3) an actual UTC+3, not UTC-3.
func posixTZOffsetHours(tz string) (int, bool) {
	m := posixTZOffsetRe.FindStringSubmatch(tz)
	if m == nil {
		return 0, false
	}
	posixOffset, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return -posixOffset, true
}

// systemUTCOffsetHours resolves the router's actual UTC offset in hours.
// It prefers parsing the POSIX offset out of /etc/TZ (or equivalents)
// directly, because the Go process's own zone (time.Now().Zone()) reflects
// the $TZ environment variable it was started with, which on these routers
// is often unset and defaults to UTC regardless of the configured system
// timezone — the very mismatch that produced "MSK-3 · UTC+0" on screen.
func systemUTCOffsetHours() int {
	tzPaths := []string{"/etc/TZ", "/opt/etc/TZ", "/etc/timezone"}
	for _, p := range tzPaths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		tz := strings.TrimSpace(strings.ReplaceAll(string(data), "\x00", ""))
		if tz == "" {
			continue
		}
		if hours, ok := posixTZOffsetHours(tz); ok {
			return hours
		}
	}
	_, offset := time.Now().Zone()
	return offset / 3600
}

func getSystemTimezone() string {
	hours := systemUTCOffsetHours()
	tzPaths := []string{"/etc/TZ", "/opt/etc/TZ", "/etc/timezone"}
	for _, p := range tzPaths {
		if data, err := os.ReadFile(p); err == nil {
			tz := strings.TrimSpace(strings.ReplaceAll(string(data), "\x00", ""))
			if tz != "" {
				if hours >= 0 {
					return fmt.Sprintf("%s · UTC+%d", tz, hours)
				}
				return fmt.Sprintf("%s · UTC%d", tz, hours)
			}
		}
	}
	name, _ := time.Now().Zone()
	if hours >= 0 {
		return fmt.Sprintf("%s · UTC+%d", name, hours)
	}
	return fmt.Sprintf("%s · UTC%d", name, hours)
}

func getUTCOffset() string {
	hours := systemUTCOffsetHours()
	if hours >= 0 {
		return fmt.Sprintf("UTC+%d", hours)
	}
	return fmt.Sprintf("UTC%d", hours)
}

// lineCountEntry — число строк файла, запомненное по размеру и времени изменения.
type lineCountEntry struct {
	size  int64
	mtime time.Time
	lines int
}

var (
	lineCountMu    sync.Mutex
	lineCountCache = map[string]lineCountEntry{}
)

// countDirLines считает строки файлов каталога. Дашборд запрашивает статистику
// раз в 5 с, а в каталоге Mihomo лежат rule-set'ы на мегабайты: файл читается
// с флеша заново, только если изменились его размер или время изменения.
func countDirLines(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	total := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil || info.Size() == 0 {
			continue
		}
		path := filepath.Join(dir, e.Name())
		lineCountMu.Lock()
		c, ok := lineCountCache[path]
		lineCountMu.Unlock()
		if ok && c.size == info.Size() && c.mtime.Equal(info.ModTime()) {
			total += c.lines
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 {
			continue
		}
		lines := bytes.Count(data, []byte{'\n'})
		if data[len(data)-1] != '\n' {
			lines++
		}
		lineCountMu.Lock()
		lineCountCache[path] = lineCountEntry{size: info.Size(), mtime: info.ModTime(), lines: lines}
		lineCountMu.Unlock()
		total += lines
	}
	return total
}
