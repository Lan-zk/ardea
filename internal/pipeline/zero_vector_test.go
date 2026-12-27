package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/retrieval"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
)

func TestZeroVectorS1BridgeFieldsPreservedAndBounded(t *testing.T) {
	ctx := t.Context()
	prov := &taxAIProv{
		chatJSONFn: func(req llm.ChatRequest) (string, error) {
			return `{
				"summary": "讨论预定与恩典的关系",
				"mentions": [
					{
						"surface": "预定论",
						"kind": "concept",
						"canonical_key": "  predestination  ",
						"aliases": ["前定论", "Predestination", "多出第三个别名应被截断", "预定论"]
					}
				],
				"claims": [
					{
						"proposition": "预定与恩典密不可分",
						"proposer": "author",
						"author_stance": "endorse",
						"modality": "certain",
						"evidence_quote": "预定与恩典密不可分。"
					}
				]
			}`, nil
		},
	}
	e, _, _ := taxAISetup(t, prov)
	rawText := "预定与恩典密不可分。"
	norm, spans := anchor.Normalize(rawText)
	doc := &model.CanonicalDocument{
		Book:     model.Book{BookID: "b_s1_bridge", Title: "神学导论"},
		Revision: model.Revision{RevisionID: "rev1"},
		Sections: []model.Section{{SectionID: "sec1", RevisionID: "rev1", Title: "第一章", HeadingPath: []string{"第一章"}}},
		Blocks: []model.Block{{
			BlockID: "blk1", BookID: "b_s1_bridge", RevisionID: "rev1", SectionID: "sec1",
			Kind: model.BlockParagraph, RawText: rawText, NormText: norm, NormToRaw: spans,
		}},
	}
	b := e.newBuild(BuildOptions{Mode: "full"})
	card, anchors, err := b.extractOne(ctx, sectionTask{doc: doc, sec: doc.Sections[0], text: rawText})
	if err != nil {
		t.Fatal(err)
	}
	if len(anchors) != 1 || anchors[0].Status != model.AnchorActive {
		t.Fatalf("expected 1 active anchor, got %+v", anchors)
	}
	if len(card.Mentions) != 1 {
		t.Fatalf("expected 1 mention, got %+v", card.Mentions)
	}
	m := card.Mentions[0]
	if m.CanonicalKey != "predestination" {
		t.Fatalf("canonical_key = %q, want predestination", m.CanonicalKey)
	}
	if !slices.Equal(m.Aliases, []string{"前定论", "Predestination"}) {
		t.Fatalf("aliases = %v, want [前定论 Predestination] (bounded to max 2, self-surface deduped)", m.Aliases)
	}
}

