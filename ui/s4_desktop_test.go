package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/ui/views"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func s4AddBook(t *testing.T, a *App, title, body, workID string, tags []string) string {
	t.Helper()
	bookPath := filepath.Join(t.TempDir(), "book.md")
	if err := os.WriteFile(bookPath, []byte(body), 0o644); err != nil {
		t.Fatalf("write s4 book: %v", err)
	}
	res, err := a.svc.AddBook(context.Background(), bookPath, service.AddOptions{Title: title})
	if err != nil {
		t.Fatalf("AddBook %s: %v", title, err)
	}
	if err := a.svc.SetBookClassification(context.Background(), res.BookID, model.BookClassification{
		Title:   title,
		WorkID:  workID,
		Profile: model.ProfileAcademic,
		Tags:    tags,
	}); err != nil {
		t.Fatalf("SetBookClassification %s: %v", title, err)
	}
	return res.BookID
}

func s4BookSections(t *testing.T, a *App, bookID string) []model.Section {
	t.Helper()
	ctx := context.Background()
	bk, err := a.svc.Meta.GetBook(ctx, bookID)
	if err != nil || bk == nil {
		t.Fatalf("GetBook %s: %v", bookID, err)
	}
	secs, err := a.svc.Meta.ListSections(ctx, bookID, bk.ActiveRevID)
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections %s: %v (%d)", bookID, err, len(secs))
	}
	return secs
}

