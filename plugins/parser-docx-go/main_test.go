package main

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFileBatch(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	dir, cache := t.TempDir(), t.TempDir()
	t.Setenv("ARDEA_PLUGIN_DATA_DIR", cache)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Create(filepath.Join(dir, "input.docx"))
	check(err)
	z := zip.NewWriter(f)
	w, err := z.Create("word/document.xml")
	check(err)
	_, err = w.Write([]byte(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>标题</w:t></w:r></w:p>
<w:p><w:r><w:t xml:space="preserve">A &amp; </w:t></w:r><w:hyperlink><w:r><w:t>B</w:t><w:br/><w:t>C</w:t></w:r></w:hyperlink></w:p>
<w:p/>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>甲</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>乙</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p><w:r><w:t>丙</w:t></w:r></w:p></w:tc><w:tc><w:p/></w:tc></w:tr></w:tbl>
<w:p><w:pPr><w:pStyle w:val="Heading6"/></w:pPr><w:r><w:t>末节</w:t></w:r></w:p>
</w:body></w:document>`))
	check(err)
	check(z.Close())
	check(f.Close())
	path := filepath.Join(dir, "request.json")
	req := request{2, "input.docx", "custom.json", "docx"}
	output := filepath.Join(dir, req.Output)
	check(writeJSON(path, req))
	if run(path) == nil {
		t.Fatal("accepted protocol v2")
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatal("published invalid result")
	}
	req.Version = 1
	check(writeJSON(path, req))
	check(run(path))
	data, err := os.ReadFile(output)
	check(err)
	var got document
	check(json.Unmarshal(data, &got))
	want := []block{{"heading", "标题", 1}, {"paragraph", "A & B\nC", 0}, {"table", "甲\t乙\n丙\t", 0}, {"heading", "末节", 6}}
	if got.Version != 1 || !slices.Equal(got.Blocks, want) {
		t.Fatal(string(data))
	}
	state, err := os.ReadFile(filepath.Join(cache, "state.json"))
	check(err)
	if string(state) != "{\"blocks\":4}\n" {
		t.Fatal(string(state))
	}
}

func TestRejectsOversizedDocumentXML(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "bomb.docx"))
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, err := z.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>`)); err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	for i := range chunk {
		chunk[i] = 'a'
	}
	for i := 0; i < 65; i++ {
		if _, err := w.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.Write([]byte(`</w:t></w:r></w:p></w:body></w:document>`)); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	reqPath := filepath.Join(dir, "request.json")
	if err := writeJSON(reqPath, request{Version: 1, Source: "bomb.docx", Output: "result.json", Format: "docx"}); err != nil {
		t.Fatal(err)
	}
	if err := run(reqPath); err == nil {
		t.Fatal("expected oversized document.xml to be rejected")
	}
}
