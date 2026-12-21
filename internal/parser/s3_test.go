package parser

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lan-zk/ardea/internal/model"
)

func TestEPUBMultiCreatorsAndContributors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "multi.epub")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	writeZip := func(name, body string) {
		w, werr := zw.Create(name)
		if werr != nil {
			t.Fatal(werr)
		}
		if _, werr = w.Write([]byte(body)); werr != nil {
			t.Fatal(werr)
		}
	}
	writeZip("META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	writeZip("OEBPS/content.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Multi Creator</dc:title><dc:creator>Alice</dc:creator><dc:creator>Bob</dc:creator><dc:contributor>Carol (Translator)</dc:contributor></metadata><manifest><item id="c1" href="chap1.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`)
	writeZip("OEBPS/chap1.xhtml", `<html><body><h1>译者序</h1><p>正文内容。</p></body></html>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	doc, err := (EPUBParser{}).Parse(context.Background(), ParseOptions{BookID: "b_multi", RevisionID: "r1", SourcePath: path})
	if err != nil {
		t.Fatalf("parse epub: %v", err)
	}
	if doc.Book.Author != "Alice, Bob" {
		t.Fatalf("expected joined authors Alice, Bob, got %q", doc.Book.Author)
	}
	if len(doc.Book.Contributors) != 3 {
		t.Fatalf("expected 3 contributors, got %+v", doc.Book.Contributors)
	}
	if doc.Book.Contributors[2].Name != "Carol (Translator)" || doc.Book.Contributors[2].Role != "contributor" {
		t.Fatalf("unexpected 3rd contributor: %+v", doc.Book.Contributors[2])
	}
}

func TestClassifySectionZone(t *testing.T) {
	contribs := []model.Contributor{
		{Name: "原作者", Role: "author"},
		{Name: "张译者", Role: "translator"},
	}
	cases := []struct {
		title      string
		wantZone   string
		wantContri string
	}{
		{"译者序", "front_paratext", "张译者"},
		{"后记", "back_matter", ""},
		{"导言", "front_paratext", ""},
		{"附录", "back_matter", ""},
		{"参考文献", "bibliography", ""},
		{"索引", "index", ""},
		{"第一章 论礼物", "body", ""},
	}
	for _, tc := range cases {
		zone, who, _ := ClassifySectionZone([]string{tc.title}, tc.title, contribs)
		if zone != tc.wantZone {
			t.Errorf("%s: got zone %q, want %q", tc.title, zone, tc.wantZone)
		}
		if who != tc.wantContri {
			t.Errorf("%s: got contributor %q, want %q", tc.title, who, tc.wantContri)
		}
	}
}
