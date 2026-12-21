package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/workspace"
)

const ocrUpgradePluginScript = `import json, sys
request = json.load(open(sys.argv[-1]))
blocks = [
    {"kind": "heading", "raw_text": "OCR Chapter", "heading_level": 1},
    {"kind": "paragraph", "locations": [{"page_index": 1}], "raw_text": "Surviving exact evidence sentence appears once in this OCR output with plenty of additional context for quality verification."},
    {"kind": "paragraph", "locations": [{"page_index": 1}], "raw_text": "First duplicate phrase inside a longer unique context alpha with extra words."},
    {"kind": "paragraph", "locations": [{"page_index": 1}], "raw_text": "Second duplicate phrase inside a longer unique context beta with extra words."},
    {"kind": "paragraph", "locations": [{"page_index": 1}], "raw_text": "A further paragraph of freshly recovered OCR prose that lengthens the candidate beyond the original digital baseline."},
]
json.dump({"protocol_version": 1, "diagnostics": {"page_count": 1}, "blocks": blocks}, open(request["output_path"], "w"))
`

func newOCRUpgradeFixture(t *testing.T) (*Service, string, string, string, *model.CanonicalDocument) {
	t.Helper()
	s := phaseOpen(t, phaseRoot(t))
	src := filepath.Join(t.TempDir(), "book.md")
	content := "# Old Chapter\n\nSurviving exact evidence sentence.\n\nDuplicate phrase.\n\nXylophone quasar zephyr obelisk.\n"
	phaseCheck(t, os.WriteFile(src, []byte(content), 0600))
	res, err := s.AddBook(t.Context(), src, AddOptions{})
	phaseCheck(t, err)
	base, err := readDocument(s.Lib.DocIRPath(res.BookID, res.RevisionID))
	phaseCheck(t, err)
	return s, src, res.BookID, res.RevisionID, base
}

func saveOCRUpgradeAnchors(t *testing.T, s *Service, bookID string, anchors []model.Anchor) {
	t.Helper()
	phaseCheck(t, s.Meta.SaveAnchors(t.Context(), anchors))
	phaseCheck(t, persistBookAnchors(s.Lib, bookID, anchors))
}

func registerOCRCandidate(t *testing.T, s *Service, id string, allowAuto bool, script string) {
	t.Helper()
	entry := library.MachineParserEntry{
		Command:    "python3",
		Extensions: []string{".md"},
		Args:       []string{"-c", script},
		AllowAuto:  allowAuto,
	}
	phaseCheck(t, s.RegisterManualPlugin(t.Context(), id, entry))
}

func TestOCRUpgradePreviewAndCommitProtection(t *testing.T) {
	s, _, bookID, revID, base := newOCRUpgradeFixture(t)
	ctx := t.Context()
	sectionID := base.Sections[0].SectionID
	mk := func(id, exact string) model.Anchor {
		return model.Anchor{
			AnchorID: id, BookID: bookID, RevisionID: revID, SectionID: sectionID,
			Exact: exact, Status: model.AnchorActive, CreatedAt: time.Now().UTC(),
		}
	}
	saveOCRUpgradeAnchors(t, s, bookID, []model.Anchor{
		mk("a_exact", "Surviving exact evidence sentence"),
		mk("a_ambiguous", "duplicate phrase"),
		mk("a_orphan", "xylophone quasar zephyr obelisk"),
	})
	anns := []workspace.Annotation{
		{
			ID: "ann_unmapped", BookID: bookID, Scope: workspace.AnnotationScopeSection,
			SectionID: sectionID, Note: "old section note",
			Original: &workspace.AnnotationOriginal{RevisionID: revID, Quote: "note", SectionPath: []string{"Old Chapter"}},
		},
		{
			ID: "ann_mapped", BookID: bookID, Scope: workspace.AnnotationScopeSection,
			Note:     "mapped by heading path",
			Original: &workspace.AnnotationOriginal{RevisionID: revID, Quote: "note", SectionPath: []string{"OCR Chapter"}},
		},
	}
	phaseCheck(t, workspace.SaveBookAnnotations(s.Lib.Root, bookID, anns))
	registerOCRCandidate(t, s, "mockocr", false, ocrUpgradePluginScript)

	preview, err := s.PreviewBookOCR(ctx, bookID, "mockocr", true)
	phaseCheck(t, err)
	if preview.BookID != bookID || preview.BaseRevID != revID || preview.ParserID != "mockocr" ||
		preview.ExpectedGen != 1 || !preview.QualityOK || preview.QualityReason == "" ||
		preview.ExactAnchors != 1 || preview.NeedsReviewAnchors != 1 || preview.OrphanedAnchors != 1 ||
		preview.UnmappedSectionAnnotations != 1 || !preview.RequiresConfirmation ||
		preview.AssetSnapshotDigest == "" || preview.CandidateDoc == nil ||
		preview.AddedTextChars <= 0 || preview.AddedTextPages <= 0 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if _, err := os.Stat(preview.SourcePath); err != nil {
		t.Fatalf("preview source path %q: %v", preview.SourcePath, err)
	}

	phaseCheck(t, workspace.UpdateBookAnnotations(s.Lib.Root, bookID, func(current []workspace.Annotation) ([]workspace.Annotation, bool, error) {
		return append(current, workspace.Annotation{ID: "ann_concurrent", BookID: bookID, Scope: workspace.AnnotationScopeBook, Note: "concurrent"}), true, nil
	}))
	if _, err := s.CommitBookOCR(ctx, preview, false); !errors.Is(err, ErrConcurrentBookMutation) {
		t.Fatalf("expected concurrent mutation error, got %v", err)
	}
	state, err := loadRevisions(s.Lib)
	phaseCheck(t, err)
	if state.Books[bookID].ActiveRev != revID {
		t.Fatal("failed commit changed active revision", state)
	}

	fresh, err := s.PreviewBookOCR(ctx, bookID, "mockocr", true)
	phaseCheck(t, err)
	if fresh.AssetSnapshotDigest == preview.AssetSnapshotDigest {
		t.Fatal("asset digest did not change after annotation mutation")
	}
	result, err := s.CommitBookOCR(ctx, fresh, false)
	phaseCheck(t, err)
	if result.RevisionID == revID || result.Skipped {
		t.Fatalf("unexpected commit result: %+v", result)
	}
	state, err = loadRevisions(s.Lib)
	phaseCheck(t, err)
	if state.Books[bookID].ActiveRev != result.RevisionID || state.Books[bookID].Generation != 2 {
		t.Fatal("commit did not activate candidate revision", state.Books[bookID])
	}
}

