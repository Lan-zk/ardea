package anchor_test

import (
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
)

func mintAtTestBlock(id, sectionID, raw, pageLabel string) model.Block {
	norm, spans := anchor.Normalize(raw)
	return model.Block{
		BlockID:   id,
		SectionID: sectionID,
		RawText:   raw,
		NormText:  norm,
		NormToRaw: spans,
		PageLabel: pageLabel,
	}
}

func lastRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[len(r)-n:]
	}
	return string(r)
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

func TestMintAnchorAtSelectsRequestedOccurrence(t *testing.T) {
	raw := "前文出现重复短语，中间说明，重复短语，后文结束。"
	phrase := "重复短语"
	first := strings.Index(raw, phrase)
	second := first + len(phrase) + strings.Index(raw[first+len(phrase):], phrase)
	if first < 0 || second <= first {
		t.Fatalf("bad fixture offsets: first=%d second=%d", first, second)
	}

	block := mintAtTestBlock("blk_1", "sec_1", raw, "p. 12")
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b_1", Title: "Book"},
		Revision: model.Revision{RevisionID: "rev_1"},
		Sections: []model.Section{{SectionID: "sec_1", HeadingPath: []string{"第一章", "第二节"}}},
		Blocks:   []model.Block{block},
	}

	a, err := anchor.MintAnchorAt(doc, "blk_1", second, second+len(phrase))
	if err != nil {
		t.Fatalf("MintAnchorAt second occurrence: %v", err)
	}
	if a.Exact != phrase || a.Status != model.AnchorActive {
		t.Fatalf("unexpected exact/status: %+v", a)
	}
	if a.BookID != "b_1" || a.RevisionID != "rev_1" || a.SectionID != "sec_1" || a.BlockID != "blk_1" || a.PageLabel != "p. 12" {
		t.Fatalf("unexpected location metadata: %+v", a)
	}
	if len(a.SectionPath) != 2 || a.SectionPath[0] != "第一章" || a.SectionPath[1] != "第二节" {
		t.Fatalf("unexpected section path: %+v", a.SectionPath)
	}
	if !strings.HasPrefix(a.AnchorID, "a_") || len(a.AnchorID) != len("a_")+32 {
		t.Fatalf("unexpected anchor id format: %q", a.AnchorID)
	}

	normSection, _ := anchor.Normalize(raw)
	normPhrase, _ := anchor.Normalize(phrase)
	firstAt := strings.Index(normSection, normPhrase)
	wantAt := strings.LastIndex(normSection, normPhrase)
	if firstAt < 0 || wantAt <= firstAt {
		t.Fatalf("bad normalized offsets: first=%d second=%d in %q", firstAt, wantAt, normSection)
	}
	if a.NormOffsetHint != wantAt {
		t.Fatalf("NormOffsetHint = %d, want %d", a.NormOffsetHint, wantAt)
	}
	if a.Prefix != normSection[:wantAt] {
		t.Fatalf("Prefix = %q, want %q", a.Prefix, normSection[:wantAt])
	}
	if a.Suffix != normSection[wantAt+len(normPhrase):] {
		t.Fatalf("Suffix = %q, want %q", a.Suffix, normSection[wantAt+len(normPhrase):])
	}
	if !anchor.VerifyQuoteInBlock(doc, *a) {
		t.Fatal("MintAnchorAt result should verify in block")
	}

	// Same input yields a deterministic AnchorID.
	again, err := anchor.MintAnchorAt(doc, "blk_1", second, second+len(phrase))
	if err != nil || again.AnchorID != a.AnchorID || again.NormOffsetHint != a.NormOffsetHint {
		t.Fatalf("AnchorID not deterministic: %+v vs %+v, err=%v", a, again, err)
	}

	// The first occurrence gets a distinct offset and AnchorID.
	atFirst, err := anchor.MintAnchorAt(doc, "blk_1", first, first+len(phrase))
	if err != nil {
		t.Fatalf("MintAnchorAt first occurrence: %v", err)
	}
	if atFirst.NormOffsetHint != firstAt || atFirst.AnchorID == a.AnchorID {
		t.Fatalf("first occurrence should differ from second: %+v vs %+v", atFirst, a)
	}
}

