package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage/bleve"
	"github.com/Lan-zk/ardea/internal/storage/hnsw"
	"github.com/Lan-zk/ardea/internal/storage/sqlite"
	"github.com/Lan-zk/ardea/internal/workspace"
)

var (
	ErrBookImportBusy               = errors.New("book import already in progress")
	ErrConcurrentBookMutation       = errors.New("book changed during import")
	ErrCommittedIndexRecoveryNeeded = errors.New("book committed, index recovery needed")
)

type importTask struct {
	ID     string
	Cancel context.CancelFunc
	SHA256 string
}

func safeName(name string) bool {
	return filepath.IsLocal(name) && name != "." && !strings.ContainsAny(name, `/\*?[]`)
}

func (s *Service) beginImport(ctx context.Context, id string, task importTask, reparse bool) (uint64, *AddResult, error) {
	if s.Lexical == nil {
		return 0, nil, errBleveRequired
	}
	if err := s.recoverPendingTransactions(ctx); err != nil {
		return 0, nil, err
	}
	state, err := loadRevisions(s.Lib)
	if err != nil {
		return 0, nil, err
	}
	r := state.Books[id]
	book, err := s.Meta.GetBook(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, nil, err
	}
	if (r.SHA256 != "" && r.SHA256 != task.SHA256) || (book != nil && book.SHA256 != task.SHA256) {
		return 0, nil, fmt.Errorf("SHA-256 collision for %s", id)
	}
	s.inFlightMu.Lock()
	_, busy := s.inFlight[id]
	s.inFlightMu.Unlock()
	if busy {
		return 0, nil, ErrBookImportBusy
	}
	if !reparse && r.ActiveRev != "" {
		if book == nil || book.ActiveRevID != r.ActiveRev {
			doc, err := readDocument(s.Lib.DocIRPath(id, r.ActiveRev))
			if err != nil {
				return 0, nil, err
			}
			if doc.Book.SHA256 != task.SHA256 {
				return 0, nil, fmt.Errorf("SHA-256 collision for %s", id)
			}
			return 0, &AddResult{BookID: id, RevisionID: r.ActiveRev, Title: doc.Book.Title, Format: doc.Book.Format, Sections: len(doc.Sections), Skipped: true}, nil
		}
		secs, err := s.Meta.ListSections(ctx, id, r.ActiveRev)
		if err != nil {
			return 0, nil, err
		}
		return 0, &AddResult{BookID: id, RevisionID: r.ActiveRev, Title: book.Title, Format: book.Format, Sections: len(secs), Skipped: true}, nil
	}
	// The library lock prevents another registration while the skip check runs.
	s.inFlightMu.Lock()
	defer s.inFlightMu.Unlock()
	if s.inFlight == nil {
		s.inFlight = map[string]importTask{}
	}
	s.inFlight[id] = task
	return r.Generation, nil, nil
}

func (s *Service) finishImport(id string, t importTask) {
	s.inFlightMu.Lock()
	defer s.inFlightMu.Unlock()
	if s.inFlight[id].ID == t.ID {
		delete(s.inFlight, id)
	}
}

type commitIntent struct {
	BookID       string    `json:"book_id"`
	SHA256       string    `json:"sha256"`
	ExpectedGen  uint64    `json:"expected_gen"`
	TargetGen    uint64    `json:"target_gen"`
	PrevRev      string    `json:"prev_rev"`
	NewRev       string    `json:"new_rev"`
	CASRelPath   string    `json:"cas_rel_path"`
	DocIRRelPath string    `json:"doc_ir_rel_path"`
	Stage        string    `json:"stage"`
	CreatedAt    time.Time `json:"created_at"`
	// AnnotationAnchors maps annotation keys to pre-migration anchors for targeted rollback.
	AnnotationAnchors map[string]model.Anchor `json:"annotation_anchors,omitempty"`
	// Undo only files replaced before the manifest switch. A nil snapshot means absent.
	Undo   map[string][]byte `json:"undo,omitempty"`
	NewCAS bool              `json:"new_cas,omitempty"`
}

// beforeAnnotationCommit is a test seam for annotation writes landing between
// loading the migration snapshot and merging it back.
var beforeAnnotationCommit func()

func annotationAnchorKey(a workspace.Annotation) string {
	if a.ID != "" {
		return a.ID
	}
	// Legacy annotations may lack IDs; anchor IDs survive migration unchanged.
	if a.Anchor != nil && a.Anchor.AnchorID != "" {
		return "anchor:" + a.Anchor.AnchorID
	}
	return ""
}

