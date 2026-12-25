package views

import (
	"fmt"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// BookMindmapViewState holds the single-book structure workspace state
// (collapsible mindmap, readable 2D matrix, and inspectional X-Ray hypotheses).
type BookMindmapViewState struct {
	BookID            string
	BookTitle         string
	RevisionID        string
	SubMode           string // "mindmap" | "matrix" | "xray"
	LensLabel         string
	CurrentLens       string
	SuggestedLens     string
	Mindmap           *model.BookMindmap
	Matrix            *model.BookMatrix
	XRay              *model.BookXRay
	UnitsByID         map[string]model.EvidenceUnit
	FallbackChapters  []ReaderChapter
	FallbackSummaries map[string]string
	SearchQuery       string
	BadgeFilter       string // "all" | "verified_evidence" | "needs_review" | "unexamined_or_lexical_only"
	CollapsedNodes    map[string]bool
	SelectedNodeID    string
	SelectedCellKey   string
	Building          bool
	BuildStage        string
	BuildProgress     float32
	StatusNote        string
	ErrorMessage      string

	// XMind-style interactive canvas settings (zero-value safe).
	LayoutMode         string // "" | "balanced" | "right" | "down"
	CrossEdgeMode      string // "" | "focus" | "all" | "off"
	Zoom               float32
	PanX               float32
	PanY               float32
	MinimapHidden      bool
	InspectorCollapsed bool
	DragOffsets        map[string]gfx.Point

	// Unexported canvas runtime cache & input state.
	needFit           bool
	lastDataSig       string
	lastLayoutKey     string
	canvasRect        gfx.Rect
	layoutNodes       []mmLayoutNode
	layoutByID        map[string]int
	nodeByID          map[string]model.MindmapNode
	childrenByParent  map[string][]string
	roots             []string
	worldBBox         gfx.Rect
	crossPills        []mmCrossPillHit
	hoveredNodeID     string
	hoveredCollapseID string
	hoveredCrossIdx   int
	draggingNodeID    string
	dragMoved         bool
	dragStartPtr      gfx.Point
	dragOrigOff       gfx.Point
	panning           bool
	miniDragging      bool
	lastPtr           gfx.Point
	miniRect          gfx.Rect
	miniScale         float32
	miniOx            float32
	miniOy            float32
	ctxMenuOpen       bool
	ctxMenuPos        gfx.Point
	ctxMenuNodeID     string
	handlers          v.Handlers
	handlersSet       bool
	act               BookMindmapActions
}

// BookMindmapActions wires interactions from the single-book structure panel.
type BookMindmapActions struct {
	OnBackToLibrary func()
	OnOpenReader    func(bookID, sectionID string)
	OnOpenWiki      func(slug string)
	OnInspectAnchor func(anchorID string)
	OnSelectNode    func(node model.MindmapNode)
	OnSelectCell    func(cell model.MatrixCell)
	OnRunDeepBuild  func(bookID string)
	OnCancelBuild   func()
	OnAdoptLens     func(bookID, lens string)
	OnExport        func(format string)
}

func mindmapBadgeColors(tok Tokens, group string) (bg, fg gfx.Color) {
	switch group {
	case "verified_evidence":
		return tok.DirectBg, tok.DirectFg
	case "needs_review":
		return tok.WarnBg, tok.WarnFg
	case "citation_missing":
		return tok.DangerBg, tok.DangerFg
	case "unexamined_or_lexical_only", "not_found_in_audited_scope":
		return tok.GapBg, tok.GapFg
	case "not_applicable_or_incommensurable":
		return tok.SynthBg, tok.SynthFg
	default:
		return tok.CardAlt, tok.TextMuted
	}
}

func mindmapLensLabel(lens string) string {
	if strings.TrimSpace(lens) == "" {
		return "通用观察"
	}
	return ReadingLensLabel(lens)
}

func mindmapFilterMatches(filter, group string) bool {
	if filter == "" || filter == "all" {
		return true
	}
	return group == filter
}

func unitKindLabel(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "claim":
		return "主张"
	case "definition":
		return "定义"
	case "premise":
		return "前提"
	case "evidence":
		return "论据"
	case "qualification":
		return "限定"
	case "counterargument":
		return "反论"
	case "open_question":
		return "问题"
	case "event":
		return "事件"
	case "character_state":
		return "人物状态"
	case "motif":
		return "母题"
	case "rule":
		return "规则"
	case "entry_spec":
		return "条目"
	case "note":
		return "注释"
	default:
		return kind
	}
}

