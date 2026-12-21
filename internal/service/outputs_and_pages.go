package service

import (
	"archive/zip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/workspace"
)

var ErrInvalidBookPage = errors.New("invalid book page")

func (s *Service) RenderBookPage(ctx context.Context, bookID string, pageIndex, dpi int) ([]byte, int, int, error) {
	book, err := s.Meta.GetBook(ctx, bookID)
	if err != nil {
		return nil, 0, 0, err
	}
	path := book.SourcePath
	if !strings.EqualFold(filepath.Ext(path), ".pdf") {
		return nil, 0, 0, fmt.Errorf("%w: PDF required", ErrInvalidBookPage)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(s.Lib.Root, path)
	}
	data, w, h, err := parser.RenderPDFPagePNG(ctx, path, pageIndex, dpi)
	if errors.Is(err, parser.ErrPDFPageRange) {
		return nil, 0, 0, fmt.Errorf("%w: %w", ErrInvalidBookPage, err)
	}
	return data, w, h, err
}

func (s *Service) ExportOutputPPTX(ctx context.Context, doc workspace.OutputDoc, outPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return ExportPPTX(doc, outPath)
}

const (
	pptNS     = ` xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	pptTree   = `<p:spTree><p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr><p:grpSpPr/>`
	pptColors = `<p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>`
)

// ExportPPTX keeps the previous file intact until both ZIP and file close successfully.
func ExportPPTX(doc workspace.OutputDoc, outPath string) error {
	f, err := os.CreateTemp(filepath.Dir(outPath), ".ardea-*.pptx")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	z := zip.NewWriter(f)
	writeErr := writeDeck(z, doc)
	zipErr := z.Close()
	fileErr := f.Close()
	for _, err := range []error{writeErr, zipErr, fileErr} {
		if err != nil {
			return err
		}
	}
	return os.Rename(f.Name(), outPath)
}

func relationships(pairs ...string) string {
	var b strings.Builder
	b.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := 0; i < len(pairs); i += 2 {
		fmt.Fprintf(&b, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/%s" Target="%s"/>`, i/2+1, pairs[i], pairs[i+1])
	}
	return b.String() + "</Relationships>"
}

