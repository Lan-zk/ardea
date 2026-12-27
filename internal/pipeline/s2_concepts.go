package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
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

func kindGroup(k string) string {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case "", "concept", "term", "event":
		return "concept"
	case "org", "organization":
		return "org"
	default:
		return strings.ToLower(strings.TrimSpace(k))
	}
}

func sameKindCompatible(k1, k2 string) bool {
	a := strings.ToLower(strings.TrimSpace(k1))
	b := strings.ToLower(strings.TrimSpace(k2))
	if a == "" || b == "" || a == b {
		return true
	}
	return kindGroup(a) == kindGroup(b)
}

type candidate struct {
	A        string   `json:"a"`
	B        string   `json:"b"`
	ContextA string   `json:"context_a"`
	ContextB string   `json:"context_b"`
	TagsA    []string `json:"tags_a,omitempty"`
	TagsB    []string `json:"tags_b,omitempty"`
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

// Parentheses nominate candidates across scripts via inline parenthetical forms.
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
	surface      string
	bookID       string
	kind         string
	canonicalKey string
	aliases      []string
	summary      string
	context      string
}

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
// completely disjoint tag domains when a batched Fast Chat LLM adjudication
// decides that domain groups carry distinct senses.
func (b *build) detectDomainSplits(ctx context.Context, occs []mentionOccurrence, classes map[string]model.BookClassification) (map[string]map[string]string, error) {
	bySurfaceBook := map[string]map[string][]string{}
	for _, o := range occs {
		if bySurfaceBook[o.surface] == nil {
			bySurfaceBook[o.surface] = map[string][]string{}
		}
		list := bySurfaceBook[o.surface][o.bookID]
		text := strings.TrimSpace(o.summary)
		if text == "" {
			text = strings.TrimSpace(o.context)
		}
		if text != "" && len(list) < 3 && !slices.Contains(list, text) {
			bySurfaceBook[o.surface][o.bookID] = append(list, text)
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

	type domainBookEntry struct {
		BookID    string   `json:"book_id"`
		Tags      []string `json:"tags"`
		Summaries []string `json:"summaries"`
	}
	type domainGroupEntry struct {
		Domain string            `json:"domain"`
		Books  []domainBookEntry `json:"books"`
	}
	type surfacePayload struct {
		Surface string             `json:"surface"`
		Domains []domainGroupEntry `json:"domains"`
	}

	surfaceBooksByDomain := map[string]map[string][]string{}
	var payload []surfacePayload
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
				if !tagsDomainDisjoint(classes[ids[i]].Tags, classes[ids[j]].Tags) {
					union(i, j)
				}
			}
		}
		compMembers := map[int][]int{}
		for i := range ids {
			r := find(i)
			compMembers[r] = append(compMembers[r], i)
		}
		if len(compMembers) <= 1 {
			continue
		}
		byDom := map[string][]string{}
		for _, members := range compMembers {
			var tags []string
			for _, idx := range members {
				tags = append(tags, classes[ids[idx]].Tags...)
			}
			q := domainQualifier(tags)
			if q == "" {
				q = "其他"
			}
			for _, idx := range members {
				byDom[q] = append(byDom[q], ids[idx])
			}
		}
		if len(byDom) <= 1 {
			continue
		}
		surfaceBooksByDomain[s] = byDom
		domKeys := slices.Sorted(maps.Keys(byDom))
		var domEntries []domainGroupEntry
		for _, dom := range domKeys {
			bids := byDom[dom]
			slices.Sort(bids)
			var bEntries []domainBookEntry
			for _, bid := range bids {
				bEntries = append(bEntries, domainBookEntry{
					BookID:    bid,
					Tags:      classes[bid].Tags,
					Summaries: bySurfaceBook[s][bid],
				})
			}
			domEntries = append(domEntries, domainGroupEntry{Domain: dom, Books: bEntries})
		}
		payload = append(payload, surfacePayload{Surface: s, Domains: domEntries})
	}
	if len(payload) == 0 || b.Provider == nil {
		return nil, nil
	}

	splitSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"decisions": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"surface": map[string]any{"type": "string"},
						"sense_groups": map[string]any{
							"type":  "array",
							"items": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						},
					},
					"required": []string{"surface", "sense_groups"},
				},
			},
		},
		"required": []string{"decisions"},
	}
	inputJSON, _ := json.Marshal(payload)
	var verdict struct {
		Decisions []struct {
			Surface     string     `json:"surface"`
			SenseGroups [][]string `json:"sense_groups"`
		} `json:"decisions"`
	}
	formatInstr := `跨领域同词义项拆分判定：对每个 surface 的各 domain 组，根据其书籍上下文摘要判断它们是共享同一核心概念义项（归入同一个子数组，如 [["信仰","历史"]]），还是指代截然不同的同形异义词（拆分为多个子数组，如 [["信仰"],["哲学"]]）。JSON: {"decisions":[{"surface":"...","sense_groups":[["domainA"],["domainB"]]}]}`
	if _, err := b.chatWithRole(ctx, roleFast, "s2_merge.md", formatInstr, string(inputJSON), splitSchema, &verdict); err != nil {
		// Safe fallback on invalid JSON or transient refusal: do not split blindly.
		return nil, nil
	}
	if len(verdict.Decisions) == 0 {
		return nil, nil
	}

	splits := map[string]map[string]string{}
	for _, dec := range verdict.Decisions {
		s := strings.TrimSpace(dec.Surface)
		byDom, ok := surfaceBooksByDomain[s]
		if !ok || len(dec.SenseGroups) <= 1 {
			continue
		}
		assigned := map[string]int{}
		var validGroups [][]string
		for _, grp := range dec.SenseGroups {
			var clean []string
			for _, dom := range grp {
				dom = strings.TrimSpace(dom)
				if _, exists := byDom[dom]; exists {
					if _, seen := assigned[dom]; !seen {
						assigned[dom] = len(validGroups)
						clean = append(clean, dom)
					}
				}
			}
			if len(clean) > 0 {
				slices.Sort(clean)
				validGroups = append(validGroups, clean)
			}
		}
		if len(validGroups) <= 1 {
			continue
		}
		for _, dom := range slices.Sorted(maps.Keys(byDom)) {
			if _, seen := assigned[dom]; !seen {
				validGroups = append(validGroups, []string{dom})
			}
		}
		byBook := map[string]string{}
		for _, grp := range validGroups {
			qualifier := grp[0]
			for _, dom := range grp {
				for _, bid := range byDom[dom] {
					byBook[bid] = s + "（领域：" + qualifier + "）"
				}
			}
		}
		if len(byBook) > 0 {
			splits[s] = byBook
		}
	}
	return splits, nil
}

