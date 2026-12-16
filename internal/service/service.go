package service

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/storage/bleve"
	"github.com/Lan-zk/ardea/internal/storage/hnsw"
	"github.com/Lan-zk/ardea/internal/storage/sqlite"
)

// Service coordinates library files, parsers, storage engines, and LLM providers.
type Service struct {
	Lib      *library.Library
	Meta     storage.MetaStore
	Lexical  storage.LexicalIndex
	Vector   storage.VectorIndex
	Parsers  *parser.Registry
	Provider llm.ModelProvider
	Cache    *llm.FileCache
	Budget   *llm.BudgetTracker
}

// Option customizes Service construction (primarily for testing or custom providers).
type Option func(*serviceOpts)

type serviceOpts struct {
	provider llm.ModelProvider
	budget   float64
}

// WithProvider injects a custom ModelProvider.
func WithProvider(p llm.ModelProvider) Option {
	return func(o *serviceOpts) { o.provider = p }
}

// WithBudget overrides the default USD budget limit.
func WithBudget(usd float64) Option {
	return func(o *serviceOpts) { o.budget = usd }
}

// Open initializes all storage engines and parser registries for an Ardea library.
func Open(libraryDir string, opts ...Option) (*Service, error) {
	lib, err := library.Open(libraryDir)
	if err != nil {
		return nil, err
	}

	cfgOpts := serviceOpts{budget: lib.Config.Build.DefaultBudget}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfgOpts)
		}
	}

	meta, err := sqlite.Open(lib.SQLitePath())
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	lex, err := bleve.Open(lib.BlevePath())
	if err != nil {
		_ = meta.Close()
		return nil, fmt.Errorf("open bleve: %w", err)
	}

	vec, err := hnsw.Open(lib.HNSWPath())
	if err != nil {
		_ = lex.Close()
		_ = meta.Close()
		return nil, fmt.Errorf("open hnsw: %w", err)
	}

	reg := parser.NewDefaultRegistry()
	for name, entry := range lib.Config.Plugins {
		reg.Register(parser.NewStdioPlugin(name, entry))
	}

	var terms []string
	for canonical, aliases := range lib.Aliases.Aliases {
		terms = append(terms, canonical)
		terms = append(terms, aliases...)
	}
	if len(terms) > 0 {
		lex.AddTerms(terms)
	}

	var cache *llm.FileCache
	if lib.Config.LLM.CacheEnabled {
		var cacheErr error
		cache, cacheErr = llm.NewFileCache(lib.LLMCacheDir())
		if cacheErr != nil {
			_ = vec.Close()
			_ = lex.Close()
			_ = meta.Close()
			return nil, fmt.Errorf("open llm cache: %w", cacheErr)
		}
	}
	budget := llm.NewBudgetTracker(cfgOpts.budget)

	provider := cfgOpts.provider
	if provider == nil {
		provider = buildProvider(lib, cache, budget)
	}

	return &Service{
		Lib:      lib,
		Meta:     meta,
		Lexical:  lex,
		Vector:   vec,
		Parsers:  reg,
		Provider: provider,
		Cache:    cache,
		Budget:   budget,
	}, nil
}

func buildProvider(lib *library.Library, cache *llm.FileCache, budget *llm.BudgetTracker) llm.ModelProvider {
	chat := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:     lib.Config.LLM.BaseURL,
		APIKey:      lib.Config.LLM.APIKey,
		ChatModel:   lib.Config.LLM.FastModel,
		Temperature: lib.Config.LLM.Temperature,
		Cache:       cache,
		Budget:      budget,
	})

	embProv := strings.ToLower(strings.TrimSpace(lib.Config.Embedding.Provider))
	if embProv == "local" || embProv == "none" {
		return &llm.CompositeProvider{
			Chat:      chat,
			Local:     llm.NewLocalEmbedder(lib.Config.Embedding.Dimension),
			UseLocal:  true,
			ChatModel: lib.Config.LLM.FastModel,
		}
	}

	embBase := lib.Config.Embedding.BaseURL
	if embBase == "" {
		embBase = lib.Config.LLM.BaseURL
	}
	embKey := lib.Config.Embedding.APIKey
	if embKey == "" {
		embKey = lib.Config.LLM.APIKey
	}
	embedder := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:        embBase,
		APIKey:         embKey,
		EmbeddingModel: lib.Config.Embedding.Model,
		EmbedBatchSize: lib.Config.Embedding.BatchSize,
		Cache:          cache,
		Budget:         budget,
	})
	return &llm.CompositeProvider{
		Chat:      chat,
		Embedder:  embedder,
		Local:     llm.NewLocalEmbedder(lib.Config.Embedding.Dimension),
		UseLocal:  false,
		ChatModel: lib.Config.LLM.FastModel,
	}
}

