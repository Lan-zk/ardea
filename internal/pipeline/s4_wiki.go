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
	"strconv"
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
	fm          model.WikiFrontmatter
	cards       []model.SectionCard
	concept     *model.Concept
	partitionID string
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
	if b.mode == "inspect" && targetSlug == "" {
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
	if slug == "" && b.mode != "inspect" && !scoped {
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
	extras ...string,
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
	for _, extra := range extras {
		if strings.TrimSpace(extra) != "" {
			_, _ = fmt.Fprintf(h, "extra=%s\n", extra)
		}
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)) + "|mode=" + strings.TrimSpace(mode)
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

type evidenceBlockRecord struct {
	BlockID         string                `json:"block_id"`
	SectionID       string                `json:"section_id,omitempty"`
	SectionPath     []string              `json:"section_path,omitempty"`
	Zone            string                `json:"zone,omitempty"`
	Contributor     string                `json:"contributor,omitempty"`
	ContributorRole string                `json:"contributor_role,omitempty"`
	BlockKind       model.BlockKind       `json:"block_kind,omitempty"`
	PageLabel       string                `json:"page_label,omitempty"`
	Text            string                `json:"text"`
	FootnoteRefs    []model.FootnoteRef   `json:"footnote_refs,omitempty"`
	Footnotes       []evidenceBlockRecord `json:"footnotes,omitempty"`
}

func (b *build) evidenceBlockRecord(win *storage.AttributionWindow, blk model.Block, a *model.Anchor, footnotes map[string]evidenceBlockRecord) evidenceBlockRecord {
	sec := win.SectionFor(blk)
	if sec.SectionID == "" {
		sec = win.Section
	}
	zone := sec.Zone
	contributor := sec.Contributor
	contrib := sec.ContributorRole
	if a != nil && a.Attribution != nil {
		if zone == "" {
			zone = a.Attribution.Zone
		}
		if contributor == "" {
			contributor = a.Attribution.Contributor
		}
		if contrib == "" {
			contrib = a.Attribution.ContributorRole
		}
	}
	path := append([]string(nil), sec.HeadingPath...)
	text := blk.RawText
	if text == "" {
		text = blk.NormText
	}
	rec := evidenceBlockRecord{
		BlockID: blk.BlockID, SectionID: blk.SectionID, SectionPath: path,
		Zone: zone, Contributor: contributor, ContributorRole: contrib,
		BlockKind: blk.Kind, PageLabel: blk.PageLabel, Text: text,
		FootnoteRefs: append([]model.FootnoteRef(nil), blk.FootnoteRefs...),
	}
	for _, ref := range blk.FootnoteRefs {
		if fn, ok := footnotes[ref.FootnoteID]; ok && len(rec.Footnotes) < 16 {
			rec.Footnotes = append(rec.Footnotes, fn)
		}
	}
	if blk.Kind == model.BlockFootnote && blk.RefByBlockID != "" && len(rec.FootnoteRefs) == 0 {
		rec.FootnoteRefs = []model.FootnoteRef{{FootnoteID: blk.RefByBlockID}}
	}
	return rec
}

func (b *build) evidenceContextMap(win *storage.AttributionWindow, a *model.Anchor, sourceLabel string) map[string]any {
	footnotes := map[string]evidenceBlockRecord{}
	for _, fn := range win.Footnotes {
		footnotes[fn.BlockID] = b.evidenceBlockRecord(win, fn, nil, nil)
	}
	target := b.evidenceBlockRecord(win, win.Target, a, footnotes)
	before := make([]evidenceBlockRecord, 0, len(win.Before))
	for _, blk := range win.Before {
		before = append(before, b.evidenceBlockRecord(win, blk, nil, footnotes))
	}
	after := make([]evidenceBlockRecord, 0, len(win.After))
	for _, blk := range win.After {
		after = append(after, b.evidenceBlockRecord(win, blk, nil, footnotes))
	}
	sectionPath := append([]string(nil), win.Section.HeadingPath...)
	context := map[string]any{
		"anchor_id":        a.AnchorID,
		"book_id":          a.BookID,
		"book_title":       win.Book.Title,
		"source_label":     sourceLabel,
		"section_id":       win.Section.SectionID,
		"section_path":     sectionPath,
		"block_id":         target.BlockID,
		"block_kind":       target.BlockKind,
		"zone":             target.Zone,
		"contributor":      target.Contributor,
		"contributor_role": target.ContributorRole,
		"text":             target.Text,
		"exact":            a.Exact,
		"target":           target,
		"target_block":     win.Target.RawText,
		"before":           before,
		"after":            after,
		"footnotes":        target.Footnotes,
	}
	if len(target.Footnotes) == 0 && len(win.Footnotes) > 0 {
		var all []evidenceBlockRecord
		for _, fn := range win.Footnotes {
			all = append(all, footnotes[fn.BlockID])
		}
		context["footnotes"] = all
	}
	return context
}

func (b *build) evidenceContextForAnchor(ctx context.Context, anchorID, bookID, sourceLabel string) (map[string]any, string) {
	if b.Meta == nil {
		return nil, "window_unavailable"
	}
	a, aErr := safeMeta(func() (*model.Anchor, error) { return b.Meta.GetAnchor(ctx, anchorID) })
	if aErr != nil || a == nil {
		return nil, "window_unavailable"
	}
	if a.Status != model.AnchorActive {
		return nil, "anchor_inactive"
	}
	if a.AttributionDrift {
		return nil, "attribution_drift"
	}
	if strings.TrimSpace(a.BlockID) == "" {
		return nil, "window_unavailable"
	}
	win, wErr := safeMeta(func() (*storage.AttributionWindow, error) {
		return b.Meta.GetAttributionWindow(ctx, a.BlockID, 2)
	})
	if wErr != nil || win == nil {
		return nil, "window_unavailable"
	}
	if strings.TrimSpace(sourceLabel) == "" && win.Book.Title != "" {
		sourceLabel = formatBookSourceLabel(win.Book.Title, model.BookClassification{})
	}
	return b.evidenceContextMap(win, a, sourceLabel), ""
}

type evidencePackCandidate struct {
	category string
	card     model.SectionCard
	claim    model.Claim
}

var (
	reEvidenceDefinition = regexp.MustCompile(`(?i)(定义|是指|指的是|所谓|means|defined as|refers to|is defined as)`)
	reEvidenceCondition  = regexp.MustCompile(`(?i)(如果|若|当|除非|只有|前提|条件|情况下|但|然而|不过|除非|unless|provided|only if|except|however|although|if )`)
	reEvidenceCounter    = regexp.MustCompile(`(?i)(反驳|反对|质疑|相反|反例|并非|不成立|refute|objection|counterargument|counterexample|contrary|opposes|not true)`)
)

func classifyEvidenceClaim(cl model.Claim, card model.SectionCard) string {
	text := cl.Proposition + "\n" + cl.EvidenceQuote
	lowerProp := strings.ToLower(text)
	if cl.AuthorStance == model.StanceRefute || cl.AuthorStance == model.StanceIronic {
		return "counterarguments"
	}
	if reEvidenceCounter.MatchString(text) {
		return "counterarguments"
	}
	proposer := strings.TrimSpace(cl.Proposer)
	author := proposer == "" || strings.EqualFold(proposer, "author") || proposer == "作者" || proposer == "本书作者"
	if cl.AuthorStance == model.StanceReport && !author {
		return "counterarguments"
	}
	if reEvidenceDefinition.MatchString(text) {
		return "definitions"
	}
	if cl.Modality == model.ModalityProbable || cl.Modality == model.ModalityHypothetical || reEvidenceCondition.MatchString(text) {
		return "qualifiers"
	}
	_ = lowerProp
	_ = card
	return "supporting"
}

func (b *build) buildEvidencePacks(ctx context.Context, inputs []model.SectionCard, sourceLabel func(bookID, title string) string) (packs []map[string]any, omitted []map[string]any, omittedCount int) {
	const (
		packBatchSize = 8
		packMaxTotal  = 24
	)
	categories := []string{"definitions", "supporting", "qualifiers", "counterarguments"}
	queues := map[string][]map[string]any{}
	seen := map[string]bool{}
	for _, card := range inputs {
		for _, cl := range card.Claims {
			if cl.AnchorID == "" || seen[cl.AnchorID] {
				continue
			}
			seen[cl.AnchorID] = true
			category := classifyEvidenceClaim(cl, card)
			contextMap, reason := b.evidenceContextForAnchor(ctx, cl.AnchorID, card.BookID, sourceLabel(card.BookID, ""))
			if contextMap == nil {
				omitted = append(omitted, map[string]any{
					"anchor_id": cl.AnchorID, "card_id": card.CardID,
					"proposition": cl.Proposition, "reason": reason,
				})
				continue
			}
			contextMap["category"] = category
			contextMap["card_id"] = card.CardID
			contextMap["proposition"] = cl.Proposition
			queues[category] = append(queues[category], contextMap)
		}
	}
	var sequence []map[string]any
	for len(sequence) < packMaxTotal {
		progressed := false
		for _, cat := range categories {
			if len(queues[cat]) == 0 {
				continue
			}
			sequence = append(sequence, queues[cat][0])
			queues[cat] = queues[cat][1:]
			progressed = true
			if len(sequence) >= packMaxTotal {
				break
			}
		}
		if !progressed {
			break
		}
	}
	for _, cat := range categories {
		for _, item := range queues[cat] {
			omitted = append(omitted, map[string]any{
				"anchor_id": item["anchor_id"], "card_id": item["card_id"],
				"proposition": firstNonEmptyString(fmt.Sprint(item["proposition"]), firstNonEmptyString(fmt.Sprint(item["exact"]), fmt.Sprint(item["text"]))),
				"reason":      "pack_cap_exceeded",
			})
		}
	}
	totalBatches := max(1, (len(sequence)+packBatchSize-1)/packBatchSize)
	if len(sequence) == 0 {
		totalBatches = 0
	}
	for batch := 0; batch < len(sequence); batch += packBatchSize {
		end := min(batch+packBatchSize, len(sequence))
		pack := map[string]any{
			"pack_id": fmt.Sprintf("pack_%d", batch/packBatchSize+1),
			"batch":   batch/packBatchSize + 1, "total_batches": totalBatches,
		}
		for _, cat := range categories {
			pack[cat] = []map[string]any{}
		}
		for _, item := range sequence[batch:end] {
			cat := fmt.Sprint(item["category"])
			pack[cat] = append(pack[cat].([]map[string]any), item)
		}
		if len(omitted) > 0 {
			pack["omitted_anchors"] = omitted
		}
		packs = append(packs, pack)
	}
	omittedCount = len(omitted)
	return packs, omitted, omittedCount
}

func attributionSnapshotHash(a *model.AttributionSnapshot) string {
	if a == nil {
		return ""
	}
	data, err := json.Marshal(a)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))[:16]
}

