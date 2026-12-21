package parser

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/model"
	"golang.org/x/net/html"
)

type EPUBParser struct{}

func (EPUBParser) Name() string             { return "epub" }
func (EPUBParser) Supports(ext string) bool { return strings.EqualFold(ext, ".epub") }

type manifestItem struct {
	ID         string `xml:"id,attr"`
	Href       string `xml:"href,attr"`
	Properties string `xml:"properties,attr"`
	Media      string `xml:"media-type,attr"`
}
type epubContributor struct {
	Name string `xml:",chardata"`
	Role string `xml:"role,attr"`
}
type epubPackage struct {
	Title        string            `xml:"metadata>title"`
	Creators     []epubContributor `xml:"metadata>creator"`
	Contributors []epubContributor `xml:"metadata>contributor"`
	Language     string            `xml:"metadata>language"`
	Items        []manifestItem    `xml:"manifest>item"`
	Spine        []struct {
		ID string `xml:"idref,attr"`
	} `xml:"spine>itemref"`
}

func epubTarget(file, href string) string {
	u, err := url.Parse(href)
	if err != nil || u.IsAbs() {
		return ""
	}
	if u.Path != "" {
		file = path.Join(path.Dir(file), u.Path)
	}
	if u.Fragment != "" {
		return file + "#" + u.Fragment
	}
	return file
}
func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

var epubMarker = regexp.MustCompile(`^(?:\[[0-9]+\]|\([0-9]+\)|[①-⑳]|[0-9]{1,3})$`)

func noteLink(n *html.Node) bool {
	if n.Type != html.ElementNode || n.Data != "a" {
		return false
	}
	if strings.Contains(attr(n, "epub:type"), "noteref") ||
		strings.Contains(attr(n, "role"), "doc-noteref") ||
		strings.Contains(strings.ToLower(attr(n, "class")), "note") {
		return true
	}
	_, frag, ok := strings.Cut(attr(n, "href"), "#")
	if !ok || frag == "" {
		return false
	}
	return strings.HasPrefix(frag, "fn") || strings.HasPrefix(frag, "note") ||
		n.Parent != nil && n.Parent.Data == "sup" || epubMarker.MatchString(epubText(n))
}

func epubNote(n *html.Node) bool {
	types := strings.Fields(attr(n, "epub:type"))
	return slices.Contains(types, "footnote") || n.Data == "aside" && (slices.Contains(types, "endnote") || slices.Contains(types, "note") || strings.Contains(attr(n, "role"), "doc-footnote"))
}

func epubText(n *html.Node) string {
	return epubBodyText(n, nil)
}

func epubBodyText(n *html.Node, skip map[*html.Node]bool) string {
	var s strings.Builder
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			s.WriteString(node.Data)
			return
		}
		if node != n && (skip[node] || noteLink(node) || epubNote(node)) {
			return
		}
		if node.Data == "br" || node.Data == "p" && s.Len() > 0 {
			s.WriteByte('\n')
		}
		for c := range node.ChildNodes() {
			walk(c)
		}
	}
	walk(n)
	return strings.TrimSpace(s.String())
}
func epubTOC(root *html.Node, file string, heads map[string]outline) {
	for n := range root.Descendants() {
		if n.Data != "a" && n.Data != "content" {
			continue
		}
		level := 0
		href, title := attr(n, "href"), epubText(n)
		if n.Data == "content" {
			href = attr(n, "src")
			for c := range n.Parent.ChildNodes() {
				if c.Data == "navlabel" {
					title = epubText(c)
					break
				}
			}
		}
		for p := n.Parent; p != nil; p = p.Parent {
			if p.Data == "li" || p.Data == "navpoint" {
				level++
			}
			if p.Data == "nav" && attr(p, "epub:type") != "" && attr(p, "epub:type") != "toc" {
				href = ""
				break
			}
		}
		if href != "" && title != "" {
			heads[epubTarget(file, href)] = outline{title, max(1, level)}
		}
	}
}

const (
	maxEPUBEntries    = 4096
	maxEPUBEntryBytes = int64(64 << 20)
	maxEPUBTotalBytes = int64(256 << 20)
	maxEPUBZipRatio   = uint64(100)
)