// RenderBookMindmap renders the standalone single-book structure screen (kept
// for compatibility; the Book Workbench embeds RenderBookStructurePanel directly).
func RenderBookMindmap(tok Tokens, st *BookMindmapViewState, act BookMindmapActions) {
	v.Column().Grow(1).FillHeight().Background(tok.Bg).Children(func() {
		v.Row().Background(tok.Rail).PadX(18).PadY(10).Gap(10).Items(v.Center).Children(func() {
			if v.Button("书架").Small().Ghost().Clicked() && act.OnBackToLibrary != nil {
				act.OnBackToLibrary()
			}
			v.Text(TruncateLabel(orDefault(st.BookTitle, st.BookID), 28)).FontSize(15).Bold().Color(tok.Text)
			v.Spacer()
			if act.OnOpenReader != nil && st.BookID != "" {
				if v.Button("精读原文").Small().Outline().Clicked() {
					act.OnOpenReader(st.BookID, "")
				}
			}
		})
		v.Row().Height(1).FillWidth().Background(tok.Border)
		RenderBookStructurePanel(tok, st, act)
	})
}

// RenderBookStructurePanel renders the embedded 单书结构工作区 (思维导图 / 二维矩阵 / 预读假设)
// inside the unified Book Workbench.
func RenderBookStructurePanel(tok Tokens, st *BookMindmapViewState, act BookMindmapActions) {
	if st == nil {
		v.Column().Grow(1).FillWidth().Items(v.Center).Justify(v.Center).Pad(32).Children(func() {
			EmptyState(tok, IconMap, "尚未加载书籍结构", "请先从书库选择一本书。", nil)
		})
		return
	}
	if st.SubMode == "" {
		if st.Mindmap != nil {
			st.SubMode = "mindmap"
		} else if st.Matrix != nil {
			st.SubMode = "matrix"
		} else if st.XRay != nil {
			st.SubMode = "xray"
		} else {
			st.SubMode = "mindmap"
		}
	}
	if st.BadgeFilter == "" {
		st.BadgeFilter = "all"
	}
	if st.CollapsedNodes == nil {
		st.CollapsedNodes = map[string]bool{}
	}

	v.Column().Grow(1).FillHeight().Background(tok.Bg).Children(func() {
		// Compact sub-toolbar: lens pill, mode switcher, export actions.
		v.Flow().PadX(18).PadY(10).Gap(8).Items(v.Center).Children(func() {
			lensText := st.LensLabel
			if lensText == "" && st.Mindmap != nil && st.Mindmap.Lens != "" {
				lensText = mindmapLensLabel(st.Mindmap.Lens)
			} else if lensText == "" && st.CurrentLens != "" {
				lensText = mindmapLensLabel(st.CurrentLens)
			}
			if lensText != "" {
				Pill("视角 · "+lensText, tok.AccentSoft, tok.AccentText)
			}
			v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(7).Pad(2).Gap(2).Children(func() {
				if segBtn(tok, "思维导图", st.SubMode == "mindmap") {
					st.SubMode = "mindmap"
				}
				if segBtn(tok, "二维矩阵", st.SubMode == "matrix") {
					st.SubMode = "matrix"
				}
				if segBtn(tok, "预读假设", st.SubMode == "xray") {
					st.SubMode = "xray"
				}
			})
			v.Spacer()
			if act.OnExport != nil && st.Mindmap != nil {
				if v.Button("导出 Canvas").XSmall().Ghost().Clicked() {
					act.OnExport("canvas")
				}
				if v.Button("导出 Markmap").XSmall().Ghost().Clicked() {
					act.OnExport("markmap")
				}
			}
		})
		v.Row().Height(1).FillWidth().Background(tok.BorderSub)

		// Inline lens suggestion banner when X-Ray detects a better reading mode.
		if sug := strings.TrimSpace(st.SuggestedLens); sug != "" && sug != strings.TrimSpace(st.CurrentLens) {
			v.Row().Background(tok.WarnBg).PadX(18).PadY(8).Gap(10).Items(v.Center).Children(func() {
				Pill("阅读方式建议", tok.Card, tok.WarnFg)
				v.Wrap("预读分析发现本书更适合按「" + ReadingLensLabel(sug) + "」方式展开导图与矩阵。").FontSize(12).Color(tok.WarnFg).Grow(1)
				if act.OnAdoptLens != nil && st.BookID != "" {
					if v.Button("采纳并切换").XSmall().Outline().Clicked() {
						act.OnAdoptLens(st.BookID, sug)
					}
				}
			})
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)
		}

		if strings.TrimSpace(st.StatusNote) != "" {
			v.Row().Background(tok.CardAlt).PadX(18).PadY(6).Children(func() {
				v.Text(st.StatusNote).FontSize(11.5).Color(tok.TextMuted)
			})
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)
		}

		// Explicit X-Ray tab works regardless of whether deep reading finished.
		if st.SubMode == "xray" {
			renderBookXRaySubView(tok, st, act)
			return
		}

		// Graceful degraded mode when deep mindmap/matrix have not been generated yet.
		if st.Mindmap == nil && st.Matrix == nil {
			renderBookStructureFallback(tok, st, act)
			return
		}

		if st.SubMode == "matrix" {
			renderBookMatrixSubView(tok, st, act)
			return
		}
		renderBookMindmapSubView(tok, st, act)
	})
}

