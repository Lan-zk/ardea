package pipeline

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
)

func readPage(lib *library.Library, rel string) (*model.WikiPage, error) {
	return wiki.ReadPageFile(lib, rel)
}
func ListWikiPages(lib *library.Library) ([]model.WikiPage, error) { return wiki.ListWikiPages(lib) }
func ReadWikiPage(lib *library.Library, slug string) (*model.WikiPage, error) {
	return wiki.ReadWikiPage(lib, slug)
}

func (e *Engine) RebuildPage(ctx context.Context, slug string) error {
	if slug == "" {
		return errors.New("empty page slug")
	}
	if err := e.requireRealModels(); err != nil {
		return err
	}
	if e.Lib != nil {
		unlock, err := library.AcquireLock(ctx, e.Lib.Root)
		if err != nil {
			return err
		}
		defer unlock()
	}
	if e.Vector != nil && e.Vector.Len() > 0 && e.Provider != nil {
		meta, idErr := resolveVectorSpaceFromProvider(ctx, e.Provider)
		if idErr != nil {
			return idErr
		}
		if err := storage.VerifyVectorSpace(e.Vector, meta); err != nil {
			return err
		}
	}
	tree, err := e.LoadMap(ctx)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			tree = &MapTree{}
		} else {
			return err
		}
	}
	cards, err := e.readCards(ctx)
	if err != nil {
		return err
	}
	b := e.newBuild(BuildOptions{Mode: "full", ForceRebuild: true})
	if err := b.compile(ctx, cards, tree, slug); err != nil {
		return err
	}
	return b.refreshIndexFromDisk(ctx, tree)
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

type bookSource struct {
	BookID  string   `json:"book_id"`
	Title   string   `json:"title"`
	Tags    []string `json:"tags,omitempty"`
	Profile string   `json:"profile,omitempty"`
	Label   string   `json:"label"`
}

func formatBookSourceLabel(title string, c model.BookClassification) string {
	parts := []string{"来源书目: 《" + strings.TrimSpace(title) + "》"}
	if tags := model.NormalizeTags(c.Tags); len(tags) > 0 {
		parts = append(parts, "分类: "+strings.Join(tags, ", "))
	}
	if profile := strings.TrimSpace(c.Profile); profile != "" {
		parts = append(parts, "体裁: "+profile)
	}
	return "[" + strings.Join(parts, " | ") + "]"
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

func splitSubpageSlug(slug string) (string, bool) {
	loc := reSubpageSlug.FindStringIndex(slug)
	if loc == nil {
		return "", false
	}
	return slug[:loc[0]], true
}

func splitConceptTerms(c model.Concept) (multi []string, single []string) {
	for _, term := range conceptTerms(c) {
		if utf8.RuneCountInString(term) >= 2 {
			multi = append(multi, term)
		} else {
			single = append(single, term)
		}
	}
	return multi, single
}

func cardHasExactMention(card model.SectionCard, singleTerms []string) bool {
	if len(singleTerms) == 0 {
		return false
	}
	for _, m := range card.Mentions {
		surf := strings.TrimSpace(strings.ToLower(m.Surface))
		if slices.Contains(singleTerms, surf) {
			return true
		}
	}
	return false
}

func claimMatchesTerms(claim model.Claim, multiTerms []string) bool {
	haystack := strings.ToLower(claim.Proposition + "\n" + claim.EvidenceQuote + "\n" + claim.Proposer)
	for _, term := range multiTerms {
		if strings.Contains(haystack, term) {
			return true
		}
	}
	return false
}

func conceptDirectEvidenceCount(c model.Concept, cards []model.SectionCard) int {
	return conceptDirectEvidenceCountWithMap(c, cards, nil)
}

func conceptDirectEvidenceCountWithMap(c model.Concept, cards []model.SectionCard, cardConcepts map[string][]string) int {
	multi, single := splitConceptTerms(c)
	if len(multi) == 0 && len(single) == 0 {
		return 0
	}
	count := 0
	for _, card := range cards {
		exactMention := cardHasExactMention(card, single)
		for _, claim := range card.Claims {
			if claimMatchesTerms(claim, multi) {
				count++
			} else if exactMention {
				hay := strings.ToLower(claim.Proposition + "\n" + claim.EvidenceQuote)
				for _, s := range single {
					if strings.Contains(hay, s) {
						count++
						break
					}
				}
			}
		}
	}
	if count == 0 && c.ConceptID != "" && len(cardConcepts) > 0 {
		// Disambiguated concepts (e.g. Grace_theology) have renamed canonical slugs that
		// don't appear verbatim in raw prose; credit cards assigned via Disambiguate rules.
		for _, card := range cards {
			if slices.Contains(cardConcepts[card.CardID], c.ConceptID) && len(card.Claims) > 0 {
				count++
			}
		}
	}
	return count
}

func scopeCardsForConcept(c model.Concept, cards []model.SectionCard) []model.SectionCard {
	multi, single := splitConceptTerms(c)
	if len(multi) == 0 && len(single) == 0 {
		return cards
	}
	var directCards []model.SectionCard
	var mentionOnlyCards []model.SectionCard
	for _, card := range cards {
		exactMention := cardHasExactMention(card, single)
		var matched []model.Claim
		for _, claim := range card.Claims {
			if claimMatchesTerms(claim, multi) {
				matched = append(matched, claim)
			} else if exactMention {
				hay := strings.ToLower(claim.Proposition + "\n" + claim.EvidenceQuote)
				for _, s := range single {
					if strings.Contains(hay, s) {
						matched = append(matched, claim)
						break
					}
				}
			}
		}
		if len(matched) > 0 {
			copyCard := card
			copyCard.Claims = matched
			directCards = append(directCards, copyCard)
		} else if exactMention {
			mentionOnlyCards = append(mentionOnlyCards, card)
		}
	}
	if len(directCards) > 0 {
		return directCards
	}
	if len(mentionOnlyCards) > 0 {
		return mentionOnlyCards
	}
	return nil
}

func pageCards(cards []model.SectionCard, concepts []model.Concept) map[string][]model.SectionCard {
	return pageCardsWithRules(cards, concepts, nil)
}

func pageCardsWithRules(cards []model.SectionCard, concepts []model.Concept, rules []model.ConceptDisambiguateRule) map[string][]model.SectionCard {
	return pageCardsWithMap(cards, concepts, rules, nil)
}

func pageCardsWithMap(cards []model.SectionCard, concepts []model.Concept, rules []model.ConceptDisambiguateRule, precomputed map[string][]string, splits ...map[string]map[string]string) map[string][]model.SectionCard {
	var bookSplits map[string]map[string]string
	if len(splits) > 0 {
		bookSplits = splits[0]
	}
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
		ids := precomputed[card.CardID]
		if _, ok := precomputed[card.CardID]; !ok {
			ids = cardConceptsWithRulesAndSplits(card, lookup, rules, bookSplits[card.BookID])
		}
		for _, id := range ids {
			addConcept(id)
		}
		for _, c := range concepts {
			if !seenConcepts[c.ConceptID] && conceptDirectEvidenceCountWithMap(c, []model.SectionCard{card}, precomputed) > 0 {
				addConcept(c.ConceptID)
			}
		}
	}
	return groups
}

