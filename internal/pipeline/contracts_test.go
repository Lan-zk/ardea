package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/wiki"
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

func TestThreeSenseDisambiguatePairwiseBans(t *testing.T) {
	e, _, _ := m5Setup(t)
	ctx := t.Context()
	e.Lib.Merges.Disambiguate = []model.ConceptDisambiguateRule{
		{
			Term: "Order",
			Senses: []model.ConceptSenseRule{
				{Slug: "Order_law", Context: []string{"statute", "court"}},
				{Slug: "Order_monastic", Context: []string{"abbey", "monk"}},
				{Slug: "Order_taxonomy", Context: []string{"species", "genus"}},
			},
		},
	}
	cards := []model.SectionCard{
		{CardID: "c1", BookID: "b1", Summary: "Court statute defines legal order.", Mentions: []model.Mention{{Surface: "Order", Kind: "concept"}}},
		{CardID: "c2", BookID: "b1", Summary: "Monk in the abbey follows monastic order.", Mentions: []model.Mention{{Surface: "Order", Kind: "concept"}}},
		{CardID: "c3", BookID: "b1", Summary: "Species and genus taxonomic order.", Mentions: []model.Mention{{Surface: "Order", Kind: "concept"}}},
	}
	b := e.newBuild(BuildOptions{Mode: "full"})
	concepts, _, err := b.mergeConcepts(ctx, cards)
	check(t, err)
	lookup := conceptLookup(concepts)
	idLaw, idMonastic, idTax := lookup["Order_law"], lookup["Order_monastic"], lookup["Order_taxonomy"]
	if idLaw == "" || idMonastic == "" || idTax == "" {
		t.Fatalf("expected all 3 senses in concepts, got %+v", lookup)
	}
	if idLaw == idMonastic || idLaw == idTax || idMonastic == idTax {
		t.Fatalf("3-sense Disambiguate failed to keep senses separate through mergeConcepts: %+v", lookup)
	}
}

func TestTableDataRowQuarantineAndRebuildRealModelGate(t *testing.T) {
	allowed := map[string]bool{"a_ok": true}
	md := "| Claim | Source |\n| --- | --- |\n| Bad row [^a_fake] | none |\n"
	got := quarantineInvalidAnchors(md, allowed)
	lines := strings.Split(strings.TrimSpace(got), "\n")
	if len(lines) != 3 {
		t.Fatalf("unexpected lines: %q", got)
	}
	if strings.Contains(lines[1], quarantineMarker) {
		t.Fatalf("table separator row must not be quarantined: %q", lines[1])
	}
	if !strings.Contains(lines[2], quarantineMarker) {
		t.Fatalf("table data row with invalid anchor must be quarantined: %q", lines[2])
	}

	e, _, _ := m5Setup(t)
	e.Provider = &llm.CompositeProvider{UseLocal: true}
	if err := e.RebuildPage(t.Context(), "anything"); err == nil || !strings.Contains(err.Error(), "real embedding model") {
		t.Fatalf("expected RebuildPage to enforce real embedding gate, got %v", err)
	}
}

func TestIndexTemplateHumanPreservation(t *testing.T) {
	e, _, _ := m5Setup(t)
	ctx := t.Context()
	cards, err := e.readCards(ctx)
	check(t, err)
	b := e.newBuild(BuildOptions{Mode: "full"})
	tree := &MapTree{
		Concepts: []model.Concept{{ConceptID: "c_grace", Canonical: "Grace", Kind: "concept"}},
		Topics:   []TopicCluster{{TopicID: "t_1", Title: "Theology", Intro: "Intro", ConceptIDs: []string{"c_grace"}}},
	}
	// 1. Untouched template is replaced cleanly.
	idxPath := filepath.Join(e.Lib.WikiDir(), "index.md")
	check(t, os.WriteFile(idxPath, []byte(library.DefaultIndexTemplate()), 0o644))
	_, err = b.createMap(ctx, cards, tree.Concepts, map[string][]float32{"c_grace": {1, 0}})
	check(t, err)
	p, err := ReadWikiPage(e.Lib, "index")
	check(t, err)
	if !strings.Contains(p.Body, "知识地图") {
		t.Fatalf("expected untouched default index to be replaced, got %q", p.Body)
	}

	// 2. Default template with appended human note must be preserved!
	check(t, os.WriteFile(idxPath, []byte(library.DefaultIndexTemplate()+"\n\n## 人工阅读计划\n\n必读清单。\n"), 0o644))
	_, err = b.createMap(ctx, cards, tree.Concepts, map[string][]float32{"c_grace": {1, 0}})
	check(t, err)
	p, err = ReadWikiPage(e.Lib, "index")
	check(t, err)
	if !strings.Contains(p.Body, "人工阅读计划") || !strings.Contains(p.Body, "必读清单。") {
		t.Fatalf("human section appended to default index was overwritten: %q", p.Body)
	}

	// 3. Locked default index must not be modified.
	lockedRaw := "---\nslug: index\ntitle: 知识地图\npage_type: index\nlocked: true\n---\n\n" + library.DefaultIndexTemplate()
	check(t, os.WriteFile(idxPath, []byte(lockedRaw), 0o644))
	_, err = b.createMap(ctx, cards, tree.Concepts, map[string][]float32{"c_grace": {1, 0}})
	check(t, err)
	gotRaw, err := os.ReadFile(idxPath)
	check(t, err)
	if string(gotRaw) != lockedRaw {
		t.Fatalf("locked index.md was modified: %q", string(gotRaw))
	}
}

