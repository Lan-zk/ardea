package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/agent"
	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/buildinfo"
	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/export"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/plugins"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/workspace"
	"github.com/Lan-zk/ardea/ui/views"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
)

// App is the Ardea Desktop UI controller built on Viva v0.7.1.
type App struct {
	svc    *service.Service
	engine *pipeline.Engine

	page             *v.Page
	tree             gfx.Tree
	theme            gfx.Theme
	wake             app.Invalidator
	m                uiState
	quitFn           func()
	titlebarInsetsFn func() (float32, float32)
	revealPathFn     func(string) error

	mu      sync.Mutex
	closed  bool
	pending []func()

	// libGen increments on every library switch; background callbacks capture the
	// generation they started under and drop themselves when it no longer matches.
	libGen        uint64
	bgSeq         uint64
	bgCancels     map[uint64]context.CancelFunc
	threadCancels map[string]context.CancelFunc
	buildCancel   context.CancelFunc
	bgWG          sync.WaitGroup
	importToken   uint64
	importCancel  context.CancelFunc

	pluginTests       map[string]pluginTestResult
	pluginTesting     map[string]bool
	pluginTestCancels map[string]context.CancelFunc
	pluginTestSeqs    map[string]uint64
	pluginTestSeq     uint64
	pendingPluginPath string
	pendingGrantCfg   *model.ParsersConfig

	ocr          *views.BookOCRState
	pendingOCR   *service.OCRUpgradePreview
	ocrCancel    context.CancelFunc
	ocrSeq       uint64
	lowTextCache map[string]bool
}

type pluginTestResult struct {
	Digest    string
	ConfigRev int
	Status    string
	Errors    []string
}

// NewApp constructs the Heron Study Ardea Desktop UI bound to svc and eng.
func NewApp(svc *service.Service, eng *pipeline.Engine) *App {
	var lib *library.Library
	if svc != nil {
		lib = svc.Lib
	}
	m := newUIState(lib)
	a := &App{
		svc:              svc,
		engine:           eng,
		m:                m,
		theme:            views.BuildTheme(m.tok, m.settings.Density),
		titlebarInsetsFn: v.TitlebarInsets,
	}
	a.page = v.NewPage(v.PageConfig{
		Tree:        &a.tree,
		Theme:       &a.theme,
		Invalidator: &a.wake,
		View:        a.draw,
	})
	a.refreshAll()
	return a
}

// Close cancels background tasks, waits for them to exit, and releases the service.
func (a *App) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	a.libGen++
	a.mu.Unlock()
	a.cancelBackground()
	a.bgWG.Wait()
	a.mu.Lock()
	a.pending = nil
	svc := a.svc
	a.mu.Unlock()
	if svc != nil {
		return svc.Close()
	}
	return nil
}

func (a *App) isClosed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closed
}

// Config returns the Viva desktop window configuration.
func (a *App) Config() app.Config {
	cfg := desktop.Configure(a.page, app.Config{
		Tree:              &a.tree,
		Title:             buildinfo.ProductName,
		Icon:              views.AppIcon(),
		Width:             1340,
		Height:            860,
		MinWidth:          1080,
		MinHeight:         680,
		WindowMode:        app.WindowCustomTitlebar,
		TitlebarHeight:    56,
		WindowControls:    a.WindowControlsStyle,
		ClearColor:        a.ClearColor(),
		WindowBorderColor: a.WindowBorderColor,
		OnWake:            a.onWake,
		Invalidator:       &a.wake,
		OnFileDrop:        a.onFileDrop,
	})
	return cfg
}

func (a *App) post(fn func()) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.pending = append(a.pending, fn)
	a.mu.Unlock()
	a.wake.Invalidate()
}

func (a *App) libGenNow() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.libGen
}

// beginBackground registers a cancellable task for the current library generation.
func (a *App) beginBackground() (context.Context, context.CancelFunc, uint64, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	a.mu.Lock()
	if a.closed {
		gen := a.libGen
		a.mu.Unlock()
		cancel()
		return ctx, cancel, gen, func() {}
	}
	a.bgSeq++
	id := a.bgSeq
	if a.bgCancels == nil {
		a.bgCancels = make(map[uint64]context.CancelFunc)
	}
	a.bgCancels[id] = cancel
	gen := a.libGen
	a.bgWG.Add(1)
	a.mu.Unlock()
	var once sync.Once
	done := func() {
		once.Do(func() {
			a.mu.Lock()
			delete(a.bgCancels, id)
			a.mu.Unlock()
			cancel()
			a.bgWG.Done()
		})
	}
	return ctx, cancel, gen, done
}

func (a *App) cancelBackground() {
	a.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(a.bgCancels)+len(a.threadCancels))
	for id, cancel := range a.bgCancels {
		cancels = append(cancels, cancel)
		delete(a.bgCancels, id)
	}
	for tid, cancel := range a.threadCancels {
		cancels = append(cancels, cancel)
		delete(a.threadCancels, tid)
	}
	a.importCancel = nil
	a.buildCancel = nil
	a.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (a *App) stopThreadQuery(threadID string) {
	if threadID == "" {
		return
	}
	a.mu.Lock()
	cancel := a.threadCancels[threadID]
	delete(a.threadCancels, threadID)
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *App) applyThreadState(targetThreadID string, fn func(*views.ThreadViewState)) {
	if a.m.thread.ThreadID == targetThreadID {
		fn(&a.m.thread)
		a.saveThreadSnapshot()
		return
	}
	if st, ok := a.m.threadTabs["thread:"+targetThreadID]; ok {
		fn(&st)
		a.m.threadTabs["thread:"+targetThreadID] = st
	}
}

// cancelImport cancels the active library import, if any.
func (a *App) cancelImport() {
	a.mu.Lock()
	cancel := a.importCancel
	a.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	a.m.status = "正在取消导入..."
}

func (a *App) onWake() {
	a.mu.Lock()
	if a.closed {
		a.pending = nil
		a.mu.Unlock()
		return
	}
	jobs := a.pending
	a.pending = nil
	a.mu.Unlock()
	for _, fn := range jobs {
		fn()
	}
}

func (a *App) onFileDrop(ev gfx.FileDropEvent) gfx.EventResult {
	if ev.Phase != gfx.FileDropDrop || len(ev.Paths) == 0 {
		return gfx.EventResult{}
	}
	a.importFiles(ev.Paths)
	return gfx.EventResult{Handled: true, Repaint: true}
}

func (a *App) draw() {
	if v.Shortcut(v.Primary, "k") {
		a.m.palette.Open = !a.m.palette.Open
		a.m.palette.Query = ""
		a.m.palette.Selected = 0
	}
	if a.m.palette.Open && v.Shortcut(0, "escape") {
		a.m.palette.Open = false
	}
	if v.Shortcut(v.Primary, "n") {
		a.startNewThread()
	}
	if v.Shortcut(v.Primary, "w") {
		a.closeActiveTab()
	}
	if v.Shortcut(v.Primary, ",") {
		a.activateTab("settings")
	}
	if v.Shortcut(v.Primary, "b") || v.Shortcut(v.Primary, "\\") {
		a.m.sidebarOpen = !a.m.sidebarOpen
	}
	if v.Shortcut(v.Primary|v.Shift, "i") {
		a.m.inspector.Open = !a.m.inspector.Open
	}
	if v.Shortcut(v.Ctrl, "tab") {
		a.cycleTab(1)
	}
	if v.Shortcut(v.Ctrl|v.Shift, "tab") {
		a.cycleTab(-1)
	}
	for idx, key := range []string{"library", "wiki", "map", "outputs", "health"} {
		if v.Shortcut(v.Primary, strconv.Itoa(idx+1)) {
			a.activateTab(key)
		}
	}
	if v.Shortcut(v.Primary, "[") {
		a.goBack()
	}
	if v.Shortcut(v.Primary, "]") {
		a.goForward()
	}
	if a.m.active == "reader" {
		if v.Shortcut(v.Alt, "up") {
			a.openAdjacentChapter(-1)
		}
		if v.Shortcut(v.Alt, "down") {
			a.openAdjacentChapter(1)
		}
		if v.Shortcut(v.Primary, "f") {
			a.m.reader.FocusFindPending = true
		}
	}

	tok := a.m.tok
	a.syncAmbientTarget()
	a.m.library.ActiveBookID = a.activeAmbientBookID()
	a.m.library.ScanOnlyFilter = a.m.scanOnlyFilter

	v.Stack().Grow(1).Fill().Children(func() {
		v.Column().Background(tok.Bg).Grow(1).Fill().Draw(func(d *v.DrawContext) {
			views.DrawAmbientState(d, &a.m.ambient, tok)
		}).Children(func() {
			v.Row().Grow(1).Height(0).Children(func() {
				if a.m.sidebarOpen {
					a.drawSidebar(tok)
					v.Row().Width(1).FillHeight().Background(tok.Border)
				}

				v.Column().Grow(1).FillHeight().Children(func() {
					a.drawTopTabsBar(tok)
					if a.m.health.Building {
						a.drawBackgroundBuildBar(tok)
					}

					v.Row().Grow(1).Height(0).FillWidth().Children(func() {
						v.Column().Grow(1).Width(0).FillHeight().Children(func() {
							a.drawMainWorkspace(tok)
						})
						if a.m.inspector.Open && viewSupportsInspector(a.m.active) {
							a.drawCompanionPanel(tok)
						}
					})
				})
			})
		})

		a.drawMaintenanceDrawer(tok)

		if a.m.palette.Open {
			a.m.palette.SearchExpand = &a.m.search.SearchExpand
			views.RenderPalette(tok, &a.m.palette, func(it views.PaletteItem) {
				a.runPaletteItem(it)
			}, func() {
				a.m.palette.Open = false
			})
		}

		a.drawThreadModals(tok)

		v.Toasts(&a.m.toasts)
	})
}

func (a *App) activeAmbientBookID() string {
	switch a.m.active {
	case "reader":
		if strings.TrimSpace(a.m.reader.BookID) != "" {
			return a.m.reader.BookID
		}
	case "book_mindmap":
		if strings.TrimSpace(a.m.bookMindmap.BookID) != "" {
			return a.m.bookMindmap.BookID
		}
	case "map":
		if a.m.atlasSub == "mindmap" && strings.TrimSpace(a.m.bookMindmap.BookID) != "" {
			return a.m.bookMindmap.BookID
		}
	}
	if strings.TrimSpace(a.m.library.SelectedBookID) != "" {
		return a.m.library.SelectedBookID
	}
	if strings.TrimSpace(a.m.reader.BookID) != "" {
		return a.m.reader.BookID
	}
	if len(a.m.library.Books) > 0 {
		return a.m.library.Books[0].ID
	}
	return ""
}

func (a *App) syncAmbientTarget() {
	id := a.activeAmbientBookID()
	if id == "" {
		a.m.ambient.SetTarget(a.m.tok.AmbientC1, a.m.tok.AmbientC2)
		return
	}
	idx := -1
	for i, b := range a.m.library.Books {
		if b.ID == id {
			idx = i
			break
		}
	}
	cs := views.BookCoverStyleByIndex(id, idx)
	a.m.ambient.SetTarget(cs.AmbientC1, cs.AmbientC2)
}

func (a *App) totalAnchorCount() int {
	total := 0
	for _, b := range a.m.library.Books {
		total += b.WikiCount
	}
	return total
}

func (a *App) openOrganizeCurrentBook() {
	if a.m.reader.BookID == "" {
		return
	}
	a.m.library.OrganizeTargetIDs = []string{a.m.reader.BookID}
	a.m.library.OrganizeTargetLabel = views.FormatBookTitle(views.TruncateLabel(a.m.reader.BookTitle, 24))
	if a.m.library.OrganizeMode == "" || a.m.library.OrganizeMode == "preview" {
		a.m.library.OrganizeMode = "inspect"
	}
	a.m.library.OrganizeEstimate = ""
	a.m.library.OrganizeModalOpen = true
	a.activateTab("library")
}

func (a *App) lowTextBookCount() int {
	n := 0
	for _, b := range a.m.library.Books {
		if b.LowText {
			n++
		}
	}
	return n
}

func (a *App) selectedOutputDoc() (views.OutputDoc, bool) {
	for _, doc := range a.m.outputs.Items {
		if doc.ID == a.m.outputs.SelectedID {
			return doc, true
		}
	}
	return views.OutputDoc{}, false
}

func (a *App) inspectorActions() views.InspectorActions {
	return views.InspectorActions{
		OnClose: func() {
			a.m.inspector.Open = false
		},
		OnSelectTab: func(tab string) {
			a.onInspectorTab(tab)
		},
		OnConfirmAnchor: func(anchorID string) {
			a.confirmAnchor(anchorID)
		},
		OnRejectAnchor: func(anchorID string) {
			a.rejectAnchor(anchorID)
		},
		OnJumpReader: func(anchorID string) {
			a.jumpToAnchorInReader(anchorID)
		},
		OnOpenWiki: func(slug string) {
			a.openWikiPage(slug, true)
		},
		OnAddAnnotation: func(note string) {
			a.addAnnotation(note)
		},
		OnEditAnnotation: func(id, note string) {
			a.editAnnotation(id, note)
		},
		OnDeleteAnnotation: func(id string) {
			a.deleteAnnotation(id)
		},
		OnJumpAnnotation: func(ann views.Annotation) {
			a.jumpToAnnotation(ann)
		},
		OnExportAnnotations: func(allBooks bool) {
			a.exportAnnotations(allBooks)
		},
		OnClearQuote: func() {
			a.m.reader.SelectionQuote = ""
			a.m.inspector.SelectedQuote = ""
			a.m.inspector.SelectedPassageNum = 0
			a.m.status = "已取消段落选段，当前将保存为章节级批注"
		},
		OnJumpClaim: func(claim views.ClaimItem) {
			a.jumpToClaimSource(claim)
		},
		OnPinboardRemove: func(id string) {
			a.removePinboardItem(id)
		},
		OnPinboardMove: func(id string, delta int) {
			a.movePinboardItem(id, delta)
		},
		OnPinboardNote: func(id, note string) {
			a.editPinboardNote(id, note)
		},
		OnPinboardVerify: func(id string) {
			a.verifyPinboardItem(id)
		},
		OnPinboardJump: func(ref views.QueryRef) {
			a.openQueryRef(ref)
		},
		OnPinboardAsk: func() {
			a.askPinboard()
		},
		OnPinboardClear: func() {
			a.clearPinboard()
		},
		OnPinboardGenerate: func(kind string) {
			a.generateOutputFromPinboard(kind)
		},
		OnPinAnchor: func(anchorID string) {
			a.pinWikiCitation(anchorID)
		},
	}
}

func (a *App) drawCompanionPanel(tok views.Tokens) {
	isReader := a.m.active == "reader"
	title := "伴读检视器"
	if isReader {
		title = "证据与问答"
	}
	v.Key("companion-panel")
	v.Column().Width(368).Shrink(0).FillHeight().Background(tok.GlassDrawer).
		Draw(func(d *v.DrawContext) {
			if d == nil || d.Rect.Width <= 0 || d.Rect.Height <= 0 {
				return
			}
			// Subtle left ambient edge shadow fading into the workspace without darkening it.
			d.Canvas.FillLinearGradient(gfx.Rect{X: d.Rect.X - 10, Y: d.Rect.Y, Width: 10, Height: d.Rect.Height}, gfx.LinearGradient{
				Start: gfx.Point{X: d.Rect.X - 10, Y: d.Rect.Y},
				End:   gfx.Point{X: d.Rect.X, Y: d.Rect.Y},
				From:  tok.Clear,
				To:    tok.CoverShadow.WithAlpha(tok.CoverShadow.Alpha * 0.45),
			})
			// Crisp outer hairline + subtle inner specular edge.
			d.Canvas.Fill(gfx.Rect{X: d.Rect.X, Y: d.Rect.Y, Width: 1, Height: d.Rect.Height}, tok.Border)
			specAlpha := float32(0.45)
			if tok.Dark {
				specAlpha = 0.16
			}
			d.Canvas.Fill(gfx.Rect{X: d.Rect.X + 1, Y: d.Rect.Y, Width: 1, Height: d.Rect.Height}, tok.BorderSpec.WithAlpha(specAlpha))
		}).
		Children(func() {
			v.Row().PadSides(14, 14, 10, 18).Gap(8).Items(v.Center).Children(func() {
				v.Text(title).FontSize(14).Weight(gfx.WeightSemibold).Color(tok.Text).Grow(1)
				if views.IconButton(tok, views.IconClose, "关闭伴读抽屉").Clicked() {
					a.m.inspector.Open = false
				}
			})
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)
			v.Column().Grow(1).Height(0).FillWidth().PadSides(12, 16, 16, 16).Children(func() {
				if !isReader {
					views.RenderInspector(tok, &a.m.inspector, false, a.inspectorActions())
					return
				}
				if a.m.companionTab == "" {
					a.m.companionTab = "trace"
				}
				v.Column().Grow(1).FillHeight().Gap(10).Children(func() {
					v.Row().Background(tok.CardAlt).Radius(10).Pad(3).Gap(2).Children(func() {
						for _, tab := range []struct{ key, label string }{
							{"trace", "溯源与批注"},
							{"agent", "研究问答"},
						} {
							t := tab
							active := a.m.companionTab == t.key
							bg, fg := tok.Clear, tok.TextMuted
							if active {
								bg, fg = tok.Elevated, tok.Text
							}
							v.Key("comp-tab:" + t.key)
							btn := v.Row().Grow(1).Justify(v.Center).Items(v.Center).Background(bg).Radius(7.5).PadY(5).Hit(v.ID(), t.label)
							if active {
								btn = btn.Shadow(gfx.ShadowXS)
							}
							btn = views.Interactive(tok, btn)
							btn.Children(func() {
								txt := v.Text(t.label).FontSize(12).Color(fg)
								if active {
									txt.Weight(gfx.WeightSemibold)
								}
							})
							if btn.Clicked() {
								a.m.companionTab = t.key
							}
						}
					})
					if a.m.companionTab == "agent" {
						a.drawReaderAgentDrawerBody(tok)
						return
					}
					views.RenderInspector(tok, &a.m.inspector, true, a.inspectorActions())
				})
			})
		})
}

func (a *App) drawReaderAgentDrawerBody(tok views.Tokens) {
	if a.m.readerAgentScope == "" {
		a.m.readerAgentScope = "book"
	}
	v.Column().Grow(1).FillHeight().Gap(12).Children(func() {
		v.Row().Items(v.Center).Gap(8).Children(func() {
			v.Text("取证范围").FontSize(12).Color(tok.TextMuted).Grow(1)
			v.Row().Background(tok.CardAlt).Radius(9).Pad(2).Gap(2).Children(func() {
				for _, sc := range []struct{ key, label string }{
					{"book", "仅本书"},
					{"shelf", "当前书架"},
				} {
					s := sc
					active := a.m.readerAgentScope == s.key
					bg, fg := tok.Clear, tok.TextMuted
					if active {
						bg, fg = tok.Elevated, tok.Text
					}
					v.Key("agent-scope:" + s.key)
					b := v.Row().Background(bg).Radius(7).PadX(10).PadY(4).Hit(v.ID(), s.label)
					if active {
						b = b.Shadow(gfx.ShadowXS)
					}
					b = views.Interactive(tok, b)
					b.Children(func() {
						t := v.Text(s.label).FontSize(11.5).Color(fg)
						if active {
							t.Weight(gfx.WeightSemibold)
						}
					})
					if b.Clicked() {
						a.m.readerAgentScope = s.key
					}
				}
			})
		})

		v.Scroll().Grow(1).FillWidth().Children(func() {
			v.Column().Gap(10).FillWidth().Children(func() {
				if len(a.m.thread.Messages) == 0 {
					v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(12).Pad(14).Gap(6).Children(func() {
						v.Text("向当前书目提问").FontSize(13).Weight(gfx.WeightSemibold).Color(tok.Text)
						v.Wrap("回答会自动附带原典引文依据，点击引文即可在左侧正文光学对焦，也可一键沉淀为 Wiki 条目。").FontSize(12).Color(tok.TextMuted)
					})
					return
				}
				for i, msg := range a.m.thread.Messages {
					m := msg
					v.Key("comp-msg:" + orDefaultStr(m.ID, strconv.Itoa(i)))
					if m.Role == "user" {
						v.Row().Justify(v.End).FillWidth().Children(func() {
							v.Column().Background(tok.Accent).Radius(12).PadX(12).PadY(8).MaxWidth(290).Children(func() {
								v.Wrap(m.Text).FontSize(12.5).Color(tok.AccentFg)
							})
						})
						continue
					}
					v.Column().Background(tok.Paper).Border(1, tok.BorderSub).Radius(13).Pad(12).Gap(8).FillWidth().Children(func() {
						v.Wrap(orDefaultStr(m.Text, "正在取证…")).FontSize(12.5).Color(tok.Text)
						if len(m.QueryRefs) > 0 {
							v.Flow().Gap(5).Children(func() {
								for ri, qr := range m.QueryRefs {
									ref := qr
									lbl := orDefaultStr(ref.PageLabel, "原文")
									v.Key("comp-qref:" + strconv.Itoa(i) + ":" + strconv.Itoa(ri))
									chip := views.Interactive(tok, v.Row().Background(tok.AccentSoft).Radius(999).PadX(8).PadY(2).Hit(v.ID(), lbl))
									chip.Children(func() {
										v.Text(lbl).FontSize(11).Weight(gfx.WeightMedium).Color(tok.AccentText)
									})
									if chip.Clicked() {
										a.openQueryRef(ref)
									}
								}
							})
						}
						v.Row().Gap(6).PadTop(4).Children(func() {
							if v.Button("在完整问答打开").XSmall().Ghost().Clicked() {
								a.m.inspector.Open = false
								a.activateTab("thread")
							}
							if v.Button("沉淀为 Wiki").XSmall().Secondary().Clicked() {
								a.saveMessageToWiki(m)
							}
						})
					})
				}
			})
		})

		submitDrawerAsk := func() {
			q := strings.TrimSpace(a.m.readerAgentInput)
			if q == "" {
				return
			}
			bookID := ""
			if a.m.readerAgentScope == "book" {
				bookID = a.m.reader.BookID
			}
			if a.m.thread.ThreadID == "" {
				a.startNewThread()
				a.m.active = "reader"
				a.m.inspector.Open = true
				a.m.companionTab = "agent"
			}
			a.m.readerAgentInput = ""
			a.sendThreadQueryAsync(q, "chat", a.m.thread.SelectedModel, bookID)
		}
		v.Row().Gap(6).Items(v.Center).Children(func() {
			v.Key("comp-agent-input")
			f := v.TextField(&a.m.readerAgentInput, "向本书提问", "向本书或当前书架提问…").Grow(1)
			if f.Submitted() {
				submitDrawerAsk()
			}
			if v.Button("发送").Small().Primary().Disabled(a.m.thread.Busy || strings.TrimSpace(a.m.readerAgentInput) == "").Clicked() {
				submitDrawerAsk()
			}
		})
	})
}

func (a *App) drawMaintenanceDrawer(tok views.Tokens) {
	v.Drawer(&a.m.maintDrawerOpen, "维护与校准", v.DrawerSpec{
		Side:  v.DrawerRight,
		Size:  380,
		Inset: gfx.Insets{Top: 56},
	}, func() {
		a.m.health.BuildMode = views.NormalizeBuildMode(a.m.health.BuildMode)
		v.Column().Gap(14).FillWidth().Children(func() {
			// S1 -> S4 build card.
			views.GlassSurface(tok, v.Column().Pad(14).Gap(10).FillWidth(), tok.GlassCard, 14).Children(func() {
				v.Row().Items(v.Center).Gap(8).Children(func() {
					v.Text("S1 → S4 知识编译").FontSize(13).Weight(gfx.WeightSemibold).Color(tok.Text).Grow(1)
					if a.m.health.Building {
						views.Pill(fmt.Sprintf("%d%%", int(a.m.health.BuildProgress*100)), tok.AccentSoft, tok.AccentText)
					}
				})
				v.Choice(&a.m.health.BuildMode, []string{"inspect", "full", "deep"}, views.BuildModeLabel)
				if a.m.health.Building {
					v.Progress(a.m.health.BuildProgress).FillWidth()
					v.Text(orDefaultStr(a.m.health.BuildStage, "正在编译…")).FontSize(11.5).Color(tok.TextMuted).Ellipsis()
				}
				v.Row().Gap(6).Items(v.Center).Children(func() {
					if v.Button("预估费用").Small().Outline().Disabled(a.m.health.Building).Clicked() {
						a.runBuildAsync(a.m.health.BuildMode, a.m.health.BudgetUSD, true)
					}
					if v.Button("启动编译").Small().Primary().Grow(1).Disabled(a.m.health.Building).Clicked() {
						a.runBuildAsync(a.m.health.BuildMode, a.m.health.BudgetUSD, false)
					}
					if a.m.health.Building {
						if v.Button("暂停").Small().DangerOutline().Clicked() {
							a.cancelBuild()
						}
					}
				})
			})

			// Pending review anchors queue.
			v.Column().Gap(8).FillWidth().Children(func() {
				v.Row().Items(v.Center).Children(func() {
					v.Text(fmt.Sprintf("待复核锚点队列 (%d)", len(a.m.health.ReviewItems))).FontSize(13).Weight(gfx.WeightSemibold).Color(tok.Text).Grow(1)
					if len(a.m.health.ReviewItems) > 0 {
						if v.Button("全部采纳").XSmall().Ghost().Clicked() {
							a.resolveAllReviewAnchors()
						}
					}
				})
				if len(a.m.health.ReviewItems) == 0 {
					v.Row().Gap(6).Items(v.Center).PadY(6).Children(func() {
						views.StatusDot(tok.Green)
						v.Text("所有锚点均处于健康 active 状态。").FontSize(12.5).Color(tok.TextMuted)
					})
				} else {
					for _, ri := range a.m.health.ReviewItems {
						item := ri
						v.Key("maint-rev:" + item.AnchorID)
						v.Column().Background(tok.Paper).Border(1, tok.BorderSub).Radius(12).Pad(12).Gap(5).FillWidth().Children(func() {
							v.Row().Gap(6).Items(v.Center).Children(func() {
								v.Text(views.TruncateLabel(orDefaultStr(item.BookTitle, item.BookID), 18)).FontSize(12).Weight(gfx.WeightSemibold).Color(tok.Text).Grow(1).Ellipsis()
								v.Text(views.TruncateLabel(item.AnchorID, 14)).FontSize(10.5).Mono().Color(tok.WarnFg)
							})
							if strings.TrimSpace(item.Exact) != "" {
								v.Wrap("旧：" + views.TruncateLabel(item.Exact, 72)).FontSize(11.5).Color(tok.TextMuted)
							}
							if strings.TrimSpace(item.CandidateExact) != "" {
								v.Wrap("新：" + views.TruncateLabel(item.CandidateExact, 72)).FontSize(11.5).Color(tok.DirectFg)
							}
							v.Row().Gap(6).PadTop(2).Children(func() {
								if v.Button("采纳并升为 active").XSmall().Primary().Grow(1).Clicked() {
									a.resolveReviewAnchor(item.AnchorID, true)
								}
								if v.Button("拒绝").XSmall().Outline().Clicked() {
									a.resolveReviewAnchor(item.AnchorID, false)
								}
							})
						})
					}
				}
			})

			if a.m.updater.status == "available" {
				v.Row().Background(tok.AccentSoft).Border(1, tok.Accent.WithAlpha(0.25)).Radius(10).PadX(12).PadY(8).Gap(8).Items(v.Center).Children(func() {
					v.Text("有新版本 " + a.m.updater.latestVersion).FontSize(12).Weight(gfx.WeightSemibold).Color(tok.AccentText).Grow(1)
					if v.Button("前往更新").XSmall().Outline().Clicked() {
						a.m.maintDrawerOpen = false
						a.m.settings.Category = "general"
						a.activateTab("settings")
					}
				})
			}

			if strings.TrimSpace(a.m.lastExportPath) != "" {
				v.Row().Gap(6).Items(v.Center).Children(func() {
					v.Text("最近导出目录").FontSize(11.5).Color(tok.TextMuted).Grow(1)
					if v.Button("打开目录").XSmall().Ghost().Tooltip(a.m.lastExportPath).Clicked() {
						a.revealPath(a.m.lastExportPath)
					}
				})
			}

			v.Row().Justify(v.End).Children(func() {
				if v.Button("完整校对与维护 →").XSmall().Ghost().Clicked() {
					a.m.maintDrawerOpen = false
					a.activateTab("health")
				}
			})
		})
	}, func() {
		if v.Button("离线重建索引").Small().Outline().Grow(1).Clicked() {
			a.runReindexAsync()
		}
		if v.Button("全库 Lint 体检").Small().Outline().Grow(1).Disabled(a.m.health.LintRunning).Clicked() {
			a.runLintAsync()
		}
	})
}

func (a *App) activateTab(key string) {
	target := a.normalizeTabKey(key)
	if target == "" || target == a.currentTabKey() {
		a.setActiveTab(key)
		return
	}
	if !a.m.navRestoring {
		a.pushNav(a.captureNav())
	}
	a.setActiveTab(key)
}

// setActiveTab switches the active tab without touching back/forward history.
func (a *App) setActiveTab(key string) {
	a.setActiveTabInternal(key, true)
}

func (a *App) setActiveTabInternal(key string, saveCurrent bool) {
	target := a.normalizeTabKey(key)
	cur := a.currentTabKey()
	if target != "" && target != cur {
		if saveCurrent {
			a.saveCurrentDocSnapshot()
		}
		if strings.Contains(target, ":") && isDocTabKind(docTabKind(target)) {
			a.restoreDocTabKey(target)
		}
	}
	kind := docTabKind(target)
	if isDocTabKind(kind) {
		a.m.active = kind
	} else {
		a.m.active = target
	}
	if !viewSupportsInspector(target) {
		a.m.inspector.Open = false
	}
	if kind == "health" || target == "health" {
		a.refreshHealthQueues()
	}
	a.ensureOpenTab(target)
}

func (a *App) refreshHealthQueues() {
	if a.svc == nil || a.svc.Meta == nil || a.svc.Lib == nil {
		return
	}
	ctx := context.Background()
	books, _ := a.svc.Meta.ListBooks(ctx)
	stats, _ := a.svc.ListBookStats(ctx)
	a.refreshReviewQueues(ctx, books, stats)
	a.refreshCurationItems(a.svc.Lib)
	a.refreshUnmatchedWorks(ctx)
}

func viewSupportsInspector(key string) bool {
	switch docTabKind(key) {
	case "wiki", "reader", "thread", "outputs", "book_mindmap", "search":
		return true
	default:
		return false
	}
}

func (a *App) closeTab(tabKey string) {
	a.closeTabKey(tabKey)
}

func (a *App) closeActiveTab() {
	a.closeTabKey(a.currentTabKey())
}

func (a *App) cycleTab(delta int) {
	if len(a.m.openTabs) <= 1 {
		return
	}
	cur := a.currentTabKey()
	idx := 0
	for i, t := range a.m.openTabs {
		if t == cur || (!strings.Contains(t, ":") && docTabKind(cur) == t) {
			idx = i
			break
		}
	}
	n := len(a.m.openTabs)
	nextIdx := (idx + delta + n) % n
	a.activateTab(a.m.openTabs[nextIdx])
}

func tabIcon(key string) gfx.Icon {
	switch docTabKind(key) {
	case "library":
		return views.IconLibrary
	case "wiki":
		return views.IconWiki
	case "map":
		return views.IconMap
	case "book_mindmap":
		return views.IconMap
	case "outputs":
		return views.IconOutputs
	case "health":
		return views.IconHealth
	case "reader":
		return views.IconBook
	case "thread":
		return views.IconSparkles
	case "search":
		return views.IconSearch
	case "settings":
		return views.IconSettings
	default:
		return views.IconFileText
	}
}

func visibleTabSlice(tabs []string, active string, maxVisible int) []string {
	if maxVisible <= 0 || len(tabs) <= maxVisible {
		return tabs
	}
	activeIdx := 0
	for i, t := range tabs {
		if t == active {
			activeIdx = i
			break
		}
	}
	start := activeIdx - maxVisible/2
	if start < 0 {
		start = 0
	}
	if start+maxVisible > len(tabs) {
		start = len(tabs) - maxVisible
	}
	return tabs[start : start+maxVisible]
}