func renderBookStructureFallback(tok Tokens, st *BookMindmapViewState, act BookMindmapActions) {
	v.Scroll().Grow(1).FillHeight().Children(func() {
		v.Column().Pad(22).Gap(14).MaxWidth(900).Children(func() {
			// Calm CTA card for background deep study (or live progress if running).
			v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(16).Gap(8).Children(func() {
				v.Row().Gap(8).Items(v.Center).Children(func() {
					v.Text("尚未生成完整导图与对比矩阵").FontSize(14).Bold().Color(tok.Text).Grow(1)
					if st.Building {
						Pill("后台深研中", tok.AccentSoft, tok.AccentText)
					} else {
						Pill("可先浏览骨架", tok.CardAlt, tok.TextMuted)
					}
				})
				if st.Building {
					v.Progress(st.BuildProgress).FillWidth()
					v.Row().Gap(8).Items(v.Center).Children(func() {
						v.Wrap(orDefault(st.BuildStage, "正在后台执行深研...")).FontSize(12).Color(tok.TextMuted).Grow(1)
						if act.OnCancelBuild != nil {
							if v.Button("暂停").XSmall().Outline().Clicked() {
								act.OnCancelBuild()
							}
						}
					})
				} else {
					v.Wrap("以下先展示本书目录骨架与已有摘要。需要跨章论证导图、二维矩阵与语义审计时，可开启后台深研（长耗时、支持随时暂停与断点续跑，期间可继续阅读原文与检索）。").FontSize(12).Color(tok.TextMuted)
					if act.OnRunDeepBuild != nil && st.BookID != "" {
						v.Row().Gap(8).Children(func() {
							if v.Button("开启后台深研").Icon(IconSparkles).Small().Secondary().Clicked() {
								act.OnRunDeepBuild(st.BookID)
							}
						})
					}
				}
			})

			if st.XRay != nil {
				renderXRayCards(tok, st.XRay)
			}

			if len(st.FallbackChapters) > 0 {
				v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(16).Gap(8).Children(func() {
					v.Text(fmt.Sprintf("章节骨架与摘要（%d 章）", len(st.FallbackChapters))).FontSize(13.5).Bold().Color(tok.Text)
					for _, ch := range st.FallbackChapters {
						chap := ch
						sum := strings.TrimSpace(st.FallbackSummaries[chap.SectionID])
						v.Key("fbch:" + chap.SectionID)
						row := v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(7).PadX(12).PadY(8).Gap(3).Hit(v.ID(), chap.Title).Children(func() {
							v.Row().Gap(8).Items(v.Center).Children(func() {
								v.Text(orDefault(chap.Title, chap.SectionID)).FontSize(12.5).Bold().Color(tok.Text).Grow(1)
								v.Text("跳转原文 →").FontSize(11).Color(tok.AccentText)
							})
							if sum != "" {
								v.Wrap(TruncateLabel(sum, 140)).FontSize(11.5).Color(tok.TextMuted)
							}
						})
						if row.Clicked() && act.OnOpenReader != nil {
							act.OnOpenReader(st.BookID, chap.SectionID)
						}
					}
				})
			}
		})
	})
}

