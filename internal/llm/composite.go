package llm

import (
	"context"
	"strings"
	"time"
)

// CompositeProvider routes Chat requests to ChatProvider and Embed requests
// either to EmbedProvider or to a local deterministic LocalEmbedder.
type CompositeProvider struct {
	Chat      ModelProvider
	Embedder  ModelProvider
	Local     *LocalEmbedder
	UseLocal  bool
	ChatModel string
}

// Embed delegates to LocalEmbedder when UseLocal is true, otherwise to Embedder/Chat.
func (p *CompositeProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if p.UseLocal && p.Local != nil {
		return p.Local.EmbedTexts(texts), nil
	}
	if p.Embedder != nil {
		return p.Embedder.Embed(ctx, texts)
	}
	return p.Chat.Embed(ctx, texts)
}

// EmbedIdentity reports the active embedding provider identity for vector-space provenance.
func (p *CompositeProvider) EmbedIdentity() (provider, baseURL, model string) {
	if p == nil {
		return "", "", ""
	}
	if p.UseLocal && p.Local != nil {
		return "local", "local://hash", "local-hash"
	}
	target := p.Embedder
	if target == nil {
		target = p.Chat
	}
	if id, ok := target.(interface {
		EmbedIdentity() (string, string, string)
	}); ok {
		return id.EmbedIdentity()
	}
	return "", "", ""
}

// ResolveEmbedIdentity resolves fallback endpoints if needed and returns the active embedding identity.
func (p *CompositeProvider) ResolveEmbedIdentity(ctx context.Context) (provider, baseURL, model string, err error) {
	if p == nil {
		return "", "", "", nil
	}
	if p.UseLocal && p.Local != nil {
		return "local", "local://hash", "local-hash", nil
	}
	target := p.Embedder
	if target == nil {
		target = p.Chat
	}
	if rid, ok := target.(interface {
		ResolveEmbedIdentity(context.Context) (string, string, string, error)
	}); ok {
		return rid.ResolveEmbedIdentity(ctx)
	}
	prov, baseURL, model := p.EmbedIdentity()
	return prov, baseURL, model, nil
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

// WithBudget returns a shallow copy whose chat and embedding providers are bound
// to a fresh budget tracker when they support rebinding.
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
	if rebind, ok := p.Embedder.(interface {
		WithBudget(*BudgetTracker) ModelProvider
	}); ok {
		cp.Embedder = rebind.WithBudget(budget)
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
