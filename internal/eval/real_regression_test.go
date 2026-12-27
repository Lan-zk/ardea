package eval_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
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

func TestChatEndpointFailoverAndMandatoryRealLLM(t *testing.T) {
	var chatCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/chat/completions":
			chatCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model": "mock-chat",
				"choices": []map[string]any{
					{"message": map[string]string{"role": "assistant", "content": "OK"}, "finish_reason": "stop"},
				},
				"usage": map[string]int{"prompt_tokens": 8, "completion_tokens": 2},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	p := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:          "http://127.0.0.1:1/v1",
		FallbackBaseURLs: []string{srv.URL + "/v1"},
		ChatModel:        "mock-chat",
	})
	resp, err := p.ChatText(context.Background(), llm.ChatRequest{
		Messages: []llm.Message{{Role: "user", Content: "ping"}},
	})
	if err != nil {
		t.Fatalf("ChatText failover failed: %v", err)
	}
	if strings.TrimSpace(resp.Content) != "OK" || chatCalls.Load() != 1 {
		t.Fatalf("unexpected failover response=%+v calls=%d", resp, chatCalls.Load())
	}

	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	lib, err := library.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	lib.Config.LLM.Provider = "none"
	eng := pipeline.NewEngine(lib, nil, nil, &llm.CompositeProvider{Chat: p}, nil)
	if _, err := eng.RunBuild(context.Background(), pipeline.BuildOptions{Mode: "preview"}); err == nil {
		t.Fatal("expected RunBuild to reject llm.provider=none")
	}
}

type scriptedZeroVectorProvider struct {
	chatJSONFn func(req llm.ChatRequest) (any, error)
	chatTextFn func(req llm.ChatRequest) (string, error)
}

func (p *scriptedZeroVectorProvider) EstimateCost(string, int, int) float64 { return 0 }

func (p *scriptedZeroVectorProvider) ChatJSON(_ context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	if p.chatJSONFn == nil {
		return nil, fmt.Errorf("unexpected ChatJSON: %s", req.SchemaName)
	}
	val, err := p.chatJSONFn(req)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return nil, err
	}
	return &llm.ChatResponse{Content: string(raw), Model: "offline-mock"}, json.Unmarshal(raw, target)
}

func (p *scriptedZeroVectorProvider) ChatText(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	if p.chatTextFn != nil {
		txt, err := p.chatTextFn(req)
		if err != nil {
			return nil, err
		}
		return &llm.ChatResponse{Content: txt, Model: "offline-mock"}, nil
	}
	var page struct {
		Cards    []model.SectionCard `json:"cards"`
		Sections []string            `json:"sections"`
	}
	if err := json.Unmarshal([]byte(req.Messages[1].Content), &page); err != nil {
		return &llm.ChatResponse{Content: "## 概述\n\n离线编译测试。\n", Model: "offline-mock"}, nil
	}
	var md strings.Builder
	for _, heading := range page.Sections {
		fmt.Fprintf(&md, "## %s\n\n", heading)
		for _, card := range page.Cards {
			for _, cl := range card.Claims {
				fmt.Fprintf(&md, "%s (%s) {{quote:%s}}\n\n", cl.Proposer, cl.AuthorStance, cl.AnchorID)
			}
		}
	}
	return &llm.ChatResponse{Content: md.String(), Model: "offline-mock"}, nil
}

