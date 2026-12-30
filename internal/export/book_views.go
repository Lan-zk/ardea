package export

import (
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
)

type outlineNode struct {
	model.MindmapNode
	depth int
}

// Only ParentID defines the outline. Cross-branch edges can be cyclic.
func outline(m model.BookMindmap) ([]outlineNode, error) {
	const maxOutlineDepth = 64
	children := make(map[string][]model.MindmapNode)
	ids := make(map[string]bool)
	for _, n := range m.Nodes {
		if n.ID == "" || ids[n.ID] {
			return nil, fmt.Errorf("missing or duplicate mindmap node ID %q", n.ID)
		}
		ids[n.ID] = true
		children[n.ParentID] = append(children[n.ParentID], n)
	}
	// Iterative pre-order walk. Cross-branch edges may be cyclic, but ParentID
	// may not; a visited set and depth bound turn a parent cycle or runaway
	// depth into an explicit error instead of unbounded recursion.
	type outlineFrame struct {
		node  *model.MindmapNode
		id    string
		depth int
	}
	visited := make(map[string]bool, len(m.Nodes))
	var out []outlineNode
	stack := []outlineFrame{{id: ""}}
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if f.node != nil {
			if visited[f.id] {
				return nil, fmt.Errorf("mindmap parent cycle at node %q", f.id)
			}
			if f.depth > maxOutlineDepth {
				return nil, fmt.Errorf("mindmap outline exceeds maximum depth %d at node %q", maxOutlineDepth, f.id)
			}
			visited[f.id] = true
			out = append(out, outlineNode{*f.node, f.depth})
		}
		kids := children[f.id]
		childDepth := f.depth
		if f.node != nil {
			childDepth = f.depth + 1
		}
		for i := len(kids) - 1; i >= 0; i-- {
			n := kids[i]
			stack = append(stack, outlineFrame{node: &n, id: n.ID, depth: childDepth})
		}
	}
	if len(visited) != len(m.Nodes) {
		return nil, fmt.Errorf("mindmap has a missing parent or parent cycle")
	}
	return out, nil
}

func publishedSlug(slug string, p model.PublicationStatus) string {
	if !p.Published {
		return ""
	}
	if slug == "" {
		slug = p.WikiSlug
	}
	if slug == "" {
		slug = p.HubSlug
	}
	if strings.ContainsAny(slug, "/\\[]|#^\r\n:") || slug == "." || slug == ".." {
		return ""
	}
	return slug
}

var mdEscaper = strings.NewReplacer("\\", "\\\\", "|", "\\|", "[", "\\[", "]", "\\]", "*", "\\*", "`", "\\`", "<", "&lt;", ">", "&gt;", "\r", " ", "\n", " ")

func evidenceText(text string, unitIDs, anchorIDs []string, s model.FiveDimStatus, display model.ReaderDisplayBadge, ctx model.ScopeDisplayContext) string {
	badge := model.SynthesizeReaderDisplay(s, ctx)
	// Cached display text cannot override a newer review or a missing citation.
	if badge.Group == "unexamined_or_lexical_only" && display.Label != "" && display.Group != "verified_evidence" && !s.Coverage.IndexOnly && !s.Coverage.LexicalIndexed && !s.Coverage.Parsed {
		badge = display
	}
	if badge.Group == "verified_evidence" && len(anchorIDs) == 0 && len(unitIDs) == 0 {
		badge.Label = "引用缺失"
	}
	parts := []string{}
	if text != "" {
		parts = append(parts, text)
	}
	parts = append(parts, badge.Label)
	if len(unitIDs) > 0 {
		parts = append(parts, "单元 "+strings.Join(unitIDs, "、"))
	}
	if len(anchorIDs) > 0 {
		parts = append(parts, "原据 "+strings.Join(anchorIDs, "、"))
	}
	return strings.Join(parts, " · ")
}

func nodeText(n model.MindmapNode, canvas bool) string {
	if n.NodeKind == "structural_group" {
		label := n.Title
		if n.Display.Label != "" && n.Display.Group != "verified_evidence" {
			label += " · " + n.Display.Label
		}
		return mdEscaper.Replace(label)
	}
	text := mdEscaper.Replace(evidenceText(n.Title, n.UnitIDs, n.AnchorIDs, n.Status, n.Display, model.ScopeDisplayContext{}))
	slug := publishedSlug(n.WikiSlug, n.Status.Publication)
	if slug == "" {
		return text + " · 未发布 / 不可跳转"
	}
	if canvas {
		return text + " · [[" + slug + "]]"
	}
	return text + " · [" + mdEscaper.Replace(slug) + "](sources/" + url.PathEscape(slug) + ".md)"
}

type canvasNode struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Text   string `json:"text"`
}

type canvasEdge struct {
	ID    string `json:"id"`
	From  string `json:"fromNode"`
	To    string `json:"toNode"`
	Label string `json:"label,omitempty"`
}