func (a *App) tabDisplayTitle(key string) string {
	kind := docTabKind(key)
	id := ""
	if strings.Contains(key, ":") {
		id = strings.TrimPrefix(key, kind+":")
	}
	switch kind {
	case "library":
		return "书库"
	case "wiki":
		if id != "" {
			if pg := a.m.wikiPages[id]; pg != nil && strings.TrimSpace(pg.Frontmatter.Title) != "" {
				return views.TruncateLabel(pg.Frontmatter.Title, 14)
			}
			if a.m.wiki.Slug == id && strings.TrimSpace(a.m.wiki.Title) != "" {
				return views.TruncateLabel(a.m.wiki.Title, 14)
			}
			if st, ok := a.m.wikiTabs[key]; ok && strings.TrimSpace(st.Title) != "" {
				return views.TruncateLabel(st.Title, 14)
			}
			return views.TruncateLabel(id, 14)
		}
		return "Wiki"
	case "map":
		return "知识地图"
	case "book_mindmap":
		if strings.TrimSpace(a.m.bookMindmap.BookTitle) != "" {
			return "导图 · " + views.TruncateLabel(a.m.bookMindmap.BookTitle, 10)
		}
		return "导图与矩阵"
	case "outputs":
		return "产出"
	case "health":
		return "校对与维护"
	case "reader":
		if id != "" {
			if a.m.reader.BookID == id && strings.TrimSpace(a.m.reader.BookTitle) != "" {
				return views.TruncateLabel(a.m.reader.BookTitle, 14)
			}
			if st, ok := a.m.readerTabs[key]; ok && strings.TrimSpace(st.BookTitle) != "" {
				return views.TruncateLabel(st.BookTitle, 14)
			}
			for _, b := range a.m.library.Books {
				if b.ID == id && strings.TrimSpace(b.Title) != "" {
					return views.TruncateLabel(b.Title, 14)
				}
			}
			return "精读器"
		}
		return "精读器"
	case "thread":
		if id != "" {
			if a.m.thread.ThreadID == id && strings.TrimSpace(a.m.thread.Title) != "" {
				return views.TruncateLabel(a.m.thread.Title, 12)
			}
			if st, ok := a.m.threadTabs[key]; ok && strings.TrimSpace(st.Title) != "" {
				return views.TruncateLabel(st.Title, 12)
			}
			for _, th := range a.m.workspace.Threads {
				if th.ID == id && strings.TrimSpace(th.Title) != "" {
					return views.TruncateLabel(th.Title, 12)
				}
			}
			return "对话"
		}
		return views.TruncateLabel(a.m.thread.Title, 12)
	case "onboarding":
		return "初始化向导"
	case "search":
		return "搜索"
	case "settings":
		return "设置"
	default:
		return key
	}
}

func (a *App) topbarTitleAndScope() (string, string) {
	activeKey := a.currentTabKey()
	kind := docTabKind(activeKey)
	title := a.tabDisplayTitle(activeKey)
	switch kind {
	case "library":
		title = "书库"
	case "wiki":
		if !strings.Contains(activeKey, ":") {
			title = "Wiki"
		}
	case "map":
		title = "知识图谱"
	case "book_mindmap":
		if !strings.Contains(activeKey, ":") {
			title = "单书导图"
		}
	case "outputs":
		title = "产出"
	case "reader":
		if !strings.Contains(activeKey, ":") {
			title = "精读"
		}
	case "health":
		title = "校对与维护"
	}
	scope := ""
	if a.m.library.FocusActive {
		scope = "范围 · " + orDefaultStr(a.m.library.FocusLabel, "当前范围")
		return title, scope
	}
	switch kind {
	case "library":
		scope = fmt.Sprintf("全部藏书 · %d 本", len(a.m.library.Books))
	case "wiki":
		scope = fmt.Sprintf("%d 篇条目", len(a.m.wiki.Items))
	case "outputs":
		scope = fmt.Sprintf("%d 份产出", len(a.m.outputs.Items))
	case "reader":
		if strings.TrimSpace(a.m.reader.BookTitle) != "" {
			scope = "精读"
		}
	case "thread":
		scope = "研究问答"
	case "health":
		if len(a.m.health.ReviewItems) > 0 {
			scope = fmt.Sprintf("%d 处待复核", len(a.m.health.ReviewItems))
		} else {
			scope = "索引正常"
		}
	case "settings":
		scope = "偏好与插件"
	}
	if len(a.m.libraries) > 1 && strings.TrimSpace(a.m.library.LibraryName) != "" {
		scope = orDefaultStr(a.m.library.LibraryName, scope)
	}
	return title, scope
}

func (a *App) drawTopTabsBar(tok views.Tokens) {
	leading, trailing := a.titlebarInsets()
	leftPad := float32(20)
	if !a.m.sidebarOpen && leading > 0 {
		leftPad = leading + 12
	}
	rightPad := float32(20)
	if trailing > 0 {
		rightPad = trailing + 12
	}

	activeKey := a.currentTabKey()
	kind := docTabKind(activeKey)
	title, _ := a.topbarTitleAndScope()
	if kind == "reader" && strings.TrimSpace(a.m.reader.BookTitle) != "" {
		title = views.TruncateLabel(a.m.reader.BookTitle, 28)
	} else if kind == "wiki" {
		title = "知识 Wiki"
	} else if kind == "map" || kind == "book_mindmap" {
		title = "图谱与多视图"
	} else if kind == "outputs" {
		title = "研究与产出"
	}

	v.Row().Height(56).FillWidth().Background(tok.GlassBar).PadSides(0, rightPad, 0, leftPad).Gap(10).Items(v.Center).MovesWindow().
		Draw(func(d *v.DrawContext) {
			if d == nil || d.Rect.Width <= 0 || d.Rect.Height <= 0 {
				return
			}
			d.Canvas.Fill(gfx.Rect{X: d.Rect.X, Y: d.Rect.Y, Width: d.Rect.Width, Height: 1}, tok.BorderSpec.WithAlpha(0.55))
			d.Canvas.Fill(gfx.Rect{X: d.Rect.X, Y: d.Rect.Y + d.Rect.Height - 1, Width: d.Rect.Width, Height: 1}, tok.BorderSub)
		}).
		Children(func() {
			if !a.m.sidebarOpen {
				if views.IconButton(tok, views.IconSidebarLeft, "展开侧栏").Tooltip("展开侧栏 (" + views.ShortcutHint(views.ActionToggleSidebar) + ")").Clicked() {
					a.m.sidebarOpen = true
				}
			}
			if kind == "reader" {
				if v.Button("书库").Icon(views.IconArrowLeft).Small().Ghost().Clicked() {
					a.m.inspector.Open = false
					a.activateTab("library")
				}
			} else {
				v.Key("nav-back")
				backBtn := v.Button("←").XSmall().Ghost().Tooltip("后退 (" + views.ShortcutHint(views.ActionNavBack) + ")").Disabled(len(a.m.navBack) == 0)
				if backBtn.Clicked() && len(a.m.navBack) > 0 {
					a.goBack()
				}
				v.Key("nav-forward")
				fwdBtn := v.Button("→").XSmall().Ghost().Tooltip("前进 (" + views.ShortcutHint(views.ActionNavForward) + ")").Disabled(len(a.m.navForward) == 0)
				if fwdBtn.Clicked() && len(a.m.navForward) > 0 {
					a.goForward()
				}
			}

			var docTabs []string
			for _, tk := range a.m.openTabs {
				if strings.Contains(tk, ":") && docTabKind(tk) == kind {
					docTabs = append(docTabs, tk)
				}
			}
			if len(docTabs) > 0 {
				shown := visibleTabSlice(docTabs, activeKey, 3)
				v.Row().Background(tok.CardAlt).Radius(9).Pad(2).Gap(2).Shrink(1).Items(v.Center).Children(func() {
					for _, tk := range shown {
						tabKey := tk
						isActive := tabKey == activeKey
						tabTitle := a.tabDisplayTitle(tabKey)
						bg, fg := tok.Clear, tok.TextMuted
						if isActive {
							bg, fg = tok.Elevated, tok.Text
						}
						v.Key("doc-tab:" + tabKey)
						pill := v.Row().Background(bg).Radius(7).PadSides(4, 6, 4, 10).Gap(4).Items(v.Center).Hit(v.ID(), tabTitle).Shrink(1)
						if isActive {
							pill = pill.Shadow(gfx.ShadowXS)
						}
						pill = views.Interactive(tok, pill)
						closed := false
						pill.Children(func() {
							t := v.Text(tabTitle).FontSize(12.5).Color(fg).Ellipsis().Shrink(1)
							if isActive {
								t.Weight(gfx.WeightSemibold)
							}
							if len(docTabs) > 1 {
								v.Key("doc-tab-close:" + tabKey)
								cls := v.Row().Radius(5).Pad(2).Hit(v.ID(), "关闭 "+tabTitle).Tooltip("关闭标签页")
								cls = views.Interactive(tok, cls)
								cls.Children(func() {
									v.Icon(views.IconClose).Size(10, 10).Color(tok.TextFaint)
								})
								if cls.Clicked() {
									closed = true
									a.closeTab(tabKey)
								}
							}
						})
						if pill.Clicked() && !closed {
							a.activateTab(tabKey)
						}
					}
				})
			} else {
				v.Text(title).FontSize(15).Weight(gfx.WeightSemibold).Color(tok.Text).Ellipsis().Shrink(1)
			}

			if a.m.scanOnlyFilter && kind == "library" {
				v.Key("topbar-scan-chip")
				chip := views.Interactive(tok, v.Row().Background(tok.AmberSoft).Radius(999).PadX(10).PadY(3).Gap(5).Items(v.Center).Hit(v.ID(), "清除扫描筛选"))
				chip.Children(func() {
					v.Text("扫描待识别").FontSize(11.5).Weight(gfx.WeightMedium).Color(tok.Amber)
					v.Icon(views.IconClose).Size(10, 10).Color(tok.Amber)
				})
				if chip.Clicked() {
					a.m.scanOnlyFilter = false
				}
			} else if a.m.library.FocusActive && (kind == "library" || kind == "wiki" || kind == "map" || kind == "outputs") {
				v.Key("topbar-scope-chip")
				scopeLbl := orDefaultStr(a.m.library.FocusLabel, "当前范围")
				chip := views.Interactive(tok, v.Row().Background(tok.AccentSoft).Radius(999).PadX(10).PadY(3).Gap(5).Items(v.Center).Hit(v.ID(), "清除范围 · "+scopeLbl))
				chip.Children(func() {
					v.Text(views.TruncateLabel(scopeLbl, 14)).FontSize(11.5).Weight(gfx.WeightMedium).Color(tok.AccentText)
					v.Icon(views.IconClose).Size(10, 10).Color(tok.AccentText)
				})
				if chip.Clicked() {
					a.clearFocusScope()
				}
			}

			v.Spacer()

			// View-specific 2-3 core right actions.
			switch kind {
			case "library":
				if len(a.m.library.Books) > 0 {
					v.Key("lib-filter-toggle")
					fActive := a.m.library.FilterOpen || a.m.library.FocusActive || strings.TrimSpace(a.m.library.Query) != ""
					fBtn := v.Button("筛选").Icon(views.IconSliders).Small().Shrink(0)
					if fActive {
						fBtn = fBtn.Secondary()
					} else {
						fBtn = fBtn.Outline()
					}
					if fBtn.Clicked() {
						a.m.library.FilterOpen = !a.m.library.FilterOpen
					}
				}
				v.Row().Background(tok.CardAlt).Radius(9).Pad(2).Gap(2).Shrink(0).Children(func() {
					for _, lm := range []struct{ key, label string }{
						{"shelf", "书架"},
						{"list", "列表"},
					} {
						mode := lm
						active := a.m.library.ViewMode == mode.key || (a.m.library.ViewMode == "" && mode.key == "shelf")
						bg, fg := tok.Clear, tok.TextMuted
						if active {
							bg, fg = tok.Elevated, tok.Text
						}
						v.Key("lib-mode:" + mode.key)
						seg := v.Row().Background(bg).Radius(7).PadX(10).PadY(4).Hit(v.ID(), mode.label)
						if active {
							seg = seg.Shadow(gfx.ShadowXS)
						}
						seg = views.Interactive(tok, seg)
						seg.Children(func() {
							t := v.Text(mode.label).FontSize(12).Color(fg)
							if active {
								t.Weight(gfx.WeightSemibold)
							}
						})
						if seg.Clicked() {
							a.m.library.ViewMode = mode.key
							a.persistPrefs()
						}
					}
				})
				if len(a.m.library.Books) > 0 {
					if v.Button("导入电子书").Icon(views.IconPlus).Small().Primary().Shrink(0).Clicked() {
						a.openBookPicker()
					}
				}

			case "reader":
				if a.m.reader.BookID != "" {
					v.Key("reader-toc-toggle")
					tocBtn := v.Button("目录").Icon(views.IconSidebarLeft).Small().Shrink(0)
					if !a.m.reader.TOCCollapsed {
						tocBtn = tocBtn.Secondary()
					} else {
						tocBtn = tocBtn.Ghost()
					}
					if tocBtn.Clicked() {
						a.m.reader.TOCCollapsed = !a.m.reader.TOCCollapsed
					}
					v.Row().Background(tok.CardAlt).Radius(9).Pad(2).Gap(2).Shrink(0).Children(func() {
						subView := a.m.reader.BookSubView
						if subView == "" {
							subView = "reader"
						}
						for _, tab := range []struct{ key, label string }{
							{"reader", "原文"},
							{"structure", "结构"},
							{"notes", "笔记"},
						} {
							t := tab
							active := subView == t.key
							bg, fg := tok.Clear, tok.TextMuted
							if active {
								bg, fg = tok.Elevated, tok.Text
							}
							v.Key("r-sub:" + t.key)
							seg := v.Row().Background(bg).Radius(7).PadX(9).PadY(3).Hit(v.ID(), t.label)
							if active {
								seg = seg.Shadow(gfx.ShadowXS)
							}
							seg = views.Interactive(tok, seg)
							seg.Children(func() {
								txt := v.Text(t.label).FontSize(12).Color(fg)
								if active {
									txt.Weight(gfx.WeightSemibold)
								}
							})
							if seg.Clicked() {
								a.m.reader.BookSubView = t.key
								if t.key == "structure" {
									a.loadBookMindmapState(a.m.reader.BookID)
								} else if t.key == "notes" {
									a.loadBookNotesState(a.m.reader.BookID)
								}
							}
						}
					})
				}
				v.Key("reader-aa-btn")
				aaBtn := v.Button("AA").Small().Outline().Shrink(0).Tooltip("调整字号与行距")
				if aaBtn.Clicked() {
					a.m.reader.AAPopoverOpen = !a.m.reader.AAPopoverOpen
					if a.m.reader.AAPopoverOpen {
						a.m.reader.ToolsOpen = false
					}
				}
				v.Popover(aaBtn, &a.m.reader.AAPopoverOpen, v.PopoverSpec{
					Width:  244,
					Side:   v.PopoverBottom,
					Align:  v.End,
					Offset: 6,
					Radius: 14,
				}, func() {
					views.RenderReaderAAPopover(tok, &a.m.reader)
				})
				v.Key("reader-tools-btn")
				toolsBtn := v.Button("阅读工具").Icon(views.IconMore).Small().Outline().Shrink(0).Tooltip("查找、书签、对照分栏与导图")
				if toolsBtn.Clicked() {
					a.m.reader.ToolsOpen = !a.m.reader.ToolsOpen
					if a.m.reader.ToolsOpen {
						a.m.reader.AAPopoverOpen = false
					}
				}
				v.Popover(toolsBtn, &a.m.reader.ToolsOpen, v.PopoverSpec{
					Width:  212,
					Side:   v.PopoverBottom,
					Align:  v.End,
					Offset: 6,
					Radius: 14,
				}, func() {
					v.Column().Gap(2).FillWidth().Children(func() {
						menuItem := func(label string, icon gfx.Icon, active bool, fn func()) {
							bg, fg := tok.Clear, tok.Text
							if active {
								bg, fg = tok.AccentSoft, tok.AccentText
							}
							v.Key("rtool:" + label)
							row := views.Interactive(tok, v.Row().Background(bg).Radius(8).PadX(10).PadY(7).Gap(8).Items(v.Center).Hit(v.ID(), label))
							row.Children(func() {
								v.Icon(icon).Size(13.5, 13.5).Color(fg)
								v.Text(label).FontSize(12.5).Color(fg).Grow(1)
							})
							if row.Clicked() {
								a.m.reader.ToolsOpen = false
								if fn != nil {
									fn()
								}
							}
						}
						menuItem("章节内查找", views.IconSearch, a.m.reader.FindOpen, func() {
							a.m.reader.FindOpen = true
							a.m.reader.FocusFindPending = true
						})
						bmLabel := "收藏书签"
						if a.m.reader.CurrentBookmarked {
							bmLabel = "取消书签"
						}
						if a.m.reader.BookID != "" && a.m.reader.SectionID != "" {
							menuItem(bmLabel, views.IconPin, a.m.reader.CurrentBookmarked, func() {
								a.toggleBookmark()
							})
						}
						menuItem("对照分栏", views.IconBook, a.m.reader.CompareOpen, func() {
							a.toggleReaderCompare()
						})
						if a.m.reader.PDFCanPreview {
							menuItem("查看原页对照", views.IconFileText, false, func() {
								a.renderReaderPageAsync(a.m.reader.PDFPageIndex)
							})
						}
						if a.m.reader.BookID != "" {
							menuItem("单书导图", views.IconMap, a.m.reader.BookSubView == "structure", func() {
								a.openBookMindmap(a.m.reader.BookID)
							})
						}
						if !a.m.reader.BookOrganized && a.m.reader.BookID != "" {
							menuItem("AI 整理本书", views.IconSparkles, false, func() {
								a.openOrganizeCurrentBook()
							})
						}
					})
				})
				compBtn := v.Button("证据与问答").Small().Shrink(0)
				if a.m.inspector.Open {
					compBtn = compBtn.Primary()
				} else {
					compBtn = compBtn.Outline()
				}
				if compBtn.Clicked() {
					a.m.inspector.Open = !a.m.inspector.Open
				}

			case "wiki":
				if strings.TrimSpace(a.m.wiki.Slug) != "" {
					lockIcon := views.IconUnlock
					lockLbl := "可自动编译"
					if a.m.wiki.Locked {
						lockIcon = views.IconLock
						lockLbl = "人工修订受保护"
					}
					if v.Button(lockLbl).Icon(lockIcon).Small().Outline().Shrink(0).Clicked() {
						a.toggleCurrentWikiLock()
					}
					if a.m.wiki.Editing {
						if v.Button("完成保存").Icon(views.IconCheck).Small().Primary().Shrink(0).Clicked() {
							a.saveCurrentWikiEdit()
							a.m.wiki.Editing = false
							a.m.wiki.Mode = "read"
						}
					} else {
						if v.Button("编辑").Small().Outline().Shrink(0).Clicked() {
							a.m.wiki.Editing = true
							a.m.wiki.Mode = "source"
							a.m.wiki.EditBody = a.m.wiki.Markdown
						}
					}
					if v.Button("从原典重建").Small().Outline().Shrink(0).Clicked() {
						a.rebuildWikiPageAsync(a.m.wiki.Slug)
					}
				}

			case "map", "book_mindmap":
				if a.m.atlasSub == "" {
					a.m.atlasSub = "graph"
				}
				v.Row().Background(tok.CardAlt).Radius(9).Pad(2).Gap(2).Shrink(0).Children(func() {
					for _, am := range []struct{ key, label string }{
						{"graph", "全库主题图谱"},
						{"mindmap", "单书棱镜导图"},
						{"matrix", "跨书主题矩阵"},
					} {
						sub := am
						active := a.m.atlasSub == sub.key
						bg, fg := tok.Clear, tok.TextMuted
						if active {
							bg, fg = tok.Elevated, tok.Text
						}
						v.Key("atlas-sub:" + sub.key)
						seg := v.Row().Background(bg).Radius(7).PadX(10).PadY(4).Hit(v.ID(), sub.label)
						if active {
							seg = seg.Shadow(gfx.ShadowXS)
						}
						seg = views.Interactive(tok, seg)
						seg.Children(func() {
							t := v.Text(sub.label).FontSize(12).Color(fg)
							if active {
								t.Weight(gfx.WeightSemibold)
							}
						})
						if seg.Clicked() {
							a.m.atlasSub = sub.key
							if sub.key == "mindmap" {
								targetBook := a.m.bookMindmap.BookID
								if targetBook == "" {
									targetBook = a.m.reader.BookID
								}
								if targetBook == "" && len(a.m.library.Books) > 0 {
									targetBook = a.m.library.Books[0].ID
								}
								if targetBook != "" {
									a.loadBookMindmapState(targetBook)
								}
							}
							if a.m.active != "map" {
								a.activateTab("map")
							}
						}
					}
				})

			case "outputs":
				if doc, ok := a.selectedOutputDoc(); ok {
					if v.Button("核验全部引文").Small().Outline().Shrink(0).Clicked() {
						a.verifyOutputDoc(doc)
						a.m.outputs.TriggerVerifySweep()
					}
					if doc.Kind == "ppt" {
						if v.Button("导出文稿").Icon(views.IconDownload).Small().Primary().Shrink(0).Clicked() {
							a.exportOutputPPTX(doc)
						}
					} else {
						if v.Button("导出文稿").Icon(views.IconDownload).Small().Primary().Shrink(0).Clicked() {
							a.exportOutputDoc(doc)
						}
					}
				}

			default:
				if viewSupportsInspector(activeKey) {
					inspBtn := views.IconButton(tok, views.IconPanelRight, "伴读检视器").Tooltip("伴读检视器 (" + views.ShortcutHint(views.ActionToggleInspector) + ")")
					if inspBtn.Clicked() {
						a.m.inspector.Open = !a.m.inspector.Open
					}
				}
			}
		})
}

func (a *App) drawSidebar(tok views.Tokens) {
	leading, _ := a.titlebarInsets()
	topLeftPad := float32(14)
	if leading > 0 {
		topLeftPad = leading + 8
	}

	v.Column().Width(224).Background(tok.GlassSidebar).FillHeight().
		Draw(func(d *v.DrawContext) {
			if d == nil || d.Rect.Width <= 0 || d.Rect.Height <= 0 {
				return
			}
			d.Canvas.Fill(gfx.Rect{X: d.Rect.X + d.Rect.Width - 1, Y: d.Rect.Y, Width: 1, Height: d.Rect.Height}, tok.BorderSpec.WithAlpha(0.42))
		}).
		Children(func() {
			// Top 56px brand region aligns with the floating glass topbar.
			v.Row().Height(56).FillWidth().PadSides(0, 10, 0, topLeftPad).Gap(8).Items(v.Center).MovesWindow().Children(func() {
				v.Image(views.BrandBitmap()).Size(22, 22).Radius(6)
				v.Text("Ardea").FontSize(15).Weight(gfx.WeightSemibold).Color(tok.Text).Shrink(0)
				v.Spacer()
				if leading == 0 {
					v.Key("sidebar-cmd-chip")
					cmd := views.Interactive(tok, v.Row().Hit(v.ID(), "搜索或提问").Tooltip("打开命令面板").Radius(6))
					cmd.Children(func() {
						views.Keycap(tok, views.ShortcutHint(views.ActionCommandPalette))
					})
					if cmd.Clicked() {
						a.m.palette.Open = true
						a.m.palette.Query = ""
						a.m.palette.Selected = 0
					}
				}
				if views.IconButton(tok, views.IconSidebarLeft, "收起侧栏").Tooltip("收起侧栏 (" + views.ShortcutHint(views.ActionToggleSidebar) + ")").Clicked() {
					a.m.sidebarOpen = false
				}
			})

			v.Column().PadX(10).PadY(4).Gap(10).Grow(1).Children(func() {
				if leading > 0 {
					v.Key("sidebar-palette-trigger")
					searchRow := v.Row().Background(tok.GlassPill).Border(1, tok.Border).Radius(9).PadX(9).PadY(5).Gap(7).Items(v.Center).Hit(v.ID(), "搜索或提问")
					searchRow = views.Interactive(tok, searchRow)
					searchRow.Children(func() {
						v.Icon(views.IconSearch).Size(12.5, 12.5).Color(tok.TextMuted)
						v.Text("检索书库、Wiki…").FontSize(12).Color(tok.TextMuted).Grow(1).Shrink(1).Ellipsis()
						views.Keycap(tok, views.ShortcutHint(views.ActionCommandPalette))
					})
					if searchRow.Clicked() {
						a.m.palette.Open = true
						a.m.palette.Query = ""
						a.m.palette.Selected = 0
					}
				}

				// Five primary destinations; active item uses elevated pill (no left vertical bar).
				navItems := []struct {
					Key   string
					Label string
					Icon  gfx.Icon
				}{
					{"library", "书库", views.IconLibrary},
					{"reader", "精读", views.IconBook},
					{"wiki", "Wiki", views.IconWiki},
					{"map", "图谱", views.IconMap},
					{"outputs", "产出", views.IconOutputs},
				}

				v.Column().Gap(2).Children(func() {
					for _, it := range navItems {
						item := it
						active := a.m.active == item.Key || (item.Key == "map" && a.m.active == "book_mindmap")
						bg := tok.Clear
						fg := tok.TextMuted
						iconCol := tok.TextMuted
						if active {
							bg = tok.Elevated
							fg = tok.AccentText
							iconCol = tok.Accent
						}
						v.Key("nav:" + item.Key)
						row := v.Row().Background(bg).Radius(10).PadX(10).Height(34).Gap(9).Items(v.Center).Hit(v.ID(), item.Label)
						if active {
							row = row.Shadow(gfx.ShadowXS)
						}
						row = views.Interactive(tok, row)
						row.Children(func() {
							v.Icon(item.Icon).Size(15, 15).Color(iconCol)
							txt := v.Text(item.Label).FontSize(13).Color(fg).Grow(1)
							if active {
								txt.Weight(gfx.WeightSemibold)
							}
							if item.Key == "library" {
								libCount := ""
								if a.m.library.FocusActive {
									libCount = fmt.Sprintf("%d/%d", a.scopedBookCount(), len(a.m.library.Books))
								} else if len(a.m.library.Books) > 0 {
									libCount = fmt.Sprintf("%d", len(a.m.library.Books))
								}
								if libCount != "" {
									v.Text(libCount).FontSize(11).Mono().Color(tok.TextFaint)
								}
							}
						})
						if row.Clicked() {
							if item.Key == "reader" && strings.TrimSpace(a.m.reader.BookID) == "" {
								if len(a.m.library.Books) > 0 {
									a.openReaderAt(a.m.library.Books[0].ID, "", "", "", true)
								} else {
									a.activateTab("library")
								}
							} else {
								a.activateTab(item.Key)
							}
						}
					}
				})

				v.Row().Height(1).FillWidth().Background(tok.BorderSub)

				// Shelves (Scope entry).
				v.Column().Gap(2).Children(func() {
					v.Row().PadX(8).PadBottom(2).Items(v.Center).Children(func() {
						v.Text("书架").FontSize(11).Weight(gfx.WeightMedium).Color(tok.TextFaint).Grow(1)
						if len(a.m.libraries) > 1 {
							v.Key("lib-switch-btn")
							sw := views.Interactive(tok, v.Row().Radius(5).PadX(5).PadY(1).Hit(v.ID(), "切换书库"))
							sw.Children(func() {
								v.Text(views.TruncateLabel(orDefaultStr(a.m.library.LibraryName, "书库"), 8)).FontSize(10.5).Color(tok.AccentText)
							})
							if sw.Clicked() {
								a.m.libSwitchOpen = !a.m.libSwitchOpen
							}
							v.Popover(sw, &a.m.libSwitchOpen, v.PopoverSpec{Width: 210, Side: v.PopoverBottom, Align: v.End, Offset: 4, Radius: 12}, func() {
								v.Column().Gap(3).FillWidth().Children(func() {
									for _, lib := range a.m.libraries {
										entry := lib
										v.Key("lib-opt:" + entry.Dir)
										row := views.Interactive(tok, v.Row().Radius(8).PadX(8).PadY(6).Gap(6).Items(v.Center).Hit(v.ID(), entry.Name))
										if entry.Active {
											row = row.Background(tok.AccentSoft)
										}
										row.Children(func() {
											v.Text(views.TruncateLabel(entry.Name, 16)).FontSize(12).Color(tok.Text).Grow(1).Ellipsis()
											if entry.Active {
												v.Icon(views.IconCheck).Size(12, 12).Color(tok.Accent)
											}
										})
										if row.Clicked() {
											a.m.libSwitchOpen = false
											a.switchLibrary(entry.Dir)
										}
									}
								})
							})
						}
					})

					// All Books.
					allActive := !a.m.library.FocusActive && !a.m.scanOnlyFilter
					allBg, allFg := tok.Clear, tok.TextMuted
					if allActive {
						allBg, allFg = tok.AccentSoft, tok.AccentText
					}
					v.Key("sb-shelf:all")
					allRow := views.Interactive(tok, v.Row().Background(allBg).Radius(8).PadX(10).Height(28).Items(v.Center).Hit(v.ID(), "侧栏书架 · 全部藏书"))
					allRow.Children(func() {
						t := v.Text("全部藏书").FontSize(12.5).Color(allFg).Grow(1).Ellipsis()
						if allActive {
							t.Weight(gfx.WeightSemibold)
						}
						v.Text(fmt.Sprintf("%d", len(a.m.library.Books))).FontSize(11).Mono().Color(tok.TextFaint)
					})
					if allRow.Clicked() {
						a.m.scanOnlyFilter = false
						if a.m.library.FocusActive {
							a.clearFocusScope()
						}
						a.activateTab("library")
					}

					// User-defined shelves.
					for si, sh := range a.m.library.Shelves {
						shelf := sh
						active := a.m.library.FocusActive && !a.m.scanOnlyFilter && a.m.library.FocusLabel == shelf.Name
						bg, fg := tok.Clear, tok.TextMuted
						if active {
							bg, fg = tok.AccentSoft, tok.AccentText
						}
						v.Key("sb-shelf:" + strconv.Itoa(si))
						sRow := views.Interactive(tok, v.Row().Background(bg).Radius(8).PadX(10).Height(28).Items(v.Center).Hit(v.ID(), "侧栏书架 · "+shelf.Name))
						sRow.Children(func() {
							t := v.Text(views.TruncateLabel(orDefaultStr(shelf.Name, shelf.ID), 12)).FontSize(12.5).Color(fg).Grow(1).Ellipsis()
							if active {
								t.Weight(gfx.WeightSemibold)
							}
						})
						if sRow.Clicked() {
							a.m.scanOnlyFilter = false
							a.setFocusScope(shelf.Scope, orDefaultStr(shelf.Name, shelf.ID))
							a.activateTab("library")
						}
					}

					// Scanned / low-text filter entry.
					if lowCnt := a.lowTextBookCount(); lowCnt > 0 {
						scanActive := a.m.scanOnlyFilter
						bg, fg := tok.Clear, tok.TextMuted
						if scanActive {
							bg, fg = tok.AmberSoft, tok.Amber
						}
						v.Key("sb-shelf:scan")
						sRow := views.Interactive(tok, v.Row().Background(bg).Radius(8).PadX(10).Height(28).Items(v.Center).Hit(v.ID(), "侧栏书架 · 扫描待识别"))
						sRow.Children(func() {
							t := v.Text("扫描待识别").FontSize(12.5).Color(fg).Grow(1).Ellipsis()
							if scanActive {
								t.Weight(gfx.WeightSemibold)
							}
							v.Text(fmt.Sprintf("%d", lowCnt)).FontSize(11).Mono().Color(tok.Amber)
						})
						if sRow.Clicked() {
							a.m.scanOnlyFilter = true
							a.activateTab("library")
						}
					}
				})

				v.Row().Height(1).FillWidth().Background(tok.BorderSub)

				// Threads section (preserves flat '对话' header + '新建问答' + collapsible '已归档 (N)').
				v.Row().PadX(8).Gap(4).Items(v.Center).Children(func() {
					v.Text("对话").FontSize(11).Weight(gfx.WeightMedium).Color(tok.TextFaint).Grow(1)
					v.Key("new-ask-btn")
					if views.IconButton(tok, views.IconPlus, "新建问答").Tooltip("新建问答 (" + views.ShortcutHint(views.ActionNewThread) + ")").Clicked() {
						a.startNewThread()
					}
					if views.IconButton(tok, views.IconSearch, "筛选对话").Tooltip("筛选对话").Clicked() {
						a.m.threadFilterOpen = !a.m.threadFilterOpen
						if !a.m.threadFilterOpen {
							a.m.threadFilterQuery = ""
						}
					}
				})
				if a.m.threadFilterOpen {
					v.Row().Gap(4).Items(v.Center).Children(func() {
						v.Key("thread-filter-input")
						v.TextField(&a.m.threadFilterQuery, "筛选对话", "筛选对话标题...").Grow(1)
						if strings.TrimSpace(a.m.threadFilterQuery) != "" {
							if views.IconButton(tok, views.IconClose, "清空筛选").Clicked() {
								a.m.threadFilterQuery = ""
							}
						}
					})
				}

				if !a.m.threadMenuOpen {
					a.m.threadMenuID = ""
				}
				fq := strings.ToLower(strings.TrimSpace(a.m.threadFilterQuery))
				var activeThreads, archivedThreads []views.Thread
				for _, th := range a.m.workspace.Threads {
					if fq != "" && !threadMatchesFilter(th, fq) {
						continue
					}
					if th.Archived {
						archivedThreads = append(archivedThreads, th)
					} else {
						activeThreads = append(activeThreads, th)
					}
				}

				v.Scroll().Grow(1).Children(func() {
					v.Column().Gap(2).Children(func() {
						if len(activeThreads) == 0 {
							hint := "点击 + 开始研究问答"
							if fq != "" {
								hint = "无匹配对话"
							}
							v.Text(hint).FontSize(11.5).Color(tok.TextFaint).PadX(8).PadY(6)
						} else {
							for _, th := range activeThreads {
								a.drawSidebarThreadRow(tok, th)
							}
						}

						if len(archivedThreads) > 0 {
							expanded := a.m.showArchivedThreads || fq != ""
							chev := views.IconChevronRight
							if expanded {
								chev = views.IconChevronDown
							}
							v.Key("archived-threads-toggle")
							archHdr := v.Row().Radius(6).PadSides(5, 8, 5, 6).Gap(5).Items(v.Center).
								Hit(v.ID(), fmt.Sprintf("已归档 (%d)", len(archivedThreads))).
								Children(func() {
									v.Icon(chev).Size(12, 12).Color(tok.TextFaint)
									v.Text(fmt.Sprintf("已归档 (%d)", len(archivedThreads))).FontSize(11).Color(tok.TextFaint).Grow(1)
								})
							if archHdr.Clicked() && fq == "" {
								a.m.showArchivedThreads = !a.m.showArchivedThreads
							}
							if expanded {
								for _, th := range archivedThreads {
									a.drawSidebarThreadRow(tok, th)
								}
							}
						}
					})
				})
			})

			// Single-row bottom utility footer: health dot pill (opens Maintenance Drawer) + theme + settings.
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)
			v.Row().Height(42).PadX(10).Gap(4).Items(v.Center).Children(func() {
				revCnt := len(a.m.health.ReviewItems)
				healthText := fmt.Sprintf("索引正常 · %d 锚点", a.totalAnchorCount())
				healthCol := tok.Green
				if revCnt > 0 {
					healthText = fmt.Sprintf("%d 处引文待复核", revCnt)
					healthCol = tok.Amber
				} else if a.m.health.Building {
					healthText = fmt.Sprintf("整理中 %d%%", int(a.m.health.BuildProgress*100))
					healthCol = tok.Accent
				}
				v.Key("sidebar-health")
				healthRow := v.Row().Grow(1).Shrink(1).Width(0).Radius(8).PadX(6).PadY(5).Gap(6).Items(v.Center).Hit(v.ID(), healthText).Tooltip("打开维护与校准")
				healthRow = views.Interactive(tok, healthRow)
				healthRow.Children(func() {
					views.StatusDot(healthCol)
					v.Text(healthText).FontSize(11).Color(tok.TextMuted).Grow(1).Shrink(1).Ellipsis()
				})
				if healthRow.Clicked() {
					a.refreshHealthQueues()
					a.m.maintDrawerOpen = true
				}
				themeIcon := views.IconMoon
				if a.m.settings.DarkMode {
					themeIcon = views.IconSun
				}
				if views.IconButton(tok, themeIcon, "切换深浅色主题").Clicked() {
					a.m.settings.DarkMode = !a.m.settings.DarkMode
					a.refreshTheme()
					a.persistPrefs()
				}
				if views.IconButton(tok, views.IconSettings, "设置中心").Tooltip("设置中心 (" + views.ShortcutHint(views.ActionSettings) + ")").Clicked() {
					a.activateTab("settings")
				}
			})
		})
}