func TestCommitBookOCRRejectsDegradedCandidate(t *testing.T) {
	s, _, bookID, revID, _ := newOCRUpgradeFixture(t)
	ctx := t.Context()
	garbled := `import json, sys
request = json.load(open(sys.argv[-1]))
blocks = [{"kind": "paragraph", "locations": [{"page_index": 1}], "raw_text": "` + strings.Repeat("\ufffd", 80) + ` valid tail text"}]
json.dump({"protocol_version": 1, "diagnostics": {"page_count": 1}, "blocks": blocks}, open(request["output_path"], "w"))
`
	registerOCRCandidate(t, s, "garbledocr", false, garbled)
	preview, err := s.PreviewBookOCR(ctx, bookID, "garbledocr", true)
	phaseCheck(t, err)
	if preview.QualityOK || !preview.RequiresConfirmation {
		t.Fatalf("expected degraded preview: %+v", preview)
	}
	if _, err := s.CommitBookOCR(ctx, preview, false); !errors.Is(err, ErrOCRQualityRejected) {
		t.Fatalf("expected quality rejection, got %v", err)
	}
	state, err := loadRevisions(s.Lib)
	phaseCheck(t, err)
	if state.Books[bookID].ActiveRev != revID {
		t.Fatal("rejected commit changed active revision", state)
	}
}

func TestMaybeOCRDoesNotTriggerOnSingleCoverPageOfLongBook(t *testing.T) {
	s := phaseOpen(t, phaseRoot(t), WithSkipAllIndexes())
	doc := &model.CanonicalDocument{Book: model.Book{BookID: "book"}, Revision: model.Revision{RevisionID: "rev", ParserName: "pdfium"}}
	doc.Blocks = append(doc.Blocks, model.Block{RawText: "Cover", Locations: []model.BlockLocation{{PageIndex: 1}}})
	for p := 2; p <= 500; p++ {
		doc.Blocks = append(doc.Blocks, model.Block{
			RawText:   fmt.Sprintf("Page %d contains a long healthy body paragraph with enough text for OCR gating.", p),
			Locations: []model.BlockLocation{{PageIndex: p}},
		})
	}
	doc.Quality, doc.QualityFlags = parser.EvaluateDocumentQuality(doc, &parser.ExtractedDiagnostics{PageCount: 500, LowTextPages: []int{1}})
	if slices.Contains(doc.QualityFlags, "low_text") || !slices.Equal(doc.Quality.LowTextPages, []int{1}) {
		t.Fatalf("cover page flagged low_text: flags=%v quality=%+v", doc.QualityFlags, doc.Quality)
	}
	out, err := s.maybeOCR(t.Context(), s.Parsers,
		model.ParsersConfig{OCRParser: "mockocr", OCRFallback: "auto"},
		parser.ParseOptions{BookID: "book", ParserHint: "pdfium", SourcePath: "book.pdf"}, doc)
	phaseCheck(t, err)
	if out != doc || len(out.Warnings) != 0 {
		t.Fatalf("OCR considered despite healthy page ratio: warnings=%v", out.Warnings)
	}
}

