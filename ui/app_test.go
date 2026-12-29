package ui

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/ui/views"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	v "github.com/vivaui/viva/ui"
)

func setupTestDesktopApp(t *testing.T) (*App, string) {
	t.Helper()
	t.Setenv("OPENAI_API_KEY", "sk-secret-must-not-leak")

	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(root, "plugins.toml"))
	libDir := filepath.Join(root, "lib")
	if _, err := library.Init(libDir); err != nil {
		t.Fatalf("library.Init: %v", err)
	}

	// Write a sample book and import it.
	bookPath := filepath.Join(root, "sample.md")
	bookBody := "# 第一章 知识与溯源\n\n知识处理引擎必须保证原典溯源可靠。\n\n# 第二章 跨书综合\n\n不同学者对同一概念常有分歧。\n"
	if err := os.WriteFile(bookPath, []byte(bookBody), 0o644); err != nil {
		t.Fatalf("write sample book: %v", err)
	}

	svc, err := service.Open(libDir)
	if err != nil {
		t.Fatalf("service.Open: %v", err)
	}
	ctx := context.Background()
	addRes, err := svc.AddBook(ctx, bookPath, service.AddOptions{})
	if err != nil {
		t.Fatalf("AddBook: %v", err)
	}

	// Seed an anchor and a Wiki page referencing it.
	secs, _ := svc.Meta.ListSections(ctx, addRes.BookID, addRes.RevisionID)
	if len(secs) > 0 {
		blks, _ := svc.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
		if len(blks) > 0 {
			_ = svc.Meta.SaveAnchor(ctx, &model.Anchor{
				AnchorID:   "anc-demo-1",
				BookID:     addRes.BookID,
				RevisionID: addRes.RevisionID,
				SectionID:  secs[0].SectionID,
				BlockID:    blks[0].BlockID,
				Exact:      "知识处理引擎必须保证原典溯源可靠。",
				Status:     model.AnchorActive,
				CreatedAt:  time.Now(),
			})
		}
	}

	wikiDir := svc.Lib.WikiDir()
	_ = os.MkdirAll(filepath.Join(wikiDir, "concepts"), 0o755)
	wikiMD := "---\ntitle: 原典溯源\nslug: concepts/provenance\npage_type: concept\nlocked: false\n---\n\n## 共识\n\n知识处理引擎必须保证原典溯源可靠 [^anc-demo-1]。\n"
	if err := os.WriteFile(filepath.Join(wikiDir, "concepts", "provenance.md"), []byte(wikiMD), 0o644); err != nil {
		t.Fatalf("write wiki page: %v", err)
	}

	// Seed workspace threads and outputs (MD, PPT, Outline).
	ws := views.WorkspaceData{
		Threads: []views.Thread{
			{
				ID:        "th-1",
				Title:     "原典溯源机制",
				UpdatedAt: "2026-12-17 10:00",
				Messages: []views.ThreadMessage{
					{ID: "m1", Role: "user", Text: "什么是原典溯源？", CreatedAt: "10:00"},
					{ID: "m2", Role: "assistant", Text: "原典溯源确保每条结论都有逐字依据。", Cites: []string{"anc-demo-1"}, OutputID: "out-ppt", CreatedAt: "10:01"},
				},
			},
		},
		Outputs: []views.OutputDoc{
			{
				ID:        "out-ppt",
				Kind:      "ppt",
				Title:     "原典溯源汇报",
				Summary:   "3 页幻灯片",
				Cites:     []string{"anc-demo-1"},
				UpdatedAt: "2026-12-17 10:01",
				Slides: []views.OutputSlide{
					{Title: "第一页：核心原则", Bullets: []string{"效果优先", "逐字溯源"}, Notes: "开场说明", Cites: []string{"anc-demo-1"}},
					{Title: "第二页：工程架构", Bullets: []string{"纯 Go 核心", "Viva 桌面端"}, Notes: "架构拆解"},
				},
			},
			{
				ID:        "out-md",
				Kind:      "md",
				Title:     "跨书综合综述",
				Summary:   "Markdown 综述",
				Markdown:  "# 综述\n\n原典溯源是个人知识库的基石 [^anc-demo-1]。",
				Cites:     []string{"anc-demo-1"},
				UpdatedAt: "2026-12-17 10:02",
			},
		},
	}
	if err := views.SaveWorkspaceData(libDir, ws); err != nil {
		t.Fatalf("SaveWorkspaceData: %v", err)
	}

	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Provider, svc.Budget)
	a := NewApp(svc, eng)
	a.m.statePath = filepath.Join(root, "desktop.json")
	t.Cleanup(func() { _ = a.Close() })
	return a, libDir
}

func repaint(t testing.TB, a *App, d *app.Driver) {
	t.Helper()
	a.wake.Invalidate()
	if err := d.Pump(); err != nil {
		t.Fatalf("d.Pump: %v", err)
	}
	_ = d.Advance(450 * time.Millisecond)
	a.wake.Invalidate()
	if err := d.Pump(); err != nil {
		t.Fatalf("d.Pump: %v", err)
	}
}

func checkLayoutZero(t *testing.T, d *app.Driver, label string) {
	t.Helper()
	snap := d.Snapshot()
	issues := headless.CheckLayout(snap)
	if len(issues) > 0 {
		t.Fatalf("%s: expected 0 layout issues, got %d: %+v", label, len(issues), issues)
	}
}

func TestDesktopAllViewsAndInteractions(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// 1. Library shelf & list modes
	a.m.active = "library"
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-shelf")

	a.m.library.ViewMode = "list"
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-list")

	// 2. Wiki + Right Companion Inspector (source mode)
	a.m.active = "wiki"
	repaint(t, a, d)
	checkLayoutZero(t, d, "wiki")

	a.inspectAnchor("anc-demo-1")
	repaint(t, a, d)
	checkLayoutZero(t, d, "wiki-with-inspector")
	if !a.m.inspector.Open || a.m.inspector.AnchorID != "anc-demo-1" {
		t.Fatalf("expected inspector open on anc-demo-1, got %+v", a.m.inspector)
	}
	a.m.inspector.Open = false

	// 3. Knowledge Map (Obsidian force-directed graph + settings drawer + merges.yaml curation)
	a.m.mapState.AllNodes = []views.MapNode{
		{Slug: "concepts/provenance", Title: "原典溯源", PageType: "concept", Cluster: 0, Active: true, AnchorRatio: 1.0},
		{Slug: "concepts/synthesis", Title: "跨书综合", PageType: "topic", Cluster: 1, Active: false, AnchorRatio: 0.8},
		{Slug: "concepts/anchor", Title: "文本锚点", PageType: "concept", Cluster: 0, Active: true, AnchorRatio: 1.0},
	}
	a.m.mapState.AllEdges = []views.MapEdge{
		{From: "concepts/provenance", To: "concepts/synthesis", Kind: "wikilink", Weight: 1, Bidirectional: true},
		{From: "concepts/provenance", To: "concepts/anchor", Kind: "wikilink", Weight: 1},
	}
	a.m.mapState.SelectedSlug = "concepts/provenance"
	a.m.mapState.RebuildVisibleAndLayout()
	a.m.active = "map"
	repaint(t, a, d)
	checkLayoutZero(t, d, "map")

	a.m.mapState.ShowSettings = true
	repaint(t, a, d)
	checkLayoutZero(t, d, "map-settings-drawer")
	a.m.mapState.ShowSettings = false

	a.addMergeRule("concepts/provenance", "出处校验")
	mergesRaw, err := os.ReadFile(filepath.Join(libDir, "curation", "merges.yaml"))
	if err != nil || !strings.Contains(string(mergesRaw), "force_merge:") || !strings.Contains(string(mergesRaw), "原典溯源") || !strings.Contains(string(mergesRaw), "出处校验") || strings.Contains(string(mergesRaw), "出处校验: concepts/provenance") {
		t.Fatalf("expected merges.yaml to record canonical merge pair, got err=%v raw=%q", err, string(mergesRaw))
	}
	a.m.toasts = v.Toaster{}

	// 4. Outputs Studio (PPT + MD + Export)
	a.m.active = "outputs"
	a.m.outputs.SelectedID = "out-ppt"
	repaint(t, a, d)
	checkLayoutZero(t, d, "outputs-ppt")
	for _, doc := range a.m.outputs.Items {
		if doc.ID == "out-ppt" {
			a.exportOutputDoc(doc)
			break
		}
	}
	if _, err := os.Stat(filepath.Join(libDir, "export", "outputs", "out-ppt.md")); err != nil {
		t.Fatalf("expected exported output file: %v", err)
	}
	a.m.toasts = v.Toaster{}
	a.m.outputs.SelectedID = "out-md"
	repaint(t, a, d)
	checkLayoutZero(t, d, "outputs-md")

	// 5. Health Diagnostics
	a.m.active = "health"
	repaint(t, a, d)
	checkLayoutZero(t, d, "health")

	// 6. Reader + Inspector (backlinks / annotations)
	a.m.active = "reader"
	a.m.inspector.Open = true
	a.m.inspector.Tab = "annotations"
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-with-inspector")
	a.m.inspector.Open = false
	if a.m.reader.Window != 2 {
		t.Fatalf("expected reader window 2, got %d", a.m.reader.Window)
	}

	// 7. Thread Q&A
	a.m.active = "thread"
	repaint(t, a, d)
	checkLayoutZero(t, d, "thread")

	// 8. Onboarding (Steps 1, 2, 3)
	a.m.active = "onboarding"
	for step := 1; step <= 3; step++ {
		a.m.onboarding.Step = step
		repaint(t, a, d)
		checkLayoutZero(t, d, "onboarding")
	}

	// 9. Settings (all 7 categories + dark mode + prefs persistence + no key leak)
	a.m.active = "settings"
	for _, cat := range []string{"general", "models", "build", "schema", "plugins", "outputs", "api"} {
		a.m.settings.Category = cat
		repaint(t, a, d)
		checkLayoutZero(t, d, "settings-"+cat)
	}
	a.m.settings.DarkMode = true
	a.m.settings.Density = "compact"
	a.m.settings.FontSize.Value = 14
	a.refreshTheme()
	a.persistPrefs()
	ds, err := library.LoadDesktopState(a.m.statePath)
	if err != nil || !ds.DarkMode || ds.Density != "compact" || ds.FontSize != 14 {
		t.Fatalf("expected persisted desktop prefs, got err=%v ds=%+v", err, ds)
	}
	a.m.settings.ChatProvider = "openai"
	a.m.settings.ChatModel = "gpt-4o"
	a.saveSettingsConfig()
	tomlBytes, err := os.ReadFile(filepath.Join(libDir, "ardea.toml"))
	if err != nil {
		t.Fatalf("read ardea.toml: %v", err)
	}
	if strings.Contains(string(tomlBytes), "sk-secret-must-not-leak") {
		t.Fatalf("ardea.toml must not contain API key")
	}

	// 10. Command Palette via ShortcutChord
	a.m.toasts = v.Toaster{}
	_, _ = d.ShortcutChord(v.Primary, 'k')
	repaint(t, a, d)
	if !a.m.palette.Open {
		t.Fatalf("expected palette to open on Primary+K")
	}
	checkLayoutZero(t, d, "palette-open")
	_ = d.Key(gfx.KeyEscape, 0)
	repaint(t, a, d)
	if a.m.palette.Open {
		t.Fatalf("expected palette to close on Escape")
	}
}

func BenchmarkWarmMap(b *testing.B) {
	dir := b.TempDir()
	b.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(dir, "plugins.toml"))
	_, _ = library.Init(dir)
	svc, err := service.Open(dir)
	if err != nil {
		b.Fatalf("service.Open: %v", err)
	}
	defer svc.Close()
	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Provider, svc.Budget)
	a := NewApp(svc, eng)
	a.m.active = "map"
	a.m.mapState.Nodes = []views.MapNode{
		{Slug: "n1", Title: "概念一", X: -100, Y: -40, Radius: 14, Degree: 2, Active: true},
		{Slug: "n2", Title: "概念二", X: 110, Y: 50, Radius: 14, Degree: 1, Active: true},
	}
	a.m.mapState.Edges = []views.MapEdge{{From: "n1", To: "n2", Weight: 1}}

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		b.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()
	a.wake.Invalidate()
	_ = d.Pump()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		a.wake.Invalidate()
		_ = d.Pump()
	}
}

func TestRenderVisualAudit(t *testing.T) {
	outDir := os.Getenv("ARDEA_RENDER_AUDIT_DIR")
	if outDir == "" {
		t.Skip("set ARDEA_RENDER_AUDIT_DIR to render Metal visual audit screenshots")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", outDir, err)
	}

	a, _ := setupTestDesktopApp(t)
	// Seed rich library shelf cards, multi-type wiki items, needs_review anchor, and map nodes.
	a.m.library.LibraryName = "人文经典库"
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	a.m.library.Books = []views.BookCard{
		{ID: "b-mill", Title: "论自由", Author: "约翰·密尔", Format: "EPUB", Sections: 12, WikiCount: 8, Indexed: true, CreatedAt: now},
		{ID: "b-aug", Title: "上帝之城", Author: "奥古斯丁", Format: "PDF", Sections: 22, WikiCount: 11, Indexed: true, CreatedAt: now.Add(-24 * time.Hour)},
		{ID: "b-ari", Title: "尼各马可伦理学", Author: "亚里士多德", Format: "EPUB", Sections: 10, WikiCount: 9, Indexed: true, CreatedAt: now.Add(-48 * time.Hour)},
		{ID: "b-hay", Title: "通往奴役之路", Author: "哈耶克", Format: "PDF", Sections: 15, WikiCount: 7, Indexed: true, CreatedAt: now.Add(-72 * time.Hour)},
		{ID: "b-say", Title: "失落的学艺", Author: "多萝西·塞耶斯", Format: "MD", Sections: 4, WikiCount: 0, Indexed: false, CreatedAt: now.Add(-96 * time.Hour)},
	}
	a.m.wiki.Items = append(a.m.wiki.Items,
		views.WikiItem{Slug: "topics/politics", Title: "政治哲学与制度", PageType: "topic", CiteCount: 5},
		views.WikiItem{Slug: "people/augustine", Title: "奥古斯丁 (希波)", PageType: "person", CiteCount: 4},
		views.WikiItem{Slug: "places/athens", Title: "雅典城邦 (Polis)", PageType: "place", CiteCount: 3},
	)
	a.m.wiki.Markdown = "## 密尔 · 伤害原则\n\n密尔提出“伤害原则”，主张群体或国家干涉个人行动的唯一正当理由是防止对他人的危害[^anc-demo-1]。相关讨论见 [[topics/politics|政治哲学与制度]]。\n\n## 跨书归纳\n\n四部经典存在鲜明张力：\n- **密尔与哈耶克**：聚焦外部免于强制[^anc-demo-1]\n- **亚里士多德**：强调城邦立法须培育公民德性\n- **奥古斯丁**：指出无恩典扶持的意志仍受制于骄傲的引力\n\n> [!gap] 库中空白提示\n> 当前书库尚未收录卢梭《社会契约论》原典，公意概念仅作间接引用。\n"
	a.m.wiki.EditBody = a.m.wiki.Markdown
	a.m.wiki.Locked = true

	a.m.thread.ModelOptions = []views.ModelChoice{
		{ID: "", Label: "默认模型 (Auto)"},
		{ID: "gpt-4o", Label: "Strong · gpt-4o"},
		{ID: "gpt-4o-mini", Label: "Fast · gpt-4o-mini"},
	}
	a.m.thread.BookChoices = []views.BookChoice{
		{ID: "", Title: "全部书目"},
		{ID: "b-mill", Title: "论自由"},
		{ID: "b-ari", Title: "尼各马可伦理学"},
	}
	a.m.thread.Messages = []views.ThreadMessage{
		{ID: "u1", Role: "user", Text: "密尔与亚里士多德对“自由与德性”的根本分歧是什么？", CreatedAt: "10:01"},
		{ID: "a1", Role: "assistant", Model: "gpt-4o", Text: "### 核心分歧\n\n1. **密尔（消极自由边界）**：只要不伤害他人，个人拥有完全的行动与思想自由[^anc-demo-1]。\n2. **亚里士多德（目的论德性）**：城邦的目的不仅是避免相互伤害，更在于培育公民的**实践智慧**（*phronesis*）。", Cites: []string{"anc-demo-1"}, CreatedAt: "10:01"},
		{ID: "u2", Role: "user", Text: "哈耶克在这一点上更接近谁？", CreatedAt: "10:03"},
		{ID: "a2", Role: "assistant", Model: "gpt-4o", Text: "哈耶克在**法治与自发秩序**框架下更接近密尔，反对由中央权威预先定义“唯一正确的善”。", CreatedAt: "10:03"},
	}

	// Build a rich multi-cluster Obsidian-style graph for visual audit.
	clusterTitles := []string{"自由与自治", "城邦与德性", "恩典与意志", "市场与秩序", "三艺与教育"}
	var mapNodes []views.MapNode
	var mapEdges []views.MapEdge
	for c := 0; c < 5; c++ {
		hub := fmt.Sprintf("hub-%d", c)
		mapNodes = append(mapNodes, views.MapNode{
			Slug: hub, Title: clusterTitles[c], PageType: "topic", Cluster: c, Active: true,
		})
		for k := 0; k < 7; k++ {
			id := fmt.Sprintf("n-%d-%d", c, k)
			mapNodes = append(mapNodes, views.MapNode{
				Slug: id, Title: fmt.Sprintf("%s·概念%d", clusterTitles[c][:6], k+1), PageType: "concept", Cluster: c, Active: k < 5,
			})
			mapEdges = append(mapEdges, views.MapEdge{From: hub, To: id, Kind: "wikilink", Weight: 1, Bidirectional: k%2 == 0})
			if k > 0 {
				mapEdges = append(mapEdges, views.MapEdge{From: id, To: fmt.Sprintf("n-%d-%d", c, k-1), Kind: "wikilink", Weight: 0.8})
			}
		}
		mapEdges = append(mapEdges, views.MapEdge{From: hub, To: fmt.Sprintf("hub-%d", (c+1)%5), Kind: "wikilink", Weight: 1, Bidirectional: true})
	}
	a.m.mapState.AllNodes = mapNodes
	a.m.mapState.AllEdges = mapEdges
	a.m.mapState.SelectedSlug = "hub-0"
	a.m.mapState.RebuildVisibleAndLayout()

	sess, err := headless.Open(a.Config(), nil, headless.Options{})
	if err != nil {
		t.Fatalf("headless.Open: %v", err)
	}
	defer sess.Close()

	shot := func(name string) {
		t.Helper()
		repaint(t, a, sess.Driver())
		repaint(t, a, sess.Driver())
		p := filepath.Join(outDir, name)
		if err := sess.Screenshot(p); err != nil {
			t.Fatalf("Screenshot %s: %v", name, err)
		}
		checkLayoutZero(t, sess.Driver(), name)
	}

	a.activateTab("library")
	shot("01-library.png")

	a.activateTab("wiki")
	a.inspectAnchor("anc-demo-1")
	a.m.inspector.Status = "needs_review"
	a.m.inspector.OldExcerpt = "人的意志若没有白白的恩典扶持，虽保有形式上的选择能力，却难以摆脱自爱与骄傲的引力。"
	a.m.inspector.Excerpt = "人的意志若没有白白的恩典扶持，虽保有形式上的选择能力；真正的自由是更新后的自由。"
	shot("02-wiki-inspector.png")
	a.m.inspector.Open = false
	a.m.wiki.Mode = "split"
	shot("02b-wiki-split.png")
	a.m.wiki.Mode = "read"

	a.activateTab("map")
	shot("03-map.png")
	if hit, ok := findHitByLabel(sess.Driver(), "知识地图画布"); ok {
		_ = sess.Driver().Press(hit.Bounds.X+hit.Bounds.Width*0.5, hit.Bounds.Y+hit.Bounds.Height*0.5, gfx.PointerButtonSecondary)
		_ = sess.Driver().Release(hit.Bounds.X+hit.Bounds.Width*0.5, hit.Bounds.Y+hit.Bounds.Height*0.5, gfx.PointerButtonSecondary)
		shot("03b-map-context-menu.png")
		_ = sess.Driver().Key(gfx.KeyEscape, 0)
	}

	a.activateTab("thread")
	a.m.inspector.Open = true
	a.m.inspector.Status = "active"
	shot("04-thread.png")

	a.activateTab("outputs")
	a.m.outputs.SelectedID = "out-ppt"
	shot("05-outputs-ppt.png")

	a.activateTab("reader")
	a.m.inspector.Tab = "annotations"
	shot("06-reader-inspector.png")
	a.m.inspector.Open = false

	a.activateTab("health")
	shot("07-health.png")

	a.activateTab("onboarding")
	a.m.onboarding.Step = 1
	shot("08-onboarding.png")

	a.activateTab("settings")
	a.m.settings.Category = "general"
	shot("09-settings-general.png")
	a.m.settings.Category = "models"
	shot("10-settings-models.png")
	a.m.settings.Category = "schema"
	shot("10b-settings-schema.png")

	a.m.palette.Open = true
	shot("11-palette.png")
	a.m.palette.Open = false

	a.activateTab("library")
	a.m.settings.DarkMode = true
	a.refreshTheme()
	shot("12-dark-library.png")

	a.activateTab("wiki")
	shot("13-dark-wiki.png")

	a.activateTab("map")
	shot("14-dark-map.png")

	// Cross-platform chrome simulation screenshots (Light mode).
	a.m.settings.DarkMode = false
	a.refreshTheme()
	a.activateTab("library")
	a.m.sidebarOpen = true
	a.titlebarInsetsFn = func() (float32, float32) { return 0, 138 }
	shot("15-win-chrome-library.png")

	a.m.sidebarOpen = false
	a.titlebarInsetsFn = func() (float32, float32) { return 70, 0 }
	shot("16-macos-collapsed-sidebar.png")

	// Additional Apple Books × Vibrancy polish shots (Light).
	a.m.sidebarOpen = true
	a.titlebarInsetsFn = nil
	a.activateTab("reader")
	a.m.inspector.Open = false
	a.m.reader.AAPopoverOpen = true
	shot("17-reader-aa-popover.png")
	a.m.reader.AAPopoverOpen = false
	a.m.inspector.Open = true
	a.m.companionTab = "agent"
	shot("17b-reader-agent-drawer.png")
	a.m.inspector.Open = false

	a.activateTab("map")
	a.m.atlasSub = "matrix"
	shot("18-atlas-matrix.png")
	a.m.atlasSub = "graph"

	a.activateTab("library")
	a.m.health.ReviewItems = []views.HealthReviewItem{
		{AnchorID: "anc-demo-1", BookID: "b-mill", BookTitle: "论自由", Exact: "人的意志若没有白白的恩典扶持。", CandidateExact: "真正的自由是更新后的自由。"},
	}
	a.m.maintDrawerOpen = true
	shot("19-maint-drawer.png")
	a.m.maintDrawerOpen = false

	savedBooks := a.m.library.Books
	a.m.library.Books = nil
	a.activateTab("library")
	shot("20-library-empty.png")
	a.m.library.Books = savedBooks
}

func TestAppIconAndBrandBitmap(t *testing.T) {
	icon := views.AppIcon()
	if icon.Size <= 0 || len(icon.RGBA) != icon.Size*icon.Size*4 {
		t.Fatalf("unexpected AppIcon: size=%d rgba=%d", icon.Size, len(icon.RGBA))
	}
	bm := views.BrandBitmap()
	if bm.Width != 128 || bm.Height != 128 || len(bm.Pix) != 128*128*4 || bm.ID == 0 {
		t.Fatalf("unexpected BrandBitmap: %dx%d pix=%d id=%d", bm.Width, bm.Height, len(bm.Pix), bm.ID)
	}
}

func TestCrossPlatformTitlebarAndWindowControls(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	lightCtrl := a.WindowControlsStyle()
	if lightCtrl.Minimize != "最小化" || lightCtrl.CloseName != "关闭" {
		t.Fatalf("expected localized window control labels, got %+v", lightCtrl)
	}
	a.m.settings.DarkMode = true
	a.refreshTheme()
	darkCtrl := a.WindowControlsStyle()
	if darkCtrl.Foreground == lightCtrl.Foreground {
		t.Fatalf("expected WindowControlsStyle foreground to adapt to DarkMode")
	}
	a.m.settings.DarkMode = false
	a.refreshTheme()

	for _, sz := range []struct{ w, h int }{{1340, 860}, {1080, 680}} {
		cfg := a.Config()
		cfg.Width, cfg.Height = sz.w, sz.h
		d, err := app.NewDriver(cfg, &gfx.Canvas{})
		if err != nil {
			t.Fatalf("NewDriver %dx%d: %v", sz.w, sz.h, err)
		}

		// Simulate Windows/Linux trailing window controls (0, 138) with sidebar open & collapsed.
		a.titlebarInsetsFn = func() (float32, float32) { return 0, 138 }
		for _, sb := range []bool{true, false} {
			a.m.sidebarOpen = sb
			repaint(t, a, d)
			checkLayoutZero(t, d, fmt.Sprintf("win-%dx%d-sb-%v", sz.w, sz.h, sb))
			snap := d.Snapshot()
			for _, h := range snap.Hits {
				if h.MovesWindow || h.Bounds.Y >= 56 || isWindowControlHit(h) {
					continue
				}
				if h.Bounds.X+h.Bounds.Width > float32(sz.w)-138+0.5 {
					t.Fatalf("win %dx%d sb=%v: topbar hit %q (%+v) overlaps trailing window controls", sz.w, sz.h, sb, h.Label, h.Bounds)
				}
			}
		}

		// Simulate macOS leading traffic lights (70, 0) with sidebar collapsed.
		a.titlebarInsetsFn = func() (float32, float32) { return 70, 0 }
		a.m.sidebarOpen = false
		repaint(t, a, d)
		checkLayoutZero(t, d, fmt.Sprintf("mac-collapsed-%dx%d", sz.w, sz.h))
		snap := d.Snapshot()
		for _, h := range snap.Hits {
			if h.MovesWindow || h.Bounds.Y >= 56 {
				continue
			}
			if h.Bounds.X < 70-0.5 {
				t.Fatalf("mac %dx%d collapsed: topbar hit %q (%+v) overlaps leading traffic lights", sz.w, sz.h, h.Label, h.Bounds)
			}
		}
		d.Close()
	}
}