func (a *App) threadOutputBadge(th views.Thread) string {
	for _, m := range th.Messages {
		if m.OutputID == "" {
			continue
		}
		for _, o := range a.m.workspace.Outputs {
			if o.ID == m.OutputID {
				return strings.ToUpper(o.Kind)
			}
		}
	}
	return ""
}

func threadMatchesFilter(th views.Thread, lowerQuery string) bool {
	if strings.Contains(strings.ToLower(th.Title), lowerQuery) {
		return true
	}
	for _, msg := range th.Messages {
		if strings.Contains(strings.ToLower(msg.Text), lowerQuery) {
			return true
		}
	}
	return false
}

func (a *App) drawSidebarThreadRow(tok views.Tokens, thread views.Thread) {
	tActive := a.m.active == "thread" && a.m.thread.ThreadID == thread.ID
	tBg := gfx.RGBA(0, 0, 0, 0)
	tFg := tok.TextMuted
	if thread.Archived {
		tFg = tok.TextFaint
	}
	if tActive {
		tBg = tok.AccentSoft
		tFg = tok.AccentText
	}
	icon := views.IconFileText
	iconCol := tok.TextFaint
	if thread.Pinned {
		icon = views.IconPin
		iconCol = tok.Accent
	} else if thread.Archived {
		icon = views.IconArchive
	}
	outKind := a.threadOutputBadge(thread)
	title := orDefaultStr(thread.Title, "新对话")
	v.Key("th:" + thread.ID)
	tRow := v.Row().Background(tBg).Radius(8).PadSides(4, 4, 4, 8).Gap(5).Items(v.Center).Hit(v.ID(), title)
	tRow = views.Interactive(tok, tRow)
	tRow.Children(func() {
		v.Icon(icon).Size(12, 12).Color(iconCol)
		tTxt := v.Text(views.TruncateLabel(title, 14)).FontSize(12).Color(tFg).Grow(1).Shrink(1).Ellipsis()
		if tActive {
			tTxt.Bold()
		}
		if outKind != "" {
			v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(4).PadX(4).PadY(1).Shrink(0).Children(func() {
				v.Text(outKind).FontSize(9.5).Color(tok.TextFaint).Weight(gfx.WeightMedium).Shrink(0)
			})
		}
		v.Key("th-more:" + thread.ID)
		moreBtn := v.Button("").Icon(views.IconMore).IconOnly().XSmall().Ghost().Tooltip("对话操作")
		if moreBtn.Clicked() {
			if a.m.threadMenuOpen && a.m.threadMenuID == thread.ID {
				a.m.threadMenuOpen = false
				a.m.threadMenuID = ""
			} else {
				a.m.threadMenuID = thread.ID
				a.m.threadMenuOpen = true
			}
		}
		if a.m.threadMenuID == thread.ID {
			v.Menu(moreBtn, &a.m.threadMenuOpen, func(menu *v.MenuItems) {
				a.renderThreadContextMenu(menu, thread)
			})
		}
	})
	if tRow.Clicked() {
		a.openThreadByID(thread.ID, true)
	}
	v.ContextMenu(tRow, func(menu *v.MenuItems) {
		a.renderThreadContextMenu(menu, thread)
	})
}

func (a *App) renderThreadContextMenu(menu *v.MenuItems, th views.Thread) {
	if menu.Item("重命名").Icon(views.IconEdit).Clicked() {
		a.openRenameThreadModal(th.ID)
	}
	pinLabel := "置顶对话"
	if th.Pinned {
		pinLabel = "取消置顶"
	}
	if menu.Item(pinLabel).Icon(views.IconPin).Clicked() {
		a.toggleThreadPinned(th.ID)
	}
	archLabel := "归档对话"
	if th.Archived {
		archLabel = "取消归档"
	}
	if menu.Item(archLabel).Icon(views.IconArchive).Clicked() {
		a.toggleThreadArchived(th.ID)
	}
	if menu.Item("导出 Markdown").Icon(views.IconDownload).Disabled(len(th.Messages) == 0).Clicked() {
		a.exportThread(th.ID)
	}
	menu.Separator()
	if menu.Item("删除对话").Icon(views.IconTrash).Destructive().Clicked() {
		a.openDeleteThreadModal(th.ID)
	}
}

func (a *App) drawThreadModals(tok views.Tokens) {
	if a.m.renameThreadOpen {
		submitRename := func() {
			title := strings.TrimSpace(a.m.renameThreadInput)
			if title == "" {
				return
			}
			id := a.m.renameThreadID
			a.m.renameThreadOpen = false
			a.renameThread(id, title)
		}
		v.Modal(&a.m.renameThreadOpen, "重命名对话", v.ModalSpec{Width: 420}, func() {
			v.Column().FillWidth().Gap(8).Children(func() {
				v.Text("输入新的对话标题").FontSize(12).Color(tok.TextMuted)
				v.Key("rename-thread-input")
				field := v.TextField(&a.m.renameThreadInput, "对话标题", "例如：柏拉图与亚里士多德理念论对比").FillWidth()
				if field.Submitted() {
					submitRename()
				}
			})
		}, func() {
			if v.Button("取消").Small().Ghost().Clicked() {
				a.m.renameThreadOpen = false
			}
			if v.Button("保存").Icon(views.IconCheck).Small().Disabled(strings.TrimSpace(a.m.renameThreadInput) == "").Clicked() {
				submitRename()
			}
		})
	}
	if a.m.deleteThreadOpen {
		v.Modal(&a.m.deleteThreadOpen, "删除对话", v.ModalSpec{Width: 420}, func() {
			v.Column().FillWidth().Gap(8).Children(func() {
				v.Wrap("确认删除对话「" + views.TruncateLabel(orDefaultStr(a.m.deleteThreadTitle, "新对话"), 36) + "」？").FontSize(13.5).Bold().Color(tok.Text)
				v.Wrap("删除后对话记录无法恢复；已保存为 Wiki 的笔记与已生成的产出文件会保留。").FontSize(12).Color(tok.TextMuted)
			})
		}, func() {
			if v.Button("取消").Small().Ghost().Clicked() {
				a.m.deleteThreadOpen = false
			}
			if v.Button("确认删除").Small().Danger().Clicked() {
				id := a.m.deleteThreadID
				a.m.deleteThreadOpen = false
				a.deleteThread(id)
			}
		})
	}
}

func orDefaultStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func (a *App) drawMainWorkspace(tok views.Tokens) {
	a.m.library.OCR = a.ocr
	a.m.reader.OCR = a.ocr
	switch a.m.active {
	case "search":
		views.RenderSearch(tok, &a.m.search, views.SearchActions{
			OnSearch: func(query string) {
				a.runSearch(query)
			},
			OnOpenHit: func(hit views.SearchHitItem) {
				a.openSearchHit(hit)
			},
			OnPinHit: func(hit views.SearchHitItem) {
				a.pinSearchHit(hit)
			},
			OnClearScope: func() {
				a.clearFocusScope()
				a.runSearch(a.m.search.Query)
			},
		})
	case "wiki":
		views.RenderWiki(tok, &a.m.wiki, views.WikiActions{
			OnSelectPage: func(slug string) {
				a.openWikiPage(slug, true)
			},
			OnSelectCite: func(anchorID string) {
				a.inspectAnchor(anchorID)
			},
			OnOpenWikiLink: func(slug string) {
				a.openWikiPage(slug, true)
			},
			OnChangeMode: func(mode string) {
				a.m.wiki.Mode = mode
				a.m.wiki.Editing = mode != "read"
				if mode == "split" {
					a.m.inspector.Open = false
				}
				if a.m.wiki.Editing {
					a.m.wiki.EditBody = a.m.wiki.Markdown
				}
			},
			OnToggleEdit: func() {
				a.m.wiki.Editing = !a.m.wiki.Editing
				if a.m.wiki.Editing {
					a.m.wiki.Mode = "source"
					a.m.wiki.EditBody = a.m.wiki.Markdown
				} else {
					a.m.wiki.Mode = "read"
				}
			},
			OnSaveEdit: func() {
				a.saveCurrentWikiEdit()
			},
			OnToggleLock: func() {
				a.toggleCurrentWikiLock()
			},
			OnRebuildPage: func(slug string) {
				a.rebuildWikiPageAsync(slug)
			},
			OnAskAboutPage: func(slug string) {
				a.startNewThread()
				a.m.thread.Input = fmt.Sprintf("结合当前书库，深入解析「%s」并列出不同书籍的观点分歧：", a.m.wiki.Title)
			},
			OnPinCite: func(anchorID string) {
				a.pinWikiCitation(anchorID)
			},
			OnCreatePage: func(title, pageType, body string) {
				a.createWikiPage(title, pageType, body)
			},
			OnRenamePage: func(slug, newTitle string) {
				a.renameWikiPage(slug, newTitle)
			},
			OnDeletePage: func(slug string) {
				a.deleteWikiPage(slug)
			},
			OnExportPage: func(slug string) {
				a.exportWikiPage(slug)
			},
		})

	case "map":
		switch a.m.atlasSub {
		case "mindmap":
			if a.m.bookMindmap.BookID == "" {
				targetBook := a.m.reader.BookID
				if targetBook == "" && len(a.m.library.Books) > 0 {
					targetBook = a.m.library.Books[0].ID
				}
				if targetBook != "" {
					a.loadBookMindmapState(targetBook)
				}
			}
			views.RenderBookMindmap(tok, &a.m.bookMindmap, a.bookMindmapActions())
		case "matrix":
			views.RenderCrossBookMatrix(tok, &a.m.mapState, a.m.library.Books, views.MapActions{
				OnOpenBook: func(bookID string) {
					a.openReaderAt(bookID, "", "", "", true)
				},
				OnOpenWiki: func(slug string) {
					a.openWikiPage(slug, true)
				},
				OnAskNode: func(slug, title string) {
					a.startNewThread()
					a.m.thread.OutputMode = "syntopical"
					a.m.thread.Input = title
				},
			}, func(anchorID string) {
				a.jumpToAnchorInReader(anchorID)
			})
		default:
			views.RenderMap(tok, &a.m.mapState, views.MapActions{
				OnSelectNode: func(slug string) {
					a.m.mapState.SelectedSlug = slug
				},
				OnOpenWiki: func(slug string) {
					a.openWikiPage(slug, true)
				},
				OnOpenBook: func(bookID string) {
					a.openReaderAt(bookID, "", "", "", true)
				},
				OnAskNode: func(slug, title string) {
					a.startNewThread()
					a.m.thread.Input = fmt.Sprintf("结合当前书库，深入解析概念「%s」的定义、演进与不同作者的立场分歧：", title)
				},
				OnCompileNode: func(slug string) {
					a.rebuildWikiPageAsync(slug)
				},
				OnAddMerge: func(canonicalSlug, alias string) {
					a.addMergeRule(canonicalSlug, alias)
				},
				OnSetMode: func(mode string) {
					a.setMapMode(mode)
				},
				OnAddRelation: func(subject, target, kind string) {
					a.addConceptRelation(subject, target, kind)
				},
				OnRemoveRelation: func(subject, target, kind string) {
					a.removeConceptRelation(subject, target, kind)
				},
			})
		}

	case "outputs":
		a.m.outputs.Pinboard = a.m.pinboard.Items
		a.m.outputs.PinboardCount = len(a.m.pinboard.Items)
		views.RenderOutputs(tok, &a.m.outputs, views.OutputsActions{
			OnNewThread: func() {
				a.startNewThread()
			},
			OnGenerateFromPinboard: func(kind string) {
				a.generateOutputFromPinboard(kind)
			},
			OnRemovePin: func(id string) {
				a.removePinboardItem(id)
			},
			OnSelectDoc: func(id string) {
				a.m.outputs.SelectedID = id
				a.verifyOutputByID(id)
			},
			OnSelectCite: func(anchorID string) {
				a.inspectAnchor(anchorID)
			},
			OnSaveMD: func(id, md string) {
				a.saveOutputMarkdown(id, md)
			},
			OnSaveDoc: func(doc views.OutputDoc) {
				a.saveOutputDoc(doc)
			},
			OnRenameDoc: func(id, title string) {
				a.renameOutput(id, title)
			},
			OnExportDoc: func(doc views.OutputDoc) {
				a.exportOutputDoc(doc)
			},
			OnExportPPTX: func(doc views.OutputDoc) {
				a.exportOutputPPTX(doc)
			},
			OnExportMarp: func(doc views.OutputDoc) {
				a.exportOutputMarp(doc)
			},
			OnVerifyDoc: func(doc views.OutputDoc) {
				a.m.outputs.TriggerVerifySweep()
				a.verifyOutputDoc(doc)
			},
			OnDeleteDoc: func(id string) {
				a.deleteOutput(id)
			},
			OnRevealPath: func(path string) {
				a.revealPath(path)
			},
		})

	case "book_mindmap":
		views.RenderBookMindmap(tok, &a.m.bookMindmap, views.BookMindmapActions{
			OnBackToLibrary: func() {
				a.activateTab("library")
			},
			OnOpenReader: func(bookID, sectionID string) {
				a.openReaderAt(bookID, sectionID, "", "", true)
			},
			OnOpenWiki: func(slug string) {
				a.openWikiPage(slug, true)
			},
			OnInspectAnchor: func(anchorID string) {
				a.inspectAnchor(anchorID)
			},
			OnSelectNode: func(node model.MindmapNode) {
				// Selecting a node updates the mindmap's right-side detail drawer without hijacking navigation.
			},
			OnSelectCell: func(cell model.MatrixCell) {
				if len(cell.AnchorIDs) > 0 {
					a.inspectAnchor(cell.AnchorIDs[0])
				} else if cell.WikiSlug != "" {
					a.openWikiPage(cell.WikiSlug, true)
				}
			},
			OnRunDeepBuild: func(bookID string) {
				a.triggerBookDeepBuild(bookID)
			},
			OnExport: func(format string) {
				a.exportBookMindmap(format)
			},
		})

	case "health":
		views.RenderHealth(tok, &a.m.health, views.HealthActions{
			OnRunBuild: func(mode, budgetUSD string, dryRun bool) {
				a.runBuildAsync(mode, budgetUSD, dryRun)
			},
			OnRunFullAlignment: func() {
				a.runBuildAsync("full", a.m.health.BudgetUSD, false)
			},
			OnLoadImpact: func(bookID string) {
				a.loadBookImpact(bookID)
			},
			OnCancelBuild: func() {
				a.cancelBuild()
			},
			OnReindex: func() {
				a.runReindexAsync()
			},
			OnRunLint: func() {
				a.runLintAsync()
			},
			OnOpenWiki: func(slug string) {
				a.openWikiPage(slug, true)
			},
			OnOpenAnchor: func(anchorID string) {
				a.inspectAnchor(anchorID)
			},
			OnResolveReview: func(anchorID string, accept bool) {
				a.resolveReviewAnchor(anchorID, accept)
			},
			OnResolveAllReviews: func() {
				a.resolveAllReviewAnchors()
			},
			OnJumpReview: func(anchorID string) {
				a.jumpToReviewAnchor(anchorID)
			},
			OnAddCuration: func(kind, termA, termB string) {
				a.addCurationRule(kind, termA, termB)
			},
			OnDeleteCuration: func(kind, title string) {
				a.deleteCurationRule(kind, title)
			},
		})

	case "reader":
		views.RenderReader(tok, &a.m.reader, views.ReaderActions{
			OnSelectChapter: func(sectionID string) {
				a.openReaderAt(a.m.reader.BookID, sectionID, "", "", true)
			},
			OnPrevChapter: func() {
				a.openAdjacentChapter(-1)
			},
			OnNextChapter: func() {
				a.openAdjacentChapter(1)
			},
			OnJumpPassage: func(index int) {
				a.jumpToReaderPassage(index)
			},
			OnWindowChange: func(delta int) {
				w := a.m.reader.Window + delta
				if w < 1 {
					w = 1
				}
				if w > 8 {
					w = 8
				}
				a.m.reader.Window = w
			},
			OnBackToLibrary: func() {
				a.activateTab("library")
			},
			OnOpenMindmap: func(bookID string) {
				a.openBookMindmap(bookID)
			},
			OnSelectBookSubView: func(sub string) {
				if sub == "structure" && a.m.reader.BookID != "" {
					a.loadBookMindmapState(a.m.reader.BookID)
				} else if sub == "notes" && a.m.reader.BookID != "" {
					a.loadBookNotesState(a.m.reader.BookID)
				}
			},
			OnSelectBookNoteSlug: func(slug string) {
				a.selectBookNoteSlug(slug)
			},
			OnOpenBookNoteInWiki: func(slug string) {
				a.openWikiPage(slug, true)
			},
			OnSelectBookNoteCite: func(anchorID string) {
				a.inspectAnchor(anchorID)
			},
			OnToggleInspector: func() {
				a.m.inspector.Open = !a.m.inspector.Open
				if a.m.inspector.Open && a.m.inspector.Tab == "" {
					a.m.inspector.Tab = "annotations"
				}
			},
			OnSelectPassage: func(index int, selectedText string) {
				a.selectPassage(index, selectedText)
			},
			OnQuotePassage: func(index int) {
				a.selectPassageForQuote(index)
			},
			OnPinPassage: func(index int) {
				a.pinReaderPassage(index)
			},
			OnAskPassage: func(index int) {
				a.askAboutPassage(index)
			},
			OnRenderPage: func(pageIndex int) {
				a.renderReaderPageAsync(pageIndex)
			},
			OnStartBookOCR: func(bookID string) {
				a.startBookOCR(bookID)
			},
			OnAdoptBookOCR: func() {
				a.adoptBookOCR()
			},
			OnCancelBookOCR: func() {
				a.cancelBookOCR()
			},
			OnKeepBookOCR: func() {
				a.keepBookOCR()
			},
			OnOpenOCRPlugins: func() {
				a.openOCRPlugins()
			},
			OnToggleCompare: func() {
				a.toggleReaderCompare()
			},
			OnCompareMode: func(mode string) {
				a.setReaderCompareMode(mode)
			},
			OnCompareSelectBook: func(bookID string) {
				a.selectReaderCompareBook(bookID)
			},
			OnCompareSelectChapter: func(sectionID string) {
				a.selectReaderCompareChapter(sectionID)
			},
			OnComparePrevChapter: func() {
				a.moveReaderCompareChapter(-1)
			},
			OnCompareNextChapter: func() {
				a.moveReaderCompareChapter(1)
			},
			OnCompareSelectWiki: func(slug string) {
				a.selectReaderCompareWiki(slug)
			},
			OnToggleBookmark: func() {
				a.toggleBookmark()
			},
			OnJumpBookmark: func(bm views.Bookmark) {
				a.jumpToBookmark(bm)
			},
			OnDeleteBookmark: func(id string) {
				a.deleteBookmark(id)
			},
			OnOrganizeBook: func() {
				a.openOrganizeCurrentBook()
			},
		})
	case "thread":
		views.RenderThread(tok, &a.m.thread, views.ThreadActions{
			OnSend: func(prompt, outputMode, model, bookID string) {
				a.sendThreadQueryAsync(prompt, outputMode, model, bookID)
			},
			OnStop: func() {
				a.stopThreadQuery(a.m.thread.ThreadID)
			},
			OnNewThread: func() {
				a.startNewThread()
			},
			OnSelectCite: func(anchorID string) {
				a.inspectAnchor(anchorID)
			},
			OnOpenWikiLink: func(slug string) {
				a.openWikiPage(slug, true)
			},
			OnOpenOutput: func(outputID string) {
				a.openOutputByID(outputID, true)
			},
			OnSaveToWiki: func(msg views.ThreadMessage) {
				a.saveMessageToWiki(msg)
			},
			OnSelectQueryRef: func(ref views.QueryRef) {
				a.openQueryRef(ref)
			},
			OnPreflight: func() {
				a.runThreadPreflight()
			},
			OnClearEvidence: func() {
				a.clearThreadEvidence()
			},
			OnRenameThread: func() {
				if a.m.thread.ThreadID != "" {
					a.openRenameThreadModal(a.m.thread.ThreadID)
				}
			},
			OnTogglePin: func() {
				if a.m.thread.ThreadID != "" {
					a.toggleThreadPinned(a.m.thread.ThreadID)
				}
			},
			OnToggleArchive: func() {
				if a.m.thread.ThreadID != "" {
					a.toggleThreadArchived(a.m.thread.ThreadID)
				}
			},
			OnExportThread: func() {
				if a.m.thread.ThreadID != "" {
					a.exportThread(a.m.thread.ThreadID)
				}
			},
			OnDeleteThread: func() {
				if a.m.thread.ThreadID != "" {
					a.openDeleteThreadModal(a.m.thread.ThreadID)
				}
			},
			OnCopyMessage: func(msg views.ThreadMessage) {
				a.copyThreadMessage(msg)
			},
			OnRegenerateLast: func() {
				a.regenerateLastThreadTurn()
			},
			OnEditAndRerun: func(msgID, newPrompt string) {
				a.editAndRerunThreadMessage(msgID, newPrompt)
			},
			OnDeleteTurn: func(msgID string) {
				a.deleteThreadTurn(msgID)
			},
			OnDepthChange: func(depth string) {
				a.persistCurrentThreadContext()
			},
			OnModelChange: func(model string) {
				a.persistCurrentThreadContext()
			},
			OnScopeChanged: func() {
				a.persistCurrentThreadContext()
			},
			OnClearFocusScope: func() {
				a.clearFocusScope()
			},
		})

	case "onboarding":
		views.RenderOnboarding(tok, &a.m.onboarding, views.OnboardingActions{
			OnSelectDir: func() {
				a.openLibraryPicker()
			},
			OnImportMagpie: func() {
				if len(a.m.settings.MagpieSources) > 0 {
					a.applyMagpie(0)
					a.m.onboarding.HasModels = true
				} else {
					a.m.toasts.Show("未找到本机已有配置", "请前往设置手动填写模型信息", v.ToastInfo)
				}
			},
			OnOpenSettings: func() {
				a.m.settings.Category = "models"
				a.activateTab("settings")
			},
			OnImportBook: func() {
				a.openBookPicker()
			},
			OnFinish: func() {
				a.activateTab("library")
			},
		})

	case "settings":
		views.RenderSettings(tok, &a.m.settings, views.SettingsActions{
			OnThemeOrLayoutChanged: func() {
				a.refreshTheme()
				a.persistPrefs()
			},
			OnSwitchLibrary: func() {
				a.openLibraryPicker()
			},
			OnSelectLibrary: func(dir string) {
				a.switchLibrary(dir)
			},
			OnCreateLibrary: func(name, dir string) {
				a.createNewLibrary(name, dir)
			},
			OnApplyMagpie: func(idx int) {
				a.applyMagpie(idx)
			},
			OnSaveConfig: func() {
				a.saveSettingsConfig()
			},
			OnExportObsidian: func() {
				a.exportKnowledgeAsync("obsidian")
			},
			OnExportHTML: func() {
				a.exportKnowledgeAsync("html")
			},
			OnRevealPath: func(path string) {
				a.revealPath(path)
			},
			OnOpenHealth: func() {
				a.activateTab("health")
			},
			OnOpenOnboarding: func() {
				a.activateTab("onboarding")
			},
			OnCheckUpdates: func() {
				a.CheckForUpdatesAsync(false)
			},
			OnInstallUpdate: func() {
				a.DownloadAndInstallUpdateAsync()
			},
			OnSetUpdateSource: func(source string) {
				a.SetUpdateSource(source)
			},
			OnSetAutoCheckUpdates: func(enabled bool) {
				a.SetAutoCheckUpdates(enabled)
			},
			OnSkipUpdate: func() {
				a.SkipAvailableUpdate()
			},
			OnCancelUpdateDownload: func() {
				a.CancelUpdateDownload()
			},
			OnOpenUpdateNotes: func() {
				a.OpenUpdateNotes()
			},
			OnSavePageType: func(pt model.PageTypeSchema) {
				a.savePageTypeSchema(pt)
			},
			OnDeletePageType: func(typeName string) {
				a.deletePageTypeSchema(typeName)
			},
			OnResetPageType: func(typeName string) {
				a.resetPageTypeSchema(typeName)
			},
			OnSavePrompt: func(name, content string) {
				a.savePromptTemplate(name, content)
			},
			OnResetPrompt: func(name string) {
				a.resetPromptTemplate(name)
			},
			OnSaveWikiRules: func(cfg model.SchemaWikiConfig) {
				a.saveWikiSchemaRules(cfg)
			},
			OnResetWikiRules: func() {
				a.resetWikiSchemaRules()
			},
			OnPickPluginPackage: func() {
				a.pickPluginPackage()
			},
			OnConfirmPluginInstall: func() {
				a.confirmPluginInstall()
			},
			OnCancelPluginInstall: func() {
				a.cancelPluginInstall()
			},
			OnTestPlugin: func(id string) {
				a.testPlugin(id)
			},
			OnCancelPluginTest: func(id string) {
				a.cancelPluginTest(id)
			},
			OnSetPluginEnabled: func(id string, enabled bool) {
				a.setPluginEnabled(id, enabled)
			},
			OnUninstallPlugin: func(id string, purgeData bool) {
				a.uninstallPlugin(id, purgeData)
			},
			OnOpenPluginConfig: func(id string) {
				a.openPluginConfig(id)
			},
			OnClosePluginConfig: func() {
				a.closePluginConfig()
			},
			OnSavePluginConfig: func(testAfter bool) {
				a.savePluginConfig(testAfter)
			},
			OnPickPluginConfigPath: func(key string) {
				a.pickPluginConfigPath(key)
			},
			OnSaveScenePolicy: func(cfg model.ParsersConfig) {
				a.saveSceneParserPolicy(cfg)
			},
			OnConfirmPluginGrant: func() {
				a.confirmPluginGrant()
			},
			OnCancelPluginGrant: func() {
				a.cancelPluginGrant()
			},
			OnSaveParserPolicy: func(cfg model.ParsersConfig) {
				a.saveParserPolicy(cfg)
			},
			OnRunPluginDoctor: func(runCheck bool) {
				a.runPluginDoctor(runCheck)
			},
			OnRegisterPlugin: func(in views.PluginRegisterInput) {
				a.registerMachinePlugin(in)
			},
			OnTogglePluginAuto: func(id string, allowAuto bool) {
				a.toggleMachinePluginAuto(id, allowAuto)
			},
			OnRemovePlugin: func(id string) {
				a.removeMachinePlugin(id)
			},
		})

	default: // "library"
		views.RenderLibrary(tok, &a.m.library, views.LibraryActions{
			OnImport: func() {
				a.openBookPicker()
			},
			OnOpenDir: func() {
				a.openLibraryPicker()
			},
			OnSelectLibrary: func(dir string) {
				a.switchLibrary(dir)
			},
			OnReadBook: func(bookID string) {
				a.openReaderAt(bookID, "", "", "", true)
			},
			OnOpenMindmap: func(bookID string) {
				a.openBookMindmap(bookID)
			},
			OnAskBook: func(bookID string) {
				a.startNewThreadForBook(bookID)
			},
			OnToggleView: func(mode string) {
				a.m.library.ViewMode = mode
				a.persistPrefs()
			},
			OnSortChange: func(sortBy string) {
				a.m.library.SortBy = sortBy
				a.persistPrefs()
			},
			OnSelectBook: func(bookID string) {
				a.selectLibraryBook(bookID)
			},
			OnToggleNew: func() {
				a.m.library.ShowNewLib = !a.m.library.ShowNewLib
			},
			OnCreateLib: func(name, dir string) {
				a.createNewLibrary(name, dir)
			},
			OnFocusScope: func(scope model.Scope, label string) {
				a.setFocusScope(scope, label)
			},
			OnClearFocus: func() {
				a.clearFocusScope()
			},
			OnToggleFocusBar: func() {
				a.m.library.FocusBarCollapsed = !a.m.library.FocusBarCollapsed
			},
			OnSaveShelf: func(def model.ShelfDefinition) {
				a.saveShelf(def)
			},
			OnDeleteShelf: func(id string) {
				a.deleteShelf(id)
			},
			OnSaveClassification: func(bookID string, c model.BookClassification) {
				a.saveBookClassification(bookID, c)
			},
			OnSaveBookLens: func(bookID, primary string, secondary []string) {
				a.saveBookLens(bookID, primary, secondary)
			},
			OnDeleteBook: func(bookID string) {
				a.deleteLibraryBook(bookID)
			},
			OnReparseBook: func(bookID string) {
				a.reparseLibraryBook(bookID)
			},
			OnStartBookOCR: func(bookID string) {
				a.startBookOCR(bookID)
			},
			OnAdoptBookOCR: func() {
				a.adoptBookOCR()
			},
			OnCancelBookOCR: func() {
				a.cancelBookOCR()
			},
			OnKeepBookOCR: func() {
				a.keepBookOCR()
			},
			OnOpenOCRPlugins: func() {
				a.openOCRPlugins()
			},
			OnOrganizeBooks: func(bookIDs []string, mode string, dryRun bool) {
				a.runBuildForBooksAsync(bookIDs, mode, a.m.health.BudgetUSD, dryRun)
			},
			OnCancelBuild: func() {
				a.cancelBuild()
			},
			OnOpenModelSettings: func() {
				a.m.settings.Category = "models"
				a.activateTab("settings")
			},
			OnOpenWiki: func() {
				a.activateTab("wiki")
			},
		})
	}
}

