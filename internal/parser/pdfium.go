package parser

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/responses"
	"github.com/klippa-app/go-pdfium/webassembly"
)

type PDFiumParser struct{}

func (PDFiumParser) Name() string             { return "pdfium" }
func (PDFiumParser) Supports(ext string) bool { return strings.EqualFold(ext, ".pdf") }

type outline struct {
	title string
	level int
}

func (p PDFiumParser) Parse(ctx context.Context, o ParseOptions) (*model.CanonicalDocument, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(o.SourcePath)
	if err != nil {
		return nil, err
	}
	pool, err := webassembly.Init(webassembly.Config{Context: ctx, MaxIdle: 1, MaxTotal: 1})
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	instance, err := pool.GetInstance(30 * time.Second)
	if err != nil {
		return nil, err
	}
	defer instance.Close()
	pdf, err := instance.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		return nil, err
	}
	defer instance.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: pdf.Document})
	count, err := instance.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: pdf.Document})
	if err != nil {
		return nil, err
	}
	d := document(o, p.Name())
	heads := map[int][]outline{}
	var visit func([]responses.GetBookmarksBookmark, int)
	visit = func(items []responses.GetBookmarksBookmark, level int) {
		for _, item := range items {
			dest := item.DestInfo
			if dest == nil && item.ActionInfo != nil {
				dest = item.ActionInfo.DestInfo
			}
			if dest != nil {
				heads[dest.PageIndex] = append(heads[dest.PageIndex], outline{item.Title, level})
			}
			visit(item.Children, level+1)
		}
	}
	marks, err := instance.GetBookmarks(&requests.GetBookmarks{Document: pdf.Document})
	if err == nil {
		visit(marks.Bookmarks, 1)
	} else {
		d.Warnings = append(d.Warnings, err.Error())
	}
	pages := make([][]string, count.PageCount)
	for i := range pages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := instance.GetPageText(&requests.GetPageText{Page: requests.Page{ByIndex: &requests.PageByIndex{Document: pdf.Document, Index: i}}})
		if err != nil {
			return nil, fmt.Errorf("page %d: %w", i+1, err)
		}
		for _, line := range strings.Split(strings.ReplaceAll(page.Text, "\r\n", "\n"), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				pages[i] = append(pages[i], line)
			}
		}
		if o.ProgressFn != nil {
			o.ProgressFn(100*(i+1)/len(pages), fmt.Sprintf("p. %d", i+1))
		}
	}
	pdfBlocks(d, pages, heads)
	return finish(d, o), nil
}

var pdfDigits = regexp.MustCompile(`\p{Nd}+`)
var pdfSection = regexp.MustCompile(`^第[零〇一二三四五六七八九十百千万两0-9０-９ ]+节`)
var pdfItem = regexp.MustCompile(`^(?:[0-9]+\.|\([0-9]+\)|（[一二三四五六七八九十百0-9]+）|[-•]\s)`)

func pdfTerminal(text string) bool {
	r, n := utf8.DecodeLastRuneInString(text)
	if strings.ContainsRune("”’」』\"", r) {
		r, _ = utf8.DecodeLastRuneInString(text[:len(text)-n])
	}
	return strings.ContainsRune(".!?。！？；：…", r)
}

func pdfCJK(r rune) bool {
	return unicode.Is(unicode.Han, r) || strings.ContainsRune("，。、；：！？（）《》「」『』“”’‘—…·", r)
}

func appendPDFLine(para []rune, line string) []rune {
	if len(para) > 0 {
		last := para[len(para)-1]
		first, _ := utf8.DecodeRuneInString(line)
		if last == '-' {
			para = para[:len(para)-1]
		} else if !pdfCJK(last) && !pdfCJK(first) {
			para = append(para, ' ')
		}
	}
	return append(para, []rune(line)...)
}

