package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/wiki"
	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
	v "github.com/vivaui/viva/ui"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t testing.TB) (*App, *app.Driver) {
	t.Helper()
	dir := t.TempDir()
	_, err := library.Init(dir)
	must(t, err)
	s, err := service.Open(dir)
	must(t, err)
	t.Cleanup(func() { s.Close() })
	path := filepath.Join(t.TempDir(), "birds.md")
	must(t, os.WriteFile(path, []byte("# Habitat\n\n苍鹭生活在湿地。[^1]\n\n[^1]: Field notes.\n"), 0600))
	ctx := t.Context()
	book, err := s.AddBook(ctx, path, service.AddOptions{})
	must(t, err)
	secs, err := s.Meta.ListSections(ctx, book.BookID, book.RevisionID)
	must(t, err)
	blocks, err := s.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
	must(t, err)
	a := model.Anchor{AnchorID: "a_12345678", BookID: book.BookID, RevisionID: book.RevisionID, SectionID: secs[0].SectionID, Exact: "苍鹭生活在湿地。", PageLabel: "12", Status: model.AnchorActive}
	for _, b := range blocks {
		if strings.Contains(b.RawText, "苍鹭") {
			a.BlockID = b.BlockID
		}
	}
	if a.BlockID == "" {
		t.Fatal("missing passage")
	}
	must(t, s.Meta.SaveAnchor(ctx, &a))
	fm := model.WikiFrontmatter{Title: "苍鹭", Slug: "marsh", PageType: "concept"}
	raw, err := wiki.RenderPage(fm, "## 原文明示\n苍鹭 [^a_12345678]\n\n## 跨书归纳\n\n## 库中空白")
	must(t, err)
	must(t, os.WriteFile(filepath.Join(s.Lib.WikiDir(), "marsh.md"), []byte(raw), 0600))
	must(t, s.Meta.ReplaceWikiLinks(ctx, fm.Slug, nil, []model.Backlink{{WikiTitle: fm.Title, WikiSlug: fm.Slug, BookID: book.BookID, BlockID: a.BlockID, AnchorID: a.AnchorID}}))
	must(t, os.MkdirAll(filepath.Join(dir, "build"), 0700))
	must(t, os.WriteFile(filepath.Join(dir, "build", "map.json"), []byte(`{"topics":[{"topic_id":"birds","title":"Birds","subtopics":[{"title":"Water birds","concept_ids":["marsh"]}]}],"concepts":[{"concept_id":"marsh","canonical":"苍鹭"}]}`), 0600))
	m := NewApp(s, pipeline.NewEngine(s.Lib, s.Meta, s.Lexical, s.Vector, s.Provider, s.Budget))
	t.Cleanup(m.Close)
	d, err := app.NewDriver(m.Config(), nil)
	must(t, err)
	t.Cleanup(d.Close)
	return m, d
}

func click(t testing.TB, d *app.Driver, label string) {
	t.Helper()
	var labels []string
	for _, hit := range d.Snapshot().Hits {
		labels = append(labels, hit.Label)
		if hit.Label == label {
			b := hit.Bounds
			must(t, d.Click(b.X+b.Width/2, b.Y+b.Height/2))
			return
		}
	}
	t.Fatalf("missing %q in %q", label, labels)
}

func TestDesktop(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "test-only-secret")
	m, d := fixture(t)
	check := func(view string) {
		t.Helper()
		if m.active != view {
			t.Fatalf("want %s, got %s (%s)", view, m.active, m.status)
		}
		for range 3 {
			m.wake.Invalidate()
			must(t, d.Pump())
		}
		if issues := headless.CheckLayout(d.Snapshot()); len(issues) > 0 {
			t.Errorf("%s: %+v", view, issues)
		}
	}
	check("map")
	click(t, d, "苍鹭")
	click(t, d, "Open Wiki")
	check("wiki")
	click(t, d, "Knowledge Map")
	click(t, d, "Wiki")
	check("wiki")
	click(t, d, "苍鹭")
	click(t, d, "[^a_12345678]")
	check("wiki")
	if m.wiki.Preview == nil || m.wiki.Preview.Anchor.Exact != "苍鹭生活在湿地。" {
		t.Fatal("missing quote")
	}
	click(t, d, "Jump to Book Reader")
	check("reader")
	if m.reader.Window.Anchor.AnchorID != "a_12345678" {
		t.Fatal("wrong passage")
	}
	click(t, d, "苍鹭")
	check("wiki")
	click(t, d, "Edit")
	check("wiki")
	click(t, d, "Page body")
	must(t, d.Type("Notes"))
	click(t, d, "Save")
	if m.status != "Page saved" || !strings.Contains(m.wiki.Page.Body, "Notes") {
		t.Fatal(m.status)
	}
	click(t, d, "Settings")
	check("settings")
	click(t, d, "Save Settings")
	if !strings.HasPrefix(m.status, "Saved") {
		t.Fatal(m.status)
	}
	data, err := os.ReadFile(filepath.Join(m.svc.Lib.Root, "ardea.toml"))
	must(t, err)
	if strings.Contains(string(data), "test-only-secret") {
		t.Fatal("environment secret persisted")
	}
	click(t, d, "Run Lint")
	m.workers.Wait()
	must(t, d.Pump())
	if m.busy || !strings.HasPrefix(m.status, "Lint") {
		t.Fatal(m.status)
	}
	handled, err := d.ShortcutChord(v.Primary, 'k')
	must(t, err)
	if !handled || !m.palette.Open {
		t.Fatal("palette did not open")
	}
	must(t, d.Type("苍鹭"))
	check("settings")
	if len(m.palette.Results) == 0 {
		t.Fatalf("no passage results for %+v", m.palette)
	}
	click(t, d, "苍鹭")
	check("wiki")
	click(t, d, "Settings")
	click(t, d, "Search   ⌘ K")
	click(t, d, m.palette.Results[0].Snippet)
	check("reader")
	if !strings.Contains(m.reader.Window.Target.RawText, "苍鹭") {
		t.Fatal("incorrect lexical hit")
	}
}

func BenchmarkWarmMap(b *testing.B) {
	m, d := fixture(b)
	b.ReportAllocs()
	for b.Loop() {
		m.wake.Invalidate()
		if err := d.Pump(); err != nil {
			b.Fatal(err)
		}
	}
}
