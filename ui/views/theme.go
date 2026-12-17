package views

import (
	"hash/fnv"
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// Tokens holds Ardea's Codex/Orca-inspired semantic palette and spacing tokens.
type Tokens struct {
	Dark       bool
	Bg         gfx.Color
	Rail       gfx.Color
	Surface    gfx.Color
	Card       gfx.Color
	CardAlt    gfx.Color
	Border     gfx.Color
	BorderSub  gfx.Color
	Hover      gfx.Color
	Text       gfx.Color
	TextMuted  gfx.Color
	TextFaint  gfx.Color
	Accent     gfx.Color
	AccentSoft gfx.Color
	AccentText gfx.Color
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
	Gap        float32
	Pad        float32
	Radius     float32
	FontSize   float32
}

// LightTokens returns the Warm Paper Editorial light theme tokens.
func LightTokens(density string, fontSize float32) Tokens {
	if fontSize <= 0 {
		fontSize = 13
	}
	gap, pad := float32(8), float32(12)
	if density == "compact" {
		gap, pad = 6, 8
	}
	return Tokens{
		Dark:       false,
		Bg:         gfx.RGB(246, 245, 241),
		Rail:       gfx.RGB(239, 237, 231),
		Surface:    gfx.RGB(252, 251, 248),
		Card:       gfx.RGB(255, 255, 255),
		CardAlt:    gfx.RGB(243, 241, 235),
		Border:     gfx.RGB(219, 215, 206),
		BorderSub:  gfx.RGB(232, 229, 221),
		Hover:      gfx.RGB(235, 232, 224),
		Text:       gfx.RGB(28, 27, 24),
		TextMuted:  gfx.RGB(102, 98, 90),
		TextFaint:  gfx.RGB(145, 140, 130),
		Accent:     gfx.RGB(180, 83, 9),
		AccentSoft: gfx.RGB(252, 241, 228),
		AccentText: gfx.RGB(146, 64, 14),
		Green:      gfx.RGB(21, 128, 61),
		GreenSoft:  gfx.RGB(232, 246, 236),
		Amber:      gfx.RGB(180, 83, 9),
		AmberSoft:  gfx.RGB(254, 243, 222),
		Blue:       gfx.RGB(29, 78, 216),
		BlueSoft:   gfx.RGB(235, 242, 254),
		Red:        gfx.RGB(185, 28, 28),
		RedSoft:    gfx.RGB(253, 236, 236),
		Purple:     gfx.RGB(109, 40, 217),
		PurpleSoft: gfx.RGB(242, 236, 254),
		Gap:        gap,
		Pad:        pad,
		Radius:     8,
		FontSize:   fontSize,
	}
}

// DarkTokens returns the Charcoal Ink dark theme tokens.
func DarkTokens(density string, fontSize float32) Tokens {
	if fontSize <= 0 {
		fontSize = 13
	}
	gap, pad := float32(8), float32(12)
	if density == "compact" {
		gap, pad = 6, 8
	}
	return Tokens{
		Dark:       true,
		Bg:         gfx.RGB(21, 22, 25),
		Rail:       gfx.RGB(27, 29, 33),
		Surface:    gfx.RGB(31, 33, 38),
		Card:       gfx.RGB(36, 39, 45),
		CardAlt:    gfx.RGB(43, 46, 54),
		Border:     gfx.RGB(58, 62, 71),
		BorderSub:  gfx.RGB(46, 49, 57),
		Hover:      gfx.RGB(49, 53, 62),
		Text:       gfx.RGB(237, 235, 230),
		TextMuted:  gfx.RGB(165, 162, 155),
		TextFaint:  gfx.RGB(115, 114, 110),
		Accent:     gfx.RGB(234, 138, 56),
		AccentSoft: gfx.RGB(62, 42, 26),
		AccentText: gfx.RGB(247, 178, 112),
		Green:      gfx.RGB(74, 222, 128),
		GreenSoft:  gfx.RGB(25, 56, 38),
		Amber:      gfx.RGB(251, 191, 36),
		AmberSoft:  gfx.RGB(60, 46, 20),
		Blue:       gfx.RGB(96, 165, 250),
		BlueSoft:   gfx.RGB(28, 45, 72),
		Red:        gfx.RGB(248, 113, 113),
		RedSoft:    gfx.RGB(66, 28, 30),
		Purple:     gfx.RGB(192, 132, 252),
		PurpleSoft: gfx.RGB(49, 33, 72),
		Gap:        gap,
		Pad:        pad,
		Radius:     8,
		FontSize:   fontSize,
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
	th.Card = tok.Card
	th.CardForeground = tok.Text
	th.CardElevated = tok.Surface
	th.Popover = tok.Card
	th.PopoverForeground = tok.Text
	th.Muted = tok.CardAlt
	th.MutedForeground = tok.TextMuted
	th.Border = tok.Border
	th.Hover = tok.Hover
	th.Input = tok.Surface
	th.Primary = tok.Accent
	th.PrimaryForeground = gfx.RGB(255, 255, 255)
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
	ctrlH := float32(30)
	if density == "compact" {
		ctrlH = 26
	}
	return th.WithFontSize(tok.FontSize).WithControlHeight(ctrlH).WithRadius(tok.Radius)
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
func Pill(c v.C, text string, bg, fg gfx.Color) v.Box {
	return v.Row(c).Background(bg).Radius(999).PadX(8).PadY(3).Items(v.Center).Children(func() {
		v.Text(c, text).FontSize(11).Color(fg).Bold()
	})
}

// BookCoverColor returns a deterministic editorial cover background and spine accent for a book ID.
func BookCoverColor(bookID string) (bg, accent gfx.Color) {
	palettes := [][2]gfx.Color{
		{gfx.RGB(44, 62, 80), gfx.RGB(212, 163, 115)},
		{gfx.RGB(74, 53, 49), gfx.RGB(233, 196, 106)},
		{gfx.RGB(45, 79, 67), gfx.RGB(183, 228, 199)},
		{gfx.RGB(69, 58, 94), gfx.RGB(216, 180, 254)},
		{gfx.RGB(108, 52, 40), gfx.RGB(253, 186, 116)},
		{gfx.RGB(36, 72, 94), gfx.RGB(147, 197, 253)},
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(bookID))
	pair := palettes[int(h.Sum32())%len(palettes)]
	return pair[0], pair[1]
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
		return tok.BlueSoft, tok.Blue
	case "person", "author", "figure":
		return tok.PurpleSoft, tok.Purple
	case "place", "location":
		return tok.GreenSoft, tok.Green
	case "event", "timeline":
		return tok.AmberSoft, tok.Amber
	case "claim", "proposition":
		return tok.RedSoft, tok.Red
	default:
		return tok.AccentSoft, tok.AccentText
	}
}
