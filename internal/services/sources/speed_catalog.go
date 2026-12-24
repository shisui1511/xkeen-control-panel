package sources

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/shisui1511/xkeen-control-panel/internal/nodes"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
)

// SpeedSource — источник полного каталога замера, в том числе выключенный.
type SpeedSource struct {
	ID      string
	Name    string
	Enabled bool
}

// SpeedNode — узел до фильтра поддержки. Node остаётся внутри сервиса источников
// и в ответ API не сериализуется.
type SpeedNode struct {
	Ref        string
	SourceID   string
	SourceName string
	Display    string
	Protocol   string
	Node       nodes.Node
	XrayOK     bool
	MihomoOK   bool
}

// SpeedView — неизменяемый снимок источников и узлов для каталога замера.
type SpeedView struct {
	Sources []SpeedSource
	Nodes   []SpeedNode
}

// SpeedCatalog читает те же секции, снимки и исключения, что и каталог файлов,
// но не отбрасывает выключенный источник и узел, который ядро не выражает.
// Ничего не записывает. Повтор одного ref схлопывается.
func (s *Service) SpeedCatalog(in configlayer.Input, installed configlayer.InstalledKernels) (SpeedView, error) {
	caps := s.caps(installed)
	capsJSON, err := json.Marshal(caps)
	if err != nil {
		return SpeedView{}, err
	}
	names := make([]string, 0, len(in.Sections))
	for name := range in.Sections {
		if _, ok := sourceID(name); ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)

	parts := []string{"speed-catalog", fmt.Sprint(in.Mode), fmt.Sprint(installed.Xray), fmt.Sprint(installed.Mihomo), string(capsJSON),
		string(in.Live[LiveKeyCandidates]), string(in.Live[LiveKeyCandidatePrints])}
	for _, name := range names {
		id, _ := sourceID(name)
		parts = append(parts, name, string(in.Sections[name]), string(liveOf(in, id)))
	}
	key := hash(parts...)
	if m, ok := s.memoGet(key); ok && m.speed != nil {
		return cloneSpeed(*m.speed), nil
	}

	var (
		view   SpeedView
		live   LiveSources
		cands  Candidates
		loaded bool
		seen   = map[string]bool{}
	)
	for _, name := range names {
		id, _ := sourceID(name)
		raw := in.Sections[name]
		src := SpeedSource{ID: id}
		switch kindOf(raw) {
		case KindMy:
			if id != MySourceID {
				continue
			}
			cfg, err := parseMy(raw)
			if err != nil {
				return SpeedView{}, err
			}
			src.Enabled = cfg.Enabled
		case KindSubscription:
			cfg, err := parseSubscription(raw)
			if err != nil {
				return SpeedView{}, err
			}
			src.Name, src.Enabled = cfg.Name, cfg.Enabled
			if !loaded {
				if live, err = readLive(in.Live); err != nil {
					return SpeedView{}, err
				}
				if cands, err = readCandidates(in.Live, in.Sections); err != nil {
					return SpeedView{}, err
				}
				loaded = true
			}
		default:
			continue
		}
		view.Sources = append(view.Sources, src)
		for _, kernel := range []string{kernelXray, kernelMihomo} {
			list, err := s.speedNodes(in.Mode, kernel, id, raw, live, cands)
			if err != nil {
				return SpeedView{}, err
			}
			for _, k := range list {
				if seen[k.ref] {
					continue
				}
				seen[k.ref] = true
				view.Nodes = append(view.Nodes, SpeedNode{
					Ref: k.ref, SourceID: id, SourceName: src.Name, Display: k.display, Protocol: k.protocol,
					Node: k.node, XrayOK: nodes.Support(k.node, kernelXray, caps).OK, MihomoOK: nodes.Support(k.node, kernelMihomo, caps).OK,
				})
			}
		}
	}
	if view.Sources == nil {
		view.Sources = []SpeedSource{}
	}
	if view.Nodes == nil {
		view.Nodes = []SpeedNode{}
	}
	s.memoPut(key, memoFile{speed: &view})
	return cloneSpeed(view), nil
}

type speedKeyed struct {
	ref, display, protocol string
	node                   nodes.Node
}

// speedNodes — узлы источника для одного снимка ядра без фильтра поддержки.
// Выключенный источник тоже разбирается. Исключение по имени остаётся тем же.
func (s *Service) speedNodes(mode configlayer.SourceKind, kernel, id string, raw json.RawMessage, live LiveSources, cands Candidates) ([]speedKeyed, error) {
	var keyed []keyedNode
	switch kindOf(raw) {
	case KindMy:
		if id != MySourceID {
			return nil, nil
		}
		cfg, err := parseMy(raw)
		if err != nil {
			return nil, err
		}
		keyed = s.myNodes(cfg)
	case KindSubscription:
		cfg, err := parseSubscription(raw)
		if err != nil {
			return nil, err
		}
		ref := subscriptionRef(mode, kernel, id, live, cands)
		if ref == nil {
			return nil, nil
		}
		list, err := s.blobs.get(ref.Hash)
		if err != nil {
			return nil, fmt.Errorf("источник %s, ядро %s: %w", id, kernel, err)
		}
		keyed = s.subscriptionNodes(id, list, cfg.Exclude)
	default:
		return nil, nil
	}
	out := make([]speedKeyed, 0, len(keyed))
	for _, k := range keyed {
		out = append(out, speedKeyed{
			ref: nodes.Ref(id, k.id8), display: k.name, protocol: strings.ToLower(strings.TrimSpace(k.node.DisplayProtocol())), node: k.node,
		})
	}
	return out, nil
}

func cloneSpeed(v SpeedView) SpeedView {
	v.Sources = append([]SpeedSource(nil), v.Sources...)
	v.Nodes = append([]SpeedNode(nil), v.Nodes...)
	return v
}
