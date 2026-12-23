package anchor

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/model"
)

const (
	tier2MinSimilarity = 0.85
	tier3MinJaccard    = 0.70
	seedRunes          = 8
	bracketSeedRunes   = 12
)

type MigrateOptions struct {
	AmbiguityToNeedsReview bool
}

// MigrationStats partitions Total into ReboundTier1 (active), NeedsReview
// and Orphaned. ReboundTier2 and ReboundTier3 are subsets of NeedsReview.
type MigrationStats struct {
	Total        int `json:"total"`
	ReboundTier1 int `json:"rebound_tier1"`
	ReboundTier2 int `json:"rebound_tier2"`
	ReboundTier3 int `json:"rebound_tier3"`
	NeedsReview  int `json:"needs_review"`
	Orphaned     int `json:"orphaned"`
}

// MigrateAnchors rebinds anchors from an old revision onto newDoc using
// cascading exact, fuzzy, and trigram-Jaccard tiers. Anchors that cannot clear
// the minimum threshold are marked orphaned and keep their original quote.
func MigrateAnchors(oldAnchors []model.Anchor, newDoc *model.CanonicalDocument) (migrated []model.Anchor, stats MigrationStats) {
	return MigrateAnchorsWithOptions(oldAnchors, newDoc, MigrateOptions{})
}

// MigrateAnchorsWithOptions can require review for equally supported exact matches.
func MigrateAnchorsWithOptions(oldAnchors []model.Anchor, newDoc *model.CanonicalDocument, opts MigrateOptions) (migrated []model.Anchor, stats MigrationStats) {
	stats.Total = len(oldAnchors)
	migrated = make([]model.Anchor, 0, len(oldAnchors))
	mc := newMigrateContext(newDoc)
	revID := ""
	if newDoc != nil {
		revID = newDoc.Revision.RevisionID
	}
	for _, old := range oldAnchors {
		if cand, tier := mc.find(old); cand != nil {
			a := old
			a.RevisionID = revID
			next := attributionSnapshot(mc.sections[cand.sectionID], *mc.blocks[cand.blockIdx].block)
			// A later rebind must not clear a pending attribution review.
			if old.Attribution != nil && !old.Attribution.Equal(*next) {
				a.AttributionDrift = true
				a.AttributionDriftNote = fmt.Sprintf("归属变化：%+v → %+v", *old.Attribution, *next)
			}
			ambiguous := opts.AmbiguityToNeedsReview && cand.ambiguous
			if tier == 1 && cand.exact == old.Exact && !ambiguous {
				a.Attribution = next
				a.SectionID = cand.sectionID
				a.BlockID = cand.blockID
				a.SectionPath = cand.sectionPath
				a.PageLabel = cand.pageLabel
				a.NormOffsetHint = cand.normOffset
				a.Exact = cand.exact
				a.Prefix = cand.prefix
				a.Suffix = cand.suffix
				a.Status = model.AnchorActive
				a.CandidateBlockID = ""
				a.CandidateExact = ""
				a.CandidatePrefix = ""
				a.CandidateSuffix = ""
				a.MigrationNote = ""
				migrated = append(migrated, a)
				stats.ReboundTier1++
				continue
			}
			// Tier 1 normalized drift (raw text differs) or Tier 2/3 text drift:
			// never overwrite original Exact or silently mark active.
			a.Status = model.AnchorNeedsReview
			a.CandidateBlockID = cand.blockID
			a.CandidateExact = cand.exact
			a.CandidatePrefix = cand.prefix
			a.CandidateSuffix = cand.suffix
			if ambiguous {
				a.MigrationNote = "ambiguous multiple exact matches"
			} else if tier == 1 {
				a.MigrationNote = "tier1 normalized drift (raw text differs)"
			} else {
				a.MigrationNote = fmt.Sprintf("tier%d candidate (score=%.2f)", tier, cand.score)
			}
			migrated = append(migrated, a)
			stats.NeedsReview++
			switch tier {
			case 2:
				stats.ReboundTier2++
			case 3:
				stats.ReboundTier3++
			}
			continue
		}
		old.Status = model.AnchorOrphaned
		migrated = append(migrated, old)
		stats.Orphaned++
	}
	return migrated, stats
}

type migrateBlock struct {
	index int
	block *model.Block
	norm  string
	runes []rune
	spans []model.Span
}

