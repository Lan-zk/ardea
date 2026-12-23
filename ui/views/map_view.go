package views

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// MapNode represents one concept/entity/wiki node on the Obsidian-style 2D graph.
type MapNode struct {
	Slug        string
	Title       string
	PageType    string
	TopicID     string
	WikiSlug    string
	Cluster     int
	X           float32
	Y           float32
	VX          float32
	VY          float32
	Radius      float32
	Degree      int
	InDegree    int
	OutDegree   int
	Active      bool
	Locked      bool
	Preview     bool
	IsIndex     bool
	Pinned      bool
	AnchorRatio float64
	Tags        []string
	BookID      string
	WorkID      string
}

// MapEdge connects two related MapNodes.
type MapEdge struct {
	From          string
	To            string
	Kind          string // "wikilink" | "cooccur" | "concept" | "semantic" | "hierarchy" | "skos_broader" | "skos_narrower" | "skos_related" | "edition" | "cross_book" | "mention"
	Label         string
	Weight        float32
	Bidirectional bool
}

// MapRelation mirrors a human-confirmed SKOS concept relation in curation/taxonomy.yaml.
type MapRelation struct {
	Subject  string
	Broader  []string
	Narrower []string
	Related  []string
	Source   string
}

// MapViewState holds the full graph, visible filtered graph, camera, physics, and interaction state.
type MapViewState struct {
	// Full dataset loaded from backend
	AllNodes []MapNode
	AllEdges []MapEdge

	// Multi-view datasets (concept co-occurrence, taxonomy hierarchy, works/mentions).
	Mode                string // "concept" | "taxonomy" | "works"
	ConceptNodes        []MapNode
	ConceptEdges        []MapEdge
	TaxonomyNodes       []MapNode
	TaxonomyEdges       []MapEdge
	WorksNodes          []MapNode
	WorksEdges          []MapEdge
	TagFilter           string
	TagChoices          []string
	EdgeThreshold       float32
	EdgeThresholdSlider v.SliderState

	// SKOS relation drawer state.
	Relations       []MapRelation
	ShowRelations   bool
	RelationSubject string
	RelationTarget  string
	RelationKind    string
	RelationMessage string

	// Filtered & laid-out visible subgraph
	Nodes []MapNode
	Edges []MapEdge

	// Selection & hover
	SelectedSlug string
	HoveredSlug  string
	Query        string

	// Obsidian Display & Filter toggles
	OnlyCompiled bool
	HideOrphans  bool
	HideIndex    bool
	ShowCooccur  bool
	ShowArrows   bool
	LocalMode    bool
	LocalDepth   int // 1 or 2
	ShowSettings bool

	// Sliders (backed by SliderState for Viva)
	NodeScaleSlider v.SliderState
	LabelFadeSlider v.SliderState
	RepelSlider     v.SliderState
	DistSlider      v.SliderState
	Physics         MapPhysicsConfig

	// Camera & interaction
	Zoom           float32
	PanX           float32
	PanY           float32
	MergeAlias     string
	ShowMergeInput bool
	StatusNote     string

	needFit     bool
	canvasRect  gfx.Rect
	draggingIdx int
	panning     bool
	lastPtrX    float32
	lastPtrY    float32
	ctxMenuOpen bool
	ctxMenuPos  gfx.Point
	ctxMenuSlug string
	handlers    v.Handlers
	handlersSet bool
	onOpenWiki  func(slug string)
	onSelect    func(slug string)
}

// MapActions wires Knowledge Map interactions to the app controller.
type MapActions struct {
	OnSelectNode     func(slug string)
	OnOpenWiki       func(slug string)
	OnOpenBook       func(bookID string)
	OnAskNode        func(slug, title string)
	OnCompileNode    func(slug string)
	OnAddMerge       func(canonicalSlug, alias string)
	OnSetMode        func(mode string)
	OnAddRelation    func(subject, target, kind string)
	OnRemoveRelation func(subject, target, kind string)
	OnResetView      func()
}

// EnsureDefaults initializes sliders, physics, and filter defaults if zero.
func (st *MapViewState) EnsureDefaults() {
	if st.Mode == "" {
		st.Mode = "concept"
	}
	if st.RelationKind == "" {
		st.RelationKind = "broader"
	}
	if st.EdgeThresholdSlider.Value <= 0 && st.EdgeThreshold > 0 {
		st.EdgeThresholdSlider.Value = st.EdgeThreshold
	}
	if st.Zoom <= 0 {
		st.Zoom = 1.0
	}
	if st.LocalDepth <= 0 {
		st.LocalDepth = 1
	}
	if st.Physics.RepelForce <= 0 {
		st.Physics = DefaultMapPhysics()
	}
	if st.NodeScaleSlider.Value <= 0 {
		st.NodeScaleSlider.Value = 1.0
	}
	if st.LabelFadeSlider.Value <= 0 {
		st.LabelFadeSlider.Value = 0.55
	}
	if st.RepelSlider.Value <= 0 {
		st.RepelSlider.Value = st.Physics.RepelForce
	}
	if st.DistSlider.Value <= 0 {
		st.DistSlider.Value = st.Physics.LinkDistance
	}
	if !st.handlersSet {
		st.draggingIdx = -1
		st.initHandlers()
		st.handlersSet = true
	}
}

