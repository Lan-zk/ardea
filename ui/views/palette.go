package views

import (
	"context"
	"errors"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
	v "github.com/vivaui/viva/ui"
)

type Palette struct {
	Dialog               v.DialogSpec
	Open                 bool
	Query, last, message string
	Results              []storage.SearchHit
	matches              []int
}

func (p *Palette) Refresh() { p.last = ""; p.matches = nil; p.Results = nil }

func (p *Palette) Draw(c v.C, ctx context.Context, s *service.Service, pages []model.WikiPage, open, jump func(string)) {
	d := v.Dialog(c, p.Dialog)
	d.Body(func() {
		v.Column(c).FillWidth().Gap(8).Children(func() {
			v.TextField(c, &p.Query, "Search", "Wiki titles and book text").FillWidth().AutoFocus()
			q := strings.TrimSpace(p.Query)
			if p.last != q {
				p.search(ctx, s, pages, q)
			}
			v.Scroll(c).FillWidth().Height(310).Gap(6).Children(func() {
				if p.message != "" {
					v.Wrap(c, p.message)
				}
				for _, i := range p.matches {
					if i < len(pages) && v.Button(c.Key(pages[i].RelPath), title(&pages[i])).FillWidth().Outline().Clicked() {
						p.Open = false
						open(pages[i].Slug)
					}
				}
				for _, h := range p.Results {
					if v.Button(c.Key(h.DocID), h.Snippet).FillWidth().Ghost().Clicked() {
						ref, err := p.passage(ctx, s, h)
						if err != nil {
							p.message = err.Error()
							return
						}
						p.Open = false
						jump(ref)
					}
				}
			})
		})
	})
	if d.Dismissed() {
		p.Open = false
	}
}

func (p *Palette) search(ctx context.Context, s *service.Service, pages []model.WikiPage, q string) {
	p.Refresh()
	p.last = q
	p.message = ""
	if q == "" {
		return
	}
	lower := strings.ToLower(q)
	for i := range pages {
		if strings.Contains(strings.ToLower(title(&pages[i])), lower) {
			p.matches = append(p.matches, i)
		}
	}
	hits, err := s.Search(ctx, storage.SearchQuery{Query: q, Mode: storage.SearchLexical, Limit: 20})
	if err != nil {
		p.message = err.Error()
		return
	}
	p.Results = hits
	if len(hits)+len(p.matches) == 0 {
		p.message = "No matches"
	}
}

// Section-level hits have no block ID. Resolve just the selected result.
func (p *Palette) passage(ctx context.Context, s *service.Service, h storage.SearchHit) (string, error) {
	if h.AnchorID != "" {
		return h.AnchorID, nil
	}
	if h.BlockID != "" {
		return h.BlockID, nil
	}
	blocks, err := s.Meta.ListSectionBlocks(ctx, h.SectionID)
	if err != nil {
		return "", err
	}
	if len(blocks) == 0 {
		return "", errors.New("no readable passage in section")
	}
	lower := strings.ToLower(p.last)
	for _, block := range blocks {
		if strings.Contains(strings.ToLower(block.RawText), lower) {
			return block.BlockID, nil
		}
	}
	return blocks[0].BlockID, nil
}