func (a *App) scopedBookCount() int {
	if !a.m.library.FocusActive {
		return len(a.m.library.Books)
	}
	if len(a.m.library.FocusBookIDs) == 0 {
		return 0
	}
	allowed := make(map[string]bool, len(a.m.library.FocusBookIDs))
	for _, id := range a.m.library.FocusBookIDs {
		allowed[id] = true
	}
	n := 0
	for _, b := range a.m.library.Books {
		if allowed[b.ID] {
			n++
		}
	}
	return n
}

func (a *App) openBookPicker() {
	title, pattern := a.bookPickerOptions()
	ctx, _, gen, done := a.beginBackground()
	go func() {
		defer done()
		if ctx.Err() != nil {
			return
		}
		paths, err := app.OpenFiles(app.OpenFileOptions{
			Title: title,
			Filters: []app.FileFilter{
				{Name: "Books", Pattern: pattern},
			},
		})
		if err != nil || len(paths) == 0 || ctx.Err() != nil {
			return
		}
		a.post(func() {
			if a.libGenNow() != gen {
				return
			}
			a.importFiles(paths)
		})
	}()
}

func (a *App) openLibraryPicker() {
	ctx, _, gen, done := a.beginBackground()
	go func() {
		defer done()
		if ctx.Err() != nil {
			return
		}
		dir, err := app.OpenDirectory(app.OpenDirectoryOptions{
			Title: "选择或打开 Ardea 书库目录",
		})
		if err != nil || strings.TrimSpace(dir) == "" || ctx.Err() != nil {
			return
		}
		a.post(func() {
			if a.libGenNow() != gen {
				return
			}
			a.switchLibrary(dir)
		})
	}()
}

func (a *App) confirmAnchor(anchorID string) {
	if a.svc == nil || a.svc.Meta == nil || strings.TrimSpace(anchorID) == "" {
		a.m.toasts.Show("确认失败", "书库或锚点未就绪", v.ToastError)
		return
	}
	updated, err := a.svc.ResolveNeedsReviewAnchor(context.Background(), anchorID, true)
	if err != nil {
		a.m.status = "确认锚点失败：" + err.Error()
		a.m.toasts.Show("确认失败", err.Error(), v.ToastError)
		return
	}
	a.refreshAll()
	a.inspectAnchor(anchorID)
	status := model.AnchorActive
	if updated != nil && updated.Status != "" {
		status = updated.Status
	}
	a.m.status = fmt.Sprintf("锚点 %s 已确认：状态 %s", anchorID, status)
	a.m.toasts.Show("锚点已确认", "状态已更新为 "+string(status), v.ToastSuccess)
}

func (a *App) rejectAnchor(anchorID string) {
	if a.svc == nil || a.svc.Meta == nil || strings.TrimSpace(anchorID) == "" {
		a.m.toasts.Show("拒绝失败", "书库或锚点未就绪", v.ToastError)
		return
	}
	updated, err := a.svc.ResolveNeedsReviewAnchor(context.Background(), anchorID, false)
	if err != nil {
		a.m.status = "标记失锚失败：" + err.Error()
		a.m.toasts.Show("拒绝失败", err.Error(), v.ToastError)
		return
	}
	a.refreshAll()
	a.inspectAnchor(anchorID)
	status := model.AnchorOrphaned
	if updated != nil && updated.Status != "" {
		status = updated.Status
	}
	a.m.status = fmt.Sprintf("锚点 %s 已标记失锚：状态 %s", anchorID, status)
	a.m.toasts.Show("已标记失锚", "状态已更新为 "+string(status), v.ToastSuccess)
}

func (a *App) resolveReviewAnchor(anchorID string, accept bool) {
	if accept {
		a.confirmAnchor(anchorID)
	} else {
		a.rejectAnchor(anchorID)
	}
}

func (a *App) jumpToReviewAnchor(anchorID string) {
	a.jumpToAnchorInReader(anchorID)
}

func (a *App) persistBookAnnotations(bookID string, all []views.Annotation) error {
	if a.svc == nil || a.svc.Lib == nil {
		return fmt.Errorf("未打开书库")
	}
	bookAnns := make([]views.Annotation, 0)
	for _, an := range all {
		if an.BookID == bookID {
			bookAnns = append(bookAnns, an)
		}
	}
	return views.SaveBookAnnotations(a.svc.Lib.Root, bookID, bookAnns)
}

func (a *App) addAnnotation(note string) {
	note = strings.TrimSpace(note)
	if note == "" {
		return
	}
	bookID := a.m.reader.BookID
	if a.svc == nil || a.svc.Lib == nil || strings.TrimSpace(bookID) == "" {
		a.m.status = "保存批注失败：未打开书库或未选择原典书籍"
		a.m.toasts.Show("保存批注失败", "未打开书库或未选择原典书籍", v.ToastError)
		return
	}
	scope := workspace.AnnotationScopeBook
	if strings.TrimSpace(a.m.reader.SectionID) != "" {
		scope = workspace.AnnotationScopeSection
	}
	ann := views.Annotation{
		ID:        workspace.NewID("ann"),
		BookID:    bookID,
		Scope:     scope,
		SectionID: a.m.reader.SectionID,
		Note:      note,
		CreatedAt: views.NowStamp(),
	}
	quote := strings.TrimSpace(a.m.reader.SelectionQuote)
	if quote != "" {
		ann.Quote = quote
		ann.ParagraphIdx = a.m.reader.SelectedPassage
		ann.Original = &workspace.AnnotationOriginal{
			RevisionID: a.m.reader.RevisionID,
			Quote:      quote,
		}
		if a.m.reader.SelectedPassage >= 0 && a.m.reader.SelectedPassage < len(a.m.reader.PassageBlocks) {
			meta := a.m.reader.PassageBlocks[a.m.reader.SelectedPassage]
			ann.Original.PageLabel = meta.PageLabel
			if meta.SectionID != "" {
				ann.SectionID = meta.SectionID
				if strings.TrimSpace(ann.SectionID) != "" {
					scope = workspace.AnnotationScopeSection
				}
			}
		}
		if blk, rawStart, rawEnd, metaIdx, ok := a.locateSelectedQuote(quote, a.m.reader.SelectedPassage); ok {
			if doc, err := a.loadCanonicalDocIR(bookID, a.m.reader.RevisionID); err == nil {
				if minted, err := anchor.MintAnchorAt(doc, blk.BlockID, rawStart, rawEnd); err == nil {
					scope = workspace.AnnotationScopeAnchor
					ann.Scope = scope
					ann.Anchor = minted
					ann.ParagraphIdx = metaIdx
					if strings.TrimSpace(minted.SectionID) != "" {
						ann.SectionID = minted.SectionID
					}
					revID := strings.TrimSpace(minted.RevisionID)
					if revID == "" {
						revID = a.m.reader.RevisionID
					}
					pageLabel := minted.PageLabel
					if strings.TrimSpace(pageLabel) == "" {
						pageLabel = blk.PageLabel
					}
					ann.Original = &workspace.AnnotationOriginal{
						RevisionID:  revID,
						Quote:       quote,
						SectionPath: append([]string(nil), minted.SectionPath...),
						PageLabel:   pageLabel,
					}
				}
			}
		}
		ann.Scope = scope
	}
	next := append(append([]views.Annotation(nil), a.m.workspace.Annotations...), ann)
	if err := a.persistBookAnnotations(bookID, next); err != nil {
		a.m.status = "保存批注失败：" + err.Error()
		a.m.toasts.Show("保存批注失败", err.Error(), v.ToastError)
		return
	}
	a.m.workspace.Annotations = next
	a.syncReaderAnnotations()
	a.m.inspector.NewNote = ""
	a.m.toasts.Show("已保存批注", "", v.ToastSuccess)
}

func (a *App) deleteAnnotation(id string) {
	var target *views.Annotation
	for i := range a.m.workspace.Annotations {
		if a.m.workspace.Annotations[i].ID == id {
			target = &a.m.workspace.Annotations[i]
			break
		}
	}
	if target == nil {
		return
	}
	bookID := target.BookID
	next := make([]views.Annotation, 0, len(a.m.workspace.Annotations))
	for _, an := range a.m.workspace.Annotations {
		if an.ID != id {
			next = append(next, an)
		}
	}
	if err := a.persistBookAnnotations(bookID, next); err != nil {
		a.m.status = "删除批注失败：" + err.Error()
		a.m.toasts.Show("删除批注失败", err.Error(), v.ToastError)
		return
	}
	a.m.workspace.Annotations = next
	a.syncReaderAnnotations()
	a.m.toasts.Show("已删除批注", "", v.ToastSuccess)
}

func (a *App) editAnnotation(id, note string) {
	note = strings.TrimSpace(note)
	if id == "" || note == "" {
		return
	}
	idx := -1
	for i := range a.m.workspace.Annotations {
		if a.m.workspace.Annotations[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	next := append([]views.Annotation(nil), a.m.workspace.Annotations...)
	next[idx].Note = note
	next[idx].UpdatedAt = views.NowStamp()
	if err := a.persistBookAnnotations(next[idx].BookID, next); err != nil {
		a.m.status = "编辑批注失败：" + err.Error()
		a.m.toasts.Show("编辑批注失败", err.Error(), v.ToastError)
		return
	}
	a.m.workspace.Annotations = next
	a.syncReaderAnnotations()
	a.m.toasts.Show("已更新批注", "", v.ToastSuccess)
}

func (a *App) jumpToAnnotation(ann views.Annotation) {
	blockID := ""
	if ann.Anchor != nil && ann.Anchor.BlockID != "" {
		blockID = ann.Anchor.BlockID
	}
	a.openReaderAt(ann.BookID, ann.SectionID, ann.Quote, blockID, true)
}

func (a *App) exportAnnotations(allBooks bool) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.toasts.Show("导出失败", "未打开书库", v.ToastError)
		return
	}
	anns := a.m.inspector.Annotations
	title := views.FormatBookTitle(orDefaultStr(a.m.reader.BookTitle, a.m.reader.BookID)) + " 批注"
	fileName := "annotations-" + orDefaultStr(a.m.reader.BookID, "book") + ".md"
	if allBooks {
		anns = a.m.workspace.Annotations
		title = "全书库阅读批注"
		fileName = "annotations-all.md"
	}
	if len(anns) == 0 {
		return
	}
	outPath := filepath.Join(a.svc.Lib.Root, "export", "annotations", fileName)
	if err := views.ExportAnnotationsFile(title, anns, a.m.inspector.BookTitles, outPath); err != nil {
		a.m.status = "导出批注失败：" + err.Error()
		a.m.toasts.Show("导出失败", err.Error(), v.ToastError)
		return
	}
	a.m.lastExportPath = outPath
	a.m.status = "已导出批注：" + outPath
	a.m.toasts.Show("已导出批注 Markdown", fileName, v.ToastSuccess)
}

func (a *App) syncReaderAnnotations() {
	bookID := a.m.reader.BookID
	sectionID := a.m.reader.SectionID
	var anns []views.Annotation
	for _, an := range a.m.workspace.Annotations {
		if an.BookID == bookID && (sectionID == "" || an.SectionID == sectionID) {
			anns = append(anns, an)
		}
	}
	a.m.inspector.Annotations = anns
	a.m.inspector.AllAnnotations = append([]views.Annotation(nil), a.m.workspace.Annotations...)
	titles := make(map[string]string, len(a.m.library.Books))
	for _, b := range a.m.library.Books {
		titles[b.ID] = b.Title
	}
	a.m.inspector.BookTitles = titles
	a.syncBookmarksView()
}

func (a *App) syncBookmarksView() {
	a.m.reader.Bookmarks = append([]views.Bookmark(nil), a.m.bookmarks.Items...)
	cur := false
	for _, bm := range a.m.bookmarks.Items {
		if bm.BookID == a.m.reader.BookID && bm.SectionID == a.m.reader.SectionID {
			cur = true
			break
		}
	}
	a.m.reader.CurrentBookmarked = cur
}

func (a *App) toggleBookmark() {
	if a.svc == nil || a.svc.Lib == nil || a.m.reader.BookID == "" || a.m.reader.SectionID == "" {
		return
	}
	old := a.m.bookmarks
	foundIdx := -1
	for i, bm := range old.Items {
		if bm.BookID == a.m.reader.BookID && bm.SectionID == a.m.reader.SectionID {
			foundIdx = i
			break
		}
	}
	if foundIdx >= 0 {
		a.m.bookmarks.Items = append(append([]views.Bookmark(nil), old.Items[:foundIdx]...), old.Items[foundIdx+1:]...)
		a.m.bookmarks.UpdatedAt = views.NowStamp()
		if err := views.SaveBookmarks(a.svc.Lib.Root, &a.m.bookmarks); err != nil {
			a.m.bookmarks = old
			a.m.toasts.Show("更新书签失败", err.Error(), v.ToastError)
			return
		}
		a.syncBookmarksView()
		a.m.toasts.Show("已取消书签", orDefaultStr(a.m.reader.SectionTitle, a.m.reader.SectionID), v.ToastInfo)
		return
	}
	bm := views.Bookmark{
		ID:           workspace.NewID("bm"),
		BookID:       a.m.reader.BookID,
		BookTitle:    a.m.reader.BookTitle,
		SectionID:    a.m.reader.SectionID,
		SectionTitle: a.m.reader.SectionTitle,
		PassageIdx:   a.m.reader.SelectedPassage,
		Label:        orDefaultStr(a.m.reader.SectionTitle, a.m.reader.SectionID),
		CreatedAt:    views.NowStamp(),
	}
	a.m.bookmarks.Items = append([]views.Bookmark{bm}, old.Items...)
	a.m.bookmarks.UpdatedAt = views.NowStamp()
	if err := views.SaveBookmarks(a.svc.Lib.Root, &a.m.bookmarks); err != nil {
		a.m.bookmarks = old
		a.m.toasts.Show("保存书签失败", err.Error(), v.ToastError)
		return
	}
	a.syncBookmarksView()
	a.m.toasts.Show("已收藏书签", bm.Label, v.ToastSuccess)
}

func (a *App) jumpToBookmark(bm views.Bookmark) {
	a.openReaderAt(bm.BookID, bm.SectionID, "", "", true)
	if bm.PassageIdx > 0 && bm.PassageIdx < len(a.m.reader.Passages) {
		a.jumpToReaderPassage(bm.PassageIdx)
	}
}

func (a *App) deleteBookmark(id string) {
	if a.svc == nil || a.svc.Lib == nil || id == "" {
		return
	}
	old := a.m.bookmarks
	next := make([]views.Bookmark, 0, len(old.Items))
	for _, bm := range old.Items {
		if bm.ID != id {
			next = append(next, bm)
		}
	}
	if len(next) == len(old.Items) {
		return
	}
	a.m.bookmarks.Items = next
	a.m.bookmarks.UpdatedAt = views.NowStamp()
	if err := views.SaveBookmarks(a.svc.Lib.Root, &a.m.bookmarks); err != nil {
		a.m.bookmarks = old
		a.m.toasts.Show("删除书签失败", err.Error(), v.ToastError)
		return
	}
	a.syncBookmarksView()
	a.m.toasts.Show("已删除书签", "", v.ToastInfo)
}

func (a *App) selectPassage(index int, selectedText string) {
	r := &a.m.reader
	if index < 0 || index >= len(r.Passages) {
		return
	}
	r.SelectedPassage = index
	quote := strings.TrimSpace(selectedText)
	if quote == "" {
		quote = strings.TrimSpace(r.Passages[index])
	}
	r.SelectionQuote = quote
	a.m.inspector.SelectedQuote = quote
	a.m.inspector.SelectedPassageNum = index + 1
	a.updateReaderPageTarget()
	a.persistReaderPosition(r.BookID, r.SectionID, index)
	if quote != "" {
		a.m.status = fmt.Sprintf("已选定第 %d 段，可直接保存原典锚定批注", index+1)
	}
}

func (a *App) selectPassageForQuote(index int) {
	a.selectPassage(index, "")
	a.m.inspector.Open = true
	a.m.inspector.Tab = "annotations"
	a.syncReaderAnnotations()
}

func (a *App) updateReaderPageTarget() {
	r := &a.m.reader
	r.PDFCanPreview = false
	r.PDFPageIndex = 0
	r.PDFPageLabel = ""
	if !r.BookIsPDF {
		return
	}
	idx := r.SelectedPassage
	if idx < 0 || idx >= len(r.PassageBlocks) {
		return
	}
	meta := r.PassageBlocks[idx]
	page := firstPageIndex(meta.Locations)
	if page <= 0 {
		return
	}
	r.PDFCanPreview = true
	r.PDFPageIndex = page
	r.PDFPageLabel = meta.PageLabel
}

func (a *App) renderReaderPageAsync(pageIndex int) {
	svc := a.svc
	bookID := a.m.reader.BookID
	if svc == nil || strings.TrimSpace(bookID) == "" {
		return
	}
	if pageIndex <= 0 {
		if a.m.reader.PDFPageIndex > 0 {
			pageIndex = a.m.reader.PDFPageIndex
		} else {
			pageIndex = 1
		}
	}
	prevZoom := a.m.reader.PagePreview.Zoom
	a.m.reader.PagePreview = views.PagePreviewState{BookID: bookID, PageIndex: pageIndex, Zoom: prevZoom, Loading: true}
	ctx, _, gen, done := a.beginBackground()
	go func() {
		defer done()
		data, w, h, err := svc.RenderBookPage(ctx, bookID, pageIndex, 200)
		canceled := ctx.Err() != nil
		var bmp gfx.Bitmap
		var decErr error
		if err == nil {
			bmp, decErr = views.DecodePNGToBitmap(data)
		}
		a.post(func() {
			if a.libGenNow() != gen {
				return
			}
			pv := views.PagePreviewState{BookID: bookID, PageIndex: pageIndex, Zoom: prevZoom}
			switch {
			case err != nil:
				if canceled {
					pv.Error = "原页渲染已取消"
				} else {
					pv.Error = err.Error()
				}
			case decErr != nil:
				pv.Error = "解码原页 PNG 失败：" + decErr.Error()
			case !views.BitmapValid(bmp):
				pv.Error = "原页图像为空或尺寸无效"
			default:
				pv.PNG = append([]byte(nil), data...)
				pv.Bitmap = bmp
				pv.Width = w
				pv.Height = h
				if pv.Width <= 0 {
					pv.Width = bmp.Width
				}
				if pv.Height <= 0 {
					pv.Height = bmp.Height
				}
				pv.Ready = true
			}
			if a.m.reader.BookID != bookID {
				if snap, ok := a.m.readerTabs["reader:"+bookID]; ok {
					snap.PagePreview = pv
					a.m.readerTabs["reader:"+bookID] = snap
				}
				return
			}
			a.m.reader.PagePreview = pv
			if pv.Error != "" {
				a.m.status = "原页渲染失败：" + pv.Error
			} else {
				a.m.status = fmt.Sprintf("已加载原页对照：第 %d 页", pageIndex)
			}
		})
	}()
}

func (a *App) loadCanonicalDocIR(bookID, revID string) (*model.CanonicalDocument, error) {
	if a.svc == nil || a.svc.Lib == nil || a.svc.Meta == nil {
		return nil, fmt.Errorf("library unavailable")
	}
	revID = strings.TrimSpace(revID)
	if revID == "" {
		bk, err := a.svc.Meta.GetBook(context.Background(), bookID)
		if err != nil {
			return nil, err
		}
		if bk != nil {
			revID = bk.ActiveRevID
		}
	}
	if strings.TrimSpace(revID) == "" {
		return nil, fmt.Errorf("missing active revision")
	}
	raw, err := os.ReadFile(a.svc.Lib.DocIRPath(bookID, revID))
	if err != nil {
		return nil, err
	}
	var doc model.CanonicalDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

func (a *App) locateSelectedQuote(quote string, preferred int) (model.Block, int, int, int, bool) {
	metas := a.m.reader.PassageBlocks
	if len(metas) == 0 {
		return model.Block{}, 0, 0, 0, false
	}
	order := make([]int, 0, len(metas))
	if preferred >= 0 && preferred < len(metas) {
		order = append(order, preferred)
	}
	for i := range metas {
		if i != preferred {
			order = append(order, i)
		}
	}
	for _, idx := range order {
		meta := metas[idx]
		blocks := meta.Blocks
		if len(blocks) == 0 && strings.TrimSpace(meta.BlockID) != "" {
			blocks = []model.Block{{
				BlockID:   meta.BlockID,
				RawText:   meta.RawText,
				SectionID: meta.SectionID,
				PageLabel: meta.PageLabel,
				Locations: meta.Locations,
			}}
		}
		if blk, start, end, ok := findQuoteRangeInBlocks(blocks, quote); ok {
			return blk, start, end, idx, true
		}
	}
	return model.Block{}, 0, 0, 0, false
}

func findQuoteRangeInBlocks(blocks []model.Block, quote string) (model.Block, int, int, bool) {
	quote = strings.TrimSpace(quote)
	if quote == "" {
		return model.Block{}, 0, 0, false
	}
	for _, blk := range blocks {
		if idx := strings.Index(blk.RawText, quote); idx >= 0 {
			return blk, idx, idx + len(quote), true
		}
	}
	qClean, _ := collapseWhitespaceWithMap(quote)
	if qClean == "" {
		return model.Block{}, 0, 0, false
	}
	for _, blk := range blocks {
		rawClean, rawPos := collapseWhitespaceWithMap(blk.RawText)
		idx := strings.Index(rawClean, qClean)
		if idx < 0 || len(rawPos) == 0 || idx+len(qClean) > len(rawPos) {
			continue
		}
		start := rawPos[idx]
		end := rawPos[idx+len(qClean)-1] + 1
		if start >= 0 && end <= len(blk.RawText) && start < end {
			return blk, start, end, true
		}
	}
	return model.Block{}, 0, 0, false
}

func collapseWhitespaceWithMap(raw string) (string, []int) {
	out := make([]byte, 0, len(raw))
	pos := make([]int, 0, len(raw))
	inSpace := false
	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRuneInString(raw[i:])
		if unicode.IsSpace(r) {
			if !inSpace && len(out) > 0 {
				out = append(out, ' ')
				pos = append(pos, i)
				inSpace = true
			}
			i += size
			continue
		}
		inSpace = false
		for k := 0; k < size; k++ {
			out = append(out, raw[i+k])
			pos = append(pos, i+k)
		}
		i += size
	}
	if len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
		pos = pos[:len(pos)-1]
	}
	return string(out), pos
}

func (a *App) verifyOutputDoc(doc views.OutputDoc) {
	if a.svc == nil || a.svc.Meta == nil {
		a.m.outputs.Verify = &views.OutputVerifyState{OutputID: doc.ID, Checked: true, Error: "引文元数据不可用"}
		return
	}
	report, err := pipeline.VerifyOutputCitations(context.Background(), a.svc.Meta, doc)
	st := &views.OutputVerifyState{OutputID: doc.ID, Checked: true}
	if err != nil {
		st.Error = err.Error()
		a.m.outputs.Verify = st
		return
	}
	st.Valid = report.Valid
	var anchorIDs []string
	for _, it := range report.Items {
		st.Items = append(st.Items, views.CitationCheckItem{
			AnchorID:  it.AnchorID,
			Status:    it.Status,
			BookID:    it.BookID,
			PageLabel: it.PageLabel,
			Exact:     it.Exact,
		})
		anchorIDs = append(anchorIDs, it.AnchorID)
	}
	anchorIDs = append(anchorIDs, doc.Cites...)
	for _, sl := range doc.Slides {
		anchorIDs = append(anchorIDs, sl.Cites...)
	}
	a.m.outputs.AnchorLabels = a.resolveAnchorLabels(context.Background(), anchorIDs)
	a.m.outputs.Verify = st
}

func (a *App) verifyOutputByID(id string) {
	id = strings.TrimSpace(id)
	if id == "" || a.svc == nil || a.svc.Meta == nil {
		return
	}
	for _, doc := range a.m.outputs.Items {
		if doc.ID == id {
			a.verifyOutputDoc(doc)
			return
		}
	}
}

func (a *App) pickPluginPackage() {
	if a.svc == nil {
		a.m.settings.PluginInstallErr = "未打开书库"
		a.m.toasts.Show("无法安装插件包", "未打开书库", v.ToastError)
		return
	}
	ctx, _, gen, done := a.beginBackground()
	go func() {
		defer done()
		if ctx.Err() != nil {
			return
		}
		paths, err := app.OpenFiles(app.OpenFileOptions{
			Title: "选择 Ardea 插件包 (*.ardea-plugin, *.zip)",
			Filters: []app.FileFilter{
				{Name: "Ardea Plugin Packages", Pattern: "*.ardea-plugin;*.zip"},
			},
		})
		if err != nil || len(paths) == 0 || ctx.Err() != nil {
			return
		}
		pkgPath := paths[0]
		pv, err := a.svc.InspectPluginPackage(ctx, pkgPath)
		if ctx.Err() != nil {
			return
		}
		a.post(func() {
			if a.libGenNow() != gen || a.isClosed() {
				return
			}
			if err != nil {
				a.pendingPluginPath = ""
				a.m.settings.PluginInstall = nil
				a.m.settings.PluginInstallBusy = false
				a.m.settings.PluginInstallErr = "插件包无法安装：" + err.Error()
				a.m.toasts.Show("插件包预检失败", err.Error(), v.ToastError)
				return
			}
			a.pendingPluginPath = pkgPath
			a.m.settings.PluginInstall = pluginInstallPreviewFrom(pv)
			a.m.settings.PluginInstallBusy = false
			a.m.settings.PluginInstallErr = ""
			a.m.settings.PluginStatusMsg = ""
		})
	}()
}

func pluginInstallPreviewFrom(pv *plugins.InstallPreview) *views.PluginInstallPreview {
	if pv == nil {
		return nil
	}
	out := &views.PluginInstallPreview{
		ID:          pv.Manifest.ID,
		Name:        pv.Manifest.Name,
		Version:     pv.Manifest.Version,
		Description: pv.Manifest.Description,
		Author:      pv.Manifest.Author,
		Extensions:  append([]string(nil), pv.Manifest.Extensions...),
		Processing:  pv.Manifest.Processing,
		TotalBytes:  pv.TotalBytes,
		FileCount:   pv.FileCount,
		Digest:      pv.Digest,
		Conflict:    pv.Conflict,
		Upgrade:     pv.Upgrade,
	}
	if pv.Existing != nil {
		out.ExistingSource = pv.Existing.Source
		out.OldVersion = pv.Existing.Version
		out.OldDigest = library.EffectiveDigest(*pv.Existing)
	}
	return out
}

func (a *App) confirmPluginInstall() {
	pv := a.m.settings.PluginInstall
	if a.svc == nil || strings.TrimSpace(a.pendingPluginPath) == "" || pv == nil {
		a.m.settings.PluginInstallErr = "没有待确认的插件包，请重新选择文件"
		return
	}
	if a.m.settings.PluginInstallBusy {
		return
	}
	pkgPath := a.pendingPluginPath
	opts := plugins.InstallOptions{
		AllowReplace:   pv.Conflict || pv.Upgrade || pv.ExistingSource != "",
		ExpectedID:     pv.ID,
		ExpectedDigest: pv.Digest,
	}
	a.m.settings.PluginInstallBusy = true
	a.m.settings.PluginInstallErr = ""
	ctx, _, gen, done := a.beginBackground()
	go func() {
		defer done()
		res, err := a.svc.InstallPluginPackage(ctx, pkgPath, opts)
		if ctx.Err() != nil {
			return
		}
		a.post(func() {
			if a.libGenNow() != gen || a.isClosed() {
				return
			}
			a.m.settings.PluginInstallBusy = false
			if err != nil {
				a.m.settings.PluginInstallErr = "安装失败：" + err.Error()
				a.m.toasts.Show("安装插件包失败", err.Error(), v.ToastError)
				return
			}
			id := ""
			if res != nil {
				id = res.Manifest.ID
			}
			if id != "" {
				delete(a.pluginTests, id)
			}
			a.pendingPluginPath = ""
			a.m.settings.PluginInstall = nil
			a.m.settings.PluginInstallErr = ""
			a.refreshPluginsState()
			name := id
			for _, pl := range a.m.settings.Plugins {
				if pl.ID == id {
					name = pl.Name
					break
				}
			}
			a.m.settings.PluginStatusMsg = "已安装插件：" + orDefaultStr(name, id)
			a.m.toasts.Show("插件已安装", orDefaultStr(name, id), v.ToastSuccess)
		})
	}()
}

func (a *App) cancelPluginInstall() {
	if a.m.settings.PluginInstallBusy {
		return
	}
	a.pendingPluginPath = ""
	a.m.settings.PluginInstall = nil
	a.m.settings.PluginInstallErr = ""
}

func (a *App) testPlugin(id string) {
	id = strings.TrimSpace(id)
	if a.svc == nil || id == "" || a.pluginTesting[id] {
		return
	}
	if a.pluginTests == nil {
		a.pluginTests = map[string]pluginTestResult{}
	}
	if a.pluginTesting == nil {
		a.pluginTesting = map[string]bool{}
	}
	if a.pluginTestCancels == nil {
		a.pluginTestCancels = map[string]context.CancelFunc{}
	}
	if a.pluginTestSeqs == nil {
		a.pluginTestSeqs = map[string]uint64{}
	}
	digest, configRev := "", 0
	for _, pl := range a.m.settings.Plugins {
		if pl.ID == id {
			digest = pl.Digest
			configRev = pl.ConfigRev
			break
		}
	}
	delete(a.pluginTests, id)
	a.pluginTestSeq++
	seq := a.pluginTestSeq
	ctx, cancel, gen, done := a.beginBackground()
	a.pluginTesting[id] = true
	a.pluginTestCancels[id] = cancel
	a.pluginTestSeqs[id] = seq
	a.refreshPluginsState()
	a.m.settings.PluginStatusMsg = "正在后台测试插件…"
	go func() {
		defer done()
		reports, err := a.svc.DoctorPlugins(ctx, id, true)
		if ctx.Err() != nil {
			return
		}
		result := doctorPluginResult(reports, err, digest)
		result.ConfigRev = configRev
		a.post(func() {
			if a.libGenNow() != gen || a.isClosed() || a.pluginTestSeqs[id] != seq {
				return
			}
			delete(a.pluginTesting, id)
			delete(a.pluginTestCancels, id)
			a.pluginTests[id] = result
			a.refreshPluginsState()
			name := id
			for _, pl := range a.m.settings.Plugins {
				if pl.ID == id {
					name = pl.Name
					break
				}
			}
			switch result.Status {
			case "pass":
				a.m.settings.PluginStatusMsg = "测试通过：" + orDefaultStr(name, id)
				a.m.toasts.Show("插件测试通过", orDefaultStr(name, id), v.ToastSuccess)
			case "warn":
				a.m.settings.PluginStatusMsg = "测试存在警告：" + orDefaultStr(name, id)
				a.m.toasts.Show("插件测试存在警告", orDefaultStr(name, id), v.ToastWarning)
			default:
				a.m.settings.PluginStatusMsg = "测试失败：" + orDefaultStr(name, id)
				a.m.toasts.Show("插件测试失败", orDefaultStr(name, id), v.ToastError)
			}
		})
	}()
}

func doctorPluginResult(reports []service.PluginDoctorReport, err error, fallbackDigest string) pluginTestResult {
	res := pluginTestResult{Digest: fallbackDigest, Status: "pass"}
	if err != nil {
		res.Status = "fail"
		res.Errors = []string{err.Error()}
		return res
	}
	if len(reports) == 0 {
		res.Status = "fail"
		res.Errors = []string{"未找到该插件"}
		return res
	}
	rep := reports[0]
	if rep.InstanceDigest != "" {
		res.Digest = rep.InstanceDigest
	}
	res.Errors = append(res.Errors, rep.Errors...)
	warn := false
	if !rep.OK {
		res.Status = "fail"
	}
	if !rep.Ran || rep.ApplicableRan == 0 {
		warn = true
	}
	for _, c := range rep.Checks {
		switch c.Status {
		case "fail":
			res.Status = "fail"
			detail := strings.TrimSpace(c.Detail)
			if detail != "" {
				res.Errors = append(res.Errors, c.Name+": "+detail)
			}
		case "warning", "untested", "skipped":
			warn = true
		}
	}
	if res.Status == "fail" && len(res.Errors) == 0 {
		res.Errors = []string{"插件真实样本测试未通过"}
	}
	if res.Status != "fail" && warn {
		res.Status = "warn"
	}
	if res.Status == "warn" && len(res.Errors) == 0 {
		res.Errors = nil
	}
	return res
}

