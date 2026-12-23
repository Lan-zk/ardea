package retrieval

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/storage/sqlite"
)

func TestExtractUnicodeTermsSupportsGreekHebrewLatinCJK(t *testing.T) {
	terms := ExtractUnicodeTerms("什么是 λόγος 和 צדק 与 non-domination？")
	for _, want := range []string{"λόγος", "צדק", "non", "domination"} {
		if !slices.Contains(terms, want) {
			t.Fatalf("expected term %q in %v", want, terms)
		}
	}
}

func TestResolveSectionBlocksSelectsMatchingParagraphAndSignalsUnmatched(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "meta.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	b1 := model.Block{BlockID: "b1", BookID: "bk1", RevisionID: "r1", SectionID: "s1", Seq: 1, Kind: model.BlockParagraph, RawText: "这是导语段落，谈论一般的城邦背景。"}
	b2 := model.Block{BlockID: "b2", BookID: "bk1", RevisionID: "r1", SectionID: "s1", Seq: 2, Kind: model.BlockParagraph, RawText: "作者在此深入辨析 λόγος 与城邦正义的内在联系。"}
	b1.NormText, b1.NormToRaw = anchor.Normalize(b1.RawText)
	b2.NormText, b2.NormToRaw = anchor.Normalize(b2.RawText)

	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "bk1", Title: "政治学", ActiveRevID: "r1"},
		Revision: model.Revision{RevisionID: "r1", BookID: "bk1"},
		Sections: []model.Section{{SectionID: "s1", BookID: "bk1", RevisionID: "r1", Seq: 1, Title: "第一章", HeadingPath: []string{"第一章"}, BlockIDs: []string{"b1", "b2"}}},
		Blocks:   []model.Block{b1, b2},
	}
	if err := st.UpsertDocument(ctx, doc); err != nil {
		t.Fatal(err)
	}

	got, matched := ResolveSectionBlocks(ctx, st, "s1", "如何理解 λόγος？", 1)
	if !matched || len(got) != 1 || got[0].BlockID != "b2" {
		t.Fatalf("expected b2 matched=true, got matched=%v blocks=%+v", matched, got)
	}

	gotMiss, matchedMiss := ResolveSectionBlocks(ctx, st, "s1", "量子纠缠", 1)
	if matchedMiss || len(gotMiss) != 1 || gotMiss[0].BlockID != "b1" {
		t.Fatalf("expected fallback b1 with matched=false, got matched=%v blocks=%+v", matchedMiss, gotMiss)
	}
}

func TestContiguousHeadingSectionsAndArgumentBlocks(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "meta.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	b1 := model.Block{BlockID: "b1", BookID: "bk1", RevisionID: "r1", SectionID: "s1", Seq: 1, Kind: model.BlockParagraph, RawText: "有人主张自由就是完全没有规则。"}
	b2 := model.Block{BlockID: "b2", BookID: "bk1", RevisionID: "r1", SectionID: "s2", Seq: 2, Kind: model.BlockParagraph, RawText: "然而，作者反驳自由没有规则这一观点，指出法治才是前提。"}
	b3 := model.Block{BlockID: "b3", BookID: "bk1", RevisionID: "r1", SectionID: "s3", Seq: 3, Kind: model.BlockParagraph, RawText: "第二章转向探讨商业信用。"}
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "bk1", Title: "政治哲学", ActiveRevID: "r1"},
		Revision: model.Revision{RevisionID: "r1", BookID: "bk1"},
		Sections: []model.Section{
			{SectionID: "s1", BookID: "bk1", RevisionID: "r1", Seq: 1, Title: "第一章 自由", HeadingPath: []string{"第一章 自由"}, BlockIDs: []string{"b1"}},
			{SectionID: "s2", BookID: "bk1", RevisionID: "r1", Seq: 2, Title: "第一章 自由", HeadingPath: []string{"第一章 自由"}, BlockIDs: []string{"b2"}},
			{SectionID: "s3", BookID: "bk1", RevisionID: "r1", Seq: 3, Title: "第二章 信用", HeadingPath: []string{"第二章 信用"}, BlockIDs: []string{"b3"}},
		},
		Blocks: []model.Block{b1, b2, b3},
	}
	if err := st.UpsertDocument(ctx, doc); err != nil {
		t.Fatal(err)
	}

	secs, err := ContiguousHeadingSections(ctx, st, "bk1", "r1", "s1")
	if err != nil {
		t.Fatal(err)
	}
	if len(secs) != 2 || secs[0].SectionID != "s1" || secs[1].SectionID != "s2" {
		t.Fatalf("expected s1+s2 contiguous sections, got %+v", secs)
	}

	picked, _ := SelectArgumentBlocks(ctx, st, secs, "自由没有规则", 2)
	if len(picked) != 2 {
		t.Fatalf("expected 2 complementary argument blocks across split sections, got %+v", picked)
	}
}

