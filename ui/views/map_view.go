package views

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

// MapNode represents one concept/entity node on the 2D knowledge map canvas.
type MapNode struct {
	Slug        string
	Title       string
	PageType    string
	X           float32
	Y           float32
	Radius      float32
	Degree      int
	Active      bool
	Locked      bool
	Preview     bool
	AnchorRatio float64
}

// MapEdge connects two related MapNodes.
type MapEdge struct {
	From   string
	To     string
	Weight float32
}

// MapViewState holds the 2D vector canvas state and inline merges.yaml curation inputs.
type MapViewState struct {
	Nodes        []MapNode
	Edges        []MapEdge
	SelectedSlug string
	HoveredSlug  string
	Query        string
	TypeFilter   string
	Zoom         float32
	PanX         float32
	PanY         float32
	MergeAlias   string
	StatusNote   string
	lastW        float32
	lastH        float32
}

// MapActions wires Knowledge Map interactions to the app controller.
type MapActions struct {
	OnSelectNode  func(slug string)
	OnOpenWiki    func(slug string)
	OnCompileNode func(slug string)
	OnAddMerge    func(canonicalSlug, alias string)
	OnResetView   func()
}

// RenderMap renders the framed 2D Knowledge Map + inline merges.yaml curation matching ardea-workbench-b.html.
func RenderMap(c v.C, tok Tokens, st *MapViewState, act MapActions) {
	if st.Zoom <= 0 {
		st.Zoom = 1
	}
	if st.TypeFilter == "" {
		st.TypeFilter = "all"
	}

	v.Column(c).Gap(12).PadX(24).PadY(18).Grow(1).Children(func() {
		v.Row(c).Gap(8).Items(v.Center).Children(func() {
			v.Text(c, "知识地图").FontSize(15).Bold().Color(tok.Text)
			v.TextField(c, &st.Query, "", "高亮节点...").Width(170)
			if v.Button(c, "放大").Small().Ghost().Clicked() && st.Zoom < 2.2 {
				st.Zoom *= 1.15
			}
			if v.Button(c, "缩小").Small().Ghost().Clicked() && st.Zoom > 0.5 {
				st.Zoom /= 1.15
			}
			if v.Button(c, "重置").Small().Ghost().Clicked() {
				st.Zoom = 1
				st.PanX = 0
				st.PanY = 0
				if act.OnResetView != nil {
					act.OnResetView()
				}
			}
			v.Spacer(c)
			v.Text(c, fmt.Sprintf("%d 节点 · %d 连线", len(st.Nodes), len(st.Edges))).FontSize(11.5).Color(tok.TextMuted)
		})

		graphBox := v.Stack(c).Background(tok.Bg).Border(1, tok.Border).Radius(10).Clip().Grow(1)
		graphBox.Draw(func(dc *v.DrawContext) {
			szW, szH := dc.Rect.Width, dc.Rect.Height
			st.lastW, st.lastH = szW, szH
			dc.Canvas.Fill(dc.Rect, tok.Bg)

			posBySlug := make(map[string]gfx.Point, len(st.Nodes))
			for _, n := range st.Nodes {
				px, py := mapNodeTopLeft(n, st.PanX, st.PanY, st.Zoom, szW, szH)
				posBySlug[n.Slug] = gfx.Point{X: px + 64, Y: py + 16}
			}

			for _, e := range st.Edges {
				p1, ok1 := posBySlug[e.From]
				p2, ok2 := posBySlug[e.To]
				if !ok1 || !ok2 {
					continue
				}
				col := tok.Border
				w := float32(1.2)
				if e.From == st.SelectedSlug || e.To == st.SelectedSlug {
					col = tok.Accent
					w = 2.0
				}
				var pb gfx.PathBuilder
				pb.MoveTo(p1.X, p1.Y)
				pb.LineTo(p2.X, p2.Y)
				dc.Canvas.DrawPath(pb.Path(szW, szH), dc.Rect, gfx.PathStyle{
					Stroke:      col,
					StrokeWidth: w,
				})
			}
		}).Children(func() {
			w, h := st.lastW, st.lastH
			if w <= 0 || h <= 0 {
				rect := graphBox.Rect()
				w, h = rect.Width, rect.Height
			}
			if w <= 0 {
				w = 1052
			}
			if h <= 0 {
				h = 560
			}
			q := strings.ToLower(strings.TrimSpace(st.Query))
			for i, n := range st.Nodes {
				node := n
				px, py := mapNodeTopLeft(node, st.PanX, st.PanY, st.Zoom, w, h)
				bg, bd, fg := tok.Card, tok.Border, tok.Text
				icon := IconWiki
				iconCol := tok.TextMuted
				if !node.Active {
					icon = IconSparkles
				}
				if q != "" && (strings.Contains(strings.ToLower(node.Title), q) || strings.Contains(strings.ToLower(node.Slug), q)) {
					bg, bd, fg = tok.SynthBg, tok.SynthFg, tok.SynthFg
					iconCol = tok.SynthFg
				}
				if node.Slug == st.SelectedSlug {
					bg, bd, fg = tok.Accent, tok.Accent, tok.AccentFg
					iconCol = tok.AccentFg
				}
				chipCtx := c.KeyInt(i)
				chip := v.Row(chipCtx).Absolute().Left(px).Top(py).Background(bg).Border(1, bd).Radius(8).PadX(10).PadY(6).Gap(6).Items(v.Center).Hit(v.ID(chipCtx), node.Slug).Children(func() {
					v.Icon(c, icon).Size(12, 12).Color(iconCol)
					v.Text(c, TruncateLabel(orDefault(node.Title, node.Slug), 14)).FontSize(12).Bold().Color(fg)
				})
				if chip.Clicked() {
					st.SelectedSlug = node.Slug
					if act.OnSelectNode != nil {
						act.OnSelectNode(node.Slug)
					}
				}
			}
		})

		if sel := findMapNode(st.Nodes, st.SelectedSlug); sel != nil {
			badge := WikiTypeLabel(sel.PageType)
			if !sel.Active {
				badge += " (未编译)"
			}
			v.Row(c).Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(14).PadY(10).Gap(10).Items(v.Center).Children(func() {
				Pill(c, badge, tok.CardAlt, tok.TextMuted)
				v.Text(c, TruncateLabel(orDefault(sel.Title, sel.Slug), 28)).FontSize(13.5).Bold().Color(tok.Text).Grow(1)
				if v.Button(c, "按需编译此页").Icon(IconSparkles).Small().Secondary().Clicked() && act.OnCompileNode != nil {
					act.OnCompileNode(sel.Slug)
				}
				if v.Button(c, "打开 Wiki").Small().Clicked() && act.OnOpenWiki != nil {
					act.OnOpenWiki(sel.Slug)
				}
			})

			v.Column(c).Gap(6).Children(func() {
				v.Text(c, "概念合并与消歧 (merges.yaml)").FontSize(11.5).Color(tok.TextMuted)
				v.Row(c).Background(tok.Card).Border(1, tok.Border).Radius(8).PadX(12).PadY(8).Gap(8).Items(v.Center).Children(func() {
					Pill(c, "别名并入", tok.GapBg, tok.GapFg)
					v.TextField(c, &st.MergeAlias, "", "输入同义词并入「"+TruncateLabel(orDefault(sel.Title, sel.Slug), 12)+"」...").Grow(1)
					if v.Button(c, "应用").Small().Outline().Clicked() && act.OnAddMerge != nil && strings.TrimSpace(st.MergeAlias) != "" {
						act.OnAddMerge(sel.Slug, st.MergeAlias)
					}
				})
			})
		}
	})
}

func mapNodeTopLeft(n MapNode, panX, panY, zoom, w, h float32) (float32, float32) {
	px := w/2 + (n.X+panX)*zoom - 64
	py := h/2 + (n.Y+panY)*zoom - 16
	if px < 12 {
		px = 12
	}
	if py < 12 {
		py = 12
	}
	if w > 160 && px > w-150 {
		px = w - 150
	}
	if h > 60 && py > h-44 {
		py = h - 44
	}
	return px, py
}

func findMapNode(nodes []MapNode, slug string) *MapNode {
	for i := range nodes {
		if nodes[i].Slug == slug {
			return &nodes[i]
		}
	}
	return nil
}