func (a *App) cancelPluginTest(id string) {
	id = strings.TrimSpace(id)
	if !a.pluginTesting[id] {
		return
	}
	if cancel := a.pluginTestCancels[id]; cancel != nil {
		cancel()
	}
	delete(a.pluginTesting, id)
	delete(a.pluginTestCancels, id)
	if a.pluginTestSeqs == nil {
		a.pluginTestSeqs = map[string]uint64{}
	}
	a.pluginTestSeq++
	a.pluginTestSeqs[id] = a.pluginTestSeq
	a.refreshPluginsState()
	a.m.settings.PluginStatusMsg = "已取消测试"
}

func (a *App) setPluginEnabled(id string, enabled bool) {
	if a.svc == nil || strings.TrimSpace(id) == "" {
		return
	}
	if err := a.svc.SetPluginEnabled(context.Background(), id, enabled); err != nil {
		a.m.settings.PluginStatusMsg = "更新插件状态失败：" + err.Error()
		a.m.toasts.Show("更新插件状态失败", err.Error(), v.ToastError)
		return
	}
	a.refreshPluginsState()
	name := id
	for _, pl := range a.m.settings.Plugins {
		if pl.ID == id {
			name = pl.Name
			break
		}
	}
	label := "已启用"
	if !enabled {
		label = "已停用"
	}
	a.m.settings.PluginStatusMsg = label + "插件：" + orDefaultStr(name, id)
	a.m.toasts.Show(label+"插件", orDefaultStr(name, id), v.ToastSuccess)
}

func (a *App) uninstallPlugin(id string, purgeData bool) {
	if a.svc == nil || strings.TrimSpace(id) == "" {
		return
	}
	name := id
	source := ""
	for _, pl := range a.m.settings.Plugins {
		if pl.ID == id {
			name = pl.Name
			source = pl.Source
			break
		}
	}
	var err error
	if source == "managed" {
		err = a.svc.UninstallPlugin(context.Background(), id, purgeData)
	} else {
		err = a.svc.RemovePlugin(context.Background(), id)
	}
	if err != nil {
		a.m.settings.PluginStatusMsg = "卸载失败：" + err.Error()
		a.m.toasts.Show("卸载插件失败", err.Error(), v.ToastError)
		return
	}
	if a.pluginTestCancels != nil {
		if cancel := a.pluginTestCancels[id]; cancel != nil {
			cancel()
		}
	}
	delete(a.pluginTesting, id)
	delete(a.pluginTestCancels, id)
	delete(a.pluginTests, id)
	if a.pluginTestSeq == 0 {
		a.pluginTestSeq = 1
	}
	a.pluginTestSeq++
	if a.pluginTestSeqs != nil {
		a.pluginTestSeqs[id] = a.pluginTestSeq
	}
	a.refreshPluginsState()
	a.m.settings.PluginStatusMsg = "已卸载插件：" + orDefaultStr(name, id)
	a.m.toasts.Show("插件已卸载", orDefaultStr(name, id), v.ToastSuccess)
}

func (a *App) openPluginConfig(id string) {
	id = strings.TrimSpace(id)
	if a.svc == nil || id == "" {
		return
	}
	view, err := a.svc.GetPluginSettings(context.Background(), id)
	if err != nil {
		a.m.settings.PluginStatusMsg = "读取插件配置失败：" + err.Error()
		a.m.toasts.Show("读取插件配置失败", err.Error(), v.ToastError)
		return
	}
	name, version, base := id, "", ""
	for _, pl := range a.m.settings.Plugins {
		if pl.ID == id {
			if strings.TrimSpace(pl.Name) != "" {
				name = pl.Name
			}
			version = pl.Version
			base = pl.Processing
			break
		}
	}
	if strings.TrimSpace(base) == "" {
		base = view.EffectiveProcessing
	}
	if strings.TrimSpace(base) == "" {
		base = "local"
	}
	a.m.settings.PluginGrantPrompt = nil
	a.pendingGrantCfg = nil
	a.m.settings.PluginConfig = pluginConfigPageFromView(view, id, name, version, base)
	a.m.settings.PluginStatusMsg = ""
}

func (a *App) closePluginConfig() {
	a.m.settings.PluginConfig = nil
}

func pluginConfigPageFromView(view *plugins.SettingsView, id, name, version, baseProcessing string) *views.PluginConfigPageState {
	page := &views.PluginConfigPageState{
		PluginID:            id,
		PluginName:          name,
		PluginVersion:       version,
		ExpectedConfigRev:   view.ConfigRev,
		EffectiveProcessing: view.EffectiveProcessing,
		BaseProcessing:      baseProcessing,
		ConfigStatus:        view.ConfigStatus,
		ConfigTrustDigest:   view.ConfigTrustDigest,
		Values:              map[string]any{},
		SecretInputs:        map[string]string{},
		ClearedSecrets:      map[string]bool{},
	}
	if strings.TrimSpace(page.PluginName) == "" {
		page.PluginName = id
	}
	for _, spec := range view.Settings {
		f := views.PluginConfigFieldState{
			Key:          spec.Key,
			Type:         spec.Type,
			Label:        spec.Label,
			Description:  spec.Description,
			Placeholder:  spec.Placeholder,
			Group:        spec.Group,
			Required:     spec.Required,
			Readonly:     spec.Readonly,
			PathKind:     spec.PathKind,
			Default:      spec.Default,
			Error:        view.Errors[spec.Key],
			SecretStatus: view.SecretStatus[spec.Key],
		}
		if spec.Min != nil {
			min := *spec.Min
			f.Min = &min
		}
		if spec.Max != nil {
			max := *spec.Max
			f.Max = &max
		}
		for _, o := range spec.Options {
			f.Options = append(f.Options, views.PluginConfigOption{
				Value: o.Value, Label: o.Label, Description: o.Description, Processing: o.Processing,
			})
		}
		if spec.ShowWhen != nil {
			f.ShowWhen = &views.PluginConfigCondition{Key: spec.ShowWhen.Key, Values: append([]string(nil), spec.ShowWhen.Values...)}
		}
		val, has := view.Values[spec.Key]
		if !has && spec.Default != nil {
			val, has = spec.Default, true
		}
		switch spec.Type {
		case "secret":
			if f.SecretStatus == "" {
				f.SecretStatus = "unset"
			}
		case "select":
			if has {
				f.Choice = pluginConfigValueString(val)
			}
		case "bool":
			if b, ok := val.(bool); ok {
				f.Bool = b
			}
		default:
			if has {
				f.Text = pluginConfigValueString(val)
			}
		}
		page.Fields = append(page.Fields, f)
	}
	if msg := strings.TrimSpace(view.Errors[""]); msg != "" {
		page.SaveError = "配置异常：" + msg
	}
	page.RefreshDerived()
	return page
}

func pluginConfigValueString(val any) string {
	switch x := val.(type) {
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	default:
		if val == nil {
			return ""
		}
		return fmt.Sprint(val)
	}
}

func (a *App) savePluginConfig(testAfter bool) {
	pc := a.m.settings.PluginConfig
	if a.svc == nil || pc == nil || pc.Busy {
		return
	}
	pc.RefreshDerived()
	id := pc.PluginID
	hadGrants := a.pluginHasAutoGrants(id)
	oldTrust := pc.ConfigTrustDigest
	oldProc := pc.EffectiveProcessing
	var unset []string
	for i := range pc.Fields {
		f := &pc.Fields[i]
		if f.Type == "secret" && pc.ClearedSecrets[f.Key] {
			unset = append(unset, f.Key)
		}
	}
	view, err := a.svc.SavePluginSettings(context.Background(), id, plugins.SaveSettingsInput{
		ExpectedConfigRev: pc.ExpectedConfigRev,
		Values:            pc.Values,
		Secrets:           pc.SecretInputs,
		UnsetKeys:         unset,
	})
	if err != nil {
		pc.SaveError = "保存失败：" + err.Error()
		pc.SaveStatus = ""
		return
	}
	trustChanged := oldTrust != view.ConfigTrustDigest || oldProc != view.EffectiveProcessing
	a.refreshPluginsState()
	name, version, base := pc.PluginName, pc.PluginVersion, pc.BaseProcessing
	for _, pl := range a.m.settings.Plugins {
		if pl.ID == id {
			if strings.TrimSpace(pl.Name) != "" {
				name = pl.Name
			}
			version = pl.Version
			if strings.TrimSpace(pl.Processing) != "" {
				base = pl.Processing
			}
			break
		}
	}
	newPC := pluginConfigPageFromView(view, id, name, version, base)
	switch {
	case hadGrants && trustChanged:
		newPC.SaveStatus = "已保存；由于处理模式或目标地址变更，相关书库的自动使用授权已自动撤销，需重新确认"
	case view.ConfigStatus == "invalid":
		newPC.SaveStatus = "配置已保存，但存在需要修正的错误"
	case view.ConfigStatus == "incomplete":
		newPC.SaveStatus = "配置已保存，但仍有必填项未完成"
	default:
		newPC.SaveStatus = "配置已保存"
	}
	a.m.settings.PluginConfig = newPC
	a.m.settings.PluginStatusMsg = "插件配置已保存：" + name
	if testAfter && view.ConfigStatus == "ready" {
		a.testPlugin(id)
	}
}

func (a *App) pluginHasAutoGrants(id string) bool {
	if a.svc == nil || strings.TrimSpace(id) == "" {
		return false
	}
	path := ""
	if mgr := a.svc.PluginManager(); mgr != nil {
		path = mgr.ConfigPath
	}
	if strings.TrimSpace(path) == "" {
		path, _ = library.DefaultPluginsConfigPath()
	}
	if strings.TrimSpace(path) == "" {
		return false
	}
	cfg, err := library.LoadMachinePlugins(path)
	if err != nil {
		return false
	}
	for _, g := range cfg.AutoGrants {
		if g.PluginID == id {
			return true
		}
	}
	return false
}

func (a *App) pickPluginConfigPath(key string) {
	pc := a.m.settings.PluginConfig
	if pc == nil {
		return
	}
	var field *views.PluginConfigFieldState
	for i := range pc.Fields {
		if pc.Fields[i].Key == key {
			field = &pc.Fields[i]
			break
		}
	}
	if field == nil {
		return
	}
	pluginID, kind, label := pc.PluginID, field.PathKind, field.Label
	ctx, _, gen, done := a.beginBackground()
	go func() {
		defer done()
		if ctx.Err() != nil {
			return
		}
		chosen := ""
		if kind == "dir" {
			dir, err := app.OpenDirectory(app.OpenDirectoryOptions{Title: "选择" + label})
			if err != nil || strings.TrimSpace(dir) == "" || ctx.Err() != nil {
				return
			}
			chosen = dir
		} else {
			paths, err := app.OpenFiles(app.OpenFileOptions{Title: "选择" + label, AllowMultiple: false})
			if err != nil || len(paths) == 0 || ctx.Err() != nil {
				return
			}
			chosen = paths[0]
		}
		a.post(func() {
			if a.libGenNow() != gen || a.isClosed() {
				return
			}
			cur := a.m.settings.PluginConfig
			if cur == nil || cur.PluginID != pluginID {
				return
			}
			for i := range cur.Fields {
				if cur.Fields[i].Key == key {
					cur.Fields[i].Text = chosen
					cur.SaveError = ""
					cur.RefreshDerived()
					break
				}
			}
		})
	}()
}

func (a *App) saveSceneParserPolicy(cfg model.ParsersConfig) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.settings.PluginStatusMsg = "保存失败：未打开书库"
		a.m.toasts.Show("保存失败", "未打开书库", v.ToastError)
		return
	}
	cfg.OCRFallback = strings.ToLower(strings.TrimSpace(cfg.OCRFallback))
	if cfg.OCRFallback == "" {
		cfg.OCRFallback = "prompt"
	}
	cfg.OCRParser = strings.TrimSpace(cfg.OCRParser)
	prompt, err := a.nextMissingSceneGrant(cfg)
	if err != nil {
		a.m.settings.PluginStatusMsg = "读取授权状态失败：" + err.Error()
		a.m.toasts.Show("保存失败", err.Error(), v.ToastError)
		return
	}
	if prompt != nil {
		a.pendingGrantCfg = &cfg
		a.m.settings.PluginGrantPrompt = prompt
		a.m.settings.PluginStatusMsg = "请确认当前书库的插件授权后保存"
		return
	}
	a.pendingGrantCfg = nil
	a.m.settings.PluginGrantPrompt = nil
	a.persistSceneParserPolicy(cfg)
}

type sceneGrantNeed struct {
	prompt *views.PluginGrantPrompt
}

type sceneGrantSpec struct {
	pluginID     string
	purpose      string
	scope        string
	trigger      string
	localAction  string
	remoteAction string
}

func (a *App) currentLibraryName() string {
	if a.svc == nil || a.svc.Lib == nil {
		return ""
	}
	if name := strings.TrimSpace(a.svc.Lib.Config.Library.Name); name != "" {
		return name
	}
	return filepath.Base(a.svc.Lib.Root)
}

func pluginEndpointInsecure(endpoint string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(endpoint)), "http://")
}

func (a *App) nextMissingSceneGrant(cfg model.ParsersConfig) (*views.PluginGrantPrompt, error) {
	mgr := a.svc.PluginManager()
	path := ""
	if mgr != nil {
		path = mgr.ConfigPath
	}
	if strings.TrimSpace(path) == "" {
		var err error
		path, err = library.DefaultPluginsConfigPath()
		if err != nil {
			return nil, err
		}
	}
	mcfg, err := library.LoadMachinePlugins(path)
	if err != nil {
		return nil, err
	}
	check := func(spec sceneGrantSpec) *views.PluginGrantPrompt {
		pluginID := strings.TrimSpace(spec.pluginID)
		if pluginID == "" {
			return nil
		}
		entry, ok := mcfg.Parsers[pluginID]
		if !ok || !entry.IsEnabled() {
			return nil
		}
		if library.HasValidAutoGrantScoped(mcfg, a.svc.Lib.Root, pluginID, spec.purpose, spec.scope) {
			return nil
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			for _, pl := range a.m.settings.Plugins {
				if pl.ID == pluginID && strings.TrimSpace(pl.Name) != "" {
					name = pl.Name
					break
				}
			}
		}
		if name == "" {
			name = pluginID
		}
		proc := strings.ToLower(strings.TrimSpace(entry.EffectiveProcessing))
		if proc == "" {
			proc = strings.ToLower(strings.TrimSpace(entry.Processing))
		}
		if proc == "" {
			proc = "local"
		}
		action := spec.localAction
		if proc == "remote_service" {
			action = spec.remoteAction
		}
		endpoints := append([]string(nil), entry.ActiveEndpoints...)
		insecure := false
		for _, ep := range endpoints {
			if pluginEndpointInsecure(ep) {
				insecure = true
				break
			}
		}
		return &views.PluginGrantPrompt{
			PluginID:            pluginID,
			PluginName:          name,
			Purposes:            []string{spec.purpose},
			Message:             fmt.Sprintf("允许 %s %s？其他书库仍需单独确认。", name, action),
			LibraryName:         a.currentLibraryName(),
			Purpose:             spec.purpose,
			Scope:               spec.scope,
			Trigger:             spec.trigger,
			Processing:          proc,
			ActiveEndpoints:     endpoints,
			HasInsecureHTTP:     insecure,
			ExpectedDigest:      library.EffectiveDigest(entry),
			ExpectedConfigRev:   entry.ConfigRev,
			ExpectedTrustDigest: entry.ConfigTrustDigest,
		}
	}
	if strings.EqualFold(cfg.OCRFallback, "auto") {
		spec := sceneGrantSpec{
			pluginID:     cfg.OCRParser,
			purpose:      "ocr_fallback",
			scope:        ".pdf",
			trigger:      "自动识别扫描版 PDF",
			localAction:  "在本机自动识别当前书库中的扫描文档",
			remoteAction: "将当前书库中的扫描文档发送至远端服务自动识别",
		}
		if p := check(spec); p != nil {
			return p, nil
		}
	}
	seenDocx := map[string]bool{}
	for _, key := range []string{".docx", "docx"} {
		id := strings.TrimSpace(cfg.ByExt[key])
		if id == "" || seenDocx[id] {
			continue
		}
		seenDocx[id] = true
		spec := sceneGrantSpec{
			pluginID:     id,
			purpose:      "by_extension",
			scope:        ".docx",
			trigger:      "解析 .docx 文档",
			localAction:  "在本机解析当前书库中的 Word 文档 (.docx)",
			remoteAction: "将当前书库中的 Word 文档 (.docx) 发送至远端服务解析",
		}
		if p := check(spec); p != nil {
			return p, nil
		}
	}
	if p := check(sceneGrantSpec{
		pluginID:     cfg.ByProfile["academic"],
		purpose:      "by_profile",
		scope:        "academic",
		trigger:      "自动识别学术 PDF",
		localAction:  "在本机解析当前书库中的学术 PDF",
		remoteAction: "将当前书库中的学术 PDF 发送至远端服务解析",
	}); p != nil {
		return p, nil
	}
	return nil, nil
}

func (a *App) confirmPluginGrant() {
	prompt := a.m.settings.PluginGrantPrompt
	if a.svc == nil || prompt == nil || a.pendingGrantCfg == nil {
		return
	}
	ctx := context.Background()
	purposes := append([]string(nil), prompt.Purposes...)
	if len(purposes) == 0 && prompt.Purpose != "" {
		purposes = []string{prompt.Purpose}
	}
	scope := prompt.Scope
	exp := service.PluginGrantExpectation{
		ExpectedDigest:      prompt.ExpectedDigest,
		ExpectedConfigRev:   prompt.ExpectedConfigRev,
		ExpectedTrustDigest: prompt.ExpectedTrustDigest,
	}
	for _, purpose := range purposes {
		if err := a.svc.GrantLibraryPluginAutoScoped(ctx, prompt.PluginID, purpose, scope, exp); err != nil {
			a.m.settings.PluginStatusMsg = "授权失败：" + err.Error()
			a.m.toasts.Show("授权失败", err.Error(), v.ToastError)
			return
		}
	}
	if err := a.svc.SetPluginAllowAuto(ctx, prompt.PluginID, true); err != nil {
		for _, purpose := range purposes {
			_ = a.svc.RevokeLibraryPluginAuto(ctx, prompt.PluginID, purpose)
		}
		a.m.settings.PluginStatusMsg = "授权失败：" + err.Error()
		a.m.toasts.Show("授权失败", err.Error(), v.ToastError)
		return
	}
	a.m.settings.PluginGrantPrompt = nil
	cfg := *a.pendingGrantCfg
	a.refreshPluginsState()
	next, err := a.nextMissingSceneGrant(cfg)
	if err != nil {
		a.m.settings.PluginStatusMsg = "读取授权状态失败：" + err.Error()
		a.m.toasts.Show("授权失败", err.Error(), v.ToastError)
		return
	}
	if next != nil {
		a.pendingGrantCfg = &cfg
		a.m.settings.PluginGrantPrompt = next
		a.m.settings.PluginStatusMsg = "已授权 " + prompt.PluginName + "，还需确认下一项解析授权"
		return
	}
	a.persistSceneParserPolicy(cfg)
}

func (a *App) cancelPluginGrant() {
	a.pendingGrantCfg = nil
	a.m.settings.PluginGrantPrompt = nil
	if a.svc != nil && a.svc.Lib != nil {
		a.m.applyLibraryConfig(a.svc.Lib)
		a.refreshPluginsState()
	}
	a.m.settings.PluginStatusMsg = "已取消授权，未保存更改"
}

func (a *App) persistSceneParserPolicy(cfg model.ParsersConfig) {
	if err := a.writeParsersConfig(cfg); err != nil {
		a.m.settings.PluginStatusMsg = "保存解析设置失败：" + err.Error()
		a.m.toasts.Show("保存解析设置失败", err.Error(), v.ToastError)
		return
	}
	a.pendingGrantCfg = nil
	a.m.settings.PluginGrantPrompt = nil
	a.m.settings.PluginStatusMsg = "当前书库解析设置已保存"
	a.m.toasts.Show("解析设置已保存", "仅对当前书库生效", v.ToastSuccess)
}

func (a *App) writeParsersConfig(cfg model.ParsersConfig) error {
	if a.svc == nil || a.svc.Lib == nil {
		return fmt.Errorf("未打开书库")
	}
	current, err := library.LoadDiskConfig(filepath.Join(a.svc.Lib.Root, "ardea.toml"))
	if err != nil {
		return err
	}
	current.Parsers = cfg
	if err := configimport.SaveConfigAtomic(a.svc.Lib.Root, current); err != nil {
		return err
	}
	if err := a.svc.ReloadConfig(); err != nil {
		return fmt.Errorf("已写入配置但重载失败：%w", err)
	}
	a.rebuildEngine()
	if a.svc.Lib != nil {
		a.m.applyLibraryConfig(a.svc.Lib)
	}
	a.refreshPluginsState()
	return nil
}

func (a *App) openOCRPlugins() {
	choice := a.selectOCRPlugin()
	a.m.settings.Category = "plugins"
	if choice.NeedsConfig && choice.ID != "" {
		a.openPluginConfig(choice.ID)
	} else {
		a.m.settings.PluginConfig = nil
	}
	a.activateTab("settings")
}

func (a *App) resetOCRState() {
	if a.ocrCancel != nil {
		a.ocrCancel()
		a.ocrCancel = nil
	}
	a.ocrSeq++
	a.pendingOCR = nil
	a.ocr = &views.BookOCRState{}
	a.m.library.OCR = a.ocr
	a.m.reader.OCR = a.ocr
}

func (a *App) cancelOCRFlow() {
	a.resetOCRState()
}

func (a *App) startBookOCR(bookID string) {
	bookID = strings.TrimSpace(bookID)
	if bookID == "" || a.svc == nil || a.svc.Lib == nil {
		return
	}
	choice := a.selectOCRPlugin()
	if choice.ID == "" || choice.NeedsConfig {
		a.openOCRPlugins()
		return
	}
	pluginID, pluginName := choice.ID, choice.Name
	title := ""
	for _, b := range a.m.library.Books {
		if b.ID == bookID {
			title = b.Title
			break
		}
	}
	if title == "" && a.svc.Meta != nil {
		if bk, err := a.svc.Meta.GetBook(context.Background(), bookID); err == nil && bk != nil {
			title = bk.Title
		}
	}
	a.resetOCRState()
	seq := a.ocrSeq
	state := &views.BookOCRState{
		BookID:     bookID,
		BookTitle:  title,
		ParserID:   pluginID,
		ParserName: pluginName,
		Stage:      "previewing",
		Busy:       true,
		Progress:   0.25,
		Status:     "正在分析扫描页并生成识别预览…",
	}
	a.ocr = state
	a.m.library.OCR = state
	a.m.reader.OCR = state
	ctx, cancel, gen, done := a.beginBackground()
	a.ocrCancel = cancel
	go func() {
		defer done()
		pv, err := a.svc.PreviewBookOCR(ctx, bookID, pluginID, true)
		if ctx.Err() != nil {
			return
		}
		a.post(func() {
			if a.libGenNow() != gen || a.isClosed() || seq != a.ocrSeq || a.ocr != state {
				return
			}
			a.ocrCancel = nil
			state.Busy = false
			if err != nil {
				state.Stage = "preview_failed"
				state.Progress = 1
				state.Status = ""
				state.Error = err.Error()
				a.m.status = "文字识别失败：" + err.Error()
				return
			}
			a.pendingOCR = pv
			state.Stage = "preview_ready"
			state.Progress = 1
			state.Status = ""
			state.Error = ""
			if strings.TrimSpace(state.BookTitle) == "" {
				state.BookTitle = title
			}
			if pv != nil {
				state.Preview = &views.BookOCRPreview{
					AddedTextPages:             pv.AddedTextPages,
					AddedTextChars:             pv.AddedTextChars,
					ExactAnchors:               pv.ExactAnchors,
					NeedsReviewAnchors:         pv.NeedsReviewAnchors,
					OrphanedAnchors:            pv.OrphanedAnchors,
					UnmappedSectionAnnotations: pv.UnmappedSectionAnnotations,
					QualityOK:                  pv.QualityOK,
					QualityReason:              pv.QualityReason,
					RequiresConfirmation:       pv.RequiresConfirmation,
				}
			}
		})
	}()
}

func (a *App) adoptBookOCR() {
	if a.svc == nil || a.pendingOCR == nil || a.ocr == nil || a.ocr.Busy {
		return
	}
	preview := a.pendingOCR
	state := a.ocr
	seq := a.ocrSeq
	state.Stage = "committing"
	state.Busy = true
	state.Progress = 0.8
	state.Status = "正在写入识别后的新版本并迁移引用…"
	state.Error = ""
	state.Preview = nil
	ctx, cancel, gen, done := a.beginBackground()
	a.ocrCancel = cancel
	go func() {
		defer done()
		_, err := a.svc.CommitBookOCR(ctx, preview, !preview.QualityOK)
		if ctx.Err() != nil {
			return
		}
		a.post(func() {
			if a.libGenNow() != gen || a.isClosed() || seq != a.ocrSeq || a.ocr != state {
				return
			}
			a.ocrCancel = nil
			if err != nil {
				state.Busy = false
				state.Stage = "commit_failed"
				state.Progress = 1
				state.Status = ""
				state.Error = err.Error()
				a.m.status = "采用识别版本失败：" + err.Error()
				a.m.toasts.Show("采用识别版本失败", err.Error(), v.ToastError)
				return
			}
			bookID := preview.BookID
			a.ocr = &views.BookOCRState{}
			a.pendingOCR = nil
			a.m.library.OCR = a.ocr
			a.m.reader.OCR = a.ocr
			a.m.status = "已采用识别后的新版本"
			a.refreshAll()
			if a.svc != nil && a.svc.Meta != nil && bookID != "" {
				a.loadReaderBook(bookID, "", "")
			}
			a.m.toasts.Show("已采用识别后的新版本", "引用与批注已迁移", v.ToastSuccess)
		})
	}()
}

func (a *App) cancelBookOCR() {
	if a.ocr == nil || !a.ocr.Active() {
		return
	}
	a.resetOCRState()
	a.m.status = "已取消文字识别"
}

func (a *App) keepBookOCR() {
	if a.ocr == nil || !a.ocr.Active() {
		return
	}
	a.resetOCRState()
	a.m.status = "已保留当前版本"
}

func (a *App) saveParserPolicy(cfg model.ParsersConfig) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.settings.PluginStatusMsg = "保存解析器策略失败：未打开书库"
		a.m.toasts.Show("保存解析器策略失败", "未打开书库", v.ToastError)
		return
	}
	cfg.OCRFallback = strings.ToLower(strings.TrimSpace(cfg.OCRFallback))
	if cfg.OCRFallback == "" {
		cfg.OCRFallback = "prompt"
	}
	cfg.OCRParser = strings.TrimSpace(cfg.OCRParser)
	current, err := library.LoadDiskConfig(filepath.Join(a.svc.Lib.Root, "ardea.toml"))
	if err != nil {
		a.m.settings.PluginStatusMsg = "读取配置失败：" + err.Error()
		a.m.toasts.Show("读取配置失败", err.Error(), v.ToastError)
		return
	}
	current.Parsers = cfg
	if err := configimport.SaveConfigAtomic(a.svc.Lib.Root, current); err != nil {
		a.m.settings.PluginStatusMsg = "保存解析器策略失败：" + err.Error()
		a.m.toasts.Show("保存解析器策略失败", err.Error(), v.ToastError)
		return
	}
	if err := a.svc.ReloadConfig(); err != nil {
		a.m.settings.PluginStatusMsg = "已写入解析器策略但重载失败：" + err.Error()
		a.m.toasts.Show("重载配置失败", err.Error(), v.ToastError)
		return
	}
	a.rebuildEngine()
	if a.svc.Lib != nil {
		a.m.applyLibraryConfig(a.svc.Lib)
	}
	a.refreshPluginsState()
	a.m.settings.PluginStatusMsg = "已保存解析器策略至 ardea.toml [parsers]"
	a.m.toasts.Show("解析器策略已保存", "已写入 ardea.toml", v.ToastSuccess)
}

func (a *App) runPluginDoctor(runCheck bool) {
	if a.svc == nil {
		a.m.settings.PluginStatusMsg = "插件检查失败：未打开书库"
		a.m.toasts.Show("插件检查失败", "未打开书库", v.ToastError)
		return
	}
	reports, err := a.svc.DoctorPlugins(context.Background(), "", runCheck)
	a.m.settings.PluginDoctorRan = true
	a.m.settings.PluginDoctorReal = runCheck
	if err != nil {
		a.m.settings.PluginDoctor = nil
		a.m.settings.PluginStatusMsg = "插件检查失败：" + err.Error()
		a.m.toasts.Show("插件检查失败", err.Error(), v.ToastError)
		return
	}
	results := make([]views.PluginDoctorResult, 0, len(reports))
	for _, rep := range reports {
		results = append(results, views.PluginDoctorResult{
			ID:         rep.ID,
			Executable: rep.Executable,
			OK:         rep.OK,
			Ran:        rep.Ran,
			DigitalOK:  rep.DigitalOK,
			ScanOK:     rep.ScanOK,
			Errors:     append([]string(nil), rep.Errors...),
		})
	}
	a.m.settings.PluginDoctor = results
	if len(results) == 0 {
		a.m.settings.PluginStatusMsg = "未登记外部解析器插件（无需检查）"
	} else if runCheck {
		a.m.settings.PluginStatusMsg = fmt.Sprintf("真实样本自检完成：%d 个插件", len(results))
	} else {
		a.m.settings.PluginStatusMsg = fmt.Sprintf("静态检查完成：%d 个插件", len(results))
	}
	a.m.toasts.Show("插件检查完成", a.m.settings.PluginStatusMsg, v.ToastInfo)
}

func (a *App) registerMachinePlugin(in views.PluginRegisterInput) {
	id := strings.TrimSpace(in.ID)
	if err := library.ValidateParserID(id); err != nil {
		a.m.settings.PluginStatusMsg = "登记失败：" + err.Error()
		a.m.toasts.Show("登记失败", err.Error(), v.ToastError)
		return
	}
	cmd := strings.TrimSpace(in.Command)
	if cmd == "" {
		a.m.settings.PluginStatusMsg = "登记失败：可执行命令不能为空"
		a.m.toasts.Show("登记失败", "可执行命令不能为空", v.ToastError)
		return
	}
	path, err := library.DefaultPluginsConfigPath()
	if err != nil {
		a.m.settings.PluginStatusMsg = "读取本机 plugins.toml 路径失败：" + err.Error()
		a.m.toasts.Show("登记失败", err.Error(), v.ToastError)
		return
	}
	exts := make([]string, 0, len(in.Extensions))
	for _, e := range in.Extensions {
		e = strings.ToLower(strings.TrimSpace(e))
		if e == "" {
			continue
		}
		if !strings.HasPrefix(e, ".") {
			e = "." + e
		}
		exts = append(exts, e)
	}
	if len(exts) == 0 {
		exts = []string{".pdf"}
	}
	timeout := in.TimeoutSec
	if timeout <= 0 {
		timeout = 1800
	}
	entry := library.MachineParserEntry{
		Command:      cmd,
		Args:         append([]string(nil), in.Args...),
		Extensions:   exts,
		Capabilities: append([]string(nil), in.Capabilities...),
		AllowAuto:    in.AllowAuto,
		TimeoutSec:   timeout,
		EnvPass:      append([]string(nil), in.EnvPass...),
	}
	if a.svc == nil {
		a.m.settings.PluginStatusMsg = "登记失败：未打开书库"
		return
	}
	if err := a.svc.RegisterManualPlugin(context.Background(), id, entry); err != nil {
		a.m.settings.PluginStatusMsg = "登记失败：" + err.Error()
		a.m.toasts.Show("登记失败", err.Error(), v.ToastError)
		return
	}
	a.m.settings.ShowAddPluginForm = false
	a.m.settings.NewPluginID = ""
	a.m.settings.NewPluginCommand = ""
	a.m.settings.NewPluginArgs = ""
	a.m.settings.NewPluginExts = ""
	a.m.settings.NewPluginCaps = ""
	a.m.settings.NewPluginEnvPass = ""
	a.m.settings.NewPluginTimeout = ""
	a.m.settings.NewPluginAllowAuto = false
	a.refreshPluginsState()
	a.m.settings.PluginStatusMsg = fmt.Sprintf("已登记外部解析器 %s（%s）", id, path)
	a.m.toasts.Show("解析器已登记", id, v.ToastSuccess)
}

