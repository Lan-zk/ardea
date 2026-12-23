package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
)

// Script only model decisions. The real pipeline selects evidence, attributes
// anchors, compiles pages and constructs the query context under test.
type baselineProvider struct {
	system, question, reply string
}

func (*baselineProvider) EmbedIdentity() (string, string, string) {
	return "offline", "https://eval.invalid", "themes"
}
func (*baselineProvider) EstimateCost(string, int, int) float64 { return 0 }
func (*baselineProvider) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, x := range texts {
		out[i] = embedding(x)
	}
	return out, nil
}

func (*baselineProvider) ChatJSON(_ context.Context, r llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	prompt, input := r.Messages[0].Content, r.Messages[1].Content
	var result any
	switch {
	case strings.Contains(prompt, "S1"):
		c := extract(input)
		if strings.Contains(input, "状态") {
			c.Mentions = append(c.Mentions, model.Mention{Surface: "状态", Kind: "concept"})
		}
		for i := range c.Claims {
			cl := &c.Claims[i]
			switch {
			case strings.Contains(input, "译者序"):
				cl.Proposer = "译者"
			case strings.Contains(input, "转述道"):
				cl.Proposer, cl.AuthorStance = "旅人", model.StanceReport
			case strings.Contains(input, "讽刺道"):
				cl.Proposer, cl.AuthorStance = "商人", model.StanceIronic
			}
		}
		result = c
	case strings.Contains(prompt, "S2"):
		result = map[string]any{"merges": [][]string{}}
	case strings.Contains(prompt, "S3"):
		title, _, _ := strings.Cut(input, " — ")
		result = map[string]string{"title": title, "intro": title}
	case strings.Contains(prompt, "Pass 1"):
		result = map[string]any{"suggested_primary_lens": "", "suggested_secondary_lenses": []string{}, "outline": []string{}, "questions": []string{}, "hypotheses": []string{}}
	default:
		return nil, fmt.Errorf("unexpected JSON request %s", r.SchemaName)
	}
	data, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return &llm.ChatResponse{Content: string(data)}, json.Unmarshal(data, target)
}

