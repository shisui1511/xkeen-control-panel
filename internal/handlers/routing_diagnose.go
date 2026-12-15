package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/routing"
	"github.com/shisui1511/xkeen-control-panel/internal/xrayapi"
)

const (
	diagnoseStatusOK      = "ok"
	diagnoseStatusWarn    = "warn"
	diagnoseStatusFail    = "fail"
	diagnoseStatusSkipped = "skipped"

	diagnoseActionProxy  = "proxy"
	diagnoseActionDirect = "direct"
	diagnoseActionReject = "reject"

	diagnoseTotalTimeout = 25 * time.Second
	diagnoseDNSTimeout   = 5 * time.Second
	diagnoseRuleTimeout  = 12 * time.Second
	diagnosePingTimeout  = 5 * time.Second
)

var safeDiagnoseTargetRe = regexp.MustCompile(`^[a-zA-Z0-9.\-_:/\[\]]+$`)

// RoutingDiagnoseRequest — входной JSON для POST /api/routing/diagnose.
type RoutingDiagnoseRequest struct {
	Target string `json:"target"`
	Port   int    `json:"port,omitempty"`
}

// RoutingDiagnoseResponse — единый 4-шаговый ответ самодиагностики маршрута.
type RoutingDiagnoseResponse struct {
	Target     string               `json:"target"`
	Port       int                  `json:"port"`
	Kernel     string               `json:"kernel"`
	Running    bool                 `json:"running"`
	BrokenAt   string               `json:"broken_at"`
	Steps      RoutingDiagnoseSteps `json:"steps"`
	DurationMs int64                `json:"duration_ms"`
}

// RoutingDiagnoseSteps — шаги самодиагностики в порядке dns → rule → arbiter → node.
type RoutingDiagnoseSteps struct {
	DNS     DiagnoseDNSStep     `json:"dns"`
	Rule    DiagnoseRuleStep    `json:"rule"`
	Arbiter DiagnoseArbiterStep `json:"arbiter"`
	Node    DiagnoseNodeStep    `json:"node"`
}

// DiagnoseDNSStep — результат шага 1 (DNS-резолв и состояние перехвата).
type DiagnoseDNSStep struct {
	Status         string   `json:"status"`
	IsIP           bool     `json:"is_ip,omitempty"`
	IPs            []string `json:"ips,omitempty"`
	FakeIP         bool     `json:"fake_ip,omitempty"`
	Source         string   `json:"source,omitempty"`
	TakeoverState  string   `json:"takeover_state,omitempty"`
	TakeoverOwner  string   `json:"takeover_owner,omitempty"`
	TakeoverKernel string   `json:"takeover_kernel,omitempty"`
	DurationMs     int64    `json:"duration_ms"`
	Error          string   `json:"error,omitempty"`
}

// DiagnoseRuleStep — результат шага 2 (матчинг правила маршрутизации ядра).
type DiagnoseRuleStep struct {
	Status        string `json:"status"`
	Matched       bool   `json:"matched"`
	RuleType      string `json:"rule_type,omitempty"`
	RulePayload   string `json:"rule_payload,omitempty"`
	TargetAction  string `json:"target_action,omitempty"`
	TargetGroup   string `json:"target_group,omitempty"`
	SelectedProxy string `json:"selected_proxy,omitempty"`
	OutboundTag   string `json:"outbound_tag,omitempty"`
	RuleTag       string `json:"rule_tag,omitempty"`
	Source        string `json:"source,omitempty"`
	Undetermined  bool   `json:"undetermined,omitempty"`
	DurationMs    int64  `json:"duration_ms"`
	Error         string `json:"error,omitempty"`
}

// DiagnoseArbiterStep — результат шага 3 (целевая группа и удержание арбитра).
type DiagnoseArbiterStep struct {
	Status       string                `json:"status"`
	Action       string                `json:"action,omitempty"`
	GroupID      string                `json:"group_id,omitempty"`
	GroupName    string                `json:"group_name,omitempty"`
	Mode         string                `json:"mode,omitempty"`
	HoldKind     string                `json:"hold_kind,omitempty"`
	Hold         *routing.RuntimeHold  `json:"hold,omitempty"`
	Current      string                `json:"current,omitempty"`
	CurrentLabel string                `json:"current_label,omitempty"`
	Chain        []routing.RuntimeLink `json:"chain,omitempty"`
	Error        string                `json:"error,omitempty"`
}