func (b *build) pageFingerprintExtras(ctx context.Context, cards []model.SectionCard, links []availableLink, partitionIDs []string) []string {
	var extras []string
	if b.Meta != nil {
		books := map[string]bool{}
		for _, c := range cards {
			if strings.TrimSpace(c.BookID) != "" {
				books[c.BookID] = true
			}
		}
		bookIDs := slices.Sorted(maps.Keys(books))
		var graphParts []string
		for _, bookID := range bookIDs {
			units, uErr := safeMeta(func() ([]model.EvidenceUnit, error) { return b.Meta.ListUnitsByBook(ctx, bookID) })
			edges, eErr := safeMeta(func() ([]model.EvidenceEdge, error) { return b.Meta.ListEdgesByBook(ctx, bookID) })
			if uErr != nil || eErr != nil || (len(units) == 0 && len(edges) == 0) {
				continue
			}
			slices.SortFunc(units, func(a, c model.EvidenceUnit) int { return strings.Compare(a.ID, c.ID) })
			slices.SortFunc(edges, func(a, c model.EvidenceEdge) int { return strings.Compare(a.ID, c.ID) })
			data, err := json.Marshal(struct {
				Units []model.EvidenceUnit `json:"units"`
				Edges []model.EvidenceEdge `json:"edges"`
			}{units, edges})
			if err != nil {
				continue
			}
			sum := sha256.Sum256(data)
			graphParts = append(graphParts, fmt.Sprintf("%s:%x", bookID, sum[:12]))
		}
		if len(graphParts) > 0 {
			extras = append(extras, "reading_graph="+strings.Join(graphParts, ","))
		}
	}
	if len(links) > 0 {
		filtered := make([]availableLink, 0, len(links))
		for _, l := range links {
			if l.Slug == "index" || l.Slug == "log" {
				continue
			}
			filtered = append(filtered, l)
		}
		if len(filtered) > 0 {
			slices.SortFunc(filtered, func(a, c availableLink) int {
				if a.Slug != c.Slug {
					return strings.Compare(a.Slug, c.Slug)
				}
				return strings.Compare(a.Title, c.Title)
			})
			data, err := json.Marshal(filtered)
			if err == nil {
				sum := sha256.Sum256(data)
				extras = append(extras, fmt.Sprintf("links=%x", sum[:12]))
			}
		}
	}
	if len(partitionIDs) > 0 {
		ids := slices.Clone(partitionIDs)
		slices.Sort(ids)
		extras = append(extras, "partitions="+strings.Join(ids, ","))
	}
	return extras
}

