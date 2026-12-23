package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

// Phase 2 conditional experiment primitives (default OFF). Every entry point
// here is a zero-cost no-op unless the corresponding ExperimentsConfig flag is
// explicitly enabled.

const (
	PassageStreamBody     = "body"
	PassageStreamFootnote = "footnote"

	PassagePrefixNone                = "none"
	PassagePrefixDeterministicHeader = "deterministic_header"
	PassagePrefixLLMContext          = "llm_context"

	defaultPassageMaxRunes = 1200
)

// PassageWindow is a deterministic owned span over one canonical block.
//
// Owned spans [RawStart, RawEnd) partition every eligible block without
// duplication. Overlap between neighboring chunks of the same block is carried
// only as PrevOverlap/NextOverlap adjacency metadata (the neighboring window
// ID), never as duplicated owned text.
type PassageWindow struct {
	WindowID    string `json:"window_id"`
	BookID      string `json:"book_id"`
	RevisionID  string `json:"revision_id"`
	SectionID   string `json:"section_id"`
	Stream      string `json:"stream"` // body | footnote
	Zone        string `json:"zone,omitempty"`
	Contributor string `json:"contributor,omitempty"`
	BlockID     string `json:"block_id"`
	RawStart    int    `json:"raw_start"`
	RawEnd      int    `json:"raw_end"`
	RawText     string `json:"raw_text"`
	PrevOverlap string `json:"prev_overlap,omitempty"`
	NextOverlap string `json:"next_overlap,omitempty"`
	Prefix      string `json:"prefix,omitempty"`
	PrefixMode  string `json:"prefix_mode"`
	InputHash   string `json:"input_hash"`
}

// EmbedText is the ONLY text intended for vectorization. A generated context
// prefix may appear here (and in build/reading/*/passages.jsonl), never in the
// verbatim surfaces below.
func (w PassageWindow) EmbedText() string {
	if w.Prefix == "" {
		return w.RawText
	}
	return w.Prefix + "\n" + w.RawText
}

// LexicalSearchText returns verbatim source text only. Generated prefixes must
// never enter lexical search or anchor whitelists.
func (w PassageWindow) LexicalSearchText() string { return w.RawText }

// CitationText returns verbatim source text only. Generated prefixes must
// never enter citations.
func (w PassageWindow) CitationText() string { return w.RawText }

// PassageWindowOptions controls deterministic passage splitting and the
// optional prefix ablation mode.
type PassageWindowOptions struct {
	// MaxRunes bounds each owned window chunk (default 1200 runes).
	MaxRunes int
	// PrefixMode is "none" | "deterministic_header" | "llm_context".
	PrefixMode string
	// PrefixGenerator is required for "llm_context"; this helper performs no
	// network calls itself.
	PrefixGenerator func(ctx context.Context, w PassageWindow) (string, error)
	// Context is forwarded to PrefixGenerator; defaults to context.Background().
	Context context.Context
}

// PropositionVectorInput is the deterministic vectorization input for one
// atomic proposition/definition unit.
type PropositionVectorInput struct {
	UnitID     string `json:"unit_id"`
	BookID     string `json:"book_id"`
	RevisionID string `json:"revision_id"`
	SectionID  string `json:"section_id"`
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	EmbedText  string `json:"embed_text"`
	InputHash  string `json:"input_hash"`
}

// MaybeBuildPassageWindows is the gated entry point. When
// cfg.PassageWindowVectors is false it returns (nil, nil) immediately without
// inspecting the document or allocating windows.
func MaybeBuildPassageWindows(cfg model.ExperimentsConfig, doc *model.CanonicalDocument, opts PassageWindowOptions) ([]PassageWindow, error) {
	if !cfg.PassageWindowVectors {
		return nil, nil
	}
	if opts.PrefixMode == "" {
		opts.PrefixMode = cfg.PassagePrefixMode
	}
	if opts.PrefixMode == "" {
		opts.PrefixMode = PassagePrefixNone
	}
	return BuildPassageWindows(doc, opts)
}

