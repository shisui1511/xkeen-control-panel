package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routing"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
	"github.com/shisui1511/xkeen-control-panel/internal/xrayapi"
)

const (
	diagnoseTotalTimeout     = 25 * time.Second
	diagnoseDNSTimeout       = 5 * time.Second
	diagnoseRuleTimeout      = 12 * time.Second
	diagnoseNodeProbeTimeout = 5 * time.Second
	diagnoseDefaultProbeURL  = "https://www.gstatic.com/generate_204"
)

var (
	safeDiagnoseTargetRe = regexp.MustCompile(`^[a-zA-Z0-9.\-_:/\[\]]+$`)
	safeDiagnoseSchemeRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+\-.]*$`)
)

// RoutingDiagnoseRequest — входной запрос POST /api/routing/diagnose.
type RoutingDiagnoseRequest struct {
	Target string `json:"target"`
	Port   int    `json:"port,omitempty"`
}

// RoutingDiagnoseResponse — агрегированный ответ самодиагностики маршрута
// за один RTT: 4 последовательных шага (dns → rule → arbiter → node) и
// идентификатор первого отказавшего шага broken_at.
type RoutingDiagnoseResponse struct {
	Target        string               `json:"target"`
	Host          string               `json:"host"`
	Port          int                  `json:"port"`
	IsIP          bool                 `json:"is_ip"`
	Kernel        string               `json:"kernel"`
	KernelRunning bool                 `json:"kernel_running"`
	BrokenAt      string               `json:"broken_at"`
	TotalMs       int64                `json:"total_ms"`
	Steps         RoutingDiagnoseSteps `json:"steps"`
}

// RoutingDiagnoseSteps объединяет результаты всех 4 шагов цепочки маршрута.
type RoutingDiagnoseSteps struct {
	DNS     DiagnoseDNSStep     `json:"dns"`
	Rule    DiagnoseRuleStep    `json:"rule"`
	Arbiter DiagnoseArbiterStep `json:"arbiter"`
	Node    DiagnoseNodeStep    `json:"node"`
}

// DiagnoseDNSStep — результат шага 1 (резолв домена и перехват DNS).
type DiagnoseDNSStep struct {
	Status        string   `json:"status"` // "ok" | "error" | "skipped"
	TakeoverState string   `json:"takeover_state,omitempty"`
	TakeoverOwner string   `json:"takeover_owner,omitempty"`
	Resolver      string   `json:"resolver,omitempty"` // "mihomo" | "system" | "direct_ip"
	Addresses     []string `json:"addresses,omitempty"`
	FakeIP        bool     `json:"fake_ip,omitempty"`
	DurationMs    int64    `json:"duration_ms"`
	ReasonCode    string   `json:"reason_code,omitempty"`
	Error         string   `json:"error,omitempty"`
}

// DiagnoseRuleStep — результат шага 2 (трассировка правила маршрутизации).
type DiagnoseRuleStep struct {
	Status             string   `json:"status"` // "ok" | "error"
	Kernel             string   `json:"kernel"`
	Matched            bool     `json:"matched"`
	RuleType           string   `json:"rule_type,omitempty"`
	RulePayload        string   `json:"rule_payload,omitempty"`
	RuleIndex          int      `json:"rule_index,omitempty"`
	Source             string   `json:"source,omitempty"`
	TargetAction       string   `json:"target_action,omitempty"` // "proxy" | "direct" | "reject"
	TargetGroup        string   `json:"target_group,omitempty"`
	SelectedProxy      string   `json:"selected_proxy,omitempty"`
	OutboundTag        string   `json:"outbound_tag,omitempty"`
	OutboundGroupTags  []string `json:"outbound_group_tags,omitempty"`
	ProxyType          string   `json:"proxy_type,omitempty"`
	Undetermined       bool     `json:"undetermined,omitempty"`
	UndeterminedRule   string   `json:"undetermined_rule,omitempty"`
	UndeterminedGroup  string   `json:"undetermined_group,omitempty"`
	UndeterminedReason string   `json:"undetermined_reason,omitempty"`
	DurationMs         int64    `json:"duration_ms"`
	ReasonCode         string   `json:"reason_code,omitempty"`
	Error              string   `json:"error,omitempty"`
}

// DiagnoseArbiterStep — результат шага 3 (runtime-состояние группы и удержание арбитра).
type DiagnoseArbiterStep struct {
	Status        string                `json:"status"` // "ok" | "error" | "skipped"
	Managed       bool                  `json:"managed"`
	GroupID       string                `json:"group_id,omitempty"`
	GroupName     string                `json:"group_name,omitempty"`
	GroupMode     string                `json:"group_mode,omitempty"`
	HoldKind      string                `json:"hold_kind,omitempty"`
	Hold          *routing.RuntimeHold  `json:"hold,omitempty"`
	Current       string                `json:"current,omitempty"`
	CurrentLabel  string                `json:"current_label,omitempty"`
	SelectedNode  string                `json:"selected_node,omitempty"`
	SelectedProto string                `json:"selected_proto,omitempty"`
	Unconfirmed   bool                  `json:"unconfirmed,omitempty"`
	Chain         []routing.RuntimeLink `json:"chain,omitempty"`
	DurationMs    int64                 `json:"duration_ms"`
	ReasonCode    string                `json:"reason_code,omitempty"`
	Error         string                `json:"error,omitempty"`
}

// DiagnoseNodeStep — результат шага 4 (живая проба задержки конечного узла).
type DiagnoseNodeStep struct {
	Status     string `json:"status"` // "ok" | "error" | "skipped"
	Action     string `json:"action,omitempty"`
	NodeName   string `json:"node_name,omitempty"`
	NodeRef    string `json:"node_ref,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
	Method     string `json:"method,omitempty"` // "mihomo" | "proxyping" | "tls" | "tcp" | "none"
	LatencyMs  int    `json:"latency_ms,omitempty"`
	DurationMs int64  `json:"duration_ms"`
	ReasonCode string `json:"reason_code,omitempty"`
	Error      string `json:"error,omitempty"`
}