func (p *baselineProvider) ChatText(_ context.Context, r llm.ChatRequest) (*llm.ChatResponse, error) {
	input := r.Messages[1].Content
	if strings.HasPrefix(input, "问题：") {
		p.system, p.question = r.Messages[0].Content, input
		return &llm.ChatResponse{Content: p.reply}, nil
	}
	var page struct {
		Cards    []model.SectionCard
		Sections []string
	}
	if err := json.Unmarshal([]byte(input), &page); err != nil {
		return nil, err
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
	return &llm.ChatResponse{Content: md.String()}, nil
}

type baseline struct {
	t testing.TB
	s *service.Service
	e *pipeline.Engine
	p *baselineProvider
}

func mustBaseline(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newBaseline(t testing.TB) *baseline {
	root := t.TempDir()
	_, err := library.Init(root)
	mustBaseline(t, err)
	p := &baselineProvider{reply: "证据不足。"}
	s, err := service.Open(root, service.WithProvider(p))
	mustBaseline(t, err)
	t.Cleanup(func() { mustBaseline(t, s.Close()) })
	return &baseline{t, s, pipeline.NewEngine(s.Lib, s.Meta, s.Lexical, s.Vector, p, s.Budget), p}
}

func (f *baseline) add(title, body string) string {
	f.t.Helper()
	path := filepath.Join(f.t.TempDir(), "source.md")
	mustBaseline(f.t, os.WriteFile(path, []byte(body), 0600))
	b, err := f.s.AddBook(f.t.Context(), path, service.AddOptions{Title: title, Author: "原作者"})
	mustBaseline(f.t, err)
	return b.BookID
}

func (f *baseline) compile(mode string, force bool) *pipeline.BuildResult {
	f.t.Helper()
	r, err := f.e.RunBuild(f.t.Context(), pipeline.BuildOptions{Mode: mode, Concurrency: 1, ForceRebuild: force})
	mustBaseline(f.t, err)
	return r
}

func (f *baseline) page(slug string) *model.WikiPage {
	f.t.Helper()
	page, err := pipeline.ReadWikiPage(f.s.Lib, slug)
	mustBaseline(f.t, err)
	return page
}

func (f *baseline) concept(name string) *model.WikiPage {
	f.t.Helper()
	concepts, err := f.s.Meta.ListConcepts(f.t.Context())
	mustBaseline(f.t, err)
	for _, c := range concepts {
		if c.Canonical == name {
			return f.page(c.ConceptID)
		}
	}
	f.t.Fatalf("missing %s in %+v", name, concepts)
	return nil
}

func (f *baseline) query(q string) *pipeline.QueryResult {
	f.t.Helper()
	r, err := f.e.Query(f.t.Context(), pipeline.QueryOptions{Question: q})
	mustBaseline(f.t, err)
	return r
}

// Check the inline attribution and the original active anchor together.
func (f *baseline) grounded(page *model.WikiPage, id, title, quote, speaker, stance string) string {
	f.t.Helper()
	anchors, err := f.s.Meta.ListAnchorsByBook(f.t.Context(), id)
	mustBaseline(f.t, err)
	for _, a := range anchors {
		if a.Exact != quote || a.Status != model.AnchorActive {
			continue
		}
		mustBaseline(f.t, exactQuote(f.t.Context(), f.s, a.AnchorID, id, title, quote))
		var ref string
		for n, aid := range page.Frontmatter.Anchors {
			if aid == a.AnchorID {
				ref = "[^" + n + "]"
			}
		}
		if ref == "" {
			f.t.Fatalf("missing footnote mapping for %s", a.AnchorID)
		}
		want := fmt.Sprintf("%s (%s) “%s”%s", speaker, stance, quote, ref)
		if !strings.Contains(page.Body, want) {
			f.t.Fatalf("missing %q in %s", want, page.Body)
		}
		return a.AnchorID
	}
	f.t.Fatalf("no active anchor for %q in %+v", quote, anchors)
	return ""
}

func TestTranslatorPrefaceAttribution(t *testing.T) {
	f := newBaseline(t)
	id := f.add("论礼物", "# 译者序\n\n恩典：“礼物必须偿还。”\n\n# 正文\n\n恩典：“礼物无需偿还。”\n")
	f.compile("full", false)
	book, err := f.s.Meta.GetBook(t.Context(), id)
	check(t, err)
	if book.Author != "原作者" {
		t.Fatal(book)
	}
	secs, err := f.s.Meta.ListSections(t.Context(), id, book.ActiveRevID)
	check(t, err)
	zoneByTitle := map[string]string{}
	secIDByTitle := map[string]string{}
	for _, s := range secs {
		zoneByTitle[s.Title] = s.Zone
		secIDByTitle[s.Title] = s.SectionID
	}
	if zoneByTitle["译者序"] != "front_paratext" {
		t.Fatalf("expected 译者序 zone=front_paratext, got %q", zoneByTitle["译者序"])
	}
	if zoneByTitle["正文"] != "body" {
		t.Fatalf("expected 正文 zone=body, got %q", zoneByTitle["正文"])
	}
	prefaceClaims, err := f.s.Meta.ListClaimsBySection(t.Context(), secIDByTitle["译者序"])
	check(t, err)
	if len(prefaceClaims) == 0 || prefaceClaims[0].Proposer != "译者" {
		t.Fatalf("expected preface claim with proposer=译者, got %+v", prefaceClaims)
	}
	page := f.page(id)
	f.grounded(page, id, book.Title, "礼物必须偿还。", "译者", "endorse")
	f.grounded(page, id, book.Title, "礼物无需偿还。", "author", "endorse")
}

func TestThreeTranslationsOfOneWork(t *testing.T) {
	f := newBaseline(t)
	editions := map[string]string{}
	for _, version := range []string{"甲", "乙", "丙"} {
		title := "论礼物·" + version + "译"
		bid := f.add(title, "# 恩典\n\n恩典：“"+version+"译本称礼物无价。”\n")
		check(t, f.s.SetBookClassification(t.Context(), bid, model.BookClassification{WorkID: "work_gift"}))
		editions[bid] = version
	}
	f.compile("full", false)
	if len(editions) != 3 {
		t.Fatal(editions)
	}
	for bid := range editions {
		bk, err := f.s.Meta.GetBook(t.Context(), bid)
		check(t, err)
		if bk.WorkID != "work_gift" {
			t.Fatalf("expected WorkID=work_gift on %s, got %q", bid, bk.WorkID)
		}
	}
	page := f.concept("恩典")
	for id, v := range editions {
		f.grounded(page, id, "论礼物·"+v+"译", v+"译本称礼物无价。", "author", "endorse")
	}
}

func TestCrossDomainHomonym(t *testing.T) {
	f := newBaseline(t)
	rules := `disambiguate:
  - term: 状态
    senses:
      - slug: 状态_技术
        context: [进程]
      - slug: 状态_哲学
        context: [存在]
`
	check(t, os.WriteFile(filepath.Join(f.s.Lib.Root, "curation", "merges.yaml"), []byte(rules), 0600))
	cases := []struct{ domain, quote string }{{"技术", "进程状态可以挂起。"}, {"哲学", "存在状态关乎可能性。"}}
	for _, c := range cases {
		id := f.add(c.domain, "# 状态\n\n“"+c.quote+"”\n")
		check(t, f.s.SetBookClassification(t.Context(), id, model.BookClassification{Tags: []string{c.domain}}))
	}
	f.compile("full", false)
	for i, c := range cases {
		body := f.concept("状态_" + c.domain).Body
		if !strings.Contains(body, c.quote) || strings.Contains(body, cases[1-i].quote) {
			t.Errorf("%s evidence: %s", c.domain, body)
		}
	}
}

func chapters(n int, label string) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "# 第%d节\n\n恩典：“%s第%d条。”\n\n", i, label, i)
	}
	return b.String()
}