func (b *build) pages(ctx context.Context, cards []model.SectionCard, tree *MapTree, targetSlug string) ([]pageSpec, error) {
	books, err := b.Meta.ListBooks(ctx)
	if err != nil {
		return nil, err
	}
	bookDomain := map[string]string{}
	for _, book := range books {
		if top := domainQualifier(b.effectiveBookClassification(book).Tags); top != "" {
			bookDomain[book.BookID] = top
		}
	}
	rules := loadDisambiguateRules(b.Lib)
	// Exclude index_only books from S4 auto-concept/topic clustering & compilation.
	indexOnlyBooks := map[string]bool{}
	for _, book := range books {
		if b.Lib != nil && b.Lib.Classification(book.BookID, book.Genre).IndexOnly {
			indexOnlyBooks[book.BookID] = true
		} else if book.IndexOnly {
			indexOnlyBooks[book.BookID] = true
		}
	}
	nonIndexCards := cards
	if len(indexOnlyBooks) > 0 {
		nonIndexCards = slices.DeleteFunc(slices.Clone(cards), func(c model.SectionCard) bool {
			return indexOnlyBooks[c.BookID]
		})
	}
	groups := pageCardsWithMap(cards, tree.Concepts, rules, tree.CardConcepts, tree.DomainSplits)
	nonIndexGroups := groups
	if len(indexOnlyBooks) > 0 {
		nonIndexGroups = pageCardsWithMap(nonIndexCards, tree.Concepts, rules, tree.CardConcepts, tree.DomainSplits)
	}
	var out []pageSpec
	for _, book := range books {
		if indexOnlyBooks[book.BookID] {
			continue
		}
		if group := groups[book.BookID]; len(group) > 0 {
			out = append(out, pageSpec{fm: model.WikiFrontmatter{Slug: book.BookID, PageType: "source", Title: book.Title}, cards: group})
		}
	}
	groups = nonIndexGroups
	concepts := slices.Clone(tree.Concepts)
	direct := map[string]int{}
	hasDirect := false
	for _, c := range concepts {
		n := conceptDirectEvidenceCountWithMap(c, groups[c.ConceptID], tree.CardConcepts)
		direct[c.ConceptID] = n
		if n > 0 {
			hasDirect = true
		}
	}
	pinned := map[string]bool{}
	for _, p := range b.Lib.Pins.PinnedPages {
		if p = strings.TrimSpace(p); p != "" {
			pinned[p] = true
		}
	}
	for _, p := range b.Lib.WikiRules.PinnedPages {
		if p = strings.TrimSpace(p); p != "" {
			pinned[p] = true
		}
	}
	onDemandSlugs := map[string]bool{}
	if existingPages, lErr := ListWikiPages(b.Lib); lErr == nil {
		for _, ep := range existingPages {
			if ep.Frontmatter.OnDemand {
				pinned[ep.Slug] = true
				onDemandSlugs[ep.Slug] = true
			}
		}
	}
	if targetSlug != "" {
		pinned[targetSlug] = true
		onDemandSlugs[targetSlug] = true
	}
	if hasDirect && len(concepts) > 5 && targetSlug == "" {
		concepts = slices.DeleteFunc(concepts, func(c model.Concept) bool {
			return !pinned[c.ConceptID] && direct[c.ConceptID] == 0
		})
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
	maxAuto := b.Lib.Config.Build.MaxAutoConceptPages
	if maxAuto <= 0 {
		maxAuto = 24
	}
	topicsList := slices.Clone(tree.Topics)
	topicOf := map[string]string{}
	for _, t := range tree.Topics {
		for _, id := range t.ConceptIDs {
			topicOf[id] = t.TopicID
		}
	}
	bucketOf := func(c model.Concept) string {
		if c.TopicID != "" {
			return "topic:" + c.TopicID
		}
		if t := topicOf[c.ConceptID]; t != "" {
			return "topic:" + t
		}
		var domains []string
		for _, card := range groups[c.ConceptID] {
			if d := bookDomain[card.BookID]; d != "" && !slices.Contains(domains, d) {
				domains = append(domains, d)
			}
		}
		if len(domains) > 0 {
			slices.Sort(domains)
			return "tag:" + domains[0]
		}
		return "other"
	}
	if b.opts.Mode == "preview" && targetSlug == "" {
		previewLimit := min(5, maxAuto)
		selected := selectBalancedConcepts(concepts, previewLimit, pinned, nil, bucketOf)
		concepts = selected
		slices.SortFunc(topicsList, func(a, c TopicCluster) int {
			if diff := len(groups[c.TopicID]) - len(groups[a.TopicID]); diff != 0 {
				return diff
			}
			return strings.Compare(a.TopicID, c.TopicID)
		})
		var selectedTopics []TopicCluster
		autoTopics := 0
		for _, t := range topicsList {
			if pinned[t.TopicID] {
				selectedTopics = append(selectedTopics, t)
				continue
			}
			if autoTopics < 3 {
				selectedTopics = append(selectedTopics, t)
				autoTopics++
			}
		}
		topicsList = selectedTopics
	} else if targetSlug == "" {
		totalConcepts := len(concepts)
		eligible := func(c model.Concept) bool {
			if totalConcepts > 15 && len(groups[c.ConceptID]) < 2 && direct[c.ConceptID] < 3 {
				return false
			}
			return true
		}
		concepts = selectBalancedConcepts(concepts, maxAuto, pinned, eligible, bucketOf)
	}
	for _, c := range concepts {
		c := c
		kind := c.Kind
		if _, ok := b.Lib.PageTypes[kind]; !ok {
			kind = "concept"
		}
		out = append(out, pageSpec{fm: model.WikiFrontmatter{Slug: c.ConceptID, PageType: kind, Title: c.Canonical, Topic: c.TopicID, Concepts: []string{c.ConceptID}, OnDemand: onDemandSlugs[c.ConceptID]}, cards: groups[c.ConceptID], concept: &c})
	}
	for _, t := range topicsList {
		out = append(out, pageSpec{fm: model.WikiFrontmatter{Slug: t.TopicID, PageType: "topic", Title: t.Title, Topic: t.TopicID, Concepts: t.ConceptIDs, OnDemand: onDemandSlugs[t.TopicID]}, cards: groups[t.TopicID]})
	}
	return out, nil
}

// selectBalancedConcepts fills auto-page quota round-robin across top-level
// topic clusters or primary tag buckets so one domain cannot consume all slots.
func selectBalancedConcepts(concepts []model.Concept, limit int, pinned map[string]bool, eligible func(model.Concept) bool, bucketOf func(model.Concept) string) []model.Concept {
	var out []model.Concept
	var buckets []string
	queues := map[string][]model.Concept{}
	for _, c := range concepts {
		if pinned[c.ConceptID] {
			out = append(out, c)
			continue
		}
		if eligible != nil && !eligible(c) {
			continue
		}
		b := bucketOf(c)
		if queues[b] == nil {
			buckets = append(buckets, b)
		}
		queues[b] = append(queues[b], c)
	}
	if limit <= 0 {
		return out
	}
	picked := 0
	for picked < limit {
		progressed := false
		for _, b := range buckets {
			if len(queues[b]) == 0 {
				continue
			}
			c := queues[b][0]
			queues[b] = queues[b][1:]
			out = append(out, c)
			picked++
			progressed = true
			if picked >= limit {
				break
			}
		}
		if !progressed {
			break
		}
	}
	return out
}

// Prefer underrepresented works, breaking ties by unseen author stances.
// Note: before Wave S3 paratext/zone attribution lands, unknown-zone chapters
// participate here only for coarse sampling budget balancing, not consensus claims.
func sample(cards []model.SectionCard, limit int) []model.SectionCard {
	return sampleWithWorkIDs(cards, limit, nil)
}

func sampleWithWorkIDs(cards []model.SectionCard, limit int, workIDByBook map[string]string) []model.SectionCard {
	return sampleWithWorkZones(cards, limit, workIDByBook, nil)
}

func sampleWithWorkZones(cards []model.SectionCard, limit int, workIDByBook, zoneBySection map[string]string) []model.SectionCard {
	if limit <= 0 || len(cards) <= limit {
		return cards
	}
	workKey := func(c model.SectionCard) string {
		if zone := strings.TrimSpace(zoneBySection[c.SectionID]); zone != "" && zone != "body" {
			return "paratext:" + c.BookID + ":" + c.SectionID
		}
		if w := strings.TrimSpace(workIDByBook[c.BookID]); w != "" {
			return "work:" + w
		}
		return c.BookID
	}
	remaining := slices.Clone(cards)
	works := map[string]int{}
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
			count, lowest := works[workKey(c)], works[workKey(remaining[best])]
			if count < lowest || (count == lowest && len(fresh) > gain) {
				best, gain = i, len(fresh)
			}
		}
		c := remaining[best]
		out = append(out, c)
		works[workKey(c)]++
		for _, claim := range c.Claims {
			seen[claim.AuthorStance] = true
		}
		remaining = slices.Delete(remaining, best, best+1)
	}
	return out
}

