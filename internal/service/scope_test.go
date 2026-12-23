package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/api"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
)

func scopeCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func scopeRoot(t *testing.T) string {
	t.Helper()
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	root := filepath.Join(t.TempDir(), "lib")
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	return root
}

func scopeOpen(t *testing.T, root string) *service.Service {
	t.Helper()
	svc, err := service.Open(root)
	scopeCheck(t, err)
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func addScopeBook(t *testing.T, svc *service.Service, title, text, genre string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), title+".md")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := svc.AddBook(context.Background(), path, service.AddOptions{Title: title, Genre: genre})
	scopeCheck(t, err)
	return res.BookID
}

func TestScopeFilteringAndHumanProtection(t *testing.T) {
	ctx := context.Background()
	root := scopeRoot(t)
	svc := scopeOpen(t, root)

	rome := addScopeBook(t, svc, "罗马书", "# 罗马书\n\n恩典塑造了罗马的信仰共同体。", "")
	modern := addScopeBook(t, svc, "近代史", "# 近代史\n\n恩典概念在近代历史中的变迁。", "")
	tech := addScopeBook(t, svc, "技术史", "# 技术史\n\n恩典话语与技术工程的交汇。", "essay")

	// Empty scope => nil; non-empty scope with no matches => non-nil empty slice.
	ids, err := svc.ResolveScope(ctx, model.Scope{})
	scopeCheck(t, err)
	if ids != nil {
		t.Fatalf("empty scope = %#v, want nil", ids)
	}
	ids, err = svc.ResolveScope(ctx, model.Scope{TagsAll: []string{"信仰"}})
	scopeCheck(t, err)
	if ids == nil || len(ids) != 0 {
		t.Fatalf("unmatched scope = %#v, want non-nil empty", ids)
	}

	// One book, multiple tags, single library.
	scopeCheck(t, svc.SetBookClassification(ctx, rome, model.BookClassification{
		Profile: "nonfiction", Tags: []string{"信仰", "历史/罗马史"},
	}))
	scopeCheck(t, svc.SetBookClassification(ctx, modern, model.BookClassification{
		Profile: "academic", Tags: []string{"历史/近代"},
	}))

	scopeCases := []struct {
		name  string
		scope model.Scope
		want  []string
	}{
		{"tag", model.Scope{TagsAll: []string{"信仰"}}, []string{rome}},
		{"parent tag", model.Scope{TagsAll: []string{"历史"}}, []string{modern, rome}},
		{"AND", model.Scope{TagsAll: []string{"信仰", "历史"}}, []string{rome}},
		{"AND miss", model.Scope{TagsAll: []string{"信仰", "技术"}}, []string{}},
		{"OR", model.Scope{TagsAny: []string{"信仰", "历史/近代"}}, []string{modern, rome}},
		{"NOT", model.Scope{ExcludeTags: []string{"历史"}}, []string{tech}},
		{"profile", model.Scope{Profiles: []string{"academic"}}, []string{modern}},
		{"no match", model.Scope{TagsAll: []string{"不存在"}}, []string{}},
	}
	for _, tc := range scopeCases {
		t.Run(tc.name, func(t *testing.T) {
			ids, err := svc.ResolveScope(ctx, tc.scope)
			scopeCheck(t, err)
			want := slices.Clone(tc.want)
			slices.Sort(want)
			if ids == nil || !slices.Equal(ids, want) {
				t.Fatalf("ids = %#v, want %#v", ids, want)
			}
		})
	}

	searchBooks := func(scope model.Scope) map[string]bool {
		t.Helper()
		hits, err := svc.Search(ctx, storage.SearchQuery{Query: "恩典", Mode: storage.SearchLexical, Scope: scope})
		scopeCheck(t, err)
		out := map[string]bool{}
		for _, h := range hits {
			out[h.BookID] = true
		}
		return out
	}
	if got := searchBooks(model.Scope{TagsAll: []string{"信仰", "历史"}}); !reflect.DeepEqual(got, map[string]bool{rome: true}) {
		t.Fatalf("scoped search = %v, want only %s", got, rome)
	}
	if got := searchBooks(model.Scope{ExcludeTags: []string{"历史"}}); !reflect.DeepEqual(got, map[string]bool{tech: true}) {
		t.Fatalf("exclude search = %v, want only %s", got, tech)
	}
	if got := searchBooks(model.Scope{TagsAll: []string{"不存在"}}); len(got) != 0 {
		t.Fatalf("no-match search = %v, want empty", got)
	}

	// Human tags are never overwritten by AI suggestions or reindex.
	scopeCheck(t, svc.ApplyAISuggestedTags(ctx, rome, []string{"AI标签"}, "fiction"))
	entry := svc.Lib.Books.Books[rome]
	if entry.TagSource != model.TagSourceHuman || entry.Profile != "nonfiction" ||
		!reflect.DeepEqual(entry.Tags, []string{"信仰", "历史/罗马史"}) {
		t.Fatalf("human entry overwritten: %+v", entry)
	}
	if !reflect.DeepEqual(entry.SuggestedTags, []string{"AI标签"}) || entry.SuggestedProfile != "fiction" {
		t.Fatalf("suggestions not stored: %+v", entry)
	}
	if _, err := svc.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	book, err := svc.Meta.GetBook(ctx, rome)
	scopeCheck(t, err)
	if book.TagSource != model.TagSourceHuman || book.Profile != "nonfiction" ||
		!reflect.DeepEqual(book.Tags, []string{"信仰", "历史/罗马史"}) {
		t.Fatalf("human tags lost after reindex: %+v", book)
	}
	if got := searchBooks(model.Scope{TagsAll: []string{"AI标签"}}); len(got) != 0 {
		t.Fatalf("AI tag leaked into human scope: %v", got)
	}
	if got := searchBooks(model.Scope{TagsAll: []string{"信仰"}}); !reflect.DeepEqual(got, map[string]bool{rome: true}) {
		t.Fatalf("human scope lost after reindex: %v", got)
	}

	// Non-human books accept AI suggestions and sync SQLite + Bleve.
	scopeCheck(t, svc.ApplyAISuggestedTags(ctx, tech, []string{"技术/Go"}, "reference"))
	ids, err = svc.ResolveScope(ctx, model.Scope{TagsAll: []string{"技术/go"}})
	scopeCheck(t, err)
	if !reflect.DeepEqual(ids, []string{tech}) {
		t.Fatalf("case insensitive tag: %v", ids)
	}
	book, err = svc.Meta.GetBook(ctx, tech)
	scopeCheck(t, err)
	if book.TagSource != model.TagSourceAISuggested || book.Profile != "reference" ||
		!reflect.DeepEqual(book.Tags, []string{"技术/Go"}) {
		t.Fatalf("AI suggestion not applied: %+v", book)
	}
	ids, err = svc.ResolveScope(ctx, model.Scope{TagsAll: []string{"技术"}})
	scopeCheck(t, err)
	if !reflect.DeepEqual(ids, []string{tech}) {
		t.Fatalf("AI tag scope = %v, want [%s]", ids, tech)
	}
	if got := searchBooks(model.Scope{TagsAll: []string{"技术"}}); !reflect.DeepEqual(got, map[string]bool{tech: true}) {
		t.Fatalf("AI tag search = %v, want only %s", got, tech)
	}

	// Once human-confirmed, SetBookClassification clears resolved suggestions,
	// and later AI suggestions still cannot overwrite human Tags or Profile.
	scopeCheck(t, svc.SetBookClassification(ctx, tech, model.BookClassification{Profile: "primary_source", Tags: []string{"人工"}}))
	if cleared := svc.Lib.Books.Books[tech]; len(cleared.SuggestedTags) != 0 || cleared.SuggestedProfile != "" {
		t.Fatalf("expected resolved suggestions cleared after human save: %+v", cleared)
	}
	scopeCheck(t, svc.ApplyAISuggestedTags(ctx, tech, []string{"AI2"}, "fiction"))
	book, err = svc.Meta.GetBook(ctx, tech)
	scopeCheck(t, err)
	if book.TagSource != model.TagSourceHuman || book.Profile != "primary_source" || !reflect.DeepEqual(book.Tags, []string{"人工"}) {
		t.Fatalf("human lock broken: %+v", book)
	}

	// AddBook overlays curation/books.yaml only when no human-sourced SQLite data conflicts.
	cb, err := library.LoadCurationBooks(filepath.Join(root, "curation"))
	scopeCheck(t, err)
	rec := cb.Books[rome]
	rec.Tags = []string{"覆盖标签"}
	rec.TagSource = model.TagSourceHuman
	cb.Books[rome] = rec
	scopeCheck(t, library.SaveCurationBooks(root, cb))
	// Reindex reloads curation and writes the curated tags into storage.
	if _, err := svc.Reindex(ctx); err != nil {
		t.Fatal(err)
	}
	book, err = svc.Meta.GetBook(ctx, rome)
	scopeCheck(t, err)
	if !reflect.DeepEqual(book.Tags, []string{"覆盖标签"}) {
		t.Fatalf("curation overlay after reindex = %+v", book)
	}
}

