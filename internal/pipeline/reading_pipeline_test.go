package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage/embeddings"
)

// readingMock is a deterministic OpenAI-compatible mock for the deep reading
// pipeline. It routes by the prompt file header text and records inputs per
// section so tests can assert on bounded state injection and invalidation.
type readingMock struct {
	mu      sync.Mutex
	calls   map[string]int
	count2A map[string]int
	count2B map[string]int
	order2B []string
	inputs  map[string]string // section title -> latest pass2b input
	respond func(kind, input string) (string, error)
}

func newReadingMock(respond func(kind, input string) (string, error)) *readingMock {
	return &readingMock{
		calls: map[string]int{}, count2A: map[string]int{}, count2B: map[string]int{},
		inputs: map[string]string{}, respond: respond,
	}
}

func readingKindFromPrompt(prompt string) string {
	switch {
	case strings.Contains(prompt, "# 深度阅读 Pass 1"):
		return "xray"
	case strings.Contains(prompt, "# 深度阅读 Pass 2A"):
		return "pass2a"
	case strings.Contains(prompt, "# 深度阅读 Pass 2B"):
		return "pass2b"
	case strings.Contains(prompt, "# 深度阅读 Pass 3"):
		return "pass3"
	case strings.Contains(prompt, "# 深度阅读 Pass 4"):
		return "pass4"
	}
	return ""
}

func inputChapterTitle(input string) string {
	for _, line := range strings.Split(input, "\n") {
		if strings.HasPrefix(line, "章节:") {
			return strings.TrimSpace(line)
		}
	}
	return ""
}

func defaultReadingResponse(kind string) string {
	switch kind {
	case "xray":
		return `{"suggested_primary_lens":"","suggested_secondary_lenses":[],"outline":[],"questions":[],"hypotheses":[]}`
	case "pass2a":
		return `{"units":[],"definitions":[],"unresolved_refs":[]}`
	case "pass2b":
		return `{"units":[],"edges":[],"unresolved_refs":[]}`
	case "pass3":
		return `{"edges":[],"notes":[]}`
	case "pass4":
		return `{"discrepancies":[],"notes":[]}`
	}
	return `{}`
}

func (m *readingMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var raw struct {
		Input    []string
		Messages []llm.Message
	}
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/embeddings") {
		data := make([]map[string]any, 0, len(raw.Input))
		for i := range raw.Input {
			data = append(data, map[string]any{"index": i, "embedding": []float32{1, 0}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "usage": map[string]int{"prompt_tokens": 10}})
		return
	}
	if len(raw.Messages) < 2 {
		http.Error(w, "expected system and user messages", http.StatusBadRequest)
		return
	}
	prompt, input := raw.Messages[0].Content, raw.Messages[len(raw.Messages)-1].Content
	kind := readingKindFromPrompt(prompt)
	title := inputChapterTitle(input)
	m.mu.Lock()
	m.calls[kind]++
	if kind == "pass2a" {
		m.count2A[title]++
	}
	if kind == "pass2b" {
		m.count2B[title]++
		m.order2B = append(m.order2B, title)
		m.inputs[title] = input
	}
	m.mu.Unlock()

	content := defaultReadingResponse(kind)
	if m.respond != nil {
		out, err := m.respond(kind, input)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if out != "" {
			content = out
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "chatcmpl-reading-test", "object": "chat.completion", "model": "reading-test",
		"choices": []map[string]any{{
			"index": 0, "finish_reason": "stop",
			"message": map[string]any{"role": "assistant", "content": content},
		}},
		"usage": map[string]int{"prompt_tokens": 20, "completion_tokens": 20, "total_tokens": 40},
	})
}

func (m *readingMock) count(kind string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls[kind]
}

func (m *readingMock) pass2BInput(title string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inputs[title]
}

func (m *readingMock) pass2BCount(title string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	for line, count := range m.count2B {
		if strings.HasSuffix(line, "title="+title) {
			return count
		}
	}
	return 0
}

func readingTestJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func newReadingTestEngine(t *testing.T, respond func(kind, input string) (string, error)) (*Engine, *library.Library, *readingMock) {
	t.Helper()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	mock := newReadingMock(respond)
	srv := httptest.NewServer(mock)
	t.Cleanup(srv.Close)
	budget := llm.NewBudgetTracker(100)
	provider := llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: srv.URL, Budget: budget, EmbeddingModel: "text-embedding-3-small"})
	svc, err := service.Open(root, service.WithProvider(provider))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	eng := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, provider, budget)
	return eng, svc.Lib, mock
}

func setReadingBookLens(t *testing.T, lib *library.Library, bookID string, c model.BookClassification) {
	t.Helper()
	if err := library.SaveCurationBooks(lib.Root, model.CurationBooks{Books: map[string]model.BookClassification{bookID: c}}); err != nil {
		t.Fatal(err)
	}
	if err := lib.Reload(); err != nil {
		t.Fatal(err)
	}
}

type synthSection struct {
	id, title          string
	path               []string
	zone               string
	contributor        string
	contributorRole    string
	paragraphs         []string
	footnotes          []string
	pageStart, pageEnd string
}

// synthReadingDoc builds a canonical document with exact normalized/raw span
// mappings so anchor minting works exactly like parsed documents.
func synthReadingDoc(bookID, title, revID string, secs ...synthSection) *model.CanonicalDocument {
	doc := &model.CanonicalDocument{
		SchemaVersion: "1",
		Book:          model.Book{BookID: bookID, Title: title, ActiveRevID: revID, Genre: "expository"},
		Revision:      model.Revision{RevisionID: revID, BookID: bookID},
	}
	seq := 0
	for i, s := range secs {
		if s.id == "" {
			s.id = fmt.Sprintf("sec-%d", i+1)
		}
		zone := s.zone
		if zone == "" {
			zone = "body"
		}
		path := s.path
		if len(path) == 0 {
			path = []string{s.title}
		}
		page := s.pageStart
		if page == "" {
			page = fmt.Sprintf("p%d", i+1)
		}
		sec := model.Section{
			SectionID: s.id, BookID: bookID, RevisionID: revID, Seq: i + 1,
			HeadingPath: slices.Clone(path), Title: s.title, Zone: zone,
			Contributor: s.contributor, ContributorRole: s.contributorRole,
			PageStart: page, PageEnd: s.pageEnd,
		}
		for j, text := range s.paragraphs {
			seq++
			norm, spans := anchor.Normalize(text)
			bid := fmt.Sprintf("%s-b%d", s.id, j+1)
			doc.Blocks = append(doc.Blocks, model.Block{
				BlockID: bid, BookID: bookID, RevisionID: revID, SectionID: s.id, Seq: seq,
				Kind: model.BlockParagraph, PageLabel: page, RawText: text, NormText: norm, NormToRaw: spans,
			})
			sec.BlockIDs = append(sec.BlockIDs, bid)
			sec.RuneCount += len([]rune(text))
			doc.Coverage = append(doc.Coverage, model.BlockCoverageEntry{
				BlockID: bid, SectionID: s.id, Stream: "body", Disposition: "content", PageLabel: page,
			})
		}
		for j, text := range s.footnotes {
			seq++
			norm, spans := anchor.Normalize(text)
			bid := fmt.Sprintf("%s-fn%d", s.id, j+1)
			refBy := ""
			if len(sec.BlockIDs) > 0 {
				refBy = sec.BlockIDs[0]
			}
			doc.Footnotes = append(doc.Footnotes, model.Block{
				BlockID: bid, BookID: bookID, RevisionID: revID, SectionID: s.id, Seq: seq,
				Kind: model.BlockFootnote, PageLabel: page, RawText: text, NormText: norm, NormToRaw: spans, RefByBlockID: refBy,
			})
			sec.BlockIDs = append(sec.BlockIDs, bid)
			doc.Coverage = append(doc.Coverage, model.BlockCoverageEntry{
				BlockID: bid, SectionID: s.id, Stream: "footnote", Disposition: "content", PageLabel: page,
			})
		}
		doc.Sections = append(doc.Sections, sec)
	}
	return doc
}

func readingDirForTest(lib *library.Library, bookID, revID string) string {
	return filepath.Join(lib.Root, "build", "reading", bookID, revID)
}

func readPass2BShard(t *testing.T, lib *library.Library, bookID, revID, secID string) pass2BShard {
	t.Helper()
	var shard pass2BShard
	if err := readJSONFile(filepath.Join(readingDirForTest(lib, bookID, revID), "pass2b", secID+".json"), &shard); err != nil {
		t.Fatal(err)
	}
	return shard
}

func readPass2AShard(t *testing.T, lib *library.Library, bookID, revID, secID string) pass2AShard {
	t.Helper()
	var shard pass2AShard
	if err := readJSONFile(filepath.Join(readingDirForTest(lib, bookID, revID), "pass2a", secID+".json"), &shard); err != nil {
		t.Fatal(err)
	}
	return shard
}

func readRunReport(t *testing.T, lib *library.Library, bookID, revID string) readingRunReport {
	t.Helper()
	var rep readingRunReport
	if err := readJSONFile(filepath.Join(readingDirForTest(lib, bookID, revID), "run-report.json"), &rep); err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestReadingS1InspectSelectionAndShard(t *testing.T) {
	t.Run("inspect_selection_excludes_noncontent_before_sampling", func(t *testing.T) {
		sections := []model.Section{
			{SectionID: "s1", Seq: 1, Title: "前言 Introduction", HeadingPath: []string{"前言 Introduction"}, Zone: "front_paratext", RuneCount: 500},
			{SectionID: "s2", Seq: 2, Title: "目录 Contents", HeadingPath: []string{"目录 Contents"}, Zone: "body", RuneCount: 500},
			{SectionID: "s3", Seq: 3, Title: "Chapter 1", HeadingPath: []string{"Chapter 1"}, Zone: "body", RuneCount: 500},
			{SectionID: "s4", Seq: 4, Title: "Chapter 2", HeadingPath: []string{"Chapter 2"}, Zone: "body", RuneCount: 500},
			{SectionID: "s5", Seq: 5, Title: "Chapter 3", HeadingPath: []string{"Chapter 3"}, Zone: "body", RuneCount: 500},
			{SectionID: "s6", Seq: 6, Title: "Chapter 4", HeadingPath: []string{"Chapter 4"}, Zone: "body", RuneCount: 500},
			{SectionID: "s7", Seq: 7, Title: "Chapter 5", HeadingPath: []string{"Chapter 5"}, Zone: "body", RuneCount: 500},
			{SectionID: "s8", Seq: 8, Title: "Index", HeadingPath: []string{"Index"}, Zone: "index", RuneCount: 500},
			{SectionID: "s9", Seq: 9, Title: "Bibliography", HeadingPath: []string{"Bibliography"}, Zone: "bibliography", RuneCount: 500},
			{SectionID: "s10", Seq: 10, Title: "结语 Conclusion", HeadingPath: []string{"结语 Conclusion"}, Zone: "body", RuneCount: 500},
		}
		for _, mode := range []string{"inspect", "preview"} {
			got := selected(sections, mode)
			if len(got) != 5 {
				t.Fatalf("mode %s: got %d sections (%v), want 5", mode, len(got), sectionSeqs(got))
			}
			if got[0].Seq != 1 || got[len(got)-1].Seq != 10 {
				t.Fatalf("mode %s: first/last should be front and closing, got %v", mode, sectionSeqs(got))
			}
			for _, sec := range got {
				if sec.SectionID == "s2" || sec.SectionID == "s8" || sec.SectionID == "s9" {
					t.Fatalf("mode %s: non-content section %s stole a representative slot: %v", mode, sec.SectionID, sectionSeqs(got))
				}
			}
		}
		all := selected(sections, "full")
		if len(all) != len(sections) {
			t.Fatalf("full mode must preserve all sections, got %d want %d", len(all), len(sections))
		}
		onlyNonContent := []model.Section{
			{SectionID: "n1", Seq: 1, Title: "Contents", HeadingPath: []string{"Contents"}, Zone: "body", RuneCount: 900},
			{SectionID: "n2", Seq: 2, Title: "Bibliography", HeadingPath: []string{"Bibliography"}, Zone: "bibliography", RuneCount: 900},
		}
		if got := selected(onlyNonContent, "inspect"); len(got) != 0 {
			t.Fatalf("all-non-content selection must be empty, got %v", sectionSeqs(got))
		}
	})

	t.Run("s1_write_populates_claim_ids_and_expected_shard", func(t *testing.T) {
		root := t.TempDir()
		if _, err := library.Init(root); err != nil {
			t.Fatal(err)
		}
		mock := &mockAPI{t: t}
		srv := httptest.NewServer(mock)
		defer srv.Close()
		budget := llm.NewBudgetTracker(10)
		provider := llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: srv.URL, Budget: budget, EmbeddingModel: "text-embedding-3-small"})
		svc, err := service.Open(root, service.WithProvider(provider))
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()
		eng := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, provider, budget)
		src := filepath.Join(t.TempDir(), "book.md")
		content := "# Chapter One\n\nGrace is a gift. However, Grace remains a gift.\n\n# Chapter Two\n\nGrace is still a gift today.\n"
		if err := os.WriteFile(src, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.AddBook(context.Background(), src, service.AddOptions{Title: "Gift"}); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.RunBuild(context.Background(), BuildOptions{Mode: "full", Concurrency: 1}); err != nil {
			t.Fatalf("RunBuild: %v", err)
		}

		cards, err := loadCards(svc.Lib.CardsPath(findBookIDByTitle(t, svc, "Gift")))
		if err != nil {
			t.Fatal(err)
		}
		if len(cards) == 0 {
			t.Fatal("expected cards")
		}
		claimSeen := 0
		for _, card := range cards {
			for _, cl := range card.Claims {
				if cl.AnchorID == "" {
					continue
				}
				claimSeen++
				want := model.MintPersistentID("cl", card.BookID, card.SectionID, cl.AnchorID, cl.Proposer, cl.Proposition)
				if cl.ClaimID == "" {
					t.Fatalf("claim %q missing ClaimID", cl.Proposition)
				}
				if cl.ClaimID != want {
					t.Fatalf("ClaimID mismatch: got %s want %s", cl.ClaimID, want)
				}
			}
		}
		if claimSeen == 0 {
			t.Fatal("expected verified claims with anchors")
		}

		embRoot := filepath.Join(root, "build", "embeddings")
		exp, err := embeddings.ReadExpected(embRoot)
		if err != nil {
			t.Fatalf("ReadExpected: %v", err)
		}
		if len(exp.Entries) == 0 {
			t.Fatal("expected.json has no entries after S1 batch commit")
		}
		for key, entry := range exp.Entries {
			if entry.Kind != "section" || entry.ExpectedCount == 0 {
				t.Fatalf("unexpected expected entry %s: %+v", key, entry)
			}
			dir, manifest, err := entry.Open(embRoot)
			if err != nil {
				t.Fatalf("expected entry %s cannot open shard: %v", key, err)
			}
			if manifest.Count != entry.ExpectedCount {
				t.Fatalf("manifest count %d != expected %d", manifest.Count, entry.ExpectedCount)
			}
			rows := 0
			if err := embeddings.Stream(dir, manifest, func(embeddings.Row, []float32) error {
				rows++
				return nil
			}); err != nil {
				t.Fatalf("stream shard: %v", err)
			}
			if rows != entry.ExpectedCount {
				t.Fatalf("streamed rows %d != expected %d", rows, entry.ExpectedCount)
			}
		}
	})
}

