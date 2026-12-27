package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
)

func taxAIRoot(t *testing.T) string {
	t.Helper()
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	root := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	return root
}

type taxAIProv struct {
	mu         sync.Mutex
	chatTextFn func(llm.ChatRequest) (string, error)
	chatJSONFn func(llm.ChatRequest) (string, error)
	textReqs   []llm.ChatRequest
	jsonReqs   []llm.ChatRequest
}

func (p *taxAIProv) record(mu *sync.Mutex, dst *[]llm.ChatRequest, req llm.ChatRequest) {
	mu.Lock()
	*dst = append(*dst, req)
	mu.Unlock()
}

func (p *taxAIProv) ChatText(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	p.record(&p.mu, &p.textReqs, req)
	if p.chatTextFn != nil {
		content, err := p.chatTextFn(req)
		if err != nil {
			return nil, err
		}
		return &llm.ChatResponse{Content: content, CostUSD: 0.001}, nil
	}
	return &llm.ChatResponse{Content: "## 概述\n\n测试正文。\n", CostUSD: 0.001}, nil
}

func (p *taxAIProv) ChatJSON(_ context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	p.record(&p.mu, &p.jsonReqs, req)
	content := `{"merges":[]}`
	if len(req.Messages) > 0 {
		sys := req.Messages[0].Content
		switch {
		case strings.Contains(sys, "Extract 3-6 concise domain"):
			content = `{"terms":[]}`
		case strings.Contains(sys, `JSON: {"candidates":`):
			content = `{"candidates":[]}`
		case strings.Contains(sys, `JSON: {"decisions":`):
			content = `{"decisions":[]}`
		case strings.Contains(sys, `JSON: {"assignments":`):
			content = `{"assignments":[]}`
		case strings.Contains(sys, `JSON: {"groups":`):
			content = `{"groups":[]}`
		case strings.Contains(sys, "S3"):
			content = `{"title":"主题","intro":"导语"}`
		}
	}
	if p.chatJSONFn != nil {
		var err error
		content, err = p.chatJSONFn(req)
		if err != nil {
			return nil, err
		}
	}
	if target != nil {
		if err := json.Unmarshal([]byte(content), target); err != nil {
			return nil, err
		}
	}
	return &llm.ChatResponse{Content: content, CostUSD: 0.001}, nil
}

func (p *taxAIProv) EstimateCost(string, int, int) float64 { return 0 }

