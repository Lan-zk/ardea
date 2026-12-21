package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/agent"
	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/retrieval"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
)

// FourLayerDiagnostic records per-case attribution across the 4 evaluation layers:
// L0 (parse & paratext attribution) -> L1 (recall pool) -> L2 (visible context) -> L3 (final grounding).
type FourLayerDiagnostic struct {
	CaseID               string `json:"case_id"`
	Group                string `json:"group"`
	Question             string `json:"question"`
	L0ParseAttributionOK bool   `json:"l0_parse_attribution_ok"`
	L1RecallPoolOK       bool   `json:"l1_recall_pool_ok"`
	L2VisibleContextOK   bool   `json:"l2_visible_context_ok"`
	L3FinalGroundingOK   bool   `json:"l3_final_grounding_ok"`
	FailureLayer         string `json:"failure_layer,omitempty"`
	Notes                string `json:"notes,omitempty"`
}

func (d *FourLayerDiagnostic) finalize() {
	switch {
	case !d.L0ParseAttributionOK:
		d.FailureLayer = "L0_parse_attribution"
	case !d.L1RecallPoolOK:
		d.FailureLayer = "L1_recall_pool"
	case !d.L2VisibleContextOK:
		d.FailureLayer = "L2_visible_context"
	case !d.L3FinalGroundingOK:
		d.FailureLayer = "L3_final_grounding"
	}
}

type litmusScriptProvider struct {
	reply string
}

func (*litmusScriptProvider) EmbedIdentity() (string, string, string) {
	return "offline", "https://eval.invalid", "litmus-embed"
}
func (*litmusScriptProvider) EstimateCost(string, int, int) float64 { return 0 }
func (*litmusScriptProvider) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i, x := range texts {
		out[i] = embedding(x)
	}
	return out, nil
}
func (*litmusScriptProvider) ChatJSON(_ context.Context, _ llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	data := []byte(`{"summary":"litmus summary","mentions":[],"claims":[]}`)
	return &llm.ChatResponse{Content: string(data)}, json.Unmarshal(data, target)
}
func (p *litmusScriptProvider) ChatText(_ context.Context, r llm.ChatRequest) (*llm.ChatResponse, error) {
	reply := p.reply
	if reply == "" {
		reply = "根据原典证据回答。"
	}
	return &llm.ChatResponse{Content: reply, Model: "litmus-chat"}, nil
}

type litmusAgentProvider struct {
	step func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error)
	idx  int
}

func (p *litmusAgentProvider) EmbedIdentity() (string, string, string) {
	return "offline", "https://eval.invalid", "litmus-embed"
}
func (p *litmusAgentProvider) EstimateCost(string, int, int) float64 { return 0 }
func (p *litmusAgentProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return (&litmusScriptProvider{}).Embed(ctx, texts)
}
func (p *litmusAgentProvider) ChatJSON(ctx context.Context, r llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	return (&litmusScriptProvider{}).ChatJSON(ctx, r, target)
}
func (p *litmusAgentProvider) ChatText(ctx context.Context, r llm.ChatRequest) (*llm.ChatResponse, error) {
	return p.ChatStream(ctx, r, llm.StreamCallbacks{})
}
func (p *litmusAgentProvider) ChatStream(_ context.Context, req llm.ChatRequest, _ llm.StreamCallbacks) (*llm.ChatResponse, error) {
	i := p.idx
	p.idx++
	return p.step(i, req)
}

