package parser

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
)

func NewDefaultRegistry() *Registry {
	r := NewRegistry()
	r.Register(MarkdownParser{})
	r.Register(TXTParser{})
	r.Register(EPUBParser{})
	r.Register(PDFiumParser{})
	return r
}

func document(o ParseOptions, name string) *model.CanonicalDocument {
	file := o.OriginalName
	if file == "" {
		file = filepath.Base(o.SourcePath)
	}
	title := o.TitleOverride
	if title == "" {
		title = strings.TrimSuffix(file, filepath.Ext(file))
	}
	return &model.CanonicalDocument{
		SchemaVersion: "1",
		Book: model.Book{
			BookID: o.BookID, ActiveRevID: o.RevisionID, SourcePath: o.SourcePath, SHA256: o.SHA256,
			Format: strings.ToLower(strings.TrimPrefix(filepath.Ext(o.SourcePath), ".")),
			Title:  title, Author: o.AuthorOverride, Genre: o.GenreOverride,
		},
		Revision: model.Revision{BookID: o.BookID, RevisionID: o.RevisionID, ParserName: name},
	}
}

func idScope(bookID, revID string) string {
	switch {
	case revID != "":
		return revID + "_"
	case bookID != "":
		return bookID + "_"
	default:
		return ""
	}
}

func addBlock(d *model.CanonicalDocument, kind model.BlockKind, raw string, level int, page string) *model.Block {
	list := &d.Blocks
	prefix := "blk"
	if kind == model.BlockFootnote {
		list = &d.Footnotes
		prefix = "fn"
	}
	seq := len(*list) + 1
	scope := idScope(d.Book.BookID, d.Revision.RevisionID)
	b := model.Block{BlockID: fmt.Sprintf("%s%s%06d", scope, prefix, seq), BookID: d.Book.BookID, RevisionID: d.Revision.RevisionID, Kind: kind, RawText: raw, HeadingLevel: level, PageLabel: page, Seq: seq}
	b.NormText, b.NormToRaw = anchor.Normalize(raw)
	*list = append(*list, b)
	return &(*list)[seq-1]
}

func finish(d *model.CanonicalDocument, o ParseOptions) *model.CanonicalDocument {
	Sectionize(d, o.SectionMinRunes, o.SectionMaxRunes)
	notes := map[string]*model.Block{}
	for i := range d.Footnotes {
		n := &d.Footnotes[i]
		notes[n.BlockID] = n
	}
	for _, b := range d.Blocks {
		for _, ref := range b.FootnoteRefs {
			if n := notes[ref.FootnoteID]; n != nil && n.RefByBlockID == "" {
				n.RefByBlockID = b.BlockID
				n.SectionID = b.SectionID
			}
		}
	}
	return d
}

// Sectionize keeps heading boundaries and balances the remaining paragraphs
// across the minimum number of sections. An indivisible block may exceed maxRunes.
func Sectionize(d *model.CanonicalDocument, minRunes, maxRunes int) {
	if maxRunes <= 0 {
		maxRunes = 6000
	}
	if minRunes <= 0 || minRunes > maxRunes {
		minRunes = maxRunes / 2
	}
	old := map[string]model.Section{}
	for _, s := range d.Sections {
		old[s.SectionID] = s
	}
	d.Sections = nil
	d.Revision.CharCount = 0
	var path []string
	var levels []int
	for start := 0; start < len(d.Blocks); {
		first := d.Blocks[start]
		if first.Kind == model.BlockHeading {
			for len(levels) > 0 && levels[len(levels)-1] >= first.HeadingLevel {
				levels = levels[:len(levels)-1]
				path = path[:len(path)-1]
			}
			levels = append(levels, first.HeadingLevel)
			path = append(path, first.RawText)
		}
		title := d.Book.Title
		heading := path
		if len(path) > 0 {
			title = path[len(path)-1]
		}
		if s, ok := old[first.SectionID]; ok {
			title = s.Title
			heading = s.HeadingPath
		}
		end, total := start, 0
		for end < len(d.Blocks) {
			b := d.Blocks[end]
			if end > start && (b.Kind == model.BlockHeading || b.SectionID != first.SectionID) {
				break
			}
			total += utf8.RuneCountInString(b.RawText)
			end++
		}
		d.Revision.CharCount += total
		for start < end {
			seq := len(d.Sections) + 1
			scope := idScope(d.Book.BookID, d.Revision.RevisionID)
			s := model.Section{SectionID: fmt.Sprintf("%ss%04d", scope, seq), Seq: seq, BookID: d.Book.BookID, RevisionID: d.Revision.RevisionID, Title: title, HeadingPath: append([]string(nil), heading...)}
			parts := max(1, (total+maxRunes-1)/maxRunes)
			target := max(minRunes, total/parts)
			for start < end {
				b := &d.Blocks[start]
				size := utf8.RuneCountInString(b.RawText)
				balanced := parts > 1 && s.RuneCount >= minRunes && (s.RuneCount >= target || total-s.RuneCount-size < minRunes)
				if len(s.BlockIDs) > 0 && (s.RuneCount+size > maxRunes || balanced) {
					break
				}
				s.RuneCount += size
				s.BlockIDs = append(s.BlockIDs, b.BlockID)
				b.SectionID = s.SectionID
				if s.PageStart == "" {
					s.PageStart = b.PageLabel
				}
				if b.PageLabel != "" {
					s.PageEnd = b.PageLabel
				}
				start++
			}
			total -= s.RuneCount
			d.Sections = append(d.Sections, s)
		}
	}
}