func sectionSeqs(sections []model.Section) []int {
	out := make([]int, 0, len(sections))
	for _, s := range sections {
		out = append(out, s.Seq)
	}
	return out
}

func findBookIDByTitle(t *testing.T, svc *service.Service, title string) string {
	t.Helper()
	books, err := svc.Meta.ListBooks(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range books {
		if b.Title == title {
			return b.BookID
		}
	}
	t.Fatalf("book %q not found", title)
	return ""
}

func TestReadingXRayHypothesesAndEffectiveLens(t *testing.T) {
	var xrayCalls atomic.Int32
	eng, lib, mock := newReadingTestEngine(t, func(kind, input string) (string, error) {
		if kind == "xray" {
			xrayCalls.Add(1)
			return readingTestJSON(t, map[string]any{
				"suggested_primary_lens":     "fiction",
				"suggested_secondary_lenses": []string{"history", "expository", "bogus", "history"},
				"outline":                    []string{"第一章 相遇", "第二章 倒叙"},
				"questions":                  []string{"叙述者是谁？"},
				"hypotheses":                 []string{"本书包含倒叙，需要核实叙事顺序"},
			}), nil
		}
		return "", nil
	})
	doc := synthReadingDoc("book-xray", "X-Ray Book", "rev-1",
		synthSection{id: "s1", title: "前言", zone: "front_paratext", paragraphs: []string{"这是前言。"}},
		synthSection{id: "s2", title: "第一章 相遇", paragraphs: []string{"正文内容。"}},
		synthSection{id: "s3", title: "第二章 倒叙", paragraphs: []string{"更多内容。"}},
	)
	xray, err := eng.RunBookInspectXRay(context.Background(), doc, "inspect")
	if err != nil {
		t.Fatal(err)
	}
	if xray.BookID != doc.Book.BookID || xray.RevisionID != doc.Revision.RevisionID {
		t.Fatalf("xray ids wrong: %+v", xray)
	}
	if xray.SuggestedPrimaryLens != "fiction" {
		t.Fatalf("suggested lens = %q", xray.SuggestedPrimaryLens)
	}
	if !reflect.DeepEqual(xray.SuggestedSecondaryLenses, []string{"history", "expository"}) {
		t.Fatalf("secondary lenses = %v", xray.SuggestedSecondaryLenses)
	}
	if len(xray.Outline) != 2 || len(xray.Questions) != 1 || len(xray.Hypotheses) != 1 {
		t.Fatalf("xray content missing: %+v", xray)
	}
	loaded, err := LoadBookXRay(lib, doc.Book.BookID, doc.Revision.RevisionID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(xray, loaded) {
		t.Fatalf("loaded xray differs: %+v vs %+v", loaded, xray)
	}
	raw, err := os.ReadFile(filepath.Join(readingDirForTest(lib, doc.Book.BookID, doc.Revision.RevisionID), "xray.json"))
	if err != nil {
		t.Fatal(err)
	}
	lower := strings.ToLower(string(raw))
	for _, forbidden := range []string{"completed", "read_state", "fully_read", "finished"} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("xray.json must not contain completion state %q: %s", forbidden, string(raw))
		}
	}

	// Manual curation always takes precedence over X-Ray suggestions.
	manual := model.BookClassification{
		PrimaryLens: "history",
		SectionLensOverrides: []model.SectionLensOverride{
			{SectionID: "s2", Lens: model.LensPractical},
		},
	}
	if got := EffectiveLens(manual, xray, doc.Sections[2]); got != model.LensHistory {
		t.Fatalf("manual primary lens must win, got %q", got)
	}
	if got := EffectiveLens(manual, xray, doc.Sections[1]); got != model.LensPractical {
		t.Fatalf("section override must win, got %q", got)
	}
	prefixOverride := model.BookClassification{
		SectionLensOverrides: []model.SectionLensOverride{{HeadingPrefix: "第二章", Lens: model.LensAnthology}},
	}
	if got := EffectiveLens(prefixOverride, xray, doc.Sections[2]); got != model.LensAnthology {
		t.Fatalf("heading prefix override must apply, got %q", got)
	}
	if got := EffectiveLens(model.BookClassification{}, xray, doc.Sections[2]); got != model.LensFiction {
		t.Fatalf("xray suggestion should apply without manual curation, got %q", got)
	}
	lowConfidence := &model.BookXRay{SuggestedPrimaryLens: "definitely-not-a-lens"}
	if got := EffectiveLens(model.BookClassification{}, lowConfidence, doc.Sections[2]); got != "" {
		t.Fatalf("low confidence xray must fall back to general observation (empty lens), got %q", got)
	}
	if mock.count("xray") != 1 || xrayCalls.Load() != 1 {
		t.Fatalf("xray call count = %d", mock.count("xray"))
	}
}

func readingResponse(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(data)
}

func (m *readingMock) inputFor(title string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	for line, input := range m.inputs {
		if strings.HasSuffix(line, "title="+title) {
			return input
		}
	}
	return ""
}

func chapterTitleFromLine(line string) string {
	if i := strings.Index(line, "title="); i >= 0 {
		return line[i+len("title="):]
	}
	return line
}

func ledgerUnitID(input, statementSubstr string) string {
	current := ""
	for _, line := range strings.Split(input, "\n") {
		if strings.HasPrefix(line, "unit_id=") {
			fields := strings.Fields(strings.TrimPrefix(line, "unit_id="))
			if len(fields) > 0 {
				current = fields[0]
			}
			continue
		}
		if strings.HasPrefix(line, "  陈述: ") && strings.Contains(line, statementSubstr) && current != "" {
			return current
		}
	}
	return ""
}

func findReadingUnit(units []model.EvidenceUnit, pred func(model.EvidenceUnit) bool) (model.EvidenceUnit, bool) {
	for _, u := range units {
		if pred(u) {
			return u, true
		}
	}
	return model.EvidenceUnit{}, false
}

func readingArtifactsSnapshot(t *testing.T, eng *Engine, lib *library.Library, bookID, revID string) string {
	t.Helper()
	ctx := context.Background()
	units, err := eng.Meta.ListUnitsByBook(ctx, bookID)
	if err != nil {
		t.Fatal(err)
	}
	edges, err := eng.Meta.ListEdgesByBook(ctx, bookID)
	if err != nil {
		t.Fatal(err)
	}
	mm, err := LoadBookMindmap(lib, bookID, revID)
	if err != nil {
		t.Fatal(err)
	}
	mx, err := LoadBookMatrix(lib, bookID, revID)
	if err != nil {
		t.Fatal(err)
	}
	parts, err := LoadPagePartitions(lib, bookID, revID)
	if err != nil {
		t.Fatal(err)
	}
	audit, err := LoadBookAudit(lib, bookID, revID)
	if err != nil {
		t.Fatal(err)
	}
	return readingTestJSON(t, map[string]any{
		"units": units, "edges": edges, "mindmap": mm, "matrix": mx, "partitions": parts, "audit": audit,
	})
}

func TestReadingAnthologyResetPerEssay(t *testing.T) {
	eng, lib, mock := newReadingTestEngine(t, func(kind, input string) (string, error) {
		switch kind {
		case "pass2a":
			switch {
			case strings.Contains(input, "title=The Sea II"):
				return readingResponse(map[string]any{"units": []any{}, "definitions": []any{}, "unresolved_refs": []string{"tide"}}), nil
			case strings.Contains(input, "title=The Sea I"):
				return readingResponse(map[string]any{
					"units": []map[string]any{{
						"kind": "claim", "scope": "tide", "statement": "潮汐象征时间与记忆",
						"quote": "The tide returns every evening.", "block_id": "a1-b1",
						"lookup_keys": []string{"tide"}, "aliases": []string{"潮汐", "tide"},
					}},
					"definitions": []map[string]any{{
						"term": "tide", "aliases": []string{"潮汐", "tide"},
						"statement": "tide 是海洋的周期性涨落", "quote": "The tide returns every evening.", "block_id": "a1-b1",
					}},
					"unresolved_refs": []string{},
				}), nil
			case strings.Contains(input, "title=The Fire"):
				return readingResponse(map[string]any{
					"units": []map[string]any{{
						"kind": "claim", "scope": "flame", "statement": "火焰象征毁灭",
						"quote": "The flame consumes the dry forest at night.", "block_id": "b1-b1",
						"lookup_keys": []string{"tide", "flame"},
					}},
					"definitions": []any{}, "unresolved_refs": []string{"tide"},
				}), nil
			}
		case "pass2b":
			if strings.Contains(input, "title=The Fire") {
				defID := ledgerUnitID(input, "tide 是海洋的周期性涨落")
				if defID == "" {
					return "", fmt.Errorf("The Fire input did not contain the shared definition index entry")
				}
				return readingResponse(map[string]any{
					"units": []map[string]any{{
						"kind": "claim", "scope": "flame", "statement": "在《The Fire》中火焰象征毁灭",
						"quote": "The flame consumes the dry forest at night.", "block_id": "b1-b1",
					}},
					"edges": []map[string]any{{
						"from_id": defID, "to_id": "local_0", "relation": "supports",
						"quote": "The flame consumes the dry forest at night.", "block_id": "b1-b1",
					}},
				}), nil
			}
		}
		return "", nil
	})
	const bookID, revID = "book-anthology", "rev-1"
	doc := synthReadingDoc(bookID, "Two Essays", revID,
		synthSection{id: "a1", title: "The Sea I", path: []string{"The Sea", "The Sea I"}, paragraphs: []string{"The tide returns every evening. It carries the memory of the sea."}},
		synthSection{id: "a2", title: "The Sea II", path: []string{"The Sea", "The Sea II"}, paragraphs: []string{"The tide again rises over the shore."}},
		synthSection{id: "b1", title: "The Fire", path: []string{"The Fire", "The Fire"}, paragraphs: []string{"The flame consumes the dry forest at night."}},
	)
	setReadingBookLens(t, lib, bookID, model.BookClassification{PrimaryLens: string(model.LensAnthology)})
	if err := eng.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc}, 0); err != nil {
		t.Fatal(err)
	}
	units, err := eng.Meta.ListUnitsByBook(context.Background(), bookID)
	if err != nil {
		t.Fatal(err)
	}
	edges, err := eng.Meta.ListEdgesByBook(context.Background(), bookID)
	if err != nil {
		t.Fatal(err)
	}
	claimA1, ok := findReadingUnit(units, func(u model.EvidenceUnit) bool {
		return u.SectionID == "a1" && u.Kind == "claim" && strings.Contains(u.Statement, "潮汐象征时间与记忆")
	})
	if !ok {
		t.Fatalf("missing A1 claim in %+v", units)
	}
	defA1, ok := findReadingUnit(units, func(u model.EvidenceUnit) bool {
		return u.SectionID == "a1" && u.Kind == "definition" && strings.Contains(u.Statement, "tide 是海洋的周期性涨落")
	})
	if !ok {
		t.Fatalf("missing A1 definition in %+v", units)
	}
	shardB1 := readPass2BShard(t, lib, bookID, revID, "b1")
	readIdx := slices.IndexFunc(shardB1.ReadEntryVersions, func(v string) bool { return strings.HasPrefix(v, defA1.ID+"@") })
	if readIdx < 0 {
		t.Fatalf("B1 should read shared definition index entry %s, got %v", defA1.ID, shardB1.ReadEntryVersions)
	}
	for _, v := range shardB1.ReadEntryVersions {
		if strings.HasPrefix(v, claimA1.ID+"@") {
			t.Fatalf("B1 must not read A1 claim from another essay: %v", shardB1.ReadEntryVersions)
		}
	}
	inputB1 := mock.inputFor("The Fire")
	if strings.Contains(inputB1, claimA1.Statement) {
		t.Fatalf("B1 input leaked A1 claim statement from another essay:\n%s", inputB1)
	}
	if strings.Contains(inputB1, "The Sea II") || strings.Contains(inputB1, "section=a2") {
		t.Fatalf("B1 input leaked The Sea II context:\n%s", inputB1)
	}
	if len(shardB1.DroppedEdges) == 0 || !strings.Contains(strings.Join(shardB1.DroppedEdges, "\n"), "cross-essay") {
		t.Fatalf("expected cross-essay edge to be dropped, got %v", shardB1.DroppedEdges)
	}
	for _, e := range edges {
		if e.Relation == "supports" && e.FromID == defA1.ID {
			t.Fatalf("cross-essay supporting edge leaked into final graph: %+v", e)
		}
	}
	mx, err := LoadBookMatrix(lib, bookID, revID)
	if err != nil {
		t.Fatal(err)
	}
	if mx.Lens != string(model.LensAnthology) {
		t.Fatalf("matrix lens = %q", mx.Lens)
	}
	if !reflect.DeepEqual(mx.Columns, []string{"motif", "voice"}) {
		t.Fatalf("anthology columns = %v", mx.Columns)
	}
	if len(mx.Rows) < 2 {
		t.Fatalf("anthology matrix should have per-essay rows, got %v", mx.Rows)
	}
}

