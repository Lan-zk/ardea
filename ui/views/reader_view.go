package views

import (
	"fmt"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// ReaderChapter represents one chapter/section entry in the Reader left sidebar.
type ReaderChapter struct {
	SectionID string
	Title     string
	Order     int
}

// ReaderPassage preserves the source BlockID/Locations mapping for a displayed passage.
type ReaderPassage struct {
	BlockID   string
	RawText   string
	PageLabel string
	SectionID string
	Locations []model.BlockLocation
	Blocks    []model.Block
}

// ReaderFootnote is one chapter-level footnote loaded from the metadata store.
type ReaderFootnote struct {
	BlockID   string
	Label     string
	Text      string
	PageLabel string
}

// PagePreviewState holds an async-rendered original PDF page bitmap.
type PagePreviewState struct {
	BookID    string
	PageIndex int
	PNG       []byte
	Bitmap    gfx.Bitmap
	Width     int
	Height    int
	Zoom      float32
	Ready     bool
	Loading   bool
	Error     string
}

// ReaderViewState holds state for the clean 2-column Original Source Reader.
type ReaderViewState struct {
	BookID        string
	BookTitle     string
	BookOrganized bool
	RevisionID    string
	SectionID     string
	SectionTitle  string
	TOCCollapsed  bool
	Window        int
	Highlight     string
	TargetBlockID string
	Chapters      []ReaderChapter
	Passages      []string
	PassageBlocks []ReaderPassage
	ListState     v.ListState
	PassageMDs    []MarkdownBlockState

	// ScrollToPassage requests a one-shot programmatic scroll to ScrollPassage.
	ScrollToPassage bool
	ScrollPassage   int

	// Chapter footnotes and in-chapter find state.
	Footnotes           []ReaderFootnote
	FootnotesCollapsed  bool
	FootnoteList        v.ListState
	FootnoteScroll      bool
	FootnoteScrollIndex int
	HighlightFootnoteID string
	FindQuery           string
	FindMatch           int
	FindOpen            bool
	ToolsOpen           bool
	FocusFindPending    bool
	TOCQuery            string
	TOCTab              string // "chapters" | "bookmarks"
	Bookmarks           []Bookmark
	CurrentBookmarked   bool

	SelectedPassage int
	SelectionQuote  string
	BookIsPDF       bool
	PDFPageIndex    int
	PDFPageCount    int
	PDFPageLabel    string
	PDFCanPreview   bool
	PagePreview     PagePreviewState

	LowText        bool
	OCRPluginID    string
	OCRPluginName  string
	OCRPluginHint  string
	OCRNeedsConfig bool
	OCR            *BookOCRState

	// Synoptic dual-pane comparison (second book/edition or Wiki page).
	CompareOpen          bool
	CompareSplit         v.SplitterState
	CompareMode          string // "book" | "wiki"
	CompareBookID        string
	CompareBookTitle     string
	CompareRevisionID    string
	CompareSectionID     string
	CompareSectionTitle  string
	CompareChapters      []ReaderChapter
	ComparePassages      []string
	ComparePassageBlocks []ReaderPassage
	ComparePassageMDs    []MarkdownBlockState
	CompareList          v.ListState
	CompareScrollTo      bool
	CompareScrollPassage int
	CompareWikiSlug      string
	CompareWikiTitle     string
	CompareWikiMarkdown  string
	CompareWikiMD        MarkdownBlockState
	CompareBooks         []BookChoice
	CompareWikiPages     []BookChoice
	CompareError         string

	// Unified single-book workbench sub-view ("reader" | "structure" | "notes").
	BookSubView     string
	Mindmap         *BookMindmapViewState
	MindmapAct      BookMindmapActions
	NotesPages      []WikiItem
	NotesActiveSlug string
	NotesTitle      string
	NotesMarkdown   string
	NotesAnchorMap  map[string]string
	NotesMD         MarkdownBlockState

	previewLayout pdfPreviewLayout

	// Reader AA typography popover state.
	AAPopoverOpen    bool
	ReaderFontSize   float32
	ReaderLineHeight float32

	// optical focus glow fade state (seconds on canvas clock)
	focusGlowTarget string
	focusGlowStart  float64
}

// RenderReaderAAPopover renders the Apple Books-style AA typography adjustment popover.
func RenderReaderAAPopover(tok Tokens, st *ReaderViewState) {
	if st.ReaderFontSize < 14 || st.ReaderFontSize > 20 {
		st.ReaderFontSize = 16.5
	}
	if st.ReaderLineHeight < 1.5 || st.ReaderLineHeight > 2.3 {
		st.ReaderLineHeight = 1.92
	}
	v.Column().Gap(12).FillWidth().Children(func() {
		v.Row().Items(v.Center).Children(func() {
			v.Text("字号").FontSize(12.5).Weight(gfx.WeightMedium).Color(tok.Text).Grow(1)
			v.Row().Gap(6).Items(v.Center).Children(func() {
				if v.Button("A-").XSmall().Outline().Disabled(st.ReaderFontSize <= 14).Clicked() {
					st.ReaderFontSize -= 0.5
					if st.ReaderFontSize < 14 {
						st.ReaderFontSize = 14
					}
				}
				v.Text(fmt.Sprintf("%.1f", st.ReaderFontSize)).FontSize(12).Mono().Color(tok.TextMuted).Width(34).TextCenter()
				if v.Button("A+").XSmall().Outline().Disabled(st.ReaderFontSize >= 20).Clicked() {
					st.ReaderFontSize += 0.5
					if st.ReaderFontSize > 20 {
						st.ReaderFontSize = 20
					}
				}
			})
		})
		v.Row().Height(1).FillWidth().Background(tok.BorderSub)
		v.Row().Items(v.Center).Children(func() {
			v.Text("行距").FontSize(12.5).Weight(gfx.WeightMedium).Color(tok.Text).Grow(1)
			v.Row().Background(tok.CardAlt).Radius(8).Pad(2).Gap(2).Children(func() {
				for _, lh := range []struct {
					val   float32
					label string
				}{
					{1.70, "紧凑"},
					{1.92, "标准"},
					{2.05, "舒展"},
				} {
					preset := lh
					active := st.ReaderLineHeight >= preset.val-0.05 && st.ReaderLineHeight <= preset.val+0.05
					bg, fg := tok.Clear, tok.TextMuted
					if active {
						bg, fg = tok.Elevated, tok.Text
					}
					v.Key("lh:" + preset.label)
					b := v.Row().Background(bg).Radius(6).PadX(8).PadY(4).Hit(v.ID(), preset.label)
					if active {
						b = b.Shadow(gfx.ShadowXS)
					}
					b = Interactive(tok, b)
					b.Children(func() {
						t := v.Text(preset.label).FontSize(11.5).Color(fg)
						if active {
							t.Weight(gfx.WeightSemibold)
						}
					})
					if b.Clicked() {
						st.ReaderLineHeight = preset.val
					}
				}
			})
		})
	})
}

type pdfPreviewLayout struct {
	aspect float32
	maxH   float32
	availW float32
	boxW   float32
	boxH   float32
}

func (l *pdfPreviewLayout) fit(availW float32) {
	if l.aspect <= 0 {
		l.aspect = 1
	}
	if availW <= 0 {
		availW = l.availW
	}
	if availW <= 0 {
		availW = 1
	}
	l.availW = availW
	maxH := l.maxH
	if maxH <= 0 {
		maxH = 160
	}
	w := availW
	h := w / l.aspect
	if h > maxH {
		h = maxH
		w = h * l.aspect
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	l.boxW, l.boxH = w, h
}

func (l *pdfPreviewLayout) MeasureWidth(*v.LayoutContext) float32 { return 0 }

func (l *pdfPreviewLayout) PlaceWidth(ctx *v.LayoutContext, b v.Rect) {
	l.fit(b.Width)
	if ctx.Count() > 0 {
		ctx.SetWidth(0, l.boxW)
		ctx.SetX(0, b.X+max((b.Width-l.boxW)*0.5, 0))
	}
}

func (l *pdfPreviewLayout) MeasureHeight(ctx *v.LayoutContext) float32 {
	if w := ctx.ContentWidth(); w > 0 {
		l.fit(w)
	}
	return l.boxH
}

func (l *pdfPreviewLayout) PlaceHeight(ctx *v.LayoutContext, b v.Rect) {
	if ctx.Count() > 0 {
		ctx.SetY(0, b.Y)
		ctx.SetHeight(0, l.boxH)
		ctx.SetX(0, b.X+max((b.Width-l.boxW)*0.5, 0))
	}
}

// ReaderActions wires Reader interactions to the app controller.
type ReaderActions struct {
	OnSelectChapter   func(sectionID string)
	OnWindowChange    func(delta int)
	OnBackToLibrary   func()
	OnToggleInspector func()
	OnSelectPassage   func(index int, selectedText string)
	OnQuotePassage    func(index int)
	OnPrevChapter     func()
	OnNextChapter     func()
	OnJumpPassage     func(index int)
	OnPinPassage      func(index int)
	OnAskPassage      func(index int)
	OnRenderPage      func(pageIndex int)
	OnStartBookOCR    func(bookID string)
	OnAdoptBookOCR    func()
	OnCancelBookOCR   func()
	OnKeepBookOCR     func()
	OnOpenOCRPlugins  func()

	OnToggleCompare        func()
	OnCompareMode          func(mode string)
	OnCompareSelectBook    func(bookID string)
	OnCompareSelectChapter func(sectionID string)
	OnComparePrevChapter   func()
	OnCompareNextChapter   func()
	OnCompareSelectWiki    func(slug string)
	OnToggleBookmark       func()
	OnJumpBookmark         func(bm Bookmark)
	OnDeleteBookmark       func(id string)
	OnOrganizeBook         func()
	OnOpenMindmap          func(bookID string)
	OnSelectBookSubView    func(sub string)
	OnSelectBookNoteSlug   func(slug string)
	OnOpenBookNoteInWiki   func(slug string)
	OnSelectBookNoteCite   func(anchorID string)
}

// RenderReader renders the unified single-book workbench (原文 / 结构 / 笔记).
func RenderReader(tok Tokens, st *ReaderViewState, act ReaderActions) {
	if st.Window <= 0 {
		st.Window = 2
	}
	if st.BookSubView == "" {
		st.BookSubView = "reader"
	}

	v.Column().Grow(1).FillHeight().Children(func() {
		if st.BookID != "" {
			if st.BookSubView == "structure" {
				RenderBookStructurePanel(tok, st.Mindmap, st.MindmapAct)
				return
			}
			if st.BookSubView == "notes" {
				renderBookNotesPanel(tok, st, act)
				return
			}
		}

		v.Row().Grow(1).FillHeight().Children(func() {
			if !st.TOCCollapsed {
				v.Column().Width(224).Shrink(0).Background(tok.GlassSidebar).PadX(14).PadY(14).Gap(8).FillHeight().Children(func() {
					v.Row().Items(v.Center).Children(func() {
						v.Text("目录").FontSize(13).Bold().Color(tok.Text).Grow(1)
						if v.Button("收起").Small().Ghost().Clicked() {
							st.TOCCollapsed = true
						}
						if v.Button("书架").Small().Ghost().Clicked() && act.OnBackToLibrary != nil {
							act.OnBackToLibrary()
						}
					})
					v.Text(TruncateLabel(orDefault(st.BookTitle, "未选择书籍"), 24)).FontSize(12).Bold().Color(tok.TextMuted)
					if st.TOCTab == "" {
						st.TOCTab = "chapters"
					}
					v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(7).Pad(2).Gap(2).Children(func() {
						if segBtnGrow(tok, "章节", st.TOCTab == "chapters") {
							st.TOCTab = "chapters"
						}
						if segBtnGrow(tok, fmt.Sprintf("书签 (%d)", len(st.Bookmarks)), st.TOCTab == "bookmarks") {
							st.TOCTab = "bookmarks"
						}
					})
					if st.TOCTab == "chapters" {
						v.Row().Gap(4).Items(v.Center).Children(func() {
							v.TextField(&st.TOCQuery, "筛选目录", "筛选章节...").Grow(1)
							if strings.TrimSpace(st.TOCQuery) != "" {
								if v.Button("").Icon(IconClose).IconOnly().XSmall().Ghost().Tooltip("清空目录筛选").Clicked() {
									st.TOCQuery = ""
								}
							}
						})
					}
					v.Row().Height(1).FillWidth().Background(tok.BorderSub)
					v.Scroll().Grow(1).Children(func() {
						v.Column().Gap(2).Children(func() {
							if st.TOCTab == "bookmarks" {
								if len(st.Bookmarks) == 0 {
									v.Wrap("暂无书签。阅读时点击「收藏书签」即可快速回到当前章节。").FontSize(11.5).Color(tok.TextMuted).Pad(6)
									return
								}
								for bi, bm := range st.Bookmarks {
									item := bm
									v.Key("bm:" + orDefault(item.ID, fmt.Sprintf("%d", bi)))
									label := orDefault(item.Label, orDefault(item.SectionTitle, item.SectionID))
									row := Interactive(tok, v.Row().Background(tok.Bg).Radius(8).PadSides(6, 4, 6, 10).Gap(4).Items(v.Center).Hit(v.ID(), label)).Children(func() {
										v.Column().Gap(1).Grow(1).Shrink(1).Children(func() {
											v.Text(TruncateLabel(label, 18)).FontSize(12).Color(tok.Text).Ellipsis()
											if strings.TrimSpace(item.BookTitle) != "" {
												v.Text(TruncateLabel(item.BookTitle, 18)).FontSize(10).Color(tok.TextFaint).Ellipsis()
											}
										})
										if v.Button("").Icon(IconClose).IconOnly().XSmall().Ghost().Tooltip("删除书签").Clicked() && act.OnDeleteBookmark != nil {
											act.OnDeleteBookmark(item.ID)
										}
									})
									if row.Clicked() && act.OnJumpBookmark != nil {
										act.OnJumpBookmark(item)
									}
								}
								return
							}
							if len(st.Chapters) == 0 {
								v.Text("暂无章节目录").FontSize(12).Color(tok.TextMuted)
								return
							}
							tq := strings.ToLower(strings.TrimSpace(st.TOCQuery))
							shown := 0
							for _, ch := range st.Chapters {
								item := ch
								title := orDefault(item.Title, item.SectionID)
								if tq != "" && !strings.Contains(strings.ToLower(title), tq) {
									continue
								}
								shown++
								selected := item.SectionID == st.SectionID
								bg, fg := tok.Bg, tok.TextMuted
								if selected {
									bg, fg = tok.Active, tok.Text
								}
								v.Key("ch:" + item.SectionID)
								row := Interactive(tok, v.Row().Background(bg).Radius(8).PadX(10).PadY(7).Hit(v.ID(), title)).Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.45)))
								if !selected {
									row = row.Hover(v.Look{}.Background(tok.Hover))
								}
								row.Children(func() {
									t := v.Text(TruncateLabel(title, 22)).FontSize(12).Color(fg)
									if selected {
										t.Weight(gfx.WeightSemibold)
									}
								})
								if row.Clicked() && act.OnSelectChapter != nil {
									act.OnSelectChapter(item.SectionID)
								}
							}
							if shown == 0 {
								v.Text("无匹配章节").FontSize(11.5).Color(tok.TextFaint).Pad(6)
							}
						})
					})
				})

				v.Row().Width(1).FillHeight().Background(tok.BorderSub)
			}

			if st.CompareOpen {
				if st.CompareSplit.Ratio <= 0 && st.CompareSplit.Pos <= 0 {
					st.CompareSplit = v.SplitterState{Pos: 380, Ratio: 0.56}
				}
				v.Row().Grow(1).FillHeight().Children(func() {
					v.Column().Width(st.CompareSplit.Pos).Shrink(0).FillHeight().Children(func() {
						renderReaderPrimary(tok, st, act, true)
					})
					v.Splitter(&st.CompareSplit).Mins(220, 220)
					v.Column().Grow(1).FillHeight().Children(func() {
						renderReaderComparePane(tok, st, act)
					})
				})
			} else {
				renderReaderPrimary(tok, st, act, false)
			}
		})
	})
}

