// Package retrieval provides shared source-grounding gates, Unicode term extraction,
// section-to-block resolution, channel coverage reporting, and multi-term interleaving
// across Search, Query, and Agent.
package retrieval

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

func isCJKRun(r rune) bool {
	return unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r)
}

// ExtractUnicodeTerms tokenizes any Unicode script: CJK runs emit overlapping bigrams
// (or single rune for length-1 runs), while all non-CJK letters (Latin, Greek, Hebrew,
// Cyrillic, accented forms) and digits emit lowercased word tokens.
func ExtractUnicodeTerms(q string) []string {
	seen := map[string]bool{}
	var terms []string
	add := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		terms = append(terms, s)
	}
	var han, word []rune
	flushWord := func() {
		if len(word) >= 2 || (len(word) == 1 && unicode.IsDigit(word[0])) {
			add(string(word))
		}
		word = word[:0]
	}
	flushHan := func() {
		if len(han) == 1 {
			add(string(han))
		} else {
			for i := 0; i+1 < len(han); i++ {
				add(string(han[i : i+2]))
			}
		}
		han = han[:0]
	}
	for _, r := range q {
		switch {
		case isCJKRun(r):
			flushWord()
			han = append(han, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			word = append(word, r)
		default:
			flushHan()
			flushWord()
		}
	}
	flushHan()
	flushWord()
	return terms
}

// SectionMatchKind classifies how a section-level hit was resolved to a concrete block.
type SectionMatchKind string

const (
	// MatchKindBlock means at least one in-section body block actually overlapped the
	// query terms and the returned block is a genuine matched body block.
	MatchKindBlock SectionMatchKind = "matched_block"
	// MatchKindSectionNav means the section hit had zero lexical overlap with any body
	// block; the returned block (normally body[0]) is only a chapter/section-level
	// navigation clue and must not be presented as a matched quotation.
	MatchKindSectionNav SectionMatchKind = "section_navigation_only"
)

// SectionBlockMatch carries structured section-hit resolution results so callers cannot
// accidentally discard whether the resolved block actually matched the query.
type SectionBlockMatch struct {
	SectionID string
	Blocks    []model.Block
	Matched   bool
	MatchKind SectionMatchKind
}

// ResolveSectionBlockMatch selects up to maxBlocks most relevant non-heading blocks
// within sectionID using within-section inverse-block-frequency weighting of query terms.
// It always preserves SectionID and distinguishes a genuine matched block
// (MatchKindBlock) from a zero-overlap navigation-only fallback (MatchKindSectionNav).
func ResolveSectionBlockMatch(ctx context.Context, meta storage.MetaStore, sectionID, rawQuestion string, maxBlocks int) SectionBlockMatch {
	res := SectionBlockMatch{
		SectionID: strings.TrimSpace(sectionID),
		MatchKind: MatchKindSectionNav,
	}
	if meta == nil || res.SectionID == "" {
		return res
	}
	if maxBlocks <= 0 {
		maxBlocks = 1
	}
	blocks, err := meta.ListSectionBlocks(ctx, res.SectionID)
	if err != nil || len(blocks) == 0 {
		return res
	}
	var body []model.Block
	for _, b := range blocks {
		if b.Kind != model.BlockHeading && strings.TrimSpace(b.RawText) != "" {
			body = append(body, b)
		}
	}
	if len(body) == 0 {
		res.Blocks = []model.Block{blocks[0]}
		return res
	}
	terms := ExtractUnicodeTerms(rawQuestion)
	if len(terms) == 0 {
		res.Blocks = []model.Block{body[0]}
		return res
	}

	lowered := make([]string, len(body))
	df := make(map[string]int, len(terms))
	for i, b := range body {
		low := strings.ToLower(b.RawText)
		lowered[i] = low
		for _, t := range terms {
			if strings.Contains(low, t) {
				df[t]++
			}
		}
	}

	n := float64(len(body))
	type scored struct {
		blk   model.Block
		score float64
		idx   int
	}
	var hits []scored
	for i, b := range body {
		low := lowered[i]
		score := 0.0
		for _, t := range terms {
			if df[t] == 0 {
				continue
			}
			if strings.Contains(low, t) {
				ibf := math.Log(1.0 + (n-float64(df[t])+0.5)/(float64(df[t])+0.5))
				if ibf < 0.25 {
					ibf = 0.25
				}
				score += ibf
			}
		}
		if score > 0 {
			hits = append(hits, scored{blk: b, score: score, idx: i})
		}
	}
	if len(hits) == 0 {
		res.Blocks = []model.Block{body[0]}
		return res
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		return hits[i].idx < hits[j].idx
	})
	limit := min(maxBlocks, len(hits))
	out := make([]model.Block, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, hits[i].blk)
	}
	res.Blocks = out
	res.Matched = true
	res.MatchKind = MatchKindBlock
	return res
}

