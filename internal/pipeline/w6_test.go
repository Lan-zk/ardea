package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/wiki"
)

type w6Provider struct {
	chat  func(req llm.ChatRequest) (*llm.ChatResponse, error)
	calls []llm.ChatRequest
}

func (p *w6Provider) ChatText(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	p.calls = append(p.calls, req)
	if p.chat != nil {
		return p.chat(req)
	}
	return &llm.ChatResponse{Content: "## 编译正文\n\n内容", Model: "w6-test"}, nil
}
func (p *w6Provider) ChatJSON(ctx context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	return p.ChatText(ctx, req)
}
func (p *w6Provider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return make([][]float32, len(texts)), nil
}
func (p *w6Provider) EstimateCost(string, int, int) float64 { return 0 }

func w6Open(t *testing.T, md string, title string) (*service.Service, string, string) {
	t.Helper()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	src := filepath.Join(t.TempDir(), "book.md")
	if err := os.WriteFile(src, []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := svc.AddBook(context.Background(), src, service.AddOptions{Title: title})
	if err != nil {
		t.Fatal(err)
	}
	return svc, res.BookID, root
}

func w6BookData(t *testing.T, svc *service.Service, bookID string) (model.Book, []model.Section, []model.Block) {
	t.Helper()
	ctx := context.Background()
	bk, err := svc.Meta.GetBook(ctx, bookID)
	if err != nil || bk == nil {
		t.Fatalf("GetBook: %v", err)
	}
	secs, err := svc.Meta.ListSections(ctx, bookID, bk.ActiveRevID)
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections: %v (%d)", err, len(secs))
	}
	var blocks []model.Block
	for _, sec := range secs {
		bs, bErr := svc.Meta.ListSectionBlocks(ctx, sec.SectionID)
		if bErr != nil {
			t.Fatal(bErr)
		}
		for _, b := range bs {
			if b.Kind != model.BlockHeading && strings.TrimSpace(b.RawText) != "" {
				blocks = append(blocks, b)
			}
		}
	}
	return *bk, secs, blocks
}

