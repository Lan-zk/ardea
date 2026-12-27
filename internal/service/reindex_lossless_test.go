package service_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
)

type panicProvider struct{}

func (panicProvider) ChatText(context.Context, llm.ChatRequest) (*llm.ChatResponse, error) {
	panic("unexpected LLM ChatText during offline Reindex")
}

func (panicProvider) ChatJSON(context.Context, llm.ChatRequest, any) (*llm.ChatResponse, error) {
	panic("unexpected LLM ChatJSON during offline Reindex")
}

func (panicProvider) EstimateCost(string, int, int) float64 { return 0 }

func TestReindexRestoresAnchorsConceptsAndWikiLinksOffline(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	ctx := context.Background()
	libDir := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(libDir, service.WithProvider(panicProvider{}))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	quote := "奥古斯丁说恩典是白白的礼物。"
	bookPath := filepath.Join(t.TempDir(), "grace.md")
	if err := os.WriteFile(bookPath, []byte("# 第一章 恩典\n\n"+quote+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := svc.AddBook(ctx, bookPath, service.AddOptions{Title: "恩典之书"})
	if err != nil {
		t.Fatal(err)
	}
	docData, err := os.ReadFile(svc.Lib.DocIRPath(res.BookID, res.RevisionID))
	if err != nil {
		t.Fatal(err)
	}
	var doc model.CanonicalDocument
	if err := json.Unmarshal(docData, &doc); err != nil {
		t.Fatal(err)
	}
	sec := doc.Sections[0]
	a, err := anchor.MintAnchor(&doc, sec.SectionID, quote)
	if err != nil {
		t.Fatal(err)
	}
	a.Prefix = "custom-prefix"
	a.Suffix = "custom-suffix"
	a.NormOffsetHint = 77
	a.Status = model.AnchorActive

	anchorsPath := filepath.Join(libDir, "build", "anchors", res.BookID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(anchorsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	anchorLine, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(anchorsPath, append(anchorLine, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}

	concept := model.Concept{ConceptID: "c_grace", Canonical: "恩典", Kind: "concept", Aliases: []string{"恩宠"}, UpdatedAt: time.Now().UTC()}
	mapData, err := json.Marshal(map[string]any{"concepts": []model.Concept{concept}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(libDir, "build"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(libDir, "build", "map.json"), mapData, 0o644); err != nil {
		t.Fatal(err)
	}

	card := model.SectionCard{
		CardID: "card_test", BookID: res.BookID, RevisionID: res.RevisionID, SectionID: sec.SectionID,
		HeadingPath: sec.HeadingPath, Summary: "恩典摘要",
		Claims: []model.Claim{{Proposition: "恩典是礼物", AuthorStance: model.StanceEndorse, EvidenceQuote: quote, AnchorID: a.AnchorID}},
	}
	cardsPath := filepath.Join(libDir, "build", "cards", res.BookID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(cardsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	cardData, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cardsPath, append(cardData, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}

	wikiDir := filepath.Join(libDir, "wiki", "concepts")
	if err := os.MkdirAll(wikiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	page := "---\nslug: c_grace\ntitle: 恩典\npage_type: concept\n---\n\n## 定义\n\n恩典是礼物 [^" + a.AnchorID + "] 参见 [[other_page]]。\n"
	if err := os.WriteFile(filepath.Join(wikiDir, "c_grace.md"), []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	// Excluded from link restoration.
	if err := os.WriteFile(filepath.Join(libDir, "wiki", "index.md"), []byte("---\nslug: index\n---\n[[should_not_link]]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	reRes, err := svc.Reindex(ctx)
	if err != nil {
		t.Fatalf("Reindex: %v", err)
	}
	if reRes.BooksIndexed != 1 || reRes.AnchorsLoaded != 1 {
		t.Fatalf("unexpected reindex result: %+v", reRes)
	}

	gotAnchor, err := svc.Meta.GetAnchor(ctx, a.AnchorID)
	if err != nil {
		t.Fatal(err)
	}
	if gotAnchor.Prefix != "custom-prefix" || gotAnchor.Suffix != "custom-suffix" || gotAnchor.NormOffsetHint != 77 || gotAnchor.Status != model.AnchorActive {
		t.Fatalf("anchor not restored losslessly: %+v", gotAnchor)
	}

	concepts, err := svc.Meta.ListConcepts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(concepts) != 1 || concepts[0].ConceptID != "c_grace" || concepts[0].Canonical != "恩典" {
		t.Fatalf("concepts not restored: %+v", concepts)
	}
	hits, err := svc.Search(ctx, storage.SearchQuery{ConceptIDs: []string{"c_grace"}, Limit: 10})
	if err != nil || len(hits) == 0 {
		t.Fatalf("bleve concept ids not refreshed: hits=%d err=%v", len(hits), err)
	}

	links, err := svc.Meta.ListLinks(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(links) != 1 || links[0].SourceSlug != "c_grace" || links[0].TargetSlug != "other_page" || links[0].Kind != "wikilink" {
		t.Fatalf("links not restored: %+v", links)
	}
	backlinks, err := svc.Meta.ListBacklinksForAnchor(ctx, a.AnchorID)
	if err != nil {
		t.Fatal(err)
	}
	if len(backlinks) != 1 || backlinks[0].WikiSlug != "c_grace" || backlinks[0].BlockID != a.BlockID {
		t.Fatalf("backlinks not restored: %+v", backlinks)
	}
}

func TestWithSkipBleveGuardsAndReparseCleanup(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	ctx := context.Background()
	libDir := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}
	skip, err := service.Open(libDir, service.WithSkipBleve())
	if err != nil {
		t.Fatal(err)
	}
	if skip.Lexical != nil {
		t.Fatal("expected Lexical to be nil with WithSkipBleve")
	}
	if _, err := skip.Search(ctx, storage.SearchQuery{Query: "恩典"}); err == nil {
		t.Fatal("expected lexical search error with skip bleve")
	}
	if _, err := skip.Reindex(ctx); err == nil {
		t.Fatal("expected Reindex error with skip bleve")
	}
	if _, err := skip.AddBook(ctx, filepath.Join(t.TempDir(), "missing.md"), service.AddOptions{}); err == nil || !strings.Contains(err.Error(), "bleve") {
		t.Fatalf("expected AddBook bleve error, got %v", err)
	}
	if err := skip.Close(); err != nil {
		t.Fatal(err)
	}

	svc, err := service.Open(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	bookPath := filepath.Join(t.TempDir(), "grace.md")
	if err := os.WriteFile(bookPath, []byte("# 第一章\n\n恩典是白白的礼物。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddBook(ctx, bookPath, service.AddOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddBook(ctx, bookPath, service.AddOptions{Reparse: true}); err != nil {
		t.Fatal(err)
	}
	hits, err := svc.Search(ctx, storage.SearchQuery{Query: "恩典", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("reparse left stale bleve docs: got %d hits, want 2 (section + block)", len(hits))
	}
}

func TestReindexAnchorFallbackFromCards(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	ctx := context.Background()
	libDir := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(libDir, service.WithProvider(panicProvider{}))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	quote := "恩典是白白的礼物。"
	bookPath := filepath.Join(t.TempDir(), "grace.md")
	if err := os.WriteFile(bookPath, []byte("# 第一章\n\n"+quote+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := svc.AddBook(ctx, bookPath, service.AddOptions{})
	if err != nil {
		t.Fatal(err)
	}
	docData, err := os.ReadFile(svc.Lib.DocIRPath(res.BookID, res.RevisionID))
	if err != nil {
		t.Fatal(err)
	}
	var doc model.CanonicalDocument
	if err := json.Unmarshal(docData, &doc); err != nil {
		t.Fatal(err)
	}
	sec := doc.Sections[0]
	a, err := anchor.MintAnchor(&doc, sec.SectionID, quote)
	if err != nil {
		t.Fatal(err)
	}
	card := model.SectionCard{
		CardID: "card_test", BookID: res.BookID, RevisionID: res.RevisionID, SectionID: sec.SectionID,
		HeadingPath: sec.HeadingPath, Summary: "恩典摘要",
		Claims: []model.Claim{{Proposition: "恩典是礼物", AuthorStance: model.StanceEndorse, EvidenceQuote: quote, AnchorID: a.AnchorID}},
	}
	cardsPath := filepath.Join(libDir, "build", "cards", res.BookID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(cardsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	cardData, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cardsPath, append(cardData, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Meta.GetAnchor(ctx, a.AnchorID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Exact != quote || got.Prefix != a.Prefix || got.Suffix != a.Suffix || got.NormOffsetHint != a.NormOffsetHint {
		t.Fatalf("fallback anchor mismatch: got %+v want %+v", got, a)
	}
}