// BuildPassageWindows deterministically splits eligible blocks into owned
// windows. Boundaries never cross heading, zone, contributor, or
// body/footnote stream boundaries: each window belongs to a single block (and
// therefore a single section). Oversized blocks are split on UTF-8 rune
// boundaries only.
func BuildPassageWindows(doc *model.CanonicalDocument, opts PassageWindowOptions) ([]PassageWindow, error) {
	if doc == nil {
		return nil, errors.New("passage windows: nil canonical document")
	}
	mode := opts.PrefixMode
	if mode == "" {
		mode = PassagePrefixNone
	}
	switch mode {
	case PassagePrefixNone, PassagePrefixDeterministicHeader, PassagePrefixLLMContext:
	default:
		return nil, fmt.Errorf("passage windows: unsupported prefix mode %q", mode)
	}
	if mode == PassagePrefixLLMContext && opts.PrefixGenerator == nil {
		return nil, errors.New("passage windows: llm_context prefix mode requires PrefixGenerator")
	}
	maxRunes := opts.MaxRunes
	if maxRunes <= 0 {
		maxRunes = defaultPassageMaxRunes
	}
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}

	sections := make(map[string]model.Section, len(doc.Sections))
	for _, sec := range doc.Sections {
		sections[sec.SectionID] = sec
	}
	coverage := coverageByBlockID(doc)

	bookID := doc.Book.BookID
	revID := doc.Revision.RevisionID
	if revID == "" {
		revID = doc.Book.ActiveRevID
	}

	var windows []PassageWindow
	appendBlock := func(b model.Block, stream string) error {
		if !blockEligibleForPassages(b, stream, coverage) {
			return nil
		}
		sec := sections[b.SectionID]
		zone := sec.Zone
		contributor := sec.Contributor
		if contributor == "" {
			contributor = doc.Book.Author
		}
		spans := splitBlockRuneSpans(b.RawText, maxRunes)
		blockWindows := make([]PassageWindow, 0, len(spans))
		for _, sp := range spans {
			raw := b.RawText[sp[0]:sp[1]]
			w := PassageWindow{
				WindowID:    model.MintPersistentID("pw", bookID, revID, b.BlockID, fmt.Sprintf("%d", sp[0]), fmt.Sprintf("%d", sp[1])),
				BookID:      bookID,
				RevisionID:  revID,
				SectionID:   b.SectionID,
				Stream:      stream,
				Zone:        zone,
				Contributor: contributor,
				BlockID:     b.BlockID,
				RawStart:    sp[0],
				RawEnd:      sp[1],
				RawText:     raw,
				PrefixMode:  mode,
			}
			blockWindows = append(blockWindows, w)
		}
		for i := 1; i < len(blockWindows); i++ {
			blockWindows[i].PrevOverlap = blockWindows[i-1].WindowID
			blockWindows[i-1].NextOverlap = blockWindows[i].WindowID
		}
		for i := range blockWindows {
			w := &blockWindows[i]
			switch mode {
			case PassagePrefixDeterministicHeader:
				w.Prefix = deterministicHeader(doc.Book.Title, sec, zone, contributor)
			case PassagePrefixLLMContext:
				prefix, err := opts.PrefixGenerator(ctx, *w)
				if err != nil {
					return fmt.Errorf("passage windows: prefix generator failed for %s: %w", w.WindowID, err)
				}
				w.Prefix = prefix
			}
			w.InputHash = hashPassageInput(w.EmbedText())
		}
		windows = append(windows, blockWindows...)
		return nil
	}

	for _, b := range doc.Blocks {
		if err := appendBlock(b, PassageStreamBody); err != nil {
			return nil, err
		}
	}
	for _, b := range doc.Footnotes {
		if err := appendBlock(b, PassageStreamFootnote); err != nil {
			return nil, err
		}
	}
	return windows, nil
}

