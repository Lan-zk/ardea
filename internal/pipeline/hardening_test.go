package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
)

func TestPreviewBody(t *testing.T) {
	sections := []model.Section{{RuneCount: 199}}
	for i := 1; i <= 9; i++ {
		sections = append(sections, model.Section{Seq: i, RuneCount: 200})
	}
	got := selected(sections, "preview")
	if len(got) != 5 {
		t.Fatal(got)
	}
	for i, s := range got {
		if s.Seq != 2*i+1 {
			t.Fatal(got)
		}
	}
	if len(selected(sections[:2], "preview")) != 1 || len(selected(sections[:1], "preview")) != 1 {
		t.Fatal("short book selection")
	}
}

func TestAnchorFileBodyBlockAndStaleness(t *testing.T) {
	ctx := t.Context()
	e, _, id := m5Setup(t)
	a, err := e.Meta.GetAnchor(ctx, id)
	check(t, err)
	data, err := os.ReadFile(filepath.Join(e.Lib.Root, "build", "anchors", a.BookID+".jsonl"))
	check(t, err)
	var saved model.Anchor
	check(t, json.Unmarshal(data, &saved))
	if saved.AnchorID != id || saved.Prefix == "" || saved.Prefix != a.Prefix || saved.Suffix != a.Suffix || saved.NormOffsetHint != a.NormOffsetHint {
		t.Fatalf("anchor %+v vs %+v", saved, a)
	}
	blocks, err := e.Meta.ListSectionBlocks(ctx, a.SectionID)
	check(t, err)
	if blocks[0].Kind != model.BlockHeading || e.firstBlockID(ctx, a.SectionID) != a.BlockID {
		t.Fatalf("blocks %+v", blocks)
	}
	cards, err := e.readCards(ctx)
	check(t, err)
	cards[0].Summary += " changed"
	raw, err := json.Marshal(cards[0])
	check(t, err)
	check(t, writeAtomic(e.Lib.CardsPath(a.BookID), raw))
	report, err := e.Lint(ctx, LintOptions{})
	check(t, err)
	stale := map[string]bool{}
	for _, issue := range report.Issues {
		if issue.Kind == "stale_page" && issue.Severity == "warning" && issue.Line == 1 {
			stale[issue.File] = true
		}
	}
	if len(stale) != 3 {
		t.Fatalf("want source, topic, concept: %+v", report)
	}
}

func TestInlineAliasStableID(t *testing.T) {
	e, _, _ := m5Setup(t)
	server := httptest.NewServer(&mockAPI{t: t})
	defer server.Close()
	e.Lib.Config.Embedding.Provider = "local"
	e.Provider = &llm.CompositeProvider{UseLocal: true, Local: llm.NewLocalEmbedder(512), Chat: llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: server.URL})}
	b := e.newBuild(BuildOptions{})
	for _, summary := range []string{"作者西缅查理（Charles Simeon）", "Charles Simeon (西缅查理)"} {
		check(t, e.Meta.ReplaceConcepts(t.Context(), []model.Concept{{ConceptID: "c_prior", Canonical: "西缅查理"}}))
		cards := []model.SectionCard{{Summary: summary, Mentions: []model.Mention{{Surface: "Charles Simeon"}, {Surface: "西缅查理"}}}}
		concepts, _, err := b.mergeConcepts(t.Context(), cards)
		check(t, err)
		lookup := conceptLookup(concepts)
		if len(concepts) != 1 || lookup["Charles Simeon"] != "c_prior" || lookup["西缅查理"] != "c_prior" {
			t.Fatal(concepts)
		}
	}
}

func TestPreviewIndexLinks(t *testing.T) {
	ctx := t.Context()
	e, _, _ := m5Setup(t)
	cards, err := e.readCards(ctx)
	check(t, err)
	var concepts []model.Concept
	vectors := map[string][]float32{}
	var inputs []model.SectionCard
	for i := range 7 {
		name := fmt.Sprintf("Name%d", i)
		id := shortID("c", name)
		concepts = append(concepts, model.Concept{ConceptID: id, Canonical: name, Kind: "concept"})
		vectors[id] = make([]float32, 7)
		vectors[id][i] = 1
		card := cards[0]
		card.Mentions = []model.Mention{{Surface: name}}
		inputs = append(inputs, card)
	}
	b := e.newBuild(BuildOptions{Mode: "preview"})
	tree, err := b.createMap(ctx, inputs, concepts, vectors)
	check(t, err)
	check(t, b.compile(ctx, inputs, tree, ""))
	index, err := ReadWikiPage(e.Lib, "index")
	check(t, err)
	if len(index.WikiLinks) != 8 || strings.Count(index.Body, "- ") != 7 {
		t.Fatal(index.Body)
	}
	for _, slug := range index.WikiLinks {
		_, err := ReadWikiPage(e.Lib, slug)
		check(t, err)
	}
}

type captureEmbedding struct {
	llm.ModelProvider
	input string
}

func (p *captureEmbedding) Embed(_ context.Context, inputs []string) ([][]float32, error) {
	p.input = inputs[0]
	return [][]float32{{1}}, nil
}

func TestFreeEmbeddingBound(t *testing.T) {
	e, _, _ := m5Setup(t)
	provider := &captureEmbedding{}
	e.Provider = provider
	e.Lib.Config.Embedding.Model = "text-embedding-3-small"
	for _, name := range []string{"local", "none"} {
		e.Lib.Config.Embedding.Provider = name
		b := e.newBuild(BuildOptions{BudgetUSD: 1e-10})
		_, err := b.embed(t.Context(), []string{strings.Repeat("中", 4001)})
		check(t, err)
		if provider.input != strings.Repeat("中", 4001) || b.ledger.Spent() != 0 {
			t.Fatal(name)
		}
		_, err = b.embed(t.Context(), []string{strings.Repeat("中", 32001)})
		check(t, err)
		if provider.input != strings.Repeat("中", 32000) || b.ledger.Spent() != 0 {
			t.Fatal(name)
		}
	}
}

