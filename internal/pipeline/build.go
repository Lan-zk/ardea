package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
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
	Scope        model.Scope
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
	// DeepReadingHook runs between S1 cards and S4 when Mode is "deep".
	DeepReadingHook func(ctx context.Context, docs []*model.CanonicalDocument) error
}

func NewEngine(lib *library.Library, meta storage.MetaStore, lex storage.LexicalIndex, vec storage.VectorIndex, provider llm.ModelProvider, budget *llm.BudgetTracker) *Engine {
	return &Engine{Lib: lib, Meta: meta, Lexical: lex, Vector: vec, Provider: provider, Budget: budget}
}

type build struct {
	*Engine
	opts                 BuildOptions
	mode                 string
	result               *BuildResult
	ledger               *llm.BudgetTracker
	providerTracksBudget bool
	start                float64
	llmSem               chan struct{}
	s4Mu                 sync.Mutex
	activeSlugs          map[string]bool
	surfaceSplits        map[string]map[string]string
	partialBookBuild     bool
	metaCacheOnce        sync.Once
	cachedBooks          []model.Book
	cachedSecCounts      map[string]int
	cachedSecZones       map[string]string
}

func normalizeBuildMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "preview", "inspect":
		return "inspect", nil
	case "full":
		return "full", nil
	case "deep":
		return "deep", nil
	default:
		return "", fmt.Errorf("unknown build mode %q", mode)
	}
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
		mode:   opts.Mode,
		result: &BuildResult{},
		ledger: llm.NewBudgetTracker(limit),
		llmSem: make(chan struct{}, max(1, opts.Concurrency)),
	}
	if normalized, err := normalizeBuildMode(b.mode); err == nil {
		b.mode = normalized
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
		if id, ok := e.Provider.(interface {
			EmbedIdentity() (string, string, string)
		}); ok {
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
	explicitInspect := strings.EqualFold(strings.TrimSpace(opts.Mode), "inspect")
	mode, err := normalizeBuildMode(opts.Mode)
	if err != nil {
		return nil, err
	}
	if mode == "inspect" {
		// s1_cards retains literal preview sampling for compatibility; S4 and
		// fingerprints use the normalized inspect mode.
		opts.Mode = "preview"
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
	b.mode = mode
	if b.mode == "inspect" {
		b.opts.Mode = "preview"
	}
	defer func() { b.result.SpentUSD = b.spent() }()
	bookIDs := make([]string, 0, len(opts.BookIDs))
	for _, id := range opts.BookIDs {
		if id = strings.TrimSpace(id); id != "" {
			bookIDs = append(bookIDs, id)
		}
	}
	if !opts.Scope.IsEmpty() {
		if e.Meta == nil {
			return nil, errors.New("build: metadata store unavailable for scope")
		}
		scopeIDs, err := e.Meta.ResolveBookIDsByScope(ctx, model.NormalizeScope(opts.Scope))
		if err != nil {
			return nil, err
		}
		if len(bookIDs) == 0 {
			bookIDs = append([]string(nil), scopeIDs...)
		} else {
			allowed := map[string]bool{}
			for _, id := range scopeIDs {
				allowed[id] = true
			}
			var merged []string
			for _, id := range bookIDs {
				if allowed[id] {
					merged = append(merged, id)
				}
			}
			bookIDs = merged
		}
		if len(bookIDs) == 0 {
			return nil, errors.New("build scope matched no books")
		}
	}
	b.opts.BookIDs = bookIDs
	var docs []*model.CanonicalDocument
	if len(bookIDs) > 0 {
		docs, err = e.documents(ctx, bookIDs)
	} else {
		docs, err = e.documents(ctx, nil)
	}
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
	if explicitInspect {
		for _, doc := range docs {
			if doc == nil || doc.Book.IndexOnly {
				continue
			}
			if _, err = e.RunBookInspectXRay(ctx, doc, "inspect"); err != nil {
				return b.result, fmt.Errorf("inspect xray %s: %w", doc.Book.BookID, err)
			}
		}
	}
	if b.mode == "deep" {
		if e.DeepReadingHook != nil {
			if err = e.DeepReadingHook(ctx, docs); err != nil {
				return b.result, fmt.Errorf("deep reading: %w", err)
			}
		} else if err = e.RunDeepReading(ctx, docs, 0); err != nil {
			return b.result, fmt.Errorf("deep reading: %w", err)
		}
	}
	hasMap := false
	for _, p := range []string{b.mapPath(), b.mapPath() + ".stale"} {
		if _, sErr := os.Stat(p); sErr == nil {
			hasMap = true
			break
		}
	}
	allBooksCount := len(docs)
	if e.Meta != nil {
		if bks, bErr := e.Meta.ListBooks(ctx); bErr == nil {
			allBooksCount = len(bks)
		}
	}
	b.partialBookBuild = len(opts.BookIDs) > 0 && opts.Scope.IsEmpty() && (hasMap || allBooksCount > len(docs))
	if b.partialBookBuild {
		bookIDs := make([]string, 0, len(docs))
		for _, doc := range docs {
			bookIDs = append(bookIDs, doc.Book.BookID)
		}
		if recErr := recordPendingAlignments(e.Lib, bookIDs, "partialBookBuild skipped S2/S3 cross-book alignment"); recErr != nil {
			return b.result, recErr
		}
		allCards, cErr := e.readCards(ctx)
		if cErr != nil {
			return b.result, cErr
		}
		tree, loadErr := e.LoadMap(ctx)
		if loadErr != nil {
			tree = &MapTree{}
		}
		b.result.ConceptsCount = len(tree.Concepts)
		b.result.TopicsCount = len(tree.Topics)
		if err = b.compile(ctx, allCards, tree, ""); err != nil {
			return b.result, fmt.Errorf("S4: %w", err)
		}
		return b.result, nil
	}
	b.opts.ProgressFn("S2", 0, 1, "归并概念")
	allCards, err := e.readCards(ctx)
	if err != nil {
		return b.result, err
	}
	if err := e.suggestClassifications(ctx, docs, allCards); err != nil {
		return b.result, fmt.Errorf("S1 classification: %w", err)
	}
	concepts, vectors, err := b.mergeConcepts(ctx, allCards)
	if err != nil {
		return b.result, fmt.Errorf("S2: %w", err)
	}
	b.result.ConceptsCount = len(concepts)
	b.opts.ProgressFn("S2", 1, 1, "归并完成")
	b.opts.ProgressFn("S3", 0, 1, "构建知识地图")
	tree, err := b.createMap(ctx, allCards, concepts, vectors)
	if err != nil {
		return b.result, fmt.Errorf("S3: %w", err)
	}
	b.result.TopicsCount = len(tree.Topics)
	b.opts.ProgressFn("S3", 1, 1, "地图完成")
	alignedBookIDs := make([]string, 0, len(docs))
	for _, doc := range docs {
		alignedBookIDs = append(alignedBookIDs, doc.Book.BookID)
	}
	if clearErr := clearPendingAlignments(e.Lib, alignedBookIDs); clearErr != nil {
		return b.result, clearErr
	}
	if err = b.compile(ctx, allCards, tree, ""); err != nil {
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
		e.overlayBookClassification(&doc, book)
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
		promptFile := s1PromptFile(b.Lib.Prompts, bookProfile(t.doc.Book))
		add(cfg.LLM.FastModel, 1, llm.EstimateTokens(b.Lib.Prompts[promptFile]+cardFormat+t.input()), 512)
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

// RunBuild holds the library lock. Persist suggestions together before S2 refreshes Bleve.
func (e *Engine) suggestClassifications(ctx context.Context, docs []*model.CanonicalDocument, cards []model.SectionCard) error {
	cb, err := library.LoadCurationBooks(filepath.Join(e.Lib.Root, "curation"))
	if err != nil {
		return err
	}
	byBook := map[string][]model.SectionCard{}
	for _, card := range cards {
		byBook[card.BookID] = append(byBook[card.BookID], card)
	}
	changed := map[string]model.BookClassification{}
	for _, doc := range docs {
		id := doc.Book.BookID
		cur, ok := cb.Books[id]
		if doc.Book.TagSource == model.TagSourceHuman || cur.TagSource == model.TagSourceHuman {
			continue
		}
		if !ok {
			cur = e.effectiveBookClassification(doc.Book)
		}
		tags, profile := SuggestBookClassification(doc, byBook[id])
		next := library.MergeAISuggestedClassification(cur, tags, profile)
		if ok && reflect.DeepEqual(next, cur) {
			continue
		}
		cb.Books[id] = next
		changed[id] = next
	}
	if len(changed) > 0 {
		if err := library.SaveCurationBooks(e.Lib.Root, cb); err != nil {
			return err
		}
	}
	e.Lib.Books = cb
	for id, c := range changed {
		if err := e.Meta.UpdateBookClassification(ctx, id, c); err != nil {
			return err
		}
	}
	return nil
}

// effectiveBookClassification overlays curation/books.yaml onto a book row.
func (e *Engine) effectiveBookClassification(book model.Book) model.BookClassification {
	c := model.BookClassification{
		WorkID:    strings.TrimSpace(book.WorkID),
		IndexOnly: book.IndexOnly,
		Profile:   model.NormalizeProfile(book.Profile),
		Tags:      model.NormalizeTags(book.Tags),
		TagSource: strings.TrimSpace(book.TagSource),
	}
	if e.Lib != nil {
		cur := e.Lib.Classification(book.BookID, book.Genre)
		if cur.WorkID != "" {
			c.WorkID = strings.TrimSpace(cur.WorkID)
		}
		if cur.IndexOnly {
			c.IndexOnly = true
		}
		if cur.Profile != "" {
			c.Profile = model.NormalizeProfile(cur.Profile)
		}
		if cur.TagSource != "" {
			c.TagSource = cur.TagSource
		}
		if len(cur.Tags) > 0 || cur.TagSource == model.TagSourceHuman {
			c.Tags = model.NormalizeTags(cur.Tags)
		}
	}
	return c
}

func (e *Engine) overlayBookClassification(doc *model.CanonicalDocument, book model.Book) {
	if doc == nil {
		return
	}
	c := e.effectiveBookClassification(book)
	doc.Book.IndexOnly = c.IndexOnly
	if c.WorkID != "" {
		doc.Book.WorkID = c.WorkID
	}
	if c.Profile != "" {
		doc.Book.Profile = c.Profile
	}
	doc.Book.TagSource = c.TagSource
	if len(c.Tags) > 0 || c.TagSource == model.TagSourceHuman {
		doc.Book.Tags = c.Tags
	}
}

func (b *build) bookClassifications(ctx context.Context) map[string]model.BookClassification {
	out := map[string]model.BookClassification{}
	if b.Meta == nil {
		return out
	}
	books, err := b.Meta.ListBooks(ctx)
	if err != nil {
		return out
	}
	for _, bk := range books {
		out[bk.BookID] = b.effectiveBookClassification(bk)
	}
	return out
}