func morphologyNGrams(folded string, n int) map[string]bool {
	rs := []rune(folded)
	if len(rs) < n {
		return nil
	}
	out := make(map[string]bool, len(rs)-n+1)
	for i := 0; i+n <= len(rs); i++ {
		out[string(rs[i:i+n])] = true
	}
	return out
}

func jaccardSet(a, b map[string]bool) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for k := range a {
		if b[k] {
			inter++
		}
	}
	if inter == 0 {
		return 0
	}
	union := len(a) + len(b) - inter
	return float64(inter) / float64(union)
}

func lexicalMorphologySim(fa, fb string, hanA, hanB bool) (float64, bool) {
	if fa == "" || fb == "" || fa == fb {
		return 0, false
	}
	ra, rb := []rune(fa), []rune(fb)
	// Prefix or suffix containment when the shorter root is substantial enough not to over-trigger.
	shortR, longR := ra, rb
	shortS, longS := fa, fb
	shortHan := hanA
	if len(rb) < len(ra) {
		shortR, longR = rb, ra
		shortS, longS = fb, fa
		shortHan = hanB
	}
	minContain := 4
	if shortHan {
		minContain = 2
	}
	if len(shortR) >= minContain && len(longR) > len(shortR) &&
		(strings.HasPrefix(longS, shortS) || strings.HasSuffix(longS, shortS)) {
		ratio := float64(len(shortR)) / float64(len(longR))
		if ratio >= 0.50 {
			return 0.60 + 0.35*ratio, true
		}
	}
	if hanA && hanB {
		if len(ra) < 3 || len(rb) < 3 {
			return 0, false
		}
		sim2 := jaccardSet(morphologyNGrams(fa, 2), morphologyNGrams(fb, 2))
		sim3 := jaccardSet(morphologyNGrams(fa, 3), morphologyNGrams(fb, 3))
		sim := max(sim2, sim3)
		return sim, sim >= 0.55
	}
	if !hanA && !hanB {
		if len(ra) < 5 || len(rb) < 5 {
			return 0, false
		}
		sim2 := jaccardSet(morphologyNGrams(fa, 2), morphologyNGrams(fb, 2))
		sim3 := jaccardSet(morphologyNGrams(fa, 3), morphologyNGrams(fb, 3))
		sim := max(sim2, sim3)
		return sim, sim >= 0.55
	}
	return 0, false
}

