package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

const maxConfigBytes = 1 * 1024 * 1024 // 1 MB

var configPathRegex = regexp.MustCompile(`^[a-zA-Z0-9_\-\.\/]+$`)

type ConfigFileInfo struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	// Поля ниже заполняются только при scope=files и подключённом слое (D-03, D-05).
	// Owner — panel, xkeen или user.
	Owner string `json:"owner,omitempty"`
	// TakeKernel и TakeSections — ядро и секции, которые панель может взять из файла.
	TakeKernel   string   `json:"take_kernel,omitempty"`
	TakeSections []string `json:"take_sections,omitempty"`
	// StoplistWord — слово стоп-списка XKeen, с которым совпало имя файла.
	StoplistWord string `json:"stoplist_word,omitempty"`
	// Restricted — имя не латиницей в корне каталога Xray: файл можно прочитать,
	// удалить и переименовать, но не сохранить.
	Restricted bool `json:"restricted,omitempty"`
}

// filesScope — значение параметра scope запроса списка для вкладки «Файлы».
const filesScope = "files"

// filesScopeRoots — каталоги, которые видит вкладка «Файлы» (D-04): данные
// панели, логи и бинарники в неё не попадают. Корни AllowedRoots остальных
// вызывающих не меняются.
var filesScopeRoots = []string{"/opt/etc/xray", "/opt/etc/mihomo", "/opt/etc/xkeen"}

// inFilesScope сообщает, что каталог dir (уже прошедший PathValidator) — один из
// корней вкладки «Файлы» или лежит под ним. Корень сравнивается в исходном и в
// развёрнутом по симлинкам виде: PathValidator возвращает развёрнутый путь.
func inFilesScope(dir string) bool {
	dir = filepath.Clean(dir)
	for _, root := range filesScopeRoots {
		bases := []string{filepath.Clean(root)}
		if resolved, err := filepath.EvalSymlinks(root); err == nil {
			bases = append(bases, filepath.Clean(resolved))
		}
		for _, base := range bases {
			if dir == base || strings.HasPrefix(dir, base+string(filepath.Separator)) {
				return true
			}
		}
	}
	return false
}

