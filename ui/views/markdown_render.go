package views

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	vmd "github.com/vivaui/viva/markdown"
	v "github.com/vivaui/viva/ui"
)

const (
	citeScheme = "https://ardea.local/cite/"
	wikiScheme = "https://ardea.local/wiki/"
)

var (
	reWikiLink   = regexp.MustCompile(`\[\[([^\[\]|]+)(?:\|([^\[\]]+))?\]\]`)
	reCite       = regexp.MustCompile(`\[\^([A-Za-z0-9_\-:.]+)\]`)
	reCallout    = regexp.MustCompile(`^>\s*\[!([A-Za-z]+)\][+-]?\s*(.*)$`)
	reFenceStart = regexp.MustCompile("^\\s*(```|~~~)")
)

var calloutLabels = map[string]string{
	"gap":       "库中空白",
	"warning":   "注意",
	"note":      "笔记",
	"contrast":  "立场分歧",
	"consensus": "共识",
	"info":      "说明",
	"tip":       "提示",
	"quote":     "引文",
}

// PreprocessArdeaMarkdown converts Ardea/Obsidian flavored Markdown (frontmatter,
// callouts, [[wikilinks]], [^anchor] citations) into plain Markdown with
// ardea:// links the renderer can route. It returns the ordered unique anchors.
func PreprocessArdeaMarkdown(src string) (string, []string) {
	return PreprocessArdeaMarkdownWithMap(src, nil)
}

// PreprocessArdeaMarkdownWithMap behaves like PreprocessArdeaMarkdown, resolving
// short footnote keys (e.g. [^1]) through anchorMap when provided.
func PreprocessArdeaMarkdownWithMap(src string, anchorMap map[string]string) (string, []string) {
	src = strings.ReplaceAll(src, "\r\n", "\n")
	if strings.HasPrefix(src, "---\n") {
		if end := strings.Index(src[4:], "\n---"); end >= 0 {
			rest := src[4+end+4:]
			src = strings.TrimLeft(rest, "\n")
		}
	}
	var cites []string
	index := map[string]int{}
	lines := strings.Split(src, "\n")
	inFence := false
	inFootnoteDef := false
	for i, line := range lines {
		if reFenceStart.MatchString(line) {
			inFence = !inFence
			inFootnoteDef = false
			continue
		}
		if inFence {
			continue
		}
		// footnote definitions and their indented continuation lines are bookkeeping, not prose
		if strings.HasPrefix(line, "[^") && strings.Contains(line, "]:") {
			lines[i] = ""
			inFootnoteDef = true
			continue
		}
		if inFootnoteDef {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
				lines[i] = ""
				continue
			}
			inFootnoteDef = false
		}
		if m := reCallout.FindStringSubmatch(line); m != nil {
			kind := strings.ToLower(m[1])
			label, ok := calloutLabels[kind]
			if !ok {
				label = strings.ToUpper(m[1][:1]) + strings.ToLower(m[1][1:])
			}
			title := strings.TrimSpace(m[2])
			if title != "" {
				label += " · " + title
			}
			line = "> **" + label + "**"
		}
		parts := strings.Split(line, "`")
		for pi := 0; pi < len(parts); pi += 2 { // even parts are outside inline code
			p := parts[pi]
			p = reWikiLink.ReplaceAllStringFunc(p, func(s string) string {
				m := reWikiLink.FindStringSubmatch(s)
				slug := strings.TrimSpace(m[1])
				label := strings.TrimSpace(m[2])
				if label == "" {
					label = slug
				}
				return "[" + label + "](" + wikiScheme + url.PathEscape(slug) + ")"
			})
			p = reCite.ReplaceAllStringFunc(p, func(s string) string {
				key := reCite.FindStringSubmatch(s)[1]
				id := key
				if len(anchorMap) > 0 {
					if mapped := strings.TrimSpace(anchorMap[key]); mapped != "" {
						id = mapped
					}
				}
				n, ok := index[id]
				if !ok {
					cites = append(cites, id)
					n = len(cites)
					index[id] = n
				}
				return fmt.Sprintf("[[%d]](%s%s)", n, citeScheme, url.PathEscape(id))
			})
			parts[pi] = p
		}
		lines[i] = strings.Join(parts, "`")
	}
	return strings.Join(lines, "\n"), cites
}

// MarkdownBlockOpts configures one rendered Markdown block.
type MarkdownBlockOpts struct {
	Size         float32
	LineHeight   float32
	AnchorMap    map[string]string
	OnClickCite  func(anchorID string)
	OnClickWiki  func(slug string)
	OnSelectText func(selected string)
}

type mdLayoutKey struct {
	width, size, line, code float32
	face                    gfx.FontFace
	mono                    gfx.MonoFace
	fontGen                 uint32
}

// MarkdownBlockState owns the parse/layout caches and interaction state of one document.
type MarkdownBlockState struct {
	Cites []string

	source, parsedSrc string
	parsed            bool
	doc               vmd.Document
	view              components.MarkdownView
	style             components.MarkdownStyle
	look              components.MarkdownLook
	key               mdLayoutKey
	laidOut           bool
	selection         base.TextRange
	dragging          bool
	pressedLink       int
	handlers          v.Handlers
	init              bool
	opts              MarkdownBlockOpts
	layout            mdLayout
}

