package configlayer

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// defaultSyncDebounce — задержка коалесцирующей фоновой досинхронизации файла
// состояния (scheduleSync): серия быстрых выборов узла сливается в один fsync
// и не конкурирует с bbolt cache.db Mihomo сразу после PUT /proxies.
const defaultSyncDebounce = 1500 * time.Millisecond

// ErrDraftConflict — правка черновика сделана на устаревшей ревизии.
var ErrDraftConflict = errors.New("configlayer: draft revision conflict")

// ErrInvalidSection — недопустимое имя секции черновика.
var ErrInvalidSection = errors.New("configlayer: invalid section name")

// ErrUnknownNotice — неизвестный идентификатор уведомления.
var ErrUnknownNotice = errors.New("configlayer: unknown notice id")

// sectionNameRE — допустимое имя секции черновика.
var sectionNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

// Store — хранилище состояния слоя: структура в памяти под мьютексом и
// JSON-файл в каталоге данных панели.
//
// Мутации применённого состояния, манифеста, журнала, живых данных и уведомлений
// идут по схеме «копия → запись на диск с fsync → подмена в памяти», поэтому
// ошибка записи не оставляет в памяти изменений, которых нет на диске. Правки
// черновика (EditDraft, EditDraftBatch, ResetDraft) меняют состояние в памяти
// сразу, а файл пишется в фоне без fsync (flushLoop): ответ на правку не ждёт
// диск. На флешке роутера под чужой записью запись файла ждёт её — fsync до
// фиксации журнала ext4, подмена переименованием до записи прежней версии файла,
// стоящей в очереди устройства за чужими данными, — это десятки секунд. Запись
// без fsync держится на том, что ext4 с auto_da_alloc (по умолчанию) сбрасывает
// данные файла, подменяющего другой переименованием, раньше самого
// переименования; на другой ФС или с noauto_da_alloc после обрыва питания возможен
// пустой файл. Поэтому, когда незаписанных правок не осталось, файл
// досинхронизируется fsync в отдельной горутине (scheduleSync), не задерживая
// правки: окно риска — только от правки до конца этого fsync. При обрыве питания в
// этом окне теряются последние правки черновика; следующая синхронная запись
// включает и их.
//
// Файл читается (или создаётся) лениво, при первом обращении включённого слоя
// (Load): выключенный слой ничего не читает и не пишет (FND-01). Пока состояние
// не загружено, мутации отказывают ошибкой загрузки, а чтение отдаёт пустое
// состояние, поэтому незагруженное состояние не затирает файл.
type Store struct {
	mu     sync.RWMutex
	path   string
	st     State
	loaded bool
	broker *Broker
	// now — источник времени для имён копий состояния; в тестах подменяется.
	now func() time.Time

	// ver — версия состояния в памяти: растёт с каждой подменой st (под mu).
	ver uint64
	// flushing — идёт фоновая запись правок черновика (под mu); flushDone
	// сигналит её конец (L — &mu).
	flushing  bool
	flushDone *sync.Cond
	// wmu упорядочивает записи файла; written — версия, лежащая в файле
	// (меняется под wmu): запись версии старше записанной пропускается.
	// synced — версия, гарантированно сброшенная на диск через f.Sync() /
	// AtomicWriteFile (IN-02).
	wmu     sync.Mutex
	written atomic.Uint64
	synced  atomic.Uint64
	// syncMu защищает отложенную досинхронизацию файла (scheduleSync):
	// коалесцирующий таймер syncTimer (1500 мс), прерываемый в FlushSync/FlushNoSync.
	syncMu       sync.Mutex
	syncDone     *sync.Cond
	syncTimer    *time.Timer
	syncRunning  bool
	syncWanted   bool
	syncDebounce time.Duration

	// describers — описатели строк изменений черновика (D-12): из них
	// считается число неприменённых изменений. Наполняется слоем до Start.
	describers describeRegistry
}

// NewStore создаёт хранилище, не обращаясь к диску: файл состояния читается или
// создаётся при первом Load (или первом чтении и мутации). broker может быть nil.
func NewStore(dataDir string, broker *Broker) *Store {
	s := &Store{
		path:         filepath.Join(dataDir, StateFileName),
		broker:       broker,
		now:          time.Now,
		syncDebounce: defaultSyncDebounce,
	}
	s.flushDone = sync.NewCond(&s.mu)
	s.syncDone = sync.NewCond(&s.syncMu)
	return s
}

// Load загружает состояние с диска, если оно ещё не загружено (читает файл или
// создаёт пустой). Повторный вызов после успеха ничего не делает.
func (s *Store) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadLocked()
}

// loadLocked — Load под замком записи.
func (s *Store) loadLocked() error {
	if s.loaded {
		return nil
	}
	st, err := s.readFile()
	if err != nil {
		return err
	}
	s.commitLocked(st)
	s.loaded = true
	s.markWrittenLocked()
	s.advanceSynced(s.ver)
	return nil
}