func renderBookNotesPanel(tok Tokens, st *ReaderViewState, act ReaderActions) {
	if len(st.NotesPages) == 0 && strings.TrimSpace(st.NotesMarkdown) == "" {
		v.Column().Grow(1).FillWidth().Items(v.Center).Justify(v.Center).Pad(32).Children(func() {
			EmptyState(
				tok,
				IconWiki,
				"本书尚未生成读书笔记页",
				"对本书运行「整理成库」或「后台深研」后，可在此阅读按结构组织并附原典引文的书籍笔记与分节子页。",
				func() {
					if act.OnOrganizeBook != nil {
						if v.Button("AI 整理本书").Icon(IconSparkles).Small().Secondary().Clicked() {
							act.OnOrganizeBook()
						}
					}
				},
			)
		})
		return
	}
	v.Column().Grow(1).FillHeight().Background(tok.Bg).Children(func() {
		v.Flow().PadX(18).PadY(10).Gap(6).Items(v.Center).Background(tok.CardAlt).Children(func() {
			for i, pg := range st.NotesPages {
				item := pg
				label := orDefault(item.Title, item.Slug)
				if i == 0 {
					label = "总览"
				}
				v.Key("bnp:" + item.Slug)
				if segBtn(tok, TruncateLabel(label, 18), st.NotesActiveSlug == item.Slug) {
					st.NotesActiveSlug = item.Slug
					if act.OnSelectBookNoteSlug != nil {
						act.OnSelectBookNoteSlug(item.Slug)
					}
				}
			}
			v.Spacer()
			if st.NotesActiveSlug != "" && act.OnOpenBookNoteInWiki != nil {
				if v.Button("在 Wiki 中编辑").Icon(IconEdit).XSmall().Outline().Clicked() {
					act.OnOpenBookNoteInWiki(st.NotesActiveSlug)
				}
			}
		})
		v.Row().Height(1).FillWidth().Background(tok.BorderSub)
		v.Scroll().Grow(1).FillHeight().Children(func() {
			v.Column().PadX(32).PadY(22).Gap(12).MaxWidth(820).Children(func() {
				if strings.TrimSpace(st.NotesTitle) != "" {
					v.Text(st.NotesTitle).FontSize(18).Bold().Color(tok.Text)
				}
				RenderMarkdownBlock(tok, &st.NotesMD, "书籍笔记", orDefault(st.NotesMarkdown, "暂无正文内容。"), MarkdownBlockOpts{
					AnchorMap: st.NotesAnchorMap,
					OnClickCite: func(anchorID string) {
						if act.OnSelectBookNoteCite != nil {
							act.OnSelectBookNoteCite(anchorID)
						}
					},
					OnClickWiki: func(slug string) {
						if act.OnOpenBookNoteInWiki != nil {
							act.OnOpenBookNoteInWiki(slug)
						}
					},
				})
			})
		})
	})
}

