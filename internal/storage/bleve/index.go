package bleve

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	blevev2 "github.com/blevesearch/bleve/v2"
	"github.com/blevesearch/bleve/v2/analysis"
	"github.com/blevesearch/bleve/v2/mapping"
	"github.com/blevesearch/bleve/v2/registry"
	"github.com/blevesearch/bleve/v2/search"
	bq "github.com/blevesearch/bleve/v2/search/query"
	"github.com/go-ego/gse"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

const (
	analyzerSeg    = "ardea_seg"
	analyzerBigram = "ardea_cjk_bigram"

	fieldDocID       = "doc_id"
	fieldKind        = "kind"
	fieldBookID      = "book_id"
	fieldBookTitle   = "book_title"
	fieldGenre       = "genre"
	fieldTags        = "tags"
	fieldProfile     = "profile"
	fieldSectionID   = "section_id"
	fieldBlockID     = "block_id"
	fieldPageLabel   = "page_label"
	fieldSectionPath = "section_path"
	fieldTextSeg     = "text_seg"
	fieldTextBi      = "text_bi"
	fieldConceptIDs  = "concept_ids"

	kindSection = "section"
	kindBlock   = "block"

	sourceLexical   = "lexical"
	aliasFileName   = "ardea_concept_aliases.json"
	boltLockTimeout = "3s"
)

var searchFields = []string{
	fieldDocID, fieldKind, fieldBookID, fieldBookTitle, fieldGenre, fieldTags, fieldProfile,
	fieldSectionID, fieldBlockID, fieldPageLabel, fieldSectionPath, fieldTextSeg, fieldConceptIDs,
}

// Evidence labels describe the strongest channel that explains a lexical hit.
const (
	EvidenceExactPhrase   = "exact_phrase"
	EvidenceHeadingMatch  = "heading_match"
	EvidenceConceptBridge = "concept_bridge"
	EvidenceLexicalBM25   = "lexical_bm25"
)

var (
	segOnce sync.Once
	segInst *gse.Segmenter
	segErr  error
	// segMu guards all reads/writes on the shared gse segmenter (dictionary is mutated by AddTerms).
	segMu sync.RWMutex
)

func sharedSegmenter() (*gse.Segmenter, error) {
	segOnce.Do(func() {
		var seg gse.Segmenter
		if err := seg.LoadDictEmbed("zh"); err != nil {
			segErr = err
			return
		}
		segInst = &seg
	})
	return segInst, segErr
}

var (
	registerOnce sync.Once
	registerErr  error
)

func ensureAnalyzers() error {
	registerOnce.Do(func() {
		if err := registry.RegisterAnalyzer(analyzerSeg, func(map[string]interface{}, *registry.Cache) (analysis.Analyzer, error) {
			return &tokenAnalyzer{tokenizer: segTokenizer{}}, nil
		}); err != nil {
			registerErr = err
			return
		}
		registerErr = registry.RegisterAnalyzer(analyzerBigram, func(map[string]interface{}, *registry.Cache) (analysis.Analyzer, error) {
			return &tokenAnalyzer{tokenizer: bigramTokenizer{}}, nil
		})
	})
	return registerErr
}

func shortConceptID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "c_" + hex.EncodeToString(sum[:8])
}

type tokenAnalyzer struct {
	tokenizer analysis.Tokenizer
}

func (a *tokenAnalyzer) Analyze(input []byte) analysis.TokenStream {
	return a.tokenizer.Tokenize(input)
}

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

func containsWordRune(s string) bool {
	for _, r := range s {
		if isWordRune(r) {
			return true
		}
	}
	return false
}

// bigramTokenizer emits overlapping 2-rune CJK bigrams plus lowercase alphanumeric words.
// A single-rune CJK run emits that rune so single-character queries remain searchable.
type bigramTokenizer struct{}

func (bigramTokenizer) Tokenize(input []byte) analysis.TokenStream {
	s := string(input)
	out := make(analysis.TokenStream, 0, 16)
	pos := 1
	add := func(term string, start, end int, typ analysis.TokenType) {
		if term == "" {
			return
		}
		out = append(out, &analysis.Token{
			Term:     []byte(term),
			Start:    start,
			End:      end,
			Position: pos,
			Type:     typ,
		})
		pos++
	}

	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		if isCJK(r) {
			var runes []rune
			var starts []int
			for i < len(s) {
				rr, sz := utf8.DecodeRuneInString(s[i:])
				if !isCJK(rr) {
					break
				}
				runes = append(runes, rr)
				starts = append(starts, i)
				i += sz
			}
			if len(runes) == 1 {
				add(string(runes[0]), starts[0], starts[0]+utf8.RuneLen(runes[0]), analysis.Ideographic)
				continue
			}
			for j := 0; j+1 < len(runes); j++ {
				end := starts[j+1] + utf8.RuneLen(runes[j+1])
				add(string(runes[j:j+2]), starts[j], end, analysis.Ideographic)
			}
			continue
		}
		if isWordRune(r) {
			wordStart := i
			i += size
			for i < len(s) {
				rr, sz := utf8.DecodeRuneInString(s[i:])
				if isCJK(rr) || !isWordRune(rr) {
					break
				}
				i += sz
			}
			add(strings.ToLower(s[wordStart:i]), wordStart, i, analysis.AlphaNumeric)
			continue
		}
		i += size
	}
	return out
}