// Invalidate сбрасывает состояние в памяти, не трогая диск: следующее обращение
// включённого слоя прочитает файл заново. Нужен выключенному слою после
// восстановления снимка панели; незаписанные правки черновика отбрасываются.
func (s *Store) Invalidate() {
	s.mu.Lock()
	s.markWrittenLocked()
	s.advanceSynced(s.ver)
	s.st, s.loaded = State{}, false
	s.mu.Unlock()
}

// Flush дожидается фоновой записи правок черновика до текущей версии на момент
// вызова (IN-01): последующие правки черновика не задерживают ожидание бесконечно.
func (s *Store) Flush() {
	s.mu.Lock()
	target := s.ver
	for s.flushing && s.written.Load() < target {
		s.flushDone.Wait()
	}
	s.mu.Unlock()
}

// prevPath — путь резервной предыдущей валидной версии файла состояния (IN-03).
func (s *Store) prevPath() string { return s.path + ".prev" }

// readPrevFile читает предыдущую валидную версию состояния из state.json.prev.
func (s *Store) readPrevFile() (State, bool) {
	data, err := os.ReadFile(s.prevPath())
	if err != nil || len(data) == 0 {
		return State{}, false
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil || st.SchemaVersion != SchemaVersion {
		return State{}, false
	}
	st.normalize()
	return st, true
}

// readFile читает файл состояния; если файла нет — создаёт пустое состояние.
//
// При повреждении JSON или нулевой версии (обрыв питания до отложенного fsync)
// сначала пробует восстановиться из валидного state.json.prev (IN-03). Файл с
// чужим schema_version или при нечитаемости обоих файлов не разбирается: его
// байты копируются в backup/config-layer/state, после чего создаётся пустое
// состояние с уведомлением schema_reset (D-08). Миграций нет.
func (s *Store) readFile() (State, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		st := emptyState()
		if err := s.writeRaw(st, true, false); err != nil {
			return State{}, err
		}
		if err := syncParentDir(s.path); err != nil {
			return State{}, err
		}
		return st, nil
	}
	if err != nil {
		return State{}, fmt.Errorf("configlayer: read state: %w", err)
	}

	var st State
	unmarshalErr := json.Unmarshal(data, &st)
	if unmarshalErr != nil || st.SchemaVersion <= 0 {
		if prev, ok := s.readPrevFile(); ok {
			log.Printf("[configlayer] файл состояния %s повреждён, восстановление из %s", StateFileName, filepath.Base(s.prevPath()))
			if err := s.writeRaw(prev, true, false); err != nil {
				return State{}, err
			}
			if err := syncParentDir(s.path); err != nil {
				return State{}, err
			}
			return prev, nil
		}
		return s.resetState(data)
	}
	if st.SchemaVersion != SchemaVersion {
		return s.resetState(data)
	}
	st.normalize()
	return st, nil
}

// resetState сохраняет исходные байты файла состояния в каталоге копий и
// записывает пустое состояние. Если копию сделать не удалось, возвращается
// ошибка и прежний файл остаётся нетронутым: байты старого состояния не
// теряются.
func (s *Store) resetState(original []byte) (State, error) {
	backupPath, err := s.backupOriginal(original)
	if err != nil {
		return State{}, err
	}
	st := emptyState()
	st.Notices.SchemaReset = true
	st.Notices.SchemaResetBackup = backupPath
	if err := s.writeRaw(st, true, false); err != nil {
		return State{}, err
	}
	if err := syncParentDir(s.path); err != nil {
		return State{}, err
	}
	_ = os.Remove(s.prevPath())
	return st, nil
}

// backupOriginal пишет копию state.<unix>.json (0600) в каталог 0700. Если файл
// с таким именем уже есть (два сброса в одну секунду), добавляется суффикс.
func (s *Store) backupOriginal(original []byte) (string, error) {
	dir := filepath.Join(filepath.Dir(s.path), "backup", "config-layer", "state")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("configlayer: create state backup dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("configlayer: chmod state backup dir: %w", err)
	}

	unix := s.now().Unix()
	path := filepath.Join(dir, fmt.Sprintf("state.%d.json", unix))
	for n := 1; ; n++ {
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			break
		} else if err != nil {
			return "", fmt.Errorf("configlayer: check state backup: %w", err)
		}
		path = filepath.Join(dir, fmt.Sprintf("state.%d.%d.json", unix, n))
	}
	if err := utils.AtomicWriteFile(path, original, 0o600); err != nil {
		return "", fmt.Errorf("configlayer: write state backup: %w", err)
	}
	return path, nil
}