func morphologyPairs(names []string, kinds map[string]string, g groups) [][2]string {
	type scoredHit struct {
		other string
		sim   float64
	}
	folded := make([]string, len(names))
	isHan := make([]bool, len(names))
	for i, n := range names {
		folded[i] = fold(n)
		isHan[i] = hasHan(n)
	}
	perRoot := make([][]scoredHit, len(names))
	for i := 0; i < len(names); i++ {
		if folded[i] == "" {
			continue
		}
		for j := i + 1; j < len(names); j++ {
			if folded[j] == "" || !sameKindCompatible(kinds[names[i]], kinds[names[j]]) || !g.allowed(names[i], names[j]) {
				continue
			}
			if sim, ok := lexicalMorphologySim(folded[i], folded[j], isHan[i], isHan[j]); ok {
				perRoot[i] = append(perRoot[i], scoredHit{other: names[j], sim: sim})
				perRoot[j] = append(perRoot[j], scoredHit{other: names[i], sim: sim})
			}
		}
	}
	var out [][2]string
	seen := map[[2]string]bool{}
	for i, hits := range perRoot {
		if len(hits) == 0 {
			continue
		}
		slices.SortFunc(hits, func(a, c scoredHit) int {
			if a.sim != c.sim {
				if a.sim > c.sim {
					return -1
				}
				return 1
			}
			return strings.Compare(a.other, c.other)
		})
		if len(hits) > 6 {
			hits = hits[:6]
		}
		for _, h := range hits {
			a, c := names[i], h.other
			if a > c {
				a, c = c, a
			}
			key := [2]string{a, c}
			if !seen[key] {
				seen[key] = true
				out = append(out, key)
			}
		}
	}
	return out
}

