package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestOpenAIProviderSSEStreamingWithReasoningAndKeepalive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode request: %v", err)
		}
		if stream, _ := req["stream"].(bool); !stream {
			t.Fatalf("expected stream=true in request, got %#v", req["stream"])
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		flusher, _ := w.(http.Flusher)

		_, _ = fmt.Fprint(w, ": keepalive\n\n")
		_, _ = fmt.Fprint(w, "data: {\"model\":\"deepseek-r\",\"choices\":[{\"delta\":{\"reasoning_content\":\"internal thought\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"model\":\"deepseek-r\",\"choices\":[{\"delta\":{\"content\":\"Hello \"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"model\":\"deepseek-r\",\"choices\":[{\"delta\":{\"content\":\"World\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"model\":\"deepseek-r\",\"choices\":[],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":34,\"total_tokens\":46}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer srv.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:        srv.URL + "/v1",
		ChatModel:      "deepseek-r",
		RetryBaseDelay: 5 * time.Millisecond,
	})
	resp, err := p.ChatText(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("ChatText failed: %v", err)
	}
	if resp.Content != "Hello World" {
		t.Fatalf("unexpected content %q (reasoning_content must not leak)", resp.Content)
	}
	if resp.PromptTokens != 12 || resp.CompletionTokens != 34 {
		t.Fatalf("unexpected usage: prompt=%d completion=%d", resp.PromptTokens, resp.CompletionTokens)
	}
}

func TestOpenAIProviderSSEPrematureEOFRetries(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			// Empty premature stream with no [DONE] or finish_reason.
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"recovered\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:        srv.URL + "/v1",
		ChatModel:      "m1",
		MaxRetries:     2,
		RetryBaseDelay: 5 * time.Millisecond,
	})
	resp, err := p.ChatText(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("ChatText failed: %v", err)
	}
	if resp.Content != "recovered" {
		t.Fatalf("got %q, want %q", resp.Content, "recovered")
	}
	if attempts.Load() != 2 {
		t.Fatalf("expected 2 attempts, got %d", attempts.Load())
	}
}

func TestOpenAIProviderCapabilityFallbackOn400(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode: %v", err)
		}
		_, hasStreamOpts := req["stream_options"]
		stream, _ := req["stream"].(bool)
		_, hasRespFmt := req["response_format"]
		seen = append(seen, fmt.Sprintf("stream=%v,opts=%v,fmt=%v", stream, hasStreamOpts, hasRespFmt))

		if hasStreamOpts {
			http.Error(w, "unsupported stream_options", http.StatusBadRequest)
			return
		}
		if hasRespFmt {
			http.Error(w, "unsupported response_format", http.StatusBadRequest)
			return
		}
		if stream {
			http.Error(w, "stream unsupported", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "m1",
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": `{"ok":true}`},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 3, "total_tokens": 8},
		})
	}))
	defer srv.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:        srv.URL + "/v1",
		ChatModel:      "m1",
		MaxRetries:     1,
		RetryBaseDelay: 5 * time.Millisecond,
	})
	var target struct {
		OK bool `json:"ok"`
	}
	_, err := p.ChatJSON(context.Background(), ChatRequest{
		Messages:   []Message{{Role: "user", Content: "hi"}},
		JSONSchema: map[string]any{"type": "object"},
	}, &target)
	if err != nil {
		t.Fatalf("ChatJSON failed: %v", err)
	}
	if !target.OK {
		t.Fatalf("expected target.OK=true")
	}
	if len(seen) != 4 {
		t.Fatalf("expected 4 capability fallback requests, got %v", seen)
	}
}

func TestOpenAIProviderSSEEmptyContentFallsBackToNonStreaming(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode: %v", err)
		}
		stream, _ := req["stream"].(bool)
		if n <= 2 {
			if !stream {
				t.Fatalf("attempt %d: expected stream=true", n)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"reasoning_content\":\"only thoughts\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		if stream {
			t.Fatalf("attempt %d: expected non-streaming fallback stream=false", n)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "m1",
			"choices": []map[string]any{{
				"message":       map[string]any{"role": "assistant", "content": "non-stream ok"},
				"finish_reason": "stop",
			}},
		})
	}))
	defer srv.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:        srv.URL + "/v1",
		ChatModel:      "m1",
		MaxRetries:     3,
		RetryBaseDelay: 5 * time.Millisecond,
	})
	resp, err := p.ChatText(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("ChatText failed: %v", err)
	}
	if resp.Content != "non-stream ok" {
		t.Fatalf("got %q, want %q", resp.Content, "non-stream ok")
	}
	if attempts.Load() != 3 {
		t.Fatalf("expected 3 attempts, got %d", attempts.Load())
	}
}

