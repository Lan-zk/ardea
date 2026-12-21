package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
)

type parseGate struct {
	ctx     context.Context
	opts    parser.ParseOptions
	release chan struct{}
}
type blockingParser chan parseGate

func (blockingParser) Name() string             { return "blocked" }
func (blockingParser) Supports(ext string) bool { return ext == ".md" }
func (p blockingParser) Parse(ctx context.Context, o parser.ParseOptions) (*model.CanonicalDocument, error) {
	g := parseGate{ctx, o, make(chan struct{})}
	p <- g
	// Simulate an OCR worker which returns a successful result even after cancellation.
	<-g.release
	o.ParserHint = "markdown"
	return parser.NewDefaultRegistry().Parse(context.WithoutCancel(ctx), o)
}

type outcome struct {
	res *AddResult
	err error
}

func (p blockingParser) start(t *testing.T, ctx context.Context, s *Service, path string, reparse bool) (parseGate, <-chan outcome) {
	t.Helper()
	result := make(chan outcome, 1)
	go func() {
		r, e := s.AddBook(ctx, path, AddOptions{Parser: "blocked", Reparse: reparse})
		result <- outcome{r, e}
	}()
	select {
	case g := <-p:
		if filepath.Base(g.opts.SourcePath) != "input.md" {
			t.Fatal(g.opts.SourcePath)
		}
		return g, result
	case r := <-result:
		t.Fatalf("parser skipped: %+v", r)
	case <-time.After(10 * time.Second):
		t.Fatal("parser blocked before entry")
	}
	return parseGate{}, nil
}

func importFixture(t *testing.T) (*Service, blockingParser, string) {
	t.Helper()
	root := phaseRoot(t)
	p := make(blockingParser)
	reg := parser.NewDefaultRegistry()
	reg.Register(p)
	s := phaseOpen(t, root, WithParserRegistry(reg), WithProvider(buildMock{}))
	src := filepath.Join(t.TempDir(), "book.md")
	phaseCheck(t, os.WriteFile(src, []byte("# Grace\n\nGrace is a gift.\n"), 0600))
	return s, p, src
}

func TestDeleteDuringImportAndABA(t *testing.T) {
	for _, reparse := range []bool{false, true} {
		t.Run(map[bool]string{false: "new", true: "reparse"}[reparse], func(t *testing.T) {
			s, p, path := importFixture(t)
			ctx := t.Context()
			if reparse {
				_, err := s.AddBook(ctx, path, AddOptions{})
				phaseCheck(t, err)
			}
			old, done := p.start(t, ctx, s, path, reparse)
			id := old.opts.BookID
			for _, force := range []bool{false, true} {
				if _, err := s.AddBook(ctx, path, AddOptions{Reparse: force}); !errors.Is(err, ErrBookImportBusy) {
					t.Fatal(err)
				}
			}
			_, err := s.RemoveBook(ctx, id)
			phaseCheck(t, err)
			if old.ctx.Err() == nil {
				t.Fatal("worker still active")
			}
			state, err := loadRevisions(s.Lib)
			phaseCheck(t, err)
			deleted := state.Books[id]
			if !deleted.Deleted || deleted.ActiveRev != "" || deleted.Generation == 0 {
				t.Fatal(deleted)
			}
			if _, err = os.Stat(old.opts.SourcePath); err != nil {
				t.Fatal(err)
			}
			fresh, newDone := p.start(t, ctx, s, path, false)
			close(old.release)
			if r := <-done; !errors.Is(r.err, context.Canceled) {
				t.Fatal(r)
			}
			if _, err = s.AddBook(ctx, path, AddOptions{}); !errors.Is(err, ErrBookImportBusy) {
				t.Fatal("lost new registration", err)
			}
			close(fresh.release)
			r := <-newDone
			phaseCheck(t, r.err)
			state, err = loadRevisions(s.Lib)
			phaseCheck(t, err)
			if b := state.Books[id]; b.Generation != deleted.Generation+1 || b.ActiveRev != fresh.opts.RevisionID || b.Deleted {
				t.Fatal(b)
			}
			skip, err := s.AddBook(ctx, path, AddOptions{})
			phaseCheck(t, err)
			if !skip.Skipped || skip.RevisionID != r.res.RevisionID {
				t.Fatal(skip)
			}
		})
	}
}

