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

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage/hnsw"
)

type TopicNode struct {
	Title      string   `json:"title"`
	ConceptIDs []string `json:"concept_ids"`
}

type TopicCluster struct {
	TopicID    string      `json:"topic_id"`
	Title      string      `json:"title"`
	Intro      string      `json:"intro"`
	ConceptIDs []string    `json:"concept_ids"`
	Subtopics  []TopicNode `json:"subtopics"`
}

type MapTree struct {
	Topics   []TopicCluster  `json:"topics"`
	Concepts []model.Concept `json:"concepts"`
	Edges    []model.Link    `json:"edges"`
}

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
	tree := &MapTree{Concepts: concepts}
	lookup := conceptLookup(concepts)
	counts := map[[2]string]int{}
	frequency := map[string]int{}
	summary := map[string]string{}
	for _, card := range cards {
		ids := cardConcepts(card, lookup)
		for i, a := range ids {
			frequency[a]++
			if summary[a] == "" {
				summary[a] = card.Summary
			}
			for _, other := range ids[i+1:] {
				counts[[2]string{a, other}]++
			}
		}
	}
	ids := slices.Sorted(maps.Keys(vectors))
	names := map[string]string{}
	for _, c := range concepts {
		names[c.ConceptID] = c.Canonical
	}
	edgeMap := map[[2]string]*model.Link{}
	for pair, cnt := range counts {
		if cnt <= 0 {
			continue
		}
		a, c := pair[0], pair[1]
		if a > c {
			a, c = c, a
		}
		key := [2]string{a, c}
		if _, ok := vectors[a]; !ok {
			continue
		}
		if _, ok := vectors[c]; !ok {
			continue
		}
		edgeMap[key] = &model.Link{SourceSlug: a, TargetSlug: c, Weight: float64(cnt), Kind: "cooccur"}
	}
	mem := hnsw.NewMemoryStore()
	for _, id := range ids {
		if len(vectors[id]) > 0 {
			_ = mem.Upsert(id, vectors[id], map[string]string{"section_id": id})
		}
	}
	topK := min(9, len(ids))
	for _, a := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(vectors[a]) == 0 || topK <= 1 {
			continue
		}
		hits, searchErr := mem.Search(vectors[a], topK, nil)
		if searchErr != nil {
			continue
		}
		for _, h := range hits {
			other := h.DocID
			if other == "" {
				other = h.SectionID
			}
			if other == "" || other == a || len(vectors[other]) == 0 {
				continue
			}
			sim := cosine(vectors[a], vectors[other])
			if sim < 0.78 {
				continue
			}
			x, y := a, other
			if x > y {
				x, y = y, x
			}
			key := [2]string{x, y}
			if existing, ok := edgeMap[key]; ok {
				existing.Weight += sim
			} else {
				edgeMap[key] = &model.Link{SourceSlug: x, TargetSlug: y, Weight: sim, Kind: "semantic"}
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
	topicOf := map[string]string{}

	for _, group := range levels[len(levels)-1] {
		topic := TopicCluster{TopicID: shortID("t", strings.Join(group, ",")), ConceptIDs: group}
		var examples []string
		for _, id := range group {
			topicOf[id] = topic.TopicID
			example := names[id]
			if len(examples) < 3 {
				example += " — " + summary[id]
			}
			examples = append(examples, example)
		}
		var subGroups [][]string
		for _, sub := range subgroups {
			if topicOf[sub[0]] != topic.TopicID {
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
				"title":    map[string]any{"type": "string"},
				"intro":    map[string]any{"type": "string"},
				"subtopics": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
			"required": []string{"title", "intro"},
		}
		if _, err := b.chatWithSchema(ctx, "s3_name.md", `JSON: {"title":"主题","intro":"一句话导语","subtopics":["可选子主题名"]}`, userInput, s3Schema, &label); err != nil {
			return nil, err
		}
		topic.Title, topic.Intro = label.Title, label.Intro
		if topic.Title == "" {
			topic.Title = names[group[0]]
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
	specs, err := b.pages(ctx, cards, tree)
	if err != nil {
		return nil, err
	}
	compiled := map[string]bool{}
	for _, p := range specs {
		_, compiled[p.fm.Slug] = b.Lib.PageTypes[p.fm.PageType]
	}
	link := func(id, title string) string {
		if compiled[id] {
			return fmt.Sprintf("[[%s|%s]]", id, title)
		}
		return title
	}
	sortConceptIDs := func(list []string) []string {
		sorted := slices.Clone(list)
		slices.SortFunc(sorted, func(a, c string) int {
			if compiled[a] != compiled[c] {
				if compiled[a] {
					return -1
				}
				return 1
			}
			if diff := frequency[c] - frequency[a]; diff != 0 {
				return diff
			}
			return strings.Compare(names[a], names[c])
		})
		return sorted
	}
	var index strings.Builder
	fmt.Fprintf(&index, "# 知识地图（%d 个概念）\n", len(ids))
	for _, topic := range tree.Topics {
		fmt.Fprintf(&index, "\n## %s（%d 个概念）\n\n%s\n", link(topic.TopicID, topic.Title), len(topic.ConceptIDs), topic.Intro)
		if len(topic.Subtopics) <= 1 {
			index.WriteString("\n")
			for _, id := range sortConceptIDs(topic.ConceptIDs) {
				fmt.Fprintf(&index, "- %s\n", link(id, names[id]))
			}
			continue
		}
		for _, node := range topic.Subtopics {
			fmt.Fprintf(&index, "\n### %s（%d）\n\n", node.Title, len(node.ConceptIDs))
			for _, id := range sortConceptIDs(node.ConceptIDs) {
				fmt.Fprintf(&index, "- %s\n", link(id, names[id]))
			}
		}
	}
	old, err := readPage(b.Lib, "index.md")
	if err != nil && !os.IsNotExist(err) {
		return nil, err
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