func TestLegacyGenreMapping(t *testing.T) {
	lib := &library.Library{}
	if c := lib.Classification("x", "academic"); c.Profile != "academic" || len(c.Tags) != 0 {
		t.Fatalf("known profile mapping = %+v", c)
	}
	if c := lib.Classification("x", "history"); !reflect.DeepEqual(c.Tags, []string{"history"}) || c.Profile != "" {
		t.Fatalf("legacy tag mapping = %+v", c)
	}
}

func TestCLIBooksTag(t *testing.T) {
	root := scopeRoot(t)
	svc, err := service.Open(root)
	scopeCheck(t, err)
	bookID := addScopeBook(t, svc, "可标注之书", "# 可标注之书\n\n正文。", "")
	scopeCheck(t, svc.Close())

	run := func(args ...string) []byte {
		t.Helper()
		all := append([]string{"run", "../../cmd/ardea", "-L", root}, args...)
		cmd := exec.CommandContext(t.Context(), "go", all...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("ardea %v: %v\n%s", args, err, out)
		}
		return out
	}
	out := run("books", "tag", bookID, "--tag", "信仰", "--tag", "历史/罗马史", "--profile", "nonfiction", "--json")
	var tagged model.Book
	scopeCheck(t, json.Unmarshal(out, &tagged))
	if tagged.BookID != bookID || tagged.Profile != "nonfiction" || tagged.TagSource != model.TagSourceHuman ||
		!reflect.DeepEqual(tagged.Tags, []string{"信仰", "历史/罗马史"}) {
		t.Fatalf("tag output = %+v", tagged)
	}
	out = run("books", "tag", bookID, "--clear-tags", "--profile", "academic", "--json")
	var cleared model.Book
	scopeCheck(t, json.Unmarshal(out, &cleared))
	if cleared.Profile != "academic" || len(cleared.Tags) != 0 || cleared.TagSource != model.TagSourceHuman {
		t.Fatalf("clear output = %+v", cleared)
	}

	verify := scopeOpen(t, root)
	ids, err := verify.ResolveScope(context.Background(), model.Scope{Profiles: []string{"academic"}})
	scopeCheck(t, err)
	if !reflect.DeepEqual(ids, []string{bookID}) {
		t.Fatalf("cli classification scope = %v", ids)
	}
}