// ReloadConfig reloads ardea.toml from disk and hot-swaps the active ModelProvider and BudgetTracker.
func (s *Service) ReloadConfig() error {
	if err := s.Lib.Reload(); err != nil {
		return err
	}
	var cache *llm.FileCache
	if s.Lib.Config.LLM.CacheEnabled {
		c, err := llm.NewFileCache(s.Lib.LLMCacheDir())
		if err != nil {
			return err
		}
		cache = c
	}
	s.Cache = cache
	s.Budget = llm.NewBudgetTracker(s.Lib.Config.Build.DefaultBudget)
	s.Provider = buildProvider(s.Lib, s.Cache, s.Budget)
	return nil
}

// Close releases all underlying storage handles idempotently.
func (s *Service) Close() error {
	var errs []error
	if s.Vector != nil {
		if err := s.Vector.Close(); err != nil {
			errs = append(errs, err)
		}
		s.Vector = nil
	}
	if s.Lexical != nil {
		if err := s.Lexical.Close(); err != nil {
			errs = append(errs, err)
		}
		s.Lexical = nil
	}
	if s.Meta != nil {
		if err := s.Meta.Close(); err != nil {
			errs = append(errs, err)
		}
		s.Meta = nil
	}
	return errors.Join(errs...)
}

// AddOptions configures importing a book file.
type AddOptions struct {
	Parser     string
	Title      string
	Author     string
	Genre      string
	Reparse    bool
	ProgressFn func(percent int, msg string)
}

// AddResult summarizes the outcome of AddBook.
type AddResult struct {
	BookID          string   `json:"book_id"`
	RevisionID      string   `json:"revision_id"`
	Title           string   `json:"title"`
	Format          string   `json:"format"`
	Sections        int      `json:"sections"`
	Blocks          int      `json:"blocks"`
	Footnotes       int      `json:"footnotes"`
	CharCount       int      `json:"char_count"`
	ReboundAnchors  int      `json:"rebound_anchors,omitempty"`
	OrphanedAnchors int      `json:"orphaned_anchors,omitempty"`
	Skipped         bool     `json:"skipped"`
	Warnings        []string `json:"warnings,omitempty"`
}

