package service

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
)

type offlineProbe struct{}

func (offlineProbe) ChatText(context.Context, llm.ChatRequest) (*llm.ChatResponse, error) {
	panic("unexpected ChatText")
}
func (offlineProbe) ChatJSON(context.Context, llm.ChatRequest, any) (*llm.ChatResponse, error) {
	panic("unexpected ChatJSON")
}
func (offlineProbe) EstimateCost(string, int, int) float64 { return 0 }

func w4Book(t *testing.T, s *Service, title string) *AddResult {
	t.Helper()
	path := filepath.Join(t.TempDir(), title+".md")
	phaseCheck(t, os.WriteFile(path, []byte("# Chapter 1\n\n"+title+" is a gift.\n"), 0600))
	b, err := s.AddBook(t.Context(), path, AddOptions{})
	phaseCheck(t, err)
	doc, err := readDocument(s.Lib.DocIRPath(b.BookID, b.RevisionID))
	phaseCheck(t, err)
	card := model.SectionCard{CardID: "c_" + b.BookID, BookID: b.BookID, RevisionID: b.RevisionID, SectionID: doc.Sections[0].SectionID, Summary: title}
	phaseCheck(t, writeJSONAtomic(s.Lib.CardsPath(b.BookID), card))
	return b
}

func w4Fixture(t *testing.T) (*Service, *offlineProbe, *AddResult) {
	t.Helper()
	p := &offlineProbe{}
	s := phaseOpen(t, phaseRoot(t), WithProvider(p))
	b := w4Book(t, s, "Grace")
	_, err := s.Reindex(t.Context())
	phaseCheck(t, err)
	return s, p, b
}

func TestW4OfflineCacheLoss(t *testing.T) {
	s, p, b := w4Fixture(t)
	root := s.Lib.Root
	phaseCheck(t, s.Close())
	phaseCheck(t, os.RemoveAll(filepath.Join(root, ".ardea")))
	cli := phaseOpen(t, root, WithSkipAllIndexes(), WithProvider(p))
	_, err := cli.Reindex(t.Context())
	phaseCheck(t, err)
	s = phaseOpen(t, root, WithProvider(p))
	hits, err := s.Search(t.Context(), storage.SearchQuery{Query: "Grace", Limit: 5})
	phaseCheck(t, err)
	if len(hits) == 0 || hits[0].BookID != b.BookID {
		t.Fatal(hits)
	}
	phaseCheck(t, s.Close())
	phaseCheck(t, os.WriteFile(filepath.Join(root, ".ardea", "generation.json"), []byte(`{"revisions_hash":"wrong"}`), 0600))
	repaired := phaseOpen(t, root, WithProvider(p))
	repairedHits, err := repaired.Search(t.Context(), storage.SearchQuery{Query: "Grace", Limit: 5})
	phaseCheck(t, err)
	if len(repairedHits) == 0 || repairedHits[0].BookID != b.BookID {
		t.Fatal("failed to repair generation mismatch:", repairedHits)
	}
}