type capturePromptProvider struct {
	llm.ModelProvider
	lastUserPrompt string
	reply          string
}

func (p *capturePromptProvider) ChatText(_ context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	if len(req.Messages) > 1 {
		p.lastUserPrompt = req.Messages[len(req.Messages)-1].Content
	}
	return &llm.ChatResponse{Content: p.reply, CostUSD: 0.001}, nil
}

func (p *capturePromptProvider) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0}
	}
	return out, nil
}

func TestS4FiltersInactiveClaimsBeforeLLMAndRejectsEmptyAllowed(t *testing.T) {
	e, _, anchorID := m5Setup(t)
	ctx := t.Context()
	// Create a second anchor and mark it orphaned.
	orph := model.Anchor{AnchorID: "a_deadbeef00001111", BookID: "b_other", Exact: "Stale quote", Status: model.AnchorOrphaned}
	check(t, e.Meta.SaveAnchors(ctx, []model.Anchor{orph}))

	capProv := &capturePromptProvider{reply: "## 概述\n\nValid claim [^" + anchorID + "].\n"}
	e.Provider = capProv
	b := e.newBuild(BuildOptions{Mode: "full"})
	cards := []model.SectionCard{{
		CardID: "card_1",
		BookID: "b_1",
		Claims: []model.Claim{
			{Proposition: "GOOD_CLAIM", AnchorID: anchorID, AuthorStance: model.StanceEndorse},
			{Proposition: "ORPHAN_CLAIM_SECRET", AnchorID: orph.AnchorID, AuthorStance: model.StanceEndorse},
		},
	}}
	spec := pageSpec{fm: model.WikiFrontmatter{Slug: "c_test", PageType: "concept", Title: "Test"}, cards: cards}
	check(t, b.compilePage(ctx, spec, e.Lib.PageTypes["concept"], nil, nil))
	if strings.Contains(capProv.lastUserPrompt, "ORPHAN_CLAIM_SECRET") || strings.Contains(capProv.lastUserPrompt, orph.AnchorID) {
		t.Fatalf("inactive/orphaned claim leaked into LLM prompt: %s", capProv.lastUserPrompt)
	}
	if !strings.Contains(capProv.lastUserPrompt, "GOOD_CLAIM") {
		t.Fatalf("active claim missing from LLM prompt: %s", capProv.lastUserPrompt)
	}

	// Empty allowedAnchors map must reject even an active anchor in DB!
	bad, err := e.findInvalidAnchors(ctx, "Claim [^"+anchorID+"]", map[string]bool{})
	check(t, err)
	if len(bad) != 1 || bad[0] != anchorID {
		t.Fatalf("expected empty allowed map to reject %s, got %v", anchorID, bad)
	}
}

func TestQueryIsolationBlocksQuestionAnchorAndMalformedTag(t *testing.T) {
	e, _, anchorID := m5Setup(t)
	ctx := t.Context()
	// Add a second book with its own active anchor.
	otherAnchor := model.Anchor{AnchorID: "a_9999888877776666", BookID: "b_otherbook", Exact: "Other book secret", Status: model.AnchorActive}
	check(t, e.Meta.SaveAnchors(ctx, []model.Anchor{otherAnchor}))

	books, err := e.Meta.ListBooks(ctx)
	check(t, err)
	if len(books) == 0 {
		t.Fatal("expected at least 1 book")
	}

	// Question itself embeds otherAnchor; LLM echoes malformed tag & backticked tag for otherAnchor.
	capProv := &capturePromptProvider{
		reply: "Answer uses valid [^" + anchorID + "] and leaked `[^" + otherAnchor.AnchorID + "]` and malformed [^" + otherAnchor.AnchorID + ":bad].",
	}
	e.Provider = capProv
	res, err := e.Query(ctx, QueryOptions{
		Question: "What about [^" + otherAnchor.AnchorID + "]?",
		BookIDs:  []string{books[0].BookID},
	})
	check(t, err)
	if strings.Contains(res.Answer, otherAnchor.AnchorID) {
		t.Fatalf("other book anchor leaked into Query answer: %s", res.Answer)
	}
	_ = json.Marshal
	_ = http.StatusOK
	_ = httptest.NewRecorder
	_ = wiki.HashText
}

