package llm

import "context"

// ToolCall represents a model-requested tool invocation.
type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolDefinition declares a callable function tool for chat models.
type ToolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// Message represents a chat message in an OpenAI-compatible request.
type Message struct {
	Role       string     `json:"role"` // system | user | assistant | tool
	Content    string     `json:"content"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

// ChatRequest configures a chat or structured-JSON completion call.
type ChatRequest struct {
	Model       string           `json:"model"`
	Messages    []Message        `json:"messages"`
	Temperature float64          `json:"temperature"`
	MaxTokens   int              `json:"max_tokens,omitempty"`
	SchemaName  string           `json:"schema_name,omitempty"`
	JSONSchema  map[string]any   `json:"json_schema,omitempty"`
	Tools       []ToolDefinition `json:"tools,omitempty"`
	ToolChoice  any              `json:"tool_choice,omitempty"`
	BypassCache bool             `json:"bypass_cache,omitempty"`
}

// ChatResponse returns completion text and token/cost accounting.
type ChatResponse struct {
	Content          string     `json:"content"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	FinishReason     string     `json:"finish_reason,omitempty"`
	Model            string     `json:"model"`
	PromptTokens     int        `json:"prompt_tokens"`
	CompletionTokens int        `json:"completion_tokens"`
	CostUSD          float64    `json:"cost_usd"`
	CacheHit         bool       `json:"cache_hit"`
}

// StreamCallbacks receives incremental output deltas during streaming chat calls.
type StreamCallbacks struct {
	OnTextDelta func(delta string)
	OnTextReset func()
}

// StreamProvider is an optional extension of ModelProvider supporting token streaming and tool calls.
type StreamProvider interface {
	ChatStream(ctx context.Context, req ChatRequest, cb StreamCallbacks) (*ChatResponse, error)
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