func renderReaderPrimary(tok Tokens, st *ReaderViewState, act ReaderActions, compact bool) {
	padX := float32(32)
	if compact {
		padX = 16
	}
	v.Column().PadX(padX).PadY(22).Gap(12).Grow(1).FillHeight().Children(func() {
		ocrAct := BookOCRActions{
			OnStart:       act.OnStartBookOCR,
			OnAdopt:       act.OnAdoptBookOCR,
			OnCancel:      act.OnCancelBookOCR,
			OnKeep:        act.OnKeepBookOCR,
			OnOpenPlugins: act.OnOpenOCRPlugins,
		}
		if st.LowText && (st.OCR == nil || !st.OCR.Active() || (st.OCR.BookID != "" && st.OCR.BookID != st.BookID)) {
			RenderLowTextGuideEx(tok, st.BookID, LowTextOCRGuide{PluginName: st.OCRPluginName, TargetHint: st.OCRPluginHint, NeedsConfig: st.OCRNeedsConfig}, ocrAct)
		}
		if st.OCR != nil && st.OCR.Active() && (st.OCR.BookID == "" || st.OCR.BookID == st.BookID) {
			RenderBookOCRPanel(tok, st.OCR, ocrAct)
		}

		if len(st.Passages) == 0 {
			EmptyState(tok, IconBook, "尚未打开原典章节",
				"请从「书库」选择一本书，或从 Wiki 点击任意 [^n] 引文跳转至此精读原典上下文。", nil)
			return
		}

		renderPagePreview(tok, st, act)

		chIdx := -1
		for i, ch := range st.Chapters {
			if ch.SectionID == st.SectionID {
				chIdx = i
				break
			}
		}
		hasPrev := chIdx > 0
		hasNext := chIdx >= 0 && chIdx < len(st.Chapters)-1
		findMatches := ReaderFindMatches(st.Passages, st.FindQuery)
		if st.FindOpen || strings.TrimSpace(st.FindQuery) != "" {
			v.Row().Background(tok.GlassPill).Border(1, tok.Border).Radius(10).PadX(12).PadY(6).Gap(8).Items(v.Center).MaxWidth(832).Children(func() {
				v.Icon(IconSearch).Size(12.5, 12.5).Color(tok.TextFaint)
				findField := v.TextField(&st.FindQuery, "章节内查找", "章节内查找...").Grow(1)
				if st.FocusFindPending {
					findField.RequestFocus()
					st.FocusFindPending = false
				}
				findChanged := findField.Changed()
				findSubmitted := findField.Submitted()
				findMatches = ReaderFindMatches(st.Passages, st.FindQuery)
				if findChanged || findSubmitted {
					st.FindMatch = 0
				}
				if strings.TrimSpace(st.FindQuery) != "" {
					if len(findMatches) == 0 {
						v.Text("无匹配").FontSize(11).Color(tok.TextFaint)
					} else {
						matchPos := st.FindMatch
						if matchPos < 0 || matchPos >= len(findMatches) {
							matchPos = 0
						}
						v.Text(fmt.Sprintf("%d / %d", matchPos+1, len(findMatches))).FontSize(11).Mono().Color(tok.TextMuted)
						if findSubmitted && act.OnJumpPassage != nil {
							act.OnJumpPassage(findMatches[matchPos])
						}
						if v.Button("上一处").XSmall().Outline().Clicked() {
							n := (matchPos - 1 + len(findMatches)) % len(findMatches)
							st.FindMatch = n
							if act.OnJumpPassage != nil {
								act.OnJumpPassage(findMatches[n])
							} else {
								st.SelectedPassage = findMatches[n]
							}
						}
						if v.Button("下一处").XSmall().Outline().Clicked() {
							n := (matchPos + 1) % len(findMatches)
							st.FindMatch = n
							if act.OnJumpPassage != nil {
								act.OnJumpPassage(findMatches[n])
							} else {
								st.SelectedPassage = findMatches[n]
							}
						}
					}
				}
				if IconButton(tok, IconClose, "关闭查找").Clicked() {
					st.FindOpen = false
					st.FindQuery = ""
					st.FindMatch = 0
				}
			})
		}

		targetIdx := -1
		if st.TargetBlockID != "" {
			for i, meta := range st.PassageBlocks {
				if meta.BlockID == st.TargetBlockID {
					targetIdx = i
					break
				}
				for _, blk := range meta.Blocks {
					if blk.BlockID == st.TargetBlockID {
						targetIdx = i
						break
					}
				}
				if targetIdx >= 0 {
					break
				}
			}
		}
		fnTargetIdx := -1
		if st.HighlightFootnoteID != "" {
			for i, meta := range st.PassageBlocks {
				if meta.BlockID == st.HighlightFootnoteID {
					fnTargetIdx = i
					break
				}
				for _, blk := range meta.Blocks {
					if blk.BlockID == st.HighlightFootnoteID {
						fnTargetIdx = i
						break
					}
				}
				if fnTargetIdx >= 0 {
					break
				}
			}
		}
		if st.TargetBlockID != "" && targetIdx < 0 && st.Highlight == "" {
			for i, meta := range st.PassageBlocks {
				for _, blk := range meta.Blocks {
					if blk.BlockID == st.TargetBlockID {
						targetIdx = i
						break
					}
				}
			}
		}

		findSet := make(map[int]bool, len(findMatches))
		for _, mi := range findMatches {
			findSet[mi] = true
		}

		if len(st.PassageMDs) != len(st.Passages) {
			st.PassageMDs = make([]MarkdownBlockState, len(st.Passages))
		}
		if st.ScrollToPassage {
			idx := st.ScrollPassage
			if idx < 0 {
				idx = 0
			}
			if idx >= len(st.Passages) {
				idx = len(st.Passages) - 1
			}
			if idx >= 0 {
				st.ListState.ScrollTo(idx, v.ListCenter)
			}
			st.ScrollToPassage = false
		}
		paperPadX := float32(48)
		readerFS := st.ReaderFontSize
		if readerFS < 14 || readerFS > 20 {
			readerFS = 16.5
		}
		readerLH := st.ReaderLineHeight
		if readerLH < 1.5 || readerLH > 2.3 {
			readerLH = 1.92
		}
		paperSize := readerFS
		paperLine := paperSize * readerLH
		if compact {
			paperPadX = 24
			paperSize = readerFS - 1.0
			paperLine = paperSize * (readerLH - 0.1)
		}
		// Optical focus glow: starts on the first frame a new target paragraph appears, fades over 2.2s.
		if targetIdx >= 0 {
			if st.focusGlowTarget != st.TargetBlockID {
				st.focusGlowTarget = st.TargetBlockID
				st.focusGlowStart = -1
			}
		} else {
			st.focusGlowTarget = ""
		}
		v.Row().Grow(1).Height(0).FillWidth().Children(func() {
			if !compact {
				v.Spacer()
			}
			paper := v.Column().Grow(1).Shrink(1).FillHeight()
			if !compact {
				paper = paper.MaxWidth(720 + paperPadX*2)
			}
			paper = paper.Background(tok.Paper).Border(1, tok.BorderSub).Radius(tok.RadiusCard).Shadow(gfx.ShadowSM)
			paper = paper.Draw(func(d *v.DrawContext) {
				if d == nil || d.Rect.Width <= 4 {
					return
				}
				d.Canvas.Rounded(gfx.Rect{X: d.Rect.X + 16, Y: d.Rect.Y + 1, Width: d.Rect.Width - 32, Height: 1}, 0.5, tok.BorderSpec.WithAlpha(0.75))
			})
			paperPadTop := float32(42)
			paperPadBot := float32(28)
			paperGap := float32(16)
			if st.PagePreview.Ready {
				paperPadTop = 18
				paperPadBot = 14
				paperGap = 10
			}
			paperPadSide := paperPadX
			if !compact && paperPadSide < 56 {
				paperPadSide = 56
			}
			paper.PadSides(paperPadTop, paperPadSide, paperPadBot, paperPadSide).Gap(paperGap).Children(func() {
				// Editorial chapter header inside the paper sheet.
				v.Column().Gap(6).FillWidth().Children(func() {
					v.Text(TruncateLabel(orDefault(st.BookTitle, "原典精读"), 34)).FontSize(11.5).Color(tok.TextFaint)
					SerifText(tok, orDefault(st.SectionTitle, st.SectionID), 26, 34, gfx.WeightBold, tok.Text, 3)
				})
				v.Row().Height(1).FillWidth().Background(tok.BorderSub)

				v.List(&st.ListState, len(st.Passages), func(r v.ListRow) {
					text := st.Passages[r.Index]
					highlighted := (targetIdx >= 0 && r.Index == targetIdx) ||
						(targetIdx < 0 && st.Highlight != "" && strings.Contains(text, st.Highlight)) ||
						(fnTargetIdx >= 0 && r.Index == fnTargetIdx)
					selected := r.Index == st.SelectedPassage && len(st.PassageBlocks) == len(st.Passages)
					row := r.Element.Background(tok.Paper).Radius(10).PadX(12).PadY(10).MarginBottom(10)
					switch {
					case highlighted:
						row = row.Background(tok.HighlightWarm)
					case selected:
						row = row.Background(tok.HighlightFocus)
					case findSet[r.Index]:
						row = row.Background(tok.AccentSoft)
					}
					row = row.TransitionWith(MotionMicro).
						Hover(v.Look{}.Background(blendColor(tok.Paper, tok.Hover, 0.55))).
						Focus(v.Look{}.Ring(2, tok.Accent.WithAlpha(0.4)))
					idx := r.Index
					if highlighted && targetIdx >= 0 && r.Index == targetIdx {
						row = row.DrawOver(func(dc *v.DrawContext) {
							if dc == nil || dc.Rect.Width <= 0 {
								return
							}
							now := dc.Canvas.Now().Seconds()
							if st.focusGlowStart < 0 || st.focusGlowStart > now {
								st.focusGlowStart = now
							}
							elapsed := float32(now - st.focusGlowStart)
							const dur = 2.2
							if elapsed >= dur || dc.Canvas.ReduceMotion() {
								return
							}
							fade := 1 - EaseCurveEmphasized(elapsed/dur)
							ring := tok.Accent.WithAlpha(0.42 * fade)
							dc.Canvas.RoundedBorder(gfx.Rect{X: dc.Rect.X + 1, Y: dc.Rect.Y + 1, Width: dc.Rect.Width - 2, Height: dc.Rect.Height - 2}, 9, 1.5, ring, tok.Clear)
							dc.Canvas.FillGradient(gfx.Rect{X: dc.Rect.X + 2, Y: dc.Rect.Y + 2, Width: dc.Rect.Width - 4, Height: 22}, 9, 135, []gfx.GradientStop{
								gfx.Stop(0, tok.Accent.WithAlpha(0.14*fade)),
								gfx.Stop(1, tok.Clear),
							})
							dc.Canvas.RequestFrame()
						})
					}
					selectOpts := MarkdownBlockOpts{
						Size:       paperSize,
						LineHeight: paperLine,
						OnSelectText: func(sel string) {
							st.SelectedPassage = idx
							if act.OnSelectPassage != nil {
								act.OnSelectPassage(idx, sel)
							}
						},
					}
					if r.Index >= len(st.PassageBlocks) {
						RenderMarkdownBlock(tok, &st.PassageMDs[r.Index], fmt.Sprintf("原典段落 %d", r.Index+1), text, selectOpts)
						return
					}
					meta := st.PassageBlocks[r.Index]
					var fnRefs []model.FootnoteRef
					for _, blk := range meta.Blocks {
						fnRefs = append(fnRefs, blk.FootnoteRefs...)
					}
					innerCol := v.Column().Gap(6).FillWidth().HitWith(v.ID(), "", gfx.HitOptions{Presentational: true})
					innerCol.Children(func() {
						RenderMarkdownBlock(tok, &st.PassageMDs[r.Index], fmt.Sprintf("原典段落 %d", r.Index+1), text, selectOpts)
						// Quiet chrome: footnote superscripts stay visible; page label & quote button reveal on hover/selection.
						quietOpacity := float32(0)
						if selected || highlighted {
							quietOpacity = 1
						}
						v.Flow().Gap(6).Items(v.Center).Children(func() {
							for fi, ref := range fnRefs {
								fnRef := ref
								label := orDefault(strings.TrimSpace(fnRef.Label), "注")
								v.Key("fnref:" + fmt.Sprintf("%d:%d", idx, fi))
								sup := Interactive(tok, v.Row().Background(tok.AccentSoft).Radius(5).PadX(6).PadY(1).Hit(v.ID(), "["+label+"]").Tooltip("查看脚注"))
								sup.Children(func() {
									v.Text("[" + label + "]").FontSize(10.5).Weight(gfx.WeightSemibold).Color(tok.AccentText)
								})
								if sup.Clicked() {
									st.HighlightFootnoteID = fnRef.FootnoteID
									st.FootnotesCollapsed = false
									for fni, fn := range st.Footnotes {
										if fn.BlockID == fnRef.FootnoteID {
											st.FootnoteScroll = true
											st.FootnoteScrollIndex = fni
											break
										}
									}
								}
							}
							metaRow := v.Flow().Gap(6).Items(v.Center).Opacity(quietOpacity).
								StateFrom(innerCol).TransitionWith(MotionMicro).
								Hover(v.Look{}.Opacity(1)).
								Focus(v.Look{}.Opacity(1))
							metaRow.Children(func() {
								if meta.PageLabel != "" {
									v.Text("p." + meta.PageLabel).FontSize(10.5).Mono().Color(tok.TextFaint)
								}
								if selected {
									v.Text(fmt.Sprintf("已选为批注段落 · 第 %d 段", r.Index+1)).FontSize(10.5).Weight(gfx.WeightSemibold).Color(tok.AccentText)
								}
								if v.Button("摘录此段").XSmall().Ghost().Clicked() {
									st.SelectedPassage = idx
									if act.OnQuotePassage != nil {
										act.OnQuotePassage(idx)
									}
								}
							})
						})
						if selected {
							v.Flow().Gap(6).Items(v.Center).Children(func() {
								if v.Button("钉入证据板").XSmall().Outline().Clicked() && act.OnPinPassage != nil {
									act.OnPinPassage(idx)
								}
								if v.Button("基于选中段落继续提问").XSmall().Primary().Clicked() && act.OnAskPassage != nil {
									act.OnAskPassage(idx)
								}
							})
						}
					})
				}).Grow(1).Height(0)

				// Quiet editorial chapter footer navigation.
				v.Row().Height(1).FillWidth().Background(tok.BorderSub)
				v.Row().Items(v.Center).Gap(8).Children(func() {
					if v.Button("上一章").Icon(IconArrowLeft).Small().Ghost().Disabled(!hasPrev || act.OnPrevChapter == nil).Clicked() && hasPrev && act.OnPrevChapter != nil {
						act.OnPrevChapter()
					}
					v.Spacer()
					bmLabel := "收藏书签"
					if st.CurrentBookmarked {
						bmLabel = "已收藏"
					}
					if v.Button(bmLabel).Icon(IconPin).XSmall().Ghost().Disabled(st.BookID == "" || st.SectionID == "").Clicked() && act.OnToggleBookmark != nil {
						act.OnToggleBookmark()
					}
					v.Spacer()
					if v.Button("下一章").Small().Ghost().Disabled(!hasNext || act.OnNextChapter == nil).Clicked() && hasNext && act.OnNextChapter != nil {
						act.OnNextChapter()
					}
				})
			})
			if !compact {
				v.Spacer()
			}
		})
		if len(st.Footnotes) > 0 {
			renderReaderFootnotes(tok, st)
		}
		if st.BookIsPDF && len(st.PassageBlocks) > 0 && !st.PDFCanPreview {
			v.Text("当前段落未包含 PDF 物理页码定位。").FontSize(11).Color(tok.TextFaint)
		}
	})
}

