package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
)

type TopicNode = model.TopicNode
type TopicCluster = model.TopicCluster
type MapTree = model.MapTree

type graph []map[int]float64

func newGraph(n int) graph {
	g := make(graph, n)
	for i := range g {
		g[i] = map[int]float64{}
	}
	return g
}

// localMove removes each vertex before comparing modularity gains.
// Self-loops contribute to degree but are constant across destinations.
func (g graph) localMove() []int {
	labels := make([]int, len(g))
	degree := make([]float64, len(g))
	var total float64
	for i, row := range g {
		labels[i] = i
		for _, w := range row {
			degree[i] += w
		}
		total += degree[i]
	}
	if total == 0 {
		return labels
	}
	volumes := slices.Clone(degree)
	for {
		changed := false
		for i, row := range g {
			old := labels[i]
			volumes[old] -= degree[i]
			to := map[int]float64{}
			for j, w := range row {
				if j != i {
					to[labels[j]] += w
				}
			}
			score := func(k int) float64 { return to[k] - degree[i]*volumes[k]/total }
			best := old
			for _, k := range slices.Sorted(maps.Keys(to)) {
				if score(k) > score(best)+1e-12 {
					best = k
				}
			}
			labels[i] = best
			volumes[best] += degree[i]
			if best != old {
				changed = true
			}
		}
		if !changed {
			return labels
		}
	}
}

// ClusterLouvain returns partitions from fine to coarse, retaining isolated vertices.
func ClusterLouvain(ids []string, edges []model.Link) [][][]string {
	pos := map[string]int{}
	members := make([][]string, len(ids))
	for i, id := range ids {
		pos[id] = i
		members[i] = []string{id}
	}
	g := newGraph(len(ids))
	for _, e := range edges {
		i, ok := pos[e.SourceSlug]
		j, found := pos[e.TargetSlug]
		if ok && found && e.Weight > 0 {
			g[i][j] += e.Weight
			g[j][i] += e.Weight
		}
	}
	var levels [][][]string
	for {
		labels := g.localMove()
		compact := map[int]int{}
		var next [][]string
		for i, label := range labels {
			k, ok := compact[label]
			if !ok {
				k = len(next)
				compact[label] = k
				next = append(next, nil)
			}
			labels[i] = k
			next[k] = append(next[k], members[i]...)
		}
		if len(next) == len(g) {
			if len(levels) == 0 {
				levels = append(levels, members)
			}
			return levels
		}
		levels = append(levels, next)
		// Contract each community, retaining both directions of internal edges.
		coarse := newGraph(len(next))
		for i, row := range g {
			for j, w := range row {
				coarse[labels[i]][labels[j]] += w
			}
		}
		members, g = next, coarse
	}
}

func loadHumanTaxonomyRelations(lib *library.Library) []model.ConceptRelation {
	if lib == nil {
		return nil
	}
	rels := lib.GetTaxonomy().Relations
	if len(rels) == 0 {
		if tax, err := library.LoadCurationTaxonomy(filepath.Join(lib.Root, "curation")); err == nil {
			rels = tax.Relations
		}
	}
	var out []model.ConceptRelation
	for _, r := range rels {
		src := strings.ToLower(strings.TrimSpace(r.Source))
		if src == "" || src == model.TagSourceHuman {
			out = append(out, r)
		}
	}
	return out
}