// segTokenizer splits CJK runs with gse search-mode segmentation and lowercases ASCII words.
type segTokenizer struct{}

func (segTokenizer) Tokenize(input []byte) analysis.TokenStream {
	seg, err := sharedSegmenter()
	if err != nil || seg == nil {
		return nil
	}
	s := string(input)
	out := make(analysis.TokenStream, 0, 16)
	pos := 1
	add := func(term string, start, end int, typ analysis.TokenType) {
		term = strings.TrimSpace(term)
		if term == "" {
			return
		}
		out = append(out, &analysis.Token{
			Term:     []byte(strings.ToLower(term)),
			Start:    start,
			End:      end,
			Position: pos,
			Type:     typ,
		})
		pos++
	}

	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		if isCJK(r) {
			runStart := i
			for i < len(s) {
				rr, sz := utf8.DecodeRuneInString(s[i:])
				if !isCJK(rr) {
					break
				}
				i += sz
			}
			run := s[runStart:i]
			segMu.RLock()
			words := seg.CutSearch(run)
			segMu.RUnlock()
			if len(words) == 0 {
				for p := 0; p < len(run); {
					rr, sz := utf8.DecodeRuneInString(run[p:])
					if isWordRune(rr) {
						add(string(rr), runStart+p, runStart+p+sz, analysis.Ideographic)
					}
					p += sz
				}
				continue
			}
			cursor := 0
			for _, w := range words {
				w = strings.TrimSpace(w)
				if w == "" || !containsWordRune(w) {
					continue
				}
				rel := strings.Index(run[cursor:], w)
				if rel < 0 {
					continue
				}
				idx := cursor + rel
				cursor = idx + len(w)
				add(w, runStart+idx, runStart+idx+len(w), analysis.Ideographic)
			}
			continue
		}
		if isWordRune(r) {
			wordStart := i
			i += size
			for i < len(s) {
				rr, sz := utf8.DecodeRuneInString(s[i:])
				if isCJK(rr) || !isWordRune(rr) {
					break
				}
				i += sz
			}
			add(strings.ToLower(s[wordStart:i]), wordStart, i, analysis.AlphaNumeric)
			continue
		}
		i += size
	}
	return out
}

type docRecord struct {
	DocID       string   `json:"doc_id"`
	Kind        string   `json:"kind"`
	BookID      string   `json:"book_id"`
	BookTitle   string   `json:"book_title"`
	Genre       string   `json:"genre"`
	Tags        []string `json:"tags,omitempty"`
	Profile     string   `json:"profile,omitempty"`
	SectionID   string   `json:"section_id"`
	BlockID     string   `json:"block_id"`
	PageLabel   string   `json:"page_label"`
	SectionPath []string `json:"section_path"`
	TextSeg     string   `json:"text_seg"`
	TextBi      string   `json:"text_bi"`
	ConceptIDs  []string `json:"concept_ids"`
}

// Index implements storage.LexicalIndex over a Bleve v2 index.
type Index struct {
	idx  blevev2.Index
	path string

	mu              sync.RWMutex
	aliasToIDs      map[string][]string
	sectionConcepts map[string][]string
	disambigRules   []model.ConceptDisambiguateRule
}

