package retrieval

import (
	"context"
	"errors"
	"math"
	"testing"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

func pprUnit(id, bookID, revID, sectionID, kind string) model.EvidenceUnit {
	return model.EvidenceUnit{
		ID:         id,
		BookID:     bookID,
		RevisionID: revID,
		SectionID:  sectionID,
		Kind:       kind,
		Evidence:   []model.EvidenceBind{{BlockID: "blk-" + id, Role: "supports"}},
	}
}

func pprEdge(bookID, revID, from, relation, to string) model.EvidenceEdge {
	return model.EvidenceEdge{
		ID:         "e-" + from + "-" + relation + "-" + to,
		BookID:     bookID,
		RevisionID: revID,
		FromID:     from,
		Relation:   relation,
		ToID:       to,
		Status:     "active",
	}
}

func TestRunBoundedPPRDisabledIsZeroWork(t *testing.T) {
	// Even with malformed alpha and non-empty inputs, disabled config must
	// return immediately without validating or allocating graph state.
	cfg := PPRConfig{
		Alpha:                99,
		AllowedRelations:     []string{"not-a-real-relation"},
		AllowedBookIDs:       []string{"book-a"},
		ActiveRevisionByBook: map[string]string{"book-a": "rev-1"},
	}
	units := []model.EvidenceUnit{pprUnit("u1", "book-a", "rev-1", "s1", "claim")}
	edges := []model.EvidenceEdge{pprEdge("book-a", "rev-1", "u1", "supports", "u1")}
	hits, err := RunBoundedPPR(cfg, units, edges, []string{"u1"}, 10)
	if err != nil || hits != nil {
		t.Fatalf("disabled RunBoundedPPR = (%v, %v), want (nil, nil)", hits, err)
	}

	// Zero-value config is also disabled.
	if hits, err := RunBoundedPPR(PPRConfig{}, units, edges, []string{"u1"}, 10); err != nil || hits != nil {
		t.Fatalf("zero PPRConfig = (%v, %v), want (nil, nil)", hits, err)
	}
}

func TestRunBoundedPPRBookAndRevisionFilters(t *testing.T) {
	units := []model.EvidenceUnit{
		pprUnit("a1", "book-a", "rev-1", "s1", "claim"),
		pprUnit("a2", "book-a", "rev-1", "s1", "premise"),
		pprUnit("a3", "book-a", "rev-2", "s1", "claim"),
		pprUnit("b1", "book-b", "rev-1", "s2", "claim"),
	}
	edges := []model.EvidenceEdge{
		pprEdge("book-a", "rev-1", "a1", "supports", "a2"),
		pprEdge("book-a", "rev-2", "a1", "supports", "a3"),
		pprEdge("book-b", "rev-1", "a1", "cross_ref", "b1"),
		pprEdge("book-b", "rev-1", "b1", "cross_ref", "a1"),
	}
	cfg := PPRConfig{
		Enabled:              true,
		AllowedBookIDs:       []string{"book-a"},
		ActiveRevisionByBook: map[string]string{"book-a": "rev-1"},
	}
	hits, err := RunBoundedPPR(cfg, units, edges, []string{"a1"}, 0)
	if err != nil {
		t.Fatalf("RunBoundedPPR: %v", err)
	}
	if len(hits) != 2 {
		t.Fatalf("hits = %d, want 2 (a1, a2): %+v", len(hits), hits)
	}
	for _, h := range hits {
		if h.BookID != "book-a" || h.RevisionID != "rev-1" {
			t.Fatalf("out-of-scope hit leaked: %+v", h)
		}
		if h.NodeID == "a3" || h.NodeID == "b1" {
			t.Fatalf("inactive-revision or out-of-book node leaked: %+v", h)
		}
		if h.MatchKind != "graph_navigation_only" {
			t.Fatalf("hit %s match kind = %q", h.NodeID, h.MatchKind)
		}
		if h.BlockID != "blk-"+h.NodeID {
			t.Fatalf("hit %s block id = %q", h.NodeID, h.BlockID)
		}
	}

	// Active revision set blocks a1 from rev-2 when only rev-2 is active.
	cfg.ActiveRevisionByBook = map[string]string{"book-a": "rev-2"}
	rev2, err := RunBoundedPPR(cfg, units, edges, []string{"a1"}, 0)
	if err != nil {
		t.Fatalf("RunBoundedPPR rev-2: %v", err)
	}
	if rev2 != nil {
		t.Fatalf("seed a1 belongs to rev-1 only; rev-2 run should be empty, got %+v", rev2)
	}

	// Empty book whitelist admits nothing.
	if hits, err := RunBoundedPPR(PPRConfig{Enabled: true}, units, edges, []string{"a1"}, 10); err != nil || hits != nil {
		t.Fatalf("empty AllowedBookIDs = (%v, %v), want (nil, nil)", hits, err)
	}

	// Seed outside the allowed scope yields no results.
	if hits, err := RunBoundedPPR(PPRConfig{Enabled: true, AllowedBookIDs: []string{"book-a"}, ActiveRevisionByBook: map[string]string{"book-a": "rev-1"}}, units, edges, []string{"b1"}, 10); err != nil || hits != nil {
		t.Fatalf("out-of-scope seed = (%v, %v), want (nil, nil)", hits, err)
	}

	// Empty ActiveRevisionByBook must fail closed (admit no nodes).
	if hits, err := RunBoundedPPR(PPRConfig{Enabled: true, AllowedBookIDs: []string{"book-a"}}, units, edges, []string{"a1"}, 10); err != nil || hits != nil {
		t.Fatalf("empty ActiveRevisionByBook = (%v, %v), want (nil, nil)", hits, err)
	}
}

func TestRunBoundedPPPRelationWhitelist(t *testing.T) {
	units := []model.EvidenceUnit{
		pprUnit("u1", "book-a", "rev-1", "s1", "claim"),
		pprUnit("u2", "book-a", "rev-1", "s1", "premise"),
		pprUnit("u-skos", "book-a", "rev-1", "s1", "claim"),
		pprUnit("u-inactive", "book-a", "rev-1", "s1", "claim"),
		pprUnit("u-invalid", "book-a", "rev-1", "s1", "premise"),
	}
	edges := []model.EvidenceEdge{
		pprEdge("book-a", "rev-1", "u1", "supports", "u2"),
		pprEdge("book-a", "rev-1", "u1", "broader", "u-skos"),
		pprEdge("book-a", "rev-1", "u1", "skos:related", "u-skos"),
		{ID: "e-inactive", BookID: "book-a", RevisionID: "rev-1", FromID: "u1", Relation: "supports", ToID: "u-inactive", Status: "proposed"},
		{ID: "e-invalid", BookID: "book-a", RevisionID: "rev-1", FromID: "u1", Relation: "answers", ToID: "u-invalid", Status: "active"},
	}
	cfg := PPRConfig{Enabled: true, AllowedBookIDs: []string{"book-a"}, ActiveRevisionByBook: map[string]string{"book-a": "rev-1"}}

	hits, err := RunBoundedPPR(cfg, units, edges, []string{"u1"}, 0)
	if err != nil {
		t.Fatalf("RunBoundedPPR: %v", err)
	}
	got := map[string]bool{}
	for _, h := range hits {
		got[h.NodeID] = true
		if h.MatchKind != MatchKindGraphNavigationOnly {
			t.Fatalf("hit %s label = %q", h.NodeID, h.MatchKind)
		}
	}
	if !got["u1"] || !got["u2"] {
		t.Fatalf("expected u1 and u2 in hits, got %+v", hits)
	}
	if got["u-skos"] {
		t.Fatal("AI-suggested SKOS relation edge must be excluded from PPR traversal")
	}
	if got["u-inactive"] {
		t.Fatal("non-active edge must be excluded from PPR traversal")
	}
	if got["u-invalid"] {
		t.Fatal("semantically invalid evidence edge must be excluded from PPR traversal")
	}

	// Explicitly asking for a non-evidence / SKOS relation is rejected.
	for _, bad := range []string{"broader", "skos:broader", "related", "skos:related", "unknown"} {
		badCfg := PPRConfig{Enabled: true, AllowedBookIDs: []string{"book-a"}, AllowedRelations: []string{bad}}
		if _, err := RunBoundedPPR(badCfg, units, edges, []string{"u1"}, 0); err == nil {
			t.Fatalf("AllowedRelations=[%q] must be rejected", bad)
		}
	}

	// Narrowing to a subset of explicit evidence relations works.
	narrow := PPRConfig{Enabled: true, AllowedBookIDs: []string{"book-a"}, ActiveRevisionByBook: map[string]string{"book-a": "rev-1"}, AllowedRelations: []string{"cross_ref"}}
	narrowHits, err := RunBoundedPPR(narrow, units, edges, []string{"u1"}, 0)
	if err != nil {
		t.Fatalf("narrow AllowedRelations: %v", err)
	}
	if len(narrowHits) != 1 || narrowHits[0].NodeID != "u1" {
		t.Fatalf("narrow relation whitelist should only return seed, got %+v", narrowHits)
	}

	// Bad alpha is rejected.
	if _, err := RunBoundedPPR(PPRConfig{Enabled: true, AllowedBookIDs: []string{"book-a"}, Alpha: 1.0}, units, edges, []string{"u1"}, 0); err == nil {
		t.Fatal("alpha=1 must be rejected")
	}
}

func TestRunBoundedPPRMaxNodesAndDeterministicTieBreak(t *testing.T) {
	units := []model.EvidenceUnit{pprUnit("seed", "book-a", "rev-1", "s1", "claim")}
	leafIDs := []string{"n2", "n10", "n1", "n3", "n9"}
	for _, id := range leafIDs {
		units = append(units, pprUnit(id, "book-a", "rev-1", "s1", "claim"))
	}
	edges := []model.EvidenceEdge{}
	for _, id := range leafIDs {
		edges = append(edges, pprEdge("book-a", "rev-1", "seed", "cross_ref", id))
	}
	cfg := PPRConfig{
		Enabled:              true,
		AllowedBookIDs:       []string{"book-a"},
		ActiveRevisionByBook: map[string]string{"book-a": "rev-1"},
		MaxNodes:             4,
	}
	hits, err := RunBoundedPPR(cfg, units, edges, []string{"seed"}, 0)
	if err != nil {
		t.Fatalf("RunBoundedPPR: %v", err)
	}
	if len(hits) != 4 {
		t.Fatalf("MaxNodes=4 produced %d hits: %+v", len(hits), hits)
	}
	kept := map[string]bool{}
	for _, h := range hits {
		kept[h.NodeID] = true
	}
	// Truncation is deterministic: seed first, then hop-1 nodes sorted by ID,
	// so the lexicographically smallest leaf IDs survive: n1, n10, n2.
	for _, want := range []string{"seed", "n1", "n10", "n2"} {
		if !kept[want] {
			t.Fatalf("expected deterministic MaxNodes survivor %q, got %v", want, kept)
		}
	}
	if kept["n3"] || kept["n9"] {
		t.Fatalf("unexpected MaxNodes survivors: %v", kept)
	}
	// Equal leaf scores must be tie-broken by node ID ascending.
	if hits[len(hits)-3].NodeID != "n1" || hits[len(hits)-2].NodeID != "n10" || hits[len(hits)-1].NodeID != "n2" {
		t.Fatalf("tie-break order wrong: %+v", hits)
	}

	// Reversing units/edges and repeating yields byte-identical ordering.
	revUnits := make([]model.EvidenceUnit, 0, len(units))
	for i := len(units) - 1; i >= 0; i-- {
		revUnits = append(revUnits, units[i])
	}
	revEdges := make([]model.EvidenceEdge, 0, len(edges))
	for i := len(edges) - 1; i >= 0; i-- {
		revEdges = append(revEdges, edges[i])
	}
	again, err := RunBoundedPPR(cfg, revUnits, revEdges, []string{"seed"}, 0)
	if err != nil {
		t.Fatalf("RunBoundedPPR reordered: %v", err)
	}
	if len(again) != len(hits) {
		t.Fatalf("non-deterministic hit count: %d vs %d", len(again), len(hits))
	}
	for i := range hits {
		if hits[i].NodeID != again[i].NodeID || math.Abs(hits[i].Score-again[i].Score) > 1e-15 {
			t.Fatalf("non-deterministic result at %d: %+v vs %+v", i, hits[i], again[i])
		}
	}

	// Limit applies after deterministic ordering.
	limited, err := RunBoundedPPR(cfg, units, edges, []string{"seed"}, 2)
	if err != nil {
		t.Fatalf("RunBoundedPPR limited: %v", err)
	}
	if len(limited) != 2 || limited[0].NodeID != hits[0].NodeID || limited[1].NodeID != hits[1].NodeID {
		t.Fatalf("limit result mismatch: %+v vs %+v", limited, hits[:2])
	}

	// Seed must dominate its leaves; total probability mass sums to ~1.
	if hits[0].NodeID != "seed" {
		t.Fatalf("seed should rank first, got %+v", hits[0])
	}
	total := 0.0
	for _, h := range hits {
		if h.Score <= 0 {
			t.Fatalf("non-positive score: %+v", h)
		}
		if h.Hop != 0 && h.Hop != 1 {
			t.Fatalf("unexpected hop distance: %+v", h)
		}
		total += h.Score
	}
	if math.Abs(total-1.0) > 1e-6 {
		t.Fatalf("score mass = %v, want ~1", total)
	}
}

type spyReranker struct {
	calls int
	gotQ  string
	gotN  int
	out   []storage.SearchHit
	err   error
}

func (s *spyReranker) Rerank(ctx context.Context, query string, candidates []storage.SearchHit, limit int) ([]storage.SearchHit, error) {
	s.calls++
	s.gotQ = query
	s.gotN = len(candidates)
	if s.err != nil {
		return nil, s.err
	}
	if s.out != nil {
		return s.out, nil
	}
	return candidates, nil
}

func TestApplyOptionalRerank(t *testing.T) {
	candidates := []storage.SearchHit{
		{DocID: "d1", BookID: "b1", BlockID: "blk1", Score: 0.9},
		{DocID: "d2", BookID: "b1", BlockID: "blk2", Score: 0.8},
	}
	spy := &spyReranker{}

	// Disabled: strict no-op, reranker never called.
	out, err := ApplyOptionalRerank(context.Background(), false, spy, "q", candidates, 10)
	if err != nil {
		t.Fatalf("disabled rerank error: %v", err)
	}
	if spy.calls != 0 {
		t.Fatalf("disabled rerank invoked reranker %d times", spy.calls)
	}
	if len(out) != len(candidates) || out[0].DocID != "d1" || out[1].DocID != "d2" {
		t.Fatalf("disabled rerank altered candidates: %+v", out)
	}

	// Enabled but nil reranker: no-op, no panic.
	out, err = ApplyOptionalRerank(context.Background(), true, nil, "q", candidates, 10)
	if err != nil || len(out) != len(candidates) {
		t.Fatalf("nil reranker = (%v, %v)", out, err)
	}
	if out, err = ApplyOptionalRerank(context.Background(), false, nil, "q", nil, 10); err != nil || out != nil {
		t.Fatalf("disabled nil candidates = (%v, %v)", out, err)
	}

	// Enabled with reranker: invoked, result trimmed to limit.
	spy.out = []storage.SearchHit{
		{DocID: "d2", BookID: "b1", BlockID: "blk2", Score: 0.95},
		{DocID: "d1", BookID: "b1", BlockID: "blk1", Score: 0.5},
		{DocID: "d3", BookID: "b1", BlockID: "blk3", Score: 0.1},
	}
	out, err = ApplyOptionalRerank(context.Background(), true, spy, "query", candidates, 2)
	if err != nil {
		t.Fatalf("enabled rerank error: %v", err)
	}
	if spy.calls != 1 || spy.gotQ != "query" || spy.gotN != 2 {
		t.Fatalf("reranker args wrong: calls=%d q=%q n=%d", spy.calls, spy.gotQ, spy.gotN)
	}
	if len(out) != 2 || out[0].DocID != "d2" || out[1].DocID != "d1" {
		t.Fatalf("rerank output = %+v", out)
	}

	// Reranker error is wrapped, not swallowed.
	wantErr := errors.New("rerank backend down")
	spy.err = wantErr
	if _, err := ApplyOptionalRerank(context.Background(), true, spy, "query", candidates, 2); !errors.Is(err, wantErr) {
		t.Fatalf("rerank error not wrapped: %v", err)
	}
}
