package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage/hnsw"
)

func fold(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}

type groups struct {
	parent map[string]string
	bans   [][]string
}

func (g groups) root(s string) string {
	s = strings.TrimSpace(s)
	if p, ok := g.parent[s]; ok && p != s {
		g.parent[s] = g.root(p)
		return g.parent[s]
	}
	return s
}

func (g groups) allowed(a, b string) bool {
	a, b = g.root(a), g.root(b)
	if a == b || a == "" || b == "" {
		return false
	}
	// Test current components, including aliases that have never appeared on a card.
	for _, ban := range g.bans {
		if len(ban) != 2 {
			continue
		}
		x, y := g.root(ban[0]), g.root(ban[1])
		if (a == x && b == y) || (a == y && b == x) {
			return false
		}
	}
	return true
}

func (g groups) join(a, b string) {
	if g.allowed(a, b) {
		g.parent[g.root(b)] = g.root(a)
	}
}

func cosine(a, b []float32) float64 {
	var dot, x, y float64
	for i, v := range a {
		p, q := float64(v), float64(b[i])
		dot += p * q
		x += p * p
		y += q * q
	}
	if x*y == 0 {
		return 0
	}
	return dot / math.Sqrt(x*y)
}

func sameKindCompatible(k1, k2 string) bool {
	a := strings.ToLower(strings.TrimSpace(k1))
	b := strings.ToLower(strings.TrimSpace(k2))
	if a == "" || b == "" || a == b {
		return true
	}
	group := func(k string) string {
		switch k {
		case "concept", "term", "event":
			return "concept"
		case "org", "organization":
			return "org"
		default:
			return k
		}
	}
	return group(a) == group(b)
}

type candidate struct {
	A        string `json:"a"`
	B        string `json:"b"`
	ContextA string `json:"context_a"`
	ContextB string `json:"context_b"`
}

var (
	reColonVerseRef  = regexp.MustCompile(`[\p{Han}A-Za-z]+\s*\d+\s*[：:︰]\s*\d+`)
	reHanNumVerseRef = regexp.MustCompile(`^[\p{Han}]{1,4}[一二三四五六七八九十百]+\d+(?:[-–—]\d+)?$`)
	reSectionLocator = regexp.MustCompile(`^第\s*[0-9一二三四五六七八九十百千]+\s*[章节篇卷回条款页]$`)
)

func isNoisyConceptSurface(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return true
	}
	hasLetter := false
	hasNonASCII := false
	for _, r := range s {
		if unicode.IsLetter(r) {
			hasLetter = true
		}
		if r > unicode.MaxASCII {
			hasNonASCII = true
		}
	}
	if !hasLetter {
		return true
	}
	if !hasNonASCII && len(s) <= 1 {
		return true
	}
	return reColonVerseRef.MatchString(s) || reHanNumVerseRef.MatchString(s) || reSectionLocator.MatchString(s)
}

var bilingualName = regexp.MustCompile(`([\p{Han}·]+|[A-Za-z][A-Za-z.'’-]*(?: +[A-Za-z][A-Za-z.'’-]*){0,5}) *[（(] *([\p{Han}·]+|[A-Za-z][A-Za-z.'’ -]*) *[）)]`)

func hasHan(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
}

