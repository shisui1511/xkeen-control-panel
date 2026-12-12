package speedtest

import (
	"context"
	"net"
)

const (
	ScopeNode  = "node"
	ScopeGroup = "group"
	ScopeAll   = "all"

	ReasonKernelStopped          = "kernel_stopped"
	ReasonNotActiveRoute         = "not_active_route"
	ReasonRouteUnverified        = "route_unverified"
	ReasonQuotaUnverified        = "quota_unverified"
	ReasonAdapterUnverified      = "adapter_unverified"
	ReasonMeasurementPathMissing = "measurement_path_missing"
	ReasonUnsupported            = "unsupported"
	ReasonNeedXray               = "need_xray"
	ReasonNeedMihomo             = "need_mihomo"
)

// Availability — серверная доступность строки каталога.
// Available остаётся ложным, пока отдельная проверка не подтвердит маршрут,
// отделение от квот и адаптер. Установленный бинарник и выбор в модели этого не делают.
type Availability struct {
	Available       bool   `json:"available"`
	Reason          string `json:"reason,omitempty"`
	Kernel          string `json:"kernel,omitempty"`
	RouteGeneration string `json:"route_generation,omitempty"`
}

// CatalogSource — источник в каталоге замера, включая выключенный.
type CatalogSource struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

// CatalogGroup — группа применённой маршрутизации без состава узлов.
type CatalogGroup struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Mode string `json:"mode"`
}

// CatalogNode — безопасная строка узла. Секреты, сырой текст и учётные данные сюда не входят.
type CatalogNode struct {
	Ref          string       `json:"ref"`
	SourceID     string       `json:"source_id"`
	SourceName   string       `json:"source_name"`
	Display      string       `json:"display"`
	Protocol     string       `json:"protocol"`
	Fingerprint  string       `json:"fingerprint"`
	Groups       []string     `json:"groups"`
	Availability Availability `json:"availability"`
}

// Catalog — полный список источников, групп и узлов.
type Catalog struct {
	Sources []CatalogSource `json:"sources"`
	Groups  []CatalogGroup  `json:"groups"`
	Nodes   []CatalogNode   `json:"nodes"`
}

// EmptyCatalog возвращает пустые списки, а не null в JSON.
func EmptyCatalog() Catalog {
	return Catalog{
		Sources: []CatalogSource{},
		Groups:  []CatalogGroup{},
		Nodes:   []CatalogNode{},
	}
}

// RouteEvidence — факты живого процесса и применённого маршрута.
// Сами по себе они не подтверждают передачу замера.
type RouteEvidence struct {
	PID         int    `json:"pid,omitempty"`
	StartTime   string `json:"start_time,omitempty"`
	Version     string `json:"version,omitempty"`
	Generation  string `json:"generation,omitempty"`
	Ref         string `json:"ref,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Kernel      string `json:"kernel,omitempty"`
	Route       string `json:"route,omitempty"`
	Attribution string `json:"attribution,omitempty"`
	// QuotaExcluded — поток доказан отделённым от квот до агрегации.
	// Без этого признака расход узла не помечается исключением.
	QuotaExcluded bool `json:"quota_excluded,omitempty"`
}

// Adapter проверяет и открывает защищённый путь одного ядра.
// Реализацию передаёт сборка процесса, чтобы каталог не зависел от маршрутизации.
type Adapter interface {
	Status() AdapterStatus
	Inspect(ctx context.Context, ref string) (RouteEvidence, Availability, error)
	Open(ctx context.Context, ref string) (RouteLease, error)
}

// RouteLease — владение одного замера. Monitor завершается при смене маршрута.
// DialContext открывает соединение только этого владения в том же процессе ядра.
// Close освобождает только это владение и не останавливает рабочее ядро.
type RouteLease interface {
	Monitor(ctx context.Context) error
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
	Close() error
}

// UnavailableError — отказ узлового замера с серверной причиной и без сети.
type UnavailableError struct{ Reason string }

func (e *UnavailableError) Error() string {
	if e == nil || e.Reason == "" {
		return ReasonAdapterUnverified
	}
	return e.Reason
}