func renderReaderComparePane(tok Tokens, st *ReaderViewState, act ReaderActions) {
	if st.CompareMode == "" {
		st.CompareMode = "book"
	}
	v.Column().FillHeight().Background(tok.Paper).PadX(18).PadY(16).Gap(10).Children(func() {
		v.Row().Gap(6).Items(v.Center).Children(func() {
			v.Text("对照分栏").FontSize(13).Bold().Color(tok.Text).Grow(1)
			if v.Button("关闭对照").XSmall().Ghost().Clicked() && act.OnToggleCompare != nil {
				act.OnToggleCompare()
			}
		})
		v.Row().Background(tok.BorderSub).Radius(7).Pad(2).Gap(2).Shrink(0).Children(func() {
			if segBtn(tok, "书籍对照", st.CompareMode != "wiki") {
				if st.CompareMode != "book" && act.OnCompareMode != nil {
					act.OnCompareMode("book")
				}
			}
			if segBtn(tok, "Wiki 对照", st.CompareMode == "wiki") {
				if st.CompareMode != "wiki" && act.OnCompareMode != nil {
					act.OnCompareMode("wiki")
				}
			}
		})
		if st.CompareError != "" {
			v.Wrap(st.CompareError).FontSize(11.5).Color(tok.TextMuted)
			return
		}
		if st.CompareMode == "wiki" {
			renderReaderCompareWiki(tok, st, act)
			return
		}
		renderReaderCompareBook(tok, st, act)
	})
}