func TestW4NoSwapOnFault(t *testing.T) {
	s, _, b := w4Fixture(t)
	ctx := t.Context()
	generation := filepath.Join(s.Lib.Root, ".ardea", "generation.json")
	read := func(path string) []byte {
		t.Helper()
		raw, err := os.ReadFile(path)
		phaseCheck(t, err)
		return raw
	}
	cache := read(generation)
	liveMeta := s.Meta
	liveLex := s.Lexical

	// Corrupt map.json: Reindex must fail before swapping .ardea/ or closing live handles.
	mapPath := filepath.Join(s.Lib.Root, "build", "map.json")
	phaseCheck(t, os.WriteFile(mapPath, []byte("{corrupt"), 0600))
	if _, err := s.Reindex(ctx); err == nil {
		t.Fatal("expected Reindex error on corrupt map.json")
	}
	if !bytes.Equal(cache, read(generation)) || s.Meta != liveMeta || s.Lexical != liveLex {
		t.Fatal("changed committed data or swapped stores on failure")
	}
	_ = os.Remove(mapPath)

	// Corrupt cards file: staging fails before .ardea/ swap, preserving live handles and generation.json.
	origCard := read(s.Lib.CardsPath(b.BookID))
	phaseCheck(t, os.WriteFile(s.Lib.CardsPath(b.BookID), []byte("{corrupt card\n"), 0600))
	if _, err := s.Reindex(ctx); err == nil {
		t.Fatal("expected Reindex error on corrupt cards file")
	}
	if !bytes.Equal(cache, read(generation)) || s.Meta != liveMeta || s.Lexical != liveLex {
		t.Fatal("changed committed data on staging failure")
	}
	phaseCheck(t, os.WriteFile(s.Lib.CardsPath(b.BookID), origCard, 0600))
}