// ResolveSectionBlocks selects up to maxBlocks most relevant non-heading blocks
// within sectionID using within-section inverse-block-frequency weighting of query terms.
// When no block matches any query term, it returns the first non-heading block with matched=false.
// Deprecated wrapper kept for backward compatibility; prefer ResolveSectionBlockMatch.
func ResolveSectionBlocks(ctx context.Context, meta storage.MetaStore, sectionID, rawQuestion string, maxBlocks int) ([]model.Block, bool) {
	match := ResolveSectionBlockMatch(ctx, meta, sectionID, rawQuestion, maxBlocks)
	return match.Blocks, match.Matched
}

// BookCoverage describes a book's actual extraction and retrieval channel status.
// Existing fields (ExtractedSections, TotalSections, IndexOnly, Channel) are preserved for
// compatibility; the orthogonal fields disclose each coverage dimension separately so
// skipped non-content sections and card-only state are never mistaken for full lexical or card coverage.
type BookCoverage struct {
	BookID            string
	Title             string
	ExtractedSections int // distinct sections that have an extracted card (raw, compatibility field)
	TotalSections     int // all parsed sections including skipped non-content sections (compatibility field)
	IndexOnly         bool
	Channel           string

	EligibleSections    int // content sections eligible for extraction/indexing (excludes skipped non-content)
	SkippedSections     int // non-content sections excluded from the eligible denominator
	ParsedSections      int // eligible sections with at least one parsed block in metadata
	LexicalIndexed      int // eligible sections available to the rebuildable lexical channel
	InterpretedSections int // eligible sections that have an extracted section card
}

// isSkippedCoverageSection reports whether a section is non-content material that must not
// count in the coverage denominator (zones, bibliography, index, TOC, copyright, etc.).
func isSkippedCoverageSection(sec model.Section) bool {
	zone := strings.ToLower(strings.TrimSpace(sec.Zone))
	if zone == "bibliography" || zone == "index" {
		return true
	}
	return model.IsNonContentSection(sec.HeadingPath, sec.Title, 0)
}

