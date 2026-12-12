package speedtest

import (
	"bufio"
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/services/routerprofile"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

var specialNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

var globalIPv6 = netip.MustParsePrefix("2000::/3")

func parsePublicURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Opaque != "" || u.User != nil || u.Hostname() == "" || strings.Contains(u.Hostname(), "%") || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, ErrInvalidURL
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil, ErrInvalidURL
		}
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !publicIP(ip) {
		return nil, ErrInvalidURL
	}
	u.Fragment, u.RawFragment = "", ""
	return u, nil
}

func validateSetting(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := parsePublicURL(raw)
	if err != nil {
		return "", err
	}
	lookup, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if _, err := publicAddresses(lookup, u.Hostname()); err != nil {
		return "", ErrInvalidURL
	}
	return u.String(), nil
}

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || (ip.Is6() && !globalIPv6.Contains(ip)) {
		return false
	}
	for _, block := range specialNetworks {
		if block.Contains(ip) {
			return false
		}
	}
	return true
}

func publicAddresses(ctx context.Context, host string) ([]netip.Addr, error) {
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		ips, err = net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
	}
	if len(ips) == 0 {
		return nil, ErrInvalidURL
	}
	for _, ip := range ips {
		if !publicIP(ip) {
			return nil, ErrInvalidURL
		}
	}
	return ips, nil
}

func dialPinnedPublic(ctx context.Context, network, addr string, underlying func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, ErrInvalidURL
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, ErrInvalidURL
	}
	ips, err := publicAddresses(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		conn, dialErr := underlying(ctx, "tcp", net.JoinHostPort(ip.Unmap().String(), port))
		if dialErr == nil {
			return conn, nil
		}
		err = dialErr
		if ctx.Err() != nil {
			break
		}
	}
	return nil, err
}

func measureDirect(parent context.Context, address string, limits routerprofile.Limits, result *Result, progress func(uint64, float64)) {
	measureDownload(parent, address, limits, result, progress, nil, nil)
}

type boundConn struct {
	net.Conn
	stop func() bool
}

func (c *boundConn) Close() error {
	if c.stop != nil {
		c.stop()
	}
	_ = c.Conn.SetDeadline(time.Now().Add(200 * time.Millisecond))
	return c.Conn.Close()
}