func activeManifestPartitionIDs(m *model.PagePartitionManifest) []string {
	if m == nil {
		return nil
	}
	var ids []string
	for _, e := range m.Entries {
		if !e.Retired && e.PartitionID != "" {
			ids = append(ids, e.PartitionID)
		}
	}
	slices.Sort(ids)
	return ids
}

func partitionManifestPath(lib *library.Library, pageType, hubSlug string, cards []model.SectionCard) string {
	rev := ""
	bookID := hubSlug
	for _, c := range cards {
		if rev == "" && strings.TrimSpace(c.RevisionID) != "" {
			rev = strings.TrimSpace(c.RevisionID)
		}
		if bookID == hubSlug && strings.TrimSpace(c.BookID) != "" {
			bookID = strings.TrimSpace(c.BookID)
		}
	}
	if pageType == "source" {
		if rev == "" {
			rev = "latest"
		}
		return filepath.Join(lib.Root, "build", "reading", bookID, rev, "partitions.json")
	}
	return filepath.Join(lib.Root, "build", "partitions", hubSlug+".json")
}

func (b *build) manifestPathFor(ctx context.Context, pageType, hubSlug string, cards []model.SectionCard) string {
	if pageType != "source" {
		return partitionManifestPath(b.Lib, pageType, hubSlug, cards)
	}
	rev := ""
	bookID := hubSlug
	for _, c := range cards {
		if rev == "" && strings.TrimSpace(c.RevisionID) != "" {
			rev = strings.TrimSpace(c.RevisionID)
		}
		if strings.TrimSpace(c.BookID) != "" {
			bookID = strings.TrimSpace(c.BookID)
			break
		}
	}
	if b.Meta != nil && (rev == "" || bookID == hubSlug) {
		if bk, err := safeMeta(func() (*model.Book, error) { return b.Meta.GetBook(ctx, bookID) }); err == nil && bk != nil {
			if rev == "" && strings.TrimSpace(bk.ActiveRevID) != "" {
				rev = strings.TrimSpace(bk.ActiveRevID)
			}
		}
	}
	if rev == "" {
		rev = "latest"
	}
	return filepath.Join(b.Lib.Root, "build", "reading", bookID, rev, "partitions.json")
}

func loadPartitionManifest(path string) (*model.PagePartitionManifest, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &model.PagePartitionManifest{Entries: []model.PagePartitionEntry{}}, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return &model.PagePartitionManifest{Entries: []model.PagePartitionEntry{}}, true, nil
	}
	var m model.PagePartitionManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, true, fmt.Errorf("parse partition manifest %s: %w", path, err)
	}
	if m.Entries == nil {
		m.Entries = []model.PagePartitionEntry{}
	}
	return &m, true, nil
}

func fingerprintMode(fp string) string {
	for _, marker := range []string{"|mode=", "\nmode="} {
		if idx := strings.LastIndex(fp, marker); idx >= 0 {
			rest := fp[idx+len(marker):]
			if cut := strings.IndexAny(rest, "\n| "); cut >= 0 {
				rest = rest[:cut]
			}
			if mode := strings.TrimSpace(rest); mode != "" {
				return mode
			}
		}
	}
	return ""
}

func isProtectedFullOrDeepPage(old *model.WikiPage) bool {
	if old == nil {
		return false
	}
	switch fingerprintMode(old.Frontmatter.BuildFingerprint) {
	case "full", "deep":
		return true
	case "inspect", "preview":
		return len(old.Frontmatter.Subpages) > 0
	}
	// Legacy machine-built pages carry a plain hash without an encoded mode;
	// treat them as published (full) pages rather than downgrading them.
	if strings.TrimSpace(old.Frontmatter.BuildFingerprint) != "" {
		return true
	}
	return len(old.Frontmatter.Subpages) > 0
}

type partitionCandidate struct {
	partitionID  string
	slug         string
	title        string
	num          int
	sectionIDs   map[string]bool
	anchorIDs    map[string]bool
	sourceHashes []string
	legacy       bool
}

type partitionAssignment struct {
	partitionID string
	slug        string
	title       string
	num         int
	sectionIDs  []string
	anchorIDs   []string
}

type partitionPlan struct {
	manifestPath  string
	manifest      model.PagePartitionManifest
	entries       []model.PagePartitionEntry
	activeIDs     []string
	assignments   []partitionAssignment
	staleSlugs    []string
	preserveSlugs map[string]bool
}

func setOf(values ...string) map[string]bool {
	out := map[string]bool{}
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			out[v] = true
		}
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func overlapCount(a, b map[string]bool) int {
	if len(a) > len(b) {
		a, b = b, a
	}
	n := 0
	for k := range a {
		if b[k] {
			n++
		}
	}
	return n
}

