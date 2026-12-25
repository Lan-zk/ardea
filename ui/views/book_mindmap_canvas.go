package views

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

const (
	mmLayoutBalanced = "balanced"
	mmLayoutRight    = "right"
	mmLayoutDown     = "down"

	mmCrossFocus = "focus"
	mmCrossAll   = "all"
	mmCrossOff   = "off"

	mmMinZoom float32 = 0.22
	mmMaxZoom float32 = 2.50

	mmMiniWidth  float32 = 172
	mmMiniHeight float32 = 108
	mmMiniMargin float32 = 12
)

type mmLayoutNode struct {
	id         string
	parentID   string // layout tree parent (cycle-broken)
	depth      int
	side       int // 1 right, -1 left, 0 center/down
	branchIdx  int
	hasKids    bool
	collapsed  bool
	descCount  int
	selfMatch  bool
	dimmed     bool
	isRoot     bool
	isBranch   bool
	basePos    gfx.Point
	pos        gfx.Point // basePos + effective drag offset
	w          float32
	h          float32
	titleLines []string
	subLine    string
	metaLabel  string
	countLabel string
	badgeGroup string
	badgeLabel string
	node       model.MindmapNode
}

type mmCrossPillHit struct {
	fromID   string
	toID     string
	label    string
	rect     gfx.Rect
	touching bool
}

func mmBranchColor(tok Tokens, idx int) (stroke, soft gfx.Color) {
	if tok.Dark {
		switch idx % 6 {
		case 0:
			return gfx.RGB(107, 169, 159), gfx.RGBA(107, 169, 159, 0.16)
		case 1:
			return gfx.RGB(223, 162, 85), gfx.RGBA(223, 162, 85, 0.16)
		case 2:
			return gfx.RGB(185, 149, 236), gfx.RGBA(185, 149, 236, 0.16)
		case 3:
			return gfx.RGB(110, 194, 172), gfx.RGBA(110, 194, 172, 0.16)
		case 4:
			return gfx.RGB(124, 176, 214), gfx.RGBA(124, 176, 214, 0.16)
		default:
			return gfx.RGB(224, 128, 120), gfx.RGBA(224, 128, 120, 0.16)
		}
	}
	switch idx % 6 {
	case 0:
		return gfx.RGB(47, 109, 125), gfx.RGBA(47, 109, 125, 0.10)
	case 1:
		return gfx.RGB(176, 115, 42), gfx.RGBA(176, 115, 42, 0.10)
	case 2:
		return gfx.RGB(114, 83, 158), gfx.RGBA(114, 83, 158, 0.10)
	case 3:
		return gfx.RGB(54, 120, 103), gfx.RGBA(54, 120, 103, 0.10)
	case 4:
		return gfx.RGB(55, 91, 120), gfx.RGBA(55, 91, 120, 0.10)
	default:
		return gfx.RGB(176, 82, 74), gfx.RGBA(176, 82, 74, 0.10)
	}
}

func mmCrossModeLabel(mode string) string {
	switch mode {
	case mmCrossAll:
		return "跨枝线：全部"
	case mmCrossOff:
		return "跨枝线：隐藏"
	default:
		return "跨枝线：聚焦"
	}
}

func mmNextCrossMode(mode string) string {
	switch mode {
	case mmCrossFocus:
		return mmCrossAll
	case mmCrossAll:
		return mmCrossOff
	default:
		return mmCrossFocus
	}
}

func mmClamp(val, lo, hi float32) float32 {
	if val < lo {
		return lo
	}
	if val > hi {
		return hi
	}
	return val
}

func mmDataSignature(mm *model.BookMindmap) string {
	if mm == nil {
		return ""
	}
	firstID := ""
	if len(mm.Nodes) > 0 {
		firstID = mm.Nodes[0].ID
	}
	return fmt.Sprintf("%s|%s|%d|%d|%s", mm.BookID, mm.RevisionID, len(mm.Nodes), len(mm.Edges), firstID)
}

// EnsureCanvasDefaults initializes zero-value-safe canvas defaults and binds handlers to st.
func (st *BookMindmapViewState) EnsureCanvasDefaults() {
	if st.LayoutMode != mmLayoutBalanced && st.LayoutMode != mmLayoutRight && st.LayoutMode != mmLayoutDown {
		st.LayoutMode = mmLayoutBalanced
	}
	if st.CrossEdgeMode != mmCrossFocus && st.CrossEdgeMode != mmCrossAll && st.CrossEdgeMode != mmCrossOff {
		st.CrossEdgeMode = mmCrossFocus
	}
	if st.Zoom <= 0 {
		st.Zoom = 1.0
	}
	st.Zoom = mmClamp(st.Zoom, mmMinZoom, mmMaxZoom)
	if st.CollapsedNodes == nil {
		st.CollapsedNodes = map[string]bool{}
	}
	if st.DragOffsets == nil {
		st.DragOffsets = map[string]gfx.Point{}
	}
	if st.BadgeFilter == "" {
		st.BadgeFilter = "all"
	}
	if !st.handlersSet {
		st.hoveredCrossIdx = -1
		st.initCanvasHandlers()
		st.handlersSet = true
	}
	sig := mmDataSignature(st.Mindmap)
	if sig != st.lastDataSig {
		st.lastDataSig = sig
		st.lastLayoutKey = ""
		st.DragOffsets = map[string]gfx.Point{}
		st.layoutNodes = nil
		st.layoutByID = nil
		st.crossPills = nil
		st.needFit = true
		if st.Mindmap != nil && len(st.Mindmap.Nodes) > 0 {
			found := false
			for _, n := range st.Mindmap.Nodes {
				if n.ID == st.SelectedNodeID {
					found = true
					break
				}
			}
			if !found {
				st.SelectedNodeID = st.Mindmap.Nodes[0].ID
				for _, n := range st.Mindmap.Nodes {
					if n.NodeKind != "structural_group" {
						st.SelectedNodeID = n.ID
						break
					}
				}
			}
		} else {
			st.SelectedNodeID = ""
		}
	}
}

func (st *BookMindmapViewState) layoutCacheKey() string {
	var collapsed []string
	for k, val := range st.CollapsedNodes {
		if val {
			collapsed = append(collapsed, k)
		}
	}
	sort.Strings(collapsed)
	return fmt.Sprintf("%s|%s|%s|%s|%s",
		st.lastDataSig,
		st.LayoutMode,
		strings.ToLower(strings.TrimSpace(st.SearchQuery)),
		st.BadgeFilter,
		strings.Join(collapsed, ","),
	)
}

func (st *BookMindmapViewState) worldToScreen(wx, wy float32) (float32, float32) {
	cx := st.canvasRect.X + st.canvasRect.Width*0.5
	cy := st.canvasRect.Y + st.canvasRect.Height*0.5
	return cx + (wx+st.PanX)*st.Zoom, cy + (wy+st.PanY)*st.Zoom
}

func (st *BookMindmapViewState) screenToWorld(sx, sy float32) (float32, float32) {
	cx := st.canvasRect.X + st.canvasRect.Width*0.5
	cy := st.canvasRect.Y + st.canvasRect.Height*0.5
	z := st.Zoom
	if z <= 0 {
		z = 1
	}
	return (sx-cx)/z - st.PanX, (sy-cy)/z - st.PanY
}

// FitMindmapToCanvas frames all visible laid-out nodes comfortably inside canvasRect.
func (st *BookMindmapViewState) FitMindmapToCanvas() {
	if len(st.layoutNodes) == 0 || st.canvasRect.Width <= 40 || st.canvasRect.Height <= 40 {
		st.needFit = true
		return
	}
	bw := st.worldBBox.Width
	bh := st.worldBBox.Height
	if bw < 120 {
		bw = 120
	}
	if bh < 80 {
		bh = 80
	}
	padW := float32(64)
	padH := float32(64)
	availW := st.canvasRect.Width - padW
	availH := st.canvasRect.Height - padH
	if availW < 40 {
		availW = st.canvasRect.Width
	}
	if availH < 40 {
		availH = st.canvasRect.Height
	}
	zx := availW / bw
	zy := availH / bh
	z := zx
	if zy < z {
		z = zy
	}
	st.Zoom = mmClamp(z, 0.25, 1.10)
	cx := st.worldBBox.X + st.worldBBox.Width*0.5
	cy := st.worldBBox.Y + st.worldBBox.Height*0.5
	st.PanX = -cx
	st.PanY = -cy
	st.needFit = false
}

// CenterMindmapOnNode pans the camera smoothly to center on the given node ID.
func (st *BookMindmapViewState) CenterMindmapOnNode(nodeID string) {
	if idx, ok := st.layoutByID[nodeID]; ok && idx >= 0 && idx < len(st.layoutNodes) {
		n := st.layoutNodes[idx]
		st.PanX = -(n.pos.X + n.w*0.5)
		st.PanY = -(n.pos.Y + n.h*0.5)
		st.needFit = false
	}
}

