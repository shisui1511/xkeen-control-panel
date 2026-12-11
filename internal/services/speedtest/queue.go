package speedtest

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"

	"github.com/shisui1511/xkeen-control-panel/internal/services/routerprofile"
)

const (
	// maxQueueNodes ограничивает серверный список целей одного запуска.
	maxQueueNodes = 512
	// QuotaExcluded — расход узла не входит в квоты: только после доказательства
	// до агрегации и прошедшего адаптера. Прямой замер этим значением не помечается.
	QuotaExcluded = "excluded"
)

var groupIDRE = regexp.MustCompile(`^[0-9a-f]{8}$`)

// queueTarget — одна строка плана. Клиент не присылает состав, протокол и адрес узла.
type queueTarget struct {
	Ref           string
	Direct        bool
	Eligible      bool
	Reason        string
	Fingerprint   string
	Generation    string
	Kernel        string
	ExpectedBytes uint64
}

type queuePlan struct {
	Generation    string
	Targets       []queueTarget
	ExpectedBytes uint64
}

func (p queuePlan) hasEligible() bool {
	for _, target := range p.Targets {
		if target.Eligible {
			return true
		}
	}
	return false
}

// resolveQueue собирает последовательный план по полному каталогу.
// Группа сохраняет участников этой группы, список — порядок источников.
// Повтор ссылки отбрасывается. Ожидаемый объём считают только допустимые цели,
// прямой замер ставится первым и только если его адрес задан.
// Пока адаптер ядра не передан сборкой, узел остаётся недоступным.
func resolveQueue(cat Catalog, req Request, settings Settings, limits routerprofile.Limits, adapters map[string]Adapter) (queuePlan, error) {
	if req.Scope == ScopeGroup {
		if !groupIDRE.MatchString(req.Group) || req.Node != "" {
			return queuePlan{}, ErrInvalidRequest
		}
		found := false
		for _, group := range cat.Groups {
			if group.ID == req.Group {
				found = true
				break
			}
		}
		if !found {
			return queuePlan{}, ErrUnknownGroup
		}
	} else if req.Scope != ScopeAll || req.Group != "" || req.Node != "" {
		return queuePlan{}, ErrInvalidRequest
	}

	seen := make(map[string]struct{}, len(cat.Nodes))
	nodes := make([]CatalogNode, 0, len(cat.Nodes))
	for _, node := range cat.Nodes {
		if req.Scope == ScopeGroup && !groupHas(node.Groups, req.Group) {
			continue
		}
		if node.Ref == "" {
			continue
		}
		if _, ok := seen[node.Ref]; ok {
			continue
		}
		seen[node.Ref] = struct{}{}
		nodes = append(nodes, node)
	}
	if len(nodes) > maxQueueNodes {
		return queuePlan{}, ErrInvalidRequest
	}

	per := limits.Speed.Bytes
	targets := make([]queueTarget, 0, len(nodes)+1)
	var expected uint64
	if settings.DirectURL != "" {
		targets = append(targets, queueTarget{
			Ref: Direct, Direct: true, Eligible: true, Kernel: Direct,
			Fingerprint: directFingerprint(settings.DirectURL), ExpectedBytes: per,
		})
		expected += per
	}
	for _, node := range nodes {
		target := nodeTarget(node, adapters, per)
		targets = append(targets, target)
		if target.Eligible {
			expected += target.ExpectedBytes
		}
	}
	return queuePlan{
		Generation:    queueGeneration(cat, settings, req.Scope, req.Group),
		Targets:       targets,
		ExpectedBytes: expected,
	}, nil
}

func groupHas(groups []string, id string) bool {
	for _, group := range groups {
		if group == id {
			return true
		}
	}
	return false
}

func nodeTarget(node CatalogNode, adapters map[string]Adapter, per uint64) queueTarget {
	target := queueTarget{
		Ref: node.Ref, Fingerprint: node.Fingerprint, Generation: node.Availability.RouteGeneration,
		Kernel: node.Availability.Kernel, Reason: node.Availability.Reason,
	}
	var adapter Adapter
	if adapters != nil {
		adapter = adapters[target.Kernel]
	}
	adapterReady := node.Availability.Available && target.Reason == "" && adapter != nil && adapter.Status().State == Approved
	if adapterReady {
		target.Eligible = true
		target.ExpectedBytes = per
		return target
	}
	if target.Reason == "" {
		target.Reason = ReasonAdapterUnverified
	}
	return target
}

func queueGeneration(cat Catalog, settings Settings, scope, group string) string {
	h := sha256.New()
	write := func(parts ...string) {
		for _, part := range parts {
			_, _ = h.Write([]byte(part))
			_, _ = h.Write([]byte{0})
		}
	}
	write(scope, group, settings.DirectURL, settings.NodeURL)
	for _, src := range cat.Sources {
		if src.Enabled {
			write(src.ID, src.Name, "1")
		} else {
			write(src.ID, src.Name, "0")
		}
	}
	for _, item := range cat.Groups {
		write(item.ID, item.Name, item.Mode)
	}
	for _, node := range cat.Nodes {
		flag := "0"
		if node.Availability.Available {
			flag = "1"
		}
		write(node.Ref, node.Fingerprint, node.SourceID, node.Availability.Reason, node.Availability.RouteGeneration, node.Availability.Kernel, flag)
		write(node.Groups...)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func queueRows(targets []queueTarget) []QueueRow {
	rows := make([]QueueRow, len(targets))
	for i, target := range targets {
		rows[i] = QueueRow{
			Ref: target.Ref, Status: "pending", Reason: target.Reason,
			Fingerprint: target.Fingerprint, Generation: target.Generation, Kernel: target.Kernel,
			ExpectedBytes: target.ExpectedBytes,
		}
		if target.Direct {
			rows[i].Kernel = Direct
			rows[i].QuotaAccounting = Unverified
		}
	}
	return rows
}