func (s *Service) assetPath(id, kind string) string {
	if kind == "annotations" {
		return filepath.Join(s.Lib.Root, "workspace", "annotations", id+".json")
	}
	return filepath.Join(s.Lib.Root, "build", "anchors", id+".jsonl")
}

func (s *Service) commitImport(ctx context.Context, doc *model.CanonicalDocument, input string, gen uint64) (stats anchor.MigrationStats, err error) {
	if err = s.recoverPendingTransactions(ctx); err != nil {
		return stats, err
	}
	state, err := loadRevisions(s.Lib)
	if err != nil {
		return stats, err
	}
	id, rev, sha := doc.Book.BookID, doc.Revision.RevisionID, doc.Book.SHA256
	prev := state.Books[id]
	if prev.Generation != gen || prev.SHA256 != "" && prev.SHA256 != sha {
		return stats, ErrConcurrentBookMutation
	}
	if s.Lexical == nil {
		return stats, errBleveRequired
	}
	if !safeName(rev) || rev == prev.ActiveRev {
		return stats, fmt.Errorf("invalid revision %q", rev)
	}
	old, err := s.Meta.ListAnchorsByBook(ctx, id)
	if err != nil {
		return stats, err
	}
	migrated, stats := anchor.MigrateAnchorsWithOptions(old, doc, anchor.MigrateOptions{AmbiguityToNeedsReview: true})
	notes, err := workspace.LoadBookAnnotations(s.Lib.Root, id)
	if err != nil {
		return stats, err
	}
	var selected []model.Anchor
	var annotationKeys []string
	for _, n := range notes {
		if n.Scope == workspace.AnnotationScopeAnchor && n.Anchor != nil {
			key := annotationAnchorKey(n)
			if key == "" {
				continue
			}
			selected = append(selected, *n.Anchor)
			annotationKeys = append(annotationKeys, key)
		}
	}
	prevAnchors := map[string]model.Anchor{}
	migratedAnchors := map[string]model.Anchor{}
	if len(selected) > 0 {
		updated, _ := anchor.MigrateAnchorsWithOptions(selected, doc, anchor.MigrateOptions{AmbiguityToNeedsReview: true})
		for i, key := range annotationKeys {
			prevAnchors[key] = selected[i]
			migratedAnchors[key] = updated[i]
		}
	}
	changed := len(migratedAnchors) > 0
	if beforeAnnotationCommit != nil {
		beforeAnnotationCommit()
	}

	ext := filepath.Ext(input)
	doc.Book.SourcePath = filepath.ToSlash(filepath.Join("sources", "sha256", sha[:2], sha+ext))
	doc.Revision.DocIRPath = filepath.ToSlash(filepath.Join("build", "doc-ir", id+"@"+rev+".json"))
	intent := commitIntent{
		BookID: id, SHA256: sha, ExpectedGen: gen, TargetGen: gen + 1,
		PrevRev: prev.ActiveRev, NewRev: rev,
		CASRelPath: doc.Book.SourcePath, DocIRRelPath: doc.Revision.DocIRPath,
		Stage: "staged", CreatedAt: time.Now().UTC(), Undo: map[string][]byte{},
	}
	if changed {
		intent.AnnotationAnchors = prevAnchors
	}
	if len(migrated) > 0 {
		data, e := os.ReadFile(s.assetPath(id, "anchors"))
		if e != nil && !os.IsNotExist(e) {
			return stats, e
		}
		intent.Undo["anchors"] = data
	}
	_, e := os.Lstat(filepath.Join(s.Lib.Root, intent.CASRelPath))
	intent.NewCAS = os.IsNotExist(e)
	log := filepath.Join(s.Lib.Root, "build", "commits", id+".json")
	if err = writeJSONAtomic(log, intent); err != nil {
		return stats, err
	}
	defer func() {
		if err != nil && intent.Stage == "staged" {
			err = errors.Join(err, s.rollbackIntent(intent, log))
		}
	}()
	if _, err = library.PublishCAS(s.Lib, input, sha, ext); err != nil {
		return stats, err
	}
	if err = publishDocument(s.Lib.DocIRPath(id, rev), doc); err != nil {
		return stats, err
	}
	if len(migrated) > 0 {
		if err = persistBookAnchors(s.Lib, id, migrated); err != nil {
			return stats, err
		}
	}
	if changed {
		if err = workspace.UpdateBookAnnotations(s.Lib.Root, id, func(anns []workspace.Annotation) ([]workspace.Annotation, bool, error) {
			updated := false
			for i := range anns {
				if anns[i].Scope != workspace.AnnotationScopeAnchor || anns[i].Anchor == nil {
					continue
				}
				if migrated, ok := migratedAnchors[annotationAnchorKey(anns[i])]; ok {
					cp := migrated
					anns[i].Anchor = &cp
					updated = true
				}
			}
			return anns, updated, nil
		}); err != nil {
			return stats, err
		}
	}
	if err = ctx.Err(); err != nil {
		return stats, err
	}
	state.Books[id] = BookStateRecord{SHA256: sha, ActiveRev: rev, Generation: gen + 1}
	// This rename is the only commit point. From here on recovery must roll forward.
	if err = writeJSONAtomic(revisionsPath(s.Lib), state); err != nil {
		return stats, err
	}
	intent.Stage = "committed"
	intent.Undo = nil
	intent.AnnotationAnchors = nil
	if err = writeJSONAtomic(log, intent); err == nil {
		err = s.syncImport(ctx, doc, log, intent.PrevRev != "")
	}
	if err != nil {
		return stats, fmt.Errorf("%w: %w", ErrCommittedIndexRecoveryNeeded, err)
	}
	return stats, nil
}