func taxAISetup(t *testing.T, prov llm.ModelProvider) (*Engine, *service.Service, *llm.BudgetTracker) {
	t.Helper()
	root := taxAIRoot(t)
	budget := llm.NewBudgetTracker(10)
	var opts []service.Option
	if prov != nil {
		opts = append(opts, service.WithProvider(prov))
	}
	svc, err := service.Open(root, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	taxAI := NewEngine(svc.Lib, svc.Meta, svc.Lexical, prov, budget)
	return taxAI, svc, budget
}

func taxAIAddBook(t *testing.T, svc *service.Service, title, text string, tags []string, profile string) *service.AddResult {
	t.Helper()
	path := filepath.Join(t.TempDir(), title+".md")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := svc.AddBook(t.Context(), path, service.AddOptions{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	if len(tags) > 0 || profile != "" {
		if err := svc.SetBookClassification(t.Context(), res.BookID, model.BookClassification{Tags: tags, Profile: profile}); err != nil {
			t.Fatal(err)
		}
	}
	return res
}

func TestTaxonomyAIS1ProfilePromptContextAndClassification(t *testing.T) {
	ctx := t.Context()
	prov := &taxAIProv{
		chatJSONFn: func(req llm.ChatRequest) (string, error) {
			return `{"summary":"灯塔象征希望","mentions":[{"surface":"灯塔","kind":"concept"}],"claims":[{"proposition":"灯塔不会熄灭","proposer":"author","author_stance":"endorse","modality":"certain","evidence_quote":"灯塔不会熄灭"}]}`, nil
		},
	}
	e, _, _ := taxAISetup(t, prov)
	if got := s1PromptFile(e.Lib.Prompts, model.ProfileFiction); got != "s1_card_fiction.md" {
		t.Fatalf("fiction prompt = %q", got)
	}
	if got := s1PromptFile(e.Lib.Prompts, model.ProfileAcademic); got != "s1_card_academic.md" {
		t.Fatalf("academic prompt = %q", got)
	}
	if got := s1PromptFile(e.Lib.Prompts, model.ProfileReference); got != "s1_card_reference.md" {
		t.Fatalf("reference prompt = %q", got)
	}
	for _, p := range []string{model.ProfileNonfiction, model.ProfilePrimarySource, "unknown"} {
		if got := s1PromptFile(e.Lib.Prompts, p); got != "s1_card.md" {
			t.Fatalf("fallback prompt for %q = %q", p, got)
		}
	}

	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b_novel", Title: "雾中灯塔", Profile: model.ProfileFiction, Tags: []string{"小说", "叙事"}},
		Revision: model.Revision{RevisionID: "r1"},
		Sections: []model.Section{{SectionID: "s1", RevisionID: "r1", Title: "灯塔", HeadingPath: []string{"第一章"}}},
		Blocks:   []model.Block{{BlockID: "blk1", BookID: "b_novel", RevisionID: "r1", SectionID: "s1", Kind: model.BlockParagraph, RawText: "“你听见了吗？”她低声说。灯塔不会熄灭。", NormText: "“你听见了吗？”她低声说。灯塔不会熄灭。"}},
	}
	task := sectionTask{doc: doc, sec: doc.Sections[0], text: doc.Blocks[0].RawText}
	gotInput := task.input()
	if !strings.HasPrefix(gotInput, "[雾中灯塔 | 分类: 小说, 叙事 | 体裁: fiction | 第一章]\n") {
		t.Fatalf("context input = %q", gotInput)
	}
	b := e.newBuild(BuildOptions{Mode: "full"})
	if _, _, err := b.extractOne(ctx, task); err != nil {
		t.Fatal(err)
	}
	if len(prov.jsonReqs) == 0 {
		t.Fatal("expected S1 request")
	}
	system := prov.jsonReqs[len(prov.jsonReqs)-1].Messages[0].Content
	user := prov.jsonReqs[len(prov.jsonReqs)-1].Messages[1].Content
	if !strings.Contains(system, "文学/叙事分面") || !strings.Contains(system, "S1") {
		t.Fatalf("fiction prompt not selected: %q", system)
	}
	if !strings.Contains(user, "分类: 小说, 叙事") || !strings.Contains(user, "体裁: fiction") {
		t.Fatalf("user context missing facets: %q", user)
	}
	// Empty tags/genre omits facet fields gracefully.
	bare := sectionTask{doc: &model.CanonicalDocument{Book: model.Book{Title: "素书"}, Sections: doc.Sections}, sec: doc.Sections[0], text: "x"}
	if got := bare.input(); got != "[素书 | 第一章]\nx" {
		t.Fatalf("bare input = %q", got)
	}

	// SuggestBookClassification: grounded tags, heuristic profile, no docs mutation.
	origTags := slices.Clone(doc.Book.Tags)
	profileDoc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b_novel", Title: "雾中灯塔"},
		Revision: model.Revision{RevisionID: "r1"},
		Blocks: []model.Block{
			{RawText: "“你听见了吗？”她低声说。灯塔在雾中摇曳。“我听见了。”他说，仿佛在回答远方。", NormText: "“你听见了吗？”她低声说。灯塔在雾中摇曳。“我听见了。”他说，仿佛在回答远方。"},
			{RawText: "“灯塔不会熄灭。”她在雾中回望。“那我们呢？”他问。", NormText: "“灯塔不会熄灭。”她在雾中回望。“那我们呢？”他问。"},
		},
	}
	cards := []model.SectionCard{
		{CardID: "c1", Mentions: []model.Mention{{Surface: "灯塔", Kind: "concept"}, {Surface: "雾", Kind: "concept"}}},
		{CardID: "c2", Mentions: []model.Mention{{Surface: "灯塔", Kind: "concept"}, {Surface: "雾", Kind: "concept"}, {Surface: "幻觉词", Kind: "concept"}}},
	}
	tags, profile := SuggestBookClassification(profileDoc, cards)
	if profile != model.ProfileFiction {
		t.Fatalf("suggested profile = %q", profile)
	}
	if !slices.Contains(tags, "灯塔") || !slices.Contains(tags, "雾") || slices.Contains(tags, "幻觉词") {
		t.Fatalf("suggested tags = %v", tags)
	}
	if !slices.Equal(doc.Book.Tags, origTags) {
		t.Fatalf("SuggestBookClassification mutated book tags: %v", doc.Book.Tags)
	}

	academicDoc := &model.CanonicalDocument{
		Book: model.Book{BookID: "b_academic", Title: "实证研究"},
		Blocks: []model.Block{
			{RawText: "本文提出研究假设并说明研究方法、实证策略、样本与实验设计、文献综述框架。"},
			{RawText: "数据显著支持理论框架。"},
		},
		Footnotes: []model.Block{{RawText: "注一"}, {RawText: "注二"}, {RawText: "注三"}},
	}
	if _, p := SuggestBookClassification(academicDoc, nil); p != model.ProfileAcademic {
		t.Fatalf("academic profile = %q", p)
	}
	referenceDoc := &model.CanonicalDocument{
		Book: model.Book{BookID: "b_ref", Title: "手册"},
		Blocks: []model.Block{
			{Kind: model.BlockEntry, RawText: "定义：术语的定义与约束参数说明。"},
			{Kind: model.BlockEntry, RawText: "接口：返回值、默认值与配置项规范。"},
			{Kind: model.BlockEntry, RawText: "参数：接口约束与默认值。"},
		},
	}
	if _, p := SuggestBookClassification(referenceDoc, nil); p != model.ProfileReference {
		t.Fatalf("reference profile = %q", p)
	}
}

func TestTaxonomyAIS2CrossDomainSplitAndMerge(t *testing.T) {
	ctx := t.Context()
	prov := &taxAIProv{
		chatJSONFn: func(req llm.ChatRequest) (string, error) {
			sys := req.Messages[0].Content
			if strings.Contains(sys, `JSON: {"decisions":`) {
				if strings.Contains(req.Messages[1].Content, "哲学") && strings.Contains(req.Messages[1].Content, "信仰") {
					return `{"decisions":[{"surface":"Grace","sense_groups":[["信仰"],["哲学"]]}]}`, nil
				}
				return `{"decisions":[{"surface":"Grace","sense_groups":[["信仰","历史"]]}]}`, nil
			}
			if strings.Contains(sys, `JSON: {"candidates":`) {
				return `{"candidates":[]}`, nil
			}
			return `{"merges":[]}`, nil
		},
	}
	e, svc, _ := taxAISetup(t, prov)
	faith := taxAIAddBook(t, svc, "信仰之书", "# 信仰之书\n\n神的恩典是礼物。\n", []string{"信仰"}, "nonfiction")
	phil := taxAIAddBook(t, svc, "哲学之书", "# 哲学之书\n\n哲学讨论优雅范畴。\n", []string{"哲学"}, "nonfiction")
	history := taxAIAddBook(t, svc, "历史之书", "# 历史之书\n\n恩典在近代历史中的变迁。\n", []string{"历史/近代史"}, "nonfiction")

	// Cross-domain same-name concepts with distinct senses split into qualified senses.
	cards := []model.SectionCard{
		{CardID: "card_faith", BookID: faith.BookID, Summary: "恩典是神赐给信仰者的礼物。", Mentions: []model.Mention{{Surface: "Grace", Kind: "concept"}}, Claims: []model.Claim{{Proposition: "恩典是礼物", AuthorStance: model.StanceEndorse}}},
		{CardID: "card_phil", BookID: phil.BookID, Summary: "哲学语境中的优雅与伦理范畴。", Mentions: []model.Mention{{Surface: "Grace", Kind: "concept"}}, Claims: []model.Claim{{Proposition: "优雅是伦理范畴", AuthorStance: model.StanceEndorse}}},
	}
	b := e.newBuild(BuildOptions{Mode: "full"})
	concepts, err := b.mergeConcepts(ctx, cards)
	if err != nil {
		t.Fatal(err)
	}
	if len(concepts) != 2 {
		t.Fatalf("expected 2 domain-qualified concepts, got %+v", concepts)
	}
	lookup := conceptLookup(concepts)
	faithSense, philSense := lookup["Grace（领域：信仰）"], lookup["Grace（领域：哲学）"]
	if faithSense == "" || philSense == "" || faithSense == philSense {
		t.Fatalf("expected separate qualified senses, got %+v", lookup)
	}
	if lookup["Grace"] != "" {
		t.Fatalf("raw ambiguous surface must not map to one sense: %+v", lookup)
	}
	if b.surfaceSplits[faith.BookID]["Grace"] != "Grace（领域：信仰）" || b.surfaceSplits[phil.BookID]["Grace"] != "Grace（领域：哲学）" {
		t.Fatalf("surface splits = %+v", b.surfaceSplits)
	}

	// Cross-domain mentions where LLM judges shared sense merge normally into one node.
	sameCards := []model.SectionCard{
		{CardID: "card_faith2", BookID: faith.BookID, Summary: "神的恩典塑造信仰共同体。", Mentions: []model.Mention{{Surface: "Grace", Kind: "concept"}}},
		{CardID: "card_history", BookID: history.BookID, Summary: "恩典概念在历史中的延续。", Mentions: []model.Mention{{Surface: "Grace", Kind: "concept"}}},
	}
	concepts, err = b.mergeConcepts(ctx, sameCards)
	if err != nil {
		t.Fatal(err)
	}
	if len(concepts) != 1 || concepts[0].Canonical != "Grace" {
		t.Fatalf("expected shared-sense cross-tag concepts to merge normally, got %+v", concepts)
	}

	// Overlapping hierarchical tags ([历史/近代史] vs [历史]) keep normal merge recall with 0 domain-split LLM calls.
	beforeCalls := len(prov.jsonReqs)
	overlapCards := []model.SectionCard{
		{CardID: "card_h1", BookID: history.BookID, Summary: "近代历史中的恩典叙事。", Mentions: []model.Mention{{Surface: "Agape", Kind: "concept"}}},
		{CardID: "card_h2", BookID: fastBookID(t, svc, "另一历史书", "历史"), Summary: "哲学语境下的恩典叙事。", Mentions: []model.Mention{{Surface: "Agape", Kind: "concept"}}},
	}
	concepts, err = b.mergeConcepts(ctx, overlapCards)
	if err != nil {
		t.Fatal(err)
	}
	if len(concepts) != 1 || concepts[0].Canonical != "Agape" {
		t.Fatalf("expected overlapping tag domains to merge normally, got %+v", concepts)
	}
	if len(prov.jsonReqs) != beforeCalls {
		t.Fatalf("expected 0 LLM calls when only 1 concept root and no disjoint domain split, got %d -> %d", beforeCalls, len(prov.jsonReqs))
	}
}

func fastBookID(t *testing.T, svc *service.Service, title string, tags ...string) string {
	t.Helper()
	return taxAIAddBook(t, svc, title, "# "+title+"\n\n内容。\n", tags, "").BookID
}

func TestTaxonomyAIS3MapTagDistribution(t *testing.T) {
	ctx := t.Context()
	prov := &taxAIProv{}
	e, svc, _ := taxAISetup(t, prov)
	faith := taxAIAddBook(t, svc, "信仰之书", "# 信仰之书\n\n神的恩典是礼物。\n", []string{"信仰"}, "")
	phil := taxAIAddBook(t, svc, "哲学之书", "# 哲学之书\n\n哲学讨论存在。\n", []string{"哲学"}, "")
	cards := []model.SectionCard{
		{CardID: "card1", BookID: faith.BookID, Summary: "恩典是礼物", Mentions: []model.Mention{{Surface: "恩典", Kind: "concept"}}},
		{CardID: "card2", BookID: phil.BookID, Summary: "哲学讨论存在", Mentions: []model.Mention{{Surface: "存在", Kind: "concept"}}},
	}
	concepts := []model.Concept{
		{ConceptID: "c_grace_tax", Canonical: "恩典", Kind: "concept"},
		{ConceptID: "c_exist_tax", Canonical: "存在", Kind: "concept"},
	}
	b := e.newBuild(BuildOptions{Mode: "full"})
	tree, err := b.createMap(ctx, cards, concepts)
	if err != nil {
		t.Fatal(err)
	}
	if got := tree.ConceptTagCounts["c_grace_tax"]["信仰"]; got != 1 {
		t.Fatalf("concept tag counts for grace = %+v", tree.ConceptTagCounts)
	}
	if got := tree.ConceptTagCounts["c_exist_tax"]["哲学"]; got != 1 {
		t.Fatalf("concept tag counts for exist = %+v", tree.ConceptTagCounts)
	}
	if got := tree.ConceptTagCounts["c_grace_tax"]["哲学"]; got != 0 {
		t.Fatalf("grace concept leaked 哲学 tag: %+v", tree.ConceptTagCounts)
	}
	sawGraceTopic, sawExistTopic := false, false
	for _, topic := range tree.Topics {
		if slices.Contains(topic.ConceptIDs, "c_grace_tax") {
			sawGraceTopic = true
			if topic.TagCounts["信仰"] != 1 || topic.TagCounts["哲学"] != 0 {
				t.Fatalf("grace topic tag counts = %+v", topic.TagCounts)
			}
		}
		if slices.Contains(topic.ConceptIDs, "c_exist_tax") {
			sawExistTopic = true
			if topic.TagCounts["哲学"] != 1 || topic.TagCounts["信仰"] != 0 {
				t.Fatalf("exist topic tag counts = %+v", topic.TagCounts)
			}
		}
	}
	if !sawGraceTopic || !sawExistTopic {
		t.Fatalf("topics missing concepts: %+v", tree.Topics)
	}
	raw, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"tag_counts"`) || !strings.Contains(string(raw), `"concept_tag_counts"`) {
		t.Fatalf("map json missing tag fields: %s", raw)
	}
}

func TestTaxonomyAIS3S4BalancedQuotaAndSourceLabels(t *testing.T) {
	ctx := t.Context()
	e, _, _ := m5Setup(t)
	e.Lib.Config.Build.MaxAutoConceptPages = 4
	e.Lib.WikiRules.PinnedPages = []string{"c_pin_tax"}
	baseCards, err := e.readCards(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var concepts []model.Concept
	var cards []model.SectionCard
	mkCard := func(id, mention string, claims int) model.SectionCard {
		c := baseCards[0]
		c.CardID = id
		c.BookID = "b_tax_quota"
		c.Summary = mention
		c.Mentions = []model.Mention{{Surface: mention, Kind: "concept"}}
		c.Claims = nil
		for i := 0; i < claims; i++ {
			c.Claims = append(c.Claims, model.Claim{Proposition: mention + " 命题", AuthorStance: model.StanceEndorse})
		}
		return c
	}
	for i := 1; i <= 5; i++ {
		name := fmt.Sprintf("ConceptA%d", i)
		id := shortID("c", name)
		if i == 5 {
			id = "c_pin_tax"
		}
		concepts = append(concepts, model.Concept{ConceptID: id, Canonical: name, Kind: "concept", TopicID: "t_faith"})
		cards = append(cards, mkCard("card_a"+name, name, 5))
	}
	for i := 1; i <= 3; i++ {
		name := fmt.Sprintf("ConceptB%d", i)
		concepts = append(concepts, model.Concept{ConceptID: shortID("c", name), Canonical: name, Kind: "concept", TopicID: "t_phil"})
		cards = append(cards, mkCard("card_b"+name, name, 2))
	}
	var faithIDs, philIDs []string
	for _, c := range concepts {
		if c.TopicID == "t_faith" {
			faithIDs = append(faithIDs, c.ConceptID)
		} else {
			philIDs = append(philIDs, c.ConceptID)
		}
	}
	tree := &MapTree{
		Concepts: concepts,
		Topics: []TopicCluster{
			{TopicID: "t_faith", Title: "信仰", Intro: "信仰主题", ConceptIDs: faithIDs},
			{TopicID: "t_phil", Title: "哲学", Intro: "哲学主题", ConceptIDs: philIDs},
		},
	}
	b := e.newBuild(BuildOptions{Mode: "full"})
	specs, err := b.pages(ctx, cards, tree, "")
	if err != nil {
		t.Fatal(err)
	}
	autoByTopic := map[string]int{}
	pinnedSeen := false
	conceptPages := 0
	for _, s := range specs {
		if s.fm.PageType != "concept" {
			continue
		}
		conceptPages++
		if s.fm.Slug == "c_pin_tax" {
			pinnedSeen = true
			continue
		}
		autoByTopic[s.fm.Topic]++
	}
	if !pinnedSeen || conceptPages != 5 {
		t.Fatalf("expected 4 auto + 1 pinned concept pages, got %d pinned=%v", conceptPages, pinnedSeen)
	}
	if autoByTopic["t_faith"] != 2 || autoByTopic["t_phil"] != 2 {
		t.Fatalf("quota not balanced across topics: %+v", autoByTopic)
	}

	// S4 source labels: two books from different domains on one concept page.
	prov := &taxAIProv{}
	e2, svc2, _ := taxAISetup(t, prov)
	faith := taxAIAddBook(t, svc2, "信仰之书", "# 信仰之书\n\n神的恩典是礼物。\n", []string{"信仰"}, "nonfiction")
	phil := taxAIAddBook(t, svc2, "哲学之书", "# 哲学之书\n\n哲学讨论存在。\n", []string{"哲学"}, "nonfiction")
	cards2 := []model.SectionCard{
		{CardID: "card_f", BookID: faith.BookID, Summary: "恩典是礼物", Mentions: []model.Mention{{Surface: "恩典", Kind: "concept"}}},
		{CardID: "card_p", BookID: phil.BookID, Summary: "哲学讨论存在", Mentions: []model.Mention{{Surface: "存在", Kind: "concept"}}},
	}
	var capturedSystem, capturedUser string
	prov.chatTextFn = func(req llm.ChatRequest) (string, error) {
		if len(req.Messages) > 0 {
			capturedSystem = req.Messages[0].Content
		}
		if len(req.Messages) > 1 {
			capturedUser = req.Messages[1].Content
		}
		return "## 概述\n\n跨学科对比正文。\n", nil
	}
	b2 := e2.newBuild(BuildOptions{Mode: "full"})
	concept := model.Concept{ConceptID: "c_grace_label", Canonical: "恩典", Kind: "concept"}
	spec := pageSpec{fm: model.WikiFrontmatter{Slug: "c_grace_label", PageType: "concept", Title: "恩典"}, cards: cards2, concept: &concept}
	if err := b2.compilePage(ctx, spec, svc2.Lib.PageTypes["concept"], nil, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(capturedUser, "[来源书目: 《信仰之书》 | 分类: 信仰 | 体裁: nonfiction]") {
		t.Fatalf("S4 prompt missing faith source label: %s", capturedUser)
	}
	if !strings.Contains(capturedUser, "[来源书目: 《哲学之书》 | 分类: 哲学 | 体裁: nonfiction]") {
		t.Fatalf("S4 prompt missing philosophy source label: %s", capturedUser)
	}
	if !strings.Contains(capturedSystem, "跨领域/多学科视角") || !strings.Contains(capturedSystem, "禁止混为一谈") {
		t.Fatalf("S4 prompt missing cross-domain instruction: %s", capturedSystem)
	}
}

type taxAIMockAPI struct {
	t          *testing.T
	mu         sync.Mutex
	s1Inputs   []string
	s1Prompts  []string
	queryInput string
	queryAll   []string
}

func (m *taxAIMockAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Messages []llm.Message
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.t.Error(err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	if len(req.Messages) != 2 {
		m.t.Errorf("unexpected messages: %v", req.Messages)
		return
	}
	prompt, input := req.Messages[0].Content, req.Messages[1].Content
	var content string
	switch {
	case strings.Contains(prompt, "Extract 3-6 concise domain"):
		content = `{"terms":["恩典","哲学"]}`
	case strings.Contains(prompt, "Query") || strings.Contains(prompt, "Answer the reader's question"):
		m.mu.Lock()
		m.queryInput = input
		m.queryAll = append(m.queryAll, input)
		m.mu.Unlock()
		id := regexp.MustCompile(`a_[0-9a-f]{8,64}`).FindString(input)
		if id != "" {
			content = fmt.Sprintf("## 回答\n\n这是范围内回答 [^%s] 与伪造 [^a_deadbeef00001111]。", id)
		} else {
			content = "## 回答\n\n当前筛选范围内暂无直接证据。"
		}
	case strings.Contains(prompt, "S1"):
		m.mu.Lock()
		m.s1Inputs = append(m.s1Inputs, input)
		m.s1Prompts = append(m.s1Prompts, prompt)
		m.mu.Unlock()
		if strings.Contains(input, "哲学追问") {
			content = `{"summary":"哲学语境中的优雅范畴","mentions":[{"surface":"Grace","kind":"concept"}],"claims":[{"proposition":"哲学追问存在的意义","proposer":"author","author_stance":"endorse","modality":"certain","evidence_quote":"哲学追问存在的意义"}]}`
		} else {
			content = `{"summary":"神的恩典是礼物","mentions":[{"surface":"Grace","kind":"concept"}],"claims":[{"proposition":"恩典是神的礼物","proposer":"author","author_stance":"endorse","modality":"certain","evidence_quote":"恩典是神的礼物"}]}`
		}
	case strings.Contains(prompt, "S2"):
		if strings.Contains(prompt, `JSON: {"decisions":`) {
			content = `{"decisions":[{"surface":"Grace","sense_groups":[["信仰"],["哲学"]]}]}`
		} else if strings.Contains(prompt, `JSON: {"candidates":`) {
			content = `{"candidates":[]}`
		} else {
			content = `{"merges":[]}`
		}
	case strings.Contains(prompt, "S3"):
		if strings.Contains(prompt, `JSON: {"assignments":`) {
			content = `{"assignments":[]}`
		} else if strings.Contains(prompt, `JSON: {"groups":`) {
			content = `{"groups":[]}`
		} else {
			content = `{"title":"主题","intro":"导语"}`
		}
	case strings.Contains(prompt, "S4"):
		content = "## 概述\n\n这是基于证据的编译正文。\n"
	default:
		m.t.Errorf("unexpected prompt: %s", prompt)
		return
	}
	_ = enc.Encode(map[string]any{
		"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		"usage":   map[string]int{"prompt_tokens": 100, "completion_tokens": 40},
	})
}

func taxAIMockSetup(t *testing.T) (*Engine, *service.Service, *taxAIMockAPI, *service.AddResult, *service.AddResult) {
	t.Helper()
	api := &taxAIMockAPI{t: t}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	root := taxAIRoot(t)
	budget := llm.NewBudgetTracker(10)
	provider := llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: server.URL, Budget: budget})
	svc, err := service.Open(root, service.WithProvider(provider))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	faith := taxAIAddBook(t, svc, "信仰之书", "# 信仰之书\n\n神的恩典是礼物，恩典是神的礼物。\n", []string{"信仰"}, "nonfiction")
	phil := taxAIAddBook(t, svc, "哲学之书", "# 哲学之书\n\n哲学追问存在的意义，优雅是伦理范畴。\n", []string{"哲学"}, "nonfiction")
	eng := NewEngine(svc.Lib, svc.Meta, svc.Lexical, provider, budget)
	return eng, svc, api, faith, phil
}

func TestTaxonomyAIScopeBuildLimitsS1AndS4(t *testing.T) {
	ctx := t.Context()
	eng, svc, api, faith, phil := taxAIMockSetup(t)
	res, err := eng.RunBuild(ctx, BuildOptions{Mode: "full", Concurrency: 1, Scope: model.Scope{TagsAll: []string{"信仰"}}})
	if err != nil {
		t.Fatal(err)
	}
	if res.CardsCreated == 0 {
		t.Fatal("expected scoped build to create cards")
	}
	faithCards, err := loadCards(svc.Lib.CardsPath(faith.BookID))
	if err != nil || len(faithCards) == 0 {
		t.Fatalf("faith cards: %v (%d)", err, len(faithCards))
	}
	philCards, err := loadCards(svc.Lib.CardsPath(phil.BookID))
	if err != nil || len(philCards) != 0 {
		t.Fatalf("out-of-scope cards should not be extracted: %v (%d)", err, len(philCards))
	}
	if _, err := ReadWikiPage(eng.Lib, faith.BookID); err != nil {
		t.Fatalf("scoped source page missing: %v", err)
	}
	if _, err := ReadWikiPage(eng.Lib, phil.BookID); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("out-of-scope source page should not exist: %v", err)
	}
	api.mu.Lock()
	s1Inputs := append([]string(nil), api.s1Inputs...)
	api.mu.Unlock()
	if len(s1Inputs) == 0 {
		t.Fatal("expected S1 call")
	}
	joined := strings.Join(s1Inputs, "\n---\n")
	if !strings.Contains(joined, "分类: 信仰") || !strings.Contains(joined, "体裁: nonfiction") {
		t.Fatalf("S1 input missing facet context: %s", joined)
	}
	if strings.Contains(joined, "哲学之书") {
		t.Fatalf("out-of-scope book leaked into S1: %s", joined)
	}
	if _, err := eng.RunBuild(ctx, BuildOptions{Mode: "full", Concurrency: 1, Scope: model.Scope{TagsAll: []string{"不存在"}}}); err == nil {
		t.Fatal("expected empty scope build error")
	}
}

func TestTaxonomyAIScopedBuildPreservesLibraryConceptsAndPages(t *testing.T) {
	ctx := t.Context()
	prov := &taxAIProv{}
	prov.chatJSONFn = func(req llm.ChatRequest) (string, error) {
		system := req.Messages[0].Content
		switch {
		case strings.Contains(system, "S1"):
			if strings.Contains(req.Messages[1].Content, "历史之书") {
				return `{"summary":"历史是时间的叙事","mentions":[{"surface":"历史","kind":"concept"}],"claims":[{"proposition":"历史是时间的叙事","proposer":"author","author_stance":"endorse","modality":"certain","evidence_quote":"历史是时间的叙事"}]}`, nil
			}
			return `{"summary":"恩典是礼物","mentions":[{"surface":"恩典","kind":"concept"}],"claims":[{"proposition":"恩典是礼物","proposer":"author","author_stance":"endorse","modality":"certain","evidence_quote":"恩典是礼物"}]}`, nil
		case strings.Contains(system, "S3"):
			if strings.Contains(system, `JSON: {"assignments":`) {
				return `{"assignments":[]}`, nil
			}
			return `{"title":"主题","intro":"导语"}`, nil
		case strings.Contains(system, `JSON: {"decisions":`):
			return `{"decisions":[]}`, nil
		case strings.Contains(system, `JSON: {"candidates":`):
			return `{"candidates":[]}`, nil
		default:
			return `{"merges":[]}`, nil
		}
	}
	prov.chatTextFn = func(llm.ChatRequest) (string, error) {
		return "## 概述\n\n基于证据的编译正文。\n", nil
	}
	eng, svc, _ := taxAISetup(t, prov)
	faith := taxAIAddBook(t, svc, "信仰之书", "# 信仰之书\n\n神的恩典是礼物。\n", []string{"信仰"}, "nonfiction")
	history := taxAIAddBook(t, svc, "历史之书", "# 历史之书\n\n历史是时间的叙事。\n", []string{"历史"}, "nonfiction")

	if _, err := eng.RunBuild(ctx, BuildOptions{Mode: "full", Concurrency: 1, Scope: model.Scope{TagsAll: []string{"信仰"}}}); err != nil {
		t.Fatal(err)
	}
	conceptsBefore, err := svc.Meta.ListConcepts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	faithConceptID := ""
	for _, c := range conceptsBefore {
		if c.Canonical == "恩典" {
			faithConceptID = c.ConceptID
		}
	}
	if faithConceptID == "" {
		t.Fatalf("expected faith concept after first build: %+v", conceptsBefore)
	}
	faithSourcePage, err := ReadWikiPage(eng.Lib, faith.BookID)
	if err != nil {
		t.Fatalf("faith source page missing: %v", err)
	}
	faithConceptPage, err := ReadWikiPage(eng.Lib, faithConceptID)
	if err != nil {
		t.Fatalf("faith concept page missing: %v", err)
	}

	if _, err := eng.RunBuild(ctx, BuildOptions{Mode: "full", Concurrency: 1, Scope: model.Scope{TagsAll: []string{"历史"}}}); err != nil {
		t.Fatal(err)
	}
	conceptsAfter, err := svc.Meta.ListConcepts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]model.Concept{}
	for _, c := range conceptsAfter {
		byName[c.Canonical] = c
	}
	if byName["恩典"].ConceptID == "" || byName["历史"].ConceptID == "" {
		t.Fatalf("scoped build dropped library concepts: %+v", conceptsAfter)
	}
	if byName["恩典"].ConceptID != faithConceptID {
		t.Fatalf("faith concept ID changed: %s -> %s", faithConceptID, byName["恩典"].ConceptID)
	}
	tree, err := eng.LoadMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mapIDs := map[string]bool{}
	for _, c := range tree.Concepts {
		mapIDs[c.ConceptID] = true
	}
	if !mapIDs[faithConceptID] || !mapIDs[byName["历史"].ConceptID] {
		t.Fatalf("map.json dropped concepts: %+v", tree.Concepts)
	}
	if p, err := ReadWikiPage(eng.Lib, faith.BookID); err != nil || p.RawMarkdown != faithSourcePage.RawMarkdown {
		t.Fatalf("faith source page damaged: %v", err)
	}
	if p, err := ReadWikiPage(eng.Lib, faithConceptID); err != nil || p.RawMarkdown != faithConceptPage.RawMarkdown {
		t.Fatalf("faith concept page damaged: %v", err)
	}
	if _, err := ReadWikiPage(eng.Lib, history.BookID); err != nil {
		t.Fatalf("history source page missing: %v", err)
	}
}

func TestTaxonomyAIQueryScopeIsolationAndOutOfScopeHints(t *testing.T) {
	ctx := t.Context()
	eng, svc, api, faith, phil := taxAIMockSetup(t)
	if _, err := eng.RunBuild(ctx, BuildOptions{Mode: "full", Concurrency: 1}); err != nil {
		t.Fatal(err)
	}
	faithAnchors, err := svc.Meta.ListAnchorsByBook(ctx, faith.BookID)
	if err != nil || len(faithAnchors) == 0 {
		t.Fatalf("faith anchors: %v (%d)", err, len(faithAnchors))
	}
	philAnchors, err := svc.Meta.ListAnchorsByBook(ctx, phil.BookID)
	if err != nil || len(philAnchors) == 0 {
		t.Fatalf("phil anchors: %v (%d)", err, len(philAnchors))
	}
	faithAnchorIDs := map[string]bool{}
	for _, a := range faithAnchors {
		faithAnchorIDs[a.AnchorID] = true
	}
	philAnchorIDs := map[string]bool{}
	for _, a := range philAnchors {
		philAnchorIDs[a.AnchorID] = true
	}

	// In-scope query stays within scope and strips forged citations.
	res, err := eng.Query(ctx, QueryOptions{Question: "恩典是什么？", Scope: model.Scope{TagsAll: []string{"哲学"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.CitedAnchorIDs) == 0 {
		t.Fatalf("expected in-scope citation, got %+v", res)
	}
	for _, id := range res.CitedAnchorIDs {
		if !philAnchorIDs[id] {
			t.Fatalf("out-of-scope or forged citation leaked: %s (%+v)", id, res)
		}
	}
	if strings.Contains(res.Answer, "a_deadbeef00001111") {
		t.Fatalf("forged citation not quarantined: %s", res.Answer)
	}
	if len(res.OutOfScopeHints) == 0 {
		t.Fatalf("expected out-of-scope hints for sparse in-scope coverage: %+v", res)
	}
	joinedHints := strings.Join(res.OutOfScopeHints, "\n")
	if !strings.Contains(joinedHints, "当前筛选范围内未充分覆盖") || !strings.Contains(joinedHints, "信仰") || !strings.Contains(joinedHints, "另有 1 本书") {
		t.Fatalf("unexpected hints: %q", joinedHints)
	}
	api.mu.Lock()
	scopeQueryInput := api.queryInput
	api.mu.Unlock()
	if !strings.Contains(scopeQueryInput, "范围外提示") {
		t.Fatalf("query prompt missing out-of-scope section: %s", scopeQueryInput)
	}
	for id := range faithAnchorIDs {
		if strings.Contains(scopeQueryInput, id) {
			t.Fatalf("out-of-scope faith anchor %s leaked into scoped query: %s", id, scopeQueryInput)
		}
	}

	// In-scope hit query must not cite the other book.
	resFaith, err := eng.Query(ctx, QueryOptions{Question: "恩典是什么？", Scope: model.Scope{TagsAll: []string{"信仰"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range resFaith.CitedAnchorIDs {
		if !faithAnchorIDs[id] {
			t.Fatalf("out-of-scope citation leaked in faith scope: %s", id)
		}
	}
	for id := range philAnchorIDs {
		if strings.Contains(api.queryInput, id) {
			t.Fatalf("out-of-scope phil anchor %s leaked into faith scope query: %s", id, api.queryInput)
		}
	}

	// Query genuinely blank across the library: no hints.
	blank, err := eng.Query(ctx, QueryOptions{Question: "量子力学", Scope: model.Scope{TagsAll: []string{"哲学"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(blank.OutOfScopeHints) != 0 {
		t.Fatalf("unexpected hints for genuinely blank library topic: %+v", blank.OutOfScopeHints)
	}

	// Empty scope∩BookIDs intersection must not fall back to the full library.
	empty, err := eng.Query(ctx, QueryOptions{Question: "恩典是什么？", BookIDs: []string{phil.BookID}, Scope: model.Scope{TagsAll: []string{"信仰"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.CitedAnchorIDs) != 0 {
		t.Fatalf("empty scope intersection should not cite anchors: %+v", empty.CitedAnchorIDs)
	}
	if len(empty.OutOfScopeHints) == 0 {
		t.Fatalf("expected out-of-scope hints when intersection is empty: %+v", empty)
	}
	api.mu.Lock()
	emptyInput := api.queryInput
	api.mu.Unlock()
	for id := range faithAnchorIDs {
		if strings.Contains(emptyInput, id) {
			t.Fatalf("empty scope fell back to full library (faith anchor %s in prompt): %s", id, emptyInput)
		}
	}
}