func TestMultiBookConceptSampling(t *testing.T) {
	f := newBaseline(t)
	f.s.Lib.WikiRules.MaxCardsPerPage = 3
	f.add("长篇", chapters(8, "长篇"))
	f.add("短篇甲", chapters(1, "短篇甲"))
	f.add("短篇乙", chapters(1, "短篇乙"))
	if r := f.compile("full", false); r.CardsCreated != 10 {
		t.Fatal(r)
	}
	page := f.concept("恩典")
	body := page.Body
	for _, label := range []string{"长篇", "短篇甲", "短篇乙"} {
		if !strings.Contains(body, "“"+label+"第") {
			t.Fatalf("missing %s: %s", label, body)
		}
	}
	if len(page.Frontmatter.Anchors) != 3 {
		t.Fatal("sample exceeded cap")
	}
}

func TestStanceInversion(t *testing.T) {
	f := newBaseline(t)
	id := f.add("争论", "# 反驳\n\n恩典：“可用钱买。”然而这完全是谬误\n\n# 转述\n\n旅人转述道：“渡船已到。”\n\n# 反讽\n\n商人讽刺道：“真是公平。”\n")
	f.compile("full", false)
	page := f.page(id)
	for _, c := range []struct{ quote, speaker, stance string }{{"可用钱买。", "opponent", "refute"}, {"渡船已到。", "旅人", "report"}, {"真是公平。", "商人", "ironic"}} {
		f.grounded(page, id, "争论", c.quote, c.speaker, c.stance)
	}
	if strings.Contains(page.Body, "(endorse)") {
		t.Fatal(page.Body)
	}
}

func TestPreviewCoverage(t *testing.T) {
	f := newBaseline(t)
	id := f.add("抽样", chapters(6, "礼物"))
	if r := f.compile("preview", false); r.CardsCreated != 5 {
		t.Fatal(r)
	}
	// The fifth section exists in the source but has no extracted card.
	data, err := os.ReadFile(f.s.Lib.CardsPath(id))
	check(t, err)
	if bytes.Contains(data, []byte("礼物第4条")) {
		t.Fatal("fixture query was sampled")
	}
	f.query("礼物第4条")
	if !strings.Contains(f.p.question, "礼物第4条。") {
		t.Fatal("missing raw passage in attribution windows")
	}
	if !strings.Contains(f.p.question, "已抽取 5/6 节") ||
		!strings.Contains(f.p.question, "Card extraction progress") ||
		!strings.Contains(f.p.question, "do not establish absence across the library") ||
		!strings.Contains(f.p.system, "evidence is limited") {
		t.Fatal(f.p.system, f.p.question)
	}
}

