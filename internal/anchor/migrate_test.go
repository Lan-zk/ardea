package anchor_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
)

func makeDoc(bookID, revID, sectionTitle string, texts ...string) *model.CanonicalDocument {
	secID := revID + "_s0001"
	d := &model.CanonicalDocument{
		SchemaVersion: "1",
		Book:          model.Book{BookID: bookID, Title: "Test Book", ActiveRevID: revID},
		Revision:      model.Revision{RevisionID: revID, BookID: bookID, ParserName: "test"},
		Sections: []model.Section{{
			SectionID: secID, BookID: bookID, RevisionID: revID, Seq: 1,
			HeadingPath: []string{sectionTitle}, Title: sectionTitle,
		}},
	}
	for i, raw := range texts {
		b := model.Block{
			BlockID: fmt.Sprintf("%s_blk%06d", revID, i+1),
			BookID:  bookID, RevisionID: revID, SectionID: secID, Seq: i + 1,
			Kind: model.BlockParagraph, RawText: raw,
		}
		b.NormText, b.NormToRaw = anchor.Normalize(raw)
		d.Sections[0].BlockIDs = append(d.Sections[0].BlockIDs, b.BlockID)
		d.Sections[0].RuneCount += len([]rune(raw))
		d.Blocks = append(d.Blocks, b)
	}
	d.Revision.CharCount = d.Sections[0].RuneCount
	return d
}

func TestMigrateAnchorsTier1(t *testing.T) {
	quote := "The morning light fell across the harbor."
	oldDoc := makeDoc("book", "r1", "Chapter One",
		"Opening paragraph that sets the scene before the citation.",
		quote,
		"Closing remarks after the citation.",
	)
	old, err := anchor.MintAnchor(oldDoc, "r1_s0001", quote)
	if err != nil {
		t.Fatal(err)
	}

	newDoc := makeDoc("book", "r2", "Chapter One",
		"A newly inserted preface that shifts every following offset.",
		"Unrelated lead-in about winter storms. "+quote+" Unrelated trailing text about tides.",
		"Opening paragraph that sets the scene before the citation. "+quote+" Closing remarks after the citation.",
	)
	migrated, stats := anchor.MigrateAnchors([]model.Anchor{*old}, newDoc)
	if len(migrated) != 1 || stats.Total != 1 || stats.ReboundTier1 != 1 || stats.ReboundTier2 != 0 || stats.ReboundTier3 != 0 || stats.Orphaned != 0 {
		t.Fatalf("unexpected migration result: %+v stats=%+v", migrated, stats)
	}
	got := migrated[0]
	if got.AnchorID != old.AnchorID || got.Status != model.AnchorActive {
		t.Fatalf("identity/status not preserved: %+v", got)
	}
	if got.RevisionID != "r2" || got.SectionID != "r2_s0001" || got.BlockID != "r2_blk000003" ||
		!slices.Equal(got.SectionPath, []string{"Chapter One"}) ||
		got.Exact != quote || got.Prefix != old.Prefix || got.Suffix != old.Suffix {
		t.Fatalf("unexpected rebound anchor:\n got=%+v\n old=%+v", got, *old)
	}
	var norm strings.Builder
	for _, b := range newDoc.Blocks {
		norm.WriteString(b.NormText)
	}
	normQuote, _ := anchor.Normalize(quote)
	if want := strings.LastIndex(norm.String(), normQuote); want < 0 || got.NormOffsetHint != want {
		t.Fatalf("offset = %d, want %d", got.NormOffsetHint, want)
	}
	if got.NormOffsetHint == old.NormOffsetHint {
		t.Fatal("expected offset to shift in new revision")
	}
}

func TestMigrateAnchorsTier2OCRBDrift(t *testing.T) {
	quote := "The quick brown fox jumps over the lazy dog near the quiet river banks."
	oldDoc := makeDoc("book", "r1", "Chapter Two",
		"Prelude sentence with distinctive marker alpha bravo.",
		quote,
		"Epilogue sentence with distinctive marker charlie delta.",
	)
	old, err := anchor.MintAnchor(oldDoc, "r1_s0001", quote)
	if err != nil {
		t.Fatal(err)
	}
	drifted := "The quick brown fox jurnps over the lazy dog near the quiet river banks."
	newDoc := makeDoc("book", "r2", "Chapter Two",
		"Prelude sentence with distinctive marker alpha bravo.",
		drifted,
		"Epilogue sentence with distinctive marker charlie delta.",
	)
	migrated, stats := anchor.MigrateAnchors([]model.Anchor{*old}, newDoc)
	if len(migrated) != 1 || stats.ReboundTier2 != 1 || stats.NeedsReview != 1 || stats.ReboundTier1 != 0 || stats.Orphaned != 0 {
		t.Fatalf("unexpected migration result: %+v stats=%+v", migrated, stats)
	}
	got := migrated[0]
	if got.AnchorID != old.AnchorID || got.Status != model.AnchorNeedsReview || got.RevisionID != "r2" || got.CandidateBlockID != "r2_blk000002" {
		t.Fatalf("unexpected needs_review anchor: %+v", got)
	}
	if got.Exact != quote {
		t.Fatalf("original exact quote overwritten = %q, want %q", got.Exact, quote)
	}
	if got.CandidateExact != drifted {
		t.Fatalf("candidate exact = %q, want %q", got.CandidateExact, drifted)
	}
}