func TestPreviewPinnedOnDemandFingerprintWikiUnitsAndLintReadErr(t *testing.T) {
	e, _, anchorID := m5Setup(t)
	ctx := t.Context()
	cards, err := e.readCards(ctx)
	check(t, err)

	// P2-01 & P2-02: preview respects MaxAutoConceptPages + pinned + on_demand survival.
	e.Lib.Config.Build.MaxAutoConceptPages = 2
	e.Lib.WikiRules.PinnedPages = []string{"c_pin"}
	var concepts []model.Concept
	var allCards []model.SectionCard
	for i := 0; i < 6; i++ {
		id := shortID("c", string(rune('a'+i)))
		name := "ConceptP_" + string(rune('A'+i))
		if i == 5 {
			id = "c_pin"
			name = "PinnedP"
		}
		concepts = append(concepts, model.Concept{ConceptID: id, Canonical: name, Kind: "concept"})
		c := cards[0]
		c.CardID = shortID("card", name)
		c.Mentions = []model.Mention{{Surface: name}}
		allCards = append(allCards, c)
	}
	// Mark one non-pinned page on disk as OnDemand: true.
	odSlug := concepts[3].ConceptID
	odPath := filepath.Join(e.Lib.WikiDir(), "concepts", odSlug+".md")
	check(t, os.MkdirAll(filepath.Dir(odPath), 0o755))
	check(t, os.WriteFile(odPath, []byte("---\ntitle: OD\nslug: "+odSlug+"\npage_type: concept\non_demand: true\n---\n\nBody.\n"), 0o644))

	tree := &MapTree{Concepts: concepts}
	bPrev := e.newBuild(BuildOptions{Mode: "preview"})
	prevSpecs, err := bPrev.pages(ctx, allCards, tree, "")
	check(t, err)
	slugs := map[string]bool{}
	for _, s := range prevSpecs {
		slugs[s.fm.Slug] = true
	}
	if !slugs["c_pin"] || !slugs[odSlug] {
		t.Fatalf("expected pinned and on_demand slugs in preview, got %v", slugs)
	}

	// P2-05: schema.Description changes fingerprint; empty old fingerprint does not skip.
	fm := model.WikiFrontmatter{Slug: "c_fp", Title: "FP", PageType: "concept"}
	fp1 := buildPageFingerprint(fm, "s4_compile.md", "p", "pp", "m", "zh-CN", "desc1", nil, nil, nil, true, "", 24, "full")
	fp2 := buildPageFingerprint(fm, "s4_compile.md", "p", "pp", "m", "zh-CN", "desc2", nil, nil, nil, true, "", 24, "full")
	if fp1 == fp2 {
		t.Fatal("expected schema.Description change to alter buildPageFingerprint")
	}

	// P2-08: queryWikiPages returns complete sections without truncation ellipsis.
	longBody := "## 完整证据节\n\n" + strings.Repeat("这是完整原典论证内容，包含真实锚点 [^"+anchorID+"]。", 50) + "\n"
	longPage, err := wiki.RenderPage(model.WikiFrontmatter{Title: "LongPage", Slug: "c_long", PageType: "concept"}, longBody)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(e.Lib.WikiDir(), "concepts", "c_long.md"), []byte(longPage), 0o644))
	units, err := e.queryWikiPages(queryTerms("完整原典论证内容"), nil)
	check(t, err)
	if len(units) == 0 || strings.Contains(units[0], "…") || !strings.Contains(units[0], anchorID) {
		t.Fatalf("expected complete untruncated Wiki section unit, got %v", units)
	}

	// P2-09: Lint reports card_read_error when build/cards is unreadable as a directory.
	// Remove existing wiki pages with SourceCardsHash so Lint reaches the build/cards ReadDir check.
	_ = os.RemoveAll(e.Lib.WikiDir())
	check(t, os.MkdirAll(filepath.Join(e.Lib.WikiDir(), "concepts"), 0o755))
	check(t, os.WriteFile(filepath.Join(e.Lib.WikiDir(), "concepts", "c_long.md"), []byte(longPage), 0o644))
	cardsDir := filepath.Dir(e.Lib.CardsPath(""))
	_ = os.RemoveAll(cardsDir)
	check(t, os.WriteFile(cardsDir, []byte("not a dir"), 0o644))
	rep, err := e.Lint(ctx, LintOptions{})
	check(t, err)
	var sawCardErr bool
	for _, iss := range rep.Issues {
		if iss.Kind == "card_read_error" {
			sawCardErr = true
		}
	}
	if !sawCardErr {
		t.Fatalf("expected card_read_error when build/cards is not a directory, got %+v", rep.Issues)
	}
}

