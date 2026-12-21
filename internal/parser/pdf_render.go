package parser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"os"
	"time"

	"github.com/klippa-app/go-pdfium/requests"
	"github.com/klippa-app/go-pdfium/webassembly"
)

var ErrPDFPageRange = errors.New("PDF page out of range")

// RenderPDFPagePNG renders a one-based physical page, independent of printed labels.
func RenderPDFPagePNG(ctx context.Context, pdfPath string, pageIndex, dpi int) ([]byte, int, int, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, 0, err
	}
	if pageIndex < 1 {
		return nil, 0, 0, fmt.Errorf("%w: %d", ErrPDFPageRange, pageIndex)
	}
	if dpi <= 0 {
		dpi = 150
	}
	data, err := os.ReadFile(pdfPath)
	if err != nil {
		return nil, 0, 0, err
	}
	pool, err := webassembly.Init(webassembly.Config{Context: ctx, MaxIdle: 1, MaxTotal: 1})
	if err != nil {
		return nil, 0, 0, err
	}
	defer pool.Close()
	inst, err := pool.GetInstance(30 * time.Second)
	if err != nil {
		return nil, 0, 0, err
	}
	defer inst.Close()
	doc, err := inst.OpenDocument(&requests.OpenDocument{File: &data})
	if err != nil {
		return nil, 0, 0, err
	}
	defer inst.FPDF_CloseDocument(&requests.FPDF_CloseDocument{Document: doc.Document})
	count, err := inst.FPDF_GetPageCount(&requests.FPDF_GetPageCount{Document: doc.Document})
	if err != nil {
		return nil, 0, 0, err
	}
	if pageIndex > count.PageCount {
		return nil, 0, 0, fmt.Errorf("%w: %d exceeds %d pages", ErrPDFPageRange, pageIndex, count.PageCount)
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, 0, err
	}
	// A DPI limit alone cannot bound memory for oversized PDF media boxes.
	dpi = min(dpi, 300)
	size, err := inst.FPDF_GetPageSizeByIndex(&requests.FPDF_GetPageSizeByIndex{Document: doc.Document, Index: pageIndex - 1})
	if err != nil {
		return nil, 0, 0, err
	}
	w, h := size.Width*float64(dpi)/72, size.Height*float64(dpi)/72
	if !(w >= 1 && h >= 1 && w*h <= 40000000) {
		return nil, 0, 0, fmt.Errorf("invalid or oversized PDF page at %d DPI", dpi)
	}
	render, err := inst.RenderPageInDPI(&requests.RenderPageInDPI{Page: requests.Page{ByIndex: &requests.PageByIndex{Document: doc.Document, Index: pageIndex - 1}}, DPI: dpi})
	if err != nil {
		return nil, 0, 0, err
	}
	defer render.Cleanup()
	img := render.Result.RenderedImage
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, 0, 0, err
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, 0, err
	}
	return buf.Bytes(), img.Bounds().Dx(), img.Bounds().Dy(), nil
}
