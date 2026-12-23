package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrOutputTruncated is returned when a chat completion still hits max_tokens
// (finish_reason=length) after the automatic retry with a larger budget.
var ErrOutputTruncated = errors.New("llm: output truncated (finish_reason=length)")

var errEmptyStreamContent = errors.New("llm: stream returned empty content")

// fatalStreamError marks an in-band SSE error that must not be retried.
type fatalStreamError struct{ err error }

func (e *fatalStreamError) Error() string { return e.err.Error() }
func (e *fatalStreamError) Unwrap() error { return e.err }

var transientStreamErrorMarkers = []string{
	"empty reply",
	"no text or tool call",
	"overloaded",
	"rate_limit",
	"temporarily unavailable",
	"server_error",
	"internal_error",
	"timeout",
	"upstream dropped",
}

func isTransientStreamError(text string) bool {
	low := strings.ToLower(text)
	for _, marker := range transientStreamErrorMarkers {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

// OpenAIConfig configures an OpenAI-compatible chat and embedding provider.
type OpenAIConfig struct {
	BaseURL          string
	FallbackBaseURLs []string
	APIKey           string
	ChatModel        string
	EmbeddingModel   string
	Temperature      float64
	EmbedBatchSize   int
	MaxInputRunes    int
	Cache            *FileCache
	Budget           *BudgetTracker
	HTTPClient       *http.Client
	MaxRetries       int           // retries after the first attempt (default 3)
	RetryBaseDelay   time.Duration // initial backoff (default 2s)
}

// OpenAIProvider implements ModelProvider against any OpenAI-compatible API
// (OpenAI, DeepSeek, Ollama, vLLM, LM Studio, or an httptest.Server).
type OpenAIProvider struct {
	baseURL        string
	baseURLs       []string
	resolvedBase   string
	resolveMu      sync.Mutex
	apiKey         string
	chatModel      string
	embeddingModel string
	temperature    float64
	embedBatchSize int
	maxInputRunes  int
	cache          *FileCache
	budget         *BudgetTracker
	client         *http.Client
	embedClient    *http.Client
	maxRetries     int
	retryBaseDelay time.Duration
}

// NewOpenAIProvider builds a provider, applying defaults for omitted config values.
func NewOpenAIProvider(cfg OpenAIConfig) *OpenAIProvider {
	maxRetries := cfg.MaxRetries
	if maxRetries == 0 {
		maxRetries = 3
	}
	if maxRetries < 0 {
		maxRetries = 0
	}
	backoff := cfg.RetryBaseDelay
	if backoff <= 0 {
		backoff = 2 * time.Second
	}
	batchSize := cfg.EmbedBatchSize
	if batchSize <= 0 {
		batchSize = 12
	}
	maxRunes := cfg.MaxInputRunes
	if maxRunes <= 0 {
		if strings.Contains(strings.ToLower(cfg.EmbeddingModel), "qwen3-embedding") {
			maxRunes = 1400
		} else {
			maxRunes = 4000
		}
	}
	client := cfg.HTTPClient
	embedClient := cfg.HTTPClient
	if client == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
		tr.TLSHandshakeTimeout = 15 * time.Second
		tr.ResponseHeaderTimeout = 180 * time.Second
		tr.IdleConnTimeout = 90 * time.Second
		client = &http.Client{Transport: tr}
		embedClient = &http.Client{Timeout: 60 * time.Second}
	}
	primary := normalizeBaseURL(cfg.BaseURL)
	urls := []string{primary}
	for _, fb := range cfg.FallbackBaseURLs {
		if norm := normalizeBaseURL(fb); norm != "" && norm != primary {
			urls = append(urls, norm)
		}
	}
	return &OpenAIProvider{
		baseURL:        primary,
		baseURLs:       urls,
		apiKey:         cfg.APIKey,
		chatModel:      cfg.ChatModel,
		embeddingModel: cfg.EmbeddingModel,
		temperature:    cfg.Temperature,
		embedBatchSize: batchSize,
		maxInputRunes:  maxRunes,
		cache:          cfg.Cache,
		budget:         cfg.Budget,
		client:         client,
		embedClient:    embedClient,
		maxRetries:     maxRetries,
		retryBaseDelay: backoff,
	}
}

// EmbedIdentity reports the provider name, normalized endpoint base URL, and embedding model.
func (p *OpenAIProvider) EmbedIdentity() (provider, baseURL, model string) {
	if p == nil {
		return "", "", ""
	}
	p.resolveMu.Lock()
	base := p.resolvedBase
	p.resolveMu.Unlock()
	if base == "" {
		base = p.baseURL
	}
	return "openai", base, p.embeddingModel
}

// ResolveEmbedIdentity probes fallback endpoints if needed and returns the active embedding identity.
func (p *OpenAIProvider) ResolveEmbedIdentity(ctx context.Context) (provider, baseURL, model string, err error) {
	if p == nil {
		return "", "", "", nil
	}
	base, err := p.resolveEndpoint(ctx)
	if err != nil {
		return "", "", "", err
	}
	return "openai", base, p.embeddingModel, nil
}

// ChatModel returns the configured chat model name.
func (p *OpenAIProvider) ChatModel() string {
	if p == nil {
		return ""
	}
	return p.chatModel
}

// BaseURL returns the configured primary base URL.
func (p *OpenAIProvider) BaseURL() string {
	if p == nil {
		return ""
	}
	return p.baseURL
}

func normalizeBaseURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "https://api.openai.com/v1"
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(raw, "/")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	if u.Path == "" {
		u.Path = "/v1"
	}
	u.RawPath = ""
	return strings.TrimRight(u.String(), "/")
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type openAIFunctionDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type openAITool struct {
	Type     string            `json:"type"`
	Function openAIFunctionDef `json:"function"`
}

type openAIToolCall struct {
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	Name       string           `json:"name,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
}

type chatCompletionRequest struct {
	Model          string          `json:"model"`
	Messages       []openAIMessage `json:"messages"`
	Temperature    float64         `json:"temperature"`
	MaxTokens      int             `json:"max_tokens,omitempty"`
	ResponseFormat any             `json:"response_format,omitempty"`
	Tools          []openAITool    `json:"tools,omitempty"`
	ToolChoice     any             `json:"tool_choice,omitempty"`
	Stream         bool            `json:"stream,omitempty"`
	StreamOptions  *streamOptions  `json:"stream_options,omitempty"`
}

type chatCompletionResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Role      string           `json:"role"`
			Content   string           `json:"content"`
			ToolCalls []openAIToolCall `json:"tool_calls,omitempty"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

func toOpenAIMessages(msgs []Message) []openAIMessage {
	out := make([]openAIMessage, len(msgs))
	for i, m := range msgs {
		om := openAIMessage{
			Role:       m.Role,
			Content:    m.Content,
			ToolCallID: m.ToolCallID,
			Name:       m.Name,
		}
		if len(m.ToolCalls) > 0 {
			om.ToolCalls = make([]openAIToolCall, len(m.ToolCalls))
			for j, tc := range m.ToolCalls {
				ot := openAIToolCall{ID: tc.ID, Type: "function"}
				ot.Function.Name = tc.Name
				ot.Function.Arguments = tc.Arguments
				om.ToolCalls[j] = ot
			}
		}
		out[i] = om
	}
	return out
}

func toOpenAITools(tools []ToolDefinition) []openAITool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]openAITool, len(tools))
	for i, t := range tools {
		out[i] = openAITool{
			Type: "function",
			Function: openAIFunctionDef{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  t.Parameters,
			},
		}
	}
	return out
}