func (p EPUBParser) Parse(ctx context.Context, o ParseOptions) (*model.CanonicalDocument, error) {
	z, err := zip.OpenReader(o.SourcePath)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	if len(z.File) > maxEPUBEntries {
		return nil, fmt.Errorf("EPUB contains too many zip entries (%d > %d)", len(z.File), maxEPUBEntries)
	}
	var declaredTotal uint64
	for _, f := range z.File {
		if f.UncompressedSize64 > uint64(maxEPUBEntryBytes) {
			return nil, fmt.Errorf("EPUB entry too large: %s (%d bytes)", f.Name, f.UncompressedSize64)
		}
		if f.CompressedSize64 > 0 && f.UncompressedSize64 > 1<<20 && f.UncompressedSize64/f.CompressedSize64 > maxEPUBZipRatio {
			return nil, fmt.Errorf("EPUB entry compression ratio suspiciously high: %s", f.Name)
		}
		declaredTotal += f.UncompressedSize64
		if declaredTotal > uint64(maxEPUBTotalBytes) {
			return nil, fmt.Errorf("EPUB total declared size exceeds limit (%d bytes)", maxEPUBTotalBytes)
		}
	}
	var readTotal int64
	read := func(file string, v any) error {
		r, err := z.Open(file)
		if err != nil {
			return err
		}
		defer r.Close()
		rem := maxEPUBTotalBytes - readTotal
		if rem <= 0 {
			return fmt.Errorf("EPUB total decompressed size exceeds %d bytes", maxEPUBTotalBytes)
		}
		capBytes := min(maxEPUBEntryBytes, rem)
		limited := &io.LimitedReader{R: r, N: capBytes + 1}
		err = xml.NewDecoder(limited).Decode(v)
		readBytes := (capBytes + 1) - limited.N
		readTotal += readBytes
		if readBytes > capBytes {
			return fmt.Errorf("EPUB XML resource too large: %s", file)
		}
		return err
	}
	var container struct {
		Root struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := read("META-INF/container.xml", &container); err != nil {
		return nil, err
	}
	opf := container.Root.Path
	var pkg epubPackage
	if err := read(opf, &pkg); err != nil {
		return nil, err
	}
	if len(pkg.Spine) == 0 {
		return nil, fmt.Errorf("empty EPUB spine")
	}
	d := document(o, p.Name())
	if o.TitleOverride == "" && pkg.Title != "" {
		d.Book.Title = pkg.Title
	}
	var authors []string
	var contribs []model.Contributor
	for _, c := range pkg.Creators {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			continue
		}
		role := normalizeEPUBRole(c.Role, "author")
		contribs = append(contribs, model.Contributor{Name: name, Role: role})
		if role == "author" {
			authors = append(authors, name)
		}
	}
	for _, c := range pkg.Contributors {
		name := strings.TrimSpace(c.Name)
		if name == "" {
			continue
		}
		role := normalizeEPUBRole(c.Role, "contributor")
		contribs = append(contribs, model.Contributor{Name: name, Role: role})
	}
	if len(contribs) > 0 {
		d.Book.Contributors = contribs
	}
	if o.AuthorOverride == "" && len(authors) > 0 {
		d.Book.Author = strings.Join(authors, ", ")
	}
	d.Book.Language = pkg.Language
	files := map[string]string{}
	mediaByID := map[string]string{}
	navFiles := map[string]bool{}
	roots := map[string]*html.Node{}
	heads := map[string]outline{}
	targets := map[string]bool{}
	var order []string
	for _, item := range pkg.Items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file := epubTarget(opf, item.Href)
		files[item.ID] = file
		mediaByID[item.ID] = item.Media
		nav := strings.Contains(" "+item.Properties+" ", " nav ") || item.Media == "application/x-dtbncx+xml" || path.Ext(file) == ".ncx"
		if nav {
			navFiles[file] = true
		}
		if !nav && !strings.Contains(item.Media, "html") && !strings.HasSuffix(file, "html") && path.Ext(file) != ".htm" {
			continue
		}
		r, err := z.Open(file)
		if err != nil {
			return nil, err
		}
		rem := maxEPUBTotalBytes - readTotal
		if rem <= 0 {
			r.Close()
			return nil, fmt.Errorf("EPUB total decompressed size exceeds %d bytes", maxEPUBTotalBytes)
		}
		capBytes := min(maxEPUBEntryBytes, rem)
		limited := &io.LimitedReader{R: r, N: capBytes + 1}
		root, err := html.Parse(limited)
		r.Close()
		readBytes := (capBytes + 1) - limited.N
		readTotal += readBytes
		if err != nil {
			return nil, err
		}
		if readBytes > capBytes {
			return nil, fmt.Errorf("EPUB resource too large: %s", file)
		}
		if nav {
			epubTOC(root, file, heads)
			continue
		}
		roots[file] = root
		order = append(order, file)
		for n := range root.Descendants() {
			if noteLink(n) {
				targets[epubTarget(file, attr(n, "href"))] = true
			}
		}
	}
	// Resolve even forward references and notes in non-spine resources.
	notes := map[string]string{}
	skip := map[*html.Node]bool{}
	for _, file := range order {
		for n := range roots[file].Descendants() {
			key := file + "#" + attr(n, "id")
			// Numeric backlinks often point to the reference anchor itself.
			// Guard against chapter-level cross-references by rejecting large multi-paragraph containers.
			if epubNote(n) || (targets[key] && n.Data != "a" && isShortEPUBNoteContainer(n)) {
				note := addBlock(d, model.BlockFootnote, epubText(n), 0, "")
				notes[key] = note.BlockID
				skip[n] = true
			}
		}
	}
	for _, ref := range pkg.Spine {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file := files[ref.ID]
		root := roots[file]
		if root == nil {
			if file == "" {
				return nil, fmt.Errorf("missing spine item %q", ref.ID)
			}
			if !navFiles[file] {
				d.Warnings = append(d.Warnings, fmt.Sprintf("skipped unsupported EPUB spine item %q (%s, media=%s)", ref.ID, file, mediaByID[ref.ID]))
			}
			continue
		}
		if h, ok := heads[file]; ok {
			addBlock(d, model.BlockHeading, h.title, h.level, "")
		}
		var visit func(*html.Node)
		visit = func(n *html.Node) {
			if n.Type == html.TextNode || skip[n] || n.Data == "head" || n.Data == "script" || n.Data == "style" {
				return
			}
			id := attr(n, "id")
			if h, ok := heads[file+"#"+id]; ok {
				addBlock(d, model.BlockHeading, h.title, h.level, "")
			}
			kind, level := model.BlockParagraph, 0
			switch n.Data {
			case "h1", "h2", "h3", "h4", "h5", "h6":
				kind = model.BlockHeading
				level = int(n.Data[1] - '0')
			case "blockquote":
				kind = model.BlockQuote
			case "p", "li", "pre":
			default:
				if (n.Data == "div" || n.Data == "td" || n.Data == "th") && hasOnlyInlineOrTextChildren(n) {
					if raw := epubBodyText(n, skip); raw != "" {
						b := addBlock(d, model.BlockParagraph, raw, 0, "")
						for link := range n.Descendants() {
							if link.Data != "a" {
								continue
							}
							key := epubTarget(file, attr(link, "href"))
							if note := notes[key]; note != "" {
								b.FootnoteRefs = append(b.FootnoteRefs, model.FootnoteRef{Label: epubText(link), FootnoteID: note})
							}
						}
					}
					return
				}
				for c := range n.ChildNodes() {
					visit(c)
				}
				return
			}
			raw := epubBodyText(n, skip)
			if raw == "" {
				return
			}
			if kind == model.BlockHeading && len(d.Blocks) > 0 {
				prev := d.Blocks[len(d.Blocks)-1]
				if prev.Kind == kind && prev.RawText == raw {
					return
				}
			}
			b := addBlock(d, kind, raw, level, "")
			for link := range n.Descendants() {
				if link.Data != "a" {
					continue
				}
				key := epubTarget(file, attr(link, "href"))
				if note := notes[key]; note != "" {
					b.FootnoteRefs = append(b.FootnoteRefs, model.FootnoteRef{Label: epubText(link), FootnoteID: note})
				}
			}
		}
		visit(root)
	}
	return finish(d, o), nil
}