// persist записывает next — следующую версию состояния — на диск (права 0600) с
// fsync. Вызывается под mu до подмены; после успеха вызывающий делает
// commitLocked(next). next включает и незаписанные фоном правки черновика.
func (s *Store) persist(next State) error {
	return s.writeVersion(next, s.ver+1, true)
}

// persistNoSync записывает next на диск без fsync (права 0600). Вызывается под
// mu до подмены; вызывающий ставит scheduleSync() после снятия mu.
func (s *Store) persistNoSync(next State) error {
	return s.writeVersion(next, s.ver+1, false)
}

// commitLocked подменяет состояние в памяти и поднимает версию (под mu).
func (s *Store) commitLocked(next State) {
	s.st = next
	s.ver++
}

// markWrittenLocked отмечает, что файл соответствует версии в памяти (под mu):
// дожидается текущей фоновой записи, а незаписанные версии пропускаются.
func (s *Store) markWrittenLocked() {
	s.wmu.Lock()
	s.written.Store(s.ver)
	s.wmu.Unlock()
	s.flushDone.Broadcast()
}

// advanceSynced монотонно поднимает счётчик синхронизированной версии до ver.
func (s *Store) advanceSynced(ver uint64) {
	for {
		cur := s.synced.Load()
		if cur >= ver {
			return
		}
		if s.synced.CompareAndSwap(cur, ver) {
			return
		}
	}
}

// scheduleFlushLocked запускает фоновую запись правок черновика, если она ещё
// не идёт (под mu).
func (s *Store) scheduleFlushLocked() {
	if s.flushing {
		return
	}
	s.flushing = true
	go s.flushLoop()
}

// flushLoop пишет в файл последнюю версию состояния без fsync
// (utils.AtomicWriteFileNoSync), пока в памяти есть незаписанные правки. Ошибка
// записи логируется: правки остаются в памяти, их запишет повтор по более новой
// версии, следующая правка черновика или синхронная запись (FlushSync при
// остановке).
func (s *Store) flushLoop() {
	wrote := false
	for {
		s.mu.Lock()
		if wrote {
			s.flushDone.Broadcast()
		}
		ver := s.ver
		if !s.loaded || s.written.Load() >= ver {
			s.flushing = false
			s.flushDone.Broadcast()
			s.mu.Unlock()
			if wrote {
				s.scheduleSync()
			}
			return
		}
		st := s.st.clone()
		s.mu.Unlock()

		if err := s.writeVersion(st, ver, false); err != nil {
			log.Printf("[configlayer] правка черновика не записана на диск: %v", err)
			s.mu.Lock()
			// Правка, пришедшая во время неудачной записи, не запускала новую
			// горутину (flushing был true): без повтора её никто не записал бы.
			// Повтор идёт только по новой версии, поэтому постоянный сбой диска
			// не крутит цикл вхолостую.
			if s.ver != ver {
				s.mu.Unlock()
				continue
			}
			s.flushing = false
			s.flushDone.Broadcast()
			s.mu.Unlock()
			if wrote {
				s.scheduleSync()
			}
			return
		}
		wrote = true
	}
}

// scheduleSync планирует коалесцирующую фоновую досинхронизацию файла состояния
// (fsync) через syncDebounce (1500 мс): повторные вызовы за окно сбрасывают
// таймер, снимая конкуренцию с записью cache.db (bbolt) Mihomo после PUT /proxies.
// Таймер прерывается немедленно в FlushSync() и FlushNoSync().
func (s *Store) scheduleSync() {
	if w := s.written.Load(); w > 0 && s.synced.Load() >= w {
		return
	}
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if w := s.written.Load(); w > 0 && s.synced.Load() >= w {
		return
	}
	s.syncWanted = true
	if s.syncRunning {
		return
	}
	delay := s.syncDebounce
	if delay <= 0 {
		delay = defaultSyncDebounce
	}
	if s.syncTimer != nil {
		s.syncTimer.Reset(delay)
		return
	}
	s.syncTimer = time.AfterFunc(delay, s.runScheduledSync)
}

// cancelScheduledSync отменяет ожидающий таймер фоновой досинхронизации без ожидания
// уже запущенного fsync (используется на неблокирующем пути FlushNoSync).
func (s *Store) cancelScheduledSync() {
	s.syncMu.Lock()
	if s.syncTimer != nil {
		s.syncTimer.Stop()
		s.syncTimer = nil
	}
	s.syncWanted = false
	s.syncMu.Unlock()
}

// cancelAndWaitScheduledSync отменяет таймер debounce и дожидается завершения
// активной горутины runScheduledSync, чтобы после FlushSync / Layer.Stop не
// оставалось фоновых обращений к файлу состояния.
func (s *Store) cancelAndWaitScheduledSync() {
	s.syncMu.Lock()
	if s.syncTimer != nil {
		s.syncTimer.Stop()
		s.syncTimer = nil
	}
	s.syncWanted = false
	for s.syncRunning && s.syncDone != nil {
		s.syncDone.Wait()
	}
	s.syncMu.Unlock()
}