func writeDeck(z *zip.Writer, doc workspace.OutputDoc) error {
	var types strings.Builder
	types.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>`)
	var err error
	part := func(path, kind, body string) {
		if err != nil {
			return
		}
		if kind != "" {
			mime := "presentationml." + kind
			if kind == "theme" {
				mime = kind
			}
			fmt.Fprintf(&types, `<Override PartName="/%s" ContentType="application/vnd.openxmlformats-officedocument.%s+xml"/>`, path, mime)
		}
		var w io.Writer
		w, err = z.Create(path)
		if err == nil {
			_, err = io.WriteString(w, xml.Header+body)
		}
	}
	part("_rels/.rels", "", relationships("officeDocument", "ppt/presentation.xml"))
	part("ppt/theme/theme1.xml", "theme", deckTheme())
	empty := `<p:cSld>` + pptTree + `</p:spTree></p:cSld>`
	part("ppt/slideMasters/slideMaster1.xml", "slideMaster", "<p:sldMaster"+pptNS+">"+empty+pptColors+`<p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst></p:sldMaster>`)
	part("ppt/slideMasters/_rels/slideMaster1.xml.rels", "", relationships("slideLayout", "../slideLayouts/slideLayout1.xml", "theme", "../theme/theme1.xml"))
	part("ppt/slideLayouts/slideLayout1.xml", "slideLayout", "<p:sldLayout"+pptNS+` type="blank" preserve="1">`+empty+"</p:sldLayout>")
	part("ppt/slideLayouts/_rels/slideLayout1.xml.rels", "", relationships("slideMaster", "../slideMasters/slideMaster1.xml"))
	part("ppt/notesMasters/notesMaster1.xml", "notesMaster", "<p:notesMaster"+pptNS+">"+empty+pptColors+"</p:notesMaster>")
	part("ppt/notesMasters/_rels/notesMaster1.xml.rels", "", relationships("theme", "../theme/theme1.xml"))

	numbers := map[string]int{}
	var sources []string
	number := func(id string) string {
		if numbers[id] == 0 {
			numbers[id] = len(sources) + 1
			sources = append(sources, fmt.Sprintf("[%d] %s", numbers[id], id))
		}
		return sources[numbers[id]-1]
	}
	for _, id := range doc.Cites {
		number(id)
	}
	pages := []workspace.OutputSlide{{Title: doc.Title, Bullets: []string{doc.Summary}}}
	for _, s := range doc.Slides {
		for _, id := range s.Cites {
			number(id)
		}
		pages = append(pages, s)
	}
	pages = append(pages, workspace.OutputSlide{Title: "原典引文与来源汇总", Bullets: sources})
	rels := []string{"slideMaster", "slideMasters/slideMaster1.xml", "notesMaster", "notesMasters/notesMaster1.xml"}
	var ids strings.Builder
	for i, s := range pages {
		n := fmt.Sprint(i + 1)
		slide := "slides/slide" + n + ".xml"
		notes := "notesSlides/notesSlide" + n + ".xml"
		rels = append(rels, "slide", slide)
		fmt.Fprintf(&ids, `<p:sldId id="%d" r:id="rId%d"/>`, 256+i, 3+i)
		var foot []string
		for _, id := range s.Cites {
			foot = append(foot, number(id))
		}
		var shapes strings.Builder
		shapes.WriteString(deckBox(2, 350000, 1000000, 3200, s.Title, false))
		step := 4500000 / max(1, len(s.Bullets))
		for j, b := range s.Bullets {
			shapes.WriteString(deckBox(3+j, 1450000+j*step, step, 2000, b, false))
		}
		if len(foot) > 0 {
			shapes.WriteString(deckBox(3+len(s.Bullets), 6050000, 650000, 1200, strings.Join(foot, "   "), false))
		}
		part("ppt/"+slide, "slide", "<p:sld"+pptNS+"><p:cSld>"+pptTree+shapes.String()+"</p:spTree></p:cSld></p:sld>")
		part("ppt/slides/_rels/slide"+n+".xml.rels", "", relationships("slideLayout", "../slideLayouts/slideLayout1.xml", "notesSlide", "../"+notes))
		part("ppt/"+notes, "notesSlide", "<p:notes"+pptNS+"><p:cSld>"+pptTree+deckBox(2, 4400000, 4000000, 1200, s.Notes, true)+"</p:spTree></p:cSld></p:notes>")
		part("ppt/notesSlides/_rels/notesSlide"+n+".xml.rels", "", relationships("notesMaster", "../notesMasters/notesMaster1.xml", "slide", "../"+slide))
	}
	part("ppt/presentation.xml", "presentation.main", "<p:presentation"+pptNS+`><p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst><p:notesMasterIdLst><p:notesMasterId r:id="rId2"/></p:notesMasterIdLst><p:sldIdLst>`+ids.String()+`</p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/><p:notesSz cx="6858000" cy="9144000"/></p:presentation>`)
	part("ppt/_rels/presentation.xml.rels", "", relationships(rels...))
	part("[Content_Types].xml", "", types.String()+"</Types>")
	return err
}

func deckBox(id, y, h, size int, text string, notes bool) string {
	width := 11000000
	placeholder := ""
	if notes {
		width = 5600000
		placeholder = `<p:ph type="body" idx="1"/>`
	}
	var body strings.Builder
	for _, line := range strings.Split(text, "\n") {
		fmt.Fprintf(&body, `<a:p><a:r><a:rPr sz="%d"><a:solidFill><a:srgbClr val="17364A"/></a:solidFill></a:rPr><a:t>`, size)
		xml.EscapeText(&body, []byte(line))
		body.WriteString("</a:t></a:r></a:p>")
	}
	return fmt.Sprintf(`<p:sp><p:nvSpPr><p:cNvPr id="%d" name="Text %d"/><p:cNvSpPr txBox="1"/><p:nvPr>%s</p:nvPr></p:nvSpPr><p:spPr><a:xfrm><a:off x="550000" y="%d"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/></p:spPr><p:txBody><a:bodyPr wrap="square"><a:normAutofit/></a:bodyPr><a:lstStyle/>%s</p:txBody></p:sp>`, id, id, placeholder, y, width, h, body.String())
}

func deckTheme() string {
	var colors strings.Builder
	for i, key := range strings.Fields("dk1 lt1 dk2 lt2 accent1 accent2 accent3 accent4 accent5 accent6 hlink folHlink") {
		fmt.Fprintf(&colors, `<a:%s><a:srgbClr val="%s"/></a:%s>`, key, []string{"000000", "FFFFFF", "17364A", "EFF4F8", "047A77", "236DB4", "CA6F37", "477952", "975790", "D6AF49", "006BBB", "824494"}[i], key)
	}
	// DrawingML requires three entries in each style list.
	fill := `<a:solidFill><a:schemeClr val="phClr"/></a:solidFill>`
	fonts := `<a:latin typeface="Arial"/><a:ea typeface=""/><a:cs typeface=""/>`
	return "<a:theme" + pptNS + ` name="Ardea"><a:themeElements><a:clrScheme name="Ardea">` + colors.String() + `</a:clrScheme><a:fontScheme name="Ardea"><a:majorFont>` + fonts + "</a:majorFont><a:minorFont>" + fonts + `</a:minorFont></a:fontScheme><a:fmtScheme name="Ardea"><a:fillStyleLst>` + strings.Repeat(fill, 3) + "</a:fillStyleLst><a:lnStyleLst>" + strings.Repeat("<a:ln>"+fill+"</a:ln>", 3) + "</a:lnStyleLst><a:effectStyleLst>" + strings.Repeat("<a:effectStyle><a:effectLst/></a:effectStyle>", 3) + "</a:effectStyleLst><a:bgFillStyleLst>" + strings.Repeat(fill, 3) + "</a:bgFillStyleLst></a:fmtScheme></a:themeElements></a:theme>"
}