func (b *build) planPartitions(ctx context.Context, hubSlug, pageType string, schema model.PageTypeSchema, allCards []model.SectionCard, groups [][]model.SectionCard, titles []string) (*partitionPlan, error) {
	manifestPath := b.manifestPathFor(ctx, pageType, hubSlug, allCards)
	oldManifest, _, err := loadPartitionManifest(manifestPath)
	if err != nil {
		return nil, err
	}
	plan := &partitionPlan{
		manifestPath: manifestPath,
		manifest: model.PagePartitionManifest{
			BookID: oldManifest.BookID, RevisionID: oldManifest.RevisionID,
		},
		preserveSlugs: map[string]bool{},
	}
	if len(allCards) > 0 {
		if plan.manifest.BookID == "" {
			plan.manifest.BookID = allCards[0].BookID
		}
		if plan.manifest.RevisionID == "" {
			for _, c := range allCards {
				if strings.TrimSpace(c.RevisionID) != "" {
					plan.manifest.RevisionID = c.RevisionID
					break
				}
			}
		}
	}
	activeByPID := map[string]model.PagePartitionEntry{}
	manifestSlugs := map[string]bool{}
	maxNum := 0
	for _, e := range oldManifest.Entries {
		if e.SubpageNum > maxNum {
			maxNum = e.SubpageNum
		}
		if e.Slug != "" {
			manifestSlugs[e.Slug] = true
		}
		if !e.Retired && e.PartitionID != "" {
			activeByPID[e.PartitionID] = e
		}
	}
	dir := filepath.Join(b.Lib.WikiDir(), schema.Directory)
	entries, readErr := os.ReadDir(dir)
	if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
		return nil, readErr
	}
	prefix := hubSlug + "_d"
	// Current card hashes map back to section IDs for matching legacy pages.
	hashToSection := map[string]string{}
	for _, c := range allCards {
		if _, _, hErr := cardHashes([]model.SectionCard{c}); hErr == nil {
			_, h, _ := cardHashes([]model.SectionCard{c})
			if h != "" {
				hashToSection[h] = c.SectionID
			}
		}
	}
	var candidates []*partitionCandidate
	for _, e := range oldManifest.Entries {
		if e.Retired || e.PartitionID == "" {
			continue
		}
		c := &partitionCandidate{
			partitionID: e.PartitionID, slug: e.Slug, title: e.Title, num: e.SubpageNum,
			sectionIDs: setOf(e.SectionIDs...), anchorIDs: setOf(e.AnchorIDs...),
		}
		if p, pErr := readPage(b.Lib, filepath.Join(schema.Directory, e.Slug+".md")); pErr == nil && p != nil {
			c.sourceHashes = append(c.sourceHashes, p.Frontmatter.SourceCardHashes...)
			for _, h := range p.Frontmatter.SourceCardHashes {
				if sid := hashToSection[h]; sid != "" {
					c.sectionIDs[sid] = true
				}
			}
			for _, id := range p.AnchorIDs {
				if id != "" {
					c.anchorIDs[id] = true
				}
			}
			for _, id := range p.Frontmatter.Anchors {
				if id != "" {
					c.anchorIDs[id] = true
				}
			}
		}
		candidates = append(candidates, c)
	}
	for _, ent := range entries {
		if ent.IsDir() || filepath.Ext(ent.Name()) != ".md" {
			continue
		}
		name := strings.TrimSuffix(ent.Name(), ".md")
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		numStr := strings.TrimPrefix(name, prefix)
		if numStr == "" {
			continue
		}
		if _, convErr := strconv.Atoi(numStr); convErr != nil {
			continue
		}
		num, _ := strconv.Atoi(numStr)
		if num > maxNum {
			maxNum = num
		}
		if manifestSlugs[name] {
			continue
		}
		page, pErr := readPage(b.Lib, filepath.Join(schema.Directory, ent.Name()))
		if pErr != nil || page == nil {
			continue
		}
		c := &partitionCandidate{
			slug: name, num: num, legacy: true,
			sectionIDs: setOf(), anchorIDs: setOf(),
			sourceHashes: append([]string(nil), page.Frontmatter.SourceCardHashes...),
		}
		for _, h := range page.Frontmatter.SourceCardHashes {
			if sid := hashToSection[h]; sid != "" {
				c.sectionIDs[sid] = true
			}
		}
		for _, id := range page.AnchorIDs {
			if id != "" {
				c.anchorIDs[id] = true
			}
		}
		for _, id := range page.Frontmatter.Anchors {
			if id != "" {
				c.anchorIDs[id] = true
			}
		}
		// Fallback: infer section/anchor overlap from the page's source cards.
		if len(c.sectionIDs) == 0 && len(c.anchorIDs) == 0 {
			for _, card := range allCards {
				if card.SectionID != "" && strings.Contains(page.Body, card.SectionID) {
					c.sectionIDs[card.SectionID] = true
				}
			}
		}
		candidates = append(candidates, c)
	}
	nextNum := maxNum + 1
	assignedSlugs := map[string]bool{}
	matchedOldPID := map[string]bool{}
	usedLegacy := map[string]bool{}
	var assignments []partitionAssignment
	var groupSets []struct {
		sections map[string]bool
		anchors  map[string]bool
		title    string
		pid      string
	}
	for idx, group := range groups {
		secSet := setOf()
		ancSet := setOf()
		for _, card := range group {
			if card.SectionID != "" {
				secSet[card.SectionID] = true
			}
			for _, cl := range card.Claims {
				if cl.AnchorID != "" {
					ancSet[cl.AnchorID] = true
				}
			}
		}
		secIDs := sortedKeys(secSet)
		ancIDs := sortedKeys(ancSet)
		pid := model.MintPersistentID("part", hubSlug, strings.Join(secIDs, "\x1f"), strings.Join(ancIDs, "\x1f"))
		for slices.ContainsFunc(groupSets, func(g struct {
			sections map[string]bool
			anchors  map[string]bool
			title    string
			pid      string
		}) bool {
			return g.pid == pid
		}) {
			pid = model.MintPersistentID("part", hubSlug, pid, strconv.Itoa(idx))
		}
		title := fmt.Sprintf("%s：维度 %d", hubSlug, idx+1)
		if idx < len(titles) && strings.TrimSpace(titles[idx]) != "" {
			title = strings.TrimSpace(titles[idx])
		}
		groupSets = append(groupSets, struct {
			sections map[string]bool
			anchors  map[string]bool
			title    string
			pid      string
		}{secSet, ancSet, title, pid})
	}
	// Map hashes of any current group to its section IDs so legacy pages
	// recording a multi-card SourceCardHashes group still match by overlap.
	groupHashSections := map[string]map[string]bool{}
	groupHashAnchors := map[string]map[string]bool{}
	for gi, group := range groups {
		if gi >= len(groupSets) {
			break
		}
		_, gh, hErr := cardHashes(group)
		if hErr == nil && gh != "" {
			groupHashSections[gh] = groupSets[gi].sections
			groupHashAnchors[gh] = groupSets[gi].anchors
		}
	}
	for _, cand := range candidates {
		for _, h := range cand.sourceHashes {
			if secs, ok := groupHashSections[h]; ok {
				for sid := range secs {
					cand.sectionIDs[sid] = true
				}
				if ancs := groupHashAnchors[h]; ancs != nil {
					for aid := range ancs {
						cand.anchorIDs[aid] = true
					}
				}
			}
		}
	}
	for _, g := range groupSets {
		pid, secSet, ancSet, title := g.pid, g.sections, g.anchors, g.title
		slug := ""
		num := 0
		if oldEntry, ok := activeByPID[pid]; ok {
			slug = oldEntry.Slug
			num = oldEntry.SubpageNum
			matchedOldPID[pid] = true
		} else {
			// Legacy matching: unique section/anchor overlap, keep ambiguous pages.
			bestScore := 0
			var best []*partitionCandidate
			for _, cand := range candidates {
				if !cand.legacy || usedLegacy[cand.slug] {
					continue
				}
				score := overlapCount(secSet, cand.sectionIDs) + overlapCount(ancSet, cand.anchorIDs)
				if score <= 0 {
					continue
				}
				if score > bestScore {
					bestScore = score
					best = []*partitionCandidate{cand}
				} else if score == bestScore {
					best = append(best, cand)
				}
			}
			if len(best) == 1 {
				cand := best[0]
				slug = cand.slug
				num = cand.num
				usedLegacy[slug] = true
			} else if len(best) > 1 {
				for _, cand := range best {
					plan.preserveSlugs[cand.slug] = true
				}
			}
		}
		if slug == "" || num == 0 {
			// Fresh monotonically increasing _dN; retired numbers are never reused.
			for {
				slug = fmt.Sprintf("%s_d%d", hubSlug, nextNum)
				num = nextNum
				nextNum++
				if !manifestSlugs[slug] && !assignedSlugs[slug] && !plan.preserveSlugs[slug] {
					if _, statErr := os.Stat(filepath.Join(dir, slug+".md")); errors.Is(statErr, os.ErrNotExist) {
						break
					}
				}
			}
		}
		assignedSlugs[slug] = true
		assignment := partitionAssignment{
			partitionID: pid, slug: slug, title: title, num: num,
			sectionIDs: sortedKeys(secSet), anchorIDs: sortedKeys(ancSet),
		}
		assignments = append(assignments, assignment)
	}
	// Build final entries: updated active entries + retired old entries + fresh legacy.
	finalByPID := map[string]model.PagePartitionEntry{}
	for _, a := range assignments {
		finalByPID[a.partitionID] = model.PagePartitionEntry{
			PartitionID: a.partitionID, SubpageNum: a.num, Slug: a.slug, Title: a.title,
			SectionIDs: a.sectionIDs, AnchorIDs: a.anchorIDs, Retired: false,
		}
	}
	for _, old := range oldManifest.Entries {
		if old.PartitionID == "" {
			continue
		}
		if _, activeNow := finalByPID[old.PartitionID]; activeNow {
			continue
		}
		old.Retired = true
		if old.Slug != "" && !assignedSlugs[old.Slug] {
			plan.staleSlugs = append(plan.staleSlugs, old.Slug)
		}
		finalByPID[old.PartitionID] = old
	}
	for _, cand := range candidates {
		if !cand.legacy {
			continue
		}
		if usedLegacy[cand.slug] || assignedSlugs[cand.slug] || manifestSlugs[cand.slug] {
			continue
		}
		if plan.preserveSlugs[cand.slug] {
			continue
		}
		plan.staleSlugs = append(plan.staleSlugs, cand.slug)
	}
	var finalEntries []model.PagePartitionEntry
	for _, e := range finalByPID {
		finalEntries = append(finalEntries, e)
	}
	slices.SortFunc(finalEntries, func(a, c model.PagePartitionEntry) int {
		if a.SubpageNum != c.SubpageNum {
			return a.SubpageNum - c.SubpageNum
		}
		if a.PartitionID != c.PartitionID {
			return strings.Compare(a.PartitionID, c.PartitionID)
		}
		return strings.Compare(a.Slug, c.Slug)
	})
	plan.entries = finalEntries
	plan.manifest.Entries = finalEntries
	plan.assignments = assignments
	plan.activeIDs = activeManifestPartitionIDs(&plan.manifest)
	slices.Sort(plan.staleSlugs)
	plan.staleSlugs = slices.Compact(plan.staleSlugs)
	return plan, nil
}

