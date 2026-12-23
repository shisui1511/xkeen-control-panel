package configlayer

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// writeOutcome — итог записи плана. При ошибке откат уже выполнен: Set остаётся
// на диске для разбора, RollbackErr непуст, только если вернуть файлы не удалось
// (журнал тогда сохраняется, и RecoverJournal повторит откат при старте).
type writeOutcome struct {
	Set            *BackupSet
	Written        int
	OrphansRemoved []string
	RollbackErr    error
}

// writePlan безопасно пишет план: 1) набор копий и копии прежних версий всех
// перезаписываемых и удаляемых файлов; 2) журнал в файле состояния до первой
// записи; 3) записи и удаления; 4) при сбое — откат из набора копий и очистка
// журнала. При успехе журнал остаётся: его очищает коммит состояния в той же
// записи файла состояния, что и манифест.
func (p *Pipeline) writePlan(plan Plan, trigger Trigger) (writeOutcome, error) {
	if err := p.checkSymlinks(plan); err != nil {
		return writeOutcome{}, err
	}
	set, err := NewBackupSet(p.d.DataDir, p.d.Now(), string(trigger))
	if err != nil {
		return writeOutcome{}, err
	}
	noSync := trigger == TriggerSelect
	set.NoSync = noSync
	out := writeOutcome{Set: set}

	// Прежние версии — до любой записи в рабочие каталоги.
	var journal []JournalFile
	for _, fp := range plan.Files {
		reason := ReasonOverwrite
		switch fp.Action {
		case ActionWrite:
		case ActionDelete:
			reason = ReasonDelete
		default:
			continue
		}
		m, err := set.Save(p.d.Roots, fp.Key, fp.Kernel, fp.RelPath, reason)
		if err != nil {
			_ = os.RemoveAll(set.Dir)
			return out, err
		}
		journal = append(journal, JournalFile{Key: fp.Key, Existed: m.Existed, NewHash: fp.NewHash})
		if fp.Action == ActionWrite && fp.RemoveObsolete {
			// Метка .obsolete уйдёт после записи: её байты — в набор до первой записи.
			obs := fp.RelPath + obsoleteSuffix
			if _, err := set.SaveAbs(fp.AbsPath+obsoleteSuffix, fp.Key, fp.Kernel, obs, ReasonObsolete); err != nil {
				_ = os.RemoveAll(set.Dir)
				return out, err
			}
		}
	}
	// Сироты уходят в набор, а не в никуда (D-13): имя панели проверяется ещё раз.
	for _, o := range plan.Orphans {
		if !IsPanelFileName(o.Kernel, o.RelPath) {
			_ = os.RemoveAll(set.Dir)
			return out, fmt.Errorf("%s: %w", o.Key, ErrInvalidPanelName)
		}
		m, err := set.Save(p.d.Roots, o.Key, o.Kernel, o.RelPath, ReasonOrphan)
		if err != nil {
			_ = os.RemoveAll(set.Dir)
			return out, err
		}
		journal = append(journal, JournalFile{Key: o.Key, Existed: m.Existed})
	}
	// Операции маршрутизации: копии переносимых файлов и config.yaml уходят в тот же
	// набор до журнала; на диске пока ничего не меняется.
	routingJournal, routingFiles, err := p.prepareRouting(set, plan.Routing)
	if err != nil {
		_ = os.RemoveAll(set.Dir)
		return out, err
	}
	journal = append(journal, routingFiles...)
	if err := set.WriteMeta(); err != nil {
		_ = os.RemoveAll(set.Dir)
		return out, err
	}
	startedAt := p.d.Now().UTC()
	err = p.updateStore(noSync, func(st *State) error {
		st.Journal = &Journal{BackupDir: set.Dir, Trigger: string(trigger), StartedAt: startedAt, Files: journal, Routing: routingJournal}
		return nil
	})
	if err != nil {
		_ = os.RemoveAll(set.Dir)
		return out, err
	}

	fail := func(err error) (writeOutcome, error) {
		out.Written = 0
		out.RollbackErr = p.rollback(set)
		return out, err
	}
	writeFile := p.d.WriteFile
	if noSync && !p.writeFileCustom {
		writeFile = utils.AtomicReplaceFileNoSync
	}
	// Файлы панели пишутся первыми: ни в один момент ядро не остаётся без файла
	// routing панели и без чужого (T-146-16).
	for _, fp := range plan.Files {
		if fp.Action != ActionWrite {
			continue
		}
		if !IsPanelFileName(fp.Kernel, fp.RelPath) {
			return fail(fmt.Errorf("%s: %w", fp.Key, ErrInvalidPanelName))
		}
		if err := os.MkdirAll(filepath.Dir(fp.AbsPath), 0o755); err != nil {
			return fail(fmt.Errorf("%s: %w", fp.Key, err))
		}
		if err := writeFile(fp.AbsPath, fp.Content); err != nil {
			return fail(fmt.Errorf("%s: %w", fp.Key, err))
		}
		out.Written++
		// Файл, переименованный в .obsolete, заменён свежей записью: метка лишняя.
		if fp.RemoveObsolete {
			if err := os.Remove(fp.AbsPath + obsoleteSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fail(fmt.Errorf("%s: %w", fp.Key, err))
			}
		}
	}
	// Затем перенос чужих файлов routing, возврат и перекладка config.yaml, и только
	// потом удаления: при возврате чужой routing возвращается раньше, чем уйдёт файл панели.
	if err := p.applyRoutingOps(plan.Routing); err != nil {
		return fail(err)
	}
	for _, fp := range plan.Files {
		if fp.Action != ActionDelete {
			continue
		}
		if !IsPanelFileName(fp.Kernel, fp.RelPath) {
			return fail(fmt.Errorf("%s: %w", fp.Key, ErrInvalidPanelName))
		}
		if err := os.Remove(fp.AbsPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fail(fmt.Errorf("%s: %w", fp.Key, err))
		}
	}
	for _, o := range plan.Orphans {
		if !IsPanelFileName(o.Kernel, o.RelPath) {
			return fail(fmt.Errorf("%s: %w", o.Key, ErrInvalidPanelName))
		}
		if err := os.Remove(o.AbsPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fail(fmt.Errorf("%s: %w", o.Key, err))
		}
		out.OrphansRemoved = append(out.OrphansRemoved, filepath.Base(o.RelPath))
	}
	return out, nil
}

