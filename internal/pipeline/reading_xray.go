package pipeline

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
	"github.com/Lan-zk/ardea/internal/wiki"
)

const readingXRayFormat = `JSON: {
 "suggested_primary_lens":"expository|practical|fiction|history|anthology|reference|",
 "suggested_secondary_lenses":["..."],
 "outline":["..."],
 "questions":["..."],
 "hypotheses":["..."]
}`

var readingXRaySchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"suggested_primary_lens": map[string]any{"type": "string", "enum": []string{"", model.LensExpository, model.LensPractical, model.LensFiction, model.LensHistory, model.LensAnthology, model.LensReference}},
		"suggested_secondary_lenses": map[string]any{
			"type": "array", "items": map[string]any{"type": "string"},
		},
		"outline":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"questions":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		"hypotheses": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	},
	"required": []string{"suggested_primary_lens", "suggested_secondary_lenses", "outline", "questions", "hypotheses"},
}

func readingDir(lib *library.Library, bookID, revID string) string {
	return filepath.Join(lib.Root, "build", "reading", bookID, revID)
}

func readingRevision(doc *model.CanonicalDocument) string {
	if doc == nil {
		return ""
	}
	if doc.Revision.RevisionID != "" {
		return doc.Revision.RevisionID
	}
	return doc.Book.ActiveRevID
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeAtomic(path, data)
}