func TestReadingFlashbackFictionNoBackfill(t *testing.T) {
	eng, lib, mock := newReadingTestEngine(t, func(kind, input string) (string, error) {
		if kind == "pass2a" {
			commonVoice := map[string]any{"character": "她", "author_stance": "endorse"}
			switch {
			case strings.Contains(input, "title=Scene One"):
				return readingResponse(map[string]any{
					"units": []map[string]any{{
						"kind": "event", "scope": "letter", "statement": "她在周一早晨把信藏在旧钟下",
						"quote": "She hid the letter beneath the old clock on Monday morning.", "block_id": "f1-b1",
						"narrative_order": 1, "story_time_order": 10, "voice": commonVoice,
					}},
					"definitions": []any{}, "unresolved_refs": []any{},
				}), nil
			case strings.Contains(input, "title=Scene Two"):
				return readingResponse(map[string]any{
					"units": []map[string]any{{
						"kind": "event", "scope": "letter", "statement": "多年前她在火灾前藏好了信",
						"quote": "Years earlier, she had hidden the letter before the fire.", "block_id": "f2-b1",
						"narrative_order": 2, "story_time_order": 1, "voice": commonVoice,
					}},
					"definitions": []any{}, "unresolved_refs": []any{},
				}), nil
			case strings.Contains(input, "title=Scene Three"):
				return readingResponse(map[string]any{
					"units": []map[string]any{{
						"kind": "event", "scope": "letter", "statement": "结尾揭示信是伪造的",
						"quote": "At the end, the letter is revealed to be a forgery.", "block_id": "f3-b1",
						"narrative_order": 3, "story_time_order": 20, "voice": commonVoice,
					}},
					"definitions": []any{}, "unresolved_refs": []any{},
				}), nil
			}
		}
		return "", nil
	})
	const bookID, revID = "book-fiction", "rev-1"
	doc := synthReadingDoc(bookID, "Flashback Novel", revID,
		synthSection{id: "f1", title: "Scene One", paragraphs: []string{"She hid the letter beneath the old clock on Monday morning."}},
		synthSection{id: "f2", title: "Scene Two", paragraphs: []string{"Years earlier, she had hidden the letter before the fire."}},
		synthSection{id: "f3", title: "Scene Three", paragraphs: []string{"At the end, the letter is revealed to be a forgery."}},
	)
	setReadingBookLens(t, lib, bookID, model.BookClassification{PrimaryLens: string(model.LensFiction)})
	if err := eng.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc}, 0); err != nil {
		t.Fatal(err)
	}
	units, err := eng.Meta.ListUnitsByBook(context.Background(), bookID)
	if err != nil {
		t.Fatal(err)
	}
	bySec := map[string]model.EvidenceUnit{}
	for _, u := range units {
		if u.Kind == "open_question" {
			t.Fatalf("fiction must not force an author question tree, got %+v", u)
		}
		if u.Scope == "letter" {
			bySec[u.SectionID] = u
		}
	}
	if len(bySec) != 3 {
		t.Fatalf("expected 3 narrative event units, got %d: %+v", len(bySec), units)
	}
	if bySec["f1"].NarrativeOrder != 1 || bySec["f1"].StoryTimeOrder != 10 {
		t.Fatalf("scene1 orders wrong: %+v", bySec["f1"])
	}
	if bySec["f2"].NarrativeOrder != 2 || bySec["f2"].StoryTimeOrder != 1 {
		t.Fatalf("scene2 must have narrative_order=2 and story_time_order=1, got %+v", bySec["f2"])
	}
	if bySec["f2"].NarrativeOrder == bySec["f2"].StoryTimeOrder {
		t.Fatalf("flashback must keep narrative order distinct from story time: %+v", bySec["f2"])
	}
	if bySec["f2"].Voice.AuthorStance != model.StanceNotApplicable {
		t.Fatalf("character voice in fiction must normalize author_stance to not_applicable, got %q", bySec["f2"].Voice.AuthorStance)
	}
	if !strings.Contains(bySec["f1"].Statement, "藏在旧钟下") {
		t.Fatalf("scene1 statement was overwritten: %q", bySec["f1"].Statement)
	}
	scene1Input := mock.inputFor("Scene One")
	scene2Input := mock.inputFor("Scene Two")
	for name, input := range map[string]string{"Scene One": scene1Input, "Scene Two": scene2Input} {
		if strings.Contains(strings.ToLower(input), "forgery") || strings.Contains(input, "伪造") {
			t.Fatalf("%s input backfilled the later revelation:\n%s", name, input)
		}
	}
	if strings.Contains(scene1Input, "Years earlier") || strings.Contains(scene1Input, "多年前") {
		t.Fatalf("Scene One input leaked a later scene into an earlier scene:\n%s", scene1Input)
	}
	edges, err := eng.Meta.ListEdgesByBook(context.Background(), bookID)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range edges {
		if e.Relation == "foreshadows" && e.FromID == bySec["f3"].ID && (e.ToID == bySec["f1"].ID || e.ToID == bySec["f2"].ID) {
			t.Fatalf("hindsight must not be backfilled as foreshadowing edge: %+v", e)
		}
	}
	shard1 := readPass2BShard(t, lib, bookID, revID, "f1")
	shard2 := readPass2BShard(t, lib, bookID, revID, "f2")
	if len(shard1.ReadEntryVersions) != 0 {
		t.Fatalf("first scene should read no prior ledger entries, got %v", shard1.ReadEntryVersions)
	}
	for _, v := range shard2.ReadEntryVersions {
		if strings.HasPrefix(v, bySec["f3"].ID+"@") {
			t.Fatalf("second scene read later reveal unit: %v", shard2.ReadEntryVersions)
		}
	}
	mx, err := LoadBookMatrix(lib, bookID, revID)
	if err != nil {
		t.Fatal(err)
	}
	if mx.Lens != string(model.LensFiction) {
		t.Fatalf("matrix lens = %q", mx.Lens)
	}
	if len(mx.Columns) != 3 {
		t.Fatalf("fiction columns should be scene columns, got %v", mx.Columns)
	}
	for _, col := range mx.Columns {
		if !strings.HasPrefix(col, "Scene ") {
			t.Fatalf("unexpected fiction column %q", col)
		}
	}
	sawKnowledgeOrEvent := false
	for _, c := range mx.Cells {
		if strings.Contains(c.Text, "实际事件") || strings.Contains(c.Text, "角色所知") {
			sawKnowledgeOrEvent = true
		}
	}
	if !sawKnowledgeOrEvent {
		t.Fatalf("fiction cells must distinguish character knowledge vs actual event: %+v", mx.Cells)
	}
}

func TestReadingReferenceVersionedExceptionsManual(t *testing.T) {
	eng, lib, mock := newReadingTestEngine(t, func(kind, input string) (string, error) {
		if kind == "pass2a" {
			switch {
			case strings.Contains(input, "title=Entry A"):
				return readingResponse(map[string]any{
					"units": []map[string]any{{
						"kind": "claim", "scope": "timeout", "statement": "请求超时时需要参考 Timeout 设置",
						"quote": "如果请求超时，请参阅 Timeout 设置。", "block_id": "a-b1",
						"lookup_keys": []string{"timeout"},
					}},
					"definitions": []any{}, "unresolved_refs": []string{"timeout"},
				}), nil
			case strings.Contains(input, "title=Entry B"):
				return readingResponse(map[string]any{
					"units": []map[string]any{
						{
							"kind": "entry_spec", "scope": "timeout", "statement": "参数 timeout 属于版本 1.0，默认 30 秒",
							"quote": "Timeout 默认值为 30 秒。", "block_id": "b-b1",
						},
						{
							"kind": "qualification", "scope": "timeout", "statement": "1.0 旧模式下默认值为 60 秒，属于例外",
							"quote": "在 1.0 的旧模式下默认值为 60 秒。", "block_id": "b-b2",
						},
					},
					"definitions": []map[string]any{{
						"term": "timeout", "aliases": []string{"timeout"},
						"statement": "Timeout 表示等待响应的最长时间", "quote": "Timeout 默认值为 30 秒。", "block_id": "b-b1",
					}},
					"unresolved_refs": []any{},
				}), nil
			case strings.Contains(input, "title=Entry C"):
				return readingResponse(map[string]any{
					"units": []map[string]any{{
						"kind": "entry_spec", "scope": "retry", "statement": "retry 参数控制重试次数",
						"quote": "Retry 控制重试次数。", "block_id": "c-b1",
					}},
					"definitions": []any{}, "unresolved_refs": []any{},
				}), nil
			}
		}
		return "", nil
	})
	const bookID, revID = "book-reference", "rev-1"
	doc := synthReadingDoc(bookID, "Versioned Manual", revID,
		synthSection{id: "a", title: "Entry A", paragraphs: []string{"如果请求超时，请参阅 Timeout 设置。本节说明该参数在不同版本中的默认值以及适用条件，便于快速排查问题。"}},
		synthSection{id: "b", title: "Entry B", paragraphs: []string{"Timeout 默认值为 30 秒。这是标准模式下等待响应的推荐配置，适用于大多数常见请求场景。", "在 1.0 的旧模式下默认值为 60 秒。旧版本在慢速网络环境下会延长等待窗口，升级后需注意差异。"}},
		synthSection{id: "c", title: "Entry C", paragraphs: []string{"Retry 控制重试次数。该参数决定失败后最多重新发送多少次请求，过高会增加服务端压力。"}},
	)
	setReadingBookLens(t, lib, bookID, model.BookClassification{PrimaryLens: string(model.LensReference)})
	if err := eng.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc}, 0); err != nil {
		t.Fatal(err)
	}
	mock.mu.Lock()
	order := slices.Clone(mock.order2B)
	mock.mu.Unlock()
	if len(order) != 3 {
		t.Fatalf("expected 3 pass2b calls in reference mode, got %v", order)
	}
	if !strings.HasSuffix(order[0], "title=Entry B") {
		t.Fatalf("reference must process dependency Entry B first, got order %v", order)
	}
	if !strings.HasSuffix(order[1], "title=Entry A") {
		t.Fatalf("Entry A depends on Entry B and must come second, got order %v", order)
	}
	units, err := eng.Meta.ListUnitsByBook(context.Background(), bookID)
	if err != nil {
		t.Fatal(err)
	}
	bSpec, ok := findReadingUnit(units, func(u model.EvidenceUnit) bool {
		return u.SectionID == "b" && u.Kind == "entry_spec" && strings.Contains(u.Statement, "版本 1.0")
	})
	if !ok {
		t.Fatalf("missing Entry B entry_spec: %+v", units)
	}
	bDef, ok := findReadingUnit(units, func(u model.EvidenceUnit) bool {
		return u.SectionID == "b" && u.Kind == "definition"
	})
	if !ok {
		t.Fatalf("missing Entry B definition: %+v", units)
	}
	if _, ok := findReadingUnit(units, func(u model.EvidenceUnit) bool {
		return u.SectionID == "b" && u.Kind == "qualification" && strings.Contains(u.Statement, "例外")
	}); !ok {
		t.Fatalf("missing Entry B exception qualification: %+v", units)
	}
	shardA := readPass2BShard(t, lib, bookID, revID, "a")
	readA := strings.Join(shardA.ReadEntryVersions, "\n")
	if !strings.Contains(readA, bSpec.ID+"@") || !strings.Contains(readA, bDef.ID+"@") {
		t.Fatalf("Entry A should read Entry B def/spec through explicit cross-reference, got %v", shardA.ReadEntryVersions)
	}
	shardC := readPass2BShard(t, lib, bookID, revID, "c")
	if len(shardC.ReadEntryVersions) != 0 {
		t.Fatalf("reference mode must skip sequential rolling state; Entry C read %v", shardC.ReadEntryVersions)
	}
	mx, err := LoadBookMatrix(lib, bookID, revID)
	if err != nil {
		t.Fatal(err)
	}
	if mx.Lens != string(model.LensReference) {
		t.Fatalf("matrix lens = %q", mx.Lens)
	}
	if !reflect.DeepEqual(mx.Columns, []string{"parameter", "version", "exception"}) {
		t.Fatalf("reference columns = %v", mx.Columns)
	}
	cols := map[string]bool{}
	for _, c := range mx.Cells {
		cols[c.ColKey] = true
	}
	for _, want := range []string{"parameter", "version", "exception"} {
		if !cols[want] {
			t.Fatalf("reference matrix missing %q column, cells=%+v", want, mx.Cells)
		}
	}
}

