package speedtest

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const (
	journalLimit  = 50
	stateLimit    = 256 << 10
	stateFilename = "speedtest-state.json"
)

var errState = errors.New("speedtest_recovery_error")

type diskState struct {
	Version  int      `json:"version"`
	Settings Settings `json:"settings"`
	Batch    *Batch   `json:"batch,omitempty"`
	Results  []Result `json:"results"`
	// Отпечаток активного замера сохраняется отдельно от редактируемых настроек.
	Running *Result `json:"running,omitempty"`
}

func statePath(dataDir string, create bool) (string, error) {
	if dataDir == "" {
		return "", errState
	}
	validator := utils.NewPathValidator([]string{dataDir})
	root, err := validator.Validate(dataDir)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, "speedtest")
	if create {
		if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 {
		return "", errState
	}
	path := filepath.Join(dir, stateFilename)
	allowed, err := validator.ValidateUnder(path, dir)
	if err != nil || allowed != path {
		return "", errState
	}
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
			return "", errState
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	return path, nil
}

func loadState(dir string) (diskState, error) {
	path, err := statePath(dir, false)
	if errors.Is(err, os.ErrNotExist) {
		return diskState{Version: 1}, nil
	}
	if err != nil {
		return diskState{}, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return diskState{Version: 1}, nil
	}
	if err != nil {
		return diskState{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, stateLimit+1))
	var state diskState
	if err != nil || len(data) > stateLimit || json.Unmarshal(data, &state) != nil || state.Version != 1 || len(state.Results) > journalLimit {
		return diskState{}, errState
	}
	if state.Settings.DirectURL != "" {
		if _, err := parsePublicURL(state.Settings.DirectURL); err != nil {
			return diskState{}, errState
		}
	}
	if state.Settings.NodeURL != "" {
		if _, err := parsePublicURL(state.Settings.NodeURL); err != nil {
			return diskState{}, errState
		}
	}
	if state.Batch != nil && state.Batch.State == "running" {
		if state.Running == nil || state.Batch.ID == "" {
			return diskState{}, errState
		}
		now := time.Now()
		result := *state.Running
		result.Status, result.Reason, result.Mbps, result.At = "interrupted", "panel_restarted", nil, now
		if result.QuotaAccounting == QuotaExcluded {
			result.QuotaAccounting = Unverified
		}
		state.Batch.State, state.Batch.CurrentRef, state.Batch.CurrentMbps, state.Batch.FinishedAt = "interrupted", "", nil, &now
		for i := range state.Batch.Rows {
			row := &state.Batch.Rows[i]
			switch row.Status {
			case "pending", "running", "":
				if row.ExpectedBytes == 0 && row.Reason != "" && row.Ref != Direct {
					row.Status = "skipped"
				} else {
					row.Status, row.Reason = "interrupted", "panel_restarted"
					if row.QuotaAccounting == QuotaExcluded {
						row.QuotaAccounting = Unverified
					}
				}
			}
		}
		if result.Ref != "" {
			state.Results = appendResult(state.Results, result)
		}
	}
	state.Running = nil
	return state, nil
}

func saveState(dir string, state diskState) error {
	path, err := statePath(dir, true)
	if err != nil {
		return err
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	if len(data) > stateLimit {
		return errState
	}
	// Атомарное переименование без fsync переживает перезапуск процесса и
	// не останавливает замеры в ожидании фиксации журнала флешки.
	return utils.AtomicWriteFileNoSync(path, data, 0o600)
}

func appendResult(results []Result, result Result) []Result {
	out := append([]Result{result}, results...)
	return out[:min(len(out), journalLimit)]
}

func (s *Service) stateLocked() diskState {
	state := diskState{Version: 1, Settings: s.settings, Results: slices.Clone(s.results)}
	if s.active != nil {
		job := s.active
		batch := cloneBatch(job.batch)
		state.Batch = &batch
		switch {
		case job.partial != nil:
			result := *job.partial
			result.Status = "running"
			state.Running = &result
		case job.batch.Scope == Direct:
			result := directResult(job.url, job.class)
			result.Bytes, result.Status = batch.ActualBytes, "running"
			state.Running = &result
		default:
			result := Result{Ref: batch.CurrentRef, Status: "running"}
			state.Running = &result
		}
	} else if s.last != nil {
		batch := cloneBatch(*s.last)
		state.Batch = &batch
	}
	return state
}

func (s *Service) persist() {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.mu.Lock()
	seq := s.dirtySeq
	state := s.stateLocked()
	s.mu.Unlock()
	err := saveState(s.d.DataDir, state)
	s.mu.Lock()
	s.recoveryError = err != nil
	if err == nil && seq > s.savedSeq {
		s.savedSeq = seq
	}
	s.mu.Unlock()
}
