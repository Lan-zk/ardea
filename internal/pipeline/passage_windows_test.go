package pipeline

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

func passageTestDoc() *model.CanonicalDocument {
	oversized := strings.Repeat("这是一个很长的中文句子，用来验证多字节字符切分不会破坏UTF-8边界。", 80)
	doc := &model.CanonicalDocument{
		SchemaVersion: "1",
		Book: model.Book{
			BookID:      "book-1",
			Title:       "测试之书",
			Author:      "原作者",
			ActiveRevID: "rev-1",
		},
		Revision: model.Revision{RevisionID: "rev-1", BookID: "book-1"},
		Sections: []model.Section{
			{
				SectionID:   "sec-1",
				BookID:      "book-1",
				RevisionID:  "rev-1",
				Seq:         1,
				HeadingPath: []string{"第一章", "导论"},
				Title:       "导论",
				Zone:        "body",
				Contributor: "作者甲",
			},
			{
				SectionID:   "sec-2",
				BookID:      "book-1",
				RevisionID:  "rev-1",
				Seq:         2,
				HeadingPath: []string{"第二章"},
				Title:       "第二章",
				Zone:        "body",
				Contributor: "译者乙",
			},
			{
				SectionID:   "sec-3",
				BookID:      "book-1",
				RevisionID:  "rev-1",
				Seq:         3,
				HeadingPath: []string{"附录"},
				Title:       "附录",
				Zone:        "front_paratext",
				Contributor: "作者甲",
			},
		},
		Blocks: []model.Block{
			{BlockID: "b-head", BookID: "book-1", RevisionID: "rev-1", SectionID: "sec-1", Kind: model.BlockHeading, HeadingLevel: 1, RawText: "第一章 导论"},
			{BlockID: "b-1", BookID: "book-1", RevisionID: "rev-1", SectionID: "sec-1", Kind: model.BlockParagraph, RawText: "第一段正文，包含中文与English混合文本。"},
			{BlockID: "b-2", BookID: "book-1", RevisionID: "rev-1", SectionID: "sec-1", Kind: model.BlockParagraph, RawText: oversized},
			{BlockID: "b-3", BookID: "book-1", RevisionID: "rev-1", SectionID: "sec-2", Kind: model.BlockQuote, RawText: "  引用段落，前导空格也属于原典区间。  "},
			{BlockID: "b-4", BookID: "book-1", RevisionID: "rev-1", SectionID: "sec-3", Kind: model.BlockParagraph, RawText: "序言副文本不应被计入正文合格块。"},
		},
		Footnotes: []model.Block{
			{BlockID: "fn-1", BookID: "book-1", RevisionID: "rev-1", SectionID: "sec-1", Kind: model.BlockFootnote, RawText: "脚注一：说明文字。"},
			{BlockID: "fn-2", BookID: "book-1", RevisionID: "rev-1", SectionID: "sec-2", Kind: model.BlockFootnote, RawText: "脚注二：另一条说明。"},
		},
		Coverage: []model.BlockCoverageEntry{
			{BlockID: "b-head", SectionID: "sec-1", Stream: "body", Disposition: "navigation"},
			{BlockID: "b-1", SectionID: "sec-1", Stream: "body", Disposition: "content"},
			{BlockID: "b-2", SectionID: "sec-1", Stream: "body", Disposition: "content"},
			{BlockID: "b-3", SectionID: "sec-2", Stream: "body", Disposition: "content"},
			{BlockID: "b-4", SectionID: "sec-3", Stream: "body", Disposition: "paratext"},
			{BlockID: "fn-1", SectionID: "sec-1", Stream: "footnote", Disposition: "content"},
			{BlockID: "fn-2", SectionID: "sec-2", Stream: "footnote", Disposition: "content"},
		},
	}
	return doc
}

