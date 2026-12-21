package service

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
)

type extractionCounter struct {
	buildMock
	calls int
}

func (m *extractionCounter) ChatJSON(ctx context.Context, r llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	if strings.Contains(r.Messages[0].Content, "S1") {
		m.calls++
	}
	return m.buildMock.ChatJSON(ctx, r, target)
}

func TestHumanWikiAndCardReuseAfterReindex(t *testing.T) {
	ctx := t.Context()
	provider := &extractionCounter{}
	s := phaseOpen(t, phaseRoot(t), WithProvider(provider))
	path := filepath.Join(t.TempDir(), "book.md")
	phaseCheck(t, os.WriteFile(path, []byte("# Grace\n\nGrace is a gift.\n"), 0600))
	book, err := s.AddBook(ctx, path, AddOptions{})
	phaseCheck(t, err)
	if c := s.Lib.Books.Books[book.BookID]; c.TagSource != model.TagSourceAISuggested || c.SuggestedProfile == "" {
		t.Fatal(c)
	}
	build := func(force bool) *pipeline.BuildResult {
		e := pipeline.NewEngine(s.Lib, s.Meta, s.Lexical, s.Vector, s.Provider, s.Budget)
		r, err := e.RunBuild(ctx, pipeline.BuildOptions{Mode: "full", ForceRebuild: force, Concurrency: 1})
		phaseCheck(t, err)
		return r
	}
	build(false)
	if provider.calls != 1 || len(s.Lib.Books.Books[book.BookID].SuggestedTags) == 0 {
		t.Fatalf("S1 calls=%d classification=%+v", provider.calls, s.Lib.Books)
	}
	page, err := s.SaveWikiPage(ctx, book.BookID, "Introduction\n\n## Grace\n\nHuman judgment.")
	phaseCheck(t, err)
	if page.Frontmatter.SectionHashes["Grace"] != "human" {
		t.Fatal(page)
	}
	for _, locked := range []bool{true, false} {
		got, err := s.ToggleWikiLock(ctx, book.BookID, locked)
		phaseCheck(t, err)
		if got.Frontmatter.Locked != locked || !maps.Equal(got.Frontmatter.SectionHashes, page.Frontmatter.SectionHashes) {
			t.Fatal(got)
		}
	}
	note, err := s.SaveThreadNoteToWiki(ctx, "thread", "m1", "Note", "Summary\n\n## Notes\n\nUser note.")
	phaseCheck(t, err)
	if note.RelPath != "notes/thread-m1.md" || !note.Frontmatter.Locked || note.Frontmatter.SectionHashes["Notes"] != "human" {
		t.Fatal(note)
	}
	_, err = s.Reindex(ctx)
	phaseCheck(t, err)
	if result := build(true); result.CardsCreated != 0 || provider.calls != 1 || result.HumanPreserved == 0 {
		t.Fatalf("build=%+v extractions=%d", result, provider.calls)
	}
	for _, want := range []*model.WikiPage{page, note} {
		got, err := pipeline.ReadWikiPage(s.Lib, want.Slug)
		phaseCheck(t, err)
		if !strings.Contains(got.Body, strings.TrimSpace(want.Body)) || !maps.Equal(got.Frontmatter.SectionHashes, want.Frontmatter.SectionHashes) {
			t.Fatalf("lost human edits: %+v", got)
		}
	}
}

func TestAddCurationMerge(t *testing.T) {
	s := phaseOpen(t, phaseRoot(t))
	for range 2 {
		phaseCheck(t, s.AddCurationMerge(t.Context(), " Grace ", " Gift "))
	}
	if pairs := s.Lib.Merges.ForceMerge; len(pairs) != 1 || pairs[0][0] != "Grace" || pairs[0][1] != "Gift" {
		t.Fatal(pairs)
	}
	if err := s.AddCurationMerge(t.Context(), "Grace", " Grace "); err == nil {
		t.Fatal("accepted self merge")
	}
}
