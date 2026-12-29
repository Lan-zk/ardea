package views

import (
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// PaletteItem represents a quick-jump command, view, book, Wiki page, or output in ⌘K.
type PaletteItem struct {
	Kind     string // "view" | "book" | "wiki" | "output" | "action" | "search"
	ID       string
	Query    string
	Title    string
	Subtitle string
}

// PaletteState holds Command Palette state.
type PaletteState struct {
	Open         bool
	Query        string
	LastQuery    string
	Results      []PaletteItem
	Selected     int
	SearchExpand *bool
}

// RenderPalette renders the modal Command Palette overlay when Open is true.
func RenderPalette(tok Tokens, st *PaletteState, onPick func(PaletteItem), onClose func()) {
	filtered := FilterPalette(st.Results, st.Query)
	if q := strings.TrimSpace(st.Query); q != "" {
		searchItem := PaletteItem{
			Kind:     "search",
			ID:       "fulltext_search",
			Query:    q,
			Title:    "全文发现: " + q,
			Subtitle: "检索原典段落、Wiki、书目与问答",
		}
		filtered = append([]PaletteItem{searchItem}, filtered...)
	}
	// Fast-jump stays the default action when the query matches an existing item;
	// the top "全文发现" row becomes selected automatically when nothing matches.
	if st.LastQuery != st.Query {
		st.LastQuery = st.Query
		if strings.TrimSpace(st.Query) != "" && len(filtered) > 1 {
			st.Selected = 1
		} else {
			st.Selected = 0
		}
	}
	if st.Selected >= len(filtered) {
		st.Selected = 0
	}
	if st.Selected < 0 {
		st.Selected = 0
	}

	title := "命令面板 (" + ShortcutHint(ActionCommandPalette) + ")"
	v.Modal(&st.Open, title, v.ModalSpec{Width: 540}, func() {
		col := v.Column().FillWidth().Gap(10).Children(func() {
			v.Row().Gap(8).Items(v.Center).FillWidth().Children(func() {
				v.TextField(&st.Query, "", "离线词法 + 概念桥接检索书籍、原典与 Wiki...").Grow(1)
				if st.SearchExpand != nil {
					active := *st.SearchExpand
					bg, fg, bd := tok.CardAlt, tok.TextMuted, tok.BorderSub
					if active {
						bg, fg, bd = tok.AccentSoft, tok.AccentText, tok.Accent.WithAlpha(0.35)
					}
					v.Key("palette-expand-toggle")
					chip := Interactive(tok, v.Row().Background(bg).Border(1, bd).Radius(999).PadX(10).PadY(5).Shrink(0).Hit(v.ID(), "有界扩词"))
					chip.Children(func() {
						t := v.Text("有界扩词").FontSize(11.5).Color(fg)
						if active {
							t.Weight(gfx.WeightSemibold)
						}
					})
					if chip.Clicked() {
						*st.SearchExpand = !*st.SearchExpand
					}
				}
			})
			v.Column().Gap(3).Children(func() {
				maxShow := len(filtered)
				if maxShow > 10 {
					maxShow = 10
				}
				if maxShow == 0 {
					v.Text("没有匹配的命令、书籍、Wiki 或产出。").FontSize(12).Color(tok.TextMuted)
					return
				}
				for i := 0; i < maxShow; i++ {
					item := filtered[i]
					bg, bd := tok.CardAlt, tok.BorderSub
					if i == st.Selected {
						bg, bd = tok.AccentSoft, tok.Accent.WithAlpha(0.3)
					}
					v.KeyInt(i)
					hitLabel := item.ID
					if item.Kind == "search" {
						hitLabel = item.Title
					}
					row := Interactive(tok, v.Row().Background(bg).Border(1, bd).Radius(10).PadX(12).PadY(9).Gap(8).Items(v.Center).Hit(v.ID(), hitLabel)).Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.45))).Children(func() {
						Pill(paletteKindLabel(item.Kind), tok.Paper, tok.TextMuted)
						v.Text(TruncateLabel(item.Title, 34)).FontSize(13.5).Weight(gfx.WeightMedium).Color(tok.Text).Grow(1)
						v.Text(TruncateLabel(item.Subtitle, 22)).FontSize(11).Color(tok.TextFaint).Shrink(1)
					})
					if row.Clicked() && onPick != nil {
						onPick(item)
					}
				}
			})
		})
		maxShow := len(filtered)
		if maxShow > 10 {
			maxShow = 10
		}
		if maxShow > 0 {
			if col.Shortcut(0, "down") {
				st.Selected = (st.Selected + 1) % maxShow
			}
			if col.Shortcut(0, "up") {
				st.Selected = (st.Selected - 1 + maxShow) % maxShow
			}
			if col.Shortcut(0, "enter") && onPick != nil {
				onPick(filtered[st.Selected])
			}
		}
	}, func() {
		if v.Button("关闭").Small().Ghost().Clicked() && onClose != nil {
			onClose()
		}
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
	case "thread":
		return "对话"
	case "action":
		return "操作"
	case "search":
		return "全文"
	default:
		return "视图"
	}
}
