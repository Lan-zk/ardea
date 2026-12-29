package views

import (
	"hash/fnv"
	"strings"
	"time"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// Unified motion tokens matching DESIGN.md (cubic-bezier(0.22, 1, 0.36, 1)).
// Viva's gfx.EaseEmphasized is exactly cubic-bezier(0.22, 1, 0.36, 1).
var (
	MotionMicro         = gfx.Motion{Duration: 170 * time.Millisecond, Easing: gfx.EaseEmphasized}
	MotionPanel         = gfx.Motion{Duration: 300 * time.Millisecond, Easing: gfx.EaseEmphasized}
	MotionCover         = gfx.Motion{Duration: 420 * time.Millisecond, Easing: gfx.EaseEmphasized}
	EaseCurveEmphasized = gfx.CubicBezier(0.22, 1, 0.36, 1)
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

	// Hardcover & utility material tokens (keep view files free of RGB literals).
	Clear         gfx.Color
	OnPrimary     gfx.Color
	PageEdgeLight gfx.Color
	PageEdgeDark  gfx.Color
	CoverScrim    gfx.Color
	CoverBadgeBg  gfx.Color
	CoverBadgeFg  gfx.Color
	CoverShadow   gfx.Color
	SheenColor    gfx.Color
	SpineLight    gfx.Color
	SpineDark     gfx.Color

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

		Clear:         gfx.RGBA(0, 0, 0, 0),
		OnPrimary:     gfx.RGB(255, 255, 255),
		PageEdgeLight: gfx.RGB(239, 236, 228),
		PageEdgeDark:  gfx.RGB(223, 219, 208),
		CoverScrim:    gfx.RGBA(0, 0, 0, 0.26),
		CoverBadgeBg:  gfx.RGBA(252, 251, 248, 0.88),
		CoverBadgeFg:  gfx.RGB(138, 90, 18),
		CoverShadow:   gfx.RGBA(15, 18, 24, 0.22),
		SheenColor:    gfx.RGBA(255, 255, 255, 0.24),
		SpineLight:    gfx.RGBA(255, 255, 255, 0.18),
		SpineDark:     gfx.RGBA(0, 0, 0, 0.24),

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

		Clear:         gfx.RGBA(0, 0, 0, 0),
		OnPrimary:     gfx.RGB(255, 255, 255),
		PageEdgeLight: gfx.RGB(224, 220, 210),
		PageEdgeDark:  gfx.RGB(196, 191, 180),
		CoverScrim:    gfx.RGBA(0, 0, 0, 0.34),
		CoverBadgeBg:  gfx.RGBA(24, 26, 31, 0.84),
		CoverBadgeFg:  gfx.RGB(212, 156, 73),
		CoverShadow:   gfx.RGBA(0, 0, 0, 0.42),
		SheenColor:    gfx.RGBA(255, 255, 255, 0.18),
		SpineLight:    gfx.RGBA(255, 255, 255, 0.16),
		SpineDark:     gfx.RGBA(0, 0, 0, 0.32),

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
	return box.TransitionWith(MotionMicro).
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
		inset := radius
		if inset < 8 {
			inset = 8
		}
		alpha := float32(0.55)
		if tok.Dark {
			alpha = 0.28
		}
		if d.Rect.Width > inset*2 {
			line := gfx.Rect{X: d.Rect.X + inset, Y: d.Rect.Y + 0.5, Width: d.Rect.Width - inset*2, Height: 1}
			d.Canvas.Rounded(line, 0.5, tok.BorderSpec.WithAlpha(alpha))
		}
	})
}