// Parentheses nominate candidates even when the two scripts share no vector features.
func bilingualPairs(docs []*model.CanonicalDocument, cards []model.SectionCard, kinds map[string]string, g groups) map[[2]string]bool {
	pairs := map[[2]string]bool{}
	scan := func(text string) {
		for _, m := range bilingualName.FindAllStringSubmatch(text, -1) {
			a, c := m[1], strings.TrimSpace(m[2])
			if hasHan(a) == hasHan(c) {
				continue
			}
			// A preceding sentence may be captured with the name. Prefer the longest known suffix.
			for start := range a {
				if _, ok := kinds[a[start:]]; ok {
					a = a[start:]
					break
				}
			}
			if _, ok := kinds[a]; !ok {
				continue
			}
			if _, ok := kinds[c]; !ok {
				continue
			}
			a, c = g.root(a), g.root(c)
			if a > c {
				a, c = c, a
			}
			pairs[[2]string{a, c}] = true
		}
	}
	for _, doc := range docs {
		for _, block := range doc.Blocks {
			if strings.ContainsAny(block.RawText, "（(") {
				scan(block.RawText)
			}
		}
	}
	for _, card := range cards {
		scan(card.Summary)
		for _, claim := range card.Claims {
			scan(claim.Proposition)
			scan(claim.EvidenceQuote)
		}
		for _, m := range card.Mentions {
			scan(m.Surface)
		}
	}
	return pairs
}

type mentionOccurrence struct {
	surface string
	bookID  string
	kind    string
	summary string
	context string
}

const crossDomainContextMaxSim = 0.70

func tagTop(tag string) string {
	tag = strings.TrimSpace(tag)
	if i := strings.Index(tag, "/"); i >= 0 {
		return strings.TrimSpace(tag[:i])
	}
	return tag
}

func tagsOverlapDomain(a, b []string) bool {
	for _, x := range a {
		tx := tagTop(x)
		if tx == "" {
			continue
		}
		for _, y := range b {
			if tx == tagTop(y) {
				return true
			}
		}
	}
	return false
}

// tagsDomainDisjoint reports whether both sides carry tags from completely
// non-overlapping domains (top-level tags differ).
func tagsDomainDisjoint(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	return !tagsOverlapDomain(a, b)
}

func domainQualifier(tags []string) string {
	tops := map[string]bool{}
	for _, tag := range tags {
		if top := tagTop(tag); top != "" {
			tops[top] = true
		}
	}
	if len(tops) == 0 {
		return ""
	}
	return slices.Sorted(maps.Keys(tops))[0]
}

// detectDomainSplits splits same-surface concepts mentioned by books from
// completely disjoint tag domains when their surrounding card contexts are
// semantically far apart. Each sense gets a domain-qualified canonical name.
func (b *build) detectDomainSplits(ctx context.Context, occs []mentionOccurrence, classes map[string]model.BookClassification) (map[string]map[string]string, error) {
	bySurfaceBook := map[string]map[string][]string{}
	for _, o := range occs {
		if bySurfaceBook[o.surface] == nil {
			bySurfaceBook[o.surface] = map[string][]string{}
		}
		list := bySurfaceBook[o.surface][o.bookID]
		if len(list) < 3 && !slices.Contains(list, o.context) {
			bySurfaceBook[o.surface][o.bookID] = append(list, o.context)
		}
	}
	var surfaces []string
	for s, books := range bySurfaceBook {
		if len(books) < 2 {
			continue
		}
		ids := slices.Sorted(maps.Keys(books))
		ambiguous := false
		for i := 0; i < len(ids) && !ambiguous; i++ {
			for j := i + 1; j < len(ids); j++ {
				if tagsDomainDisjoint(classes[ids[i]].Tags, classes[ids[j]].Tags) {
					ambiguous = true
					break
				}
			}
		}
		if ambiguous {
			surfaces = append(surfaces, s)
		}
	}
	if len(surfaces) == 0 {
		return nil, nil
	}
	slices.Sort(surfaces)
	type ctxKey struct{ surface, book string }
	var keys []ctxKey
	var texts []string
	for _, s := range surfaces {
		for _, bookID := range slices.Sorted(maps.Keys(bySurfaceBook[s])) {
			keys = append(keys, ctxKey{s, bookID})
			texts = append(texts, s+"\n"+strings.Join(bySurfaceBook[s][bookID], "\n"))
		}
	}
	vecs, err := b.embed(ctx, texts)
	if err != nil {
		return nil, err
	}
	vecByKey := make(map[ctxKey][]float32, len(keys))
	for i, k := range keys {
		vecByKey[k] = vecs[i]
	}
	splits := map[string]map[string]string{}
	for _, s := range surfaces {
		ids := slices.Sorted(maps.Keys(bySurfaceBook[s]))
		parent := make([]int, len(ids))
		for i := range parent {
			parent[i] = i
		}
		var find func(int) int
		find = func(i int) int {
			for parent[i] != i {
				parent[i] = parent[parent[i]]
				i = parent[i]
			}
			return i
		}
		union := func(i, j int) {
			pi, pj := find(i), find(j)
			if pi != pj {
				parent[pj] = pi
			}
		}
		for i := 0; i < len(ids); i++ {
			for j := i + 1; j < len(ids); j++ {
				ti, tj := classes[ids[i]].Tags, classes[ids[j]].Tags
				if !tagsDomainDisjoint(ti, tj) {
					union(i, j)
					continue
				}
				if cosine(vecByKey[ctxKey{s, ids[i]}], vecByKey[ctxKey{s, ids[j]}]) >= crossDomainContextMaxSim {
					union(i, j)
				}
			}
		}
		groups := map[int][]int{}
		for i := range ids {
			root := find(i)
			groups[root] = append(groups[root], i)
		}
		if len(groups) <= 1 {
			continue
		}
		qualifiers := map[int]string{}
		for root, members := range groups {
			var tags []string
			for _, idx := range members {
				tags = append(tags, classes[ids[idx]].Tags...)
			}
			q := domainQualifier(tags)
			if q == "" {
				q = "其他"
			}
			qualifiers[root] = q
		}
		byBook := map[string]string{}
		for root, members := range groups {
			q := qualifiers[root]
			for _, idx := range members {
				byBook[ids[idx]] = s + "（领域：" + q + "）"
			}
		}
		splits[s] = byBook
	}
	return splits, nil
}