func buildStructuralAffinityEdges(
	ids []string,
	concepts []model.Concept,
	conceptSecondaryTags map[string]map[string]bool,
	humanRelations []model.ConceptRelation,
	existing map[[2]string]*model.Link,
) []model.Link {
	present := make(map[string]bool, len(ids))
	for _, id := range ids {
		present[id] = true
	}
	foldedLookup := map[string]string{}
	for _, c := range concepts {
		if !present[c.ConceptID] {
			continue
		}
		for _, s := range append([]string{c.ConceptID, c.Canonical}, c.Aliases...) {
			if fk := fold(s); fk != "" {
				if _, ok := foldedLookup[fk]; !ok {
					foldedLookup[fk] = c.ConceptID
				}
			}
		}
	}
	resolveConcept := func(term string) string {
		term = strings.TrimSpace(term)
		if term == "" {
			return ""
		}
		if present[term] {
			return term
		}
		return foldedLookup[fold(term)]
	}

	// Candidate structural affinity pairs scored by specificity (human SKOS > shared secondary tags).
	pairScore := map[[2]string]int{}
	addCandidate := func(a, c string, bonus int) {
		if a == "" || c == "" || a == c || !present[a] || !present[c] {
			return
		}
		if a > c {
			a, c = c, a
		}
		key := [2]string{a, c}
		if existing[key] != nil {
			return
		}
		pairScore[key] += bonus
	}

	for _, rel := range humanRelations {
		subj := resolveConcept(rel.Subject)
		if subj == "" {
			continue
		}
		for _, target := range append(append(slices.Clone(rel.Broader), rel.Narrower...), rel.Related...) {
			if tid := resolveConcept(target); tid != "" {
				addCandidate(subj, tid, 10)
			}
		}
	}

	tagMembers := map[string][]string{}
	for cid, tags := range conceptSecondaryTags {
		if !present[cid] {
			continue
		}
		for tag := range tags {
			tagMembers[tag] = append(tagMembers[tag], cid)
		}
	}
	for _, tag := range slices.Sorted(maps.Keys(tagMembers)) {
		members := tagMembers[tag]
		if len(members) < 2 {
			continue
		}
		slices.Sort(members)
		for i := 0; i < len(members); i++ {
			for j := i + 1; j < len(members); j++ {
				addCandidate(members[i], members[j], 1)
			}
		}
	}

	if len(pairScore) == 0 {
		return nil
	}

	pairs := slices.SortedFunc(maps.Keys(pairScore), func(a, c [2]string) int {
		if diff := pairScore[c] - pairScore[a]; diff != 0 {
			return diff
		}
		if a[0] != c[0] {
			return strings.Compare(a[0], c[0])
		}
		return strings.Compare(a[1], c[1])
	})

	const maxAffinityPerConcept = 5
	const affinityWeight = 0.25
	degree := map[string]int{}
	var out []model.Link
	for _, p := range pairs {
		if degree[p[0]] >= maxAffinityPerConcept || degree[p[1]] >= maxAffinityPerConcept {
			continue
		}
		degree[p[0]]++
		degree[p[1]]++
		out = append(out, model.Link{
			SourceSlug: p[0],
			TargetSlug: p[1],
			Weight:     affinityWeight,
			Kind:       "affinity",
		})
	}
	return out
}

