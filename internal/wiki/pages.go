package wiki

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

func ReadPageFile(lib *library.Library, rel string) (*model.WikiPage, error) {
	data, err := os.ReadFile(filepath.Join(lib.WikiDir(), rel))
	if err != nil {
		return nil, err
	}
	return ParsePage(rel, string(data))
}

func ListWikiPages(lib *library.Library) ([]model.WikiPage, error) {
	var pages []model.WikiPage
	root := lib.WikiDir()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".md" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		p, err := ReadPageFile(lib, rel)
		if err != nil {
			return err
		}
		pages = append(pages, *p)
		return nil
	})
	return pages, err
}

func ReadWikiPage(lib *library.Library, slug string) (*model.WikiPage, error) {
	if slug != "" && filepath.IsLocal(slug+".md") && !strings.ContainsAny(slug, `/\`) {
		candidates := []string{slug + ".md"}
		for _, pt := range lib.PageTypes {
			if pt.Directory != "" {
				candidates = append(candidates, filepath.Join(pt.Directory, slug+".md"))
			}
		}
		for _, rel := range candidates {
			if p, err := ReadPageFile(lib, rel); err == nil && p.Slug == slug {
				return p, nil
			}
		}
	}
	pages, err := ListWikiPages(lib)
	if err != nil {
		return nil, err
	}
	for i := range pages {
		if pages[i].Slug == slug {
			return &pages[i], nil
		}
	}
	return nil, fmt.Errorf("wiki page %q: %w", slug, os.ErrNotExist)
}

func SyncWikiPage(ctx context.Context, meta storage.MetaStore, page *model.WikiPage) error {
	if meta == nil || page == nil {
		return nil
	}
	var links []model.Link
	for _, slug := range ExtractWikiLinks(page.Body) {
		links = append(links, model.Link{SourceSlug: page.Slug, TargetSlug: slug, Kind: "wikilink", Weight: 1})
	}
	backlinks, err := EvaluateFormalBacklinks(ctx, meta, page)
	if err != nil {
		return err
	}
	return meta.ReplaceWikiLinks(ctx, page.Slug, links, backlinks)
}

// EvaluateFormalBacklinks is shared by page sync, reindex and export. A
// navigable passage alone does not establish its new attribution.
func EvaluateFormalBacklinks(ctx context.Context, meta storage.MetaStore, page *model.WikiPage) ([]model.Backlink, error) {
	if page == nil || meta == nil {
		return nil, nil
	}
	body := CitationBody(page.Body, page.Frontmatter.Anchors)
	var backlinks []model.Backlink
	seen := make(map[[2]string]bool)
	anchors := make(map[string]*model.Anchor)
	for _, m := range reCitation.FindAllStringSubmatchIndex(body, -1) {
		role := "citation"
		group := 2
		if m[4] >= 0 {
			role = "quote"
			group = 4
		}
		id := body[m[group]:m[group+1]]
		a, ok := anchors[id]
		if !ok {
			var err error
			a, err = meta.GetAnchor(ctx, id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("citation %s: %w", id, err)
			}
			if err != nil {
				a = nil
			}
			anchors[id] = a
		}
		if a == nil || a.Status != model.AnchorActive || a.AttributionDrift {
			continue
		}
		// Backfill renders a quote as the passage in Chinese quotes followed
		// by a normal (often numbered) reference. Require an exact match.
		if role == "citation" && a.Exact != "" {
			prefix := body[:m[0]]
			quoted := "“" + strings.NewReplacer("“", "‘", "”", "’").Replace(a.Exact) + "”"
			if strings.HasSuffix(prefix, quoted) || (strings.HasPrefix(a.Exact, "“") && strings.HasSuffix(a.Exact, "”") && strings.HasSuffix(prefix, a.Exact)) {
				role = "quote"
			}
		}
		key := [2]string{id, role}
		if seen[key] {
			continue
		}
		seen[key] = true
		backlinks = append(backlinks, model.Backlink{AnchorID: id, BlockID: a.BlockID, BookID: a.BookID, WikiSlug: page.Slug, WikiTitle: page.Frontmatter.Title, Role: role})
	}
	return backlinks, nil
}
