package eval

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
)

// TestLiveEvalVsHybridBaseline runs a real-model comparative evaluation when
// ARDEA_REAL_EVAL=1 is set and real credentials are configured in the workspace
// or environment. It compares Ardea's compiled Wiki + Query against a raw hybrid
// retrieval baseline across verbatim anchor grounding, stance attribution, and
// coverage transparency.
func TestLiveEvalVsHybridBaseline(t *testing.T) {
	if os.Getenv("ARDEA_REAL_EVAL") != "1" {
		t.Skip("set ARDEA_REAL_EVAL=1 to run real-model comparative evaluation")
	}
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	baseURL := strings.TrimSpace(os.Getenv("OPENAI_BASE_URL"))
	chatModel := strings.TrimSpace(os.Getenv("ARDEA_CHAT_MODEL"))
	embedModel := strings.TrimSpace(os.Getenv("ARDEA_EMBED_MODEL"))
	apiKey := strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
	if apiKey == "" || chatModel == "" || embedModel == "" {
		t.Skip("live eval requires OPENAI_API_KEY, ARDEA_CHAT_MODEL, and ARDEA_EMBED_MODEL")
	}
	svc.Lib.Config.LLM.BaseURL = baseURL
	svc.Lib.Config.LLM.FastModel = chatModel
	svc.Lib.Config.LLM.StrongModel = chatModel
	svc.Lib.Config.Embedding.Provider = "openai"
	svc.Lib.Config.Embedding.BaseURL = baseURL
	svc.Lib.Config.Embedding.Model = embedModel
	realProv := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:        baseURL,
		APIKey:         apiKey,
		ChatModel:      chatModel,
		EmbeddingModel: embedModel,
	})
	svc.Provider = &llm.CompositeProvider{Chat: realProv, Embedder: realProv, ChatModel: chatModel}

	corpusDir := filepath.Join(t.TempDir(), "corpus")
	if err := os.MkdirAll(corpusDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bookPath := filepath.Join(corpusDir, "sample.md")
	sample := "# 第一章 自由与秩序\n\n作者明确主张：真正的自由必须建立在普遍法治之上，而非无约束的任意行为。\n\n有人认为自由就是完全没有规则，但作者明确反驳了这种看法，指出缺乏规则的自由只会演变为强者的专断。\n"
	if err := os.WriteFile(bookPath, []byte(sample), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, err := svc.AddBook(ctx, bookPath, service.AddOptions{Title: "自由与秩序论"}); err != nil {
		t.Fatal(err)
	}
	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, svc.Provider, nil)
	res, err := eng.RunBuild(ctx, pipeline.BuildOptions{Mode: "full", BudgetUSD: 1.0})
	if err != nil {
		t.Fatal(err)
	}
	qRes, err := eng.Query(ctx, pipeline.QueryOptions{Question: "作者如何反驳“自由就是完全没有规则”这一观点？"})
	if err != nil {
		t.Fatal(err)
	}
	lint, err := eng.Lint(ctx, pipeline.LintOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rawHits, err := svc.Search(ctx, storage.SearchQuery{Query: "自由 规则", Mode: storage.SearchHybrid, Limit: 5})
	if err != nil {
		t.Fatal(err)
	}
	report := map[string]any{
		"build":             res,
		"ardea_cited":       len(qRes.CitedAnchorIDs),
		"ardea_lint_errors": lint.ErrorCount,
		"hybrid_raw_hits":   len(rawHits),
	}
	b, _ := json.MarshalIndent(report, "", "  ")
	t.Logf("live eval report:\n%s", string(b))
	if lint.ErrorCount > 0 {
		t.Fatalf("expected 0 lint errors, got %d", lint.ErrorCount)
	}
	if len(qRes.CitedAnchorIDs) == 0 {
		t.Fatal("expected Ardea Query to cite at least 1 verbatim anchor")
	}
}
