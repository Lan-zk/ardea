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
	HasModels               bool
	Building                bool
	BuildStage              string
	BuildProgress           float32
	OrganizeBannerDismissed bool
	OrganizeModalOpen       bool
	OrganizeTargetIDs       []string
	OrganizeTargetLabel     string
	OrganizeMode            string // "preview" | "full"
	OrganizeEstimate        string
	OrganizeBusy            bool
	UnmatchedWorks          []UnmatchedWorkItem
	ShowUnmatched           bool
	ClassShowAdvanced       bool

	LibraryName     string
	LibraryDir      string
	RecentLibraries []LibrarySwitchOption
	bookMenuID      string
	bookMenuOpen    bool
	DeleteBookID    string
	DeleteBookTitle string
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
	shelfMenuID       string
	shelfMenuOpen     bool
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
	ClassPrimaryLens      string
	ClassSecondaryLenses  []string
	ClassSuggestedLens    string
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
	OnOpenMindmap        func(bookID string)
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
	OnSaveBookLens       func(bookID, primary string, secondary []string)
	OnDeleteBook         func(bookID string)
	OnReparseBook        func(bookID string)
	OnStartBookOCR       func(bookID string)
	OnAdoptBookOCR       func()
	OnCancelBookOCR      func()
	OnKeepBookOCR        func()
	OnOpenOCRPlugins     func()
	OnOrganizeBooks      func(bookIDs []string, mode string, dryRun bool)
	OnCancelBuild        func()
	OnOpenModelSettings  func()
	OnOpenWiki           func()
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
	{"anchors_desc", "关联 Wiki 优先"},
}

var librarySortKeys = []string{"imported_desc", "imported_asc", "title_asc", "author_asc", "sections_desc", "anchors_desc"}

func librarySortLabel(k string) string {
	for _, o := range librarySortOptions {
		if o.Key == k {
			return o.Label
		}
	}
	return k
}

