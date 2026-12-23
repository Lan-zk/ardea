package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/ui/views"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func hitLabels(d *app.Driver) []string {
	snap := d.Snapshot()
	out := make([]string, 0, len(snap.Hits))
	for _, h := range snap.Hits {
		if h.Label != "" {
			out = append(out, h.Label)
		}
	}
	return out
}

func seedS3Claims(t *testing.T, a *App) (bookID, sec0ID, sec1ID string) {
	t.Helper()
	ctx := context.Background()
	books, err := a.svc.Meta.ListBooks(ctx)
	if err != nil || len(books) == 0 {
		t.Fatalf("ListBooks: %v (%d)", err, len(books))
	}
	bookID = books[0].BookID
	rev := books[0].ActiveRevID
	secs, err := a.svc.Meta.ListSections(ctx, bookID, rev)
	if err != nil || len(secs) < 2 {
		t.Fatalf("ListSections: %v (%d)", err, len(secs))
	}
	sec0ID, sec1ID = secs[0].SectionID, secs[1].SectionID
	direct := model.SectionCard{
		CardID:      "card-claims-direct",
		BookID:      bookID,
		RevisionID:  rev,
		SectionID:   sec0ID,
		HeadingPath: []string{secs[0].Title},
		Summary:     "直接命题卡片",
		Mentions:    []model.Mention{{Surface: "《外部著作》", Kind: "work"}},
		Claims: []model.Claim{{
			Proposition:        "直接命题：知识处理必须逐字溯源。",
			Proposer:           "作者甲",
			AuthorStance:       model.StanceEndorse,
			Modality:           model.ModalityCertain,
			EvidenceQuote:      "知识处理引擎必须保证原典溯源可靠。",
			AnchorID:           "anc-demo-1",
			VerificationStatus: model.ClaimVerified,
		}},
		CreatedAt: time.Now(),
	}
	same := model.SectionCard{
		CardID:      "card-claims-same",
		BookID:      bookID,
		RevisionID:  rev,
		SectionID:   sec0ID,
		HeadingPath: []string{secs[0].Title},
		Summary:     "同节非直接命题卡片",
		Claims: []model.Claim{{
			Proposition:        "同节命题：译者补充说明。",
			Proposer:           "译者乙",
			AuthorStance:       model.StanceReport,
			Modality:           model.ModalityProbable,
			EvidenceQuote:      "不同学者对同一概念常有分歧。",
			VerificationStatus: model.ClaimVerified,
		}},
		CreatedAt: time.Now(),
	}
	if err := a.svc.Meta.UpsertCard(ctx, direct, "作者甲"); err != nil {
		t.Fatalf("UpsertCard direct: %v", err)
	}
	if err := a.svc.Meta.UpsertCard(ctx, same, "译者乙"); err != nil {
		t.Fatalf("UpsertCard same: %v", err)
	}
	if err := a.svc.Meta.ReplaceCardConcepts(ctx,
		map[string][]string{
			"card-claims-direct": {"concepts/provenance"},
			"card-claims-same":   {"concepts/provenance"},
		},
		map[string]map[string]bool{
			"card-claims-direct": {"concepts/provenance": true},
			"card-claims-same":   {"concepts/provenance": false},
		},
	); err != nil {
		t.Fatalf("ReplaceCardConcepts: %v", err)
	}
	a.refreshAll()
	return bookID, sec0ID, sec1ID
}