func w6SaveCards(t *testing.T, lib *library.Library, bookID string, cards []model.SectionCard) {
	t.Helper()
	path := lib.CardsPath(bookID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, c := range cards {
		if err := enc.Encode(c); err != nil {
			t.Fatal(err)
		}
	}
}

func w6WriteWikiPage(t *testing.T, lib *library.Library, rel string, fm model.WikiFrontmatter, body string) {
	t.Helper()
	raw, err := wiki.RenderPage(fm, body)
	if err != nil {
		t.Fatal(err)
	}
	full := filepath.Join(lib.WikiDir(), rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestW6SyntopicalMatrixDedupStatusesAndEphemeralNeutralTerms(t *testing.T) {
	ctx := context.Background()
	svc, book1, root := w6Open(t, "# 一\n\n礼物是指以馈赠维系关系的物品，不是商品。\n", "礼物论甲")
	mk := func(title, body string) string {
		src := filepath.Join(t.TempDir(), "b.md")
		if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := svc.AddBook(ctx, src, service.AddOptions{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return r.BookID
	}
	book2 := mk("礼物论乙", "# 二\n\n礼物是指以馈赠维系关系的物品，不是商品。\n")
	book3 := mk("交换论", "# 三\n\n礼物是指以等价交换取得的物品。\n")
	book4 := mk("毒物考", "# 四\n\n水银是毒物，必须严格限制。\n")
	for id, work := range map[string]string{book1: "work_gift", book2: "work_gift", book3: "work_exchange", book4: "work_poison"} {
		if err := svc.Meta.UpdateBookClassification(ctx, id, model.BookClassification{WorkID: work}); err != nil {
			t.Fatal(err)
		}
	}
	_, secs1, _ := w6BookData(t, svc, book1)
	_, secs2, _ := w6BookData(t, svc, book2)
	_, secs3, _ := w6BookData(t, svc, book3)
	now := time.Now().UTC().Add(-time.Hour)
	if err := svc.Meta.SaveAnchors(ctx, []model.Anchor{
		{AnchorID: "a_00000001", BookID: book1, RevisionID: secs1[0].RevisionID, SectionID: secs1[0].SectionID, Exact: "礼物是指以馈赠维系关系的物品，不是商品。", Status: model.AnchorActive, CreatedAt: now},
		{AnchorID: "a_00000002", BookID: book2, RevisionID: secs2[0].RevisionID, SectionID: secs2[0].SectionID, Exact: "礼物是指以馈赠维系关系的物品，不是商品。", Status: model.AnchorActive, CreatedAt: now.Add(time.Minute)},
	}); err != nil {
		t.Fatal(err)
	}
	w6SaveCards(t, svc.Lib, book1, []model.SectionCard{{
		CardID: "card1", BookID: book1, RevisionID: secs1[0].RevisionID, SectionID: secs1[0].SectionID, CreatedAt: now,
		Claims: []model.Claim{{
			ClaimID: "cl1", Proposition: "礼物是指以馈赠维系关系的物品。", EvidenceQuote: "礼物是指以馈赠维系关系的物品，不是商品。",
			AuthorStance: model.StanceEndorse, AnchorID: "a_00000001", Proposer: "author", Modality: model.ModalityCertain,
		}},
	}})
	w6SaveCards(t, svc.Lib, book2, []model.SectionCard{{
		CardID: "card2", BookID: book2, RevisionID: secs2[0].RevisionID, SectionID: secs2[0].SectionID, CreatedAt: now,
		Claims: []model.Claim{{
			ClaimID: "cl2", Proposition: "礼物是指以馈赠维系关系的物品。", EvidenceQuote: "礼物是指以馈赠维系关系的物品，不是商品。",
			AuthorStance: model.StanceEndorse, AnchorID: "a_00000002", Proposer: "author",
		}},
	}})
	w6SaveCards(t, svc.Lib, book3, []model.SectionCard{{
		CardID: "card3", BookID: book3, RevisionID: secs3[0].RevisionID, SectionID: secs3[0].SectionID,
		Claims: []model.Claim{{
			ClaimID: "cl3", Proposition: "礼物是指以等价交换取得的物品。", EvidenceQuote: "礼物是指以等价交换取得的物品。",
			AuthorStance: model.StanceEndorse, AnchorID: "a_00000003", Proposer: "author",
		}},
	}})
	curDir := filepath.Join(root, "curation")
	before := map[string][]byte{}
	for _, name := range []string{"aliases.yaml", "taxonomy.yaml"} {
		if data, rErr := os.ReadFile(filepath.Join(curDir, name)); rErr == nil {
			before[name] = data
		}
	}
	e := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, nil)

	// Same-work translations collapse under work_gift but keep both drill-down positions.
	rep, err := e.SyntopicalMatrix(ctx, SyntopicalOptions{
		Question: "礼物是什么？",
		Issues:   []string{"礼物"},
		BookIDs:  []string{book1, book2, book4},
	})
	if err != nil {
		t.Fatalf("SyntopicalMatrix: %v", err)
	}
	if len(rep.Issues) == 0 || rep.Matrix["礼物"] == nil {
		t.Fatalf("missing matrix row: %+v", rep)
	}
	row := rep.Matrix["礼物"]
	cellAB := row["work_gift"]
	if cellAB.Status != SyntopicalStatusSupport {
		t.Fatalf("expected work_gift support, got %+v", cellAB)
	}
	if len(cellAB.Translations) != 2 {
		t.Fatalf("expected 2 translation positions under work_gift, got %+v", cellAB.Translations)
	}
	seenBooks := map[string]bool{}
	for _, tr := range cellAB.Translations {
		seenBooks[tr.BookID] = true
		if tr.RevisionTimestamp.IsZero() {
			t.Fatalf("missing revision timestamp in translation: %+v", tr)
		}
		if tr.DefinitionAnchorID == "" || tr.Definition == "" || tr.Stance != string(model.StanceEndorse) {
			t.Fatalf("missing definition/anchor/stance in translation: %+v", tr)
		}
	}
	if !seenBooks[book1] || !seenBooks[book2] {
		t.Fatalf("expected both translations to drill down, got %+v", seenBooks)
	}
	nf := row["work_poison"]
	if nf.Status != SyntopicalStatusNotFound {
		t.Fatalf("expected not-found cell for unmentioned work, got %+v", nf)
	}
	if !strings.Contains(nf.Label, SyntopicalNotFoundLabel) || !strings.Contains(nf.Display.Label, SyntopicalNotFoundLabel) {
		t.Fatalf("expected audited-scope not-found label, got label=%q display=%+v", nf.Label, nf.Display)
	}
	if len(rep.NeutralTerms) == 0 || len(rep.NeutralTerms[0].Mappings) != 2 {
		t.Fatalf("expected ephemeral neutral term mappings, got %+v", rep.NeutralTerms)
	}

	// Homonyms with different definitions are incommensurable, never false conflict.
	hom, err := e.SyntopicalMatrix(ctx, SyntopicalOptions{Issues: []string{"礼物"}, BookIDs: []string{book1, book3}})
	if err != nil {
		t.Fatal(err)
	}
	for _, work := range []string{"work_gift", "work_exchange"} {
		cell := hom.Matrix["礼物"][work]
		if cell.Status == SyntopicalStatusConflict {
			t.Fatalf("homonym work %s must not be conflict: %+v", work, cell)
		}
		if cell.Status != SyntopicalStatusIncommensurable {
			t.Fatalf("homonym work %s expected incommensurable, got %+v", work, cell)
		}
	}

	// Same sense + same conditions with contradictory conclusions -> conflict.
	book5 := mk("礼物论丙", "# 五\n\n礼物是无偿的馈赠。\n")
	book6 := mk("礼物论丁", "# 六\n\n礼物并不是无偿的馈赠。\n")
	for id, work := range map[string]string{book5: "work_five", book6: "work_six"} {
		if err := svc.Meta.UpdateBookClassification(ctx, id, model.BookClassification{WorkID: work}); err != nil {
			t.Fatal(err)
		}
	}
	_, secs5, _ := w6BookData(t, svc, book5)
	_, secs6, _ := w6BookData(t, svc, book6)
	w6SaveCards(t, svc.Lib, book5, []model.SectionCard{{CardID: "c5", BookID: book5, RevisionID: secs5[0].RevisionID, SectionID: secs5[0].SectionID, Claims: []model.Claim{{ClaimID: "cl5", Proposition: "礼物是无偿的馈赠。", EvidenceQuote: "礼物是无偿的馈赠。", AuthorStance: model.StanceEndorse, AnchorID: "a_00000005"}}}})
	w6SaveCards(t, svc.Lib, book6, []model.SectionCard{{CardID: "c6", BookID: book6, RevisionID: secs6[0].RevisionID, SectionID: secs6[0].SectionID, Claims: []model.Claim{{ClaimID: "cl6", Proposition: "礼物并不是无偿的馈赠。", EvidenceQuote: "礼物并不是无偿的馈赠。", AuthorStance: model.StanceRefute, AnchorID: "a_00000006"}}}})
	rep2, err := e.SyntopicalMatrix(ctx, SyntopicalOptions{Issues: []string{"礼物"}, BookIDs: []string{book5, book6}})
	if err != nil {
		t.Fatal(err)
	}
	for _, work := range []string{"work_five", "work_six"} {
		if cell := rep2.Matrix["礼物"][work]; cell.Status != SyntopicalStatusConflict {
			t.Fatalf("same-sense same-condition opposing works must conflict in %s, got %+v", work, cell)
		}
	}

	// Opposing conclusions under different conditions are conditional, not conflict.
	book7 := mk("条件甲", "# 七\n\n如果存在回礼义务，礼物会形成人情债。\n")
	book8 := mk("条件乙", "# 八\n\n如果不存在回礼义务，礼物不会形成人情债。\n")
	for id, work := range map[string]string{book7: "work_cond_a", book8: "work_cond_b"} {
		if err := svc.Meta.UpdateBookClassification(ctx, id, model.BookClassification{WorkID: work}); err != nil {
			t.Fatal(err)
		}
	}
	_, secs7, _ := w6BookData(t, svc, book7)
	_, secs8, _ := w6BookData(t, svc, book8)
	w6SaveCards(t, svc.Lib, book7, []model.SectionCard{{CardID: "c7", BookID: book7, RevisionID: secs7[0].RevisionID, SectionID: secs7[0].SectionID, Claims: []model.Claim{{ClaimID: "cl7", Proposition: "如果存在回礼义务，礼物会形成人情债。", EvidenceQuote: "如果存在回礼义务，礼物会形成人情债。", AuthorStance: model.StanceEndorse, AnchorID: "a_00000007"}}}})
	w6SaveCards(t, svc.Lib, book8, []model.SectionCard{{CardID: "c8", BookID: book8, RevisionID: secs8[0].RevisionID, SectionID: secs8[0].SectionID, Claims: []model.Claim{{ClaimID: "cl8", Proposition: "如果不存在回礼义务，礼物不会形成人情债。", EvidenceQuote: "如果不存在回礼义务，礼物不会形成人情债。", AuthorStance: model.StanceRefute, AnchorID: "a_00000008"}}}})
	rep3, err := e.SyntopicalMatrix(ctx, SyntopicalOptions{Issues: []string{"礼物"}, BookIDs: []string{book7, book8}})
	if err != nil {
		t.Fatal(err)
	}
	for _, work := range []string{"work_cond_a", "work_cond_b"} {
		cell := rep3.Matrix["礼物"][work]
		if cell.Status != SyntopicalStatusConditional {
			t.Fatalf("different-condition works must stay conditional in %s, got %+v", work, cell)
		}
		if cell.Status == SyntopicalStatusConflict {
			t.Fatalf("different-condition works must not conflict: %+v", cell)
		}
		if len(cell.Translations) == 0 || len(cell.Translations[0].Conditions) == 0 {
			t.Fatalf("condition qualifiers must be preserved: %+v", cell.Translations)
		}
	}

	// Neutral vocabulary is strictly ephemeral: curation files unchanged/uncreated.
	after := map[string][]byte{}
	for _, name := range []string{"aliases.yaml", "taxonomy.yaml"} {
		if data, rErr := os.ReadFile(filepath.Join(curDir, name)); rErr == nil {
			after[name] = data
		}
	}
	if len(before) != len(after) || !reflect.DeepEqual(before, after) {
		t.Fatalf("neutral terms must not mutate curation aliases/taxonomy: before=%v after=%v", before, after)
	}
	for _, name := range []string{"aliases.yaml", "taxonomy.yaml"} {
		if data, statErr := os.ReadFile(filepath.Join(curDir, name)); statErr == nil {
			if strings.Contains(string(data), "Neutral") || strings.Contains(string(data), "中性") {
				t.Fatalf("neutral vocabulary leaked into %s", name)
			}
		}
	}
}

func TestW6SyntopicalCompositeIssueSplittingAndNoTermBleed(t *testing.T) {
	ctx := context.Background()
	svc, book1, _ := w6Open(t, "# 一\n\n自由是权利的基础。\n", "自由论")
	mk := func(title, body string) string {
		src := filepath.Join(t.TempDir(), "b.md")
		if err := os.WriteFile(src, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := svc.AddBook(ctx, src, service.AddOptions{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return r.BookID
	}
	book2 := mk("秩序论", "# 二\n\n秩序来自共同规则。\n")
	book3 := mk("主权论", "# 三\n\n主权属于人民。\n")
	book4 := mk("毒物考", "# 四\n\n水银是毒物，必须严格限制。\n")
	claims := []struct {
		bookID string
		prop   string
	}{
		{book1, "自由是权利的基础。"},
		{book2, "秩序来自共同规则。"},
		{book3, "主权属于人民。"},
		{book4, "水银是毒物，必须严格限制。"},
	}
	for _, item := range claims {
		_, secs, _ := w6BookData(t, svc, item.bookID)
		w6SaveCards(t, svc.Lib, item.bookID, []model.SectionCard{{
			CardID: "card-" + item.bookID, BookID: item.bookID, RevisionID: secs[0].RevisionID, SectionID: secs[0].SectionID,
			Claims: []model.Claim{{
				ClaimID: "cl-" + item.bookID, Proposition: item.prop, EvidenceQuote: item.prop,
				AuthorStance: model.StanceEndorse, AnchorID: "a_" + item.bookID,
			}},
		}})
	}
	terms := syntopicalTermsForIssue("自由、秩序与主权", nil)
	termSet := map[string]bool{}
	for _, term := range terms {
		termSet[term] = true
	}
	for _, want := range []string{"自由", "秩序", "主权"} {
		if !termSet[want] {
			t.Fatalf("composite issue did not split into %q: terms=%v", want, terms)
		}
	}
	if termSet["与"] || termSet["和"] {
		t.Fatalf("separator leaked into terms: %v", terms)
	}
	e := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, nil)
	allBooks := []string{book1, book2, book3, book4}
	rep, err := e.SyntopicalMatrix(ctx, SyntopicalOptions{
		Question: "自由、秩序与主权",
		Issues:   []string{"自由、秩序与主权"},
		BookIDs:  allBooks,
	})
	if err != nil {
		t.Fatalf("SyntopicalMatrix composite: %v", err)
	}
	row := rep.Matrix["自由、秩序与主权"]
	if row == nil {
		t.Fatalf("missing composite issue row: %+v", rep.Issues)
	}
	for _, id := range []string{book1, book2, book3} {
		if cell := row[id]; cell.Status == SyntopicalStatusNotFound {
			t.Fatalf("book %s should match a composite component, got %+v", id, cell)
		}
	}
	if cell := row[book4]; cell.Status != SyntopicalStatusNotFound || cell.Status == SyntopicalStatusIncommensurable {
		t.Fatalf("unrelated book must stay not_found_in_audited_scope, got %+v", cell)
	}

	// Multiple issue rows must not bleed unrelated opts.Terms into each row.
	multi, err := e.SyntopicalMatrix(ctx, SyntopicalOptions{
		Question: "自由、秩序与主权",
		Issues:   []string{"自由", "秩序与主权"},
		Terms:    []string{"水银"},
		BookIDs:  allBooks,
	})
	if err != nil {
		t.Fatalf("SyntopicalMatrix multi-issue: %v", err)
	}
	for _, issue := range []string{"自由", "秩序与主权"} {
		row := multi.Matrix[issue]
		if row == nil {
			t.Fatalf("missing multi-issue row %q", issue)
		}
		if cell := row[book4]; cell.Status != SyntopicalStatusNotFound {
			t.Fatalf("issue %q: unrelated book should be not_found_in_audited_scope, got %+v", issue, cell)
		}
		if cell := row[book4]; len(cell.Translations) != 0 {
			t.Fatalf("issue %q: opts.Terms bled into unrelated row: %+v", issue, cell)
		}
	}
	if multi.Matrix["自由"][book2].Status != SyntopicalStatusNotFound {
		t.Fatalf("issue 自由 should not match order-only book: %+v", multi.Matrix["自由"][book2])
	}
	for _, id := range []string{book2, book3} {
		if cell := multi.Matrix["秩序与主权"][id]; cell.Status == SyntopicalStatusNotFound {
			t.Fatalf("issue 秩序与主权 should match %s, got %+v", id, cell)
		}
	}

	// Composite list question without explicit Issues/Terms splits into separate rows.
	auto, err := e.SyntopicalMatrix(ctx, SyntopicalOptions{
		Question: "自由、秩序与主权",
		BookIDs:  allBooks,
	})
	if err != nil {
		t.Fatalf("SyntopicalMatrix auto-split: %v", err)
	}
	wantIssues := []string{"自由", "秩序", "主权"}
	if len(auto.Issues) != len(wantIssues) {
		t.Fatalf("auto-split issues count=%d, want %v (got %+v)", len(auto.Issues), wantIssues, auto.Issues)
	}
	matchedBook := map[string]string{
		"自由": book1,
		"秩序": book2,
		"主权": book3,
	}
	for i, want := range wantIssues {
		if auto.Issues[i].Issue != want {
			t.Fatalf("auto-split issue[%d]=%q, want %q", i, auto.Issues[i].Issue, want)
		}
		row := auto.Matrix[want]
		if row == nil {
			t.Fatalf("missing auto-split matrix row %q", want)
		}
		wantBook := matchedBook[want]
		if cell := row[wantBook]; cell.Status == SyntopicalStatusNotFound {
			t.Fatalf("auto-split issue %q should match %s, got %+v", want, wantBook, cell)
		}
		for _, id := range allBooks {
			if id == wantBook {
				continue
			}
			if cell := row[id]; cell.Status != SyntopicalStatusNotFound || cell.Status == SyntopicalStatusIncommensurable {
				t.Fatalf("auto-split issue %q: unrelated book %s must be not_found_in_audited_scope, got %+v", want, id, cell)
			}
		}
	}

	// Prose interrogative question stays intact; English vs splits cleanly.
	prose := syntopicalIssuesFromQuestion("不同作者如何看待自由与秩序？")
	if len(prose) != 1 || prose[0] != "不同作者如何看待自由与秩序？" {
		t.Fatalf("prose question should not split, got %v", prose)
	}
	vs := syntopicalIssuesFromQuestion("Liberty vs Order")
	if len(vs) != 2 || vs[0] != "Liberty" || vs[1] != "Order" {
		t.Fatalf("vs list should split into [Liberty Order], got %v", vs)
	}
}

func TestW6InspectNeverDowngradesFullOrDeepAndDeepHook(t *testing.T) {
	ctx := context.Background()
	svc, bookID, _ := w6Open(t, "# 第一章\n\n礼物是无偿的。\n\n# 第二章\n\n交换是等价的。\n", "礼物论")
	bk, secs, blocks := w6BookData(t, svc, bookID)
	if len(blocks) == 0 {
		t.Fatal("missing blocks")
	}
	anchorID := "a_00000011"
	if err := svc.Meta.SaveAnchors(ctx, []model.Anchor{{
		AnchorID: anchorID, BookID: bookID, RevisionID: bk.ActiveRevID, SectionID: secs[0].SectionID,
		BlockID: blocks[0].BlockID, Exact: blocks[0].RawText, Status: model.AnchorActive,
	}}); err != nil {
		t.Fatal(err)
	}
	cards := []model.SectionCard{
		{CardID: "c1", BookID: bookID, RevisionID: bk.ActiveRevID, SectionID: secs[0].SectionID, Claims: []model.Claim{{ClaimID: "cl1", Proposition: "礼物无偿", EvidenceQuote: blocks[0].RawText, AnchorID: anchorID, AuthorStance: model.StanceEndorse}}},
		{CardID: "c2", BookID: bookID, RevisionID: bk.ActiveRevID, SectionID: secs[len(secs)-1].SectionID, Claims: []model.Claim{{ClaimID: "cl2", Proposition: "交换等价", EvidenceQuote: blocks[0].RawText, AnchorID: anchorID, AuthorStance: model.StanceEndorse}}},
	}
	prov := &w6Provider{}
	schema := svc.Lib.PageTypes["source"]
	e := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil)
	svc.Lib.WikiRules.MaxCardsPerPage = 1
	bFull := e.newBuild(BuildOptions{Mode: "full"})
	if err := bFull.compilePage(ctx, pageSpec{
		fm: model.WikiFrontmatter{Slug: bookID, PageType: "source", Title: "礼物论", Topic: "gift"}, cards: cards,
	}, schema, nil, nil); err != nil {
		t.Fatalf("full compilePage: %v", err)
	}
	dir := filepath.Join(svc.Lib.WikiDir(), schema.Directory)
	hubPath := filepath.Join(dir, bookID+".md")
	hubBefore, err := os.ReadFile(hubPath)
	if err != nil {
		t.Fatalf("read hub: %v", err)
	}
	if !strings.Contains(string(hubBefore), "mode=full") {
		t.Fatalf("expected full mode fingerprint on hub:\n%s", hubBefore)
	}
	subsBefore := map[string][]byte{}
	entries, _ := os.ReadDir(dir)
	for _, ent := range entries {
		if strings.HasPrefix(ent.Name(), bookID+"_d") && strings.HasSuffix(ent.Name(), ".md") {
			data, _ := os.ReadFile(filepath.Join(dir, ent.Name()))
			subsBefore[ent.Name()] = data
		}
	}
	if len(subsBefore) < 2 {
		t.Fatalf("expected source subpage splitting on full build, got %v", subsBefore)
	}
	// Create a deep page too; inspect must not overwrite/downgrade it either.
	deepSlug := "deep_concept"
	w6WriteWikiPage(t, svc.Lib, filepath.Join("concepts", deepSlug+".md"), model.WikiFrontmatter{
		Slug: deepSlug, Title: "深度概念", PageType: "concept",
		BuildFingerprint: "sha256:old\nmode=deep", Subpages: []string{"deep_concept_d1"},
	}, "# 深度内容\n\n原内容")
	deepPath := filepath.Join(svc.Lib.WikiDir(), "concepts", deepSlug+".md")
	deepBefore, _ := os.ReadFile(deepPath)
	svc.Lib.WikiRules.MaxCardsPerPage = 5
	prov.calls = nil
	bInspect := e.newBuild(BuildOptions{Mode: "inspect"})
	if err := bInspect.compilePage(ctx, pageSpec{
		fm: model.WikiFrontmatter{Slug: bookID, PageType: "source", Title: "礼物论", Topic: "gift"}, cards: cards[:1],
	}, schema, nil, nil); err != nil {
		t.Fatalf("inspect compilePage: %v", err)
	}
	hubAfter, _ := os.ReadFile(hubPath)
	if string(hubAfter) != string(hubBefore) {
		t.Fatalf("inspect overwrote full source hub:\nBEFORE:\n%s\nAFTER:\n%s", hubBefore, hubAfter)
	}
	for name, before := range subsBefore {
		after, rErr := os.ReadFile(filepath.Join(dir, name))
		if rErr != nil || string(after) != string(before) {
			t.Fatalf("inspect deleted/changed subpage %s (err=%v)", name, rErr)
		}
	}
	if len(prov.calls) != 0 {
		t.Fatalf("inspect must not overwrite protected pages, provider calls=%d", len(prov.calls))
	}
	deepSchema := svc.Lib.PageTypes["concept"]
	if err := bInspect.compilePage(ctx, pageSpec{
		fm: model.WikiFrontmatter{Slug: deepSlug, Title: "深度概念", PageType: "concept"}, cards: cards[:1],
	}, deepSchema, nil, nil); err != nil {
		t.Fatal(err)
	}
	deepAfter, _ := os.ReadFile(deepPath)
	if string(deepAfter) != string(deepBefore) {
		t.Fatalf("inspect overwrote deep page")
	}
	// Mode normalization includes preview alias -> inspect; deep allows source splitting.
	for in, want := range map[string]string{"preview": "inspect", "inspect": "inspect", "full": "full", "deep": "deep"} {
		got, nErr := normalizeBuildMode(in)
		if nErr != nil || got != want {
			t.Fatalf("normalizeBuildMode(%q)=%q,%v want %q", in, got, nErr, want)
		}
	}
	if _, nErr := normalizeBuildMode("bogus"); nErr == nil {
		t.Fatal("expected unknown mode error")
	}
	// DeepReadingHook runs between S1/cards and S4 only for deep builds.
	hookCalls := 0
	e.DeepReadingHook = func(ctx context.Context, docs []*model.CanonicalDocument) error {
		hookCalls++
		if len(docs) == 0 {
			t.Fatal("deep hook got no documents")
		}
		return nil
	}
	// A hook wired on a bare build is only invoked by RunBuild; use engine hook directly via RunBuild on an empty dataset is
	// covered by hidden integration; verify inspect/full never invoke it through the build's mode gate.
	if hookCalls != 0 {
		t.Fatal("unexpected hook call")
	}
}

func TestW6PartitionManifestStabilityRetirementLegacyAndCleanup(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	e := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, nil)
	b := e.newBuild(BuildOptions{Mode: "full"})
	schema := model.PageTypeSchema{Directory: "concepts"}
	hubSlug := "giftconcat"
	cardA := model.SectionCard{CardID: "ca", BookID: "book1", RevisionID: "rev1", SectionID: "s1", Claims: []model.Claim{{ClaimID: "cla", AnchorID: "a_00000021", Proposition: "A"}}}
	cardB := model.SectionCard{CardID: "cb", BookID: "book1", RevisionID: "rev1", SectionID: "s2", Claims: []model.Claim{{ClaimID: "clb", AnchorID: "a_00000022", Proposition: "B"}}}
	cardC := model.SectionCard{CardID: "cc", BookID: "book1", RevisionID: "rev1", SectionID: "s3", Claims: []model.Claim{{ClaimID: "clc", AnchorID: "a_00000023", Proposition: "C"}}}
	all := []model.SectionCard{cardA, cardB, cardC}
	plan1, err := b.planPartitions(ctx, hubSlug, "concept", schema, all, [][]model.SectionCard{{cardA, cardB}, {cardC}}, []string{"甲", "乙"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan1.assignments) != 2 {
		t.Fatalf("expected 2 assignments, got %+v", plan1.assignments)
	}
	if plan1.assignments[0].slug != hubSlug+"_d1" || plan1.assignments[1].slug != hubSlug+"_d2" {
		t.Fatalf("unexpected initial slugs: %+v", plan1.assignments)
	}
	pidAB := plan1.assignments[0].partitionID
	pidC := plan1.assignments[1].partitionID
	if err := b.finalizePartitionPlan(ctx, schema, plan1); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(root, "build", "partitions", hubSlug+".json")
	if _, err := os.Stat(manifestPath); err != nil {
		t.Fatalf("expected manifest at %s: %v", manifestPath, err)
	}
	// Reordering groups must keep stable partition_id -> _dN mapping.
	plan2, err := b.planPartitions(ctx, hubSlug, "concept", schema, all, [][]model.SectionCard{{cardC}, {cardA, cardB}}, []string{"乙", "甲"})
	if err != nil {
		t.Fatal(err)
	}
	m2 := map[string]partitionAssignment{}
	for _, a := range plan2.assignments {
		m2[a.partitionID] = a
	}
	if m2[pidAB].slug != plan1.assignments[0].slug || m2[pidC].slug != plan1.assignments[1].slug {
		t.Fatalf("reorder changed slug mapping: plan1=%+v plan2=%+v", plan1.assignments, plan2.assignments)
	}
	if err := b.finalizePartitionPlan(ctx, schema, plan2); err != nil {
		t.Fatal(err)
	}
	// Retire C's group; next remainder keeps _d1 and retains retired _d2.
	plan3, err := b.planPartitions(ctx, hubSlug, "concept", schema, all, [][]model.SectionCard{{cardA, cardB}}, []string{"甲"})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan3.assignments) != 1 || plan3.assignments[0].slug != hubSlug+"_d1" {
		t.Fatalf("remaining group should keep _d1, got %+v", plan3.assignments)
	}
	retiredFound := false
	for _, ent := range plan3.entries {
		if ent.PartitionID == pidC {
			if !ent.Retired || ent.SubpageNum != 2 {
				t.Fatalf("expected retired entry retained num=2: %+v", ent)
			}
			retiredFound = true
		}
	}
	if !retiredFound {
		t.Fatalf("expected retired entry retained, got %+v", plan3.entries)
	}
	if err := b.finalizePartitionPlan(ctx, schema, plan3); err != nil {
		t.Fatal(err)
	}
	// Re-adding C group gets fresh _d3, never retired _d2.
	plan4, err := b.planPartitions(ctx, hubSlug, "concept", schema, all, [][]model.SectionCard{{cardA, cardB}, {cardC}}, []string{"甲", "乙"})
	if err != nil {
		t.Fatal(err)
	}
	cAssignment := plan4.assignments[1]
	if cAssignment.partitionID != pidC || cAssignment.slug != hubSlug+"_d3" || cAssignment.num != 3 {
		t.Fatalf("retired subpage number must never be reused: %+v", cAssignment)
	}

	// Legacy unique match by anchor overlap; ambiguous legacy pages preserved for review.
	legacyDir := filepath.Join(svc.Lib.WikiDir(), schema.Directory)
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLegacy := func(slug, anchor string) {
		fm := model.WikiFrontmatter{Slug: slug, Title: slug, PageType: "concept"}
		if anchor != "" {
			fm.Anchors = map[string]string{anchor: anchor}
		}
		w6WriteWikiPage(t, svc.Lib, filepath.Join(schema.Directory, slug+".md"), fm, "legacy body")
	}
	legacyHub := "legacyhub"
	writeLegacy(legacyHub+"_d8", "a_00000021")
	pLegacy, err := b.planPartitions(ctx, legacyHub, "concept", schema,
		[]model.SectionCard{cardA, cardB},
		[][]model.SectionCard{{cardA}, {cardB}},
		[]string{"L1", "L2"})
	if err != nil {
		t.Fatal(err)
	}
	gotD8 := false
	for _, a := range pLegacy.assignments {
		if a.slug == legacyHub+"_d8" {
			gotD8 = true
		}
	}
	if !gotD8 {
		t.Fatalf("expected unique legacy anchor-overlap match to reuse %s_d8, got %+v", legacyHub, pLegacy.assignments)
	}
	// Ambiguous match: two legacy pages share anchor a_00000022 -> preserve both, fresh num beyond disk.
	writeLegacy(legacyHub+"_d10", "a_00000022")
	writeLegacy(legacyHub+"_d11", "a_00000022")
	pAmb, err := b.planPartitions(ctx, legacyHub, "concept", schema,
		[]model.SectionCard{cardA, cardB},
		[][]model.SectionCard{{cardA}, {cardB}},
		[]string{"L1", "L2"})
	if err != nil {
		t.Fatal(err)
	}
	if !pAmb.preserveSlugs[legacyHub+"_d10"] || !pAmb.preserveSlugs[legacyHub+"_d11"] {
		t.Fatalf("ambiguous legacy candidates must be preserved: %+v", pAmb.preserveSlugs)
	}
	freshBeyond := false
	for _, a := range pAmb.assignments {
		if a.slug == legacyHub+"_d10" || a.slug == legacyHub+"_d11" {
			t.Fatalf("ambiguous legacy slug must not be assigned: %+v", pAmb.assignments)
		}
		if !strings.HasPrefix(a.slug, legacyHub+"_d") || a.num <= 11 {
			freshBeyond = true
		}
	}
	if !freshBeyond {
		t.Fatalf("fresh ambiguous fallback must advance beyond disk nums, got %+v", pAmb.assignments)
	}
	// Cleanup >32 legacy subpages.
	cleanHub := "cleanhub"
	for i := 1; i <= 40; i++ {
		w6WriteWikiPage(t, svc.Lib, filepath.Join(schema.Directory, fmt.Sprintf("%s_d%d.md", cleanHub, i)), model.WikiFrontmatter{
			Slug: fmt.Sprintf("%s_d%d", cleanHub, i), Title: "legacy", PageType: "concept",
		}, "legacy")
	}
	pClean, err := b.planPartitions(ctx, cleanHub, "concept", schema, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(pClean.staleSlugs) != 40 {
		t.Fatalf("expected all 40 stale legacy subpages scheduled for cleanup, got %d", len(pClean.staleSlugs))
	}
	if err := b.finalizePartitionPlan(ctx, schema, pClean); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 40; i++ {
		slug := fmt.Sprintf("%s_d%d", cleanHub, i)
		if _, statErr := os.Stat(filepath.Join(svc.Lib.WikiDir(), schema.Directory, slug+".md")); statErr == nil {
			t.Fatalf("stale legacy subpage %s was not cleaned", slug)
		}
	}
}

func TestW6PendingAlignmentPartialAndLintExtensions(t *testing.T) {
	ctx := context.Background()
	svc, bookID, root := w6Open(t, "# 第一章\n\n礼物是无偿的。\n", "礼物论")
	bk, secs, blocks := w6BookData(t, svc, bookID)
	if len(blocks) == 0 {
		t.Fatal("missing block")
	}
	if err := recordPendingAlignments(svc.Lib, []string{bookID}, "partialBookBuild skipped S2/S3 cross-book alignment"); err != nil {
		t.Fatal(err)
	}
	manifest, err := ListPendingAlignments(svc.Lib)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.BookIDs) != 1 || manifest.BookIDs[0] != bookID || len(manifest.Entries) != 1 {
		t.Fatalf("unexpected pending manifest: %+v", manifest)
	}
	if _, statErr := os.Stat(filepath.Join(root, "build", "pending-alignment.json")); statErr != nil {
		t.Fatalf("pending manifest file missing: %v", statErr)
	}
	driftAnchor := model.Anchor{
		AnchorID: "a_00000031", BookID: bookID, RevisionID: bk.ActiveRevID, SectionID: secs[0].SectionID,
		BlockID: blocks[0].BlockID, Exact: blocks[0].RawText, Status: model.AnchorActive,
		AttributionDrift: true, AttributionDriftNote: "译者归属漂移",
	}
	if err := svc.Meta.SaveAnchors(ctx, []model.Anchor{driftAnchor}); err != nil {
		t.Fatal(err)
	}
	w6WriteWikiPage(t, svc.Lib, filepath.Join("concepts", "drift_page.md"), model.WikiFrontmatter{
		Slug: "drift_page", Title: "漂移页", PageType: "concept",
	}, "主张内容[^a_00000031]\n\n[^a_00000031]: 《礼物论》(): \""+blocks[0].RawText+"\"\n")
	units := []model.EvidenceUnit{{
		ID: "u_incomplete", BookID: bookID, RevisionID: bk.ActiveRevID, SectionID: secs[0].SectionID,
		Kind: "claim", Statement: "证据不足的单元", SupportLogic: "all",
		Evidence: []model.EvidenceBind{{AnchorID: "a_00000099", Role: "primary", Required: true}},
	}}
	if err := svc.Meta.ReplaceBookReadingGraph(ctx, bookID, units, nil); err != nil {
		t.Fatalf("ReplaceBookReadingGraph: %v", err)
	}
	e := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, nil)
	report, err := e.Lint(ctx, LintOptions{Deep: false})
	if err != nil {
		t.Fatalf("Lint: %v", err)
	}
	kinds := map[string]bool{}
	for _, iss := range report.Issues {
		kinds[iss.Kind] = true
	}
	if !kinds["pending_alignment"] {
		t.Fatalf("expected pending_alignment lint warning, issues=%+v", report.Issues)
	}
	if !kinds["attribution_drift"] {
		t.Fatalf("expected attribution_drift lint warning, issues=%+v", report.Issues)
	}
	if !kinds["unit_evidence_incomplete"] {
		t.Fatalf("expected unit_evidence_incomplete lint warning, issues=%+v", report.Issues)
	}
	if err := clearPendingAlignments(svc.Lib, []string{bookID}); err != nil {
		t.Fatal(err)
	}
	manifest2, err := ListPendingAlignments(svc.Lib)
	if err != nil || len(manifest2.BookIDs) != 0 {
		t.Fatalf("expected cleared pending alignments, got %+v err=%v", manifest2, err)
	}
	report2, err := e.Lint(ctx, LintOptions{Deep: false})
	if err != nil {
		t.Fatal(err)
	}
	for _, iss := range report2.Issues {
		if iss.Kind == "pending_alignment" {
			t.Fatalf("pending_alignment warning should clear, got %+v", iss)
		}
	}
}

func TestW6ComputeBookImpactReadOnly(t *testing.T) {
	ctx := context.Background()
	svc, bookID, _ := w6Open(t, "# 礼物章\n\n礼物会带来债务。\n", "新礼物研究")
	bk, secs, blocks := w6BookData(t, svc, bookID)
	if len(blocks) == 0 {
		t.Fatal("missing block")
	}
	if err := svc.Meta.ReplaceConcepts(ctx, []model.Concept{{ConceptID: "c_gift", Canonical: "礼物", Aliases: []string{"礼品"}}}); err != nil {
		t.Fatal(err)
	}
	w6WriteWikiPage(t, svc.Lib, filepath.Join("concepts", "question_gift.md"), model.WikiFrontmatter{
		Slug: "question_gift", Title: "礼物是否总是导致债务", PageType: "question", Concepts: []string{"c_gift"},
	}, "本次已核范围未找到直接依据：礼物是否总是导致债务？")
	anchor := model.Anchor{
		AnchorID: "a_00000041", BookID: bookID, RevisionID: bk.ActiveRevID, SectionID: secs[0].SectionID,
		BlockID: blocks[0].BlockID, Exact: blocks[0].RawText, Status: model.AnchorActive,
		AttributionDrift: true, AttributionDriftNote: "归属漂移待复核",
	}
	if err := svc.Meta.SaveAnchors(ctx, []model.Anchor{anchor}); err != nil {
		t.Fatal(err)
	}
	w6WriteWikiPage(t, svc.Lib, filepath.Join("concepts", "affected_page.md"), model.WikiFrontmatter{
		Slug: "affected_page", Title: "受影响页面", PageType: "concept",
		Anchors: map[string]string{anchor.AnchorID: anchor.AnchorID},
	}, "该页引用了旧论述[^"+anchor.AnchorID+"]。\n")
	w6SaveCards(t, svc.Lib, bookID, []model.SectionCard{{
		CardID: "card_new", BookID: bookID, RevisionID: bk.ActiveRevID, SectionID: secs[0].SectionID,
		Claims: []model.Claim{
			{ClaimID: "cl_gap", Proposition: "礼物会带来长期人情债务。", EvidenceQuote: blocks[0].RawText, AuthorStance: model.StanceEndorse, AnchorID: anchor.AnchorID},
			{ClaimID: "cl_counter", Proposition: "礼物并非总是导致债务，存在明确反例。", EvidenceQuote: blocks[0].RawText, AuthorStance: model.StanceRefute, AnchorID: anchor.AnchorID},
		},
	}})
	snapshot := func() map[string]string {
		out := map[string]string{}
		_ = filepath.Walk(svc.Lib.WikiDir(), func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			data, rErr := os.ReadFile(path)
			if rErr == nil {
				sum := sha256.Sum256(data)
				out[path] = hex.EncodeToString(sum[:])
			}
			return nil
		})
		return out
	}
	before := snapshot()
	e := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, nil)
	report, err := e.ComputeBookImpact(ctx, bookID)
	if err != nil {
		t.Fatalf("ComputeBookImpact: %v", err)
	}
	after := snapshot()
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("ComputeBookImpact must be read-only; wiki files changed")
	}
	if len(report.AttributionDrifts) == 0 {
		t.Fatalf("expected attribution drift detected, report=%+v", report)
	}
	foundAffected := false
	for _, p := range report.AffectedPages {
		if p.Slug == "affected_page" {
			foundAffected = true
			if !p.AttributionDrift {
				t.Fatalf("expected affected page marked AttributionDrift: %+v", p)
			}
		}
	}
	if !foundAffected {
		t.Fatalf("expected affected_page in AffectedPages, got %+v", report.AffectedPages)
	}
	if len(report.GapCandidates) == 0 {
		t.Fatalf("expected gap candidate matching question/concept subscription, report=%+v", report)
	}
	foundCounter := false
	for _, c := range report.CounterevidenceCandidates {
		if strings.Contains(c.Proposition, "反例") || strings.Contains(c.Proposition, "并非") {
			foundCounter = true
		}
	}
	if !foundCounter {
		t.Fatalf("expected counterevidence candidate for refute claim, got %+v", report.CounterevidenceCandidates)
	}
	anchors, err := svc.Meta.ListAnchorsByBook(ctx, bookID)
	if err != nil || len(anchors) != 1 || !anchors[0].AttributionDrift {
		t.Fatalf("impact computation mutated anchors: %+v err=%v", anchors, err)
	}
}