func renderBookXRaySubView(tok Tokens, st *BookMindmapViewState, act BookMindmapActions) {
	if st.XRay == nil {
		v.Column().Grow(1).FillWidth().Items(v.Center).Justify(v.Center).Pad(32).Children(func() {
			EmptyState(
				tok,
				IconSparkles,
				"尚无预读假设",
				"运行「快速预读」即可在约 0.5–2 分钟内梳理本书大纲、核心问题与待验证假设，不会覆盖已有笔记。",
				func() {
					if act.OnRunDeepBuild != nil && st.BookID != "" {
						if v.Button("开启后台深研").Small().Secondary().Clicked() {
							act.OnRunDeepBuild(st.BookID)
						}
					}
				},
			)
		})
		return
	}
	v.Scroll().Grow(1).FillHeight().Children(func() {
		v.Column().Pad(22).Gap(14).MaxWidth(900).Children(func() {
			renderXRayCards(tok, st.XRay)
		})
	})
}

func renderXRayCards(tok Tokens, xray *model.BookXRay) {
	if len(xray.Outline) > 0 {
		v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(16).Gap(6).Children(func() {
			v.Row().Gap(8).Items(v.Center).Children(func() {
				v.Text("结构大纲").FontSize(13.5).Bold().Color(tok.Text).Grow(1)
				Pill("预读识别", tok.CardAlt, tok.TextMuted)
			})
			for i, item := range xray.Outline {
				v.Wrap(fmt.Sprintf("%d. %s", i+1, item)).FontSize(12).Color(tok.Text)
			}
		})
	}
	if len(xray.Questions) > 0 {
		v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(16).Gap(6).Children(func() {
			v.Row().Gap(8).Items(v.Center).Children(func() {
				v.Text("核心阅读问题").FontSize(13.5).Bold().Color(tok.Text).Grow(1)
				Pill("待验证假设", tok.WarnBg, tok.WarnFg)
			})
			for _, q := range xray.Questions {
				v.Wrap("• " + q).FontSize(12).Color(tok.Text)
			}
		})
	}
	if len(xray.Hypotheses) > 0 {
		v.Column().Background(tok.Card).Border(1, tok.Border).Radius(10).Pad(16).Gap(6).Children(func() {
			v.Row().Gap(8).Items(v.Center).Children(func() {
				v.Text("待验证假设").FontSize(13.5).Bold().Color(tok.Text).Grow(1)
				Pill("非已读结论", tok.GapBg, tok.GapFg)
			})
			for _, h := range xray.Hypotheses {
				v.Wrap("• " + h).FontSize(12).Color(tok.TextMuted)
			}
		})
	}
}

