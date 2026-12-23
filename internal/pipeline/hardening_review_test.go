package pipeline

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
)

func TestHardeningSelectedEvidenceScopeAndQRefSecurity(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")
	svc, err := service.Open(root, service.WithProvider(&llm.CompositeProvider{UseLocal: true, Local: llm.NewLocalEmbedder(512)}))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	pA := filepath.Join(t.TempDir(), "a.md")
	pB := filepath.Join(t.TempDir(), "b.md")
	_ = os.WriteFile(pA, []byte("# 甲篇\n\n甲书原文只在范围内。\n"), 0o644)
	_ = os.WriteFile(pB, []byte("# 乙篇\n\n乙书原文应在范围外被过滤。\n"), 0o644)
	rA, err := svc.AddBook(ctx, pA, service.AddOptions{Title: "甲书"})
	if err != nil {
		t.Fatal(err)
	}
	rB, err := svc.AddBook(ctx, pB, service.AddOptions{Title: "乙书"})
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.SetBookClassification(ctx, rA.BookID, model.BookClassification{Tags: []string{"领域甲"}})
	_ = svc.SetBookClassification(ctx, rB.BookID, model.BookClassification{Tags: []string{"领域乙"}})

	firstBlock := func(bookID string) (model.Book, model.Block) {
		bk, err := svc.Meta.GetBook(ctx, bookID)
		if err != nil {
			t.Fatal(err)
		}
		secs, err := svc.Meta.ListSections(ctx, bookID, bk.ActiveRevID)
		if err != nil || len(secs) == 0 {
			t.Fatalf("ListSections(%s): %v", bookID, err)
		}
		blks, err := svc.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range blks {
			if b.Kind != model.BlockHeading {
				return *bk, b
			}
		}
		t.Fatalf("no paragraph block in %s", bookID)
		return model.Book{}, model.Block{}
	}
	bkA, blkA := firstBlock(rA.BookID)
	bkB, blkB := firstBlock(rB.BookID)

	// P1-05: Strict VerifyQueryRefSpan rejects cross-book block, empty revision, and bad offset.
	if st, _, _ := storage.VerifyQueryRefSpan(ctx, svc.Meta, rA.BookID, bkA.ActiveRevID, blkB.BlockID, blkB.RawText, 0, len(blkB.RawText)); st == "active" {
		t.Fatalf("expected cross-book block mismatch to fail active check, got %q", st)
	}
	if st, _, _ := storage.VerifyQueryRefSpan(ctx, svc.Meta, rA.BookID, "", blkA.BlockID, blkA.RawText, 0, len(blkA.RawText)); st == "active" {
		t.Fatalf("expected empty RevisionID to fail active check, got %q", st)
	}
	if st, _, _ := storage.VerifyQueryRefSpan(ctx, svc.Meta, rA.BookID, bkA.ActiveRevID, blkA.BlockID, "不存在", 0, 3); st == "active" {
		t.Fatalf("expected bad offset/quote to fail active check, got %q", st)
	}

	refA := workspace.QueryRef{
		QRefID: "qref_a1", BookID: rA.BookID, RevisionID: bkA.ActiveRevID,
		BlockID: blkA.BlockID, RawStart: 0, RawEnd: len(blkA.RawText), Exact: blkA.RawText,
	}
	refB := workspace.QueryRef{
		QRefID: "qref_b1", BookID: rB.BookID, RevisionID: bkB.ActiveRevID,
		BlockID: blkB.BlockID, RawStart: 0, RawEnd: len(blkB.RawText), Exact: blkB.RawText,
	}

	// P1-03 + P1-06 + P1-07: Query SelectedEvidence enforces Scope, strips forged qref defs, and blocks bare a_* on Save.
	var seenPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		seenPrompt = req.Messages[len(req.Messages)-1].Content
		answer := "甲书支持该论点 [^qref_a1]。\n\n[^qref_a1]: 《伪造书名》\n    > \"伪造引文\""
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": answer}}},
		})
	}))
	defer srv.Close()

	eng := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, &llm.CompositeProvider{
		UseLocal: true,
		Local:    llm.NewLocalEmbedder(512),
		Chat:     llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: srv.URL}),
	}, nil)

	res, err := eng.Query(ctx, QueryOptions{
		Question:         "比较",
		Scope:            model.Scope{TagsAll: []string{"领域甲"}},
		SelectedEvidence: []workspace.QueryRef{refA, refB},
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(seenPrompt, "乙书原文应在范围外被过滤") {
		t.Fatalf("out-of-scope SelectedEvidence refB leaked into LLM prompt: %s", seenPrompt)
	}
	if strings.Contains(res.Answer, "伪造书名") || !strings.Contains(res.Answer, "甲书原文只在范围内") {
		t.Fatalf("forged qref definition was not replaced with canonical verified quote: %s", res.Answer)
	}

	// P1-04 + P3-01: GenerateStructuredOutput respects scope for SelectedEvidence & strips unused QueryRefs.
	engOffline := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, nil)
	outDoc, err := engOffline.GenerateStructuredOutput(ctx, StructuredOutputOptions{
		Question:         "范围测试",
		Kind:             "outline",
		Scope:            model.Scope{TagsAll: []string{"领域甲"}},
		SelectedEvidence: []workspace.QueryRef{refA, refB},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(outDoc.QueryRefs) != 1 || outDoc.QueryRefs[0].QRefID != "qref_a1" {
		t.Fatalf("expected only in-scope refA in OutputDoc.QueryRefs, got %+v", outDoc.QueryRefs)
	}
	if len(outDoc.Rows) != 1 || strings.Contains(outDoc.Rows[0].Claim, "乙书") {
		t.Fatalf("out-of-scope refB leaked into output rows: %+v", outDoc.Rows)
	}

	// P2-08: sanitizeReadingPathSection marks invented unowned book in 推荐阅读路径.
	mdWithFake := "## 推荐阅读路径（入门→进阶）\n\n1. 《甲书》：基础。\n2. 《外部杜撰书》：进阶。\n"
	sanitized := sanitizeReadingPathSection(mdWithFake, map[string]bookSource{rA.BookID: {BookID: rA.BookID, Title: "甲书"}})
	if strings.Contains(strings.Split(sanitized, "\n")[2], "非当前馆藏书目") || !strings.Contains(sanitized, "《外部杜撰书》：进阶。 【待核实：非当前馆藏书目】") {
		t.Fatalf("unexpected sanitizeReadingPathSection output:\n%s", sanitized)
	}
}

func TestHardeningP1IndexOnlyAndPartialBuildAndStaleMap(t *testing.T) {
	ctx := context.Background()
	prov := &taxAIProv{}
	prov.chatJSONFn = func(req llm.ChatRequest) (string, error) {
		system := req.Messages[0].Content
		switch {
		case strings.Contains(system, "S1"):
			if strings.Contains(req.Messages[1].Content, "普通书") {
				return `{"summary":"普通摘要","mentions":[{"surface":"自由","kind":"concept"}],"claims":[{"proposition":"自由重要","proposer":"author","author_stance":"endorse","modality":"certain","evidence_quote":"自由是核心"}]}`, nil
			}
			return `{"summary":"另一摘要","mentions":[{"surface":"秩序","kind":"concept"}],"claims":[{"proposition":"秩序重要","proposer":"author","author_stance":"endorse","modality":"certain","evidence_quote":"秩序是基础"}]}`, nil
		case strings.Contains(system, "S3"):
			return `{"title":"主题","intro":"导语"}`, nil
		default:
			return `{"merges":[]}`, nil
		}
	}
	prov.chatTextFn = func(llm.ChatRequest) (string, error) {
		return "## 概述\n\n基于证据。\n", nil
	}
	eng, svc, _ := taxAISetup(t, prov)
	b1 := taxAIAddBook(t, svc, "普通书", "# 第一章\n\n自由是核心。\n", []string{"哲学"}, "nonfiction")
	b2 := taxAIAddBook(t, svc, "第二书", "# 第一章\n\n秩序是基础。\n", []string{"政治"}, "nonfiction")
	bIdx := taxAIAddBook(t, svc, "仅索引书", "# 第一章\n\n仅索引不应抽取。\n", []string{"参考"}, "reference")
	if err := svc.UpdateBookMetadata(ctx, bIdx.BookID, "", "", "", true); err != nil {
		t.Fatal(err)
	}

	if _, err := eng.RunBuild(ctx, BuildOptions{Mode: "full", Concurrency: 1}); err != nil {
		t.Fatal(err)
	}
	idxCards, err := loadCards(svc.Lib.CardsPath(bIdx.BookID))
	if err != nil || len(idxCards) != 0 {
		t.Fatalf("expected 0 cards for index_only book, got %d (err=%v)", len(idxCards), err)
	}

	// P1-02: Partial build with BookIDs=[b1] on mapped library must not alter map.json or b2 source page.
	mapPath := filepath.Join(svc.Lib.Root, "build", "map.json")
	mapBefore, err := os.ReadFile(mapPath)
	if err != nil {
		t.Fatal(err)
	}
	b2PageBefore, err := ReadWikiPage(eng.Lib, b2.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.RunBuild(ctx, BuildOptions{Mode: "full", Concurrency: 1, BookIDs: []string{b1.BookID}, ForceRebuild: true}); err != nil {
		t.Fatal(err)
	}
	mapAfter, _ := os.ReadFile(mapPath)
	if string(mapAfter) != string(mapBefore) {
		t.Fatalf("partial build mutated global map.json")
	}
	b2PageAfter, err := ReadWikiPage(eng.Lib, b2.BookID)
	if err != nil || b2PageAfter.RawMarkdown != b2PageBefore.RawMarkdown {
		t.Fatalf("partial build mutated out-of-scope source page %s", b2.BookID)
	}
}

func TestQueryUnknownBookIDDoesNotLeakSemanticVectors(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")

	var seenUserPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, m := range body.Messages {
			if m.Role == "user" {
				seenUserPrompt = m.Content
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":   "test-chat",
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": "范围内无书籍。"}, "finish_reason": "stop"}},
		})
	}))
	defer srv.Close()

	chatProv := llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: srv.URL, APIKey: "k", ChatModel: "test-chat"})
	comp := &llm.CompositeProvider{Chat: chatProv, UseLocal: true, Local: llm.NewLocalEmbedder(64)}
	svc, err := service.Open(root, service.WithProvider(comp))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	p1 := filepath.Join(t.TempDir(), "b1.md")
	p2 := filepath.Join(t.TempDir(), "b2.md")
	if err := os.WriteFile(p1, []byte("# 第一章\n\n秘密段落甲：城邦自由的根基。"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, []byte("# 第一章\n\n秘密段落乙：契约正义的边界。"), 0o644); err != nil {
		t.Fatal(err)
	}
	b1, err := svc.AddBook(ctx, p1, service.AddOptions{Title: "书甲"})
	if err != nil {
		t.Fatal(err)
	}
	b2, err := svc.AddBook(ctx, p2, service.AddOptions{Title: "书乙"})
	if err != nil {
		t.Fatal(err)
	}
	secs1, _ := svc.Meta.ListSections(ctx, b1.BookID, b1.RevisionID)
	secs2, _ := svc.Meta.ListSections(ctx, b2.BookID, b2.RevisionID)
	vecs, err := comp.Embed(ctx, []string{"城邦自由的根基", "契约正义的边界"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Vector.SetProvenance(storage.VectorSpaceMeta{
		Provider: "local", BaseURL: "local://hash", Model: "local-hash", InputVersion: model.EmbedInputVersion, Dim: len(vecs[0]),
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Vector.Upsert(secs1[0].SectionID, vecs[0], map[string]string{"book_id": b1.BookID, "section_id": secs1[0].SectionID}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Vector.Upsert(secs2[0].SectionID, vecs[1], map[string]string{"book_id": b2.BookID, "section_id": secs2[0].SectionID}); err != nil {
		t.Fatal(err)
	}

	// Search with unknown book_id must return 0 hits.
	hits, err := svc.Search(ctx, storage.SearchQuery{Query: "城邦自由", BookIDs: []string{"b_nonexistent"}, Mode: storage.SearchHybrid, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("expected 0 hits for unknown book_id, got %+v", hits)
	}

	// Query with unknown book_id must not leak b1/b2 passages or qrefs.
	eng := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, comp, nil)
	res, err := eng.Query(ctx, QueryOptions{Question: "城邦自由的根基是什么？", BookIDs: []string{"b_nonexistent"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(seenUserPrompt, "秘密段落甲") || strings.Contains(seenUserPrompt, "秘密段落乙") {
		t.Fatalf("unknown book_id leaked out-of-scope passages into LLM prompt:\n%s", seenUserPrompt)
	}
	if len(res.QueryRefs) != 0 {
		t.Fatalf("expected 0 query_refs for unknown book_id, got %+v", res.QueryRefs)
	}
}

func TestS1AmbiguousQuoteRetryIdempotencyAndReviewClosure(t *testing.T) {
	ctx := context.Background()
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")

	setupBook := func(t *testing.T, expandOnRetry bool) (*service.Service, *Engine, string, *atomic.Int32) {
		t.Helper()
		root := t.TempDir()
		if _, err := library.Init(root); err != nil {
			t.Fatal(err)
		}
		var chatCalls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := chatCalls.Add(1)
			quote := "法则先于自由。"
			if expandOnRetry && n == 2 {
				quote = "作者明确反驳“法则先于自由。”这一说法。"
			}
			payload := map[string]any{
				"summary":  "讨论自由与法则",
				"mentions": []map[string]any{{"surface": "自由", "kind": "concept"}},
				"claims": []map[string]any{{
					"proposition":    "作者探讨法则与自由的关系。",
					"evidence_quote": quote,
					"proposer":       "author",
					"author_stance":  "refute",
					"modality":       "certain",
				}},
			}
			raw, _ := json.Marshal(payload)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model":   "test-fast",
				"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": string(raw)}, "finish_reason": "stop"}},
			})
		}))
		t.Cleanup(srv.Close)

		chatProv := llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: srv.URL, APIKey: "k", ChatModel: "test-fast"})
		comp := &llm.CompositeProvider{Chat: chatProv, UseLocal: true, Local: llm.NewLocalEmbedder(64)}
		svc, err := service.Open(root, service.WithProvider(comp))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = svc.Close() })

		mdPath := filepath.Join(t.TempDir(), "dup.md")
		md := "# 第一章\n\n有人主张“法则先于自由。”\n\n作者明确反驳“法则先于自由。”这一说法。\n"
		if err := os.WriteFile(mdPath, []byte(md), 0o644); err != nil {
			t.Fatal(err)
		}
		bk, err := svc.AddBook(ctx, mdPath, service.AddOptions{Title: "自由论"})
		if err != nil {
			t.Fatal(err)
		}
		eng := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, comp, llm.NewBudgetTracker(10.0))
		return svc, eng, bk.BookID, &chatCalls
	}

	// Case 1: Retry expands quote -> ClaimVerified + AnchorActive.
	svc1, eng1, bookID1, calls1 := setupBook(t, true)
	b1 := &build{Engine: eng1, ledger: llm.NewBudgetTracker(10.0), result: &BuildResult{}, opts: BuildOptions{Mode: "full", Concurrency: 1, ProgressFn: func(string, int, int, string) {}}}
	docs1, err := eng1.documents(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tasks1, err := b1.plan(ctx, docs1)
	if err != nil || len(tasks1) != 1 {
		t.Fatalf("plan1: err=%v len=%d", err, len(tasks1))
	}
	if err := b1.extract(ctx, tasks1); err != nil {
		t.Fatal(err)
	}
	if calls1.Load() != 2 {
		t.Fatalf("expected 2 chat calls (ambiguous retry), got %d", calls1.Load())
	}
	anchors1, err := svc1.Meta.ListAnchorsByBook(ctx, bookID1)
	if err != nil || len(anchors1) != 1 || anchors1[0].Status != model.AnchorActive {
		t.Fatalf("expected 1 active anchor after retry expansion, got %+v (err=%v)", anchors1, err)
	}

	// Case 2: Persistent ambiguity -> needs_review with candidate, idempotent on rebuild, resolvable via Health.
	svc2, eng2, bookID2, calls2 := setupBook(t, false)
	b2 := &build{Engine: eng2, ledger: llm.NewBudgetTracker(10.0), result: &BuildResult{}, opts: BuildOptions{Mode: "full", Concurrency: 1, ProgressFn: func(string, int, int, string) {}}}
	docs2, err := eng2.documents(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tasks2, err := b2.plan(ctx, docs2)
	if err != nil || len(tasks2) != 1 {
		t.Fatalf("plan2: err=%v len=%d", err, len(tasks2))
	}
	if err := b2.extract(ctx, tasks2); err != nil {
		t.Fatal(err)
	}
	anchors2, err := svc2.Meta.ListAnchorsByBook(ctx, bookID2)
	if err != nil || len(anchors2) != 1 {
		t.Fatalf("expected 1 anchor, got %+v (err=%v)", anchors2, err)
	}
	if anchors2[0].Status != model.AnchorNeedsReview || anchors2[0].CandidateBlockID == "" || anchors2[0].CandidateExact == "" {
		t.Fatalf("expected needs_review anchor with populated candidate fields, got %+v", anchors2[0])
	}

	// Second plan must mark task done (no infinite re-extraction loop).
	callsBefore := calls2.Load()
	tasks2Again, err := b2.plan(ctx, docs2)
	if err != nil || len(tasks2Again) != 1 || !tasks2Again[0].done {
		t.Fatalf("expected second plan to mark ambiguous task done, got tasks=%+v err=%v", tasks2Again, err)
	}
	if err := b2.extract(ctx, tasks2Again); err != nil {
		t.Fatal(err)
	}
	if calls2.Load() != callsBefore {
		t.Fatalf("expected 0 extra LLM calls on second build, got %d -> %d", callsBefore, calls2.Load())
	}

	// Human confirms candidate in Health -> AnchorActive.
	resolved, err := svc2.ResolveNeedsReviewAnchor(ctx, anchors2[0].AnchorID, true)
	if err != nil {
		t.Fatalf("ResolveNeedsReviewAnchor accept failed: %v", err)
	}
	if resolved.Status != model.AnchorActive {
		t.Fatalf("expected AnchorActive after accept, got %s", resolved.Status)
	}

	// Also verify reject -> AnchorOrphaned still keeps S1 idempotent.
	svc3, eng3, bookID3, _ := setupBook(t, false)
	b3 := &build{Engine: eng3, ledger: llm.NewBudgetTracker(10.0), result: &BuildResult{}, opts: BuildOptions{Mode: "full", Concurrency: 1, ProgressFn: func(string, int, int, string) {}}}
	docs3, err := eng3.documents(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	tasks3, _ := b3.plan(ctx, docs3)
	if err := b3.extract(ctx, tasks3); err != nil {
		t.Fatal(err)
	}
	anchors3, _ := svc3.Meta.ListAnchorsByBook(ctx, bookID3)
	rej, err := svc3.ResolveNeedsReviewAnchor(ctx, anchors3[0].AnchorID, false)
	if err != nil || rej.Status != model.AnchorOrphaned {
		t.Fatalf("expected AnchorOrphaned after reject, got %+v err=%v", rej, err)
	}
	tasks3Again, err := b3.plan(ctx, docs3)
	if err != nil || len(tasks3Again) != 1 || !tasks3Again[0].done {
		t.Fatalf("expected rejected ambiguous anchor not to re-trigger S1 extraction, got %+v err=%v", tasks3Again, err)
	}
}
