package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/workspace"
)

func verifierQRefFromTool(content string) string {
	idx := strings.Index(content, "qref_")
	if idx < 0 {
		return ""
	}
	end := idx
	for end < len(content) {
		c := content[end]
		if c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			end++
			continue
		}
		break
	}
	return content[idx:end]
}

func TestPostAnswerVerifierSimpleLookupSkipsVerifierCall(t *testing.T) {
	ctx := context.Background()
	svc, bookID := setupTestLibrary(t)
	var answerQRef string
	prov := &scriptStreamProvider{
		step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			switch callIdx {
			case 0:
				return &llm.ChatResponse{
					Model:        "gpt-test",
					FinishReason: "tool_calls",
					ToolCalls: []llm.ToolCall{{
						ID:        "c1",
						Name:      "search_passages",
						Arguments: fmt.Sprintf(`{"query":"礼物","book_id":%q}`, bookID),
					}},
				}, nil
			case 1:
				last := req.Messages[len(req.Messages)-1]
				answerQRef = verifierQRefFromTool(last.Content)
				if answerQRef == "" {
					return nil, fmt.Errorf("expected qref from tool output, got %q", last.Content)
				}
				answer := fmt.Sprintf("礼物具有无偿性[^%s]。", answerQRef)
				if cb.OnTextDelta != nil {
					cb.OnTextDelta(answer)
				}
				return &llm.ChatResponse{Content: answer, Model: "gpt-test", FinishReason: "stop"}, nil
			default:
				return nil, fmt.Errorf("unexpected verifier call %d on simple factual lookup", callIdx)
			}
		},
	}
	res, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil).Run(ctx, RunRequest{Question: "礼物的本质是什么？"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.calls) != 2 {
		t.Fatalf("simple factual single-passage lookup must not call verifier, got %d calls", len(prov.calls))
	}
	if !strings.Contains(res.Answer, "礼物具有无偿性") || strings.Contains(res.Answer, "回答后核验") {
		t.Fatalf("unexpected answer for simple lookup: %q", res.Answer)
	}
}

