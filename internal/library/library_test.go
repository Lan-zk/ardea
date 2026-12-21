package library_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
)

func TestInitAndOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "test-lib")
	res, err := library.Init(dir)
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if len(res.CreatedFiles) == 0 {
		t.Fatalf("expected created files, got 0")
	}

	// Idempotent second Init creates 0 new files.
	res2, err := library.Init(dir)
	if err != nil {
		t.Fatalf("second Init failed: %v", err)
	}
	if len(res2.CreatedFiles) != 0 {
		t.Fatalf("expected 0 created files on second Init, got %v", res2.CreatedFiles)
	}

	lib, err := library.Open(dir)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	if lib.Config.Version != 1 {
		t.Fatalf("unexpected config version: %d", lib.Config.Version)
	}
	if len(lib.PageTypes) != 7 {
		t.Fatalf("expected 7 page types, got %d", len(lib.PageTypes))
	}
	for _, pt := range []string{"source", "concept", "entity", "work", "topic", "synthesis", "question"} {
		if _, ok := lib.PageTypes[pt]; !ok {
			t.Errorf("missing page type %q", pt)
		}
	}
	if len(lib.Prompts) < 7 {
		t.Fatalf("expected >= 7 prompts, got %d", len(lib.Prompts))
	}
	if _, err := os.Stat(filepath.Join(dir, ".gitignore")); err != nil {
		t.Errorf("missing library .gitignore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "wiki", "index.md")); err != nil {
		t.Errorf("missing wiki/index.md: %v", err)
	}
}