// runScheduledSync выполняет фоновый fsync файла состояния по истечении debounce.
func (s *Store) runScheduledSync() {
	s.syncMu.Lock()
	if !s.syncWanted {
		s.syncTimer = nil
		s.syncMu.Unlock()
		return
	}
	s.syncTimer = nil
	s.syncWanted = false
	s.syncRunning = true
	s.syncMu.Unlock()

	if err := s.syncCurrentFile(); err != nil {
		log.Printf("[configlayer] fsync файла состояния: %v", err)
	}

	s.syncMu.Lock()
	s.syncRunning = false
	if s.syncDone != nil {
		s.syncDone.Broadcast()
	}
	if s.syncWanted && s.syncTimer == nil {
		if w := s.written.Load(); w == 0 || s.synced.Load() < w {
			delay := s.syncDebounce
			if delay <= 0 {
				delay = defaultSyncDebounce
			}
			s.syncTimer = time.AfterFunc(delay, s.runScheduledSync)
		} else {
			s.syncWanted = false
		}
	}
	s.syncMu.Unlock()
}

// syncCurrentFile сбрасывает на диск текущий файл состояния без удержания wmu.
// ver захватывается до os.Open: после атомарного переименования inode файла
// соответствует версии >= ver, поэтому advanceSynced(ver) безопасен.
func (s *Store) syncCurrentFile() error {
	ver := s.written.Load()
	if ver == 0 || s.synced.Load() >= ver {
		return nil
	}
	if err := syncFileAndDir(s.path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	s.advanceSynced(ver)
	return nil
}

// syncFileAtLeast гарантирует, что версия на диске >= target прошла реальный
// f.Sync() и синхронизацию родительского каталога (под wmu).
func (s *Store) syncFileAtLeast(target uint64) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if s.synced.Load() >= target {
		return nil
	}
	return s.syncCurrentFileLocked()
}

// syncCurrentFileLocked выполняет f.Sync() текущего файла состояния и каталога
// под wmu, обновляя s.synced до s.written.
func (s *Store) syncCurrentFileLocked() error {
	ver := s.written.Load()
	if err := syncFileAndDir(s.path); err != nil {
		return fmt.Errorf("configlayer: sync state: %w", err)
	}
	s.advanceSynced(ver)
	return nil
}

// syncFileAndDir выполняет fsync файла и его родительского каталога.
func syncFileAndDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	return syncParentDir(path)
}

// syncParentDir синхронизирует родительский каталог файла, чтобы атомарное
// переименование зафиксировалось на диске; на ФС без fsync каталогов (EINVAL/EROFS)
// возвращает nil.
func syncParentDir(filePath string) error {
	dir, err := os.Open(filepath.Dir(filePath))
	if err != nil {
		return err
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	if syncErr != nil {
		if errors.Is(syncErr, syscall.EINVAL) || errors.Is(syncErr, syscall.EROFS) {
			return nil
		}
		return syncErr
	}
	return closeErr
}

// FlushSync дожидается фоновой записи, прерывает отложенный debounce и
// гарантирует, что версия на момент вызова записана на диск и прошла физический
// f.Sync() (s.synced >= target, IN-02).
func (s *Store) FlushSync() error {
	s.Flush()
	s.cancelAndWaitScheduledSync()
	s.mu.Lock()
	if !s.loaded {
		s.mu.Unlock()
		return nil
	}
	target := s.ver
	needWrite := s.written.Load() < target
	needSync := s.synced.Load() < target
	if !needWrite && !needSync {
		s.mu.Unlock()
		return nil
	}
	var st State
	if needWrite {
		st = s.st.clone()
	}
	s.mu.Unlock()
	if needWrite {
		return s.writeVersion(st, target, true)
	}
	return s.syncFileAtLeast(target)
}

// FlushNoSync дожидается фоновой записи, прерывает отложенный debounce и, если
// в файле осталась версия старше памяти, пишет текущее состояние атомарно без
// fsync (utils.AtomicWriteFileNoSync). Используется при остановке слоя (WR-01).
func (s *Store) FlushNoSync() error {
	s.Flush()
	s.cancelScheduledSync()
	s.mu.Lock()
	if !s.loaded || s.written.Load() >= s.ver {
		s.mu.Unlock()
		return nil
	}
	st, ver := s.st.clone(), s.ver
	s.mu.Unlock()
	return s.writeVersion(st, ver, false)
}

// writeVersion пишет st версии ver, если в файле нет версии новее. При
// syncWrite=true и уже записанной без fsync версии >= ver доводит физический
// fsync (IN-02).
func (s *Store) writeVersion(st State, ver uint64, syncWrite bool) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if s.written.Load() >= ver {
		if !syncWrite || s.synced.Load() >= ver {
			return nil
		}
		return s.syncCurrentFileLocked()
	}
	if err := s.writeRaw(st, syncWrite, s.shouldPreservePrevLocked()); err != nil {
		return err
	}
	s.written.Store(ver)
	if syncWrite {
		if err := syncParentDir(s.path); err != nil {
			return fmt.Errorf("configlayer: sync state dir: %w", err)
		}
		s.advanceSynced(ver)
	}
	return nil
}