func TestWaveS3InspectorClaimsAndUnmatchedWorks(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	bookID, sec0ID, _ := seedS3Claims(t, a)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	// Wiki concept claims: direct first, same-section collapsed behind toggle.
	a.openWikiPage("concepts/provenance", false)
	a.m.inspector.Open = true
	a.m.inspector.Tab = "claims"
	repaint(t, a, d)
	checkLayoutZero(t, d, "claims-concept-collapsed")
	if !hasHitLabel(d, "观点") || !hasHitLabel(d, "显示同章相关论述 (1)") {
		t.Fatalf("missing claims tab/toggle; labels=%v", hitLabels(d))
	}
	if !hasSnapshotText(d, "直接命题：知识处理必须逐字溯源。") {
		t.Fatalf("direct claim not rendered")
	}
	if hasSnapshotText(d, "同节命题：译者补充说明。") {
		t.Fatalf("same-section claim should be collapsed by default")
	}
	if !hasSnapshotText(d, "提出者：作者甲") || !hasSnapshotText(d, "作者支持") {
		t.Fatalf("missing proposer/stance metadata")
	}

	clickHitLabel(t, d, "显示同章相关论述 (1)")
	repaint(t, a, d)
	checkLayoutZero(t, d, "claims-concept-expanded")
	if !hasSnapshotText(d, "同节命题：译者补充说明。") || !hasSnapshotText(d, "贡献者：译者乙") || !hasSnapshotText(d, "转述他人") {
		t.Fatalf("expanded same-section claim missing contributor/stance")
	}

	// Jump-to-source opens Reader for the claim's section (last rendered card is same-section).
	clickHitLabel(t, d, "定位原文")
	repaint(t, a, d)
	if a.m.active != "reader" || a.m.reader.BookID != bookID || a.m.reader.SectionID != sec0ID {
		t.Fatalf("claim jump failed: active=%q book=%q section=%q", a.m.active, a.m.reader.BookID, a.m.reader.SectionID)
	}
	if !a.m.inspector.ClaimsForSection || len(a.m.inspector.Claims) < 2 {
		t.Fatalf("reader section claims not loaded: %+v", a.m.inspector.Claims)
	}
	if hasHitLabel(d, "显示同节非直接命题 (1)") || hasHitLabel(d, "收起同节非直接命题 (1)") {
		t.Fatalf("section claims should not render same-section toggle")
	}

	// Health: unmatched external work mentions.
	a.activateTab("health")
	repaint(t, a, d)
	checkLayoutZero(t, d, "health-unmatched")
	if len(a.m.health.UnmatchedWorks) == 0 || a.m.health.UnmatchedWorks[0].Surface != "《外部著作》" {
		t.Fatalf("unmatched works not loaded: %+v", a.m.health.UnmatchedWorks)
	}
	if !hasSnapshotText(d, "延伸书单 · 书中常提及") || !hasSnapshotText(d, "《外部著作》") || !hasSnapshotText(d, "1 本书 · 1 次提及") {
		t.Fatalf("unmatched works section not rendered")
	}
	clickHitLabel(t, d, "收起")
	repaint(t, a, d)
	if hasSnapshotText(d, "《外部著作》") {
		t.Fatalf("unmatched works should collapse")
	}
}

