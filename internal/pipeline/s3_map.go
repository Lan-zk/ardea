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

func (b *build) createMap(ctx context.Context, cards []model.SectionCard, concepts []model.Concept, vectors map[string][]float32) (*MapTree, error) {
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
	for _, card := range cards {
		ids := cardConceptsWithRulesAndSplits(card, lookup, rules, b.surfaceSplits[card.BookID])
		if len(ids) > 0 {
			tree.CardConcepts[card.CardID] = append(tree.CardConcepts[card.CardID], ids...)
		}
		workKey := workIDs[card.BookID]
		if workKey == "" {
			workKey = card.BookID
		}
		tags := classes[card.BookID].Tags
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
	ids := slices.Sorted(maps.Keys(vectors))
	names := map[string]string{}
	for _, c := range concepts {
		names[c.ConceptID] = c.Canonical
	}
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
		if _, ok := vectors[a]; !ok {
			continue
		}
		if _, ok := vectors[c]; !ok {
			continue
		}
		edgeMap[pair] = &model.Link{SourceSlug: a, TargetSlug: c, Weight: min(float64(sat)/6.0, 1.0), Kind: "cooccur"}
	}
	idVecs := make([][]float32, len(ids))
	for i, id := range ids {
		idVecs[i] = vectors[id]
	}
	neighbors, err := topKNeighbors(ctx, ids, idVecs, 8, 0.78)
	if err != nil {
		return nil, err
	}
	seenSemantic := map[[2]string]bool{}
	for _, a := range ids {
		for _, h := range neighbors[a] {
			x, y := a, h.ID
			if x == y {
				continue
			}
			if x > y {
				x, y = y, x
			}
			key := [2]string{x, y}
			if seenSemantic[key] {
				continue
			}
			seenSemantic[key] = true
			if existing, ok := edgeMap[key]; ok {
				existing.Weight += h.Sim
			} else {
				edgeMap[key] = &model.Link{SourceSlug: x, TargetSlug: y, Weight: h.Sim, Kind: "semantic"}
			}
		}
	}
	for _, key := range slices.SortedFunc(maps.Keys(edgeMap), func(a, b [2]string) int {
		if a[0] != b[0] {
			return strings.Compare(a[0], b[0])
		}
		return strings.Compare(a[1], b[1])
	}) {
		tree.Edges = append(tree.Edges, *edgeMap[key])
	}
	levels := ClusterLouvain(ids, tree.Edges)
	subgroups := levels[max(0, len(levels)-2)]
	topGroups := mergeOrphanClusters(levels[len(levels)-1], vectors, frequency, summary)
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

func meanCentroid(ids []string, vectors map[string][]float32) []float32 {
	var sum []float64
	count := 0
	for _, id := range ids {
		v := vectors[id]
		if len(v) == 0 {
			continue
		}
		if sum == nil {
			sum = make([]float64, len(v))
		}
		for i := 0; i < len(sum) && i < len(v); i++ {
			sum[i] += float64(v[i])
		}
		count++
	}
	if count == 0 || len(sum) == 0 {
		return nil
	}
	out := make([]float32, len(sum))
	inv := 1.0 / float64(count)
	for i, s := range sum {
		out[i] = float32(s * inv)
	}
	return out
}

func mergeOrphanClusters(groups [][]string, vectors map[string][]float32, frequency map[string]int, summary map[string]string) [][]string {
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
	slices.SortFunc(sorted, func(a, b []string) int {
		if diff := len(b) - len(a); diff != 0 {
			return diff
		}
		return strings.Compare(a[0], b[0])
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
	if len(keep) == 0 {
		// All clusters were singletons/empty; keep the first as the anchor and fold the rest if any.
		return sorted
	}
	centroids := make([][]float32, len(keep))
	for i, k := range keep {
		centroids[i] = meanCentroid(k, vectors)
	}
	for _, o := range orphans {
		oc := meanCentroid(o, vectors)
		bestIdx := -1
		bestSim := -2.0
		largestIdx := 0
		for i, kc := range centroids {
			if len(keep[i]) > len(keep[largestIdx]) {
				largestIdx = i
			}
			if len(oc) > 0 && len(kc) > 0 {
				sim := cosine(oc, kc)
				if sim >= 0.50 && (sim > bestSim || (sim == bestSim && len(keep[i]) > len(keep[bestIdx]))) {
					bestSim = sim
					bestIdx = i
				}
			}
		}
		if bestIdx < 0 {
			bestIdx = largestIdx
		}
		keep[bestIdx] = append(keep[bestIdx], o...)
		slices.Sort(keep[bestIdx])
		centroids[bestIdx] = meanCentroid(keep[bestIdx], vectors)
	}
	slices.SortFunc(keep, func(a, b []string) int {
		if diff := len(b) - len(a); diff != 0 {
			return diff
		}
		return strings.Compare(a[0], b[0])
	})
	return keep
}