// shouldPreservePrevLocked разрешает обновлять state.json.prev текущим s.path,
// только если текущий файл уже прошёл физический fsync либо резервная копия ещё
// не создана (чтобы серия быстрых UpdateNoSync не затёрла единственную
// гарантированно синхронизированную копию на диске). Вызывается под s.wmu.
func (s *Store) shouldPreservePrevLocked() bool {
	w := s.written.Load()
	if w == 0 || s.synced.Load() >= w {
		return true
	}
	_, err := os.Lstat(s.prevPath())
	return errors.Is(err, os.ErrNotExist)
}

// savePrev сохраняет текущую валидную версию файла состояния в state.json.prev
// (0600) перед атомарной подменой основного файла (IN-03). Предпочитает
// мгновенный hardlink старого inode без копирования данных и без лишнего fsync;
// на ФС без hardlink или при отличающихся правах делает атомарную копию.
func (s *Store) savePrev(writeFile func(path string, data []byte, perm os.FileMode) error) {
	fi, err := os.Lstat(s.path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return
	}
	prev := s.prevPath()
	if fi.Mode().Perm() == 0o600 {
		tmpPrev := prev + ".tmp"
		_ = os.Remove(tmpPrev)
		if err := os.Link(s.path, tmpPrev); err == nil {
			if err := os.Rename(tmpPrev, prev); err == nil {
				return
			}
			_ = os.Remove(tmpPrev)
		}
	}
	cur, err := os.ReadFile(s.path)
	if err != nil || len(cur) == 0 {
		return
	}
	if err := writeFile(prev, cur, 0o600); err != nil {
		log.Printf("[configlayer] не удалось сохранить резервную копию %s: %v", filepath.Base(prev), err)
	}
}

func (s *Store) writeRaw(st State, syncWrite, preservePrev bool) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("configlayer: encode state: %w", err)
	}
	writeFile := utils.AtomicWriteFileNoSync
	if syncWrite {
		writeFile = utils.AtomicWriteFile
	}
	if preservePrev {
		s.savePrev(writeFile)
	}
	if err := writeFile(s.path, data, 0o600); err != nil {
		return fmt.Errorf("configlayer: write state: %w", err)
	}
	return nil
}

// Version возвращает монотонную версию состояния в памяти (0, если состояние не
// загружено).
func (s *Store) Version() uint64 {
	s.mu.RLock()
	var v uint64
	if s.loaded {
		v = s.ver
	}
	s.mu.RUnlock()
	return v
}

// SnapshotWithVersion возвращает глубокую копию текущего состояния и его версию.
func (s *Store) SnapshotWithVersion() (State, uint64) {
	var out State
	var ver uint64
	s.read(func(st State) {
		out = st.clone()
		if s.loaded {
			ver = s.ver
		}
	})
	return out, ver
}

// Snapshot возвращает глубокую копию текущего состояния.
func (s *Store) Snapshot() State {
	var out State
	s.read(func(st State) { out = st.clone() })
	return out
}

// DraftRevision возвращает текущую ревизию черновика.
func (s *Store) DraftRevision() int64 {
	var rev int64
	s.read(func(st State) { rev = st.DraftRevision })
	return rev
}

// DraftChanges возвращает число неприменённых изменений черновика — строк
// изменений по сущностям (D-12).
func (s *Store) DraftChanges() int {
	var n int
	s.read(func(st State) { n = s.changeCount(st) })
	return n
}

// read выполняет fn над состоянием под замком, загрузив его при необходимости.
// Если загрузить не удалось, fn получает пустое состояние (мутации в этом случае
// отказывают ошибкой загрузки и файл не затирают).
func (s *Store) read(fn func(st State)) {
	s.mu.RLock()
	if s.loaded {
		fn(s.st)
		s.mu.RUnlock()
		return
	}
	s.mu.RUnlock()

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		fn(emptyState())
		return
	}
	fn(s.st)
}

// draftDirty сообщает, отличается ли черновик от применённого состояния: ключ
// есть только с одной стороны или значения не равны. Для булевых проверок
// «черновик открыт»; число изменений — changeCount.
func draftDirty(st State) bool {
	for k, d := range st.Draft {
		a, ok := st.Applied[k]
		if !ok || !SectionEqual(d, a) {
			return true
		}
	}
	for k := range st.Applied {
		if _, ok := st.Draft[k]; !ok {
			return true
		}
	}
	return false
}

