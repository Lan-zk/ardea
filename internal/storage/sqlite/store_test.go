package sqlite

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/model"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func openTest(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	check(t, err)
	t.Cleanup(func() { check(t, s.Close()) })
	return s
}

func document() *model.CanonicalDocument {
	now := time.Date(2026, 12, 15, 1, 2, 3, 123, time.UTC)
	d := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b", Title: "书", Author: "人", Language: "zh", Genre: "history", Format: "md", SHA256: "hash", SourcePath: "书.md", ActiveRevID: "r", CreatedAt: now, UpdatedAt: now},
		Revision: model.Revision{RevisionID: "r", BookID: "b", ParserName: "md", ParserVer: "1", DocIRPath: "d.json", CharCount: 5, CreatedAt: now},
		Sections: []model.Section{
			{BookID: "b", RevisionID: "r", SectionID: "s1", Seq: 1, BlockIDs: []string{"a", "b"}},
			{BookID: "b", RevisionID: "r", SectionID: "s2", Seq: 2, HeadingPath: []string{"章", "节"}, Title: "节", PageStart: "iii", PageEnd: "v", RuneCount: 3, BlockIDs: []string{"c", "d", "e"}},
		},
	}
	for i, id := range []string{"a", "b", "c", "d", "e"} {
		section := "s1"
		if i >= 2 {
			section = "s2"
		}
		d.Blocks = append(d.Blocks, model.Block{BookID: "b", RevisionID: "r", SectionID: section, BlockID: id, Seq: i + 1, Kind: model.BlockParagraph, RawText: id, NormText: id})
	}
	d.Blocks[2].NormToRaw = []model.Span{{NormEnd: 1, RawEnd: 2}}
	for i, id := range []string{"n1", "n2", "n3"} {
		b := &d.Blocks[i+1]
		b.FootnoteRefs = []model.FootnoteRef{{Label: "注", FootnoteID: id}}
		d.Footnotes = append(d.Footnotes, model.Block{BookID: "b", RevisionID: "r", SectionID: b.SectionID, BlockID: id, Seq: i + 1, Kind: model.BlockFootnote, RefByBlockID: b.BlockID, RawText: "注" + id})
	}
	d.Blocks[3].FootnoteRefs = append(d.Blocks[3].FootnoteRefs, d.Blocks[1].FootnoteRefs...)
	return d
}

func TestOpenAndUpsertDocument(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "nested", "meta.db")
	s := openTest(t, path)
	for name, want := range map[string]string{"journal_mode": "wal", "busy_timeout": "5000", "foreign_keys": "1", "synchronous": "1"} {
		var got string
		check(t, s.db.QueryRow("PRAGMA "+name).Scan(&got))
		equal(t, got, want)
	}

	d := document()
	check(t, s.UpsertDocument(ctx, d))
	check(t, s.UpsertDocument(ctx, d))
	check(t, s.Close())
	s = openTest(t, path)
	books, err := s.ListBooks(ctx)
	check(t, err)
	equal(t, books, []model.Book{d.Book})
	book, err := s.FindBookBySHA256(ctx, "hash")
	check(t, err)
	equal(t, book, &d.Book)
	sections, err := s.ListSections(ctx, "b", "r")
	check(t, err)
	equal(t, sections, d.Sections)
	section, err := s.GetSection(ctx, "s2")
	check(t, err)
	equal(t, section, &d.Sections[1])
	blocks, err := s.ListSectionBlocks(ctx, "s2")
	check(t, err)
	equal(t, blocks, d.Blocks[2:])
	got, err := s.GetBlockByBookSeq(ctx, "b", 3)
	check(t, err)
	equal(t, got, &d.Blocks[2])

	// A late duplicate must roll back both the book update and deletion of previous text.
	bad := document()
	bad.Book.Title = "bad"
	bad.Blocks = append(bad.Blocks, bad.Blocks[0])
	if err := s.UpsertDocument(ctx, bad); err == nil {
		t.Fatal("accepted duplicate block")
	}
	book, err = s.GetBook(ctx, "b")
	check(t, err)
	equal(t, book, &d.Book)
	got, err = s.GetBlock(ctx, "c")
	check(t, err)
	equal(t, got, &d.Blocks[2])

	d.Revision.RevisionID = "r2"
	d.Blocks = d.Blocks[:1]
	d.Blocks[0].RawText = "new"
	d.Footnotes = nil
	d.Sections = d.Sections[:1]
	d.Sections[0].BlockIDs = []string{"a"}
	check(t, s.UpsertDocument(ctx, d))
	got, err = s.GetBlockByBookSeq(ctx, "b", 1)
	check(t, err)
	equal(t, got.RawText, "new")
	equal(t, got.RevisionID, "r2")
	sections, err = s.ListSections(ctx, "b", "")
	check(t, err)
	equal(t, len(sections), 1)
	equal(t, sections[0].RevisionID, "r2")
	sections, err = s.ListSections(ctx, "b", "r")
	check(t, err)
	equal(t, len(sections), 0)
	_, err = s.GetBlockByBookSeq(ctx, "b", 3)
	equal(t, err, sql.ErrNoRows)
	var count int
	check(t, s.db.QueryRow("SELECT count(*) FROM revisions WHERE book_id='b'").Scan(&count))
	equal(t, count, 2)
}