func TestPostAnswerVerifierDroppedQualifierAndStanceInversion(t *testing.T) {
	ctx := context.Background()

	// Dropped conditional qualifier; model unparseable -> deterministic safety rail.
	provDrop := &scriptStreamProvider{step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
		return &llm.ChatResponse{Content: "not-json prose", Model: "gpt-test", FinishReason: "stop"}, nil
	}}
	vDrop := &PostAnswerVerifier{Provider: provDrop}
	evDrop := []VisibleEvidence{{
		Ref:        "[^a_cond123]",
		Kind:       "anchor",
		AnchorID:   "a_cond123",
		BookID:     "book_a",
		BookTitle:  "礼俗论",
		SectionID:  "sec_1",
		BlockID:    "blk_1",
		Zone:       "body",
		Quote:      "只有在熟人之间，礼物交换才会导致长期人情债。",
		BookAuthor: "某作者",
	}}
	res, err := vDrop.VerifyAnswer(ctx, "请比较两书对礼物交换的看法。", "在对照后可以断定，礼物交换必然导致长期人情债[^a_cond123]。", evDrop)
	if err != nil {
		t.Fatalf("VerifyAnswer dropped qualifier: %v", err)
	}
	if !res.Triggered || !res.Downgraded || !res.Quarantined {
		t.Fatalf("expected dropped qualifier trigger and downgrade, got %+v", res)
	}
	if len(res.Claims) != 1 || res.Claims[0].Verdict != VerdictContradicted {
		t.Fatalf("expected contradicted verdict for dropped qualifier, got %+v", res.Claims)
	}
	if res.Claims[0].rule != "dropped_qualifier" {
		t.Fatalf("expected dropped_qualifier rule, got %q (note=%q)", res.Claims[0].rule, res.Claims[0].Note)
	}
	if len(res.Claims[0].EvidenceScope.Refs) != 1 || res.Claims[0].EvidenceScope.Refs[0] != "[^a_cond123]" {
		t.Fatalf("expected visible evidence scope ref, got %+v", res.Claims[0].EvidenceScope)
	}
	if !strings.Contains(res.Answer, "核验降级") || !strings.Contains(res.Answer, "回答后核验") {
		t.Fatalf("expected downgrade marker and notice, got:\n%s", res.Answer)
	}
	if strings.Count(res.Answer, "[^") != 1 {
		t.Fatalf("verifier must not mint or fabricate citations, got:\n%s", res.Answer)
	}
	if strings.Contains(res.Answer, "最近") || strings.Contains(res.Answer, "反例是") {
		t.Fatalf("verifier must not fabricate counterarguments, got:\n%s", res.Answer)
	}

	// Stance inversion caught via structured model verdict.
	var verifierPrompt string
	provStance := &scriptStreamProvider{step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
		if len(req.Messages) >= 2 {
			verifierPrompt = req.Messages[1].Content
		}
		return &llm.ChatResponse{
			Content: `{"claims":[{"index":0,"claim":"相反，作者认为礼物就是商品交换[^a_stance1]","verdict":"contradicted","evidence_scope":["a_stance1"],"note":"回答把作者反对的立场倒转为支持"}]}`,
			Model:   "gpt-test", FinishReason: "stop",
		}, nil
	}}
	vStance := &PostAnswerVerifier{Provider: provStance}
	evStance := []VisibleEvidence{{
		Ref:        "[^a_stance1]",
		Kind:       "anchor",
		AnchorID:   "a_stance1",
		BookID:     "book_b",
		SectionID:  "sec_2",
		Zone:       "body",
		Quote:      "作者明确反对把礼物等同于商品交换。",
		BookAuthor: "某作者",
	}}
	res2, err := vStance.VerifyAnswer(ctx, "比较两书观点是否相反。", "相反，作者认为礼物就是商品交换[^a_stance1]。", evStance)
	if err != nil {
		t.Fatalf("VerifyAnswer stance inversion: %v", err)
	}
	if !res2.Triggered || !res2.ModelCalled {
		t.Fatalf("expected model verifier call, got %+v", res2)
	}
	if !strings.Contains(verifierPrompt, "作者明确反对把礼物等同于商品交换") || !strings.Contains(verifierPrompt, "ONLY") {
		t.Fatalf("verifier prompt must carry ONLY visible evidence, got:\n%s", verifierPrompt)
	}
	if len(res2.Claims) != 1 || res2.Claims[0].Verdict != VerdictContradicted {
		t.Fatalf("expected contradiction verdict, got %+v", res2.Claims)
	}
	if len(res2.Claims[0].EvidenceScope.Refs) != 1 || res2.Claims[0].EvidenceScope.Refs[0] != "[^a_stance1]" {
		t.Fatalf("expected evidence scope restricted to visible ref, got %+v", res2.Claims[0].EvidenceScope)
	}
	if !res2.Downgraded || !strings.Contains(res2.Answer, "核验降级") || !strings.Contains(res2.Answer, "[^a_stance1]") {
		t.Fatalf("expected downgraded answer retaining visible citation only, got:\n%s", res2.Answer)
	}
}

func TestPostAnswerVerifierUngroundedModelScopeCannotFabricate(t *testing.T) {
	ctx := context.Background()
	prov := &scriptStreamProvider{step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
		return &llm.ChatResponse{
			Content: `{"claims":[{"index":0,"verdict":"supported","evidence_scope":["a_not_visible"],"note":"model tried to ground outside visible evidence"}]}`,
			Model:   "gpt-test",
		}, nil
	}}
	v := &PostAnswerVerifier{Provider: prov}
	ev := []VisibleEvidence{{
		Ref: "[^a_visible]", Kind: "anchor", AnchorID: "a_visible", BookID: "book_c",
		Quote: "只有在明确约定后，交换才成立。",
	}}
	res, err := v.VerifyAnswer(ctx, "比较两书的条件限定。", "交换必然成立[^a_visible]。", ev)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Downgraded || len(res.Claims) != 1 {
		t.Fatalf("expected ungrounded/contradicted claim to downgrade, got %+v", res)
	}
	if res.Claims[0].Verdict == VerdictSupported {
		t.Fatalf("unsupported model verdict with invisible scope must not stay supported, got %+v", res.Claims[0])
	}
	for _, ref := range res.Claims[0].EvidenceScope.Refs {
		if ref == "a_not_visible" || strings.Contains(ref, "not_visible") {
			t.Fatalf("invisible/forged scope leaked into verdict: %+v", res.Claims[0].EvidenceScope)
		}
	}
}

