package service

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
)

type BookStateRecord struct {
	SHA256     string `json:"sha256"`
	Generation uint64 `json:"generation"`
	ActiveRev  string `json:"active_rev,omitempty"`
	Deleted    bool   `json:"deleted,omitempty"`
}
type RevisionsState struct {
	Version int                        `json:"version"`
	Books   map[string]BookStateRecord `json:"books"`
}

func readDocument(path string) (*model.CanonicalDocument, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc model.CanonicalDocument
	if err = json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode doc-ir %s: %w", path, err)
	}
	return &doc, nil
}

func loadRevisions(lib *library.Library) (RevisionsState, error) {
	state := RevisionsState{Version: 2, Books: map[string]BookStateRecord{}}
	data, err := os.ReadFile(revisionsPath(lib))
	if os.IsNotExist(err) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	var v1 map[string]string
	if json.Unmarshal(data, &v1) == nil && v1 != nil {
		for id, rev := range v1 {
			rec := BookStateRecord{Generation: 1, ActiveRev: rev}
			if !safeName(id) || !safeName(rev) {
				return state, fmt.Errorf("invalid revisions.json entry %q", id)
			}
			doc, e := readDocument(lib.DocIRPath(id, rev))
			if e == nil {
				rec.SHA256 = doc.Book.SHA256
			} else if !os.IsNotExist(e) {
				return state, e
			}
			state.Books[id] = rec
		}
		return state, nil
	}
	state = RevisionsState{}
	if err = json.Unmarshal(data, &state); err != nil {
		return state, fmt.Errorf("decode revisions.json: %w", err)
	}
	if state.Version > 2 {
		return state, fmt.Errorf("revisions.json version %d is newer than this Ardea build (supports up to 2): please upgrade Ardea", state.Version)
	}
	if state.Version != 2 || state.Books == nil {
		return state, fmt.Errorf("invalid revisions.json structure")
	}
	for id, r := range state.Books {
		if !safeName(id) || r.Generation == 0 || r.Deleted != (r.ActiveRev == "") || (!r.Deleted && !safeName(r.ActiveRev)) {
			return state, fmt.Errorf("invalid revisions.json entry %q", id)
		}
	}
	return state, nil
}

// Only a legacy library without a manifest may select revisions by timestamp.
// Persist even an empty selection before any staged IR can appear.
func ensureRevisions(lib *library.Library) error {
	if _, err := os.Stat(revisionsPath(lib)); !os.IsNotExist(err) {
		return err
	}
	state := RevisionsState{Version: 2, Books: map[string]BookStateRecord{}}
	files, err := jsonFiles(filepath.Join(lib.Root, "build", "doc-ir"))
	if err != nil {
		return err
	}
	latest := map[string]time.Time{}
	for _, file := range files {
		doc, err := readDocument(file)
		if err != nil {
			return err
		}
		id, rev := doc.Book.BookID, doc.Revision.RevisionID
		if !safeName(id) || !safeName(rev) || lib.DocIRPath(id, rev) != file {
			return fmt.Errorf("invalid legacy doc-ir %s", file)
		}
		if prev, ok := latest[id]; !ok || doc.Revision.CreatedAt.After(prev) {
			latest[id] = doc.Revision.CreatedAt
			state.Books[id] = BookStateRecord{SHA256: doc.Book.SHA256, Generation: 1, ActiveRev: rev}
		}
	}
	return writeJSONAtomic(revisionsPath(lib), state)
}

// Glob suppresses directory read errors, which could hide an unfinished commit.
func jsonFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) == ".json" {
			paths = append(paths, filepath.Join(dir, entry.Name()))
		}
	}
	return paths, nil
}