func (a *App) toggleMachinePluginAuto(id string, allowAuto bool) {
	if a.svc == nil {
		a.m.settings.PluginStatusMsg = "更新授权失败：未打开书库"
		return
	}
	if err := a.svc.SetPluginAllowAuto(context.Background(), id, allowAuto); err != nil {
		a.m.settings.PluginStatusMsg = "更新授权失败：" + err.Error()
		a.m.toasts.Show("更新授权失败", err.Error(), v.ToastError)
		return
	}
	a.refreshPluginsState()
	stateLabel := "已撤销 allow_auto"
	if allowAuto {
		stateLabel = "已授权 allow_auto"
	}
	a.m.settings.PluginStatusMsg = fmt.Sprintf("%s：%s", id, stateLabel)
	a.m.toasts.Show("插件授权已更新", a.m.settings.PluginStatusMsg, v.ToastSuccess)
}

func (a *App) removeMachinePlugin(id string) {
	if a.svc == nil {
		a.m.settings.PluginStatusMsg = "移除失败：未打开书库"
		return
	}
	if err := a.svc.RemovePlugin(context.Background(), id); err != nil {
		a.m.settings.PluginStatusMsg = "移除失败：" + err.Error()
		a.m.toasts.Show("移除失败", err.Error(), v.ToastError)
		return
	}
	a.refreshPluginsState()
	a.m.settings.PluginStatusMsg = fmt.Sprintf("已移除本机解析器 %s", id)
	a.m.toasts.Show("已移除解析器", id, v.ToastSuccess)
}

func (a *App) saveOutputDoc(doc views.OutputDoc) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.toasts.Show("保存产出失败", "未打开书库", v.ToastError)
		return
	}
	for i := range a.m.workspace.Outputs {
		if a.m.workspace.Outputs[i].ID != doc.ID {
			continue
		}
		updated := doc
		updated.Version = a.m.workspace.Outputs[i].Version
		updated.UpdatedAt = views.NowStamp()
		if err := views.SaveOutput(a.svc.Lib.Root, &updated); err != nil {
			a.m.status = "保存产出失败：" + err.Error()
			a.m.toasts.Show("保存产出失败", err.Error(), v.ToastError)
			return
		}
		a.m.workspace.Outputs[i] = updated
		a.m.outputs.Items = a.m.workspace.Outputs
		a.rebuildPaletteResults()
		a.m.toasts.Show("产出已保存", views.TruncateLabel(updated.Title, 24), v.ToastSuccess)
		return
	}
	a.m.toasts.Show("保存产出失败", "未找到产出："+doc.ID, v.ToastError)
}

func (a *App) renameOutput(id, title string) {
	title = strings.TrimSpace(title)
	if title == "" {
		return
	}
	for i := range a.m.workspace.Outputs {
		if a.m.workspace.Outputs[i].ID == id {
			doc := a.m.workspace.Outputs[i]
			doc.Title = title
			a.saveOutputDoc(doc)
			return
		}
	}
}

func (a *App) createWikiPage(title, pageType, body string) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.toasts.Show("创建失败", "未打开书库", v.ToastError)
		return
	}
	pg, err := a.svc.CreateWikiPage(context.Background(), title, pageType, body)
	if err != nil {
		a.m.status = "创建 Wiki 失败：" + err.Error()
		a.m.toasts.Show("创建 Wiki 失败", err.Error(), v.ToastError)
		return
	}
	a.loadWikiDirectory()
	a.rebuildPaletteResults()
	if pg != nil {
		a.openWikiPage(pg.Slug, true)
		a.m.toasts.Show("已创建 Wiki 页面", pg.Frontmatter.Title, v.ToastSuccess)
	}
}

func (a *App) renameWikiPage(slug, newTitle string) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.toasts.Show("重命名失败", "未打开书库", v.ToastError)
		return
	}
	pg, err := a.svc.RenameWikiPage(context.Background(), slug, newTitle)
	if err != nil {
		a.m.status = "重命名 Wiki 失败：" + err.Error()
		a.m.toasts.Show("重命名失败", err.Error(), v.ToastError)
		return
	}
	a.loadWikiDirectory()
	a.rebuildPaletteResults()
	if pg != nil {
		a.selectWikiPage(pg.Slug)
		a.m.toasts.Show("已重命名 Wiki 页面", pg.Frontmatter.Title, v.ToastSuccess)
	}
}

func (a *App) deleteWikiPage(slug string) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.toasts.Show("删除失败", "未打开书库", v.ToastError)
		return
	}
	if err := a.svc.DeleteWikiPage(context.Background(), slug); err != nil {
		a.m.status = "删除 Wiki 失败：" + err.Error()
		a.m.toasts.Show("删除失败", err.Error(), v.ToastError)
		return
	}
	delete(a.m.wikiTabs, "wiki:"+slug)
	a.m.wiki.Slug = ""
	a.m.wiki.Title = ""
	a.m.wiki.Markdown = ""
	a.m.wiki.EditBody = ""
	a.m.wiki.Mode = "read"
	a.m.wiki.Editing = false
	a.closeTabKey("wiki:" + slug)
	a.loadWikiDirectory()
	a.rebuildPaletteResults()
	a.m.toasts.Show("已删除 Wiki 页面", slug, v.ToastSuccess)
}

func (a *App) exportWikiPage(slug string) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.toasts.Show("导出失败", "未打开书库", v.ToastError)
		return
	}
	pg := a.m.wikiPages[slug]
	if pg == nil {
		pg = a.lookupWikiPage(slug)
	}
	if pg == nil {
		a.m.toasts.Show("导出失败", "未找到页面："+slug, v.ToastError)
		return
	}
	safeName := strings.ReplaceAll(pg.Slug, "/", "-") + ".md"
	outPath := filepath.Join(a.svc.Lib.Root, "export", "wiki", safeName)
	if err := views.ExportWikiMarkdownFile(pg.Frontmatter.Title, pg.Slug, pg.Body, outPath); err != nil {
		a.m.status = "导出 Wiki 失败：" + err.Error()
		a.m.toasts.Show("导出失败", err.Error(), v.ToastError)
		return
	}
	a.m.lastExportPath = outPath
	a.m.status = "已导出 Wiki：" + outPath
	a.m.toasts.Show("已导出 Wiki Markdown", safeName, v.ToastSuccess)
}

func (a *App) resolveAllReviewAnchors() {
	if a.svc == nil || a.svc.Meta == nil || len(a.m.health.ReviewItems) == 0 {
		return
	}
	ctx := context.Background()
	resolved := 0
	for _, item := range a.m.health.ReviewItems {
		if _, err := a.svc.ResolveNeedsReviewAnchor(ctx, item.AnchorID, true); err == nil {
			resolved++
		}
	}
	a.refreshAll()
	a.m.toasts.Show("批量复核完成", fmt.Sprintf("已接受 %d 项待复核锚点", resolved), v.ToastSuccess)
}

func (a *App) addCurationRule(kind, termA, termB string) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	ctx := context.Background()
	var err error
	switch kind {
	case "alias":
		err = a.svc.AddCurationAlias(ctx, termA, termB)
	case "do_not_merge":
		err = a.svc.AddCurationDoNotMerge(ctx, termA, termB)
	default:
		err = a.svc.AddCurationMerge(ctx, termA, termB)
	}
	if err != nil {
		a.m.health.CurationStatus = "添加失败：" + err.Error()
		a.m.toasts.Show("添加规则失败", err.Error(), v.ToastError)
		return
	}
	a.m.health.NewCurationTermA = ""
	a.m.health.NewCurationTermB = ""
	a.m.health.CurationStatus = "已保存规则"
	a.refreshCurationItems(a.svc.Lib)
	a.m.toasts.Show("已添加审校规则", termA+" / "+termB, v.ToastSuccess)
}

func (a *App) deleteCurationRule(kind, title string) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	if err := a.svc.RemoveCurationRule(context.Background(), kind, title); err != nil {
		a.m.toasts.Show("删除规则失败", err.Error(), v.ToastError)
		return
	}
	a.refreshCurationItems(a.svc.Lib)
	a.m.toasts.Show("已删除审校规则", views.TruncateLabel(title, 24), v.ToastInfo)
}

func (a *App) cancelBuild() {
	a.mu.Lock()
	cancel := a.buildCancel
	a.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	a.m.health.BuildStage = "正在停止 AI 整理..."
}

func (a *App) saveOutputMarkdown(id, md string) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.status = "保存产出失败：未打开书库"
		a.m.toasts.Show("保存产出失败", "未打开书库", v.ToastError)
		return
	}
	for i := range a.m.workspace.Outputs {
		if a.m.workspace.Outputs[i].ID != id {
			continue
		}
		doc := a.m.workspace.Outputs[i]
		doc.Markdown = md
		doc.UpdatedAt = views.NowStamp()
		if err := views.SaveOutput(a.svc.Lib.Root, &doc); err != nil {
			a.m.status = "保存产出失败：" + err.Error()
			a.m.toasts.Show("保存产出失败", err.Error(), v.ToastError)
			return
		}
		a.m.workspace.Outputs[i] = doc
		a.m.outputs.Items = a.m.workspace.Outputs
		a.m.toasts.Show("产出已保存", "", v.ToastSuccess)
		return
	}
	a.m.toasts.Show("保存产出失败", "未找到产出："+id, v.ToastError)
}

func (a *App) deleteOutput(id string) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.status = "删除产出失败：未打开书库"
		a.m.toasts.Show("删除产出失败", "未打开书库", v.ToastError)
		return
	}
	if err := views.DeleteOutput(a.svc.Lib.Root, id); err != nil {
		a.m.status = "删除产出失败：" + err.Error()
		a.m.toasts.Show("删除产出失败", err.Error(), v.ToastError)
		return
	}
	next := make([]views.OutputDoc, 0, len(a.m.workspace.Outputs))
	for _, d := range a.m.workspace.Outputs {
		if d.ID != id {
			next = append(next, d)
		}
	}
	a.m.workspace.Outputs = next
	a.m.outputs.Items = next
	a.m.outputs.SelectedID = ""
	if len(next) > 0 {
		a.m.outputs.SelectedID = next[0].ID
	}
	a.rebuildPaletteResults()
	a.m.toasts.Show("已删除产出", views.TruncateLabel(id, 24), v.ToastSuccess)
}

func (a *App) importFiles(paths []string) {
	svc := a.svc
	if svc == nil || len(paths) == 0 {
		return
	}
	ctx, cancel, gen, done := a.beginBackground()
	a.mu.Lock()
	a.importToken++
	token := a.importToken
	a.importCancel = cancel
	a.mu.Unlock()

	a.m.importing = true
	a.m.importProgress = 0
	a.m.status = fmt.Sprintf("正在导入 %d 个文件...", len(paths))

	go func() {
		defer done()
		var imported, skipped int
		var warnings, failures []string
		canceled := false
		for idx, p := range paths {
			if ctx.Err() != nil {
				canceled = true
				break
			}
			base := filepath.Base(p)
			progressFn := func(percent int, msg string) {
				if ctx.Err() != nil {
					return
				}
				pct := percent
				if pct < 0 {
					pct = 0
				}
				if pct > 100 {
					pct = 100
				}
				stage := msg
				a.post(func() {
					if a.libGenNow() != gen {
						return
					}
					a.m.importProgress = pct
					if strings.TrimSpace(stage) != "" {
						a.m.status = fmt.Sprintf("导入中 %d/%d · %s (%d%%)", idx+1, len(paths), stage, pct)
					} else {
						a.m.status = fmt.Sprintf("导入中 %d/%d (%d%%)", idx+1, len(paths), pct)
					}
				})
			}
			res, err := svc.AddBook(ctx, p, service.AddOptions{ProgressFn: progressFn})
			if err != nil {
				if ctx.Err() != nil {
					canceled = true
					break
				}
				failures = append(failures, fmt.Sprintf("%s: %v", base, err))
				continue
			}
			if res == nil {
				continue
			}
			if res.Skipped {
				skipped++
			} else {
				imported++
			}
			for _, w := range res.Warnings {
				if strings.TrimSpace(w) == "" {
					continue
				}
				warnings = append(warnings, fmt.Sprintf("%s: %s", base, w))
			}
		}
		a.post(func() {
			if a.libGenNow() != gen {
				return
			}
			a.m.importing = false
			a.m.importProgress = 0
			a.mu.Lock()
			if a.importToken == token {
				a.importCancel = nil
			}
			a.mu.Unlock()
			if imported > 0 || skipped > 0 || len(warnings) > 0 || len(failures) > 0 {
				a.refreshAll()
			}
			summary := fmt.Sprintf("新增 %d，跳过 %d，警告 %d，失败 %d", imported, skipped, len(warnings), len(failures))
			if canceled {
				a.m.status = "导入已取消：" + summary
				a.m.toasts.Show("导入已取消", summary, v.ToastInfo)
			} else {
				a.m.status = "导入完成：" + summary
				if len(failures) == 0 && len(warnings) == 0 {
					if imported > 0 || skipped > 0 {
						a.m.toasts.Show("导入完成", fmt.Sprintf("已导入 %d 本书（跳过 %d）", imported, skipped), v.ToastSuccess)
					}
				}
			}
			if len(warnings) > 0 {
				a.m.toasts.Show("导入警告", views.TruncateLabel(strings.Join(warnings, "；"), 120), v.ToastWarning)
			}
			if len(failures) > 0 {
				a.m.toasts.Show("导入失败", views.TruncateLabel(strings.Join(failures, "；"), 120), v.ToastError)
			}
		})
	}()
}

func (a *App) switchLibrary(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" || a.isClosed() {
		return
	}
	a.cancelBackground()
	a.mu.Lock()
	a.libGen++
	a.mu.Unlock()
	// Wait for old-library background work to exit before clearing state or
	// swapping the service. post() is non-blocking, so tasks cannot deadlock here.
	a.bgWG.Wait()

	// Clear the previous library's in-memory state before opening the next one.
	a.m.workspace = views.WorkspaceData{}
	a.m.pinboard = views.Pinboard{}
	a.m.bookmarks = views.Bookmarks{}
	a.m.lastExportPath = ""
	a.m.settings.ExportLastPath = ""
	a.m.wiki = views.WikiViewState{TypeFilter: "all"}
	a.m.wikiPages = map[string]*model.WikiPage{}
	a.m.readerTabs = map[string]views.ReaderViewState{}
	a.m.wikiTabs = map[string]views.WikiViewState{}
	a.m.threadTabs = map[string]views.ThreadViewState{}
	a.m.mapTopics = nil
	a.m.mapState = views.MapViewState{
		Mode:         "concept",
		Zoom:         1,
		OnlyCompiled: true,
		HideOrphans:  true,
		HideIndex:    true,
		LocalDepth:   1,
		RelationKind: "broader",
		Physics:      views.DefaultMapPhysics(),
	}
	a.m.reader = views.ReaderViewState{Window: 2, CompareMode: "book"}
	a.m.outputs = views.OutputsViewState{FilterKind: "all"}
	a.m.thread.ThreadID = ""
	a.m.thread.Title = "新对话"
	a.m.thread.Messages = nil
	a.m.thread.Pinned = false
	a.m.thread.Archived = false
	a.m.thread.BookNames = nil
	a.m.thread.SelectedBookID = ""
	a.m.thread.Busy = false
	a.m.thread.BusyNote = ""
	a.m.thread.StreamingText = ""
	a.m.thread.StreamingModel = ""
	a.m.thread.StreamingTrace = nil
	a.m.thread.StreamingActiveTool = ""
	a.m.thread.TraceExpanded = map[string]bool{}
	a.m.thread.OutOfScopeHints = nil
	a.m.thread.ScopeLabel = ""
	a.m.thread.SelectedEvidence = nil
	a.m.thread.Scope = model.Scope{}
	a.m.thread.ScopeShelfIDs = nil
	a.m.thread.ScopeOpen = false
	a.m.thread.Preflight = nil
	a.m.thread.QueryRefStatus = map[string]string{}
	a.m.threadFilterOpen = false
	a.m.threadFilterQuery = ""
	a.m.threadMenuID = ""
	a.m.threadMenuOpen = false
	a.m.renameThreadOpen = false
	a.m.renameThreadID = ""
	a.m.renameThreadInput = ""
	a.m.deleteThreadOpen = false
	a.m.deleteThreadID = ""
	a.m.deleteThreadTitle = ""
	a.m.settings.ShowNewLib = false
	a.m.settings.NewLibName = ""
	a.m.settings.NewLibDir = ""
	a.m.FocusScope = model.Scope{}
	a.m.FocusLabel = ""
	a.m.FocusBookIDs = nil
	a.m.focusAnchorMap = nil
	a.m.library.FocusScope = model.Scope{}
	a.m.library.FocusLabel = ""
	a.m.library.FocusActive = false
	a.m.library.FocusBookIDs = nil
	a.m.library.SelectedBookID = ""
	a.m.library.ClassBookID = ""
	a.m.library.ClassConfirmDelete = false
	a.m.library.DeleteBookID = ""
	a.m.library.DeleteBookTitle = ""
	a.m.library.ClassTags = nil
	a.m.library.ClassTagInput = ""
	a.m.library.ClassProfile = ""
	a.m.library.ClassTagSource = ""
	a.m.library.ClassSuggestedTags = nil
	a.m.library.ClassSuggestedProfile = ""
	a.m.library.ClassStatus = ""
	a.m.settings.Plugins = nil
	a.m.settings.PluginDoctor = nil
	a.m.settings.PluginDoctorRan = false
	a.m.settings.PluginDoctorReal = false
	a.m.settings.PluginStatusMsg = ""
	a.m.settings.PluginWarnings = nil
	a.m.settings.PluginInstall = nil
	a.m.settings.PluginInstallBusy = false
	a.m.settings.PluginInstallErr = ""
	a.m.settings.PluginGrantPrompt = nil
	a.m.settings.PluginConfig = nil
	a.m.settings.ShowDevPlugins = false
	a.pendingPluginPath = ""
	a.pendingGrantCfg = nil
	a.pluginTests = nil
	a.pluginTesting = nil
	a.pluginTestCancels = nil
	a.pluginTestSeqs = nil
	a.pluginTestSeq++
	a.lowTextCache = map[string]bool{}
	a.ocrSeq++
	a.ocr = &views.BookOCRState{}
	a.pendingOCR = nil
	a.ocrCancel = nil
	a.m.library.OCR = a.ocr
	a.m.reader.OCR = a.ocr
	a.m.inspector = views.InspectorState{Tab: "source"}
	a.m.importing = false
	a.m.importProgress = 0

	if _, err := library.Init(dir); err != nil {
		a.m.status = fmt.Sprintf("初始化书库失败：%v", err)
		a.m.toasts.Show("初始化书库失败", err.Error(), v.ToastError)
		if a.svc != nil {
			a.refreshAll()
		}
		return
	}
	svc, err := service.Open(dir)
	if err != nil {
		a.m.status = fmt.Sprintf("打开书库失败：%v", err)
		a.m.toasts.Show("打开书库失败", err.Error(), v.ToastError)
		if a.svc != nil {
			a.refreshAll()
		}
		return
	}
	if a.svc != nil {
		_ = a.svc.Close()
	}
	a.svc = svc
	a.engine = pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Provider, svc.Budget)
	if err := library.SaveDesktopState(a.m.statePath, dir); err != nil {
		a.m.toasts.Show("保存书库状态失败", err.Error(), v.ToastWarning)
	}
	a.refreshAll()
	a.m.status = "已切换书库：" + filepath.Base(dir)
	a.m.toasts.Show("已切换书库", dir, v.ToastInfo)
}

func (a *App) createNewLibrary(name, dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		home, _ := os.UserHomeDir()
		safe := strings.TrimSpace(name)
		if safe == "" {
			safe = "ardea-library"
		}
		dir = filepath.Join(home, "ArdeaLibraries", safe)
	}
	a.m.library.ShowNewLib = false
	a.m.library.NewLibName = ""
	a.m.library.NewLibDir = ""
	a.m.settings.ShowNewLib = false
	a.m.settings.NewLibName = ""
	a.m.settings.NewLibDir = ""
	a.switchLibrary(dir)
}

func (a *App) saveCurrentWikiEdit() {
	if a.svc == nil || a.svc.Lib == nil || a.m.wiki.Slug == "" {
		return
	}
	page, err := a.svc.SaveWikiPage(context.Background(), a.m.wiki.Slug, a.m.wiki.EditBody)
	if err != nil {
		a.m.toasts.Show("保存失败", err.Error(), v.ToastError)
		return
	}
	a.m.wiki.Editing = false
	a.loadWikiDirectory()
	title := a.m.wiki.Title
	if page != nil && strings.TrimSpace(page.Frontmatter.Title) != "" {
		title = page.Frontmatter.Title
	}
	a.m.toasts.Show("已保存 Wiki", title, v.ToastSuccess)
}

func (a *App) toggleCurrentWikiLock() {
	if a.svc == nil || a.svc.Lib == nil || a.m.wiki.Slug == "" {
		return
	}
	pg, ok := a.m.wikiPages[a.m.wiki.Slug]
	if !ok {
		return
	}
	if _, err := a.svc.ToggleWikiLock(context.Background(), a.m.wiki.Slug, !pg.Frontmatter.Locked); err != nil {
		a.m.toasts.Show("保存失败", err.Error(), v.ToastError)
		return
	}
	a.loadWikiDirectory()
}

func (a *App) rebuildWikiPageAsync(slug string) {
	eng := a.engine
	if eng == nil || slug == "" {
		return
	}
	ctx, _, gen, done := a.beginBackground()
	a.m.status = "正在重编 Wiki：" + slug
	go func() {
		defer done()
		err := eng.RebuildPage(ctx, slug)
		canceled := ctx.Err() != nil
		a.post(func() {
			if a.libGenNow() != gen {
				return
			}
			if err != nil {
				if canceled {
					a.m.status = "已取消重编 Wiki"
					return
				}
				a.m.status = "重编失败：" + err.Error()
				a.m.toasts.Show("重编失败", err.Error(), v.ToastError)
				return
			}
			a.loadWikiDirectory()
			a.selectWikiPage(slug)
			a.m.status = "重编完成：" + slug
			a.m.toasts.Show("重编完成", slug, v.ToastSuccess)
		})
	}()
}

func (a *App) mergeCanonicalName(slug string) string {
	for _, nodes := range [][]views.MapNode{a.m.mapState.AllNodes, a.m.mapState.Nodes} {
		for _, n := range nodes {
			if n.Slug == slug || n.WikiSlug == slug {
				if title := strings.TrimSpace(n.Title); title != "" {
					return title
				}
			}
		}
	}
	if pg := a.m.wikiPages[slug]; pg != nil && strings.TrimSpace(pg.Frontmatter.Title) != "" {
		return strings.TrimSpace(pg.Frontmatter.Title)
	}
	return slug
}

func (a *App) addMergeRule(canonicalSlug, alias string) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return
	}
	canonical := a.mergeCanonicalName(canonicalSlug)
	if err := a.svc.AddCurationMerge(context.Background(), canonical, alias); err != nil {
		a.m.toasts.Show("保存合并规则失败", err.Error(), v.ToastError)
		return
	}
	a.m.mapState.MergeAlias = ""
	a.m.toasts.Show("已添加合并规则", fmt.Sprintf("%s → %s", alias, canonical), v.ToastSuccess)
}

func (a *App) threadExists(threadID string) bool {
	for _, th := range a.m.workspace.Threads {
		if th.ID == threadID {
			return true
		}
	}
	return false
}

func (a *App) findThread(threadID string) (views.Thread, int, bool) {
	for i, th := range a.m.workspace.Threads {
		if th.ID == threadID {
			return th, i, true
		}
	}
	return views.Thread{}, -1, false
}

func (a *App) saveThreadState(root, threadID, title string, bookIDs []string, messages []views.ThreadMessage) error {
	for i := range a.m.workspace.Threads {
		if a.m.workspace.Threads[i].ID != threadID {
			continue
		}
		th := a.m.workspace.Threads[i]
		th.Title = title
		th.BookIDs = bookIDs
		if a.m.thread.ThreadID == threadID {
			th.Model = strings.TrimSpace(a.m.thread.SelectedModel)
			th.Depth = strings.TrimSpace(a.m.thread.Depth)
			th.Scope = cloneModelScope(a.m.thread.Scope)
			th.ScopeShelfIDs = append([]string(nil), a.m.thread.ScopeShelfIDs...)
			th.SelectedEvidence = append([]views.QueryRef(nil), a.m.thread.SelectedEvidence...)
		}
		th.Messages = append([]views.ThreadMessage(nil), messages...)
		th.UpdatedAt = views.NowStamp()
		if root != "" {
			if err := views.SaveThread(root, &th); err != nil {
				return err
			}
		}
		a.m.workspace.Threads[i] = th
		views.SortThreads(a.m.workspace.Threads)
		return nil
	}
	return fmt.Errorf("未找到对话：%s", threadID)
}

func (a *App) persistCurrentThreadContext() {
	id := strings.TrimSpace(a.m.thread.ThreadID)
	if id == "" {
		return
	}
	th, idx, ok := a.findThread(id)
	if !ok {
		return
	}
	if strings.TrimSpace(a.m.thread.SelectedBookID) != "" {
		th.BookIDs = []string{strings.TrimSpace(a.m.thread.SelectedBookID)}
	} else {
		th.BookIDs = nil
	}
	th.Model = strings.TrimSpace(a.m.thread.SelectedModel)
	th.Depth = strings.TrimSpace(a.m.thread.Depth)
	th.Scope = cloneModelScope(a.m.thread.Scope)
	th.ScopeShelfIDs = append([]string(nil), a.m.thread.ScopeShelfIDs...)
	th.SelectedEvidence = append([]views.QueryRef(nil), a.m.thread.SelectedEvidence...)
	if a.svc != nil && a.svc.Lib != nil {
		if err := views.SaveThread(a.svc.Lib.Root, &th); err != nil {
			a.m.toasts.Show("保存会话范围失败", err.Error(), v.ToastError)
			return
		}
	}
	a.m.workspace.Threads[idx] = th
	a.saveThreadSnapshot()
}

func (a *App) editAndRerunThreadMessage(msgID, newPrompt string) {
	if a.m.thread.Busy || a.m.thread.ThreadID == "" {
		return
	}
	newPrompt = strings.TrimSpace(newPrompt)
	if newPrompt == "" {
		return
	}
	targetSvc := a.svc
	if targetSvc == nil || targetSvc.Lib == nil || a.engine == nil {
		a.m.toasts.Show("无法重跑", "书库或检索引擎未就绪", v.ToastError)
		return
	}
	idx := -1
	for i, m := range a.m.thread.Messages {
		if m.ID == msgID && m.Role == "user" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	bookIDs := []string(nil)
	if strings.TrimSpace(a.m.thread.SelectedBookID) != "" {
		bookIDs = []string{strings.TrimSpace(a.m.thread.SelectedBookID)}
	}
	scope, scopeSummary, scopeBookIDs := a.threadQueryScope(bookIDs)
	kept := append([]views.ThreadMessage(nil), a.m.thread.Messages[:idx+1]...)
	kept[idx].Text = newPrompt
	kept[idx].ScopeSummary = scopeSummary
	kept[idx].ScopeBookIDs = append([]string(nil), scopeBookIDs...)
	kept[idx].CreatedAt = views.NowStamp()
	if err := a.saveThreadState(targetSvc.Lib.Root, a.m.thread.ThreadID, a.m.thread.Title, bookIDs, kept); err != nil {
		a.m.status = "保存对话失败：" + err.Error()
		a.m.toasts.Show("保存对话失败", err.Error(), v.ToastError)
		return
	}
	a.m.thread.Messages = kept
	history := buildAgentHistory(kept[:idx])
	a.m.thread.RequestTurnJump(countUserTurns(kept) - 1)
	a.launchThreadTurn(newPrompt, history, a.m.thread.OutputMode, a.m.thread.SelectedModel, bookIDs, scope, scopeSummary, scopeBookIDs)
}

func (a *App) deleteThreadTurn(msgID string) {
	if a.m.thread.Busy || a.m.thread.ThreadID == "" || msgID == "" {
		return
	}
	msgs := a.m.thread.Messages
	idx := -1
	for i, m := range msgs {
		if m.ID == msgID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	end := idx + 1
	if msgs[idx].Role == "user" && end < len(msgs) && msgs[end].Role == "assistant" {
		end++
	}
	next := make([]views.ThreadMessage, 0, len(msgs)-(end-idx))
	next = append(next, msgs[:idx]...)
	next = append(next, msgs[end:]...)
	root := ""
	if a.svc != nil && a.svc.Lib != nil {
		root = a.svc.Lib.Root
	}
	bookIDs := []string(nil)
	if strings.TrimSpace(a.m.thread.SelectedBookID) != "" {
		bookIDs = []string{strings.TrimSpace(a.m.thread.SelectedBookID)}
	}
	if err := a.saveThreadState(root, a.m.thread.ThreadID, a.m.thread.Title, bookIDs, next); err != nil {
		a.m.toasts.Show("删除消息失败", err.Error(), v.ToastError)
		return
	}
	a.m.thread.Messages = next
	a.saveThreadSnapshot()
	a.m.toasts.Show("已删除该轮对话", "", v.ToastInfo)
}

func (a *App) appendThreadMessage(root, threadID string, msg views.ThreadMessage) ([]views.ThreadMessage, error) {
	for i := range a.m.workspace.Threads {
		if a.m.workspace.Threads[i].ID != threadID {
			continue
		}
		th := a.m.workspace.Threads[i]
		msgs := append(append([]views.ThreadMessage(nil), th.Messages...), msg)
		th.Messages = msgs
		th.UpdatedAt = views.NowStamp()
		if root != "" {
			if err := views.SaveThread(root, &th); err != nil {
				return nil, err
			}
		}
		a.m.workspace.Threads[i] = th
		views.SortThreads(a.m.workspace.Threads)
		return msgs, nil
	}
	return nil, fmt.Errorf("未找到对话：%s", threadID)
}

func (a *App) openRenameThreadModal(threadID string) {
	th, _, ok := a.findThread(threadID)
	if !ok {
		return
	}
	a.m.renameThreadID = threadID
	a.m.renameThreadInput = orDefaultStr(th.Title, "新对话")
	a.m.renameThreadOpen = true
}

func (a *App) openDeleteThreadModal(threadID string) {
	th, _, ok := a.findThread(threadID)
	if !ok {
		return
	}
	a.m.deleteThreadID = threadID
	a.m.deleteThreadTitle = orDefaultStr(th.Title, "新对话")
	a.m.deleteThreadOpen = true
}

func (a *App) renameThread(threadID, newTitle string) {
	title := strings.TrimSpace(newTitle)
	if title == "" {
		return
	}
	th, idx, ok := a.findThread(threadID)
	if !ok {
		return
	}
	th.Title = title
	th.UpdatedAt = views.NowStamp()
	if a.svc != nil && a.svc.Lib != nil {
		if err := views.SaveThread(a.svc.Lib.Root, &th); err != nil {
			a.m.status = "重命名对话失败：" + err.Error()
			a.m.toasts.Show("重命名失败", err.Error(), v.ToastError)
			return
		}
	}
	a.m.workspace.Threads[idx] = th
	views.SortThreads(a.m.workspace.Threads)
	a.applyThreadState(threadID, func(st *views.ThreadViewState) {
		st.Title = title
	})
	a.rebuildPaletteResults()
	a.m.status = "已重命名对话：" + title
	a.m.toasts.Show("已重命名对话", views.TruncateLabel(title, 24), v.ToastSuccess)
}

func (a *App) toggleThreadPinned(threadID string) {
	th, idx, ok := a.findThread(threadID)
	if !ok {
		return
	}
	th.Pinned = !th.Pinned
	if th.Pinned {
		th.Archived = false
	}
	th.UpdatedAt = views.NowStamp()
	if a.svc != nil && a.svc.Lib != nil {
		if err := views.SaveThread(a.svc.Lib.Root, &th); err != nil {
			a.m.status = "更新置顶状态失败：" + err.Error()
			a.m.toasts.Show("操作失败", err.Error(), v.ToastError)
			return
		}
	}
	a.m.workspace.Threads[idx] = th
	views.SortThreads(a.m.workspace.Threads)
	a.applyThreadState(threadID, func(st *views.ThreadViewState) {
		st.Pinned = th.Pinned
		st.Archived = th.Archived
	})
	a.rebuildPaletteResults()
	if th.Pinned {
		a.m.toasts.Show("已置顶对话", views.TruncateLabel(th.Title, 24), v.ToastInfo)
	} else {
		a.m.toasts.Show("已取消置顶", views.TruncateLabel(th.Title, 24), v.ToastInfo)
	}
}

func (a *App) toggleThreadArchived(threadID string) {
	th, idx, ok := a.findThread(threadID)
	if !ok {
		return
	}
	th.Archived = !th.Archived
	if th.Archived {
		th.Pinned = false
	}
	th.UpdatedAt = views.NowStamp()
	if a.svc != nil && a.svc.Lib != nil {
		if err := views.SaveThread(a.svc.Lib.Root, &th); err != nil {
			a.m.status = "更新归档状态失败：" + err.Error()
			a.m.toasts.Show("操作失败", err.Error(), v.ToastError)
			return
		}
	}
	a.m.workspace.Threads[idx] = th
	views.SortThreads(a.m.workspace.Threads)
	a.applyThreadState(threadID, func(st *views.ThreadViewState) {
		st.Archived = th.Archived
		st.Pinned = th.Pinned
	})
	a.rebuildPaletteResults()
	if th.Archived {
		a.m.toasts.Show("已归档对话", views.TruncateLabel(th.Title, 24), v.ToastInfo)
	} else {
		a.m.toasts.Show("已取消归档", views.TruncateLabel(th.Title, 24), v.ToastInfo)
	}
}

func (a *App) deleteThread(threadID string) {
	th, idx, ok := a.findThread(threadID)
	if !ok {
		return
	}
	a.stopThreadQuery(threadID)
	if a.svc != nil && a.svc.Lib != nil {
		if err := views.DeleteThread(a.svc.Lib.Root, threadID); err != nil {
			a.m.status = "删除对话失败：" + err.Error()
			a.m.toasts.Show("删除失败", err.Error(), v.ToastError)
			return
		}
	}
	a.m.workspace.Threads = append(a.m.workspace.Threads[:idx], a.m.workspace.Threads[idx+1:]...)
	tabKey := "thread:" + threadID
	delete(a.m.threadTabs, tabKey)

	if a.m.threadMenuID == threadID {
		a.m.threadMenuID = ""
		a.m.threadMenuOpen = false
	}

	wasActive := a.m.thread.ThreadID == threadID
	if wasActive {
		a.m.thread.ThreadID = ""
		a.m.thread.Title = "新对话"
		a.m.thread.Messages = nil
		a.m.thread.Pinned = false
		a.m.thread.Archived = false
		a.m.thread.Busy = false
		a.m.thread.BusyNote = ""
		a.m.thread.StreamingText = ""
		a.m.thread.StreamingModel = ""
		a.m.thread.StreamingTrace = nil
		a.m.thread.StreamingActiveTool = ""
		a.m.thread.OutOfScopeHints = nil
		a.m.thread.SelectedEvidence = nil
		a.m.thread.Scope = model.Scope{}
		a.m.thread.ScopeShelfIDs = nil
		a.m.thread.Preflight = nil
		a.m.thread.QueryRefStatus = map[string]string{}
	}

	// Ensure at least one non-deleted tab remains open if closing the active thread tab.
	filteredTabs := make([]string, 0, len(a.m.openTabs))
	for _, t := range a.m.openTabs {
		if t == tabKey || t == "thread" {
			continue
		}
		filteredTabs = append(filteredTabs, t)
	}
	if len(filteredTabs) == 0 {
		filteredTabs = []string{"library"}
	}
	a.m.openTabs = filteredTabs
	if wasActive && a.m.active == "thread" {
		a.setActiveTabInternal("library", false)
	}
	a.rebuildPaletteResults()
	a.m.status = "已删除对话：" + orDefaultStr(th.Title, threadID)
	a.m.toasts.Show("已删除对话", views.TruncateLabel(orDefaultStr(th.Title, threadID), 24), v.ToastSuccess)
}

func (a *App) anchorLookupForExport() views.AnchorLookupFunc {
	return func(id string) (string, string, string, bool) {
		if a.svc == nil || a.svc.Meta == nil {
			return "", "", "", false
		}
		ctx := context.Background()
		anc, err := a.svc.Meta.GetAnchor(ctx, id)
		if err != nil || anc == nil {
			return "", "", "", false
		}
		var bookTitle, secPath string
		if bk, bErr := a.svc.Meta.GetBook(ctx, anc.BookID); bErr == nil && bk != nil {
			bookTitle = bk.Title
		}
		if anc.SectionID != "" {
			if sec, sErr := a.svc.Meta.GetSection(ctx, anc.SectionID); sErr == nil && sec != nil {
				secPath = strings.Join(sec.HeadingPath, " / ")
			}
		}
		return bookTitle, secPath, anc.Exact, true
	}
}

func (a *App) copyThreadMessage(msg views.ThreadMessage) {
	text := views.FormatMessageMarkdownWithCitations(msg, a.anchorLookupForExport())
	if strings.TrimSpace(text) == "" {
		return
	}
	if a.page != nil {
		if cb := a.page.Clipboard(); cb != nil {
			_ = cb.SetClipboardText(text)
		}
	}
	a.m.status = "已复制回答（含原典引文）"
	a.m.toasts.Show("已复制回答", "含原典引文脚注", v.ToastSuccess)
}

func safeThreadFileName(th views.Thread) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(th.Title) {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' || unicode.IsControl(r):
			b.WriteRune('_')
		case unicode.IsSpace(r):
			b.WriteRune('-')
		default:
			b.WriteRune(r)
		}
	}
	base := strings.Trim(b.String(), "-_.")
	if rs := []rune(base); len(rs) > 40 {
		base = string(rs[:40])
	}
	if base == "" {
		return th.ID
	}
	return base + "-" + th.ID
}

