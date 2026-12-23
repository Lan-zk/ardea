package parser

import (
	"fmt"
	"path/filepath"
	"regexp"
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
	buildCoverageAndNav(d)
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
			if s.Zone == "" {
				s.Zone, s.Contributor, s.ContributorRole = ClassifySectionZone(s.HeadingPath, s.Title, d.Book.Contributors)
			}
			d.Sections = append(d.Sections, s)
		}
	}
}

func isExplicitBodyChapterHeading(raw string) bool {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return false
	}
	return reExplicitBodyChapter.MatchString(norm)
}

// ClassifySectionZone classifies a section into a structural zone and optional paratext contributor
// using the normalized standalone heading title (avoiding false positives from body-chapter substrings).
func ClassifySectionZone(headingPath []string, title string, contributors []model.Contributor) (zone, contributor, role string) {
	cand := strings.TrimSpace(title)
	if cand == "" && len(headingPath) > 0 {
		cand = strings.TrimSpace(headingPath[len(headingPath)-1])
	}
	if isExplicitBodyChapterHeading(cand) {
		return "body", "", ""
	}
	zone, contributor, role = classifySingleHeading(cand, contributors)
	if zone != "body" && zone != "unknown" {
		return zone, contributor, role
	}
	// Subheadings inside front_paratext / back_matter / bibliography / index inherit
	// the enclosing section's structural zone and contributor unless explicitly reclassified.
	for i := len(headingPath) - 2; i >= 0; i-- {
		ancZone, ancContrib, ancRole := classifySingleHeading(headingPath[i], contributors)
		switch ancZone {
		case "front_paratext", "back_matter", "bibliography", "index":
			return ancZone, ancContrib, ancRole
		}
	}
	return zone, contributor, role
}

func classifySingleHeading(raw string, contributors []model.Contributor) (zone, contributor, role string) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	if norm == "" {
		return "unknown", "", ""
	}
	if isExplicitBodyChapterHeading(norm) {
		return "body", "", ""
	}
	// Strip optional leading numbering like "1. ", "I. ", "第1节 " for exact heading checks.
	trimmed := strings.TrimSpace(reLeadingSectionNum.ReplaceAllString(norm, ""))
	if trimmed == "" {
		trimmed = norm
	}
	findUniqueRole := func(targetRole string) string {
		var matched string
		count := 0
		for _, c := range contributors {
			if strings.EqualFold(c.Role, targetRole) && strings.TrimSpace(c.Name) != "" {
				matched = strings.TrimSpace(c.Name)
				count++
			}
		}
		if count == 1 {
			return matched
		}
		return ""
	}
	matchesExact := func(terms ...string) bool {
		for _, t := range terms {
			if trimmed == t || norm == t {
				return true
			}
		}
		return false
	}
	if matchesExact("参考文献", "引用文献", "参考书目", "书目", "bibliography", "references", "works cited", "selected bibliography") {
		return "bibliography", "", ""
	}
	if matchesExact("索引", "人名索引", "主题索引", "名词索引", "index", "subject index", "name index", "author index", "general index") ||
		strings.HasPrefix(trimmed, "index of ") {
		return "index", "", ""
	}
	if matchesExact("译序", "译者序", "译者前言", "译注", "translator's preface", "translator’s preface", "translator's introduction", "translator’s introduction", "translator's note", "translator’s note", "translators' preface") {
		return "front_paratext", findUniqueRole("translator"), "translator"
	}
	if matchesExact("译后记") {
		return "back_matter", findUniqueRole("translator"), "translator"
	}
	if matchesExact("编者序", "编者导言", "编者按", "编者前言", "editor's preface", "editor’s preface", "editor's introduction", "editor’s introduction", "editors' preface") {
		return "front_paratext", findUniqueRole("editor"), "editor"
	}
	if matchesExact("自序") {
		return "front_paratext", "", "author"
	}
	if matchesExact("前言", "序言", "导言", "引言", "序", "代序", "封面", "扉页", "版权", "版权页", "目录", "致谢", "谢辞",
		"preface", "foreword", "introduction", "table of contents", "contents", "copyright", "copyright page", "acknowledgments", "acknowledgements") {
		if strings.Contains(trimmed, "序") || trimmed == "foreword" || trimmed == "preface" {
			return "front_paratext", findUniqueRole("preface_author"), "preface_author"
		}
		return "front_paratext", "", ""
	}
	if matchesExact("后记", "跋", "附录", "术语表", "词汇表", "glossary", "appendix", "afterword", "epilogue") ||
		strings.HasPrefix(trimmed, "附录") || strings.HasPrefix(trimmed, "appendix ") {
		return "back_matter", "", ""
	}
	return "body", "", ""
}

var (
	reExplicitBodyChapter = regexp.MustCompile(`^(?:第\s*[0-9一二三四五六七八九十百千]+\s*[章节篇卷部]|(?:chapter|part|book|volume)\s+[0-9ivxlcdm]+(?:\b|[:：.\-—\s]))`)
	reLeadingSectionNum   = regexp.MustCompile(`^(?:第\s*[0-9一二三四五六七八九十百千]+\s*[章节篇卷部分]\s*|(?:chapter|section|part|appendix)\s+[0-9ivxlcdm]+\s*[:：.\-—]*\s*|\d+(?:\.\d+)*\s*[:：.\-、]\s*)`)
)
