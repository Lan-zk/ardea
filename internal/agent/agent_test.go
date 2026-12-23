package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
)

func setupTestLibrary(t *testing.T) (*service.Service, string) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	mdPath := filepath.Join(t.TempDir(), "gift.md")
	content := "# 第一章 礼物的本质\n\n礼物是无偿的，不可等价交换。馈赠建立在人情与互惠之上。\n\n# 第二章 交换的边界\n\n商品交换遵循等价原则，与礼物不同。\n"
	if err := os.WriteFile(mdPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := svc.AddBook(ctx, mdPath, service.AddOptions{Title: "礼物论"})
	if err != nil {
		t.Fatal(err)
	}
	return svc, res.BookID
}

type scriptStep func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error)

type scriptStreamProvider struct {
	mu    sync.Mutex
	calls []llm.ChatRequest
	step  scriptStep
}

func (p *scriptStreamProvider) ChatText(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	return p.ChatStream(ctx, req, llm.StreamCallbacks{})
}

func (p *scriptStreamProvider) ChatJSON(ctx context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: `{}`, Model: "mock-model"}, nil
}

func (p *scriptStreamProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, nil
}

func (p *scriptStreamProvider) EstimateCost(model string, promptTokens, completionTokens int) float64 {
	return 0
}

func (p *scriptStreamProvider) ChatStream(ctx context.Context, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	idx := len(p.calls)
	p.calls = append(p.calls, req)
	p.mu.Unlock()
	return p.step(idx, req, cb)
}

func TestAgentMultiStepToolCallsStreamingAndZeroAnchorMutation(t *testing.T) {
	ctx := context.Background()
	svc, bookID := setupTestLibrary(t)

	bk, err := svc.Meta.GetBook(ctx, bookID)
	if err != nil {
		t.Fatal(err)
	}
	secs, err := svc.Meta.ListSections(ctx, bookID, bk.ActiveRevID)
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections: %v (%d)", err, len(secs))
	}

	var mintedQRef string
	prov := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			switch callIdx {
			case 0:
				if len(req.Tools) == 0 {
					return nil, errors.New("expected tools in initial request")
				}
				return &llm.ChatResponse{
					Model:        "gpt-test",
					FinishReason: "tool_calls",
					ToolCalls: []llm.ToolCall{{
						ID:        "call_1",
						Name:      "search_passages",
						Arguments: `{"query":"礼物 无偿"}`,
					}},
				}, nil
			case 1:
				lastMsg := req.Messages[len(req.Messages)-1]
				if lastMsg.Role != "tool" || !strings.Contains(lastMsg.Content, "qref_") {
					return nil, fmt.Errorf("expected qref_ in search_passages result, got: %s", lastMsg.Content)
				}
				idx := strings.Index(lastMsg.Content, "qref_")
				end := idx
				for end < len(lastMsg.Content) && (lastMsg.Content[end] == '_' || (lastMsg.Content[end] >= 'a' && lastMsg.Content[end] <= 'z') || (lastMsg.Content[end] >= '0' && lastMsg.Content[end] <= '9')) {
					end++
				}
				mintedQRef = lastMsg.Content[idx:end]
				return &llm.ChatResponse{
					Model:        "gpt-test",
					FinishReason: "tool_calls",
					ToolCalls: []llm.ToolCall{{
						ID:        "call_2",
						Name:      "read_section",
						Arguments: fmt.Sprintf(`{"book_id":%q,"section_id":%q}`, bookID, secs[0].SectionID),
					}},
				}, nil
			case 2:
				lastMsg := req.Messages[len(req.Messages)-1]
				if lastMsg.Role != "tool" || strings.Contains(lastMsg.Content, "章节目录") {
					return nil, fmt.Errorf("expected section body (not TOC) from read_section, got: %s", lastMsg.Content)
				}
				fallthrough
			default:
				answer := fmt.Sprintf("礼物具有无偿性[^%s]，并非幻觉[^qref_forged123][^a_forged999]。", mintedQRef)
				if cb.OnTextDelta != nil {
					cb.OnTextDelta("礼物具有无偿性")
					cb.OnTextDelta(fmt.Sprintf("[^%s]，并非幻觉[^qref_forged123][^a_forged999]。", mintedQRef))
				}
				return &llm.ChatResponse{
					Content:      answer,
					Model:        "gpt-test",
					FinishReason: "stop",
					CostUSD:      0.002,
				}, nil
			}
		},
	}

	var events []Event
	var streamed strings.Builder
	runner := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil)
	res, err := runner.Run(ctx, RunRequest{
		Question: "礼物的本质是什么？",
		OnEvent: func(ev Event) {
			events = append(events, ev)
			if ev.Kind == EventTextDelta {
				streamed.WriteString(ev.Delta)
			}
		},
	})
	if err != nil {
		t.Fatalf("Runner.Run failed: %v", err)
	}
	if mintedQRef == "" {
		t.Fatal("expected search_passages to mint a qref")
	}
	if len(res.Trace) != 2 {
		t.Fatalf("expected 2 trace steps, got %+v", res.Trace)
	}
	if res.Trace[0].Tool != "search_passages" || res.Trace[1].Tool != "read_section" {
		t.Fatalf("unexpected trace tools: %+v", res.Trace)
	}
	if !strings.Contains(streamed.String(), "礼物具有无偿性") {
		t.Fatalf("expected streamed deltas, got %q", streamed.String())
	}
	if !strings.Contains(res.Answer, "[^"+mintedQRef+"]") {
		t.Fatalf("expected valid qref in answer, got %q", res.Answer)
	}
	if strings.Contains(res.Answer, "[^qref_forged123]") || strings.Contains(res.Answer, "[^a_forged999]") {
		t.Fatalf("forged citations should be quarantined, got %q", res.Answer)
	}
	if !strings.Contains(res.Answer, "【待核实：原引用无效】") {
		t.Fatalf("expected quarantine marker for forged citations, got %q", res.Answer)
	}
	if len(res.QueryRefs) != 1 || res.QueryRefs[0].QRefID != mintedQRef {
		t.Fatalf("expected 1 persisted QueryRef (%s), got %+v", mintedQRef, res.QueryRefs)
	}

	// Verify zero writes to build/anchors/ or SQLite anchors.
	anchors, err := svc.Meta.ListAnchorsByBook(ctx, bookID)
	if err != nil {
		t.Fatal(err)
	}
	if len(anchors) != 0 {
		t.Fatalf("expected 0 anchors in SQLite, got %d", len(anchors))
	}
	anchorFiles, _ := filepath.Glob(filepath.Join(svc.Lib.Root, "build", "anchors", "*"))
	if len(anchorFiles) != 0 {
		t.Fatalf("expected 0 files in build/anchors/, got %v", anchorFiles)
	}

	var sawTurnStart, sawTurnEnd, sawToolStart, sawToolEnd bool
	for _, ev := range events {
		switch ev.Kind {
		case EventTurnStart:
			sawTurnStart = true
		case EventTurnEnd:
			sawTurnEnd = true
		case EventToolStart:
			sawToolStart = true
		case EventToolEnd:
			sawToolEnd = true
		}
	}
	if !sawTurnStart || !sawTurnEnd || !sawToolStart || !sawToolEnd {
		t.Fatalf("missing expected lifecycle events: start=%v end=%v toolStart=%v toolEnd=%v", sawTurnStart, sawTurnEnd, sawToolStart, sawToolEnd)
	}
}

