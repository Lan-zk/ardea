package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/export"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/wiki"
	"github.com/Lan-zk/ardea/ui/views"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// App is the Ardea Desktop UI controller built on Viva v0.6.0.
type App struct {
	svc    *service.Service
	engine *pipeline.Engine

	page   *v.Page
	tree   gfx.Tree
	theme  gfx.Theme
	wake   app.Invalidator
	m      uiState
	quitFn func()

	mu      sync.Mutex
	pending []func()
}

// NewApp constructs the Codex-style Ardea Desktop UI bound to svc and eng.
func NewApp(svc *service.Service, eng *pipeline.Engine) *App {
	var lib *library.Library
	if svc != nil {
		lib = svc.Lib
	}
	m := newUIState(lib)
	a := &App{
		svc:    svc,
		engine: eng,
		m:      m,
		theme:  views.BuildTheme(m.tok, m.settings.Density),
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

// Close releases underlying service resources.
func (a *App) Close() error {
	if a.svc != nil {
		return a.svc.Close()
	}
	return nil
}

// Config returns the Viva desktop window configuration.
func (a *App) Config() app.Config {
	return a.page.Config(app.Config{
		Tree:           &a.tree,
		Title:          "Ardea",
		Width:          1340,
		Height:         860,
		MinWidth:       1080,
		MinHeight:      680,
		WindowMode:     app.WindowCustomTitlebar,
		TitlebarHeight: 40,
		OnWake:         a.onWake,
		Invalidator:    &a.wake,
		OnFileDrop:     a.onFileDrop,
	})
}

func (a *App) post(fn func()) {
	a.mu.Lock()
	a.pending = append(a.pending, fn)
	a.mu.Unlock()
	a.wake.Invalidate()
}

func (a *App) onWake() {
	a.mu.Lock()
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

func (a *App) draw(c v.C) {
	if v.Shortcut(c, v.Primary, "k") {
		a.m.palette.Open = !a.m.palette.Open
		a.m.palette.Query = ""
		a.m.palette.Selected = 0
	}
	if a.m.palette.Open && v.Shortcut(c, 0, "escape") {
		a.m.palette.Open = false
	}

	tok := a.m.tok

	v.Stack(c).Grow(1).Fill().Children(func() {
		v.Column(c).Background(tok.Bg).Grow(1).Fill().Children(func() {
			v.Row(c).Grow(1).Height(0).Children(func() {
				if a.m.sidebarOpen {
					a.drawSidebar(c, tok)
					v.Row(c).Width(1).FillHeight().Background(tok.Border)
				}

				v.Column(c).Grow(1).FillHeight().Children(func() {
					a.drawTopTabsBar(c, tok)
					v.Row(c).Height(1).FillWidth().Background(tok.Border)

					v.Row(c).Grow(1).Height(0).Children(func() {
						if a.m.inspector.Open {
							isReader := a.m.active == "reader"
							v.Column(c).Width(a.m.inspectorSplit.Pos).FillHeight().Children(func() {
								a.drawMainWorkspace(c, tok)
							})
							v.Splitter(c, &a.m.inspectorSplit).Mins(480, 260)
							views.RenderInspector(c, tok, &a.m.inspector, isReader, views.InspectorActions{
								OnClose: func() {
									a.m.inspector.Open = false
								},
								OnConfirmAnchor: func(anchorID string) {
									if a.svc != nil {
										_ = a.svc.Meta.UpdateAnchorStatus(context.Background(), anchorID, model.AnchorActive)
										a.inspectAnchor(anchorID)
										a.m.toasts.Show("锚点已确认", "状态已更新为 active", v.ToastSuccess)
									}
								},
								OnJumpReader: func(anchorID string) {
									a.jumpToAnchorInReader(anchorID)
								},
								OnOpenWiki: func(slug string) {
									a.selectWikiPage(slug)
									a.activateTab("wiki")
								},
								OnAddAnnotation: func(note string) {
									ann := views.Annotation{
										ID:        fmt.Sprintf("ann-%d", len(a.m.workspace.Annotations)+1),
										BookID:    a.m.reader.BookID,
										SectionID: a.m.reader.SectionID,
										Note:      note,
										CreatedAt: views.NowStamp(),
									}
									a.m.workspace.Annotations = append(a.m.workspace.Annotations, ann)
									a.m.inspector.Annotations = append(a.m.inspector.Annotations, ann)
									a.m.inspector.NewNote = ""
									if a.svc != nil && a.svc.Lib != nil {
										_ = views.SaveWorkspaceData(a.svc.Lib.Root, a.m.workspace)
									}
									a.m.toasts.Show("已保存批注", "", v.ToastSuccess)
								},
								OnDeleteAnnotation: func(id string) {
									var next []views.Annotation
									for _, an := range a.m.workspace.Annotations {
										if an.ID != id {
											next = append(next, an)
										}
									}
									a.m.workspace.Annotations = next
									a.loadReaderBook(a.m.reader.BookID, a.m.reader.SectionID, a.m.reader.Highlight)
									if a.svc != nil && a.svc.Lib != nil {
										_ = views.SaveWorkspaceData(a.svc.Lib.Root, a.m.workspace)
									}
								},
							})
						} else {
							v.Column(c).Grow(1).FillHeight().Children(func() {
								a.drawMainWorkspace(c, tok)
							})
						}
					})
				})
			})
			v.Row(c).Height(1).FillWidth().Background(tok.Border)
			a.drawStatusBar(c, tok)
		})

		if a.m.palette.Open {
			views.RenderPalette(c, tok, &a.m.palette, func(it views.PaletteItem) {
				a.runPaletteItem(it)
			}, func() {
				a.m.palette.Open = false
			})
		}

		v.Toasts(c, &a.m.toasts)
	})
}

func (a *App) activateTab(key string) {
	a.m.active = key
	for _, t := range a.m.openTabs {
		if t == key {
			return
		}
	}
	a.m.openTabs = append(a.m.openTabs, key)
}

func (a *App) tabDisplayTitle(key string) string {
	switch key {
	case "library":
		return "书库"
	case "wiki":
		return "Wiki"
	case "map":
		return "知识地图"
	case "outputs":
		return "产出"
	case "health":
		return "体检"
	case "reader":
		return "精读器"
	case "thread":
		return views.TruncateLabel(a.m.thread.Title, 18)
	case "onboarding":
		return "初始化向导"
	case "settings":
		return "设置"
	default:
		return key
	}
}

func (a *App) drawTopTabsBar(c v.C, tok views.Tokens) {
	v.Row(c).Height(40).Background(tok.Bg).PadX(12).Gap(6).Items(v.Center).MovesWindow().Children(func() {
		if !a.m.sidebarOpen {
			if v.Button(c, "").Icon(views.IconSidebarLeft).IconOnly().Small().Ghost().Tooltip("展开侧栏").Clicked() {
				a.m.sidebarOpen = true
			}
		}
		for i, key := range a.m.openTabs {
			tabKey := key
			active := a.m.active == tabKey
			bg := tok.Bg
			fg := tok.TextMuted
			if active {
				bg = tok.CardAlt
				fg = tok.Text
			}
			tCtx := c.Key("tab:" + tabKey)
			pill := v.Row(tCtx).Background(bg).Radius(6).PadSides(5, 6, 5, 10).Gap(4).Items(v.Center).Hit(v.ID(tCtx), tabKey).Children(func() {
				lbl := v.Text(c, a.tabDisplayTitle(tabKey)).FontSize(12).Color(fg)
				if active {
					lbl.Bold()
				}
				if len(a.m.openTabs) > 1 {
					if v.Button(c.KeyInt(i), "").Icon(views.IconClose).IconOnly().XSmall().Ghost().Clicked() {
						var next []string
						for _, t := range a.m.openTabs {
							if t != tabKey {
								next = append(next, t)
							}
						}
						a.m.openTabs = next
						if a.m.active == tabKey && len(next) > 0 {
							a.m.active = next[len(next)-1]
						}
					}
				}
			})
			if pill.Clicked() {
				a.m.active = tabKey
			}
		}
		v.Spacer(c)
		inspBtn := v.Button(c, "").Icon(views.IconPanelRight).IconOnly().Small().Tooltip("伴读检视器")
		if a.m.inspector.Open {
			inspBtn = inspBtn.Secondary()
		} else {
			inspBtn = inspBtn.Ghost()
		}
		if inspBtn.Clicked() {
			a.m.inspector.Open = !a.m.inspector.Open
		}
	})
}

func (a *App) drawSidebar(c v.C, tok views.Tokens) {
	v.Column(c).Width(232).Background(tok.Rail).FillHeight().Children(func() {
		// Top 40px custom titlebar region (leaves 76px on left for macOS traffic lights).
		v.Row(c).Height(40).PadSides(0, 10, 0, 76).Items(v.Center).MovesWindow().Children(func() {
			v.Text(c, "Ardea").FontSize(13).Bold().Color(tok.Text).Grow(1)
			if v.Button(c, "").Icon(views.IconSidebarLeft).IconOnly().Small().Ghost().Tooltip("收起侧栏").Clicked() {
				a.m.sidebarOpen = false
			}
		})

		v.Column(c).PadX(10).PadY(6).Gap(8).Grow(1).Children(func() {
			// Prominent Codex "+ 新建问答" action button.
			askCtx := c.Key("new-ask-btn")
			newAskRow := v.Row(askCtx).Background(tok.Surface).Border(1, tok.Border).Radius(8).PadX(10).PadY(7).Gap(8).Items(v.Center).Hit(v.ID(askCtx), "新建问答").Children(func() {
				v.Icon(c, views.IconPlus).Size(14, 14).Color(tok.Text)
				v.Text(c, "新建问答").FontSize(12.5).Bold().Color(tok.Text)
			})
			if newAskRow.Clicked() {
				a.startNewThread()
			}

			libLabel := "当前：" + views.TruncateLabel(orDefaultStr(a.m.library.LibraryName, "默认书库"), 20)
			v.Text(c, libLabel).FontSize(11).Color(tok.TextFaint).PadX(4)

			// Core 5 navigation items with vector icons and right-aligned counts.
			navItems := []struct {
				Key   string
				Label string
				Icon  gfx.Icon
				Count int
				Warn  bool
			}{
				{"library", "书库", views.IconLibrary, len(a.m.library.Books), false},
				{"wiki", "Wiki", views.IconWiki, len(a.m.wiki.Items), false},
				{"map", "知识地图", views.IconMap, 0, false},
				{"outputs", "产出", views.IconOutputs, len(a.m.outputs.Items), false},
				{"health", "体检", views.IconHealth, len(a.m.health.LintIssues), len(a.m.health.LintIssues) > 0},
			}

			v.Column(c).Gap(2).Children(func() {
				for _, it := range navItems {
					item := it
					active := a.m.active == item.Key
					bg := tok.Rail
					fg := tok.TextMuted
					if active {
						bg = tok.Active
						fg = tok.Text
					}
					nCtx := c.Key("nav:" + item.Key)
					row := v.Row(nCtx).Background(bg).Radius(7).PadX(10).PadY(6).Gap(8).Items(v.Center).Hit(v.ID(nCtx), item.Label).Children(func() {
						v.Icon(c, item.Icon).Size(15, 15).Color(fg)
						txt := v.Text(c, item.Label).FontSize(13).Color(fg).Grow(1)
						if active {
							txt.Bold()
						}
						if item.Count > 0 {
							if item.Warn {
								views.Pill(c, fmt.Sprintf("%d", item.Count), tok.AmberSoft, tok.Amber)
							} else {
								v.Text(c, fmt.Sprintf("%d", item.Count)).FontSize(11).Color(tok.TextFaint)
							}
						}
					})
					if row.Clicked() {
						a.activateTab(item.Key)
					}
				}
			})

			v.Divider(c)
			v.Text(c, "书库与问答").FontSize(11).Color(tok.TextFaint).PadX(4)

			v.Scroll(c).Grow(1).Children(func() {
				v.Column(c).Gap(2).Children(func() {
					for i := range a.m.libraries {
						lib := a.m.libraries[i]
						libDir := lib.Dir
						libCtx := c.Key("lib:" + libDir)
						chev := views.IconChevronRight
						if lib.Active {
							chev = views.IconChevronDown
						}
						row := v.Row(libCtx).Radius(6).PadX(6).PadY(5).Gap(5).Items(v.Center).Hit(v.ID(libCtx), lib.Name).Children(func() {
							v.Icon(c, chev).Size(12, 12).Color(tok.TextFaint)
							nameTxt := v.Text(c, views.TruncateLabel(lib.Name, 16)).FontSize(12).Grow(1)
							if lib.Active {
								nameTxt.Bold().Color(tok.Text)
							} else {
								nameTxt.Color(tok.TextMuted)
							}
							if lib.Active {
								v.Row(c).Size(6, 6).Radius(999).Background(tok.Accent)
							}
							if v.Button(c, "").Icon(views.IconPlus).IconOnly().XSmall().Ghost().Tooltip("在此书库提问").Clicked() {
								if !lib.Active {
									a.switchLibrary(libDir)
								}
								a.startNewThread()
							}
						})
						if row.Clicked() && !lib.Active {
							a.switchLibrary(libDir)
						}

						if lib.Active {
							for _, th := range a.m.workspace.Threads {
								thread := th
								tActive := a.m.active == "thread" && a.m.thread.ThreadID == thread.ID
								tBg := tok.Rail
								tFg := tok.TextMuted
								if tActive {
									tBg = tok.Active
									tFg = tok.Text
								}
								outKind := a.threadOutputBadge(thread)
								tCtx := c.Key("th:" + thread.ID)
								tRow := v.Row(tCtx).Background(tBg).Radius(6).PadSides(5, 8, 5, 18).Gap(6).Items(v.Center).Hit(v.ID(tCtx), thread.Title).Children(func() {
									v.Icon(c, views.IconFileText).Size(12, 12).Color(tok.TextFaint)
									tTxt := v.Text(c, views.TruncateLabel(thread.Title, 14)).FontSize(12).Color(tFg).Grow(1)
									if tActive {
										tTxt.Bold()
									}
									if outKind != "" {
										v.Row(c).Background(tok.CardAlt).Border(1, tok.Border).Radius(4).PadX(4).PadY(1).Children(func() {
											v.Text(c, outKind).FontSize(9.5).Color(tok.TextFaint).Bold()
										})
									}
								})
								if tRow.Clicked() {
									a.m.thread.ThreadID = thread.ID
									a.m.thread.Title = thread.Title
									a.m.thread.Messages = thread.Messages
									a.activateTab("thread")
								}
							}
						}
					}
				})
			})
		})

		// Compact bottom utility footer.
		v.Row(c).Height(1).FillWidth().Background(tok.Border)
		v.Row(c).Height(36).PadX(8).Gap(2).Items(v.Center).Children(func() {
			v.Row(c).Size(6, 6).Radius(999).Background(tok.Green)
			v.Text(c, "MCP").FontSize(11).Color(tok.TextMuted).PadLeft(3)
			if v.Button(c, "引导").XSmall().Ghost().Clicked() {
				a.activateTab("onboarding")
			}
			v.Spacer(c)
			if v.Button(c, "").Icon(views.IconSearch).IconOnly().XSmall().Ghost().Tooltip("命令面板 (⌘K)").Clicked() {
				a.m.palette.Open = true
				a.m.palette.Query = ""
			}
			themeIcon := views.IconMoon
			if a.m.settings.DarkMode {
				themeIcon = views.IconSun
			}
			if v.Button(c, "").Icon(themeIcon).IconOnly().XSmall().Ghost().Tooltip("切换深浅色主题").Clicked() {
				a.m.settings.DarkMode = !a.m.settings.DarkMode
				a.refreshTheme()
				a.persistPrefs()
			}
			if v.Button(c, "").Icon(views.IconSettings).IconOnly().XSmall().Ghost().Tooltip("设置中心").Clicked() {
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

func orDefaultStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func (a *App) drawMainWorkspace(c v.C, tok views.Tokens) {
	switch a.m.active {
	case "wiki":
		views.RenderWiki(c, tok, &a.m.wiki, views.WikiActions{
			OnSelectPage: func(slug string) {
				a.selectWikiPage(slug)
			},
			OnSelectCite: func(anchorID string) {
				a.inspectAnchor(anchorID)
			},
			OnToggleEdit: func() {
				a.m.wiki.Editing = !a.m.wiki.Editing
				if a.m.wiki.Editing {
					a.m.wiki.EditBody = a.m.wiki.Markdown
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
		})

	case "map":
		views.RenderMap(c, tok, &a.m.mapState, views.MapActions{
			OnSelectNode: func(slug string) {
				a.m.mapState.SelectedSlug = slug
			},
			OnOpenWiki: func(slug string) {
				a.selectWikiPage(slug)
				a.m.active = "wiki"
			},
			OnCompileNode: func(slug string) {
				a.rebuildWikiPageAsync(slug)
			},
			OnAddMerge: func(canonicalSlug, alias string) {
				a.addMergeRule(canonicalSlug, alias)
			},
		})

	case "outputs":
		views.RenderOutputs(c, tok, &a.m.outputs, views.OutputsActions{
			OnSelectCite: func(anchorID string) {
				a.inspectAnchor(anchorID)
			},
			OnSaveMD: func(id, md string) {
				for i := range a.m.workspace.Outputs {
					if a.m.workspace.Outputs[i].ID == id {
						a.m.workspace.Outputs[i].Markdown = md
						a.m.workspace.Outputs[i].UpdatedAt = views.NowStamp()
					}
				}
				a.m.outputs.Items = a.m.workspace.Outputs
				if a.svc != nil && a.svc.Lib != nil {
					_ = views.SaveWorkspaceData(a.svc.Lib.Root, a.m.workspace)
				}
				a.m.toasts.Show("产出已保存", "", v.ToastSuccess)
			},
			OnExportDoc: func(doc views.OutputDoc) {
				a.exportOutputDoc(doc)
			},
			OnDeleteDoc: func(id string) {
				var next []views.OutputDoc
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
				if a.svc != nil && a.svc.Lib != nil {
					_ = views.SaveWorkspaceData(a.svc.Lib.Root, a.m.workspace)
				}
			},
		})

	case "health":
		views.RenderHealth(c, tok, &a.m.health, views.HealthActions{
			OnRunBuild: func(mode, budgetUSD string, dryRun bool) {
				a.runBuildAsync(mode, budgetUSD, dryRun)
			},
			OnReindex: func() {
				a.runReindexAsync()
			},
			OnRunLint: func() {
				a.runLintAsync()
			},
			OnOpenWiki: func(slug string) {
				a.selectWikiPage(slug)
				a.m.active = "wiki"
			},
			OnOpenAnchor: func(anchorID string) {
				a.inspectAnchor(anchorID)
			},
		})

	case "reader":
		views.RenderReader(c, tok, &a.m.reader, views.ReaderActions{
			OnSelectChapter: func(sectionID string) {
				a.loadReaderBook(a.m.reader.BookID, sectionID, "")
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
				a.m.active = "library"
			},
			OnToggleInspector: func() {
				a.m.inspector.Open = !a.m.inspector.Open
				if a.m.inspector.Open {
					a.m.inspector.Tab = "backlinks"
				}
			},
		})

	case "thread":
		views.RenderThread(c, tok, &a.m.thread, views.ThreadActions{
			OnSend: func(prompt, outputMode string) {
				a.sendThreadQueryAsync(prompt, outputMode)
			},
			OnNewThread: func() {
				a.startNewThread()
			},
			OnSelectCite: func(anchorID string) {
				a.inspectAnchor(anchorID)
			},
			OnOpenOutput: func(outputID string) {
				a.m.outputs.SelectedID = outputID
				a.m.active = "outputs"
			},
			OnSaveToWiki: func(msg views.ThreadMessage) {
				a.saveMessageToWiki(msg)
			},
		})

	case "onboarding":
		views.RenderOnboarding(c, tok, &a.m.onboarding, views.OnboardingActions{
			OnSelectDir: func() {
				a.openLibraryPicker()
			},
			OnImportMagpie: func() {
				if len(a.m.settings.MagpieSources) > 0 {
					a.applyMagpie(0)
					a.m.onboarding.HasModels = true
				} else {
					a.m.toasts.Show("未找到 Magpie 配置", "请手动前往设置填写", v.ToastInfo)
				}
			},
			OnOpenSettings: func() {
				a.m.settings.Category = "models"
				a.m.active = "settings"
			},
			OnImportBook: func() {
				a.openBookPicker()
			},
			OnFinish: func() {
				a.m.active = "library"
			},
		})

	case "settings":
		views.RenderSettings(c, tok, &a.m.settings, views.SettingsActions{
			OnThemeOrLayoutChanged: func() {
				a.refreshTheme()
				a.persistPrefs()
			},
			OnSwitchLibrary: func() {
				a.openLibraryPicker()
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
			OnOpenHealth: func() {
				a.activateTab("health")
			},
			OnCheckUpdates: func() {
				a.CheckForUpdatesAsync(false)
			},
			OnInstallUpdate: func() {
				a.DownloadAndInstallUpdateAsync()
			},
		})

	default: // "library"
		views.RenderLibrary(c, tok, &a.m.library, views.LibraryActions{
			OnImport: func() {
				a.openBookPicker()
			},
			OnOpenDir: func() {
				a.openLibraryPicker()
			},
			OnReadBook: func(bookID string) {
				a.loadReaderBook(bookID, "", "")
				a.m.active = "reader"
			},
			OnAskBook: func(bookID string) {
				a.startNewThreadForBook(bookID)
			},
			OnToggleView: func(mode string) {
				a.m.library.ViewMode = mode
				a.persistPrefs()
			},
			OnSelectBook: func(bookID string) {
				a.m.library.SelectedBookID = bookID
			},
			OnToggleNew: func() {
				a.m.library.ShowNewLib = !a.m.library.ShowNewLib
			},
			OnCreateLib: func(name, dir string) {
				a.createNewLibrary(name, dir)
			},
		})
	}
}

func (a *App) drawStatusBar(c v.C, tok views.Tokens) {
	summary := fmt.Sprintf("%s · %d 书 · %d Wiki · %d 产出",
		views.TruncateLabel(orDefaultStr(a.m.library.LibraryName, "书库"), 18),
		len(a.m.library.Books),
		len(a.m.wiki.Items),
		len(a.m.outputs.Items),
	)
	vecDot := tok.Green
	if !a.m.health.VectorOK {
		vecDot = tok.Amber
	}
	v.Row(c).Height(26).Background(tok.Rail).PadX(12).Gap(10).Items(v.Center).Children(func() {
		v.Text(c, summary).FontSize(11).Color(tok.TextMuted)
		v.Row(c).Width(1).Height(12).Background(tok.Border)
		vecCtx := c.Key("vec-status")
		vecRow := v.Row(vecCtx).Gap(5).Items(v.Center).Hit(v.ID(vecCtx), "VectorSpace").Children(func() {
			v.Row(c).Size(6, 6).Radius(999).Background(vecDot)
			v.Text(c, "VectorSpace").FontSize(11).Color(tok.TextMuted)
		})
		if vecRow.Clicked() {
			a.activateTab("health")
		}
		v.Spacer(c)
		if a.m.updater.status == "available" {
			uCtx := c.Key("update-pill")
			uRow := v.Row(uCtx).Background(tok.AccentSoft).Border(1, tok.Accent).Radius(999).PadX(8).PadY(2).Hit(v.ID(uCtx), "更新可用").Children(func() {
				v.Text(c, "有新版本 "+a.m.updater.latestVersion).FontSize(10.5).Bold().Color(tok.AccentText)
			})
			if uRow.Clicked() {
				a.m.settings.Category = "general"
				a.activateTab("settings")
			}
		}
		v.Text(c, views.TruncateLabel(a.m.status, 42)).FontSize(11).Color(tok.TextMuted)
		if v.Button(c, "⌘K").XSmall().Ghost().Clicked() {
			a.m.palette.Open = true
		}
	})
}

func (a *App) openBookPicker() {
	go func() {
		paths, err := app.OpenFiles(app.OpenFileOptions{
			Title: "选择电子书 (EPUB / PDF / Markdown / TXT)",
			Filters: []app.FileFilter{
				{Name: "Books", Pattern: "*.epub;*.pdf;*.md;*.txt"},
			},
		})
		if err != nil || len(paths) == 0 {
			return
		}
		a.post(func() {
			a.importFiles(paths)
		})
	}()
}

func (a *App) openLibraryPicker() {
	go func() {
		dir, err := app.OpenDirectory(app.OpenDirectoryOptions{
			Title: "选择或打开 Ardea 书库目录",
		})
		if err != nil || strings.TrimSpace(dir) == "" {
			return
		}
		a.post(func() {
			a.switchLibrary(dir)
		})
	}()
}

func (a *App) importFiles(paths []string) {
	if a.svc == nil {
		return
	}
	a.m.status = fmt.Sprintf("正在导入 %d 个文件...", len(paths))
	go func() {
		ctx := context.Background()
		imported := 0
		var lastErr error
		for _, p := range paths {
			if _, err := a.svc.AddBook(ctx, p, service.AddOptions{}); err != nil {
				lastErr = err
			} else {
				imported++
			}
		}
		a.post(func() {
			a.refreshAll()
			if lastErr != nil {
				a.m.status = fmt.Sprintf("导入完成 %d/%d（部分失败：%v）", imported, len(paths), lastErr)
				a.m.toasts.Show("导入部分失败", lastErr.Error(), v.ToastWarning)
			} else {
				a.m.status = fmt.Sprintf("成功导入 %d 本书", imported)
				a.m.toasts.Show("导入完成", fmt.Sprintf("已导入 %d 本书到当前书库", imported), v.ToastSuccess)
			}
		})
	}()
}

func (a *App) switchLibrary(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	if _, err := library.Init(dir); err != nil {
		a.m.status = fmt.Sprintf("初始化书库失败：%v", err)
		return
	}
	svc, err := service.Open(dir)
	if err != nil {
		a.m.status = fmt.Sprintf("打开书库失败：%v", err)
		return
	}
	if a.svc != nil {
		_ = a.svc.Close()
	}
	a.svc = svc
	a.engine = pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, svc.Provider, svc.Budget)
	_ = library.SaveDesktopState(a.m.statePath, dir)
	a.m.wiki.Slug = ""
	a.m.reader.BookID = ""
	a.m.outputs.SelectedID = ""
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
	a.switchLibrary(dir)
}

func (a *App) saveCurrentWikiEdit() {
	if a.svc == nil || a.svc.Lib == nil || a.m.wiki.Slug == "" {
		return
	}
	pg, ok := a.m.wikiPages[a.m.wiki.Slug]
	if !ok {
		return
	}
	rendered, err := wiki.RenderPage(pg.Frontmatter, a.m.wiki.EditBody)
	if err != nil {
		a.m.toasts.Show("保存失败", err.Error(), v.ToastError)
		return
	}
	fullPath := filepath.Join(a.svc.Lib.WikiDir(), filepath.FromSlash(pg.RelPath))
	if err := os.WriteFile(fullPath, []byte(rendered), 0o644); err != nil {
		a.m.toasts.Show("写入失败", err.Error(), v.ToastError)
		return
	}
	a.m.wiki.Editing = false
	a.loadWikiDirectory()
	a.m.toasts.Show("已保存 Wiki", a.m.wiki.Title, v.ToastSuccess)
}

func (a *App) toggleCurrentWikiLock() {
	if a.svc == nil || a.svc.Lib == nil || a.m.wiki.Slug == "" {
		return
	}
	pg, ok := a.m.wikiPages[a.m.wiki.Slug]
	if !ok {
		return
	}
	pg.Frontmatter.Locked = !pg.Frontmatter.Locked
	rendered, err := wiki.RenderPage(pg.Frontmatter, pg.Body)
	if err != nil {
		return
	}
	fullPath := filepath.Join(a.svc.Lib.WikiDir(), filepath.FromSlash(pg.RelPath))
	if err := os.WriteFile(fullPath, []byte(rendered), 0o644); err != nil {
		return
	}
	a.loadWikiDirectory()
}

func (a *App) rebuildWikiPageAsync(slug string) {
	if a.engine == nil || slug == "" {
		return
	}
	a.m.status = "正在重编 Wiki：" + slug
	go func() {
		err := a.engine.RebuildPage(context.Background(), slug)
		a.post(func() {
			if err != nil {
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

func (a *App) addMergeRule(canonicalSlug, alias string) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	alias = strings.TrimSpace(alias)
	if alias == "" {
		return
	}
	mergesPath := filepath.Join(a.svc.Lib.Root, "curation", "merges.yaml")
	_ = os.MkdirAll(filepath.Dir(mergesPath), 0o755)
	f, err := os.OpenFile(mergesPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		_, _ = fmt.Fprintf(f, "\n# desktop merge\n%s: %s\n", alias, canonicalSlug)
		_ = f.Close()
	}
	a.m.mapState.MergeAlias = ""
	a.m.toasts.Show("已写入 merges.yaml", fmt.Sprintf("%s → %s", alias, canonicalSlug), v.ToastSuccess)
}

func (a *App) startNewThread() {
	id := fmt.Sprintf("th-%d", len(a.m.workspace.Threads)+1)
	th := views.Thread{
		ID:        id,
		Title:     "新对话",
		UpdatedAt: views.NowStamp(),
	}
	a.m.workspace.Threads = append([]views.Thread{th}, a.m.workspace.Threads...)
	a.m.thread.ThreadID = th.ID
	a.m.thread.Title = th.Title
	a.m.thread.BookNames = nil
	a.m.thread.Messages = nil
	a.m.active = "thread"
	if a.svc != nil && a.svc.Lib != nil {
		_ = views.SaveWorkspaceData(a.svc.Lib.Root, a.m.workspace)
	}
}

func (a *App) startNewThreadForBook(bookID string) {
	a.startNewThread()
	for _, b := range a.m.library.Books {
		if b.ID == bookID {
			a.m.thread.Title = "关于《" + views.TruncateLabel(b.Title, 18) + "》"
			a.m.thread.BookNames = []string{b.Title}
			if len(a.m.workspace.Threads) > 0 {
				a.m.workspace.Threads[0].BookIDs = []string{bookID}
				a.m.workspace.Threads[0].Title = a.m.thread.Title
			}
			break
		}
	}
}

func (a *App) sendThreadQueryAsync(prompt, outputMode string) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return
	}
	if a.m.thread.ThreadID == "" {
		a.startNewThread()
	}
	userMsg := views.ThreadMessage{
		ID:        fmt.Sprintf("msg-%d", len(a.m.thread.Messages)+1),
		Role:      "user",
		Text:      prompt,
		CreatedAt: views.NowStamp(),
	}
	a.m.thread.Messages = append(a.m.thread.Messages, userMsg)
	a.m.thread.Input = ""
	a.m.thread.Busy = true
	a.m.thread.BusyNote = "正在检索原典并生成回答..."
	if a.m.thread.Title == "新对话" {
		a.m.thread.Title = views.TruncateLabel(prompt, 22)
	}

	if a.engine == nil {
		a.m.thread.Busy = false
		return
	}
	go func() {
		res, err := a.engine.Query(context.Background(), pipeline.QueryOptions{
			Question: prompt,
		})
		a.post(func() {
			a.m.thread.Busy = false
			if err != nil {
				a.m.thread.Messages = append(a.m.thread.Messages, views.ThreadMessage{
					ID:        fmt.Sprintf("msg-%d", len(a.m.thread.Messages)+1),
					Role:      "assistant",
					Text:      "检索或模型调用失败：" + err.Error(),
					CreatedAt: views.NowStamp(),
				})
				return
			}
			var cites []string
			for _, cid := range res.CitedAnchorIDs {
				if cid != "" {
					cites = append(cites, cid)
				}
			}
			outID := ""
			if outputMode == "md" || outputMode == "ppt" || outputMode == "outline" {
				outID = fmt.Sprintf("out-%d", len(a.m.workspace.Outputs)+1)
				doc := views.OutputDoc{
					ID:        outID,
					Kind:      outputMode,
					Title:     views.TruncateLabel(prompt, 30),
					ThreadID:  a.m.thread.ThreadID,
					Summary:   views.TruncateLabel(res.Answer, 64),
					Markdown:  res.Answer,
					Cites:     cites,
					UpdatedAt: views.NowStamp(),
				}
				if outputMode == "ppt" {
					doc.Slides = []views.OutputSlide{
						{Title: doc.Title, Bullets: splitBullets(res.Answer, 4), Notes: "由 Ardea 问答自动生成", Cites: cites},
					}
				} else if outputMode == "outline" {
					doc.Rows = []views.OutlineRow{
						{Section: "核心结论", Claim: doc.Title, Support: res.Answer, Source: strings.Join(cites, ", ")},
					}
				}
				a.m.workspace.Outputs = append([]views.OutputDoc{doc}, a.m.workspace.Outputs...)
				a.m.outputs.Items = a.m.workspace.Outputs
				a.m.outputs.SelectedID = outID
			}
			a.m.thread.Messages = append(a.m.thread.Messages, views.ThreadMessage{
				ID:        fmt.Sprintf("msg-%d", len(a.m.thread.Messages)+1),
				Role:      "assistant",
				Text:      res.Answer,
				Cites:     cites,
				OutputID:  outID,
				CreatedAt: views.NowStamp(),
			})
			for i := range a.m.workspace.Threads {
				if a.m.workspace.Threads[i].ID == a.m.thread.ThreadID {
					a.m.workspace.Threads[i].Title = a.m.thread.Title
					a.m.workspace.Threads[i].Messages = a.m.thread.Messages
					a.m.workspace.Threads[i].UpdatedAt = views.NowStamp()
					break
				}
			}
			if a.svc != nil && a.svc.Lib != nil {
				_ = views.SaveWorkspaceData(a.svc.Lib.Root, a.m.workspace)
			}
			a.rebuildPaletteResults()
		})
	}()
}

func (a *App) saveMessageToWiki(msg views.ThreadMessage) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	slug := fmt.Sprintf("notes/thread-%s", msg.ID)
	fm := model.WikiFrontmatter{
		Title:    views.TruncateLabel(a.m.thread.Title, 28),
		PageType: "topic",
	}
	rendered, err := wiki.RenderPage(fm, msg.Text)
	if err != nil {
		return
	}
	fullPath := filepath.Join(a.svc.Lib.WikiDir(), filepath.FromSlash(slug+".md"))
	_ = os.MkdirAll(filepath.Dir(fullPath), 0o755)
	if err := os.WriteFile(fullPath, []byte(rendered), 0o644); err != nil {
		a.m.toasts.Show("保存失败", err.Error(), v.ToastError)
		return
	}
	a.loadWikiDirectory()
	a.m.toasts.Show("已沉淀为 Wiki", fm.Title, v.ToastSuccess)
}

func (a *App) exportOutputDoc(doc views.OutputDoc) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	outDir := filepath.Join(a.svc.Lib.Root, "export", "outputs")
	outPath := filepath.Join(outDir, doc.ID+".md")
	if err := views.ExportOutputFile(doc, outPath); err != nil {
		a.m.toasts.Show("导出失败", err.Error(), v.ToastError)
		return
	}
	a.m.toasts.Show("导出成功", views.TruncateLabel(outPath, 38), v.ToastSuccess)
}

func (a *App) runBuildAsync(mode, budgetStr string, dryRun bool) {
	if a.engine == nil {
		return
	}
	budget, _ := strconv.ParseFloat(strings.TrimSpace(budgetStr), 64)
	a.m.health.Building = true
	a.m.health.BuildProgress = 0.1
	a.m.health.BuildStage = "正在启动编译流水线..."
	go func() {
		res, err := a.engine.RunBuild(context.Background(), pipeline.BuildOptions{
			Mode:      mode,
			BudgetUSD: budget,
			DryRun:    dryRun,
			ProgressFn: func(stage string, done, total int, msg string) {
				var frac float32 = 0.25
				if total > 0 {
					frac = float32(done) / float32(total)
				}
				a.post(func() {
					a.m.health.BuildProgress = frac
					a.m.health.BuildStage = fmt.Sprintf("%s (%d/%d) %s", stage, done, total, msg)
				})
			},
		})
		a.post(func() {
			a.m.health.Building = false
			a.m.health.BuildProgress = 1
			if err != nil {
				a.m.health.BuildStage = "编译失败：" + err.Error()
				a.m.toasts.Show("编译失败", err.Error(), v.ToastError)
				return
			}
			a.m.health.BuildSummary = fmt.Sprintf("完成：生成 %d 页 Wiki，提取 %d 个概念，耗时花费 $%.4f", res.PagesWritten, res.ConceptsCount, res.SpentUSD)
			a.m.health.BuildStage = a.m.health.BuildSummary
			a.refreshAll()
			a.m.toasts.Show("编译完成", a.m.health.BuildSummary, v.ToastSuccess)
		})
	}()
}

func (a *App) runReindexAsync() {
	if a.svc == nil {
		return
	}
	a.m.status = "正在重建向量索引..."
	go func() {
		res, err := a.svc.Reindex(context.Background())
		a.post(func() {
			if err != nil {
				a.m.status = "重建索引失败：" + err.Error()
				a.m.toasts.Show("Reindex 失败", err.Error(), v.ToastError)
				return
			}
			a.refreshAll()
			a.m.status = fmt.Sprintf("重建索引完成：%d 本书 / %d 章节 / %d 锚点", res.BooksIndexed, res.SectionsLoaded, res.AnchorsLoaded)
			a.m.toasts.Show("索引已重建", a.m.status, v.ToastSuccess)
		})
	}()
}

func (a *App) runLintAsync() {
	if a.engine == nil {
		return
	}
	a.m.health.LintRunning = true
	go func() {
		rep, err := a.engine.Lint(context.Background(), pipeline.LintOptions{})
		a.post(func() {
			a.m.health.LintRunning = false
			if err != nil {
				a.m.health.LintSummary = "体检失败：" + err.Error()
				return
			}
			var issues []views.LintIssueItem
			for _, iss := range rep.Issues {
				issues = append(issues, views.LintIssueItem{
					Kind:    iss.Kind,
					Target:  iss.File,
					Message: iss.Message,
					Anchor:  iss.AnchorID,
				})
			}
			a.m.health.LintIssues = issues
			a.m.health.LintSummary = fmt.Sprintf("扫描 %d 页：%d 个错误，%d 个警告", rep.PagesChecked, rep.ErrorCount, rep.WarningCount)
		})
	}()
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
	secID := ""
	if blk, err := a.svc.Meta.GetBlock(ctx, anc.BlockID); err == nil && blk != nil {
		secID = blk.SectionID
	}
	a.loadReaderBook(anc.BookID, secID, anc.Exact)
	a.m.active = "reader"
}

func (a *App) applyMagpie(idx int) {
	if idx < 0 || idx >= len(a.m.settings.MagpieSources) || a.svc == nil || a.svc.Lib == nil {
		return
	}
	src := a.m.settings.MagpieSources[idx]
	cfg := a.svc.Lib.Config
	configimport.ApplyMagpieSource(&cfg, src, src.DefaultFast, src.DefaultStrong)
	a.m.settings.ChatProvider = cfg.LLM.Provider
	a.m.settings.ChatBaseURL = cfg.LLM.BaseURL
	a.m.settings.ChatModel = cfg.LLM.StrongModel
	a.m.settings.ChatAPIKey = cfg.LLM.APIKey
	a.m.settings.EmbedProvider = cfg.Embedding.Provider
	a.m.settings.EmbedBaseURL = cfg.Embedding.BaseURL
	a.m.settings.EmbedModel = cfg.Embedding.Model
	a.m.settings.EmbedAPIKey = cfg.Embedding.APIKey
	a.m.toasts.Show("已载入 Magpie 配置", "请点击「保存模型与凭据」生效", v.ToastInfo)
}

func (a *App) saveSettingsConfig() {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	cfg := a.svc.Lib.Config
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
	cfg.Embedding.Provider = strings.TrimSpace(a.m.settings.EmbedProvider)
	cfg.Embedding.BaseURL = strings.TrimSpace(a.m.settings.EmbedBaseURL)
	cfg.Embedding.Model = strings.TrimSpace(a.m.settings.EmbedModel)
	if strings.TrimSpace(a.m.settings.EmbedAPIKey) != "" {
		cfg.Embedding.APIKey = strings.TrimSpace(a.m.settings.EmbedAPIKey)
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
	_ = a.svc.ReloadConfig()
	a.m.settings.SaveStatus = "已安全保存至 ardea.toml 与 .ardea.credentials.toml (0600)"
	a.m.toasts.Show("配置已保存", "密钥已隔离写入 .ardea.credentials.toml", v.ToastSuccess)
}

func (a *App) exportKnowledgeAsync(kind string) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	outDir := strings.TrimSpace(a.m.settings.ExportDir)
	if outDir == "" {
		outDir = filepath.Join(a.svc.Lib.Root, "export", kind)
	}
	a.m.settings.ExportStatus = "正在导出..."
	go func() {
		ctx := context.Background()
		var err error
		if kind == "obsidian" {
			_, err = export.ExportObsidian(ctx, a.svc.Lib, a.svc.Meta, outDir)
		} else {
			_, err = export.ExportHTML(ctx, a.svc.Lib, a.svc.Meta, outDir)
		}
		a.post(func() {
			if err != nil {
				a.m.settings.ExportStatus = "导出失败：" + err.Error()
				return
			}
			a.m.settings.ExportStatus = "导出完成：" + outDir
			a.m.toasts.Show("导出完成", outDir, v.ToastSuccess)
		})
	}()
}

func (a *App) runPaletteItem(it views.PaletteItem) {
	a.m.palette.Open = false
	switch it.Kind {
	case "view":
		a.m.active = it.ID
	case "book":
		a.loadReaderBook(it.ID, "", "")
		a.m.active = "reader"
	case "wiki":
		a.selectWikiPage(it.ID)
		a.m.active = "wiki"
	case "output":
		a.m.outputs.SelectedID = it.ID
		a.m.active = "outputs"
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

func splitBullets(text string, max int) []string {
	lines := strings.Split(text, "\n")
	var out []string
	for _, l := range lines {
		l = strings.TrimSpace(strings.TrimLeft(l, "-*• "))
		if l == "" {
			continue
		}
		out = append(out, views.TruncateLabel(l, 64))
		if len(out) >= max {
			break
		}
	}
	if len(out) == 0 {
		out = append(out, views.TruncateLabel(text, 64))
	}
	return out
}
