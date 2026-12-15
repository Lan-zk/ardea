package llm_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
