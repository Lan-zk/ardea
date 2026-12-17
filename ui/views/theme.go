package views

import (
	"hash/fnv"
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// Tokens holds Ardea's Codex/Orca-inspired semantic palette and spacing tokens
// matching docs/design/ardea-workbench-b.html.
type Tokens struct {
	Dark       bool
	Bg         gfx.Color
	Rail       gfx.Color
	Surface    gfx.Color
	Card       gfx.Color
	CardAlt    gfx.Color
	Active     gfx.Color
	Border     gfx.Color
	BorderSub  gfx.Color
	Hover      gfx.Color
	Text       gfx.Color
	TextMuted  gfx.Color
	TextFaint  gfx.Color
	Accent     gfx.Color
	AccentFg   gfx.Color
	AccentSoft gfx.Color
	AccentText gfx.Color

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

	Gap      float32
	Pad      float32
	Radius   float32
	FontSize float32
}

// LightTokens returns the crisp light tokens matching ardea-workbench-b.html.
func LightTokens(density string, fontSize float32) Tokens {
	if fontSize <= 0 {
		fontSize = 13.5
	}
	gap, pad := float32(8), float32(12)
	if density == "compact" {
		gap, pad = 6, 8
	}
	return Tokens{
		Dark:       false,
		Bg:         gfx.RGB(255, 255, 255),
		Rail:       gfx.RGB(247, 247, 248),
		Surface:    gfx.RGB(255, 255, 255),
		Card:       gfx.RGB(255, 255, 255),
		CardAlt:    gfx.RGB(247, 247, 248),
		Active:     gfx.RGB(232, 232, 236),
		Border:     gfx.RGB(230, 230, 233),
		BorderSub:  gfx.RGB(237, 237, 240),
		Hover:      gfx.RGB(240, 240, 243),
		Text:       gfx.RGB(20, 20, 23),
		TextMuted:  gfx.RGB(108, 109, 118),
		TextFaint:  gfx.RGB(151, 152, 161),
		Accent:     gfx.RGB(41, 93, 102),
		AccentFg:   gfx.RGB(255, 255, 255),
		AccentSoft: gfx.RGB(234, 241, 242),
		AccentText: gfx.RGB(41, 93, 102),

		DirectBg: gfx.RGB(243, 248, 246),
		DirectFg: gfx.RGB(43, 107, 92),
		SynthBg:  gfx.RGB(243, 246, 250),
		SynthFg:  gfx.RGB(54, 89, 115),
		GapBg:    gfx.RGB(252, 247, 238),
		GapFg:    gfx.RGB(155, 98, 25),
		WarnBg:   gfx.RGB(253, 245, 230),
		WarnFg:   gfx.RGB(168, 98, 16),
		DangerBg: gfx.RGB(253, 240, 240),
		DangerFg: gfx.RGB(192, 57, 57),

		Green:      gfx.RGB(43, 107, 92),
		GreenSoft:  gfx.RGB(234, 245, 241),
		Amber:      gfx.RGB(168, 98, 16),
		AmberSoft:  gfx.RGB(253, 245, 230),
		Blue:       gfx.RGB(54, 89, 115),
		BlueSoft:   gfx.RGB(243, 246, 250),
		Red:        gfx.RGB(192, 57, 57),
		RedSoft:    gfx.RGB(253, 240, 240),
		Purple:     gfx.RGB(109, 40, 217),
		PurpleSoft: gfx.RGB(242, 236, 254),

		Gap:      gap,
		Pad:      pad,
		Radius:   8,
		FontSize: fontSize,
	}
}

// DarkTokens returns the Charcoal Ink dark tokens matching ardea-workbench-b.html.
func DarkTokens(density string, fontSize float32) Tokens {
	if fontSize <= 0 {
		fontSize = 13.5
	}
	gap, pad := float32(8), float32(12)
	if density == "compact" {
		gap, pad = 6, 8
	}
	return Tokens{
		Dark:       true,
		Bg:         gfx.RGB(17, 18, 21),
		Rail:       gfx.RGB(22, 23, 27),
		Surface:    gfx.RGB(17, 18, 21),
		Card:       gfx.RGB(22, 23, 27),
		CardAlt:    gfx.RGB(30, 32, 38),
		Active:     gfx.RGB(37, 40, 48),
		Border:     gfx.RGB(37, 39, 48),
		BorderSub:  gfx.RGB(31, 33, 41),
		Hover:      gfx.RGB(30, 32, 38),
		Text:       gfx.RGB(236, 236, 240),
		TextMuted:  gfx.RGB(140, 142, 153),
		TextFaint:  gfx.RGB(93, 95, 106),
		Accent:     gfx.RGB(92, 179, 167),
		AccentFg:   gfx.RGB(11, 22, 21),
		AccentSoft: gfx.RGB(26, 45, 44),
		AccentText: gfx.RGB(92, 179, 167),

		DirectBg: gfx.RGB(20, 33, 30),
		DirectFg: gfx.RGB(100, 191, 168),
		SynthBg:  gfx.RGB(22, 29, 38),
		SynthFg:  gfx.RGB(120, 169, 204),
		GapBg:    gfx.RGB(35, 29, 20),
		GapFg:    gfx.RGB(217, 155, 74),
		WarnBg:   gfx.RGB(40, 32, 19),
		WarnFg:   gfx.RGB(224, 163, 77),
		DangerBg: gfx.RGB(40, 23, 24),
		DangerFg: gfx.RGB(229, 107, 107),

		Green:      gfx.RGB(100, 191, 168),
		GreenSoft:  gfx.RGB(20, 33, 30),
		Amber:      gfx.RGB(224, 163, 77),
		AmberSoft:  gfx.RGB(40, 32, 19),
		Blue:       gfx.RGB(120, 169, 204),
		BlueSoft:   gfx.RGB(22, 29, 38),
		Red:        gfx.RGB(229, 107, 107),
		RedSoft:    gfx.RGB(40, 23, 24),
		Purple:     gfx.RGB(192, 132, 252),
		PurpleSoft: gfx.RGB(49, 33, 72),

		Gap:      gap,
		Pad:      pad,
		Radius:   8,
		FontSize: fontSize,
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
	th.Muted = tok.Rail
	th.MutedForeground = tok.TextMuted
	th.Border = tok.Border
	th.Hover = tok.Hover
	th.Input = tok.Surface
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
		{ // Deep Teal + Brass Gold
			Bg:          gfx.RGB(34, 64, 74),
			TitleColor:  gfx.RGB(246, 244, 238),
			AuthorColor: gfx.RGB(185, 204, 208),
			LineColor:   gfx.RGB(197, 162, 103),
			PillBg:      gfx.RGB(20, 38, 44),
			PillFg:      gfx.RGB(197, 162, 103),
			ArtworkKind: 0,
		},
		{ // Deep Plum + Dusty Rose
			Bg:          gfx.RGB(59, 40, 53),
			TitleColor:  gfx.RGB(248, 243, 246),
			AuthorColor: gfx.RGB(205, 184, 196),
			LineColor:   gfx.RGB(200, 155, 150),
			PillBg:      gfx.RGB(38, 24, 34),
			PillFg:      gfx.RGB(218, 178, 172),
			ArtworkKind: 1,
		},
		{ // Deep Forest + Sage Gold
			Bg:          gfx.RGB(38, 59, 47),
			TitleColor:  gfx.RGB(244, 247, 242),
			AuthorColor: gfx.RGB(186, 203, 190),
			LineColor:   gfx.RGB(182, 185, 143),
			PillBg:      gfx.RGB(24, 38, 30),
			PillFg:      gfx.RGB(182, 185, 143),
			ArtworkKind: 2,
		},
		{ // Deep Slate + Warm Ochre
			Bg:          gfx.RGB(36, 43, 53),
			TitleColor:  gfx.RGB(243, 245, 248),
			AuthorColor: gfx.RGB(182, 190, 204),
			LineColor:   gfx.RGB(196, 155, 99),
			PillBg:      gfx.RGB(22, 27, 34),
			PillFg:      gfx.RGB(196, 155, 99),
			ArtworkKind: 3,
		},
		{ // Warm Paper Cream + Slate Ink
			Bg:          gfx.RGB(233, 228, 216),
			TitleColor:  gfx.RGB(36, 42, 46),
			AuthorColor: gfx.RGB(108, 112, 114),
			LineColor:   gfx.RGB(46, 58, 64),
			PillBg:      gfx.RGB(214, 208, 195),
			PillFg:      gfx.RGB(46, 58, 64),
			ArtworkKind: 4,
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
	default:
		return tok.AccentSoft, tok.AccentText
	}
}