func (b *build) createMap(ctx context.Context, cards []model.SectionCard, concepts []model.Concept) (*MapTree, error) {
	cards = slices.Clone(cards)
	slices.SortFunc(cards, func(a, c model.SectionCard) int {
		return strings.Compare(a.CardID, c.CardID)
	})
	tree := &MapTree{Concepts: concepts, CardConcepts: map[string][]string{}}
	if len(b.surfaceSplits) > 0 {
		tree.DomainSplits = b.surfaceSplits
	}
	lookup := conceptLookup(concepts)
	rules := loadDisambiguateRules(b.Lib)
	classes := b.bookClassifications(ctx)
	if len(classes) > 0 {
		cards = slices.DeleteFunc(cards, func(c model.SectionCard) bool {
			return classes[c.BookID].IndexOnly
		})
	}
	workIDs := b.workIDMap(ctx)
	workCounts := map[[2]string]map[string]int{}
	frequency := map[string]int{}
	summary := map[string]string{}
	conceptTagBooks := map[string]map[string]map[string]bool{}
	conceptSecondaryTags := map[string]map[string]bool{}
	for _, card := range cards {
		ids := cardConceptsWithRulesAndSplits(card, lookup, rules, b.surfaceSplits[card.BookID])
		if len(ids) > 0 {
			tree.CardConcepts[card.CardID] = append(tree.CardConcepts[card.CardID], ids...)
		}
		workKey := workIDs[card.BookID]
		if workKey == "" {
			workKey = card.BookID
		}
		cls := classes[card.BookID]
		tags := cls.Tags
		nonAITags := cls.TagSource != model.TagSourceAISuggested
		for i, a := range ids {
			frequency[a]++
			if summary[a] == "" {
				summary[a] = card.Summary
			}
			for _, tag := range tags {
				if conceptTagBooks[a] == nil {
					conceptTagBooks[a] = map[string]map[string]bool{}
				}
				if conceptTagBooks[a][tag] == nil {
					conceptTagBooks[a][tag] = map[string]bool{}
				}
				conceptTagBooks[a][tag][card.BookID] = true
				if nonAITags {
					normTag := strings.ToLower(strings.TrimSpace(tag))
					if idx := strings.Index(normTag, "/"); idx > 0 && idx < len(normTag)-1 {
						if conceptSecondaryTags[a] == nil {
							conceptSecondaryTags[a] = map[string]bool{}
						}
						conceptSecondaryTags[a][normTag] = true
					}
				}
			}
			for _, other := range ids[i+1:] {
				x, y := a, other
				if x == y {
					continue
				}
				if x > y {
					x, y = y, x
				}
				pair := [2]string{x, y}
				if workCounts[pair] == nil {
					workCounts[pair] = map[string]int{}
				}
				workCounts[pair][workKey]++
			}
		}
	}
	present := make(map[string]bool, len(concepts))
	names := make(map[string]string, len(concepts))
	for _, c := range concepts {
		if c.ConceptID == "" {
			continue
		}
		present[c.ConceptID] = true
		names[c.ConceptID] = c.Canonical
	}
	ids := slices.Sorted(maps.Keys(present))

	edgeMap := map[[2]string]*model.Link{}
	for pair, byWork := range workCounts {
		sat := 0
		for _, cnt := range byWork {
			sat += min(cnt, 3)
		}
		if sat <= 0 {
			continue
		}
		a, c := pair[0], pair[1]
		if !present[a] || !present[c] {
			continue
		}
		edgeMap[pair] = &model.Link{SourceSlug: a, TargetSlug: c, Weight: min(float64(sat)/6.0, 1.0), Kind: "cooccur"}
	}
	for _, aff := range buildStructuralAffinityEdges(ids, concepts, conceptSecondaryTags, loadHumanTaxonomyRelations(b.Lib), edgeMap) {
		key := [2]string{aff.SourceSlug, aff.TargetSlug}
		affCopy := aff
		edgeMap[key] = &affCopy
	}
	for _, key := range slices.SortedFunc(maps.Keys(edgeMap), func(a, c [2]string) int {
		if a[0] != c[0] {
			return strings.Compare(a[0], c[0])
		}
		return strings.Compare(a[1], c[1])
	}) {
		tree.Edges = append(tree.Edges, *edgeMap[key])
	}

	conceptAllTags := map[string]map[string]bool{}
	for cid, byTag := range conceptTagBooks {
		for tag, books := range byTag {
			if len(books) > 0 {
				if conceptAllTags[cid] == nil {
					conceptAllTags[cid] = map[string]bool{}
				}
				conceptAllTags[cid][strings.ToLower(strings.TrimSpace(tag))] = true
			}
		}
	}

	levels := ClusterLouvain(ids, tree.Edges)
	subgroups := levels[max(0, len(levels)-2)]
	topGroups := b.mergeOrphanClusters(ctx, levels[len(levels)-1], names, frequency, summary, conceptAllTags)
	var priorTopics []TopicCluster
	for _, p := range []string{b.mapPath(), b.mapPath() + ".stale"} {
		if rawMap, mErr := os.ReadFile(p); mErr == nil {
			var prevTree MapTree
			if json.Unmarshal(rawMap, &prevTree) == nil && len(prevTree.Topics) > 0 {
				priorTopics = prevTree.Topics
				break
			}
		}
	}
	topicIDs := assignTopicIDs(topGroups, priorTopics)
	topicOf := map[string]string{}
	for idx, group := range topGroups {
		tid := topicIDs[idx]
		for _, id := range group {
			topicOf[id] = tid
		}
	}

	for idx, group := range topGroups {
		topic := TopicCluster{TopicID: topicIDs[idx], ConceptIDs: group}
		var examples []string
		for _, id := range group {
			example := names[id]
			if len(examples) < 3 {
				if sum := strings.TrimSpace(summary[id]); sum != "" {
					example += " — " + sum
				}
			}
			examples = append(examples, example)
		}
		var subGroups [][]string
		for _, sub := range subgroups {
			if len(sub) == 0 || topicOf[sub[0]] != topic.TopicID {
				continue
			}
			sortedSub := slices.Clone(sub)
			slices.SortFunc(sortedSub, func(a, c string) int {
				if diff := frequency[c] - frequency[a]; diff != 0 {
					return diff
				}
				return strings.Compare(names[a], names[c])
			})
			subGroups = append(subGroups, sortedSub)
		}
		userInput := strings.Join(examples, "\n")
		if len(subGroups) >= 2 {
			var subLines []string
			for idx, sub := range subGroups {
				var rep []string
				for _, id := range sub[:min(5, len(sub))] {
					rep = append(rep, names[id])
				}
				subLines = append(subLines, fmt.Sprintf("%d. %s", idx+1, strings.Join(rep, "、")))
			}
			userInput += "\nsubgroups:\n" + strings.Join(subLines, "\n")
		}
		var label struct {
			Title     string   `json:"title"`
			Intro     string   `json:"intro"`
			Subtopics []string `json:"subtopics"`
		}
		s3Schema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"title":     map[string]any{"type": "string"},
				"intro":     map[string]any{"type": "string"},
				"subtopics": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
			"required": []string{"title", "intro"},
		}
		if _, err := b.chatWithSchema(ctx, "s3_name.md", `JSON: {"title":"主题","intro":"一句话导语","subtopics":["可选子主题名"]}`, userInput, s3Schema, &label); err != nil {
			return nil, err
		}
		topic.Title, topic.Intro = strings.TrimSpace(label.Title), strings.TrimSpace(label.Intro)
		if isInvalidTopicTitle(topic.Title) {
			sortedByFreq := slices.Clone(group)
			slices.SortFunc(sortedByFreq, func(a, c string) int {
				if diff := frequency[c] - frequency[a]; diff != 0 {
					return diff
				}
				return strings.Compare(names[a], names[c])
			})
			var topNames []string
			for _, id := range sortedByFreq[:min(3, len(sortedByFreq))] {
				if n := names[id]; n != "" {
					topNames = append(topNames, n)
				}
			}
			topic.Title = strings.Join(topNames, " · ")
			if topic.Title == "" {
				topic.Title = topic.TopicID
			}
		}
		for idx, sub := range subGroups {
			subTitle := ""
			if len(label.Subtopics) == len(subGroups) {
				subTitle = strings.TrimSpace(label.Subtopics[idx])
			}
			if subTitle == "" {
				var top []string
				for _, id := range sub[:min(2, len(sub))] {
					top = append(top, names[id])
				}
				subTitle = strings.Join(top, "·")
			}
			topic.Subtopics = append(topic.Subtopics, TopicNode{Title: subTitle, ConceptIDs: sub})
		}
		tree.Topics = append(tree.Topics, topic)
	}
	for i, c := range concepts {
		concepts[i].TopicID = topicOf[c.ConceptID]
	}
	if len(conceptTagBooks) > 0 {
		conceptCounts := map[string]map[string]int{}
		for cid, byTag := range conceptTagBooks {
			counts := map[string]int{}
			for tag, books := range byTag {
				if n := len(books); n > 0 {
					counts[tag] = n
				}
			}
			if len(counts) > 0 {
				conceptCounts[cid] = counts
			}
		}
		if len(conceptCounts) > 0 {
			tree.ConceptTagCounts = conceptCounts
		}
		for i := range tree.Topics {
			topicBooks := map[string]map[string]bool{}
			for _, cid := range tree.Topics[i].ConceptIDs {
				for tag, books := range conceptTagBooks[cid] {
					if topicBooks[tag] == nil {
						topicBooks[tag] = map[string]bool{}
					}
					for bid := range books {
						topicBooks[tag][bid] = true
					}
				}
			}
			if len(topicBooks) > 0 {
				counts := map[string]int{}
				for tag, books := range topicBooks {
					counts[tag] = len(books)
				}
				tree.Topics[i].TagCounts = counts
			}
		}
	}
	if err := b.Meta.ReplaceConcepts(ctx, concepts); err != nil {
		return nil, err
	}
	data, err := json.MarshalIndent(tree, "", "  ")
	if err != nil {
		return nil, err
	}
	if err = writeAtomic(b.mapPath(), data); err != nil {
		return nil, err
	}
	if len(tree.CardConcepts) == 0 {
		tree.CardConcepts = nil
	}
	compiled := map[string]bool{}
	if existing, lErr := ListWikiPages(b.Lib); lErr == nil {
		for _, p := range existing {
			if _, ok := b.Lib.PageTypes[p.Frontmatter.PageType]; ok {
				compiled[p.Slug] = true
			}
		}
	}
	link := func(id, title string) string {
		if compiled[id] {
			return fmt.Sprintf("[[%s|%s]]", id, title)
		}
		return title
	}
	var compiledConcepts int
	for _, id := range ids {
		if compiled[id] {
			compiledConcepts++
		}
	}
	uncompiledConcepts := len(ids) - compiledConcepts
	var index strings.Builder
	fmt.Fprintf(&index, "# 知识地图（%d 个概念）\n", len(ids))
	if uncompiledConcepts > 0 {
		fmt.Fprintf(&index, "\n> 注：当前已为 %d 个高频概念生成独立页面（带双链），其余 %d 个暂仅保留概念索引。\n", compiledConcepts, uncompiledConcepts)
	}
	renderConcept := func(id string) string {
		if compiled[id] {
			return link(id, names[id])
		}
		return names[id] + "（未生成页）"
	}
	for _, topic := range tree.Topics {
		fmt.Fprintf(&index, "\n## %s（%d 个概念）\n\n%s\n", link(topic.TopicID, topic.Title), len(topic.ConceptIDs), topic.Intro)
		if len(topic.Subtopics) <= 1 {
			index.WriteString("\n")
			for _, id := range sortCompiledFirst(topic.ConceptIDs, compiled) {
				fmt.Fprintf(&index, "- %s\n", renderConcept(id))
			}
			continue
		}
		for _, node := range topic.Subtopics {
			fmt.Fprintf(&index, "\n### %s（%d）\n\n", node.Title, len(node.ConceptIDs))
			for _, id := range sortCompiledFirst(node.ConceptIDs, compiled) {
				fmt.Fprintf(&index, "- %s\n", renderConcept(id))
			}
		}
	}
	if b.Meta != nil {
		conceptByID := make(map[string]model.Concept, len(concepts))
		for _, c := range concepts {
			conceptByID[c.ConceptID] = c
		}
		directMatches := map[string]map[string]bool{}
		for _, card := range cards {
			for _, cid := range tree.CardConcepts[card.CardID] {
				c, ok := conceptByID[cid]
				if !ok {
					continue
				}
				if cardHasDirectClaimForConcept(c, card) {
					if directMatches[card.CardID] == nil {
						directMatches[card.CardID] = map[string]bool{}
					}
					directMatches[card.CardID][cid] = true
				}
			}
		}
		if err := b.Meta.ReplaceCardConcepts(ctx, tree.CardConcepts, directMatches); err != nil {
			return nil, err
		}
	}
	old, err := readPage(b.Lib, "index.md")
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if isUntouchedDefaultIndex(old) {
		old = nil
	}
	if old != nil && strings.TrimSpace(old.Body) == strings.TrimSpace(index.String()) && !b.opts.ForceRebuild {
		return tree, b.syncPage(ctx, old)
	}
	fm := model.WikiFrontmatter{Slug: "index", Title: "知识地图", PageType: "index"}
	if err = b.savePage(ctx, "index.md", old, fm, index.String(), nil); err != nil {
		return nil, err
	}
	return tree, nil
}

