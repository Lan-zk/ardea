package pipeline

import (
	"context"
	"encoding/json"
	"maps"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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

type candidate struct {
	A        string `json:"a"`
	B        string `json:"b"`
	ContextA string `json:"context_a"`
	ContextB string `json:"context_b"`
}

var (
	reColonVerseRef    = regexp.MustCompile(`[\p{Han}A-Za-z]+\s*\d+\s*[：:︰]\s*\d+`)
	reHanNumVerseRef   = regexp.MustCompile(`^[\p{Han}]{1,4}[一二三四五六七八九十百]+\d+(?:[-–—]\d+)?$`)
	reSectionLocator   = regexp.MustCompile(`^第\s*[0-9一二三四五六七八九十百千]+\s*[章节篇卷回条款页]$`)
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

func (b *build) mergeConcepts(ctx context.Context, cards []model.SectionCard) ([]model.Concept, map[string][]float32, error) {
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
	if len(merges.ForceMerge)+len(merges.DoNotMerge) == 0 {
		merges = b.Lib.Merges
	}
	g := groups{parent: map[string]string{}, bans: merges.DoNotMerge}
	kinds, summaries := map[string]string{}, map[string]string{}
	for _, c := range cards {
		for _, m := range c.Mentions {
			s := strings.TrimSpace(m.Surface)
			if isNoisyConceptSurface(s) {
				continue
			}
			g.parent[s] = s
			kinds[s] = m.Kind
			if summaries[s] == "" {
				summaries[s] = c.Summary
			}
		}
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
	names := slices.Sorted(maps.Keys(roots))
	vecs, err := b.embed(ctx, names)
	if err != nil {
		return nil, nil, err
	}
	docs, err := b.documents(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	inline := bilingualPairs(docs, cards, kinds, g)
	var pairs []candidate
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
	adjudicate := func() error {
		data, _ := json.Marshal(pairs)
		var verdict struct {
			Merges [][]string `json:"merges"`
		}
		if _, err := b.chatWithSchema(ctx, "s2_merge.md", `仅返回确认等价的候选对，原样保留名称。JSON: {"merges":[["a","b"]]}`, string(data), s2Schema, &verdict); err != nil {
			return err
		}
		for _, p := range pairs {
			for _, m := range verdict.Merges {
				if len(m) == 2 && ((p.A == m[0] && p.B == m[1]) || (p.A == m[1] && p.B == m[0])) {
					g.join(p.A, p.B)
				}
			}
		}
		pairs = nil
		return nil
	}
	mem := hnsw.NewMemoryStore()
	posByName := make(map[string]int, len(names))
	for i, name := range names {
		posByName[name] = i
		if i < len(vecs) && len(vecs[i]) > 0 {
			_ = mem.Upsert(name, vecs[i], map[string]string{"section_id": name})
		}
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
		addPair(p[0], p[1])
	}
	topK := min(13, len(names))
	for i, a := range names {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if i >= len(vecs) || len(vecs[i]) == 0 || topK <= 1 {
			continue
		}
		hits, searchErr := mem.Search(vecs[i], topK, nil)
		if searchErr != nil {
			continue
		}
		for _, h := range hits {
			other := h.DocID
			if other == "" {
				other = h.SectionID
			}
			j, ok := posByName[other]
			if !ok || other == a {
				continue
			}
			if cosine(vecs[i], vecs[j]) >= 0.72 {
				addPair(a, other)
			}
		}
	}
	for _, p := range candidatePairs {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if !g.allowed(p[0], p[1]) {
			continue
		}
		pairs = append(pairs, candidate{p[0], p[1], summaries[p[0]], summaries[p[1]]})
		if len(pairs) == 16 {
			if err := adjudicate(); err != nil {
				return nil, nil, err
			}
		}
	}
	if len(pairs) > 0 {
		if err := adjudicate(); err != nil {
			return nil, nil, err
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
	// After a split, prefer the surface that originally generated the ID.
	// Otherwise its new cluster could generate the same ID a second time.
	preserved := map[string]string{}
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
		if target != "" {
			preserved[target] = old.ConceptID
		}
	}
	for i, name := range names {
		if g.root(name) != name {
			continue
		}
		id := preserved[name]
		if id == "" {
			id = shortID("c", name)
		}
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
	ids := map[string]bool{}
	for _, m := range card.Mentions {
		if id := lookup[strings.TrimSpace(m.Surface)]; id != "" {
			ids[id] = true
		}
	}
	return slices.Sorted(maps.Keys(ids))
}