// changeRows — строки изменений черновика st по описателям хранилища.
// Описатели чистые и без замков слоя, поэтому вызов допустим под mu.
func (s *Store) changeRows(st State) []ChangeRow {
	return s.describers.rows(st)
}

// changeCount — число строк изменений черновика st (поле draft_changes):
// больше нуля тогда и только тогда, когда черновик отличается от применённого.
func (s *Store) changeCount(st State) int {
	if !draftDirty(st) {
		return 0
	}
	return len(s.changeRows(st))
}

// addDescriber подключает описатель строк изменений; занятый ID — ошибка.
func (s *Store) addDescriber(d Describer) error {
	if d == nil {
		return errors.New("configlayer: описатель не задан")
	}
	if s.describers.has(d.ID()) {
		return fmt.Errorf("configlayer: описатель %q уже зарегистрирован", d.ID())
	}
	s.describers.add(d)
	return nil
}

// hasDescriber сообщает, занят ли идентификатор описателя.
func (s *Store) hasDescriber(id string) bool { return s.describers.has(id) }

func (s *Store) draftEventOf(st State) DraftEvent {
	return DraftEvent{DraftRevision: st.DraftRevision, DraftChanges: s.changeCount(st)}
}

// EditDraft меняет секцию черновика, если baseRev совпадает с текущей
// ревизией (сравнить и записать). Значение nil или JSON null удаляет секцию.
// При конфликте возвращается ErrDraftConflict, состояние и файл не меняются,
// событие не публикуется.
func (s *Store) EditDraft(baseRev int64, section string, value json.RawMessage) (DraftEvent, error) {
	if !sectionNameRE.MatchString(section) {
		return DraftEvent{}, fmt.Errorf("%w: %q", ErrInvalidSection, section)
	}

	s.mu.Lock()
	if err := s.loadLocked(); err != nil {
		s.mu.Unlock()
		return DraftEvent{}, err
	}
	if baseRev != s.st.DraftRevision {
		s.mu.Unlock()
		return DraftEvent{}, ErrDraftConflict
	}

	next := s.st.clone()
	if len(value) == 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		delete(next.Draft, section)
	} else {
		compact, err := compactRaw(value)
		if err != nil {
			s.mu.Unlock()
			return DraftEvent{}, fmt.Errorf("configlayer: section value is not valid JSON: %w", err)
		}
		next.Draft[section] = compact
	}
	next.DraftRevision++

	s.commitLocked(next)
	s.scheduleFlushLocked()
	ev := s.draftEventOf(next)
	s.mu.Unlock()

	s.broker.Publish(Event{Type: EventDraft, Data: ev})
	return ev, nil
}

// EditDraftBatch атомарно меняет несколько секций черновика и, при live != nil,
// живые данные слоя под одной проверкой ревизии: один файл, одна запись,
// ревизия +1, одно событие draft. Значение nil или JSON null удаляет секцию.
// Конфликт ревизии, недопустимое имя секции, невалидный JSON или ошибка
// live-функции — ничего не записано, состояние и файл прежние, события нет.
// live получает глубокую копию Live и меняет её на месте.
func (s *Store) EditDraftBatch(baseRev int64, sections map[string]json.RawMessage, live func(live Sections) error) (DraftEvent, error) {
	for name := range sections {
		if !sectionNameRE.MatchString(name) {
			return DraftEvent{}, fmt.Errorf("%w: %q", ErrInvalidSection, name)
		}
	}

	s.mu.Lock()
	if err := s.loadLocked(); err != nil {
		s.mu.Unlock()
		return DraftEvent{}, err
	}
	if baseRev != s.st.DraftRevision {
		s.mu.Unlock()
		return DraftEvent{}, ErrDraftConflict
	}

	next := s.st.clone()
	for name, value := range sections {
		if len(value) == 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			delete(next.Draft, name)
			continue
		}
		compact, err := compactRaw(value)
		if err != nil {
			s.mu.Unlock()
			return DraftEvent{}, fmt.Errorf("configlayer: section %q value is not valid JSON: %w", name, err)
		}
		next.Draft[name] = compact
	}
	if live != nil {
		if next.Live == nil {
			next.Live = Sections{}
		}
		if err := live(next.Live); err != nil {
			s.mu.Unlock()
			return DraftEvent{}, err
		}
	}
	next.DraftRevision++

	s.commitLocked(next)
	s.scheduleFlushLocked()
	ev := s.draftEventOf(next)
	s.mu.Unlock()

	s.broker.Publish(Event{Type: EventDraft, Data: ev})
	return ev, nil
}