// DiagnoseNodeStep — результат шага 4 (конечный узел и живая проба).
type DiagnoseNodeStep struct {
	Status     string `json:"status"`
	Kind       string `json:"kind,omitempty"`
	NodeRef    string `json:"node_ref,omitempty"`
	NodeName   string `json:"node_name,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
	LatencyMs  int    `json:"latency_ms,omitempty"`
	Method     string `json:"method,omitempty"`
	Error      string `json:"error,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
}

// RoutingDiagnose обрабатывает POST /api/routing/diagnose: за 1 RTT выполняет
// 4-шаговую самодиагностику маршрута (dns → rule → arbiter → node) для Xray и Mihomo.
func (a *API) RoutingDiagnose(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	var req RoutingDiagnoseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		a.errorResponse(w, "invalid request body", http.StatusBadRequest)
		return
	}

	host, port, isIP, err := parseDiagnoseTarget(req.Target, req.Port)
	if err != nil {
		a.errorResponse(w, err.Error(), http.StatusBadRequest)
		return
	}

	started := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), diagnoseTotalTimeout)
	defer cancel()

	st := a.activeKernelState()
	dnsStep := a.diagnoseDNSStep(ctx, host, isIP, st)
	ruleStep := a.diagnoseRuleStep(ctx, host, isIP, port, st)
	arbiterStep := a.diagnoseArbiterStep(st, ruleStep)
	nodeStep := a.diagnoseNodeStep(ctx, ruleStep, arbiterStep)

	steps := RoutingDiagnoseSteps{
		DNS:     dnsStep,
		Rule:    ruleStep,
		Arbiter: arbiterStep,
		Node:    nodeStep,
	}

	JSONSuccess(w, RoutingDiagnoseResponse{
		Target:     host,
		Port:       port,
		Kernel:     st.Label(),
		Running:    len(st.Running) > 0,
		BrokenAt:   computeBrokenAt(steps),
		Steps:      steps,
		DurationMs: time.Since(started).Milliseconds(),
	})
}

func parseDiagnoseTarget(raw string, reqPort int) (string, int, bool, error) {
	if reqPort < 0 || reqPort > 65535 {
		return "", 0, false, fmt.Errorf("port must be between 1 and 65535")
	}
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "", 0, false, fmt.Errorf("target cannot be empty")
	}
	if len(clean) > 255 {
		return "", 0, false, fmt.Errorf("target exceeds 255 characters")
	}

	if idx := strings.Index(clean, "://"); idx != -1 {
		clean = clean[idx+3:]
	}
	if idx := strings.IndexAny(clean, "/?#"); idx != -1 {
		clean = clean[:idx]
	}
	clean = strings.TrimSpace(clean)
	if clean == "" || !safeDiagnoseTargetRe.MatchString(clean) {
		return "", 0, false, fmt.Errorf("target contains invalid characters")
	}

	host, port, err := splitDiagnoseHostPort(clean, reqPort)
	if err != nil {
		return "", 0, false, err
	}
	isIP := net.ParseIP(host) != nil
	return strings.ToLower(host), port, isIP, nil
}

func splitDiagnoseHostPort(clean string, reqPort int) (string, int, error) {
	host := clean
	port := reqPort
	if h, pStr, err := net.SplitHostPort(clean); err == nil {
		p, pErr := strconv.Atoi(pStr)
		if pErr != nil || p < 1 || p > 65535 {
			return "", 0, fmt.Errorf("port must be between 1 and 65535")
		}
		host = h
		port = p
	}
	host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	if host == "" {
		return "", 0, fmt.Errorf("target host cannot be empty")
	}
	if port == 0 {
		port = 443
	}
	return host, port, nil
}

