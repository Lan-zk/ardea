package export

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/storage"
)

type ExportResult struct {
	Format        string `json:"format"`
	OutDir        string `json:"out_dir"`
	FilesWritten  int    `json:"files_written"`
	PagesExported int    `json:"pages_exported"`
}

// ExportOptions narrows an export to a book subset. Nil BookIDs (with an empty
// Scope) exports the whole library; a non-nil empty BookIDs exports nothing.
type ExportOptions struct {
	BookIDs []string
	Scope   model.Scope
}

var definition = regexp.MustCompile(`(?m)^\[\^a_[\w-]+\]:[^\n]*(?:\n    [^\n]*)*(?:\n|$)`)
var citation = regexp.MustCompile(`\[\^(a_[\w-]+)\]|\{\{quote:(a_[\w-]+)\}\}`)
var subpageSuffix = regexp.MustCompile(`_d\d+$`)

func parseExportOptions(args []any) (ExportOptions, error) {
	var out ExportOptions
	for _, arg := range args {
		switch v := arg.(type) {
		case nil:
		case ExportOptions:
			if v.BookIDs != nil {
				out.BookIDs = append([]string{}, v.BookIDs...)
			}
			out.Scope = v.Scope
		case *ExportOptions:
			if v != nil {
				if v.BookIDs != nil {
					out.BookIDs = append([]string{}, v.BookIDs...)
				}
				out.Scope = v.Scope
			}
		case model.Scope:
			out.Scope = v
		case *model.Scope:
			if v != nil {
				out.Scope = *v
			}
		case []string:
			if v != nil {
				out.BookIDs = append([]string{}, v...)
			}
		default:
			return out, fmt.Errorf("unsupported export option %T", arg)
		}
	}
	return out, nil
}

func resolveExportFilter(ctx context.Context, meta storage.MetaStore, opts ExportOptions) (map[string]bool, bool, error) {
	scope := model.NormalizeScope(opts.Scope)
	if scope.IsEmpty() && opts.BookIDs == nil {
		return nil, false, nil
	}
	var allowed map[string]bool
	if !scope.IsEmpty() {
		if meta == nil {
			return nil, true, fmt.Errorf("missing metadata for scoped export")
		}
		ids, err := meta.ResolveBookIDsByScope(ctx, scope)
		if err != nil {
			return nil, true, err
		}
		allowed = make(map[string]bool, len(ids))
		for _, id := range ids {
			allowed[id] = true
		}
	}
	if opts.BookIDs != nil {
		if allowed == nil {
			allowed = make(map[string]bool, len(opts.BookIDs))
			for _, id := range opts.BookIDs {
				if id = strings.TrimSpace(id); id != "" {
					allowed[id] = true
				}
			}
		} else {
			keep := make(map[string]bool)
			for _, id := range opts.BookIDs {
				id = strings.TrimSpace(id)
				if allowed[id] {
					keep[id] = true
				}
			}
			allowed = keep
		}
	}
	if allowed == nil {
		allowed = map[string]bool{}
	}
	return allowed, true, nil
}

func pageMatchesFilter(ctx context.Context, meta storage.MetaStore, p model.WikiPage, allowed map[string]bool) (bool, error) {
	if p.RelPath == "index.md" {
		return true, nil
	}
	books := map[string]bool{}
	if p.Frontmatter.PageType == "source" || strings.HasPrefix(p.RelPath, "sources/") {
		slug := strings.TrimSpace(p.Frontmatter.Slug)
		if slug == "" {
			slug = strings.TrimSpace(p.Slug)
		}
		if slug != "" {
			books[subpageSuffix.ReplaceAllString(slug, "")] = true
		}
	}
	if meta != nil {
		for _, id := range p.AnchorIDs {
			a, err := meta.GetAnchor(ctx, id)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					continue
				}
				return false, err
			}
			if a != nil && strings.TrimSpace(a.BookID) != "" {
				books[strings.TrimSpace(a.BookID)] = true
			}
		}
	}
	if len(books) == 0 {
		return false, nil
	}
	for bookID := range books {
		if !allowed[bookID] {
			return false, nil
		}
	}
	return true, nil
}

type note struct{ id, source, quote string }

