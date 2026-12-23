package sqlite

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/model"
)

func TestPersistentClaimsSurviveReordering(t *testing.T) {
	ctx := t.Context()
	s := openTest(t, ":memory:")
	a := model.Claim{Proposer: "甲", Proposition: "主张", AnchorID: "a"}
	b := model.Claim{ClaimID: "user-id", Proposition: "说明", AnchorID: "b"}
	c := model.Claim{Proposer: "乙", Proposition: "他人的主张", AnchorID: "a"}
	card := model.SectionCard{BookID: "book", SectionID: "s", CardID: "card", Claims: []model.Claim{a, b, c, a}}
	check(t, s.UpsertCard(ctx, card, ""))
	before, err := s.ListClaimsBySection(ctx, "s")
	check(t, err)
	equal(t, len(before), 4)
	slices.Reverse(card.Claims)
	check(t, s.UpsertCard(ctx, card, ""))
	after, err := s.ListClaimsBySection(ctx, "s")
	check(t, err)
	equal(t, before, after)
	ids := map[string]bool{}
	for _, r := range after {
		ids[r.ClaimID] = true
	}
	equal(t, len(ids), 4)
	equal(t, ids["user-id"], true)
	equal(t, ids[model.MintPersistentID("cl", "book", "s", "a", "甲", "主张")], true)
	if model.MintPersistentID("u", "a|b", "c") == model.MintPersistentID("u", "a", "b|c") {
		t.Fatal("ambiguous framing")
	}

	// Duplicate pre-minted non-empty ClaimIDs must receive deterministic suffixes instead of PK failure.
	dupCard := model.SectionCard{
		BookID: "book", SectionID: "s-dup", CardID: "card-dup",
		Claims: []model.Claim{
			{ClaimID: "cl_same", Proposer: "甲", Proposition: "主张", AnchorID: "a1", EvidenceQuote: "引文一"},
			{ClaimID: "cl_same", Proposer: "甲", Proposition: "主张", AnchorID: "a1", EvidenceQuote: "引文二"},
		},
	}
	check(t, s.UpsertCard(ctx, dupCard, ""))
	dupRows, err := s.ListClaimsBySection(ctx, "s-dup")
	check(t, err)
	equal(t, len(dupRows), 2)
	gotDupIDs := map[string]bool{}
	for _, r := range dupRows {
		gotDupIDs[r.ClaimID] = true
	}
	if !gotDupIDs["cl_same"] || !gotDupIDs[model.MintPersistentID("cl", "cl_same", "1")] {
		t.Fatalf("unexpected disambiguated ClaimIDs: %+v", dupRows)
	}
}