// SetSectionConcepts records explicit S3 section->concept assignments for disambiguation-aware indexing.
func (ix *Index) SetSectionConcepts(sectionConcepts map[string][]string) {
	if ix == nil {
		return
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.sectionConcepts = make(map[string][]string, len(sectionConcepts))
	for secID, ids := range sectionConcepts {
		cp := make([]string, len(ids))
		copy(cp, ids)
		ix.sectionConcepts[secID] = cp
	}
}

// SetDisambiguateRules records curation disambiguate rules for context-sensitive concept tagging.
func (ix *Index) SetDisambiguateRules(rules []model.ConceptDisambiguateRule) {
	if ix == nil {
		return
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.disambigRules = append([]model.ConceptDisambiguateRule(nil), rules...)
}

func buildMapping() (*mapping.IndexMappingImpl, error) {
	im := blevev2.NewIndexMapping()
	im.IndexDynamic = false
	im.StoreDynamic = false
	im.DocValuesDynamic = false
	im.DefaultMapping.Dynamic = false

	add := func(name string, fm *mapping.FieldMapping) {
		im.DefaultMapping.AddFieldMappingsAt(name, fm)
	}

	textSeg := mapping.NewTextFieldMapping()
	textSeg.Analyzer = analyzerSeg
	textSeg.Store = true
	textSeg.Index = true
	textSeg.IncludeTermVectors = true
	textSeg.IncludeInAll = false
	textSeg.DocValues = false
	add(fieldTextSeg, textSeg)

	textBi := mapping.NewTextFieldMapping()
	textBi.Analyzer = analyzerBigram
	textBi.Store = false
	textBi.Index = true
	textBi.IncludeTermVectors = false
	textBi.IncludeInAll = false
	textBi.DocValues = false
	add(fieldTextBi, textBi)

	concepts := mapping.NewTextFieldMapping()
	concepts.Analyzer = "keyword"
	concepts.Store = true
	concepts.Index = true
	concepts.IncludeTermVectors = false
	concepts.IncludeInAll = false
	concepts.DocValues = true
	add(fieldConceptIDs, concepts)

	keywordFields := []string{
		fieldDocID, fieldKind, fieldBookID, fieldBookTitle, fieldGenre, fieldTags, fieldProfile,
		fieldSectionID, fieldBlockID, fieldPageLabel, fieldSectionPath,
	}
	for _, name := range keywordFields {
		kw := mapping.NewKeywordFieldMapping()
		kw.Store = true
		kw.Index = true
		kw.IncludeTermVectors = false
		kw.IncludeInAll = false
		kw.DocValues = true
		add(name, kw)
	}
	return im, nil
}

// Open opens an existing Bleve v2 index at indexPath or creates a new one with the Ardea mapping.
func Open(indexPath string) (*Index, error) {
	if strings.TrimSpace(indexPath) == "" {
		return nil, errors.New("bleve: index path is required")
	}
	if err := ensureAnalyzers(); err != nil {
		return nil, fmt.Errorf("bleve: register analyzers: %w", err)
	}
	if _, err := sharedSegmenter(); err != nil {
		return nil, fmt.Errorf("bleve: load gse dictionary: %w", err)
	}

	idx, err := blevev2.OpenUsing(indexPath, map[string]interface{}{"bolt_timeout": boltLockTimeout})
	if err != nil {
		if errors.Is(err, blevev2.ErrorIndexPathDoesNotExist) || errors.Is(err, blevev2.ErrorIndexMetaMissing) {
			if mkErr := os.MkdirAll(indexPath, 0o755); mkErr != nil {
				return nil, fmt.Errorf("bleve: create index directory: %w", mkErr)
			}
			im, mErr := buildMapping()
			if mErr != nil {
				return nil, fmt.Errorf("bleve: build mapping: %w", mErr)
			}
			idx, err = blevev2.NewUsing(indexPath, im, blevev2.Config.DefaultIndexType, blevev2.Config.DefaultKVStore, map[string]interface{}{"bolt_timeout": boltLockTimeout})
		}
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "timeout") {
				return nil, fmt.Errorf("bleve: index %s is locked by another process (lock timeout %s): %w", indexPath, boltLockTimeout, err)
			}
			return nil, fmt.Errorf("bleve: open %s: %w", indexPath, err)
		}
	}

	ix := &Index{
		idx:        idx,
		path:       indexPath,
		aliasToIDs: make(map[string][]string),
	}
	ix.loadAliases()
	return ix, nil
}

// Close closes the underlying Bleve index.
func (ix *Index) Close() error {
	if ix == nil || ix.idx == nil {
		return nil
	}
	return ix.idx.Close()
}

// AddTerms adds library terminology to the shared gse segmenter dictionary.
func (ix *Index) AddTerms(terms []string) {
	seg, err := sharedSegmenter()
	if err != nil || seg == nil {
		return
	}
	segMu.Lock()
	defer segMu.Unlock()
	added := false
	for _, term := range terms {
		term = strings.TrimSpace(term)
		if term == "" || !containsWordRune(term) {
			continue
		}
		if err := seg.AddToken(term, 1000, "n"); err == nil {
			added = true
		}
	}
	if added {
		seg.CalcToken()
	}
}

// registerEntryTerms feeds every concept term (CanonicalKey, aliases, translations)
// into the shared segmenter dictionary so indexing and query-time tokenization agree.
func (ix *Index) registerEntryTerms(entries []conceptEntry) {
	var terms []string
	for _, entry := range entries {
		for _, term := range entry.matchTerms {
			terms = append(terms, cjkSegments(term)...)
		}
	}
	if len(terms) > 0 {
		ix.AddTerms(terms)
	}
}

// cjkSegments returns the whitespace-separated parts of a normalized term that contain CJK runes.
func cjkSegments(term string) []string {
	var out []string
	for _, part := range strings.Fields(term) {
		for _, r := range part {
			if isCJK(r) {
				out = append(out, part)
				break
			}
		}
	}
	return out
}

// ReplaceConceptAliases resets and rebuilds the concept alias expansion table from conceptMap.
func (ix *Index) ReplaceConceptAliases(conceptMap map[string][]string) {
	entries := parseConceptMap(conceptMap)
	ix.registerEntryTerms(entries)
	ix.mu.Lock()
	ix.aliasToIDs = make(map[string][]string)
	for _, entry := range entries {
		for _, id := range entry.ids {
			ix.addAliasLocked(id, id)
		}
		for _, term := range entry.matchTerms {
			for _, id := range entry.ids {
				ix.addAliasLocked(term, id)
			}
		}
	}
	ix.saveAliasesLocked()
	ix.mu.Unlock()
}