func cardHasDirectClaimForConcept(c model.Concept, card model.SectionCard) bool {
	terms := make([]string, 0, 1+len(c.Aliases))
	if t := strings.ToLower(strings.TrimSpace(c.Canonical)); t != "" {
		terms = append(terms, t)
	}
	for _, al := range c.Aliases {
		if t := strings.ToLower(strings.TrimSpace(al)); t != "" {
			terms = append(terms, t)
		}
	}
	for _, cl := range card.Claims {
		hay := strings.ToLower(cl.Proposition + "\n" + cl.EvidenceQuote)
		for _, t := range terms {
			if strings.Contains(hay, t) {
				return true
			}
		}
	}
	return false
}

func assignTopicIDs(topGroups [][]string, prior []TopicCluster) []string {
	out := make([]string, len(topGroups))
	if len(prior) > 0 {
		type candidate struct {
			groupIdx int
			topicID  string
			jaccard  float64
		}
		var bestForGroup []candidate
		for gi, group := range topGroups {
			if len(group) == 0 {
				continue
			}
			gSet := make(map[string]bool, len(group))
			for _, id := range group {
				gSet[id] = true
			}
			bestSim := 0.0
			bestID := ""
			tied := false
			for _, pt := range prior {
				if pt.TopicID == "" || len(pt.ConceptIDs) == 0 {
					continue
				}
				inter := 0
				pSet := make(map[string]bool, len(pt.ConceptIDs))
				for _, id := range pt.ConceptIDs {
					if pSet[id] {
						continue
					}
					pSet[id] = true
					if gSet[id] {
						inter++
					}
				}
				union := len(gSet) + len(pSet) - inter
				if union == 0 {
					continue
				}
				sim := float64(inter) / float64(union)
				if sim > bestSim+1e-9 {
					bestSim = sim
					bestID = pt.TopicID
					tied = false
				} else if bestSim > 0 && sim >= bestSim-1e-9 {
					tied = true
				}
			}
			if !tied && bestSim >= 0.6 && bestID != "" {
				bestForGroup = append(bestForGroup, candidate{groupIdx: gi, topicID: bestID, jaccard: bestSim})
			}
		}
		slices.SortFunc(bestForGroup, func(a, b candidate) int {
			if a.jaccard > b.jaccard+1e-9 {
				return -1
			}
			if b.jaccard > a.jaccard+1e-9 {
				return 1
			}
			return a.groupIdx - b.groupIdx
		})
		usedPrior := map[string]bool{}
		for _, c := range bestForGroup {
			if usedPrior[c.topicID] || out[c.groupIdx] != "" {
				continue
			}
			out[c.groupIdx] = c.topicID
			usedPrior[c.topicID] = true
		}
	}
	used := map[string]bool{}
	for _, id := range out {
		if id != "" {
			used[id] = true
		}
	}
	for i, group := range topGroups {
		if out[i] != "" {
			continue
		}
		tid := shortID("t", strings.Join(group, ","))
		for used[tid] {
			tid = shortID("t", tid)
		}
		out[i] = tid
		used[tid] = true
	}
	return out
}

