package views

import (
	"hash/fnv"
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// Tokens holds Ardea's Apple Books × Vibrancy semantic palette, spacing,
// material and motion tokens for the Ardea Study workbench.
type Tokens struct {
	Dark       bool
	Bg         gfx.Color
	Paper      gfx.Color
	Elevated   gfx.Color
	Rail       gfx.Color
	Surface    gfx.Color
	Card       gfx.Color
	CardAlt    gfx.Color
	Active     gfx.Color
	Border     gfx.Color
	BorderSub  gfx.Color
	BorderSpec gfx.Color
	Hover      gfx.Color
	Text       gfx.Color
	TextMuted  gfx.Color
	TextFaint  gfx.Color
	Accent     gfx.Color
	AccentFg   gfx.Color
	AccentSoft gfx.Color
	AccentText gfx.Color

	// Frosted glass materials for navigation and overlays only. Reading and
	// writing surfaces stay on Paper (opaque, warm, zero glare).
	GlassSidebar gfx.Color
	GlassBar     gfx.Color
	GlassDrawer  gfx.Color
	GlassCard    gfx.Color
	GlassPill    gfx.Color

	// Ambient atmosphere and optical focus washes.
	AmbientC1      gfx.Color
	AmbientC2      gfx.Color
	AmbientOpacity float32
	HighlightWarm  gfx.Color
	HighlightFocus gfx.Color
	Scrim          gfx.Color

	DirectBg gfx.Color
	DirectFg gfx.Color
	SynthBg  gfx.Color
	SynthFg  gfx.Color
	GapBg    gfx.Color
	GapFg    gfx.Color
	WarnBg   gfx.Color
	WarnFg   gfx.Color
	DangerBg gfx.Color
	DangerFg gfx.Color

	Green      gfx.Color
	GreenSoft  gfx.Color
	Amber      gfx.Color
	AmberSoft  gfx.Color
	Blue       gfx.Color
	BlueSoft   gfx.Color
	Red        gfx.Color
	RedSoft    gfx.Color
	Purple     gfx.Color
	PurpleSoft gfx.Color

	Gap         float32
	Pad         float32
	Radius      float32
	RadiusCard  float32
	RadiusStage float32
	FontSize    float32
	ReadingFace gfx.FontFace
	MonoFace    gfx.MonoFace
}

// LightTokens returns the warm porcelain light tokens.
func LightTokens(density string, fontSize float32) Tokens {
	if fontSize <= 0 {
		fontSize = 13
	}
	gap, pad := float32(8), float32(12)
	if density == "compact" {
		gap, pad = 6, 8
	}
	soft := func(r, g, b uint8, a float32) gfx.Color { return gfx.RGBA(r, g, b, a) }
	return Tokens{
		Dark:       false,
		Bg:         gfx.RGB(242, 241, 236),
		Paper:      gfx.RGB(252, 251, 248),
		Elevated:   gfx.RGB(255, 255, 255),
		Rail:       gfx.RGBA(248, 247, 243, 0.72),
		Surface:    gfx.RGB(252, 251, 248),
		Card:       gfx.RGBA(255, 255, 255, 0.68),
		CardAlt:    soft(28, 29, 32, 0.045),
		Active:     soft(28, 29, 32, 0.08),
		Border:     soft(28, 29, 32, 0.08),
		BorderSub:  soft(28, 29, 32, 0.05),
		BorderSpec: soft(255, 255, 255, 0.88),
		Hover:      soft(28, 29, 32, 0.05),
		Text:       gfx.RGB(28, 29, 32),
		TextMuted:  gfx.RGB(104, 107, 114),
		TextFaint:  gfx.RGB(148, 151, 158),
		Accent:     gfx.RGB(43, 76, 111),
		AccentFg:   gfx.RGB(255, 255, 255),
		AccentSoft: soft(43, 76, 111, 0.10),
		AccentText: gfx.RGB(43, 76, 111),

		GlassSidebar: gfx.RGBA(248, 247, 243, 0.72),
		GlassBar:     gfx.RGBA(248, 247, 243, 0.76),
		GlassDrawer:  gfx.RGBA(250, 249, 245, 0.82),
		GlassCard:    gfx.RGBA(255, 255, 255, 0.68),
		GlassPill:    gfx.RGBA(255, 255, 255, 0.56),

		AmbientC1:      gfx.RGB(43, 76, 111),
		AmbientC2:      gfx.RGB(122, 150, 176),
		AmbientOpacity: 0.18,
		HighlightWarm:  gfx.RGBA(214, 173, 108, 0.24),
		HighlightFocus: gfx.RGBA(43, 76, 111, 0.14),
		Scrim:          gfx.RGBA(18, 20, 24, 0.32),

		DirectBg: soft(46, 125, 96, 0.11),
		DirectFg: gfx.RGB(46, 125, 96),
		SynthBg:  soft(43, 76, 111, 0.10),
		SynthFg:  gfx.RGB(43, 76, 111),
		GapBg:    soft(184, 122, 36, 0.12),
		GapFg:    gfx.RGB(184, 122, 36),
		WarnBg:   soft(184, 122, 36, 0.12),
		WarnFg:   gfx.RGB(184, 122, 36),
		DangerBg: soft(181, 69, 78, 0.12),
		DangerFg: gfx.RGB(181, 69, 78),

		Green:      gfx.RGB(46, 125, 96),
		GreenSoft:  soft(46, 125, 96, 0.11),
		Amber:      gfx.RGB(184, 122, 36),
		AmberSoft:  soft(184, 122, 36, 0.12),
		Blue:       gfx.RGB(43, 76, 111),
		BlueSoft:   soft(43, 76, 111, 0.10),
		Red:        gfx.RGB(181, 69, 78),
		RedSoft:    soft(181, 69, 78, 0.12),
		Purple:     gfx.RGB(109, 90, 142),
		PurpleSoft: soft(109, 90, 142, 0.12),

		Gap:         gap,
		Pad:         pad,
		Radius:      8,
		RadiusCard:  16,
		RadiusStage: 22,
		FontSize:    fontSize,
	}
}

// DarkTokens returns the deep charcoal dark tokens.
func DarkTokens(density string, fontSize float32) Tokens {
	if fontSize <= 0 {
		fontSize = 13
	}
	gap, pad := float32(8), float32(12)
	if density == "compact" {
		gap, pad = 6, 8
	}
	soft := func(r, g, b uint8, a float32) gfx.Color { return gfx.RGBA(r, g, b, a) }
	return Tokens{
		Dark:       true,
		Bg:         gfx.RGB(17, 18, 21),
		Paper:      gfx.RGB(24, 26, 31),
		Elevated:   gfx.RGB(30, 32, 39),
		Rail:       gfx.RGBA(24, 26, 32, 0.74),
		Surface:    gfx.RGB(24, 26, 31),
		Card:       gfx.RGBA(34, 37, 45, 0.68),
		CardAlt:    soft(255, 255, 255, 0.06),
		Active:     soft(255, 255, 255, 0.10),
		Border:     soft(255, 255, 255, 0.08),
		BorderSub:  soft(255, 255, 255, 0.05),
		BorderSpec: soft(255, 255, 255, 0.11),
		Hover:      soft(255, 255, 255, 0.06),
		Text:       gfx.RGB(234, 232, 226),
		TextMuted:  gfx.RGB(155, 157, 165),
		TextFaint:  gfx.RGB(108, 111, 120),
		Accent:     gfx.RGB(134, 168, 204),
		AccentFg:   gfx.RGB(17, 20, 24),
		AccentSoft: soft(134, 168, 204, 0.15),
		AccentText: gfx.RGB(134, 168, 204),

		GlassSidebar: gfx.RGBA(24, 26, 32, 0.74),
		GlassBar:     gfx.RGBA(24, 26, 32, 0.78),
		GlassDrawer:  gfx.RGBA(26, 28, 34, 0.84),
		GlassCard:    gfx.RGBA(34, 37, 45, 0.68),
		GlassPill:    gfx.RGBA(42, 45, 54, 0.56),

		AmbientC1:      gfx.RGB(43, 76, 111),
		AmbientC2:      gfx.RGB(122, 150, 176),
		AmbientOpacity: 0.22,
		HighlightWarm:  gfx.RGBA(204, 166, 102, 0.20),
		HighlightFocus: gfx.RGBA(134, 168, 204, 0.18),
		Scrim:          gfx.RGBA(8, 9, 12, 0.55),

		DirectBg: soft(84, 168, 135, 0.15),
		DirectFg: gfx.RGB(84, 168, 135),
		SynthBg:  soft(134, 168, 204, 0.15),
		SynthFg:  gfx.RGB(134, 168, 204),
		GapBg:    soft(212, 156, 73, 0.15),
		GapFg:    gfx.RGB(212, 156, 73),
		WarnBg:   soft(212, 156, 73, 0.15),
		WarnFg:   gfx.RGB(212, 156, 73),
		DangerBg: soft(212, 108, 117, 0.15),
		DangerFg: gfx.RGB(212, 108, 117),

		Green:      gfx.RGB(84, 168, 135),
		GreenSoft:  soft(84, 168, 135, 0.15),
		Amber:      gfx.RGB(212, 156, 73),
		AmberSoft:  soft(212, 156, 73, 0.15),
		Blue:       gfx.RGB(134, 168, 204),
		BlueSoft:   soft(134, 168, 204, 0.15),
		Red:        gfx.RGB(212, 108, 117),
		RedSoft:    soft(212, 108, 117, 0.15),
		Purple:     gfx.RGB(184, 163, 217),
		PurpleSoft: soft(184, 163, 217, 0.15),

		Gap:         gap,
		Pad:         pad,
		Radius:      8,
		RadiusCard:  16,
		RadiusStage: 22,
		FontSize:    fontSize,
	}
}

// BuildTheme converts Ardea Tokens into a Viva gfx.Theme.
func BuildTheme(tok Tokens, density string) gfx.Theme {
	var th gfx.Theme
	if tok.Dark {
		th = gfx.DarkTheme()
	} else {
		th = gfx.LightTheme()
	}
	th.Background = tok.Bg
	th.Foreground = tok.Text
	th.Card = tok.Elevated
	th.CardForeground = tok.Text
	th.CardElevated = tok.Elevated
	th.Popover = tok.Elevated
	th.PopoverForeground = tok.Text
	th.Muted = tok.CardAlt
	th.MutedForeground = tok.TextMuted
	th.Border = tok.Border
	th.Hover = tok.Hover
	th.Input = tok.Paper
	th.Primary = tok.Accent
	th.PrimaryForeground = tok.AccentFg
	th.Secondary = tok.CardAlt
	th.SecondaryForeground = tok.Text
	th.Accent = tok.AccentSoft
	th.AccentForeground = tok.AccentText
	th.Success = tok.Green
	th.Danger = tok.Red
	th.DangerForeground = gfx.RGB(255, 255, 255)
	th.Selection = tok.AccentSoft
	th.SelectionForeground = tok.Text
	th.Ring = tok.Accent
	ctrlH := float32(32)
	if density == "compact" {
		ctrlH = 28
	}
	return th.WithFontSize(tok.FontSize).WithControlHeight(ctrlH).WithRadius(tok.Radius)
}

// Interactive adds Viva's standard hover, pressed and focus looks with a faded
// transition. Call it after size and shape, before Children.
// IconButton renders an icon-only action with a real accessible label. Viva's
// Button(label).IconOnly() still paints the label text, so the recipe instead
// builds a hit-identified row and lets the icon carry the shared interaction.
func IconButton(tok Tokens, icon gfx.Icon, label string) v.Box {
	btn := v.Row().Size(24, 24).Shrink(0).Center().Radius(8).Hit(v.ID(), label).Tooltip(label)
	btn = Interactive(tok, btn)
	return btn.Children(func() {
		v.Icon(icon).Size(14, 14).Color(tok.TextMuted).StateFrom(btn).Hover(v.Look{}.Color(tok.Text))
	})
}

func Interactive(tok Tokens, box v.Box) v.Box {
	ring := tok.Accent.WithAlpha(0.45)
	return box.Transition().
		Hover(v.Look{}.Background(tok.Hover)).
		Pressed(v.Look{}.Background(tok.Active)).
		Focus(v.Look{}.Ring(2, ring))
}

// GlassSurface returns the optical frosted-glass surface look: translucent
// fill, 1px outer hairline, inner top highlight and a soft elevation shadow.
func GlassSurface(tok Tokens, box v.Box, bg gfx.Color, radius float32) v.Box {
	box = box.Background(bg).Border(1, tok.Border).Radius(radius).Shadow(gfx.ShadowMD)
	return box.Draw(func(d *v.DrawContext) {
		if d.Rect.Width <= 0 || d.Rect.Height <= 0 {
			return
		}
		line := d.Rect
		line.X += radius * 0.6
		line.Y += 0.5
		line.Width -= radius * 1.2
		line.Height = 1
		d.Canvas.Rounded(line, 0.5, tok.BorderSpec.WithAlpha(0.9))
	})
}

// PaperSurface returns the opaque reading/writing surface: warm paper fill,
// whisper border, soft shadow and a 1px specular top edge.
func PaperSurface(tok Tokens, box v.Box, radius float32) v.Box {
	if radius <= 0 {
		radius = tok.RadiusCard
	}
	box = box.Background(tok.Paper).Border(1, tok.Border).Radius(radius).Shadow(gfx.ShadowSM)
	return box.Draw(func(d *v.DrawContext) {
		if d.Rect.Width <= 0 || d.Rect.Height <= 0 {
			return
		}
		line := d.Rect
		line.X += radius * 0.5
		line.Y += 0.5
		line.Width -= radius
		line.Height = 1
		d.Canvas.Rounded(line, 0.5, tok.BorderSpec.WithAlpha(0.75))
	})
}

// TruncateLabel shortens s so its approximate display width (CJK=2, ASCII=1) fits within maxUnits.
func TruncateLabel(s string, maxUnits int) string {
	s = strings.TrimSpace(s)
	if maxUnits <= 0 || s == "" {
		return s
	}
	units := 0
	for i, r := range s {
		w := 1
		if r > 0x7f {
			w = 2
		}
		if units+w > maxUnits {
			if i == 0 {
				return "…"
			}
			return strings.TrimSpace(s[:i]) + "…"
		}
		units += w
	}
	return s
}

// Pill renders a compact status/type badge without overflowing its bounds.
func Pill(text string, bg, fg gfx.Color) v.Box {
	return v.Row().Background(bg).Radius(999).PadX(9).PadY(3).Items(v.Center).Children(func() {
		v.Text(text).FontSize(11).Weight(gfx.WeightMedium).Color(fg)
	})
}

// Keycap renders a subtle monospace keyboard shortcut badge.
func Keycap(tok Tokens, text string) v.Box {
	return v.Row().Background(tok.CardAlt).Border(1, tok.Border).Radius(6).PadX(6).PadY(2).Items(v.Center).Children(func() {
		v.Text(text).FontSize(10.5).Mono().Color(tok.TextMuted)
	})
}

// CiteChip renders Ardea's signature provenance citation badge ([^n]).
func CiteChip(tok Tokens, key, anchorID string, active bool) bool {
	return CiteChipLabeled(tok, key, anchorID, "[^"+TruncateLabel(anchorID, 12)+"]", active, "")
}

// CiteChipLabeled renders a provenance citation badge with a human-readable label
// while keeping anchorID as the hit label for stable lookups and tooltip provenance.
func CiteChipLabeled(tok Tokens, key, anchorID, label string, active bool, tooltip string) bool {
	cBg, cFg, cBd := gfx.RGBA(0, 0, 0, 0), tok.AccentText, gfx.RGBA(0, 0, 0, 0)
	if active {
		cBg, cFg, cBd = tok.WarnBg, tok.WarnFg, tok.WarnFg
	}
	if strings.TrimSpace(label) == "" {
		label = "[^" + TruncateLabel(anchorID, 12) + "]"
	}
	v.Key(key)
	chip := v.Row().Background(cBg).Border(1, cBd).Radius(6).PadX(6).PadY(1).Items(v.Center).Hit(v.ID(), anchorID)
	if strings.TrimSpace(tooltip) != "" {
		chip = chip.Tooltip(tooltip)
	}
	chip = chip.Transition().
		Hover(v.Look{}.Background(tok.AccentSoft)).
		Pressed(v.Look{}.Background(tok.Active)).
		Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.45)))
	chip.Children(func() {
		v.Text(label).FontSize(11).Weight(gfx.WeightMedium).Color(cFg)
	})
	return chip.Clicked()
}