func TestImportGenerationAndCancelableWait(t *testing.T) {
	s, p, path := importFixture(t)
	ctx := t.Context()
	old, done := p.start(t, ctx, s, path, false)
	// A different process can change the generation without canceling this context.
	phaseCheck(t, writeJSONAtomic(revisionsPath(s.Lib), RevisionsState{2, map[string]BookStateRecord{old.opts.BookID: {SHA256: old.opts.SHA256, Generation: 1, Deleted: true}}}))
	close(old.release)
	if r := <-done; !errors.Is(r.err, ErrConcurrentBookMutation) {
		t.Fatal(r)
	}
	wait, cancel := context.WithCancel(ctx)
	defer cancel()
	g, result := p.start(t, wait, s, path, false)
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	phaseCheck(t, err)
	defer unlock()
	close(g.release)
	cancel()
	select {
	case r := <-result:
		if !errors.Is(r.err, context.Canceled) {
			t.Fatal(r)
		}
	case <-time.After(time.Second):
		t.Fatal("wait ignored cancellation")
	}
}

type buildMock struct{}

func (buildMock) EstimateCost(string, int, int) float64 { return 0 }
func (buildMock) Embed(_ context.Context, in []string) ([][]float32, error) {
	out := make([][]float32, len(in))
	for i := range out {
		out[i] = []float32{1, 0}
	}
	return out, nil
}
func (buildMock) ChatText(context.Context, llm.ChatRequest) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: "## Grace\n\nGrace is a gift."}, nil
}
func (buildMock) ChatJSON(_ context.Context, r llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	data := "{}"
	if strings.Contains(r.Messages[0].Content, "S1") {
		data = `{"summary":"Grace","mentions":[{"surface":"Grace","kind":"concept"}],"claims":[{"proposition":"gift","proposer":"author","author_stance":"endorse","evidence_quote":"Grace is a gift."}]}`
	}
	return &llm.ChatResponse{Content: data}, json.Unmarshal([]byte(data), target)
}

func TestBuildReindexDuringParse(t *testing.T) {
	s, p, path := importFixture(t)
	ctx := t.Context()
	first, err := s.AddBook(ctx, path, AddOptions{})
	phaseCheck(t, err)
	g, done := p.start(t, ctx, s, path, true)
	engine := pipeline.NewEngine(s.Lib, s.Meta, s.Lexical, s.Vector, s.Provider, s.Budget)
	_, err = engine.RunBuild(ctx, pipeline.BuildOptions{Concurrency: 1})
	phaseCheck(t, err)
	_, err = s.Reindex(ctx)
	phaseCheck(t, err)
	records, err := s.Meta.ListAnchorsByBook(ctx, first.BookID)
	phaseCheck(t, err)
	if len(records) != 1 {
		t.Fatalf("build anchors: %+v", records)
	}
	phaseCheck(t, workspace.SaveBookAnnotations(s.Lib.Root, first.BookID, []workspace.Annotation{{Scope: "anchor", Anchor: &records[0]}, {Scope: "book", Anchor: &records[0]}}))
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	phaseCheck(t, err)
	close(g.release)
	select {
	case r := <-done:
		unlock()
		t.Fatalf("commit did not wait: %v", r.err)
	case <-time.After(5200 * time.Millisecond):
		unlock()
	}
	r := <-done
	phaseCheck(t, r.err)
	if r.res.ReboundAnchors != 1 {
		t.Fatal(r.res)
	}
	notes, err := workspace.LoadBookAnnotations(s.Lib.Root, first.BookID)
	phaseCheck(t, err)
	if notes[0].Anchor.RevisionID != r.res.RevisionID || notes[1].Anchor.RevisionID != first.RevisionID {
		t.Fatal(notes)
	}
	a, err := s.Meta.GetAnchor(ctx, records[0].AnchorID)
	phaseCheck(t, err)
	if a.RevisionID != r.res.RevisionID || a.Status != model.AnchorActive {
		t.Fatal(a)
	}
}

func setupAnnotationMigration(t *testing.T) (*Service, blockingParser, string, string, model.Anchor) {
	t.Helper()
	s, p, path := importFixture(t)
	ctx := t.Context()
	first, err := s.AddBook(ctx, path, AddOptions{})
	phaseCheck(t, err)
	engine := pipeline.NewEngine(s.Lib, s.Meta, s.Lexical, s.Vector, s.Provider, s.Budget)
	_, err = engine.RunBuild(ctx, pipeline.BuildOptions{Concurrency: 1})
	phaseCheck(t, err)
	records, err := s.Meta.ListAnchorsByBook(ctx, first.BookID)
	phaseCheck(t, err)
	if len(records) != 1 {
		t.Fatalf("build anchors: %+v", records)
	}
	old := records[0]
	phaseCheck(t, workspace.SaveBookAnnotations(s.Lib.Root, first.BookID, []workspace.Annotation{{
		ID: "ann_old", BookID: first.BookID, Scope: workspace.AnnotationScopeAnchor, Note: "old", Anchor: &old,
	}}))
	return s, p, path, first.BookID, old
}