func renderReaderCompareBook(tok Tokens, st *ReaderViewState, act ReaderActions) {
	if len(st.CompareBooks) > 0 {
		keys, labels := compareChoiceArgs(st.CompareBooks, st.CompareBookID)
		next := st.CompareBookID
		if v.Select(&next, keys, func(k string) string { return labels[k] }).FillWidth().Changed() && next != st.CompareBookID && act.OnCompareSelectBook != nil {
			act.OnCompareSelectBook(next)
		}
	}
	if st.CompareBookID == "" {
		v.Wrap("暂无可对照的书籍，可切换到「Wiki 对照」。").FontSize(11.5).Color(tok.TextMuted)
		return
	}
	v.Row().Gap(4).Items(v.Center).Children(func() {
		v.Text(TruncateLabel(orDefault(st.CompareBookTitle, st.CompareBookID), 24)).FontSize(12).Bold().Color(tok.Text).Grow(1).Ellipsis()
	})
	chIdx := -1
	for i, ch := range st.CompareChapters {
		if ch.SectionID == st.CompareSectionID {
			chIdx = i
			break
		}
	}
	hasPrev := chIdx > 0
	hasNext := chIdx >= 0 && chIdx < len(st.CompareChapters)-1
	v.Row().Gap(4).Items(v.Center).Children(func() {
		if v.Button("对照上一章").XSmall().Outline().Disabled(!hasPrev || act.OnComparePrevChapter == nil).Clicked() && hasPrev && act.OnComparePrevChapter != nil {
			act.OnComparePrevChapter()
		}
		if v.Button("对照下一章").XSmall().Outline().Disabled(!hasNext || act.OnCompareNextChapter == nil).Clicked() && hasNext && act.OnCompareNextChapter != nil {
			act.OnCompareNextChapter()
		}
	})
	if len(st.CompareChapters) > 0 {
		keys := make([]string, 0, len(st.CompareChapters)+1)
		labels := make(map[string]string, len(st.CompareChapters)+1)
		for _, ch := range st.CompareChapters {
			if _, ok := labels[ch.SectionID]; ok {
				continue
			}
			keys = append(keys, ch.SectionID)
			labels[ch.SectionID] = orDefault(ch.Title, ch.SectionID)
		}
		if _, ok := labels[st.CompareSectionID]; !ok && st.CompareSectionID != "" {
			keys = append(keys, st.CompareSectionID)
			labels[st.CompareSectionID] = st.CompareSectionID
		}
		next := st.CompareSectionID
		if v.Select(&next, keys, func(k string) string { return labels[k] }).FillWidth().Changed() && next != st.CompareSectionID && act.OnCompareSelectChapter != nil {
			act.OnCompareSelectChapter(next)
		}
	}
	v.Text(TruncateLabel(orDefault(st.CompareSectionTitle, st.CompareSectionID), 40)).FontSize(11).Color(tok.TextMuted).Ellipsis()
	if len(st.ComparePassages) == 0 {
		v.Wrap("该章节暂无可显示段落。").FontSize(11.5).Color(tok.TextMuted)
		return
	}
	if len(st.ComparePassageMDs) != len(st.ComparePassages) {
		st.ComparePassageMDs = make([]MarkdownBlockState, len(st.ComparePassages))
	}
	if st.CompareScrollTo {
		idx := st.CompareScrollPassage
		if idx < 0 {
			idx = 0
		}
		if idx >= len(st.ComparePassages) {
			idx = len(st.ComparePassages) - 1
		}
		if idx >= 0 {
			st.CompareList.ScrollTo(idx, v.ListCenter)
		}
		st.CompareScrollTo = false
	}
	v.List(&st.CompareList, len(st.ComparePassages), func(r v.ListRow) {
		v.Column().Gap(4).MarginBottom(8).Children(func() {
			RenderMarkdownBlock(tok, &st.ComparePassageMDs[r.Index], fmt.Sprintf("对照段落 %d", r.Index+1), st.ComparePassages[r.Index], MarkdownBlockOpts{
				Size:       tok.FontSize + 0.5,
				LineHeight: (tok.FontSize + 0.5) * 1.7,
			})
		})
	}).Grow(1)
}

