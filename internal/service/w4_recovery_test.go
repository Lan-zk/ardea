package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/wiki"
)

type offlineProbe struct {
	buildMock
	embeds, resolves int
	fail             bool
}

func (p *offlineProbe) ChatText(context.Context, llm.ChatRequest) (*llm.ChatResponse, error) {
	panic("unexpected ChatText")
}
func (p *offlineProbe) ChatJSON(context.Context, llm.ChatRequest, any) (*llm.ChatResponse, error) {
	panic("unexpected ChatJSON")
}
func (p *offlineProbe) Embed(ctx context.Context, text []string) ([][]float32, error) {
	p.embeds++
	if p.fail {
		return nil, errors.New("offline")
	}
	return p.buildMock.Embed(ctx, text)
}
func (p *offlineProbe) ResolveEmbedIdentity(context.Context) (string, string, string, error) {
	p.resolves++
	if p.fail {
		return "", "", "", errors.New("unexpected network probe")
	}
	return "test", "test://fixture", "fixture", nil
}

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
	_, err := s.ReindexWithOptions(t.Context(), ReindexOptions{Reembed: true})
	phaseCheck(t, err)
	if p.embeds != 1 || s.Vector.Len() != 1 {
		t.Fatal(p, s.Vector.Len())
	}
	p.embeds, p.resolves, p.fail = 0, 0, true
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
	hits, err := s.Vector.Search([]float32{1, 0}, 1, nil)
	phaseCheck(t, err)
	if p.embeds != 0 || p.resolves != 0 || len(hits) != 1 || hits[0].BookID != b.BookID {
		t.Fatal(p, hits)
	}
	phaseCheck(t, s.Close())
	phaseCheck(t, os.WriteFile(filepath.Join(root, ".ardea", "generation.json"), []byte(`{"generation":"wrong"}`), 0600))
	repaired := phaseOpen(t, root, WithProvider(p))
	if repaired.Vector.Len() != 1 || p.embeds != 0 || p.resolves != 0 {
		t.Fatal("mixed generations")
	}
}