func pdfBlocks(d *model.CanonicalDocument, pages [][]string, heads map[int][]outline) {
	type margins struct {
		top, bottom map[string]int
		count       int
	}
	sides := [2]margins{}
	for i := range sides {
		sides[i] = margins{top: map[string]int{}, bottom: map[string]int{}}
	}
	// Short documents may have only one example of each parity.
	side := func(i int) *margins {
		if len(pages) < 4 {
			return &sides[0]
		}
		return &sides[i%2]
	}
	key := func(s string) string { return pdfDigits.ReplaceAllString(s, "#") }
	for i, lines := range pages {
		m := side(i)
		m.count++
		if len(lines) > 1 {
			m.top[key(lines[0])]++
			m.bottom[key(lines[len(lines)-1])]++
		}
	}
	add := func(kind model.BlockKind, text string, level int, label string, page int) {
		b := addBlock(d, kind, text, level, label)
		b.Locations = []model.BlockLocation{{PageIndex: page, TextRange: &[2]int{0, len(text)}}}
	}
	for i, lines := range pages {
		label := fmt.Sprintf("p. %d", i+1)
		for _, h := range heads[i] {
			add(model.BlockHeading, h.title, h.level, label, i+1)
		}
		if len(lines) > 1 {
			m := side(i)
			threshold := max(2, (m.count+1)/2)
			last := lines[len(lines)-1]
			if m.top[key(lines[0])] >= threshold {
				lines = lines[1:]
			}
			if m.bottom[key(last)] >= threshold || last == fmt.Sprint(i+1) {
				lines = lines[:len(lines)-1]
			}
		}
		if len(lines) == 0 {
			continue
		}
		lengths := make([]int, len(lines))
		for j, line := range lines {
			lengths[j] = utf8.RuneCountInString(line)
		}
		slices.Sort(lengths)
		median := float64(lengths[(len(lines)-1)/2]+lengths[len(lines)/2]) / 2

		var para []rune
		continued := false
		flush := func() {
			if len(para) == 0 {
				return
			}
			if continued {
				prev := &d.Blocks[len(d.Blocks)-1]
				start := len(prev.RawText)
				if strings.HasSuffix(prev.RawText, "-") {
					start--
					prev.Locations[len(prev.Locations)-1].TextRange[1] = start
				}
				prev.RawText = string(para)
				prev.Locations = append(prev.Locations, model.BlockLocation{PageIndex: i + 1, TextRange: &[2]int{start, len(prev.RawText)}})
				prev.NormText, prev.NormToRaw = anchor.Normalize(prev.RawText)
				prev.PageLabel = mergePageLabelRange(prev.PageLabel, label)
				continued = false
			} else {
				add(model.BlockParagraph, string(para), 0, label, i+1)
			}
			para = para[:0]
		}
		for j, line := range lines {
			level := 0
			if !isPDFTOCLine(line) {
				if chapter.MatchString(line) {
					level = 1
				} else if pdfSection.MatchString(line) {
					level = 2
				}
			}
			if level > 0 {
				flush()
				if j != 0 || len(heads[i]) == 0 || heads[i][len(heads[i])-1].title != line {
					add(model.BlockHeading, line, level, label, i+1)
				}
				continue
			}
			if pdfItem.MatchString(line) {
				flush()
			} else if j == 0 && len(d.Blocks) > 0 {
				prev := &d.Blocks[len(d.Blocks)-1]
				if prev.Kind == model.BlockParagraph && !pdfTerminal(prev.RawText) && !strings.HasSuffix(prev.RawText, ":") {
					para = []rune(prev.RawText)
					continued = true
				}
			}
			para = appendPDFLine(para, line)
			if pdfTerminal(line) && (len(para) >= 800 || float64(utf8.RuneCountInString(line)) < 0.78*median) {
				flush()
			}
		}
		flush()
	}
	d.Quality, d.QualityFlags = EvaluateDocumentQuality(d, &ExtractedDiagnostics{PageCount: len(pages)})
	if slices.Contains(d.QualityFlags, "low_text") {
		d.Warnings = append(d.Warnings, "Little text extracted; possibly scanned PDF.")
		d.Quality.Warnings = slices.Clone(d.Warnings)
	}
}

var pdfTOCLeader = regexp.MustCompile(`(?:\.{3,}|…{2,}|·{3,})\s*\d*$`)

func isPDFTOCLine(line string) bool {
	return pdfTOCLeader.MatchString(strings.TrimSpace(line))
}

func mergePageLabelRange(prev, next string) string {
	prev = strings.TrimSpace(prev)
	next = strings.TrimSpace(next)
	if prev == "" {
		return next
	}
	if next == "" || prev == next {
		return prev
	}
	pStart := strings.TrimPrefix(prev, "p. ")
	if idx := strings.Index(pStart, "-"); idx >= 0 {
		pStart = pStart[:idx]
	}
	pEnd := strings.TrimPrefix(next, "p. ")
	if pStart == "" || pEnd == "" || pStart == pEnd {
		return prev
	}
	return "p. " + pStart + "-" + pEnd
}