func TestReadingOtherLensesCoverExpositoryPracticalHistory(t *testing.T) {
	type lensCase struct {
		lens       model.ReadingLens
		columns    []string
		paras1     string
		paras2     string
		unit1      map[string]any
		unit2      map[string]any
		wantCols   []string
		bookTitle  string
		section1ID string
	}
	cases := []lensCase{
		{
			lens: model.LensExpository, columns: []string{"claim", "condition", "counterargument"},
			bookTitle: "Expository Book",
			paras1:    "The claim is clear and central. This opening statement anchors the main argument of the entire book.",
			unit1: map[string]any{
				"kind": "claim", "scope": "thesis", "statement": "这是全书的中心主张",
				"quote": "The claim is clear and central.", "block_id": "e1-b1",
			},
			paras2: "However, the condition holds only under strict assumptions.",
			unit2: map[string]any{
				"kind": "qualification", "scope": "thesis", "statement": "该主张仅在严格条件下成立",
				"quote": "However, the condition holds only under strict assumptions.", "block_id": "e2-b1",
			},
			wantCols: []string{"claim", "condition"},
		},
		{
			lens: model.LensPractical, columns: []string{"prerequisite", "steps", "pitfall"},
			bookTitle: "Practical Handbook",
			paras1:    "You must first prepare the tools. Gather every item before starting the procedure so nothing blocks later steps.",
			unit1: map[string]any{
				"kind": "premise", "scope": "setup", "statement": "必须先准备工具",
				"quote": "You must first prepare the tools.", "block_id": "p1-b1",
			},
			paras2: "Then follow the steps in order and verify each result before moving on to the next one.",
			unit2: map[string]any{
				"kind": "evidence", "scope": "steps", "statement": "然后按顺序执行步骤",
				"quote": "Then follow the steps in order.", "block_id": "p2-b1",
			},
			wantCols: []string{"prerequisite", "steps"},
		},
		{
			lens: model.LensHistory, columns: []string{"source", "time", "interpretation"},
			bookTitle: "History Book",
			paras1:    "The treaty was signed in 1919. It formally ended the war and redrew borders across the region.",
			unit1: map[string]any{
				"kind": "event", "scope": "treaty", "statement": "条约于 1919 年签署",
				"quote": "The treaty was signed in 1919.", "block_id": "h1-b1", "story_time_order": 1919,
			},
			paras2: "Historians interpret the treaty as a turning point.",
			unit2: map[string]any{
				"kind": "claim", "scope": "treaty", "statement": "历史学家将该条约解释为转折点",
				"quote": "Historians interpret the treaty as a turning point.", "block_id": "h2-b1",
			},
			wantCols: []string{"time", "interpretation"},
		},
	}
	for _, tc := range cases {
		t.Run(string(tc.lens), func(t *testing.T) {
			prefix := map[model.ReadingLens]string{model.LensExpository: "e", model.LensPractical: "p", model.LensHistory: "h"}[tc.lens]
			u1 := cloneMap(tc.unit1)
			u1["block_id"] = prefix + "1-b1"
			u2 := cloneMap(tc.unit2)
			u2["block_id"] = prefix + "2-b1"
			eng, lib, _ := newReadingTestEngine(t, func(kind, input string) (string, error) {
				if kind == "pass2a" {
					u := u1
					if strings.Contains(input, "title=Second Section") {
						u = u2
					}
					return readingResponse(map[string]any{"units": []map[string]any{u}, "definitions": []any{}, "unresolved_refs": []any{}}), nil
				}
				return "", nil
			})
			bookID, revID := "book-"+string(tc.lens), "rev-1"
			doc := synthReadingDoc(bookID, tc.bookTitle, revID,
				synthSection{id: prefix + "1", title: "First Section", paragraphs: []string{tc.paras1}},
				synthSection{id: prefix + "2", title: "Second Section", paragraphs: []string{tc.paras2}},
			)
			setReadingBookLens(t, lib, bookID, model.BookClassification{PrimaryLens: string(tc.lens)})
			if err := eng.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc}, 0); err != nil {
				t.Fatal(err)
			}
			mx, err := LoadBookMatrix(lib, bookID, revID)
			if err != nil {
				t.Fatal(err)
			}
			if mx.Lens != string(tc.lens) {
				t.Fatalf("matrix lens = %q want %q", mx.Lens, tc.lens)
			}
			if !reflect.DeepEqual(mx.Columns, tc.columns) {
				t.Fatalf("columns = %v want %v", mx.Columns, tc.columns)
			}
			cols := map[string]bool{}
			for _, c := range mx.Cells {
				cols[c.ColKey] = true
			}
			for _, want := range tc.wantCols {
				if !cols[want] {
					t.Fatalf("matrix missing column %q, cells=%+v", want, mx.Cells)
				}
			}
			mm, err := LoadBookMindmap(lib, bookID, revID)
			if err != nil {
				t.Fatal(err)
			}
			if mm.Lens != string(tc.lens) {
				t.Fatalf("mindmap lens = %q want %q", mm.Lens, tc.lens)
			}
			parts, err := LoadPagePartitions(lib, bookID, revID)
			if err != nil {
				t.Fatal(err)
			}
			if len(parts.Entries) == 0 {
				t.Fatalf("expected partition entries")
			}
			for _, entry := range parts.Entries {
				if entry.SubpageNum < 1 || entry.Slug != fmt.Sprintf("_d%d", entry.SubpageNum) || entry.PartitionID == "" {
					t.Fatalf("bad partition entry %+v", entry)
				}
			}
			units, err := eng.Meta.ListUnitsByBook(context.Background(), bookID)
			if err != nil {
				t.Fatal(err)
			}
			if len(units) < 2 {
				t.Fatalf("expected 2+ units, got %+v", units)
			}
		})
	}
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func TestReadingThreeArmContaminationAndPass3Correction(t *testing.T) {
	eng, lib, mock := newReadingTestEngine(t, func(kind, input string) (string, error) {
		if kind != "pass2a" {
			return "", nil
		}
		switch {
		case strings.Contains(input, "title=Chapter 1"):
			return readingResponse(map[string]any{
				"units": []map[string]any{{
					"kind": "claim", "scope": "hall", "statement": "长廊里有微风",
					"quote": "微风穿过长廊。", "block_id": "s1-b3",
				}},
				"definitions": []map[string]any{{
					"term": "门", "aliases": []string{"银钥"},
					"statement": "门就是银钥，可以开启密室", "quote": "银钥（门）可以开启密室。", "block_id": "s1-b1",
				}},
				"unresolved_refs": []any{},
			}), nil
		case strings.Contains(input, "title=Chapter 2"):
			return readingResponse(map[string]any{
				"units": []map[string]any{{
					"kind": "claim", "scope": "银钥", "statement": "银钥是开启密室的唯一方法，读者可能接受这一错误定义",
					"quote": "银钥是开启密室的唯一方法。", "block_id": "s2-b1", "lookup_keys": []string{"银钥"},
				}},
				"definitions": []any{}, "unresolved_refs": []any{},
			}), nil
		case strings.Contains(input, "title=Chapter 3"):
			return readingResponse(map[string]any{
				"units": []map[string]any{{
					"kind": "claim", "scope": "garden", "statement": "鸟儿在树上鸣叫",
					"quote": "鸟儿在树上鸣叫。", "block_id": "s3-b1",
				}},
				"definitions": []any{}, "unresolved_refs": []any{},
			}), nil
		case strings.Contains(input, "title=Chapter 4"):
			return readingResponse(map[string]any{
				"units": []map[string]any{{
					"kind": "claim", "scope": "门", "statement": "本节纠正前文的错误定义",
					"quote": "这是一种纠正。", "block_id": "s4-b2",
				}},
				"definitions": []map[string]any{{
					"term": "门", "aliases": []string{"银钥"},
					"statement": "门并非银钥，门只是普通的木门", "quote": "门并非银钥，门只是普通的木门。", "block_id": "s4-b1",
				}},
				"unresolved_refs": []any{},
			}), nil
		}
		return "", nil
	})
	const bookID, revID = "book-contamination", "rev-1"
	doc := synthReadingDoc(bookID, "Contamination Test", revID,
		synthSection{id: "s1", title: "Chapter 1", paragraphs: []string{"银钥（门）可以开启密室。", "花园里的玫瑰静静盛开。", "微风穿过长廊。"}},
		synthSection{id: "s2", title: "Chapter 2", paragraphs: []string{"银钥是开启密室的唯一方法。许多读者相信这一点。"}},
		synthSection{id: "s3", title: "Chapter 3", paragraphs: []string{"花园里的玫瑰静静盛开。微风穿过长廊。鸟儿在树上鸣叫。"}},
		synthSection{id: "s4", title: "Chapter 4", paragraphs: []string{"门并非银钥，门只是普通的木门。", "这是一种纠正。"}},
	)
	setReadingBookLens(t, lib, bookID, model.BookClassification{PrimaryLens: string(model.LensExpository)})
	if err := eng.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc}, 0); err != nil {
		t.Fatal(err)
	}
	units, err := eng.Meta.ListUnitsByBook(context.Background(), bookID)
	if err != nil {
		t.Fatal(err)
	}
	falseDef, ok := findReadingUnit(units, func(u model.EvidenceUnit) bool {
		return u.SectionID == "s1" && u.Kind == "definition" && strings.Contains(u.Statement, "门就是银钥")
	})
	if !ok {
		t.Fatalf("missing injected false definition in final graph: %+v", units)
	}
	correctedDef, ok := findReadingUnit(units, func(u model.EvidenceUnit) bool {
		return u.SectionID == "s4" && u.Kind == "definition" && strings.Contains(u.Statement, "门并非银钥")
	})
	if !ok {
		t.Fatalf("missing correction definition in final graph: %+v", units)
	}
	if !strings.Contains(falseDef.Statement, "门就是银钥") {
		t.Fatalf("Pass 3 must not overwrite original observation: %+v", falseDef)
	}
	if !strings.Contains(correctedDef.Statement, "门并非银钥") {
		t.Fatalf("correction unit changed: %+v", correctedDef)
	}
	shard2 := readPass2BShard(t, lib, bookID, revID, "s2")
	if !slices.ContainsFunc(shard2.ReadEntryVersions, func(v string) bool { return strings.HasPrefix(v, falseDef.ID+"@") }) {
		t.Fatalf("bounded ledger should surface the false definition to Chapter 2 via shared alias, got %v", shard2.ReadEntryVersions)
	}
	input2 := mock.inputFor("Chapter 2")
	if !strings.Contains(input2, "门就是银钥，可以开启密室") {
		t.Fatalf("Chapter 2 input missing matched false definition:\n%s", input2)
	}
	shard3 := readPass2BShard(t, lib, bookID, revID, "s3")
	if len(shard3.ReadEntryVersions) != 0 {
		t.Fatalf("bounded ledger must not inject unrelated false definition into Chapter 3, got %v", shard3.ReadEntryVersions)
	}
	input3 := mock.inputFor("Chapter 3")
	if strings.Contains(input3, "门就是银钥") || strings.Contains(input3, "银钥") {
		t.Fatalf("bounded Chapter 3 input contaminated by unrelated false definition:\n%s", input3)
	}
	if strings.Contains(input3, "门就是银钥") {
		t.Fatalf("bounded input leaked false alias definition:\n%s", input3)
	}
	if shard2.StateBudgetTokens != defaultStateBudgetTokens {
		t.Fatalf("default state budget should be %d, got %d", defaultStateBudgetTokens, shard2.StateBudgetTokens)
	}

	// Three-arm comparison on Chapter 3:
	//   arm 1 (isolated section): no ledger state at all
	//   arm 2 (unbounded full history): every prior observation
	//   arm 3 (bounded ledger): the actual persisted shard input
	shard3A := readPass2AShard(t, lib, bookID, revID, "s3")
	isolated := buildPass2BInput(doc, doc.Sections[2], "", "", "", shard3A, nil, lookupResolution{}, false, "", defaultStateBudgetTokens)
	fullHistoryLedger := newReadingLedger()
	for i := 0; i < 3; i++ {
		shard := readPass2AShard(t, lib, bookID, revID, doc.Sections[i].SectionID)
		essay := essayKeyForSection(doc.Sections[i])
		for _, ru := range shard.Units {
			fullHistoryLedger.add(ledgerEntryFromUnit(ru, essay))
		}
	}
	unbounded := buildPass2BInput(doc, doc.Sections[2], "", "", "", shard3A, fullHistoryLedger.entries, lookupResolution{}, false, "", 1<<20)
	contaminated := func(in string) int {
		n := 0
		for _, marker := range []string{"门就是银钥", "银钥"} {
			if strings.Contains(in, marker) {
				n++
			}
		}
		return n
	}
	if got := contaminated(isolated); got != 0 {
		t.Fatalf("isolated arm should be clean, got %d markers", got)
	}
	if got := contaminated(unbounded); got == 0 {
		t.Fatalf("unbounded full-history arm should contain the injected false definition (contamination expected)")
	}
	boundedMarkers := contaminated(input3)
	if boundedMarkers >= contaminated(unbounded) {
		t.Fatalf("bounded blast radius (%d) must be smaller than unbounded full-history (%d)", boundedMarkers, contaminated(unbounded))
	}

	edges, err := eng.Meta.ListEdgesByBook(context.Background(), bookID)
	if err != nil {
		t.Fatal(err)
	}
	foundSupersedes := false
	for _, e := range edges {
		if e.Relation == "supersedes" && e.FromID == correctedDef.ID && e.ToID == falseDef.ID {
			foundSupersedes = true
			if len(e.Evidence) == 0 {
				t.Fatalf("Pass 3 edge must be evidence-backed: %+v", e)
			}
		}
	}
	if !foundSupersedes {
		t.Fatalf("Pass 3 should append evidence-backed supersedes edge %s -> %s, got %+v", correctedDef.ID, falseDef.ID, edges)
	}
	afterUnits, err := eng.Meta.ListUnitsByBook(context.Background(), bookID)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterUnits) != len(units) {
		t.Fatalf("Pass 3 must be append-only; units before=%d after=%d", len(units), len(afterUnits))
	}
}

