package views

import (
	"slices"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/vivaui/viva/gfx"
	v "github.com/vivaui/viva/ui"
)

var tint = gfx.RGB24(0xeff6f4)
var ink = gfx.RGB24(0x126556)

func panel(c v.C) v.Box {
	return v.Scroll(c).FillHeight().MinHeight(0).Pad(14).Gap(8).Radius(12).Background(tint)
}

func heading(c v.C, s string) { v.Text(c, s).FontSize(17).Bold().Color(ink) }

func title(p *model.WikiPage) string {
	if p.Frontmatter.Title != "" {
		return p.Frontmatter.Title
	}
	return p.Slug
}

func truncateLabel(s string, maxUnits int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r > 0x7f {
			w = 2
		}
		if units+w > maxUnits-1 {
			return s[:i] + "…"
		}
		units += w
	}
	return s
}

func choice(c v.C, label string, selected bool) bool {
	b := v.Button(c, truncateLabel(label, 24)).FillWidth()
	if !selected {
		b.Ghost()
	}
	return b.Clicked()
}

type entry struct {
	id, label string
	depth     int
}

type Graph struct {
	Tree     *pipeline.MapTree
	rows     []entry
	names    map[string]string
	pages    map[string]bool
	adjacent map[string][]string
	focus    string
	offset   int
	edges    func(*v.DrawContext)
	count    int
}

func (g *Graph) Load(tree *pipeline.MapTree, pages []model.WikiPage) {
	if tree == nil {
		tree = &pipeline.MapTree{}
	}
	old := g.focus
	*g = Graph{Tree: tree, names: map[string]string{}, pages: map[string]bool{}, adjacent: map[string][]string{}}
	g.edges = g.drawEdges
	for _, p := range pages {
		g.names[p.Slug] = title(&p)
		g.pages[p.Slug] = true
	}
	for _, x := range tree.Concepts {
		g.names[x.ConceptID] = x.Canonical
	}
	for _, t := range tree.Topics {
		g.names[t.TopicID] = t.Title
	}
	link := func(x, y string) {
		if x == y || g.names[x] == "" || g.names[y] == "" || slices.Contains(g.adjacent[x], y) {
			return
		}
		g.adjacent[x] = append(g.adjacent[x], y)
		g.adjacent[y] = append(g.adjacent[y], x)
	}
	seen := map[string]bool{}
	add := func(id string, depth int) {
		if seen[id] {
			return
		}
		seen[id] = true
		if g.names[id] == "" {
			g.names[id] = id
		}
		g.rows = append(g.rows, entry{id, g.names[id], depth})
	}
	for _, t := range tree.Topics {
		add(t.TopicID, 0)
		for _, sub := range t.Subtopics {
			g.rows = append(g.rows, entry{"", sub.Title, 1})
			for _, id := range sub.ConceptIDs {
				add(id, 2)
				link(t.TopicID, id)
			}
		}
		for _, id := range t.ConceptIDs {
			add(id, 2)
			link(t.TopicID, id)
		}
	}
	for _, x := range tree.Concepts {
		add(x.ConceptID, 0)
	}
	for _, e := range tree.Edges {
		link(e.SourceSlug, e.TargetSlug)
	}
	for _, p := range pages {
		add(p.Slug, 0)
		for _, id := range p.WikiLinks {
			link(p.Slug, id)
		}
		for _, id := range p.Frontmatter.Concepts {
			link(p.Slug, id)
		}
	}
	if len(g.rows) > 0 {
		g.focus = g.rows[0].id
	}
	if seen[old] {
		g.focus = old
	}
}

func (g *Graph) Draw(c v.C, open func(string)) {
	panel(c).Width(260).Children(func() {
		heading(c, "Topics & pages")
		for _, r := range g.rows {
			if r.id == "" {
				v.Text(c, r.label).Muted().PadX(12)
				continue
			}
			v.Row(c.Key(r.id)).FillWidth().PadX(float32(r.depth) * 9).Children(func() {
				if choice(c, r.label, r.id == g.focus) {
					g.focus = r.id
					g.offset = 0
				}
			})
		}
	})
	v.Column(c).Fill().Center().Gap(18).Children(func() {
		if g.focus == "" {
			heading(c, "No map yet")
			v.Text(c, "Run a preview build in Settings to generate topics.").Muted()
			return
		}
		id := g.focus
		all := g.adjacent[id]
		nodes := all[g.offset:min(g.offset+6, len(all))]
		width := min(float32(740), max(300, c.Bounds().Width-320))
		nodeWidth := width * .3
		// Node buttons and path endpoints share the same local coordinate system.
		g.count = len(nodes)
		v.Row(c).Size(width, 356).Draw(g.edges).Children(func() {
			v.Button(c.Key("center"), g.names[id]).Absolute().Left((width-nodeWidth)/2).Top(160).Size(nodeWidth, 36)
			for i, n := range nodes {
				if v.Button(c.Key(n), g.names[n]).Outline().Absolute().Left(nodeX(i, width)).Top(nodeY(i, len(nodes))).Size(nodeWidth, 36).Clicked() {
					g.focus = n
					g.offset = 0
				}
			}
		})
		if len(all) > 6 && v.Button(c, "More neighbors").Ghost().Clicked() {
			g.offset += 6
			if g.offset >= len(all) {
				g.offset = 0
			}
		}
		if v.Button(c, "Open Wiki").Disabled(!g.pages[id]).Clicked() {
			open(id)
		}
	})
}

func nodeX(i int, width float32) float32 { return float32(i%2) * width * .7 }

func nodeY(i, count int) float32 { return 160 + 106*float32(i/2) - 53*float32((count-1)/2) }

func (g *Graph) drawEdges(d *v.DrawContext) {
	if g.count == 0 {
		return
	}
	width := d.Rect.Width
	path := d.Canvas.PathBuilder()
	for i := range g.count {
		path.MoveTo(width/2, 178)
		path.LineTo(nodeX(i, width)+width*.15, nodeY(i, g.count)+18)
	}
	d.Canvas.DrawPath(path.Path(width, 356), d.Rect, gfx.PathStyle{Stroke: gfx.RGB24(0x85afa5), StrokeWidth: 2})
}
