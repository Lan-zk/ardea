package llm

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type mockOpenAI struct {
	mu           sync.Mutex
	chatCalls    int
	embedCalls   int
	embedBatches [][]string
	lastChatBody map[string]any
	failNextChat int
	chatContent  string
	jsonContent  string
}

func (m *mockOpenAI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/v1/chat/completions":
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.chatCalls++
		m.lastChatBody = body
		content := m.chatContent
		if _, ok := body["response_format"]; ok {
			content = m.jsonContent
		}
		if content == "" {
			content = "hello from model"
		}
		if m.failNextChat > 0 {
			m.failNextChat--
			m.mu.Unlock()
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"temporarily unavailable"}`))
			return
		}
		m.mu.Unlock()
		if auth := r.Header.Get("Authorization"); auth != "Bearer test-key" {
			http.Error(w, "missing auth", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": body["model"],
			"choices": []map[string]any{{
				"message": map[string]any{"role": "assistant", "content": content},
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
		})

	case "/v1/embeddings":
		var body struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.embedCalls++
		m.embedBatches = append(m.embedBatches, append([]string(nil), body.Input...))
		m.mu.Unlock()

		data := make([]map[string]any, 0, len(body.Input))
		promptTokens := 0
		for i := range body.Input {
			promptTokens += len(body.Input[i])
		}
		// Emit in reverse order to prove the provider reorders by index.
		for i := len(body.Input) - 1; i >= 0; i-- {
			first := byte(0)
			if len(body.Input[i]) > 0 {
				first = body.Input[i][0]
			}
			data = append(data, map[string]any{
				"index":     i,
				"embedding": []float32{float32(len(body.Input[i])), float32(first)},
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": body.Model,
			"data":  data,
			"usage": map[string]any{"prompt_tokens": promptTokens},
		})

	default:
		http.NotFound(w, r)
	}
}

func newTestProvider(t *testing.T, mock *mockOpenAI, mutate func(*OpenAIConfig)) (*OpenAIProvider, *httptest.Server, string) {
	t.Helper()
	srv := httptest.NewServer(mock)
	t.Cleanup(srv.Close)
	cacheDir := t.TempDir()
	cache, err := NewFileCache(cacheDir)
	if err != nil {
		t.Fatalf("NewFileCache: %v", err)
	}
	cfg := OpenAIConfig{
		BaseURL:        srv.URL, // root base URL should normalize to /v1
		APIKey:         "test-key",
		ChatModel:      "gpt-4o-mini",
		EmbeddingModel: "text-embedding-3-small",
		EmbedBatchSize: 2,
		Cache:          cache,
		Budget:         NewBudgetTracker(1.0),
		RetryBaseDelay: time.Millisecond,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	return NewOpenAIProvider(cfg), srv, cacheDir
}

func TestEstimateTokens(t *testing.T) {
	if got := EstimateTokens(""); got != 0 {
		t.Fatalf("empty = %d, want 0", got)
	}
	cjk := EstimateTokens("恩典与理性") // 5 CJK runes * 1.5 = 7.5 -> 8
	if cjk != 8 {
		t.Fatalf("cjk = %d, want 8", cjk)
	}
	ascii := EstimateTokens("hello world")
	if ascii <= 0 || ascii > 6 {
		t.Fatalf("ascii = %d, want small positive estimate", ascii)
	}
	mixed := EstimateTokens("恩典 grace")
	if mixed <= ascii {
		t.Fatalf("mixed (%d) should exceed ascii (%d)", mixed, ascii)
	}
}

func TestEstimateCost(t *testing.T) {
	if got := EstimateCost("gpt-4o-mini", 1_000_000, 0); math.Abs(got-0.15) > 1e-9 {
		t.Fatalf("gpt-4o-mini input cost = %v, want 0.15", got)
	}
	if got := EstimateCost("openai/gpt-4o-mini", 0, 1_000_000); math.Abs(got-0.60) > 1e-9 {
		t.Fatalf("gpt-4o-mini output cost = %v, want 0.60", got)
	}
	if got := EstimateCost("gpt-4o", 1_000_000, 0); math.Abs(got-2.50) > 1e-9 {
		t.Fatalf("gpt-4o input cost = %v, want 2.50", got)
	}
	if got := EstimateCost("text-embedding-3-small", 1_000_000, 1_000_000); math.Abs(got-0.02) > 1e-9 {
		t.Fatalf("embedding cost = %v, want 0.02", got)
	}
	if got := EstimateCost("deepseek-chat", 1_000_000, 0); math.Abs(got-0.27) > 1e-9 {
		t.Fatalf("deepseek-chat cost = %v, want 0.27", got)
	}
	if got := EstimateCost("qwen-plus", 1_000_000, 0); math.Abs(got-0.40) > 1e-9 {
		t.Fatalf("qwen-plus cost = %v, want 0.40", got)
	}
	if got := EstimateCost("unknown-local-model", 1_000_000, 0); math.Abs(got-defaultInputPerM) > 1e-9 {
		t.Fatalf("fallback cost = %v, want %v", got, defaultInputPerM)
	}
}

func TestBudgetTracker(t *testing.T) {
	unlimited := NewBudgetTracker(0)
	if err := unlimited.ReserveOrFail(1_000_000); err != nil {
		t.Fatalf("unlimited reserve: %v", err)
	}
	if err := unlimited.Record(0.5); err != nil {
		t.Fatalf("unlimited record: %v", err)
	}
	if unlimited.Spent() != 0.5 {
		t.Fatalf("unlimited spent = %v, want 0.5", unlimited.Spent())
	}
	if !math.IsInf(unlimited.Remaining(), 1) {
		t.Fatalf("unlimited remaining = %v, want +Inf", unlimited.Remaining())
	}

	bt := NewBudgetTracker(0.10)
	if err := bt.ReserveOrFail(0.06); err != nil {
		t.Fatalf("first reserve: %v", err)
	}
	if err := bt.ReserveOrFail(0.05); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("oversubscribed reserve err = %v, want ErrBudgetExceeded", err)
	}
	if rem := bt.Remaining(); math.Abs(rem-0.04) > 1e-9 {
		t.Fatalf("remaining after reserve = %v, want 0.04", rem)
	}
	if err := bt.Record(0.05); err != nil {
		t.Fatalf("record: %v", err)
	}
	if math.Abs(bt.Spent()-0.05) > 1e-9 {
		t.Fatalf("spent = %v, want 0.05", bt.Spent())
	}
	if rem := bt.Remaining(); math.Abs(rem-0.05) > 1e-9 {
		t.Fatalf("remaining after record = %v, want 0.05", rem)
	}
	if err := bt.Record(0.06); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("over-budget record err = %v, want ErrBudgetExceeded", err)
	}
	if bt.Remaining() != 0 {
		t.Fatalf("remaining after overrun = %v, want 0", bt.Remaining())
	}

	// Failed calls release their reservation without spending.
	bt2 := NewBudgetTracker(0.01)
	if err := bt2.ReserveOrFail(0.01); err != nil {
		t.Fatalf("reserve: %v", err)
	}
	bt2.release(0.01)
	if rem := bt2.Remaining(); math.Abs(rem-0.01) > 1e-9 {
		t.Fatalf("remaining after release = %v, want 0.01", rem)
	}
}

func TestFileCache(t *testing.T) {
	dir := t.TempDir()
	cache, err := NewFileCache(dir)
	if err != nil {
		t.Fatalf("NewFileCache: %v", err)
	}
	key := ChatFingerprint(ChatRequest{
		Model:       "gpt-4o-mini",
		Messages:    []Message{{Role: "user", Content: "hi"}},
		Temperature: 0.2,
	})
	entry := &CacheEntry{Kind: "chat", Model: "gpt-4o-mini", Content: "cached"}
	if err := cache.Put(key, entry); err != nil {
		t.Fatalf("Put: %v", err)
	}
	expectedPath := filepath.Join(dir, key[:2], key+".json")
	if _, err := os.Stat(expectedPath); err != nil {
		t.Fatalf("cache file not at %s: %v", expectedPath, err)
	}
	got, ok := cache.Get(key)
	if !ok || got.Content != "cached" || got.Fingerprint != key {
		t.Fatalf("Get = %+v, %v", got, ok)
	}
	if _, ok := cache.Get("missing"); ok {
		t.Fatal("Get(missing) should miss")
	}
	if err := cache.Put("../evil", entry); err == nil {
		t.Fatal("Put with path traversal key should fail")
	}

	// Fingerprints change with model, messages, schema, and temperature.
	base := ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}, Temperature: 0.1}
	fp := ChatFingerprint(base)
	if fp == ChatFingerprint(ChatRequest{Model: "m2", Messages: base.Messages, Temperature: 0.1}) {
		t.Fatal("model should affect fingerprint")
	}
	if fp == ChatFingerprint(ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "y"}}, Temperature: 0.1}) {
		t.Fatal("messages should affect fingerprint")
	}
	if fp == ChatFingerprint(ChatRequest{Model: "m", Messages: base.Messages, Temperature: 0.2}) {
		t.Fatal("temperature should affect fingerprint")
	}
	if fp == ChatFingerprint(ChatRequest{Model: "m", Messages: base.Messages, Temperature: 0.1, JSONSchema: map[string]any{"type": "object"}}) {
		t.Fatal("schema should affect fingerprint")
	}
}

func TestProviderChatTextCacheAndBypass(t *testing.T) {
	mock := &mockOpenAI{chatContent: "answer"}
	provider, _, _ := newTestProvider(t, mock, nil)
	ctx := context.Background()
	req := ChatRequest{
		Messages:    []Message{{Role: "user", Content: "hello"}},
		Temperature: 0.2,
	}

	first, err := provider.ChatText(ctx, req)
	if err != nil {
		t.Fatalf("first ChatText: %v", err)
	}
	if first.Content != "answer" || first.CacheHit || first.CostUSD <= 0 {
		t.Fatalf("first response = %+v", first)
	}
	if first.PromptTokens != 10 || first.CompletionTokens != 5 {
		t.Fatalf("usage = %d/%d, want 10/5", first.PromptTokens, first.CompletionTokens)
	}
	if mock.chatCalls != 1 {
		t.Fatalf("chatCalls = %d, want 1", mock.chatCalls)
	}
	spentAfterFirst := provider.budget.Spent()
	if math.Abs(spentAfterFirst-first.CostUSD) > 1e-12 {
		t.Fatalf("spent = %v, want %v", spentAfterFirst, first.CostUSD)
	}
	if mock.lastChatBody["model"] != "gpt-4o-mini" {
		t.Fatalf("request model = %v", mock.lastChatBody["model"])
	}

	second, err := provider.ChatText(ctx, req)
	if err != nil {
		t.Fatalf("second ChatText: %v", err)
	}
	if !second.CacheHit || second.CostUSD != 0 || second.Content != "answer" {
		t.Fatalf("second response = %+v", second)
	}
	if mock.chatCalls != 1 {
		t.Fatalf("cache hit issued HTTP request: chatCalls = %d", mock.chatCalls)
	}
	if provider.budget.Spent() != spentAfterFirst {
		t.Fatalf("cache hit changed spend: %v -> %v", spentAfterFirst, provider.budget.Spent())
	}

	// Temperature participates in the fingerprint.
	req.Temperature = 0.9
	if _, err := provider.ChatText(ctx, req); err != nil {
		t.Fatalf("changed temperature: %v", err)
	}
	if mock.chatCalls != 2 {
		t.Fatalf("changed temperature chatCalls = %d, want 2", mock.chatCalls)
	}

	// BypassCache forces a live call.
	req.BypassCache = true
	bypassed, err := provider.ChatText(ctx, req)
	if err != nil {
		t.Fatalf("bypass: %v", err)
	}
	if bypassed.CacheHit || mock.chatCalls != 3 {
		t.Fatalf("bypass response=%+v calls=%d", bypassed, mock.chatCalls)
	}
}

func TestProviderChatJSONFencedAndSchema(t *testing.T) {
	mock := &mockOpenAI{jsonContent: "```json\n{\"title\":\"ok\",\"count\":2}\n```"}
	provider, _, _ := newTestProvider(t, mock, nil)
	ctx := context.Background()
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"title": map[string]any{"type": "string"},
			"count": map[string]any{"type": "integer"},
		},
	}
	req := ChatRequest{
		Messages:   []Message{{Role: "user", Content: "return JSON"}},
		SchemaName: "card",
		JSONSchema: schema,
	}
	var target struct {
		Title string `json:"title"`
		Count int    `json:"count"`
	}
	resp, err := provider.ChatJSON(ctx, req, &target)
	if err != nil {
		t.Fatalf("ChatJSON: %v", err)
	}
	if target.Title != "ok" || target.Count != 2 {
		t.Fatalf("target = %+v", target)
	}
	if resp.Content != `{"title":"ok","count":2}` {
		t.Fatalf("content = %q, want fenced JSON stripped", resp.Content)
	}
	rf, ok := mock.lastChatBody["response_format"].(map[string]any)
	if !ok || rf["type"] != "json_schema" {
		t.Fatalf("response_format = %#v, want json_schema", mock.lastChatBody["response_format"])
	}
	js, _ := rf["json_schema"].(map[string]any)
	if js == nil || js["name"] != "card" || js["schema"] == nil {
		t.Fatalf("json_schema = %#v", rf["json_schema"])
	}

	// Cached JSON response also decodes without another HTTP call.
	var target2 struct {
		Title string `json:"title"`
		Count int    `json:"count"`
	}
	resp2, err := provider.ChatJSON(ctx, req, &target2)
	if err != nil {
		t.Fatalf("cached ChatJSON: %v", err)
	}
	if !resp2.CacheHit || target2.Count != 2 || mock.chatCalls != 1 {
		t.Fatalf("cached ChatJSON resp=%+v target=%+v calls=%d", resp2, target2, mock.chatCalls)
	}

	// Without a schema, json_object mode is used.
	mock.mu.Lock()
	mock.jsonContent = `{"title":"plain","count":3}`
	mock.mu.Unlock()
	noSchemaReq := ChatRequest{Messages: []Message{{Role: "user", Content: "json please"}}}
	var target3 struct {
		Title string `json:"title"`
		Count int    `json:"count"`
	}
	if _, err := provider.ChatJSON(ctx, noSchemaReq, &target3); err != nil {
		t.Fatalf("ChatJSON json_object: %v", err)
	}
	rf2, _ := mock.lastChatBody["response_format"].(map[string]any)
	if rf2 == nil || rf2["type"] != "json_object" {
		t.Fatalf("response_format = %#v, want json_object", mock.lastChatBody["response_format"])
	}
	if target3.Title != "plain" || target3.Count != 3 {
		t.Fatalf("target3 = %+v", target3)
	}

	// Invalid JSON is validated and rejected.
	mock.mu.Lock()
	mock.jsonContent = "not json at all"
	mock.mu.Unlock()
	badReq := ChatRequest{Messages: []Message{{Role: "user", Content: "bad json"}}}
	if _, err := provider.ChatJSON(ctx, badReq, &target3); err == nil {
		t.Fatal("ChatJSON should reject non-JSON content")
	}
}