// AddBook archives a source file in CAS, parses it into Canonical IR, and indexes it in SQLite + Bleve.
func (s *Service) AddBook(ctx context.Context, srcPath string, opts AddOptions) (*AddResult, error) {
	shaHex, archivedPath, bookID, err := library.ArchiveSource(s.Lib, srcPath)
	if err != nil {
		return nil, err
	}

	if existing, err := s.Meta.FindBookBySHA256(ctx, shaHex); err == nil && existing != nil && !opts.Reparse {
		secs, _ := s.Meta.ListSections(ctx, existing.BookID, existing.ActiveRevID)
		return &AddResult{
			BookID:     existing.BookID,
			RevisionID: existing.ActiveRevID,
			Title:      existing.Title,
			Format:     existing.Format,
			Sections:   len(secs),
			Skipped:    true,
		}, nil
	}

	title := opts.Title
	author := opts.Author
	genre := opts.Genre
	if ov, ok := s.Lib.Pins.BookMeta[bookID]; ok {
		if title == "" {
			title = ov.Title
		}
		if author == "" {
			author = ov.Author
		}
		if genre == "" {
			genre = ov.Genre
		}
	}

	parserName := opts.Parser
	if parserName == "" || parserName == "auto" {
		p, err := s.Parsers.Resolve(filepath.Ext(archivedPath), "auto")
		if err != nil {
			return nil, err
		}
		parserName = p.Name()
	}

	revID := library.NewRevisionID(parserName)
	parseOpts := parser.ParseOptions{
		BookID:          bookID,
		RevisionID:      revID,
		SourcePath:      archivedPath,
		OriginalName:    filepath.Base(srcPath),
		SHA256:          shaHex,
		ParserHint:      parserName,
		SectionMinRunes: s.Lib.Config.Build.SectionMinRune,
		SectionMaxRunes: s.Lib.Config.Build.SectionMaxRune,
		TitleOverride:   title,
		AuthorOverride:  author,
		GenreOverride:   genre,
		ProgressFn:      opts.ProgressFn,
	}

	doc, err := s.Parsers.Parse(ctx, parseOpts)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", srcPath, err)
	}

	now := time.Now().UTC()
	doc.SchemaVersion = "1.0"
	doc.Book.BookID = bookID
	doc.Book.SHA256 = shaHex
	doc.Book.SourcePath = archivedPath
	doc.Book.ActiveRevID = revID
	if doc.Book.CreatedAt.IsZero() {
		doc.Book.CreatedAt = now
	}
	doc.Book.UpdatedAt = now
	doc.Revision.BookID = bookID
	doc.Revision.RevisionID = revID
	doc.Revision.DocIRPath = s.Lib.DocIRPath(bookID, revID)
	doc.Revision.CreatedAt = now

	if err := writeJSONAtomic(doc.Revision.DocIRPath, doc); err != nil {
		return nil, fmt.Errorf("write doc-ir: %w", err)
	}

	if err := s.Meta.UpsertDocument(ctx, doc); err != nil {
		return nil, fmt.Errorf("upsert sqlite: %w", err)
	}

	var reboundAnchors, orphanedAnchors int
	if opts.Reparse {
		if oldAnchors, err := s.Meta.ListAnchorsByBook(ctx, doc.Book.BookID); err == nil && len(oldAnchors) > 0 {
			migrated, stats := anchor.MigrateAnchors(oldAnchors, doc)
			if err := s.Meta.SaveAnchors(ctx, migrated); err != nil {
				return nil, fmt.Errorf("save migrated anchors: %w", err)
			}
			reboundAnchors = stats.ReboundTier1 + stats.ReboundTier2 + stats.ReboundTier3
			orphanedAnchors = stats.Orphaned
		}
	}

	conceptMap := s.buildConceptMap(ctx)
	if err := s.Lexical.IndexDocument(ctx, doc, conceptMap); err != nil {
		return nil, fmt.Errorf("index bleve: %w", err)
	}

	return &AddResult{
		BookID:          doc.Book.BookID,
		RevisionID:      doc.Revision.RevisionID,
		Title:           doc.Book.Title,
		Format:          doc.Book.Format,
		Sections:        len(doc.Sections),
		Blocks:          len(doc.Blocks),
		Footnotes:       len(doc.Footnotes),
		CharCount:       doc.Revision.CharCount,
		ReboundAnchors:  reboundAnchors,
		OrphanedAnchors: orphanedAnchors,
		Warnings:        doc.Warnings,
	}, nil
}

// Search executes lexical, semantic, or RRF hybrid retrieval across the library.
func (s *Service) Search(ctx context.Context, q storage.SearchQuery) ([]storage.SearchHit, error) {
	if q.Mode == "" {
		q.Mode = storage.SearchMode(s.Lib.Config.Search.DefaultMode)
		if q.Mode == "" {
			q.Mode = storage.SearchHybrid
		}
	}
	if q.Limit <= 0 {
		q.Limit = 20
	}
	if q.MaxPerBook <= 0 {
		q.MaxPerBook = s.Lib.Config.Search.MaxPerBook
	}
	if q.RRFK <= 0 {
		q.RRFK = s.Lib.Config.Search.RRFK
	}

	switch q.Mode {
	case storage.SearchLexical:
		return s.Lexical.Search(ctx, q)
	case storage.SearchSemantic:
		return s.searchSemantic(ctx, q)
	case storage.SearchHybrid:
		topK := max(q.Limit*2, 20)
		lexQ := q
		lexQ.Limit = topK

		var (
			lexHits []storage.SearchHit
			semHits []storage.SearchHit
			lexErr  error
			semErr  error
			wg      sync.WaitGroup
		)
		wg.Add(1)
		go func() {
			defer wg.Done()
			lexHits, lexErr = s.Lexical.Search(ctx, lexQ)
		}()

		if s.Vector != nil && s.Vector.Len() > 0 && s.Provider != nil {
			wg.Add(1)
			go func() {
				defer wg.Done()
				semQ := q
				semQ.Limit = topK
				semHits, semErr = s.searchSemantic(ctx, semQ)
			}()
		}
		wg.Wait()

		if lexErr != nil && semErr != nil {
			return nil, errors.Join(lexErr, semErr)
		}
		if lexErr != nil {
			return semHits, nil
		}
		if len(semHits) == 0 {
			if len(lexHits) > q.Limit {
				return lexHits[:q.Limit], nil
			}
			return lexHits, nil
		}
		return storage.RRFMerge([][]storage.SearchHit{lexHits, semHits}, q.RRFK, q.Limit, q.MaxPerBook), nil
	default:
		return nil, fmt.Errorf("unsupported search mode %q", q.Mode)
	}
}