func renderBookMindmapSubView(tok Tokens, st *BookMindmapViewState, act BookMindmapActions) {
	if st.Mindmap == nil || len(st.Mindmap.Nodes) == 0 {
		v.Column().Grow(1).FillWidth().Items(v.Center).Justify(v.Center).Pad(32).Children(func() {
			EmptyState(tok, IconMap, "导图为空", "当前版本尚未产出导图节点，可切换至「二维矩阵」查看。", nil)
		})
		return
	}

	st.act = act
	st.EnsureCanvasDefaults()

	v.Column().Grow(1).FillHeight().Children(func() {
		// Compact filter & layout toolbar.
		v.Flow().PadX(18).PadY(8).Gap(8).Items(v.Center).Background(tok.CardAlt).Children(func() {
			v.TextField(&st.SearchQuery, "筛选导图节点", "筛选节点标题或观点内容...").Width(210)
			v.Row().Background(tok.Surface).Border(1, tok.BorderSub).Radius(7).Pad(2).Gap(2).Children(func() {
				for _, flt := range []struct{ key, label string }{
					{"all", "全部"},
					{"verified_evidence", "可核验"},
					{"needs_review", "待核对"},
					{"unexamined_or_lexical_only", "待深读"},
				} {
					f := flt
					if segBtn(tok, f.label, st.BadgeFilter == f.key) {
						st.BadgeFilter = f.key
						st.lastLayoutKey = ""
					}
				}
			})
			v.Row().Background(tok.Surface).Border(1, tok.BorderSub).Radius(7).Pad(2).Gap(2).Children(func() {
				for _, lay := range []struct{ key, label string }{
					{mmLayoutBalanced, "左右平衡"},
					{mmLayoutRight, "向右逻辑图"},
					{mmLayoutDown, "向下树状图"},
				} {
					l := lay
					if segBtn(tok, l.label, st.LayoutMode == l.key) && st.LayoutMode != l.key {
						st.LayoutMode = l.key
						st.DragOffsets = map[string]gfx.Point{}
						st.lastLayoutKey = ""
						st.needFit = true
					}
				}
			})
			if v.Button(mmCrossModeLabel(st.CrossEdgeMode)).XSmall().Ghost().Tooltip("切换跨枝语义连线显示").Clicked() {
				st.CrossEdgeMode = mmNextCrossMode(st.CrossEdgeMode)
			}
			if len(st.DragOffsets) > 0 {
				if v.Button("还原排布").XSmall().Outline().Clicked() {
					st.DragOffsets = map[string]gfx.Point{}
					st.applyDragOffsets()
					st.FitMindmapToCanvas()
				}
			}
			v.Spacer()
			if v.Button("全部展开").XSmall().Ghost().Clicked() {
				clear(st.CollapsedNodes)
				st.lastLayoutKey = ""
				st.needFit = true
			}
			if v.Button("全部折叠").XSmall().Ghost().Clicked() {
				st.ensureMindmapLayout(nil)
				st.collapseAllBranches()
			}
			inspLbl := "收起详情"
			if st.InspectorCollapsed {
				inspLbl = "展开详情"
			}
			if v.Button(inspLbl).XSmall().Outline().Clicked() {
				st.InspectorCollapsed = !st.InspectorCollapsed
			}
		})
		v.Row().Height(1).FillWidth().Background(tok.BorderSub)

		// Main split: XMind interactive canvas + collapsible right detail inspector.
		v.Row().Grow(1).Height(0).FillWidth().Children(func() {
			v.Column().Grow(1).FillHeight().Children(func() {
				canvasBg := tok.Bg
				if !tok.Dark {
					canvasBg = gfx.RGB(250, 248, 243)
				}
				canvasBox := v.Control("单书思维导图画布", &st.handlers).
					Background(canvasBg).
					Clip().
					Grow(1).
					FillWidth().
					Draw(func(dc *v.DrawContext) {
						drawBookMindmapCanvas(dc, tok, st)
					})
				renderBookMindmapContextMenu(canvasBox, st, act)

				v.Row().Height(1).FillWidth().Background(tok.BorderSub)
				// Compact native bottom canvas control bar.
				v.Flow().Background(tok.CardAlt).PadX(14).PadY(6).Gap(6).Items(v.Center).Children(func() {
					if v.Button("−").XSmall().Ghost().Tooltip("缩小画布 (-)").Clicked() {
						st.ZoomMindmapAt(st.Zoom/1.18, st.canvasRect.X+st.canvasRect.Width*0.5, st.canvasRect.Y+st.canvasRect.Height*0.5)
					}
					if v.Button(fmt.Sprintf("%.0f%%", st.Zoom*100)).XSmall().Ghost().Tooltip("重置为 100%").Clicked() {
						st.ResetMindmapTo100()
					}
					if v.Button("＋").XSmall().Ghost().Tooltip("放大画布 (+)").Clicked() {
						st.ZoomMindmapAt(st.Zoom*1.18, st.canvasRect.X+st.canvasRect.Width*0.5, st.canvasRect.Y+st.canvasRect.Height*0.5)
					}
					if v.Button("适应画布").XSmall().Outline().Tooltip("适应全部节点 (0)").Clicked() {
						st.FitMindmapToCanvas()
					}
					if v.Button("居中选中").XSmall().Ghost().Disabled(st.SelectedNodeID == "").Clicked() {
						st.CenterMindmapOnNode(st.SelectedNodeID)
					}
					mmBtn := v.Button("小地图").XSmall()
					if !st.MinimapHidden {
						mmBtn = mmBtn.Secondary()
					} else {
						mmBtn = mmBtn.Ghost()
					}
					if mmBtn.Clicked() {
						st.MinimapHidden = !st.MinimapHidden
					}
					v.Spacer()
					v.Text("拖拽/双指平移 · 滚轮或 Cmd/Ctrl+双指缩放 · 拖动节点微调").FontSize(10.5).Color(tok.TextFaint)
				})
			})

			if !st.InspectorCollapsed {
				v.Row().Width(1).FillHeight().Background(tok.Border)
				v.Column().Width(332).Shrink(0).FillHeight().Background(tok.Surface).Children(func() {
					v.Row().PadX(14).PadY(10).Gap(8).Items(v.Center).Children(func() {
						v.Text("节点详情与全部依据").FontSize(13).Bold().Color(tok.Text).Grow(1)
						if v.Button("收起详情面板").Icon(IconClose).IconOnly().XSmall().Ghost().Clicked() {
							st.InspectorCollapsed = true
						}
					})
					v.Row().Height(1).FillWidth().Background(tok.BorderSub)
					v.Scroll().Grow(1).FillHeight().Children(func() {
						v.Column().Pad(14).Gap(10).Children(func() {
							nodeMap := st.nodeByID
							if len(nodeMap) == 0 && st.Mindmap != nil {
								nodeMap = make(map[string]model.MindmapNode, len(st.Mindmap.Nodes))
								for _, n := range st.Mindmap.Nodes {
									nodeMap[n.ID] = n
								}
							}
							if sel, ok := nodeMap[st.SelectedNodeID]; ok {
								renderSelectedNodeDetail(tok, st, sel, nodeMap, act)
							} else {
								v.Wrap("点击画布任意节点，在此查看全部关联证据单元、原典锚点与跨枝关系。").FontSize(12).Color(tok.TextMuted)
							}
						})
					})
				})
			}
		})
	})
}

