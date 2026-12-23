package ui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/workspace"
	"github.com/Lan-zk/ardea/ui/views"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestSingleLibraryConsolidationAndBookModals(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// Seed a second book so library grid/list tests exercise multiple cards.
	ctx := context.Background()
	src2 := filepath.Join(t.TempDir(), "second-book.md")
	if err := os.WriteFile(src2, []byte("# 第一章 序言\n\n探讨知识组织与书库治理的实践。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	added, err := a.svc.AddBook(ctx, src2, service.AddOptions{})
	if err != nil {
		t.Fatalf("AddBook: %v", err)
	}
	a.refreshAll()

	// Create a second valid recent library so Settings shows recent switcher.
	otherLib := filepath.Join(t.TempDir(), "other-lib")
	if _, err := library.Init(otherLib); err != nil {
		t.Fatalf("init other lib: %v", err)
	}
	a.m.settings.RecentLibraries = []views.LibrarySwitchOption{
		{Dir: libDir, Name: filepath.Base(libDir), Active: true},
		{Dir: otherLib, Name: filepath.Base(otherLib), Active: false},
	}

	// Sidebar must not show physical library group header "书库与问答"; shows flat "对话".
	a.activateTab("library")
	a.m.library.ViewMode = "shelf"
	d.Resize(1080, 680)
	repaint(t, a, d)
	checkLayoutZero(t, d, "single-lib-shelf-1080")
	if hasSnapshotText(d, "书库与问答") {
		t.Fatal("sidebar must not contain legacy '书库与问答' group header")
	}
	if !hasSnapshotText(d, "对话") {
		t.Fatal("sidebar must show flat '对话' header")
	}
	if hasHitLabel(d, "打开已有书库目录") {
		t.Fatal("library view should not expose multi-library picker action")
	}

	// List view layout-zero check at both 1080x680 and 1340x860.
	a.m.library.ViewMode = "list"
	repaint(t, a, d)
	checkLayoutZero(t, d, "single-lib-list-1080")
	d.Resize(1340, 860)
	repaint(t, a, d)
	checkLayoutZero(t, d, "single-lib-list-1340")

	// Open Book Edit Modal directly from card/list action.
	a.selectLibraryBook(added.BookID)
	repaint(t, a, d)
	checkLayoutZero(t, d, "book-edit-modal-1340")
	if !hasSnapshotText(d, "编辑书籍信息") {
		t.Fatal("expected Book Edit Modal to render")
	}
	// Save metadata clearing WorkID and turning IndexOnly off with empty Title/Author must preserve Title/Author.
	a.m.library.ClassTitle = "知识治理"
	a.m.library.ClassAuthor = "作者甲"
	a.saveBookClassification(added.BookID, modelClassWith("知识治理", "作者甲", "w-1", true))
	a.saveBookClassification(added.BookID, modelClassWith("", "", "", false))
	var gotCard *views.BookCard
	for i := range a.m.library.Books {
		if a.m.library.Books[i].ID == added.BookID {
			gotCard = &a.m.library.Books[i]
			break
		}
	}
	if gotCard == nil || gotCard.Title != "知识治理" || gotCard.Author != "作者甲" || gotCard.WorkID != "" || gotCard.IndexOnly {
		t.Fatalf("unexpected book card metadata after partial save: %+v", gotCard)
	}
	a.m.library.ClassBookID = ""

	// Direct Delete Book Confirmation Modal.
	a.m.library.DeleteBookID = added.BookID
	a.m.library.DeleteBookTitle = gotCard.Title
	repaint(t, a, d)
	checkLayoutZero(t, d, "book-delete-modal-1340")
	if !hasSnapshotText(d, "确认删除《知识治理》及其本地索引？") {
		t.Fatal("expected direct delete confirmation modal text")
	}
	clickHitLabel(t, d, "确认删除")
	repaint(t, a, d)
	if a.m.library.DeleteBookID != "" {
		t.Fatal("expected DeleteBookID cleared after confirmation")
	}
	if books, _ := a.svc.Meta.ListBooks(ctx); len(books) != 1 {
		t.Fatalf("expected 1 remaining book after delete, got %d", len(books))
	}

	// Settings -> General exposes consolidated physical library management (may sit below the fold).
	a.m.settings.Category = "general"
	a.activateTab("settings")
	repaint(t, a, d)
	checkLayoutZero(t, d, "settings-library-escape-hatch")
	scrollToVisibleHit(t, a, d, "打开其他目录…")
	repaint(t, a, d)
	if !hasHitLabel(d, "打开其他目录…") || !hasHitLabel(d, "新建书库…") {
		t.Fatalf("expected library escape-hatch controls in Settings, hits=%v", hitLabels(d))
	}
}

func modelClassWith(title, author, workID string, indexOnly bool) model.BookClassification {
	return model.BookClassification{
		Title:     title,
		Author:    author,
		WorkID:    workID,
		IndexOnly: indexOnly,
		Profile:   model.ProfileNonfiction,
	}
}

func TestThreadLifecycleExportRetryAndHistoryFilter(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// Create two threads and verify rename, pin ordering, archive/unarchive, export, delete.
	if !a.startNewThread() {
		t.Fatal("startNewThread 1 failed")
	}
	th1 := a.m.thread.ThreadID
	a.renameThread(th1, "对话甲")
	time.Sleep(1100 * time.Millisecond)

	if !a.startNewThread() {
		t.Fatal("startNewThread 2 failed")
	}
	th2 := a.m.thread.ThreadID
	a.renameThread(th2, "对话乙")

	// Pin older thread -> must sort first.
	a.toggleThreadPinned(th1)
	if a.m.workspace.Threads[0].ID != th1 || !a.m.workspace.Threads[0].Pinned {
		t.Fatalf("expected pinned thread %s first, got %+v", th1, a.m.workspace.Threads)
	}

	// Archive pinned thread -> unpins and moves to Archived section in sidebar.
	a.toggleThreadArchived(th1)
	th1Disk, err := workspace.LoadThread(libDir, th1)
	if err != nil || !th1Disk.Archived || th1Disk.Pinned {
		t.Fatalf("archive did not persist cleanly: %+v err=%v", th1Disk, err)
	}
	d.Resize(1080, 680)
	repaint(t, a, d)
	checkLayoutZero(t, d, "thread-sidebar-archived-1080")
	if !hasSnapshotText(d, "已归档 (1)") {
		t.Fatal("expected collapsible '已归档 (1)' section in sidebar")
	}

	// Unarchive th1 -> returns to active list.
	a.toggleThreadArchived(th1)
	if th, _, ok := a.findThread(th1); !ok || th.Archived {
		t.Fatalf("unarchive failed: %+v ok=%v", th, ok)
	}

	// Verify failed turn is marked Failed=true, excluded from history, and regenerate replaces reply without duplicating user message.
	a.openThreadByID(th2, false)
	prov := &scriptedFailThenOKProvider{}
	a.engine = pipeline.NewEngine(a.svc.Lib, a.svc.Meta, a.svc.Lexical, a.svc.Vector, prov, a.svc.Budget)

	a.sendThreadQueryAsync("测试失败重试问题", "chat", "mock-model", "")
	a.bgWG.Wait()
	a.onWake()

	if len(a.m.thread.Messages) != 2 || !a.m.thread.Messages[1].Failed {
		t.Fatalf("expected failed assistant message, got %+v", a.m.thread.Messages)
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "thread-failed-turn-1080")
	if !hasHitLabel(d, "重试") {
		t.Fatalf("expected 重试 button on failed last turn, hits=%v", hitLabels(d))
	}

	// Regenerate last turn -> succeeds and keeps exactly 1 user + 1 assistant message.
	a.regenerateLastThreadTurn()
	a.bgWG.Wait()
	a.onWake()
	if len(a.m.thread.Messages) != 2 || a.m.thread.Messages[1].Failed {
		t.Fatalf("expected 1 user + 1 succeeded assistant after retry, got %+v", a.m.thread.Messages)
	}
	if !strings.Contains(a.m.thread.Messages[1].Text, "重试成功回答") {
		t.Fatalf("unexpected regenerated reply: %+v", a.m.thread.Messages[1])
	}

	// Next turn history must exclude failed messages.
	if hist := buildAgentHistory([]views.ThreadMessage{
		{Role: "user", Text: "q1"},
		{Role: "assistant", Text: "bad", Failed: true},
		{Role: "assistant", Text: "检索或模型调用失败：boom"},
		{Role: "user", Text: "q2"},
		{Role: "assistant", Text: "good"},
	}); len(hist) != 3 || hist[1].Content != "q2" || hist[2].Content != "good" {
		t.Fatalf("failed assistant turns leaked into history: %+v", hist)
	}

	// Export thread to Markdown.
	a.exportThread(th2)
	entries, err := os.ReadDir(filepath.Join(libDir, "export", "threads"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 exported thread file, entries=%v err=%v", entries, err)
	}
	exported, err := os.ReadFile(filepath.Join(libDir, "export", "threads", entries[0].Name()))
	if err != nil || !strings.Contains(string(exported), "重试成功回答") {
		t.Fatalf("exported thread missing content: err=%v body=%s", err, string(exported))
	}

	// Delete active thread (including while streaming) removes file and switches off deleted thread.
	blockCh := make(chan struct{})
	a.engine = pipeline.NewEngine(a.svc.Lib, a.svc.Meta, a.svc.Lexical, a.svc.Vector, &blockingStreamProvider{
		onStart: func(cb llm.StreamCallbacks) { close(blockCh) },
	}, a.svc.Budget)
	a.sendThreadQueryAsync("会被删除的流式问题", "chat", "mock-model", "")
	<-blockCh
	a.deleteThread(th2)
	a.bgWG.Wait()
	a.onWake()
	if _, _, ok := a.findThread(th2); ok {
		t.Fatal("deleted thread still in workspace.Threads")
	}
	if a.m.thread.ThreadID == th2 {
		t.Fatal("deleted thread still active")
	}
	if loaded, err := workspace.LoadThread(libDir, th2); err != nil || loaded.ID != "" {
		t.Fatalf("deleted thread still on disk: %+v err=%v", loaded, err)
	}
	if a.m.active == "thread" {
		t.Fatalf("expected active view to switch off deleted thread, got %q", a.m.active)
	}
}

type scriptedFailThenOKProvider struct {
	mu    sync.Mutex
	calls int
}

func (p *scriptedFailThenOKProvider) ChatText(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	return p.ChatStream(ctx, req, llm.StreamCallbacks{})
}

func (p *scriptedFailThenOKProvider) ChatJSON(ctx context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: "{}"}, nil
}

func (p *scriptedFailThenOKProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, nil
}

func (p *scriptedFailThenOKProvider) EstimateCost(model string, promptTokens, completionTokens int) float64 {
	return 0
}

func (p *scriptedFailThenOKProvider) ChatStream(ctx context.Context, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
	p.mu.Lock()
	p.calls++
	call := p.calls
	p.mu.Unlock()
	if call == 1 {
		return nil, context.DeadlineExceeded
	}
	// Return a direct answer after reminder check or tool call.
	if cb.OnTextDelta != nil {
		cb.OnTextDelta("重试成功回答")
	}
	return &llm.ChatResponse{Content: "重试成功回答", Model: "mock-model"}, nil
}

func TestBookSuggestionBadgeClickAdoptAndDismiss(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	ctx := context.Background()
	books, err := a.svc.Meta.ListBooks(ctx)
	if err != nil || len(books) == 0 {
		t.Fatalf("expected seeded book: %v", err)
	}
	bookID := books[0].BookID

	// Profile-only suggestion renders "有建议体裁" and clicking it opens the edit modal (not Reader).
	if err := a.svc.ApplyAISuggestedTags(ctx, bookID, nil, model.ProfileFiction); err != nil {
		t.Fatalf("ApplyAISuggestedTags: %v", err)
	}
	a.refreshAll()
	a.activateTab("library")
	a.m.library.ViewMode = "shelf"
	d.Resize(1080, 680)
	repaint(t, a, d)
	checkLayoutZero(t, d, "shelf-suggestion-badge-1080")
	if !hasHitLabel(d, "有建议体裁") {
		t.Fatalf("expected clickable 有建议体裁 badge, hits=%v", hitLabels(d))
	}
	clickHitLabel(t, d, "有建议体裁")
	repaint(t, a, d)
	if a.m.active != "library" || a.m.library.ClassBookID != bookID {
		t.Fatalf("clicking badge should open edit modal in library, got active=%q classBook=%q", a.m.active, a.m.library.ClassBookID)
	}
	checkLayoutZero(t, d, "book-suggestion-modal-1080")

	// Adopt clears suggestions from card and modal state.
	clickHitLabel(t, d, "一键采纳建议")
	repaint(t, a, d)
	card := wave4bFindBookCard(a.m.library.Books, bookID)
	if card == nil || card.Profile != model.ProfileFiction || len(card.SuggestedTags) != 0 || card.SuggestedProfile != "" {
		t.Fatalf("expected adopted profile and cleared suggestions, got %+v", card)
	}
	if len(a.m.library.ClassSuggestedTags) != 0 || a.m.library.ClassSuggestedProfile != "" {
		t.Fatalf("expected modal suggestion fields cleared, got tags=%v profile=%q", a.m.library.ClassSuggestedTags, a.m.library.ClassSuggestedProfile)
	}
	if hasHitLabel(d, "有建议体裁") || hasHitLabel(d, "有建议标签") {
		t.Fatal("suggestion badge should disappear after adopting")
	}

	// Dismiss keeps existing human profile/tags and clears new AI suggestion.
	if err := a.svc.ApplyAISuggestedTags(ctx, bookID, []string{"文学/小说"}, model.ProfileAcademic); err != nil {
		t.Fatalf("ApplyAISuggestedTags 2: %v", err)
	}
	a.refreshAll()
	a.selectLibraryBook(bookID)
	repaint(t, a, d)
	if !hasHitLabel(d, "忽略建议") {
		t.Fatalf("expected 忽略建议 button, hits=%v", hitLabels(d))
	}
	clickHitLabel(t, d, "忽略建议")
	repaint(t, a, d)
	card = wave4bFindBookCard(a.m.library.Books, bookID)
	if card == nil || card.Profile != model.ProfileFiction || len(card.Tags) != 0 || len(card.SuggestedTags) != 0 || card.SuggestedProfile != "" {
		t.Fatalf("dismiss should preserve human classification and clear suggestions, got %+v", card)
	}
}
