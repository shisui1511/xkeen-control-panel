//go:build router

// router-area: routing

package proxyping

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/proxy"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/routertest"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const (
	spikeLimit         = 50 << 20
	spikeMemoryReserve = 64 << 20
	spikeWindow        = 10 * time.Second
	spikeSample        = 250 * time.Millisecond
	spikeExecPath      = "PATH=/opt/sbin:/opt/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	spikeLANLead       = 7 * time.Second
	spikeLANResultWait = 50 * time.Second
)

type spikeInput struct {
	Links      string `json:"links_file"`
	Line       int    `json:"link_line"`
	NodeFormat string `json:"node_format"`
	MainProxy  string `json:"main_proxy"`
	Download   string `json:"download_url"`
	Latency    string `json:"latency_url"`
	Driver     string `json:"driver"`
}

type spikeRun struct {
	ctx               context.Context
	main              string
	mainPID, panelPID int
	start             uint64
	hz                float64
	in                spikeInput
	node              nodes.Node
	fingerprint       string
}

func spikeMissing(t *testing.T, helper, main, condition string) {
	t.Helper()
	spikeFact(t, helper, main, "outcome", "missing-evidence")
	t.Fatalf("missing-evidence: %s", condition)
}

func spikeFact(t *testing.T, helper, main, metric string, value any) {
	t.Helper()
	t.Logf("FACT sp153_%s_%s_%s=%v", helper, main, metric, value)
}

func spikeEndpoint(raw string) *url.URL {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Fragment != "" || u.User != nil ||
		(u.Scheme != "https" && u.Scheme != "http") {
		return nil
	}
	if ip := net.ParseIP(u.Hostname()); strings.EqualFold(u.Hostname(), "localhost") ||
		(ip != nil && (ip.IsLoopback() || ip.IsUnspecified())) {
		return nil
	}
	return u
}

func spikeNode(data []byte, index int, format string) (nodes.Node, error) {
	if index < 1 {
		return nodes.Node{}, fmt.Errorf("индекс узла начинается с единицы")
	}
	if format == "clash_yaml" {
		parsed, err := nodes.ParseClash(data)
		if err != nil || index > len(parsed.Nodes) {
			return nodes.Node{}, fmt.Errorf("нет узла с указанным индексом в профиле Mihomo")
		}
		return parsed.Nodes[index-1], nil
	}
	if format != "" && format != "link" {
		return nodes.Node{}, fmt.Errorf("неизвестный формат стендового узла")
	}
	lines := bytes.Split(data, []byte{'\n'})
	if index > len(lines) {
		return nodes.Node{}, fmt.Errorf("нет строки с указанным индексом в файле ссылок")
	}
	return nodes.ParseLink(strings.TrimSpace(string(lines[index-1])))
}

func spikeSetup(t *testing.T, main string, budget time.Duration) (spikeRun, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	t.Cleanup(cancel)
	s := spikeRun{ctx: ctx, main: main}
	inputDir := "/opt/tmp/xcp-sp153"
	if checkTmpRoot(inputDir) != nil {
		return s, "нужен собственный приватный каталог входов стенда с правами 0700"
	}
	path := filepath.Join(inputDir, main+".json")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		return s, "требуется закрытый файл входов 0600 для текущего основного ядра"
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &s.in) != nil {
		return s, "не читается JSON входов"
	}
	if spikeEndpoint(s.in.Download) == nil || spikeEndpoint(s.in.Latency) == nil {
		return s, "нужны большой и малый HTTP(S) GET на доступном сервере замера"
	}
	p, err := url.Parse(s.in.MainProxy)
	if err != nil || p.Scheme != "socks5" || p.Port() == "" || net.ParseIP(p.Hostname()) == nil ||
		!net.ParseIP(p.Hostname()).IsLoopback() || p.Path != "" || p.RawQuery != "" || p.Fragment != "" {
		return s, "нужен локальный SOCKS-вход работающего ядра с выбором реального узла"
	}
	if s.in.Links == "" || filepath.Base(s.in.Links) != s.in.Links || s.in.Links == ".." || s.in.Line < 1 {
		return s, "нужны файл в LinksDir и индекс реального узла"
	}
	data, err := os.ReadFile(filepath.Join(routertest.LinksDir(t), s.in.Links))
	if err != nil {
		return s, "не читается указанный файл LinksDir"
	}
	s.node, err = spikeNode(data, s.in.Line, s.in.NodeFormat)
	if err != nil || nodes.IsStub(s.node) {
		return s, "стендовый узел не разбирается или является заглушкой"
	}
	s.fingerprint = spikeDigest([]byte(Fingerprint(s.node)))
	if !filepath.IsAbs(s.in.Driver) {
		return s, "нужен абсолютный путь к адаптеру доказательств стенда"
	}
	driver, err := os.Lstat(s.in.Driver)
	if err != nil || !driver.Mode().IsRegular() || driver.Mode().Perm()&0o022 != 0 ||
		driver.Mode().Perm()&0o100 == 0 {
		return s, "адаптер доказательств отсутствует или доступен для посторонней записи"
	}
	check, endCheck := context.WithTimeout(ctx, 3*time.Second)
	panel := routertest.NewPanel(t)
	resp, err := panel.Stream(check, "/api/auth/me")
	if resp != nil {
		_ = resp.Body.Close()
	}
	endCheck()
	if err != nil || resp.StatusCode != http.StatusOK {
		return s, "недоступен защищённый API работающей панели"
	}
	s.mainPID = routertest.WaitKernelReady(t, main, 5*time.Second)
	s.start = spikeReadProc(s.mainPID).start
	panels, _ := routertest.PanelPIDs()
	s.hz = spikeClockTicks()
	if s.start == 0 || len(panels) != 1 || s.hz <= 0 {
		return s, "не определены идентичность процессов или частота USER_HZ"
	}
	s.panelPID = panels[0]
	t.Cleanup(func() {
		if spikeReadProc(s.mainPID).start == s.start {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, _, code := routertest.Exec(ctx, "pidof", "xray", "mihomo")
		if code == 0 {
			return
		}
		if code != 1 || ctx.Err() != nil {
			t.Error("не определено, требуется ли восстановление основного ядра")
			return
		}
		code, _, err := panel.Call(http.MethodPost, "/api/service/control?action=start", nil)
		if err != nil || code != http.StatusOK {
			t.Error("не удалось восстановить остановившееся основное ядро")
			return
		}
		routertest.WaitKernelReady(t, s.main, 10*time.Second)
	})
	for range 3 {
		if e, ok := s.observe(ctx, "main", spikeObservation{}); ok && e.Inbound && e.Node == s.fingerprint {
			return s, ""
		}
		if !spikeWait(ctx, time.Now().Add(500*time.Millisecond)) {
			break
		}
	}
	return s, "не доказано соответствие SOCKS-входа, работающего процесса и выбранной share-ссылки"
}