func TestW4OfflineReindexReplaysReadingGraph(t *testing.T) {
	p := &offlineProbe{}
	s := phaseOpen(t, phaseRoot(t), WithProvider(p))
	path := filepath.Join(t.TempDir(), "Grace.md")
	phaseCheck(t, os.WriteFile(path, []byte("# Chapter 1\n\nGrace is a gift. Hope is a gift.\n\nMercy is a gift.\n"), 0600))
	b, err := s.AddBook(t.Context(), path, AddOptions{})
	phaseCheck(t, err)
	doc, err := readDocument(s.Lib.DocIRPath(b.BookID, b.RevisionID))
	phaseCheck(t, err)
	sec := doc.Sections[0]
	card := model.SectionCard{CardID: "c_" + b.BookID, BookID: b.BookID, RevisionID: b.RevisionID, SectionID: sec.SectionID, Summary: "Grace"}
	phaseCheck(t, writeJSONAtomic(s.Lib.CardsPath(b.BookID), card))
	_, err = s.Reindex(t.Context())
	phaseCheck(t, err)

	a1, _, err := anchor.MintAnchorChecked(doc, sec.SectionID, "Grace is a gift.")
	phaseCheck(t, err)
	a2, _, err := anchor.MintAnchorChecked(doc, sec.SectionID, "Mercy is a gift.")
	phaseCheck(t, err)
	a3, _, err := anchor.MintAnchorChecked(doc, sec.SectionID, "Hope is a gift.")
	phaseCheck(t, err)
	const u1ID, u2ID, e1ID = "u_replay_1", "u_replay_2", "e_replay_1"
	unit1 := model.EvidenceUnit{
		ID: u1ID, BookID: b.BookID, RevisionID: b.RevisionID, SectionID: sec.SectionID,
		Kind: "claim", Scope: "grace", Statement: "Grace is a gift.",
		Qualifiers: []model.QualifierRef{
			{Text: "kept qualifier", UnitID: u2ID},
			{Text: "unknown qualifier", UnitID: "u_missing"},
		},
		Evidence:     []model.EvidenceBind{{AnchorID: a1.AnchorID, BlockID: a1.BlockID, Role: "primary", Required: true}},
		SupportLogic: "all", EpistemicStatus: "fact_grounded",
	}
	unit2 := model.EvidenceUnit{
		ID: u2ID, BookID: b.BookID, RevisionID: b.RevisionID, SectionID: sec.SectionID,
		Kind: "qualification", Scope: "mercy", Statement: "Mercy is a gift.",
		Evidence:     []model.EvidenceBind{{AnchorID: a2.AnchorID, BlockID: a2.BlockID, Role: "primary", Required: true}},
		SupportLogic: "all", EpistemicStatus: "fact_grounded",
	}
	edge := model.EvidenceEdge{
		ID: e1ID, BookID: b.BookID, RevisionID: b.RevisionID, FromID: u2ID, Relation: "qualifies", ToID: u1ID,
		Evidence: []model.EvidenceBind{{AnchorID: a1.AnchorID, BlockID: a1.BlockID, Role: "primary", Required: true}},
		Status:   "active",
	}
	dir := filepath.Join(s.Lib.Root, "build", "reading", b.BookID, b.RevisionID)
	phaseCheck(t, os.MkdirAll(filepath.Join(dir, "pass2a"), 0755))
	phaseCheck(t, os.MkdirAll(filepath.Join(dir, "pass2b"), 0755))
	phaseCheck(t, writeJSONAtomic(filepath.Join(dir, "pass2a", "s1.json"), readingReplayPass2A{
		BookID: b.BookID, RevisionID: b.RevisionID, SectionID: sec.SectionID,
		Units: []readingReplayUnit{{Unit: unit1, Quote: "Grace is a gift."}},
	}))
	phaseCheck(t, writeJSONAtomic(filepath.Join(dir, "pass2b", "s1.json"), readingReplayPass2B{
		BookID: b.BookID, RevisionID: b.RevisionID, SectionID: sec.SectionID,
		Units: []readingReplayUnit{{Unit: unit2, Quote: "Mercy is a gift."}},
		Edges: []model.EvidenceEdge{edge},
		EdgeEvidence: []readingReplayEdgeEvidence{{
			EdgeID: e1ID, Quote: "Hope is a gift.", BlockID: a3.BlockID,
		}},
	}))
	dupPair := edge
	dupPair.ID = "e_replay_dup_pair"
	phaseCheck(t, writeJSONAtomic(filepath.Join(dir, "pass3.json"), readingReplayPass3{
		BookID: b.BookID, RevisionID: b.RevisionID,
		Edges: []model.EvidenceEdge{edge, dupPair},
		EdgeEvidence: []readingReplayEdgeEvidence{{
			EdgeID: e1ID, Quote: "Hope is a gift.", BlockID: a3.BlockID,
		}},
	}))

	root := s.Lib.Root
	phaseCheck(t, s.Close())
	phaseCheck(t, os.RemoveAll(filepath.Join(root, ".ardea")))
	cli := phaseOpen(t, root, WithSkipAllIndexes(), WithProvider(p))
	_, err = cli.Reindex(t.Context())
	phaseCheck(t, err)
	replayed := phaseOpen(t, root, WithProvider(p))
	ctx := t.Context()
	units, err := replayed.Meta.ListUnitsByBook(ctx, b.BookID)
	phaseCheck(t, err)
	if len(units) != 2 {
		t.Fatalf("expected 2 replayed units, got %+v", units)
	}
	byID := map[string]model.EvidenceUnit{}
	for _, u := range units {
		byID[u.ID] = u
	}
	u1, ok := byID[u1ID]
	if !ok || len(u1.Qualifiers) != 2 || u1.Qualifiers[0].UnitID != u2ID || u1.Qualifiers[1].UnitID != "" {
		t.Fatalf("qualifier sanitization not replayed: %+v", u1)
	}
	if _, ok := byID[u2ID]; !ok {
		t.Fatalf("missing replayed 2B unit: %+v", units)
	}
	edges, err := replayed.Meta.ListEdgesByBook(ctx, b.BookID)
	phaseCheck(t, err)
	if len(edges) != 1 || edges[0].ID != e1ID || edges[0].FromID != u2ID || edges[0].Relation != "qualifies" || edges[0].ToID != u1ID {
		t.Fatalf("expected deduplicated replayed edge, got %+v", edges)
	}
	anchors, err := replayed.Meta.ListAnchorsByBook(ctx, b.BookID)
	phaseCheck(t, err)
	anchorIDs := map[string]bool{}
	for _, a := range anchors {
		anchorIDs[a.AnchorID] = true
	}
	for _, want := range []string{a1.AnchorID, a2.AnchorID, a3.AnchorID} {
		if !anchorIDs[want] {
			t.Fatalf("missing replayed anchor %s in %+v", want, anchors)
		}
	}
	phaseCheck(t, replayed.Close())
}

