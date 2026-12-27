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
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type mockAPI struct {
	t                                 *testing.T
	calls, extractions, patches, full atomic.Int32
}

func (m *mockAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.calls.Add(1)
	var req struct {
		Messages []llm.Message
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.t.Error(err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if len(req.Messages) != 2 {
		m.t.Errorf("messages %v", req.Messages)
		return
	}
	prompt, input := req.Messages[0].Content, req.Messages[1].Content
	var content string
	switch {
	case strings.Contains(prompt, "Extract 3-6 concise domain"):
		content = `{"terms":["Grace"]}`
	case strings.Contains(prompt, "S1"):
		m.extractions.Add(1)
		name := "Augustine"
		stance := model.StanceEndorse
		if strings.Contains(input, "奥古斯丁") {
			name = "奥古斯丁"
			stance = model.StanceReport
		}
		if strings.Contains(input, "奥古斯汀") {
			name = "奥古斯汀"
			stance = model.StanceRefute
		}
		card := model.SectionCard{Summary: "Grace", Mentions: []model.Mention{{Surface: name, Kind: "entity", CanonicalKey: "augustine"}, {Surface: "Grace", Kind: "concept", CanonicalKey: "grace"}}, Claims: []model.Claim{
			{Proposition: "grounded", Proposer: "author", AuthorStance: stance, EvidenceQuote: "Grace is a gift."},
			{Proposition: "fabrication", Proposer: "author", AuthorStance: stance, EvidenceQuote: "never happened"},
			{Proposition: "bad stance", Proposer: "author", AuthorStance: "invented", EvidenceQuote: "Grace"},
		}}
		data, _ := json.Marshal(card)
		content = string(data)
	case strings.Contains(prompt, "S2"):
		if strings.Contains(prompt, `JSON: {"candidates":`) {
			content = `{"candidates":[["Augustine","奥古斯丁"]]}`
		} else if strings.Contains(prompt, `JSON: {"decisions":`) {
			content = `{"decisions":[]}`
		} else {
			var pairs []candidate
			if err := json.Unmarshal([]byte(input), &pairs); err != nil {
				m.t.Error(err)
			}
			var merges [][]string
			for _, p := range pairs {
				merges = append(merges, []string{p.A, p.B})
			}
			data, _ := json.Marshal(map[string]any{"merges": merges})
			content = string(data)
		}
	case strings.Contains(prompt, "S3"):
		if strings.Contains(prompt, `JSON: {"assignments":`) {
			content = `{"assignments":[]}`
		} else if strings.Contains(prompt, `JSON: {"groups":`) {
			content = `{"groups":[]}`
		} else {
			content = `{"title":"恩典","intro":"探讨恩典。"}`
		}
	case strings.Contains(prompt, "S4"):
		var payload struct {
			Existing string `json:"existing_body"`
			Cards    []model.SectionCard
			Sections []string
		}
		if err := json.Unmarshal([]byte(input), &payload); err != nil {
			m.t.Error(err)
			return
		}
		if strings.Contains(prompt, "Patch") {
			m.patches.Add(1)
			if payload.Existing == "" || len(payload.Cards) != 1 {
				m.t.Errorf("bad patch input %s", input)
			}
		} else {
			m.full.Add(1)
		}
		if len(payload.Cards) == 0 || len(payload.Cards[0].Claims) != 1 || len(payload.Sections) < 2 {
			m.t.Errorf("bad inputs %s", input)
			return
		}
		id := payload.Cards[0].Claims[0].AnchorID
		content = fmt.Sprintf("## %s\n\nMachine prose. [[index]]\n\n## %s\n\n{{quote:%s}} Evidence [^%s]", payload.Sections[0], payload.Sections[1], id, id)
	default:
		m.t.Errorf("unexpected prompt %s", prompt)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}, "usage": map[string]int{"prompt_tokens": 100, "completion_tokens": 40}})
}

