package service

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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
	"github.com/Lan-zk/ardea/internal/wiki"
	"github.com/Lan-zk/ardea/internal/workspace"
)

// Service coordinates library files, parsers, storage engines, and LLM providers.
type Service struct {
	closeMu         sync.Mutex
	inFlightMu      sync.Mutex
	inFlight        map[string]importTask
	skipBleve       bool
	Lib             *library.Library
	Meta            storage.MetaStore
	Lexical         storage.LexicalIndex
	Vector          storage.VectorIndex
	Parsers         *parser.Registry
	Provider        llm.ModelProvider
	Cache           *llm.FileCache
	Budget          *llm.BudgetTracker
	skipAllIndexes  bool
	customProvider  bool
	parserConfig    parserConfig
	pluginConfigErr error
}

// Option customizes Service construction (primarily for testing or custom providers).
type Option func(*serviceOpts)

type serviceOpts struct {
	parserConfig
	provider       llm.ModelProvider
	budget         float64
	skipBleve      bool
	skipAllIndexes bool
}

type parserConfig struct {
	path     string
	injected *parser.Registry
}

func WithPluginsConfig(path string) Option {
	return func(o *serviceOpts) { o.path = path }
}

func WithParserRegistry(reg *parser.Registry) Option {
	return func(o *serviceOpts) { o.injected = reg }
}

func (c parserConfig) load() (*parser.Registry, error) {
	if c.injected != nil {
		return c.injected, nil
	}
	cfg, err := c.machine()
	if err != nil {
		return nil, err
	}
	reg := parser.NewDefaultRegistry()
	for _, name := range slices.Sorted(maps.Keys(cfg.Parsers)) {
		plugin, err := c.runtimePlugin(name, cfg.Parsers[name])
		if err != nil {
			return nil, err
		}
		if err := reg.Register(plugin); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

func (c parserConfig) machine() (library.MachinePluginsConfig, error) {
	if c.path == "" {
		path, err := library.DefaultPluginsConfigPath()
		if err != nil {
			return library.MachinePluginsConfig{}, err
		}
		c.path = path
	}
	return library.LoadMachinePlugins(c.path)
}

func (s *Service) LegacyPluginWarnings() []string {
	var warnings []string
	if s.pluginConfigErr != nil {
		warnings = append(warnings, fmt.Sprintf("无法加载 plugins.toml，已停用外部解析器：%v", s.pluginConfigErr))
	}
	for name := range s.Lib.Config.Plugins {
		warnings = append(warnings, fmt.Sprintf("已停用 ardea.toml 中的 [plugins.%s]，请核实后迁移到本机 ~/.config/ardea/plugins.toml", name))
	}
	sort.Strings(warnings)
	return warnings
}

// WithProvider injects a custom ModelProvider.
func WithProvider(p llm.ModelProvider) Option {
	return func(o *serviceOpts) { o.provider = p }
}

// WithBudget overrides the default USD budget limit.
func WithBudget(usd float64) Option {
	return func(o *serviceOpts) { o.budget = usd }
}

// WithSkipBleve skips opening the Bleve index so read-only/non-lexical commands
// do not block on another process holding the index lock.
func WithSkipBleve() Option {
	return func(o *serviceOpts) { o.skipBleve = true }
}

// WithSkipAllIndexes skips opening SQLite, Bleve, and HNSW (used by reindex recovery).
func WithSkipAllIndexes() Option {
	return func(o *serviceOpts) { o.skipAllIndexes = true }
}

var (
	errLexicalUnavailable = errors.New("lexical search unavailable: bleve index is not open (service opened with WithSkipBleve)")
	errBleveRequired      = errors.New("bleve index is required for this operation (service opened with WithSkipBleve)")
)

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

	if _, err := workspace.MigrateLegacyWorkspace(lib.Root); err != nil {
		return nil, err
	}
	if len(lib.Pins.BookMeta) > 0 || len(lib.WikiRules.PinnedPages) > 0 {
		if unlock, lockErr := library.AcquireLock(context.Background(), lib.Root); lockErr == nil {
			migrated, migErr := library.MigrateCuration(lib.Root)
			unlock()
			if migErr != nil {
				return nil, fmt.Errorf("migrate curation: %w", migErr)
			}
			if migrated {
				if relErr := lib.Reload(); relErr != nil {
					return nil, fmt.Errorf("reload migrated curation: %w", relErr)
				}
			}
		} else {
			return nil, fmt.Errorf("lock for curation migration: %w", lockErr)
		}
	}
	reg, pluginErr := cfgOpts.parserConfig.load()
	if pluginErr != nil {
		reg = parser.NewDefaultRegistry()
	}

	var meta storage.MetaStore
	var lex storage.LexicalIndex
	var vec storage.VectorIndex
	if !cfgOpts.skipAllIndexes {
		if err := recoverInterruptedSwap(lib.Root); err != nil {
			return nil, fmt.Errorf("recover interrupted reindex: %w", err)
		}
		var err error
		meta, err = sqlite.Open(lib.SQLitePath())
		if err != nil {
			return nil, fmt.Errorf("open sqlite: %w", err)
		}

		if !cfgOpts.skipBleve {
			bleveIdx, bleveErr := bleve.Open(lib.BlevePath())
			if bleveErr != nil {
				_ = meta.Close()
				return nil, fmt.Errorf("open bleve: %w", bleveErr)
			}
			lex = bleveIdx
		}

		vec, err = hnsw.Open(lib.HNSWPath())
		if err != nil {
			if lex != nil {
				_ = lex.Close()
			}
			_ = meta.Close()
			return nil, fmt.Errorf("open hnsw: %w", err)
		}
	}

	var terms []string
	for canonical, aliases := range lib.Aliases.Aliases {
		terms = append(terms, canonical)
		terms = append(terms, aliases...)
	}
	if lex != nil && len(terms) > 0 {
		lex.AddTerms(terms)
	}
	syncBleveDisambiguation(lib, lex)

	var cache *llm.FileCache
	if lib.Config.LLM.CacheEnabled {
		var cacheErr error
		cache, cacheErr = llm.NewFileCache(lib.LLMCacheDir())
		if cacheErr != nil {
			if vec != nil {
				_ = vec.Close()
			}
			if lex != nil {
				_ = lex.Close()
			}
			if meta != nil {
				_ = meta.Close()
			}
			return nil, fmt.Errorf("open llm cache: %w", cacheErr)
		}
	}
	budget := llm.NewBudgetTracker(cfgOpts.budget)

	provider := cfgOpts.provider
	customProvider := provider != nil
	if provider == nil {
		provider = buildProvider(lib, cache, budget)
	}

	svc := &Service{
		skipBleve:       cfgOpts.skipBleve,
		Lib:             lib,
		Meta:            meta,
		Lexical:         lex,
		Vector:          vec,
		Parsers:         reg,
		parserConfig:    cfgOpts.parserConfig,
		pluginConfigErr: pluginErr,
		Provider:        provider,
		Cache:           cache,
		Budget:          budget,
		skipAllIndexes:  cfgOpts.skipAllIndexes,
		customProvider:  customProvider,
	}
	ctx := context.Background()
	if pluginErr == nil && cfgOpts.injected == nil {
		if mgr := svc.PluginManager(); mgr != nil {
			if _, err := os.Stat(mgr.ConfigPath); err == nil {
				_ = mgr.CleanupTrash(ctx)
			}
		}
	}
	unlock, err := library.AcquireLock(ctx, lib.Root)
	if err == nil {
		defer unlock()
		err = svc.recoverPendingTransactions(ctx)
	}
	if err != nil {
		svc.Close()
		return nil, err
	}
	return svc, nil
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
	embKey := lib.Config.Embedding.APIKey
	sameProvider := embProv == "" || strings.EqualFold(embProv, strings.TrimSpace(lib.Config.LLM.Provider))
	if embBase == "" {
		embBase = lib.Config.LLM.BaseURL
		if embKey == "" && lib.Config.Embedding.APIKeyEnv == "" && sameProvider {
			embKey = lib.Config.LLM.APIKey
		}
	} else if embKey == "" && lib.Config.Embedding.APIKeyEnv == "" && sameProvider && strings.TrimRight(embBase, "/") == strings.TrimRight(lib.Config.LLM.BaseURL, "/") {
		embKey = lib.Config.LLM.APIKey
	}
	embedder := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:          embBase,
		FallbackBaseURLs: lib.Config.Embedding.FallbackBaseURLs,
		APIKey:           embKey,
		EmbeddingModel:   lib.Config.Embedding.Model,
		EmbedBatchSize:   lib.Config.Embedding.BatchSize,
		MaxInputRunes:    lib.Config.Embedding.MaxInputRunes,
		Cache:            cache,
		Budget:           budget,
	})
	return &llm.CompositeProvider{
		Chat:      chat,
		Embedder:  embedder,
		Local:     llm.NewLocalEmbedder(lib.Config.Embedding.Dimension),
		UseLocal:  false,
		ChatModel: lib.Config.LLM.FastModel,
	}
}