func spikeDigest(raw []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

// Адаптер стенда получает приватный запрос через stdin. В журнал попадают только
// числа, фиксированные признаки и хеши, в том числе при ошибке адаптера.
type spikeObservation struct {
	Helper    string
	HelperPID int
	OriginPID int
	Pair      string
	Window    string
	StartMS   int64
	WindowMS  int64
	RateBPS   int64
	Limit     int64
}

type spikeEvidence struct {
	EvidenceID string    `json:"evidence_id"`
	Node       string    `json:"node_fingerprint"`
	Inbound    bool      `json:"main_inbound"`
	LAN        bool      `json:"lan"`
	Pair       string    `json:"pair_id"`
	Window     string    `json:"window"`
	WindowMS   int64     `json:"window_ms"`
	Bytes      int64     `json:"bytes"`
	Errors     int       `json:"errors"`
	Latency    []float64 `json:"latency_ms"`
	IPv4       bool      `json:"ipv4_bypass"`
	IPv6       bool      `json:"ipv6_bypass"`
	DNS        bool      `json:"dns_bypass"`
	Redirect   bool      `json:"redirect_checked"`
	Mark       *uint32   `json:"observed_mark"`
	Accounting string    `json:"accounting"`
	Stopped    string    `json:"stopped_core_nodes"`
}

var spikeHex = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s spikeRun) observe(ctx context.Context, action string, observation spikeObservation) (spikeEvidence, bool) {
	timeout := 4 * time.Second
	if observation.WindowMS > 0 {
		timeout = time.Duration(observation.WindowMS)*time.Millisecond + 3*time.Second
	}
	if action == "lan" {
		timeout = time.Until(time.UnixMilli(observation.StartMS)) +
			time.Duration(observation.WindowMS)*time.Millisecond + spikeLANResultWait
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if observation.Limit == 0 {
		observation.Limit = spikeLimit
	}
	req, err := json.Marshal(struct {
		spikeObservation
		Main                                                string
		MainPID                                             int
		MainProxy, DownloadURL, LatencyURL, NodeFingerprint string
	}{observation, s.main, s.mainPID, s.in.MainProxy, s.in.Download, s.in.Latency, s.fingerprint})
	if err != nil {
		return spikeEvidence{}, false
	}
	cmd := exec.CommandContext(ctx, s.in.Driver, action)
	cmd.Env = []string{spikeExecPath, "PYTHONUNBUFFERED=1"}
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(req)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	// Сброшенная строка JSON достаточна: адаптер ещё закрывает журналы после неё,
	// и обрыв по дедлайну не должен выбрасывать уже принятое доказательство.
	_ = cmd.Run()
	data := bytes.TrimSpace(stdout.Bytes())
	if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
		data = bytes.TrimSpace(data[i+1:])
	}
	var e spikeEvidence
	ok := len(data) > 0 && len(data) < 64<<10 &&
		json.Unmarshal(data, &e) == nil && spikeHex.MatchString(e.EvidenceID) && e.Pair == observation.Pair
	return e, ok
}

func spikeBinary(kernel string) string { return filepath.Join("/opt/sbin", kernel) }

var spikeVersion = regexp.MustCompile(`v?\d+\.\d+\.\d+(?:[-.][0-9A-Za-z]+)*`)

func spikeReadVersion(ctx context.Context, binary, kernel string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	arg := "version"
	if kernel == "mihomo" {
		arg = "-v"
	}
	data, err := exec.CommandContext(ctx, binary, arg).Output()
	if err != nil {
		return "unknown"
	}
	version := spikeVersion.FindString(strings.SplitN(string(data), "\n", 2)[0])
	if version == "" {
		return "unknown"
	}
	return version
}

type spikeHelper struct {
	*tempXray
	start uint64
	proxy string
}

func spikeStartHelper(ctx context.Context, t *testing.T, kernel string, n nodes.Node, nice int) (*spikeHelper, string) {
	t.Helper()
	dir, err := os.MkdirTemp("/opt/tmp", "xcp-sp153-")
	if err != nil {
		return nil, "private_dir"
	}
	t.Cleanup(func() {
		if os.RemoveAll(dir) != nil {
			t.Error("не удалось удалить приватный каталог helper")
		}
	})
	bin := filepath.Join(dir, ProcName)
	source, err := filepath.EvalSymlinks(spikeBinary(kernel))
	if err != nil || linkBinary(source, bin) != nil {
		return nil, "binary_unavailable"
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, "port_unavailable"
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	config := filepath.Join(dir, "probe.json")
	args := []string{"run", "-confdir", dir}
	var doc map[string]any
	if kernel == "xray" {
		out, e := nodes.XrayOutbound(n, "probe")
		if e != nil {
			return nil, "converter_rejected"
		}
		if out["protocol"] == "wireguard" {
			out["settings"].(map[string]any)["noKernelTun"] = true
		}
		doc = map[string]any{
			"log":       map[string]any{"loglevel": "warning"},
			"inbounds":  []map[string]any{{"tag": "measure", "listen": "127.0.0.1", "port": port, "protocol": "socks"}},
			"outbounds": []map[string]any{{"tag": "deny", "protocol": "blackhole"}, out},
			"routing": map[string]any{"rules": []map[string]any{
				{"type": "field", "inboundTag": []string{"measure"}, "outboundTag": "probe"},
				{"type": "field", "network": "tcp,udp", "outboundTag": "deny"},
			}},
		}
	} else {
		out, e := nodes.ClashProxy(n, "probe")
		if e != nil {
			return nil, "converter_rejected"
		}
		doc = map[string]any{
			"mode": "rule", "socks-port": port, "allow-lan": false, "bind-address": "127.0.0.1",
			"log-level": "info", "geo-auto-update": false,
			"proxies": []map[string]any{out}, "rules": []string{"MATCH,probe"},
		}
		args = []string{"-d", dir, "-f", config}
	}
	if privateJSON(config, doc) != nil {
		return nil, "config_write"
	}
	log, err := os.OpenFile(filepath.Join(dir, "helper.log"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, "log_open"
	}
	defer log.Close()
	files, geo, other := spikeFiles(dir)
	t.Logf("helper files before: files=%v geodata_files=%d other_files=%d", files, geo, other)
	cmd := exec.Command(bin, args...)
	if nice != 0 {
		cmd = exec.Command("nice", append([]string{"-n", strconv.Itoa(nice), bin}, args...)...)
	}
	cmd.Dir = dir
	cmd.Env = []string{spikeExecPath, "HOME=" + dir,
		"XDG_CONFIG_HOME=" + dir, "XRAY_LOCATION_ASSET=" + dir}
	cmd.Stdout, cmd.Stderr = log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	_ = listener.Close()
	if ctx.Err() != nil || cmd.Start() != nil {
		return nil, "start_failed"
	}
	h := &spikeHelper{
		tempXray: &tempXray{cmd: cmd, dir: dir, done: make(chan struct{})},
		start:    spikeReadProc(cmd.Process.Pid).start,
		proxy:    "socks5://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
	}
	go func() { _ = cmd.Wait(); close(h.done) }()
	t.Cleanup(h.close)
	ready, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	pid := cmd.Process.Pid
	for {
		if h.start == 0 {
			h.start = spikeReadProc(pid).start
		}
		owned := h.start != 0 && ownsProcess(pid, dir)
		var sockets spikeSockets
		if owned {
			sockets = spikeReadSockets(pid, port)
			if sockets.Listeners == 1 && sockets.LoopbackListener && !sockets.UnsafeUDPListener {
				if nice != 0 && spikeReadProc(pid).nice <= spikeReadProc(os.Getpid()).nice {
					return h, "nice_not_applied"
				}
				return h, ""
			}
		}
		select {
		case <-h.done:
			return h, "helper_exit"
		case <-ready.Done():
			t.Logf("helper readiness: process_owned=%t tcp_listeners=%d expected_loopback=%t unsafe_udp=%t",
				owned, sockets.Listeners, sockets.LoopbackListener, sockets.UnsafeUDPListener)
			return h, "listen_timeout"
		case <-tick.C:
		}
	}
}

func (h *spikeHelper) close() {
	h.once.Do(func() {
		select {
		case <-h.done:
			return
		default:
		}
		proc := h.cmd.Process
		// Сигнал идёт через дескриптор собственного дочернего процесса.
		// Сверка starttime исключает работу с повторно выданным PID.
		if s := spikeReadProc(proc.Pid); s.start == h.start || s.start == 0 || h.start == 0 {
			_ = proc.Kill()
		}
		<-h.done
	})
}

func spikeFiles(dir string) (known []string, geodata, other int) {
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			name := strings.ToLower(d.Name())
			switch {
			case name == "probe.json" || name == "helper.log" || name == ProcName || name == "cache.db":
				known = append(known, name)
			case strings.HasSuffix(name, ".mmdb") || strings.HasPrefix(name, "geoip.") ||
				strings.HasPrefix(name, "geosite.") || name == "geoasn.dat":
				geodata++
			default:
				other++
			}
		}
		return nil
	})
	return
}