// VerifyUnionCoverage asserts that for every eligible content block and
// footnote, the owned spans [RawStart, RawEnd) of windows partition
// [0, len(RawText)) exactly: zero gaps, zero overlaps, no invalid offsets,
// and no cross-stream or cross-section windows.
func VerifyUnionCoverage(doc *model.CanonicalDocument, windows []PassageWindow) error {
	if doc == nil {
		return errors.New("passage coverage: nil canonical document")
	}
	coverage := coverageByBlockID(doc)
	type blockInfo struct {
		block  model.Block
		stream string
	}
	blocks := make(map[string]blockInfo, len(doc.Blocks)+len(doc.Footnotes))
	eligible := make(map[string]bool, len(doc.Blocks)+len(doc.Footnotes))
	add := func(b model.Block, stream string) {
		if b.BlockID == "" {
			return
		}
		blocks[b.BlockID] = blockInfo{block: b, stream: stream}
		if blockEligibleForPassages(b, stream, coverage) {
			eligible[b.BlockID] = true
		}
	}
	for _, b := range doc.Blocks {
		add(b, PassageStreamBody)
	}
	for _, b := range doc.Footnotes {
		add(b, PassageStreamFootnote)
	}

	seenWindowIDs := make(map[string]bool, len(windows))
	byBlock := make(map[string][]PassageWindow)
	for _, w := range windows {
		if w.WindowID == "" {
			return errors.New("passage coverage: window with empty WindowID")
		}
		if seenWindowIDs[w.WindowID] {
			return fmt.Errorf("passage coverage: duplicate window id %q", w.WindowID)
		}
		seenWindowIDs[w.WindowID] = true
		if w.BlockID == "" {
			return fmt.Errorf("passage coverage: window %q has empty block id", w.WindowID)
		}
		info, ok := blocks[w.BlockID]
		if !ok {
			return fmt.Errorf("passage coverage: window %q references unknown block %q", w.WindowID, w.BlockID)
		}
		if !eligible[w.BlockID] {
			return fmt.Errorf("passage coverage: window %q covers ineligible block %q", w.WindowID, w.BlockID)
		}
		if w.Stream != info.stream {
			return fmt.Errorf("passage coverage: window %q stream %q does not match block %q stream %q", w.WindowID, w.Stream, w.BlockID, info.stream)
		}
		if w.SectionID != info.block.SectionID {
			return fmt.Errorf("passage coverage: window %q section %q does not match block %q section %q", w.WindowID, w.SectionID, w.BlockID, info.block.SectionID)
		}
		if doc.Book.BookID != "" && w.BookID != doc.Book.BookID {
			return fmt.Errorf("passage coverage: window %q book %q does not match document book %q", w.WindowID, w.BookID, doc.Book.BookID)
		}
		if doc.Revision.RevisionID != "" && w.RevisionID != doc.Revision.RevisionID {
			return fmt.Errorf("passage coverage: window %q revision %q does not match document revision %q", w.WindowID, w.RevisionID, doc.Revision.RevisionID)
		}
		rawLen := len(info.block.RawText)
		if w.RawStart < 0 || w.RawEnd <= w.RawStart || w.RawEnd > rawLen {
			return fmt.Errorf("passage coverage: window %q has invalid range [%d,%d) for block %q of length %d", w.WindowID, w.RawStart, w.RawEnd, w.BlockID, rawLen)
		}
		if w.RawText != info.block.RawText[w.RawStart:w.RawEnd] {
			return fmt.Errorf("passage coverage: window %q RawText does not match block %q raw slice [%d,%d)", w.WindowID, w.BlockID, w.RawStart, w.RawEnd)
		}
		if !utf8.ValidString(w.RawText) {
			return fmt.Errorf("passage coverage: window %q RawText is not valid UTF-8", w.WindowID)
		}
		byBlock[w.BlockID] = append(byBlock[w.BlockID], w)
	}

	for blockID := range eligible {
		info := blocks[blockID]
		rawLen := len(info.block.RawText)
		chunks := byBlock[blockID]
		sort.Slice(chunks, func(i, j int) bool {
			if chunks[i].RawStart != chunks[j].RawStart {
				return chunks[i].RawStart < chunks[j].RawStart
			}
			return chunks[i].RawEnd < chunks[j].RawEnd
		})
		cursor := 0
		for _, w := range chunks {
			if w.RawStart > cursor {
				return fmt.Errorf("passage coverage: gap [%d,%d) in block %q", cursor, w.RawStart, blockID)
			}
			if w.RawStart < cursor {
				return fmt.Errorf("passage coverage: overlapping ownership at offset %d in block %q", w.RawStart, blockID)
			}
			if w.RawEnd <= cursor {
				return fmt.Errorf("passage coverage: non-advancing window %q in block %q", w.WindowID, blockID)
			}
			cursor = w.RawEnd
		}
		if cursor > rawLen {
			return fmt.Errorf("passage coverage: block %q covered past end (%d > %d)", blockID, cursor, rawLen)
		}
		if cursor != rawLen {
			return fmt.Errorf("passage coverage: gap [%d,%d) at tail of block %q", cursor, rawLen, blockID)
		}
	}
	return nil
}