// RebuildVisibleAndLayout filters AllNodes/AllEdges into Nodes/Edges and runs initial physics.
func (st *MapViewState) RebuildVisibleAndLayout() {
	st.EnsureDefaults()
	// Fall back to Nodes/Edges if tests populated them directly without AllNodes.
	srcNodes := st.AllNodes
	srcEdges := st.AllEdges
	if len(srcNodes) == 0 && len(st.Nodes) > 0 {
		srcNodes = append([]MapNode(nil), st.Nodes...)
		srcEdges = append([]MapEdge(nil), st.Edges...)
		st.AllNodes = srcNodes
		st.AllEdges = srcEdges
	}

	// Step 1: node-level scope filters.
	keepNode := make(map[string]bool, len(srcNodes))
	nodeBySlug := make(map[string]MapNode, len(srcNodes))
	for _, n := range srcNodes {
		nodeBySlug[n.Slug] = n
		if st.HideIndex && n.IsIndex {
			continue
		}
		if st.OnlyCompiled && !n.Active && n.Slug != st.SelectedSlug {
			continue
		}
		if st.TagFilter != "" && !mapNodeHasTag(n, st.TagFilter) {
			continue
		}
		keepNode[n.Slug] = true
	}

	// Step 2: edge filtering (co-occurrence pruned to top-4 per node so dense books stay readable).
	var wikilinkEdges, semanticEdges []MapEdge
	cooccurByNode := make(map[string][]MapEdge)
	for _, e := range srcEdges {
		if !keepNode[e.From] || !keepNode[e.To] || e.From == e.To {
			continue
		}
		if st.EdgeThreshold > 0 && e.Weight < st.EdgeThreshold {
			continue
		}
		switch e.Kind {
		case "cooccur", "concept":
			if !st.ShowCooccur {
				continue
			}
			cooccurByNode[e.From] = append(cooccurByNode[e.From], e)
		case "semantic":
			semanticEdges = append(semanticEdges, e)
		default:
			wikilinkEdges = append(wikilinkEdges, e)
		}
	}

	var filteredEdges []MapEdge
	filteredEdges = append(filteredEdges, wikilinkEdges...)
	filteredEdges = append(filteredEdges, semanticEdges...)
	if st.ShowCooccur {
		seenCo := make(map[string]bool)
		for slug, list := range cooccurByNode {
			sort.Slice(list, func(i, j int) bool { return list[i].Weight > list[j].Weight })
			limit := 4
			if len(list) < limit {
				limit = len(list)
			}
			for _, e := range list[:limit] {
				key := e.From + "|" + e.To
				if !seenCo[key] {
					seenCo[key] = true
					filteredEdges = append(filteredEdges, e)
				}
			}
			_ = slug
		}
	}

	// Step 3: Local Graph BFS if LocalMode is enabled and a valid node is selected.
	if st.LocalMode && st.SelectedSlug != "" && keepNode[st.SelectedSlug] {
		adj := make(map[string][]string)
		for _, e := range filteredEdges {
			adj[e.From] = append(adj[e.From], e.To)
			adj[e.To] = append(adj[e.To], e.From)
		}
		depth := st.LocalDepth
		if depth < 1 {
			depth = 1
		}
		if depth > 2 {
			depth = 2
		}
		localKeep := map[string]bool{st.SelectedSlug: true}
		frontier := []string{st.SelectedSlug}
		for d := 0; d < depth; d++ {
			var next []string
			for _, cur := range frontier {
				for _, nb := range adj[cur] {
					if !localKeep[nb] {
						localKeep[nb] = true
						next = append(next, nb)
					}
				}
			}
			frontier = next
		}
		keepNode = localKeep
		var localEdges []MapEdge
		for _, e := range filteredEdges {
			if localKeep[e.From] && localKeep[e.To] {
				localEdges = append(localEdges, e)
			}
		}
		filteredEdges = localEdges
	}

	// Step 4: compute degrees on filtered edges and optionally hide orphans.
	inDeg := make(map[string]int)
	outDeg := make(map[string]int)
	for _, e := range filteredEdges {
		outDeg[e.From]++
		inDeg[e.To]++
	}

	var visNodes []MapNode
	visSet := make(map[string]bool)
	for _, n := range srcNodes {
		if !keepNode[n.Slug] {
			continue
		}
		deg := inDeg[n.Slug] + outDeg[n.Slug]
		hideOrphans := st.HideOrphans && (st.Mode == "" || st.Mode == "concept")
		if hideOrphans && !st.LocalMode && deg == 0 && n.Slug != st.SelectedSlug {
			continue
		}
		n.InDegree = inDeg[n.Slug]
		n.OutDegree = outDeg[n.Slug]
		n.Degree = deg
		visNodes = append(visNodes, n)
		visSet[n.Slug] = true
	}

	var visEdges []MapEdge
	for _, e := range filteredEdges {
		if visSet[e.From] && visSet[e.To] {
			visEdges = append(visEdges, e)
		}
	}

	st.Nodes = visNodes
	st.Edges = visEdges

	steps := 110
	if len(st.Nodes) > 300 {
		steps = 75
	}
	if len(st.Nodes) > 0 {
		RunInitialLayout(st.Nodes, st.Edges, st.Physics, steps)
	}
	st.needFit = true
}

func mapNodeHasTag(n MapNode, tag string) bool {
	for _, t := range n.Tags {
		if strings.EqualFold(strings.TrimSpace(t), strings.TrimSpace(tag)) {
			return true
		}
	}
	return false
}

// SwitchMode swaps between the concept, taxonomy, and works datasets while
// preserving the active search query, tag filter, and edge threshold.
func (st *MapViewState) SwitchMode(mode string) {
	if mode == "" {
		mode = "concept"
	}
	if st.Mode == "" {
		st.Mode = "concept"
	}
	if mode == st.Mode {
		return
	}
	switch st.Mode {
	case "concept":
		st.ConceptNodes = append([]MapNode(nil), st.AllNodes...)
		st.ConceptEdges = append([]MapEdge(nil), st.AllEdges...)
	case "taxonomy":
		st.TaxonomyNodes = append([]MapNode(nil), st.AllNodes...)
		st.TaxonomyEdges = append([]MapEdge(nil), st.AllEdges...)
	case "works":
		st.WorksNodes = append([]MapNode(nil), st.AllNodes...)
		st.WorksEdges = append([]MapEdge(nil), st.AllEdges...)
	}
	st.Mode = mode
	switch mode {
	case "concept":
		st.AllNodes = append([]MapNode(nil), st.ConceptNodes...)
		st.AllEdges = append([]MapEdge(nil), st.ConceptEdges...)
	case "taxonomy":
		st.AllNodes = append([]MapNode(nil), st.TaxonomyNodes...)
		st.AllEdges = append([]MapEdge(nil), st.TaxonomyEdges...)
	case "works":
		st.AllNodes = append([]MapNode(nil), st.WorksNodes...)
		st.AllEdges = append([]MapEdge(nil), st.WorksEdges...)
	}
	st.SelectedSlug = ""
	st.LocalMode = false
	if mode == "taxonomy" {
		st.ShowRelations = true
		st.ShowSettings = false
	} else {
		st.ShowRelations = false
	}
	st.RebuildVisibleAndLayout()
}

// FitToCanvas adjusts Zoom and PanX/PanY so all visible nodes fit comfortably in canvasRect.
func (st *MapViewState) FitToCanvas() {
	if len(st.Nodes) == 0 || st.canvasRect.Width <= 40 || st.canvasRect.Height <= 40 {
		return
	}
	minX, maxX := st.Nodes[0].X, st.Nodes[0].X
	minY, maxY := st.Nodes[0].Y, st.Nodes[0].Y
	for i := 1; i < len(st.Nodes); i++ {
		if st.Nodes[i].X < minX {
			minX = st.Nodes[i].X
		}
		if st.Nodes[i].X > maxX {
			maxX = st.Nodes[i].X
		}
		if st.Nodes[i].Y < minY {
			minY = st.Nodes[i].Y
		}
		if st.Nodes[i].Y > maxY {
			maxY = st.Nodes[i].Y
		}
	}
	spanW := maxX - minX
	spanH := maxY - minY
	if spanW < 80 {
		spanW = 80
	}
	if spanH < 80 {
		spanH = 80
	}
	zx := (st.canvasRect.Width * 0.78) / spanW
	zy := (st.canvasRect.Height * 0.78) / spanH
	z := zx
	if zy < z {
		z = zy
	}
	if z < 0.25 {
		z = 0.25
	}
	if z > 1.8 {
		z = 1.8
	}
	cx := (minX + maxX) * 0.5
	cy := (minY + maxY) * 0.5
	st.Zoom = z
	st.PanX = -cx
	st.PanY = -cy
	st.needFit = false
}

func (st *MapViewState) worldToScreen(wx, wy float32) (float32, float32) {
	cx := st.canvasRect.X + st.canvasRect.Width*0.5
	cy := st.canvasRect.Y + st.canvasRect.Height*0.5
	return cx + (wx+st.PanX)*st.Zoom, cy + (wy+st.PanY)*st.Zoom
}

func (st *MapViewState) screenToWorld(sx, sy float32) (float32, float32) {
	cx := st.canvasRect.X + st.canvasRect.Width*0.5
	cy := st.canvasRect.Y + st.canvasRect.Height*0.5
	z := st.Zoom
	if z <= 0 {
		z = 1
	}
	return (sx-cx)/z - st.PanX, (sy-cy)/z - st.PanY
}

func (st *MapViewState) nodeDrawRadius(deg int) float32 {
	scale := st.NodeScaleSlider.Value
	if scale <= 0 {
		scale = 1.0
	}
	z := st.Zoom
	if z <= 0 {
		z = 1.0
	}
	r := scale * float32(3.4+1.95*math.Log2(1.0+float64(deg))) * float32(math.Pow(float64(z), 0.30))
	if r < 3.2 {
		r = 3.2
	}
	if r > 18.0 {
		r = 18.0
	}
	return r
}