// PaperSurface returns the opaque reading/writing surface: warm paper fill,
// whisper border, soft shadow and a 1px specular top edge.
func PaperSurface(tok Tokens, box v.Box, radius float32) v.Box {
	if radius <= 0 {
		radius = tok.RadiusCard
	}
	box = box.Background(tok.Paper).Border(1, tok.BorderSub).Radius(radius).Shadow(gfx.ShadowSM)
	return box.Draw(func(d *v.DrawContext) {
		if d.Rect.Width <= 0 || d.Rect.Height <= 0 {
			return
		}
		inset := radius
		if inset < 8 {
			inset = 8
		}
		alpha := float32(0.45)
		if tok.Dark {
			alpha = 0.22
		}
		if d.Rect.Width > inset*2 {
			line := gfx.Rect{X: d.Rect.X + inset, Y: d.Rect.Y + 0.5, Width: d.Rect.Width - inset*2, Height: 1}
			d.Canvas.Rounded(line, 0.5, tok.BorderSpec.WithAlpha(alpha))
		}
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
	_, clicked := CiteChipBox(tok, key, anchorID, label, active, tooltip)
	return clicked
}

// CiteChipBox renders a provenance citation badge and returns its Box so callers
// can attach hover cards or popovers directly to the rendered chip.
func CiteChipBox(tok Tokens, key, anchorID, label string, active bool, tooltip string) (v.Box, bool) {
	cBg, cFg, cBd := tok.Clear, tok.AccentText, tok.Clear
	if active {
		cBg, cFg, cBd = tok.WarnBg, tok.WarnFg, tok.WarnFg
	}
	if strings.TrimSpace(label) == "" {
		label = "[^" + TruncateLabel(anchorID, 12) + "]"
	}
	v.Key(key)
	chip := v.Row().Background(cBg).Border(1, cBd).Radius(999).PadX(7).PadY(1.5).Items(v.Center).Hit(v.ID(), anchorID)
	if strings.TrimSpace(tooltip) != "" {
		chip = chip.Tooltip(tooltip)
	}
	chip = chip.TransitionWith(MotionMicro).
		Hover(v.Look{}.Background(tok.AccentSoft)).
		Pressed(v.Look{}.Background(tok.Active)).
		Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.45)))
	chip.Children(func() {
		v.Text(label).FontSize(11).Weight(gfx.WeightMedium).Color(cFg)
	})
	return chip, chip.Clicked()
}

// StatusDot renders a compact 6px circular status indicator.
func StatusDot(color gfx.Color) v.Box {
	return v.Row().Size(6, 6).Radius(999).Background(color)
}

func iconsEqual(a, b gfx.Icon) bool {
	if a.ViewBox != b.ViewBox || a.Stroke != b.Stroke || len(a.Commands) != len(b.Commands) {
		return false
	}
	for i := range a.Commands {
		if a.Commands[i] != b.Commands[i] {
			return false
		}
	}
	return true
}

// EmptyState renders a calm, centered empty-state panel with optional action controls.
// For the Library empty state (IconLibrary), it renders a subtle 3D stacked-book silhouette.
func EmptyState(tok Tokens, icon gfx.Icon, title, desc string, actions func()) {
	box := v.Column().Background(tok.GlassCard).Border(1, tok.Border).Dashed().Radius(tok.RadiusStage).
		Pad(40).Gap(14).Grow(1).FillWidth().Justify(v.Center).Items(v.Center)
	box.Children(func() {
		if iconsEqual(icon, IconLibrary) {
			v.Slot().Size(108, 84).Draw(func(d *v.DrawContext) {
				if d == nil || d.Rect.Width <= 0 {
					return
				}
				cx := d.Rect.X + d.Rect.Width*0.5
				cy := d.Rect.Y + d.Rect.Height*0.5
				// Back tilted silhouette book.
				back := gfx.Rect{X: cx - 34, Y: cy - 30, Width: 44, Height: 60}
				d.Canvas.RoundedBorder(back, 5, 1, tok.Border, tok.CardAlt)
				// Middle book silhouette.
				mid := gfx.Rect{X: cx - 18, Y: cy - 26, Width: 46, Height: 62}
				d.Canvas.Elevate(mid, 5, gfx.ShadowXS)
				d.Canvas.RoundedBorder(mid, 5, 1, tok.Border, tok.Paper)
				// Front accent hardcover silhouette with spine crease & page edge.
				front := gfx.Rect{X: cx - 2, Y: cy - 32, Width: 46, Height: 64}
				d.Canvas.Elevate(front, 6, gfx.ShadowSM)
				d.Canvas.RoundedBorder(front, 6, 1, tok.Accent.WithAlpha(0.28), tok.AccentSoft)
				d.Canvas.Fill(gfx.Rect{X: front.X + 7, Y: front.Y + 4, Width: 1, Height: front.Height - 8}, tok.Accent.WithAlpha(0.22))
				d.Canvas.Rounded(gfx.Rect{X: front.X + front.Width - 5, Y: front.Y + 3, Width: 3.5, Height: front.Height - 6}, 1, tok.PageEdgeLight)
				d.Canvas.Rounded(gfx.Rect{X: front.X + 13, Y: front.Y + 18, Width: 20, Height: 2.5}, 1.2, tok.Accent.WithAlpha(0.35))
				d.Canvas.Rounded(gfx.Rect{X: front.X + 13, Y: front.Y + 25, Width: 14, Height: 2}, 1, tok.Accent.WithAlpha(0.22))
			})
		} else {
			v.Row().Size(48, 48).Radius(24).Background(tok.AccentSoft).Items(v.Center).Justify(v.Center).Children(func() {
				v.Icon(icon).Size(20, 20).Color(tok.Accent)
			})
		}
		v.Text(title).FontSize(17).Weight(gfx.WeightSemibold).Color(tok.Text).TextCenter()
		v.Wrap(desc).FontSize(13).Color(tok.TextMuted).MaxWidth(480).TextCenter()
		if actions != nil {
			v.Row().Gap(8).PadTop(6).Items(v.Center).Children(actions)
		}
	})
}