// BuildBookChannelCoverage summarizes per-book extraction counts and active retrieval channels.
// Retrieval is lexical (Bleve) plus optional section cards; card coverage is never inferred
// for books without extracted cards.
func BuildBookChannelCoverage(ctx context.Context, meta storage.MetaStore, cards []model.SectionCard, bookIDs []string, restricted bool) []BookCoverage {
	if meta == nil {
		return nil
	}
	books, err := meta.ListBooks(ctx)
	if err != nil || len(books) == 0 {
		return nil
	}
	extracted := map[string]map[string]bool{}
	for _, c := range cards {
		if c.SectionID == "" {
			continue
		}
		if extracted[c.BookID] == nil {
			extracted[c.BookID] = map[string]bool{}
		}
		extracted[c.BookID][c.SectionID] = true
	}
	wanted := map[string]bool{}
	for _, id := range bookIDs {
		if id = strings.TrimSpace(id); id != "" {
			wanted[id] = true
		}
	}
	out := make([]BookCoverage, 0, len(books))
	for _, bk := range books {
		if restricted && !wanted[bk.BookID] {
			continue
		}
		extractedSet := extracted[bk.BookID]
		extCount := len(extractedSet)
		secs, sErr := meta.ListSections(ctx, bk.BookID, bk.ActiveRevID)
		total := 0
		if sErr == nil {
			total = len(secs)
		}
		eligible, skipped, parsed, interpreted := 0, 0, 0, 0
		if sErr != nil {
			// Section enumeration failed: keep legacy counts and avoid inventing a denominator.
			interpreted = extCount
		} else {
			for _, sec := range secs {
				if isSkippedCoverageSection(sec) {
					skipped++
					continue
				}
				eligible++
				if blks, bErr := meta.ListSectionBlocks(ctx, sec.SectionID); bErr == nil && len(blks) > 0 {
					parsed++
				}
				if extractedSet[sec.SectionID] {
					interpreted++
				}
			}
		}
		// Lexical indexing is built directly from parsed canonical blocks; MetaStore has no
		// per-section lexical probe, so parsed eligible sections are the honest lexical count.
		lexicalIndexed := parsed
		channel := coverageChannel(bk.IndexOnly, total, eligible, interpreted)
		out = append(out, BookCoverage{
			BookID:              bk.BookID,
			Title:               bk.Title,
			ExtractedSections:   extCount,
			TotalSections:       total,
			IndexOnly:           bk.IndexOnly,
			Channel:             channel,
			EligibleSections:    eligible,
			SkippedSections:     skipped,
			ParsedSections:      parsed,
			LexicalIndexed:      lexicalIndexed,
			InterpretedSections: interpreted,
		})
	}
	return out
}

func coverageChannel(indexOnly bool, total, eligible, interpreted int) string {
	if indexOnly {
		return "仅词法（index_only）"
	}
	denom := eligible
	if denom == 0 {
		denom = total
	}
	switch {
	case interpreted == 0:
		return "仅词法（未构建卡片）"
	case denom > 0 && interpreted < denom:
		return fmt.Sprintf("部分卡片+全词法（卡片 %d/%d 节；抽样/未全量构建）", interpreted, denom)
	default:
		return "词法+卡片"
	}
}

