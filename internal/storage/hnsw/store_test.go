package hnsw

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lan-zk/ardea/internal/storage"
)

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vectors.hnsw")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, path
}

func metaFor(bookID, sectionID, snippet string) map[string]string {
	return map[string]string{
		"book_id":    bookID,
		"section_id": sectionID,
		"snippet":    snippet,
	}
}

func TestUpsertSearchFilterDelete(t *testing.T) {
	store, _ := newStore(t)
	items := []struct {
		id   string
		vec  []float32
		book string
		sec  string
		snip string
	}{
		{"b1-s1", []float32{1, 0, 0}, "b1", "s1", "alpha"},
		{"b1-s2", []float32{0.9, 0.1, 0}, "b1", "s2", "beta"},
		{"b2-s1", []float32{0, 1, 0}, "b2", "s1", "gamma"},
		{"b2-s2", []float32{-1, 0, 0}, "b2", "s2", "delta"},
		{"b3-s1", []float32{0, 0, 1}, "b3", "s1", "epsilon"},
	}
	for _, it := range items {
		if err := store.Upsert(it.id, it.vec, metaFor(it.book, it.sec, it.snip)); err != nil {
			t.Fatalf("Upsert %s: %v", it.id, err)
		}
	}
	if store.Len() != len(items) {
		t.Fatalf("Len = %d, want %d", store.Len(), len(items))
	}

	hits, err := store.Search([]float32{1, 0, 0}, 3, nil)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("Search returned no hits")
	}
	top := hits[0]
	if top.BookID != "b1" || top.SectionID != "s1" || top.Source != "semantic" {
		t.Fatalf("top hit = %+v", top)
	}
	if math.Abs(top.Score-1) > 1e-3 {
		t.Fatalf("top score = %v, want ~1", top.Score)
	}
	for i := 1; i < len(hits); i++ {
		if hits[i].Score > hits[i-1].Score {
			t.Fatalf("hits not sorted descending: %+v", hits)
		}
	}

	filtered, err := store.Search([]float32{1, 0, 0}, 2, []string{"b2"})
	if err != nil {
		t.Fatalf("filtered Search: %v", err)
	}
	if len(filtered) != 2 {
		t.Fatalf("filtered len = %d, want 2", len(filtered))
	}
	for _, h := range filtered {
		if h.BookID != "b2" {
			t.Fatalf("filter leaked book %q", h.BookID)
		}
	}
	if filtered[0].SectionID != "s1" {
		t.Fatalf("filtered top = %+v, want b2 s1", filtered[0])
	}

	onlyB3, err := store.Search([]float32{0, 0, 1}, 5, []string{"b3"})
	if err != nil {
		t.Fatalf("b3 Search: %v", err)
	}
	if len(onlyB3) != 1 || onlyB3[0].BookID != "b3" || onlyB3[0].SectionID != "s1" {
		t.Fatalf("b3 hits = %+v", onlyB3)
	}

	// Upsert replaces an existing node without growing the index.
	if err := store.Upsert("b1-s1", []float32{0, 0, 1}, metaFor("b1", "s1", "moved")); err != nil {
		t.Fatalf("Upsert replace: %v", err)
	}
	if store.Len() != len(items) {
		t.Fatalf("Len after replace = %d, want %d", store.Len(), len(items))
	}
	replaced, err := store.Search([]float32{0, 0, 1}, 1, []string{"b1"})
	if err != nil {
		t.Fatalf("Search replaced: %v", err)
	}
	if len(replaced) != 1 || replaced[0].SectionID != "s1" || replaced[0].Snippet != "moved" {
		t.Fatalf("replaced hits = %+v", replaced)
	}

	if err := store.Upsert("bad-dim", []float32{1, 2}, nil); err == nil {
		t.Fatal("Upsert with wrong dimension should fail")
	}
	if _, err := store.Search([]float32{1, 2}, 1, nil); err == nil {
		t.Fatal("Search with wrong dimension should fail")
	}

	if err := store.DeleteByBook("b2"); err != nil {
		t.Fatalf("DeleteByBook: %v", err)
	}
	if store.Len() != 3 {
		t.Fatalf("Len after DeleteByBook = %d, want 3", store.Len())
	}
	gone, err := store.Search([]float32{0, 1, 0}, 5, []string{"b2"})
	if err != nil {
		t.Fatalf("Search deleted book: %v", err)
	}
	if len(gone) != 0 {
		t.Fatalf("deleted book still returned hits: %+v", gone)
	}
	remaining, err := store.Search([]float32{1, 0, 0}, 10, nil)
	if err != nil {
		t.Fatalf("Search remaining: %v", err)
	}
	if len(remaining) != 3 {
		t.Fatalf("remaining hits = %d, want 3", len(remaining))
	}
}