type embeddingRequest struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type embeddingResponse struct {
	Model string `json:"model"`
	Data  []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Usage struct {
		PromptTokens int `json:"prompt_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"usage"`
}

// EstimateCost implements ModelProvider using the built-in pricing table.
func (p *OpenAIProvider) EstimateCost(model string, promptTokens, completionTokens int) float64 {
	return EstimateCost(model, promptTokens, completionTokens)
}

// WithBudget returns a copy bound to a fresh budget tracker without copying mutex state.
func (p *OpenAIProvider) WithBudget(budget *BudgetTracker) ModelProvider {
	if p == nil {
		return nil
	}
	p.resolveMu.Lock()
	resolved := p.resolvedBase
	p.resolveMu.Unlock()
	return &OpenAIProvider{
		baseURL:        p.baseURL,
		baseURLs:       slices.Clone(p.baseURLs),
		resolvedBase:   resolved,
		apiKey:         p.apiKey,
		chatModel:      p.chatModel,
		embeddingModel: p.embeddingModel,
		temperature:    p.temperature,
		embedBatchSize: p.embedBatchSize,
		maxInputRunes:  p.maxInputRunes,
		cache:          p.cache,
		budget:         budget,
		client:         p.client,
		embedClient:    p.embedClient,
		maxRetries:     p.maxRetries,
		retryBaseDelay: p.retryBaseDelay,
	}
}

func (p *OpenAIProvider) ChatText(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	resp, err := p.chat(ctx, req, false, false)
	if err != nil && strings.Contains(err.Error(), "cut at its length") {
		liveReq := req
		liveReq.BypassCache = true
		if liveReq.MaxTokens < 24576 {
			liveReq.MaxTokens = 24576
		}
		return p.chat(ctx, liveReq, false, false)
	}
	return resp, err
}

func (p *OpenAIProvider) ChatJSON(ctx context.Context, req ChatRequest, target any) (*ChatResponse, error) {
	if req.Model == "" {
		req.Model = p.chatModel
	}
	if req.Temperature == 0 && p.temperature != 0 {
		req.Temperature = p.temperature
	}
	fingerprint := chatFingerprintWithEnv(req, p.baseURL, true, req.Temperature)
	resp, err := p.chat(ctx, req, true, true)
	if err != nil {
		return nil, err
	}
	cleaned := extractJSON(stripCodeFences(resp.Content))
	if err := json.Unmarshal([]byte(cleaned), target); err != nil {
		// Retry once live with a higher token budget and explicit compact-JSON reminder.
		liveReq := req
		liveReq.BypassCache = true
		if liveReq.MaxTokens < 16384 {
			liveReq.MaxTokens = 16384
		}
		msgs := make([]Message, len(req.Messages), len(req.Messages)+1)
		copy(msgs, req.Messages)
		msgs = append(msgs, Message{Role: "user", Content: "Return valid compact JSON only."})
		liveReq.Messages = msgs

		resp, err = p.chat(ctx, liveReq, true, true)
		if err != nil {
			return nil, err
		}
		cleaned = extractJSON(stripCodeFences(resp.Content))
		if err := json.Unmarshal([]byte(cleaned), target); err != nil {
			return nil, fmt.Errorf("llm: decode JSON response: %w", err)
		}
	}
	if !req.BypassCache && !resp.CacheHit && p.cache != nil && strings.TrimSpace(cleaned) != "" {
		if err := p.cache.Put(fingerprint, &CacheEntry{
			Fingerprint:      fingerprint,
			Kind:             "chat",
			Model:            resp.Model,
			Content:          cleaned,
			PromptTokens:     resp.PromptTokens,
			CompletionTokens: resp.CompletionTokens,
		}); err != nil {
			return nil, err
		}
	}
	resp.Content = cleaned
	return resp, nil
}

func extractJSON(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
		return s
	}
	startObj := strings.IndexByte(s, '{')
	startArr := strings.IndexByte(s, '[')
	start := -1
	var closeCh byte
	if startObj >= 0 && (startArr < 0 || startObj < startArr) {
		start = startObj
		closeCh = '}'
	} else if startArr >= 0 {
		start = startArr
		closeCh = ']'
	}
	if start < 0 {
		return s
	}
	end := strings.LastIndexByte(s, closeCh)
	if end <= start {
		return s[start:]
	}
	return strings.TrimSpace(s[start : end+1])
}