// StatusDot renders a compact 6px circular status indicator.
func StatusDot(color gfx.Color) v.Box {
	return v.Row().Size(6, 6).Radius(999).Background(color)
}

// EmptyState renders a calm, centered empty-state panel with optional action controls.
func EmptyState(tok Tokens, icon gfx.Icon, title, desc string, actions func()) {
	box := PaperSurface(tok, v.Column().Pad(32).Gap(12).Grow(1).Justify(v.Center).Items(v.Center), tok.RadiusCard)
	box.Border(1, tok.BorderSub).Dashed()
	box.Children(func() {
		v.Row().Size(48, 48).Radius(24).Background(tok.AccentSoft).Items(v.Center).Justify(v.Center).Children(func() {
			v.Icon(icon).Size(20, 20).Color(tok.Accent)
		})
		v.Text(title).FontSize(16).Weight(gfx.WeightSemibold).Color(tok.Text).TextCenter()
		v.Wrap(desc).FontSize(13).Color(tok.TextMuted).MaxWidth(540).TextCenter()
		if actions != nil {
			v.Row().Gap(8).PadTop(6).Items(v.Center).Children(actions)
		}
	})
}

// BookCoverStyle describes the deterministic editorial cover styling for a book.
type BookCoverStyle struct {
	Bg          gfx.Color
	TitleColor  gfx.Color
	AuthorColor gfx.Color
	LineColor   gfx.Color
	PillBg      gfx.Color
	PillFg      gfx.Color
	ArtworkKind int // 0..4
}