func renderReaderCompareWiki(tok Tokens, st *ReaderViewState, act ReaderActions) {
	if len(st.CompareWikiPages) > 0 {
		keys, labels := compareChoiceArgs(st.CompareWikiPages, st.CompareWikiSlug)
		next := st.CompareWikiSlug
		if v.Select(&next, keys, func(k string) string { return labels[k] }).FillWidth().Changed() && next != st.CompareWikiSlug && act.OnCompareSelectWiki != nil {
			act.OnCompareSelectWiki(next)
		}
	}
	if st.CompareWikiSlug == "" {
		v.Wrap("暂无可对照的 Wiki 页面。").FontSize(11.5).Color(tok.TextMuted)
		return
	}
	v.Text(TruncateLabel(orDefault(st.CompareWikiTitle, st.CompareWikiSlug), 30)).FontSize(12).Bold().Color(tok.Text).Ellipsis()
	v.Scroll().Grow(1).Children(func() {
		v.Column().Gap(8).PadX(4).PadY(2).Children(func() {
			RenderMarkdownBlock(tok, &st.CompareWikiMD, "对照 Wiki 正文", orDefault(st.CompareWikiMarkdown, "（空页面）"), MarkdownBlockOpts{
				Size:       tok.FontSize,
				LineHeight: tok.FontSize * 1.75,
			})
		})
	})
}