func (b *build) finalizePartitionPlan(ctx context.Context, schema model.PageTypeSchema, plan *partitionPlan) error {
	if plan == nil {
		return nil
	}
	wikiDir := b.Lib.WikiDir()
	for _, stale := range plan.staleSlugs {
		rel := filepath.Join(schema.Directory, stale+".md")
		page, err := readPage(b.Lib, rel)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			continue
		}
		if wiki.HasHumanEdits(page) {
			b.s4Mu.Lock()
			if b.activeSlugs == nil {
				b.activeSlugs = map[string]bool{}
			}
			b.activeSlugs[page.Slug] = true
			b.s4Mu.Unlock()
			continue
		}
		_ = archivePage(wikiDir, rel)
	}
	for slug := range plan.preserveSlugs {
		b.s4Mu.Lock()
		if b.activeSlugs == nil {
			b.activeSlugs = map[string]bool{}
		}
		b.activeSlugs[slug] = true
		b.s4Mu.Unlock()
	}
	if plan.manifestPath == "" {
		return nil
	}
	data, err := json.MarshalIndent(plan.manifest, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(plan.manifestPath, append(data, '\n'))
}

func (b *build) hasPartitionArtifacts(schema model.PageTypeSchema, hubSlug string, old *model.WikiPage, manifestPath string) bool {
	if _, err := os.Stat(manifestPath); err == nil {
		return true
	}
	if old != nil && len(old.Frontmatter.Subpages) > 0 {
		return true
	}
	dir := filepath.Join(b.Lib.WikiDir(), schema.Directory)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	prefix := hubSlug + "_d"
	for _, ent := range entries {
		if ent.IsDir() || filepath.Ext(ent.Name()) != ".md" {
			continue
		}
		name := strings.TrimSuffix(ent.Name(), ".md")
		if strings.HasPrefix(name, prefix) {
			if _, err := strconv.Atoi(strings.TrimPrefix(name, prefix)); err == nil {
				return true
			}
		}
	}
	return false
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
		if err == nil {
			if rErr := b.refreshReadingViewWikiSlugs(ctx, fm, p.cards, nil); rErr != nil {
				return rErr
			}
		}
		return err
	}
	isSubpage := reSubpageSlug.MatchString(fm.Slug)
	if b.mode == "inspect" && old != nil && isProtectedFullOrDeepPage(old) {
		// Inspect is read-only over published full/deep pages and their subpages.
		if b.Meta != nil {
			return b.syncPage(ctx, old)
		}
		return nil
	}
	allCards := slices.Clone(p.cards)
	dbActiveAnchors := map[string]bool{}
	packEligibleAnchors := map[string]bool{}
	var anchorStatusParts []string
	if b.Meta != nil {
		seenStatus := map[string]bool{}
		for _, card := range allCards {
			for _, cl := range card.Claims {
				if cl.AnchorID == "" || seenStatus[cl.AnchorID] {
					continue
				}
				seenStatus[cl.AnchorID] = true
				a, aErr := safeMeta(func() (*model.Anchor, error) { return b.Meta.GetAnchor(ctx, cl.AnchorID) })
				if aErr == nil && a != nil && a.Status == model.AnchorActive {
					// Active drifted anchors remain eligible for an explicit
					// attribution_drift omission in evidence packs, but never for
					// citable evidence contexts.
					packEligibleAnchors[cl.AnchorID] = true
				}
				if aErr == nil && a != nil && a.Status == model.AnchorActive && !a.AttributionDrift {
					dbActiveAnchors[cl.AnchorID] = true
					part := cl.AnchorID + ":1"
					if h := attributionSnapshotHash(a.Attribution); h != "" {
						part += ":attr=" + h
					}
					anchorStatusParts = append(anchorStatusParts, part)
				} else if aErr == nil && a != nil && a.AttributionDrift {
					anchorStatusParts = append(anchorStatusParts, cl.AnchorID+":drift")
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
					packEligibleAnchors[cl.AnchorID] = true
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
	manifestPath := ""
	manifestExists := false
	var existingManifest *model.PagePartitionManifest
	if !isSubpage {
		manifestPath = b.manifestPathFor(ctx, fm.PageType, p.fm.Slug, allCards)
		if m, exists, mErr := loadPartitionManifest(manifestPath); mErr == nil {
			manifestExists = exists
			if exists {
				existingManifest = m
			}
		} else {
			return mErr
		}
	}
	prePartitionIDs := activeManifestPartitionIDs(existingManifest)
	if isSubpage && p.partitionID != "" {
		prePartitionIDs = []string{p.partitionID}
	}
	originalLinks := slices.Clone(links)
	preExtras := b.pageFingerprintExtras(ctx, allCards, originalLinks, prePartitionIDs)
	fm.BuildFingerprint = buildPageFingerprint(
		fm, file, b.Lib.Prompts[file], b.Lib.Prompts["s4_patch.md"],
		b.Lib.Config.LLM.StrongModel, b.Lib.Config.Library.OutputLanguage, schema.Description,
		schema.Sections, b.Lib.WikiRules.StanceValues, b.Lib.WikiRules.EpistemicLabels,
		b.Lib.WikiRules.RequireAnchorInClaim, strings.Join(anchorStatusParts, ","), maxCards, b.mode,
		preExtras...,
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
			if err == nil {
				if rErr := b.refreshReadingViewWikiSlugs(ctx, fm, allCards, nil); rErr != nil {
					return rErr
				}
			}
			return err
		}
	}

	var hubSubpages []availableLink
	var partPlan *partitionPlan
	var subgroups [][]model.SectionCard
	var subNames []string
	if !isSubpage && b.mode != "inspect" && maxCards > 0 && len(allCards) > maxCards {
		if fm.PageType == "source" && (b.mode == "full" || b.mode == "deep") {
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
	}
	shouldPlan := !isSubpage && b.mode != "inspect" && (len(subgroups) >= 2 || manifestExists || b.hasPartitionArtifacts(schema, p.fm.Slug, old, manifestPath))
	if shouldPlan {
		var planGroups [][]model.SectionCard
		var planTitles []string
		if len(subgroups) >= 2 {
			planGroups, planTitles = subgroups, subNames
		}
		var planErr error
		partPlan, planErr = b.planPartitions(ctx, p.fm.Slug, fm.PageType, schema, allCards, planGroups, planTitles)
		if planErr != nil {
			return planErr
		}
	}
	if len(subgroups) >= 2 && partPlan != nil && len(partPlan.assignments) == len(subgroups) {
		subSpecs := make([]pageSpec, len(subgroups))
		fm.Subpages = make([]string, 0, len(subgroups))
		for idx, subCards := range subgroups {
			assign := partPlan.assignments[idx]
			subSlug := assign.slug
			subTitle := assign.title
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
				cards:       subCards,
				concept:     p.concept,
				partitionID: assign.partitionID,
			}
			hubSubpages = append(hubSubpages, availableLink{Slug: subSlug, Title: schema.TitlePrefix + subTitle, PageType: fm.PageType})
		}
		subErrs := make([]error, len(subSpecs))
		var subWG sync.WaitGroup
		for idx, sp := range subSpecs {
			subWG.Go(func() {
				if err := b.compilePage(ctx, sp, schema, originalLinks, extractedByBook); err != nil {
					subErrs[idx] = fmt.Errorf("%s: %w", sp.fm.Slug, err)
				}
			})
		}
		subWG.Wait()
		if err := errors.Join(subErrs...); err != nil {
			return err
		}
		links = append(links, hubSubpages...)
	} else if partPlan != nil {
		fm.Subpages = nil
	}
	if partPlan != nil {
		// Store the planned member partition IDs in the hub fingerprint.
		fm.BuildFingerprint = buildPageFingerprint(
			fm, file, b.Lib.Prompts[file], b.Lib.Prompts["s4_patch.md"],
			b.Lib.Config.LLM.StrongModel, b.Lib.Config.Library.OutputLanguage, schema.Description,
			schema.Sections, b.Lib.WikiRules.StanceValues, b.Lib.WikiRules.EpistemicLabels,
			b.Lib.WikiRules.RequireAnchorInClaim, strings.Join(anchorStatusParts, ","), maxCards, b.mode,
			b.pageFingerprintExtras(ctx, allCards, originalLinks, partPlan.activeIDs)...,
		)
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
				// Link-map/fingerprint refresh with no changed cards needs a clean
				// full compile; incremental patch expects changed-card input.
				file = "s4_compile.md"
				existing = ""
				inputs = p.cards
			}
		}
	}
	if p.concept != nil && (fm.PageType == "concept" || fm.PageType == "entity" || fm.PageType == "work") {
		if narrowed := scopeCardsForConcept(*p.concept, inputs); len(narrowed) > 0 {
			inputs = narrowed
		}
	}
	packsInputs := filterCardsToActiveAnchors(inputs, packEligibleAnchors, b.Lib.WikiRules.RequireAnchorInClaim)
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
	evidencePacks, packsOmittedAnchors, packsOmittedCount := b.buildEvidencePacks(ctx, packsInputs, sourceLabel)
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
				contextMap, reason := b.evidenceContextForAnchor(ctx, cl.AnchorID, card.BookID, sourceLabel(card.BookID, ""))
				if contextMap != nil {
					contextMap["book_title"] = firstNonEmptyString(fmt.Sprint(contextMap["book_title"]), "")
					contextMap["source_label"] = firstNonEmptyString(fmt.Sprint(contextMap["source_label"]), sourceLabel(card.BookID, ""))
					evidenceContexts = append(evidenceContexts, contextMap)
					continue
				}
				if reason == "" {
					reason = "window_unavailable"
				}
				omittedContexts++
				omittedEvidence = append(omittedEvidence, map[string]string{
					"anchor_id":   cl.AnchorID,
					"card_id":     card.CardID,
					"proposition": cl.Proposition,
					"reason":      reason,
				})
			}
		}
	}
	payloadMap := map[string]any{
		"title": fm.Title, "slug": fm.Slug, "page_type": fm.PageType,
		"description": schema.Description, "sections": schema.Sections,
		"existing_body": existing, "cards": inputs, "available_links": links,
		"hub_subpages": hubSubpages, "removed_anchors": removedAnchors, "removed_cards_count": removedCardsCount,
		"build_mode": b.mode, "book_coverage": coverage,
		"language": b.Lib.Config.Library.OutputLanguage,
	}
	if len(evidenceContexts) > 0 {
		payloadMap["evidence_contexts"] = evidenceContexts
	}
	if len(evidencePacks) > 0 {
		payloadMap["evidence_packs"] = evidencePacks
	}
	if len(packsOmittedAnchors) > 0 {
		payloadMap["evidence_packs_omitted"] = packsOmittedCount
		payloadMap["evidence_packs_omitted_anchors"] = packsOmittedAnchors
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
	if len(evidencePacks) > 0 {
		formatInstr += " 编研时优先参考 evidence_packs：按 definitions/supporting/qualifiers/counterarguments 组装定义、支持、限定条件与反方/反例；每个块记录保留 zone/contributor/contributor_role/block_kind/text 与关联 footnotes。缺少关键支持证据或归属漂移时应缩窄或悬置断言，并在正文诚实标注，不得脑补或越过限定条件。"
		if packsOmittedCount > 0 {
			formatInstr += " evidence_packs_omitted_anchors 已列出因批次上限未展开的锚点，不得把未展开视为不存在。"
		}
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
	if err := b.savePageScoped(ctx, rel, latest, fm, body, hashes, allowedAnchors); err != nil {
		return err
	}
	if partPlan != nil {
		if err := b.finalizePartitionPlan(ctx, schema, partPlan); err != nil {
			return err
		}
	}
	if err := b.refreshReadingViewWikiSlugs(ctx, fm, allCards, partPlan); err != nil {
		return err
	}
	return nil
}

func (b *build) refreshReadingViewWikiSlugs(ctx context.Context, fm model.WikiFrontmatter, cards []model.SectionCard, plan *partitionPlan) error {
	if b == nil || b.Lib == nil || b.mode == "inspect" || fm.PageType != "source" || reSubpageSlug.MatchString(fm.Slug) {
		return nil
	}
	bookID := strings.TrimSpace(fm.Slug)
	if bookID == "" {
		return nil
	}
	revID := ""
	for _, card := range cards {
		if revID == "" && strings.TrimSpace(card.RevisionID) != "" {
			revID = strings.TrimSpace(card.RevisionID)
		}
	}
	if revID == "" && b.Meta != nil {
		if bk, err := safeMeta(func() (*model.Book, error) { return b.Meta.GetBook(ctx, bookID) }); err == nil && bk != nil {
			revID = strings.TrimSpace(bk.ActiveRevID)
		}
	}
	if revID == "" {
		return nil
	}
	partitionSlugs := map[string]string{}
	if plan != nil {
		for _, assign := range plan.assignments {
			slug := strings.TrimSpace(assign.slug)
			if slug == "" {
				continue
			}
			for _, sid := range assign.sectionIDs {
				if sid != "" {
					partitionSlugs[sid] = slug
				}
			}
		}
	}
	return RefreshReadingViewWikiSlugs(b.Lib, bookID, revID, fm.Slug, partitionSlugs)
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

func fallbackDeterministicCardSplit(title string, cards []model.SectionCard, maxCards int) ([][]model.SectionCard, []string) {
	sorted := slices.Clone(cards)
	slices.SortFunc(sorted, func(a, c model.SectionCard) int {
		if cmp := strings.Compare(a.BookID, c.BookID); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.SectionID, c.SectionID); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.CardID, c.CardID)
	})
	chunkSize := maxCards
	if chunkSize <= 0 || chunkSize >= len(sorted) {
		chunkSize = max(1, (len(sorted)+1)/2)
	}
	var groups [][]model.SectionCard
	var names []string
	for i := 0; i < len(sorted); i += chunkSize {
		end := min(i+chunkSize, len(sorted))
		chunk := sorted[i:end]
		groups = append(groups, chunk)
		names = append(names, fmt.Sprintf("%s：分论 %d", title, len(groups)))
	}
	if len(groups) < 2 {
		return nil, nil
	}
	return groups, names
}