func stripCodeFences(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(s, "\ufeff"))
	if !strings.HasPrefix(s, "```") {
		return s
	}
	s = strings.TrimPrefix(s, "```")
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		firstLine := strings.TrimSpace(s[:idx])
		if !strings.ContainsAny(firstLine, "{}[]\"") {
			s = s[idx+1:]
		}
	} else if trimmed := strings.TrimSpace(s); strings.HasPrefix(strings.ToLower(trimmed), "json") {
		s = strings.TrimSpace(trimmed[4:])
	}
	s = strings.TrimSpace(s)
	if idx := strings.Index(s, "```"); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

// ChatStream streams incremental text deltas and supports tool-calling turns.
func (p *OpenAIProvider) ChatStream(ctx context.Context, req ChatRequest, cb StreamCallbacks) (*ChatResponse, error) {
	if len(req.Tools) > 0 {
		req.BypassCache = true
	}
	return p.chatWithStream(ctx, req, false, len(req.Tools) > 0, cb)
}

func (p *OpenAIProvider) chat(ctx context.Context, req ChatRequest, jsonMode, deferCache bool) (*ChatResponse, error) {
	return p.chatWithStream(ctx, req, jsonMode, deferCache, StreamCallbacks{})
}

func (p *OpenAIProvider) chatWithStream(ctx context.Context, req ChatRequest, jsonMode, deferCache bool, cb StreamCallbacks) (*ChatResponse, error) {
	if req.Model == "" {
		req.Model = p.chatModel
	}
	if req.Model == "" {
		return nil, errors.New("llm: chat model is required")
	}
	if req.Temperature == 0 && p.temperature != 0 {
		req.Temperature = p.temperature
	}
	fingerprint := chatFingerprintWithEnv(req, p.baseURL, jsonMode, req.Temperature)

	if !req.BypassCache && len(req.Tools) == 0 && p.cache != nil {
		if entry, ok := p.cache.Get(fingerprint); ok && entry.Kind == "chat" {
			if entry.Content != "" && cb.OnTextDelta != nil {
				cb.OnTextDelta(entry.Content)
			}
			return &ChatResponse{
				Content:          entry.Content,
				Model:            firstNonEmpty(entry.Model, req.Model),
				PromptTokens:     entry.PromptTokens,
				CompletionTokens: entry.CompletionTokens,
				CostUSD:          0,
				CacheHit:         true,
			}, nil
		}
	}

	promptEst := estimateMessagesTokens(req.Messages)
	if len(req.JSONSchema) > 0 {
		if b, err := json.Marshal(req.JSONSchema); err == nil {
			promptEst += EstimateTokens(string(b))
		}
	}

	result, err := p.sendChat(ctx, req, jsonMode, promptEst, cb)
	if err != nil {
		return nil, err
	}
	totalPromptTokens := result.promptTokens
	totalCompletionTokens := result.completionTokens
	totalCost := result.cost
	if result.finishReason == "length" && len(result.toolCalls) == 0 {
		if req.MaxTokens >= 32768 {
			return nil, ErrOutputTruncated
		}
		retryReq := req
		retryReq.BypassCache = true
		retryReq.MaxTokens = 32768
		if cb.OnTextReset != nil {
			cb.OnTextReset()
		}
		result, err = p.sendChat(ctx, retryReq, jsonMode, promptEst, cb)
		if err != nil {
			return nil, err
		}
		totalPromptTokens += result.promptTokens
		totalCompletionTokens += result.completionTokens
		totalCost += result.cost
		if result.finishReason == "length" {
			return nil, ErrOutputTruncated
		}
	}
	if strings.TrimSpace(result.content) == "" && len(result.toolCalls) == 0 {
		return nil, errors.New("llm: empty completion")
	}
	modelUsed := result.model

	resp := &ChatResponse{
		Content:          result.content,
		ToolCalls:        result.toolCalls,
		FinishReason:     result.finishReason,
		Model:            modelUsed,
		PromptTokens:     totalPromptTokens,
		CompletionTokens: totalCompletionTokens,
		CostUSD:          totalCost,
	}

	if !deferCache && !req.BypassCache && len(req.Tools) == 0 && p.cache != nil && strings.TrimSpace(result.content) != "" {
		if err := p.cache.Put(fingerprint, &CacheEntry{
			Fingerprint:      fingerprint,
			Kind:             "chat",
			Model:            modelUsed,
			Content:          result.content,
			PromptTokens:     result.promptTokens,
			CompletionTokens: result.completionTokens,
		}); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

type chatAttempt struct {
	content          string
	toolCalls        []ToolCall
	model            string
	promptTokens     int
	completionTokens int
	cost             float64
	finishReason     string
}

func (p *OpenAIProvider) sendChat(ctx context.Context, req ChatRequest, jsonMode bool, promptEst int, cb StreamCallbacks) (*chatAttempt, error) {
	completionEst := req.MaxTokens
	if completionEst <= 0 {
		completionEst = 512
	}
	estCost := p.EstimateCost(req.Model, promptEst, completionEst)

	recorded := false
	var resID uint64
	if p.budget != nil {
		var err error
		resID, err = p.budget.Reserve(estCost)
		if err != nil {
			return nil, err
		}
		defer func() {
			if !recorded {
				p.budget.ReleaseReservation(resID)
			}
		}()
	}

	payload := chatCompletionRequest{
		Model:       req.Model,
		Messages:    toOpenAIMessages(req.Messages),
		Temperature: req.Temperature,
		MaxTokens:   req.MaxTokens,
		Tools:       toOpenAITools(req.Tools),
		ToolChoice:  req.ToolChoice,
	}
	if jsonMode {
		payload.ResponseFormat = responseFormatFor(req)
	}

	out, streamed, err := p.postChatWithStream(ctx, payload, cb)
	if err != nil {
		return nil, err
	}
	if len(out.Choices) == 0 {
		return nil, errors.New("llm: chat response contained no choices")
	}
	content := out.Choices[0].Message.Content
	if !streamed && content != "" && cb.OnTextDelta != nil {
		cb.OnTextDelta(content)
	}
	var toolCalls []ToolCall
	for _, tc := range out.Choices[0].Message.ToolCalls {
		toolCalls = append(toolCalls, ToolCall{
			ID:        tc.ID,
			Name:      tc.Function.Name,
			Arguments: tc.Function.Arguments,
		})
	}
	modelUsed := firstNonEmpty(out.Model, req.Model)

	promptTokens := out.Usage.PromptTokens
	completionTokens := out.Usage.CompletionTokens
	if promptTokens == 0 && completionTokens == 0 {
		promptTokens = promptEst
		completionTokens = EstimateTokens(content)
	}
	cost := p.EstimateCost(modelUsed, promptTokens, completionTokens)

	if p.budget != nil {
		recorded = true
		if err := p.budget.RecordReservation(resID, cost); err != nil {
			return nil, err
		}
	}

	return &chatAttempt{
		content:          content,
		toolCalls:        toolCalls,
		model:            modelUsed,
		promptTokens:     promptTokens,
		completionTokens: completionTokens,
		cost:             cost,
		finishReason:     out.Choices[0].FinishReason,
	}, nil
}

func responseFormatFor(req ChatRequest) any {
	if req.JSONSchema != nil {
		name := req.SchemaName
		if name == "" {
			name = "response"
		}
		return map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   name,
				"schema": req.JSONSchema,
			},
		}
	}
	return map[string]any{"type": "json_object"}
}

