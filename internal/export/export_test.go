package export

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

type testStore struct{ storage.MetaStore }

func (testStore) GetAnchor(_ context.Context, id string) (*model.Anchor, error) {
	return &model.Anchor{AnchorID: id, BookID: "book", Exact: "Verbatim passage\nsecond line <script>", PageLabel: "42"}, nil
}
func (testStore) GetBook(_ context.Context, id string) (*model.Book, error) {
	return &model.Book{BookID: id, Title: "Evidence", Author: "Ada"}, nil
}

func fixture(t *testing.T) *library.Library {
	t.Helper()
	lib := &library.Library{Root: t.TempDir()}
	for name, body := range map[string]string{
		"index.md":          "# Map\n\n[[first|Start]]",
		"log.md":            "# Log\n\nAdded [[second]]",
		"concepts/first.md": "---\npage_type: concept\ntitle: First\n---\n## Claim（原文明示）\n\n[[second|Next]] [^a_abcdef01] and [^a_abcdef01]\n\n## Summary（跨书归纳）\n\n[[missing]]\n\n## Unknown（库中空白）\n\n[^a_abcdef01]: stale\n    old continuation",
		"topics/second.md":  "---\npage_type: topic\n---\n[[first]]\n\n![remote](https://cdn.example.org/a.png)",
	} {
		path := filepath.Join(lib.WikiDir(), name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return lib
}

func readOutput(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
func containsAll(t *testing.T, s string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(s, part) {
			t.Fatalf("missing %q in %s", part, s)
		}
	}
}
func TestExportObsidian(t *testing.T) {
	out := t.TempDir()
	r, err := ExportObsidian(t.Context(), fixture(t), testStore{}, out)
	if err != nil {
		t.Fatal(err)
	}
	if r.FilesWritten != 4 || r.PagesExported != 2 || r.Format != "obsidian" {
		t.Fatal(r)
	}
	for _, name := range []string{"index.md", "log.md", "topics/second.md"} {
		readOutput(t, filepath.Join(out, name))
	}
	body := readOutput(t, filepath.Join(out, "concepts/first.md"))
	containsAll(t, body, "[[second|Next]]", "> [!quote]", "> Verbatim passage\n> second line", "[^a_abcdef01]: Ada《Evidence》 42")
	if strings.Count(body, "[!quote]") != 1 || strings.Contains(body, "stale") || strings.Contains(body, "old continuation") {
		t.Fatal(body)
	}
}

func TestExportHTML(t *testing.T) {
	out := t.TempDir()
	r, err := ExportHTML(t.Context(), fixture(t), testStore{}, out)
	if err != nil {
		t.Fatal(err)
	}
	if r.FilesWritten != 4 || r.PagesExported != 2 || r.Format != "html" {
		t.Fatal(r)
	}
	href := regexp.MustCompile(`href="([^"]+)"`)
	for _, name := range []string{"index.html", "pages/log.html", "pages/first.html", "pages/second.html"} {
		path := filepath.Join(out, name)
		body := readOutput(t, path)
		if strings.Contains(body, "http:") || strings.Contains(body, "https:") || strings.Contains(body, "<script>") {
			t.Fatal(body)
		}
		for _, match := range href.FindAllStringSubmatch(body, -1) {
			file, fragment, _ := strings.Cut(match[1], "#")
			target := body
			if file != "" {
				target = readOutput(t, filepath.Join(filepath.Dir(path), file))
			}
			if fragment != "" {
				containsAll(t, target, `id="`+fragment+`"`)
			}
		}
		switch name {
		case "index.html":
			containsAll(t, body, "Knowledge Map", "concept", "topic", `href="pages/first.html">Start`)
		case "pages/first.html":
			containsAll(t, body, `href="second.html">Next`, `href="#a_abcdef01"`, "Verbatim passage\nsecond line &lt;script&gt;", "Ada《Evidence》 42", `class="gap"`, `class="inference"`)
		}
	}
}

func TestExportProtectsSourceAndRejectsUnsafeSlug(t *testing.T) {
	lib := fixture(t)
	if _, err := ExportObsidian(t.Context(), lib, testStore{}, lib.WikiDir()); err == nil {
		t.Fatal("accepted source wiki as output")
	}
	path := filepath.Join(lib.WikiDir(), "unsafe.md")
	if err := os.WriteFile(path, []byte("---\nslug: ../escape\n---\n# Unsafe"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ExportHTML(t.Context(), lib, testStore{}, t.TempDir()); err == nil {
		t.Fatal("accepted unsafe slug")
	}
}

func TestExportObsidianSurvivesRemovedBookAnchor(t *testing.T) {
	lib := fixture(t)
	// Add a page citing an anchor that returns sql.ErrNoRows (removed book).
	p := filepath.Join(lib.WikiDir(), "concepts", "removed_ref.md")
	if err := os.WriteFile(p, []byte("---\ntitle: RemovedRef\nslug: removed_ref\npage_type: concept\n---\n\nClaim [^a_deadbeef].\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	res, err := ExportObsidian(t.Context(), lib, missingAnchorStore{testStore{}}, out)
	if err != nil {
		t.Fatalf("ExportObsidian should annotate missing anchor instead of failing: %v", err)
	}
	if res.PagesExported < 3 {
		t.Fatalf("expected all pages exported, got %+v", res)
	}
	data := readOutput(t, filepath.Join(out, "concepts", "removed_ref.md"))
	if !strings.Contains(data, "[原典引用缺失]") {
		t.Fatalf("expected missing anchor marker in exported page:\n%s", data)
	}
}

type missingAnchorStore struct{ testStore }

func (missingAnchorStore) GetAnchor(ctx context.Context, id string) (*model.Anchor, error) {
	if id == "a_deadbeef" {
		return nil, sql.ErrNoRows
	}
	return (testStore{}).GetAnchor(ctx, id)
}

type scopedStore struct {
	testStore
	anchors map[string]string
	books   map[string]model.Book
}

func (s scopedStore) GetAnchor(_ context.Context, id string) (*model.Anchor, error) {
	bookID, ok := s.anchors[id]
	if !ok {
		return nil, sql.ErrNoRows
	}
	return &model.Anchor{AnchorID: id, BookID: bookID, Exact: "Quote " + bookID, PageLabel: "p.1"}, nil
}

func (s scopedStore) GetBook(_ context.Context, id string) (*model.Book, error) {
	if b, ok := s.books[id]; ok {
		return &b, nil
	}
	return &model.Book{BookID: id, Title: id}, nil
}

func (s scopedStore) ResolveBookIDsByScope(_ context.Context, scope model.Scope) ([]string, error) {
	scope = model.NormalizeScope(scope)
	if scope.IsEmpty() {
		return nil, nil
	}
	var out []string
	for id, b := range s.books {
		ok := len(scope.BookIDs) == 0
		for _, bid := range scope.BookIDs {
			if bid == id {
				ok = true
			}
		}
		for _, tag := range scope.TagsAll {
			found := false
			for _, bt := range b.Tags {
				if bt == tag || strings.HasPrefix(bt, tag+"/") {
					found = true
				}
			}
			if !found {
				ok = false
			}
		}
		if ok {
			out = append(out, id)
		}
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}

func scopedFixture(t *testing.T) (*library.Library, scopedStore) {
	t.Helper()
	lib := &library.Library{Root: t.TempDir()}
	for name, body := range map[string]string{
		"index.md":           "# Map\n\nall books",
		"concepts/rome.md":   "---\npage_type: concept\ntitle: Rome\n---\nRome claim [^a_00000001].\n",
		"concepts/modern.md": "---\npage_type: concept\ntitle: Modern\n---\nModern claim [^a_00000002].\n",
		"concepts/cross.md":  "---\npage_type: concept\ntitle: Cross\n---\nCross claim [^a_00000001] and [^a_00000002].\n",
		"concepts/nobook.md": "---\npage_type: concept\ntitle: NoBook\n---\nGeneral note with no citation.\n",
		"sources/b_rome.md":  "---\npage_type: source\ntitle: Rome Source\nslug: b_rome\n---\nSource page for Rome.\n",
	} {
		path := filepath.Join(lib.WikiDir(), name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	store := scopedStore{
		anchors: map[string]string{"a_00000001": "b_rome", "a_00000002": "b_modern"},
		books: map[string]model.Book{
			"b_rome":   {BookID: "b_rome", Title: "Rome", Tags: []string{"信仰", "历史/罗马史"}},
			"b_modern": {BookID: "b_modern", Title: "Modern", Tags: []string{"历史/近代"}},
		},
	}
	return lib, store
}

func TestScopedExportFiltersByScopeAndBookIDs(t *testing.T) {
	lib, store := scopedFixture(t)

	// Scope by tag: only Rome and index survive.
	out := t.TempDir()
	res, err := ExportObsidian(t.Context(), lib, store, out, ExportOptions{Scope: model.Scope{TagsAll: []string{"信仰"}}})
	if err != nil {
		t.Fatal(err)
	}
	if res.PagesExported != 2 { // rome + sources/b_rome (index/log not counted)
		t.Fatalf("pages = %d, want 2", res.PagesExported)
	}
	readOutput(t, filepath.Join(out, "index.md"))
	readOutput(t, filepath.Join(out, "concepts/rome.md"))
	readOutput(t, filepath.Join(out, "sources/b_rome.md"))
	for _, absent := range []string{"concepts/modern.md", "concepts/cross.md", "concepts/nobook.md"} {
		if _, err := os.Stat(filepath.Join(out, absent)); !os.IsNotExist(err) {
			t.Fatalf("%s should be excluded, err=%v", absent, err)
		}
	}

	// Explicit BookIDs: only modern survives.
	outHTML := t.TempDir()
	res, err = ExportHTML(t.Context(), lib, store, outHTML, ExportOptions{BookIDs: []string{"b_modern"}})
	if err != nil {
		t.Fatal(err)
	}
	if res.PagesExported != 1 { // modern
		t.Fatalf("html pages = %d, want 1", res.PagesExported)
	}
	readOutput(t, filepath.Join(outHTML, "index.html"))
	readOutput(t, filepath.Join(outHTML, "pages/modern.html"))
	for _, absent := range []string{"pages/rome.html", "pages/cross.html", "pages/nobook.html"} {
		if _, err := os.Stat(filepath.Join(outHTML, absent)); !os.IsNotExist(err) {
			t.Fatalf("%s should be excluded, err=%v", absent, err)
		}
	}

	// Non-nil empty BookIDs exports nothing (index only).
	outEmpty := t.TempDir()
	res, err = ExportObsidian(t.Context(), lib, store, outEmpty, ExportOptions{BookIDs: []string{}})
	if err != nil {
		t.Fatal(err)
	}
	if res.PagesExported != 0 {
		t.Fatalf("empty bookIDs pages = %d, want 0", res.PagesExported)
	}
	if _, err := os.Stat(filepath.Join(outEmpty, "index.md")); err != nil {
		t.Fatalf("index.md should remain: %v", err)
	}
}