// ZoomMindmapAt zooms around screen point (sx, sy) keeping that world point fixed.
func (st *BookMindmapViewState) ZoomMindmapAt(nextZoom, sx, sy float32) {
	nextZoom = mmClamp(nextZoom, mmMinZoom, mmMaxZoom)
	if st.canvasRect.Width <= 0 || st.canvasRect.Height <= 0 {
		st.Zoom = nextZoom
		return
	}
	wxBefore, wyBefore := st.screenToWorld(sx, sy)
	st.Zoom = nextZoom
	cx := st.canvasRect.X + st.canvasRect.Width*0.5
	cy := st.canvasRect.Y + st.canvasRect.Height*0.5
	st.PanX = (sx-cx)/st.Zoom - wxBefore
	st.PanY = (sy-cy)/st.Zoom - wyBefore
	st.needFit = false
}

// ResetMindmapTo100 centers the current world bbox at 100% zoom.
func (st *BookMindmapViewState) ResetMindmapTo100() {
	st.Zoom = 1.0
	if len(st.layoutNodes) > 0 {
		st.PanX = -(st.worldBBox.X + st.worldBBox.Width*0.5)
		st.PanY = -(st.worldBBox.Y + st.worldBBox.Height*0.5)
	} else {
		st.PanX = 0
		st.PanY = 0
	}
	st.needFit = false
}

func mmSplitRootTitle(title string) (main, sub string) {
	t := strings.TrimSpace(title)
	if t == "" {
		return "思维导图", ""
	}
	for _, pair := range [][2]string{{"（", "）"}, {"(", ")"}} {
		if idx := strings.Index(t, pair[0]); idx > 0 {
			m := strings.TrimSpace(t[:idx])
			rest := strings.TrimSpace(t[idx+len(pair[0]):])
			rest = strings.TrimSuffix(rest, pair[1])
			if m != "" {
				return m, strings.TrimSpace(rest)
			}
		}
	}
	return t, ""
}

func mmWrapTitle(canvas *gfx.Canvas, text string, fontSize, weight, maxW float32, maxLines int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return []string{"未命名节点"}
	}
	if canvas != nil {
		lines := canvas.WrapLines(nil, text, fontSize, weight, maxW, maxLines)
		if len(lines) > 0 {
			return lines
		}
	}
	// Deterministic fallback for headless unit tests without a Canvas measurer.
	runesPerLine := int(maxW / (fontSize * 0.95))
	if runesPerLine < 4 {
		runesPerLine = 4
	}
	rs := []rune(text)
	var out []string
	for len(rs) > 0 && len(out) < maxLines {
		n := runesPerLine
		if n > len(rs) {
			n = len(rs)
		}
		if len(out) == maxLines-1 && n < len(rs) {
			if n > 1 {
				out = append(out, string(rs[:n-1])+"…")
			} else {
				out = append(out, string(rs[:n])+"…")
			}
			break
		}
		out = append(out, string(rs[:n]))
		rs = rs[n:]
	}
	return out
}

func (st *BookMindmapViewState) ensureMindmapLayout(canvas *gfx.Canvas) {
	st.EnsureCanvasDefaults()
	if st.Mindmap == nil || len(st.Mindmap.Nodes) == 0 {
		st.layoutNodes = nil
		st.layoutByID = map[string]int{}
		st.nodeByID = map[string]model.MindmapNode{}
		st.childrenByParent = map[string][]string{}
		st.roots = nil
		st.worldBBox = gfx.Rect{}
		return
	}
	key := st.layoutCacheKey()
	if key == st.lastLayoutKey && len(st.layoutNodes) > 0 {
		return
	}
	st.computeMindmapLayout(canvas)
	st.lastLayoutKey = key
}