func (st *MapViewState) hitTestNode(sx, sy float32) int {
	bestIdx := -1
	bestDist := float32(1e9)
	for i := range st.Nodes {
		nx, ny := st.worldToScreen(st.Nodes[i].X, st.Nodes[i].Y)
		r := st.nodeDrawRadius(st.Nodes[i].Degree)
		hitR := r + 6
		if hitR < 11 {
			hitR = 11
		}
		d := float32(math.Hypot(float64(sx-nx), float64(sy-ny)))
		if d <= hitR && d < bestDist {
			bestDist = d
			bestIdx = i
		}
	}
	return bestIdx
}

func (st *MapViewState) initHandlers() {
	st.handlers.Pointer = func(ev gfx.PointerEvent) gfx.EventResult {
		switch ev.Kind {
		case gfx.PointerDown:
			if ev.Button == gfx.PointerButtonSecondary {
				idx := st.hitTestNode(ev.X, ev.Y)
				st.ctxMenuPos = gfx.Point{X: ev.X, Y: ev.Y}
				st.ctxMenuSlug = ""
				if idx >= 0 {
					st.ctxMenuSlug = st.Nodes[idx].Slug
					st.SelectedSlug = st.ctxMenuSlug
					if st.onSelect != nil {
						st.onSelect(st.SelectedSlug)
					}
				}
				st.ctxMenuOpen = true
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			if ev.Button != gfx.PointerButtonPrimary {
				return gfx.EventResult{}
			}
			st.lastPtrX, st.lastPtrY = ev.X, ev.Y
			idx := st.hitTestNode(ev.X, ev.Y)
			if idx >= 0 {
				st.SelectedSlug = st.Nodes[idx].Slug
				st.draggingIdx = idx
				if st.onSelect != nil {
					st.onSelect(st.SelectedSlug)
				}
				if ev.ClickCount >= 2 && st.onOpenWiki != nil {
					st.onOpenWiki(st.SelectedSlug)
				}
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			st.panning = true
			return gfx.EventResult{Handled: true}

		case gfx.PointerMove:
			if st.draggingIdx >= 0 && st.draggingIdx < len(st.Nodes) {
				wx, wy := st.screenToWorld(ev.X, ev.Y)
				st.Nodes[st.draggingIdx].X = wx
				st.Nodes[st.draggingIdx].Y = wy
				StepGraphPhysics(st.Nodes, st.Edges, st.Physics, st.draggingIdx, 0.35)
				StepGraphPhysics(st.Nodes, st.Edges, st.Physics, st.draggingIdx, 0.25)
				st.lastPtrX, st.lastPtrY = ev.X, ev.Y
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			if st.panning {
				dx := ev.X - st.lastPtrX
				dy := ev.Y - st.lastPtrY
				st.lastPtrX, st.lastPtrY = ev.X, ev.Y
				z := st.Zoom
				if z <= 0 {
					z = 1
				}
				st.PanX += dx / z
				st.PanY += dy / z
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			idx := st.hitTestNode(ev.X, ev.Y)
			nextHover := ""
			if idx >= 0 {
				nextHover = st.Nodes[idx].Slug
			}
			if nextHover != st.HoveredSlug {
				st.HoveredSlug = nextHover
				return gfx.EventResult{Repaint: true}
			}
			return gfx.EventResult{}

		case gfx.PointerUp, gfx.PointerExit:
			changed := st.draggingIdx >= 0 || st.panning
			st.draggingIdx = -1
			st.panning = false
			if ev.Kind == gfx.PointerExit && st.HoveredSlug != "" {
				st.HoveredSlug = ""
				changed = true
			}
			return gfx.EventResult{Handled: changed, Repaint: changed}
		}
		return gfx.EventResult{}
	}

	st.handlers.Scroll = func(ev gfx.ScrollEvent) gfx.EventResult {
		if st.canvasRect.Width <= 0 || ev.DeltaY == 0 {
			return gfx.EventResult{}
		}
		wxBefore, wyBefore := st.screenToWorld(ev.X, ev.Y)
		factor := float32(math.Exp(float64(-ev.DeltaY) * 0.0025))
		nextZoom := st.Zoom * factor
		if nextZoom < 0.15 {
			nextZoom = 0.15
		}
		if nextZoom > 6.0 {
			nextZoom = 6.0
		}
		st.Zoom = nextZoom
		cx := st.canvasRect.X + st.canvasRect.Width*0.5
		cy := st.canvasRect.Y + st.canvasRect.Height*0.5
		st.PanX = (ev.X-cx)/st.Zoom - wxBefore
		st.PanY = (ev.Y-cy)/st.Zoom - wyBefore
		return gfx.EventResult{Handled: true, Repaint: true}
	}
}

// RenderMap renders the Obsidian-style interactive bidirectional Knowledge Map.
func RenderMap(tok Tokens, st *MapViewState, act MapActions) {
	st.EnsureDefaults()
	st.onOpenWiki = act.OnOpenWiki
	st.onSelect = act.OnSelectNode

	// If tests set Nodes directly without AllNodes, ensure layout isn't all zeros.
	if len(st.AllNodes) == 0 && len(st.Nodes) > 0 {
		st.AllNodes = append([]MapNode(nil), st.Nodes...)
		st.AllEdges = append([]MapEdge(nil), st.Edges...)
	}

	v.Column().Gap(10).PadX(20).PadY(14).Grow(1).FillHeight().Children(func() {
		// Row 1: title + multi-view segmented mode switcher + canvas controls.
		v.Row().Gap(6).Items(v.Center).Children(func() {
			v.Text("知识地图").FontSize(15).Bold().Color(tok.Text).Shrink(0)

			v.Row().Background(tok.CardAlt).Border(1, tok.Border).Radius(7).Pad(2).Gap(2).Shrink(0).Children(func() {
				for _, m := range []struct{ mode, label string }{
					{"concept", "概念关联"},
					{"taxonomy", "主题层级"},
					{"works", "著作关系"},
				} {
					m := m
					if segBtn(tok, m.label, st.Mode == m.mode) {
						if st.Mode != m.mode {
							if act.OnSetMode != nil {
								act.OnSetMode(m.mode)
							} else {
								st.SwitchMode(m.mode)
							}
						}
					}
				}
			})

			v.Spacer()

			v.Text(fmt.Sprintf("%d 节点 · %d 连线", len(st.Nodes), len(st.Edges))).FontSize(11.5).Color(tok.TextMuted).Shrink(0)
			if v.Button("－").XSmall().Ghost().Tooltip("缩小").Clicked() {
				if st.Zoom > 0.18 {
					st.Zoom /= 1.2
				}
			}
			if v.Button("适应").XSmall().Ghost().Tooltip("缩放适应画布").Clicked() {
				st.FitToCanvas()
				if act.OnResetView != nil {
					act.OnResetView()
				}
			}
			if v.Button("＋").XSmall().Ghost().Tooltip("放大").Clicked() {
				if st.Zoom < 5.5 {
					st.Zoom *= 1.2
				}
			}
			gearBtn := v.Button("图谱显示设置").Icon(IconSliders).Small()
			if st.ShowSettings {
				gearBtn = gearBtn.Secondary()
			} else {
				gearBtn = gearBtn.Outline()
			}
			if gearBtn.Clicked() {
				st.ShowSettings = !st.ShowSettings
				if st.ShowSettings {
					st.ShowRelations = false
				}
			}
		})

		// Row 2: filters (query, scope, tag; pro mode adds edge threshold & relations drawer).
		v.Flow().Gap(6).Items(v.Center).Children(func() {
			v.TextField(&st.Query, "", "搜索节点...").Width(132)

			// Scope toggle: 已有 Wiki | 全部概念
			v.Row().Background(tok.CardAlt).Border(1, tok.Border).Radius(7).Pad(2).Gap(2).Shrink(0).Children(func() {
				if segBtn(tok, "已有 Wiki", st.OnlyCompiled) {
					if !st.OnlyCompiled {
						st.OnlyCompiled = true
						st.RebuildVisibleAndLayout()
					}
				}
				if segBtn(tok, "全部概念", !st.OnlyCompiled) {
					if st.OnlyCompiled {
						st.OnlyCompiled = false
						st.RebuildVisibleAndLayout()
					}
				}
			})

			localBtn := v.Button("局部图谱").Small().Disabled(st.SelectedSlug == "")
			if st.LocalMode {
				localBtn = localBtn.Secondary()
			} else {
				localBtn = localBtn.Ghost()
			}
			if localBtn.Clicked() && st.SelectedSlug != "" {
				st.LocalMode = !st.LocalMode
				st.RebuildVisibleAndLayout()
			}

			tagKeys := make([]string, 0, len(st.TagChoices)+2)
			tagLabels := map[string]string{"": "全部标签"}
			if st.TagFilter != "" {
				tagKeys = append(tagKeys, st.TagFilter)
				tagLabels[st.TagFilter] = st.TagFilter
			}
			tagKeys = append(tagKeys, "")
			for _, tag := range st.TagChoices {
				if _, ok := tagLabels[tag]; ok {
					continue
				}
				tagKeys = append(tagKeys, tag)
				tagLabels[tag] = tag
			}
			nextTag := st.TagFilter
			if v.Select(&nextTag, tagKeys, func(k string) string { return tagLabels[k] }).Width(112).Changed() && nextTag != st.TagFilter {
				st.TagFilter = nextTag
				st.RebuildVisibleAndLayout()
			}

			if st.Mode == "taxonomy" {
				relBtn := v.Button("主题层级关系").Small()
				if st.ShowRelations {
					relBtn = relBtn.Secondary()
				} else {
					relBtn = relBtn.Outline()
				}
				if relBtn.Clicked() {
					st.ShowRelations = !st.ShowRelations
					if st.ShowRelations {
						st.ShowSettings = false
					}
				}
			}
		})

		// Main Canvas + Optional Side Drawer (display/physics or SKOS relations).
		v.Row().Gap(10).Grow(1).Height(0).Children(func() {
			canvasBg := tok.Bg
			if !tok.Dark {
				canvasBg = gfx.RGB(249, 247, 242)
			}
			canvasBox := v.Control("知识地图画布", &st.handlers).
				Background(canvasBg).
				Border(1, tok.Border).
				Radius(10).
				Clip().
				Grow(1).
				FillHeight().
				Draw(func(dc *v.DrawContext) {
					drawObsidianGraph(dc, tok, st)
				})
			renderMapContextMenu(canvasBox, st, act)

			if st.Mode == "taxonomy" && st.ShowRelations {
				renderMapRelationsDrawer(tok, st, act)
			} else if st.ShowSettings {
				renderMapSettingsDrawer(tok, st)
			}
		})

		// Bottom Selected-Node Action Bar.
		if sel := findMapNode(st.Nodes, st.SelectedSlug); sel != nil {
			badge := WikiTypeLabel(sel.PageType)
			if !sel.Active {
				badge += " (待整理)"
			}
			dotCol := obsidianClusterColor(tok, *sel)
			v.Row().Background(tok.Card).Border(1, tok.Border).Radius(9).PadX(12).PadY(8).Gap(8).Items(v.Center).Children(func() {
				v.Row().Size(9, 9).Radius(999).Background(dotCol)
				Pill(badge, tok.CardAlt, tok.TextMuted)
				v.Text(TruncateLabel(orDefault(sel.Title, sel.Slug), 24)).FontSize(13).Bold().Color(tok.Text)
				v.Text(fmt.Sprintf("入链 %d · 出链 %d", sel.InDegree, sel.OutDegree)).FontSize(11).Color(tok.TextFaint)
				v.Spacer()
				if sel.BookID != "" {
					if v.Button("打开书籍").Small().Clicked() && act.OnOpenBook != nil {
						act.OnOpenBook(sel.BookID)
					}
					if v.Button("提问").Small().Outline().Clicked() && act.OnAskNode != nil {
						act.OnAskNode(sel.Slug, orDefault(sel.Title, sel.Slug))
					}
				} else {
					if st.ShowMergeInput {
						v.TextField(&st.MergeAlias, "", "添加同义别名...").Width(164)
						if v.Button("合并").Small().Outline().Clicked() && act.OnAddMerge != nil && strings.TrimSpace(st.MergeAlias) != "" {
							act.OnAddMerge(sel.Slug, st.MergeAlias)
							st.ShowMergeInput = false
						}
						if v.Button("取消").XSmall().Ghost().Clicked() {
							st.ShowMergeInput = false
							st.MergeAlias = ""
						}
					} else {
						if v.Button("合并别名").Small().Ghost().Clicked() {
							st.ShowMergeInput = true
						}
					}
					if !sel.Active {
						if v.Button("AI 整理此概念").Icon(IconSparkles).Small().Secondary().Clicked() && act.OnCompileNode != nil {
							act.OnCompileNode(sel.Slug)
						}
					}
					if v.Button("打开 Wiki").Small().Clicked() && act.OnOpenWiki != nil {
						act.OnOpenWiki(sel.WikiSlugOrSlug())
					}
				}
			})
		}
	})
}

func (n MapNode) WikiSlugOrSlug() string {
	if strings.TrimSpace(n.WikiSlug) != "" {
		return n.WikiSlug
	}
	return n.Slug
}

func renderMapSettingsDrawer(tok Tokens, st *MapViewState) {
	v.Column().Width(248).Shrink(0).Background(tok.Rail).Border(1, tok.Border).Radius(10).Pad(12).Gap(10).FillHeight().Children(func() {
		v.Row().Items(v.Center).Children(func() {
			v.Text("图谱显示设置").FontSize(12.5).Bold().Color(tok.Text).Grow(1)
			if v.Button("").Icon(IconClose).IconOnly().XSmall().Ghost().Clicked() {
				st.ShowSettings = false
			}
		})
		v.Divider()

		v.Scroll().Grow(1).Children(func() {
			v.Column().Gap(10).Children(func() {
				v.Text("过滤选项").FontSize(11).Bold().Color(tok.TextMuted)
				if v.Switch(&st.HideOrphans, "隐藏孤立节点").Changed() {
					st.RebuildVisibleAndLayout()
				}
				if v.Switch(&st.HideIndex, "隐藏目录与日志页").Changed() {
					st.RebuildVisibleAndLayout()
				}
				if v.Switch(&st.ShowCooccur, "显示概念共现连线").Changed() {
					st.RebuildVisibleAndLayout()
				}
				if v.Switch(&st.ShowArrows, "显示双向链接箭头").Changed() {
				}
				v.Text(fmt.Sprintf("关联阈值 (%.2f)", st.EdgeThreshold)).FontSize(11.5).Color(tok.TextMuted)
				if v.Slider(&st.EdgeThresholdSlider).Range(0, 1).Step(0.05).Changed() {
					val := st.EdgeThresholdSlider.Value
					if val < 0.001 {
						val = 0
					}
					if val != st.EdgeThreshold {
						st.EdgeThreshold = val
						st.RebuildVisibleAndLayout()
					}
				}
				if st.LocalMode {
					v.Row().Items(v.Center).Gap(6).Children(func() {
						v.Text("关联层数").FontSize(12).Color(tok.Text).Grow(1)
						if v.Choice(&st.LocalDepth, []int{1, 2}, func(d int) string {
							return fmt.Sprintf("%d 层", d)
						}).Changed() {
							st.RebuildVisibleAndLayout()
						}
					})
				}

				v.Divider()
				v.Text("显示参数").FontSize(11).Bold().Color(tok.TextMuted)
				v.Text(fmt.Sprintf("节点大小 (%.1fx)", st.NodeScaleSlider.Value)).FontSize(11.5).Color(tok.TextMuted)
				v.Slider(&st.NodeScaleSlider).Range(0.6, 1.8).Step(0.1)

				v.Text(fmt.Sprintf("标签显示密度 (%.0f%%)", st.LabelFadeSlider.Value*100)).FontSize(11.5).Color(tok.TextMuted)
				v.Slider(&st.LabelFadeSlider).Range(0.0, 1.0).Step(0.05)

				v.Divider()
				v.Text("节点排布").FontSize(11).Bold().Color(tok.TextMuted)
				v.Text(fmt.Sprintf("排斥力度 (%.1f)", st.RepelSlider.Value)).FontSize(11.5).Color(tok.TextMuted)
				if v.Slider(&st.RepelSlider).Range(0.4, 2.5).Step(0.1).Changed() {
					st.Physics.RepelForce = st.RepelSlider.Value
				}
				v.Text(fmt.Sprintf("节点间距 (%.0f)", st.DistSlider.Value)).FontSize(11.5).Color(tok.TextMuted)
				if v.Slider(&st.DistSlider).Range(35, 140).Step(5).Changed() {
					st.Physics.LinkDistance = st.DistSlider.Value
				}

				if v.Button("重新排布").Icon(IconRefresh).Small().Outline().FillWidth().Clicked() {
					st.Physics.RepelForce = st.RepelSlider.Value
					st.Physics.LinkDistance = st.DistSlider.Value
					RunInitialLayout(st.Nodes, st.Edges, st.Physics, 110)
					st.FitToCanvas()
				}
			})
		})
	})
}

func renderMapRelationsDrawer(tok Tokens, st *MapViewState, act MapActions) {
	v.Column().Width(276).Shrink(0).Background(tok.Rail).Border(1, tok.Border).Radius(10).Pad(12).Gap(10).FillHeight().Children(func() {
		v.Row().Items(v.Center).Children(func() {
			v.Text("主题层级关系").FontSize(12.5).Bold().Color(tok.Text).Grow(1)
			if v.Button("关闭关系面板").Icon(IconClose).IconOnly().XSmall().Ghost().Clicked() {
				st.ShowRelations = false
			}
		})
		v.Wrap("仅人工确认的上下级与相关关系会用于扩展检索范围。").FontSize(11).Color(tok.TextMuted)
		v.Divider()

		v.Scroll().Grow(1).Children(func() {
			v.Column().Gap(10).Children(func() {
				v.Text(fmt.Sprintf("已确认关系 (%d)", countMapRelationEdges(st.Relations))).FontSize(11).Bold().Color(tok.TextMuted)
				if len(st.Relations) == 0 || countMapRelationEdges(st.Relations) == 0 {
					v.Text("暂无人工确认的主题层级关系。").FontSize(11.5).Color(tok.TextMuted)
				}
				for _, rel := range st.Relations {
					if len(rel.Broader) == 0 && len(rel.Narrower) == 0 && len(rel.Related) == 0 {
						continue
					}
					rel := rel
					v.Column().Background(tok.Card).Border(1, tok.BorderSub).Radius(7).Pad(8).Gap(4).Children(func() {
						v.Row().Items(v.Center).Gap(5).Children(func() {
							v.Text(TruncateLabel(orDefault(rel.Subject, "（未命名）"), 20)).FontSize(12).Bold().Color(tok.Text).Grow(1)
							if strings.EqualFold(strings.TrimSpace(rel.Source), model.TagSourceHuman) {
								Pill("人工确认", tok.GreenSoft, tok.Green)
							}
						})
						renderRelationRows := func(kindKey, kindLabel string, targets []string) {
							for _, target := range targets {
								t := target
								v.Row().Items(v.Center).Gap(4).Children(func() {
									v.Text(fmt.Sprintf("%s → %s", kindLabel, t)).FontSize(11).Color(tok.TextMuted).Grow(1).Ellipsis()
									if v.Button("删除关系").XSmall().Ghost().Clicked() && act.OnRemoveRelation != nil {
										act.OnRemoveRelation(rel.Subject, t, kindKey)
									}
								})
							}
						}
						if strings.TrimSpace(rel.Source) != "" && !strings.EqualFold(strings.TrimSpace(rel.Source), model.TagSourceHuman) {
							v.Text("来源：" + rel.Source).FontSize(10.5).Color(tok.TextFaint)
						}
						renderRelationRows("broader", "上级主题", rel.Broader)
						renderRelationRows("narrower", "下级主题", rel.Narrower)
						renderRelationRows("related", "相关主题", rel.Related)
					})
				}

				v.Divider()
				v.Text("添加人工关系").FontSize(11).Bold().Color(tok.TextMuted)
				v.TextField(&st.RelationSubject, "", "主体概念...").FillWidth()
				v.Row().Background(tok.CardAlt).Border(1, tok.Border).Radius(7).Pad(2).Gap(2).Children(func() {
					for _, opt := range []struct{ key, label string }{
						{"broader", "上级主题"},
						{"narrower", "下级主题"},
						{"related", "相关主题"},
					} {
						opt := opt
						if segBtn(tok, opt.label, st.RelationKind == opt.key) {
							st.RelationKind = opt.key
						}
					}
				})
				v.TextField(&st.RelationTarget, "", "目标概念...").FillWidth()
				if v.Button("添加关系").Small().Secondary().FillWidth().Clicked() && act.OnAddRelation != nil {
					kind := st.RelationKind
					if kind == "" {
						kind = "broader"
					}
					act.OnAddRelation(st.RelationSubject, st.RelationTarget, kind)
				}
				if strings.TrimSpace(st.RelationMessage) != "" {
					v.Wrap(st.RelationMessage).FontSize(11).Color(tok.TextMuted)
				}
			})
		})
	})
}

func countMapRelationEdges(rels []MapRelation) int {
	n := 0
	for _, r := range rels {
		n += len(r.Broader) + len(r.Narrower) + len(r.Related)
	}
	return n
}

func drawObsidianGraph(dc *v.DrawContext, tok Tokens, st *MapViewState) {
	st.canvasRect = dc.Rect
	if st.needFit {
		st.FitToCanvas()
	}

	dc.Canvas.Clip(dc.Rect)
	defer dc.Canvas.Unclip()

	w, h := dc.Rect.Width, dc.Rect.Height
	if len(st.Nodes) == 0 {
		msg := "暂无可显示节点（可切换「全部概念」或关闭「隐藏孤立节点」）"
		dc.Canvas.LabelCenter(msg, dc.Rect, gfx.TextStyle{Size: 13, Color: tok.TextMuted})
		return
	}

	// Faint Obsidian dot matrix background when zoomed in.
	if st.Zoom > 0.65 {
		step := float32(32) * st.Zoom
		if step < 20 {
			step = 20
		}
		dotCol := tok.BorderSub.WithAlpha(0.55)
		ox := float32(math.Mod(float64(w*0.5+st.PanX*st.Zoom), float64(step)))
		oy := float32(math.Mod(float64(h*0.5+st.PanY*st.Zoom), float64(step)))
		for gx := ox; gx < w; gx += step {
			for gy := oy; gy < h; gy += step {
				dc.Canvas.Fill(gfx.Rect{X: dc.Rect.X + gx, Y: dc.Rect.Y + gy, Width: 1.5, Height: 1.5}, dotCol)
			}
		}
	}

	// Index nodes and determine focus (hover takes priority over selection).
	idxBySlug := make(map[string]int, len(st.Nodes))
	screenPos := make([]gfx.Point, len(st.Nodes))
	nodeRad := make([]float32, len(st.Nodes))
	for i := range st.Nodes {
		idxBySlug[st.Nodes[i].Slug] = i
		sx, sy := st.worldToScreen(st.Nodes[i].X, st.Nodes[i].Y)
		screenPos[i] = gfx.Point{X: sx, Y: sy}
		nodeRad[i] = st.nodeDrawRadius(st.Nodes[i].Degree)
	}

	focusIdx := -1
	if st.HoveredSlug != "" {
		if idx, ok := idxBySlug[st.HoveredSlug]; ok {
			focusIdx = idx
		}
	} else if st.SelectedSlug != "" {
		if idx, ok := idxBySlug[st.SelectedSlug]; ok {
			focusIdx = idx
		}
	}

	neighbors := make(map[int]bool)
	if focusIdx >= 0 {
		neighbors[focusIdx] = true
		for _, e := range st.Edges {
			u, okU := idxBySlug[e.From]
			vIdx, okV := idxBySlug[e.To]
			if !okU || !okV {
				continue
			}
			if u == focusIdx {
				neighbors[vIdx] = true
			} else if vIdx == focusIdx {
				neighbors[u] = true
			}
		}
	}

	// Batched Pass 1: Background edges.
	var bgPath, hiPath, semanticPath, semanticHiPath, arrowPath gfx.PathBuilder
	var hierarchyPath, skosBroaderPath, skosNarrowerPath, skosRelatedPath gfx.PathBuilder
	var editionPath, crossBookPath, mentionPath gfx.PathBuilder
	for _, e := range st.Edges {
		u, okU := idxBySlug[e.From]
		vIdx, okV := idxBySlug[e.To]
		if !okU || !okV || u == vIdx {
			continue
		}
		p1 := screenPos[u]
		p2 := screenPos[vIdx]
		// Quick frustum cull.
		if (p1.X < dc.Rect.X-40 && p2.X < dc.Rect.X-40) ||
			(p1.X > dc.Rect.X+w+40 && p2.X > dc.Rect.X+w+40) ||
			(p1.Y < dc.Rect.Y-40 && p2.Y < dc.Rect.Y-40) ||
			(p1.Y > dc.Rect.Y+h+40 && p2.Y > dc.Rect.Y+h+40) {
			continue
		}

		isHighlighted := focusIdx >= 0 && (u == focusIdx || vIdx == focusIdx)
		lx1, ly1 := p1.X-dc.Rect.X, p1.Y-dc.Rect.Y
		lx2, ly2 := p2.X-dc.Rect.X, p2.Y-dc.Rect.Y

		if e.Kind == "semantic" {
			if isHighlighted {
				semanticHiPath.MoveTo(lx1, ly1)
				semanticHiPath.LineTo(lx2, ly2)
			} else {
				semanticPath.MoveTo(lx1, ly1)
				semanticPath.LineTo(lx2, ly2)
			}
			continue
		}
		drawSpecial := func(pb *gfx.PathBuilder) {
			pb.MoveTo(lx1, ly1)
			pb.LineTo(lx2, ly2)
		}
		switch e.Kind {
		case "hierarchy":
			drawSpecial(&hierarchyPath)
			continue
		case "skos_broader":
			drawSpecial(&skosBroaderPath)
			continue
		case "skos_narrower":
			drawSpecial(&skosNarrowerPath)
			continue
		case "skos_related":
			drawSpecial(&skosRelatedPath)
			continue
		case "edition":
			drawSpecial(&editionPath)
			continue
		case "cross_book":
			drawSpecial(&crossBookPath)
			continue
		case "mention":
			drawSpecial(&mentionPath)
			continue
		}
		if isHighlighted {
			hiPath.MoveTo(lx1, ly1)
			hiPath.LineTo(lx2, ly2)
		} else {
			bgPath.MoveTo(lx1, ly1)
			bgPath.LineTo(lx2, ly2)
		}

		if (st.ShowArrows || isHighlighted) && e.Kind == "wikilink" {
			addArrowHead(&arrowPath, lx1, ly1, lx2, ly2, nodeRad[vIdx]+2.5)
			if e.Bidirectional {
				addArrowHead(&arrowPath, lx2, ly2, lx1, ly1, nodeRad[u]+2.5)
			}
		}
	}

	bgEdgeAlpha := float32(0.24)
	if tok.Dark {
		bgEdgeAlpha = 0.22
	}
	if focusIdx < 0 {
		if len(st.Edges) > 600 {
			bgEdgeAlpha = 0.06
		} else if len(st.Edges) > 180 {
			bgEdgeAlpha = 0.11
		}
	}
	if focusIdx >= 0 {
		bgEdgeAlpha = 0.05
	}
	if bgPath.Len() > 0 {
		dc.Canvas.DrawPath(bgPath.Path(w, h), dc.Rect, gfx.PathStyle{
			Stroke:      tok.TextMuted.WithAlpha(bgEdgeAlpha),
			StrokeWidth: 0.9,
		})
	}
	if hiPath.Len() > 0 {
		dc.Canvas.DrawPath(hiPath.Path(w, h), dc.Rect, gfx.PathStyle{
			Stroke:      tok.Accent.WithAlpha(0.85),
			StrokeWidth: 1.6,
		})
	}
	if semanticPath.Len() > 0 {
		semAlpha := float32(0.55)
		if focusIdx >= 0 {
			semAlpha = 0.16
		}
		dc.Canvas.DrawPath(semanticPath.Path(w, h), dc.Rect, gfx.PathStyle{
			Stroke:      tok.SynthFg.WithAlpha(semAlpha),
			StrokeWidth: 1.0,
			Dashed:      true,
		})
	}
	if semanticHiPath.Len() > 0 {
		dc.Canvas.DrawPath(semanticHiPath.Path(w, h), dc.Rect, gfx.PathStyle{
			Stroke:      tok.SynthFg.WithAlpha(0.9),
			StrokeWidth: 1.4,
			Dashed:      true,
		})
	}
	drawSpecialPath := func(pb gfx.PathBuilder, col gfx.Color, width float32, dashed bool) {
		if pb.Len() == 0 {
			return
		}
		dc.Canvas.DrawPath(pb.Path(w, h), dc.Rect, gfx.PathStyle{
			Stroke:      col,
			StrokeWidth: width,
			Dashed:      dashed,
		})
	}
	drawSpecialPath(hierarchyPath, tok.TextMuted.WithAlpha(0.65), 1.1, false)
	drawSpecialPath(skosBroaderPath, tok.Blue.WithAlpha(0.9), 1.6, false)
	drawSpecialPath(skosNarrowerPath, tok.Green.WithAlpha(0.9), 1.6, false)
	drawSpecialPath(skosRelatedPath, tok.Amber.WithAlpha(0.9), 1.3, true)
	drawSpecialPath(editionPath, tok.Purple.WithAlpha(0.85), 1.3, true)
	drawSpecialPath(crossBookPath, tok.Amber.WithAlpha(0.7), 1.1, false)
	drawSpecialPath(mentionPath, tok.Green.WithAlpha(0.8), 1.2, true)
	if arrowPath.Len() > 0 {
		arrowCol := tok.Accent.WithAlpha(0.85)
		if focusIdx < 0 {
			arrowCol = tok.TextMuted.WithAlpha(0.42)
		}
		dc.Canvas.DrawPath(arrowPath.Path(w, h), dc.Rect, gfx.PathStyle{
			Fill: arrowCol,
		})
	}

	// Search query matching.
	q := strings.ToLower(strings.TrimSpace(st.Query))
	matched := make([]bool, len(st.Nodes))
	if q != "" {
		for i := range st.Nodes {
			if strings.Contains(strings.ToLower(st.Nodes[i].Title), q) ||
				strings.Contains(strings.ToLower(st.Nodes[i].Slug), q) {
				matched[i] = true
			}
		}
	}

	// Pass 2: Draw circular nodes.
	for i := range st.Nodes {
		p := screenPos[i]
		r := nodeRad[i]
		if p.X < dc.Rect.X-r-8 || p.X > dc.Rect.X+w+r+8 || p.Y < dc.Rect.Y-r-8 || p.Y > dc.Rect.Y+h+r+8 {
			continue
		}
		node := st.Nodes[i]
		baseCol := obsidianClusterColor(tok, node)
		alpha := float32(1.0)
		if focusIdx >= 0 && !neighbors[i] && !matched[i] {
			alpha = 0.16
		} else if q != "" && !matched[i] && focusIdx < 0 {
			alpha = 0.22
		}

		isFocused := i == focusIdx || node.Slug == st.SelectedSlug || matched[i]
		if isFocused {
			haloR := r + 4.5
			dc.Canvas.Rounded(gfx.Rect{X: p.X - haloR, Y: p.Y - haloR, Width: haloR * 2, Height: haloR * 2}, haloR, tok.Accent.WithAlpha(0.24))
		}

		fillRect := gfx.Rect{X: p.X - r, Y: p.Y - r, Width: r * 2, Height: r * 2}
		if node.Active {
			dc.Canvas.Rounded(fillRect, r, baseCol.WithAlpha(alpha))
			if isFocused {
				dc.Canvas.RoundedOutline(fillRect, r, 1.5, tok.Text.WithAlpha(0.85))
			}
		} else {
			dc.Canvas.Rounded(fillRect, r, tok.Bg.WithAlpha(alpha))
			dc.Canvas.RoundedOutline(fillRect, r, 1.2, baseCol.WithAlpha(alpha))
		}
		if node.Pinned {
			pinR := r + 2.5
			pinRect := gfx.Rect{X: p.X - pinR, Y: p.Y - pinR, Width: pinR * 2, Height: pinR * 2}
			dc.Canvas.RoundedOutline(pinRect, pinR, 1.2, tok.Amber.WithAlpha(0.9))
		}
	}

	// Pass 3: Obsidian Semantic-Zoom LOD Labels with screen-space collision avoidance.
	type cand struct {
		idx      int
		priority int
	}
	cands := make([]cand, 0, len(st.Nodes))
	fade := st.LabelFadeSlider.Value
	for i := range st.Nodes {
		p := screenPos[i]
		if p.X < dc.Rect.X-40 || p.X > dc.Rect.X+w+40 || p.Y < dc.Rect.Y-24 || p.Y > dc.Rect.Y+h+24 {
			continue
		}
		prio := 0
		if st.Nodes[i].Slug == st.HoveredSlug {
			prio = 10000
		} else if st.Nodes[i].Slug == st.SelectedSlug {
			prio = 9000
		} else if matched[i] {
			prio = 8000 + st.Nodes[i].Degree
		} else if focusIdx >= 0 && neighbors[i] {
			prio = 7000 + st.Nodes[i].Degree
		} else {
			// Show general labels progressively with Zoom and Degree.
			threshold := (1.0 - fade) * 1.8
			score := float32(math.Log2(1.0+float64(st.Nodes[i].Degree))) * st.Zoom
			if score < threshold && st.Zoom < 1.15 {
				continue
			}
			prio = 1000 + st.Nodes[i].Degree
		}
		cands = append(cands, cand{idx: i, priority: prio})
	}
	sort.Slice(cands, func(a, b int) bool { return cands[a].priority > cands[b].priority })

	var placed []gfx.Rect
	maxLabels := 70
	drawn := 0
	for _, cd := range cands {
		if drawn >= maxLabels && cd.priority < 7000 {
			break
		}
		i := cd.idx
		node := st.Nodes[i]
		label := TruncateLabel(orDefault(node.Title, node.Slug), 18)
		fontSize := float32(11.0)
		if cd.priority >= 8000 {
			fontSize = 12.0
		}
		tw := dc.Canvas.TextWidth(label, fontSize) + 8
		th := float32(16)
		p := screenPos[i]
		r := nodeRad[i]
		box := gfx.Rect{
			X:      p.X - tw*0.5,
			Y:      p.Y + r + 3,
			Width:  tw,
			Height: th,
		}
		// Keep inside canvas.
		if box.X < dc.Rect.X+4 {
			box.X = dc.Rect.X + 4
		}
		if box.X+box.Width > dc.Rect.X+w-4 {
			box.X = dc.Rect.X + w - 4 - box.Width
		}
		if box.Y+box.Height > dc.Rect.Y+h-4 {
			box.Y = p.Y - r - th - 3
		}
		if overlapsAny(box, placed, 3) && cd.priority < 9000 {
			continue
		}
		placed = append(placed, box)
		drawn++

		txtAlpha := float32(0.90)
		if focusIdx >= 0 && !neighbors[i] && !matched[i] {
			txtAlpha = 0.25
		}
		if cd.priority >= 8000 {
			dc.Canvas.Rounded(box, 4, tok.Card.WithAlpha(0.92))
		} else if txtAlpha > 0.4 {
			dc.Canvas.Rounded(box, 4, tok.Bg.WithAlpha(0.84))
		}
		dc.Canvas.LabelCenter(label, box, gfx.TextStyle{
			Size:  fontSize,
			Color: tok.Text.WithAlpha(txtAlpha),
		})
	}
	drawMapEdgeLegend(dc, tok, st, w, h)
}

func drawMapEdgeLegend(dc *v.DrawContext, tok Tokens, st *MapViewState, w, h float32) {
	if w < 190 || h < 100 {
		return
	}
	type legendRow struct {
		label  string
		color  gfx.Color
		dashed bool
	}
	var rows []legendRow
	switch st.Mode {
	case "taxonomy":
		rows = []legendRow{
			{"主题层级", tok.TextMuted.WithAlpha(0.75), false},
			{"上级主题", tok.Blue.WithAlpha(0.9), false},
			{"下级主题", tok.Green.WithAlpha(0.9), false},
			{"相关主题", tok.Amber.WithAlpha(0.9), true},
		}
	case "works":
		rows = []legendRow{
			{"同一作品版本", tok.Purple.WithAlpha(0.85), true},
			{"跨书共同标签/提及", tok.Amber.WithAlpha(0.8), false},
			{"外部著作提及", tok.Green.WithAlpha(0.85), true},
		}
	default:
		linkLabel := "引用链接"
		if st.ShowCooccur {
			linkLabel = "引用 / 共现"
		}
		rows = []legendRow{
			{linkLabel, tok.TextMuted.WithAlpha(0.7), false},
			{"语义关联", tok.SynthFg.WithAlpha(0.85), true},
		}
	}
	const (
		rowH   = float32(17)
		boxW   = float32(150)
		margin = float32(10)
	)
	boxH := float32(len(rows))*rowH + 10
	box := gfx.Rect{
		X:      dc.Rect.X + margin,
		Y:      dc.Rect.Y + h - boxH - margin,
		Width:  boxW,
		Height: boxH,
	}
	dc.Canvas.Rounded(box, 6, tok.Card.WithAlpha(0.9))
	dc.Canvas.RoundedOutline(box, 6, 1, tok.BorderSub)
	for i, row := range rows {
		y := box.Y + 5 + float32(i)*rowH + rowH*0.5
		x0 := box.X + 9
		x1 := box.X + 29
		var pb gfx.PathBuilder
		pb.MoveTo(x0-dc.Rect.X, y-dc.Rect.Y)
		pb.LineTo(x1-dc.Rect.X, y-dc.Rect.Y)
		dc.Canvas.DrawPath(pb.Path(w, h), dc.Rect, gfx.PathStyle{
			Stroke:      row.color,
			StrokeWidth: 1.3,
			Dashed:      row.dashed,
		})
		dc.Canvas.Label(row.label, gfx.Rect{
			X:      x1 + 6,
			Y:      y - rowH*0.5,
			Width:  boxW - 42,
			Height: rowH,
		}, gfx.TextStyle{Size: 10.5, Color: tok.TextMuted})
	}
}

func addArrowHead(pb *gfx.PathBuilder, x1, y1, x2, y2, backOff float32) {
	dx := x2 - x1
	dy := y2 - y1
	dist := float32(math.Hypot(float64(dx), float64(dy)))
	if dist < backOff+8 {
		return
	}
	ux, uy := dx/dist, dy/dist
	tipX := x2 - ux*backOff
	tipY := y2 - uy*backOff
	size := float32(6.0)
	baseX := tipX - ux*size
	baseY := tipY - uy*size
	px, py := -uy*(size*0.55), ux*(size*0.55)
	pb.MoveTo(tipX, tipY)
	pb.LineTo(baseX+px, baseY+py)
	pb.LineTo(baseX-px, baseY-py)
	pb.Close()
}

func overlapsAny(r gfx.Rect, placed []gfx.Rect, pad float32) bool {
	for _, p := range placed {
		if r.X-pad < p.X+p.Width && r.X+r.Width+pad > p.X &&
			r.Y-pad < p.Y+p.Height && r.Y+r.Height+pad > p.Y {
			return true
		}
	}
	return false
}

func obsidianClusterColor(tok Tokens, n MapNode) gfx.Color {
	if !n.Active {
		return tok.TextFaint
	}
	var palette [8]gfx.Color
	if tok.Dark {
		palette = [8]gfx.Color{
			gfx.RGB(107, 169, 159), // Heron Teal
			gfx.RGB(124, 176, 214), // Slate Blue
			gfx.RGB(223, 162, 85),  // Warm Ochre
			gfx.RGB(185, 149, 236), // Soft Plum
			gfx.RGB(110, 194, 172), // Sage Wing
			gfx.RGB(224, 128, 120), // Terracotta
			gfx.RGB(142, 194, 214), // Mist Sky
			gfx.RGB(212, 180, 117), // Brass Sand
		}
	} else {
		palette = [8]gfx.Color{
			gfx.RGB(51, 88, 104),  // Heron Teal
			gfx.RGB(55, 91, 120),  // Slate Blue
			gfx.RGB(178, 115, 34), // Warm Ochre
			gfx.RGB(109, 74, 158), // Muted Plum
			gfx.RGB(47, 110, 97),  // Sage Wing
			gfx.RGB(176, 82, 74),  // Terracotta
			gfx.RGB(48, 116, 142), // Deep Mist
			gfx.RGB(138, 112, 54), // Olive Brass
		}
	}
	idx := n.Cluster
	if idx < 0 {
		idx = -idx
	}
	return palette[idx%len(palette)]
}

func findMapNode(nodes []MapNode, slug string) *MapNode {
	for i := range nodes {
		if nodes[i].Slug == slug {
			return &nodes[i]
		}
	}
	return nil
}

// CenterOnNode moves the graph camera to focus on the specified node slug.
func (st *MapViewState) CenterOnNode(slug string) {
	if n := findMapNode(st.Nodes, slug); n != nil {
		if st.Zoom < 1.1 {
			st.Zoom = 1.1
		}
		st.PanX = -n.X
		st.PanY = -n.Y
		st.needFit = false
	}
}

// ToggleNodePin flips the physics-pin state for slug across visible and full node sets.
func (st *MapViewState) ToggleNodePin(slug string) {
	target := false
	if n := findMapNode(st.Nodes, slug); n != nil {
		target = !n.Pinned
		n.Pinned = target
	}
	if n := findMapNode(st.AllNodes, slug); n != nil {
		if findMapNode(st.Nodes, slug) == nil {
			target = !n.Pinned
		}
		n.Pinned = target
	}
}

func renderMapContextMenu(target v.Box, st *MapViewState, act MapActions) {
	v.ContextMenuAt(target, &st.ctxMenuOpen, st.ctxMenuPos, func(menu *v.MenuItems) {
		node := findMapNode(st.Nodes, st.ctxMenuSlug)
		if node != nil {
			n := *node
			menu.Label(TruncateLabel(orDefault(n.Title, n.Slug), 24))
			if n.BookID != "" {
				if menu.Item("打开书籍").Clicked() && act.OnOpenBook != nil {
					act.OnOpenBook(n.BookID)
				}
			} else if n.Active {
				if menu.Item("打开 Wiki 条目").Clicked() && act.OnOpenWiki != nil {
					act.OnOpenWiki(n.WikiSlugOrSlug())
				}
			} else {
				if menu.Item("AI 整理此概念").Clicked() && act.OnCompileNode != nil {
					act.OnCompileNode(n.Slug)
				}
			}
			if menu.Item("围绕此概念提问").Clicked() && act.OnAskNode != nil {
				act.OnAskNode(n.Slug, orDefault(n.Title, n.Slug))
			}
			menu.Separator()
			if menu.Item("局部图谱 (1 层)").Clicked() {
				st.SelectedSlug = n.Slug
				st.LocalMode = true
				st.LocalDepth = 1
				st.RebuildVisibleAndLayout()
			}
			if menu.Item("局部图谱 (2 层)").Clicked() {
				st.SelectedSlug = n.Slug
				st.LocalMode = true
				st.LocalDepth = 2
				st.RebuildVisibleAndLayout()
			}
			if st.LocalMode {
				if menu.Item("显示全局图谱").Clicked() {
					st.LocalMode = false
					st.RebuildVisibleAndLayout()
				}
			}
			if menu.Item("居中聚焦此节点").Clicked() {
				st.SelectedSlug = n.Slug
				st.CenterOnNode(n.Slug)
			}
			if menu.Item("固定节点位置").Checked(n.Pinned).Clicked() {
				st.ToggleNodePin(n.Slug)
			}
			menu.Separator()
			if menu.Item("选中以合并别名").Clicked() {
				st.SelectedSlug = n.Slug
				st.ShowMergeInput = true
				if act.OnSelectNode != nil {
					act.OnSelectNode(n.Slug)
				}
			}
			return
		}

		// Blank canvas context menu.
		menu.Label("知识地图画布")
		if menu.Item("适应全部节点").Clicked() {
			st.FitToCanvas()
			if act.OnResetView != nil {
				act.OnResetView()
			}
		}
		if menu.Item("重新排布").Clicked() {
			RunInitialLayout(st.Nodes, st.Edges, st.Physics, 110)
			st.FitToCanvas()
		}
		menu.Separator()
		if menu.Item("仅显示已有 Wiki").Checked(st.OnlyCompiled).Clicked() {
			st.OnlyCompiled = !st.OnlyCompiled
			st.RebuildVisibleAndLayout()
		}
		if menu.Item("隐藏孤立节点").Checked(st.HideOrphans).Clicked() {
			st.HideOrphans = !st.HideOrphans
			st.RebuildVisibleAndLayout()
		}
		if menu.Item("显示双向链接箭头").Checked(st.ShowArrows).Clicked() {
			st.ShowArrows = !st.ShowArrows
		}
		if menu.Item("显示概念共现连线").Checked(st.ShowCooccur).Clicked() {
			st.ShowCooccur = !st.ShowCooccur
			st.RebuildVisibleAndLayout()
		}
		menu.Separator()
		if menu.Item("图谱显示设置").Checked(st.ShowSettings).Clicked() {
			st.ShowSettings = !st.ShowSettings
		}
	})
}
