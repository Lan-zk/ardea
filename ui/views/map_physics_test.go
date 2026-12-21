package views

import (
	"fmt"
	"math"
	"testing"
)

func TestRunInitialLayoutSeparatesNodesAndAvoidsNaN(t *testing.T) {
	nodes := make([]MapNode, 30)
	for i := range nodes {
		nodes[i] = MapNode{
			Slug:    fmt.Sprintf("n-%d", i),
			Title:   fmt.Sprintf("Node %d", i),
			Cluster: i % 4,
			Active:  true,
		}
	}
	var edges []MapEdge
	for i := 0; i < 29; i++ {
		edges = append(edges, MapEdge{
			From:          nodes[i].Slug,
			To:            nodes[(i+1)%30].Slug,
			Kind:          "wikilink",
			Weight:        1,
			Bidirectional: i%2 == 0,
		})
	}

	RunInitialLayout(nodes, edges, DefaultMapPhysics(), 90)

	minX, maxX := float32(1e9), float32(-1e9)
	for i, n := range nodes {
		if math.IsNaN(float64(n.X)) || math.IsNaN(float64(n.Y)) || math.IsInf(float64(n.X), 0) || math.IsInf(float64(n.Y), 0) {
			t.Fatalf("node %d has non-finite coords: (%v, %v)", i, n.X, n.Y)
		}
		if n.X < minX {
			minX = n.X
		}
		if n.X > maxX {
			maxX = n.X
		}
	}
	if maxX-minX < 20 {
		t.Fatalf("expected nodes to spread out, got span %v", maxX-minX)
	}
}

func TestRebuildVisibleAndLocalGraphBFS(t *testing.T) {
	st := &MapViewState{
		AllNodes: []MapNode{
			{Slug: "index", Title: "Index", IsIndex: true, Active: true},
			{Slug: "a", Title: "A", Cluster: 0, Active: true},
			{Slug: "b", Title: "B", Cluster: 0, Active: true},
			{Slug: "c", Title: "C", Cluster: 1, Active: true},
			{Slug: "d", Title: "D", Cluster: 1, Active: false},
			{Slug: "orphan", Title: "Orphan", Cluster: 2, Active: true},
		},
		AllEdges: []MapEdge{
			{From: "index", To: "a", Kind: "wikilink", Weight: 1},
			{From: "a", To: "b", Kind: "wikilink", Weight: 1, Bidirectional: true},
			{From: "b", To: "c", Kind: "wikilink", Weight: 1},
			{From: "c", To: "d", Kind: "cooccur", Weight: 0.8},
		},
		HideOrphans: true,
		HideIndex:   true,
	}

	st.RebuildVisibleAndLayout()
	// index and orphan and d (only connected via cooccur while ShowCooccur=false) should be hidden.
	if len(st.Nodes) != 3 {
		t.Fatalf("expected 3 visible nodes (a, b, c), got %d: %+v", len(st.Nodes), st.Nodes)
	}

	// Local mode 1-hop around "a" should include only "a" and "b".
	st.SelectedSlug = "a"
	st.LocalMode = true
	st.LocalDepth = 1
	st.RebuildVisibleAndLayout()
	if len(st.Nodes) != 2 {
		t.Fatalf("expected 2 nodes in 1-hop local graph around a, got %d", len(st.Nodes))
	}

	// Local mode 2-hop around "a" should include "a", "b", "c".
	st.LocalDepth = 2
	st.RebuildVisibleAndLayout()
	if len(st.Nodes) != 3 {
		t.Fatalf("expected 3 nodes in 2-hop local graph around a, got %d", len(st.Nodes))
	}
}