type mdLayout struct{ st *MarkdownBlockState }

func (l *mdLayout) MeasureWidth(*v.LayoutContext) float32 { return 0 }

func (l *mdLayout) PlaceWidth(ctx *v.LayoutContext, b v.Rect) {
	if c := v.Canvas(); c != nil {
		l.st.ensureLayout(c, b.Width)
	}
	if ctx.Count() > 0 {
		ctx.SetX(0, b.X)
		ctx.SetWidth(0, b.Width)
	}
}

func (l *mdLayout) MeasureHeight(*v.LayoutContext) float32 {
	return max(l.st.view.Height(), 20)
}

func (l *mdLayout) PlaceHeight(ctx *v.LayoutContext, b v.Rect) {
	if ctx.Count() > 0 {
		ctx.SetY(0, b.Y)
		ctx.SetHeight(0, b.Height)
	}
}

func (s *MarkdownBlockState) ensureLayout(canvas *gfx.Canvas, width float32) {
	if width <= 0 {
		return
	}
	if !s.parsed || s.source != s.parsedSrc {
		s.doc.Parse(s.source)
		s.parsedSrc = s.source
		s.parsed = true
		s.laidOut = false
		s.selection = base.TextRange{}
	}
	key := mdLayoutKey{
		width: width, size: s.style.Size, line: s.style.LineHeight, code: s.style.CodeSize,
		face: s.style.Face, mono: s.style.MonoFace, fontGen: canvas.FontGeneration(),
	}
	if !s.laidOut || key != s.key {
		s.view.Layout(canvas, s.style, &s.doc, width)
		s.key = key
		s.laidOut = true
	}
}

// Height is the document height of the last layout.
func (s *MarkdownBlockState) Height() float32 { return s.view.Height() }

// SourceOffsetY maps a byte offset in the rendered Markdown source to a Y offset in the view.
func (s *MarkdownBlockState) SourceOffsetY(offset int) (float32, bool) {
	if !s.laidOut || s.source == "" {
		return 0, false
	}
	return s.view.YAtSource(s.source, offset)
}

func (s *MarkdownBlockState) setup() {
	if s.init {
		return
	}
	s.init = true
	s.pressedLink = -1
	s.handlers.Pointer = s.pointer
	s.layout.st = s
}