func TestResolveSectionBlockMatchPreservesSectionAndMatchKind(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "meta.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	b1 := model.Block{BlockID: "b1", BookID: "bk1", RevisionID: "r1", SectionID: "s1", Seq: 1, Kind: model.BlockParagraph, RawText: "这是导语段落，谈论城邦背景。"}
	b2 := model.Block{BlockID: "b2", BookID: "bk1", RevisionID: "r1", SectionID: "s1", Seq: 2, Kind: model.BlockParagraph, RawText: "作者辨析 λόγος 与城邦正义。"}
	b1.NormText, b1.NormToRaw = anchor.Normalize(b1.RawText)
	b2.NormText, b2.NormToRaw = anchor.Normalize(b2.RawText)
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "bk1", Title: "政治学", ActiveRevID: "r1"},
		Revision: model.Revision{RevisionID: "r1", BookID: "bk1"},
		Sections: []model.Section{{SectionID: "s1", BookID: "bk1", RevisionID: "r1", Seq: 1, Title: "第一章", HeadingPath: []string{"第一章"}, BlockIDs: []string{"b1", "b2"}}},
		Blocks:   []model.Block{b1, b2},
	}
	if err := st.UpsertDocument(ctx, doc); err != nil {
		t.Fatal(err)
	}

	matched := ResolveSectionBlockMatch(ctx, st, " s1 ", "如何理解 λόγος？", 1)
	if !matched.Matched || matched.MatchKind != MatchKindBlock || matched.SectionID != "s1" {
		t.Fatalf("matched result = %+v", matched)
	}
	if len(matched.Blocks) != 1 || matched.Blocks[0].BlockID != "b2" {
		t.Fatalf("matched blocks = %+v", matched.Blocks)
	}

	nav := ResolveSectionBlockMatch(ctx, st, "s1", "量子纠缠", 1)
	if nav.Matched || nav.MatchKind != MatchKindSectionNav {
		t.Fatalf("navigation-only result must not claim a match: %+v", nav)
	}
	if nav.SectionID != "s1" {
		t.Fatalf("navigation-only result must preserve section_id, got %q", nav.SectionID)
	}
	if len(nav.Blocks) != 1 || nav.Blocks[0].BlockID != "b1" {
		t.Fatalf("navigation-only fallback = %+v", nav.Blocks)
	}

	// Backward-compatible wrapper must mirror the structured result.
	legacyBlocks, legacyMatched := ResolveSectionBlocks(ctx, st, "s1", "量子纠缠", 1)
	if legacyMatched || len(legacyBlocks) != 1 || legacyBlocks[0].BlockID != "b1" {
		t.Fatalf("legacy wrapper drifted: matched=%v blocks=%+v", legacyMatched, legacyBlocks)
	}

	// Missing/empty section IDs still preserve identity and stay navigation-only.
	if empty := ResolveSectionBlockMatch(ctx, st, "", "q", 1); empty.Matched || empty.MatchKind != MatchKindSectionNav || empty.SectionID != "" {
		t.Fatalf("empty section result = %+v", empty)
	}
	if missing := ResolveSectionBlockMatch(ctx, st, "missing", "q", 1); missing.Matched || missing.MatchKind != MatchKindSectionNav || missing.SectionID != "missing" || len(missing.Blocks) != 0 {
		t.Fatalf("missing section result = %+v", missing)
	}
}

type testVectorIndex struct {
	present map[string]bool
	meta    storage.VectorSpaceMeta
}

