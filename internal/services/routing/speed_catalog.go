package routing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/shisui1511/xkeen-control-panel/internal/services"
	"github.com/shisui1511/xkeen-control-panel/internal/services/configlayer"
	"github.com/shisui1511/xkeen-control-panel/internal/services/proxyping"
	"github.com/shisui1511/xkeen-control-panel/internal/services/sources"
	"github.com/shisui1511/xkeen-control-panel/internal/services/speedtest"
)

// SpeedCatalog собирает полный безопасный каталог замера по применённому состоянию.
// Выбор в модели и установленный бинарник не делают строку доступной.
func (s *Service) SpeedCatalog() (speedtest.Catalog, error) {
	st, err := s.d.Layer.ReadState()
	if err != nil {
		return speedtest.EmptyCatalog(), err
	}
	installed := s.d.Installed()
	view, err := s.d.Sources.SpeedCatalog(appliedInput(st), installed)
	if err != nil {
		return speedtest.EmptyCatalog(), err
	}
	var active services.ActiveKernelState
	if s.d.KernelState != nil {
		active = s.d.KernelState()
	}
	groups, err := parseGroups(st.Applied[GroupsSection])
	if err != nil {
		return speedtest.EmptyCatalog(), err
	}
	union := make([]sources.CatalogNode, 0, len(view.Nodes))
	byRef := make(map[string]sources.CatalogNode, len(view.Nodes))
	for _, n := range view.Nodes {
		cn := sources.CatalogNode{Source: n.SourceID, SourceName: n.SourceName, Ref: n.Ref, Display: n.Display, Node: n.Node}
		union = append(union, cn)
		byRef[n.Ref] = cn
	}
	selected := manualSelection(groups.Items, union, byRef, liveSelection(st.Live))
	membership := groupMembership(groups.Items, union)
	generation := speedGeneration(st, active)

	out := speedtest.EmptyCatalog()
	out.Sources = make([]speedtest.CatalogSource, 0, len(view.Sources))
	for _, src := range view.Sources {
		out.Sources = append(out.Sources, speedtest.CatalogSource{ID: src.ID, Name: src.Name, Enabled: src.Enabled})
	}
	out.Groups = make([]speedtest.CatalogGroup, 0, len(groups.Items))
	for _, g := range groups.Items {
		out.Groups = append(out.Groups, speedtest.CatalogGroup{ID: g.ID, Name: g.Name, Mode: string(g.Mode)})
	}
	out.Nodes = make([]speedtest.CatalogNode, 0, len(view.Nodes))
	for _, n := range view.Nodes {
		groupsOf := membership[n.Ref]
		if groupsOf == nil {
			groupsOf = []string{}
		}
		out.Nodes = append(out.Nodes, speedtest.CatalogNode{
			Ref: n.Ref, SourceID: n.SourceID, SourceName: n.SourceName, Display: n.Display,
			Protocol: n.Protocol, Fingerprint: proxyping.Fingerprint(n.Node), Groups: groupsOf,
			Availability: s.speedAvailability(n, selected[n.Ref], generation, installed, active, st),
		})
	}
	return out, nil
}

func manualSelection(items []Group, union []sources.CatalogNode, byRef map[string]sources.CatalogNode, live map[string]string) map[string]bool {
	index := make(map[string]Group, len(items))
	for _, g := range items {
		index[g.ID] = g
	}
	avail := func(member string) bool {
		switch {
		case member == memberDirect || member == memberReject:
			return true
		case strings.HasPrefix(member, memberNode):
			_, ok := byRef[strings.TrimPrefix(member, memberNode)]
			return ok
		case strings.HasPrefix(member, memberGroup):
			_, ok := index[strings.TrimPrefix(member, memberGroup)]
			return ok
		default:
			return false
		}
	}
	selected := map[string]bool{}
	for _, g := range items {
		if g.Mode != ModeManual {
			continue
		}
		if ref := followManual(g, index, union, items, live, avail); ref != "" {
			selected[ref] = true
		}
	}
	return selected
}

func followManual(g Group, index map[string]Group, union []sources.CatalogNode, items []Group, live map[string]string, avail func(string) bool) string {
	seen := map[string]bool{}
	for g.Mode == ModeManual && !seen[g.ID] {
		seen[g.ID] = true
		current := effectiveSelection(g, live[g.ID], avail, nodeRefs(Resolve(g, union, items).Nodes)...)
		switch {
		case strings.HasPrefix(current, memberNode):
			return strings.TrimPrefix(current, memberNode)
		case strings.HasPrefix(current, memberGroup):
			next, ok := index[strings.TrimPrefix(current, memberGroup)]
			if !ok {
				return ""
			}
			g = next
		default:
			return ""
		}
	}
	return ""
}

func groupMembership(items []Group, union []sources.CatalogNode) map[string][]string {
	out := map[string][]string{}
	for _, g := range items {
		seen := map[string]bool{}
		for _, n := range Resolve(g, union, items).Nodes {
			if seen[n.Ref] {
				continue
			}
			seen[n.Ref] = true
			out[n.Ref] = append(out[n.Ref], g.ID)
		}
	}
	return out
}

