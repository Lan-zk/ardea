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
	RevisionID    string
	SectionID     string
	SectionTitle  string
	Window        int
	Highlight     string
	Chapters      []ReaderChapter
	Passages      []string
	PassageBlocks []ReaderPassage
	ListState     v.ListState
	PassageMDs    []MarkdownBlockState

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

	previewLayout pdfPreviewLayout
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
	OnRenderPage      func(pageIndex int)
	OnStartBookOCR    func(bookID string)
	OnAdoptBookOCR    func()
	OnCancelBookOCR   func()
	OnKeepBookOCR     func()
	OnOpenOCRPlugins  func()
}

// RenderReader renders the seamless chapter sidebar + passage stream.
func RenderReader(tok Tokens, st *ReaderViewState, act ReaderActions) {
	if st.Window <= 0 {
		st.Window = 2
	}

	v.Row().Grow(1).FillHeight().Children(func() {
		v.Column().Width(224).Shrink(0).Background(tok.Bg).Pad(12).Gap(8).FillHeight().Children(func() {
			v.Row().Items(v.Center).Children(func() {
				v.Text("目录").FontSize(13).Bold().Color(tok.Text).Grow(1)
				if v.Button("书架").Small().Ghost().Clicked() && act.OnBackToLibrary != nil {
					act.OnBackToLibrary()
				}
			})
			v.Text(TruncateLabel(orDefault(st.BookTitle, "未选择书籍"), 24)).FontSize(12).Bold().Color(tok.TextMuted)
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)
			v.Scroll().Grow(1).Children(func() {
				v.Column().Gap(2).Children(func() {
					if len(st.Chapters) == 0 {
						v.Text("暂无章节目录").FontSize(12).Color(tok.TextMuted)
						return
					}
					for _, ch := range st.Chapters {
						item := ch
						selected := item.SectionID == st.SectionID
						bg, fg := tok.Bg, tok.TextMuted
						if selected {
							bg, fg = tok.Active, tok.Text
						}
						v.Key("ch:" + item.SectionID)
						title := orDefault(item.Title, item.SectionID)
						row := v.Row().Background(bg).Radius(6).PadX(8).PadY(6).Hit(v.ID(), title).Children(func() {
							t := v.Text(TruncateLabel(title, 22)).FontSize(12).Color(fg)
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

		v.Row().Width(1).FillHeight().Background(tok.Border)

		v.Column().Background(tok.Bg).PadX(36).PadY(22).Gap(12).Grow(1).FillHeight().Children(func() {
			v.Row().Gap(8).Items(v.Center).Children(func() {
				v.Column().Gap(2).Grow(1).Shrink(1).Children(func() {
					v.Text(TruncateLabel(orDefault(st.BookTitle, "原典精读器"), 36)).FontSize(19).Bold().Color(tok.Text).Ellipsis()
					v.Text(TruncateLabel(orDefault(st.SectionTitle, st.SectionID), 48)).FontSize(12).Color(tok.TextMuted).Ellipsis()
				})
				if st.PDFCanPreview {
					pageLabel := "查看原页对照"
					if st.PagePreview.Loading {
						pageLabel = "正在渲染原页..."
					}
					if v.Button(pageLabel).Small().Outline().Shrink(0).Clicked() && act.OnRenderPage != nil {
						act.OnRenderPage(st.PDFPageIndex)
					}
				}
				if v.Button("反链 / 批注").Small().Outline().Shrink(0).Clicked() && act.OnToggleInspector != nil {
					act.OnToggleInspector()
				}
			})

			v.Row().Height(1).FillWidth().Background(tok.BorderSub)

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

			if len(st.PassageMDs) != len(st.Passages) {
				st.PassageMDs = make([]MarkdownBlockState, len(st.Passages))
			}
			v.List(&st.ListState, len(st.Passages), func(r v.ListRow) {
				text := st.Passages[r.Index]
				highlighted := st.Highlight != "" && strings.Contains(text, st.Highlight)
				selected := r.Index == st.SelectedPassage && len(st.PassageBlocks) == len(st.Passages)
				if highlighted {
					r.Element.Background(tok.WarnBg).Border(1, tok.WarnFg).Radius(8).PadX(18).PadY(13).MarginBottom(10).MaxWidth(720)
				} else if selected {
					r.Element.Background(tok.CardAlt).Border(1, tok.Border).Radius(8).PadX(18).PadY(13).MarginBottom(10).MaxWidth(720)
				} else {
					r.Element.Background(tok.Bg).PadX(4).PadY(8).MarginBottom(6).MaxWidth(720)
				}
				idx := r.Index
				selectOpts := MarkdownBlockOpts{
					Size:       tok.FontSize + 1.5,
					LineHeight: (tok.FontSize + 1.5) * 1.75,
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
				v.Column().Gap(4).FillWidth().Children(func() {
					RenderMarkdownBlock(tok, &st.PassageMDs[r.Index], fmt.Sprintf("原典段落 %d", r.Index+1), text, selectOpts)
					v.Row().Gap(6).Items(v.Center).Children(func() {
						if meta.PageLabel != "" {
							v.Text("页标 " + meta.PageLabel).FontSize(10.5).Color(tok.TextFaint)
						}
						if st.SelectedPassage == r.Index {
							v.Text(fmt.Sprintf("已选为批注段落 · 第 %d 段", r.Index+1)).FontSize(10.5).Bold().Color(tok.AccentText)
						}
						v.Spacer()
						if v.Button("摘录此段").XSmall().Ghost().Clicked() {
							st.SelectedPassage = idx
							if act.OnQuotePassage != nil {
								act.OnQuotePassage(idx)
							}
						}
					})
				})
			}).Grow(1)
			if st.BookIsPDF && len(st.PassageBlocks) > 0 && !st.PDFCanPreview {
				v.Text("当前段落未包含 PDF 物理页码定位。").FontSize(11).Color(tok.TextFaint)
			}
		})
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
	v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(10).Gap(6).Children(func() {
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