func TestAnnotationMigrationPreservesConcurrentWrite(t *testing.T) {
	for _, rollback := range []bool{false, true} {
		t.Run(map[bool]string{false: "commit", true: "rollback"}[rollback], func(t *testing.T) {
			s, p, path, bookID, oldAnchor := setupAnnotationMigration(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			g, done := p.start(t, ctx, s, path, true)
			newAnchor := oldAnchor
			var hookErr error
			injected := false
			beforeAnnotationCommit = func() {
				beforeAnnotationCommit = nil
				injected = true
				hookErr = workspace.UpdateBookAnnotations(s.Lib.Root, bookID, func(anns []workspace.Annotation) ([]workspace.Annotation, bool, error) {
					return append(anns, workspace.Annotation{
						ID: "ann_new", BookID: bookID, Scope: workspace.AnnotationScopeAnchor, Note: "concurrent", Anchor: &newAnchor,
					}), true, nil
				})
				if rollback {
					cancel()
				}
			}
			defer func() { beforeAnnotationCommit = nil }()
			close(g.release)
			r := <-done
			if !injected || hookErr != nil {
				t.Fatalf("hook injected=%v err=%v (commit err=%v)", injected, hookErr, r.err)
			}
			if rollback {
				if !errors.Is(r.err, context.Canceled) {
					t.Fatalf("expected canceled commit, got %v", r.err)
				}
			} else {
				phaseCheck(t, r.err)
			}
			notes, err := workspace.LoadBookAnnotations(s.Lib.Root, bookID)
			phaseCheck(t, err)
			if len(notes) != 2 {
				t.Fatalf("expected 2 annotations, got %+v", notes)
			}
			byID := map[string]workspace.Annotation{}
			for _, n := range notes {
				byID[n.ID] = n
			}
			oldNote, newNote := byID["ann_old"], byID["ann_new"]
			if oldNote.Anchor == nil || newNote.Anchor == nil || newNote.Anchor.AnchorID != oldAnchor.AnchorID || newNote.Note != "concurrent" {
				t.Fatalf("annotations corrupted: %+v", notes)
			}
			wantRev := oldAnchor.RevisionID
			if !rollback {
				wantRev = r.res.RevisionID
			}
			if oldNote.Anchor.RevisionID != wantRev {
				t.Fatalf("old anchor revision = %s, want %s", oldNote.Anchor.RevisionID, wantRev)
			}
			if newNote.Anchor.RevisionID != oldAnchor.RevisionID {
				t.Fatalf("concurrent annotation was migrated: %+v", newNote)
			}
		})
	}
}

type brokenIndex struct{ storage.LexicalIndex }

func (brokenIndex) IndexDocument(context.Context, *model.CanonicalDocument, map[string][]string) error {
	return errors.New("injected index failure")
}

func TestImportRecovery(t *testing.T) {
	s, _, path := importFixture(t)
	ctx := t.Context()
	root := s.Lib.Root
	first, err := s.AddBook(ctx, path, AddOptions{})
	phaseCheck(t, err)
	id := first.BookID
	log := filepath.Join(root, "build", "commits", id+".json")
	doc, err := readDocument(s.Lib.DocIRPath(id, first.RevisionID))
	phaseCheck(t, err)
	if filepath.IsAbs(doc.Book.SourcePath) || filepath.IsAbs(doc.Revision.DocIRPath) {
		t.Fatal(doc.Book)
	}
	orphan := s.Lib.DocIRPath(id, "uncommitted")
	phaseCheck(t, writeJSONAtomic(orphan, doc))
	phaseCheck(t, os.WriteFile(orphan+".tmp", []byte("{"), 0600))
	phaseCheck(t, writeJSONAtomic(log, commitIntent{BookID: id, SHA256: doc.Book.SHA256, ExpectedGen: 1, TargetGen: 2, PrevRev: first.RevisionID, NewRev: "uncommitted", Stage: "staged", Undo: map[string][]byte{"annotations": []byte("[]")}}))
	phaseCheck(t, workspace.SaveBookAnnotations(root, id, []workspace.Annotation{{Note: "partial"}}))
	_, err = s.Reindex(ctx)
	phaseCheck(t, err)
	for _, f := range []string{log, orphan, orphan + ".tmp"} {
		if _, err = os.Stat(f); !os.IsNotExist(err) {
			t.Fatal(f, err)
		}
	}
	notes, err := workspace.LoadBookAnnotations(root, id)
	phaseCheck(t, err)
	if len(notes) != 0 {
		t.Fatal(notes)
	}
	s.Lexical = brokenIndex{s.Lexical}
	_, err = s.AddBook(ctx, path, AddOptions{Reparse: true})
	if !errors.Is(err, ErrCommittedIndexRecoveryNeeded) {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	phaseCheck(t, err)
	var in commitIntent
	phaseCheck(t, json.Unmarshal(raw, &in))
	if in.Stage != "committed" || in.NewRev == first.RevisionID {
		t.Fatal(in)
	}
	// Reproduce the narrower crash window between manifest and journal renames.
	in.Stage = "staged"
	phaseCheck(t, writeJSONAtomic(log, in))
	phaseCheck(t, s.Close())
	s = phaseOpen(t, root)
	b, err := s.Meta.GetBook(ctx, id)
	phaseCheck(t, err)
	if b.ActiveRevID != in.NewRev {
		t.Fatal(b)
	}
	if _, err = os.Stat(log); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	hits, err := s.Search(ctx, storage.SearchQuery{Mode: storage.SearchLexical, Query: "gift"})
	phaseCheck(t, err)
	if len(hits) != 2 {
		t.Fatal(hits)
	}
}

func TestRevisionAuthority(t *testing.T) {
	s, _, path := importFixture(t)
	ctx := t.Context()
	first, err := s.AddBook(ctx, path, AddOptions{})
	phaseCheck(t, err)
	file := revisionsPath(s.Lib)
	for _, bad := range []string{"", "{", "null", `{"version":2}`} {
		phaseCheck(t, os.WriteFile(file, []byte(bad), 0600))
		if _, err = s.Reindex(ctx); err == nil || !strings.Contains(err.Error(), "revisions.json") {
			t.Fatal(bad, err)
		}
	}
	phaseCheck(t, writeJSONAtomic(file, map[string]string{first.BookID: first.RevisionID}))
	state, err := loadRevisions(s.Lib)
	phaseCheck(t, err)
	rec := state.Books[first.BookID]
	if rec.Generation != 1 || rec.ActiveRev != first.RevisionID || len(rec.SHA256) != 64 {
		t.Fatal(rec)
	}
	state.Books["shared"] = rec
	phaseCheck(t, writeJSONAtomic(file, state))
	doc, err := readDocument(s.Lib.DocIRPath(first.BookID, first.RevisionID))
	phaseCheck(t, err)
	_, err = s.RemoveBook(ctx, first.BookID)
	phaseCheck(t, err)
	_, err = os.Stat(filepath.Join(s.Lib.Root, doc.Book.SourcePath))
	phaseCheck(t, err)
	state, err = loadRevisions(s.Lib)
	phaseCheck(t, err)
	delete(state.Books, "shared")
	phaseCheck(t, writeJSONAtomic(file, state))
	phaseCheck(t, writeJSONAtomic(s.Lib.DocIRPath(first.BookID, first.RevisionID), doc))
	res, err := s.Reindex(ctx)
	phaseCheck(t, err)
	if res.BooksIndexed != 0 {
		t.Fatal(res)
	}
	phaseCheck(t, os.Remove(file))
	res, err = s.Reindex(ctx)
	phaseCheck(t, err)
	if res.BooksIndexed != 1 {
		t.Fatal(res)
	}
	state, err = loadRevisions(s.Lib)
	phaseCheck(t, err)
	rec.SHA256 = strings.Repeat("0", 64)
	state.Books[first.BookID] = rec
	phaseCheck(t, writeJSONAtomic(file, state))
	if _, err = s.AddBook(ctx, path, AddOptions{}); err == nil || !strings.Contains(err.Error(), "collision") {
		t.Fatal(err)
	}
}

func TestOlderOCRFinishesAfterNewCommit(t *testing.T) {
	s, p, path := importFixture(t)
	ctx := t.Context()
	old, done := p.start(t, ctx, s, path, false)
	_, err := s.RemoveBook(ctx, old.opts.BookID)
	phaseCheck(t, err)
	fresh, err := s.AddBook(ctx, path, AddOptions{})
	phaseCheck(t, err)
	close(old.release)
	if r := <-done; !errors.Is(r.err, context.Canceled) {
		t.Fatal(r)
	}
	b, err := s.Meta.GetBook(ctx, fresh.BookID)
	phaseCheck(t, err)
	if b.ActiveRevID != fresh.RevisionID {
		t.Fatal(b)
	}
}
