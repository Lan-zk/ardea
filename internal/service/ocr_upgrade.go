package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/workspace"
)

var ErrOCRQualityRejected = errors.New("OCR upgrade rejected by quality gate")

const ocrAssetRiskWarningPrefix = "Automatic OCR upgrade requires manual preview and confirmation"

type OCRUpgradePreview struct {
	BookID                     string                   `json:"book_id"`
	BaseRevID                  string                   `json:"base_rev_id"`
	ExpectedGen                uint64                   `json:"expected_gen"`
	ParserID                   string                   `json:"parser_id"`
	SourcePath                 string                   `json:"source_path,omitempty"`
	QualityOK                  bool                     `json:"quality_ok"`
	QualityReason              string                   `json:"quality_reason,omitempty"`
	AddedTextChars             int                      `json:"added_text_chars"`
	AddedTextPages             int                      `json:"added_text_pages"`
	ExactAnchors               int                      `json:"exact_anchors"`
	NeedsReviewAnchors         int                      `json:"needs_review_anchors"`
	OrphanedAnchors            int                      `json:"orphaned_anchors"`
	UnmappedSectionAnnotations int                      `json:"unmapped_section_annotations"`
	RequiresConfirmation       bool                     `json:"requires_confirmation"`
	AssetSnapshotDigest        string                   `json:"asset_snapshot_digest"`
	CandidateDoc               *model.CanonicalDocument `json:"-"`
}

type assetMigrationSummary struct {
	Exact                      int
	NeedsReview                int
	Orphaned                   int
	UnmappedSectionAnnotations int
}

func (m assetMigrationSummary) risky() bool {
	return m.NeedsReview > 0 || m.Orphaned > 0 || m.UnmappedSectionAnnotations > 0
}

func simulateAssetMigration(anchors []model.Anchor, anns []workspace.Annotation, candidate *model.CanonicalDocument) assetMigrationSummary {
	var sum assetMigrationSummary
	migrate := func(input []model.Anchor) {
		if len(input) == 0 {
			return
		}
		_, stats := anchor.MigrateAnchorsWithOptions(input, candidate, anchor.MigrateOptions{AmbiguityToNeedsReview: true})
		sum.Exact += stats.ReboundTier1
		sum.NeedsReview += stats.NeedsReview
		sum.Orphaned += stats.Orphaned
	}
	migrate(anchors)
	var annotationAnchors []model.Anchor
	for _, n := range anns {
		if n.Scope != workspace.AnnotationScopeAnchor || n.Anchor == nil || annotationAnchorKey(n) == "" {
			continue
		}
		annotationAnchors = append(annotationAnchors, *n.Anchor)
	}
	migrate(annotationAnchors)
	for _, n := range anns {
		if n.Scope == workspace.AnnotationScopeSection && !sectionAnnotationMapped(n, candidate) {
			sum.UnmappedSectionAnnotations++
		}
	}
	return sum
}

func sectionAnnotationMapped(ann workspace.Annotation, candidate *model.CanonicalDocument) bool {
	if candidate == nil {
		return false
	}
	for _, sec := range candidate.Sections {
		if ann.SectionID != "" && sec.SectionID == ann.SectionID {
			return true
		}
		if ann.Original != nil && len(ann.Original.SectionPath) > 0 && slices.Equal(sec.HeadingPath, ann.Original.SectionPath) {
			return true
		}
	}
	return false
}

func (s *Service) loadBookAssets(ctx context.Context, bookID string) ([]model.Anchor, []workspace.Annotation, error) {
	var anchors []model.Anchor
	if s.Meta != nil {
		var err error
		anchors, err = s.Meta.ListAnchorsByBook(ctx, bookID)
		if err != nil {
			return nil, nil, err
		}
	} else {
		loaded, _, err := s.loadAnchorRecords(bookID)
		if err != nil {
			return nil, nil, err
		}
		anchors = loaded
	}
	anns, err := workspace.LoadBookAnnotations(s.Lib.Root, bookID)
	if err != nil {
		return nil, nil, err
	}
	return anchors, anns, nil
}

