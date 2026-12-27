package storage

import "testing"

func TestRRFMergeTagsLexicalSource(t *testing.T) {
	a := []SearchHit{{DocID: "d1", SectionID: "s1", BookID: "b1", Source: "semantic-legacy"}, {DocID: "d2", SectionID: "s2", BookID: "b1"}}
	b := []SearchHit{{DocID: "d2", SectionID: "s2", BookID: "b1"}, {DocID: "d3", SectionID: "s3", BookID: "b2", Source: "lexical_expanded"}}
	out := RRFMergeWeighted([][]SearchHit{a, b}, []float64{1.0, 0.45}, 60, 10, 0)
	if len(out) != 3 {
		t.Fatalf("merged = %+v", out)
	}
	got := map[string]string{}
	for _, h := range out {
		got[h.DocID] = h.Source
	}
	if got["d1"] != "lexical" || got["d2"] != "lexical" || got["d3"] != "lexical_expanded" {
		t.Fatalf("sources = %+v", got)
	}
	if out[0].DocID != "d2" {
		t.Fatalf("doc present in both lists must rank first: %+v", out)
	}
}