func (a *App) exportThread(threadID string) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.toasts.Show("导出失败", "未打开书库", v.ToastError)
		return
	}
	th, _, ok := a.findThread(threadID)
	if !ok {
		a.m.toasts.Show("导出失败", "未找到对话", v.ToastError)
		return
	}
	outName := safeThreadFileName(th) + ".md"
	outPath := filepath.Join(a.svc.Lib.Root, "export", "threads", outName)
	if err := views.ExportThreadFile(th, outPath, a.anchorLookupForExport()); err != nil {
		a.m.status = "导出对话失败：" + err.Error()
		a.m.toasts.Show("导出失败", err.Error(), v.ToastError)
		return
	}
	a.m.lastExportPath = outPath
	a.m.status = "已导出对话：" + outPath
	a.m.toasts.Show("已导出对话 Markdown", outName, v.ToastSuccess)
}

func buildAgentHistory(messages []views.ThreadMessage) []agent.HistoryTurn {
	history := make([]agent.HistoryTurn, 0, len(messages))
	for _, m := range messages {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		if m.Role == "assistant" && (m.Failed || strings.HasPrefix(strings.TrimSpace(m.Text), "检索或模型调用失败：")) {
			continue
		}
		history = append(history, agent.HistoryTurn{Role: m.Role, Content: m.Text})
	}
	return history
}

func (a *App) startNewThread() bool {
	a.saveCurrentDocSnapshot()
	root := ""
	if a.svc != nil && a.svc.Lib != nil {
		root = a.svc.Lib.Root
	}
	th := views.Thread{
		ID:        workspace.NewID("thr"),
		Title:     "新对话",
		Messages:  []views.ThreadMessage{},
		UpdatedAt: views.NowStamp(),
	}
	if root != "" {
		if err := views.SaveThread(root, &th); err != nil {
			a.m.status = "保存对话失败：" + err.Error()
			a.m.toasts.Show("保存对话失败", err.Error(), v.ToastError)
			return false
		}
	}
	a.m.workspace.Threads = append([]views.Thread{th}, a.m.workspace.Threads...)
	views.SortThreads(a.m.workspace.Threads)
	a.m.thread.ThreadID = th.ID
	a.m.thread.Title = th.Title
	a.m.thread.Pinned = false
	a.m.thread.Archived = false
	a.m.thread.BookNames = nil
	a.m.thread.SelectedBookID = ""
	a.m.thread.Messages = nil
	a.m.thread.Busy = false
	a.m.thread.BusyNote = ""
	a.m.thread.StreamingText = ""
	a.m.thread.StreamingModel = ""
	a.m.thread.StreamingTrace = nil
	a.m.thread.StreamingActiveTool = ""
	a.m.thread.TraceExpanded = map[string]bool{}
	a.m.thread.OutOfScopeHints = nil
	a.m.thread.SelectedEvidence = nil
	a.m.thread.Scope = model.Scope{}
	a.m.thread.ScopeShelfIDs = nil
	a.m.thread.ScopeOpen = false
	a.m.thread.Preflight = nil
	a.m.thread.QueryRefStatus = map[string]string{}
	a.m.thread.OutputMode = "chat"
	a.saveThreadSnapshot()
	a.activateTab("thread")
	return true
}

func (a *App) startNewThreadForBook(bookID string) {
	if !a.startNewThread() {
		return
	}
	a.m.thread.SelectedBookID = bookID
	for _, b := range a.m.library.Books {
		if b.ID != bookID {
			continue
		}
		title := "关于" + views.FormatBookTitle(views.TruncateLabel(b.Title, 18))
		a.m.thread.Title = title
		a.m.thread.BookNames = []string{b.Title}
		for i := range a.m.workspace.Threads {
			if a.m.workspace.Threads[i].ID != a.m.thread.ThreadID {
				continue
			}
			th := a.m.workspace.Threads[i]
			th.BookIDs = []string{bookID}
			th.Title = title
			if a.svc != nil && a.svc.Lib != nil {
				if err := views.SaveThread(a.svc.Lib.Root, &th); err != nil {
					a.m.status = "保存对话失败：" + err.Error()
					a.m.toasts.Show("保存对话失败", err.Error(), v.ToastError)
					a.m.thread.Title = "新对话"
					a.m.thread.BookNames = nil
					return
				}
			}
			a.m.workspace.Threads[i] = th
			break
		}
		break
	}
	a.saveThreadSnapshot()
}

func (a *App) sendThreadQueryAsync(prompt, outputMode, modelName, bookID string) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" || a.m.thread.Busy {
		return
	}
	if a.m.thread.ThreadID == "" {
		if !a.startNewThread() {
			return
		}
	}
	targetSvc := a.svc
	if targetSvc == nil || targetSvc.Lib == nil {
		a.m.toasts.Show("无法发送", "未打开书库", v.ToastError)
		return
	}
	if a.engine == nil {
		a.m.thread.Busy = false
		a.m.toasts.Show("无法发送", "检索引擎未就绪", v.ToastError)
		return
	}
	bookIDs := []string(nil)
	if strings.TrimSpace(bookID) != "" {
		bookIDs = []string{strings.TrimSpace(bookID)}
	}
	scope, scopeSummary, scopeBookIDs := a.threadQueryScope(bookIDs)
	userMsg := views.ThreadMessage{
		ID:           workspace.NewID("msg"),
		Role:         "user",
		Text:         prompt,
		ScopeSummary: scopeSummary,
		ScopeBookIDs: append([]string(nil), scopeBookIDs...),
		CreatedAt:    views.NowStamp(),
	}
	prevMessages := a.m.thread.Messages
	history := buildAgentHistory(prevMessages)
	title := a.m.thread.Title
	if title == "新对话" {
		title = views.TruncateLabel(prompt, 22)
	}
	newMessages := append(append([]views.ThreadMessage(nil), prevMessages...), userMsg)
	if err := a.saveThreadState(targetSvc.Lib.Root, a.m.thread.ThreadID, title, bookIDs, newMessages); err != nil {
		a.m.status = "保存对话失败：" + err.Error()
		a.m.toasts.Show("保存对话失败", err.Error(), v.ToastError)
		return
	}
	a.m.thread.Title = title
	a.m.thread.Messages = newMessages
	a.m.thread.Input = ""
	a.m.thread.RequestTurnJump(countUserTurns(newMessages) - 1)
	a.launchThreadTurn(prompt, history, outputMode, modelName, bookIDs, scope, scopeSummary, scopeBookIDs)
}

func (a *App) regenerateLastThreadTurn() {
	if a.m.thread.Busy || a.m.thread.ThreadID == "" || len(a.m.thread.Messages) == 0 {
		return
	}
	targetSvc := a.svc
	if targetSvc == nil || targetSvc.Lib == nil {
		a.m.toasts.Show("无法重试", "未打开书库", v.ToastError)
		return
	}
	if a.engine == nil {
		a.m.toasts.Show("无法重试", "检索引擎未就绪", v.ToastError)
		return
	}
	lastUserIdx := -1
	for i := len(a.m.thread.Messages) - 1; i >= 0; i-- {
		if a.m.thread.Messages[i].Role == "user" {
			lastUserIdx = i
			break
		}
	}
	if lastUserIdx < 0 {
		return
	}
	userMsg := a.m.thread.Messages[lastUserIdx]
	kept := append([]views.ThreadMessage(nil), a.m.thread.Messages[:lastUserIdx+1]...)
	bookIDs := []string(nil)
	if strings.TrimSpace(a.m.thread.SelectedBookID) != "" {
		bookIDs = []string{strings.TrimSpace(a.m.thread.SelectedBookID)}
	}
	scope, scopeSummary, scopeBookIDs := a.threadQueryScope(bookIDs)
	if err := a.saveThreadState(targetSvc.Lib.Root, a.m.thread.ThreadID, a.m.thread.Title, bookIDs, kept); err != nil {
		a.m.status = "保存对话失败：" + err.Error()
		a.m.toasts.Show("保存对话失败", err.Error(), v.ToastError)
		return
	}
	a.m.thread.Messages = kept
	history := buildAgentHistory(kept[:lastUserIdx])
	a.m.thread.RequestTurnJump(countUserTurns(kept) - 1)
	a.launchThreadTurn(userMsg.Text, history, a.m.thread.OutputMode, a.m.thread.SelectedModel, bookIDs, scope, scopeSummary, scopeBookIDs)
}

func (a *App) launchThreadTurn(prompt string, history []agent.HistoryTurn, outputMode, modelName string, bookIDs []string, scope model.Scope, scopeSummary string, scopeBookIDs []string) {
	targetSvc := a.svc
	targetEngine := a.engine
	if targetSvc == nil || targetSvc.Lib == nil || targetEngine == nil {
		return
	}
	targetRoot := targetSvc.Lib.Root
	targetThreadID := a.m.thread.ThreadID
	selectedEvidence := append([]views.QueryRef(nil), a.m.thread.SelectedEvidence...)
	usedModel := strings.TrimSpace(modelName)
	if usedModel == "" {
		usedModel = targetSvc.Lib.Config.LLM.StrongModel
	}
	hasOutput := outputMode == "md" || outputMode == "ppt" || outputMode == "outline"

	a.m.thread.OutOfScopeHints = nil
	a.m.thread.StreamingText = ""
	a.m.thread.StreamingModel = usedModel
	a.m.thread.StreamingTrace = nil
	a.m.thread.StreamingActiveTool = ""
	a.m.thread.Busy = true
	a.m.thread.BusyNote = "正在启动原典研判..."
	a.saveThreadSnapshot()

	ctx, _, gen, done := a.beginBackground()
	go func() {
		defer done()
		turnCtx, turnCancel := context.WithCancel(ctx)
		a.mu.Lock()
		if a.threadCancels == nil {
			a.threadCancels = map[string]context.CancelFunc{}
		}
		a.threadCancels[targetThreadID] = turnCancel
		a.mu.Unlock()
		defer func() {
			turnCancel()
			a.mu.Lock()
			delete(a.threadCancels, targetThreadID)
			a.mu.Unlock()
		}()

		var streamMu sync.Mutex
		var streamBuf strings.Builder
		var traceBuf []views.AgentTraceStep

		if outputMode == "syntopical" {
			a.runThreadSyntopicalTurn(turnCtx, gen, targetEngine, targetRoot, targetThreadID, prompt, bookIDs, scope, scopeSummary, scopeBookIDs)
			return
		}
		var lastFlush time.Time
		var flushTimer *time.Timer
		var flushScheduled bool
		var streamSeq uint64
		var appliedSeq uint64

		flushDelta := func() {
			streamMu.Lock()
			txt := streamBuf.String()
			seq := streamSeq
			lastFlush = time.Now()
			flushScheduled = false
			streamMu.Unlock()
			a.post(func() {
				if a.libGenNow() != gen {
					return
				}
				if seq < appliedSeq {
					return
				}
				appliedSeq = seq
				a.applyThreadState(targetThreadID, func(st *views.ThreadViewState) {
					if st.Busy {
						st.StreamingText = txt
					}
				})
			})
		}

		maxSteps, maxToolCalls, maxEvidenceRunes := threadDepthBudgets(a.m.thread.Depth)
		runner := agent.NewRunner(targetSvc.Lib, targetSvc.Meta, targetEngine.Lexical, targetEngine.Provider, targetEngine)
		res, err := runner.Run(turnCtx, agent.RunRequest{
			Question:         prompt,
			History:          history,
			BookIDs:          bookIDs,
			Scope:            scope,
			SelectedEvidence: selectedEvidence,
			Model:            modelName,
			MaxSteps:         maxSteps,
			MaxToolCalls:     maxToolCalls,
			MaxEvidenceRunes: maxEvidenceRunes,
			OnEvent: func(ev agent.Event) {
				switch ev.Kind {
				case agent.EventToolStart:
					toolName := ev.Tool
					a.post(func() {
						if a.libGenNow() != gen {
							return
						}
						a.applyThreadState(targetThreadID, func(st *views.ThreadViewState) {
							if st.Busy {
								st.StreamingActiveTool = toolName
								st.BusyNote = "正在" + toolName + "..."
							}
						})
					})
				case agent.EventToolEnd:
					streamMu.Lock()
					traceBuf = append(traceBuf, views.AgentTraceStep{
						Tool:    ev.Tool,
						Summary: ev.Summary,
						Error:   ev.Error,
					})
					snap := append([]views.AgentTraceStep(nil), traceBuf...)
					streamMu.Unlock()
					a.post(func() {
						if a.libGenNow() != gen {
							return
						}
						a.applyThreadState(targetThreadID, func(st *views.ThreadViewState) {
							if st.Busy {
								st.StreamingActiveTool = ""
								st.StreamingTrace = snap
							}
						})
					})
				case agent.EventTextDelta:
					streamMu.Lock()
					streamBuf.WriteString(ev.Delta)
					if time.Since(lastFlush) >= 40*time.Millisecond {
						if flushTimer != nil {
							flushTimer.Stop()
							flushScheduled = false
						}
						txt := streamBuf.String()
						seq := streamSeq
						lastFlush = time.Now()
						streamMu.Unlock()
						a.post(func() {
							if a.libGenNow() != gen {
								return
							}
							if seq < appliedSeq {
								return
							}
							appliedSeq = seq
							a.applyThreadState(targetThreadID, func(st *views.ThreadViewState) {
								if st.Busy {
									st.StreamingText = txt
								}
							})
						})
					} else if !flushScheduled {
						flushScheduled = true
						flushTimer = time.AfterFunc(40*time.Millisecond, flushDelta)
						streamMu.Unlock()
					} else {
						streamMu.Unlock()
					}
				case agent.EventTextReset:
					streamMu.Lock()
					if flushTimer != nil {
						flushTimer.Stop()
						flushScheduled = false
					}
					streamSeq++
					seq := streamSeq
					streamBuf.Reset()
					streamBuf.WriteString(ev.Text)
					txt := ev.Text
					lastFlush = time.Now()
					streamMu.Unlock()
					a.post(func() {
						if a.libGenNow() != gen {
							return
						}
						if seq < appliedSeq {
							return
						}
						appliedSeq = seq
						a.applyThreadState(targetThreadID, func(st *views.ThreadViewState) {
							if st.Busy {
								st.StreamingText = txt
							}
						})
					})
				}
			},
		})

		streamMu.Lock()
		if flushTimer != nil {
			flushTimer.Stop()
			flushScheduled = false
		}
		streamSeq++
		partialText := strings.TrimSpace(streamBuf.String())
		traceSnap := append([]views.AgentTraceStep(nil), traceBuf...)
		streamMu.Unlock()

		var generated *workspace.OutputDoc
		var genErr error
		if err == nil && res != nil && hasOutput {
			if turnCtx.Err() != nil {
				genErr = turnCtx.Err()
			} else {
				generated, genErr = targetEngine.GenerateStructuredOutput(turnCtx, pipeline.StructuredOutputOptions{
					Question:         prompt,
					Answer:           res.Answer,
					Kind:             outputMode,
					BookIDs:          bookIDs,
					Scope:            scope,
					CitedAnchorIDs:   res.CitedAnchorIDs,
					SelectedEvidence: res.QueryRefs,
					Model:            modelName,
				})
			}
		}
		a.post(func() {
			if a.libGenNow() != gen {
				return
			}
			if !a.threadExists(targetThreadID) {
				return
			}
			a.applyThreadState(targetThreadID, func(st *views.ThreadViewState) {
				st.Busy = false
				st.BusyNote = ""
				st.StreamingText = ""
				st.StreamingModel = ""
				st.StreamingTrace = nil
				st.StreamingActiveTool = ""
			})

			if errors.Is(err, context.Canceled) {
				a.m.status = "已停止生成"
				if partialText != "" {
					sanitized := pipeline.QuarantineInvalidAnchors(anchor.NormalizeCitationTags(partialText), map[string]bool{})
					sanitized = pipeline.QuarantineInvalidQRefs(sanitized, map[string]workspace.QueryRef{})
					assistant := views.ThreadMessage{
						ID:            workspace.NewID("msg"),
						Role:          "assistant",
						Text:          sanitized + "\n\n（已停止生成）",
						Model:         usedModel,
						PartialReason: "生成已手动停止，内容未完成原典引文核验",
						ScopeSummary:  scopeSummary,
						ScopeBookIDs:  append([]string(nil), scopeBookIDs...),
						Trace:         traceSnap,
						CreatedAt:     views.NowStamp(),
					}
					if msgs, aErr := a.appendThreadMessage(targetRoot, targetThreadID, assistant); aErr == nil {
						a.applyThreadState(targetThreadID, func(st *views.ThreadViewState) {
							st.Messages = append([]views.ThreadMessage(nil), msgs...)
						})
					}
				}
				return
			}

			assistant := views.ThreadMessage{
				ID:           workspace.NewID("msg"),
				Role:         "assistant",
				Model:        usedModel,
				ScopeSummary: scopeSummary,
				ScopeBookIDs: append([]string(nil), scopeBookIDs...),
				CreatedAt:    views.NowStamp(),
			}
			if err != nil {
				assistant.Failed = true
				assistant.Text = "检索或模型调用失败：" + err.Error()
			} else if res == nil {
				assistant.Failed = true
				a.m.status = "检索失败：空结果"
				a.m.toasts.Show("检索失败", "模型返回了空结果", v.ToastError)
				assistant.Text = "检索或模型调用失败：空结果"
			} else {
				var cites []string
				for _, cid := range res.CitedAnchorIDs {
					if cid != "" {
						cites = append(cites, cid)
					}
				}
				if strings.TrimSpace(res.Model) != "" {
					assistant.Model = res.Model
				}
				assistant.Text = res.Answer
				assistant.Cites = cites
				assistant.QueryRefs = append([]views.QueryRef(nil), res.QueryRefs...)
				assistant.Trace = append([]views.AgentTraceStep(nil), res.Trace...)
				assistant.PartialReason = res.PartialReason
				assistant.SpentUSD = res.SpentUSD
				if a.m.thread.ThreadID == targetThreadID {
					a.m.thread.OutOfScopeHints = append([]string(nil), res.OutOfScopeHints...)
				}
				if hasOutput {
					if genErr != nil {
						a.m.status = "生成结构化产出失败：" + genErr.Error()
						a.m.toasts.Show("生成产出失败", genErr.Error(), v.ToastError)
					} else if generated != nil {
						doc := *generated
						now := views.NowStamp()
						doc.ThreadID = targetThreadID
						doc.CreatedAt = now
						doc.UpdatedAt = now
						if strings.TrimSpace(doc.Title) == "" {
							doc.Title = views.TruncateLabel(prompt, 30)
						}
						outID := doc.ID
						if sErr := views.SaveOutput(targetRoot, &doc); sErr != nil {
							a.m.status = "保存产出失败：" + sErr.Error()
							a.m.toasts.Show("保存产出失败", sErr.Error(), v.ToastError)
						} else {
							a.m.workspace.Outputs = append([]views.OutputDoc{doc}, a.m.workspace.Outputs...)
							a.m.outputs.Items = a.m.workspace.Outputs
							a.m.outputs.SelectedID = outID
							assistant.OutputID = outID
							a.verifyOutputByID(outID)
						}
					}
				}
			}
			msgs, aErr := a.appendThreadMessage(targetRoot, targetThreadID, assistant)
			if aErr != nil {
				a.m.status = "保存对话失败：" + aErr.Error()
				a.m.toasts.Show("保存对话失败", aErr.Error(), v.ToastError)
			} else {
				a.applyThreadState(targetThreadID, func(st *views.ThreadViewState) {
					st.Messages = append([]views.ThreadMessage(nil), msgs...)
				})
			}
			a.rebuildPaletteResults()
		})
	}()
}

func countUserTurns(msgs []views.ThreadMessage) int {
	n := 0
	for _, m := range msgs {
		if m.Role == "user" {
			n++
		}
	}
	return n
}

func (a *App) saveMessageToWiki(msg views.ThreadMessage) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.toasts.Show("保存失败", "未打开书库", v.ToastError)
		return
	}
	title := views.TruncateLabel(a.m.thread.Title, 28)
	var page *model.WikiPage
	var err error
	if len(msg.QueryRefs) > 0 {
		page, err = a.svc.PromoteQueryRefsAndSaveNote(context.Background(), a.m.thread.ThreadID, msg.ID, title, msg.Text, msg.QueryRefs)
	} else {
		page, err = a.svc.SaveThreadNoteToWiki(context.Background(), a.m.thread.ThreadID, msg.ID, title, msg.Text)
	}
	if err != nil {
		a.m.toasts.Show("保存失败", err.Error(), v.ToastError)
		return
	}
	a.loadWikiDirectory()
	a.rebuildPaletteResults()
	if page != nil && strings.TrimSpace(page.Frontmatter.Title) != "" {
		title = page.Frontmatter.Title
	}
	a.m.toasts.Show("已沉淀为 Wiki", title, v.ToastSuccess)
}

func (a *App) exportOutputDoc(doc views.OutputDoc) {
	a.exportOutputMarp(doc)
}

func exportCitationWarning(ver *views.OutputVerifyState) string {
	if ver == nil || !ver.Checked || ver.Valid || ver.Error != "" {
		return ""
	}
	bad := 0
	for _, it := range ver.Items {
		if strings.ToLower(strings.TrimSpace(it.Status)) != "active" {
			bad++
		}
	}
	if bad == 0 {
		return ""
	}
	return fmt.Sprintf("注意：含 %d 条待复核或失效引文，导出文件已生成，建议核对原典。", bad)
}

func (a *App) exportOutputMarp(doc views.OutputDoc) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	a.verifyOutputDoc(doc)
	outDir := filepath.Join(a.svc.Lib.Root, "export", "outputs")
	outPath := filepath.Join(outDir, doc.ID+".md")
	if err := views.ExportOutputFile(doc, outPath); err != nil {
		a.m.status = "导出幻灯片原稿失败：" + err.Error()
		a.m.outputs.ExportFeedback = &views.OutputExportFeedback{
			OutputID: doc.ID,
			Format:   "幻灯片原稿 (.md)",
			OK:       false,
			Error:    err.Error(),
		}
		a.m.toasts.Show("导出失败", err.Error(), v.ToastError)
		return
	}
	warn := exportCitationWarning(a.m.outputs.Verify)
	a.m.lastExportPath = outPath
	a.m.status = fmt.Sprintf("已导出幻灯片原稿：%s", outPath)
	a.m.outputs.ExportFeedback = &views.OutputExportFeedback{
		OutputID: doc.ID,
		Format:   "幻灯片原稿 (.md)",
		Path:     outPath,
		OK:       true,
		Warning:  warn,
	}
	a.m.toasts.Show("导出成功", views.TruncateLabel(outPath, 38), v.ToastSuccess)
}

func (a *App) exportOutputPPTX(doc views.OutputDoc) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	a.verifyOutputDoc(doc)
	outDir := filepath.Join(a.svc.Lib.Root, "export", "outputs")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		a.m.status = "导出 PPTX 失败：" + err.Error()
		a.m.outputs.ExportFeedback = &views.OutputExportFeedback{
			OutputID: doc.ID,
			Format:   ".pptx",
			OK:       false,
			Error:    err.Error(),
		}
		a.m.toasts.Show("导出失败", err.Error(), v.ToastError)
		return
	}
	outPath := filepath.Join(outDir, doc.ID+".pptx")
	if err := a.svc.ExportOutputPPTX(context.Background(), doc, outPath); err != nil {
		a.m.status = "导出 PPTX 失败：" + err.Error()
		a.m.outputs.ExportFeedback = &views.OutputExportFeedback{
			OutputID: doc.ID,
			Format:   ".pptx",
			OK:       false,
			Error:    err.Error(),
		}
		a.m.toasts.Show("导出失败", err.Error(), v.ToastError)
		return
	}
	warn := exportCitationWarning(a.m.outputs.Verify)
	a.m.lastExportPath = outPath
	a.m.status = fmt.Sprintf("已导出 .pptx：%s", outPath)
	a.m.outputs.ExportFeedback = &views.OutputExportFeedback{
		OutputID: doc.ID,
		Format:   ".pptx",
		Path:     outPath,
		OK:       true,
		Warning:  warn,
	}
	a.m.toasts.Show("已导出 PPTX", views.TruncateLabel(outPath, 38), v.ToastSuccess)
}

func threadDepthBudgets(depth string) (maxSteps, maxToolCalls, maxEvidenceRunes int) {
	switch strings.ToLower(strings.TrimSpace(depth)) {
	case "fast":
		return 3, 6, 12000
	case "deep":
		return 10, 20, 40000
	default:
		return 6, 12, 24000
	}
}

func (a *App) runBuildAsync(mode, budgetStr string, dryRun bool) {
	a.runBuildForBooksAsync(nil, mode, budgetStr, dryRun)
}

