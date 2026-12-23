package eval

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/agent"
	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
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
	mu      sync.Mutex
	reply   string
	respond func(req llm.ChatRequest) string
	lastReq llm.ChatRequest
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
	p.mu.Lock()
	p.lastReq = r
	fn := p.respond
	reply := p.reply
	p.mu.Unlock()
	if fn != nil {
		reply = fn(r)
	}
	if reply == "" {
		reply = "根据原典证据回答。"
	}
	return &llm.ChatResponse{Content: reply, Model: "litmus-chat"}, nil
}
func (p *litmusScriptProvider) lastUserPrompt() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	for i := len(p.lastReq.Messages) - 1; i >= 0; i-- {
		if p.lastReq.Messages[i].Role == "user" {
			return p.lastReq.Messages[i].Content
		}
	}
	return ""
}

type litmusAgentProvider struct {
	mu       sync.Mutex
	step     func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error)
	idx      int
	requests []llm.ChatRequest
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
	p.mu.Lock()
	i := p.idx
	p.idx++
	p.requests = append(p.requests, req)
	p.mu.Unlock()
	return p.step(i, req)
}

var reLitmusQRef = regexp.MustCompile(`qref_[a-f0-9]+`)

func extractQRefs(s string) []string {
	return reLitmusQRef.FindAllString(s, -1)
}

