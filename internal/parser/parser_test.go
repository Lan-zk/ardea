package parser

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/model"
)

func parseFixture(t *testing.T, ext string, data []byte) *model.CanonicalDocument {
	t.Helper()
	file := filepath.Join(t.TempDir(), "book."+ext)
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	d, err := NewDefaultRegistry().Parse(t.Context(), ParseOptions{BookID: "b", RevisionID: "r", SourcePath: file})
	if err != nil {
		t.Fatal(err)
	}
	if err := validatePlugin(d, ParseOptions{}); err != nil {
		t.Fatal(err)
	}
	return d
}
func TestTXT(t *testing.T) {
	d := parseFixture(t, "txt", []byte("第一章 开头\r\n一二\n\n三四\n\nChapter II\nHello world"))
	if len(d.Sections) != 2 || d.Blocks[3].Kind != model.BlockHeading || d.Blocks[4].NormText != "Helloworld" {
		t.Fatal(d)
	}
	d.Blocks = nil
	d.Sections = nil
	for range 10 {
		addBlock(d, model.BlockParagraph, strings.Repeat("文", 1000), 0, "")
	}
	Sectionize(d, 0, 0)
	if len(d.Sections) != 2 || d.Sections[1].RuneCount != 5000 || d.Blocks[5].SectionID != d.Sections[1].SectionID {
		t.Fatal(d.Sections)
	}
}
func checkNote(t *testing.T, d *model.CanonicalDocument) {
	t.Helper()
	if len(d.Footnotes) != 1 || d.Footnotes[0].RawText != "A note." || len(d.Blocks) < 2 || len(d.Blocks[1].FootnoteRefs) != 1 || d.Blocks[1].FootnoteRefs[0].FootnoteID != d.Footnotes[0].BlockID || d.Footnotes[0].RefByBlockID != d.Blocks[1].BlockID {
		t.Fatalf("%+v", d)
	}
}
func TestMarkdown(t *testing.T) {
	d := parseFixture(t, "markdown", []byte("# Title\n\nSome **text**[^3].\n\n> Quote\n\n[^3]: A note.\n"))
	checkNote(t, d)
	if len(d.Blocks) != 3 || d.Blocks[2].Kind != model.BlockQuote || d.Blocks[1].RawText != "Some text." {
		t.Fatal(d.Blocks)
	}
}
func TestEPUB(t *testing.T) {
	for i, body := range []string{
		`<p>Text<a epub:type="noteref" href="#fn1">1</a></p><aside epub:type="footnote" id="fn1"><p>A note.</p></aside>`,
		`<p>Text<sup><a href="#fn1">①</a></sup></p><ol><li id="fn1">A note.</li></ol>`,
		`<p>Text<a class="duokan-footnote" href="#x">注</a></p><li id="x">A note.</li>`,
		`<p>Text<sup><a href="#x">注</a></sup></p><dd id="x">A note.</dd>`,
		`<p>Text<a href="#x">①</a></p><div id="x">A note.</div>`,
		`<p>Text<a role="doc-noteref" href="#x">注</a></p><aside role="doc-footnote" id="x">A note.</aside>`,
	} {
		nav := i%2 == 0
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		write := func(name, content string) {
			w, err := z.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(content)); err != nil {
				t.Fatal(err)
			}
		}
		write("META-INF/container.xml", `<container><rootfiles><rootfile full-path="OPS/book.opf"/></rootfiles></container>`)
		item := `<item id="nav" href="toc.xhtml" properties="nav"/>`
		if nav {
			write("OPS/toc.xhtml", `<nav epub:type="toc"><ol><li><a href="c.xhtml">Intro</a></li></ol></nav>`)
		} else {
			item = `<item id="nav" href="toc.ncx"/>`
			write("OPS/toc.ncx", `<ncx><navMap><navPoint><navLabel><text>Intro</text></navLabel><content src="c.xhtml"/></navPoint></navMap></ncx>`)
		}
		write("OPS/book.opf", `<package><metadata><dc:title>Sample</dc:title></metadata><manifest>`+item+`<item id="c" href="c.xhtml"/></manifest><spine><itemref idref="c"/></spine></package>`)
		write("OPS/c.xhtml", "<body>"+body+"</body>")
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		d := parseFixture(t, "epub", buf.Bytes())
		checkNote(t, d)
		if d.Book.Title != "Sample" || d.Sections[0].Title != "Intro" || len(d.Blocks) != 2 || d.Blocks[1].RawText != "Text" || d.Footnotes[0].SectionID != d.Blocks[1].SectionID {
			t.Fatal(d)
		}
	}
}
func TestPDFium(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	stream := "BT /F1 12 Tf 30 100 Td (Hello PDF) Tj ET\n"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R /Outlines 6 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 200] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(stream), stream),
		"<< /Type /Outlines /First 7 0 R /Last 7 0 R /Count 1 >>",
		"<< /Title (Start) /Parent 6 0 R /Dest [3 0 R /Fit] >>",
	}
	var offsets []int
	for i, obj := range objs {
		offsets = append(offsets, buf.Len())
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", i+1, obj)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&buf, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	d := parseFixture(t, "pdf", buf.Bytes())
	if len(d.Blocks) != 2 || d.Sections[0].Title != "Start" || d.Blocks[1].RawText != "Hello PDF" || d.Blocks[1].PageLabel != "p. 1" || len(d.Warnings) == 0 {
		t.Fatal(d)
	}
	d.Blocks = nil
	pdfBlocks(d, [][]string{{"Header", "Hello", "Footer"}, {"Header", "world.", "Footer"}}, nil)
	if len(d.Blocks) != 1 || d.Blocks[0].RawText != "Hello world." {
		t.Fatal(d.Blocks)
	}
}
func TestPlugin(t *testing.T) {
	d := parseFixture(t, "txt", []byte("Hello"))
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	script := `read -r a
case "$a" in *plugin.describe*) ;; *) exit 1;; esac
echo '{"jsonrpc":"2.0","id":1,"result":{"name":"mock"}}'
read -r b
case "$b" in *plugin.parse*) ;; *) exit 1;; esac
echo working >&2
echo '{"jsonrpc":"2.0","id":2,"result":` + string(data) + `}'`
	p := NewStdioPlugin("mock", model.PluginEntry{Command: "/bin/sh", Args: []string{"-c", script}})
	var progress string
	got, err := p.Parse(t.Context(), ParseOptions{BookID: "b", RevisionID: "r", ProgressFn: func(_ int, s string) { progress = s }})
	if err != nil || got.Blocks[0].RawText != "Hello" || progress != "working" {
		t.Fatal(got, progress, err)
	}
	file := filepath.Join(t.TempDir(), "document.json")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	pathJSON, err := json.Marshal(file)
	if err != nil {
		t.Fatal(err)
	}
	p.Args = []string{"-c", strings.Replace(script, string(data), string(pathJSON), 1)}
	if _, err := p.Parse(t.Context(), ParseOptions{BookID: "b"}); err != nil {
		t.Fatal(err)
	}
	d.Sections[0].BlockIDs = []string{"missing"}
	bad, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, bad, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Parse(t.Context(), ParseOptions{}); err == nil {
		t.Fatal("accepted missing block")
	}
	p.Args = []string{"-c", "exec sleep 10"}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := p.Parse(ctx, ParseOptions{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestUnreferencedFootnote(t *testing.T) {
	d := parseFixture(t, "md", []byte("Body\n\n[^7]: Unused.\n"))
	if len(d.Footnotes) != 1 || d.Footnotes[0].RawText != "Unused." || d.Footnotes[0].RefByBlockID != "" {
		t.Fatal(d.Footnotes)
	}
}

func TestPDFParagraphs(t *testing.T) {
	d := document(ParseOptions{}, "pdfium")
	pdfBlocks(d, [][]string{
		{"第一章 开始", "这是一个很长的中文句子，", "中间包含英文PDF", "以及中文。", "“完。”", "下一段。"},
		{"Chapter Two", "This line wraps into", "another long sentence.", "The story goes on", "here.", "Next paragraph.", "(1) First", "- Another"},
	}, nil)
	want := []string{"第一章 开始", "这是一个很长的中文句子，中间包含英文PDF以及中文。“完。”", "下一段。", "Chapter Two", "This line wraps into another long sentence. The story goes on here.", "Next paragraph.", "(1) First", "- Another"}
	if len(d.Blocks) != len(want) {
		t.Fatal(d.Blocks)
	}
	for i, w := range want {
		if d.Blocks[i].RawText != w {
			t.Errorf("block %d: got %q, want %q", i, d.Blocks[i].RawText, w)
		}
	}
}

func TestPDFAlternatingMargins(t *testing.T) {
	d := document(ParseOptions{}, "pdfium")
	var pages [][]string
	for i := 1; i <= 8; i++ {
		if i <= 2 {
			pages = append(pages, []string{fmt.Sprintf("Body %d.", i)})
			continue
		}
		side := []string{"Book", "Chapter 1"}[i%2]
		pages = append(pages, []string{fmt.Sprintf("%s  %d", side, i), fmt.Sprintf("Body %d.", i), fmt.Sprintf("%d %s", i, side)})
	}
	pdfBlocks(d, pages, nil)
	if len(d.Blocks) != len(pages) {
		t.Fatal(d.Blocks)
	}
	for i, b := range d.Blocks {
		if b.RawText != fmt.Sprintf("Body %d.", i+1) {
			t.Fatal(b.RawText)
		}
	}
}

func TestEPUBZipEntryLimitAndPDFPageRange(t *testing.T) {
	if got := mergePageLabelRange("p. 1", "p. 2"); got != "p. 1-2" {
		t.Fatalf("mergePageLabelRange(p. 1, p. 2) = %q, want p. 1-2", got)
	}
	if got := mergePageLabelRange("p. 1-2", "p. 3"); got != "p. 1-3" {
		t.Fatalf("mergePageLabelRange(p. 1-2, p. 3) = %q, want p. 1-3", got)
	}
	d := document(ParseOptions{}, "pdfium")
	pdfBlocks(d, [][]string{
		{"This paragraph starts on page one and continues without"},
		{"ending until page two finishes it."},
	}, nil)
	if len(d.Blocks) != 1 || d.Blocks[0].PageLabel != "p. 1-2" {
		t.Fatalf("expected merged cross-page block with p. 1-2, got %+v", d.Blocks)
	}

	// EPUB entry-count guard rejects zip bombs with > maxEPUBEntries entries.
	epubPath := filepath.Join(t.TempDir(), "bomb.epub")
	f, err := os.Create(epubPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for i := 0; i <= maxEPUBEntries; i++ {
		w, err := zw.Create(fmt.Sprintf("item_%d.txt", i))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("x"))
	}
	_ = zw.Close()
	_ = f.Close()
	if _, err := (EPUBParser{}).Parse(context.Background(), ParseOptions{SourcePath: epubPath}); err == nil || !strings.Contains(err.Error(), "too many zip entries") {
		t.Fatalf("expected too many zip entries error, got %v", err)
	}

	// Unsupported non-nav spine resource produces a warning instead of silent skip.
	warnPath := filepath.Join(t.TempDir(), "warn.epub")
	wf, err := os.Create(warnPath)
	if err != nil {
		t.Fatal(err)
	}
	wzw := zip.NewWriter(wf)
	writeZip := func(name, body string) {
		w, werr := wzw.Create(name)
		if werr != nil {
			t.Fatal(werr)
		}
		_, _ = w.Write([]byte(body))
	}
	writeZip("META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	writeZip("OEBPS/content.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Warn</dc:title></metadata><manifest><item id="c1" href="chap1.xhtml" media-type="application/xhtml+xml"/><item id="img1" href="cover.png" media-type="image/png"/></manifest><spine><itemref idref="c1"/><itemref idref="img1"/></spine></package>`)
	writeZip("OEBPS/chap1.xhtml", `<html><body><p>Hello EPUB.</p></body></html>`)
	writeZip("OEBPS/cover.png", `png`)
	_ = wzw.Close()
	_ = wf.Close()
	doc, err := (EPUBParser{}).Parse(context.Background(), ParseOptions{BookID: "b_epub", RevisionID: "r1", SourcePath: warnPath})
	if err != nil {
		t.Fatalf("EPUB parse failed: %v", err)
	}
	var sawSpineWarn bool
	for _, w := range doc.Warnings {
		if strings.Contains(w, "skipped unsupported EPUB spine item") && strings.Contains(w, "img1") {
			sawSpineWarn = true
		}
	}
	if !sawSpineWarn {
		t.Fatalf("expected warning for unsupported spine item, got %v", doc.Warnings)
	}
}