// RoutingDiagnose handles POST /api/routing/diagnose: runs a 4-step route
// self-diagnosis (dns → rule → arbiter → node) for either Xray or Mihomo.
func (a *API) RoutingDiagnose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	var req RoutingDiagnoseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		JSONErrorCode(w, http.StatusBadRequest, "invalid_target", "invalid request body")
		return
	}

	host, port, isIP, err := parseDiagnoseTarget(req.Target, req.Port)
	if err != nil {
		JSONErrorCode(w, http.StatusBadRequest, "invalid_target", err.Error())
		return
	}

	totalStart := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), diagnoseTotalTimeout)
	defer cancel()

	kernelState := a.activeKernelState()
	kernel := kernelState.Kernel
	if kernelState.Conflict {
		kernel = "both"
	} else if kernel == "" {
		kernel = "none"
	}
	kernelRunning := !kernelState.Conflict && (kernel == "xray" || kernel == "mihomo") && slices.Contains(kernelState.Running, kernel)

	resp := RoutingDiagnoseResponse{
		Target:        strings.TrimSpace(req.Target),
		Host:          host,
		Port:          port,
		IsIP:          isIP,
		Kernel:        kernel,
		KernelRunning: kernelRunning,
	}

	// Шаг 1: DNS
	resp.Steps.DNS = a.diagnoseStepDNS(ctx, host, isIP, kernel, kernelRunning)

	// Шаг 2: Правило маршрутизации
	resp.Steps.Rule = a.diagnoseStepRule(ctx, host, port, isIP, kernelState, kernel, kernelRunning)

	// Шаг 3: Арбитр и runtime-состояние группы
	arbStep, resolvedRef, effectiveAction, probeURL := a.diagnoseStepArbiter(ctx, kernel, kernelRunning, resp.Steps.Rule)
	resp.Steps.Arbiter = arbStep

	// Шаг 4: Живая проба конечного узла
	resp.Steps.Node = a.diagnoseStepNode(ctx, kernel, kernelRunning, effectiveAction, probeURL, resolvedRef, resp.Steps.Rule, resp.Steps.Arbiter)

	resp.Steps.DNS.Error = sanitizeDiagnoseError(resp.Steps.DNS.Error)
	resp.Steps.Rule.Error = sanitizeDiagnoseError(resp.Steps.Rule.Error)
	resp.Steps.Arbiter.Error = sanitizeDiagnoseError(resp.Steps.Arbiter.Error)
	resp.Steps.Node.Error = sanitizeDiagnoseError(resp.Steps.Node.Error)

	switch {
	case resp.Steps.DNS.Status == "error":
		resp.BrokenAt = "dns"
	case resp.Steps.Rule.Status == "error":
		resp.BrokenAt = "rule"
	case resp.Steps.Arbiter.Status == "error":
		resp.BrokenAt = "arbiter"
	case resp.Steps.Node.Status == "error":
		resp.BrokenAt = "node"
	}
	resp.TotalMs = time.Since(totalStart).Milliseconds()

	JSONSuccess(w, resp)
}

func sanitizeDiagnoseTargetRaw(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "", fmt.Errorf("target cannot be empty")
	}
	if len(clean) > 255 {
		return "", fmt.Errorf("target exceeds maximum length of 255 characters")
	}
	for _, r := range clean {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", fmt.Errorf("target contains invalid or control characters")
		}
	}
	if idx := strings.Index(clean, "://"); idx != -1 {
		if !safeDiagnoseSchemeRe.MatchString(clean[:idx]) {
			return "", fmt.Errorf("target has invalid URL scheme")
		}
		clean = clean[idx+3:]
	}
	if idx := strings.IndexAny(clean, "/?#"); idx != -1 {
		clean = clean[:idx]
	}
	clean = strings.TrimSpace(clean)
	if clean == "" {
		return "", fmt.Errorf("target host cannot be empty")
	}
	if strings.Contains(clean, "@") {
		return "", fmt.Errorf("target must not contain userinfo")
	}
	if !safeDiagnoseTargetRe.MatchString(clean) {
		return "", fmt.Errorf("target contains invalid characters")
	}
	return clean, nil
}