func TestZeroVectorS2FourChannelsBridgeAliasesAndNoCurationMutation(t *testing.T) {
	ctx := t.Context()
	var seenMergePayloads []string
	var discoveryCalls int
	prov := &taxAIProv{
		chatJSONFn: func(req llm.ChatRequest) (string, error) {
			sys := req.Messages[0].Content
			user := req.Messages[1].Content
			switch {
			case strings.Contains(sys, `JSON: {"decisions":`):
				return `{"decisions":[]}`, nil
			case strings.Contains(sys, `JSON: {"candidates":`):
				discoveryCalls++
				// Channel D nominates "城邦宪政" <-> "Politeia" and an invalid hallucinated root "不存在的幻觉概念".
				return `{"candidates":[["城邦宪政","Politeia"],["城邦宪政","不存在的幻觉概念"]]}`, nil
			default:
				seenMergePayloads = append(seenMergePayloads, user)
				var batch []candidate
				if err := json.Unmarshal([]byte(user), &batch); err != nil {
					return "", err
				}
				var merges [][]string
				for _, c := range batch {
					merges = append(merges, []string{c.A, c.B})
				}
				raw, _ := json.Marshal(map[string]any{"merges": merges})
				return string(raw), nil
			}
		},
	}
	e, svc, _ := taxAISetup(t, prov)
	b1 := taxAIAddBook(t, svc, "政治哲学甲", "# 一\n\n作者讨论阿奎那（Aquinas）与预定论。\n", []string{"哲学/政治哲学"}, "academic")
	b2 := taxAIAddBook(t, svc, "政治哲学乙", "# 二\n\nPoliteia 与前定论及宪政主义。\n", []string{"哲学/政治哲学"}, "academic")

	aliasesPath := filepath.Join(svc.Lib.Root, "curation", "aliases.yaml")
	aliasesBefore, _ := os.ReadFile(aliasesPath)

	cards := []model.SectionCard{
		{
			CardID:  "c_ch_1",
			BookID:  b1.BookID,
			Summary: "阿奎那（Aquinas）讨论预定论、宪政主义制度与城邦宪政。",
			Mentions: []model.Mention{
				// Channel A: inline parenthetical bilingual pair
				{Surface: "阿奎那", Kind: "entity"},
				// Channel B: CanonicalKey bridge ("predestination") + Mention.Aliases
				{Surface: "预定论", Kind: "concept", CanonicalKey: "predestination", Aliases: []string{"神圣预定"}},
				// Channel C: lexical morphology similarity ("宪政主义" vs "宪政主义制度")
				{Surface: "宪政主义制度", Kind: "concept"},
				// Channel D: bucketed LLM discovery ("城邦宪政" vs "Politeia")
				{Surface: "城邦宪政", Kind: "concept"},
			},
		},
		{
			CardID:  "c_ch_2",
			BookID:  b2.BookID,
			Summary: "Aquinas 论述前定论、宪政主义与 Politeia。",
			Mentions: []model.Mention{
				{Surface: "Aquinas", Kind: "entity"},
				{Surface: "前定论", Kind: "concept", CanonicalKey: "predestination"},
				{Surface: "宪政主义", Kind: "concept"},
				{Surface: "Politeia", Kind: "concept"},
			},
		},
	}

	b := e.newBuild(BuildOptions{Mode: "full"})
	concepts, err := b.mergeConcepts(ctx, cards)
	if err != nil {
		t.Fatal(err)
	}
	if discoveryCalls == 0 {
		t.Fatal("expected Channel D bucketed LLM discovery call")
	}
	if len(seenMergePayloads) == 0 || !strings.Contains(seenMergePayloads[0], `"tags_a"`) || !strings.Contains(seenMergePayloads[0], "哲学/政治哲学") {
		t.Fatalf("expected TagsA/TagsB in s2_merge.md payload, got: %v", seenMergePayloads)
	}

	lookup := conceptLookup(concepts)
	for _, pair := range [][2]string{
		{"阿奎那", "Aquinas"},
		{"预定论", "前定论"},
		{"宪政主义", "宪政主义制度"},
		{"城邦宪政", "Politeia"},
	} {
		if lookup[pair[0]] == "" || lookup[pair[0]] != lookup[pair[1]] {
			t.Fatalf("expected %q and %q merged, lookup=%+v", pair[0], pair[1], lookup)
		}
	}
	if lookup["不存在的幻觉概念"] != "" {
		t.Fatalf("hallucinated Channel D root must be rejected: %+v", lookup)
	}
	// Collected CanonicalKey ("predestination") and Mention.Aliases ("神圣预定") are carried into Concept.Aliases for Bleve indexing.
	if lookup["predestination"] == "" || lookup["predestination"] != lookup["预定论"] {
		t.Fatalf("expected CanonicalKey carried into Concept.Aliases, lookup=%+v", lookup)
	}
	if lookup["神圣预定"] == "" || lookup["神圣预定"] != lookup["预定论"] {
		t.Fatalf("expected Mention.Aliases carried into Concept.Aliases, lookup=%+v", lookup)
	}

	// curation/aliases.yaml must never be mutated by S2 bridge collection.
	aliasesAfter, _ := os.ReadFile(aliasesPath)
	if !reflect.DeepEqual(aliasesBefore, aliasesAfter) {
		t.Fatalf("curation/aliases.yaml was mutated by S2")
	}
}