func TestPassageExperimentDefaultsOff(t *testing.T) {
	cfg := model.ExperimentsConfig{}
	if cfg.PassageWindowVectors || cfg.PropositionVectors || cfg.SubgraphPPR || cfg.RerankEnabled || cfg.PassagePrefixMode != "" {
		t.Fatalf("zero ExperimentsConfig must leave all flags off, got %+v", cfg)
	}
	if err := cfg.ApplyDefaults(); err != nil {
		t.Fatalf("ApplyDefaults: %v", err)
	}
	if cfg.PassagePrefixMode != PassagePrefixNone {
		t.Fatalf("default prefix mode = %q, want %q", cfg.PassagePrefixMode, PassagePrefixNone)
	}

	called := false
	opts := PassageWindowOptions{
		PrefixMode: PassagePrefixLLMContext,
		PrefixGenerator: func(ctx context.Context, w PassageWindow) (string, error) {
			called = true
			return "should-not-run", nil
		},
	}
	windows, err := MaybeBuildPassageWindows(model.ExperimentsConfig{}, passageTestDoc(), opts)
	if err != nil || windows != nil {
		t.Fatalf("disabled MaybeBuildPassageWindows = (%v, %v), want (nil, nil)", windows, err)
	}
	if called {
		t.Fatal("disabled passage window vectors must not invoke PrefixGenerator")
	}
	if got := BuildPropositionEmbedInputs(model.ExperimentsConfig{}, "book", []model.EvidenceUnit{{ID: "u1", Kind: "definition", Statement: "定义"}}); got != nil {
		t.Fatalf("disabled proposition vectors = %v, want nil", got)
	}
}

func TestPassageWindowsUnionCoverage(t *testing.T) {
	doc := passageTestDoc()
	windows, err := BuildPassageWindows(doc, PassageWindowOptions{MaxRunes: 120})
	if err != nil {
		t.Fatalf("BuildPassageWindows: %v", err)
	}
	if len(windows) == 0 {
		t.Fatal("expected windows")
	}
	if err := VerifyUnionCoverage(doc, windows); err != nil {
		t.Fatalf("VerifyUnionCoverage: %v", err)
	}
	// The oversized block must have been split into multiple owned windows.
	oversizedCount := 0
	for _, w := range windows {
		if w.BlockID == "b-2" {
			oversizedCount++
			if utf8.RuneCountInString(w.RawText) > 120 {
				t.Fatalf("window %s exceeds max runes: %d", w.WindowID, utf8.RuneCountInString(w.RawText))
			}
			if !utf8.ValidString(w.RawText) {
				t.Fatalf("window %s has invalid UTF-8", w.WindowID)
			}
		}
	}
	if oversizedCount < 2 {
		t.Fatalf("oversized block windows = %d, want >= 2", oversizedCount)
	}
	// Adjacency metadata links same-block neighbors without duplicating ownership.
	for i, w := range windows {
		if w.PrevOverlap != "" {
			prev := windows[i-1]
			if prev.WindowID != w.PrevOverlap || prev.BlockID != w.BlockID {
				t.Fatalf("window %s PrevOverlap=%q does not match prior same-block window", w.WindowID, w.PrevOverlap)
			}
		}
		if w.NextOverlap != "" {
			next := windows[i+1]
			if next.WindowID != w.NextOverlap || next.BlockID != w.BlockID {
				t.Fatalf("window %s NextOverlap=%q does not match next same-block window", w.WindowID, w.NextOverlap)
			}
		}
	}
	// Ineligible blocks (heading, paratext) must not be owned by any window.
	for _, w := range windows {
		if w.BlockID == "b-head" || w.BlockID == "b-4" {
			t.Fatalf("ineligible block %s received window %s", w.BlockID, w.WindowID)
		}
	}
}