func prepare(ctx context.Context, meta storage.MetaStore, body string) (string, []note, error) {
	// Rebuild generated footnotes from the authoritative text, including multiline quotes.
	body = definition.ReplaceAllString(strings.ReplaceAll(body, "\r\n", "\n"), "")
	var notes []note
	seen := map[string]bool{}
	for _, m := range citation.FindAllStringSubmatch(body, -1) {
		id := m[1] + m[2]
		if seen[id] {
			continue
		}
		seen[id] = true
		if meta == nil {
			return "", nil, fmt.Errorf("missing metadata for %s", id)
		}
		a, err := meta.GetAnchor(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				notes = append(notes, note{id, "[原典引用缺失]", "索引中未找到该原典锚点记录（所属书籍可能已被移除，或索引尚未同步）"})
				body = strings.ReplaceAll(body, "{{quote:"+id+"}}", "[^"+id+"]")
				continue
			}
			return "", nil, fmt.Errorf("anchor %s: %w", id, err)
		}
		if a == nil {
			notes = append(notes, note{id, "[原典引用缺失]", "索引中未找到该原典锚点记录（所属书籍可能已被移除，或索引尚未同步）"})
			body = strings.ReplaceAll(body, "{{quote:"+id+"}}", "[^"+id+"]")
			continue
		}
		b, err := meta.GetBook(ctx, a.BookID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				notes = append(notes, note{id, "[原典书目缺失]", a.Exact})
				body = strings.ReplaceAll(body, "{{quote:"+id+"}}", "[^"+id+"]")
				continue
			}
			return "", nil, fmt.Errorf("book %s: %w", a.BookID, err)
		}
		if b == nil {
			notes = append(notes, note{id, "[原典书目缺失]", a.Exact})
			body = strings.ReplaceAll(body, "{{quote:"+id+"}}", "[^"+id+"]")
			continue
		}
		source := fmt.Sprintf("%s%s", b.Author, anchor.FormatBookTitle(b.Title))
		if a.Status == model.AnchorOrphaned {
			source = "[已失效引用] " + source
		} else if a.Status == model.AnchorNeedsReview {
			source = "[待复核引用] " + source
		}
		if len(a.SectionPath) > 0 {
			source += " " + strings.Join(a.SectionPath, " / ")
		}
		if a.PageLabel != "" {
			source += " " + a.PageLabel
		}
		quoteText := a.Exact
		if a.Status == model.AnchorNeedsReview {
			if a.MigrationNote != "" {
				quoteText += "（" + a.MigrationNote + "）"
			}
			if a.CandidateExact != "" && a.CandidateExact != a.Exact {
				quoteText += "；候选新译文：" + a.CandidateExact
			}
		}
		notes = append(notes, note{id, source, quoteText})
		body = strings.ReplaceAll(body, "{{quote:"+id+"}}", "[^"+id+"]")
	}
	return strings.TrimSpace(body), notes, nil
}

func exportPages(ctx context.Context, lib *library.Library, meta storage.MetaStore, outDir, format string, opts ExportOptions) (*ExportResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pages, err := pipeline.ListWikiPages(lib)
	if err != nil {
		return nil, err
	}
	allowed, filtered, err := resolveExportFilter(ctx, meta, opts)
	if err != nil {
		return nil, err
	}
	if filtered {
		kept := pages[:0]
		for _, p := range pages {
			ok, err := pageMatchesFilter(ctx, meta, p, allowed)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", p.RelPath, err)
			}
			if ok {
				kept = append(kept, p)
			}
		}
		pages = kept
	}
	hasIndex := false
	for i, p := range pages {
		if p.RelPath == "index.md" || p.RelPath == "log.md" {
			pages[i].Slug = strings.TrimSuffix(p.RelPath, ".md")
		}
		if p.RelPath == "index.md" {
			hasIndex = true
		}
	}
	if !hasIndex && format == "html" {
		pages = append(pages, model.WikiPage{Slug: "index", RelPath: "index.md"})
	}
	known := map[string]bool{}
	for _, p := range pages {
		if !filepath.IsLocal(p.Slug) || filepath.Base(p.Slug) != p.Slug || p.Slug == "." || known[p.Slug] {
			return nil, fmt.Errorf("invalid or duplicate wiki slug %q", p.Slug)
		}
		known[p.Slug] = true
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return nil, err
	}
	wikiInfo, err := os.Stat(lib.WikiDir())
	if err != nil {
		return nil, err
	}
	outInfo, err := os.Stat(outDir)
	if err != nil {
		return nil, err
	}
	if os.SameFile(wikiInfo, outInfo) {
		return nil, fmt.Errorf("export would overwrite source wiki %q", outDir)
	}
	root, err := os.OpenRoot(outDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	result := &ExportResult{Format: format, OutDir: outDir}
	for _, p := range pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		expanded := anchor.ExpandNumberedCitations(p.Body, p.Frontmatter.Anchors)
		body, notes, err := prepare(ctx, meta, expanded)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.RelPath, err)
		}
		name := filepath.Join(filepath.Dir(p.RelPath), p.Slug+".md")
		var content string
		if format == "html" {
			name = filepath.Join("pages", p.Slug+".html")
			if p.RelPath == "index.md" {
				name = "index.html"
			}
			content, err = renderHTML(p, pages, known, body, notes)
			if err != nil {
				return nil, err
			}
		} else {
			content = renderObsidian(p, body, notes)
		}
		if err := root.MkdirAll(filepath.Dir(name), 0755); err != nil {
			return nil, err
		}
		if err := root.WriteFile(name, []byte(content), 0644); err != nil {
			return nil, err
		}
		result.FilesWritten++
		if p.RelPath != "index.md" && p.RelPath != "log.md" {
			result.PagesExported++
		}
	}
	return result, nil
}

func ExportObsidian(ctx context.Context, lib *library.Library, meta storage.MetaStore, outDir string, args ...any) (*ExportResult, error) {
	opts, err := parseExportOptions(args)
	if err != nil {
		return nil, err
	}
	return exportPages(ctx, lib, meta, outDir, "obsidian", opts)
}

func renderObsidian(p model.WikiPage, body string, notes []note) string {
	var out strings.Builder
	if p.Frontmatter.Title != "" && !strings.HasPrefix(body, "# ") {
		fmt.Fprintf(&out, "# %s\n\n", p.Frontmatter.Title)
	}
	out.WriteString(body + "\n")
	if len(notes) > 0 {
		out.WriteString("\n## 引文与出处\n")
		for _, n := range notes {
			fmt.Fprintf(&out, "\n> [!quote] %s\n> %s\n", n.source, strings.ReplaceAll(n.quote, "\n", "\n> "))
		}
		out.WriteString("\n")
		for _, n := range notes {
			fmt.Fprintf(&out, "[^%s]: %s\n", n.id, n.source)
		}
	}
	return out.String()
}