// RenderLibrary renders the Book-Cover Shelf Grid / List view.
func RenderLibrary(tok Tokens, st *LibraryViewState, act LibraryActions) {
	if st.ViewMode == "" {
		st.ViewMode = "shelf"
	}
	if st.SortBy == "" {
		st.SortBy = "imported_desc"
	}
	if !st.bookMenuOpen {
		st.bookMenuID = ""
	}
	if !st.shelfMenuOpen {
		st.shelfMenuID = ""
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

	v.Column().Gap(16).PadX(28).PadY(20).Grow(1).Children(func() {
		// Row 1: Single-library heading + book-level actions.
		v.Row().Gap(10).Items(v.Center).Children(func() {
			v.Text("书库").FontSize(20).Weight(gfx.WeightSemibold).Color(tok.Text)
			if st.FocusActive {
				Pill(fmt.Sprintf("%d / %d 本", len(scoped), len(st.Books)), tok.AccentSoft, tok.AccentText)
			} else {
				Pill(fmt.Sprintf("%d 本", len(st.Books)), tok.CardAlt, tok.TextMuted)
			}
			v.Spacer()
			if len(st.UnmatchedWorks) > 0 {
				if v.Button(fmt.Sprintf("延伸书单 (%d)", len(st.UnmatchedWorks))).Small().Ghost().Clicked() {
					st.ShowUnmatched = true
				}
			}
			if v.Button("导入电子书").Icon(IconUpload).Small().Primary().Clicked() && act.OnImport != nil {
				act.OnImport()
			}
			v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(9).Pad(2).Gap(2).Children(func() {
				if segBtn(tok, "书封网格", st.ViewMode == "shelf") && act.OnToggleView != nil {
					act.OnToggleView("shelf")
				}
				if segBtn(tok, "列表", st.ViewMode == "list") && act.OnToggleView != nil {
					act.OnToggleView("list")
				}
			})
		})

		// Row 2: Filter + Sort selector + drag-and-drop hint.
		toolbar := v.Row().Background(tok.Paper).Border(1, tok.BorderSub).Radius(12).PadX(14).PadY(8).Gap(10).Items(v.Center).Shadow(gfx.ShadowXS)
		toolbar = toolbar.Draw(func(d *v.DrawContext) {
			if d == nil || d.Rect.Width <= 0 || d.Rect.Height <= 0 {
				return
			}
			d.Canvas.Rounded(gfx.Rect{X: d.Rect.X + 1, Y: d.Rect.Y + 1, Width: d.Rect.Width - 2, Height: 1}, 0.5, tok.BorderSpec.WithAlpha(0.75))
		})
		toolbar.Children(func() {
			v.Icon(IconSearch).Size(13, 13).Color(tok.TextFaint)
			v.TextField(&st.Query, "", "筛选书名 / 作者 / 格式...").Width(220)
			if strings.TrimSpace(st.Query) != "" {
				if IconButton(tok, IconClose, "清空筛选").Clicked() {
					st.Query = ""
				}
			}
			v.Text("排序").FontSize(11.5).Color(tok.TextMuted)
			if v.Select(&st.SortBy, librarySortKeys, librarySortLabel).Width(176).Changed() && act.OnSortChange != nil {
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

		renderLibraryOrganizeBanner(tok, st, act)

		renderLibraryFocusBar(tok, st, scoped, act)

		if len(filtered) == 0 {
			emptyTitle := "空书架"
			emptyMsg := "书库中还没有书籍，点击右上角「导入电子书」或将 EPUB / PDF / Markdown 拖入窗口。"
			if st.FocusActive && len(st.Books) > 0 {
				emptyTitle = "筛选范围内无书籍"
				emptyMsg = "当前筛选没有匹配书籍，可点击上方「全部藏书」清除筛选或调整分类。"
			} else if len(st.Books) > 0 {
				emptyTitle = "无匹配书籍"
				emptyMsg = "没有匹配当前筛选条件的书籍，请尝试清空或调整搜索关键词。"
			}
			EmptyState(tok, IconLibrary, emptyTitle, emptyMsg, func() {
				if v.Button("导入电子书").Icon(IconUpload).Primary().Clicked() && act.OnImport != nil {
					act.OnImport()
				}
			})
			renderBookModals(tok, st, act)
			return
		}

		if st.ViewMode == "list" {
			v.Scroll().Grow(1).Children(func() {
				v.Column().Gap(6).Children(func() {
					for i, b := range filtered {
						book := b
						cs := BookCoverStyleFor(book.ID)
						covText := bookCoverageText(book)
						v.Key("book-row:" + book.ID)
						row := v.Row().Background(tok.Card).Border(1, tok.BorderSub).Radius(14).PadX(12).PadY(10).Gap(12).Items(v.Center).Hit(v.ID(), book.Title).Shadow(gfx.ShadowXS).
							Transition().
							Hover(v.Look{}.Background(tok.Elevated)).
							Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.45)))
						row.Children(func() {
							badge := v.Row().Background(cs.Bg).Radius(6).PadX(8).PadY(5).Children(func() {
								v.Text(strings.ToUpper(orDefault(book.Format, "MD"))).FontSize(10).Weight(gfx.WeightMedium).Color(cs.LineColor)
							})
							_ = badge
							v.Column().Gap(2).Grow(1).Shrink(1).Width(0).Children(func() {
								v.Row().Gap(6).Items(v.Center).Children(func() {
									v.Text(FormatBookTitle(TruncateLabel(book.Title, 42))).FontSize(13).Bold().Color(tok.Text).Shrink(1).Ellipsis()
									if book.LowText {
										Pill("文字过少", tok.WarnBg, tok.WarnFg)
									}
									if sugLabel := bookSuggestionBadgeLabel(book); sugLabel != "" {
										v.Key("list-sug:" + book.ID)
										sugChip := v.Row().Background(tok.WarnBg).Radius(999).PadX(8).PadY(2).Items(v.Center).
											Hit(v.ID(), sugLabel).
											Tooltip("点击查看并采纳或忽略 AI 建议").
											Children(func() {
												v.Text(sugLabel).FontSize(10.5).Bold().Color(tok.WarnFg)
											})
										if sugChip.Clicked() && act.OnSelectBook != nil {
											act.OnSelectBook(book.ID)
										}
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
							if v.Button("导图").Small().Ghost().Clicked() && act.OnOpenMindmap != nil {
								act.OnOpenMindmap(book.ID)
							}
							v.Key("list-edit:" + strconv.Itoa(i))
							if v.Button("编辑").Small().Outline().Clicked() && act.OnSelectBook != nil {
								act.OnSelectBook(book.ID)
							}
							if v.Button("提问").Small().Ghost().Clicked() && act.OnAskBook != nil {
								act.OnAskBook(book.ID)
							}
							v.Key("list-more:" + book.ID)
							moreBtn := IconButton(tok, IconMore, "更多操作")
							if moreBtn.Clicked() {
								if st.bookMenuOpen && st.bookMenuID == book.ID {
									st.bookMenuOpen = false
									st.bookMenuID = ""
								} else {
									st.bookMenuID = book.ID
									st.bookMenuOpen = true
								}
							}
							if st.bookMenuID == book.ID {
								v.Menu(moreBtn, &st.bookMenuOpen, func(menu *v.MenuItems) {
									renderBookActionMenu(menu, st, book, act)
								})
							}
						})
						v.ContextMenu(row, func(menu *v.MenuItems) {
							renderBookActionMenu(menu, st, book, act)
						})
					}
				})
			})
			renderBookModals(tok, st, act)
			return
		}

		// "正在精读" spotlight: a compact 3D hardcover with progress and the next
		// three actions, sized to leave the shelf grid visible above the fold.
		if len(filtered) >= 4 {
			cur := filtered[0]
			cs := BookCoverStyleByIndex(cur.ID, 0)
			stage := PaperSurface(tok, v.Row().PadX(20).PadY(14).Gap(22).Items(v.Center), tok.RadiusStage)
			stage.Children(func() {
				cover := v.Column().Width(96).Height(136).Shrink(0).Background(cs.Bg).Radius(8).
					PadSides(9, 12, 12, 24).PadY(12).Gap(4).Hit(v.ID(), "打开正在精读："+cur.Title)
				cover = cover.Transition().Hover(v.Look{}.Background(cs.Bg)).Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.55)))
				cover.Children(func() {
					v.Text("ARDEA · 精装").FontSize(7).Weight(gfx.WeightMedium).Color(cs.AuthorColor.WithAlpha(0.72)).Shrink(0)
					v.Wrap(TruncateLabel(cur.Title, 14)).FontSize(12).Weight(gfx.WeightSemibold).Color(cs.TitleColor).LineHeight(15)
					v.Text(TruncateLabel(orDefault(cur.Author, "未知作者"), 12)).FontSize(8.5).Color(cs.AuthorColor)
					v.Spacer()
					v.Row().Items(v.Center).Children(func() {
						v.Row().Background(cs.PillBg).Radius(3).PadX(4).PadY(1).Children(func() {
							v.Text(strings.ToUpper(orDefault(cur.Format, "BOOK"))).FontSize(7.5).Weight(gfx.WeightMedium).Color(cs.PillFg)
						})
						v.Spacer()
						v.Text(fmt.Sprintf("%d 章", cur.Sections)).FontSize(8).Color(cs.AuthorColor)
					})
				})
				cover.DrawOver(func(dc *v.DrawContext) {
					drawBookCoverDepth(tok, dc, cs, dc.State.Hovered)
					drawBookArtwork(dc.Canvas, gfx.Rect{X: dc.Rect.X + 18, Y: dc.Rect.Y + 50, Width: dc.Rect.Width - 28, Height: dc.Rect.Height - 64}, cs.ArtworkKind, cs.LineColor.WithAlpha(0.42))
				})
				if cover.Clicked() && act.OnReadBook != nil {
					act.OnReadBook(cur.ID)
				}

				v.Column().Grow(1).Shrink(1).Gap(5).Children(func() {
					v.Row().Gap(6).Items(v.Center).Children(func() {
						Pill("正在精读", tok.AccentSoft, tok.AccentText)
						if cur.LowText {
							Pill("扫描件", tok.AmberSoft, tok.Amber)
						}
						v.Text(TruncateLabel(orDefault(cur.Author, "未知作者"), 22) + "  ·  " + orDefault(strings.ToUpper(cur.Format), "BOOK")).FontSize(11.5).Color(tok.TextMuted).Shrink(1).Ellipsis()
					})
					v.Wrap(TruncateLabel(cur.Title, 46)).FontSize(20).Weight(gfx.WeightSemibold).Color(tok.Text).LineHeight(25)
					pct := 0
					if cur.Sections > 0 {
						pct = int(float32(cur.CardCount) / float32(cur.Sections) * 100)
						if pct > 100 {
							pct = 100
						}
					}
					v.Row().Items(v.Center).Gap(10).Children(func() {
						v.Row().Width(160).Height(4).Radius(2).Background(tok.CardAlt).Draw(func(d *v.DrawContext) {
							if d == nil || d.Rect.Width <= 0 {
								return
							}
							w := d.Rect.Width * float32(pct) / 100
							if w > 0 {
								d.Canvas.Rounded(gfx.Rect{X: d.Rect.X, Y: d.Rect.Y, Width: w, Height: d.Rect.Height}, 2, tok.Accent)
							}
						})
						v.Text(fmt.Sprintf("%d%% 已整理 · %d/%d 章", pct, cur.CardCount, cur.Sections)).FontSize(11).Color(tok.TextFaint)
					})
					v.Row().Gap(6).Items(v.Center).Children(func() {
						if v.Button("继续精读").XSmall().Primary().Clicked() && act.OnReadBook != nil {
							act.OnReadBook(cur.ID)
						}
						if v.Button("单书导图").XSmall().Outline().Clicked() && act.OnOpenMindmap != nil {
							act.OnOpenMindmap(cur.ID)
						}
						if v.Button("向本书提问").XSmall().Ghost().Clicked() && act.OnAskBook != nil {
							act.OnAskBook(cur.ID)
						}
					})
				})
			})
		}

		v.Scroll().Grow(1).Children(func() {
			v.Grid(188).Gap(20).Children(func() {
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
					sugLabel := bookSuggestionBadgeLabel(book)
					sugClicked := false
					v.Key("book:" + book.ID)
					card := v.Column().Background(tok.Card).Border(1, tok.Border).Radius(tok.RadiusCard).Pad(12).Gap(10).Shadow(gfx.ShadowSM)
					card = card.Draw(func(d *v.DrawContext) {
						if d == nil || d.Rect.Width <= 4 {
							return
						}
						d.Canvas.Rounded(gfx.Rect{X: d.Rect.X + 8, Y: d.Rect.Y + 1, Width: d.Rect.Width - 16, Height: 1}, 0.5, tok.BorderSpec.WithAlpha(0.7))
					})
					card.Children(func() {
						// Portrait 3D hardcover: spine, page-edge stripes, gloss and hover sheen are painted
						// in DrawOver so the hit target stays the real book title used by tests and a11y.
						cover := v.Column().Background(cs.Bg).Radius(8).PadSides(10, 12, 12, 24).PadY(14).Gap(5).Height(208).Hit(v.ID(), book.Title)
						cover = cover.Transition().
							Hover(v.Look{}.Background(cs.Bg)).
							Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.55)))
						cover.Children(func() {
							v.Text("ARDEA · 精装").FontSize(8).Weight(gfx.WeightMedium).Color(cs.AuthorColor.WithAlpha(0.72)).Shrink(0)
							if book.LowText || sugLabel != "" {
								v.Flow().Gap(4).Children(func() {
									if book.LowText {
										v.Row().Background(gfx.RGBA(0, 0, 0, 0.24)).Radius(999).PadX(7).PadY(2).Hit(v.ID(), "扫描件提示").Tooltip("扫描件文字较少，可打开卡片下方按钮升级识别").Children(func() {
											v.Text("扫描件").FontSize(9.5).Weight(gfx.WeightMedium).Color(cs.TitleColor)
										})
									}
									if sugLabel != "" {
										v.Key("book-sug:" + book.ID)
										sugChip := v.Row().Background(gfx.RGBA(0, 0, 0, 0.24)).Radius(999).PadX(7).PadY(2).Items(v.Center).
											Hit(v.ID(), sugLabel).
											Tooltip("点击查看并采纳或忽略 AI 建议").
											Children(func() {
												v.Text(sugLabel).FontSize(9.5).Weight(gfx.WeightMedium).Color(cs.TitleColor)
											})
										if sugChip.Clicked() {
											sugClicked = true
											if act.OnSelectBook != nil {
												act.OnSelectBook(book.ID)
											}
										}
									}
								})
							}
							v.Wrap(TruncateLabel(book.Title, 22)).FontSize(14.5).Weight(gfx.WeightSemibold).Color(cs.TitleColor).LineHeight(19)
							v.Text(TruncateLabel(orDefault(book.Author, "未知作者"), 18)).FontSize(10.5).Color(cs.AuthorColor)
							v.Spacer()
							v.Row().Items(v.Center).Children(func() {
								v.Row().Background(cs.PillBg).Radius(4).PadX(6).PadY(2).Children(func() {
									v.Text(strings.ToUpper(orDefault(book.Format, "BOOK"))).FontSize(9.5).Weight(gfx.WeightMedium).Color(cs.PillFg)
								})
								v.Spacer()
								v.Text(fmt.Sprintf("%d 章", book.Sections)).FontSize(10).Color(cs.AuthorColor)
							})
						})
						cover.DrawOver(func(dc *v.DrawContext) {
							drawBookCoverDepth(tok, dc, cs, dc.State.Hovered)
							drawBookArtwork(dc.Canvas, gfx.Rect{X: dc.Rect.X + 24, Y: dc.Rect.Y + 70, Width: dc.Rect.Width - 36, Height: dc.Rect.Height - 92}, cs.ArtworkKind, cs.LineColor.WithAlpha(0.42))
						})
						if cover.Clicked() && !sugClicked && act.OnReadBook != nil {
							act.OnReadBook(book.ID)
						}
						v.ContextMenu(cover, func(menu *v.MenuItems) {
							renderBookActionMenu(menu, st, book, act)
						})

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
							v.Row().Gap(4).Items(v.Center).Children(func() {
								v.KeyInt(i)
								editBtn := v.Button("编辑").XSmall()
								if st.ClassBookID == book.ID {
									editBtn = editBtn.Secondary()
								} else {
									editBtn = editBtn.Outline()
								}
								if editBtn.Grow(1).Clicked() && act.OnSelectBook != nil {
									act.OnSelectBook(book.ID)
								}
								if v.Button("提问").XSmall().Outline().Grow(1).Clicked() && act.OnAskBook != nil {
									act.OnAskBook(book.ID)
								}
								v.Key("card-more:" + book.ID)
								moreBtn := IconButton(tok, IconMore, "更多操作")
								if moreBtn.Clicked() {
									if st.bookMenuOpen && st.bookMenuID == book.ID {
										st.bookMenuOpen = false
										st.bookMenuID = ""
									} else {
										st.bookMenuID = book.ID
										st.bookMenuOpen = true
									}
								}
								if st.bookMenuID == book.ID {
									v.Menu(moreBtn, &st.bookMenuOpen, func(menu *v.MenuItems) {
										renderBookActionMenu(menu, st, book, act)
									})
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
							// Subtle 3px reading progress bar.
							track := v.Row().Height(3).FillWidth().Background(tok.BorderSub).Radius(2).Draw(func(dc *v.DrawContext) {
								if dc == nil || pctFrac <= 0 {
									return
								}
								fillRect := gfx.Rect{X: dc.Rect.X, Y: dc.Rect.Y, Width: dc.Rect.Width * pctFrac, Height: dc.Rect.Height}
								dc.Canvas.Rounded(fillRect, 1.5, tok.Accent)
							})
							_ = track
						})
					})
				}
			})
		})
		renderBookModals(tok, st, act)
	})
}