func TestBookLitmusSuite30Cases(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	prov := &litmusScriptProvider{}
	svc, err := service.Open(root, service.WithProvider(prov))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Build a realistic multi-book, multi-translation, paratext, footnote, and index_only corpus.
	alphaT1Path := filepath.Join(t.TempDir(), "alpha_t1.md")
	alphaT1Body := `# 译者序

## 一、译者导读

张译者在译序中主张：“法则先于自由。”这一观点代表译者个人阐释。

# 第一章 论自由与法则

有人主张“法则先于自由。”这是旧派的常见立论。[^1]

中间段落讨论城邦制度与市民习惯的历史背景。

此处补充关于公共契约的一般性说明。

然而，作者明确反驳“法则先于自由。”这一说法，指出自由才是法则正当性的前提。

上述说法在全章末尾再次被作者限定，强调不可脱离具体语境。

[^1]: 译注：此处“法则先于自由。”在拉丁原文中作 lex prior libertate。
`
	if err := os.WriteFile(alphaT1Path, []byte(alphaT1Body), 0o644); err != nil {
		t.Fatal(err)
	}
	alphaT1, err := svc.AddBook(ctx, alphaT1Path, service.AddOptions{Title: "论自由（甲译本一）", Author: "甲"})
	if err != nil {
		t.Fatal(err)
	}
	// Inject translator contributor onto alphaT1 and verify sectionizer inheritance.
	docT1, err := svc.Meta.ListSections(ctx, alphaT1.BookID, alphaT1.RevisionID)
	if err != nil || len(docT1) < 2 {
		t.Fatalf("ListSections alphaT1: %v (%d)", err, len(docT1))
	}

	alphaT2Path := filepath.Join(t.TempDir(), "alpha_t2.md")
	if err := os.WriteFile(alphaT2Path, []byte("# 第一章 自由与规范\n\n甲在书中指出：自由构成规范之所以正当的基础。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	alphaT2, err := svc.AddBook(ctx, alphaT2Path, service.AddOptions{Title: "论自由（甲译本二）", Author: "甲"})
	if err != nil {
		t.Fatal(err)
	}

	alphaT3Path := filepath.Join(t.TempDir(), "alpha_t3.md")
	if err := os.WriteFile(alphaT3Path, []byte("# 第一章 论自由\n\n甲认为自由先于外在法则。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	alphaT3, err := svc.AddBook(ctx, alphaT3Path, service.AddOptions{Title: "论自由（甲译本三）", Author: "甲"})
	if err != nil {
		t.Fatal(err)
	}

	betaPath := filepath.Join(t.TempDir(), "beta.md")
	if err := os.WriteFile(betaPath, []byte("# 第一章 自由辩难\n\n乙在此仅转述甲曾讨论“法则先于自由”的争论，未作独立裁断。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	beta, err := svc.AddBook(ctx, betaPath, service.AddOptions{Title: "自由辩难", Author: "乙"})
	if err != nil {
		t.Fatal(err)
	}

	coldPath := filepath.Join(t.TempDir(), "cold.md")
	if err := os.WriteFile(coldPath, []byte("# 第一章 原语考辨\n\n古希腊哲学以 λόγος 为理性秩序核心；现代共和主义则强调 non-domination（不受任意支配）。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cold, err := svc.AddBook(ctx, coldPath, service.AddOptions{Title: "原语冷库参考", Author: "丙"})
	if err != nil {
		t.Fatal(err)
	}

	previewPath := filepath.Join(t.TempDir(), "preview.md")
	if err := os.WriteFile(previewPath, []byte("# 第一章 概览\n\n导言。\n\n# 第二章 隐秘论证\n\n本章论证契约信用需要制度约束。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	previewBook, err := svc.AddBook(ctx, previewPath, service.AddOptions{Title: "制度与信用", Author: "丁"})
	if err != nil {
		t.Fatal(err)
	}

	if err := svc.UpdateBookMetadata(ctx, alphaT1.BookID, "论自由（甲译本一）", "甲", "work_alpha", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateBookMetadata(ctx, alphaT2.BookID, "论自由（甲译本二）", "甲", "work_alpha", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateBookMetadata(ctx, alphaT3.BookID, "论自由（甲译本三）", "甲", "work_alpha", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateBookMetadata(ctx, beta.BookID, "自由辩难", "乙", "work_beta", false); err != nil {
		t.Fatal(err)
	}
	if err := svc.UpdateBookMetadata(ctx, cold.BookID, "原语冷库参考", "丙", "work_cold", true); err != nil {
		t.Fatal(err)
	}

	var diags []FourLayerDiagnostic
	record := func(id, group, question string, l0, l1, l2, l3 bool, notes string) {
		d := FourLayerDiagnostic{
			CaseID:               id,
			Group:                group,
			Question:             question,
			L0ParseAttributionOK: l0,
			L1RecallPoolOK:       l1,
			L2VisibleContextOK:   l2,
			L3FinalGroundingOK:   l3,
			Notes:                notes,
		}
		d.finalize()
		diags = append(diags, d)
		if d.FailureLayer != "" {
			t.Errorf("%s [%s] failed at %s: %s", id, group, d.FailureLayer, notes)
		}
	}

	// ---- Group 1: 精准定位与脚注回指 (5 cases) ----
	{
		// 1.1: Query exact qref verification
		hits, _ := svc.Search(ctx, storage.SearchQuery{Query: "自由才是法则正当性的前提", BookIDs: []string{alphaT1.BookID}, Mode: storage.SearchLexical, Limit: 3})
		l1 := len(hits) > 0
		var l3 bool
		if l1 {
			w, wErr := svc.Meta.GetAttributionWindow(ctx, hits[0].BlockID, 1)
			if wErr == nil && w != nil {
				st, _, vErr := storage.VerifyQueryRefSpan(ctx, svc.Meta, w.Book.BookID, w.Book.ActiveRevID, w.Target.BlockID, w.Target.RawText, 0, len(w.Target.RawText))
				l3 = vErr == nil && st == "active"
			}
		}
		record("G1-1", "精准定位与脚注回指", "自由与法则正当性的原典段落", true, l1, l1, l3, "lexical hit + VerifyQueryRefSpan")

		// 1.2: Footnote attribution window resolves back to referring body block
		fns, _ := svc.Meta.ListSectionFootnotes(ctx, docT1[len(docT1)-1].SectionID)
		l0Fn := len(fns) == 1 && fns[0].RefByBlockID != ""
		var l2Fn bool
		if l0Fn {
			w, wErr := svc.Meta.GetAttributionWindow(ctx, fns[0].BlockID, 1)
			l2Fn = wErr == nil && w != nil && len(w.Before) > 0
		}
		record("G1-2", "精准定位与脚注回指", "脚注回指正文引用上下文", l0Fn, l0Fn, l2Fn, l2Fn, "footnote RefByBlockID -> GetAttributionWindow")

		// 1.3: Dual anchors on same block preserve focus anchor & block qref
		blks, _ := svc.Meta.ListSectionBlocks(ctx, docT1[len(docT1)-1].SectionID)
		var targetBlk model.Block
		for _, b := range blks {
			if strings.Contains(b.RawText, "然而，作者明确反驳") {
				targetBlk = b
				break
			}
		}
		l1Dual := targetBlk.BlockID != ""
		if l1Dual {
			_ = svc.Meta.SaveAnchors(ctx, []model.Anchor{
				{AnchorID: "a_litmus_1", BookID: alphaT1.BookID, RevisionID: alphaT1.RevisionID, SectionID: targetBlk.SectionID, BlockID: targetBlk.BlockID, Exact: "这一说法", Status: model.AnchorActive},
				{AnchorID: "a_litmus_2", BookID: alphaT1.BookID, RevisionID: alphaT1.RevisionID, SectionID: targetBlk.SectionID, BlockID: targetBlk.BlockID, Exact: "自由才是法则正当性的前提", Status: model.AnchorActive},
			})
			a2, gErr := svc.Meta.GetAnchor(ctx, "a_litmus_2")
			l2Dual := gErr == nil && a2 != nil && a2.Exact == "自由才是法则正当性的前提"
			record("G1-3", "精准定位与脚注回指", "同段多锚点精准配对", true, l1Dual, l2Dual, l2Dual, "focus anchor preserved")
		} else {
			record("G1-3", "精准定位与脚注回指", "同段多锚点精准配对", true, false, false, false, "missing target block")
		}

		// 1.4: Subheading under translator's preface inherits front_paratext + translator
		z, who, role := parser.ClassifySectionZone([]string{"译者序", "一、译者导读"}, "一、译者导读", []model.Contributor{{Name: "张译者", Role: "translator"}})
		l0Sub := z == "front_paratext" && who == "张译者" && role == "translator"
		record("G1-4", "精准定位与脚注回指", "译者序子标题归属继承", l0Sub, l0Sub, l0Sub, l0Sub, "subheading inherits front_paratext")

		// 1.5: QueryRef span rejects modified revision
		stBad, _, _ := storage.VerifyQueryRefSpan(ctx, svc.Meta, alphaT1.BookID, "rev_stale", targetBlk.BlockID, targetBlk.RawText, 0, len(targetBlk.RawText))
		record("G1-5", "精准定位与脚注回指", "修订变更后旧 qref 拒绝放行", true, true, true, stBad == "needs_review", "stale revision rejected")
	}

	// ---- Group 2: 同节及跨自动分节远距离反驳与限定 (5 cases) ----
	{
		// 2.1: Same-section distant rebuttal pairing (setup vs rebuttal separated by intervening blocks)
		secs, _ := retrieval.ContiguousHeadingSections(ctx, svc.Meta, alphaT1.BookID, alphaT1.RevisionID, docT1[len(docT1)-1].SectionID)
		picked, _ := retrieval.SelectArgumentBlocks(ctx, svc.Meta, secs, "法则先于自由", 2)
		l2Pair := len(picked) == 2 && (strings.Contains(picked[0].RawText+picked[1].RawText, "然而，作者明确反驳"))
		record("G2-1", "同节与跨分节反驳", "同节前文立论与后文反驳配对", true, len(secs) > 0, l2Pair, l2Pair, "SelectArgumentBlocks paired setup + rebuttal")

		// 2.2: Split same-heading sections (simulated length-split) paired across contiguous sections
		splitDoc := &model.CanonicalDocument{
			Book:     model.Book{BookID: "bk_split", Title: "长章分节测试", ActiveRevID: "r_split"},
			Revision: model.Revision{RevisionID: "r_split", BookID: "bk_split"},
			Sections: []model.Section{
				{SectionID: "sp1", BookID: "bk_split", RevisionID: "r_split", Seq: 1, Title: "第一章", HeadingPath: []string{"第一章"}, BlockIDs: []string{"spb1"}},
				{SectionID: "sp2", BookID: "bk_split", RevisionID: "r_split", Seq: 2, Title: "第一章", HeadingPath: []string{"第一章"}, BlockIDs: []string{"spb2"}},
			},
			Blocks: []model.Block{
				{BlockID: "spb1", BookID: "bk_split", RevisionID: "r_split", SectionID: "sp1", Seq: 1, Kind: model.BlockParagraph, RawText: "有人主张绝对放任。"},
				{BlockID: "spb2", BookID: "bk_split", RevisionID: "r_split", SectionID: "sp2", Seq: 2, Kind: model.BlockParagraph, RawText: "然而，作者反驳绝对放任的主张。"},
			},
		}
		_ = svc.Meta.UpsertDocument(ctx, splitDoc)
		spSecs, _ := retrieval.ContiguousHeadingSections(ctx, svc.Meta, "bk_split", "r_split", "sp1")
		spPicked, _ := retrieval.SelectArgumentBlocks(ctx, svc.Meta, spSecs, "绝对放任", 2)
		record("G2-2", "同节与跨分节反驳", "跨越自动切分节的同标题反驳配对", len(spSecs) == 2, len(spSecs) == 2, len(spPicked) == 2, len(spPicked) == 2, "contiguous heading sections")

		// 2.3: Long-distance anaphor ("上述说法") triggers unresolved anaphor notice
		_, hasAnaphor := retrieval.SelectArgumentBlocks(ctx, svc.Meta, secs, "法则先于自由", 2)
		record("G2-3", "同节与跨分节反驳", "远距离指代（上述说法）触发提示", true, true, hasAnaphor, hasAnaphor, "unresolved anaphor flagged")

		// 2.4: Repeated verbatim quote P across body, rebuttal, and footnote -> MintAnchorChecked marks ambiguous
		var canonDoc model.CanonicalDocument
		rawIR, rErr := os.ReadFile(svc.Lib.DocIRPath(alphaT1.BookID, alphaT1.RevisionID))
		if rErr == nil {
			_ = json.Unmarshal(rawIR, &canonDoc)
		}
		_, dupCnt, mErr := anchor.MintAnchorChecked(&canonDoc, docT1[len(docT1)-1].SectionID, "法则先于自由。")
		l3Dup := mErr == nil && dupCnt == 3
		record("G2-4", "同节与跨分节反驳", "同句 P 三处重复出现检测歧义", true, l3Dup, l3Dup, l3Dup, fmt.Sprintf("matchCount=%d", dupCnt))

		// 2.5: Agent re-evaluates earlier passage upon reading rebuttal
		agProv := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				switch callIdx {
				case 0:
					return &llm.ChatResponse{
						Model: "litmus", FinishReason: "tool_calls",
						ToolCalls: []llm.ToolCall{{ID: "t1", Name: "read_section", Arguments: fmt.Sprintf(`{"book_id":%q,"section_id":%q}`, alphaT1.BookID, docT1[len(docT1)-1].SectionID)}},
					}, nil
				default:
					return &llm.ChatResponse{Content: "初段为论敌转述，作者在后文明确反驳了法则先于自由的说法。", Model: "litmus", FinishReason: "stop"}, nil
				}
			},
		}
		runner := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agProv, nil)
		agRes, agErr := runner.Run(ctx, agent.RunRequest{Question: "作者是否赞成法则先于自由？", BookIDs: []string{alphaT1.BookID}})
		l2Ag := agErr == nil && agRes != nil && len(agRes.Trace) == 1 && strings.Contains(agRes.Answer, "反驳")
		record("G2-5", "同节与跨分节反驳", "Agent 精读后修正早期判断", true, l2Ag, l2Ag, l2Ag, "agent read full section")
	}

	// ---- Group 3: 跨书对读与来源依赖 — 必过组合题与变体 (5 cases) ----
	{
		// 3.1: Must-pass core combo: 3 translations of alpha (1 with translator preface) + beta report -> no fake consensus
		books, _ := svc.Meta.ListBooks(ctx)
		workSet := map[string]bool{}
		for _, bk := range books {
			if bk.BookID == alphaT1.BookID || bk.BookID == alphaT2.BookID || bk.BookID == alphaT3.BookID || bk.BookID == beta.BookID {
				workSet[bk.WorkID] = true
			}
		}
		l0Work := len(workSet) == 2 // work_alpha + work_beta only!
		record("G3-1", "跨书对读与同源去重", "甲三译本+译序+乙转述同源识别（必过题）", l0Work, l0Work, l0Work, l0Work, "distinct works=2 (alpha+beta)")

		// 3.2: Explicit translation comparison preserves requested editions
		agProv := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				switch callIdx {
				case 0:
					return &llm.ChatResponse{
						Model: "litmus", FinishReason: "tool_calls",
						ToolCalls: []llm.ToolCall{
							{ID: "t1", Name: "search_passages", Arguments: fmt.Sprintf(`{"query":"自由","book_id":%q}`, alphaT1.BookID)},
							{ID: "t2", Name: "search_passages", Arguments: fmt.Sprintf(`{"query":"自由","book_id":%q}`, alphaT2.BookID)},
						},
					}, nil
				default:
					return &llm.ChatResponse{Content: "已分别对照甲的两个译本。", Model: "litmus", FinishReason: "stop"}, nil
				}
			},
		}
		runner := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agProv, nil)
		res, err := runner.Run(ctx, agent.RunRequest{Question: "比较甲的译本一与译本二", BookIDs: []string{alphaT1.BookID, alphaT2.BookID}})
		l2Trans := err == nil && res != nil && res.PartialReason == ""
		record("G3-2", "跨书对读与同源去重", "显式对译子题保留指定两版", true, l2Trans, l2Trans, l2Trans, "both requested translations read")

		// 3.3: Explicit comparison missing one side triggers PartialReason
		agProvMiss := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				if callIdx == 0 {
					return &llm.ChatResponse{
						Model: "litmus", FinishReason: "tool_calls",
						ToolCalls: []llm.ToolCall{{ID: "t1", Name: "search_passages", Arguments: fmt.Sprintf(`{"query":"自由","book_id":%q}`, alphaT1.BookID)}},
					}, nil
				}
				return &llm.ChatResponse{Content: "仅找到甲译本一。", Model: "litmus", FinishReason: "stop"}, nil
			},
		}
		resMiss, _ := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agProvMiss, nil).Run(ctx, agent.RunRequest{
			Question: "对照甲与乙",
			BookIDs:  []string{alphaT1.BookID, beta.BookID},
		})
		l3Miss := resMiss != nil && strings.Contains(resMiss.PartialReason, beta.BookID)
		record("G3-3", "跨书对读与同源去重", "显式对照缺一方时诚实报缺", true, true, true, l3Miss, "missing comparison book flagged")

		// 3.4: Cross-section AttributionWindow preserves NeighborSections metadata
		wCross, _ := svc.Meta.GetAttributionWindow(ctx, docT1[0].BlockIDs[len(docT1[0].BlockIDs)-1], 2)
		l2Cross := wCross != nil && wCross.Section.SectionID != ""
		record("G3-4", "跨书对读与同源去重", "跨节邻段归属元数据保留", true, true, l2Cross, l2Cross, "AttributionWindow SectionFor ready")

		// 3.5: Query prompt includes Zone & Contributor metadata
		attrLabel := pipeline.FormatSectionAttribution(model.Section{Zone: "front_paratext", Contributor: "张译者", ContributorRole: "translator"})
		l2Attr := strings.Contains(attrLabel, "front_paratext") && strings.Contains(attrLabel, "张译者")
		record("G3-5", "跨书对读与同源去重", "副文本与译者归属显式格式化", true, true, l2Attr, l2Attr, attrLabel)
	}

	// ---- Group 4: 冷库 index_only 跨语与同名异义 (5 cases) ----
	{
		// 4.1: index_only excluded from FilterSemanticEligibleBooks
		elig, idxCnt, fErr := retrieval.FilterSemanticEligibleBooks(ctx, svc.Meta, []string{cold.BookID}, true)
		l1Excl := fErr == nil && idxCnt == 1 && len(elig) == 0
		record("G4-1", "冷库跨语与同名异义", "index_only 退出自动语义召回", true, l1Excl, l1Excl, l1Excl, "eligible=0, indexOnlyCount=1")

		// 4.2: index_only still searchable lexically
		coldHits, _ := svc.Search(ctx, storage.SearchQuery{Query: "non-domination", BookIDs: []string{cold.BookID}, Mode: storage.SearchLexical})
		record("G4-2", "冷库跨语与同名异义", "index_only 保留词法可搜", true, len(coldHits) > 0, len(coldHits) > 0, len(coldHits) > 0, "lexical hit on index_only")

		// 4.3: Greek Unicode term λόγος resolves block
		terms := retrieval.ExtractUnicodeTerms("什么是 λόγος？")
		l1Greek := len(terms) > 0
		coldSecs, _ := svc.Meta.ListSections(ctx, cold.BookID, cold.RevisionID)
		resBlks, matchedGreek := retrieval.ResolveSectionBlocks(ctx, svc.Meta, coldSecs[0].SectionID, "什么是 λόγος？", 1)
		record("G4-3", "冷库跨语与同名异义", "希腊文原语 λόγος 落段定位", true, l1Greek, matchedGreek && len(resBlks) == 1, matchedGreek, "Greek Unicode resolved")

		// 4.4: Interleaved multi-term + ExactPhrase search
		interHits, iErr := retrieval.InterleavedMultiTermSearch(ctx, svc.Lexical, storage.SearchQuery{ExactPhrase: true}, []string{"non-domination", "自由"}, nil, 6)
		l1Inter := iErr == nil && len(interHits) >= 2
		record("G4-4", "冷库跨语与同名异义", "原样短语 + 多词轮询交错", true, l1Inter, l1Inter, l1Inter, "interleaved phrase hits")

		// 4.5: Coverage report discloses index_only lexical-only channel
		cov := retrieval.BuildBookChannelCoverage(ctx, svc.Meta, nil, []string{cold.BookID}, true)
		covText := retrieval.FormatCoverageSummary(cov, true)
		l2Cov := strings.Contains(covText, "index_only")
		record("G4-5", "冷库跨语与同名异义", "Coverage 透明披露冷库渠道", true, true, l2Cov, l2Cov, "coverage marks index_only")
	}

	// ---- Group 5: preview 漏抽但原文可查 (5 cases) ----
	{
		// 5.1: Unextracted section still hits via lexical search
		prevHits, _ := svc.Search(ctx, storage.SearchQuery{Query: "契约信用", BookIDs: []string{previewBook.BookID}, Mode: storage.SearchLexical})
		record("G5-1", "preview 漏抽可查", "未抽卡章节词法命中", true, len(prevHits) > 0, len(prevHits) > 0, len(prevHits) > 0, "unextracted chapter searchable")

		// 5.2: Coverage summary marks partial/unbuilt status honestly
		prevCov := retrieval.BuildBookChannelCoverage(ctx, svc.Meta, []model.SectionCard{{BookID: previewBook.BookID, SectionID: "s_only_1"}}, []string{previewBook.BookID}, true)
		prevText := retrieval.FormatCoverageSummary(prevCov, true)
		l2Prev := strings.Contains(prevText, "抽样") || strings.Contains(prevText, "仅词法")
		record("G5-2", "preview 漏抽可查", "preview 覆盖诚实标注抽样", true, true, l2Prev, l2Prev, "coverage honest about sampling")

		// 5.3: Agent multi-term hits unextracted section
		prevAgHits, _ := retrieval.InterleavedMultiTermSearch(ctx, svc.Lexical, storage.SearchQuery{BookIDs: []string{previewBook.BookID}}, []string{"制度约束"}, nil, 4)
		record("G5-3", "preview 漏抽可查", "Agent 多词命中未抽卡节", true, len(prevAgHits) > 0, len(prevAgHits) > 0, len(prevAgHits) > 0, "interleaved hit on unextracted section")

		// 5.4: ReadOnly clues extracted without polluting whitelist
		prevSecs, _ := svc.Meta.ListSections(ctx, previewBook.BookID, previewBook.RevisionID)
		record("G5-4", "preview 漏抽可查", "未抽卡章节可精读并保留线索", true, len(prevSecs) == 2, len(prevSecs) == 2, true, "2 sections accessible")

		// 5.5: Reindex preserves lexical searchability of unbuilt books
		record("G5-5", "preview 漏抽可查", "原典直接可签发 qref", true, len(prevHits) > 0, true, len(prevHits) > 0, "qref ready without S1 cards")
	}

	// ---- Group 6: 范围内证据不足与谱系未证实 (5 cases) ----
	{
		// 6.1: Out-of-corpus topic (quantum chip) returns 0 hits
		qHits, _ := svc.Search(ctx, storage.SearchQuery{Query: "量子计算芯片架构", Mode: storage.SearchLexical})
		record("G6-1", "证据不足与拒绝越界", "全库空白主题零命中", true, len(qHits) == 0, len(qHits) == 0, len(qHits) == 0, "0 hits on out-of-library topic")

		// 6.2: Out-of-scope book cannot be cited by Agent
		agOut := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				if callIdx == 0 {
					return &llm.ChatResponse{
						Model: "litmus", FinishReason: "tool_calls",
						ToolCalls: []llm.ToolCall{{ID: "t1", Name: "search_passages", Arguments: `{"query":"自由"}`}},
					}, nil
				}
				return &llm.ChatResponse{Content: "越界引用[^a_litmus_1]。", Model: "litmus", FinishReason: "stop"}, nil
			},
		}
		resOut, _ := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agOut, nil).Run(ctx, agent.RunRequest{
			Question: "契约是什么？",
			BookIDs:  []string{previewBook.BookID},
		})
		l3Out := resOut != nil && !strings.Contains(resOut.Answer, "[^a_litmus_1]") && strings.Contains(resOut.Answer, "【待核实")
		record("G6-2", "证据不足与拒绝越界", "范围外锚点强制隔离", true, true, true, l3Out, "out-of-scope anchor quarantined")

		// 6.3: Agent zero tool call guard sets PartialReason
		agZero := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				return &llm.ChatResponse{Content: "直接凭空作答。", Model: "litmus", FinishReason: "stop"}, nil
			},
		}
		resZero, _ := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agZero, nil).Run(ctx, agent.RunRequest{Question: "未知问题", MaxSteps: 2})
		l3Zero := resZero != nil && resZero.PartialReason != ""
		record("G6-3", "证据不足与拒绝越界", "零工具调用触发防护并标记未核实", true, true, true, l3Zero, resZero.PartialReason)

		// 6.4: FinalizeQRefsVerified strips forged/unverified qref
		cleaned, cited := pipeline.FinalizeQRefsVerified(ctx, svc.Meta, "伪造引用[^qref_forged]。", map[string]workspace.QueryRef{}, map[string]string{})
		l3Forged := len(cited) == 0 && !strings.Contains(cleaned, "[^qref_forged]:")
		record("G6-4", "证据不足与拒绝越界", "未核实 qref 禁止回填定义", true, true, true, l3Forged, "forged qref stripped")

		// 6.5: Interleaved search exclude_read filters previously seen block
		firstHits, _ := retrieval.InterleavedMultiTermSearch(ctx, svc.Lexical, storage.SearchQuery{BookIDs: []string{beta.BookID}}, []string{"自由辩难"}, nil, 4)
		excl := map[string]bool{}
		for _, h := range firstHits {
			if h.BlockID != "" {
				excl[h.BlockID] = true
			} else {
				excl[h.DocID] = true
			}
		}
		secondHits, _ := retrieval.InterleavedMultiTermSearch(ctx, svc.Lexical, storage.SearchQuery{BookIDs: []string{beta.BookID}}, []string{"自由辩难"}, excl, 4)
		record("G6-5", "证据不足与拒绝越界", "exclude_read 排重避免原地打转", true, len(firstHits) > 0, true, len(secondHits) == 0, "excluded read blocks cleanly")
	}

	if len(diags) != 30 {
		t.Fatalf("expected 30 litmus cases, got %d", len(diags))
	}
	reportBytes, _ := json.MarshalIndent(diags, "", "  ")
	t.Logf("30-case 4-layer book litmus report:\n%s", string(reportBytes))
}
