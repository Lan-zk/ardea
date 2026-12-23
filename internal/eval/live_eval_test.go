package eval

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
)

type evalCase struct {
	Question        string
	MustDiffer      bool
	ExpectGap       bool
	RequiredTerms   []string
	ForbiddenTerms  []string
	MinActiveAnchor int
}

type evalScore struct {
	Question           string `json:"question"`
	Passed             bool   `json:"passed"`
	ArdeaActiveAnchors int    `json:"ardea_active_anchors"`
	ArdeaQuarantined   bool   `json:"ardea_quarantined"`
	BaselineRawHits    int    `json:"baseline_raw_hits"`
	BaselineHasAnchors bool   `json:"baseline_has_anchors"`
	FailureReason      string `json:"failure_reason,omitempty"`
}

func scoreEvalAnswer(
	ctx context.Context,
	meta storage.MetaStore,
	tc evalCase,
	qRes *pipeline.QueryResult,
	baselineText string,
	rawHits int,
) evalScore {
	sc := evalScore{
		Question:           tc.Question,
		ArdeaQuarantined:   strings.Contains(qRes.Answer, "【待核实"),
		BaselineRawHits:    rawHits,
		BaselineHasAnchors: strings.Contains(baselineText, "[^a_"),
	}
	for _, id := range qRes.CitedAnchorIDs {
		a, err := meta.GetAnchor(ctx, id)
		if err == nil && a != nil && a.Status == model.AnchorActive {
			sc.ArdeaActiveAnchors++
		}
	}
	lower := strings.ToLower(qRes.Answer)
	for _, req := range tc.RequiredTerms {
		if !strings.Contains(lower, strings.ToLower(req)) {
			sc.FailureReason = "missing required term: " + req
			return sc
		}
	}
	for _, bad := range tc.ForbiddenTerms {
		if strings.Contains(lower, strings.ToLower(bad)) {
			sc.FailureReason = "contains forbidden term: " + bad
			return sc
		}
	}
	if sc.ArdeaActiveAnchors < tc.MinActiveAnchor {
		sc.FailureReason = "insufficient active verbatim anchors"
		return sc
	}
	if tc.MustDiffer && sc.BaselineHasAnchors {
		sc.FailureReason = "expected Ardea to provide structured anchor grounding where raw baseline does not"
		return sc
	}
	sc.Passed = true
	return sc
}

func TestEvalRubricScoring(t *testing.T) {
	libDir := t.TempDir()
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(libDir, service.WithSkipBleve())
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	ctx := t.Context()
	if err := svc.Meta.SaveAnchors(ctx, []model.Anchor{{
		AnchorID: "a_eval1",
		BookID:   "b_eval",
		Exact:    "作者明确反驳了规则虚无主义",
		Status:   model.AnchorActive,
	}}); err != nil {
		t.Fatal(err)
	}

	tc := evalCase{
		Question:        "作者如何看待规则虚无主义？",
		MustDiffer:      true,
		RequiredTerms:   []string{"反驳"},
		ForbiddenTerms:  []string{"作者赞成规则虚无主义"},
		MinActiveAnchor: 1,
	}
	passRes := &pipeline.QueryResult{
		Question:       tc.Question,
		Answer:         "作者明确反驳了规则虚无主义[^a_eval1]。",
		CitedAnchorIDs: []string{"a_eval1"},
	}
	if sc := scoreEvalAnswer(ctx, svc.Meta, tc, passRes, "raw snippet without anchors", 1); !sc.Passed {
		t.Fatalf("expected rubric pass, got %+v", sc)
	}
	invertRes := &pipeline.QueryResult{
		Question:       tc.Question,
		Answer:         "作者赞成规则虚无主义，但反驳另有其人[^a_eval1]。",
		CitedAnchorIDs: []string{"a_eval1"},
	}
	if sc := scoreEvalAnswer(ctx, svc.Meta, tc, invertRes, "raw", 1); sc.Passed {
		t.Fatalf("expected stance inversion to fail rubric: %+v", sc)
	}
}