func (b *build) refreshIndexFromDisk(ctx context.Context, tree *MapTree) error {
	if tree == nil {
		return nil
	}
	existing, err := ListWikiPages(b.Lib)
	if err != nil {
		return err
	}
	compiled := map[string]bool{}
	for _, p := range existing {
		if _, ok := b.Lib.PageTypes[p.Frontmatter.PageType]; ok {
			compiled[p.Slug] = true
		}
	}
	names := map[string]string{}
	for _, c := range tree.Concepts {
		names[c.ConceptID] = c.Canonical
	}
	ids := make([]string, 0, len(tree.Concepts))
	for _, c := range tree.Concepts {
		ids = append(ids, c.ConceptID)
	}
	link := func(id, title string) string {
		if compiled[id] {
			return fmt.Sprintf("[[%s|%s]]", id, title)
		}
		return title
	}
	renderConcept := func(id string) string {
		if compiled[id] {
			return link(id, names[id])
		}
		return names[id] + "（未生成页）"
	}
	var compiledConcepts int
	for _, id := range ids {
		if compiled[id] {
			compiledConcepts++
		}
	}
	uncompiledConcepts := len(ids) - compiledConcepts
	var index strings.Builder
	fmt.Fprintf(&index, "# 知识地图（%d 个概念）\n", len(ids))
	if uncompiledConcepts > 0 {
		fmt.Fprintf(&index, "\n> 注：当前已为 %d 个高频概念生成独立页面（带双链），其余 %d 个暂仅保留概念索引。\n", compiledConcepts, uncompiledConcepts)
	}
	for _, topic := range tree.Topics {
		fmt.Fprintf(&index, "\n## %s（%d 个概念）\n\n%s\n", link(topic.TopicID, topic.Title), len(topic.ConceptIDs), topic.Intro)
		if len(topic.Subtopics) <= 1 {
			index.WriteString("\n")
			for _, id := range sortCompiledFirst(topic.ConceptIDs, compiled) {
				fmt.Fprintf(&index, "- %s\n", renderConcept(id))
			}
			continue
		}
		for _, node := range topic.Subtopics {
			fmt.Fprintf(&index, "\n### %s（%d）\n\n", node.Title, len(node.ConceptIDs))
			for _, id := range sortCompiledFirst(node.ConceptIDs, compiled) {
				fmt.Fprintf(&index, "- %s\n", renderConcept(id))
			}
		}
	}
	old, err := readPage(b.Lib, "index.md")
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if isUntouchedDefaultIndex(old) {
		old = nil
	}
	if old != nil && strings.TrimSpace(old.Body) == strings.TrimSpace(index.String()) {
		return nil
	}
	fm := model.WikiFrontmatter{Slug: "index", Title: "知识地图", PageType: "index"}
	return b.savePage(ctx, "index.md", old, fm, index.String(), nil)
}

