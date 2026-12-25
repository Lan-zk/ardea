package views

import (
	"math"
	"testing"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/vivaui/viva/gfx"
)

func sampleXMindBook() *model.BookMindmap {
	return &model.BookMindmap{
		BookID: "bk-1", RevisionID: "r1", Title: "理想国（10 卷 / 4 单元 / 2 边）", Lens: model.LensExpository,
		Nodes: []model.MindmapNode{
			{ID: "root", Title: "理想国（10 卷 / 4 单元）", NodeKind: "structural_group"},
			{ID: "g1", ParentID: "root", Title: "一、正义是什么？", NodeKind: "structural_group"},
			{ID: "n1", ParentID: "g1", Title: "统治技艺以被统治者利益为目的", NodeKind: "evidence_cell", UnitIDs: []string{"u1"}, AnchorIDs: []string{"a1"}, Display: model.ReaderDisplayBadge{Group: "verified_evidence", Label: "可核验依据"}},
			{ID: "n2", ParentID: "g1", Title: "古革斯之戒质疑避祸契约", NodeKind: "evidence_cell", UnitIDs: []string{"u2"}, AnchorIDs: []string{"a2"}, Display: model.ReaderDisplayBadge{Group: "verified_evidence", Label: "可核验依据"}},
			{ID: "g2", ParentID: "root", Title: "二、城邦与灵魂三分", NodeKind: "structural_group"},
			{ID: "n3", ParentID: "g2", Title: "三阶层各司其职", NodeKind: "evidence_cell", UnitIDs: []string{"u3"}, Display: model.ReaderDisplayBadge{Group: "needs_review", Label: "待核对"}},
			{ID: "g3", ParentID: "root", Title: "三、哲人王与洞喻", NodeKind: "structural_group"},
			{ID: "n4", ParentID: "g3", Title: "教育是灵魂转向", NodeKind: "evidence_cell", UnitIDs: []string{"u4"}, Display: model.ReaderDisplayBadge{Group: "unexamined_or_lexical_only", Label: "待深读"}},
			{ID: "g4", ParentID: "root", Title: "四、政体退化", NodeKind: "structural_group"},
			{ID: "n5", ParentID: "g4", Title: "五种政体递降序列", NodeKind: "evidence_cell", Display: model.ReaderDisplayBadge{Group: "verified_evidence", Label: "可核验依据"}},
		},
		Edges: []model.MindmapEdge{
			{ID: "e1", FromID: "n1", ToID: "n2", Relation: "refutes"},
			{ID: "e2", FromID: "n2", ToID: "n3", Relation: "answers"},
		},
	}
}

func assertNoNodeOverlaps(t *testing.T, st *BookMindmapViewState) {
	t.Helper()
	for i := 0; i < len(st.layoutNodes); i++ {
		a := st.layoutNodes[i]
		for j := i + 1; j < len(st.layoutNodes); j++ {
			b := st.layoutNodes[j]
			if a.pos.X+1 < b.pos.X+b.w && a.pos.X+a.w-1 > b.pos.X &&
				a.pos.Y+1 < b.pos.Y+b.h && a.pos.Y+a.h-1 > b.pos.Y {
				t.Fatalf("layout=%s overlap between %s (%v %vx%v) and %s (%v %vx%v)",
					st.LayoutMode, a.id, a.pos, a.w, a.h, b.id, b.pos, b.w, b.h)
			}
		}
	}
}

func TestMindmapCanvasLayoutsNoOverlapAndCycleSafe(t *testing.T) {
	cases := []struct {
		name string
		mm   *model.BookMindmap
		want int
	}{
		{"multi-branch", sampleXMindBook(), 10},
		{"single-node", &model.BookMindmap{BookID: "s", Nodes: []model.MindmapNode{{ID: "only", Title: "独节点"}}}, 1},
		{"multi-root", &model.BookMindmap{BookID: "f", Nodes: []model.MindmapNode{
			{ID: "r1", Title: "根一"}, {ID: "c1", ParentID: "r1", Title: "子一"},
			{ID: "r2", Title: "根二"}, {ID: "c2", ParentID: "r2", Title: "子二"},
		}}, 4},
		{"cyclic", &model.BookMindmap{BookID: "c", Nodes: []model.MindmapNode{
			{ID: "a", ParentID: "b", Title: "甲"}, {ID: "b", ParentID: "a", Title: "乙"},
			{ID: "c", ParentID: "b", Title: "丙"},
		}}, 3},
	}

	for _, tc := range cases {
		for _, layout := range []string{mmLayoutBalanced, mmLayoutRight, mmLayoutDown} {
			st := &BookMindmapViewState{
				BookID:     tc.mm.BookID,
				Mindmap:    tc.mm,
				LayoutMode: layout,
				canvasRect: gfx.Rect{X: 0, Y: 0, Width: 900, Height: 600},
			}
			st.ensureMindmapLayout(nil)
			if len(st.layoutNodes) != tc.want {
				t.Fatalf("%s/%s: want %d laid-out nodes, got %d", tc.name, layout, tc.want, len(st.layoutNodes))
			}
			assertNoNodeOverlaps(t, st)
			st.FitMindmapToCanvas()
			if st.Zoom < 0.25 || st.Zoom > 1.10 {
				t.Fatalf("%s/%s: unexpected fit zoom %v", tc.name, layout, st.Zoom)
			}
		}
	}
}