func TestAgentMultiTurnHistoryStripsOldFootnotes(t *testing.T) {
	ctx := context.Background()
	svc, _ := setupTestLibrary(t)

	prov := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			return &llm.ChatResponse{Content: "第二轮回答。", Model: "gpt-test", FinishReason: "stop"}, nil
		},
	}

	runner := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil)
	res, err := runner.Run(ctx, RunRequest{
		Question: "它和商品交换有什么区别？",
		History: []HistoryTurn{
			{Role: "user", Content: "礼物的本质是什么？"},
			{
				Role:    "assistant",
				Content: "礼物是无偿的[^qref_old1]。\n\n[^qref_old1]: 《礼物论》 § 第一章\n    > \"旧引文\"",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(prov.calls) != 2 {
		t.Fatalf("expected 2 calls (multi-turn zero-tool reminder), got %d", len(prov.calls))
	}
	if res.PartialReason == "" {
		t.Fatal("expected PartialReason set when multi-turn follow-up finishes with 0 tool calls")
	}
	var sawOldBody, sawOldFootnoteDef bool
	for _, msg := range prov.calls[0].Messages {
		if msg.Role == "assistant" {
			if strings.Contains(msg.Content, "礼物是无偿的") {
				sawOldBody = true
			}
			if strings.Contains(msg.Content, "[^qref_old1]:") || strings.Contains(msg.Content, "旧引文") {
				sawOldFootnoteDef = true
			}
		}
	}
	if !sawOldBody {
		t.Fatal("expected turn 1 assistant body in turn 2 history")
	}
	if sawOldFootnoteDef {
		t.Fatal("expected old footnote definitions to be stripped from history")
	}
}

func TestAgentSelectedEvidenceFastPathAndScopeIntersection(t *testing.T) {
	ctx := context.Background()
	svc, bookID := setupTestLibrary(t)

	md2 := filepath.Join(t.TempDir(), "other.md")
	if err := os.WriteFile(md2, []byte("# 序言\n\n这是另一本书。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := svc.AddBook(ctx, md2, service.AddOptions{Title: "他山之石"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetBookClassification(ctx, bookID, model.BookClassification{Tags: []string{"humanities"}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetBookClassification(ctx, res2.BookID, model.BookClassification{Tags: []string{"science"}}); err != nil {
		t.Fatal(err)
	}

	hits, err := svc.Lexical.Search(ctx, storage.SearchQuery{Query: "礼物", BookIDs: []string{bookID}, Limit: 3})
	if err != nil || len(hits) == 0 {
		t.Fatalf("Lexical.Search: %v (%d)", err, len(hits))
	}
	w, err := svc.Meta.GetAttributionWindow(ctx, hits[0].BlockID, 1)
	if err != nil || w == nil {
		t.Fatalf("GetAttributionWindow: %v", err)
	}
	selRef := workspace.QueryRef{
		QRefID:      "qref_sel1",
		BookID:      bookID,
		RevisionID:  w.Book.ActiveRevID,
		BlockID:     w.Target.BlockID,
		RawStart:    0,
		RawEnd:      len(w.Target.RawText),
		Exact:       w.Target.RawText,
		SectionPath: w.Section.HeadingPath,
		PageLabel:   w.Target.PageLabel,
	}

	prov := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			if len(req.Tools) != 0 {
				return nil, fmt.Errorf("expected zero tools for SelectedEvidence fast path, got %d", len(req.Tools))
			}
			userMsg := req.Messages[len(req.Messages)-1].Content
			if !strings.Contains(userMsg, selRef.QRefID) {
				return nil, fmt.Errorf("expected selected evidence in user prompt, got: %s", userMsg)
			}
			return &llm.ChatResponse{
				Content:      fmt.Sprintf("根据选定片段，礼物是无偿的[^%s]。", selRef.QRefID),
				Model:        "gpt-test",
				FinishReason: "stop",
			}, nil
		},
	}

	runner := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil)
	out, err := runner.Run(ctx, RunRequest{
		Question:         "总结一下选定证据",
		BookIDs:          []string{bookID},
		Scope:            model.Scope{TagsAll: []string{"humanities"}},
		SelectedEvidence: []workspace.QueryRef{selRef},
	})
	if err != nil {
		t.Fatalf("SelectedEvidence Run failed: %v", err)
	}
	if len(out.Trace) != 0 {
		t.Fatalf("expected 0 tool trace steps on fast path, got %+v", out.Trace)
	}
	if !strings.Contains(out.Answer, "[^"+selRef.QRefID+"]") {
		t.Fatalf("expected %s preserved, got %q", selRef.QRefID, out.Answer)
	}

	outEmpty, err := runner.Run(ctx, RunRequest{
		Question: "礼物是什么？",
		BookIDs:  []string{res2.BookID},
		Scope:    model.Scope{TagsAll: []string{"humanities"}},
	})
	if err != nil {
		t.Fatalf("disjoint scope Run failed: %v", err)
	}
	if !strings.Contains(outEmpty.Answer, "没有找到符合条件的书籍") {
		t.Fatalf("expected empty scope notice, got %q", outEmpty.Answer)
	}
}

func TestAgentFallbackToPipelineWhenToolsUnsupported(t *testing.T) {
	ctx := context.Background()
	svc, _ := setupTestLibrary(t)

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, hasTools := body["tools"]; hasTools {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"tools parameter is not supported by this model"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "compat-model",
			"choices": []map[string]any{{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": "兼容回退回答：礼物是无偿的。",
				},
				"finish_reason": "stop",
			}},
		})
	}))
	defer srv.Close()

	prov := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:    srv.URL,
		APIKey:     "test-key",
		ChatModel:  "compat-model",
		MaxRetries: -1,
	})
	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil)
	runner := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, eng)

	var sawTurnEnd bool
	res, err := runner.Run(ctx, RunRequest{
		Question: "礼物的本质是什么？",
		OnEvent: func(ev Event) {
			if ev.Kind == EventTurnEnd {
				sawTurnEnd = true
			}
		},
	})
	if err != nil {
		t.Fatalf("expected fallback to succeed, got: %v", err)
	}
	if !sawTurnEnd {
		t.Fatal("expected EventTurnEnd on fallback")
	}
	if !strings.Contains(res.Answer, "兼容回退回答") {
		t.Fatalf("expected fallback answer, got %q", res.Answer)
	}
}

