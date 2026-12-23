package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/workspace"
	"github.com/Lan-zk/ardea/ui/views"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestWorkbenchCompletenessWikiOutputsInspectorReaderHealthThread(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	var revealed []string
	a.revealPathFn = func(p string) error {
		revealed = append(revealed, p)
		return nil
	}

	// 1. Wiki create / rename / export / delete + modal layout-zero.
	a.activateTab("wiki")
	a.m.wiki.NewPageOpen = true
	a.m.wiki.NewPageTitle = "德性专题"
	a.m.wiki.NewPageType = "concept"
	d.Resize(1080, 680)
	repaint(t, a, d)
	checkLayoutZero(t, d, "wiki-new-modal-1080")
	a.m.wiki.NewPageOpen = false
	a.createWikiPage("德性专题", "concept", "## 要点\n\n德性即中道。")
	slug := a.m.wiki.Slug
	if slug == "" || a.m.wiki.Title != "德性专题" {
		t.Fatalf("wiki create failed: slug=%q title=%q", slug, a.m.wiki.Title)
	}
	a.renameWikiPage(slug, "德性伦理")
	if a.m.wiki.Title != "德性伦理" {
		t.Fatalf("wiki rename failed: title=%q", a.m.wiki.Title)
	}
	a.exportWikiPage(slug)
	if a.m.lastExportPath == "" {
		t.Fatal("expected lastExportPath set after wiki export")
	}
	if _, err := os.Stat(a.m.lastExportPath); err != nil {
		t.Fatalf("exported wiki file missing: %v", err)
	}
	a.deleteWikiPage(slug)
	if _, ok := a.m.wikiPages[slug]; ok {
		t.Fatalf("deleted wiki page %q still cached", slug)
	}

	// 2. Outputs filter, rename, PPT/outline editing, delete modal, reveal hook.
	ppt := views.OutputDoc{
		ID:        workspace.NewID("out"),
		Kind:      "ppt",
		Title:     "原典演示稿",
		Slides:    []views.OutputSlide{{Title: "第一页", Bullets: []string{"要点一"}}},
		CreatedAt: views.NowStamp(),
		UpdatedAt: views.NowStamp(),
	}
	outline := views.OutputDoc{
		ID:        workspace.NewID("out"),
		Kind:      "outline",
		Title:     "对比大纲",
		Rows:      []views.OutlineRow{{Section: "定义", Claim: "主张甲", Support: "证据一", Source: "书一"}},
		CreatedAt: views.NowStamp(),
		UpdatedAt: views.NowStamp(),
	}
	if err := views.SaveOutput(libDir, &ppt); err != nil {
		t.Fatal(err)
	}
	if err := views.SaveOutput(libDir, &outline); err != nil {
		t.Fatal(err)
	}
	a.m.workspace.Outputs = []views.OutputDoc{ppt, outline}
	a.m.outputs.Items = a.m.workspace.Outputs
	a.m.outputs.SelectedID = ppt.ID
	a.activateTab("outputs")
	repaint(t, a, d)
	checkLayoutZero(t, d, "outputs-1080")
	a.renameOutput(ppt.ID, "更新后演示稿")
	ppt.Title = "更新后演示稿"
	ppt.Slides[0].Title = "修改后的标题"
	a.saveOutputDoc(ppt)
	if loaded, err := workspace.LoadOutput(libDir, ppt.ID); err != nil || loaded.Title != "更新后演示稿" || loaded.Slides[0].Title != "修改后的标题" {
		t.Fatalf("output save/rename failed: %+v err=%v", loaded, err)
	}
	a.m.outputs.DeleteID = ppt.ID
	a.m.outputs.DeleteTitle = ppt.Title
	repaint(t, a, d)
	checkLayoutZero(t, d, "outputs-delete-modal-1080")
	clickHitLabel(t, d, "确认删除")
	repaint(t, a, d)
	if loaded, _ := workspace.LoadOutput(libDir, ppt.ID); loaded.ID != "" {
		t.Fatal("output should be deleted after modal confirmation")
	}
	a.revealPath(libDir)
	if len(revealed) != 1 || revealed[0] != libDir {
		t.Fatalf("revealPath hook not invoked cleanly: %v", revealed)
	}

	// 3. Annotations edit, all-books view, export, and Pinboard clear.
	a.activateTab("reader")
	a.m.inspector.Open = true
	a.m.inspector.Tab = "annotations"
	a.addAnnotation("初始批注内容")
	if len(a.m.workspace.Annotations) == 0 {
		t.Fatal("expected annotation created")
	}
	annID := a.m.workspace.Annotations[0].ID
	a.editAnnotation(annID, "修订后的批注")
	if a.m.workspace.Annotations[0].Note != "修订后的批注" {
		t.Fatalf("annotation edit failed: %+v", a.m.workspace.Annotations[0])
	}
	a.m.inspector.ShowAllAnnotations = true
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-all-annotations-1080")
	a.exportAnnotations(true)
	if _, err := os.Stat(a.m.lastExportPath); err != nil {
		t.Fatalf("exported annotations file missing: %v", err)
	}
	a.m.pinboard.Items = []views.PinboardItem{{ID: "pin_1", BookTitle: "书一", Ref: views.QueryRef{QRefID: "qref_1", Exact: "摘录"}}}
	a.syncPinboardView()
	a.clearPinboard()
	if len(a.m.pinboard.Items) != 0 {
		t.Fatal("expected pinboard cleared")
	}

	// 4. Reader bookmarks & TOC filter.
	a.toggleBookmark()
	if !a.m.reader.CurrentBookmarked || len(a.m.bookmarks.Items) != 1 {
		t.Fatalf("expected bookmark added, got %+v", a.m.bookmarks)
	}
	a.m.reader.TOCTab = "bookmarks"
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-bookmarks-1080")
	bmID := a.m.bookmarks.Items[0].ID
	a.deleteBookmark(bmID)
	if len(a.m.bookmarks.Items) != 0 || a.m.reader.CurrentBookmarked {
		t.Fatal("expected bookmark deleted")
	}

	// 5. Health curation rule add/delete + depth budget mapping.
	a.activateTab("health")
	a.m.health.ShowAddCuration = true
	repaint(t, a, d)
	checkLayoutZero(t, d, "health-curation-add-1080")
	a.addCurationRule("alias", "理性", "逻各斯")
	a.addCurationRule("do_not_merge", "形式", "质料")
	if len(a.m.health.CurationItems) < 2 {
		t.Fatalf("expected curation rules added, got %+v", a.m.health.CurationItems)
	}
	a.deleteCurationRule("alias", "理性")
	a.deleteCurationRule("do_not_merge", "形式 ≠ 质料")

	if s, c, r := threadDepthBudgets("fast"); s != 3 || c != 6 || r != 12000 {
		t.Fatalf("fast budget mismatch: %d %d %d", s, c, r)
	}
	if s, c, r := threadDepthBudgets("deep"); s != 10 || c != 20 || r != 40000 {
		t.Fatalf("deep budget mismatch: %d %d %d", s, c, r)
	}

	// 6. Thread context persistence, edit & rerun, delete turn, and SpentUSD display.
	if !a.startNewThread() {
		t.Fatal("startNewThread failed")
	}
	th1 := a.m.thread.ThreadID
	a.m.thread.SelectedModel = "custom-model-a"
	a.m.thread.Depth = "deep"
	a.m.thread.Scope = model.Scope{TagsAny: []string{"哲学"}}
	a.persistCurrentThreadContext()

	if !a.startNewThread() {
		t.Fatal("startNewThread 2 failed")
	}
	a.openThreadByID(th1, false)
	if a.m.thread.SelectedModel != "custom-model-a" || a.m.thread.Depth != "deep" ||
		len(a.m.thread.Scope.TagsAny) != 1 || a.m.thread.Scope.TagsAny[0] != "哲学" {
		t.Fatalf("thread context did not restore: model=%q depth=%q scope=%+v", a.m.thread.SelectedModel, a.m.thread.Depth, a.m.thread.Scope)
	}

	// Clear the synthetic tag scope before calling the mock provider so the turn runs end-to-end.
	a.m.thread.Scope = model.Scope{}
	a.persistCurrentThreadContext()
	prov := &costingMockProvider{}
	a.engine = pipeline.NewEngine(a.svc.Lib, a.svc.Meta, a.svc.Lexical, a.svc.Vector, prov, a.svc.Budget)
	a.sendThreadQueryAsync("初始提问", "chat", "custom-model-a", "")
	a.bgWG.Wait()
	a.onWake()
	if len(a.m.thread.Messages) != 2 || a.m.thread.Messages[1].SpentUSD <= 0 {
		t.Fatalf("expected SpentUSD persisted, got %+v", a.m.thread.Messages)
	}
	userMsgID := a.m.thread.Messages[0].ID
	repaint(t, a, d)
	checkLayoutZero(t, d, "thread-cost-and-actions-1080")

	a.editAndRerunThreadMessage(userMsgID, "修改后的提问")
	a.bgWG.Wait()
	a.onWake()
	if len(a.m.thread.Messages) != 2 || a.m.thread.Messages[0].Text != "修改后的提问" {
		t.Fatalf("edit-and-rerun failed: %+v", a.m.thread.Messages)
	}
	a.deleteThreadTurn(a.m.thread.Messages[0].ID)
	if len(a.m.thread.Messages) != 0 {
		t.Fatalf("expected turn deleted, got %+v", a.m.thread.Messages)
	}

	// Ensure exported files are inside the temp library directory.
	if !strings.HasPrefix(a.m.lastExportPath, filepath.Clean(libDir)) {
		t.Fatalf("export path escaped temp lib: %s", a.m.lastExportPath)
	}
}

type costingMockProvider struct{}

func (p *costingMockProvider) ChatText(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	return p.ChatStream(ctx, req, llm.StreamCallbacks{})
}

func (p *costingMockProvider) ChatJSON(ctx context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: "{}"}, nil
}

func (p *costingMockProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, nil
}

func (p *costingMockProvider) EstimateCost(model string, promptTokens, completionTokens int) float64 {
	return 0.0042
}

func (p *costingMockProvider) ChatStream(ctx context.Context, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
	if cb.OnTextDelta != nil {
		cb.OnTextDelta("带费用的回答")
	}
	return &llm.ChatResponse{Content: "带费用的回答", Model: "custom-model-a", CostUSD: 0.0042}, nil
}