// BookCoverColor returns a deterministic editorial cover background and spine accent for a book ID.
func BookCoverColor(bookID string) (bg, accent gfx.Color) {
	st := BookCoverStyleFor(bookID)
	return st.Bg, st.LineColor
}

// BookCoverStyleFor returns the full editorial cover palette and geometric artwork style for a book.
func BookCoverStyleFor(bookID string) BookCoverStyle {
	return BookCoverStyleByIndex(bookID, -1)
}

// BookCoverStyleByIndex returns a distinct editorial cover palette for shelf index idx (or hashes bookID if idx < 0).
func BookCoverStyleByIndex(bookID string, idx int) BookCoverStyle {
	styles := []BookCoverStyle{
		{ // 控制论 · Deep Navy + Steel Blue
			Bg:          gfx.RGB(37, 64, 92),
			TitleColor:  gfx.RGB(243, 241, 235),
			AuthorColor: gfx.RGB(185, 200, 216),
			LineColor:   gfx.RGB(107, 140, 174),
			PillBg:      gfx.RGB(27, 48, 71),
			PillFg:      gfx.RGB(168, 194, 220),
			ArtworkKind: 0,
		},
		{ // 模式语言 · Terracotta + Linen
			Bg:          gfx.RGB(158, 82, 63),
			TitleColor:  gfx.RGB(251, 245, 241),
			AuthorColor: gfx.RGB(227, 195, 181),
			LineColor:   gfx.RGB(200, 149, 126),
			PillBg:      gfx.RGB(122, 63, 50),
			PillFg:      gfx.RGB(240, 200, 184),
			ArtworkKind: 1,
		},
		{ // 科学革命的结构 · Deep Forest + Sage
			Bg:          gfx.RGB(49, 84, 71),
			TitleColor:  gfx.RGB(241, 246, 242),
			AuthorColor: gfx.RGB(183, 208, 198),
			LineColor:   gfx.RGB(124, 161, 146),
			PillBg:      gfx.RGB(36, 63, 53),
			PillFg:      gfx.RGB(176, 208, 194),
			ArtworkKind: 2,
		},
		{ // 扫描件 · Warm Umber + Parchment
			Bg:          gfx.RGB(92, 82, 70),
			TitleColor:  gfx.RGB(243, 238, 228),
			AuthorColor: gfx.RGB(203, 190, 168),
			LineColor:   gfx.RGB(168, 148, 118),
			PillBg:      gfx.RGB(70, 62, 53),
			PillFg:      gfx.RGB(205, 187, 160),
			ArtworkKind: 3,
		},
		{ // 建筑的复杂性 · Slate + Mist
			Bg:          gfx.RGB(110, 116, 124),
			TitleColor:  gfx.RGB(245, 246, 248),
			AuthorColor: gfx.RGB(182, 188, 196),
			LineColor:   gfx.RGB(162, 169, 178),
			PillBg:      gfx.RGB(85, 91, 99),
			PillFg:      gfx.RGB(208, 213, 219),
			ArtworkKind: 4,
		},
		{ // 系统之美 · Sand + Stone
			Bg:          gfx.RGB(156, 146, 126),
			TitleColor:  gfx.RGB(247, 244, 237),
			AuthorColor: gfx.RGB(211, 203, 187),
			LineColor:   gfx.RGB(197, 188, 174),
			PillBg:      gfx.RGB(124, 116, 100),
			PillFg:      gfx.RGB(225, 217, 202),
			ArtworkKind: 0,
		},
	}
	if idx >= 0 {
		return styles[idx%len(styles)]
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(bookID))
	return styles[int(h.Sum32())%len(styles)]
}