func (s *MarkdownBlockState) pointer(ev gfx.PointerEvent) gfx.EventResult {
	if ev.Button != gfx.PointerButtonPrimary && ev.Kind != gfx.PointerMove {
		return gfx.EventResult{}
	}
	if idx, ok := ev.Target.In(s.handlers.Parts()); ok && idx < s.view.LinkCount() {
		switch ev.Kind {
		case gfx.PointerDown:
			s.pressedLink = idx
			return gfx.EventResult{Handled: true}
		case gfx.PointerUp:
			s.pressedLink = -1
			s.openLink(s.view.Link(idx))
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return gfx.EventResult{Handled: true}
	}
	switch ev.Kind {
	case gfx.PointerDown:
		s.pressedLink = -1
		if off, ok := s.view.OffsetAt(gfx.Point{X: ev.X, Y: ev.Y}); ok {
			s.selection = base.TextRange{Anchor: off, Focus: off}
			s.dragging = true
			if s.opts.OnSelectText != nil {
				s.opts.OnSelectText("")
			}
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if s.opts.OnSelectText != nil {
			s.opts.OnSelectText("")
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	case gfx.PointerMove:
		if s.dragging {
			if off, ok := s.view.OffsetAt(gfx.Point{X: ev.X, Y: ev.Y}); ok {
				s.selection.Focus = off
				return gfx.EventResult{Handled: true, Repaint: true}
			}
		}
	case gfx.PointerUp:
		if s.pressedLink >= 0 && s.pressedLink < s.view.LinkCount() {
			idx := s.pressedLink
			s.pressedLink = -1
			s.openLink(s.view.Link(idx))
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		wasDragging := s.dragging
		s.pressedLink = -1
		s.dragging = false
		if wasDragging && s.opts.OnSelectText != nil {
			s.opts.OnSelectText(strings.TrimSpace(s.view.SelectedText(s.selection)))
			return gfx.EventResult{Handled: true, Repaint: true}
		}
	case gfx.PointerExit:
		s.pressedLink = -1
		s.dragging = false
	}
	return gfx.EventResult{}
}

func (s *MarkdownBlockState) openLink(dest string) {
	switch {
	case strings.HasPrefix(dest, citeScheme):
		if s.opts.OnClickCite != nil {
			raw := strings.TrimPrefix(dest, citeScheme)
			if dec, err := url.PathUnescape(raw); err == nil {
				raw = dec
			}
			s.opts.OnClickCite(raw)
		}
	case strings.HasPrefix(dest, wikiScheme):
		if s.opts.OnClickWiki != nil {
			raw := strings.TrimPrefix(dest, wikiScheme)
			if dec, err := url.PathUnescape(raw); err == nil {
				raw = dec
			}
			s.opts.OnClickWiki(raw)
		}
	case strings.HasPrefix(dest, "http://"), strings.HasPrefix(dest, "https://"):
		_ = app.OpenURL(dest)
	}
}

func markdownLook(tok Tokens) components.MarkdownLook {
	look := components.MarkdownLook{
		Text:           tok.Text,
		Muted:          tok.TextMuted,
		Link:           tok.AccentText,
		CodeFill:       tok.CardAlt,
		InlineCodeFill: tok.CardAlt,
		Line:           tok.Border,
		Selection:      tok.Accent.WithAlpha(0.26),
		Radius:         6,
	}
	look.Code[components.CodeComment] = tok.TextFaint
	look.Code[components.CodeString] = tok.Green
	look.Code[components.CodeNumber] = tok.Amber
	look.Code[components.CodeKeyword] = tok.Purple
	look.Code[components.CodeFunction] = tok.Blue
	return look
}

func intersectClipRect(a, b v.Rect) v.Rect {
	x0 := max(a.X, b.X)
	y0 := max(a.Y, b.Y)
	x1 := min(a.X+a.Width, b.X+b.Width)
	y1 := min(a.Y+a.Height, b.Y+b.Height)
	if x1 <= x0 || y1 <= y0 {
		return v.Rect{X: a.X, Y: a.Y, Width: 0, Height: 0}
	}
	return v.Rect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
}

func highlightMarkdownCode(_, line string, dst []components.MarkdownCodeRun) []components.MarkdownCodeRun {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") {
		return append(dst, components.MarkdownCodeRun{Start: 0, End: len(line), Class: components.CodeComment})
	}
	for i := 0; i < len(line); {
		b := line[i]
		if b == '"' || b == '\'' || b == '`' {
			q := b
			j := i + 1
			for j < len(line) && line[j] != q {
				if line[j] == '\\' && j+1 < len(line) {
					j++
				}
				j++
			}
			if j < len(line) {
				j++
			}
			dst = append(dst, components.MarkdownCodeRun{Start: i, End: j, Class: components.CodeString})
			i = j
			continue
		}
		if b >= '0' && b <= '9' {
			j := i + 1
			for j < len(line) && ((line[j] >= '0' && line[j] <= '9') || line[j] == '.') {
				j++
			}
			dst = append(dst, components.MarkdownCodeRun{Start: i, End: j, Class: components.CodeNumber})
			i = j
			continue
		}
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' {
			j := i + 1
			for j < len(line) && ((line[j] >= 'a' && line[j] <= 'z') || (line[j] >= 'A' && line[j] <= 'Z') || (line[j] >= '0' && line[j] <= '9') || line[j] == '_') {
				j++
			}
			word := line[i:j]
			switch word {
			case "func", "type", "struct", "return", "if", "else", "for", "range", "var", "const", "import", "package", "def", "class", "select", "from", "where":
				dst = append(dst, components.MarkdownCodeRun{Start: i, End: j, Class: components.CodeKeyword})
			}
			i = j
			continue
		}
		i++
	}
	return dst
}

// RenderMarkdownBlock paints raw (Ardea-flavored) Markdown as a real document.
func RenderMarkdownBlock(tok Tokens, st *MarkdownBlockState, label, raw string, opts MarkdownBlockOpts) {
	st.setup()
	rendered, cites := PreprocessArdeaMarkdownWithMap(raw, opts.AnchorMap)
	st.source, st.Cites, st.opts = rendered, cites, opts
	size := opts.Size
	if size <= 0 {
		size = tok.FontSize + 1.5
	}
	line := opts.LineHeight
	if line <= 0 {
		line = size * 1.7
	}
	st.style = components.MarkdownStyle{
		Size: size, Face: tok.ReadingFace, LineHeight: line,
		CodeSize: max(size-1.5, 10), MonoFace: tok.MonoFace, FillTables: true,
		Highlight: highlightMarkdownCode,
	}
	st.look = markdownLook(tok)

	var ctrl v.Box
	v.CustomLayout(&st.layout).FillWidth().Children(func() {
		ctrl = v.Control(label, &st.handlers).Draw(func(dc *v.DrawContext) {
			st.ensureLayout(dc.Canvas, dc.Rect.Width)
			clip := dc.Rect
			if pb := v.PageBounds(); pb.Width > 0 && pb.Height > 0 {
				clip = intersectClipRect(dc.Rect, pb)
			}
			st.view.Paint(dc.Canvas, components.MarkdownPaint{
				Look: st.look, X: dc.Rect.X, Y: dc.Rect.Y, Clip: clip,
				Links: st.handlers.Parts(), Selection: st.selection,
			})
		})
	})
	if ctrl.Shortcut(v.Primary, "c") && st.selection.Anchor != st.selection.Focus {
		text := st.view.SelectedText(st.selection)
		cb := v.CurrentPage().Clipboard()
		v.After(func() {
			if cb != nil {
				_ = cb.SetClipboardText(text)
			}
		})
	}
}
