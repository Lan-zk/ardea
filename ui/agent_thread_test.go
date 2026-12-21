package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/ui/views"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestSaveSettingsConfigRebuildsEngineAndModelOptions(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	prevEngine := a.engine

	a.m.settings.ChatProvider = "openai"
	a.m.settings.ChatBaseURL = "https://api.example.invalid/v1"
	a.m.settings.ChatModel = "new-strong-model"
	a.m.settings.FastModel = "new-fast-model"
	a.saveSettingsConfig()

	if a.engine == nil || a.engine == prevEngine {
		t.Fatalf("expected saveSettingsConfig to rebuild a.engine (prev=%p, new=%p)", prevEngine, a.engine)
	}
	var sawStrong, sawFast bool
	for _, opt := range a.m.thread.ModelOptions {
		if opt.ID == "new-strong-model" {
			sawStrong = true
		}
		if opt.ID == "new-fast-model" {
			sawFast = true
		}
	}
	if !sawStrong || !sawFast {
		t.Fatalf("expected ModelOptions to reflect updated models, got %+v", a.m.thread.ModelOptions)
	}
}

func TestPreprocessArdeaMarkdownStripsFootnoteContinuations(t *testing.T) {
	raw := "正文结论[^qref_abc123]。\n\n[^qref_abc123]: 《示例书》 · 第一章\n    > \"这是一段跨行引文\"\n\t续行说明\n\n后续独立段落。\n"
	cleaned, _ := views.PreprocessArdeaMarkdown(raw)
	if strings.Contains(cleaned, "[^qref_abc123]:") || strings.Contains(cleaned, "这是一段跨行引文") || strings.Contains(cleaned, "续行说明") {
		t.Fatalf("expected footnote definition and indented continuations stripped, got:\n%s", cleaned)
	}
	if !strings.Contains(cleaned, "正文结论") || !strings.Contains(cleaned, "后续独立段落") {
		t.Fatalf("expected body paragraphs preserved, got:\n%s", cleaned)
	}
}

func TestThreadTypingDoesNotTriggerSyncPreflight(t *testing.T) {
	a, _ := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	if !a.startNewThread() {
		t.Fatal("startNewThread failed")
	}
	a.m.thread.Input = "知识"
	repaint(t, a, d)
	if a.m.thread.Preflight != nil {
		t.Fatalf("typing/rendering should not trigger synchronous preflight, got %+v", a.m.thread.Preflight)
	}
}

type uiScriptStreamProvider struct {
	mu    sync.Mutex
	calls []llm.ChatRequest
	step  func(idx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error)
}

func (p *uiScriptStreamProvider) ChatText(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	return p.ChatStream(ctx, req, llm.StreamCallbacks{})
}

func (p *uiScriptStreamProvider) ChatJSON(ctx context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: "{}", Model: "ui-test-model"}, nil
}

func (p *uiScriptStreamProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, nil
}

func (p *uiScriptStreamProvider) EstimateCost(model string, promptTokens, completionTokens int) float64 {
	return 0
}

func (p *uiScriptStreamProvider) ChatStream(ctx context.Context, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
	p.mu.Lock()
	idx := len(p.calls)
	p.calls = append(p.calls, req)
	p.mu.Unlock()
	return p.step(idx, req, cb)
}