func writeTempMarkdownBook(t *testing.T, svc *service.Service, title, body string) *service.AddResult {
	t.Helper()
	p := filepath.Join(t.TempDir(), "book.md")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := svc.AddBook(t.Context(), p, service.AddOptions{Title: title, Author: "原作者"})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// 1. Cross-language / cross-translation S2 alignment via Mention.CanonicalKey + Aliases + Bleve concept bridge recall.
func TestCrossLanguageCrossTranslationS2AndConceptBridgeRecall(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}

	var s2MergeBatches int
	prov := &scriptedZeroVectorProvider{
		chatJSONFn: func(req llm.ChatRequest) (any, error) {
			prompt, input := req.Messages[0].Content, req.Messages[1].Content
			switch {
			case strings.Contains(prompt, "S1"):
				switch {
				case strings.Contains(input, "预定论并非宿命机械论"):
					return model.SectionCard{
						Summary: "甲译本阐明预定论与恩典拣选",
						Mentions: []model.Mention{{
							Surface:      "预定论",
							Kind:         "concept",
							CanonicalKey: "predestination",
							Aliases:      []string{"神圣拣选预定", "decretum electionis"},
						}},
						Claims: []model.Claim{{
							Proposition:   "预定论并非宿命机械论，而是恩典的自由拣选。",
							EvidenceQuote: "预定论并非宿命机械论，而是恩典的自由拣选。",
							Proposer:      "author",
							AuthorStance:  model.StanceEndorse,
							Modality:      model.ModalityCertain,
						}},
					}, nil
				case strings.Contains(input, "神圣前定奠定了信徒确据"):
					return model.SectionCard{
						Summary: "乙译本讨论神圣前定与信徒确据",
						Mentions: []model.Mention{{
							Surface:      "神圣前定",
							Kind:         "concept",
							CanonicalKey: "predestination",
						}},
						Claims: []model.Claim{{
							Proposition:   "神圣前定奠定了信徒确据的根基。",
							EvidenceQuote: "神圣前定奠定了信徒确据的根基。",
							Proposer:      "author",
							AuthorStance:  model.StanceEndorse,
							Modality:      model.ModalityCertain,
						}},
					}, nil
				case strings.Contains(input, "Predestination grounds assurance"):
					return model.SectionCard{
						Summary: "English edition on Predestination and assurance",
						Mentions: []model.Mention{{
							Surface: "Predestination",
							Kind:    "concept",
							Aliases: []string{"神圣前定"},
						}},
						Claims: []model.Claim{{
							Proposition:   "Predestination grounds assurance in unmerited mercy.",
							EvidenceQuote: "Predestination grounds assurance in unmerited mercy.",
							Proposer:      "author",
							AuthorStance:  model.StanceEndorse,
							Modality:      model.ModalityCertain,
						}},
					}, nil
				default:
					return nil, fmt.Errorf("unexpected S1 input: %s", input)
				}
			case strings.Contains(prompt, `JSON: {"decisions":`):
				return map[string]any{"decisions": []any{}}, nil
			case strings.Contains(prompt, `JSON: {"candidates":`):
				// Keep Channel D empty so Channel B (Mention.CanonicalKey + Aliases) is proven sufficient on its own.
				return map[string]any{"candidates": [][]string{}}, nil
			case strings.Contains(prompt, "S2"):
				s2MergeBatches++
				var pairs []struct {
					A string `json:"a"`
					B string `json:"b"`
				}
				if err := json.Unmarshal([]byte(input), &pairs); err != nil {
					return nil, err
				}
				var merges [][]string
				equiv := []string{"预定论", "神圣前定", "Predestination"}
				for _, p := range pairs {
					if slices.Contains(equiv, p.A) && slices.Contains(equiv, p.B) {
						merges = append(merges, []string{p.A, p.B})
					}
				}
				return map[string]any{"merges": merges}, nil
			case strings.Contains(prompt, `JSON: {"assignments":`):
				return map[string]any{"assignments": []any{}}, nil
			case strings.Contains(prompt, `JSON: {"groups":`):
				return map[string]any{"groups": []any{}}, nil
			case strings.Contains(prompt, "S3"):
				return map[string]any{"title": "救恩与拣选", "intro": "跨译本与跨语种拣选概念"}, nil
			default:
				return nil, fmt.Errorf("unexpected JSON prompt: %s", prompt)
			}
		},
	}

	svc, err := service.Open(root, service.WithProvider(prov))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// No inline parenthetical bilingual pairs in raw prose; surfaces share zero lexical morphology overlap across scripts/translations.
	zhA := writeTempMarkdownBook(t, svc, "加尔文研究·甲译", "# 救恩秩序\n\n作者论证：“预定论并非宿命机械论，而是恩典的自由拣选。”\n")
	zhB := writeTempMarkdownBook(t, svc, "加尔文研究·乙译", "# 拣选教义\n\n乙译本写道：“神圣前定奠定了信徒确据的根基。”\n")
	en := writeTempMarkdownBook(t, svc, "Reformed Dogmatics", "# Chapter 1 Election\n\nThe treatise concludes, “Predestination grounds assurance in unmerited mercy.”\n")

	aliasesPath := filepath.Join(svc.Lib.Root, "curation", "aliases.yaml")
	aliasesBefore, _ := os.ReadFile(aliasesPath)

	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, prov, svc.Budget)
	res, err := eng.RunBuild(ctx, pipeline.BuildOptions{Mode: "full", Concurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	if res.CardsCreated != 3 || s2MergeBatches == 0 {
		t.Fatalf("expected 3 cards and S2 Channel B adjudication batch, got res=%+v s2MergeBatches=%d", res, s2MergeBatches)
	}

	aliasesAfter, _ := os.ReadFile(aliasesPath)
	if !reflect.DeepEqual(aliasesBefore, aliasesAfter) {
		t.Fatal("curation/aliases.yaml must not be mutated by S2 bridge collection")
	}

	concepts, err := svc.Meta.ListConcepts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(concepts) != 1 {
		t.Fatalf("expected 1 unified concept across 2 Chinese translations + 1 English book, got %+v", concepts)
	}
	unified := concepts[0]
	allTerms := append([]string{unified.Canonical}, unified.Aliases...)
	for _, wantTerm := range []string{"预定论", "神圣前定", "Predestination", "神圣拣选预定"} {
		found := slices.ContainsFunc(allTerms, func(s string) bool { return strings.EqualFold(s, wantTerm) })
		if !found {
			t.Fatalf("unified concept terms %v missing expected bridge surface/alias %q", allTerms, wantTerm)
		}
	}

	// Keyless lexical search (Expand: false) for "预定论" must bridge via Bleve concept_ids to recall zhB ("神圣前定") and en ("Predestination").
	hitsSurface, err := svc.Search(ctx, storage.SearchQuery{Query: "预定论", Explain: true, Limit: 10, MaxPerBook: 1})
	if err != nil {
		t.Fatal(err)
	}
	booksHit := map[string]storage.SearchHit{}
	for _, h := range hitsSurface {
		booksHit[h.BookID] = h
	}
	for _, bid := range []string{zhA.BookID, zhB.BookID, en.BookID} {
		if _, ok := booksHit[bid]; !ok {
			t.Fatalf("query '预定论' failed to recall book %s via concept bridge; hits=%+v", bid, hitsSurface)
		}
	}
	for _, bridgedBookID := range []string{zhB.BookID, en.BookID} {
		h := booksHit[bridgedBookID]
		if h.Evidence != "concept_bridge" {
			t.Fatalf("expected bridged book %s to report Evidence=concept_bridge, got %q (%+v)", bridgedBookID, h.Evidence, h)
		}
		if !slices.ContainsFunc(h.Explain, func(line string) bool { return strings.Contains(line, "concept_ids bridge: "+unified.ConceptID) }) {
			t.Fatalf("expected Explain to cite concept_ids bridge %s, got %v", unified.ConceptID, h.Explain)
		}
	}

	// Searching by S1 Mention.Aliases ("神圣拣选预定")—absent from all 3 raw texts—recalls all 3 books purely via concept_bridge.
	hitsAlias, err := svc.Search(ctx, storage.SearchQuery{Query: "神圣拣选预定", Explain: true, Limit: 10, MaxPerBook: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(hitsAlias) != 3 {
		t.Fatalf("expected S1 alias '神圣拣选预定' to recall all 3 books via concept_bridge, got %d (%+v)", len(hitsAlias), hitsAlias)
	}
	for _, h := range hitsAlias {
		if h.Evidence != "concept_bridge" {
			t.Fatalf("expected Evidence=concept_bridge on alias-only query hit, got %+v", h)
		}
	}
}

// 2. Cross-domain homonym split in S2 via LLM without vectors (and without manual merges.yaml rules).
func TestCrossDomainHomonymSplitS2ViaLLMWithoutVectors(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}

	const csQuote = "内核在上下文切换时必须保存寄存器与执行状态。"
	const philQuote = "此在的情绪揭示了人被抛入世的生存状态。"

	var domainSplitCalls int
	prov := &scriptedZeroVectorProvider{
		chatJSONFn: func(req llm.ChatRequest) (any, error) {
			prompt, input := req.Messages[0].Content, req.Messages[1].Content
			switch {
			case strings.Contains(prompt, "S1"):
				if strings.Contains(input, csQuote) {
					return model.SectionCard{
						Summary:  "操作系统进程上下文切换与寄存器状态保存",
						Mentions: []model.Mention{{Surface: "状态", Kind: "concept"}},
						Claims: []model.Claim{{
							Proposition:   csQuote,
							EvidenceQuote: csQuote,
							Proposer:      "author",
							AuthorStance:  model.StanceEndorse,
							Modality:      model.ModalityCertain,
						}},
					}, nil
				}
				return model.SectionCard{
					Summary:  "现象学此在被抛入世的生存论状态",
					Mentions: []model.Mention{{Surface: "状态", Kind: "concept"}},
					Claims: []model.Claim{{
						Proposition:   philQuote,
						EvidenceQuote: philQuote,
						Proposer:      "author",
						AuthorStance:  model.StanceEndorse,
						Modality:      model.ModalityCertain,
					}},
				}, nil
			case strings.Contains(prompt, `JSON: {"decisions":`):
				domainSplitCalls++
				var payload []struct {
					Surface string `json:"surface"`
					Domains []struct {
						Domain string `json:"domain"`
					} `json:"domains"`
				}
				if err := json.Unmarshal([]byte(input), &payload); err != nil {
					return nil, err
				}
				if len(payload) != 1 || payload[0].Surface != "状态" || len(payload[0].Domains) != 2 {
					return nil, fmt.Errorf("unexpected domain-split payload: %s", input)
				}
				var senseGroups [][]string
				for _, d := range payload[0].Domains {
					senseGroups = append(senseGroups, []string{d.Domain})
				}
				return map[string]any{
					"decisions": []map[string]any{{
						"surface":      "状态",
						"sense_groups": senseGroups,
					}},
				}, nil
			case strings.Contains(prompt, `JSON: {"candidates":`):
				return map[string]any{"candidates": [][]string{}}, nil
			case strings.Contains(prompt, "S2"):
				return map[string]any{"merges": [][]string{}}, nil
			case strings.Contains(prompt, `JSON: {"assignments":`):
				return map[string]any{"assignments": []any{}}, nil
			case strings.Contains(prompt, `JSON: {"groups":`):
				return map[string]any{"groups": []any{}}, nil
			case strings.Contains(prompt, "S3"):
				title, _, _ := strings.Cut(input, " — ")
				if strings.TrimSpace(title) == "" {
					title = "专题"
				}
				return map[string]any{"title": title, "intro": title}, nil
			default:
				return nil, fmt.Errorf("unexpected JSON prompt: %s", prompt)
			}
		},
	}

	svc, err := service.Open(root, service.WithProvider(prov))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	csBook := writeTempMarkdownBook(t, svc, "操作系统内核设计与实现", "# 进程调度\n\n作者指出：“"+csQuote+"”\n")
	philBook := writeTempMarkdownBook(t, svc, "海德格尔存在论导读", "# 此在与现身\n\n作者指出：“"+philQuote+"”\n")

	if err := svc.SetBookClassification(ctx, csBook.BookID, model.BookClassification{
		Tags:      []string{"计算机/操作系统"},
		TagSource: model.TagSourceHuman,
	}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetBookClassification(ctx, philBook.BookID, model.BookClassification{
		Tags:      []string{"哲学/现象学"},
		TagSource: model.TagSourceHuman,
	}); err != nil {
		t.Fatal(err)
	}

	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, prov, svc.Budget)
	if _, err := eng.RunBuild(ctx, pipeline.BuildOptions{Mode: "full", Concurrency: 1}); err != nil {
		t.Fatal(err)
	}
	if domainSplitCalls != 1 {
		t.Fatalf("expected 1 S2 LLM domain-split adjudication call, got %d", domainSplitCalls)
	}

	concepts, err := svc.Meta.ListConcepts(ctx)
	if err != nil {
		t.Fatal(err)
	}
	byCanonical := map[string]model.Concept{}
	for _, c := range concepts {
		byCanonical[c.Canonical] = c
	}
	csConcept, okCS := byCanonical["状态（领域：计算机）"]
	philConcept, okPhil := byCanonical["状态（领域：哲学）"]
	if !okCS || !okPhil || csConcept.ConceptID == philConcept.ConceptID {
		t.Fatalf("expected distinct domain-split concepts 状态（领域：计算机） and 状态（领域：哲学）, got %+v", concepts)
	}

	csClaims, err := svc.Meta.ListClaimsByConcept(ctx, csConcept.ConceptID)
	if err != nil {
		t.Fatal(err)
	}
	philClaims, err := svc.Meta.ListClaimsByConcept(ctx, philConcept.ConceptID)
	if err != nil {
		t.Fatal(err)
	}
	if len(csClaims) != 1 || csClaims[0].BookID != csBook.BookID || csClaims[0].Proposition != csQuote {
		t.Fatalf("unexpected CS concept claims: %+v", csClaims)
	}
	if len(philClaims) != 1 || philClaims[0].BookID != philBook.BookID || philClaims[0].Proposition != philQuote {
		t.Fatalf("unexpected Philosophy concept claims: %+v", philClaims)
	}

	csPage, err := pipeline.ReadWikiPage(svc.Lib, csConcept.ConceptID)
	if err != nil {
		t.Fatal(err)
	}
	philPage, err := pipeline.ReadWikiPage(svc.Lib, philConcept.ConceptID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(csPage.Body, csQuote) || strings.Contains(csPage.Body, philQuote) {
		t.Fatalf("CS concept page leaked cross-domain evidence:\n%s", csPage.Body)
	}
	if !strings.Contains(philPage.Body, philQuote) || strings.Contains(philPage.Body, csQuote) {
		t.Fatalf("Philosophy concept page leaked cross-domain evidence:\n%s", philPage.Body)
	}
}

// 3. Bounded-weight Expand: true RRF keeping exact primary match above expanded distractors.
func TestBoundedWeightExpandRRFKeepsExactPrimaryAboveExpandedDistractors(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}

	var expansionCalls atomic.Int32
	prov := &scriptedZeroVectorProvider{
		chatJSONFn: func(req llm.ChatRequest) (any, error) {
			if req.SchemaName == "search_term_expansion" {
				expansionCalls.Add(1)
				return map[string]any{
					"terms": []string{"领土最高管辖权", "不干涉内政", "Westphalian order"},
				}, nil
			}
			return nil, fmt.Errorf("unexpected ChatJSON schema %q", req.SchemaName)
		},
	}

	svc, err := service.Open(root, service.WithProvider(prov))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Primary book mentions the exact phrase once; distractors repeat LLM-expanded terms heavily without any primary tokens.
	primaryBook := writeTempMarkdownBook(t, svc, "主权契约原典", "# 第一章 条约秩序\n\n条约正式确立了威斯特伐利亚主权原则作为国际公法根基。\n")
	distractorA := writeTempMarkdownBook(t, svc, "管辖汇编", "# 第一章 导论\n\n领土最高管辖权与不干涉内政是常见论述。领土最高管辖权排斥外部干预，领土最高管辖权保障国内立法。\n")
	distractorB := writeTempMarkdownBook(t, svc, "外交惯例考", "# 第一章 边界\n\n近代外交惯例与 Westphalian order 均讨论不干涉内政的边界。\n")

	// Expand: false must make zero LLM calls and return only the exact primary book.
	plainHits, err := svc.Search(ctx, storage.SearchQuery{
		Query:      "威斯特伐利亚主权原则",
		Expand:     false,
		Explain:    true,
		Limit:      10,
		MaxPerBook: 1,
		RRFK:       60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if expansionCalls.Load() != 0 {
		t.Fatalf("expected 0 LLM calls when Expand=false, got %d", expansionCalls.Load())
	}
	if len(plainHits) != 1 || plainHits[0].BookID != primaryBook.BookID || plainHits[0].Source != "lexical" {
		t.Fatalf("unexpected plain lexical hits: %+v", plainHits)
	}

	// Expand: true fuses primary (weight 1.0) and expanded (weight 0.45) via RRF:
	// primary rank-0 scores 1.0/61, strictly outranking even rank-0 expanded distractors (0.45/61).
	expHits, err := svc.Search(ctx, storage.SearchQuery{
		Query:      "威斯特伐利亚主权原则",
		Expand:     true,
		Explain:    true,
		Limit:      10,
		MaxPerBook: 1,
		RRFK:       60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if expansionCalls.Load() != 1 {
		t.Fatalf("expected 1 LLM expansion call when Expand=true, got %d", expansionCalls.Load())
	}
	if len(expHits) != 3 {
		t.Fatalf("expected 3 hits (1 primary + 2 expanded books), got %d: %+v", len(expHits), expHits)
	}
	if expHits[0].BookID != primaryBook.BookID || expHits[0].Source != "lexical" || expHits[0].Evidence != "exact_phrase" {
		t.Fatalf("expected exact primary match at rank 1 with Source=lexical and Evidence=exact_phrase, got %+v", expHits[0])
	}
	wantPrimaryScore := 1.0 / 61.0
	maxExpandedScore := 0.45 / 61.0
	if expHits[0].Score < wantPrimaryScore-1e-9 {
		t.Fatalf("primary RRF score = %v, want >= %v", expHits[0].Score, wantPrimaryScore)
	}
	expandedBookIDs := map[string]bool{}
	for _, h := range expHits[1:] {
		expandedBookIDs[h.BookID] = true
		if h.Source != "lexical_expanded" {
			t.Fatalf("expected expanded distractor source=lexical_expanded, got %+v", h)
		}
		if h.Score > maxExpandedScore+1e-9 || h.Score >= expHits[0].Score {
			t.Fatalf("expanded distractor score %v exceeded bounded 0.45 RRF cap (%v) or primary (%v)", h.Score, maxExpandedScore, expHits[0].Score)
		}
	}
	if !expandedBookIDs[distractorA.BookID] || !expandedBookIDs[distractorB.BookID] {
		t.Fatalf("expected both expanded books recalled below primary hit, got %+v", expHits[1:])
	}
}
