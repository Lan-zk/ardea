package llm

import (
	"context"
	"strings"
	"time"
)

// CompositeProvider routes Chat requests to the configured chat ModelProvider.
type CompositeProvider struct {
	Chat      ModelProvider
	ChatModel string
}

func (p *CompositeProvider) ChatText(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	return p.Chat.ChatText(ctx, req)
}

func (p *CompositeProvider) SupportsStream() bool {
	if p == nil || p.Chat == nil {
		return false
	}
	_, ok := p.Chat.(StreamProvider)
	return ok
}

func (p *CompositeProvider) ChatStream(ctx context.Context, req ChatRequest, cb StreamCallbacks) (*ChatResponse, error) {
	if sp, ok := p.Chat.(StreamProvider); ok {
		return sp.ChatStream(ctx, req, cb)
	}
	resp, err := p.Chat.ChatText(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp != nil && resp.Content != "" && cb.OnTextDelta != nil {
		cb.OnTextDelta(resp.Content)
	}
	return resp, nil
}

func (p *CompositeProvider) ChatJSON(ctx context.Context, req ChatRequest, target any) (*ChatResponse, error) {
	return p.Chat.ChatJSON(ctx, req, target)
}

func (p *CompositeProvider) EstimateCost(model string, promptTokens, completionTokens int) float64 {
	return p.Chat.EstimateCost(model, promptTokens, completionTokens)
}

// WithBudget returns a shallow copy whose chat provider is bound to a fresh
// budget tracker when it supports rebinding.
func (p *CompositeProvider) WithBudget(budget *BudgetTracker) ModelProvider {
	if p == nil {
		return nil
	}
	cp := *p
	if rebind, ok := p.Chat.(interface {
		WithBudget(*BudgetTracker) ModelProvider
	}); ok {
		cp.Chat = rebind.WithBudget(budget)
	}
	return &cp
}

// ProbeConnection sends a minimal uncached chat check to verify live connectivity and credentials.
func ProbeConnection(ctx context.Context, provider ModelProvider, modelName string) (time.Duration, string, error) {
	start := time.Now()
	resp, err := provider.ChatText(ctx, ChatRequest{
		Model:       strings.TrimSpace(modelName),
		Messages:    []Message{{Role: "user", Content: "Reply with OK only."}},
		MaxTokens:   128,
		Temperature: 0,
		BypassCache: true,
	})
	dur := time.Since(start)
	if err != nil {
		return dur, "", err
	}
	return dur, strings.TrimSpace(resp.Content), nil
}

var _ ModelProvider = (*CompositeProvider)(nil)