func TestPersistenceReload(t *testing.T) {
	store, path := newStore(t)
	items := []struct {
		id   string
		vec  []float32
		book string
		sec  string
		snip string
	}{
		{"b1-s1", []float32{1, 0, 0}, "b1", "s1", "alpha"},
		{"b1-s2", []float32{0, 1, 0}, "b1", "s2", "beta"},
		{"b2-s1", []float32{0, 0, 1}, "b2", "s1", "gamma"},
	}
	for _, it := range items {
		if err := store.Upsert(it.id, it.vec, metaFor(it.book, it.sec, it.snip)); err != nil {
			t.Fatalf("Upsert %s: %v", it.id, err)
		}
	}
	if err := store.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("graph file missing: %v", err)
	}
	if _, err := os.Stat(rowPath(path)); err != nil {
		t.Fatalf("metadata sidecar missing: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	if reopened.Len() != len(items) {
		t.Fatalf("reopened Len = %d, want %d", reopened.Len(), len(items))
	}
	hits, err := reopened.Search([]float32{0, 1, 0}, 3, nil)
	if err != nil {
		t.Fatalf("reopened Search: %v", err)
	}
	if len(hits) != 3 {
		t.Fatalf("reopened hits = %d, want 3", len(hits))
	}
	if hits[0].BookID != "b1" || hits[0].SectionID != "s2" || hits[0].Snippet != "beta" {
		t.Fatalf("reopened top hit = %+v", hits[0])
	}
	if math.Abs(hits[0].Score-1) > 1e-3 {
		t.Fatalf("reopened top score = %v, want ~1", hits[0].Score)
	}
	filtered, err := reopened.Search([]float32{0, 1, 0}, 3, []string{"b2"})
	if err != nil {
		t.Fatalf("reopened filtered Search: %v", err)
	}
	if len(filtered) != 1 || filtered[0].BookID != "b2" || filtered[0].SectionID != "s1" {
		t.Fatalf("reopened filtered = %+v", filtered)
	}
}

func TestDeleteLastNodeThenUpsertAndNestedSavePath(t *testing.T) {
	store, path := newStore(t)
	if store.Len() != 0 {
		t.Fatalf("new store Len = %d, want 0", store.Len())
	}
	if hits, err := store.Search([]float32{1, 0}, 3, nil); err != nil || len(hits) != 0 {
		t.Fatalf("empty Search = %+v, %v", hits, err)
	}
	if err := store.Upsert("only", []float32{1, 0}, metaFor("b1", "s1", "one")); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if err := store.DeleteByBook("b1"); err != nil {
		t.Fatalf("DeleteByBook: %v", err)
	}
	if store.Len() != 0 {
		t.Fatalf("Len after delete all = %d, want 0", store.Len())
	}
	// Re-adding after deleting the last node must not panic inside coder/hnsw.
	if err := store.Upsert("again", []float32{0, 1}, metaFor("b2", "s2", "two")); err != nil {
		t.Fatalf("Upsert after empty: %v", err)
	}
	hits, err := store.Search([]float32{0, 1}, 1, nil)
	if err != nil || len(hits) != 1 || hits[0].BookID != "b2" {
		t.Fatalf("Search after re-add = %+v, %v", hits, err)
	}

	// Saving to a nested path that does not exist yet should create parent dirs.
	nested := filepath.Join(t.TempDir(), "nested", "dir", "vectors.hnsw")
	if err := store.Save(); err != nil {
		t.Fatalf("Save original: %v", err)
	}
	store2, err := Open(nested)
	if err != nil {
		t.Fatalf("Open nested: %v", err)
	}
	if err := store2.Upsert("a", []float32{1, 0}, metaFor("b1", "s1", "a")); err != nil {
		t.Fatalf("nested Upsert: %v", err)
	}
	if err := store2.Save(); err != nil {
		t.Fatalf("nested Save: %v", err)
	}
	_ = store2.Close()
	reloaded, err := Open(nested)
	if err != nil {
		t.Fatalf("Open nested reload: %v", err)
	}
	defer reloaded.Close()
	if reloaded.Len() != 1 {
		t.Fatalf("nested reload Len = %d, want 1", reloaded.Len())
	}
	if _, err := os.Stat(rowPath(path)); err != nil {
		t.Fatalf("original sidecar missing: %v", err)
	}
}