func bookAssetSnapshotDigest(anchors []model.Anchor, anns []workspace.Annotation) string {
	encode := func(prefix, id string, v any) string {
		data, _ := json.Marshal(v)
		return prefix + id + "\x00" + string(data)
	}
	lines := make([]string, 0, len(anchors)+len(anns))
	for i := range anchors {
		lines = append(lines, encode("A", anchors[i].AnchorID, anchors[i]))
	}
	for i := range anns {
		lines = append(lines, encode("N", anns[i].ID, anns[i]))
	}
	slices.Sort(lines)
	h := sha256.New()
	for _, line := range lines {
		h.Write([]byte(line))
		h.Write([]byte{'\n'})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func resolveBookSourcePath(lib *library.Library, doc *model.CanonicalDocument) (string, error) {
	if doc == nil {
		return "", errors.New("missing document")
	}
	p := strings.TrimSpace(doc.Book.SourcePath)
	if p == "" {
		return "", errors.New("book has no source path")
	}
	if filepath.IsAbs(p) {
		return p, nil
	}
	return filepath.Join(lib.Root, filepath.FromSlash(p)), nil
}

func qualityDiagnostics(d *model.CanonicalDocument) *parser.ExtractedDiagnostics {
	if d == nil || d.Quality == nil {
		return nil
	}
	return &parser.ExtractedDiagnostics{PageCount: d.Quality.PageCount, LowTextPages: slices.Clone(d.Quality.LowTextPages)}
}

// PreviewBookOCR parses a candidate parser against the active revision's source
// and reports anchor/annotation migration risks without mutating the library.
func (s *Service) PreviewBookOCR(ctx context.Context, bookID, parserID string, explicitUser bool) (*OCRUpgradePreview, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bookID, parserID = strings.TrimSpace(bookID), strings.TrimSpace(parserID)
	if !safeName(bookID) {
		return nil, errors.New("valid book_id is required")
	}
	if parserID == "" {
		return nil, errors.New("parser_id is required")
	}
	state, err := loadRevisions(s.Lib)
	if err != nil {
		return nil, err
	}
	rec, ok := state.Books[bookID]
	if !ok || rec.Deleted || rec.ActiveRev == "" {
		return nil, fmt.Errorf("book %q has no active revision", bookID)
	}
	baseDoc, err := readDocument(s.Lib.DocIRPath(bookID, rec.ActiveRev))
	if err != nil {
		return nil, err
	}
	if baseDoc.Book.BookID != bookID || baseDoc.Revision.RevisionID != rec.ActiveRev {
		return nil, fmt.Errorf("active revision mismatch for %s", bookID)
	}
	srcPath, err := resolveBookSourcePath(s.Lib, baseDoc)
	if err != nil {
		return nil, err
	}
	ext := filepath.Ext(srcPath)
	target, err := s.authorizedPlugin(ctx, parserID, parserSelection{ID: parserID, Purpose: "ocr_fallback", Scope: ".pdf", Explicit: explicitUser})
	if err != nil {
		return nil, err
	}
	if !target.Supports(ext) {
		return nil, fmt.Errorf("parser %q does not support extension %q", parserID, ext)
	}
	sha := baseDoc.Book.SHA256
	if sha == "" {
		sha = rec.SHA256
	}
	revID := library.NewRevisionID(parserID)
	build := s.Lib.Config.Build
	parseOpts := parser.ParseOptions{
		BookID:          bookID,
		RevisionID:      revID,
		SourcePath:      srcPath,
		OriginalName:    filepath.Base(srcPath),
		SHA256:          sha,
		ParserHint:      parserID,
		SectionMinRunes: build.SectionMinRune,
		SectionMaxRunes: build.SectionMaxRune,
		TitleOverride:   baseDoc.Book.Title,
		AuthorOverride:  baseDoc.Book.Author,
		GenreOverride:   baseDoc.Book.Genre,
	}
	candidate, err := target.Parse(ctx, parseOpts)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", parserID, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	candidate.SchemaVersion = "1.0"
	candidate.Book.BookID = bookID
	candidate.Book.SHA256 = sha
	candidate.Book.ActiveRevID = revID
	if candidate.Book.CreatedAt.IsZero() {
		candidate.Book.CreatedAt = baseDoc.Book.CreatedAt
	}
	if candidate.Book.CreatedAt.IsZero() {
		candidate.Book.CreatedAt = now
	}
	candidate.Book.UpdatedAt = now
	if candidate.Book.Language == "" {
		candidate.Book.Language = baseDoc.Book.Language
	}
	if candidate.Book.Format == "" {
		candidate.Book.Format = baseDoc.Book.Format
	}
	candidate.Book.Profile = baseDoc.Book.Profile
	candidate.Book.Tags = slices.Clone(baseDoc.Book.Tags)
	candidate.Book.TagSource = baseDoc.Book.TagSource
	candidate.Book.SuggestedTags = slices.Clone(baseDoc.Book.SuggestedTags)
	candidate.Book.SuggestedProfile = baseDoc.Book.SuggestedProfile
	candidate.Revision.BookID = bookID
	candidate.Revision.RevisionID = revID
	if candidate.Revision.CreatedAt.IsZero() {
		candidate.Revision.CreatedAt = now
	}

	qualityOK, reason := parser.ShouldAdoptUpgrade(baseDoc, candidate)
	anchors, anns, err := s.loadBookAssets(ctx, bookID)
	if err != nil {
		return nil, err
	}
	sum := simulateAssetMigration(anchors, anns, candidate)
	baseMetrics := parser.MeasureQuality(baseDoc, qualityDiagnostics(baseDoc))
	candidateMetrics := parser.MeasureQuality(candidate, qualityDiagnostics(candidate))
	preview := &OCRUpgradePreview{
		BookID:                     bookID,
		BaseRevID:                  rec.ActiveRev,
		ExpectedGen:                rec.Generation,
		ParserID:                   parserID,
		SourcePath:                 srcPath,
		QualityOK:                  qualityOK,
		QualityReason:              reason,
		AddedTextChars:             max(0, candidateMetrics.CharCount-baseMetrics.CharCount),
		AddedTextPages:             max(0, candidateMetrics.TextPages-baseMetrics.TextPages),
		ExactAnchors:               sum.Exact,
		NeedsReviewAnchors:         sum.NeedsReview,
		OrphanedAnchors:            sum.Orphaned,
		UnmappedSectionAnnotations: sum.UnmappedSectionAnnotations,
		AssetSnapshotDigest:        bookAssetSnapshotDigest(anchors, anns),
		CandidateDoc:               candidate,
	}
	preview.RequiresConfirmation = !preview.QualityOK ||
		preview.NeedsReviewAnchors > 0 || preview.OrphanedAnchors > 0 || preview.UnmappedSectionAnnotations > 0
	return preview, nil
}

// CommitBookOCR atomically replaces the active revision with a previously
// previewed candidate after rechecking the generation and asset snapshot.
func (s *Service) CommitBookOCR(ctx context.Context, preview *OCRUpgradePreview, acceptDegraded bool) (*AddResult, error) {
	if preview == nil || preview.CandidateDoc == nil {
		return nil, errors.New("invalid OCR preview")
	}
	if !safeName(preview.BookID) {
		return nil, errors.New("valid book_id is required")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err = s.recoverPendingTransactions(ctx); err != nil {
		return nil, err
	}
	state, err := loadRevisions(s.Lib)
	if err != nil {
		return nil, err
	}
	rec, ok := state.Books[preview.BookID]
	if !ok || rec.Generation != preview.ExpectedGen || rec.ActiveRev != preview.BaseRevID {
		return nil, ErrConcurrentBookMutation
	}
	anchors, anns, err := s.loadBookAssets(ctx, preview.BookID)
	if err != nil {
		return nil, err
	}
	if bookAssetSnapshotDigest(anchors, anns) != preview.AssetSnapshotDigest {
		return nil, ErrConcurrentBookMutation
	}
	if !preview.QualityOK && !acceptDegraded {
		return nil, fmt.Errorf("%w: %s", ErrOCRQualityRejected, preview.QualityReason)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	doc := *preview.CandidateDoc
	if doc.Book.BookID != preview.BookID {
		return nil, fmt.Errorf("OCR candidate belongs to %q, not %q", doc.Book.BookID, preview.BookID)
	}
	if doc.Book.SHA256 == "" {
		doc.Book.SHA256 = rec.SHA256
	}
	if rec.SHA256 != "" && doc.Book.SHA256 != rec.SHA256 {
		return nil, errors.New("OCR candidate SHA-256 mismatch")
	}
	input := preview.SourcePath
	if input == "" {
		input, err = resolveBookSourcePath(s.Lib, &doc)
		if err != nil {
			return nil, err
		}
	}
	if cb, err := library.LoadCurationBooks(filepath.Join(s.Lib.Root, "curation")); err != nil {
		return nil, err
	} else {
		s.Lib.Books = cb
	}
	s.applyClassificationToBook(&doc.Book)
	doc.Book.UpdatedAt = time.Now().UTC()
	stats, err := s.commitImport(ctx, &doc, input, preview.ExpectedGen)
	if err != nil {
		return nil, err
	}
	return &AddResult{
		BookID:             doc.Book.BookID,
		RevisionID:         doc.Revision.RevisionID,
		Title:              doc.Book.Title,
		Format:             doc.Book.Format,
		Sections:           len(doc.Sections),
		Blocks:             len(doc.Blocks),
		Footnotes:          len(doc.Footnotes),
		CharCount:          doc.Revision.CharCount,
		ReboundAnchors:     stats.ReboundTier1,
		NeedsReviewAnchors: stats.NeedsReview,
		OrphanedAnchors:    stats.Orphaned,
		Warnings:           doc.Warnings,
	}, nil
}

func hasOCRAssetRiskWarning(warnings []string) bool {
	return slices.ContainsFunc(warnings, func(w string) bool {
		return strings.HasPrefix(w, ocrAssetRiskWarningPrefix)
	})
}

func (s *Service) keptActiveRevisionResult(bookID, revID string, warnings []string) (*AddResult, error) {
	doc, err := readDocument(s.Lib.DocIRPath(bookID, revID))
	if err != nil {
		return nil, err
	}
	return &AddResult{
		BookID:     bookID,
		RevisionID: revID,
		Title:      doc.Book.Title,
		Format:     doc.Book.Format,
		Sections:   len(doc.Sections),
		Blocks:     len(doc.Blocks),
		Footnotes:  len(doc.Footnotes),
		CharCount:  doc.Revision.CharCount,
		Skipped:    true,
		Warnings:   warnings,
	}, nil
}

// guardExistingRevisionUpgrade prevents non-preview reparses from silently
// replacing an active revision when existing anchors/annotations would drift.
func (s *Service) guardExistingRevisionUpgrade(ctx context.Context, bookID string, expectedGen uint64, doc *model.CanonicalDocument) (*AddResult, error) {
	state, err := loadRevisions(s.Lib)
	if err != nil {
		return nil, err
	}
	rec := state.Books[bookID]
	if rec.Deleted || rec.ActiveRev == "" {
		return nil, nil
	}
	if rec.Generation != expectedGen {
		return nil, ErrConcurrentBookMutation
	}
	warnings := slices.Clone(doc.Warnings)
	if hasOCRAssetRiskWarning(warnings) {
		return s.keptActiveRevisionResult(bookID, rec.ActiveRev, warnings)
	}
	anchors, anns, err := s.loadBookAssets(ctx, bookID)
	if err != nil {
		return nil, err
	}
	sum := simulateAssetMigration(anchors, anns, doc)
	if !sum.risky() {
		return nil, nil
	}
	warnings = append(warnings, fmt.Sprintf(
		"Reparse requires manual preview and confirmation: the new revision would leave %d needs_review anchors, %d orphaned anchors, and %d unmapped section annotations. Active revision %s was kept.",
		sum.NeedsReview, sum.Orphaned, sum.UnmappedSectionAnnotations, rec.ActiveRev))
	return s.keptActiveRevisionResult(bookID, rec.ActiveRev, warnings)
}
