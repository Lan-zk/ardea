package parser

import (
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
)

func TestCoverageAndNav(t *testing.T) {
	d := document(ParseOptions{BookID: "b", RevisionID: "r"}, "test")
	addBlock(d, model.BlockParagraph, "First", 0, "7")
	addBlock(d, model.BlockParagraph, "Second", 0, "7")
	b := addBlock(d, model.BlockParagraph, "Third", 0, "9")
	id := b.BlockID
	n := addBlock(d, model.BlockFootnote, "Note", 0, "")
	b.FootnoteRefs = []model.FootnoteRef{{FootnoteID: n.BlockID}}
	addBlock(d, model.BlockFootnote, "Orphan", 0, "")
	addBlock(d, model.BlockHeading, "Index", 1, "")
	addBlock(d, model.BlockEntry, "Grace, 7\nMercy 9\nGift, see also Grace", 0, "")
	addBlock(d, model.BlockHeading, "Bibliography", 1, "")
	addBlock(d, model.BlockEntry, "Anonymous. Test (1998).", 0, "")
	d.VisualCompanions = []model.VisualCompanion{{Description: "only visual"}}
	finish(d, ParseOptions{})
	if len(d.Coverage) != len(d.Blocks)+len(d.Footnotes) {
		t.Fatal(d.Coverage)
	}
	seen := map[string]bool{}
	for _, c := range d.Coverage {
		if seen[c.BlockID] || c.Disposition == "" {
			t.Fatal(c)
		}
		seen[c.BlockID] = true
	}
	if d.Coverage[len(d.Blocks)].Stream != "footnote" || d.Coverage[len(d.Blocks)+1].Disposition != "parse_anomaly" {
		t.Fatal(d.Coverage)
	}
	idx := d.NavAssets.IndexEntries
	if len(idx) != 3 || idx[0].Resolution != "unresolved" || len(idx[0].TargetBlockIDs) != 0 || idx[1].Resolution != "resolved" || idx[1].TargetBlockIDs[0] != id || idx[2].SeeAlso[0] != "Grace" {
		t.Fatal(idx)
	}
	ref := d.NavAssets.Bibliography[0]
	if ref.InLibrary || ref.TargetBookID != "" || ref.ParsedYear != 1998 || ref.Note == "" {
		t.Fatal(ref)
	}
	if _, err := anchor.MintAnchor(d, d.Sections[0].SectionID, "only visual"); err == nil || d.Blocks[2].RawText != "Third" {
		t.Fatal("visual became text evidence")
	}
}
