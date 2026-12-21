package export

import (
	"archive/zip"
	"encoding/xml"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/workspace"
)

func TestExportPPTX(t *testing.T) {
	doc := workspace.OutputDoc{Title: "书 & <读者>", Summary: "综述", Cites: []string{"a_doc"}, Slides: []workspace.OutputSlide{
		{Title: "论点", Bullets: []string{"要点甲", "要点乙"}, Notes: "演讲者备注", Cites: []string{"a_slide"}},
		{Title: "结论", Bullets: []string{"第二页"}, Notes: "另一个备注", Cites: []string{"a_doc"}},
	}}
	path := filepath.Join(t.TempDir(), "test.pptx")
	if err := ExportPPTX(doc, path); err != nil {
		t.Fatal(err)
	}
	z, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	parts := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		d := xml.NewDecoder(r)
		var content strings.Builder
		for {
			token, err := d.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%s: %v", f.Name, err)
			}
			if value, ok := token.(xml.CharData); ok {
				content.Write(value)
			}
		}
		r.Close()
		parts[f.Name] = content.String()
	}
	for path, want := range map[string][]string{
		"[Content_Types].xml": nil, "_rels/.rels": nil, "ppt/presentation.xml": nil, "ppt/_rels/presentation.xml.rels": nil,
		"ppt/slideMasters/slideMaster1.xml": nil, "ppt/slideLayouts/slideLayout1.xml": nil, "ppt/slides/_rels/slide2.xml.rels": nil,
		"ppt/slides/slide1.xml": {doc.Title, doc.Summary}, "ppt/slides/slide2.xml": {"论点", "要点甲", "要点乙", "[2] a_slide"},
		"ppt/notesSlides/notesSlide2.xml": {"演讲者备注"}, "ppt/slides/slide3.xml": {"结论", "第二页", "[1] a_doc"},
		"ppt/notesSlides/notesSlide3.xml": {"另一个备注"}, "ppt/slides/slide4.xml": {"原典引文与来源汇总", "a_doc", "a_slide"},
	} {
		got, ok := parts[path]
		if !ok {
			t.Errorf("missing %s", path)
		}
		for _, v := range want {
			if !strings.Contains(got, v) {
				t.Errorf("%s missing %s", path, v)
			}
		}
	}
}
