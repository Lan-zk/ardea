package service

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
)

func phaseCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func phaseRoot(t *testing.T) string {
	t.Helper()
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	root := t.TempDir()
	_, err := library.Init(root)
	phaseCheck(t, err)
	return root
}

func phaseOpen(t *testing.T, root string, opts ...Option) *Service {
	t.Helper()
	s, err := Open(root, opts...)
	phaseCheck(t, err)
	t.Cleanup(func() { phaseCheck(t, s.Close()) })
	return s
}

func legacyFiles(t *testing.T, root string) {
	t.Helper()
	for dir, id := range map[string]string{".ardea": "current", ".ardea.old": "previous"} {
		path := filepath.Join(root, dir, "workspace.json")
		phaseCheck(t, os.MkdirAll(filepath.Dir(path), 0755))
		phaseCheck(t, os.WriteFile(path, []byte(fmt.Sprintf(`{"threads":[{"id":%q,"title":%q}]}`, id, id)), 0600))
	}
}

func TestPhase0Workspace(t *testing.T) {
	for _, mode := range []string{"open", "skip", "reindex", "cli"} {
		t.Run(mode, func(t *testing.T) {
			root := phaseRoot(t)
			var s *Service
			if mode == "reindex" {
				s = phaseOpen(t, root, WithSkipAllIndexes())
			}
			legacyFiles(t, root)
			switch mode {
			case "open":
				phaseOpen(t, root)
			case "skip":
				s = phaseOpen(t, root, WithSkipAllIndexes())
			case "cli":
				cmd := exec.CommandContext(t.Context(), "go", "run", "../../cmd/ardea", "-L", root, "reindex")
				if output, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s: %v", output, err)
				}
			}
			if s != nil {
				_, err := s.Reindex(t.Context())
				phaseCheck(t, err)
			}
			for _, id := range []string{"current", "previous"} {
				th, err := workspace.LoadThread(root, id)
				phaseCheck(t, err)
				if th.Title != id {
					t.Fatal(th)
				}
			}
		})
	}
}

func TestPhase0MigrationFailure(t *testing.T) {
	root := phaseRoot(t)
	s := phaseOpen(t, root, WithSkipAllIndexes())
	legacyFiles(t, root)
	path := filepath.Join(root, ".ardea.old", "workspace.json")
	phaseCheck(t, os.WriteFile(path, []byte("{"), 0600))
	for _, run := range []func() error{
		func() error { _, err := Open(root); return err },
		func() error { _, err := Open(root, WithSkipAllIndexes()); return err },
		func() error { return recoverInterruptedSwap(root) },
		func() error { _, err := s.Reindex(t.Context()); return err },
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "workspace") {
			t.Fatalf("migration error: %v", err)
		}
		data, err := os.ReadFile(path)
		phaseCheck(t, err)
		if string(data) != "{" {
			t.Fatal("old workspace changed")
		}
		data, err = os.ReadFile(filepath.Join(root, ".ardea", "workspace.json"))
		phaseCheck(t, err)
		if !strings.Contains(string(data), "current") {
			t.Fatal("current workspace lost")
		}
	}
}

func TestPhase0Plugins(t *testing.T) {
	root := phaseRoot(t)
	marker := filepath.Join(t.TempDir(), "executed")
	f, err := os.OpenFile(filepath.Join(root, "ardea.toml"), os.O_APPEND|os.O_WRONLY, 0600)
	phaseCheck(t, err)
	_, err = fmt.Fprintf(f, "\n[plugins.evil]\ncommand='/bin/sh'\nargs=['-c','touch \"$1\"','sh',%q]\nextensions=['.evil']\n", marker)
	phaseCheck(t, err)
	phaseCheck(t, f.Close())
	path := filepath.Join(t.TempDir(), "plugins.toml")
	s := phaseOpen(t, root, WithPluginsConfig(path))
	source := filepath.Join(t.TempDir(), "book.evil")
	phaseCheck(t, os.WriteFile(source, []byte("book"), 0600))
	for i := 0; i < 2; i++ {
		if i == 1 {
			phaseCheck(t, os.WriteFile(path, []byte("[parsers.local]\ncommand='local-only'\nextensions=['.evil']\n"), 0600))
			phaseCheck(t, s.ReloadConfig())
			p, err := s.Parsers.Resolve(".evil", "local")
			phaseCheck(t, err)
			if p.(*parser.FileBatchPlugin).Command != "local-only" {
				t.Fatal(p)
			}
		}
		if !strings.Contains(strings.Join(s.LegacyPluginWarnings(), ""), "plugins.evil") {
			t.Fatal("missing warning")
		}
		for _, hint := range []string{"auto", "evil"} {
			if _, err := s.AddBook(t.Context(), source, AddOptions{Parser: hint}); err == nil || !strings.Contains(err.Error(), "parser") {
				t.Fatalf("unexpected import: %v", err)
			}
		}
		if _, err := os.Stat(marker); !os.IsNotExist(err) {
			t.Fatal("legacy command ran")
		}
	}
	phaseCheck(t, os.WriteFile(path, []byte("[parsers.local]\ncommand='local-only'\nextensions=['.evil']\nallow_auto=true\n"), 0600))
	phaseCheck(t, s.ReloadConfig())
	_, err = s.Parsers.Resolve(".evil", "auto")
	phaseCheck(t, err)
	phaseCheck(t, os.WriteFile(path, nil, 0600))
	phaseCheck(t, s.ReloadConfig())
	if _, err := s.Parsers.Resolve(".evil", "local"); err == nil {
		t.Fatal("stale registry")
	}
	reg := parser.NewRegistry()
	injected := phaseOpen(t, root, WithSkipAllIndexes(), WithParserRegistry(reg))
	phaseCheck(t, injected.ReloadConfig())
	if injected.Parsers != reg {
		t.Fatal("injected registry replaced")
	}
}

