package parser

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
)

type ExtractedDocument struct {
	ProtocolVersion int                  `json:"protocol_version"`
	ParserName      string               `json:"parser_name"`
	ParserVersion   string               `json:"parser_version"`
	Metadata        ExtractedMetadata    `json:"metadata"`
	Diagnostics     ExtractedDiagnostics `json:"diagnostics"`
	Warnings        []string             `json:"warnings"`
	Blocks          []ExtractedBlock     `json:"blocks"`
	Footnotes       []ExtractedFootnote  `json:"footnotes"`
}

type ExtractedMetadata struct {
	Title        string              `json:"title"`
	Author       string              `json:"author"`
	Contributors []model.Contributor `json:"contributors,omitempty"`
	Language     string              `json:"language"`
	Genre        string              `json:"genre"`
}

type ExtractedDiagnostics struct {
	PageCount    int   `json:"page_count"`
	LowTextPages []int `json:"low_text_pages"`
}

type ExtractedSectionHint struct {
	Start       bool     `json:"start"`
	HeadingPath []string `json:"heading_path"`
}

type ExtractedBlock struct {
	Kind         model.BlockKind       `json:"kind"`
	RawText      string                `json:"raw_text"`
	HeadingLevel int                   `json:"heading_level"`
	SectionHint  *ExtractedSectionHint `json:"section_hint"`
	PageLabel    string                `json:"page_label"`
	Locations    []model.BlockLocation `json:"locations"`
	FootnoteRefs []string              `json:"footnote_refs"`
}

type ExtractedFootnote struct {
	Key       string                `json:"key"`
	Label     string                `json:"label"`
	RawText   string                `json:"raw_text"`
	PageLabel string                `json:"page_label"`
	Locations []model.BlockLocation `json:"locations"`
}

func validText(raw string, locations []model.BlockLocation, pages int) bool {
	if strings.TrimSpace(raw) == "" || !utf8.ValidString(raw) {
		return false
	}
	for _, l := range locations {
		if l.PageIndex < 1 || l.PageIndex > maxDiagnosticPages || (pages > 0 && l.PageIndex > pages) {
			return false
		}
		if r := l.TextRange; r != nil && (r[0] < 0 || r[0] >= r[1] || r[1] > len(raw) || !utf8.RuneStart(raw[r[0]]) || (r[1] < len(raw) && !utf8.RuneStart(raw[r[1]]))) {
			return false
		}
		if box := l.BBox; box != nil {
			for _, v := range box {
				if v < 0 || v > 1 {
					return false
				}
			}
		}
	}
	return true
}

