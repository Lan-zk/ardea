package pipeline

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/retrieval"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/storage/sqlite"
)

type queryFixLexicalIndex struct {
	hits []storage.SearchHit
	err  error
}

func (q *queryFixLexicalIndex) Close() error      { return nil }
func (q *queryFixLexicalIndex) AddTerms([]string) {}
func (q *queryFixLexicalIndex) IndexDocument(context.Context, *model.CanonicalDocument, map[string][]string) error {
	return nil
}
func (q *queryFixLexicalIndex) DeleteBook(context.Context, string) error { return nil }
func (q *queryFixLexicalIndex) Search(context.Context, storage.SearchQuery) ([]storage.SearchHit, error) {
	return append([]storage.SearchHit(nil), q.hits...), q.err
}

type queryFixStubProvider struct {
	answer     string
	lastReq    llm.ChatRequest
	chatCalls  int
	embedCalls int
}

func (p *queryFixStubProvider) ChatText(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	p.lastReq = req
	p.chatCalls++
	ans := p.answer
	if ans == "" {
		ans = "基于导航线索整理的回答。"
	}
	return &llm.ChatResponse{Content: ans, Model: req.Model}, nil
}

func (p *queryFixStubProvider) ChatJSON(_ context.Context, req llm.ChatRequest, _ any) (*llm.ChatResponse, error) {
	return p.ChatText(context.Background(), req)
}

func (p *queryFixStubProvider) Embed(_ context.Context, texts []string) ([][]float32, error) {
	p.embedCalls++
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0, 0}
	}
	return out, nil
}

func (p *queryFixStubProvider) EstimateCost(string, int, int) float64 { return 0 }

func (p *queryFixStubProvider) lastUserPrompt() string {
	for i := len(p.lastReq.Messages) - 1; i >= 0; i-- {
		if p.lastReq.Messages[i].Role == "user" {
			return p.lastReq.Messages[i].Content
		}
	}
	return ""
}

type queryFixVectorIndex struct {
	present map[string]bool
}

func (v *queryFixVectorIndex) Close() error                                      { return nil }
func (v *queryFixVectorIndex) Upsert(string, []float32, map[string]string) error { return nil }
func (v *queryFixVectorIndex) DeleteByBook(string) error                         { return nil }
func (v *queryFixVectorIndex) Search([]float32, int, []string) ([]storage.SearchHit, error) {
	return nil, nil
}
func (v *queryFixVectorIndex) Save() error                         { return nil }
func (v *queryFixVectorIndex) Len() int                            { return len(v.present) }
func (v *queryFixVectorIndex) Has(id string) bool                  { return v.present[id] }
func (v *queryFixVectorIndex) Provenance() storage.VectorSpaceMeta { return storage.VectorSpaceMeta{} }
func (v *queryFixVectorIndex) SetProvenance(storage.VectorSpaceMeta) error {
	return nil
}

func queryFixBlock(bookID, revID, secID, blockID string, seq int, kind model.BlockKind, text string) model.Block {
	b := model.Block{BlockID: blockID, BookID: bookID, RevisionID: revID, SectionID: secID, Seq: seq, Kind: kind, RawText: text}
	b.NormText, b.NormToRaw = anchor.Normalize(text)
	return b
}