func isShortEPUBNoteContainer(n *html.Node) bool {
	pCount := 0
	for c := range n.Descendants() {
		if c.Type == html.ElementNode && (c.Data == "p" || c.Data == "div") {
			pCount++
			if pCount > 3 {
				return false
			}
		}
	}
	return utf8.RuneCountInString(epubText(n)) <= 1500
}

func hasOnlyInlineOrTextChildren(n *html.Node) bool {
	hasText := false
	for c := range n.ChildNodes() {
		if c.Type == html.TextNode && strings.TrimSpace(c.Data) != "" {
			hasText = true
			continue
		}
		if c.Type == html.ElementNode {
			switch c.Data {
			case "span", "a", "em", "i", "strong", "b", "u", "sup", "sub", "br", "code", "small":
				if strings.TrimSpace(epubText(c)) != "" {
					hasText = true
				}
			default:
				return false
			}
		}
	}
	return hasText
}

func normalizeEPUBRole(raw, fallback string) string {
	role := strings.ToLower(strings.TrimSpace(raw))
	switch role {
	case "", "aut":
		if fallback != "" {
			return fallback
		}
		return "author"
	case "author":
		return "author"
	case "trl", "translator":
		return "translator"
	case "edt", "editor":
		return "editor"
	case "aui", "aft", "preface_author":
		return "preface_author"
	default:
		return role
	}
}