func (b *build) libraryMetaCache(ctx context.Context) ([]model.Book, map[string]int, map[string]string) {
	b.metaCacheOnce.Do(func() {
		b.cachedSecCounts = map[string]int{}
		b.cachedSecZones = map[string]string{}
		if b.Meta == nil {
			return
		}
		books, err := b.Meta.ListBooks(ctx)
		if err != nil {
			return
		}
		b.cachedBooks = books
		for _, bk := range books {
			secs, sErr := b.Meta.ListSections(ctx, bk.BookID, bk.ActiveRevID)
			if sErr != nil {
				continue
			}
			b.cachedSecCounts[bk.BookID] = len(secs)
			for _, sec := range secs {
				if sec.Zone != "" {
					b.cachedSecZones[sec.SectionID] = sec.Zone
				}
			}
		}
	})
	return b.cachedBooks, b.cachedSecCounts, b.cachedSecZones
}

func (b *build) workIDMap(ctx context.Context) map[string]string {
	out := map[string]string{}
	books, _, _ := b.libraryMetaCache(ctx)
	for _, bk := range books {
		if w := strings.TrimSpace(bk.WorkID); w != "" {
			out[bk.BookID] = w
		}
	}
	if b.Lib != nil {
		for id, cls := range b.Lib.Books.Books {
			if w := strings.TrimSpace(cls.WorkID); w != "" {
				out[id] = w
			}
		}
	}
	return out
}

type availableLink struct {
	Slug     string `json:"slug"`
	Title    string `json:"title"`
	PageType string `json:"page_type"`
}

