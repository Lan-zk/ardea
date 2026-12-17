package pipeline

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
)

func TestDisambiguateHomonymAndCardConcepts(t *testing.T) {
	rules := []model.ConceptDisambiguateRule{
		{
			Term: "Grace",
			Senses: []model.ConceptSenseRule{
				{Slug: "Grace_theology", Context: []string{"salvation", "Augustine"}},
				{Slug: "Grace_style", Context: []string{"aesthetic", "dance"}},
			},
		},
	}
	c1 := model.SectionCard{
		CardID:   "c1",
		Summary:  "Augustine discusses salvation and grace.",
		Mentions: []model.Mention{{Surface: "Grace", Kind: "concept"}},
	}
	c2 := model.SectionCard{
		CardID:   "c2",
		Summary:  "Aesthetic grace in dance movement.",
		Mentions: []model.Mention{{Surface: "Grace", Kind: "concept"}},
	}
	lookup := map[string]string{
		"Grace_theology": "c_theology",
		"Grace_style":    "c_style",
	}
	if got := cardConceptsWithRules(c1, lookup, rules); len(got) != 1 || got[0] != "c_theology" {
		t.Fatalf("expected c_theology, got %v", got)
	}
	if got := cardConceptsWithRules(c2, lookup, rules); len(got) != 1 || got[0] != "c_style" {
		t.Fatalf("expected c_style, got %v", got)
	}
}

func TestQuarantineInvalidAnchors(t *testing.T) {
	allowed := map[string]bool{"a_good": true}
	// Line with both a valid anchor and an invalid anchor strips the invalid one cleanly.
	mixed := "Valid claim {{quote:a_good}} [^a_good] and bad [^a_fake-id].\nUnsupported claim [^a_fake-id].\n"
	got := quarantineInvalidAnchors(mixed, allowed)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 2 {
		t.Fatalf("unexpected lines: %q", got)
	}
	if strings.Contains(lines[0], "a_fake-id") || strings.Contains(lines[0], quarantineMarker) {
		t.Fatalf("mixed line should strip bad tag without quarantine marker: %q", lines[0])
	}
	if !strings.Contains(lines[1], quarantineMarker) {
		t.Fatalf("unsupported line should be quarantined: %q", lines[1])
	}
}

func TestMaxAutoConceptPagesPinnedAndRebuildBypass(t *testing.T) {
	e, _, _ := m5Setup(t)
	ctx := t.Context()
	e.Lib.Config.Build.MaxAutoConceptPages = 2
	e.Lib.WikiRules.PinnedPages = []string{"c_pinned"}

	var concepts []model.Concept
	var cards []model.SectionCard
	baseCards, err := e.readCards(ctx)
	check(t, err)
	for i := 0; i < 20; i++ {
		id := shortID("c", string(rune('a'+i)))
		name := "Concept_" + string(rune('A'+i))
		if i == 19 {
			id = "c_pinned"
			name = "PinnedConcept"
		}
		concepts = append(concepts, model.Concept{ConceptID: id, Canonical: name, Kind: "concept"})
		for j := 0; j < 2; j++ {
			card := baseCards[0]
			card.CardID = shortID("card", name+string(rune('0'+j)))
			card.Mentions = []model.Mention{{Surface: name}}
			cards = append(cards, card)
		}
	}
	tree := &MapTree{Concepts: concepts}
	b := e.newBuild(BuildOptions{Mode: "full"})
	specs, err := b.pages(ctx, cards, tree, "")
	check(t, err)

	slugs := map[string]bool{}
	conceptPages := 0
	for _, s := range specs {
		slugs[s.fm.Slug] = true
		if s.fm.PageType == "concept" {
			conceptPages++
		}
	}
	if !slugs["c_pinned"] {
		t.Fatal("expected pinned page c_pinned to bypass MaxAutoConceptPages")
	}
	if conceptPages != 3 { // 2 auto + 1 pinned
		t.Fatalf("expected 3 concept pages (2 auto + 1 pinned), got %d", conceptPages)
	}

	// Explicit targetSlug bypasses MaxAutoConceptPages cap.
	target := concepts[10].ConceptID
	onDemand, err := b.pages(ctx, cards, tree, target)
	check(t, err)
	found := false
	for _, s := range onDemand {
		if s.fm.Slug == target {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected on-demand targetSlug %q to bypass cap", target)
	}
}

func TestLintNeedsReviewAndQuarantinedClaim(t *testing.T) {
	e, _, _ := m5Setup(t)
	ctx := t.Context()
	books, err := e.Meta.ListBooks(ctx)
	if err != nil || len(books) == 0 {
		t.Fatalf("ListBooks: %v (%d)", err, len(books))
	}
	anchors, err := e.Meta.ListAnchorsByBook(ctx, books[0].BookID)
	if err != nil || len(anchors) == 0 {
		t.Fatalf("ListAnchorsByBook: %v (%d)", err, len(anchors))
	}
	nr := anchors[0]
	nr.Status = model.AnchorNeedsReview
	nr.MigrationNote = "tier2 candidate"
	check(t, e.Meta.SaveAnchors(ctx, []model.Anchor{nr}))

	// Write a wiki page with a quarantined claim and a needs_review citation.
	p := filepath.Join(e.Lib.WikiDir(), "concepts", "nr_test.md")
	check(t, os.MkdirAll(filepath.Dir(p), 0o755))
	content := "---\ntitle: NR\nslug: nr_test\npage_type: concept\n---\n\nClaim [^" + nr.AnchorID + "] and " + quarantineMarker + "\n"
	check(t, os.WriteFile(p, []byte(content), 0o644))

	report, err := e.Lint(ctx, LintOptions{})
	check(t, err)
	var sawNR, sawQuarantine bool
	for _, iss := range report.Issues {
		if iss.Kind == "anchor_needs_review" {
			sawNR = true
		}
		if iss.Kind == "quarantined_claim" {
			sawQuarantine = true
		}
	}
	if !sawNR || !sawQuarantine {
		t.Fatalf("expected anchor_needs_review=%v and quarantined_claim=%v, issues=%+v", sawNR, sawQuarantine, report.Issues)
	}
	_ = anchor.Normalize
}