func setupQueryFixEngine(t *testing.T, hits []storage.SearchHit) (*Engine, *queryFixStubProvider, storage.MetaStore) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	lib, err := library.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	st, err := sqlite.Open(filepath.Join(root, "meta.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "bk1", Title: "自由论", ActiveRevID: "r1"},
		Revision: model.Revision{RevisionID: "r1", BookID: "bk1"},
		Sections: []model.Section{
			{SectionID: "s1", BookID: "bk1", RevisionID: "r1", Seq: 1, Title: "第一章 自由", HeadingPath: []string{"第一章 自由"}, BlockIDs: []string{"b1", "b2", "fn1"}},
			{SectionID: "s2", BookID: "bk1", RevisionID: "r1", Seq: 2, Title: "第一章 自由", HeadingPath: []string{"第一章 自由"}, BlockIDs: []string{"b3"}},
			{SectionID: "s3", BookID: "bk1", RevisionID: "r1", Seq: 3, Title: "第二章 法治", HeadingPath: []string{"第二章 法治"}, BlockIDs: []string{"b4"}},
			{SectionID: "s4", BookID: "bk1", RevisionID: "r1", Seq: 4, Title: "参考文献", HeadingPath: []string{"参考文献"}, Zone: "bibliography", BlockIDs: []string{"b5"}},
			{SectionID: "s5", BookID: "bk1", RevisionID: "r1", Seq: 5, Title: "目录", HeadingPath: []string{"目录"}, BlockIDs: []string{"b6"}},
		},
		Blocks: []model.Block{
			queryFixBlock("bk1", "r1", "s1", "b1", 1, model.BlockParagraph, "有人主张自由就是完全没有规则。"),
			queryFixBlock("bk1", "r1", "s1", "b2", 2, model.BlockParagraph, "作者在此深入辨析 λόγος 与城邦正义的内在联系。"),
			queryFixBlock("bk1", "r1", "s1", "fn1", 10, model.BlockFootnote, "脚注：参见密尔《论自由》相关章节。"),
			queryFixBlock("bk1", "r1", "s2", "b3", 3, model.BlockParagraph, "然而，作者反驳自由没有规则这一观点，指出法治才是前提。"),
			queryFixBlock("bk1", "r1", "s3", "b4", 4, model.BlockParagraph, "法治保障自由。"),
			queryFixBlock("bk1", "r1", "s4", "b5", 5, model.BlockParagraph, "参考文献条目。"),
			queryFixBlock("bk1", "r1", "s5", "b6", 6, model.BlockParagraph, "目录条目。"),
		},
	}
	for i := range doc.Blocks {
		if doc.Blocks[i].BlockID == "b1" {
			doc.Blocks[i].FootnoteRefs = []model.FootnoteRef{{Label: "1", FootnoteID: "fn1"}}
		}
	}
	if err := st.UpsertDocument(ctx, doc); err != nil {
		t.Fatal(err)
	}
	lex := &queryFixLexicalIndex{hits: hits}
	prov := &queryFixStubProvider{}
	eng := NewEngine(lib, st, lex, nil, prov, nil)
	return eng, prov, st
}