func TestHasAndProvenanceMismatch(t *testing.T) {
	store, path := newStore(t)
	if store.Has("sec_1") {
		t.Fatal("empty store should not have sec_1")
	}
	if err := store.SetProvenance(storage.VectorSpaceMeta{
		Provider:     "openai",
		BaseURL:      "https://api.example.com/v1",
		Model:        "text-embedding-3-small",
		InputVersion: "v2",
	}); err != nil {
		t.Fatalf("SetProvenance: %v", err)
	}
	if err := store.Upsert("sec_1", []float32{1, 0, 0}, metaFor("b1", "sec_1", "alpha")); err != nil {
		t.Fatalf("Upsert: %v", err)
	}
	if !store.Has("sec_1") {
		t.Fatal("expected Has(sec_1) == true")
	}
	if err := store.Upsert("sec_2", []float32{1, 0}, metaFor("b1", "sec_2", "bad-dim")); err == nil {
		t.Fatal("expected dimension mismatch error")
	}
	if err := store.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	_ = store.Close()

	reopened, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer reopened.Close()
	if !reopened.Has("sec_1") {
		t.Fatal("reopened store should have sec_1")
	}
	if got := reopened.Provenance(); got.Model != "text-embedding-3-small" || got.Dim != 3 || got.InputVersion != "v2" {
		t.Fatalf("unexpected provenance: %+v", got)
	}
	if err := reopened.SetProvenance(storage.VectorSpaceMeta{
		Provider:     "openai",
		BaseURL:      "https://api.example.com/v1",
		Model:        "other-model",
		InputVersion: "v2",
	}); err == nil {
		t.Fatal("expected model mismatch error on non-empty store")
	}
	_ = reopened.Close()

	// Tamper manifest provenance to differ from .space.json -> Open must reject!
	mfPath, spPath := path+".manifest.json", path+".space.json"
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		mfPath = filepath.Join(path, "manifest.json")
		spPath = mfPath
	}
	mfBytes, err := os.ReadFile(mfPath)
	if err != nil {
		t.Fatal(err)
	}
	var mf map[string]any
	if err := json.Unmarshal(mfBytes, &mf); err != nil {
		t.Fatal(err)
	}
	key := "provenance"
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		key = "space_meta"
	}
	mf[key].(map[string]any)["model"] = "tampered-model"
	badMF, _ := json.Marshal(mf)
	if err := os.WriteFile(mfPath, badMF, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("expected Open to reject manifest vs space provenance mismatch")
	}

	// Restore valid manifest, then tamper .space.json -> digest check must reject!
	if err := os.WriteFile(mfPath, mfBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spPath, []byte(`{"provider":"openai","base_url":"https://api.example.com/v1","model":"tampered","input_version":"v2","dim":3}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("expected Open to reject tampered .space.json digest")
	}
}

func rowPath(path string) string {
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return filepath.Join(path, "rows.jsonl")
	}
	return path + ".meta.json"
}

func TestLazyBatch(t *testing.T) {
	s, path := newStore(t)
	items := []BatchItem{{ID: "a", Vec: []float32{1, 0}}, {ID: "b", Vec: []float32{0, 1}}}
	if err := s.BatchUpsert(items); err != nil {
		t.Fatal(err)
	}
	items[1].Vec = []float32{1, 1}
	if err := s.BatchUpsert(items); err != nil || s.Len() != 2 {
		t.Fatal(err)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	data := path
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		data = filepath.Join(path, "vectors.bin")
	}
	if err := os.WriteFile(data, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	lazy, err := OpenLazy(path)
	if err != nil || lazy.Len() != 2 || lazy.Provenance().Dim != 2 {
		t.Fatal(err)
	}
	if err := lazy.EnsureLoaded(); err == nil {
		t.Fatal("corrupt graph loaded")
	}
}

func TestFilteredLargeGraphExactTies(t *testing.T) {
	s := NewMemoryStore()
	items := make([]BatchItem, 5002)
	for i := range items {
		book := "target"
		if i%2 == 0 {
			book = "excluded"
		}
		items[i] = BatchItem{ID: fmt.Sprintf("%05d", len(items)-i), Vec: []float32{1, 0}, Meta: map[string]string{"book_id": book}}
	}
	if err := s.BatchUpsert(items); err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search([]float32{1, 0}, 2, []string{"target"})
	if err != nil || len(hits) != 2 || hits[0].DocID != "00001" || hits[1].DocID != "00003" {
		t.Fatal(hits, err)
	}
}
