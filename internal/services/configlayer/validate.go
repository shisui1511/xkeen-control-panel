package configlayer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// defaultValidateTimeout — время на проверку одним ядром для платформы.
//
// На MIPS (mips, mipsle) проверка с большими geosite/geoip идёт заметно дольше,
// поэтому там 180 с, на остальных платформах 60 с (допущение A1 не проверено на
// железе: значения подкручиваются через ValidateTimeout).
func defaultValidateTimeout(goarch string) time.Duration {
	switch goarch {
	case "mips", "mipsle":
		return 180 * time.Second
	}
	return 60 * time.Second
}

// ValidateTimeout — время на проверку одним ядром (A1: значения не проверены
// на MIPS, поэтому переменная).
var ValidateTimeout = defaultValidateTimeout(runtime.GOARCH)

// ValidateWaitDelay — сколько ждать закрытия вывода после убийства процесса:
// без этого внук ядра, держащий конвейер вывода, подвесил бы проверку.
var ValidateWaitDelay = 2 * time.Second

// Binaries — пути бинарников ядер; пустая строка — ядро не установлено.
type Binaries struct {
	Xray   string
	Mihomo string
}

// Коды итога проверки.
const (
	CodeValidationFailed  = "validation_failed"
	CodeValidationTimeout = "validation_timeout"
	CodeValidationNotRun  = "validation_not_run"
)

// Причины, по которым проверка пропущена.
const (
	NoteKernelNotInstalled = "kernel_not_installed"
	NoteNoChanges          = "no_changes"
	NoteNoConfig           = "no_config"
)

// ValidationResult — итог проверки одним ядром.
type ValidationResult struct {
	Kernel   string
	OK       bool
	Skipped  bool
	NoteCode string
	Code     string
	Message  string
	HintCode string
}

func skippedResult(kernel, note string) ValidationResult {
	return ValidationResult{Kernel: kernel, Skipped: true, NoteCode: note}
}

// ValidateXray проверяет план ядром Xray: `<xray> run -test -confdir <tmp>`,
// где tmp — копия *.json корня конфигураций Xray с наложенным планом. tmpBase
// (<data_dir>/tmp) создаётся с правами 0700, каталог проверки удаляется после
// запуска. env строит окружение запуска (nil — окружение панели).
func ValidateXray(ctx context.Context, tmpBase string, roots Roots, bin string, plan Plan, env func(dir string) []string) ValidationResult {
	if bin == "" {
		return skippedResult(KernelXray, NoteKernelNotInstalled)
	}
	if !plan.Changes(KernelXray) {
		return skippedResult(KernelXray, NoteNoChanges)
	}
	tmp, err := makeTmp(tmpBase)
	if err != nil {
		return notRun(KernelXray, err)
	}
	defer os.RemoveAll(tmp)

	if err := mirrorXray(roots.Xray, tmp); err != nil {
		return notRun(KernelXray, err)
	}
	if err := overlayPlan(tmp, plan, KernelXray); err != nil {
		return notRun(KernelXray, err)
	}
	// Итоговая раскладка: переносимые файлы routing убраны, возвращаемые на месте.
	if err := overlayXrayRouting(tmp, plan.Routing); err != nil {
		return notRun(KernelXray, err)
	}
	// ValidateXrayTree выполняет SanitizeXrayMirrorLogs(tmp) перед запуском xray -test,
	// чтобы Xray >= 26.11.9 не создавал файлы из секции log на реальной ФС.
	return ValidateXrayTree(ctx, bin, tmp, roots.Xray, env)
}