func (st *BookMindmapViewState) computeMindmapLayout(canvas *gfx.Canvas) {
	mm := st.Mindmap
	nodeByID := make(map[string]model.MindmapNode, len(mm.Nodes))
	nodeOrder := make([]string, 0, len(mm.Nodes))
	for _, n := range mm.Nodes {
		if _, exists := nodeByID[n.ID]; exists {
			continue
		}
		nodeByID[n.ID] = n
		nodeOrder = append(nodeOrder, n.ID)
	}

	rawKids := make(map[string][]string, len(nodeByID))
	var roots []string
	for _, id := range nodeOrder {
		n := nodeByID[id]
		if n.ParentID == "" || n.ParentID == n.ID {
			roots = append(roots, id)
			continue
		}
		if _, ok := nodeByID[n.ParentID]; !ok {
			roots = append(roots, id)
		} else {
			rawKids[n.ParentID] = append(rawKids[n.ParentID], id)
		}
	}

	// Cycle-safe DFS builds a strict spanning forest so cyclic mindmaps never loop.
	treeKids := make(map[string][]string, len(nodeByID))
	treeParent := make(map[string]string, len(nodeByID))
	visited := make(map[string]bool, len(nodeByID))
	var dfsBuild func(id string)
	dfsBuild = func(id string) {
		visited[id] = true
		for _, cid := range rawKids[id] {
			if visited[cid] {
				continue
			}
			treeKids[id] = append(treeKids[id], cid)
			treeParent[cid] = id
			dfsBuild(cid)
		}
	}
	for _, rid := range roots {
		if !visited[rid] {
			dfsBuild(rid)
		}
	}
	for _, id := range nodeOrder {
		if !visited[id] {
			roots = append(roots, id)
			dfsBuild(id)
		}
	}

	st.nodeByID = nodeByID
	st.childrenByParent = treeKids
	st.roots = roots

	// Descendant counts on full tree (for collapse badges).
	descCount := make(map[string]int, len(nodeByID))
	var countDesc func(id string) int
	countDesc = func(id string) int {
		total := 0
		for _, cid := range treeKids[id] {
			total += 1 + countDesc(cid)
		}
		descCount[id] = total
		return total
	}
	for _, rid := range roots {
		countDesc(rid)
	}

	// Filter match calculation (matching title + bound unit statements).
	q := strings.ToLower(strings.TrimSpace(st.SearchQuery))
	filtering := q != "" || (st.BadgeFilter != "" && st.BadgeFilter != "all")
	selfMatch := make(map[string]bool, len(nodeByID))
	subMatch := make(map[string]bool, len(nodeByID))
	for _, id := range nodeOrder {
		n := nodeByID[id]
		ok := mindmapFilterMatches(st.BadgeFilter, n.Display.Group)
		if ok && q != "" {
			ok = strings.Contains(strings.ToLower(n.Title), q)
			if !ok {
				for _, uid := range n.UnitIDs {
					if u, found := st.UnitsByID[uid]; found && strings.Contains(strings.ToLower(u.Statement), q) {
						ok = true
						break
					}
				}
			}
		}
		selfMatch[id] = ok
	}
	var checkSub func(id string) bool
	checkSub = func(id string) bool {
		ok := selfMatch[id]
		for _, cid := range treeKids[id] {
			if checkSub(cid) {
				ok = true
			}
		}
		subMatch[id] = ok
		return ok
	}
	for _, rid := range roots {
		checkSub(rid)
	}

	// Collect visible nodes + assign branch colors and card dimensions.
	branchOf := make(map[string]int, len(nodeByID))
	depthOf := make(map[string]int, len(nodeByID))
	visKids := make(map[string][]string, len(nodeByID))
	var visOrder []string
	var collectVis func(id string, depth, bIdx int)
	collectVis = func(id string, depth, bIdx int) {
		if filtering && depth > 0 && !subMatch[id] {
			return
		}
		if filtering && depth == 0 && !subMatch[id] {
			return
		}
		branchOf[id] = bIdx
		depthOf[id] = depth
		visOrder = append(visOrder, id)
		collapsed := st.CollapsedNodes[id] && !filtering
		if collapsed {
			return
		}
		for i, cid := range treeKids[id] {
			nextBranch := bIdx
			if depth == 0 {
				nextBranch = i % 6
			}
			if filtering && !subMatch[cid] {
				continue
			}
			visKids[id] = append(visKids[id], cid)
			collectVis(cid, depth+1, nextBranch)
		}
	}
	for i, rid := range roots {
		collectVis(rid, 0, i%6)
	}

	layoutNodes := make([]mmLayoutNode, 0, len(visOrder))
	layoutByID := make(map[string]int, len(visOrder))
	for _, id := range visOrder {
		n := nodeByID[id]
		depth := depthOf[id]
		isRoot := depth == 0
		isBranch := depth == 1
		kids := treeKids[id]
		collapsed := st.CollapsedNodes[id] && !filtering && len(kids) > 0

		ln := mmLayoutNode{
			id:        id,
			parentID:  treeParent[id],
			depth:     depth,
			branchIdx: branchOf[id],
			hasKids:   len(kids) > 0,
			collapsed: collapsed,
			descCount: descCount[id],
			selfMatch: selfMatch[id],
			dimmed:    filtering && !selfMatch[id] && !isRoot,
			isRoot:    isRoot,
			isBranch:  isBranch,
			node:      n,
		}

		if isRoot {
			main, sub := mmSplitRootTitle(n.Title)
			ln.w = 204
			ln.titleLines = mmWrapTitle(canvas, main, 15.5, gfx.WeightBold, ln.w-30, 2)
			ln.subLine = sub
			contentH := float32(len(ln.titleLines)) * 21
			if sub != "" {
				contentH += 17
			}
			ln.h = contentH + 26
			if ln.h < 62 {
				ln.h = 62
			}
		} else if isBranch {
			ln.w = 216
			ln.metaLabel = "分组"
			if len(kids) > 0 {
				ln.countLabel = fmt.Sprintf("%d 子节点", len(kids))
			}
			ln.titleLines = mmWrapTitle(canvas, orDefault(n.Title, id), 12.5, gfx.WeightSemibold, ln.w-28, 3)
			ln.h = 20 + float32(len(ln.titleLines))*17.5 + 22
			if ln.h < 62 {
				ln.h = 62
			}
		} else {
			ln.w = 236
			if n.NodeKind == "structural_group" {
				ln.badgeGroup = "group"
				ln.badgeLabel = "分组"
			} else {
				ln.badgeGroup = n.Display.Group
				ln.badgeLabel = TruncateLabel(orDefault(n.Display.Label, "未标注"), 12)
			}
			var counts []string
			if len(n.UnitIDs) > 0 {
				counts = append(counts, fmt.Sprintf("%d 单元", len(n.UnitIDs)))
			}
			if len(n.AnchorIDs) > 0 {
				counts = append(counts, fmt.Sprintf("%d 锚点", len(n.AnchorIDs)))
			}
			ln.countLabel = strings.Join(counts, " · ")
			ln.titleLines = mmWrapTitle(canvas, orDefault(n.Title, id), 11.5, gfx.WeightMedium, ln.w-24, 3)
			ln.h = 21 + float32(len(ln.titleLines))*16.5 + 22
			if ln.h < 64 {
				ln.h = 64
			}
		}
		layoutByID[id] = len(layoutNodes)
		layoutNodes = append(layoutNodes, ln)
	}

	const (
		hGapRoot  float32 = 62
		hGap      float32 = 50
		vGap      float32 = 16
		branchGap float32 = 24
		forestGap float32 = 44
	)

	subH := make(map[string]float32, len(layoutNodes))
	var measureH func(id string) float32
	measureH = func(id string) float32 {
		ln := layoutNodes[layoutByID[id]]
		kids := visKids[id]
		if len(kids) == 0 {
			subH[id] = ln.h
			return ln.h
		}
		var total float32
		for i, cid := range kids {
			if i > 0 {
				total += vGap
			}
			total += measureH(cid)
		}
		if ln.h > total {
			total = ln.h
		}
		subH[id] = total
		return total
	}

	var placeHorizontal func(id string, xAnchor, centerY float32, side, level int)
	placeHorizontal = func(id string, xAnchor, centerY float32, side, level int) {
		idx := layoutByID[id]
		ln := &layoutNodes[idx]
		ln.side = side
		x := xAnchor
		if side < 0 {
			x = xAnchor - ln.w
		}
		ln.basePos = gfx.Point{X: x, Y: centerY - ln.h*0.5}
		kids := visKids[id]
		if len(kids) == 0 {
			return
		}
		gap := vGap
		if level == 0 {
			gap = branchGap
		}
		var totalH float32
		for i, cid := range kids {
			if i > 0 {
				totalH += gap
			}
			totalH += subH[cid]
		}
		curY := centerY - totalH*0.5
		step := hGap
		if level == 0 {
			step = hGapRoot
		}
		nextX := x + ln.w + step
		if side < 0 {
			nextX = x - step
		}
		for _, cid := range kids {
			ch := subH[cid]
			placeHorizontal(cid, nextX, curY+ch*0.5, side, level+1)
			curY += ch + gap
		}
	}

	visRoots := make([]string, 0, len(roots))
	for _, rid := range roots {
		if _, ok := layoutByID[rid]; ok {
			visRoots = append(visRoots, rid)
		}
	}

	if st.LayoutMode == mmLayoutDown {
		const (
			colGap   float32 = 28
			indent   float32 = 20
			childGap float32 = 14
			levelY   float32 = 62
		)
		var forestY float32
		for ri, rid := range visRoots {
			if ri > 0 {
				forestY += forestGap
			}
			rIdx := layoutByID[rid]
			rNode := &layoutNodes[rIdx]
			rNode.side = 0
			topKids := visKids[rid]
			if len(topKids) == 0 {
				rNode.basePos = gfx.Point{X: -rNode.w * 0.5, Y: forestY}
				forestY += rNode.h
				continue
			}
			colWidths := make([]float32, len(topKids))
			var totalW float32
			for i, bid := range topKids {
				bNode := layoutNodes[layoutByID[bid]]
				maxW := bNode.w
				var walkW func(id string, depth int)
				walkW = func(id string, depth int) {
					w := layoutNodes[layoutByID[id]].w + float32(depth)*indent
					if w > maxW {
						maxW = w
					}
					for _, cid := range visKids[id] {
						walkW(cid, depth+1)
					}
				}
				for _, cid := range visKids[bid] {
					walkW(cid, 1)
				}
				colWidths[i] = maxW
				if i > 0 {
					totalW += colGap
				}
				totalW += maxW
			}
			rNode.basePos = gfx.Point{X: -rNode.w * 0.5, Y: forestY}
			branchTopY := forestY + rNode.h + levelY
			curX := -totalW * 0.5
			maxBottom := branchTopY
			for i, bid := range topKids {
				cw := colWidths[i]
				bIdx := layoutByID[bid]
				bNode := &layoutNodes[bIdx]
				bNode.side = 0
				bNode.basePos = gfx.Point{X: curX + (cw-bNode.w)*0.5, Y: branchTopY}
				curY := branchTopY + bNode.h + 32
				var placeDownKids func(pid string, depth int)
				placeDownKids = func(pid string, depth int) {
					for _, cid := range visKids[pid] {
						cIdx := layoutByID[cid]
						cNode := &layoutNodes[cIdx]
						cNode.side = 0
						cNode.basePos = gfx.Point{X: curX + float32(depth)*indent, Y: curY}
						curY += cNode.h + childGap
						placeDownKids(cid, depth+1)
					}
				}
				placeDownKids(bid, 1)
				if curY > maxBottom {
					maxBottom = curY
				}
				curX += cw + colGap
			}
			forestY = maxBottom
		}
		// Center forest vertically around 0.
		if forestY > 0 {
			shift := forestY * 0.5
			for i := range layoutNodes {
				layoutNodes[i].basePos.Y -= shift
			}
		}
	} else if st.LayoutMode == mmLayoutRight {
		var totalForestH float32
		for i, rid := range visRoots {
			if i > 0 {
				totalForestH += forestGap
			}
			totalForestH += measureH(rid)
		}
		curY := -totalForestH * 0.5
		for _, rid := range visRoots {
			h := subH[rid]
			rNode := layoutNodes[layoutByID[rid]]
			placeHorizontal(rid, -rNode.w*0.5, curY+h*0.5, 1, 0)
			curY += h + forestGap
		}
	} else {
		// Balanced XMind layout: split level-1 branches symmetrically right and left.
		if len(visRoots) == 1 {
			rid := visRoots[0]
			rIdx := layoutByID[rid]
			rNode := &layoutNodes[rIdx]
			rNode.side = 0
			rNode.basePos = gfx.Point{X: -rNode.w * 0.5, Y: -rNode.h * 0.5}
			topKids := visKids[rid]
			for _, bid := range topKids {
				measureH(bid)
			}
			split := (len(topKids) + 1) / 2
			rightKids := topKids[:split]
			leftKids := topKids[split:]

			var rightH, leftH float32
			for i, bid := range rightKids {
				if i > 0 {
					rightH += branchGap
				}
				rightH += subH[bid]
			}
			for i, bid := range leftKids {
				if i > 0 {
					leftH += branchGap
				}
				leftH += subH[bid]
			}
			yr := -rightH * 0.5
			for _, bid := range rightKids {
				h := subH[bid]
				placeHorizontal(bid, rNode.w*0.5+hGapRoot, yr+h*0.5, 1, 1)
				yr += h + branchGap
			}
			yl := -leftH * 0.5
			for _, bid := range leftKids {
				h := subH[bid]
				placeHorizontal(bid, -rNode.w*0.5-hGapRoot, yl+h*0.5, -1, 1)
				yl += h + branchGap
			}
		} else {
			var totalForestH float32
			for i, rid := range visRoots {
				if i > 0 {
					totalForestH += forestGap
				}
				totalForestH += measureH(rid)
			}
			curY := -totalForestH * 0.5
			for _, rid := range visRoots {
				h := subH[rid]
				rNode := layoutNodes[layoutByID[rid]]
				placeHorizontal(rid, -rNode.w*0.5, curY+h*0.5, 1, 0)
				curY += h + forestGap
			}
		}
	}

	st.layoutNodes = layoutNodes
	st.layoutByID = layoutByID
	st.applyDragOffsets()
}

