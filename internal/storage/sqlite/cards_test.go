package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/model"
)

func TestDerivedCardsClaimsAndUnmatchedWorks(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	doc1 := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b1", Title: "已有书甲", SHA256: "sha-b1", ActiveRevID: "r1"},
		Revision: model.Revision{RevisionID: "r1", BookID: "b1"},
		Sections: []model.Section{
			{SectionID: "sec1", BookID: "b1", RevisionID: "r1", Seq: 1, Title: "译者序", Zone: "front_paratext", Contributor: "李译", ContributorRole: "translator"},
		},
		Blocks: []model.Block{{BlockID: "blk1", BookID: "b1", RevisionID: "r1", SectionID: "sec1", Seq: 1, Kind: model.BlockParagraph, RawText: "恩典与自由。"}},
	}
	doc2 := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b2", Title: "已有书乙", SHA256: "sha-b2", ActiveRevID: "r2"},
		Revision: model.Revision{RevisionID: "r2", BookID: "b2"},
		Sections: []model.Section{
			{SectionID: "sec2", BookID: "b2", RevisionID: "r2", Seq: 1, Title: "正文", Zone: "body"},
		},
		Blocks: []model.Block{{BlockID: "blk2", BookID: "b2", RevisionID: "r2", SectionID: "sec2", Seq: 1, Kind: model.BlockParagraph, RawText: "自由意志。"}},
	}
	if err := s.UpsertDocument(ctx, doc1); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertDocument(ctx, doc2); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceConcepts(ctx, []model.Concept{{ConceptID: "c_grace", Canonical: "恩典", Aliases: []string{"grace"}}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveAnchors(ctx, []model.Anchor{
		{AnchorID: "a_1", BookID: "b1", RevisionID: "r1", SectionID: "sec1", BlockID: "blk1", Exact: "恩典与自由。", Status: model.AnchorActive},
		{AnchorID: "a_2", BookID: "b1", RevisionID: "r1", SectionID: "sec1", BlockID: "blk1", Exact: "恩典与自由。", Status: model.AnchorActive},
	}); err != nil {
		t.Fatal(err)
	}

	card1 := model.SectionCard{
		CardID: "card1", BookID: "b1", RevisionID: "r1", SectionID: "sec1", Summary: "序言",
		Mentions: []model.Mention{
			{Surface: "恩典", Kind: "concept"},
			{Surface: "未收外部著作", Kind: "work"},
			{Surface: "已有书乙", Kind: "work"},
		},
		Claims: []model.Claim{
			{Proposition: "本节讨论一般意义上的自由。", EvidenceQuote: "自由值得珍视。", AnchorID: "a_1", Proposer: "author", AuthorStance: model.StanceEndorse},
			{Proposition: "恩典是无偿的礼物。", EvidenceQuote: "恩典与自由。", AnchorID: "a_2", Proposer: "译者", AuthorStance: model.StanceEndorse},
		},
		CreatedAt: time.Now().UTC(),
	}
	card2 := model.SectionCard{
		CardID: "card2", BookID: "b2", RevisionID: "r2", SectionID: "sec2", Summary: "正文",
		Mentions: []model.Mention{
			{Surface: "未收外部著作", Kind: "work"},
			{Surface: "仅单书提及", Kind: "work"},
		},
		CreatedAt: time.Now().UTC(),
	}
	if err := s.ReplaceBookCards(ctx, "b1", []model.SectionCard{card1}, map[string]string{"sec1": "李译"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertCard(ctx, card2, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceCardConcepts(ctx, map[string][]string{"card1": {"c_grace"}}, map[string]map[string]bool{"card1": {"c_grace": true}}); err != nil {
		t.Fatal(err)
	}

	claims, err := s.ListClaimsByConcept(ctx, "c_grace")
	if err != nil {
		t.Fatal(err)
	}
	if len(claims) != 2 || !claims[0].DirectMatch || claims[0].Proposition != "恩典是无偿的礼物。" || claims[1].DirectMatch {
		t.Fatalf("unexpected direct/indirect claim ordering: %+v", claims)
	}
	if claims[0].Contributor != "李译" {
		t.Fatalf("expected contributor 李译, got %+v", claims[0])
	}

	secClaims, err := s.ListClaimsBySection(ctx, "sec1")
	if err != nil {
		t.Fatal(err)
	}
	if len(secClaims) != 2 {
		t.Fatalf("expected 2 section claims, got %+v", secClaims)
	}

	unmatched, err := s.ListUnmatchedWorkMentions(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(unmatched) != 2 || unmatched[0].Surface != "未收外部著作" || unmatched[0].BookCount != 2 {
		t.Fatalf("expected 未收外部著作 first with BookCount=2, got %+v", unmatched)
	}

	if err := s.DeleteBookCards(ctx, "b1"); err != nil {
		t.Fatal(err)
	}
	afterDel, err := s.ListClaimsBySection(ctx, "sec1")
	if err != nil {
		t.Fatal(err)
	}
	if len(afterDel) != 0 {
		t.Fatalf("expected 0 claims after DeleteBookCards, got %+v", afterDel)
	}
}