// ValidateXrayTree проверяет уже собранную изолированную копию конфигурации.
func ValidateXrayTree(ctx context.Context, bin, tmp, assetsDir string, env func(dir string) []string) ValidationResult {
	if bin == "" {
		return skippedResult(KernelXray, NoteKernelNotInstalled)
	}
	if err := services.SanitizeXrayMirrorLogs(tmp); err != nil {
		return notRun(KernelXray, err)
	}
	// Проверка не идёт во время операции XKeen над ядром; ожидание не съедает
	// её таймаут (services.AcquireKernelHelper).
	defer services.AcquireKernelHelper(ctx)()
	cctx, cancel := context.WithTimeout(ctx, ValidateTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "run", "-test", "-confdir", tmp)
	if env != nil {
		cmd.Env = env(assetsDir)
	}
	cmd.WaitDelay = ValidateWaitDelay
	out, runErr := cmd.CombinedOutput()
	return finishValidation(KernelXray, cctx, runErr, out, tmp, assetsDir)
}

// ValidateMihomo проверяет план ядром Mihomo: `<mihomo> -t -d <tmp> -f
// <tmp>/config.yaml` по копии каталога Mihomo. config.yaml в копии — обычный
// файл с содержимым разрешённого симлинка (если симлинк указывает на файл,
// который пишет план, берутся байты из плана: проверяется то, что ядро прочтёт
// после записи), остальные конфигурации верхнего уровня копируются, geodata
// (*.dat, *.metadb, *.mmdb) и файлы подкаталогов (кроме backups) подключаются
// симлинками, а overlayPlan заменяет в копии файлы плана. Нет config.yaml —
// проверка пропущена (no_config).
func ValidateMihomo(ctx context.Context, tmpBase string, roots Roots, bin string, plan Plan) ValidationResult {
	if bin == "" {
		return skippedResult(KernelMihomo, NoteKernelNotInstalled)
	}
	if !plan.Changes(KernelMihomo) {
		return skippedResult(KernelMihomo, NoteNoChanges)
	}
	cfg, restoreData, err := mihomoConfigAfterPlan(roots, plan)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return skippedResult(KernelMihomo, NoteNoConfig)
		}
		return notRun(KernelMihomo, err)
	}
	tmp, err := makeTmp(tmpBase)
	if err != nil {
		return notRun(KernelMihomo, err)
	}
	defer os.RemoveAll(tmp)

	override, deleted := restoreData, false
	if override == nil {
		override, deleted = plannedContent(roots.Mihomo, cfg, plan)
	}
	if deleted {
		return ValidationResult{
			Kernel:  KernelMihomo,
			Code:    CodeValidationFailed,
			Message: "config.yaml указывает на файл, который удаляет применение",
		}
	}
	if err := mirrorMihomo(roots.Mihomo, cfg, override, tmp); err != nil {
		return notRun(KernelMihomo, err)
	}
	if err := overlayPlan(tmp, plan, KernelMihomo); err != nil {
		return notRun(KernelMihomo, err)
	}

	return ValidateMihomoTree(ctx, bin, tmp, roots.Mihomo)
}

// ValidateMihomoTree проверяет уже собранную изолированную копию конфигурации.
func ValidateMihomoTree(ctx context.Context, bin, tmp, workRoot string) ValidationResult {
	if bin == "" {
		return skippedResult(KernelMihomo, NoteKernelNotInstalled)
	}
	defer services.AcquireKernelHelper(ctx)()
	cctx, cancel := context.WithTimeout(ctx, ValidateTimeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "-t", "-d", tmp, "-f", filepath.Join(tmp, "config.yaml"))
	cmd.WaitDelay = ValidateWaitDelay
	out, runErr := cmd.CombinedOutput()
	return finishValidation(KernelMihomo, cctx, runErr, out, tmp, workRoot)
}