func (a *API) diagnoseDNSStep(ctx context.Context, host string, isIP bool, st services.ActiveKernelState) DiagnoseDNSStep {
	started := time.Now()
	step := DiagnoseDNSStep{}
	if a.dns != nil {
		dv := a.dns.View()
		step.TakeoverState = dv.State
		step.TakeoverOwner = dv.Owner.Kind
		step.TakeoverKernel = dv.Kernel
	}

	if isIP {
		step.Status = diagnoseStatusSkipped
		step.IsIP = true
		step.IPs = []string{host}
		step.DurationMs = time.Since(started).Milliseconds()
		return step
	}

	dnsCtx, cancel := context.WithTimeout(ctx, diagnoseDNSTimeout)
	defer cancel()

	if !st.Conflict && st.Kernel == "mihomo" && len(st.Running) > 0 && a.mihomoSvc != nil && a.mihomoSvc.HasController() {
		if ips, fakeIP, ok := a.diagnoseDNSMihomo(dnsCtx, host); ok {
			step.Status = diagnoseStatusOK
			step.Source = "mihomo_dns"
			step.IPs = ips
			step.FakeIP = fakeIP
			step.DurationMs = time.Since(started).Milliseconds()
			return step
		}
	}

	ips, err := net.DefaultResolver.LookupHost(dnsCtx, host)
	step.Source = "system"
	if err != nil || len(ips) == 0 {
		step.Status = diagnoseStatusFail
		if err != nil {
			step.Error = err.Error()
		} else {
			step.Error = "no_dns_records"
		}
	} else {
		step.Status = diagnoseStatusOK
		step.IPs = ips
		step.FakeIP = containsFakeIP(ips)
	}
	step.DurationMs = time.Since(started).Milliseconds()
	return step
}

func (a *API) diagnoseDNSMihomo(ctx context.Context, host string) ([]string, bool, bool) {
	raw, err := a.mihomoSvc.DNSQuery(ctx, host, "A")
	if err != nil {
		return nil, false, false
	}
	var payload struct {
		Answer []struct {
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, false, false
	}
	ips := make([]string, 0, len(payload.Answer))
	for _, ans := range payload.Answer {
		val := strings.TrimSpace(ans.Data)
		if net.ParseIP(val) != nil {
			ips = append(ips, val)
		}
	}
	if len(ips) == 0 {
		return nil, false, false
	}
	return ips, containsFakeIP(ips), true
}

func containsFakeIP(ips []string) bool {
	for _, s := range ips {
		ip := net.ParseIP(s)
		if ip == nil {
			continue
		}
		if ip4 := ip.To4(); ip4 != nil && ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19) {
			return true
		}
	}
	return false
}

func (a *API) diagnoseRuleStep(ctx context.Context, host string, isIP bool, port int, st services.ActiveKernelState) DiagnoseRuleStep {
	started := time.Now()
	if st.Conflict {
		return DiagnoseRuleStep{
			Status:     diagnoseStatusFail,
			Error:      "kernel_conflict",
			DurationMs: time.Since(started).Milliseconds(),
		}
	}
	if len(st.Running) == 0 || (st.Kernel != "mihomo" && st.Kernel != "xray") {
		return DiagnoseRuleStep{
			Status:     diagnoseStatusFail,
			Error:      "kernel_not_running",
			DurationMs: time.Since(started).Milliseconds(),
		}
	}

	ruleCtx, cancel := context.WithTimeout(ctx, diagnoseRuleTimeout)
	defer cancel()

	if st.Kernel == "mihomo" {
		return a.diagnoseRuleMihomo(ruleCtx, host, port, started)
	}
	return a.diagnoseRuleXray(ruleCtx, host, isIP, port, started)
}

func (a *API) diagnoseRuleMihomo(ctx context.Context, host string, port int, started time.Time) DiagnoseRuleStep {
	if a.routeTracerSvc == nil {
		return DiagnoseRuleStep{
			Status:     diagnoseStatusFail,
			Error:      "route_tracer_unavailable",
			DurationMs: time.Since(started).Milliseconds(),
		}
	}
	res, err := a.routeTracerSvc.TraceRoute(ctx, host, port)
	if err != nil {
		return DiagnoseRuleStep{
			Status:     diagnoseStatusFail,
			Error:      err.Error(),
			DurationMs: time.Since(started).Milliseconds(),
		}
	}
	status := diagnoseStatusOK
	if res.Undetermined {
		status = diagnoseStatusWarn
	}
	return DiagnoseRuleStep{
		Status:        status,
		Matched:       res.Matched,
		RuleType:      res.RuleType,
		RulePayload:   res.RulePayload,
		TargetAction:  normalizeRuleAction(res.TargetAction),
		TargetGroup:   res.TargetGroup,
		SelectedProxy: res.SelectedProxy,
		Source:        res.Source,
		Undetermined:  res.Undetermined,
		DurationMs:    time.Since(started).Milliseconds(),
	}
}