type spikeProc struct {
	start, ticks, rssKiB, hwmKiB uint64
	nice                         int
}

func spikeNumber(s string) uint64 {
	n, _ := strconv.ParseUint(s, 10, 64)
	return n
}

func spikeReadProc(pid int) spikeProc {
	dir := "/proc/" + strconv.Itoa(pid)
	b, _ := os.ReadFile(dir + "/stat")
	end := bytes.LastIndexByte(b, ')')
	if end < 0 {
		return spikeProc{}
	}
	fields := strings.Fields(string(b[end+1:]))
	if len(fields) < 20 || fields[0] == "Z" {
		return spikeProc{}
	}
	p := spikeProc{start: spikeNumber(fields[19]), ticks: spikeNumber(fields[11]) + spikeNumber(fields[12])}
	p.nice, _ = strconv.Atoi(fields[16])
	raw, _ := os.ReadFile(dir + "/status")
	for line := range strings.SplitSeq(string(raw), "\n") {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "VmRSS:":
			p.rssKiB = spikeNumber(f[1])
		case "VmHWM:":
			p.hwmKiB = spikeNumber(f[1])
		}
	}
	return p
}

func spikeClockTicks() float64 {
	data, _ := os.ReadFile("/proc/self/auxv")
	size := strconv.IntSize / 8
	word := func(b []byte) uint64 {
		if size == 4 {
			return uint64(binary.NativeEndian.Uint32(b))
		}
		return binary.NativeEndian.Uint64(b)
	}
	for len(data) >= 2*size {
		if word(data) == 17 { // AT_CLKTCK
			return float64(word(data[size:]))
		}
		data = data[2*size:]
	}
	return 0
}

func spikeCPUTicks() (total, idle uint64) {
	b, _ := os.ReadFile("/proc/stat")
	line, _, _ := strings.Cut(string(b), "\n")
	f := strings.Fields(line)
	if len(f) < 9 || f[0] != "cpu" {
		return 0, 0
	}
	for _, v := range f[1:9] { // guest уже учтён в user/nice
		total += spikeNumber(v)
	}
	return total, spikeNumber(f[4]) + spikeNumber(f[5])
}

type spikeSockets struct {
	External          [4]int // TCP, TCP6, UDP, UDP6
	Listeners         int
	LoopbackListener  bool
	UnsafeUDPListener bool
}

func spikeReadSockets(pid, port int) spikeSockets {
	dir := "/proc/" + strconv.Itoa(pid)
	fds, _ := os.ReadDir(dir + "/fd")
	inodes := make(map[string]bool)
	for _, f := range fds {
		link, err := os.Readlink(dir + "/fd/" + f.Name())
		if err == nil && strings.HasPrefix(link, "socket:[") {
			inodes[strings.TrimSuffix(strings.TrimPrefix(link, "socket:["), "]")] = true
		}
	}
	var result spikeSockets
	for i, kind := range []string{"tcp", "tcp6", "udp", "udp6"} {
		data, _ := os.ReadFile(dir + "/net/" + kind)
		for line := range strings.SplitSeq(string(data), "\n") {
			f := strings.Fields(line)
			if len(f) < 10 || !inodes[f[9]] {
				continue
			}
			local, localPort, _ := strings.Cut(f[1], ":")
			remote, remotePort, _ := strings.Cut(f[2], ":")
			if i < 2 && f[3] == "0A" {
				result.Listeners++
				result.LoopbackListener = result.LoopbackListener ||
					(i == 0 && local == "0100007F" && localPort == fmt.Sprintf("%04X", port))
			}
			if port != 0 && i >= 2 && localPort == fmt.Sprintf("%04X", port) && remotePort == "0000" {
				result.UnsafeUDPListener = result.UnsafeUDPListener || i != 2 || local != "0100007F"
			}
			loopback := (i%2 == 0 && strings.HasSuffix(remote, "7F")) ||
				(i%2 == 1 && (remote == "00000000000000000000000001000000" ||
					strings.HasPrefix(remote, "0000000000000000FFFF0000") && strings.HasSuffix(remote, "7F")))
			if remotePort != "" && remotePort != "0000" && !loopback {
				result.External[i]++
			}
		}
	}
	return result
}

type spikeResources struct {
	helperIdle, helperPeak, panelPeak uint64
	minAvailable                      uint64
	helperCPU, panelCPU, routerCPU    float64
	samples, cpuSamples, mainLosses   int
	memSamples                        int
	sockets                           [4]int
}

func (s spikeRun) monitor(ctx context.Context, helperPID int) func() spikeResources {
	stop := make(chan struct{})
	done := make(chan spikeResources, 1)
	go func() {
		tick := time.NewTicker(spikeSample)
		defer tick.Stop()
		panel := spikeReadProc(s.panelPID)
		helper := spikeReadProc(helperPID)
		stats := spikeResources{helperIdle: helper.rssKiB}
		total, idle := spikeCPUTicks()
		last := time.Now()
		mainAlive := true
		sample := func() {
			now := time.Now()
			elapsed := now.Sub(last).Seconds()
			p, h := spikeReadProc(s.panelPID), spikeReadProc(helperPID)
			ct, ci := spikeCPUTicks()
			stats.samples++
			if main := spikeReadProc(s.mainPID); main.start != s.start && mainAlive {
				stats.mainLosses++
				mainAlive = false
			}
			stats.panelPeak = max(stats.panelPeak, p.rssKiB)
			stats.helperPeak = max(stats.helperPeak, h.rssKiB, h.hwmKiB)
			if available, ok := MemAvailable(); ok {
				if stats.memSamples == 0 {
					stats.minAvailable = available
				}
				stats.memSamples++
				stats.minAvailable = min(stats.minAvailable, available)
			}
			if p.start != 0 && p.start == panel.start && p.ticks >= panel.ticks && elapsed > 0 {
				stats.panelCPU = max(stats.panelCPU, 100*float64(p.ticks-panel.ticks)/s.hz/elapsed)
			}
			if h.start != 0 && h.start == helper.start && h.ticks >= helper.ticks && elapsed > 0 {
				stats.helperCPU = max(stats.helperCPU, 100*float64(h.ticks-helper.ticks)/s.hz/elapsed)
			}
			if ct > total && total > 0 && ci >= idle {
				stats.cpuSamples++
				stats.routerCPU = max(stats.routerCPU, max(0, min(100, 100*(1-float64(ci-idle)/float64(ct-total)))))
			}
			if helperPID != 0 && h.start != 0 {
				for i, n := range spikeReadSockets(helperPID, 0).External {
					stats.sockets[i] = max(stats.sockets[i], n)
				}
			}
			panel, helper, total, idle, last = p, h, ct, ci, now
		}
		for {
			select {
			case <-tick.C:
				sample()
			case <-stop:
				sample()
				done <- stats
				return
			case <-ctx.Done():
				sample()
				done <- stats
				return
			}
		}
	}()
	return func() spikeResources {
		close(stop)
		return <-done
	}
}

func (s spikeRun) recordResources(t *testing.T, kernel string, r spikeResources) {
	spikeFact(t, kernel, s.main, "rss_idle_mb", float64(r.helperIdle)/1024)
	spikeFact(t, kernel, s.main, "rss_peak_mb", float64(r.helperPeak)/1024)
	spikeFact(t, kernel, s.main, "panel_peak_mb", float64(r.panelPeak)/1024)
	spikeFact(t, kernel, s.main, "cpu_peak_pct", r.helperCPU)
	spikeFact(t, kernel, s.main, "panel_cpu_peak_pct", r.panelCPU)
	spikeFact(t, kernel, s.main, "router_cpu_peak_pct", r.routerCPU)
	spikeFact(t, kernel, s.main, "samples", r.samples)
	spikeFact(t, kernel, s.main, "cpu_samples", r.cpuSamples)
	if r.memSamples > 0 {
		spikeFact(t, kernel, s.main, "memavailable_min_mb", float64(r.minAvailable)/(1<<20))
	}
	spikeFact(t, kernel, s.main, "helper_external_socket_peaks_tcp4_tcp6_udp4_udp6", r.sockets)
}