func TestAgentContextCancellationStopsCleanly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	svc, _ := setupTestLibrary(t)

	prov := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			if cb.OnTextDelta != nil {
				cb.OnTextDelta("半截输出")
			}
			cancel()
			return nil, context.Canceled
		},
	}

	runner := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil)
	_, err := runner.Run(ctx, RunRequest{Question: "礼物是什么？"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestAgentDualAnchorSameBlockAndFocusAnchor(t *testing.T) {
	ctx := context.Background()
	svc, bookID := setupTestLibrary(t)

	secs, err := svc.Meta.ListSections(ctx, bookID, "")
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections: %v", err)
	}
	blocks, err := svc.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
	if err != nil {
		t.Fatal(err)
	}
	var targetBlk model.Block
	for _, b := range blocks {
		if b.Kind != model.BlockHeading {
			targetBlk = b
			break
		}
	}
	if targetBlk.BlockID == "" {
		t.Fatal("missing body block")
	}
	a1 := model.Anchor{
		AnchorID:   "a_first",
		BookID:     bookID,
		RevisionID: targetBlk.RevisionID,
		SectionID:  secs[0].SectionID,
		BlockID:    targetBlk.BlockID,
		Exact:      "有人主张礼物是交易。",
		Status:     model.AnchorActive,
	}
	a2 := model.Anchor{
		AnchorID:   "a_second",
		BookID:     bookID,
		RevisionID: targetBlk.RevisionID,
		SectionID:  secs[0].SectionID,
		BlockID:    targetBlk.BlockID,
		Exact:      "礼物不是单向施舍",
		Status:     model.AnchorActive,
	}
	if err := svc.Meta.SaveAnchors(ctx, []model.Anchor{a1, a2}); err != nil {
		t.Fatal(err)
	}

	ledger := newTurnLedger(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, nil, false, 1)
	out, _, err := ledger.toolGetWindow(ctx, "", "a_second", 1)
	if err != nil {
		t.Fatal(err)
	}
	idxFirst := strings.Index(out, "[^a_first]")
	idxSecond := strings.Index(out, "[^a_second]")
	if idxSecond < 0 || (idxFirst >= 0 && idxSecond > idxFirst) {
		t.Fatalf("expected requested focus anchor a_second prioritized first, got:\n%s", out)
	}
	if !strings.Contains(out, "qref_") {
		t.Fatalf("expected block-level qref_ available alongside existing anchors, got:\n%s", out)
	}
}

func TestAgentZeroToolCallGuard(t *testing.T) {
	ctx := context.Background()
	svc, _ := setupTestLibrary(t)

	prov := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			return &llm.ChatResponse{
				Content:      "未查证直接回答。",
				Model:        "gpt-test",
				FinishReason: "stop",
			}, nil
		},
	}
	runner := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil)
	res, err := runner.Run(ctx, RunRequest{Question: "礼物是什么？", MaxSteps: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(prov.calls) < 2 {
		t.Fatalf("expected zero-tool guard to prompt at least once, got %d calls", len(prov.calls))
	}
	if res.PartialReason == "" {
		t.Fatal("expected PartialReason set when finishing with 0 tool calls and 0 evidence")
	}
}

func TestAgentInterleavedMultiTermAndDoubleBudgetAndExplicitBookCoverage(t *testing.T) {
	ctx := context.Background()
	svc, book1 := setupTestLibrary(t)

	md2 := filepath.Join(t.TempDir(), "book2.md")
	if err := os.WriteFile(md2, []byte("# 第一章\n\n此处讨论社会契约与法治。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := svc.AddBook(ctx, md2, service.AddOptions{Title: "契约论"})
	if err != nil {
		t.Fatal(err)
	}
	book2 := res2.BookID

	ledger := newTurnLedger(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, []string{book1, book2}, true, 1)
	out, _, err := ledger.toolSearchPassages(ctx, "", []string{"礼物", "契约"}, false, false, "", 8)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "命中词=\"礼物\"") || !strings.Contains(out, "命中词=\"契约\"") {
		t.Fatalf("expected interleaved multi-term results with MatchedTerm, got:\n%s", out)
	}

	// Exclude read should filter out already-read blocks.
	outExcl, _, err := ledger.toolSearchPassages(ctx, "", []string{"礼物", "契约"}, false, true, "", 8)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(outExcl, "未命中") {
		t.Fatalf("expected already-read blocks excluded when exclude_read=true, got:\n%s", outExcl)
	}

	// Double budget + explicit two-book comparison missing-book notice.
	prov := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			switch callIdx {
			case 0:
				return &llm.ChatResponse{
					Model:        "gpt-test",
					FinishReason: "tool_calls",
					ToolCalls: []llm.ToolCall{
						{ID: "c1", Name: "search_passages", Arguments: fmt.Sprintf(`{"query":"礼物","book_id":%q}`, book1)},
						{ID: "c2", Name: "search_passages", Arguments: fmt.Sprintf(`{"query":"礼物","book_id":%q}`, book1)},
					},
				}, nil
			default:
				return &llm.ChatResponse{
					Content:      "仅查到第一本书的证据。",
					Model:        "gpt-test",
					FinishReason: "stop",
				}, nil
			}
		},
	}
	runner := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil)
	res, err := runner.Run(ctx, RunRequest{
		Question:     "比较两本书对礼物的看法",
		BookIDs:      []string{book1, book2},
		MaxSteps:     4,
		MaxToolCalls: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Trace) != 1 {
		t.Fatalf("expected MaxToolCalls=1 to stop after 1 tool call, got %d", len(res.Trace))
	}
	if !strings.Contains(res.PartialReason, "预算") || !strings.Contains(res.PartialReason, book2) {
		t.Fatalf("expected PartialReason to report budget and missing comparison book %s, got %q", book2, res.PartialReason)
	}
	if !strings.Contains(res.Answer, "对照覆盖提示") {
		t.Fatalf("expected explicit comparison coverage notice in answer, got:\n%s", res.Answer)
	}
}