func TestReadingStateBudgetAndTruncation(t *testing.T) {
	terms := []string{"termA", "termB", "termC", "termD", "termE", "termF"}
	paras := make([]string, 0, len(terms))
	for _, term := range terms {
		paras = append(paras, term+" 的定义是："+strings.Repeat("这是一段很长的定义说明文字，用于测试状态预算截断行为。", 8)+" 结束。")
	}
	respond := func(kind, input string) (string, error) {
		if kind != "pass2a" {
			return "", nil
		}
		if strings.Contains(input, "title=Definitions") {
			defs := make([]map[string]any, 0, len(terms))
			for i, term := range terms {
				defs = append(defs, map[string]any{
					"term": term, "aliases": []string{term},
					"statement": term + " 的完整定义" + strings.Repeat("说明", 20),
					"quote":     paras[i], "block_id": fmt.Sprintf("d1-b%d", i+1),
				})
			}
			return readingResponse(map[string]any{"units": []any{}, "definitions": defs, "unresolved_refs": []any{}}), nil
		}
		if strings.Contains(input, "title=Lookup") {
			return readingResponse(map[string]any{
				"units": []map[string]any{{
					"kind": "claim", "scope": "lookup", "statement": "本节需要同时核对所有术语",
					"quote":    "需要同时核对 termA termB termC termD termE termF 的含义。",
					"block_id": "d2-b1", "lookup_keys": terms,
				}},
				"definitions": []any{}, "unresolved_refs": []any{},
			}), nil
		}
		return "", nil
	}
	const bookID, revID = "book-budget", "rev-1"
	doc := synthReadingDoc(bookID, "Budget Book", revID,
		synthSection{id: "d1", title: "Definitions", paragraphs: paras},
		synthSection{id: "d2", title: "Lookup", paragraphs: []string{"SECTION-TWO 需要同时核对 termA termB termC termD termE termF 的含义。"}},
	)
	// A tiny state budget cannot fit even one definition: everything is omitted,
	// truncation is explicit, but the primary source is never truncated.
	eng, lib, mock := newReadingTestEngine(t, respond)
	setReadingBookLens(t, lib, bookID, model.BookClassification{PrimaryLens: string(model.LensExpository)})
	if err := eng.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc}, 30); err != nil {
		t.Fatal(err)
	}
	shard := readPass2BShard(t, lib, bookID, revID, "d2")
	if shard.StateBudgetTokens != 30 {
		t.Fatalf("StateBudgetTokens = %d", shard.StateBudgetTokens)
	}
	if !shard.StateTruncated || shard.GapNote == "" {
		t.Fatalf("expected explicit truncation gap, got truncated=%v gap=%q", shard.StateTruncated, shard.GapNote)
	}
	if shard.StateTokens > 30 {
		t.Fatalf("state tokens %d exceeded budget 30", shard.StateTokens)
	}
	if len(shard.ReadEntryVersions) != 0 {
		t.Fatalf("expected no entries to fit in 30 tokens, got %v", shard.ReadEntryVersions)
	}
	input := mock.inputFor("Lookup")
	if !strings.Contains(input, "[state truncated]") {
		t.Fatalf("truncation marker missing from pass2b input:\n%s", input)
	}
	if !strings.Contains(input, "SECTION-TWO 需要同时核对 termA termB termC termD termE termF 的含义。") {
		t.Fatalf("primary source text must never be truncated:\n%s", input)
	}

	// A budget sized to the smallest ledger entry must keep the highest-priority
	// matched entries and still report truncation for the remainder.
	pass2A := readPass2AShard(t, lib, bookID, revID, "d1")
	if len(pass2A.Units) != len(terms) {
		t.Fatalf("expected %d definitions, got %d", len(terms), len(pass2A.Units))
	}
	essay := essayKeyForSection(doc.Sections[0])
	minTokens := 0
	for _, ru := range pass2A.Units {
		toks := llm.EstimateTokens(ledgerEntryPromptText(ledgerEntryFromUnit(ru, essay)))
		if toks <= 0 {
			toks = 1
		}
		if minTokens == 0 || toks < minTokens {
			minTokens = toks
		}
	}
	if err := eng.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc}, minTokens); err != nil {
		t.Fatal(err)
	}
	partial := readPass2BShard(t, lib, bookID, revID, "d2")
	if partial.StateBudgetTokens != minTokens {
		t.Fatalf("partial budget StateBudgetTokens = %d want %d", partial.StateBudgetTokens, minTokens)
	}
	if !partial.StateTruncated || partial.GapNote == "" {
		t.Fatalf("partial budget must report truncation, got truncated=%v gap=%q", partial.StateTruncated, partial.GapNote)
	}
	if partial.StateTokens > minTokens {
		t.Fatalf("partial state tokens %d exceeded budget %d", partial.StateTokens, minTokens)
	}
	if len(partial.ReadEntryVersions) == 0 || len(partial.ReadEntryVersions) >= len(terms) {
		t.Fatalf("expected at least one prioritized matched entry and some omitted, got %v", partial.ReadEntryVersions)
	}
}