func (b *build) discoverBucketedLLMPairs(ctx context.Context, names []string, kinds map[string]string, rootTags map[string][]string, summaries map[string]string, g groups) ([][2]string, error) {
	if b.Provider == nil || len(names) < 2 {
		return nil, nil
	}
	buckets := map[string][]string{}
	for _, name := range names {
		kg := kindGroup(kinds[name])
		topDom := domainQualifier(rootTags[name])
		if topDom == "" {
			topDom = "_"
		}
		key := kg + "\x00" + topDom
		buckets[key] = append(buckets[key], name)
	}

	type rootEntry struct {
		Name    string `json:"name"`
		Summary string `json:"summary,omitempty"`
	}
	var batches [][]rootEntry
	for _, key := range slices.Sorted(maps.Keys(buckets)) {
		list := buckets[key]
		if len(list) < 2 {
			continue
		}
		slices.Sort(list)
		for i := 0; i < len(list); i += 80 {
			end := min(i+80, len(list))
			chunk := list[i:end]
			if len(chunk) < 2 {
				continue
			}
			batch := make([]rootEntry, 0, len(chunk))
			for _, n := range chunk {
				sum := summaries[n]
				if rs := []rune(sum); len(rs) > 120 {
					sum = string(rs[:120])
				}
				batch = append(batch, rootEntry{Name: n, Summary: sum})
			}
			batches = append(batches, batch)
		}
	}
	if len(batches) == 0 {
		return nil, nil
	}

	validRoot := make(map[string]bool, len(names))
	for _, n := range names {
		validRoot[n] = true
	}
	discoverSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"candidates": map[string]any{
				"type":  "array",
				"items": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
		},
		"required": []string{"candidates"},
	}

	results := make([][][]string, len(batches))
	work, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	queue := make(chan int, len(batches))
	for i := range batches {
		queue <- i
	}
	close(queue)

	var wg sync.WaitGroup
	workers := min(max(1, b.opts.Concurrency), len(batches))
	for range workers {
		wg.Go(func() {
			for idx := range queue {
				if work.Err() != nil {
					return
				}
				data, _ := json.Marshal(batches[idx])
				var resp struct {
					Candidates [][]string `json:"candidates"`
				}
				formatInstr := `从以下同类别、同领域概念列表中提名可能指代同一概念/人物/学派的跨译名或跨语种候选对（仅使用给定列表中原样存在的 name，无候选则返回空数组）。JSON: {"candidates":[["nameA","nameB"]]}`
				if _, err := b.chatWithRole(work, roleFast, "s2_merge.md", formatInstr, string(data), discoverSchema, &resp); err != nil {
					// Discovery channel is recall-enhancing; fail open so deterministic channels and S2 adjudication proceed.
					continue
				}
				results[idx] = resp.Candidates
			}
		})
	}
	wg.Wait()
	if err := context.Cause(work); err != nil {
		return nil, err
	}

	var out [][2]string
	seen := map[[2]string]bool{}
	for _, candList := range results {
		for _, pair := range candList {
			if len(pair) != 2 {
				continue
			}
			a, c := strings.TrimSpace(pair[0]), strings.TrimSpace(pair[1])
			if !validRoot[a] || !validRoot[c] || a == c {
				continue
			}
			if !sameKindCompatible(kinds[a], kinds[c]) || !g.allowed(a, c) {
				continue
			}
			if a > c {
				a, c = c, a
			}
			key := [2]string{a, c}
			if !seen[key] {
				seen[key] = true
				out = append(out, key)
			}
		}
	}
	return out, nil
}