func (b *build) compile(ctx context.Context, cards []model.SectionCard, tree *MapTree, slug string) error {
	pages, err := b.pages(ctx, cards, tree, slug)
	if err != nil {
		return err
	}
	scoped := len(b.opts.BookIDs) > 0 || !b.opts.Scope.IsEmpty()
	if len(b.opts.BookIDs) > 0 {
		wanted := map[string]bool{}
		for _, id := range b.opts.BookIDs {
			wanted[id] = true
		}
		pages = slices.DeleteFunc(pages, func(p pageSpec) bool {
			if p.fm.PageType == "source" {
				return !wanted[p.fm.Slug]
			}
			if b.partialBookBuild {
				return true
			}
			if len(p.cards) == 0 {
				return true
			}
			for _, c := range p.cards {
				if !wanted[c.BookID] {
					return true
				}
			}
			return false
		})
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
	extractedByBook := map[string]int{}
	for _, c := range cards {
		extractedByBook[c.BookID]++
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
		if slug == "" && !scoped && (p.Frontmatter.PageType == "topic" || p.Frontmatter.PageType == "concept" || p.Frontmatter.PageType == "entity" || p.Frontmatter.PageType == "work") && !wiki.HasHumanEdits(&p) {
			if base, ok := splitSubpageSlug(p.Slug); !ok || !seen[base] {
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
					if err := b.compilePage(work, p, schema, links, extractedByBook); err != nil {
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
		if slug == "" {
			_ = b.refreshIndexFromDisk(context.WithoutCancel(ctx), tree)
		}
		return err
	}
	if slug == "" && b.opts.Mode != "preview" && !scoped {
		b.s4Mu.Lock()
		active := maps.Clone(b.activeSlugs)
		b.s4Mu.Unlock()
		pinnedSet := map[string]bool{}
		for _, ps := range b.Lib.Pins.PinnedPages {
			if ps = strings.TrimSpace(ps); ps != "" {
				pinnedSet[ps] = true
			}
		}
		for _, ps := range b.Lib.WikiRules.PinnedPages {
			if ps = strings.TrimSpace(ps); ps != "" {
				pinnedSet[ps] = true
			}
		}
		for _, p := range existing {
			if active[p.Slug] || pinnedSet[p.Slug] {
				continue
			}
			switch p.Frontmatter.PageType {
			case "topic", "concept", "entity", "work":
				if wiki.HasHumanEdits(&p) {
					continue
				}
				_ = archivePage(b.Lib.WikiDir(), p.RelPath)
			}
		}
		if b.Meta != nil {
			if remaining, rErr := ListWikiPages(b.Lib); rErr == nil {
				keep := make([]string, 0, len(remaining))
				for _, rp := range remaining {
					keep = append(keep, rp.Slug)
				}
				if pErr := b.Meta.PruneWikiLinks(ctx, keep); pErr != nil {
					return pErr
				}
			}
		}
	}
	if slug == "" {
		if rErr := b.refreshIndexFromDisk(ctx, tree); rErr != nil {
			return errors.Join(errors.Join(pageErrs...), rErr)
		}
	}
	if len(pageErrs) > 0 {
		return errors.Join(pageErrs...)
	}
	return nil
}

func archivePage(wikiDir, rel string) error {
	src := filepath.Join(wikiDir, rel)
	dst := filepath.Join(wikiDir, ".archive", rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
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

func buildPageFingerprint(
	fm model.WikiFrontmatter,
	promptFile, promptText, patchPromptText, strongModel, outputLang, schemaDesc string,
	sections, stanceValues, epistemicLabels []string,
	requireAnchorInClaim bool,
	anchorStatusDigest string,
	maxCards int,
	mode string,
) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "cards=%s\ntitle=%s\ntopic=%s\nfile=%s\nprompt=%s\npatch=%s\nmodel=%s\nlang=%s\ndesc=%s\nsections=%s\nstances=%s\nepistemic=%s\nreq_anchor=%t\nanchors=%s\nmax=%d\nmode=%s\n",
		fm.SourceCardsHash, fm.Title, fm.Topic, promptFile,
		wiki.HashText(promptText), wiki.HashText(patchPromptText),
		strongModel, outputLang, wiki.HashText(schemaDesc),
		strings.Join(sections, "|"), strings.Join(stanceValues, "|"), strings.Join(epistemicLabels, "|"),
		requireAnchorInClaim, anchorStatusDigest, maxCards, mode)
	concepts := slices.Clone(fm.Concepts)
	slices.Sort(concepts)
	for _, c := range concepts {
		_, _ = fmt.Fprintf(h, "c=%s\n", c)
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func splitSourceCards(title string, cards []model.SectionCard, maxCards int) ([][]model.SectionCard, []string) {
	sorted := slices.Clone(cards)
	slices.SortFunc(sorted, func(a, b model.SectionCard) int {
		if c := strings.Compare(a.SectionID, b.SectionID); c != 0 {
			return c
		}
		return strings.Compare(a.CardID, b.CardID)
	})
	var groups [][]model.SectionCard
	var names []string
	for i := 0; i < len(sorted); i += maxCards {
		end := min(i+maxCards, len(sorted))
		chunk := sorted[i:end]
		groups = append(groups, chunk)
		names = append(names, fmt.Sprintf("%s：第 %d 部分（共 %d 节）", title, len(groups), len(chunk)))
	}
	return groups, names
}

func filterCardsToActiveAnchors(cards []model.SectionCard, dbActive map[string]bool, requireAnchor bool) []model.SectionCard {
	if len(cards) == 0 {
		return cards
	}
	out := make([]model.SectionCard, 0, len(cards))
	for _, card := range cards {
		cp := card
		if len(card.Claims) > 0 {
			var kept []model.Claim
			for _, cl := range card.Claims {
				if (cl.AnchorID != "" && dbActive[cl.AnchorID]) || (cl.AnchorID == "" && !requireAnchor) {
					kept = append(kept, cl)
				}
			}
			cp.Claims = kept
		}
		out = append(out, cp)
	}
	return out
}

func (b *build) compilePage(ctx context.Context, p pageSpec, schema model.PageTypeSchema, links []availableLink, extractedByBook map[string]int) error {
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
	dbActiveAnchors := map[string]bool{}
	var anchorStatusParts []string
	if b.Meta != nil {
		seenStatus := map[string]bool{}
		for _, card := range allCards {
			for _, cl := range card.Claims {
				if cl.AnchorID == "" || seenStatus[cl.AnchorID] {
					continue
				}
				seenStatus[cl.AnchorID] = true
				a, aErr := b.Meta.GetAnchor(ctx, cl.AnchorID)
				if aErr == nil && a != nil && a.Status == model.AnchorActive {
					dbActiveAnchors[cl.AnchorID] = true
					anchorStatusParts = append(anchorStatusParts, cl.AnchorID+":1")
				} else {
					anchorStatusParts = append(anchorStatusParts, cl.AnchorID+":0")
				}
			}
		}
		slices.Sort(anchorStatusParts)
	} else {
		for _, card := range allCards {
			for _, cl := range card.Claims {
				if cl.AnchorID != "" {
					dbActiveAnchors[cl.AnchorID] = true
				}
			}
		}
	}
	hashes, hash, err := cardHashes(allCards)
	if err != nil {
		return err
	}
	fm.SourceCardsHash = hash
	maxCards := b.Lib.WikiRules.MaxCardsPerPage
	file := schema.PromptFile
	if file == "" {
		file = "s4_compile.md"
	}
	if old != nil && old.Frontmatter.OnDemand {
		fm.OnDemand = true
	}
	fm.BuildFingerprint = buildPageFingerprint(
		fm, file, b.Lib.Prompts[file], b.Lib.Prompts["s4_patch.md"],
		b.Lib.Config.LLM.StrongModel, b.Lib.Config.Library.OutputLanguage, schema.Description,
		schema.Sections, b.Lib.WikiRules.StanceValues, b.Lib.WikiRules.EpistemicLabels,
		b.Lib.WikiRules.RequireAnchorInClaim, strings.Join(anchorStatusParts, ","), maxCards, b.opts.Mode,
	)

	if old != nil && !b.opts.ForceRebuild && old.Frontmatter.SourceCardsHash == fm.SourceCardsHash &&
		old.Frontmatter.BuildFingerprint != "" && old.Frontmatter.BuildFingerprint == fm.BuildFingerprint &&
		old.Frontmatter.Topic == fm.Topic && old.Frontmatter.Title == fm.Title {
		subSlugs := slices.Clone(old.Frontmatter.Subpages)
		if len(subSlugs) == 0 {
			subRefRe := regexp.MustCompile(regexp.QuoteMeta(p.fm.Slug) + `_d\d+`)
			seenSub := map[string]bool{}
			for _, s := range subRefRe.FindAllString(old.Body, -1) {
				if !seenSub[s] {
					seenSub[s] = true
					subSlugs = append(subSlugs, s)
				}
			}
		}
		var existingSubs []*model.WikiPage
		allSubsPresent := true
		for _, subSlug := range subSlugs {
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
	isSubpage := reSubpageSlug.MatchString(fm.Slug)
	if maxCards > 0 && len(allCards) > maxCards && !isSubpage {
		var subgroups [][]model.SectionCard
		var subNames []string
		if fm.PageType == "source" && b.opts.Mode == "full" {
			subgroups, subNames = splitSourceCards(fm.Title, allCards, maxCards)
		} else if fm.PageType == "concept" || fm.PageType == "entity" || fm.PageType == "topic" || fm.PageType == "work" {
			scopedForSplit := allCards
			if p.concept != nil && (fm.PageType == "concept" || fm.PageType == "entity" || fm.PageType == "work") {
				if narrowed := scopeCardsForConcept(*p.concept, allCards); len(narrowed) > 0 {
					scopedForSplit = narrowed
				}
			}
			var splitErr error
			subgroups, subNames, splitErr = b.splitCardsBySubdimension(ctx, fm.Title, scopedForSplit, maxCards)
			if splitErr != nil {
				return splitErr
			}
		}
		if len(subgroups) >= 2 {
			subSpecs := make([]pageSpec, len(subgroups))
			fm.Subpages = make([]string, 0, len(subgroups))
			for idx, subCards := range subgroups {
				subSlug := fmt.Sprintf("%s_d%d", p.fm.Slug, idx+1)
				subTitle := subNames[idx]
				if subTitle == "" {
					subTitle = fmt.Sprintf("%s：分论 %d", p.fm.Title, idx+1)
				}
				fm.Subpages = append(fm.Subpages, subSlug)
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
					if err := b.compilePage(ctx, sp, schema, links, extractedByBook); err != nil {
						subErrs[idx] = fmt.Errorf("%s: %w", sp.fm.Slug, err)
					}
				})
			}
			subWG.Wait()
			if err := errors.Join(subErrs...); err != nil {
				return err
			}
			if b.opts.Mode != "preview" {
				for k := len(subgroups) + 1; k <= 32; k++ {
					staleRel := filepath.Join(schema.Directory, fmt.Sprintf("%s_d%d.md", p.fm.Slug, k))
					stalePage, rErr := readPage(b.Lib, staleRel)
					if rErr != nil {
						if errors.Is(rErr, os.ErrNotExist) {
							continue
						}
						break
					}
					if wiki.HasHumanEdits(stalePage) {
						b.s4Mu.Lock()
						b.activeSlugs[stalePage.Slug] = true
						b.s4Mu.Unlock()
						continue
					}
					_ = archivePage(b.Lib.WikiDir(), staleRel)
				}
			}
			links = append(links, hubSubpages...)
		}
	}
	workIDs := b.workIDMap(ctx)
	libraryBooks, secCounts, zones := b.libraryMetaCache(ctx)
	p.cards = sampleWithWorkZones(allCards, maxCards, workIDs, zones)
	var existing string
	var removedAnchors []string
	var removedCardsCount int
	inputs := p.cards
	if old != nil && !b.opts.ForceRebuild {
		file = "s4_patch.md"
		existing = anchor.ExpandNumberedCitations(old.Body, old.Frontmatter.Anchors)
		known := map[string]bool{}
		for _, h := range old.Frontmatter.SourceCardHashes {
			known[h] = true
		}
		curHashSet := map[string]bool{}
		for _, h := range hashes {
			curHashSet[h] = true
		}
		for _, prevH := range old.Frontmatter.SourceCardHashes {
			if !curHashSet[prevH] {
				removedCardsCount++
			}
		}
		for _, oldID := range old.AnchorIDs {
			if !dbActiveAnchors[oldID] {
				removedAnchors = append(removedAnchors, oldID)
			}
		}
		if len(removedAnchors) > 0 {
			// Deleted or superseded citations cannot safely remain via incremental patch; recompile cleanly.
			file = "s4_compile.md"
			existing = ""
			inputs = p.cards
		} else {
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
				inputs = sampleWithWorkZones(changed, maxCards, workIDs, zones)
			} else {
				inputs = p.cards
			}
		}
	}
	if p.concept != nil && (fm.PageType == "concept" || fm.PageType == "entity" || fm.PageType == "work") {
		if narrowed := scopeCardsForConcept(*p.concept, inputs); len(narrowed) > 0 {
			inputs = narrowed
		}
	}
	inputs = filterCardsToActiveAnchors(inputs, dbActiveAnchors, b.Lib.WikiRules.RequireAnchorInClaim)
	type bookCoverage struct {
		BookID            string `json:"book_id"`
		Title             string `json:"title"`
		TotalSections     int    `json:"total_sections"`
		ExtractedSections int    `json:"extracted_sections"`
		RelevantSections  int    `json:"relevant_sections"`
		InputSections     int    `json:"input_sections"`
	}
	var coverage []bookCoverage
	{
		relevant := map[string]int{}
		for _, c := range allCards {
			relevant[c.BookID]++
		}
		sampled := map[string]int{}
		for _, c := range inputs {
			sampled[c.BookID]++
		}
		for _, bk := range libraryBooks {
			coverage = append(coverage, bookCoverage{
				BookID:            bk.BookID,
				Title:             bk.Title,
				TotalSections:     secCounts[bk.BookID],
				ExtractedSections: extractedByBook[bk.BookID],
				RelevantSections:  relevant[bk.BookID],
				InputSections:     sampled[bk.BookID],
			})
		}
	}
	authors := map[string]string{}
	bookSources := map[string]bookSource{}
	domains := map[string]bool{}
	{
		usedBooks := map[string]bool{}
		for _, c := range allCards {
			usedBooks[c.BookID] = true
		}
		for _, c := range inputs {
			usedBooks[c.BookID] = true
		}
		for _, bk := range libraryBooks {
			if !usedBooks[bk.BookID] {
				continue
			}
			cls := b.effectiveBookClassification(bk)
			authors[bk.BookID] = strings.TrimSpace(bk.Author)
			bookSources[bk.BookID] = bookSource{
				BookID: bk.BookID, Title: bk.Title, Tags: cls.Tags, Profile: cls.Profile,
				Label: formatBookSourceLabel(bk.Title, cls),
			}
			for _, tag := range cls.Tags {
				if top := tagTop(tag); top != "" {
					domains[top] = true
				}
			}
		}
	}
	sourceLabel := func(bookID, title string) string {
		if src, ok := bookSources[bookID]; ok && src.Label != "" {
			return src.Label
		}
		if strings.TrimSpace(title) != "" {
			return formatBookSourceLabel(title, model.BookClassification{})
		}
		return ""
	}
	var evidenceContexts []map[string]any
	var omittedEvidence []map[string]string
	seenCtxAnchors := map[string]bool{}
	omittedContexts := 0
	// Prioritize stance-sensitive evidence before other third-party claims consume the cap.
	for _, priority := range []bool{true, false} {
		for _, card := range inputs {
			for _, cl := range card.Claims {
				if cl.AnchorID == "" || seenCtxAnchors[cl.AnchorID] {
					continue
				}
				sensitive := cl.AuthorStance == model.StanceRefute || cl.AuthorStance == model.StanceIronic || cl.AuthorStance == model.StanceReport
				proposer := strings.TrimSpace(cl.Proposer)
				author := proposer == "" || strings.EqualFold(proposer, "author") || proposer == "作者" || proposer == "本书作者" || strings.EqualFold(proposer, authors[card.BookID])
				if sensitive != priority || (!sensitive && author) {
					continue
				}
				seenCtxAnchors[cl.AnchorID] = true
				if len(evidenceContexts) >= 32 {
					omittedContexts++
					omittedEvidence = append(omittedEvidence, map[string]string{
						"anchor_id":   cl.AnchorID,
						"card_id":     card.CardID,
						"proposition": cl.Proposition,
						"reason":      "cap_exceeded",
					})
					continue
				}
				if a, aErr := b.Meta.GetAnchor(ctx, cl.AnchorID); aErr == nil && a != nil && a.Status == model.AnchorActive && a.BlockID != "" {
					if win, wErr := b.Meta.GetAttributionWindow(ctx, a.BlockID, 2); wErr == nil && win != nil {
						var before, after []string
						for _, blk := range win.Before {
							before = append(before, blk.RawText)
						}
						for _, blk := range win.After {
							after = append(after, blk.RawText)
						}
						evidenceContexts = append(evidenceContexts, map[string]any{
							"anchor_id":    cl.AnchorID,
							"book_title":   win.Book.Title,
							"source_label": sourceLabel(card.BookID, win.Book.Title),
							"section_path": win.Section.HeadingPath,
							"before":       before,
							"exact":        a.Exact,
							"target_block": win.Target.RawText,
							"after":        after,
						})
						continue
					}
				}
				omittedContexts++
				omittedEvidence = append(omittedEvidence, map[string]string{
					"anchor_id":   cl.AnchorID,
					"card_id":     card.CardID,
					"proposition": cl.Proposition,
					"reason":      "window_unavailable",
				})
			}
		}
	}
	payloadMap := map[string]any{
		"title": fm.Title, "slug": fm.Slug, "page_type": fm.PageType,
		"description": schema.Description, "sections": schema.Sections,
		"existing_body": existing, "cards": inputs, "available_links": links,
		"hub_subpages": hubSubpages, "removed_anchors": removedAnchors, "removed_cards_count": removedCardsCount,
		"build_mode": b.opts.Mode, "book_coverage": coverage,
		"language": b.Lib.Config.Library.OutputLanguage,
	}
	if len(evidenceContexts) > 0 {
		payloadMap["evidence_contexts"] = evidenceContexts
	}
	if len(bookSources) > 0 {
		payloadMap["book_sources"] = bookSources
	}
	if omittedContexts > 0 {
		payloadMap["evidence_contexts_omitted"] = omittedContexts
		payloadMap["evidence_contexts_omitted_anchors"] = omittedEvidence
	}
	payload, err := json.Marshal(payloadMap)
	if err != nil {
		return err
	}
	formatInstr := "输出完整 Markdown 正文，按 sections 使用 ## 标题。区分原文明示、跨书归纳与无直接证据；严禁将内部字段名（如 book_coverage/endorse/refute/report）写成双链或英文代码标签，立场请用“作者主张/批驳/转述”。仅使用所给证据的真实 ID，不要生成脚注定义，也不要用反引号包裹脚注 `[^a_xxxx]`。正文论述默认用“凝练转述 + [^a_xxxx]”，仅在独立引文块或关键定义处写 {{quote:a_xxxx}}，严禁在 {{quote:a_xxxx}} 外再套引号或紧跟 [^a_xxxx]。请在正文中自然地用 [[slug|标题]] 链接相关概念、主题和来源，只能使用 available_links 中的其他页面，严禁写成 `\\[[` 转义形式。"
	if len(omittedEvidence) > 0 {
		formatInstr += " 注意：evidence_contexts_omitted_anchors 中列出的高风险断言未能附上完整归因窗口，引用时须格外审慎或明确标注待核实，切勿擅自断定作者立场。"
	}
	if len(b.Lib.WikiRules.EpistemicLabels) > 0 {
		formatInstr += " 认识论标签请使用：" + strings.Join(b.Lib.WikiRules.EpistemicLabels, "、") + "。"
	}
	if len(bookSources) > 0 {
		formatInstr += " 来源证据在 book_sources 与 evidence_contexts.source_label 中附带书目标签（如 [来源书目: 《...》 | 分类: ... | 体裁: ...]）；综合不同书目证据时必须标明来源书目及其学科/视角脉络，不得将不同分类/学科语境下的立场混为一谈。"
	}
	if len(domains) >= 2 {
		formatInstr += " 本页涉及跨领域/多学科视角（" + strings.Join(slices.Sorted(maps.Keys(domains)), "、") + "）：请按学科与视角脉络对比不同来源书目的立场与适用边界，禁止混为一谈或强行合并为单一结论。"
	}
	body, err := b.chat(ctx, file, formatInstr, string(payload), nil)
	if err != nil {
		return err
	}
	if strings.TrimSpace(body) == "" {
		return errors.New("empty wiki completion")
	}
	allowedAnchors := map[string]bool{}
	for _, card := range inputs {
		for _, cl := range card.Claims {
			if cl.AnchorID != "" && dbActiveAnchors[cl.AnchorID] {
				allowedAnchors[cl.AnchorID] = true
			}
		}
	}
	for _, id := range wiki.ExtractAnchorIDs(existing) {
		if b.Meta == nil {
			allowedAnchors[id] = true
		} else if a, aErr := b.activeAnchor(ctx, id); aErr == nil && a != nil {
			allowedAnchors[id] = true
		}
	}
	body = anchor.NormalizeCitationTags(body)
	if badIDs, err := b.findInvalidAnchors(ctx, body, allowedAnchors); err != nil {
		return err
	} else if len(badIDs) > 0 {
		fixPrompt := fmt.Sprintf("上一版输出中引用了无效或不在本页证据集中的锚点 ID：%s。请修正正文：仅保留真实存在于所给 cards/existing_body 中的锚点；若某断言缺乏可用证据，请删除该断言或标为证据不足，严禁保留无证据的事实断言。\n\n原输出：\n%s", strings.Join(badIDs, ", "), body)
		if retried, retryErr := b.chat(ctx, file, "修正无效引用后输出完整 Markdown 正文，严禁编造锚点 ID。", fixPrompt, nil); retryErr == nil && strings.TrimSpace(retried) != "" {
			body = anchor.NormalizeCitationTags(retried)
			if stillBad, fErr := b.findInvalidAnchors(ctx, body, allowedAnchors); fErr == nil && len(stillBad) > 0 {
				body = quarantineInvalidAnchors(body, allowedAnchors)
			}
		} else {
			body = quarantineInvalidAnchors(body, allowedAnchors)
		}
	}
	allowedLinks := make(map[string]bool, len(links)+len(hubSubpages))
	for _, l := range links {
		allowedLinks[l.Slug] = true
	}
	for _, l := range hubSubpages {
		allowedLinks[l.Slug] = true
	}
	body = sanitizeWikiLinks(unescapeWikiLinks(body), allowedLinks)
	body = ensureHubSubpageLinks(body, hubSubpages)
	if fm.PageType == "topic" {
		body = sanitizeReadingPathSection(body, bookSources)
	}
	// A model request can take minutes. Re-read ownership and locks before merging.
	latest, err := readPage(b.Lib, rel)
	if err != nil && !(old == nil && errors.Is(err, os.ErrNotExist)) {
		return err
	}
	return b.savePageScoped(ctx, rel, latest, fm, body, hashes, allowedAnchors)
}

var (
	reBookTitleMark = regexp.MustCompile(`《([^》]+)》`)
	reBookSlugRef   = regexp.MustCompile(`\[\[(b_[0-9a-f]+)(?:\|[^\]]+)?\]\]`)
)

func sanitizeReadingPathSection(body string, bookSources map[string]bookSource) string {
	if len(bookSources) == 0 || !strings.Contains(body, "推荐阅读路径") {
		return body
	}
	ownedTitles := map[string]bool{}
	ownedIDs := map[string]bool{}
	for id, src := range bookSources {
		ownedIDs[id] = true
		if t := strings.ToLower(strings.TrimSpace(src.Title)); t != "" {
			ownedTitles[t] = true
		}
	}
	lines := strings.SplitAfter(body, "\n")
	inPath := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			inPath = strings.Contains(trimmed, "推荐阅读路径")
			continue
		}
		if !inPath || trimmed == "" || strings.HasPrefix(trimmed, "### ") {
			continue
		}
		titles := reBookTitleMark.FindAllStringSubmatch(trimmed, -1)
		slugs := reBookSlugRef.FindAllStringSubmatch(trimmed, -1)
		if len(titles) == 0 && len(slugs) == 0 {
			continue
		}
		unowned := false
		for _, m := range titles {
			if !ownedTitles[strings.ToLower(strings.TrimSpace(m[1]))] {
				unowned = true
				break
			}
		}
		if !unowned {
			for _, m := range slugs {
				if !ownedIDs[m[1]] {
					unowned = true
					break
				}
			}
		}
		if unowned && !strings.Contains(trimmed, "非当前馆藏书目") {
			if strings.HasSuffix(line, "\n") {
				lines[i] = strings.TrimRight(line, "\r\n") + " 【待核实：非当前馆藏书目】\n"
			} else {
				lines[i] = strings.TrimRight(line, "\r\n") + " 【待核实：非当前馆藏书目】"
			}
		}
	}
	return strings.Join(lines, "")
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
	return wiki.SyncWikiPage(ctx, meta, page)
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
		if allowed != nil && !allowed[id] {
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

var reWikiLinkToken = regexp.MustCompile(`\[\[([^\]|\n]+)(?:\|([^\]\n]*))?\]\]`)

func sanitizeWikiLinks(body string, allowed map[string]bool) string {
	if len(allowed) == 0 {
		return body
	}
	var out strings.Builder
	inFence := false
	for _, line := range strings.SplitAfter(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
		}
		if inFence {
			out.WriteString(line)
			continue
		}
		cleaned := reWikiLinkToken.ReplaceAllStringFunc(line, func(tok string) string {
			m := reWikiLinkToken.FindStringSubmatch(tok)
			if len(m) < 2 {
				return tok
			}
			slug := strings.TrimSpace(m[1])
			if allowed[slug] {
				return tok
			}
			label := ""
			if len(m) > 2 {
				label = strings.TrimSpace(m[2])
			}
			switch strings.ToLower(slug) {
			case "book_coverage":
				return ""
			case "endorse":
				return "作者主张"
			case "refute":
				return "作者批驳"
			case "report":
				return "作者转述"
			}
			if label != "" {
				return label
			}
			if strings.HasPrefix(slug, "c_") || strings.HasPrefix(slug, "t_") || strings.HasPrefix(slug, "b_") {
				return ""
			}
			return slug
		})
		out.WriteString(cleaned)
	}
	return out.String()
}

func ensureHubSubpageLinks(body string, hubSubpages []availableLink) string {
	if len(hubSubpages) == 0 {
		return body
	}
	var missing []string
	for _, sub := range hubSubpages {
		if !strings.Contains(body, "[["+sub.Slug) {
			missing = append(missing, fmt.Sprintf("- [[%s|%s]]", sub.Slug, sub.Title))
		}
	}
	if len(missing) == 0 {
		return body
	}
	return strings.TrimRight(body, "\r\n") + "\n\n## 深度子页导航\n\n" + strings.Join(missing, "\n") + "\n"
}

const quarantineMarker = "【待核实：原引用无效】"

var reTableSeparator = regexp.MustCompile(`^\|[\s:|-]+\|$`)

func quarantineInvalidAnchors(body string, allowed map[string]bool) string {
	lines := strings.SplitAfter(body, "\n")
	var out strings.Builder
	for _, line := range lines {
		hadInvalid := false
		hasValid := false
		cleaned := reAnyAnchorTag.ReplaceAllStringFunc(line, func(tok string) string {
			m := reAnyAnchorTag.FindStringSubmatch(tok)
			id := m[1]
			if id == "" {
				id = m[2]
			}
			if allowed[id] {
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

// Machine-generated pages share the S4 baseline and retain human ownership after citation renumbering.
func renderCompiledPage(rel string, fm model.WikiFrontmatter, body string, human []string) (*model.WikiPage, error) {
	raw, err := wiki.RenderPage(fm, body)
	if err != nil {
		return nil, err
	}
	page, err := wiki.ParsePage(rel, raw)
	if err != nil || len(human) == 0 {
		return page, err
	}
	for _, key := range human {
		page.Frontmatter.SectionHashes[key] = "human"
	}
	page.RawMarkdown, err = wiki.MarshalPage(page.Frontmatter, page.Body)
	return page, err
}

func (b *build) savePage(ctx context.Context, rel string, old *model.WikiPage, fm model.WikiFrontmatter, body string, inputs []string) error {
	return b.savePageScoped(ctx, rel, old, fm, body, inputs, nil)
}

func (b *build) savePageScoped(ctx context.Context, rel string, old *model.WikiPage, fm model.WikiFrontmatter, body string, inputs []string, allowedAnchors map[string]bool) error {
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
	merged, human := wiki.MergePreservingHumanSections(old, body)
	if old != nil && len(old.Frontmatter.Anchors) > 0 {
		merged = anchor.ExpandNumberedCitations(merged, old.Frontmatter.Anchors)
	}
	effectiveAllowed := allowedAnchors
	if allowedAnchors != nil && old != nil && len(human) > 0 {
		effectiveAllowed = maps.Clone(allowedAnchors)
		for _, id := range wiki.ExtractAnchorIDsWithMap(old.Body, old.Frontmatter.Anchors) {
			if b.Meta == nil {
				effectiveAllowed[id] = true
			} else if a, aErr := b.activeAnchor(ctx, id); aErr == nil && a != nil {
				effectiveAllowed[id] = true
			}
		}
	}
	lookup := func(id string) (*model.Anchor, *model.Book, error) {
		if effectiveAllowed != nil && !effectiveAllowed[id] {
			return nil, nil, fmt.Errorf("unauthorized anchor %s", id)
		}
		a, err := b.activeAnchor(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		book, err := b.Meta.GetBook(ctx, a.BookID)
		return a, book, err
	}
	filled, anchorMap, _, err := anchor.BackfillNumberedMarkdown(merged, lookup)
	if err != nil {
		return err
	}
	fm.Anchors = anchorMap
	fm.UpdatedAt = time.Now().UTC()
	fm.SourceCardHashes = inputs
	page, err := renderCompiledPage(rel, fm, filled, human)
	if err != nil {
		return err
	}
	b.s4Mu.Lock()
	defer b.s4Mu.Unlock()
	if err = writeAtomic(filepath.Join(b.Lib.WikiDir(), rel), []byte(page.RawMarkdown)); err != nil {
		return err
	}
	b.result.PagesWritten++
	if err := wiki.AppendLog(b.Lib.WikiDir(), "build", "写入 "+rel); err != nil {
		return err
	}
	b.result.HumanPreserved += len(human)
	return b.syncPage(ctx, page)
}

func (b *build) splitCardsBySubdimension(ctx context.Context, title string, cards []model.SectionCard, maxCards int) ([][]model.SectionCard, []string, error) {
	if len(cards) <= 4 {
		return nil, nil, nil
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
	if err != nil {
		return nil, nil, err
	}
	if len(vecs) != len(sortedCards) {
		return nil, nil, fmt.Errorf("subdimension embedding count mismatch: got %d want %d", len(vecs), len(sortedCards))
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
	for i := range groups {
		slices.Sort(groups[i])
	}
	slices.SortFunc(groups, func(a, b []string) int {
		if diff := len(b) - len(a); diff != 0 {
			return diff
		}
		return strings.Compare(a[0], b[0])
	})

	targetK := 2
	if maxCards > 0 {
		targetK = max(2, (len(sortedCards)+maxCards-1)/maxCards)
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

	// Ensure every subpage strictly fits within maxCards (lossless coverage).
	if maxCards > 0 {
		var bounded [][]string
		for _, grp := range groups {
			if len(grp) <= maxCards {
				bounded = append(bounded, grp)
				continue
			}
			for i := 0; i < len(grp); i += maxCards {
				end := min(i+maxCards, len(grp))
				bounded = append(bounded, grp[i:end])
			}
		}
		groups = bounded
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
		return nil, nil, nil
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
	if _, chatErr := b.chatWithSchema(ctx, "s3_name.md", `JSON: {"titles":["维度1短名","维度2短名"]}`, promptInput, schema, &label); chatErr != nil {
		return nil, nil, chatErr
	}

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
	return subCards, subNames, nil
}