// BookCoverStyle describes the deterministic editorial cover styling for a book.
type BookCoverStyle struct {
	Bg          gfx.Color
	CoverFrom   gfx.Color
	CoverTo     gfx.Color
	AmbientC1   gfx.Color
	AmbientC2   gfx.Color
	TitleColor  gfx.Color
	AuthorColor gfx.Color
	LineColor   gfx.Color
	PillBg      gfx.Color
	PillFg      gfx.Color
	ArtworkKind int // 0..4
}

// MindmapBranchColors returns theme-backed stroke and soft fill colors for a mindmap branch index.
func MindmapBranchColors(tok Tokens, idx int) (stroke, soft gfx.Color) {
	if idx < 0 {
		idx = -idx
	}
	if tok.Dark {
		switch idx % 6 {
		case 0:
			c := gfx.RGB(134, 168, 204)
			return c, c.WithAlpha(0.16)
		case 1:
			c := gfx.RGB(84, 168, 135)
			return c, c.WithAlpha(0.16)
		case 2:
			c := gfx.RGB(212, 156, 73)
			return c, c.WithAlpha(0.16)
		case 3:
			c := gfx.RGB(184, 163, 217)
			return c, c.WithAlpha(0.16)
		case 4:
			c := gfx.RGB(127, 168, 181)
			return c, c.WithAlpha(0.16)
		default:
			c := gfx.RGB(212, 108, 117)
			return c, c.WithAlpha(0.16)
		}
	}
	switch idx % 6 {
	case 0:
		c := gfx.RGB(43, 76, 111)
		return c, c.WithAlpha(0.10)
	case 1:
		c := gfx.RGB(46, 125, 96)
		return c, c.WithAlpha(0.10)
	case 2:
		c := gfx.RGB(184, 122, 36)
		return c, c.WithAlpha(0.10)
	case 3:
		c := gfx.RGB(109, 90, 142)
		return c, c.WithAlpha(0.10)
	case 4:
		c := gfx.RGB(63, 111, 122)
		return c, c.WithAlpha(0.10)
	default:
		c := gfx.RGB(181, 69, 78)
		return c, c.WithAlpha(0.10)
	}
}

// MindmapRootGradient returns high-contrast gradient and text colors for the central mindmap node.
func MindmapRootGradient(tok Tokens) (from, to, fg, subFg gfx.Color) {
	if tok.Dark {
		return gfx.RGB(58, 92, 128), gfx.RGB(38, 66, 98), gfx.RGB(244, 246, 250), gfx.RGBA(232, 238, 246, 0.82)
	}
	return gfx.RGB(56, 94, 134), gfx.RGB(43, 76, 111), gfx.RGB(255, 255, 255), gfx.RGBA(240, 246, 252, 0.84)
}