func splitDiagnoseHostPort(clean string) (string, int, error) {
	if h, pStr, splitErr := net.SplitHostPort(clean); splitErr == nil {
		p, pErr := strconv.Atoi(pStr)
		if pErr != nil || p < 1 || p > 65535 {
			return "", 0, fmt.Errorf("port must be between 1 and 65535")
		}
		return h, p, nil
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(clean, "["), "]")
	if net.ParseIP(trimmed) != nil {
		return trimmed, 0, nil
	}
	if strings.Contains(clean, ":") {
		return "", 0, fmt.Errorf("invalid host:port format")
	}
	return clean, 0, nil
}

func normalizeDiagnoseHost(rawHost string) (host string, isIP bool, err error) {
	host = strings.TrimSuffix(strings.TrimPrefix(rawHost, "["), "]")
	if host == "" || len(host) > 255 {
		return "", false, fmt.Errorf("invalid target host")
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String(), true, nil
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if !isValidDiagnoseDomain(host) {
		return "", false, fmt.Errorf("invalid domain name")
	}
	return host, false, nil
}

// parseDiagnoseTarget валидирует и нормализует цель диагностики (домен, IP или
// URL вида host[:port]). Отклоняет управляющие символы, userinfo, переполнение
// длины (>255) и порты вне 1..65535.
func parseDiagnoseTarget(raw string, reqPort int) (host string, port int, isIP bool, err error) {
	if reqPort < 0 || reqPort > 65535 {
		return "", 0, false, fmt.Errorf("port must be between 1 and 65535")
	}
	clean, err := sanitizeDiagnoseTargetRaw(raw)
	if err != nil {
		return "", 0, false, err
	}
	rawHost, parsedPort, err := splitDiagnoseHostPort(clean)
	if err != nil {
		return "", 0, false, err
	}
	host, isIP, err = normalizeDiagnoseHost(rawHost)
	if err != nil {
		return "", 0, false, err
	}

	port = parsedPort
	if port == 0 {
		if reqPort > 0 {
			port = reqPort
		} else {
			port = 443
		}
	}
	return host, port, isIP, nil
}

func isValidDiagnoseDomain(host string) bool {
	if host == "" || len(host) > 253 {
		return false
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return false
	}
	if strings.ContainsAny(host, ":[]/") {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
	}
	return true
}

// isDiagnoseFakeIP проверяет, попадает ли адрес в стандартные диапазоны Fake-IP
// (198.18.0.0/15 по RFC 2544 и fc00::/18 для IPv6).
func isDiagnoseFakeIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		return v4[0] == 198 && (v4[1]&0xfe) == 18
	}
	v6 := ip.To16()
	return len(v6) == net.IPv6len && v6[0] == 0xfc && v6[1] == 0x00 && (v6[2]&0xc0) == 0x00
}

func (a *API) diagnoseStepDNS(ctx context.Context, host string, isIP bool, kernel string, kernelRunning bool) DiagnoseDNSStep {
	start := time.Now()
	step := DiagnoseDNSStep{}

	if a.dns != nil {
		dv := a.dns.View()
		step.TakeoverState = dv.State
		step.TakeoverOwner = dv.Owner.Kind
	}

	if isIP {
		ip := net.ParseIP(host)
		step.Status = "skipped"
		step.Resolver = "direct_ip"
		step.Addresses = []string{host}
		step.FakeIP = isDiagnoseFakeIP(ip)
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}

	dnsCtx, cancel := context.WithTimeout(ctx, diagnoseDNSTimeout)
	defer cancel()

	// При живом Mihomo с Unix-контроллером пробуем резолв через его DNS API.
	if kernel == "mihomo" && kernelRunning && a.mihomoSvc != nil && a.mihomoSvc.HasController() {
		addrs, fakeIP, rcode, qErr := a.queryMihomoDNS(dnsCtx, host)
		if qErr == nil {
			step.Resolver = "mihomo"
			step.Addresses = addrs
			step.FakeIP = fakeIP
			step.DurationMs = time.Since(start).Milliseconds()
			if len(addrs) > 0 {
				step.Status = "ok"
				return step
			}
			step.Status = "error"
			step.ReasonCode = "dns_resolve_failed"
			if rcode != 0 {
				step.Error = fmt.Sprintf("mihomo DNS returned rcode %d", rcode)
			} else {
				step.Error = "mihomo DNS returned no addresses"
			}
			return step
		}
		// Если Clash API временно недоступен — пробуем системный резолвер.
	}

	step.Resolver = "system"
	ipAddrs, err := net.DefaultResolver.LookupIPAddr(dnsCtx, host)
	step.DurationMs = time.Since(start).Milliseconds()
	if err != nil {
		step.Status = "error"
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(dnsCtx.Err(), context.DeadlineExceeded) {
			step.ReasonCode = "dns_timeout"
		} else {
			step.ReasonCode = "dns_resolve_failed"
		}
		step.Error = err.Error()
		return step
	}

	seen := make(map[string]struct{}, len(ipAddrs))
	for _, ia := range ipAddrs {
		if ia.IP == nil {
			continue
		}
		s := ia.IP.String()
		if _, dup := seen[s]; dup {
			continue
		}
		seen[s] = struct{}{}
		step.Addresses = append(step.Addresses, s)
		if isDiagnoseFakeIP(ia.IP) {
			step.FakeIP = true
		}
	}
	if len(step.Addresses) == 0 {
		step.Status = "error"
		step.ReasonCode = "dns_resolve_failed"
		step.Error = "no addresses resolved"
		return step
	}
	step.Status = "ok"
	return step
}

