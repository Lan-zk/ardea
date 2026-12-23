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
	writeZip("OEBPS/content.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Multi Creator</dc:title><dc:creator>Alice</dc:creator><dc:creator>Bob</dc:creator><dc:creator role="trl">Dave</dc:creator><dc:contributor>Carol (Translator)</dc:contributor></metadata><manifest><item id="c1" href="chap1.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`)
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
		t.Fatalf("expected joined authors Alice, Bob (excluding creator role=trl), got %q", doc.Book.Author)
	}
	if len(doc.Book.Contributors) != 4 {
		t.Fatalf("expected 4 contributors, got %+v", doc.Book.Contributors)
	}
	if doc.Book.Contributors[2].Name != "Dave" || doc.Book.Contributors[2].Role != "translator" {
		t.Fatalf("expected Dave as translator, got %+v", doc.Book.Contributors[2])
	}
	if doc.Book.Contributors[3].Name != "Carol (Translator)" || doc.Book.Contributors[3].Role != "contributor" {
		t.Fatalf("unexpected 4th contributor: %+v", doc.Book.Contributors[3])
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
		{"Index", "index", ""},
		{"数据库索引优化", "body", ""},
		{"References in Go", "body", ""},
		{"Copyright Law", "body", ""},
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
	// Multiple translators -> contributor should be empty to avoid arbitrary attribution.
	twoTrans := []model.Contributor{
		{Name: "张译者", Role: "translator"},
		{Name: "李译者", Role: "translator"},
	}
	if _, who, _ := ClassifySectionZone([]string{"译者序"}, "译者序", twoTrans); who != "" {
		t.Fatalf("expected empty contributor when 2 translators exist, got %q", who)
	}

	// Subheading under translator's preface inherits front_paratext + translator.
	subZone, subWho, subRole := ClassifySectionZone([]string{"译者序", "一、本书背景"}, "一、本书背景", contribs)
	if subZone != "front_paratext" || subWho != "张译者" || subRole != "translator" {
		t.Fatalf("expected inherited front_paratext/张译者/translator, got (%q, %q, %q)", subZone, subWho, subRole)
	}
	// Top-level body chapter resets to body.
	bodyZone, bodyWho, _ := ClassifySectionZone([]string{"第一章 论礼物"}, "第一章 论礼物", contribs)
	if bodyZone != "body" || bodyWho != "" {
		t.Fatalf("expected body with empty contributor, got (%q, %q)", bodyZone, bodyWho)
	}

	// Explicit body chapters like "第一章 导言" / "Chapter 1: Introduction" must stay body even if
	// nested under front_paratext cover/TOC in an EPUB spine.
	for _, tc := range []struct {
		path []string
		tit  string
	}{
		{[]string{"第一章 导言"}, "第一章 导言"},
		{[]string{"Chapter 1: Introduction"}, "Chapter 1: Introduction"},
		{[]string{"封面", "第一章 论自由"}, "第一章 论自由"},
		{[]string{"目录", "Chapter 1: Freedom"}, "Chapter 1: Freedom"},
	} {
		z, w, _ := ClassifySectionZone(tc.path, tc.tit, contribs)
		if z != "body" || w != "" {
			t.Fatalf("%v: expected (body, \"\"), got (%q, %q)", tc.path, z, w)
		}
	}

	// "自序" must never be attributed to an external preface_author.
	contribsWithPref := append(contribs, model.Contributor{Name: "王推荐序", Role: "preface_author"})
	selfZ, selfW, selfRole := ClassifySectionZone([]string{"自序"}, "自序", contribsWithPref)
	if selfZ != "front_paratext" || selfW != "" || selfRole != "author" {
		t.Fatalf("自序: expected (front_paratext, \"\", \"author\"), got (%q, %q, %q)", selfZ, selfW, selfRole)
	}

	// "译后记" belongs to back_matter while preserving translator contributor.
	postZ, postW, postRole := ClassifySectionZone([]string{"译后记"}, "译后记", contribs)
	if postZ != "back_matter" || postW != "张译者" || postRole != "translator" {
		t.Fatalf("译后记: expected (back_matter, \"张译者\", \"translator\"), got (%q, %q, %q)", postZ, postW, postRole)
	}
}