func TestWaveS3PinboardReaderWikiSearchAndAsk(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	ctx := context.Background()
	books, _ := a.svc.Meta.ListBooks(ctx)
	bookID := books[0].BookID
	rev := books[0].ActiveRevID
	secs, _ := a.svc.Meta.ListSections(ctx, bookID, rev)
	if len(secs) < 2 {
		t.Fatalf("expected at least 2 sections, got %d", len(secs))
	}

	// 1) Pin from Reader selected paragraph.
	a.openReaderAt(bookID, secs[1].SectionID, "", "", false)
	bodyIdx := -1
	for i, p := range a.m.reader.Passages {
		if strings.Contains(p, "不同学者") {
			bodyIdx = i
			break
		}
	}
	if bodyIdx < 0 {
		t.Fatalf("body passage not found: %v", a.m.reader.Passages)
	}
	a.m.reader.SelectedPassage = bodyIdx
	repaint(t, a, d)
	checkLayoutZero(t, d, "reader-pin-actions")
	if !hasHitLabel(d, "钉入证据板") || !hasHitLabel(d, "基于选中段落继续提问") {
		t.Fatalf("reader paragraph actions missing")
	}
	clickHitLabel(t, d, "钉入证据板")
	repaint(t, a, d)
	if len(a.m.pinboard.Items) != 1 {
		t.Fatalf("expected 1 pinned item, got %d", len(a.m.pinboard.Items))
	}
	first := a.m.pinboard.Items[0]
	if first.ID == "" || !strings.HasPrefix(first.Ref.QRefID, "qref_") || !strings.Contains(first.Ref.Exact, "不同学者") {
		t.Fatalf("unexpected reader pin: %+v", first)
	}
	if got := a.m.inspector.PinboardStatus[first.ID]; got != "active" {
		t.Fatalf("expected active status, got %q", got)
	}
	persisted, err := views.LoadPinboard(libDir)
	if err != nil || len(persisted.Items) != 1 || persisted.Items[0].Ref.QRefID != first.Ref.QRefID {
		t.Fatalf("pinboard not persisted: %+v err=%v", persisted, err)
	}

	// 2) Pin from Wiki citation (distinct first-block anchor).
	blocks0, _ := a.svc.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
	bodyBlockID := ""
	for _, b := range blocks0 {
		if strings.Contains(b.RawText, "知识处理引擎") {
			bodyBlockID = b.BlockID
			break
		}
	}
	if bodyBlockID == "" {
		t.Fatalf("body block not found in first section")
	}
	if anc, aerr := a.svc.Meta.GetAnchor(ctx, "anc-demo-1"); aerr == nil && anc != nil {
		anc.BlockID = bodyBlockID
		anc.SectionID = secs[0].SectionID
		if err := a.svc.Meta.SaveAnchor(ctx, anc); err != nil {
			t.Fatalf("repair seed anchor: %v", err)
		}
	}
	a.openWikiPage("concepts/provenance", false)
	repaint(t, a, d)
	if !hasHitLabel(d, "钉入证据板") {
		t.Fatalf("wiki citation pin action missing")
	}
	scrollToHitLabel(t, a, d, "钉入证据板")
	repaint(t, a, d)
	if len(a.m.pinboard.Items) != 2 {
		t.Fatalf("expected 2 pinned items after wiki pin, got %d (status=%q)", len(a.m.pinboard.Items), a.m.status)
	}

	// 3) Search hit pin: action is wired; duplicate block dedupes cleanly.
	a.openSearchView("知识")
	repaint(t, a, d)
	checkLayoutZero(t, d, "search-pin-action")
	if !hasHitLabel(d, "钉入证据板") {
		t.Fatalf("search hit pin action missing; hits=%d", len(a.m.search.Hits))
	}
	clickHitLabel(t, d, "钉入证据板")
	repaint(t, a, d)
	if len(a.m.pinboard.Items) < 2 {
		t.Fatalf("search pin unexpectedly shrank pinboard: %d", len(a.m.pinboard.Items))
	}

	// Pinboard inspector: reorder, note edit, live verification status, ask.
	a.m.inspector.Open = true
	a.m.inspector.Tab = "pinboard"
	a.onInspectorTab("pinboard")
	repaint(t, a, d)
	checkLayoutZero(t, d, "inspector-pinboard")
	if !hasSnapshotText(d, "已核验") || !hasHitLabel(d, "仅基于证据板提问") {
		t.Fatalf("pinboard inspector missing status/ask action")
	}

	idsBefore := []string{a.m.pinboard.Items[0].ID, a.m.pinboard.Items[1].ID}
	a.editPinboardNote(idsBefore[0], "核心证据备注")
	a.movePinboardItem(idsBefore[0], 1)
	persisted, err = views.LoadPinboard(libDir)
	if err != nil || len(persisted.Items) != 2 {
		t.Fatalf("LoadPinboard after edit/move: %+v err=%v", persisted, err)
	}
	if persisted.Items[0].ID != idsBefore[1] || persisted.Items[1].ID != idsBefore[0] || persisted.Items[1].Note != "核心证据备注" {
		t.Fatalf("note/reorder not persisted: %+v", persisted.Items)
	}

	// Live verify statuses: mutate refs in memory, verify, then restore.
	it := a.m.pinboard.Items[1]
	origRef := it.Ref
	a.m.pinboard.Items[1].Ref.Exact = "不存在的文本"
	a.verifyPinboardItem(it.ID)
	if got := a.m.inspector.PinboardStatus[it.ID]; got != "needs_review" {
		t.Fatalf("expected needs_review, got %q", got)
	}
	a.m.pinboard.Items[1].Ref.BookID = "book-missing"
	a.verifyPinboardItem(it.ID)
	if got := a.m.inspector.PinboardStatus[it.ID]; got != "source_removed" {
		t.Fatalf("expected source_removed, got %q", got)
	}
	a.m.pinboard.Items[1].Ref = origRef
	a.verifyPinboardItem(it.ID)
	if got := a.m.inspector.PinboardStatus[it.ID]; got != "active" {
		t.Fatalf("expected restored active, got %q", got)
	}

	// Ask from pinboard via Inspector button.
	repaint(t, a, d)
	clickHitLabel(t, d, "仅基于证据板提问")
	repaint(t, a, d)
	if a.m.active != "thread" || len(a.m.thread.SelectedEvidence) != 2 {
		t.Fatalf("pinboard ask did not open thread with evidence: active=%q evidence=%d", a.m.active, len(a.m.thread.SelectedEvidence))
	}
	checkLayoutZero(t, d, "thread-evidence-chip")
	if !hasSnapshotText(d, "仅基于证据板提问 (2 条)") || !hasHitLabel(d, "清除证据限定") {
		t.Fatalf("evidence mode chip/clear action missing")
	}
	clickHitLabel(t, d, "清除证据限定")
	repaint(t, a, d)
	if len(a.m.thread.SelectedEvidence) != 0 {
		t.Fatalf("clear evidence did not reset SelectedEvidence")
	}

	// Ask from selected Reader paragraph.
	a.openReaderAt(bookID, secs[0].SectionID, "", "", false)
	askIdx := -1
	for i, p := range a.m.reader.Passages {
		if strings.Contains(p, "知识处理引擎") {
			askIdx = i
			break
		}
	}
	if askIdx < 0 {
		t.Fatalf("ask body passage not found: %v", a.m.reader.Passages)
	}
	a.m.reader.SelectedPassage = askIdx
	repaint(t, a, d)
	clickHitLabel(t, d, "基于选中段落继续提问")
	repaint(t, a, d)
	if a.m.active != "thread" || len(a.m.thread.SelectedEvidence) != 1 {
		t.Fatalf("passage ask failed: active=%q evidence=%d", a.m.active, len(a.m.thread.SelectedEvidence))
	}
	if !strings.Contains(a.m.thread.SelectedEvidence[0].Exact, "知识处理引擎") {
		t.Fatalf("unexpected passage evidence: %+v", a.m.thread.SelectedEvidence[0])
	}

	// Remove one pinned item.
	a.removePinboardItem(idsBefore[0])
	persisted, err = views.LoadPinboard(libDir)
	if err != nil || len(persisted.Items) != 1 {
		t.Fatalf("remove not persisted: %+v err=%v", persisted, err)
	}
}

