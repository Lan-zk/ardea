package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
)

func TestS2IndexOnlyWorkIDQuerySlugAndLint(t *testing.T) {
	ctx := context.Background()

	// 1. sampleWithWorkIDs balances coarse budget across distinct work_id values.
	cards := []model.SectionCard{
		{CardID: "c1", BookID: "b1_tr1", Claims: []model.Claim{{AuthorStance: model.StanceEndorse}}},
		{CardID: "c2", BookID: "b1_tr2", Claims: []model.Claim{{AuthorStance: model.StanceEndorse}}},
		{CardID: "c3", BookID: "b2_other", Claims: []model.Claim{{AuthorStance: model.StanceRefute}}},
	}
	workMap := map[string]string{
		"b1_tr1":   "work_plato",
		"b1_tr2":   "work_plato",
		"b2_other": "work_aristotle",
	}
	picked := sampleWithWorkIDs(cards, 2, workMap)
	if len(picked) != 2 {
		t.Fatalf("expected 2 sampled cards, got %d", len(picked))
	}
	if picked[0].BookID == "b1_tr1" && picked[1].BookID == "b1_tr2" {
		t.Fatalf("expected distinct work_id sampling to pick b2_other before second translation: %+v", picked)
	}

	// 2. queryScopeKey produces distinct keys for different scopes.
	k1 := queryScopeKey(model.Scope{TagsAll: []string{"哲学"}}, []string{"b1"})
	k2 := queryScopeKey(model.Scope{TagsAll: []string{"历史"}}, []string{"b2"})
	if k1 == "" || k2 == "" || k1 == k2 {
		t.Fatalf("expected distinct non-empty scope keys, got %q vs %q", k1, k2)
	}
	if shortID("q", "自由|"+k1) == shortID("q", "自由|"+k2) {
		t.Fatal("expected distinct query slugs across scopes")
	}

	// 3. Lint excludes index.md from orphan_concept and checks Primary Evidence uncited claims.
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	lib, err := library.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lib.WikiDir(), "index.md"), []byte("# 索引\n\n[[c_other|其他]] 自由\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(lib.WikiDir(), "concepts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lib.WikiDir(), "concepts", "c_other.md"), []byte("---\ntitle: \"Other\"\nslug: \"c_other\"\npage_type: \"concept\"\n---\n\n## Primary Evidence\n\nThis is a substantive uncited factual claim sentence over twenty five runes.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(lib, nil, nil, nil, nil, nil)
	rep, err := eng.Lint(ctx, LintOptions{})
	if err != nil {
		t.Fatal(err)
	}
	foundUncited := false
	for _, iss := range rep.Issues {
		if iss.Kind == "uncited_claim" {
			foundUncited = true
		}
	}
	if !foundUncited {
		t.Fatalf("expected uncited_claim under Primary Evidence heading, got %+v", rep.Issues)
	}
	if conceptReferenced(model.Concept{ConceptID: "c_free", Canonical: "自由"}, []model.WikiPage{
		{Slug: "index", RelPath: "index.md", Body: "自由"},
		{Slug: "c_free", RelPath: "concepts/c_free.md", Body: "自由"},
	}) {
		t.Fatal("index.md and self-page should not count as referencing concept")
	}
	_ = strings.TrimSpace("")
}
