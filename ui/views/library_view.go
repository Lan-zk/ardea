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

// RenderLibrary renders the Book-Cover Shelf Grid / List view matching ardea-workbench-b.html.
func RenderLibrary(c v.C, tok Tokens, st *LibraryViewState, act LibraryActions) {
	if st.ViewMode == "" {
		st.ViewMode = "shelf"
	}
	filtered := filterBooks(st.Books, st.Query)

	v.Column(c).Gap(14).PadX(24).PadY(18).Grow(1).Children(func() {
		// Clean prototype dropzone + segmented toggle bar.
		v.Row(c).Background(tok.CardAlt).Border(1, tok.Border).Radius(10).PadX(14).PadY(9).Gap(10).Items(v.Center).Children(func() {
			v.Text(c, "拖入 EPUB / PDF / Markdown 至「"+TruncateLabel(orDefault(st.LibraryName, "当前书库"), 16)+"」").FontSize(12).Color(tok.TextMuted)
			v.TextField(c, &st.Query, "", "筛选书名 / 作者...").Width(190)
			v.Spacer(c)
			if v.Button(c, "导入电子书").Icon(IconUpload).Small().Clicked() && act.OnImport != nil {
				act.OnImport()
			}
			v.Row(c).Background(tok.Active).Radius(7).Pad(2).Gap(2).Children(func() {
				if segBtn(c, tok, "书封网格", st.ViewMode == "shelf") && act.OnToggleView != nil {
					act.OnToggleView("shelf")
				}
				if segBtn(c, tok, "列表", st.ViewMode == "list") && act.OnToggleView != nil {
					act.OnToggleView("list")
				}
			})
			if v.Button(c, "切换").Small().Ghost().Clicked() && act.OnOpenDir != nil {
				act.OnOpenDir()
			}
			if v.Button(c, "+ 新建").Small().Ghost().Clicked() && act.OnToggleNew != nil {
				act.OnToggleNew()
			}
		})

		if st.ShowNewLib {
			v.Row(c).Background(tok.Surface).Border(1, tok.Border).Radius(tok.Radius).PadX(14).PadY(10).Gap(8).Items(v.Center).Children(func() {
				v.Text(c, "新建书库").FontSize(12).Bold().Color(tok.Text)
				v.TextField(c, &st.NewLibName, "", "书库名称（如：哲学与科学史）").Grow(1)
				v.TextField(c, &st.NewLibDir, "", "目录路径（留空则自动选择）").Grow(1)
				if v.Button(c, "创建并切换").Small().Clicked() && act.OnCreateLib != nil {
					act.OnCreateLib(st.NewLibName, st.NewLibDir)
				}
				if v.Button(c, "取消").Small().Ghost().Clicked() && act.OnToggleNew != nil {
					act.OnToggleNew()
				}
			})
		}

		if len(filtered) == 0 {
			emptyMsg := "书库中还没有书籍，点击右上角「导入电子书」或将 EPUB / PDF / Markdown 拖入窗口。"
			if len(st.Books) > 0 {
				emptyMsg = "没有匹配当前筛选条件的书籍。"
			}
			v.Column(c).Background(tok.Surface).Border(1, tok.Border).Radius(10).Pad(28).Gap(10).Grow(1).Children(func() {
				v.Text(c, "空书架").FontSize(15).Bold().Color(tok.Text)
				v.Wrap(c, emptyMsg).FontSize(12.5).Color(tok.TextMuted)
				v.Row(c).Gap(8).Children(func() {
					if v.Button(c, "导入电子书").Icon(IconUpload).Clicked() && act.OnImport != nil {
						act.OnImport()
					}
					if v.Button(c, "打开已有书库目录").Secondary().Clicked() && act.OnOpenDir != nil {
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
						cs := BookCoverStyleFor(book.ID)
						pct := "0%"
						if book.Indexed {
							pct = "100%"
						}
						v.Row(c.KeyInt(i)).Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(12).PadY(10).Gap(12).Items(v.Center).Children(func() {
							v.Row(c).Background(cs.Bg).Radius(5).PadX(8).PadY(5).Children(func() {
								v.Text(c, strings.ToUpper(orDefault(book.Format, "MD"))).FontSize(10).Bold().Color(cs.LineColor)
							})
							v.Column(c).Gap(2).Grow(1).Children(func() {
								v.Text(c, "《"+TruncateLabel(book.Title, 38)+"》").FontSize(13).Bold().Color(tok.Text)
								v.Text(c, TruncateLabel(orDefault(book.Author, "未知作者"), 28)+" · "+fmt.Sprintf("%d 章节 · 索引 %s", book.Sections, pct)).FontSize(11).Color(tok.TextMuted)
							})
							if v.Button(c, "精读").Small().Secondary().Clicked() && act.OnReadBook != nil {
								act.OnReadBook(book.ID)
							}
							if v.Button(c, "提问").Small().Ghost().Clicked() && act.OnAskBook != nil {
								act.OnAskBook(book.ID)
							}
						})
					}
				})
			})
			return
		}

		v.Scroll(c).Grow(1).Children(func() {
			v.Grid(c, 186).Gap(16).Children(func() {
				for i, b := range filtered {
					book := b
					cs := BookCoverStyleByIndex(book.ID, i)
					pctText := "0%"
					pctFrac := float32(0.06)
					if book.Indexed {
						pctText = "100%"
						pctFrac = 1.0
					}
					cardCtx := c.Key("book:" + book.ID)
					card := v.Column(cardCtx).Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(10).Gap(8).Hit(v.ID(cardCtx), book.Title).Children(func() {
						// Portrait editorial cover with minimalist geometric publisher artwork.
						cover := v.Column(c).Background(cs.Bg).Radius(7).Pad(12).Height(208).Children(func() {
							v.Wrap(c, TruncateLabel(book.Title, 20)).FontSize(13.5).Bold().Color(cs.TitleColor)
							v.Text(c, TruncateLabel(orDefault(book.Author, "未知作者"), 18)).FontSize(11).Color(cs.AuthorColor)
							v.Spacer(c)
							v.Row(c).Items(v.Center).Children(func() {
								v.Row(c).Background(cs.PillBg).Radius(4).PadX(6).PadY(2).Children(func() {
									v.Text(c, strings.ToUpper(orDefault(book.Format, "BOOK"))).FontSize(10).Bold().Color(cs.PillFg)
								})
								v.Spacer(c)
							})
						})
						cover.DrawOver(func(dc *v.DrawContext) {
							drawBookArtwork(dc.Canvas, dc.Rect, cs.ArtworkKind, cs.LineColor.WithAlpha(0.55))
						})

						v.Column(c).Gap(4).Children(func() {
							v.Text(c, "《"+TruncateLabel(book.Title, 16)+"》").FontSize(13).Bold().Color(tok.Text)
							v.Row(c).Items(v.Center).Children(func() {
								v.Text(c, TruncateLabel(orDefault(book.Author, "未知作者"), 14)).FontSize(11).Color(tok.TextMuted).Grow(1)
								v.Text(c, pctText).FontSize(11).Color(tok.TextMuted)
							})
							// Subtle 2px progress bar matching prototype card footer.
							v.Row(c).Height(2).FillWidth().Background(tok.Border).Radius(2).Draw(func(dc *v.DrawContext) {
								fillRect := dc.Rect
								fillRect.Width = dc.Rect.Width * pctFrac
								dc.Canvas.Fill(fillRect, tok.Accent)
							})
							v.Row(c).Gap(4).Items(v.Center).Children(func() {
								v.Text(c, fmt.Sprintf("%d 章节", book.Sections)).FontSize(10.5).Color(tok.TextFaint).Grow(1)
								if v.Button(c.KeyInt(i), "提问").XSmall().Ghost().Clicked() && act.OnAskBook != nil {
									act.OnAskBook(book.ID)
								}
							})
						})
					})
					if card.Clicked() && act.OnReadBook != nil {
						act.OnReadBook(book.ID)
					}
				}
			})
		})
	})
}