func TestW4PendingDeleteAndInterruptedSwap(t *testing.T) {
	s, p, b := w4Fixture(t)
	survivor := w4Book(t, s, "Mercy")
	_, err := s.Reindex(t.Context())
	phaseCheck(t, err)
	root := s.Lib.Root
	phaseCheck(t, s.Close())
	phaseCheck(t, writeJSONAtomic(tombstonePath(s.Lib, b.BookID), bookTombstone{BookID: b.BookID, TargetGen: 2}))
	phaseCheck(t, os.Rename(filepath.Join(root, ".ardea"), filepath.Join(root, ".ardea.old")))
	phaseCheck(t, os.MkdirAll(filepath.Join(root, ".ardea.staging-interrupted"), 0700))
	phaseCheck(t, os.MkdirAll(filepath.Join(root, ".ardea", "bleve"), 0700))
	phaseCheck(t, os.WriteFile(filepath.Join(root, ".ardea", "meta.sqlite"), []byte("bad"), 0600))
	recovered := phaseOpen(t, root, WithProvider(p))
	books, err := recovered.Meta.ListBooks(t.Context())
	phaseCheck(t, err)
	if len(books) != 1 || books[0].BookID != survivor.BookID {
		t.Fatal(books)
	}
	for _, file := range []string{tombstonePath(s.Lib, b.BookID), filepath.Join(root, ".ardea.old"), filepath.Join(root, ".ardea.staging-interrupted")} {
		if _, err = os.Stat(file); !os.IsNotExist(err) {
			t.Fatal(file, err)
		}
	}
	_, err = recovered.Reindex(t.Context())
	phaseCheck(t, err)
}

func TestW4RemovalProtectsAndRetries(t *testing.T) {
	s, _, b := w4Fixture(t)
	id := b.BookID
	ctx := t.Context()
	dir := filepath.Join(s.Lib.WikiDir(), "sources")
	archive := filepath.Join(s.Lib.WikiDir(), ".archive", "sources")
	phaseCheck(t, os.MkdirAll(dir, 0755))
	phaseCheck(t, os.MkdirAll(archive, 0755))
	bad := []byte("---\ntitle: [bad\n---\ntext")
	phaseCheck(t, os.WriteFile(filepath.Join(dir, id+".md"), bad, 0600))
	page, err := wiki.RenderPage(model.WikiFrontmatter{Slug: id + "_d1", PageType: "source"}, "## Summary\n\n[[test]]\n")
	phaseCheck(t, err)
	phaseCheck(t, os.WriteFile(filepath.Join(dir, id+"_draft.md"), []byte(page), 0600))
	phaseCheck(t, os.WriteFile(filepath.Join(archive, id+"_d1.md"), []byte(page), 0600))
	phaseCheck(t, s.Meta.ReplaceWikiLinks(ctx, id+"_d1", []model.Link{{TargetSlug: "test"}}, []model.Backlink{{AnchorID: "a", BookID: "other", BlockID: "b"}}))
	reading := filepath.Join(s.Lib.Root, "build", "reading", id)
	phaseCheck(t, os.MkdirAll(reading, 0755))
	res, err := s.RemoveBook(ctx, id)
	phaseCheck(t, err)
	if !res.WikiPagePreserved || res.WikiPageArchived {
		t.Fatal(res)
	}
	for _, name := range []string{id + ".md", id + "_draft.md"} {
		if _, err = os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	links, err := s.Meta.ListLinks(ctx)
	phaseCheck(t, err)
	refs, err := s.Meta.ListBacklinksForAnchor(ctx, "a")
	phaseCheck(t, err)
	if len(links)+len(refs) != 0 {
		t.Fatal(links, refs)
	}
	if _, err = os.Stat(reading); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