func TestPostAnswerVerifierBoundedRereadAndBudget(t *testing.T) {
	ctx := context.Background()
	svc, bookID := setupTestLibrary(t)
	secs, err := svc.Meta.ListSections(ctx, bookID, "")
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections: %v", err)
	}
	blocks, err := svc.Meta.ListSectionBlocks(ctx, secs[0].SectionID)
	if err != nil {
		t.Fatal(err)
	}
	var body model.Block
	for _, b := range blocks {
		if b.Kind != model.BlockHeading && strings.TrimSpace(b.RawText) != "" {
			body = b
			break
		}
	}
	if body.BlockID == "" {
		t.Fatal("missing body block")
	}
	anchor := model.Anchor{
		AnchorID:   "a_reread01",
		BookID:     bookID,
		RevisionID: body.RevisionID,
		SectionID:  secs[0].SectionID,
		BlockID:    body.BlockID,
		Exact:      body.RawText,
		Status:     model.AnchorActive,
		CreatedAt:  time.Now(),
	}
	if err := svc.Meta.SaveAnchors(ctx, []model.Anchor{anchor}); err != nil {
		t.Fatal(err)
	}
	makeLedger := func() *turnLedger {
		l := newTurnLedger(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, []string{bookID}, true, 1)
		if !l.registerAnchorID(ctx, anchor.AnchorID) {
			t.Fatal("registerAnchorID failed")
		}
		return l
	}
	mkProv := func() *scriptStreamProvider {
		return &scriptStreamProvider{step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
			return &llm.ChatResponse{
				Content: `{"claims":[{"index":0,"verdict":"insufficient","evidence_scope":["a_reread01"],"note":"需要查看上下文限定"}],"reread":{"anchor_id":"a_reread01"}}`,
				Model:   "gpt-test",
			}, nil
		}}
	}
	answer := "相反，礼物必然可以交换[^a_reread01]。"

	ledger1 := makeLedger()
	v1 := &PostAnswerVerifier{Provider: mkProv(), MaxRereads: 9}
	res1, err := v1.VerifyWithBudget(ctx, "比较两处观点是否相反？", answer, ledger1, VerificationBudget{
		RemainingToolCalls:     2,
		RemainingEvidenceRunes: 12000,
		MaxWindow:              1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res1.Triggered || res1.RereadCount != 1 || res1.RereadTool != "get_attribution_window" {
		t.Fatalf("expected at most one bounded re-read, got %+v", res1)
	}
	if res1.RereadOutputSize <= 0 {
		t.Fatalf("expected bounded re-read output size, got %+v", res1)
	}

	ledger2 := makeLedger()
	v2 := &PostAnswerVerifier{Provider: mkProv()}
	res2, err := v2.VerifyWithBudget(ctx, "比较两处观点是否相反？", answer, ledger2, VerificationBudget{
		RemainingToolCalls:     0,
		RemainingEvidenceRunes: 12000,
		MaxWindow:              1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res2.Triggered || res2.RereadCount != 0 {
		t.Fatalf("budget exhaustion must prevent re-read, got %+v", res2)
	}
}

func TestPostAnswerVerifierMultiBookRunnerIntegration(t *testing.T) {
	ctx := context.Background()
	svc, book1 := setupTestLibrary(t)
	md2 := filepath.Join(t.TempDir(), "book2.md")
	if err := os.WriteFile(md2, []byte("# 第一章\n\n另一部书认为礼物具有无偿性，不可交换。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := svc.AddBook(ctx, md2, service.AddOptions{Title: "礼物与交换"})
	if err != nil {
		t.Fatal(err)
	}
	book2 := res2.BookID
	var q1, q2 string
	prov := &scriptStreamProvider{step: func(callIdx int, req llm.ChatRequest, cb llm.StreamCallbacks) (*llm.ChatResponse, error) {
		switch callIdx {
		case 0:
			return &llm.ChatResponse{
				Model: "gpt-test", FinishReason: "tool_calls",
				ToolCalls: []llm.ToolCall{
					{ID: "c1", Name: "search_passages", Arguments: fmt.Sprintf(`{"query":"礼物","book_id":%q,"limit":1}`, book1)},
					{ID: "c2", Name: "search_passages", Arguments: fmt.Sprintf(`{"query":"礼物","book_id":%q,"limit":1}`, book2)},
				},
			}, nil
		case 1:
			for _, msg := range req.Messages {
				if msg.Role != "tool" {
					continue
				}
				if rec := verifierQRefFromTool(msg.Content); rec != "" {
					if msg.ToolCallID == "c1" {
						q1 = rec
					} else if msg.ToolCallID == "c2" {
						q2 = rec
					}
				}
			}
			if q1 == "" || q2 == "" {
				return nil, fmt.Errorf("missing both qrefs: q1=%q q2=%q", q1, q2)
			}
			return &llm.ChatResponse{
				Content:      fmt.Sprintf("两部作品观点相反：一部主张礼物具有无偿性[^%s]，另一部却主张礼物可以等价交换[^%s]。", q1, q2),
				Model:        "gpt-test",
				FinishReason: "stop",
			}, nil
		default:
			return &llm.ChatResponse{
				Content: fmt.Sprintf(`{"claims":[{"index":0,"verdict":"contradicted","evidence_scope":["%s","%s"],"note":"作品立场相反或原文未支持该条件断言"}]}`, q1, q2),
				Model:   "gpt-test",
			}, nil
		}
	}}
	res, err := NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil).Run(ctx, RunRequest{
		Question: "比较《礼物论》与《礼物与交换》对礼物的看法。",
		BookIDs:  []string{book1, book2},
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(prov.calls) < 3 {
		t.Fatalf("expected verifier model call for multi-book comparison, got %d calls", len(prov.calls))
	}
	if !strings.Contains(res.Answer, "回答后核验") || !strings.Contains(res.Answer, "核验降级") {
		t.Fatalf("expected multi-book synthesis downgrade/quarantine notice, got:\n%s", res.Answer)
	}
	if !strings.Contains(res.PartialReason, "回答后核验") {
		t.Fatalf("expected PartialReason to note verifier downgrade, got %q", res.PartialReason)
	}
}

func TestReadBookStructureScopeIsolationAndNoCitations(t *testing.T) {
	ctx := context.Background()
	svc, book1 := setupTestLibrary(t)
	// Second book outside restricted scope.
	md2 := filepath.Join(t.TempDir(), "secret.md")
	if err := os.WriteFile(md2, []byte("# 秘密章\n\n秘密内容。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := svc.AddBook(ctx, md2, service.AddOptions{Title: "秘密书"})
	if err != nil {
		t.Fatal(err)
	}
	book2 := res2.BookID
	bk1, err := svc.Meta.GetBook(ctx, book1)
	if err != nil {
		t.Fatal(err)
	}
	bk2, err := svc.Meta.GetBook(ctx, book2)
	if err != nil {
		t.Fatal(err)
	}
	writeStructure := func(bookID, revID, name, body string) {
		dir := filepath.Join(svc.Lib.Root, "build", "reading", bookID, revID)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeStructure(book2, bk2.ActiveRevID, "xray.json", `{"title":"秘密结构","sections":[{"section_id":"s_sec","title":"秘密章节线索"}],"anchors":["a_secret_anchor"],"qrefs":["qref_secret"]}`)
	writeStructure(book1, bk1.ActiveRevID, "xray.json", `{"title":"礼物结构图","sections":[{"section_id":"s_1","title":"无偿性线索"}],"anchors":["a_hidden_anchor"],"qrefs":["qref_hidden"]}`)
	writeStructure(book1, bk1.ActiveRevID, "mindmap.json", `{"nodes":[{"label":"礼物与互惠"}]}`)
	writeStructure(book1, bk1.ActiveRevID, "matrix.json", `{"rows":[{"issue":"礼物本质","work":"礼物论"}]}`)

	ledger := newTurnLedger(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, []string{book1}, true, 1)
	out, summary, err := ledger.toolReadBookStructure(ctx, book2)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, "范围") || strings.Contains(out, "秘密") || strings.Contains(out, "s_sec") {
		t.Fatalf("out-of-scope structure must be refused without leaking content, summary=%q out=%s", summary, out)
	}
	if ledger.evidenceCount != 0 || len(ledger.readBooks) != 0 || len(ledger.readBlocks) != 0 || len(ledger.allowedAnchors) != 0 || len(ledger.ephemeralQRefs) != 0 || len(ledger.visibleEvidence) != 0 {
		t.Fatalf("out-of-scope tool must not mutate ledger state: evidence=%d readBooks=%d readBlocks=%d allowed=%d qrefs=%d visible=%d",
			ledger.evidenceCount, len(ledger.readBooks), len(ledger.readBlocks), len(ledger.allowedAnchors), len(ledger.ephemeralQRefs), len(ledger.visibleEvidence))
	}

	checkedOut, _, err := ledger.executeTool(ctx, llm.ToolCall{
		ID:        "c_struct",
		Name:      "read_book_structure",
		Arguments: fmt.Sprintf(`{"book_id":%q}`, book1),
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(checkedOut, "无偿性线索") || !strings.Contains(checkedOut, "礼物与互惠") || !strings.Contains(checkedOut, "礼物本质") {
		t.Fatalf("expected concise structure clues from artifacts, got:\n%s", checkedOut)
	}
	if strings.Contains(checkedOut, "[^") || strings.Contains(checkedOut, "{{quote") || strings.Contains(checkedOut, "a_hidden_anchor") || strings.Contains(checkedOut, "qref_hidden") {
		t.Fatalf("read_book_structure must never mint citations or expose anchors/qrefs, got:\n%s", checkedOut)
	}
	if ledger.evidenceCount != 0 || len(ledger.readBooks) != 0 || len(ledger.allowedAnchors) != 0 || len(ledger.ephemeralQRefs) != 0 || len(ledger.visibleEvidence) != 0 {
		t.Fatalf("read_book_structure must be read-only navigation without citation state: evidence=%d readBooks=%d allowed=%d qrefs=%d visible=%d",
			ledger.evidenceCount, len(ledger.readBooks), len(ledger.allowedAnchors), len(ledger.ephemeralQRefs), len(ledger.visibleEvidence))
	}

	// Fallback when no reading JSON exists: concise units/edges without citations.
	md3 := filepath.Join(t.TempDir(), "units.md")
	if err := os.WriteFile(md3, []byte("# 单元章\n\n单元原文内容。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res3, err := svc.AddBook(ctx, md3, service.AddOptions{Title: "单元书"})
	if err != nil {
		t.Fatal(err)
	}
	book3 := res3.BookID
	bk3, _ := svc.Meta.GetBook(ctx, book3)
	secs3, _ := svc.Meta.ListSections(ctx, book3, bk3.ActiveRevID)
	if len(secs3) == 0 {
		t.Fatal("missing sections for book3")
	}
	blocks3, _ := svc.Meta.ListSectionBlocks(ctx, secs3[0].SectionID)
	var blk3 model.Block
	for _, b := range blocks3 {
		if b.Kind != model.BlockHeading {
			blk3 = b
			break
		}
	}
	units := []model.EvidenceUnit{
		{
			ID: "u_claim1", BookID: book3, RevisionID: bk3.ActiveRevID, SectionID: secs3[0].SectionID,
			Kind: "claim", Scope: "section", Statement: "单元核心主张文本",
			Evidence: []model.EvidenceBind{{BlockID: blk3.BlockID, Role: "primary", Required: true}},
			Voice:    model.VoiceProvenance{Contributor: "作者", ContributorRole: "author", AuthorStance: model.StanceEndorse},
		},
		{
			ID: "u_def1", BookID: book3, RevisionID: bk3.ActiveRevID, SectionID: secs3[0].SectionID,
			Kind: "definition", Scope: "section", Statement: "单元定义文本",
			Evidence: []model.EvidenceBind{{BlockID: blk3.BlockID, Role: "primary", Required: true}},
		},
	}
	edges := []model.EvidenceEdge{{
		ID: "e_1", BookID: book3, RevisionID: bk3.ActiveRevID,
		FromID: "u_claim1", Relation: "cites", ToID: "u_def1",
		Status: "active",
	}}
	if err := svc.Meta.ReplaceBookReadingGraph(ctx, book3, units, edges); err != nil {
		t.Fatalf("ReplaceBookReadingGraph: %v", err)
	}
	ledger3 := newTurnLedger(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, nil, []string{book3}, true, 1)
	unitOut, _, err := ledger3.toolReadBookStructure(ctx, book3)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(unitOut, "单元核心主张文本") || !strings.Contains(unitOut, "u_claim1") || !strings.Contains(unitOut, "cites") {
		t.Fatalf("expected fallback units/edges navigation clues, got:\n%s", unitOut)
	}
	if strings.Contains(unitOut, "[^") || ledger3.evidenceCount != 0 || len(ledger3.allowedAnchors) != 0 || len(ledger3.ephemeralQRefs) != 0 {
		t.Fatalf("fallback structure clues must not mint citations/evidence: out=%s evidence=%d allowed=%d", unitOut, ledger3.evidenceCount, len(ledger3.allowedAnchors))
	}

	foundTool := false
	for _, td := range researchTools() {
		if td.Name == "read_book_structure" {
			foundTool = true
			break
		}
	}
	if !foundTool {
		t.Fatal("researchTools must expose read_book_structure")
	}
	var _ workspace.QueryRef
	var _ = regexp.MustCompile
}