type captureChatProvider struct {
	answer  string
	lastReq llm.ChatRequest
}

func (p *captureChatProvider) ChatText(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	p.lastReq = req
	return &llm.ChatResponse{Content: p.answer}, nil
}

func (p *captureChatProvider) ChatJSON(ctx context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	return nil, fmt.Errorf("offline test provider")
}

func (p *captureChatProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, fmt.Errorf("offline test provider")
}

func (p *captureChatProvider) EstimateCost(model string, promptTokens, completionTokens int) float64 {
	return 0
}

func TestWaveS3ThreadScopePreflightEvidenceRefsAndNoteSave(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	ctx := context.Background()
	books, _ := a.svc.Meta.ListBooks(ctx)
	bookID := books[0].BookID
	rev := books[0].ActiveRevID
	secs, _ := a.svc.Meta.ListSections(ctx, bookID, rev)
	if len(secs) < 2 {
		t.Fatalf("expected at least 2 sections, got %d", len(secs))
	}

	// Tag the book so the scope picker and preflight have a domain tag.
	if err := a.svc.SetBookClassification(ctx, bookID, model.BookClassification{
		Tags:    []string{"哲学"},
		Profile: model.ProfileNonfiction,
	}); err != nil {
		t.Fatalf("SetBookClassification: %v", err)
	}
	a.refreshAll()

	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	if !a.startNewThread() {
		t.Fatalf("startNewThread failed")
	}
	repaint(t, a, d)
	checkLayoutZero(t, d, "thread-empty")
	if !hasHitLabel(d, "提问范围") || hasHitLabel(d, "范围预检") {
		t.Fatalf("default thread composer should show 提问范围 and keep 范围预检 inside it")
	}

	// Multi-select scope picker: select tag, check preflight inside the same panel.
	clickHitLabel(t, d, "提问范围")
	repaint(t, a, d)
	checkLayoutZero(t, d, "thread-scope-picker")
	if !a.m.thread.ScopeOpen || !hasHitLabel(d, "哲学") || !hasHitLabel(d, "范围预检") {
		t.Fatalf("scope picker did not open or show tag/preflight; choices=%v hits=%v", a.m.thread.TagChoices, hitLabels(d))
	}
	clickHitLabel(t, d, "哲学")
	repaint(t, a, d)
	if len(a.m.thread.Scope.TagsAny) != 1 || a.m.thread.Scope.TagsAny[0] != "哲学" {
		t.Fatalf("tag scope not toggled: %+v", a.m.thread.Scope)
	}
	if len(a.m.thread.ProfileChoices) == 0 || a.m.thread.ProfileChoices[0] != model.ProfileNonfiction {
		t.Fatalf("profile choices not populated: %v", a.m.thread.ProfileChoices)
	}
	if !hasHitLabel(d, "提问范围 (1)") {
		t.Fatalf("scope count not reflected on button")
	}

	// Local preflight probe.
	a.m.thread.Input = "知识"
	repaint(t, a, d)
	if a.m.thread.Preflight == nil {
		clickHitLabel(t, d, "范围预检")
		repaint(t, a, d)
	}
	if a.m.thread.Preflight == nil {
		t.Fatalf("preflight result missing")
	}
	if a.m.thread.Preflight.TotalHits == 0 {
		t.Fatalf("expected lexical preflight hits, got %+v", a.m.thread.Preflight)
	}
	if a.m.thread.Preflight.TagCounts["哲学"] == 0 {
		t.Fatalf("expected 哲学 tag count, got %+v", a.m.thread.Preflight.TagCounts)
	}
	if !hasSnapshotText(d, "本地预检") {
		t.Fatalf("preflight panel not rendered")
	}

	// Build two verified QueryRefs from the two source blocks.
	a.openReaderAt(bookID, secs[0].SectionID, "", "", false)
	ref1, _, ok1 := a.queryRefForPassage(0)
	a.openReaderAt(bookID, secs[1].SectionID, "", "", false)
	ref2, _, ok2 := a.queryRefForPassage(0)
	if !ok1 || !ok2 {
		t.Fatalf("failed to build QueryRefs: ok1=%v ok2=%v", ok1, ok2)
	}

	// Send with SelectedEvidence; fake model cites both qrefs.
	fake := &captureChatProvider{answer: fmt.Sprintf("证据一 [^%s]；证据二 [^%s]。", ref1.QRefID, ref2.QRefID)}
	a.engine = pipeline.NewEngine(a.svc.Lib, a.svc.Meta, a.svc.Lexical, a.svc.Vector, fake, a.svc.Budget)
	a.activateTab("thread")
	a.m.thread.SelectedEvidence = []views.QueryRef{ref1, ref2}
	a.m.thread.Input = "请对比两段证据"
	repaint(t, a, d)
	checkLayoutZero(t, d, "thread-evidence-scope")
	if !a.m.thread.ScopeOpen {
		a.m.thread.ScopeOpen = true
	}
	repaint(t, a, d)

	a.sendThreadQueryAsync("请对比两段证据", "chat", "fake-model", "")
	a.bgWG.Wait()
	a.onWake()
	if strings.Contains(a.m.status, "失败") {
		t.Fatalf("selected-evidence query failed: status=%q", a.m.status)
	}
	var assistant views.ThreadMessage
	var userMsg views.ThreadMessage
	for _, m := range a.m.thread.Messages {
		if m.Role == "assistant" {
			assistant = m
		} else if m.Role == "user" {
			userMsg = m
		}
	}
	if len(assistant.QueryRefs) != 2 {
		t.Fatalf("expected 2 query refs on assistant, got %d: %+v", len(assistant.QueryRefs), assistant)
	}
	if userMsg.ScopeSummary == "" || !strings.Contains(userMsg.ScopeSummary, "哲学") || len(userMsg.ScopeBookIDs) == 0 || userMsg.ScopeBookIDs[0] != bookID {
		t.Fatalf("user scope summary/book ids not persisted in message: %+v", userMsg)
	}
	if assistant.ScopeSummary != userMsg.ScopeSummary {
		t.Fatalf("assistant scope summary mismatch: %q vs %q", assistant.ScopeSummary, userMsg.ScopeSummary)
	}
	if len(fake.lastReq.Messages) == 0 || !strings.Contains(fake.lastReq.Messages[len(fake.lastReq.Messages)-1].Content, ref1.QRefID) {
		t.Fatalf("SelectedEvidence not passed into prompt: %+v", fake.lastReq.Messages)
	}

	// Thread persistence includes QueryRefs + scope fields.
	loaded, err := views.LoadWorkspaceData(libDir)
	if err != nil {
		t.Fatalf("LoadWorkspaceData: %v", err)
	}
	foundPersisted := false
	for _, th := range loaded.Threads {
		if th.ID != a.m.thread.ThreadID {
			continue
		}
		for _, m := range th.Messages {
			if m.Role == "assistant" && len(m.QueryRefs) == 2 && m.ScopeSummary == userMsg.ScopeSummary {
				foundPersisted = true
			}
		}
	}
	if !foundPersisted {
		t.Fatalf("thread message scope/query refs not persisted to workspace: %+v", loaded.Threads)
	}

	// Assistant message renders qref chips alongside anchor chips and saves as note via UI.
	a.openThreadByID(a.m.thread.ThreadID, false)
	repaint(t, a, d)
	checkLayoutZero(t, d, "thread-qref-chips")
	if !hasHitLabel(d, ref1.QRefID) {
		t.Fatalf("qref chip for %s not rendered", ref1.QRefID)
	}
	if !hasHitLabel(d, "保存为笔记") {
		t.Fatalf("save-as-note action missing")
	}
	clickHitLabel(t, d, "保存为笔记")
	repaint(t, a, d)
	notePath := filepath.Join(a.svc.Lib.WikiDir(), "notes", "thread-"+assistant.ID+".md")
	raw, err := os.ReadFile(notePath)
	if err != nil {
		t.Fatalf("promoted note missing at %s: %v", notePath, err)
	}
	if strings.Contains(string(raw), ref1.QRefID) || strings.Contains(string(raw), ref2.QRefID) {
		t.Fatalf("promoted note still contains qref ids:\n%s", string(raw))
	}
	if !strings.Contains(string(raw), "a_") {
		t.Fatalf("promoted note missing minted anchors:\n%s", string(raw))
	}

	// qref chip click verifies status and jumps to Reader block.
	clickHitLabel(t, d, ref1.QRefID)
	repaint(t, a, d)
	if a.m.active != "reader" || a.m.reader.TargetBlockID != ref1.BlockID {
		t.Fatalf("qref click did not jump to block: active=%q target=%q", a.m.active, a.m.reader.TargetBlockID)
	}
	if got := a.m.thread.QueryRefStatus[ref1.QRefID]; got != "active" {
		t.Fatalf("qref click did not verify active: %q", got)
	}
}
