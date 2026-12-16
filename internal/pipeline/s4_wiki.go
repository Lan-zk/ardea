package pipeline

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
	"gopkg.in/yaml.v3"
)

func readPage(lib *library.Library, rel string) (*model.WikiPage, error) {
	data, err := os.ReadFile(filepath.Join(lib.WikiDir(), rel))
	if err != nil {
		return nil, err
	}
	return wiki.ParsePage(rel, string(data))
}

func ListWikiPages(lib *library.Library) ([]model.WikiPage, error) {
	var pages []model.WikiPage
	root := lib.WikiDir()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		p, err := readPage(lib, rel)
		if err != nil {
			return err
		}
		pages = append(pages, *p)
		return nil
	})
	return pages, err
}

func ReadWikiPage(lib *library.Library, slug string) (*model.WikiPage, error) {
	if slug != "" && filepath.IsLocal(slug+".md") && !strings.ContainsAny(slug, `/\`) {
		candidates := []string{slug + ".md"}
		for _, pt := range lib.PageTypes {
			if pt.Directory != "" {
				candidates = append(candidates, filepath.Join(pt.Directory, slug+".md"))
			}
		}
		for _, rel := range candidates {
			if p, err := readPage(lib, rel); err == nil && p.Slug == slug {
				return p, nil
			}
		}
	}
	pages, err := ListWikiPages(lib)
	if err != nil {
		return nil, err
	}
	for i := range pages {
		if pages[i].Slug == slug {
			return &pages[i], nil
		}
	}
	return nil, fmt.Errorf("wiki page %q: %w", slug, os.ErrNotExist)
}

func (e *Engine) RebuildPage(ctx context.Context, slug string) error {
	if slug == "" {
		return errors.New("empty page slug")
	}
	tree, err := e.LoadMap(ctx)
	if err != nil {
		return err
	}
	cards, err := e.readCards(ctx)
	if err != nil {
		return err
	}
	return e.newBuild(BuildOptions{ForceRebuild: true}).compile(ctx, cards, tree, slug)
}

func (e *Engine) RebuildWikiPage(ctx context.Context, slug string) (*model.WikiPage, error) {
	if err := e.RebuildPage(ctx, slug); err != nil {
		return nil, err
	}
	return ReadWikiPage(e.Lib, slug)
}

type pageSpec struct {
	fm      model.WikiFrontmatter
	cards   []model.SectionCard
	concept *model.Concept
}

func conceptTerms(c model.Concept) []string {
	var terms []string
	for _, s := range append([]string{c.Canonical}, c.Aliases...) {
		s = strings.TrimSpace(strings.ToLower(s))
		if s != "" && !slices.Contains(terms, s) {
			terms = append(terms, s)
		}
	}
	return terms
}

func claimMatchesTerms(claim model.Claim, terms []string) bool {
	haystack := strings.ToLower(claim.Proposition + "\n" + claim.EvidenceQuote + "\n" + claim.Proposer)
	for _, term := range terms {
		if strings.Contains(haystack, term) {
			return true
		}
	}
	return false
}

func conceptDirectEvidenceCount(c model.Concept, cards []model.SectionCard) int {
	terms := conceptTerms(c)
	if len(terms) == 0 {
		return 0
	}
	count := 0
	for _, card := range cards {
		for _, claim := range card.Claims {
			if claimMatchesTerms(claim, terms) {
				count++
			}
		}
	}
	return count
}

func scopeCardsForConcept(c model.Concept, cards []model.SectionCard) []model.SectionCard {
	terms := conceptTerms(c)
	if len(terms) == 0 {
		return cards
	}
	var scoped []model.SectionCard
	for _, card := range cards {
		var matched []model.Claim
		for _, claim := range card.Claims {
			if claimMatchesTerms(claim, terms) {
				matched = append(matched, claim)
			}
		}
		if len(matched) > 0 {
			copyCard := card
			copyCard.Claims = matched
			scoped = append(scoped, copyCard)
		}
	}
	if len(scoped) == 0 {
		return cards
	}
	return scoped
}

func pageCards(cards []model.SectionCard, concepts []model.Concept) map[string][]model.SectionCard {
	groups := map[string][]model.SectionCard{}
	lookup := conceptLookup(concepts)
	topics := map[string]string{}
	for _, c := range concepts {
		topics[c.ConceptID] = c.TopicID
	}
	for _, card := range cards {
		groups[card.BookID] = append(groups[card.BookID], card)
		seenConcepts := map[string]bool{}
		seenTopics := map[string]bool{}
		addConcept := func(id string) {
			if id == "" || seenConcepts[id] {
				return
			}
			seenConcepts[id] = true
			groups[id] = append(groups[id], card)
			topic := topics[id]
			if !seenTopics[topic] {
				groups[topic] = append(groups[topic], card)
				seenTopics[topic] = true
			}
		}
		for _, id := range cardConcepts(card, lookup) {
			addConcept(id)
		}
		for _, c := range concepts {
			if !seenConcepts[c.ConceptID] && conceptDirectEvidenceCount(c, []model.SectionCard{card}) > 0 {
				addConcept(c.ConceptID)
			}
		}
	}
	return groups
}

func (b *build) pages(ctx context.Context, cards []model.SectionCard, tree *MapTree) ([]pageSpec, error) {
	books, err := b.Meta.ListBooks(ctx)
	if err != nil {
		return nil, err
	}
	groups := pageCards(cards, tree.Concepts)
	var out []pageSpec
	for _, book := range books {
		if group := groups[book.BookID]; len(group) > 0 {
			out = append(out, pageSpec{fm: model.WikiFrontmatter{Slug: book.BookID, PageType: "source", Title: book.Title}, cards: group})
		}
	}
	concepts := slices.Clone(tree.Concepts)
	direct := map[string]int{}
	hasDirect := false
	for _, c := range concepts {
		n := conceptDirectEvidenceCount(c, groups[c.ConceptID])
		direct[c.ConceptID] = n
		if n > 0 {
			hasDirect = true
		}
	}
	if hasDirect && len(concepts) > 5 {
		concepts = slices.DeleteFunc(concepts, func(c model.Concept) bool { return direct[c.ConceptID] == 0 })
	}
	slices.SortFunc(concepts, func(a, c model.Concept) int {
		if diff := direct[c.ConceptID] - direct[a.ConceptID]; diff != 0 {
			return diff
		}
		if diff := len(groups[c.ConceptID]) - len(groups[a.ConceptID]); diff != 0 {
			return diff
		}
		return strings.Compare(a.ConceptID, c.ConceptID)
	})
	topicsList := slices.Clone(tree.Topics)
	if b.opts.Mode == "preview" {
		if len(concepts) > 5 {
			concepts = concepts[:5]
		}
		slices.SortFunc(topicsList, func(a, c TopicCluster) int {
			if diff := len(groups[c.TopicID]) - len(groups[a.TopicID]); diff != 0 {
				return diff
			}
			return strings.Compare(a.TopicID, c.TopicID)
		})
		if len(topicsList) > 3 {
			topicsList = topicsList[:3]
		}
	} else if len(concepts) > 15 {
		concepts = slices.DeleteFunc(concepts, func(c model.Concept) bool {
			return len(groups[c.ConceptID]) < 2 && direct[c.ConceptID] < 3
		})
		if len(concepts) > 24 {
			concepts = concepts[:24]
		}
	}
	for _, c := range concepts {
		c := c
		kind := c.Kind
		if _, ok := b.Lib.PageTypes[kind]; !ok {
			kind = "concept"
		}
		out = append(out, pageSpec{fm: model.WikiFrontmatter{Slug: c.ConceptID, PageType: kind, Title: c.Canonical, Topic: c.TopicID, Concepts: []string{c.ConceptID}}, cards: groups[c.ConceptID], concept: &c})
	}
	for _, t := range topicsList {
		out = append(out, pageSpec{fm: model.WikiFrontmatter{Slug: t.TopicID, PageType: "topic", Title: t.Title, Topic: t.TopicID, Concepts: t.ConceptIDs}, cards: groups[t.TopicID]})
	}
	return out, nil
}

// Prefer underrepresented books, breaking ties by unseen author stances.
func sample(cards []model.SectionCard, limit int) []model.SectionCard {
	if limit <= 0 || len(cards) <= limit {
		return cards
	}
	remaining := slices.Clone(cards)
	books := map[string]int{}
	seen := map[model.AuthorStance]bool{}
	var out []model.SectionCard
	for len(out) < limit {
		best, gain := 0, -1
		for i, c := range remaining {
			fresh := map[model.AuthorStance]bool{}
			for _, claim := range c.Claims {
				if !seen[claim.AuthorStance] {
					fresh[claim.AuthorStance] = true
				}
			}
			count, lowest := books[c.BookID], books[remaining[best].BookID]
			if count < lowest || (count == lowest && len(fresh) > gain) {
				best, gain = i, len(fresh)
			}
		}
		c := remaining[best]
		out = append(out, c)
		books[c.BookID]++
		for _, claim := range c.Claims {
			seen[claim.AuthorStance] = true
		}
		remaining = slices.Delete(remaining, best, best+1)
	}
	return out
}

type availableLink struct {
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	PageType string `json:"page_type"`
}

func (b *build) compile(ctx context.Context, cards []model.SectionCard, tree *MapTree, slug string) error {
	pages, err := b.pages(ctx, cards, tree)
	if err != nil {
		return err
	}
	if slug != "" {
		pages = slices.DeleteFunc(pages, func(p pageSpec) bool { return p.fm.Slug != slug })
		if len(pages) == 0 {
			return fmt.Errorf("no compilation inputs for %q: %w", slug, os.ErrNotExist)
		}
	}
	existing, err := ListWikiPages(b.Lib)
	if err != nil {
		return err
	}
	var links []availableLink
	seen := map[string]bool{}
	for _, p := range pages {
		if schema, ok := b.Lib.PageTypes[p.fm.PageType]; ok {
			links = append(links, availableLink{p.fm.Slug, schema.TitlePrefix + p.fm.Title, p.fm.PageType})
			seen[p.fm.Slug] = true
		}
	}
	for _, p := range existing {
		if seen[p.Slug] {
			continue
		}
		if slug == "" && (p.Frontmatter.PageType == "topic" || p.Frontmatter.PageType == "concept" || p.Frontmatter.PageType == "entity") && !p.Frontmatter.Locked {
			if base, _, ok := strings.Cut(p.Slug, "_d"); !ok || !seen[base] {
				continue
			}
		}
		links = append(links, availableLink{p.Slug, p.Frontmatter.Title, p.Frontmatter.PageType})
	}
	b.s4Mu.Lock()
	b.activeSlugs = map[string]bool{}
	b.s4Mu.Unlock()
	b.opts.ProgressFn("S4", 0, len(pages), "编译 Wiki")
	work, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	queue := make(chan pageSpec, len(pages))
	for _, p := range pages {
		queue <- p
	}
	close(queue)
	doneCount := 0
	var pageErrs []error
	var wg sync.WaitGroup
	workers := min(max(1, b.opts.Concurrency), max(1, len(pages)))
	for range workers {
		wg.Go(func() {
			for p := range queue {
				if work.Err() != nil {
					return
				}
				if schema, ok := b.Lib.PageTypes[p.fm.PageType]; ok {
					if err := b.compilePage(work, p, schema, links); err != nil {
						wrapped := fmt.Errorf("%s: %w", p.fm.Slug, err)
						if isFatalBuildErr(err) {
							cancel(wrapped)
							return
						}
						b.s4Mu.Lock()
						pageErrs = append(pageErrs, wrapped)
						b.s4Mu.Unlock()
					}
				}
				b.s4Mu.Lock()
				doneCount++
				cur := doneCount
				b.s4Mu.Unlock()
				b.opts.ProgressFn("S4", cur, len(pages), p.fm.Slug)
			}
		})
	}
	wg.Wait()
	if err := context.Cause(work); err != nil {
		return err
	}
	if len(pageErrs) > 0 {
		return errors.Join(pageErrs...)
	}
	if slug == "" {
		b.s4Mu.Lock()
		active := maps.Clone(b.activeSlugs)
		b.s4Mu.Unlock()
		for _, p := range existing {
			if active[p.Slug] || p.Frontmatter.Locked {
				continue
			}
			switch p.Frontmatter.PageType {
			case "topic", "concept", "entity":
				_ = os.Remove(filepath.Join(b.Lib.WikiDir(), p.RelPath))
			}
		}
	}
	return nil
}

func isFatalBuildErr(err error) bool {
	if errors.Is(err, llm.ErrBudgetExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "HTTP 401") || strings.Contains(msg, "HTTP 403")
}

func cardHashes(cards []model.SectionCard) ([]string, string, error) {
	sorted := slices.Clone(cards)
	slices.SortFunc(sorted, func(a, b model.SectionCard) int {
		return strings.Compare(a.CardID, b.CardID)
	})
	hashes := make([]string, len(sorted))
	for i, c := range sorted {
		data, err := json.Marshal(c)
		if err != nil {
			return nil, "", err
		}
		hashes[i] = wiki.HashText(string(data))
	}
	return hashes, wiki.HashText(strings.Join(hashes, "\n")), nil
}

// Store the input fingerprints alongside the aggregate hash so patches can
// identify changed cards even if a previous compile sampled only a subset.
type pageMetadata struct {
	model.WikiFrontmatter `yaml:",inline"`
	Inputs                []string `yaml:"source_card_hashes,omitempty"`
}

func (b *build) compilePage(ctx context.Context, p pageSpec, schema model.PageTypeSchema, links []availableLink) error {
	fm := p.fm
	fm.Title = schema.TitlePrefix + fm.Title
	rel := filepath.Join(schema.Directory, fm.Slug+".md")
	if !filepath.IsLocal(rel) {
		return fmt.Errorf("invalid page path %q", rel)
	}
	b.s4Mu.Lock()
	if b.activeSlugs == nil {
		b.activeSlugs = map[string]bool{}
	}
	b.activeSlugs[fm.Slug] = true
	b.s4Mu.Unlock()
	old, err := readPage(b.Lib, rel)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if old != nil && old.Frontmatter.Locked {
		b.s4Mu.Lock()
		b.result.HumanPreserved++
		err := b.syncPage(ctx, old)
		b.s4Mu.Unlock()
		return err
	}
	allCards := slices.Clone(p.cards)
	hashes, hash, err := cardHashes(allCards)
	if err != nil {
		return err
	}
	fm.SourceCardsHash = hash
	maxCards := b.Lib.WikiRules.MaxCardsPerPage
	if old != nil && !b.opts.ForceRebuild && old.Frontmatter.SourceCardsHash == fm.SourceCardsHash {
		subRefRe := regexp.MustCompile(regexp.QuoteMeta(p.fm.Slug) + `_d\d+`)
		seenSub := map[string]bool{}
		var existingSubs []*model.WikiPage
		allSubsPresent := true
		for _, subSlug := range subRefRe.FindAllString(old.Body, -1) {
			if seenSub[subSlug] {
				continue
			}
			seenSub[subSlug] = true
			subPage, subErr := readPage(b.Lib, filepath.Join(schema.Directory, subSlug+".md"))
			if subErr != nil {
				allSubsPresent = false
				break
			}
			existingSubs = append(existingSubs, subPage)
		}
		if allSubsPresent {
			b.s4Mu.Lock()
			err := b.syncPage(ctx, old)
			for _, subPage := range existingSubs {
				b.activeSlugs[subPage.Slug] = true
				if err == nil {
					err = b.syncPage(ctx, subPage)
				}
			}
			b.s4Mu.Unlock()
			return err
		}
	}

	var hubSubpages []availableLink
	if maxCards > 0 && len(allCards) > maxCards && (fm.PageType == "concept" || fm.PageType == "entity" || fm.PageType == "topic") && !strings.Contains(fm.Slug, "_d") {
		subgroups, subNames := b.splitCardsBySubdimension(ctx, fm.Title, allCards, maxCards)
		if len(subgroups) >= 2 {
			subSpecs := make([]pageSpec, len(subgroups))
			for idx, subCards := range subgroups {
				subSlug := fmt.Sprintf("%s_d%d", p.fm.Slug, idx+1)
				subTitle := subNames[idx]
				if subTitle == "" {
					subTitle = fmt.Sprintf("%s：分论 %d", p.fm.Title, idx+1)
				}
				subSpecs[idx] = pageSpec{
					fm: model.WikiFrontmatter{
						Slug:     subSlug,
						PageType: fm.PageType,
						Title:    subTitle,
						Topic:    p.fm.Topic,
						Concepts: p.fm.Concepts,
					},
					cards:   subCards,
					concept: p.concept,
				}
				hubSubpages = append(hubSubpages, availableLink{Slug: subSlug, Title: schema.TitlePrefix + subTitle, PageType: fm.PageType})
			}
			subErrs := make([]error, len(subSpecs))
			var subWG sync.WaitGroup
			for idx, sp := range subSpecs {
				subWG.Go(func() {
					if err := b.compilePage(ctx, sp, schema, links); err != nil {
						subErrs[idx] = fmt.Errorf("%s: %w", sp.fm.Slug, err)
					}
				})
			}
			subWG.Wait()
			if err := errors.Join(subErrs...); err != nil {
				return err
			}
			for k := len(subgroups) + 1; k <= 20; k++ {
				staleRel := filepath.Join(schema.Directory, fmt.Sprintf("%s_d%d.md", p.fm.Slug, k))
				stalePage, rErr := readPage(b.Lib, staleRel)
				if rErr != nil {
					if errors.Is(rErr, os.ErrNotExist) {
						continue
					}
					break
				}
				if !stalePage.Frontmatter.Locked {
					_ = os.Remove(filepath.Join(b.Lib.WikiDir(), staleRel))
				}
			}
			links = append(links, hubSubpages...)
		}
	}
	p.cards = sample(allCards, maxCards)
	file := schema.PromptFile
	if file == "" {
		file = "s4_compile.md"
	}
	var existing string
	var removedAnchors []string
	var removedCardsCount int
	inputs := p.cards
	if old != nil && !b.opts.ForceRebuild {
		if old.Frontmatter.SourceCardsHash == fm.SourceCardsHash {
			b.s4Mu.Lock()
			err := b.syncPage(ctx, old)
			b.s4Mu.Unlock()
			return err
		}
		file = "s4_patch.md"
		existing = old.Body
		var previous pageMetadata
		normRaw := strings.ReplaceAll(old.RawMarkdown, "\r\n", "\n")
		if strings.HasPrefix(normRaw, "---\n") {
			if end := strings.Index(normRaw[4:], "\n---\n"); end >= 0 {
				if err = yaml.Unmarshal([]byte(normRaw[4:4+end]), &previous); err != nil {
					return err
				}
			}
		}
		known := map[string]bool{}
		for _, h := range previous.Inputs {
			known[h] = true
		}
		curHashSet := map[string]bool{}
		for _, h := range hashes {
			curHashSet[h] = true
		}
		for _, prevH := range previous.Inputs {
			if !curHashSet[prevH] {
				removedCardsCount++
			}
		}
		activeAnchors := map[string]bool{}
		for _, card := range allCards {
			for _, cl := range card.Claims {
				if cl.AnchorID != "" {
					activeAnchors[cl.AnchorID] = true
				}
			}
		}
		for _, oldID := range old.AnchorIDs {
			if !activeAnchors[oldID] {
				removedAnchors = append(removedAnchors, oldID)
			}
		}
		// Identify newly added or changed cards across allCards so new evidence beyond top-24 is included.
		allSorted := slices.Clone(allCards)
		slices.SortFunc(allSorted, func(a, b model.SectionCard) int { return strings.Compare(a.CardID, b.CardID) })
		var changed []model.SectionCard
		for i, h := range hashes {
			if !known[h] {
				changed = append(changed, allSorted[i])
			}
		}
		if len(changed) > 0 {
			inputs = sample(changed, maxCards)
		} else {
			inputs = p.cards
		}
	}
	if p.concept != nil && (fm.PageType == "concept" || fm.PageType == "entity") {
		inputs = scopeCardsForConcept(*p.concept, inputs)
	}
	type bookCoverage struct {
		BookID          string `json:"book_id"`
		Title           string `json:"title"`
		SampledSections int    `json:"sampled_sections"`
		TotalSections   int    `json:"total_sections"`
	}
	var coverage []bookCoverage
	if books, bErr := b.Meta.ListBooks(ctx); bErr == nil {
		sampled := map[string]int{}
		for _, c := range inputs {
			sampled[c.BookID]++
		}
		for _, bk := range books {
			secs, _ := b.Meta.ListSections(ctx, bk.BookID, bk.ActiveRevID)
			coverage = append(coverage, bookCoverage{
				BookID:          bk.BookID,
				Title:           bk.Title,
				SampledSections: sampled[bk.BookID],
				TotalSections:   len(secs),
			})
		}
	}
	payload, err := json.Marshal(map[string]any{
		"title": fm.Title, "slug": fm.Slug, "page_type": fm.PageType,
		"description": schema.Description, "sections": schema.Sections,
		"existing_body": existing, "cards": inputs, "available_links": links,
		"hub_subpages": hubSubpages, "removed_anchors": removedAnchors, "removed_cards_count": removedCardsCount,
		"build_mode": b.opts.Mode, "book_coverage": coverage,
		"language": b.Lib.Config.Library.OutputLanguage,
	})
	if err != nil {
		return err
	}
	body, err := b.chat(ctx, file, "输出完整 Markdown 正文，按 sections 使用 ## 标题。区分原文明示、跨书归纳、库中空白。仅使用所给证据的真实 ID，不要生成脚注定义。正文论述默认用“凝练转述 + `[^a_xxxx]`”，仅在独立引文块或关键定义处写 `{{quote:a_xxxx}}`，严禁在 `{{quote:a_xxxx}}` 外再套引号或紧跟 `[^a_xxxx]`。不要同一处写两次相同锚点。请在正文中自然地用 [[slug|标题]] 链接相关概念、主题和来源，只能使用 available_links 中的其他页面，严禁写成 `\\[[` 转义形式。", string(payload), nil)
	if err != nil {
		return err
	}
	if strings.TrimSpace(body) == "" {
		return errors.New("empty wiki completion")
	}
	allowedAnchors := map[string]bool{}
	for _, card := range inputs {
		for _, cl := range card.Claims {
			if cl.AnchorID != "" {
				allowedAnchors[cl.AnchorID] = true
			}
		}
	}
	for _, id := range wiki.ExtractAnchorIDs(existing) {
		allowedAnchors[id] = true
	}
	if badIDs, err := b.findInvalidAnchors(ctx, body, allowedAnchors); err != nil {
		return err
	} else if len(badIDs) > 0 {
		fixPrompt := fmt.Sprintf("上一版输出中引用了无效或不在本页证据集中的锚点 ID：%s。请修正正文：仅保留真实存在于所给 cards/existing_body 中的锚点；若某断言缺乏可用证据，请删除该断言或标为证据不足，严禁保留无证据的事实断言。\n\n原输出：\n%s", strings.Join(badIDs, ", "), body)
		if retried, retryErr := b.chat(ctx, file, "修正无效引用后输出完整 Markdown 正文，严禁编造锚点 ID。", fixPrompt, nil); retryErr == nil && strings.TrimSpace(retried) != "" {
			body = retried
		}
	}
	// A model request can take minutes. Re-read ownership and locks before merging.
	latest, err := readPage(b.Lib, rel)
	if err != nil && !(old == nil && errors.Is(err, os.ErrNotExist)) {
		return err
	}
	return b.savePage(ctx, rel, latest, fm, body, hashes)
}

func (e *Engine) activeAnchor(ctx context.Context, id string) (*model.Anchor, error) {
	return activeAnchorFromMeta(ctx, e.Meta, id)
}

func activeAnchorFromMeta(ctx context.Context, meta storage.MetaStore, id string) (*model.Anchor, error) {
	a, err := meta.GetAnchor(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("citation %s: %w", id, err)
	}
	if a == nil || a.Status != model.AnchorActive {
		return nil, fmt.Errorf("inactive citation %s", id)
	}
	return a, nil
}

// SyncWikiPage updates SQLite wikilinks and backlinks for a WikiPage.
func SyncWikiPage(ctx context.Context, meta storage.MetaStore, page *model.WikiPage) error {
	if meta == nil || page == nil {
		return nil
	}
	var links []model.Link
	for _, slug := range wiki.ExtractWikiLinks(page.Body) {
		links = append(links, model.Link{SourceSlug: page.Slug, TargetSlug: slug, Kind: "wikilink", Weight: 1})
	}
	var backlinks []model.Backlink
	for _, id := range wiki.ExtractAnchorIDsWithMap(page.Body, page.Frontmatter.Anchors) {
		a, err := activeAnchorFromMeta(ctx, meta, id)
		if err != nil {
			return err
		}
		backlinks = append(backlinks, model.Backlink{AnchorID: id, BlockID: a.BlockID, BookID: a.BookID, WikiSlug: page.Slug, WikiTitle: page.Frontmatter.Title})
	}
	return meta.ReplaceWikiLinks(ctx, page.Slug, links, backlinks)
}

func (e *Engine) syncPage(ctx context.Context, page *model.WikiPage) error {
	return SyncWikiPage(ctx, e.Meta, page)
}

var reAnyAnchorTag = regexp.MustCompile(`\{\{quote:(a_[\w-]+)\}\}|\[\^(a_[\w-]+)\]`)

func isMissingOrInactiveAnchorErr(err error) bool {
	return errors.Is(err, sql.ErrNoRows) || strings.Contains(err.Error(), "inactive citation")
}

func (e *Engine) findInvalidAnchors(ctx context.Context, md string, allowed map[string]bool) ([]string, error) {
	var bad []string
	seen := map[string]bool{}
	for _, m := range reAnyAnchorTag.FindAllStringSubmatch(md, -1) {
		id := m[1]
		if id == "" {
			id = m[2]
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		if len(allowed) > 0 && !allowed[id] {
			bad = append(bad, id)
			continue
		}
		if _, err := e.activeAnchor(ctx, id); err != nil {
			if !isMissingOrInactiveAnchorErr(err) {
				return nil, err
			}
			bad = append(bad, id)
		}
	}
	return bad, nil
}

func (e *Engine) sanitizeAnchors(ctx context.Context, md string) (string, error) {
	var dbErr error
	out := reAnyAnchorTag.ReplaceAllStringFunc(md, func(tok string) string {
		if dbErr != nil {
			return tok
		}
		m := reAnyAnchorTag.FindStringSubmatch(tok)
		id := m[1]
		if id == "" {
			id = m[2]
		}
		if _, err := e.activeAnchor(ctx, id); err != nil {
			if !isMissingOrInactiveAnchorErr(err) {
				dbErr = err
				return tok
			}
			return ""
		}
		return tok
	})
	return out, dbErr
}

var reEscapedWikiLink = regexp.MustCompile(`\\\[+\[([^\n\]]+?)\\?\]\\?\]`)

func unescapeWikiLinks(md string) string {
	md = reEscapedWikiLink.ReplaceAllString(md, "[[$1]]")
	md = strings.ReplaceAll(md, `\[[`, "[[")
	return md
}

func (b *build) savePage(ctx context.Context, rel string, old *model.WikiPage, fm model.WikiFrontmatter, body string, inputs []string) error {
	if old != nil && old.Frontmatter.Locked {
		b.s4Mu.Lock()
		b.result.HumanPreserved++
		err := b.syncPage(ctx, old)
		b.s4Mu.Unlock()
		return err
	}
	var err error
	body, err = b.sanitizeAnchors(ctx, unescapeWikiLinks(body))
	if err != nil {
		return err
	}
	lookup := func(id string) (*model.Anchor, *model.Book, error) {
		a, err := b.activeAnchor(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		book, err := b.Meta.GetBook(ctx, a.BookID)
		return a, book, err
	}
	if old != nil {
		// A user-added heading has no machine baseline, even if the model copied it.
		_, secs := wiki.SplitSections(old.Body)
		for _, s := range secs {
			if old.Frontmatter.SectionHashes[s.Heading] == "" {
				old.Frontmatter.SectionHashes[s.Heading] = "human"
			}
		}
	}
	merged, human := wiki.MergePreservingHumanSections(old, body)
	if old != nil && len(old.Frontmatter.Anchors) > 0 {
		merged = anchor.ExpandNumberedCitations(merged, old.Frontmatter.Anchors)
	}
	filled, anchorMap, _, err := anchor.BackfillNumberedMarkdown(merged, lookup)
	if err != nil {
		return err
	}
	fm.Anchors = anchorMap
	fm.UpdatedAt = time.Now().UTC()
	raw, err := wiki.RenderPage(fm, filled)
	if err != nil {
		return err
	}
	page, err := wiki.ParsePage(rel, raw)
	if err != nil {
		return err
	}
	// RenderPage recalculates all hashes. Retain human ownership across renumbering.
	for _, h := range human {
		page.Frontmatter.SectionHashes[h] = "human"
	}
	header, err := yaml.Marshal(pageMetadata{page.Frontmatter, inputs})
	if err != nil {
		return err
	}
	raw = "---\n" + string(header) + "---\n\n" + page.Body
	b.s4Mu.Lock()
	defer b.s4Mu.Unlock()
	if err = writeAtomic(filepath.Join(b.Lib.WikiDir(), rel), []byte(raw)); err != nil {
		return err
	}
	b.result.PagesWritten++
	if err := wiki.AppendLog(b.Lib.WikiDir(), "build", "写入 "+rel); err != nil {
		return err
	}
	b.result.HumanPreserved += len(human)
	return b.syncPage(ctx, page)
}

func (b *build) splitCardsBySubdimension(ctx context.Context, title string, cards []model.SectionCard, maxCards int) ([][]model.SectionCard, []string) {
	if len(cards) <= 4 {
		return nil, nil
	}
	sortedCards := slices.Clone(cards)
	slices.SortFunc(sortedCards, func(a, b model.SectionCard) int {
		return strings.Compare(a.CardID, b.CardID)
	})
	texts := make([]string, len(sortedCards))
	cardByID := make(map[string]model.SectionCard, len(sortedCards))
	ids := make([]string, len(sortedCards))
	for i, c := range sortedCards {
		ids[i] = c.CardID
		cardByID[c.CardID] = c
		texts[i] = strings.Join(c.HeadingPath, " / ") + ": " + c.Summary
	}
	vecs, err := b.embed(ctx, texts)
	if err != nil || len(vecs) != len(sortedCards) {
		return nil, nil
	}
	vecByID := make(map[string][]float32, len(sortedCards))
	for i, id := range ids {
		vecByID[id] = vecs[i]
	}
	var edges []model.Link
	for i := range sortedCards {
		for j := i + 1; j < len(sortedCards); j++ {
			if sim := cosine(vecs[i], vecs[j]); sim >= 0.72 {
				edges = append(edges, model.Link{SourceSlug: ids[i], TargetSlug: ids[j], Weight: sim, Kind: "semantic"})
			}
		}
	}
	levels := ClusterLouvain(ids, edges)
	groups := levels[len(levels)-1]
	if len(groups) < 2 {
		return nil, nil
	}
	for i := range groups {
		slices.Sort(groups[i])
	}
	slices.SortFunc(groups, func(a, b []string) int {
		if diff := len(b) - len(a); diff != 0 {
			return diff
		}
		return strings.Compare(a[0], b[0])
	})

	targetK := 4
	if maxCards > 0 {
		targetK = min(4, max(2, (len(sortedCards)+maxCards-1)/maxCards))
	}
	for len(groups) > targetK {
		lastIdx := len(groups) - 1
		small := groups[lastIdx]
		sc := meanCentroid(small, vecByID)
		bestIdx := 0
		bestSim := -2.0
		for i := 0; i < lastIdx; i++ {
			sim := -1.0
			if gc := meanCentroid(groups[i], vecByID); len(sc) > 0 && len(gc) > 0 {
				sim = cosine(sc, gc)
			}
			if sim > bestSim || (sim == bestSim && len(groups[i]) < len(groups[bestIdx])) {
				bestSim = sim
				bestIdx = i
			}
		}
		groups[bestIdx] = append(groups[bestIdx], small...)
		slices.Sort(groups[bestIdx])
		groups = groups[:lastIdx]
		slices.SortFunc(groups, func(a, b []string) int {
			if diff := len(b) - len(a); diff != 0 {
				return diff
			}
			return strings.Compare(a[0], b[0])
		})
	}

	var subCards [][]model.SectionCard
	var dimPrompts []string
	for idx, grp := range groups {
		var sc []model.SectionCard
		var examples []string
		for _, cid := range grp {
			c := cardByID[cid]
			sc = append(sc, c)
			if len(examples) < 3 {
				examples = append(examples, strings.Join(c.HeadingPath, " / ")+" — "+c.Summary)
			}
		}
		if len(sc) == 0 {
			continue
		}
		subCards = append(subCards, sc)
		dimPrompts = append(dimPrompts, fmt.Sprintf("%d. %s", idx+1, strings.Join(examples, "；")))
	}
	if len(subCards) < 2 {
		return nil, nil
	}

	var label struct {
		Titles []string `json:"titles"`
	}
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"titles": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		},
		"required": []string{"titles"},
	}
	promptInput := fmt.Sprintf("母主题：%s\n请为以下 %d 个子维度各自拟定一个简明短名（按顺序返回 %d 个元素）：\n%s",
		title, len(subCards), len(subCards), strings.Join(dimPrompts, "\n"))
	_, _ = b.chatWithSchema(ctx, "s3_name.md", `JSON: {"titles":["维度1短名","维度2短名"]}`, promptInput, schema, &label)

	subNames := make([]string, len(subCards))
	for idx := range subCards {
		name := ""
		if idx < len(label.Titles) {
			name = strings.TrimSpace(label.Titles[idx])
		}
		if isInvalidTopicTitle(name) {
			name = fmt.Sprintf("%s：维度 %d", title, idx+1)
		}
		subNames[idx] = name
	}
	return subCards, subNames
}
