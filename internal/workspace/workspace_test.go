package workspace

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/model"
)

func TestNewID(t *testing.T) {
	seen := map[string]bool{}
	for range 200 {
		id := NewID("ann")
		if !strings.HasPrefix(id, "ann_") || len(id) != len("ann_")+24 {
			t.Fatalf("unexpected id format: %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate id: %q", id)
		}
		seen[id] = true
	}
	if id := NewID("../bad"); !strings.HasPrefix(id, "id_") {
		t.Fatalf("invalid prefix should fall back to id_: %q", id)
	}
}

func TestThreadCRUDAndVersionConflict(t *testing.T) {
	root := t.TempDir()

	empty, err := LoadThread(root, "thr_missing")
	if err != nil || empty.ID != "" || empty.Version != 0 {
		t.Fatalf("missing thread: %+v, err=%v", empty, err)
	}

	th := &Thread{
		ID:      "thr_1",
		Title:   "First",
		BookIDs: []string{"b_1"},
		Messages: []ThreadMessage{
			{ID: "msg_1", Role: "user", Text: "hello", CreatedAt: "2026-01-01 00:00"},
		},
		UpdatedAt: "2026-01-01 00:00",
	}
	if err := SaveThread(root, th); err != nil {
		t.Fatalf("SaveThread new: %v", err)
	}
	if th.Version != 1 {
		t.Fatalf("expected version 1, got %d", th.Version)
	}
	loaded, err := LoadThread(root, "thr_1")
	if err != nil || loaded.Title != "First" || loaded.Version != 1 || len(loaded.Messages) != 1 {
		t.Fatalf("LoadThread: %+v, err=%v", loaded, err)
	}

	stale := loaded
	loaded.Title = "Second"
	if err := SaveThread(root, &loaded); err != nil {
		t.Fatalf("SaveThread update: %v", err)
	}
	if loaded.Version != 2 {
		t.Fatalf("expected version 2, got %d", loaded.Version)
	}
	if err := SaveThread(root, &stale); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected version conflict, got %v", err)
	}
	disk, err := LoadThread(root, "thr_1")
	if err != nil || disk.Title != "Second" || disk.Version != 2 {
		t.Fatalf("conflict must not overwrite disk: %+v, err=%v", disk, err)
	}

	if err := DeleteThread(root, "thr_1"); err != nil {
		t.Fatalf("DeleteThread: %v", err)
	}
	if err := DeleteThread(root, "thr_1"); err != nil {
		t.Fatalf("DeleteThread missing should be no-op: %v", err)
	}
	if got, err := LoadThread(root, "thr_1"); err != nil || got.ID != "" {
		t.Fatalf("deleted thread still present: %+v, err=%v", got, err)
	}

	if _, err := LoadThread(root, "../escape"); err == nil {
		t.Fatal("expected path traversal id to be rejected")
	}
	if err := SaveThread(root, &Thread{ID: "a/b"}); err == nil {
		t.Fatal("expected invalid thread id to be rejected")
	}
	if err := SaveThread(root, nil); err == nil {
		t.Fatal("expected nil thread to be rejected")
	}
}

