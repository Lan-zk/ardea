package views

import (
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

type serifTextLayout struct {
	text       string
	style      gfx.TextStyle
	lineHeight float32
	maxLines   int
	availW     float32
	lines      []string
	height     float32
	cache      gfx.EllipsisCache
}

func (l *serifTextLayout) wrap(cv *gfx.Canvas, width float32) {
	if cv == nil {
		if l.text == "" {
			l.lines = nil
			l.height = 0
		} else {
			l.lines = []string{l.text}
			l.height = l.lineHeight
		}
		return
	}
	if width <= 1 {
		width = 1
	}
	l.availW = width
	if l.text == "" {
		l.lines = nil
		l.height = 0
		return
	}
	l.lines = cv.WrapLinesStyle(l.lines[:0], l.text, l.style, width, l.maxLines, &l.cache)
	if len(l.lines) == 0 {
		l.lines = []string{l.text}
	}
	l.height = float32(len(l.lines)) * l.lineHeight
}

func (l *serifTextLayout) MeasureWidth(ctx *v.LayoutContext) float32 {
	if ctx == nil || ctx.Frame == nil || ctx.Frame.Canvas() == nil || l.text == "" {
		return 0
	}
	return ctx.Frame.Canvas().TextWidthStyle(l.text, l.style)
}

func (l *serifTextLayout) PlaceWidth(ctx *v.LayoutContext, b v.Rect) {
	var cv *gfx.Canvas
	if ctx != nil && ctx.Frame != nil {
		cv = ctx.Frame.Canvas()
	}
	l.wrap(cv, b.Width)
	if ctx != nil && ctx.Count() > 0 {
		ctx.SetX(0, b.X)
		ctx.SetWidth(0, b.Width)
	}
}

func (l *serifTextLayout) MeasureHeight(ctx *v.LayoutContext) float32 {
	if ctx != nil {
		if w := ctx.ContentWidth(); w > 0 && w != l.availW {
			var cv *gfx.Canvas
			if ctx.Frame != nil {
				cv = ctx.Frame.Canvas()
			}
			l.wrap(cv, w)
		}
	}
	if l.height <= 0 && l.text != "" {
		return l.lineHeight
	}
	return l.height
}

func (l *serifTextLayout) PlaceHeight(ctx *v.LayoutContext, b v.Rect) {
	if ctx != nil && ctx.Count() > 0 {
		ctx.SetY(0, b.Y)
		ctx.SetHeight(0, l.height)
	}
}

// SerifText renders wrapped editorial text using tok.ReadingFace (ET Book /
// Newsreader + Noto Serif SC fallback) via Viva's styled Canvas text APIs,
// because base.Box lacks a proportional FontFace modifier.
func SerifText(tok Tokens, text string, size, lineHeight, weight float32, color gfx.Color, maxLines int) v.Box {
	if lineHeight <= 0 {
		lineHeight = size * 1.35
	}
	style := gfx.TextStyle{
		Face:   tok.ReadingFace,
		Size:   size,
		Weight: weight,
		Color:  color,
	}
	lay := &serifTextLayout{
		text:       text,
		style:      style,
		lineHeight: lineHeight,
		maxLines:   maxLines,
	}
	return v.CustomLayout(lay).FillWidth().Children(func() {
		v.Slot().FillWidth().Draw(func(dc *v.DrawContext) {
			if dc == nil || dc.Rect.Width <= 0 || text == "" {
				return
			}
			if len(lay.lines) == 0 || (dc.Rect.Width != lay.availW && dc.Rect.Width > 1) {
				lay.wrap(dc.Canvas, dc.Rect.Width)
			}
			for i, line := range lay.lines {
				y := dc.Rect.Y + float32(i)*lineHeight
				dc.Canvas.Label(line, gfx.Rect{
					X:      dc.Rect.X,
					Y:      y,
					Width:  dc.Rect.Width,
					Height: lineHeight,
				}, style)
			}
		})
	})
}

// DrawSerifLines draws wrapped serif text directly onto a gfx.Canvas rectangle
// (optionally horizontally centered) and returns the total height drawn.
func DrawSerifLines(cv *gfx.Canvas, text string, r gfx.Rect, style gfx.TextStyle, lineHeight float32, maxLines int, centered bool) float32 {
	if cv == nil || text == "" || r.Width <= 1 || r.Height <= 0 {
		return 0
	}
	if lineHeight <= 0 {
		lineHeight = style.Size * 1.3
	}
	var cache gfx.EllipsisCache
	lines := cv.WrapLinesStyle(nil, text, style, r.Width, maxLines, &cache)
	if len(lines) == 0 {
		return 0
	}
	totalH := float32(len(lines)) * lineHeight
	startY := r.Y
	if centered && totalH < r.Height {
		startY = r.Y + (r.Height-totalH)*0.5
	}
	align := gfx.AlignLeft
	if centered {
		align = gfx.AlignCenter
	}
	for i, line := range lines {
		y := startY + float32(i)*lineHeight
		cv.LabelAligned(line, gfx.Rect{X: r.X, Y: y, Width: r.Width, Height: lineHeight}, style, align)
	}
	return totalH
}