// FormatCoverageSummary formats BookCoverage items into a human- and LLM-readable report.
func FormatCoverageSummary(items []BookCoverage, restricted bool) string {
	var b strings.Builder
	b.WriteString("\n## 检索覆盖范围（Coverage）\n")
	if restricted && len(items) == 0 {
		b.WriteString("- 当前筛选范围内没有匹配的书目；不能据此推断全库空白。\n")
		return b.String()
	}
	for _, it := range items {
		denom := it.EligibleSections
		if denom == 0 && it.SkippedSections == 0 {
			denom = it.TotalSections
		}
		extracted := it.InterpretedSections
		if extracted == 0 && it.ExtractedSections > 0 && it.TotalSections == 0 {
			// Section enumeration unavailable; fall back to raw card count.
			extracted = it.ExtractedSections
		}
		if denom > 0 {
			if it.SkippedSections > 0 {
				fmt.Fprintf(&b, "- 《%s》(%s): 已抽取 %d/%d 节（跳过非正文 %d 节） | 渠道：%s",
					it.Title, it.BookID, extracted, denom, it.SkippedSections, it.Channel)
			} else {
				fmt.Fprintf(&b, "- 《%s》(%s): 已抽取 %d/%d 节 | 渠道：%s",
					it.Title, it.BookID, extracted, denom, it.Channel)
			}
			b.WriteString(coverageDetailSuffix(it, denom))
		} else {
			fmt.Fprintf(&b, "- 《%s》(%s): 已抽取 %d/未知 节 | 渠道：%s",
				it.Title, it.BookID, extracted, it.Channel)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func coverageDetailSuffix(it BookCoverage, denom int) string {
	return fmt.Sprintf(" | 覆盖明细：解析 %d/%d 节 · 词法 %d/%d 节 · 卡片 %d/%d 节", it.ParsedSections, denom, it.LexicalIndexed, denom, it.InterpretedSections, denom)
}

// ContiguousHeadingSections returns sectionID along with up to one preceding and one
// following adjacent section that share the exact same HeadingPath (handling length-split chapters).
func ContiguousHeadingSections(ctx context.Context, meta storage.MetaStore, bookID, revID, sectionID string) ([]model.Section, error) {
	if meta == nil || strings.TrimSpace(sectionID) == "" {
		return nil, nil
	}
	if strings.TrimSpace(bookID) == "" {
		sec, err := meta.GetSection(ctx, sectionID)
		if err != nil || sec == nil {
			return nil, err
		}
		bookID = sec.BookID
		if revID == "" {
			revID = sec.RevisionID
		}
	}
	secs, err := meta.ListSections(ctx, bookID, revID)
	if err != nil || len(secs) == 0 {
		sec, sErr := meta.GetSection(ctx, sectionID)
		if sErr != nil || sec == nil {
			return nil, sErr
		}
		return []model.Section{*sec}, nil
	}
	idx := -1
	for i := range secs {
		if secs[i].SectionID == sectionID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, nil
	}
	target := secs[idx]
	start, end := idx, idx
	if idx > 0 && len(target.HeadingPath) > 0 && slices.Equal(secs[idx-1].HeadingPath, target.HeadingPath) {
		start = idx - 1
	}
	if idx+1 < len(secs) && len(target.HeadingPath) > 0 && slices.Equal(secs[idx+1].HeadingPath, target.HeadingPath) {
		end = idx + 1
	}
	return secs[start : end+1], nil
}

var (
	contrastMarkers = []string{
		"然而", "但是", "谬误", "反驳", "相反", "并非如此", "实则", "不过", "错误",
		"however", "reject", "fallacy", "mistake", "on the contrary", "nevertheless", "refute",
	}
	anaphorMarkers = []string{
		"上述说法", "这种推论", "前述观点", "此说", "这一看法", "这种看法",
		"this view", "such a claim", "that argument", "above claim",
	}
)

// SelectArgumentBlocks selects up to maxBlocks complementary blocks (primary match +
// rebuttal/qualification/footnote) across contiguous same-heading sections, and reports
// whether an unresolved long-distance anaphor was detected.
func SelectArgumentBlocks(ctx context.Context, meta storage.MetaStore, sections []model.Section, rawQuestion string, maxBlocks int) ([]model.Block, bool) {
	if meta == nil || len(sections) == 0 {
		return nil, false
	}
	if maxBlocks <= 0 {
		maxBlocks = 2
	}
	var body []model.Block
	verifiedRebuttalBlocks := map[string]bool{}
	for _, sec := range sections {
		blks, err := meta.ListSectionBlocks(ctx, sec.SectionID)
		if err == nil {
			for _, b := range blks {
				if b.Kind != model.BlockHeading && strings.TrimSpace(b.RawText) != "" {
					body = append(body, b)
				}
			}
		}
		if claims, cErr := meta.ListClaimsBySection(ctx, sec.SectionID); cErr == nil {
			for _, cl := range claims {
				if cl.AnchorStatus == string(model.AnchorActive) &&
					(cl.AuthorStance == string(model.StanceRefute) || cl.AuthorStance == string(model.StanceIronic) || cl.AuthorStance == string(model.StanceReport)) &&
					cl.AnchorID != "" {
					if a, aErr := meta.GetAnchor(ctx, cl.AnchorID); aErr == nil && a != nil && a.BlockID != "" {
						verifiedRebuttalBlocks[a.BlockID] = true
					}
				}
			}
		}
	}
	if len(body) == 0 {
		return nil, false
	}

	qTerms := ExtractUnicodeTerms(rawQuestion)
	df := make(map[string]int, len(qTerms))
	lowered := make([]string, len(body))
	for i, b := range body {
		low := strings.ToLower(b.RawText)
		lowered[i] = low
		for _, t := range qTerms {
			if strings.Contains(low, t) {
				df[t]++
			}
		}
	}
	n := float64(len(body))
	bestIdx := 0
	bestScore := -1.0
	for i := range body {
		low := lowered[i]
		score := 0.0
		for _, t := range qTerms {
			if df[t] > 0 && strings.Contains(low, t) {
				ibf := math.Log(1.0 + (n-float64(df[t])+0.5)/(float64(df[t])+0.5))
				if ibf < 0.25 {
					ibf = 0.25
				}
				score += ibf
			}
		}
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}

	primary := body[bestIdx]
	selected := []model.Block{primary}
	if maxBlocks == 1 {
		return selected, false
	}

	primaryTerms := ExtractUnicodeTerms(primary.RawText)
	hasSharedTerm := func(low string) bool {
		for _, t := range qTerms {
			if strings.Contains(low, t) {
				return true
			}
		}
		for _, t := range primaryTerms {
			if len([]rune(t)) >= 2 && strings.Contains(low, t) {
				return true
			}
		}
		return false
	}
	hasMarker := func(low string, markers []string) bool {
		for _, m := range markers {
			if strings.Contains(low, m) {
				return true
			}
		}
		return false
	}

	hasUnresolvedAnaphor := false
	primaryIsContrast := hasMarker(lowered[bestIdx], contrastMarkers)
	for i, b := range body {
		if b.BlockID == primary.BlockID {
			continue
		}
		low := lowered[i]
		isContrast := hasMarker(low, contrastMarkers)
		isAnaphor := hasMarker(low, anaphorMarkers)
		pickedThis := false
		if len(selected) < maxBlocks && (verifiedRebuttalBlocks[b.BlockID] ||
			(isContrast && (hasSharedTerm(low) || isAnaphor)) ||
			(primaryIsContrast && i < bestIdx && hasSharedTerm(low))) {
			selected = append(selected, b)
			pickedThis = true
		}
		if isAnaphor && !pickedThis {
			hasUnresolvedAnaphor = true
		}
	}
	return selected, hasUnresolvedAnaphor
}

// InterleavedMultiTermSearch runs independent Bleve queries per term, excludes
// already-read block IDs when excludeBlockIDs is non-nil, and round-robin
// interleaves results so high-frequency terms cannot crowd out rare proper nouns.
func InterleavedMultiTermSearch(ctx context.Context, lex storage.LexicalIndex, base storage.SearchQuery, terms []string, excludeBlockIDs map[string]bool, limit int) ([]storage.SearchHit, error) {
	if lex == nil {
		return nil, errors.New("lexical index unavailable")
	}
	if limit <= 0 {
		limit = 8
	}
	var cleanTerms []string
	seenTerm := map[string]bool{}
	for _, t := range terms {
		t = strings.TrimSpace(t)
		if t == "" || seenTerm[t] {
			continue
		}
		seenTerm[t] = true
		cleanTerms = append(cleanTerms, t)
		if len(cleanTerms) >= 12 {
			break
		}
	}
	if len(cleanTerms) == 0 {
		return nil, nil
	}
	perTermLimit := max(limit, 8)
	lists := make([][]storage.SearchHit, len(cleanTerms))
	for i, t := range cleanTerms {
		q := base
		q.Query = t
		q.Limit = perTermLimit
		hits, err := lex.Search(ctx, q)
		if err != nil {
			return nil, err
		}
		lists[i] = hits
	}

	out := make([]storage.SearchHit, 0, limit)
	seenID := map[string]bool{}
	for rank := 0; len(out) < limit; rank++ {
		progressed := false
		for i, list := range lists {
			if rank >= len(list) {
				continue
			}
			progressed = true
			h := list[rank]
			key := h.BlockID
			if key == "" {
				key = h.DocID
			}
			if key == "" || seenID[key] {
				continue
			}
			if excludeBlockIDs != nil && excludeBlockIDs[key] {
				continue
			}
			seenID[key] = true
			h.MatchedTerm = cleanTerms[i]
			out = append(out, h)
			if len(out) >= limit {
				break
			}
		}
		if !progressed {
			break
		}
	}
	return out, nil
}