func (a *API) queryMihomoDNS(ctx context.Context, host string) (addrs []string, fakeIP bool, rcode int, err error) {
	seen := make(map[string]struct{})
	parseBody := func(body []byte) (int, error) {
		var doc struct {
			Status int `json:"Status"`
			Answer []struct {
				Type int    `json:"type"`
				Data string `json:"data"`
			} `json:"Answer"`
		}
		if uErr := json.Unmarshal(body, &doc); uErr != nil {
			return 0, uErr
		}
		for _, ans := range doc.Answer {
			ip := net.ParseIP(strings.TrimSpace(ans.Data))
			if ip == nil {
				continue
			}
			s := ip.String()
			if _, dup := seen[s]; dup {
				continue
			}
			seen[s] = struct{}{}
			addrs = append(addrs, s)
			if isDiagnoseFakeIP(ip) {
				fakeIP = true
			}
		}
		return doc.Status, nil
	}

	bodyA, err := a.mihomoSvc.DNSQuery(ctx, host, "A")
	if err != nil {
		return nil, false, 0, err
	}
	rcode, err = parseBody(bodyA)
	if err != nil {
		return nil, false, 0, err
	}
	if len(addrs) == 0 && rcode == 0 {
		if bodyAAAA, err6 := a.mihomoSvc.DNSQuery(ctx, host, "AAAA"); err6 == nil {
			_, _ = parseBody(bodyAAAA)
		}
	}
	return addrs, fakeIP, rcode, nil
}

func (a *API) diagnoseStepRuleMihomo(ruleCtx context.Context, host string, port int, start time.Time, step DiagnoseRuleStep) DiagnoseRuleStep {
	if a.routeTracerSvc == nil {
		step.Status = "error"
		step.ReasonCode = "route_tracer_unavailable"
		step.Error = "route tracer service is not available"
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}
	res, err := a.routeTracerSvc.TraceRoute(ruleCtx, host, port)
	step.DurationMs = time.Since(start).Milliseconds()
	if err != nil {
		step.Status = "error"
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ruleCtx.Err(), context.DeadlineExceeded) {
			step.ReasonCode = "rule_timeout"
		} else {
			step.ReasonCode = "rule_trace_failed"
		}
		step.Error = err.Error()
		return step
	}
	step.Matched = res.Matched
	step.RuleType = res.RuleType
	step.RulePayload = res.RulePayload
	step.RuleIndex = res.RuleIndex
	step.Source = res.Source
	step.TargetAction = normalizeDiagnoseAction(res.TargetAction, res.TargetGroup)
	step.TargetGroup = res.TargetGroup
	step.SelectedProxy = res.SelectedProxy
	step.ProxyType = res.ProxyType
	step.Undetermined = res.Undetermined
	step.UndeterminedRule = res.UndeterminedRule
	step.UndeterminedGroup = res.UndeterminedGroup
	step.UndeterminedReason = res.UndeterminedReason
	if !res.Matched {
		step.Status = "error"
		step.ReasonCode = "rule_not_matched"
		return step
	}
	step.Status = "ok"
	return step
}

func (a *API) diagnoseStepRuleXray(ruleCtx context.Context, host string, port int, isIP bool, kernelRunning bool, start time.Time, step DiagnoseRuleStep) DiagnoseRuleStep {
	if a.xrayGRPCSvc == nil {
		step.Status = "error"
		step.ReasonCode = "xray_grpc_unavailable"
		step.Error = "xray gRPC service is not configured"
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}
	if !kernelRunning {
		step.Status = "error"
		step.ReasonCode = "kernel_stopped"
		step.Error = "xray core is not running"
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}
	client, release, err := a.xrayGRPCSvc.Acquire(ruleCtx)
	if err != nil {
		step.Status = "error"
		step.ReasonCode = "xray_core_unavailable"
		step.Error = err.Error()
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}
	defer release()

	input := xrayapi.RouteTestInput{
		Port:    uint32(port),
		Network: "tcp",
	}
	if isIP {
		input.IP = host
	} else {
		input.Domain = host
	}
	res, err := client.TestRoute(ruleCtx, input)
	step.DurationMs = time.Since(start).Milliseconds()
	if err != nil {
		step.Status = "error"
		if errors.Is(err, xrayapi.ErrCoreUnavailable) {
			step.ReasonCode = "xray_core_unavailable"
		} else if errors.Is(err, context.DeadlineExceeded) || errors.Is(ruleCtx.Err(), context.DeadlineExceeded) {
			step.ReasonCode = "rule_timeout"
		} else {
			step.ReasonCode = "xray_route_failed"
		}
		step.Error = err.Error()
		return step
	}
	step.Matched = res.Matched
	step.Source = "xray_grpc"
	step.OutboundTag = res.OutboundTag
	step.OutboundGroupTags = append([]string(nil), res.OutboundGroupTags...)
	step.TargetAction = normalizeDiagnoseAction("", res.OutboundTag)
	if len(res.OutboundGroupTags) > 0 {
		step.TargetGroup = res.OutboundGroupTags[0]
	} else {
		step.TargetGroup = res.OutboundTag
	}
	step.SelectedProxy = res.OutboundTag
	if !res.Matched {
		step.Status = "error"
		step.ReasonCode = "rule_not_matched"
		return step
	}
	step.Status = "ok"
	return step
}