func TestPassageBoundaryIsolation(t *testing.T) {
	doc := passageTestDoc()
	windows, err := BuildPassageWindows(doc, PassageWindowOptions{MaxRunes: 100})
	if err != nil {
		t.Fatalf("BuildPassageWindows: %v", err)
	}
	sections := map[string]model.Section{}
	blocks := map[string]model.Block{}
	for _, s := range doc.Sections {
		sections[s.SectionID] = s
	}
	for _, b := range doc.Blocks {
		blocks[b.BlockID] = b
	}
	for _, fn := range doc.Footnotes {
		blocks[fn.BlockID] = fn
	}
	for _, w := range windows {
		b := blocks[w.BlockID]
		sec := sections[b.SectionID]
		if w.SectionID != b.SectionID {
			t.Fatalf("window %s crosses section boundary: window=%s block=%s", w.WindowID, w.SectionID, b.SectionID)
		}
		if w.Zone != sec.Zone {
			t.Fatalf("window %s zone=%q, section zone=%q", w.WindowID, w.Zone, sec.Zone)
		}
		if w.Contributor != sec.Contributor {
			t.Fatalf("window %s contributor=%q, section contributor=%q", w.WindowID, w.Contributor, sec.Contributor)
		}
		if strings.HasPrefix(w.BlockID, "fn-") {
			if w.Stream != PassageStreamFootnote {
				t.Fatalf("footnote window %s stream=%q", w.WindowID, w.Stream)
			}
		} else if w.Stream != PassageStreamBody {
			t.Fatalf("body window %s stream=%q", w.WindowID, w.Stream)
		}
		// Owned span belongs to exactly this block and this section; no merge
		// across heading/zone/contributor/stream was possible.
		if w.RawText != b.RawText[w.RawStart:w.RawEnd] {
			t.Fatalf("window %s text does not match owned block span", w.WindowID)
		}
	}
	// Verify a window from sec-1 never carries sec-2 metadata and vice versa.
	seenContributor := map[string]string{}
	for _, w := range windows {
		if prev, ok := seenContributor[w.SectionID]; ok && prev != w.Contributor {
			t.Fatalf("section %s mixed contributors %q and %q", w.SectionID, prev, w.Contributor)
		}
		seenContributor[w.SectionID] = w.Contributor
	}
}

func TestPassageVerifyUnionCoverageDetectsGaps(t *testing.T) {
	doc := passageTestDoc()
	windows, err := BuildPassageWindows(doc, PassageWindowOptions{MaxRunes: 120})
	if err != nil {
		t.Fatalf("BuildPassageWindows: %v", err)
	}

	// Drop a window in the middle of an oversized block -> gap.
	dropIdx := -1
	for i, w := range windows {
		if w.BlockID == "b-2" {
			dropIdx = i
			break
		}
	}
	if dropIdx < 0 {
		t.Fatal("missing oversized block window")
	}
	gapped := append([]PassageWindow(nil), windows[:dropIdx]...)
	gapped = append(gapped, windows[dropIdx+1:]...)
	if err := VerifyUnionCoverage(doc, gapped); err == nil {
		t.Fatal("expected gap error after dropping a window")
	}

	// Truncate a window early -> tail gap.
	truncated := append([]PassageWindow(nil), windows...)
	for i := range truncated {
		if truncated[i].BlockID == "b-1" {
			truncated[i].RawEnd--
			truncated[i].RawText = doc.Blocks[1].RawText[truncated[i].RawStart:truncated[i].RawEnd]
			break
		}
	}
	if err := VerifyUnionCoverage(doc, truncated); err == nil {
		t.Fatal("expected tail gap error")
	}

	// Invalid range.
	invalid := append([]PassageWindow(nil), windows...)
	invalid[0].RawStart = -1
	if err := VerifyUnionCoverage(doc, invalid); err == nil {
		t.Fatal("expected invalid range error")
	}

	// Overlap: extend one window into the next owned span.
	overlap := append([]PassageWindow(nil), windows...)
	for i := range overlap {
		if overlap[i].BlockID == "b-2" && overlap[i].NextOverlap != "" {
			overlap[i].RawEnd++
			overlap[i].RawText = doc.Blocks[2].RawText[overlap[i].RawStart:overlap[i].RawEnd]
			break
		}
	}
	if err := VerifyUnionCoverage(doc, overlap); err == nil {
		t.Fatal("expected overlap error")
	}

	// Unknown block.
	unknown := append([]PassageWindow(nil), windows...)
	unknown[0].BlockID = "missing-block"
	if err := VerifyUnionCoverage(doc, unknown); err == nil {
		t.Fatal("expected unknown block error")
	}

	// Tampered RawText.
	tampered := append([]PassageWindow(nil), windows...)
	tampered[0].RawText = "篡改"
	if err := VerifyUnionCoverage(doc, tampered); err == nil {
		t.Fatal("expected raw text mismatch error")
	}
}