func (st *BookMindmapViewState) applyDragOffsets() {
	if len(st.layoutNodes) == 0 {
		st.worldBBox = gfx.Rect{}
		return
	}
	effOff := func(id string) gfx.Point {
		var dx, dy float32
		cur := id
		for guard := 0; cur != "" && guard < 64; guard++ {
			if off, ok := st.DragOffsets[cur]; ok {
				dx += off.X
				dy += off.Y
			}
			idx, ok := st.layoutByID[cur]
			if !ok {
				break
			}
			cur = st.layoutNodes[idx].parentID
		}
		return gfx.Point{X: dx, Y: dy}
	}

	minX := float32(math.MaxFloat32)
	minY := float32(math.MaxFloat32)
	maxX := float32(-math.MaxFloat32)
	maxY := float32(-math.MaxFloat32)
	for i := range st.layoutNodes {
		ln := &st.layoutNodes[i]
		off := effOff(ln.id)
		ln.pos = gfx.Point{X: ln.basePos.X + off.X, Y: ln.basePos.Y + off.Y}
		if ln.pos.X < minX {
			minX = ln.pos.X
		}
		if ln.pos.Y < minY {
			minY = ln.pos.Y
		}
		if ln.pos.X+ln.w > maxX {
			maxX = ln.pos.X + ln.w
		}
		if ln.pos.Y+ln.h > maxY {
			maxY = ln.pos.Y + ln.h
		}
	}
	st.worldBBox = gfx.Rect{X: minX, Y: minY, Width: maxX - minX, Height: maxY - minY}
}

func (st *BookMindmapViewState) nodeScreenRect(ln mmLayoutNode) gfx.Rect {
	sx, sy := st.worldToScreen(ln.pos.X, ln.pos.Y)
	return gfx.Rect{X: sx, Y: sy, Width: ln.w * st.Zoom, Height: ln.h * st.Zoom}
}

func (st *BookMindmapViewState) collapsePillRect(ln mmLayoutNode) (gfx.Rect, bool) {
	if !ln.hasKids || ln.isRoot {
		return gfx.Rect{}, false
	}
	nr := st.nodeScreenRect(ln)
	w := float32(20)
	h := float32(20)
	if ln.collapsed {
		label := fmt.Sprintf("+%d", ln.descCount)
		w = float32(16 + utf8.RuneCountInString(label)*5)
		if w < 24 {
			w = 24
		}
	}
	var cx, cy float32
	if st.LayoutMode == mmLayoutDown {
		cx = nr.X + 12*st.Zoom
		cy = nr.Y + nr.Height
	} else if ln.side < 0 {
		cx = nr.X
		cy = nr.Y + nr.Height*0.5
	} else {
		cx = nr.X + nr.Width
		cy = nr.Y + nr.Height*0.5
	}
	return gfx.Rect{X: cx - w*0.5, Y: cy - h*0.5, Width: w, Height: h}, true
}

func ptInRect(x, y float32, r gfx.Rect) bool {
	return x >= r.X && x <= r.X+r.Width && y >= r.Y && y <= r.Y+r.Height
}

func (st *BookMindmapViewState) hitTestCollapse(sx, sy float32) string {
	for i := len(st.layoutNodes) - 1; i >= 0; i-- {
		ln := st.layoutNodes[i]
		r, ok := st.collapsePillRect(ln)
		if !ok {
			continue
		}
		pad := float32(4)
		hit := gfx.Rect{X: r.X - pad, Y: r.Y - pad, Width: r.Width + pad*2, Height: r.Height + pad*2}
		if ptInRect(sx, sy, hit) {
			return ln.id
		}
	}
	return ""
}

func (st *BookMindmapViewState) hitTestCrossPill(sx, sy float32) int {
	for i := len(st.crossPills) - 1; i >= 0; i-- {
		if ptInRect(sx, sy, st.crossPills[i].rect) {
			return i
		}
	}
	return -1
}

func (st *BookMindmapViewState) hitTestNode(sx, sy float32) string {
	for i := len(st.layoutNodes) - 1; i >= 0; i-- {
		if ptInRect(sx, sy, st.nodeScreenRect(st.layoutNodes[i])) {
			return st.layoutNodes[i].id
		}
	}
	return ""
}

func (st *BookMindmapViewState) panFromMinimap(sx, sy float32) {
	if st.miniScale <= 0 || st.miniRect.Width <= 0 {
		return
	}
	wx := (sx - st.miniOx) / st.miniScale
	wy := (sy - st.miniOy) / st.miniScale
	st.PanX = -wx
	st.PanY = -wy
	st.needFit = false
}

