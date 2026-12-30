package pipeline

import (
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/model"
)

func readingNormalizeFixture() (*model.CanonicalDocument, model.Section) {
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b1", Title: "Fixture"},
		Revision: model.Revision{RevisionID: "rev_1", BookID: "b1"},
		Sections: []model.Section{{SectionID: "s1", BookID: "b1", RevisionID: "rev_1", Seq: 1, Title: "S1", BlockIDs: []string{"blk1"}}},
		Blocks: []model.Block{{
			BlockID: "blk1", SectionID: "s1", Kind: "paragraph",
			RawText: "这是原文中的一句引文。", NormText: "这是原文中的一句引文。",
		}},
	}
	return doc, doc.Sections[0]
}

func TestNormalizeDraftsRejectsUnverifiableQuote(t *testing.T) {
	doc, sec := readingNormalizeFixture()
	res := normalizeDrafts(doc, sec, "expository", false, 0, []readingUnitDraft{
		{Kind: "claim", Statement: "模型改写的命题", Quote: "这是被模型改写过的句子", BlockID: "blk1"},
		{Kind: "claim", Statement: "纯推断命题", Quote: "", BlockID: "blk1"},
		{Kind: "claim", Statement: "逐字命题", Quote: "这是原文中的一句引文", BlockID: "blk1"},
	}, nil)
	if len(res.Units) != 2 {
		t.Fatalf("expected 2 surviving units, got %d (%+v)", len(res.Units), res.Units)
	}
	if len(res.Rejected) != 1 || !strings.Contains(res.Rejected[0], "quote not found verbatim") {
		t.Fatalf("expected the forged quote to be rejected, got %+v", res.Rejected)
	}
	for _, ru := range res.Units {
		if ru.Unit.Statement == "模型改写的命题" {
			t.Fatalf("unverifiable quote unit must not enter evidence graph: %+v", ru.Unit)
		}
	}
	if len(res.Anchors) != 1 || res.Anchors[0].BlockID != "blk1" {
		t.Fatalf("expected exactly one anchor for the verbatim quote, got %+v", res.Anchors)
	}
	for _, ru := range res.Units {
		switch ru.Unit.Statement {
		case "纯推断命题":
			if ru.Unit.EpistemicStatus != "hypothesis" || len(ru.Unit.Evidence) != 1 || ru.Unit.Evidence[0].AnchorID != "" {
				t.Fatalf("inference unit should stay hypothesis with block context: %+v", ru.Unit)
			}
		case "逐字命题":
			if ru.Unit.EpistemicStatus != "fact_grounded" || len(ru.Unit.Evidence) != 1 || ru.Unit.Evidence[0].AnchorID == "" {
				t.Fatalf("verbatim unit should be fact_grounded with anchor: %+v", ru.Unit)
			}
		}
	}
}