// drawBookCoverDepth paints the spine, page edge, gloss and hover sheen that
// turn a flat editorial cover into a small hardcover lying on the shelf.
func drawBookCoverDepth(tok Tokens, dc *v.DrawContext, cs BookCoverStyle, hovered bool) {
	if dc == nil || dc.Rect.Width <= 0 || dc.Rect.Height <= 0 {
		return
	}
	r := dc.Rect
	// Top gloss: light catches the upper-left cover bevel.
	dc.Canvas.FillGradient(gfx.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height * 0.42}, 7, 135, []gfx.GradientStop{
		gfx.Stop(0, gfx.RGBA(255, 255, 255, 0.13)),
		gfx.Stop(1, gfx.RGBA(255, 255, 255, 0)),
	})
	// Left spine: 14px dark-to-sheen strip.
	spine := gfx.Rect{X: r.X, Y: r.Y + 1, Width: 14, Height: r.Height - 2}
	dc.Canvas.FillLinearGradient(spine, gfx.LinearGradient{
		Start: gfx.Point{X: spine.X, Y: spine.Y},
		End:   gfx.Point{X: spine.X + spine.Width, Y: spine.Y},
		From:  gfx.RGBA(0, 0, 0, 0.30),
		To:    gfx.RGBA(255, 255, 255, 0.14),
	})
	dc.Canvas.Fill(gfx.Rect{X: r.X + 14, Y: r.Y + 3, Width: 1, Height: r.Height - 6}, gfx.RGBA(255, 255, 255, 0.16))
	dc.Canvas.Fill(gfx.Rect{X: r.X + 15, Y: r.Y + 3, Width: 1, Height: r.Height - 6}, gfx.RGBA(0, 0, 0, 0.16))
	// Right page block: alternating paper stripes.
	const edgeW float32 = 9
	edge := gfx.Rect{X: r.X + r.Width - edgeW - 2, Y: r.Y + 3, Width: edgeW, Height: r.Height - 6}
	dc.Canvas.Rounded(edge, 1.5, gfx.RGBA(239, 236, 228, 0.95))
	for sy := edge.Y + 2; sy < edge.Y+edge.Height-1; sy += 3 {
		dc.Canvas.Fill(gfx.Rect{X: edge.X, Y: sy, Width: edge.Width, Height: 1}, gfx.RGBA(214, 209, 197, 0.9))
	}
	dc.Canvas.Fill(gfx.Rect{X: edge.X - 1, Y: edge.Y, Width: 1, Height: edge.Height}, gfx.RGBA(0, 0, 0, 0.14))
	// Bottom rounding shadow.
	dc.Canvas.FillGradient(gfx.Rect{X: r.X + 15, Y: r.Y + r.Height - 22, Width: r.Width - 27, Height: 20}, 0, 180, []gfx.GradientStop{
		gfx.Stop(0, gfx.RGBA(0, 0, 0, 0)),
		gfx.Stop(1, gfx.RGBA(0, 0, 0, 0.15)),
	})
	if !hovered || dc.Canvas.ReduceMotion() {
		return
	}
	// 650ms sheen sweep once per hover-pause window; only requests frames during the sweep.
	now := float32(dc.Canvas.Now().Seconds())
	cycle := now - float32(int(now/4))*4
	if cycle < 0 {
		cycle = 0
	}
	const sweep = 0.65
	if cycle < sweep {
		p := cycle / sweep
		bandW := float32(28)
		bandX := r.X + (r.Width-bandW)*p
		band := gfx.Rect{X: bandX, Y: r.Y + 6, Width: bandW, Height: r.Height - 12}
		dc.Canvas.FillGradient(band, 0, 28, []gfx.GradientStop{
			gfx.Stop(0, gfx.RGBA(255, 255, 255, 0)),
			gfx.Stop(0.5, gfx.RGBA(255, 255, 255, 0.24)),
			gfx.Stop(1, gfx.RGBA(255, 255, 255, 0)),
		})
		dc.Canvas.RequestFrame()
	}
}