func TestW4NoSwapOnFault(t *testing.T) {
	s, p, b := w4Fixture(t)
	ctx := t.Context()
	root := embeddingsRoot(s.Lib)
	exp, err := readExpected(s.Lib)
	phaseCheck(t, err)
	var path string
	for key := range exp.Entries {
		path = filepath.Join(root, key, "vectors.bin")
	}
	read := func(path string) []byte { t.Helper(); raw, err := os.ReadFile(path); phaseCheck(t, err); return raw }
	original := read(path)
	expected := filepath.Join(root, "expected.json")
	generation := filepath.Join(s.Lib.Root, ".ardea", "generation.json")
	before, cache := read(expected), read(generation)
	live := s.Vector
	verify := func() {
		t.Helper()
		if !bytes.Equal(before, read(expected)) || !bytes.Equal(cache, read(generation)) || s.Vector != live || !live.Has(mustSectionID(t, s, b)) {
			t.Fatal("changed committed data on failure")
		}
	}
	phaseCheck(t, os.Remove(path))
	if _, err = s.Reindex(ctx); !errors.Is(err, ErrReplayMissingShards) {
		t.Fatal(err)
	}
	verify()
	for _, bits := range []uint32{math.Float32bits(0.5), math.Float32bits(float32(math.NaN())), 0} {
		bad := bytes.Clone(original)
		binary.LittleEndian.PutUint32(bad[len(bad)-8:], bits)
		phaseCheck(t, os.WriteFile(path, bad, 0600))
		if _, err = s.Reindex(ctx); !errors.Is(err, ErrReplayCorruptShard) {
			t.Fatal(err)
		}
		verify()
	}
	if p.embeds != 0 || p.resolves != 0 {
		t.Fatal(p)
	}
	phaseCheck(t, os.WriteFile(path, original, 0600))
	if _, err = s.ReindexWithOptions(ctx, ReindexOptions{Reembed: true}); err == nil || p.embeds != 1 {
		t.Fatal(p, err)
	}
	verify()
	phaseCheck(t, os.Remove(s.Lib.CardsPath(b.BookID)))
	if _, err = s.ReindexWithOptions(ctx, ReindexOptions{Reembed: true}); !errors.Is(err, ErrMissingEmbedInputs) || p.embeds != 1 {
		t.Fatal(p, err)
	}
	verify()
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
	_, err = s.ReindexWithOptions(t.Context(), ReindexOptions{Reembed: true})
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
	p.embeds, p.resolves, p.fail = 0, 0, true
	cli := phaseOpen(t, root, WithSkipAllIndexes(), WithProvider(p))
	_, err = cli.Reindex(t.Context())
	phaseCheck(t, err)
	if p.embeds != 0 || p.resolves != 0 {
		t.Fatalf("offline replay made model/network calls: embeds=%d resolves=%d", p.embeds, p.resolves)
	}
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

func mustSectionID(t *testing.T, s *Service, b *AddResult) string {
	t.Helper()
	doc, err := readDocument(s.Lib.DocIRPath(b.BookID, b.RevisionID))
	phaseCheck(t, err)
	return doc.Sections[0].SectionID
}

func TestW4PendingDeleteCorruptGraphAndInterruptedSwap(t *testing.T) {
	s, p, b := w4Fixture(t)
	survivor := w4Book(t, s, "Mercy")
	p.fail = false
	_, err := s.ReindexWithOptions(t.Context(), ReindexOptions{Reembed: true})
	phaseCheck(t, err)
	p.embeds, p.resolves, p.fail = 0, 0, true
	root := s.Lib.Root
	phaseCheck(t, s.Close())
	phaseCheck(t, writeJSONAtomic(tombstonePath(s.Lib, b.BookID), bookTombstone{BookID: b.BookID, TargetGen: 2}))
	graph := s.Lib.HNSWPath()
	if runtime.GOOS == "windows" {
		graph = filepath.Join(graph, "vectors.bin")
	}
	phaseCheck(t, os.WriteFile(graph, []byte("bad graph"), 0600))
	phaseCheck(t, os.Rename(filepath.Join(root, ".ardea"), filepath.Join(root, ".ardea.old")))
	phaseCheck(t, os.MkdirAll(filepath.Join(root, ".ardea.staging-interrupted"), 0700))
	phaseCheck(t, os.MkdirAll(filepath.Join(root, ".ardea", "bleve"), 0700))
	phaseCheck(t, os.WriteFile(filepath.Join(root, ".ardea", "meta.sqlite"), []byte("bad"), 0600))
	recovered := phaseOpen(t, root, WithProvider(p))
	books, err := recovered.Meta.ListBooks(t.Context())
	phaseCheck(t, err)
	if len(books) != 1 || books[0].BookID != survivor.BookID || recovered.Vector.Len() != 1 || p.embeds+p.resolves != 0 {
		t.Fatal(books, p)
	}
	for _, file := range []string{tombstonePath(s.Lib, b.BookID), filepath.Join(embeddingsRoot(s.Lib), b.BookID), filepath.Join(root, ".ardea.old"), filepath.Join(root, ".ardea.staging-interrupted")} {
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

func TestW4ConfigOnlyMismatch(t *testing.T) {
	s, p, _ := w4Fixture(t)
	cfg := filepath.Join(s.Lib.Root, "ardea.toml")
	raw, err := os.ReadFile(cfg)
	phaseCheck(t, err)
	phaseCheck(t, os.WriteFile(cfg, bytes.Replace(raw, []byte("text-embedding-3-small"), []byte("different-model"), 1), 0600))
	if _, err = s.Reindex(t.Context()); !errors.Is(err, ErrVectorSpaceMismatch) || p.embeds+p.resolves != 0 {
		t.Fatal(p, err)
	}
}

func TestW4ReembedMidFailureCleansOrphanShards(t *testing.T) {
	p := &offlineProbe{}
	s := phaseOpen(t, phaseRoot(t), WithProvider(p))
	b1 := w4Book(t, s, "Alpha")
	b2 := w4Book(t, s, "Beta")
	_, err := s.ReindexWithOptions(t.Context(), ReindexOptions{Reembed: true})
	phaseCheck(t, err)
	root := embeddingsRoot(s.Lib)
	expBefore, err := readExpected(s.Lib)
	phaseCheck(t, err)
	if len(expBefore.Entries) != 2 {
		t.Fatalf("expected 2 initial shards for %s and %s, got %+v", b1.BookID, b2.BookID, expBefore.Entries)
	}
	listShardDirs := func() map[string]bool {
		out := map[string]bool{}
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || !d.IsDir() {
				return nil
			}
			if _, statErr := os.Stat(filepath.Join(path, "vectors.bin")); statErr == nil {
				rel, _ := filepath.Rel(root, path)
				out[filepath.ToSlash(rel)] = true
			}
			return nil
		})
		return out
	}
	dirsBefore := listShardDirs()
	rawExpectedBefore, err := os.ReadFile(filepath.Join(root, "expected.json"))
	phaseCheck(t, err)
	// Fail on the second embed call (second book in sorted order).
	failOnce := &failOnNthEmbed{buildMock: p.buildMock, failAt: 2}
	s.Provider = failOnce
	if _, err := s.ReindexWithOptions(t.Context(), ReindexOptions{Reembed: true}); err == nil {
		t.Fatal("expected mid-reembed failure")
	}
	rawExpectedAfter, err := os.ReadFile(filepath.Join(root, "expected.json"))
	phaseCheck(t, err)
	if !bytes.Equal(rawExpectedBefore, rawExpectedAfter) {
		t.Fatal("expected.json changed on failed reembed")
	}
	dirsAfter := listShardDirs()
	if len(dirsAfter) != len(dirsBefore) {
		t.Fatalf("orphan shard directories left behind: before=%v after=%v", dirsBefore, dirsAfter)
	}
	for k := range dirsBefore {
		if !dirsAfter[k] {
			t.Fatalf("old shard missing after failed reembed: %s", k)
		}
	}
}

type failOnNthEmbed struct {
	buildMock
	calls  int
	failAt int
}

func (f *failOnNthEmbed) Embed(ctx context.Context, text []string) ([][]float32, error) {
	f.calls++
	if f.calls == f.failAt {
		return nil, errors.New("injected embed failure")
	}
	return f.buildMock.Embed(ctx, text)
}