func TestThreadStreamingAgentMultiTurnHistoryAndStop(t *testing.T) {
	a, libDir := setupTestDesktopApp(t)
	d, err := app.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatalf("app.NewDriver: %v", err)
	}
	defer d.Close()

	if !a.startNewThread() {
		t.Fatal("startNewThread failed")
	}

	var mintedQRef string
	prov := &uiScriptStreamProvider{
		step: func(idx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			switch idx {
			case 0:
				return &llm.ChatResponse{
					Model:        "ui-stream-model",
					FinishReason: "tool_calls",
					ToolCalls: []llm.ToolCall{{
						ID:        "call_1",
						Name:      "search_passages",
						Arguments: `{"query":"知识"}`,
					}},
				}, nil
			case 1:
				last := req.Messages[len(req.Messages)-1]
				if i := strings.Index(last.Content, "qref_"); i >= 0 {
					end := i
					for end < len(last.Content) && (last.Content[end] == '_' || (last.Content[end] >= 'a' && last.Content[end] <= 'z') || (last.Content[end] >= '0' && last.Content[end] <= '9')) {
						end++
					}
					mintedQRef = last.Content[i:end]
				}
				ans := fmt.Sprintf("第一轮结论：原典强调溯源[^%s]。", mintedQRef)
				if cb.OnTextDelta != nil {
					cb.OnTextDelta("第一轮结论：")
					cb.OnTextDelta(fmt.Sprintf("原典强调溯源[^%s]。", mintedQRef))
				}
				return &llm.ChatResponse{
					Content:      ans,
					Model:        "ui-stream-model",
					FinishReason: "stop",
				}, nil
			default:
				ans := "第二轮追问：这是多轮延续回答。"
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(ans)
				}
				return &llm.ChatResponse{
					Content:      ans,
					Model:        "ui-stream-model",
					FinishReason: "stop",
				}, nil
			}
		},
	}

	a.engine = pipeline.NewEngine(a.svc.Lib, a.svc.Meta, a.svc.Lexical, a.svc.Vector, prov, a.svc.Budget)
	a.sendThreadQueryAsync("第一轮：什么是原典溯源？", "chat", "ui-stream-model", "")
	a.bgWG.Wait()
	a.onWake()

	var assistant views.ThreadMessage
	for _, m := range a.m.thread.Messages {
		if m.Role == "assistant" {
			assistant = m
		}
	}
	if len(assistant.Trace) != 1 || assistant.Trace[0].Tool != "search_passages" {
		t.Fatalf("expected 1 search_passages trace step, got %+v", assistant.Trace)
	}
	if len(assistant.QueryRefs) != 1 || assistant.QueryRefs[0].QRefID != mintedQRef {
		t.Fatalf("expected persisted QueryRef %s, got %+v", mintedQRef, assistant.QueryRefs)
	}
	loaded, err := views.LoadWorkspaceData(libDir)
	if err != nil {
		t.Fatal(err)
	}
	var foundTrace bool
	for _, th := range loaded.Threads {
		if th.ID == a.m.thread.ThreadID {
			for _, m := range th.Messages {
				if m.Role == "assistant" && len(m.Trace) == 1 && m.Trace[0].Tool == "search_passages" {
					foundTrace = true
				}
			}
		}
	}
	if !foundTrace {
		t.Fatal("expected assistant.Trace to be persisted in workspace")
	}

	repaint(t, a, d)
	checkLayoutZero(t, d, "thread-trace-collapsed")
	if !hasHitLabel(d, "已查阅 1 步 ▸") {
		t.Fatalf("expected collapsible trace toggle button, labels=%v", hitLabels(d))
	}
	clickHitLabel(t, d, "已查阅 1 步 ▸")
	repaint(t, a, d)
	checkLayoutZero(t, d, "thread-trace-expanded")
	if !hasSnapshotText(d, "检索原典段落") {
		t.Fatalf("expected expanded trace step label")
	}

	// Turn 2: verify multi-turn history includes turn 1 body with footnote definitions stripped.
	a.sendThreadQueryAsync("第二轮：继续展开说明", "chat", "ui-stream-model", "")
	a.bgWG.Wait()
	a.onWake()

	prov.mu.Lock()
	turn2Req := prov.calls[len(prov.calls)-1]
	prov.mu.Unlock()
	var sawTurn1User, sawTurn1Assistant, sawOldFootnoteDef bool
	for _, msg := range turn2Req.Messages {
		if msg.Role == "user" && strings.Contains(msg.Content, "第一轮：什么是原典溯源") {
			sawTurn1User = true
		}
		if msg.Role == "assistant" {
			if strings.Contains(msg.Content, "第一轮结论：原典强调溯源") {
				sawTurn1Assistant = true
			}
			if strings.Contains(msg.Content, "[^"+mintedQRef+"]:") {
				sawOldFootnoteDef = true
			}
		}
	}
	if !sawTurn1User || !sawTurn1Assistant || sawOldFootnoteDef {
		t.Fatalf("multi-turn history mismatch: user=%v assistant=%v oldDef=%v", sawTurn1User, sawTurn1Assistant, sawOldFootnoteDef)
	}

	// Turn 3: Stop/Cancel mid-stream preserves partial text without error toast.
	blockCh := make(chan struct{})
	blockingProv := &blockingStreamProvider{
		onStart: func(cb llm.StreamCallbacks) {
			if cb.OnTextDelta != nil {
				cb.OnTextDelta("正在输出的半截内容")
			}
			close(blockCh)
		},
	}
	a.engine = pipeline.NewEngine(a.svc.Lib, a.svc.Meta, a.svc.Lexical, a.svc.Vector, blockingProv, a.svc.Budget)
	a.sendThreadQueryAsync("第三轮：请长篇论述", "chat", "ui-stream-model", "")
	<-blockCh
	// Give the 40ms/immediate flush a moment, then stop.
	time.Sleep(15 * time.Millisecond)
	a.stopThreadQuery(a.m.thread.ThreadID)
	a.bgWG.Wait()
	a.onWake()

	if a.m.thread.Busy {
		t.Fatal("expected Busy=false after stopThreadQuery")
	}
	if a.m.status != "已停止生成" {
		t.Fatalf("expected status '已停止生成', got %q", a.m.status)
	}
	lastMsg := a.m.thread.Messages[len(a.m.thread.Messages)-1]
	if lastMsg.Role != "assistant" || !strings.Contains(lastMsg.Text, "正在输出的半截内容") || !strings.Contains(lastMsg.Text, "已停止生成") {
		t.Fatalf("expected partial text preserved on stop, got %+v", lastMsg)
	}
}

type blockingStreamProvider struct {
	onStart func(cb llm.StreamCallbacks)
}

func (p *blockingStreamProvider) ChatText(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	return p.ChatStream(ctx, req, llm.StreamCallbacks{})
}

func (p *blockingStreamProvider) ChatJSON(ctx context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: "{}"}, nil
}

func (p *blockingStreamProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, nil
}

func (p *blockingStreamProvider) EstimateCost(model string, promptTokens, completionTokens int) float64 {
	return 0
}

func (p *blockingStreamProvider) ChatStream(ctx context.Context, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
	p.onStart(cb)
	<-ctx.Done()
	return nil, ctx.Err()
}
