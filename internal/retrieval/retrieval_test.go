package retrieval

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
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

func TestBookCoverageExcludesNonContentSectionsAndLexicalCardHonesty(t *testing.T) {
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

	// Full cards: denominator excludes 3 skipped non-content sections.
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
	if it.Channel != "词法+卡片" {
		t.Fatalf("full-card channel = %q", it.Channel)
	}
	text := FormatCoverageSummary(cov, true)
	if !strings.Contains(text, "已抽取 2/2 节（跳过非正文 3 节）") || !strings.Contains(text, "卡片 2/2 节") || strings.Contains(text, "向量") {
		t.Fatalf("summary = %q", text)
	}

	// Partial cards: lexical stays full, card coverage is disclosed as partial.
	covPartial := BuildBookChannelCoverage(ctx, st, cardsOne, []string{"bk1"}, true)
	if len(covPartial) != 1 || covPartial[0].InterpretedSections != 1 || covPartial[0].EligibleSections != 2 {
		t.Fatalf("partial coverage = %+v", covPartial)
	}
	if !strings.Contains(covPartial[0].Channel, "部分卡片+全词法") {
		t.Fatalf("partial channel = %q", covPartial[0].Channel)
	}
	partialText := FormatCoverageSummary(covPartial, true)
	if !strings.Contains(partialText, "已抽取 1/2 节（跳过非正文 3 节）") || !strings.Contains(partialText, "抽样") {
		t.Fatalf("partial summary = %q", partialText)
	}

	// No cards: lexical only.
	covNone := BuildBookChannelCoverage(ctx, st, nil, []string{"bk1"}, true)
	if len(covNone) != 1 || covNone[0].Channel != "仅词法（未构建卡片）" {
		t.Fatalf("no-card coverage = %+v", covNone)
	}

	// index_only books report lexical-only regardless of cards.
	if got := coverageChannel(true, 5, 2, 2); got != "仅词法（index_only）" {
		t.Fatalf("index_only channel = %q", got)
	}
}
