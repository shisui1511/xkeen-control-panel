package handlers

import (
	"bytes"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/shisui1511/xkeen-control-panel/internal/config"
)

const maxSettingsBodyBytes = 8 << 10 // 8 КиБ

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

// SettingsHandler handles GET and POST /api/settings.
func (a *API) SettingsHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.SettingsGet(w, r)
	case http.MethodPost:
		a.settingsUpdate(w, r)
	default:
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
	}
}

func (a *API) SettingsGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	JSONSuccess(w, a.settingsSnapshot())
}

func (a *API) settingsUpdate(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxSettingsBodyBytes)
	var raw map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		JSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if raw == nil {
		JSONError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	layoutRaw, hasLayout := raw["dashboard_layout"]
	var nextLayout *config.DashboardLayout
	if hasLayout {
		trimmed := bytes.TrimSpace(layoutRaw)
		if !bytes.Equal(trimmed, []byte("null")) {
			var parsed config.DashboardLayout
			if err := json.Unmarshal(trimmed, &parsed); err != nil {
				JSONErrorCode(w, http.StatusBadRequest, "invalid_dashboard_layout", "invalid dashboard_layout: "+err.Error())
				return
			}
			if err := config.ValidateDashboardLayout(&parsed); err != nil {
				if errors.Is(err, config.ErrDashboardCriticalWidget) {
					JSONErrorCode(w, http.StatusBadRequest, "dashboard_critical_widget", err.Error())
					return
				}
				JSONErrorCode(w, http.StatusBadRequest, "invalid_dashboard_layout", err.Error())
				return
			}
			nextLayout = config.CloneDashboardLayout(&parsed)
		}
	}

	var configPath string
	if hasLayout {
		// Lock/Unlock оборачивают только запись полей; config.Save ниже
		// берёт свой RLock, поэтому должен выполняться строго после Unlock.
		a.cfg.Lock()
		a.cfg.DashboardLayout = nextLayout
		configPath = a.cfg.ConfigPath
		a.cfg.Unlock()

		if configPath != "" {
			if err := config.Save(configPath, a.cfg); err != nil {
				log.Printf("settings: failed to save config: %v", err)
				JSONError(w, http.StatusInternalServerError, "failed to save config")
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

	r.Body = http.MaxBytesReader(w, r.Body, maxSettingsBodyBytes)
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
			log.Printf("settings: failed to save config: %v", err)
			JSONError(w, http.StatusInternalServerError, "failed to save config")
			return
		}
	}

	a.cfg.RLock()
	devMode := a.cfg.DevMode
	a.cfg.RUnlock()
	JSONSuccess(w, map[string]bool{"dev_mode": devMode})
}