func (a *API) diagnoseRuleXray(ctx context.Context, host string, isIP bool, port int, started time.Time) DiagnoseRuleStep {
	if a.xrayGRPCSvc == nil {
		return DiagnoseRuleStep{
			Status:     diagnoseStatusFail,
			Error:      "xray_grpc_unavailable",
			DurationMs: time.Since(started).Milliseconds(),
		}
	}
	client, release, err := a.xrayGRPCSvc.Acquire(ctx)
	if err != nil {
		return DiagnoseRuleStep{
			Status:     diagnoseStatusFail,
			Error:      "xray_grpc_unavailable",
			DurationMs: time.Since(started).Milliseconds(),
		}
	}
	defer release()

	input := xrayapi.RouteTestInput{Port: uint32(port)}
	if isIP {
		input.IP = host
	} else {
		input.Domain = host
	}
	res, err := client.TestRoute(ctx, input)
	if err != nil {
		errMsg := err.Error()
		if errors.Is(err, xrayapi.ErrCoreUnavailable) {
			errMsg = "xray_grpc_unavailable"
		}
		return DiagnoseRuleStep{
			Status:     diagnoseStatusFail,
			Error:      errMsg,
			DurationMs: time.Since(started).Milliseconds(),
		}
	}

	action := normalizeRuleAction(res.OutboundTag)
	targetGroup := ""
	if action == diagnoseActionProxy {
		targetGroup = res.OutboundTag
		if len(res.OutboundGroupTags) > 0 {
			targetGroup = res.OutboundGroupTags[0]
		}
	}
	return DiagnoseRuleStep{
		Status:       diagnoseStatusOK,
		Matched:      res.Matched,
		TargetAction: action,
		TargetGroup:  targetGroup,
		OutboundTag:  res.OutboundTag,
		RuleTag:      strings.Join(res.RuleGroups, ","),
		Source:       "xray_grpc",
		DurationMs:   time.Since(started).Milliseconds(),
	}
}

func normalizeRuleAction(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case diagnoseActionDirect, routing.TagDirect:
		return diagnoseActionDirect
	case diagnoseActionReject, "reject-drop", "block", routing.TagBlock:
		return diagnoseActionReject
	default:
		return diagnoseActionProxy
	}
}

func (a *API) diagnoseArbiterStep(st services.ActiveKernelState, ruleStep DiagnoseRuleStep) DiagnoseArbiterStep {
	if ruleStep.Status == diagnoseStatusFail {
		return DiagnoseArbiterStep{Status: diagnoseStatusSkipped}
	}
	if ruleStep.TargetAction == diagnoseActionDirect || ruleStep.TargetAction == diagnoseActionReject {
		return DiagnoseArbiterStep{
			Status: diagnoseStatusSkipped,
			Action: ruleStep.TargetAction,
		}
	}
	if a.routing == nil {
		return DiagnoseArbiterStep{Status: diagnoseStatusSkipped}
	}

	rv, err := a.routing.RuntimeView()
	if err != nil {
		return DiagnoseArbiterStep{Status: diagnoseStatusSkipped, Error: err.Error()}
	}
	g := findDiagnoseGroup(rv.Groups, st, ruleStep)
	if g == nil {
		return DiagnoseArbiterStep{Status: diagnoseStatusSkipped}
	}

	step := DiagnoseArbiterStep{
		Status:       diagnoseStatusOK,
		GroupID:      g.ID,
		GroupName:    g.Name,
		Mode:         g.Mode,
		HoldKind:     "manual",
		Current:      g.Current,
		CurrentLabel: g.CurrentLabel,
		Chain:        g.Chain,
	}
	if g.Hold != nil {
		holdCopy := *g.Hold
		step.Hold = &holdCopy
		step.HoldKind = g.Hold.Kind
		if g.Hold.Kind == "node_missing" || g.Hold.Stalled {
			step.Status = diagnoseStatusFail
		} else {
			step.Status = diagnoseStatusWarn
		}
	}
	return step
}

