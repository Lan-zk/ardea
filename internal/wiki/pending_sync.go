package wiki

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/storage"
)

const pendingSyncRel = ".pending-sync.json"

func pendingSyncPath(lib *library.Library) string {
	return filepath.Join(lib.WikiDir(), pendingSyncRel)
}

func readPendingSync(lib *library.Library) ([]string, error) {
	data, err := os.ReadFile(pendingSyncPath(lib))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rels []string
	if err := json.Unmarshal(data, &rels); err != nil {
		return nil, err
	}
	return rels, nil
}

func writePendingSync(lib *library.Library, rels []string) error {
	path := pendingSyncPath(lib)
	if len(rels) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(rels, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// MarkPendingWikiSync records a Wiki page whose markdown was written to disk
// but whose SQLite sync failed, so a later Open can replay the sync.
func MarkPendingWikiSync(lib *library.Library, rel string) error {
	if lib == nil {
		return errors.New("mark pending wiki sync: nil library")
	}
	rel = filepath.ToSlash(strings.TrimSpace(rel))
	if rel == "" {
		return errors.New("mark pending wiki sync: empty rel path")
	}
	rels, err := readPendingSync(lib)
	if err != nil {
		return err
	}
	for _, existing := range rels {
		if existing == rel {
			return nil
		}
	}
	rels = append(rels, rel)
	return writePendingSync(lib, rels)
}

// ReplayPendingWikiSync retries SQLite sync for pages left pending by a failed
// write. Successfully synced pages are removed from the pending list.
func ReplayPendingWikiSync(ctx context.Context, lib *library.Library, meta storage.MetaStore) error {
	if lib == nil || meta == nil {
		return nil
	}
	rels, err := readPendingSync(lib)
	if err != nil {
		return err
	}
	if len(rels) == 0 {
		return nil
	}
	var remaining []string
	var firstErr error
	for _, rel := range rels {
		path := filepath.Join(lib.WikiDir(), filepath.FromSlash(rel))
		data, readErr := os.ReadFile(path)
		if errors.Is(readErr, os.ErrNotExist) {
			continue
		}
		if readErr != nil {
			remaining = append(remaining, rel)
			if firstErr == nil {
				firstErr = readErr
			}
			continue
		}
		page, parseErr := ParsePage(rel, string(data))
		if parseErr != nil {
			remaining = append(remaining, rel)
			if firstErr == nil {
				firstErr = parseErr
			}
			continue
		}
		if syncErr := SyncWikiPage(ctx, meta, page); syncErr != nil {
			remaining = append(remaining, rel)
			if firstErr == nil {
				firstErr = syncErr
			}
		}
	}
	if err := writePendingSync(lib, remaining); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}