// ReloadConfig refreshes both machine parsers and library settings.
func (s *Service) ReloadConfig() error {
	reg, err := s.parserConfig.load()
	s.pluginConfigErr = err
	if err != nil {
		s.Parsers = parser.NewDefaultRegistry()
		return err
	}
	if err := s.ReloadLibraryConfig(); err != nil {
		return err
	}
	s.Parsers = reg
	return nil
}

// ReloadLibraryConfig applies library edits without accessing machine permissions.
func (s *Service) ReloadLibraryConfig() error {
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
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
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
	FromAPI    bool `json:"-"`
	Parser     string
	Title      string
	Author     string
	Genre      string
	Reparse    bool
	ProgressFn func(percent int, msg string)
}

// AddResult summarizes the outcome of AddBook.
type AddResult struct {
	BookID             string   `json:"book_id"`
	RevisionID         string   `json:"revision_id"`
	Title              string   `json:"title"`
	Format             string   `json:"format"`
	Sections           int      `json:"sections"`
	Blocks             int      `json:"blocks"`
	Footnotes          int      `json:"footnotes"`
	CharCount          int      `json:"char_count"`
	ReboundAnchors     int      `json:"rebound_anchors,omitempty"`
	NeedsReviewAnchors int      `json:"needs_review_anchors,omitempty"`
	OrphanedAnchors    int      `json:"orphaned_anchors,omitempty"`
	Skipped            bool     `json:"skipped"`
	Warnings           []string `json:"warnings,omitempty"`
}