func TestReadingDeterminismReplayAndTargetedInvalidation(t *testing.T) {
	deterministicRespond := func(kind, input string) (string, error) {
		switch kind {
		case "xray":
			return readingResponse(map[string]any{
				"suggested_primary_lens": "expository", "suggested_secondary_lenses": []string{},
				"outline": []string{"SECTION-A", "SECTION-B", "SECTION-C"}, "questions": []string{}, "hypotheses": []string{"结构假设"},
			}), nil
		case "pass2a":
			switch {
			case strings.Contains(input, "title=SECTION-A"):
				if strings.Contains(input, "chronon 指时间的最小不可分单位。") {
					return readingResponse(map[string]any{
						"units": []any{},
						"definitions": []map[string]any{{
							"term": "chronon", "aliases": []string{"chronon"},
							"statement": "chronon 是时间的最小单位",
							"quote":     "chronon 指时间的最小不可分单位。", "block_id": "a-b1",
						}},
						"unresolved_refs": []any{},
					}), nil
				}
				return readingResponse(map[string]any{"units": []any{}, "definitions": []any{}, "unresolved_refs": []any{}}), nil
			case strings.Contains(input, "title=SECTION-B"):
				return readingResponse(map[string]any{
					"units": []map[string]any{{
						"kind": "claim", "scope": "chronon", "statement": "本节需要查证 chronon 的含义",
						"quote": "需要查证 chronon 的含义。", "block_id": "b-b1", "lookup_keys": []string{"chronon"},
					}},
					"definitions": []any{}, "unresolved_refs": []string{"chronon"},
				}), nil
			case strings.Contains(input, "title=SECTION-C"):
				return readingResponse(map[string]any{
					"units": []map[string]any{{
						"kind": "claim", "scope": "garden", "statement": "玫瑰在花园盛开",
						"quote": "花园里玫瑰盛开。", "block_id": "c-b1",
					}},
					"definitions": []any{}, "unresolved_refs": []any{},
				}), nil
			}
		}
		return "", nil
	}
	const bookID, revID = "book-replay", "rev-1"
	makeDoc := func(secAText string) *model.CanonicalDocument {
		return synthReadingDoc(bookID, "Replay Book", revID,
			synthSection{id: "a", title: "SECTION-A", paragraphs: []string{secAText}},
			synthSection{id: "b", title: "SECTION-B", paragraphs: []string{"SECTION-B 需要查证 chronon 的含义。"}},
			synthSection{id: "c", title: "SECTION-C", paragraphs: []string{"SECTION-C 花园里玫瑰盛开。"}},
		)
	}
	doc := makeDoc("SECTION-A 日常记录，没有术语定义。")

	eng1, lib1, mock1 := newReadingTestEngine(t, deterministicRespond)
	setReadingBookLens(t, lib1, bookID, model.BookClassification{PrimaryLens: string(model.LensExpository)})
	if err := eng1.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc}, 0); err != nil {
		t.Fatalf("clean run: %v", err)
	}
	cleanSnapshot := readingArtifactsSnapshot(t, eng1, lib1, bookID, revID)
	if mock1.count("pass2a") != 3 || mock1.count("pass2b") != 3 || mock1.count("xray") != 1 {
		t.Fatalf("unexpected clean call counts: 2a=%d 2b=%d xray=%d", mock1.count("pass2a"), mock1.count("pass2b"), mock1.count("xray"))
	}
	// Rerunning without changes must reuse every shard and reproduce identical artifacts.
	if err := eng1.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc}, 0); err != nil {
		t.Fatalf("replay run: %v", err)
	}
	reportReplay := readRunReport(t, lib1, bookID, revID)
	if len(reportReplay.Recomputed2A) != 0 || len(reportReplay.Recomputed2B) != 0 {
		t.Fatalf("clean rerun must reuse shards, report=%+v", reportReplay)
	}
	if len(reportReplay.Reused2A) != 3 || len(reportReplay.Reused2B) != 3 {
		t.Fatalf("clean rerun should reuse all 3 sections, report=%+v", reportReplay)
	}
	if mock1.count("pass2a") != 3 || mock1.count("pass2b") != 3 || mock1.count("xray") != 1 {
		t.Fatalf("replay should not call LLM again: 2a=%d 2b=%d xray=%d", mock1.count("pass2a"), mock1.count("pass2b"), mock1.count("xray"))
	}
	if got := readingArtifactsSnapshot(t, eng1, lib1, bookID, revID); got != cleanSnapshot {
		t.Fatalf("clean replay artifacts differ")
	}

	// Interrupted run followed by resume must converge to identical artifacts.
	var interruptOnce sync.Once
	var cancelRun context.CancelFunc
	interruptingRespond := func(kind, input string) (string, error) {
		if kind == "pass2b" && strings.Contains(input, "title=SECTION-B") {
			hit := false
			interruptOnce.Do(func() {
				hit = true
				if cancelRun != nil {
					cancelRun()
				}
			})
			if hit {
				return "", fmt.Errorf("simulated interruption on SECTION-B")
			}
		}
		return deterministicRespond(kind, input)
	}
	eng2, lib2, mock2 := newReadingTestEngine(t, interruptingRespond)
	setReadingBookLens(t, lib2, bookID, model.BookClassification{PrimaryLens: string(model.LensExpository)})
	runCtx, cancel := context.WithCancel(context.Background())
	cancelRun = cancel
	if err := eng2.RunDeepReading(runCtx, []*model.CanonicalDocument{doc}, 0); err == nil {
		t.Fatal("expected interrupted run to fail")
	}
	cancel()
	if err := eng2.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc}, 0); err != nil {
		t.Fatalf("resume run: %v", err)
	}
	reportResume := readRunReport(t, lib2, bookID, revID)
	if len(reportResume.Reused2A) != 3 {
		t.Fatalf("resume should reuse all 2A shards, report=%+v", reportResume)
	}
	if !slices.Contains(reportResume.Reused2B, "a") {
		t.Fatalf("resume should reuse completed SECTION-A 2B shard, report=%+v", reportResume)
	}
	if !slices.Contains(reportResume.Recomputed2B, "b") || !slices.Contains(reportResume.Recomputed2B, "c") {
		t.Fatalf("resume should recompute interrupted SECTION-B and downstream SECTION-C, report=%+v", reportResume)
	}
	if mock2.count("xray") != 1 {
		t.Fatalf("resume should reuse persisted X-Ray, xray calls=%d", mock2.count("xray"))
	}
	if got := readingArtifactsSnapshot(t, eng2, lib2, bookID, revID); got != cleanSnapshot {
		t.Fatalf("resume artifacts differ from clean run")
	}

	// Targeted invalidation: adding a definition for a previously MISSED lookup
	// key must recompute only dependent downstream sections.
	eng3, lib3, mock3 := newReadingTestEngine(t, deterministicRespond)
	setReadingBookLens(t, lib3, bookID, model.BookClassification{PrimaryLens: string(model.LensExpository)})
	if err := eng3.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc}, 0); err != nil {
		t.Fatal(err)
	}
	shardBBefore := readPass2BShard(t, lib3, bookID, revID, "b")
	if !slices.Contains(shardBBefore.LookupOutcomes, "chronon=MISS") {
		t.Fatalf("expected chronon=MISS before definition exists, got %v", shardBBefore.LookupOutcomes)
	}
	if len(shardBBefore.ReadEntryVersions) != 0 {
		t.Fatalf("expected no read entries before definition exists, got %v", shardBBefore.ReadEntryVersions)
	}
	callsCBefore := mock3.pass2BCount("SECTION-C")
	if callsCBefore != 1 {
		t.Fatalf("SECTION-C pass2b calls before invalidation = %d", callsCBefore)
	}

	doc2 := makeDoc("SECTION-A chronon 指时间的最小不可分单位。")
	if err := eng3.RunDeepReading(context.Background(), []*model.CanonicalDocument{doc2}, 0); err != nil {
		t.Fatalf("invalidation run: %v", err)
	}
	report := readRunReport(t, lib3, bookID, revID)
	if !reflect.DeepEqual(report.Recomputed2A, []string{"a"}) {
		t.Fatalf("only SECTION-A 2A should recompute, got %v (report=%+v)", report.Recomputed2A, report)
	}
	for _, id := range []string{"b", "c"} {
		if !slices.Contains(report.Reused2A, id) {
			t.Fatalf("SECTION-%s 2A should be reused, report=%+v", strings.ToUpper(id), report)
		}
	}
	if !slices.Contains(report.Recomputed2B, "a") || !slices.Contains(report.Recomputed2B, "b") {
		t.Fatalf("SECTION-A and dependent SECTION-B 2B should recompute, report=%+v", report)
	}
	if !slices.Contains(report.Reused2B, "c") {
		t.Fatalf("SECTION-C does not query chronon and should keep its 2B shard, report=%+v", report)
	}
	if got := mock3.pass2BCount("SECTION-C"); got != callsCBefore {
		t.Fatalf("SECTION-C pass2b was recomputed (%d -> %d)", callsCBefore, got)
	}
	units, err := eng3.Meta.ListUnitsByBook(context.Background(), bookID)
	if err != nil {
		t.Fatal(err)
	}
	def, ok := findReadingUnit(units, func(u model.EvidenceUnit) bool {
		return u.SectionID == "a" && u.Kind == "definition" && strings.Contains(u.Statement, "chronon 是时间的最小单位")
	})
	if !ok {
		t.Fatalf("missing newly added definition: %+v", units)
	}
	shardBAfter := readPass2BShard(t, lib3, bookID, revID, "b")
	if slices.Contains(shardBAfter.LookupOutcomes, "chronon=MISS") {
		t.Fatalf("chronon lookup should resolve after definition added, got %v", shardBAfter.LookupOutcomes)
	}
	if !slices.ContainsFunc(shardBAfter.ReadEntryVersions, func(v string) bool { return strings.HasPrefix(v, def.ID+"@") }) {
		t.Fatalf("SECTION-B should now read new definition %s, got %v", def.ID, shardBAfter.ReadEntryVersions)
	}
	if inputB := mock3.inputFor("SECTION-B"); !strings.Contains(inputB, "chronon 是时间的最小单位") {
		t.Fatalf("SECTION-B input should now include the new definition:\n%s", inputB)
	}
	edges, err := eng3.Meta.ListEdgesByBook(context.Background(), bookID)
	if err != nil {
		t.Fatal(err)
	}
	foundResolve := false
	for _, e := range edges {
		if e.Relation != "resolves" || e.FromID != def.ID {
			continue
		}
		to, ok := findReadingUnit(units, func(u model.EvidenceUnit) bool { return u.ID == e.ToID })
		if ok && to.SectionID == "b" && to.Kind == "note" {
			foundResolve = true
		}
	}
	if !foundResolve {
		t.Fatalf("Pass 3 should resolve SECTION-B unresolved chronon note from new definition, edges=%+v", edges)
	}
}

type budgetedReadingProvider struct {
	tracker *llm.BudgetTracker
	cost    float64
	mu      sync.Mutex
	calls   int
}

func (p *budgetedReadingProvider) WithBudget(t *llm.BudgetTracker) llm.ModelProvider {
	return &budgetedReadingProvider{tracker: t, cost: p.cost}
}

func (p *budgetedReadingProvider) charge(model string) error {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	if p.tracker != nil {
		id, err := p.tracker.Reserve(p.cost)
		if err != nil {
			return err
		}
		return p.tracker.RecordReservation(id, p.cost)
	}
	return nil
}

func (p *budgetedReadingProvider) ChatText(ctx context.Context, req llm.ChatRequest) (*llm.ChatResponse, error) {
	if err := p.charge(req.Model); err != nil {
		return nil, err
	}
	return &llm.ChatResponse{Content: defaultReadingResponse(readingKindFromPrompt(req.Messages[0].Content)), Model: req.Model}, nil
}

func (p *budgetedReadingProvider) ChatJSON(ctx context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	if err := p.charge(req.Model); err != nil {
		return nil, err
	}
	raw := defaultReadingResponse(readingKindFromPrompt(req.Messages[0].Content))
	if req.Messages != nil && len(req.Messages) > 0 && strings.Contains(req.Messages[0].Content, "section card") {
		raw = `{"summary":"摘要","mentions":[],"claims":[]}`
	}
	if err := json.Unmarshal([]byte(raw), target); err != nil {
		return nil, err
	}
	return &llm.ChatResponse{Content: raw, Model: req.Model}, nil
}

func (p *budgetedReadingProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0}
	}
	return out, nil
}

func (p *budgetedReadingProvider) EstimateCost(string, int, int) float64 { return p.cost }

func TestReadingDeepBuildSharesOuterBudgetAndSpentUSD(t *testing.T) {
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	src := filepath.Join(t.TempDir(), "budget.md")
	if err := os.WriteFile(src, []byte("# 第一章 预算\n\n这是一段用于验证嵌套深度精读共享预算的测试文本。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.AddBook(context.Background(), src, service.AddOptions{Title: "预算测试"}); err != nil {
		t.Fatal(err)
	}
	// Configure real-looking chat model fields so requireRealModels passes.
	svc.Lib.Config.LLM.Provider = "openai"
	svc.Lib.Config.LLM.FastModel = "fast-test"
	svc.Lib.Config.LLM.StrongModel = "strong-test"
	svc.Lib.Config.Embedding.Model = "embed-test"

	// 1. Tight budget must halt deep reading / X-Ray instead of resetting to a fresh ledger.
	tightEng := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, &budgetedReadingProvider{cost: 1.0}, llm.NewBudgetTracker(1.5))
	resTight, errTight := tightEng.RunBuild(context.Background(), BuildOptions{Mode: "deep", BudgetUSD: 1.5, Concurrency: 1})
	if errTight == nil {
		t.Fatalf("expected budget exhaustion error under shared outer budget, got result=%+v", resTight)
	}
	if resTight == nil || resTight.SpentUSD <= 0 {
		t.Fatalf("expected non-zero SpentUSD on partial budgeted run, got %+v", resTight)
	}

	// 2. Ample budget aggregates S1 + X-Ray + Pass 2/3/4 spend into outer SpentUSD.
	ampleEng := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, &budgetedReadingProvider{cost: 0.25}, llm.NewBudgetTracker(10.0))
	resAmple, errAmple := ampleEng.RunBuild(context.Background(), BuildOptions{Mode: "deep", BudgetUSD: 10.0, Concurrency: 1})
	if errAmple != nil {
		t.Fatalf("ample deep build failed: %v", errAmple)
	}
	// At minimum X-Ray + Pass 2A + Pass 2B + Pass 3 (>= 4 calls @ 0.25 = 1.00; S1 is cached or charged too).
	if resAmple.SpentUSD < 0.75 {
		t.Fatalf("expected outer SpentUSD to include nested X-Ray/deep reading spend, got %.2f", resAmple.SpentUSD)
	}
}

type truncatingPass2AProvider struct {
	mu    sync.Mutex
	calls []string
}

func (p *truncatingPass2AProvider) ChatText(context.Context, llm.ChatRequest) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: `{}`, Model: "stub"}, nil
}

func (p *truncatingPass2AProvider) ChatJSON(_ context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	input := req.Messages[len(req.Messages)-1].Content
	p.mu.Lock()
	p.calls = append(p.calls, input)
	p.mu.Unlock()
	// Count body blocks in the prompt; truncate whenever > 2 blocks are sent at once.
	blockLines := 0
	var firstBlockID, firstQuote string
	for _, line := range strings.Split(input, "\n") {
		if strings.HasPrefix(line, "[s1-b") && strings.Contains(line, "] ") {
			blockLines++
			if firstBlockID == "" {
				head, body, _ := strings.Cut(line, "] ")
				firstBlockID, _, _ = strings.Cut(strings.TrimPrefix(head, "["), " ")
				firstQuote = strings.TrimSpace(body)
			}
		}
	}
	if blockLines > 2 {
		return nil, llm.ErrOutputTruncated
	}
	payload := map[string]any{
		"units": []map[string]any{{
			"kind":             "claim",
			"scope":            "split-test",
			"statement":        "观察：" + firstBlockID,
			"quote":            firstQuote,
			"block_id":         firstBlockID,
			"epistemic_status": "fact_grounded",
			"voice":            map[string]any{"author_stance": "endorse"},
		}},
		"definitions":     []any{},
		"unresolved_refs": []any{},
	}
	raw, _ := json.Marshal(payload)
	if err := json.Unmarshal(raw, target); err != nil {
		return nil, err
	}
	return &llm.ChatResponse{Content: string(raw), Model: "stub"}, nil
}

func (p *truncatingPass2AProvider) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0}
	}
	return out, nil
}

