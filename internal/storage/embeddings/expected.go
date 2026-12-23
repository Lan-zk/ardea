package embeddings

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Expected struct {
	Generation string                        `json:"generation"`
	Entries    map[string]ExpectedShardEntry `json:"entries"`
}

type ExpectedShardEntry struct {
	ConfigHash    string `json:"config_hash"`
	BookID        string `json:"book_id"`
	RevisionID    string `json:"revision_id"`
	Kind          string `json:"kind"`
	SpaceID       string `json:"space_id"`
	ExpectedCount int    `json:"expected_count"`
	Generation    string `json:"generation"`
	InputHash     string `json:"input_hash"`
}

func (e ExpectedShardEntry) Key() string {
	return strings.Join([]string{e.BookID, e.RevisionID, e.Kind, e.SpaceID}, "/")
}

func ReadExpected(root string) (Expected, error) {
	var exp Expected
	b, err := os.ReadFile(filepath.Join(root, "expected.json"))
	if err != nil {
		return exp, err
	}
	if err = json.Unmarshal(b, &exp); err != nil {
		return exp, err
	}
	if exp.Entries == nil || exp.Generation == "" {
		return exp, errors.New("invalid expected manifest")
	}
	for k, e := range exp.Entries {
		if k != e.Key() || e.ExpectedCount < 0 || e.Generation == "" || e.InputHash == "" {
			return exp, fmt.Errorf("invalid expected shard %q", k)
		}
		for _, part := range []string{e.BookID, e.RevisionID, e.Kind, e.SpaceID} {
			if !filepath.IsLocal(part) || part == "." || strings.ContainsAny(part, `/\:`) {
				return exp, errors.New("invalid shard path")
			}
		}
	}
	return exp, nil
}

func (e ExpectedShardEntry) Open(root string) (string, Manifest, error) {
	dir := filepath.Join(root, filepath.FromSlash(e.Key()))
	m, err := ReadManifest(dir)
	if err != nil {
		return dir, m, err
	}
	if e.BookID != m.BookID || e.RevisionID != m.RevisionID || e.Kind != m.Kind || e.SpaceID != m.SpaceID || e.ExpectedCount != m.Count || e.Generation != m.Generation {
		return dir, m, fmt.Errorf("unexpected shard identity or count: %s", e.Key())
	}
	return dir, m, nil
}