func findDiagnoseGroup(groups []routing.RuntimeGroup, st services.ActiveKernelState, ruleStep DiagnoseRuleStep) *routing.RuntimeGroup {
	for i := range groups {
		g := &groups[i]
		if st.Kernel == "xray" {
			if matchXrayGroup(g, ruleStep) {
				return g
			}
			continue
		}
		if g.Name == ruleStep.TargetGroup || g.ID == ruleStep.TargetGroup {
			return g
		}
	}
	return nil
}

func matchXrayGroup(g *routing.RuntimeGroup, ruleStep DiagnoseRuleStep) bool {
	tag := routing.GroupTag(g.ID)
	for _, candidate := range []string{ruleStep.TargetGroup, ruleStep.OutboundTag} {
		if candidate == "" {
			continue
		}
		if candidate == tag || candidate == g.ID {
			return true
		}
	}
	for _, part := range strings.Split(ruleStep.RuleTag, ",") {
		p := strings.TrimSpace(part)
		if p != "" && (p == tag || p == g.ID) {
			return true
		}
	}
	return false
}

func (a *API) diagnoseNodeStep(ctx context.Context, ruleStep DiagnoseRuleStep, arbiterStep DiagnoseArbiterStep) DiagnoseNodeStep {
	if ruleStep.Status == diagnoseStatusFail {
		return DiagnoseNodeStep{Status: diagnoseStatusSkipped}
	}
	if action := terminalActionKind(ruleStep, arbiterStep); action != "" {
		status := diagnoseStatusOK
		if action == diagnoseActionReject {
			status = diagnoseStatusWarn
		}
		return DiagnoseNodeStep{Status: status, Kind: action}
	}

	nodeRef, nodeName := a.resolveDiagnoseNodeRef(ctx, arbiterStep)
	if nodeRef == "" {
		fallbackName := firstNonEmpty(ruleStep.SelectedProxy, ruleStep.OutboundTag)
		if fallbackName == "" {
			return DiagnoseNodeStep{Status: diagnoseStatusSkipped}
		}
		return DiagnoseNodeStep{
			Status:   diagnoseStatusSkipped,
			Kind:     "node",
			NodeName: fallbackName,
		}
	}

	pingReq, target, ok := a.buildSingleNodePingRequest(arbiterStep.GroupID, nodeRef)
	step := DiagnoseNodeStep{
		Kind:     "node",
		NodeRef:  nodeRef,
		NodeName: nodeName,
	}
	if !ok {
		step.Status = diagnoseStatusSkipped
		return step
	}
	step.NodeName = firstNonEmpty(target.Node.Name, nodeName)
	step.Protocol = target.Node.Protocol
	return a.probeDiagnoseNode(ctx, pingReq, target, step)
}

func terminalActionKind(ruleStep DiagnoseRuleStep, arbiterStep DiagnoseArbiterStep) string {
	if ruleStep.TargetAction == diagnoseActionDirect || ruleStep.TargetAction == diagnoseActionReject {
		return ruleStep.TargetAction
	}
	if n := len(arbiterStep.Chain); n > 0 {
		last := arbiterStep.Chain[n-1].Kind
		if last == diagnoseActionDirect || last == diagnoseActionReject {
			return last
		}
	}
	if arbiterStep.Current == diagnoseActionDirect || arbiterStep.Current == diagnoseActionReject {
		return arbiterStep.Current
	}
	return ""
}