func readJSONFile(path string, target any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func emitReadingProgress(b *build, stage string, done, total int, msg string) {
	if b == nil || b.opts.ProgressFn == nil {
		return
	}
	b.opts.ProgressFn(stage, done, total, msg)
}

func readingPromptHash(prompts map[string]string, file, format string, schema map[string]any) string {
	schemaJSON, _ := json.Marshal(schema)
	return wiki.HashText(prompts[file] + format + string(schemaJSON))
}

func readingModelHash(lib *library.Library) string {
	cfg := lib.Config.LLM
	return wiki.HashText(cfg.FastModel + "\x00" + cfg.StrongModel + "\x00" + cfg.AuditModel)
}

// RunBookInspectXRay runs Pass 1: an inspectional X-Ray over the table of
// contents, front paratext, closing section and navigation assets. Its output
// is hypotheses only; it never records "already read" state and never touches
// full/deep reading progress.
func (e *Engine) RunBookInspectXRay(ctx context.Context, doc *model.CanonicalDocument, mode string) (*model.BookXRay, error) {
	if e == nil || e.Lib == nil {
		return nil, errors.New("inspect xray: missing library")
	}
	return e.runBookInspectXRayWithBuild(ctx, e.newBuild(BuildOptions{Mode: mode}), doc)
}

func (e *Engine) runBookInspectXRayWithBuild(ctx context.Context, b *build, doc *model.CanonicalDocument) (*model.BookXRay, error) {
	if doc == nil {
		return nil, errors.New("inspect xray: nil document")
	}
	if e == nil || e.Lib == nil {
		return nil, errors.New("inspect xray: missing library")
	}
	bookID := doc.Book.BookID
	revID := readingRevision(doc)
	if bookID == "" || revID == "" {
		return nil, errors.New("inspect xray: missing book or revision id")
	}
	if b == nil {
		b = e.newBuild(BuildOptions{Mode: "inspect"})
	}
	input := buildXRayInput(doc)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	emitReadingProgress(b, "预读检视 X-Ray", 0, 1, "开始预读检视")
	var response struct {
		SuggestedPrimaryLens     string   `json:"suggested_primary_lens"`
		SuggestedSecondaryLenses []string `json:"suggested_secondary_lenses"`
		Outline                  []string `json:"outline"`
		Questions                []string `json:"questions"`
		Hypotheses               []string `json:"hypotheses"`
	}
	if _, err := b.chatWithSchema(ctx, "reading_xray.md", readingXRayFormat, input, readingXRaySchema, &response); err != nil {
		return nil, fmt.Errorf("inspect xray: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	xray := &model.BookXRay{
		BookID:               bookID,
		RevisionID:           revID,
		SuggestedPrimaryLens: normalizeSuggestedLens(response.SuggestedPrimaryLens),
		Outline:              cleanStringList(response.Outline, 64),
		Questions:            cleanStringList(response.Questions, 24),
		Hypotheses:           cleanStringList(response.Hypotheses, 24),
	}
	seen := map[string]bool{xray.SuggestedPrimaryLens: true}
	for _, lens := range response.SuggestedSecondaryLenses {
		lens = strings.ToLower(strings.TrimSpace(lens))
		if !model.ValidReadingLens(lens) || seen[lens] {
			continue
		}
		seen[lens] = true
		xray.SuggestedSecondaryLenses = append(xray.SuggestedSecondaryLenses, lens)
		if len(xray.SuggestedSecondaryLenses) >= 3 {
			break
		}
	}
	path := filepath.Join(readingDir(e.Lib, bookID, revID), "xray.json")
	if err := writeJSONAtomic(path, xray); err != nil {
		return nil, err
	}
	emitReadingProgress(b, "预读检视 X-Ray", 1, 1, "预读检视完成")
	return xray, nil
}

func normalizeSuggestedLens(lens string) string {
	lens = strings.ToLower(strings.TrimSpace(lens))
	if !model.ValidReadingLens(lens) {
		return ""
	}
	return lens
}

func cleanStringList(items []string, limit int) []string {
	var out []string
	seen := map[string]bool{}
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

func buildXRayInput(doc *model.CanonicalDocument) string {
	var b strings.Builder
	b.WriteString("书名: ")
	b.WriteString(doc.Book.Title)
	if doc.Book.Author != "" {
		b.WriteString("\n作者: ")
		b.WriteString(doc.Book.Author)
	}
	if g := bookGenreLabel(doc.Book); g != "" {
		b.WriteString("\n体裁: ")
		b.WriteString(g)
	}
	b.WriteString("\n\n## 目录\n")
	for _, sec := range doc.Sections {
		fmt.Fprintf(&b, "%d. [%s] %s (zone=%s, runes=%d)\n", sec.Seq, strings.Join(sec.HeadingPath, " / "), sec.Title, sec.Zone, sec.RuneCount)
	}
	blocksBySection := map[string][]model.Block{}
	for _, blk := range doc.Blocks {
		blocksBySection[blk.SectionID] = append(blocksBySection[blk.SectionID], blk)
	}
	sectionText := func(sec model.Section, limit int) string {
		var sb strings.Builder
		for _, blk := range blocksBySection[sec.SectionID] {
			sb.WriteString(blk.RawText)
			sb.WriteString("\n")
		}
		return clipRunes(sb.String(), limit)
	}
	var front []model.Section
	var body []model.Section
	for _, sec := range doc.Sections {
		if isNonContentSection(sec) {
			continue
		}
		if sec.Zone == "front_paratext" {
			front = append(front, sec)
		} else if sec.Zone == "body" || sec.Zone == "" {
			body = append(body, sec)
		}
	}
	if len(front) == 0 {
		for _, sec := range body {
			title := strings.ToLower(sec.Title)
			if strings.Contains(title, "前言") || strings.Contains(title, "序") || strings.Contains(title, "导言") ||
				strings.Contains(title, "introduction") || strings.Contains(title, "preface") || strings.Contains(title, "foreword") {
				front = append(front, sec)
			}
		}
	}
	if len(front) > 0 {
		b.WriteString("\n## 前置辅文 / 导言\n")
		for i, sec := range front {
			if i >= 2 {
				break
			}
			b.WriteString("### " + sec.Title + "\n" + sectionText(sec, 3000) + "\n")
		}
	}
	if len(body) > 0 {
		last := body[len(body)-1]
		b.WriteString("\n## 结尾章节\n### " + last.Title + "\n" + sectionText(last, 2500) + "\n")
	}
	if doc.NavAssets != nil {
		if len(doc.NavAssets.IndexEntries) > 0 {
			b.WriteString("\n## 索引（节选）\n")
			for i, entry := range doc.NavAssets.IndexEntries {
				if i >= 60 {
					break
				}
				line := entry.Term
				if entry.Subterm != "" {
					line += " — " + entry.Subterm
				}
				b.WriteString(line + "\n")
			}
		}
		if len(doc.NavAssets.Bibliography) > 0 {
			fmt.Fprintf(&b, "\n## 参考书目（共 %d 条，节选）\n", len(doc.NavAssets.Bibliography))
			for i, entry := range doc.NavAssets.Bibliography {
				if i >= 25 {
					break
				}
				b.WriteString(entry.RawText + "\n")
			}
		}
	}
	return b.String()
}

func clipRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

// LoadBookXRay reads the persisted Pass 1 hypotheses for a book revision.
func LoadBookXRay(lib *library.Library, bookID, revID string) (*model.BookXRay, error) {
	if lib == nil {
		return nil, errors.New("load xray: nil library")
	}
	path := filepath.Join(readingDir(lib, bookID, revID), "xray.json")
	var xray model.BookXRay
	if err := readJSONFile(path, &xray); err != nil {
		return nil, err
	}
	if xray.BookID == "" {
		xray.BookID = bookID
	}
	if xray.RevisionID == "" {
		xray.RevisionID = revID
	}
	return &xray, nil
}

func sectionMatchesLensPrefix(sec model.Section, prefix string) bool {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" {
		return false
	}
	joined := strings.Join(sec.HeadingPath, " / ")
	for _, candidate := range []string{sec.Title, joined, strings.Join(sec.HeadingPath, ">"), strings.Join(sec.HeadingPath, "/")} {
		if candidate != "" && strings.HasPrefix(candidate, prefix) {
			return true
		}
	}
	for _, h := range sec.HeadingPath {
		if strings.HasPrefix(h, prefix) {
			return true
		}
	}
	return false
}

// EffectiveLens resolves the reading lens for a section. Manual curation
// (SectionLensOverrides, then PrimaryLens) always wins over BookXRay
// suggestions. An empty lens means low confidence: callers fall back to
// general observation.
func EffectiveLens(cls model.BookClassification, xray *model.BookXRay, sec model.Section) model.ReadingLens {
	for _, override := range cls.SectionLensOverrides {
		if !model.ValidReadingLens(override.Lens) {
			continue
		}
		if override.SectionID != "" && override.SectionID == sec.SectionID {
			return override.Lens
		}
		if override.HeadingPrefix != "" && sectionMatchesLensPrefix(sec, override.HeadingPrefix) {
			return override.Lens
		}
	}
	if model.ValidReadingLens(strings.ToLower(strings.TrimSpace(cls.PrimaryLens))) {
		return strings.ToLower(strings.TrimSpace(cls.PrimaryLens))
	}
	if xray != nil {
		if lens := normalizeSuggestedLens(xray.SuggestedPrimaryLens); lens != "" {
			return lens
		}
	}
	return ""
}

func bookEffectiveLens(cls model.BookClassification, xray *model.BookXRay) model.ReadingLens {
	if model.ValidReadingLens(strings.ToLower(strings.TrimSpace(cls.PrimaryLens))) {
		return strings.ToLower(strings.TrimSpace(cls.PrimaryLens))
	}
	if xray != nil {
		if lens := normalizeSuggestedLens(xray.SuggestedPrimaryLens); lens != "" {
			return lens
		}
	}
	return ""
}

func secondaryLenses(cls model.BookClassification, xray *model.BookXRay, primary model.ReadingLens) []string {
	var out []string
	seen := map[string]bool{primary: true}
	add := func(lens string) {
		lens = strings.ToLower(strings.TrimSpace(lens))
		if lens == "" || !model.ValidReadingLens(lens) || seen[lens] {
			return
		}
		seen[lens] = true
		out = append(out, lens)
	}
	for _, lens := range cls.SecondaryLenses {
		add(lens)
	}
	if xray != nil {
		for _, lens := range xray.SuggestedSecondaryLenses {
			add(lens)
		}
	}
	return out
}

// xrayOutlineSnippet returns the single actual X-Ray outline entry that
// applies to this section (never the whole X-Ray), for prompt context and
// input fingerprinting.
func xrayOutlineSnippet(xray *model.BookXRay, sec model.Section) string {
	if xray == nil || len(xray.Outline) == 0 {
		return ""
	}
	title := strings.ToLower(strings.TrimSpace(sec.Title))
	joined := strings.ToLower(strings.TrimSpace(strings.Join(sec.HeadingPath, " / ")))
	lastHeading := ""
	if len(sec.HeadingPath) > 0 {
		lastHeading = strings.ToLower(strings.TrimSpace(sec.HeadingPath[len(sec.HeadingPath)-1]))
	}
	for _, item := range xray.Outline {
		low := strings.ToLower(strings.TrimSpace(item))
		if low == "" {
			continue
		}
		if title != "" && (strings.Contains(low, title) || strings.Contains(title, low)) {
			return item
		}
		if lastHeading != "" && (strings.Contains(low, lastHeading) || strings.Contains(lastHeading, low)) {
			return item
		}
		if joined != "" && strings.Contains(low, joined) {
			return item
		}
	}
	return ""
}