func TestAttributionWindowAndAnchors(t *testing.T) {
	ctx := t.Context()
	s := openTest(t, ":memory:")
	d := document()
	check(t, s.UpsertDocument(ctx, d))
	a := model.Anchor{AnchorID: "1", BookID: "b", RevisionID: "r", SectionID: "s2", BlockID: "c", SectionPath: []string{"章", "节"}, PageLabel: "iii", Exact: "c", Prefix: "b", Suffix: "d", NormOffsetHint: 1, Status: model.AnchorActive, CreatedAt: d.Book.CreatedAt}
	b := a
	b.AnchorID = "2"
	check(t, s.SaveAnchors(ctx, []model.Anchor{a, b}))
	check(t, s.UpdateAnchorStatus(ctx, "1", model.AnchorOrphaned))
	a.Status = model.AnchorOrphaned
	b.Exact = "updated"
	check(t, s.SaveAnchor(ctx, &b))
	anchors, err := s.ListAnchorsByBook(ctx, "b")
	check(t, err)
	equal(t, anchors, []model.Anchor{a, b})
	got, err := s.GetAnchor(ctx, "2")
	check(t, err)
	equal(t, got, &b)
	refs := []model.Backlink{{AnchorID: "2", BookID: "b", BlockID: "c", WikiSlug: "page", WikiTitle: "词条"}}
	check(t, s.ReplaceWikiLinks(ctx, "page", nil, refs))

	w, err := s.GetAttributionWindow(ctx, "c", 1)
	check(t, err)
	equal(t, w.Book, d.Book)
	equal(t, w.Target, d.Blocks[2])
	equal(t, w.Section, d.Sections[1])
	equal(t, w.Before, d.Blocks[1:2])
	equal(t, w.After, d.Blocks[3:4])
	equal(t, w.Footnotes, d.Footnotes)
	equal(t, w.Anchor, &b)
	equal(t, w.Backlinks, refs)
	w, err = s.GetAttributionWindow(ctx, "c", 10)
	check(t, err)
	equal(t, w.Before, d.Blocks[:2])
	equal(t, w.After, d.Blocks[3:])
	check(t, s.UpdateAnchorStatus(ctx, "2", model.AnchorOrphaned))
	w, err = s.GetAttributionWindow(ctx, "c", 0)
	check(t, err)
	equal(t, w.Anchor, (*model.Anchor)(nil))
	equal(t, len(w.Before)+len(w.After), 0)
	equal(t, w.Footnotes, d.Footnotes[1:2])
	_, err = s.GetAttributionWindow(ctx, "missing", 1)
	equal(t, err, sql.ErrNoRows)
}