// IndexDocument indexes section documents plus block and footnote documents in one batch.
func (ix *Index) IndexDocument(ctx context.Context, doc *model.CanonicalDocument, conceptMap map[string][]string) error {
	if doc == nil {
		return errors.New("bleve: document is nil")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	entries := parseConceptMap(conceptMap)
	if len(entries) > 0 {
		ix.registerEntryTerms(entries)
		ix.mu.Lock()
		for _, entry := range entries {
			for _, id := range entry.ids {
				ix.addAliasLocked(id, id)
			}
			for _, term := range entry.matchTerms {
				for _, id := range entry.ids {
					ix.addAliasLocked(term, id)
				}
			}
		}
		ix.saveAliasesLocked()
		ix.mu.Unlock()
	}

	sectionTexts := make(map[string][]string, len(doc.Sections))
	sectionByID := make(map[string]model.Section, len(doc.Sections))
	for _, section := range doc.Sections {
		sectionByID[section.SectionID] = section
		parts := make([]string, 0, len(section.HeadingPath)+2)
		if section.Title != "" {
			parts = append(parts, section.Title)
		}
		parts = append(parts, section.HeadingPath...)
		sectionTexts[section.SectionID] = parts
	}
	for _, block := range doc.Blocks {
		if text := blockText(block); text != "" {
			if _, ok := sectionTexts[block.SectionID]; ok {
				sectionTexts[block.SectionID] = append(sectionTexts[block.SectionID], text)
			}
		}
	}
	for _, footnote := range doc.Footnotes {
		if text := blockText(footnote); text != "" {
			if _, ok := sectionTexts[footnote.SectionID]; ok {
				sectionTexts[footnote.SectionID] = append(sectionTexts[footnote.SectionID], text)
			}
		}
	}

	batch := ix.idx.NewBatch()
	book := doc.Book
	bookTags := append([]string(nil), book.Tags...)
	if strings.TrimSpace(book.Genre) != "" {
		bookTags = append(bookTags, book.Genre)
	}
	indexedTags := expandTagPrefixes(bookTags)
	bookProfile := model.NormalizeProfile(book.Profile)
	if bookProfile == "" && model.IsKnownProfile(book.Genre) {
		bookProfile = model.NormalizeProfile(book.Genre)
	}

	ix.mu.RLock()
	secConcepts := ix.sectionConcepts
	disambigRules := ix.disambigRules
	ix.mu.RUnlock()

	homonymSenseIDs := make(map[string]bool)
	for _, rule := range disambigRules {
		for _, sense := range rule.Senses {
			if slug := strings.TrimSpace(sense.Slug); slug != "" {
				homonymSenseIDs[slug] = true
				homonymSenseIDs["c_"+strings.ToLower(strings.ReplaceAll(slug, " ", "_"))] = true
				homonymSenseIDs[shortConceptID(slug)] = true
			}
		}
	}
	conceptIDsForText := func(sectionID, text string) []string {
		norm := normalizeForMatch(text)
		matched := matchesConceptEntries(norm, entries)
		if explicit, hasExplicit := secConcepts[sectionID]; hasExplicit {
			set := make(map[string]struct{}, len(matched)+len(explicit))
			for _, id := range matched {
				if !homonymSenseIDs[id] {
					set[id] = struct{}{}
				}
			}
			for _, id := range explicit {
				set[id] = struct{}{}
			}
			return sortedSet(set)
		}
		if len(disambigRules) == 0 {
			return matched
		}
		set := make(map[string]struct{}, len(matched))
		for _, id := range matched {
			if !homonymSenseIDs[id] {
				set[id] = struct{}{}
			}
		}
		lower := strings.ToLower(text)
		for _, rule := range disambigRules {
			term := strings.TrimSpace(rule.Term)
			if term == "" || !containsTermNorm(norm, normalizeForMatch(term)) {
				continue
			}
			bestSlug := ""
			bestHits := 0
			for _, sense := range rule.Senses {
				hits := 0
				for _, kw := range sense.Context {
					if kw = strings.TrimSpace(kw); kw != "" && strings.Contains(lower, strings.ToLower(kw)) {
						hits++
					}
				}
				if hits > bestHits {
					bestHits = hits
					bestSlug = strings.TrimSpace(sense.Slug)
				}
			}
			if bestSlug != "" {
				bestNorm := "c_" + strings.ToLower(strings.ReplaceAll(bestSlug, " ", "_"))
				bestShort := shortConceptID(bestSlug)
				for _, id := range matched {
					if id == bestSlug || id == bestNorm || id == bestShort {
						set[id] = struct{}{}
					}
				}
			}
		}
		return sortedSet(set)
	}

	for _, section := range doc.Sections {
		if strings.TrimSpace(section.SectionID) == "" {
			continue
		}
		text := strings.Join(sectionTexts[section.SectionID], "\n")
		rec := docRecord{
			DocID:       section.SectionID,
			Kind:        kindSection,
			BookID:      book.BookID,
			BookTitle:   book.Title,
			Genre:       book.Genre,
			Tags:        indexedTags,
			Profile:     bookProfile,
			SectionID:   section.SectionID,
			PageLabel:   section.PageStart,
			SectionPath: append([]string(nil), section.HeadingPath...),
			TextSeg:     text,
			TextBi:      text,
			ConceptIDs:  conceptIDsForText(section.SectionID, text),
		}
		if err := batch.Index(rec.DocID, rec); err != nil {
			return fmt.Errorf("bleve: index section %s: %w", rec.DocID, err)
		}
	}

	indexBlock := func(block model.Block) error {
		if strings.TrimSpace(block.BlockID) == "" {
			return nil
		}
		text := blockText(block)
		var path []string
		if section, ok := sectionByID[block.SectionID]; ok {
			path = append(path, section.HeadingPath...)
		}
		rec := docRecord{
			DocID:       block.BlockID,
			Kind:        kindBlock,
			BookID:      book.BookID,
			BookTitle:   book.Title,
			Genre:       book.Genre,
			Tags:        indexedTags,
			Profile:     bookProfile,
			SectionID:   block.SectionID,
			BlockID:     block.BlockID,
			PageLabel:   block.PageLabel,
			SectionPath: path,
			TextSeg:     text,
			TextBi:      text,
			ConceptIDs:  conceptIDsForText(block.SectionID, text),
		}
		if err := batch.Index(rec.DocID, rec); err != nil {
			return fmt.Errorf("bleve: index block %s: %w", rec.DocID, err)
		}
		return nil
	}

	for _, block := range doc.Blocks {
		if err := indexBlock(block); err != nil {
			return err
		}
	}
	for _, footnote := range doc.Footnotes {
		if err := indexBlock(footnote); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if batch.Size() > 0 {
		if err := ix.idx.Batch(batch); err != nil {
			return fmt.Errorf("bleve: index batch: %w", err)
		}
	}
	return nil
}

// expandTagPrefixes expands hierarchical tags such as "历史/罗马史" into
// ["历史", "历史/罗马史"] so a parent filter matches descendants.
func expandTagPrefixes(tags []string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, raw := range model.NormalizeTags(tags) {
		parts := strings.Split(raw, "/")
		var prefix []string
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			prefix = append(prefix, part)
			tag := strings.Join(prefix, "/")
			if _, ok := seen[tag]; ok {
				continue
			}
			seen[tag] = struct{}{}
			out = append(out, tag)
		}
	}
	return out
}

func intersectBookIDs(legacy, scopeIDs []string) ([]string, bool) {
	a := model.NormalizeTags(legacy)
	b := model.NormalizeTags(scopeIDs)
	if len(a) == 0 {
		return b, false
	}
	if len(b) == 0 {
		return a, false
	}
	set := make(map[string]bool, len(b))
	for _, id := range b {
		set[id] = true
	}
	var out []string
	for _, id := range a {
		if set[id] {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil, true
	}
	return out, false
}

func blockText(block model.Block) string {
	if strings.TrimSpace(block.RawText) != "" {
		return block.RawText
	}
	return block.NormText
}

// DeleteBook removes every section, block, and footnote document belonging to bookID.
func (ix *Index) DeleteBook(ctx context.Context, bookID string) error {
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	bookQuery := bq.NewTermQuery(bookID)
	bookQuery.SetField(fieldBookID)

	const pageSize = 500
	req := blevev2.NewSearchRequestOptions(bookQuery, pageSize, 0, false)
	req.Sort = search.SortOrder{&search.SortDocID{}}
	var ids []string
	for {
		sr, err := ix.idx.SearchInContext(ctx, req)
		if err != nil {
			return fmt.Errorf("bleve: query book %s: %w", bookID, err)
		}
		for _, hit := range sr.Hits {
			ids = append(ids, hit.ID)
		}
		if len(sr.Hits) < pageSize {
			break
		}
		req.SearchAfter = []string{sr.Hits[len(sr.Hits)-1].ID}
	}
	if len(ids) == 0 {
		return nil
	}
	batch := ix.idx.NewBatch()
	for _, id := range ids {
		batch.Delete(id)
	}
	if err := ix.idx.Batch(batch); err != nil {
		return fmt.Errorf("bleve: delete book %s: %w", bookID, err)
	}
	return nil
}

// Search executes a sanitized multi-channel lexical query across text_seg, text_bi, and concept_ids.
func (ix *Index) Search(ctx context.Context, q storage.SearchQuery) ([]storage.SearchHit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var clean string
	var conceptIDs []string
	var disjuncts []bq.Query
	if q.ExactPhrase {
		clean = strings.Join(strings.Fields(strings.TrimSpace(q.Query)), " ")
		if clean != "" {
			phrase := bq.NewMatchPhraseQuery(clean)
			phrase.SetField(fieldTextSeg)
			phrase.SetBoost(3.0)
			disjuncts = append(disjuncts, phrase)

			if biQuery := exactBigramConjunction(clean); biQuery != nil {
				disjuncts = append(disjuncts, biQuery)
			}
		}
	} else {
		clean = sanitizeQuery(q.Query)
		conceptIDs = ix.resolveQueryConceptIDs(clean, q.ConceptIDs)
		if clean != "" {
			match := bq.NewMatchQuery(clean)
			match.SetField(fieldTextSeg)
			match.SetBoost(1.5)
			disjuncts = append(disjuncts, match)

			phrase := bq.NewMatchPhraseQuery(clean)
			phrase.SetField(fieldTextSeg)
			phrase.SetBoost(3.0)
			disjuncts = append(disjuncts, phrase)

			bigram := bq.NewMatchQuery(clean)
			bigram.SetField(fieldTextBi)
			bigram.SetBoost(1.0)
			disjuncts = append(disjuncts, bigram)
		}
		for _, id := range conceptIDs {
			term := bq.NewTermQuery(id)
			term.SetField(fieldConceptIDs)
			term.SetBoost(2.0)
			disjuncts = append(disjuncts, term)
		}
	}
	if len(disjuncts) == 0 {
		return []storage.SearchHit{}, nil
	}

	var base bq.Query = disjuncts[0]
	if len(disjuncts) > 1 {
		base = bq.NewDisjunctionQuery(disjuncts)
	}

	conjuncts := []bq.Query{base}
	scope := model.NormalizeScope(q.Scope)
	bookIDs, impossible := intersectBookIDs(q.BookIDs, scope.BookIDs)
	if impossible {
		return []storage.SearchHit{}, nil
	}
	if filter := fieldFilter(fieldBookID, bookIDs); filter != nil {
		conjuncts = append(conjuncts, filter)
	}
	if filter := fieldFilter(fieldGenre, q.Genres); filter != nil {
		conjuncts = append(conjuncts, filter)
	}
	for _, tag := range scope.TagsAll {
		if filter := fieldFilter(fieldTags, []string{tag}); filter != nil {
			conjuncts = append(conjuncts, filter)
		}
	}
	if filter := fieldFilter(fieldTags, scope.TagsAny); filter != nil {
		conjuncts = append(conjuncts, filter)
	}
	if filter := fieldFilter(fieldProfile, scope.Profiles); filter != nil {
		conjuncts = append(conjuncts, filter)
	}
	var mustNot []bq.Query
	for _, tag := range scope.ExcludeTags {
		if filter := fieldFilter(fieldTags, []string{tag}); filter != nil {
			mustNot = append(mustNot, filter)
		}
	}
	if len(mustNot) > 0 {
		base = bq.NewBooleanQuery(conjuncts, nil, mustNot)
	} else if len(conjuncts) > 1 {
		base = bq.NewConjunctionQuery(conjuncts)
	}

	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	fetch := limit
	if q.ExactPhrase {
		fetch = max(fetch, limit*6)
		if fetch > 1000 {
			fetch = 1000
		}
	}
	if q.MaxPerBook > 0 {
		perCap := limit * q.MaxPerBook
		if perCap < limit*4 {
			perCap = limit * 4
		}
		if perCap > fetch {
			fetch = perCap
		}
		if fetch > 1000 {
			fetch = 1000
		}
	}

	req := blevev2.NewSearchRequestOptions(base, fetch, 0, false)
	req.Fields = searchFields
	highlight := blevev2.NewHighlight()
	highlight.AddField(fieldTextSeg)
	req.Highlight = highlight

	sr, err := ix.idx.SearchInContext(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("bleve: search: %w", err)
	}

	hits := make([]storage.SearchHit, 0, minInt(limit, len(sr.Hits)))
	perBook := make(map[string]int)
	for _, match := range sr.Hits {
		if q.ExactPhrase && !containsExactPhrase(fieldString(match.Fields[fieldTextSeg]), clean) {
			continue
		}
		hit := ix.toSearchHit(match, clean)
		hit.Evidence, hit.Explain = classifyEvidence(match, q, clean, conceptIDs)
		if q.MaxPerBook > 0 && hit.BookID != "" {
			if perBook[hit.BookID] >= q.MaxPerBook {
				continue
			}
			perBook[hit.BookID]++
		}
		hits = append(hits, hit)
		if len(hits) >= limit {
			break
		}
	}
	return hits, nil
}

func (ix *Index) toSearchHit(match *search.DocumentMatch, cleanQuery string) storage.SearchHit {
	hit := storage.SearchHit{
		DocID:       match.ID,
		Kind:        fieldString(match.Fields[fieldKind]),
		BookID:      fieldString(match.Fields[fieldBookID]),
		BookTitle:   fieldString(match.Fields[fieldBookTitle]),
		SectionID:   fieldString(match.Fields[fieldSectionID]),
		BlockID:     fieldString(match.Fields[fieldBlockID]),
		PageLabel:   fieldString(match.Fields[fieldPageLabel]),
		SectionPath: fieldStrings(match.Fields[fieldSectionPath]),
		Score:       match.Score,
		Source:      sourceLexical,
	}
	if hit.DocID == "" {
		hit.DocID = fieldString(match.Fields[fieldDocID])
	}
	if hit.Kind == "" {
		if hit.BlockID != "" {
			hit.Kind = kindBlock
		} else {
			hit.Kind = kindSection
		}
	}

	snippet := ""
	if fragments := match.Fragments[fieldTextSeg]; len(fragments) > 0 {
		snippet = cleanHighlight(fragments[0])
	}
	if strings.TrimSpace(snippet) == "" {
		snippet = fallbackSnippet(fieldString(match.Fields[fieldTextSeg]), cleanQuery, 160)
	}
	hit.Snippet = snippet
	return hit
}

// classifyEvidence labels the strongest channel behind a hit and, when q.Explain is set,
// returns human-readable scoring/channel notes. Priority: exact phrase > heading match >
// concept bridge > plain BM25 lexical match.
func classifyEvidence(match *search.DocumentMatch, q storage.SearchQuery, clean string, queryConceptIDs []string) (string, []string) {
	text := fieldString(match.Fields[fieldTextSeg])
	path := fieldStrings(match.Fields[fieldSectionPath])

	phrase := clean != "" && containsExactPhrase(text, clean)

	heading := false
	var headingHit string
	if normClean := normalizeForMatch(clean); normClean != "" {
		for _, h := range path {
			if containsTermNorm(normalizeForMatch(h), normClean) {
				heading = true
				headingHit = h
				break
			}
		}
	}

	var bridged []string
	if len(queryConceptIDs) > 0 {
		want := make(map[string]struct{}, len(queryConceptIDs))
		for _, id := range queryConceptIDs {
			want[strings.ToLower(id)] = struct{}{}
		}
		for _, id := range fieldStrings(match.Fields[fieldConceptIDs]) {
			if _, ok := want[strings.ToLower(id)]; ok {
				bridged = append(bridged, id)
			}
		}
		sort.Strings(bridged)
	}

	evidence := EvidenceLexicalBM25
	switch {
	case phrase:
		evidence = EvidenceExactPhrase
	case heading:
		evidence = EvidenceHeadingMatch
	case len(bridged) > 0:
		evidence = EvidenceConceptBridge
	}
	if !q.Explain {
		return evidence, nil
	}

	notes := []string{
		"evidence=" + evidence,
		fmt.Sprintf("bleve_score=%.4f", match.Score),
	}
	if clean != "" {
		notes = append(notes, "query="+clean)
	}
	if q.ExactPhrase {
		notes = append(notes, "mode=exact_phrase (verbatim phrase required)")
	}
	if phrase {
		notes = append(notes, "text_seg contains the query phrase verbatim")
	}
	if heading {
		notes = append(notes, "section heading matches query: "+headingHit)
	}
	if len(bridged) > 0 {
		notes = append(notes, "concept_ids bridge: "+strings.Join(bridged, ","))
	} else if len(queryConceptIDs) > 0 {
		notes = append(notes, "query resolved concepts (not on this hit): "+strings.Join(queryConceptIDs, ","))
	}
	if !phrase && !heading && len(bridged) == 0 {
		notes = append(notes, "ranked by BM25 over gse segments and CJK bigrams")
	}
	if q.Expand {
		notes = append(notes, "query produced by bounded term expansion")
	}
	return evidence, notes
}

func exactBigramConjunction(clean string) bq.Query {
	tokens := (bigramTokenizer{}).Tokenize([]byte(clean))
	if len(tokens) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(tokens))
	var terms []bq.Query
	for _, tk := range tokens {
		s := string(tk.Term)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		tq := bq.NewTermQuery(s)
		tq.SetField(fieldTextBi)
		tq.SetBoost(1.5)
		terms = append(terms, tq)
	}
	switch len(terms) {
	case 0:
		return nil
	case 1:
		return terms[0]
	default:
		q := bq.NewConjunctionQuery(terms)
		q.SetBoost(1.5)
		return q
	}
}

func containsExactPhrase(text, phrase string) bool {
	normText := strings.ToLower(strings.Join(strings.Fields(text), " "))
	normPhrase := strings.ToLower(strings.Join(strings.Fields(phrase), " "))
	if normPhrase == "" {
		return false
	}
	return strings.Contains(normText, normPhrase)
}

func cleanHighlight(s string) string {
	s = strings.ReplaceAll(s, "<mark>", "")
	s = strings.ReplaceAll(s, "</mark>", "")
	return strings.TrimSpace(html.UnescapeString(s))
}

func fallbackSnippet(text, query string, maxRunes int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) <= maxRunes {
		return text
	}

	start := 0
	lowerText := strings.ToLower(text)
	terms := append([]string{query}, strings.Fields(query)...)
	for _, term := range terms {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		if idx := strings.Index(lowerText, strings.ToLower(term)); idx >= 0 {
			start = utf8.RuneCountInString(text[:idx]) - maxRunes/4
			if start < 0 {
				start = 0
			}
			break
		}
	}
	end := start + maxRunes
	if end > len(runes) {
		end = len(runes)
		start = end - maxRunes
		if start < 0 {
			start = 0
		}
	}
	out := string(runes[start:end])
	if start > 0 {
		out = "…" + out
	}
	if end < len(runes) {
		out += "…"
	}
	return out
}