func TestZeroVectorS3StructuralAffinityAndLLMOrphanMerge(t *testing.T) {
	ctx := t.Context()
	orphanLLMCalls := 0
	prov := &taxAIProv{
		chatJSONFn: func(req llm.ChatRequest) (string, error) {
			sys := req.Messages[0].Content
			if strings.Contains(sys, `JSON: {"assignments":`) {
				orphanLLMCalls++
				// Map orphan 0 -> cluster 0, orphan 1 -> -1 (keep standalone), orphan 2 -> out-of-range 99 (triggers tag fallback).
				return `{"assignments":[{"orphan_idx":0,"target_cluster_idx":0},{"orphan_idx":1,"target_cluster_idx":-1},{"orphan_idx":2,"target_cluster_idx":99}]}`, nil
			}
			return `{"title":"主题","intro":"导语"}`, nil
		},
	}
	e, svc, _ := taxAISetup(t, prov)
	b1 := taxAIAddBook(t, svc, "近代史甲", "# 一\n\n启蒙运动与工业革命。\n", []string{"历史/近代史"}, "academic")
	b2 := taxAIAddBook(t, svc, "近代史乙", "# 二\n\n民族国家。\n", []string{"历史/近代史"}, "academic")
	b3 := taxAIAddBook(t, svc, "美学专论", "# 三\n\n崇高感。\n", []string{"哲学/美学"}, "academic")

	// Human SKOS relation should add an affinity edge; ai_suggested relation must NOT.
	if err := svc.SaveConceptRelations(ctx, []model.ConceptRelation{
		{Subject: "民族国家", Related: []string{"主权理论"}, Source: model.TagSourceHuman},
		{Subject: "崇高感", Related: []string{"工业革命"}, Source: model.TagSourceAISuggested},
	}); err != nil {
		t.Fatal(err)
	}

	concepts := []model.Concept{
		{ConceptID: "c_enlight", Canonical: "启蒙运动", Kind: "concept"},
		{ConceptID: "c_ind", Canonical: "工业革命", Kind: "concept"},
		{ConceptID: "c_nation", Canonical: "民族国家", Kind: "concept"},
		{ConceptID: "c_sov", Canonical: "主权理论", Kind: "concept"},
		{ConceptID: "c_sub", Canonical: "崇高感", Kind: "concept"},
	}
	cards := []model.SectionCard{
		{CardID: "card_1", BookID: b1.BookID, Summary: "启蒙与工业", Mentions: []model.Mention{{Surface: "启蒙运动"}, {Surface: "工业革命"}}},
		{CardID: "card_2", BookID: b2.BookID, Summary: "民族国家兴起", Mentions: []model.Mention{{Surface: "民族国家"}}},
		{CardID: "card_3", BookID: b3.BookID, Summary: "美学崇高", Mentions: []model.Mention{{Surface: "崇高感"}}},
	}

	b := e.newBuild(BuildOptions{Mode: "full"})
	tree, err := b.createMap(ctx, cards, concepts)
	if err != nil {
		t.Fatal(err)
	}

	var sawCooccur, sawTagAffinity, sawSKOSAffinity, sawAIAffinity bool
	degreeAffinity := map[string]int{}
	for _, edge := range tree.Edges {
		switch edge.Kind {
		case "cooccur":
			if edge.SourceSlug == "c_enlight" && edge.TargetSlug == "c_ind" {
				sawCooccur = true
			}
		case "affinity":
			if edge.Weight != 0.25 {
				t.Fatalf("expected affinity weight 0.25, got %v", edge.Weight)
			}
			degreeAffinity[edge.SourceSlug]++
			degreeAffinity[edge.TargetSlug]++
			pair := edge.SourceSlug + "|" + edge.TargetSlug
			if pair == "c_enlight|c_nation" || pair == "c_ind|c_nation" {
				sawTagAffinity = true
			}
			if pair == "c_nation|c_sov" {
				sawSKOSAffinity = true
			}
			if strings.Contains(pair, "c_sub") {
				sawAIAffinity = true
			}
		}
	}
	if !sawCooccur || !sawTagAffinity || !sawSKOSAffinity {
		t.Fatalf("missing expected cooccur/secondary-tag/SKOS affinity edges: %+v", tree.Edges)
	}
	if sawAIAffinity {
		t.Fatalf("ai_suggested SKOS relation must not produce affinity edge: %+v", tree.Edges)
	}
	for cid, deg := range degreeAffinity {
		if deg > 5 {
			t.Fatalf("concept %s exceeded max 5 affinity edges: %d", cid, deg)
		}
	}

	// Direct unit check on mergeOrphanClusters: LLM assignment, -1 standalone preservation, and out-of-bounds tag fallback.
	names := map[string]string{"k1": "K1", "k2": "K2", "k3": "K3", "k4": "K4", "o0": "O0", "o1": "O1", "o2": "O2"}
	freq := map[string]int{"k1": 3, "k2": 2, "k3": 2, "k4": 2}
	sum := map[string]string{"k1": "s", "k2": "s", "k3": "s", "k4": "s"}
	ctags := map[string]map[string]bool{
		"k1": {"哲学": true},
		"k3": {"历史/近代史": true},
		"o2": {"历史/近代史": true},
	}
	orphanLLMCalls = 0
	merged := b.mergeOrphanClusters(ctx, [][]string{{"k1", "k2"}, {"k3", "k4"}, {"o0"}, {"o1"}, {"o2"}}, names, freq, sum, ctags)
	if orphanLLMCalls != 1 {
		t.Fatalf("expected 1 LLM call for orphan merge, got %d", orphanLLMCalls)
	}
	if len(merged) != 3 {
		t.Fatalf("expected 3 clusters (2 base + 1 standalone -1), got %v", merged)
	}
	var sawO0InK1, sawO1Standalone, sawO2InK3 bool
	for _, grp := range merged {
		if slices.Contains(grp, "k1") && slices.Contains(grp, "o0") {
			sawO0InK1 = true
		}
		if slices.Equal(grp, []string{"o1"}) {
			sawO1Standalone = true
		}
		if slices.Contains(grp, "k3") && slices.Contains(grp, "o2") {
			sawO2InK3 = true
		}
	}
	if !sawO0InK1 || !sawO1Standalone || !sawO2InK3 {
		t.Fatalf("unexpected orphan merge distribution: %v", merged)
	}

	// Zero orphans -> zero LLM calls.
	orphanLLMCalls = 0
	_ = b.mergeOrphanClusters(ctx, [][]string{{"k1", "k2"}, {"k3", "k4"}}, names, freq, sum, ctags)
	if orphanLLMCalls != 0 {
		t.Fatalf("expected 0 LLM calls when orphans empty, got %d", orphanLLMCalls)
	}
}