func (a *API) ConfigList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	dir := r.URL.Query().Get("dir")
	if dir == "" {
		dir = a.cfg.XRayConfigDir
	}
	scoped := r.URL.Query().Get("scope") == filesScope

	cleanDir, err := a.pathVal.Validate(dir)
	if err != nil {
		a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
		return
	}
	if a.rejectProtectedPath(w, r, dir, cleanDir) {
		return
	}
	// Вкладка «Файлы» видит только три каталога (D-04): данные панели, логи и
	// бинарники сервер не отдаёт ей и по прямому запросу.
	if scoped && !inFilesScope(cleanDir) {
		a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
		return
	}

	files, err := a.configSvc.List(cleanDir)
	if err != nil {
		a.errorResponse(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Владелец файлов — только для вкладки «Файлы» и только при подключённом слое.
	var owners *configlayer.FileOwnerIndex
	if scoped && a.configLayer != nil {
		owners = a.configLayer.FileOwnerIndex()
	}
	// Файлы с именем не латиницей в корне каталога Xray (XKeen их может не
	// загрузить) видны только вкладке «Файлы» и только через узкую проверку имени.
	xrayRoot := scoped && (cleanDir == a.xrayRootDir() || cleanDir == filepath.Clean(a.cfg.XRayConfigDir))
	describe := func(info *ConfigFileInfo) {
		if !scoped {
			return
		}
		if xrayRoot {
			if word, ok := utils.XKeenStoplistMatch(info.Name); ok {
				info.StoplistWord = word
			}
		}
		if owners == nil {
			return
		}
		o := owners.FileOwner(info.Path)
		info.Owner, info.TakeKernel, info.TakeSections = o.Owner, o.TakeKernel, o.TakeSections
	}

	res := make([]ConfigFileInfo, 0, len(files))
	restricted := func(f string) {
		if !xrayRoot || filepath.Dir(f) != cleanDir {
			return
		}
		safe, err := a.xrayNames.ValidateRootName(filepath.Base(f))
		if err != nil {
			return
		}
		// codeql[go/path-injection] - safe validated via RootNameValidator.ValidateRootName:
		// a single name without separators, "..", NUL or backslash, in the fixed Xray root.
		info, statErr := os.Stat(safe)
		var size int64
		if statErr == nil {
			size = info.Size()
		}
		item := ConfigFileInfo{Name: filepath.Base(f), Path: f, Size: size, Restricted: true}
		describe(&item)
		res = append(res, item)
	}

	for _, f := range files {
		cleanF, err := a.pathVal.Validate(f)
		if err != nil {
			restricted(f)
			continue
		}
		// Ссылка из видимого каталога в архив прежних данных или защищённый DataDir не показывается.
		if a.isProtectedConfigPath(f) || a.isProtectedConfigPath(cleanF) {
			continue
		}
		// Explicit inline validation for CodeQL path sanitization
		var pathAllowed bool
		for _, root := range a.cfg.AllowedRoots {
			cleanRoot := filepath.Clean(root)
			if cleanF == cleanRoot || strings.HasPrefix(cleanF, cleanRoot+string(filepath.Separator)) {
				pathAllowed = true
				break
			}
		}
		if !pathAllowed {
			continue
		}
		// Strict validation against path traversal and characters to satisfy static analyzers (CWE-22)
		if strings.Contains(cleanF, "..") {
			continue
		}
		if !configPathRegex.MatchString(cleanF) {
			restricted(f)
			continue
		}
		// codeql[go/path-injection] - cleanF validated via PathValidator.Validate + strings.HasPrefix check above.
		info, statErr := os.Stat(cleanF)
		var size int64
		if statErr == nil {
			size = info.Size()
		}
		// Use original glob path (f) for Name/Path so symlinks are shown by their
		// link name (e.g. config.yaml), not the resolved target (e.g. profiles/default.yaml).
		// cleanF is used only for the security check and os.Stat above.
		item := ConfigFileInfo{
			Name: filepath.Base(f),
			Path: f,
			Size: size,
		}
		describe(&item)
		res = append(res, item)
	}

	a.jsonResponse(w, res)
}

func (a *API) ConfigRead(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	path := r.URL.Query().Get("path")

	read := a.configSvc.Read
	cleanPath, err := a.pathVal.Validate(path)
	if err != nil {
		// Имя не латиницей в корне каталога Xray — только через узкую проверку имени.
		name, ok := a.xrayRootName(path)
		if !ok {
			a.errorResponse(w, err.Error(), http.StatusForbidden)
			return
		}
		safe, nameErr := a.xrayNames.ValidateRootName(name)
		if nameErr != nil {
			a.errorResponse(w, err.Error(), http.StatusForbidden)
			return
		}
		cleanPath, read = safe, a.configSvc.ReadValidated
	}
	if a.rejectProtectedPath(w, r, path, cleanPath) {
		return
	}

	data, err := read(cleanPath)
	if err != nil {
		if os.IsNotExist(err) {
			a.errorResponse(w, a.t(r, "config.file_not_found"), http.StatusNotFound)
			return
		}
		a.errorResponse(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ext := strings.ToLower(filepath.Ext(cleanPath))
	switch ext {
	case ".json":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
	case ".yaml", ".yml":
		w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	w.Write(data)
}

// isActiveMihomoConfig сообщает, что path — это config.yaml/config.yml Mihomo.
// PathValidator разрешает симлинки, а в режиме профилей config.yaml — симлинк
// на profiles/<name>.yaml, поэтому пути сравниваются как файлы, а не строки.
func (a *API) isActiveMihomoConfig(path string) bool {
	target, err := os.Stat(path)
	for _, name := range []string{"config.yaml", "config.yml"} {
		candidate := filepath.Clean(filepath.Join(a.cfg.MihomoConfigDir, name))
		if path == candidate {
			return true
		}
		if err != nil {
			continue
		}
		if info, statErr := os.Stat(candidate); statErr == nil && os.SameFile(target, info) {
			return true
		}
	}
	return false
}

// isMihomoProfilePath сообщает, что path — файл *.yaml/*.yml внутри profiles/
// корня Mihomo. Корень сравнивается и в исходном, и в развёрнутом по симлинкам виде:
// PathValidator возвращает уже развёрнутый путь.
func (a *API) isMihomoProfilePath(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".yaml" && ext != ".yml" {
		return false
	}
	root := filepath.Clean(a.cfg.MihomoConfigDir)
	bases := []string{root}
	if resolved, err := filepath.EvalSymlinks(root); err == nil && resolved != root {
		bases = append(bases, resolved)
	}
	for _, base := range bases {
		rel, err := filepath.Rel(base, filepath.Clean(path))
		if err != nil {
			continue
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) >= 2 && parts[0] == "profiles" && parts[1] != ".." {
			return true
		}
	}
	return false
}

// lockMihomoFiles берёт общий замок записи файлов Mihomo и возвращает функцию снятия.
// При создании и копировании профиля второй замок берут сами методы сервиса.
func (a *API) lockMihomoFiles() func() {
	return a.mihomoProfileSvc.LockFiles()
}

// lockProfileWrite берёт общий замок файлов Mihomo, затем замок сервиса профилей.
// ConfigSave пишет файл напрямую, а методы сервиса профилей сами берут второй замок.
func (a *API) lockProfileWrite() func() {
	unlockFiles := a.lockMihomoFiles()
	a.mihomoProfileSvc.LockWrite()
	return func() {
		a.mihomoProfileSvc.UnlockWrite()
		unlockFiles()
	}
}

func (a *API) ConfigSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	path := r.URL.Query().Get("path")
	cleanPath, err := a.pathVal.Validate(path)
	if err != nil {
		a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
		return
	}
	if a.rejectProtectedPath(w, r, path, cleanPath) {
		return
	}
	// Файл панели под управлением слоя: отказ до чтения тела и до замков.
	if a.rejectManagedPath(w, r, cleanPath) {
		return
	}

	// Файл профиля (в том числе активный, config.yaml → profiles/x.yaml) пишется под
	// замком записи профиля; обычный config.yaml — под замком Mihomo. Замки не
	// накладываются: активный профиль берёт только lockProfileWrite.
	// Проверка ядром файла профиля идёт до записи и без замков (mihomo -t держит до
	// 45 с, а под замком встали бы список профилей, «Сделать активным» и подписки):
	// замок записи берётся только вокруг самой записи на диск.
	profilePath := a.isMihomoProfilePath(cleanPath)
	if !profilePath && a.isActiveMihomoConfig(cleanPath) {
		defer a.lockMihomoFiles()()
	}

	// T032: extension whitelist — only .json, .yaml, .yml allowed
	ext := filepath.Ext(cleanPath)
	if ext != ".json" && ext != ".yaml" && ext != ".yml" {
		a.errorResponse(w, "only .json, .yaml, .yml files are allowed", http.StatusForbidden)
		return
	}

	r.Body = http.MaxBytesReader(nil, r.Body, maxConfigBytes)
	data, err := io.ReadAll(r.Body)
	defer r.Body.Close()
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) || err.Error() == "http: request body too large" {
			a.errorResponse(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		a.errorResponse(w, a.t(r, "config.write_error"), http.StatusInternalServerError)
		return
	}

	if profilePath {
		if msg := a.validateConfigContent(r, cleanPath, data); msg != "" {
			a.errorResponse(w, msg, http.StatusUnprocessableEntity)
			return
		}
		defer a.lockProfileWrite()()
	}

	var backupData []byte
	var backupExists bool
	fileExisted := false
	if _, statErr := os.Stat(cleanPath); statErr == nil {
		fileExisted = true
		if d, readErr := os.ReadFile(cleanPath); readErr == nil {
			backupData = d
			backupExists = true
		}
	}

	// Стоп-список XKeen проверяется только для нового файла: сохранение уже
	// существующего на том же месте не блокируется.
	if !fileExisted {
		if word, blocked := a.xkeenStoplistBlock(r, cleanPath); blocked {
			a.stoplistConflict(w, r, cleanPath, word)
			return
		}
	}

	err = a.configSvc.Save(cleanPath, data)
	if err != nil {
		a.errorResponse(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if !profilePath {
		if errStr := a.validateConfigAndRollback(r, cleanPath, data, backupExists, backupData); errStr != "" {
			a.errorResponse(w, errStr, http.StatusUnprocessableEntity)
			return
		}
	}

	a.notifyActiveMihomoConfigSaved(cleanPath)

	kernelType := detectKernelFromPath(cleanPath)
	filename := filepath.Base(cleanPath)
	var kVer string
	if a.kernelSvc != nil {
		if k := a.kernelSvc.Get(kernelType); k != nil {
			kVer = k.CurrentVersion
		}
	}
	preflightRes := services.ValidateConfigContent(kernelType, filename, string(data), kVer)

	JSONSuccess(w, map[string]interface{}{
		"warnings": mapIssues(preflightRes.Warnings),
	})
}

func (a *API) ConfigBackups(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	path := r.URL.Query().Get("path")
	cleanPath, err := a.pathVal.Validate(path)
	if err != nil {
		a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
		return
	}
	if a.rejectProtectedPath(w, r, path, cleanPath) {
		return
	}

	backups, err := a.configSvc.ListBackups(cleanPath)
	if err != nil {
		a.errorResponse(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if backups == nil {
		backups = []string{}
	}

	a.jsonResponse(w, backups)
}

// xrayRootDir возвращает каталог конфигураций Xray в каноническом виде
// (Clean + EvalSymlinks, при ошибке — только Clean).
func (a *API) xrayRootDir() string {
	dir := filepath.Clean(a.cfg.XRayConfigDir)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return dir
}

// xrayRootName возвращает имя файла, если path указывает прямо в корень каталога
// Xray (в исходном или развёрнутом виде) и не содержит «..», NUL и обратной косой
// черты. Само имя дальше проверяет только RootNameValidator.ValidateRootName.
func (a *API) xrayRootName(path string) (string, bool) {
	if path == "" || strings.Contains(path, "..") || strings.ContainsAny(path, "\\\x00") {
		return "", false
	}
	dir, name := filepath.Split(path)
	dir = filepath.Clean(dir)
	if name == "" || (dir != filepath.Clean(a.cfg.XRayConfigDir) && dir != a.xrayRootDir()) {
		return "", false
	}
	return name, true
}

// xkeenStoplistBlock сообщает, что запись файла cleanPath отменит запуск Xray в
// XKeen: файл лежит в корне каталога Xray (XKeen смотрит только его, без
// подкаталогов), его имя входит в стоп-список, а клиент не подтвердил риск
// параметром confirm_stoplist=1. Гейт не хранит состояния.
func (a *API) xkeenStoplistBlock(r *http.Request, cleanPath string) (word string, blocked bool) {
	if r.URL.Query().Get("confirm_stoplist") == "1" {
		return "", false
	}
	dir := filepath.Dir(cleanPath)
	if dir != a.xrayRootDir() && dir != filepath.Clean(a.cfg.XRayConfigDir) {
		return "", false
	}
	return utils.XKeenStoplistMatch(filepath.Base(cleanPath))
}

// stoplistConflict отвечает 409 xkeen_stoplist_name: в тексте только базовое
// имя файла и совпавшее слово (либо шаблон круглых скобок), без абсолютного пути.
func (a *API) stoplistConflict(w http.ResponseWriter, r *http.Request, cleanPath, word string) {
	var msg string
	if word == utils.XKeenParenWord {
		msg = fmt.Sprintf(a.t(r, "config.xkeen_stoplist_parens"), filepath.Base(cleanPath))
	} else {
		msg = fmt.Sprintf(a.t(r, "config.xkeen_stoplist_name"), filepath.Base(cleanPath), word)
	}
	JSONErrorCode(w, http.StatusConflict, "xkeen_stoplist_name", msg)
}

func (a *API) ConfigCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	path := r.URL.Query().Get("path")
	cleanPath, err := a.pathVal.Validate(path)
	if err != nil {
		a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
		return
	}
	if a.rejectProtectedPath(w, r, path, cleanPath) {
		return
	}

	if a.rejectManagedPath(w, r, cleanPath) {
		return
	}

	if _, statErr := os.Stat(cleanPath); os.IsNotExist(statErr) {
		if word, blocked := a.xkeenStoplistBlock(r, cleanPath); blocked {
			a.stoplistConflict(w, r, cleanPath, word)
			return
		}
	}

	if err := a.configSvc.Create(cleanPath); err != nil {
		if os.IsExist(err) {
			a.errorResponse(w, a.t(r, "config.file_exists"), http.StatusConflict)
			return
		}
		a.errorResponse(w, err.Error(), http.StatusInternalServerError)
		return
	}

	JSONSuccess(w, nil)
}

func (a *API) ConfigDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	path := r.URL.Query().Get("path")
	remove := a.configSvc.Delete
	cleanPath, err := a.pathVal.Validate(path)
	if err != nil {
		// Имя не латиницей в корне каталога Xray — только через узкую проверку имени.
		name, ok := a.xrayRootName(path)
		if !ok {
			a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
			return
		}
		safe, nameErr := a.xrayNames.ValidateRootName(name)
		if nameErr != nil {
			a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
			return
		}
		cleanPath, remove = safe, a.configSvc.DeleteValidated
	}
	if a.rejectProtectedPath(w, r, path, cleanPath) {
		return
	}

	if a.rejectManagedPath(w, r, cleanPath) {
		return
	}

	if err := remove(cleanPath); err != nil {
		if os.IsNotExist(err) {
			a.errorResponse(w, a.t(r, "config.file_not_found"), http.StatusNotFound)
			return
		}
		a.errorResponse(w, err.Error(), http.StatusInternalServerError)
		return
	}

	JSONSuccess(w, nil)
}

func (a *API) ConfigRename(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	oldPath := r.URL.Query().Get("old")
	newPath := r.URL.Query().Get("new")

	rename := a.configSvc.Rename
	cleanOldPath, err := a.pathVal.Validate(oldPath)
	if err != nil {
		// Старое имя не латиницей в корне каталога Xray — через узкую проверку имени:
		// переименование в допустимое имя — путь исправления. Новое имя — только Validate.
		name, ok := a.xrayRootName(oldPath)
		if !ok {
			a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
			return
		}
		safe, nameErr := a.xrayNames.ValidateRootName(name)
		if nameErr != nil {
			a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
			return
		}
		cleanOldPath, rename = safe, a.configSvc.RenameValidatedFrom
	}

	cleanNewPath, err := a.pathVal.Validate(newPath)
	if err != nil {
		a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
		return
	}
	if a.rejectProtectedPath(w, r, oldPath, cleanOldPath, newPath, cleanNewPath) {
		return
	}

	// Файл панели нельзя ни переименовать, ни перезаписать переименованием.
	if a.rejectManagedPath(w, r, cleanOldPath) || a.rejectManagedPath(w, r, cleanNewPath) {
		return
	}

	// Проверяется только новое имя: переименование проблемного файла в
	// безопасное имя — путь исправления и не блокируется.
	if word, blocked := a.xkeenStoplistBlock(r, cleanNewPath); blocked {
		a.stoplistConflict(w, r, cleanNewPath, word)
		return
	}

	if err := rename(cleanOldPath, cleanNewPath); err != nil {
		if os.IsNotExist(err) {
			a.errorResponse(w, a.t(r, "config.file_not_found"), http.StatusNotFound)
			return
		}
		if os.IsExist(err) {
			a.errorResponse(w, a.t(r, "config.file_exists"), http.StatusConflict)
			return
		}
		a.errorResponse(w, err.Error(), http.StatusInternalServerError)
		return
	}

	JSONSuccess(w, nil)
}

type ConfigValidateRequest struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type ConfigValidateResponse struct {
	Valid bool   `json:"valid"`
	Error string `json:"error"`
}

// PreflightIssue is the JSON representation of a single preflight issue.
// The canonical type is services.PreflightIssue; this mirrors its JSON shape.
type PreflightIssueJSON struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ConfigPreflightResponse is the JSON body for GET /api/config/preflight.
type ConfigPreflightResponse struct {
	Valid    bool                 `json:"valid"`
	Errors   []PreflightIssueJSON `json:"errors"`
	Warnings []PreflightIssueJSON `json:"warnings"`
}

// ConfigPreflight handles GET /api/config/preflight?kernel=mihomo|xray.
// It runs a pre-flight validation of the kernel config and returns blocking errors
// and non-blocking warnings. On service read/parse failure it returns valid:true
// with empty arrays (silent safe fallback — must never block the user).
func (a *API) ConfigPreflight(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	kernel := r.URL.Query().Get("kernel")
	if kernel != "mihomo" && kernel != "xray" {
		a.errorResponse(w, "kernel must be 'mihomo' or 'xray'", http.StatusBadRequest)
		return
	}

	safeResp := ConfigPreflightResponse{
		Valid:    true,
		Errors:   []PreflightIssueJSON{},
		Warnings: []PreflightIssueJSON{},
	}

	switch kernel {
	case "mihomo":
		result, err := a.mihomoSvc.ValidateMihomoConfig()
		if err != nil {
			// T-22-05: swallow fs/parse errors — never leak raw error text to client.
			a.jsonResponse(w, safeResp)
			return
		}
		resp := ConfigPreflightResponse{
			Valid:    result.Valid,
			Errors:   mapIssues(result.Errors),
			Warnings: mapIssues(result.Warnings),
		}
		a.jsonResponse(w, resp)

	case "xray":
		result, err := a.xkeenSvc.ValidateXrayConfig(a.cfg.XRayConfigDir)
		if err != nil {
			a.jsonResponse(w, safeResp)
			return
		}
		resp := ConfigPreflightResponse{
			Valid:    result.Valid,
			Errors:   mapIssues(result.Errors),
			Warnings: mapIssues(result.Warnings),
		}
		a.jsonResponse(w, resp)
	}
}

// mapIssues converts services.PreflightIssue slice to handler JSON types.
// Always returns a non-nil slice so JSON serializes as [] not null.
func mapIssues(issues []services.PreflightIssue) []PreflightIssueJSON {
	result := make([]PreflightIssueJSON, 0, len(issues))
	for _, iss := range issues {
		result = append(result, PreflightIssueJSON{
			Code:    iss.Code,
			Message: iss.Message,
		})
	}
	return result
}

// getBinaryPath — путь к бинарнику ядра. Берётся через KernelService.BinaryPath, а не
// Get: runConfigValidator вызывает его под замком вспомогательных запусков (ревью
// IN-05), а определение версии в Get могло бы ждать операции XKeen, держа этот замок.
func (a *API) getBinaryPath(name string) string {
	if a.kernelSvc != nil {
		if p := a.kernelSvc.BinaryPath(name); p != "" {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}

	var fallback string
	if name == "xray" {
		fallback = "/opt/bin/xray"
	} else if name == "mihomo" {
		fallback = a.cfg.MihomoBinary
		if fallback == "" {
			fallback = "/opt/sbin/mihomo"
		}
	}

	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	if _, err := os.Stat(fallback); err == nil {
		return fallback
	}
	return ""
}

func copyDirRecursive(src, dst string) error {
	err := os.MkdirAll(dst, 0755)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			err = copyDirRecursive(srcPath, dstPath)
			if err != nil {
				return err
			}
		} else {
			data, err := os.ReadFile(srcPath)
			if err != nil {
				return err
			}
			err = os.WriteFile(dstPath, data, 0644)
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func copyDirConfigs(srcDir, dstDir string, targetFilename string, newContent string, allowedRoots []string) error {
	// Sanitize and validate targetFilename
	targetFilename = filepath.Base(targetFilename)
	matched, err := regexp.MatchString(`^[a-zA-Z0-9_\-\.]+$`, targetFilename)
	if err != nil || !matched {
		return errors.New("invalid target filename")
	}

	// Sanitize and validate srcDir
	srcDir = filepath.Clean(srcDir)
	if strings.Contains(srcDir, "..") {
		return errors.New("path traversal detected in source directory")
	}

	var srcDirAllowed bool
	for _, root := range allowedRoots {
		cleanRoot := filepath.Clean(root)
		if srcDir == cleanRoot || strings.HasPrefix(srcDir, cleanRoot+string(filepath.Separator)) {
			srcDirAllowed = true
			break
		}
	}
	if !srcDirAllowed {
		return errors.New("source directory is not within allowed roots")
	}

	entries, err := os.ReadDir(srcDir)
	if err != nil {
		if os.IsNotExist(err) {
			if writeErr := os.WriteFile(filepath.Join(dstDir, targetFilename), []byte(newContent), 0600); writeErr != nil {
				return writeErr
			}
			if detectKernelFromPath(filepath.Join(srcDir, targetFilename)) == "xray" {
				return services.SanitizeXrayMirrorLogs(dstDir)
			}
			return nil
		}
		return err
	}

	for _, entry := range entries {
		if entry.IsDir() {
			if entry.Name() == "rules" || entry.Name() == "providers" {
				if err := copyDirRecursive(filepath.Join(srcDir, entry.Name()), filepath.Join(dstDir, entry.Name())); err != nil {
					return err
				}
			}
			continue
		}
		ext := filepath.Ext(entry.Name())
		if ext != ".json" && ext != ".yaml" && ext != ".yml" && ext != ".dat" && ext != ".metadb" {
			continue
		}

		srcFile := filepath.Join(srcDir, entry.Name())
		dstFile := filepath.Join(dstDir, entry.Name())

		if entry.Name() == targetFilename {
			if err := os.WriteFile(dstFile, []byte(newContent), 0600); err != nil {
				return err
			}
		} else {
			if ext == ".dat" || ext == ".metadb" {
				if err := os.Symlink(srcFile, dstFile); err != nil {
					// Fallback to copy if symlink fails
					data, err := os.ReadFile(srcFile)
					if err != nil {
						return err
					}
					if err := os.WriteFile(dstFile, data, 0600); err != nil {
						return err
					}
				}
			} else {
				data, err := os.ReadFile(srcFile)
				if err != nil {
					return err
				}
				if err := os.WriteFile(dstFile, data, 0600); err != nil {
					return err
				}
			}
		}
	}

	targetPath := filepath.Join(dstDir, targetFilename)
	if _, err := os.Stat(targetPath); os.IsNotExist(err) {
		if err := os.WriteFile(targetPath, []byte(newContent), 0600); err != nil {
			return err
		}
	}

	if detectKernelFromPath(filepath.Join(srcDir, targetFilename)) == "xray" {
		if err := services.SanitizeXrayMirrorLogs(dstDir); err != nil {
			return err
		}
	}

	return nil
}

func (a *API) ConfigValidate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		a.errorResponse(w, a.t(r, "error.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}

	var req ConfigValidateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		a.errorResponse(w, "invalid request body", http.StatusBadRequest)
		return
	}

	if req.Path == "" {
		a.errorResponse(w, "path is required", http.StatusBadRequest)
		return
	}

	cleanPath, err := a.pathVal.Validate(req.Path)
	if err != nil {
		a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
		return
	}
	if a.rejectProtectedPath(w, r, req.Path, cleanPath) {
		return
	}

	// Explicit inline validation for CodeQL path sanitization
	var pathAllowed bool
	for _, root := range a.cfg.AllowedRoots {
		cleanRoot := filepath.Clean(root)
		if cleanPath == cleanRoot || strings.HasPrefix(cleanPath, cleanRoot+string(filepath.Separator)) {
			pathAllowed = true
			break
		}
	}
	if !pathAllowed {
		a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
		return
	}

	kernelType := detectKernelFromPath(cleanPath)
	if a.getBinaryPath(kernelType) == "" {
		a.jsonResponse(w, ConfigValidateResponse{
			Valid: false,
			Error: "validator binary for " + kernelType + " not found on the system",
		})
		return
	}

	// Проверка не идёт во время операции XKeen над ядром; ожидание берётся до
	// таймаута проверки и не съедает его (services.AcquireKernelHelper).
	// Отключение клиента прерывает и ожидание, и ручную проверку: результат уже
	// некому показать.
	defer services.AcquireKernelHelper(r.Context())()
	ctx, cancel := context.WithTimeout(r.Context(), configValidateTimeout)
	defer cancel()
	out, err := a.runConfigValidator(ctx, cleanPath, req.Content)
	if err == nil {
		a.jsonResponse(w, ConfigValidateResponse{Valid: true})
		return
	}

	msg := strings.TrimSpace(out)
	var exitErr *exec.ExitError
	switch {
	case ctx.Err() != nil:
		msg = fmt.Sprintf(a.t(r, "config.validation_timeout"), int(configValidateTimeout.Seconds()))
	case !errors.As(err, &exitErr):
		a.errorResponse(w, "failed to run validator: "+err.Error(), http.StatusInternalServerError)
		return
	case msg == "":
		msg = err.Error()
	}
	a.jsonResponse(w, ConfigValidateResponse{Valid: false, Error: msg})
}

func detectKernelFromPath(cleanPath string) string {
	ext := filepath.Ext(cleanPath)
	if strings.Contains(cleanPath, "xray") || ext == ".json" {
		return "xray"
	}
	if strings.Contains(cleanPath, "mihomo") || ext == ".yaml" || ext == ".yml" {
		return "mihomo"
	}
	return "xray"
}

// configValidateTimeout — время на `xray -test` / `mihomo -t` при сохранении.
// На MIPS с большими geosite/geoip проверка идёт дольше прежних 5 с.
var configValidateTimeout = 30 * time.Second

// runConfigValidator проверяет content как файл cleanPath вместе с соседними
// конфигами каталога: `xray -test` / `mihomo -t` во временной копии. Вызывающий
// уже держит замок вспомогательных запусков (services.AcquireKernelHelper).
// Ошибка без *exec.ExitError — валидатор не запустился или не успел.
func (a *API) runConfigValidator(ctx context.Context, cleanPath, content string) (string, error) {
	kernelType := detectKernelFromPath(cleanPath)
	binaryPath := a.getBinaryPath(kernelType)
	if binaryPath == "" {
		return "", fmt.Errorf("validator binary for %s not found", kernelType)
	}

	tempDir, err := os.MkdirTemp("", "xcp-val-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tempDir)

	filename := filepath.Base(cleanPath)
	// Файл профиля проверяется в зеркале корня Mihomo (геобазы, rules/, providers/
	// видны ядру), а не в копии его каталога profiles/.
	mirror := kernelType == "mihomo" && a.isMihomoProfilePath(cleanPath)
	if mirror {
		if err := configlayer.MirrorMihomo(a.cfg.MihomoConfigDir, []byte(content), tempDir); err != nil {
			return "", err
		}
	} else if err := copyDirConfigs(filepath.Dir(cleanPath), tempDir, filename, content, a.cfg.AllowedRoots); err != nil {
		return "", err
	}

	var cmd *exec.Cmd
	switch {
	case kernelType == "xray":
		cmd = exec.CommandContext(ctx, binaryPath, "-test", "-confdir", tempDir)
		setupXrayCmdEnv(cmd, tempDir)
	case mirror:
		cmd = exec.CommandContext(ctx, binaryPath, "-t", "-d", tempDir, "-f", filepath.Join(tempDir, "config.yaml"))
	default:
		cmd = exec.CommandContext(ctx, binaryPath, "-t", "-d", tempDir, "-f", filepath.Join(tempDir, filename))
	}
	// После таймаута не ждать дочерние процессы валидатора, держащие вывод
	cmd.WaitDelay = 2 * time.Second
	// Замок вспомогательных запусков берёт вызывающий до таймаута проверки: ожидание
	// конца операции XKeen не должно съедать её время.
	out, err := cmd.CombinedOutput()
	if mirror {
		// Вывод ядра показывает рабочий путь, а не временный каталог.
		return strings.ReplaceAll(string(out), tempDir, a.cfg.MihomoConfigDir), err
	}
	return string(out), err
}

func (a *API) validateConfigAndRollback(r *http.Request, cleanPath string, data []byte, backupExists bool, backupData []byte) string {
	msg := a.validateConfigContent(r, cleanPath, data)
	if msg == "" {
		return ""
	}
	// Rollback!
	if backupExists {
		_ = utils.AtomicReplaceFile(cleanPath, backupData)
	} else {
		_ = os.Remove(cleanPath)
	}
	return msg
}

// notifyActiveMihomoConfigSaved уведомляет службу Mihomo об изменении
// активного конфига, чтобы переподключить контроллер с актуальными параметрами.
func (a *API) notifyActiveMihomoConfigSaved(cleanPath string) {
	if a.mihomoSvc == nil {
		return
	}
	if a.isActiveMihomoConfig(cleanPath) {
		a.mihomoSvc.NotifyControllerChanged()
	}
}

// validateConfigContent проверяет содержимое ядром во временном каталоге, файл на
// диске не трогает. Пустая строка — проверка прошла или её нельзя выполнить; иначе
// текст отказа для ответа.
func (a *API) validateConfigContent(r *http.Request, cleanPath string, data []byte) string {
	if a.getBinaryPath(detectKernelFromPath(cleanPath)) == "" {
		return ""
	}

	// Отключение клиента не должно обрывать проверку и откатывать сохранённый
	// конфиг: контекст запроса используется без отмены
	//
	// Проверка не идёт во время операции XKeen над ядром, а ожидание берётся до
	// таймаута проверки (services.AcquireKernelHelper): на mipsle restart с
	// подготовкой правил идёт десятки секунд, и ожидание в том же таймауте давало
	// ложный «таймаут проверки» с откатом сохранённого файла.
	defer services.AcquireKernelHelper(context.WithoutCancel(r.Context()))()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), configValidateTimeout)
	defer cancel()
	out, err := a.runConfigValidator(ctx, cleanPath, string(data))
	if err == nil {
		return ""
	}

	timedOut := ctx.Err() != nil
	var exitErr *exec.ExitError
	if !timedOut && !errors.As(err, &exitErr) {
		// Валидатор не запустился (нет доступа, text file busy…): проверить
		// нельзя — как и без бинарника, сохранённый конфиг остаётся
		log.Printf("config validation skipped for %s: %v", utils.SanitizeLogInput(cleanPath), err)
		return ""
	}

	// Пустое сообщение обработчик принял бы за успешное сохранение
	msg := strings.TrimSpace(out)
	if timedOut {
		msg = fmt.Sprintf(a.t(r, "config.validation_timeout"), int(configValidateTimeout.Seconds()))
	}
	if msg == "" {
		msg = err.Error()
	}
	return msg
}

// isProtectedConfigPath сообщает, что путь ведёт в архив прежних данных или в
// защищённый каталог данных панели DataDir вне разрешённых каталогов конфигов ядер.
func (a *API) isProtectedConfigPath(p string) bool {
	if p == "" {
		return false
	}
	return utils.IsLegacyArchivePath(a.cfg.DataDir, p) ||
		utils.IsProtectedPanelDataPath(a.cfg.DataDir, p, a.cfg.XRayConfigDir, a.cfg.MihomoConfigDir)
}

// rejectProtectedPath отвечает 403 config.path_not_allowed и возвращает true,
// если хотя бы один из путей (исходный или развёрнутый PathValidator) ведёт в
// архив прежних данных или в защищённую часть каталога данных панели DataDir.
func (a *API) rejectProtectedPath(w http.ResponseWriter, r *http.Request, paths ...string) bool {
	for _, p := range paths {
		if a.isProtectedConfigPath(p) {
			a.errorResponse(w, a.t(r, "config.path_not_allowed"), http.StatusForbidden)
			return true
		}
	}
	return false
}

// rejectManagedPath отвечает 409 file_managed и возвращает true, если файл
// управляется слоем «Конфигурация» (запись манифеста managed). Серверная
// защита обязательна: интерфейс лишь скрывает правку, а вкладка с устаревшим
// состоянием иначе создала бы дрейф гонкой (D-12, T-144-38).
// Путь уже прошёл PathValidator, IsManagedPath дополнительно разворачивает
// симлинки каталога (T-144-39). Отпущенные и чужие файлы правятся как раньше.
func (a *API) rejectManagedPath(w http.ResponseWriter, r *http.Request, cleanPath string) bool {
	if a.configLayer == nil || !a.configLayer.IsManagedPath(cleanPath) {
		return false
	}
	JSONErrorCode(w, http.StatusConflict, "file_managed", a.t(r, "configlayer.file_managed"))
	return true
}
