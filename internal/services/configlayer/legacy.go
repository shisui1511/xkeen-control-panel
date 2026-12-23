package configlayer

import (
	"errors"
	"log"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/utils"
)

var (
	ErrLegacyState           = errors.New("не удалось сохранить закрытие окна старого слоя")
	ErrLegacyCleanValidation = errors.New("configlayer: legacy clean validation failed")
	ErrLegacyCleanRollback   = errors.New("configlayer: legacy clean rollback failed")
	ErrLegacyCleanRestart    = errors.New("configlayer: legacy clean restart failed")
	ErrLegacyCleanEmpty      = errors.New("configlayer: legacy clean nothing to clean")
	ErrLegacyCleanCanceled   = errors.New("configlayer: legacy clean canceled")
	ErrLegacyCleanMarker     = errors.New("configlayer: legacy clean marker invalid")
)

// LegacyResetState хранит серверное закрытие окна в прежней схеме состояния.
type LegacyResetState struct {
	ClosedAt time.Time `json:"closed_at"`
}

// MarkLegacyClosed быстро обновляет состояние закрытия окна в памяти под s.mu,
// атомарно пишет файл без fsync вне s.mu (AtomicWriteFileNoSync) и запускает
// фоновый scheduleSync(), чтобы POST /api/configlayer/legacy/close не зависал
// на застое носителя сразу после старта панели.
func (s *Store) MarkLegacyClosed(now time.Time) (bool, error) {
	s.mu.Lock()
	if err := s.loadLocked(); err != nil {
		s.mu.Unlock()
		return false, err
	}
	if s.st.Legacy != nil {
		s.mu.Unlock()
		return false, nil
	}
	next := s.st.clone()
	next.Legacy = &LegacyResetState{ClosedAt: now.UTC()}
	s.commitLocked(next)
	ver := s.ver
	s.mu.Unlock()

	if err := s.writeVersion(next, ver, utils.AtomicWriteFileNoSync); err != nil {
		s.mu.Lock()
		if s.ver == ver {
			s.st.Legacy = nil
		}
		s.mu.Unlock()
		return false, err
	}
	s.scheduleSync()
	return true, nil
}

// LegacyArchive — доступ к приватным данным, подключаемый при сборке панели.
// Status читает только метаданные. URLs вызывается исключительно для GET legacy.
type LegacyArchive interface {
	Status() LegacySummary
	URLs() ([]string, error)
	ForgetURLs() error
}

func (l *Layer) legacySummary(closed bool) LegacySummary {
	if l.opts.LegacyArchive == nil {
		return LegacySummary{}
	}
	summary := l.opts.LegacyArchive.Status()
	if closed {
		summary.Pending, summary.URLsAvailable = false, false
	}
	return summary
}

// MarkLegacyClosed сохраняет признак и после этого убирает временный список.
// При ошибке уборки признак уже надёжен, а следующий запрос или сверка повторит её.
func (l *Layer) MarkLegacyClosed() (LegacySummary, error) {
	l.legacyMu.Lock()
	defer l.legacyMu.Unlock()
	closed := l.store.Snapshot().Legacy != nil
	summary := l.legacySummary(closed)
	if !summary.Pending && !closed {
		return summary, nil
	}
	changed, err := l.store.MarkLegacyClosed(l.opts.Now())
	if err != nil {
		// Ошибка чтения или записи состояния может содержать данные декодера.
		return LegacySummary{}, ErrLegacyState
	}
	if l.opts.LegacyArchive != nil {
		if err := l.opts.LegacyArchive.ForgetURLs(); err != nil {
			log.Print("[configlayer] список адресов старых подписок пока не удалён")
		}
	}
	summary.Pending, summary.URLsAvailable = false, false
	if changed {
		l.PublishLegacy()
	}
	return summary, nil
}

// Legacy показывает адреса только пока окно ожидает закрытия.
func (l *Layer) Legacy() LegacyView {
	l.legacyMu.Lock()
	defer l.legacyMu.Unlock()
	summary := l.legacySummary(l.store.Snapshot().Legacy != nil)
	view := LegacyView{LegacySummary: summary, URLs: []string{}}
	if summary.Pending && summary.URLsAvailable {
		urls, err := l.opts.LegacyArchive.URLs()
		if err != nil {
			view.URLsAvailable = false
		} else {
			view.URLs = urls
		}
	}
	return view
}

// PublishLegacy передаёт только сигнал перечитать окно.
func (l *Layer) PublishLegacy() {
	l.broker.Publish(Event{Type: EventLegacy, Data: LegacyEvent{Seq: l.legacySeq.Add(1)}})
}

func (l *Layer) retryLegacyURLCleanup() {
	if l.opts.LegacyArchive != nil && l.store.Snapshot().Legacy != nil {
		_ = l.opts.LegacyArchive.ForgetURLs()
	}
}