func TestOutputCRUDAndVersionConflict(t *testing.T) {
	root := t.TempDir()

	doc := &OutputDoc{
		ID:       "out_1",
		Kind:     "ppt",
		Title:    "Deck",
		ThreadID: "thr_1",
		Summary:  "summary",
		Slides: []OutputSlide{{
			Title:   "Slide 1",
			Bullets: []string{"a", "b"},
			Notes:   "notes",
			Cites:   []string{"a_1"},
		}},
		Cites:     []string{"a_1"},
		CreatedAt: "2026-01-01 00:00",
		UpdatedAt: "2026-01-01 00:00",
	}
	if err := SaveOutput(root, doc); err != nil {
		t.Fatalf("SaveOutput new: %v", err)
	}
	if doc.Version != 1 {
		t.Fatalf("expected version 1, got %d", doc.Version)
	}
	loaded, err := LoadOutput(root, "out_1")
	if err != nil || loaded.Version != 1 || len(loaded.Slides) != 1 || loaded.Slides[0].Title != "Slide 1" {
		t.Fatalf("LoadOutput: %+v, err=%v", loaded, err)
	}

	stale := loaded
	loaded.Title = "Deck v2"
	if err := SaveOutput(root, &loaded); err != nil {
		t.Fatalf("SaveOutput update: %v", err)
	}
	if loaded.Version != 2 {
		t.Fatalf("expected version 2, got %d", loaded.Version)
	}
	if err := SaveOutput(root, &stale); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected version conflict, got %v", err)
	}
	disk, err := LoadOutput(root, "out_1")
	if err != nil || disk.Title != "Deck v2" || disk.Version != 2 {
		t.Fatalf("conflict must not overwrite disk: %+v, err=%v", disk, err)
	}

	if err := DeleteOutput(root, "out_1"); err != nil {
		t.Fatalf("DeleteOutput: %v", err)
	}
	if err := DeleteOutput(root, "out_1"); err != nil {
		t.Fatalf("DeleteOutput missing should be no-op: %v", err)
	}
	if got, err := LoadOutput(root, "out_1"); err != nil || got.ID != "" {
		t.Fatalf("deleted output still present: %+v, err=%v", got, err)
	}
	if err := SaveOutput(root, nil); err == nil {
		t.Fatal("expected nil output to be rejected")
	}
	if _, err := LoadOutput(root, "bad/id"); err == nil {
		t.Fatal("expected invalid output id to be rejected")
	}
}

func TestAnnotationsPerBookAndWorkspaceLoad(t *testing.T) {
	root := t.TempDir()

	if got, err := LoadBookAnnotations(root, "b_missing"); err != nil || got != nil {
		t.Fatalf("missing annotations: %+v, err=%v", got, err)
	}

	annsB1 := []Annotation{
		{
			ID:        "ann_1",
			BookID:    "b_1",
			Scope:     AnnotationScopeAnchor,
			SectionID: "sec_1",
			Quote:     "原文",
			Note:      "note",
			Tags:      []string{"tag"},
			CreatedAt: "2026-01-01 00:00",
			Original:  &AnnotationOriginal{RevisionID: "rev_1", Quote: "原文", SectionPath: []string{"第一章"}, PageLabel: "p. 1"},
			Anchor:    &model.Anchor{AnchorID: "a_1", BookID: "b_1", RevisionID: "rev_1", SectionID: "sec_1", BlockID: "blk_1", Exact: "原文", Status: model.AnchorActive},
		},
	}
	annsB2 := []Annotation{
		{ID: "ann_2", BookID: "b_2", Scope: AnnotationScopeBook, Note: "book note", CreatedAt: "2026-01-02 00:00"},
	}
	if err := SaveBookAnnotations(root, "b_1", annsB1); err != nil {
		t.Fatalf("SaveBookAnnotations b_1: %v", err)
	}
	if err := SaveBookAnnotations(root, "b_2", annsB2); err != nil {
		t.Fatalf("SaveBookAnnotations b_2: %v", err)
	}

	got, err := LoadBookAnnotations(root, "b_1")
	if err != nil || len(got) != 1 || got[0].Original == nil || got[0].Anchor == nil || got[0].Anchor.AnchorID != "a_1" {
		t.Fatalf("LoadBookAnnotations b_1: %+v, err=%v", got, err)
	}

	th := &Thread{ID: "thr_1", Title: "T", Messages: []ThreadMessage{}, UpdatedAt: "2026-01-01 00:00"}
	if err := SaveThread(root, th); err != nil {
		t.Fatalf("SaveThread: %v", err)
	}
	out := &OutputDoc{ID: "out_1", Kind: "md", Title: "O", Summary: "S", UpdatedAt: "2026-01-01 00:00"}
	if err := SaveOutput(root, out); err != nil {
		t.Fatalf("SaveOutput: %v", err)
	}

	data, err := LoadWorkspaceData(root)
	if err != nil {
		t.Fatalf("LoadWorkspaceData: %v", err)
	}
	if len(data.Threads) != 1 || data.Threads[0].ID != "thr_1" {
		t.Fatalf("threads: %+v", data.Threads)
	}
	if len(data.Outputs) != 1 || data.Outputs[0].ID != "out_1" {
		t.Fatalf("outputs: %+v", data.Outputs)
	}
	if len(data.Annotations) != 2 {
		t.Fatalf("annotations: %+v", data.Annotations)
	}

	// Atomic writes must not leave temp files behind.
	for _, dir := range []string{threadsDir(root), outputsDir(root), annotationsDir(root)} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".tmp-") {
				t.Fatalf("leftover temp file in %s: %s", dir, e.Name())
			}
		}
	}
}