func TestProviderRetryOnTransient(t *testing.T) {
	mock := &mockOpenAI{chatContent: "recovered", failNextChat: 2}
	provider, _, _ := newTestProvider(t, mock, func(cfg *OpenAIConfig) {
		cfg.MaxRetries = 3
	})
	resp, err := provider.ChatText(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "retry"}},
	})
	if err != nil {
		t.Fatalf("ChatText after retries: %v", err)
	}
	if resp.Content != "recovered" {
		t.Fatalf("content = %q", resp.Content)
	}
	if mock.chatCalls != 3 {
		t.Fatalf("chatCalls = %d, want 3", mock.chatCalls)
	}
}

func TestProviderEmbedBatchingAndCache(t *testing.T) {
	mock := &mockOpenAI{}
	provider, _, _ := newTestProvider(t, mock, nil)
	ctx := context.Background()
	texts := []string{"a", "bb", "ccc", "dddd", "eeeee"}

	vecs, err := provider.Embed(ctx, texts)
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(vecs) != len(texts) {
		t.Fatalf("len(vecs) = %d, want %d", len(vecs), len(texts))
	}
	for i, vec := range vecs {
		want0 := float64(len(texts[i]))
		want1 := float64(texts[i][0])
		norm := math.Sqrt(want0*want0 + want1*want1)
		if len(vec) != 2 || math.Abs(float64(vec[0])-want0/norm) > 1e-5 || math.Abs(float64(vec[1])-want1/norm) > 1e-5 {
			t.Fatalf("vecs[%d] = %v, want normalized [%v %v]", i, vec, want0/norm, want1/norm)
		}
	}
	if mock.embedCalls != 3 {
		t.Fatalf("embedCalls = %d, want 3 (batch size 2 over 5 texts)", mock.embedCalls)
	}
	wantBatches := [][]string{{"a", "bb"}, {"ccc", "dddd"}, {"eeeee"}}
	if len(mock.embedBatches) != len(wantBatches) {
		t.Fatalf("batches = %v", mock.embedBatches)
	}
	for i := range wantBatches {
		if len(mock.embedBatches[i]) != len(wantBatches[i]) {
			t.Fatalf("batch %d = %v, want %v", i, mock.embedBatches[i], wantBatches[i])
		}
		for j := range wantBatches[i] {
			if mock.embedBatches[i][j] != wantBatches[i][j] {
				t.Fatalf("batch %d = %v, want %v", i, mock.embedBatches[i], wantBatches[i])
			}
		}
	}
	spent := provider.budget.Spent()
	if spent <= 0 {
		t.Fatalf("embedding spend = %v, want > 0", spent)
	}

	// Identical request is served entirely from cache.
	vecs2, err := provider.Embed(ctx, texts)
	if err != nil {
		t.Fatalf("second Embed: %v", err)
	}
	if mock.embedCalls != 3 {
		t.Fatalf("cache hit issued HTTP requests: embedCalls = %d", mock.embedCalls)
	}
	if provider.budget.Spent() != spent {
		t.Fatalf("cache hit changed spend: %v -> %v", spent, provider.budget.Spent())
	}
	for i := range vecs {
		if vecs[i][0] != vecs2[i][0] || vecs[i][1] != vecs2[i][1] {
			t.Fatalf("cached vec[%d] = %v, want %v", i, vecs2[i], vecs[i])
		}
	}

	// Partial cache: only missing inputs are sent.
	partial := []string{"a", "new", "bb"}
	vecs3, err := provider.Embed(ctx, partial)
	if err != nil {
		t.Fatalf("partial Embed: %v", err)
	}
	if mock.embedCalls != 4 {
		t.Fatalf("embedCalls = %d, want 4", mock.embedCalls)
	}
	if len(mock.embedBatches[3]) != 1 || mock.embedBatches[3][0] != "new" {
		t.Fatalf("partial batch = %v, want [new]", mock.embedBatches[3])
	}
	checkNormVec := func(v []float32, raw0, raw1 float64) bool {
		norm := math.Sqrt(raw0*raw0 + raw1*raw1)
		return len(v) == 2 && math.Abs(float64(v[0])-raw0/norm) <= 1e-5 && math.Abs(float64(v[1])-raw1/norm) <= 1e-5
	}
	if !checkNormVec(vecs3[0], 1, 'a') || !checkNormVec(vecs3[2], 2, 'b') || !checkNormVec(vecs3[1], 3, 'n') {
		t.Fatalf("partial vecs = %v", vecs3)
	}
}

