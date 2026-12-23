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

func TestOpenLegacyLibraryFallsBackToEmbeddedPrompts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "legacy-lib")
	if _, err := library.Init(dir); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	// Simulate a legacy library missing newly shipped reading_*.md templates,
	// while carrying a user-customized s1_card.md.
	promptsDir := filepath.Join(dir, "schema", "prompts")
	entries, err := os.ReadDir(promptsDir)
	if err != nil {
		t.Fatalf("ReadDir prompts: %v", err)
	}
	removed := 0
	for _, e := range entries {
		if len(e.Name()) > 8 && e.Name()[:8] == "reading_" {
			if err := os.Remove(filepath.Join(promptsDir, e.Name())); err != nil {
				t.Fatalf("remove %s: %v", e.Name(), err)
			}
			removed++
		}
	}
	if removed == 0 {
		t.Fatal("expected reading_*.md templates in freshly initialized library")
	}
	const customPrompt = "# Custom S1 Prompt\nKeep this override.\n"
	if err := os.WriteFile(filepath.Join(promptsDir, "s1_card.md"), []byte(customPrompt), 0o600); err != nil {
		t.Fatalf("write custom s1_card.md: %v", err)
	}
	lib, err := library.Open(dir)
	if err != nil {
		t.Fatalf("Open legacy lib failed: %v", err)
	}
	if got := lib.Prompts["s1_card.md"]; got != customPrompt {
		t.Fatalf("custom prompt was overwritten: got %q", got)
	}
	for _, name := range []string{"reading_xray.md", "reading_pass2a.md", "reading_pass2b.md", "reading_reconcile.md", "reading_audit.md"} {
		if lib.Prompts[name] == "" {
			t.Errorf("expected embedded fallback for %s", name)
		}
	}
}