func TestCrossPlatformShortcuts(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()
	repaint(t, a, d)

	// Toggle sidebar with Primary+B.
	if !a.m.sidebarOpen {
		t.Fatalf("expected sidebar open initially")
	}
	_, _ = d.ShortcutChord(v.Primary, 'b')
	repaint(t, a, d)
	if a.m.sidebarOpen {
		t.Fatalf("expected Primary+B to collapse sidebar")
	}

	// Toggle inspector with Primary+Shift+I.
	_, _ = d.ShortcutChord(v.Primary|v.Shift, 'i')
	repaint(t, a, d)
	if !a.m.inspector.Open {
		t.Fatalf("expected Primary+Shift+I to open inspector")
	}
	a.m.inspector.Open = false

	// Primary+1..5 switches core views.
	for idx, want := range []string{"library", "wiki", "map", "outputs", "health"} {
		_, _ = d.ShortcutChord(v.Primary, rune('1'+idx))
		repaint(t, a, d)
		if a.m.active != want {
			t.Fatalf("Primary+%d: active=%q, want %q", idx+1, a.m.active, want)
		}
	}

	// Ctrl+Tab cycles open tabs.
	prev := a.m.active
	_ = d.Key(gfx.KeyTab, v.Ctrl)
	repaint(t, a, d)
	if a.m.active == prev {
		t.Fatalf("expected Ctrl+Tab to cycle active tab from %q", prev)
	}

	// Primary+N creates new thread.
	_, _ = d.ShortcutChord(v.Primary, 'n')
	repaint(t, a, d)
	if a.m.active != "thread" {
		t.Fatalf("expected Primary+N to open thread, got %q", a.m.active)
	}

	// Primary+W closes active tab when >1 tabs open.
	beforeCount := len(a.m.openTabs)
	_, _ = d.ShortcutChord(v.Primary, 'w')
	repaint(t, a, d)
	if len(a.m.openTabs) != beforeCount-1 {
		t.Fatalf("expected Primary+W to close tab (%d -> %d)", beforeCount, len(a.m.openTabs))
	}

	// Primary+, opens settings.
	_, _ = d.ShortcutChord(v.Primary, ',')
	repaint(t, a, d)
	if a.m.active != "settings" {
		t.Fatalf("expected Primary+, to open settings, got %q", a.m.active)
	}
}

func TestMinWindowSizeZeroLayoutIssues(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	cfg := a.Config()
	cfg.Width = 1080
	cfg.Height = 680
	d, err := app.NewDriver(cfg, &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	for _, viewKey := range []string{"library", "wiki", "map", "thread", "outputs", "reader", "health", "onboarding", "settings"} {
		a.activateTab(viewKey)
		repaint(t, a, d)
		checkLayoutZero(t, d, "min-1080x680-"+viewKey)
	}
}

func isWindowControlHit(h gfx.Hit) bool {
	if h.Bounds.Y >= 40 {
		return false
	}
	switch h.Label {
	case "最小化", "最大化", "还原", "关闭":
		return true
	default:
		return false
	}
}

func findHitByLabel(d *app.Driver, label string) (gfx.Hit, bool) {
	snap := d.Snapshot()
	for i := len(snap.Hits) - 1; i >= 0; i-- {
		if isWindowControlHit(snap.Hits[i]) {
			continue
		}
		if snap.Hits[i].Label == label && !snap.Hits[i].ID.IsZero() {
			return snap.Hits[i], true
		}
	}
	return gfx.Hit{}, false
}

func clickHitLabel(t *testing.T, d *app.Driver, label string) {
	t.Helper()
	h, ok := findHitByLabel(d, label)
	if !ok {
		t.Fatalf("hit %q not found", label)
	}
	_ = d.Click(h.Bounds.X+h.Bounds.Width*0.5, h.Bounds.Y+h.Bounds.Height*0.5)
}

func hasHitLabel(d *app.Driver, label string) bool {
	_, ok := findHitByLabel(d, label)
	return ok
}

func scrollToVisibleHit(t *testing.T, a *App, d *app.Driver, label string) gfx.Hit {
	t.Helper()
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll for %q: %v", label, err)
	}
	for i := 0; i < 60; i++ {
		repaint(t, a, d)
		if h, ok := findHitByLabel(d, label); ok && !h.Offscreen && h.Bounds.Width > 0 && h.Bounds.Height > 0 {
			return h
		}
		if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: 220}); err != nil {
			t.Fatalf("scroll to %q: %v", label, err)
		}
	}
	t.Fatalf("visible hit %q not found after scrolling", label)
	return gfx.Hit{}
}

func scrollToHitLabel(t *testing.T, a *App, d *app.Driver, label string) {
	t.Helper()
	h := scrollToVisibleHit(t, a, d, label)
	_ = d.Click(h.Bounds.X+h.Bounds.Width*0.5, h.Bounds.Y+h.Bounds.Height*0.5)
}

func TestNewDesktopFeaturesV071(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// 1. Library sort default & persistence
	if a.m.library.SortBy != "imported_desc" {
		t.Fatalf("expected default Library SortBy=imported_desc, got %q", a.m.library.SortBy)
	}
	a.m.library.SortBy = "title_asc"
	a.persistPrefs()
	ds, err := library.LoadDesktopState(a.m.statePath)
	if err != nil || ds.LibrarySort != "title_asc" {
		t.Fatalf("expected persisted LibrarySort=title_asc, got %+v err=%v", ds, err)
	}

	// 2. Wiki Markdown rendering + split/source editor + toolbar snippet
	a.activateTab("wiki")
	a.m.wiki.Markdown = "## 自由与秩序\n\n参见 [[index|总索引]] 与原典[^anc-demo-1]。\n"
	a.m.wiki.EditBody = a.m.wiki.Markdown
	repaint(t, a, d)
	if a.m.wiki.ArticleMD.Height() <= 0 {
		t.Fatalf("expected rendered ArticleMD height > 0, got %v", a.m.wiki.ArticleMD.Height())
	}
	a.m.wiki.Mode = "split"
	repaint(t, a, d)
	if a.m.wiki.PreviewMD.Height() <= 0 {
		t.Fatalf("expected split PreviewMD height > 0, got %v", a.m.wiki.PreviewMD.Height())
	}
	beforeLen := len(a.m.wiki.EditBody)
	clickHitLabel(t, d, "H2")
	repaint(t, a, d)
	if len(a.m.wiki.EditBody) <= beforeLen {
		t.Fatalf("expected Wiki toolbar H2 button to insert snippet")
	}
	a.m.wiki.Mode = "read"

	// 3. Codex Thread: rhythm bar, model/book selectors, turn jump
	a.activateTab("thread")
	a.m.thread.ModelOptions = []views.ModelChoice{
		{ID: "", Label: "默认模型 (Auto)"},
		{ID: "gpt-4o", Label: "Strong · gpt-4o"},
	}
	a.m.thread.SelectedModel = "gpt-4o"
	a.m.thread.Messages = []views.ThreadMessage{
		{ID: "u1", Role: "user", Text: "第一轮问题", CreatedAt: "10:00"},
		{ID: "a1", Role: "assistant", Model: "gpt-4o", Text: "第一轮**回答**。", CreatedAt: "10:00"},
		{ID: "u2", Role: "user", Text: "第二轮问题", CreatedAt: "10:01"},
		{ID: "a2", Role: "assistant", Model: "gpt-4o", Text: "第二轮**回答**。", CreatedAt: "10:01"},
	}
	repaint(t, a, d)
	if !hasHitLabel(d, "第 1 轮 · 第一轮问题") || !hasHitLabel(d, "第 2 轮 · 第二轮问题") {
		t.Fatalf("expected left turn-rhythm bar ticks for both turns")
	}
	a.m.thread.RequestTurnJump(1)
	repaint(t, a, d)
	if a.m.thread.ActiveTurnIdx != 1 {
		t.Fatalf("expected ActiveTurnIdx=1 after RequestTurnJump, got %d", a.m.thread.ActiveTurnIdx)
	}

	// 4. Settings: Font switching + Schema & Prompt editing
	a.activateTab("settings")
	a.m.settings.Category = "general"
	a.m.settings.ReadingFont = "newsreader"
	a.refreshTheme()
	a.persistPrefs()
	if a.m.tok.ReadingFace == 0 {
		t.Fatalf("expected non-zero ReadingFace for newsreader")
	}
	ds, _ = library.LoadDesktopState(a.m.statePath)
	if ds.ReadingFont != "newsreader" {
		t.Fatalf("expected ReadingFont=newsreader persisted, got %q", ds.ReadingFont)
	}

	a.savePageTypeSchema(model.PageTypeSchema{
		Type:        "argument",
		Directory:   "arguments",
		Description: "核心论证梳理",
		Sections:    []string{"前提", "推论"},
		PromptFile:  "s4_compile.md",
	})
	a.savePromptTemplate("query.md", "# Custom Query Prompt\nAnswer with citations.")
	a.saveWikiSchemaRules(model.SchemaWikiConfig{
		Version:              1,
		RequireAnchorInClaim: true,
		MaxCardsPerPage:      16,
		EpistemicLabels:      []string{"原文明示"},
		StanceValues:         []string{"endorse", "refute"},
	})
	reopened, err := library.Open(libDir)
	if err != nil {
		t.Fatalf("library.Open: %v", err)
	}
	if _, ok := reopened.PageTypes["argument"]; !ok {
		t.Fatalf("expected saved argument page type on disk")
	}
	if !strings.Contains(reopened.Prompts["query.md"], "Custom Query Prompt") {
		t.Fatalf("expected saved query.md prompt on disk")
	}
	if reopened.WikiRules.MaxCardsPerPage != 16 {
		t.Fatalf("expected MaxCardsPerPage=16 on disk, got %d", reopened.WikiRules.MaxCardsPerPage)
	}

	// 5. Knowledge Map: right-click context menu (blank + node) & node pinning
	a.activateTab("map")
	a.m.mapState.AllNodes = []views.MapNode{
		{Slug: "liberty", Title: "自由", PageType: "concept", Active: true, X: 0, Y: 0},
		{Slug: "order", Title: "秩序", PageType: "concept", Active: true, X: 80, Y: 0},
	}
	a.m.mapState.AllEdges = []views.MapEdge{
		{From: "liberty", To: "order", Kind: "wikilink", Weight: 1},
	}
	a.m.mapState.OnlyCompiled = true
	a.m.mapState.HideOrphans = false
	a.m.mapState.RebuildVisibleAndLayout()
	repaint(t, a, d)

	hit, ok := findHitByLabel(d, "知识地图画布")
	if !ok {
		t.Fatalf("expected 知识地图画布 hit region")
	}
	// Right-click on empty corner -> canvas menu
	_ = d.Press(hit.Bounds.X+10, hit.Bounds.Y+10, gfx.PointerButtonSecondary)
	_ = d.Release(hit.Bounds.X+10, hit.Bounds.Y+10, gfx.PointerButtonSecondary)
	repaint(t, a, d)
	if !hasHitLabel(d, "适应全部节点") {
		t.Fatalf("expected canvas context menu with '适应全部节点'")
	}
	_ = d.Key(gfx.KeyEscape, 0)
	repaint(t, a, d)

	// Center on "liberty" then right-click center -> node menu + pin test
	a.m.mapState.CenterOnNode("liberty")
	repaint(t, a, d)
	cx := hit.Bounds.X + hit.Bounds.Width*0.5
	cy := hit.Bounds.Y + hit.Bounds.Height*0.5
	_ = d.Press(cx, cy, gfx.PointerButtonSecondary)
	_ = d.Release(cx, cy, gfx.PointerButtonSecondary)
	repaint(t, a, d)
	if !hasHitLabel(d, "固定节点位置") || !hasHitLabel(d, "围绕此概念提问") {
		t.Fatalf("expected node context menu items")
	}
	clickHitLabel(t, d, "固定节点位置")
	repaint(t, a, d)

	var pinnedX, pinnedY float32
	for _, n := range a.m.mapState.Nodes {
		if n.Slug == "liberty" {
			if !n.Pinned {
				t.Fatalf("expected liberty node to be Pinned")
			}
			pinnedX, pinnedY = n.X, n.Y
		}
	}
	views.StepGraphPhysics(a.m.mapState.Nodes, a.m.mapState.Edges, a.m.mapState.Physics, -1, 0.8)
	for _, n := range a.m.mapState.Nodes {
		if n.Slug == "liberty" && (n.X != pinnedX || n.Y != pinnedY) {
			t.Fatalf("expected pinned node coordinates to stay fixed (%v,%v) != (%v,%v)", n.X, n.Y, pinnedX, pinnedY)
		}
	}
}

func TestCalibratedUXFixes(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// 1. Lint target resolution maps file path -> Wiki slug & readable title.
	slug, title := a.resolveLintIssueTarget("wiki/concepts/provenance.md")
	if slug != "concepts/provenance" || title == "" || strings.HasSuffix(title, ".md") {
		t.Fatalf("unexpected resolveLintIssueTarget: slug=%q title=%q", slug, title)
	}

	// 2. Duplicate Wiki item titles are disambiguated.
	dupItems := []views.WikiItem{
		{Slug: "sources/b1-1", Title: "《诸神的面具》第 1 部分"},
		{Slug: "sources/b1-2", Title: "《诸神的面具》第 2 部分"},
	}
	disambiguateWikiItemTitles(dupItems)
	if dupItems[0].Title == dupItems[1].Title {
		t.Fatalf("expected disambiguated Wiki titles, both got %q", dupItems[0].Title)
	}

	// 3. Reader mid-sentence hard breaks merge cleanly.
	passages := normalizeReaderPassages([]model.Block{
		{RawText: "读的是塞德伯和什鲁斯伯里学校"},
		{RawText: "，一八四〇年进三一学院深造。"},
	})
	if len(passages) != 1 || !strings.Contains(passages[0], "学校，一八四〇年") {
		t.Fatalf("expected merged passage, got %+v", passages)
	}

	// 4. Thread hides turn-rhythm bar on < 2 turns, shows on >= 2 turns.
	a.activateTab("thread")
	a.m.thread.Messages = []views.ThreadMessage{
		{ID: "u1", Role: "user", Text: "单轮问题", CreatedAt: "10:00"},
		{ID: "a1", Role: "assistant", Text: "单轮回答", CreatedAt: "10:00"},
	}
	repaint(t, a, d)
	if hasHitLabel(d, "第 1 轮 · 单轮问题") {
		t.Fatalf("expected turn-rhythm bar hidden when < 2 turns")
	}
	a.m.thread.Messages = append(a.m.thread.Messages,
		views.ThreadMessage{ID: "u2", Role: "user", Text: "第二轮问题", CreatedAt: "10:01"},
		views.ThreadMessage{ID: "a2", Role: "assistant", Text: "第二轮回答", CreatedAt: "10:01"},
	)
	repaint(t, a, d)
	if !hasHitLabel(d, "第 1 轮 · 单轮问题") || !hasHitLabel(d, "第 2 轮 · 第二轮问题") {
		t.Fatalf("expected turn-rhythm bar visible when >= 2 turns")
	}

	// 5. Context-aware Inspector auto-closes when switching to map / settings / health.
	a.activateTab("wiki")
	a.m.inspector.Open = true
	repaint(t, a, d)
	a.activateTab("map")
	if a.m.inspector.Open {
		t.Fatalf("expected inspector to auto-close when switching to map")
	}

	// 6. Wiki [^1] footnote resolves via AnchorMap and opens Inspector on click.
	a.activateTab("wiki")
	a.m.wiki.Markdown = "测试引文[^1]。\n"
	a.m.wiki.AnchorMap = map[string]string{"1": "anc-demo-1"}
	repaint(t, a, d)
	if hit, ok := findHitByLabel(d, "[1]"); ok {
		clickHitLabel(t, d, "[1]")
		repaint(t, a, d)
		if !a.m.inspector.Open || a.m.inspector.AnchorID != "anc-demo-1" {
			t.Fatalf("expected clicking [1] to open inspector for anc-demo-1, got open=%v id=%q (hit=%+v)", a.m.inspector.Open, a.m.inspector.AnchorID, hit)
		}
	} else {
		t.Fatalf("expected [1] link hit region in rendered Wiki")
	}
}

