package export

import (
	"bytes"
	"context"
	"fmt"
	"html"
	"io"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	xhtml "golang.org/x/net/html"
)

func ExportHTML(ctx context.Context, lib *library.Library, meta storage.MetaStore, outDir string, args ...any) (*ExportResult, error) {
	opts, err := parseExportOptions(args)
	if err != nil {
		return nil, err
	}
	return exportPages(ctx, lib, meta, outDir, "html", opts)
}

const style = `body{max-width:46rem;margin:auto;padding:clamp(1rem,5vw,4rem);background:#fcfbf7;color:#233137;font:1.08rem/1.85 system-ui,sans-serif;overflow-wrap:anywhere}
h1,h2,h3{line-height:1.4;font-family:serif}h2{margin-top:2em;border-left:.25rem solid #28756c;padding:.35em .65em;background:#e8f3ef}
h2.inference{border-color:#5266a5;background:#edf0fa}h2.gap{border-color:#ac6b21;background:#fff1da}
a{color:#076963;text-underline-offset:.2em}blockquote{white-space:pre-wrap;margin:1em 0;padding-left:1em;border-left:2px solid #9eaead}
li:target{background:#fff1bc}cite,nav{font-size:.9rem}pre,table{display:block;overflow:auto}td,th{padding:.3em;border-bottom:1px solid #ddd}`

var boundary = regexp.MustCompile(`<h2>([^<]*(原文明示|跨书归纳|库中空白)[^<]*)</h2>`)
var inline = regexp.MustCompile(`\[\[([^\]|#]+)(?:#[^\]|]+)?(?:\|([^\]]+))?\]\]|\[\^(a_[\w-]+)\]`)
var markdown = goldmark.New(goldmark.WithExtensions(extension.Table, extension.Strikethrough))

func pageLink(slug, label string, index bool) string {
	path := strings.ReplaceAll(url.PathEscape(slug), ":", "%3A") + ".html"
	if slug == "index" {
		if !index {
			path = "../index.html"
		}
	} else if index {
		path = "pages/" + path
	}
	return fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(path), html.EscapeString(label))
}

func renderHTML(p model.WikiPage, pages []model.WikiPage, known map[string]bool, body string, notes []note) (string, error) {
	index := p.RelPath == "index.md"
	title := p.Frontmatter.Title
	if title == "" {
		title = p.Slug
	}
	if index {
		title = "知识地图 · Knowledge Map"
	}
	var out strings.Builder
	fmt.Fprintf(&out, `<!doctype html><html lang="zh"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title><style>%s</style></head><body>`, html.EscapeString(title), style)
	if !index {
		out.WriteString(`<nav><a href="../index.html">← 知识地图</a></nav>`)
	}
	if !strings.HasPrefix(body, "# ") {
		fmt.Fprintf(&out, "<h1>%s</h1>", html.EscapeString(title))
	}
	numbers := map[string]int{}
	for i, n := range notes {
		numbers[n.id] = i + 1
	}
	var buf bytes.Buffer
	if err := markdown.Convert([]byte(body), &buf); err != nil {
		return "", err
	}
	// Only link text nodes. Keep code literal and exclude unbundled Markdown assets.
	z := xhtml.NewTokenizer(&buf)
	literal := false
	for {
		typ := z.Next()
		if typ == xhtml.ErrorToken {
			if z.Err() != io.EOF {
				return "", z.Err()
			}
			break
		}
		tok := z.Token()
		if typ == xhtml.TextToken && !literal {
			text := html.EscapeString(tok.Data)
			out.WriteString(inline.ReplaceAllStringFunc(text, func(match string) string {
				m := inline.FindStringSubmatch(match)
				if id := m[3]; id != "" {
					if num := numbers[id]; num > 0 {
						return fmt.Sprintf(`<sup><a href="#%s">[%d]</a></sup>`, id, num)
					}
					return match
				}
				slug := strings.TrimSpace(html.UnescapeString(m[1]))
				label := html.UnescapeString(m[2])
				if label == "" {
					label = slug
				}
				if !known[slug] {
					return html.EscapeString(label)
				}
				return pageLink(slug, label, index)
			}))
			continue
		}
		if typ != xhtml.TextToken {
			switch tok.Data {
			case "code":
				literal = typ == xhtml.StartTagToken
			case "a":
				continue
			case "img":
				for _, attr := range tok.Attr {
					if attr.Key == "alt" {
						out.WriteString(html.EscapeString(attr.Val))
					}
				}
				continue
			}
		}
		out.WriteString(tok.String())
	}
	if index {
		groups := map[string][]model.WikiPage{}
		for _, q := range pages {
			if q.RelPath == "index.md" {
				continue
			}
			kind := q.Frontmatter.PageType
			if kind == "" {
				kind = "其他"
			}
			groups[kind] = append(groups[kind], q)
		}
		out.WriteString("<h2>页面目录</h2>")
		for _, kind := range slices.Sorted(maps.Keys(groups)) {
			fmt.Fprintf(&out, "<h3>%s</h3><ul>", html.EscapeString(kind))
			for _, q := range groups[kind] {
				label := q.Frontmatter.Title
				if label == "" {
					label = q.Slug
				}
				fmt.Fprintf(&out, "<li>%s</li>", pageLink(q.Slug, label, true))
			}
			out.WriteString("</ul>")
		}
	}
	if len(notes) > 0 {
		out.WriteString("<h2>引文与出处</h2><ol>")
		for _, n := range notes {
			fmt.Fprintf(&out, `<li id="%s"><blockquote>%s</blockquote><cite>%s</cite></li>`, n.id, html.EscapeString(n.quote), html.EscapeString(n.source))
		}
		out.WriteString("</ol>")
	}
	out.WriteString("</body></html>")
	return boundary.ReplaceAllStringFunc(out.String(), func(h string) string {
		class := "literal"
		if strings.Contains(h, "跨书归纳") {
			class = "inference"
		} else if strings.Contains(h, "库中空白") {
			class = "gap"
		}
		return strings.Replace(h, "<h2>", `<h2 class="`+class+`">`, 1)
	}), nil
}