func TestAllCardsPageHash(t *testing.T) {
	e, _, _ := m5Setup(t)
	ctx := t.Context()
	e.Lib.WikiRules.MaxCardsPerPage = 1
	cards, err := e.readCards(ctx)
	check(t, err)
	other := cards[0]
	other.CardID = "other"
	other.Summary = "beyond max_cards_per_page"
	cards = append(cards, other)
	tree, err := e.LoadMap(ctx)
	check(t, err)
	b := e.newBuild(BuildOptions{})
	check(t, b.compile(ctx, cards, tree, ""))
	if b.result.PagesWritten == 0 {
		t.Fatal("adding a card beyond max_cards_per_page must trigger page update")
	}
}

func TestStructuralClaimLines(t *testing.T) {
	for _, s := range []string{
		"### " + strings.Repeat("小标题", 10),
		"---",
		"简短引言",
		strings.Repeat("引言", 15) + "：",
		"| :------------- | ---------------: |",
		"以下直接引用原文，均属原文明示；每段前仅作简短导引，不作外部补白。",
		"本库直接论及传福音的来源目前只有 [[b_312217938092|传福音与神的主权]] 一部，以下界定均据该书原文。",
		"- **名称**：圣灵。**出处**：本页全部材料出自 [[b_312217938092|传福音与神的主权]]。",
	} {
		if lintIsClaimLine(s) {
			t.Fatal(s)
		}
	}
	if !lintIsClaimLine("作者明确主张神在恩典中的主权不仅不妨碍传福音，反而是传福音唯一真正的支持力与原动力。") {
		t.Fatal("genuine uncited claim must still be flagged")
	}
}

func TestWikiQualityHelpers(t *testing.T) {
	if got := unescapeWikiLinks(`参见 \[[b_123|书名]] 与 \[[c_456|概念\]]`); got != "参见 [[b_123|书名]] 与 [[c_456|概念]]" {
		t.Fatalf("unescapeWikiLinks: %q", got)
	}
	for _, noisy := range []string{"", "123", "a", "弗1︰11", "罗10:17", "罗十17", "林后五14", "第3章", "第一章"} {
		if !isNoisyConceptSurface(noisy) {
			t.Fatalf("expected noisy: %q", noisy)
		}
	}
	for _, valid := range []string{"神", "恩典", "圣经", "AI", "二律背反", "个人主义"} {
		if isNoisyConceptSurface(valid) {
			t.Fatalf("expected valid: %q", valid)
		}
	}
	c := model.Concept{ConceptID: "c_holy", Canonical: "圣灵", Aliases: []string{"Holy Spirit"}}
	shell := model.Concept{ConceptID: "c_shell", Canonical: "空壳词"}
	cards := []model.SectionCard{{
		CardID: "card1",
		Claims: []model.Claim{
			{Proposition: "圣灵在信徒心中动工。", EvidenceQuote: "圣灵引导人悔改"},
			{Proposition: "另一条无关论断。", EvidenceQuote: "完全不提那个词"},
		},
	}}
	if n := conceptDirectEvidenceCount(c, cards); n != 1 {
		t.Fatalf("direct count = %d", n)
	}
	if n := conceptDirectEvidenceCount(shell, cards); n != 0 {
		t.Fatalf("shell count = %d", n)
	}
	scoped := scopeCardsForConcept(c, cards)
	if len(scoped) != 1 || len(scoped[0].Claims) != 1 || scoped[0].Claims[0].Proposition != "圣灵在信徒心中动工。" {
		t.Fatalf("scoped = %+v", scoped)
	}
}

func TestPageCardsDirectEvidenceRecallAndLockedQuerySave(t *testing.T) {
	ctx := t.Context()
	e, _, _ := m5Setup(t)
	gospel := model.Concept{ConceptID: "c_gospel", Canonical: "福音", TopicID: "t_main"}
	cardNoMention := model.SectionCard{
		CardID: "card_nomention",
		BookID: "b1",
		Claims: []model.Claim{{Proposition: "福音的信息就是基督并他钉十字架。", EvidenceQuote: "基督并他钉十字架的福音"}},
	}
	groups := pageCards([]model.SectionCard{cardNoMention}, []model.Concept{gospel})
	if len(groups["c_gospel"]) != 1 || len(groups["t_main"]) != 1 {
		t.Fatalf("expected direct-evidence recall into concept and topic groups, got %+v", groups)
	}

	// Save a query page, lock it, then verify saveQueryPage refuses overwrite.
	var res QueryResult
	check(t, e.saveQueryPage(ctx, QueryOptions{SaveSlug: "q_locked_test", PageType: "question"}, "测试问题", "## 回答\n\n初始回答。\n", &res))
	p, err := ReadWikiPage(e.Lib, "q_locked_test")
	check(t, err)
	lockedRaw := strings.Replace(p.RawMarkdown, "locked: false", "locked: true", 1)
	check(t, writeAtomic(filepath.Join(e.Lib.WikiDir(), p.RelPath), []byte(lockedRaw)))
	if err := e.saveQueryPage(ctx, QueryOptions{SaveSlug: "q_locked_test", PageType: "question"}, "测试问题", "## 回答\n\n覆盖尝试。\n", &res); err == nil {
		t.Fatal("expected saveQueryPage to refuse overwriting locked page")
	}
}
