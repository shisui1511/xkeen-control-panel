package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

// sessionsFileName — имя файла сессий внутри DataDir панели.
// storeSchemaVersion — версия JSON-схемы sessions.json; файл с версией выше
// той, что понимает бинарник, отбрасывается целиком (см. loadSessions),
// без паники и без блокировки старта.
// lastSeenFlushInterval — период фонового сброса накопленной активности
// (last_seen) на диск (Task 3); используется тем же тикер-паттерном, что
// cleanupSessions/cleanupRateLimiter.
const (
	sessionsFileName      = "sessions.json"
	rateLimitFileName     = "ratelimit.json"
	storeSchemaVersion    = 1
	lastSeenFlushInterval = 5 * time.Minute
)

// sessionFile — корневая структура data_dir/sessions.json.
type sessionFile struct {
	SchemaVersion       int                `json:"schema_version"`
	PasswordFingerprint string             `json:"password_fingerprint"`
	Sessions            []persistedSession `json:"sessions"`
}

// persistedSession — сериализуемое представление Session. Сырые Token/CSRF
// здесь никогда не появляются (D-01/D-02) — только их SHA-256.
type persistedSession struct {
	ID         string    `json:"id"`
	TokenHash  string    `json:"token_hash"`
	CSRFHash   string    `json:"csrf_hash"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeen   time.Time `json:"last_seen"`
	RememberMe bool      `json:"remember_me"`
	UserAgent  string    `json:"user_agent"`
	IP         string    `json:"ip"`
}

// rateLimitFile — корневая структура data_dir/ratelimit.json (D-04):
// счётчики неудачных попыток входа и активные блокировки, чтобы
// заблокированный IP оставался заблокированным после рестарта процесса.
type rateLimitFile struct {
	SchemaVersion int                `json:"schema_version"`
	Attempts      []persistedAttempt `json:"attempts"`
}

// persistedAttempt — сериализуемое представление LoginAttempts для одного IP.
type persistedAttempt struct {
	IP          string    `json:"ip"`
	Count       int       `json:"count"`
	LastAttempt time.Time `json:"last_attempt"`
	LockedUntil time.Time `json:"locked_until"`
}

// fileStore персистирует сессии в {DataDir}/sessions.json.
//
// Путь собирается из фиксированного имени файла (sessionsFileName) внутри
// DataDir, который приходит из config.json панели, а не из пользовательского
// ввода запроса — поэтому utils.PathValidator здесь не требуется, тот же
// паттерн, что уже применяют kernel.go/snapshots.go для собственных путей
// панели внутри DataDir.
type fileStore struct {
	dir string
	// mu сериализует обычные фоновые записи с fsync. При финальной записи
	// остановки (noSync) берётся через TryLock, чтобы застрявший в fsync
	// persistLoop не блокировал сохранение актуального снимка (WR-02).
	mu sync.Mutex
	// renameMu сериализует только финальную проверку актуальности (closed,
	// noSync, монотонный seq) и os.Rename: никогда не удерживается на fsync.
	renameMu sync.Mutex
	closed   atomic.Bool
	// sessionsSeq — номер последнего записанного снимка сессий.
	sessionsSeq atomic.Uint64
	// rateLimitSeq — номер последнего записанного снимка rate-limiter;
	// rateLimitGen выдаёт монотонный номер каждой попытке записи.
	rateLimitSeq atomic.Uint64
	rateLimitGen atomic.Uint64
	writes       atomic.Int64
	// noSync — записи без fsync (finalWrites, остановка панели).
	noSync atomic.Bool
}

// advanceSeq монотонно сдвигает счётчик вперёд до seq через CAS-цикл.
func advanceSeq(dst *atomic.Uint64, seq uint64) {
	for {
		cur := dst.Load()
		if seq <= cur {
			return
		}
		if dst.CompareAndSwap(cur, seq) {
			return
		}
	}
}

// newFileStore возвращает nil при пустом dir — это режим «только память»,
// используемый юнит-тестами AuthService, которым персистентность не нужна.
// Все методы fileStore безопасны для вызова на nil-получателе.
func newFileStore(dir string) *fileStore {
	if dir == "" {
		return nil
	}
	return &fileStore{dir: dir}
}

// finalWrites переводит хранилище на запись без fsync: последние записи перед
// выходом процесса (AuthService.Stop). Новый процесс панели читает файлы из кэша
// страниц, а fsync под идущей записью на флешку ждёт фиксации журнала ext4
// десятки секунд — дольше, чем init-скрипт ждёт выхода. Подмена файла остаётся
// атомарной (utils.AtomicWriteFileNoSync).
func (s *fileStore) finalWrites() {
	if s == nil {
		return
	}
	s.noSync.Store(true)
}

func (s *fileStore) path() string {
	return filepath.Join(s.dir, sessionsFileName)
}

func (s *fileStore) rateLimitPath() string {
	return filepath.Join(s.dir, rateLimitFileName)
}

// loadRateLimit читает ratelimit.json и возвращает восстановленные счётчики
// попыток входа. Отсутствующий файл, битый JSON или неподдерживаемый
// schema_version — пустой набор без паники и без блокировки старта (тот же
// инвариант, что и loadSessions).
func (s *fileStore) loadRateLimit() map[string]LoginAttempts {
	if s == nil {
		return nil
	}

	data, err := os.ReadFile(s.rateLimitPath())
	if err != nil {
		return nil
	}

	var rf rateLimitFile
	if err := json.Unmarshal(data, &rf); err != nil {
		log.Printf("[auth] ratelimit.json ignored: invalid JSON: %v", err)
		return nil
	}
	if rf.SchemaVersion < 1 || rf.SchemaVersion > storeSchemaVersion {
		log.Printf("[auth] ratelimit.json ignored: unsupported schema_version %d", rf.SchemaVersion)
		return nil
	}

	out := make(map[string]LoginAttempts, len(rf.Attempts))
	for _, p := range rf.Attempts {
		out[p.IP] = LoginAttempts{Count: p.Count, LastAttempt: p.LastAttempt, LockedUntil: p.LockedUntil}
	}
	return out
}

// saveRateLimit пишет снимок счётчиков попыток входа атомарно с правами
// 0600. No-op после close() — не пишет на диск после Stop(). nil/пустой
// attempts даёт пустой файл (используется ResetPersistedAuthState и
// ReloadPasswordHash). При finalWrites (noSync) использует TryLock, чтобы
// не ждать фоновый fsync (WR-02), а renameMu отсекает устаревший rename.
func (s *fileStore) saveRateLimit(attempts map[string]LoginAttempts) error {
	if s == nil || s.closed.Load() {
		return nil
	}

	syncWrite := !s.noSync.Load()
	if syncWrite {
		s.mu.Lock()
		defer s.mu.Unlock()
	} else if s.mu.TryLock() {
		defer s.mu.Unlock()
	}
	if s.closed.Load() {
		return nil
	}

	seq := s.rateLimitGen.Add(1)
	rf := rateLimitFile{
		SchemaVersion: storeSchemaVersion,
		Attempts:      make([]persistedAttempt, 0, len(attempts)),
	}
	for ip, la := range attempts {
		rf.Attempts = append(rf.Attempts, persistedAttempt{
			IP:          ip,
			Count:       la.Count,
			LastAttempt: la.LastAttempt,
			LockedUntil: la.LockedUntil,
		})
	}

	data, err := json.MarshalIndent(rf, "", "  ")
	if err != nil {
		return err
	}
	return utils.AtomicWriteFileWithCommit(s.rateLimitPath(), data, 0600, syncWrite, func(tmpPath, targetPath string) error {
		s.renameMu.Lock()
		defer s.renameMu.Unlock()
		if s.closed.Load() {
			return nil
		}
		if syncWrite && s.noSync.Load() {
			return nil
		}
		if seq <= s.rateLimitSeq.Load() {
			return nil
		}
		if err := os.Rename(tmpPath, targetPath); err != nil {
			return err
		}
		advanceSeq(&s.rateLimitSeq, seq)
		s.writes.Add(1)
		return nil
	})
}

// loadSessions читает sessions.json и возвращает восстановленные сессии.
// Отсутствующий файл, битый JSON, неподдерживаемый schema_version или
// несовпадение fingerprint пароля (сменили пароль, пока панель стояла) —
// все эти случаи дают пустой набор без паники и без блокировки старта.
func (s *fileStore) loadSessions(fingerprint string) []*Session {
	if s == nil {
		return nil
	}

	data, err := os.ReadFile(s.path())
	if err != nil {
		return nil
	}

	var sf sessionFile
	if err := json.Unmarshal(data, &sf); err != nil {
		log.Printf("[auth] sessions.json ignored: invalid JSON: %v", err)
		return nil
	}
	if sf.SchemaVersion < 1 || sf.SchemaVersion > storeSchemaVersion {
		log.Printf("[auth] sessions.json ignored: unsupported schema_version %d", sf.SchemaVersion)
		return nil
	}
	if sf.PasswordFingerprint != fingerprint {
		log.Printf("[auth] sessions discarded: password changed while panel was stopped")
		return nil
	}

	sessions := make([]*Session, 0, len(sf.Sessions))
	for _, p := range sf.Sessions {
		sessions = append(sessions, &Session{
			ID:         p.ID,
			TokenHash:  p.TokenHash,
			CSRFHash:   p.CSRFHash,
			CreatedAt:  p.CreatedAt,
			LastSeen:   p.LastSeen,
			RememberMe: p.RememberMe,
			UserAgent:  p.UserAgent,
			IP:         p.IP,
		})
	}
	return sessions
}

// saveSessions пишет снимок сессий атомарно (tmp+rename) с правами 0600.
// No-op после close() — не пишет на диск после Stop().
//
// seq — номер снимка (AuthService.snapshotSessionsLocked). Фоновая запись при
// входе может дойти до renameMu позже финальной noSync-записи или удаления:
// снимок с номером не больше уже записанного (sessionsSeq), либо фоновый
// fsync после finalWrites, пропускается без переименования (WR-02), а его
// временный файл удаляется в defer AtomicWriteFileWithCommit.
func (s *fileStore) isStaleSessionSeq(seq uint64) bool {
	return seq != 0 && seq <= s.sessionsSeq.Load()
}

func buildSessionFile(fingerprint string, sessions []*Session) sessionFile {
	sf := sessionFile{
		SchemaVersion:       storeSchemaVersion,
		PasswordFingerprint: fingerprint,
		Sessions:            make([]persistedSession, 0, len(sessions)),
	}
	for _, sess := range sessions {
		sf.Sessions = append(sf.Sessions, persistedSession{
			ID:         sess.ID,
			TokenHash:  sess.TokenHash,
			CSRFHash:   sess.CSRFHash,
			CreatedAt:  sess.CreatedAt,
			LastSeen:   sess.LastSeen,
			RememberMe: sess.RememberMe,
			UserAgent:  sess.UserAgent,
			IP:         sess.IP,
		})
	}
	return sf
}

func (s *fileStore) commitSessionsFile(tmpPath, targetPath string, syncWrite bool, seq uint64) error {
	s.renameMu.Lock()
	defer s.renameMu.Unlock()
	if s.closed.Load() || (syncWrite && s.noSync.Load()) || s.isStaleSessionSeq(seq) {
		return nil
	}
	if err := os.Rename(tmpPath, targetPath); err != nil {
		return err
	}
	if seq != 0 {
		advanceSeq(&s.sessionsSeq, seq)
	}
	s.writes.Add(1)
	return nil
}

func (s *fileStore) saveSessions(fingerprint string, sessions []*Session, seq uint64) error {
	if s == nil || s.closed.Load() || s.isStaleSessionSeq(seq) {
		return nil
	}

	syncWrite := !s.noSync.Load()
	if syncWrite {
		s.mu.Lock()
		defer s.mu.Unlock()
	} else if s.mu.TryLock() {
		defer s.mu.Unlock()
	}
	if s.closed.Load() || s.isStaleSessionSeq(seq) {
		return nil
	}

	data, err := json.MarshalIndent(buildSessionFile(fingerprint, sessions), "", "  ")
	if err != nil {
		return err
	}
	return utils.AtomicWriteFileWithCommit(s.path(), data, 0600, syncWrite, func(tmpPath, targetPath string) error {
		return s.commitSessionsFile(tmpPath, targetPath, syncWrite, seq)
	})
}

// close помечает store закрытым: последующие saveSessions/saveRateLimit
// становятся no-op. Берёт renameMu, а не mu, чтобы не блокироваться на
// застрявшем в fsync фоновом persistLoop.
func (s *fileStore) close() {
	if s == nil {
		return
	}
	s.renameMu.Lock()
	s.closed.Store(true)
	s.renameMu.Unlock()
}

// hashToken — hex(sha256(s)); используется и для session-токена, и для
// CSRF-токена (единый инвариант D-01/D-02: на диске и в structs — только хеш).
func hashToken(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// passwordFingerprint — короткий (16 символов) отпечаток bcrypt-хеша пароля,
// взятый как суффикс самого bcrypt-хеша, без дополнительного хеширования
// пароль-зависимых данных (bcrypt-хеш уже является стойким односторонним
// значением; повторное SHA-256 поверх него добавляло срабатывание CodeQL
// go/insecure-hash-algorithm-sensitive без выигрыша в безопасности). Пустой
// хеш (пароль ещё не задан) даёт пустой fingerprint. Используется для
// отбрасывания sessions.json, записанного при другом пароле (T-134-02).
func passwordFingerprint(hash string) string {
	if hash == "" {
		return ""
	}
	const n = 16
	if len(hash) <= n {
		return hash
	}
	return hash[len(hash)-n:]
}

// ResetPersistedAuthState перезаписывает sessions.json и ratelimit.json в
// dataDir пустыми файлами (schema_version валиден, содержимое пусто) — для
// CLI-сброса пароля (134-10), запускаемого не тем же процессом, что панель:
// побочные сессии и блокировки rate-limiter'а не должны пережить сброс
// пароля мимо запущенной панели. Пустой dataDir — no-op (используется, когда
// DataDir не сконфигурирован).
func ResetPersistedAuthState(dataDir string) error {
	if dataDir == "" {
		return nil
	}
	s := newFileStore(dataDir)
	if err := s.saveSessions("", nil, 0); err != nil {
		return err
	}
	return s.saveRateLimit(nil)
}
