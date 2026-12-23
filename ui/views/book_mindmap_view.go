package views

import (
	"fmt"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// BookMindmapViewState holds the single-book mindmap & 2D matrix workspace state.
type BookMindmapViewState struct {
	BookID          string
	BookTitle       string
	RevisionID      string
	SubMode         string // "mindmap" | "matrix"
	LensLabel       string
	Mindmap         *model.BookMindmap
	Matrix          *model.BookMatrix
	XRay            *model.BookXRay
	SelectedNodeID  string
	SelectedCellKey string
	StatusNote      string
	ErrorMessage    string
}

// BookMindmapActions wires interactions from the single-book mindmap/matrix view.
type BookMindmapActions struct {
	OnBackToLibrary func()
	OnOpenReader    func(bookID, sectionID string)
	OnOpenWiki      func(slug string)
	OnInspectAnchor func(anchorID string)
	OnSelectNode    func(node model.MindmapNode)
	OnSelectCell    func(cell model.MatrixCell)
	OnRunDeepBuild  func(bookID string)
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
	switch lens {
	case model.LensExpository:
		return "论说 / 学术"
	case model.LensPractical:
		return "实用 / 工程"
	case model.LensFiction:
		return "小说 / 戏剧"
	case model.LensHistory:
		return "历史 / 传记"
	case model.LensAnthology:
		return "文集 / 散文"
	case model.LensReference:
		return "参考 / 手册"
	default:
		return "通用观察"
	}
}

// RenderBookMindmap renders the Heron Study single-book Mindmap + 2D Matrix view.
func RenderBookMindmap(tok Tokens, st *BookMindmapViewState, act BookMindmapActions) {
	if st.SubMode == "" {
		st.SubMode = "mindmap"
	}
	v.Column().Grow(1).FillHeight().Background(tok.Bg).Children(func() {
		// Top toolbar
		v.Row().Background(tok.Rail).PadX(18).PadY(10).Gap(10).Items(v.Center).Children(func() {
			if v.Button("书架").Small().Ghost().Clicked() && act.OnBackToLibrary != nil {
				act.OnBackToLibrary()
			}
			v.Text(TruncateLabel(orDefault(st.BookTitle, st.BookID), 28)).FontSize(15).Bold().Color(tok.Text)
			if st.LensLabel != "" {
				Pill(st.LensLabel, tok.AccentSoft, tok.AccentText)
			} else if st.Mindmap != nil && st.Mindmap.Lens != "" {
				Pill(mindmapLensLabel(st.Mindmap.Lens), tok.AccentSoft, tok.AccentText)
			}
			v.Spacer()
			v.Row().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(7).Pad(2).Gap(2).Children(func() {
				if segBtn(tok, "思维导图", st.SubMode == "mindmap") {
					st.SubMode = "mindmap"
				}
				if segBtn(tok, "二维矩阵", st.SubMode == "matrix") {
					st.SubMode = "matrix"
				}
			})
			if act.OnOpenReader != nil && st.BookID != "" {
				if v.Button("精读原文").Small().Outline().Clicked() {
					act.OnOpenReader(st.BookID, "")
				}
			}
			if act.OnExport != nil && st.Mindmap != nil {
				if v.Button("导出 Canvas").Small().Ghost().Clicked() {
					act.OnExport("canvas")
				}
				if v.Button("导出 Markmap").Small().Ghost().Clicked() {
					act.OnExport("markmap")
				}
			}
		})
		v.Row().Height(1).FillWidth().Background(tok.Border)

		if strings.TrimSpace(st.StatusNote) != "" {
			v.Row().Background(tok.CardAlt).PadX(18).PadY(6).Children(func() {
				v.Text(st.StatusNote).FontSize(11.5).Color(tok.TextMuted)
			})
			v.Row().Height(1).FillWidth().Background(tok.BorderSub)
		}

		if st.Mindmap == nil && st.Matrix == nil {
			v.Column().Grow(1).FillWidth().Items(v.Center).Justify(v.Center).Pad(32).Children(func() {
				EmptyState(
					tok,
					IconMap,
					"尚未生成单书导图与矩阵",
					orDefault(st.ErrorMessage, "请对本书执行「深度精读 (deep)」以生成结构化导图、二维矩阵与待验证检视假设。"),
					func() {
						if act.OnRunDeepBuild != nil && st.BookID != "" {
							if v.Button("运行深度精读").Small().Secondary().Clicked() {
								act.OnRunDeepBuild(st.BookID)
							}
						}
					},
				)
			})
			return
		}

		if st.SubMode == "matrix" {
			renderBookMatrixSubView(tok, st, act)
			return
		}
		renderBookMindmapSubView(tok, st, act)
	})
}

func renderBookMindmapSubView(tok Tokens, st *BookMindmapViewState, act BookMindmapActions) {
	if st.Mindmap == nil || len(st.Mindmap.Nodes) == 0 {
		v.Column().Grow(1).FillWidth().Items(v.Center).Justify(v.Center).Pad(32).Children(func() {
			EmptyState(tok, IconMap, "导图为空", "当前版本尚未产出导图节点，可切换至「二维矩阵」查看。", nil)
		})
		return
	}

	mm := st.Mindmap
	childrenByParent := map[string][]model.MindmapNode{}
	var roots []model.MindmapNode
	nodeIDs := map[string]bool{}
	for _, n := range mm.Nodes {
		nodeIDs[n.ID] = true
	}
	for _, n := range mm.Nodes {
		if n.ParentID == "" || !nodeIDs[n.ParentID] {
			roots = append(roots, n)
		} else {
			childrenByParent[n.ParentID] = append(childrenByParent[n.ParentID], n)
		}
	}

	// Build flat visual order keeping directory structure intact.
	type positionedNode struct {
		node  model.MindmapNode
		depth int
		x     float32
		y     float32
	}
	var ordered []positionedNode
	posByID := map[string]positionedNode{}
	visited := map[string]bool{}
	var visit func(n model.MindmapNode, depth int)
	visit = func(n model.MindmapNode, depth int) {
		if visited[n.ID] {
			return
		}
		visited[n.ID] = true
		pn := positionedNode{
			node:  n,
			depth: depth,
			x:     28 + float32(depth)*220,
			y:     28 + float32(len(ordered))*68,
		}
		ordered = append(ordered, pn)
		posByID[n.ID] = pn
		for _, ch := range childrenByParent[n.ID] {
			visit(ch, depth+1)
		}
	}
	for _, r := range roots {
		visit(r, 0)
	}

	maxDepth := 0
	for _, pn := range ordered {
		if pn.depth > maxDepth {
			maxDepth = pn.depth
		}
	}
	canvasW := float32(maxDepth+1)*220 + 260
	canvasH := float32(len(ordered))*68 + 60
	if canvasH < 320 {
		canvasH = 320
	}

	v.Scroll().Grow(1).FillHeight().Children(func() {
		v.Column().Pad(20).Gap(12).Children(func() {
			// GPU Canvas overview graph with hierarchical links + cross-branch edges.
			if canvasW <= 2000 && canvasH <= 4000 {
				drawH := min(canvasH, 320)
				v.Row().Width(canvasW).Height(drawH).Background(tok.Card).Border(1, tok.Border).Radius(8).Clip().Draw(func(dc *v.DrawContext) {
					r := dc.Rect
					w, h := r.Width, r.Height
					scaleY := float32(1.0)
					if canvasH > 320 {
						scaleY = 300 / canvasH
					}
					var treePath gfx.PathBuilder
					for _, pn := range ordered {
						if pn.node.ParentID != "" {
							if par, ok := posByID[pn.node.ParentID]; ok {
								treePath.MoveTo(par.x+160, par.y*scaleY+20)
								treePath.LineTo(pn.x, pn.y*scaleY+20)
							}
						}
					}
					if treePath.Len() > 0 {
						dc.Canvas.DrawPath(treePath.Path(w, h), r, gfx.PathStyle{
							Stroke:      tok.Border,
							StrokeWidth: 1.2,
						})
					}
					var crossPath gfx.PathBuilder
					for _, e := range mm.Edges {
						from, okF := posByID[e.FromID]
						to, okT := posByID[e.ToID]
						if okF && okT {
							crossPath.MoveTo(from.x+160, from.y*scaleY+20)
							crossPath.LineTo(to.x, to.y*scaleY+20)
						}
					}
					if crossPath.Len() > 0 {
						dc.Canvas.DrawPath(crossPath.Path(w, h), r, gfx.PathStyle{
							Stroke:      tok.Accent.WithAlpha(0.75),
							StrokeWidth: 1.1,
						})
					}
					for _, pn := range ordered {
						bg, _ := mindmapBadgeColors(tok, pn.node.Display.Group)
						y := r.Y + pn.y*scaleY + 8
						boxH := max(18, 26*scaleY)
						rect := gfx.Rect{X: r.X + pn.x, Y: y, Width: 160, Height: boxH}
						stroke := tok.Border
						if pn.node.ID == st.SelectedNodeID {
							stroke = tok.Accent
						}
						dc.Canvas.Border(rect, 1, stroke, bg)
					}
				})
			}

			// Structured interactive tree rows bound to underlying units, anchors, and nullable wiki slugs.
			v.Column().Gap(6).Children(func() {
				for _, pn := range ordered {
					item := pn.node
					selected := item.ID == st.SelectedNodeID
					bg := tok.Card
					border := tok.Border
					if selected {
						bg = tok.AccentSoft
						border = tok.Accent
					}
					bBg, bFg := mindmapBadgeColors(tok, item.Display.Group)
					v.Key("mm:" + item.ID)
					v.Row().PadSides(0, 0, 0, float32(pn.depth)*20).Children(func() {
						row := v.Row().Grow(1).Background(bg).Border(1, border).Radius(8).PadX(12).PadY(9).Gap(8).Items(v.Center).Hit(v.ID(), item.Title).Children(func() {
							Pill(orDefault(item.Display.Label, "未标注"), bBg, bFg)
							v.Column().Gap(2).Grow(1).Shrink(1).Children(func() {
								v.Text(TruncateLabel(orDefault(item.Title, item.ID), 56)).FontSize(13).Bold().Color(tok.Text)
								var metaParts []string
								if item.NodeKind == "structural_group" {
									metaParts = append(metaParts, "结构分组")
								}
								if len(item.UnitIDs) > 0 {
									metaParts = append(metaParts, fmt.Sprintf("%d 单元", len(item.UnitIDs)))
								}
								if len(item.AnchorIDs) > 0 {
									metaParts = append(metaParts, fmt.Sprintf("%d 锚点", len(item.AnchorIDs)))
								}
								if item.WikiSlug == "" {
									metaParts = append(metaParts, "未独立成页")
								}
								if len(metaParts) > 0 {
									v.Text(strings.Join(metaParts, " · ")).FontSize(11).Color(tok.TextMuted)
								}
							})
							if item.WikiSlug != "" && act.OnOpenWiki != nil {
								if v.Button("Wiki").XSmall().Outline().Clicked() {
									act.OnOpenWiki(item.WikiSlug)
								}
							}
							if len(item.AnchorIDs) > 0 && act.OnInspectAnchor != nil {
								if v.Button("原典").XSmall().Ghost().Clicked() {
									act.OnInspectAnchor(item.AnchorIDs[0])
								}
							}
						})
						if row.Clicked() {
							st.SelectedNodeID = item.ID
							if act.OnSelectNode != nil {
								act.OnSelectNode(item)
							}
						}
					})
				}
			})

			if len(mm.Edges) > 0 {
				v.Column().Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(8).Pad(12).Gap(4).Children(func() {
					v.Text(fmt.Sprintf("跨枝关联边 (%d)", len(mm.Edges))).FontSize(12).Bold().Color(tok.TextMuted)
					for i, e := range mm.Edges {
						if i >= 20 {
							v.Text(fmt.Sprintf("… 其余 %d 条关联边见导出 Canvas", len(mm.Edges)-i)).FontSize(11).Color(tok.TextFaint)
							break
						}
						v.Text(fmt.Sprintf("%s —[%s]→ %s", e.FromID, e.Relation, e.ToID)).FontSize(11).Color(tok.TextMuted)
					}
				})
			}
		})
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
		v.Column().Pad(20).Gap(10).Children(func() {
			// Header row
			v.Row().Gap(6).Children(func() {
				v.Row().Width(150).Shrink(0).Pad(8).Background(tok.CardAlt).Border(1, tok.Border).Radius(6).Children(func() {
					v.Text("维度 \\ 轴").FontSize(11.5).Bold().Color(tok.TextMuted)
				})
				for _, col := range mx.Columns {
					v.Row().Width(170).Shrink(0).Pad(8).Background(tok.CardAlt).Border(1, tok.Border).Radius(6).Children(func() {
						v.Text(TruncateLabel(col, 18)).FontSize(11.5).Bold().Color(tok.Text)
					})
				}
			})

			for _, rowKey := range mx.Rows {
				v.Key("mxr:" + rowKey)
				v.Row().Gap(6).Children(func() {
					v.Row().Width(150).Shrink(0).Pad(8).Background(tok.CardAlt).Border(1, tok.BorderSub).Radius(6).Children(func() {
						v.Text(TruncateLabel(rowKey, 16)).FontSize(11.5).Bold().Color(tok.Text)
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
						box := v.Column().Width(170).Shrink(0).Pad(8).Gap(4).Background(tok.Card).Border(1, border).Radius(6).Hit(v.ID(), rowKey+" / "+colKey).Children(func() {
							Pill(TruncateLabel(orDefault(cell.Display.Label, "未标注"), 14), bBg, bFg)
							if strings.TrimSpace(cell.Text) != "" {
								v.Wrap(TruncateLabel(cell.Text, 50)).FontSize(11).Color(tok.Text)
							}
							if len(cell.AnchorIDs) > 0 {
								CiteChip(tok, "mx-cite:"+key, cell.AnchorIDs[0], false)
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
		})
	})
}