func TestOpenAIProviderSSEInBandErrorRetries(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 1 {
			_, _ = fmt.Fprint(w, "data: {\"error\":{\"message\":\"upstream dropped\"}}\n\n")
			return
		}
		_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:        srv.URL + "/v1",
		ChatModel:      "m1",
		MaxRetries:     2,
		RetryBaseDelay: 5 * time.Millisecond,
	})
	resp, err := p.ChatText(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("ChatText failed: %v", err)
	}
	if resp.Content != "ok" || attempts.Load() != 2 {
		t.Fatalf("content=%q attempts=%d", resp.Content, attempts.Load())
	}
}

func TestOpenAIProviderSSEPartialTruncationAndCorruptChunkRetry(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		switch n {
		case 1:
			// Partial content followed by premature EOF without [DONE] or finish_reason.
			_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\n")
		case 2:
			// Corrupted JSON chunk before completion.
			_, _ = fmt.Fprint(w, "data: {corrupt\n\n")
		default:
			_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"complete\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}
	}))
	defer srv.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:        srv.URL + "/v1",
		ChatModel:      "m1",
		MaxRetries:     3,
		RetryBaseDelay: 5 * time.Millisecond,
	})
	scoped := p.WithBudget(NewBudgetTracker(10.0))
	resp, err := scoped.ChatText(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("ChatText failed: %v", err)
	}
	if resp.Content != "complete" || attempts.Load() != 3 {
		t.Fatalf("content=%q attempts=%d", resp.Content, attempts.Load())
	}
}

func TestOpenAIStreamTextAndToolCalls(t *testing.T) {
	var call atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := call.Add(1)
		switch n {
		case 1:
			// SSE text + multi-chunk tool_calls assembly.
			if _, ok := body["tools"]; !ok {
				t.Errorf("expected tools in first request")
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"先查一下\"}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"search_\",\"arguments\":\"{\\\"q\\\":\"}}]}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"passages\",\"arguments\":\"\\\"恩典\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		case 2:
			// Non-streaming JSON tool_calls fallback.
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"model":"m1","choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_2","type":"function","function":{"name":"list_books","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"回答\"}},{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"完成\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}
	}))
	defer srv.Close()

	p := NewOpenAIProvider(OpenAIConfig{BaseURL: srv.URL + "/v1", ChatModel: "m1"})
	tools := []ToolDefinition{{Name: "search_passages", Parameters: map[string]any{"type": "object"}}}

	var deltas []string
	r1, err := p.ChatStream(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
		Tools:    tools,
	}, StreamCallbacks{OnTextDelta: func(d string) { deltas = append(deltas, d) }})
	if err != nil {
		t.Fatalf("ChatStream 1: %v", err)
	}
	if strings.Join(deltas, "") != "先查一下" || len(r1.ToolCalls) != 1 || r1.ToolCalls[0].ID != "call_1" || r1.ToolCalls[0].Name != "search_passages" || r1.ToolCalls[0].Arguments != `{"q":"恩典"}` {
		t.Fatalf("unexpected r1=%+v deltas=%v", r1, deltas)
	}

	r2, err := p.ChatStream(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
		Tools:    tools,
	}, StreamCallbacks{})
	if err != nil {
		t.Fatalf("ChatStream 2: %v", err)
	}
	if len(r2.ToolCalls) != 1 || r2.ToolCalls[0].Name != "list_books" {
		t.Fatalf("unexpected r2=%+v", r2)
	}

	var deltas3 []string
	r3, err := p.ChatStream(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	}, StreamCallbacks{OnTextDelta: func(d string) { deltas3 = append(deltas3, d) }})
	if err != nil {
		t.Fatalf("ChatStream 3: %v", err)
	}
	if r3.Content != "回答完成" || strings.Join(deltas3, "") != "回答完成" {
		t.Fatalf("unexpected r3=%+v deltas3=%v", r3, deltas3)
	}
}