func estimateMessagesTokens(messages []Message) int {
	total := 0
	for _, m := range messages {
		total += EstimateTokens(m.Content) + 4
	}
	return total
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (p *OpenAIProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return [][]float32{}, nil
	}
	model := p.embeddingModel
	if model == "" {
		return nil, errors.New("llm: embedding model is required")
	}

	actualBase, err := p.resolveEndpoint(ctx)
	if err != nil {
		return nil, err
	}
	for round := 0; round < 2; round++ {
		out := make([][]float32, len(texts))
		var missIdx []int
		var missTexts []string
		hasCacheHits := false
		for i, text := range texts {
			if strings.TrimSpace(text) == "" {
				return nil, errors.New("llm: empty embedding input")
			}
			if p.cache != nil {
				key := EmbeddingFingerprintWithBaseURL(actualBase, model, p.maxInputRunes, text)
				if entry, ok := p.cache.Get(key); ok && entry.Kind == "embedding" && len(entry.Vector) > 0 {
					out[i] = append([]float32(nil), entry.Vector...)
					hasCacheHits = true
					continue
				}
			}
			missIdx = append(missIdx, i)
			missTexts = append(missTexts, text)
		}
		if len(missTexts) == 0 {
			if err := validateUniformEmbeddingDims(out); err != nil {
				return nil, err
			}
			return out, nil
		}

		type chunkSpan struct {
			start int
			count int
		}
		var flatChunks []string
		spans := make([]chunkSpan, len(missTexts))
		for i, text := range missTexts {
			chunks := chunkRunes(text, p.maxInputRunes, 100)
			spans[i] = chunkSpan{start: len(flatChunks), count: len(chunks)}
			flatChunks = append(flatChunks, chunks...)
		}

		flatVecs := make([][]float32, len(flatChunks))
		usedBase := ""
		for start := 0; start < len(flatChunks); start += p.embedBatchSize {
			end := start + p.embedBatchSize
			if end > len(flatChunks) {
				end = len(flatChunks)
			}
			batch := flatChunks[start:end]
			vectors, batchBase, err := p.embedBatch(ctx, model, batch)
			if err != nil {
				return nil, err
			}
			if usedBase == "" {
				usedBase = batchBase
			} else if batchBase != usedBase {
				return nil, fmt.Errorf("llm: embedding endpoint switched mid-call (%s -> %s)", usedBase, batchBase)
			}
			for j, vec := range vectors {
				flatVecs[start+j] = vec
			}
		}
		if usedBase != "" && usedBase != actualBase && hasCacheHits && round == 0 {
			actualBase = usedBase
			continue
		}
		cacheBase := usedBase
		if cacheBase == "" {
			cacheBase = actualBase
		}

		for i, sp := range spans {
			vec, err := l2NormalizeAverage(flatVecs[sp.start : sp.start+sp.count])
			if err != nil {
				return nil, err
			}
			idx := missIdx[i]
			out[idx] = vec
			if p.cache != nil {
				key := EmbeddingFingerprintWithBaseURL(cacheBase, model, p.maxInputRunes, missTexts[i])
				if err := p.cache.Put(key, &CacheEntry{
					Fingerprint: key,
					Kind:        "embedding",
					Model:       model,
					Vector:      vec,
				}); err != nil {
					return nil, err
				}
			}
		}
		if err := validateUniformEmbeddingDims(out); err != nil {
			return nil, err
		}
		return out, nil
	}
	return nil, errors.New("llm: embedding endpoint failover did not stabilize")
}