func (a *API) diagnoseStepRule(ctx context.Context, host string, port int, isIP bool, st services.ActiveKernelState, kernel string, kernelRunning bool) DiagnoseRuleStep {
	start := time.Now()
	step := DiagnoseRuleStep{Kernel: kernel}

	if st.Conflict {
		step.Status = "error"
		step.ReasonCode = "kernel_conflict"
		step.Error = "both xray and mihomo are running simultaneously"
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}

	ruleCtx, cancel := context.WithTimeout(ctx, diagnoseRuleTimeout)
	defer cancel()

	switch kernel {
	case "mihomo":
		return a.diagnoseStepRuleMihomo(ruleCtx, host, port, start, step)
	case "xray":
		return a.diagnoseStepRuleXray(ruleCtx, host, port, isIP, kernelRunning, start, step)
	default:
		step.Status = "error"
		step.ReasonCode = "kernel_inactive"
		step.Error = "no active proxy kernel detected"
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}
}

func classifyDiagnoseTerminalProxy(values ...string) string {
	for _, raw := range values {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "direct", "freedom":
			return "direct"
		case "reject", "reject-drop", "rejectdrop", "block", "blackhole":
			return "reject"
		}
	}
	return ""
}

func sanitizeDiagnoseError(msg string) string {
	if msg == "" {
		return ""
	}
	return strings.TrimSpace(utils.RedactSensitiveTextPreservePrivate(msg))
}
func normalizeDiagnoseAction(action, target string) string {
	if term := classifyDiagnoseTerminalProxy(action, target); term != "" {
		return term
	}
	for _, raw := range []string{action, target} {
		if strings.EqualFold(strings.TrimSpace(raw), "proxy") {
			return "proxy"
		}
	}
	if strings.TrimSpace(target) != "" {
		return "proxy"
	}
	return ""
}

func resolveEffectiveProxyAction(effectiveAction string, selectedNode string, ruleStep DiagnoseRuleStep) string {
	if effectiveAction != "proxy" {
		return effectiveAction
	}
	if term := classifyDiagnoseTerminalProxy(selectedNode, ruleStep.SelectedProxy, ruleStep.ProxyType); term != "" {
		return term
	}
	return effectiveAction
}

func resolveManualArbiterTarget(group routing.RuntimeGroup, effectiveAction string) (nodeRef, selectedNode, newAction string) {
	newAction = effectiveAction
	if strings.EqualFold(group.Current, "direct") || strings.EqualFold(group.Current, "reject") {
		return "", "", strings.ToLower(group.Current)
	}
	for i := len(group.Chain) - 1; i >= 0; i-- {
		link := group.Chain[i]
		if link.Kind == "node" && link.Ref != "" {
			return link.Ref, firstNonEmpty(link.Name, link.Ref), newAction
		}
		if link.Kind == "direct" || link.Kind == "reject" {
			return "", link.Name, link.Kind
		}
	}
	if strings.HasPrefix(group.Current, "node:") {
		nodeRef = strings.TrimPrefix(group.Current, "node:")
		return nodeRef, firstNonEmpty(group.CurrentLabel, nodeRef), newAction
	}
	return "", "", newAction
}

func (a *API) resolveAutoArbiterTarget(ctx context.Context, group routing.RuntimeGroup, kernelRunning bool, ruleStep DiagnoseRuleStep) (nodeRef, selectedNode, selectedProto string) {
	if kernelRunning {
		nowCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		rn, rnErr := a.routing.RuntimeNow(nowCtx)
		cancel()
		if rnErr == nil {
			if gn, ok := rn.Groups[group.ID]; ok && gn.Known && gn.Ref != "" {
				nodeRef = gn.Ref
				for _, m := range group.Members {
					if m.Kind == "node" && m.Ref == nodeRef {
						selectedNode = firstNonEmpty(m.Name, nodeRef)
						selectedProto = m.Proto
						break
					}
				}
			}
		}
	}
	if selectedNode == "" {
		selectedNode = firstNonEmpty(ruleStep.SelectedProxy, group.CurrentLabel)
	}
	return nodeRef, selectedNode, selectedProto
}

