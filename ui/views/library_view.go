package views

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// BookCard summarizes one book in the active library for the Shelf Grid or List view.
type BookCard struct {
	ID               string
	Title            string
	Author           string
	WorkID           string
	IndexOnly        bool
	Format           string
	Lang             string
	Sections         int
	CardCount        int
	WikiCount        int
	NeedsReviewCount int
	Indexed          bool
	CreatedAt        time.Time
	UpdatedAt        time.Time
	Tags             []string
	Profile          string
	TagSource        string
	SuggestedTags    []string
	SuggestedProfile string
	LowText          bool
}

// ShelfOption is a named Scope saved in curation/taxonomy.yaml.
type ShelfOption struct {
	ID    string
	Name  string
	Scope model.Scope
}

// TagTreeItem is one hierarchical tag aggregate shown in the Library focus bar.
type TagTreeItem struct {
	Tag   string
	Depth int
	Count int
}

// LibrarySwitchOption represents a library in the title switcher menu.
type LibrarySwitchOption struct {
	Dir    string
	Name   string
	Active bool
}

// LibraryViewState holds UI state for the Library Shelf view.
type LibraryViewState struct {
	LibraryName     string
	LibraryDir      string
	RecentLibraries []LibrarySwitchOption
	libMenuOpen     bool
	ViewMode        string // "shelf" | "list"
	SortBy          string // "imported_desc" | "imported_asc" | "title_asc" | "author_asc" | "sections_desc" | "anchors_desc"
	Query           string
	SelectedBookID  string
	Books           []BookCard
	ShowNewLib      bool
	NewLibName      string
	NewLibDir       string

	// Single-library Focus Scope (tags / shelves / uncategorized books).
	Shelves      []ShelfOption
	FocusScope   model.Scope
	FocusLabel   string
	FocusActive  bool
	FocusBookIDs []string

	// Focus bar collapse + Shelf CRUD editor.
	FocusBarCollapsed bool
	ShelfEditorOpen   bool
	ShelfEditID       string
	ShelfName         string
	ShelfTagsAll      string
	ShelfTagsAny      string
	ShelfExcludeTags  string
	ShelfProfiles     string
	ShelfStatus       string

	// Book classification & dossier editor.
	ClassBookID           string
	ClassTitle            string
	ClassAuthor           string
	ClassWorkID           string
	ClassIndexOnly        bool
	ClassConfirmDelete    bool
	ClassTags             []string
	ClassTagInput         string
	ClassProfile          string
	ClassTagSource        string
	ClassSuggestedTags    []string
	ClassSuggestedProfile string
	ClassStatus           string

	// Dynamic import formats and shared low-text OCR continuation state.
	SupportedFormats []string
	OCRPluginID      string
	OCRPluginName    string
	OCRPluginHint    string
	OCRNeedsConfig   bool
	OCR              *BookOCRState
}

// LibraryActions wires Library view interactions to the app controller.
type LibraryActions struct {
	OnImport             func()
	OnOpenDir            func()
	OnSelectLibrary      func(dir string)
	OnReadBook           func(bookID string)
	OnAskBook            func(bookID string)
	OnToggleView         func(mode string)
	OnSortChange         func(sortBy string)
	OnSelectBook         func(bookID string)
	OnToggleNew          func()
	OnCreateLib          func(name, dir string)
	OnFocusScope         func(scope model.Scope, label string)
	OnClearFocus         func()
	OnToggleFocusBar     func()
	OnSaveShelf          func(def model.ShelfDefinition)
	OnDeleteShelf        func(id string)
	OnSaveClassification func(bookID string, c model.BookClassification)
	OnDeleteBook         func(bookID string)
	OnReparseBook        func(bookID string)
	OnStartBookOCR       func(bookID string)
	OnAdoptBookOCR       func()
	OnCancelBookOCR      func()
	OnKeepBookOCR        func()
	OnOpenOCRPlugins     func()
}

var librarySortOptions = []struct {
	Key   string
	Label string
}{
	{"imported_desc", "导入时间 · 最新优先"},
	{"imported_asc", "导入时间 · 最早优先"},
	{"title_asc", "书名 A→Z"},
	{"author_asc", "作者 A→Z"},
	{"sections_desc", "章节数优先"},
	{"anchors_desc", "锚点数优先"},
}