func (v *testVectorIndex) Close() error                                      { return nil }
func (v *testVectorIndex) Upsert(string, []float32, map[string]string) error { return nil }
func (v *testVectorIndex) DeleteByBook(string) error                         { return nil }
func (v *testVectorIndex) Search([]float32, int, []string) ([]storage.SearchHit, error) {
	return nil, nil
}
func (v *testVectorIndex) Save() error                         { return nil }
func (v *testVectorIndex) Len() int                            { return len(v.present) }
func (v *testVectorIndex) Has(id string) bool                  { return v.present[id] }
func (v *testVectorIndex) Provenance() storage.VectorSpaceMeta { return v.meta }
func (v *testVectorIndex) SetProvenance(m storage.VectorSpaceMeta) error {
	v.meta = m
	return nil
}

func TestBookCoverageExcludesNonContentSectionsAndVectorHonesty(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "meta.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	mkBlock := func(id, secID, text string) model.Block {
		b := model.Block{BlockID: id, BookID: "bk1", RevisionID: "r1", SectionID: secID, Seq: 1, Kind: model.BlockParagraph, RawText: text}
		b.NormText, b.NormToRaw = anchor.Normalize(b.RawText)
		return b
	}
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "bk1", Title: "覆盖测试书", ActiveRevID: "r1"},
		Revision: model.Revision{RevisionID: "r1", BookID: "bk1"},
		Sections: []model.Section{
			{SectionID: "s1", BookID: "bk1", RevisionID: "r1", Seq: 1, Title: "第一章 自由", HeadingPath: []string{"第一章 自由"}, BlockIDs: []string{"b1"}},
			{SectionID: "s2", BookID: "bk1", RevisionID: "r1", Seq: 2, Title: "第二章 法治", HeadingPath: []string{"第二章 法治"}, BlockIDs: []string{"b2"}},
			{SectionID: "s3", BookID: "bk1", RevisionID: "r1", Seq: 3, Title: "参考文献", HeadingPath: []string{"参考文献"}, Zone: "bibliography", BlockIDs: []string{"b3"}},
			{SectionID: "s4", BookID: "bk1", RevisionID: "r1", Seq: 4, Title: "索引", HeadingPath: []string{"索引"}, Zone: "index", BlockIDs: []string{"b4"}},
			{SectionID: "s5", BookID: "bk1", RevisionID: "r1", Seq: 5, Title: "目录", HeadingPath: []string{"目录"}, BlockIDs: []string{"b5"}},
		},
		Blocks: []model.Block{
			mkBlock("b1", "s1", "自由与法则的关系。"),
			mkBlock("b2", "s2", "法治是自由的前提。"),
			mkBlock("b3", "s3", "参考文献条目。"),
			mkBlock("b4", "s4", "索引条目。"),
			mkBlock("b5", "s5", "目录条目。"),
		},
	}
	if err := st.UpsertDocument(ctx, doc); err != nil {
		t.Fatal(err)
	}
	cardsOne := []model.SectionCard{{BookID: "bk1", SectionID: "s1"}}
	cardsBoth := []model.SectionCard{{BookID: "bk1", SectionID: "s1"}, {BookID: "bk1", SectionID: "s2"}}

	// Card-only (no vector index): denominator excludes 3 skipped non-content sections,
	// and vector state is explicitly unknown rather than inferred from card counts.
	cov := BuildBookChannelCoverage(ctx, st, cardsBoth, []string{"bk1"}, true)
	if len(cov) != 1 {
		t.Fatalf("coverage len = %d", len(cov))
	}
	it := cov[0]
	if it.TotalSections != 5 || it.EligibleSections != 2 || it.SkippedSections != 3 {
		t.Fatalf("denominator fields = total %d eligible %d skipped %d", it.TotalSections, it.EligibleSections, it.SkippedSections)
	}
	if it.ParsedSections != 2 || it.LexicalIndexed != 2 || it.InterpretedSections != 2 {
		t.Fatalf("parsed/lexical/interpreted = %d/%d/%d", it.ParsedSections, it.LexicalIndexed, it.InterpretedSections)
	}
	if it.VectorKnown || it.VectorIndexed != 0 {
		t.Fatalf("card-only coverage must not claim known vectors: %+v", it)
	}
	if strings.Contains(it.Channel, "语义+词法（向量") && !strings.Contains(it.Channel, "向量未核验") {
		t.Fatalf("card-only channel falsely claims vector readiness: %q", it.Channel)
	}
	text := FormatCoverageSummary(cov, true)
	if !strings.Contains(text, "已抽取 2/2 节（跳过非正文 3 节）") || !strings.Contains(text, "向量未核验") {
		t.Fatalf("summary not honest about skipped sections/vector: %q", text)
	}

	// Vector-backed: only s1 is actually present in the vector index even though both
	// eligible sections have cards. VectorIndexed must reflect the vector index, not cards.
	vec := &testVectorIndex{present: map[string]bool{"s1": true, "s3": true, "s4": true}}
	covVec := BuildBookChannelCoverageWithVector(ctx, st, vec, cardsBoth, []string{"bk1"}, true)
	if len(covVec) != 1 {
		t.Fatalf("vector coverage len = %d", len(covVec))
	}
	itVec := covVec[0]
	if !itVec.VectorKnown || itVec.VectorIndexed != 1 || itVec.EligibleSections != 2 {
		t.Fatalf("vector coverage = %+v (skipped sections or cards must not count as vectors)", itVec)
	}
	if !strings.Contains(itVec.Channel, "部分语义+全词法（向量 1/2 节）") {
		t.Fatalf("vector channel = %q", itVec.Channel)
	}
	vecText := FormatCoverageSummary(covVec, true)
	if !strings.Contains(vecText, "向量 1/2 节") || strings.Contains(vecText, "向量未核验") {
		t.Fatalf("vector summary = %q", vecText)
	}

	// A vector index missing both eligible sections must not be reported as semantic.
	emptyVec := &testVectorIndex{present: map[string]bool{"s3": true}}
	covEmpty := BuildBookChannelCoverageWithVector(ctx, st, emptyVec, cardsOne, []string{"bk1"}, true)
	if len(covEmpty) != 1 || !covEmpty[0].VectorKnown || covEmpty[0].VectorIndexed != 0 {
		t.Fatalf("empty vector coverage = %+v", covEmpty)
	}
	if !strings.Contains(covEmpty[0].Channel, "有卡片但无向量索引") {
		t.Fatalf("empty vector channel = %q", covEmpty[0].Channel)
	}

	// Nil vector behaves like card-only BuildBookChannelCoverage.
	covNil := BuildBookChannelCoverageWithVector(ctx, st, nil, cardsOne, []string{"bk1"}, true)
	if len(covNil) != 1 || covNil[0].VectorKnown || covNil[0].InterpretedSections != 1 || covNil[0].EligibleSections != 2 {
		t.Fatalf("nil-vector coverage = %+v", covNil)
	}
	nilText := FormatCoverageSummary(covNil, true)
	if !strings.Contains(nilText, "已抽取 1/2 节（跳过非正文 3 节）") || !strings.Contains(nilText, "抽样") {
		t.Fatalf("nil-vector summary = %q", nilText)
	}
}