func (s *Service) searchSemantic(ctx context.Context, q storage.SearchQuery) ([]storage.SearchHit, error) {
	if s.Provider == nil {
		return nil, fmt.Errorf("no embedding provider configured")
	}
	if s.Vector == nil || s.Vector.Len() == 0 {
		return nil, nil
	}
	vecs, err := s.Provider.Embed(ctx, []string{q.Query})
	if err != nil {
		return nil, err
	}
	if len(vecs) == 0 {
		return nil, nil
	}
	hits, err := s.Vector.Search(vecs[0], q.Limit, q.BookIDs)
	if err != nil {
		return nil, err
	}
	for i := range hits {
		if hits[i].BookTitle == "" && hits[i].BookID != "" {
			if b, err := s.Meta.GetBook(ctx, hits[i].BookID); err == nil && b != nil {
				hits[i].BookTitle = b.Title
			}
		}
		if hits[i].Snippet == "" && hits[i].SectionID != "" {
			if sec, err := s.Meta.GetSection(ctx, hits[i].SectionID); err == nil && sec != nil {
				hits[i].SectionPath = sec.HeadingPath
				hits[i].PageLabel = sec.PageStart
				hits[i].Snippet = sec.Title
			}
		}
	}
	return hits, nil
}

// Read returns an AttributionWindow for an anchor_id (a_...), book_id:seq, or block_id.
func (s *Service) Read(ctx context.Context, ref string, window int) (*storage.AttributionWindow, error) {
	if window < 0 {
		window = s.Lib.Config.Search.DefaultWindow
	}
	var blockID string
	var anchor *model.Anchor

	switch {
	case strings.HasPrefix(ref, "a_"):
		a, err := s.Meta.GetAnchor(ctx, ref)
		if err != nil {
			return nil, fmt.Errorf("lookup anchor %s: %w", ref, err)
		}
		anchor = a
		blockID = a.BlockID
	case strings.Contains(ref, ":"):
		parts := strings.SplitN(ref, ":", 2)
		seq, err := strconv.Atoi(parts[1])
		if err != nil {
			return nil, fmt.Errorf("invalid book:seq reference %q: %w", ref, err)
		}
		blk, err := s.Meta.GetBlockByBookSeq(ctx, parts[0], seq)
		if err != nil {
			return nil, fmt.Errorf("lookup block %s: %w", ref, err)
		}
		blockID = blk.BlockID
	default:
		blockID = ref
	}

	win, err := s.Meta.GetAttributionWindow(ctx, blockID, window)
	if err != nil {
		return nil, err
	}
	if anchor != nil {
		win.Anchor = anchor
	}
	return win, nil
}

// ReindexResult summarizes a full .ardea/ rebuild.
type ReindexResult struct {
	BooksIndexed   int `json:"books_indexed"`
	AnchorsLoaded  int `json:"anchors_loaded"`
	SectionsLoaded int `json:"sections_loaded"`
}

