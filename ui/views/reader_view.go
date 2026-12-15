package views

import (
	"context"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
	v "github.com/vivaui/viva/ui"
)

type Reader struct {
	Window   *storage.AttributionWindow
	sections []model.Section
	blocks   []model.Block
	book     string
	stream   v.ListState
}

func (r *Reader) Read(ctx context.Context, s *service.Service, ref string) error {
	w, err := s.Read(ctx, ref, 0)
	if err != nil {
		return err
	}
	sections, err := s.Meta.ListSections(ctx, w.Book.BookID, w.Target.RevisionID)
	if err != nil {
		return err
	}
	blocks, err := s.Meta.ListSectionBlocks(ctx, w.Section.SectionID)
	if err != nil {
		return err
	}
	*r = Reader{Window: w, sections: sections, blocks: blocks, book: w.Book.BookID}
	for i, b := range blocks {
		if b.BlockID == w.Target.BlockID {
			r.stream.ScrollTo(i, v.ListCenter)
			break
		}
	}
	return nil
}

func (r *Reader) Draw(c v.C, ctx context.Context, s *service.Service, books []model.Book, open func(string)) (err error) {
	panel(c).Width(224).Children(func() {
		heading(c, "Library")
		for _, b := range books {
			if choice(c.Key(b.BookID), b.Title, r.book == b.BookID) {
				var sections []model.Section
				sections, err = s.Meta.ListSections(ctx, b.BookID, b.ActiveRevID)
				if err == nil {
					*r = Reader{book: b.BookID, sections: sections}
				}
			}
		}
		heading(c, "Sections")
		for _, sec := range r.sections {
			label := sec.Title
			if label == "" {
				label = sec.SectionID
			}
			if choice(c.Key(sec.SectionID), label, r.Window != nil && sec.SectionID == r.Window.Section.SectionID) {
				var blocks []model.Block
				blocks, err = s.Meta.ListSectionBlocks(ctx, sec.SectionID)
				if err == nil && len(blocks) > 0 {
					err = r.Read(ctx, s, blocks[0].BlockID)
				}
			}
		}
	})
	w := r.Window
	if w == nil {
		v.Text(c, "Choose a book and section to read.").Muted()
		return
	}
	v.Column(c).Fill().Gap(12).Children(func() {
		heading(c, w.Section.Title)
		if w.Anchor != nil {
			v.Wrap(c, w.Anchor.Exact).Bold().Color(ink)
		}
		v.List(c.Key(w.Section.SectionID), &r.stream, len(r.blocks), func(row v.ListRow) {
			b := r.blocks[row.Index]
			selected := b.BlockID == w.Target.BlockID
			if selected {
				row.Element.Background(tint).Radius(9)
			}
			row.Element.Pad(12).Children(func() {
				text := v.Wrap(row.C, b.RawText).FillWidth()
				if selected {
					text.Bold().Color(ink)
				}
			})
		}).Label("Book passages").Fill()
		if i := r.stream.Selected(); r.stream.Changed() && i >= 0 {
			next, readErr := s.Read(ctx, r.blocks[i].BlockID, 0)
			if readErr != nil {
				err = readErr
			} else {
				r.Window = next
			}
		}
	})
	panel(c).Width(246).Children(func() {
		heading(c, "Footnotes")
		if len(w.Footnotes) == 0 {
			v.Text(c, "No footnotes").Muted()
		}
		for _, note := range w.Footnotes {
			v.Wrap(c, note.RawText)
		}
		heading(c, "Referenced By (Backlinks)")
		if len(w.Backlinks) == 0 {
			v.Text(c, "No citations").Muted()
		}
		for i, b := range w.Backlinks {
			if v.Button(c.KeyInt(i), b.WikiTitle).Outline().FillWidth().Clicked() {
				open(b.WikiSlug)
			}
		}
	})
	return
}
