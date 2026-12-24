package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// Резервные копии бинарника перед обновлением: xcp.bak.<unix>[.<версия>].
// Версия в имени появилась позже, у старых копий её нет. Build metadata (+g<sha>)
// отбрасывается: PathValidator не пропускает «+».
var backupNameRe = regexp.MustCompile(`^xcp\.bak\.([0-9]+)(?:\.([0-9A-Za-z.-]+))?$`)

// UpdateBackup — одна резервная копия для отката.
type UpdateBackup struct {
	Name      string `json:"name"`
	Version   string `json:"version,omitempty"`
	CreatedAt int64  `json:"created_at"`
	Size      int64  `json:"size"`
}

func backupFileName(now time.Time, version string) string {
	version, _, _ = strings.Cut(strings.TrimPrefix(version, "v"), "+")
	name := fmt.Sprintf("xcp.bak.%d", now.Unix())
	if version != "" && backupNameRe.MatchString(name+"."+version) {
		name += "." + version
	}
	return name
}

// listBackups возвращает копии от новых к старым.
func listBackups(dir string) ([]UpdateBackup, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []UpdateBackup{}, nil
		}
		return nil, err
	}
	backups := []UpdateBackup{}
	for _, e := range entries {
		m := backupNameRe.FindStringSubmatch(e.Name())
		if m == nil || !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		created, _ := strconv.ParseInt(m[1], 10, 64)
		backups = append(backups, UpdateBackup{
			Name:      e.Name(),
			Version:   m[2],
			CreatedAt: created,
			Size:      info.Size(),
		})
	}
	sort.Slice(backups, func(i, j int) bool { return backups[i].CreatedAt > backups[j].CreatedAt })
	return backups, nil
}

// resolveBackup возвращает путь к копии name в dir, пустое name — самая новая.
func resolveBackup(dir, name string) (string, error) {
	if name == "" {
		backups, err := listBackups(dir)
		if err != nil {
			return "", err
		}
		if len(backups) == 0 {
			return "", os.ErrNotExist
		}
		name = backups[0].Name
	}
	if !backupNameRe.MatchString(name) {
		return "", fmt.Errorf("invalid backup name")
	}
	path, err := utils.NewPathValidator([]string{dir}).Validate(filepath.Join(dir, name))
	if err != nil {
		return "", err
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", os.ErrNotExist
	}
	return path, nil
}

// UpdateBackups — GET/DELETE /api/update/backups: список и удаление резервных
// копий панели для отката.
func (a *API) UpdateBackups(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		backups, err := listBackups(filepath.Join(a.cfg.DataDir, "backup"))
		if err != nil {
			JSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		JSONSuccess(w, backups)
	case http.MethodDelete:
		a.UpdateBackupDelete(w, r)
	default:
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
	}
}

func parseBackupDeleteName(r *http.Request) (string, error) {
	q := r.URL.Query()
	if name := strings.TrimSpace(q.Get("name")); name != "" {
		return name, nil
	}
	if name := strings.TrimSpace(q.Get("backup")); name != "" {
		return name, nil
	}
	if r.Body == nil || r.ContentLength == 0 {
		return "", nil
	}
	var req struct {
		Name   string `json:"name"`
		Backup string `json:"backup"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if name := strings.TrimSpace(req.Name); name != "" {
		return name, nil
	}
	return strings.TrimSpace(req.Backup), nil
}

// UpdateBackupDelete — DELETE /api/update/backups: удаление указанной резервной
// копии под PathValidator и Lstat (пустое имя запрещено — новейшая копия по
// умолчанию не удаляется).
func (a *API) UpdateBackupDelete(w http.ResponseWriter, r *http.Request) {
	name, err := parseBackupDeleteName(r)
	if err != nil || name == "" {
		JSONErrorCode(w, http.StatusBadRequest, "invalid_request_body", a.t(r, "error.invalid_request"))
		return
	}

	updateStateMu.RLock()
	busy := updateState.Status != "idle" && updateState.Status != "failed" && updateState.Status != "done"
	updateStateMu.RUnlock()
	if busy {
		JSONErrorCode(w, http.StatusConflict, "update_in_progress", a.t(r, "update.in_progress"))
		return
	}

	if !backupNameRe.MatchString(name) {
		JSONErrorCode(w, http.StatusBadRequest, "update_backup_invalid", a.t(r, "update.backup_invalid"))
		return
	}

	backupDir := filepath.Join(a.cfg.DataDir, "backup")
	path, err := utils.NewPathValidator([]string{backupDir}).Validate(filepath.Join(backupDir, name))
	if err != nil {
		JSONErrorCode(w, http.StatusBadRequest, "update_backup_invalid", a.t(r, "update.backup_invalid"))
		return
	}

	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			JSONErrorCode(w, http.StatusNotFound, "update_no_backup", a.t(r, "update.no_backup"))
			return
		}
		JSONErrorCodeDetail(w, http.StatusInternalServerError, "update_backup_delete_failed", a.t(r, "update.backup_delete_failed"), err.Error())
		return
	}
	if !info.Mode().IsRegular() {
		JSONErrorCode(w, http.StatusBadRequest, "update_backup_invalid", a.t(r, "update.backup_invalid"))
		return
	}

	if err := os.Remove(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			JSONErrorCode(w, http.StatusNotFound, "update_no_backup", a.t(r, "update.no_backup"))
			return
		}
		JSONErrorCodeDetail(w, http.StatusInternalServerError, "update_backup_delete_failed", a.t(r, "update.backup_delete_failed"), err.Error())
		return
	}

	JSONSuccess(w, map[string]string{"deleted": name})
}