type migrateContext struct {
	blocks          []migrateBlock
	sections        map[string]model.Section
	sectionText     map[string]string
	blockNormOffset []int
}

func newMigrateContext(doc *model.CanonicalDocument) *migrateContext {
	mc := &migrateContext{
		sections:    map[string]model.Section{},
		sectionText: map[string]string{},
	}
	if doc == nil {
		return mc
	}
	for _, s := range doc.Sections {
		mc.sections[s.SectionID] = s
	}
	appendBlock := func(b *model.Block) {
		norm, spans := b.NormText, b.NormToRaw
		if norm == "" {
			norm, spans = Normalize(b.RawText)
		} else if len(spans) == 0 {
			if n, sp := Normalize(b.RawText); n == norm {
				spans = sp
			}
		}
		mc.blocks = append(mc.blocks, migrateBlock{
			index: len(mc.blocks), block: b, norm: norm, runes: []rune(norm), spans: spans,
		})
	}
	for i := range doc.Blocks {
		appendBlock(&doc.Blocks[i])
	}
	for i := range doc.Footnotes {
		appendBlock(&doc.Footnotes[i])
	}
	builders := map[string]*strings.Builder{}
	for i := range mc.blocks {
		nb := &mc.blocks[i]
		sid := nb.block.SectionID
		sb := builders[sid]
		if sb == nil {
			sb = &strings.Builder{}
			builders[sid] = sb
		}
		mc.blockNormOffset = append(mc.blockNormOffset, sb.Len())
		sb.WriteString(nb.norm)
	}
	for sid, sb := range builders {
		mc.sectionText[sid] = sb.String()
	}
	return mc
}

type matchContext struct {
	sectionID   string
	blockID     string
	sectionPath []string
	pageLabel   string
	offset      int
	prefix      string
	suffix      string
}

type reboundCandidate struct {
	ambiguous    bool
	blockIdx     int
	start        int
	end          int
	score        float64
	contextScore float64
	offsetDist   int
	exact        string
	prefix       string
	suffix       string
	sectionID    string
	blockID      string
	sectionPath  []string
	pageLabel    string
	normOffset   int
}

func (mc *migrateContext) find(old model.Anchor) (*reboundCandidate, int) {
	if len(mc.blocks) == 0 {
		return nil, 0
	}
	q, _ := Normalize(old.Exact)
	qRunes := []rune(q)
	if len(qRunes) == 0 {
		return nil, 0
	}
	oldPrefixText, _ := Normalize(old.Prefix)
	oldSuffixText, _ := Normalize(old.Suffix)
	oldPrefix := []rune(oldPrefixText)
	oldSuffix := []rune(oldSuffixText)
	if c := mc.findTier1(old, q, qRunes, oldPrefix, oldSuffix); c != nil {
		return c, 1
	}
	if c := mc.findTier2(old, qRunes, oldPrefix, oldSuffix); c != nil {
		return c, 2
	}
	if c := mc.findTier3(old, qRunes, oldPrefix, oldSuffix); c != nil {
		return c, 3
	}
	return nil, 0
}

func (mc *migrateContext) findTier1(old model.Anchor, q string, qRunes, oldPrefix, oldSuffix []rune) *reboundCandidate {
	var best *reboundCandidate
	for bi := range mc.blocks {
		nb := &mc.blocks[bi]
		if len(nb.norm) < len(q) {
			continue
		}
		for from := 0; from <= len(nb.norm)-len(q); {
			i := strings.Index(nb.norm[from:], q)
			if i < 0 {
				break
			}
			bpos := from + i
			startRune := utf8.RuneCountInString(nb.norm[:bpos])
			if cand, ok := mc.newCandidate(bi, startRune, startRune+len(qRunes), 1, oldPrefix, oldSuffix, old.NormOffsetHint); ok {
				// Offset and document order select a suggestion, not proof of identity.
				if best == nil || cand.contextScore > best.contextScore+1e-9 {
					best = &cand
				} else if best.contextScore <= cand.contextScore+1e-9 {
					if betterCandidate(&cand, best) {
						best = &cand
					}
					best.ambiguous = true
				}
			}
			_, size := utf8.DecodeRuneInString(nb.norm[bpos:])
			from = bpos + size
		}
	}
	return best
}