func renderBookActionMenu(menu *v.MenuItems, st *LibraryViewState, book BookCard, act LibraryActions) {
	menu.Label(TruncateLabel(orDefault(book.Title, book.ID), 24))
	if menu.Item("精读原文").Icon(IconBook).Clicked() && act.OnReadBook != nil {
		act.OnReadBook(book.ID)
	}
	if menu.Item("查看结构（导图/矩阵）").Icon(IconMap).Clicked() && act.OnOpenMindmap != nil {
		act.OnOpenMindmap(book.ID)
	}
	if menu.Item("编辑书目与分类").Icon(IconEdit).Clicked() && act.OnSelectBook != nil {
		act.OnSelectBook(book.ID)
	}
	if menu.Item("围绕此书提问").Icon(IconSparkles).Clicked() && act.OnAskBook != nil {
		act.OnAskBook(book.ID)
	}
	if !book.IndexOnly && book.Sections > 0 {
		if menu.Item("AI 整理本书").Icon(IconSparkles).Clicked() {
			openOrganizeModal(st, []string{book.ID}, FormatBookTitle(TruncateLabel(book.Title, 24)))
		}
	}
	if menu.Item("重新识别章节结构").Icon(IconRefresh).Clicked() && act.OnReparseBook != nil {
		act.OnReparseBook(book.ID)
	}
	menu.Separator()
	if menu.Item("删除书籍").Icon(IconTrash).Destructive().Clicked() {
		st.DeleteBookID = book.ID
		st.DeleteBookTitle = book.Title
	}
}

