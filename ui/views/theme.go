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

	Gap         float32
	Pad         float32
	Radius      float32
	FontSize    float32
	ReadingFace gfx.FontFace
	MonoFace    gfx.MonoFace
}

// LightTokens returns the Heron Parchment light tokens for the Heron Study design system.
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
		Bg:         gfx.RGB(252, 251, 248),
		Rail:       gfx.RGB(244, 241, 234),
		Surface:    gfx.RGB(255, 255, 255),
		Card:       gfx.RGB(255, 255, 255),
		CardAlt:    gfx.RGB(241, 237, 228),
		Active:     gfx.RGB(228, 223, 212),
		Border:     gfx.RGB(227, 222, 211),
		BorderSub:  gfx.RGB(236, 232, 223),
		Hover:      gfx.RGB(235, 230, 219),
		Text:       gfx.RGB(27, 35, 39),
		TextMuted:  gfx.RGB(90, 101, 107),
		TextFaint:  gfx.RGB(134, 144, 150),
		Accent:     gfx.RGB(51, 88, 104),
		AccentFg:   gfx.RGB(255, 255, 255),
		AccentSoft: gfx.RGB(230, 239, 241),
		AccentText: gfx.RGB(39, 72, 87),

		DirectBg: gfx.RGB(237, 245, 242),
		DirectFg: gfx.RGB(47, 110, 97),
		SynthBg:  gfx.RGB(238, 243, 248),
		SynthFg:  gfx.RGB(55, 91, 120),
		GapBg:    gfx.RGB(251, 243, 228),
		GapFg:    gfx.RGB(158, 99, 25),
		WarnBg:   gfx.RGB(251, 243, 228),
		WarnFg:   gfx.RGB(158, 99, 25),
		DangerBg: gfx.RGB(252, 238, 238),
		DangerFg: gfx.RGB(185, 59, 59),

		Green:      gfx.RGB(47, 110, 97),
		GreenSoft:  gfx.RGB(237, 245, 242),
		Amber:      gfx.RGB(158, 99, 25),
		AmberSoft:  gfx.RGB(251, 243, 228),
		Blue:       gfx.RGB(55, 91, 120),
		BlueSoft:   gfx.RGB(238, 243, 248),
		Red:        gfx.RGB(185, 59, 59),
		RedSoft:    gfx.RGB(252, 238, 238),
		Purple:     gfx.RGB(109, 74, 158),
		PurpleSoft: gfx.RGB(243, 239, 250),

		Gap:      gap,
		Pad:      pad,
		Radius:   8,
		FontSize: fontSize,
	}
}

// DarkTokens returns the Heron Slate Ink dark tokens for the Heron Study design system.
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
		Bg:         gfx.RGB(20, 24, 27),
		Rail:       gfx.RGB(26, 31, 35),
		Surface:    gfx.RGB(30, 36, 41),
		Card:       gfx.RGB(26, 32, 37),
		CardAlt:    gfx.RGB(35, 42, 48),
		Active:     gfx.RGB(46, 56, 64),
		Border:     gfx.RGB(45, 53, 60),
		BorderSub:  gfx.RGB(35, 42, 48),
		Hover:      gfx.RGB(40, 48, 55),
		Text:       gfx.RGB(236, 234, 228),
		TextMuted:  gfx.RGB(155, 165, 172),
		TextFaint:  gfx.RGB(104, 115, 122),
		Accent:     gfx.RGB(107, 169, 159),
		AccentFg:   gfx.RGB(15, 26, 26),
		AccentSoft: gfx.RGB(29, 49, 49),
		AccentText: gfx.RGB(132, 196, 186),

		DirectBg: gfx.RGB(24, 44, 39),
		DirectFg: gfx.RGB(110, 194, 172),
		SynthBg:  gfx.RGB(27, 39, 52),
		SynthFg:  gfx.RGB(124, 176, 214),
		GapBg:    gfx.RGB(51, 40, 26),
		GapFg:    gfx.RGB(223, 162, 85),
		WarnBg:   gfx.RGB(51, 40, 26),
		WarnFg:   gfx.RGB(223, 162, 85),
		DangerBg: gfx.RGB(52, 30, 32),
		DangerFg: gfx.RGB(229, 115, 115),

		Green:      gfx.RGB(110, 194, 172),
		GreenSoft:  gfx.RGB(24, 44, 39),
		Amber:      gfx.RGB(223, 162, 85),
		AmberSoft:  gfx.RGB(51, 40, 26),
		Blue:       gfx.RGB(124, 176, 214),
		BlueSoft:   gfx.RGB(27, 39, 52),
		Red:        gfx.RGB(229, 115, 115),
		RedSoft:    gfx.RGB(52, 30, 32),
		Purple:     gfx.RGB(185, 149, 236),
		PurpleSoft: gfx.RGB(41, 33, 58),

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
func Pill(text string, bg, fg gfx.Color) v.Box {
	return v.Row().Background(bg).Radius(999).PadX(8).PadY(3).Items(v.Center).Children(func() {
		v.Text(text).FontSize(11).Color(fg).Bold()
	})
}

// Keycap renders a subtle monospace keyboard shortcut badge.
func Keycap(tok Tokens, text string) v.Box {
	return v.Row().Background(tok.CardAlt).Border(1, tok.Border).Radius(5).PadX(6).PadY(2).Items(v.Center).Children(func() {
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
	cBg, cFg, cBd := tok.AccentSoft, tok.AccentText, tok.Border
	if active {
		cBg, cFg, cBd = tok.WarnBg, tok.WarnFg, tok.WarnFg
	}
	if strings.TrimSpace(label) == "" {
		label = "[^" + TruncateLabel(anchorID, 12) + "]"
	}
	v.Key(key)
	chip := v.Row().Background(cBg).Border(1, cBd).Radius(5).PadX(7).PadY(2).Items(v.Center).Hit(v.ID(), anchorID)
	if strings.TrimSpace(tooltip) != "" {
		chip = chip.Tooltip(tooltip)
	}
	chip.Children(func() {
		v.Text(label).FontSize(11).Bold().Color(cFg)
	})
	return chip.Clicked()
}

// StatusDot renders a compact 6px circular status indicator.
func StatusDot(color gfx.Color) v.Box {
	return v.Row().Size(6, 6).Radius(999).Background(color)
}

// EmptyState renders a calm, centered empty-state panel with optional action controls.
func EmptyState(tok Tokens, icon gfx.Icon, title, desc string, actions func()) {
	v.Column().Background(tok.Surface).Border(1, tok.Border).Radius(12).Pad(28).Gap(10).Grow(1).Children(func() {
		v.Row().Gap(8).Items(v.Center).Children(func() {
			v.Icon(icon).Size(18, 18).Color(tok.Accent)
			v.Text(title).FontSize(15).Bold().Color(tok.Text)
		})
		v.Wrap(desc).FontSize(13).Color(tok.TextMuted).MaxWidth(540)
		if actions != nil {
			v.Row().Gap(8).PadTop(4).Children(actions)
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