func compareChoiceArgs(opts []BookChoice, current string) ([]string, map[string]string) {
	keys := make([]string, 0, len(opts)+1)
	labels := make(map[string]string, len(opts)+1)
	for _, o := range opts {
		if _, ok := labels[o.ID]; ok {
			continue
		}
		keys = append(keys, o.ID)
		labels[o.ID] = orDefault(o.Title, o.ID)
	}
	if current != "" {
		if _, ok := labels[current]; !ok {
			keys = append(keys, current)
			labels[current] = current
		}
	} else if len(keys) == 0 {
		keys = append(keys, "")
		labels[""] = "暂无可选项"
	}
	return keys, labels
}

// ReaderFindMatches returns passage indices whose text contains query (case-insensitive).
func ReaderFindMatches(passages []string, query string) []int {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var out []int
	for i, p := range passages {
		if strings.Contains(strings.ToLower(p), q) {
			out = append(out, i)
		}
	}
	return out
}

func renderReaderFootnotes(tok Tokens, st *ReaderViewState) {
	v.Key("reader-footnotes")
	v.Column().Background(tok.Paper).Border(1, tok.BorderSub).Radius(12).PadX(14).PadY(10).Gap(6).Shadow(gfx.ShadowXS).Children(func() {
		v.Row().Gap(6).Items(v.Center).Children(func() {
			v.Text(fmt.Sprintf("本章脚注 (%d)", len(st.Footnotes))).FontSize(11).Bold().Color(tok.TextMuted).Grow(1)
			toggle := "收起"
			if st.FootnotesCollapsed {
				toggle = "展开"
			}
			if v.Button(toggle).XSmall().Ghost().Clicked() {
				st.FootnotesCollapsed = !st.FootnotesCollapsed
			}
		})
		if st.FootnotesCollapsed {
			return
		}
		if st.FootnoteScroll {
			idx := st.FootnoteScrollIndex
			if idx >= 0 && idx < len(st.Footnotes) {
				st.FootnoteList.ScrollTo(idx, v.ListCenter)
			}
			st.FootnoteScroll = false
		}
		h := float32(40 + len(st.Footnotes)*36)
		if h > 132 {
			h = 132
		}
		v.List(&st.FootnoteList, len(st.Footnotes), func(r v.ListRow) {
			fn := st.Footnotes[r.Index]
			active := st.HighlightFootnoteID != "" && st.HighlightFootnoteID == fn.BlockID
			bg, bd := tok.Card, tok.BorderSub
			if active {
				bg, bd = tok.WarnBg, tok.WarnFg
			}
			r.Element.Background(bg).Border(1, bd).Radius(6).PadX(8).PadY(5).MarginBottom(4)
			label := orDefault(fn.Label, fmt.Sprintf("%d", r.Index+1))
			v.Row().Gap(6).Items(v.Start).Children(func() {
				v.Text("[" + label + "]").FontSize(11).Bold().Color(tok.AccentText)
				v.Wrap(orDefault(fn.Text, "（空脚注）")).FontSize(11.5).Color(tok.Text).Grow(1)
			})
		}).Height(h)
	})
}