func renderBookModals(tok Tokens, st *LibraryViewState, act LibraryActions) {
	if book := findBookCard(st.Books, st.ClassBookID); book != nil {
		renderClassificationModal(tok, st, book, act)
	}
	if strings.TrimSpace(st.DeleteBookID) != "" {
		renderDeleteBookModal(tok, st, act)
	}
	if st.OrganizeModalOpen {
		renderOrganizeModal(tok, st, act)
	}
	if st.ShowUnmatched {
		renderUnmatchedWorksModal(tok, st)
	}
}

func openOrganizeModal(st *LibraryViewState, bookIDs []string, label string) {
	st.OrganizeTargetIDs = append([]string(nil), bookIDs...)
	st.OrganizeTargetLabel = label
	st.OrganizeMode = NormalizeBuildMode(st.OrganizeMode)
	st.OrganizeEstimate = ""
	st.OrganizeModalOpen = true
}

func renderLibraryOrganizeBanner(tok Tokens, st *LibraryViewState, act LibraryActions) {
	if st.Building {
		v.Key("lib-build-banner")
		v.Column().Background(tok.AccentSoft).Border(1, tok.Accent).Radius(9).PadX(14).PadY(10).Gap(6).Children(func() {
			v.Row().Gap(8).Items(v.Center).Children(func() {
				v.Icon(IconSparkles).Size(14, 14).Color(tok.AccentText)
				v.Text(orDefault(st.BuildStage, "正在进行 AI 整理…")).FontSize(12).Bold().Color(tok.AccentText).Grow(1).Ellipsis()
				if act.OnCancelBuild != nil {
					if v.Button("停止").XSmall().Outline().Clicked() {
						act.OnCancelBuild()
					}
				}
			})
			v.Progress(st.BuildProgress).FillWidth()
		})
		return
	}
	if st.OrganizeBannerDismissed {
		return
	}
	var unorganized []string
	for _, b := range st.Books {
		if b.Sections > 0 && b.CardCount == 0 && !b.IndexOnly {
			unorganized = append(unorganized, b.ID)
		}
	}
	if len(unorganized) == 0 {
		return
	}
	v.Key("lib-organize-banner")
	if !st.HasModels {
		v.Flow().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(9).PadX(14).PadY(9).Gap(8).Items(v.Center).Children(func() {
			v.Text("当前为离线阅读模式（已支持精读、批注与关键词搜索）；配置 AI 模型后可开启智能整理与问答。").FontSize(12).Color(tok.TextMuted).Grow(1)
			if act.OnOpenModelSettings != nil {
				if v.Button("配置 AI 模型").XSmall().Outline().Clicked() {
					act.OnOpenModelSettings()
				}
			}
			if v.Button("忽略").XSmall().Ghost().Clicked() {
				st.OrganizeBannerDismissed = true
			}
		})
		return
	}
	v.Flow().Background(tok.AccentSoft).Border(1, tok.Border).Radius(9).PadX(14).PadY(9).Gap(8).Items(v.Center).Children(func() {
		v.Icon(IconSparkles).Size(14, 14).Color(tok.AccentText)
		v.Text(fmt.Sprintf("有 %d 本书尚未由 AI 整理，整理后可自动生成 Wiki 与知识地图。", len(unorganized))).FontSize(12).Color(tok.AccentText).Grow(1)
		if v.Button("AI 整理未处理书籍").XSmall().Secondary().Clicked() {
			openOrganizeModal(st, unorganized, fmt.Sprintf("%d 本未整理书籍", len(unorganized)))
		}
		if IconButton(tok, IconClose, "暂不提示").Clicked() {
			st.OrganizeBannerDismissed = true
		}
	})
}

func renderOrganizeModal(tok Tokens, st *LibraryViewState, act LibraryActions) {
	open := true
	st.OrganizeMode = NormalizeBuildMode(st.OrganizeMode)
	targetLabel := orDefault(st.OrganizeTargetLabel, "所选书籍")
	v.Modal(&open, "AI 整理书籍", v.ModalSpec{Width: 480}, func() {
		v.Column().FillWidth().Gap(10).Children(func() {
			v.Wrap("整理对象：" + targetLabel).FontSize(13).Bold().Color(tok.Text)
			if !st.HasModels {
				v.Column().Background(tok.WarnBg).Border(1, tok.WarnFg).Radius(8).Pad(10).Gap(6).Children(func() {
					v.Wrap("尚未配置对话模型，无法开始 AI 整理。").FontSize(12).Color(tok.WarnFg)
					if act.OnOpenModelSettings != nil {
						if v.Button("前往配置 AI 模型").XSmall().Outline().Clicked() {
							open = false
							act.OnOpenModelSettings()
						}
					}
				})
				return
			}
			v.Column().Gap(6).Children(func() {
				v.Text("整理深度").FontSize(12).Bold().Color(tok.TextMuted)
				v.Choice(&st.OrganizeMode, []string{"inspect", "full", "deep"}, BuildModeLabel)
				v.Wrap(BuildModeHint(st.OrganizeMode)).FontSize(11.5).Color(tok.TextMuted)
			})
			if strings.TrimSpace(st.OrganizeEstimate) != "" {
				v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).PadX(10).PadY(8).Children(func() {
					v.Wrap(st.OrganizeEstimate).FontSize(12).Color(tok.Text)
				})
			}
			if st.OrganizeBusy {
				v.Text("正在计算预估费用…").FontSize(11.5).Color(tok.TextMuted)
			}
		})
	}, func() {
		if v.Button("取消").Small().Ghost().Clicked() {
			open = false
		}
		if st.HasModels {
			if v.Button("预估费用").Small().Outline().Disabled(st.Building || st.OrganizeBusy).Clicked() && act.OnOrganizeBooks != nil {
				st.OrganizeBusy = true
				act.OnOrganizeBooks(st.OrganizeTargetIDs, st.OrganizeMode, true)
			}
			if v.Button("开始整理").Icon(IconSparkles).Small().Disabled(st.Building).Clicked() && act.OnOrganizeBooks != nil {
				ids := append([]string(nil), st.OrganizeTargetIDs...)
				mode := st.OrganizeMode
				open = false
				act.OnOrganizeBooks(ids, mode, false)
			}
		}
	})
	if !open {
		st.OrganizeModalOpen = false
		st.OrganizeBusy = false
	}
}