// filterCrossDomainPairs drops auto-merge candidates that come from disjoint
// tag domains whose associated card contexts are semantically far apart.
// Overlapping-domain candidates keep their normal cross-translation recall.
func (b *build) filterCrossDomainPairs(ctx context.Context, pairs [][2]string, rootTags map[string][]string, rootContexts map[string][]string) ([][2]string, error) {
	needed := map[string]bool{}
	for _, p := range pairs {
		if tagsDomainDisjoint(rootTags[p[0]], rootTags[p[1]]) {
			needed[p[0]] = true
			needed[p[1]] = true
		}
	}
	if len(needed) == 0 {
		return pairs, nil
	}
	surfaces := slices.Sorted(maps.Keys(needed))
	texts := make([]string, len(surfaces))
	for i, s := range surfaces {
		texts[i] = s + "\n" + strings.Join(rootContexts[s], "\n")
	}
	vecs, err := b.embed(ctx, texts)
	if err != nil {
		return nil, err
	}
	vecBySurface := make(map[string][]float32, len(surfaces))
	for i, s := range surfaces {
		vecBySurface[s] = vecs[i]
	}
	out := make([][2]string, 0, len(pairs))
	for _, p := range pairs {
		if tagsDomainDisjoint(rootTags[p[0]], rootTags[p[1]]) &&
			cosine(vecBySurface[p[0]], vecBySurface[p[1]]) < crossDomainContextMaxSim {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

func (b *build) mergeConcepts(ctx context.Context, cards []model.SectionCard) ([]model.Concept, map[string][]float32, error) {
	b.surfaceSplits = nil
	cards = slices.Clone(cards)
	slices.SortFunc(cards, func(a, c model.SectionCard) int {
		return strings.Compare(a.CardID, c.CardID)
	})
	existing, err := b.Meta.ListConcepts(ctx)
	if err != nil {
		return nil, nil, err
	}
	aliases, merges, _, err := library.LoadCuration(filepath.Join(b.Lib.Root, "curation"))
	if err != nil {
		return nil, nil, err
	}
	if len(aliases.Aliases) == 0 {
		aliases = b.Lib.Aliases
	}
	if len(merges.ForceMerge)+len(merges.DoNotMerge)+len(merges.Disambiguate) == 0 {
		merges = b.Lib.Merges
	}
	disambig := make(map[string]model.ConceptDisambiguateRule, len(merges.Disambiguate))
	var extraBans [][]string
	for _, rule := range merges.Disambiguate {
		term := strings.TrimSpace(rule.Term)
		if term == "" || len(rule.Senses) == 0 {
			continue
		}
		disambig[term] = rule
		if len(rule.Senses) > 1 {
			var senseNames []string
			for _, sense := range rule.Senses {
				if slug := strings.TrimSpace(sense.Slug); slug != "" {
					senseNames = append(senseNames, slug)
				}
			}
			for i := 0; i < len(senseNames); i++ {
				for j := i + 1; j < len(senseNames); j++ {
					extraBans = append(extraBans, []string{senseNames[i], senseNames[j]})
				}
			}
		}
	}
	bans := append(slices.Clone(merges.DoNotMerge), extraBans...)
	g := groups{parent: map[string]string{}, bans: bans}
	classes := b.bookClassifications(ctx)
	if len(classes) > 0 {
		cards = slices.DeleteFunc(cards, func(c model.SectionCard) bool {
			return classes[c.BookID].IndexOnly
		})
	}
	// Inferred mentions are not independent evidence for blocking cross-book aliases.
	for id, c := range classes {
		if c.TagSource == model.TagSourceAISuggested {
			c.Tags = nil
			classes[id] = c
		}
	}
	var occurrences []mentionOccurrence
	for _, c := range cards {
		cardText := c.Summary
		for _, cl := range c.Claims {
			cardText += " " + cl.Proposition
		}
		for _, m := range c.Mentions {
			s := strings.TrimSpace(m.Surface)
			if isNoisyConceptSurface(s) {
				continue
			}
			if rule, ok := disambig[s]; ok {
				if matched := matchDisambigSense(rule, cardText); matched != "" {
					s = matched
				}
			}
			occurrences = append(occurrences, mentionOccurrence{
				surface: s, bookID: c.BookID, kind: m.Kind,
				summary: strings.TrimSpace(c.Summary), context: cardText,
			})
		}
	}
	splits, err := b.detectDomainSplits(ctx, occurrences, classes)
	if err != nil {
		return nil, nil, err
	}
	if len(splits) > 0 {
		bookSplits := map[string]map[string]string{}
		for surface, byBook := range splits {
			for bookID, qualified := range byBook {
				if bookSplits[bookID] == nil {
					bookSplits[bookID] = map[string]string{}
				}
				bookSplits[bookID][surface] = qualified
			}
		}
		b.surfaceSplits = bookSplits
	}
	kinds, summaries := map[string]string{}, map[string]string{}
	kindVotes := map[string]map[string]int{}
	surfaceSnippets := map[string][]string{}
	surfaceBooks := map[string]map[string]bool{}
	surfaceTags := map[string]map[string]bool{}
	surfaceContexts := map[string][]string{}
	for _, occ := range occurrences {
		s := occ.surface
		if m := splits[occ.surface]; m != nil {
			if qualified := m[occ.bookID]; qualified != "" {
				s = qualified
			}
		}
		g.parent[s] = s
		if _, ok := kinds[s]; !ok {
			kinds[s] = ""
		}
		if k := strings.TrimSpace(occ.kind); k != "" {
			if kindVotes[s] == nil {
				kindVotes[s] = map[string]int{}
			}
			kindVotes[s][k]++
		}
		if tags := classes[occ.bookID].Tags; len(tags) > 0 {
			if surfaceTags[s] == nil {
				surfaceTags[s] = map[string]bool{}
			}
			for _, tag := range tags {
				surfaceTags[s][tag] = true
			}
		}
		if len(surfaceContexts[s]) < 4 && !slices.Contains(surfaceContexts[s], occ.context) {
			surfaceContexts[s] = append(surfaceContexts[s], occ.context)
		}
		if sum := occ.summary; sum != "" {
			if surfaceBooks[s] == nil {
				surfaceBooks[s] = map[string]bool{}
			}
			if len(surfaceSnippets[s]) < 3 && (!surfaceBooks[s][occ.bookID] || len(surfaceSnippets[s]) == 0) {
				surfaceBooks[s][occ.bookID] = true
				surfaceSnippets[s] = append(surfaceSnippets[s], sum)
				summaries[s] = strings.Join(surfaceSnippets[s], " | ")
			}
		}
	}
	for s, votes := range kindVotes {
		bestKind := ""
		bestVotes := -1
		for _, k := range slices.Sorted(maps.Keys(votes)) {
			if votes[k] > bestVotes {
				bestVotes = votes[k]
				bestKind = k
			}
		}
		kinds[s] = bestKind
	}
	// Keep compound mentions searchable while presenting their two names for adjudication.
	for _, surface := range slices.Sorted(maps.Keys(kinds)) {
		m := bilingualName.FindStringSubmatch(surface)
		if m == nil || m[0] != surface || hasHan(m[1]) == hasHan(m[2]) {
			continue
		}
		for _, part := range []string{m[1], strings.TrimSpace(m[2])} {
			if _, ok := kinds[part]; !ok {
				g.parent[part] = part
				kinds[part], summaries[part] = kinds[surface], summaries[surface]
			}
		}
		g.join(m[1], surface)
	}
	for _, name := range slices.Sorted(maps.Keys(aliases.Aliases)) {
		for _, alias := range aliases.Aliases[name] {
			g.join(name, alias)
		}
	}
	for _, set := range merges.ForceMerge {
		for i := 1; i < len(set); i++ {
			g.join(set[0], set[i])
		}
	}
	folded := map[string]string{}
	for _, s := range slices.Sorted(maps.Keys(g.parent)) {
		key := fold(s)
		if key == "" {
			continue
		}
		if first, ok := folded[key]; ok {
			g.join(first, s)
		} else {
			folded[key] = s
		}
	}
	roots := map[string]bool{}
	for _, s := range slices.Sorted(maps.Keys(kinds)) {
		root := g.root(s)
		roots[root] = true
		if summaries[root] == "" {
			summaries[root] = summaries[s]
		}
	}
	rootTags := map[string][]string{}
	for _, s := range slices.Sorted(maps.Keys(surfaceTags)) {
		tagSet := surfaceTags[s]
		root := g.root(s)
		set := map[string]bool{}
		for _, tag := range rootTags[root] {
			set[tag] = true
		}
		for tag := range tagSet {
			set[tag] = true
		}
		rootTags[root] = slices.Sorted(maps.Keys(set))
	}
	rootContexts := map[string][]string{}
	for _, s := range slices.Sorted(maps.Keys(surfaceContexts)) {
		root := g.root(s)
		if len(rootContexts[root]) >= 3 {
			continue
		}
		for _, ctxText := range surfaceContexts[s] {
			if len(rootContexts[root]) >= 3 {
				break
			}
			if !slices.Contains(rootContexts[root], ctxText) {
				rootContexts[root] = append(rootContexts[root], ctxText)
			}
		}
	}
	names := slices.Sorted(maps.Keys(roots))
	vecs, err := b.embed(ctx, names)
	if err != nil {
		return nil, nil, err
	}
	docs, err := b.documents(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	if len(classes) > 0 {
		docs = slices.DeleteFunc(docs, func(d *model.CanonicalDocument) bool {
			return d == nil || classes[d.Book.BookID].IndexOnly
		})
	}
	inline := bilingualPairs(docs, cards, kinds, g)
	s2Schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"merges": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
		},
		"required": []string{"merges"},
	}
	seenPair := map[[2]string]bool{}
	var candidatePairs [][2]string
	addPair := func(a, c string) {
		if a == c || a == "" || c == "" {
			return
		}
		if a > c {
			a, c = c, a
		}
		key := [2]string{a, c}
		if seenPair[key] || !g.allowed(a, c) {
			return
		}
		seenPair[key] = true
		candidatePairs = append(candidatePairs, key)
	}
	for p := range inline {
		if sameKindCompatible(kinds[p[0]], kinds[p[1]]) {
			addPair(p[0], p[1])
		}
	}
	neighbors, err := topKNeighbors(ctx, names, vecs, 12, 0.80)
	if err != nil {
		return nil, nil, err
	}
	for _, a := range names {
		for _, h := range neighbors[a] {
			if sameKindCompatible(kinds[a], kinds[h.ID]) {
				addPair(a, h.ID)
			}
		}
	}
	candidatePairs, err = b.filterCrossDomainPairs(ctx, candidatePairs, rootTags, rootContexts)
	if err != nil {
		return nil, nil, err
	}
	slices.SortFunc(candidatePairs, func(a, c [2]string) int {
		if a[0] != c[0] {
			return strings.Compare(a[0], c[0])
		}
		return strings.Compare(a[1], c[1])
	})

	const batchSize = 16
	var batches [][]candidate
	for i := 0; i < len(candidatePairs); i += batchSize {
		end := min(i+batchSize, len(candidatePairs))
		batch := make([]candidate, 0, end-i)
		for _, p := range candidatePairs[i:end] {
			batch = append(batch, candidate{p[0], p[1], summaries[p[0]], summaries[p[1]]})
		}
		batches = append(batches, batch)
	}

	if len(batches) > 0 {
		results := make([][][]string, len(batches))
		work, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		queue := make(chan int, len(batches))
		for i := range batches {
			queue <- i
		}
		close(queue)

		var done atomic.Int64
		var wg sync.WaitGroup
		workers := min(max(1, b.opts.Concurrency), len(batches))
		for range workers {
			wg.Go(func() {
				for idx := range queue {
					if work.Err() != nil {
						return
					}
					data, _ := json.Marshal(batches[idx])
					var verdict struct {
						Merges [][]string `json:"merges"`
					}
					if _, err := b.chatWithSchema(work, "s2_merge.md", `仅返回确认等价的候选对，原样保留名称。JSON: {"merges":[["a","b"]]}`, string(data), s2Schema, &verdict); err != nil {
						cancel(err)
						return
					}
					results[idx] = verdict.Merges
					cur := int(done.Add(1))
					b.opts.ProgressFn("S2", cur, len(batches), fmt.Sprintf("批次 %d/%d", cur, len(batches)))
				}
			})
		}
		wg.Wait()
		if err := context.Cause(work); err != nil {
			return nil, nil, err
		}

		for idx, batch := range batches {
			for _, p := range batch {
				for _, m := range results[idx] {
					if len(m) == 2 && ((p.A == m[0] && p.B == m[1]) || (p.A == m[1] && p.B == m[0])) {
						g.join(p.A, p.B)
					}
				}
			}
		}
	}

	vectors := map[string][]float32{}
	index := map[string][]string{}
	var concepts []model.Concept
	var terms []string
	members := map[string][]string{}
	for _, s := range slices.Sorted(maps.Keys(g.parent)) {
		if root := g.root(s); root != s {
			members[root] = append(members[root], s)
		}
	}
	naturalIDs := map[string]bool{}
	for _, name := range names {
		if g.root(name) == name {
			naturalIDs[shortID("c", name)] = true
		}
	}
	// After a split, prefer the surface that originally generated the ID.
	// Otherwise its new cluster could generate the same ID a second time.
	preserved := map[string]string{}
	usedIDs := map[string]bool{}
	for _, old := range existing {
		var target string
		for _, surface := range append([]string{old.Canonical}, old.Aliases...) {
			root := g.root(surface)
			if !roots[root] || preserved[root] != "" {
				continue
			}
			if target == "" {
				target = root
			}
			if shortID("c", root) == old.ConceptID {
				target = root
				break
			}
		}
		if target != "" && !usedIDs[old.ConceptID] && (shortID("c", target) == old.ConceptID || !naturalIDs[old.ConceptID]) {
			preserved[target] = old.ConceptID
			usedIDs[old.ConceptID] = true
		}
	}
	for i, name := range names {
		if g.root(name) != name {
			continue
		}
		id := preserved[name]
		if id == "" {
			id = shortID("c", name)
			for suffix := 2; usedIDs[id]; suffix++ {
				id = shortID("c", fmt.Sprintf("%s#%d", name, suffix))
			}
		}
		usedIDs[id] = true
		kind := kinds[name]
		if kind == "" {
			for _, alias := range members[name] {
				if kinds[alias] != "" {
					kind = kinds[alias]
					break
				}
			}
		}
		if kind == "" || kind == "term" {
			kind = "concept"
		}
		concepts = append(concepts, model.Concept{ConceptID: id, Canonical: name, Kind: kind, Aliases: members[name], UpdatedAt: time.Now().UTC()})
		vectors[id] = vecs[i]
		index[id] = append([]string{name}, members[name]...)
		terms = append(terms, index[id]...)
	}
	if err := b.Meta.ReplaceConcepts(ctx, concepts); err != nil {
		return nil, nil, err
	}
	if replacer, ok := b.Lexical.(interface{ ReplaceConceptAliases(map[string][]string) }); ok {
		replacer.ReplaceConceptAliases(index)
	}
	b.Lexical.AddTerms(terms)
	for _, doc := range docs {
		if err = b.Lexical.IndexDocument(ctx, doc, index); err != nil {
			return nil, nil, err
		}
	}
	return concepts, vectors, nil
}

func conceptLookup(concepts []model.Concept) map[string]string {
	lookup := map[string]string{}
	for _, c := range concepts {
		lookup[c.Canonical] = c.ConceptID
		for _, s := range c.Aliases {
			lookup[s] = c.ConceptID
		}
	}
	return lookup
}

func cardConcepts(card model.SectionCard, lookup map[string]string) []string {
	return cardConceptsWithRules(card, lookup, nil)
}

func cardConceptsWithRules(card model.SectionCard, lookup map[string]string, rules []model.ConceptDisambiguateRule) []string {
	return cardConceptsWithRulesAndSplits(card, lookup, rules, nil)
}

func cardConceptsWithRulesAndSplits(card model.SectionCard, lookup map[string]string, rules []model.ConceptDisambiguateRule, splits map[string]string) []string {
	var disambig map[string]model.ConceptDisambiguateRule
	var cardText string
	if len(rules) > 0 {
		disambig = make(map[string]model.ConceptDisambiguateRule, len(rules))
		for _, r := range rules {
			if t := strings.TrimSpace(r.Term); t != "" {
				disambig[t] = r
			}
		}
		cardText = card.Summary
		for _, cl := range card.Claims {
			cardText += " " + cl.Proposition
		}
	}
	ids := map[string]bool{}
	for _, m := range card.Mentions {
		s := strings.TrimSpace(m.Surface)
		if rule, ok := disambig[s]; ok {
			if matched := matchDisambigSense(rule, cardText); matched != "" {
				s = matched
			}
		}
		if splits != nil {
			if qualified := splits[s]; qualified != "" {
				s = qualified
			}
		}
		if id := lookup[s]; id != "" {
			ids[id] = true
		}
	}
	return slices.Sorted(maps.Keys(ids))
}

func loadDisambiguateRules(lib *library.Library) []model.ConceptDisambiguateRule {
	if lib == nil {
		return nil
	}
	if _, merges, _, err := library.LoadCuration(filepath.Join(lib.Root, "curation")); err == nil && len(merges.Disambiguate) > 0 {
		return merges.Disambiguate
	}
	return lib.Merges.Disambiguate
}

func matchDisambigSense(rule model.ConceptDisambiguateRule, text string) string {
	lower := strings.ToLower(text)
	bestSlug := ""
	bestHits := 0
	tied := false
	for _, sense := range rule.Senses {
		slug := strings.TrimSpace(sense.Slug)
		if slug == "" {
			continue
		}
		hits := 0
		for _, kw := range sense.Context {
			if kw = strings.TrimSpace(kw); kw != "" && strings.Contains(lower, strings.ToLower(kw)) {
				hits++
			}
		}
		if hits > bestHits {
			bestHits = hits
			bestSlug = slug
			tied = false
		} else if hits > 0 && hits == bestHits {
			tied = true
		}
	}
	if bestHits == 0 || tied {
		return ""
	}
	return bestSlug
}

type neighborHit struct {
	ID  string
	Sim float64
}

// topKNeighbors returns up to k nearest neighbors per id with cosine >= minSim,
// sorted deterministically by (Sim desc, ID asc).
func topKNeighbors(ctx context.Context, ids []string, vecs [][]float32, k int, minSim float64) (map[string][]neighborHit, error) {
	out := make(map[string][]neighborHit, len(ids))
	if k <= 0 || len(ids) <= 1 {
		return out, nil
	}
	sortHits := func(hits []neighborHit) []neighborHit {
		slices.SortFunc(hits, func(a, b neighborHit) int {
			if a.Sim != b.Sim {
				if a.Sim > b.Sim {
					return -1
				}
				return 1
			}
			return strings.Compare(a.ID, b.ID)
		})
		if len(hits) > k {
			hits = hits[:k]
		}
		return hits
	}

	if len(ids) <= 5000 {
		perIdx := make([][]neighborHit, len(ids))
		for i := range ids {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if i >= len(vecs) || len(vecs[i]) == 0 {
				continue
			}
			for j := i + 1; j < len(ids) && j < len(vecs); j++ {
				if len(vecs[j]) == 0 {
					continue
				}
				sim := cosine(vecs[i], vecs[j])
				if sim >= minSim {
					perIdx[i] = append(perIdx[i], neighborHit{ID: ids[j], Sim: sim})
					perIdx[j] = append(perIdx[j], neighborHit{ID: ids[i], Sim: sim})
				}
			}
		}
		for i, id := range ids {
			if len(perIdx[i]) > 0 {
				out[id] = sortHits(perIdx[i])
			}
		}
		return out, nil
	}

	mem := hnsw.NewMemoryStore()
	posByID := make(map[string]int, len(ids))
	for i, id := range ids {
		posByID[id] = i
		if i < len(vecs) && len(vecs[i]) > 0 {
			_ = mem.Upsert(id, vecs[i], map[string]string{"section_id": id})
		}
	}
	searchK := min(k+1, len(ids))
	for i, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if i >= len(vecs) || len(vecs[i]) == 0 || searchK <= 1 {
			continue
		}
		hits, searchErr := mem.Search(vecs[i], searchK, nil)
		if searchErr != nil {
			return nil, fmt.Errorf("hnsw search %s: %w", id, searchErr)
		}
		var list []neighborHit
		for _, h := range hits {
			other := h.DocID
			if other == "" {
				other = h.SectionID
			}
			j, ok := posByID[other]
			if !ok || other == id {
				continue
			}
			sim := cosine(vecs[i], vecs[j])
			if sim >= minSim {
				list = append(list, neighborHit{ID: other, Sim: sim})
			}
		}
		if len(list) > 0 {
			out[id] = sortHits(list)
		}
	}
	return out, nil
}
