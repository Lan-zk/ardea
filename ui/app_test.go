package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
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
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")
	t.Setenv("OPENAI_API_KEY", "sk-secret-must-not-leak")

	root := t.TempDir()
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

	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, svc.Provider, svc.Budget)
	a := NewApp(svc, eng)
	a.m.statePath = filepath.Join(root, "desktop.json")
	t.Cleanup(func() { _ = a.Close() })
	return a, libDir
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
	d.Frame()
	checkLayoutZero(t, d, "library-shelf")

	a.m.library.ViewMode = "list"
	d.Frame()
	checkLayoutZero(t, d, "library-list")

	// 2. Wiki + Right Companion Inspector (source mode)
	a.m.active = "wiki"
	d.Frame()
	checkLayoutZero(t, d, "wiki")

	a.inspectAnchor("anc-demo-1")
	d.Frame()
	checkLayoutZero(t, d, "wiki-with-inspector")
	if !a.m.inspector.Open || a.m.inspector.AnchorID != "anc-demo-1" {
		t.Fatalf("expected inspector open on anc-demo-1, got %+v", a.m.inspector)
	}
	a.m.inspector.Open = false

	// 3. Knowledge Map + merges.yaml curation
	a.m.mapState.Nodes = []views.MapNode{
		{Slug: "concepts/provenance", Title: "原典溯源", PageType: "concept", X: -120, Y: 0, Radius: 14, Degree: 2, Active: true, AnchorRatio: 1.0},
		{Slug: "concepts/synthesis", Title: "跨书综合", PageType: "topic", X: 140, Y: 40, Radius: 14, Degree: 1, Active: false, AnchorRatio: 0.8},
	}
	a.m.mapState.Edges = []views.MapEdge{{From: "concepts/provenance", To: "concepts/synthesis", Weight: 1}}
	a.m.mapState.SelectedSlug = "concepts/provenance"
	a.m.active = "map"
	d.Frame()
	checkLayoutZero(t, d, "map")

	a.addMergeRule("concepts/provenance", "出处校验")
	mergesRaw, err := os.ReadFile(filepath.Join(libDir, "curation", "merges.yaml"))
	if err != nil || !strings.Contains(string(mergesRaw), "出处校验: concepts/provenance") {
		t.Fatalf("expected merges.yaml to record alias, got err=%v raw=%q", err, string(mergesRaw))
	}

	// 4. Outputs Studio (PPT + MD + Export)
	a.m.active = "outputs"
	a.m.outputs.SelectedID = "out-ppt"
	d.Frame()
	checkLayoutZero(t, d, "outputs-ppt")
	a.exportOutputDoc(a.m.outputs.Items[0])
	if _, err := os.Stat(filepath.Join(libDir, "export", "outputs", "out-ppt.md")); err != nil {
		t.Fatalf("expected exported output file: %v", err)
	}
	a.m.outputs.SelectedID = "out-md"
	d.Frame()
	checkLayoutZero(t, d, "outputs-md")

	// 5. Health Diagnostics
	a.m.active = "health"
	d.Frame()
	checkLayoutZero(t, d, "health")

	// 6. Reader + Inspector (backlinks / annotations)
	a.m.active = "reader"
	a.m.inspector.Open = true
	a.m.inspector.Tab = "annotations"
	d.Frame()
	checkLayoutZero(t, d, "reader-with-inspector")
	a.m.inspector.Open = false
	if a.m.reader.Window != 2 {
		t.Fatalf("expected reader window 2, got %d", a.m.reader.Window)
	}

	// 7. Thread Q&A
	a.m.active = "thread"
	d.Frame()
	checkLayoutZero(t, d, "thread")

	// 8. Onboarding (Steps 1, 2, 3)
	a.m.active = "onboarding"
	for step := 1; step <= 3; step++ {
		a.m.onboarding.Step = step
		d.Frame()
		checkLayoutZero(t, d, "onboarding")
	}

	// 9. Settings (all 7 categories + dark mode + prefs persistence + no key leak)
	a.m.active = "settings"
	for _, cat := range []string{"general", "models", "build", "schema", "plugins", "outputs", "api"} {
		a.m.settings.Category = cat
		d.Frame()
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
	a.m.settings.EmbedProvider = "openai"
	a.m.settings.EmbedModel = "text-embedding-3-small"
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
	d.Frame()
	if !a.m.palette.Open {
		t.Fatalf("expected palette to open on Primary+K")
	}
	checkLayoutZero(t, d, "palette-open")
	_ = d.Key(gfx.KeyEscape, 0)
	d.Frame()
	if a.m.palette.Open {
		t.Fatalf("expected palette to close on Escape")
	}
}