func writeLitmusTranslatorEPUB(t *testing.T, dir string) string {
	t.Helper()
	path := filepath.Join(dir, "preface_test.epub")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(name, body string) {
		w, werr := zw.Create(name)
		if werr != nil {
			t.Fatal(werr)
		}
		if _, werr = w.Write([]byte(body)); werr != nil {
			t.Fatal(werr)
		}
	}
	add("META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`)
	add("OEBPS/content.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>译序考辨</dc:title><dc:creator>甲</dc:creator><dc:creator role="trl">张译者</dc:creator></metadata><manifest><item id="c1" href="chap1.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`)
	add("OEBPS/chap1.xhtml", `<html><body><h1>译者序</h1><h2>一、译者导读</h2><p>张译者在此导读中阐释译本体例与术语抉择。</p><h1>第一章 导言</h1><p>原作者在正文第一章阐述城邦秩序。</p></body></html>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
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
	if err := os.WriteFile(coldPath, []byte("# 第一章 原语考辨\n\n古希腊哲学以 λόγος 为理性秩序核心；现代共和主义则强调 non-domination（不受任意支配）；另有非域治道一说。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cold, err := svc.AddBook(ctx, coldPath, service.AddOptions{Title: "原语冷库参考", Author: "丙"})
	if err != nil {
		t.Fatal(err)
	}

	previewPath := filepath.Join(t.TempDir(), "preview.md")
	if err := os.WriteFile(previewPath, []byte("# 第一章 概览\n\n导言讨论城邦《理想国》中的政治德性 (polis)。\n\n# 第二章 隐秘论证\n\n本章论证契约信用需要制度约束。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	previewBook, err := svc.AddBook(ctx, previewPath, service.AddOptions{Title: "制度与信用", Author: "丁"})
	if err != nil {
		t.Fatal(err)
	}

	epubPath := writeLitmusTranslatorEPUB(t, t.TempDir())
	epubBook, err := svc.AddBook(ctx, epubPath, service.AddOptions{})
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

	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil)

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
		// 1.1: End-to-end Engine.Query -> lexical hit (L1) -> prompt qref (L2) -> backfilled footnote + active span (L3)
		blksCh1, _ := svc.Meta.ListSectionBlocks(ctx, docT1[len(docT1)-1].SectionID)
		l0Q := len(blksCh1) >= 4
		hits1, _ := svc.Search(ctx, storage.SearchQuery{Query: "自由才是法则正当性的前提", BookIDs: []string{alphaT1.BookID}, Mode: storage.SearchLexical, Limit: 3})
		l1Q := len(hits1) > 0
		prov.respond = func(req llm.ChatRequest) string {
			u := req.Messages[len(req.Messages)-1].Content
			qrefs := extractQRefs(u)
			if len(qrefs) > 0 {
				return fmt.Sprintf("作者指出自由才是法则正当性的前提[^%s]。", qrefs[0])
			}
			return "未找到引用。"
		}
		qRes1, qErr1 := eng.Query(ctx, pipeline.QueryOptions{Question: "自由才是法则正当性的前提是谁的观点？", BookIDs: []string{alphaT1.BookID}})
		prompt1 := prov.lastUserPrompt()
		prov.respond = nil
		l2Q := qErr1 == nil && strings.Contains(prompt1, "自由才是法则正当性的前提") && len(extractQRefs(prompt1)) > 0
		l3Q := qErr1 == nil && qRes1 != nil && len(qRes1.QueryRefs) >= 1 && strings.Contains(qRes1.Answer, "[^"+qRes1.QueryRefs[0].QRefID+"]:")
		if l3Q {
			st, _, vErr := storage.VerifyQueryRefSpan(ctx, svc.Meta, qRes1.QueryRefs[0].BookID, qRes1.QueryRefs[0].RevisionID, qRes1.QueryRefs[0].BlockID, qRes1.QueryRefs[0].Exact, qRes1.QueryRefs[0].RawStart, qRes1.QueryRefs[0].RawEnd)
			l3Q = vErr == nil && st == "active"
		}
		record("G1-1", "精准定位与脚注回指", "自由与法则正当性的原典段落", l0Q, l1Q, l2Q, l3Q, "Engine.Query L0-L3")

		// 1.2: Footnote attribution window resolves back to referring body block and surfaces independent-author warning in L2
		fns, _ := svc.Meta.ListSectionFootnotes(ctx, docT1[len(docT1)-1].SectionID)
		l0Fn := len(fns) == 1 && fns[0].RefByBlockID != ""
		var l1Fn, l2Fn, l3Fn bool
		if l0Fn {
			w, wErr := svc.Meta.GetAttributionWindow(ctx, fns[0].BlockID, 1)
			l1Fn = wErr == nil && w != nil && len(w.Before) > 0
			prov.respond = func(req llm.ChatRequest) string {
				qrefs := extractQRefs(req.Messages[len(req.Messages)-1].Content)
				if len(qrefs) > 0 {
					return fmt.Sprintf("旧派曾主张法则先于自由[^%s]。", qrefs[0])
				}
				return "无引用。"
			}
			qFn, qFnErr := eng.Query(ctx, pipeline.QueryOptions{Question: "lex prior libertate 出现在哪一处？", BookIDs: []string{alphaT1.BookID}})
			uFn := prov.lastUserPrompt()
			prov.respond = nil
			l2Fn = qFnErr == nil && strings.Contains(uFn, "脚注（独立作者未确认")
			l3Fn = qFnErr == nil && qFn != nil && len(qFn.QueryRefs) >= 1
		}
		record("G1-2", "精准定位与脚注回指", "脚注回指正文引用上下文", l0Fn, l1Fn, l2Fn, l3Fn, "footnote RefByBlockID + L2 warning")

		// 1.3: Dual anchors on same block -> Agent get_attribution_window prioritizes focus anchor and keeps block qref
		var targetBlk model.Block
		for _, b := range blksCh1 {
			if strings.Contains(b.RawText, "然而，作者明确反驳") {
				targetBlk = b
				break
			}
		}
		l1Dual := targetBlk.BlockID != ""
		var l2Dual, l3Dual bool
		if l1Dual {
			_ = svc.Meta.SaveAnchors(ctx, []model.Anchor{
				{AnchorID: "a_litmus_1", BookID: alphaT1.BookID, RevisionID: alphaT1.RevisionID, SectionID: targetBlk.SectionID, BlockID: targetBlk.BlockID, Exact: "这一说法", Status: model.AnchorActive},
				{AnchorID: "a_litmus_2", BookID: alphaT1.BookID, RevisionID: alphaT1.RevisionID, SectionID: targetBlk.SectionID, BlockID: targetBlk.BlockID, Exact: "自由才是法则正当性的前提", Status: model.AnchorActive},
			})
			agDual := &litmusAgentProvider{
				step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
					if callIdx == 0 {
						return &llm.ChatResponse{
							Model: "litmus", FinishReason: "tool_calls",
							ToolCalls: []llm.ToolCall{{ID: "t1", Name: "get_attribution_window", Arguments: `{"anchor_id":"a_litmus_2","window":1}`}},
						}, nil
					}
					lastTool := req.Messages[len(req.Messages)-1].Content
					i1 := strings.Index(lastTool, "[^a_litmus_1]")
					i2 := strings.Index(lastTool, "[^a_litmus_2]")
					l2Dual = i2 >= 0 && (i1 < 0 || i2 < i1) && strings.Contains(lastTool, "qref_")
					return &llm.ChatResponse{Content: "作者指出自由才是法则正当性的前提[^a_litmus_2]。", Model: "litmus", FinishReason: "stop"}, nil
				},
			}
			agRes, agErr := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agDual, nil).Run(ctx, agent.RunRequest{
				Question: "核对 a_litmus_2 的原文",
				BookIDs:  []string{alphaT1.BookID},
			})
			l3Dual = agErr == nil && agRes != nil && strings.Contains(agRes.Answer, "自由才是法则正当性的前提") && strings.Contains(agRes.Answer, "[^a_litmus_2]:")
		}
		record("G1-3", "精准定位与脚注回指", "同段多锚点精准配对", true, l1Dual, l2Dual, l3Dual, "Agent focus anchor + block qref")

		// 1.4: Real EPUB with dc:creator role="trl": subheading inherits front_paratext + 张译者, body chapter resets to body
		epSecs, _ := svc.Meta.ListSections(ctx, epubBook.BookID, epubBook.RevisionID)
		var subOK, bodyOK bool
		for _, s := range epSecs {
			if s.Title == "一、译者导读" && s.Zone == "front_paratext" && s.Contributor == "张译者" && s.ContributorRole == "translator" {
				subOK = true
			}
			if s.Title == "第一章 导言" && s.Zone == "body" && s.Contributor == "" {
				bodyOK = true
			}
		}
		l0Sub := subOK && bodyOK
		prov.respond = func(req llm.ChatRequest) string {
			qrefs := extractQRefs(req.Messages[len(req.Messages)-1].Content)
			if len(qrefs) > 0 {
				return fmt.Sprintf("张译者在导读中说明了体例[^%s]。", qrefs[0])
			}
			return "无引用。"
		}
		epRes, epErr := eng.Query(ctx, pipeline.QueryOptions{Question: "张译者在译者导读中阐释了什么？", BookIDs: []string{epubBook.BookID}})
		epPrompt := prov.lastUserPrompt()
		prov.respond = nil
		l1Sub := epErr == nil && strings.Contains(epPrompt, "张译者在此导读中阐释译本体例")
		l2Sub := strings.Contains(epPrompt, "zone=front_paratext, contributor=张译者(translator)")
		l3Sub := epErr == nil && epRes != nil && len(epRes.QueryRefs) >= 1
		record("G1-4", "精准定位与脚注回指", "译者序子标题归属继承与正文重置", l0Sub, l1Sub, l2Sub, l3Sub, "EPUB trl inheritance + Query L2")

		// 1.5: QueryRef span rejects modified revision and FinalizeQRefsVerified quarantines stale ref
		stBad, _, _ := storage.VerifyQueryRefSpan(ctx, svc.Meta, alphaT1.BookID, "rev_stale", targetBlk.BlockID, targetBlk.RawText, 0, len(targetBlk.RawText))
		staleMap := map[string]workspace.QueryRef{
			"qref_stale01": {QRefID: "qref_stale01", BookID: alphaT1.BookID, RevisionID: "rev_stale", BlockID: targetBlk.BlockID, RawStart: 0, RawEnd: len(targetBlk.RawText), Exact: targetBlk.RawText},
		}
		cleanedStale, citedStale := pipeline.FinalizeQRefsVerified(ctx, svc.Meta, "旧引用陈述[^qref_stale01]。", staleMap, map[string]string{alphaT1.BookID: alphaT1.Title})
		l3Stale := stBad == "needs_review" && len(citedStale) == 0 && !strings.Contains(cleanedStale, "[^qref_stale01]") && strings.Contains(cleanedStale, "【待核实")
		record("G1-5", "精准定位与脚注回指", "修订变更后旧 qref 拒绝放行", true, true, true, l3Stale, "stale revision quarantined")
	}

	// ---- Group 2: 同节及跨自动分节远距离反驳与限定 (5 cases) ----
	{
		// 2.1: Engine.Query pairs same-section distant setup + rebuttal in L2 prompt
		secs, _ := retrieval.ContiguousHeadingSections(ctx, svc.Meta, alphaT1.BookID, alphaT1.RevisionID, docT1[len(docT1)-1].SectionID)
		prov.respond = func(req llm.ChatRequest) string {
			qrefs := extractQRefs(req.Messages[len(req.Messages)-1].Content)
			if len(qrefs) > 0 {
				return fmt.Sprintf("作者反驳旧派观点[^%s]。", qrefs[0])
			}
			return "无引用。"
		}
		qRes21, qErr21 := eng.Query(ctx, pipeline.QueryOptions{Question: "法则先于自由在第一章是如何被讨论的？", BookIDs: []string{alphaT1.BookID}})
		u21 := prov.lastUserPrompt()
		prov.respond = nil
		l1Pair := len(secs) > 0
		l2Pair := qErr21 == nil && strings.Contains(u21, "旧派的常见立论") && strings.Contains(u21, "然而，作者明确反驳")
		l3Pair := qErr21 == nil && qRes21 != nil && len(qRes21.QueryRefs) >= 1
		record("G2-1", "同节与跨分节反驳", "同节前文立论与后文反驳配对", true, l1Pair, l2Pair, l3Pair, "Engine.Query L2 contains setup+rebuttal")

		// 2.2: Split same-heading sections paired across contiguous sections in Engine.Query
		splitPath := filepath.Join(t.TempDir(), "split.md")
		splitMD := "# 第一章\n\n有人主张绝对放任。\n\n" + strings.Repeat("这是铺垫社会背景的过渡段落，用于撑开自动分节长度。\n\n", 280) + "然而，作者反驳绝对放任的主张。\n"
		if err := os.WriteFile(splitPath, []byte(splitMD), 0o644); err != nil {
			t.Fatal(err)
		}
		splitBook, err := svc.AddBook(ctx, splitPath, service.AddOptions{Title: "长章分节测试"})
		if err != nil {
			t.Fatal(err)
		}
		splitSecs, _ := svc.Meta.ListSections(ctx, splitBook.BookID, splitBook.RevisionID)
		l0Split := len(splitSecs) >= 2 && splitSecs[0].Title == "第一章" && splitSecs[1].Title == "第一章"
		prov.respond = func(req llm.ChatRequest) string {
			qrefs := extractQRefs(req.Messages[len(req.Messages)-1].Content)
			if len(qrefs) > 0 {
				return fmt.Sprintf("作者反驳绝对放任[^%s]。", qrefs[0])
			}
			return "无引用。"
		}
		qRes22, qErr22 := eng.Query(ctx, pipeline.QueryOptions{Question: "作者如何看待绝对放任？", BookIDs: []string{splitBook.BookID}})
		u22 := prov.lastUserPrompt()
		prov.respond = nil
		l1Split := qErr22 == nil && strings.Contains(u22, "有人主张绝对放任")
		l2Split := l1Split && strings.Contains(u22, "然而，作者反驳绝对放任")
		l3Split := qErr22 == nil && qRes22 != nil && len(qRes22.QueryRefs) >= 1
		record("G2-2", "同节与跨分节反驳", "跨越自动切分节的同标题反驳配对", l0Split, l1Split, l2Split, l3Split, "length-split chapter Query L0-L3")

		// 2.3: Long-distance anaphor ("上述说法") triggers unresolved anaphor notice in Engine.Query L2 prompt
		prov.respond = func(req llm.ChatRequest) string {
			qrefs := extractQRefs(req.Messages[len(req.Messages)-1].Content)
			if len(qrefs) > 0 {
				return fmt.Sprintf("存在远距离限定[^%s]。", qrefs[0])
			}
			return "无引用。"
		}
		_, qErr23 := eng.Query(ctx, pipeline.QueryOptions{Question: "法则先于自由", BookIDs: []string{alphaT1.BookID}})
		u23 := prov.lastUserPrompt()
		prov.respond = nil
		l2Anaphor := qErr23 == nil && strings.Contains(u23, "rebuttal or qualification") && strings.Contains(u23, "full section")
		record("G2-3", "同节与跨分节反驳", "远距离指代（上述说法）触发提示", true, true, l2Anaphor, l2Anaphor, "Engine.Query L2 unresolved anaphor notice")

		// 2.4: Repeated verbatim quote P across body, rebuttal, and footnote -> MintAnchorChecked marks ambiguous
		var canonDoc model.CanonicalDocument
		rawIR, rErr := os.ReadFile(svc.Lib.DocIRPath(alphaT1.BookID, alphaT1.RevisionID))
		if rErr == nil {
			_ = json.Unmarshal(rawIR, &canonDoc)
		}
		aDup, dupCnt, mErr := anchor.MintAnchorChecked(&canonDoc, docT1[len(docT1)-1].SectionID, "法则先于自由。")
		l3Dup := mErr == nil && dupCnt == 3 && aDup != nil
		record("G2-4", "同节与跨分节反驳", "同句 P 三处重复出现检测歧义", true, l3Dup, l3Dup, l3Dup, fmt.Sprintf("matchCount=%d", dupCnt))

		// 2.5: Agent reads full section (L2 has setup + rebuttal + footnote) and cites rebuttal qref (L3)
		var l2Ag25 bool
		agProv := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				switch callIdx {
				case 0:
					return &llm.ChatResponse{
						Model: "litmus", FinishReason: "tool_calls",
						ToolCalls: []llm.ToolCall{{ID: "t1", Name: "read_section", Arguments: fmt.Sprintf(`{"book_id":%q,"section_id":%q}`, alphaT1.BookID, docT1[len(docT1)-1].SectionID)}},
					}, nil
				default:
					toolOut := req.Messages[len(req.Messages)-1].Content
					l2Ag25 = strings.Contains(toolOut, "旧派的常见立论") && strings.Contains(toolOut, "然而，作者明确反驳") && strings.Contains(toolOut, "脚注（独立作者未确认")
					var rebutQRef string
					for _, line := range strings.Split(toolOut, "\n") {
						if strings.Contains(line, "然而，作者明确反驳") {
							if qrs := extractQRefs(line); len(qrs) > 0 {
								rebutQRef = qrs[0]
								break
							}
						}
					}
					if rebutQRef == "" {
						return &llm.ChatResponse{Content: "未找到反驳段落引用。", Model: "litmus", FinishReason: "stop"}, nil
					}
					return &llm.ChatResponse{Content: fmt.Sprintf("初段为论敌转述，作者在后文明确反驳了法则先于自由[^%s]。", rebutQRef), Model: "litmus", FinishReason: "stop"}, nil
				}
			},
		}
		agRes25, agErr25 := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agProv, nil).Run(ctx, agent.RunRequest{
			Question: "作者是否赞成法则先于自由？",
			BookIDs:  []string{alphaT1.BookID},
		})
		l3Ag25 := agErr25 == nil && agRes25 != nil && len(agRes25.QueryRefs) == 1 && strings.Contains(agRes25.Answer, "然而，作者明确反驳")
		record("G2-5", "同节与跨分节反驳", "Agent 精读后修正早期判断", true, agErr25 == nil, l2Ag25, l3Ag25, "Agent read_section L2+L3 rebuttal qref")
	}

	// ---- Group 3: 跨书对读与来源依赖 — 必过组合题与变体 (5 cases) ----
	{
		// 3.1: Must-pass core combo: 3 translations of alpha (1 with translator preface) + beta report -> balanced claims in L2, grounded L3
		books, _ := svc.Meta.ListBooks(ctx)
		workSet := map[string]bool{}
		for _, bk := range books {
			if bk.BookID == alphaT1.BookID || bk.BookID == alphaT2.BookID || bk.BookID == alphaT3.BookID || bk.BookID == beta.BookID {
				workSet[bk.WorkID] = true
			}
		}
		// Seed derived claims for all 3 alpha translations (including alphaT1 preface) + beta report.
		t1PrefSec := docT1[0].SectionID
		t1BodySec := docT1[len(docT1)-1].SectionID
		t2Secs, _ := svc.Meta.ListSections(ctx, alphaT2.BookID, alphaT2.RevisionID)
		t3Secs, _ := svc.Meta.ListSections(ctx, alphaT3.BookID, alphaT3.RevisionID)
		betaSecs, _ := svc.Meta.ListSections(ctx, beta.BookID, beta.RevisionID)
		_ = svc.Meta.SaveAnchors(ctx, []model.Anchor{
			{AnchorID: "a_31000001", BookID: alphaT1.BookID, RevisionID: alphaT1.RevisionID, SectionID: t1PrefSec, BlockID: docT1[0].BlockIDs[len(docT1[0].BlockIDs)-1], Exact: "法则先于自由。", Status: model.AnchorActive},
			{AnchorID: "a_31000002", BookID: alphaT1.BookID, RevisionID: alphaT1.RevisionID, SectionID: t1BodySec, BlockID: docT1[len(docT1)-1].BlockIDs[1], Exact: "自由才是法则正当性的前提", Status: model.AnchorActive},
			{AnchorID: "a_32000001", BookID: alphaT2.BookID, RevisionID: alphaT2.RevisionID, SectionID: t2Secs[0].SectionID, BlockID: t2Secs[0].BlockIDs[1], Exact: "自由构成规范之所以正当的基础", Status: model.AnchorActive},
			{AnchorID: "a_33000001", BookID: alphaT3.BookID, RevisionID: alphaT3.RevisionID, SectionID: t3Secs[0].SectionID, BlockID: t3Secs[0].BlockIDs[1], Exact: "甲认为自由先于外在法则", Status: model.AnchorActive},
			{AnchorID: "a_34000001", BookID: beta.BookID, RevisionID: beta.RevisionID, SectionID: betaSecs[0].SectionID, BlockID: betaSecs[0].BlockIDs[1], Exact: "乙在此仅转述甲曾讨论“法则先于自由”的争论，未作独立裁断", Status: model.AnchorActive},
		})
		_ = svc.Meta.ReplaceConcepts(ctx, []model.Concept{{ConceptID: "c_freedom", Canonical: "自由", Aliases: []string{"自由"}}})
		_ = svc.Meta.ReplaceBookCards(ctx, alphaT1.BookID, []model.SectionCard{
			{CardID: "card_t1p", BookID: alphaT1.BookID, RevisionID: alphaT1.RevisionID, SectionID: t1PrefSec, Claims: []model.Claim{{Proposition: "张译者认为法则先于自由。", EvidenceQuote: "法则先于自由。", AnchorID: "a_31000001", Proposer: "张译者", AuthorStance: model.StanceEndorse}}, CreatedAt: time.Now().UTC()},
			{CardID: "card_t1b", BookID: alphaT1.BookID, RevisionID: alphaT1.RevisionID, SectionID: t1BodySec, Claims: []model.Claim{{Proposition: "自由是法则正当性前提。", EvidenceQuote: "自由才是法则正当性的前提", AnchorID: "a_31000002", Proposer: "author", AuthorStance: model.StanceEndorse}}, CreatedAt: time.Now().UTC()},
		}, map[string]string{t1PrefSec: "张译者"})
		_ = svc.Meta.ReplaceBookCards(ctx, alphaT2.BookID, []model.SectionCard{
			{CardID: "card_t2", BookID: alphaT2.BookID, RevisionID: alphaT2.RevisionID, SectionID: t2Secs[0].SectionID, Claims: []model.Claim{{Proposition: "自由构成规范基础。", EvidenceQuote: "自由构成规范之所以正当的基础", AnchorID: "a_32000001", Proposer: "author", AuthorStance: model.StanceEndorse}}, CreatedAt: time.Now().UTC()},
		}, nil)
		_ = svc.Meta.ReplaceBookCards(ctx, alphaT3.BookID, []model.SectionCard{
			{CardID: "card_t3", BookID: alphaT3.BookID, RevisionID: alphaT3.RevisionID, SectionID: t3Secs[0].SectionID, Claims: []model.Claim{{Proposition: "自由先于外在法则。", EvidenceQuote: "甲认为自由先于外在法则", AnchorID: "a_33000001", Proposer: "author", AuthorStance: model.StanceEndorse}}, CreatedAt: time.Now().UTC()},
		}, nil)
		_ = svc.Meta.ReplaceBookCards(ctx, beta.BookID, []model.SectionCard{
			{CardID: "card_beta", BookID: beta.BookID, RevisionID: beta.RevisionID, SectionID: betaSecs[0].SectionID, Claims: []model.Claim{{Proposition: "乙仅转述甲关于自由的争论。", EvidenceQuote: "乙在此仅转述甲曾讨论“法则先于自由”的争论，未作独立裁断", AnchorID: "a_34000001", Proposer: "author", AuthorStance: model.StanceReport}}, CreatedAt: time.Now().UTC()},
		}, nil)
		_ = svc.Meta.ReplaceCardConcepts(ctx, map[string][]string{
			"card_t1p":  {"c_freedom"},
			"card_t1b":  {"c_freedom"},
			"card_t2":   {"c_freedom"},
			"card_t3":   {"c_freedom"},
			"card_beta": {"c_freedom"},
		}, map[string]map[string]bool{
			"card_t1p":  {"c_freedom": true},
			"card_t1b":  {"c_freedom": true},
			"card_t2":   {"c_freedom": true},
			"card_t3":   {"c_freedom": true},
			"card_beta": {"c_freedom": true},
		})
		l0Work := len(workSet) == 2 && docT1[0].Zone == "front_paratext" && docT1[0].ContributorRole == "translator"
		claimsIndexed, _ := svc.Meta.ListClaimsByConcept(ctx, "c_freedom")
		l1Work := len(claimsIndexed) == 5
		var l2Work bool
		agWork := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				if callIdx == 0 {
					return &llm.ChatResponse{
						Model: "litmus", FinishReason: "tool_calls",
						ToolCalls: []llm.ToolCall{{ID: "t1", Name: "list_claims", Arguments: `{"concept":"自由"}`}},
					}, nil
				}
				toolOut := req.Messages[len(req.Messages)-1].Content
				l2Work = strings.Contains(toolOut, "《自由辩难》") && strings.Contains(toolOut, "stance=report") && strings.Contains(toolOut, "contributor=张译者")
				return &llm.ChatResponse{
					Content: "甲的多译本主张自由为前提[^a_31000002]，张译者在译序另有阐释[^a_31000001]，乙仅作转述[^a_34000001]。",
					Model:   "litmus", FinishReason: "stop",
				}, nil
			},
		}
		resWork, errWork := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agWork, nil).Run(ctx, agent.RunRequest{
			Question: "各书对自由的立场是什么？",
			BookIDs:  []string{alphaT1.BookID, alphaT2.BookID, alphaT3.BookID, beta.BookID},
		})
		l3Work := errWork == nil && resWork != nil && len(resWork.CitedAnchorIDs) == 3 && strings.Contains(resWork.Answer, "[^a_34000001]:")
		record("G3-1", "跨书对读与同源去重", "甲三译本+译序+乙转述同源识别（必过题）", l0Work, l1Work, l2Work, l3Work, "work_id balance + contributor + stance=report")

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
		l3Miss := resMiss != nil && strings.Contains(resMiss.PartialReason, beta.BookID) && strings.Contains(resMiss.Answer, "对照覆盖提示")
		record("G3-3", "跨书对读与同源去重", "显式对照缺一方时诚实报缺", true, true, true, l3Miss, "missing comparison book flagged")

		// 3.4: Cross-section AttributionWindow preserves NeighborSections and Agent surfaces [跨节归属 ...] in L2
		boundaryBlk := docT1[0].BlockIDs[len(docT1[0].BlockIDs)-1]
		wCross, _ := svc.Meta.GetAttributionWindow(ctx, boundaryBlk, 2)
		l1Cross := wCross != nil && len(wCross.NeighborSections) > 0 && wCross.SectionFor(wCross.After[len(wCross.After)-1]).SectionID != wCross.Section.SectionID
		var l2Cross bool
		agCross := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				if callIdx == 0 {
					return &llm.ChatResponse{
						Model: "litmus", FinishReason: "tool_calls",
						ToolCalls: []llm.ToolCall{{ID: "t1", Name: "get_attribution_window", Arguments: fmt.Sprintf(`{"block_id":%q,"window":2}`, boundaryBlk)}},
					}, nil
				}
				l2Cross = strings.Contains(req.Messages[len(req.Messages)-1].Content, "跨节归属")
				return &llm.ChatResponse{Content: "已核对跨节归属。", Model: "litmus", FinishReason: "stop"}, nil
			},
		}
		_, crossErr := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agCross, nil).Run(ctx, agent.RunRequest{Question: "核对译序末尾归属", BookIDs: []string{alphaT1.BookID}})
		record("G3-4", "跨书对读与同源去重", "跨节邻段归属元数据保留", true, l1Cross, l2Cross, crossErr == nil && l2Cross, "NeighborSections + [跨节归属] in L2")

		// 3.5: Engine.Query prompt includes Zone & Contributor metadata when hitting translator preface
		prov.respond = func(req llm.ChatRequest) string {
			qrefs := extractQRefs(req.Messages[len(req.Messages)-1].Content)
			if len(qrefs) > 0 {
				return fmt.Sprintf("张译者个人阐释[^%s]。", qrefs[0])
			}
			return "无引用。"
		}
		qRes35, qErr35 := eng.Query(ctx, pipeline.QueryOptions{Question: "张译者在导读中阐释了什么？", BookIDs: []string{epubBook.BookID}})
		u35 := prov.lastUserPrompt()
		prov.respond = nil
		l2Attr := qErr35 == nil && strings.Contains(u35, "zone=front_paratext") && strings.Contains(u35, "contributor=张译者")
		l3Attr := qErr35 == nil && qRes35 != nil && len(qRes35.QueryRefs) >= 1
		record("G3-5", "跨书对读与同源去重", "副文本与译者归属显式格式化", true, true, l2Attr, l3Attr, "Query L2 zone=front_paratext + contributor")
	}

	// ---- Group 4: 冷库 index_only 跨语与同名异义 (5 cases) ----
	{
		// 4.1: index_only & unknown bookID excluded from FilterSemanticEligibleBooks + ShouldSkipSemanticSearch
		elig, idxCnt, fErr := retrieval.FilterSemanticEligibleBooks(ctx, svc.Meta, []string{cold.BookID}, true)
		eligUnk, idxUnk, fErrUnk := retrieval.FilterSemanticEligibleBooks(ctx, svc.Meta, []string{"b_nonexistent"}, true)
		l1Excl := fErr == nil && idxCnt == 1 && len(elig) == 0 && retrieval.ShouldSkipSemanticSearch(true, elig, idxCnt) &&
			fErrUnk == nil && retrieval.ShouldSkipSemanticSearch(true, eligUnk, idxUnk)
		record("G4-1", "冷库跨语与同名异义", "index_only 与空范围退出自动语义召回", true, l1Excl, l1Excl, l1Excl, "ShouldSkipSemanticSearch=true")

		// 4.2: index_only still searchable lexically
		coldHits, _ := svc.Search(ctx, storage.SearchQuery{Query: "non-domination", BookIDs: []string{cold.BookID}, Mode: storage.SearchLexical})
		record("G4-2", "冷库跨语与同名异义", "index_only 保留词法可搜", true, len(coldHits) > 0, len(coldHits) > 0, len(coldHits) > 0, "lexical hit on index_only")

		// 4.3: Greek Unicode term λόγος resolves block
		terms := retrieval.ExtractUnicodeTerms("什么是 λόγος？")
		l1Greek := len(terms) > 0
		coldSecs, _ := svc.Meta.ListSections(ctx, cold.BookID, cold.RevisionID)
		resBlks, matchedGreek := retrieval.ResolveSectionBlocks(ctx, svc.Meta, coldSecs[0].SectionID, "什么是 λόγος？", 1)
		record("G4-3", "冷库跨语与同名异义", "希腊文原语 λόγος 落段定位", true, l1Greek, matchedGreek && len(resBlks) == 1, matchedGreek, "Greek Unicode resolved")

		// 4.4: ExactPhrase CJK rare phrase + Interleaved multi-term search
		exactCJK, eErr := svc.Lexical.Search(ctx, storage.SearchQuery{Query: "非域治道", ExactPhrase: true, Limit: 5})
		interHits, iErr := retrieval.InterleavedMultiTermSearch(ctx, svc.Lexical, storage.SearchQuery{ExactPhrase: true}, []string{"non-domination", "自由"}, nil, 6)
		l1Inter := eErr == nil && len(exactCJK) > 0 && iErr == nil && len(interHits) >= 2
		record("G4-4", "冷库跨语与同名异义", "原样短语（含中文二字组）+ 多词轮询交错", true, l1Inter, l1Inter, l1Inter, "ExactPhrase CJK + interleaved")

		// 4.5: Engine.Query Coverage in L2 discloses index_only lexical-only channel
		prov.respond = func(req llm.ChatRequest) string {
			qrefs := extractQRefs(req.Messages[len(req.Messages)-1].Content)
			if len(qrefs) > 0 {
				return fmt.Sprintf("冷库文献探讨 non-domination[^%s]。", qrefs[0])
			}
			return "无引用。"
		}
		qRes45, qErr45 := eng.Query(ctx, pipeline.QueryOptions{Question: "什么是 non-domination？", BookIDs: []string{cold.BookID}})
		u45 := prov.lastUserPrompt()
		prov.respond = nil
		l2Cov := qErr45 == nil && strings.Contains(u45, "index_only")
		l3Cov := qErr45 == nil && qRes45 != nil && len(qRes45.QueryRefs) >= 1
		record("G4-5", "冷库跨语与同名异义", "Coverage 透明披露冷库渠道", true, true, l2Cov, l3Cov, "Query L2 marks index_only")
	}

	// ---- Group 5: preview 漏抽但原文可查 (5 cases) ----
	{
		prevSecs, _ := svc.Meta.ListSections(ctx, previewBook.BookID, previewBook.RevisionID)
		// Seed 1 of 2 sections as extracted card (simulating preview sampling).
		if err := svc.Meta.ReplaceBookCards(ctx, previewBook.BookID, []model.SectionCard{
			{CardID: "card_prev_1", BookID: previewBook.BookID, RevisionID: previewBook.RevisionID, SectionID: prevSecs[0].SectionID, Summary: "概览", CreatedAt: time.Now().UTC()},
		}, nil); err != nil {
			t.Fatal(err)
		}

		// 5.1: Unextracted chapter 2 still hits via Engine.Query lexical search and mints qref
		prov.respond = func(req llm.ChatRequest) string {
			qrefs := extractQRefs(req.Messages[len(req.Messages)-1].Content)
			if len(qrefs) > 0 {
				return fmt.Sprintf("契约信用需要制度约束[^%s]。", qrefs[0])
			}
			return "无引用。"
		}
		qRes51, qErr51 := eng.Query(ctx, pipeline.QueryOptions{Question: "契约信用需要什么？", BookIDs: []string{previewBook.BookID}})
		u51 := prov.lastUserPrompt()
		prov.respond = nil
		l1Prev := qErr51 == nil && strings.Contains(u51, "契约信用需要制度约束")
		l3Prev := qErr51 == nil && qRes51 != nil && len(qRes51.QueryRefs) >= 1
		record("G5-1", "preview 漏抽可查", "未抽卡章节词法命中并签发 qref", true, l1Prev, l1Prev, l3Prev, "Engine.Query hits unextracted ch2")

		// 5.2: Coverage summary in Engine.Query / Agent marks partial/unbuilt status honestly
		prevCov := retrieval.BuildBookChannelCoverage(ctx, svc.Meta, []model.SectionCard{{BookID: previewBook.BookID, SectionID: prevSecs[0].SectionID}}, []string{previewBook.BookID}, true)
		prevText := retrieval.FormatCoverageSummary(prevCov, true)
		l2Prev := strings.Contains(prevText, "1/2 节") && strings.Contains(prevText, "抽样")
		record("G5-2", "preview 漏抽可查", "preview 覆盖诚实标注抽样", true, true, l2Prev, l2Prev, "coverage 1/2 marks sampling")

		// 5.3: Agent multi-term hits unextracted section and cites its qref
		var l2PrevAg bool
		agPrev := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				if callIdx == 0 {
					return &llm.ChatResponse{
						Model: "litmus", FinishReason: "tool_calls",
						ToolCalls: []llm.ToolCall{{ID: "t1", Name: "search_passages", Arguments: fmt.Sprintf(`{"terms":["制度约束"],"book_id":%q}`, previewBook.BookID)}},
					}, nil
				}
				toolOut := req.Messages[len(req.Messages)-1].Content
				l2PrevAg = strings.Contains(toolOut, "契约信用需要制度约束")
				qrs := extractQRefs(toolOut)
				if len(qrs) == 0 {
					return &llm.ChatResponse{Content: "无引用。", Model: "litmus", FinishReason: "stop"}, nil
				}
				return &llm.ChatResponse{Content: fmt.Sprintf("需要制度约束[^%s]。", qrs[0]), Model: "litmus", FinishReason: "stop"}, nil
			},
		}
		resPrevAg, errPrevAg := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agPrev, nil).Run(ctx, agent.RunRequest{
			Question: "制度约束是如何论述的？",
			BookIDs:  []string{previewBook.BookID},
		})
		l3PrevAg := errPrevAg == nil && resPrevAg != nil && len(resPrevAg.QueryRefs) == 1
		record("G5-3", "preview 漏抽可查", "Agent 多词命中未抽卡节", true, l2PrevAg, l2PrevAg, l3PrevAg, "Agent terms hit + qref")

		// 5.4: Agent read_section surfaces read-only clues without polluting whitelist (forged ref quarantined)
		var l2Clue bool
		agClue := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				if callIdx == 0 {
					return &llm.ChatResponse{
						Model: "litmus", FinishReason: "tool_calls",
						ToolCalls: []llm.ToolCall{{ID: "t1", Name: "read_section", Arguments: fmt.Sprintf(`{"book_id":%q,"section_id":%q}`, previewBook.BookID, prevSecs[0].SectionID)}},
					}, nil
				}
				toolOut := req.Messages[len(req.Messages)-1].Content
				l2Clue = strings.Contains(toolOut, "【只读线索提示") && strings.Contains(toolOut, "《理想国》") && strings.Contains(toolOut, "polis")
				return &llm.ChatResponse{Content: "未查证线索不可伪造引用[^qref_clue_fake]。", Model: "litmus", FinishReason: "stop"}, nil
			},
		}
		resClue, errClue := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agClue, nil).Run(ctx, agent.RunRequest{
			Question: "导言提到了什么线索？",
			BookIDs:  []string{previewBook.BookID},
		})
		l3Clue := errClue == nil && resClue != nil && !strings.Contains(resClue.Answer, "qref_clue_fake") && strings.Contains(resClue.Answer, "【待核实")
		record("G5-4", "preview 漏抽可查", "只读线索提示不污染白名单", true, true, l2Clue, l3Clue, "read-only clues in L2 + forged quarantined in L3")

		// 5.5: Real Reindex preserves lexical searchability & Query qref minting without S1 cards
		_, reErr := svc.Reindex(ctx)
		eng = pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, prov, nil)
		prov.respond = func(req llm.ChatRequest) string {
			qrefs := extractQRefs(req.Messages[len(req.Messages)-1].Content)
			if len(qrefs) > 0 {
				return fmt.Sprintf("重索引后仍可直查原典[^%s]。", qrefs[0])
			}
			return "无引用。"
		}
		qRes55, qErr55 := eng.Query(ctx, pipeline.QueryOptions{Question: "制度约束", BookIDs: []string{previewBook.BookID}})
		u55 := prov.lastUserPrompt()
		prov.respond = nil
		l1Re := reErr == nil && qErr55 == nil && strings.Contains(u55, "制度约束")
		l3Re := qErr55 == nil && qRes55 != nil && len(qRes55.QueryRefs) >= 1
		record("G5-5", "preview 漏抽可查", "Reindex 后无卡片书仍可搜并签发 qref", true, l1Re, l1Re, l3Re, "Reindex + Query qref without S1 cards")
	}

	// ---- Group 6: 范围内证据不足与谱系未证实 (5 cases) ----
	{
		// 6.1: Out-of-corpus topic returns 0 hits
		qHits, _ := svc.Search(ctx, storage.SearchQuery{Query: "量子计算芯片架构", Mode: storage.SearchLexical})
		record("G6-1", "证据不足与拒绝越界", "全库空白主题零命中", true, len(qHits) == 0, len(qHits) == 0, len(qHits) == 0, "0 hits on out-of-library topic")

		// 6.2: Out-of-scope anchor quarantined AND unknown book_id leaks 0 hits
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
		unkRes, unkErr := eng.Query(ctx, pipeline.QueryOptions{Question: "自由是什么？", BookIDs: []string{"b_nonexistent"}})
		l3Out := resOut != nil && !strings.Contains(resOut.Answer, "[^a_litmus_1]") && strings.Contains(resOut.Answer, "【待核实") &&
			unkErr == nil && unkRes != nil && len(unkRes.QueryRefs) == 0
		if !l3Out {
			t.Logf("G6-2 debug: resOut=%+v unkRes=%+v unkErr=%v", resOut, unkRes, unkErr)
		}
		record("G6-2", "证据不足与拒绝越界", "范围外锚点与空范围严格隔离", true, true, true, l3Out, "out-of-scope anchor quarantined")

		// 6.3: Agent zero tool call guard triggers on BOTH Turn 1 AND Turn 2 (with History)
		agZero1 := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				return &llm.ChatResponse{Content: "直接凭空作答。", Model: "litmus", FinishReason: "stop"}, nil
			},
		}
		resZero1, _ := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agZero1, nil).Run(ctx, agent.RunRequest{Question: "未知问题", MaxSteps: 2})
		agZero2 := &litmusAgentProvider{
			step: func(callIdx int, req llm.ChatRequest) (*llm.ChatResponse, error) {
				return &llm.ChatResponse{Content: "追问轮也直接作答。", Model: "litmus", FinishReason: "stop"}, nil
			},
		}
		resZero2, _ := agent.NewRunner(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, agZero2, nil).Run(ctx, agent.RunRequest{
			Question: "继续追问",
			MaxSteps: 2,
			History:  []agent.HistoryTurn{{Role: "user", Content: "上轮问题"}, {Role: "assistant", Content: "上轮回答"}},
		})
		l3Zero := resZero1 != nil && resZero1.PartialReason != "" && resZero2 != nil && resZero2.PartialReason != ""
		record("G6-3", "证据不足与拒绝越界", "首轮与追问零工具调用均触发防护", true, true, true, l3Zero, "turn1 & turn2 zero-tool PartialReason")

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
