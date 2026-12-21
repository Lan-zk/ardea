package anchor

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/model"
)

func TestNormalization(t *testing.T) {
	raw := "中 Ａ\ne\u0301[^2]¹²³[１]ﬃ 42"
	s, spans := Normalize(raw)
	if s != "中Aéffi42" {
		t.Fatal(s)
	}
	for i, want := range []string{"中", "Ａ", "e\u0301", "ﬃ", "ﬃ", "ﬃ", "4", "2"} {
		p := spans[i]
		if raw[p.RawStart:p.RawEnd] != want || s[p.NormStart:p.NormEnd] != string([]rune(s)[i]) {
			t.Fatal(p, want)
		}
	}
}
func TestVerbatimRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	d := model.CanonicalDocument{Book: model.Book{BookID: "b", Title: "Book"}, Revision: model.Revision{RevisionID: "r"}, Sections: []model.Section{{SectionID: "s", HeadingPath: []string{"Chapter"}}}}
	var sentences []string
	for i := range 50 {
		format := "第 %d 句[1]，有 %d 只鸟。"
		if i%2 == 0 {
			format = "Sentence %d has  %d¹ blue birds."
		}
		raw := fmt.Sprintf(format, i, rng.Int())
		sentences = append(sentences, raw)
	}
	for i := 0; i < 50; i += 5 {
		b := model.Block{SectionID: "s", BlockID: fmt.Sprint(i), RawText: strings.Join(sentences[i:i+5], "\n"), PageLabel: "p. 1"}
		b.NormText, b.NormToRaw = Normalize(b.RawText)
		d.Blocks = append(d.Blocks, b)
	}
	anchors := map[string]*model.Anchor{}
	var md, want strings.Builder
	for _, i := range rng.Perm(50) {
		q, _ := Normalize(sentences[i])
		a, err := MintAnchor(&d, "s", q)
		if err != nil || a.Exact != sentences[i] || !VerifyAnchor(&d, *a) {
			t.Fatal(i, a, err)
		}
		anchors[a.AnchorID] = a
		fmt.Fprintf(&md, "{{quote:%s}} [^%s]\n", a.AnchorID, a.AnchorID)
		fmt.Fprintf(&want, "“%s”[^%s]\n", sentences[i], a.AnchorID)
	}
	lookup := func(id string) (*model.Anchor, *model.Book, error) { return anchors[id], &d.Book, nil }
	got, ids, err := BackfillMarkdown(md.String(), lookup)
	if err != nil || len(ids) != 50 || !strings.HasPrefix(got, want.String()) || strings.Count(got, "]: 《Book》") != 50 {
		t.Fatal(err, len(ids), got)
	}
	again, _, err := BackfillMarkdown(got, lookup)
	if err != nil || got != again {
		t.Fatal("backfill changed", err)
	}
	a := anchors[ids[0]]
	a.Exact += "!"
	if VerifyAnchor(&d, *a) {
		t.Fatal("accepted altered quote")
	}
}

func TestMultilineBackfill(t *testing.T) {
	lookup := func(id string) (*model.Anchor, *model.Book, error) {
		return &model.Anchor{Exact: "one\ntwo", PageLabel: "p. 3"}, &model.Book{Title: "Title"}, nil
	}
	got, _, err := BackfillMarkdown("{{quote:a_12}}\n\n[^a_12]: stale", lookup)
	if err != nil || got != "“one\ntwo”[^a_12]\n\n[^a_12]: 《Title》(p. 3): \"one\n    two\"\n" {
		t.Fatal(got, err)
	}
	again, _, err := BackfillMarkdown(got, lookup)
	if err != nil || got != again {
		t.Fatal(again, err)
	}
}

func TestBackfillAdjacentReference(t *testing.T) {
	lookup := func(id string) (*model.Anchor, *model.Book, error) {
		return &model.Anchor{Exact: "原文"}, &model.Book{Title: "书"}, nil
	}
	got, _, err := BackfillMarkdown("{{quote:a_1}}[^a_1] {{quote:a_1}} \t[^a_1] {{quote:a_1}}[^a_2]\n[^a_1]", lookup)
	want := "“原文”[^a_1] “原文”[^a_1] “原文”[^a_1][^a_2]\n[^a_1]\n\n[^a_1]: 《书》: \"原文\"\n[^a_2]: 《书》: \"原文\"\n"
	if err != nil || got != want {
		t.Fatal(got, err)
	}
}

