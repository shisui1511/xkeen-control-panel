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

const maxBackupNameLen = 96

func isValidBackupName(name string) bool {
	return len(name) > 0 && len(name) <= maxBackupNameLen && !strings.Contains(name, "..") && backupNameRe.MatchString(name)
}

func backupFileName(now time.Time, version string) string {
	version, _, _ = strings.Cut(strings.TrimPrefix(version, "v"), "+")
	name := fmt.Sprintf("xcp.bak.%d", now.Unix())
	if version != "" && isValidBackupName(name+"."+version) {
		name += "." + version
	}
	return name
}

// lookupBackupEntry ищет запись с именем want среди элементов каталога dir и
// возвращает имя из os.ReadDir (разрывая пользовательский taint) и признак
// обычного файла (без следования симлинкам).
func lookupBackupEntry(dir, want string) (entryName string, isRegular bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false, err
	}
	for _, e := range entries {
		if e.Name() == want {
			return e.Name(), e.Type().IsRegular(), nil
		}
	}
	return "", false, os.ErrNotExist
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
	var cleanName string
	if name == "" {
		backups, err := listBackups(dir)
		if err != nil {
			return "", err
		}
		if len(backups) == 0 {
			return "", os.ErrNotExist
		}
		cleanName = backups[0].Name
	} else {
		if !isValidBackupName(name) {
			return "", fmt.Errorf("invalid backup name")
		}
		matched, isRegular, err := lookupBackupEntry(dir, name)
		if err != nil {
			return "", err
		}
		if !isRegular {
			return "", os.ErrNotExist
		}
		cleanName = matched
	}
	path, err := utils.NewPathValidator([]string{dir}).Validate(filepath.Join(dir, cleanName))
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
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

func isUpdateStateBusy() bool {
	updateStateMu.RLock()
	defer updateStateMu.RUnlock()
	return updateState.Status != "idle" && updateState.Status != "failed" && updateState.Status != "done"
}

func classifyBackupFSError(err error) (status int, code, key, detail string) {
	if errors.Is(err, os.ErrNotExist) {
		return http.StatusNotFound, "update_no_backup", "update.no_backup", ""
	}
	return http.StatusInternalServerError, "update_backup_delete_failed", "update.backup_delete_failed", err.Error()
}

func removeValidatedBackup(backupDir, name string) (deleted string, status int, code, key, detail string) {
	if !isValidBackupName(name) {
		return "", http.StatusBadRequest, "update_backup_invalid", "update.backup_invalid", ""
	}
	cleanName, isRegular, err := lookupBackupEntry(backupDir, name)
	if err != nil {
		status, code, key, detail = classifyBackupFSError(err)
		return "", status, code, key, detail
	}
	if !isRegular {
		return "", http.StatusBadRequest, "update_backup_invalid", "update.backup_invalid", ""
	}

	path, err := utils.NewPathValidator([]string{backupDir}).Validate(filepath.Join(backupDir, cleanName))
	if err != nil {
		return "", http.StatusBadRequest, "update_backup_invalid", "update.backup_invalid", ""
	}
	info, err := os.Lstat(path)
	if err != nil {
		status, code, key, detail = classifyBackupFSError(err)
		return "", status, code, key, detail
	}
	if !info.Mode().IsRegular() {
		return "", http.StatusBadRequest, "update_backup_invalid", "update.backup_invalid", ""
	}
	if err := os.Remove(path); err != nil {
		status, code, key, detail = classifyBackupFSError(err)
		return "", status, code, key, detail
	}
	return cleanName, 0, "", "", ""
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
	if isUpdateStateBusy() {
		JSONErrorCode(w, http.StatusConflict, "update_in_progress", a.t(r, "update.in_progress"))
		return
	}

	backupDir := filepath.Join(a.cfg.DataDir, "backup")
	deleted, status, code, key, detail := removeValidatedBackup(backupDir, name)
	if status != 0 {
		if detail != "" {
			JSONErrorCodeDetail(w, status, code, a.t(r, key), detail)
		} else {
			JSONErrorCode(w, status, code, a.t(r, key))
		}
		return
	}

	JSONSuccess(w, map[string]string{"deleted": deleted})
}