func TestAgentHardeningPromptProtocolLedgerAndSemanticGate(t *testing.T) {
	ctx := context.Background()
	svc, book1 := setupTestLibrary(t)

	// 1. Unrelated HTTP 400 (e.g. model not found) must return error directly, NOT fall back.
	srv400 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"model not found"}}`))
	}))
	defer srv400.Close()
	prov400 := llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: srv400.URL, APIKey: "k", ChatModel: "bad-model", MaxRetries: -1})
	eng400 := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov400, nil)
	if _, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov400, eng400).Run(ctx, RunRequest{Question: "礼物是什么？"}); err == nil {
		t.Fatal("expected unrelated HTTP 400 to fail instead of falling back")
	}

	// 2. CompositeProvider wrapping a non-streaming ModelProvider falls back via SupportsStream().
	nonStream := &nonStreamChatProvider{reply: "非流式回退回答。"}
	compNonStream := &llm.CompositeProvider{Chat: nonStream, UseLocal: true, Local: llm.NewLocalEmbedder(64)}
	engNonStream := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, compNonStream, nil)
	resNS, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, compNonStream, engNonStream).Run(ctx, RunRequest{Question: "礼物是什么？"})
	if err != nil {
		t.Fatalf("non-stream CompositeProvider fallback: %v", err)
	}
	if !strings.Contains(resNS.Answer, "非流式回退回答") {
		t.Fatalf("expected fallback answer from non-stream CompositeProvider, got %q", resNS.Answer)
	}

	// 3. Custom schema/prompts/agent.md is loaded into system prompt + Coverage + Wiki hints.
	svc.Lib.Prompts["agent.md"] = "CUSTOM_AGENT_PROMPT_MARKER"
	wikiDir := filepath.Join(svc.Lib.WikiDir(), "concepts")
	if err := os.MkdirAll(wikiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wikiDir, "gift.md"), []byte("---\ntitle: 礼物概念\nslug: gift\npage_type: concept\n---\n\n礼物与交换。\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 4. Final step after tool calls keeps Tools + sets ToolChoice="none".
	var capturedReqs []llm.ChatRequest
	provFinal := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			capturedReqs = append(capturedReqs, req)
			if callIdx == 0 {
				return &llm.ChatResponse{
					Model: "gpt-test", FinishReason: "tool_calls",
					ToolCalls: []llm.ToolCall{{ID: "c1", Name: "list_books", Arguments: `{}`}},
				}, nil
			}
			return &llm.ChatResponse{Content: "最终总结。", Model: "gpt-test", FinishReason: "stop"}, nil
		},
	}
	if _, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, provFinal, nil).Run(ctx, RunRequest{
		Question: "礼物是什么？",
		MaxSteps: 2,
	}); err != nil {
		t.Fatalf("Runner with MaxSteps=2: %v", err)
	}
	if len(capturedReqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(capturedReqs))
	}
	sysMsg := capturedReqs[0].Messages[0].Content
	if !strings.Contains(sysMsg, "CUSTOM_AGENT_PROMPT_MARKER") || !strings.Contains(sysMsg, "检索覆盖范围（Coverage）") || !strings.Contains(sysMsg, "[[gift]]") {
		t.Fatalf("expected custom agent.md, Coverage, and Wiki hint in system prompt, got:\n%s", sysMsg)
	}
	if len(capturedReqs[1].Tools) == 0 || capturedReqs[1].ToolChoice != "none" {
		t.Fatalf("expected Tools kept and ToolChoice='none' on final step after tool calls, got tools=%d tool_choice=%v", len(capturedReqs[1].Tools), capturedReqs[1].ToolChoice)
	}

	// 5. Unmatched semantic section navigation fallback marks searchedBlocks ONLY (no qref_, no readBooks).
	secs, _ := svc.Meta.ListSections(ctx, book1, "")
	if err := svc.Vector.SetProvenance(storage.VectorSpaceMeta{
		Provider: "local", BaseURL: "local://hash", Model: "local-hash", InputVersion: model.EmbedInputVersion, Dim: 64,
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")
	localProv := &llm.CompositeProvider{Chat: nonStream, UseLocal: true, Local: llm.NewLocalEmbedder(64)}
	navVecs := localProv.Local.EmbedTexts([]string{"xyzzy_nonexistent_term"})
	if err := svc.Vector.Upsert(secs[0].SectionID, navVecs[0], map[string]string{"book_id": book1, "section_id": secs[0].SectionID}); err != nil {
		t.Fatal(err)
	}
	ledgerNav := newTurnLedger(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, localProv, []string{book1}, true, 1)
	outNav, _, err := ledgerNav.toolSearchPassages(ctx, "xyzzy_nonexistent_term", nil, false, false, "", 4)
	if err != nil {
		t.Fatalf("toolSearchPassages nav fallback: %v", err)
	}
	if !strings.Contains(outNav, "首段仅作导航") || strings.Contains(outNav, "qref_") {
		t.Fatalf("expected navigation-only warning without qref_ for unmatched section fallback, got:\n%s", outNav)
	}
	if len(ledgerNav.searchedBlocks) == 0 || len(ledgerNav.readBlocks) != 0 || len(ledgerNav.readBooks) != 0 || len(ledgerNav.ephemeralQRefs) != 0 {
		t.Fatalf("expected 3-state separation (searched only, not read/citeable), got searched=%d read=%d books=%d qrefs=%d",
			len(ledgerNav.searchedBlocks), len(ledgerNav.readBlocks), len(ledgerNav.readBooks), len(ledgerNav.ephemeralQRefs))
	}

	// 6. Vector space provenance mismatch fails fast from Runner.Run.
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "0")
	mismatchProv := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			return &llm.ChatResponse{
				Model: "gpt-test", FinishReason: "tool_calls",
				ToolCalls: []llm.ToolCall{{ID: "c1", Name: "search_passages", Arguments: `{"query":"礼物"}`}},
			}, nil
		},
	}
	if _, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, mismatchProv, nil).Run(ctx, RunRequest{Question: "礼物是什么？"}); err == nil {
		t.Fatal("expected Runner.Run to fail fast on vector space provenance mismatch")
	}
}

type nonStreamChatProvider struct {
	reply string
}

func (p *nonStreamChatProvider) ChatText(_ context.Context, _ llm.ChatRequest) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: p.reply, Model: "non-stream"}, nil
}
func (p *nonStreamChatProvider) ChatJSON(_ context.Context, _ llm.ChatRequest, _ any) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: "{}"}, nil
}
func (p *nonStreamChatProvider) Embed(_ context.Context, texts []string) ([][]float32, error) {
	return llm.NewLocalEmbedder(64).EmbedTexts(texts), nil
}
func (p *nonStreamChatProvider) EstimateCost(string, int, int) float64 { return 0 }

func TestAgentPromptSingleSourceWorkIDAndMaxStepsGuards(t *testing.T) {
	ctx := context.Background()
	svc, book1 := setupTestLibrary(t)

	md2 := filepath.Join(t.TempDir(), "gift_v2.md")
	if err := os.WriteFile(md2, []byte("# 第一章\n\n另一译本讨论馈赠与互惠。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := svc.AddBook(ctx, md2, service.AddOptions{Title: "礼物论新译"})
	if err != nil {
		t.Fatal(err)
	}
	book2 := res2.BookID
	if err := svc.UpdateBookMetadata(ctx, book1, "礼物论", "", "work_gift", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateBookMetadata(ctx, book2, "礼物论新译", "", "work_gift", false); err != nil {
		t.Fatal(err)
	}

	// 1. Default agent.md loaded from embedded template when library prompt is empty.
	svc.Lib.Prompts["agent.md"] = ""
	var capturedSys string
	provDefault := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			if callIdx == 0 {
				capturedSys = req.Messages[0].Content
			}
			return &llm.ChatResponse{Content: "回答。", Model: "gpt-test", FinishReason: "stop"}, nil
		},
	}
	if _, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, provDefault, nil).Run(ctx, RunRequest{
		Question: "礼物是什么？",
		MaxSteps: 3,
	}); err != nil {
		t.Fatalf("default prompt Run: %v", err)
	}
	if !strings.Contains(capturedSys, "Ardea's primary-source research assistant") || !strings.Contains(capturedSys, "Match the user's language.") {
		t.Fatalf("expected embedded English agent.md, got:\n%s", capturedSys)
	}
	// 7. Coverage displays non-empty work_id= and includes legend once.
	if strings.Count(capturedSys, "work_id=work_gift") != 2 {
		t.Fatalf("expected both books to show work_id=work_gift, got:\n%s", capturedSys)
	}
	if strings.Count(capturedSys, "same non-empty work_id") != 1 {
		t.Fatalf("expected work_id legend exactly once, got:\n%s", capturedSys)
	}

	// 8a. MaxSteps=1 without Fallback returns unverified message + PartialReason without calling model.
	zeroCalls := 0
	provNoCall := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			zeroCalls++
			return &llm.ChatResponse{Content: "不应调用"}, nil
		},
	}
	resOne, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, provNoCall, nil).Run(ctx, RunRequest{
		Question: "礼物是什么？",
		MaxSteps: 1,
	})
	if err != nil {
		t.Fatalf("MaxSteps=1 no fallback: %v", err)
	}
	if zeroCalls != 0 || resOne.PartialReason == "" || !strings.Contains(resOne.Answer, "步数上限不足") {
		t.Fatalf("unexpected MaxSteps=1 no-fallback result: calls=%d res=%+v", zeroCalls, resOne)
	}

	// 8b. MaxSteps=1 with Fallback delegates to Engine.Query.
	nonStream := &nonStreamChatProvider{reply: "回退一次性取证回答。"}
	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nonStream, nil)
	resOneFB, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, provNoCall, eng).Run(ctx, RunRequest{
		Question: "礼物是什么？",
		MaxSteps: 1,
	})
	if err != nil {
		t.Fatalf("MaxSteps=1 fallback: %v", err)
	}
	if zeroCalls != 0 || !strings.Contains(resOneFB.Answer, "回退一次性取证回答") {
		t.Fatalf("expected MaxSteps=1 to delegate to fallback, calls=%d res=%+v", zeroCalls, resOneFB)
	}

	// 8c. MaxSteps=2 zero-tool does not issue a futile toolless second call and still sets PartialReason.
	provTwo := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			return &llm.ChatResponse{Content: "直接回答。", Model: "gpt-test", FinishReason: "stop"}, nil
		},
	}
	resTwo, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, provTwo, nil).Run(ctx, RunRequest{
		Question: "礼物是什么？",
		MaxSteps: 2,
	})
	if err != nil {
		t.Fatalf("MaxSteps=2 zero-tool: %v", err)
	}
	if len(provTwo.calls) != 1 || resTwo.PartialReason == "" {
		t.Fatalf("expected 1 call without futile retry and PartialReason set, calls=%d partial=%q", len(provTwo.calls), resTwo.PartialReason)
	}
}

func TestAgentToolOutputContractsSearchWindowPaginationWikiClaims(t *testing.T) {
	ctx := context.Background()
	svc, book1 := setupTestLibrary(t)

	// Create a multi-paragraph long book for neighbor block_id and read_section pagination.
	longBody := "# 长章\n\n" +
		"第一段引入背景说明。\n\n" +
		"第二段讨论核心命题与礼物概念。\n\n" +
		"第三段给出反驳与限定条件。\n\n" +
		strings.Repeat("第四段展开长篇论述。", 220) + "\n\n" +
		strings.Repeat("第五段继续深化分析。", 220) + "\n\n" +
		"第六段结尾收束。\n"
	longPath := filepath.Join(t.TempDir(), "long.md")
	if err := os.WriteFile(longPath, []byte(longBody), 0o644); err != nil {
		t.Fatal(err)
	}
	longRes, err := svc.AddBook(ctx, longPath, service.AddOptions{Title: "长卷"})
	if err != nil {
		t.Fatal(err)
	}
	longBookID := longRes.BookID
	longSecs, err := svc.Meta.ListSections(ctx, longBookID, "")
	if err != nil || len(longSecs) == 0 {
		t.Fatalf("ListSections longBook: %v (%d)", err, len(longSecs))
	}
	longSecID := longSecs[0].SectionID
	longBlks, err := svc.Meta.ListSectionBlocks(ctx, longSecID)
	if err != nil || len(longBlks) < 5 {
		t.Fatalf("ListSectionBlocks longBook: %v (%d)", err, len(longBlks))
	}

	// 2 & 3. search_passages normal + terms include book_id/section_id/block_id; neighbors have block_id without minting qref_.
	ledger := newTurnLedger(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, []string{longBookID}, true, 1)
	searchOut, _, err := ledger.toolSearchPassages(ctx, "核心命题", nil, false, false, longBookID, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(searchOut, "book_id="+longBookID) || !strings.Contains(searchOut, "section_id="+longSecID) || !strings.Contains(searchOut, "block_id=") {
		t.Fatalf("expected book_id/section_id/block_id in search output, got:\n%s", searchOut)
	}
	if !strings.Contains(searchOut, "前文 (block_id=") || !strings.Contains(searchOut, "后文 (block_id=") {
		t.Fatalf("expected neighbor block_id labels in search output, got:\n%s", searchOut)
	}
	if len(ledger.ephemeralQRefs) != 1 {
		t.Fatalf("expected only target block qref minted (no neighbor qref), got %d", len(ledger.ephemeralQRefs))
	}

	termsOut, _, err := ledger.toolSearchPassages(ctx, "", []string{"核心命题"}, false, false, longBookID, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(termsOut, "book_id="+longBookID) || !strings.Contains(termsOut, "section_id="+longSecID) || !strings.Contains(termsOut, "block_id=") {
		t.Fatalf("expected book_id/section_id/block_id in terms search output, got:\n%s", termsOut)
	}

	exclOut, _, err := ledger.toolSearchPassages(ctx, "", []string{"核心命题"}, false, true, longBookID, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(exclOut, "这批候选中未命中新段落") {
		t.Fatalf("expected batch-scoped exclude_read message, got:\n%s", exclOut)
	}

	// Window neighbor block_id without minting neighbor qref.
	winLedger := newTurnLedger(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, []string{longBookID}, true, 1)
	var midBlk model.Block
	for _, blk := range longBlks {
		if strings.Contains(blk.RawText, "核心命题") {
			midBlk = blk
			break
		}
	}
	winOut, _, err := winLedger.toolGetWindow(ctx, midBlk.BlockID, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(winOut, "前文 (block_id=") || !strings.Contains(winOut, "后文 (block_id=") {
		t.Fatalf("expected neighbor block_id in get_attribution_window, got:\n%s", winOut)
	}
	if len(winLedger.ephemeralQRefs) != 1 {
		t.Fatalf("expected only 1 qref for target block in window, got %d", len(winLedger.ephemeralQRefs))
	}

	// navOnly hit includes book_id and section_id.
	if err := svc.Vector.SetProvenance(storage.VectorSpaceMeta{
		Provider: "local", BaseURL: "local://hash", Model: "local-hash", InputVersion: model.EmbedInputVersion, Dim: 64,
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")
	localProv := &llm.CompositeProvider{Chat: &nonStreamChatProvider{reply: "ok"}, UseLocal: true, Local: llm.NewLocalEmbedder(64)}
	longVecs := localProv.Local.EmbedTexts([]string{"zzzz_no_lexical_overlap"})
	if err := svc.Vector.Upsert(longSecID, longVecs[0], map[string]string{"book_id": longBookID, "section_id": longSecID}); err != nil {
		t.Fatal(err)
	}
	navLedger := newTurnLedger(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, localProv, []string{longBookID}, true, 1)
	navOut, _, err := navLedger.toolSearchPassages(ctx, "zzzz_no_lexical_overlap", nil, false, false, longBookID, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(navOut, "book_id="+longBookID) || !strings.Contains(navOut, "section_id="+longSecID) || !strings.Contains(navOut, "首段仅作导航") {
		t.Fatalf("expected navOnly hit with book_id/section_id, got:\n%s", navOut)
	}

	// 4. read_section pagination emits exact next_offset on >4000-rune cut and omits next_offset on final page.
	pageLedger := newTurnLedger(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, []string{longBookID}, true, 1)
	page1, _, err := pageLedger.toolReadSection(ctx, longBookID, longSecID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page1, "next_offset=") {
		t.Fatalf("expected next_offset on truncated first page, got:\n%s", page1)
	}
	idx := strings.Index(page1, "next_offset=")
	var nextOff int
	if _, err := fmt.Sscanf(page1[idx:], "next_offset=%d", &nextOff); err != nil || nextOff <= 0 || nextOff >= len(longBlks) {
		t.Fatalf("invalid next_offset parsed from %q (err=%v, total=%d)", page1[idx:], err, len(longBlks))
	}
	page2, _, err := pageLedger.toolReadSection(ctx, longBookID, longSecID, nextOff, 10)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page2, "第六段结尾收束") {
		t.Fatalf("expected next_offset=%d to continue to final block, got:\n%s", nextOff, page2)
	}
	if strings.Contains(page2, "next_offset=") {
		t.Fatalf("expected final page to omit next_offset, got:\n%s", page2)
	}

	// 5. toolReadWiki sanitizes inactive, out-of-scope, unknown anchors and qrefs on model copy only; disk untouched.
	secs1, _ := svc.Meta.ListSections(ctx, book1, "")
	blks1, _ := svc.Meta.ListSectionBlocks(ctx, secs1[0].SectionID)
	var b1Body model.Block
	for _, b := range blks1 {
		if b.Kind != model.BlockHeading {
			b1Body = b
			break
		}
	}
	aActive := model.Anchor{AnchorID: "a_11111111", BookID: book1, RevisionID: b1Body.RevisionID, SectionID: secs1[0].SectionID, BlockID: b1Body.BlockID, Exact: "礼物", Status: model.AnchorActive}
	aInactive := model.Anchor{AnchorID: "a_22222222", BookID: book1, RevisionID: b1Body.RevisionID, SectionID: secs1[0].SectionID, BlockID: b1Body.BlockID, Exact: "礼物", Status: model.AnchorNeedsReview}
	aOutScope := model.Anchor{AnchorID: "a_33333333", BookID: longBookID, RevisionID: longBlks[1].RevisionID, SectionID: longSecID, BlockID: longBlks[1].BlockID, Exact: "第一段", Status: model.AnchorActive}
	if err := svc.Meta.SaveAnchors(ctx, []model.Anchor{aActive, aInactive, aOutScope}); err != nil {
		t.Fatal(err)
	}
	wikiDir := filepath.Join(svc.Lib.WikiDir(), "sources")
	if err := os.MkdirAll(wikiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wikiPath := filepath.Join(wikiDir, book1+".md")
	wikiRaw := "---\ntitle: 礼物源页\nslug: " + book1 + "\npage_type: source\n---\n\n" +
		"有效[^a_11111111]。\n失效[^a_22222222]。\n越界{{quote:a_33333333}}。\n未知[^a_44444444]。\n旧引用[^qref_stale01]。\n"
	if err := os.WriteFile(wikiPath, []byte(wikiRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	wikiLedger := newTurnLedger(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, []string{book1}, true, 1)
	wikiOut, _, err := wikiLedger.toolReadWiki(ctx, book1, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(wikiOut, "[^a_11111111]") {
		t.Fatalf("expected active in-scope anchor preserved, got:\n%s", wikiOut)
	}
	for _, bad := range []string{"a_22222222", "a_33333333", "a_44444444", "qref_stale01"} {
		if strings.Contains(wikiOut, bad) {
			t.Fatalf("expected sanitized wiki output not to leak %s, got:\n%s", bad, wikiOut)
		}
	}
	diskAfter, err := os.ReadFile(wikiPath)
	if err != nil || string(diskAfter) != wikiRaw {
		t.Fatalf("expected disk wiki file untouched, err=%v", err)
	}
	// Split marker truncation safety.
	splitTail := strings.Repeat("甲", 4496) + "[^a_11111111]"
	truncRes := truncateWikiSafely(splitTail, 4500)
	if strings.Contains(truncRes, "[^a_") || !strings.Contains(truncRes, "已截断") {
		t.Fatalf("expected partial marker trimmed safely on truncation, got tail %q", truncRes[len(truncRes)-40:])
	}

	// 6. toolListClaims omits empty [^] when AnchorID is empty.
	card := model.SectionCard{
		CardID:     "card_no_anchor",
		BookID:     book1,
		RevisionID: b1Body.RevisionID,
		SectionID:  secs1[0].SectionID,
		Claims: []model.Claim{{
			Proposition:   "无锚点命题示例",
			Proposer:      "author",
			AuthorStance:  model.StanceEndorse,
			Modality:      model.ModalityCertain,
			EvidenceQuote: "礼物是无偿的",
			AnchorID:      "",
		}},
	}
	if err := svc.Meta.UpsertCard(ctx, card, ""); err != nil {
		t.Fatal(err)
	}
	claimsOut, _, err := wikiLedger.toolListClaims(ctx, "", secs1[0].SectionID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(claimsOut, "无锚点命题示例") || strings.Contains(claimsOut, "[^]") {
		t.Fatalf("expected claim listed without empty [^], got:\n%s", claimsOut)
	}
}

func TestAgentB1ResetBeforeToolStartAndB2ScopeExcludedComparison(t *testing.T) {
	ctx := context.Background()
	svc, book1 := setupTestLibrary(t)

	md2 := filepath.Join(t.TempDir(), "other_scope.md")
	if err := os.WriteFile(md2, []byte("# 第一章\n\n科学书的内容。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := svc.AddBook(ctx, md2, service.AddOptions{Title: "科学导论"})
	if err != nil {
		t.Fatal(err)
	}
	book2 := res2.BookID
	if err := svc.SetBookClassification(ctx, book1, model.BookClassification{Tags: []string{"humanities"}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetBookClassification(ctx, book2, model.BookClassification{Tags: []string{"science"}}); err != nil {
		t.Fatal(err)
	}

	// 9. B1: EventTextReset{Text:""} emitted strictly BEFORE EventToolStart (both normal and failing first tool).
	for _, failTool := range []bool{false, true} {
		toolName := "list_books"
		if failTool {
			toolName = "unknown_tool"
		}
		prov := &scriptStreamProvider{
			step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
				if callIdx == 0 {
					if cb.OnTextDelta != nil {
						cb.OnTextDelta("临时草稿")
					}
					return &llm.ChatResponse{
						Content:      "临时草稿",
						Model:        "gpt-test",
						FinishReason: "tool_calls",
						ToolCalls:    []llm.ToolCall{{ID: "c1", Name: toolName, Arguments: `{}`}},
					}, nil
				}
				return &llm.ChatResponse{Content: "正式回答。", Model: "gpt-test", FinishReason: "stop"}, nil
			},
		}
		var events []Event
		if _, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil).Run(ctx, RunRequest{
			Question: "列出书目",
			OnEvent:  func(ev Event) { events = append(events, ev) },
		}); err != nil {
			t.Fatalf("failTool=%v Run failed: %v", failTool, err)
		}
		resetIdx, startIdx := -1, -1
		for i, ev := range events {
			if ev.Kind == EventTextReset && ev.Text == "" && resetIdx < 0 {
				resetIdx = i
			}
			if ev.Kind == EventToolStart && startIdx < 0 {
				startIdx = i
			}
		}
		if resetIdx < 0 || startIdx < 0 || resetIdx >= startIdx {
			t.Fatalf("failTool=%v expected empty EventTextReset before EventToolStart, got resetIdx=%d startIdx=%d events=%+v", failTool, resetIdx, startIdx, events)
		}
	}

	// 10. B2: 2 explicit BookIDs with Scope excluding book2.
	var sysMsg string
	provB2 := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			if callIdx == 0 {
				sysMsg = req.Messages[0].Content
				return &llm.ChatResponse{
					Model:        "gpt-test",
					FinishReason: "tool_calls",
					ToolCalls:    []llm.ToolCall{{ID: "c1", Name: "search_passages", Arguments: fmt.Sprintf(`{"query":"礼物","book_id":%q}`, book1)}},
				}, nil
			}
			return &llm.ChatResponse{Content: "已核验范围内书目。", Model: "gpt-test", FinishReason: "stop"}, nil
		},
	}
	resB2, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, provB2, nil).Run(ctx, RunRequest{
		Question: "比较两本书",
		BookIDs:  []string{book1, book2},
		Scope:    model.Scope{TagsAll: []string{"humanities"}},
	})
	if err != nil {
		t.Fatalf("B2 Run failed: %v", err)
	}
	if !strings.Contains(sysMsg, "Excluded by active scope filters") || !strings.Contains(sysMsg, book2) {
		t.Fatalf("expected excluded target noted in system prompt, got:\n%s", sysMsg)
	}
	if strings.Contains(resB2.PartialReason, "未取得已读原典证据") || strings.Contains(resB2.Answer, "对照覆盖提示") {
		t.Fatalf("did not expect excluded book accused as missing read evidence, partial=%q answer=%q", resB2.PartialReason, resB2.Answer)
	}
	if !strings.Contains(resB2.PartialReason, "已被当前筛选范围排除") || !strings.Contains(resB2.PartialReason, book2) {
		t.Fatalf("expected PartialReason to report scope exclusion for %s, got %q", book2, resB2.PartialReason)
	}
}

func TestAgentSelectedEvidencePartialInvalidation(t *testing.T) {
	ctx := context.Background()
	svc, bookID := setupTestLibrary(t)

	hits, err := svc.Lexical.Search(ctx, storage.SearchQuery{Query: "礼物", BookIDs: []string{bookID}, Limit: 2})
	if err != nil || len(hits) == 0 {
		t.Fatalf("Lexical.Search: %v (%d)", err, len(hits))
	}
	w, err := svc.Meta.GetAttributionWindow(ctx, hits[0].BlockID, 1)
	if err != nil || w == nil {
		t.Fatalf("GetAttributionWindow: %v", err)
	}
	validRef := workspace.QueryRef{
		QRefID:     "qref_valid1",
		BookID:     bookID,
		RevisionID: w.Book.ActiveRevID,
		BlockID:    w.Target.BlockID,
		RawStart:   0,
		RawEnd:     len(w.Target.RawText),
		Exact:      w.Target.RawText,
	}
	invalidRef := workspace.QueryRef{
		QRefID:     "qref_invalid2",
		BookID:     bookID,
		RevisionID: w.Book.ActiveRevID,
		BlockID:    w.Target.BlockID,
		RawStart:   0,
		RawEnd:     12,
		Exact:      "不存在的原文片段",
	}

	var seenSys, seenUser string
	prov := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			seenSys = req.Messages[0].Content
			seenUser = req.Messages[len(req.Messages)-1].Content
			return &llm.ChatResponse{Content: "依据选文回答[^qref_valid1]。", Model: "gpt-test", FinishReason: "stop"}, nil
		},
	}
	if _, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil).Run(ctx, RunRequest{
		Question:         "总结选文",
		SelectedEvidence: []workspace.QueryRef{validRef, invalidRef},
	}); err != nil {
		t.Fatalf("Run selected evidence: %v", err)
	}
	if seenSys != pipeline.SelectedEvidenceSystemPrompt {
		t.Fatalf("expected shared SelectedEvidenceSystemPrompt, got:\n%s", seenSys)
	}
	if !strings.Contains(seenUser, "Verified selected excerpts available: 1/2") {
		t.Fatalf("expected partial availability notice 1/2, got:\n%s", seenUser)
	}
}
