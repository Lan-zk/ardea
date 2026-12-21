package pipeline

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
	"github.com/Lan-zk/ardea/internal/workspace"
)

type QueryOptions struct {
	Question         string
	BookIDs          []string
	Scope            model.Scope
	SelectedEvidence []workspace.QueryRef
	Save             bool
	SaveSlug         string
	PageType         string
	MaxWindow        int
	Model            string
}

type QueryResult struct {
	Question        string               `json:"question"`
	Answer          string               `json:"answer"`
	CitedAnchorIDs  []string             `json:"cited_anchor_ids,omitempty"`
	QueryRefs       []workspace.QueryRef `json:"query_refs,omitempty"`
	OutOfScopeHints []string             `json:"out_of_scope_hints,omitempty"`
	SavedSlug       string               `json:"saved_slug,omitempty"`
	SavedPath       string               `json:"saved_path,omitempty"`
	SpentUSD        float64              `json:"spent_usd"`
}

// Query answers a question from existing Wiki pages, section cards, and
// attribution windows, then optionally saves the answer as a Wiki page.
func (e *Engine) Query(ctx context.Context, opts QueryOptions) (*QueryResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	question := strings.TrimSpace(opts.Question)
	if question == "" {
		return nil, errors.New("query: empty question")
	}
	if e.Provider == nil {
		return nil, errors.New("query requires a model provider")
	}
	window := opts.MaxWindow
	if window <= 0 {
		window = e.Lib.Config.Search.DefaultWindow
	}
	if window <= 0 {
		window = 1
	}

	terms := queryTerms(question)
	bookIDs := make([]string, 0, len(opts.BookIDs))
	seenBook := map[string]bool{}
	for _, id := range opts.BookIDs {
		if id = strings.TrimSpace(id); id != "" && !seenBook[id] {
			seenBook[id] = true
			bookIDs = append(bookIDs, id)
		}
	}
	restricted := len(bookIDs) > 0
	if !opts.Scope.IsEmpty() {
		restricted = true
		if e.Meta == nil {
			return nil, errors.New("query: metadata store unavailable for scope")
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
	}
	if len(opts.SelectedEvidence) > 0 {
		return e.querySelectedEvidence(ctx, question, opts, window, bookIDs, restricted)
	}
	allCards, err := e.readCards(ctx)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	lexicalQuery := question
	if e.Meta != nil {
		if concepts, cErr := e.Meta.ListConcepts(ctx); cErr == nil && len(concepts) > 0 {
			var extraTerms []string
			lowerQ := fold(question)
			for _, c := range concepts {
				matched := strings.Contains(lowerQ, fold(c.Canonical))
				if !matched {
					for _, al := range c.Aliases {
						if al = strings.TrimSpace(al); al != "" && strings.Contains(lowerQ, fold(al)) {
							matched = true
							break
						}
					}
				}
				if matched {
					for _, sym := range append([]string{c.Canonical}, c.Aliases...) {
						sym = strings.TrimSpace(sym)
						if sym == "" {
							continue
						}
						f := fold(sym)
						if f != "" && !containsString(terms, f) {
							terms = append(terms, f)
							extraTerms = append(extraTerms, sym)
						}
					}
				}
			}
			if len(extraTerms) > 0 && len(extraTerms) <= 8 {
				lexicalQuery = question + " " + strings.Join(extraTerms, " ")
			}
		}
	}
	if e.Lib != nil {
		if rels := e.Lib.GetTaxonomy().Relations; len(rels) > 0 {
			if skosExtra := model.ExpandNarrowerTerms(rels, question, 8); len(skosExtra) > 0 {
				for _, term := range skosExtra {
					if f := fold(term); f != "" && !containsString(terms, f) {
						terms = append(terms, f)
					}
				}
				lexicalQuery += " " + strings.Join(skosExtra, " ")
			}
		}
	}
	var wikiSections []string
	var cards []model.SectionCard
	relevantCards := 0
	var selectedCards []model.SectionCard
	var blockIDs []string
	var windows []*storage.AttributionWindow
	searchable := !restricted || len(bookIDs) > 0
	if searchable {
		wikiSections, err = e.queryWikiPagesScoped(terms, bookIDs, restricted)
		if err != nil {
			return nil, err
		}
		cards = allCards
		if restricted {
			wantedBooks := make(map[string]bool, len(bookIDs))
			for _, id := range bookIDs {
				wantedBooks[id] = true
			}
			var filtered []model.SectionCard
			for _, c := range allCards {
				if wantedBooks[c.BookID] {
					filtered = append(filtered, c)
				}
			}
			cards = filtered
		}
		for _, c := range cards {
			if cardQueryScore(c, terms) > 0 {
				relevantCards++
			}
		}
		selectedCards = selectQueryCards(cards, terms, 5)
		blockIDs, err = e.queryBlockIDsScoped(ctx, lexicalQuery, bookIDs, restricted)
		if err != nil {
			return nil, err
		}
		if len(blockIDs) == 0 {
			blockIDs = e.blockIDsFromCards(ctx, selectedCards)
		}
		for _, blockID := range blockIDs {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			w, err := e.Meta.GetAttributionWindow(ctx, blockID, window)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			if w != nil {
				windows = append(windows, w)
			}
		}
	}
	var outOfScopeHints []string
	if restricted && len(wikiSections)+relevantCards < 2 {
		outOfScopeHints = e.probeOutOfScope(ctx, allCards, bookIDs, terms)
	}

	prompt := e.Lib.Prompts["query.md"]
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("missing prompt query.md")
	}
	ephemeralQRefs := map[string]workspace.QueryRef{}
	qrefTitles := map[string]string{}
	evidenceContext := e.queryPromptContextScopedWithQRefs(ctx, bookIDs, restricted, cards, wikiSections, selectedCards, windows, ephemeralQRefs, qrefTitles)
	if len(outOfScopeHints) > 0 {
		evidenceContext += "\n## 范围外提示（Out-of-Scope）\n" + strings.Join(outOfScopeHints, "\n") + "\n"
	}
	userPrompt := fmt.Sprintf("问题：%s\n%s", question, evidenceContext)
	if len(outOfScopeHints) > 0 {
		userPrompt += "\n请在回答中明确区分“当前筛选范围内未充分覆盖”与“全库空白”，不得将筛选范围外内容误报为库中空白。\n"
	}
	cfg := e.Lib.Config.LLM
	modelName := strings.TrimSpace(opts.Model)
	if modelName == "" {
		modelName = cfg.StrongModel
	}
	if modelName == "" {
		modelName = cfg.FastModel
	}
	resp, err := e.Provider.ChatText(ctx, llm.ChatRequest{
		Model:       modelName,
		Temperature: cfg.Temperature,
		MaxTokens:   4096,
		Messages: []llm.Message{
			{Role: "system", Content: prompt},
			{Role: "user", Content: userPrompt},
		},
	})
	if err != nil {
		return nil, err
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return nil, errors.New("query: empty answer")
	}
	wantedBooks := map[string]bool{}
	for _, id := range bookIDs {
		wantedBooks[id] = true
	}
	allowedAnchors := map[string]bool{}
	for _, id := range wiki.ExtractAnchorIDs(evidenceContext) {
		if e.Meta != nil {
			a, err := e.activeAnchor(ctx, id)
			if err != nil || a == nil {
				continue
			}
			if restricted && !wantedBooks[a.BookID] {
				continue
			}
		}
		allowedAnchors[id] = true
	}
	normalized := anchor.NormalizeCitationTags(resp.Content)
	content := quarantineInvalidAnchors(normalized, allowedAnchors)
	content = quarantineInvalidQRefs(content, ephemeralQRefs)
	filled, _, err := anchor.BackfillMarkdown(content, func(id string) (*model.Anchor, *model.Book, error) {
		if !allowedAnchors[id] {
			return nil, nil, fmt.Errorf("unauthorized citation %s", id)
		}
		a, err := e.activeAnchor(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		if restricted && !wantedBooks[a.BookID] {
			return nil, nil, fmt.Errorf("out-of-scope book citation %s", id)
		}
		book, err := e.Meta.GetBook(ctx, a.BookID)
		return a, book, err
	})
	if err != nil {
		return nil, err
	}
	filled, citedQRefs := finalizeQRefs(filled, ephemeralQRefs, qrefTitles)
	result := &QueryResult{
		Question:        question,
		Answer:          filled,
		CitedAnchorIDs:  wiki.ExtractAnchorIDs(filled),
		QueryRefs:       citedQRefs,
		OutOfScopeHints: outOfScopeHints,
		SpentUSD:        resp.CostUSD,
	}
	if opts.Save {
		saveOpts := opts
		if len(bookIDs) > 0 {
			saveOpts.BookIDs = bookIDs
		}
		if err := e.saveQueryPage(ctx, saveOpts, question, filled, result, allowedAnchors); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func queryTerms(q string) []string {
	seen := map[string]bool{}
	var terms []string
	add := func(s string) {
		s = fold(s)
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
		case unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r):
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

func queryScore(text string, terms []string) int {
	folded := fold(text)
	score := 0
	for _, t := range terms {
		if strings.Contains(folded, t) {
			score++
		}
	}
	return score
}

func (e *Engine) queryWikiPages(terms []string, bookIDs []string) ([]string, error) {
	return e.queryWikiPagesScoped(terms, bookIDs, len(bookIDs) > 0)
}

func (e *Engine) queryWikiPagesScoped(terms []string, bookIDs []string, restricted bool) ([]string, error) {
	pages, err := ListWikiPages(e.Lib)
	if err != nil {
		return nil, err
	}
	wantedBooks := map[string]bool{}
	for _, id := range bookIDs {
		if id = strings.TrimSpace(id); id != "" {
			wantedBooks[id] = true
		}
	}
	type rankedUnit struct {
		text  string
		slug  string
		order int
		score int
	}
	var ranked []rankedUnit
	for _, p := range pages {
		if filepath.Base(p.RelPath) == "index.md" || filepath.Base(p.RelPath) == "log.md" {
			continue
		}
		if restricted {
			base, sub := splitSubpageSlug(p.Slug)
			if p.Frontmatter.PageType != "source" || !(wantedBooks[p.Slug] || sub && wantedBooks[base]) {
				continue
			}
		}
		expanded := anchor.ExpandNumberedCitations(p.Body, p.Frontmatter.Anchors)
		titleScore := queryScore(p.Frontmatter.Title, terms)*3 + queryScore(p.Slug, terms)*2
		pre, secs := wiki.SplitSections(expanded)
		if len(secs) == 0 {
			if sc := titleScore + queryScore(expanded, terms); sc > 0 && strings.TrimSpace(expanded) != "" {
				unit := fmt.Sprintf("\n### Wiki 页面 [[%s]] %s（type=%s）\n%s\n", p.Slug, p.Frontmatter.Title, p.Frontmatter.PageType, strings.TrimSpace(expanded))
				ranked = append(ranked, rankedUnit{text: unit, slug: p.Slug, order: 0, score: sc})
			}
			continue
		}
		if strings.TrimSpace(pre) != "" {
			if sc := titleScore + queryScore(pre, terms); sc > 0 {
				unit := fmt.Sprintf("\n### Wiki 页面 [[%s]] %s（导言, type=%s）\n%s\n", p.Slug, p.Frontmatter.Title, p.Frontmatter.PageType, strings.TrimSpace(pre))
				ranked = append(ranked, rankedUnit{text: unit, slug: p.Slug, order: 0, score: sc})
			}
		}
		for idx, sec := range secs {
			secText := "## " + sec.Heading
			if sec.Body != "" {
				secText += "\n" + sec.Body
			}
			if sc := titleScore + queryScore(secText, terms); sc > 0 {
				unit := fmt.Sprintf("\n### Wiki 页面 [[%s]] %s（%s, type=%s）\n%s\n", p.Slug, p.Frontmatter.Title, sec.Heading, p.Frontmatter.PageType, strings.TrimSpace(secText))
				ranked = append(ranked, rankedUnit{text: unit, slug: p.Slug, order: idx + 1, score: sc})
			}
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		if ranked[i].slug != ranked[j].slug {
			return ranked[i].slug < ranked[j].slug
		}
		return ranked[i].order < ranked[j].order
	})
	out := make([]string, 0, len(ranked))
	for _, r := range ranked {
		out = append(out, r.text)
	}
	return out, nil
}

func cardQueryScore(c model.SectionCard, terms []string) int {
	fields := []string{c.CardID, c.BookID, c.Summary, strings.Join(c.HeadingPath, " ")}
	for _, m := range c.Mentions {
		fields = append(fields, m.Surface)
	}
	for _, cl := range c.Claims {
		fields = append(fields, cl.Proposition, cl.EvidenceQuote, cl.Proposer)
	}
	return queryScore(strings.Join(fields, " "), terms)
}

func selectQueryCards(cards []model.SectionCard, terms []string, limit int) []model.SectionCard {
	type scoredCard struct {
		card  model.SectionCard
		score int
	}
	var matched []scoredCard
	for _, c := range cards {
		score := cardQueryScore(c, terms)
		if score > 0 {
			matched = append(matched, scoredCard{card: c, score: score})
		}
	}
	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].score != matched[j].score {
			return matched[i].score > matched[j].score
		}
		return matched[i].card.CardID < matched[j].card.CardID
	})
	var out []model.SectionCard
	for _, m := range matched {
		out = append(out, m.card)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func (e *Engine) queryBlockIDs(ctx context.Context, question string, bookIDs []string) ([]string, error) {
	return e.queryBlockIDsScoped(ctx, question, bookIDs, len(bookIDs) > 0)
}

func (e *Engine) queryBlockIDsScoped(ctx context.Context, question string, bookIDs []string, restricted bool) ([]string, error) {
	if restricted && len(bookIDs) == 0 {
		return nil, nil
	}
	var lexHits, semHits []storage.SearchHit
	if e.Lexical != nil {
		hits, err := e.Lexical.Search(ctx, storage.SearchQuery{Query: question, BookIDs: bookIDs, Limit: 10})
		if err != nil {
			return nil, err
		}
		lexHits = hits
	}
	if e.Vector != nil && e.Vector.Len() > 0 && e.Provider != nil {
		if cp, ok := e.Provider.(*llm.CompositeProvider); ok && cp.UseLocal && os.Getenv("ARDEA_ALLOW_LOCAL_EMBED") != "1" {
			return nil, errors.New("query semantic recall requires a configured real embedding model (local/none is disabled; configure [embedding] in ardea.toml)")
		}
		preMeta, idErr := resolveVectorSpaceFromProvider(ctx, e.Provider)
		if idErr != nil {
			return nil, idErr
		}
		if err := storage.VerifyVectorSpace(e.Vector, preMeta); err != nil {
			return nil, err
		}
		vecs, err := e.Provider.Embed(ctx, []string{question})
		if err != nil {
			return nil, err
		}
		if len(vecs) > 0 {
			postMeta, postErr := resolveVectorSpaceFromProvider(ctx, e.Provider)
			if postErr != nil {
				return nil, postErr
			}
			postMeta.Dim = len(vecs[0])
			if err := storage.VerifyVectorSpace(e.Vector, postMeta); err != nil {
				return nil, err
			}
			hits, err := e.Vector.Search(vecs[0], 10, bookIDs)
			if err != nil {
				return nil, err
			}
			semHits = hits
		}
	}
	// Resolve section hits to their best matching block while preserving block-level diversity
	// across distinct blocks within the same section before weighted RRF fusion.
	resolveBlockHits := func(hits []storage.SearchHit) []storage.SearchHit {
		out := make([]storage.SearchHit, 0, len(hits))
		for _, h := range hits {
			id := h.BlockID
			if (id == "" || h.Kind == "section") && h.SectionID != "" {
				id = e.bestBlockID(ctx, h.SectionID, question)
			}
			if id == "" {
				continue
			}
			h.BlockID = id
			h.SectionID = "" // key RRF by BlockID to preserve intra-section block diversity
			h.DocID = id
			out = append(out, h)
		}
		return out
	}
	semWeight := e.Lib.Config.Search.SemanticWeight
	if semWeight <= 0 {
		semWeight = 1.0
	}
	k := e.Lib.Config.Search.RRFK
	if k <= 0 {
		k = 60
	}
	fused := storage.RRFMergeWeighted(
		[][]storage.SearchHit{resolveBlockHits(lexHits), resolveBlockHits(semHits)},
		[]float64{1.0, semWeight},
		k, 6, 0,
	)
	seen := map[string]bool{}
	var ids []string
	for _, h := range fused {
		if h.BlockID != "" && !seen[h.BlockID] {
			seen[h.BlockID] = true
			ids = append(ids, h.BlockID)
		}
	}
	return ids, nil
}

func (e *Engine) bestBlockID(ctx context.Context, sectionID, question string) string {
	if e.Meta == nil {
		return ""
	}
	blocks, err := e.Meta.ListSectionBlocks(ctx, sectionID)
	if err != nil || len(blocks) == 0 {
		return e.firstBlockID(ctx, sectionID)
	}
	terms := queryMatchTerms(question)
	bestID := ""
	bestScore := 0
	for _, b := range blocks {
		if b.Kind == model.BlockHeading {
			continue
		}
		if bestID == "" {
			bestID = b.BlockID
		}
		if len(terms) == 0 {
			return bestID
		}
		lower := strings.ToLower(b.RawText)
		score := 0
		for _, term := range terms {
			if strings.Contains(lower, term) {
				score++
			}
		}
		if score > bestScore {
			bestScore = score
			bestID = b.BlockID
		}
	}
	if bestID != "" {
		return bestID
	}
	return e.firstBlockID(ctx, sectionID)
}

func queryMatchTerms(q string) []string {
	var terms []string
	seen := map[string]bool{}
	add := func(s string) {
		if s != "" && !seen[s] {
			seen[s] = true
			terms = append(terms, s)
		}
	}
	var ascii []rune
	var han []rune
	flushASCII := func() {
		if len(ascii) >= 2 {
			add(strings.ToLower(string(ascii)))
		}
		ascii = ascii[:0]
	}
	flushHan := func() {
		for i := 0; i+1 < len(han); i++ {
			add(string(han[i : i+2]))
		}
		han = han[:0]
	}
	for _, r := range q {
		switch {
		case r <= 127 && ((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')):
			flushHan()
			ascii = append(ascii, r)
		case r >= 0x4E00 && r <= 0x9FFF:
			flushASCII()
			han = append(han, r)
		default:
			flushASCII()
			flushHan()
		}
	}
	flushASCII()
	flushHan()
	return terms
}

func (e *Engine) firstBlockID(ctx context.Context, sectionID string) string {
	if e.Meta == nil {
		return ""
	}
	sec, err := e.Meta.GetSection(ctx, sectionID)
	if err != nil || sec == nil {
		return ""
	}
	blocks, err := e.Meta.ListSectionBlocks(ctx, sectionID)
	if err != nil || len(blocks) == 0 {
		return ""
	}
	for _, b := range blocks {
		if b.Kind != model.BlockHeading {
			return b.BlockID
		}
	}
	if len(sec.BlockIDs) > 0 {
		return sec.BlockIDs[0]
	}
	return blocks[0].BlockID
}

func (e *Engine) blockIDsFromCards(ctx context.Context, cards []model.SectionCard) []string {
	if e.Meta == nil {
		return nil
	}
	seen := map[string]bool{}
	var ids []string
	for _, c := range cards {
		for _, cl := range c.Claims {
			if cl.AnchorID == "" {
				continue
			}
			a, err := e.Meta.GetAnchor(ctx, cl.AnchorID)
			if err != nil || a == nil || a.BlockID == "" || seen[a.BlockID] {
				continue
			}
			seen[a.BlockID] = true
			ids = append(ids, a.BlockID)
			if len(ids) >= 4 {
				return ids
			}
		}
	}
	return ids
}

func (e *Engine) anchorsForBlock(ctx context.Context, cache map[string][]model.Anchor, bookID, blockID string) []model.Anchor {
	if e.Meta == nil {
		return nil
	}
	list, ok := cache[bookID]
	if !ok {
		list, _ = e.Meta.ListAnchorsByBook(ctx, bookID)
		cache[bookID] = list
	}
	var out []model.Anchor
	for _, a := range list {
		if a.BlockID == blockID && a.Status == model.AnchorActive {
			out = append(out, a)
		}
	}
	return out
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func (e *Engine) queryPromptContext(ctx context.Context, bookIDs []string, allCards []model.SectionCard, wikiSections []string, cards []model.SectionCard, windows []*storage.AttributionWindow) string {
	return e.queryPromptContextScoped(ctx, bookIDs, len(bookIDs) > 0, allCards, wikiSections, cards, windows)
}

func (e *Engine) queryPromptContextScoped(ctx context.Context, bookIDs []string, restricted bool, allCards []model.SectionCard, wikiSections []string, cards []model.SectionCard, windows []*storage.AttributionWindow) string {
	return e.queryPromptContextScopedWithQRefs(ctx, bookIDs, restricted, allCards, wikiSections, cards, windows, nil, nil)
}

func (e *Engine) queryPromptContextScopedWithQRefs(ctx context.Context, bookIDs []string, restricted bool, allCards []model.SectionCard, wikiSections []string, cards []model.SectionCard, windows []*storage.AttributionWindow, ephemeralQRefs map[string]workspace.QueryRef, qrefTitles map[string]string) string {
	var b strings.Builder
	if e.Meta != nil {
		if books, err := e.Meta.ListBooks(ctx); err == nil && len(books) > 0 {
			extractedSecs := map[string]map[string]bool{}
			for _, c := range allCards {
				if c.SectionID == "" {
					continue
				}
				if extractedSecs[c.BookID] == nil {
					extractedSecs[c.BookID] = map[string]bool{}
				}
				extractedSecs[c.BookID][c.SectionID] = true
			}
			wanted := map[string]bool{}
			for _, id := range bookIDs {
				if id = strings.TrimSpace(id); id != "" {
					wanted[id] = true
				}
			}
			b.WriteString("\n## 检索覆盖范围（Coverage）\n")
			written := 0
			for _, bk := range books {
				if restricted && !wanted[bk.BookID] {
					continue
				}
				written++
				secs, secErr := e.Meta.ListSections(ctx, bk.BookID, bk.ActiveRevID)
				if secErr != nil {
					fmt.Fprintf(&b, "- 《%s》(%s): 已抽取 %d/未知 节\n", bk.Title, bk.BookID, len(extractedSecs[bk.BookID]))
					continue
				}
				fmt.Fprintf(&b, "- 《%s》(%s): 已抽取 %d/%d 节\n", bk.Title, bk.BookID, len(extractedSecs[bk.BookID]), len(secs))
			}
			if restricted && written == 0 {
				b.WriteString("- 当前筛选范围内没有匹配的书目；不能据此推断全库空白。\n")
			}
		}
	}
	if len(wikiSections) > 0 {
		var wb strings.Builder
		wb.WriteString("\n## 已有 Wiki 页面（完整证据单元）\n")
		omittedWiki := 0
		includedWiki := 0
		for _, unit := range wikiSections {
			if includedWiki > 0 && len([]rune(wb.String()+unit)) > 4500 {
				omittedWiki = len(wikiSections) - includedWiki
				break
			}
			wb.WriteString(unit)
			includedWiki++
		}
		if omittedWiki > 0 {
			fmt.Fprintf(&wb, "\n（注：另有 %d 个相关 Wiki 证据节因上下文预算未展开，严禁将其视为库中空白。）\n", omittedWiki)
		}
		b.WriteString(wb.String())
	}
	if len(cards) > 0 {
		var cb strings.Builder
		cb.WriteString("\n## 节卡片（Section Cards）\n")
		for _, c := range cards {
			var entry strings.Builder
			fmt.Fprintf(&entry, "\n### %s | book=%s | %s\n摘要：%s\n",
				c.CardID, c.BookID, strings.Join(c.HeadingPath, " / "), c.Summary)
			if len(c.Mentions) > 0 {
				names := make([]string, 0, len(c.Mentions))
				for _, m := range c.Mentions {
					names = append(names, m.Surface)
				}
				fmt.Fprintf(&entry, "提及：%s\n", strings.Join(names, "、"))
			}
			for _, cl := range c.Claims {
				if e.Meta != nil && cl.AnchorID != "" {
					if a, aErr := e.activeAnchor(ctx, cl.AnchorID); aErr != nil || a == nil {
						continue
					}
				}
				fmt.Fprintf(&entry, "- 命题：%s（proposer=%s, author_stance=%s）锚点：[^%s] 原文证据：%q\n",
					cl.Proposition, cl.Proposer, cl.AuthorStance, cl.AnchorID, cl.EvidenceQuote)
			}
			if cb.Len() > 0 && len([]rune(cb.String()+entry.String())) > 4500 {
				break
			}
			cb.WriteString(entry.String())
		}
		b.WriteString(cb.String())
	}
	if len(windows) > 0 {
		anchorCache := map[string][]model.Anchor{}
		docCache := map[string]*model.CanonicalDocument{}
		var wb strings.Builder
		wb.WriteString("\n## 原典归因窗口（Attribution Windows）\n")
		for _, w := range windows {
			var entry strings.Builder
			fmt.Fprintf(&entry, "\n### 《%s》 — %s\n", w.Book.Title, strings.Join(w.Section.HeadingPath, " / "))
			if w.Target.PageLabel != "" {
				fmt.Fprintf(&entry, "页码：%s\n", w.Target.PageLabel)
			}
			seenAnchors := map[string]bool{}
			if w.Anchor != nil {
				seenAnchors[w.Anchor.AnchorID] = true
				fmt.Fprintf(&entry, "可用锚点：[^%s] 原文：%q\n", w.Anchor.AnchorID, w.Anchor.Exact)
			}
			for _, a := range e.anchorsForBlock(ctx, anchorCache, w.Book.BookID, w.Target.BlockID) {
				if seenAnchors[a.AnchorID] {
					continue
				}
				seenAnchors[a.AnchorID] = true
				fmt.Fprintf(&entry, "可用锚点：[^%s] 原文：%q\n", a.AnchorID, a.Exact)
			}
			if len(seenAnchors) == 0 && ephemeralQRefs != nil {
				if qref, ok := e.mintEphemeralQRef(w, docCache); ok {
					ephemeralQRefs[qref.QRefID] = qref
					if qrefTitles != nil {
						qrefTitles[qref.QRefID] = w.Book.Title
					}
					fmt.Fprintf(&entry, "可用临时引用：[^%s] 原文：%q\n", qref.QRefID, qref.Exact)
				}
			}
			for _, blk := range w.Before {
				fmt.Fprintf(&entry, "前文：%s\n", blk.RawText)
			}
			fmt.Fprintf(&entry, "命中段（block=%s）：%s\n", w.Target.BlockID, w.Target.RawText)
			for _, blk := range w.After {
				fmt.Fprintf(&entry, "后文：%s\n", blk.RawText)
			}
			for _, blk := range w.Footnotes {
				fmt.Fprintf(&entry, "脚注：%s\n", blk.RawText)
			}
			if wb.Len() > 0 && len([]rune(wb.String()+entry.String())) > 6000 {
				break
			}
			wb.WriteString(entry.String())
		}
		b.WriteString(wb.String())
	}
	return b.String()
}

// probeOutOfScope performs a lightweight local card probe over books outside
// the active scope so callers can distinguish "not covered by current filter"
// from "empty library".
func (e *Engine) probeOutOfScope(ctx context.Context, allCards []model.SectionCard, inScope []string, terms []string) []string {
	if len(allCards) == 0 {
		return nil
	}
	inScopeSet := map[string]bool{}
	for _, id := range inScope {
		inScopeSet[id] = true
	}
	matched := map[string]bool{}
	for _, c := range allCards {
		if inScopeSet[c.BookID] {
			continue
		}
		if cardQueryScore(c, terms) > 0 {
			matched[c.BookID] = true
		}
	}
	if len(matched) == 0 {
		return nil
	}
	booksByID := map[string]model.Book{}
	if e.Meta != nil {
		if books, err := e.Meta.ListBooks(ctx); err == nil {
			for _, bk := range books {
				booksByID[bk.BookID] = bk
			}
		}
	}
	tagCounts := map[string]int{}
	for bookID := range matched {
		tags := []string(nil)
		if bk, ok := booksByID[bookID]; ok {
			tags = model.NormalizeTags(e.effectiveBookClassification(bk).Tags)
		}
		if len(tags) == 0 {
			tags = []string{"未分类"}
		}
		seenTop := map[string]bool{}
		for _, tag := range tags {
			if top := tagTop(tag); top != "" && !seenTop[top] {
				seenTop[top] = true
				tagCounts[top]++
			}
		}
	}
	categories := slices.Sorted(maps.Keys(tagCounts))
	slices.SortStableFunc(categories, func(a, b string) int {
		if tagCounts[a] != tagCounts[b] {
			return tagCounts[b] - tagCounts[a]
		}
		return strings.Compare(a, b)
	})
	if len(categories) > 3 {
		categories = categories[:3]
	}
	labels := make([]string, len(categories))
	for i, c := range categories {
		labels[i] = "『" + c + "』"
	}
	return []string{fmt.Sprintf("当前筛选范围内未充分覆盖；全库其他分类（如%s）另有 %d 本书提及相关内容。", strings.Join(labels, "、"), len(matched))}
}

func (e *Engine) saveQueryPage(ctx context.Context, opts QueryOptions, question, body string, result *QueryResult, allowedQueryAnchors ...map[string]bool) error {
	if e.Lib != nil {
		unlock, err := library.AcquireLock(ctx, e.Lib.Root)
		if err != nil {
			return err
		}
		defer unlock()
	}
	pageType := "synthesis"
	if opts.PageType == "question" {
		pageType = "question"
	}
	schema, ok := e.Lib.PageTypes[pageType]
	dir := schema.Directory
	if !ok || dir == "" {
		if pageType == "question" {
			dir = "questions"
		} else {
			dir = "syntheses"
		}
	}
	scopeKey := queryScopeKey(opts.Scope, opts.BookIDs)
	slug := strings.TrimSpace(opts.SaveSlug)
	if slug == "" {
		if scopeKey != "" {
			slug = shortID("q", strings.TrimSpace(question)+"|"+scopeKey)
		} else {
			slug = shortID("q", question)
		}
	}
	if slug == "" {
		return errors.New("empty page slug")
	}
	rel := filepath.Join(dir, slug+".md")
	if !filepath.IsLocal(rel) {
		return fmt.Errorf("invalid page path %q", rel)
	}
	title := schema.TitlePrefix + question
	if title == "" {
		title = question
	}
	old, err := readPage(e.Lib, rel)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if old != nil && old.Frontmatter.Locked {
		return fmt.Errorf("wiki page %q is locked", slug)
	}
	merged, human := wiki.MergePreservingHumanSections(old, body)
	if old != nil && len(old.Frontmatter.Anchors) > 0 {
		merged = anchor.ExpandNumberedCitations(merged, old.Frontmatter.Anchors)
	}
	allowedSaveAnchors := map[string]bool{}
	if len(allowedQueryAnchors) > 0 && allowedQueryAnchors[0] != nil {
		for id := range allowedQueryAnchors[0] {
			allowedSaveAnchors[id] = true
		}
	} else {
		for _, id := range result.CitedAnchorIDs {
			allowedSaveAnchors[id] = true
		}
	}
	if old != nil {
		for _, id := range wiki.ExtractAnchorIDsWithMap(old.Body, old.Frontmatter.Anchors) {
			allowedSaveAnchors[id] = true
		}
	}
	if len(result.QueryRefs) > 0 && e.Meta != nil {
		docCache := map[string]*model.CanonicalDocument{}
		type prep struct {
			qrefID string
			anchor model.Anchor
		}
		var preps []prep
		byBook := map[string][]model.Anchor{}
		var bookOrder []string
		for _, ref := range result.QueryRefs {
			if ref.QRefID == "" || !strings.Contains(merged, ref.QRefID) {
				continue
			}
			st, _, vErr := VerifyQueryRefInMeta(ctx, e.Meta, ref)
			if vErr != nil {
				return fmt.Errorf("promote %s: %w", ref.QRefID, vErr)
			}
			if st != "active" {
				return fmt.Errorf("promote %s: ref status %s", ref.QRefID, st)
			}
			bk, bErr := e.Meta.GetBook(ctx, ref.BookID)
			if bErr != nil {
				return fmt.Errorf("promote %s: source book missing: %w", ref.QRefID, bErr)
			}
			doc := e.loadDocIRForQRef(bk.BookID, bk.ActiveRevID, docCache)
			if doc == nil {
				return fmt.Errorf("promote %s: load doc-ir failed", ref.QRefID)
			}
			a, mErr := anchor.MintAnchorAt(doc, ref.BlockID, ref.RawStart, ref.RawEnd)
			if mErr != nil {
				return fmt.Errorf("promote %s: %w", ref.QRefID, mErr)
			}
			if ref.Exact != "" && a.Exact != ref.Exact {
				return fmt.Errorf("promote %s: quote mismatch", ref.QRefID)
			}
			if _, loaded := byBook[bk.BookID]; !loaded {
				existing, lErr := loadBookAnchorsStrict(filepath.Join(e.Lib.Root, "build", "anchors", bk.BookID+".jsonl"))
				if lErr != nil {
					return fmt.Errorf("promote %s: load existing anchors: %w", ref.QRefID, lErr)
				}
				byBook[bk.BookID] = existing
				bookOrder = append(bookOrder, bk.BookID)
			}
			preps = append(preps, prep{qrefID: ref.QRefID, anchor: *a})
		}
		var sqliteBatch []model.Anchor
		for _, p := range preps {
			existing := byBook[p.anchor.BookID]
			found := false
			for _, ea := range existing {
				if ea.AnchorID == p.anchor.AnchorID {
					found = true
					break
				}
			}
			if !found {
				byBook[p.anchor.BookID] = append(existing, p.anchor)
			}
			sqliteBatch = append(sqliteBatch, p.anchor)
			allowedSaveAnchors[p.anchor.AnchorID] = true
			merged = strings.ReplaceAll(merged, p.qrefID, p.anchor.AnchorID)
		}
		for _, bookID := range bookOrder {
			if err := writeBookAnchorsJSONL(filepath.Join(e.Lib.Root, "build", "anchors", bookID+".jsonl"), byBook[bookID]); err != nil {
				return err
			}
		}
		if len(sqliteBatch) > 0 {
			if err := e.Meta.SaveAnchors(ctx, sqliteBatch); err != nil {
				return err
			}
		}
	}
	filled, anchorMap, _, err := anchor.BackfillNumberedMarkdown(merged, func(id string) (*model.Anchor, *model.Book, error) {
		if !allowedSaveAnchors[id] {
			return nil, nil, fmt.Errorf("unauthorized citation %s", id)
		}
		a, err := e.activeAnchor(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		book, err := e.Meta.GetBook(ctx, a.BookID)
		return a, book, err
	})
	if err != nil {
		return err
	}
	fm := model.WikiFrontmatter{
		Title:        title,
		Slug:         slug,
		PageType:     pageType,
		Anchors:      anchorMap,
		ScopeSummary: scopeKey,
		ScopeBooks:   sortedNonEmpty(opts.BookIDs),
		UpdatedAt:    time.Now().UTC(),
	}
	page, err := renderCompiledPage(rel, fm, filled, human)
	if err != nil {
		return err
	}
	if err := writeAtomic(filepath.Join(e.Lib.WikiDir(), rel), []byte(page.RawMarkdown)); err != nil {
		return err
	}
	if err := e.syncPage(ctx, page); err != nil {
		return err
	}
	if err := appendIndexLink(e.Lib.WikiDir(), slug, title); err != nil {
		return err
	}
	if err := wiki.AppendLog(e.Lib.WikiDir(), "query", fmt.Sprintf("保存问答页面 [[%s]]：%s", slug, question)); err != nil {
		return err
	}
	result.SavedSlug = slug
	result.SavedPath = filepath.ToSlash(rel)
	return nil
}

func appendIndexLink(wikiDir, slug, title string) error {
	path := filepath.Join(wikiDir, "index.md")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	content := string(data)
	if strings.TrimSpace(content) != "" {
		if page, pErr := wiki.ParsePage("index.md", content); pErr == nil && page.Frontmatter.Locked {
			return nil
		}
	}
	if strings.Contains(content, "[["+slug+"]]") || strings.Contains(content, "[["+slug+"|") {
		return nil
	}
	if content == "" {
		content = "# 知识地图（Knowledge Map）\n"
	}
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	const heading = "## 问答沉淀\n"
	pos := strings.Index("\n"+content, "\n"+heading)
	if pos < 0 {
		content += "\n" + heading
	}
	end := len(content)
	if pos >= 0 {
		start := pos + len(heading) - 1
		if next := strings.Index(content[start:], "\n## "); next >= 0 {
			end = start + next
		}
	}
	content = content[:end] + fmt.Sprintf("\n- [[%s]] %s\n", slug, title) + content[end:]
	return writeAtomic(path, []byte(content))
}

func sortedNonEmpty(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

func queryScopeKey(scope model.Scope, bookIDs []string) string {
	s := model.NormalizeScope(scope)
	var parts []string
	if ids := sortedNonEmpty(append(append([]string(nil), s.BookIDs...), bookIDs...)); len(ids) > 0 {
		parts = append(parts, "books="+strings.Join(ids, ","))
	}
	if len(s.TagsAll) > 0 {
		tags := append([]string(nil), s.TagsAll...)
		sort.Strings(tags)
		parts = append(parts, "tags_all="+strings.Join(tags, ","))
	}
	if len(s.TagsAny) > 0 {
		tags := append([]string(nil), s.TagsAny...)
		sort.Strings(tags)
		parts = append(parts, "tags_any="+strings.Join(tags, ","))
	}
	if len(s.ExcludeTags) > 0 {
		tags := append([]string(nil), s.ExcludeTags...)
		sort.Strings(tags)
		parts = append(parts, "exclude="+strings.Join(tags, ","))
	}
	if len(s.Profiles) > 0 {
		profs := append([]string(nil), s.Profiles...)
		sort.Strings(profs)
		parts = append(parts, "profiles="+strings.Join(profs, ","))
	}
	return strings.Join(parts, ";")
}

var reQRefTag = regexp.MustCompile(`\[\^(qref_[\w-]+)\]`)

func MakeQRefID(bookID, blockID string, rawStart, rawEnd int) string {
	return makeQRefID(bookID, blockID, rawStart, rawEnd)
}

func QuarantineInvalidAnchors(body string, allowed map[string]bool) string {
	return quarantineInvalidAnchors(body, allowed)
}

func QuarantineInvalidQRefs(body string, allowed map[string]workspace.QueryRef) string {
	return quarantineInvalidQRefs(body, allowed)
}

func FinalizeQRefs(md string, allowed map[string]workspace.QueryRef, titles map[string]string) (string, []workspace.QueryRef) {
	return finalizeQRefs(md, allowed, titles)
}

func makeQRefID(bookID, blockID string, rawStart, rawEnd int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", bookID, blockID, rawStart, rawEnd)))
	return "qref_" + hex.EncodeToString(sum[:])[:12]
}

func (e *Engine) loadDocIRForQRef(bookID, revID string, cache map[string]*model.CanonicalDocument) *model.CanonicalDocument {
	if e.Lib == nil || bookID == "" || revID == "" {
		return nil
	}
	key := bookID + "@" + revID
	if doc, ok := cache[key]; ok {
		return doc
	}
	data, err := os.ReadFile(e.Lib.DocIRPath(bookID, revID))
	if err != nil {
		cache[key] = nil
		return nil
	}
	var doc model.CanonicalDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		cache[key] = nil
		return nil
	}
	cache[key] = &doc
	return &doc
}

// mintEphemeralQRef mints an in-memory workspace-private QueryRef for a recalled block
// without persisting to shared build/anchors/ or SQLite anchors.
func (e *Engine) mintEphemeralQRef(w *storage.AttributionWindow, docCache map[string]*model.CanonicalDocument) (workspace.QueryRef, bool) {
	if w == nil || strings.TrimSpace(w.Target.RawText) == "" {
		return workspace.QueryRef{}, false
	}
	if doc := e.loadDocIRForQRef(w.Book.BookID, w.Book.ActiveRevID, docCache); doc != nil {
		if a, err := anchor.MintAnchorAt(doc, w.Target.BlockID, 0, len(w.Target.RawText)); err == nil && a != nil {
			return workspace.QueryRef{
				QRefID:      makeQRefID(w.Book.BookID, w.Target.BlockID, 0, len(w.Target.RawText)),
				BookID:      w.Book.BookID,
				RevisionID:  w.Book.ActiveRevID,
				BlockID:     w.Target.BlockID,
				RawStart:    0,
				RawEnd:      len(w.Target.RawText),
				Exact:       a.Exact,
				Prefix:      a.Prefix,
				Suffix:      a.Suffix,
				SectionPath: append([]string(nil), w.Section.HeadingPath...),
				PageLabel:   w.Target.PageLabel,
			}, true
		}
	}
	return workspace.QueryRef{
		QRefID:      makeQRefID(w.Book.BookID, w.Target.BlockID, 0, len(w.Target.RawText)),
		BookID:      w.Book.BookID,
		RevisionID:  w.Book.ActiveRevID,
		BlockID:     w.Target.BlockID,
		RawStart:    0,
		RawEnd:      len(w.Target.RawText),
		Exact:       w.Target.RawText,
		SectionPath: append([]string(nil), w.Section.HeadingPath...),
		PageLabel:   w.Target.PageLabel,
	}, true
}

func quarantineInvalidQRefs(body string, allowed map[string]workspace.QueryRef) string {
	if !strings.Contains(body, "[^qref_") {
		return body
	}
	lines := strings.SplitAfter(body, "\n")
	var out strings.Builder
	for _, line := range lines {
		hadInvalid := false
		hasValid := false
		cleaned := reQRefTag.ReplaceAllStringFunc(line, func(tok string) string {
			m := reQRefTag.FindStringSubmatch(tok)
			id := ""
			if len(m) > 1 {
				id = m[1]
			}
			if _, ok := allowed[id]; ok {
				hasValid = true
				return tok
			}
			hadInvalid = true
			return ""
		})
		if hadInvalid && !hasValid {
			trimmed := strings.TrimSpace(cleaned)
			if trimmed != "" &&
				!strings.HasPrefix(trimmed, "#") &&
				!reTableSeparator.MatchString(trimmed) &&
				!strings.HasPrefix(trimmed, "---") &&
				!strings.Contains(trimmed, quarantineMarker) {
				if strings.HasSuffix(cleaned, "\n") {
					cleaned = strings.TrimRight(cleaned, "\r\n") + " " + quarantineMarker + "\n"
				} else {
					cleaned = strings.TrimRight(cleaned, "\r\n") + " " + quarantineMarker
				}
			}
		}
		out.WriteString(cleaned)
	}
	return out.String()
}

var reQRefDefinition = regexp.MustCompile(`(?m)^\[\^qref_[\w-]+\]:[^\n]*(?:\n    [^\n]*)*(?:\n|$)`)

func finalizeQRefs(md string, allowed map[string]workspace.QueryRef, titles map[string]string) (string, []workspace.QueryRef) {
	md = reQRefDefinition.ReplaceAllString(md, "")
	if len(allowed) == 0 {
		return md, nil
	}
	seen := map[string]bool{}
	var cited []workspace.QueryRef
	for _, m := range reQRefTag.FindAllStringSubmatch(md, -1) {
		if len(m) < 2 {
			continue
		}
		id := m[1]
		if seen[id] {
			continue
		}
		ref, ok := allowed[id]
		if !ok {
			continue
		}
		seen[id] = true
		cited = append(cited, ref)
	}
	if len(cited) == 0 {
		return md, nil
	}
	var defs []string
	for _, ref := range cited {
		defPrefix := "[^" + ref.QRefID + "]:"
		title := titles[ref.QRefID]
		if title == "" {
			title = ref.BookID
		}
		loc := strings.Join(ref.SectionPath, " / ")
		if ref.PageLabel != "" {
			if loc != "" {
				loc += " · "
			}
			loc += ref.PageLabel
		}
		header := anchor.FormatBookTitle(title)
		if loc != "" {
			header += " · " + loc
		}
		defs = append(defs, fmt.Sprintf("%s %s\n    > %q", defPrefix, header, ref.Exact))
	}
	if len(defs) == 0 {
		return md, cited
	}
	return strings.TrimRight(md, "\n") + "\n\n" + strings.Join(defs, "\n\n") + "\n", cited
}

// VerifyQueryRefInMeta performs strict verbatim verification of a QueryRef against
// the active book, revision, block ownership, and byte span in MetaStore.
func VerifyQueryRefInMeta(ctx context.Context, meta storage.MetaStore, ref workspace.QueryRef) (status, bookTitle string, err error) {
	return storage.VerifyQueryRefSpan(ctx, meta, ref.BookID, ref.RevisionID, ref.BlockID, ref.Exact, ref.RawStart, ref.RawEnd)
}

func (e *Engine) querySelectedEvidence(ctx context.Context, question string, opts QueryOptions, window int, bookIDs []string, restricted bool) (*QueryResult, error) {
	prompt := e.Lib.Prompts["query.md"]
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("missing prompt query.md")
	}
	wantedBooks := map[string]bool{}
	for _, id := range bookIDs {
		wantedBooks[id] = true
	}
	verified := map[string]workspace.QueryRef{}
	titles := map[string]string{}
	var ctxBuf strings.Builder
	ctxBuf.WriteString("\n## 用户指定证据片段（Selected Evidence Only）\n")
	verifiedCount := 0
	for _, ref := range opts.SelectedEvidence {
		if e.Meta == nil || strings.TrimSpace(ref.BlockID) == "" {
			continue
		}
		w, err := e.Meta.GetAttributionWindow(ctx, ref.BlockID, window)
		if err != nil || w == nil {
			continue
		}
		if restricted && !wantedBooks[w.Book.BookID] {
			continue
		}
		normalized := ref
		if normalized.BookID == "" {
			normalized.BookID = w.Book.BookID
		}
		if normalized.RevisionID == "" {
			normalized.RevisionID = w.Book.ActiveRevID
		}
		if strings.TrimSpace(normalized.Exact) == "" {
			normalized.Exact = w.Target.RawText
			normalized.RawStart = 0
			normalized.RawEnd = len(w.Target.RawText)
		} else if normalized.RawStart == 0 && normalized.RawEnd == 0 {
			if strings.Count(w.Target.RawText, normalized.Exact) == 1 {
				if idx := strings.Index(w.Target.RawText, normalized.Exact); idx >= 0 {
					normalized.RawStart = idx
					normalized.RawEnd = idx + len(normalized.Exact)
				}
			}
		}
		st, _, vErr := VerifyQueryRefInMeta(ctx, e.Meta, normalized)
		if vErr != nil || st != "active" {
			continue
		}
		if len(normalized.SectionPath) == 0 {
			normalized.SectionPath = append([]string(nil), w.Section.HeadingPath...)
		}
		if normalized.PageLabel == "" {
			normalized.PageLabel = w.Target.PageLabel
		}
		if strings.TrimSpace(normalized.QRefID) == "" {
			normalized.QRefID = makeQRefID(normalized.BookID, normalized.BlockID, normalized.RawStart, normalized.RawEnd)
		}
		verified[normalized.QRefID] = normalized
		titles[normalized.QRefID] = w.Book.Title
		verifiedCount++

		fmt.Fprintf(&ctxBuf, "\n### 证据 [^%s] | 《%s》 — %s\n",
			normalized.QRefID, w.Book.Title, strings.Join(normalized.SectionPath, " / "))
		if normalized.PageLabel != "" {
			fmt.Fprintf(&ctxBuf, "页码：%s\n", normalized.PageLabel)
		}
		fmt.Fprintf(&ctxBuf, "引用原文：%q\n", normalized.Exact)
		for _, blk := range w.Before {
			fmt.Fprintf(&ctxBuf, "前文：%s\n", blk.RawText)
		}
		fmt.Fprintf(&ctxBuf, "所在段：%s\n", w.Target.RawText)
		for _, blk := range w.After {
			fmt.Fprintf(&ctxBuf, "后文：%s\n", blk.RawText)
		}
	}
	if verifiedCount == 0 {
		return &QueryResult{
			Question: question,
			Answer:   "当前所选证据未能通过原典逐字核验（可能已随版本变更或被移除），因此无法基于这些片段作答。",
		}, nil
	}
	userPrompt := fmt.Sprintf("问题：%s\n%s\n请仅基于上方用户指定的证据片段作答，严禁引入未提供的全库知识或脑补；如果所选证据不足以回答问题，必须明确说明“当前所选证据不足以回答……”并指出缺少哪类依据。引用必须使用 [^qref_...] 标记。\n", question, ctxBuf.String())
	cfg := e.Lib.Config.LLM
	modelName := strings.TrimSpace(opts.Model)
	if modelName == "" {
		modelName = cfg.StrongModel
	}
	if modelName == "" {
		modelName = cfg.FastModel
	}
	resp, err := e.Provider.ChatText(ctx, llm.ChatRequest{
		Model:       modelName,
		Temperature: cfg.Temperature,
		MaxTokens:   4096,
		Messages: []llm.Message{
			{Role: "system", Content: prompt},
			{Role: "user", Content: userPrompt},
		},
	})
	if err != nil {
		return nil, err
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return nil, errors.New("query: empty answer")
	}
	normalized := anchor.NormalizeCitationTags(resp.Content)
	content := quarantineInvalidAnchors(normalized, map[string]bool{})
	content = quarantineInvalidQRefs(content, verified)
	filled, citedQRefs := finalizeQRefs(content, verified, titles)
	result := &QueryResult{
		Question:  question,
		Answer:    filled,
		QueryRefs: citedQRefs,
		SpentUSD:  resp.CostUSD,
	}
	if opts.Save {
		if err := e.saveQueryPage(ctx, opts, question, filled, result, map[string]bool{}); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func loadBookAnchorsStrict(path string) ([]model.Anchor, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] == '[' {
		var anchors []model.Anchor
		if err := json.Unmarshal(trimmed, &anchors); err != nil {
			return nil, fmt.Errorf("decode anchors %s: %w", path, err)
		}
		return anchors, nil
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
			return nil, fmt.Errorf("decode anchor line in %s: %w", path, err)
		}
		anchors = append(anchors, a)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return anchors, nil
}

func writeBookAnchorsJSONL(path string, anchors []model.Anchor) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, a := range anchors {
		if err := enc.Encode(a); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeAtomic(path, buf.Bytes())
}