func renderUnmatchedWorksModal(tok Tokens, st *LibraryViewState) {
	open := true
	v.Modal(&open, "延伸书单 · 书中常提及", v.ModalSpec{Width: 520}, func() {
		v.Column().FillWidth().Gap(8).Children(func() {
			v.Wrap("以下著作在你已整理的藏书中被反复提及，但尚未收入书库，可作为接下来的阅读线索。").FontSize(12).Color(tok.TextMuted)
			v.Scroll().MaxHeight(340).FillWidth().Children(func() {
				v.Column().Gap(6).Children(func() {
					for i, uw := range st.UnmatchedWorks {
						item := uw
						v.Key("lib-unmatched:" + strconv.Itoa(i))
						v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(7).PadX(12).PadY(8).Gap(8).Items(v.Center).Children(func() {
							Pill(fmt.Sprintf("%d 本书 · %d 次", item.BookCount, item.MentionCount), tok.WarnBg, tok.WarnFg)
							v.Column().Gap(2).Grow(1).Shrink(1).Children(func() {
								v.Text(TruncateLabel(item.Surface, 40)).FontSize(12.5).Bold().Color(tok.Text).Ellipsis()
								if len(item.SampleBooks) > 0 {
									v.Wrap("提及书目：" + strings.Join(item.SampleBooks, "、")).FontSize(11).Color(tok.TextMuted)
								}
							})
						})
					}
				})
			})
		})
	}, func() {
		if v.Button("关闭").Small().Outline().Clicked() {
			open = false
		}
	})
	if !open {
		st.ShowUnmatched = false
	}
}