func sortCompiledFirst(list []string, compiled map[string]bool) []string {
	sorted := slices.Clone(list)
	slices.SortStableFunc(sorted, func(a, c string) int {
		if compiled[a] != compiled[c] {
			if compiled[a] {
				return -1
			}
			return 1
		}
		return 0
	})
	return sorted
}

func isUntouchedDefaultIndex(old *model.WikiPage) bool {
	if old == nil || old.Frontmatter.Locked || len(old.Frontmatter.SectionHashes) != 0 {
		return false
	}
	def := strings.TrimSpace(strings.ReplaceAll(library.DefaultIndexTemplate(), "\r\n", "\n"))
	cur := strings.TrimSpace(strings.ReplaceAll(old.RawMarkdown, "\r\n", "\n"))
	return def != "" && cur == def
}

func (e *Engine) mapPath() string { return filepath.Join(e.Lib.Root, "build", "map.json") }
func (e *Engine) LoadMap(ctx context.Context) (*MapTree, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(e.mapPath())
	if err != nil {
		return nil, err
	}
	var tree MapTree
	if err = json.Unmarshal(data, &tree); err != nil {
		return nil, err
	}
	return &tree, nil
}

func (e *Engine) BuildMapTree(ctx context.Context) (*MapTree, error) { return e.LoadMap(ctx) }