type spikeTransfer struct {
	bytes   int64
	read    time.Duration
	peak    float64
	latency time.Duration
	reason  string
}

func (m spikeTransfer) mbps() float64 {
	if m.read <= 0 {
		return 0
	}
	return float64(m.bytes) * 8 / m.read.Seconds() / 1e6
}

func spikeHTTP(via string) (*http.Client, error) {
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true}
	if via != "" {
		u, err := url.Parse(via)
		if err != nil {
			return nil, err
		}
		dial, err := proxy.FromURL(u, &net.Dialer{})
		if err != nil {
			return nil, err
		}
		contextDial, ok := dial.(proxy.ContextDialer)
		if !ok {
			return nil, fmt.Errorf("SOCKS dialer has no context support")
		}
		tr.DialContext = contextDial.DialContext
	}
	return &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}, nil
}

func spikeGet(ctx context.Context, client *http.Client, target string) (*http.Response, time.Duration, string) {
	start := time.Now()
	var first time.Duration
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotFirstResponseByte: func() { first = time.Since(start) }})
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, 0, "request"
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, "timeout"
		}
		return nil, 0, "connect_or_tls"
	}
	if resp.StatusCode != http.StatusOK || (resp.Header.Get("Content-Encoding") != "" &&
		resp.Header.Get("Content-Encoding") != "identity") {
		_ = resp.Body.Close()
		return nil, first, "http_response"
	}
	return resp, first, ""
}

func spikeDelay(ctx context.Context, client *http.Client, target string) (time.Duration, string) {
	return spikeProbe(ctx, client, target, 2*time.Second)
}

func spikeProbe(ctx context.Context, client *http.Client, target string, budget time.Duration) (time.Duration, string) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	resp, first, reason := spikeGet(ctx, client, target)
	if resp == nil {
		return 0, reason
	}
	defer resp.Body.Close()
	n, err := io.Copy(io.Discard, io.LimitReader(resp.Body, (64<<10)+1))
	if err != nil || n == 0 || n > 64<<10 || first <= 0 {
		return 0, "small_body"
	}
	return first, ""
}

