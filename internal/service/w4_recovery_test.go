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