func TestPassagePrefixAblationAndIsolation(t *testing.T) {
	doc := passageTestDoc()

	// none: empty prefix everywhere.
	noneWindows, err := BuildPassageWindows(doc, PassageWindowOptions{PrefixMode: PassagePrefixNone, MaxRunes: 200})
	if err != nil {
		t.Fatalf("none mode: %v", err)
	}
	for _, w := range noneWindows {
		if w.Prefix != "" {
			t.Fatalf("none mode produced prefix %q", w.Prefix)
		}
		if w.EmbedText() != w.RawText || w.LexicalSearchText() != w.RawText || w.CitationText() != w.RawText {
			t.Fatalf("none mode text isolation failed for %s", w.WindowID)
		}
		if w.PrefixMode != PassagePrefixNone {
			t.Fatalf("PrefixMode = %q", w.PrefixMode)
		}
	}

	// deterministic_header: stable header with title/heading/zone/contributor.
	detWindows, err := BuildPassageWindows(doc, PassageWindowOptions{PrefixMode: PassagePrefixDeterministicHeader, MaxRunes: 200})
	if err != nil {
		t.Fatalf("deterministic_header mode: %v", err)
	}
	detAgain, err := BuildPassageWindows(doc, PassageWindowOptions{PrefixMode: PassagePrefixDeterministicHeader, MaxRunes: 200})
	if err != nil {
		t.Fatalf("deterministic_header rerun: %v", err)
	}
	for i, w := range detWindows {
		if w.WindowID != detAgain[i].WindowID || w.Prefix != detAgain[i].Prefix || w.InputHash != detAgain[i].InputHash {
			t.Fatalf("deterministic_header mode is not deterministic at %d", i)
		}
		if !strings.Contains(w.Prefix, "测试之书") || !strings.Contains(w.Prefix, w.Zone) || !strings.Contains(w.Prefix, w.Contributor) {
			t.Fatalf("deterministic header missing metadata: %q", w.Prefix)
		}
		if w.EmbedText() != w.Prefix+"\n"+w.RawText {
			t.Fatalf("EmbedText must be prefix + newline + raw text")
		}
		if w.LexicalSearchText() != w.RawText || w.CitationText() != w.RawText {
			t.Fatalf("prefix leaked into lexical/citation text for %s", w.WindowID)
		}
		if strings.Contains(w.RawText, w.Prefix) {
			t.Fatalf("prefix entered RawText for %s", w.WindowID)
		}
	}
	foundHeading := false
	for _, w := range detWindows {
		if w.BlockID == "b-1" && strings.Contains(w.Prefix, "第一章 > 导论") {
			foundHeading = true
		}
	}
	if !foundHeading {
		t.Fatal("deterministic header did not include heading path")
	}

	// llm_context: caller-supplied generator only, strictly isolated to vector text and artifact.
	genCalls := 0
	llmWindows, err := BuildPassageWindows(doc, PassageWindowOptions{
		PrefixMode: PassagePrefixLLMContext,
		MaxRunes:   200,
		PrefixGenerator: func(ctx context.Context, w PassageWindow) (string, error) {
			genCalls++
			return "LLM_CONTEXT::" + w.WindowID + "::" + w.BlockID, nil
		},
	})
	if err != nil {
		t.Fatalf("llm_context mode: %v", err)
	}
	if genCalls != len(llmWindows) {
		t.Fatalf("PrefixGenerator calls = %d, windows = %d", genCalls, len(llmWindows))
	}
	for _, w := range llmWindows {
		prefix := "LLM_CONTEXT::" + w.WindowID + "::" + w.BlockID
		if w.Prefix != prefix {
			t.Fatalf("window %s prefix = %q, want %q", w.WindowID, w.Prefix, prefix)
		}
		if !strings.Contains(w.EmbedText(), prefix) {
			t.Fatalf("EmbedText missing llm prefix for %s", w.WindowID)
		}
		if strings.Contains(w.RawText, "LLM_CONTEXT::") {
			t.Fatalf("llm prefix leaked into RawText for %s", w.WindowID)
		}
		if strings.Contains(w.LexicalSearchText(), "LLM_CONTEXT::") || w.LexicalSearchText() != w.RawText {
			t.Fatalf("llm prefix leaked into LexicalSearchText for %s", w.WindowID)
		}
		if strings.Contains(w.CitationText(), "LLM_CONTEXT::") || w.CitationText() != w.RawText {
			t.Fatalf("llm prefix leaked into CitationText for %s", w.WindowID)
		}
	}

	// SavePassagesJSONL writes the isolated artifact under build/reading/<book>/<rev>/.
	lib := &library.Library{Root: t.TempDir()}
	if err := SavePassagesJSONL(lib, "book-1", "rev-1", llmWindows); err != nil {
		t.Fatalf("SavePassagesJSONL: %v", err)
	}
	path := filepath.Join(lib.Root, "build", "reading", "book-1", "rev-1", "passages.jsonl")
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open passages.jsonl: %v", err)
	}
	defer f.Close()
	var loaded []PassageWindow
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var w PassageWindow
		if err := json.Unmarshal(sc.Bytes(), &w); err != nil {
			t.Fatalf("decode passage line: %v", err)
		}
		if !strings.Contains(w.Prefix, "LLM_CONTEXT::") {
			t.Fatalf("saved passage missing prefix for %s", w.WindowID)
		}
		if strings.Contains(w.RawText, "LLM_CONTEXT::") {
			t.Fatalf("saved passage raw_text contains prefix for %s", w.WindowID)
		}
		loaded = append(loaded, w)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan passages.jsonl: %v", err)
	}
	if len(loaded) != len(llmWindows) {
		t.Fatalf("saved windows = %d, want %d", len(loaded), len(llmWindows))
	}

	// Generator errors propagate.
	wantErr := errors.New("boom")
	if _, err := BuildPassageWindows(doc, PassageWindowOptions{
		PrefixMode: PassagePrefixLLMContext,
		PrefixGenerator: func(ctx context.Context, w PassageWindow) (string, error) {
			return "", wantErr
		},
	}); !errors.Is(err, wantErr) {
		t.Fatalf("generator error not propagated: %v", err)
	}
	// Missing generator rejects llm_context.
	if _, err := BuildPassageWindows(doc, PassageWindowOptions{PrefixMode: PassagePrefixLLMContext}); err == nil {
		t.Fatal("expected error for llm_context without generator")
	}
	// Unsafe path segments rejected.
	if err := SavePassagesJSONL(lib, "../evil", "rev-1", nil); err == nil {
		t.Fatal("expected invalid book_id error")
	}
	if err := SavePassagesJSONL(nil, "book-1", "rev-1", nil); err == nil {
		t.Fatal("expected nil library error")
	}
}