func renderDeleteBookModal(tok Tokens, st *LibraryViewState, act LibraryActions) {
	open := true
	title := orDefault(st.DeleteBookTitle, st.DeleteBookID)
	v.Modal(&open, "删除书籍", v.ModalSpec{Width: 420}, func() {
		v.Column().FillWidth().Gap(8).Children(func() {
			v.Wrap("确认删除" + FormatBookTitle(TruncateLabel(title, 36)) + "及其本地索引？").FontSize(13.5).Bold().Color(tok.Text)
			v.Wrap("此操作将移除该书的源文件、检索索引与未经过人工编辑的来源页；已人工编辑或锁定的 Wiki 内容会保留。").FontSize(12).Color(tok.TextMuted)
		})
	}, func() {
		if v.Button("取消").Small().Ghost().Clicked() {
			open = false
		}
		if v.Button("确认删除").Small().Danger().Clicked() {
			targetID := st.DeleteBookID
			st.DeleteBookID = ""
			st.DeleteBookTitle = ""
			open = false
			if act.OnDeleteBook != nil {
				act.OnDeleteBook(targetID)
			}
		}
	})
	if !open {
		st.DeleteBookID = ""
		st.DeleteBookTitle = ""
	}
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

// FormatBookCoverageText formats AI organization progress in reader-friendly Chinese.
func FormatBookCoverageText(cardCount, sections int) string {
	if sections <= 0 {
		return "待解析章节"
	}
	if cardCount <= 0 {
		return "仅原文可读"
	}
	if cardCount < sections {
		return fmt.Sprintf("已整理 %d/%d 章", cardCount, sections)
	}
	return fmt.Sprintf("已整理 · %d 章", sections)
}

// bookCoverageText renders real S1 card extraction coverage from ListBookStats.
func bookCoverageText(book BookCard) string {
	return FormatBookCoverageText(book.CardCount, book.Sections)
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
			v.Text("筛选书库").FontSize(12).Bold().Color(tok.Text)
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
				Pill(fmt.Sprintf("已按「%s」筛选（%d 本，同步生效）", orDefault(st.FocusLabel, "当前条件"), len(scoped)), tok.AccentSoft, tok.AccentText)
				if v.Button("清除筛选").XSmall().Ghost().Clicked() && act.OnClearFocus != nil {
					act.OnClearFocus()
				}
			} else {
				v.Text(fmt.Sprintf("%d 本藏书", len(scoped))).FontSize(11).Color(tok.TextMuted)
			}
			v.Spacer()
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
				openEditShelf := func() {
					st.ShelfEditorOpen = true
					st.ShelfEditID = sh.ID
					st.ShelfName = sh.Name
					st.ShelfTagsAll = strings.Join(sh.Scope.TagsAll, ", ")
					st.ShelfTagsAny = strings.Join(sh.Scope.TagsAny, ", ")
					st.ShelfExcludeTags = strings.Join(sh.Scope.ExcludeTags, ", ")
					st.ShelfProfiles = strings.Join(sh.Scope.Profiles, ", ")
					st.ShelfStatus = ""
				}
				renderShelfMenu := func(menu *v.MenuItems) {
					if menu.Item("聚焦此书架").Clicked() && act.OnFocusScope != nil {
						act.OnFocusScope(sh.Scope, orDefault(sh.Name, sh.ID))
					}
					if menu.Item("编辑书架").Icon(IconEdit).Clicked() {
						openEditShelf()
					}
					menu.Separator()
					if menu.Item("删除书架").Icon(IconTrash).Destructive().Clicked() && act.OnDeleteShelf != nil {
						act.OnDeleteShelf(sh.ID)
					}
				}
				v.Key("focus-shelf-" + strconv.Itoa(si))
				chip := v.Row().Background(bg).Border(1, bd).Radius(6).PadSides(3, 3, 3, 8).Gap(2).Items(v.Center).Hit(v.ID(), sh.Name).Children(func() {
					t := v.Text(orDefault(sh.Name, sh.ID)).FontSize(11.5).Color(fg)
					if active {
						t.Bold()
					}
					v.Key("shelf-more:" + sh.ID)
					sMore := IconButton(tok, IconMore, "书架操作")
					if sMore.Clicked() {
						if st.shelfMenuOpen && st.shelfMenuID == sh.ID {
							st.shelfMenuOpen = false
							st.shelfMenuID = ""
						} else {
							st.shelfMenuID = sh.ID
							st.shelfMenuOpen = true
						}
					}
					if st.shelfMenuID == sh.ID {
						v.Menu(sMore, &st.shelfMenuOpen, renderShelfMenu)
					}
				})
				if chip.Clicked() && act.OnFocusScope != nil {
					act.OnFocusScope(sh.Scope, orDefault(sh.Name, sh.ID))
				}
				v.ContextMenu(chip, renderShelfMenu)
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
			v.Text("多个标签用逗号分隔；留空表示不限").FontSize(10.5).Color(tok.TextFaint)
			v.Spacer()
			if strings.TrimSpace(st.ShelfStatus) != "" {
				v.Text(st.ShelfStatus).FontSize(10.5).Color(tok.TextMuted)
			}
		})
		v.Row().Gap(6).Items(v.Center).Children(func() {
			v.TextField(&st.ShelfName, "书架名称", "书架名称").Width(140)
			v.TextField(&st.ShelfTagsAll, "全部标签", "同时包含标签（如 哲学/伦理）").Grow(1)
			v.TextField(&st.ShelfTagsAny, "任一标签", "包含任一标签").Grow(1)
		})
		v.Flow().Gap(5).Items(v.Center).Children(func() {
			v.Text("书籍体裁").FontSize(10.5).Color(tok.TextFaint)
			curProfiles := splitCommaList(st.ShelfProfiles)
			for _, pf := range libraryProfileOptions {
				p := pf
				active := containsString(curProfiles, p)
				if scopeChip(tok, "shelf-pf:"+p, libraryProfileLabel(p), active) {
					next := toggleString(curProfiles, p)
					st.ShelfProfiles = strings.Join(next, ", ")
				}
			}
		})
		v.Row().Gap(6).Items(v.Center).Children(func() {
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

func bookSuggestionBadgeLabel(book BookCard) string {
	if len(book.SuggestedTags) > 0 {
		return "有建议标签"
	}
	if strings.TrimSpace(book.SuggestedProfile) != "" {
		return "有建议体裁"
	}
	return ""
}

func libraryProfileLabel(p string) string {
	switch p {
	case model.ProfileAcademic:
		return "学术专论"
	case model.ProfileFiction:
		return "文学虚构"
	case model.ProfileReference:
		return "工具参考书"
	case model.ProfilePrimarySource:
		return "原典史料"
	default:
		return "非虚构论著"
	}
}

func libraryProfileDescription(p string) string {
	switch p {
	case model.ProfileAcademic:
		return "论文与学术著作：侧重研究方法、实证依据与密集脚注归属"
	case model.ProfileFiction:
		return "小说与叙事文学：侧重人物关系、叙事视角与母题意象，不强行拆成学术命题"
	case model.ProfileReference:
		return "手册与词典：侧重术语定义、架构权衡与条目精确检索"
	case model.ProfilePrimarySource:
		return "一手文献与书信：侧重原文忠实分段、注释剥离与跨译本对照"
	default:
		return "社科 / 哲学 / 历史 / 评论：侧重核心论点、论敌批驳与作者立场区分"
	}
}

func renderClassificationModal(tok Tokens, st *LibraryViewState, book *BookCard, act LibraryActions) {
	if strings.TrimSpace(st.ClassProfile) == "" {
		st.ClassProfile = model.ProfileNonfiction
	}
	open := true
	showAdv := st.ClassShowAdvanced || strings.TrimSpace(st.ClassWorkID) != "" || st.ClassIndexOnly
	v.Modal(&open, "编辑书籍信息", v.ModalSpec{Width: 560}, func() {
		v.Scroll().MaxHeight(520).FillWidth().Children(func() {
			v.Column().FillWidth().Gap(10).Children(func() {
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Text(FormatBookTitle(TruncateLabel(book.Title, 32))).FontSize(12.5).Bold().Color(tok.TextMuted).Grow(1).Ellipsis()
					if st.ClassTagSource == model.TagSourceHuman {
						Pill("已手动确认", tok.DirectBg, tok.DirectFg)
					} else if st.ClassTagSource == model.TagSourceAISuggested {
						Pill("AI 建议 · 待确认", tok.WarnBg, tok.WarnFg)
					}
				})
				if len(st.ClassSuggestedTags) > 0 || strings.TrimSpace(st.ClassSuggestedProfile) != "" {
					parts := []string{}
					if len(st.ClassSuggestedTags) > 0 {
						parts = append(parts, "标签 "+strings.Join(st.ClassSuggestedTags, ", "))
					}
					if st.ClassSuggestedProfile != "" {
						parts = append(parts, "体裁 "+libraryProfileLabel(st.ClassSuggestedProfile))
					}
					v.Column().Background(tok.WarnBg).Border(1, tok.BorderSub).Radius(8).PadX(10).PadY(8).Gap(6).Children(func() {
						v.Wrap("AI 建议：" + strings.Join(parts, " · ") + "（不会自动覆盖人工分类）").FontSize(11.5).Color(tok.WarnFg)
						v.Row().Gap(6).Items(v.Center).Children(func() {
							v.Spacer()
							if v.Button("忽略建议").XSmall().Ghost().Clicked() && act.OnSaveClassification != nil {
								act.OnSaveClassification(st.ClassBookID, model.BookClassification{
									Title:     st.ClassTitle,
									Author:    st.ClassAuthor,
									WorkID:    st.ClassWorkID,
									IndexOnly: st.ClassIndexOnly,
									Profile:   st.ClassProfile,
									Tags:      st.ClassTags,
								})
							}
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
					})
				}
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Text("书名").FontSize(11).Color(tok.TextFaint)
					v.TextField(&st.ClassTitle, "书名", "书名").Grow(1)
					v.Text("作者").FontSize(11).Color(tok.TextFaint)
					v.TextField(&st.ClassAuthor, "作者", "作者").Width(150)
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
					addTag := func() {
						input := strings.TrimSpace(st.ClassTagInput)
						if input == "" {
							return
						}
						var parts []string
						for _, p := range strings.Split(input, ",") {
							if p = strings.TrimSpace(p); p != "" {
								parts = append(parts, p)
							}
						}
						st.ClassTags = model.NormalizeTags(append(st.ClassTags, parts...))
						st.ClassTagInput = ""
					}
					tagField := v.TextField(&st.ClassTagInput, "", "添加标签（支持 / 层级，如 历史/罗马史）").Grow(1)
					if tagField.Submitted() {
						addTag()
					}
					if v.Button("添加标签").Small().Outline().Clicked() {
						addTag()
					}
				})
				v.Column().Gap(4).Children(func() {
					v.Row().Gap(8).Items(v.Center).Children(func() {
						v.Text("书籍体裁 / 抽取策略").FontSize(11.5).Color(tok.TextMuted)
						v.Select(&st.ClassProfile, libraryProfileOptions, libraryProfileLabel).Width(220)
					})
					v.Wrap(libraryProfileDescription(st.ClassProfile)).FontSize(11).Color(tok.TextFaint)
				})
				v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).Pad(10).Gap(6).Children(func() {
					v.Row().Gap(8).Items(v.Center).Children(func() {
						v.Text("阅读方式（阅读棱镜）").FontSize(11.5).Bold().Color(tok.Text)
						v.Select(&st.ClassPrimaryLens, ReadingLensOptions, ReadingLensLabel).Width(220)
					})
					v.Wrap(ReadingLensDescription(st.ClassPrimaryLens)).FontSize(11).Color(tok.TextMuted)
					if sug := strings.TrimSpace(st.ClassSuggestedLens); sug != "" && sug != strings.TrimSpace(st.ClassPrimaryLens) {
						v.Row().Background(tok.WarnBg).Radius(6).PadX(8).PadY(6).Gap(8).Items(v.Center).Children(func() {
							v.Wrap("预读分析建议阅读方式：「" + ReadingLensLabel(sug) + "」").FontSize(11).Color(tok.WarnFg).Grow(1)
							if v.Button("采纳阅读方式").XSmall().Outline().Clicked() {
								st.ClassPrimaryLens = sug
								if act.OnSaveBookLens != nil {
									act.OnSaveBookLens(st.ClassBookID, st.ClassPrimaryLens, st.ClassSecondaryLenses)
								}
							}
						})
					}
					v.Flow().Gap(5).Items(v.Center).Children(func() {
						v.Text("辅助视角").FontSize(10.5).Color(tok.TextFaint)
						for _, opt := range ReadingLensOptions[1:] {
							l := opt
							if l == st.ClassPrimaryLens {
								continue
							}
							selected := false
							for _, s := range st.ClassSecondaryLenses {
								if s == l {
									selected = true
									break
								}
							}
							lbl := ReadingLensLabel(l)
							btn := v.Button(lbl).XSmall()
							if selected {
								btn = btn.Secondary()
							} else {
								btn = btn.Outline()
							}
							if btn.Clicked() {
								if selected {
									var next []string
									for _, s := range st.ClassSecondaryLenses {
										if s != l {
											next = append(next, s)
										}
									}
									st.ClassSecondaryLenses = next
								} else {
									st.ClassSecondaryLenses = append(st.ClassSecondaryLenses, l)
								}
							}
						}
					})
				})
				advArrow := "▸"
				if showAdv {
					advArrow = "▾"
				}
				v.Key("class-adv-toggle")
				if v.Button(advArrow + " 更多档案选项").XSmall().Ghost().Clicked() {
					st.ClassShowAdvanced = !showAdv
				}
				if showAdv {
					v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).Pad(10).Gap(8).Children(func() {
						v.Column().Gap(3).Children(func() {
							v.Text("同名作品归并").FontSize(11).Color(tok.TextMuted)
							v.TextField(&st.ClassWorkID, "同名作品归并", "不同译本或版本填相同名称即可归并").FillWidth()
						})
						v.Switch(&st.ClassIndexOnly, "仅作目录检索（不逐章提取 Wiki）")
						if act.OnReparseBook != nil {
							v.Row().Gap(8).Items(v.Center).Children(func() {
								if v.Button("重新识别章节结构").Small().Outline().Clicked() {
									act.OnReparseBook(st.ClassBookID)
								}
								v.Text("源文件目录解析不准确时使用").FontSize(11).Color(tok.TextFaint)
							})
						}
					})
				}
				if strings.TrimSpace(st.ClassStatus) != "" {
					v.Text(st.ClassStatus).FontSize(11.5).Color(tok.TextMuted)
				}
			})
		})
	}, func() {
		if v.Button("保存分类").Icon(IconCheck).Small().Clicked() && act.OnSaveClassification != nil {
			act.OnSaveClassification(st.ClassBookID, model.BookClassification{
				Title:           st.ClassTitle,
				Author:          st.ClassAuthor,
				WorkID:          st.ClassWorkID,
				IndexOnly:       st.ClassIndexOnly,
				Profile:         st.ClassProfile,
				Tags:            st.ClassTags,
				PrimaryLens:     st.ClassPrimaryLens,
				SecondaryLenses: append([]string(nil), st.ClassSecondaryLenses...),
			})
			if act.OnSaveBookLens != nil {
				act.OnSaveBookLens(st.ClassBookID, st.ClassPrimaryLens, st.ClassSecondaryLenses)
			}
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
	if !open {
		st.ClassBookID = ""
		st.ClassConfirmDelete = false
		st.ClassShowAdvanced = false
		st.ClassStatus = ""
	}
}