func TestOpenAIProviderSSEPartialRetryResetsTextAndTools400ShortCircuits(t *testing.T) {
	// 1. SSE partial drop resets streamed buffer before retry.
	var sseCalls int
	srvSSE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sseCalls++
		w.Header().Set("Content-Type", "text/event-stream")
		if sseCalls == 1 {
			_, _ = w.Write([]byte("data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"前半句\"},\"finish_reason\":\"\"}]}\n\n"))
			return // drop without [DONE]
		}
		_, _ = w.Write([]byte("data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"完整回答\"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srvSSE.Close()

	pSSE := NewOpenAIProvider(OpenAIConfig{
		BaseURL:        srvSSE.URL,
		APIKey:         "k",
		ChatModel:      "m1",
		MaxRetries:     1,
		RetryBaseDelay: time.Millisecond,
	})
	var buf strings.Builder
	resets := 0
	resp, err := pSSE.ChatStream(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
	}, StreamCallbacks{
		OnTextDelta: func(d string) { buf.WriteString(d) },
		OnTextReset: func() { resets++; buf.Reset() },
	})
	if err != nil {
		t.Fatalf("ChatStream retry: %v", err)
	}
	if resets != 1 || buf.String() != "完整回答" || resp.Content != "完整回答" {
		t.Fatalf("expected 1 reset and clean '完整回答', got resets=%d buf=%q resp=%q", resets, buf.String(), resp.Content)
	}

	// 2. HTTP 400 rejecting tools must fail immediately on 1st attempt without stripping stream_options/stream.
	var toolCalls int
	srvTools := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		toolCalls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"tools parameter is not supported by this model"}}`))
	}))
	defer srvTools.Close()

	pTools := NewOpenAIProvider(OpenAIConfig{
		BaseURL:    srvTools.URL,
		APIKey:     "k",
		ChatModel:  "m1",
		MaxRetries: 2,
	})
	_, err = pTools.ChatStream(context.Background(), ChatRequest{
		Messages: []Message{{Role: "user", Content: "hi"}},
		Tools:    []ToolDefinition{{Name: "search_passages"}},
	}, StreamCallbacks{})
	if err == nil {
		t.Fatal("expected error when tools unsupported")
	}
	if toolCalls != 1 {
		t.Fatalf("expected immediate failure on 1st request, got %d requests", toolCalls)
	}
}

func TestOpenAIProviderCrossOriginFallback401Hint(t *testing.T) {
	var sawAuth bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/health") || r.URL.Path == "/v1/models" {
			w.WriteHeader(http.StatusOK)
			return
		}
		if r.Header.Get("Authorization") != "" {
			sawAuth = true
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid API Key"}}`))
	}))
	defer srv.Close()

	p := NewOpenAIProvider(OpenAIConfig{
		BaseURL:          "http://127.0.0.1:1/v1",
		FallbackBaseURLs: []string{srv.URL + "/v1"},
		APIKey:           "secret-key",
		HTTPClient:       &http.Client{Timeout: 2 * time.Second},
	})
	_, err := p.ChatText(context.Background(), ChatRequest{Model: "m1", Messages: []Message{{Role: "user", Content: "hello"}}})
	if err == nil {
		t.Fatal("expected error from cross-origin 401 fallback")
	}
	if sawAuth {
		t.Fatal("expected cross-origin fallback not to receive primary Authorization header")
	}
	if !strings.Contains(err.Error(), "cross-origin fallback endpoint did not receive primary API key") {
		t.Fatalf("expected cross-origin hint in error, got: %v", err)
	}
}

func TestOpenAIProviderSSEChunkErrorTransientRetriesAndFatalFailsFast(t *testing.T) {
	t.Run("transient_empty_reply_retries", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := attempts.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			if n == 1 {
				_, _ = fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"Empty reply from server\"}}\n\n")
				return
			}
			_, _ = fmt.Fprint(w, "data: {\"model\":\"m1\",\"choices\":[{\"delta\":{\"content\":\"recovered\"},\"finish_reason\":\"stop\"}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer srv.Close()

		p := NewOpenAIProvider(OpenAIConfig{
			BaseURL:        srv.URL + "/v1",
			ChatModel:      "m1",
			MaxRetries:     2,
			RetryBaseDelay: 5 * time.Millisecond,
		})
		resp, err := p.ChatText(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "hi"}},
		})
		if err != nil {
			t.Fatalf("ChatText failed: %v", err)
		}
		if resp.Content != "recovered" || attempts.Load() != 2 {
			t.Fatalf("content=%q attempts=%d, want recovered on attempt 2", resp.Content, attempts.Load())
		}
	})

	t.Run("fatal_invalid_api_key_fails_immediately", func(t *testing.T) {
		var attempts atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attempts.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"code\":\"invalid_api_key\",\"message\":\"Incorrect API key provided\"}}\n\n")
		}))
		defer srv.Close()

		p := NewOpenAIProvider(OpenAIConfig{
			BaseURL:        srv.URL + "/v1",
			ChatModel:      "m1",
			MaxRetries:     3,
			RetryBaseDelay: 5 * time.Millisecond,
		})
		_, err := p.ChatText(context.Background(), ChatRequest{
			Messages: []Message{{Role: "user", Content: "hi"}},
		})
		if err == nil || !strings.Contains(err.Error(), "invalid_api_key") {
			t.Fatalf("expected fatal invalid_api_key error, got %v", err)
		}
		if attempts.Load() != 1 {
			t.Fatalf("fatal error must not retry: attempts=%d", attempts.Load())
		}
	})
}