func (a *API) resolveDiagnoseNodeRef(ctx context.Context, arbiterStep DiagnoseArbiterStep) (string, string) {
	for i := len(arbiterStep.Chain) - 1; i >= 0; i-- {
		link := arbiterStep.Chain[i]
		if link.Kind == "node" && link.Ref != "" {
			return link.Ref, link.Name
		}
	}
	if strings.HasPrefix(arbiterStep.Current, "node:") {
		return strings.TrimPrefix(arbiterStep.Current, "node:"), arbiterStep.CurrentLabel
	}
	if arbiterStep.GroupID == "" || a.routing == nil {
		return "", ""
	}
	rn, err := a.routing.RuntimeNow(ctx)
	if err != nil {
		return "", ""
	}
	if gn, ok := rn.Groups[arbiterStep.GroupID]; ok && gn.Known && gn.Ref != "" {
		return gn.Ref, ""
	}
	return "", ""
}

func (a *API) buildSingleNodePingRequest(groupID, nodeRef string) (proxyping.Request, proxyping.Target, bool) {
	if a.routing == nil {
		return proxyping.Request{}, proxyping.Target{}, false
	}
	var req proxyping.Request
	var err error
	if groupID != "" {
		req, err = a.routing.PingRequest(proxyping.ScopeGroup, groupID)
	}
	if groupID == "" || err != nil {
		req, err = a.routing.PingRequest(proxyping.ScopeAll, "")
		if err != nil {
			return proxyping.Request{}, proxyping.Target{}, false
		}
	}
	for _, t := range req.Targets {
		if t.Ref == nodeRef {
			req.Targets = []proxyping.Target{t}
			req.Timeout = diagnosePingTimeout
			return req, t, true
		}
	}
	return proxyping.Request{}, proxyping.Target{}, false
}

func (a *API) probeDiagnoseNode(ctx context.Context, pingReq proxyping.Request, target proxyping.Target, step DiagnoseNodeStep) DiagnoseNodeStep {
	pingCtx, cancel := context.WithTimeout(ctx, diagnosePingTimeout)
	defer cancel()

	if a.ping != nil {
		if results := a.ping.Probe(pingCtx, pingReq); results != nil {
			if res, ok := results[target.Ref]; ok {
				step.LatencyMs = res.MS
				step.Method = res.Method
				step.ReasonCode = res.Reason
				if res.Status == proxyping.StatusOK {
					step.Status = diagnoseStatusOK
				} else {
					step.Status = diagnoseStatusFail
					step.Error = firstNonEmpty(res.Reason, res.Status)
				}
				return step
			}
		}
	}
	return diagnoseNodeTLSFallback(pingCtx, target.Node, step)
}

func diagnoseNodeTLSFallback(ctx context.Context, n nodes.Node, step DiagnoseNodeStep) DiagnoseNodeStep {
	step.Method = proxyping.MethodTLS
	if n.Host == "" || n.Port <= 0 {
		step.Status = diagnoseStatusFail
		step.ReasonCode = proxyping.ReasonConnect
		step.Error = "node_address_missing"
		return step
	}
	sni := ""
	if n.TLS != nil {
		sni = n.TLS.SNI
	}
	dest := net.JoinHostPort(n.Host, strconv.Itoa(n.Port))
	type tlsOutcome struct {
		res *services.TLSPingResult
		err error
	}
	ch := make(chan tlsOutcome, 1)
	go func() {
		res, err := services.TLSPing(dest, sni, nil, true)
		ch <- tlsOutcome{res: res, err: err}
	}()

	select {
	case <-ctx.Done():
		step.Status = diagnoseStatusFail
		step.ReasonCode = proxyping.ReasonTimeout
		step.Error = ctx.Err().Error()
	case out := <-ch:
		if out.err != nil || out.res == nil || !out.res.OK {
			step.Status = diagnoseStatusFail
			step.ReasonCode = proxyping.ReasonTLS
			if out.err != nil {
				step.Error = out.err.Error()
			} else if out.res != nil {
				step.Error = out.res.Error
			}
		} else {
			step.Status = diagnoseStatusOK
			step.LatencyMs = int(out.res.HandshakeMs)
		}
	}
	return step
}

func computeBrokenAt(steps RoutingDiagnoseSteps) string {
	switch {
	case steps.DNS.Status == diagnoseStatusFail:
		return "dns"
	case steps.Rule.Status == diagnoseStatusFail:
		return "rule"
	case steps.Arbiter.Status == diagnoseStatusFail:
		return "arbiter"
	case steps.Node.Status == diagnoseStatusFail:
		return "node"
	default:
		return ""
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
