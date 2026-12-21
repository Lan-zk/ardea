package service_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
	"github.com/Lan-zk/ardea/internal/storage/hnsw"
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

	// 2-char Chinese word lexical search
	hits, err := svc.Search(ctx, storage.SearchQuery{Query: "恩典", Mode: storage.SearchLexical})
	if err != nil {
		t.Fatalf("Search 恩典: %v", err)
	}
	if len(hits) == 0 {
		t.Fatalf("expected hits for 恩典")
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

	// Reindex from scratch
	reRes, err := svc.Reindex(ctx)
	if err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	if reRes.BooksIndexed != 2 {
		t.Fatalf("expected 2 books reindexed, got %d", reRes.BooksIndexed)
	}

	hitsAfter, err := svc.Search(ctx, storage.SearchQuery{Query: "主权", Mode: storage.SearchLexical})
	if err != nil || len(hitsAfter) == 0 {
		t.Fatalf("expected hits for 主权 after reindex, got %d, err=%v", len(hitsAfter), err)
	}
}

func TestHybridRRFAndChannelIsolation(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	ctx := context.Background()
	libDir := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/embeddings" {
			var req struct {
				Input []string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			data := make([]map[string]any, 0, len(req.Input))
			for i, txt := range req.Input {
				vec := []float32{0.0, 1.0, 0.0}
				if strings.Contains(txt, "暗夜") || strings.Contains(txt, "隐喻") || strings.Contains(txt, "metaphor") {
					vec = []float32{1.0, 0.0, 0.0}
				}
				data = append(data, map[string]any{"index": i, "embedding": vec})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	provider := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:        srv.URL,
		EmbeddingModel: "mock-embed",
	})

	svc, err := service.Open(libDir, service.WithProvider(provider))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	book := filepath.Join(t.TempDir(), "poem.md")
	if err := os.WriteFile(book, []byte("# 第一章\n\n他在风暴与暗夜中独自前行，却始终相信黎明会到来。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := svc.AddBook(ctx, book, service.AddOptions{})
	if err != nil {
		t.Fatal(err)
	}

	secs, err := svc.Meta.ListSections(ctx, res.BookID, res.RevisionID)
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections: %v", err)
	}
	vecs, err := provider.Embed(ctx, []string{"他在风暴与暗夜中独自前行"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Vector.Upsert(secs[0].SectionID, vecs[0], map[string]string{
		"book_id":    res.BookID,
		"section_id": secs[0].SectionID,
	}); err != nil {
		t.Fatal(err)
	}
	exp := svc.ExpectedVectorSpace()
	exp.Dim = len(vecs[0])
	if err := svc.Vector.SetProvenance(exp); err != nil {
		t.Fatal(err)
	}

	// Channel isolation: semantic finds "隐喻" (no keyword overlap) while lexical does not
	lexHits, err := svc.Search(ctx, storage.SearchQuery{Query: "隐喻", Mode: storage.SearchLexical})
	if err != nil {
		t.Fatal(err)
	}
	if len(lexHits) != 0 {
		t.Fatalf("expected 0 lexical hits for 隐喻, got %d", len(lexHits))
	}

	semHits, err := svc.Search(ctx, storage.SearchQuery{Query: "隐喻", Mode: storage.SearchSemantic})
	if err != nil || len(semHits) == 0 {
		t.Fatalf("expected semantic hit for 隐喻, got %d, err=%v", len(semHits), err)
	}

	hybHits, err := svc.Search(ctx, storage.SearchQuery{Query: "隐喻", Mode: storage.SearchHybrid})
	if err != nil || len(hybHits) == 0 {
		t.Fatalf("expected hybrid hit for 隐喻, got %d, err=%v", len(hybHits), err)
	}
}

func TestRemoveBookVerifyVectorSpaceAndReindexArchive(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")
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
	if err := svc.Vector.SetProvenance(storage.VectorSpaceMeta{
		Provider:     "openai",
		BaseURL:      "https://api.example.com/v1",
		Model:        "other-embed-model",
		InputVersion: model.EmbedInputVersion,
		Dim:          3,
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Vector.Upsert(res.BookID+"_s1", []float32{1, 0, 0}, map[string]string{"book_id": res.BookID}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Vector.Save(); err != nil {
		t.Fatal(err)
	}
	svc.Provider = llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:        "https://api.example.com/v1",
		APIKey:         "k",
		EmbeddingModel: "text-embedding-3-small",
	})
	if err := svc.VerifyVectorSpace(); err == nil || !strings.Contains(err.Error(), "ardea reindex") {
		t.Fatalf("expected vector space mismatch error, got %v", err)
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
	if svc.Vector.Len() != 0 {
		t.Fatalf("expected vectors deleted, got %d", svc.Vector.Len())
	}

	// VerifyVectorSpace rejects non-empty store lacking provenance metadata.
	if err := svc.Vector.Upsert("orphan_vec", []float32{1, 0, 0}, map[string]string{"book_id": "x"}); err == nil {
		// Force a fresh store without provenance to simulate legacy index.
	}
	rawVecDir := t.TempDir()
	rawVec, err := hnsw.Open(filepath.Join(rawVecDir, "vectors.hnsw"))
	if err != nil {
		t.Fatal(err)
	}
	if err := rawVec.Upsert("v1", []float32{1, 0, 0}, map[string]string{"book_id": "b"}); err != nil {
		t.Fatal(err)
	}
	if err := rawVec.Save(); err != nil {
		t.Fatal(err)
	}
	_ = rawVec.Close()
	// Remove .space.json and .manifest.json to simulate a legacy un-provenanced non-empty store.
	_ = os.Remove(filepath.Join(rawVecDir, "vectors.hnsw.space.json"))
	_ = os.Remove(filepath.Join(rawVecDir, "vectors.hnsw.manifest.json"))
	legacyVec, err := hnsw.Open(filepath.Join(rawVecDir, "vectors.hnsw"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacyVec.Close()
	if err := storage.VerifyVectorSpace(legacyVec, storage.VectorSpaceMeta{Model: "text-embedding-3-small"}); err == nil || !strings.Contains(err.Error(), "provenance metadata") {
		t.Fatalf("expected un-provenanced non-empty store rejection, got %v", err)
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

	// 2. Partial provenance rejection (only Dim set).
	vecDir := t.TempDir()
	vec, err := hnsw.Open(filepath.Join(vecDir, "vectors.hnsw"))
	if err != nil {
		t.Fatal(err)
	}
	if err := vec.Upsert("v1", []float32{1, 0}, map[string]string{"book_id": "b1"}); err != nil {
		t.Fatal(err)
	}
	if err := storage.VerifyVectorSpace(vec, storage.VectorSpaceMeta{Model: "m"}); err == nil || !strings.Contains(err.Error(), "complete provenance") {
		t.Fatalf("expected partial provenance rejection, got %v", err)
	}
	_ = vec.Close()

	// 3. Interrupted RemoveBook tombstone -> re-import same file -> Reindex preserves new import.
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

	// 4. Empty-status anchor with bad quote is downgraded to orphaned on Reindex.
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
		RevisionID: "", // matches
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

	// 5. SyncWikiPage and Reindex both index ONLY AnchorActive backlinks (skipping needs_review and orphaned).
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

	// 6. Corrupted tombstone JSON fails Reindex instead of being silently ignored.
	corruptTB := filepath.Join(tbDir, "corrupt.json")
	if err := os.WriteFile(corruptTB, []byte(`{bad json`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reindex(ctx); err == nil {
		t.Fatal("expected Reindex to fail on corrupted tombstone")
	}
	_ = os.Remove(corruptTB)

	// 7. RemoveBook prunes legacy map.json (without CardConcepts) and clears SQLite concepts when 0 books remain.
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

	// 8. service.Open restores .ardea.old when .ardea is missing (interrupted Reindex swap recovery).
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
	s := scopeOpen(t, scopeRoot(t))
	live := addScopeBook(t, s, "live", "# Live\n\nLive concept.", "")
	dead := addScopeBook(t, s, "dead", "# Dead\n\nDead concept.", "")
	tree := model.MapTree{
		Topics:           []model.TopicCluster{{TopicID: "t", ConceptIDs: []string{"a", "b"}, TagCounts: map[string]int{"history": 2}}},
		Concepts:         []model.Concept{{ConceptID: "a", Canonical: "Live"}, {ConceptID: "b", Canonical: "Dead"}},
		CardConcepts:     map[string][]string{"card": {"a"}, "removed": {"b"}},
		ConceptTagCounts: map[string]map[string]int{"a": {"history": 1}, "b": {"history": 1}},
		DomainSplits:     map[string]map[string]string{live: {"term": "Live", "obsolete": "Dead"}, dead: {"term": "Dead"}},
	}
	path := filepath.Join(s.Lib.Root, "build", "map.json")
	data, err := json.Marshal(tree)
	scopeCheck(t, err)
	scopeCheck(t, os.WriteFile(path, data, 0600))
	scopeCheck(t, os.WriteFile(s.Lib.CardsPath(live), []byte("{\"card_id\":\"card\"}\n"), 0600))
	_, err = s.RemoveBook(t.Context(), dead)
	scopeCheck(t, err)
	data, err = os.ReadFile(path)
	scopeCheck(t, err)
	var got model.MapTree
	scopeCheck(t, json.Unmarshal(data, &got))
	if len(got.Topics) != 1 || got.Topics[0].TagCounts["history"] != 2 || len(got.ConceptTagCounts) != 1 || got.ConceptTagCounts["a"]["history"] != 1 || len(got.DomainSplits) != 1 || len(got.DomainSplits[live]) != 1 || got.DomainSplits[live]["term"] != "Live" {
		t.Fatalf("pruned map: %+v", got)
	}
}