func TestFilterSemanticEligibleBooksUnknownIDSkipsSemanticSearch(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(filepath.Join(t.TempDir(), "meta.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "bk1", Title: "政治哲学", ActiveRevID: "r1"},
		Revision: model.Revision{RevisionID: "r1", BookID: "bk1"},
		Sections: []model.Section{{SectionID: "s1", BookID: "bk1", RevisionID: "r1", Seq: 1, Title: "第一章", BlockIDs: []string{"b1"}}},
		Blocks:   []model.Block{{BlockID: "b1", BookID: "bk1", RevisionID: "r1", SectionID: "s1", Seq: 1, Kind: model.BlockParagraph, RawText: "正文"}},
	}
	if err := st.UpsertDocument(ctx, doc); err != nil {
		t.Fatal(err)
	}

	elig, idxCnt, err := FilterSemanticEligibleBooks(ctx, st, []string{"b_nonexistent"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if idxCnt != 0 || len(elig) != 0 {
		t.Fatalf("expected empty eligible and idxCnt=0, got elig=%v idxCnt=%d", elig, idxCnt)
	}
	if !ShouldSkipSemanticSearch(true, elig, idxCnt) {
		t.Fatal("expected ShouldSkipSemanticSearch=true when restricted scope matches no books")
	}
	eligUnres, idxUnres, err := FilterSemanticEligibleBooks(ctx, st, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if eligUnres != nil || ShouldSkipSemanticSearch(false, eligUnres, idxUnres) {
		t.Fatalf("expected unrestricted non-index_only library to allow semantic search, got elig=%v idx=%d", eligUnres, idxUnres)
	}
}
