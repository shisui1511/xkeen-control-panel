package utils

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
)

// Счётчики синхронных записей (AtomicWriteFile и обёртки над ним): число вызовов
// fsync временного файла и их суммарное время. AtomicWriteFileNoSync и фоновые
// fsync других пакетов сюда не входят.
var (
	syncCount atomic.Int64
	syncNanos atomic.Int64
)

// SyncStats возвращает число fsync синхронных записей процесса и их суммарное
// время с запуска. Значения накопительные и общие для процесса (без сброса):
// разность снимков до и после отрезка показывает, сколько процесс за этот отрезок
// ждал записи на носитель в своих синхронных записях. На каждую запись ничего не
// журналируется — только два атомарных сложения.
func SyncStats() (int64, time.Duration) {
	return syncCount.Load(), time.Duration(syncNanos.Load())
}

// resolveSymlinkTarget возвращает путь, по которому должна произойти запись.
//
// os.Rename заменяет симлинк обычным файлом, а на роутере config.yaml Mihomo
// часто является симлинком на активный профиль (profiles/default.yaml). Запись
// «в лоб» тихо отвязывает механизм профилей, поэтому существующий симлинк
// разыменовывается и запись идёт в его цель.
//
// Если симлинк указывает на еще не существующий файл (битый симлинк), функция
// возвращает разрешенный путь цели, благодаря чему запись создает целевой файл,
// сохраняя исходный симлинк.
func resolveSymlinkTarget(path string) string {
	curr := filepath.Clean(path)
	for i := 0; i < 255; i++ {
		info, err := os.Lstat(curr)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			return curr
		}
		target, err := os.Readlink(curr)
		if err != nil {
			return curr
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(curr), target)
		}
		curr = filepath.Clean(target)
	}
	return curr
}

// AtomicWriteFile writes data to a temporary file and then renames it to the target path.
// This prevents file corruption if the process or system crashes during write.
// Callers are responsible for validating the path via PathValidator before calling this function.
//
// If path is an existing symlink, the write goes to its target so the link itself survives.
func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	return atomicWrite(path, data, perm, true)
}

// AtomicWriteFileNoSync — AtomicWriteFile без fsync: вызов не ждёт записи на
// носитель. После обрыва питания прежнее или новое содержимое целиком гарантирует
// не режим data=ordered, а эвристика auto_da_alloc в ext4 (раздел Entware на
// роутере): данные файла, подменяющего другой переименованием, записываются
// раньше самого переименования. На другой ФС или с noauto_da_alloc возможен файл
// нулевой длины, поэтому вызывающий, которому важна сохранность, досинхронизирует
// файл позже сам. fsync ждёт фиксации журнала, а она — записи всех данных,
// выделенных в той же транзакции: на USB-флешке роутера под нагрузкой это десятки
// секунд. Для частых правок, потеря последней из которых при обрыве питания
// допустима, fsync не нужен.
func AtomicWriteFileNoSync(path string, data []byte, perm os.FileMode) error {
	return atomicWrite(path, data, perm, false)
}

func atomicWrite(path string, data []byte, perm os.FileMode, sync bool) error {
	return AtomicWriteFileWithCommit(path, data, perm, sync, os.Rename)
}

// AtomicWriteFileWithCommit записывает data во временный файл atomic-* в каталоге
// целевого пути (разыменовывая симлинк), при syncFile выполняет fsync, закрывает
// файл, выставляет права perm и вызывает commit(tmpPath, targetPath) без удержания
// внешних блокировок на время записи/fsync. Если commit вернул ошибку или не
// переименовал tmpPath, временный файл гарантированно удаляется в defer.
func AtomicWriteFileWithCommit(path string, data []byte, perm os.FileMode, syncFile bool, commit func(tmpPath, targetPath string) error) error {
	if commit == nil {
		commit = os.Rename
	}
	// Sanitize path to prevent directory traversal (CWE-22).
	path = filepath.Clean(path)
	targetPath := resolveSymlinkTarget(path)
	dir := filepath.Dir(targetPath)
	// Ensure directory exists
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}

	// Create temporary file in same directory as target
	tmpFile, err := os.CreateTemp(dir, "atomic-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)

	// Write data
	if _, err := tmpFile.Write(data); err != nil {
		tmpFile.Close()
		return err
	}

	// Sync to disk
	if syncFile {
		syncStart := time.Now()
		err := tmpFile.Sync()
		syncNanos.Add(int64(time.Since(syncStart)))
		syncCount.Add(1)
		if err != nil {
			tmpFile.Close()
			return err
		}
	}

	if err := tmpFile.Close(); err != nil {
		return err
	}

	// Set permissions
	if err := os.Chmod(tmpPath, perm); err != nil {
		return err
	}

	// Commit (usually atomic rename to resolved target path)
	return commit(tmpPath, targetPath)
}

// AtomicReplaceFile atomically replaces the content of an existing file.
// Symlinks are followed (a config.yaml pointing at a profile stays a
// symlink) and the current permissions are kept, so files holding secrets
// with 0600 are not widened. A missing file is created with 0644.
func AtomicReplaceFile(path string, data []byte) error {
	perm := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		perm = st.Mode().Perm()
	}
	return AtomicWriteFile(path, data, perm)
}

// AtomicReplaceFileNoSync — AtomicReplaceFile без fsync: сохраняет права и
// следует симлинку, но не ждёт фиксации журнала на носителе. Используется на
// горячем пути выбора узла (TriggerSelect).
func AtomicReplaceFileNoSync(path string, data []byte) error {
	perm := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		perm = st.Mode().Perm()
	}
	return AtomicWriteFileNoSync(path, data, perm)
}