func renderSelectedNodeDetail(tok Tokens, st *BookMindmapViewState, node model.MindmapNode, nodeByID map[string]model.MindmapNode, act BookMindmapActions) {
	v.Column().Gap(10).Children(func() {
		v.Flow().Gap(6).Items(v.Center).Children(func() {
			if node.NodeKind == "structural_group" {
				Pill("分组", tok.CardAlt, tok.TextMuted)
			} else {
				bBg, bFg := mindmapBadgeColors(tok, node.Display.Group)
				Pill(orDefault(node.Display.Label, "未标注"), bBg, bFg)
			}
			if node.SectionID != "" && act.OnOpenReader != nil && st.BookID != "" {
				if v.Button("跳转原文").XSmall().Outline().Clicked() {
					act.OnOpenReader(st.BookID, node.SectionID)
				}
			}
			if node.WikiSlug != "" && act.OnOpenWiki != nil {
				if v.Button("查看笔记").XSmall().Outline().Clicked() {
					act.OnOpenWiki(node.WikiSlug)
				}
			}
		})
		v.Wrap(orDefault(node.Title, node.ID)).FontSize(13).Bold().Color(tok.Text)

		if len(node.UnitIDs) > 0 {
			v.Column().Gap(6).Children(func() {
				v.Text(fmt.Sprintf("关联证据单元（%d 条）", len(node.UnitIDs))).FontSize(11.5).Bold().Color(tok.TextMuted)
				for i, uid := range node.UnitIDs {
					if u, ok := st.UnitsByID[uid]; ok {
						stLbl, stBg, stFg := stanceBadge(tok, string(u.Voice.AuthorStance))
						v.Key("ndu:" + uid)
						v.Column().Background(tok.Card).Border(1, tok.BorderSub).Radius(7).Pad(10).Gap(4).Children(func() {
							v.Flow().Gap(6).Items(v.Center).Children(func() {
								Pill(unitKindLabel(u.Kind), tok.CardAlt, tok.TextMuted)
								Pill(stLbl, stBg, stFg)
								if u.Scope != "" {
									v.Text(u.Scope).FontSize(10.5).Color(tok.TextFaint)
								}
							})
							v.Wrap(u.Statement).FontSize(12).Color(tok.Text)
							for _, qf := range u.Qualifiers {
								v.Wrap("限定：" + qf.Text).FontSize(11).Color(tok.TextMuted)
							}
						})
					} else {
						v.Text(fmt.Sprintf("%d. %s", i+1, uid)).FontSize(11).Color(tok.TextFaint)
					}
				}
			})
		} else {
			v.Wrap("结构分组节点不直接绑定证据单元，可展开下方子节点核验具体依据。").FontSize(11.5).Color(tok.TextMuted)
		}

		if len(node.AnchorIDs) > 0 {
			v.Column().Gap(4).Children(func() {
				v.Text(fmt.Sprintf("可回投原典锚点（%d 个）", len(node.AnchorIDs))).FontSize(11.5).Bold().Color(tok.TextMuted)
				v.Flow().Gap(6).Children(func() {
					for i, aid := range node.AnchorIDs {
						id := aid
						if CiteChipLabeled(tok, "nd-anc:"+id, id, fmt.Sprintf("锚点 %d", i+1), false, id) && act.OnInspectAnchor != nil {
							act.OnInspectAnchor(id)
						}
					}
				})
			})
		}

		if st.Mindmap != nil && len(st.Mindmap.Edges) > 0 {
			var touching []model.MindmapEdge
			for _, e := range st.Mindmap.Edges {
				if e.FromID == node.ID || e.ToID == node.ID {
					touching = append(touching, e)
				}
			}
			if len(touching) > 0 {
				v.Column().Gap(5).Children(func() {
					v.Text(fmt.Sprintf("相关跨枝关系（%d 条）", len(touching))).FontSize(11.5).Bold().Color(tok.TextMuted)
					for i, e := range touching {
						if i >= 12 {
							v.Text(fmt.Sprintf("… 其余 %d 条见导出文件", len(touching)-i)).FontSize(11).Color(tok.TextFaint)
							break
						}
						targetID := e.ToID
						dir := "→"
						if e.ToID == node.ID {
							targetID = e.FromID
							dir = "←"
						}
						targetTitle := targetID
						if tn, ok := nodeByID[targetID]; ok {
							targetTitle = TruncateLabel(tn.Title, 32)
						}
						v.Key("nde:" + e.ID)
						v.Row().Gap(6).Items(v.Center).Children(func() {
							Pill(EvidenceRelationLabel(e.Relation), tok.AccentSoft, tok.AccentText)
							v.Text(dir).FontSize(11).Color(tok.TextFaint)
							if v.Button(targetTitle).XSmall().Ghost().Clicked() {
								// Expand collapsed ancestors so the target becomes visible and centered.
								cur := targetID
								for guard := 0; cur != "" && guard < 32; guard++ {
									tn, ok := nodeByID[cur]
									if !ok || tn.ParentID == "" || tn.ParentID == cur {
										break
									}
									if st.CollapsedNodes[tn.ParentID] {
										delete(st.CollapsedNodes, tn.ParentID)
										st.lastLayoutKey = ""
									}
									cur = tn.ParentID
								}
								st.SelectedNodeID = targetID
								st.ensureMindmapLayout(nil)
								st.CenterMindmapOnNode(targetID)
							}
						})
					}
				})
			}
		}
	})
}