func TestPipeline(t *testing.T) {
	ctx := t.Context()
	api := &mockAPI{t: t}
	server := httptest.NewServer(api)
	defer server.Close()
	root := t.TempDir()
	_, err := library.Init(root)
	check(t, err)
	budget := llm.NewBudgetTracker(1)
	provider := llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: server.URL, Budget: budget})
	svc, err := service.Open(root, service.WithProvider(provider))
	check(t, err)
	defer func() { check(t, svc.Close()) }()
	e := NewEngine(svc.Lib, svc.Meta, svc.Lexical, provider, budget)
	add := func(name string, n int) *service.AddResult {
		path := filepath.Join(root, name+".md")
		var text strings.Builder
		for i := range n {
			fmt.Fprintf(&text, "# Chapter %d\n\n%s: Grace is a gift.\n\n", i, name)
		}
		check(t, os.WriteFile(path, []byte(text.String()), 0644))
		book, err := svc.AddBook(ctx, path, service.AddOptions{Title: name})
		check(t, err)
		if book.Sections != n {
			t.Fatalf("got %d sections", book.Sections)
		}
		return book
	}
	first := add("Augustine", 7)
	second := add("奥古斯丁", 1)
	dry, err := e.RunBuild(ctx, BuildOptions{DryRun: true})
	check(t, err)
	if r := dry.DryRun; r.Books != 2 || r.SectionsSelected != 8 || r.EstimatedPromptTokens <= 0 || r.EstimatedCompletionTokens <= 0 || r.EstimatedUSD <= 0 {
		t.Fatalf("dry run %+v", r)
	}
	preview, err := e.RunBuild(ctx, BuildOptions{DryRun: true, Mode: "preview", BookIDs: []string{first.BookID}})
	check(t, err)
	if preview.DryRun.SectionsSelected != 5 || api.calls.Load() != 0 {
		t.Fatalf("preview %+v calls %d", preview, api.calls.Load())
	}
	_, err = e.RunBuild(ctx, BuildOptions{BudgetUSD: 1e-8})
	if !errors.Is(err, llm.ErrBudgetExceeded) || api.calls.Load() != 0 {
		t.Fatalf("budget %v", err)
	}
	interrupted, cancel := context.WithCancel(ctx)
	defer cancel()
	_, err = e.RunBuild(interrupted, BuildOptions{Concurrency: 1, ProgressFn: func(stage string, done, total int, msg string) {
		if stage == "S1" && done == 1 {
			cancel()
		}
	}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	job, err := e.Meta.GetJob(ctx, "build_s1_full")
	check(t, err)
	done, err := e.Meta.ListDoneJobItems(ctx, job.JobID)
	check(t, err)
	partial, err := e.readCards(ctx)
	check(t, err)
	if job.Status != model.JobCanceled || job.DoneItems != 1 || len(done) != 1 || len(partial) != 1 {
		t.Fatalf("checkpoint %+v %v", job, done)
	}
	result, err := e.RunBuild(ctx, BuildOptions{Concurrency: 3})
	check(t, err)
	if result.CardsCreated != 7 || result.ConceptsCount != 2 || result.TopicsCount != 1 || result.PagesWritten < 5 || result.SpentUSD <= 0 || api.extractions.Load() != 16 {
		t.Fatalf("resume %+v calls %d", result, api.extractions.Load())
	}
	for _, book := range []*service.AddResult{first, second} {
		cards, err := loadCards(e.Lib.CardsPath(book.BookID))
		check(t, err)
		if len(cards) != book.Sections {
			t.Fatalf("cards %d", len(cards))
		}
		for _, c := range cards {
			if len(c.Claims) != 1 || c.Claims[0].Proposition != "grounded" || !model.ValidAuthorStance(c.Claims[0].AuthorStance) {
				t.Fatalf("gate %+v", c)
			}
			if c.SectionID == partial[0].SectionID && !c.CreatedAt.Equal(partial[0].CreatedAt) {
				t.Fatal("repeated checkpoint")
			}
		}
	}
	before := api.calls.Load()
	tree, err := e.BuildMapTree(ctx)
	check(t, err)
	if len(tree.Edges) == 0 || len(tree.Topics[0].Subtopics) == 0 || before != api.calls.Load() {
		t.Fatalf("map %+v", tree)
	}
	names := conceptLookup(tree.Concepts)
	if names["Augustine"] == "" || names["Augustine"] != names["奥古斯丁"] {
		t.Fatalf("merge %v", names)
	}
	hits, err := e.Lexical.Search(ctx, storage.SearchQuery{ConceptIDs: []string{names["Augustine"]}, Limit: 30})
	check(t, err)
	found := map[string]bool{}
	for _, h := range hits {
		found[h.BookID] = true
	}
	if len(found) != 2 {
		t.Fatalf("concept lookup %+v", hits)
	}
	pages, err := ListWikiPages(e.Lib)
	check(t, err)
	types := map[string]int{}
	for _, p := range pages {
		types[p.Frontmatter.PageType]++
	}
	if types["source"] != 2 || types["concept"] != 1 || types["entity"] != 1 || types["topic"] != 1 || types["index"] != 1 {
		t.Fatalf("page types %v", types)
	}
	log, err := ReadWikiPage(e.Lib, "log")
	check(t, err)
	if !strings.Contains(log.Body, "[build]") {
		t.Fatal("no build log")
	}
	links, err := e.Meta.ListLinks(ctx)
	check(t, err)
	if len(links) < 5 {
		t.Fatal("missing links")
	}
	slug := names["Grace"]
	page, err := ReadWikiPage(e.Lib, slug)
	check(t, err)
	if !strings.Contains(page.Body, "“Grace is a gift.”") || len(page.AnchorIDs) != 1 {
		t.Fatalf("backfill %s", page.Body)
	}
	path := filepath.Join(e.Lib.WikiDir(), page.RelPath)
	const human = "手写判断，保留标点。\n\n第二段 **原样保留**。"
	check(t, os.WriteFile(path, []byte(strings.Replace(page.RawMarkdown, "Machine prose.", human, 1)), 0644))
	check(t, os.WriteFile(filepath.Join(root, "curation", "merges.yaml"), []byte("do_not_merge: [[Augustine, 奥古斯丁]]\nforce_merge: [[Augustine, 奥古斯汀], [奥古斯汀, 奥古斯丁]]\n"), 0644))
	add("奥古斯汀", 1)
	update, err := e.RunBuild(ctx, BuildOptions{})
	check(t, err)
	if update.HumanPreserved == 0 || api.patches.Load() == 0 || update.CardsCreated != 1 {
		t.Fatalf("update %+v", update)
	}
	concepts, err := e.Meta.ListConcepts(ctx)
	check(t, err)
	names = conceptLookup(concepts)
	if names["Augustine"] == names["奥古斯丁"] || names["Augustine"] != names["奥古斯汀"] {
		t.Fatalf("transitive ban %v", names)
	}
	page, err = ReadWikiPage(e.Lib, slug)
	check(t, err)
	if !strings.Contains(page.Body, human) {
		t.Fatal(page.Body)
	}
	full, patch := api.full.Load(), api.patches.Load()
	unchanged, err := e.RunBuild(ctx, BuildOptions{})
	check(t, err)
	if unchanged.PagesWritten != 0 || api.full.Load() != full || api.patches.Load() != patch {
		t.Fatal("unchanged pages regenerated")
	}
	page, err = e.RebuildWikiPage(ctx, slug)
	check(t, err)
	if !strings.Contains(page.Body, human) || api.full.Load() != full+1 {
		t.Fatal("lost ownership on forced rebuild")
	}
	locked := strings.Replace(page.RawMarkdown, "locked: false", "locked: true", 1)
	check(t, os.WriteFile(path, []byte(locked), 0644))
	page, err = e.RebuildWikiPage(ctx, slug)
	check(t, err)
	if page.RawMarkdown != locked || api.full.Load() != full+1 {
		t.Fatal("locked page changed")
	}
	pages, err = ListWikiPages(e.Lib)
	check(t, err)
	for _, p := range pages {
		if strings.Contains(p.Body, "{{quote:") {
			t.Fatal("unresolved quote")
		}
		for _, id := range p.AnchorIDs {
			a, err := e.Meta.GetAnchor(ctx, id)
			check(t, err)
			backlinks, err := e.Meta.ListBacklinksForAnchor(ctx, id)
			check(t, err)
			if a.Status != model.AnchorActive || !slices.ContainsFunc(backlinks, func(l model.Backlink) bool { return l.WikiSlug == p.Slug && l.BlockID == a.BlockID }) {
				t.Fatalf("citation %s in %s", id, p.Slug)
			}
		}
	}
}

func TestCommunityAndSampling(t *testing.T) {
	edges := []model.Link{{SourceSlug: "a", TargetSlug: "b", Weight: 5}, {SourceSlug: "b", TargetSlug: "c", Weight: 0.1}, {SourceSlug: "c", TargetSlug: "d", Weight: 4}}
	levels := ClusterLouvain([]string{"a", "b", "c", "d", "e"}, edges)
	if fmt.Sprint(levels[len(levels)-1]) != "[[a b] [c d] [e]]" {
		t.Fatal(levels)
	}
	cards := []model.SectionCard{
		{BookID: "1", Claims: []model.Claim{{AuthorStance: model.StanceEndorse}}},
		{BookID: "1", Claims: []model.Claim{{AuthorStance: model.StanceReport}}},
		{BookID: "2", Claims: []model.Claim{{AuthorStance: model.StanceEndorse}}},
		{BookID: "2", Claims: []model.Claim{{AuthorStance: model.StanceRefute}}},
	}
	picked := sample(cards, 2)
	if picked[1].BookID != "2" || picked[1].Claims[0].AuthorStance != model.StanceRefute {
		t.Fatal(picked)
	}
}

func TestLouvainContraction(t *testing.T) {
	// Each pair is strongest locally. Contracting pairs exposes two larger communities.
	ids := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	var edges []model.Link
	for i, a := range ids {
		for j := i + 1; j < len(ids); j++ {
			if i/4 != j/4 {
				continue
			}
			weight := 1.0
			if i/2 == j/2 {
				weight = 3
			}
			edges = append(edges, model.Link{SourceSlug: a, TargetSlug: ids[j], Weight: weight})
		}
	}
	levels := ClusterLouvain(ids, edges)
	if fmt.Sprint(levels) != "[[[a b] [c d] [e f] [g h]] [[a b c d] [e f g h]]]" {
		t.Fatal(levels)
	}
}

func TestPreviewAndCuration(t *testing.T) {
	sections := make([]model.Section, 13)
	for i := range sections {
		sections[i].Seq = i + 1
	}
	var seq []int
	for _, s := range selected(sections, "preview") {
		seq = append(seq, s.Seq)
	}
	if !slices.Equal(seq, []int{1, 4, 7, 10, 13}) {
		t.Fatal(seq)
	}
	if fold("St. AUGUSTINE") != fold("st-augustine") {
		t.Fatal("normalization")
	}
	g := groups{parent: map[string]string{}, bans: [][]string{{"A", "D"}}}
	g.join("A", "B")
	g.join("C", "D")
	g.join("B", "C")
	if g.root("A") == g.root("D") || g.root("B") != g.root("A") || g.root("D") != g.root("C") {
		t.Fatal(g.parent)
	}
}

func TestSameKindCompatibleAndS3OrphanGuard(t *testing.T) {
	if sameKindCompatible("person", "concept") {
		t.Fatal("expected person and concept to be incompatible")
	}
	if !sameKindCompatible("person", "person") || !sameKindCompatible("concept", "term") {
		t.Fatal("expected compatible kinds to return true")
	}

	clusters := [][]string{{"c1", "c2"}, {"c3", "c4"}, {"orphan"}}
	names := map[string]string{"c1": "C1", "c2": "C2", "c3": "C3", "c4": "C4", "orphan": "Orphan"}
	freq := map[string]int{"c1": 3, "c2": 2, "c3": 2, "c4": 2, "orphan": 0}
	sum := map[string]string{"c1": "s1", "c2": "s2", "c3": "s3", "c4": "s4"}
	tags := map[string]map[string]bool{
		"c1":     {"哲学": true},
		"c3":     {"历史/近代史": true},
		"orphan": {"历史/近代史": true},
	}
	var b *build
	merged := b.mergeOrphanClusters(context.Background(), clusters, names, freq, sum, tags)
	if len(merged) != 2 {
		t.Fatalf("expected 2 merged clusters, got %v", merged)
	}
	foundOrphanInSecond := false
	for _, g := range merged {
		if slices.Contains(g, "orphan") && slices.Contains(g, "c3") {
			foundOrphanInSecond = true
		}
	}
	if !foundOrphanInSecond {
		t.Fatalf("expected orphan to merge into [c3 c4] cluster via tag overlap, got %v", merged)
	}
}

type stubS4Provider struct {
	failSlug string
	calls    atomic.Int32
}

func (s *stubS4Provider) ChatText(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	s.calls.Add(1)
	if s.failSlug != "" && len(req.Messages) > 1 && strings.Contains(req.Messages[1].Content, s.failSlug) {
		return nil, errors.New("simulated transient failure")
	}
	return &llm.ChatResponse{Content: "## 概述\n\n测试正文。\n", Model: "stub"}, nil
}

func (s *stubS4Provider) ChatJSON(ctx context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	s.calls.Add(1)
	return &llm.ChatResponse{Content: `{}`, Model: "stub"}, nil
}

func (s *stubS4Provider) EstimateCost(string, int, int) float64 { return 0 }

func TestS4HubFastSkipAndPartialProgressResilience(t *testing.T) {
	root := t.TempDir()
	_, err := library.Init(root)
	check(t, err)
	svc, err := service.Open(root)
	check(t, err)
	defer svc.Close()
	lib := svc.Lib

	// Part 1: non-fatal error on c_fail does not prevent c_ok from completing and persisting.
	prov := &stubS4Provider{failSlug: `"summary":"s_fail"`}
	eng := &Engine{Lib: lib, Meta: svc.Meta, Lexical: svc.Lexical, Provider: prov}
	cards := []model.SectionCard{
		{
			CardID:   "card_fail",
			BookID:   "b1",
			Summary:  "s_fail",
			Mentions: []model.Mention{{Surface: "失败概念", Kind: "concept"}},
			Claims:   []model.Claim{{Proposition: "失败概念"}},
		},
		{
			CardID:   "card_ok",
			BookID:   "b1",
			Summary:  "s_ok",
			Mentions: []model.Mention{{Surface: "成功概念", Kind: "concept"}},
			Claims:   []model.Claim{{Proposition: "成功概念"}},
		},
	}
	tree := &MapTree{
		Concepts: []model.Concept{
			{ConceptID: "c_fail", Canonical: "失败概念", Kind: "concept"},
			{ConceptID: "c_ok", Canonical: "成功概念", Kind: "concept"},
		},
	}
	b := eng.newBuild(BuildOptions{Concurrency: 2})
	err = b.compile(context.Background(), cards, tree, "")
	if err == nil || !strings.Contains(err.Error(), "c_fail") {
		t.Fatalf("expected c_fail error, got %v", err)
	}
	if _, rErr := ReadWikiPage(lib, "c_ok"); rErr != nil {
		t.Fatalf("expected c_ok to still be written despite c_fail error: %v", rErr)
	}

	// Part 2: Hub page with matching SourceCardsHash and existing _d1 subpage skips splitCardsBySubdimension (0 calls).
	hubPath := filepath.Join(lib.WikiDir(), "concepts", "c_hub.md")
	subPath := filepath.Join(lib.WikiDir(), "concepts", "c_hub_d1.md")
	check(t, os.MkdirAll(filepath.Dir(hubPath), 0o755))
	check(t, os.WriteFile(subPath, []byte("---\nslug: c_hub_d1\ntitle: 概念：子维度1\npage_type: concept\n---\n\n# 子维度1\n"), 0o600))

	zeroProv := &stubS4Provider{}
	eng2 := &Engine{Lib: lib, Meta: svc.Meta, Lexical: svc.Lexical, Provider: zeroProv}
	b2 := eng2.newBuild(BuildOptions{Concurrency: 2})
	lib.WikiRules.MaxCardsPerPage = 1
	cards2 := []model.SectionCard{{CardID: "card_1", BookID: "b1", Summary: "s1"}, {CardID: "card_2", BookID: "b1", Summary: "s2"}}
	_, hash2, err := cardHashes(cards2)
	check(t, err)
	spec := pageSpec{fm: model.WikiFrontmatter{Slug: "c_hub", PageType: "concept", Title: "总览"}, cards: cards2}
	schema := lib.PageTypes["concept"]
	fm := spec.fm
	fm.Title = schema.TitlePrefix + fm.Title
	fm.SourceCardsHash = hash2
	file := schema.PromptFile
	if file == "" {
		file = "s4_compile.md"
	}
	fp := buildPageFingerprint(
		fm, file, lib.Prompts[file], lib.Prompts["s4_patch.md"],
		lib.Config.LLM.StrongModel, lib.Config.Library.OutputLanguage, schema.Description,
		schema.Sections, lib.WikiRules.StanceValues, lib.WikiRules.EpistemicLabels,
		lib.WikiRules.RequireAnchorInClaim, "", lib.WikiRules.MaxCardsPerPage, b2.opts.Mode,
	)
	check(t, os.WriteFile(hubPath, []byte(fmt.Sprintf("---\nslug: c_hub\ntitle: 总览\npage_type: concept\nsource_cards_hash: %s\nbuild_fingerprint: %s\n---\n\n详见 [[c_hub_d1|子维度1]]。\n", hash2, fp)), 0o600))
	check(t, b2.compilePage(context.Background(), spec, schema, nil, nil))
	if zeroProv.calls.Load() != 0 {
		t.Fatalf("expected 0 provider calls on unchanged Hub fast-skip, got %d", zeroProv.calls.Load())
	}
}

func TestMorphologyPairsDeterministic(t *testing.T) {
	names := []string{"国家治理体系", "国家治理能力", "治理体系", "制度建设", "constitutionalism", "constitutional"}
	kinds := map[string]string{
		"国家治理体系":            "concept",
		"国家治理能力":            "concept",
		"治理体系":              "concept",
		"制度建设":              "concept",
		"constitutionalism": "concept",
		"constitutional":    "concept",
	}
	g := groups{parent: map[string]string{}}
	for _, n := range names {
		g.parent[n] = n
	}
	base := morphologyPairs(names, kinds, g)
	if len(base) == 0 {
		t.Fatal("expected deterministic morphology candidate pairs")
	}
	for run := 0; run < 10; run++ {
		got := morphologyPairs(names, kinds, g)
		if fmt.Sprint(got) != fmt.Sprint(base) {
			t.Fatalf("non-deterministic morphologyPairs on run %d: got=%v base=%v", run, got, base)
		}
	}
}

func TestReviewFixesP0P1P2Invariants(t *testing.T) {
	// P1-2: hex IDs starting with d must NOT be misclassified as subpages.
	if _, ok := splitSubpageSlug("c_d1047eed5dd5db0d"); ok {
		t.Fatal("c_d1047eed5dd5db0d misclassified as subpage")
	}
	if base, ok := splitSubpageSlug("c_d1047eed5dd5db0d_d2"); !ok || base != "c_d1047eed5dd5db0d" {
		t.Fatalf("expected _d2 subpage match, got base=%q ok=%v", base, ok)
	}

	// P2-1: single-char alias "神" must not match "神话" or "精神" without explicit mention.
	concept := model.Concept{Canonical: "上帝", Aliases: []string{"神"}}
	hayekCard := model.SectionCard{
		CardID:   "c1",
		Mentions: []model.Mention{{Surface: "自由", Kind: "concept"}},
		Claims:   []model.Claim{{Proposition: "极权主义制造神话并控制精神生活"}},
	}
	if n := conceptDirectEvidenceCount(concept, []model.SectionCard{hayekCard}); n != 0 {
		t.Fatalf("expected 0 direct hits for single-char alias inside 神话/精神, got %d", n)
	}

	// P1-7: sanitizeWikiLinks strips internal fields and keeps allowed targets.
	cleaned := sanitizeWikiLinks("见 [[c_ok|自由]]、[[book_coverage]] 与 [[endorse]]，未知 [[c_dead|旧页]]。", map[string]bool{"c_ok": true})
	if strings.Contains(cleaned, "[[book_coverage]]") || strings.Contains(cleaned, "[[endorse]]") || strings.Contains(cleaned, "[[c_dead") {
		t.Fatalf("sanitizeWikiLinks left disallowed links: %s", cleaned)
	}
	if !strings.Contains(cleaned, "[[c_ok|自由]]") || !strings.Contains(cleaned, "作者主张") || !strings.Contains(cleaned, "旧页") {
		t.Fatalf("unexpected sanitized output: %s", cleaned)
	}

	// P0-1 & P1-5: Preview never deletes existing pages; Full archives machine-only obsolete pages, keeps human-edited ones, and prunes SQLite.
	root := t.TempDir()
	_, err := library.Init(root)
	check(t, err)
	svc, err := service.Open(root)
	check(t, err)
	defer svc.Close()
	lib := svc.Lib

	humanRel := filepath.Join("concepts", "c_human.md")
	staleRel := filepath.Join("topics", "t_stale.md")
	check(t, os.MkdirAll(filepath.Join(lib.WikiDir(), "concepts"), 0o755))
	check(t, os.MkdirAll(filepath.Join(lib.WikiDir(), "topics"), 0o755))
	check(t, os.WriteFile(filepath.Join(lib.WikiDir(), humanRel), []byte("---\nslug: c_human\ntitle: 人工页\npage_type: concept\nsection_hashes:\n  人工笔记: human\n---\n\n## 人工笔记\n保留我。\n"), 0o600))
	check(t, os.WriteFile(filepath.Join(lib.WikiDir(), staleRel), []byte("---\nslug: t_stale\ntitle: 旧主题\npage_type: topic\nsection_hashes:\n  概述: sha256:bad\n---\n\n## 概述\n旧。\n"), 0o600))
	// Force machine-only hash match on t_stale so hasHumanEdits is false.
	stalePage, err := readPage(lib, staleRel)
	check(t, err)
	_, secs := wiki.SplitSections(stalePage.Body)
	check(t, os.WriteFile(filepath.Join(lib.WikiDir(), staleRel), []byte(fmt.Sprintf("---\nslug: t_stale\ntitle: 旧主题\npage_type: topic\nsection_hashes:\n  概述: %s\n---\n\n## 概述\n旧。\n", wiki.HashText(secs[0].Body))), 0o600))
	check(t, svc.Meta.ReplaceWikiLinks(context.Background(), "t_stale", []model.Link{{SourceSlug: "t_stale", TargetSlug: "c_human", Kind: "wikilink", Weight: 1}}, nil))

	prov := &stubS4Provider{}
	eng := &Engine{Lib: lib, Meta: svc.Meta, Lexical: svc.Lexical, Provider: prov}
	cards := []model.SectionCard{{CardID: "card_ok", BookID: "b1", Summary: "s", Mentions: []model.Mention{{Surface: "新概念", Kind: "concept"}}, Claims: []model.Claim{{Proposition: "新概念"}}}}
	tree := &MapTree{Concepts: []model.Concept{{ConceptID: "c_new", Canonical: "新概念", Kind: "concept"}}}

	// Preview must NOT delete t_stale or c_human.
	bPrev := eng.newBuild(BuildOptions{Mode: "preview", Concurrency: 1})
	check(t, bPrev.compile(context.Background(), cards, tree, ""))
	if _, err := os.Stat(filepath.Join(lib.WikiDir(), staleRel)); err != nil {
		t.Fatalf("preview deleted t_stale: %v", err)
	}

	// Full build archives t_stale, preserves c_human, and prunes t_stale from SQLite links.
	bFull := eng.newBuild(BuildOptions{Mode: "full", Concurrency: 1})
	check(t, bFull.compile(context.Background(), cards, tree, ""))
	if _, err := os.Stat(filepath.Join(lib.WikiDir(), humanRel)); err != nil {
		t.Fatalf("full build deleted human-edited page: %v", err)
	}
	if _, err := os.Stat(filepath.Join(lib.WikiDir(), staleRel)); !os.IsNotExist(err) {
		t.Fatalf("expected t_stale to be archived out of active wiki/")
	}
	if _, err := os.Stat(filepath.Join(lib.WikiDir(), ".archive", staleRel)); err != nil {
		t.Fatalf("expected t_stale in .archive/: %v", err)
	}
	links, err := svc.Meta.ListLinks(context.Background())
	check(t, err)
	for _, l := range links {
		if l.SourceSlug == "t_stale" {
			t.Fatalf("expected t_stale pruned from SQLite links, found %+v", l)
		}
	}
}

func readPageSectionHashesForTest(p *model.WikiPage) (string, map[string]string) {
	return p.Slug, p.Frontmatter.SectionHashes
}