func TestUnrelatedQuery(t *testing.T) {
	f := newBaseline(t)
	f.add("礼物", chapters(2, "礼物"))
	f.compile("full", false)
	f.query("恩典")
	if !strings.Contains(f.p.question, "Section Cards") {
		t.Fatal(f.p.question)
	}
	f.p.reply = "证据不足。{{quote:a_fabricated}}"
	// Hybrid top-k can supply raw windows even without a matching card.
	// Repeat without vectors to isolate card-derived evidence and its fallback.
	for _, hybrid := range []bool{true, false} {
		if !hybrid {
			f.e.Vector = nil
		}
		r := f.query("quasarinterferometry")
		if strings.Contains(f.p.question, "Section Cards") || strings.Contains(f.p.question, "已有 Wiki") {
			t.Fatal(f.p.question)
		}
		if !hybrid && (strings.Contains(f.p.question, "Attribution Windows") || strings.Contains(f.p.question, "[^a_")) {
			t.Fatal(f.p.question)
		}
		if len(r.CitedAnchorIDs) != 0 || strings.Contains(r.Answer, "[^a_") || strings.Contains(r.Answer, "{{quote:") {
			t.Fatal(r)
		}
	}
}

func TestDuplicateAndFootnoteMintAnchorAt(t *testing.T) {
	const quote = "同一句"
	block := func(id, raw string) model.Block {
		norm, spans := anchor.Normalize(raw)
		return model.Block{BlockID: id, SectionID: "s", RawText: raw, NormText: norm, NormToRaw: spans}
	}
	body := block("body", "先说同一句再说同一句。")
	note := block("note", "注释也说同一句。")
	doc := &model.CanonicalDocument{Book: model.Book{BookID: "b"}, Revision: model.Revision{RevisionID: "r"}, Sections: []model.Section{{SectionID: "s"}}, Blocks: []model.Block{body}, Footnotes: []model.Block{note}}
	seen := map[string]bool{}
	for _, tc := range []struct {
		b           model.Block
		start, base int
	}{{body, len("先说"), 0}, {body, len("先说同一句再说"), 0}, {note, len("注释也说"), len(body.NormText)}} {
		a, err := anchor.MintAnchorAt(doc, tc.b.BlockID, tc.start, tc.start+len(quote))
		check(t, err)
		if seen[a.AnchorID] || a.BlockID != tc.b.BlockID || a.NormOffsetHint != tc.base+tc.start || a.Exact != quote || !anchor.VerifyQuoteInBlock(doc, *a) {
			t.Fatal(a)
		}
		seen[a.AnchorID] = true
	}
}

func TestHumanWikiCitationPreservation(t *testing.T) {
	f := newBaseline(t)
	ctx := t.Context()
	id := f.add("礼物", chapters(1, "原文"))
	f.compile("full", false)
	page := f.page(id)
	aid := f.grounded(page, id, "礼物", "原文第0条。", "author", "endorse")
	edit := "人工批注"
	body := strings.Replace(page.Body, "author (endorse)", edit, 1)
	_, err := f.s.SaveWikiPage(ctx, id, body)
	check(t, err)
	for _, lock := range []bool{true, false} {
		p, err := f.s.ToggleWikiLock(ctx, id, lock)
		check(t, err)
		if p.Frontmatter.Locked != lock {
			t.Fatal(p)
		}
	}
	if r := f.compile("full", true); r.HumanPreserved == 0 {
		t.Fatal(r)
	}
	_, err = f.s.Reindex(ctx)
	check(t, err)
	got := f.page(id)
	if !strings.Contains(got.Body, edit+" “原文第0条。”[^1]") || got.Frontmatter.Anchors["1"] != aid || !strings.Contains(got.Body, "[^1]:") {
		t.Fatal(got.Body)
	}
	a, err := f.s.Meta.GetAnchor(ctx, aid)
	check(t, err)
	if a == nil || a.Status != model.AnchorActive || a.Exact != "原文第0条。" || a.BookID != id {
		t.Fatal(a)
	}
}

