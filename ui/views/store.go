package views

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
	Bookmark       = workspace.Bookmark
	Bookmarks      = workspace.Bookmarks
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

// SortThreads orders threads with pinned items first, then UpdatedAt descending.
func SortThreads(threads []Thread) {
	workspace.SortThreads(threads)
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

// LoadBookmarks loads saved reader bookmarks from workspace/bookmarks.json.
func LoadBookmarks(libDir string) (Bookmarks, error) {
	return workspace.LoadBookmarks(libDir)
}

// SaveBookmarks persists reader bookmarks atomically with optimistic concurrency.
func SaveBookmarks(libDir string, bm *Bookmarks) error {
	return workspace.SaveBookmarks(libDir, bm)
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

// AnchorLookupFunc resolves a persistent anchor ID to book title, section path, and verbatim quote.
type AnchorLookupFunc func(id string) (bookTitle, sectionPath, exact string, ok bool)

var reFootnoteDefLine = regexp.MustCompile(`(?m)^\[\^([^\]\r\n]+)\]:`)

func existingFootnoteIDs(text string) map[string]bool {
	out := map[string]bool{}
	for _, m := range reFootnoteDefLine.FindAllStringSubmatch(text, -1) {
		if len(m) >= 2 {
			out[strings.TrimSpace(m[1])] = true
		}
	}
	return out
}

func formatCitationFootnote(id, bookTitle, sectionPath, exact string) string {
	var parts []string
	if t := strings.TrimSpace(bookTitle); t != "" {
		parts = append(parts, FormatBookTitle(t))
	}
	if s := strings.TrimSpace(sectionPath); s != "" {
		parts = append(parts, s)
	}
	if q := strings.TrimSpace(exact); q != "" {
		parts = append(parts, fmt.Sprintf("%q", q))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("[^%s]: （引文详情暂不可用）", id)
	}
	return fmt.Sprintf("[^%s]: %s", id, strings.Join(parts, " — "))
}

func collectMissingMessageFootnotes(msg ThreadMessage, seen map[string]bool, lookup AnchorLookupFunc) []string {
	var lines []string
	for _, rawID := range msg.Cites {
		id := strings.TrimSpace(rawID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		var bookTitle, sectionPath, exact string
		if lookup != nil {
			bookTitle, sectionPath, exact, _ = lookup(id)
		}
		lines = append(lines, formatCitationFootnote(id, bookTitle, sectionPath, exact))
	}
	for _, ref := range msg.QueryRefs {
		id := strings.TrimSpace(ref.QRefID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		var bookTitle string
		if lookup != nil {
			if bt, _, _, ok := lookup(id); ok {
				bookTitle = bt
			}
		}
		secPath := strings.Join(ref.SectionPath, " / ")
		if ref.PageLabel != "" {
			if secPath != "" {
				secPath += " (" + ref.PageLabel + ")"
			} else {
				secPath = ref.PageLabel
			}
		}
		lines = append(lines, formatCitationFootnote(id, bookTitle, secPath, ref.Exact))
	}
	return lines
}

// FormatMessageMarkdownWithCitations returns the message Markdown with missing
// anchor and QueryRef footnote definitions appended without duplicating existing ones.
func FormatMessageMarkdownWithCitations(msg ThreadMessage, lookup AnchorLookupFunc) string {
	body := strings.TrimSpace(msg.Text)
	seen := existingFootnoteIDs(body)
	lines := collectMissingMessageFootnotes(msg, seen, lookup)
	if len(lines) == 0 {
		return body
	}
	if body == "" {
		return strings.Join(lines, "\n")
	}
	return body + "\n\n" + strings.Join(lines, "\n")
}

// ExportThreadMarkdown formats a full Q&A thread as Markdown with a deduplicated citation summary.
func ExportThreadMarkdown(th Thread, lookup AnchorLookupFunc) string {
	var b strings.Builder
	title := strings.TrimSpace(th.Title)
	if title == "" {
		title = "未命名对话"
	}
	b.WriteString("# " + title + "\n\n")
	var meta []string
	if strings.TrimSpace(th.UpdatedAt) != "" {
		meta = append(meta, "更新时间："+th.UpdatedAt)
	}
	meta = append(meta, fmt.Sprintf("消息数：%d", len(th.Messages)))
	if th.Pinned {
		meta = append(meta, "状态：已置顶")
	}
	if th.Archived {
		meta = append(meta, "状态：已归档")
	}
	b.WriteString("> " + strings.Join(meta, " · ") + "\n")

	turnIdx := 0
	allSeen := map[string]bool{}
	var summaryFootnotes []string
	for _, msg := range th.Messages {
		if msg.Role == "user" {
			turnIdx++
			fmt.Fprintf(&b, "\n## 提问 %d\n\n", turnIdx)
			if s := strings.TrimSpace(msg.ScopeSummary); s != "" {
				b.WriteString("*范围：" + s + "*\n\n")
			}
			b.WriteString(strings.TrimSpace(msg.Text) + "\n")
			continue
		}
		if turnIdx == 0 {
			turnIdx = 1
		}
		var headerMeta []string
		if m := strings.TrimSpace(msg.Model); m != "" {
			headerMeta = append(headerMeta, m)
		}
		if ts := strings.TrimSpace(msg.CreatedAt); ts != "" {
			headerMeta = append(headerMeta, ts)
		}
		if msg.Failed {
			headerMeta = append(headerMeta, "调用失败")
		}
		header := fmt.Sprintf("\n### 回答 %d", turnIdx)
		if len(headerMeta) > 0 {
			header += "（" + strings.Join(headerMeta, " · ") + "）"
		}
		b.WriteString(header + "\n\n")
		b.WriteString(strings.TrimSpace(msg.Text) + "\n")
		for id := range existingFootnoteIDs(msg.Text) {
			allSeen[id] = true
		}
		summaryFootnotes = append(summaryFootnotes, collectMissingMessageFootnotes(msg, allSeen, lookup)...)
	}
	if len(summaryFootnotes) > 0 {
		b.WriteString("\n## 原典引文汇总\n\n")
		b.WriteString(strings.Join(summaryFootnotes, "\n") + "\n")
	}
	return b.String()
}

// ExportThreadFile writes a thread as a Markdown file to outPath.
func ExportThreadFile(th Thread, outPath string, lookup AnchorLookupFunc) error {
	if strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("empty export path")
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(outPath, []byte(ExportThreadMarkdown(th, lookup)), 0o644)
}

// ExportWikiMarkdownFile writes a Wiki page's Markdown content to outPath.
func ExportWikiMarkdownFile(title, slug, markdown, outPath string) error {
	if strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("empty export path")
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	h := strings.TrimSpace(title)
	if h == "" {
		h = strings.TrimSpace(slug)
	}
	if h != "" && !strings.HasPrefix(strings.TrimSpace(markdown), "# ") {
		b.WriteString("# " + h + "\n\n")
	}
	b.WriteString(strings.TrimRight(markdown, "\n") + "\n")
	return os.WriteFile(outPath, []byte(b.String()), 0o644)
}

// ExportAnnotationsMarkdown formats annotations as a readable Markdown document.
func ExportAnnotationsMarkdown(title string, anns []Annotation, bookTitles map[string]string) string {
	var b strings.Builder
	if strings.TrimSpace(title) == "" {
		title = "阅读批注"
	}
	b.WriteString("# " + strings.TrimSpace(title) + "\n\n")
	fmt.Fprintf(&b, "> 共 %d 条批注\n", len(anns))
	for i, ann := range anns {
		bookName := strings.TrimSpace(ann.BookID)
		if bt := strings.TrimSpace(bookTitles[ann.BookID]); bt != "" {
			bookName = bt
		}
		var header []string
		if bookName != "" {
			header = append(header, FormatBookTitle(bookName))
		}
		if ts := strings.TrimSpace(ann.CreatedAt); ts != "" {
			header = append(header, ts)
		}
		if ann.Original != nil && len(ann.Original.SectionPath) > 0 {
			header = append(header, strings.Join(ann.Original.SectionPath, " / "))
		}
		fmt.Fprintf(&b, "\n## %d. %s\n\n", i+1, strings.Join(header, " · "))
		quote := strings.TrimSpace(ann.Quote)
		if quote == "" && ann.Original != nil {
			quote = strings.TrimSpace(ann.Original.Quote)
		}
		if quote == "" && ann.Anchor != nil {
			quote = strings.TrimSpace(ann.Anchor.Exact)
		}
		if quote != "" {
			b.WriteString("> " + strings.ReplaceAll(quote, "\n", "\n> ") + "\n\n")
		}
		b.WriteString(strings.TrimSpace(ann.Note) + "\n")
		if ann.SourceRemoved {
			b.WriteString("\n*注：来源书目已移除，批注快照已保留。*\n")
		}
	}
	return b.String()
}

// ExportAnnotationsFile writes formatted annotation Markdown to outPath.
func ExportAnnotationsFile(title string, anns []Annotation, bookTitles map[string]string, outPath string) error {
	if strings.TrimSpace(outPath) == "" {
		return fmt.Errorf("empty export path")
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(outPath, []byte(ExportAnnotationsMarkdown(title, anns, bookTitles)), 0o644)
}

// NowStamp returns a short local timestamp for UI items.
func NowStamp() string {
	return time.Now().Format("2006-01-02 15:04:05")
}