func TestReplaceConcepts(t *testing.T) {
	ctx := t.Context()
	s := openTest(t, ":memory:")
	c := model.Concept{ConceptID: "id", Canonical: "猫", Kind: "entity", Aliases: []string{"cat", "猫咪"}, Description: "animal", TopicID: "t", UpdatedAt: time.Now().UTC()}
	check(t, s.ReplaceConcepts(ctx, []model.Concept{c}))
	other := model.Concept{ConceptID: "other"}
	if err := s.ReplaceConcepts(ctx, []model.Concept{other, other}); err == nil {
		t.Fatal("accepted duplicate concept")
	}
	got, err := s.ListConcepts(ctx)
	check(t, err)
	equal(t, got, []model.Concept{c})
	check(t, s.ReplaceConcepts(ctx, nil))
	got, err = s.ListConcepts(ctx)
	check(t, err)
	equal(t, len(got), 0)
}

func TestReplaceWikiLinks(t *testing.T) {
	ctx := t.Context()
	s := openTest(t, ":memory:")
	link := model.Link{SourceSlug: "one", TargetSlug: "two", Kind: "wikilink", Weight: 0.25}
	ref := model.Backlink{AnchorID: "a", BlockID: "b", BookID: "book", WikiSlug: "one", WikiTitle: "One"}
	check(t, s.ReplaceWikiLinks(ctx, "one", []model.Link{link}, []model.Backlink{ref}))
	check(t, s.ReplaceWikiLinks(ctx, "two", []model.Link{{TargetSlug: "one"}}, []model.Backlink{{AnchorID: "a", BlockID: "b"}}))
	if err := s.ReplaceWikiLinks(ctx, "one", nil, []model.Backlink{ref, ref}); err == nil {
		t.Fatal("accepted duplicate backlink")
	}
	check(t, s.ReplaceWikiLinks(ctx, "two", nil, nil))
	links, err := s.ListLinks(ctx)
	check(t, err)
	equal(t, links, []model.Link{link})
	refs, err := s.ListBacklinksForAnchor(ctx, "a")
	check(t, err)
	equal(t, refs, []model.Backlink{ref})
	refs, err = s.ListBacklinksForBlock(ctx, "b")
	check(t, err)
	equal(t, refs, []model.Backlink{ref})
}

func TestJobCheckpoints(t *testing.T) {
	ctx := t.Context()
	s := openTest(t, ":memory:")
	now := time.Now().UTC()
	job := model.Job{JobID: "j", Kind: "build", Mode: "full", Status: model.JobRunning, BudgetUSD: 5, TotalItems: 2, CreatedAt: now, UpdatedAt: now}
	check(t, s.UpsertJob(ctx, &job))
	check(t, s.UpsertJob(ctx, &model.Job{JobID: "other", CreatedAt: now, UpdatedAt: now}))
	for _, item := range []model.JobItem{
		{JobID: "j", ItemKey: "1", Status: model.JobFailed, ErrorMsg: "retry"},
		{JobID: "j", ItemKey: "1", Status: model.JobCompleted},
		{JobID: "j", ItemKey: "2", Status: model.JobFailed},
		{JobID: "other", ItemKey: "3", Status: model.JobCompleted},
	} {
		check(t, s.MarkJobItem(ctx, item))
	}

	job.DoneItems = 1
	job.SpentUSD = 1.5
	job.Status = model.JobFailed
	job.ErrorMsg = "interrupted"
	job.UpdatedAt = now.Add(time.Minute)
	check(t, s.UpsertJob(ctx, &job))
	got, err := s.GetJob(ctx, "j")
	check(t, err)
	equal(t, got, &job)
	jobs, err := s.ListJobs(ctx, 1)
	check(t, err)
	equal(t, jobs, []model.Job{job})
	done, err := s.ListDoneJobItems(ctx, "j")
	check(t, err)
	equal(t, done, map[string]bool{"1": true})
}