func renderBookMatrixSubView(tok Tokens, st *BookMindmapViewState, act BookMindmapActions) {
	if st.Matrix == nil || len(st.Matrix.Rows) == 0 || len(st.Matrix.Columns) == 0 {
		v.Column().Grow(1).FillWidth().Items(v.Center).Justify(v.Center).Pad(32).Children(func() {
			EmptyState(tok, IconMap, "矩阵为空", "当前版本尚未产出二维矩阵行列。", nil)
		})
		return
	}
	mx := st.Matrix
	cellByKey := map[string]model.MatrixCell{}
	for _, c := range mx.Cells {
		cellByKey[c.RowKey+"\x00"+c.ColKey] = c
	}

	v.Scroll().Grow(1).FillHeight().Children(func() {
		v.Column().Pad(18).Gap(10).Children(func() {
			// Header row (wider 260px row axis so full X-Ray questions remain readable).
			v.Row().Gap(6).Children(func() {
				v.Row().Width(260).Shrink(0).Pad(10).Background(tok.CardAlt).Border(1, tok.Border).Radius(6).Children(func() {
					v.Text("维度 \\ 轴").FontSize(11.5).Bold().Color(tok.TextMuted)
				})
				for _, col := range mx.Columns {
					v.Row().Width(220).Shrink(0).Pad(10).Background(tok.CardAlt).Border(1, tok.Border).Radius(6).Children(func() {
						v.Wrap(col).FontSize(11.5).Bold().Color(tok.Text)
					})
				}
			})

			for _, rowKey := range mx.Rows {
				v.Key("mxr:" + rowKey)
				v.Row().Gap(6).Items(v.Start).Children(func() {
					v.Row().Width(260).Shrink(0).Pad(10).Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(6).Children(func() {
						v.Wrap(rowKey).FontSize(11.5).Bold().Color(tok.Text)
					})
					for _, colKey := range mx.Columns {
						key := rowKey + "\x00" + colKey
						cell, ok := cellByKey[key]
						if !ok {
							cell = model.MatrixCell{
								RowKey: rowKey,
								ColKey: colKey,
								Display: model.ReaderDisplayBadge{
									Group: "unexamined_or_lexical_only",
									Label: "尚未深读 / 仅词法",
								},
							}
						}
						selected := st.SelectedCellKey == key
						bBg, bFg := mindmapBadgeColors(tok, cell.Display.Group)
						border := tok.BorderSub
						if selected {
							border = tok.Accent
						}
						v.Key("mxc:" + key)
						box := v.Column().Width(220).Shrink(0).Pad(10).Gap(5).Background(tok.Card).Border(1, border).Radius(6).Hit(v.ID(), rowKey+" / "+colKey).Children(func() {
							v.Flow().Gap(4).Items(v.Center).Children(func() {
								Pill(TruncateLabel(orDefault(cell.Display.Label, "未标注"), 14), bBg, bFg)
								if len(cell.UnitIDs) > 0 {
									v.Text(fmt.Sprintf("%d 单元", len(cell.UnitIDs))).FontSize(10).Color(tok.TextFaint)
								}
							})
							if strings.TrimSpace(cell.Text) != "" {
								v.Wrap(TruncateLabel(cell.Text, 120)).FontSize(11.5).Color(tok.Text)
							}
						})
						if box.Clicked() {
							st.SelectedCellKey = key
							if act.OnSelectCell != nil {
								act.OnSelectCell(cell)
							}
						}
					}
				})
			}

			// Row & cell detail drawer below the matrix when a cell is selected.
			if cell, ok := cellByKey[st.SelectedCellKey]; ok {
				v.Column().Background(tok.Surface).Border(1, tok.Accent).Radius(10).Pad(16).Gap(8).Children(func() {
					v.Text(cell.RowKey + "  ·  " + cell.ColKey).FontSize(13).Bold().Color(tok.Text)
					if strings.TrimSpace(cell.Text) != "" {
						v.Wrap(cell.Text).FontSize(12).Color(tok.Text)
					}
					for _, uid := range cell.UnitIDs {
						if u, found := st.UnitsByID[uid]; found {
							stLbl, stBg, stFg := stanceBadge(tok, string(u.Voice.AuthorStance))
							v.Key("mxdu:" + uid)
							v.Column().Background(tok.Card).Border(1, tok.BorderSub).Radius(7).Pad(10).Gap(4).Children(func() {
								v.Flow().Gap(6).Items(v.Center).Children(func() {
									Pill(unitKindLabel(u.Kind), tok.CardAlt, tok.TextMuted)
									Pill(stLbl, stBg, stFg)
								})
								v.Wrap(u.Statement).FontSize(12).Color(tok.Text)
							})
						}
					}
					if len(cell.AnchorIDs) > 0 {
						v.Flow().Gap(6).Children(func() {
							for i, aid := range cell.AnchorIDs {
								id := aid
								if CiteChipLabeled(tok, "mx-anc:"+id, id, fmt.Sprintf("锚点 %d", i+1), false, id) && act.OnInspectAnchor != nil {
									act.OnInspectAnchor(id)
								}
							}
						})
					}
				})
			}
		})
	})
}
