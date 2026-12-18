package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

type BuildOptions struct {
	Mode         string
	BudgetUSD    float64
	DryRun       bool
	BookIDs      []string
	Concurrency  int
	ForceRebuild bool
	VerifyStance bool
	ProgressFn   func(stage string, done, total int, msg string)
}

type DryRunReport struct {
	Books                     int
	SectionsSelected          int
	EstimatedPromptTokens     int
	EstimatedCompletionTokens int
	EstimatedUSD              float64
}

type BuildResult struct {
	DryRun         *DryRunReport
	CardsCreated   int
	ConceptsCount  int
	TopicsCount    int
	PagesWritten   int
	HumanPreserved int
	SpentUSD       float64
}

type Engine struct {
	Lib      *library.Library
	Meta     storage.MetaStore
	Lexical  storage.LexicalIndex
	Vector   storage.VectorIndex
	Provider llm.ModelProvider
	Budget   *llm.BudgetTracker
}

func NewEngine(lib *library.Library, meta storage.MetaStore, lex storage.LexicalIndex, vec storage.VectorIndex, provider llm.ModelProvider, budget *llm.BudgetTracker) *Engine {
	return &Engine{lib, meta, lex, vec, provider, budget}
}

type build struct {
	*Engine
	opts                 BuildOptions
	result               *BuildResult
	ledger               *llm.BudgetTracker
	providerTracksBudget bool
	start                float64
	llmSem               chan struct{}
	s4Mu                 sync.Mutex
	activeSlugs          map[string]bool
}

func (e *Engine) newBuild(opts BuildOptions) *build {
	if opts.ProgressFn == nil {
		opts.ProgressFn = func(string, int, int, string) {}
	}
	if opts.Concurrency <= 0 {
		opts.Concurrency = max(1, e.Lib.Config.LLM.MaxConcurrency)
	}
	limit := opts.BudgetUSD
	if limit <= 0 && e.Budget != nil && e.Budget.LimitUSD() > 0 {
		limit = e.Budget.LimitUSD()
	}
	if limit <= 0 && e.Lib != nil && e.Lib.Config.Build.DefaultBudget > 0 {
		limit = e.Lib.Config.Build.DefaultBudget
	}
	b := &build{
		Engine: e,
		opts:   opts,
		result: &BuildResult{},
		ledger: llm.NewBudgetTracker(limit),
		llmSem: make(chan struct{}, max(1, opts.Concurrency)),
	}
	if e.Provider != nil {
		if rebind, ok := e.Provider.(interface {
			WithBudget(*llm.BudgetTracker) llm.ModelProvider
		}); ok {
			cp := *e
			cp.Provider = rebind.WithBudget(b.ledger)
			b.Engine = &cp
			b.providerTracksBudget = true
		}
	}
	if e.Budget != nil {
		b.start = e.Budget.Spent()
	}
	return b
}

func (b *build) spent() float64 {
	if b.providerTracksBudget {
		return b.ledger.Spent()
	}
	// Service.Open gives the provider and engine the same cumulative tracker.
	if b.Budget != nil && b.Budget.Spent() > b.start {
		return b.Budget.Spent() - b.start
	}
	return b.ledger.Spent()
}

func (e *Engine) requireRealModels() error {
	cp, ok := e.Provider.(*llm.CompositeProvider)
	if !ok {
		return nil
	}
	if cp.UseLocal && os.Getenv("ARDEA_ALLOW_LOCAL_EMBED") != "1" {
		return errors.New("build requires a configured real embedding model (local/none is disabled; configure [embedding] in ardea.toml)")
	}
	if !cp.UseLocal {
		if id, ok := e.Provider.(interface{ EmbedIdentity() (string, string, string) }); ok {
			_, _, mdl := id.EmbedIdentity()
			if strings.TrimSpace(mdl) == "" {
				return errors.New("build requires a configured embedding model in [embedding]")
			}
		}
	}
	if cp.Chat == nil {
		return errors.New("build requires a configured chat/reasoning model in [llm]")
	}
	if e.Lib != nil {
		if strings.EqualFold(strings.TrimSpace(e.Lib.Config.LLM.Provider), "none") {
			return errors.New("build requires a configured chat/reasoning model (llm.provider=none is disabled)")
		}
		if strings.TrimSpace(e.Lib.Config.LLM.FastModel) == "" && strings.TrimSpace(e.Lib.Config.LLM.StrongModel) == "" && strings.TrimSpace(cp.ChatModel) == "" {
			return errors.New("build requires fast_model or strong_model in [llm]")
		}
		if oa, ok := cp.Chat.(*llm.OpenAIProvider); ok && strings.TrimSpace(oa.BaseURL()) == "" {
			return errors.New("build requires a configured chat base_url in [llm]")
		}
	}
	return nil
}