func TestMaybeOCRRefusesSilentOverwriteWithAnchorRisk(t *testing.T) {
	s, src, bookID, revID, base := newOCRUpgradeFixture(t)
	ctx := t.Context()
	saveOCRUpgradeAnchors(t, s, bookID, []model.Anchor{
		{
			AnchorID: "a_exact", BookID: bookID, RevisionID: revID,
			SectionID: base.Sections[0].SectionID, Exact: "Surviving exact evidence sentence",
			Status: model.AnchorActive, CreatedAt: time.Now().UTC(),
		},
		{
			AnchorID: "a_orphan", BookID: bookID, RevisionID: revID,
			SectionID: base.Sections[0].SectionID, Exact: "xylophone quasar zephyr obelisk",
			Status: model.AnchorActive, CreatedAt: time.Now().UTC(),
		},
	})
	registerOCRCandidate(t, s, "mockocr", true, ocrUpgradePluginScript)
	phaseCheck(t, s.GrantLibraryPluginAuto(ctx, "mockocr", "ocr_fallback"))
	baseDoc := &model.CanonicalDocument{
		Book:         model.Book{BookID: bookID},
		Revision:     model.Revision{RevisionID: revID, ParserName: "pdfium"},
		Quality:      &model.ParseQuality{PageCount: 1, LowTextPages: []int{1}},
		QualityFlags: []string{"low_text"},
	}
	out, err := s.maybeOCR(ctx, s.Parsers,
		model.ParsersConfig{OCRParser: "mockocr", OCRFallback: "auto"},
		parser.ParseOptions{BookID: bookID, RevisionID: revID, ParserHint: "pdfium", SourcePath: src}, baseDoc)
	phaseCheck(t, err)
	if out != baseDoc || out.Revision.ParserName == "mockocr" {
		t.Fatalf("OCR candidate replaced base document silently: %+v", out.Revision)
	}
	warnings := strings.Join(out.Warnings, " ")
	if !strings.Contains(warnings, ocrAssetRiskWarningPrefix) || !strings.Contains(warnings, "Active revision was kept") {
		t.Fatalf("missing risk warning: %q", warnings)
	}
}

func TestAddBookReparseKeepsActiveRevisionOnAnnotationRisk(t *testing.T) {
	s, src, bookID, revID, base := newOCRUpgradeFixture(t)
	ctx := t.Context()
	saveOCRUpgradeAnchors(t, s, bookID, []model.Anchor{{
		AnchorID: "a_orphan", BookID: bookID, RevisionID: revID,
		SectionID: base.Sections[0].SectionID, Exact: "xylophone quasar zephyr obelisk",
		Status: model.AnchorActive, CreatedAt: time.Now().UTC(),
	}})
	phaseCheck(t, workspace.SaveBookAnnotations(s.Lib.Root, bookID, []workspace.Annotation{{
		ID: "ann_old", BookID: bookID, Scope: workspace.AnnotationScopeSection,
		SectionID: base.Sections[0].SectionID, Note: "old note",
		Original: &workspace.AnnotationOriginal{RevisionID: revID, Quote: "note", SectionPath: []string{"Old Chapter"}},
	}}))
	registerOCRCandidate(t, s, "mockocr", false, ocrUpgradePluginScript)

	result, err := s.AddBook(ctx, src, AddOptions{Parser: "mockocr", Reparse: true})
	phaseCheck(t, err)
	if !result.Skipped || result.RevisionID != revID {
		t.Fatalf("reparse did not keep active revision: %+v", result)
	}
	warnings := strings.Join(result.Warnings, " ")
	if !strings.Contains(warnings, "manual preview") || !strings.Contains(warnings, "Active revision") {
		t.Fatalf("missing confirmation warning: %q", warnings)
	}
	state, err := loadRevisions(s.Lib)
	phaseCheck(t, err)
	if state.Books[bookID].ActiveRev != revID || state.Books[bookID].Generation != 1 {
		t.Fatalf("active revision changed: %+v", state.Books[bookID])
	}
	raw, err := os.ReadFile(s.Lib.DocIRPath(bookID, revID))
	phaseCheck(t, err)
	var doc model.CanonicalDocument
	phaseCheck(t, json.Unmarshal(raw, &doc))
	if doc.Revision.RevisionID != revID {
		t.Fatal("active revision IR changed")
	}
}