// SavePassagesJSONL writes the windows to
// <lib.Root>/build/reading/<book_id>/<rev_id>/passages.jsonl. This artifact is
// the isolated home of LLM context prefixes used for vector input.
func SavePassagesJSONL(lib *library.Library, bookID, revID string, windows []PassageWindow) error {
	if lib == nil || strings.TrimSpace(lib.Root) == "" {
		return errors.New("passages: nil library")
	}
	if err := validatePathSegment("book_id", bookID); err != nil {
		return err
	}
	if err := validatePathSegment("rev_id", revID); err != nil {
		return err
	}
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for i := range windows {
		if err := enc.Encode(windows[i]); err != nil {
			return fmt.Errorf("passages: encode window %d: %w", i, err)
		}
	}
	return writeAtomic(PassagesJSONLPath(lib, bookID, revID), []byte(buf.String()))
}

// PassagesJSONLPath returns the isolated reading artifact path for a book
// revision.
func PassagesJSONLPath(lib *library.Library, bookID, revID string) string {
	return filepath.Join(lib.Root, "build", "reading", bookID, revID, "passages.jsonl")
}

// FuseWindowHitsByBlock deduplicates multi-window / multi-proposition hits that
// resolve to the same (BookID, BlockID) within each list before applying RRF
// fusion across lists. Hits without a BlockID fall back to SectionID/DocID so
// unrelated entries never collapse together.
func FuseWindowHitsByBlock(lists [][]storage.SearchHit, rrfK, limit int) []storage.SearchHit {
	if len(lists) == 0 {
		return nil
	}
	if rrfK <= 0 {
		rrfK = 60
	}
	type aggregate struct {
		hit       storage.SearchHit
		bestRaw   float64
		fused     float64
		listCount int
	}
	agg := map[string]*aggregate{}
	order := []string{}

	for _, list := range lists {
		if len(list) == 0 {
			continue
		}
		type dedupEntry struct {
			key string
			hit storage.SearchHit
		}
		seen := map[string]int{}
		var deduped []dedupEntry
		for _, h := range list {
			key := windowHitKey(h)
			if idx, ok := seen[key]; ok {
				if h.Score > deduped[idx].hit.Score {
					deduped[idx].hit = h
				}
				continue
			}
			seen[key] = len(deduped)
			deduped = append(deduped, dedupEntry{key: key, hit: h})
		}
		for rank, entry := range deduped {
			h := entry.hit
			inc := 1.0 / float64(rrfK+rank+1)
			a, ok := agg[entry.key]
			if !ok {
				a = &aggregate{hit: h, bestRaw: h.Score}
				agg[entry.key] = a
				order = append(order, entry.key)
			} else if h.Score > a.bestRaw {
				a.hit = h
				a.bestRaw = h.Score
			}
			a.fused += inc
			a.listCount++
		}
	}
	if len(order) == 0 {
		return nil
	}
	out := make([]storage.SearchHit, 0, len(order))
	for _, key := range order {
		a := agg[key]
		hit := a.hit
		hit.Score = a.fused
		if a.listCount > 1 {
			hit.Source = "hybrid"
		} else if hit.Source == "" {
			hit.Source = "window_hybrid"
		}
		out = append(out, hit)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if out[i].BookID != out[j].BookID {
			return out[i].BookID < out[j].BookID
		}
		if out[i].BlockID != out[j].BlockID {
			return out[i].BlockID < out[j].BlockID
		}
		if out[i].SectionID != out[j].SectionID {
			return out[i].SectionID < out[j].SectionID
		}
		return out[i].DocID < out[j].DocID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// BuildPropositionEmbedInputs builds deterministic vectorization inputs for
// atomic proposition/definition evidence units. When cfg.PropositionVectors is
// false it returns nil immediately without inspecting units.
func BuildPropositionEmbedInputs(cfg model.ExperimentsConfig, bookTitle string, units []model.EvidenceUnit) []PropositionVectorInput {
	if !cfg.PropositionVectors {
		return nil
	}
	out := make([]PropositionVectorInput, 0, len(units))
	for _, u := range units {
		if !propositionEligibleKind(u.Kind) {
			continue
		}
		text := strings.TrimSpace(u.Statement)
		if text == "" {
			continue
		}
		embed := fmt.Sprintf("[%s | %s | %s]\n%s", bookTitle, u.Kind, u.SectionID, text)
		out = append(out, PropositionVectorInput{
			UnitID:     u.ID,
			BookID:     u.BookID,
			RevisionID: u.RevisionID,
			SectionID:  u.SectionID,
			Kind:       u.Kind,
			Text:       text,
			EmbedText:  embed,
			InputHash:  hashPassageInput(embed),
		})
	}
	return out
}

func propositionEligibleKind(kind string) bool {
	switch kind {
	case "definition", "claim", "premise", "rule", "counterargument":
		return true
	}
	return false
}

func windowHitKey(h storage.SearchHit) string {
	if h.BlockID != "" {
		return h.BookID + "\x00block\x00" + h.BlockID
	}
	if h.SectionID != "" {
		return h.BookID + "\x00section\x00" + h.SectionID
	}
	return h.BookID + "\x00doc\x00" + h.DocID
}

func coverageByBlockID(doc *model.CanonicalDocument) map[string]model.BlockCoverageEntry {
	if doc == nil || len(doc.Coverage) == 0 {
		return nil
	}
	m := make(map[string]model.BlockCoverageEntry, len(doc.Coverage))
	for _, c := range doc.Coverage {
		if c.BlockID != "" {
			m[c.BlockID] = c
		}
	}
	return m
}

// blockEligibleForPassages is the single deterministic eligibility rule shared
// by BuildPassageWindows and VerifyUnionCoverage. When coverage metadata is
// present, only disposition "content" blocks are eligible. Without coverage,
// non-empty non-heading body blocks and non-empty footnotes are eligible.
func blockEligibleForPassages(b model.Block, stream string, coverage map[string]model.BlockCoverageEntry) bool {
	if b.BlockID == "" || strings.TrimSpace(b.RawText) == "" {
		return false
	}
	if len(coverage) > 0 {
		c, ok := coverage[b.BlockID]
		if !ok {
			return false
		}
		if c.Disposition != "content" {
			return false
		}
		if c.Stream != "" && c.Stream != stream {
			return false
		}
		return true
	}
	if stream == PassageStreamFootnote {
		return true
	}
	return b.Kind != model.BlockHeading
}

// splitBlockRuneSpans partitions text into byte spans [start,end) that cover
// [0,len(text)) exactly. Every boundary falls on a valid UTF-8 rune boundary;
// oversized blocks are split near whitespace/sentence punctuation when possible.
func splitBlockRuneSpans(text string, maxRunes int) [][2]int {
	if maxRunes <= 0 {
		maxRunes = defaultPassageMaxRunes
	}
	if text == "" {
		return nil
	}
	offsets := make([]int, 0, len(text)+1)
	for i := range text {
		offsets = append(offsets, i)
	}
	offsets = append(offsets, len(text))
	runes := len(offsets) - 1
	if runes == 0 {
		return nil
	}
	if runes <= maxRunes {
		return [][2]int{{0, len(text)}}
	}
	rs := []rune(text)
	var spans [][2]int
	start := 0
	for start < runes {
		end := start + maxRunes
		if end > runes {
			end = runes
		}
		if end < runes {
			minCut := start + (maxRunes*3)/4
			if minCut <= start {
				minCut = start + 1
			}
			for i := end - 1; i >= minCut; i-- {
				r := rs[i]
				if unicode.IsSpace(r) || isPassageBreakPunct(r) {
					end = i + 1
					break
				}
			}
			if end <= start {
				end = start + maxRunes
				if end > runes {
					end = runes
				}
			}
		}
		spans = append(spans, [2]int{offsets[start], offsets[end]})
		start = end
	}
	return spans
}

func isPassageBreakPunct(r rune) bool {
	switch r {
	case '。', '！', '？', '；', '.', '!', '?', ';', '，', ',':
		return true
	}
	return false
}

func deterministicHeader(bookTitle string, sec model.Section, zone, contributor string) string {
	headingPath := sec.HeadingPath
	if len(headingPath) == 0 && sec.Title != "" {
		headingPath = []string{sec.Title}
	}
	return fmt.Sprintf("[%s | %s | %s | %s]", bookTitle, strings.Join(headingPath, " > "), zone, contributor)
}

func hashPassageInput(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func validatePathSegment(field, value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("passages: empty %s", field)
	}
	if value == "." || value == ".." || strings.ContainsAny(value, `/\`) || filepath.Base(value) != value {
		return fmt.Errorf("passages: invalid %s %q", field, value)
	}
	return nil
}