// checkSymlinks отказывает до первой записи, если файл панели — симлинк, цель
// которого лежит за пределами корней ядер, или если его каталог (например,
// proxy_providers) — симлинк на каталог вне корней: AtomicReplaceFile следует
// симлинку и записал бы или удалил чужой файл (T-144-18). Симлинк внутри корней
// (config.yaml на профиль) допустим.
func (p *Pipeline) checkSymlinks(plan Plan) error {
	var roots []string
	for _, r := range []string{p.d.Roots.Xray, p.d.Roots.Mihomo} {
		if r == "" {
			continue
		}
		if resolved, err := filepath.EvalSymlinks(r); err == nil {
			r = resolved
		}
		roots = append(roots, filepath.Clean(r))
	}
	for _, o := range plan.Orphans {
		if !dirWithinRoots(o.AbsPath, roots) {
			return fmt.Errorf("%s: %w", o.Key, ErrSymlinkOutsideRoot)
		}
	}
	for _, fp := range plan.Files {
		if fp.Action != ActionWrite && fp.Action != ActionDelete {
			continue
		}
		if !dirWithinRoots(fp.AbsPath, roots) {
			return fmt.Errorf("%s: %w", fp.Key, ErrSymlinkOutsideRoot)
		}
		if fp.Action != ActionWrite {
			continue
		}
		fi, err := os.Lstat(fp.AbsPath)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return fmt.Errorf("%s: %w", fp.Key, err)
		}
		if fi.Mode()&os.ModeSymlink == 0 {
			continue
		}
		// Оборванный симлинк не разрешается: отказ так же, как и за корнем.
		target, err := filepath.EvalSymlinks(fp.AbsPath)
		if err != nil || !withinAnyRoot(target, roots) {
			return fmt.Errorf("%s: %w", fp.Key, ErrSymlinkOutsideRoot)
		}
	}
	return nil
}

// dirWithinRoots — каталог файла после разворачивания симлинков лежит внутри
// корней. Каталога может ещё не быть: берётся ближайший существующий предок.
func dirWithinRoots(abs string, roots []string) bool {
	dir := filepath.Dir(filepath.Clean(abs))
	for {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			return withinAnyRoot(resolved, roots)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func withinAnyRoot(path string, roots []string) bool {
	for _, r := range roots {
		if path == r || strings.HasPrefix(path, r+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

// errJournalNotCleared — файлы набора возвращены, но журнал не снят (отказ записи
// файла состояния). Журнал остаётся: RecoverJournal повторит возврат идемпотентно.
var errJournalNotCleared = errors.New("configlayer: clear journal")

// filesRestored — после rollback файлы набора на месте: либо откат прошёл
// целиком, либо не удалась только очистка журнала. Ядро в этом случае можно
// поднимать на прежних файлах.
func filesRestored(rollbackErr error) bool {
	return rollbackErr == nil || errors.Is(rollbackErr, errJournalNotCleared)
}

// rollback возвращает все файлы набора в прежнее состояние (в обратном порядке:
// новые файлы удаляются) и очищает журнал. Вызывается после сбоя записи, а
// также планом 144-07 после неудачного перезапуска. Если файл вернуть не
// удалось, журнал остаётся для повторной попытки при старте. Если файлы
// вернулись, а журнал снять не удалось, ошибка оборачивает errJournalNotCleared
// (filesRestored — true).
func (p *Pipeline) rollback(set *BackupSet) error {
	var errs []error
	// config.yaml Mihomo набор копий вернуть не может (симлинк): он возвращается
	// первым, чтобы запись файла набора не пошла сквозь симлинк в профиль панели.
	if j := p.d.Store.Snapshot().Journal; j != nil && j.BackupDir == set.Dir {
		if err := undoRoutingJournal(p.d.Roots, set, j.Routing); err != nil {
			errs = append(errs, err)
		}
	}
	for i := len(set.Meta.Files) - 1; i >= 0; i-- {
		if err := set.Restore(p.d.Roots, set.Meta.Files[i]); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("configlayer: rollback: %w", errors.Join(errs...))
	}
	err := p.d.Store.Update(func(st *State) error {
		st.Journal = nil
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: %w", errJournalNotCleared, err)
	}
	return nil
}

// ErrSymlinkOutsideRoot — файл панели оказался симлинком за пределы корней ядер.
var ErrSymlinkOutsideRoot = errors.New("файл панели — симлинк за пределами каталогов ядер")
