package llm

import "context"

// Message represents a chat message in an OpenAI-compatible request.
type Message struct {
	Role    string `json:"role"` // system | user | assistant
	Content string `json:"content"`
}

// ChatRequest configures a chat or structured-JSON completion call.
type ChatRequest struct {
	Model       string         `json:"model"`
	Messages    []Message      `json:"messages"`
	Temperature float64        `json:"temperature"`
	MaxTokens   int            `json:"max_tokens,omitempty"`
	SchemaName  string         `json:"schema_name,omitempty"`
	JSONSchema  map[string]any `json:"json_schema,omitempty"`
	BypassCache bool           `json:"bypass_cache,omitempty"`
}

// ChatResponse returns completion text and token/cost accounting.
type ChatResponse struct {
	Content          string  `json:"content"`
	Model            string  `json:"model"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	CostUSD          float64 `json:"cost_usd"`
	CacheHit         bool    `json:"cache_hit"`
}

// CostEstimate summarizes projected token and USD expenditure for --dry-run.
type CostEstimate struct {
	Model            string  `json:"model"`
	Requests         int     `json:"requests"`
	PromptTokens     int     `json:"prompt_tokens"`
	CompletionTokens int     `json:"completion_tokens"`
	EstimatedUSD     float64 `json:"estimated_usd"`
}

// ModelProvider abstracts LLM completions, structured JSON output, and embeddings.
type ModelProvider interface {
	ChatText(ctx context.Context, req ChatRequest) (*ChatResponse, error)
	ChatJSON(ctx context.Context, req ChatRequest, target any) (*ChatResponse, error)
	Embed(ctx context.Context, texts []string) ([][]float32, error)
	EstimateCost(model string, promptTokens, completionTokens int) float64
}