func (mc *migrateContext) findTier2(old model.Anchor, qRunes, oldPrefix, oldSuffix []rune) *reboundCandidate {
	base := len(qRunes)
	if base == 0 {
		return nil
	}
	prefixKey := tailRunes(oldPrefix, bracketSeedRunes)
	suffixKey := headRunes(oldSuffix, bracketSeedRunes)
	headLen := min(seedRunes, base)
	qHead := headRunes(qRunes, headLen)
	qTail := tailRunes(qRunes, headLen)
	midStart := (base - headLen) / 2
	qMid := qRunes[midStart : midStart+headLen]
	lengths := fuzzyLengths(base)
	var best *reboundCandidate
	for bi := range mc.blocks {
		block := mc.blocks[bi].runes
		if len(block) == 0 {
			continue
		}
		starts := map[int]struct{}{}
		ends := map[int]struct{}{}
		addStart := func(pos int) {
			for d := -2; d <= 2; d++ {
				if p := pos + d; p >= 0 && p < len(block) {
					starts[p] = struct{}{}
				}
			}
		}
		addEnd := func(pos int) {
			for d := -2; d <= 2; d++ {
				if p := pos + d; p > 0 && p <= len(block) {
					ends[p] = struct{}{}
				}
			}
		}
		for _, pos := range findAllRune(block, prefixKey) {
			addStart(pos + len(prefixKey))
		}
		for _, pos := range findAllRune(block, qHead) {
			addStart(pos)
		}
		if base > headLen {
			for _, pos := range findAllRune(block, qMid) {
				addStart(pos - midStart)
			}
		}
		for _, pos := range findAllRune(block, suffixKey) {
			addEnd(pos)
		}
		for _, pos := range findAllRune(block, qTail) {
			addEnd(pos + len(qTail))
		}
		if bi > 0 && mc.blocks[bi-1].block.SectionID == mc.blocks[bi].block.SectionID &&
			endsWithRunes(mc.blocks[bi-1].runes, prefixKey) {
			addStart(0)
		}
		if bi+1 < len(mc.blocks) && mc.blocks[bi+1].block.SectionID == mc.blocks[bi].block.SectionID &&
			startsWithRunes(mc.blocks[bi+1].runes, suffixKey) {
			addEnd(len(block))
		}
		if len(starts) == 0 && len(ends) == 0 || len(block) <= 2*base+120 {
			qSet := trigramSet(qRunes)
			bSet := trigramSet(block)
			if len(qSet) > 0 && float64(intersectCount(qSet, bSet))/float64(len(qSet))+1e-12 >= tier3MinJaccard {
				step := max(1, base/8)
				for st := 0; st < len(block); st += step {
					starts[st] = struct{}{}
				}
			}
		}
		if len(starts) == 0 && len(ends) == 0 {
			continue
		}
		eval := func(st, en int) {
			if st < 0 || en > len(block) || en <= st {
				return
			}
			sim := similarity(qRunes, block[st:en])
			if sim+1e-12 < tier2MinSimilarity {
				return
			}
			if cand, ok := mc.newCandidate(bi, st, en, sim, oldPrefix, oldSuffix, old.NormOffsetHint); ok && betterCandidate(&cand, best) {
				best = &cand
			}
		}
		for st := range starts {
			for _, l := range lengths {
				en := st + l
				if en > len(block) {
					en = len(block)
				}
				eval(st, en)
			}
		}
		for en := range ends {
			for _, l := range lengths {
				st := en - l
				if st < 0 {
					st = 0
				}
				eval(st, en)
			}
		}
	}
	return best
}