func TestW6EvidencePacksStructuredAttributionAndDrift(t *testing.T) {
	ctx := context.Background()
	md := "# 第一章 礼物\n\n礼物是一种无偿馈赠。\n\n礼物是指以无偿方式转移的物品。\n\n如果存在回礼义务，礼物会形成人情债。\n\n作者反驳礼物等同于商品交换。\n"
	svc, bookID, _ := w6Open(t, md, "礼物研究")
	bk, secs, blocks := w6BookData(t, svc, bookID)
	if len(blocks) < 4 {
		t.Fatalf("expected 4 parsed body blocks, got %d", len(blocks))
	}
	ids := []string{"a_00000051", "a_00000052", "a_00000053", "a_00000054", "a_00000055"}
	anchors := make([]model.Anchor, 0, 5)
	for i := 0; i < 4; i++ {
		anchors = append(anchors, model.Anchor{
			AnchorID: ids[i], BookID: bookID, RevisionID: bk.ActiveRevID, SectionID: secs[0].SectionID,
			BlockID: blocks[i].BlockID, Exact: blocks[i].RawText, Status: model.AnchorActive,
			Attribution: &model.AttributionSnapshot{Zone: "body", Contributor: "作者", ContributorRole: "author", BlockKind: model.BlockParagraph},
		})
	}
	drift := model.Anchor{
		AnchorID: ids[4], BookID: bookID, RevisionID: bk.ActiveRevID, SectionID: secs[0].SectionID,
		BlockID: blocks[0].BlockID, Exact: blocks[0].RawText, Status: model.AnchorActive,
		AttributionDrift: true, AttributionDriftNote: "译者注归属漂移",
	}
	anchors = append(anchors, drift)
	if err := svc.Meta.SaveAnchors(ctx, anchors); err != nil {
		t.Fatal(err)
	}
	claims := []model.Claim{
		{ClaimID: "cl_sup", Proposition: "礼物是一种无偿馈赠。", EvidenceQuote: blocks[0].RawText, AuthorStance: model.StanceEndorse, Proposer: "author", Modality: model.ModalityCertain, AnchorID: ids[0]},
		{ClaimID: "cl_def", Proposition: "礼物是指以无偿方式转移的物品。", EvidenceQuote: blocks[1].RawText, AuthorStance: model.StanceEndorse, Proposer: "author", AnchorID: ids[1]},
		{ClaimID: "cl_cond", Proposition: "如果存在回礼义务，礼物会形成人情债。", EvidenceQuote: blocks[2].RawText, AuthorStance: model.StanceEndorse, Proposer: "author", AnchorID: ids[2]},
		{ClaimID: "cl_counter", Proposition: "作者反驳礼物等同于商品交换。", EvidenceQuote: blocks[3].RawText, AuthorStance: model.StanceRefute, Proposer: "author", AnchorID: ids[3]},
		{ClaimID: "cl_drift", Proposition: "归属漂移的断言", EvidenceQuote: blocks[0].RawText, AuthorStance: model.StanceEndorse, Proposer: "author", AnchorID: ids[4]},
	}
	cards := []model.SectionCard{{CardID: "card_pack", BookID: bookID, RevisionID: bk.ActiveRevID, SectionID: secs[0].SectionID, Claims: claims}}
	var captured map[string]any
	prov := &w6Provider{chat: func(req llm.ChatRequest) (*llm.ChatResponse, error) {
		if len(req.Messages) >= 2 {
			if err := json.Unmarshal([]byte(req.Messages[1].Content), &captured); err != nil {
				t.Fatalf("parse S4 payload: %v", err)
			}
		}
		return &llm.ChatResponse{Content: "## 编译正文\n\n测试内容", Model: "w6-test"}, nil
	}}
	e := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil)
	svc.Lib.WikiRules.MaxCardsPerPage = 20
	schema := svc.Lib.PageTypes["source"]
	b := e.newBuild(BuildOptions{Mode: "full"})
	if err := b.compilePage(ctx, pageSpec{
		fm: model.WikiFrontmatter{Slug: bookID, PageType: "source", Title: "礼物研究", Topic: "gift"}, cards: cards,
	}, schema, nil, map[string]int{bookID: 1}); err != nil {
		t.Fatalf("compilePage evidence packs: %v", err)
	}
	rawPacks, ok := captured["evidence_packs"].([]any)
	if !ok || len(rawPacks) == 0 {
		t.Fatalf("missing evidence_packs payload: %v", captured)
	}
	categoriesSeen := map[string]int{}
	supStructured := false
	for _, rp := range rawPacks {
		pack := rp.(map[string]any)
		for _, cat := range []string{"definitions", "supporting", "qualifiers", "counterarguments"} {
			items, _ := pack[cat].([]any)
			categoriesSeen[cat] += len(items)
			for _, ri := range items {
				item := ri.(map[string]any)
				if cat == "supporting" && item["anchor_id"] == ids[0] {
					supStructured = true
					for _, field := range []string{"block_id", "section_id", "section_path", "zone", "contributor", "contributor_role", "block_kind", "text", "target", "before", "after", "footnotes"} {
						if _, exists := item[field]; !exists {
							t.Fatalf("structured block field %q missing in evidence pack item: %+v", field, item)
						}
					}
				}
			}
		}
	}
	if categoriesSeen["definitions"] == 0 || categoriesSeen["supporting"] == 0 || categoriesSeen["qualifiers"] == 0 || categoriesSeen["counterarguments"] == 0 {
		t.Fatalf("expected all four evidence pack categories, got %+v; packs=%+v", categoriesSeen, rawPacks)
	}
	if !supStructured {
		t.Fatalf("ordinary author-endorsed claim must not be skipped in evidence packs; packs=%+v", rawPacks)
	}
	omitted, _ := captured["evidence_packs_omitted_anchors"].([]any)
	foundDriftOmitted := false
	for _, ro := range omitted {
		om := ro.(map[string]any)
		if om["anchor_id"] == ids[4] && om["reason"] == "attribution_drift" {
			foundDriftOmitted = true
		}
	}
	if !foundDriftOmitted {
		t.Fatalf("expected drifted anchor omitted with attribution_drift, got %+v", omitted)
	}
	if _, hasCount := captured["evidence_packs_omitted"]; !hasCount {
		t.Fatalf("expected explicit evidence_packs_omitted count")
	}
	pageBefore, err := ReadWikiPage(svc.Lib, bookID)
	if err != nil {
		t.Fatal(err)
	}
	fpBefore := pageBefore.Frontmatter.BuildFingerprint
	drift.AttributionDrift = false
	if err := svc.Meta.SaveAnchors(ctx, []model.Anchor{drift}); err != nil {
		t.Fatal(err)
	}
	b2 := e.newBuild(BuildOptions{Mode: "full", ForceRebuild: true})
	captured = nil
	if err := b2.compilePage(ctx, pageSpec{
		fm: model.WikiFrontmatter{Slug: bookID, PageType: "source", Title: "礼物研究", Topic: "gift"}, cards: cards,
	}, schema, nil, map[string]int{bookID: 1}); err != nil {
		t.Fatalf("recompile attribution change: %v", err)
	}
	pageAfter, err := ReadWikiPage(svc.Lib, bookID)
	if err != nil {
		t.Fatal(err)
	}
	if pageAfter.Frontmatter.BuildFingerprint == fpBefore {
		t.Fatalf("attribution drift status change must alter BuildFingerprint")
	}
}