func TestQueryMatchesOnlyAndScopedSubpages(t *testing.T) {
	cards := []model.SectionCard{{Summary: "apple"}, {Summary: "banana"}}
	if got := selectQueryCards(cards, []string{"pear"}, 10); len(got) != 0 {
		t.Fatal(got)
	}
	if got := selectQueryCards(cards, []string{"apple"}, 10); len(got) != 1 {
		t.Fatal(got)
	}
	lib := &library.Library{Root: t.TempDir()}
	check(t, os.MkdirAll(lib.WikiDir(), 0755))
	for _, slug := range []string{"book_d1", "other_d1"} {
		raw, err := wiki.RenderPage(model.WikiFrontmatter{Slug: slug, PageType: "source"}, "pear")
		check(t, err)
		check(t, os.WriteFile(filepath.Join(lib.WikiDir(), slug+".md"), []byte(raw), 0600))
	}
	e := &Engine{Lib: lib}
	got, err := e.queryWikiPagesScoped([]string{"pear"}, []string{"book"}, true)
	check(t, err)
	if len(got) != 1 || !strings.Contains(got[0], "book_d1") {
		t.Fatal(got)
	}
}

func TestClearedHumanTagsOverrideStoredTags(t *testing.T) {
	e := &Engine{Lib: &library.Library{Books: model.CurationBooks{Books: map[string]model.BookClassification{"b": {TagSource: model.TagSourceHuman}}}}}
	doc := &model.CanonicalDocument{Book: model.Book{BookID: "b", Tags: []string{"old"}}}
	e.overlayBookClassification(doc, doc.Book)
	if len(doc.Book.Tags) != 0 || doc.Book.TagSource != model.TagSourceHuman {
		t.Fatal(doc.Book)
	}
}

func TestS4EvidencePriorityAtCap(t *testing.T) {
	e, _, id := m5Setup(t)
	ctx := t.Context()
	original, err := e.Meta.GetAnchor(ctx, id)
	check(t, err)
	card := model.SectionCard{CardID: "priority", BookID: original.BookID}
	for i := range 35 {
		a := *original
		a.AnchorID = fmt.Sprintf("a_%016x", i+1)
		check(t, e.Meta.SaveAnchor(ctx, &a))
		claim := model.Claim{Proposer: "third party", AuthorStance: model.StanceEndorse, AnchorID: a.AnchorID, Proposition: "claim"}
		switch i {
		case 0:
			claim.Proposer = " 本书作者 "
		case 1:
			claim.Proposer = " AUTHOR "
		case 34:
			claim.AuthorStance = model.StanceRefute
		}
		card.Claims = append(card.Claims, claim)
	}
	provider := &capturePromptProvider{reply: "## Summary\n\nEvidence [^" + card.Claims[34].AnchorID + "]."}
	e.Provider = provider
	spec := pageSpec{fm: model.WikiFrontmatter{Slug: "priority", PageType: "concept", Title: "Priority"}, cards: []model.SectionCard{card}}
	check(t, e.newBuild(BuildOptions{Mode: "full"}).compilePage(ctx, spec, e.Lib.PageTypes["concept"], nil, nil))
	var prompt struct {
		Contexts []struct {
			ID string `json:"anchor_id"`
		} `json:"evidence_contexts"`
		Omitted int `json:"evidence_contexts_omitted"`
	}
	check(t, json.Unmarshal([]byte(provider.lastUserPrompt), &prompt))
	if len(prompt.Contexts) != 32 || prompt.Contexts[0].ID != card.Claims[34].AnchorID || prompt.Omitted != 1 {
		t.Fatalf("contexts: %+v", prompt)
	}
}