func (st *BookMindmapViewState) initCanvasHandlers() {
	st.handlers.Role = gfx.RoleGroup
	st.handlers.Pointer = func(ev gfx.PointerEvent) gfx.EventResult {
		switch ev.Kind {
		case gfx.PointerDown:
			if ev.Button == gfx.PointerButtonSecondary {
				st.ctxMenuPos = gfx.Point{X: ev.X, Y: ev.Y}
				st.ctxMenuNodeID = st.hitTestNode(ev.X, ev.Y)
				if st.ctxMenuNodeID != "" {
					st.SelectedNodeID = st.ctxMenuNodeID
				}
				st.ctxMenuOpen = true
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			if ev.Button != gfx.PointerButtonPrimary {
				return gfx.EventResult{}
			}
			st.lastPtr = gfx.Point{X: ev.X, Y: ev.Y}

			if st.miniRect.Width > 0 && !st.MinimapHidden && ptInRect(ev.X, ev.Y, st.miniRect) {
				st.miniDragging = true
				st.panFromMinimap(ev.X, ev.Y)
				st.handlers.Cursor = gfx.PointerCursorGrabbing
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			if cid := st.hitTestCollapse(ev.X, ev.Y); cid != "" {
				st.CollapsedNodes[cid] = !st.CollapsedNodes[cid]
				st.lastLayoutKey = ""
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			if pi := st.hitTestCrossPill(ev.X, ev.Y); pi >= 0 && pi < len(st.crossPills) {
				hit := st.crossPills[pi]
				target := hit.toID
				if hit.toID == st.SelectedNodeID {
					target = hit.fromID
				}
				st.SelectedNodeID = target
				st.CenterMindmapOnNode(target)
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			if nid := st.hitTestNode(ev.X, ev.Y); nid != "" {
				if ev.DoubleClick() {
					if idx, ok := st.layoutByID[nid]; ok {
						ln := st.layoutNodes[idx]
						if ln.hasKids && !ln.isRoot {
							st.CollapsedNodes[nid] = !st.CollapsedNodes[nid]
							st.lastLayoutKey = ""
							return gfx.EventResult{Handled: true, Repaint: true}
						}
						if len(ln.node.AnchorIDs) > 0 && st.act.OnInspectAnchor != nil {
							st.act.OnInspectAnchor(ln.node.AnchorIDs[0])
							return gfx.EventResult{Handled: true, Repaint: true}
						}
						if ln.node.SectionID != "" && st.act.OnOpenReader != nil && st.BookID != "" {
							st.act.OnOpenReader(st.BookID, ln.node.SectionID)
							return gfx.EventResult{Handled: true, Repaint: true}
						}
					}
				}
				st.SelectedNodeID = nid
				st.draggingNodeID = nid
				st.dragMoved = false
				st.dragStartPtr = gfx.Point{X: ev.X, Y: ev.Y}
				st.dragOrigOff = st.DragOffsets[nid]
				if st.act.OnSelectNode != nil {
					if n, ok := st.nodeByID[nid]; ok {
						st.act.OnSelectNode(n)
					}
				}
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			st.panning = true
			st.handlers.Cursor = gfx.PointerCursorGrabbing
			return gfx.EventResult{Handled: true, Repaint: true}

		case gfx.PointerMove:
			if st.miniDragging {
				st.panFromMinimap(ev.X, ev.Y)
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			if st.draggingNodeID != "" {
				dx := ev.X - st.dragStartPtr.X
				dy := ev.Y - st.dragStartPtr.Y
				if !st.dragMoved && float32(math.Hypot(float64(dx), float64(dy))) > 5 {
					st.dragMoved = true
					st.handlers.Cursor = gfx.PointerCursorGrabbing
				}
				if st.dragMoved {
					z := st.Zoom
					if z <= 0 {
						z = 1
					}
					st.DragOffsets[st.draggingNodeID] = gfx.Point{
						X: st.dragOrigOff.X + dx/z,
						Y: st.dragOrigOff.Y + dy/z,
					}
					st.applyDragOffsets()
					return gfx.EventResult{Handled: true, Repaint: true}
				}
				return gfx.EventResult{Handled: true}
			}
			if st.panning {
				dx := ev.X - st.lastPtr.X
				dy := ev.Y - st.lastPtr.Y
				st.lastPtr = gfx.Point{X: ev.X, Y: ev.Y}
				z := st.Zoom
				if z <= 0 {
					z = 1
				}
				st.PanX += dx / z
				st.PanY += dy / z
				st.needFit = false
				return gfx.EventResult{Handled: true, Repaint: true}
			}
			nextCol := st.hitTestCollapse(ev.X, ev.Y)
			nextCross := -1
			nextNode := ""
			if nextCol == "" {
				nextCross = st.hitTestCrossPill(ev.X, ev.Y)
			}
			if nextCol == "" && nextCross < 0 {
				nextNode = st.hitTestNode(ev.X, ev.Y)
			}
			if nextCol != "" || nextCross >= 0 || nextNode != "" {
				st.handlers.Cursor = gfx.PointerCursorHand
			} else {
				st.handlers.Cursor = gfx.PointerCursorDefault
			}
			if nextCol != st.hoveredCollapseID || nextCross != st.hoveredCrossIdx || nextNode != st.hoveredNodeID {
				st.hoveredCollapseID = nextCol
				st.hoveredCrossIdx = nextCross
				st.hoveredNodeID = nextNode
				return gfx.EventResult{Repaint: true}
			}
			return gfx.EventResult{}

		case gfx.PointerUp, gfx.PointerExit:
			changed := st.panning || st.miniDragging || st.draggingNodeID != ""
			st.panning = false
			st.miniDragging = false
			st.draggingNodeID = ""
			st.dragMoved = false
			st.handlers.Cursor = gfx.PointerCursorDefault
			if ev.Kind == gfx.PointerExit && (st.hoveredNodeID != "" || st.hoveredCollapseID != "" || st.hoveredCrossIdx >= 0) {
				st.hoveredNodeID = ""
				st.hoveredCollapseID = ""
				st.hoveredCrossIdx = -1
				changed = true
			}
			return gfx.EventResult{Handled: changed, Repaint: changed}
		}
		return gfx.EventResult{}
	}

	st.handlers.Scroll = func(ev gfx.ScrollEvent) gfx.EventResult {
		if st.canvasRect.Width <= 0 || (ev.DeltaX == 0 && ev.DeltaY == 0) {
			return gfx.EventResult{}
		}
		// Precision trackpad without Ctrl/Cmd pans smoothly; classic wheel or Ctrl/Cmd+scroll zooms at cursor.
		if ev.Precise && ev.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) == 0 {
			z := st.Zoom
			if z <= 0 {
				z = 1
			}
			st.PanX -= ev.DeltaX / z
			st.PanY -= ev.DeltaY / z
			st.needFit = false
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if ev.DeltaY == 0 {
			return gfx.EventResult{}
		}
		factor := float32(math.Exp(float64(-ev.DeltaY) * 0.0022))
		st.ZoomMindmapAt(st.Zoom*factor, ev.X, ev.Y)
		return gfx.EventResult{Handled: true, Repaint: true}
	}

	st.handlers.Key = func(ev gfx.KeyEvent) gfx.EventResult {
		if ev.Release {
			return gfx.EventResult{}
		}
		switch ev.Text {
		case "+", "=":
			st.ZoomMindmapAt(st.Zoom*1.18, st.canvasRect.X+st.canvasRect.Width*0.5, st.canvasRect.Y+st.canvasRect.Height*0.5)
			return gfx.EventResult{Handled: true, Repaint: true}
		case "-":
			st.ZoomMindmapAt(st.Zoom/1.18, st.canvasRect.X+st.canvasRect.Width*0.5, st.canvasRect.Y+st.canvasRect.Height*0.5)
			return gfx.EventResult{Handled: true, Repaint: true}
		case "0":
			st.FitMindmapToCanvas()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		idx, ok := st.layoutByID[st.SelectedNodeID]
		if !ok || len(st.layoutNodes) == 0 {
			return gfx.EventResult{}
		}
		cur := st.layoutNodes[idx]
		switch ev.Key {
		case gfx.KeySpace:
			if cur.hasKids && !cur.isRoot {
				st.CollapsedNodes[cur.id] = !st.CollapsedNodes[cur.id]
				st.lastLayoutKey = ""
				return gfx.EventResult{Handled: true, Repaint: true}
			}
		case gfx.KeyUp, gfx.KeyDown:
			if cur.parentID == "" {
				return gfx.EventResult{}
			}
			kids := st.childrenByParent[cur.parentID]
			var visSibs []string
			for _, cid := range kids {
				if _, vis := st.layoutByID[cid]; vis {
					visSibs = append(visSibs, cid)
				}
			}
			pos := -1
			for i, sid := range visSibs {
				if sid == cur.id {
					pos = i
					break
				}
			}
			if pos >= 0 {
				next := pos + 1
				if ev.Key == gfx.KeyUp {
					next = pos - 1
				}
				if next >= 0 && next < len(visSibs) {
					st.SelectedNodeID = visSibs[next]
					st.CenterMindmapOnNode(st.SelectedNodeID)
					return gfx.EventResult{Handled: true, Repaint: true}
				}
			}
		case gfx.KeyLeft, gfx.KeyRight:
			if cur.isRoot {
				kids := st.childrenByParent[cur.id]
				for _, cid := range kids {
					ci, vis := st.layoutByID[cid]
					if !vis {
						continue
					}
					cSide := st.layoutNodes[ci].side
					if st.LayoutMode != mmLayoutBalanced || (ev.Key == gfx.KeyRight && cSide >= 0) || (ev.Key == gfx.KeyLeft && cSide < 0) {
						st.SelectedNodeID = cid
						st.CenterMindmapOnNode(cid)
						return gfx.EventResult{Handled: true, Repaint: true}
					}
				}
				return gfx.EventResult{}
			}
			goChild := (ev.Key == gfx.KeyRight && cur.side >= 0) || (ev.Key == gfx.KeyLeft && cur.side < 0)
			if goChild {
				kids := st.childrenByParent[cur.id]
				if len(kids) > 0 {
					if st.CollapsedNodes[cur.id] {
						delete(st.CollapsedNodes, cur.id)
						st.lastLayoutKey = ""
					}
					st.SelectedNodeID = kids[0]
					if _, vis := st.layoutByID[kids[0]]; vis {
						st.CenterMindmapOnNode(kids[0])
					}
					return gfx.EventResult{Handled: true, Repaint: true}
				}
			} else if cur.parentID != "" {
				st.SelectedNodeID = cur.parentID
				st.CenterMindmapOnNode(cur.parentID)
				return gfx.EventResult{Handled: true, Repaint: true}
			}
		}
		return gfx.EventResult{}
	}
}

func drawBookMindmapCanvas(dc *v.DrawContext, tok Tokens, st *BookMindmapViewState) {
	st.canvasRect = dc.Rect
	st.ensureMindmapLayout(dc.Canvas)
	if st.needFit && len(st.layoutNodes) > 0 {
		st.FitMindmapToCanvas()
	}

	dc.Canvas.Clip(dc.Rect)
	defer dc.Canvas.Unclip()

	w, h := dc.Rect.Width, dc.Rect.Height
	if len(st.layoutNodes) == 0 {
		msg := "没有符合当前筛选条件的导图节点，可清空关键词或切回「全部」。"
		if st.Mindmap == nil || len(st.Mindmap.Nodes) == 0 {
			msg = "当前版本尚未产出导图节点，可切换至「二维矩阵」查看。"
		}
		dc.Canvas.LabelCenter(msg, dc.Rect, gfx.TextStyle{Size: 13, Color: tok.TextMuted})
		st.miniRect = gfx.Rect{}
		st.crossPills = nil
		return
	}

	// Subtle dot matrix background synced to camera pan/zoom.
	if st.Zoom >= 0.35 {
		step := float32(26) * st.Zoom
		if step < 14 {
			step = 14
		}
		if step > 48 {
			step = 48
		}
		dotCol := tok.Border.WithAlpha(0.55)
		if tok.Dark {
			dotCol = tok.TextMuted.WithAlpha(0.14)
		}
		ox := float32(math.Mod(float64(w*0.5+st.PanX*st.Zoom), float64(step)))
		oy := float32(math.Mod(float64(h*0.5+st.PanY*st.Zoom), float64(step)))
		if ox < 0 {
			ox += step
		}
		if oy < 0 {
			oy += step
		}
		dotSz := mmClamp(1.3*st.Zoom, 1.0, 1.8)
		for gx := ox; gx < w; gx += step {
			for gy := oy; gy < h; gy += step {
				dc.Canvas.Fill(gfx.Rect{X: dc.Rect.X + gx, Y: dc.Rect.Y + gy, Width: dotSz, Height: dotSz}, dotCol)
			}
		}
	}

	// Pass 1: Organic cubic Bezier branch strokes grouped by branch color.
	var branchPaths [6]gfx.PathBuilder
	var rootPaths [6]gfx.PathBuilder
	for _, ln := range st.layoutNodes {
		if ln.parentID == "" {
			continue
		}
		pIdx, ok := st.layoutByID[ln.parentID]
		if !ok {
			continue
		}
		pn := st.layoutNodes[pIdx]
		pr := st.nodeScreenRect(pn)
		cr := st.nodeScreenRect(ln)
		pb := &branchPaths[ln.branchIdx%6]
		if pn.isRoot {
			pb = &rootPaths[ln.branchIdx%6]
		}
		if st.LayoutMode == mmLayoutDown {
			if pn.isRoot {
				sx := pr.X + pr.Width*0.5 - dc.Rect.X
				sy := pr.Y + pr.Height - dc.Rect.Y
				ex := cr.X + cr.Width*0.5 - dc.Rect.X
				ey := cr.Y - dc.Rect.Y
				my := sy + (ey-sy)*0.5
				pb.MoveTo(sx, sy)
				pb.CubicTo(sx, my, ex, my, ex, ey)
			} else {
				trunkX := pr.X + 12*st.Zoom - dc.Rect.X
				startY := pr.Y + pr.Height - dc.Rect.Y
				endY := cr.Y + cr.Height*0.5 - dc.Rect.Y
				endX := cr.X - dc.Rect.X
				r := mmClamp((endY-startY)*0.3, 2, 10*st.Zoom)
				if endX-trunkX < r {
					r = mmClamp(endX-trunkX, 0, r)
				}
				pb.MoveTo(trunkX, startY)
				pb.LineTo(trunkX, endY-r)
				pb.QuadTo(trunkX, endY, trunkX+r, endY)
				pb.LineTo(endX, endY)
			}
		} else {
			side := ln.side
			if side == 0 {
				side = 1
			}
			var sx, ex float32
			if side >= 0 {
				sx = pr.X + pr.Width - dc.Rect.X
				ex = cr.X - dc.Rect.X
			} else {
				sx = pr.X - dc.Rect.X
				ex = cr.X + cr.Width - dc.Rect.X
			}
			sy := pr.Y + pr.Height*0.5 - dc.Rect.Y
			ey := cr.Y + cr.Height*0.5 - dc.Rect.Y
			mx := sx + (ex-sx)*0.52
			pb.MoveTo(sx, sy)
			pb.CubicTo(mx, sy, mx, ey, ex, ey)
		}
	}
	rootSW := mmClamp(3.0*st.Zoom, 1.4, 3.8)
	subSW := mmClamp(2.0*st.Zoom, 1.0, 2.8)
	for i := 0; i < 6; i++ {
		col, _ := mmBranchColor(tok, i)
		if rootPaths[i].Len() > 0 {
			dc.Canvas.DrawPath(rootPaths[i].Path(w, h), dc.Rect, gfx.PathStyle{
				Stroke: col.WithAlpha(0.84), StrokeWidth: rootSW, Cap: gfx.CapRound, Join: gfx.JoinRound,
			})
		}
		if branchPaths[i].Len() > 0 {
			dc.Canvas.DrawPath(branchPaths[i].Path(w, h), dc.Rect, gfx.PathStyle{
				Stroke: col.WithAlpha(0.76), StrokeWidth: subSW, Cap: gfx.CapRound, Join: gfx.JoinRound,
			})
		}
	}

	// Pass 2: Cross-branch semantic dashed arcs & clickable midpoint pills.
	st.crossPills = st.crossPills[:0]
	if st.CrossEdgeMode != mmCrossOff && st.Mindmap != nil && len(st.Mindmap.Edges) > 0 {
		var dimCross, focusCross, dimArrow, focusArrow gfx.PathBuilder
		for _, e := range st.Mindmap.Edges {
			fi, okF := st.layoutByID[e.FromID]
			ti, okT := st.layoutByID[e.ToID]
			if !okF || !okT || fi == ti {
				continue
			}
			touching := e.FromID == st.SelectedNodeID || e.ToID == st.SelectedNodeID
			if st.CrossEdgeMode == mmCrossFocus && !touching {
				continue
			}
			fr := st.nodeScreenRect(st.layoutNodes[fi])
			tr := st.nodeScreenRect(st.layoutNodes[ti])
			fcx, fcy := fr.X+fr.Width*0.5, fr.Y+fr.Height*0.5
			tcx, tcy := tr.X+tr.Width*0.5, tr.Y+tr.Height*0.5

			var p1, p2 gfx.Point
			verticalPair := float32(math.Abs(float64(fcx-tcx))) < max(fr.Width, tr.Width)*0.85
			if verticalPair {
				outRight := st.layoutNodes[fi].side >= 0
				if st.LayoutMode == mmLayoutDown {
					outRight = true
				}
				if outRight {
					p1 = gfx.Point{X: fr.X + fr.Width - dc.Rect.X, Y: fcy - dc.Rect.Y}
					p2 = gfx.Point{X: tr.X + tr.Width - dc.Rect.X, Y: tcy - dc.Rect.Y}
				} else {
					p1 = gfx.Point{X: fr.X - dc.Rect.X, Y: fcy - dc.Rect.Y}
					p2 = gfx.Point{X: tr.X - dc.Rect.X, Y: tcy - dc.Rect.Y}
				}
			} else if tcx > fcx {
				p1 = gfx.Point{X: fr.X + fr.Width - dc.Rect.X, Y: fcy - dc.Rect.Y}
				p2 = gfx.Point{X: tr.X - dc.Rect.X, Y: tcy - dc.Rect.Y}
			} else {
				p1 = gfx.Point{X: fr.X - dc.Rect.X, Y: fcy - dc.Rect.Y}
				p2 = gfx.Point{X: tr.X + tr.Width - dc.Rect.X, Y: tcy - dc.Rect.Y}
			}

			dx, dy := p2.X-p1.X, p2.Y-p1.Y
			dist := float32(math.Hypot(float64(dx), float64(dy)))
			if dist < 1 {
				dist = 1
			}
			midX, midY := (p1.X+p2.X)*0.5, (p1.Y+p2.Y)*0.5
			var ctrlX, ctrlY float32
			if verticalPair {
				bow := float32(44) * mmClamp(st.Zoom, 0.55, 1.15)
				if st.layoutNodes[fi].side < 0 && st.LayoutMode != mmLayoutDown {
					bow = -bow
				}
				ctrlX, ctrlY = midX+bow, midY
			} else {
				bow := mmClamp(dist*0.20, 26, 76)
				ctrlX, ctrlY = midX+(-dy/dist)*bow, midY+(dx/dist)*bow
			}
			path := &dimCross
			arrow := &dimArrow
			if touching {
				path = &focusCross
				arrow = &focusArrow
			}
			path.MoveTo(p1.X, p1.Y)
			path.QuadTo(ctrlX, ctrlY, p2.X, p2.Y)
			addArrowHead(arrow, ctrlX, ctrlY, p2.X, p2.Y, 2)

			if touching || st.CrossEdgeMode == mmCrossAll {
				lx := dc.Rect.X + 0.25*p1.X + 0.5*ctrlX + 0.25*p2.X
				ly := dc.Rect.Y + 0.25*p1.Y + 0.5*ctrlY + 0.25*p2.Y
				label := EvidenceRelationLabel(e.Relation)
				tw := dc.Canvas.TextWidth(label, 10) + 12
				if tw < 34 {
					tw = 34
				}
				pr := gfx.Rect{X: lx - tw*0.5, Y: ly - 9, Width: tw, Height: 18}
				st.crossPills = append(st.crossPills, mmCrossPillHit{
					fromID: e.FromID, toID: e.ToID, label: label, rect: pr, touching: touching,
				})
			}
		}
		if dimCross.Len() > 0 {
			dc.Canvas.DrawPath(dimCross.Path(w, h), dc.Rect, gfx.PathStyle{
				Stroke: tok.TextFaint.WithAlpha(0.28), StrokeWidth: 1.1, Dashed: true,
			})
		}
		if dimArrow.Len() > 0 {
			dc.Canvas.DrawPath(dimArrow.Path(w, h), dc.Rect, gfx.PathStyle{Fill: tok.TextFaint.WithAlpha(0.35)})
		}
		if focusCross.Len() > 0 {
			dc.Canvas.DrawPath(focusCross.Path(w, h), dc.Rect, gfx.PathStyle{
				Stroke: tok.Accent.WithAlpha(0.92), StrokeWidth: 1.8, Dashed: true,
			})
		}
		if focusArrow.Len() > 0 {
			dc.Canvas.DrawPath(focusArrow.Path(w, h), dc.Rect, gfx.PathStyle{Fill: tok.Accent})
		}
		for i, pill := range st.crossPills {
			bg := tok.Surface.WithAlpha(0.92)
			border := tok.Border
			fg := tok.TextMuted
			if pill.touching || i == st.hoveredCrossIdx {
				bg = tok.AccentSoft
				border = tok.Accent
				fg = tok.AccentText
			}
			dc.Canvas.RoundedBorder(pill.rect, 9, 1, border, bg)
			dc.Canvas.LabelCenter(pill.label, pill.rect, gfx.TextStyle{Size: 10, Weight: gfx.WeightSemibold, Color: fg})
		}
	}

	// Pass 3: Tiered XMind Node Cards + Quantized Text + Zoom LOD + Collapse Pills.
	for _, ln := range st.layoutNodes {
		nr := st.nodeScreenRect(ln)
		if nr.X+nr.Width < dc.Rect.X-30 || nr.X > dc.Rect.X+w+30 ||
			nr.Y+nr.Height < dc.Rect.Y-30 || nr.Y > dc.Rect.Y+h+30 {
			continue
		}
		bCol, bSoft := mmBranchColor(tok, ln.branchIdx)
		alpha := float32(1.0)
		if ln.dimmed {
			alpha = 0.24
		}
		selected := ln.id == st.SelectedNodeID
		hovered := ln.id == st.hoveredNodeID
		dragging := ln.id == st.draggingNodeID && st.dragMoved
		radius := mmClamp(10*st.Zoom, 4, 14)

		if selected {
			halo := gfx.Rect{X: nr.X - 4, Y: nr.Y - 4, Width: nr.Width + 8, Height: nr.Height + 8}
			dc.Canvas.Rounded(halo, radius+3, tok.Accent.WithAlpha(0.18))
		}

		if dragging {
			dc.Canvas.ElevateFaded(nr, radius, gfx.ShadowMD, alpha)
		} else if ln.isRoot {
			dc.Canvas.ElevateFaded(nr, radius, gfx.ShadowMD, alpha)
		} else {
			dc.Canvas.ElevateFaded(nr, radius, gfx.ShadowSM, alpha)
		}

		if ln.isRoot {
			rootR := mmClamp(14*st.Zoom, 6, 18)
			from := gfx.RGB(45, 85, 102).WithAlpha(alpha)
			to := gfx.RGB(61, 109, 126).WithAlpha(alpha)
			if tok.Dark {
				from = gfx.RGB(39, 83, 86).WithAlpha(alpha)
				to = gfx.RGB(53, 110, 106).WithAlpha(alpha)
			}
			var rp gfx.PathBuilder
			mmAppendRoundedRect(&rp, nr.Width, nr.Height, rootR)
			dc.Canvas.DrawPath(rp.Path(nr.Width, nr.Height), nr, gfx.PathStyle{
				FillGradient: &gfx.LinearGradient{
					Start: gfx.Point{X: 0, Y: 0},
					End:   gfx.Point{X: nr.Width, Y: nr.Height},
					From:  from, To: to,
				},
			})
			if selected {
				dc.Canvas.RoundedOutline(nr, rootR, 2.2, tok.Accent)
			} else if hovered {
				dc.Canvas.RoundedOutline(nr, rootR, 1.5, gfx.RGBA(255, 255, 255, 0.45))
			}
			if st.Zoom >= 0.28 {
				tSize := mmQuantizeFont(15.5*st.Zoom, 8.0)
				lineH := tSize * 1.32
				totalH := float32(len(ln.titleLines)) * lineH
				if ln.subLine != "" && st.Zoom >= 0.42 {
					totalH += mmQuantizeFont(10.5*st.Zoom, 7.0) * 1.45
				}
				ty := nr.Y + (nr.Height-totalH)*0.5
				for _, line := range ln.titleLines {
					dc.Canvas.LabelCenter(line, gfx.Rect{X: nr.X + 8*st.Zoom, Y: ty, Width: nr.Width - 16*st.Zoom, Height: lineH}, gfx.TextStyle{
						Size: tSize, Weight: gfx.WeightBold, Color: gfx.RGB(255, 255, 255).WithAlpha(alpha),
					})
					ty += lineH
				}
				if ln.subLine != "" && st.Zoom >= 0.42 {
					sSize := mmQuantizeFont(10.5*st.Zoom, 7.0)
					dc.Canvas.LabelCenter(TruncateLabel(ln.subLine, 26), gfx.Rect{X: nr.X + 8*st.Zoom, Y: ty, Width: nr.Width - 16*st.Zoom, Height: sSize * 1.4}, gfx.TextStyle{
						Size: sSize, Color: gfx.RGBA(240, 248, 250, 0.82*alpha),
					})
				}
			}
		} else if st.Zoom < 0.28 {
			// Ultra zoomed-out overview LOD: crisp color-coded pill bars.
			barCol := bCol.WithAlpha(0.72 * alpha)
			if !ln.isBranch {
				barCol = tok.Card.WithAlpha(alpha)
			}
			dc.Canvas.RoundedBorder(nr, radius, 1.2, bCol.WithAlpha(alpha), barCol)
		} else if ln.isBranch {
			borderCol := bCol.WithAlpha(alpha)
			if selected {
				borderCol = tok.Accent
			}
			dc.Canvas.RoundedBorder(nr, radius, mmClamp(1.4*st.Zoom, 1.0, 1.8), borderCol, tok.Card.WithAlpha(alpha))
			barW := mmClamp(4.5*st.Zoom, 2.5, 5.5)
			barX := nr.X + 1
			if ln.side < 0 {
				barX = nr.X + nr.Width - barW - 1
			}
			dc.Canvas.Rounded(gfx.Rect{X: barX, Y: nr.Y + 4*st.Zoom, Width: barW, Height: nr.Height - 8*st.Zoom}, barW*0.5, bCol.WithAlpha(alpha))

			padX := 12 * st.Zoom
			if ln.side >= 0 {
				padX += barW * 0.5
			}
			ty := nr.Y + 8*st.Zoom
			if st.Zoom >= 0.42 {
				pSize := mmQuantizeFont(9.5*st.Zoom, 7.0)
				pillW := dc.Canvas.TextWidth(ln.metaLabel, pSize) + 10*st.Zoom
				pillH := pSize + 6*st.Zoom
				dc.Canvas.Rounded(gfx.Rect{X: nr.X + padX, Y: ty, Width: pillW, Height: pillH}, pillH*0.5, bSoft.WithAlpha(alpha))
				dc.Canvas.LabelCenter(ln.metaLabel, gfx.Rect{X: nr.X + padX, Y: ty, Width: pillW, Height: pillH}, gfx.TextStyle{
					Size: pSize, Weight: gfx.WeightSemibold, Color: bCol.WithAlpha(alpha),
				})
				if ln.countLabel != "" {
					dc.Canvas.Label(ln.countLabel, gfx.Rect{X: nr.X + padX + pillW + 6*st.Zoom, Y: ty, Width: nr.Width - padX - pillW - 12*st.Zoom, Height: pillH}, gfx.TextStyle{
						Size: pSize, Color: tok.TextFaint.WithAlpha(alpha),
					})
				}
				ty += pillH + 5*st.Zoom
			}
			tSize := mmQuantizeFont(12.5*st.Zoom, 7.5)
			lineH := tSize * 1.38
			lines := ln.titleLines
			if st.Zoom < 0.42 && len(lines) > 1 {
				lines = []string{TruncateLabel(orDefault(ln.node.Title, ln.id), 16)}
				ty = nr.Y + (nr.Height-lineH)*0.5
			}
			for _, line := range lines {
				if ty+lineH > nr.Y+nr.Height-2 {
					break
				}
				dc.Canvas.Label(line, gfx.Rect{X: nr.X + padX, Y: ty, Width: nr.Width - padX - 10*st.Zoom, Height: lineH}, gfx.TextStyle{
					Size: tSize, Weight: gfx.WeightSemibold, Color: tok.Text.WithAlpha(alpha),
				})
				ty += lineH
			}
		} else {
			borderCol := tok.Border.WithAlpha(alpha)
			if selected {
				borderCol = tok.Accent
			} else if hovered {
				borderCol = bCol.WithAlpha(alpha)
			}
			dc.Canvas.RoundedBorder(nr, radius, mmClamp(1.0*st.Zoom, 1.0, 1.4), borderCol, tok.Card.WithAlpha(alpha))
			stripeH := mmClamp(3.0*st.Zoom, 2.0, 3.8)
			dc.Canvas.Rounded(gfx.Rect{X: nr.X + 4*st.Zoom, Y: nr.Y + 1, Width: nr.Width - 8*st.Zoom, Height: stripeH}, stripeH*0.5, bCol.WithAlpha(alpha))

			padX := 11 * st.Zoom
			ty := nr.Y + 9*st.Zoom
			if st.Zoom >= 0.42 {
				bBg, bFg := mindmapBadgeColors(tok, ln.badgeGroup)
				pSize := mmQuantizeFont(9.5*st.Zoom, 7.0)
				pillW := dc.Canvas.TextWidth(ln.badgeLabel, pSize) + 10*st.Zoom
				pillH := pSize + 6*st.Zoom
				dc.Canvas.Rounded(gfx.Rect{X: nr.X + padX, Y: ty, Width: pillW, Height: pillH}, pillH*0.5, bBg.WithAlpha(alpha))
				dc.Canvas.LabelCenter(ln.badgeLabel, gfx.Rect{X: nr.X + padX, Y: ty, Width: pillW, Height: pillH}, gfx.TextStyle{
					Size: pSize, Weight: gfx.WeightSemibold, Color: bFg.WithAlpha(alpha),
				})
				if ln.countLabel != "" {
					dc.Canvas.Label(ln.countLabel, gfx.Rect{X: nr.X + padX + pillW + 6*st.Zoom, Y: ty, Width: nr.Width - padX - pillW - 14*st.Zoom, Height: pillH}, gfx.TextStyle{
						Size: pSize, Color: tok.TextFaint.WithAlpha(alpha),
					})
				}
				ty += pillH + 5*st.Zoom
			}
			tSize := mmQuantizeFont(11.5*st.Zoom, 7.5)
			lineH := tSize * 1.40
			lines := ln.titleLines
			if st.Zoom < 0.42 && len(lines) > 1 {
				lines = []string{TruncateLabel(orDefault(ln.node.Title, ln.id), 18)}
				ty = nr.Y + (nr.Height-lineH)*0.5
			}
			for _, line := range lines {
				if ty+lineH > nr.Y+nr.Height-2 {
					break
				}
				dc.Canvas.Label(line, gfx.Rect{X: nr.X + padX, Y: ty, Width: nr.Width - padX*2, Height: lineH}, gfx.TextStyle{
					Size: tSize, Weight: gfx.WeightMedium, Color: tok.Text.WithAlpha(alpha),
				})
				ty += lineH
			}
		}

		// XMind collapse/expand badge pill on outer edge.
		if pr, ok := st.collapsePillRect(ln); ok {
			bg := tok.Surface
			fg := bCol
			if ln.collapsed {
				bg = bCol
				fg = gfx.RGB(255, 255, 255)
			} else if ln.id == st.hoveredCollapseID {
				bg = bSoft
			}
			label := "−"
			if ln.collapsed {
				label = fmt.Sprintf("+%d", ln.descCount)
			}
			dc.Canvas.RoundedBorder(pr, pr.Height*0.5, 1.3, bCol, bg)
			dc.Canvas.LabelCenter(label, pr, gfx.TextStyle{Size: 10.5, Weight: gfx.WeightBold, Color: fg})
		}
	}

	// Pass 4: Interactive minimap in bottom-right corner.
	st.miniRect = gfx.Rect{}
	if !st.MinimapHidden && w >= 340 && h >= 220 {
		mr := gfx.Rect{
			X:      dc.Rect.X + w - mmMiniWidth - mmMiniMargin,
			Y:      dc.Rect.Y + h - mmMiniHeight - mmMiniMargin,
			Width:  mmMiniWidth,
			Height: mmMiniHeight,
		}
		st.miniRect = mr
		dc.Canvas.Elevate(mr, 8, gfx.ShadowSM)
		dc.Canvas.RoundedBorder(mr, 8, 1, tok.Border, tok.Surface.WithAlpha(0.92))

		const pad = float32(10)
		bw := st.worldBBox.Width
		bh := st.worldBBox.Height
		if bw < 120 {
			bw = 120
		}
		if bh < 80 {
			bh = 80
		}
		scale := (mr.Width - pad*2) / bw
		if sy := (mr.Height - pad*2) / bh; sy < scale {
			scale = sy
		}
		ox := mr.X + (mr.Width-bw*scale)*0.5 - st.worldBBox.X*scale
		oy := mr.Y + (mr.Height-bh*scale)*0.5 - st.worldBBox.Y*scale
		st.miniScale, st.miniOx, st.miniOy = scale, ox, oy

		dc.Canvas.ClipRounded(mr, 8)
		var miniLines [6]gfx.PathBuilder
		for _, ln := range st.layoutNodes {
			if ln.parentID == "" {
				continue
			}
			pi, ok := st.layoutByID[ln.parentID]
			if !ok {
				continue
			}
			pn := st.layoutNodes[pi]
			x1 := (pn.pos.X+pn.w*0.5)*scale + ox - mr.X
			y1 := (pn.pos.Y+pn.h*0.5)*scale + oy - mr.Y
			x2 := (ln.pos.X+ln.w*0.5)*scale + ox - mr.X
			y2 := (ln.pos.Y+ln.h*0.5)*scale + oy - mr.Y
			miniLines[ln.branchIdx%6].MoveTo(x1, y1)
			miniLines[ln.branchIdx%6].LineTo(x2, y2)
		}
		for i := 0; i < 6; i++ {
			if miniLines[i].Len() == 0 {
				continue
			}
			col, _ := mmBranchColor(tok, i)
			dc.Canvas.DrawPath(miniLines[i].Path(mr.Width, mr.Height), mr, gfx.PathStyle{
				Stroke: col.WithAlpha(0.65), StrokeWidth: 1.1,
			})
		}
		for _, ln := range st.layoutNodes {
			col, _ := mmBranchColor(tok, ln.branchIdx)
			if ln.isRoot {
				col = tok.Accent
			}
			alpha := float32(0.62)
			if ln.id == st.SelectedNodeID {
				alpha = 1.0
			}
			rw := ln.w * scale
			rh := ln.h * scale
			if rw < 4 {
				rw = 4
			}
			if rh < 3 {
				rh = 3
			}
			nr := gfx.Rect{X: ln.pos.X*scale + ox, Y: ln.pos.Y*scale + oy, Width: rw, Height: rh}
			dc.Canvas.Rounded(nr, 1.5, col.WithAlpha(alpha))
		}
		// Viewport indicator rectangle.
		vw := (w / st.Zoom) * scale
		vh := (h / st.Zoom) * scale
		vx := (-st.PanX-w*0.5/st.Zoom)*scale + ox
		vy := (-st.PanY-h*0.5/st.Zoom)*scale + oy
		vpRect := gfx.Rect{X: vx, Y: vy, Width: max(8, vw), Height: max(8, vh)}
		dc.Canvas.RoundedBorder(vpRect, 2, 1.3, tok.Accent, tok.Accent.WithAlpha(0.10))
		dc.Canvas.Unclip()
	}
}

func mmQuantizeFont(size, minSize float32) float32 {
	q := float32(math.Round(float64(size)*2.0) * 0.5)
	if q < minSize {
		return minSize
	}
	return q
}

func mmAppendRoundedRect(pb *gfx.PathBuilder, w, h, r float32) {
	if r > w*0.5 {
		r = w * 0.5
	}
	if r > h*0.5 {
		r = h * 0.5
	}
	const k = float32(0.55228475)
	kr := r * k
	pb.MoveTo(r, 0)
	pb.LineTo(w-r, 0)
	pb.CubicTo(w-r+kr, 0, w, r-kr, w, r)
	pb.LineTo(w, h-r)
	pb.CubicTo(w, h-r+kr, w-r+kr, h, w-r, h)
	pb.LineTo(r, h)
	pb.CubicTo(r-kr, h, 0, h-r+kr, 0, h-r)
	pb.LineTo(0, r)
	pb.CubicTo(0, r-kr, r-kr, 0, r, 0)
	pb.Close()
}

func renderBookMindmapContextMenu(target v.Box, st *BookMindmapViewState, act BookMindmapActions) {
	v.ContextMenuAt(target, &st.ctxMenuOpen, st.ctxMenuPos, func(menu *v.MenuItems) {
		if st.ctxMenuNodeID != "" {
			if n, ok := st.nodeByID[st.ctxMenuNodeID]; ok {
				menu.Label(TruncateLabel(orDefault(n.Title, n.ID), 24))
				if n.SectionID != "" && act.OnOpenReader != nil && st.BookID != "" {
					if menu.Item("跳转原文").Clicked() {
						act.OnOpenReader(st.BookID, n.SectionID)
					}
				}
				if n.WikiSlug != "" && act.OnOpenWiki != nil {
					if menu.Item("查看笔记").Clicked() {
						act.OnOpenWiki(n.WikiSlug)
					}
				}
				if len(n.AnchorIDs) > 0 && act.OnInspectAnchor != nil {
					if menu.Item("检视首个锚点").Clicked() {
						act.OnInspectAnchor(n.AnchorIDs[0])
					}
				}
				menu.Separator()
				if menu.Item("居中聚焦此节点").Clicked() {
					st.SelectedNodeID = n.ID
					st.CenterMindmapOnNode(n.ID)
				}
				if len(st.childrenByParent[n.ID]) > 0 {
					lbl := "折叠子节点"
					if st.CollapsedNodes[n.ID] {
						lbl = "展开子节点"
					}
					if menu.Item(lbl).Clicked() {
						st.CollapsedNodes[n.ID] = !st.CollapsedNodes[n.ID]
						st.lastLayoutKey = ""
					}
				}
				if _, moved := st.DragOffsets[n.ID]; moved {
					if menu.Item("还原此节点位置").Clicked() {
						delete(st.DragOffsets, n.ID)
						st.applyDragOffsets()
					}
				}
				return
			}
		}

		menu.Label("思维导图画布")
		if menu.Item("适应画布").Clicked() {
			st.FitMindmapToCanvas()
		}
		if menu.Item("重置为 100%").Clicked() {
			st.ResetMindmapTo100()
		}
		menu.Separator()
		for _, opt := range []struct{ key, label string }{
			{mmLayoutBalanced, "布局：左右平衡"},
			{mmLayoutRight, "布局：向右逻辑图"},
			{mmLayoutDown, "布局：向下树状图"},
		} {
			o := opt
			if menu.Item(o.label).Checked(st.LayoutMode == o.key).Clicked() {
				st.LayoutMode = o.key
				st.DragOffsets = map[string]gfx.Point{}
				st.lastLayoutKey = ""
				st.needFit = true
			}
		}
		menu.Separator()
		if menu.Item(mmCrossModeLabel(st.CrossEdgeMode)).Clicked() {
			st.CrossEdgeMode = mmNextCrossMode(st.CrossEdgeMode)
		}
		if menu.Item("显示小地图").Checked(!st.MinimapHidden).Clicked() {
			st.MinimapHidden = !st.MinimapHidden
		}
		menu.Separator()
		if menu.Item("全部展开").Clicked() {
			clear(st.CollapsedNodes)
			st.lastLayoutKey = ""
			st.needFit = true
		}
		if menu.Item("全部折叠").Clicked() {
			st.collapseAllBranches()
		}
	})
}

func (st *BookMindmapViewState) collapseAllBranches() {
	for _, rid := range st.roots {
		for _, bid := range st.childrenByParent[rid] {
			if len(st.childrenByParent[bid]) > 0 {
				st.CollapsedNodes[bid] = true
			}
		}
	}
	st.lastLayoutKey = ""
	st.needFit = true
}