func BenchmarkWarmMap(b *testing.B) {
	b.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")
	dir := b.TempDir()
	_, _ = library.Init(dir)
	svc, err := service.Open(dir)
	if err != nil {
		b.Fatalf("service.Open: %v", err)
	}
	defer svc.Close()
	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, svc.Provider, svc.Budget)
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
	d.Frame()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d.Frame()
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
	a.m.library.Books = []views.BookCard{
		{ID: "b-mill", Title: "论自由", Author: "约翰·密尔", Format: "EPUB", Sections: 12, WikiCount: 8, Indexed: true},
		{ID: "b-aug", Title: "上帝之城", Author: "奥古斯丁", Format: "PDF", Sections: 22, WikiCount: 11, Indexed: true},
		{ID: "b-ari", Title: "尼各马可伦理学", Author: "亚里士多德", Format: "EPUB", Sections: 10, WikiCount: 9, Indexed: true},
		{ID: "b-hay", Title: "通往奴役之路", Author: "哈耶克", Format: "PDF", Sections: 15, WikiCount: 7, Indexed: true},
		{ID: "b-say", Title: "失落的学艺", Author: "多萝西·塞耶斯", Format: "MD", Sections: 4, WikiCount: 0, Indexed: false},
	}
	a.m.wiki.Items = append(a.m.wiki.Items,
		views.WikiItem{Slug: "topics/politics", Title: "政治哲学与制度", PageType: "topic", CiteCount: 5},
		views.WikiItem{Slug: "people/augustine", Title: "奥古斯丁 (希波)", PageType: "person", CiteCount: 4},
		views.WikiItem{Slug: "places/athens", Title: "雅典城邦 (Polis)", PageType: "place", CiteCount: 3},
	)
	a.m.wiki.Paragraphs = []views.WikiParagraph{
		{Kind: "consensus", Heading: "密尔 · 伤害原则", Text: "密尔提出“伤害原则”，主张群体或国家干涉个人行动的唯一正当理由是防止对他人的危害。", Cites: []string{"anc-demo-1"}},
		{Kind: "neutral", Heading: "跨书归纳", Text: "四部经典存在鲜明张力：密尔与哈耶克聚焦外部免于强制；亚里士多德强调城邦立法须培育公民德性；奥古斯丁指出无恩典扶持的意志仍受制于骄傲的引力。", Cites: []string{"anc-demo-1"}},
		{Kind: "contrast", Heading: "库中空白提示", Text: "当前书库尚未收录卢梭《社会契约论》原典，公意概念仅作间接引用。", Cites: nil},
	}
	a.m.wiki.Locked = true
	a.m.mapState.Nodes = []views.MapNode{
		{Slug: "concepts/provenance", Title: "自由、强制与自治边界", PageType: "concept", X: 0, Y: 0, Radius: 14, Degree: 4, Active: true},
		{Slug: "topics/politics", Title: "政治哲学与制度", PageType: "topic", X: -200, Y: -100, Radius: 14, Degree: 3, Active: true},
		{Slug: "people/augustine", Title: "奥古斯丁 (希波)", PageType: "person", X: 180, Y: 90, Radius: 14, Degree: 2, Active: true},
		{Slug: "concepts/trivium", Title: "古典三艺与语法阶段", PageType: "concept", X: -180, Y: 100, Radius: 14, Degree: 1, Active: false},
	}
	a.m.mapState.Edges = []views.MapEdge{
		{From: "topics/politics", To: "concepts/provenance", Weight: 1},
		{From: "concepts/provenance", To: "people/augustine", Weight: 1},
		{From: "concepts/provenance", To: "concepts/trivium", Weight: 1},
	}
	a.m.mapState.SelectedSlug = "concepts/trivium"

	sess, err := headless.Open(a.Config(), nil, headless.Options{})
	if err != nil {
		t.Fatalf("headless.Open: %v", err)
	}
	defer sess.Close()

	shot := func(name string) {
		t.Helper()
		a.wake.Invalidate()
		sess.Driver().Frame()
		a.wake.Invalidate()
		sess.Driver().Frame()
		p := filepath.Join(outDir, name)
		if err := sess.Screenshot(p); err != nil {
			t.Fatalf("Screenshot %s: %v", name, err)
		}
		checkLayoutZero(t, sess.Driver(), name)
	}

	a.activateTab("library")
	shot("v2-library.png")

	a.activateTab("wiki")
	a.inspectAnchor("anc-demo-1")
	a.m.inspector.Status = "needs_review"
	a.m.inspector.OldExcerpt = "人的意志若没有白白的恩典扶持，虽保有形式上的选择能力，却难以摆脱自爱与骄傲的引力。"
	a.m.inspector.Excerpt = "人的意志若没有白白的恩典扶持，虽保有形式上的选择能力；真正的自由是更新后的自由。"
	shot("v2-wiki.png")
	a.m.inspector.Open = false

	a.activateTab("map")
	shot("v2-map.png")

	a.activateTab("thread")
	a.m.inspector.Open = true
	a.m.inspector.Status = "active"
	shot("v2-thread.png")

	a.activateTab("outputs")
	a.m.outputs.SelectedID = "out-ppt"
	shot("v2-outputs.png")
	a.m.inspector.Open = false

	a.activateTab("settings")
	a.m.settings.Category = "models"
	shot("v2-settings.png")

	a.activateTab("onboarding")
	a.m.onboarding.Step = 1
	shot("v2-onboarding.png")

	a.activateTab("library")
	a.m.settings.DarkMode = true
	a.refreshTheme()
	shot("v2-dark-library.png")
}