func TestFuseWindowHitsByBlock(t *testing.T) {
	lists := [][]storage.SearchHit{
		{
			{DocID: "w1", BookID: "b1", SectionID: "s1", BlockID: "blk1", Snippet: "low", Score: 0.5, Source: "semantic"},
			{DocID: "w2", BookID: "b1", SectionID: "s1", BlockID: "blk1", Snippet: "high", Score: 0.9, Source: "semantic"},
			{DocID: "w3", BookID: "b1", SectionID: "s1", BlockID: "blk2", Snippet: "other", Score: 0.4, Source: "semantic"},
		},
		{
			{DocID: "w4", BookID: "b1", SectionID: "s1", BlockID: "blk1", Snippet: "second-list", Score: 0.3, Source: "semantic"},
			{DocID: "w5", BookID: "b2", SectionID: "s2", BlockID: "blk3", Snippet: "beth", Score: 0.3, Source: "semantic"},
		},
	}
	got := FuseWindowHitsByBlock(lists, 60, 0)
	if len(got) != 3 {
		t.Fatalf("fused hits = %d, want 3 (multiple windows deduped per block): %+v", len(got), got)
	}
	seen := map[string]int{}
	for _, h := range got {
		seen[h.BookID+"|"+h.BlockID]++
	}
	for key, count := range seen {
		if count != 1 {
			t.Fatalf("key %s appeared %d times", key, count)
		}
	}
	// blk1 appeared in both lists -> top hit, and its representative is the highest-scoring window.
	if got[0].BookID != "b1" || got[0].BlockID != "blk1" {
		t.Fatalf("top fused hit = %s/%s, want b1/blk1", got[0].BookID, got[0].BlockID)
	}
	if got[0].Snippet != "high" {
		t.Fatalf("representative snippet = %q, want highest-scoring window", got[0].Snippet)
	}
	if got[0].Source != "hybrid" {
		t.Fatalf("multi-list source = %q, want hybrid", got[0].Source)
	}
	wantTop := 1.0/61 + 1.0/61
	if diff := got[0].Score - wantTop; diff > 1e-12 || diff < -1e-12 {
		t.Fatalf("blk1 score = %v, want %v", got[0].Score, wantTop)
	}
	// blk2 from list1 and blk3 from list2 have equal fused scores -> deterministic tie-break by BookID asc.
	if got[1].BookID != "b1" || got[1].BlockID != "blk2" || got[2].BookID != "b2" || got[2].BlockID != "blk3" {
		t.Fatalf("tie-break order wrong: %+v", got[1:])
	}
	// Limit.
	if limited := FuseWindowHitsByBlock(lists, 60, 2); len(limited) != 2 {
		t.Fatalf("limited hits = %d, want 2", len(limited))
	}
	// Empty input.
	if empty := FuseWindowHitsByBlock(nil, 60, 10); empty != nil {
		t.Fatalf("empty lists = %v, want nil", empty)
	}
}