// EditDraftBatchSnapshot атомарно применяет батч секций и удалений (clear) под
// проверкой expectRev и возвращает под тем же замком s.mu глубокую копию
// состояния сразу после правки. Используется ApplyEdit, чтобы конвейер запускался
// строго по своему атомарному снимку без подмешивания параллельных правок.
func (s *Store) EditDraftBatchSnapshot(expectRev int64, sections map[string]json.RawMessage, clear []string) (DraftEvent, *State, error) {
	for name := range sections {
		if !sectionNameRE.MatchString(name) {
			return DraftEvent{}, nil, fmt.Errorf("%w: %q", ErrInvalidSection, name)
		}
	}
	for _, name := range clear {
		if !sectionNameRE.MatchString(name) {
			return DraftEvent{}, nil, fmt.Errorf("%w: %q", ErrInvalidSection, name)
		}
	}

	s.mu.Lock()
	if err := s.loadLocked(); err != nil {
		s.mu.Unlock()
		return DraftEvent{}, nil, err
	}
	if expectRev != s.st.DraftRevision {
		s.mu.Unlock()
		return DraftEvent{}, nil, ErrDraftConflict
	}

	next := s.st.clone()
	for name, value := range sections {
		if len(value) == 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
			delete(next.Draft, name)
			continue
		}
		compact, err := compactRaw(value)
		if err != nil {
			s.mu.Unlock()
			return DraftEvent{}, nil, fmt.Errorf("configlayer: section %q value is not valid JSON: %w", name, err)
		}
		next.Draft[name] = compact
	}
	for _, name := range clear {
		delete(next.Draft, name)
	}
	next.DraftRevision++

	s.commitLocked(next)
	s.scheduleFlushLocked()
	ev := s.draftEventOf(next)
	snap := next.clone()
	s.mu.Unlock()

	s.broker.Publish(Event{Type: EventDraft, Data: ev})
	return ev, &snap, nil
}

// SettleSection меняет секцию в применённом состоянии и в черновике одновременно, без
// проверки ревизии клиента. fn получает текущие Applied[section] и Draft[section]
// (nil, если секции нет) и возвращает новые значения; nil или JSON null удаляет
// секцию. Applied меняется всегда, Draft — только если результат отличается от
// прежнего (SectionEqual); тогда ревизия растёт на 1. Событие draft публикуется при
// любом изменении: число изменений черновика считается от Applied и меняется и тогда,
// когда изменился только Applied (ревизия при этом прежняя).
// Всё под замком хранилища, запись файла — как у EditDraftBatch. Ошибка fn или
// недопустимое имя секции — состояние прежнее. Возвращает событие draft и признак
// «черновик изменился»; без изменений Applied и Draft файл не пишется.
func (s *Store) SettleSection(section string, fn func(applied, draft json.RawMessage) (json.RawMessage, json.RawMessage, error)) (DraftEvent, bool, error) {
	if !sectionNameRE.MatchString(section) {
		return DraftEvent{}, false, fmt.Errorf("%w: %q", ErrInvalidSection, section)
	}

	s.mu.Lock()
	if err := s.loadLocked(); err != nil {
		s.mu.Unlock()
		return DraftEvent{}, false, err
	}

	next := s.st.clone()
	oldApplied, hadApplied := next.Applied[section]
	oldDraft, hadDraft := next.Draft[section]
	newApplied, newDraft, err := fn(cloneRaw(oldApplied), cloneRaw(oldDraft))
	if err != nil {
		s.mu.Unlock()
		return DraftEvent{}, false, err
	}
	appliedChanged, err := settleValue(next.Applied, section, newApplied, oldApplied, hadApplied)
	if err != nil {
		s.mu.Unlock()
		return DraftEvent{}, false, err
	}
	draftChanged, err := settleValue(next.Draft, section, newDraft, oldDraft, hadDraft)
	if err != nil {
		s.mu.Unlock()
		return DraftEvent{}, false, err
	}
	if !appliedChanged && !draftChanged {
		ev := s.draftEventOf(s.st)
		s.mu.Unlock()
		return ev, false, nil
	}
	if draftChanged {
		next.DraftRevision++
	}

	s.commitLocked(next)
	s.scheduleFlushLocked()
	ev := s.draftEventOf(next)
	s.mu.Unlock()

	s.broker.Publish(Event{Type: EventDraft, Data: ev})
	return ev, draftChanged, nil
}

// settleValue записывает значение секции в sections и сообщает, изменилось ли оно:
// nil или JSON null удаляет секцию; значение, равное прежнему (SectionEqual), и
// удаление отсутствующей секции изменением не считаются.
func settleValue(sections Sections, name string, value, old json.RawMessage, had bool) (bool, error) {
	if len(value) == 0 || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		if !had {
			return false, nil
		}
		delete(sections, name)
		return true, nil
	}
	compact, err := compactRaw(value)
	if err != nil {
		return false, fmt.Errorf("configlayer: section %q value is not valid JSON: %w", name, err)
	}
	if had && SectionEqual(old, compact) {
		return false, nil
	}
	sections[name] = compact
	return true, nil
}

