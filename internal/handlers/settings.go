package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/shisui1511/xkeen-control-panel/internal/config"
)

type SettingsResponse struct {
	Port            int                     `json:"port"`
	HTTPS           config.HTTPSConfig      `json:"https"`
	DevMode         bool                    `json:"dev_mode"`
	DashboardLayout *config.DashboardLayout `json:"dashboard_layout,omitempty"`
}

func (a *API) settingsSnapshot() SettingsResponse {
	a.cfg.RLock()
	resp := SettingsResponse{
		Port:            a.cfg.Port,
		HTTPS:           a.cfg.HTTPS,
		DevMode:         a.cfg.DevMode,
		DashboardLayout: config.CloneDashboardLayout(a.cfg.DashboardLayout),
	}
	a.cfg.RUnlock()
	return resp
}

// SettingsHandler обрабатывает GET и POST /api/settings.
func (a *API) SettingsHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		JSONSuccess(w, a.settingsSnapshot())
		return
	case http.MethodPost:
		a.settingsPost(w, r)
		return
	default:
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
	}
}

func decodeDashboardLayoutUpdate(r *http.Request) (*config.DashboardLayout, bool, error) {
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		return nil, false, err
	}
	field, present := raw["dashboard_layout"]
	if !present {
		return nil, false, nil
	}
	if bytes.Equal(bytes.TrimSpace(field), []byte("null")) {
		return nil, true, nil
	}
	var layout config.DashboardLayout
	if err := json.Unmarshal(field, &layout); err != nil {
		return nil, true, err
	}
	return &layout, true, nil
}

func (a *API) settingsPost(w http.ResponseWriter, r *http.Request) {
	layout, hasLayout, err := decodeDashboardLayoutUpdate(r)
	if err != nil {
		JSONErrorCode(w, http.StatusBadRequest, "invalid_dashboard_layout", err.Error())
		return
	}

	if hasLayout {
		if err := config.ValidateDashboardLayout(layout); err != nil {
			if errors.Is(err, config.ErrDashboardCriticalWidget) {
				JSONErrorCode(w, http.StatusBadRequest, "dashboard_critical_widget", err.Error())
				return
			}
			JSONErrorCode(w, http.StatusBadRequest, "invalid_dashboard_layout", err.Error())
			return
		}

		// Lock/Unlock оборачивают только запись поля (134-REVIEW CR-01); config.Save
		// ниже берёт свой RLock для маршалинга, поэтому обязан вызываться строго после Unlock.
		a.cfg.Lock()
		a.cfg.DashboardLayout = config.CloneDashboardLayout(layout)
		configPath := a.cfg.ConfigPath
		a.cfg.Unlock()

		if configPath != "" {
			if err := config.Save(configPath, a.cfg); err != nil {
				JSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
				return
			}
		}
	}

	JSONSuccess(w, a.settingsSnapshot())
}

func (a *API) SettingsDevMode(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		JSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	// Lock/Unlock bracket only the field write (134-REVIEW CR-01); config.Save
	// below takes its own RLock for the marshal, so it must run unlocked here.
	a.cfg.Lock()
	a.cfg.DevMode = req.Enabled
	a.cfg.Unlock()

	if a.cfg.ConfigPath != "" {
		if err := config.Save(a.cfg.ConfigPath, a.cfg); err != nil {
			JSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
			return
		}
	}

	a.cfg.RLock()
	devMode := a.cfg.DevMode
	a.cfg.RUnlock()
	JSONSuccess(w, map[string]bool{"dev_mode": devMode})
}
