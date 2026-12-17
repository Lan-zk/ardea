package service_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
)

func TestZeroLLMAddSearchReadReindex(t *testing.T) {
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
}