func (e *Engine) RunBuild(ctx context.Context, opts BuildOptions) (*BuildResult, error) {
	if opts.Mode == "" {
		opts.Mode = e.Lib.Config.Build.DefaultMode
	}
	if opts.Mode == "" {
		opts.Mode = "full"
	}
	if opts.Mode != "full" && opts.Mode != "preview" {
		return nil, fmt.Errorf("unknown build mode %q", opts.Mode)
	}
	if !opts.DryRun {
		if err := e.requireRealModels(); err != nil {
			return nil, err
		}
		if e.Lib != nil {
			unlock, err := library.AcquireLock(ctx, e.Lib.Root)
			if err != nil {
				return nil, err
			}
			defer unlock()
		}
	}
	b := e.newBuild(opts)
	defer func() { b.result.SpentUSD = b.spent() }()
	docs, err := e.documents(ctx, opts.BookIDs)
	if err != nil {
		return nil, err
	}
	tasks, err := b.plan(ctx, docs)
	if err != nil {
		return nil, err
	}
	if opts.DryRun {
		cards, err := e.readCards(ctx)
		if err != nil {
			return nil, err
		}
		b.result.DryRun = b.estimate(len(docs), tasks, cards)
		return b.result, nil
	}
	if e.Provider == nil {
		return nil, errors.New("build requires a model provider")
	}
	if err = b.extract(ctx, tasks); err != nil {
		return b.result, fmt.Errorf("S1: %w", err)
	}
	b.opts.ProgressFn("S2", 0, 1, "归并概念")
	cards, err := e.readCards(ctx)
	if err != nil {
		return b.result, err
	}
	concepts, vectors, err := b.mergeConcepts(ctx, cards)
	if err != nil {
		return b.result, fmt.Errorf("S2: %w", err)
	}
	b.result.ConceptsCount = len(concepts)
	b.opts.ProgressFn("S2", 1, 1, "归并完成")
	b.opts.ProgressFn("S3", 0, 1, "构建知识地图")
	tree, err := b.createMap(ctx, cards, concepts, vectors)
	if err != nil {
		return b.result, fmt.Errorf("S3: %w", err)
	}
	b.result.TopicsCount = len(tree.Topics)
	b.opts.ProgressFn("S3", 1, 1, "地图完成")
	if err = b.compile(ctx, cards, tree, ""); err != nil {
		return b.result, fmt.Errorf("S4: %w", err)
	}
	return b.result, nil
}

func (e *Engine) documents(ctx context.Context, ids []string) ([]*model.CanonicalDocument, error) {
	books, err := e.Meta.ListBooks(ctx)
	if err != nil {
		return nil, err
	}
	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}
	var docs []*model.CanonicalDocument
	for _, book := range books {
		if len(ids) > 0 && !wanted[book.BookID] {
			continue
		}
		delete(wanted, book.BookID)
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, err := os.ReadFile(e.Lib.DocIRPath(book.BookID, book.ActiveRevID))
		if err != nil {
			return nil, err
		}
		var doc model.CanonicalDocument
		if err = json.Unmarshal(data, &doc); err != nil {
			return nil, err
		}
		if doc.Book.BookID != book.BookID || doc.Revision.RevisionID != book.ActiveRevID {
			return nil, fmt.Errorf("doc-ir mismatch for %s", book.BookID)
		}
		docs = append(docs, &doc)
	}
	for id := range wanted {
		return nil, fmt.Errorf("unknown book %q", id)
	}
	return docs, nil
}

func (b *build) estimate(books int, tasks []sectionTask, cards []model.SectionCard) *DryRunReport {
	r := &DryRunReport{Books: books}
	cfg := b.Lib.Config
	add := func(name string, n, in, out int) {
		r.EstimatedPromptTokens += n * in
		r.EstimatedCompletionTokens += n * out
		r.EstimatedUSD += float64(n) * llm.EstimateCost(name, in, out)
	}
	changed := map[string]bool{}
	surfaces := map[string]bool{}
	for _, card := range cards {
		if b.opts.ForceRebuild {
			changed[card.BookID] = true
		}
		for _, m := range card.Mentions {
			surfaces[m.Surface] = true
		}
	}
	for _, t := range tasks {
		if t.done {
			continue
		}
		changed[t.doc.Book.BookID] = true
		r.SectionsSelected++
		add(cfg.LLM.FastModel, 1, llm.EstimateTokens(b.Lib.Prompts["s1_card.md"]+cardFormat+t.input()), 512)
		if b.paidEmbedding() {
			add(cfg.Embedding.Model, 1, llm.EstimateTokens(t.input())+128, 0)
		}
	}
	// Before extraction, assume one new surface per section, one candidate
	// per surface, and roughly ten concepts per topic. Ignore retries and cache hits.
	terms := len(surfaces) + r.SectionsSelected
	topics := (terms + 9) / 10
	if b.paidEmbedding() {
		add(cfg.Embedding.Model, terms, 8, 0)
	}
	if terms > 1 {
		add(cfg.LLM.FastModel, (terms+15)/16, llm.EstimateTokens(b.Lib.Prompts["s2_merge.md"])+min(terms, 16)*256, 256)
	}
	add(cfg.LLM.FastModel, topics, llm.EstimateTokens(b.Lib.Prompts["s3_name.md"])+384, 80)
	changedTerms := r.SectionsSelected
	if b.opts.ForceRebuild {
		changedTerms = terms
	}
	pages := len(changed) + changedTerms + (changedTerms+9)/10
	if pages > 0 {
		cardsPerPage := min(max(1, b.Lib.WikiRules.MaxCardsPerPage), max(1, (len(cards)+r.SectionsSelected+pages-1)/pages*3))
		add(cfg.LLM.StrongModel, pages, llm.EstimateTokens(b.Lib.Prompts["s4_compile.md"])+cardsPerPage*512, 1024)
	}
	return r
}