func populateArbiterGroupMeta(step *DiagnoseArbiterStep, group routing.RuntimeGroup) {
	step.Managed = true
	step.GroupID = group.ID
	step.GroupName = group.Name
	step.GroupMode = group.Mode
	step.Current = group.Current
	step.CurrentLabel = group.CurrentLabel
	step.Unconfirmed = group.Unconfirmed
	if len(group.Chain) > 0 {
		step.Chain = append([]routing.RuntimeLink(nil), group.Chain...)
	}
	if group.Hold != nil {
		h := *group.Hold
		step.Hold = &h
		step.HoldKind = h.Kind
	}
}

func applyArbiterHoldError(step *DiagnoseArbiterStep, hold *routing.RuntimeHold) bool {
	if hold == nil || (hold.Kind != "node_missing" && !hold.Stalled) {
		return false
	}
	step.Status = "error"
	if hold.Kind == "node_missing" {
		step.ReasonCode = "arbiter_node_missing"
		step.Error = "scheduled or held target node is missing from group"
	} else {
		step.ReasonCode = "arbiter_stalled"
		step.Error = "arbiter hold could not be applied to kernel"
	}
	return true
}

func (a *API) diagnoseStepArbiter(ctx context.Context, kernel string, kernelRunning bool, ruleStep DiagnoseRuleStep) (step DiagnoseArbiterStep, nodeRef string, effectiveAction string, probeURL string) {
	start := time.Now()
	effectiveAction = ruleStep.TargetAction
	probeURL = diagnoseDefaultProbeURL

	if ruleStep.Status == "error" {
		step.Status = "skipped"
		step.ReasonCode = "rule_failed"
		step.DurationMs = time.Since(start).Milliseconds()
		return step, "", effectiveAction, probeURL
	}
	if ruleStep.TargetAction == "direct" || ruleStep.TargetAction == "reject" {
		step.Status = "skipped"
		step.ReasonCode = "action_" + ruleStep.TargetAction
		step.DurationMs = time.Since(start).Milliseconds()
		return step, "", effectiveAction, probeURL
	}
	if a.routing == nil {
		step.Status = "skipped"
		step.ReasonCode = "routing_unavailable"
		step.SelectedNode = firstNonEmpty(ruleStep.SelectedProxy, ruleStep.TargetGroup, ruleStep.OutboundTag)
		effectiveAction = resolveEffectiveProxyAction(effectiveAction, step.SelectedNode, ruleStep)
		step.DurationMs = time.Since(start).Milliseconds()
		return step, "", effectiveAction, probeURL
	}

	rv, err := a.routing.RuntimeView()
	if err != nil {
		step.Status = "error"
		step.ReasonCode = "arbiter_view_failed"
		step.Error = err.Error()
		step.DurationMs = time.Since(start).Milliseconds()
		return step, "", effectiveAction, probeURL
	}
	if rv.Probe.URL != "" {
		probeURL = rv.Probe.URL
	}

	group, found := findDiagnoseGroup(rv.Groups, kernel, ruleStep)
	if !found {
		step.Status = "skipped"
		step.Managed = false
		step.ReasonCode = "unmanaged_group"
		step.SelectedNode = firstNonEmpty(ruleStep.SelectedProxy, ruleStep.TargetGroup, ruleStep.OutboundTag)
		effectiveAction = resolveEffectiveProxyAction(effectiveAction, step.SelectedNode, ruleStep)
		step.DurationMs = time.Since(start).Milliseconds()
		return step, "", effectiveAction, probeURL
	}

	populateArbiterGroupMeta(&step, group)

	// Определяем конечный узел и протокол из цепочки ручной группы или из RuntimeNow для auto/fallback.
	switch group.Mode {
	case "manual":
		nodeRef, step.SelectedNode, effectiveAction = resolveManualArbiterTarget(group, effectiveAction)
	case "auto", "fallback":
		nodeRef, step.SelectedNode, step.SelectedProto = a.resolveAutoArbiterTarget(ctx, group, kernelRunning, ruleStep)
	default:
		step.SelectedNode = firstNonEmpty(ruleStep.SelectedProxy, group.CurrentLabel)
	}

	if nodeRef != "" && step.SelectedProto == "" {
		step.SelectedProto = lookupMemberProto(rv.Groups, nodeRef)
	}
	effectiveAction = resolveEffectiveProxyAction(effectiveAction, step.SelectedNode, ruleStep)

	if applyArbiterHoldError(&step, group.Hold) {
		step.DurationMs = time.Since(start).Milliseconds()
		return step, nodeRef, effectiveAction, probeURL
	}

	step.Status = "ok"
	step.DurationMs = time.Since(start).Milliseconds()
	return step, nodeRef, effectiveAction, probeURL
}

func findDiagnoseGroup(groups []routing.RuntimeGroup, kernel string, ruleStep DiagnoseRuleStep) (routing.RuntimeGroup, bool) {
	candidates := make([]string, 0, 4)
	if ruleStep.TargetGroup != "" {
		candidates = append(candidates, ruleStep.TargetGroup)
	}
	candidates = append(candidates, ruleStep.OutboundGroupTags...)
	if ruleStep.OutboundTag != "" {
		candidates = append(candidates, ruleStep.OutboundTag)
	}

	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		for _, g := range groups {
			if strings.EqualFold(g.Name, c) || g.ID == c {
				return g, true
			}
			if kernel == "xray" && routing.GroupTag(g.ID) == c {
				return g, true
			}
		}
	}
	return routing.RuntimeGroup{}, false
}

