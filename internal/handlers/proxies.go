package handlers

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
)

// Маршруты страницы «Прокси» при слое «Конфигурация» (фаза 150) читают
// применённое состояние через сервис маршрутизации и защищены HandleProtected.
// Работают сразу после старта, независимо от активного ядра: проверяется только
// наличие созданных в main.go служб, без них — 404 not_found.
func (a *API) requireProxies(w http.ResponseWriter, r *http.Request) bool {
	return a.requireRouting(w, r)
}

func (a *API) ConfigProxies(w http.ResponseWriter, r *http.Request) {
	if !a.requireMethod(w, r, http.MethodGet) || !a.requireProxies(w, r) {
		return
	}
	view, err := a.routing.RuntimeView()
	if err != nil {
		a.writeRoutingError(w, r, err)
		return
	}
	JSONSuccess(w, view)
}

func (a *API) ConfigProxiesNow(w http.ResponseWriter, r *http.Request) {
	if !a.requireMethod(w, r, http.MethodGet) || !a.requireProxies(w, r) {
		return
	}
	now, err := a.routing.RuntimeNow(r.Context())
	if err != nil {
		a.writeRoutingError(w, r, err)
		return
	}
	JSONSuccess(w, now)
}

func (a *API) requirePing(w http.ResponseWriter, r *http.Request) bool {
	if !a.requireProxies(w, r) {
		return false
	}
	if a.ping == nil {
		JSONErrorCode(w, http.StatusNotFound, "not_found", a.t(r, "error.not_found"))
		return false
	}
	return true
}

func (a *API) ConfigProxiesResults(w http.ResponseWriter, r *http.Request) {
	if !a.requireMethod(w, r, http.MethodGet) || !a.requirePing(w, r) {
		return
	}
	JSONSuccess(w, a.ping.Snapshot())
}

func (a *API) ConfigProxiesPing(w http.ResponseWriter, r *http.Request) {
	if !a.requireMethod(w, r, http.MethodPost) || !a.requirePing(w, r) {
		return
	}
	var body struct {
		Scope     string `json:"scope"`
		Group     string `json:"group"`
		Confirmed bool   `json:"confirmed"`
	}
	if !a.decodeLayerBodyLimit(w, r, &body, 8<<10) {
		return
	}
	req, err := a.routing.PingRequest(body.Scope, body.Group)
	if err != nil {
		a.writeRoutingError(w, r, err)
		return
	}
	req.Confirmed = body.Confirmed
	start, err := a.ping.Launch(req)
	if err != nil {
		a.writePingStartError(w, r, err)
		return
	}
	JSONSuccess(w, start)
}

func (a *API) writePingStartError(w http.ResponseWriter, r *http.Request, err error) {
	var confirmation *proxyping.ConfirmationError
	var memory *proxyping.MemoryError
	var busy *proxyping.BusyError
	switch {
	case errors.As(err, &confirmation):
		JSONErrorCodeParamsData(w, http.StatusConflict, "confirmation_required", a.t(r, "configlayer.routing.ping_confirmation_required"),
			map[string]string{"class": string(confirmation.Profile.Class)}, confirmation.Profile)
	case errors.As(err, &memory):
		JSONErrorCodeParams(w, http.StatusConflict, "low_memory", a.t(r, "configlayer.routing.ping_low_memory"), map[string]string{
			"need_mb": strconv.FormatUint(memory.NeedMiB, 10), "free_mb": strconv.FormatUint(memory.FreeMiB, 10),
		})
	case errors.As(err, &busy):
		JSONErrorCodeParams(w, http.StatusConflict, "heavy_busy", a.t(r, "configlayer.routing.ping_heavy_busy"),
			map[string]string{"operation": busy.Operation.Kind})
	case errors.Is(err, proxyping.ErrKernelBusy):
		JSONErrorCode(w, http.StatusConflict, "kernel_op_in_progress", a.t(r, "kernel.op_in_progress"))
	default:
		a.writeRoutingError(w, r, err)
	}
}

func (a *API) ConfigProxiesPingCancel(w http.ResponseWriter, r *http.Request) {
	if !a.requireMethod(w, r, http.MethodPost) || !a.requirePing(w, r) {
		return
	}
	batch, err := a.ping.Cancel()
	if err != nil {
		a.writeRoutingError(w, r, err)
		return
	}
	JSONSuccess(w, batch)
}

func (a *API) ConfigProxiesConfirm(w http.ResponseWriter, r *http.Request) {
	if !a.requireMethod(w, r, http.MethodPost) || !a.requireProxies(w, r) {
		return
	}
	var body struct {
		Group string `json:"group"`
	}
	if !a.decodeLayerBodyLimit(w, r, &body, 8<<10) {
		return
	}
	res, err := a.routing.Confirm(context.WithoutCancel(r.Context()), body.Group)
	if err != nil {
		a.writeRoutingError(w, r, err)
		return
	}
	JSONSuccess(w, res)
}
