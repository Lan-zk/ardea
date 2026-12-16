package llm_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Lan-zk/ardea/internal/llm"
)

func TestChatJSONResponseFormatFallbackAndLocalEmbedder(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := calls.Add(1)
		if _, hasRF := body["response_format"]; hasRF && n == 1 {
			http.Error(w, `{"error":"response_format unsupported"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": `{"ok":true}`}}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
		})
	}))
	defer srv.Close()

	chat := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:    srv.URL,
		ChatModel:  "test-model",
		MaxRetries: 0,
	})
	comp := &llm.CompositeProvider{
		Chat:     chat,
		Local:    llm.NewLocalEmbedder(256),
		UseLocal: true,
	}

	var out struct {
		OK bool `json:"ok"`
	}
	if _, err := comp.ChatJSON(context.Background(), llm.ChatRequest{
		Messages:   []llm.Message{{Role: "user", Content: "hi"}},
		SchemaName: "test_schema",
		JSONSchema: map[string]any{"type": "object"},
	}, &out); err != nil {
		t.Fatalf("ChatJSON fallback failed: %v", err)
	}
	if !out.OK || calls.Load() != 2 {
		t.Fatalf("unexpected fallback result ok=%v calls=%d", out.OK, calls.Load())
	}

	vecs, err := comp.Embed(context.Background(), []string{"恩典与自由", "grace and freedom"})
	if err != nil {
		t.Fatalf("Local Embed: %v", err)
	}
	if len(vecs) != 2 || len(vecs[0]) != 256 || len(vecs[1]) != 256 {
		t.Fatalf("unexpected local embed dims: %d", len(vecs))
	}
}

func TestChatJSONRetryOnEmptyResponse(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		content := ""
		if n > 1 {
			content = `Here is the JSON: {"ok":true}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": content}}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
		})
	}))
	defer srv.Close()

	chat := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:    srv.URL,
		ChatModel:  "test-model",
		MaxRetries: 0,
	})
	var out struct {
		OK bool `json:"ok"`
	}
	if _, err := chat.ChatJSON(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{{Role: "user", Content: "hi"}},
	}, &out); err != nil {
		t.Fatalf("ChatJSON empty retry failed: %v", err)
	}
	if !out.OK || calls.Load() != 2 {
		t.Fatalf("expected retry success on call 2, got ok=%v calls=%d", out.OK, calls.Load())
	}
}

func TestChatTruncationGuard(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var maxTokens []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			MaxTokens int `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		maxTokens = append(maxTokens, body.MaxTokens)
		mu.Unlock()
		n := calls.Add(1)
		content := "complete"
		finish := "stop"
		if n == 1 {
			content = "partial"
			finish = "length"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]any{"content": content},
				"finish_reason": finish,
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
		})
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	cache, err := llm.NewFileCache(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	chat := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:    srv.URL,
		ChatModel:  "test-model",
		Cache:      cache,
		MaxRetries: 0,
	})
	resp, err := chat.ChatText(context.Background(), llm.ChatRequest{
		Messages:  []llm.Message{{Role: "user", Content: "hi"}},
		MaxTokens: 1024,
	})
	if err != nil {
		t.Fatalf("ChatText after truncation retry: %v", err)
	}
	if resp.Content != "complete" || calls.Load() != 2 {
		t.Fatalf("response=%+v calls=%d, want complete after 2 calls", resp, calls.Load())
	}
	mu.Lock()
	gotMax := append([]int(nil), maxTokens...)
	mu.Unlock()
	if len(gotMax) != 2 || gotMax[0] != 1024 || gotMax[1] != 32768 {
		t.Fatalf("max_tokens attempts = %v, want [1024 32768]", gotMax)
	}

	// An always-truncated response must return ErrOutputTruncated and never touch the cache.
	alwaysDir := t.TempDir()
	alwaysCache, err := llm.NewFileCache(alwaysDir)
	if err != nil {
		t.Fatal(err)
	}
	var alwaysCalls atomic.Int32
	always := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		alwaysCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]any{"content": "partial"},
				"finish_reason": "length",
			}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5},
		})
	}))
	defer always.Close()
	truncating := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:    always.URL,
		ChatModel:  "test-model",
		Cache:      alwaysCache,
		MaxRetries: 0,
	})
	_, err = truncating.ChatText(context.Background(), llm.ChatRequest{
		Messages:  []llm.Message{{Role: "user", Content: "hi"}},
		MaxTokens: 1024,
	})
	if !errors.Is(err, llm.ErrOutputTruncated) {
		t.Fatalf("err = %v, want ErrOutputTruncated", err)
	}
	if alwaysCalls.Load() != 2 {
		t.Fatalf("always truncated calls = %d, want 2", alwaysCalls.Load())
	}
	entries, err := os.ReadDir(alwaysDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("truncated response was cached: %v", entries)
	}

	// Already at 32768 tokens: no further retry.
	alwaysCalls.Store(0)
	_, err = truncating.ChatText(context.Background(), llm.ChatRequest{
		Messages:    []llm.Message{{Role: "user", Content: "hi"}},
		MaxTokens:   32768,
		BypassCache: true,
	})
	if !errors.Is(err, llm.ErrOutputTruncated) || alwaysCalls.Load() != 1 {
		t.Fatalf("err=%v calls=%d, want ErrOutputTruncated after 1 call", err, alwaysCalls.Load())
	}
}

func TestEstimateCostLocalModelsAreFree(t *testing.T) {
	for _, model := range []string{"local", "none", "ardea-local-hash-v1", "LOCAL"} {
		if got := llm.EstimateCost(model, 1_000_000, 1_000_000); got != 0 {
			t.Fatalf("EstimateCost(%q) = %v, want 0", model, got)
		}
	}
}