func lookupMemberProto(groups []routing.RuntimeGroup, ref string) string {
	for _, g := range groups {
		for _, m := range g.Members {
			if m.Kind == "node" && m.Ref == ref && m.Proto != "" {
				return m.Proto
			}
		}
	}
	return ""
}

func (a *API) diagnoseStepNode(
	ctx context.Context,
	kernel string,
	kernelRunning bool,
	action string,
	probeURL string,
	nodeRef string,
	ruleStep DiagnoseRuleStep,
	arbStep DiagnoseArbiterStep,
) DiagnoseNodeStep {
	start := time.Now()
	step := DiagnoseNodeStep{
		Action:   action,
		NodeRef:  nodeRef,
		Protocol: firstNonEmpty(arbStep.SelectedProto, ruleStep.ProxyType),
	}

	if ruleStep.Status == "error" {
		step.Status = "skipped"
		step.Method = "none"
		step.ReasonCode = "rule_failed"
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}

	if action == "direct" || action == "reject" {
		step.Status = "skipped"
		step.Method = "none"
		step.ReasonCode = "action_" + action
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}

	if arbStep.Status == "error" {
		step.Status = "skipped"
		step.Method = "none"
		step.ReasonCode = "arbiter_failed"
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}

	probeCtx, cancel := context.WithTimeout(ctx, diagnoseNodeProbeTimeout)
	defer cancel()

	switch kernel {
	case "mihomo":
		proxyName := firstNonEmpty(ruleStep.SelectedProxy, arbStep.SelectedNode, arbStep.CurrentLabel, ruleStep.TargetGroup)
		if term := classifyDiagnoseTerminalProxy(proxyName, ruleStep.ProxyType); term != "" {
			step.Action = term
			step.Status = "skipped"
			step.Method = "none"
			step.ReasonCode = "action_" + term
			step.DurationMs = time.Since(start).Milliseconds()
			return step
		}
		step.NodeName = proxyName
		step.Method = "mihomo"
		if !kernelRunning || a.mihomoSvc == nil || !a.mihomoSvc.HasController() {
			step.Status = "error"
			step.ReasonCode = "mihomo_unavailable"
			step.Error = "mihomo controller is unavailable"
			step.DurationMs = time.Since(start).Milliseconds()
			return step
		}
		if proxyName == "" {
			step.Status = "error"
			step.ReasonCode = "node_unknown"
			step.Error = "no target proxy resolved for delay check"
			step.DurationMs = time.Since(start).Milliseconds()
			return step
		}

		if a.delayGuard != nil {
			release, err := a.delayGuard.Acquire(probeCtx)
			if err != nil {
				step.Status = "error"
				step.ReasonCode = "delay_busy"
				step.Error = err.Error()
				step.DurationMs = time.Since(start).Milliseconds()
				return step
			}
			defer release()
		}

		delay, err := a.mihomoSvc.ProxyDelay(probeCtx, proxyName, probeURL, diagnoseNodeProbeTimeout)
		step.DurationMs = time.Since(start).Milliseconds()
		if err != nil {
			step.Status = "error"
			step.ReasonCode = classifyDiagnoseProbeError(err)
			step.Error = err.Error()
			return step
		}
		step.Status = "ok"
		step.LatencyMs = delay
		return step

	case "xray":
		return a.diagnoseNodeXray(probeCtx, start, step, probeURL, nodeRef, ruleStep, arbStep)

	default:
		step.Status = "skipped"
		step.Method = "none"
		step.ReasonCode = "kernel_inactive"
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}
}

func (a *API) diagnoseNodeXray(
	ctx context.Context,
	start time.Time,
	step DiagnoseNodeStep,
	probeURL string,
	nodeRef string,
	ruleStep DiagnoseRuleStep,
	arbStep DiagnoseArbiterStep,
) DiagnoseNodeStep {
	step.NodeName = firstNonEmpty(arbStep.SelectedNode, arbStep.CurrentLabel, ruleStep.OutboundTag)

	target, req, found := a.resolveDiagnoseXrayTarget(arbStep.GroupID, nodeRef, ruleStep.OutboundTag, probeURL)
	if !found {
		step.Status = "skipped"
		step.Method = "none"
		step.ReasonCode = "node_unmanaged"
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}

	step.NodeRef = target.Ref
	step.NodeName = firstNonEmpty(target.Node.Name, step.NodeName, target.Ref)
	step.Protocol = firstNonEmpty(target.Node.DisplayProtocol(), step.Protocol)

	// Пробуем полную туннельную пробу через proxyping.Runner.Probe.
	if a.ping != nil {
		if results := a.ping.Probe(ctx, req); results != nil {
			if res, ok := results[target.Ref]; ok {
				step.Method = "proxyping"
				step.DurationMs = time.Since(start).Milliseconds()
				if res.Status == proxyping.StatusOK {
					step.Status = "ok"
					step.LatencyMs = res.MS
					return step
				}
				step.Status = "error"
				step.ReasonCode = firstNonEmpty(res.Reason, res.Status, "probe_failed")
				step.Error = firstNonEmpty(res.Reason, res.Status)
				return step
			}
		}
	}

	// Фоллбек: прямая TLS/TCP-проба хоста узла, если раннер занят или не подключён.
	// Для UDP-протоколов (WireGuard/AmneziaWG/Hysteria2/TUIC) TCP/TLS-рукопожатие неприменимо.
	if diagnoseNodeOverUDP(target.Node.DisplayProtocol()) {
		step.Status = "skipped"
		step.Method = "none"
		step.ReasonCode = "udp_direct_unsupported"
		step.DurationMs = time.Since(start).Milliseconds()
		return step
	}
	latencyMs, method, reason, err := probeDiagnoseNodeDirect(ctx, target.Node)
	step.Method = method
	step.DurationMs = time.Since(start).Milliseconds()
	if err != nil {
		step.Status = "error"
		step.ReasonCode = reason
		step.Error = err.Error()
		return step
	}
	step.Status = "ok"
	step.LatencyMs = latencyMs
	return step
}