func TestPropositionEmbedInputs(t *testing.T) {
	units := []model.EvidenceUnit{
		{ID: "u1", BookID: "b1", RevisionID: "r1", SectionID: "s1", Kind: "definition", Statement: "  定义：自由即自律。  "},
		{ID: "u2", BookID: "b1", RevisionID: "r1", SectionID: "s1", Kind: "claim", Statement: "命题一。"},
		{ID: "u3", BookID: "b1", RevisionID: "r1", SectionID: "s1", Kind: "event", Statement: "事件不作为原子命题向量。"},
		{ID: "u4", BookID: "b1", RevisionID: "r1", SectionID: "s1", Kind: "claim", Statement: "   "},
		{ID: "u5", BookID: "b1", RevisionID: "r1", SectionID: "s2", Kind: "definition", Statement: "定义二。"},
	}
	if got := BuildPropositionEmbedInputs(model.ExperimentsConfig{}, "测试之书", units); got != nil {
		t.Fatalf("disabled proposition vectors = %v, want nil", got)
	}
	cfg := model.ExperimentsConfig{PropositionVectors: true}
	got := BuildPropositionEmbedInputs(cfg, "测试之书", units)
	if len(got) != 3 {
		t.Fatalf("proposition inputs = %d, want 3: %+v", len(got), got)
	}
	if got[0].UnitID != "u1" || got[0].Text != "定义：自由即自律。" || got[0].Kind != "definition" {
		t.Fatalf("unexpected first proposition input: %+v", got[0])
	}
	if got[1].UnitID != "u2" || got[2].UnitID != "u5" {
		t.Fatalf("unexpected proposition order/content: %+v", got)
	}
	for _, in := range got {
		if !strings.Contains(in.EmbedText, "测试之书") || !strings.Contains(in.EmbedText, in.SectionID) || !strings.Contains(in.EmbedText, in.Text) {
			t.Fatalf("EmbedText missing context: %q", in.EmbedText)
		}
		if in.InputHash != hashPassageInput(in.EmbedText) {
			t.Fatalf("InputHash mismatch for %s", in.UnitID)
		}
		if !strings.Contains(in.InputHash, "") || len(in.InputHash) != 64 {
			t.Fatalf("InputHash = %q", in.InputHash)
		}
	}
	// Determinism.
	again := BuildPropositionEmbedInputs(cfg, "测试之书", units)
	if len(again) != len(got) {
		t.Fatalf("non-deterministic length")
	}
	for i := range got {
		if got[i] != again[i] {
			t.Fatalf("non-deterministic input at %d: %+v vs %+v", i, got[i], again[i])
		}
	}
}