func TestAPIClassificationAndScopedSearchExport(t *testing.T) {
	root := scopeRoot(t)
	svc := scopeOpen(t, root)
	rome := addScopeBook(t, svc, "罗马书", "# 罗马书\n\n恩典塑造了罗马的信仰共同体。", "")
	modern := addScopeBook(t, svc, "近代史", "# 近代史\n\n恩典概念在近代历史中的变迁。", "")
	_ = modern
	handler := api.NewServer(svc).Handler()

	do := func(method, target string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			scopeCheck(t, json.NewEncoder(&buf).Encode(body))
		}
		req := httptest.NewRequest(method, target, &buf)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s = %d: %s", method, target, rec.Code, rec.Body.String())
		}
		return rec
	}

	rec := do(http.MethodPut, "/api/v1/books/"+rome+"/classification", map[string]any{
		"profile": "academic", "tags": []string{"历史", "罗马史"},
	})
	var classified model.Book
	scopeCheck(t, json.Unmarshal(rec.Body.Bytes(), &classified))
	if classified.BookID != rome || classified.Profile != "academic" || classified.TagSource != model.TagSourceHuman ||
		!reflect.DeepEqual(classified.Tags, []string{"历史", "罗马史"}) {
		t.Fatalf("classification response = %+v", classified)
	}

	q := url.Values{"q": {"恩典"}, "mode": {"lexical"}, "tag": {"历史"}}
	rec = do(http.MethodGet, "/api/v1/search?"+q.Encode(), nil)
	var hits []storage.SearchHit
	scopeCheck(t, json.Unmarshal(rec.Body.Bytes(), &hits))
	if len(hits) == 0 {
		t.Fatal("scoped search returned no hits")
	}
	for _, h := range hits {
		if h.BookID != rome {
			t.Fatalf("scoped search leaked book %s: %+v", h.BookID, hits)
		}
	}

	q = url.Values{"q": {"恩典"}, "mode": {"lexical"}, "tag": {"不存在"}}
	rec = do(http.MethodGet, "/api/v1/search?"+q.Encode(), nil)
	var emptyHits []storage.SearchHit
	scopeCheck(t, json.Unmarshal(rec.Body.Bytes(), &emptyHits))
	if len(emptyHits) != 0 {
		t.Fatalf("unmatched scoped search = %+v", emptyHits)
	}

	outDir := filepath.Join(t.TempDir(), "export")
	rec = do(http.MethodPost, "/api/v1/export/obsidian", map[string]any{
		"tag": "历史", "out_dir": outDir,
	})
	var exp struct {
		Format string `json:"format"`
		OutDir string `json:"out_dir"`
	}
	scopeCheck(t, json.Unmarshal(rec.Body.Bytes(), &exp))
	if exp.Format != "obsidian" || exp.OutDir != outDir {
		t.Fatalf("export response = %+v", exp)
	}
	if _, err := os.Stat(filepath.Join(outDir, "index.md")); err != nil {
		t.Fatalf("expected scoped export output: %v", err)
	}

	// Persisted to the native curation file.
	data, err := os.ReadFile(filepath.Join(root, "curation", "books.yaml"))
	scopeCheck(t, err)
	if !strings.Contains(string(data), rome) || !strings.Contains(string(data), "academic") {
		t.Fatalf("books.yaml missing classification:\n%s", data)
	}
}