// RenderLibrary renders the Book-Cover Shelf Grid / List view.
func RenderLibrary(tok Tokens, st *LibraryViewState, act LibraryActions) {
	if st.ViewMode == "" {
		st.ViewMode = "shelf"
	}
	if st.SortBy == "" {
		st.SortBy = "imported_desc"
	}
	scoped := st.Books
	if st.FocusActive {
		if len(st.FocusBookIDs) == 0 {
			scoped = nil
		} else {
			allowed := make(map[string]bool, len(st.FocusBookIDs))
			for _, id := range st.FocusBookIDs {
				allowed[id] = true
			}
			scoped = make([]BookCard, 0, len(st.Books))
			for _, b := range st.Books {
				if allowed[b.ID] {
					scoped = append(scoped, b)
				}
			}
		}
	}
	filtered := SortBooks(filterBooks(scoped, st.Query), st.SortBy)

	v.Column().Gap(14).PadX(24).PadY(18).Grow(1).Children(func() {
		// Row 1: Library identity switcher + book-level actions.
		v.Row().Gap(10).Items(v.Center).Children(func() {
			v.Key("lib-switcher")
			switcher := v.Row().Radius(7).PadX(6).PadY(3).Gap(6).Items(v.Center).
				Hit(v.ID(), orDefault(st.LibraryName, "当前书库")).
				Children(func() {
					v.Text(TruncateLabel(orDefault(st.LibraryName, "当前书库"), 24)).FontSize(18).Bold().Color(tok.Text)
					v.Icon(IconChevronDown).Size(13, 13).Color(tok.TextMuted)
				})
			if switcher.Clicked() {
				st.libMenuOpen = !st.libMenuOpen
			}
			v.Menu(switcher, &st.libMenuOpen, func(menu *v.MenuItems) {
				if len(st.RecentLibraries) > 0 {
					menu.Label("书库列表")
					for _, libOpt := range st.RecentLibraries {
						opt := libOpt
						if menu.Item(TruncateLabel(orDefault(opt.Name, opt.Dir), 28)).Checked(opt.Active).Clicked() && !opt.Active && act.OnSelectLibrary != nil {
							act.OnSelectLibrary(opt.Dir)
						}
					}
					menu.Separator()
				}
				if menu.Item("打开其他目录…").Clicked() && act.OnOpenDir != nil {
					act.OnOpenDir()
				}
				if menu.Item("新建书库…").Clicked() && act.OnToggleNew != nil {
					act.OnToggleNew()
				}
			})
			if st.FocusActive {
				Pill(fmt.Sprintf("%d / %d 本", len(scoped), len(st.Books)), tok.AccentSoft, tok.AccentText)
			} else {
				Pill(fmt.Sprintf("%d 本", len(st.Books)), tok.CardAlt, tok.TextMuted)
			}
			v.Spacer()
			if v.Button("导入电子书").Icon(IconUpload).Small().Clicked() && act.OnImport != nil {
				act.OnImport()
			}
			v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(7).Pad(2).Gap(2).Children(func() {
				if segBtn(tok, "书封网格", st.ViewMode == "shelf") && act.OnToggleView != nil {
					act.OnToggleView("shelf")
				}
				if segBtn(tok, "列表", st.ViewMode == "list") && act.OnToggleView != nil {
					act.OnToggleView("list")
				}
			})
		})

		// Row 2: Filter + Sort selector + drag-and-drop hint.
		sortKeys := make([]string, len(librarySortOptions))
		sortLabels := make(map[string]string, len(librarySortOptions))
		for i, o := range librarySortOptions {
			sortKeys[i] = o.Key
			sortLabels[o.Key] = o.Label
		}
		v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(9).PadX(12).PadY(7).Gap(10).Items(v.Center).Children(func() {
			v.Icon(IconSearch).Size(13, 13).Color(tok.TextFaint)
			v.TextField(&st.Query, "", "筛选书名 / 作者 / 格式...").Width(220)
			if strings.TrimSpace(st.Query) != "" {
				if v.Button("").Icon(IconClose).IconOnly().XSmall().Ghost().Tooltip("清空筛选").Clicked() {
					st.Query = ""
				}
			}
			v.Text("排序").FontSize(11.5).Color(tok.TextMuted)
			if v.Select(&st.SortBy, sortKeys, func(k string) string {
				if lbl, ok := sortLabels[k]; ok {
					return lbl
				}
				return k
			}).Width(176).Changed() && act.OnSortChange != nil {
				act.OnSortChange(st.SortBy)
			}
			v.Spacer()
			dragFormats := st.SupportedFormats
			if len(dragFormats) == 0 {
				dragFormats = []string{"EPUB", "PDF", "Markdown", "TXT"}
			}
			v.Text("拖入 " + strings.Join(dragFormats, " / ")).FontSize(11.5).Color(tok.TextMuted).Shrink(1).Ellipsis()
		})

		ocrAct := BookOCRActions{
			OnStart:       act.OnStartBookOCR,
			OnAdopt:       act.OnAdoptBookOCR,
			OnCancel:      act.OnCancelBookOCR,
			OnKeep:        act.OnKeepBookOCR,
			OnOpenPlugins: act.OnOpenOCRPlugins,
		}
		if st.OCR != nil && st.OCR.Active() {
			RenderBookOCRPanel(tok, st.OCR, ocrAct)
		}

		renderLibraryFocusBar(tok, st, scoped, act)

		if book := findBookCard(st.Books, st.ClassBookID); book != nil {
			renderClassificationEditor(tok, st, book, act)
		}

		if st.ShowNewLib {
			v.Row().Background(tok.Surface).Border(1, tok.Border).Radius(tok.Radius).PadX(14).PadY(10).Gap(8).Items(v.Center).Children(func() {
				v.Text("新建书库").FontSize(12).Bold().Color(tok.Text)
				v.TextField(&st.NewLibName, "", "书库名称（如：哲学与科学史）").Grow(1)
				v.TextField(&st.NewLibDir, "", "目录路径（留空则自动选择）").Grow(1)
				if v.Button("创建并切换").Small().Clicked() && act.OnCreateLib != nil {
					act.OnCreateLib(st.NewLibName, st.NewLibDir)
				}
				if v.Button("取消").Small().Ghost().Clicked() && act.OnToggleNew != nil {
					act.OnToggleNew()
				}
			})
		}

		if len(filtered) == 0 {
			emptyTitle := "空书架"
			emptyMsg := "书库中还没有书籍，点击右上角「导入电子书」或将 EPUB / PDF / Markdown 拖入窗口。"
			if st.FocusActive && len(st.Books) > 0 {
				emptyTitle = "专注范围内无书籍"
				emptyMsg = "当前专注范围没有匹配书籍，可点击上方「全部藏书」清除专注范围或调整分类。"
			} else if len(st.Books) > 0 {
				emptyTitle = "无匹配书籍"
				emptyMsg = "没有匹配当前筛选条件的书籍，请尝试清空或调整搜索关键词。"
			}
			EmptyState(tok, IconLibrary, emptyTitle, emptyMsg, func() {
				if v.Button("导入电子书").Icon(IconUpload).Clicked() && act.OnImport != nil {
					act.OnImport()
				}
				if v.Button("打开已有书库目录").Outline().Clicked() && act.OnOpenDir != nil {
					act.OnOpenDir()
				}
			})
			return
		}

		if st.ViewMode == "list" {
			v.Scroll().Grow(1).Children(func() {
				v.Column().Gap(6).Children(func() {
					for i, b := range filtered {
						book := b
						cs := BookCoverStyleFor(book.ID)
						covText := bookCoverageText(book)
						v.KeyInt(i)
						v.Row().Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(12).PadY(10).Gap(12).Items(v.Center).Children(func() {
							v.Row().Background(cs.Bg).Radius(5).PadX(8).PadY(5).Children(func() {
								v.Text(strings.ToUpper(orDefault(book.Format, "MD"))).FontSize(10).Bold().Color(cs.LineColor)
							})
							v.Column().Gap(2).Grow(1).Shrink(1).Width(0).Children(func() {
								v.Row().Gap(6).Items(v.Center).Children(func() {
									v.Text(FormatBookTitle(TruncateLabel(book.Title, 42))).FontSize(13).Bold().Color(tok.Text).Shrink(1).Ellipsis()
									if book.LowText {
										Pill("文字过少", tok.WarnBg, tok.WarnFg)
									}
									if len(book.SuggestedTags) > 0 || strings.TrimSpace(book.SuggestedProfile) != "" {
										Pill("有建议标签", tok.WarnBg, tok.WarnFg)
									}
								})
								meta := TruncateLabel(orDefault(book.Author, "未知作者"), 28) + " · " + fmt.Sprintf("%d 章节 · %s", book.Sections, covText)
								if book.NeedsReviewCount > 0 {
									meta += fmt.Sprintf(" · 待复核 %d", book.NeedsReviewCount)
								}
								if !book.CreatedAt.IsZero() {
									meta += " · 导入 " + book.CreatedAt.Format("2006-01-02")
								}
								v.Text(meta).FontSize(11).Color(tok.TextMuted).Ellipsis()
							})
							if book.LowText {
								if st.OCRNeedsConfig {
									if v.Button("待配置 · 前往配置").XSmall().Outline().Clicked() && act.OnOpenOCRPlugins != nil {
										act.OnOpenOCRPlugins()
									}
								} else if strings.TrimSpace(st.OCRPluginName) != "" {
									if v.Button("重新识别文字").XSmall().Outline().Clicked() && act.OnStartBookOCR != nil {
										act.OnStartBookOCR(book.ID)
									}
								} else if v.Button("安装识别插件").XSmall().Outline().Clicked() && act.OnOpenOCRPlugins != nil {
									act.OnOpenOCRPlugins()
								}
							}
							if v.Button("精读").Small().Secondary().Clicked() && act.OnReadBook != nil {
								act.OnReadBook(book.ID)
							}
							if v.Button("分类").Small().Outline().Clicked() && act.OnSelectBook != nil {
								act.OnSelectBook(book.ID)
							}
							if v.Button("提问").Small().Ghost().Clicked() && act.OnAskBook != nil {
								act.OnAskBook(book.ID)
							}
						})
					}
				})
			})
			return
		}

		v.Scroll().Grow(1).Children(func() {
			v.Grid(186).Gap(16).Children(func() {
				for i, b := range filtered {
					book := b
					cs := BookCoverStyleByIndex(book.ID, i)
					covText := bookCoverageText(book)
					pctFrac := float32(0)
					if book.Sections > 0 {
						pctFrac = float32(book.CardCount) / float32(book.Sections)
						if pctFrac > 1 {
							pctFrac = 1
						}
						if pctFrac < 0 {
							pctFrac = 0
						}
					}
					hasSuggestions := len(book.SuggestedTags) > 0 || strings.TrimSpace(book.SuggestedProfile) != ""
					v.Key("book:" + book.ID)
					v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(10).Gap(8).Children(func() {
						// Portrait editorial cover with subtle book-spine edge and geometric artwork.
						// Only the cover is clickable to open the Reader so footer buttons never mis-trigger navigation.
						cover := v.Column().Background(cs.Bg).Radius(7).Pad(12).Height(204).Hit(v.ID(), book.Title).Children(func() {
							v.Wrap(TruncateLabel(book.Title, 20)).FontSize(13.5).Bold().Color(cs.TitleColor)
							v.Text(TruncateLabel(orDefault(book.Author, "未知作者"), 18)).FontSize(11).Color(cs.AuthorColor)
							v.Spacer()
							if book.LowText || hasSuggestions {
								v.Row().Gap(4).Children(func() {
									if book.LowText {
										Pill("文字过少", tok.WarnBg, tok.WarnFg)
									}
									if hasSuggestions {
										Pill("有建议标签", tok.WarnBg, tok.WarnFg)
									}
								})
							}
							v.Row().Items(v.Center).Children(func() {
								v.Row().Background(cs.PillBg).Radius(4).PadX(6).PadY(2).Children(func() {
									v.Text(strings.ToUpper(orDefault(book.Format, "BOOK"))).FontSize(10).Bold().Color(cs.PillFg)
								})
								v.Spacer()
								v.Text(fmt.Sprintf("%d 章", book.Sections)).FontSize(10.5).Color(cs.AuthorColor)
							})
						})
						cover.DrawOver(func(dc *v.DrawContext) {
							spine := gfx.Rect{X: dc.Rect.X, Y: dc.Rect.Y, Width: 3, Height: dc.Rect.Height}
							dc.Canvas.Fill(spine, cs.LineColor.WithAlpha(0.32))
							drawBookArtwork(dc.Canvas, dc.Rect, cs.ArtworkKind, cs.LineColor.WithAlpha(0.50))
						})
						if cover.Clicked() && act.OnReadBook != nil {
							act.OnReadBook(book.ID)
						}

						v.Column().Gap(6).Children(func() {
							sub := covText
							if book.NeedsReviewCount > 0 {
								sub += fmt.Sprintf(" · 待复核 %d", book.NeedsReviewCount)
							}
							if !book.CreatedAt.IsZero() {
								sub += " · " + book.CreatedAt.Format("01-02")
							}
							if len(book.Tags) > 0 {
								sub += " · " + TruncateLabel(book.Tags[0], 10)
							}
							v.Text(sub).FontSize(11).Color(tok.TextMuted).Ellipsis()
							v.Row().Gap(6).Items(v.Center).Children(func() {
								v.KeyInt(i)
								classBtn := v.Button("分类").XSmall()
								if st.ClassBookID == book.ID {
									classBtn = classBtn.Secondary()
								} else {
									classBtn = classBtn.Outline()
								}
								if classBtn.Grow(1).Clicked() && act.OnSelectBook != nil {
									act.OnSelectBook(book.ID)
								}
								if v.Button("提问").XSmall().Outline().Grow(1).Clicked() && act.OnAskBook != nil {
									act.OnAskBook(book.ID)
								}
							})
							if book.LowText {
								if st.OCRNeedsConfig {
									if v.Button("待配置 · 前往配置").XSmall().Outline().Grow(1).Clicked() && act.OnOpenOCRPlugins != nil {
										act.OnOpenOCRPlugins()
									}
								} else if strings.TrimSpace(st.OCRPluginName) != "" {
									if v.Button("重新识别文字").XSmall().Outline().Grow(1).Clicked() && act.OnStartBookOCR != nil {
										act.OnStartBookOCR(book.ID)
									}
								} else if v.Button("安装识别插件").XSmall().Outline().Grow(1).Clicked() && act.OnOpenOCRPlugins != nil {
									act.OnOpenOCRPlugins()
								}
								if !st.OCRNeedsConfig && strings.TrimSpace(st.OCRPluginHint) != "" {
									v.Text(TruncateLabel(st.OCRPluginHint, 32)).FontSize(10.5).Color(tok.TextMuted).Ellipsis()
								}
							}
							// Subtle 2px progress bar.
							v.Row().Height(2).FillWidth().Background(tok.BorderSub).Radius(2).Draw(func(dc *v.DrawContext) {
								fillRect := dc.Rect
								fillRect.Width = dc.Rect.Width * pctFrac
								dc.Canvas.Fill(fillRect, tok.Accent)
							})
						})
					})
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

func segBtn(tok Tokens, label string, active bool) bool {
	bg := tok.Active
	fg := tok.TextMuted
	if active {
		bg = tok.Card
		fg = tok.Text
	}
	v.Key("seg:" + label)
	r := v.Row().Background(bg).Radius(5).PadX(10).PadY(4).Items(v.Center).Hit(v.ID(), label).Children(func() {
		t := v.Text(label).FontSize(11.5).Color(fg)
		if active {
			t.Bold()
		}
	})
	return r.Clicked()
}

func modeBtn(label string, active bool) bool {
	b := v.Button(label).Small()
	if active {
		b = b.Secondary()
	} else {
		b = b.Ghost()
	}
	return b.Clicked()
}

// bookCoverageText renders real S1 card extraction coverage from ListBookStats.
func bookCoverageText(book BookCard) string {
	return fmt.Sprintf("提取 %d/%d 章", book.CardCount, book.Sections)
}

// SortBooks returns a deterministically sorted copy of books according to sortBy.
func SortBooks(books []BookCard, sortBy string) []BookCard {
	out := append([]BookCard(nil), books...)
	if sortBy == "" {
		sortBy = "imported_desc"
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch sortBy {
		case "imported_asc":
			if !a.CreatedAt.Equal(b.CreatedAt) {
				if a.CreatedAt.IsZero() {
					return false
				}
				if b.CreatedAt.IsZero() {
					return true
				}
				return a.CreatedAt.Before(b.CreatedAt)
			}
		case "title_asc":
			la, lb := strings.ToLower(a.Title), strings.ToLower(b.Title)
			if la != lb {
				return la < lb
			}
		case "author_asc":
			la, lb := strings.ToLower(orDefault(a.Author, "zzz")), strings.ToLower(orDefault(b.Author, "zzz"))
			if la != lb {
				return la < lb
			}
		case "sections_desc":
			if a.Sections != b.Sections {
				return a.Sections > b.Sections
			}
		case "anchors_desc":
			if a.WikiCount != b.WikiCount {
				return a.WikiCount > b.WikiCount
			}
		default: // "imported_desc"
			if !a.CreatedAt.Equal(b.CreatedAt) {
				if a.CreatedAt.IsZero() {
					return false
				}
				if b.CreatedAt.IsZero() {
					return true
				}
				return a.CreatedAt.After(b.CreatedAt)
			}
		}
		return a.ID < b.ID
	})
	return out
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

// FormatBookTitle wraps title in Chinese book title marks unless it already contains them.
func FormatBookTitle(title string) string {
	t := strings.TrimSpace(title)
	if t == "" {
		return "《未命名书籍》"
	}
	if strings.Contains(t, "《") {
		return t
	}
	return "《" + t + "》"
}

func orDefault(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func findBookCard(books []BookCard, id string) *BookCard {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil
	}
	for i := range books {
		if books[i].ID == id {
			return &books[i]
		}
	}
	return nil
}

// BuildTagTree aggregates hierarchical tags (a/b/c -> a, a/b, a/b/c) with
// distinct-book counts. Exported for tests.
func BuildTagTree(books []BookCard) []TagTreeItem {
	counts := map[string]map[int]bool{}
	for bi, b := range books {
		for _, raw := range model.NormalizeTags(b.Tags) {
			parts := strings.Split(raw, "/")
			for i := range parts {
				prefix := strings.TrimSpace(strings.Join(parts[:i+1], "/"))
				if prefix == "" {
					continue
				}
				if counts[prefix] == nil {
					counts[prefix] = map[int]bool{}
				}
				counts[prefix][bi] = true
			}
		}
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]TagTreeItem, 0, len(keys))
	for _, k := range keys {
		out = append(out, TagTreeItem{Tag: k, Depth: strings.Count(k, "/"), Count: len(counts[k])})
	}
	return out
}

func uncategorizedBookIDs(books []BookCard) []string {
	var ids []string
	for _, b := range books {
		if len(model.NormalizeTags(b.Tags)) == 0 {
			ids = append(ids, b.ID)
		}
	}
	return ids
}

func focusTagMatches(scope model.Scope, tag string) bool {
	if len(scope.TagsAll) == 1 && len(scope.TagsAny) == 0 && len(scope.Profiles) == 0 && len(scope.BookIDs) == 0 && len(scope.ExcludeTags) == 0 {
		return scope.TagsAll[0] == tag
	}
	return false
}

func renderLibraryFocusBar(tok Tokens, st *LibraryViewState, scoped []BookCard, act LibraryActions) {
	v.Key("lib-focus")
	v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(9).PadX(12).PadY(9).Gap(7).Children(func() {
		v.Row().Gap(8).Items(v.Center).Children(func() {
			v.Text("专注范围").FontSize(12).Bold().Color(tok.Text)
			allActive := !st.FocusActive
			allBg, allFg := tok.Bg, tok.TextMuted
			if allActive {
				allBg, allFg = tok.Active, tok.Text
			}
			v.Key("focus-all")
			allChip := v.Row().Background(allBg).Border(1, tok.BorderSub).Radius(6).PadX(8).PadY(4).Hit(v.ID(), "全部藏书").Children(func() {
				t := v.Text("全部藏书").FontSize(11.5).Color(allFg)
				if allActive {
					t.Bold()
				}
			})
			if allChip.Clicked() && act.OnClearFocus != nil {
				act.OnClearFocus()
			}
			if st.FocusActive {
				Pill("专注："+orDefault(st.FocusLabel, "当前范围"), tok.AccentSoft, tok.AccentText)
				v.Text(fmt.Sprintf("%d 本命中", len(scoped))).FontSize(11).Color(tok.TextMuted)
			} else {
				v.Text(fmt.Sprintf("%d 本藏书", len(scoped))).FontSize(11).Color(tok.TextMuted)
			}
			v.Spacer()
			v.Text("同步收窄 知识地图 · Wiki · 问答").FontSize(11).Color(tok.TextFaint)
			toggleLabel := "收起筛选"
			if st.FocusBarCollapsed {
				toggleLabel = "展开筛选"
			}
			if v.Button(toggleLabel).XSmall().Ghost().Clicked() {
				st.FocusBarCollapsed = !st.FocusBarCollapsed
			}
		})
		if st.FocusBarCollapsed {
			return
		}

		tags := BuildTagTree(st.Books)
		if len(tags) > 0 {
			v.Flow().Gap(5).Items(v.Center).Children(func() {
				v.Text("标签").FontSize(11).Color(tok.TextFaint)
				for ti, item := range tags {
					tag := item
					active := st.FocusActive && focusTagMatches(st.FocusScope, tag.Tag)
					bg, fg, bd := tok.Bg, tok.TextMuted, tok.BorderSub
					if tag.Depth > 0 {
						bg = tok.Card
					}
					if active {
						bg, fg, bd = tok.AccentSoft, tok.AccentText, tok.Accent
					}
					v.Key("focus-tag-" + strconv.Itoa(ti))
					chip := v.Row().Background(bg).Border(1, bd).Radius(6).PadX(7).PadY(3).Gap(4).Items(v.Center).Hit(v.ID(), tag.Tag).Children(func() {
						t := v.Text(tag.Tag).FontSize(11.5).Color(fg)
						if active {
							t.Bold()
						}
						v.Text(fmt.Sprintf("%d", tag.Count)).FontSize(10).Color(tok.TextFaint)
					})
					if chip.Clicked() && act.OnFocusScope != nil {
						act.OnFocusScope(model.Scope{TagsAll: []string{tag.Tag}}, tag.Tag)
					}
				}
			})
		}

		v.Flow().Gap(5).Items(v.Center).Children(func() {
			v.Text("书架").FontSize(11).Color(tok.TextFaint)
			for si, shelf := range st.Shelves {
				sh := shelf
				active := st.FocusActive && st.FocusLabel == sh.Name
				bg, fg, bd := tok.Bg, tok.TextMuted, tok.BorderSub
				if active {
					bg, fg, bd = tok.AccentSoft, tok.AccentText, tok.Accent
				}
				v.Key("focus-shelf-" + strconv.Itoa(si))
				chip := v.Row().Background(bg).Border(1, bd).Radius(6).PadX(8).PadY(3).Hit(v.ID(), sh.Name).Children(func() {
					t := v.Text(orDefault(sh.Name, sh.ID)).FontSize(11.5).Color(fg)
					if active {
						t.Bold()
					}
				})
				if chip.Clicked() && act.OnFocusScope != nil {
					act.OnFocusScope(sh.Scope, orDefault(sh.Name, sh.ID))
				}
			}
			if v.Button("新建书架").XSmall().Outline().Clicked() {
				st.ShelfEditorOpen = !st.ShelfEditorOpen
				if st.ShelfEditorOpen {
					st.ShelfEditID = ""
					st.ShelfName = ""
					st.ShelfTagsAll = ""
					st.ShelfTagsAny = ""
					st.ShelfExcludeTags = ""
					st.ShelfProfiles = ""
					st.ShelfStatus = ""
				}
			}
			uncat := uncategorizedBookIDs(st.Books)
			active := st.FocusActive && st.FocusLabel == "未分类"
			bg, fg, bd := tok.Bg, tok.TextMuted, tok.BorderSub
			if active {
				bg, fg, bd = tok.AccentSoft, tok.AccentText, tok.Accent
			}
			v.Key("focus-uncat")
			chip := v.Row().Background(bg).Border(1, bd).Radius(6).PadX(8).PadY(3).Gap(4).Items(v.Center).Hit(v.ID(), "未分类").Children(func() {
				t := v.Text("未分类").FontSize(11.5).Color(fg)
				if active {
					t.Bold()
				}
				v.Text(fmt.Sprintf("%d", len(uncat))).FontSize(10).Color(tok.TextFaint)
			})
			if chip.Clicked() && act.OnFocusScope != nil {
				ids := append([]string(nil), uncat...)
				act.OnFocusScope(model.Scope{BookIDs: ids}, "未分类")
			}
		})
		if st.ShelfEditorOpen {
			renderShelfEditor(tok, st, act)
		}
	})
}

func splitCommaList(raw string) []string {
	var out []string
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == '，' }) {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func renderShelfEditor(tok Tokens, st *LibraryViewState, act LibraryActions) {
	v.Key("shelf-editor")
	v.Column().Background(tok.Surface).Border(1, tok.Border).Radius(8).PadX(10).PadY(8).Gap(6).Children(func() {
		v.Row().Gap(6).Items(v.Center).Children(func() {
			title := "新建书架"
			if st.ShelfEditID != "" {
				title = "编辑书架"
			}
			v.Text(title).FontSize(11.5).Bold().Color(tok.Text)
			v.Text("标签与画像用逗号分隔；留空表示不限").FontSize(10.5).Color(tok.TextFaint)
			v.Spacer()
			if strings.TrimSpace(st.ShelfStatus) != "" {
				v.Text(st.ShelfStatus).FontSize(10.5).Color(tok.TextMuted)
			}
		})
		v.Row().Gap(6).Items(v.Center).Children(func() {
			v.TextField(&st.ShelfName, "书架名称", "书架名称").Width(140)
			v.TextField(&st.ShelfTagsAll, "全部标签", "全部标签（如 哲学/伦理）").Grow(1)
			v.TextField(&st.ShelfTagsAny, "任一标签", "任一标签").Grow(1)
		})
		v.Row().Gap(6).Items(v.Center).Children(func() {
			v.TextField(&st.ShelfProfiles, "画像", "画像 (academic, fiction)").Width(170)
			v.TextField(&st.ShelfExcludeTags, "排除标签", "排除标签").Grow(1)
			if v.Button("保存书架").Small().Clicked() && act.OnSaveShelf != nil {
				def := model.ShelfDefinition{
					ID:          st.ShelfEditID,
					Name:        strings.TrimSpace(st.ShelfName),
					TagsAll:     splitCommaList(st.ShelfTagsAll),
					TagsAny:     splitCommaList(st.ShelfTagsAny),
					ExcludeTags: splitCommaList(st.ShelfExcludeTags),
					Profiles:    splitCommaList(st.ShelfProfiles),
				}
				if def.Name != "" {
					act.OnSaveShelf(def)
				}
			}
			if v.Button("取消").XSmall().Ghost().Clicked() {
				st.ShelfEditorOpen = false
				st.ShelfStatus = ""
			}
		})
		if len(st.Shelves) > 0 {
			v.Flow().Gap(5).Items(v.Center).Children(func() {
				v.Text("已有书架").FontSize(10.5).Color(tok.TextFaint)
				for si, sh := range st.Shelves {
					shelf := sh
					v.Key("shelf-manage:" + strconv.Itoa(si))
					v.Row().Background(tok.Card).Border(1, tok.BorderSub).Radius(5).PadSides(8, 2, 4, 8).Gap(4).Items(v.Center).Children(func() {
						v.Text(orDefault(shelf.Name, shelf.ID)).FontSize(11).Color(tok.Text)
						if v.Button("编辑").XSmall().Ghost().Clicked() {
							st.ShelfEditID = shelf.ID
							st.ShelfName = shelf.Name
							st.ShelfTagsAll = strings.Join(shelf.Scope.TagsAll, ", ")
							st.ShelfTagsAny = strings.Join(shelf.Scope.TagsAny, ", ")
							st.ShelfExcludeTags = strings.Join(shelf.Scope.ExcludeTags, ", ")
							st.ShelfProfiles = strings.Join(shelf.Scope.Profiles, ", ")
							st.ShelfStatus = ""
						}
						if v.Button("删除").XSmall().Ghost().Clicked() && act.OnDeleteShelf != nil {
							act.OnDeleteShelf(shelf.ID)
						}
					})
				}
			})
		}
	})
}

var libraryProfileOptions = []string{
	model.ProfileNonfiction,
	model.ProfileAcademic,
	model.ProfileFiction,
	model.ProfileReference,
	model.ProfilePrimarySource,
}

func libraryProfileLabel(p string) string {
	switch p {
	case model.ProfileAcademic:
		return "学术 (academic)"
	case model.ProfileFiction:
		return "虚构 (fiction)"
	case model.ProfileReference:
		return "工具书 (reference)"
	case model.ProfilePrimarySource:
		return "原典/一手 (primary_source)"
	default:
		return "非虚构 (nonfiction)"
	}
}

func renderClassificationEditor(tok Tokens, st *LibraryViewState, book *BookCard, act LibraryActions) {
	if strings.TrimSpace(st.ClassProfile) == "" {
		st.ClassProfile = model.ProfileNonfiction
	}
	v.Key("class-editor")
	v.Column().Background(tok.Surface).Border(1, tok.Accent).Radius(10).PadX(14).PadY(11).Gap(8).Children(func() {
		v.Row().Gap(8).Items(v.Center).Children(func() {
			v.Text("书籍分类与档案").FontSize(12.5).Bold().Color(tok.Text)
			v.Text(FormatBookTitle(TruncateLabel(book.Title, 32))).FontSize(12).Color(tok.TextMuted).Grow(1).Ellipsis()
			if st.ClassTagSource == model.TagSourceHuman {
				Pill("人工确认 · human", tok.DirectBg, tok.DirectFg)
			} else if st.ClassTagSource == model.TagSourceAISuggested {
				Pill("AI 建议 · 待确认", tok.WarnBg, tok.WarnFg)
			}
			if v.Button("关闭").XSmall().Ghost().Clicked() {
				st.ClassBookID = ""
				st.ClassStatus = ""
			}
		})
		v.Row().Gap(8).Items(v.Center).Children(func() {
			v.Text("书名").FontSize(11).Color(tok.TextFaint)
			v.TextField(&st.ClassTitle, "书名", "书名").Grow(1)
			v.Text("作者").FontSize(11).Color(tok.TextFaint)
			v.TextField(&st.ClassAuthor, "作者", "作者").Width(150)
			v.TextField(&st.ClassWorkID, "作品ID", "WorkID（同名作品归并）").Width(190)
		})
		v.Row().Gap(8).Items(v.Center).Children(func() {
			v.Switch(&st.ClassIndexOnly, "仅索引 (IndexOnly，不参与正文精读)")
		})
		v.Flow().Gap(6).Items(v.Center).Children(func() {
			v.Text("标签").FontSize(11).Color(tok.TextFaint)
			if len(st.ClassTags) == 0 {
				v.Text("（暂无标签）").FontSize(11.5).Color(tok.TextFaint)
			}
			for ti, tag := range st.ClassTags {
				idx := ti
				tagText := tag
				v.Key("class-tag:" + strconv.Itoa(ti))
				v.Row().Background(tok.Card).Border(1, tok.Border).Radius(6).PadSides(4, 2, 4, 7).Gap(3).Items(v.Center).Children(func() {
					v.Text(tagText).FontSize(11.5).Color(tok.Text)
					if v.Button("×").XSmall().Ghost().Clicked() && idx >= 0 && idx < len(st.ClassTags) {
						next := make([]string, 0, len(st.ClassTags)-1)
						next = append(next, st.ClassTags[:idx]...)
						next = append(next, st.ClassTags[idx+1:]...)
						st.ClassTags = model.NormalizeTags(next)
					}
				})
			}
		})
		v.Row().Gap(8).Items(v.Center).Children(func() {
			v.TextField(&st.ClassTagInput, "", "添加标签（支持用 / 表示层级，如 历史/罗马史）").Width(280)
			if v.Button("添加标签").Small().Outline().Clicked() {
				input := strings.TrimSpace(st.ClassTagInput)
				if input != "" {
					var parts []string
					for _, p := range strings.Split(input, ",") {
						if p = strings.TrimSpace(p); p != "" {
							parts = append(parts, p)
						}
					}
					st.ClassTags = model.NormalizeTags(append(st.ClassTags, parts...))
					st.ClassTagInput = ""
				}
			}
		})
		v.Row().Gap(8).Items(v.Center).Children(func() {
			v.Text("画像 (Profile)").FontSize(11.5).Color(tok.TextMuted)
			v.Select(&st.ClassProfile, libraryProfileOptions, libraryProfileLabel).Width(260)
		})
		if len(st.ClassSuggestedTags) > 0 || strings.TrimSpace(st.ClassSuggestedProfile) != "" {
			v.Row().Gap(8).Items(v.Center).Children(func() {
				parts := []string{}
				if len(st.ClassSuggestedTags) > 0 {
					parts = append(parts, "标签 "+strings.Join(st.ClassSuggestedTags, ", "))
				}
				if st.ClassSuggestedProfile != "" {
					parts = append(parts, "画像 "+st.ClassSuggestedProfile)
				}
				v.Text("AI 建议：" + strings.Join(parts, " · ") + "（不会自动覆盖人工分类）").FontSize(11.5).Color(tok.TextMuted).Grow(1).Ellipsis()
				if v.Button("一键采纳建议").XSmall().Outline().Clicked() {
					merged := model.NormalizeTags(append(append([]string(nil), st.ClassTags...), st.ClassSuggestedTags...))
					st.ClassTags = merged
					if strings.TrimSpace(st.ClassSuggestedProfile) != "" {
						st.ClassProfile = model.NormalizeProfile(st.ClassSuggestedProfile)
					}
					if act.OnSaveClassification != nil {
						act.OnSaveClassification(st.ClassBookID, model.BookClassification{
							Title:     st.ClassTitle,
							Author:    st.ClassAuthor,
							WorkID:    st.ClassWorkID,
							IndexOnly: st.ClassIndexOnly,
							Profile:   st.ClassProfile,
							Tags:      st.ClassTags,
						})
					}
				}
			})
		}
		v.Row().Gap(8).Items(v.Center).Children(func() {
			if v.Button("保存分类").Icon(IconCheck).Small().Clicked() && act.OnSaveClassification != nil {
				act.OnSaveClassification(st.ClassBookID, model.BookClassification{
					Title:     st.ClassTitle,
					Author:    st.ClassAuthor,
					WorkID:    st.ClassWorkID,
					IndexOnly: st.ClassIndexOnly,
					Profile:   st.ClassProfile,
					Tags:      st.ClassTags,
				})
			}
			if v.Button("重新解析").Small().Outline().Clicked() && act.OnReparseBook != nil {
				act.OnReparseBook(st.ClassBookID)
			}
			if strings.TrimSpace(st.ClassStatus) != "" {
				v.Text(st.ClassStatus).FontSize(11.5).Color(tok.TextMuted).Grow(1).Ellipsis()
			}
			v.Spacer()
			if st.ClassConfirmDelete {
				v.Text("确认删除此书及其索引？").FontSize(11.5).Color(tok.DangerFg)
				if v.Button("确认删除").Small().Danger().Clicked() && act.OnDeleteBook != nil {
					act.OnDeleteBook(st.ClassBookID)
				}
				if v.Button("取消删除").Small().Ghost().Clicked() {
					st.ClassConfirmDelete = false
				}
			} else if v.Button("删除书籍").Small().DangerOutline().Clicked() {
				st.ClassConfirmDelete = true
			}
		})
	})
}
