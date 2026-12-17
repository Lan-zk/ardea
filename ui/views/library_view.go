package views

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// BookCard summarizes one book in the active library for the Shelf Grid or List view.
type BookCard struct {
	ID        string
	Title     string
	Author    string
	Format    string
	Lang      string
	Sections  int
	WikiCount int
	Indexed   bool
}

// LibraryViewState holds UI state for the Library Shelf view.
type LibraryViewState struct {
	LibraryName    string
	LibraryDir     string
	ViewMode       string // "shelf" | "list"
	Query          string
	SelectedBookID string
	Books          []BookCard
	ShowNewLib     bool
	NewLibName     string
	NewLibDir      string
}

// LibraryActions wires Library view interactions to the app controller.
type LibraryActions struct {
	OnImport     func()
	OnOpenDir    func()
	OnReadBook   func(bookID string)
	OnAskBook    func(bookID string)
	OnToggleView func(mode string)
	OnSelectBook func(bookID string)
	OnToggleNew  func()
	OnCreateLib  func(name, dir string)
}

// RenderLibrary renders the Book-Cover Shelf Grid / List view and import controls.
func RenderLibrary(c v.C, tok Tokens, st *LibraryViewState, act LibraryActions) {
	if st.ViewMode == "" {
		st.ViewMode = "shelf"
	}
	filtered := filterBooks(st.Books, st.Query)

	v.Column(c).Gap(tok.Gap).Pad(16).Grow(1).Children(func() {
		v.Row(c).Gap(12).Items(v.Center).Children(func() {
			v.Column(c).Gap(2).Grow(1).Children(func() {
				v.Row(c).Gap(8).Items(v.Center).Children(func() {
					v.Text(c, TruncateLabel(orDefault(st.LibraryName, "当前书库"), 28)).FontSize(18).Bold().Color(tok.Text)
					Pill(c, fmt.Sprintf("%d 本书", len(st.Books)), tok.CardAlt, tok.TextMuted)
				})
				v.Text(c, TruncateLabel(st.LibraryDir, 68)).FontSize(11).Color(tok.TextFaint)
			})
			v.Row(c).Gap(6).Items(v.Center).Children(func() {
				if modeBtn(c, "书架", st.ViewMode == "shelf") && act.OnToggleView != nil {
					act.OnToggleView("shelf")
				}
				if modeBtn(c, "列表", st.ViewMode == "list") && act.OnToggleView != nil {
					act.OnToggleView("list")
				}
				if v.Button(c, "新建书库").Small().Ghost().Clicked() && act.OnToggleNew != nil {
					act.OnToggleNew()
				}
				if v.Button(c, "切换目录").Small().Ghost().Clicked() && act.OnOpenDir != nil {
					act.OnOpenDir()
				}
				if v.Button(c, "导入电子书").Small().Clicked() && act.OnImport != nil {
					act.OnImport()
				}
			})
		})

		if st.ShowNewLib {
			v.Column(c).Background(tok.Surface).Border(1, tok.Border).Radius(tok.Radius).PadX(14).PadY(12).Gap(8).Children(func() {
				v.Text(c, "新建个人书库").FontSize(13).Bold().Color(tok.Text)
				v.Row(c).Gap(8).Items(v.Center).Children(func() {
					v.TextField(c, &st.NewLibName, "", "书库名称（如：哲学与科学史）").Grow(1)
					v.TextField(c, &st.NewLibDir, "", "目录路径（留空则自动选择）").Grow(1)
					if v.Button(c, "创建并切换").Small().Clicked() && act.OnCreateLib != nil {
						act.OnCreateLib(st.NewLibName, st.NewLibDir)
					}
					if v.Button(c, "取消").Small().Ghost().Clicked() && act.OnToggleNew != nil {
						act.OnToggleNew()
					}
				})
			})
		}

		v.Row(c).Gap(12).Items(v.Center).Children(func() {
			v.TextField(c, &st.Query, "", "筛选书名、作者或格式 (EPUB / PDF / Markdown)...").Grow(1)
			v.Text(c, "提示：也可直接将电子书拖入窗口导入").FontSize(11).Color(tok.TextFaint)
		})

		if len(filtered) == 0 {
			emptyMsg := "书库中还没有书籍，点击右上角「导入电子书」或将 EPUB / PDF / Markdown 拖入窗口。"
			if len(st.Books) > 0 {
				emptyMsg = "没有匹配当前筛选条件的书籍。"
			}
			v.Column(c).Background(tok.Surface).Border(1, tok.Border).Radius(tok.Radius).Pad(24).Gap(10).Grow(1).Children(func() {
				v.Text(c, "空书架").FontSize(15).Bold().Color(tok.Text)
				v.Wrap(c, emptyMsg).FontSize(12).Color(tok.TextMuted)
				v.Row(c).Gap(8).Children(func() {
					if v.Button(c, "导入电子书").Clicked() && act.OnImport != nil {
						act.OnImport()
					}
					if v.Button(c, "打开已有书库目录").Ghost().Clicked() && act.OnOpenDir != nil {
						act.OnOpenDir()
					}
				})
			})
			return
		}

		if st.ViewMode == "list" {
			v.Scroll(c).Grow(1).Children(func() {
				v.Column(c).Gap(6).Children(func() {
					for i, b := range filtered {
						book := b
						coverBg, coverAccent := BookCoverColor(book.ID)
						idxLabel, idxBg, idxFg := "待索引", tok.AmberSoft, tok.Amber
						if book.Indexed {
							idxLabel, idxBg, idxFg = "已索引", tok.GreenSoft, tok.Green
						}
						v.Row(c.KeyInt(i)).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(12).PadY(10).Gap(10).Items(v.Center).Children(func() {
							v.Row(c).Background(coverBg).Radius(4).PadX(8).PadY(6).Children(func() {
								v.Text(c, strings.ToUpper(orDefault(book.Format, "TXT"))).FontSize(10).Bold().Color(coverAccent)
							})
							v.Column(c).Gap(2).Grow(1).Children(func() {
								v.Text(c, TruncateLabel(book.Title, 42)).FontSize(13).Bold().Color(tok.Text)
								v.Text(c, TruncateLabel(orDefault(book.Author, "未知作者"), 28)+" · "+fmt.Sprintf("%d 章节", book.Sections)).FontSize(11).Color(tok.TextMuted)
							})
							Pill(c, idxLabel, idxBg, idxFg)
							if v.Button(c, "精读").Small().Ghost().Clicked() && act.OnReadBook != nil {
								act.OnReadBook(book.ID)
							}
							if v.Button(c, "提问").Small().Secondary().Clicked() && act.OnAskBook != nil {
								act.OnAskBook(book.ID)
							}
						})
					}
				})
			})
			return
		}

		v.Scroll(c).Grow(1).Children(func() {
			v.Grid(c, 220).Gap(12).Children(func() {
				for i, b := range filtered {
					book := b
					coverBg, coverAccent := BookCoverColor(book.ID)
					selectedBorder := tok.BorderSub
					if st.SelectedBookID == book.ID {
						selectedBorder = tok.Accent
					}
					idxLabel, idxBg, idxFg := "待索引", tok.AmberSoft, tok.Amber
					if book.Indexed {
						idxLabel, idxBg, idxFg = "已索引", tok.GreenSoft, tok.Green
					}
					v.Column(c.KeyInt(i)).Background(tok.Card).Border(1, selectedBorder).Radius(tok.Radius).Pad(10).Gap(8).Children(func() {
						v.Column(c).Background(coverBg).Radius(6).Pad(12).Gap(6).Height(132).Children(func() {
							v.Row(c).Items(v.Center).Children(func() {
								Pill(c, strings.ToUpper(orDefault(book.Format, "BOOK")), gfx.RGB(255, 255, 255).WithAlpha(0.16), coverAccent)
								v.Spacer(c)
								Pill(c, idxLabel, idxBg, idxFg)
							})
							v.Spacer(c)
							v.Wrap(c, TruncateLabel(book.Title, 24)).FontSize(14).Bold().Color(gfx.RGB(250, 248, 243))
							v.Text(c, TruncateLabel(orDefault(book.Author, "未知作者"), 20)).FontSize(11).Color(coverAccent)
						})
						v.Row(c).Items(v.Center).Children(func() {
							v.Text(c, fmt.Sprintf("%d 章节 · %d 关联", book.Sections, book.WikiCount)).FontSize(11).Color(tok.TextMuted)
							v.Spacer(c)
						})
						v.Row(c).Gap(6).Children(func() {
							if v.Button(c, "精读原典").Small().Secondary().Grow(1).Clicked() && act.OnReadBook != nil {
								act.OnReadBook(book.ID)
							}
							if v.Button(c, "提问").Small().Ghost().Clicked() && act.OnAskBook != nil {
								act.OnAskBook(book.ID)
							}
						})
					})
				}
			})
		})
	})
}

func modeBtn(c v.C, label string, active bool) bool {
	b := v.Button(c, label).Small()
	if active {
		b = b.Secondary()
	} else {
		b = b.Ghost()
	}
	return b.Clicked()
}

func filterBooks(books []BookCard, q string) []BookCard {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return books
	}
	var out []BookCard
	for _, b := range books {
		if strings.Contains(strings.ToLower(b.Title), q) ||
			strings.Contains(strings.ToLower(b.Author), q) ||
			strings.Contains(strings.ToLower(b.Format), q) {
			out = append(out, b)
		}
	}
	return out
}

func orDefault(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}