// WikiTypeLabel returns the human-readable Chinese label for a Wiki page type.
func WikiTypeLabel(pageType string) string {
	switch strings.ToLower(strings.TrimSpace(pageType)) {
	case "concept", "":
		return "概念"
	case "topic", "theme":
		return "主题"
	case "person", "author", "figure":
		return "人物"
	case "place", "location":
		return "地点"
	case "event", "timeline":
		return "事件"
	case "work", "book":
		return "著作"
	case "claim", "proposition":
		return "命题"
	case "source", "primary_source":
		return "来源"
	case "entity":
		return "实体"
	case "synthesis":
		return "综合"
	case "question":
		return "问题"
	case "overview", "index":
		return "总览"
	default:
		return pageType
	}
}

// WikiTypeBadgeColors returns soft background and foreground colors for a Wiki page type.
func WikiTypeBadgeColors(tok Tokens, pageType string) (bg, fg gfx.Color) {
	switch strings.ToLower(strings.TrimSpace(pageType)) {
	case "topic", "theme":
		return tok.SynthBg, tok.SynthFg
	case "person", "author", "figure":
		return tok.PurpleSoft, tok.Purple
	case "place", "location":
		return tok.DirectBg, tok.DirectFg
	case "event", "timeline":
		return tok.GapBg, tok.GapFg
	case "claim", "proposition":
		return tok.DangerBg, tok.DangerFg
	case "source", "primary_source":
		return tok.DirectBg, tok.DirectFg
	case "work", "book":
		return tok.PurpleSoft, tok.Purple
	case "question":
		return tok.WarnBg, tok.WarnFg
	case "synthesis":
		return tok.SynthBg, tok.SynthFg
	default:
		return tok.AccentSoft, tok.AccentText
	}
}