// mihomoConfigAfterPlan возвращает файл, который Mihomo прочтёт как config.yaml
// после записи плана: при взятии — профиль панели, даже если симлинк пока
// указывает на другой профиль; при отпускании с целью — выбранный профиль; при возврате — прежний профиль или копия прежнего
// обычного файла (data не nil). Без операций маршрутизации — разрешённый
// config.yaml.
func mihomoConfigAfterPlan(roots Roots, plan Plan) (cfg string, data []byte, err error) {
	ops := plan.Routing
	switch {
	case ops != nil && ops.MihomoRestore != nil && ops.MihomoTarget != "":
		// Отпускание с целью: Mihomo прочтёт выбранный профиль; проверка идёт в
		// зеркале с override цели.
		if _, ok := mihomoTargetFile(ops.MihomoTarget); !ok {
			return "", nil, fmt.Errorf("%s: %w", ops.MihomoTarget, ErrInvalidPanelPath)
		}
		return filepath.Join(roots.Mihomo, filepath.FromSlash(ops.MihomoTarget)), nil, nil
	case ops != nil && ops.MihomoPoint:
		return filepath.Join(roots.Mihomo, filepath.FromSlash(PanelMihomoProfile)), nil, nil
	case ops != nil && ops.MihomoRestore != nil:
		r := ops.MihomoRestore
		switch r.PrevKind {
		case configKindSymlink:
			return filepath.Join(roots.Mihomo, filepath.FromSlash(r.PrevProfile)), nil, nil
		case configKindFile:
			data, err = os.ReadFile(filepath.Join(r.PrevBackup, KernelMihomo, "config.yaml"))
			if err != nil {
				return "", nil, err
			}
			return filepath.Join(roots.Mihomo, "config.yaml"), data, nil
		}
	}
	cfg, err = filepath.EvalSymlinks(filepath.Join(roots.Mihomo, "config.yaml"))
	return cfg, nil, err
}

// makeTmp создаёт каталог проверки <tmpBase>/apply-* с правами 0700.
func makeTmp(tmpBase string) (string, error) {
	if err := os.MkdirAll(tmpBase, 0o700); err != nil {
		return "", fmt.Errorf("каталог проверки: %w", err)
	}
	tmp, err := os.MkdirTemp(tmpBase, "apply-*")
	if err != nil {
		return "", fmt.Errorf("каталог проверки: %w", err)
	}
	return tmp, nil
}

func notRun(kernel string, err error) ValidationResult {
	return ValidationResult{Kernel: kernel, Code: CodeValidationNotRun, Message: err.Error()}
}

// maxMessageBytes — предел длины сообщения ядра (хвост, где обычно причина).
const maxMessageBytes = 4000

// finishValidation превращает итог запуска ядра в ValidationResult. Сообщение
// очищается: без ANSI, путь временного каталога заменён рабочим корнем, длина
// ограничена.
func finishValidation(kernel string, cctx context.Context, runErr error, out []byte, tmp, workRoot string) ValidationResult {
	if runErr == nil {
		return ValidationResult{Kernel: kernel, OK: true}
	}
	// Таймаут — не «конфиг неверен»: у него свой код, и файлы не пишутся.
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return ValidationResult{
			Kernel:  kernel,
			Code:    CodeValidationTimeout,
			Message: fmt.Sprintf("проверка не уложилась в %d с", int(ValidateTimeout.Seconds())),
		}
	}
	if cctx.Err() != nil {
		return ValidationResult{Kernel: kernel, Code: CodeValidationNotRun, Message: "проверка отменена"}
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		msg := sanitizeOutput(string(out), tmp, workRoot)
		return ValidationResult{Kernel: kernel, Code: CodeValidationFailed, Message: msg, HintCode: hintFor(kernel, msg)}
	}
	return notRun(kernel, runErr)
}

// sanitizeOutput готовит вывод ядра к показу в UI.
func sanitizeOutput(out, tmp, workRoot string) string {
	out = utils.StripANSI(out)
	if tmp != "" {
		out = strings.ReplaceAll(out, tmp, workRoot)
	}
	out = condenseOutput(out)
	out = strings.TrimSpace(out)
	if len(out) > maxMessageBytes {
		out = out[len(out)-maxMessageBytes:]
		for len(out) > 0 && !utf8.RuneStart(out[0]) {
			out = out[1:]
		}
	}
	return out
}

