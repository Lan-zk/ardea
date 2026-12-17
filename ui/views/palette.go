package views

import (
	"strings"

	v "github.com/vivaui/viva/ui"
)

// PaletteItem represents a quick-jump command, view, book, Wiki page, or output in ⌘K.
type PaletteItem struct {
	Kind     string // "view" | "book" | "wiki" | "output" | "action"
	ID       string
	Title    string
	Subtitle string
}

// PaletteState holds Command Palette state.
type PaletteState struct {
	Open     bool
	Query    string
	Results  []PaletteItem
	Selected int
}

// RenderPalette renders the modal-like Command Palette overlay when Open is true.
func RenderPalette(c v.C, tok Tokens, st *PaletteState, onPick func(PaletteItem), onClose func()) {
	filtered := FilterPalette(st.Results, st.Query)
	if st.Selected >= len(filtered) {
		st.Selected = 0
	}

	v.Column(c).Background(tok.Bg.WithAlpha(0.72)).Grow(1).Fill().Children(func() {
		v.Spacer(c).Height(64)
		v.Row(c).Children(func() {
			v.Spacer(c)
			v.Column(c).Width(560).Background(tok.Surface).Border(1, tok.Border).Radius(tok.Radius).PadX(16).PadY(14).Gap(8).Children(func() {
				v.Row(c).Items(v.Center).Children(func() {
					v.Text(c, "命令面板 (⌘K)").FontSize(13).Bold().Color(tok.Text).Grow(1)
					if v.Button(c, "Esc 关闭").Small().Ghost().Clicked() && onClose != nil {
						onClose()
					}
				})
				v.TextField(c, &st.Query, "", "搜索视图、书目、Wiki 条目、产出或操作...")
				v.Column(c).Gap(4).Children(func() {
					maxShow := len(filtered)
					if maxShow > 10 {
						maxShow = 10
					}
					if maxShow == 0 {
						v.Text(c, "没有匹配的命令、书籍、Wiki 或产出。").FontSize(12).Color(tok.TextMuted)
						return
					}
					for i := 0; i < maxShow; i++ {
						item := filtered[i]
						bg, bd := tok.Card, tok.BorderSub
						if i == st.Selected {
							bg, bd = tok.AccentSoft, tok.Accent
						}
						rowCtx := c.KeyInt(i)
						row := v.Row(rowCtx).Background(bg).Border(1, bd).Radius(6).PadX(10).PadY(8).Gap(8).Items(v.Center).Hit(v.ID(rowCtx), item.ID).Children(func() {
							Pill(c, paletteKindLabel(item.Kind), tok.CardAlt, tok.TextMuted)
							v.Text(c, TruncateLabel(item.Title, 32)).FontSize(13).Bold().Color(tok.Text).Grow(1)
							v.Text(c, TruncateLabel(item.Subtitle, 20)).FontSize(11).Color(tok.TextFaint)
						})
						if row.Clicked() && onPick != nil {
							onPick(item)
						}
					}
				})
			})
			v.Spacer(c)
		})
		v.Spacer(c)
	})
}

// FilterPalette filters PaletteItems by query string.
func FilterPalette(items []PaletteItem, q string) []PaletteItem {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return items
	}
	var out []PaletteItem
	for _, it := range items {
		if strings.Contains(strings.ToLower(it.Title), q) ||
			strings.Contains(strings.ToLower(it.Subtitle), q) ||
			strings.Contains(strings.ToLower(it.Kind), q) {
			out = append(out, it)
		}
	}
	return out
}

func paletteKindLabel(kind string) string {
	switch kind {
	case "book":
		return "书籍"
	case "wiki":
		return "Wiki"
	case "output":
		return "产出"
	case "action":
		return "操作"
	default:
		return "视图"
	}
}