// A revision has a unique name under the library lock. Its temporary path must
// be recoverable even if the process exits halfway through encoding the IR.
func publishDocument(path string, doc *model.CanonicalDocument) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err = enc.Encode(doc)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func removeIfPresent(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (s *Service) rollbackIntent(in commitIntent, log string) error {
	for kind, raw := range in.Undo {
		if kind != "annotations" && kind != "anchors" {
			return fmt.Errorf("invalid commit snapshot %q", kind)
		}
		path := s.assetPath(in.BookID, kind)
		var err error
		if raw == nil {
			err = removeIfPresent(path)
		} else {
			err = writeBytesAtomic(path, raw)
		}
		if err != nil {
			return err
		}
	}
	if len(in.AnnotationAnchors) > 0 {
		if err := workspace.UpdateBookAnnotations(s.Lib.Root, in.BookID, func(anns []workspace.Annotation) ([]workspace.Annotation, bool, error) {
			restored := false
			for i := range anns {
				if anns[i].Scope != workspace.AnnotationScopeAnchor || anns[i].Anchor == nil {
					continue
				}
				if prev, ok := in.AnnotationAnchors[annotationAnchorKey(anns[i])]; ok {
					cp := prev
					anns[i].Anchor = &cp
					restored = true
				}
			}
			return anns, restored, nil
		}); err != nil {
			return err
		}
	}
	path := s.Lib.DocIRPath(in.BookID, in.NewRev)
	if err := removeIfPresent(path + ".tmp"); err != nil {
		return err
	}
	if err := removeIfPresent(path); err != nil {
		return err
	}
	if in.NewCAS {
		if err := removeIfPresent(filepath.Join(s.Lib.Root, in.CASRelPath)); err != nil {
			return err
		}
	}
	return removeIfPresent(log)
}

func (s *Service) syncImport(ctx context.Context, doc *model.CanonicalDocument, log string, reparse bool) error {
	id := doc.Book.BookID
	if err := s.Meta.UpsertDocument(ctx, doc); err != nil {
		return fmt.Errorf("upsert sqlite: %w", err)
	}
	records, _, err := s.loadAnchorRecords(id)
	if err != nil {
		return err
	}
	if len(records) > 0 {
		if err = s.Meta.SaveAnchors(ctx, records); err != nil {
			return err
		}
	}
	if err = s.Lexical.DeleteBook(ctx, id); err != nil {
		return err
	}
	syncBleveDisambiguation(s.Lib, s.Lexical)
	if err = s.Lexical.IndexDocument(ctx, doc, s.buildConceptMap(ctx)); err != nil {
		return err
	}
	if reparse {
		if err = s.Meta.DeleteBookCards(ctx, id); err != nil {
			return err
		}
		if err = s.Vector.DeleteByBook(id); err != nil {
			return err
		}
		if err = s.Vector.Save(); err != nil {
			return err
		}
		if err = removeIfPresent(s.Lib.CardsPath(id)); err != nil {
			return err
		}
		if err = s.reloadWikiLinks(ctx); err != nil {
			return err
		}
	}
	mapPath := filepath.Join(s.Lib.Root, "build", "map.json")
	if err = os.Rename(mapPath, mapPath+".stale"); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err = s.updateCommitments(id, reparse); err != nil {
		return err
	}
	return removeIfPresent(log)
}

// The manifest decides even if the process died before updating the intent stage.
func (s *Service) recoverPendingTransactions(ctx context.Context) error {
	tombs, err := loadTombstones(s.Lib)
	if err != nil {
		return err
	}
	logs, err := jsonFiles(filepath.Join(s.Lib.Root, "build", "commits"))
	if err != nil {
		return err
	}
	if len(logs) == 0 {
		if err = ensureRevisions(s.Lib); err != nil {
			return err
		}
	}
	if _, err = loadRevisions(s.Lib); err != nil {
		return err
	}
	if len(tombs) == 0 && len(logs) == 0 {
		return nil
	}
	// Never import old graphs or open possibly damaged SQLite/Bleve during
	// recovery. Seed only the active books needed for map pruning in scratch.
	root := s.Lib.Root
	scratch, err := os.MkdirTemp(root, ".ardea.staging-recovery-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	tmp := &Service{Lib: s.Lib, skipAllIndexes: true}
	defer tmp.Close()
	tmp.Meta, err = sqlite.Open(filepath.Join(scratch, "meta.sqlite"))
	if err != nil {
		return err
	}
	tmp.Lexical, err = bleve.Open(filepath.Join(scratch, "bleve"))
	if err != nil {
		return err
	}
	tmp.Vector, err = hnsw.Open(filepath.Join(scratch, "vectors.hnsw"))
	if err != nil {
		return err
	}
	state, err := loadRevisions(s.Lib)
	if err != nil {
		return err
	}
	for id, rec := range state.Books {
		if _, deleting := tombs[id]; deleting || rec.Deleted {
			continue
		}
		doc, err := readDocument(s.Lib.DocIRPath(id, rec.ActiveRev))
		if err != nil {
			return err
		}
		if err = tmp.Meta.UpsertDocument(ctx, doc); err != nil {
			return err
		}
	}
	if err = tmp.applyPending(ctx, tombs, logs); err != nil {
		return err
	}
	// Invalidate the disposable cache even if a subsequent replay fails.
	if err = removeIfPresent(filepath.Join(root, ".ardea", "generation.json")); err != nil {
		return err
	}
	if s.skipAllIndexes {
		return nil
	}
	_, err = s.reindexLocked(ctx, ReindexOptions{})
	return err
}

func (s *Service) applyPending(ctx context.Context, tombs map[string]bookTombstone, logs []string) error {
	var err error
	for _, tb := range tombs {
		if _, err = s.finishDeletion(ctx, tb); err != nil {
			return err
		}
	}
	state, err := loadRevisions(s.Lib)
	if err != nil {
		return err
	}
	for _, log := range logs {
		raw, err := os.ReadFile(log)
		if err != nil {
			return err
		}
		var in commitIntent
		if err = json.Unmarshal(raw, &in); err != nil {
			return fmt.Errorf("decode %s: %w", log, err)
		}
		if !safeName(in.BookID) || filepath.Base(log) != in.BookID+".json" || !safeName(in.NewRev) || in.TargetGen != in.ExpectedGen+1 || (in.Stage != "staged" && in.Stage != "committed") || in.NewRev == in.PrevRev {
			return fmt.Errorf("invalid commit intent %s", log)
		}
		if in.NewCAS && (len(in.SHA256) != 64 || !safeName(in.SHA256) || in.CASRelPath != "sources/sha256/"+in.SHA256[:2]+"/"+in.SHA256+filepath.Ext(in.CASRelPath)) {
			return fmt.Errorf("invalid CAS path in %s", log)
		}
		r := state.Books[in.BookID]
		switch {
		case r.Generation == in.TargetGen && r.ActiveRev == in.NewRev && r.SHA256 == in.SHA256:
			doc, err := readDocument(s.Lib.DocIRPath(in.BookID, in.NewRev))
			if err != nil {
				return err
			}
			if doc.Book.BookID != in.BookID || doc.Revision.RevisionID != in.NewRev || doc.Book.SHA256 != in.SHA256 {
				return fmt.Errorf("commit document mismatch %s", log)
			}
			if err = s.syncImport(ctx, doc, log, in.PrevRev != ""); err != nil {
				return fmt.Errorf("%w: %w", ErrCommittedIndexRecoveryNeeded, err)
			}
		case r.Generation == in.ExpectedGen && r.ActiveRev == in.PrevRev && in.Stage == "staged":
			if err = s.rollbackIntent(in, log); err != nil {
				return err
			}
		case r.Deleted && r.Generation >= in.TargetGen:
			if err = removeIfPresent(log); err != nil {
				return err
			}
		default:
			return fmt.Errorf("commit intent conflicts with revisions.json: %s", log)
		}
	}
	return nil
}
