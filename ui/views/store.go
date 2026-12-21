package views

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/workspace"
)

// Workspace persistence types are aliases of internal/workspace so the UI and
// the kernel share one on-disk schema (per-object JSON files under workspace/).
type (
	AgentTraceStep = workspace.AgentTraceStep
	ThreadMessage  = workspace.ThreadMessage
	Thread         = workspace.Thread
	OutputSlide    = workspace.OutputSlide
	OutlineRow     = workspace.OutlineRow
	OutputDoc      = workspace.OutputDoc
	Annotation     = workspace.Annotation
	WorkspaceData  = workspace.WorkspaceData
	QueryRef       = workspace.QueryRef
	PinboardItem   = workspace.PinboardItem
	Pinboard       = workspace.Pinboard
)

// LoadWorkspaceData migrates any legacy .ardea/workspace.json payload and loads
// all threads, outputs, and annotations for the library.
func LoadWorkspaceData(libDir string) (WorkspaceData, error) {
	if strings.TrimSpace(libDir) == "" {
		return WorkspaceData{}, fmt.Errorf("workspace: empty library root")
	}
	if _, err := workspace.MigrateLegacyWorkspace(libDir); err != nil {
		return WorkspaceData{}, err
	}
	return workspace.LoadWorkspaceData(libDir)
}

// SaveThread persists a single thread atomically with optimistic concurrency.
func SaveThread(libDir string, th *Thread) error {
	return workspace.SaveThread(libDir, th)
}

// DeleteThread removes a thread file.
func DeleteThread(libDir, id string) error {
	return workspace.DeleteThread(libDir, id)
}

// SaveOutput persists a single output document atomically.
func SaveOutput(libDir string, doc *OutputDoc) error {
	return workspace.SaveOutput(libDir, doc)
}

// DeleteOutput removes an output document file.
func DeleteOutput(libDir, id string) error {
	return workspace.DeleteOutput(libDir, id)
}

// LoadPinboard loads pinned evidence passages from workspace/pinboard.json.
func LoadPinboard(libDir string) (Pinboard, error) {
	return workspace.LoadPinboard(libDir)
}

// SavePinboard persists the evidence pinboard atomically with optimistic concurrency.
func SavePinboard(libDir string, pb *Pinboard) error {
	return workspace.SavePinboard(libDir, pb)
}

// SaveBookAnnotations atomically replaces the annotations stored for one book.
func SaveBookAnnotations(libDir, bookID string, anns []Annotation) error {
	return workspace.SaveBookAnnotations(libDir, bookID, anns)
}

// SaveWorkspaceData persists a full workspace snapshot per object through
// internal/workspace and removes objects that are no longer present.
func SaveWorkspaceData(libDir string, data WorkspaceData) error {
	if strings.TrimSpace(libDir) == "" {
		return fmt.Errorf("workspace: empty library root")
	}
	if _, err := workspace.MigrateLegacyWorkspace(libDir); err != nil {
		return err
	}
	existing, err := workspace.LoadWorkspaceData(libDir)
	if err != nil {
		return err
	}

	keepThreads := make(map[string]bool, len(data.Threads))
	for i := range data.Threads {
		if err := workspace.SaveThread(libDir, &data.Threads[i]); err != nil {
			return err
		}
		keepThreads[data.Threads[i].ID] = true
	}
	for _, old := range existing.Threads {
		if !keepThreads[old.ID] {
			if err := workspace.DeleteThread(libDir, old.ID); err != nil {
				return err
			}
		}
	}

	keepOutputs := make(map[string]bool, len(data.Outputs))
	for i := range data.Outputs {
		if err := workspace.SaveOutput(libDir, &data.Outputs[i]); err != nil {
			return err
		}
		keepOutputs[data.Outputs[i].ID] = true
	}
	for _, old := range existing.Outputs {
		if !keepOutputs[old.ID] {
			if err := workspace.DeleteOutput(libDir, old.ID); err != nil {
				return err
			}
		}
	}

	byBook := make(map[string][]workspace.Annotation)
	var books []string
	keepBooks := make(map[string]bool)
	for _, a := range data.Annotations {
		if strings.TrimSpace(a.BookID) == "" {
			return fmt.Errorf("workspace: annotation %q has empty book_id", a.ID)
		}
		if !keepBooks[a.BookID] {
			keepBooks[a.BookID] = true
			books = append(books, a.BookID)
		}
		byBook[a.BookID] = append(byBook[a.BookID], a)
	}
	for _, bookID := range books {
		if err := workspace.SaveBookAnnotations(libDir, bookID, byBook[bookID]); err != nil {
			return err
		}
	}
	oldBooks := make(map[string]bool)
	for _, a := range existing.Annotations {
		if a.BookID != "" && !keepBooks[a.BookID] {
			oldBooks[a.BookID] = true
		}
	}
	for bookID := range oldBooks {
		if err := workspace.SaveBookAnnotations(libDir, bookID, nil); err != nil {
			return err
		}
	}
	return nil
}

// ExportOutputFile writes an OutputDoc to disk as Markdown (including Marp slide frontmatter for PPT).
func ExportOutputFile(doc OutputDoc, outPath string) error {
	if strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("empty export path")
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	switch doc.Kind {
	case "ppt":
		b.WriteString("---\nmarp: true\ntheme: default\npaginate: true\n---\n\n")
		for i, sl := range doc.Slides {
			if i > 0 {
				b.WriteString("\n---\n\n")
			}
			b.WriteString("# " + sl.Title + "\n\n")
			for _, pt := range sl.Bullets {
				b.WriteString("- " + pt + "\n")
			}
			if len(sl.Cites) > 0 {
				b.WriteString("\n引用：")
				for _, cid := range sl.Cites {
					if cid = strings.TrimSpace(cid); cid != "" {
						b.WriteString(" [^" + cid + "]")
					}
				}
				b.WriteString("\n")
			}
			if sl.Notes != "" {
				b.WriteString("\n<!-- " + sl.Notes + " -->\n")
			}
		}
		cites := make([]string, 0, len(doc.Cites))
		seenCite := map[string]bool{}
		addCite := func(cid string) {
			cid = strings.TrimSpace(cid)
			if cid == "" || seenCite[cid] {
				return
			}
			seenCite[cid] = true
			cites = append(cites, cid)
		}
		for _, cid := range doc.Cites {
			addCite(cid)
		}
		for _, sl := range doc.Slides {
			for _, cid := range sl.Cites {
				addCite(cid)
			}
		}
		if len(cites) > 0 {
			b.WriteString("\n---\n\n# 原典引文汇总\n\n")
			for _, cid := range cites {
				b.WriteString("- [^" + cid + "]\n")
			}
		}
	case "outline":
		b.WriteString("# " + doc.Title + "\n\n")
		if doc.Summary != "" {
			b.WriteString(doc.Summary + "\n\n")
		}
		b.WriteString("| 章节/维度 | 核心主张 | 支撑依据 | 原典来源 |\n|---|---|---|---|\n")
		for _, r := range doc.Rows {
			b.WriteString(fmt.Sprintf("| %s | %s | %s | %s |\n", r.Section, r.Claim, r.Support, r.Source))
		}
	default:
		if strings.TrimSpace(doc.Markdown) != "" {
			b.WriteString(doc.Markdown)
		} else {
			b.WriteString("# " + doc.Title + "\n\n" + doc.Summary + "\n")
		}
	}
	return os.WriteFile(outPath, []byte(b.String()), 0o644)
}

// NowStamp returns a short local timestamp for UI items.
func NowStamp() string {
	return time.Now().Format("2006-01-02 15:04")
}