func TestReadingGraphAtomicReplacementAndCleanup(t *testing.T) {
	ctx := t.Context()
	s := openTest(t, ":memory:")
	check(t, s.UpsertDocument(ctx, document()))
	now := time.Now().UTC()
	units := []model.EvidenceUnit{
		{ID: "p", BookID: "b", RevisionID: "r", SectionID: "s1", Kind: "premise", Scope: "chapter", Statement: "前提", Voice: model.VoiceProvenance{Contributor: "甲", ContributorRole: "translator", QuotedSpeaker: "乙", Character: "丙", Narrator: "丁", AuthorStance: model.StanceUnknown}, SupportLogic: "all", EpistemicStatus: "fact_grounded", StoryTimeOrder: 3, NarrativeOrder: 1, CreatedAt: now,
			Evidence: []model.EvidenceBind{{AnchorID: "first", BlockID: "a", Role: "primary", Required: true}, {QRefID: "qref_1", Role: "supporting"}, {AnchorID: "first", BlockID: "a", Role: "context"}}},
		{ID: "c", BookID: "b", RevisionID: "r", SectionID: "s2", Kind: "claim", Scope: "book", Statement: "结论", SupportLogic: "any", EpistemicStatus: "hypothesis", CreatedAt: now, Qualifiers: []model.QualifierRef{{Text: "限于本版", UnitID: "p", Evidence: []model.EvidenceBind{{BlockID: "d", Role: "qualifier"}}}}},
	}
	edges := []model.EvidenceEdge{{ID: "e", BookID: "b", RevisionID: "r", FromID: "p", Relation: "supports", ToID: "c", Evidence: []model.EvidenceBind{{AnchorID: "edge-only", Role: "primary", Required: true}}, Status: "active"}}
	check(t, s.ReplaceBookReadingGraph(ctx, "b", units, edges))
	other := []model.EvidenceUnit{{ID: "other", BookID: "other", RevisionID: "r2", Kind: "event", CreatedAt: now, Evidence: []model.EvidenceBind{{AnchorID: "a", Role: "primary"}}}}
	check(t, s.ReplaceBookReadingGraph(ctx, "other", other, nil))
	got, err := s.ListUnitsByBook(ctx, "b")
	check(t, err)
	equal(t, got, units)
	section, err := s.ListUnitsBySection(ctx, "s1")
	check(t, err)
	equal(t, section, units[:1])
	for _, id := range []string{"p", "c"} {
		got, err := s.ListEdgesByUnit(ctx, id)
		check(t, err)
		equal(t, got, edges)
	}
	for _, bad := range []model.EvidenceEdge{
		{ID: "bad", BookID: "b", RevisionID: "r", FromID: "p", Relation: "supports", ToID: "other"},
		{ID: "bad", BookID: "b", RevisionID: "r", FromID: "p", Relation: "foreshadows", ToID: "c"},
		{ID: "bad", BookID: "b", RevisionID: "r", FromID: "p", Relation: "invented", ToID: "c"},
	} {
		if err := s.ReplaceBookReadingGraph(ctx, "b", units, []model.EvidenceEdge{bad}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if err := s.ReplaceBookReadingGraph(ctx, "b", units, append(edges, edges[0])); err == nil {
		t.Fatal("duplicate edge should abort transaction")
	}
	old, err := s.ListEdgesByBook(ctx, "b")
	check(t, err)
	equal(t, old, edges)
	check(t, s.ReplaceBookReadingGraph(ctx, "b", units[:1], nil))
	remaining, err := s.ListUnitsByBook(ctx, "b")
	check(t, err)
	equal(t, remaining, units[:1])
	check(t, s.DeleteBookReadingGraph(ctx, "b"))
	check(t, s.DeleteBookReadingGraph(ctx, "b"))
	var count int
	check(t, s.db.QueryRow("SELECT count(*) FROM unit_evidence").Scan(&count))
	equal(t, count, 1)
	check(t, s.ReplaceBookReadingGraph(ctx, "b", units, edges))
	check(t, s.DeleteBook(ctx, "b"))
	for table, want := range map[string]int{"evidence_edges": 0, "evidence_units": 1, "unit_evidence": 1} {
		check(t, s.db.QueryRow("SELECT count(*) FROM "+table).Scan(&count))
		equal(t, count, want)
	}
	retained, err := s.ListUnitsByBook(ctx, "other")
	check(t, err)
	equal(t, retained, other)
}

func TestMigrateBacklinkRolesAndAnchorAttribution(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "legacy.sqlite")
	legacy := openTest(t, path)
	a := model.Anchor{AnchorID: "a", BookID: "b", BlockID: "blk", Status: model.AnchorActive, CreatedAt: time.Now().UTC()}
	check(t, legacy.SaveAnchor(ctx, &a))
	_, err := legacy.db.Exec(`DROP TRIGGER trg_anchors_revoke_backlinks;
 DROP TABLE backlinks;
 CREATE TABLE backlinks(anchor_id TEXT,block_id TEXT,book_id TEXT,wiki_slug TEXT,wiki_title TEXT,PRIMARY KEY(anchor_id,wiki_slug));
 CREATE INDEX idx_backlinks_block ON backlinks(block_id);
 INSERT INTO backlinks VALUES ('a','blk','b','page','标题');
 ALTER TABLE anchors DROP COLUMN attribution_json;
 ALTER TABLE anchors DROP COLUMN attribution_drift;
 ALTER TABLE anchors DROP COLUMN attribution_drift_note;`)
	check(t, err)
	check(t, legacy.Close())
	s := openTest(t, path)
	old, err := s.GetAnchor(ctx, "a")
	check(t, err)
	equal(t, *old, a)
	citation := model.Backlink{AnchorID: "a", BlockID: "blk", BookID: "b", WikiSlug: "page", WikiTitle: "标题", Role: "citation"}
	got, err := s.ListBacklinksForAnchor(ctx, "a")
	check(t, err)
	equal(t, got, []model.Backlink{citation})
	quote := citation
	quote.Role = "quote"
	check(t, s.ReplaceWikiLinks(ctx, "page", nil, []model.Backlink{quote, citation}))
	check(t, s.Close())
	reopened := openTest(t, path)
	got, err = reopened.ListBacklinksForBlock(ctx, "blk")
	check(t, err)
	equal(t, got, []model.Backlink{citation, quote})
	a.Attribution = &model.AttributionSnapshot{Zone: "body", Contributor: "甲", ContributorRole: "author", BlockKind: model.BlockFootnote, RefByBlockID: "new"}
	a.AttributionDrift, a.AttributionDriftNote = true, "作者发生变化"
	check(t, reopened.SaveAnchor(ctx, &a))
	saved, err := reopened.GetAnchor(ctx, "a")
	check(t, err)
	equal(t, *saved, a)
	got, err = reopened.ListBacklinksForAnchor(ctx, a.AnchorID)
	check(t, err)
	equal(t, len(got), 0)
}