func TestMigrateAnchorsTier3Rewrap(t *testing.T) {
	s1 := "One two three four five six seven eight."
	s2 := "Nine ten eleven twelve thirteen fourteen."
	s3 := "Fifteen sixteen seventeen eighteen nineteen twenty."
	quote := s1 + " " + s2 + " " + s3
	reordered := s2 + " " + s1 + " " + s3

	oldDoc := makeDoc("book", "r1", "Chapter Three",
		"Prelude context for the paragraph.",
		quote,
		"Epilogue context after the paragraph.",
	)
	old, err := anchor.MintAnchor(oldDoc, "r1_s0001", quote)
	if err != nil {
		t.Fatal(err)
	}
	newDoc := makeDoc("book", "r2", "Chapter Three",
		"Prelude context for the paragraph.",
		reordered,
		"Epilogue context after the paragraph.",
	)
	migrated, stats := anchor.MigrateAnchors([]model.Anchor{*old}, newDoc)
	if len(migrated) != 1 || stats.ReboundTier3 != 1 || stats.NeedsReview != 1 || stats.ReboundTier1 != 0 || stats.ReboundTier2 != 0 || stats.Orphaned != 0 {
		t.Fatalf("unexpected migration result: %+v stats=%+v", migrated, stats)
	}
	got := migrated[0]
	if got.AnchorID != old.AnchorID || got.Status != model.AnchorNeedsReview || got.RevisionID != "r2" || got.CandidateBlockID != "r2_blk000002" {
		t.Fatalf("unexpected needs_review anchor: %+v", got)
	}
	if got.Exact != quote {
		t.Fatalf("original exact quote overwritten = %q, want %q", got.Exact, quote)
	}
	if got.CandidateExact != reordered {
		t.Fatalf("candidate exact = %q, want %q", got.CandidateExact, reordered)
	}
}

func TestMigrateAnchorsOrphansDeletedParagraph(t *testing.T) {
	quote := "A citation that will not survive the reparse."
	oldDoc := makeDoc("book", "r1", "Chapter Four",
		"Prelude context before the quote.",
		quote,
		"Epilogue context after the quote.",
	)
	old, err := anchor.MintAnchor(oldDoc, "r1_s0001", quote)
	if err != nil {
		t.Fatal(err)
	}
	newDoc := makeDoc("book", "r2", "Different Chapter",
		"Completely unrelated material about astronomy and orbital mechanics.",
		"More unrelated prose concerning botany and coastal ecosystems.",
	)
	migrated, stats := anchor.MigrateAnchors([]model.Anchor{*old}, newDoc)
	if len(migrated) != 1 || stats.Total != 1 || stats.Orphaned != 1 ||
		stats.ReboundTier1 != 0 || stats.ReboundTier2 != 0 || stats.ReboundTier3 != 0 {
		t.Fatalf("unexpected migration result: %+v stats=%+v", migrated, stats)
	}
	got := migrated[0]
	if got.AnchorID != old.AnchorID || got.Status != model.AnchorOrphaned {
		t.Fatalf("orphan identity/status wrong: %+v", got)
	}
	if got.Exact != old.Exact || got.Prefix != old.Prefix || got.Suffix != old.Suffix ||
		got.RevisionID != old.RevisionID || got.SectionID != old.SectionID || got.BlockID != old.BlockID {
		t.Fatalf("orphan should keep original quote/location for review:\n got=%+v\n old=%+v", got, *old)
	}
}