func validateUniformEmbeddingDims(vecs [][]float32) error {
	dim := 0
	for i, v := range vecs {
		if len(v) == 0 {
			return fmt.Errorf("llm: empty embedding vector at index %d", i)
		}
		if dim == 0 {
			dim = len(v)
		} else if len(v) != dim {
			return fmt.Errorf("llm: mixed embedding dimensions (%d != %d)", len(v), dim)
		}
	}
	return nil
}

func chunkRunes(text string, maxRunes, overlap int) []string {
	if maxRunes <= 0 {
		return []string{text}
	}
	r := []rune(strings.TrimSpace(text))
	if len(r) <= maxRunes {
		return []string{string(r)}
	}
	if overlap < 0 || overlap >= maxRunes {
		overlap = 0
	}
	step := maxRunes - overlap
	var chunks []string
	for start := 0; start < len(r); start += step {
		end := min(len(r), start+maxRunes)
		if chunk := strings.TrimSpace(string(r[start:end])); chunk != "" {
			chunks = append(chunks, chunk)
		}
		if end == len(r) {
			break
		}
	}
	return chunks
}

func l2NormalizeAverage(vecs [][]float32) ([]float32, error) {
	if len(vecs) == 0 {
		return nil, errors.New("llm: empty embedding chunk list")
	}
	dim := len(vecs[0])
	if dim == 0 {
		return nil, errors.New("llm: zero-dimension embedding vector")
	}
	sum := make([]float64, dim)
	for _, v := range vecs {
		if len(v) != dim {
			return nil, fmt.Errorf("llm: inconsistent embedding chunk dimensions (%d != %d)", len(v), dim)
		}
		for i := 0; i < dim; i++ {
			f := float64(v[i])
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return nil, errors.New("llm: non-finite embedding value")
			}
			sum[i] += f
		}
	}
	var normSq float64
	for i := range sum {
		sum[i] /= float64(len(vecs))
		normSq += sum[i] * sum[i]
	}
	if normSq == 0 {
		return nil, errors.New("llm: zero-norm embedding vector")
	}
	out := make([]float32, dim)
	inv := 1.0 / math.Sqrt(normSq)
	for i := range sum {
		out[i] = float32(sum[i] * inv)
	}
	return out, nil
}

func (p *OpenAIProvider) embedBatch(ctx context.Context, model string, batch []string) ([][]float32, string, error) {
	promptEst := 0
	for _, t := range batch {
		promptEst += EstimateTokens(t)
	}
	estCost := EstimateCost(model, promptEst, 0)

	recorded := false
	var resID uint64
	if p.budget != nil {
		var err error
		resID, err = p.budget.Reserve(estCost)
		if err != nil {
			return nil, "", err
		}
		defer func() {
			if !recorded {
				p.budget.ReleaseReservation(resID)
			}
		}()
	}

	var resp embeddingResponse
	usedBase, err := p.postJSON(ctx, "/embeddings", embeddingRequest{Model: model, Input: batch}, &resp)
	if err != nil {
		return nil, "", err
	}
	if len(resp.Data) != len(batch) {
		return nil, "", fmt.Errorf("llm: embedding response returned %d vectors for %d inputs", len(resp.Data), len(batch))
	}

	sort.SliceStable(resp.Data, func(i, j int) bool { return resp.Data[i].Index < resp.Data[j].Index })
	vectors := make([][]float32, len(resp.Data))
	expectedDim := 0
	for i, item := range resp.Data {
		if item.Index != i {
			return nil, "", fmt.Errorf("llm: embedding response index mismatch at %d (got %d)", i, item.Index)
		}
		if len(item.Embedding) == 0 {
			return nil, "", fmt.Errorf("llm: embedding response returned empty vector at index %d", i)
		}
		if expectedDim == 0 {
			expectedDim = len(item.Embedding)
		} else if len(item.Embedding) != expectedDim {
			return nil, "", fmt.Errorf("llm: embedding response mixed dimensions (%d != %d)", len(item.Embedding), expectedDim)
		}
		vectors[i] = item.Embedding
	}

	if p.budget != nil {
		tokens := resp.Usage.PromptTokens
		if tokens <= 0 {
			tokens = promptEst
		}
		recorded = true
		if err := p.budget.RecordReservation(resID, EstimateCost(model, tokens, 0)); err != nil {
			return nil, "", err
		}
	}

	return vectors, usedBase, nil
}