type libraryScale struct {
	Books, Sections, Blocks, Concepts, Cards                    int
	BuildDuration, SearchDuration, QueryDuration, StatsDuration time.Duration
}

// Each measurement starts with a fresh import. Build excludes import, and
// stats times a metadata and card census, independent of desktop rendering.
func MeasureLibraryScale(t testing.TB, books, sections int) libraryScale {
	t.Helper()
	f := newBaseline(t)
	ctx := t.Context()
	for i := range books {
		label := fmt.Sprintf("卷%d", i)
		f.add(label, chapters(sections, label))
	}
	var m libraryScale
	start := time.Now()
	f.compile("full", false)
	m.BuildDuration = time.Since(start)
	start = time.Now()
	hits, err := f.s.Search(ctx, storage.SearchQuery{Mode: storage.SearchHybrid, Query: "恩典", Limit: 5})
	m.SearchDuration = time.Since(start)
	mustBaseline(t, err)
	if len(hits) == 0 {
		t.Fatal("empty scale search")
	}
	start = time.Now()
	f.query("恩典")
	m.QueryDuration = time.Since(start)
	if !strings.Contains(f.p.question, "Section Cards") {
		t.Fatal("empty scale query")
	}
	start = time.Now()
	all, err := f.s.Meta.ListBooks(ctx)
	mustBaseline(t, err)
	m.Books = len(all)
	concepts, err := f.s.Meta.ListConcepts(ctx)
	mustBaseline(t, err)
	m.Concepts = len(concepts)
	for _, book := range all {
		secs, err := f.s.Meta.ListSections(ctx, book.BookID, book.ActiveRevID)
		mustBaseline(t, err)
		m.Sections += len(secs)
		for _, sec := range secs {
			blocks, err := f.s.Meta.ListSectionBlocks(ctx, sec.SectionID)
			mustBaseline(t, err)
			m.Blocks += len(blocks)
		}
		data, err := os.ReadFile(f.s.Lib.CardsPath(book.BookID))
		mustBaseline(t, err)
		dec := json.NewDecoder(bytes.NewReader(data))
		for dec.More() {
			var card model.SectionCard
			mustBaseline(t, dec.Decode(&card))
			m.Cards++
		}
	}
	m.StatsDuration = time.Since(start)
	if m.Books != books || m.Sections != books*sections || m.Cards != m.Sections || m.Blocks < m.Sections || m.Concepts == 0 {
		t.Fatalf("incomplete census: %+v", m)
	}
	return m
}

func TestMeasureLibraryScale(t *testing.T) {
	t.Logf("%+v", MeasureLibraryScale(t, 3, 4))
}

func BenchmarkLibraryScale(b *testing.B) {
	for _, size := range []int{4, 16} {
		b.Run(fmt.Sprintf("%dBooks", size), func(b *testing.B) {
			var m libraryScale
			var buildTime, searchTime, queryTime, statsTime time.Duration
			for b.Loop() {
				m = MeasureLibraryScale(b, size, 8)
				buildTime += m.BuildDuration
				searchTime += m.SearchDuration
				queryTime += m.QueryDuration
				statsTime += m.StatsDuration
			}
			for name, n := range map[string]int{"books": m.Books, "sections": m.Sections, "blocks": m.Blocks, "concepts": m.Concepts, "cards": m.Cards} {
				b.ReportMetric(float64(n), name)
			}
			for name, d := range map[string]time.Duration{"build": buildTime, "search": searchTime, "query": queryTime, "stats": statsTime} {
				b.ReportMetric(float64(d)/float64(b.N)/1e6, name+"-ms/op")
			}
		})
	}
}