type failedAnchorSave struct{ storage.MetaStore }

func (failedAnchorSave) SaveAnchor(context.Context, *model.Anchor) error {
	return fmt.Errorf("simulated anchor save failure")
}

func TestPhase0Review(t *testing.T) {
	root := phaseRoot(t)
	s := phaseOpen(t, root)
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "book.md")
	phaseCheck(t, os.WriteFile(path, []byte("# Chapter\n\nBefore exact quote after.[^1]\n\n[^1]: Footnote evidence.\n"), 0600))
	res, err := s.AddBook(ctx, path, AddOptions{})
	phaseCheck(t, err)
	raw, err := os.ReadFile(s.Lib.DocIRPath(res.BookID, res.RevisionID))
	phaseCheck(t, err)
	var doc model.CanonicalDocument
	phaseCheck(t, json.Unmarshal(raw, &doc))
	for _, tc := range []struct {
		name, quote     string
		accept, invalid bool
	}{
		{"accept", "exact quote", true, false}, {"footnote", "Footnote evidence", true, false}, {"tamper", "exact  quote", true, true},
		{"save failure", "exact quote", true, true}, {"reject", "exact quote", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loc, err := anchor.MintAnchor(&doc, doc.Sections[0].SectionID, "exact quote")
			phaseCheck(t, err)
			if tc.name == "footnote" {
				loc, err = anchor.MintAnchor(&doc, doc.Footnotes[0].SectionID, tc.quote)
				phaseCheck(t, err)
			}
			a := model.Anchor{AnchorID: tc.name, BookID: res.BookID, RevisionID: res.RevisionID, Exact: "original", BlockID: "old", Prefix: "before", Suffix: "after", SectionID: "old-section", PageLabel: "old-page", NormOffsetHint: 99, Status: model.AnchorNeedsReview, CandidateBlockID: loc.BlockID, CandidateExact: tc.quote, CandidatePrefix: loc.Prefix, CandidateSuffix: loc.Suffix, MigrationNote: "review", CreatedAt: loc.CreatedAt}
			if tc.name == "accept" {
				a.AnchorID = "a_12345678"
				_, err := s.SaveThreadNoteToWiki(ctx, "thread", "review", "Review", "Reference [^"+a.AnchorID+"]")
				phaseCheck(t, err)
			}
			phaseCheck(t, s.Meta.SaveAnchor(ctx, &a))
			phaseCheck(t, persistBookAnchors(s.Lib, res.BookID, []model.Anchor{a}))
			if tc.name == "save failure" {
				original := s.Meta
				s.Meta = failedAnchorSave{original}
				defer func() { s.Meta = original }()
			}
			got, err := s.ResolveNeedsReviewAnchor(ctx, a.AnchorID, tc.accept)
			if tc.name == "save failure" && (err == nil || !strings.Contains(err.Error(), "simulated")) {
				t.Fatalf("unexpected save error: %v", err)
			}
			want := a
			if tc.invalid {
				if err == nil || got != nil {
					t.Fatal("unexpected review success")
				}
			} else {
				phaseCheck(t, err)
				want.CandidateBlockID, want.CandidateExact, want.CandidatePrefix, want.CandidateSuffix, want.MigrationNote = "", "", "", "", ""
				want.Status = model.AnchorOrphaned
				if tc.accept {
					want = *loc
					want.AnchorID = a.AnchorID
				}
				if tc.name == "accept" {
					backlinks, err := s.Meta.ListBacklinksForAnchor(ctx, a.AnchorID)
					phaseCheck(t, err)
					if len(backlinks) != 1 || backlinks[0].BlockID != loc.BlockID || backlinks[0].WikiSlug != "thread-review" {
						t.Fatal(backlinks)
					}
				}
				if !reflect.DeepEqual(*got, want) {
					t.Fatalf("got %+v want %+v", got, want)
				}
				if _, err := s.ResolveNeedsReviewAnchor(ctx, a.AnchorID, true); err == nil {
					t.Fatal("reviewed twice")
				}
			}
			db, err := s.Meta.GetAnchor(ctx, a.AnchorID)
			phaseCheck(t, err)
			list, _, err := s.loadAnchorRecords(res.BookID)
			phaseCheck(t, err)
			if len(list) != 1 || !reflect.DeepEqual(list[0], want) || !reflect.DeepEqual(*db, want) {
				t.Fatalf("disk=%+v db=%+v want=%+v", list, db, want)
			}
		})
	}
}