func (p *OpenAIProvider) resolveEndpoint(ctx context.Context) (string, error) {
	if len(p.baseURLs) <= 1 {
		return p.baseURL, nil
	}
	p.resolveMu.Lock()
	defer p.resolveMu.Unlock()
	if p.resolvedBase != "" {
		return p.resolvedBase, nil
	}
	probeClient := &http.Client{Timeout: 3 * time.Second}
	for _, base := range p.baseURLs {
		if p.probeHealth(ctx, probeClient, base) {
			p.resolvedBase = base
			return base, nil
		}
	}
	return "", fmt.Errorf("llm: all embedding endpoints unreachable (%s); check service status (e.g. qwen3-embedding-ctl status)", strings.Join(p.baseURLs, ", "))
}

func allowCredentialForBase(primary, target string) bool {
	if target == "" {
		return true
	}
	if normalizeBaseURL(primary) == normalizeBaseURL(target) {
		return true
	}
	pu, perr := url.Parse(primary)
	tu, terr := url.Parse(target)
	if perr != nil || terr != nil || pu.Scheme == "" || tu.Scheme == "" {
		return false
	}
	if !strings.EqualFold(pu.Scheme, tu.Scheme) || !strings.EqualFold(pu.Hostname(), tu.Hostname()) {
		return false
	}
	return effectivePort(pu) == effectivePort(tu)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func (p *OpenAIProvider) probeHealth(ctx context.Context, client *http.Client, base string) bool {
	u, err := url.Parse(base)
	if err != nil {
		return false
	}
	u.Path = "/health"
	u.RawQuery = ""
	healthURL := u.String()
	for i := 0; i < 3; i++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, healthURL, nil)
		if err != nil {
			return false
		}
		resp, err := client.Do(req)
		if err != nil {
			return false
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
			return true
		}
		if resp.StatusCode == http.StatusServiceUnavailable && i < 2 {
			if err := sleepCtx(ctx, time.Second); err != nil {
				return false
			}
			continue
		}
		return false
	}
	return false
}

func (p *OpenAIProvider) postJSON(ctx context.Context, path string, payload any, out any) (string, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("llm: marshal request: %w", err)
	}
	httpClient := p.client
	if path == "/embeddings" && p.embedClient != nil {
		httpClient = p.embedClient
	}
	attempts := p.maxRetries + 1
	backoff := p.retryBaseDelay
	var lastErr error

	for attempt := 0; attempt < attempts; attempt++ {
		base, err := p.resolveEndpoint(ctx)
		if err != nil {
			return "", err
		}
		endpoint := base + path
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return "", fmt.Errorf("llm: build request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if p.apiKey != "" && allowCredentialForBase(p.baseURL, base) {
			req.Header.Set("Authorization", "Bearer "+p.apiKey)
		}

		resp, err := httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("llm: request failed: %w", err)
			if len(p.baseURLs) > 1 {
				p.resolveMu.Lock()
				p.resolvedBase = ""
				p.resolveMu.Unlock()
			}
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			if attempt+1 < attempts {
				if err := sleepCtx(ctx, backoff); err != nil {
					return "", err
				}
				backoff *= 2
				continue
			}
			return "", lastErr
		}

		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("llm: read response: %w", readErr)
			if attempt+1 < attempts {
				if err := sleepCtx(ctx, backoff); err != nil {
					return "", err
				}
				backoff *= 2
				continue
			}
			return "", lastErr
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if err := json.Unmarshal(respBody, out); err != nil {
				return "", fmt.Errorf("llm: decode response: %w", err)
			}
			return base, nil
		}

		lastErr = fmt.Errorf("llm: %s returned HTTP %d: %s", path, resp.StatusCode, strings.TrimSpace(string(respBody)))
		if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) && p.apiKey != "" && !allowCredentialForBase(p.baseURL, base) {
			lastErr = fmt.Errorf("%w (cross-origin fallback endpoint did not receive primary API key; update base_url to the active endpoint)", lastErr)
		}
		retryable := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		if !retryable || attempt+1 >= attempts {
			return "", lastErr
		}
		if err := sleepCtx(ctx, backoff); err != nil {
			return "", err
		}
		backoff *= 2
	}
	return "", lastErr
}

func (p *OpenAIProvider) postChat(ctx context.Context, payload chatCompletionRequest) (*chatCompletionResponse, error) {
	out, _, err := p.postChatWithStream(ctx, payload, StreamCallbacks{})
	return out, err
}