func TestProviderBudgetHardStopAndCacheHitZeroCost(t *testing.T) {
	mock := &mockOpenAI{chatContent: "ok"}
	budget := NewBudgetTracker(0.01)
	provider, _, _ := newTestProvider(t, mock, func(cfg *OpenAIConfig) {
		cfg.Budget = budget
	})
	ctx := context.Background()
	req := ChatRequest{Messages: []Message{{Role: "user", Content: "budget"}}}

	// First call is allowed and cached.
	if _, err := provider.ChatText(ctx, req); err != nil {
		t.Fatalf("first ChatText: %v", err)
	}
	if mock.chatCalls != 1 {
		t.Fatalf("chatCalls = %d, want 1", mock.chatCalls)
	}

	// Drain the budget directly, then verify cache hits still succeed at $0.
	if err := budget.Record(1.0); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("drain budget err = %v, want ErrBudgetExceeded", err)
	}
	cached, err := provider.ChatText(ctx, req)
	if err != nil {
		t.Fatalf("cache hit under exhausted budget: %v", err)
	}
	if !cached.CacheHit || cached.CostUSD != 0 || mock.chatCalls != 1 {
		t.Fatalf("cached resp=%+v calls=%d", cached, mock.chatCalls)
	}

	// Any new live call must fail before hitting the network.
	fresh := ChatRequest{Messages: []Message{{Role: "user", Content: "new work"}}}
	_, err = provider.ChatText(ctx, fresh)
	if !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("fresh ChatText err = %v, want ErrBudgetExceeded", err)
	}
	if mock.chatCalls != 1 {
		t.Fatalf("budget-exceeded call hit network: chatCalls = %d", mock.chatCalls)
	}

	// Embeddings also hard-stop before HTTP.
	if _, err := provider.Embed(ctx, []string{"x"}); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("Embed err = %v, want ErrBudgetExceeded", err)
	}
	if mock.embedCalls != 0 {
		t.Fatalf("budget-exceeded embed hit network: embedCalls = %d", mock.embedCalls)
	}
}