func TestBackfillStripsOuterQuotes(t *testing.T) {
	lookup := func(id string) (*model.Anchor, *model.Book, error) {
		return &model.Anchor{Exact: "原文"}, &model.Book{Title: "书"}, nil
	}
	in := `：“{{quote:a_1}}” / “{{quote:a_1}}”[^a_1] / “{{quote:a_1}}[^a_1]” / "{{quote:a_1}}" / 「{{quote:a_1}}」[^a_2]`
	want := "：“原文”[^a_1] / “原文”[^a_1] / “原文”[^a_1] / “原文”[^a_1] / “原文”[^a_1][^a_2]\n\n[^a_1]: 《书》: \"原文\"\n[^a_2]: 《书》: \"原文\"\n"
	got, _, err := BackfillMarkdown(in, lookup)
	if err != nil || got != want {
		t.Fatalf("got:\n%q\nwant:\n%q\nerr:%v", got, want, err)
	}
	again, _, err := BackfillMarkdown(got, lookup)
	if err != nil || again != got {
		t.Fatalf("not idempotent:\n%q", again)
	}
}

func TestVerifyAnchorAfterMigrationAndBookTitle(t *testing.T) {
	raw := "恩典不是行为的结果。"
	norm, spans := Normalize(raw)
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b1", Title: "《诸神的面具》提姆·凯乐"},
		Revision: model.Revision{RevisionID: "rev_new"},
		Sections: []model.Section{{SectionID: "sec_new", HeadingPath: []string{"第一章"}}},
		Blocks: []model.Block{{
			BlockID:   "blk_new",
			SectionID: "sec_new",
			RawText:   raw,
			NormText:  norm,
			NormToRaw: spans,
			PageLabel: "p. 10",
		}},
	}
	a, err := MintAnchor(doc, "sec_new", raw)
	if err != nil {
		t.Fatal(err)
	}
	a.AnchorID = "a_legacy01" // migrated anchor retains original ID
	if !VerifyAnchor(doc, *a) {
		t.Fatal("migrated anchor with retained ID should pass VerifyAnchor")
	}
	a.Exact = "篡改后的原文"
	if VerifyAnchor(doc, *a) {
		t.Fatal("altered quote must fail VerifyAnchor")
	}
	if got := FormatBookTitle("《诸神的面具》提姆·凯乐"); got != "《诸神的面具》提姆·凯乐" {
		t.Fatalf("FormatBookTitle double-wrapped: %q", got)
	}
	if got := FormatBookTitle("传福音与神的主权"); got != "《传福音与神的主权》" {
		t.Fatalf("FormatBookTitle missing marks: %q", got)
	}
}

func TestMintAnchorCheckedDetectsDuplicates(t *testing.T) {
	q := "知识来自经验。"
	b1Raw := "有人声称“知识来自经验。”"
	b2Raw := "然而我们反驳“知识来自经验。”这一说法。"
	fnRaw := "译注：此处“知识来自经验。”沿用旧译。"
	n1, s1 := Normalize(b1Raw)
	n2, s2 := Normalize(b2Raw)
	nf, sf := Normalize(fnRaw)
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b1", Title: "认识论"},
		Revision: model.Revision{RevisionID: "r1"},
		Sections: []model.Section{{SectionID: "sec1", HeadingPath: []string{"第一章"}}},
		Blocks: []model.Block{
			{BlockID: "blk1", SectionID: "sec1", RawText: b1Raw, NormText: n1, NormToRaw: s1},
			{BlockID: "blk2", SectionID: "sec1", RawText: b2Raw, NormText: n2, NormToRaw: s2},
		},
		Footnotes: []model.Block{
			{BlockID: "fn1", SectionID: "sec1", Kind: model.BlockFootnote, RawText: fnRaw, NormText: nf, NormToRaw: sf},
		},
	}
	a, cnt, err := MintAnchorChecked(doc, "sec1", q)
	if err != nil {
		t.Fatal(err)
	}
	if a == nil || cnt != 3 {
		t.Fatalf("expected matchCount=3 across body+footnote, got cnt=%d", cnt)
	}
}
