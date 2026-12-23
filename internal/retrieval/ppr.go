package retrieval

import (
	"context"
	"fmt"
	"sort"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

// Phase 2 conditional experiment primitives (default OFF). Subgraph PPR and
// optional reranking perform zero graph work / zero calls unless explicitly
// enabled in ExperimentsConfig.

const (
	// MatchKindGraphNavigationOnly marks PPR output as a navigation clue only.
	// Graph paths must never be promoted directly to a formal citation.
	MatchKindGraphNavigationOnly = "graph_navigation_only"

	defaultPPRAlpha         = 0.85
	defaultPPRMaxIterations = 50
	defaultPPRTolerance     = 1e-8
	defaultPPRMaxNodes      = 256
)

// PPRConfig bounds the personalized PageRank experiment. Every limit is
// hard-enforced; when Enabled is false RunBoundedPPR returns (nil, nil)
// immediately without allocating any graph structure.
type PPRConfig struct {
	Enabled              bool
	Alpha                float64
	MaxIterations        int
	Tolerance            float64
	MaxNodes             int
	AllowedRelations     []string
	AllowedBookIDs       []string
	ActiveRevisionByBook map[string]string
}

// PPRHit is a navigation-only graph diffusion hit. MatchKind is always
// MatchKindGraphNavigationOnly.
type PPRHit struct {
	NodeID     string  `json:"node_id"`
	BookID     string  `json:"book_id"`
	RevisionID string  `json:"revision_id"`
	SectionID  string  `json:"section_id"`
	BlockID    string  `json:"block_id,omitempty"`
	Score      float64 `json:"score"`
	Hop        int     `json:"hop"`
	MatchKind  string  `json:"match_kind"`
}

// pprExplicitEvidenceRelations is the default relation whitelist: explicit
// evidence edges only. AI-suggested SKOS transitive relations (broader,
// narrower, related, skos:*) are deliberately excluded.
var pprExplicitEvidenceRelations = map[string]bool{
	"defines":     true,
	"answers":     true,
	"supports":    true,
	"refutes":     true,
	"qualifies":   true,
	"supersedes":  true,
	"resolves":    true,
	"foreshadows": true,
	"cites":       true,
	"cross_ref":   true,
}

// RunBoundedPPR runs a deterministic bounded personalized PageRank over the
// explicit evidence graph formed by units and edges, restricted to
// cfg.AllowedBookIDs, active revisions and cfg.AllowedRelations, and capped at
// cfg.MaxNodes. The result is sorted deterministically (score desc, node ID
// asc) and every hit is labeled graph_navigation_only.
func RunBoundedPPR(cfg PPRConfig, units []model.EvidenceUnit, edges []model.EvidenceEdge, seeds []string, limit int) ([]PPRHit, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	alpha := cfg.Alpha
	if alpha == 0 {
		alpha = defaultPPRAlpha
	}
	if alpha <= 0 || alpha >= 1 {
		return nil, fmt.Errorf("ppr: alpha must be in (0,1), got %v", cfg.Alpha)
	}
	tolerance := cfg.Tolerance
	if tolerance <= 0 {
		tolerance = defaultPPRTolerance
	}
	maxIterations := cfg.MaxIterations
	if maxIterations <= 0 {
		maxIterations = defaultPPRMaxIterations
	}
	maxNodes := cfg.MaxNodes
	if maxNodes <= 0 {
		maxNodes = defaultPPRMaxNodes
	}

	// Strict scope: an empty book whitelist admits no books at all.
	if len(cfg.AllowedBookIDs) == 0 {
		return nil, nil
	}
	allowedBooks := make(map[string]bool, len(cfg.AllowedBookIDs))
	for _, id := range cfg.AllowedBookIDs {
		if id != "" {
			allowedBooks[id] = true
		}
	}
	if len(allowedBooks) == 0 {
		return nil, nil
	}

	allowedRelations := make(map[string]bool, len(pprExplicitEvidenceRelations))
	if len(cfg.AllowedRelations) == 0 {
		for rel := range pprExplicitEvidenceRelations {
			allowedRelations[rel] = true
		}
	} else {
		for _, rel := range cfg.AllowedRelations {
			if !pprExplicitEvidenceRelations[rel] {
				return nil, fmt.Errorf("ppr: relation %q is not an explicit evidence relation", rel)
			}
			allowedRelations[rel] = true
		}
	}

	hasActiveFilter := len(cfg.ActiveRevisionByBook) > 0

	// Eligible node set under book/revision filters.
	nodes := make(map[string]model.EvidenceUnit, len(units))
	for _, u := range units {
		if u.ID == "" {
			continue
		}
		if _, dup := nodes[u.ID]; dup {
			continue
		}
		if !allowedBooks[u.BookID] {
			continue
		}
		if hasActiveFilter {
			active, ok := cfg.ActiveRevisionByBook[u.BookID]
			if !ok || u.RevisionID != active {
				continue
			}
		}
		nodes[u.ID] = u
	}
	if len(nodes) == 0 {
		return nil, nil
	}

	// Valid seeds that exist in the eligible node set; uniform teleport.
	seedSet := make(map[string]bool, len(seeds))
	validSeeds := make([]string, 0, len(seeds))
	for _, s := range seeds {
		if _, ok := nodes[s]; ok && !seedSet[s] {
			seedSet[s] = true
			validSeeds = append(validSeeds, s)
		}
	}
	if len(validSeeds) == 0 {
		return nil, nil
	}
	sort.Strings(validSeeds)

	// Filter edges: allowed relation, active-or-empty status, endpoints
	// eligible, edge book/revision allowed, valid evidence edge semantics.
	type edgeKey struct{ from, to string }
	edgeSeen := make(map[edgeKey]bool)
	adjSet := make(map[string]map[string]bool)
	addEdge := func(from, to string) {
		k := edgeKey{from, to}
		if edgeSeen[k] {
			return
		}
		edgeSeen[k] = true
		if adjSet[from] == nil {
			adjSet[from] = map[string]bool{}
		}
		adjSet[from][to] = true
	}
	for _, e := range edges {
		if !allowedRelations[e.Relation] {
			continue
		}
		if e.Status != "" && e.Status != "active" {
			continue
		}
		from, okFrom := nodes[e.FromID]
		to, okTo := nodes[e.ToID]
		if !okFrom || !okTo {
			continue
		}
		if e.BookID != "" && !allowedBooks[e.BookID] {
			continue
		}
		if e.RevisionID != "" && (e.RevisionID != from.RevisionID || e.RevisionID != to.RevisionID) {
			continue
		}
		if hasActiveFilter {
			book := e.BookID
			if book == "" {
				book = from.BookID
			}
			active, ok := cfg.ActiveRevisionByBook[book]
			if !ok || (e.RevisionID != "" && e.RevisionID != active) {
				continue
			}
		}
		if err := model.ValidateEdge(from.Kind, e.Relation, to.Kind); err != nil {
			continue
		}
		addEdge(e.FromID, e.ToID)
	}

	// Deterministic BFS hop distance from seeds (outbound) for the hard
	// MaxNodes truncation: keep seeds first, then nearest hops, then node ID.
	hop := make(map[string]int)
	queue := make([]string, 0, len(validSeeds))
	for _, s := range validSeeds {
		hop[s] = 0
		queue = append(queue, s)
	}
	neighbors := func(id string) []string {
		ns := make([]string, 0, len(adjSet[id]))
		for to := range adjSet[id] {
			ns = append(ns, to)
		}
		sort.Strings(ns)
		return ns
	}
	for head := 0; head < len(queue); head++ {
		u := queue[head]
		for _, v := range neighbors(u) {
			if _, seen := hop[v]; seen {
				continue
			}
			hop[v] = hop[u] + 1
			queue = append(queue, v)
		}
	}
	candidates := make([]string, 0, len(validSeeds)+len(hop))
	seenCand := make(map[string]bool)
	for _, s := range validSeeds {
		if !seenCand[s] {
			seenCand[s] = true
			candidates = append(candidates, s)
		}
	}
	reachable := make([]string, 0, len(hop))
	for id := range hop {
		if !seenCand[id] {
			seenCand[id] = true
			reachable = append(reachable, id)
		}
	}
	sort.Slice(reachable, func(i, j int) bool {
		if hop[reachable[i]] != hop[reachable[j]] {
			return hop[reachable[i]] < hop[reachable[j]]
		}
		return reachable[i] < reachable[j]
	})
	candidates = append(candidates, reachable...)
	if len(candidates) > maxNodes {
		candidates = candidates[:maxNodes]
	}
	if len(candidates) == 0 {
		return nil, nil
	}
	kept := make(map[string]bool, len(candidates))
	order := append([]string(nil), candidates...)
	sort.Strings(order)
	for _, id := range order {
		kept[id] = true
	}

	keptSeeds := make([]string, 0, len(validSeeds))
	for _, s := range validSeeds {
		if kept[s] {
			keptSeeds = append(keptSeeds, s)
		}
	}
	if len(keptSeeds) == 0 {
		return nil, nil
	}
	tele := make(map[string]float64, len(kept))
	teleWeight := 1.0 / float64(len(keptSeeds))
	for _, s := range keptSeeds {
		tele[s] = teleWeight
	}

	adj := make(map[string][]string, len(kept))
	for _, u := range order {
		for _, v := range neighbors(u) {
			if kept[v] {
				adj[u] = append(adj[u], v)
			}
		}
		// neighbors already sorted; kept filter preserves order.
	}

	x := make(map[string]float64, len(kept))
	for _, id := range order {
		x[id] = tele[id]
	}
	next := make(map[string]float64, len(kept))
	for iter := 0; iter < maxIterations; iter++ {
		dangling := 0.0
		for _, id := range order {
			next[id] = (1 - alpha) * tele[id]
		}
		for _, u := range order {
			deg := len(adj[u])
			if deg == 0 {
				dangling += x[u]
				continue
			}
			share := alpha * x[u] / float64(deg)
			for _, v := range adj[u] {
				next[v] += share
			}
		}
		if dangling > 0 {
			bonus := alpha * dangling
			for _, s := range keptSeeds {
				next[s] += bonus * tele[s]
			}
		}
		diff := 0.0
		for _, id := range order {
			d := next[id] - x[id]
			if d < 0 {
				d = -d
			}
			diff += d
		}
		x, next = next, x
		if diff < tolerance {
			break
		}
	}

	hits := make([]PPRHit, 0, len(order))
	for _, id := range order {
		score := x[id]
		if score <= 0 {
			continue
		}
		u := nodes[id]
		hit := PPRHit{
			NodeID:     id,
			BookID:     u.BookID,
			RevisionID: u.RevisionID,
			SectionID:  u.SectionID,
			Score:      score,
			Hop:        hop[id],
			MatchKind:  MatchKindGraphNavigationOnly,
		}
		for _, bind := range u.Evidence {
			if bind.BlockID != "" {
				hit.BlockID = bind.BlockID
				break
			}
		}
		hits = append(hits, hit)
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].NodeID < hits[j].NodeID
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

// Reranker is an optional, explicit experimental hook. It is never invoked
// unless RerankEnabled is true and a non-nil implementation is supplied.
type Reranker interface {
	Rerank(ctx context.Context, query string, candidates []storage.SearchHit, limit int) ([]storage.SearchHit, error)
}

// ApplyOptionalRerank is a strict zero-overhead no-op when !enabled or r ==
// nil: it returns candidates unchanged without invoking any method.
func ApplyOptionalRerank(ctx context.Context, enabled bool, r Reranker, query string, candidates []storage.SearchHit, limit int) ([]storage.SearchHit, error) {
	if !enabled || r == nil {
		return candidates, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out, err := r.Rerank(ctx, query, candidates, limit)
	if err != nil {
		return nil, fmt.Errorf("rerank: %w", err)
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