func fieldFilter(field string, values []string) bq.Query {
	var queries []bq.Query
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		term := bq.NewTermQuery(value)
		term.SetField(field)
		queries = append(queries, term)
	}
	switch len(queries) {
	case 0:
		return nil
	case 1:
		return queries[0]
	default:
		return bq.NewDisjunctionQuery(queries)
	}
}

func (ix *Index) resolveQueryConceptIDs(clean string, provided []string) []string {
	ids := make(map[string]struct{})
	ix.mu.RLock()
	defer ix.mu.RUnlock()

	for _, raw := range provided {
		value := strings.ToLower(strings.TrimSpace(raw))
		if value == "" {
			continue
		}
		ids[value] = struct{}{}
		normalized := normalizeForMatch(raw)
		for _, id := range ix.aliasToIDs[normalized] {
			ids[id] = struct{}{}
		}
	}
	if clean != "" {
		normalized := normalizeForMatch(clean)
		if normalized != "" {
			for term, mapped := range ix.aliasToIDs {
				if containsTermNorm(normalized, term) {
					for _, id := range mapped {
						ids[id] = struct{}{}
					}
				}
			}
		}
	}
	return sortedSet(ids)
}

var queryParticles = []string{"为什么", "如何", "什么", "请问"}

// sanitizeQuery strips question particles, punctuation, and Bleve query-syntax characters.
// Structured Bleve queries never parse query-string syntax; stripping these characters is
// therefore strictly safer than escaping them.
func sanitizeQuery(raw string) string {
	cleaned := raw
	for _, particle := range queryParticles {
		cleaned = strings.ReplaceAll(cleaned, particle, " ")
	}
	trimEnd := func(s string) string {
		return strings.TrimRightFunc(s, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r)
		})
	}
	cleaned = trimEnd(cleaned)
	// 吗/呢 are stripped only at question endings; mid-word (e.g. 吗啡) stays intact.
	for {
		trimmed := strings.TrimSuffix(cleaned, "吗")
		trimmed = strings.TrimSuffix(trimmed, "呢")
		trimmed = trimEnd(trimmed)
		if trimmed == cleaned {
			break
		}
		cleaned = trimmed
	}
	var b strings.Builder
	space := false
	for _, r := range cleaned {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

func (ix *Index) addAliasLocked(term, id string) {
	if id == "" {
		return
	}
	term = normalizeForMatch(term)
	if term == "" {
		return
	}
	existing := ix.aliasToIDs[term]
	for _, value := range existing {
		if value == id {
			return
		}
	}
	ix.aliasToIDs[term] = append(existing, id)
}

func (ix *Index) aliasPath() string {
	return filepath.Join(ix.path, aliasFileName)
}

func (ix *Index) loadAliases() {
	data, err := os.ReadFile(ix.aliasPath())
	if err != nil {
		return
	}
	var aliases map[string][]string
	if err := json.Unmarshal(data, &aliases); err != nil {
		return
	}
	var terms []string
	for term := range aliases {
		terms = append(terms, cjkSegments(term)...)
	}
	if len(terms) > 0 {
		ix.AddTerms(terms)
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	for term, ids := range aliases {
		for _, id := range ids {
			ix.addAliasLocked(term, id)
		}
	}
}

func (ix *Index) saveAliasesLocked() {
	data, err := json.Marshal(ix.aliasToIDs)
	if err != nil {
		return
	}
	target := ix.aliasPath()
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, target)
}

type conceptEntry struct {
	ids        []string
	matchTerms []string
}

func looksLikeConceptID(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(s, "c_")
}

// normalizeForMatch lowercases text and replaces non-alphanumeric runes with spaces.
func normalizeForMatch(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	space := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

func parseConceptMap(conceptMap map[string][]string) []conceptEntry {
	if len(conceptMap) == 0 {
		return nil
	}
	keys := make([]string, 0, len(conceptMap))
	for key := range conceptMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	entries := make([]conceptEntry, 0, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		vals := conceptMap[key]
		keyIsID := looksLikeConceptID(key)
		var valIDs, valTerms []string
		for _, value := range vals {
			value = strings.TrimSpace(value)
			if value == "" {
				continue
			}
			if looksLikeConceptID(value) {
				valIDs = append(valIDs, strings.ToLower(value))
			} else {
				valTerms = append(valTerms, value)
			}
		}

		idSet := make(map[string]struct{})
		var terms []string
		switch {
		case keyIsID:
			idSet[strings.ToLower(key)] = struct{}{}
			for _, id := range valIDs {
				idSet[id] = struct{}{}
			}
			terms = append(terms, key)
			terms = append(terms, vals...)
		case len(valIDs) > 0:
			for _, id := range valIDs {
				idSet[id] = struct{}{}
			}
			terms = append(terms, key)
			terms = append(terms, valTerms...)
		default:
			// Key acts as the canonical concept token; values are its aliases.
			idSet[strings.ToLower(key)] = struct{}{}
			terms = append(terms, key)
			terms = append(terms, vals...)
		}

		ids := sortedSet(idSet)
		seenTerms := make(map[string]struct{})
		var matchTerms []string
		addTerm := func(term string) {
			normalized := normalizeForMatch(term)
			if normalized == "" {
				return
			}
			if _, ok := seenTerms[normalized]; ok {
				return
			}
			seenTerms[normalized] = struct{}{}
			matchTerms = append(matchTerms, normalized)
		}
		for _, term := range terms {
			addTerm(term)
		}
		for _, id := range ids {
			addTerm(id)
		}
		entries = append(entries, conceptEntry{ids: ids, matchTerms: matchTerms})
	}
	return entries
}

func matchesConceptEntries(normalizedText string, entries []conceptEntry) []string {
	if normalizedText == "" || len(entries) == 0 {
		return nil
	}
	ids := make(map[string]struct{})
	for _, entry := range entries {
		for _, term := range entry.matchTerms {
			if containsTermNorm(normalizedText, term) {
				for _, id := range entry.ids {
					ids[id] = struct{}{}
				}
				break
			}
		}
	}
	return sortedSet(ids)
}

func containsTermNorm(normalizedText, normalizedTerm string) bool {
	if normalizedText == "" || normalizedTerm == "" {
		return false
	}
	if !isASCIIOnly(normalizedTerm) {
		if utf8.RuneCountInString(normalizedTerm) < 2 {
			return false
		}
		return strings.Contains(normalizedText, normalizedTerm)
	}
	cursor := 0
	for {
		pos := strings.Index(normalizedText[cursor:], normalizedTerm)
		if pos < 0 {
			return false
		}
		start := cursor + pos
		end := start + len(normalizedTerm)
		beforeOK := start == 0 || !isASCIIAlnum(normalizedText[start-1])
		afterOK := end == len(normalizedText) || !isASCIIAlnum(normalizedText[end])
		if beforeOK && afterOK {
			return true
		}
		cursor = start + 1
		if cursor >= len(normalizedText) {
			return false
		}
	}
}

func isASCIIOnly(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func isASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z')
}

func sortedSet(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func fieldString(value interface{}) string {
	switch v := value.(type) {
	case string:
		return v
	case []string:
		if len(v) > 0 {
			return v[0]
		}
	case []interface{}:
		if len(v) > 0 {
			return fieldString(v[0])
		}
	}
	return ""
}

func fieldStrings(value interface{}) []string {
	switch v := value.(type) {
	case []string:
		return append([]string(nil), v...)
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case string:
		if v == "" {
			return nil
		}
		return []string{v}
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