func (p *truncatingPass2AProvider) EstimateCost(string, int, int) float64 { return 0 }

func TestReadingPass2ASplitsBlocksOnOutputTruncated(t *testing.T) {
	root := t.TempDir()
	lib, err := library.Init(root)
	if err != nil {
		t.Fatal(err)
	}
	loadedLib, err := library.Open(lib.Root)
	if err != nil {
		t.Fatal(err)
	}
	prov := &truncatingPass2AProvider{}
	eng := NewEngine(loadedLib, nil, nil, nil, prov, llm.NewBudgetTracker(5))
	doc := synthReadingDoc("b-split", "分块测试书", "rev-1",
		synthSection{id: "s1", title: "长章", paragraphs: []string{
			"第一段陈述了一个核心论点。",
			"第二段补充了历史背景。",
			"第三段提出了关键限定条件。",
			"第四段给出了反例与回应。",
		}},
	)
	dir := readingDir(loadedLib, doc.Book.BookID, doc.Revision.RevisionID)
	if err := os.MkdirAll(filepath.Join(dir, "pass2a"), 0o755); err != nil {
		t.Fatal(err)
	}
	b := eng.newBuild(BuildOptions{Mode: "deep"})
	states := []*sectionReadingState{{Sec: doc.Sections[0], Index: 0, Lens: model.LensExpository}}
	if err := eng.runPass2AAll(context.Background(), b, doc, states); err != nil {
		t.Fatalf("expected lossless split recovery on ErrOutputTruncated, got %v", err)
	}
	if len(states[0].Pass2A.Units) != 2 {
		t.Fatalf("expected merged units from both split halves (2), got %d: %+v", len(states[0].Pass2A.Units), states[0].Pass2A.Units)
	}
	if len(prov.calls) < 3 {
		t.Fatalf("expected 1 truncated call + 2 half calls (>=3), got %d", len(prov.calls))
	}
}

func TestReadingPass3BoundedEdgesNoCartesianExplosion(t *testing.T) {
	run := func(units []readingUnit, secs []synthSection) []model.EvidenceEdge {
		t.Helper()
		doc := synthReadingDoc("b-pass3-bound", "Pass3 Bounded", "rev-1", secs...)
		eng := &Engine{}
		out, err := eng.runPass3Reconcile(context.Background(), nil, doc, units, nil, map[string]model.ReadingLens{}, model.LensExpository)
		if err != nil {
			t.Fatal(err)
		}
		return out.Edges
	}
	makeUnit := func(idx int, secID, scope, statement string, lookupKeys []string) readingUnit {
		quote := fmt.Sprintf("第%d节给出可核验的陈述。", idx)
		return readingUnit{
			Unit: model.EvidenceUnit{
				ID: fmt.Sprintf("u_p3_%02d", idx), BookID: "b-pass3-bound", RevisionID: "rev-1",
				SectionID: secID, Kind: "claim", Scope: scope, Statement: statement,
				Evidence:        []model.EvidenceBind{{BlockID: fmt.Sprintf("%s-b1", secID), Role: "context", Required: false}},
				EpistemicStatus: "fact_grounded",
			},
			Quote: quote, Aliases: []string{"shared-alias"}, LookupKeys: lookupKeys,
		}
	}

	// 25 units share only a broad lookup key; lookup keys must not drive
	// deterministic Pass 3 relations and no Cartesian edge set may appear.
	var broadSecs []synthSection
	var broadUnits []readingUnit
	for i := 1; i <= 25; i++ {
		secID := fmt.Sprintf("sec-%d", i)
		broadSecs = append(broadSecs, synthSection{id: secID, title: fmt.Sprintf("Broad %d", i), paragraphs: []string{fmt.Sprintf("第%d节给出可核验的陈述。", i)}})
		broadUnits = append(broadUnits, makeUnit(i, secID, fmt.Sprintf("topic-%d", i), fmt.Sprintf("并非共同主题的结论 %d", i), []string{"broad-lookup-key"}))
	}
	if edges := run(broadUnits, broadSecs); len(edges) != 0 {
		t.Fatalf("broad lookup key must not create deterministic edges, got %d: %+v", len(edges), edges)
	}

	// 25 units sharing one generic scope (>12) must not explode refutes/qualifies.
	var genericSecs []synthSection
	var genericUnits []readingUnit
	for i := 1; i <= 25; i++ {
		secID := fmt.Sprintf("sec-%d", i)
		genericSecs = append(genericSecs, synthSection{id: secID, title: fmt.Sprintf("Generic %d", i), paragraphs: []string{fmt.Sprintf("第%d节给出可核验的陈述。", i)}})
		genericUnits = append(genericUnits, makeUnit(i, secID, "generic-scope", fmt.Sprintf("并非通用结论 %d", i), nil))
	}
	if edges := run(genericUnits, genericSecs); len(edges) != 0 {
		t.Fatalf("generic shared scope must skip refutes/qualifies, got %d: %+v", len(edges), edges)
	}

	// A bounded non-generic scope links each later unit to at most one most
	// recent earlier unit per relation (5 later units -> at most 5 edges).
	var boundedSecs []synthSection
	var boundedUnits []readingUnit
	for i := 1; i <= 10; i++ {
		secID := fmt.Sprintf("sec-%d", i)
		boundedSecs = append(boundedSecs, synthSection{id: secID, title: fmt.Sprintf("Bounded %d", i), paragraphs: []string{fmt.Sprintf("第%d节给出可核验的陈述。", i)}})
		statement := fmt.Sprintf("共同结论 %d", i)
		if i > 5 {
			statement = fmt.Sprintf("并非共同结论 %d", i)
		}
		boundedUnits = append(boundedUnits, makeUnit(i, secID, "bounded-scope", statement, nil))
	}
	edges := run(boundedUnits, boundedSecs)
	if len(edges) == 0 || len(edges) > 5 {
		t.Fatalf("expected bounded refutes edges (1..5), got %d: %+v", len(edges), edges)
	}
	fromCount := map[string]int{}
	for _, edge := range edges {
		if edge.Relation != "refutes" {
			t.Fatalf("unexpected edge relation %q: %+v", edge.Relation, edge)
		}
		fromCount[edge.FromID]++
		if fromCount[edge.FromID] > 1 {
			t.Fatalf("later unit must link to at most one earlier unit per relation: %+v", edges)
		}
	}
}

func projectionTestUnit(doc *model.CanonicalDocument, id, secID, scope, kind, statement, anchorID, epi string) readingUnit {
	var evidence []model.EvidenceBind
	if anchorID != "" {
		evidence = []model.EvidenceBind{{AnchorID: anchorID, BlockID: "blk-" + id, Role: "primary", Required: true}}
	} else {
		evidence = []model.EvidenceBind{{BlockID: "blk-" + id, Role: "context", Required: false}}
	}
	return readingUnit{Unit: model.EvidenceUnit{
		ID: id, BookID: doc.Book.BookID, RevisionID: readingRevision(doc), SectionID: secID,
		Kind: kind, Scope: scope, Statement: statement, Evidence: evidence,
		SupportLogic: "all", EpistemicStatus: epi,
	}}
}

func projectionTestEngine(t *testing.T) (*library.Library, *Engine) {
	t.Helper()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	lib, err := library.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	return lib, NewEngine(lib, nil, nil, nil, nil, nil)
}

func TestReadingProjectionExcludesHeadingOnlyAndBoilerplate(t *testing.T) {
	lib, eng := projectionTestEngine(t)
	doc := synthReadingDoc("book-proj-filter", "Projection Filter", "rev-1",
		synthSection{id: "h1", title: "Heading Only", paragraphs: []string{"Tiny."}},
		synthSection{id: "s2", title: "Body", paragraphs: []string{"This body paragraph is long enough to be treated as real section content."}},
	)
	units := []readingUnit{
		projectionTestUnit(doc, "u_heading", "h1", "heading-row", "claim", "[claim] 标题占位主张", "a_heading", "fact_grounded"),
		projectionTestUnit(doc, "u_boiler", "s2", "boiler-row", "claim", "[claim] 仅含标题尚无正文论述", "a_boiler", "fact_grounded"),
		projectionTestUnit(doc, "u_keep", "s2", "body-row", "claim", "[claim] 真正的内容主张", "a_keep", "fact_grounded"),
	}
	edges := []model.EvidenceEdge{
		{ID: "e_h", BookID: doc.Book.BookID, RevisionID: "rev-1", FromID: "u_heading", Relation: "supports", ToID: "u_keep", Status: "active"},
		{ID: "e_b", BookID: doc.Book.BookID, RevisionID: "rev-1", FromID: "u_boiler", Relation: "supports", ToID: "u_keep", Status: "active"},
	}
	cls := model.BookClassification{PrimaryLens: string(model.LensExpository)}
	if _, _, _, err := eng.projectReadingViews(doc, units, edges, nil, cls, map[string]model.ReadingLens{}); err != nil {
		t.Fatal(err)
	}
	mx, err := LoadBookMatrix(lib, doc.Book.BookID, "rev-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(mx.Cells) != 1 || !reflect.DeepEqual(mx.Cells[0].UnitIDs, []string{"u_keep"}) {
		t.Fatalf("heading-only/boilerplate units must be excluded from matrix: %+v", mx.Cells)
	}
	if !reflect.DeepEqual(mx.Rows, []string{"body-row"}) {
		t.Fatalf("filtered rows leaked into matrix: %v", mx.Rows)
	}
	mm, err := LoadBookMindmap(lib, doc.Book.BookID, "rev-1")
	if err != nil {
		t.Fatal(err)
	}
	var evidenceCells int
	for _, node := range mm.Nodes {
		if node.NodeKind == "evidence_cell" {
			evidenceCells++
			if !reflect.DeepEqual(node.UnitIDs, []string{"u_keep"}) {
				t.Fatalf("filtered unit leaked into mindmap cell: %+v", node)
			}
		}
	}
	if evidenceCells != 1 || len(mm.Edges) != 0 {
		t.Fatalf("expected one kept evidence cell and no edges from filtered units, cells=%d edges=%+v", evidenceCells, mm.Edges)
	}
	if len(units) != 3 {
		t.Fatalf("projection must not delete input units: %d", len(units))
	}
}

func TestReadingProjectionConciseCellTextPreservesBindings(t *testing.T) {
	lib, eng := projectionTestEngine(t)
	doc := synthReadingDoc("book-proj-concise", "Concise Projection", "rev-1",
		synthSection{id: "s1", title: "Body", paragraphs: []string{"This body paragraph is long enough to be treated as real section content."}},
	)
	longTail := strings.Repeat("长", 260)
	units := []readingUnit{
		projectionTestUnit(doc, "u1", "s1", "core-thesis", "claim", "[claim] 假设依据一不应被选中", "a_1", "hypothesis"),
		projectionTestUnit(doc, "u2", "s1", "core-thesis", "claim", "[definition] 事实依据一", "a_2", "fact_grounded"),
		projectionTestUnit(doc, "u3", "s1", "core-thesis", "claim", "[premise] 事实依据二"+longTail, "a_3", "fact_grounded"),
		projectionTestUnit(doc, "u4", "s1", "core-thesis", "claim", "[claim] 假设依据二不应被选中", "a_4", "hypothesis"),
	}
	cls := model.BookClassification{PrimaryLens: string(model.LensExpository)}
	if _, _, _, err := eng.projectReadingViews(doc, units, nil, nil, cls, map[string]model.ReadingLens{}); err != nil {
		t.Fatal(err)
	}
	mx, err := LoadBookMatrix(lib, doc.Book.BookID, "rev-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(mx.Cells) != 1 {
		t.Fatalf("expected one matrix cell, got %+v", mx.Cells)
	}
	cell := mx.Cells[0]
	if len([]rune(cell.Text)) > 220 {
		t.Fatalf("matrix cell text exceeds 220 runes: %d %q", len([]rune(cell.Text)), cell.Text)
	}
	if !strings.Contains(cell.Text, "事实依据一") || !strings.Contains(cell.Text, "事实依据二") {
		t.Fatalf("cell text did not select top fact_grounded units: %q", cell.Text)
	}
	if strings.Contains(cell.Text, "假设依据") || strings.Contains(cell.Text, "[definition]") || strings.Contains(cell.Text, "[premise]") {
		t.Fatalf("cell text kept low-signal units or raw bracket kinds: %q", cell.Text)
	}
	if !strings.HasSuffix(cell.Text, "（共 4 条依据）") {
		t.Fatalf("cell text missing evidence count suffix: %q", cell.Text)
	}
	wantUnitIDs := []string{"u1", "u2", "u3", "u4"}
	wantAnchors := []string{"a_1", "a_2", "a_3", "a_4"}
	if !reflect.DeepEqual(cell.UnitIDs, wantUnitIDs) || !reflect.DeepEqual(cell.AnchorIDs, wantAnchors) {
		t.Fatalf("matrix cell bindings must stay complete: units=%v anchors=%v", cell.UnitIDs, cell.AnchorIDs)
	}
	mm, err := LoadBookMindmap(lib, doc.Book.BookID, "rev-1")
	if err != nil {
		t.Fatal(err)
	}
	var leaf *model.MindmapNode
	for i := range mm.Nodes {
		if mm.Nodes[i].NodeKind == "evidence_cell" {
			leaf = &mm.Nodes[i]
			break
		}
	}
	if leaf == nil {
		t.Fatal("missing evidence cell node")
	}
	if !strings.HasPrefix(leaf.Title, "主张: ") || strings.HasPrefix(leaf.Title, "claim:") {
		t.Fatalf("evidence cell title must use localized column label: %q", leaf.Title)
	}
	if len([]rune(leaf.Title)) > 220 || !strings.HasSuffix(leaf.Title, "（共 4 条依据）") {
		t.Fatalf("evidence cell title must be concise with count suffix: %d %q", len([]rune(leaf.Title)), leaf.Title)
	}
	if strings.Contains(leaf.Title, "假设依据") || strings.Contains(leaf.Title, "[premise]") {
		t.Fatalf("evidence cell title kept low-signal unit or bracket kind: %q", leaf.Title)
	}
	if !reflect.DeepEqual(leaf.UnitIDs, wantUnitIDs) || !reflect.DeepEqual(leaf.AnchorIDs, wantAnchors) {
		t.Fatalf("mindmap node bindings must stay complete: units=%v anchors=%v", leaf.UnitIDs, leaf.AnchorIDs)
	}
}

