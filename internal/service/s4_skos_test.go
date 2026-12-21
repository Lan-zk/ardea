package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

func TestS4SKOSRelationsPersistenceAndSearch(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")
	svc, err := Open(root, WithProvider(&llm.CompositeProvider{UseLocal: true, Local: llm.NewLocalEmbedder(512)}))
	if err != nil {
		t.Fatal(err)
	}

	p1 := filepath.Join(t.TempDir(), "s4_1.md")
	p2 := filepath.Join(t.TempDir(), "s4_2.md")
	p3 := filepath.Join(t.TempDir(), "s4_3.md")
	_ = os.WriteFile(p1, []byte("# 第一节\n\n前定论探讨神圣秩序。\n"), 0o644)
	_ = os.WriteFile(p2, []byte("# 第一节\n\n二跳词不应被一级扩展召回。\n"), 0o644)
	_ = os.WriteFile(p3, []byte("# 第一节\n\n未确认词不应被扩展召回。\n"), 0o644)
	r1, err := svc.AddBook(ctx, p1, AddOptions{Title: "书一"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddBook(ctx, p2, AddOptions{Title: "书二"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddBook(ctx, p3, AddOptions{Title: "书三"}); err != nil {
		t.Fatal(err)
	}

	// SaveShelves + SaveConceptRelations preserve each other.
	if err := svc.SaveShelves(ctx, []model.ShelfDefinition{{ID: "s1", Name: "神学", TagsAll: []string{"神学"}}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SaveConceptRelations(ctx, []model.ConceptRelation{
		{Subject: "恩典", Broader: []string{"救赎论"}, Narrower: []string{"前定论"}, Related: []string{"自由"}, Source: model.TagSourceHuman},
		{Subject: "前定论", Narrower: []string{"二跳词"}, Source: model.TagSourceHuman},
		{Subject: "恩典", Narrower: []string{"未确认词"}, Source: model.TagSourceAISuggested},
	}); err != nil {
		t.Fatal(err)
	}
	// Calling SaveShelves again must preserve Relations.
	if err := svc.SaveShelves(ctx, []model.ShelfDefinition{{ID: "s1", Name: "神学", TagsAll: []string{"神学"}}}); err != nil {
		t.Fatal(err)
	}
	_ = svc.Close()

	reopened, err := Open(root, WithProvider(&llm.CompositeProvider{UseLocal: true, Local: llm.NewLocalEmbedder(512)}))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	if len(reopened.Lib.Taxonomy.Shelves) != 1 || len(reopened.Lib.Taxonomy.Relations) != 3 {
		t.Fatalf("expected 1 shelf and 3 relations preserved, got %+v", reopened.Lib.Taxonomy)
	}

	hits, err := reopened.Search(ctx, storage.SearchQuery{Query: "恩典", Mode: storage.SearchLexical, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatalf("expected hits for r1, got 0")
	}
	for _, h := range hits {
		if h.BookID != r1.BookID {
			t.Fatalf("expected lexical Search(恩典) to expand 1-hop human 前定论 (r1=%s) only, got %+v", r1.BookID, hits)
		}
	}
}
