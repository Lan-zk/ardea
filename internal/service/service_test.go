package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
)

func TestZeroLLMAddSearchReadReindex(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	ctx := context.Background()
	libDir := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(libDir); err != nil {
		t.Fatalf("Init: %v", err)
	}

	book1 := filepath.Join(t.TempDir(), "grace.md")
	book2 := filepath.Join(t.TempDir(), "sovereignty.md")
	if err := os.WriteFile(book1, []byte("# 第一章 恩典与自由\n\n奥古斯丁指出，人的意志若无恩典的更新，便不能真正转向善。[^1]\n\n[^1]: 《论恩典与自由意志》，第十二节。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(book2, []byte("# 第一章 神的主权\n\n巴刻论述了传福音的责任与神的主权并非彼此矛盾，而是并行不悖。\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := service.Open(libDir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer svc.Close()

	// Keyless Search succeeds even when Provider is explicitly cleared to nil.
	svc.Provider = nil

	r1, err := svc.AddBook(ctx, book1, service.AddOptions{})
	if err != nil {
		t.Fatalf("AddBook 1: %v", err)
	}
	if r1.Sections == 0 || r1.Footnotes != 1 {
		t.Fatalf("unexpected r1: %+v", r1)
	}

	// Idempotent re-add
	r1Dup, err := svc.AddBook(ctx, book1, service.AddOptions{})
	if err != nil || !r1Dup.Skipped {
		t.Fatalf("expected skipped duplicate add, got %+v, err=%v", r1Dup, err)
	}

	r2, err := svc.AddBook(ctx, book2, service.AddOptions{})
	if err != nil {
		t.Fatalf("AddBook 2: %v", err)
	}
	if r2.BookID == r1.BookID {
		t.Fatalf("expected distinct book IDs")
	}

	// 2-char Chinese word lexical search with nil Provider (zero LLM calls)
	hits, err := svc.Search(ctx, storage.SearchQuery{Query: "恩典"})
	if err != nil {
		t.Fatalf("Search 恩典: %v", err)
	}
	if len(hits) == 0 {
		t.Fatalf("expected hits for 恩典")
	}

	// Limit and MaxPerBook enforcement on keyless Search
	capped, err := svc.Search(ctx, storage.SearchQuery{Query: "恩典", MaxPerBook: 1, Limit: 1})
	if err != nil || len(capped) != 1 {
		t.Fatalf("expected 1 capped hit for 恩典, got %d, err=%v", len(capped), err)
	}

	// Expand: true with nil Provider fails open to lexical search
	expKeyless, err := svc.Search(ctx, storage.SearchQuery{Query: "恩典", Expand: true})
	if err != nil || len(expKeyless) == 0 {
		t.Fatalf("expected keyless Expand:true to fail open to lexical hits, got %d, err=%v", len(expKeyless), err)
	}

	// Read with AttributionWindow + Footnote
	win, err := svc.Read(ctx, r1.BookID+":2", 1)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !strings.Contains(win.Target.RawText, "奥古斯丁") {
		t.Fatalf("unexpected target text: %q", win.Target.RawText)
	}
	if len(win.Footnotes) != 1 || !strings.Contains(win.Footnotes[0].RawText, "论恩典与自由意志") {
		t.Fatalf("expected footnote in attribution window, got %+v", win.Footnotes)
	}

	// Offline Reindex from scratch with nil Provider
	reRes, err := svc.Reindex(ctx)
	if err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	if reRes.BooksIndexed != 2 {
		t.Fatalf("expected 2 books reindexed, got %d", reRes.BooksIndexed)
	}

	hitsAfter, err := svc.Search(ctx, storage.SearchQuery{Query: "主权"})
	if err != nil || len(hitsAfter) == 0 {
		t.Fatalf("expected hits for 主权 after reindex, got %d, err=%v", len(hitsAfter), err)
	}
}

type expandMockProvider struct {
	calls atomic.Int32
	terms []string
	err   error
}

func (p *expandMockProvider) ChatText(context.Context, llm.ChatRequest) (*llm.ChatResponse, error) {
	p.calls.Add(1)
	return nil, errors.New("unexpected ChatText")
}

func (p *expandMockProvider) ChatJSON(_ context.Context, _ llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	p.calls.Add(1)
	if p.err != nil {
		return nil, p.err
	}
	raw, err := json.Marshal(map[string]any{"terms": p.terms})
	if err != nil {
		return nil, err
	}
	return &llm.ChatResponse{Content: string(raw)}, json.Unmarshal(raw, target)
}

func (p *expandMockProvider) EstimateCost(string, int, int) float64 { return 0 }

func TestSearchExpandBoundedWeightRRFAndFailOpen(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	ctx := context.Background()
	libDir := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}

	mock := &expandMockProvider{
		terms: []string{"caritas", "agape", "白白的恩赐"},
	}
	svc, err := service.Open(libDir, service.WithProvider(mock))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	bOrig := filepath.Join(t.TempDir(), "orig.md")
	bExp := filepath.Join(t.TempDir(), "exp.md")
	if err := os.WriteFile(bOrig, []byte("# 第一章\n\n此处专门讨论救赎恩典的教义。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bExp, []byte("# 第二章\n\n奥古斯丁以拉丁语 caritas 阐释神圣之爱与 agape 的关联。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rOrig, err := svc.AddBook(ctx, bOrig, service.AddOptions{Title: "OrigBook"})
	if err != nil {
		t.Fatal(err)
	}
	rExp, err := svc.AddBook(ctx, bExp, service.AddOptions{Title: "ExpBook"})
	if err != nil {
		t.Fatal(err)
	}

	// Default Search (!Expand) must make zero LLM calls and only hit rOrig.
	plainHits, err := svc.Search(ctx, storage.SearchQuery{Query: "救赎恩典"})
	if err != nil {
		t.Fatal(err)
	}
	if mock.calls.Load() != 0 {
		t.Fatalf("expected 0 LLM calls when Expand=false, got %d", mock.calls.Load())
	}
	if len(plainHits) == 0 || plainHits[0].BookID != rOrig.BookID {
		t.Fatalf("expected plain lexical hit from rOrig, got %+v", plainHits)
	}

	// Expand: true calls Fast LLM once, fuses via bounded RRF (1.0 vs 0.45) so rank-1 original
	// outranks rank-1 expanded-only hit, and tags expanded-only hits with Source="lexical_expanded".
	expHits, err := svc.Search(ctx, storage.SearchQuery{Query: "救赎恩典", Expand: true, Limit: 10, MaxPerBook: 5})
	if err != nil {
		t.Fatal(err)
	}
	if mock.calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call when Expand=true, got %d", mock.calls.Load())
	}
	if len(expHits) < 2 {
		t.Fatalf("expected both original and expanded hits, got %+v", expHits)
	}
	if expHits[0].BookID != rOrig.BookID || expHits[0].Source != "lexical" {
		t.Fatalf("expected bounded RRF (1.0 > 0.45) to rank original lexical hit first, got %+v", expHits[0])
	}
	foundExpanded := false
	for _, h := range expHits {
		if h.BookID == rExp.BookID && h.Source == "lexical_expanded" {
			foundExpanded = true
			if h.Score >= expHits[0].Score {
				t.Fatalf("expected expanded hit score (%f) < original hit score (%f)", h.Score, expHits[0].Score)
			}
		}
	}
	if !foundExpanded {
		t.Fatalf("expected expanded hit from %s tagged lexical_expanded, got %+v", rExp.BookID, expHits)
	}

	// Fail-open when LLM errors: still returns original lexical hits without error.
	mock.err = errors.New("upstream llm failure")
	fallbackHits, err := svc.Search(ctx, storage.SearchQuery{Query: "救赎恩典", Expand: true})
	if err != nil {
		t.Fatalf("expected fail-open on LLM error, got %v", err)
	}
	if len(fallbackHits) == 0 || fallbackHits[0].BookID != rOrig.BookID {
		t.Fatalf("expected original hits on fail-open, got %+v", fallbackHits)
	}
}

func TestRemoveBookAndReindexArchive(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "sample.md")
	if err := os.WriteFile(src, []byte("# Title\n\nAlpha sentence for anchor and removal test.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	ctx := t.Context()
	res, err := svc.AddBook(ctx, src, service.AddOptions{Title: "Sample"})
	if err != nil {
		t.Fatal(err)
	}

	// Write a machine-only source wiki page and an archived page; .archive must be skipped by Reindex.
	srcWikiDir := filepath.Join(svc.Lib.WikiDir(), "sources")
	archDir := filepath.Join(svc.Lib.WikiDir(), ".archive", "sources")
	if err := os.MkdirAll(srcWikiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rawPage, err := wiki.RenderPage(model.WikiFrontmatter{Title: "Sample", Slug: res.BookID, PageType: "source"}, "## 概述\n\n[[missing-link]]\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcWikiDir, res.BookID+".md"), []byte(rawPage), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(archDir, "old.md"), []byte("---\ntitle: Old\nslug: old_archived\npage_type: source\n---\n\n[[ghost]]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	links, err := svc.Meta.ListLinks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, lk := range links {
		if lk.SourceSlug == "old_archived" {
			t.Fatalf("expected .archive page to be skipped by Reindex, got %+v", lk)
		}
	}

	rmRes, err := svc.RemoveBook(ctx, res.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if !rmRes.WikiPageArchived || rmRes.WikiPagePreserved {
		t.Fatalf("expected machine source wiki page to be archived, got %+v", rmRes)
	}
	if _, err := svc.Meta.GetBook(ctx, res.BookID); err == nil {
		t.Fatal("expected book to be deleted from SQLite")
	}
}

func TestLibraryLockTombstonesReimportAndEmptyAnchorReindex(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	ctx := t.Context()
	libDir := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}

	// 1. Concurrent library.AcquireLock serializes goroutines and never leaks lock.
	var active atomic.Int32
	var maxActive atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			unlock, err := library.AcquireLock(ctx, libDir)
			if err != nil {
				t.Errorf("AcquireLock: %v", err)
				return
			}
			cur := active.Add(1)
			for {
				prev := maxActive.Load()
				if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
					break
				}
			}
			active.Add(-1)
			unlock()
		}()
	}
	wg.Wait()
	if maxActive.Load() != 1 {
		t.Fatalf("expected max 1 concurrent holder, got %d", maxActive.Load())
	}

	// 2. Interrupted RemoveBook tombstone -> re-import same file -> Reindex preserves new import.
	svc, err := service.Open(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	src := filepath.Join(t.TempDir(), "book.md")
	if err := os.WriteFile(src, []byte("# Title\n\nVerbatim evidence text.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	added, err := svc.AddBook(ctx, src, service.AddOptions{Title: "Book"})
	if err != nil {
		t.Fatal(err)
	}
	tbDir := filepath.Join(libDir, "build", "tombstones")
	if err := os.MkdirAll(tbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tbDir, added.BookID+".json"), []byte(`{"book_id":"`+added.BookID+`","title":"Book"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddBook(ctx, src, service.AddOptions{Title: "Book", Reparse: true}); err != nil {
		t.Fatalf("re-import after interrupted tombstone failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tbDir, added.BookID+".json")); !os.IsNotExist(err) {
		t.Fatalf("expected stale tombstone to be cleared on re-import")
	}
	reidx, err := svc.Reindex(ctx)
	if err != nil || reidx.BooksIndexed != 1 {
		t.Fatalf("expected Reindex to keep re-imported book, got %+v err=%v", reidx, err)
	}

	// 3. Empty-status anchor with bad quote is downgraded to orphaned on Reindex.
	secs, err := svc.Meta.ListSections(ctx, added.BookID, "")
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections: %v", err)
	}
	blks, err := svc.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
	if err != nil || len(blks) == 0 {
		t.Fatalf("ListSectionBlocks: %v", err)
	}
	anchorsPath := filepath.Join(libDir, "build", "anchors", added.BookID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(anchorsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	emptyStatusAnchor := model.Anchor{
		AnchorID:   "a_1111222233334444",
		BookID:     added.BookID,
		RevisionID: "",
		SectionID:  secs[0].SectionID,
		BlockID:    blks[0].BlockID,
		Exact:      "nonexistent verbatim quote",
		Status:     "",
	}
	b, _ := json.Marshal(emptyStatusAnchor)
	if err := os.WriteFile(anchorsPath, append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	gotAnchor, err := svc.Meta.GetAnchor(ctx, emptyStatusAnchor.AnchorID)
	if err != nil {
		t.Fatal(err)
	}
	if gotAnchor.Status != model.AnchorOrphaned {
		t.Fatalf("expected empty-status anchor with bad quote to become orphaned, got %q", gotAnchor.Status)
	}

	// 4. SyncWikiPage and Reindex both index ONLY AnchorActive backlinks (skipping needs_review and orphaned).
	nrAnchor := model.Anchor{
		AnchorID: "a_2222333344445555", BookID: added.BookID, SectionID: secs[0].SectionID,
		BlockID: blks[0].BlockID, Exact: blks[0].RawText, Status: model.AnchorNeedsReview,
	}
	actAnchor := model.Anchor{
		AnchorID: "a_3333444455556666", BookID: added.BookID, SectionID: secs[0].SectionID,
		BlockID: blks[0].BlockID, Exact: blks[0].RawText, Status: model.AnchorActive,
	}
	var anchorsBuf []byte
	for _, a := range []model.Anchor{emptyStatusAnchor, nrAnchor, actAnchor} {
		line, _ := json.Marshal(a)
		anchorsBuf = append(anchorsBuf, append(line, '\n')...)
	}
	if err := os.WriteFile(anchorsPath, anchorsBuf, 0o644); err != nil {
		t.Fatal(err)
	}
	wikiTestPath := filepath.Join(libDir, "wiki", "concepts", "c_backlink_test.md")
	if err := os.MkdirAll(filepath.Dir(wikiTestPath), 0o755); err != nil {
		t.Fatal(err)
	}
	wikiRaw := "---\ntitle: BLTest\nslug: c_backlink_test\npage_type: concept\n---\n\nActive [^a_3333444455556666] NR [^a_2222333344445555] Orphan [^a_1111222233334444].\n"
	if err := os.WriteFile(wikiTestPath, []byte(wikiRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	if bls, err := svc.Meta.ListBacklinksForAnchor(ctx, nrAnchor.AnchorID); err != nil || len(bls) != 0 {
		t.Fatalf("expected 0 backlinks for needs_review anchor, got %+v err=%v", bls, err)
	}
	if bls, err := svc.Meta.ListBacklinksForAnchor(ctx, emptyStatusAnchor.AnchorID); err != nil || len(bls) != 0 {
		t.Fatalf("expected 0 backlinks for orphaned anchor, got %+v err=%v", bls, err)
	}
	if bls, err := svc.Meta.ListBacklinksForAnchor(ctx, actAnchor.AnchorID); err != nil || len(bls) != 1 {
		t.Fatalf("expected 1 backlink for active anchor, got %+v err=%v", bls, err)
	}

	// 5. Corrupted tombstone JSON fails Reindex instead of being silently ignored.
	corruptTB := filepath.Join(tbDir, "corrupt.json")
	if err := os.WriteFile(corruptTB, []byte(`{bad json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reindex(ctx); err == nil {
		t.Fatal("expected Reindex to fail on corrupted tombstone")
	}
	_ = os.Remove(corruptTB)

	// 6. RemoveBook prunes legacy map.json (without CardConcepts) and clears SQLite concepts when 0 books remain.
	legacyMap := map[string]any{
		"topics":   []map[string]any{{"topic_id": "t_1", "title": "T1", "concept_ids": []string{"c_1"}}},
		"concepts": []map[string]any{{"concept_id": "c_1", "canonical": "Title", "kind": "concept"}},
	}
	mapBytes, _ := json.Marshal(legacyMap)
	if err := os.WriteFile(filepath.Join(libDir, "build", "map.json"), mapBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.Meta.ReplaceConcepts(ctx, []model.Concept{{ConceptID: "c_1", Canonical: "Title"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.RemoveBook(ctx, added.BookID); err != nil {
		t.Fatal(err)
	}
	if conceptsLeft, err := svc.Meta.ListConcepts(ctx); err != nil || len(conceptsLeft) != 0 {
		t.Fatalf("expected 0 SQLite concepts after last book removal, got %+v err=%v", conceptsLeft, err)
	}

	// 7. service.Open restores .ardea when .ardea.old exists (interrupted Reindex swap recovery).
	_ = svc.Close()
	ardeaDir := filepath.Join(libDir, ".ardea")
	oldDir := filepath.Join(libDir, ".ardea.old")
	if err := os.Rename(ardeaDir, oldDir); err != nil {
		t.Fatal(err)
	}
	recoveredSvc, err := service.Open(libDir)
	if err != nil {
		t.Fatalf("expected service.Open to recover .ardea.old, got %v", err)
	}
	_ = recoveredSvc.Close()
	if _, err := os.Stat(filepath.Join(ardeaDir, "meta.sqlite")); err != nil {
		t.Fatalf("expected restored .ardea/meta.sqlite: %v", err)
	}
}

func TestRemoveBookPreservesMapClassification(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	root := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	s, err := service.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	addBook := func(title, text string) string {
		p := filepath.Join(t.TempDir(), title+".md")
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		res, err := s.AddBook(context.Background(), p, service.AddOptions{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return res.BookID
	}
	live := addBook("live", "# Live\n\nLive concept.")
	dead := addBook("dead", "# Dead\n\nDead concept.")
	tree := model.MapTree{
		Topics:           []model.TopicCluster{{TopicID: "t", ConceptIDs: []string{"a", "b"}, TagCounts: map[string]int{"history": 2}}},
		Concepts:         []model.Concept{{ConceptID: "a", Canonical: "Live"}, {ConceptID: "b", Canonical: "Dead"}},
		CardConcepts:     map[string][]string{"card": {"a"}, "removed": {"b"}},
		ConceptTagCounts: map[string]map[string]int{"a": {"history": 1}, "b": {"history": 1}},
		DomainSplits:     map[string]map[string]string{live: {"term": "Live", "obsolete": "Dead"}, dead: {"term": "Dead"}},
	}
	path := filepath.Join(s.Lib.Root, "build", "map.json")
	data, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.Lib.CardsPath(live), []byte("{\"card_id\":\"card\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RemoveBook(t.Context(), dead); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got model.MapTree
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Topics) != 1 || got.Topics[0].TagCounts["history"] != 2 || len(got.ConceptTagCounts) != 1 || got.ConceptTagCounts["a"]["history"] != 1 || len(got.DomainSplits) != 1 || len(got.DomainSplits[live]) != 1 || got.DomainSplits[live]["term"] != "Live" {
		t.Fatalf("pruned map: %+v", got)
	}
}