func (mc *migrateContext) findTier3(old model.Anchor, qRunes, oldPrefix, oldSuffix []rune) *reboundCandidate {
	base := len(qRunes)
	if base == 0 {
		return nil
	}
	qSet := trigramSet(qRunes)
	if len(qSet) == 0 {
		return nil
	}
	step := max(1, base/4)
	var best *reboundCandidate
	bestBlock, bestStart := -1, -1
	eval := func(bi int, block []rune, st, en int) {
		if st < 0 || en > len(block) || en <= st {
			return
		}
		score := jaccardSets(qSet, trigramSet(block[st:en]))
		if score+1e-12 < tier3MinJaccard {
			return
		}
		if cand, ok := mc.newCandidate(bi, st, en, score, oldPrefix, oldSuffix, old.NormOffsetHint); ok && betterCandidate(&cand, best) {
			best = &cand
			bestBlock, bestStart = bi, st
		}
	}
	for bi := range mc.blocks {
		block := mc.blocks[bi].runes
		if len(block) == 0 {
			continue
		}
		bSet := trigramSet(block)
		inter := intersectCount(qSet, bSet)
		if float64(inter)/float64(len(qSet))+1e-12 < tier3MinJaccard {
			continue
		}
		if len(block) <= base {
			eval(bi, block, 0, len(block))
			continue
		}
		for st := 0; st+base <= len(block); st += step {
			eval(bi, block, st, st+base)
		}
		eval(bi, block, len(block)-base, len(block))
	}
	if best == nil {
		return nil
	}
	block := mc.blocks[bestBlock].runes
	if len(block) > base {
		lo := max(0, bestStart-step)
		hi := min(len(block)-base, bestStart+step)
		for st := lo; st <= hi; st++ {
			score := jaccardSets(qSet, trigramSet(block[st:st+base]))
			if score > best.score+1e-9 {
				if cand, ok := mc.newCandidate(bestBlock, st, st+base, score, oldPrefix, oldSuffix, old.NormOffsetHint); ok {
					best = &cand
				}
			}
		}
	}
	return best
}

func (mc *migrateContext) newCandidate(bi, start, end int, score float64, oldPrefix, oldSuffix []rune, oldOffset int) (reboundCandidate, bool) {
	exact, ok := mc.rawForRange(bi, start, end)
	if !ok {
		return reboundCandidate{}, false
	}
	ctx := mc.contextFor(bi, start, end)
	return reboundCandidate{
		blockIdx:     bi,
		start:        start,
		end:          end,
		score:        score,
		contextScore: contextScore(oldPrefix, oldSuffix, ctx.prefix, ctx.suffix),
		offsetDist:   absInt(ctx.offset - oldOffset),
		exact:        exact,
		prefix:       ctx.prefix,
		suffix:       ctx.suffix,
		sectionID:    ctx.sectionID,
		blockID:      ctx.blockID,
		sectionPath:  ctx.sectionPath,
		pageLabel:    ctx.pageLabel,
		normOffset:   ctx.offset,
	}, true
}

func betterCandidate(a, b *reboundCandidate) bool {
	if b == nil {
		return true
	}
	if a.score > b.score+1e-9 {
		return true
	}
	if b.score > a.score+1e-9 {
		return false
	}
	if a.contextScore > b.contextScore+1e-9 {
		return true
	}
	if b.contextScore > a.contextScore+1e-9 {
		return false
	}
	if a.offsetDist != b.offsetDist {
		return a.offsetDist < b.offsetDist
	}
	if a.blockIdx != b.blockIdx {
		return a.blockIdx < b.blockIdx
	}
	return a.start < b.start
}

func (mc *migrateContext) contextFor(bi, startRune, endRune int) matchContext {
	nb := &mc.blocks[bi]
	b := nb.block
	secText := mc.sectionText[b.SectionID]
	localStart := runesBytes(nb.runes[:startRune])
	localEnd := runesBytes(nb.runes[:endRune])
	offset := mc.blockNormOffset[bi] + localStart
	offset = max(0, min(offset, len(secText)))
	before := []rune(secText[:offset])
	if len(before) > 40 {
		before = before[len(before)-40:]
	}
	afterStart := min(len(secText), offset+localEnd-localStart)
	after := []rune(secText[afterStart:])
	if len(after) > 40 {
		after = after[:40]
	}
	var path []string
	if s, ok := mc.sections[b.SectionID]; ok {
		path = append([]string(nil), s.HeadingPath...)
	}
	return matchContext{
		sectionID:   b.SectionID,
		blockID:     b.BlockID,
		sectionPath: path,
		pageLabel:   b.PageLabel,
		offset:      offset,
		prefix:      string(before),
		suffix:      string(after),
	}
}

func (mc *migrateContext) rawForRange(bi, startRune, endRune int) (string, bool) {
	nb := &mc.blocks[bi]
	window := string(nb.runes[startRune:endRune])
	if len(nb.spans) == 0 {
		return window, true
	}
	start := runesBytes(nb.runes[:startRune])
	end := runesBytes(nb.runes[:endRune])
	rawStart, rawEnd := -1, -1
	for _, sp := range nb.spans {
		if sp.NormEnd <= start || sp.NormStart >= end {
			continue
		}
		if rawStart < 0 || sp.RawStart < rawStart {
			rawStart = sp.RawStart
		}
		if sp.RawEnd > rawEnd {
			rawEnd = sp.RawEnd
		}
	}
	if rawStart < 0 || rawEnd <= rawStart || rawEnd > len(nb.block.RawText) {
		return "", false
	}
	raw := nb.block.RawText[rawStart:rawEnd]
	if normalized, _ := Normalize(raw); normalized == window {
		return raw, true
	}
	return "", false
}

