package wiki

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

func readingRefreshRank(s model.AnchorStatus) int {
	switch s {
	case model.AnchorOrphaned:
		return 2
	case model.AnchorNeedsReview:
		return 1
	default:
		return 0
	}
}

func readingRefreshPromote(cur, next model.AnchorStatus) model.AnchorStatus {
	if readingRefreshRank(next) > readingRefreshRank(cur) {
		return next
	}
	return cur
}

// anchorStatusFromIDs aggregates persisted anchor states for display bindings.
// Empty bindings surface as needs_review; unknown/orphaned anchors surface as
// orphaned so the reader badge flips to citation_missing.
func anchorStatusFromIDs(ids []string, statuses map[string]model.AnchorStatus) model.AnchorStatus {
	if len(ids) == 0 {
		return model.AnchorNeedsReview
	}
	agg := model.AnchorActive
	for _, id := range ids {
		st, ok := statuses[id]
		if !ok {
			st = model.AnchorOrphaned
		}
		agg = readingRefreshPromote(agg, st)
	}
	return agg
}

func readReadingJSON(path string, v any) (bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := json.Unmarshal(data, v); err != nil {
		return false, fmt.Errorf("parse %s: %w", path, err)
	}
	return true, nil
}

func writeReadingJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readingGroupDisplay(childDisplays []model.ReaderDisplayBadge, revisionID string) (model.FiveDimStatus, model.ReaderDisplayBadge) {
	verified := false
	for _, d := range childDisplays {
		if d.Group == "verified_evidence" {
			verified = true
			break
		}
	}
	status := model.FiveDimStatus{
		Support:       model.SupportAndAttributionStatus{LogicMode: "all"},
		Coverage:      model.CoverageAndChannelStatus{Parsed: true, LexicalIndexed: true, Interpreted: true, Citable: verified},
		Applicability: model.ApplicabilityAndComparabilityStatus{State: "applicable"},
	}
	if verified {
		status.Anchor = model.AnchorActive
		status.Support.Status = "supported"
	} else {
		status.Anchor = model.AnchorNeedsReview
		status.Support.Status = "partial"
	}
	return status, model.SynthesizeReaderDisplay(status, model.ScopeDisplayContext{RevisionID: revisionID})
}

// RefreshReadingViewAnchorStatuses recomputes anchor-derived status and reader
// display badges on persisted reading views after anchors change state (legacy
// migration, needs_review resolution, reparse/OCR re-indexing).
func RefreshReadingViewAnchorStatuses(lib *library.Library, meta storage.MetaStore, bookID, revID string) error {
	if lib == nil {
		return errors.New("refresh reading anchor statuses: nil library")
	}
	bookID = strings.TrimSpace(bookID)
	revID = strings.TrimSpace(revID)
	if bookID == "" || revID == "" {
		return errors.New("refresh reading anchor statuses: missing book or revision")
	}
	if meta == nil {
		return nil
	}
	anchors, err := meta.ListAnchorsByBook(context.Background(), bookID)
	if err != nil {
		return err
	}
	statuses := make(map[string]model.AnchorStatus, len(anchors))
	for _, a := range anchors {
		statuses[a.AnchorID] = a.Status
	}
	dir := filepath.Join(lib.Root, "build", "reading", bookID, revID)
	matrixPath := filepath.Join(dir, "matrix.json")
	var matrix model.BookMatrix
	if ok, err := readReadingJSON(matrixPath, &matrix); err != nil {
		return err
	} else if ok {
		for i := range matrix.Cells {
			cell := &matrix.Cells[i]
			cell.Status.Anchor = anchorStatusFromIDs(cell.AnchorIDs, statuses)
			if cell.Status.Anchor != model.AnchorActive {
				cell.Status.Coverage.Citable = false
			}
			cell.Display = model.SynthesizeReaderDisplay(cell.Status, cell.ScopeNote)
		}
		if err := writeReadingJSONAtomic(matrixPath, matrix); err != nil {
			return err
		}
	}
	mindmapPath := filepath.Join(dir, "mindmap.json")
	var mindmap model.BookMindmap
	if ok, err := readReadingJSON(mindmapPath, &mindmap); err != nil {
		return err
	} else if ok {
		children := map[string][]int{}
		for i := range mindmap.Nodes {
			parent := mindmap.Nodes[i].ParentID
			children[parent] = append(children[parent], i)
		}
		var recompute func(id string) []model.ReaderDisplayBadge
		recompute = func(id string) []model.ReaderDisplayBadge {
			var displays []model.ReaderDisplayBadge
			for _, idx := range children[id] {
				node := &mindmap.Nodes[idx]
				if node.NodeKind == "evidence_cell" {
					node.Status.Anchor = anchorStatusFromIDs(node.AnchorIDs, statuses)
					if node.Status.Anchor != model.AnchorActive {
						node.Status.Coverage.Citable = false
					}
					node.Display = model.SynthesizeReaderDisplay(node.Status, model.ScopeDisplayContext{RevisionID: revID})
					displays = append(displays, node.Display)
					continue
				}
				childDisplays := recompute(node.ID)
				status, display := readingGroupDisplay(childDisplays, revID)
				node.Status = status
				node.Display = display
				displays = append(displays, display)
			}
			return displays
		}
		for _, idx := range children[""] {
			node := &mindmap.Nodes[idx]
			if node.NodeKind != "structural_group" {
				continue
			}
			childDisplays := recompute(node.ID)
			status, display := readingGroupDisplay(childDisplays, revID)
			node.Status = status
			node.Display = display
		}
		if err := writeReadingJSONAtomic(mindmapPath, mindmap); err != nil {
			return err
		}
	}
	return nil
}