func spikeWait(ctx context.Context, start time.Time) bool {
	timer := time.NewTimer(time.Until(start))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

func spikeDownload(ctx context.Context, client *http.Client, endpoint string, limit, rate int64) (m spikeTransfer) {
	resp, _, reason := spikeGet(ctx, client, endpoint)
	if resp == nil {
		m.reason = reason
		return
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength < limit {
		m.reason = "body_limit"
		return
	}
	start := time.Now()
	bucket := start
	var bucketBytes int64
	defer func() {
		m.read = time.Since(start)
		m.peak = max(m.peak, m.mbps())
	}()
	buf := make([]byte, 32<<10)
	for m.bytes < limit {
		n, err := resp.Body.Read(buf[:min(int64(len(buf)), limit-m.bytes)])
		m.bytes += int64(n)
		bucketBytes += int64(n)
		if rate > 0 && !spikeWait(ctx, start.Add(time.Duration(float64(m.bytes)*8/float64(rate)*float64(time.Second)))) {
			m.reason = "timeout"
			return
		}
		if now := time.Now(); now.Sub(bucket) >= time.Second {
			m.peak = max(m.peak, float64(bucketBytes)*8/now.Sub(bucket).Seconds()/1e6)
			bucket, bucketBytes = now, 0
		}
		if m.bytes == limit {
			return
		}
		if err != nil {
			m.reason = "body_read"
			if ctx.Err() != nil {
				m.reason = "timeout"
			}
			return
		}
	}
	return
}

func (s spikeRun) transfer(ctx context.Context, via string, limit, rate int64) spikeTransfer {
	client, err := spikeHTTP(via)
	if err != nil {
		return spikeTransfer{reason: "proxy_config"}
	}
	latency, reason := spikeDelay(ctx, client, s.in.Latency)
	m := spikeDownload(ctx, client, s.in.Download, limit, rate)
	m.latency = latency
	if m.reason == "" {
		m.reason = reason
	}
	return m
}

func spikeTimedTransfer(ctx context.Context, duration time.Duration, s spikeRun, via string, limit, rate int64) spikeTransfer {
	ctx, cancel := context.WithTimeout(ctx, duration)
	defer cancel()
	return s.transfer(ctx, via, limit, rate)
}

// measuredTransfer отделяет малый пробный GET от бюджета тела: окно целиком
// остаётся передаче, а не делится с задержкой до первого байта.
func (s spikeRun) measuredTransfer(parent context.Context, budget time.Duration, via string, limit, rate int64) spikeTransfer {
	client, err := spikeHTTP(via)
	if err != nil {
		return spikeTransfer{reason: "proxy_config"}
	}
	latency, reason := spikeDelay(parent, client, s.in.Latency)
	ctx, cancel := context.WithTimeout(parent, budget)
	defer cancel()
	m := spikeDownload(ctx, client, s.in.Download, limit, rate)
	m.latency = latency
	if m.reason == "" {
		m.reason = reason
	}
	return m
}

// restoreMain ждёт, пока рабочий вход снова примет малый GET. Второй туннель
// с тем же ключом (временное ядро рядом с основным) сбрасывает сессию узла;
// без этого ожидания восстановительный контроль читает ноль байт.
func (s spikeRun) restoreMain(t *testing.T, kernel string) bool {
	t.Helper()
	started := time.Now()
	const attempts = 8
	last := "timeout"
	for i := 1; i <= attempts; i++ {
		if s.ctx.Err() != nil {
			break
		}
		ctx, cancel := context.WithTimeout(s.ctx, 4*time.Second)
		client, err := spikeHTTP(s.in.MainProxy)
		var reason string
		if err != nil {
			reason = "proxy_config"
		} else {
			_, reason = spikeProbe(ctx, client, s.in.Latency, 4*time.Second)
		}
		cancel()
		if reason == "" {
			spikeFact(t, kernel, s.main, "main_restore_ms", time.Since(started).Milliseconds())
			spikeFact(t, kernel, s.main, "main_restore_attempts", i)
			return true
		}
		last = reason
		timer := time.NewTimer(time.Second)
		select {
		case <-s.ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
	}
	spikeFact(t, kernel, s.main, "main_restore_reason", last)
	spikeFact(t, kernel, s.main, "main_restore_ms", time.Since(started).Milliseconds())
	return false
}

func (s spikeRun) assertMain(t *testing.T, helper string, resources spikeResources) {
	t.Helper()
	spikeFact(t, helper, s.main, "main_pid", s.mainPID)
	if resources.mainLosses != 0 || spikeReadProc(s.mainPID).start != s.start {
		spikeFact(t, helper, s.main, "main_restarts", "at_least_1")
		spikeMissing(t, helper, s.main, "потеряна исходная идентичность процесса основного ядра")
	}
	spikeFact(t, helper, s.main, "main_restarts", 0)
}

func (s spikeRun) pair(t *testing.T, helper, series string, window time.Duration, limit, rate int64) string {
	t.Helper()
	id, err := randomID()
	if err != nil {
		t.Fatal("не создан идентификатор пары")
	}
	spikeFact(t, helper, s.main, "pair_id", id)
	spikeFact(t, helper, s.main, "series", series)
	spikeFact(t, helper, s.main, "node_index", s.in.Line)
	spikeFact(t, helper, s.main, "node_fingerprint", s.fingerprint)
	spikeFact(t, helper, s.main, "endpoint_digest", spikeDigest([]byte(s.in.Download)))
	spikeFact(t, helper, s.main, "window_ms", window.Milliseconds())
	spikeFact(t, helper, s.main, "limit_bytes", limit)
	spikeFact(t, helper, s.main, "rate_cap_bps", rate)
	return id
}

type spikeRules struct {
	digest                                                              string
	packets, lines, output, tproxy, redirect, exemptions, marks, policy int64
}

// Снимок не изменяет правила. Счётчики всей таблицы показывают активность
// перехвата, но не позволяют приписать пакет процессу.
func spikeReadRules(ctx context.Context) spikeRules {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var r spikeRules
	var normalized strings.Builder
	for _, argv := range [][]string{
		{"iptables-save", "-c"}, {"ip6tables-save", "-c"},
		{"ip", "-4", "rule", "show"}, {"ip", "-6", "rule", "show"},
		{"ip", "-4", "route", "show", "table", "all"}, {"ip", "-6", "route", "show", "table", "all"},
	} {
		b, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
		if err != nil {
			continue
		}
		for line := range strings.SplitSeq(string(b), "\n") {
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if strings.HasPrefix(line, "[") {
				counters, rule, ok := strings.Cut(line, "] ")
				packets, _, found := strings.Cut(counters[1:], ":")
				if ok && found {
					r.packets += int64(spikeNumber(packets))
					line = rule
				}
			}
			if strings.HasPrefix(line, ":") {
				line, _, _ = strings.Cut(line, " [")
			}
			if strings.Contains(line, "-A OUTPUT ") {
				r.output++
			}
			if strings.Contains(line, "-j TPROXY ") {
				r.tproxy++
			}
			if strings.Contains(line, "-j REDIRECT ") {
				r.redirect++
			}
			if strings.Contains(line, "--uid-owner") || strings.Contains(line, "--gid-owner") ||
				strings.Contains(line, "--pid-owner") || strings.Contains(line, "--cmd-owner") ||
				strings.Contains(line, "--cgroup") {
				r.exemptions++
			}
			if strings.Contains(line, "--mark") || strings.Contains(line, "--set-mark") ||
				strings.Contains(line, "--set-xmark") || strings.Contains(line, "--tproxy-mark") {
				r.marks++
			}
			if strings.Contains(line, "fwmark") {
				r.policy++
			}
			r.lines++
			normalized.WriteString(line)
			normalized.WriteByte('\n')
		}
	}
	if r.lines > 0 {
		r.digest = spikeDigest([]byte(normalized.String()))
	}
	return r
}

func (s spikeRun) recordRoute(t *testing.T, kernel string, before, after spikeRules, e spikeEvidence, ok bool) {
	t.Helper()
	t.Logf("rules digest before=%q after=%q lines=%d output=%d tproxy=%d redirect=%d exemptions=%d mark_rules=%d fwmark_policy=%d counter_delta=%d",
		before.digest, after.digest, before.lines, before.output, before.tproxy, before.redirect,
		before.exemptions, before.marks, before.policy, after.packets-before.packets)
	bypass := "unverified"
	var mark any = "unverified"
	if ok {
		spikeFact(t, kernel, s.main, "route_evidence", e.EvidenceID)
		t.Logf("route attribution: ipv4=%t ipv6=%t dns=%t redirect=%t", e.IPv4, e.IPv6, e.DNS, e.Redirect)
		if e.Mark != nil {
			mark = *e.Mark
		}
		if before.digest != "" && before.digest == after.digest && e.IPv4 && e.IPv6 && e.DNS && e.Redirect {
			bypass = "verified"
		}
	}
	spikeFact(t, kernel, s.main, "bypass", bypass)
	spikeFact(t, kernel, s.main, "mark", mark)
}

func spikeHelperDiagnosis(h *spikeHelper) (diagnosis string, geo bool) {
	_, geoCount, _ := spikeFiles(h.dir)
	log, _ := os.Open(filepath.Join(h.dir, "helper.log"))
	var data []byte
	if log != nil {
		data, _ = io.ReadAll(io.LimitReader(log, 256<<10))
		_ = log.Close()
	}
	msg := strings.ToLower(string(data))
	geo = geoCount > 0
	for line := range strings.SplitSeq(msg, "\n") {
		geo = geo || (strings.Contains(line, "download") || strings.Contains(line, "fetch")) &&
			(strings.Contains(line, "geodata") || strings.Contains(line, "geoip") || strings.Contains(line, "geosite"))
	}
	switch {
	case geo:
		diagnosis = "geodata"
	case strings.Contains(msg, "out of memory") || strings.Contains(msg, "cannot allocate memory"):
		diagnosis = "memory"
	case strings.Contains(msg, "no route to host") || strings.Contains(msg, "network is unreachable"):
		diagnosis = "no_route"
	case strings.Contains(msg, "connection refused") || strings.Contains(msg, "failed to find an available destination"):
		diagnosis = "outbound_connect"
	}
	select {
	case <-h.done:
		if h.cmd.ProcessState != nil && diagnosis == "" {
			diagnosis = "exit_" + strconv.Itoa(h.cmd.ProcessState.ExitCode())
			if status, ok := h.cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				diagnosis = "signal_" + strconv.Itoa(int(status.Signal()))
			}
		}
	default:
	}
	return
}

func (s spikeRun) negative(t *testing.T, kernel string) {
	t.Helper()
	dead := s.node
	dead.Host, dead.Port = "127.0.0.1", pingDeadPort(t)
	if dead.Origin == nodes.OriginClash && dead.Raw != nil {
		dead.Raw = maps.Clone(dead.Raw)
		dead.Raw["server"], dead.Raw["port"] = dead.Host, dead.Port
		delete(dead.Raw, "ports")
		if peers, ok := dead.Raw["peers"].([]any); ok {
			unavailable := make([]any, 0, len(peers))
			for _, entry := range peers {
				peer, ok := entry.(map[string]any)
				if !ok {
					spikeMissing(t, kernel, s.main, "не удалось заменить адрес peer в отрицательном контроле")
				}
				overridden := maps.Clone(peer)
				overridden["server"], overridden["port"] = dead.Host, dead.Port
				unavailable = append(unavailable, overridden)
			}
			dead.Raw["peers"] = unavailable
		}
	}
	h, problem := spikeStartHelper(s.ctx, t, kernel, dead, 0)
	if problem != "" {
		spikeMissing(t, kernel, s.main, "не создан слушатель отрицательного контроля")
	}
	defer h.close()
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
	defer cancel()
	client, err := spikeHTTP(h.proxy)
	if err != nil {
		spikeMissing(t, kernel, s.main, "не создан клиент отрицательного контроля")
	}
	m := spikeDownload(ctx, client, s.in.Download, 1, 0)
	stillListening := ownsProcess(h.cmd.Process.Pid, h.dir) && spikeReadProc(h.cmd.Process.Pid).start == h.start
	noLeak := m.bytes == 0 && stillListening && (m.reason == "connect_or_tls" || m.reason == "timeout")
	spikeFact(t, kernel, s.main, "no_direct_leak", noLeak)
	if !noLeak {
		t.Fatal("отрицательный контроль не подтвердил запрет direct")
	}
}

func TestRouterSpeedSpikeFootprint(t *testing.T) {
	target := routertest.CoreSpecific(t)
	routertest.Slow(t, "реальная загрузка: парная передача 50 MiB и отрицательный контроль для временного ядра")
	s, missing := spikeSetup(t, target.Core, 140*time.Second)
	if missing != "" {
		spikeFact(t, "stand", target.Core, "outcome", "missing-evidence")
	}
	routertest.Verdict(t, missing == "",
		routertest.Known("*", "speed-spike-stand-evidence-mismatch"),
		"missing-evidence: %s", missing)
	if missing != "" {
		return
	}
	const window = 12 * time.Second
	kernel := s.main
	t.Run(kernel, func(t *testing.T) {
		pair := s.pair(t, kernel, "unthrottled", window, spikeLimit, 0)
		// Версия основного ядра берётся из исполняемого файла живого процесса.
		mainVersion := spikeReadVersion(s.ctx, "/proc/"+strconv.Itoa(s.mainPID)+"/exe", s.main)
		helperVersion := spikeReadVersion(s.ctx, spikeBinary(kernel), kernel)
		spikeFact(t, kernel, s.main, "versions", "helper:"+helperVersion+",main:"+mainVersion)
		if helperVersion == "unknown" || mainVersion == "unknown" {
			spikeMissing(t, kernel, s.main, "нужны версии работающего и временного бинарников")
		}
		before := s.measuredTransfer(s.ctx, window, s.in.MainProxy, spikeLimit, 0)
		if before.bytes != spikeLimit || before.reason != "" {
			spikeFact(t, kernel, s.main, "main_before_bytes", before.bytes)
			spikeFact(t, kernel, s.main, "main_before_reason", before.reason)
			spikeMissing(t, kernel, s.main, "предварительный main-контроль того же узла и сервера не передал 50 MiB")
		}
		rulesBefore := spikeReadRules(s.ctx)
		h, problem := spikeStartHelper(s.ctx, t, kernel, s.node, 0)
		if h == nil {
			spikeFact(t, kernel, s.main, "helper_reason", problem)
			spikeMissing(t, kernel, s.main, "не подготовлен бинарник или минимальная конфигурация helper")
		}
		var helper spikeTransfer
		var resources spikeResources
		var route spikeEvidence
		var traced bool
		if problem == "" {
			pid := h.cmd.Process.Pid
			t.Logf("helper sockets before: %v", spikeReadSockets(pid, 0).External)
			client, cerr := spikeHTTP(h.proxy)
			var latency time.Duration
			var latReason string
			if cerr != nil {
				latReason = "proxy_config"
			} else {
				// Второй туннель с тем же ключом не всегда принимается с первой
				// попытки: короткий отказ не означает, что helper не поднимется.
				for attempt := 1; attempt <= 5; attempt++ {
					latency, latReason = spikeDelay(s.ctx, client, s.in.Latency)
					if latReason == "" || s.ctx.Err() != nil {
						break
					}
					timer := time.NewTimer(2 * time.Second)
					select {
					case <-s.ctx.Done():
						timer.Stop()
					case <-timer.C:
					}
				}
			}
			start := time.Now().Add(500 * time.Millisecond).Truncate(time.Millisecond)
			ctx, cancel := context.WithDeadline(s.ctx, start.Add(window))
			collect := s.monitor(ctx, pid)
			var wg sync.WaitGroup
			wg.Go(func() {
				route, traced = s.observe(s.ctx, "route", spikeObservation{
					Helper: kernel, HelperPID: pid, OriginPID: os.Getpid(), Pair: pair,
					StartMS: start.UnixMilli(), WindowMS: window.Milliseconds(),
				})
			})
			if spikeWait(ctx, start) && client != nil {
				helper = spikeDownload(ctx, client, s.in.Download, spikeLimit, 0)
				helper.latency = latency
				if helper.reason == "" {
					helper.reason = latReason
				}
			} else if latReason != "" {
				helper.reason = latReason
			}
			resources = collect()
			t.Logf("helper sockets after: %v", spikeReadSockets(pid, 0).External)
			wg.Wait()
			cancel()
		}
		diagnosis, geo := spikeHelperDiagnosis(h)
		filesAfter, geoAfter, otherAfter := spikeFiles(h.dir)
		t.Logf("helper files after: files=%v geodata_files=%d other_files=%d", filesAfter, geoAfter, otherAfter)
		h.close()
		s.recordRoute(t, kernel, rulesBefore, spikeReadRules(s.ctx), route, traced)
		restored := s.restoreMain(t, kernel)
		var after spikeTransfer
		if restored {
			after = s.measuredTransfer(s.ctx, window, s.in.MainProxy, spikeLimit, 0)
		}
		spikeFact(t, kernel, s.main, "main_before_mbps", before.mbps())
		spikeFact(t, kernel, s.main, "main_before_bytes", before.bytes)
		spikeFact(t, kernel, s.main, "main_after_mbps", after.mbps())
		spikeFact(t, kernel, s.main, "main_after_bytes", after.bytes)
		spikeFact(t, kernel, s.main, "main_after_reason", after.reason)
		spikeFact(t, kernel, s.main, "bytes", helper.bytes)
		spikeFact(t, kernel, s.main, "duration_ms", helper.read.Milliseconds())
		spikeFact(t, kernel, s.main, "latency_ms", float64(helper.latency)/float64(time.Millisecond))
		spikeFact(t, kernel, s.main, "throughput_mbps", helper.mbps())
		spikeFact(t, kernel, s.main, "geodata_download", geo)
		spikeFact(t, kernel, s.main, "helper_reason", strings.Join([]string{problem, helper.reason, diagnosis}, "/"))
		if resources.samples > 0 {
			s.recordResources(t, kernel, resources)
		}
		s.assertMain(t, kernel, resources)
		if !restored {
			spikeMissing(t, kernel, s.main, "основной путь не принял малый GET после остановки helper")
		}
		if after.bytes != spikeLimit || after.reason != "" {
			spikeMissing(t, kernel, s.main, "восстановительный main-контроль не передал 50 MiB")
		}
		var proved bool
		for attempt := 1; attempt <= 3; attempt++ {
			got, ok := s.observe(s.ctx, "main", spikeObservation{Helper: kernel, Pair: pair})
			if ok && got.Inbound && got.Node == s.fingerprint {
				proved = true
				break
			}
			if s.ctx.Err() != nil {
				break
			}
			timer := time.NewTimer(time.Second)
			select {
			case <-s.ctx.Done():
				timer.Stop()
			case <-timer.C:
			}
		}
		if !proved {
			spikeMissing(t, kernel, s.main, "маршрут main-контролей не подтверждён после серии")
		}
		mainPeak := max(before.peak, after.peak)
		spikeFact(t, kernel, s.main, "main_peak_mbps", mainPeak)
		spikeFact(t, kernel, s.main, "helper_peak_mbps", helper.peak)
		spikeFact(t, kernel, s.main, "helper_main_ratio", helper.peak/mainPeak)
		if problem == "" {
			s.negative(t, kernel)
		} else {
			spikeFact(t, kernel, s.main, "no_direct_leak", "unverified")
		}
		if helper.bytes < spikeLimit {
			if diagnosis == "" && !(helper.bytes > 0 && helper.reason == "timeout" && resources.cpuSamples > 0) {
				spikeMissing(t, kernel, s.main, "частичная передача без доказанной причины на helper")
			}
			spikeFact(t, kernel, s.main, "outcome", "unfit")
			return
		}
		if helper.reason != "" || resources.helperIdle == 0 || resources.cpuSamples == 0 {
			spikeMissing(t, kernel, s.main, "неполные факты задержки или ресурсов helper")
		}
		spikeFact(t, kernel, s.main, "outcome", "fit")
	})
}

type spikeWindowResult struct {
	mbps, p50, p95 float64
	errors         int
	helperBytes    int64
	helperReason   string
	resources      spikeResources
}

func (s spikeRun) lanWindow(t *testing.T, kernel, pair, name string, h *spikeHelper, limit, rate int64) spikeWindowResult {
	t.Helper()
	// Дать адаптеру время запуститься и передать задание клиенту до окна.
	start := time.Now().Add(spikeLANLead).Truncate(time.Millisecond)
	end := start.Add(spikeWindow)
	ctx, cancel := context.WithDeadline(s.ctx, end.Add(spikeLANResultWait))
	defer cancel()
	var helperBytes int64
	var helperReason string
	var resources spikeResources
	var wg sync.WaitGroup
	if h != nil {
		wg.Go(func() {
			loadCtx, stop := context.WithDeadline(ctx, end)
			defer stop()
			collect := s.monitor(loadCtx, h.cmd.Process.Pid)
			defer func() { resources = collect() }()
			if !spikeWait(loadCtx, start) {
				return
			}
			client, err := spikeHTTP(h.proxy)
			if err != nil {
				helperReason = "proxy_config"
				return
			}
			for loadCtx.Err() == nil {
				m := spikeDownload(loadCtx, client, s.in.Download, limit, rate)
				helperBytes += m.bytes
				helperReason = m.reason
				if m.reason != "" || limit < spikeLimit {
					return
				}
			}
		})
	}
	e, ok := s.observe(ctx, "lan", spikeObservation{
		Helper: kernel, Pair: pair, Window: name, StartMS: start.UnixMilli(),
		WindowMS: spikeWindow.Milliseconds(), Limit: limit, RateBPS: rate,
	})
	wg.Wait()
	if !ok || !e.LAN || !e.Inbound || e.Node != s.fingerprint || e.Pair != pair || e.Window != name ||
		e.WindowMS != spikeWindow.Milliseconds() || e.Bytes < 0 || e.Errors < 0 || len(e.Latency) < 3 ||
		time.Now().Before(end) {
		t.Logf("LAN observation: window=%s adapter_ok=%t deadline_elapsed=%t lan=%t inbound=%t node_matches=%t pair_matches=%t window_matches=%t window_ms=%d bytes=%d errors=%d latency_samples=%d completed=%t",
			name, ok, ctx.Err() == context.DeadlineExceeded, e.LAN, e.Inbound, e.Node == s.fingerprint,
			e.Pair == pair, e.Window == name, e.WindowMS, e.Bytes, e.Errors, len(e.Latency), !time.Now().Before(end))
		spikeMissing(t, kernel, s.main, "нужны измеренное окно с отдельного LAN-клиента и подтверждение рабочего inbound/узла")
	}
	for _, ms := range e.Latency {
		if math.IsNaN(ms) || math.IsInf(ms, 0) || ms <= 0 || ms > float64(e.WindowMS) {
			spikeMissing(t, kernel, s.main, "некорректные задержки реального клиентского потока")
		}
	}
	slices.Sort(e.Latency)
	spikeFact(t, kernel, s.main, "lan_"+name+"_evidence", e.EvidenceID)
	return spikeWindowResult{
		mbps:   float64(e.Bytes) * 8 / spikeWindow.Seconds() / 1e6,
		p50:    e.Latency[int(math.Ceil(.5*float64(len(e.Latency))))-1],
		p95:    e.Latency[int(math.Ceil(.95*float64(len(e.Latency))))-1],
		errors: e.Errors, helperBytes: helperBytes, helperReason: helperReason, resources: resources,
	}
}

type spikeMitigation struct {
	name        string
	bytes, rate int64
	nice        int
}

func (s spikeRun) trafficSeries(t *testing.T, kernel string, mitigation spikeMitigation, baseline *spikeWindowResult, baselinePair *string) bool {
	t.Helper()
	pair := s.pair(t, kernel, mitigation.name, spikeWindow, mitigation.bytes, mitigation.rate)
	spikeFact(t, kernel, s.main, "nice", mitigation.nice)
	if *baselinePair == "" {
		*baseline = s.lanWindow(t, kernel, pair, "before", nil, spikeLimit, 0)
		*baselinePair = pair
	}
	spikeFact(t, kernel, s.main, "baseline_pair_id", *baselinePair)
	if baseline.mbps <= 0 || baseline.errors != 0 {
		spikeMissing(t, kernel, s.main, "клиентское baseline-окно не передало данные без ошибок")
	}
	h, problem := spikeStartHelper(s.ctx, t, kernel, s.node, mitigation.nice)
	if h != nil {
		defer h.close()
	}
	if problem != "" {
		spikeFact(t, kernel, s.main, "traffic_helper_reason", problem)
		spikeMissing(t, kernel, s.main, "не удалось подготовить временное ядро к клиентскому окну")
	}
	spikeFact(t, kernel, s.main, "helper_nice_observed", spikeReadProc(h.cmd.Process.Pid).nice)
	during := s.lanWindow(t, kernel, pair, "during", h, mitigation.bytes, mitigation.rate)
	resources := during.resources
	s.recordResources(t, kernel, resources)
	h.close()
	if !s.restoreMain(t, kernel) {
		spikeMissing(t, kernel, s.main, "основной путь не принял малый GET после остановки helper")
	}
	after := s.lanWindow(t, kernel, pair, "after", nil, spikeLimit, 0)
	spikeFact(t, kernel, s.main, "main_before_mbps", baseline.mbps)
	spikeFact(t, kernel, s.main, "main_during_mbps", during.mbps)
	spikeFact(t, kernel, s.main, "main_after_mbps", after.mbps)
	spikeFact(t, kernel, s.main, "main_p50_before_ms", baseline.p50)
	spikeFact(t, kernel, s.main, "main_p50_during_ms", during.p50)
	spikeFact(t, kernel, s.main, "main_p50_after_ms", after.p50)
	spikeFact(t, kernel, s.main, "main_p95_before_ms", baseline.p95)
	spikeFact(t, kernel, s.main, "main_p95_during_ms", during.p95)
	spikeFact(t, kernel, s.main, "main_p95_after_ms", after.p95)
	spikeFact(t, kernel, s.main, "main_errors", baseline.errors+during.errors+after.errors)
	spikeFact(t, kernel, s.main, "traffic_helper_bytes", during.helperBytes)
	spikeFact(t, kernel, s.main, "traffic_helper_reason", during.helperReason)
	s.assertMain(t, kernel, resources)
	if after.mbps <= 0 || after.errors != 0 {
		spikeMissing(t, kernel, s.main, "восстановительное окно клиента не прошло")
	}
	if resources.memSamples == 0 {
		spikeMissing(t, kernel, s.main, "нет выборки MemAvailable во время клиентского замера")
	}
	ok := resources.minAvailable >= spikeMemoryReserve &&
		during.helperBytes > 0 && (during.helperReason == "" || during.helperReason == "timeout") &&
		during.errors == 0 && during.mbps >= .8*baseline.mbps &&
		during.p95-baseline.p95 <= max(20, .25*baseline.p95)
	spikeFact(t, kernel, s.main, "traffic_acceptable", ok)
	return ok
}

func (s spikeRun) fallback(t *testing.T, kernel string) {
	t.Helper()
	pair := s.pair(t, kernel, "fallback", 4*time.Second, 1<<20, 0)
	before := spikeReadRules(s.ctx)
	var route spikeEvidence
	var observed bool
	var wg sync.WaitGroup
	ctx, cancel := context.WithTimeout(s.ctx, 6*time.Second)
	defer cancel()
	wg.Go(func() {
		route, observed = s.observe(ctx, "fallback", spikeObservation{
			Helper: kernel, Pair: pair, OriginPID: os.Getpid(), WindowMS: 6000, Limit: 1 << 20,
		})
	})
	direct := spikeTimedTransfer(ctx, 3*time.Second, s, "", 1<<20, 0)
	active := spikeTimedTransfer(ctx, 3*time.Second, s, s.in.MainProxy, 1<<20, 0)
	wg.Wait()
	s.recordRoute(t, kernel, before, spikeReadRules(s.ctx), route, observed)
	spikeFact(t, kernel, s.main, "fallback_direct_bytes", direct.bytes)
	spikeFact(t, kernel, s.main, "fallback_active_node_bytes", active.bytes)
	accounting, stopped := "unverified", "unverified"
	if observed && (route.Accounting == "excluded" || route.Accounting == "counted") {
		accounting = route.Accounting
	}
	if observed && (route.Stopped == "unavailable" || route.Stopped == "available") {
		stopped = route.Stopped
	}
	spikeFact(t, kernel, s.main, "fallback_accounting", accounting)
	spikeFact(t, kernel, s.main, "fallback_stopped_core_nodes", stopped)
	if direct.reason != "" || active.reason != "" || direct.bytes != 1<<20 || active.bytes != 1<<20 {
		spikeMissing(t, kernel, s.main, "не прошёл контроль direct или активного узла без helper")
	}
	spikeFact(t, kernel, s.main, "fallback_active_nodes_verified", 1)
	s.assertMain(t, kernel, spikeResources{})
}

func (s spikeRun) pingNodes(t *testing.T) []nodes.Node {
	t.Helper()
	const maxBody = 10 << 20
	subscription := strings.TrimSpace(os.Getenv("XCP_RT_SUBSCRIPTION_URL"))
	if subscription == "" {
		spikeMissing(t, "ping", s.main, "не задана настоящая подписка стенда")
	}
	req, err := http.NewRequestWithContext(s.ctx, http.MethodGet, subscription, nil)
	if err != nil {
		spikeMissing(t, "ping", s.main, "не удалось подготовить запрос подписки")
	}
	req.Header.Set("User-Agent", "Happ/1.0")
	hwid := strings.TrimSpace(os.Getenv("XCP_RT_HWID"))
	if hwid == "" {
		hwid = services.LoadOrGenerateHWID(t.TempDir())
	}
	if hwid == "" {
		spikeMissing(t, "ping", s.main, "не определён идентификатор устройства")
	}
	req.Header.Set("X-Hwid", hwid)
	model, osName, version := services.NewDeviceInfo().Get()
	req.Header.Set("X-Device-Model", model)
	req.Header.Set("X-Device-OS", osName)
	req.Header.Set("X-Ver-OS", version)
	client := utils.SafeHTTPClient(15 * time.Second)
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		spikeMissing(t, "ping", s.main, "не удалось скачать подписку стенда")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		spikeMissing(t, "ping", s.main, fmt.Sprintf("подписка стенда вернула HTTP %d", resp.StatusCode))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		spikeMissing(t, "ping", s.main, "не удалось прочитать тело подписки в пределах 10 МиБ")
	}
	result, err := nodes.ParseBody(body)
	if err != nil {
		spikeMissing(t, "ping", s.main, "не удалось разобрать подписку стенда")
	}
	return result.Nodes
}

func (s spikeRun) pingMemory(t *testing.T) {
	t.Helper()
	var targets []Target
	seen := make(map[string]bool)
	subscription := s.pingNodes(t)
	for _, n := range subscription {
		if nodes.IsStub(n) || n.WG != nil || !nodes.Support(n, "xray", nodes.CapsLatest()).OK {
			continue
		}
		fp := Fingerprint(n)
		if seen[fp] {
			continue
		}
		seen[fp] = true
		targets = append(targets, Target{Node: n, Ref: strconv.Itoa(len(targets)), Xray: true, Fingerprint: fp})
		if len(targets) == 48 {
			break
		}
	}
	spikeFact(t, "ping", s.main, "ping_subscription_nodes", len(subscription))
	spikeFact(t, "ping", s.main, "ping_nodes", len(targets))
	if len(targets) < 2 {
		spikeMissing(t, "ping", s.main, "в подписке нужны хотя бы два различных узла для временного Xray")
	}
	root := filepath.Join(t.TempDir(), "ping")
	r, err := New(Deps{
		ActiveKernel: func() string { return s.main }, TmpRoot: root,
		XrayBin: func() string { return spikeBinary("xray") },
		Limits: func() Limits {
			return Limits{Parallel: 4, ChunkSize: 48, MinMemAvail: spikeMemoryReserve}
		},
		TLSPing: func(ctx context.Context, n nodes.Node) error {
			dialer := tls.Dialer{}
			if n.TLS != nil && n.TLS.SNI != "" {
				dialer.Config = &tls.Config{ServerName: n.TLS.SNI}
			}
			conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(n.Host, strconv.Itoa(n.Port)))
			if conn != nil {
				_ = conn.Close()
			}
			return err
		},
	})
	if err != nil {
		spikeMissing(t, "ping", s.main, "не создан измеритель пачки")
	}
	r.Start()
	defer r.Stop()
	base := spikeReadProc(os.Getpid()).rssKiB
	_, err = r.Launch(Request{Scope: ScopeAll, Kernel: s.main, Method: MethodXray, Targets: targets, URL: s.in.Latency})
	if err != nil {
		spikeMissing(t, "ping", s.main, "не запустилась пачка реальных узлов")
	}
	ctx, cancel := context.WithTimeout(s.ctx, 65*time.Second)
	defer cancel()
	ticker := time.NewTicker(spikeSample)
	defer ticker.Stop()
	var peak uint64
	var helpers int
	for {
		pid, _ := pingProcess(root)
		if pid > 0 {
			helpers++
		}
		rss := spikeReadProc(os.Getpid()).rssKiB
		peak = max(peak, max(base, rss)-base+spikeReadProc(pid).hwmKiB)
		snap := r.Snapshot()
		if snap.Batch != nil && snap.Batch.State != StateRunning {
			success := 0
			for _, result := range snap.Results {
				if result.Method == MethodXray && result.Status == StatusOK {
					success++
				}
			}
			spikeFact(t, "ping", s.main, "ping_success", success)
			spikeFact(t, "ping", s.main, "ping_need_mb", float64(peak)/1024)
			spikeFact(t, "ping", s.main, "ping_batch_state", snap.Batch.State)
			spikeFact(t, "ping", s.main, "ping_fallback", snap.Batch.FallbackReason)
			if snap.Batch.State != StateDone || success == 0 || helpers == 0 {
				spikeMissing(t, "ping", s.main, "нет подтверждённого расхода реальной завершённой пачки")
			}
			return
		}
		select {
		case <-ctx.Done():
			spikeMissing(t, "ping", s.main, "исчерпан срок пакетного пинга")
		case <-ticker.C:
		}
	}
}