func TestMintAnchorAtBlockAndFootnoteOffsets(t *testing.T) {
	longPrefix := strings.Repeat("甲", 50)
	longSuffix := strings.Repeat("乙", 50)
	raw1 := "开篇段落主题词结束。"
	raw2 := longPrefix + "主题词" + longSuffix
	raw3 := "脚注主题词说明。"
	b1 := mintAtTestBlock("blk_1", "sec_1", raw1, "p. 1")
	b2 := mintAtTestBlock("blk_2", "sec_1", raw2, "p. 2")
	f1 := mintAtTestBlock("fn_1", "sec_1", raw3, "p. 3")
	doc := &model.CanonicalDocument{
		Book:      model.Book{BookID: "b_1", Title: "Book"},
		Revision:  model.Revision{RevisionID: "rev_1"},
		Sections:  []model.Section{{SectionID: "sec_1", HeadingPath: []string{"第一章"}}},
		Blocks:    []model.Block{b1, b2},
		Footnotes: []model.Block{f1},
	}

	idx2 := strings.Index(raw2, "主题词")
	a2, err := anchor.MintAnchorAt(doc, "blk_2", idx2, idx2+len("主题词"))
	if err != nil {
		t.Fatalf("MintAnchorAt second block: %v", err)
	}
	wantAt2 := len(b1.NormText) + strings.Index(b2.NormText, "主题词")
	if a2.NormOffsetHint != wantAt2 {
		t.Fatalf("second block NormOffsetHint = %d, want %d", a2.NormOffsetHint, wantAt2)
	}
	if a2.Prefix != strings.Repeat("甲", 40) || len([]rune(a2.Prefix)) != 40 {
		t.Fatalf("Prefix = %q (runes=%d), want 40 甲", a2.Prefix, len([]rune(a2.Prefix)))
	}
	if a2.Suffix != strings.Repeat("乙", 40) || len([]rune(a2.Suffix)) != 40 {
		t.Fatalf("Suffix = %q (runes=%d), want 40 乙", a2.Suffix, len([]rune(a2.Suffix)))
	}

	idx3 := strings.Index(raw3, "主题词")
	a3, err := anchor.MintAnchorAt(doc, "fn_1", idx3, idx3+len("主题词"))
	if err != nil {
		t.Fatalf("MintAnchorAt footnote: %v", err)
	}
	wantAt3 := len(b1.NormText) + len(b2.NormText) + strings.Index(f1.NormText, "主题词")
	if a3.NormOffsetHint != wantAt3 {
		t.Fatalf("footnote NormOffsetHint = %d, want %d", a3.NormOffsetHint, wantAt3)
	}
	if a3.BlockID != "fn_1" || a3.Status != model.AnchorActive || a3.Exact != "主题词" {
		t.Fatalf("unexpected footnote anchor: %+v", a3)
	}
	sectionNorm := b1.NormText + b2.NormText + f1.NormText
	if want := lastRunes(sectionNorm[:wantAt3], 40); a3.Prefix != want {
		t.Fatalf("footnote Prefix = %q, want %q", a3.Prefix, want)
	}
	if want := firstRunes(sectionNorm[wantAt3+len("主题词"):], 40); a3.Suffix != want {
		t.Fatalf("footnote Suffix = %q, want %q", a3.Suffix, want)
	}
}

func TestMintAnchorAtNormalizesWhitespaceInRange(t *testing.T) {
	raw := "A  共同  B"
	start := strings.Index(raw, "共同") - 2
	end := strings.Index(raw, "共同") + len("共同") + 2
	block := mintAtTestBlock("blk_1", "sec_1", raw, "")
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b_1"},
		Revision: model.Revision{RevisionID: "rev_1"},
		Sections: []model.Section{{SectionID: "sec_1"}},
		Blocks:   []model.Block{block},
	}
	a, err := anchor.MintAnchorAt(doc, "blk_1", start, end)
	if err != nil {
		t.Fatalf("MintAnchorAt: %v", err)
	}
	if a.Exact != raw[start:end] {
		t.Fatalf("Exact = %q, want raw slice %q", a.Exact, raw[start:end])
	}
	if a.NormOffsetHint != len("A") {
		t.Fatalf("NormOffsetHint = %d, want 1", a.NormOffsetHint)
	}
	if a.Prefix != "A" || a.Suffix != "B" {
		t.Fatalf("Prefix/Suffix = %q/%q, want A/B", a.Prefix, a.Suffix)
	}
}

func TestMintAnchorAtRejectsInvalidInput(t *testing.T) {
	raw := "甲乙"
	block := mintAtTestBlock("blk_1", "sec_1", raw, "p. 1")
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b_1"},
		Revision: model.Revision{RevisionID: "rev_1"},
		Sections: []model.Section{{SectionID: "sec_1"}},
		Blocks:   []model.Block{block},
	}
	cases := []struct {
		name     string
		doc      *model.CanonicalDocument
		blockID  string
		rawStart int
		rawEnd   int
	}{
		{"nil doc", nil, "blk_1", 0, len("甲")},
		{"empty block id", doc, "   ", 0, len("甲")},
		{"unknown block", doc, "missing", 0, len("甲")},
		{"negative start", doc, "blk_1", -1, len("甲")},
		{"end past raw", doc, "blk_1", 0, len(raw) + 1},
		{"empty range", doc, "blk_1", 0, 0},
		{"reversed range", doc, "blk_1", len("甲"), 0},
		{"split utf8 start", doc, "blk_1", 1, len("甲")},
		{"split utf8 end", doc, "blk_1", 0, len("甲") + 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if a, err := anchor.MintAnchorAt(tc.doc, tc.blockID, tc.rawStart, tc.rawEnd); err == nil {
				t.Fatalf("expected error, got anchor %+v", a)
			}
		})
	}

	t.Run("whitespace only", func(t *testing.T) {
		wsBlock := mintAtTestBlock("blk_ws", "sec_1", "a   b", "")
		wsDoc := &model.CanonicalDocument{
			Book:     model.Book{BookID: "b_1"},
			Revision: model.Revision{RevisionID: "rev_1"},
			Sections: []model.Section{{SectionID: "sec_1"}},
			Blocks:   []model.Block{wsBlock},
		}
		if a, err := anchor.MintAnchorAt(wsDoc, "blk_ws", 1, 4); err == nil {
			t.Fatalf("expected empty normalized quote to fail, got %+v", a)
		}
	})
}

func TestMintAnchorAtFootnoteBeyondBody(t *testing.T) {
	doc := &model.CanonicalDocument{Blocks: []model.Block{mintAtTestBlock("body", "s", "body", "")}, Footnotes: []model.Block{
		mintAtTestBlock("f1", "s", "first", ""), mintAtTestBlock("f2", "s", "second", ""), mintAtTestBlock("f3", "s", "third", ""),
	}}
	a, err := anchor.MintAnchorAt(doc, "f3", 0, 5)
	if err != nil || a.BlockID != "f3" || a.Exact != "third" {
		t.Fatalf("anchor=%+v err=%v", a, err)
	}
}