func (b *build) mergeConcepts(ctx context.Context, cards []model.SectionCard) ([]model.Concept, error) {
	b.surfaceSplits = nil
	cards = slices.Clone(cards)
	slices.SortFunc(cards, func(a, c model.SectionCard) int {
		return strings.Compare(a.CardID, c.CardID)
	})
	existing, err := b.Meta.ListConcepts(ctx)
	if err != nil {
		return nil, err
	}
	aliases, merges, _, err := library.LoadCuration(filepath.Join(b.Lib.Root, "curation"))
	if err != nil {
		return nil, err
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
			var cleanAliases []string
			for _, al := range m.Aliases {
				if al = strings.TrimSpace(al); al != "" && !isNoisyConceptSurface(al) {
					cleanAliases = append(cleanAliases, al)
					if len(cleanAliases) >= 2 {
						break
					}
				}
			}
			ck := strings.TrimSpace(m.CanonicalKey)
			if isNoisyConceptSurface(ck) {
				ck = ""
			}
			occurrences = append(occurrences, mentionOccurrence{
				surface:      s,
				bookID:       c.BookID,
				kind:         m.Kind,
				canonicalKey: ck,
				aliases:      cleanAliases,
				summary:      strings.TrimSpace(c.Summary),
				context:      cardText,
			})
		}
	}
	splits, err := b.detectDomainSplits(ctx, occurrences, classes)
	if err != nil {
		return nil, err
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
	surfaceCanonicalCounts := map[string]map[string]int{}
	surfaceAliasCounts := map[string]map[string]int{}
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
		if occ.canonicalKey != "" {
			if surfaceCanonicalCounts[s] == nil {
				surfaceCanonicalCounts[s] = map[string]int{}
			}
			surfaceCanonicalCounts[s][occ.canonicalKey]++
		}
		for _, al := range occ.aliases {
			if surfaceAliasCounts[s] == nil {
				surfaceAliasCounts[s] = map[string]int{}
			}
			surfaceAliasCounts[s][al]++
		}
		if tags := classes[occ.bookID].Tags; len(tags) > 0 {
			if surfaceTags[s] == nil {
				surfaceTags[s] = map[string]bool{}
			}
			for _, tag := range tags {
				surfaceTags[s][tag] = true
			}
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

	names := slices.Sorted(maps.Keys(roots))
	docs, err := b.documents(ctx, nil)
	if err != nil {
		return nil, err
	}
	if len(classes) > 0 {
		docs = slices.DeleteFunc(docs, func(d *model.CanonicalDocument) bool {
			return d == nil || classes[d.Book.BookID].IndexOnly
		})
	}

	seenPair := map[[2]string]bool{}
	var candidatePairs [][2]string
	addPair := func(a, c string) {
		a, c = g.root(a), g.root(c)
		if a == c || a == "" || c == "" {
			return
		}
		if !roots[a] || !roots[c] {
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

	// Channel A: Inline bilingual parenthetical expressions across docs & cards.
	inline := bilingualPairs(docs, cards, kinds, g)
	for p := range inline {
		if sameKindCompatible(kinds[p[0]], kinds[p[1]]) {
			addPair(p[0], p[1])
		}
	}

	// Channel B: S1 CanonicalKey & Mention.Aliases bridge across same-kind roots.
	bridgeBuckets := map[string][]string{}
	addBridgeToken := func(token, root string) {
		fk := fold(token)
		if fk == "" {
			return
		}
		if !slices.Contains(bridgeBuckets[fk], root) {
			bridgeBuckets[fk] = append(bridgeBuckets[fk], root)
		}
	}
	for _, n := range names {
		addBridgeToken(n, n)
	}
	for s, cks := range surfaceCanonicalCounts {
		r := g.root(s)
		if !roots[r] {
			continue
		}
		for ck := range cks {
			addBridgeToken(ck, r)
		}
	}
	for s, als := range surfaceAliasCounts {
		r := g.root(s)
		if !roots[r] {
			continue
		}
		for al := range als {
			addBridgeToken(al, r)
		}
	}
	for _, fk := range slices.Sorted(maps.Keys(bridgeBuckets)) {
		bRoots := bridgeBuckets[fk]
		if len(bRoots) < 2 || len(bRoots) > 12 {
			continue
		}
		slices.Sort(bRoots)
		for i := 0; i < len(bRoots); i++ {
			for j := i + 1; j < len(bRoots); j++ {
				if sameKindCompatible(kinds[bRoots[i]], kinds[bRoots[j]]) {
					addPair(bRoots[i], bRoots[j])
				}
			}
		}
	}

	// Channel C: Deterministic lexical morphology similarity (n-gram Jaccard / prefix-suffix containment).
	for _, p := range morphologyPairs(names, kinds, g) {
		addPair(p[0], p[1])
	}

	// Channel D: Bucketed Fast LLM discovery grouped by (kindGroup, topDomainTag).
	llmDiscovered, err := b.discoverBucketedLLMPairs(ctx, names, kinds, rootTags, summaries, g)
	if err != nil {
		return nil, err
	}
	for _, p := range llmDiscovered {
		addPair(p[0], p[1])
	}

	slices.SortFunc(candidatePairs, func(a, c [2]string) int {
		if a[0] != c[0] {
			return strings.Compare(a[0], c[0])
		}
		return strings.Compare(a[1], c[1])
	})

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

	const batchSize = 16
	var batches [][]candidate
	for i := 0; i < len(candidatePairs); i += batchSize {
		end := min(i+batchSize, len(candidatePairs))
		batch := make([]candidate, 0, end-i)
		for _, p := range candidatePairs[i:end] {
			batch = append(batch, candidate{
				A:        p[0],
				B:        p[1],
				ContextA: summaries[p[0]],
				ContextB: summaries[p[1]],
				TagsA:    rootTags[p[0]],
				TagsB:    rootTags[p[1]],
			})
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
			return nil, err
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

	index := map[string][]string{}
	var concepts []model.Concept
	var terms []string
	members := map[string][]string{}
	for _, s := range slices.Sorted(maps.Keys(g.parent)) {
		if root := g.root(s); root != s {
			members[root] = append(members[root], s)
		}
	}

	// Collect bounded S1 CanonicalKey and high-frequency Mention.Aliases per final root
	// into Concept.Aliases (read-only wrt curation/aliases.yaml) for Bleve concept-bridge indexing.
	extraCountsByRoot := map[string]map[string]int{}
	for s, cks := range surfaceCanonicalCounts {
		root := g.root(s)
		if extraCountsByRoot[root] == nil {
			extraCountsByRoot[root] = map[string]int{}
		}
		for ck, cnt := range cks {
			extraCountsByRoot[root][ck] += cnt + 1 // prioritize canonical_key slightly
		}
	}
	for s, als := range surfaceAliasCounts {
		root := g.root(s)
		if extraCountsByRoot[root] == nil {
			extraCountsByRoot[root] = map[string]int{}
		}
		for al, cnt := range als {
			extraCountsByRoot[root][al] += cnt
		}
	}
	const maxExtraBridgeAliases = 6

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
	for _, name := range names {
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

		conceptAliases := slices.Clone(members[name])
		if extras := extraCountsByRoot[name]; len(extras) > 0 {
			seenFolded := map[string]bool{}
			if fn := fold(name); fn != "" {
				seenFolded[fn] = true
			}
			for _, m := range conceptAliases {
				if fm := fold(m); fm != "" {
					seenFolded[fm] = true
				}
			}
			candKeys := slices.Sorted(maps.Keys(extras))
			slices.SortStableFunc(candKeys, func(a, c string) int {
				if extras[a] != extras[c] {
					return extras[c] - extras[a]
				}
				return strings.Compare(a, c)
			})
			added := 0
			for _, cand := range candKeys {
				fc := fold(cand)
				if fc == "" || seenFolded[fc] || !g.allowed(name, cand) {
					continue
				}
				seenFolded[fc] = true
				conceptAliases = append(conceptAliases, cand)
				added++
				if added >= maxExtraBridgeAliases {
					break
				}
			}
		}

		concepts = append(concepts, model.Concept{
			ConceptID: id,
			Canonical: name,
			Kind:      kind,
			Aliases:   conceptAliases,
			UpdatedAt: time.Now().UTC(),
		})
		index[id] = append([]string{name}, conceptAliases...)
		terms = append(terms, index[id]...)
	}
	if err := b.Meta.ReplaceConcepts(ctx, concepts); err != nil {
		return nil, err
	}
	if replacer, ok := b.Lexical.(interface{ ReplaceConceptAliases(map[string][]string) }); ok {
		replacer.ReplaceConceptAliases(index)
	}
	b.Lexical.AddTerms(terms)
	for _, doc := range docs {
		if err = b.Lexical.IndexDocument(ctx, doc, index); err != nil {
			return nil, err
		}
	}
	return concepts, nil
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