// Reindex destroys .ardea/ and rebuilds SQLite, Bleve, and HNSW cleanly from truth/build files.
func (s *Service) Reindex(ctx context.Context) (*ReindexResult, error) {
	if err := s.Close(); err != nil {
		return nil, fmt.Errorf("close stores before reindex: %w", err)
	}

	ardeaDir := filepath.Join(s.Lib.Root, ".ardea")
	if err := os.RemoveAll(ardeaDir); err != nil {
		return nil, fmt.Errorf("remove .ardea: %w", err)
	}
	if err := os.MkdirAll(ardeaDir, 0o755); err != nil {
		return nil, fmt.Errorf("recreate .ardea: %w", err)
	}
	if err := s.Lib.Reload(); err != nil {
		return nil, err
	}

	meta, err := sqlite.Open(s.Lib.SQLitePath())
	if err != nil {
		return nil, err
	}
	lex, err := bleve.Open(s.Lib.BlevePath())
	if err != nil {
		_ = meta.Close()
		return nil, err
	}
	vec, err := hnsw.Open(s.Lib.HNSWPath())
	if err != nil {
		_ = lex.Close()
		_ = meta.Close()
		return nil, err
	}
	s.Meta = meta
	s.Lexical = lex
	s.Vector = vec

	var terms []string
	for canonical, aliases := range s.Lib.Aliases.Aliases {
		terms = append(terms, canonical)
		terms = append(terms, aliases...)
	}
	if len(terms) > 0 {
		s.Lexical.AddTerms(terms)
	}

	irFiles, err := filepath.Glob(filepath.Join(s.Lib.Root, "build", "doc-ir", "*.json"))
	if err != nil {
		return nil, err
	}
	sort.Strings(irFiles)

	latestByBook := make(map[string]*model.CanonicalDocument)
	for _, f := range irFiles {
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("read doc-ir %s: %w", f, err)
		}
		var doc model.CanonicalDocument
		if err := json.Unmarshal(data, &doc); err != nil {
			return nil, fmt.Errorf("decode doc-ir %s: %w", f, err)
		}
		prev, ok := latestByBook[doc.Book.BookID]
		if !ok || doc.Revision.CreatedAt.After(prev.Revision.CreatedAt) {
			copyDoc := doc
			latestByBook[doc.Book.BookID] = &copyDoc
		}
	}

	var res ReindexResult
	conceptMap := s.buildConceptMap(ctx)
	for _, doc := range latestByBook {
		if err := s.Meta.UpsertDocument(ctx, doc); err != nil {
			return nil, fmt.Errorf("reindex sqlite %s: %w", doc.Book.BookID, err)
		}
		if err := s.Lexical.IndexDocument(ctx, doc, conceptMap); err != nil {
			return nil, fmt.Errorf("reindex bleve %s: %w", doc.Book.BookID, err)
		}
		res.BooksIndexed++
		res.SectionsLoaded += len(doc.Sections)

		anchorsLoaded, err := s.reloadCardAnchors(ctx, doc)
		if err != nil {
			return nil, err
		}
		res.AnchorsLoaded += anchorsLoaded
	}

	return &res, nil
}

func (s *Service) reloadCardAnchors(ctx context.Context, doc *model.CanonicalDocument) (int, error) {
	cardsPath := s.Lib.CardsPath(doc.Book.BookID)
	f, err := os.Open(cardsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	defer f.Close()

	secMap := make(map[string]model.Section, len(doc.Sections))
	for _, sec := range doc.Sections {
		secMap[sec.SectionID] = sec
	}
	blkBySec := make(map[string][]model.Block)
	for _, blk := range doc.Blocks {
		blkBySec[blk.SectionID] = append(blkBySec[blk.SectionID], blk)
	}

	var anchors []model.Anchor
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var card model.SectionCard
		if err := json.Unmarshal([]byte(line), &card); err != nil {
			continue
		}
		sec, ok := secMap[card.SectionID]
		if !ok {
			continue
		}
		blocks := blkBySec[card.SectionID]
		for _, cl := range card.Claims {
			if cl.AnchorID == "" || cl.EvidenceQuote == "" {
				continue
			}
			for _, blk := range blocks {
				if strings.Contains(blk.RawText, cl.EvidenceQuote) || strings.Contains(blk.NormText, cl.EvidenceQuote) {
					anchors = append(anchors, model.Anchor{
						AnchorID:    cl.AnchorID,
						BookID:      doc.Book.BookID,
						RevisionID:  doc.Revision.RevisionID,
						SectionID:   sec.SectionID,
						BlockID:     blk.BlockID,
						SectionPath: sec.HeadingPath,
						PageLabel:   blk.PageLabel,
						Exact:       cl.EvidenceQuote,
						Status:      model.AnchorActive,
						CreatedAt:   card.CreatedAt,
					})
					break
				}
			}
		}
	}
	if len(anchors) > 0 {
		if err := s.Meta.SaveAnchors(ctx, anchors); err != nil {
			return 0, err
		}
	}
	return len(anchors), sc.Err()
}

func (s *Service) buildConceptMap(ctx context.Context) map[string][]string {
	out := make(map[string][]string)
	for canonical, aliases := range s.Lib.Aliases.Aliases {
		id := "c_" + strings.ToLower(strings.ReplaceAll(canonical, " ", "_"))
		out[id] = append([]string{canonical}, aliases...)
	}
	if concepts, err := s.Meta.ListConcepts(ctx); err == nil {
		for _, c := range concepts {
			terms := append([]string{c.Canonical}, c.Aliases...)
			out[c.ConceptID] = terms
		}
	}
	return out
}

func writeJSONAtomic(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
