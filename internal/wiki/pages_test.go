package wiki_test

import (
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage/sqlite"
	"github.com/Lan-zk/ardea/internal/wiki"
)

func TestFormalBacklinksByRole(t *testing.T) {
	ctx := t.Context()
	store, err := sqlite.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	good := model.Anchor{AnchorID: "a_12345678", BookID: "book", BlockID: "block", Status: model.AnchorActive, Exact: "原文“术语”"}
	drift := good
	drift.AnchorID, drift.AttributionDrift = "a_23456789", true
	review := good
	review.AnchorID, review.Status = "a_34567890", model.AnchorNeedsReview
	orphan := good
	orphan.AnchorID, orphan.Status = "a_45678901", model.AnchorOrphaned
	if err := store.SaveAnchors(ctx, []model.Anchor{good, drift, review, orphan}); err != nil {
		t.Fatal(err)
	}
	raw := "{{quote:a_12345678}}。旁注[^a_12345678] 再引[^a_12345678]"
	numbered, refs, _, err := anchor.BackfillNumberedMarkdown(raw, func(id string) (*model.Anchor, *model.Book, error) { return &good, &model.Book{Title: "书"}, nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{raw, numbered} {
		p := &model.WikiPage{Slug: "test", Frontmatter: model.WikiFrontmatter{Anchors: refs}, Body: body + "\n[^a_23456789] {{quote:a_34567890}} [^a_45678901] [^a_deadbeef]"}
		links, err := wiki.EvaluateFormalBacklinks(ctx, store, p)
		if err != nil || len(links) != 2 {
			t.Fatalf("formal links: %+v %v", links, err)
		}
		if err := wiki.SyncWikiPage(ctx, store, p); err != nil {
			t.Fatal(err)
		}
		got, err := store.ListBacklinksForBlock(ctx, "block")
		if err != nil || len(got) != 2 || got[0].Role != "citation" || got[1].Role != "quote" || got[0].AnchorID != good.AnchorID || got[1].AnchorID != good.AnchorID {
			t.Fatalf("stored links: %+v %v", got, err)
		}
	}
	good.AttributionDrift = true
	if err := store.SaveAnchor(ctx, &good); err != nil {
		t.Fatal(err)
	}
	if err := wiki.SyncWikiPage(ctx, store, &model.WikiPage{Slug: "test", Body: raw}); err != nil {
		t.Fatal(err)
	}
	if got, err := store.ListBacklinksForBlock(ctx, "block"); err != nil || len(got) != 0 {
		t.Fatalf("stale: %+v %v", got, err)
	}
}