func writeAnchorRecords(t *testing.T, libDir, bookID string, anchors ...model.Anchor) {
	t.Helper()
	dir := filepath.Join(libDir, "build", "anchors")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf strings.Builder
	for _, a := range anchors {
		raw, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(filepath.Join(dir, bookID+".jsonl"), []byte(buf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCloseWaitsForBackgroundTasksAndBlocksAccess(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	ctx, _, _, done := a.beginBackground()
	started := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		close(started)
		<-ctx.Done()
		time.Sleep(40 * time.Millisecond)
		close(exited)
		done()
	}()
	<-started
	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-exited:
	default:
		t.Fatal("Close returned before background task exited")
	}
	if !a.isClosed() {
		t.Fatal("expected app marked closed")
	}
	// Posting and refreshing after Close must be safe no-ops.
	a.post(func() { t.Error("posted callback ran after Close") })
	a.refreshAll()
	a.onWake()
	if err := a.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestSwitchLibraryWaitsForBackgroundTasks(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	root := t.TempDir()
	libB := filepath.Join(root, "libB")
	if _, err := library.Init(libB); err != nil {
		t.Fatalf("init libB: %v", err)
	}
	ctx, _, _, done := a.beginBackground()
	started := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		close(started)
		<-ctx.Done()
		time.Sleep(40 * time.Millisecond)
		close(exited)
		done()
	}()
	<-started
	a.switchLibrary(libB)
	select {
	case <-exited:
	default:
		t.Fatal("switchLibrary returned before background task exited")
	}
	if a.svc == nil || a.svc.Lib == nil || filepath.Clean(a.svc.Lib.Root) != filepath.Clean(libB) {
		t.Fatalf("expected active library %s, got %+v", libB, a.svc)
	}
}

func TestSaveConfigNeverPersistsEnvAPIKey(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	t.Setenv("OPENAI_API_KEY", "sk-env-secret")
	if err := a.svc.ReloadConfig(); err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	if a.svc.Lib.Config.LLM.APIKey != "sk-env-secret" {
		t.Fatalf("expected runtime key from env, got %q", a.svc.Lib.Config.LLM.APIKey)
	}
	a.m.settings.ChatAPIKey = ""
	a.m.settings.ChatProvider = "openai-compatible"
	a.m.settings.ChatBaseURL = "https://example.invalid/v1"
	a.m.settings.ChatModel = "gpt-test"
	a.saveParserPolicy(model.ParsersConfig{OCRFallback: "auto"})
	a.saveSettingsConfig()

	credPath := filepath.Join(libDir, ".ardea.credentials.toml")
	if raw, err := os.ReadFile(credPath); err == nil {
		if strings.Contains(string(raw), "sk-env-secret") {
			t.Fatalf(".ardea.credentials.toml persisted env API key:\n%s", raw)
		}
	} else if !os.IsNotExist(err) {
		t.Fatalf("read credentials: %v", err)
	}
	rawCfg, err := os.ReadFile(filepath.Join(libDir, "ardea.toml"))
	if err != nil {
		t.Fatalf("read ardea.toml: %v", err)
	}
	if strings.Contains(string(rawCfg), "sk-env-secret") {
		t.Fatalf("ardea.toml leaked env API key:\n%s", rawCfg)
	}
}

func TestBackgroundTaskSwitchLibraryIsolation(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	root := t.TempDir()
	libB := filepath.Join(root, "libB")
	if _, err := library.Init(libB); err != nil {
		t.Fatalf("init libB: %v", err)
	}
	src := filepath.Join(root, "extra.md")
	if err := os.WriteFile(src, []byte("# 导入测试\n\n跨库隔离测试正文。\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a.importFiles([]string{src})
	if !a.m.importing {
		t.Fatalf("expected import to start")
	}
	a.switchLibrary(libB)
	a.bgWG.Wait()
	a.onWake()

	if a.svc == nil || a.svc.Lib == nil || filepath.Clean(a.svc.Lib.Root) != filepath.Clean(libB) {
		t.Fatalf("expected active library %s, got %+v", libB, a.svc)
	}
	books, err := a.svc.Meta.ListBooks(context.Background())
	if err != nil {
		t.Fatalf("ListBooks: %v", err)
	}
	if len(books) != 0 {
		t.Fatalf("old import leaked books into new library: %+v", books)
	}
	if len(a.m.library.Books) != 0 || len(a.m.workspace.Threads) != 0 || len(a.m.workspace.Outputs) != 0 {
		t.Fatalf("stale callback polluted new library state: books=%d threads=%d outputs=%d",
			len(a.m.library.Books), len(a.m.workspace.Threads), len(a.m.workspace.Outputs))
	}
	if !strings.Contains(a.m.status, "已切换书库") {
		t.Fatalf("stale callback overwrote status: %q", a.m.status)
	}
	if a.m.importing || a.m.importProgress != 0 {
		t.Fatalf("stale import state not cleared: importing=%v progress=%d", a.m.importing, a.m.importProgress)
	}
}

func TestReindexRebuildsEngine(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	oldEngine := a.engine
	if oldEngine == nil {
		t.Fatal("expected engine before reindex")
	}
	a.m.toasts = v.Toaster{}
	a.runReindexAsync()
	a.bgWG.Wait()
	a.onWake()

	if a.engine == nil || a.engine == oldEngine {
		t.Fatalf("expected engine to be rebuilt after reindex")
	}
	if !strings.Contains(a.m.status, "重建索引完成") {
		t.Fatalf("unexpected status after reindex: %q", a.m.status)
	}
	if _, err := a.engine.Lint(context.Background(), pipeline.LintOptions{}); err != nil {
		t.Fatalf("rebuilt engine Lint: %v", err)
	}
	if _, err := a.engine.LoadMap(context.Background()); err != nil && !os.IsNotExist(err) {
		t.Fatalf("rebuilt engine LoadMap: %v", err)
	}
}

func TestReindexFailureReportsRealErrorInsteadOfCanceled(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	mapPath := filepath.Join(a.svc.Lib.Root, "build", "map.json")
	if err := os.MkdirAll(filepath.Dir(mapPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mapPath, []byte("{corrupt-map-json"), 0o644); err != nil {
		t.Fatal(err)
	}

	a.m.toasts = v.Toaster{}
	a.runReindexAsync()
	a.bgWG.Wait()
	a.onWake()

	if strings.Contains(a.m.status, "已取消") {
		t.Fatalf("expected real reindex error, got false cancel status: %q", a.m.status)
	}
	if !strings.Contains(a.m.status, "重建索引失败：") {
		t.Fatalf("expected '重建索引失败：...' status, got %q", a.m.status)
	}
}

func TestLegacyWorkspaceMigrationAndSaveErrors(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	bookID := ""
	if len(a.m.library.Books) > 0 {
		bookID = a.m.library.Books[0].ID
	}
	if bookID == "" {
		t.Fatal("expected sample book")
	}

	legacy := map[string]any{
		"threads": []map[string]any{{
			"id":         "thr_legacy",
			"title":      "旧版对话",
			"messages":   []map[string]any{},
			"updated_at": "2026-01-01 00:00",
		}},
		"outputs": []map[string]any{{
			"id":         "out_legacy",
			"kind":       "md",
			"title":      "旧版产出",
			"summary":    "legacy",
			"markdown":   "# legacy",
			"updated_at": "2026-01-01 00:00",
		}},
		"annotations": []map[string]any{{
			"id":         "ann_legacy",
			"book_id":    bookID,
			"section_id": "",
			"quote":      "旧引文",
			"note":       "旧批注",
			"created_at": "2026-01-01 00:00",
		}},
	}
	raw, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	legacyDir := filepath.Join(libDir, ".ardea")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "workspace.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}

	a.refreshAll()
	for _, rel := range []string{
		filepath.Join("workspace", "threads", "thr_legacy.json"),
		filepath.Join("workspace", "outputs", "out_legacy.json"),
		filepath.Join("workspace", "annotations", bookID+".json"),
	} {
		if _, err := os.Stat(filepath.Join(libDir, rel)); err != nil {
			t.Fatalf("expected migrated file %s: %v", rel, err)
		}
	}
	hasLegacyThread, hasLegacyOutput, hasLegacyAnn, hasSeededThread := false, false, false, false
	for _, th := range a.m.workspace.Threads {
		if th.ID == "thr_legacy" {
			hasLegacyThread = true
		}
		if th.ID == "th-1" {
			hasSeededThread = true
		}
	}
	for _, d := range a.m.workspace.Outputs {
		if d.ID == "out_legacy" {
			hasLegacyOutput = true
		}
	}
	for _, an := range a.m.workspace.Annotations {
		if an.ID == "ann_legacy" {
			hasLegacyAnn = true
			if an.Scope == "" {
				t.Fatalf("migrated annotation missing scope: %+v", an)
			}
		}
	}
	if !hasLegacyThread || !hasLegacyOutput || !hasLegacyAnn || !hasSeededThread {
		t.Fatalf("migrated workspace missing objects: legacyThread=%v legacyOutput=%v legacyAnn=%v seededThread=%v",
			hasLegacyThread, hasLegacyOutput, hasLegacyAnn, hasSeededThread)
	}

	a.m.reader.BookID = bookID
	a.m.toasts = v.Toaster{}
	beforeAnns := len(a.m.workspace.Annotations)
	a.addAnnotation("迁移后的新批注")
	if len(a.m.workspace.Annotations) != beforeAnns+1 {
		t.Fatalf("expected annotation added, got %d -> %d (status=%q)", beforeAnns, len(a.m.workspace.Annotations), a.m.status)
	}
	newAnn := a.m.workspace.Annotations[len(a.m.workspace.Annotations)-1]
	if !strings.HasPrefix(newAnn.ID, "ann_") {
		t.Fatalf("expected random annotation id, got %q", newAnn.ID)
	}
	loaded, err := views.LoadWorkspaceData(libDir)
	if err != nil {
		t.Fatalf("reload workspace: %v", err)
	}
	foundNew := false
	for _, an := range loaded.Annotations {
		if an.ID == newAnn.ID {
			foundNew = true
		}
	}
	if !foundNew {
		t.Fatalf("new annotation not persisted")
	}

	// Force a save error and verify it surfaces without mutating in-memory state.
	annDir := filepath.Join(libDir, "workspace", "annotations")
	if err := os.RemoveAll(annDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(annDir, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.m.toasts = v.Toaster{}
	a.m.status = ""
	beforeAnns = len(a.m.workspace.Annotations)
	a.addAnnotation("保存必然失败")
	if len(a.m.workspace.Annotations) != beforeAnns {
		t.Fatalf("failed save must not mutate workspace annotations")
	}
	if !strings.Contains(a.m.status, "失败") {
		t.Fatalf("expected failure status, got %q", a.m.status)
	}
	if a.m.toasts.Len() == 0 {
		t.Fatalf("expected error toast on save failure")
	}
}

func TestConfirmAnchorUsesKernelReview(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	ctx := context.Background()
	base, err := a.svc.Meta.GetAnchor(ctx, "anc-demo-1")
	if err != nil || base == nil {
		t.Fatalf("get seed anchor: %v", err)
	}
	rawDoc, err := os.ReadFile(a.svc.Lib.DocIRPath(base.BookID, base.RevisionID))
	if err != nil {
		t.Fatalf("read doc-ir: %v", err)
	}
	var doc model.CanonicalDocument
	if err := json.Unmarshal(rawDoc, &doc); err != nil {
		t.Fatalf("decode doc-ir: %v", err)
	}
	quote := "知识处理引擎必须保证原典溯源可靠。"
	var candidate *model.Anchor
	for _, blk := range append(append([]model.Block{}, doc.Blocks...), doc.Footnotes...) {
		if idx := strings.Index(blk.RawText, quote); idx >= 0 {
			candidate, err = anchor.MintAnchorAt(&doc, blk.BlockID, idx, idx+len(quote))
			if err != nil {
				t.Fatalf("MintAnchorAt: %v", err)
			}
			break
		}
	}
	if candidate == nil {
		t.Fatalf("could not locate review candidate in document")
	}
	now := time.Now().UTC()
	mk := func(id, candBlock, candExact string) model.Anchor {
		return model.Anchor{
			AnchorID:         id,
			BookID:           base.BookID,
			RevisionID:       base.RevisionID,
			SectionID:        "old-section",
			BlockID:          "old-block",
			Exact:            "original",
			Status:           model.AnchorNeedsReview,
			CandidateBlockID: candBlock,
			CandidateExact:   candExact,
			CandidatePrefix:  candidate.Prefix,
			CandidateSuffix:  candidate.Suffix,
			MigrationNote:    "review",
			CreatedAt:        now,
		}
	}
	invalid := mk("anc-review-invalid", candidate.BlockID, "不存在于原典中的候选引文")
	valid := mk("anc-review-valid", candidate.BlockID, candidate.Exact)
	for _, anc := range []*model.Anchor{&invalid, &valid} {
		if err := a.svc.Meta.SaveAnchor(ctx, anc); err != nil {
			t.Fatalf("SaveAnchor %s: %v", anc.AnchorID, err)
		}
	}
	writeAnchorRecords(t, libDir, base.BookID, invalid, valid)

	a.m.toasts = v.Toaster{}
	a.confirmAnchor("anc-review-invalid")
	gotInvalid, err := a.svc.Meta.GetAnchor(ctx, "anc-review-invalid")
	if err != nil {
		t.Fatalf("GetAnchor invalid: %v", err)
	}
	if gotInvalid.Status != model.AnchorNeedsReview {
		t.Fatalf("invalid candidate must remain needs_review, got %q", gotInvalid.Status)
	}
	if a.m.toasts.Len() == 0 || !strings.Contains(a.m.status, "确认锚点失败") {
		t.Fatalf("expected error feedback for invalid candidate: toasts=%d status=%q", a.m.toasts.Len(), a.m.status)
	}

	a.m.toasts = v.Toaster{}
	a.confirmAnchor("anc-review-valid")
	gotValid, err := a.svc.Meta.GetAnchor(ctx, "anc-review-valid")
	if err != nil {
		t.Fatalf("GetAnchor valid: %v", err)
	}
	if gotValid.Status != model.AnchorActive || gotValid.Exact != candidate.Exact || gotValid.BlockID != candidate.BlockID {
		t.Fatalf("valid candidate not activated: %+v (status=%q)", gotValid, a.m.status)
	}
	if !a.m.inspector.Open || a.m.inspector.AnchorID != "anc-review-valid" || a.m.inspector.Status != string(model.AnchorActive) {
		t.Fatalf("inspector not refreshed after confirm: %+v", a.m.inspector)
	}
}

func hasSnapshotText(d *app.Driver, substr string) bool {
	var b strings.Builder
	for _, t := range d.Snapshot().Texts {
		b.WriteString(t.Value)
	}
	return strings.Contains(b.String(), substr)
}

type wave4bFakeProvider struct {
	answer string
}

func (f *wave4bFakeProvider) ChatText(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: f.answer}, nil
}

func (f *wave4bFakeProvider) ChatJSON(ctx context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	if req.SchemaName == "search_term_expansion" && f.answer != "" {
		if err := json.Unmarshal([]byte(f.answer), target); err != nil {
			return nil, err
		}
		return &llm.ChatResponse{Content: f.answer, Model: req.Model}, nil
	}
	return nil, errors.New("offline test provider")
}

func (f *wave4bFakeProvider) EstimateCost(model string, promptTokens, completionTokens int) float64 {
	return 0
}

func TestWave4BOutputExportAndStructuredQA(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	ctx := context.Background()
	baseAnc, err := a.svc.Meta.GetAnchor(ctx, "anc-demo-1")
	if err != nil || baseAnc == nil {
		t.Fatalf("get seed anchor: %v", err)
	}
	citeID := "a_11111111"
	realAnc := *baseAnc
	realAnc.AnchorID = citeID
	realAnc.Status = model.AnchorActive
	realAnc.CreatedAt = time.Now()
	if err := a.svc.Meta.SaveAnchor(ctx, &realAnc); err != nil {
		t.Fatalf("SaveAnchor %s: %v", citeID, err)
	}
	wikiPath := filepath.Join(a.svc.Lib.WikiDir(), "concepts", "provenance.md")
	wikiMD := "---\ntitle: 原典溯源\nslug: concepts/provenance\npage_type: concept\nlocked: false\n---\n\n## 共识\n\n知识处理引擎必须保证原典溯源可靠 [^" + citeID + "]。\n"
	if err := os.WriteFile(wikiPath, []byte(wikiMD), 0o644); err != nil {
		t.Fatalf("write provenance wiki: %v", err)
	}

	// Marp export must keep every slide's cites and the trailing total citation appendix.
	marpDoc := views.OutputDoc{
		ID:    "out-marp-full",
		Kind:  "ppt",
		Title: "Marp 引文完整性",
		Slides: []views.OutputSlide{
			{Title: "第一页", Bullets: []string{"核心原则"}, Cites: []string{"anc-slide-1"}},
			{Title: "第二页", Bullets: []string{"工程实现"}, Cites: []string{"anc-slide-2"}},
		},
		Cites: []string{citeID},
	}
	marpPath := filepath.Join(t.TempDir(), "marp.md")
	if err := views.ExportOutputFile(marpDoc, marpPath); err != nil {
		t.Fatalf("ExportOutputFile: %v", err)
	}
	marpRaw, err := os.ReadFile(marpPath)
	if err != nil {
		t.Fatalf("read marp: %v", err)
	}
	for _, want := range []string{"[^anc-slide-1]", "[^anc-slide-2]", "# 原典引文汇总", "- [^" + citeID + "]"} {
		if !strings.Contains(string(marpRaw), want) {
			t.Fatalf("marp export missing %q:\n%s", want, string(marpRaw))
		}
	}

	// Slide-only cites (empty doc.Cites) must still emit a deduplicated appendix.
	slideOnlyDoc := views.OutputDoc{
		ID:    "out-marp-slide-only",
		Kind:  "ppt",
		Title: "仅幻灯片引文",
		Slides: []views.OutputSlide{
			{Title: "第一页", Bullets: []string{"核心原则"}, Cites: []string{"anc-slide-1", "anc-slide-2", "anc-slide-1"}},
		},
	}
	slideOnlyPath := filepath.Join(t.TempDir(), "marp-slide-only.md")
	if err := views.ExportOutputFile(slideOnlyDoc, slideOnlyPath); err != nil {
		t.Fatalf("ExportOutputFile slide-only: %v", err)
	}
	slideOnlyRaw, err := os.ReadFile(slideOnlyPath)
	if err != nil {
		t.Fatalf("read slide-only marp: %v", err)
	}
	slideOnlyText := string(slideOnlyRaw)
	if !strings.Contains(slideOnlyText, "# 原典引文汇总") {
		t.Fatalf("slide-only marp export missing appendix:\n%s", slideOnlyText)
	}
	for _, cid := range []string{"anc-slide-1", "anc-slide-2"} {
		if got := strings.Count(slideOnlyText, "- [^"+cid+"]"); got != 1 {
			t.Fatalf("slide-only appendix cite %s count = %d, want 1:\n%s", cid, got, slideOnlyText)
		}
	}

	var realPPT views.OutputDoc
	for _, doc := range a.m.workspace.Outputs {
		if doc.ID == "out-ppt" {
			realPPT = doc
			break
		}
	}
	if realPPT.ID == "" {
		t.Fatal("seeded out-ppt not found")
	}
	a.exportOutputMarp(realPPT)
	if _, err := os.Stat(filepath.Join(libDir, "export", "outputs", "out-ppt.md")); err != nil {
		t.Fatalf("missing marp output: %v", err)
	}
	if a.m.outputs.Verify == nil || !a.m.outputs.Verify.Checked || !a.m.outputs.Verify.Valid || len(a.m.outputs.Verify.Items) == 0 || a.m.outputs.Verify.Items[0].Status != "active" {
		t.Fatalf("unexpected verify state after marp export: %+v", a.m.outputs.Verify)
	}

	a.exportOutputPPTX(realPPT)
	pptxPath := filepath.Join(libDir, "export", "outputs", "out-ppt.pptx")
	zr, err := zip.OpenReader(pptxPath)
	if err != nil {
		t.Fatalf("open exported pptx: %v", err)
	}
	hasPresentation := false
	for _, f := range zr.File {
		if f.Name == "ppt/presentation.xml" {
			hasPresentation = true
			break
		}
	}
	_ = zr.Close()
	if !hasPresentation {
		t.Fatalf("exported pptx missing ppt/presentation.xml")
	}
	if a.m.outputs.Verify == nil || !a.m.outputs.Verify.Checked || !a.m.outputs.Verify.Valid {
		t.Fatalf("unexpected verify state after pptx export: %+v", a.m.outputs.Verify)
	}

	// Q&A output generation uses full structured content with real cited anchors (no 64-char truncation).
	longLine := "这是完整保留的第一条长要点，用于验证结构化产出不再被截断为六十四字符，并且完整保留立场限定、限定条件、原典出处与论证细节，确保导出后仍然可以直接用于汇报与复核。"
	answer := "## 溯源原则\n\n" + longLine + "[^" + citeID + "]\n第二行补充说明。\n\n## 工程保障\n\n第三条完整要点同样不截断。\n"
	fake := &wave4bFakeProvider{answer: answer}
	a.engine = pipeline.NewEngine(a.svc.Lib, a.svc.Meta, nil, fake, a.svc.Budget)
	a.m.thread.ThreadID = "th-1"
	a.m.thread.Title = "原典溯源机制"
	a.sendThreadQueryAsync("请整理原典溯源机制", "ppt", "fake-model", "")
	a.bgWG.Wait()
	a.onWake()

	if strings.Contains(a.m.status, "失败") {
		t.Fatalf("structured Q&A failed: status=%q", a.m.status)
	}
	var assistant views.ThreadMessage
	for i := len(a.m.thread.Messages) - 1; i >= 0; i-- {
		if a.m.thread.Messages[i].Role == "assistant" {
			assistant = a.m.thread.Messages[i]
			break
		}
	}
	if assistant.OutputID == "" || !strings.Contains(assistant.Text, longLine) || !strings.Contains(strings.Join(assistant.Cites, ","), citeID) {
		t.Fatalf("unexpected assistant message: %+v", assistant)
	}
	var generated views.OutputDoc
	for _, doc := range a.m.workspace.Outputs {
		if doc.ID == assistant.OutputID {
			generated = doc
			break
		}
	}
	if generated.ID == "" || generated.Kind != "ppt" || len(generated.Slides) < 2 {
		t.Fatalf("missing multi-slide generated output: %+v", generated)
	}
	foundLong, foundSlideCite := false, false
	for _, sl := range generated.Slides {
		for _, b := range sl.Bullets {
			if strings.Contains(b, longLine) {
				foundLong = true
			}
		}
		for _, c := range sl.Cites {
			if c == citeID {
				foundSlideCite = true
			}
		}
	}
	if !foundLong || !foundSlideCite || !strings.Contains(strings.Join(generated.Cites, ","), citeID) {
		t.Fatalf("structured output lost full text or cites: %+v", generated)
	}
	if a.m.outputs.SelectedID != generated.ID || a.m.outputs.Verify == nil || !a.m.outputs.Verify.Checked || !a.m.outputs.Verify.Valid {
		t.Fatalf("generated output not selected/verified: selected=%q verify=%+v", a.m.outputs.SelectedID, a.m.outputs.Verify)
	}
	loaded, err := views.LoadWorkspaceData(libDir)
	if err != nil {
		t.Fatalf("LoadWorkspaceData: %v", err)
	}
	foundSaved := false
	for _, doc := range loaded.Outputs {
		if doc.ID == generated.ID {
			foundSaved = true
		}
	}
	if !foundSaved {
		t.Fatalf("generated output not persisted to workspace")
	}

	// Direct offline structured generation for markdown/outline keeps full text.
	for _, kind := range []string{"md", "outline"} {
		doc, err := a.engine.GenerateStructuredOutput(context.Background(), pipeline.StructuredOutputOptions{
			Question: "整理问答", Answer: answer, Kind: kind, CitedAnchorIDs: []string{citeID}, Model: "fake-model",
		})
		if err != nil {
			t.Fatalf("GenerateStructuredOutput %s: %v", kind, err)
		}
		switch kind {
		case "md":
			if doc.Markdown != answer {
				t.Fatalf("markdown output truncated or altered: %q", doc.Markdown)
			}
		case "outline":
			if len(doc.Rows) == 0 || !strings.Contains(fmt.Sprintf("%+v", doc.Rows), longLine) {
				t.Fatalf("outline output lost full text: %+v", doc.Rows)
			}
		}
	}
}

func TestWave4BFocusScopeAndClassification(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	ctx := context.Background()
	if len(a.m.library.Books) == 0 {
		t.Fatal("expected sample book")
	}
	book1 := a.m.library.Books[0].ID

	secondPath := filepath.Join(t.TempDir(), "second.md")
	if err := os.WriteFile(secondPath, []byte("# 罗马史\n\n共和制度强调混合政体与权力制衡。\n"), 0o644); err != nil {
		t.Fatalf("write second book: %v", err)
	}
	add2, err := a.svc.AddBook(ctx, secondPath, service.AddOptions{})
	if err != nil {
		t.Fatalf("AddBook second: %v", err)
	}
	book2 := add2.BookID
	baseAnc, err := a.svc.Meta.GetAnchor(ctx, "anc-demo-1")
	if err != nil || baseAnc == nil {
		t.Fatalf("get seed anchor: %v", err)
	}
	realAnc := *baseAnc
	realAnc.AnchorID = "a_11111111"
	realAnc.Status = model.AnchorActive
	realAnc.CreatedAt = time.Now()
	if err := a.svc.Meta.SaveAnchor(ctx, &realAnc); err != nil {
		t.Fatalf("SaveAnchor book1: %v", err)
	}
	secs, _ := a.svc.Meta.ListSections(ctx, book2, add2.RevisionID)
	if len(secs) == 0 {
		t.Fatal("second book has no sections")
	}
	blks, _ := a.svc.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
	if len(blks) == 0 {
		t.Fatal("second book has no blocks")
	}
	quote2 := strings.TrimSpace(blks[0].RawText)
	if err := a.svc.Meta.SaveAnchor(ctx, &model.Anchor{
		AnchorID:   "a_22222222",
		BookID:     book2,
		RevisionID: add2.RevisionID,
		SectionID:  secs[0].SectionID,
		BlockID:    blks[0].BlockID,
		Exact:      quote2,
		Status:     model.AnchorActive,
		CreatedAt:  time.Now(),
	}); err != nil {
		t.Fatalf("SaveAnchor book2: %v", err)
	}

	wikiDir := a.svc.Lib.WikiDir()
	_ = os.MkdirAll(filepath.Join(wikiDir, "concepts"), 0o755)
	firstWiki := "---\ntitle: 原典溯源\nslug: concepts/provenance\npage_type: concept\nlocked: false\n---\n\n## 共识\n\n知识处理引擎必须保证原典溯源可靠 [^a_11111111]。\n"
	if err := os.WriteFile(filepath.Join(wikiDir, "concepts", "provenance.md"), []byte(firstWiki), 0o644); err != nil {
		t.Fatalf("write provenance wiki: %v", err)
	}
	secondWiki := "---\ntitle: 罗马共和\nslug: concepts/roman\npage_type: concept\nlocked: false\n---\n\n## 制度\n\n共和制度强调混合政体与权力制衡 [^a_22222222]。\n"
	if err := os.WriteFile(filepath.Join(wikiDir, "concepts", "roman.md"), []byte(secondWiki), 0o644); err != nil {
		t.Fatalf("write second wiki: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(libDir, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	mapRaw := `{"concepts":[{"concept_id":"concepts/provenance"},{"concept_id":"concepts/roman"}],"edges":[{"source_slug":"concepts/provenance","target_slug":"concepts/roman","kind":"wikilink","weight":1}]}`
	if err := os.WriteFile(filepath.Join(libDir, "build", "map.json"), []byte(mapRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := library.SaveCurationTaxonomy(libDir, model.CurationTaxonomy{
		Shelves: []model.ShelfDefinition{{ID: "ethics", Name: "伦理学书架", TagsAll: []string{"哲学/伦理"}}},
	}); err != nil {
		t.Fatalf("SaveCurationTaxonomy: %v", err)
	}
	if err := a.svc.ReloadLibraryConfig(); err != nil {
		t.Fatalf("ReloadLibraryConfig: %v", err)
	}
	a.refreshAll()

	if len(a.m.library.Books) != 2 {
		t.Fatalf("expected 2 books after refresh, got %d", len(a.m.library.Books))
	}
	if len(a.m.library.Shelves) != 1 || a.m.library.Shelves[0].Name != "伦理学书架" {
		t.Fatalf("expected custom shelf, got %+v", a.m.library.Shelves)
	}

	// Hierarchical tag tree aggregates slash-prefixes.
	tree := views.BuildTagTree([]views.BookCard{
		{ID: "a", Tags: []string{"哲学/伦理"}},
		{ID: "b", Tags: []string{"哲学/政治/制度"}},
	})
	treeCounts := map[string]views.TagTreeItem{}
	for _, item := range tree {
		treeCounts[item.Tag] = item
	}
	if treeCounts["哲学"].Count != 2 || treeCounts["哲学/伦理"].Count != 1 || treeCounts["哲学/政治"].Count != 1 || treeCounts["哲学/政治/制度"].Depth != 2 {
		t.Fatalf("unexpected tag tree: %+v", tree)
	}

	a.saveBookClassification(book1, model.BookClassification{Profile: model.ProfileAcademic, Tags: []string{"哲学/伦理"}})
	if !strings.Contains(a.m.library.ClassStatus, "已保存") || a.m.library.ClassTagSource != model.TagSourceHuman || a.m.library.ClassProfile != model.ProfileAcademic {
		t.Fatalf("unexpected classification editor state: %+v", a.m.library)
	}
	a.saveBookClassification(book2, model.BookClassification{Profile: model.ProfileReference, Tags: []string{"历史"}})
	card1 := wave4bFindBookCard(a.m.library.Books, book1)
	card2 := wave4bFindBookCard(a.m.library.Books, book2)
	if card1 == nil || card2 == nil || len(card1.Tags) != 1 || card1.Tags[0] != "哲学/伦理" || card1.Profile != model.ProfileAcademic || len(card2.Tags) != 1 || card2.Tags[0] != "历史" {
		t.Fatalf("classification not reflected in cards: book1=%+v book2=%+v", card1, card2)
	}

	// AI suggestions must never overwrite human classification.
	if err := a.svc.ApplyAISuggestedTags(ctx, book1, []string{"虚构/小说"}, model.ProfileFiction); err != nil {
		t.Fatalf("ApplyAISuggestedTags: %v", err)
	}
	a.refreshAll()
	card1 = wave4bFindBookCard(a.m.library.Books, book1)
	if card1 == nil || len(card1.Tags) != 1 || card1.Tags[0] != "哲学/伦理" || card1.Profile != model.ProfileAcademic || card1.TagSource != model.TagSourceHuman {
		t.Fatalf("AI suggestion overwrote human classification: %+v", card1)
	}
	if len(card1.SuggestedTags) != 1 || card1.SuggestedTags[0] != "虚构/小说" || card1.SuggestedProfile != model.ProfileFiction {
		t.Fatalf("AI suggestions not preserved separately: %+v", card1)
	}
	a.selectLibraryBook(book1)
	if len(a.m.library.ClassTags) != 1 || a.m.library.ClassTags[0] != "哲学/伦理" || len(a.m.library.ClassSuggestedTags) != 1 || a.m.library.ClassSuggestedProfile != model.ProfileFiction {
		t.Fatalf("editor load applied suggestions automatically: %+v", a.m.library)
	}

	// Render layout checks + one-click focus by shelf/tag, narrow wiki/map/thread, clear focus.
	cfg := a.Config()
	cfg.Width, cfg.Height = 1080, 680
	d, err := app.NewDriver(cfg, &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()
	a.m.active = "library"
	a.m.library.ViewMode = "list"
	a.m.library.FilterOpen = true
	a.selectLibraryBook("")
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-focus-initial")

	clickHitLabel(t, d, "伦理学书架")
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-focus-shelf")
	if !a.m.library.FocusActive || a.m.library.FocusLabel != "伦理学书架" || len(a.m.library.FocusBookIDs) != 1 || a.m.library.FocusBookIDs[0] != book1 {
		t.Fatalf("shelf focus did not narrow to book1: %+v", a.m.library)
	}
	if len(a.m.thread.BookChoices) != 2 || a.m.thread.ScopeLabel != "伦理学书架" {
		t.Fatalf("thread choices/scope not narrowed: %+v label=%q", a.m.thread.BookChoices, a.m.thread.ScopeLabel)
	}
	if len(a.m.wiki.Items) != 1 || a.m.wiki.Items[0].Slug != "concepts/provenance" {
		t.Fatalf("wiki list not narrowed by focus: %+v", a.m.wiki.Items)
	}
	if len(a.m.mapState.AllNodes) != 1 || a.m.mapState.AllNodes[0].Slug != "concepts/provenance" {
		t.Fatalf("map nodes not narrowed by focus: %+v", a.m.mapState.AllNodes)
	}

	clickHitLabel(t, d, "历史")
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-focus-tag")
	if len(a.m.library.FocusBookIDs) != 1 || a.m.library.FocusBookIDs[0] != book2 || len(a.m.library.FocusScope.TagsAll) != 1 || a.m.library.FocusScope.TagsAll[0] != "历史" {
		t.Fatalf("tag focus did not narrow to book2: %+v", a.m.library)
	}
	if len(a.m.wiki.Items) != 1 || a.m.wiki.Items[0].Slug != "concepts/roman" {
		t.Fatalf("wiki list not narrowed by tag focus: %+v", a.m.wiki.Items)
	}
	if len(a.m.mapState.AllNodes) != 1 || a.m.mapState.AllNodes[0].Slug != "concepts/roman" {
		t.Fatalf("map nodes not narrowed by tag focus: %+v", a.m.mapState.AllNodes)
	}
	if len(a.m.thread.BookChoices) != 2 {
		t.Fatalf("thread choices not narrowed by tag focus: %+v", a.m.thread.BookChoices)
	}

	a.m.active = "thread"
	a.m.thread.OutOfScopeHints = []string{"范围外其他分类另有 1 本书提及相关内容。"}
	repaint(t, a, d)
	checkLayoutZero(t, d, "thread-out-of-scope-hint")
	if !hasSnapshotText(d, "范围外另有命中") {
		t.Fatalf("expected out-of-scope hint banner in thread view")
	}
	a.m.thread.OutOfScopeHints = nil

	a.m.active = "library"
	repaint(t, a, d)
	clickHitLabel(t, d, "全部藏书")
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-focus-cleared")
	if a.m.library.FocusActive || len(a.m.library.Books) != 2 || len(a.m.thread.BookChoices) != 3 {
		t.Fatalf("clear focus did not restore full views: lib=%+v choices=%d", a.m.library, len(a.m.thread.BookChoices))
	}
	wikiRestored := map[string]bool{}
	for _, it := range a.m.wiki.Items {
		wikiRestored[it.Slug] = true
	}
	if !wikiRestored["concepts/provenance"] || !wikiRestored["concepts/roman"] {
		t.Fatalf("clear focus did not restore wiki items: %+v", a.m.wiki.Items)
	}
	nodeRestored := map[string]bool{}
	for _, n := range a.m.mapState.AllNodes {
		nodeRestored[n.Slug] = true
	}
	if !nodeRestored["concepts/provenance"] || !nodeRestored["concepts/roman"] {
		t.Fatalf("clear focus did not restore map nodes: %+v", a.m.mapState.AllNodes)
	}

	// Explicit one-click adopt merges suggestions and persists as human.
	a.selectLibraryBook(book1)
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-class-editor")
	if !hasHitLabel(d, "一键采纳建议") {
		t.Fatalf("expected one-click adopt button in classification editor")
	}
	clickHitLabel(t, d, "一键采纳建议")
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-class-adopted")
	card1 = wave4bFindBookCard(a.m.library.Books, book1)
	if card1 == nil || card1.TagSource != model.TagSourceHuman || card1.Profile != model.ProfileFiction || !containsString(card1.Tags, "哲学/伦理") || !containsString(card1.Tags, "虚构/小说") {
		t.Fatalf("adopt suggest did not merge human classification: %+v", card1)
	}
}

func wave4bFindBookCard(books []views.BookCard, id string) *views.BookCard {
	for i := range books {
		if books[i].ID == id {
			b := books[i]
			return &b
		}
	}
	return nil
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func TestWave4BPluginsSettings(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	pluginsPath := os.Getenv("ARDEA_PLUGINS_CONFIG")
	if pluginsPath == "" || !strings.HasPrefix(pluginsPath, os.Getenv("HOME")) {
		t.Fatalf("test plugin config not isolated: %q (home=%q)", pluginsPath, os.Getenv("HOME"))
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if err := library.SaveMachinePlugins(pluginsPath, library.MachinePluginsConfig{
		Parsers: map[string]library.MachineParserEntry{
			"mock-ocr": {
				Command:      exe,
				Args:         []string{"-test.run=^$"},
				Extensions:   []string{".pdf"},
				Capabilities: []string{"ocr"},
				AllowAuto:    true,
				TimeoutSec:   5,
			},
		},
	}); err != nil {
		t.Fatalf("SaveMachinePlugins: %v", err)
	}

	// Legacy [plugins.*] entries in ardea.toml must trigger an explicit safety warning.
	cfgPath := filepath.Join(libDir, "ardea.toml")
	f, err := os.OpenFile(cfgPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("open ardea.toml: %v", err)
	}
	_, _ = f.WriteString("\n[plugins.legacy]\ncommand = \"echo\"\n")
	_ = f.Close()
	if err := a.svc.ReloadConfig(); err != nil {
		t.Fatalf("ReloadConfig: %v", err)
	}
	a.refreshAll()

	if len(a.m.settings.Plugins) != 1 || a.m.settings.Plugins[0].ID != "mock-ocr" || !a.m.settings.Plugins[0].AllowAuto || a.m.settings.Plugins[0].TimeoutSec != 5 {
		t.Fatalf("plugins not loaded from temp config: %+v", a.m.settings.Plugins)
	}
	if len(a.m.settings.PluginWarnings) == 0 || !strings.Contains(a.m.settings.PluginWarnings[0], "legacy") {
		t.Fatalf("missing legacy plugin warning: %+v", a.m.settings.PluginWarnings)
	}

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()
	a.m.active = "settings"
	a.m.settings.Category = "plugins"
	a.m.settings.ParserOCRFallback = "auto"
	a.m.settings.ParserOCRParser = "mock-ocr"
	a.m.settings.ParserByExt = ".pdf=mock-ocr, docx=mock-ocr"
	a.m.settings.ParserByProfile = "academic=mock-ocr"
	repaint(t, a, d)
	checkLayoutZero(t, d, "settings-plugins-loaded")
	if !hasSnapshotText(d, "mock-ocr") || !hasSnapshotText(d, "文档解析与识别") {
		t.Fatalf("plugins settings page missing plugin card")
	}
	if hasSnapshotText(d, "安全提示") || hasSnapshotText(d, "allow_auto") || hasSnapshotText(d, "plugins.toml") {
		t.Fatalf("pure-user plugins view leaked developer terminology")
	}
	scrollToHitLabel(t, a, d, "开发者与高级接入")
	repaint(t, a, d)
	checkLayoutZero(t, d, "settings-plugins-dev-drawer")
	if !hasSnapshotText(d, "安全提示") || !hasSnapshotText(d, "mock-ocr") || !hasSnapshotText(d, "allow_auto") {
		t.Fatalf("developer drawer missing warning/plugin metadata")
	}

	scrollToHitLabel(t, a, d, "保存解析器策略")
	repaint(t, a, d)
	checkLayoutZero(t, d, "settings-plugins-saved")
	reopened, err := library.Open(libDir)
	if err != nil {
		t.Fatalf("library.Open: %v", err)
	}
	p := reopened.Config.Parsers
	if p.OCRFallback != "auto" || p.OCRParser != "mock-ocr" || p.ByExt[".pdf"] != "mock-ocr" || p.ByExt[".docx"] != "mock-ocr" || p.ByProfile["academic"] != "mock-ocr" {
		t.Fatalf("parser policy not saved to ardea.toml: %+v", p)
	}
	if _, ok := reopened.Config.Plugins["legacy"]; !ok {
		t.Fatalf("legacy plugin entry should be preserved for warning/migration")
	}
	if !strings.Contains(a.m.settings.PluginStatusMsg, "已保存解析器策略") || len(a.m.settings.Plugins) != 1 || a.m.settings.Plugins[0].OCRFallback != "auto" || !a.m.settings.Plugins[0].OCRTarget {
		t.Fatalf("plugins state not refreshed after save: msg=%q plugins=%+v", a.m.settings.PluginStatusMsg, a.m.settings.Plugins)
	}

	scrollToHitLabel(t, a, d, "静态检查")
	repaint(t, a, d)
	checkLayoutZero(t, d, "settings-plugins-doctor-static")
	if !a.m.settings.PluginDoctorRan || a.m.settings.PluginDoctorReal || len(a.m.settings.PluginDoctor) != 1 || !a.m.settings.PluginDoctor[0].OK || a.m.settings.PluginDoctor[0].Executable == "" {
		t.Fatalf("unexpected static doctor result: %+v", a.m.settings.PluginDoctor)
	}

	scrollToHitLabel(t, a, d, "真实样本自检")
	repaint(t, a, d)
	checkLayoutZero(t, d, "settings-plugins-doctor-real")
	if !a.m.settings.PluginDoctorRan || !a.m.settings.PluginDoctorReal || len(a.m.settings.PluginDoctor) != 1 || !a.m.settings.PluginDoctor[0].Ran || a.m.settings.PluginDoctor[0].OK || len(a.m.settings.PluginDoctor[0].Errors) == 0 {
		t.Fatalf("unexpected real-sample doctor result: %+v", a.m.settings.PluginDoctor)
	}
	if !strings.Contains(a.m.settings.PluginStatusMsg, "真实样本自检完成") {
		t.Fatalf("missing real doctor status: %q", a.m.settings.PluginStatusMsg)
	}
}

func TestWave4BReaderAnnotationsAndPDFPreview(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	ctx := context.Background()
	bookID := a.m.library.Books[0].ID

	// Passage metadata preserves BlockID and Locations through continuation merges.
	_, metas := normalizeReaderPassagesWithMeta([]model.Block{
		{BlockID: "b1", RawText: "第一句", Locations: []model.BlockLocation{{PageIndex: 2}}},
		{BlockID: "b2", RawText: "，续句", Locations: []model.BlockLocation{{PageIndex: 2}}},
	})
	if len(metas) != 1 || metas[0].BlockID != "b1" || len(metas[0].Blocks) != 2 || len(metas[0].Locations) != 1 || metas[0].Locations[0].PageIndex != 2 {
		t.Fatalf("passage metadata lost block/location mapping: %+v", metas)
	}

	a.loadReaderBook(bookID, "", "")
	if len(a.m.reader.Passages) == 0 || len(a.m.reader.PassageBlocks) != len(a.m.reader.Passages) {
		t.Fatalf("reader passages/blocks mismatch: passages=%d metas=%d", len(a.m.reader.Passages), len(a.m.reader.PassageBlocks))
	}
	if a.m.reader.PassageBlocks[0].BlockID == "" || len(a.m.reader.PassageBlocks[0].Blocks) == 0 || a.m.reader.RevisionID == "" {
		t.Fatalf("reader metadata missing block/revision: %+v rev=%q", a.m.reader.PassageBlocks[0], a.m.reader.RevisionID)
	}

	// Selecting a passage and saving creates an anchor-scoped annotation with Original snapshot.
	a.selectPassageForQuote(0)
	quote := a.m.reader.SelectionQuote
	if quote == "" || !a.m.inspector.Open || a.m.inspector.Tab != "annotations" {
		t.Fatalf("passage selection did not prepare quote/inspector: quote=%q inspector=%+v", quote, a.m.inspector)
	}
	before := len(a.m.workspace.Annotations)
	a.addAnnotation("精确锚定批注")
	if len(a.m.workspace.Annotations) != before+1 {
		t.Fatalf("annotation not added: %d -> %d status=%q", before, len(a.m.workspace.Annotations), a.m.status)
	}
	ann := a.m.workspace.Annotations[len(a.m.workspace.Annotations)-1]
	if ann.Scope != "anchor" || ann.Anchor == nil || ann.Anchor.Status != model.AnchorActive || ann.Anchor.BlockID == "" || ann.Anchor.Exact != quote || ann.Original == nil || ann.Original.Quote != quote || ann.Original.RevisionID != a.m.reader.RevisionID {
		t.Fatalf("expected exact anchor annotation with snapshot, got %+v original=%+v", ann, ann.Original)
	}
	if len(a.m.inspector.Annotations) == 0 {
		t.Fatalf("inspector annotations not synced")
	}

	// Unlocatable quote falls back to section/book scope without fabricating an anchor.
	a.selectPassageForQuote(0)
	a.m.reader.SelectionQuote = "这段引文根本不存在于当前原典段落中。"
	a.addAnnotation("回退级批注")
	fallback := a.m.workspace.Annotations[len(a.m.workspace.Annotations)-1]
	if fallback.Anchor != nil || fallback.Scope == "anchor" || fallback.Scope != "section" || fallback.Original == nil || fallback.Original.Quote != "这段引文根本不存在于当前原典段落中。" {
		t.Fatalf("expected section fallback annotation without anchor, got %+v", fallback)
	}
	loaded, err := views.LoadWorkspaceData(libDir)
	if err != nil {
		t.Fatalf("LoadWorkspaceData: %v", err)
	}
	foundAnchorAnn := false
	for _, an := range loaded.Annotations {
		if an.ID == ann.ID && an.Scope == "anchor" && an.Anchor != nil && an.Original != nil {
			foundAnchorAnn = true
		}
	}
	if !foundAnchorAnn {
		t.Fatalf("anchor annotation not persisted with original snapshot")
	}

	// Real PDF book: reader exposes original-page preview and renders async PNG safely.
	pdfPath := filepath.Join(t.TempDir(), "evidence.pdf")
	if err := os.WriteFile(pdfPath, parser.DoctorPDF(false), 0o600); err != nil {
		t.Fatalf("write pdf: %v", err)
	}
	addPDF, err := a.svc.AddBook(ctx, pdfPath, service.AddOptions{})
	if err != nil {
		t.Fatalf("AddBook pdf: %v", err)
	}
	a.refreshAll()
	a.loadReaderBook(addPDF.BookID, "", "")
	if !a.m.reader.BookIsPDF {
		t.Fatalf("PDF reader not marked BookIsPDF")
	}
	target := -1
	for i, meta := range a.m.reader.PassageBlocks {
		if firstPageIndex(meta.Locations) > 0 && meta.BlockID != "" {
			target = i
			break
		}
	}
	if target < 0 {
		t.Fatalf("PDF reader passages missing page locations/block ids: %+v", a.m.reader.PassageBlocks)
	}
	a.selectPassageForQuote(target)
	if !a.m.reader.PDFCanPreview || a.m.reader.PDFPageIndex <= 0 {
		t.Fatalf("PDF preview target not prepared: %+v", a.m.reader)
	}

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()
	a.m.active = "reader"
	a.m.reader.SelectedPassage = target
	a.m.inspector.Open = false
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-pdf-target")
	clickHitLabel(t, d, "阅读工具")
	repaint(t, a, d)
	if !hasHitLabel(d, "查看原页对照") {
		t.Fatalf("expected 查看原页对照 button for PDF passage with locations")
	}
	a.m.reader.ToolsOpen = false

	a.renderReaderPageAsync(a.m.reader.PDFPageIndex)
	a.bgWG.Wait()
	a.onWake()
	pv := a.m.reader.PagePreview
	if !pv.Ready || pv.Error != "" || !views.BitmapValid(pv.Bitmap) || pv.Width <= 0 || pv.Height <= 0 || len(pv.PNG) == 0 {
		t.Fatalf("PDF page preview not rendered: %+v", pv)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-pdf-preview")
	if !hasSnapshotText(d, "原页对照") {
		t.Fatalf("expected PDF preview panel text")
	}

	// Ready-but-empty bitmap must never crash v.Image.
	a.m.reader.PagePreview = views.PagePreviewState{BookID: a.m.reader.BookID, PageIndex: 1, Ready: true}
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-pdf-empty-bitmap")
	if !hasSnapshotText(d, "无法安全显示") {
		t.Fatalf("expected safe empty-bitmap error text")
	}

	// Decode helper validates PNG and rejects empty input; bitmap validity guards size.
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 1))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	bmp, err := views.DecodePNGToBitmap(buf.Bytes())
	if err != nil || !views.BitmapValid(bmp) || bmp.Width != 2 || bmp.Height != 1 {
		t.Fatalf("DecodePNGToBitmap failed: bmp=%+v err=%v", bmp, err)
	}
	if _, err := views.DecodePNGToBitmap(nil); err == nil {
		t.Fatalf("expected error decoding empty PNG")
	}
	if views.BitmapValid(gfx.Bitmap{}) {
		t.Fatalf("empty bitmap must be invalid")
	}

	// Inspector annotation migration status labels and source_removed notices.
	a.m.active = "reader"
	a.m.inspector.Open = true
	a.m.inspector.Tab = "annotations"
	a.m.inspector.Annotations = []views.Annotation{
		{ID: "ann-nr", BookID: bookID, Scope: "anchor", Quote: "待复核引文", Note: "待复核批注", CreatedAt: "2026-12-19", Anchor: &model.Anchor{Status: model.AnchorNeedsReview, Exact: "待复核引文"}},
		{ID: "ann-or", BookID: bookID, Scope: "anchor", Quote: "已孤立引文", Note: "已孤立批注", CreatedAt: "2026-12-19", Anchor: &model.Anchor{Status: model.AnchorOrphaned, Exact: "已孤立引文"}},
		{ID: "ann-sr", BookID: bookID, Scope: "book", Quote: "来源移除引文", Note: "来源移除批注", CreatedAt: "2026-12-19", SourceRemoved: true},
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "inspector-annotations-status")
	for _, want := range []string{"待复核", "原段落未匹配", "原书已移除", "批注快照仍保留"} {
		if !hasSnapshotText(d, want) {
			t.Fatalf("inspector annotations missing status text %q", want)
		}
	}

	a.m.active = "wiki"
	a.m.inspector.AnchorID = "anc-demo-1"
	a.m.inspector.Tab = "source"
	a.m.inspector.Status = "needs_review"
	repaint(t, a, d)
	if !hasSnapshotText(d, "待复核") {
		t.Fatalf("source inspector missing needs_review status")
	}
	a.m.inspector.Status = "orphaned"
	repaint(t, a, d)
	if !hasSnapshotText(d, "原段落未匹配") || !hasSnapshotText(d, "请复核或重新定位") {
		t.Fatalf("source inspector missing orphaned notice")
	}
	a.m.inspector.Status = "source_removed"
	repaint(t, a, d)
	checkLayoutZero(t, d, "inspector-source-removed")
	if !hasSnapshotText(d, "原书已移除") || !hasSnapshotText(d, "仅保留引文快照") {
		t.Fatalf("source inspector missing source_removed notice")
	}
}

func TestFirstLookOutputsExportFeedback(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	a.activateTab("outputs")
	a.m.outputs.SelectedID = "out-ppt"
	var pptDoc views.OutputDoc
	for _, doc := range a.m.outputs.Items {
		if doc.ID == "out-ppt" {
			pptDoc = doc
			break
		}
	}
	// Include a missing anchor so export feedback surfaces citation caution too.
	pptDoc.Cites = append(pptDoc.Cites, "anc-missing-99")
	a.m.outputs.Items[0] = pptDoc

	a.exportOutputPPTX(pptDoc)
	wantPPTX := filepath.Join(libDir, "export", "outputs", "out-ppt.pptx")
	if !strings.Contains(a.m.status, wantPPTX) {
		t.Fatalf("expected status to include %q, got %q", wantPPTX, a.m.status)
	}
	if a.m.outputs.ExportFeedback == nil || !a.m.outputs.ExportFeedback.OK || a.m.outputs.ExportFeedback.Path != wantPPTX {
		t.Fatalf("unexpected PPTX ExportFeedback: %+v", a.m.outputs.ExportFeedback)
	}
	if !strings.Contains(a.m.outputs.ExportFeedback.Warning, "待复核或失效引文") {
		t.Fatalf("expected citation warning in ExportFeedback, got %+v", a.m.outputs.ExportFeedback)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "outputs-export-feedback-pptx")
	if !hasSnapshotText(d, "已导出 .pptx") || !hasSnapshotText(d, "out-ppt.pptx") {
		t.Fatalf("expected inline PPTX export banner in outputs view")
	}

	a.exportOutputMarp(pptDoc)
	wantMarp := filepath.Join(libDir, "export", "outputs", "out-ppt.md")
	if !strings.Contains(a.m.status, wantMarp) {
		t.Fatalf("expected status to include %q, got %q", wantMarp, a.m.status)
	}
	if a.m.outputs.ExportFeedback == nil || !a.m.outputs.ExportFeedback.OK || a.m.outputs.ExportFeedback.Path != wantMarp {
		t.Fatalf("unexpected Marp ExportFeedback: %+v", a.m.outputs.ExportFeedback)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "outputs-export-feedback-marp")
	if !hasSnapshotText(d, "已导出 幻灯片原稿 (.md)") || !hasSnapshotText(d, "out-ppt.md") {
		t.Fatalf("expected inline Marp export banner in outputs view")
	}
}

func TestFirstLookReaderPassageSelectionAndPreviewControls(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	ctx := context.Background()

	// Add a multi-paragraph book so passage switching is meaningful.
	book2Path := filepath.Join(t.TempDir(), "multi.md")
	book2Body := "# 第一章 导言\n\n第一段讨论知识归档的第一原则。\n\n第二段讨论引文回填与人工复核。\n"
	if err := os.WriteFile(book2Path, []byte(book2Body), 0o644); err != nil {
		t.Fatal(err)
	}
	addRes, err := a.svc.AddBook(ctx, book2Path, service.AddOptions{})
	if err != nil {
		t.Fatalf("AddBook: %v", err)
	}
	a.refreshAll()
	a.loadReaderBook(addRes.BookID, "", "")
	if len(a.m.reader.Passages) < 2 {
		t.Fatalf("expected >= 2 passages, got %d", len(a.m.reader.Passages))
	}
	if a.m.reader.SelectedPassage != -1 {
		t.Fatalf("expected calm normal open with no pre-selected passage, got %d", a.m.reader.SelectedPassage)
	}
	a.selectPassage(0, "")
	if a.m.reader.SelectionQuote == "" || a.m.inspector.SelectedPassageNum != 1 {
		t.Fatalf("expected selected passage synced: quote=%q num=%d", a.m.reader.SelectionQuote, a.m.inspector.SelectedPassageNum)
	}

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	a.activateTab("reader")
	a.selectPassage(0, "")
	if a.m.reader.SelectionQuote == "" || a.m.inspector.SelectedPassageNum != 1 {
		t.Fatalf("expected selected passage synced: quote=%q num=%d", a.m.reader.SelectionQuote, a.m.inspector.SelectedPassageNum)
	}
	a.m.inspector.Open = true
	a.m.inspector.Tab = "annotations"
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-clean-label")
	if hasSnapshotText(d, "rev_") {
		t.Fatalf("reader must not expose raw internal rev_ BlockID")
	}
	if !hasSnapshotText(d, "已选为批注段落 · 第 1 段") {
		t.Fatalf("expected clean passage label 第 1 段 (selected=%d)", a.m.reader.SelectedPassage)
	}

	// Switch selection to passage 2 via OnSelectPassage semantics.
	wantQuote := strings.TrimSpace(a.m.reader.Passages[1])
	a.selectPassage(1, "")
	repaint(t, a, d)
	if a.m.reader.SelectedPassage != 1 || a.m.inspector.SelectedQuote != wantQuote || a.m.inspector.SelectedPassageNum != 2 {
		t.Fatalf("passage 2 not selected: idx=%d quote=%q want=%q num=%d", a.m.reader.SelectedPassage, a.m.inspector.SelectedQuote, wantQuote, a.m.inspector.SelectedPassageNum)
	}
	if !hasSnapshotText(d, "锚定目标 · 第 2 段") {
		t.Fatalf("expected inspector target banner for 第 2 段")
	}

	a.addAnnotation("第二段读后感")
	repaint(t, a, d)
	if !hasSnapshotText(d, "第二段读后感") || !hasSnapshotText(d, wantQuote) {
		t.Fatalf("expected saved annotation and its quote excerpt rendered on card")
	}

	// PDF preview zoom toggle (1.0 -> 1.5 -> 2.0 -> 1.0) and collapse at 1340x860 & 1080x680.
	pdfPath := filepath.Join(t.TempDir(), "preview.pdf")
	if err := os.WriteFile(pdfPath, parser.DoctorPDF(false), 0o600); err != nil {
		t.Fatal(err)
	}
	addPDF, err := a.svc.AddBook(ctx, pdfPath, service.AddOptions{})
	if err != nil {
		t.Fatalf("AddBook pdf: %v", err)
	}
	a.refreshAll()
	a.loadReaderBook(addPDF.BookID, "", "")
	a.m.inspector.Open = false
	a.renderReaderPageAsync(1)
	a.bgWG.Wait()
	a.onWake()
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-preview-100")

	clickHitLabel(t, d, "放大 150%")
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-preview-150")
	if a.m.reader.PagePreview.Zoom != 1.5 {
		t.Fatalf("expected zoom 1.5, got %v", a.m.reader.PagePreview.Zoom)
	}

	clickHitLabel(t, d, "放大 200%")
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-preview-200")
	if a.m.reader.PagePreview.Zoom != 2.0 {
		t.Fatalf("expected zoom 2.0, got %v", a.m.reader.PagePreview.Zoom)
	}

	// Verify 1080x680 minimum window size also has zero layout issues when zoomed.
	minCfg := a.Config()
	minCfg.Width, minCfg.Height = 1080, 680
	dMin, err := app.NewDriver(minCfg, &gfx.Canvas{})
	if err != nil {
		t.Fatalf("NewDriver min: %v", err)
	}
	defer dMin.Close()
	repaint(t, a, dMin)
	checkLayoutZero(t, dMin, "reader-preview-200-min")

	clickHitLabel(t, d, "收起")
	repaint(t, a, d)
	if a.m.reader.PagePreview.Ready {
		t.Fatalf("expected 收起 to clear PagePreview")
	}
}

func TestFirstLookFocusScopeCountAndLibraryCards(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	ctx := context.Background()

	book2Path := filepath.Join(t.TempDir(), "second.md")
	if err := os.WriteFile(book2Path, []byte("# 伦理学\n\n德性与城邦秩序。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	add2, err := a.svc.AddBook(ctx, book2Path, service.AddOptions{})
	if err != nil {
		t.Fatalf("AddBook: %v", err)
	}
	a.refreshAll()
	if len(a.m.library.Books) != 2 {
		t.Fatalf("expected 2 books, got %d", len(a.m.library.Books))
	}

	// Seed AI suggested_tags on the focused book and verify badge visibility.
	for i := range a.m.library.Books {
		if a.m.library.Books[i].ID == add2.BookID {
			a.m.library.Books[i].SuggestedTags = []string{"伦理学"}
		}
	}
	a.setFocusScope(model.Scope{BookIDs: []string{add2.BookID}}, "伦理学书架")

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	a.activateTab("library")
	a.m.library.ViewMode = "shelf"
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-focus-shelf")
	if !hasSnapshotText(d, "1/2") || !hasSnapshotText(d, "1 / 2 本") {
		t.Fatalf("expected focus scope book count 1/2 in sidebar/status/header")
	}
	if !hasSnapshotText(d, "有建议标签") {
		t.Fatalf("expected 有建议标签 badge on shelf card")
	}

	// Clicking 编辑 button on shelf card must open classification/edit modal without opening Reader.
	clickHitLabel(t, d, "编辑")
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-class-editor-open")
	if a.m.active != "library" || a.m.library.ClassBookID == "" {
		t.Fatalf("clicking 编辑 should stay in library and open editor, got active=%q classBook=%q", a.m.active, a.m.library.ClassBookID)
	}

	// List mode also shows suggested_tags badge cleanly.
	a.m.library.ViewMode = "list"
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-focus-list")
	if !hasSnapshotText(d, "有建议标签") {
		t.Fatalf("expected 有建议标签 badge in list mode")
	}

	// Clicking cover in shelf mode opens Reader.
	a.m.library.ViewMode = "shelf"
	a.m.library.ClassBookID = ""
	repaint(t, a, d)
	targetTitle := a.m.library.Books[0].Title
	for _, b := range a.m.library.Books {
		if b.ID == add2.BookID {
			targetTitle = b.Title
			break
		}
	}
	clickHitLabel(t, d, targetTitle)
	repaint(t, a, d)
	if a.m.active != "reader" || a.m.reader.BookID != add2.BookID {
		t.Fatalf("clicking cover should open reader for %s, got active=%q book=%q", add2.BookID, a.m.active, a.m.reader.BookID)
	}
}

func TestFirstLookSettingsPluginsInAppManagement(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	pluginsPath := os.Getenv("ARDEA_PLUGINS_CONFIG")
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// On models tab, global 保存配置 button IS shown; on plugins tab, it is NOT shown.
	a.activateTab("settings")
	a.m.settings.Category = "models"
	repaint(t, a, d)
	if !hasHitLabel(d, "保存配置") {
		t.Fatalf("expected 保存配置 button on models tab")
	}
	a.m.settings.Category = "plugins"
	repaint(t, a, d)
	checkLayoutZero(t, d, "settings-plugins-empty")
	if hasHitLabel(d, "保存配置") {
		t.Fatalf("plugins tab must not show redundant global 保存配置 button")
	}
	if !hasHitLabel(d, "安装插件包…") {
		t.Fatalf("expected 安装插件包… button on plugins tab")
	}
	if hasHitLabel(d, "保存解析器策略") {
		t.Fatalf("developer controls should stay collapsed by default")
	}
	scrollToHitLabel(t, a, d, "开发者与高级接入")
	repaint(t, a, d)
	checkLayoutZero(t, d, "settings-plugins-dev-drawer")
	scrollToVisibleHit(t, a, d, "保存解析器策略")

	// Open add-plugin form and verify layout.
	scrollToHitLabel(t, a, d, "+ 登记外部解析器")
	repaint(t, a, d)
	checkLayoutZero(t, d, "settings-plugins-add-form")
	if !a.m.settings.ShowAddPluginForm {
		t.Fatalf("expected add plugin form open")
	}
	scrollToVisibleHit(t, a, d, "保存并登记")

	// Register plugin in-app -> writes plugins.toml, reloads service registry, keeps ardea.toml clean.
	a.registerMachinePlugin(views.PluginRegisterInput{
		ID:           "mineru",
		Command:      "/usr/bin/python3",
		Args:         []string{"/tmp/mock_mineru.py"},
		Extensions:   []string{".pdf"},
		Capabilities: []string{"ocr", "layout"},
		EnvPass:      []string{"HF_HOME"},
		AllowAuto:    false,
		TimeoutSec:   1800,
	})
	if a.m.settings.ShowAddPluginForm || len(a.m.settings.Plugins) != 1 || a.m.settings.Plugins[0].ID != "mineru" {
		t.Fatalf("plugin not registered in UI state: form=%v plugins=%+v status=%q", a.m.settings.ShowAddPluginForm, a.m.settings.Plugins, a.m.settings.PluginStatusMsg)
	}
	if _, err := a.svc.Parsers.Resolve(".pdf", "mineru"); err != nil {
		t.Fatalf("reloaded service registry missing mineru: %v", err)
	}
	ardeaToml, err := os.ReadFile(filepath.Join(libDir, "ardea.toml"))
	if err != nil || strings.Contains(string(ardeaToml), "/tmp/mock_mineru.py") {
		t.Fatalf("library ardea.toml must never store machine executable paths: err=%v", err)
	}

	repaint(t, a, d)
	checkLayoutZero(t, d, "settings-plugins-registered")

	// Toggle allow_auto via UI action and verify plugins.toml persistence.
	scrollToHitLabel(t, a, d, "允许自动触发")
	repaint(t, a, d)
	cfg, err := library.LoadMachinePlugins(pluginsPath)
	if err != nil || !cfg.Parsers["mineru"].AllowAuto {
		t.Fatalf("expected allow_auto=true persisted, err=%v cfg=%+v", err, cfg)
	}

	// Remove plugin via UI button and verify removal.
	scrollToHitLabel(t, a, d, "移除")
	repaint(t, a, d)
	cfg, err = library.LoadMachinePlugins(pluginsPath)
	if err != nil || len(cfg.Parsers) != 0 || len(a.m.settings.Plugins) != 0 {
		t.Fatalf("expected mineru removed, err=%v cfg=%+v ui=%+v", err, cfg, a.m.settings.Plugins)
	}
}

const phase4OCRPluginScript = `#!/usr/bin/env python3
import json
import sys

request = None
for i, arg in enumerate(sys.argv):
    if arg == "--request" and i + 1 < len(sys.argv):
        with open(sys.argv[i + 1], encoding="utf-8") as f:
            request = json.load(f)
if request is None:
    raise SystemExit("missing --request")
blocks = [
    {"kind": "heading", "raw_text": "OCR Chapter", "heading_level": 1},
    {"kind": "paragraph", "locations": [{"page_index": 1}], "raw_text": "SCAN TEST restored text from a scanned page with enough surrounding words to verify the candidate quality."},
    {"kind": "paragraph", "locations": [{"page_index": 1}], "raw_text": "A further paragraph of freshly recovered OCR prose that lengthens the candidate beyond the original digital baseline."},
]
with open(request["output_path"], "w", encoding="utf-8") as f:
    json.dump({"protocol_version": 1, "diagnostics": {"page_count": 1}, "blocks": blocks}, f)
`

var (
	phase4PluginOnce sync.Once
	phase4PluginName string
	phase4PluginBody []byte
	phase4PluginErr  error
)

func phase4PluginEntry(t *testing.T) (string, []byte) {
	t.Helper()
	if runtime.GOOS != "windows" {
		return "bin/parser", []byte(phase4OCRPluginScript)
	}
	phase4PluginOnce.Do(func() {
		dir, err := os.MkdirTemp("", "ardea-phase4-plugin-*")
		if err != nil {
			phase4PluginErr = err
			return
		}
		defer os.RemoveAll(dir)
		srcPath := filepath.Join(dir, "main.go")
		exePath := filepath.Join(dir, "parser.exe")
		const src = `package main

import (
	"encoding/json"
	"os"
)

func main() {
	var reqPath string
	for i, arg := range os.Args {
		if arg == "--request" && i+1 < len(os.Args) {
			reqPath = os.Args[i+1]
			break
		}
	}
	if reqPath == "" {
		os.Stderr.WriteString("missing --request\n")
		os.Exit(1)
	}
	raw, err := os.ReadFile(reqPath)
	if err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	var req struct {
		OutputPath string ` + "`json:\"output_path\"`" + `
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	out := map[string]any{
		"protocol_version": 1,
		"diagnostics":      map[string]any{"page_count": 1},
		"blocks": []map[string]any{
			{"kind": "heading", "raw_text": "OCR Chapter", "heading_level": 1},
			{"kind": "paragraph", "locations": []map[string]any{{"page_index": 1}}, "raw_text": "SCAN TEST restored text from a scanned page with enough surrounding words to verify the candidate quality."},
			{"kind": "paragraph", "locations": []map[string]any{{"page_index": 1}}, "raw_text": "A further paragraph of freshly recovered OCR prose that lengthens the candidate beyond the original digital baseline."},
		},
	}
	data, err := json.Marshal(out)
	if err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	if err := os.WriteFile(req.OutputPath, data, 0o644); err != nil {
		os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
}
`
		if err := os.WriteFile(srcPath, []byte(src), 0o600); err != nil {
			phase4PluginErr = err
			return
		}
		cmd := exec.Command("go", "build", "-o", exePath, srcPath)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			phase4PluginErr = fmt.Errorf("build phase4 test plugin: %w: %s", err, out)
			return
		}
		body, err := os.ReadFile(exePath)
		if err != nil {
			phase4PluginErr = err
			return
		}
		phase4PluginName = "bin/parser.exe"
		phase4PluginBody = body
	})
	if phase4PluginErr != nil {
		t.Fatal(phase4PluginErr)
	}
	return phase4PluginName, phase4PluginBody
}

func writePhase4PluginPackage(t *testing.T, dir, id, name, version string) string {
	t.Helper()
	entry, body := phase4PluginEntry(t)
	pkgPath := filepath.Join(dir, id+"-"+version+".ardea-plugin")
	f, err := os.Create(pkgPath)
	if err != nil {
		t.Fatalf("create plugin package: %v", err)
	}
	zw := zip.NewWriter(f)
	manifest := fmt.Sprintf(`manifest_version=1
protocol_version=1
id=%q
name=%q
version=%q
description="识别扫描版 PDF 与 Word 文档中的文字"
author="Ardea Test"
role="parser"
extensions=[".pdf", ".docx"]
capabilities=["ocr", "text"]
processing="local"
timeout_sec=30
[targets.%s-%s]
entry=%q
`, id, name, version, runtime.GOOS, runtime.GOARCH, entry)
	add := func(path string, body []byte, mode os.FileMode) {
		t.Helper()
		h := &zip.FileHeader{Name: path, Method: zip.Deflate}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatalf("zip entry %s: %v", path, err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatalf("write zip entry %s: %v", path, err)
		}
	}
	add("plugin.toml", []byte(manifest), 0o644)
	add(entry, body, 0o755)
	if err := zw.Close(); err != nil {
		t.Fatalf("close plugin zip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close plugin file: %v", err)
	}
	return pkgPath
}

// phase4AnnotatedScanPDF embeds a tiny image plus invisible partial text so an
// imported PDF has a real low-text section and a recoverable quote.
func phase4AnnotatedScanPDF(t *testing.T) []byte {
	t.Helper()
	_, image, ok := bytes.Cut(parser.DoctorPDF(true), []byte("5 0 obj\n"))
	if !ok {
		t.Fatal("missing scan object")
	}
	image, _, _ = bytes.Cut(image, []byte("\nendobj"))
	content := "q 432 0 0 42 72 400 cm /Scan Do Q BT /F1 24 Tf 3 Tr 72 400 Td (SCAN) Tj ET"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /XObject << /Scan 5 0 R >> /Font << /F1 6 0 R >> >> /Contents 4 0 R >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content), string(image),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var pdf, xref bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	for i, obj := range objects {
		fmt.Fprintf(&xref, "%010d 00000 n \n", pdf.Len())
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	fmt.Fprintf(&pdf, "xref\n0 7\n0000000000 65535 f \n%strailer\n<< /Size 7 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref.String(), pdf.Len())
	return pdf.Bytes()
}

func snapshotAllText(d *app.Driver) string {
	var b strings.Builder
	for _, txt := range d.Snapshot().Texts {
		b.WriteString(txt.Value)
		b.WriteByte('\n')
	}
	return b.String()
}

func waitPhase4Background(t testing.TB, a *App, d *app.Driver) {
	t.Helper()
	a.bgWG.Wait()
	a.onWake()
	repaint(t, a, d)
}

func scanForbiddenTerms(t *testing.T, a *App, d *app.Driver, forbidden []string) {
	t.Helper()
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	for step := 0; step < 16; step++ {
		repaint(t, a, d)
		text := snapshotAllText(d)
		for _, term := range forbidden {
			if strings.Contains(text, term) {
				t.Fatalf("default plugins view leaked forbidden term %q (step %d)", term, step)
			}
		}
		if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: 240}); err != nil {
			t.Fatalf("scroll scan: %v", err)
		}
	}
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	repaint(t, a, d)
}

func TestPhase4PureUserPluginCenterAndOCRContinuation(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	_ = libDir
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// 1. Default pure-user view: no developer jargon until the drawer expands.
	a.activateTab("settings")
	a.m.settings.Category = "plugins"
	repaint(t, a, d)
	if !hasSnapshotText(d, "文档解析与识别") || !hasHitLabel(d, "安装插件包…") {
		t.Fatalf("plugins center missing title or install button")
	}
	if a.m.settings.ShowDevPlugins {
		t.Fatal("developer drawer must be collapsed by default")
	}
	forbidden := []string{"file-batch", "--request", "env_pass", "plugins.toml", "by_profile", "allow_auto"}
	scanForbiddenTerms(t, a, d, forbidden)

	scrollToHitLabel(t, a, d, "开发者与高级接入")
	repaint(t, a, d)
	if !a.m.settings.ShowDevPlugins {
		t.Fatal("developer drawer did not expand")
	}
	var devText strings.Builder
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	for step := 0; step < 16; step++ {
		repaint(t, a, d)
		devText.WriteString(snapshotAllText(d))
		if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: 240}); err != nil {
			t.Fatalf("scroll dev drawer: %v", err)
		}
	}
	for _, term := range []string{"file-batch", "--request", "env_pass", "plugins.toml", "by_profile", "allow_auto"} {
		if !strings.Contains(devText.String(), term) {
			t.Fatalf("expanded developer drawer missing %q", term)
		}
	}
	// Collapse the drawer again to restore the pure-user center.
	scrollToHitLabel(t, a, d, "开发者与高级接入")
	repaint(t, a, d)
	if a.m.settings.ShowDevPlugins {
		t.Fatal("developer drawer did not collapse")
	}

	// Import a low-text scan while no OCR plugin exists: guide jumps to settings.
	ctx := context.Background()
	pdfPath := filepath.Join(t.TempDir(), "scan.pdf")
	if err := os.WriteFile(pdfPath, phase4AnnotatedScanPDF(t), 0o600); err != nil {
		t.Fatalf("write scan pdf: %v", err)
	}
	addRes, err := a.svc.AddBook(ctx, pdfPath, service.AddOptions{Parser: "pdfium"})
	if err != nil {
		t.Fatalf("AddBook scan pdf: %v", err)
	}
	scanBookID := addRes.BookID
	baseRevID := addRes.RevisionID
	rawDoc, err := os.ReadFile(a.svc.Lib.DocIRPath(scanBookID, baseRevID))
	if err != nil {
		t.Fatalf("read scan doc IR: %v", err)
	}
	var baseDoc model.CanonicalDocument
	if err := json.Unmarshal(rawDoc, &baseDoc); err != nil {
		t.Fatalf("decode scan doc IR: %v", err)
	}
	if !docLowText(&baseDoc) || len(baseDoc.Sections) == 0 {
		t.Fatalf("expected low-text scan base document: flags=%v sections=%d", baseDoc.QualityFlags, len(baseDoc.Sections))
	}
	goodAnchor, err := anchor.MintAnchor(&baseDoc, baseDoc.Sections[0].SectionID, "SCAN")
	if err != nil {
		t.Fatalf("MintAnchor: %v", err)
	}
	goodAnchor.Status = model.AnchorActive
	if err := a.svc.Meta.SaveAnchor(ctx, goodAnchor); err != nil {
		t.Fatalf("SaveAnchor: %v", err)
	}
	orphanAnchor := &model.Anchor{
		AnchorID:   "anc-phase4-orphan",
		BookID:     scanBookID,
		RevisionID: baseRevID,
		SectionID:  baseDoc.Sections[0].SectionID,
		Exact:      "phrase absent from every ocr candidate zzz",
		Status:     model.AnchorActive,
		CreatedAt:  time.Now(),
	}
	if err := a.svc.Meta.SaveAnchor(ctx, orphanAnchor); err != nil {
		t.Fatalf("SaveAnchor orphan: %v", err)
	}
	a.refreshAll()
	repaint(t, a, d)
	var scanCard *views.BookCard
	for i := range a.m.library.Books {
		if a.m.library.Books[i].ID == scanBookID {
			scanCard = &a.m.library.Books[i]
			break
		}
	}
	if scanCard == nil || !scanCard.LowText {
		t.Fatalf("scan card not marked LowText: %+v", scanCard)
	}
	a.loadReaderBook(scanBookID, "", "")
	a.activateTab("reader")
	repaint(t, a, d)
	if !a.m.reader.LowText || a.m.reader.OCRPluginName != "" {
		t.Fatalf("expected low-text reader with no OCR plugin: low=%v plugin=%q", a.m.reader.LowText, a.m.reader.OCRPluginName)
	}
	if !hasSnapshotText(d, "未提取到足够文字，可能是扫描文档或图片型 PDF。") {
		t.Fatalf("reader missing low-text guidance")
	}
	clickHitLabel(t, d, "未提取到足够文字 · 前往安装识别插件")
	repaint(t, a, d)
	if a.m.active != "settings" || a.m.settings.Category != "plugins" {
		t.Fatalf("low-text install jump failed: active=%q category=%q", a.m.active, a.m.settings.Category)
	}

	// 2. Package inspect -> confirm install -> async test -> disable/enable -> uninstall.
	pkgPath := writePhase4PluginPackage(t, t.TempDir(), "phase4-ocr", "PDF 文字识别", "1.0.0")
	if err := d.QueueOpenFiles([]string{pkgPath}, nil); err != nil {
		t.Fatalf("QueueOpenFiles: %v", err)
	}
	scrollToHitLabel(t, a, d, "安装插件包…")
	waitPhase4Background(t, a, d)
	req, ok := d.LastOpenFilesRequest()
	if !ok || len(req.Filters) == 0 || req.Filters[0].Pattern != "*.ardea-plugin;*.zip" {
		t.Fatalf("plugin package picker filter mismatch: %+v", req)
	}
	pv := a.m.settings.PluginInstall
	if pv == nil || pv.ID != "phase4-ocr" || pv.Name != "PDF 文字识别" || pv.Version != "1.0.0" || pv.TotalBytes <= 0 {
		t.Fatalf("unexpected install preview: %+v", pv)
	}
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	repaint(t, a, d)
	confirmText := snapshotAllText(d)
	for _, want := range []string{"确认安装插件：PDF 文字识别", "版本 1.0.0", "识别扫描版 PDF 与 Word 文档中的文字", "Ardea Test", "PDF", "Word 文档 (.docx)", "本地离线处理", "预计磁盘占用", "安装后将在本机运行第三方解析程序，请仅安装可信来源", "确认安装", "取消"} {
		if !strings.Contains(confirmText, want) {
			t.Fatalf("install confirmation card missing %q; got:\n%s", want, confirmText)
		}
	}
	scrollToHitLabel(t, a, d, "确认安装")
	waitPhase4Background(t, a, d)
	if len(a.m.settings.Plugins) != 1 {
		t.Fatalf("expected installed plugin, got %+v (err=%q)", a.m.settings.Plugins, a.m.settings.PluginInstallErr)
	}
	pl := a.m.settings.Plugins[0]
	if pl.ID != "phase4-ocr" || !pl.Enabled || pl.Name != "PDF 文字识别" || pl.Version != "1.0.0" || pl.Source != "managed" || pl.Digest == "" {
		t.Fatalf("unexpected installed plugin card: %+v", pl)
	}

	// Async doctor test bound to InstanceDigest.
	a.m.settings.ShowDevPlugins = false
	scrollToHitLabel(t, a, d, "测试")
	repaint(t, a, d)
	if !a.m.settings.Plugins[0].Testing {
		t.Logf("plugin test completed before UI probe")
	}
	waitPhase4Background(t, a, d)
	pl = a.m.settings.Plugins[0]
	if pl.Testing || pl.TestStatus != "pass" || len(pl.TestErrors) != 0 {
		t.Fatalf("unexpected plugin test result: %+v (status=%q)", pl, a.m.settings.PluginStatusMsg)
	}
	if res, ok := a.pluginTests[pl.ID]; !ok || res.Digest != pl.Digest {
		t.Fatalf("plugin test result not bound to InstanceDigest: %+v vs %q", res, pl.Digest)
	}

	// Disable / enable.
	scrollToHitLabel(t, a, d, "停用")
	repaint(t, a, d)
	if a.m.settings.Plugins[0].Enabled {
		t.Fatal("plugin still enabled after 停用")
	}
	scrollToHitLabel(t, a, d, "启用")
	repaint(t, a, d)
	if !a.m.settings.Plugins[0].Enabled {
		t.Fatal("plugin still disabled after 启用")
	}

	// 4. Dynamic picker + drag hint include the enabled plugin's .docx support.
	if !containsString(a.m.library.SupportedFormats, "DOCX") {
		t.Fatalf("library supported formats missing DOCX: %v", a.m.library.SupportedFormats)
	}
	a.activateTab("library")
	a.m.library.FilterOpen = true
	repaint(t, a, d)
	if !hasSnapshotText(d, "DOCX") {
		t.Fatalf("library drag hint missing DOCX")
	}
	a.m.library.FilterOpen = false
	// Consume any stale open-files response and inspect the dynamic request.
	clickHitLabel(t, d, "导入电子书")
	a.bgWG.Wait()
	a.onWake()
	repaint(t, a, d)
	req, ok = d.LastOpenFilesRequest()
	if !ok || len(req.Filters) == 0 {
		t.Fatalf("missing dynamic picker request: %+v", req)
	}
	if !strings.Contains(req.Filters[0].Pattern, "*.docx") || !strings.Contains(req.Title, "DOCX") {
		t.Fatalf("dynamic picker missing .docx: %+v", req)
	}

	// 3. Scene settings: select the OCR plugin, choose 自动识别, confirm the
	// single-library grant, then route .docx and academic PDFs with grants too.
	a.activateTab("settings")
	a.m.settings.Category = "plugins"
	phase4ClickCombo(t, a, d, "请选择识别插件", 0)
	repaint(t, a, d)
	if a.m.settings.ParserOCRParser != "phase4-ocr" {
		t.Fatalf("OCR plugin was not selected: %+v", a.m.settings.ParserOCRParser)
	}
	scrollToHitLabel(t, a, d, "自动识别")
	repaint(t, a, d)
	phase4ConfirmGrant(t, a, d, "允许 PDF 文字识别 在本机自动识别当前书库中的扫描文档？其他书库仍需单独确认。")
	pluginsPath := os.Getenv("ARDEA_PLUGINS_CONFIG")
	mcfg, err := library.LoadMachinePlugins(pluginsPath)
	if err != nil {
		t.Fatalf("LoadMachinePlugins: %v", err)
	}
	if len(mcfg.AutoGrants) != 1 || mcfg.AutoGrants[0].PluginID != "phase4-ocr" || mcfg.AutoGrants[0].Purpose != "ocr_fallback" || !mcfg.Parsers["phase4-ocr"].AllowAuto {
		t.Fatalf("OCR auto grant not persisted: %+v", mcfg)
	}
	disk, err := library.LoadDiskConfig(filepath.Join(libDir, "ardea.toml"))
	if err != nil {
		t.Fatalf("LoadDiskConfig: %v", err)
	}
	if disk.Parsers.OCRFallback != "auto" || disk.Parsers.OCRParser != "phase4-ocr" {
		t.Fatalf("OCR parser policy not saved: %+v", disk.Parsers)
	}

	phase4ClickCombo(t, a, d, "使用内置解析", 0)
	repaint(t, a, d)
	phase4ConfirmGrant(t, a, d, "允许 PDF 文字识别 在本机解析当前书库中的 Word 文档 (.docx)？其他书库仍需单独确认。")
	phase4ClickCombo(t, a, d, "使用内置解析", 0)
	repaint(t, a, d)
	phase4ConfirmGrant(t, a, d, "允许 PDF 文字识别 在本机解析当前书库中的学术 PDF？其他书库仍需单独确认。")
	mcfg, err = library.LoadMachinePlugins(pluginsPath)
	if err != nil {
		t.Fatalf("LoadMachinePlugins after scene grants: %v", err)
	}
	if len(mcfg.AutoGrants) != 3 {
		t.Fatalf("expected 3 single-library grants, got %+v", mcfg.AutoGrants)
	}
	disk, err = library.LoadDiskConfig(filepath.Join(libDir, "ardea.toml"))
	if err != nil {
		t.Fatalf("LoadDiskConfig after scene grants: %v", err)
	}
	if disk.Parsers.ByExt[".docx"] != "phase4-ocr" || disk.Parsers.ByProfile["academic"] != "phase4-ocr" {
		t.Fatalf("scene routes not saved: %+v", disk.Parsers)
	}

	// Layout checks for the pure-user plugin center at both window sizes.
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "phase4-plugins-1340x860")
	if err := d.Resize(1080, 680); err != nil {
		t.Fatalf("Resize 1080x680: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "phase4-plugins-1080x680")
	if err := d.Resize(1340, 860); err != nil {
		t.Fatalf("Resize 1340x860: %v", err)
	}
	repaint(t, a, d)

	// 5. Low-text PDF OCR continuation: reader guide -> preview impact -> adopt.
	a.loadReaderBook(scanBookID, "", "")
	a.activateTab("reader")
	repaint(t, a, d)
	if !a.m.reader.LowText || a.m.reader.OCRPluginName != "PDF 文字识别" {
		t.Fatalf("reader should offer OCR after plugin setup: low=%v plugin=%q", a.m.reader.LowText, a.m.reader.OCRPluginName)
	}
	if !hasSnapshotText(d, "重新识别文字") {
		t.Fatalf("reader missing OCR retry button")
	}
	scrollToHitLabel(t, a, d, "重新识别文字")
	waitPhase4Background(t, a, d)
	if a.pendingOCR == nil || a.m.reader.OCR == nil || a.m.reader.OCR.Stage != "preview_ready" || a.m.reader.OCR.Busy {
		t.Fatalf("OCR preview did not settle: pending=%v state=%+v err=%q", a.pendingOCR != nil, a.m.reader.OCR, a.readerStatus())
	}
	ocrPV := a.pendingOCR
	if ocrPV.AddedTextPages < 0 || ocrPV.AddedTextChars <= 0 || ocrPV.ExactAnchors < 1 || ocrPV.OrphanedAnchors < 1 {
		t.Fatalf("unexpected OCR preview impact: %+v", ocrPV)
	}
	impact := a.m.reader.OCR.ImpactLine()
	if !hasSnapshotText(d, impact) || !hasHitLabel(d, "采用新版本") || !hasHitLabel(d, "保留当前版本") {
		t.Fatalf("OCR impact confirmation card missing: impact=%q snapshot=%s", impact, snapshotAllText(d))
	}
	checkLayoutZero(t, d, "phase4-reader-ocr-preview-1340x860")
	if err := d.Resize(1080, 680); err != nil {
		t.Fatalf("Resize reader 1080x680: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "phase4-reader-ocr-preview-1080x680")
	if err := d.Resize(1340, 860); err != nil {
		t.Fatalf("Resize reader 1340x860: %v", err)
	}
	repaint(t, a, d)
	scrollToHitLabel(t, a, d, "采用新版本")
	waitPhase4Background(t, a, d)
	book, err := a.svc.Meta.GetBook(ctx, scanBookID)
	if err != nil {
		t.Fatalf("GetBook after OCR: %v", err)
	}
	if book.ActiveRevID == baseRevID || book.ActiveRevID == "" {
		t.Fatalf("active revision not replaced: base=%q now=%q", baseRevID, book.ActiveRevID)
	}
	if a.m.reader.LowText || a.m.reader.BookID != scanBookID {
		t.Fatalf("reader not refreshed after OCR: low=%v book=%q", a.m.reader.LowText, a.m.reader.BookID)
	}
	var readerText strings.Builder
	for _, p := range a.m.reader.Passages {
		readerText.WriteString(p)
	}
	if !strings.Contains(readerText.String(), "SCAN TEST") {
		t.Fatalf("reader passages not refreshed with OCR text: %q", readerText.String())
	}
	for i := range a.m.library.Books {
		if a.m.library.Books[i].ID == scanBookID && a.m.library.Books[i].LowText {
			t.Fatalf("library card still marked low-text after OCR")
		}
	}
	migrated, err := a.svc.Meta.GetAnchor(ctx, goodAnchor.AnchorID)
	if err != nil || migrated == nil || migrated.RevisionID != book.ActiveRevID {
		t.Fatalf("anchor not migrated with OCR revision: %+v err=%v", migrated, err)
	}

	// Uninstall the managed package and confirm dynamic formats roll back.
	a.activateTab("settings")
	a.m.settings.Category = "plugins"
	repaint(t, a, d)
	scrollToHitLabel(t, a, d, "卸载")
	repaint(t, a, d)
	if len(a.m.settings.Plugins) != 0 {
		t.Fatalf("plugin still installed after uninstall: %+v", a.m.settings.Plugins)
	}
	mcfg, err = library.LoadMachinePlugins(pluginsPath)
	if err != nil || len(mcfg.Parsers) != 0 {
		t.Fatalf("machine plugin registry not emptied: %+v err=%v", mcfg, err)
	}
	if containsString(a.m.library.SupportedFormats, "DOCX") {
		t.Fatalf("dynamic formats still contain DOCX after uninstall: %v", a.m.library.SupportedFormats)
	}
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "phase4-plugins-final-1340x860")
	if err := d.Resize(1080, 680); err != nil {
		t.Fatalf("Resize final 1080x680: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "phase4-plugins-final-1080x680")

	// 6. TOCTOU guard: tampering with the package after preview must fail install.
	tamperDir := t.TempDir()
	tamperPkg := writePhase4PluginPackage(t, tamperDir, "phase4-toctou", "校验测试", "1.0.0")
	if err := d.QueueOpenFiles([]string{tamperPkg}, nil); err != nil {
		t.Fatalf("QueueOpenFiles tamper: %v", err)
	}
	scrollToHitLabel(t, a, d, "安装插件包…")
	waitPhase4Background(t, a, d)
	if a.m.settings.PluginInstall == nil || a.m.settings.PluginInstall.Digest == "" {
		t.Fatalf("expected preview before tamper test")
	}
	// Overwrite with a different plugin version/content at the same path.
	v2 := writePhase4PluginPackage(t, tamperDir, "phase4-toctou", "校验测试", "2.0.0")
	v2Bytes, err := os.ReadFile(v2)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tamperPkg, v2Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	a.confirmPluginInstall()
	waitPhase4Background(t, a, d)
	if !strings.Contains(a.m.settings.PluginInstallErr, "digest mismatch") || len(a.m.settings.Plugins) != 0 {
		t.Fatalf("expected TOCTOU digest mismatch rejection, err=%q plugins=%+v", a.m.settings.PluginInstallErr, a.m.settings.Plugins)
	}
}

func (a *App) readerStatus() string {
	if a.m.reader.OCR == nil {
		return ""
	}
	return a.m.reader.OCR.Error
}

func phase4SceneCombos(d *app.Driver, value string) []gfx.Hit {
	var out []gfx.Hit
	for _, h := range d.Snapshot().Hits {
		if h.Role == gfx.RoleCombobox && h.Value == value && !h.Offscreen && h.Bounds.Width > 0 && h.Bounds.Height > 0 {
			out = append(out, h)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Bounds.Y < out[j-1].Bounds.Y; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func phase4ClickCombo(t *testing.T, a *App, d *app.Driver, value string, ordinal int) {
	t.Helper()
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll for combo %q: %v", value, err)
	}
	for step := 0; step < 40; step++ {
		repaint(t, a, d)
		combos := phase4SceneCombos(d, value)
		if len(combos) > ordinal {
			h := combos[ordinal]
			_ = d.Click(h.Bounds.X+h.Bounds.Width*0.5, h.Bounds.Y+h.Bounds.Height*0.5)
			repaint(t, a, d)
			// Choose the OCR plugin option from the opened list.
			for tries := 0; tries < 4; tries++ {
				snap := d.Snapshot()
				for i := len(snap.Hits) - 1; i >= 0; i-- {
					opt := snap.Hits[i]
					if opt.Role == gfx.RoleOption && opt.Label == "PDF 文字识别" && !opt.Offscreen && opt.Bounds.Width > 0 {
						_ = d.Click(opt.Bounds.X+opt.Bounds.Width*0.5, opt.Bounds.Y+opt.Bounds.Height*0.5)
						repaint(t, a, d)
						repaint(t, a, d)
						return
					}
				}
				repaint(t, a, d)
			}
			t.Fatalf("dropdown option PDF 文字识别 not found for %q", value)
		}
		if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: 220}); err != nil {
			t.Fatalf("scroll combo %q: %v", value, err)
		}
	}
	t.Fatalf("combobox %q (ordinal %d) not found", value, ordinal)
}

func phase4ConfirmGrant(t *testing.T, a *App, d *app.Driver, wantMessage string) {
	t.Helper()
	repaint(t, a, d)
	prompt := a.m.settings.PluginGrantPrompt
	if prompt == nil || prompt.Message != wantMessage {
		t.Fatalf("unexpected grant prompt: %+v want %q", prompt, wantMessage)
	}
	scrollToVisibleHit(t, a, d, "确认授权并保存")
	repaint(t, a, d)
	if !hasSnapshotText(d, wantMessage) {
		t.Fatalf("grant confirmation banner missing message %q", wantMessage)
	}
	clickHitLabel(t, d, "确认授权并保存")
	repaint(t, a, d)
	if a.m.settings.PluginGrantPrompt != nil {
		t.Fatalf("grant prompt not cleared after confirm: %+v", a.m.settings.PluginGrantPrompt)
	}
}

func writePhaseS2SettingsPluginPackage(t *testing.T, dir, id, name, version string) string {
	t.Helper()
	entry, body := phase4PluginEntry(t)
	pkgPath := filepath.Join(dir, id+"-"+version+".ardea-plugin")
	f, err := os.Create(pkgPath)
	if err != nil {
		t.Fatalf("create plugin package: %v", err)
	}
	zw := zip.NewWriter(f)
	manifest := fmt.Sprintf(`manifest_version=2
protocol_version=1
id=%q
name=%q
version=%q
description="支持远端与离线两种模式的 Word 文档解析"
author="Ardea Test"
role="parser"
extensions=[".pdf", ".docx"]
capabilities=["ocr", "text"]
processing="local"
timeout_sec=30

[[settings]]
key="mode"
type="select"
label="处理模式"
description="选择在本地离线处理还是发送至远端服务"
group="处理方式"
default="cloud"
required=true
options=[{value="offline",label="本地离线",description="在本机离线解析文档",processing="local"},{value="cloud",label="远端服务",description="将文档发送至已配置的远端服务",processing="remote_service"}]

[[settings]]
key="endpoint"
type="url"
label="服务地址"
description="远端解析服务地址"
placeholder="https://parser.example.com/v1"
group="远端服务"
required=true
show_when={key="mode",values=["cloud"]}

[[settings]]
key="api_key"
type="secret"
label="访问密钥"
description="仅保存在本机受控凭据存储中"
group="远端服务"
required=true
show_when={key="mode",values=["cloud"]}

[[settings]]
key="threads"
type="int"
label="并发线程"
description="同时解析的文档数量"
group="高级"
default=2
min=1
max=8
required=true

[[settings]]
key="dict_path"
type="path"
label="词典目录"
description="离线模式使用的自定义词典目录"
group="高级"
path_kind="dir"

[targets.%s-%s]
entry=%q
`, id, name, version, runtime.GOOS, runtime.GOARCH, entry)
	add := func(path string, body []byte, mode os.FileMode) {
		t.Helper()
		h := &zip.FileHeader{Name: path, Method: zip.Deflate}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatalf("zip entry %s: %v", path, err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatalf("write zip entry %s: %v", path, err)
		}
	}
	add("plugin.toml", []byte(manifest), 0o644)
	add(entry, body, 0o755)
	if err := zw.Close(); err != nil {
		t.Fatalf("close plugin zip: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close plugin file: %v", err)
	}
	return pkgPath
}

func s2PluginField(pc *views.PluginConfigPageState, key string) *views.PluginConfigFieldState {
	if pc == nil {
		return nil
	}
	for i := range pc.Fields {
		if pc.Fields[i].Key == key {
			return &pc.Fields[i]
		}
	}
	return nil
}

func s2ClickComboOption(t *testing.T, a *App, d *app.Driver, comboValue, optionLabel string) {
	t.Helper()
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll for combo %q: %v", comboValue, err)
	}
	for step := 0; step < 50; step++ {
		repaint(t, a, d)
		combos := phase4SceneCombos(d, comboValue)
		if len(combos) > 0 {
			h := combos[0]
			_ = d.Click(h.Bounds.X+h.Bounds.Width*0.5, h.Bounds.Y+h.Bounds.Height*0.5)
			repaint(t, a, d)
			for tries := 0; tries < 6; tries++ {
				snap := d.Snapshot()
				for i := len(snap.Hits) - 1; i >= 0; i-- {
					opt := snap.Hits[i]
					if opt.Role == gfx.RoleOption && opt.Label == optionLabel && !opt.Offscreen && opt.Bounds.Width > 0 {
						_ = d.Click(opt.Bounds.X+opt.Bounds.Width*0.5, opt.Bounds.Y+opt.Bounds.Height*0.5)
						repaint(t, a, d)
						repaint(t, a, d)
						return
					}
				}
				repaint(t, a, d)
			}
			t.Fatalf("dropdown option %q not found for %q", optionLabel, comboValue)
		}
		if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: 220}); err != nil {
			t.Fatalf("scroll combo %q: %v", comboValue, err)
		}
	}
	t.Fatalf("combobox %q not found", comboValue)
}

func s2ReplaceFieldText(t *testing.T, a *App, d *app.Driver, label, current, value string) {
	t.Helper()
	h := scrollToVisibleHit(t, a, d, label)
	if err := d.Click(h.Bounds.X+h.Bounds.Width*0.5, h.Bounds.Y+h.Bounds.Height*0.5); err != nil {
		t.Fatalf("click field %q: %v", label, err)
	}
	repaint(t, a, d)
	if n := len([]rune(current)); n > 0 {
		if err := d.SelectText(0, n); err != nil {
			t.Fatalf("SelectText(%q): %v", label, err)
		}
	}
	if err := d.Type(value); err != nil {
		t.Fatalf("Type(%q): %v", label, err)
	}
	repaint(t, a, d)
}

func s2ScrollToText(t *testing.T, a *App, d *app.Driver, substr string) {
	t.Helper()
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll for text %q: %v", substr, err)
	}
	for step := 0; step < 40; step++ {
		repaint(t, a, d)
		if hasSnapshotText(d, substr) {
			return
		}
		if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: 200}); err != nil {
			t.Fatalf("scroll for text %q: %v", substr, err)
		}
	}
	t.Fatalf("text %q not found after scrolling", substr)
}

func s2AssertNoSecret(t *testing.T, d *app.Driver, secret string) {
	t.Helper()
	snap := d.Snapshot()
	var b strings.Builder
	for _, txt := range snap.Texts {
		b.WriteString(txt.Value)
		b.WriteByte('\n')
	}
	for _, h := range snap.Hits {
		b.WriteString(h.Label)
		b.WriteByte('\n')
		b.WriteString(h.Value)
		b.WriteByte('\n')
	}
	if strings.Contains(b.String(), secret) {
		t.Fatalf("secret plaintext leaked into snapshot")
	}
}

func TestPhaseS2PerPluginSettingsAndScopedRemoteGrant(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	ctx := context.Background()
	pluginsPath := os.Getenv("ARDEA_PLUGINS_CONFIG")
	a.activateTab("settings")
	a.m.settings.Category = "plugins"
	repaint(t, a, d)

	// 1. Install a manifest_version=2 plugin with settings.
	pkgPath := writePhaseS2SettingsPluginPackage(t, t.TempDir(), "s2-remote", "远端文档解析", "2.1.0")
	if err := d.QueueOpenFiles([]string{pkgPath}, nil); err != nil {
		t.Fatalf("QueueOpenFiles: %v", err)
	}
	scrollToHitLabel(t, a, d, "安装插件包…")
	waitPhase4Background(t, a, d)
	if pv := a.m.settings.PluginInstall; pv == nil || pv.ID != "s2-remote" || pv.Name != "远端文档解析" || pv.Version != "2.1.0" {
		t.Fatalf("unexpected install preview: %+v", pv)
	}
	scrollToHitLabel(t, a, d, "确认安装")
	waitPhase4Background(t, a, d)
	if len(a.m.settings.Plugins) != 1 {
		t.Fatalf("expected installed settings plugin, got %+v (err=%q)", a.m.settings.Plugins, a.m.settings.PluginInstallErr)
	}
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	repaint(t, a, d)
	pl := a.m.settings.Plugins[0]
	if !pl.HasSettings || pl.ConfigStatus != "incomplete" || pl.ConfigRev != 0 || pl.EffectiveProcessing != "remote_service" {
		t.Fatalf("unexpected installed plugin state: %+v", pl)
	}
	if !hasSnapshotText(d, "待配置") || !hasHitLabel(d, "配置") {
		t.Fatalf("plugin card missing 待配置 badge or 配置 button")
	}

	// 2. Click 配置 -> dedicated config page.
	scrollToHitLabel(t, a, d, "配置")
	repaint(t, a, d)
	pc := a.m.settings.PluginConfig
	if pc == nil || pc.PluginID != "s2-remote" || pc.PluginName != "远端文档解析" || pc.PluginVersion != "2.1.0" {
		t.Fatalf("config page not opened: %+v", pc)
	}
	if pc.ExpectedConfigRev != 0 || pc.EffectiveProcessing != "remote_service" || pc.ConfigStatus != "incomplete" {
		t.Fatalf("unexpected initial config page: %+v", pc)
	}
	if f := s2PluginField(pc, "endpoint"); f == nil || !f.Visible {
		t.Fatalf("endpoint should be visible in cloud mode: %+v", f)
	}
	if f := s2PluginField(pc, "api_key"); f == nil || !f.Visible || f.SecretStatus != "unset" {
		t.Fatalf("api_key should be visible and unset in cloud mode: %+v", f)
	}
	if f := s2PluginField(pc, "dict_path"); f == nil || !f.Visible {
		t.Fatalf("dict_path should be visible: %+v", f)
	}
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	repaint(t, a, d)
	for _, want := range []string{"远端文档解析", "版本 2.1.0", "远端服务", "← 返回插件列表", "服务地址", "访问密钥", "词典目录", "并发线程", "保存配置", "保存并测试", "返回"} {
		if !hasSnapshotText(d, want) {
			t.Fatalf("config page missing %q; got:\n%s", want, snapshotAllText(d))
		}
	}

	// 3. show_when toggles endpoint/api_key live.
	s2ClickComboOption(t, a, d, "远端服务", "本地离线")
	pc = a.m.settings.PluginConfig
	if f := s2PluginField(pc, "mode"); f == nil || f.Choice != "offline" {
		t.Fatalf("mode did not switch offline: %+v", f)
	}
	if pc.EffectiveProcessing != "local" {
		t.Fatalf("effective processing not updated live: %q", pc.EffectiveProcessing)
	}
	if f := s2PluginField(pc, "endpoint"); f == nil || f.Visible {
		t.Fatalf("endpoint should be hidden offline: %+v", f)
	}
	if f := s2PluginField(pc, "api_key"); f == nil || f.Visible {
		t.Fatalf("api_key should be hidden offline: %+v", f)
	}
	if f := s2PluginField(pc, "dict_path"); f == nil || !f.Visible {
		t.Fatalf("dict_path should remain visible offline: %+v", f)
	}
	if hasSnapshotText(d, "服务地址") || hasSnapshotText(d, "访问密钥") {
		t.Fatalf("hidden fields still rendered offline")
	}
	if !hasSnapshotText(d, "本地离线处理") {
		t.Fatalf("header processing badge did not switch to 本地离线处理")
	}
	s2ClickComboOption(t, a, d, "本地离线", "远端服务")
	pc = a.m.settings.PluginConfig
	if f := s2PluginField(pc, "endpoint"); f == nil || !f.Visible {
		t.Fatalf("endpoint should be visible again: %+v", f)
	}
	if f := s2PluginField(pc, "api_key"); f == nil || !f.Visible {
		t.Fatalf("api_key should be visible again: %+v", f)
	}
	if pc.EffectiveProcessing != "remote_service" {
		t.Fatalf("effective processing not restored: %q", pc.EffectiveProcessing)
	}

	// Path picker uses OpenDirectory for path_kind=dir.
	dictDir := t.TempDir()
	if err := d.QueueOpenDirectory(dictDir, nil); err != nil {
		t.Fatalf("QueueOpenDirectory: %v", err)
	}
	scrollToHitLabel(t, a, d, "选择…")
	waitPhase4Background(t, a, d)
	if req, ok := d.LastOpenDirectoryRequest(); !ok || strings.TrimSpace(req.Title) == "" {
		t.Fatalf("directory picker request missing: %+v", req)
	}
	pc = a.m.settings.PluginConfig
	if f := s2PluginField(pc, "dict_path"); f == nil || f.Text != dictDir {
		t.Fatalf("dict_path not filled from picker: %+v", f)
	}

	// 4. Fill endpoint + secret, save and test.
	urlA := "http://parser-a.example.com/v1"
	urlB := "https://parser-b.example.com/v1"
	secretValue := "s2-fictional-secret-token-9f3a"
	s2ReplaceFieldText(t, a, d, "服务地址", "", urlA)
	pc = a.m.settings.PluginConfig
	if f := s2PluginField(pc, "endpoint"); f == nil || f.Text != urlA {
		t.Fatalf("endpoint text not updated: %+v", f)
	}
	if !pc.HasInsecureHTTP {
		t.Fatalf("expected insecure http warning flag")
	}
	if !hasSnapshotText(d, "未加密") {
		t.Fatalf("expected inline insecure http hint")
	}
	s2ReplaceFieldText(t, a, d, "访问密钥", "", secretValue)
	pc = a.m.settings.PluginConfig
	if f := s2PluginField(pc, "api_key"); f == nil || f.Secret != secretValue {
		t.Fatalf("secret input not captured")
	}
	s2AssertNoSecret(t, d, secretValue)

	scrollToHitLabel(t, a, d, "保存并测试")
	waitPhase4Background(t, a, d)
	pc = a.m.settings.PluginConfig
	if pc == nil || pc.ExpectedConfigRev != 1 || pc.ConfigStatus != "ready" || pc.EffectiveProcessing != "remote_service" {
		t.Fatalf("unexpected config after save+test: %+v", pc)
	}
	if pc.SaveStatus != "配置已保存" {
		t.Fatalf("unexpected save status: %q", pc.SaveStatus)
	}
	if len(pc.SecretInputs) != 0 {
		t.Fatalf("secret inputs not cleared after save: %+v", pc.SecretInputs)
	}
	if f := s2PluginField(pc, "api_key"); f == nil || f.Secret != "" || f.SecretStatus != "set" {
		t.Fatalf("secret field not reset/status set: %+v", f)
	}
	s2AssertNoSecret(t, d, secretValue)
	s2ScrollToText(t, a, d, "已配置（留空保持不变）")

	pl = a.m.settings.Plugins[0]
	if pl.ConfigStatus != "ready" || pl.ConfigRev != 1 || pl.EffectiveProcessing != "remote_service" {
		t.Fatalf("plugin state not refreshed after save: %+v", pl)
	}
	if len(pl.ActiveEndpoints) != 1 || pl.ActiveEndpoints[0] != urlA {
		t.Fatalf("active endpoints mismatch: %+v", pl.ActiveEndpoints)
	}
	if pl.TestStatus != "pass" || pl.Testing || len(pl.TestErrors) != 0 {
		t.Fatalf("save+test did not pass: %+v status=%q", pl, a.m.settings.PluginStatusMsg)
	}
	if res, ok := a.pluginTests[pl.ID]; !ok || res.Digest != pl.Digest || res.ConfigRev != pl.ConfigRev || res.Status != "pass" {
		t.Fatalf("test result not bound to (digest, config_rev): %+v pl=%+v", res, pl)
	}
	mcfg, err := library.LoadMachinePlugins(pluginsPath)
	if err != nil {
		t.Fatalf("LoadMachinePlugins: %v", err)
	}
	entry := mcfg.Parsers["s2-remote"]
	if entry.ConfigRev != 1 || entry.ConfigStatus != "ready" || entry.EffectiveProcessing != "remote_service" ||
		len(entry.ActiveEndpoints) != 1 || entry.ActiveEndpoints[0] != urlA || entry.ConfigTrustDigest == "" {
		t.Fatalf("unexpected persisted plugin entry: %+v", entry)
	}
	rawPlugins, err := os.ReadFile(pluginsPath)
	if err != nil || strings.Contains(string(rawPlugins), secretValue) {
		t.Fatalf("plugins.toml must not contain secret plaintext: err=%v", err)
	}
	trustA := entry.ConfigTrustDigest
	if choice := a.selectOCRPlugin(); choice.ID != "s2-remote" || choice.NeedsConfig || !strings.Contains(choice.TargetHint, urlA) {
		t.Fatalf("remote OCR candidate missing target hint: %+v", choice)
	}

	// Config page layout checks at both window sizes.
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "s2-config-1340x860")
	if err := d.Resize(1080, 680); err != nil {
		t.Fatalf("Resize 1080x680: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "s2-config-1080x680")
	if err := d.Resize(1340, 860); err != nil {
		t.Fatalf("Resize 1340x860: %v", err)
	}
	repaint(t, a, d)

	// 5. Return to list and select remote plugin for auto .docx use.
	scrollToHitLabel(t, a, d, "← 返回插件列表")
	repaint(t, a, d)
	if a.m.settings.PluginConfig != nil {
		t.Fatalf("config page not closed")
	}
	s2ClickComboOption(t, a, d, "使用内置解析", "远端文档解析")
	prompt := a.m.settings.PluginGrantPrompt
	if prompt == nil || prompt.PluginID != "s2-remote" || prompt.PluginName != "远端文档解析" {
		t.Fatalf("expected remote grant prompt, got %+v (msg=%q)", prompt, a.m.settings.PluginStatusMsg)
	}
	if prompt.Purpose != "by_extension" || prompt.Scope != ".docx" || prompt.Trigger != "解析 .docx 文档" ||
		prompt.Processing != "remote_service" || !prompt.HasInsecureHTTP {
		t.Fatalf("unexpected grant prompt metadata: %+v", prompt)
	}
	if len(prompt.ActiveEndpoints) != 1 || prompt.ActiveEndpoints[0] != urlA {
		t.Fatalf("grant prompt missing concrete endpoint: %+v", prompt.ActiveEndpoints)
	}
	if prompt.LibraryName == "" || prompt.ExpectedDigest != pl.Digest || prompt.ExpectedConfigRev != 1 || prompt.ExpectedTrustDigest != trustA {
		t.Fatalf("grant prompt expectation mismatch: %+v", prompt)
	}
	disk, err := library.LoadDiskConfig(filepath.Join(libDir, "ardea.toml"))
	if err != nil {
		t.Fatalf("LoadDiskConfig: %v", err)
	}
	if disk.Parsers.ByExt[".docx"] != "" {
		t.Fatalf("scene policy saved before grant confirmation: %+v", disk.Parsers)
	}
	s2ScrollToText(t, a, d, "确认授权并保存")
	for _, want := range []string{"远端文档解析", prompt.LibraryName, "解析 .docx 文档", urlA, "远端服务", "未加密的 http://", "隐私与费用提醒"} {
		if !hasSnapshotText(d, want) {
			t.Fatalf("grant prompt missing %q; got:\n%s", want, snapshotAllText(d))
		}
	}
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "s2-grant-prompt-1340x860")
	if err := d.Resize(1080, 680); err != nil {
		t.Fatalf("Resize grant 1080x680: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "s2-grant-prompt-1080x680")
	if err := d.Resize(1340, 860); err != nil {
		t.Fatalf("Resize grant 1340x860: %v", err)
	}
	repaint(t, a, d)

	// Cancel must leave no half allow_auto / grant state.
	scrollToVisibleHit(t, a, d, "取消")
	clickHitLabel(t, d, "取消")
	repaint(t, a, d)
	if a.m.settings.PluginGrantPrompt != nil || a.pendingGrantCfg != nil {
		t.Fatalf("grant prompt not cleared after cancel")
	}
	mcfg, err = library.LoadMachinePlugins(pluginsPath)
	if err != nil {
		t.Fatalf("LoadMachinePlugins after cancel: %v", err)
	}
	if mcfg.Parsers["s2-remote"].AllowAuto || len(mcfg.AutoGrants) != 0 {
		t.Fatalf("cancel left partial authorization state: %+v", mcfg)
	}
	if a.m.settings.Plugins[0].AllowAuto {
		t.Fatalf("UI state left allow_auto=true after cancel")
	}
	disk, err = library.LoadDiskConfig(filepath.Join(libDir, "ardea.toml"))
	if err != nil || disk.Parsers.ByExt[".docx"] != "" {
		t.Fatalf("cancel persisted scene policy: %+v err=%v", disk.Parsers, err)
	}

	// Select again and confirm atomically.
	s2ClickComboOption(t, a, d, "使用内置解析", "远端文档解析")
	prompt = a.m.settings.PluginGrantPrompt
	if prompt == nil {
		t.Fatalf("expected grant prompt after re-selecting plugin")
	}
	scrollToVisibleHit(t, a, d, "确认授权并保存")
	clickHitLabel(t, d, "确认授权并保存")
	repaint(t, a, d)
	if a.m.settings.PluginGrantPrompt != nil {
		t.Fatalf("grant prompt not cleared after confirm: %+v", a.m.settings.PluginGrantPrompt)
	}
	mcfg, err = library.LoadMachinePlugins(pluginsPath)
	if err != nil {
		t.Fatalf("LoadMachinePlugins after confirm: %v", err)
	}
	if len(mcfg.AutoGrants) != 1 {
		t.Fatalf("expected 1 scoped grant, got %+v", mcfg.AutoGrants)
	}
	g := mcfg.AutoGrants[0]
	if g.PluginID != "s2-remote" || g.Purpose != "by_extension" || g.Scope != ".docx" || g.ConfigTrustDigest != trustA || g.LibraryPath == "" || g.LibraryIdentity == "" {
		t.Fatalf("unexpected scoped grant: %+v", g)
	}
	if !mcfg.Parsers["s2-remote"].AllowAuto {
		t.Fatalf("allow_auto not enabled after confirm")
	}
	if !library.HasValidAutoGrantScoped(mcfg, libDir, "s2-remote", "by_extension", ".docx") {
		t.Fatalf("scoped grant not valid for current library")
	}
	disk, err = library.LoadDiskConfig(filepath.Join(libDir, "ardea.toml"))
	if err != nil || disk.Parsers.ByExt[".docx"] != "s2-remote" {
		t.Fatalf("scene policy not saved after confirm: %+v err=%v", disk.Parsers, err)
	}
	if pl = a.m.settings.Plugins[0]; pl.GrantStatus != "granted" || !pl.LibraryGranted {
		t.Fatalf("grant status not reflected in UI: %+v", pl)
	}

	// 6. Reopen config, change endpoint A -> B and save.
	scrollToHitLabel(t, a, d, "配置")
	repaint(t, a, d)
	pc = a.m.settings.PluginConfig
	if pc == nil || pc.ExpectedConfigRev != 1 || pc.ConfigStatus != "ready" {
		t.Fatalf("unexpected reopened config page: %+v", pc)
	}
	if f := s2PluginField(pc, "endpoint"); f == nil || f.Text != urlA {
		t.Fatalf("reopened endpoint mismatch: %+v", f)
	}
	if f := s2PluginField(pc, "api_key"); f == nil || f.Secret != "" || f.SecretStatus != "set" {
		t.Fatalf("reopened secret should be masked/set: %+v", f)
	}
	if f := s2PluginField(pc, "dict_path"); f == nil || f.Text != dictDir {
		t.Fatalf("reopened dict_path mismatch: %+v", f)
	}
	s2AssertNoSecret(t, d, secretValue)
	s2ReplaceFieldText(t, a, d, "服务地址", urlA, urlB)
	pc = a.m.settings.PluginConfig
	if f := s2PluginField(pc, "endpoint"); f == nil || f.Text != urlB {
		t.Fatalf("endpoint B not captured: %+v", f)
	}
	if pc.HasInsecureHTTP {
		t.Fatalf("https endpoint should clear insecure warning")
	}
	scrollToHitLabel(t, a, d, "保存配置")
	repaint(t, a, d)
	pc = a.m.settings.PluginConfig
	wantRevoked := "已保存；由于处理模式或目标地址变更，相关书库的自动使用授权已自动撤销，需重新确认"
	if pc == nil || pc.ExpectedConfigRev != 2 || pc.ConfigStatus != "incomplete" || pc.ConfigTrustDigest == trustA {
		t.Fatalf("unexpected config after endpoint change: %+v", pc)
	}
	if pc.SaveStatus != wantRevoked {
		t.Fatalf("revocation message mismatch: got %q want %q", pc.SaveStatus, wantRevoked)
	}
	if f := s2PluginField(pc, "api_key"); f == nil || f.SecretStatus != "detached" {
		t.Fatalf("secret should be detached after endpoint change: %+v", f)
	}
	pl = a.m.settings.Plugins[0]
	if pl.ConfigRev != 2 || pl.ConfigStatus != "incomplete" || pl.TestStatus != "" || pl.LibraryGranted || pl.GrantStatus != "not_granted" {
		t.Fatalf("plugin state not invalidated/revoked: %+v", pl)
	}
	if res, ok := a.pluginTests[pl.ID]; ok && res.ConfigRev == pl.ConfigRev {
		t.Fatalf("old test result still bound to new config revision: %+v", res)
	}
	if len(pl.ActiveEndpoints) != 1 || pl.ActiveEndpoints[0] != urlB {
		t.Fatalf("active endpoints not updated to B: %+v", pl.ActiveEndpoints)
	}
	mcfg, err = library.LoadMachinePlugins(pluginsPath)
	if err != nil {
		t.Fatalf("LoadMachinePlugins after endpoint change: %v", err)
	}
	if len(mcfg.AutoGrants) != 0 || library.HasValidAutoGrantScoped(mcfg, libDir, "s2-remote", "by_extension", ".docx") {
		t.Fatalf("old library auto-grant not revoked: %+v", mcfg.AutoGrants)
	}
	if entry := mcfg.Parsers["s2-remote"]; entry.ConfigRev != 2 || len(entry.ActiveEndpoints) != 1 || entry.ActiveEndpoints[0] != urlB || entry.ConfigTrustDigest == trustA {
		t.Fatalf("endpoint change not persisted: %+v", entry)
	}
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	repaint(t, a, d)
	if !hasSnapshotText(d, wantRevoked) {
		t.Fatalf("revocation message not shown on config page; got:\n%s", snapshotAllText(d))
	}
	s2ScrollToText(t, a, d, "目标已变更，需重新填写")
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "s2-config-revoked-1340x860")
	if err := d.Resize(1080, 680); err != nil {
		t.Fatalf("Resize revoked 1080x680: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "s2-config-revoked-1080x680")
	if err := d.Resize(1340, 860); err != nil {
		t.Fatalf("Resize revoked 1340x860: %v", err)
	}
	repaint(t, a, d)

	// Back to the plugin list: card shows 待配置 + 尚未测试.
	scrollToHitLabel(t, a, d, "返回")
	repaint(t, a, d)
	if a.m.settings.PluginConfig != nil {
		t.Fatalf("config page not closed via 返回")
	}
	if err := d.Scroll(gfx.ScrollEvent{X: 720, Y: 420, DeltaY: -100000}); err != nil {
		t.Fatalf("reset scroll: %v", err)
	}
	repaint(t, a, d)
	for _, want := range []string{"待配置", "已安装，尚未测试", "远端服务"} {
		if !hasSnapshotText(d, want) {
			t.Fatalf("plugin card missing %q after endpoint change; got:\n%s", want, snapshotAllText(d))
		}
	}
	checkLayoutZero(t, d, "s2-plugins-final-1340x860")
	if err := d.Resize(1080, 680); err != nil {
		t.Fatalf("Resize final 1080x680: %v", err)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "s2-plugins-final-1080x680")

	// Remote OCR candidate with unfinished config shows 待配置 · 前往配置 and jumps to config.
	if choice := a.selectOCRPlugin(); choice.ID != "s2-remote" || !choice.NeedsConfig {
		t.Fatalf("incomplete remote OCR candidate should require config: %+v", choice)
	}
	scanPath := filepath.Join(t.TempDir(), "scan-s2.pdf")
	if err := os.WriteFile(scanPath, phase4AnnotatedScanPDF(t), 0o600); err != nil {
		t.Fatalf("write scan pdf: %v", err)
	}
	addRes, err := a.svc.AddBook(ctx, scanPath, service.AddOptions{Parser: "pdfium"})
	if err != nil {
		t.Fatalf("AddBook scan pdf: %v", err)
	}
	a.refreshAll()
	a.loadReaderBook(addRes.BookID, "", "")
	a.activateTab("reader")
	repaint(t, a, d)
	if !a.m.reader.LowText || !a.m.reader.OCRNeedsConfig || a.m.reader.OCRPluginName != "远端文档解析" {
		t.Fatalf("reader low-text OCR state mismatch: low=%v needs=%v plugin=%q", a.m.reader.LowText, a.m.reader.OCRNeedsConfig, a.m.reader.OCRPluginName)
	}
	if !hasSnapshotText(d, "待配置 · 前往配置") {
		t.Fatalf("reader guide missing 待配置 · 前往配置; got:\n%s", snapshotAllText(d))
	}
	scrollToHitLabel(t, a, d, "待配置 · 前往配置")
	repaint(t, a, d)
	if a.m.active != "settings" || a.m.settings.Category != "plugins" || a.m.settings.PluginConfig == nil || a.m.settings.PluginConfig.PluginID != "s2-remote" {
		t.Fatalf("low-text config jump failed: active=%q cat=%q pc=%+v", a.m.active, a.m.settings.Category, a.m.settings.PluginConfig)
	}

	// Unsaved secret entered under URL B must be cleared immediately when the URL is edited to another endpoint.
	s2ReplaceFieldText(t, a, d, "访问密钥", "", "unsaved-secret-for-b")
	if f := s2PluginField(a.m.settings.PluginConfig, "api_key"); f == nil || f.Secret != "unsaved-secret-for-b" {
		t.Fatalf("expected unsaved secret captured before URL change")
	}
	s2ReplaceFieldText(t, a, d, "服务地址", urlB, urlA)
	a.m.settings.PluginConfig.RefreshDerived()
	if f := s2PluginField(a.m.settings.PluginConfig, "api_key"); f == nil || f.Secret != "" || len(a.m.settings.PluginConfig.SecretInputs) != 0 {
		t.Fatalf("unsaved secret must be cleared when URL changes: field=%+v inputs=%+v", f, a.m.settings.PluginConfig.SecretInputs)
	}
}

func TestNeedsReviewInspectorDiffAndReject(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	ctx := context.Background()
	base, err := a.svc.Meta.GetAnchor(ctx, "anc-demo-1")
	if err != nil || base == nil {
		t.Fatalf("get seed anchor: %v", err)
	}
	anc := model.Anchor{
		AnchorID:         "anc-reject-1",
		BookID:           base.BookID,
		RevisionID:       base.RevisionID,
		SectionID:        "old-section",
		BlockID:          "old-block",
		Exact:            "原始旧摘录",
		Status:           model.AnchorNeedsReview,
		CandidateBlockID: "candidate-block",
		CandidateExact:   "候选新版摘录",
		MigrationNote:    "review",
		CreatedAt:        time.Now().UTC(),
	}
	if err := a.svc.Meta.SaveAnchor(ctx, &anc); err != nil {
		t.Fatalf("SaveAnchor: %v", err)
	}
	writeAnchorRecords(t, libDir, base.BookID, anc)

	a.inspectAnchor(anc.AnchorID)
	if a.m.inspector.OldExcerpt != anc.Exact || a.m.inspector.Excerpt != anc.CandidateExact {
		t.Fatalf("diff order wrong: old=%q new=%q", a.m.inspector.OldExcerpt, a.m.inspector.Excerpt)
	}

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()
	a.activateTab("wiki")
	a.inspectAnchor(anc.AnchorID)
	repaint(t, a, d)
	checkLayoutZero(t, d, "inspector-needs-review")
	if !hasSnapshotText(d, "- 原始旧摘录") || !hasSnapshotText(d, "+ 候选新版摘录") {
		t.Fatalf("expected red old / green new diff lines")
	}
	if !hasHitLabel(d, "确认新位置") || !hasHitLabel(d, "标记出处失效") {
		t.Fatalf("missing confirm/reject actions")
	}

	clickHitLabel(t, d, "标记出处失效")
	repaint(t, a, d)
	got, err := a.svc.Meta.GetAnchor(ctx, anc.AnchorID)
	if err != nil {
		t.Fatalf("GetAnchor after reject: %v", err)
	}
	if got.Status != model.AnchorOrphaned || got.CandidateExact != "" || got.CandidateBlockID != "" {
		t.Fatalf("reject did not mark anchor orphaned: %+v", got)
	}
	if a.m.inspector.Status != string(model.AnchorOrphaned) || !strings.Contains(a.m.status, "失锚") {
		t.Fatalf("reject did not refresh inspector/status: status=%q state=%q", a.m.status, a.m.inspector.Status)
	}

	a.m.inspector.Status = "future_state"
	repaint(t, a, d)
	if !hasSnapshotText(d, "未知状态 · future_state") {
		t.Fatalf("unknown anchor status must not render as active green")
	}
}

func TestWikiDirectorySkipsHiddenArchive(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	wikiDir := a.svc.Lib.WikiDir()
	archiveDir := filepath.Join(wikiDir, ".archive", "concepts")
	if err := os.MkdirAll(archiveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hiddenMD := "---\ntitle: 已归档页面\nslug: concepts/archived\npage_type: concept\n---\n\n## 归档\n\n不应出现在目录中。\n"
	if err := os.WriteFile(filepath.Join(archiveDir, "archived.md"), []byte(hiddenMD), 0o644); err != nil {
		t.Fatal(err)
	}

	a.loadWikiDirectory()
	if _, ok := a.m.wikiPages["concepts/archived"]; ok {
		t.Fatalf("hidden .archive page was loaded into wikiPages")
	}
	if _, ok := a.m.wikiPages["concepts/provenance"]; !ok {
		t.Fatalf("normal wiki page missing after directory load")
	}
	for _, it := range a.m.wiki.Items {
		if it.Slug == "concepts/archived" {
			t.Fatalf("hidden .archive page leaked into wiki directory items")
		}
	}
}

func TestSaveWikiSchemaPreservesPinnedPages(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	pinned := []string{"concepts/provenance", "index"}
	if err := library.SaveSchemaWiki(libDir, model.SchemaWikiConfig{
		Version:              1,
		RequireAnchorInClaim: true,
		MaxCardsPerPage:      24,
		EpistemicLabels:      []string{"原文明示"},
		StanceValues:         []string{"endorse"},
		PinnedPages:          pinned,
	}); err != nil {
		t.Fatalf("seed SaveSchemaWiki: %v", err)
	}
	a.reloadSchemaFromDisk("seeded")
	if len(a.m.settings.WikiPinnedPages) != len(pinned) {
		t.Fatalf("settings did not load pinned pages: %+v", a.m.settings.WikiPinnedPages)
	}

	a.saveWikiSchemaRules(model.SchemaWikiConfig{
		Version:              1,
		RequireAnchorInClaim: true,
		MaxCardsPerPage:      18,
		EpistemicLabels:      []string{"原文明示", "跨书归纳"},
		StanceValues:         []string{"endorse", "refute"},
	})
	saved, err := library.LoadSchemaWiki(filepath.Join(libDir, "schema", "wiki.toml"))
	if err != nil {
		t.Fatalf("LoadSchemaWiki: %v", err)
	}
	if saved.MaxCardsPerPage != 18 || len(saved.PinnedPages) != len(pinned) {
		t.Fatalf("schema save lost fields: %+v", saved)
	}
	for i := range pinned {
		if saved.PinnedPages[i] != pinned[i] {
			t.Fatalf("pinned pages overwritten: got %+v want %+v", saved.PinnedPages, pinned)
		}
	}
}

func TestWikiWritesRouteThroughKernelAndPreserveHumanOwnership(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	a.loadWikiDirectory()
	a.selectWikiPage("concepts/provenance")

	a.m.wiki.EditBody = "## 共识\n\n人工修订后的原典溯源说明 [^anc-demo-1]。\n"
	a.saveCurrentWikiEdit()
	pg, ok := a.m.wikiPages["concepts/provenance"]
	if !ok {
		t.Fatalf("saved wiki page missing after reload")
	}
	if pg.Frontmatter.SectionHashes["共识"] != "human" {
		t.Fatalf("saveCurrentWikiEdit did not mark section human: %+v", pg.Frontmatter.SectionHashes)
	}
	if !strings.Contains(pg.Body, "人工修订后的原典溯源说明") {
		t.Fatalf("edited body not persisted: %q", pg.Body)
	}
	before := map[string]string{}
	for k, v := range pg.Frontmatter.SectionHashes {
		before[k] = v
	}

	a.toggleCurrentWikiLock()
	pg, ok = a.m.wikiPages["concepts/provenance"]
	if !ok || !pg.Frontmatter.Locked {
		t.Fatalf("toggleCurrentWikiLock did not lock page: %+v", pg)
	}
	for k, v := range before {
		if pg.Frontmatter.SectionHashes[k] != v {
			t.Fatalf("lock toggle changed section ownership for %q: got %q want %q", k, pg.Frontmatter.SectionHashes[k], v)
		}
	}

	a.m.thread.ThreadID = "th-1"
	a.m.thread.Title = "原典溯源机制"
	a.saveMessageToWiki(views.ThreadMessage{ID: "m2", Text: "## 沉淀笔记\n\n问答沉淀内容。"})
	note, ok := a.m.wikiPages["thread-m2"]
	if !ok {
		t.Fatalf("thread note not added to wiki directory")
	}
	if !note.Frontmatter.Locked || note.Frontmatter.SectionHashes["沉淀笔记"] != "human" {
		t.Fatalf("thread note did not use kernel human note semantics: %+v", note.Frontmatter)
	}
}

func TestFocusTagKeysUniqueBeyondTenItems(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	tags := make([]string, 12)
	for i := range tags {
		tags[i] = fmt.Sprintf("主题%02d", i)
	}
	a.m.library.Books = []views.BookCard{{
		ID:       "b-many-tags",
		Title:    "多标签测试书",
		Author:   "测试作者",
		Format:   "MD",
		Sections: 2,
		Indexed:  true,
		Tags:     tags,
	}}
	a.m.active = "library"
	a.m.library.FilterOpen = true
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()
	repaint(t, a, d)

	seen := map[gfx.ID]string{}
	for _, hit := range d.Snapshot().Hits {
		if !strings.HasPrefix(hit.Label, "主题") {
			continue
		}
		if prev, ok := seen[hit.ID]; ok {
			t.Fatalf("duplicate hit ID for tag chips %q and %q", prev, hit.Label)
		}
		seen[hit.ID] = hit.Label
	}
	if len(seen) != len(tags) {
		t.Fatalf("expected %d unique tag chip hits, got %d (%v)", len(tags), len(seen), seen)
	}
}

func TestWaveS2SearchDiscoveryView(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// Seed an annotation so the annotation group has a local match.
	a.selectPassage(0, "")
	a.addAnnotation("原典溯源批注：核对逐字回投与出处")

	// Palette: non-matching query shows "全文发现" as the selected top row and opens search view.
	a.m.palette.Open = true
	a.m.palette.Query = "完全不存在的关键词xyz"
	a.m.palette.Selected = 0
	repaint(t, a, d)
	if !hasHitLabel(d, "全文发现: 完全不存在的关键词xyz") {
		t.Fatalf("expected top 全文发现 row in palette")
	}
	clickHitLabel(t, d, "全文发现: 完全不存在的关键词xyz")
	repaint(t, a, d)
	if a.m.active != "search" || a.m.search.Query != "完全不存在的关键词xyz" {
		t.Fatalf("palette search row should open search view, active=%q query=%q", a.m.active, a.m.search.Query)
	}
	checkLayoutZero(t, d, "search-empty")
	for _, chip := range []string{"AI 扩词", "全部", "原典段落", "Wiki", "书目", "问答与产出", "批注"} {
		if !hasHitLabel(d, chip) {
			t.Fatalf("search view missing filter/toggle chip %q", chip)
		}
	}
	if a.m.search.SearchExpand {
		t.Fatal("SearchExpand must default to false for instant offline lexical search")
	}

	// Verify AI 扩词 toggle wires SearchExpand into storage.SearchQuery{Expand: true}.
	origProv := a.svc.Provider
	a.svc.Provider = &wave4bFakeProvider{answer: `{"terms":["原典溯源"]}`}
	a.m.search.Query = "citation-fidelity"
	a.runSearch("citation-fidelity")
	for _, h := range a.m.search.Hits {
		if h.Kind == "passage" {
			t.Fatalf("did not expect offline lexical passage hit for unindexed English query, got %+v", h)
		}
	}
	repaint(t, a, d)
	clickHitLabel(t, d, "AI 扩词")
	repaint(t, a, d)
	if !a.m.search.SearchExpand {
		t.Fatal("expected SearchExpand=true after clicking AI 扩词")
	}
	sawExpandedPassage := false
	for _, h := range a.m.search.Hits {
		if h.Kind == "passage" {
			sawExpandedPassage = true
			break
		}
	}
	if !sawExpandedPassage {
		t.Fatalf("expected expanded passage hit when SearchExpand=true, got %+v", a.m.search.Hits)
	}
	clickHitLabel(t, d, "AI 扩词")
	repaint(t, a, d)
	if a.m.search.SearchExpand {
		t.Fatal("expected SearchExpand=false after toggling AI 扩词 off")
	}
	a.svc.Provider = origProv

	// Search through the search field / button.
	a.m.search.Query = "原典溯源"
	repaint(t, a, d)
	clickHitLabel(t, d, "搜索")
	repaint(t, a, d)
	repaint(t, a, d)
	if a.m.search.LastQuery != "原典溯源" {
		t.Fatalf("expected last query 原典溯源, got %q", a.m.search.LastQuery)
	}
	kinds := map[string]views.SearchHitItem{}
	for _, h := range a.m.search.Hits {
		if _, ok := kinds[h.Kind]; !ok {
			kinds[h.Kind] = h
		}
	}
	for _, want := range []string{"passage", "wiki", "thread", "output", "annotation"} {
		if _, ok := kinds[want]; !ok {
			t.Fatalf("expected %s hit for query 原典溯源, got hits=%+v", want, a.m.search.Hits)
		}
	}

	// Book local match.
	book := a.m.library.Books[0]
	a.runSearch(book.Title)
	bookHit, ok := false, false
	for _, h := range a.m.search.Hits {
		if h.Kind == "book" && h.BookID == book.ID {
			bookHit = true
			break
		}
	}
	ok = true
	if !bookHit || !ok {
		t.Fatalf("expected book local hit for title %q, got %+v", book.Title, a.m.search.Hits)
	}

	// Restore query and test filter chip click.
	a.m.search.Query = "原典溯源"
	a.runSearch("原典溯源")
	repaint(t, a, d)
	clickHitLabel(t, d, "Wiki")
	repaint(t, a, d)
	if a.m.search.Filter != "wiki" {
		t.Fatalf("expected filter=wiki after chip click, got %q", a.m.search.Filter)
	}
	clickHitLabel(t, d, "全部")
	repaint(t, a, d)
	if a.m.search.Filter != "all" {
		t.Fatalf("expected filter=all, got %q", a.m.search.Filter)
	}

	passage := kinds["passage"]
	if passage.BlockID == "" || passage.BookID == "" || passage.SectionID == "" {
		t.Fatalf("passage hit missing location fields: %+v", passage)
	}
	sameTitle := map[string]views.SearchHitItem{}
	for _, h := range a.m.search.Hits {
		if h.Kind == "passage" && h.Title == passage.Title {
			sameTitle[h.BlockID] = h
		}
	}
	historyBefore := len(a.m.navBack)
	scrollToHitLabel(t, a, d, passage.Title)
	repaint(t, a, d)
	openedHit, ok := sameTitle[a.m.reader.TargetBlockID]
	if !ok || a.m.active != "reader" || a.m.reader.BookID != openedHit.BookID || a.m.reader.SectionID != openedHit.SectionID {
		t.Fatalf("opening passage hit failed: active=%q book=%q sec=%q target=%q candidates=%+v", a.m.active, a.m.reader.BookID, a.m.reader.SectionID, a.m.reader.TargetBlockID, sameTitle)
	}
	if a.m.reader.SelectedPassage < 0 || a.m.reader.SelectedPassage >= len(a.m.reader.PassageBlocks) {
		t.Fatalf("invalid selected passage %d", a.m.reader.SelectedPassage)
	}
	matchedBlock := false
	for _, blk := range a.m.reader.PassageBlocks[a.m.reader.SelectedPassage].Blocks {
		if blk.BlockID == openedHit.BlockID || a.m.reader.PassageBlocks[a.m.reader.SelectedPassage].BlockID == openedHit.BlockID {
			matchedBlock = true
		}
	}
	if !matchedBlock {
		t.Fatalf("passage hit block %q not selected at passage %d", openedHit.BlockID, a.m.reader.SelectedPassage)
	}
	if len(a.m.navBack) <= historyBefore {
		t.Fatalf("expected opening search hit to record navigation history")
	}
	checkLayoutZero(t, d, "reader-from-search")
}

func TestWaveS2WikiBacklinksTOCAndTypes(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	wikiDir := a.svc.Lib.WikiDir()
	_ = os.MkdirAll(filepath.Join(wikiDir, "concepts"), 0o755)
	// Provenance links out to other; incoming links to provenance; source page is a source type.
	prov := "---\ntitle: 原典溯源\nslug: concepts/provenance\npage_type: concept\nlocked: false\n---\n\n## 共识\n\n知识处理引擎必须保证原典溯源可靠 [^anc-demo-1]，并参见 [[concepts/other]]。\n\n## 分歧\n\n不同学者对溯源边界存在分歧，需要逐字回投。\n\n## 延展\n\n跨书对比需保持立场归属清晰。\n"
	if err := os.WriteFile(filepath.Join(wikiDir, "concepts", "provenance.md"), []byte(prov), 0o644); err != nil {
		t.Fatal(err)
	}
	incoming := "---\ntitle: 引用溯源\nslug: concepts/incoming\npage_type: source\nlocked: false\n---\n\n参见 [[concepts/provenance]] 的定义。\n"
	if err := os.WriteFile(filepath.Join(wikiDir, "concepts", "incoming.md"), []byte(incoming), 0o644); err != nil {
		t.Fatal(err)
	}
	other := "---\ntitle: 相邻著作\nslug: concepts/other\npage_type: work\nlocked: false\n---\n\n另一部著作的条目。\n"
	if err := os.WriteFile(filepath.Join(wikiDir, "concepts", "other.md"), []byte(other), 0o644); err != nil {
		t.Fatal(err)
	}
	a.svc.Lib.PageTypes["argument"] = model.PageTypeSchema{
		Type:        "argument",
		TitlePrefix: "论证",
		Directory:   "arguments",
		Sections:    []string{"前提"},
	}
	a.refreshAll()

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	a.openWikiPage("concepts/provenance", false)
	repaint(t, a, d)
	checkLayoutZero(t, d, "wiki-reading-backlinks")

	incomingOK := false
	for _, s := range a.m.wiki.Incoming {
		if s == "concepts/incoming" {
			incomingOK = true
		}
		if s == "concepts/other" {
			t.Fatalf("outgoing link leaked into incoming: %+v", a.m.wiki.Incoming)
		}
	}
	if !incomingOK {
		t.Fatalf("expected true incoming backlink concepts/incoming, got %+v", a.m.wiki.Incoming)
	}
	outgoingOK := false
	for _, s := range a.m.wiki.Outgoing {
		if s == "concepts/other" {
			outgoingOK = true
		}
	}
	if !outgoingOK {
		t.Fatalf("expected outgoing link concepts/other, got %+v", a.m.wiki.Outgoing)
	}
	if !hasSnapshotText(d, "入链 · 引用本页") || !hasSnapshotText(d, "出链 · 本页提及") {
		t.Fatalf("expected distinct incoming/outgoing backlink section labels")
	}

	// TOC jump to the second H2.
	if !hasHitLabel(d, "目录 · 分歧") {
		t.Fatalf("expected TOC button for second heading")
	}
	clickHitLabel(t, d, "目录 · 分歧")
	repaint(t, a, d)
	if a.m.wiki.TOCJumpPending || a.m.wiki.LastTOCJumpY <= 0 {
		t.Fatalf("TOC jump did not scroll to heading: pending=%v y=%v", a.m.wiki.TOCJumpPending, a.m.wiki.LastTOCJumpY)
	}

	// Type filters include work/source and dynamic custom schema types via Select dropdown.
	a.m.wiki.TypeFilter = "work"
	repaint(t, a, d)
	if !hasSnapshotText(d, "著作") || !hasSnapshotText(d, "相邻著作") {
		t.Fatalf("expected work type filter 著作 to narrow list to 相邻著作")
	}
	a.m.wiki.TypeFilter = "source"
	repaint(t, a, d)
	if !hasSnapshotText(d, "来源") || !hasSnapshotText(d, "引用溯源") {
		t.Fatalf("expected source type filter 来源 to narrow list to 引用溯源")
	}
	a.m.wiki.TypeFilter = "argument"
	repaint(t, a, d)
	if !hasSnapshotText(d, "论证") {
		t.Fatalf("expected custom type filter label 论证")
	}
	a.m.wiki.TypeFilter = "all"
	repaint(t, a, d)

	// Clicking incoming link navigates to that page.
	scrollToHitLabel(t, a, d, "[[ concepts/incoming ]]")
	repaint(t, a, d)
	if a.m.wiki.Slug != "concepts/incoming" {
		t.Fatalf("clicking incoming backlink did not open target page, got %q", a.m.wiki.Slug)
	}

	// Reader inspector backlinks: cite from provenance shows up for section anchor and opens wiki.
	ctx := context.Background()
	base, err := a.svc.Meta.GetAnchor(ctx, "anc-demo-1")
	if err != nil || base == nil {
		t.Fatalf("get seed anchor: %v", err)
	}
	a.openReaderAt(base.BookID, base.SectionID, "", base.BlockID, true)
	a.m.inspector.Open = true
	a.m.inspector.Tab = "backlinks"
	repaint(t, a, d)
	backlinkFound := false
	for _, bl := range a.m.inspector.Backlinks {
		if bl.Slug == "concepts/provenance" {
			backlinkFound = true
		}
	}
	if !backlinkFound {
		t.Fatalf("expected reader inspector backlink to concepts/provenance, got %+v", a.m.inspector.Backlinks)
	}
	checkLayoutZero(t, d, "reader-inspector-backlinks")
	clickHitLabel(t, d, "打开 Wiki")
	repaint(t, a, d)
	if a.m.active != "wiki" || a.m.wiki.Slug != "concepts/provenance" {
		t.Fatalf("inspector backlink click did not open wiki page, active=%q slug=%q", a.m.active, a.m.wiki.Slug)
	}
}

func TestWaveS2ReaderErgonomics(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	t.Setenv("HOME", filepath.Dir(libDir))
	bookPath := filepath.Join(filepath.Dir(libDir), "footnotes.md")
	body := "# 第一章 溯源\n\n知识处理引擎必须保证原典溯源可靠。\n\n第二段讨论知识传承与脚注引用[^1]。\n\n[^1]: 脚注内容：逐字回投检查。\n\n# 第二章 综合\n\n第一段综合不同学者对知识问题的立场。\n\n第二段继续讨论知识锚定与分歧。\n"
	if err := os.WriteFile(bookPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	res, err := a.svc.AddBook(ctx, bookPath, service.AddOptions{Title: "脚注之书"})
	if err != nil {
		t.Fatalf("AddBook footnotes: %v", err)
	}
	a.refreshAll()
	bookID := res.BookID
	secs, _ := a.svc.Meta.ListSections(ctx, bookID, res.RevisionID)
	if len(secs) < 2 {
		t.Fatalf("expected >=2 sections in footnote book, got %d", len(secs))
	}
	blks0, _ := a.svc.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
	_, metas0 := normalizeReaderPassagesWithMeta(blks0)
	fns, _ := a.svc.Meta.ListSectionFootnotes(ctx, secs[0].SectionID)
	if len(fns) != 1 {
		t.Fatalf("expected 1 footnote in section 0, got %+v", fns)
	}
	if len(metas0) < 2 {
		t.Fatalf("expected >=2 passages in section 0, got %d blocks=%+v", len(metas0), blks0)
	}

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	a.openReaderAt(bookID, secs[0].SectionID, "", "", true)
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-footnotes")
	if len(a.m.reader.Footnotes) != 1 || !strings.Contains(a.m.reader.Footnotes[0].Text, "脚注内容") {
		t.Fatalf("expected loaded chapter footnote, got %+v", a.m.reader.Footnotes)
	}
	if !hasSnapshotText(d, "本章脚注 (1)") || !strings.Contains(a.m.reader.Footnotes[0].Text, "脚注内容") {
		t.Fatalf("expected footnote panel rendered with footnote text")
	}
	if !hasHitLabel(d, "[1]") {
		t.Fatalf("expected clickable inline footnote marker [1] in reader")
	}
	clickHitLabel(t, d, "[1]")
	repaint(t, a, d)
	if a.m.reader.HighlightFootnoteID != a.m.reader.Footnotes[0].BlockID || a.m.reader.FootnotesCollapsed {
		t.Fatalf("clicking [1] did not highlight footnote: id=%q collapsed=%v", a.m.reader.HighlightFootnoteID, a.m.reader.FootnotesCollapsed)
	}

	// Exact BlockID target + scroll-into-view request.
	target := metas0[1]
	a.openReaderAt(bookID, secs[0].SectionID, "", target.BlockID, true)
	if a.m.reader.TargetBlockID != target.BlockID || a.m.reader.SelectedPassage != 1 || a.m.reader.ScrollPassage != 1 || !a.m.reader.ScrollToPassage {
		t.Fatalf("target block did not map to exact passage: target=%q selected=%d scroll=%d pending=%v", a.m.reader.TargetBlockID, a.m.reader.SelectedPassage, a.m.reader.ScrollPassage, a.m.reader.ScrollToPassage)
	}
	repaint(t, a, d)
	if a.m.reader.ScrollToPassage {
		t.Fatalf("expected ScrollToPassage one-shot flag to be consumed")
	}
	checkLayoutZero(t, d, "reader-target-block")

	// Footnote BlockID target highlights footnote rather than a body passage.
	a.openReaderAt(bookID, secs[0].SectionID, "", fns[0].BlockID, true)
	if a.m.reader.HighlightFootnoteID != fns[0].BlockID || a.m.reader.FootnotesCollapsed {
		t.Fatalf("footnote target block not highlighted: highlight=%q collapsed=%v", a.m.reader.HighlightFootnoteID, a.m.reader.FootnotesCollapsed)
	}
	repaint(t, a, d)

	// In-chapter find bar.
	matches := views.ReaderFindMatches(a.m.reader.Passages, "知识")
	if len(matches) < 2 {
		t.Fatalf("expected >=2 matches for 知识, got %v passages=%+v", matches, a.m.reader.Passages)
	}
	a.m.reader.FindQuery = "知识"
	repaint(t, a, d)
	clickHitLabel(t, d, "下一处")
	repaint(t, a, d)
	if a.m.reader.SelectedPassage != matches[1] {
		t.Fatalf("next match should select passage %d, got %d", matches[1], a.m.reader.SelectedPassage)
	}

	// Prev/next chapter buttons.
	a.openReaderAt(bookID, secs[0].SectionID, "", "", true)
	repaint(t, a, d)
	clickHitLabel(t, d, "下一章")
	repaint(t, a, d)
	if a.m.reader.SectionID != secs[1].SectionID {
		t.Fatalf("下一章 did not advance to second section, got %q want %q", a.m.reader.SectionID, secs[1].SectionID)
	}
	clickHitLabel(t, d, "上一章")
	repaint(t, a, d)
	if a.m.reader.SectionID != secs[0].SectionID {
		t.Fatalf("上一章 did not return to first section, got %q", a.m.reader.SectionID)
	}

	// Persisted reading position per book resumes on reopen.
	a.openReaderAt(bookID, secs[1].SectionID, "", "", true)
	repaint(t, a, d)
	if len(a.m.reader.Passages) >= 2 {
		a.jumpToReaderPassage(1)
	} else {
		a.jumpToReaderPassage(0)
	}
	wantSeq := a.m.reader.SelectedPassage
	ds, err := library.LoadDesktopState(a.m.statePath)
	if err != nil {
		t.Fatalf("LoadDesktopState: %v", err)
	}
	pos, ok := ds.BookReadingPos[bookID]
	if !ok || pos.SectionID != secs[1].SectionID || pos.Seq != wantSeq {
		t.Fatalf("reading position not persisted: %+v (ok=%v) want sec=%q seq=%d", pos, ok, secs[1].SectionID, wantSeq)
	}
	a.m.reader.BookID = ""
	a.loadReaderBook(bookID, "", "")
	if a.m.reader.SectionID != secs[1].SectionID || a.m.reader.ScrollPassage != wantSeq {
		t.Fatalf("reading position not resumed: sec=%q scroll=%d want sec=%q seq=%d", a.m.reader.SectionID, a.m.reader.ScrollPassage, secs[1].SectionID, wantSeq)
	}
	repaint(t, a, d)

	// Global back/forward history via shortcuts and top bar buttons.
	a.m.navBack = nil
	a.m.navForward = nil
	a.setActiveTab("library")
	repaint(t, a, d)
	a.openReaderAt(bookID, secs[0].SectionID, "", "", true)
	repaint(t, a, d)
	a.openReaderAt(bookID, secs[1].SectionID, "", "", true)
	repaint(t, a, d)
	if len(a.m.navBack) < 2 {
		t.Fatalf("expected navigation history entries, got %d", len(a.m.navBack))
	}
	_, _ = d.ShortcutChord(v.Primary, '[')
	repaint(t, a, d)
	if a.m.active != "reader" || a.m.reader.SectionID != secs[0].SectionID {
		t.Fatalf("Cmd/Ctrl+[ did not go back to first section: active=%q sec=%q", a.m.active, a.m.reader.SectionID)
	}
	_, _ = d.ShortcutChord(v.Primary, '[')
	repaint(t, a, d)
	if a.m.active != "library" {
		t.Fatalf("second Cmd/Ctrl+[ did not return to library: active=%q", a.m.active)
	}
	if !hasHitLabel(d, "→") {
		t.Fatalf("expected top bar forward nav button")
	}
	clickHitLabel(t, d, "→")
	repaint(t, a, d)
	if a.m.active != "reader" || a.m.reader.SectionID != secs[0].SectionID {
		t.Fatalf("top-bar forward did not restore reader section: active=%q sec=%q", a.m.active, a.m.reader.SectionID)
	}
	_, _ = d.ShortcutChord(v.Primary, ']')
	repaint(t, a, d)
	if a.m.active != "reader" || a.m.reader.SectionID != secs[1].SectionID {
		t.Fatalf("Cmd/Ctrl+] did not go forward to second section: active=%q sec=%q", a.m.active, a.m.reader.SectionID)
	}
}

func TestWaveS2LibraryDossierShelvesAndHealthReview(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	ctx := context.Background()
	bookPath := filepath.Join(filepath.Dir(libDir), "extra.md")
	extraBody := "# 第一章 伦理\n\n伦理判断需要区分规则与德性。\n\n# 第二章 制度\n\n制度设计需要制衡与责任。\n"
	if err := os.WriteFile(bookPath, []byte(extraBody), 0o644); err != nil {
		t.Fatal(err)
	}
	extra, err := a.svc.AddBook(ctx, bookPath, service.AddOptions{Title: "伦理学导论"})
	if err != nil {
		t.Fatalf("AddBook extra: %v", err)
	}
	a.refreshAll()

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// Library uses real ListBookStats coverage instead of fake binary percent.
	a.setActiveTab("library")
	a.m.library.ViewMode = "shelf"
	a.m.library.FocusBarCollapsed = false
	a.m.library.ClassBookID = ""
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-stats")
	stats, err := a.svc.ListBookStats(ctx)
	if err != nil {
		t.Fatalf("ListBookStats: %v", err)
	}
	card := wave4bFindBookCard(a.m.library.Books, extra.BookID)
	if card == nil || card.Sections != stats[extra.BookID].SectionCount || card.CardCount != stats[extra.BookID].CardCount {
		t.Fatalf("library card stats mismatch: card=%+v stats=%+v", card, stats[extra.BookID])
	}
	cov := views.FormatBookCoverageText(card.CardCount, card.Sections)
	if !hasSnapshotText(d, cov) {
		t.Fatalf("expected real extraction coverage %q on library view", cov)
	}

	// Focus bar collapse / expand (revealed via topbar 筛选 toggle).
	clickHitLabel(t, d, "筛选")
	repaint(t, a, d)
	if !hasHitLabel(d, "收起筛选") {
		t.Fatalf("expected 收起筛选 toggle")
	}
	clickHitLabel(t, d, "收起筛选")
	repaint(t, a, d)
	if !a.m.library.FocusBarCollapsed || hasHitLabel(d, "未分类") {
		t.Fatalf("focus bar collapse failed: collapsed=%v", a.m.library.FocusBarCollapsed)
	}
	clickHitLabel(t, d, "展开筛选")
	repaint(t, a, d)
	if a.m.library.FocusBarCollapsed || !hasHitLabel(d, "未分类") {
		t.Fatalf("focus bar expand failed")
	}

	// Shelf CRUD via UI.
	clickHitLabel(t, d, "新建书架")
	repaint(t, a, d)
	a.m.library.ShelfName = "伦理学书架"
	a.m.library.ShelfTagsAll = "伦理"
	a.m.library.ShelfProfiles = model.ProfileAcademic
	repaint(t, a, d)
	scrollToHitLabel(t, a, d, "保存书架")
	repaint(t, a, d)
	if len(a.m.library.Shelves) != 1 || a.m.library.Shelves[0].Name != "伦理学书架" {
		t.Fatalf("shelf create failed: %+v", a.m.library.Shelves)
	}
	tax, err := library.LoadCurationTaxonomy(filepath.Join(libDir, "curation"))
	if err != nil || len(tax.Shelves) != 1 || tax.Shelves[0].Name != "伦理学书架" {
		t.Fatalf("shelf not persisted: %+v err=%v", tax, err)
	}
	// Open editor, edit existing shelf, save.
	scrollToHitLabel(t, a, d, "新建书架")
	repaint(t, a, d)
	var shelfEditHit gfx.Hit
	var foundShelfEdit bool
	for _, h := range d.Snapshot().Hits {
		if h.Label == "编辑" && !h.ID.IsZero() {
			shelfEditHit = h
			foundShelfEdit = true
			break
		}
	}
	if !foundShelfEdit {
		t.Fatalf("shelf 编辑 button not found, hits=%v", hitLabels(d))
	}
	_ = d.Click(shelfEditHit.Bounds.X+shelfEditHit.Bounds.Width*0.5, shelfEditHit.Bounds.Y+shelfEditHit.Bounds.Height*0.5)
	repaint(t, a, d)
	a.m.library.ShelfName = "德性伦理学"
	repaint(t, a, d)
	scrollToHitLabel(t, a, d, "保存书架")
	repaint(t, a, d)
	if len(a.m.library.Shelves) != 1 || a.m.library.Shelves[0].Name != "德性伦理学" {
		t.Fatalf("shelf edit failed: %+v", a.m.library.Shelves)
	}
	// Delete shelf.
	scrollToHitLabel(t, a, d, "新建书架")
	repaint(t, a, d)
	scrollToHitLabel(t, a, d, "删除")
	repaint(t, a, d)
	if len(a.m.library.Shelves) != 0 {
		t.Fatalf("shelf delete failed: %+v", a.m.library.Shelves)
	}

	// Book dossier fields: edit title/author/workID/indexOnly and persist.
	a.selectLibraryBook(extra.BookID)
	repaint(t, a, d)
	checkLayoutZero(t, d, "library-dossier")
	if !hasSnapshotText(d, "编辑书籍信息") {
		t.Fatalf("expected book dossier editor")
	}
	if a.m.library.ClassTitle == "" || a.m.library.ClassAuthor != "" || a.m.library.ClassWorkID != "" {
		// author/workID may be empty; only ClassTitle must reflect card.
		if a.m.library.ClassTitle == "" {
			t.Fatalf("dossier did not load title: %+v", a.m.library)
		}
	}
	a.m.library.ClassTitle = "伦理学与德性"
	a.m.library.ClassAuthor = "亚里士多德"
	a.m.library.ClassWorkID = "work-ethics"
	a.m.library.ClassIndexOnly = true
	repaint(t, a, d)
	scrollToHitLabel(t, a, d, "保存分类")
	repaint(t, a, d)
	card = wave4bFindBookCard(a.m.library.Books, extra.BookID)
	if card == nil || card.Title != "伦理学与德性" || card.Author != "亚里士多德" || card.WorkID != "work-ethics" || !card.IndexOnly {
		t.Fatalf("dossier save not reflected in card: %+v", card)
	}
	// Toggle IndexOnly off with metadata present.
	a.selectLibraryBook(extra.BookID)
	a.m.library.ClassIndexOnly = false
	repaint(t, a, d)
	scrollToHitLabel(t, a, d, "保存分类")
	repaint(t, a, d)
	card = wave4bFindBookCard(a.m.library.Books, extra.BookID)
	if card == nil || card.IndexOnly {
		t.Fatalf("IndexOnly toggle off failed: %+v", card)
	}

	// Manual reparse button (inside collapsible 更多档案选项 in standard mode).
	a.selectLibraryBook(extra.BookID)
	repaint(t, a, d)
	if hasHitLabel(d, "▸ 更多档案选项") {
		scrollToHitLabel(t, a, d, "▸ 更多档案选项")
		repaint(t, a, d)
	}
	scrollToHitLabel(t, a, d, "重新识别章节结构")
	repaint(t, a, d)
	if !strings.Contains(a.m.library.ClassStatus, "重新解析") {
		t.Fatalf("reparse status not updated: %q", a.m.library.ClassStatus)
	}

	// Delete book with inline confirmation.
	a.selectLibraryBook(extra.BookID)
	repaint(t, a, d)
	scrollToHitLabel(t, a, d, "删除书籍")
	repaint(t, a, d)
	if !hasSnapshotText(d, "确认删除此书及其索引？") {
		t.Fatalf("expected inline delete confirmation")
	}
	scrollToHitLabel(t, a, d, "确认删除")
	repaint(t, a, d)
	if wave4bFindBookCard(a.m.library.Books, extra.BookID) != nil {
		t.Fatalf("book still present after confirmed delete")
	}
	if list, _ := a.svc.Meta.ListBooks(ctx); len(list) != 1 {
		t.Fatalf("expected 1 book after delete, got %d", len(list))
	}

	// Health: lint issue with BOTH Slug and Anchor renders both actions.
	seedList, _ := a.svc.Meta.ListBooks(ctx)
	seedID := ""
	if len(seedList) > 0 {
		seedID = seedList[0].BookID
	}
	base, err := a.svc.Meta.GetAnchor(ctx, "anc-demo-1")
	if err != nil || base == nil {
		t.Fatalf("get seed anchor: %v", err)
	}
	a.m.health.LintIssues = []views.LintIssueItem{{
		Kind:    "needs_review",
		Target:  "concepts/provenance",
		Message: "同时定位 Wiki 与引文",
		Slug:    "concepts/provenance",
		Anchor:  "anc-demo-1",
	}}
	a.activateTab("health")
	repaint(t, a, d)
	checkLayoutZero(t, d, "health-lint-dual")
	if !hasHitLabel(d, "打开 Wiki") || !hasHitLabel(d, "核对引文") {
		t.Fatalf("lint issue with Slug+Anchor must render both actions")
	}
	a.m.health.LintIssues = nil

	// Needs-review review queue: jump, accept, reject.
	mkReview := func(id, candBlock, candExact string) model.Anchor {
		return model.Anchor{
			AnchorID:         id,
			BookID:           base.BookID,
			RevisionID:       base.RevisionID,
			SectionID:        "old-section",
			BlockID:          "old-block",
			Exact:            "旧摘录",
			Status:           model.AnchorNeedsReview,
			CandidateBlockID: candBlock,
			CandidateExact:   candExact,
			MigrationNote:    "review",
			CreatedAt:        time.Now().UTC(),
		}
	}
	candBlock := base.BlockID
	if blks, err := a.svc.Meta.ListSectionBlocks(ctx, base.SectionID); err == nil {
		for _, b := range blks {
			if strings.Contains(b.RawText, base.Exact) {
				candBlock = b.BlockID
				break
			}
		}
	}
	reviewA := mkReview("anc-s2-review-a", candBlock, base.Exact)
	if err := a.svc.Meta.SaveAnchor(ctx, &reviewA); err != nil {
		t.Fatalf("SaveAnchor reviewA: %v", err)
	}
	writeAnchorRecords(t, libDir, base.BookID, reviewA)
	a.m.health.ReviewItems = nil
	a.m.health.CurationItems = nil
	a.m.active = "library"
	repaint(t, a, d)
	a.activateTab("health")
	repaint(t, a, d)
	if len(a.m.health.ReviewItems) != 1 || a.m.health.ReviewItems[0].AnchorID != reviewA.AnchorID {
		t.Fatalf("review queue not populated: %+v", a.m.health.ReviewItems)
	}
	checkLayoutZero(t, d, "health-review-queue")
	if !hasHitLabel(d, "接受") || !hasHitLabel(d, "拒绝") || !hasHitLabel(d, "跳转精读") {
		t.Fatalf("review queue missing actions")
	}
	scrollToHitLabel(t, a, d, "跳转精读")
	repaint(t, a, d)
	if a.m.active != "reader" || a.m.reader.BookID != base.BookID || a.m.reader.TargetBlockID != candBlock {
		t.Fatalf("review jump did not open reader at candidate block: active=%q book=%q target=%q want=%q", a.m.active, a.m.reader.BookID, a.m.reader.TargetBlockID, candBlock)
	}
	a.activateTab("health")
	repaint(t, a, d)
	if len(a.m.health.ReviewItems) != 1 {
		t.Fatalf("review item should remain until resolved: %+v", a.m.health.ReviewItems)
	}
	scrollToHitLabel(t, a, d, "接受")
	repaint(t, a, d)
	gotA, err := a.svc.Meta.GetAnchor(ctx, reviewA.AnchorID)
	if err != nil || gotA.Status != model.AnchorActive {
		t.Fatalf("accept action did not activate anchor: %+v err=%v status=%q", gotA, err, a.m.status)
	}
	if len(a.m.health.ReviewItems) != 0 {
		t.Fatalf("accepted item should leave review queue: %+v", a.m.health.ReviewItems)
	}

	reviewB := mkReview("anc-s2-review-b", strings.Repeat("x", 4), "candidate")
	if err := a.svc.Meta.SaveAnchor(ctx, &reviewB); err != nil {
		t.Fatalf("SaveAnchor reviewB: %v", err)
	}
	writeAnchorRecords(t, libDir, base.BookID, reviewB)
	a.m.health.ReviewItems = nil
	a.refreshHealthQueues()
	a.activateTab("health")
	a.m.active = "health"
	repaint(t, a, d)
	if len(a.m.health.ReviewItems) != 1 {
		t.Fatalf("second review item not queued: %+v", a.m.health.ReviewItems)
	}
	scrollToHitLabel(t, a, d, "拒绝")
	repaint(t, a, d)
	gotB, err := a.svc.Meta.GetAnchor(ctx, reviewB.AnchorID)
	if err != nil || gotB.Status != model.AnchorOrphaned {
		t.Fatalf("reject action did not orphan anchor: %+v err=%v", gotB, err)
	}
	a.m.health.LintIssues = nil

	// Curation merge/alias review list.
	if err := a.svc.AddCurationMerge(ctx, "原典溯源", "出处校验"); err != nil {
		t.Fatalf("AddCurationMerge: %v", err)
	}
	a.refreshCurationItems(a.svc.Lib)
	repaint(t, a, d)
	checkLayoutZero(t, d, "health-curation")
	if !hasSnapshotText(d, "概念别名与合并规则") || !hasSnapshotText(d, "强制合并为同一概念") || len(a.m.health.CurationItems) == 0 {
		t.Fatalf("expected curation review list with force_merge rule, got %+v", a.m.health.CurationItems)
	}
	_ = seedID
}