func drawBookArtwork(cv *gfx.Canvas, r gfx.Rect, kind int, lineCol gfx.Color) {
	cx := r.Width * 0.5
	cy := r.Height * 0.56
	var pb gfx.PathBuilder
	switch kind % 5 {
	case 0: // Concentric circles
		addCircle(&pb, cx, cy, 26)
		addCircle(&pb, cx, cy, 10)
	case 1: // Classical arch
		pb.MoveTo(cx-18, cy+24)
		pb.LineTo(cx-18, cy-4)
		pb.QuadTo(cx-18, cy-24, cx, cy-24)
		pb.QuadTo(cx+18, cy-24, cx+18, cy-4)
		pb.LineTo(cx+18, cy+24)
		pb.LineTo(cx-18, cy+24)
	case 2: // Three classical pillars
		pb.MoveTo(cx-24, cy-16)
		pb.LineTo(cx+24, cy-16)
		for _, dx := range []float32{-16, 0, 16} {
			pb.MoveTo(cx+dx, cy-16)
			pb.LineTo(cx+dx, cy+22)
		}
	case 3: // Four-quadrant frame
		pb.MoveTo(cx-20, cy-18)
		pb.LineTo(cx+20, cy-18)
		pb.LineTo(cx+20, cy+18)
		pb.LineTo(cx-20, cy+18)
		pb.Close()
		pb.MoveTo(cx, cy-18)
		pb.LineTo(cx, cy+18)
		pb.MoveTo(cx-20, cy)
		pb.LineTo(cx+20, cy)
	default: // Minimal editorial bars
		pb.MoveTo(cx-22, cy-6)
		pb.LineTo(cx+22, cy-6)
		pb.MoveTo(cx-16, cy+4)
		pb.LineTo(cx+16, cy+4)
		pb.MoveTo(cx-10, cy+14)
		pb.LineTo(cx+10, cy+14)
	}
	cv.DrawPath(pb.Path(r.Width, r.Height), r, gfx.PathStyle{
		Stroke:      lineCol,
		StrokeWidth: 1.4,
	})
}

func addCircle(pb *gfx.PathBuilder, cx, cy, rad float32) {
	k := rad * 0.55228
	pb.MoveTo(cx+rad, cy)
	pb.CubicTo(cx+rad, cy+k, cx+k, cy+rad, cx, cy+rad)
	pb.CubicTo(cx-k, cy+rad, cx-rad, cy+k, cx-rad, cy)
	pb.CubicTo(cx-rad, cy-k, cx-k, cy-rad, cx, cy-rad)
	pb.CubicTo(cx+k, cy-rad, cx+rad, cy-k, cx+rad, cy)
}

func segBtn(c v.C, tok Tokens, label string, active bool) bool {
	bg := tok.Active
	fg := tok.TextMuted
	if active {
		bg = tok.Card
		fg = tok.Text
	}
	rCtx := c.Key("seg:" + label)
	r := v.Row(rCtx).Background(bg).Radius(5).PadX(10).PadY(4).Items(v.Center).Hit(v.ID(rCtx), label).Children(func() {
		t := v.Text(c, label).FontSize(11.5).Color(fg)
		if active {
			t.Bold()
		}
	})
	return r.Clicked()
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