func contextScore(oldPrefix, oldSuffix []rune, newPrefix, newSuffix string) float64 {
	return edgeSimilarity(oldPrefix, []rune(newPrefix), true) +
		edgeSimilarity(oldSuffix, []rune(newSuffix), false)
}

func edgeSimilarity(a, b []rune, fromEnd bool) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	shared := 0
	if fromEnd {
		for i := 1; i <= len(a) && i <= len(b); i++ {
			if a[len(a)-i] != b[len(b)-i] {
				break
			}
			shared++
		}
	} else {
		for i := 0; i < len(a) && i < len(b); i++ {
			if a[i] != b[i] {
				break
			}
			shared++
		}
	}
	return float64(shared) / float64(max(len(a), len(b)))
}

func headRunes(r []rune, n int) []rune {
	if n > len(r) {
		n = len(r)
	}
	if n <= 0 {
		return nil
	}
	return r[:n]
}

func tailRunes(r []rune, n int) []rune {
	if n > len(r) {
		n = len(r)
	}
	if n <= 0 {
		return nil
	}
	return r[len(r)-n:]
}

func fuzzyLengths(base int) []int {
	delta := max(1, base/5)
	if delta > 20 {
		delta = 20
	}
	if base <= 60 {
		delta = min(delta, 3)
	}
	set := map[int]struct{}{}
	add := func(l int) {
		if l > 0 {
			set[l] = struct{}{}
		}
	}
	if base <= 60 {
		for l := base - delta; l <= base+delta; l++ {
			add(l)
		}
	} else {
		add(base - delta)
		add(base - delta/2)
		add(base)
		add(base + delta/2)
		add(base + delta)
	}
	out := make([]int, 0, len(set))
	for l := range set {
		out = append(out, l)
	}
	slices.Sort(out)
	return out
}

func endsWithRunes(r, suffix []rune) bool {
	if len(suffix) == 0 || len(suffix) > len(r) {
		return false
	}
	return slices.Equal(r[len(r)-len(suffix):], suffix)
}

func startsWithRunes(r, prefix []rune) bool {
	if len(prefix) == 0 || len(prefix) > len(r) {
		return false
	}
	return slices.Equal(r[:len(prefix)], prefix)
}

func findAllRune(hay, needle []rune) []int {
	if len(needle) == 0 || len(needle) > len(hay) {
		return nil
	}
	var out []int
	for i := 0; i+len(needle) <= len(hay); i++ {
		match := true
		for j := range needle {
			if hay[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			out = append(out, i)
		}
	}
	return out
}

func similarity(a, b []rune) float64 {
	maxLen := max(len(a), len(b))
	if maxLen == 0 {
		return 1
	}
	return 1 - float64(levenshtein(a, b))/float64(maxLen)
}

func levenshtein(a, b []rune) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			v := prev[j] + 1
			if cur[j-1]+1 < v {
				v = cur[j-1] + 1
			}
			if prev[j-1]+cost < v {
				v = prev[j-1] + cost
			}
			cur[j] = v
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}

type rune3 [3]rune

func trigramSet(r []rune) map[rune3]struct{} {
	set := make(map[rune3]struct{})
	if len(r) == 0 {
		return set
	}
	if len(r) < 3 {
		k := rune3{-1, -1, -1}
		copy(k[:], r)
		set[k] = struct{}{}
		return set
	}
	for i := 0; i+3 <= len(r); i++ {
		set[rune3{r[i], r[i+1], r[i+2]}] = struct{}{}
	}
	return set
}

func intersectCount(a, b map[rune3]struct{}) int {
	n := 0
	for k := range a {
		if _, ok := b[k]; ok {
			n++
		}
	}
	return n
}

func jaccardSets(a, b map[rune3]struct{}) float64 {
	inter := intersectCount(a, b)
	union := len(a) + len(b) - inter
	if union == 0 {
		return 1
	}
	return float64(inter) / float64(union)
}

func runesBytes(r []rune) int {
	n := 0
	for _, c := range r {
		n += utf8.RuneLen(c)
	}
	return n
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