// ResetDraft сбрасывает черновик к применённому состоянию, если baseRev
// совпадает с текущей ревизией. Ревизия растёт, публикуется событие draft.
func (s *Store) ResetDraft(baseRev int64) (DraftEvent, error) {
	s.mu.Lock()
	if err := s.loadLocked(); err != nil {
		s.mu.Unlock()
		return DraftEvent{}, err
	}
	if baseRev != s.st.DraftRevision {
		s.mu.Unlock()
		return DraftEvent{}, ErrDraftConflict
	}

	next := s.st.clone()
	next.Draft = next.Applied.Clone()
	next.DraftRevision++

	s.commitLocked(next)
	s.scheduleFlushLocked()
	ev := s.draftEventOf(next)
	s.mu.Unlock()

	s.broker.Publish(Event{Type: EventDraft, Data: ev})
	return ev, nil
}

// Update применяет fn к глубокой копии состояния и сохраняет копию с fsync.
// Если fn вернула ошибку или запись на диск не удалась, состояние в памяти и
// файл не меняются. Событий Update не публикует: их рассылает вызывающий конвейер.
func (s *Store) Update(fn func(st *State) error) error {
	return s.update(fn, true)
}

// UpdateNoSync — Update без ожидания fsync: записывает файл через
// AtomicWriteFileNoSync и планирует отложенную досинхронизацию scheduleSync().
// Используется на горячем пути выбора узла (TriggerSelect).
func (s *Store) UpdateNoSync(fn func(st *State) error) error {
	return s.update(fn, false)
}

func (s *Store) update(fn func(st *State) error, syncWrite bool) error {
	// Синхронная запись берёт wmu под mu, а фоновая держит wmu всю запись (на
	// флешке десятки секунд): дождаться её без mu, иначе правки и чтения встанут
	// за этой записью. Окно остаётся только для правки, пришедшей после ожидания.
	s.Flush()
	s.mu.Lock()
	if err := s.loadLocked(); err != nil {
		s.mu.Unlock()
		return err
	}

	next := s.st.clone()
	if err := fn(&next); err != nil {
		s.mu.Unlock()
		return err
	}
	next.normalize()
	var err error
	if syncWrite {
		err = s.persist(next)
	} else {
		err = s.persistNoSync(next)
	}
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.commitLocked(next)
	s.mu.Unlock()
	if !syncWrite {
		s.scheduleSync()
	}
	return nil
}

// DismissNotice закрывает уведомление и сохраняет состояние. Допустимые id:
// "schema_reset", "recovered_from_journal" и "journal_recovery_failed".
func (s *Store) DismissNotice(id string) error {
	s.Flush() // без mu: см. Update
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.loadLocked(); err != nil {
		return err
	}

	next := s.st.clone()
	switch id {
	case "schema_reset":
		next.Notices.SchemaReset = false
		next.Notices.SchemaResetBackup = ""
	case "recovered_from_journal":
		next.Notices.RecoveredFromJournal = false
	case "journal_recovery_failed":
		next.Notices.JournalRecoveryFailed = false
	default:
		return fmt.Errorf("%w: %q", ErrUnknownNotice, id)
	}
	if err := s.persist(next); err != nil {
		return err
	}
	s.commitLocked(next)
	return nil
}

// ReplaceExternally выполняет fn, которая подменяет файл состояния снаружи
// (восстановление снимка панели), удерживая замок хранилища, и затем перечитывает
// файл. Правки черновика, закрытие уведомлений и записи конвейера в это время
// ждут, поэтому не успевают переписать восстановленный файл состоянием из памяти
// (WR-10). Перечитывание идёт и после ошибки fn: файл мог измениться частично.
// Возвращает ошибку fn и ошибку перечитывания по отдельности. fn не должна
// обращаться к самому хранилищу (замок не реентерабелен).
func (s *Store) ReplaceExternally(fn func() error) (fnErr, reloadErr error) {
	s.Flush() // без mu: см. Update
	s.mu.Lock()
	defer s.mu.Unlock()
	// Фоновая запись черновика не должна лечь поверх подменённого файла: wmu
	// держится, пока идёт fn, а незаписанные версии отбрасываются.
	s.wmu.Lock()
	fnErr = fn()
	s.written.Store(s.ver)
	s.wmu.Unlock()
	st, err := s.readFile()
	if err != nil {
		// Загруженное состояние больше не соответствует файлу: сбрасываем кэш,
		// следующее обращение прочитает файл заново.
		s.st, s.loaded = State{}, false
		return fnErr, err
	}
	s.commitLocked(st)
	s.loaded = true
	s.markWrittenLocked()
	s.advanceSynced(s.ver)
	return fnErr, nil
}