// MapClusterColor returns a theme-backed cluster color for a Knowledge Map node.
func MapClusterColor(tok Tokens, cluster int) gfx.Color {
	var palette [8]gfx.Color
	if tok.Dark {
		palette = [8]gfx.Color{
			gfx.RGB(134, 168, 204),
			gfx.RGB(84, 168, 135),
			gfx.RGB(212, 156, 73),
			gfx.RGB(184, 163, 217),
			gfx.RGB(127, 168, 181),
			gfx.RGB(212, 108, 117),
			gfx.RGB(154, 178, 208),
			gfx.RGB(197, 188, 174),
		}
	} else {
		palette = [8]gfx.Color{
			gfx.RGB(43, 76, 111),
			gfx.RGB(46, 125, 96),
			gfx.RGB(184, 122, 36),
			gfx.RGB(109, 90, 142),
			gfx.RGB(63, 111, 122),
			gfx.RGB(181, 69, 78),
			gfx.RGB(75, 107, 138),
			gfx.RGB(138, 120, 82),
		}
	}
	if cluster < 0 {
		cluster = -cluster
	}
	return palette[cluster%len(palette)]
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
		{ // 控制论 · Deep Prussian Navy
			Bg:          gfx.RGB(37, 64, 92),
			CoverFrom:   gfx.RGB(37, 64, 92),
			CoverTo:     gfx.RGB(23, 42, 62),
			AmbientC1:   gfx.RGB(37, 64, 92),
			AmbientC2:   gfx.RGB(107, 140, 174),
			TitleColor:  gfx.RGB(244, 241, 234),
			AuthorColor: gfx.RGB(194, 209, 224),
			LineColor:   gfx.RGB(122, 154, 188),
			PillBg:      gfx.RGBA(0, 0, 0, 0.24),
			PillFg:      gfx.RGB(220, 232, 244),
			ArtworkKind: 0,
		},
		{ // 模式语言 · Terracotta Linen
			Bg:          gfx.RGB(158, 82, 63),
			CoverFrom:   gfx.RGB(158, 82, 63),
			CoverTo:     gfx.RGB(115, 55, 40),
			AmbientC1:   gfx.RGB(158, 82, 63),
			AmbientC2:   gfx.RGB(200, 149, 126),
			TitleColor:  gfx.RGB(250, 246, 240),
			AuthorColor: gfx.RGB(234, 207, 195),
			LineColor:   gfx.RGB(214, 166, 144),
			PillBg:      gfx.RGBA(0, 0, 0, 0.22),
			PillFg:      gfx.RGB(246, 222, 210),
			ArtworkKind: 1,
		},
		{ // 科学革命的结构 · Deep Forest Sage
			Bg:          gfx.RGB(49, 84, 71),
			CoverFrom:   gfx.RGB(49, 84, 71),
			CoverTo:     gfx.RGB(31, 56, 47),
			AmbientC1:   gfx.RGB(49, 84, 71),
			AmbientC2:   gfx.RGB(124, 161, 146),
			TitleColor:  gfx.RGB(243, 245, 241),
			AuthorColor: gfx.RGB(194, 216, 207),
			LineColor:   gfx.RGB(134, 174, 158),
			PillBg:      gfx.RGBA(0, 0, 0, 0.24),
			PillFg:      gfx.RGB(208, 228, 219),
			ArtworkKind: 2,
		},
		{ // 扫描件 · Warm Umber Parchment
			Bg:          gfx.RGB(58, 54, 50),
			CoverFrom:   gfx.RGB(58, 54, 50),
			CoverTo:     gfx.RGB(35, 32, 29),
			AmbientC1:   gfx.RGB(92, 82, 70),
			AmbientC2:   gfx.RGB(168, 148, 118),
			TitleColor:  gfx.RGB(229, 213, 181),
			AuthorColor: gfx.RGB(204, 188, 160),
			LineColor:   gfx.RGB(178, 158, 126),
			PillBg:      gfx.RGBA(255, 255, 255, 0.10),
			PillFg:      gfx.RGB(229, 213, 181),
			ArtworkKind: 3,
		},
		{ // 建筑的复杂性 · Slate Mist
			Bg:          gfx.RGB(110, 116, 124),
			CoverFrom:   gfx.RGB(110, 116, 124),
			CoverTo:     gfx.RGB(74, 79, 86),
			AmbientC1:   gfx.RGB(110, 116, 124),
			AmbientC2:   gfx.RGB(162, 169, 178),
			TitleColor:  gfx.RGB(245, 246, 247),
			AuthorColor: gfx.RGB(208, 212, 218),
			LineColor:   gfx.RGB(186, 193, 202),
			PillBg:      gfx.RGBA(0, 0, 0, 0.22),
			PillFg:      gfx.RGB(228, 232, 236),
			ArtworkKind: 4,
		},
		{ // 系统之美 · Warm Cream Linen
			Bg:          gfx.RGB(223, 217, 204),
			CoverFrom:   gfx.RGB(223, 217, 204),
			CoverTo:     gfx.RGB(203, 195, 178),
			AmbientC1:   gfx.RGB(156, 146, 126),
			AmbientC2:   gfx.RGB(197, 188, 174),
			TitleColor:  gfx.RGB(36, 34, 30),
			AuthorColor: gfx.RGB(94, 89, 80),
			LineColor:   gfx.RGB(108, 100, 86),
			PillBg:      gfx.RGBA(36, 34, 30, 0.10),
			PillFg:      gfx.RGB(58, 54, 48),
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
