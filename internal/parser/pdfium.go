package parser

import (
	"context"
	"fmt"
	"os"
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

func pdfBlocks(d *model.CanonicalDocument, pages [][]string, heads map[int][]outline) {
	top, bottom := map[string]int{}, map[string]int{}
	for _, lines := range pages {
		if len(lines) > 1 {
			top[lines[0]]++
			bottom[lines[len(lines)-1]]++
		}
	}
	chars := 0
	threshold := max(2, (len(pages)+1)/2)
	for i, lines := range pages {
		label := fmt.Sprintf("p. %d", i+1)
		for _, h := range heads[i] {
			addBlock(d, model.BlockHeading, h.title, h.level, label)
		}
		if len(lines) > 1 {
			last := lines[len(lines)-1]
			if top[lines[0]] >= threshold {
				lines = lines[1:]
			}
			if bottom[last] >= threshold || last == fmt.Sprint(i+1) {
				lines = lines[:len(lines)-1]
			}
		}
		for j, line := range lines {
			chars += utf8.RuneCountInString(line)
			if j == 0 && len(d.Blocks) > 0 {
				prev := &d.Blocks[len(d.Blocks)-1]
				r, _ := utf8.DecodeLastRuneInString(prev.RawText)
				if prev.Kind == model.BlockParagraph && !strings.ContainsRune(".!?。！？；：:…」”", r) {
					sep := " "
					if unicode.Is(unicode.Han, r) {
						sep = ""
					}
					if r == '-' {
						prev.RawText = strings.TrimSuffix(prev.RawText, "-")
						sep = ""
					}
					prev.RawText += sep + line
					prev.NormText, prev.NormToRaw = anchor.Normalize(prev.RawText)
					continue
				}
			}
			addBlock(d, model.BlockParagraph, line, 0, label)
		}
	}
	if chars < 40*max(1, len(pages)) {
		d.Warnings = append(d.Warnings, "Little text extracted; possibly scanned PDF. Try --parser docling.")
	}
}