func (a *API) resolveDiagnoseXrayTarget(groupID, nodeRef, outboundTag, probeURL string) (proxyping.Target, proxyping.Request, bool) {
	if a.routing == nil {
		return proxyping.Target{}, proxyping.Request{}, false
	}

	var baseReq proxyping.Request
	var err error
	if groupID != "" {
		baseReq, err = a.routing.PingRequest(proxyping.ScopeGroup, groupID)
	}
	if err != nil || len(baseReq.Targets) == 0 {
		baseReq, err = a.routing.PingRequest(proxyping.ScopeAll, "")
		if err != nil || len(baseReq.Targets) == 0 {
			return proxyping.Target{}, proxyping.Request{}, false
		}
	}

	var matched proxyping.Target
	found := false
	for _, t := range baseReq.Targets {
		if nodeRef != "" && t.Ref == nodeRef {
			matched = t
			found = true
			break
		}
		if nodeRef == "" && outboundTag != "" && (t.Ref == outboundTag || strings.EqualFold(t.Node.Name, outboundTag)) {
			matched = t
			found = true
			break
		}
	}
	if !found {
		return proxyping.Target{}, proxyping.Request{}, false
	}

	req := proxyping.Request{
		Scope:     proxyping.ScopeRepick,
		Group:     groupID,
		Kernel:    "xray",
		Method:    proxyping.MethodXray,
		Targets:   []proxyping.Target{matched},
		URL:       firstNonEmpty(baseReq.URL, probeURL, diagnoseDefaultProbeURL),
		Timeout:   diagnoseNodeProbeTimeout,
		Confirmed: true,
	}
	return matched, req, true
}

func probeDiagnoseNodeTLS(ctx context.Context, dest, sni string) (int, string, string, error) {
	type tlsOut struct {
		res *services.TLSPingResult
		err error
	}
	ch := make(chan tlsOut, 1)
	go func() {
		res, pErr := services.TLSPing(dest, sni, nil, true)
		ch <- tlsOut{res: res, err: pErr}
	}()
	select {
	case <-ctx.Done():
		return 0, "tls", "timeout", ctx.Err()
	case out := <-ch:
		if out.err != nil {
			return 0, "tls", "tls_failed", out.err
		}
		if out.res == nil || !out.res.OK {
			msg := "tls handshake failed"
			if out.res != nil && out.res.Error != "" {
				msg = out.res.Error
			}
			return 0, "tls", "tls_failed", errors.New(msg)
		}
		return int(out.res.HandshakeMs), "tls", "", nil
	}
}

func probeDiagnoseNodeDirect(ctx context.Context, n nodes.Node) (latencyMs int, method string, reason string, err error) {
	if n.Host == "" || n.Port <= 0 || n.Port > 65535 {
		return 0, "tls", "invalid_node_endpoint", fmt.Errorf("node endpoint is empty")
	}

	dest := net.JoinHostPort(n.Host, strconv.Itoa(n.Port))
	if n.TLS == nil && n.Reality == nil && !diagnoseNodeOverUDP(n.DisplayProtocol()) {
		start := time.Now()
		var d net.Dialer
		conn, dialErr := d.DialContext(ctx, "tcp", dest)
		elapsed := int(time.Since(start).Milliseconds())
		if dialErr != nil {
			return 0, "tcp", classifyDiagnoseProbeError(dialErr), dialErr
		}
		_ = conn.Close()
		return elapsed, "tcp", "", nil
	}

	sni := ""
	if n.TLS != nil {
		sni = n.TLS.SNI
	}
	return probeDiagnoseNodeTLS(ctx, dest, sni)
}

func diagnoseNodeOverUDP(protocol string) bool {
	switch strings.ToLower(protocol) {
	case "hysteria2", "hysteria", "tuic", "wireguard", "awg", "amneziawg":
		return true
	}
	return false
}

func classifyDiagnoseProbeError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	if strings.Contains(strings.ToLower(err.Error()), "timeout") {
		return "timeout"
	}
	return "delay_failed"
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