// AddBook snapshots input, parses outside the writer lock, then commits against the observed generation.
func (s *Service) AddBook(ctx context.Context, srcPath string, opts AddOptions) (*AddResult, error) {
	if s.skipBleve || s.skipAllIndexes {
		return nil, errBleveRequired
	}
	job, err := os.MkdirTemp("", "ardea-import-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(job)
	shaHex, privatePath, bookID, err := library.PreparePrivateSource(srcPath, job)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	task := importTask{ID: job, Cancel: cancel, SHA256: shaHex}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	expectedGen, skip, err := s.beginImport(ctx, bookID, task, opts.Reparse)
	if err != nil || skip != nil {
		unlock()
		return skip, err
	}
	defer s.finishImport(bookID, task)
	reg := s.Parsers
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

	build := s.Lib.Config.Build
	policy := s.Lib.Config.Parsers
	if _, err = s.refreshCurationBooksLocked(); err != nil {
		unlock()
		return nil, err
	}
	classification, err := s.effectiveClassification(ctx, bookID, genre)
	unlock()
	if err != nil {
		return nil, err
	}

	ext := filepath.Ext(privatePath)
	sel := selectParser(opts, classification, policy, ext, bookID)
	p, warning, err := s.resolveParser(ctx, reg, ext, sel)
	if err != nil {
		return nil, err
	}
	parserName := p.Name()
	revID := library.NewRevisionID(parserName)
	parseOpts := parser.ParseOptions{
		BookID:          bookID,
		RevisionID:      revID,
		SourcePath:      privatePath,
		OriginalName:    filepath.Base(srcPath),
		SHA256:          shaHex,
		ParserHint:      parserName,
		SectionMinRunes: build.SectionMinRune,
		SectionMaxRunes: build.SectionMaxRune,
		TitleOverride:   title,
		AuthorOverride:  author,
		GenreOverride:   genre,
		ProgressFn:      opts.ProgressFn,
	}

	doc, err := p.Parse(ctx, parseOpts)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", srcPath, err)
	}
	doc, err = s.maybeOCR(ctx, reg, policy, parseOpts, doc)
	if err != nil {
		return nil, err
	}
	if warning != "" {
		doc.Warnings = append(doc.Warnings, warning)
	}
	revID = doc.Revision.RevisionID

	now := time.Now().UTC()
	doc.SchemaVersion = "1.0"
	doc.Book.BookID = bookID
	doc.Book.SHA256 = shaHex
	doc.Book.ActiveRevID = revID
	if doc.Book.CreatedAt.IsZero() {
		doc.Book.CreatedAt = now
	}
	doc.Book.UpdatedAt = now
	doc.Revision.BookID = bookID
	doc.Revision.RevisionID = revID
	doc.Revision.CreatedAt = now

	unlock, err = library.AcquireLockWait(ctx, s.Lib.Root, 0)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	cb, err := library.LoadCurationBooks(filepath.Join(s.Lib.Root, "curation"))
	if err != nil {
		return nil, err
	}
	s.Lib.Books = cb
	s.applyClassificationToBook(&doc.Book)
	if kept, guardErr := s.guardExistingRevisionUpgrade(ctx, bookID, expectedGen, doc); guardErr != nil {
		return nil, guardErr
	} else if kept != nil {
		return kept, nil
	}
	stats, err := s.commitImport(ctx, doc, privatePath, expectedGen)
	if err != nil {
		return nil, err
	}
	if doc.Book.TagSource != model.TagSourceHuman {
		if err := s.applyAISuggestedTagsLocked(ctx, bookID, nil, library.SuggestBookProfile(doc)); err != nil {
			return nil, fmt.Errorf("classify imported book: %w", err)
		}
	}
	return &AddResult{
		BookID:             doc.Book.BookID,
		RevisionID:         doc.Revision.RevisionID,
		Title:              doc.Book.Title,
		Format:             doc.Book.Format,
		Sections:           len(doc.Sections),
		Blocks:             len(doc.Blocks),
		Footnotes:          len(doc.Footnotes),
		CharCount:          doc.Revision.CharCount,
		ReboundAnchors:     stats.ReboundTier1,
		NeedsReviewAnchors: stats.NeedsReview,
		OrphanedAnchors:    stats.Orphaned,
		Warnings:           doc.Warnings,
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
	scope := model.NormalizeScope(q.Scope)
	if !scope.IsEmpty() {
		ids, err := s.ResolveScope(ctx, scope)
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return nil, nil
		}
		if len(q.BookIDs) > 0 {
			allowed := make(map[string]bool, len(ids))
			for _, id := range ids {
				allowed[id] = true
			}
			var merged []string
			for _, id := range q.BookIDs {
				if allowed[id] {
					merged = append(merged, id)
				}
			}
			q.BookIDs = merged
			if len(q.BookIDs) == 0 {
				return nil, nil
			}
		} else {
			q.BookIDs = ids
		}
		q.Scope = model.Scope{}
	}
	if len(q.Genres) > 0 && s.Meta != nil {
		books, err := s.Meta.ListBooks(ctx)
		if err != nil {
			return nil, err
		}
		allowedGenres := make(map[string]bool, len(q.Genres))
		for _, g := range q.Genres {
			if g = strings.ToLower(strings.TrimSpace(g)); g != "" {
				allowedGenres[g] = true
			}
		}
		var allowedExisting map[string]bool
		if len(q.BookIDs) > 0 {
			allowedExisting = make(map[string]bool, len(q.BookIDs))
			for _, id := range q.BookIDs {
				allowedExisting[id] = true
			}
		}
		var filtered []string
		for _, b := range books {
			if !allowedGenres[strings.ToLower(strings.TrimSpace(b.Genre))] {
				continue
			}
			if allowedExisting != nil && !allowedExisting[b.BookID] {
				continue
			}
			filtered = append(filtered, b.BookID)
		}
		if len(filtered) == 0 {
			return nil, nil
		}
		q.BookIDs = filtered
	}

	lexQuery := q
	if s.Lib != nil && strings.TrimSpace(q.Query) != "" {
		if rels := s.Lib.GetTaxonomy().Relations; len(rels) > 0 {
			if extra := model.ExpandNarrowerTerms(rels, q.Query, 8); len(extra) > 0 {
				lexQuery.Query = q.Query + " " + strings.Join(extra, " ")
			}
		}
	}

	switch q.Mode {
	case storage.SearchLexical:
		if s.Lexical == nil {
			return nil, errLexicalUnavailable
		}
		return s.Lexical.Search(ctx, lexQuery)
	case storage.SearchSemantic:
		return s.searchSemantic(ctx, q)
	case storage.SearchHybrid:
		if s.Lexical == nil {
			return nil, errLexicalUnavailable
		}
		topK := max(q.Limit*2, 20)
		lexQ := lexQuery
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
		if semErr != nil {
			return nil, semErr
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
		semWeight := s.Lib.Config.Search.SemanticWeight
		if semWeight <= 0 {
			semWeight = 1.0
		}
		return storage.RRFMergeWeighted([][]storage.SearchHit{lexHits, semHits}, []float64{1.0, semWeight}, q.RRFK, q.Limit, q.MaxPerBook), nil
	default:
		return nil, fmt.Errorf("unsupported search mode %q", q.Mode)
	}
}

func (s *Service) ExpectedVectorSpace() storage.VectorSpaceMeta {
	if s.Provider == nil {
		return storage.VectorSpaceMeta{}
	}
	if id, ok := s.Provider.(interface {
		EmbedIdentity() (string, string, string)
	}); ok {
		prov, baseURL, mdl := id.EmbedIdentity()
		return storage.VectorSpaceMeta{
			Provider:     prov,
			BaseURL:      baseURL,
			Model:        mdl,
			InputVersion: model.EmbedInputVersion,
		}
	}
	return storage.VectorSpaceMeta{}
}

func (s *Service) resolveExpectedVectorSpace(ctx context.Context) (storage.VectorSpaceMeta, error) {
	if s.Provider == nil {
		return storage.VectorSpaceMeta{}, nil
	}
	if rid, ok := s.Provider.(interface {
		ResolveEmbedIdentity(context.Context) (string, string, string, error)
	}); ok {
		prov, baseURL, mdl, err := rid.ResolveEmbedIdentity(ctx)
		if err != nil {
			return storage.VectorSpaceMeta{}, err
		}
		return storage.VectorSpaceMeta{
			Provider:     prov,
			BaseURL:      baseURL,
			Model:        mdl,
			InputVersion: model.EmbedInputVersion,
		}, nil
	}
	return s.ExpectedVectorSpace(), nil
}

func (s *Service) VerifyVectorSpace() error {
	return storage.VerifyVectorSpace(s.Vector, s.ExpectedVectorSpace())
}

// RemoveBookResult summarizes artifacts removed or preserved by RemoveBook.
type RemoveBookResult struct {
	BookID            string `json:"book_id"`
	Title             string `json:"title"`
	WikiPageArchived  bool   `json:"wiki_page_archived,omitempty"`
	WikiPagePreserved bool   `json:"wiki_page_preserved,omitempty"`
}

type bookTombstone struct {
	TargetGen  uint64    `json:"target_gen,omitempty"`
	BookID     string    `json:"book_id"`
	Title      string    `json:"title"`
	SHA256     string    `json:"sha256,omitempty"`
	SourcePath string    `json:"source_path,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

func tombstonePath(lib *library.Library, bookID string) string {
	return filepath.Join(lib.Root, "build", "tombstones", bookID+".json")
}

func loadTombstones(lib *library.Library) (map[string]bookTombstone, error) {
	dir := filepath.Join(lib.Root, "build", "tombstones")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]bookTombstone{}, nil
		}
		return nil, fmt.Errorf("read tombstones dir: %w", err)
	}
	out := make(map[string]bookTombstone, len(entries))
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		p := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read tombstone %s: %w", p, err)
		}
		var tb bookTombstone
		if err := json.Unmarshal(data, &tb); err != nil {
			return nil, fmt.Errorf("decode tombstone %s: %w", p, err)
		}
		if !safeName(tb.BookID) || e.Name() != tb.BookID+".json" {
			return nil, fmt.Errorf("invalid tombstone %s: invalid book_id", p)
		}
		out[tb.BookID] = tb
	}
	return out, nil
}

func recoverInterruptedSwap(root string) error {
	oldDir := filepath.Join(root, ".ardea.old")
	_, oldErr := os.Stat(oldDir)
	stagingMatches, globErr := filepath.Glob(filepath.Join(root, ".ardea.staging-*"))
	if globErr != nil {
		return globErr
	}
	if os.IsNotExist(oldErr) && len(stagingMatches) == 0 {
		return nil
	}
	if oldErr != nil && !os.IsNotExist(oldErr) {
		return oldErr
	}
	unlock, err := library.AcquireLock(context.Background(), root)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := workspace.MigrateLegacyWorkspace(root); err != nil {
		return err
	}

	ardeaDir := filepath.Join(root, ".ardea")
	if _, err := os.Stat(oldDir); err == nil {
		sqlitePath := filepath.Join(ardeaDir, "meta.sqlite")
		if _, sErr := os.Stat(sqlitePath); os.IsNotExist(sErr) {
			_ = os.RemoveAll(ardeaDir)
			if rErr := os.Rename(oldDir, ardeaDir); rErr != nil {
				return fmt.Errorf("restore .ardea.old: %w", rErr)
			}
		} else if sErr == nil {
			_ = os.RemoveAll(oldDir)
		} else {
			return sErr
		}
	}
	for _, st := range stagingMatches {
		_ = os.RemoveAll(st)
	}
	return nil
}

// RemoveBook persists deletion before cleaning indexes and library files.
func (s *Service) RemoveBook(ctx context.Context, bookID string) (*RemoveBookResult, error) {
	bookID = strings.TrimSpace(bookID)
	if !safeName(bookID) {
		return nil, errors.New("valid book_id is required")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()

	if err = s.recoverPendingTransactions(ctx); err != nil {
		return nil, err
	}
	state, err := loadRevisions(s.Lib)
	if err != nil {
		return nil, err
	}
	rec, known := state.Books[bookID]
	s.inFlightMu.Lock()
	task, running := s.inFlight[bookID]
	s.inFlightMu.Unlock()
	book, err := s.Meta.GetBook(ctx, bookID)
	if err != nil && (!errors.Is(err, sql.ErrNoRows) || (!known && !running)) {
		return nil, err
	}
	if rec.Deleted && !running {
		return &RemoveBookResult{BookID: bookID}, nil
	}
	tb := bookTombstone{BookID: bookID, SHA256: rec.SHA256, CreatedAt: time.Now().UTC(), TargetGen: rec.Generation + 1}
	if book != nil {
		tb.Title = book.Title
		tb.SourcePath = book.SourcePath
		tb.SHA256 = book.SHA256
	} else if running {
		tb.SHA256 = task.SHA256
	}
	if err = writeJSONAtomic(tombstonePath(s.Lib, bookID), tb); err != nil {
		return nil, err
	}
	return s.finishDeletion(ctx, tb)
}

func (s *Service) finishDeletion(ctx context.Context, tb bookTombstone) (*RemoveBookResult, error) {
	bookID := tb.BookID
	tbFile := tombstonePath(s.Lib, bookID)
	state, err := loadRevisions(s.Lib)
	if err != nil {
		return nil, err
	}
	rec := state.Books[bookID]
	if tb.TargetGen != 0 && tb.TargetGen < rec.Generation {
		return nil, fmt.Errorf("stale deletion intent for %s", bookID)
	}
	if rec.ActiveRev != "" && tb.SourcePath == "" {
		doc, e := readDocument(s.Lib.DocIRPath(bookID, rec.ActiveRev))
		if e == nil {
			tb.SourcePath = doc.Book.SourcePath
			tb.SHA256 = doc.Book.SHA256
			if err = writeJSONAtomic(tbFile, tb); err != nil {
				return nil, err
			}
		} else if !os.IsNotExist(e) {
			return nil, e
		}
	}
	s.inFlightMu.Lock()
	task, running := s.inFlight[bookID]
	if running {
		task.Cancel()
		delete(s.inFlight, bookID)
	}
	s.inFlightMu.Unlock()
	if !rec.Deleted || tb.TargetGen > rec.Generation {
		if rec.SHA256 == "" {
			rec.SHA256 = tb.SHA256
		}
		rec.Generation++
		rec.Deleted = true
		rec.ActiveRev = ""
		state.Books[bookID] = rec
		if err = writeJSONAtomic(revisionsPath(s.Lib), state); err != nil {
			return nil, err
		}
	}
	res := &RemoveBookResult{BookID: bookID, Title: tb.Title}
	if err := s.Meta.DeleteBook(ctx, bookID); err != nil {
		return nil, fmt.Errorf("delete book metadata: %w", err)
	}
	if s.Lexical != nil {
		if err := s.Lexical.DeleteBook(ctx, bookID); err != nil {
			return nil, fmt.Errorf("delete book from bleve: %w", err)
		}
	}
	if s.Vector != nil {
		if err := s.Vector.DeleteByBook(bookID); err != nil {
			return nil, fmt.Errorf("delete book vectors: %w", err)
		}
		if err := s.Vector.Save(); err != nil {
			return nil, fmt.Errorf("save vectors: %w", err)
		}
	}
	for _, path := range []string{
		s.Lib.CardsPath(bookID),
		filepath.Join(s.Lib.Root, "build", "anchors", bookID+".jsonl"),
	} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("remove %s: %w", path, err)
		}
	}
	matches, err := filepath.Glob(filepath.Join(s.Lib.Root, "build", "doc-ir", bookID+"@*.json"))
	if err != nil {
		return nil, fmt.Errorf("glob doc-ir: %w", err)
	}
	for _, m := range matches {
		if err := os.Remove(m); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("remove doc-ir %s: %w", m, err)
		}
	}
	if tb.SourcePath != "" {
		if rec.SHA256 != "" {
			tb.SHA256 = rec.SHA256
		}
		sharedCAS := false
		for _, other := range state.Books {
			if other.ActiveRev != "" && (other.SHA256 == "" || other.SHA256 == tb.SHA256) {
				sharedCAS = true
				break
			}
		}
		if !sharedCAS {
			casPath := tb.SourcePath
			if !filepath.IsAbs(casPath) {
				casPath = filepath.Join(s.Lib.Root, casPath)
			}
			sourcesRoot := filepath.Clean(filepath.Join(s.Lib.Root, "sources")) + string(filepath.Separator)
			if strings.HasPrefix(filepath.Clean(casPath), sourcesRoot) {
				if err := os.Chmod(casPath, 0o644); err != nil && !os.IsNotExist(err) {
					return nil, fmt.Errorf("chmod CAS %s: %w", casPath, err)
				}
				if err := os.Remove(casPath); err != nil && !os.IsNotExist(err) {
					return nil, fmt.Errorf("remove CAS %s: %w", casPath, err)
				}
			}
		}
	}
	archiveSourceWiki := func(rel string, slug string) error {
		srcWikiPath := filepath.Join(s.Lib.WikiDir(), rel)
		data, err := os.ReadFile(srcWikiPath)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		page, parseErr := wiki.ParsePage(rel, string(data))
		if parseErr == nil && wiki.HasHumanEdits(page) {
			res.WikiPagePreserved = true
			return nil
		}
		archiveDst := filepath.Join(s.Lib.WikiDir(), ".archive", rel)
		if err := os.MkdirAll(filepath.Dir(archiveDst), 0o755); err != nil {
			return err
		}
		if err := os.Rename(srcWikiPath, archiveDst); err != nil {
			return err
		}
		res.WikiPageArchived = true
		return s.Meta.ReplaceWikiLinks(ctx, slug, nil, nil)
	}
	if err := archiveSourceWiki(filepath.Join("sources", bookID+".md"), bookID); err != nil {
		return nil, fmt.Errorf("archive source wiki: %w", err)
	}
	if subMatches, err := filepath.Glob(filepath.Join(s.Lib.WikiDir(), "sources", bookID+"_d*.md")); err == nil {
		for _, sp := range subMatches {
			base := filepath.Base(sp)
			slug := strings.TrimSuffix(base, ".md")
			if err := archiveSourceWiki(filepath.Join("sources", base), slug); err != nil {
				return nil, fmt.Errorf("archive source subpage %s: %w", base, err)
			}
		}
	}
	if err := s.pruneMapAfterBookRemoval(ctx); err != nil {
		return nil, fmt.Errorf("prune map after book removal: %w", err)
	}
	if err := os.Remove(tbFile); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("remove tombstone: %w", err)
	}
	return res, nil
}

func (s *Service) pruneMapAfterBookRemoval(ctx context.Context) error {
	mapPath := filepath.Join(s.Lib.Root, "build", "map.json")
	data, err := os.ReadFile(mapPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	remainingBooks, err := s.Meta.ListBooks(ctx)
	if err != nil {
		return err
	}
	if len(remainingBooks) == 0 {
		if rmErr := os.Remove(mapPath); rmErr != nil && !os.IsNotExist(rmErr) {
			return rmErr
		}
		if err := s.Meta.ReplaceConcepts(ctx, nil); err != nil {
			return err
		}
		if aliasReset, ok := s.Lexical.(interface{ ReplaceConceptAliases(map[string][]string) }); ok {
			aliasReset.ReplaceConceptAliases(s.buildConceptMap(ctx))
		}
		return nil
	}
	var tree model.MapTree
	if err := json.Unmarshal(data, &tree); err != nil {
		return fmt.Errorf("decode map.json: %w", err)
	}
	liveCards := map[string]bool{}
	var allLiveCards []model.SectionCard
	for _, bk := range remainingBooks {
		cards, cErr := readCardsFile(s.Lib.CardsPath(bk.BookID))
		if cErr != nil && !os.IsNotExist(cErr) {
			return cErr
		}
		for _, c := range cards {
			if c.BookID == "" {
				c.BookID = bk.BookID
			}
			liveCards[c.CardID] = true
			allLiveCards = append(allLiveCards, c)
		}
	}
	liveConceptIDs := map[string]bool{}
	if len(tree.CardConcepts) > 0 {
		for cardID, cids := range tree.CardConcepts {
			if !liveCards[cardID] {
				delete(tree.CardConcepts, cardID)
				continue
			}
			for _, cid := range cids {
				liveConceptIDs[cid] = true
			}
		}
	} else {
		// Legacy map.json fallback: scan remaining cards for concept mentions or claims.
		for _, c := range tree.Concepts {
			var terms []string
			for _, t := range append([]string{c.Canonical}, c.Aliases...) {
				if t = strings.ToLower(strings.TrimSpace(t)); t != "" {
					terms = append(terms, t)
				}
			}
			for _, card := range allLiveCards {
				matched := false
				for _, m := range card.Mentions {
					surf := strings.ToLower(strings.TrimSpace(m.Surface))
					for _, t := range terms {
						if surf == t {
							matched = true
							break
						}
					}
					if matched {
						break
					}
				}
				if !matched {
					hay := strings.ToLower(card.Summary)
					for _, cl := range card.Claims {
						hay += " " + strings.ToLower(cl.Proposition+" "+cl.EvidenceQuote)
					}
					for _, t := range terms {
						if len([]rune(t)) >= 2 && strings.Contains(hay, t) {
							matched = true
							break
						}
					}
				}
				if matched {
					liveConceptIDs[c.ConceptID] = true
					break
				}
			}
		}
	}
	keptConcepts := make([]model.Concept, 0, len(tree.Concepts))
	for _, c := range tree.Concepts {
		if liveConceptIDs[c.ConceptID] {
			keptConcepts = append(keptConcepts, c)
		}
	}
	tree.Concepts = keptConcepts
	hasBookTags := false
	bookTags := make(map[string][]string, len(remainingBooks))
	for _, bk := range remainingBooks {
		tags := s.Lib.Classification(bk.BookID, bk.Genre).Tags
		bookTags[bk.BookID] = tags
		if len(tags) > 0 {
			hasBookTags = true
		}
	}
	conceptTagBooks := map[string]map[string]map[string]bool{}
	if hasBookTags {
		for _, card := range allLiveCards {
			tags := bookTags[card.BookID]
			if len(tags) == 0 {
				continue
			}
			for _, cid := range tree.CardConcepts[card.CardID] {
				if !liveConceptIDs[cid] {
					continue
				}
				for _, tag := range tags {
					if conceptTagBooks[cid] == nil {
						conceptTagBooks[cid] = map[string]map[string]bool{}
					}
					if conceptTagBooks[cid][tag] == nil {
						conceptTagBooks[cid][tag] = map[string]bool{}
					}
					conceptTagBooks[cid][tag][card.BookID] = true
				}
			}
		}
		newConceptTagCounts := map[string]map[string]int{}
		for cid, byTag := range conceptTagBooks {
			counts := map[string]int{}
			for tag, bks := range byTag {
				if len(bks) > 0 {
					counts[tag] = len(bks)
				}
			}
			if len(counts) > 0 {
				newConceptTagCounts[cid] = counts
			}
		}
		tree.ConceptTagCounts = newConceptTagCounts
	} else {
		maps.DeleteFunc(tree.ConceptTagCounts, func(id string, _ map[string]int) bool { return !liveConceptIDs[id] })
	}
	liveNames := map[string]bool{}
	for _, c := range keptConcepts {
		liveNames[c.Canonical] = true
	}
	liveBooks := map[string]bool{}
	for _, book := range remainingBooks {
		liveBooks[book.BookID] = true
	}
	for id, splits := range tree.DomainSplits {
		maps.DeleteFunc(splits, func(_, name string) bool { return !liveNames[name] })
		if !liveBooks[id] || len(splits) == 0 {
			delete(tree.DomainSplits, id)
		}
	}
	keptTopics := tree.Topics[:0]
	for _, t := range tree.Topics {
		var keptIDs []string
		for _, cid := range t.ConceptIDs {
			if liveConceptIDs[cid] {
				keptIDs = append(keptIDs, cid)
			}
		}
		if len(keptIDs) == 0 {
			continue
		}
		t.ConceptIDs = keptIDs
		if hasBookTags {
			topicBooks := map[string]map[string]bool{}
			for _, cid := range keptIDs {
				for tag, bks := range conceptTagBooks[cid] {
					if topicBooks[tag] == nil {
						topicBooks[tag] = map[string]bool{}
					}
					for bid := range bks {
						topicBooks[tag][bid] = true
					}
				}
			}
			if len(topicBooks) > 0 {
				tCounts := map[string]int{}
				for tag, bks := range topicBooks {
					tCounts[tag] = len(bks)
				}
				t.TagCounts = tCounts
			} else {
				t.TagCounts = nil
			}
		}
		for i := range t.Subtopics {
			var subIDs []string
			for _, cid := range t.Subtopics[i].ConceptIDs {
				if liveConceptIDs[cid] {
					subIDs = append(subIDs, cid)
				}
			}
			t.Subtopics[i].ConceptIDs = subIDs
		}
		keptTopics = append(keptTopics, t)
	}
	tree.Topics = keptTopics
	keptEdges := tree.Edges[:0]
	for _, e := range tree.Edges {
		if liveConceptIDs[e.SourceSlug] && liveConceptIDs[e.TargetSlug] {
			keptEdges = append(keptEdges, e)
		}
	}
	tree.Edges = keptEdges
	if err := writeJSONAtomic(mapPath, tree); err != nil {
		return err
	}
	if err := s.Meta.ReplaceConcepts(ctx, tree.Concepts); err != nil {
		return err
	}
	if aliasReset, ok := s.Lexical.(interface{ ReplaceConceptAliases(map[string][]string) }); ok {
		aliasReset.ReplaceConceptAliases(s.buildConceptMap(ctx))
	}
	return nil
}

func (s *Service) searchSemantic(ctx context.Context, q storage.SearchQuery) ([]storage.SearchHit, error) {
	if s.Provider == nil {
		return nil, fmt.Errorf("no embedding provider configured")
	}
	if cp, ok := s.Provider.(*llm.CompositeProvider); ok {
		if cp.UseLocal && os.Getenv("ARDEA_ALLOW_LOCAL_EMBED") != "1" {
			return nil, errors.New("semantic search requires a configured real embedding model (local/none is disabled; configure [embedding] in ardea.toml)")
		}
		if !cp.UseLocal {
			if _, _, mdl := cp.EmbedIdentity(); strings.TrimSpace(mdl) == "" {
				return nil, errors.New("semantic search requires a configured embedding model in [embedding]")
			}
		}
		if os.Getenv("ARDEA_ALLOW_LOCAL_EMBED") != "1" {
			if cp.Chat == nil || strings.EqualFold(strings.TrimSpace(s.Lib.Config.LLM.Provider), "none") ||
				(strings.TrimSpace(s.Lib.Config.LLM.FastModel) == "" && strings.TrimSpace(s.Lib.Config.LLM.StrongModel) == "" && strings.TrimSpace(cp.ChatModel) == "") {
				return nil, errors.New("semantic search requires a configured chat/reasoning model in [llm]")
			}
		}
	}
	if s.Vector == nil || s.Vector.Len() == 0 {
		return nil, nil
	}
	preMeta, idErr := s.resolveExpectedVectorSpace(ctx)
	if idErr != nil {
		return nil, idErr
	}
	if err := storage.VerifyVectorSpace(s.Vector, preMeta); err != nil {
		return nil, err
	}
	vecs, err := s.Provider.Embed(ctx, []string{q.Query})
	if err != nil {
		return nil, err
	}
	if len(vecs) == 0 {
		return nil, nil
	}
	postMeta, postErr := s.resolveExpectedVectorSpace(ctx)
	if postErr != nil {
		return nil, postErr
	}
	postMeta.Dim = len(vecs[0])
	if err := storage.VerifyVectorSpace(s.Vector, postMeta); err != nil {
		return nil, err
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

// ResolveNeedsReviewAnchor records a human decision against the active revision.
func (s *Service) ResolveNeedsReviewAnchor(ctx context.Context, anchorID string, acceptCandidate bool) (*model.Anchor, error) {
	if s.Meta == nil {
		return nil, errors.New("anchor review requires an open metadata index")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()

	current, err := s.Meta.GetAnchor(ctx, anchorID)
	if err != nil {
		return nil, err
	}
	if current.Status != model.AnchorNeedsReview {
		return nil, fmt.Errorf("anchor %s is not awaiting review", anchorID)
	}
	book, err := s.Meta.GetBook(ctx, current.BookID)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(s.Lib.DocIRPath(book.BookID, book.ActiveRevID))
	if err != nil {
		return nil, err
	}
	var doc model.CanonicalDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	if book.ActiveRevID == "" || doc.Book.BookID != book.BookID || doc.Revision.RevisionID != book.ActiveRevID || current.RevisionID != book.ActiveRevID {
		return nil, fmt.Errorf("anchor %s does not match the active document", anchorID)
	}

	records, _, err := s.loadAnchorRecords(book.BookID)
	if err != nil {
		return nil, err
	}
	idx := -1
	for i, a := range records {
		if a.AnchorID != anchorID {
			continue
		}
		// SQLite stores timestamps in UTC. Compare the review itself before overwriting it.
		a.CreatedAt = current.CreatedAt
		if idx != -1 || !reflect.DeepEqual(a, *current) {
			return nil, fmt.Errorf("conflicting anchor records for %s", anchorID)
		}
		idx = i
	}
	if idx < 0 {
		return nil, fmt.Errorf("anchor %s missing from JSONL", anchorID)
	}

	updated := records[idx]
	updated.Status = model.AnchorOrphaned
	if acceptCandidate {
		if err := applyReviewCandidate(&doc, &updated); err != nil {
			return nil, err
		}
	}
	updated.CandidateBlockID, updated.CandidateExact = "", ""
	updated.CandidatePrefix, updated.CandidateSuffix = "", ""
	updated.MigrationNote = ""
	original := records[idx]
	records[idx] = updated
	if err := persistBookAnchors(s.Lib, book.BookID, records); err != nil {
		return nil, err
	}
	if err := s.Meta.SaveAnchor(ctx, &updated); err != nil {
		records[idx] = original
		return nil, errors.Join(err, persistBookAnchors(s.Lib, book.BookID, records))
	}
	pages, err := wiki.ListWikiPages(s.Lib)
	if err != nil {
		return nil, err
	}
	for i := range pages {
		if slices.Contains(pages[i].AnchorIDs, anchorID) {
			if err := wiki.SyncWikiPage(ctx, s.Meta, &pages[i]); err != nil {
				return nil, err
			}
		}
	}
	return &updated, nil
}

func applyReviewCandidate(doc *model.CanonicalDocument, a *model.Anchor) error {
	if a.CandidateBlockID == "" || a.CandidateExact == "" {
		return errors.New("missing review candidate")
	}
	a.BlockID, a.Exact = a.CandidateBlockID, a.CandidateExact
	a.Prefix, a.Suffix = a.CandidatePrefix, a.CandidateSuffix
	a.Status = model.AnchorActive
	if !anchor.VerifyQuoteInBlock(doc, *a) {
		return fmt.Errorf("candidate for %s failed verbatim verification", a.AnchorID)
	}

	// Use the same section order as migration, including footnotes after body blocks.
	ordered := *doc
	if len(doc.Footnotes) > 0 {
		ordered.Blocks = slices.Concat(doc.Blocks, doc.Footnotes)
		ordered.Footnotes = nil
	}
	for _, b := range ordered.Blocks {
		if b.BlockID != a.BlockID {
			continue
		}
		for from := 0; from < len(b.RawText); {
			pos := strings.Index(b.RawText[from:], a.Exact)
			if pos < 0 {
				break
			}
			pos += from
			loc, err := anchor.MintAnchorAt(&ordered, b.BlockID, pos, pos+len(a.Exact))
			if err != nil {
				return err
			}
			if (a.Prefix == "" || strings.HasSuffix(loc.Prefix, a.Prefix)) && (a.Suffix == "" || strings.HasPrefix(loc.Suffix, a.Suffix)) {
				a.SectionID, a.SectionPath, a.PageLabel, a.NormOffsetHint = loc.SectionID, loc.SectionPath, loc.PageLabel, loc.NormOffsetHint
				return nil
			}
			from = pos + 1
		}
	}
	return fmt.Errorf("candidate location for %s could not be verified", a.AnchorID)
}

func persistBookAnchors(lib *library.Library, bookID string, anchors []model.Anchor) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, a := range anchors {
		if err := enc.Encode(a); err != nil {
			return err
		}
	}
	path := filepath.Join(lib.Root, "build", "anchors", bookID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".anchors-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func revisionsPath(lib *library.Library) string {
	return filepath.Join(lib.Root, "build", "revisions.json")
}

func (s *Service) reopenStores(terms []string) error {
	if s.skipAllIndexes {
		return nil
	}
	meta, err := sqlite.Open(s.Lib.SQLitePath())
	if err != nil {
		return err
	}
	lex, err := bleve.Open(s.Lib.BlevePath())
	if err != nil {
		_ = meta.Close()
		return err
	}
	vec, err := hnsw.Open(s.Lib.HNSWPath())
	if err != nil {
		_ = lex.Close()
		_ = meta.Close()
		return err
	}
	if len(terms) > 0 {
		lex.AddTerms(terms)
	}
	syncBleveDisambiguation(s.Lib, lex)
	s.Meta = meta
	s.Lexical = lex
	s.Vector = vec
	return nil
}

// Reindex rebuilds SQLite, Bleve, and HNSW cleanly in a staging directory and swaps it into .ardea/.
func (s *Service) Reindex(ctx context.Context) (*ReindexResult, error) {
	if s.skipBleve && !s.skipAllIndexes {
		return nil, errBleveRequired
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err = s.recoverPendingTransactions(ctx); err != nil {
		return nil, err
	}
	if _, err := workspace.MigrateLegacyWorkspace(s.Lib.Root); err != nil {
		return nil, err
	}

	if err := s.Lib.Reload(); err != nil {
		return nil, err
	}
	if !s.customProvider {
		s.Provider = buildProvider(s.Lib, s.Cache, s.Budget)
	}

	state, err := loadRevisions(s.Lib)
	if err != nil {
		return nil, err
	}
	latestByBook := make(map[string]*model.CanonicalDocument)
	for id, r := range state.Books {
		if r.Deleted {
			continue
		}
		doc, err := readDocument(s.Lib.DocIRPath(id, r.ActiveRev))
		if err != nil {
			return nil, fmt.Errorf("missing doc-ir for active revision %s@%s: %w", id, r.ActiveRev, err)
		}
		if doc.Book.BookID != id || doc.Revision.RevisionID != r.ActiveRev || (r.SHA256 != "" && doc.Book.SHA256 != r.SHA256) {
			return nil, fmt.Errorf("active doc-ir mismatch for %s", id)
		}
		latestByBook[id] = doc
	}
	// Pre-validate map.json and anchors files before modifying any live index.
	if mapData, err := os.ReadFile(filepath.Join(s.Lib.Root, "build", "map.json")); err == nil && len(bytes.TrimSpace(mapData)) > 0 {
		var tree struct {
			Concepts []model.Concept `json:"concepts"`
		}
		if err := json.Unmarshal(mapData, &tree); err != nil {
			return nil, fmt.Errorf("decode map.json: %w", err)
		}
	} else if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read map.json: %w", err)
	}
	for bookID := range latestByBook {
		if _, _, err := s.loadAnchorRecords(bookID); err != nil {
			return nil, err
		}
	}

	ardeaDir := filepath.Join(s.Lib.Root, ".ardea")
	stagingDir, err := os.MkdirTemp(s.Lib.Root, ".ardea.staging-*")
	if err != nil {
		return nil, fmt.Errorf("create staging .ardea: %w", err)
	}
	oldDir := filepath.Join(s.Lib.Root, ".ardea.old")
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	stageMeta, err := sqlite.Open(filepath.Join(stagingDir, filepath.Base(s.Lib.SQLitePath())))
	if err != nil {
		return nil, err
	}
	stageLex, err := bleve.Open(filepath.Join(stagingDir, filepath.Base(s.Lib.BlevePath())))
	if err != nil {
		_ = stageMeta.Close()
		return nil, err
	}
	stageVec, err := hnsw.Open(filepath.Join(stagingDir, filepath.Base(s.Lib.HNSWPath())))
	if err != nil {
		_ = stageLex.Close()
		_ = stageMeta.Close()
		return nil, err
	}
	stageSvc := &Service{
		Lib:      s.Lib,
		Meta:     stageMeta,
		Lexical:  stageLex,
		Vector:   stageVec,
		Parsers:  s.Parsers,
		Provider: s.Provider,
		Cache:    s.Cache,
		Budget:   s.Budget,
	}

	var terms []string
	for canonical, aliases := range s.Lib.Aliases.Aliases {
		terms = append(terms, canonical)
		terms = append(terms, aliases...)
	}
	if len(terms) > 0 {
		stageSvc.Lexical.AddTerms(terms)
	}

	conceptMap, err := stageSvc.restoreConcepts(ctx)
	if err != nil {
		_ = stageSvc.Close()
		return nil, err
	}
	syncBleveDisambiguation(s.Lib, stageSvc.Lexical)

	var res ReindexResult
	var allActiveCards []model.SectionCard
	for _, doc := range latestByBook {
		stageSvc.applyClassificationToBook(&doc.Book)
		if err := stageSvc.Meta.UpsertDocument(ctx, doc); err != nil {
			_ = stageSvc.Close()
			return nil, fmt.Errorf("reindex sqlite %s: %w", doc.Book.BookID, err)
		}
		if err := stageSvc.Lexical.IndexDocument(ctx, doc, conceptMap); err != nil {
			_ = stageSvc.Close()
			return nil, fmt.Errorf("reindex bleve %s: %w", doc.Book.BookID, err)
		}
		res.BooksIndexed++
		res.SectionsLoaded += len(doc.Sections)

		anchorsLoaded, err := stageSvc.reloadAnchors(ctx, doc)
		if err != nil {
			_ = stageSvc.Close()
			return nil, err
		}
		res.AnchorsLoaded += anchorsLoaded

		if cards, cErr := readCardsFile(s.Lib.CardsPath(doc.Book.BookID)); cErr == nil && len(cards) > 0 {
			contribBySec := make(map[string]string, len(doc.Sections))
			for _, sec := range doc.Sections {
				if sec.Contributor != "" {
					contribBySec[sec.SectionID] = sec.Contributor
				}
			}
			var activeCards []model.SectionCard
			for _, c := range cards {
				if c.RevisionID == doc.Revision.RevisionID {
					activeCards = append(activeCards, c)
				}
			}
			allActiveCards = append(allActiveCards, activeCards...)
			if err := stageSvc.Meta.ReplaceBookCards(ctx, doc.Book.BookID, activeCards, contribBySec); err != nil {
				_ = stageSvc.Close()
				return nil, fmt.Errorf("reindex cards %s: %w", doc.Book.BookID, err)
			}
		}
	}
	if err := stageSvc.restoreCardConcepts(ctx, allActiveCards); err != nil {
		_ = stageSvc.Close()
		return nil, err
	}
	if err := stageSvc.reloadWikiLinks(ctx); err != nil {
		_ = stageSvc.Close()
		return nil, fmt.Errorf("reindex wiki links: %w", err)
	}
	if err := stageSvc.rebuildVectors(ctx, latestByBook); err != nil {
		_ = stageSvc.Close()
		return nil, err
	}
	if err := stageSvc.Close(); err != nil {
		return nil, fmt.Errorf("close staging stores: %w", err)
	}

	if err := s.Close(); err != nil {
		_ = s.reopenStores(terms)
		return nil, fmt.Errorf("close stores before reindex swap: %w", err)
	}
	_ = os.RemoveAll(oldDir)
	hadOld := false
	if _, statErr := os.Stat(ardeaDir); statErr == nil {
		if err := os.Rename(ardeaDir, oldDir); err != nil {
			_ = s.reopenStores(terms)
			return nil, fmt.Errorf("backup .ardea: %w", err)
		}
		hadOld = true
	}
	if err := os.Rename(stagingDir, ardeaDir); err != nil {
		if hadOld {
			_ = os.Rename(oldDir, ardeaDir)
		}
		_ = s.reopenStores(terms)
		return nil, fmt.Errorf("activate staged .ardea: %w", err)
	}
	cleanupStaging = false

	rollbackSwap := func() {
		if hadOld {
			_ = os.RemoveAll(ardeaDir)
			_ = os.Rename(oldDir, ardeaDir)
		}
		_ = s.reopenStores(terms)
	}
	if err := s.reopenStores(terms); err != nil {
		rollbackSwap()
		return nil, err
	}
	_ = os.RemoveAll(oldDir)

	return &res, nil
}

// restoreConcepts reloads concept nodes from build/map.json into SQLite and the lexical analyzer.
func (s *Service) restoreConcepts(ctx context.Context) (map[string][]string, error) {
	data, err := os.ReadFile(filepath.Join(s.Lib.Root, "build", "map.json"))
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read map.json: %w", err)
		}
		return s.buildConceptMap(ctx), nil
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return s.buildConceptMap(ctx), nil
	}
	var tree struct {
		Concepts     []model.Concept     `json:"concepts"`
		CardConcepts map[string][]string `json:"card_concepts"`
	}
	if err := json.Unmarshal(data, &tree); err != nil {
		return nil, fmt.Errorf("decode map.json: %w", err)
	}
	if len(tree.Concepts) > 0 {
		if err := s.Meta.ReplaceConcepts(ctx, tree.Concepts); err != nil {
			return nil, fmt.Errorf("restore concepts: %w", err)
		}
		var terms []string
		for _, c := range tree.Concepts {
			terms = append(terms, c.Canonical)
			terms = append(terms, c.Aliases...)
		}
		if len(terms) > 0 {
			s.Lexical.AddTerms(terms)
		}
	}
	return s.buildConceptMap(ctx), nil
}

func (s *Service) restoreCardConcepts(ctx context.Context, cards []model.SectionCard) error {
	data, err := os.ReadFile(filepath.Join(s.Lib.Root, "build", "map.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read map.json: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	var tree struct {
		Concepts     []model.Concept     `json:"concepts"`
		CardConcepts map[string][]string `json:"card_concepts"`
	}
	if err := json.Unmarshal(data, &tree); err != nil {
		return fmt.Errorf("decode map.json: %w", err)
	}
	if len(tree.CardConcepts) == 0 {
		return nil
	}
	conceptByID := make(map[string]model.Concept, len(tree.Concepts))
	for _, c := range tree.Concepts {
		conceptByID[c.ConceptID] = c
	}
	cardByID := make(map[string]model.SectionCard, len(cards))
	for _, c := range cards {
		cardByID[c.CardID] = c
	}
	directMatches := map[string]map[string]bool{}
	for cardID, conceptIDs := range tree.CardConcepts {
		card, ok := cardByID[cardID]
		if !ok {
			continue
		}
		for _, cid := range conceptIDs {
			c, ok := conceptByID[cid]
			if !ok {
				continue
			}
			terms := make([]string, 0, 1+len(c.Aliases))
			if t := strings.ToLower(strings.TrimSpace(c.Canonical)); t != "" {
				terms = append(terms, t)
			}
			for _, al := range c.Aliases {
				if t := strings.ToLower(strings.TrimSpace(al)); t != "" {
					terms = append(terms, t)
				}
			}
			matched := false
			for _, cl := range card.Claims {
				hay := strings.ToLower(cl.Proposition + "\n" + cl.EvidenceQuote)
				for _, t := range terms {
					if strings.Contains(hay, t) {
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
			if matched {
				if directMatches[cardID] == nil {
					directMatches[cardID] = map[string]bool{}
				}
				directMatches[cardID][cid] = true
			}
		}
	}
	if err := s.Meta.ReplaceCardConcepts(ctx, tree.CardConcepts, directMatches); err != nil {
		return fmt.Errorf("restore card concepts: %w", err)
	}
	return nil
}

func (s *Service) reloadAnchors(ctx context.Context, doc *model.CanonicalDocument) (int, error) {
	anchors, ok, err := s.loadAnchorRecords(doc.Book.BookID)
	if err != nil {
		return 0, err
	}
	if !ok {
		return s.reloadCardAnchors(ctx, doc)
	}
	validBlocks := make(map[string]bool, len(doc.Blocks)+len(doc.Footnotes))
	for _, b := range doc.Blocks {
		validBlocks[b.BlockID] = true
	}
	for _, f := range doc.Footnotes {
		validBlocks[f.BlockID] = true
	}
	filtered := anchors[:0]
	for _, a := range anchors {
		if a.Status == "" {
			a.Status = model.AnchorActive
		}
		if !model.ValidAnchorStatus(a.Status) {
			return 0, fmt.Errorf("invalid anchor status %q for %s", a.Status, a.AnchorID)
		}
		if a.Status == model.AnchorOrphaned || a.Status == model.AnchorNeedsReview {
			filtered = append(filtered, a)
			continue
		}
		if a.RevisionID != "" && a.RevisionID != doc.Revision.RevisionID {
			a.Status = model.AnchorOrphaned
			a.MigrationNote = "reindex revision mismatch"
			filtered = append(filtered, a)
			continue
		}
		if a.BlockID == "" || !validBlocks[a.BlockID] {
			a.Status = model.AnchorOrphaned
			a.MigrationNote = "reindex missing block"
			filtered = append(filtered, a)
			continue
		}
		if a.Status == model.AnchorActive && !anchor.VerifyQuoteInBlock(doc, a) {
			a.Status = model.AnchorOrphaned
			a.MigrationNote = "reindex quote verification failed"
		}
		filtered = append(filtered, a)
	}
	if len(filtered) > 0 {
		if err := s.Meta.SaveAnchors(ctx, filtered); err != nil {
			return 0, fmt.Errorf("restore anchors for %s: %w", doc.Book.BookID, err)
		}
	}
	return len(filtered), nil
}

// loadAnchorRecords reads the optional build/anchors/<bookID>.jsonl truth file.
func (s *Service) loadAnchorRecords(bookID string) ([]model.Anchor, bool, error) {
	path := filepath.Join(s.Lib.Root, "build", "anchors", bookID+".jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read anchors %s: %w", path, err)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, true, nil
	}
	if trimmed[0] == '[' {
		var anchors []model.Anchor
		if err := json.Unmarshal(trimmed, &anchors); err != nil {
			return nil, true, fmt.Errorf("decode anchors %s: %w", path, err)
		}
		return anchors, true, nil
	}
	var anchors []model.Anchor
	sc := bufio.NewScanner(bytes.NewReader(trimmed))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var a model.Anchor
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			return nil, true, fmt.Errorf("decode anchors %s: %w", path, err)
		}
		if a.AnchorID == "" {
			continue
		}
		anchors = append(anchors, a)
	}
	if err := sc.Err(); err != nil {
		return nil, true, fmt.Errorf("read anchors %s: %w", path, err)
	}
	return anchors, true, nil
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

	seen := make(map[string]struct{})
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
		if card.RevisionID != "" && card.RevisionID != doc.Revision.RevisionID {
			continue
		}
		for _, cl := range card.Claims {
			if cl.AnchorID == "" || cl.EvidenceQuote == "" {
				continue
			}
			if _, ok := seen[cl.AnchorID]; ok {
				continue
			}
			if normalized, _ := anchor.Normalize(cl.EvidenceQuote); normalized == "" {
				continue
			}
			a, err := anchor.MintAnchor(doc, card.SectionID, cl.EvidenceQuote)
			if err != nil {
				continue
			}
			a.AnchorID = cl.AnchorID
			if !card.CreatedAt.IsZero() {
				a.CreatedAt = card.CreatedAt
			}
			seen[a.AnchorID] = struct{}{}
			anchors = append(anchors, *a)
		}
	}
	if len(anchors) > 0 {
		if err := s.Meta.SaveAnchors(ctx, anchors); err != nil {
			return 0, err
		}
	}
	return len(anchors), sc.Err()
}

// reloadWikiLinks rebuilds links and backlinks from wiki/**/*.md truth files.
func (s *Service) reloadWikiLinks(ctx context.Context) error {
	root := s.Lib.WikiDir()
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			if d.Name() == ".archive" {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".md" {
			return nil
		}
		switch filepath.Base(path) {
		case "index.md", "log.md":
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		page, err := wiki.ParsePage(rel, string(data))
		if err != nil {
			return err
		}
		return wiki.SyncWikiPage(ctx, s.Meta, page)
	})
}

// rebuildVectors regenerates vectors.hnsw from build/cards/*.jsonl using the active provider.
func (s *Service) rebuildVectors(ctx context.Context, docs map[string]*model.CanonicalDocument) error {
	if s.Provider == nil || s.Vector == nil {
		return nil
	}
	cardsDir := filepath.Join(s.Lib.Root, "build", "cards")
	entries, err := os.ReadDir(cardsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read cards dir: %w", err)
	}
	type vectorItem struct {
		sectionID string
		input     string
		meta      map[string]string
	}
	var items []vectorItem
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".jsonl" {
			continue
		}
		cards, err := readCardsFile(filepath.Join(cardsDir, entry.Name()))
		if err != nil {
			return err
		}
		for _, card := range cards {
			doc := docs[card.BookID]
			if doc == nil || (card.RevisionID != "" && card.RevisionID != doc.Revision.RevisionID) {
				continue
			}
			sec, ok := findSection(doc, card.SectionID)
			headingPath := card.HeadingPath
			pageLabel := ""
			var blockIDs []string
			if ok {
				headingPath = sec.HeadingPath
				pageLabel = sec.PageStart
				blockIDs = sec.BlockIDs
			}
			var blockTexts []string
			firstBodyBlock := ""
			for _, blk := range doc.Blocks {
				if blk.SectionID == card.SectionID {
					blockTexts = append(blockTexts, blk.RawText)
					if firstBodyBlock == "" && blk.Kind != model.BlockHeading {
						firstBodyBlock = blk.BlockID
					}
				}
			}
			for _, fn := range doc.Footnotes {
				if fn.SectionID == card.SectionID {
					blockTexts = append(blockTexts, "注："+fn.RawText)
				}
			}
			if model.IsNonContentSection(headingPath, "", len(card.Claims)) {
				continue
			}
			input := model.BuildSectionEmbedInput(doc.Book.Title, headingPath, card.Summary, card.Claims, strings.Join(blockTexts, "\n"))
			meta := map[string]string{
				"book_id":    card.BookID,
				"book_title": doc.Book.Title,
				"section_id": card.SectionID,
				"snippet":    card.Summary,
				"page_label": pageLabel,
			}
			if firstBodyBlock != "" {
				meta["block_id"] = firstBodyBlock
			} else if len(blockIDs) > 0 {
				meta["block_id"] = blockIDs[0]
			}
			items = append(items, vectorItem{sectionID: card.SectionID, input: input, meta: meta})
		}
	}
	if len(items) == 0 {
		return nil
	}
	if cp, ok := s.Provider.(*llm.CompositeProvider); ok && cp.UseLocal && os.Getenv("ARDEA_ALLOW_LOCAL_EMBED") != "1" {
		return errors.New("reindex vector rebuild requires a configured real embedding model (local/none is disabled; configure [embedding] in ardea.toml)")
	}
	texts := make([]string, len(items))
	for i := range items {
		texts[i] = items[i].input
	}
	vecs, err := s.Provider.Embed(ctx, texts)
	if err != nil {
		return fmt.Errorf("reindex embeddings: %w", err)
	}
	if len(vecs) != len(items) {
		return fmt.Errorf("reindex embeddings: got %d vectors for %d inputs", len(vecs), len(items))
	}
	for i := range items {
		if err := s.Vector.Upsert(items[i].sectionID, vecs[i], items[i].meta); err != nil {
			return fmt.Errorf("reindex vector %s: %w", items[i].sectionID, err)
		}
	}
	if exp, idErr := s.resolveExpectedVectorSpace(ctx); idErr != nil {
		return idErr
	} else if exp.Model != "" {
		exp.Dim = len(vecs[0])
		if err := s.Vector.SetProvenance(exp); err != nil {
			return fmt.Errorf("set vector provenance: %w", err)
		}
	}
	if err := s.Vector.Save(); err != nil {
		return fmt.Errorf("save vectors: %w", err)
	}
	return nil
}

func readCardsFile(path string) ([]model.SectionCard, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	var cards []model.SectionCard
	for {
		var card model.SectionCard
		if err := dec.Decode(&card); err != nil {
			if errors.Is(err, io.EOF) {
				return cards, nil
			}
			return nil, fmt.Errorf("decode cards %s: %w", path, err)
		}
		cards = append(cards, card)
	}
}

func findSection(doc *model.CanonicalDocument, sectionID string) (model.Section, bool) {
	for _, sec := range doc.Sections {
		if sec.SectionID == sectionID {
			return sec, true
		}
	}
	return model.Section{}, false
}

func syncBleveDisambiguation(lib *library.Library, lex storage.LexicalIndex) {
	if lib == nil || lex == nil {
		return
	}
	if setter, ok := lex.(interface {
		SetDisambiguateRules([]model.ConceptDisambiguateRule)
	}); ok {
		setter.SetDisambiguateRules(lib.Merges.Disambiguate)
	}
	if setter, ok := lex.(interface {
		SetSectionConcepts(map[string][]string)
	}); ok {
		if sc := loadSectionConcepts(lib); len(sc) > 0 {
			setter.SetSectionConcepts(sc)
		}
	}
}

func loadSectionConcepts(lib *library.Library) map[string][]string {
	mapData, err := os.ReadFile(filepath.Join(lib.Root, "build", "map.json"))
	if err != nil || len(bytes.TrimSpace(mapData)) == 0 {
		return nil
	}
	var tree struct {
		CardConcepts map[string][]string `json:"card_concepts"`
	}
	if json.Unmarshal(mapData, &tree) != nil || len(tree.CardConcepts) == 0 {
		return nil
	}
	cardsDir := filepath.Join(lib.Root, "build", "cards")
	entries, err := os.ReadDir(cardsDir)
	if err != nil {
		return nil
	}
	out := make(map[string][]string)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".jsonl" {
			continue
		}
		cards, err := readCardsFile(filepath.Join(cardsDir, entry.Name()))
		if err != nil {
			continue
		}
		for _, c := range cards {
			if cids := tree.CardConcepts[c.CardID]; len(cids) > 0 && c.SectionID != "" {
				out[c.SectionID] = append(out[c.SectionID], cids...)
			}
		}
	}
	return out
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

func writeBytesAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeBytesAtomic(path, data)
}
