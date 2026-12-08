package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/shisui1511/xkeen-control-panel/internal/services/routing"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
)

func (a *API) requireSpeedService(w http.ResponseWriter, r *http.Request) bool {
	if !a.requireRouting(w, r) {
		return false
	}
	if a.speed == nil {
		JSONErrorCode(w, http.StatusNotFound, "not_found", a.t(r, "error.not_found"))
		return false
	}
	return true
}

func (a *API) requireSpeedRoute(w http.ResponseWriter, r *http.Request) bool {
	if !a.requireSpeedService(w, r) {
		return false
	}
	view, err := a.routing.RuntimeView()
	if err != nil {
		a.writeRoutingError(w, r, err)
		return false
	}
	if view.State == routing.RuntimeStateUserProfile || view.State == routing.RuntimeStateConflict {
		JSONErrorCode(w, http.StatusNotFound, "not_found", a.t(r, "error.not_found"))
		return false
	}
	return true
}

func (a *API) ConfigSpeedtest(w http.ResponseWriter, r *http.Request) {
	if !a.requireMethod(w, r, http.MethodGet) || !a.requireSpeedRoute(w, r) {
		return
	}
	JSONSuccess(w, a.speed.Snapshot())
}

func (a *API) ConfigSpeedtestStart(w http.ResponseWriter, r *http.Request) {
	if !a.requireMethod(w, r, http.MethodPost) || !a.requireSpeedRoute(w, r) {
		return
	}
	var req speedtest.Request
	if !a.decodeSpeedBody(w, r, &req) {
		return
	}
	start, err := a.speed.Launch(req)
	if err != nil {
		a.writeSpeedError(w, r, err)
		return
	}
	if !start.Joined {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
	}
	JSONSuccess(w, start)
}

func (a *API) ConfigSpeedtestCancel(w http.ResponseWriter, r *http.Request) {
	if !a.requireMethod(w, r, http.MethodPost) || !a.requireSpeedService(w, r) {
		return
	}
	var req struct {
		BatchID string `json:"batch_id"`
	}
	if !a.decodeSpeedBody(w, r, &req) {
		return
	}
	batch, err := a.speed.Cancel(req.BatchID)
	if err != nil {
		a.writeSpeedError(w, r, err)
		return
	}
	JSONSuccess(w, map[string]any{"batch_id": batch.ID, "batch": batch})
}

func (a *API) ConfigSpeedtestSettings(w http.ResponseWriter, r *http.Request) {
	if !a.requireMethod(w, r, http.MethodPut) || !a.requireSpeedRoute(w, r) {
		return
	}
	var req struct {
		DirectURL *string `json:"direct_url"`
		NodeURL   *string `json:"node_url"`
	}
	if !a.decodeSpeedBody(w, r, &req) {
		return
	}
	settings, err := a.speed.UpdateSettings(r.Context(), req.DirectURL, req.NodeURL)
	if err != nil {
		a.writeSpeedError(w, r, err)
		return
	}
	JSONSuccess(w, map[string]any{"settings": settings})
}

func (a *API) decodeSpeedBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil || decoder.Decode(new(any)) != io.EOF {
		a.writeSpeedError(w, r, speedtest.ErrInvalidRequest)
		return false
	}
	return true
}

func (a *API) writeSpeedError(w http.ResponseWriter, r *http.Request, err error) {
	var confirmation *speedtest.ConfirmationError
	var busy *speedtest.BusyError
	var memory *speedtest.MemoryError
	var unavailable *speedtest.UnavailableError
	switch {
	case errors.As(err, &unavailable):
		JSONErrorCode(w, http.StatusConflict, unavailable.Error(), a.t(r, "configlayer.speedtest."+unavailable.Error()))
	case errors.Is(err, speedtest.ErrUnknownRef):
		JSONErrorCode(w, http.StatusNotFound, "unknown_ref", a.t(r, "error.not_found"))
	case errors.Is(err, speedtest.ErrUnknownGroup):
		JSONErrorCode(w, http.StatusNotFound, "unknown_group", a.t(r, "configlayer.routing.group_not_found"))
	case errors.As(err, &confirmation):
		JSONErrorCodeParamsData(w, http.StatusConflict, "confirmation_required", a.t(r, "configlayer.speedtest.confirmation_required"), nil, confirmation.Profile)
	case errors.As(err, &busy):
		JSONErrorCodeParamsData(w, http.StatusConflict, "heavy_busy", a.t(r, "configlayer.routing.ping_heavy_busy"), map[string]string{"operation": busy.Operation.Kind}, busy.Operation)
	case errors.As(err, &memory):
		JSONErrorCodeParams(w, http.StatusConflict, "low_memory", a.t(r, "configlayer.speedtest.low_memory"), map[string]string{
			"need_mb": strconv.FormatUint(memory.NeedMiB, 10), "free_mb": strconv.FormatUint(memory.FreeMiB, 10),
		})
	case errors.Is(err, speedtest.ErrKernelBusy):
		JSONErrorCode(w, http.StatusConflict, "kernel_op_in_progress", a.t(r, "kernel.op_in_progress"))
	case errors.Is(err, speedtest.ErrInvalidRequest):
		JSONErrorCode(w, http.StatusBadRequest, "invalid_request", a.t(r, "configlayer.invalid_request"))
	case errors.Is(err, speedtest.ErrInvalidURL), errors.Is(err, speedtest.ErrURLRequired):
		JSONErrorCode(w, http.StatusBadRequest, err.Error(), a.t(r, "configlayer.speedtest."+err.Error()))
	case errors.Is(err, speedtest.ErrUnverified), errors.Is(err, speedtest.ErrBatchMismatch), errors.Is(err, speedtest.ErrStopped):
		JSONErrorCode(w, http.StatusConflict, err.Error(), a.t(r, "configlayer.speedtest."+err.Error()))
	default:
		JSONErrorCode(w, http.StatusInternalServerError, "speedtest_failed", a.t(r, "error.internal"))
	}
}