func TestZeroVectorS4OneShotSubdimensionSplitInvariantsAndFallback(t *testing.T) {
	ctx := t.Context()
	cards := make([]model.SectionCard, 7)
	for i := range cards {
		cards[i] = model.SectionCard{
			CardID:    fmt.Sprintf("card_%d", i+1),
			BookID:    fmt.Sprintf("b_%d", i%2+1),
			SectionID: fmt.Sprintf("sec_%d", i+1),
			Summary:   fmt.Sprintf("第 %d 节摘要", i+1),
		}
	}

	// Case 1: LLM returns duplicate IDs, unknown ID, omits card_6 & card_7, and puts 4 cards into group 1 with maxCards=3.
	prov := &taxAIProv{
		chatJSONFn: func(req llm.ChatRequest) (string, error) {
			return `{"groups":[
				{"title":"核心维度甲","card_ids":["card_1","card_2","card_3","card_4","card_1","unknown_99"]},
				{"title":"核心维度乙","card_ids":["card_5"]}
			]}`, nil
		},
	}
	e, _, _ := taxAISetup(t, prov)
	b := e.newBuild(BuildOptions{Mode: "full"})
	groups, names, err := b.splitCardsBySubdimension(ctx, "自由概念", cards, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) < 2 || len(groups) != len(names) {
		t.Fatalf("unexpected groups/names: %d vs %d", len(groups), len(names))
	}
	seen := map[string]int{}
	for idx, grp := range groups {
		if len(grp) == 0 || len(grp) > 3 {
			t.Fatalf("group %d (%q) violated 1..maxCards(3) bound: len=%d", idx, names[idx], len(grp))
		}
		for _, c := range grp {
			seen[c.CardID]++
		}
	}
	if len(seen) != len(cards) {
		t.Fatalf("expected lossless coverage of all %d cards, got %v", len(cards), seen)
	}
	for id, cnt := range seen {
		if cnt != 1 {
			t.Fatalf("card %s appeared %d times across groups", id, cnt)
		}
	}

	// Case 2: LLM fails or returns <2 valid groups -> deterministic fallback split still covers all cards <= maxCards.
	provFail := &taxAIProv{
		chatJSONFn: func(req llm.ChatRequest) (string, error) {
			return "", errors.New("llm unavailable")
		},
	}
	eFail, _, _ := taxAISetup(t, provFail)
	bFail := eFail.newBuild(BuildOptions{Mode: "full"})
	fbGroups, fbNames, err := bFail.splitCardsBySubdimension(ctx, "自由概念", cards, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(fbGroups) != 3 || len(fbNames) != 3 {
		t.Fatalf("expected 3 deterministic fallback chunks for 7 cards @ maxCards=3, got %d", len(fbGroups))
	}
	total := 0
	for _, g := range fbGroups {
		if len(g) > 3 {
			t.Fatalf("fallback chunk exceeded maxCards=3: %d", len(g))
		}
		total += len(g)
	}
	if total != len(cards) {
		t.Fatalf("fallback lost cards: got %d want %d", total, len(cards))
	}
}

func TestZeroVectorQueryLexicalAndExpandedWeightedRRF(t *testing.T) {
	ctx := context.Background()
	eng, prov, _ := setupQueryFixEngine(t, nil)
	lex := eng.Lexical.(*queryFixLexicalIndex)
	// Primary query hits b4; LLM expanded term "λόγος" hits b2.
	lex.hits = []storage.SearchHit{
		{Kind: "block", BookID: "bk1", BlockID: "b4", DocID: "b4"},
	}
	lex.termHits = map[string][]storage.SearchHit{
		"λόγος": {{Kind: "block", BookID: "bk1", BlockID: "b2", DocID: "b2"}},
	}
	prov.expandTerms = []string{"λόγος", "城邦正义"}

	cands, err := eng.queryBlockCandidatesScoped(ctx, "城邦中的理性原则", "城邦中的理性原则", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if prov.jsonCalls != 1 {
		t.Fatalf("expected 1 Fast LLM expansion call, got %d", prov.jsonCalls)
	}
	if len(cands) < 2 {
		t.Fatalf("expected primary + expanded block candidates fused via RRF, got %+v", cands)
	}
	// Primary weight 1.0 > expanded weight 0.45 at rank 0 -> b4 ranks ahead of b2, and both are present.
	if cands[0].BlockID != "b4" || cands[1].BlockID != "b2" {
		t.Fatalf("expected primary b4 (weight 1.0) before expanded b2 (weight 0.45), got %+v", cands)
	}
	if cands[1].MatchKind != retrieval.MatchKindBlock {
		t.Fatalf("expected expanded term hit b2 to be MatchKindBlock, got %+v", cands[1])
	}

	// Fail-open when LLM expansion errors: primary lexical hit still succeeds without error.
	prov.expandErr = errors.New("expansion timeout")
	candsFallback, err := eng.queryBlockCandidatesScoped(ctx, "城邦中的理性原则", "城邦中的理性原则", nil, false)
	if err != nil {
		t.Fatalf("expected fail-open on expansion error, got %v", err)
	}
	if len(candsFallback) != 1 || candsFallback[0].BlockID != "b4" {
		t.Fatalf("expected primary hit b4 preserved on fail-open, got %+v", candsFallback)
	}
	_ = service.AddOptions{}
}