// logTimestamp — метка времени в начале строки журнала Xray.
var logTimestamp = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}(\.\d+)? `)

// xrayBannerLine — стартовый баннер Xray (`Xray 26.12.22 ...`).
var xrayBannerLine = regexp.MustCompile(`^Xray \d+\.\d+(?:\.\d+)?\b`)

// isXrayPrologLine сообщает, что строка (после снятия метки времени) относится
// к стартовому баннеру или служебному прологу запуска Xray без сути ошибки.
func isXrayPrologLine(line string) bool {
	s := strings.TrimSpace(line)
	if s == "" {
		return false
	}
	if xrayBannerLine.MatchString(s) {
		return true
	}
	return strings.HasPrefix(s, "A unified platform for anti-censorship.") ||
		strings.HasPrefix(s, "Using confdir from arg:") ||
		strings.HasPrefix(s, "Reading config:")
}

// condenseOutput убирает из вывода ядра шум, за которым не видно причины отказа:
// строки журнала уровней Info и Debug (перед отказом Xray пишет по строке на
// каждый узел пользователя), стартовый баннер/пролог Xray и повторы одной и
// той же строки (предупреждение о gRPC выводится для каждого узла). Причина
// стоит в конце, а блок вывода показывается с начала, с ограничением высоты.
// Если после фильтрации непустых строк не осталось, вывод возвращается целым.
func condenseOutput(out string) string {
	lines := strings.Split(out, "\n")
	kept := make([]string, 0, len(lines))
	seen := make(map[string]bool, len(lines))
	for _, l := range lines {
		if strings.Contains(l, " [Info] ") || strings.Contains(l, " [Debug] ") {
			continue
		}
		key := logTimestamp.ReplaceAllString(l, "")
		if isXrayPrologLine(key) {
			continue
		}
		if strings.TrimSpace(key) != "" {
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		kept = append(kept, l)
	}
	res := strings.Join(kept, "\n")
	if strings.TrimSpace(res) == "" {
		return out
	}
	return res
}

// hintFor подбирает код подсказки по известным формулировкам ядер.
func hintFor(kernel, out string) string {
	switch kernel {
	case KernelXray:
		switch {
		case strings.Contains(out, "unknown config id"):
			return "xray_unknown_protocol"
		case strings.Contains(out, "invalid character"),
			strings.Contains(out, "unexpected end of JSON"),
			strings.Contains(out, "failed to load config files"):
			return "xray_json_syntax"
		}
	case KernelMihomo:
		if strings.Contains(out, "yaml:") {
			return "mihomo_yaml_syntax"
		}
	}
	return ""
}

// mirrorXray копирует *.json верхнего уровня корня Xray во временный каталог.
// Симлинки превращаются в обычные копии, подкаталоги и *.obsolete не копируются.
func mirrorXray(root, tmp string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("каталог Xray: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, e.Name()))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // оборванный симлинк
			}
			return err
		}
		if err := os.WriteFile(filepath.Join(tmp, e.Name()), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// overlayPlan накладывает план ядра на копию: существующая запись (в том числе
// симлинк) удаляется до записи, поэтому запись никогда не идёт сквозь симлинк в
// рабочий файл.
func overlayPlan(tmp string, plan Plan, kernel string) error {
	for _, fp := range plan.Files {
		if fp.Kernel != kernel {
			continue
		}
		dst := filepath.Join(tmp, filepath.FromSlash(fp.RelPath))
		switch fp.Action {
		case ActionWrite:
			if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(dst, fp.Content, 0o644); err != nil {
				return err
			}
		case ActionDelete:
			if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	// Сироты после применения исчезнут: в копии их тоже нет.
	for _, o := range plan.Orphans {
		if o.Kernel != kernel {
			continue
		}
		dst := filepath.Join(tmp, filepath.FromSlash(o.RelPath))
		if err := os.Remove(dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// plannedContent возвращает байты из плана, если разрешённый путь config.yaml
// указывает на файл Mihomo, который план записывает (config.yaml → profiles/…);
// иначе nil. Без этого ядро проверяло бы старый профиль с диска (D-14).
// deleted — план удаляет файл, на который указывает config.yaml: после записи
// config.yaml остался бы оборванным симлинком. Корень каталога Mihomo сравнивается
// и в исходном, и в полностью развёрнутом виде (сам корень может быть симлинком).
func plannedContent(root, resolvedConfig string, plan Plan) (data []byte, deleted bool) {
	bases := []string{filepath.Clean(root), resolveDirSymlinks(root)}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		bases = append(bases, r)
	}
	for _, base := range bases {
		rel, err := filepath.Rel(filepath.Clean(base), resolvedConfig)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		rel = filepath.ToSlash(rel)
		for _, fp := range plan.Files {
			if fp.Kernel != KernelMihomo || fp.RelPath != rel {
				continue
			}
			switch fp.Action {
			case ActionWrite:
				return fp.Content, false
			case ActionDelete:
				return nil, true
			}
		}
		for _, o := range plan.Orphans {
			if o.Kernel == KernelMihomo && o.RelPath == rel {
				return nil, true
			}
		}
	}
	return nil, false
}

// mirrorMihomo строит зеркало каталога Mihomo (см. ValidateMihomo). override
// (не nil) — содержимое config.yaml вместо файла на диске.
func mirrorMihomo(root, resolvedConfig string, override []byte, tmp string) error {
	data := override
	if data == nil {
		var err error
		if data, err = os.ReadFile(resolvedConfig); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(tmp, "config.yaml"), data, 0o644); err != nil {
		return err
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("каталог Mihomo: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		if name == "config.yaml" {
			continue
		}
		src := filepath.Join(root, name)
		st, err := os.Stat(src)
		if err != nil {
			continue // оборванный симлинк
		}
		if st.IsDir() {
			// Резервные копии проверке не нужны; профили подключаются как остальные
			// подкаталоги, чтобы overlayPlan подменил в копии нужный файл.
			if name == "backups" {
				continue
			}
			if err := linkDir(src, filepath.Join(tmp, name), 0); err != nil {
				return err
			}
			continue
		}
		dst := filepath.Join(tmp, name)
		switch strings.ToLower(filepath.Ext(name)) {
		case ".yaml", ".yml", ".json":
			b, err := os.ReadFile(src)
			if err != nil {
				return err
			}
			if err := os.WriteFile(dst, b, 0o644); err != nil {
				return err
			}
		case ".dat", ".metadb", ".mmdb":
			if err := os.Symlink(src, dst); err != nil {
				return err
			}
		}
	}
	return nil
}

// MirrorMihomo строит во временном каталоге tmp зеркало корня Mihomo, в котором
// config.yaml — обычный файл с содержимым content: geodata (*.dat, *.metadb, *.mmdb)
// и файлы подкаталогов (rules/, providers/, proxy_providers/, rule_providers/,
// profiles/; кроме backups) подключены симлинками, остальные конфигурации верхнего
// уровня скопированы. Так `mihomo -t -d <tmp> -f <tmp>/config.yaml` проверяет любой
// файл профиля теми же геобазами и каталогами провайдеров, что видит рабочее ядро.
func MirrorMihomo(root string, content []byte, tmp string) error {
	if content == nil {
		content = []byte{}
	}
	return mirrorMihomo(root, "", content, tmp)
}

// maxMirrorDepth — предел вложенности зеркала подкаталогов (защита от петель).
const maxMirrorDepth = 8

// linkDir создаёт каталог dst с симлинками на файлы каталога src, рекурсивно.
func linkDir(src, dst string, depth int) error {
	if depth > maxMirrorDepth {
		return nil
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, e := range entries {
		s := filepath.Join(src, e.Name())
		st, err := os.Stat(s)
		if err != nil {
			continue
		}
		if st.IsDir() {
			if err := linkDir(s, filepath.Join(dst, e.Name()), depth+1); err != nil {
				return err
			}
			continue
		}
		if err := os.Symlink(s, filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}