func speedGeneration(st configlayer.StateView, active services.ActiveKernelState) string {
	h := sha256.New()
	write := func(parts ...string) {
		for _, p := range parts {
			_, _ = h.Write([]byte(p))
			_, _ = h.Write([]byte{0})
		}
	}
	write(string(st.Applied[GroupsSection]), string(st.Live[LiveKeySelection]))
	write(strings.Join(active.Running, ","), active.Kernel)
	if active.Conflict {
		write("conflict")
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Service) speedAvailability(n sources.SpeedNode, selected bool, generation string, installed configlayer.InstalledKernels, active services.ActiveKernelState, st configlayer.StateView) speedtest.Availability {
	if !n.XrayOK && !n.MihomoOK {
		return speedtest.Availability{Reason: speedtest.ReasonUnsupported}
	}
	kernel, installedOK := chooseSpeedKernel(n, installed, active)
	base := speedtest.Availability{Kernel: kernel, RouteGeneration: generation}
	if !installedOK {
		base.Reason = speedtest.ReasonNeedXray
		if kernel == configlayer.KernelMihomo {
			base.Reason = speedtest.ReasonNeedMihomo
		}
		base.RouteGeneration = ""
		return base
	}
	if !kernelProcessUp(active, kernel) {
		base.Reason = speedtest.ReasonKernelStopped
		return base
	}
	panel := speedPanel(st, installed, kernel)
	if active.Conflict || !panel {
		base.Reason = speedtest.ReasonNotActiveRoute
		if selected {
			base.Reason = speedtest.ReasonRouteUnverified
		}
		return base
	}
	var adapter speedtest.Adapter
	switch kernel {
	case configlayer.KernelXray:
		adapter = s.XraySpeedAdapter()
	case configlayer.KernelMihomo:
		adapter = s.MihomoSpeedAdapter()
	default:
		base.Reason = speedtest.ReasonAdapterUnverified
		return base
	}
	if ast := adapter.Status(); ast.State != speedtest.Approved {
		base.Reason = ast.Reason
		if base.Reason == "" {
			base.Reason = speedtest.ReasonAdapterUnverified
		}
		return base
	}
	if !selected {
		base.Reason = speedtest.ReasonNotActiveRoute
		return base
	}
	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
	defer cancel()
	_, avail, err := adapter.Inspect(ctx, n.Ref)
	if err != nil {
		base.Reason = speedtest.ReasonRouteUnverified
		return base
	}
	if avail.Kernel == "" {
		avail.Kernel = kernel
	}
	if avail.RouteGeneration == "" {
		avail.RouteGeneration = generation
	}
	if !avail.Available && avail.Reason == "" {
		avail.Reason = speedtest.ReasonRouteUnverified
	}
	return avail
}

func chooseSpeedKernel(n sources.SpeedNode, installed configlayer.InstalledKernels, active services.ActiveKernelState) (string, bool) {
	running := ""
	if !active.Conflict {
		running = active.Kernel
	}
	supports := func(kernel string) bool {
		switch kernel {
		case configlayer.KernelXray:
			return n.XrayOK
		case configlayer.KernelMihomo:
			return n.MihomoOK
		default:
			return false
		}
	}
	installedOf := func(kernel string) bool {
		switch kernel {
		case configlayer.KernelXray:
			return installed.Xray
		case configlayer.KernelMihomo:
			return installed.Mihomo
		default:
			return false
		}
	}
	if supports(running) {
		return running, installedOf(running)
	}
	for _, name := range active.Running {
		if supports(name) && installedOf(name) {
			return name, true
		}
	}
	switch {
	case n.XrayOK && !n.MihomoOK:
		return configlayer.KernelXray, installed.Xray
	case n.MihomoOK && !n.XrayOK:
		return configlayer.KernelMihomo, installed.Mihomo
	case installed.Xray:
		return configlayer.KernelXray, true
	case installed.Mihomo:
		return configlayer.KernelMihomo, true
	case active.Kernel == configlayer.KernelMihomo:
		return configlayer.KernelMihomo, false
	default:
		return configlayer.KernelXray, false
	}
}

func kernelProcessUp(active services.ActiveKernelState, kernel string) bool {
	for _, name := range active.Running {
		if name == kernel {
			return true
		}
	}
	return false
}

func speedPanel(st configlayer.StateView, installed configlayer.InstalledKernels, kernel string) bool {
	desired := configlayer.DesiredRouting(st.Applied)
	switch kernel {
	case configlayer.KernelXray:
		return installed.Xray && st.Routing.XrayTaken && desired.ManagedFor(kernel)
	case configlayer.KernelMihomo:
		return installed.Mihomo && st.Routing.MihomoTaken && desired.ManagedFor(kernel)
	default:
		return false
	}
}
