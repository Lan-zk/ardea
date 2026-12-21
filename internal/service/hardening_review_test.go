package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
)

func TestHardeningP0AnchorPromotionBatchOverwriteAndPinboardRace(t *testing.T) {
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

	mdPath := filepath.Join(t.TempDir(), "b1.md")
	_ = os.WriteFile(mdPath, []byte("# 第一章\n\n第一段原文。\n\n第二段原文。\n"), 0o644)
	addRes, err := svc.AddBook(ctx, mdPath, AddOptions{Title: "测试书", Author: "原著者"})
	if err != nil {
		t.Fatal(err)
	}
	bk, err := svc.Meta.GetBook(ctx, addRes.BookID)
	if err != nil {
		t.Fatal(err)
	}
	secs, err := svc.Meta.ListSections(ctx, addRes.BookID, bk.ActiveRevID)
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections: %v", err)
	}
	blks, err := svc.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
	if err != nil {
		t.Fatal(err)
	}
	var pBlks []model.Block
	for _, b := range blks {
		if b.Kind != model.BlockHeading {
			pBlks = append(pBlks, b)
		}
	}
	if len(pBlks) < 2 {
		t.Fatalf("expected 2 paragraph blocks, got %d", len(pBlks))
	}

	// P0-01: Corrupted build/anchors/<bookID>.jsonl must fail without overwriting existing content.
	anchorsPath := filepath.Join(root, "build", "anchors", addRes.BookID+".jsonl")
	_ = os.MkdirAll(filepath.Dir(anchorsPath), 0o755)
	corruptData := "{not valid json\n"
	if err := os.WriteFile(anchorsPath, []byte(corruptData), 0o600); err != nil {
		t.Fatal(err)
	}
	qref1 := workspace.QueryRef{
		QRefID: "qref_p1", BookID: addRes.BookID, RevisionID: bk.ActiveRevID,
		BlockID: pBlks[0].BlockID, RawStart: 0, RawEnd: len(pBlks[0].RawText), Exact: pBlks[0].RawText,
	}
	if _, err := svc.PromoteQueryRefsAndSaveNote(ctx, "th", "m1", "标题", "正文 [^qref_p1]", []workspace.QueryRef{qref1}); err == nil {
		t.Fatal("expected error when existing anchors jsonl is corrupted")
	}
	gotCorrupt, _ := os.ReadFile(anchorsPath)
	if string(gotCorrupt) != corruptData {
		t.Fatalf("corrupted anchors file was overwritten: %q", string(gotCorrupt))
	}

	// P1-08: Legacy JSON-array anchor file promotes cleanly into valid JSONL keeping historical anchors.
	histAnchor := model.Anchor{
		AnchorID: "a_hist01", BookID: addRes.BookID, RevisionID: bk.ActiveRevID,
		SectionID: secs[0].SectionID, BlockID: pBlks[1].BlockID, Exact: pBlks[1].RawText,
		Status: model.AnchorActive, CreatedAt: time.Now().UTC(),
	}
	arrBytes, _ := json.Marshal([]model.Anchor{histAnchor})
	if err := os.WriteFile(anchorsPath, arrBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	// Batch failure on 2nd ref must leave 1st ref un-persisted.
	badRef2 := workspace.QueryRef{
		QRefID: "qref_bad", BookID: addRes.BookID, RevisionID: bk.ActiveRevID,
		BlockID: pBlks[1].BlockID, RawStart: 0, RawEnd: 3, Exact: "错误引文",
	}
	if _, err := svc.PromoteQueryRefsAndSaveNote(ctx, "th", "m1", "标题", "[^qref_p1] [^qref_bad]", []workspace.QueryRef{qref1, badRef2}); err == nil {
		t.Fatal("expected batch promotion to fail on 2nd invalid ref")
	}
	dbAnchors, err := svc.Meta.ListAnchorsByBook(ctx, addRes.BookID)
	if err != nil || len(dbAnchors) != 0 {
		t.Fatalf("expected 0 persisted SQLite anchors after failed batch, got %+v (err=%v)", dbAnchors, err)
	}
	page, err := svc.PromoteQueryRefsAndSaveNote(ctx, "th", "m1", "标题", "正文 [^qref_p1]", []workspace.QueryRef{qref1})
	if err != nil {
		t.Fatal(err)
	}
	loadedHist, _, loadErr := svc.loadAnchorRecords(addRes.BookID)
	if loadErr != nil || len(loadedHist) != 2 {
		t.Fatalf("expected 2 anchors (historical + promoted) in JSONL, got %d (err=%v)", len(loadedHist), loadErr)
	}

	// P0-02: Idempotent on identical body, refuses overwrite on human-edited note.
	if page2, err := svc.PromoteQueryRefsAndSaveNote(ctx, "th", "m1", "标题", "正文 [^qref_p1]", []workspace.QueryRef{qref1}); err != nil || page2.Slug != page.Slug {
		t.Fatalf("expected idempotent save, got page=%v err=%v", page2, err)
	}
	notePath := filepath.Join(svc.Lib.WikiDir(), "notes", "thread-m1.md")
	rawNote, err := os.ReadFile(notePath)
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(rawNote), "正文", "人工补充修改后的正文", 1)
	if err := os.WriteFile(notePath, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SaveThreadNoteToWiki(ctx, "th", "m1", "标题", "覆盖内容"); err == nil {
		t.Fatal("expected SaveThreadNoteToWiki to refuse overwriting human-edited note")
	}
	if _, err := svc.PromoteQueryRefsAndSaveNote(ctx, "th", "m1", "标题", "正文 [^qref_p1]", []workspace.QueryRef{qref1}); err == nil {
		t.Fatal("expected PromoteQueryRefsAndSaveNote to refuse overwriting human-edited note")
	}

	// P0-04: Concurrent SavePinboard under -race serializes and detects version conflicts.
	var pbInit workspace.Pinboard
	if err := workspace.SavePinboard(root, &pbInit); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var okCount, conflictCount int
	var mu sync.Mutex
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			pb := pbInit
			pb.Items = []workspace.PinboardItem{{ID: string(rune('a' + idx)), Ref: qref1}}
			err := workspace.SavePinboard(root, &pb)
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				okCount++
			} else {
				var vc *workspace.VersionConflictError
				if errors.As(err, &vc) {
					conflictCount++
				} else {
					t.Errorf("unexpected SavePinboard error: %v", err)
				}
			}
		}(i)
	}
	wg.Wait()
	if okCount != 1 || conflictCount != 5 {
		t.Fatalf("expected 1 winner and 5 version conflicts, got ok=%d conflict=%d", okCount, conflictCount)
	}
}