func (p *OpenAIProvider) postChatWithStream(ctx context.Context, payload chatCompletionRequest, cb StreamCallbacks) (*chatCompletionResponse, bool, error) {
	payload.Stream = true
	payload.StreamOptions = &streamOptions{IncludeUsage: true}

	attempts := p.maxRetries + 1
	backoff := p.retryBaseDelay
	const maxBackoff = 30 * time.Second
	const attemptCeiling = 20 * time.Minute
	const sseIdleTimeout = 180 * time.Second

	var lastErr error
	degradations := 0

	for attempt := 0; attempt < attempts; {
		base, err := p.resolveEndpoint(ctx)
		if err != nil {
			return nil, false, err
		}
		endpoint := base + "/chat/completions"
		body, err := json.Marshal(payload)
		if err != nil {
			return nil, false, fmt.Errorf("llm: marshal request: %w", err)
		}
		attemptCtx, cancelAttempt := context.WithTimeout(ctx, attemptCeiling)
		req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			cancelAttempt()
			return nil, false, fmt.Errorf("llm: build request: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream, application/json")
		if p.apiKey != "" && allowCredentialForBase(p.baseURL, base) {
			req.Header.Set("Authorization", "Bearer "+p.apiKey)
		}

		resp, err := p.client.Do(req)
		if err != nil {
			cancelAttempt()
			lastErr = fmt.Errorf("llm: request failed: %w", err)
			if len(p.baseURLs) > 1 {
				p.resolveMu.Lock()
				p.resolvedBase = ""
				p.resolveMu.Unlock()
			}
			if ctx.Err() != nil {
				return nil, false, ctx.Err()
			}
			attempt++
			if attempt < attempts {
				if err := sleepCtx(ctx, backoff); err != nil {
					return nil, false, err
				}
				backoff = min(backoff*2, maxBackoff)
			}
			continue
		}

		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			ct := strings.ToLower(resp.Header.Get("Content-Type"))
			if strings.Contains(ct, "text/event-stream") {
				emittedDelta := false
				wrappedCB := cb
				if cb.OnTextDelta != nil {
					origDelta := cb.OnTextDelta
					wrappedCB.OnTextDelta = func(d string) {
						if d != "" {
							emittedDelta = true
						}
						origDelta(d)
					}
				}
				out, sseErr := readSSEChatResponse(resp.Body, sseIdleTimeout, wrappedCB)
				cancelAttempt()
				if sseErr == nil {
					return out, true, nil
				}
				if ctx.Err() != nil {
					return nil, false, ctx.Err()
				}
				var fatal *fatalStreamError
				if errors.As(sseErr, &fatal) {
					return nil, false, sseErr
				}
				lastErr = sseErr
				if errors.Is(sseErr, errEmptyStreamContent) && payload.Stream && attempt >= 1 {
					payload.Stream = false
					payload.StreamOptions = nil
				}
				attempt++
				if attempt < attempts {
					if emittedDelta && cb.OnTextReset != nil {
						cb.OnTextReset()
					}
					if err := sleepCtx(ctx, backoff); err != nil {
						return nil, false, err
					}
					backoff = min(backoff*2, maxBackoff)
					continue
				}
				return nil, false, lastErr
			}

			respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
			resp.Body.Close()
			cancelAttempt()
			if readErr != nil {
				if ctx.Err() != nil {
					return nil, false, ctx.Err()
				}
				lastErr = fmt.Errorf("llm: read response: %w", readErr)
				attempt++
				if attempt < attempts {
					if err := sleepCtx(ctx, backoff); err != nil {
						return nil, false, err
					}
					backoff = min(backoff*2, maxBackoff)
					continue
				}
				return nil, false, lastErr
			}
			var out chatCompletionResponse
			if err := json.Unmarshal(respBody, &out); err != nil {
				return nil, false, fmt.Errorf("llm: decode response: %w", err)
			}
			if len(out.Choices) > 0 && strings.TrimSpace(out.Choices[0].Message.Content) == "" && len(out.Choices[0].Message.ToolCalls) == 0 && out.Choices[0].FinishReason != "length" {
				lastErr = errors.New("llm: empty chat completion")
				attempt++
				if attempt < attempts {
					if err := sleepCtx(ctx, backoff); err != nil {
						return nil, false, err
					}
					backoff = min(backoff*2, maxBackoff)
					continue
				}
				return nil, false, lastErr
			}
			return &out, false, nil
		}

		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		retryAfter := parseRetryAfter(resp.Header.Get("Retry-After"), maxBackoff)
		resp.Body.Close()
		cancelAttempt()

		if (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity) && degradations < 3 {
			if len(payload.Tools) > 0 && isToolsParamRejection(string(respBody)) {
				return nil, false, fmt.Errorf("llm: /chat/completions returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
			}
			degraded := false
			switch {
			case payload.StreamOptions != nil:
				payload.StreamOptions = nil
				degraded = true
			case payload.ResponseFormat != nil:
				payload.ResponseFormat = nil
				degraded = true
			case payload.Stream:
				payload.Stream = false
				degraded = true
			}
			if degraded {
				degradations++
				continue
			}
		}

		lastErr = fmt.Errorf("llm: /chat/completions returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
		retryable := resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		attempt++
		if !retryable || attempt >= attempts {
			return nil, false, lastErr
		}
		wait := backoff
		if retryAfter > wait {
			wait = retryAfter
		}
		if err := sleepCtx(ctx, wait); err != nil {
			return nil, false, err
		}
		backoff = min(backoff*2, maxBackoff)
	}
	return nil, false, lastErr
}

func isToolsParamRejection(body string) bool {
	low := strings.ToLower(body)
	return (strings.Contains(low, "tool") || strings.Contains(low, "function")) &&
		(strings.Contains(low, "unsupported") || strings.Contains(low, "not support") || strings.Contains(low, "invalid") || strings.Contains(low, "unknown"))
}

type sseToolCallDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function"`
}