func TestMindmapCanvasCollapseFilterAndDragPropagation(t *testing.T) {
	st := &BookMindmapViewState{
		BookID:  "bk-1",
		Mindmap: sampleXMindBook(),
		UnitsByID: map[string]model.EvidenceUnit{
			"u4": {ID: "u4", Statement: "灵魂转向善的光源"},
		},
		canvasRect: gfx.Rect{X: 0, Y: 0, Width: 1000, Height: 700},
	}
	st.ensureMindmapLayout(nil)
	if len(st.layoutNodes) != 10 {
		t.Fatalf("expected 10 nodes expanded, got %d", len(st.layoutNodes))
	}

	// Collapsing g1 hides n1 and n2 and sets descCount = 2.
	st.CollapsedNodes["g1"] = true
	st.lastLayoutKey = ""
	st.ensureMindmapLayout(nil)
	if len(st.layoutNodes) != 8 {
		t.Fatalf("expected 8 nodes after collapsing g1, got %d", len(st.layoutNodes))
	}
	g1 := st.layoutNodes[st.layoutByID["g1"]]
	if !g1.collapsed || g1.descCount != 2 {
		t.Fatalf("expected g1 collapsed with descCount=2, got %+v", g1)
	}

	// Search filtering matches unit statement and overrides collapse on matching branch.
	st.CollapsedNodes["g3"] = true
	st.SearchQuery = "灵魂转向"
	st.lastLayoutKey = ""
	st.ensureMindmapLayout(nil)
	if _, ok := st.layoutByID["n4"]; !ok {
		t.Fatalf("expected filter matching unit u4 to auto-expand g3 and show n4")
	}

	// Clear filter & collapse, then drag branch g1 and verify child n1 shifts identically.
	st.SearchQuery = ""
	clear(st.CollapsedNodes)
	st.lastLayoutKey = ""
	st.ensureMindmapLayout(nil)
	origG1 := st.layoutNodes[st.layoutByID["g1"]].pos
	origN1 := st.layoutNodes[st.layoutByID["n1"]].pos
	st.DragOffsets["g1"] = gfx.Point{X: 30, Y: -20}
	st.applyDragOffsets()
	newG1 := st.layoutNodes[st.layoutByID["g1"]].pos
	newN1 := st.layoutNodes[st.layoutByID["n1"]].pos
	if math.Abs(float64(newG1.X-(origG1.X+30))) > 0.01 || math.Abs(float64(newN1.X-(origN1.X+30))) > 0.01 ||
		math.Abs(float64(newN1.Y-(origN1.Y-20))) > 0.01 {
		t.Fatalf("drag offset did not propagate to descendant: g1=%v->%v n1=%v->%v", origG1, newG1, origN1, newN1)
	}
}