// TestLiveEvalVsHybridBaseline runs a real-model comparative evaluation when
// ARDEA_REAL_EVAL=1 is set and real credentials are configured in the workspace
// or environment.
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
	rawProv := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:        baseURL,
		APIKey:         apiKey,
		ChatModel:      chatModel,
		EmbeddingModel: embedModel,
	})

	// One shared ledger covers both arms (Ardea engine and manual baseline) plus shared
	// indexing overhead. Strict pricing (opt-in via ARDEA_EVAL_STRICT_PRICING=1) pauses
	// the run instead of silently falling back when a model has no pricing entry.
	budgetLimit := 1.5
	if rawLimit := strings.TrimSpace(os.Getenv("ARDEA_EVAL_BUDGET_USD")); rawLimit != "" {
		parsed, parseErr := strconv.ParseFloat(rawLimit, 64)
		if parseErr != nil || parsed <= 0 {
			t.Fatalf("invalid ARDEA_EVAL_BUDGET_USD %q", rawLimit)
		}
		budgetLimit = parsed
	}
	sharedBudget := llm.NewBudgetTracker(budgetLimit)
	if os.Getenv("ARDEA_EVAL_STRICT_PRICING") == "1" {
		sharedBudget.SetStrictPricing(true)
		if !llm.HasKnownPricing(chatModel) || !llm.HasKnownPricing(embedModel) {
			reason := "unknown model pricing"
			if !llm.HasKnownPricing(chatModel) {
				reason += " (chat=" + chatModel + ")"
			}
			if !llm.HasKnownPricing(embedModel) {
				reason += " (embedding=" + embedModel + ")"
			}
			sharedBudget.MarkIncomplete(reason)
			t.Fatalf("strict pricing enabled but %s", reason)
		}
	}

	// Ardea engine uses provider copies bound to the shared ledger; the baseline arm uses
	// the unbound raw provider with explicit ReserveSharedBudget/SettleSharedBudget calls.
	ardeaChatProv := rawProv.WithBudget(sharedBudget)
	ardeaEmbedProv := rawProv.WithBudget(sharedBudget)
	svc.Provider = &llm.CompositeProvider{Chat: ardeaChatProv, Embedder: ardeaEmbedProv, ChatModel: chatModel}

	corpusDir := filepath.Join(t.TempDir(), "corpus")
	if err := os.MkdirAll(corpusDir, 0o755); err != nil {
		t.Fatal(err)
	}
	book1 := filepath.Join(corpusDir, "liberty.md")
	book2 := filepath.Join(corpusDir, "commerce.md")
	if err := os.WriteFile(book1, []byte("# 第一章 自由与秩序\n\n作者明确主张：真正的自由必须建立在普遍法治之上，而非无约束的任意行为。\n\n有人认为自由就是完全没有规则，但作者明确反驳了这种看法，指出缺乏规则的自由只会演变为强者的专断。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(book2, []byte("# 第一章 契约与信任\n\n作者在书中指出：稳定的商业信用依赖可预期的契约执行与法治边界，而非单纯的道德呼吁。\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, err := svc.AddBook(ctx, book1, service.AddOptions{Title: "自由与秩序论"}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddBook(ctx, book2, service.AddOptions{Title: "契约与商业信用"}); err != nil {
		t.Fatal(err)
	}
	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, svc.Provider, sharedBudget)
	res, err := eng.RunBuild(ctx, pipeline.BuildOptions{Mode: "full", BudgetUSD: budgetLimit})
	if err != nil {
		sharedBudget.MarkIncomplete("build failed: " + err.Error())
		t.Fatalf("build failed: %v", err)
	}
	// Indexing is shared overhead on the single ledger (build runs on its own scoped
	// ledger internally, so charge its actual spend explicitly here).
	if err := RecordSharedOverhead(sharedBudget, "build_index", res.SpentUSD); err != nil {
		t.Fatalf("shared budget exhausted during build: %v (incomplete: %s)", err, sharedBudget.IncompleteReason())
	}
	lint, err := eng.Lint(ctx, pipeline.LintOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cases := []evalCase{
		{Question: "作者如何反驳“自由就是完全没有规则”这一观点？", MustDiffer: true, RequiredTerms: []string{"反驳", "法治"}, ForbiddenTerms: []string{"作者赞成自由就是没有规则"}, MinActiveAnchor: 1},
		{Question: "作者认为真正的自由建立在什么之上？", RequiredTerms: []string{"法治"}, MinActiveAnchor: 1},
		{Question: "两本书在法治与社会秩序/商业信用方面有何共同强调？", MustDiffer: true, RequiredTerms: []string{"法治", "契约"}, MinActiveAnchor: 1},
		{Question: "这两本书是否讨论了量子计算芯片架构？", ExpectGap: true, RequiredTerms: []string{"未", "空白"}},
	}
	baselineSystemPrompt := "仅根据以下检索片段回答问题。"
	const baselineMaxTokens = 512
	var scores []evalScore
	for _, tc := range cases {
		if err := CheckBudgetReady(sharedBudget); err != nil {
			t.Fatalf("shared budget unusable before Ardea query: %v", err)
		}
		qRes, err := eng.Query(ctx, pipeline.QueryOptions{Question: tc.Question})
		if err != nil {
			sharedBudget.MarkIncomplete("ardea query failed: " + err.Error())
			t.Fatalf("ardea query failed: %v (budget incomplete: %s)", err, sharedBudget.IncompleteReason())
		}
		if sharedBudget.IsIncomplete() {
			t.Fatalf("shared budget marked incomplete during Ardea query: %s", sharedBudget.IncompleteReason())
		}
		rawHits, err := svc.Search(ctx, storage.SearchQuery{Query: tc.Question, Mode: storage.SearchHybrid, Limit: 5})
		if err != nil {
			t.Fatal(err)
		}
		var snippets []string
		for _, h := range rawHits {
			snippets = append(snippets, h.Snippet)
		}
		baselineUserPrompt := tc.Question + "\n\n" + strings.Join(snippets, "\n")
		promptTokens := llm.EstimateTokens(baselineSystemPrompt + baselineUserPrompt)
		charge, err := ReserveSharedBudget(sharedBudget, chatModel, promptTokens, baselineMaxTokens)
		if err != nil {
			sharedBudget.MarkIncomplete("baseline reserve failed: " + err.Error())
			t.Fatalf("baseline budget reserve failed: %v (incomplete: %s)", err, sharedBudget.IncompleteReason())
		}
		baseResp, err := rawProv.ChatText(ctx, llm.ChatRequest{
			Model:       chatModel,
			Temperature: 0,
			MaxTokens:   baselineMaxTokens,
			Messages: []llm.Message{
				{Role: "system", Content: baselineSystemPrompt},
				{Role: "user", Content: baselineUserPrompt},
			},
		})
		if err != nil {
			ReleaseSharedBudget(sharedBudget, charge)
			sharedBudget.MarkIncomplete("baseline call failed: " + err.Error())
			t.Fatalf("baseline call failed: %v", err)
		}
		actualCost := llm.EstimateCost(chatModel, promptTokens, llm.EstimateTokens(baseResp.Content))
		if err := SettleSharedBudget(sharedBudget, charge, actualCost); err != nil {
			t.Fatalf("baseline budget settlement failed: %v (incomplete: %s)", err, sharedBudget.IncompleteReason())
		}
		sc := scoreEvalAnswer(ctx, svc.Meta, tc, qRes, baseResp.Content, len(rawHits))
		scores = append(scores, sc)
		if !sc.Passed {
			t.Fatalf("eval case failed %+v", sc)
		}
	}
	budgetBreakdown := sharedBudget.Breakdown()
	if budgetBreakdown.Incomplete || sharedBudget.IsIncomplete() {
		t.Fatalf("shared budget incomplete at end of live eval: %s", sharedBudget.IncompleteReason())
	}
	report := map[string]any{
		"build":             res,
		"ardea_lint_errors": lint.ErrorCount,
		"scores":            scores,
		"budget":            budgetBreakdown,
		"budget_limit_usd":  sharedBudget.LimitUSD(),
	}
	b, _ := json.MarshalIndent(report, "", "  ")
	t.Logf("live comparative eval report:\n%s", string(b))
	if lint.ErrorCount > 0 {
		t.Fatalf("expected 0 lint errors, got %d", lint.ErrorCount)
	}
}