func TestQueryBlockCandidatesSeparateSectionNavigationFromMatchedBlocks(t *testing.T) {
	ctx := context.Background()

	// Zero-overlap section hit must stay navigation-only with SectionID preserved.
	eng, _, _ := setupQueryFixEngine(t, []storage.SearchHit{
		{Kind: "section", BookID: "bk1", SectionID: "s2"},
	})
	cands, err := eng.queryBlockCandidatesScoped(ctx, "量子纠缠", "量子纠缠", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 {
		t.Fatalf("expected 1 nav candidate, got %+v", cands)
	}
	if cands[0].MatchKind != retrieval.MatchKindSectionNav || cands[0].SectionID != "s2" || cands[0].BlockID != "b3" {
		t.Fatalf("nav candidate drifted: %+v", cands[0])
	}
	resolved := eng.bestSectionBlock(ctx, "s2", "量子纠缠")
	if resolved.MatchKind != retrieval.MatchKindSectionNav || resolved.SectionID != "s2" || resolved.BlockID != "b3" {
		t.Fatalf("bestSectionBlock nav drifted: %+v", resolved)
	}
	if got := eng.bestBlockID(ctx, "s2", "量子纠缠"); got != "b3" {
		t.Fatalf("bestBlockID = %q, want b3", got)
	}
	ids, err := eng.queryBlockIDsScoped(ctx, "量子纠缠", "量子纠缠", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != "b3" {
		t.Fatalf("queryBlockIDsScoped projection = %v, want [b3]", ids)
	}

	// Genuine in-section match reports matched_block.
	engMatched, _, _ := setupQueryFixEngine(t, []storage.SearchHit{
		{Kind: "section", BookID: "bk1", SectionID: "s1"},
	})
	matchedCands, err := engMatched.queryBlockCandidatesScoped(ctx, "λόγος", "λόγος", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(matchedCands) != 1 || matchedCands[0].MatchKind != retrieval.MatchKindBlock || matchedCands[0].BlockID != "b2" || matchedCands[0].SectionID != "" {
		t.Fatalf("matched candidate = %+v", matchedCands)
	}
	matchedResolved := engMatched.bestSectionBlock(ctx, "s1", "λόγος")
	if matchedResolved.MatchKind != retrieval.MatchKindBlock || matchedResolved.SectionID != "s1" || matchedResolved.BlockID != "b2" {
		t.Fatalf("bestSectionBlock matched = %+v", matchedResolved)
	}

	// Fusion keeps a matched block hit and a zero-overlap navigation-only section hit distinct.
	engBoth, _, _ := setupQueryFixEngine(t, []storage.SearchHit{
		{Kind: "block", BookID: "bk1", BlockID: "b2", DocID: "b2"},
		{Kind: "section", BookID: "bk1", SectionID: "s2"},
	})
	both, err := engBoth.queryBlockCandidatesScoped(ctx, "λόγος", "λόγος", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	var sawMatched, sawNav bool
	for _, c := range both {
		if c.MatchKind == retrieval.MatchKindBlock && c.BlockID == "b2" {
			sawMatched = true
		}
		if c.MatchKind == retrieval.MatchKindSectionNav && c.BlockID == "b3" && c.SectionID == "s2" {
			sawNav = true
		}
	}
	if !sawMatched || !sawNav || len(both) != 2 {
		t.Fatalf("expected distinct matched b2 + nav b3(s2), got %+v", both)
	}

	// Same body[0] arriving as both a matched block hit and a nav-only section hit must
	// remain two distinguishable fusion entries (never collapsed into an ordinary hit).
	engCollide, _, _ := setupQueryFixEngine(t, []storage.SearchHit{
		{Kind: "section", BookID: "bk1", SectionID: "s1"},
		{Kind: "block", BookID: "bk1", BlockID: "b1", DocID: "b1"},
	})
	collide, err := engCollide.queryBlockCandidatesScoped(ctx, "量子纠缠", "量子纠缠", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	var seenNav, seenMatched int
	for _, c := range collide {
		if c.BlockID != "b1" {
			continue
		}
		switch c.MatchKind {
		case retrieval.MatchKindSectionNav:
			if c.SectionID != "s1" {
				t.Fatalf("nav entry lost section id: %+v", c)
			}
			seenNav++
		case retrieval.MatchKindBlock:
			seenMatched++
		}
	}
	if seenNav != 1 || seenMatched != 1 {
		t.Fatalf("expected nav + matched b1 to stay distinct, got %+v", collide)
	}
}

func TestQueryNavigationOnlyContextLabeledAndCoverageHonest(t *testing.T) {
	ctx := context.Background()
	eng, prov, _ := setupQueryFixEngine(t, []storage.SearchHit{
		{Kind: "section", BookID: "bk1", SectionID: "s2"},
	})
	res, err := eng.Query(ctx, QueryOptions{Question: "量子纠缠"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.QueryRefs) != 0 {
		t.Fatalf("navigation-only window must not mint qrefs: %+v", res.QueryRefs)
	}
	prompt := prov.lastUserPrompt()
	for _, want := range []string{
		"章节级语义导航",
		"section_navigation_only",
		"命中类型：章节级语义导航",
		"命中段（导航线索 block=b3）",
		"section_id=s2",
		"read_section(book_id=bk1, section_id=s2)",
		"已抽取 0/3 节（跳过非正文 2 节）",
		"向量未核验",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
	for _, unwanted := range []string{
		"整段引用=[^qref_",
		"可用锚点：[^",
		"命中段（block=",
	} {
		if strings.Contains(prompt, unwanted) {
			t.Fatalf("navigation-only prompt must not contain %q:\n%s", unwanted, prompt)
		}
	}
}

func TestQueryMatchedBlockKeepsContiguousArgumentExpansionAndFootnotes(t *testing.T) {
	ctx := context.Background()
	eng, prov, _ := setupQueryFixEngine(t, []storage.SearchHit{
		{Kind: "block", BookID: "bk1", BlockID: "b1", DocID: "b1"},
	})
	if _, err := eng.Query(ctx, QueryOptions{Question: "自由没有规则"}); err != nil {
		t.Fatal(err)
	}
	prompt := prov.lastUserPrompt()
	for _, want := range []string{
		"有人主张自由就是完全没有规则。",
		"然而，作者反驳自由没有规则这一观点，指出法治才是前提。",
		"脚注（独立作者未确认，关联节",
		"脚注：参见密尔《论自由》相关章节。",
		"命中段（block=",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("matched prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "章节级语义导航") || strings.Contains(prompt, "section_navigation_only") {
		t.Fatalf("matched block prompt must not be labeled navigation-only:\n%s", prompt)
	}
}

func TestQueryContextCoverageUsesVectorIndexWhenPresent(t *testing.T) {
	ctx := context.Background()
	eng, _, _ := setupQueryFixEngine(t, nil)
	eng.Vector = &queryFixVectorIndex{present: map[string]bool{"s1": true, "s4": true}}
	text := eng.queryPromptContextScopedWithQRefs(ctx, nil, false, nil, nil, nil, nil, nil, nil)
	if !strings.Contains(text, "已抽取 0/3 节（跳过非正文 2 节）") {
		t.Fatalf("coverage denominator/skipped wrong:\n%s", text)
	}
	if !strings.Contains(text, "向量 1/3 节") || strings.Contains(text, "向量未核验") {
		t.Fatalf("coverage should reflect probed vector index (skipped sections excluded):\n%s", text)
	}
}