func TestRouterSpeedSpikeTraffic(t *testing.T) {
	target := routertest.CoreSpecific(t)
	routertest.Slow(t, "реальное время: клиентские окна по 10 секунд, нагрузка и восстановление для временного ядра")
	s, missing := spikeSetup(t, target.Core, 330*time.Second)
	if missing != "" {
		spikeFact(t, "stand", target.Core, "outcome", "missing-evidence")
	}
	routertest.Verdict(t, missing == "",
		routertest.Known("*", "speed-spike-stand-evidence-mismatch"),
		"missing-evidence: %s", missing)
	if missing != "" {
		return
	}
	t.Log("критерий: окна по 10 с, ноль клиентских ошибок и рестартов, throughput ≥80% baseline, прирост p95 ≤max(20 мс, 25% baseline), MemAvailable ≥64 MiB")
	t.Run("direct", func(t *testing.T) { s.fallback(t, "direct") })
	kernel := s.main
	t.Run(kernel, func(t *testing.T) {
		var baseline spikeWindowResult
		var baselinePair string
		series := []spikeMitigation{
			{name: "unthrottled", bytes: spikeLimit},
			{name: "rate_cap", bytes: spikeLimit, rate: 40_000_000},
			{name: "nice", bytes: spikeLimit, rate: 40_000_000, nice: 10},
			{name: "smaller", bytes: 16 << 20, rate: 40_000_000, nice: 10},
		}
		tested := 0
		for _, mitigation := range series {
			var acceptable bool
			if !t.Run(mitigation.name, func(t *testing.T) {
				deadline, _ := s.ctx.Deadline()
				// Оставляем время на пакетный пинг.
				reserve := 85 * time.Second
				if tested > 0 && time.Until(deadline) < reserve+2*(spikeLANLead+spikeWindow)+5*time.Second {
					spikeFact(t, kernel, s.main, "mitigations", "session_budget_exhausted")
					spikeMissing(t, kernel, s.main, "бюджета сессии не хватило на все выбранные ступени D-14")
				}
				tested++
				acceptable = s.trafficSeries(t, kernel, mitigation, &baseline, &baselinePair)
			}) {
				return
			}
			if acceptable {
				spikeFact(t, kernel, s.main, "traffic_outcome", mitigation.name)
				return
			}
		}
		switch tested {
		case 0:
			spikeMissing(t, kernel, s.main, "не выбрана ни одна ступень D-14")
		case len(series):
			spikeFact(t, kernel, s.main, "traffic_outcome", "fallback")
		default:
			spikeFact(t, kernel, s.main, "traffic_outcome", "selected_steps_unacceptable")
		}
	})
	t.Run("ping", s.pingMemory)
}