func TestDocumentConflictsPreserveExistingBook(t *testing.T) {
	ctx := t.Context()
	s := openTest(t, ":memory:")
	d := document()
	check(t, s.UpsertDocument(ctx, d))

	other := document()
	other.Book.BookID = "other"
	other.Revision.RevisionID = "other-rev"
	other.Sections = nil
	other.Blocks = nil
	other.Footnotes = nil
	if err := s.UpsertDocument(ctx, other); err == nil {
		t.Fatal("accepted duplicate SHA256")
	}

	other.Book.SHA256 = "other-hash"
	other.Revision.RevisionID = "r"
	if err := s.UpsertDocument(ctx, other); err == nil {
		t.Fatal("reassigned another book's revision")
	}

	other.Revision.RevisionID = "other-rev"
	other.Sections = []model.Section{{SectionID: "s1"}}
	if err := s.UpsertDocument(ctx, other); err == nil {
		t.Fatal("reassigned another book's section")
	}

	other.Sections[0].SectionID = "other-section"
	other.Blocks = []model.Block{{BlockID: "a", SectionID: "other-section", Seq: 1, Kind: model.BlockParagraph}}
	if err := s.UpsertDocument(ctx, other); err == nil {
		t.Fatal("reassigned another book's block")
	}
	books, err := s.ListBooks(ctx)
	check(t, err)
	equal(t, books, []model.Book{d.Book})

	other.Blocks[0].BlockID = "other-block"
	check(t, s.UpsertDocument(ctx, other))
	w, err := s.GetAttributionWindow(ctx, "c", 10)
	check(t, err)
	equal(t, w.Before, d.Blocks[:2])
	equal(t, w.After, d.Blocks[3:])
}

func TestFootnoteAttributionWindowAndAnchorStatusConstraint(t *testing.T) {
	ctx := t.Context()
	s := openTest(t, filepath.Join(t.TempDir(), "fn.sqlite"))
	defer s.Close()

	doc := document()
	doc.Blocks[2].FootnoteRefs = []model.FootnoteRef{{Label: "1", FootnoteID: "fn1"}}
	doc.Footnotes = []model.Block{
		{
			BlockID:      "fn1",
			BookID:       doc.Book.BookID,
			RevisionID:   doc.Revision.RevisionID,
			SectionID:    "s2",
			Seq:          1, // footnote seq=1, but referred by block "c" (seq=3)
			Kind:         model.BlockFootnote,
			RawText:      "Footnote evidence text",
			RefByBlockID: "c",
		},
	}
	check(t, s.UpsertDocument(ctx, doc))

	w, err := s.GetAttributionWindow(ctx, "fn1", 1)
	check(t, err)
	if w.Target.BlockID != "fn1" {
		t.Fatalf("expected target fn1, got %s", w.Target.BlockID)
	}
	if len(w.Before) == 0 || w.Before[len(w.Before)-1].BlockID != "c" {
		t.Fatalf("expected referring body block 'c' in w.Before, got %+v", w.Before)
	}

	err = s.SaveAnchors(ctx, []model.Anchor{{
		AnchorID: "a_bad",
		BookID:   doc.Book.BookID,
		Status:   model.AnchorStatus("bogus"),
	}})
	if err == nil {
		t.Fatal("expected SaveAnchors to reject invalid status")
	}
	if err := s.UpdateAnchorStatus(ctx, "a_bad", model.AnchorStatus("bogus")); err == nil {
		t.Fatal("expected UpdateAnchorStatus to reject invalid status")
	}

	// Legacy anchors table without CHECK constraint still enforces valid status via triggers after Open.
	legacyPath := filepath.Join(t.TempDir(), "legacy.sqlite")
	rawDB, err := openSQLiteDB(legacyPath)
	check(t, err)
	_, err = rawDB.Exec(`CREATE TABLE anchors (
		anchor_id TEXT PRIMARY KEY, book_id TEXT, revision_id TEXT, section_id TEXT, block_id TEXT,
		section_path_json TEXT, page_label TEXT, exact TEXT, prefix TEXT, suffix TEXT,
		norm_offset_hint INTEGER, status TEXT, created_at DATETIME
	);`)
	check(t, err)
	check(t, rawDB.Close())

	legacyStore, err := Open(legacyPath)
	check(t, err)
	defer legacyStore.Close()
	if _, err := legacyStore.db.Exec(`INSERT INTO anchors (anchor_id, book_id, status) VALUES ('a_leg', 'b1', 'bogus')`); err == nil {
		t.Fatal("expected trigger on legacy anchors table to reject bogus status")
	}
}
