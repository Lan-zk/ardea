package views

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ThreadMessage represents one turn in a library Q&A conversation.
type ThreadMessage struct {
	ID        string   `json:"id"`
	Role      string   `json:"role"` // "user" | "assistant"
	Text      string   `json:"text"`
	Cites     []string `json:"cites,omitempty"`
	OutputID  string   `json:"output_id,omitempty"`
	CreatedAt string   `json:"created_at"`
}

// Thread represents a multi-turn Q&A session scoped to a library (and optional book subset).
type Thread struct {
	ID        string          `json:"id"`
	Title     string          `json:"title"`
	BookIDs   []string        `json:"book_ids,omitempty"`
	Messages  []ThreadMessage `json:"messages"`
	UpdatedAt string          `json:"updated_at"`
}

// OutputSlide represents a single slide in a PPT-style deck artifact.
type OutputSlide struct {
	Title   string   `json:"title"`
	Bullets []string `json:"bullets"`
	Notes   string   `json:"notes,omitempty"`
	Cites   []string `json:"cites,omitempty"`
}

// OutlineRow represents a structured comparison row in an outline artifact.
type OutlineRow struct {
	Section string `json:"section"`
	Claim   string `json:"claim"`
	Support string `json:"support"`
	Source  string `json:"source"`
}

// OutputDoc represents a generated deliverable (Markdown, PPT Deck, or Outline) with source citations.
type OutputDoc struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"` // "md" | "ppt" | "outline"
	Title     string        `json:"title"`
	ThreadID  string        `json:"thread_id,omitempty"`
	Summary   string        `json:"summary"`
	Markdown  string        `json:"markdown,omitempty"`
	Slides    []OutputSlide `json:"slides,omitempty"`
	Rows      []OutlineRow  `json:"rows,omitempty"`
	Cites     []string      `json:"cites,omitempty"`
	UpdatedAt string        `json:"updated_at"`
}

// Annotation represents a user reading note anchored to a book passage.
type Annotation struct {
	ID           string   `json:"id"`
	BookID       string   `json:"book_id"`
	SectionID    string   `json:"section_id"`
	ParagraphIdx int      `json:"paragraph_idx"`
	Quote        string   `json:"quote"`
	Note         string   `json:"note"`
	Tags         []string `json:"tags,omitempty"`
	CreatedAt    string   `json:"created_at"`
}

// WorkspaceData stores per-library threads, generated outputs, and reader annotations.
type WorkspaceData struct {
	Threads     []Thread     `json:"threads"`
	Outputs     []OutputDoc  `json:"outputs"`
	Annotations []Annotation `json:"annotations"`
}

func workspaceDataPath(libDir string) string {
	return filepath.Join(libDir, ".ardea", "workspace.json")
}

// LoadWorkspaceData loads threads, outputs, and annotations from <libDir>/.ardea/workspace.json.
func LoadWorkspaceData(libDir string) WorkspaceData {
	var data WorkspaceData
	if strings.TrimSpace(libDir) == "" {
		return data
	}
	raw, err := os.ReadFile(workspaceDataPath(libDir))
	if err != nil {
		return data
	}
	_ = json.Unmarshal(raw, &data)
	return data
}

// SaveWorkspaceData persists threads, outputs, and annotations atomically.
func SaveWorkspaceData(libDir string, data WorkspaceData) error {
	if strings.TrimSpace(libDir) == "" {
		return nil
	}
	p := workspaceDataPath(libDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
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
			if sl.Notes != "" {
				b.WriteString("\n<!-- " + sl.Notes + " -->\n")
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