func TestDoclingPluginFileBatch(t *testing.T) {
	dir := t.TempDir()
	fixture := filepath.Join(dir, "sample.md")
	content := "# Sample Chapter\n\n" +
		"A first paragraph about anchors and quotes[^1].\n\n" +
		"A second paragraph for parsing.\n\n" +
		"[^1]: A footnote extracted from markdown.\n"
	if err := os.WriteFile(fixture, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}

	pluginPath, err := filepath.Abs("../../plugins/parser-docling/ardea_parser_docling.py")
	if err != nil {
		t.Fatal(err)
	}
	p := parser.NewFileBatchPlugin("docling", library.MachineParserEntry{
		Command:    "python3",
		Args:       []string{pluginPath},
		Extensions: []string{".pdf", ".txt", ".md"},
		TimeoutSec: 30,
	})
	var progress []string
	doc, err := p.Parse(t.Context(), parser.ParseOptions{
		BookID:          "book1",
		RevisionID:      "rev1",
		SourcePath:      fixture,
		OriginalName:    "sample.md",
		SHA256:          "fixture-sha",
		SectionMinRunes: 100,
		SectionMaxRunes: 600,
		ProgressFn:      func(_ int, msg string) { progress = append(progress, msg) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if doc.SchemaVersion != "1" || doc.Book.BookID != "book1" || doc.Book.SHA256 != "fixture-sha" ||
		doc.Revision.RevisionID != "rev1" || doc.Revision.ParserName != "docling" || doc.Revision.ParserVer == "" {
		t.Fatalf("unexpected document metadata: %+v", doc)
	}
	if len(doc.Sections) != 1 || len(doc.Blocks) != 3 {
		t.Fatalf("unexpected structure: %d sections, %d blocks", len(doc.Sections), len(doc.Blocks))
	}
	if doc.Blocks[0].Kind != model.BlockHeading || doc.Blocks[0].HeadingLevel != 1 || doc.Blocks[0].RawText != "Sample Chapter" {
		t.Fatalf("heading not extracted: %+v", doc.Blocks[0])
	}
	if len(doc.Footnotes) != 1 || doc.Footnotes[0].RawText != "A footnote extracted from markdown." ||
		doc.Footnotes[0].Kind != model.BlockFootnote || doc.Footnotes[0].RefByBlockID == "" {
		t.Fatalf("footnote not extracted/linked: %+v", doc.Footnotes)
	}
	linked := false
	for _, b := range doc.Blocks {
		for _, ref := range b.FootnoteRefs {
			if ref.FootnoteID == doc.Footnotes[0].BlockID && b.BlockID == doc.Footnotes[0].RefByBlockID {
				linked = true
			}
		}
	}
	if !linked {
		t.Fatal("body block does not reference footnote")
	}
	if len(progress) == 0 {
		t.Fatal("expected progress updates on stderr")
	}
	if !p.Supports(".pdf") {
		t.Fatal("plugin should advertise/support .pdf")
	}
}

func TestMigrateTier1RawDriftEntersNeedsReviewAndFootnoteParity(t *testing.T) {
	oldDoc := makeDoc("book", "r1", "Chapter One", "a b and other words.")
	old, err := anchor.MintAnchor(oldDoc, "r1_s0001", "a b")
	if err != nil {
		t.Fatal(err)
	}
	newDoc := makeDoc("book", "r2", "Chapter One", "ab and other words.")
	migrated, stats := anchor.MigrateAnchors([]model.Anchor{*old}, newDoc)
	if len(migrated) != 1 || stats.NeedsReview != 1 || stats.ReboundTier1 != 0 {
		t.Fatalf("expected Tier 1 raw drift to enter needs_review, got migrated=%+v stats=%+v", migrated, stats)
	}
	if migrated[0].Status != model.AnchorNeedsReview || migrated[0].Exact != "a b" || migrated[0].CandidateExact != "ab" {
		t.Fatalf("unexpected Tier 1 drift result: %+v", migrated[0])
	}

	// Footnote anchor parity: MintAnchor -> VerifyQuoteInBlock -> MigrateAnchors.
	fnDoc := makeDoc("book", "r1", "Chapter Footnote", "Body paragraph referencing note.")
	fnBlock := model.Block{
		BlockID:      "r1_fn000001",
		BookID:       "book",
		RevisionID:   "r1",
		SectionID:    "r1_s0001",
		Seq:          1,
		Kind:         model.BlockFootnote,
		RawText:      "Author footnote verbatim evidence.",
		RefByBlockID: "r1_blk000001",
	}
	fnBlock.NormText, fnBlock.NormToRaw = anchor.Normalize(fnBlock.RawText)
	fnDoc.Footnotes = []model.Block{fnBlock}
	fnAnchor, err := anchor.MintAnchor(fnDoc, "r1_s0001", "Author footnote verbatim evidence.")
	if err != nil {
		t.Fatal(err)
	}
	if !anchor.VerifyQuoteInBlock(fnDoc, *fnAnchor) {
		t.Fatal("VerifyQuoteInBlock failed for footnote anchor")
	}
	fnMig, fnStats := anchor.MigrateAnchors([]model.Anchor{*fnAnchor}, fnDoc)
	if len(fnMig) != 1 || fnStats.ReboundTier1 != 1 || fnMig[0].Status != model.AnchorActive {
		t.Fatalf("footnote migration failed: %+v stats=%+v", fnMig, fnStats)
	}
}

func TestMigrateAmbiguousExactMatches(t *testing.T) {
	doc := makeDoc("book", "new", "section", "xquotey", "xquotey")
	old := []model.Anchor{{BlockID: "old", Exact: "quote", Prefix: "z", Suffix: "w", NormOffsetHint: 8}}
	legacy, stats := anchor.MigrateAnchors(old, doc)
	if legacy[0].Status != model.AnchorActive || legacy[0].BlockID != doc.Blocks[1].BlockID || stats.ReboundTier1 != 1 {
		t.Fatalf("legacy result: %+v %+v", legacy, stats)
	}
	opts := anchor.MigrateOptions{AmbiguityToNeedsReview: true}
	got, stats := anchor.MigrateAnchorsWithOptions(old, doc, opts)
	a := got[0]
	if a.Status != model.AnchorNeedsReview || a.MigrationNote != "ambiguous multiple exact matches" || stats != (anchor.MigrationStats{Total: 1, NeedsReview: 1}) {
		t.Fatalf("ambiguous result: %+v %+v", a, stats)
	}
	if a.BlockID != "old" || a.Exact != "quote" || a.Prefix != "z" || a.Suffix != "w" || a.CandidateBlockID != doc.Blocks[1].BlockID || a.CandidateExact != "quote" || a.CandidatePrefix != "xquoteyx" || a.CandidateSuffix != "y" {
		t.Fatalf("lost original or candidate: %+v", a)
	}

	doc = makeDoc("book", "new", "section", "xquotey", "xquotey", "zquotew")
	got, stats = anchor.MigrateAnchorsWithOptions(old, doc, opts)
	if got[0].Status != model.AnchorActive || got[0].BlockID != doc.Blocks[2].BlockID || stats != (anchor.MigrationStats{Total: 1, ReboundTier1: 1}) {
		t.Fatalf("unique best context: %+v %+v", got, stats)
	}
}

func TestAttributionDriftPreservesVerbatimNavigation(t *testing.T) {
	const quote = "原文不变，归属可能变化。"
	doc := makeDoc("book", "old", "章", quote)
	sec := &doc.Sections[0]
	sec.Zone, sec.Contributor, sec.ContributorRole = "body", "甲", "author"
	a, err := anchor.MintAnchor(doc, sec.SectionID, quote)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := anchor.MintAnchorAt(doc, doc.Blocks[0].BlockID, 0, len(quote))
	if err != nil || selected.Attribution == nil || a.Attribution == nil || !a.Attribution.Equal(*selected.Attribution) || a.Attribution.Contributor != "甲" {
		t.Fatalf("snapshot: %+v %+v %v", a, selected, err)
	}
	for name, change := range map[string]func(*model.CanonicalDocument){
		"zone":        func(d *model.CanonicalDocument) { d.Sections[0].Zone = "front_paratext" },
		"contributor": func(d *model.CanonicalDocument) { d.Sections[0].Contributor = "乙" },
		"role":        func(d *model.CanonicalDocument) { d.Sections[0].ContributorRole = "translator" },
		"kind": func(d *model.CanonicalDocument) {
			d.Blocks[0].Kind = model.BlockFootnote
			d.Footnotes, d.Blocks = d.Blocks, nil
		},
		"backref": func(d *model.CanonicalDocument) { d.Blocks[0].RefByBlockID = "another" },
		"same":    func(d *model.CanonicalDocument) {},
	} {
		t.Run(name, func(t *testing.T) {
			d := makeDoc("book", "new", "章", quote)
			d.Sections[0].Zone, d.Sections[0].Contributor, d.Sections[0].ContributorRole = sec.Zone, sec.Contributor, sec.ContributorRole
			change(d)
			got, stats := anchor.MigrateAnchors([]model.Anchor{*a}, d)
			want := name != "same"
			g := got[0]
			if stats.ReboundTier1 != 1 || g.Status != model.AnchorActive || !anchor.VerifyQuoteInBlock(d, g) || g.AttributionDrift != want || (g.AttributionDriftNote != "") != want || g.Attribution.Equal(*a.Attribution) == want {
				t.Fatalf("migration: %+v", g)
			}
			again, _ := anchor.MigrateAnchors(got, d)
			if again[0].AttributionDrift != want {
				t.Fatal("replay lost review")
			}
		})
	}
}
