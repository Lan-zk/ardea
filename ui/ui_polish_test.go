package ui

import (
	"testing"

	"github.com/Lan-zk/ardea/ui/views"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestReaderAAPopoverAdjustsTypography(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	a.activateTab("reader")
	repaint(t, a, d)
	if a.m.reader.ReaderFontSize != 16.5 || a.m.reader.ReaderLineHeight != 1.92 {
		t.Fatalf("unexpected defaults: size=%v lh=%v", a.m.reader.ReaderFontSize, a.m.reader.ReaderLineHeight)
	}

	clickHitLabel(t, d, "AA")
	repaint(t, a, d)
	if !a.m.reader.AAPopoverOpen {
		t.Fatal("AA popover did not open")
	}
	checkLayoutZero(t, d, "reader-aa-popover")

	clickHitLabel(t, d, "A+")
	repaint(t, a, d)
	if a.m.reader.ReaderFontSize != 17.0 {
		t.Fatalf("expected font size 17.0 after A+, got %v", a.m.reader.ReaderFontSize)
	}

	clickHitLabel(t, d, "A-")
	repaint(t, a, d)
	clickHitLabel(t, d, "A-")
	repaint(t, a, d)
	if a.m.reader.ReaderFontSize != 16.0 {
		t.Fatalf("expected font size 16.0 after two A-, got %v", a.m.reader.ReaderFontSize)
	}

	clickHitLabel(t, d, "紧凑")
	repaint(t, a, d)
	if a.m.reader.ReaderLineHeight != 1.70 {
		t.Fatalf("expected compact line height 1.70, got %v", a.m.reader.ReaderLineHeight)
	}

	clickHitLabel(t, d, "舒展")
	repaint(t, a, d)
	if a.m.reader.ReaderLineHeight != 2.05 {
		t.Fatalf("expected relaxed line height 2.05, got %v", a.m.reader.ReaderLineHeight)
	}
}

func TestMaintenanceDrawerAndCompanionTabs(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	a.m.health.ReviewItems = []views.HealthReviewItem{
		{
			AnchorID:       "anc-polish-1",
			BookID:         "b-1",
			BookTitle:      "示例书",
			Exact:          "旧引文片段",
			CandidateExact: "新引文片段",
		},
	}

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	a.activateTab("library")
	repaint(t, a, d)
	clickHitLabel(t, d, "1 处引文待复核")
	repaint(t, a, d)
	if !a.m.maintDrawerOpen {
		t.Fatal("clicking sidebar health pill did not open Maintenance Drawer")
	}
	if !hasSnapshotText(d, "S1 → S4 知识编译") || !hasSnapshotText(d, "待复核锚点队列") {
		t.Fatal("Maintenance Drawer missing build card or review queue")
	}
	checkLayoutZero(t, d, "maint-drawer-open")

	// Close Maintenance Drawer and exercise Reader Companion Drawer tabs.
	a.m.maintDrawerOpen = false
	a.activateTab("reader")
	a.m.inspector.Open = true
	a.m.companionTab = "trace"
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-companion-trace")

	clickHitLabel(t, d, "研究问答")
	repaint(t, a, d)
	if a.m.companionTab != "agent" {
		t.Fatalf("expected companionTab=agent, got %q", a.m.companionTab)
	}
	if !hasHitLabel(d, "仅本书") || !hasHitLabel(d, "当前书架") {
		t.Fatal("Companion agent tab missing scope toggles")
	}
	checkLayoutZero(t, d, "reader-companion-agent")

	clickHitLabel(t, d, "溯源与批注")
	repaint(t, a, d)
	if a.m.companionTab != "trace" {
		t.Fatalf("expected companionTab=trace, got %q", a.m.companionTab)
	}
}

func TestAtlasSwitcherAndCrossBookMatrixModal(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	a.m.library.Books = []views.BookCard{
		{ID: "b-mill", Title: "论自由", Author: "约翰·密尔", Format: "EPUB", Sections: 12, CardCount: 8, WikiCount: 5},
		{ID: "b-ari", Title: "尼各马可伦理学", Author: "亚里士多德", Format: "EPUB", Sections: 10, CardCount: 6, WikiCount: 4},
	}
	a.m.mapState.AllNodes = []views.MapNode{
		{Slug: "topics/liberty", Title: "自由边界", PageType: "topic", Cluster: 0, Active: true},
		{Slug: "book/b-mill", Title: "论自由", PageType: "book", BookID: "b-mill", Active: true},
	}
	a.m.mapState.AllEdges = []views.MapEdge{
		{From: "topics/liberty", To: "book/b-mill", Kind: "wikilink", Weight: 1},
	}
	a.m.mapState.RebuildVisibleAndLayout()

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	a.activateTab("map")
	repaint(t, a, d)
	checkLayoutZero(t, d, "atlas-graph")

	clickHitLabel(t, d, "单书棱镜导图")
	repaint(t, a, d)
	if a.m.atlasSub != "mindmap" {
		t.Fatalf("expected atlasSub=mindmap, got %q", a.m.atlasSub)
	}
	checkLayoutZero(t, d, "atlas-mindmap")

	clickHitLabel(t, d, "跨书主题矩阵")
	repaint(t, a, d)
	if a.m.atlasSub != "matrix" {
		t.Fatalf("expected atlasSub=matrix, got %q", a.m.atlasSub)
	}
	checkLayoutZero(t, d, "atlas-matrix")

	clickHitLabel(t, d, "自由边界 · 论自由")
	repaint(t, a, d)
	if !a.m.mapState.MatrixModalOpen {
		t.Fatal("clicking matrix cell did not open provenance modal")
	}
	if !hasSnapshotText(d, "自由边界") || !hasSnapshotText(d, "论自由") {
		t.Fatal("matrix provenance modal missing topic or book title")
	}
	checkLayoutZero(t, d, "atlas-matrix-modal")
}

func TestResponsiveLightAndDarkPolishLayout(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	a.m.library.Books = []views.BookCard{
		{ID: "b-mill", Title: "论自由", Author: "约翰·密尔", Format: "EPUB", Sections: 12, CardCount: 8, WikiCount: 5},
		{ID: "b-unorg", Title: "理想国", Author: "柏拉图", Format: "PDF", Sections: 10, CardCount: 0, LowText: true},
	}
	a.m.mapState.AllNodes = []views.MapNode{
		{Slug: "topics/liberty", Title: "自由边界", PageType: "topic", Cluster: 0, Active: true},
		{Slug: "book/b-mill", Title: "论自由", PageType: "book", BookID: "b-mill", Active: true},
	}
	a.m.mapState.AllEdges = []views.MapEdge{
		{From: "topics/liberty", To: "book/b-mill", Kind: "wikilink", Weight: 1},
	}
	a.m.mapState.RebuildVisibleAndLayout()

	for _, sz := range []struct{ w, h int }{{1080, 680}, {1340, 860}} {
		for _, dark := range []bool{false, true} {
			cfg := a.Config()
			cfg.Width, cfg.Height = sz.w, sz.h
			d, err := app.NewDriver(cfg, &gfx.Canvas{})
			if err != nil {
				t.Fatalf("app.NewDriver %dx%d: %v", sz.w, sz.h, err)
			}
			a.m.settings.DarkMode = dark
			a.refreshTheme()
			tag := "light"
			if dark {
				tag = "dark"
			}
			check := func(name string) {
				repaint(t, a, d)
				checkLayoutZero(t, d, name)
			}

			a.m.maintDrawerOpen = false
			a.m.inspector.Open = false
			a.activateTab("library")
			check(tag + "-library")

			a.activateTab("reader")
			a.m.inspector.Open = true
			check(tag + "-reader-drawer")
			a.m.inspector.Open = false

			a.activateTab("wiki")
			check(tag + "-wiki")

			a.activateTab("map")
			a.m.atlasSub = "graph"
			check(tag + "-map-graph")
			a.m.atlasSub = "matrix"
			check(tag + "-map-matrix")

			a.activateTab("outputs")
			check(tag + "-outputs")

			a.m.maintDrawerOpen = true
			check(tag + "-maint-drawer")
			a.m.maintDrawerOpen = false

			d.Close()
		}
	}
}