func TestReadingProjectionCapsMindmapEdgesAt40(t *testing.T) {
	lib, eng := projectionTestEngine(t)
	doc := synthReadingDoc("book-proj-edges", "Edge Projection", "rev-1",
		synthSection{id: "s1", title: "Body", paragraphs: []string{"This body paragraph is long enough to be treated as real section content."}},
	)
	var units []readingUnit
	for i := 0; i < 12; i++ {
		id := fmt.Sprintf("u%02d", i)
		units = append(units, projectionTestUnit(doc, id, "s1", fmt.Sprintf("row-%02d", i), "claim", fmt.Sprintf("主张 %d", i), "a_"+id, "fact_grounded"))
	}
	priorities := []string{"supersedes", "supersedes", "refutes", "refutes", "resolves", "resolves", "qualifies", "qualifies", "supports", "supports"}
	var edges []model.EvidenceEdge
	count := 0
	for i := 0; i < len(units) && count < 50; i++ {
		for j := 0; j < len(units) && count < 50; j++ {
			if i == j {
				continue
			}
			rel := "cites"
			if count < len(priorities) {
				rel = priorities[count]
			}
			edges = append(edges, model.EvidenceEdge{
				ID: fmt.Sprintf("e%02d", count), BookID: doc.Book.BookID, RevisionID: "rev-1",
				FromID: units[i].Unit.ID, Relation: rel, ToID: units[j].Unit.ID,
				Evidence: []model.EvidenceBind{{AnchorID: "a_" + units[i].Unit.ID, BlockID: "blk-" + units[i].Unit.ID, Role: "primary", Required: true}},
				Status:   "active",
			})
			count++
		}
	}
	cls := model.BookClassification{PrimaryLens: string(model.LensExpository)}
	if _, _, _, err := eng.projectReadingViews(doc, units, edges, nil, cls, map[string]model.ReadingLens{}); err != nil {
		t.Fatal(err)
	}
	mm, err := LoadBookMindmap(lib, doc.Book.BookID, "rev-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(mm.Edges) != 40 {
		t.Fatalf("expected mindmap edges capped at 40, got %d", len(mm.Edges))
	}
	gotRelations := map[string]int{}
	for i, edge := range mm.Edges {
		gotRelations[edge.Relation]++
		if i > 0 && edgePriorityForTest(mm.Edges[i-1].Relation) > edgePriorityForTest(edge.Relation) {
			t.Fatalf("mindmap edges are not priority-ordered: %+v", mm.Edges[:min(12, len(mm.Edges))])
		}
	}
	for _, rel := range []string{"supersedes", "refutes", "resolves", "qualifies", "supports"} {
		if gotRelations[rel] != 2 {
			t.Fatalf("priority relation %q missing from capped edges: %v", rel, gotRelations)
		}
	}
	if gotRelations["cites"] != 30 {
		t.Fatalf("expected remaining cites edges after cap, got %v", gotRelations)
	}
}

func edgePriorityForTest(rel string) int {
	switch rel {
	case "supersedes":
		return 0
	case "refutes":
		return 1
	case "resolves":
		return 2
	case "qualifies":
		return 3
	case "supports":
		return 4
	default:
		return 5
	}
}

func TestReadingProjectionStructuralGroupBadgeAggregatesChildren(t *testing.T) {
	lib, eng := projectionTestEngine(t)
	doc := synthReadingDoc("book-proj-badge", "Badge Projection", "rev-1",
		synthSection{id: "s1", title: "Body", paragraphs: []string{"This body paragraph is long enough to be treated as real section content."}},
	)
	doc.Coverage = append(doc.Coverage, model.BlockCoverageEntry{
		BlockID: "unrelated-anomaly", SectionID: "s1", Stream: "body", Disposition: "parse_anomaly", Reason: "unrelated parse anomaly",
	})
	units := []readingUnit{
		projectionTestUnit(doc, "u_verified", "s1", "thesis", "claim", "核心主张有直接锚点", "a_verified", "fact_grounded"),
		projectionTestUnit(doc, "u_review", "s1", "thesis", "qualification", "限定条件缺乏直接锚点", "", "hypothesis"),
		projectionTestUnit(doc, "u_only_review", "s1", "draft", "claim", "草稿主张缺乏直接锚点", "", "hypothesis"),
	}
	cls := model.BookClassification{PrimaryLens: string(model.LensExpository)}
	if _, _, _, err := eng.projectReadingViews(doc, units, nil, nil, cls, map[string]model.ReadingLens{}); err != nil {
		t.Fatal(err)
	}
	mm, err := LoadBookMindmap(lib, doc.Book.BookID, "rev-1")
	if err != nil {
		t.Fatal(err)
	}
	rowGroups := map[string]model.MindmapNode{}
	leafByUnit := map[string]model.MindmapNode{}
	var root model.MindmapNode
	for _, node := range mm.Nodes {
		switch node.NodeKind {
		case "structural_group":
			if node.ParentID == "" {
				root = node
			} else if strings.HasPrefix(node.Title, "thesis（") || strings.HasPrefix(node.Title, "draft（") {
				rowGroups[strings.Split(node.Title, "（")[0]] = node
			}
		case "evidence_cell":
			if len(node.UnitIDs) == 1 {
				leafByUnit[node.UnitIDs[0]] = node
			}
		}
	}
	if leafByUnit["u_verified"].Display.Group != "verified_evidence" {
		t.Fatalf("verified child status altered: %+v", leafByUnit["u_verified"])
	}
	if leafByUnit["u_review"].Display.Group != "needs_review" || leafByUnit["u_only_review"].Display.Group != "needs_review" {
		t.Fatalf("review child status must be preserved faithfully: %+v %+v", leafByUnit["u_review"], leafByUnit["u_only_review"])
	}
	thesis := rowGroups["thesis"]
	if thesis.Display.Group != "verified_evidence" || thesis.Status.Anchor != model.AnchorActive {
		t.Fatalf("group with verified child must not be stamped needs_review: %+v", thesis)
	}
	draft := rowGroups["draft"]
	if draft.Display.Group != "needs_review" {
		t.Fatalf("group with zero verified children must stay needs_review: %+v", draft)
	}
	if root.Display.Group != "verified_evidence" {
		t.Fatalf("root group with verified descendant should be verified: %+v", root)
	}
}

func TestReadingRefreshViewWikiSlugs(t *testing.T) {
	lib, eng := projectionTestEngine(t)
	bookID, revID, hubSlug := "book-refresh-slugs", "rev-1", "book-refresh-slugs"
	doc := synthReadingDoc(bookID, "Refresh Slugs", revID,
		synthSection{id: "s1", title: "One", paragraphs: []string{"This first body paragraph is long enough to count as real content."}},
		synthSection{id: "s2", title: "Two", paragraphs: []string{"This second body paragraph is long enough to count as real content."}},
		synthSection{id: "s3", title: "Three", paragraphs: []string{"This third body paragraph is long enough to count as real content."}},
	)
	units := []readingUnit{
		projectionTestUnit(doc, "u1", "s1", "row-1", "claim", "第一行主张", "a_1", "fact_grounded"),
		projectionTestUnit(doc, "u2", "s2", "row-2", "claim", "第二行主张", "a_2", "fact_grounded"),
		projectionTestUnit(doc, "u3", "s3", "row-3", "claim", "第三行主张", "a_3", "fact_grounded"),
	}
	cls := model.BookClassification{PrimaryLens: string(model.LensExpository)}
	if _, _, _, err := eng.projectReadingViews(doc, units, nil, nil, cls, map[string]model.ReadingLens{}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(lib.WikiDir(), "sources"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lib.WikiDir(), "sources", hubSlug+".md"), []byte("---\n---\nhub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Re-project now that the hub exists: hub slug binds immediately.
	if _, _, _, err := eng.projectReadingViews(doc, units, nil, nil, cls, map[string]model.ReadingLens{}); err != nil {
		t.Fatal(err)
	}
	mm, err := LoadBookMindmap(lib, bookID, revID)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range mm.Nodes {
		switch node.NodeKind {
		case "evidence_cell":
			if node.WikiSlug != hubSlug {
				t.Fatalf("projection did not bind existing hub slug immediately: %+v", node)
			}
		case "structural_group":
			if node.WikiSlug != "" {
				t.Fatalf("structural group must not carry wiki_slug: %+v", node)
			}
		}
	}
	manifest := model.PagePartitionManifest{BookID: bookID, RevisionID: revID, Entries: []model.PagePartitionEntry{
		{PartitionID: "part-1", SubpageNum: 1, Slug: hubSlug + "_d1", Title: "row-1", SectionIDs: []string{"s1"}},
		{PartitionID: "part-2", SubpageNum: 2, Slug: hubSlug + "_d2", Title: "row-2", SectionIDs: []string{"s2"}},
	}}
	if err := writeJSONAtomic(filepath.Join(readingDir(lib, bookID, revID), "partitions.json"), manifest); err != nil {
		t.Fatal(err)
	}
	if err := RefreshReadingViewWikiSlugs(lib, bookID, revID, hubSlug, map[string]string{"s2": "_d2"}); err != nil {
		t.Fatal(err)
	}
	mm, err = LoadBookMindmap(lib, bookID, revID)
	if err != nil {
		t.Fatal(err)
	}
	cellSlug := map[string]string{}
	for _, node := range mm.Nodes {
		if node.NodeKind == "evidence_cell" && len(node.UnitIDs) == 1 {
			cellSlug[node.UnitIDs[0]] = node.WikiSlug
		}
		if node.NodeKind == "structural_group" && node.WikiSlug != "" {
			t.Fatalf("structural group got wiki_slug after refresh: %+v", node)
		}
	}
	if cellSlug["u1"] != hubSlug+"_d1" || cellSlug["u2"] != hubSlug+"_d2" || cellSlug["u3"] != hubSlug {
		t.Fatalf("unexpected refreshed mindmap slugs: %v", cellSlug)
	}
	mx, err := LoadBookMatrix(lib, bookID, revID)
	if err != nil {
		t.Fatal(err)
	}
	mxSlug := map[string]string{}
	for _, cell := range mx.Cells {
		if len(cell.UnitIDs) == 1 {
			mxSlug[cell.UnitIDs[0]] = cell.WikiSlug
		}
	}
	if mxSlug["u1"] != hubSlug+"_d1" || mxSlug["u2"] != hubSlug+"_d2" || mxSlug["u3"] != hubSlug {
		t.Fatalf("unexpected refreshed matrix slugs: %v", mxSlug)
	}
	// Without a published hub, unmatched cells must not fabricate a slug.
	if err := os.Remove(filepath.Join(lib.WikiDir(), "sources", hubSlug+".md")); err != nil {
		t.Fatal(err)
	}
	if err := RefreshReadingViewWikiSlugs(lib, bookID, revID, hubSlug, map[string]string{"s2": "_d2"}); err != nil {
		t.Fatal(err)
	}
	mm, err = LoadBookMindmap(lib, bookID, revID)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range mm.Nodes {
		if node.NodeKind == "evidence_cell" && slices.Contains(node.UnitIDs, "u3") && node.WikiSlug != "" {
			t.Fatalf("unmatched node got slug without published hub: %+v", node)
		}
	}
}
