package service

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/storage"
)

func TestMigrateCurationAndServiceCRUD(t *testing.T) {
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	// Seed legacy pins.yaml book_overrides and schema/wiki.toml pinned_pages.
	if err := os.WriteFile(filepath.Join(root, "curation", "pins.yaml"), []byte(`pinned_pages:
  - old_pin
book_overrides:
  b_testbook:
    title: "新标题"
    author: "新作者"
    genre: "哲学"
`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := library.LoadSchemaWiki(filepath.Join(root, "schema", "wiki.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.PinnedPages = []string{"wiki_pin", "old_pin"}
	if err := library.SaveSchemaWiki(root, cfg); err != nil {
		t.Fatal(err)
	}

	svc, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Legacy book_overrides moved into books.yaml, pins.yaml cleared of book_overrides.
	cls := svc.Lib.Books.Books["b_testbook"]
	if cls.Title != "新标题" || cls.Author != "新作者" || len(cls.Tags) != 1 || cls.Tags[0] != "哲学" {
		t.Fatalf("unexpected migrated books.yaml entry: %+v", cls)
	}
	if len(svc.Lib.Pins.BookMeta) != 0 {
		t.Fatalf("expected legacy book_overrides cleared, got %+v", svc.Lib.Pins.BookMeta)
	}
	if len(svc.Lib.Pins.PinnedPages) != 2 {
		t.Fatalf("expected 2 merged pinned pages in pins.yaml, got %+v", svc.Lib.Pins.PinnedPages)
	}
	if len(svc.Lib.WikiRules.PinnedPages) != 0 {
		t.Fatalf("expected schema/wiki.toml pinned_pages cleared, got %+v", svc.Lib.WikiRules.PinnedPages)
	}

	// Conflict detection: conflicting title in both books.yaml and pins.yaml errors explicitly.
	conflictRoot := t.TempDir()
	if _, err := library.Init(conflictRoot); err != nil {
		t.Fatal(err)
	}
	if err := library.SaveCurationBooks(conflictRoot, model.CurationBooks{
		Books: map[string]model.BookClassification{"b_1": {Title: "Title A"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conflictRoot, "curation", "pins.yaml"), []byte("book_overrides:\n  b_1:\n    title: \"Title B\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := library.MigrateCuration(conflictRoot); err == nil {
		t.Fatal("expected conflict error when books.yaml and pins.yaml disagree")
	}

	// Service CRUD: SaveShelves, SetPinnedPages, UpdateBookMetadata + ListBookStats + ListSectionFootnotes.
	ctx := context.Background()
	if err := svc.SaveShelves(ctx, []model.ShelfDefinition{{ID: "s1", Name: "Shelf 1", TagsAll: []string{"哲学"}}}); err != nil {
		t.Fatal(err)
	}
	if len(svc.Lib.Taxonomy.Shelves) != 1 || svc.Lib.Taxonomy.Shelves[0].Name != "Shelf 1" {
		t.Fatalf("unexpected shelves: %+v", svc.Lib.Taxonomy.Shelves)
	}
	if err := svc.SetPinnedPages(ctx, []string{"c_one", "c_two"}); err != nil {
		t.Fatal(err)
	}
	if len(svc.Lib.Pins.PinnedPages) != 2 {
		t.Fatalf("unexpected pinned pages: %+v", svc.Lib.Pins.PinnedPages)
	}

	mdPath := filepath.Join(t.TempDir(), "sample.md")
	if err := os.WriteFile(mdPath, []byte("# 第一章\n\n哲学正文包含脚注引用[^1]。\n\n[^1]: 这是第一章脚注。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := svc.AddBook(ctx, mdPath, AddOptions{Title: "原标题", Author: "原作者"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateBookMetadata(ctx, res.BookID, "修订书名", "修订作者", "work_platonic", true); err != nil {
		t.Fatal(err)
	}
	bk, err := svc.Meta.GetBook(ctx, res.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if bk.Title != "修订书名" || bk.Author != "修订作者" || bk.WorkID != "work_platonic" || !bk.IndexOnly {
		t.Fatalf("unexpected updated book metadata: %+v", bk)
	}

	// Bulk ListBookStats & ListSectionFootnotes.
	stats, err := svc.Meta.ListBookStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if stats[res.BookID].SectionCount == 0 {
		t.Fatalf("expected non-zero section count in stats: %+v", stats[res.BookID])
	}
	secs, err := svc.Meta.ListSections(ctx, res.BookID, bk.ActiveRevID)
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections: %v (%d)", err, len(secs))
	}
	fns, err := svc.Meta.ListSectionFootnotes(ctx, secs[0].SectionID)
	if err != nil {
		t.Fatal(err)
	}
	if len(fns) != 1 || !strings.Contains(fns[0].RawText, "第一章脚注") {
		t.Fatalf("expected 1 section footnote, got %+v", fns)
	}

	// IndexOnly book remains searchable via Bleve lexical search.
	hits, err := svc.Search(ctx, storage.SearchQuery{Query: "脚注引用", Mode: storage.SearchLexical})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("expected index_only book to remain searchable via Bleve")
	}

	// Weighted RRF check.
	rrf := storage.RRFMergeWeighted(
		[][]storage.SearchHit{
			{{DocID: "d1", BlockID: "b1", BookID: "bk1"}},
			{{DocID: "d2", BlockID: "b2", BookID: "bk2"}},
		},
		[]float64{1.0, 2.5},
		60, 2, 0,
	)
	if len(rrf) != 2 || rrf[0].BlockID != "b2" {
		t.Fatalf("expected higher-weighted second list first, got %+v", rrf)
	}

	// Suppress unused import warning if pipeline is used below.
	_ = pipeline.LintOptions{}
}