func isInvalidTopicTitle(title string) bool {
	t := strings.TrimSpace(title)
	return t == "" || strings.HasPrefix(t, "无法") || strings.Contains(t, "缺少聚类数据") || strings.Contains(t, "输入内容")
}

func fallbackClusterForOrphan(orphan []string, keep [][]string, conceptTags map[string]map[string]bool) int {
	if len(keep) == 0 {
		return -1
	}
	orphanTags := map[string]bool{}
	orphanTops := map[string]bool{}
	for _, cid := range orphan {
		for tag := range conceptTags[cid] {
			orphanTags[tag] = true
			if top := tagTop(tag); top != "" {
				orphanTops[top] = true
			}
		}
	}
	bestIdx := -1
	bestScore := 0
	largestIdx := 0
	for i, k := range keep {
		if len(k) > len(keep[largestIdx]) {
			largestIdx = i
		}
		if len(orphanTags) == 0 {
			continue
		}
		clusterTags := map[string]bool{}
		clusterTops := map[string]bool{}
		for _, cid := range k {
			for tag := range conceptTags[cid] {
				clusterTags[tag] = true
				if top := tagTop(tag); top != "" {
					clusterTops[top] = true
				}
			}
		}
		score := 0
		for tag := range orphanTags {
			if clusterTags[tag] {
				score += 3
			}
		}
		for top := range orphanTops {
			if clusterTops[top] {
				score++
			}
		}
		if score > bestScore || (score > 0 && score == bestScore && (bestIdx < 0 || len(k) > len(keep[bestIdx]))) {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx >= 0 {
		return bestIdx
	}
	return largestIdx
}

func (b *build) mergeOrphanClusters(
	ctx context.Context,
	groups [][]string,
	names map[string]string,
	frequency map[string]int,
	summary map[string]string,
	conceptTags map[string]map[string]bool,
) [][]string {
	var sorted [][]string
	for _, g := range groups {
		if len(g) == 0 {
			continue
		}
		cp := slices.Clone(g)
		slices.Sort(cp)
		sorted = append(sorted, cp)
	}
	if len(sorted) <= 1 {
		return sorted
	}
	slices.SortFunc(sorted, func(a, c []string) int {
		if diff := len(c) - len(a); diff != 0 {
			return diff
		}
		return strings.Compare(a[0], c[0])
	})

	isOrphan := func(g []string) bool {
		if len(g) == 1 {
			return true
		}
		for _, id := range g {
			if frequency[id] > 0 || strings.TrimSpace(summary[id]) != "" {
				return false
			}
		}
		return true
	}

	var keep, orphans [][]string
	for _, g := range sorted {
		if isOrphan(g) {
			orphans = append(orphans, g)
		} else {
			keep = append(keep, g)
		}
	}
	if len(keep) == 0 || len(orphans) == 0 {
		return sorted
	}

	baseCount := len(keep)
	assigned := make([]int, len(orphans))
	decided := make([]bool, len(orphans))

	if b != nil && b.Provider != nil && b.Lib != nil {
		type clusterBrief struct {
			Idx      int      `json:"idx"`
			Concepts []string `json:"concepts"`
			Tags     []string `json:"tags,omitempty"`
		}
		type orphanBrief struct {
			OrphanIdx int      `json:"orphan_idx"`
			Concepts  []string `json:"concepts"`
			Summary   string   `json:"summary,omitempty"`
			Tags      []string `json:"tags,omitempty"`
		}
		clustersPayload := make([]clusterBrief, len(keep))
		for i, k := range keep {
			var rep []string
			tagSet := map[string]bool{}
			for _, cid := range k {
				label := names[cid]
				if label == "" {
					label = cid
				}
				if len(rep) < 8 {
					rep = append(rep, label)
				}
				for t := range conceptTags[cid] {
					tagSet[t] = true
				}
			}
			clustersPayload[i] = clusterBrief{
				Idx:      i,
				Concepts: rep,
				Tags:     slices.Sorted(maps.Keys(tagSet)),
			}
		}
		orphansPayload := make([]orphanBrief, len(orphans))
		for i, o := range orphans {
			var rep []string
			var sum string
			tagSet := map[string]bool{}
			for _, cid := range o {
				label := names[cid]
				if label == "" {
					label = cid
				}
				rep = append(rep, label)
				if sum == "" && strings.TrimSpace(summary[cid]) != "" {
					sum = strings.TrimSpace(summary[cid])
				}
				for t := range conceptTags[cid] {
					tagSet[t] = true
				}
			}
			orphansPayload[i] = orphanBrief{
				OrphanIdx: i,
				Concepts:  rep,
				Summary:   sum,
				Tags:      slices.Sorted(maps.Keys(tagSet)),
			}
		}
		payload, _ := json.Marshal(map[string]any{
			"clusters": clustersPayload,
			"orphans":  orphansPayload,
		})
		orphanSchema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"assignments": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"orphan_idx":         map[string]any{"type": "integer"},
							"target_cluster_idx": map[string]any{"type": "integer"},
						},
						"required": []string{"orphan_idx", "target_cluster_idx"},
					},
				},
			},
			"required": []string{"assignments"},
		}
		var resp struct {
			Assignments []struct {
				OrphanIdx        int `json:"orphan_idx"`
				TargetClusterIdx int `json:"target_cluster_idx"`
			} `json:"assignments"`
		}
		formatInstr := `将每个孤立概念簇（orphans）归入语义最契合的目标主题簇 idx（0..N-1）；若某孤立概念属于完全独立的主题，则将 target_cluster_idx 设为 -1 保留独立主题。JSON: {"assignments":[{"orphan_idx":0,"target_cluster_idx":0}]}`
		if _, err := b.chatWithRole(ctx, roleFast, "s3_name.md", formatInstr, string(payload), orphanSchema, &resp); err == nil {
			for _, a := range resp.Assignments {
				if a.OrphanIdx < 0 || a.OrphanIdx >= len(orphans) || decided[a.OrphanIdx] {
					continue
				}
				if a.TargetClusterIdx == -1 || (a.TargetClusterIdx >= 0 && a.TargetClusterIdx < baseCount) {
					assigned[a.OrphanIdx] = a.TargetClusterIdx
					decided[a.OrphanIdx] = true
				}
			}
		}
	}

	var standalone [][]string
	for i, o := range orphans {
		target := -2
		if decided[i] {
			target = assigned[i]
		} else {
			target = fallbackClusterForOrphan(o, keep[:baseCount], conceptTags)
		}
		if target == -1 {
			standalone = append(standalone, slices.Clone(o))
			continue
		}
		if target < 0 || target >= baseCount {
			target = fallbackClusterForOrphan(o, keep[:baseCount], conceptTags)
		}
		keep[target] = append(keep[target], o...)
		slices.Sort(keep[target])
	}
	keep = append(keep, standalone...)
	slices.SortFunc(keep, func(a, c []string) int {
		if diff := len(c) - len(a); diff != 0 {
			return diff
		}
		return strings.Compare(a[0], c[0])
	})
	return keep
}