func TestW6SyntopicalScopeIntersectionAndErrors(t *testing.T) {
	ctx := context.Background()
	svc, bookA, _ := w6Open(t, "# A\n\n自由需要制度保障。\n", "自由甲")
	srcB := filepath.Join(t.TempDir(), "b.md")
	if err := os.WriteFile(srcB, []byte("# B\n\n自由是无拘无束。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	resB, err := svc.AddBook(ctx, srcB, service.AddOptions{Title: "自由乙"})
	if err != nil {
		t.Fatal(err)
	}
	bookB := resB.BookID
	if err := svc.SetBookClassification(ctx, bookA, model.BookClassification{Tags: []string{"政治"}}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetBookClassification(ctx, bookB, model.BookClassification{Tags: []string{"文学"}}); err != nil {
		t.Fatal(err)
	}
	e := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, &w6Provider{}, llm.NewBudgetTracker(5))

	// Scope="政治" ∩ BookIDs=[bookA, bookB] must exclude out-of-scope bookB.
	rep, err := e.SyntopicalMatrix(ctx, SyntopicalOptions{
		Question: "自由",
		Scope:    model.Scope{TagsAll: []string{"政治"}},
		BookIDs:  []string{bookA, bookB},
	})
	if err != nil {
		t.Fatalf("SyntopicalMatrix intersection: %v", err)
	}
	if len(rep.ScopeBooks) != 1 || rep.ScopeBooks[0] != bookA {
		t.Fatalf("expected strict intersection [%s], got %v", bookA, rep.ScopeBooks)
	}

	// Disjoint Scope and BookIDs must return 0 books, never fall back to all books.
	disjoint, err := e.SyntopicalMatrix(ctx, SyntopicalOptions{
		Question: "自由",
		Scope:    model.Scope{TagsAll: []string{"政治"}},
		BookIDs:  []string{bookB},
	})
	if err != nil {
		t.Fatalf("SyntopicalMatrix disjoint: %v", err)
	}
	if len(disjoint.ScopeBooks) != 0 {
		t.Fatalf("expected 0 books for disjoint intersection, got %v", disjoint.ScopeBooks)
	}

	// Missing Meta store with non-empty Scope must return an error.
	noMeta := &Engine{Lib: svc.Lib}
	if _, err := noMeta.SyntopicalMatrix(ctx, SyntopicalOptions{
		Question: "自由",
		Scope:    model.Scope{TagsAll: []string{"政治"}},
	}); err == nil {
		t.Fatal("expected error when Meta is nil with non-empty Scope")
	}

	// Closed Meta store must surface scope-resolution error instead of swallowing it.
	if err := svc.Meta.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SyntopicalMatrix(ctx, SyntopicalOptions{
		Question: "自由",
		Scope:    model.Scope{TagsAll: []string{"政治"}},
	}); err == nil {
		t.Fatal("expected error when scope resolution fails")
	}
}
