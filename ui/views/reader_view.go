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

// RenderReader renders the clean chapter sidebar + passage stream.
func RenderReader(c v.C, tok Tokens, st *ReaderViewState, act ReaderActions) {
	if st.Window <= 0 {
		st.Window = 2
	}

	v.Row(c).Gap(12).Pad(14).Grow(1).Children(func() {
		v.Column(c).Width(220).Background(tok.Surface).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(10).PadY(12).Gap(6).FillHeight().Children(func() {
			v.Row(c).Items(v.Center).Children(func() {
				v.Text(c, "目录").FontSize(13).Bold().Color(tok.Text).Grow(1)
				if v.Button(c, "书架").Small().Ghost().Clicked() && act.OnBackToLibrary != nil {
					act.OnBackToLibrary()
				}
			})
			v.Text(c, TruncateLabel(orDefault(st.BookTitle, "未选择书籍"), 24)).FontSize(12).Bold().Color(tok.TextMuted)
			v.Divider(c)
			v.Scroll(c).Grow(1).Children(func() {
				v.Column(c).Gap(4).Children(func() {
					if len(st.Chapters) == 0 {
						v.Text(c, "暂无章节目录").FontSize(12).Color(tok.TextMuted)
						return
					}
					for i, ch := range st.Chapters {
						item := ch
						btn := v.Button(c.KeyInt(i), TruncateLabel(orDefault(item.Title, item.SectionID), 22)).Small()
						if item.SectionID == st.SectionID {
							btn = btn.Secondary()
						} else {
							btn = btn.Ghost()
						}
						if btn.Clicked() && act.OnSelectChapter != nil {
							act.OnSelectChapter(item.SectionID)
						}
					}
				})
			})
		})

		v.Column(c).Background(tok.Surface).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(20).PadY(16).Gap(10).Grow(1).FillHeight().Children(func() {
			v.Row(c).Gap(6).Items(v.Center).Children(func() {
				v.Column(c).Gap(2).Grow(1).Children(func() {
					v.Text(c, TruncateLabel(orDefault(st.BookTitle, "原典精读器"), 36)).FontSize(16).Bold().Color(tok.Text)
					v.Text(c, TruncateLabel(orDefault(st.SectionTitle, st.SectionID), 48)).FontSize(12).Color(tok.TextMuted)
				})
				if v.Button(c, "窗口 -").Small().Ghost().Clicked() && act.OnWindowChange != nil {
					act.OnWindowChange(-1)
				}
				Pill(c, fmt.Sprintf("±%d 段", st.Window), tok.CardAlt, tok.TextMuted)
				if v.Button(c, "窗口 +").Small().Ghost().Clicked() && act.OnWindowChange != nil {
					act.OnWindowChange(1)
				}
				if v.Button(c, "反链 / 批注").Small().Secondary().Clicked() && act.OnToggleInspector != nil {
					act.OnToggleInspector()
				}
			})

			v.Divider(c)

			if len(st.Passages) == 0 {
				v.Column(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).Pad(20).Grow(1).Children(func() {
					v.Wrap(c, "请从「书库」选择一本书，或从 Wiki 点击任意 [^n] 引文跳转至此精读原典上下文。").FontSize(13).Color(tok.TextMuted)
				})
				return
			}

			v.List(c, &st.ListState, len(st.Passages), func(r v.ListRow) {
				text := st.Passages[r.Index]
				bg, bd := tok.Card, tok.BorderSub
				if st.Highlight != "" && strings.Contains(text, st.Highlight) {
					bg, bd = tok.AccentSoft, tok.Accent
				}
				r.Element.Background(bg).Border(1, bd).Radius(tok.Radius).PadX(16).PadY(12).MarginBottom(6)
				v.Wrap(r.C, text).FontSize(14).Color(tok.Text).Grow(1)
			}).Grow(1)
		})
	})
}
