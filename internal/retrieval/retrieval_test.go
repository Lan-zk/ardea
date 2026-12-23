package retrieval

import (
	"context"
	"path/filepath"
	"slices"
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
