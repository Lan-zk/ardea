package eval_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/storage/hnsw"
	"github.com/Lan-zk/ardea/internal/wiki"
)

func TestNumberedFrontmatterAnchorsAnd128BitIDs(t *testing.T) {
	raw := "恩典不是行为的结果。"
	norm, spans := anchor.Normalize(raw)
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b_test1234", Title: "恩典论"},
		Revision: model.Revision{RevisionID: "rev_1"},
		Sections: []model.Section{{SectionID: "sec_1", HeadingPath: []string{"第一章"}}},
		Blocks: []model.Block{{
			BlockID: "blk_1", SectionID: "sec_1", Kind: model.BlockParagraph,
			RawText: raw, NormText: norm, NormToRaw: spans, PageLabel: "p. 5",
		}},
	}
	a, err := anchor.MintAnchor(doc, "sec_1", raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(a.AnchorID) != 2+32 { // "a_" + 32 hex chars (128-bit)
		t.Fatalf("expected 128-bit anchor ID (34 chars), got %q (%d)", a.AnchorID, len(a.AnchorID))
	}

	lookup := func(id string) (*model.Anchor, *model.Book, error) {
		if id == a.AnchorID {
			return a, &doc.Book, nil
		}
		return nil, nil, nil
	}
	md := "## 核心定义\n\n作者指出{{quote:" + a.AnchorID + "}}。\n"
	filled, anchorMap, ids, err := anchor.BackfillNumberedMarkdown(md, lookup)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || anchorMap["1"] != a.AnchorID {
		t.Fatalf("unexpected anchorMap=%v ids=%v", anchorMap, ids)
	}
	if strings.Contains(filled, a.AnchorID) {
		t.Fatalf("machine ID leaked into rendered markdown:\n%s", filled)
	}
	if !strings.Contains(filled, "[^1]: 《恩典论》(p. 5): \"恩典不是行为的结果。\"") {
		t.Fatalf("unexpected footnote format:\n%s", filled)
	}
	rendered, err := wiki.RenderPage(model.WikiFrontmatter{
		Title:    "恩典",
		Slug:     "c_1122334455667788",
		PageType: "concept",
		Anchors:  anchorMap,
	}, filled)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := wiki.ParsePage("concepts/c_1122334455667788.md", rendered)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.AnchorIDs) != 1 || parsed.AnchorIDs[0] != a.AnchorID {
		t.Fatalf("ParsePage failed to resolve numbered citation from frontmatter: %v", parsed.AnchorIDs)
	}
	expanded := anchor.ExpandNumberedCitations(parsed.Body, parsed.Frontmatter.Anchors)
	if !strings.Contains(expanded, "[^"+a.AnchorID+"]") {
		t.Fatalf("ExpandNumberedCitations failed:\n%s", expanded)
	}
}

func TestEmbeddingChunkingAndFailover(t *testing.T) {
	var embedInputs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/embeddings":
			var req struct {
				Input []string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			embedInputs.Add(int32(len(req.Input)))
			data := make([]map[string]any, len(req.Input))
			for i := range req.Input {
				vec := []float32{0.6, 0.8}
				if i%2 == 1 {
					vec = []float32{0.8, 0.6}
				}
				data[i] = map[string]any{"index": i, "embedding": vec}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "Qwen3-Embedding-0.6B",
				"data":  data,
				"usage": map[string]int{"prompt_tokens": 10},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	// Dead primary + healthy fallback server.
	p := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:          "http://127.0.0.1:1/v1",
		FallbackBaseURLs: []string{srv.URL + "/v1"},
		EmbeddingModel:   "Qwen3-Embedding-0.6B",
		MaxInputRunes:    500,
	})
	longText := strings.Repeat("甲", 1100)
	vecs, err := p.Embed(context.Background(), []string{longText})
	if err != nil {
		t.Fatalf("Embed failed: %v", err)
	}
	if embedInputs.Load() < 2 {
		t.Fatalf("expected long text to be chunked into >=2 requests, got %d", embedInputs.Load())
	}
	var normSq float64
	for _, v := range vecs[0] {
		normSq += float64(v) * float64(v)
	}
	if math.Abs(math.Sqrt(normSq)-1.0) > 1e-4 {
		t.Fatalf("expected L2-normalized pooled vector, norm=%v", math.Sqrt(normSq))
	}
}

func TestMemoryHNSWAndMandatoryRealEmbed(t *testing.T) {
	mem := hnsw.NewMemoryStore()
	_ = mem.Upsert("c1", []float32{1, 0, 0}, map[string]string{"section_id": "c1"})
	_ = mem.Upsert("c2", []float32{0.9, 0.1, 0}, map[string]string{"section_id": "c2"})
	_ = mem.Upsert("c3", []float32{0, 0, 1}, map[string]string{"section_id": "c3"})
	hits, err := mem.Search([]float32{1, 0, 0}, 2, nil)
	if err != nil || len(hits) != 2 || hits[0].DocID != "c1" || hits[1].DocID != "c2" {
		t.Fatalf("unexpected memory HNSW search: %+v err=%v", hits, err)
	}

	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "0")
	eng := &pipeline.Engine{
		Provider: &llm.CompositeProvider{UseLocal: true, Local: llm.NewLocalEmbedder(256)},
	}
	if _, err := eng.RunBuild(context.Background(), pipeline.BuildOptions{Mode: "preview"}); err == nil {
		t.Fatal("expected RunBuild to reject local hash embeddings when ARDEA_ALLOW_LOCAL_EMBED != 1")
	}
}