type llmRole int

const (
	roleAuto llmRole = iota
	roleFast
	roleStrong
)

func (b *build) chat(ctx context.Context, file, format, input string, target any) (string, error) {
	return b.chatWithRole(ctx, roleAuto, file, format, input, nil, target)
}

func (b *build) chatWithSchema(ctx context.Context, file, format, input string, schema map[string]any, target any) (string, error) {
	return b.chatWithRole(ctx, roleAuto, file, format, input, schema, target)
}

func (b *build) chatWithRole(ctx context.Context, role llmRole, file, format, input string, schema map[string]any, target any) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	prompt := b.Lib.Prompts[file]
	if strings.TrimSpace(prompt) == "" {
		return "", fmt.Errorf("missing prompt %s", file)
	}
	cfg := b.Lib.Config.LLM
	name, limit := cfg.FastModel, 16384
	if role == roleStrong || (role == roleAuto && target == nil) {
		name, limit = cfg.StrongModel, 16384
	}
	req := llm.ChatRequest{
		Model: name, Temperature: cfg.Temperature, MaxTokens: limit,
		JSONSchema:  schema,
		BypassCache: b.opts.ForceRebuild && target == nil,
		Messages: []llm.Message{
			{Role: "system", Content: prompt + "\n" + format},
			{Role: "user", Content: input},
		},
	}
	var resID uint64
	recorded := false
	if !b.providerTracksBudget {
		estimate := llm.EstimateCost(name, llm.EstimateTokens(prompt+format+input)+16, limit)
		var err error
		resID, err = b.ledger.Reserve(estimate)
		if err != nil {
			return "", err
		}
		defer func() {
			if !recorded {
				b.ledger.ReleaseReservation(resID)
			}
		}()
	}
	if b.llmSem != nil {
		select {
		case b.llmSem <- struct{}{}:
			defer func() { <-b.llmSem }()
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	var resp *llm.ChatResponse
	var err error
	if target == nil {
		resp, err = b.Provider.ChatText(ctx, req)
	} else {
		resp, err = b.Provider.ChatJSON(ctx, req, target)
	}
	if err != nil {
		return "", err
	}
	if !b.providerTracksBudget {
		recorded = true
		if err = b.ledger.RecordReservation(resID, resp.CostUSD); err != nil {
			return "", err
		}
	}
	return resp.Content, nil
}

func (b *build) embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	inputs := make([]string, len(texts))
	for i, text := range texts {
		r := []rune(text)
		inputs[i] = string(r[:min(len(r), 32000)])
	}
	var cost float64
	var resID uint64
	recorded := false
	if b.paidEmbedding() && !b.providerTracksBudget {
		cost = llm.EstimateCost(b.Lib.Config.Embedding.Model, llm.EstimateTokens(strings.Join(inputs, " ")), 0)
		var err error
		resID, err = b.ledger.Reserve(cost)
		if err != nil {
			return nil, err
		}
		defer func() {
			if !recorded {
				b.ledger.ReleaseReservation(resID)
			}
		}()
	}
	vecs, err := b.Provider.Embed(ctx, inputs)
	if b.paidEmbedding() && !b.providerTracksBudget && err == nil {
		recorded = true
		err = b.ledger.RecordReservation(resID, cost)
	}
	if err != nil {
		return nil, err
	}
	if len(vecs) != len(texts) {
		return nil, errors.New("embedding count mismatch")
	}
	for _, v := range vecs {
		if len(v) == 0 || len(v) != len(vecs[0]) {
			return nil, errors.New("invalid embedding dimension")
		}
	}
	return vecs, nil
}

func shortID(prefix, s string) string {
	sum := sha256.Sum256([]byte(s))
	return fmt.Sprintf("%s_%x", prefix, sum[:8])
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".ardea-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (b *build) paidEmbedding() bool {
	provider := b.Lib.Config.Embedding.Provider
	return provider != "local" && provider != "none"
}