func ExportMindmapCanvas(m model.BookMindmap) ([]byte, error) {
	ordered, err := outline(m)
	if err != nil {
		return nil, err
	}
	nodes := make([]canvasNode, 0, len(ordered))
	edges := make([]canvasEdge, 0, len(m.Edges))
	ids := map[string]bool{}
	for i, n := range ordered {
		ids[n.ID] = true
		nodes = append(nodes, canvasNode{n.ID, "text", n.depth * 440, i * 200, 400, 168, nodeText(n.MindmapNode, true)})
		if n.ParentID != "" {
			edges = append(edges, canvasEdge{model.MintPersistentID("branch", n.ParentID, n.ID), n.ParentID, n.ID, ""})
		}
	}
	for _, e := range m.Edges {
		id := e.ID
		if id == "" {
			id = model.MintPersistentID("edge", e.FromID, e.Relation, e.ToID)
		}
		label := e.Relation
		if len(e.AnchorIDs) > 0 {
			label += " · " + strings.Join(e.AnchorIDs, "、")
		}
		edges = append(edges, canvasEdge{id, e.FromID, e.ToID, label})
	}
	edgeIDs := map[string]bool{}
	for _, e := range edges {
		if !ids[e.From] || !ids[e.To] || edgeIDs[e.ID] {
			return nil, fmt.Errorf("invalid or duplicate mindmap edge %q", e.ID)
		}
		edgeIDs[e.ID] = true
	}
	return json.Marshal(map[string]any{"nodes": nodes, "edges": edges})
}

func ExportMindmapMarkmap(m model.BookMindmap) string {
	var out strings.Builder
	fmt.Fprintf(&out, "# %s\n\n", mdEscaper.Replace(m.Title))
	ordered, err := outline(m)
	if err != nil {
		out.WriteString("- 目录层级待核对，以下按原顺序列出\n")
		for _, n := range m.Nodes {
			ordered = append(ordered, outlineNode{n, 0})
		}
	}
	for _, n := range ordered {
		fmt.Fprintf(&out, "%s- %s\n", strings.Repeat("  ", n.depth), nodeText(n.MindmapNode, false))
	}
	return out.String()
}

type cellKey struct{ row, col string }

// Keep declared axes (including wholly empty rows), then include any
// additional coordinates in source order. Multiple observations may coexist.
func matrixIndex(m model.BookMatrix) ([]string, []string, map[cellKey][]model.MatrixCell) {
	var rows, cols []string
	seenRows, seenCols := map[string]bool{}, map[string]bool{}
	add := func(keys *[]string, seen map[string]bool, k string) {
		if !seen[k] {
			*keys = append(*keys, k)
			seen[k] = true
		}
	}
	for _, r := range m.Rows {
		add(&rows, seenRows, r)
	}
	for _, c := range m.Columns {
		add(&cols, seenCols, c)
	}
	cells := map[cellKey][]model.MatrixCell{}
	for _, c := range m.Cells {
		add(&rows, seenRows, c.RowKey)
		add(&cols, seenCols, c.ColKey)
		key := cellKey{c.RowKey, c.ColKey}
		cells[key] = append(cells[key], c)
	}
	return rows, cols, cells
}

func renderCells(cells []model.MatrixCell, rev string, asHTML bool) string {
	if len(cells) == 0 {
		return "—"
	}
	var values []string
	for _, c := range cells {
		if c.ScopeNote.RevisionID == "" {
			c.ScopeNote.RevisionID = rev
		}
		text := evidenceText(c.Text, c.UnitIDs, c.AnchorIDs, c.Status, c.Display, c.ScopeNote)
		slug := publishedSlug(c.WikiSlug, c.Status.Publication)
		if asHTML {
			text = html.EscapeString(text)
			if slug != "" {
				text += " · " + pageLink(slug, slug, true)
			}
		} else {
			text = mdEscaper.Replace(text)
			if slug != "" {
				text += " · [[" + slug + "]]"
			}
		}
		if slug == "" && (len(c.UnitIDs) > 0 || len(c.AnchorIDs) > 0) {
			text += " · 未发布 / 不可跳转"
		}
		values = append(values, text)
	}
	return strings.Join(values, "<br>")
}

func ExportMatrixMarkdown(m model.BookMatrix) string {
	rows, cols, cells := matrixIndex(m)
	var out strings.Builder
	fmt.Fprintf(&out, "# %s\n\n| |", mdEscaper.Replace(m.Title))
	for _, col := range cols {
		fmt.Fprintf(&out, " %s |", mdEscaper.Replace(col))
	}
	out.WriteString("\n|" + strings.Repeat(" --- |", len(cols)+1) + "\n")
	for _, row := range rows {
		fmt.Fprintf(&out, "| %s |", mdEscaper.Replace(row))
		for _, col := range cols {
			fmt.Fprintf(&out, " %s |", renderCells(cells[cellKey{row, col}], m.RevisionID, false))
		}
		out.WriteByte('\n')
	}
	return out.String()
}

func ExportMatrixHTML(m model.BookMatrix) string {
	rows, cols, cells := matrixIndex(m)
	var out strings.Builder
	title := html.EscapeString(m.Title)
	fmt.Fprintf(&out, `<!doctype html><html lang="zh"><head><meta charset="utf-8"><title>%s</title><style>%s</style></head><body><table><caption>%s</caption><thead><tr><th></th>`, title, style, title)
	for _, col := range cols {
		fmt.Fprintf(&out, `<th scope="col">%s</th>`, html.EscapeString(col))
	}
	out.WriteString("</tr></thead><tbody>")
	for _, row := range rows {
		fmt.Fprintf(&out, `<tr><th scope="row">%s</th>`, html.EscapeString(row))
		for _, col := range cols {
			fmt.Fprintf(&out, "<td>%s</td>", renderCells(cells[cellKey{row, col}], m.RevisionID, true))
		}
		out.WriteString("</tr>")
	}
	out.WriteString("</tbody></table></body></html>")
	return out.String()
}
