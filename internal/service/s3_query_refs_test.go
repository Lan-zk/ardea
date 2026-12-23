package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/workspace"
)

func TestS3PreflightVerifyPromoteAndReindexCards(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")
	svc, err := Open(root, WithProvider(&llm.CompositeProvider{UseLocal: true, Local: llm.NewLocalEmbedder(512)}))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	p1 := filepath.Join(t.TempDir(), "b1.md")
	p2 := filepath.Join(t.TempDir(), "b2.md")
	if err := os.WriteFile(p1, []byte("# 第一章\n\n状态是系统运行的瞬时快照。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, []byte("# 第一章\n\n状态是存在者显现的方式。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r1, err := svc.AddBook(ctx, p1, AddOptions{Title: "计算机导论"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := svc.AddBook(ctx, p2, AddOptions{Title: "存在论"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.SetBookClassification(ctx, r1.BookID, model.BookClassification{Tags: []string{"计算机/系统"}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetBookClassification(ctx, r2.BookID, model.BookClassification{Tags: []string{"哲学/形而上学"}}); err != nil {
		t.Fatal(err)
	}
	// Repeat once more so each domain hits >=2 threshold for CrossDomainWarning.
	p3 := filepath.Join(t.TempDir(), "b3.md")
	p4 := filepath.Join(t.TempDir(), "b4.md")
	_ = os.WriteFile(p3, []byte("# 第一章\n\n状态机描述系统迁移。\n"), 0o644)
	_ = os.WriteFile(p4, []byte("# 第一章\n\n状态与存在境域。\n"), 0o644)
	r3, err := svc.AddBook(ctx, p3, AddOptions{Title: "系统架构"})
	if err != nil {
		t.Fatal(err)
	}
	r4, err := svc.AddBook(ctx, p4, AddOptions{Title: "形而上学"})
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.SetBookClassification(ctx, r3.BookID, model.BookClassification{Tags: []string{"计算机/架构"}})
	_ = svc.SetBookClassification(ctx, r4.BookID, model.BookClassification{Tags: []string{"哲学/存在论"}})

	pre, err := svc.PreflightQuery(ctx, model.Scope{}, "状态")
	if err != nil {
		t.Fatal(err)
	}
	if pre.TotalHits < 4 || pre.CrossDomainWarning == "" {
		t.Fatalf("expected cross-domain warning on preflight, got %+v", pre)
	}
	scopedPre, err := svc.PreflightQuery(ctx, model.Scope{TagsAll: []string{"哲学"}}, "状态")
	if err != nil {
		t.Fatal(err)
	}
	if scopedPre.OutOfScopeCount == 0 {
		t.Fatalf("expected non-zero out-of-scope count, got %+v", scopedPre)
	}

	bk, err := svc.Meta.GetBook(ctx, r1.BookID)
	if err != nil {
		t.Fatal(err)
	}
	secs, err := svc.Meta.ListSections(ctx, r1.BookID, bk.ActiveRevID)
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections: %v (%d)", err, len(secs))
	}
	blks, err := svc.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
	if err != nil {
		t.Fatal(err)
	}
	var targetBlk model.Block
	for _, b := range blks {
		if b.Kind != model.BlockHeading {
			targetBlk = b
			break
		}
	}
	qref := workspace.QueryRef{
		QRefID:     "qref_test01",
		BookID:     r1.BookID,
		RevisionID: bk.ActiveRevID,
		BlockID:    targetBlk.BlockID,
		RawStart:   0,
		RawEnd:     len(targetBlk.RawText),
		Exact:      targetBlk.RawText,
	}
	st, title, err := svc.VerifyQueryRef(ctx, qref)
	if err != nil || st != "active" || title != "计算机导论" {
		t.Fatalf("expected active VerifyQueryRef, got status=%q title=%q err=%v", st, title, err)
	}
	badRef := qref
	badRef.Exact = "不存在的原文"
	if st2, _, _ := svc.VerifyQueryRef(ctx, badRef); st2 != "needs_review" {
		t.Fatalf("expected needs_review on modified exact, got %q", st2)
	}
	removedRef := qref
	removedRef.BookID = "b_missing"
	if st3, _, _ := svc.VerifyQueryRef(ctx, removedRef); st3 != "source_removed" {
		t.Fatalf("expected source_removed, got %q", st3)
	}

	page, err := svc.PromoteQueryRefsAndSaveNote(ctx, "th1", "msg1", "笔记标题", "依据说明 [^qref_test01]", []workspace.QueryRef{qref})
	if err != nil {
		t.Fatal(err)
	}
	if !page.Frontmatter.Locked || strings.Contains(page.RawMarkdown, "qref_test01") || !strings.Contains(page.RawMarkdown, "a_") {
		t.Fatalf("expected promoted locked note without qref_*, got %s", page.RawMarkdown)
	}
	idxBytes, idxErr := os.ReadFile(filepath.Join(svc.Lib.WikiDir(), "index.md"))
	if idxErr != nil || !strings.Contains(string(idxBytes), "[[thread-msg1]]") {
		t.Fatalf("expected promoted note linked in wiki/index.md, err=%v content=%s", idxErr, string(idxBytes))
	}
	logBytes, logErr := os.ReadFile(filepath.Join(svc.Lib.WikiDir(), "log.md"))
	if logErr != nil || !strings.Contains(string(logBytes), "[[thread-msg1]]") {
		t.Fatalf("expected promoted note logged in wiki/log.md, err=%v content=%s", logErr, string(logBytes))
	}

	// Verify Reindex restores cards + card_concepts DirectMatch from cards/*.jsonl and map.json.
	card := model.SectionCard{
		CardID: "card_r1", BookID: r1.BookID, RevisionID: bk.ActiveRevID, SectionID: targetBlk.SectionID,
		Summary: "系统状态", Mentions: []model.Mention{{Surface: "状态", Kind: "concept"}},
		Claims:    []model.Claim{{Proposition: "状态是瞬时快照。", EvidenceQuote: targetBlk.RawText, AnchorID: "a_dummy", Proposer: "author", AuthorStance: model.StanceEndorse}},
		CreatedAt: time.Now().UTC(),
	}
	rawCard, _ := jsonMarshalLine(card)
	if err := os.MkdirAll(filepath.Dir(svc.Lib.CardsPath(r1.BookID)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svc.Lib.CardsPath(r1.BookID), rawCard, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(svc.Lib.Root, "build", "map.json"), []byte(`{"concepts":[{"concept_id":"c_state","canonical":"状态"}],"card_concepts":{"card_r1":["c_state"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.ReindexWithOptions(ctx, ReindexOptions{Reembed: true}); err != nil {
		t.Fatal(err)
	}
	restoredClaims, err := svc.Meta.ListClaimsByConcept(ctx, "c_state")
	if err != nil {
		t.Fatal(err)
	}
	if len(restoredClaims) != 1 || !restoredClaims[0].DirectMatch {
		t.Fatalf("expected 1 direct-match claim after Reindex, got %+v", restoredClaims)
	}
}

func jsonMarshalLine(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}
