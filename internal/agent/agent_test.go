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
	_, err := runner.Run(ctx, RunRequest{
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
	if len(prov.calls) != 1 {
		t.Fatalf("expected 1 call, got %d", len(prov.calls))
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
		n := calls.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, hasTools := body["tools"]; hasTools && n == 1 {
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