func TestHardeningP1TaxonomyRaceAndP2CurationLifecycle(t *testing.T) {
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

	mdPath := filepath.Join(t.TempDir(), "b1.md")
	_ = os.WriteFile(mdPath, []byte("# 第一章\n\n原典自由论。\n"), 0o644)
	r1, err := svc.AddBook(ctx, mdPath, AddOptions{Title: "原始书名", Author: "原始作者"})
	if err != nil {
		t.Fatal(err)
	}

	// P1-14: Concurrent SaveConceptRelations / SaveShelves + Search under -race.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = svc.SaveConceptRelations(ctx, []model.ConceptRelation{
				{Subject: "自由", Narrower: []string{"自由论"}, Source: model.TagSourceHuman},
			})
		}()
		go func() {
			defer wg.Done()
			_, _ = svc.Search(ctx, storage.SearchQuery{Query: "自由", Mode: storage.SearchLexical, Limit: 5})
		}()
	}
	wg.Wait()

	// P2-02: Clearing curated title/author restores original Doc-IR title/author in both SQLite and Bleve.
	if err := svc.UpdateBookMetadata(ctx, r1.BookID, "临时改名", "临时作者", "work_x", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateBookMetadata(ctx, r1.BookID, "", "", "work_x", false); err != nil {
		t.Fatal(err)
	}
	bk, err := svc.Meta.GetBook(ctx, r1.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if bk.Title != "原始书名" || bk.Author != "原始作者" {
		t.Fatalf("expected original Doc-IR title/author restored in SQLite, got %+v", bk)
	}
	hits, err := svc.Search(ctx, storage.SearchQuery{Query: "自由论", Mode: storage.SearchLexical, Limit: 5})
	if err != nil || len(hits) == 0 || hits[0].BookTitle != "原始书名" {
		t.Fatalf("expected Bleve hit BookTitle=原始书名, got %+v (err=%v)", hits, err)
	}

	// P2-01: MigrateCuration merges non-profile Genre into existing non-empty tags.
	migRoot := t.TempDir()
	if _, err := library.Init(migRoot); err != nil {
		t.Fatal(err)
	}
	_ = library.SaveCurationBooks(migRoot, model.CurationBooks{
		Books: map[string]model.BookClassification{"b_m1": {Tags: []string{"神学"}}},
	})
	_ = os.WriteFile(filepath.Join(migRoot, "curation", "pins.yaml"), []byte("book_overrides:\n  b_m1:\n    genre: \"教父研究\"\n"), 0o644)
	if _, err := library.MigrateCuration(migRoot); err != nil {
		t.Fatal(err)
	}
	cb, err := library.LoadCurationBooks(filepath.Join(migRoot, "curation"))
	if err != nil {
		t.Fatal(err)
	}
	if len(cb.Books["b_m1"].Tags) != 2 {
		t.Fatalf("expected merged tags [神学, 教父研究], got %+v", cb.Books["b_m1"].Tags)
	}

	// P2-05: RemoveBook drops deleted book's unique tags from surviving concept/topic TagCounts.
	mdPath2 := filepath.Join(t.TempDir(), "b2.md")
	_ = os.WriteFile(mdPath2, []byte("# 第一章\n\n被删书。\n"), 0o644)
	r2, err := svc.AddBook(ctx, mdPath2, AddOptions{Title: "将被删"})
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.SetBookClassification(ctx, r1.BookID, model.BookClassification{Tags: []string{"哲学"}})
	_ = svc.SetBookClassification(ctx, r2.BookID, model.BookClassification{Tags: []string{"历史"}})
	_ = os.WriteFile(svc.Lib.CardsPath(r1.BookID), []byte("{\"card_id\":\"c1\",\"book_id\":\""+r1.BookID+"\"}\n"), 0o600)
	_ = os.WriteFile(svc.Lib.CardsPath(r2.BookID), []byte("{\"card_id\":\"c2\",\"book_id\":\""+r2.BookID+"\"}\n"), 0o600)
	tree := model.MapTree{
		Topics:           []model.TopicCluster{{TopicID: "t1", ConceptIDs: []string{"c_a"}, TagCounts: map[string]int{"哲学": 1, "历史": 1}}},
		Concepts:         []model.Concept{{ConceptID: "c_a", Canonical: "自由"}},
		CardConcepts:     map[string][]string{"c1": {"c_a"}, "c2": {"c_a"}},
		ConceptTagCounts: map[string]map[string]int{"c_a": {"哲学": 1, "历史": 1}},
	}
	rawTree, _ := json.Marshal(tree)
	_ = os.WriteFile(filepath.Join(root, "build", "map.json"), rawTree, 0o600)
	if _, err := svc.RemoveBook(ctx, r2.BookID); err != nil {
		t.Fatal(err)
	}
	afterRaw, err := os.ReadFile(filepath.Join(root, "build", "map.json"))
	if err != nil {
		t.Fatal(err)
	}
	var afterTree model.MapTree
	_ = json.Unmarshal(afterRaw, &afterTree)
	if afterTree.ConceptTagCounts["c_a"]["历史"] != 0 || afterTree.Topics[0].TagCounts["历史"] != 0 {
		t.Fatalf("expected deleted book tag 历史 removed from ConceptTagCounts & Topic.TagCounts, got %+v", afterTree)
	}
	if afterTree.ConceptTagCounts["c_a"]["哲学"] != 1 || afterTree.Topics[0].TagCounts["哲学"] != 1 {
		t.Fatalf("expected surviving book tag 哲学 preserved, got %+v", afterTree)
	}
}