func TestMindmapCanvasTransformsZoomPanAndKeyboard(t *testing.T) {
	st := &BookMindmapViewState{
		BookID:     "bk-1",
		Mindmap:    sampleXMindBook(),
		canvasRect: gfx.Rect{X: 100, Y: 50, Width: 900, Height: 600},
	}
	st.ensureMindmapLayout(nil)
	st.FitMindmapToCanvas()

	// Round-trip world <-> screen.
	wx, wy := st.screenToWorld(550, 350)
	sx, sy := st.worldToScreen(wx, wy)
	if math.Abs(float64(sx-550)) > 0.05 || math.Abs(float64(sy-350)) > 0.05 {
		t.Fatalf("round-trip failed: (%v,%v) -> (%v,%v)", sx, sy, 550, 350)
	}

	// Cursor-centered zoom keeps world point under cursor fixed.
	anchorX, anchorY := float32(420), float32(280)
	wx0, wy0 := st.screenToWorld(anchorX, anchorY)
	st.ZoomMindmapAt(st.Zoom*1.5, anchorX, anchorY)
	wx1, wy1 := st.screenToWorld(anchorX, anchorY)
	if math.Abs(float64(wx0-wx1)) > 0.05 || math.Abs(float64(wy0-wy1)) > 0.05 {
		t.Fatalf("zoom drifted anchor point: (%v,%v) vs (%v,%v)", wx0, wy0, wx1, wy1)
	}

	// Precision touchpad scroll pans without zooming; Ctrl+scroll zooms.
	zBefore := st.Zoom
	panXBefore := st.PanX
	st.handlers.Scroll(gfx.ScrollEvent{X: 500, Y: 300, DeltaX: 40, DeltaY: 20, Precise: true})
	if st.Zoom != zBefore || st.PanX == panXBefore {
		t.Fatalf("expected precise scroll to pan only: zoom %v->%v panX %v->%v", zBefore, st.Zoom, panXBefore, st.PanX)
	}
	st.handlers.Scroll(gfx.ScrollEvent{X: 500, Y: 300, DeltaY: -100, Precise: true, Modifiers: gfx.ModifierControl})
	if st.Zoom <= zBefore {
		t.Fatalf("expected Ctrl+scroll to zoom in: %v -> %v", zBefore, st.Zoom)
	}

	// Pointer drag on blank canvas pans; pointer click on node selects; pointer drag on node sets DragOffsets.
	panStart := st.PanX
	st.handlers.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: 110, Y: 60})
	st.handlers.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: 150, Y: 80})
	st.handlers.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: 150, Y: 80})
	if st.PanX == panStart {
		t.Fatalf("expected blank drag to pan canvas")
	}

	n2Rect := st.nodeScreenRect(st.layoutNodes[st.layoutByID["n2"]])
	cx, cy := n2Rect.X+n2Rect.Width*0.5, n2Rect.Y+n2Rect.Height*0.5
	st.handlers.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: cx, Y: cy})
	st.handlers.Pointer(gfx.PointerEvent{Kind: gfx.PointerMove, X: cx + 24, Y: cy + 16})
	st.handlers.Pointer(gfx.PointerEvent{Kind: gfx.PointerUp, Button: gfx.PointerButtonPrimary, X: cx + 24, Y: cy + 16})
	if st.SelectedNodeID != "n2" || st.DragOffsets["n2"] == (gfx.Point{}) {
		t.Fatalf("expected dragging n2 to select and record DragOffsets, got sel=%q off=%+v", st.SelectedNodeID, st.DragOffsets["n2"])
	}

	// Click collapse pill on g1 toggles collapse.
	g1Node := st.layoutNodes[st.layoutByID["g1"]]
	pill, ok := st.collapsePillRect(g1Node)
	if !ok {
		t.Fatalf("expected collapse pill on g1")
	}
	st.handlers.Pointer(gfx.PointerEvent{Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary, X: pill.X + pill.Width*0.5, Y: pill.Y + pill.Height*0.5})
	if !st.CollapsedNodes["g1"] {
		t.Fatalf("expected clicking collapse pill to collapse g1")
	}
	st.ensureMindmapLayout(nil)

	// Keyboard Space toggles g1 back open; arrows navigate; +/-/0 adjust zoom.
	st.SelectedNodeID = "g1"
	st.handlers.Key(gfx.KeyEvent{Key: gfx.KeySpace})
	if st.CollapsedNodes["g1"] {
		t.Fatalf("expected Space to expand g1")
	}
	st.ensureMindmapLayout(nil)
	st.handlers.Key(gfx.KeyEvent{Key: gfx.KeyRight})
	if st.SelectedNodeID != "n1" {
		t.Fatalf("expected Right arrow from g1 to select n1, got %q", st.SelectedNodeID)
	}
	st.handlers.Key(gfx.KeyEvent{Key: gfx.KeyDown})
	if st.SelectedNodeID != "n2" {
		t.Fatalf("expected Down arrow from n1 to select n2, got %q", st.SelectedNodeID)
	}
	st.handlers.Key(gfx.KeyEvent{Key: gfx.KeyLeft})
	if st.SelectedNodeID != "g1" {
		t.Fatalf("expected Left arrow from n2 to return to g1, got %q", st.SelectedNodeID)
	}
	zKey0 := st.Zoom
	st.handlers.Key(gfx.KeyEvent{Text: "+"})
	if st.Zoom <= zKey0 {
		t.Fatalf("expected '+' key to zoom in: %v -> %v", zKey0, st.Zoom)
	}
	st.handlers.Key(gfx.KeyEvent{Text: "-"})
	st.handlers.Key(gfx.KeyEvent{Text: "0"})
	if st.Zoom < 0.25 || st.Zoom > 1.10 {
		t.Fatalf("expected '0' key to fit zoom cleanly, got %v", st.Zoom)
	}
}