func (b *build) splitCardsBySubdimension(ctx context.Context, title string, cards []model.SectionCard, maxCards int) ([][]model.SectionCard, []string, error) {
	if len(cards) <= 4 {
		return nil, nil, nil
	}
	sortedCards := slices.Clone(cards)
	slices.SortFunc(sortedCards, func(a, c model.SectionCard) int {
		if cmp := strings.Compare(a.BookID, c.BookID); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.SectionID, c.SectionID); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.CardID, c.CardID)
	})
	cardByID := make(map[string]model.SectionCard, len(sortedCards))
	type cardBrief struct {
		CardID  string `json:"card_id"`
		BookID  string `json:"book_id"`
		Heading string `json:"heading,omitempty"`
		Summary string `json:"summary"`
	}
	briefs := make([]cardBrief, len(sortedCards))
	for i, c := range sortedCards {
		cardByID[c.CardID] = c
		sum := strings.TrimSpace(c.Summary)
		if rs := []rune(sum); len(rs) > 240 {
			sum = string(rs[:240])
		}
		briefs[i] = cardBrief{
			CardID:  c.CardID,
			BookID:  c.BookID,
			Heading: strings.Join(c.HeadingPath, " / "),
			Summary: sum,
		}
	}

	targetK := 2
	if maxCards > 0 {
		targetK = max(2, (len(sortedCards)+maxCards-1)/maxCards)
	}

	type rawGroup struct {
		Title   string   `json:"title"`
		CardIDs []string `json:"card_ids"`
	}
	var resp struct {
		Groups []rawGroup `json:"groups"`
	}
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"groups": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"title":    map[string]any{"type": "string"},
						"card_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					},
					"required": []string{"title", "card_ids"},
				},
			},
		},
		"required": []string{"groups"},
	}

	if b != nil && b.Provider != nil && b.Lib != nil {
		payload, _ := json.Marshal(map[string]any{
			"topic":               title,
			"target_groups":       targetK,
			"max_cards_per_group": maxCards,
			"cards":               briefs,
		})
		formatInstr := `请将所有卡片按语义子维度无遗漏、不重复地划分为至少 2 个子维度（每组尽量不超过 max_cards_per_group 张，并为每组拟定简明中文短名）。JSON: {"groups":[{"title":"子维度短名","card_ids":["card_1","card_2"]}]}`
		_, _ = b.chatWithSchema(ctx, "s3_name.md", formatInstr, string(payload), schema, &resp)
	}

	type parsedGroup struct {
		title string
		cards []model.SectionCard
	}
	seenID := make(map[string]bool, len(sortedCards))
	var validGroups []parsedGroup
	for _, g := range resp.Groups {
		var grpCards []model.SectionCard
		for _, id := range g.CardIDs {
			id = strings.TrimSpace(id)
			c, ok := cardByID[id]
			if !ok || seenID[id] {
				continue
			}
			seenID[id] = true
			grpCards = append(grpCards, c)
		}
		if len(grpCards) == 0 {
			continue
		}
		validGroups = append(validGroups, parsedGroup{
			title: strings.TrimSpace(g.Title),
			cards: grpCards,
		})
	}

	if len(validGroups) < 2 {
		fbCards, fbNames := fallbackDeterministicCardSplit(title, sortedCards, maxCards)
		return fbCards, fbNames, nil
	}

	// Deterministically place any omitted cards into existing under-capacity groups first,
	// or append overflow groups so coverage is 100% lossless.
	var omitted []model.SectionCard
	for _, c := range sortedCards {
		if !seenID[c.CardID] {
			omitted = append(omitted, c)
		}
	}
	for _, c := range omitted {
		placed := false
		if maxCards > 0 {
			bestIdx := -1
			for idx := range validGroups {
				if len(validGroups[idx].cards) < maxCards {
					if bestIdx < 0 || len(validGroups[idx].cards) < len(validGroups[bestIdx].cards) {
						bestIdx = idx
					}
				}
			}
			if bestIdx >= 0 {
				validGroups[bestIdx].cards = append(validGroups[bestIdx].cards, c)
				placed = true
			}
		} else {
			bestIdx := 0
			for idx := 1; idx < len(validGroups); idx++ {
				if len(validGroups[idx].cards) < len(validGroups[bestIdx].cards) {
					bestIdx = idx
				}
			}
			validGroups[bestIdx].cards = append(validGroups[bestIdx].cards, c)
			placed = true
		}
		if !placed {
			last := &validGroups[len(validGroups)-1]
			if maxCards > 0 && len(last.cards) < maxCards && strings.HasPrefix(last.title, title+"：补充") {
				last.cards = append(last.cards, c)
			} else {
				validGroups = append(validGroups, parsedGroup{
					title: fmt.Sprintf("%s：补充", title),
					cards: []model.SectionCard{c},
				})
			}
		}
	}

	// Split any group strictly exceeding maxCards.
	var subCards [][]model.SectionCard
	var subNames []string
	for idx, g := range validGroups {
		baseTitle := g.title
		if isInvalidTopicTitle(baseTitle) {
			baseTitle = fmt.Sprintf("%s：维度 %d", title, idx+1)
		}
		if maxCards <= 0 || len(g.cards) <= maxCards {
			subCards = append(subCards, g.cards)
			subNames = append(subNames, baseTitle)
			continue
		}
		part := 1
		for i := 0; i < len(g.cards); i += maxCards {
			end := min(i+maxCards, len(g.cards))
			chunk := g.cards[i:end]
			subCards = append(subCards, chunk)
			subNames = append(subNames, fmt.Sprintf("%s（%d）", baseTitle, part))
			part++
		}
	}
	if len(subCards) < 2 {
		fbCards, fbNames := fallbackDeterministicCardSplit(title, sortedCards, maxCards)
		return fbCards, fbNames, nil
	}
	return subCards, subNames, nil
}