func measureDownload(parent context.Context, address string, limits routerprofile.Limits, result *Result, progress func(uint64, float64), dial func(context.Context, string, string) (net.Conn, error), before func(string) error) {
	ctx, cancel := context.WithTimeout(parent, time.Duration(limits.Speed.Seconds)*time.Second)
	defer cancel()
	client := utils.SafeHTTPClient(0)
	transport := client.Transport.(*http.Transport)
	baseDial := func(dialCtx context.Context, network, pinnedAddr string) (net.Conn, error) {
		dialer := net.Dialer{Timeout: 1500 * time.Millisecond}
		return dialer.DialContext(dialCtx, network, pinnedAddr)
	}
	if dial != nil {
		baseDial = dial
	}
	// Единый защищённый транспорт: и прямой путь, и SOCKS-канал активного ядра
	// всегда разрешают имя на роутере, проверяют все IP как публичные и передают
	// в DialContext только закреплённый IP (Host и TLS ServerName остаются исходными).
	transport.DialContext = func(dialCtx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialPinnedPublic(dialCtx, network, addr, baseDial)
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			_ = conn.Close()
			return nil, ctx.Err()
		}
		stop := context.AfterFunc(ctx, func() {
			_ = conn.SetDeadline(time.Now())
		})
		return &boundConn{Conn: conn, stop: stop}, nil
	}
	transport.DisableCompression = true
	transport.DisableKeepAlives = true
	transport.MaxResponseHeaderBytes = 32 << 10
	defer transport.CloseIdleConnections()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	result.Status = "failed"
	started := time.Now()
	cpu := readCPU()
	defer func() {
		sampleCPU(result, cpu)
		result.CPUBound = result.CPUPeakPct != nil && *result.CPUPeakPct >= float64(limits.CPUBoundPct)
	}()
	resp, err := openDownload(ctx, client, address, before)
	if err != nil {
		var unavailable *UnavailableError
		if errors.Is(err, errRouteChanged) {
			result.Status = "interrupted"
			result.Reason = "route_changed"
			return
		}
		if errors.As(err, &unavailable) {
			result.Status = "interrupted"
			result.Reason = unavailable.Error()
			return
		}
		result.Reason = "server_unreachable"
		if errors.Is(err, ErrInvalidURL) {
			result.Reason = ErrInvalidURL.Error()
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.Reason = "timeout"
		}
		return
	}
	defer resp.Body.Close()
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || mediaType == "text/html" || mediaType == "application/xhtml+xml" {
		result.Reason = "invalid_response"
		return
	}

	body := &io.LimitedReader{R: resp.Body, N: int64(limits.Speed.Bytes)}
	buf := make([]byte, 16<<10)
	window := time.Now()
	defer func() {
		if result.Bytes != 0 && result.ElapsedMS == 0 {
			result.ElapsedMS = max(int64(1), time.Since(window).Milliseconds())
		}
	}()
	lastUpdate := window
	lastProgress := window
	for body.N > 0 {
		n, readErr := body.Read(buf)
		if n > 0 {
			first := result.Bytes == 0
			result.Bytes += uint64(n)
			if first {
				ms := max(int64(1), time.Since(started).Milliseconds())
				result.LatencyMS = &ms
				if strings.HasPrefix(http.DetectContentType(buf[:n]), "text/html") {
					result.Reason = "invalid_response"
					return
				}
				lastProgress = time.Now()
				elapsed := max(time.Millisecond, time.Since(window))
				progress(result.Bytes, 8*float64(result.Bytes)/elapsed.Seconds()/1e6)
			} else if time.Since(lastProgress) >= 250*time.Millisecond {
				lastProgress = time.Now()
				elapsed := max(time.Millisecond, time.Since(window))
				progress(result.Bytes, 8*float64(result.Bytes)/elapsed.Seconds()/1e6)
			}
			paceDownload(ctx, window, result.Bytes, limits.Speed.RateCapBPS)
		}
		if time.Since(lastUpdate) >= time.Second {
			lastUpdate = time.Now()
			cpu = sampleCPU(result, cpu)
		}
		if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.Reason = "download_failed"
			return
		}
		if readErr != nil || ctx.Err() != nil {
			break
		}
	}
	elapsed := max(time.Millisecond, time.Since(window))
	result.ElapsedMS = elapsed.Milliseconds()
	if result.Bytes == 0 {
		result.Reason = "empty_response"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			result.Reason = "timeout"
		}
		return
	}
	mbps := 8 * float64(result.Bytes) / elapsed.Seconds() / 1e6
	result.Mbps, result.Status = &mbps, "ok"
}

// Следуем переходам явно, чтобы промежуточные ответы не тратили бюджет тела.
func openDownload(ctx context.Context, client *http.Client, address string, before func(string) error) (*http.Response, error) {
	for redirects := 0; ; redirects++ {
		if before != nil {
			if err := before(address); err != nil {
				return nil, err
			}
		}
		u, err := parsePublicURL(address)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, ErrInvalidURL
		}
		req.Header.Set("Cache-Control", "no-cache")
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		switch resp.StatusCode {
		case 301, 302, 303, 307, 308:
			_ = resp.Body.Close()
			location, err := resp.Location()
			if err != nil || redirects >= 5 {
				return nil, ErrInvalidURL
			}
			address = location.String()
		default:
			return resp, nil
		}
	}
}

func paceDownload(ctx context.Context, started time.Time, bytes, bps uint64) {
	if bps == 0 {
		return
	}
	remaining := time.Duration(float64(time.Second)*8*float64(bytes)/float64(bps)) - time.Since(started)
	if remaining <= 0 {
		return
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
	}
}

type cpuSample struct{ total, idle uint64 }

func readCPU() cpuSample {
	f, err := os.Open("/proc/stat")
	if err != nil {
		return cpuSample{}
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	if !s.Scan() {
		return cpuSample{}
	}
	fields := strings.Fields(s.Text())
	if len(fields) < 6 || fields[0] != "cpu" {
		return cpuSample{}
	}
	var sample cpuSample
	// guest и guest_nice уже входят в user и nice.
	for i, v := range fields[1:min(9, len(fields))] {
		ticks, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return cpuSample{}
		}
		sample.total += ticks
		if i == 3 || i == 4 {
			sample.idle += ticks
		}
	}
	return sample
}

func sampleCPU(result *Result, previous cpuSample) cpuSample {
	current := readCPU()
	if previous.total > 0 && current.total > previous.total && current.idle >= previous.idle {
		total, idle := current.total-previous.total, current.idle-previous.idle
		if idle <= total {
			busy := 100 * float64(total-idle) / float64(total)
			if result.CPUPeakPct == nil || *result.CPUPeakPct < busy {
				result.CPUPeakPct = &busy
			}
		}
	}
	return current
}