func (a *App) runBuildForBooksAsync(bookIDs []string, mode, budgetStr string, dryRun bool) {
	eng := a.engine
	if eng == nil || !a.m.onboarding.HasModels {
		a.m.library.OrganizeBusy = false
		msg := "请先在「设置 → AI 模型」配置对话模型后再进行 AI 整理。"
		a.m.library.OrganizeEstimate = msg
		a.m.health.BuildStage = msg
		a.m.toasts.Show("尚未配置 AI 模型", msg, v.ToastWarning)
		return
	}
	budget, _ := strconv.ParseFloat(strings.TrimSpace(budgetStr), 64)
	ctx, cancel, gen, done := a.beginBackground()
	if !dryRun {
		a.mu.Lock()
		a.buildCancel = cancel
		a.mu.Unlock()
		a.m.health.Building = true
		a.m.health.BuildProgress = 0.05
		a.m.health.BuildModeActive = views.NormalizeBuildMode(mode)
		a.m.health.BuildStartedAt = time.Now()
		a.m.health.BuildBookLabel = "全库"
		if len(bookIDs) == 1 {
			a.m.health.BuildBookLabel = views.TruncateLabel(bookIDs[0], 20)
			for _, bk := range a.m.library.Books {
				if bk.ID == bookIDs[0] && strings.TrimSpace(bk.Title) != "" {
					a.m.health.BuildBookLabel = views.TruncateLabel(bk.Title, 20)
					break
				}
			}
		} else if len(bookIDs) > 1 {
			a.m.health.BuildBookLabel = fmt.Sprintf("%d 本书", len(bookIDs))
		}
		a.m.health.BuildStage = "正在准备" + views.BuildModeLabel(mode) + "..."
		a.m.bookMindmap.Building = true
		a.m.bookMindmap.BuildProgress = a.m.health.BuildProgress
		a.m.bookMindmap.BuildStage = a.m.health.BuildStage
		if a.m.reader.Mindmap != nil {
			a.m.reader.Mindmap.Building = true
			a.m.reader.Mindmap.BuildProgress = a.m.health.BuildProgress
			a.m.reader.Mindmap.BuildStage = a.m.health.BuildStage
		}
		a.syncLibraryBuildMeta()
	} else {
		a.m.library.OrganizeBusy = true
	}
	go func() {
		defer func() {
			if !dryRun {
				a.mu.Lock()
				a.buildCancel = nil
				a.mu.Unlock()
			}
			done()
		}()
		res, err := eng.RunBuild(ctx, pipeline.BuildOptions{
			Mode:      mode,
			BudgetUSD: budget,
			DryRun:    dryRun,
			BookIDs:   append([]string(nil), bookIDs...),
			ProgressFn: func(stage string, doneN, total int, msg string) {
				if ctx.Err() != nil || dryRun {
					return
				}
				var frac float32 = 0.25
				if total > 0 {
					frac = float32(doneN) / float32(total)
				}
				a.post(func() {
					if a.libGenNow() != gen {
						return
					}
					a.m.health.BuildProgress = frac
					a.m.health.BuildStage = fmt.Sprintf("%s (%d/%d) %s", stage, doneN, total, msg)
					a.m.bookMindmap.BuildProgress = frac
					a.m.bookMindmap.BuildStage = a.m.health.BuildStage
					if a.m.reader.Mindmap != nil {
						a.m.reader.Mindmap.BuildProgress = frac
						a.m.reader.Mindmap.BuildStage = a.m.health.BuildStage
					}
					a.syncLibraryBuildMeta()
				})
			},
		})
		canceled := ctx.Err() != nil
		a.post(func() {
			if a.libGenNow() != gen {
				return
			}
			if dryRun {
				a.m.library.OrganizeBusy = false
				if err != nil {
					msg := "预估费用失败：" + err.Error()
					a.m.library.OrganizeEstimate = msg
					a.m.health.BuildStage = msg
					a.m.toasts.Show("预估失败", err.Error(), v.ToastError)
					return
				}
				if res != nil && res.DryRun != nil {
					msg := fmt.Sprintf("预计整理 %d 本书（%d 个章节），预估费用约 $%.4f", res.DryRun.Books, res.DryRun.SectionsSelected, res.DryRun.EstimatedUSD)
					a.m.library.OrganizeEstimate = msg
					a.m.health.BuildSummary = msg
					a.m.health.BuildStage = msg
					a.m.toasts.Show("费用预估完成", msg, v.ToastInfo)
					return
				}
				a.m.library.OrganizeEstimate = "暂无需要整理的章节。"
				a.m.health.BuildStage = a.m.library.OrganizeEstimate
				return
			}
			a.m.health.Building = false
			a.m.health.BuildProgress = 1
			a.m.bookMindmap.Building = false
			a.m.bookMindmap.BuildProgress = 1
			if a.m.reader.Mindmap != nil {
				a.m.reader.Mindmap.Building = false
				a.m.reader.Mindmap.BuildProgress = 1
			}
			a.syncLibraryBuildMeta()
			if err != nil {
				if canceled {
					a.m.health.BuildStage = "已暂停（已完成进度已自动保存）"
					a.m.bookMindmap.BuildStage = a.m.health.BuildStage
					a.syncLibraryBuildMeta()
					return
				}
				a.m.health.BuildStage = "整理失败：" + err.Error()
				a.m.bookMindmap.BuildStage = a.m.health.BuildStage
				a.syncLibraryBuildMeta()
				a.m.toasts.Show("整理失败", err.Error(), v.ToastError)
				return
			}
			a.m.health.BuildSummary = fmt.Sprintf("整理完成：生成 %d 篇 Wiki，提取 %d 个概念", res.PagesWritten, res.ConceptsCount)
			a.m.health.BuildStage = a.m.health.BuildSummary
			a.m.library.OrganizeModalOpen = false
			a.m.library.OrganizeBannerDismissed = false
			a.refreshAll()
			if a.m.reader.BookID != "" {
				a.loadBookMindmapState(a.m.reader.BookID)
				a.loadBookNotesState(a.m.reader.BookID)
			}
			a.m.toasts.Show("AI 整理完成", a.m.health.BuildSummary, v.ToastSuccess)
		})
	}()
}

func (a *App) drawBackgroundBuildBar(tok views.Tokens) {
	elapsed := ""
	if !a.m.health.BuildStartedAt.IsZero() {
		d := time.Since(a.m.health.BuildStartedAt).Round(time.Second)
		elapsed = fmt.Sprintf("%02d:%02d", int(d.Minutes()), int(d.Seconds())%60)
	}
	modeLbl := views.BuildModeLabel(a.m.health.BuildModeActive)
	v.Column().Background(tok.AccentSoft).Children(func() {
		v.Row().PadX(16).PadY(6).Gap(8).Items(v.Center).Children(func() {
			v.Icon(views.IconSparkles).Size(13, 13).Color(tok.AccentText)
			label := modeLbl + "中"
			if a.m.health.BuildBookLabel != "" {
				label += " · " + a.m.health.BuildBookLabel
			}
			v.Text(label).FontSize(11.5).Bold().Color(tok.AccentText)
			v.Text(views.TruncateLabel(orDefaultStr(a.m.health.BuildStage, "处理中..."), 40)).FontSize(11).Color(tok.TextMuted).Grow(1).Ellipsis()
			if elapsed != "" {
				v.Text(elapsed).FontSize(11).Mono().Color(tok.TextMuted)
			}
			v.Text("可正常阅读与搜索").FontSize(10.5).Color(tok.TextFaint)
			if v.Button("暂停").XSmall().Outline().Clicked() {
				a.cancelBuild()
			}
		})
		v.Progress(a.m.health.BuildProgress).FillWidth()
		v.Row().Height(1).FillWidth().Background(tok.Border)
	})
}

func (a *App) loadBookImpact(bookID string) {
	if a.engine == nil || strings.TrimSpace(bookID) == "" {
		return
	}
	rep, err := a.engine.ComputeBookImpact(context.Background(), bookID)
	if err != nil {
		a.m.toasts.Show("影响评估失败", err.Error(), v.ToastError)
		return
	}
	affected := make([]string, 0, len(rep.AffectedPages))
	for _, pg := range rep.AffectedPages {
		affected = append(affected, pg.Slug)
	}
	a.m.health.ActiveImpact = &views.HealthImpactSummary{
		BookID:               bookID,
		AffectedPages:        affected,
		AttributionDrifts:    len(rep.AttributionDrifts),
		GapCandidates:        len(rep.GapCandidates),
		CounterevidenceCount: len(rep.CounterevidenceCandidates),
	}
}

func (a *App) runThreadSyntopicalTurn(ctx context.Context, gen uint64, eng *pipeline.Engine, root, threadID, prompt string, bookIDs []string, scope model.Scope, scopeSummary string, scopeBookIDs []string) {
	rep, err := eng.SyntopicalMatrix(ctx, pipeline.SyntopicalOptions{
		Question: prompt,
		Scope:    scope,
		BookIDs:  bookIDs,
	})
	a.post(func() {
		if a.libGenNow() != gen {
			return
		}
		a.applyThreadState(threadID, func(st *views.ThreadViewState) {
			st.Busy = false
			st.BusyNote = ""
			st.StreamingText = ""
			st.StreamingActiveTool = ""
			if err != nil {
				errMsg := views.ThreadMessage{
					ID: workspace.NewID("msg"), Role: "assistant", Text: "跨书对比失败：" + err.Error(),
					Failed: true, CreatedAt: views.NowStamp(),
				}
				st.Messages = append(st.Messages, errMsg)
				return
			}
			bookTitles := map[string]string{}
			for _, bk := range a.m.library.Books {
				bookTitles[bk.ID] = bk.Title
			}
			mx := &views.ThreadSyntopicalMatrix{
				Question:       prompt,
				ScopeBookCount: len(rep.ScopeBooks),
			}
			var md strings.Builder
			fmt.Fprintf(&md, "已完成跨书主题对比（范围 %d 本书，临时比较标尺，不改书库词表）：\n\n", len(rep.ScopeBooks))
			for _, iss := range rep.Issues {
				vIss := views.ThreadSyntopicalIssue{Issue: iss.Issue, Terms: iss.Terms}
				fmt.Fprintf(&md, "### %s\n", iss.Issue)
				for _, cell := range iss.Cells {
					title := cell.WorkID
					if len(cell.BookIDs) > 0 && bookTitles[cell.BookIDs[0]] != "" {
						title = bookTitles[cell.BookIDs[0]]
					}
					vIss.Cells = append(vIss.Cells, views.ThreadSyntopicalCell{
						WorkID:    cell.WorkID,
						BookTitle: title,
						Status:    cell.Status,
						Label:     cell.Label,
						Reason:    cell.Reason,
						AnchorIDs: append([]string(nil), cell.AnchorIDs...),
					})
					fmt.Fprintf(&md, "- **%s**：%s\n", title, cell.Label)
				}
				md.WriteString("\n")
				mx.Issues = append(mx.Issues, vIss)
			}
			msgID := workspace.NewID("msg")
			if st.SyntopicalByMsg == nil {
				st.SyntopicalByMsg = map[string]*views.ThreadSyntopicalMatrix{}
			}
			st.SyntopicalByMsg[msgID] = mx
			asst := views.ThreadMessage{
				ID: msgID, Role: "assistant", Text: md.String(),
				ScopeSummary: scopeSummary, ScopeBookIDs: append([]string(nil), scopeBookIDs...),
				CreatedAt: views.NowStamp(),
			}
			st.Messages = append(st.Messages, asst)
			_ = a.saveThreadState(root, threadID, st.Title, bookIDs, st.Messages)
		})
	})
}

func (a *App) bookMindmapActions() views.BookMindmapActions {
	return views.BookMindmapActions{
		OnBackToLibrary: func() {
			a.activateTab("library")
		},
		OnOpenReader: func(bookID, sectionID string) {
			a.m.reader.BookSubView = "reader"
			a.openReaderAt(bookID, sectionID, "", "", true)
		},
		OnOpenWiki: func(slug string) {
			a.openWikiPage(slug, true)
		},
		OnInspectAnchor: func(anchorID string) {
			a.inspectAnchor(anchorID)
		},
		OnSelectNode: func(node model.MindmapNode) {
			// Selecting a node updates the mindmap's right-side detail drawer without hijacking navigation.
		},
		OnSelectCell: func(cell model.MatrixCell) {
			if len(cell.AnchorIDs) > 0 {
				a.inspectAnchor(cell.AnchorIDs[0])
			} else if cell.WikiSlug != "" {
				a.openWikiPage(cell.WikiSlug, true)
			}
		},
		OnRunDeepBuild: func(bookID string) {
			a.triggerBookDeepBuild(bookID)
		},
		OnCancelBuild: func() {
			a.cancelBuild()
		},
		OnAdoptLens: func(bookID, lens string) {
			a.saveBookLens(bookID, lens, nil)
		},
		OnExport: func(format string) {
			a.exportBookMindmap(format)
		},
	}
}

func (a *App) loadBookMindmapState(bookID string) {
	if a.svc == nil || a.svc.Meta == nil || a.svc.Lib == nil || strings.TrimSpace(bookID) == "" {
		return
	}
	ctx := context.Background()
	bk, err := a.svc.Meta.GetBook(ctx, bookID)
	if err != nil || bk == nil {
		return
	}
	cls := a.svc.Lib.Classification(bk.BookID, bk.Genre)
	st := views.BookMindmapViewState{
		BookID:            bk.BookID,
		BookTitle:         bk.Title,
		RevisionID:        bk.ActiveRevID,
		CurrentLens:       strings.ToLower(strings.TrimSpace(cls.PrimaryLens)),
		LensLabel:         views.ReadingLensLabel(cls.PrimaryLens),
		UnitsByID:         map[string]model.EvidenceUnit{},
		FallbackSummaries: map[string]string{},
		CollapsedNodes:    map[string]bool{},
		Building:          a.m.health.Building,
		BuildStage:        a.m.health.BuildStage,
		BuildProgress:     a.m.health.BuildProgress,
	}
	if xray, xErr := pipeline.LoadBookXRay(a.svc.Lib, bk.BookID, bk.ActiveRevID); xErr == nil && xray != nil {
		st.XRay = xray
		st.SuggestedLens = strings.ToLower(strings.TrimSpace(xray.SuggestedPrimaryLens))
	}
	if mm, mmErr := pipeline.LoadBookMindmap(a.svc.Lib, bk.BookID, bk.ActiveRevID); mmErr == nil && mm != nil {
		st.Mindmap = mm
		if st.CurrentLens == "" && mm.Lens != "" {
			st.LensLabel = views.ReadingLensLabel(mm.Lens)
		}
	}
	if mx, mxErr := pipeline.LoadBookMatrix(a.svc.Lib, bk.BookID, bk.ActiveRevID); mxErr == nil && mx != nil {
		st.Matrix = mx
	}
	if units, uErr := a.svc.Meta.ListUnitsByBook(ctx, bk.BookID); uErr == nil {
		for _, u := range units {
			st.UnitsByID[u.ID] = u
		}
	}
	if secs, sErr := a.svc.Meta.ListSections(ctx, bk.BookID, bk.ActiveRevID); sErr == nil {
		for i, s := range secs {
			st.FallbackChapters = append(st.FallbackChapters, views.ReaderChapter{
				SectionID: s.SectionID, Title: s.Title, Order: i,
			})
		}
	}
	if raw, rErr := os.ReadFile(a.svc.Lib.CardsPath(bk.BookID)); rErr == nil {
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var c model.SectionCard
			if json.Unmarshal([]byte(line), &c) == nil && c.SectionID != "" && c.Summary != "" {
				st.FallbackSummaries[c.SectionID] = c.Summary
			}
		}
	}
	if st.Mindmap != nil {
		st.SubMode = "mindmap"
		st.StatusNote = fmt.Sprintf("版本 %s · 节点 %d · 矩阵 %d 行 × %d 列", bk.ActiveRevID, lenOrZeroNodes(st.Mindmap), lenOrZeroRows(st.Matrix), lenOrZeroCols(st.Matrix))
	} else if st.Matrix != nil {
		st.SubMode = "matrix"
	} else if st.XRay != nil {
		st.SubMode = "xray"
		st.StatusNote = "已加载预读假设；尚未生成完整深读导图与矩阵。"
	} else {
		st.SubMode = "mindmap"
		st.ErrorMessage = "当前版本尚未生成单书导图与矩阵，可先浏览上方目录骨架与摘要。"
	}
	a.m.bookMindmap = st
	if a.m.reader.BookID == bk.BookID {
		cp := st
		a.m.reader.Mindmap = &cp
		a.m.reader.MindmapAct = a.bookMindmapActions()
	}
}

func (a *App) openBookMindmap(bookID string) {
	if a.svc == nil || a.svc.Meta == nil || a.svc.Lib == nil || strings.TrimSpace(bookID) == "" {
		return
	}
	if _, err := a.svc.Meta.GetBook(context.Background(), bookID); err != nil {
		a.m.toasts.Show("打开结构失败", "未找到书籍记录", v.ToastError)
		return
	}
	a.openReaderAt(bookID, "", "", "", true)
	a.m.reader.BookSubView = "structure"
	a.loadBookMindmapState(bookID)
	a.loadBookNotesState(bookID)
}

func lenOrZeroNodes(mm *model.BookMindmap) int {
	if mm == nil {
		return 0
	}
	return len(mm.Nodes)
}

func lenOrZeroRows(mx *model.BookMatrix) int {
	if mx == nil {
		return 0
	}
	return len(mx.Rows)
}

func lenOrZeroCols(mx *model.BookMatrix) int {
	if mx == nil {
		return 0
	}
	return len(mx.Columns)
}

func (a *App) triggerBookDeepBuild(bookID string) {
	bookID = strings.TrimSpace(bookID)
	budget := strings.TrimSpace(a.m.health.BudgetUSD)
	if bookID == "" {
		a.runBuildAsync("deep", budget, false)
		return
	}
	a.runBuildForBooksAsync([]string{bookID}, "deep", budget, false)
}

func (a *App) exportBookMindmap(format string) {
	if a.svc == nil || a.svc.Lib == nil || a.m.bookMindmap.Mindmap == nil {
		return
	}
	mm := *a.m.bookMindmap.Mindmap
	bookID := strings.TrimSpace(a.m.bookMindmap.BookID)
	if bookID == "" {
		bookID = strings.TrimSpace(mm.BookID)
	}
	if bookID == "" || bookID == "." || bookID == ".." || strings.ContainsAny(bookID, "/\\") || filepath.Base(bookID) != bookID {
		a.m.toasts.Show("导出失败", "无效的书籍标识，已拒绝导出", v.ToastError)
		return
	}
	outDir := filepath.Join(a.svc.Lib.Root, "outputs", "mindmaps")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		a.m.toasts.Show("导出失败", err.Error(), v.ToastError)
		return
	}
	var dst string
	var data []byte
	var err error
	switch format {
	case "canvas":
		dst = filepath.Join(outDir, bookID+".canvas")
		data, err = export.ExportMindmapCanvas(mm)
	case "markmap":
		dst = filepath.Join(outDir, bookID+".markmap.md")
		data = []byte(export.ExportMindmapMarkmap(mm))
	default:
		return
	}
	if err != nil {
		a.m.toasts.Show("导出失败", err.Error(), v.ToastError)
		return
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		a.m.toasts.Show("导出失败", err.Error(), v.ToastError)
		return
	}
	a.m.lastExportPath = dst
	a.m.bookMindmap.StatusNote = "已导出：" + dst
	a.m.toasts.Show("导图已导出", filepath.Base(dst), v.ToastSuccess)
}

func (a *App) runReindexAsync() {
	svc := a.svc
	if svc == nil {
		return
	}
	ctx, _, gen, done := a.beginBackground()
	a.m.status = "正在离线重放分片并重建索引..."
	go func() {
		defer done()
		res, err := svc.Reindex(ctx)
		canceled := ctx.Err() != nil
		if err != nil && !canceled {
			log.Printf("ardea-desktop: reindex failed: %v", err)
		}
		a.post(func() {
			if a.libGenNow() != gen {
				return
			}
			if err != nil {
				if canceled {
					a.m.status = "已取消重建索引"
					return
				}
				a.m.status = "重建索引失败：" + err.Error()
				a.m.toasts.Show("Reindex 失败", err.Error(), v.ToastError)
				return
			}
			a.engine = pipeline.NewEngine(a.svc.Lib, a.svc.Meta, a.svc.Lexical, a.svc.Provider, a.svc.Budget)
			a.refreshAll()
			a.m.status = fmt.Sprintf("重建索引完成：%d 本书 / %d 章节 / %d 锚点", res.BooksIndexed, res.SectionsLoaded, res.AnchorsLoaded)
			a.m.toasts.Show("索引已重建", a.m.status, v.ToastSuccess)
		})
	}()
}

func (a *App) runLintAsync() {
	eng := a.engine
	if eng == nil {
		return
	}
	ctx, _, gen, done := a.beginBackground()
	a.m.health.LintRunning = true
	go func() {
		defer done()
		rep, err := eng.Lint(ctx, pipeline.LintOptions{})
		canceled := ctx.Err() != nil
		a.post(func() {
			if a.libGenNow() != gen {
				return
			}
			a.m.health.LintRunning = false
			if err != nil {
				if canceled {
					a.m.health.LintSummary = "体检已取消"
					return
				}
				a.m.health.LintSummary = "体检失败：" + err.Error()
				a.m.toasts.Show("体检失败", err.Error(), v.ToastError)
				return
			}
			var issues []views.LintIssueItem
			for _, iss := range rep.Issues {
				slug, target := a.resolveLintIssueTarget(iss.File)
				issues = append(issues, views.LintIssueItem{
					Kind:    iss.Kind,
					Target:  target,
					Message: iss.Message,
					Slug:    slug,
					Anchor:  iss.AnchorID,
				})
			}
			a.m.health.LintIssues = issues
			a.m.health.LintSummary = fmt.Sprintf("扫描 %d 页：%d 个错误，%d 个警告", rep.PagesChecked, rep.ErrorCount, rep.WarningCount)
		})
	}()
}

func (a *App) resolveLintIssueTarget(filePath string) (slug, title string) {
	rel := filepath.ToSlash(strings.TrimSpace(filePath))
	rel = strings.TrimPrefix(rel, "wiki/")
	candSlug := strings.TrimSuffix(rel, ".md")
	if pg, ok := a.m.wikiPages[candSlug]; ok && pg != nil {
		if t := strings.TrimSpace(pg.Frontmatter.Title); t != "" {
			return pg.Slug, t
		}
		return pg.Slug, pg.Slug
	}
	for _, pg := range a.m.wikiPages {
		if pg == nil {
			continue
		}
		if filepath.ToSlash(pg.RelPath) == rel || pg.Slug == candSlug {
			if t := strings.TrimSpace(pg.Frontmatter.Title); t != "" {
				return pg.Slug, t
			}
			return pg.Slug, pg.Slug
		}
	}
	if candSlug != "" {
		return candSlug, candSlug
	}
	return "", filePath
}

func (a *App) jumpToAnchorInReader(anchorID string) {
	if a.svc == nil {
		return
	}
	ctx := context.Background()
	anc, err := a.svc.Meta.GetAnchor(ctx, anchorID)
	if err != nil || anc == nil {
		return
	}
	secID := anc.SectionID
	highlight := anc.Exact
	targetBlockID := anc.BlockID
	if anc.Status == model.AnchorNeedsReview && strings.TrimSpace(anc.CandidateBlockID) != "" {
		if cand, cErr := a.svc.Meta.GetBlock(ctx, anc.CandidateBlockID); cErr == nil && cand != nil {
			secID = cand.SectionID
			targetBlockID = cand.BlockID
			if strings.TrimSpace(anc.CandidateExact) != "" {
				highlight = anc.CandidateExact
			}
		}
	}
	if secID == "" {
		if blk, bErr := a.svc.Meta.GetBlock(ctx, targetBlockID); bErr == nil && blk != nil {
			secID = blk.SectionID
		}
	}
	a.openReaderAt(anc.BookID, secID, highlight, targetBlockID, true)
}

func (a *App) openAdjacentChapter(delta int) {
	r := &a.m.reader
	if strings.TrimSpace(r.BookID) == "" || len(r.Chapters) == 0 {
		return
	}
	idx := -1
	for i, ch := range r.Chapters {
		if ch.SectionID == r.SectionID {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = 0
	}
	next := idx + delta
	if next < 0 || next >= len(r.Chapters) {
		return
	}
	a.openReaderAt(r.BookID, r.Chapters[next].SectionID, "", "", true)
}

func (a *App) jumpToReaderPassage(index int) {
	r := &a.m.reader
	if index < 0 || index >= len(r.Passages) {
		return
	}
	a.selectPassage(index, "")
	r.ScrollPassage = index
	r.ScrollToPassage = true
}

func (a *App) applyMagpie(idx int) {
	if idx < 0 || idx >= len(a.m.settings.MagpieSources) || a.svc == nil || a.svc.Lib == nil {
		return
	}
	src := a.m.settings.MagpieSources[idx]
	cfg, err := library.LoadDiskConfig(filepath.Join(a.svc.Lib.Root, "ardea.toml"))
	if err != nil {
		a.m.toasts.Show("读取配置失败", err.Error(), v.ToastError)
		return
	}
	configimport.ApplyMagpieSource(&cfg, src, src.DefaultFast, src.DefaultStrong)
	a.m.settings.ChatProvider = cfg.LLM.Provider
	a.m.settings.ChatBaseURL = cfg.LLM.BaseURL
	a.m.settings.ChatModel = cfg.LLM.StrongModel
	a.m.settings.ChatAPIKey = cfg.LLM.APIKey
	a.m.toasts.Show("已载入本机模型配置", "请点击「保存配置」生效", v.ToastInfo)
}

func (a *App) saveSettingsConfig() {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	cfg, err := library.LoadDiskConfig(filepath.Join(a.svc.Lib.Root, "ardea.toml"))
	if err != nil {
		a.m.settings.SaveStatus = "读取配置失败：" + err.Error()
		a.m.toasts.Show("读取配置失败", err.Error(), v.ToastError)
		return
	}
	cfg.LLM.Provider = strings.TrimSpace(a.m.settings.ChatProvider)
	cfg.LLM.BaseURL = strings.TrimSpace(a.m.settings.ChatBaseURL)
	cfg.LLM.StrongModel = strings.TrimSpace(a.m.settings.ChatModel)
	if strings.TrimSpace(a.m.settings.FastModel) != "" {
		cfg.LLM.FastModel = strings.TrimSpace(a.m.settings.FastModel)
	} else if cfg.LLM.FastModel == "" {
		cfg.LLM.FastModel = cfg.LLM.StrongModel
	}
	cfg.LLM.AuditModel = strings.TrimSpace(a.m.settings.AuditModel)
	cfg.LLM.CacheEnabled = a.m.settings.CacheEnabled
	if strings.TrimSpace(a.m.settings.ChatAPIKey) != "" {
		cfg.LLM.APIKey = strings.TrimSpace(a.m.settings.ChatAPIKey)
	}
	if a.m.settings.DefaultMode != "" {
		cfg.Build.DefaultMode = a.m.settings.DefaultMode
	}
	if val, err := strconv.Atoi(strings.TrimSpace(a.m.settings.MaxPageTokens)); err == nil && val > 0 {
		cfg.Build.SectionMaxRune = val
	}
	if val, err := strconv.ParseFloat(strings.TrimSpace(a.m.settings.BudgetUSD), 64); err == nil && val >= 0 {
		cfg.Build.DefaultBudget = val
	}

	if err := configimport.SaveConfigAtomic(a.svc.Lib.Root, cfg); err != nil {
		a.m.settings.SaveStatus = "保存失败：" + err.Error()
		a.m.toasts.Show("保存失败", err.Error(), v.ToastError)
		return
	}
	if err := a.svc.ReloadConfig(); err != nil {
		a.m.settings.SaveStatus = "已写入配置但重载失败：" + err.Error()
		a.m.toasts.Show("重载配置失败", err.Error(), v.ToastError)
		return
	}
	a.rebuildEngine()
	if a.svc.Lib != nil {
		a.m.applyLibraryConfig(a.svc.Lib)
	}
	a.m.settings.SaveStatus = "已安全保存至 ardea.toml 与 .ardea.credentials.toml (0600)"
	a.m.toasts.Show("配置已保存", "密钥已隔离写入 .ardea.credentials.toml", v.ToastSuccess)
}

func (a *App) rebuildEngine() {
	if a.svc == nil || a.svc.Lib == nil {
		a.engine = nil
		return
	}
	a.engine = pipeline.NewEngine(a.svc.Lib, a.svc.Meta, a.svc.Lexical, a.svc.Provider, a.svc.Budget)
}

func (a *App) reloadSchemaFromDisk(msg string) {
	if a.svc != nil {
		if err := a.svc.ReloadConfig(); err != nil {
			a.m.settings.SchemaStatus = "重载失败：" + err.Error()
			a.m.toasts.Show("重载配置失败", err.Error(), v.ToastError)
			return
		}
		a.rebuildEngine()
		if a.svc.Lib != nil {
			a.m.applyLibraryConfig(a.svc.Lib)
		}
	}
	a.m.settings.SchemaStatus = msg
	a.m.toasts.Show("Wiki 模板已更新", msg, v.ToastSuccess)
}

func (a *App) savePageTypeSchema(pt model.PageTypeSchema) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	if err := library.SavePageType(a.svc.Lib.Root, pt); err != nil {
		a.m.toasts.Show("保存类型失败", err.Error(), v.ToastError)
		return
	}
	a.m.settings.NewPageTypeMode = false
	a.m.settings.SelectedPageType = strings.TrimSpace(pt.Type)
	a.reloadSchemaFromDisk("已保存 page-types/" + strings.TrimSpace(pt.Type) + ".toml")
}

func (a *App) deletePageTypeSchema(typeName string) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	if err := library.DeletePageType(a.svc.Lib.Root, typeName); err != nil {
		a.m.toasts.Show("删除失败", err.Error(), v.ToastError)
		return
	}
	a.m.settings.SelectedPageType = ""
	a.reloadSchemaFromDisk("已删除页面类型 " + typeName)
}

func (a *App) resetPageTypeSchema(typeName string) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	raw, err := library.DefaultTemplate("schema/page-types/" + strings.TrimSpace(typeName) + ".toml")
	if err != nil {
		a.m.toasts.Show("无内置默认模板", typeName, v.ToastInfo)
		return
	}
	if err := library.SavePageTypeRaw(a.svc.Lib.Root, typeName, raw); err != nil {
		a.m.toasts.Show("恢复失败", err.Error(), v.ToastError)
		return
	}
	a.m.settings.SelectedPageType = ""
	a.reloadSchemaFromDisk("已恢复默认 " + typeName + ".toml")
}

func (a *App) savePromptTemplate(name, content string) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	if err := library.SavePrompt(a.svc.Lib.Root, name, content); err != nil {
		a.m.toasts.Show("保存提示词失败", err.Error(), v.ToastError)
		return
	}
	a.reloadSchemaFromDisk("已保存 prompts/" + name)
}

func (a *App) resetPromptTemplate(name string) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	raw, err := library.DefaultTemplate("schema/prompts/" + strings.TrimSpace(name))
	if err != nil {
		a.m.toasts.Show("无内置默认模板", name, v.ToastInfo)
		return
	}
	if err := library.SavePrompt(a.svc.Lib.Root, name, string(raw)); err != nil {
		a.m.toasts.Show("恢复失败", err.Error(), v.ToastError)
		return
	}
	a.m.settings.EditPromptBody = string(raw)
	a.reloadSchemaFromDisk("已恢复默认 prompts/" + name)
}

func (a *App) saveWikiSchemaRules(cfg model.SchemaWikiConfig) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	if len(cfg.PinnedPages) == 0 {
		cfg.PinnedPages = append([]string(nil), a.svc.Lib.WikiRules.PinnedPages...)
	}
	if err := library.SaveSchemaWiki(a.svc.Lib.Root, cfg); err != nil {
		a.m.toasts.Show("保存规则失败", err.Error(), v.ToastError)
		return
	}
	a.reloadSchemaFromDisk("已保存 schema/wiki.toml")
}

func (a *App) resetWikiSchemaRules() {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	raw, err := library.DefaultTemplate("schema/wiki.toml")
	if err != nil {
		a.m.toasts.Show("恢复失败", err.Error(), v.ToastError)
		return
	}
	if err := library.SaveSchemaWikiRaw(a.svc.Lib.Root, raw); err != nil {
		a.m.toasts.Show("恢复失败", err.Error(), v.ToastError)
		return
	}
	a.reloadSchemaFromDisk("已恢复默认 schema/wiki.toml")
}

func (a *App) exportKnowledgeAsync(kind string) {
	svc := a.svc
	if svc == nil || svc.Lib == nil {
		return
	}
	outDir := strings.TrimSpace(a.m.settings.ExportDir)
	if outDir == "" {
		outDir = filepath.Join(svc.Lib.Root, "export", kind)
	}
	ctx, _, gen, done := a.beginBackground()
	a.m.settings.ExportStatus = "正在导出..."
	go func() {
		defer done()
		var err error
		if kind == "obsidian" {
			_, err = export.ExportObsidian(ctx, svc.Lib, svc.Meta, outDir)
		} else {
			_, err = export.ExportHTML(ctx, svc.Lib, svc.Meta, outDir)
		}
		canceled := ctx.Err() != nil
		a.post(func() {
			if a.libGenNow() != gen {
				return
			}
			if err != nil {
				if canceled {
					a.m.settings.ExportStatus = "导出已取消"
					return
				}
				a.m.settings.ExportStatus = "导出失败：" + err.Error()
				a.m.toasts.Show("导出失败", err.Error(), v.ToastError)
				return
			}
			a.m.lastExportPath = outDir
			a.m.settings.ExportLastPath = outDir
			a.m.settings.ExportStatus = "导出完成：" + outDir
			a.m.toasts.Show("导出完成", outDir, v.ToastSuccess)
		})
	}()
}

func (a *App) runPaletteItem(it views.PaletteItem) {
	a.m.palette.Open = false
	switch it.Kind {
	case "search":
		a.openSearchView(orDefaultStr(it.Query, a.m.palette.Query))
	case "view":
		a.activateTab(it.ID)
	case "book":
		a.openReaderAt(it.ID, "", "", "", true)
	case "wiki":
		a.openWikiPage(it.ID, true)
	case "output":
		a.openOutputByID(it.ID, true)
	case "thread":
		a.openThreadByID(it.ID, true)
	case "action":
		if it.ID == "toggle_theme" {
			a.m.settings.DarkMode = !a.m.settings.DarkMode
			a.refreshTheme()
			a.persistPrefs()
		} else if it.ID == "toggle_inspector" {
			a.m.inspector.Open = !a.m.inspector.Open
		}
	}
}
