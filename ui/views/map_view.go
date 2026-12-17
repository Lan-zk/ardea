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
}

// MapActions wires Knowledge Map interactions to the app controller.
type MapActions struct {
	OnSelectNode  func(slug string)
	OnOpenWiki    func(slug string)
	OnCompileNode func(slug string)
	OnAddMerge    func(canonicalSlug, alias string)
	OnResetView   func()
}

// RenderMap renders the 2D vector Knowledge Map with inline merges.yaml curation.
func RenderMap(c v.C, tok Tokens, st *MapViewState, act MapActions) {
	if st.Zoom <= 0 {
		st.Zoom = 1
	}
	if st.TypeFilter == "" {
		st.TypeFilter = "all"
	}

	v.Column(c).Gap(tok.Gap).Pad(14).Grow(1).Children(func() {
		v.Row(c).Gap(8).Items(v.Center).Children(func() {
			v.Text(c, "知识地图").FontSize(16).Bold().Color(tok.Text)
			v.TextField(c, &st.Query, "", "高亮节点...").Width(180)
			if v.Button(c, "放大").Small().Ghost().Clicked() && st.Zoom < 2.4 {
				st.Zoom *= 1.18
			}
			if v.Button(c, "缩小").Small().Ghost().Clicked() && st.Zoom > 0.45 {
				st.Zoom /= 1.18
			}
			if v.Button(c, "重置视角").Small().Ghost().Clicked() {
				st.Zoom = 1
				st.PanX = 0
				st.PanY = 0
				if act.OnResetView != nil {
					act.OnResetView()
				}
			}
			v.Spacer(c)
			Pill(c, fmt.Sprintf("%d 节点 · %d 连线", len(st.Nodes), len(st.Edges)), tok.CardAlt, tok.TextMuted)
		})

		graphBox := v.Stack(c).Background(tok.Surface).Border(1, tok.BorderSub).Radius(tok.Radius).Clip().Grow(1)
		graphBox.Draw(func(dc *v.DrawContext) {
			szW, szH := dc.Rect.Width, dc.Rect.Height
			dc.Canvas.Fill(dc.Rect, tok.Surface)

			posBySlug := make(map[string]gfx.Point, len(st.Nodes))
			for _, n := range st.Nodes {
				px := szW/2 + (n.X+st.PanX)*st.Zoom
				py := szH/2 + (n.Y+st.PanY)*st.Zoom
				posBySlug[n.Slug] = gfx.Point{X: px, Y: py}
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
			rect := graphBox.Rect()
			w, h := rect.Width, rect.Height
			if w <= 0 {
				w = 780
			}
			if h <= 0 {
				h = 460
			}
			q := strings.ToLower(strings.TrimSpace(st.Query))
			for i, n := range st.Nodes {
				node := n
				px := w/2 + (node.X+st.PanX)*st.Zoom - 48
				py := h/2 + (node.Y+st.PanY)*st.Zoom - 16
				if px < 8 || py < 8 || px > w-110 || py > h-40 {
					continue
				}
				bg, bd := tok.Card, tok.Border
				if !node.Active {
					bg = tok.CardAlt
				}
				if node.Preview {
					bd = tok.Amber
				}
				if q != "" && (strings.Contains(strings.ToLower(node.Title), q) || strings.Contains(strings.ToLower(node.Slug), q)) {
					bg, bd = tok.BlueSoft, tok.Blue
				}
				if node.Slug == st.SelectedSlug {
					bg, bd = tok.AccentSoft, tok.Accent
				}
				chipCtx := c.KeyInt(i)
				chip := v.Row(chipCtx).At(px, py).Background(bg).Border(1, bd).Radius(999).PadX(10).PadY(5).Hit(v.ID(chipCtx), node.Slug).Children(func() {
					v.Text(c, TruncateLabel(orDefault(node.Title, node.Slug), 12)).FontSize(11).Bold().Color(tok.Text)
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
			statusText := fmt.Sprintf("关联度 %d · 原典锚定 %.0f%%", sel.Degree, sel.AnchorRatio*100)
			if !sel.Active {
				statusText += " · 尚未生成 Wiki 页面"
			}
			v.Row(c).Background(tok.Card).Border(1, tok.BorderSub).Radius(tok.Radius).PadX(12).PadY(10).Gap(8).Items(v.Center).Children(func() {
				v.Column(c).Gap(3).Grow(1).Children(func() {
					v.Row(c).Gap(8).Items(v.Center).Children(func() {
						Pill(c, WikiTypeLabel(sel.PageType), tok.AccentSoft, tok.AccentText)
						v.Text(c, TruncateLabel(orDefault(sel.Title, sel.Slug), 28)).FontSize(14).Bold().Color(tok.Text)
					})
					v.Text(c, statusText).FontSize(11).Color(tok.TextMuted)
				})
				v.TextField(c, &st.MergeAlias, "", "输入同义词并入 merges.yaml...").Width(210)
				if v.Button(c, "合并别名").Small().Secondary().Clicked() && act.OnAddMerge != nil && strings.TrimSpace(st.MergeAlias) != "" {
					act.OnAddMerge(sel.Slug, st.MergeAlias)
				}
				if v.Button(c, "按需编译").Small().Ghost().Clicked() && act.OnCompileNode != nil {
					act.OnCompileNode(sel.Slug)
				}
				if v.Button(c, "打开 Wiki").Small().Clicked() && act.OnOpenWiki != nil {
					act.OnOpenWiki(sel.Slug)
				}
			})
		}
	})
}

func findMapNode(nodes []MapNode, slug string) *MapNode {
	for i := range nodes {
		if nodes[i].Slug == slug {
			return &nodes[i]
		}
	}
	return nil
}