func AssembleCanonicalDocument(ext *ExtractedDocument, o ParseOptions) (*model.CanonicalDocument, error) {
	if ext == nil || ext.ProtocolVersion != 1 || len(ext.Blocks) == 0 {
		return nil, fmt.Errorf("expected protocol_version 1 and nonempty blocks")
	}
	name := o.ParserHint
	if name == "" || name == "auto" {
		name = ext.ParserName
	}
	if ext.ParserName != "" && name != ext.ParserName {
		return nil, fmt.Errorf("parser_name %q does not match %q", ext.ParserName, name)
	}
	if err := library.ValidateParserID(name); err != nil {
		return nil, err
	}
	if o.BookID == "" && len(o.SHA256) >= 12 {
		o.BookID = "b_" + o.SHA256[:12]
	}
	if o.BookID == "" {
		return nil, fmt.Errorf("missing host book ID")
	}
	if o.RevisionID == "" {
		o.RevisionID = library.NewRevisionID(name)
	}
	pages := ext.Diagnostics.PageCount
	if pages < 0 || pages > maxDiagnosticPages {
		return nil, fmt.Errorf("invalid page count")
	}
	for _, p := range ext.Diagnostics.LowTextPages {
		if p < 1 || p > maxDiagnosticPages || (pages > 0 && p > pages) {
			return nil, fmt.Errorf("invalid low text page %d", p)
		}
	}
	if o.TitleOverride == "" {
		o.TitleOverride = ext.Metadata.Title
	}
	if o.AuthorOverride == "" {
		o.AuthorOverride = ext.Metadata.Author
	}
	if o.GenreOverride == "" {
		o.GenreOverride = ext.Metadata.Genre
	}
	d := document(o, name)
	d.Book.Language = ext.Metadata.Language
	if len(ext.Metadata.Contributors) > 0 {
		d.Book.Contributors = slices.Clone(ext.Metadata.Contributors)
	}
	d.Revision.ParserVer = ext.ParserVersion
	d.Warnings = slices.Clone(ext.Warnings)
	notes := map[string]model.FootnoteRef{}
	for _, n := range ext.Footnotes {
		if strings.TrimSpace(n.Key) == "" || notes[n.Key].FootnoteID != "" || !validText(n.RawText, n.Locations, pages) {
			return nil, fmt.Errorf("invalid or duplicate footnote %q", n.Key)
		}
		b := addBlock(d, model.BlockFootnote, n.RawText, 0, n.PageLabel)
		b.Locations = n.Locations
		notes[n.Key] = model.FootnoteRef{Label: n.Label, FootnoteID: b.BlockID}
	}
	var boundary string
	var path []string
	for i, x := range ext.Blocks {
		switch x.Kind {
		case model.BlockHeading, model.BlockParagraph, model.BlockQuote, model.BlockTable, model.BlockEntry:
		default:
			return nil, fmt.Errorf("invalid block kind %q", x.Kind)
		}
		if !validText(x.RawText, x.Locations, pages) || x.HeadingLevel < 0 {
			return nil, fmt.Errorf("invalid text or location in block %d", i+1)
		}
		if x.Kind == model.BlockHeading {
			boundary = ""
			path = nil
			x.HeadingLevel = max(1, x.HeadingLevel)
		}
		if h := x.SectionHint; h != nil && (h.Start || len(h.HeadingPath) > 0 && !slices.Equal(h.HeadingPath, path)) {
			boundary = fmt.Sprintf("hint%d", i)
			path = h.HeadingPath
			if len(path) > 0 {
				d.Sections = append(d.Sections, model.Section{SectionID: boundary, Title: path[len(path)-1], HeadingPath: path})
			}
		}
		b := addBlock(d, x.Kind, x.RawText, x.HeadingLevel, x.PageLabel)
		b.Locations = x.Locations
		b.SectionID = boundary
		for _, key := range x.FootnoteRefs {
			ref, ok := notes[key]
			if !ok {
				return nil, fmt.Errorf("unknown footnote %q in block %d", key, i+1)
			}
			b.FootnoteRefs = append(b.FootnoteRefs, ref)
		}
	}
	// finish sectionizes and records the first referring block on each note.
	finish(d, o)
	for i, n := range d.Footnotes {
		if n.RefByBlockID == "" {
			w := fmt.Sprintf("unmatched footnote %s retained independently", ext.Footnotes[i].Key)
			if !slices.Contains(d.Warnings, w) {
				d.Warnings = append(d.Warnings, w)
			}
		}
	}
	if err := validateDocument(d, o); err != nil {
		return nil, err
	}
	d.Quality, d.QualityFlags = EvaluateDocumentQuality(d, &ext.Diagnostics)
	return d, nil
}

func validateDocument(d *model.CanonicalDocument, o ParseOptions) error {
	book, rev := d.Book.BookID, d.Revision.RevisionID
	if d.SchemaVersion == "" || book == "" || rev == "" || len(d.Blocks) == 0 || o.BookID != "" && book != o.BookID || o.RevisionID != "" && rev != o.RevisionID || d.Revision.BookID != book {
		return fmt.Errorf("invalid document identity or empty document")
	}
	sections := map[string]bool{}
	members := map[string]string{}
	for _, s := range d.Sections {
		if s.SectionID == "" || sections[s.SectionID] || len(s.BlockIDs) == 0 || s.BookID != book || s.RevisionID != rev {
			return fmt.Errorf("invalid section %q", s.SectionID)
		}
		sections[s.SectionID] = true
		for _, id := range s.BlockIDs {
			if members[id] != "" {
				return fmt.Errorf("duplicate block %q", id)
			}
			members[id] = s.SectionID
		}
	}
	notes := map[string]*model.Block{}
	linked := map[string]bool{}
	for i := range d.Footnotes {
		n := &d.Footnotes[i]
		if n.BlockID == "" || notes[n.BlockID] != nil || members[n.BlockID] != "" || n.Kind != model.BlockFootnote || n.RefByBlockID != "" && members[n.RefByBlockID] == "" {
			return fmt.Errorf("invalid footnote %q", n.BlockID)
		}
		notes[n.BlockID] = n
	}
	for i := range d.Blocks {
		b := &d.Blocks[i]
		if b.BlockID == "" || b.SectionID == "" || members[b.BlockID] != b.SectionID || b.RawText == "" || b.Kind == "" || b.BookID != book || b.RevisionID != rev {
			return fmt.Errorf("invalid block %q", b.BlockID)
		}
		delete(members, b.BlockID)
		for _, ref := range b.FootnoteRefs {
			if n := notes[ref.FootnoteID]; n == nil || n.RefByBlockID == "" {
				return fmt.Errorf("unknown note %q", ref.FootnoteID)
			} else if n.RefByBlockID == b.BlockID && n.SectionID == b.SectionID {
				linked[n.BlockID] = true
			}
		}
	}
	for _, n := range notes {
		if n.RefByBlockID != "" && !linked[n.BlockID] {
			return fmt.Errorf("inconsistent reverse reference for %q", n.BlockID)
		}
	}
	if len(members) != 0 {
		return fmt.Errorf("missing blocks")
	}
	return nil
}