func s4WriteWiki(t *testing.T, a *App, slug, title, body string) {
	t.Helper()
	dir := filepath.Dir(filepath.Join(a.svc.Lib.WikiDir(), filepath.FromSlash(slug)))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := "---\ntitle: " + title + "\nslug: " + slug + "\npage_type: concept\nlocked: false\n---\n\n" + body
	if err := os.WriteFile(filepath.Join(a.svc.Lib.WikiDir(), filepath.FromSlash(slug)+".md"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
}

func s4AddThread(t *testing.T, a *App, id, title, question string) {
	t.Helper()
	ws, err := views.LoadWorkspaceData(a.svc.Lib.Root)
	if err != nil {
		t.Fatalf("LoadWorkspaceData: %v", err)
	}
	ws.Threads = append(ws.Threads, views.Thread{
		ID:        id,
		Title:     title,
		UpdatedAt: "2026-12-21 10:00",
		Messages: []views.ThreadMessage{
			{ID: id + "-m1", Role: "user", Text: question, CreatedAt: "10:00"},
		},
	})
	if err := views.SaveWorkspaceData(a.svc.Lib.Root, ws); err != nil {
		t.Fatalf("SaveWorkspaceData: %v", err)
	}
}

func s4HasOpenTab(a *App, key string) bool {
	for _, t := range a.m.openTabs {
		if t == key {
			return true
		}
	}
	return false
}

func s4MapNodeBySlug(nodes []views.MapNode, slug string) (views.MapNode, bool) {
	for _, n := range nodes {
		if n.Slug == slug {
			return n, true
		}
	}
	return views.MapNode{}, false
}

func s4CountMapEdges(edges []views.MapEdge, kind, label string) int {
	n := 0
	for _, e := range edges {
		if e.Kind != kind {
			continue
		}
		if label != "" && e.Label != label {
			continue
		}
		n++
	}
	return n
}

func TestWaveS4PinboardOutputsAndCitations(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	// Offline deterministic synthesis in unit tests; production requires a configured model provider.
	a.engine.Provider = nil
	ctx := context.Background()
	books, err := a.svc.Meta.ListBooks(ctx)
	if err != nil || len(books) == 0 {
		t.Fatalf("ListBooks: %v (%d)", err, len(books))
	}
	bookID := books[0].BookID
	secs, err := a.svc.Meta.ListSections(ctx, bookID, books[0].ActiveRevID)
	if err != nil || len(secs) < 2 {
		t.Fatalf("ListSections: %v (%d)", err, len(secs))
	}

	pinContaining := func(bookID, sectionID, needle string) {
		t.Helper()
		a.openReaderAt(bookID, sectionID, "", "", false)
		for i, passage := range a.m.reader.Passages {
			if strings.Contains(passage, needle) {
				a.pinReaderPassage(i)
				return
			}
		}
		t.Fatalf("reader passage containing %q not found in %+v", needle, a.m.reader.Passages)
	}
	pinContaining(bookID, secs[0].SectionID, "知识处理引擎必须保证原典溯源可靠。")
	pinContaining(bookID, secs[1].SectionID, "不同学者对同一概念常有分歧。")
	if len(a.m.pinboard.Items) != 2 {
		t.Fatalf("expected 2 pinned passages, got %d: %+v", len(a.m.pinboard.Items), a.m.pinboard.Items)
	}
	for _, it := range a.m.pinboard.Items {
		if strings.TrimSpace(it.Ref.BlockID) == "" || strings.TrimSpace(it.Ref.Exact) == "" {
			t.Fatalf("pinned item missing verbatim ref: %+v", it)
		}
	}

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	a.activateTab("outputs")
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-outputs-pinboard")
	if !hasHitLabel(d, "基于证据板生成综述") || !hasHitLabel(d, "基于证据板生成大纲") {
		t.Fatalf("pinboard generation buttons missing; labels=%v", hitLabels(d))
	}
	if !hasSnapshotText(d, "证据板 (2)") {
		t.Fatalf("pinboard count not shown in outputs")
	}

	clickHitLabel(t, d, "基于证据板生成综述")
	a.bgWG.Wait()
	a.onWake()
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-outputs-generated-md")
	mdID := a.m.outputs.SelectedID
	var mdDoc views.OutputDoc
	for _, o := range a.m.workspace.Outputs {
		if o.ID == mdID {
			mdDoc = o
		}
	}
	if mdDoc.Kind != "md" || mdDoc.ID == "" {
		t.Fatalf("pinboard md output missing: %+v", mdDoc)
	}
	if len(mdDoc.QueryRefs) != 2 {
		t.Fatalf("expected 2 qrefs on generated md, got %d: %+v", len(mdDoc.QueryRefs), mdDoc.QueryRefs)
	}
	if !strings.Contains(mdDoc.Markdown, "知识处理引擎必须保证原典溯源可靠。") ||
		!strings.Contains(mdDoc.Markdown, "不同学者对同一概念常有分歧。") {
		t.Fatalf("generated md missing pinned evidence: %q", mdDoc.Markdown)
	}
	ver := a.m.outputs.Verify
	if ver == nil || !ver.Checked || ver.OutputID != mdID || !ver.Valid || len(ver.Items) != 2 {
		t.Fatalf("md verification state unexpected: %+v", ver)
	}
	for _, it := range ver.Items {
		if it.Status != "active" {
			t.Fatalf("md qref verification not active: %+v", it)
		}
	}
	if !hasSnapshotText(d, "引文全部核验通过") || !hasSnapshotText(d, "共 2 条原典引文") {
		t.Fatalf("verification badges for qrefs not rendered")
	}

	clickHitLabel(t, d, "基于证据板生成大纲")
	a.bgWG.Wait()
	a.onWake()
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-outputs-generated-outline")
	outlineID := a.m.outputs.SelectedID
	var outlineDoc views.OutputDoc
	for _, o := range a.m.workspace.Outputs {
		if o.ID == outlineID {
			outlineDoc = o
		}
	}
	if outlineDoc.Kind != "outline" || outlineDoc.ID == "" || outlineDoc.ID == mdID {
		t.Fatalf("pinboard outline output missing: %+v", outlineDoc)
	}
	if len(outlineDoc.QueryRefs) != 2 || len(outlineDoc.Rows) == 0 {
		t.Fatalf("outline missing qrefs/rows: refs=%d rows=%d", len(outlineDoc.QueryRefs), len(outlineDoc.Rows))
	}
	ver = a.m.outputs.Verify
	if ver == nil || !ver.Checked || ver.OutputID != outlineID || !ver.Valid || len(ver.Items) != 2 {
		t.Fatalf("outline verification state unexpected: %+v", ver)
	}
	for _, it := range ver.Items {
		if it.Status != "active" {
			t.Fatalf("outline qref verification not active: %+v", it)
		}
	}

	persisted, err := views.LoadWorkspaceData(libDir)
	if err != nil {
		t.Fatalf("LoadWorkspaceData: %v", err)
	}
	foundMD, foundOutline := false, false
	for _, o := range persisted.Outputs {
		if o.ID == mdID && o.Kind == "md" && len(o.QueryRefs) == 2 {
			foundMD = true
		}
		if o.ID == outlineID && o.Kind == "outline" && len(o.QueryRefs) == 2 {
			foundOutline = true
		}
	}
	if !foundMD || !foundOutline {
		t.Fatalf("generated outputs not persisted: md=%v outline=%v", foundMD, foundOutline)
	}
}

func TestWaveS4TabsAndSynopticDualPaneReader(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	ctx := context.Background()
	book1 := a.m.library.Books[0].ID
	if err := a.svc.SetBookClassification(ctx, book1, model.BookClassification{
		Title:   "原典溯源母本",
		WorkID:  "work-provenance",
		Profile: model.ProfileAcademic,
		Tags:    []string{"哲学/伦理"},
	}); err != nil {
		t.Fatalf("classify book1: %v", err)
	}
	book2 := s4AddBook(t, a, "原典溯源校注本",
		"# 上篇 原典\n\n原典溯源需要逐字回引。\n\n# 下篇 分歧\n\n不同学者对概念边界常有分歧。\n",
		"work-provenance", []string{"哲学/伦理"})
	book3 := s4AddBook(t, a, "AAA 参考书",
		"# 参考\n\n参考材料提供背景说明。\n",
		"work-other", []string{"历史"})
	s4WriteWiki(t, a, "concepts/roman", "罗马共和", "## 制度\n\n共和制度强调混合政体与权力制衡。\n")
	s4AddThread(t, a, "th-2", "罗马共和对话", "罗马共和如何运作？")
	a.refreshAll()

	secs1 := s4BookSections(t, a, book1)
	secs2 := s4BookSections(t, a, book2)
	if len(secs1) < 2 || len(secs2) < 2 {
		t.Fatalf("expected 2 sections per book, got book1=%d book2=%d", len(secs1), len(secs2))
	}
	cfg := a.Config()
	cfg.Width, cfg.Height = 1080, 680
	d, err := app.NewDriver(cfg, &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// Open two Reader instances as separate document tabs.
	a.openReaderAt(book1, secs1[0].SectionID, "", "", false)
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-reader-book1")
	if !s4HasOpenTab(a, "reader:"+book1) || !hasHitLabel(d, a.tabDisplayTitle("reader:"+book1)) {
		t.Fatalf("book1 reader tab missing: openTabs=%v labels=%v", a.m.openTabs, hitLabels(d))
	}
	a.openReaderAt(book2, secs2[0].SectionID, "", "", false)
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-reader-book2")
	if !s4HasOpenTab(a, "reader:"+book2) || a.m.reader.BookID != book2 {
		t.Fatalf("book2 reader tab missing: openTabs=%v reader=%q", a.m.openTabs, a.m.reader.BookID)
	}

	// Switch back by tab key: restoring book1 keeps its chapter.
	a.activateTab("reader:" + book1)
	repaint(t, a, d)
	if a.m.reader.BookID != book1 || a.m.reader.SectionID != secs1[0].SectionID {
		t.Fatalf("reader tab restore failed: book=%q section=%q", a.m.reader.BookID, a.m.reader.SectionID)
	}
	a.m.reader.FindQuery = "原典"
	repaint(t, a, d)

	// Toggle the synoptic compare pane via the Reader tools popover.
	clickHitLabel(t, d, "阅读工具")
	repaint(t, a, d)
	if !hasHitLabel(d, "对照分栏") {
		t.Fatalf("对照分栏 button missing; labels=%v", hitLabels(d))
	}
	clickHitLabel(t, d, "对照分栏")
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-reader-compare-book")
	if !a.m.reader.CompareOpen || a.m.reader.CompareMode != "book" {
		t.Fatalf("compare pane did not open in book mode: open=%v mode=%q err=%q", a.m.reader.CompareOpen, a.m.reader.CompareMode, a.m.reader.CompareError)
	}
	if a.m.reader.CompareBookID != book2 {
		t.Fatalf("same-work edition should be prioritized, got %q choices=%+v", a.m.reader.CompareBookID, a.m.reader.CompareBooks)
	}
	if len(a.m.reader.CompareBooks) != 2 || a.m.reader.CompareBooks[0].ID != book2 {
		t.Fatalf("compare choices order unexpected: %+v", a.m.reader.CompareBooks)
	}
	if len(a.m.reader.CompareChapters) != 2 || a.m.reader.CompareSectionID != secs2[0].SectionID {
		t.Fatalf("compare chapters not loaded: %+v section=%q", a.m.reader.CompareChapters, a.m.reader.CompareSectionID)
	}
	if a.m.reader.SectionID != secs1[0].SectionID ||
		!strings.Contains(strings.Join(a.m.reader.ComparePassages, " "), "原典溯源需要逐字回引。") ||
		!hasSnapshotText(d, "原典溯源校注本") || !hasSnapshotText(d, "上篇 原典") {
		t.Fatalf("compare initial passage/primary mismatch: primary=%q want=%q comparePassages=%#v snapshotTitle=%v", a.m.reader.SectionID, secs1[0].SectionID, a.m.reader.ComparePassages, hasSnapshotText(d, "原典溯源校注本"))
	}

	// Independent compare chapter navigation.
	clickHitLabel(t, d, "对照下一章")
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-reader-compare-next")
	if a.m.reader.CompareSectionID != secs2[1].SectionID {
		t.Fatalf("compare next chapter failed: got %q want %q", a.m.reader.CompareSectionID, secs2[1].SectionID)
	}
	if a.m.reader.SectionID != secs1[0].SectionID ||
		!strings.Contains(strings.Join(a.m.reader.ComparePassages, " "), "不同学者对概念边界常有分歧。") ||
		!hasSnapshotText(d, "下篇 分歧") {
		t.Fatalf("compare navigation moved primary or missed passage: primary=%q passages=%#v", a.m.reader.SectionID, a.m.reader.ComparePassages)
	}

	// Compare mode switching to Wiki and back.
	clickHitLabel(t, d, "Wiki 对照")
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-reader-compare-wiki")
	if a.m.reader.CompareMode != "wiki" || a.m.reader.CompareWikiSlug != "concepts/provenance" {
		t.Fatalf("wiki compare mode failed: mode=%q slug=%q err=%q", a.m.reader.CompareMode, a.m.reader.CompareWikiSlug, a.m.reader.CompareError)
	}
	if !strings.Contains(a.m.reader.CompareWikiMarkdown, "知识处理引擎必须保证原典溯源可靠") {
		t.Fatalf("wiki compare markdown missing: %q", a.m.reader.CompareWikiMarkdown)
	}
	clickHitLabel(t, d, "书籍对照")
	repaint(t, a, d)
	if a.m.reader.CompareMode != "book" || a.m.reader.CompareBookID != book2 {
		t.Fatalf("book compare restore failed: mode=%q book=%q", a.m.reader.CompareMode, a.m.reader.CompareBookID)
	}

	// Switching Reader tabs preserves per-book compare and primary state.
	a.activateTab("reader:" + book2)
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-reader-switch-book2")
	if a.m.reader.BookID != book2 || a.m.reader.CompareOpen {
		t.Fatalf("book2 tab state leaked compare: book=%q open=%v", a.m.reader.BookID, a.m.reader.CompareOpen)
	}
	a.activateTab("reader:" + book1)
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-reader-switch-book1")
	if a.m.reader.BookID != book1 || !a.m.reader.CompareOpen || a.m.reader.CompareBookID != book2 || a.m.reader.CompareSectionID != secs2[1].SectionID || a.m.reader.SectionID != secs1[0].SectionID {
		t.Fatalf("book1 reader tab state not restored: %+v", a.m.reader)
	}
	if a.m.reader.FindQuery != "原典" {
		t.Fatalf("reader tab draft state not restored: FindQuery=%q", a.m.reader.FindQuery)
	}

	// Multi-instance Wiki tabs keep independent page state and close cleanly.
	a.openWikiPage("concepts/provenance", false)
	repaint(t, a, d)
	a.openWikiPage("concepts/roman", false)
	repaint(t, a, d)
	if !s4HasOpenTab(a, "wiki:concepts/provenance") || !s4HasOpenTab(a, "wiki:concepts/roman") {
		t.Fatalf("wiki tabs missing: %v", a.m.openTabs)
	}
	a.activateTab("wiki:concepts/provenance")
	repaint(t, a, d)
	if a.m.active != "wiki" || a.m.wiki.Slug != "concepts/provenance" || a.m.wiki.Title != "原典溯源" {
		t.Fatalf("wiki tab restore failed: active=%q slug=%q title=%q", a.m.active, a.m.wiki.Slug, a.m.wiki.Title)
	}
	a.closeTab("wiki:concepts/provenance")
	repaint(t, a, d)
	if s4HasOpenTab(a, "wiki:concepts/provenance") || a.currentTabKey() == "wiki:concepts/provenance" {
		t.Fatalf("wiki tab close failed: openTabs=%v active=%q", a.m.openTabs, a.currentTabKey())
	}

	// Multi-instance thread tabs restore their messages and draft state.
	a.openThreadByID("th-1", false)
	repaint(t, a, d)
	a.openThreadByID("th-2", false)
	repaint(t, a, d)
	if !s4HasOpenTab(a, "thread:th-1") || !s4HasOpenTab(a, "thread:th-2") {
		t.Fatalf("thread tabs missing: %v", a.m.openTabs)
	}
	a.activateTab("thread:th-1")
	repaint(t, a, d)
	if a.m.active != "thread" || a.m.thread.ThreadID != "th-1" || a.m.thread.Title != "原典溯源机制" {
		t.Fatalf("thread th-1 restore failed: id=%q title=%q", a.m.thread.ThreadID, a.m.thread.Title)
	}
	a.m.thread.Input = "保留问题草稿"
	repaint(t, a, d)
	a.activateTab("thread:th-2")
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-thread-tab-2")
	if a.m.thread.ThreadID != "th-2" || a.m.thread.Title != "罗马共和对话" || a.m.thread.Input != "" {
		t.Fatalf("thread th-2 state wrong: id=%q title=%q input=%q", a.m.thread.ThreadID, a.m.thread.Title, a.m.thread.Input)
	}
	if len(a.m.thread.Messages) != 1 || a.m.thread.Messages[0].Text != "罗马共和如何运作？" {
		t.Fatalf("thread th-2 messages wrong: %+v", a.m.thread.Messages)
	}
	a.activateTab("thread:th-1")
	repaint(t, a, d)
	if a.m.thread.ThreadID != "th-1" || a.m.thread.Input != "保留问题草稿" || len(a.m.thread.Messages) < 2 {
		t.Fatalf("thread th-1 tab snapshot not restored: id=%q input=%q msgs=%d", a.m.thread.ThreadID, a.m.thread.Input, len(a.m.thread.Messages))
	}
	a.closeTab("thread:th-1")
	repaint(t, a, d)
	if s4HasOpenTab(a, "thread:th-1") || a.currentTabKey() == "thread:th-1" {
		t.Fatalf("active thread tab close failed: openTabs=%v active=%q", a.m.openTabs, a.currentTabKey())
	}

	// Tabs are workspace state; reloading the library keeps readers sane.
	_ = book3
	_ = libDir
}

func TestWaveS4MultiViewKnowledgeMapAndRelations(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	ctx := context.Background()
	book1 := a.m.library.Books[0].ID
	if err := a.svc.SetBookClassification(ctx, book1, model.BookClassification{
		Title:   "原典溯源母本",
		WorkID:  "work-provenance",
		Profile: model.ProfileAcademic,
		Tags:    []string{"哲学/伦理"},
	}); err != nil {
		t.Fatalf("classify book1: %v", err)
	}
	book2 := s4AddBook(t, a, "原典溯源校注本",
		"# 上篇 原典\n\n原典溯源需要逐字回引。\n\n# 下篇 分歧\n\n不同学者对概念边界常有分歧。\n",
		"work-provenance", []string{"哲学/伦理"})
	book3 := s4AddBook(t, a, "史学旁证",
		"# 史料\n\n史料旁证提供制度背景。\n",
		"work-history", []string{"历史"})
	s4WriteWiki(t, a, "concepts/roman", "罗马共和", "## 制度\n\n共和制度强调混合政体与权力制衡。\n")

	if err := os.MkdirAll(filepath.Join(libDir, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	mapRaw := `{
  "topics": [
    {
      "topic_id": "topic-provenance",
      "title": "原典与解释",
      "intro": "",
      "concept_ids": ["concepts/provenance", "concepts/roman"],
      "subtopics": [{"title": "原典校勘", "concept_ids": ["concepts/provenance"]}]
    }
  ],
  "concepts": [
    {"concept_id": "concepts/provenance", "canonical": "原典溯源", "kind": "concept", "topic_id": "topic-provenance"},
    {"concept_id": "concepts/roman", "canonical": "罗马共和", "kind": "concept", "topic_id": "topic-provenance"}
  ],
  "edges": [
    {"source_slug": "concepts/provenance", "target_slug": "concepts/roman", "kind": "wikilink", "weight": 1}
  ],
  "concept_tag_counts": {
    "concepts/provenance": {"哲学/伦理": 1},
    "concepts/roman": {"哲学/伦理": 1}
  }
}`
	if err := os.WriteFile(filepath.Join(libDir, "build", "map.json"), []byte(mapRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	seedS3Claims(t, a)
	a.refreshAll()

	st := &a.m.mapState
	st.Query = "原典"
	st.TagFilter = "哲学/伦理"
	st.EdgeThreshold = 0.5
	st.EdgeThresholdSlider.Value = 0.5
	st.RebuildVisibleAndLayout()

	cfg := a.Config()
	cfg.Width, cfg.Height = 1080, 680
	d, err := app.NewDriver(cfg, &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	a.activateTab("map")
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-map-concept")
	if st.Mode != "concept" {
		t.Fatalf("expected concept map mode, got %q", st.Mode)
	}
	if st.Query != "原典" || st.TagFilter != "哲学/伦理" || st.EdgeThreshold != 0.5 {
		t.Fatalf("map filters not set: query=%q tag=%q threshold=%v", st.Query, st.TagFilter, st.EdgeThreshold)
	}

	// Switch to taxonomy mode and open the SKOS relations drawer.
	clickHitLabel(t, d, "主题层级")
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-map-taxonomy")
	if st.Mode != "taxonomy" || !st.ShowRelations {
		t.Fatalf("taxonomy mode/drawer not active: mode=%q show=%v", st.Mode, st.ShowRelations)
	}
	if st.Query != "原典" || st.TagFilter != "哲学/伦理" || st.EdgeThreshold != 0.5 {
		t.Fatalf("filters not preserved into taxonomy: query=%q tag=%q threshold=%v", st.Query, st.TagFilter, st.EdgeThreshold)
	}
	if _, ok := s4MapNodeBySlug(st.TaxonomyNodes, "topic:topic-provenance"); !ok {
		t.Fatalf("taxonomy topic node missing: %+v", st.TaxonomyNodes)
	}
	if _, ok := s4MapNodeBySlug(st.TaxonomyNodes, "subtopic:topic-provenance:0"); !ok {
		t.Fatalf("taxonomy subtopic node missing: %+v", st.TaxonomyNodes)
	}
	if got := s4CountMapEdges(st.TaxonomyEdges, "hierarchy", "主题层级"); got < 3 {
		t.Fatalf("expected >=3 hierarchy edges, got %d: %+v", got, st.TaxonomyEdges)
	}
	if got := s4CountMapEdges(st.TaxonomyEdges, "skos_broader", "上位 (BT)"); got != 0 {
		t.Fatalf("unexpected initial SKOS broader edges: %d", got)
	}
	if !hasSnapshotText(d, "主题层级关系") || !hasSnapshotText(d, "暂无人工确认的主题层级关系。") {
		t.Fatalf("relations drawer initial state missing")
	}

	// Add a human-confirmed broader relation through the drawer action.
	st.RelationSubject = "原典溯源"
	st.RelationTarget = "罗马共和"
	st.RelationKind = "broader"
	repaint(t, a, d)
	clickHitLabel(t, d, "添加关系")
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-map-taxonomy-relation-added")
	if st.RelationMessage == "" || !strings.Contains(st.RelationMessage, "人工确认") {
		t.Fatalf("relation add feedback missing: %q", st.RelationMessage)
	}
	if len(st.Relations) != 1 || st.Relations[0].Subject != "原典溯源" {
		t.Fatalf("relation not reflected in view state: %+v", st.Relations)
	}
	if got := s4CountMapEdges(st.TaxonomyEdges, "skos_broader", "上位 (BT)"); got != 1 {
		t.Fatalf("expected 1 SKOS broader edge, got %d: %+v", got, st.TaxonomyEdges)
	}
	if got := s4CountMapEdges(st.Edges, "skos_broader", "上位 (BT)"); got != 1 {
		t.Fatalf("filtered taxonomy graph missing SKOS broader edge: %+v", st.Edges)
	}
	tax, err := library.LoadCurationTaxonomy(filepath.Join(libDir, "curation"))
	if err != nil {
		t.Fatalf("LoadCurationTaxonomy: %v", err)
	}
	if len(tax.Relations) != 1 || tax.Relations[0].Subject != "原典溯源" ||
		len(tax.Relations[0].Broader) != 1 || tax.Relations[0].Broader[0] != "罗马共和" ||
		tax.Relations[0].Source != model.TagSourceHuman {
		t.Fatalf("human relation not persisted: %+v", tax.Relations)
	}
	if len(a.m.mapState.Relations) != 1 || a.m.mapState.Relations[0].Source != model.TagSourceHuman {
		t.Fatalf("in-memory relations not synced: %+v", a.m.mapState.Relations)
	}
	if !hasSnapshotText(d, "人工确认") || !hasSnapshotText(d, "已保存人工确认关系") {
		t.Fatalf("human relation badge/message not rendered")
	}

	// Remove the relation from the drawer and verify persistence + graph update.
	scrollToHitLabel(t, a, d, "删除关系")
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-map-taxonomy-relation-removed")
	if got := s4CountMapEdges(st.TaxonomyEdges, "skos_broader", "上位 (BT)"); got != 0 {
		t.Fatalf("SKOS broader edge survived removal: %+v", st.TaxonomyEdges)
	}
	tax, err = library.LoadCurationTaxonomy(filepath.Join(libDir, "curation"))
	if err != nil {
		t.Fatalf("LoadCurationTaxonomy after remove: %v", err)
	}
	if len(tax.Relations) != 0 {
		t.Fatalf("relation still persisted after removal: %+v", tax.Relations)
	}
	if len(st.Relations) != 0 || !hasSnapshotText(d, "暂无人工确认的主题层级关系。") {
		t.Fatalf("relations drawer not restored after removal: %+v", st.Relations)
	}

	// Switch to works mode: filters persist and datasets include owned books,
	// edition/cross-book edges, and unmatched external work mentions.
	clickHitLabel(t, d, "著作关系")
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-map-works")
	if st.Mode != "works" || st.ShowRelations {
		t.Fatalf("works mode not active: mode=%q showRelations=%v", st.Mode, st.ShowRelations)
	}
	if st.Query != "原典" || st.TagFilter != "哲学/伦理" || st.EdgeThreshold != 0.5 {
		t.Fatalf("filters not preserved into works: query=%q tag=%q threshold=%v", st.Query, st.TagFilter, st.EdgeThreshold)
	}
	for _, slug := range []string{"book:" + book1, "book:" + book2, "book:" + book3, "mention:《外部著作》"} {
		if _, ok := s4MapNodeBySlug(st.WorksNodes, slug); !ok {
			t.Fatalf("works node %q missing: %+v", slug, st.WorksNodes)
		}
	}
	if got := s4CountMapEdges(st.WorksEdges, "edition", ""); got == 0 {
		t.Fatalf("edition edge missing for shared work id: %+v", st.WorksEdges)
	}
	if got := s4CountMapEdges(st.WorksEdges, "cross_book", ""); got == 0 {
		t.Fatalf("cross-book edge missing for shared tag/mention: %+v", st.WorksEdges)
	}
	if got := s4CountMapEdges(st.WorksEdges, "mention", "外部著作提及"); got == 0 {
		t.Fatalf("mention edge missing for unmatched work: %+v", st.WorksEdges)
	}
	if _, ok := s4MapNodeBySlug(st.Nodes, "book:"+book1); !ok {
		t.Fatalf("book1 hidden by tag filter in works mode: %+v", st.Nodes)
	}
	if _, ok := s4MapNodeBySlug(st.Nodes, "book:"+book2); !ok {
		t.Fatalf("book2 hidden by tag filter in works mode: %+v", st.Nodes)
	}
	if _, ok := s4MapNodeBySlug(st.Nodes, "book:"+book3); ok {
		t.Fatalf("book3 should be filtered out by tag filter: %+v", st.Nodes)
	}
	mentionNode, ok := s4MapNodeBySlug(st.WorksNodes, "mention:《外部著作》")
	if !ok || len(mentionNode.Tags) == 0 {
		t.Fatalf("mention node missing inherited tags: %+v", mentionNode)
	}
	if _, ok := s4MapNodeBySlug(st.Nodes, "mention:《外部著作》"); !ok {
		t.Fatalf("mention node hidden by tag filter in works mode: %+v", st.Nodes)
	}
	if got := s4CountMapEdges(st.Edges, "mention", "外部著作提及"); got == 0 {
		t.Fatalf("visible works graph missing mention edge: %+v", st.Edges)
	}
	foundHistory, foundEthics := false, false
	for _, tag := range st.TagChoices {
		if tag == "历史" {
			foundHistory = true
		}
		if tag == "哲学/伦理" {
			foundEthics = true
		}
	}
	if !foundHistory || !foundEthics {
		t.Fatalf("tag choices missing instead/works tags: %+v", st.TagChoices)
	}

	// Selecting a works node exposes "打开书籍" and opens that Reader instance.
	st.SelectedSlug = "book:" + book1
	st.RebuildVisibleAndLayout()
	repaint(t, a, d)
	checkLayoutZero(t, d, "s4-map-works-selected")
	if !hasHitLabel(d, "打开书籍") {
		t.Fatalf("works selected-node bar missing 打开书籍; labels=%v", hitLabels(d))
	}
	clickHitLabel(t, d, "打开书籍")
	repaint(t, a, d)
	if a.m.active != "reader" || a.m.reader.BookID != book1 {
		t.Fatalf("open book from works map failed: active=%q book=%q", a.m.active, a.m.reader.BookID)
	}
}

func TestHardeningWaveUIReviewFixes(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	ctx := context.Background()
	book1 := a.m.library.Books[0].ID
	book2 := s4AddBook(t, a, "对照书二", "# 第一节\n\n对照书二段落。\n", "", []string{"哲学"})
	s4WriteWiki(t, a, "concepts/page_a", "页面甲", "## 正文\n\n页面甲原文。\n")
	s4WriteWiki(t, a, "concepts/page_b", "页面乙", "## 正文\n\n页面乙原文。\n")
	s4AddThread(t, a, "th-hardening", "并发对话", "问题")
	a.refreshAll()

	// P0-03: Unsaved Wiki draft preserved across wikilink re-entry & closeTabKey guard.
	a.openWikiPage("page_a", false)
	a.m.wiki.Editing = true
	a.m.wiki.EditBody = "未保存的草稿内容"
	a.openWikiPage("page_b", false)
	a.openWikiPage("page_a", false)
	if !a.m.wiki.Editing || a.m.wiki.EditBody != "未保存的草稿内容" {
		t.Fatalf("P0-03: expected wiki draft preserved on re-entry, got editing=%v body=%q", a.m.wiki.Editing, a.m.wiki.EditBody)
	}
	tabsBefore := len(a.m.openTabs)
	a.closeTabKey("wiki:page_a")
	if len(a.m.openTabs) != tabsBefore {
		t.Fatalf("P0-03: expected dirty wiki tab close to be blocked")
	}
	a.m.wiki.Editing = false
	a.m.wiki.EditBody = a.m.wiki.Markdown
	// P2-11: Closing active clean tab must not re-create deleted snapshot.
	a.closeTabKey("wiki:page_a")
	if _, exists := a.m.wikiTabs["wiki:page_a"]; exists {
		t.Fatalf("P2-11: expected closed active wiki tab snapshot to stay deleted")
	}

	// P1-13: Adding a human relation does not flip sibling ai_suggested edges to human.
	if err := a.svc.SaveConceptRelations(ctx, []model.ConceptRelation{
		{Subject: "恩典", Narrower: []string{"AI未确认词"}, Source: model.TagSourceAISuggested},
	}); err != nil {
		t.Fatal(err)
	}
	a.addConceptRelation("恩典", "人工确认词", "narrower")
	rels := a.svc.Lib.GetTaxonomy().Relations
	var sawHuman, sawAI bool
	for _, r := range rels {
		if r.Subject != "恩典" {
			continue
		}
		if r.Source == model.TagSourceHuman && len(r.Narrower) == 1 && r.Narrower[0] == "人工确认词" {
			sawHuman = true
		}
		if r.Source == model.TagSourceAISuggested && len(r.Narrower) == 1 && r.Narrower[0] == "AI未确认词" {
			sawAI = true
		}
	}
	if !sawHuman || !sawAI {
		t.Fatalf("P1-13: expected separate human and ai_suggested records, got %+v", rels)
	}

	// P2-09 + P2-12: Reader tab switch syncs Inspector; toggleReaderCompare auto-collapses Inspector & TOC.
	secs1 := s4BookSections(t, a, book1)
	secs2 := s4BookSections(t, a, book2)
	a.openReaderAt(book1, secs1[0].SectionID, "", "", false)
	a.m.reader.SelectionQuote = "书甲选段"
	a.m.inspector.SelectedQuote = "书甲选段"
	a.openReaderAt(book2, secs2[0].SectionID, "", "", false)
	a.m.reader.SelectionQuote = "书乙选段"
	a.m.inspector.SelectedQuote = "书乙选段"
	a.setActiveTab("reader:" + book1)
	if a.m.inspector.SelectedQuote != "书甲选段" {
		t.Fatalf("P2-09: expected Inspector SelectedQuote=书甲选段 after tab switch, got %q", a.m.inspector.SelectedQuote)
	}
	a.m.inspector.Open = true
	a.m.reader.TOCCollapsed = false
	a.toggleReaderCompare()
	if !a.m.reader.CompareOpen || a.m.inspector.Open || !a.m.reader.TOCCollapsed {
		t.Fatalf("P2-12: expected CompareOpen=true with Inspector closed and TOCCollapsed=true, got compare=%v insp=%v tocCollapsed=%v",
			a.m.reader.CompareOpen, a.m.inspector.Open, a.m.reader.TOCCollapsed)
	}

	// P2-10: Reopening active/cached thread preserves Busy, SelectedEvidence, and Input draft.
	a.openThreadByID("th-hardening", false)
	a.m.thread.Busy = true
	a.m.thread.Input = "未发送草稿"
	a.m.thread.SelectedEvidence = []views.QueryRef{{QRefID: "qref_keep", BookID: book1}}
	a.setActiveTab("library")
	a.openThreadByID("th-hardening", false)
	if !a.m.thread.Busy || a.m.thread.Input != "未发送草稿" || len(a.m.thread.SelectedEvidence) != 1 {
		t.Fatalf("P2-10: expected thread Busy/Input/SelectedEvidence preserved, got busy=%v input=%q ev=%+v",
			a.m.thread.Busy, a.m.thread.Input, a.m.thread.SelectedEvidence)
	}

	// P3-01: Outputs view with 0 citations renders neutral badge instead of "全部 active".
	cfg := a.Config()
	cfg.Width, cfg.Height = 1080, 680
	d, err := app.NewDriver(cfg, &gfx.Canvas{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	a.m.active = "outputs"
	a.m.outputs.Items = []views.OutputDoc{{ID: "out-empty", Kind: "md", Title: "无引用产出", Markdown: "纯文本"}}
	a.m.outputs.SelectedID = "out-empty"
	a.m.outputs.Verify = &views.OutputVerifyState{OutputID: "out-empty", Valid: true, Items: nil}
	repaint(t, a, d)
	if strings.Contains(strings.Join(hitLabels(d), " "), "全部 active") {
		t.Fatalf("P3-01: zero-citation output should not show 全部 active")
	}
}