func renderPagePreview(tok Tokens, st *ReaderViewState, act ReaderActions) {
	pv := &st.PagePreview
	if !pv.Loading && !pv.Ready && strings.TrimSpace(pv.Error) == "" && len(pv.PNG) == 0 && !BitmapValid(pv.Bitmap) {
		return
	}
	if pv.BookID != "" && st.BookID != "" && pv.BookID != st.BookID {
		return
	}
	zoom := pv.Zoom
	if zoom <= 0 {
		zoom = 1.0
	}
	zoomLabel := "放大 150%"
	nextZoom := float32(1.5)
	if zoom >= 1.9 {
		zoomLabel = "适应窗口"
		nextZoom = 1.0
	} else if zoom >= 1.4 {
		zoomLabel = "放大 200%"
		nextZoom = 2.0
	}

	v.Key("reader-page-preview")
	v.Column().Background(tok.Paper).Border(1, tok.BorderSub).Radius(12).Pad(12).Gap(6).Shadow(gfx.ShadowXS).Children(func() {
		v.Row().Gap(6).Items(v.Center).Children(func() {
			title := "原页对照"
			if pv.PageIndex > 0 {
				if st.PDFPageCount > 0 {
					title += fmt.Sprintf(" · 第 %d / %d 页", pv.PageIndex, st.PDFPageCount)
				} else {
					title += fmt.Sprintf(" · 第 %d 页", pv.PageIndex)
				}
			}
			v.Text(title).FontSize(11.5).Bold().Color(tok.Text).Grow(1)
			if st.PDFPageLabel != "" {
				v.Text("页标 " + st.PDFPageLabel).FontSize(10.5).Color(tok.TextFaint)
			}
			if pv.PageIndex > 1 && act.OnRenderPage != nil {
				if v.Button("上一页").XSmall().Outline().Clicked() {
					act.OnRenderPage(pv.PageIndex - 1)
				}
			}
			if (st.PDFPageCount == 0 || pv.PageIndex < st.PDFPageCount) && pv.PageIndex > 0 && act.OnRenderPage != nil {
				if v.Button("下一页").XSmall().Outline().Clicked() {
					act.OnRenderPage(pv.PageIndex + 1)
				}
			}
			if pv.Ready {
				if v.Button(zoomLabel).XSmall().Outline().Clicked() {
					pv.Zoom = nextZoom
				}
			}
			if v.Button("收起").XSmall().Ghost().Clicked() {
				*pv = PagePreviewState{}
				return
			}
		})
		if pv.Loading {
			v.Text("正在异步渲染 PDF 原页...").FontSize(11.5).Color(tok.TextMuted)
			return
		}
		if strings.TrimSpace(pv.Error) != "" {
			v.Wrap("原页渲染失败：" + pv.Error).FontSize(11.5).Color(tok.DangerFg)
		}
		if pv.Ready && BitmapValid(pv.Bitmap) {
			w, h := float32(pv.Bitmap.Width), float32(pv.Bitmap.Height)
			maxH := float32(200)
			if zoom >= 1.9 {
				maxH = 310
			} else if zoom >= 1.4 {
				maxH = 250
			}
			pageH := float32(680)
			if b := v.PageBounds(); b.Height > 0 {
				pageH = b.Height
			}
			if capH := pageH * 0.34; maxH > capH {
				maxH = capH
			}
			if maxH < 120 {
				maxH = 120
			}
			st.previewLayout = pdfPreviewLayout{aspect: w / h, maxH: maxH}
			v.CustomLayout(&st.previewLayout).FillWidth().Children(func() {
				v.Image(pv.Bitmap).Radius(4)
			})
		} else if pv.Ready {
			v.Text("原页图像为空或无法安全显示。").FontSize(11.5).Color(tok.DangerFg)
		}
	})
}