type sseChatChunk struct {
	Model   string `json:"model"`
	Error   any    `json:"error,omitempty"`
	Choices []struct {
		Delta struct {
			Content          string             `json:"content"`
			ReasoningContent string             `json:"reasoning_content"`
			ToolCalls        []sseToolCallDelta `json:"tool_calls,omitempty"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

func readSSEChatResponse(body io.ReadCloser, idleTimeout time.Duration, cb StreamCallbacks) (*chatCompletionResponse, error) {
	defer body.Close()

	var timedOut sync.Mutex
	isTimedOut := false
	var timer *time.Timer
	if idleTimeout > 0 {
		timer = time.AfterFunc(idleTimeout, func() {
			timedOut.Lock()
			isTimedOut = true
			timedOut.Unlock()
			_ = body.Close()
		})
		defer timer.Stop()
	}

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	var content strings.Builder
	type toolAcc struct {
		id   string
		name string
		args strings.Builder
	}
	toolCallsMap := map[int]*toolAcc{}
	var modelUsed string
	var finishReason string
	var promptTokens, completionTokens, totalTokens int
	sawDone := false

	for scanner.Scan() {
		if timer != nil {
			timer.Reset(idleTimeout)
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			sawDone = true
			break
		}
		var chunk sseChatChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			if !sawDone && finishReason == "" {
				return nil, fmt.Errorf("llm: malformed stream chunk: %w", err)
			}
			continue
		}
		if chunk.Error != nil {
			err := fmt.Errorf("llm: stream error: %v", chunk.Error)
			if isTransientStreamError(err.Error()) {
				return nil, fmt.Errorf("%w: %v", errEmptyStreamContent, err)
			}
			return nil, &fatalStreamError{err: err}
		}
		if chunk.Model != "" {
			modelUsed = chunk.Model
		}
		if chunk.Usage != nil {
			if chunk.Usage.PromptTokens > 0 {
				promptTokens = chunk.Usage.PromptTokens
			}
			if chunk.Usage.CompletionTokens > 0 {
				completionTokens = chunk.Usage.CompletionTokens
			}
			if chunk.Usage.TotalTokens > 0 {
				totalTokens = chunk.Usage.TotalTokens
			}
		}
		if len(chunk.Choices) > 0 {
			ch := chunk.Choices[0]
			if ch.Delta.Content != "" {
				content.WriteString(ch.Delta.Content)
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(ch.Delta.Content)
				}
			}
			for _, tc := range ch.Delta.ToolCalls {
				acc := toolCallsMap[tc.Index]
				if acc == nil {
					acc = &toolAcc{}
					toolCallsMap[tc.Index] = acc
				}
				if tc.ID != "" {
					acc.id = tc.ID
				}
				if tc.Function.Name != "" {
					acc.name += tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					acc.args.WriteString(tc.Function.Arguments)
				}
			}
			if ch.FinishReason != "" {
				finishReason = ch.FinishReason
			}
		}
	}

	if err := scanner.Err(); err != nil {
		timedOut.Lock()
		expired := isTimedOut
		timedOut.Unlock()
		if expired {
			return nil, fmt.Errorf("llm: stream idle timeout after %s", idleTimeout)
		}
		return nil, fmt.Errorf("llm: read stream: %w", err)
	}
	if !sawDone && finishReason == "" {
		return nil, errors.New("llm: stream truncated before completion")
	}
	var assembledTools []openAIToolCall
	if len(toolCallsMap) > 0 {
		indices := make([]int, 0, len(toolCallsMap))
		for idx := range toolCallsMap {
			indices = append(indices, idx)
		}
		slices.Sort(indices)
		for _, idx := range indices {
			acc := toolCallsMap[idx]
			ot := openAIToolCall{ID: acc.id, Type: "function"}
			ot.Function.Name = acc.name
			ot.Function.Arguments = acc.args.String()
			assembledTools = append(assembledTools, ot)
		}
	}
	if strings.TrimSpace(content.String()) == "" && len(assembledTools) == 0 && finishReason != "length" {
		return nil, errEmptyStreamContent
	}

	var out chatCompletionResponse
	out.Model = modelUsed
	out.Usage.PromptTokens = promptTokens
	out.Usage.CompletionTokens = completionTokens
	out.Usage.TotalTokens = totalTokens
	out.Choices = append(out.Choices, struct {
		Message struct {
			Role      string           `json:"role"`
			Content   string           `json:"content"`
			ToolCalls []openAIToolCall `json:"tool_calls,omitempty"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	}{
		FinishReason: finishReason,
	})
	out.Choices[0].Message.Role = "assistant"
	out.Choices[0].Message.Content = content.String()
	out.Choices[0].Message.ToolCalls = assembledTools
	return &out, nil
}

func parseRetryAfter(raw string, capDelay time.Duration) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	secs, err := strconv.Atoi(raw)
	if err != nil || secs <= 0 {
		return 0
	}
	d := time.Duration(secs) * time.Second
	if capDelay > 0 && d > capDelay {
		return capDelay
	}
	return d
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

var (
	_ ModelProvider  = (*OpenAIProvider)(nil)
	_ StreamProvider = (*OpenAIProvider)(nil)
)

// ConfiguredEmbedIdentity never resolves fallback endpoints or probes /models.
func (p *OpenAIProvider) ConfiguredEmbedIdentity() (provider, baseURL, model string) {
	if p == nil {
		return "", "", ""
	}
	return "openai", p.baseURL, p.embeddingModel
}

func (p *CompositeProvider) ConfiguredEmbedIdentity() (provider, baseURL, model string) {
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
		ConfiguredEmbedIdentity() (string, string, string)
	}); ok {
		return id.ConfiguredEmbedIdentity()
	}
	return "", "", ""
}