func TestEmptyWorkspaceAndCorruptFiles(t *testing.T) {
	root := t.TempDir()
	data, err := LoadWorkspaceData(root)
	if err != nil || len(data.Threads) != 0 || len(data.Outputs) != 0 || len(data.Annotations) != 0 {
		t.Fatalf("empty workspace: %+v, err=%v", data, err)
	}
	if _, err := LoadWorkspaceData(""); err == nil {
		t.Fatal("expected empty root to be rejected")
	}

	if err := os.MkdirAll(threadsDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(threadPath(root, "thr_bad"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadThread(root, "thr_bad"); err == nil {
		t.Fatal("expected corrupt thread to return an error")
	}
	if _, err := LoadWorkspaceData(root); err == nil {
		t.Fatal("expected corrupt workspace data to return an error")
	}

	if err := os.MkdirAll(annotationsDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(annotationsPath(root, "b_bad"), []byte("[] trailing"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBookAnnotations(root, "b_bad"); err == nil {
		t.Fatal("expected corrupt annotations to return an error")
	}

	doc := &OutputDoc{ID: "out_bad"}
	if err := os.MkdirAll(outputsDir(root), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outputPath(root, doc.ID), []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOutput(root, "out_bad"); err == nil {
		t.Fatal("expected empty output file to return an error")
	}
}

func TestThreadFlagsAndSortOrder(t *testing.T) {
	root := t.TempDir()
	threads := []*Thread{
		{
			ID:        "thr_old",
			Title:     "Old",
			Messages:  []ThreadMessage{{ID: "m1", Role: "assistant", Text: "err", Failed: true, CreatedAt: "2026-01-01 09:00:00"}},
			UpdatedAt: "2026-01-01 09:00:00",
		},
		{
			ID:        "thr_new",
			Title:     "New",
			Messages:  []ThreadMessage{},
			UpdatedAt: "2026-01-03 10:00:00",
		},
		{
			ID:        "thr_pin",
			Title:     "Pinned Older",
			Pinned:    true,
			Messages:  []ThreadMessage{},
			UpdatedAt: "2026-01-02 08:00:00",
		},
		{
			ID:        "thr_arch",
			Title:     "Archived Latest",
			Archived:  true,
			Messages:  []ThreadMessage{},
			UpdatedAt: "2026-01-04 12:00:00",
		},
	}
	for _, th := range threads {
		if err := SaveThread(root, th); err != nil {
			t.Fatalf("SaveThread %s: %v", th.ID, err)
		}
	}

	data, err := LoadWorkspaceData(root)
	if err != nil {
		t.Fatalf("LoadWorkspaceData: %v", err)
	}
	gotOrder := make([]string, len(data.Threads))
	for i, th := range data.Threads {
		gotOrder[i] = th.ID
	}
	wantOrder := []string{"thr_pin", "thr_arch", "thr_new", "thr_old"}
	for i, want := range wantOrder {
		if i >= len(gotOrder) || gotOrder[i] != want {
			t.Fatalf("thread sort order = %v, want %v", gotOrder, wantOrder)
		}
	}
	if !data.Threads[0].Pinned || !data.Threads[1].Archived || !data.Threads[3].Messages[0].Failed {
		t.Fatalf("thread flags did not round-trip: %+v", data.Threads)
	}
}

func TestThreadContextAndBookmarksPersistence(t *testing.T) {
	root := t.TempDir()
	th := &Thread{
		ID:            "thr_ctx",
		Title:         "Scoped Thread",
		Model:         "strong-x",
		Depth:         "deep",
		Scope:         model.Scope{TagsAny: []string{"哲学"}, Profiles: []string{"academic"}},
		ScopeShelfIDs: []string{"shelf-1"},
		SelectedEvidence: []QueryRef{
			{QRefID: "qref_1", BookID: "b_1", BlockID: "blk_1", Exact: "quoted"},
		},
		Messages:  []ThreadMessage{{ID: "m1", Role: "assistant", Text: "ok", SpentUSD: 0.0123, CreatedAt: "2026-12-22 15:00:00"}},
		UpdatedAt: "2026-12-22 15:00:00",
	}
	if err := SaveThread(root, th); err != nil {
		t.Fatalf("SaveThread: %v", err)
	}
	got, err := LoadThread(root, "thr_ctx")
	if err != nil {
		t.Fatalf("LoadThread: %v", err)
	}
	if got.Model != "strong-x" || got.Depth != "deep" || len(got.Scope.TagsAny) != 1 || got.Scope.TagsAny[0] != "哲学" ||
		len(got.ScopeShelfIDs) != 1 || len(got.SelectedEvidence) != 1 || got.Messages[0].SpentUSD != 0.0123 {
		t.Fatalf("thread context did not round-trip: %+v", got)
	}

	empty, err := LoadBookmarks(root)
	if err != nil || len(empty.Items) != 0 {
		t.Fatalf("expected empty bookmarks, got %+v err=%v", empty, err)
	}
	bm := Bookmarks{
		Items: []Bookmark{
			{ID: "bm_1", BookID: "b_1", BookTitle: "书一", SectionID: "sec_1", SectionTitle: "第一章", PassageIdx: 2, Label: "第一章", CreatedAt: "2026-12-22 15:00:00"},
		},
		UpdatedAt: "2026-12-22 15:00:00",
	}
	if err := SaveBookmarks(root, &bm); err != nil {
		t.Fatalf("SaveBookmarks: %v", err)
	}
	stale := bm
	stale.Version = 0
	if err := SaveBookmarks(root, &stale); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("expected bookmarks version conflict, got %v", err)
	}
	loadedBM, err := LoadBookmarks(root)
	if err != nil || len(loadedBM.Items) != 1 || loadedBM.Items[0].PassageIdx != 2 {
		t.Fatalf("LoadBookmarks mismatch: %+v err=%v", loadedBM, err)
	}
}

// Legacy structs mirror the pre-workspace/ ui/views/store.go JSON shape.
type oldThreadMessage struct {
	ID        string   `json:"id"`
	Role      string   `json:"role"`
	Text      string   `json:"text"`
	Model     string   `json:"model,omitempty"`
	Cites     []string `json:"cites,omitempty"`
	OutputID  string   `json:"output_id,omitempty"`
	CreatedAt string   `json:"created_at"`
}

type oldThread struct {
	ID        string             `json:"id"`
	Title     string             `json:"title"`
	BookIDs   []string           `json:"book_ids,omitempty"`
	Messages  []oldThreadMessage `json:"messages"`
	UpdatedAt string             `json:"updated_at"`
}

type oldOutput struct {
	ID        string        `json:"id"`
	Kind      string        `json:"kind"`
	Title     string        `json:"title"`
	ThreadID  string        `json:"thread_id,omitempty"`
	Summary   string        `json:"summary"`
	Markdown  string        `json:"markdown,omitempty"`
	Slides    []OutputSlide `json:"slides,omitempty"`
	Rows      []OutlineRow  `json:"rows,omitempty"`
	Cites     []string      `json:"cites,omitempty"`
	UpdatedAt string        `json:"updated_at"`
}

type oldAnnotation struct {
	ID           string   `json:"id"`
	BookID       string   `json:"book_id"`
	SectionID    string   `json:"section_id"`
	ParagraphIdx int      `json:"paragraph_idx"`
	Quote        string   `json:"quote"`
	Note         string   `json:"note"`
	Tags         []string `json:"tags,omitempty"`
	CreatedAt    string   `json:"created_at"`
}

type oldWorkspace struct {
	Threads     []oldThread     `json:"threads"`
	Outputs     []oldOutput     `json:"outputs"`
	Annotations []oldAnnotation `json:"annotations"`
}

func writeLegacy(t *testing.T, root, rel string, ws oldWorkspace) []byte {
	t.Helper()
	raw, err := json.MarshalIndent(ws, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestMigrateLegacyWorkspaceIdempotent(t *testing.T) {
	root := t.TempDir()
	legacy := oldWorkspace{
		Threads: []oldThread{{
			ID:      "thr_legacy",
			Title:   "Legacy thread",
			BookIDs: []string{"b_1"},
			Messages: []oldThreadMessage{
				{ID: "msg_1", Role: "user", Text: "question", CreatedAt: "2026-01-01 00:00"},
				{ID: "msg_2", Role: "assistant", Text: "answer", OutputID: "out_legacy", CreatedAt: "2026-01-01 00:01"},
			},
			UpdatedAt: "2026-01-01 00:01",
		}},
		Outputs: []oldOutput{{
			ID:        "out_legacy",
			Kind:      "ppt",
			Title:     "Legacy deck",
			ThreadID:  "thr_legacy",
			Summary:   "summary",
			Slides:    []OutputSlide{{Title: "S1", Bullets: []string{"b"}, Cites: []string{"a_1"}}},
			UpdatedAt: "2026-01-01 00:01",
		}},
		Annotations: []oldAnnotation{
			{ID: "ann_1", BookID: "b_1", SectionID: "sec_1", ParagraphIdx: 2, Quote: "选文", Note: "note 1", Tags: []string{"t"}, CreatedAt: "2026-01-01 00:00"},
			{ID: "ann_2", BookID: "b_1", Quote: "另一段", Note: "note 2", CreatedAt: "2026-01-01 00:00"},
			{ID: "ann_3", BookID: "b_2", Note: "book note", CreatedAt: "2026-01-02 00:00"},
		},
	}
	original := writeLegacy(t, root, filepath.Join(".ardea", "workspace.json"), legacy)

	res, err := MigrateLegacyWorkspace(root)
	if err != nil {
		t.Fatalf("MigrateLegacyWorkspace: %v", err)
	}
	if !res.Migrated || res.AlreadyMigrated || res.Conflict {
		t.Fatalf("unexpected result flags: %+v", res)
	}
	if !res.FromArdea {
		t.Fatalf("expected from_ardea=true: %+v", res)
	}
	if res.Threads != 1 || res.Outputs != 1 || res.Annotations != 3 {
		t.Fatalf("unexpected counts: %+v", res)
	}

	backupPath := filepath.Join(root, "workspace", ".migration-backup", "ardea-workspace.json")
	backup, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(backup) != string(original) {
		t.Fatal("backup content differs from legacy file")
	}
	if len(res.Backups) != 1 || res.Backups[0] != "workspace/.migration-backup/ardea-workspace.json" {
		t.Fatalf("unexpected backups: %+v", res.Backups)
	}
	markerPath := filepath.Join(root, "workspace", ".migrated.json")
	markerRaw, err := os.ReadFile(markerPath)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var marker migrationMarker
	if err := json.Unmarshal(markerRaw, &marker); err != nil {
		t.Fatalf("decode marker: %v", err)
	}
	if marker.Version != 1 || marker.MigratedAt == "" || !marker.FromArdea || marker.Threads != 1 || marker.Outputs != 1 || marker.Annotations != 3 {
		t.Fatalf("unexpected marker: %+v", marker)
	}
	if len(marker.Sources) != 1 || marker.Sources[0] != ".ardea/workspace.json" {
		t.Fatalf("unexpected marker sources: %+v", marker.Sources)
	}

	if _, err := os.Stat(filepath.Join(root, ".ardea", "workspace.json")); err != nil {
		t.Fatalf("legacy file should remain untouched: %v", err)
	}

	th, err := LoadThread(root, "thr_legacy")
	if err != nil || th.Title != "Legacy thread" || th.Version != 1 || len(th.Messages) != 2 || th.Messages[1].OutputID != "out_legacy" {
		t.Fatalf("migrated thread: %+v, err=%v", th, err)
	}
	out, err := LoadOutput(root, "out_legacy")
	if err != nil || out.Title != "Legacy deck" || out.Version != 1 || out.ThreadID != "thr_legacy" || len(out.Slides) != 1 {
		t.Fatalf("migrated output: %+v, err=%v", out, err)
	}
	anns, err := LoadBookAnnotations(root, "b_1")
	if err != nil || len(anns) != 2 {
		t.Fatalf("migrated b_1 annotations: %+v, err=%v", anns, err)
	}
	if anns[0].Scope != AnnotationScopeSection || anns[0].Original == nil || anns[0].Original.Quote != "选文" || anns[0].Quote != "选文" {
		t.Fatalf("migrated annotation normalization: %+v", anns[0])
	}
	if anns[1].Scope != AnnotationScopeBook {
		t.Fatalf("expected book scope for annotation without section: %+v", anns[1])
	}

	// Second call is a strict no-op.
	again, err := MigrateLegacyWorkspace(root)
	if err != nil {
		t.Fatalf("second migration: %v", err)
	}
	if again.Migrated || !again.AlreadyMigrated || again.Threads != 1 || again.Outputs != 1 || again.Annotations != 3 {
		t.Fatalf("second migration should skip: %+v", again)
	}
	if _, err := os.Stat(filepath.Join(root, "workspace", ".migration-backup", "ardea-workspace-2.json")); !os.IsNotExist(err) {
		t.Fatalf("idempotent rerun should not create another backup: err=%v", err)
	}
}

func TestMigrateLegacyWorkspaceConflictDualPreserve(t *testing.T) {
	root := t.TempDir()
	wsA := oldWorkspace{
		Threads: []oldThread{{
			ID:        "thr_shared",
			Title:     "From ardea",
			Messages:  []oldThreadMessage{{ID: "msg_a", Role: "user", Text: "A", OutputID: "out_shared", CreatedAt: "t1"}},
			UpdatedAt: "t1",
		}},
		Outputs:     []oldOutput{{ID: "out_shared", Kind: "md", Title: "Out A", ThreadID: "thr_shared", Summary: "A", UpdatedAt: "t1"}},
		Annotations: []oldAnnotation{{ID: "ann_shared", BookID: "b_1", Note: "Note A", CreatedAt: "t1"}},
	}
	wsB := oldWorkspace{
		Threads: []oldThread{{
			ID:        "thr_shared",
			Title:     "From ardea.old",
			Messages:  []oldThreadMessage{{ID: "msg_b", Role: "user", Text: "B", OutputID: "out_shared", CreatedAt: "t2"}},
			UpdatedAt: "t2",
		}},
		Outputs:     []oldOutput{{ID: "out_shared", Kind: "md", Title: "Out B", ThreadID: "thr_shared", Summary: "B", UpdatedAt: "t2"}},
		Annotations: []oldAnnotation{{ID: "ann_shared", BookID: "b_1", Note: "Note B", CreatedAt: "t2"}},
	}
	writeLegacy(t, root, filepath.Join(".ardea", "workspace.json"), wsA)
	writeLegacy(t, root, filepath.Join(".ardea.old", "workspace.json"), wsB)

	res, err := MigrateLegacyWorkspace(root)
	if err != nil {
		t.Fatalf("MigrateLegacyWorkspace: %v", err)
	}
	if !res.Migrated || !res.Conflict {
		t.Fatalf("expected conflict migration: %+v", res)
	}
	if res.Threads != 2 || res.Outputs != 2 || res.Annotations != 2 || res.RenamedIDs != 3 {
		t.Fatalf("unexpected counts: %+v", res)
	}

	data, err := LoadWorkspaceData(root)
	if err != nil {
		t.Fatalf("LoadWorkspaceData: %v", err)
	}
	if len(data.Threads) != 2 || len(data.Outputs) != 2 || len(data.Annotations) != 2 {
		t.Fatalf("conflict lost data: %+v", data)
	}

	titles := map[string]Thread{}
	for _, th := range data.Threads {
		titles[th.Title] = th
	}
	thA, okA := titles["From ardea"]
	thB, okB := titles["From ardea.old"]
	if !okA || !okB {
		t.Fatalf("both threads must be preserved: %+v", data.Threads)
	}
	if thA.ID != "thr_shared" || thB.ID == "thr_shared" || !strings.HasPrefix(thB.ID, "thr_") {
		t.Fatalf("expected renamed conflicting thread: %+v / %+v", thA, thB)
	}

	outTitles := map[string]OutputDoc{}
	for _, o := range data.Outputs {
		outTitles[o.Title] = o
	}
	outA := outTitles["Out A"]
	outB := outTitles["Out B"]
	if outA.ID != "out_shared" || outB.ID == "out_shared" {
		t.Fatalf("expected renamed conflicting output: %+v / %+v", outA, outB)
	}
	if outB.ThreadID != thB.ID {
		t.Fatalf("output thread_id should follow renamed thread: %+v, want %s", outB, thB.ID)
	}
	if thB.Messages[0].OutputID != outB.ID {
		t.Fatalf("thread message output_id should follow renamed output: %+v, want %s", thB.Messages[0], outB.ID)
	}
	if outA.ThreadID != thA.ID || thA.Messages[0].OutputID != outA.ID {
		t.Fatalf("first legacy refs should stay intact: %+v / %+v", outA, thA)
	}

	notes := map[string]bool{}
	for _, a := range data.Annotations {
		notes[a.Note] = true
		if a.ID == "ann_shared" && a.Note != "Note A" {
			t.Fatalf("original annotation id should belong to first legacy: %+v", a)
		}
	}
	if !notes["Note A"] || !notes["Note B"] {
		t.Fatalf("both annotations must be preserved: %+v", data.Annotations)
	}

	for _, name := range []string{"ardea-workspace.json", "ardea-old-workspace.json"} {
		if _, err := os.Stat(filepath.Join(root, "workspace", ".migration-backup", name)); err != nil {
			t.Fatalf("missing backup %s: %v", name, err)
		}
	}
}

func TestMigrateLegacyWorkspaceNoLegacyAndCorrupt(t *testing.T) {
	root := t.TempDir()
	res, err := MigrateLegacyWorkspace(root)
	if err != nil || res.Migrated || res.AlreadyMigrated {
		t.Fatalf("no legacy files: %+v, err=%v", res, err)
	}
	if _, err := os.Stat(filepath.Join(root, "workspace", ".migrated.json")); !os.IsNotExist(err) {
		t.Fatalf("marker should not be written without legacy data: err=%v", err)
	}

	if err := os.MkdirAll(filepath.Join(root, ".ardea"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".ardea", "workspace.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := MigrateLegacyWorkspace(root); err == nil {
		t.Fatal("expected corrupt legacy file to fail migration")
	}
	if _, err := os.Stat(filepath.Join(root, "workspace", ".migrated.json")); !os.IsNotExist(err) {
		t.Fatalf("marker must not be written after failure: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "workspace", ".migration-backup")); !os.IsNotExist(err) {
		t.Fatalf("corrupt legacy should fail before backup/apply: err=%v", err)
	}
}

func TestMigrateLegacyWorkspaceIdenticalFiles(t *testing.T) {
	root := t.TempDir()
	ws := oldWorkspace{
		Threads:     []oldThread{{ID: "thr_same", Title: "Same", UpdatedAt: "t"}},
		Annotations: []oldAnnotation{{ID: "ann_same", BookID: "b_1", Note: "n", CreatedAt: "t"}},
	}
	writeLegacy(t, root, filepath.Join(".ardea", "workspace.json"), ws)
	writeLegacy(t, root, filepath.Join(".ardea.old", "workspace.json"), ws)

	res, err := MigrateLegacyWorkspace(root)
	if err != nil {
		t.Fatalf("MigrateLegacyWorkspace: %v", err)
	}
	if res.Conflict || res.Threads != 1 || res.Annotations != 1 || res.RenamedIDs != 0 {
		t.Fatalf("identical legacy files should migrate once: %+v", res)
	}
	data, err := LoadWorkspaceData(root)
	if err != nil || len(data.Threads) != 1 || len(data.Annotations) != 1 {
		t.Fatalf("identical files produced duplicates: %+v, err=%v", data, err)
	}
	for _, name := range []string{"ardea-workspace.json", "ardea-old-workspace.json"} {
		if _, err := os.Stat(filepath.Join(root, "workspace", ".migration-backup", name)); err != nil {
			t.Fatalf("missing backup %s: %v", name, err)
		}
	}
}

func TestMigrateLegacyWorkspaceRecoverAfterLostMarker(t *testing.T) {
	root := t.TempDir()
	writeLegacy(t, root, filepath.Join(".ardea", "workspace.json"), oldWorkspace{
		Threads:     []oldThread{{ID: "thr_1", Title: "T", Messages: []oldThreadMessage{{ID: "msg_1", Role: "user", Text: "q", CreatedAt: "t"}}, UpdatedAt: "t"}},
		Outputs:     []oldOutput{{ID: "out_1", Kind: "md", Title: "O", Summary: "S", UpdatedAt: "t"}},
		Annotations: []oldAnnotation{{ID: "ann_1", BookID: "b_1", Note: "n", CreatedAt: "t"}},
	})
	if _, err := MigrateLegacyWorkspace(root); err != nil {
		t.Fatalf("first migration: %v", err)
	}
	if err := os.Remove(filepath.Join(root, "workspace", ".migrated.json")); err != nil {
		t.Fatal(err)
	}
	res, err := MigrateLegacyWorkspace(root)
	if err != nil {
		t.Fatalf("recovery migration: %v", err)
	}
	if !res.Migrated || res.RenamedIDs != 0 {
		t.Fatalf("existing identical objects should not be renamed: %+v", res)
	}
	data, err := LoadWorkspaceData(root)
	if err != nil || len(data.Threads) != 1 || len(data.Outputs) != 1 || len(data.Annotations) != 1 {
		t.Fatalf("recovery duplicated objects: %+v, err=%v", data, err)
	}
	thEntries, err := os.ReadDir(threadsDir(root))
	if err != nil || len(thEntries) != 1 {
		t.Fatalf("unexpected thread files: %v, err=%v", thEntries, err)
	}
}

func TestMigrateLegacyWorkspaceInvalidIDs(t *testing.T) {
	root := t.TempDir()
	writeLegacy(t, root, filepath.Join(".ardea", "workspace.json"), oldWorkspace{
		Threads: []oldThread{{
			ID:       "../escape",
			Title:    "Evil thread",
			Messages: []oldThreadMessage{{ID: "", Role: "user", Text: "q", CreatedAt: "t"}},
		}},
		Outputs: []oldOutput{{ID: "a/b", Kind: "md", Title: "Evil output", Summary: "s"}},
	})
	res, err := MigrateLegacyWorkspace(root)
	if err != nil {
		t.Fatalf("migration should rename unsafe ids: %v", err)
	}
	if !res.Migrated || res.RenamedIDs != 2 {
		t.Fatalf("expected unsafe ids renamed: %+v", res)
	}
	data, err := LoadWorkspaceData(root)
	if err != nil || len(data.Threads) != 1 || len(data.Outputs) != 1 {
		t.Fatalf("load migrated unsafe ids: %+v, err=%v", data, err)
	}
	if !strings.HasPrefix(data.Threads[0].ID, "thr_") || !strings.HasPrefix(data.Outputs[0].ID, "out_") {
		t.Fatalf("ids not replaced with safe random ids: %+v / %+v", data.Threads[0], data.Outputs[0])
	}
	if data.Threads[0].Messages[0].ID == "" || !strings.HasPrefix(data.Threads[0].Messages[0].ID, "msg_") {
		t.Fatalf("missing message id should be generated: %+v", data.Threads[0].Messages[0])
	}
	if _, err := os.Stat(filepath.Join(root, "escape.json")); !os.IsNotExist(err) {
		t.Fatalf("path traversal wrote outside workspace: err=%v", err)
	}

	root2 := t.TempDir()
	writeLegacy(t, root2, filepath.Join(".ardea", "workspace.json"), oldWorkspace{
		Annotations: []oldAnnotation{{ID: "ann_1", BookID: "../escape", Note: "n", CreatedAt: "t"}},
	})
	if _, err := MigrateLegacyWorkspace(root2); err == nil {
		t.Fatal("expected unsafe annotation book_id to fail migration")
	}
}
