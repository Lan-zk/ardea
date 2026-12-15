package views

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
	"gopkg.in/yaml.v3"
)

type Wiki struct {
	Page                     *model.WikiPage
	Editing                  bool
	draft, ownership, source string
	chips, paragraphs        []string
	Preview                  *storage.AttributionWindow
}

func (w *Wiki) Select(p *model.WikiPage) {
	*w = Wiki{Page: p, ownership: "Generated", paragraphs: strings.Split(p.Body, "\n")}
	_, sections := wiki.SplitSections(p.Body)
	for _, sec := range sections {
		if p.Frontmatter.SectionHashes[sec.Heading] != wiki.HashText(sec.Body) {
			w.ownership = "Human-Owned"
			break
		}
	}
	if p.Frontmatter.Locked {
		w.ownership = "Human-Owned · Locked"
	}
	for _, id := range p.AnchorIDs {
		w.chips = append(w.chips, "[^"+id+"]")
	}
}

func badge(c v.C, text string, bg gfx.Color) {
	v.Text(c, text).Bold().PadX(9).PadY(5).Background(bg).Radius(7)
}

func (w *Wiki) Draw(c v.C, ctx context.Context, s *service.Service, pages []model.WikiPage, busy bool, open, start, jump func(string)) (saved bool, err error) {
	panel(c).Width(262).Children(func() {
		heading(c, "Wiki pages")
		for i := range pages {
			p := &pages[i]
			v.Column(c.Key(p.RelPath)).FillWidth().Gap(2).Children(func() {
				v.Text(c, p.Frontmatter.PageType).Muted()
				if choice(c, title(p), w.Page == p) {
					open(p.Slug)
				}
			})
		}
	})
	p := w.Page
	if p == nil {
		v.Text(c, "No Wiki pages yet.").Muted()
		return
	}
	v.Column(c.Key(p.RelPath)).Fill().Gap(12).Children(func() {
		v.Row(c).FillWidth().Gap(8).Items(v.Center).Children(func() {
			v.Text(c, title(p)).Bold().FontSize(20).Grow(1).Ellipsis()
			badge(c, p.Frontmatter.PageType, tint)
			badge(c, w.ownership, gfx.RGB24(0xf1f1f4))
			if w.Editing {
				if v.Button(c, "Cancel").Ghost().Clicked() {
					w.Editing = false
				}
				if v.Button(c, "Save").Clicked() {
					err = w.save(ctx, s)
					saved = err == nil
				}
			} else {
				if v.Button(c, "Edit").Outline().Disabled(busy).Clicked() {
					w.Editing = true
					w.draft = p.Body
				}
				if v.Button(c, "Rebuild Page").Disabled(busy || p.Frontmatter.Locked).Clicked() {
					start("Rebuild Page")
				}
			}
		})
		if w.Editing {
			v.Text(c, "Changing the introduction locks the page against automatic rebuilds.").Muted()
			v.TextArea(c, &w.draft, "Page body", "Markdown").Fill()
			return
		}
		body := v.Scroll(c).Fill().Gap(10)
		body.Children(func() {
			if w.Preview != nil {
				q := w.Preview
				v.Column(c).FillWidth().Gap(7).Pad(14).Background(tint).Radius(10).Children(func() {
					heading(c, "Original quote")
					v.Wrap(c, q.Anchor.Exact)
					v.Text(c, w.source).Muted()
					if v.Button(c, "Jump to Book Reader").Clicked() {
						jump(q.Anchor.AnchorID)
					}
				})
			}
			for i, ch := range w.chips {
				if v.Button(c.Key(ch), ch).Outline().Self(v.Start).Clicked() {
					w.Preview, err = s.Read(ctx, p.AnchorIDs[i], 0)
					if err == nil {
						w.source = w.Preview.Book.Title
						if label := w.Preview.Anchor.PageLabel; label != "" {
							w.source += "  ·  " + label
						}
						body.ScrollState().ScrollTo(0)
					}
				}
			}
			for _, line := range w.paragraphs {
				if line == "" {
					continue
				}
				b := v.Wrap(c, line).FillWidth()
				switch {
				case strings.Contains(line, "原文明示"):
					b.Background(tint).Pad(8)
				case strings.Contains(line, "跨书归纳"):
					b.Background(gfx.RGB24(0xeeeaff)).Pad(8)
				case strings.Contains(line, "库中空白"):
					b.Background(gfx.RGB24(0xfff1d9)).Pad(8)
				case strings.HasPrefix(line, "#"):
					b.Bold().FontSize(17)
				}
			}
		})
	})
	return
}

func (w *Wiki) save(ctx context.Context, s *service.Service) error {
	p := w.Page
	path := filepath.Join(s.Lib.WikiDir(), p.RelPath)
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if string(data) != p.RawMarkdown {
		return errors.New("page changed on disk; reopen before saving")
	}
	fm := p.Frontmatter
	fm.UpdatedAt = time.Now().UTC()
	// Keep machine hashes intact. The pipeline only protects H2 sections by hash.
	before, _ := wiki.SplitSections(p.Body)
	after, _ := wiki.SplitSections(w.draft)
	if before != after {
		fm.Locked = true
	}
	header, err := yaml.Marshal(fm)
	if err != nil {
		return err
	}
	raw := "---\n" + string(header) + "---\n\n" + w.draft
	next, err := wiki.ParsePage(p.RelPath, raw)
	if err != nil {
		return err
	}
	var links []model.Link
	for _, slug := range next.WikiLinks {
		links = append(links, model.Link{SourceSlug: p.Slug, TargetSlug: slug, Kind: "wikilink", Weight: 1})
	}
	var refs []model.Backlink
	for _, id := range next.AnchorIDs {
		a, err := s.Meta.GetAnchor(ctx, id)
		if err != nil {
			return err
		}
		refs = append(refs, model.Backlink{AnchorID: id, BlockID: a.BlockID, BookID: a.BookID, WikiSlug: p.Slug, WikiTitle: title(p)})
	}
	if err = replace(path, []byte(raw)); err != nil {
		return err
	}
	if err = s.Meta.ReplaceWikiLinks(ctx, p.Slug, links, refs); err != nil {
		return errors.Join(err, replace(path, data))
	}
	return nil
}