func TestBudgetTrackerOutOfOrderReservations(t *testing.T) {
	bt := NewBudgetTracker(10)
	idA, err := bt.Reserve(8)
	if err != nil {
		t.Fatal(err)
	}
	idB, err := bt.Reserve(2)
	if err != nil {
		t.Fatal(err)
	}
	// B completes first with actual cost 2; A (reserved 8) is still in flight.
	if err := bt.RecordReservation(idB, 2); err != nil {
		t.Fatal(err)
	}
	if rem := bt.Remaining(); rem != 0 {
		t.Fatalf("expected 0 remaining while A(8) is in flight, got %v", rem)
	}
	if _, err := bt.Reserve(6); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("expected ErrBudgetExceeded, got %v", err)
	}
	bt.ReleaseReservation(idA)
	if rem := bt.Remaining(); rem != 8 {
		t.Fatalf("expected 8 remaining after releasing A, got %v", rem)
	}
}

func TestCacheVersionV2AndEmbedIdentity(t *testing.T) {
	if cacheFormatVersion != "v2" {
		t.Fatalf("cacheFormatVersion = %q, want v2", cacheFormatVersion)
	}
	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:        "https://api.example.com/v1/",
		APIKey:         "test-key",
		ChatModel:      "gpt-4o-mini",
		EmbeddingModel: "text-embedding-3-small",
	})
	if p.maxInputRunes != 4000 {
		t.Fatalf("default maxInputRunes = %d, want 4000", p.maxInputRunes)
	}
	prov, baseURL, mdl := p.EmbedIdentity()
	if prov != "openai" || baseURL != "https://api.example.com/v1" || mdl != "text-embedding-3-small" {
		t.Fatalf("unexpected EmbedIdentity: %q %q %q", prov, baseURL, mdl)
	}
	comp := &CompositeProvider{Embedder: p}
	cProv, cURL, cMdl := comp.EmbedIdentity()
	if cProv != prov || cURL != baseURL || cMdl != mdl {
		t.Fatalf("CompositeProvider.EmbedIdentity mismatch: %q %q %q", cProv, cURL, cMdl)
	}

	// Strict origin credential isolation: different port or scheme must not inherit key.
	if allowCredentialForBase("http://localhost:8080/v1", "http://localhost:9090/v1") {
		t.Fatal("must not share credential across different ports on localhost")
	}
	if allowCredentialForBase("https://api.example.com/v1", "http://api.example.com/v1") {
		t.Fatal("must not share credential across different schemes")
	}
	if !allowCredentialForBase("https://api.example.com/v1", "https://api.example.com:443/v1") {
		t.Fatal("expected default HTTPS port 443 to match")
	}
}
