package handlers

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/shisui1511/xkeen-control-panel/internal/services"
)

const maxXKeenFlagsBodyBytes = 4 << 10 // 4 KiB

func (a *API) SetXKeenFlagsService(svc *services.XKeenFlagsService) {
	a.xkeenFlagsSvc = svc
}

type xkeenFlagToggleRequest struct {
	Flag    string `json:"flag"`
	Enabled *bool  `json:"enabled,omitempty"`
	Action  string `json:"action,omitempty"`
}

// XKeenFlags обрабатывает GET и POST /api/xkeen/flags.
// GET читает текущее состояние 5 прикладных флагов без удержания LifecycleLock.
// POST выполняет переключение строго по белому списку под tryLifecycleLock
// (409 kernel_op_in_progress при занятом замке, 400 invalid_flag на любой
// неизвестный флаг или действие без запуска внешнего процесса).
func (a *API) XKeenFlags(w http.ResponseWriter, r *http.Request) {
	if a.xkeenFlagsSvc == nil {
		JSONError(w, http.StatusServiceUnavailable, "xkeen flags service unavailable")
		return
	}

	switch r.Method {
	case http.MethodGet:
		status := a.xkeenFlagsSvc.Status(r.Context())
		JSONSuccess(w, status)

	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, maxXKeenFlagsBodyBytes)
		var req xkeenFlagToggleRequest
		dec := json.NewDecoder(r.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(&req); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				JSONErrorCode(w, http.StatusRequestEntityTooLarge, "request_too_large", "request body too large")
				return
			}
			JSONErrorCode(w, http.StatusBadRequest, "invalid_request", "invalid request body")
			return
		}
		if err := dec.Decode(&struct{}{}); err != io.EOF {
			JSONErrorCode(w, http.StatusBadRequest, "invalid_request", "unexpected trailing data in request body")
			return
		}

		// Валидация белого списка до захвата LifecycleLock и без запуска процессов.
		if err := services.ValidateXKeenFlagRequest(req.Flag, req.Action, req.Enabled); err != nil {
			if errors.Is(err, services.ErrInvalidXKeenFlag) {
				JSONErrorCode(w, http.StatusBadRequest, "invalid_flag", err.Error())
				return
			}
			JSONErrorCode(w, http.StatusBadRequest, "invalid_request", err.Error())
			return
		}

		if !a.tryLifecycleLock(w, r) {
			return
		}
		defer a.lifecycleMu.Unlock()

		res, err := a.xkeenFlagsSvc.Toggle(r.Context(), req.Flag, req.Action, req.Enabled)
		if err != nil {
			switch {
			case errors.Is(err, services.ErrInvalidXKeenFlag):
				JSONErrorCode(w, http.StatusBadRequest, "invalid_flag", err.Error())
			case errors.Is(err, services.ErrXKeenNotInstalled):
				JSONErrorCode(w, http.StatusNotFound, "xkeen_not_installed", a.t(r, "error.xkeen_not_installed"))
			default:
				detail := err.Error()
				var cmdErr *services.XKeenFlagCommandError
				if errors.As(err, &cmdErr) && cmdErr.Detail != "" {
					detail = cmdErr.Detail
				}
				JSONErrorCodeDetail(w, http.StatusInternalServerError, "xkeen_flag_failed", "failed to apply xkeen flag", detail)
			}
			return
		}

		a.ClearCapabilitiesCache()
		if !res.NoOp && req.Action != "status" {
			if a.xkeenSvc != nil {
				a.xkeenSvc.NotifyLifecycle()
			}
			a.layerRequestCheck()
		}
		JSONSuccess(w, res)

	default:
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
	}
}
