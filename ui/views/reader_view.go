package views

import (
	"fmt"
	"strings"

	v "github.com/vivaui/viva/ui"
)

// ReaderChapter represents one chapter/section entry in the Reader left sidebar.
type ReaderChapter struct {
	SectionID string
	Title     string
	Order     int
}

// ReaderViewState holds state for the clean 2-column Original Source Reader.
type ReaderViewState struct {
	BookID       string
	BookTitle    string
	SectionID    string
	SectionTitle string
	Window       int
	Highlight    string
	Chapters     []ReaderChapter
	Passages     []string
	ListState    v.ListState
}

// ReaderActions wires Reader interactions to the app controller.
type ReaderActions struct {
	OnSelectChapter   func(sectionID string)
	OnWindowChange    func(delta int)
	OnBackToLibrary   func()
	OnToggleInspector func()
}

// RenderReader renders the seamless chapter sidebar + passage stream.
func RenderReader(c v.C, tok Tokens, st *ReaderViewState, act ReaderActions) {
	if st.Window <= 0 {
		st.Window = 2
	}

	v.Row(c).Grow(1).FillHeight().Children(func() {
		v.Column(c).Width(224).Shrink(0).Background(tok.Bg).Pad(12).Gap(8).FillHeight().Children(func() {
			v.Row(c).Items(v.Center).Children(func() {
				v.Text(c, "目录").FontSize(13).Bold().Color(tok.Text).Grow(1)
				if v.Button(c, "书架").Small().Ghost().Clicked() && act.OnBackToLibrary != nil {
					act.OnBackToLibrary()
				}
			})
			v.Text(c, TruncateLabel(orDefault(st.BookTitle, "未选择书籍"), 24)).FontSize(12).Bold().Color(tok.TextMuted)
			v.Row(c).Height(1).FillWidth().Background(tok.BorderSub)
			v.Scroll(c).Grow(1).Children(func() {
				v.Column(c).Gap(2).Children(func() {
					if len(st.Chapters) == 0 {
						v.Text(c, "暂无章节目录").FontSize(12).Color(tok.TextMuted)
						return
					}
					for i, ch := range st.Chapters {
						item := ch
						selected := item.SectionID == st.SectionID
						bg, fg := tok.Bg, tok.TextMuted
						if selected {
							bg, fg = tok.Active, tok.Text
						}
						chCtx := c.KeyInt(i)
						row := v.Row(chCtx).Background(bg).Radius(6).PadX(8).PadY(6).Hit(v.ID(chCtx), item.SectionID).Children(func() {
							t := v.Text(c, TruncateLabel(orDefault(item.Title, item.SectionID), 22)).FontSize(12).Color(fg)
							if selected {
								t.Bold()
							}
						})
						if row.Clicked() && act.OnSelectChapter != nil {
							act.OnSelectChapter(item.SectionID)
						}
					}
				})
			})
		})

		v.Row(c).Width(1).FillHeight().Background(tok.Border)

		v.Column(c).Background(tok.Bg).PadX(28).PadY(20).Gap(12).Grow(1).FillHeight().Children(func() {
			v.Row(c).Gap(6).Items(v.Center).Children(func() {
				v.Column(c).Gap(2).Grow(1).Children(func() {
					v.Text(c, TruncateLabel(orDefault(st.BookTitle, "原典精读器"), 36)).FontSize(18).Bold().Color(tok.Text)
					v.Text(c, TruncateLabel(orDefault(st.SectionTitle, st.SectionID), 48)).FontSize(12).Color(tok.TextMuted)
				})
				if v.Button(c, "窗口 -").Small().Ghost().Clicked() && act.OnWindowChange != nil {
					act.OnWindowChange(-1)
				}
				Pill(c, fmt.Sprintf("±%d 段", st.Window), tok.CardAlt, tok.TextMuted)
				if v.Button(c, "窗口 +").Small().Ghost().Clicked() && act.OnWindowChange != nil {
					act.OnWindowChange(1)
				}
				if v.Button(c, "反链 / 批注").Small().Outline().Clicked() && act.OnToggleInspector != nil {
					act.OnToggleInspector()
				}
			})

			v.Row(c).Height(1).FillWidth().Background(tok.BorderSub)

			if len(st.Passages) == 0 {
				v.Column(c).Background(tok.CardAlt).Border(1, tok.Border).Radius(8).Pad(20).Grow(1).Children(func() {
					v.Wrap(c, "请从「书库」选择一本书，或从 Wiki 点击任意 [^n] 引文跳转至此精读原典上下文。").FontSize(13).Color(tok.TextMuted)
				})
				return
			}

			v.List(c, &st.ListState, len(st.Passages), func(r v.ListRow) {
				text := st.Passages[r.Index]
				bg, bd := tok.Card, tok.BorderSub
				if st.Highlight != "" && strings.Contains(text, st.Highlight) {
					bg, bd = tok.WarnBg, tok.WarnFg
				}
				r.Element.Background(bg).Border(1, bd).Radius(8).PadX(18).PadY(13).MarginBottom(8)
				v.Wrap(r.C, text).FontSize(14).Color(tok.Text).Grow(1)
			}).Grow(1)
		})
	})
}
