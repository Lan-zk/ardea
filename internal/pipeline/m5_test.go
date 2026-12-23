package pipeline

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
)

type m5MockAPI struct {
	t          *testing.T
	deepCalls  atomic.Int32
	queryCalls atomic.Int32
}

func (m *m5MockAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Input    []string
		Messages []llm.Message
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.t.Error(err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	if strings.HasSuffix(r.URL.Path, "/embeddings") {
		var data []any
		for i := range req.Input {
			data = append(data, map[string]any{"index": i, "embedding": []float32{1, 0}})
		}
		_ = enc.Encode(map[string]any{"data": data, "usage": map[string]int{"prompt_tokens": 10}})
		return
	}
	if len(req.Messages) != 2 {
		m.t.Errorf("unexpected messages: %v", req.Messages)
		return
	}
	prompt, input := req.Messages[0].Content, req.Messages[1].Content
	var content string
	switch {
	case strings.Contains(prompt, "S1"):
		content = `{"summary":"Grace","mentions":[{"surface":"Grace","kind":"concept"}],"claims":[{"proposition":"Grace is a gift","proposer":"author","author_stance":"endorse","evidence_quote":"Grace is a gift."}]}`
	case strings.Contains(prompt, "S2"):
		content = `{"merges":[]}`
	case strings.Contains(prompt, "S3"):
		content = `{"title":"Grace","intro":"A gift."}`
	case strings.Contains(prompt, "S4"):
		var in struct {
			Sections []string
			Cards    []model.SectionCard
		}
		if err := json.Unmarshal([]byte(input), &in); err != nil || len(in.Sections) < 2 || len(in.Cards) == 0 || len(in.Cards[0].Claims) == 0 {
			m.t.Errorf("bad S4 input %s", input)
			return
		}
		id := in.Cards[0].Claims[0].AnchorID
		content = fmt.Sprintf("## %s\n\nGrace is a gift. [^%s]\n\n## %s\n\nGrace is a gift. [^%s]",
			in.Sections[0], id, in.Sections[1], id)
	case strings.Contains(prompt, "Lint Deep"):
		m.deepCalls.Add(1)
		if regexp.MustCompile(`a_[0-9a-f]{8,32}`).FindString(input) == "" {
			m.t.Errorf("deep lint input has no anchor: %s", input)
			return
		}
		content = `{"stance_inversion":true,"message":"作者实际反驳该观点","coverage_gaps":["缺少对立传统专论"]}`
	case strings.Contains(prompt, "Query") || strings.Contains(prompt, "Answer the reader's question"):
		m.queryCalls.Add(1)
		id := regexp.MustCompile(`a_[0-9a-f]{8,32}`).FindString(input)
		if id == "" {
			m.t.Errorf("query input has no anchor: %s", input)
			return
		}
		content = fmt.Sprintf("## 原典证据链（原文明示）\n\n{{quote:%s}} Grace is a gift. [^%s] [^a_fake-id] {{quote:a_FAKE-id}}", id, id)
	default:
		m.t.Errorf("unexpected prompt %s", prompt)
		return
	}
	_ = enc.Encode(map[string]any{
		"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		"usage":   map[string]int{"prompt_tokens": 100, "completion_tokens": 40},
	})
}

func m5Setup(t *testing.T) (*Engine, *m5MockAPI, string) {
	t.Helper()
	ctx := t.Context()
	api := &m5MockAPI{t: t}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	root := t.TempDir()
	_, err := library.Init(root)
	check(t, err)
	budget := llm.NewBudgetTracker(10)
	provider := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:        server.URL,
		Budget:         budget,
		EmbeddingModel: "text-embedding-3-small",
	})
	svc, err := service.Open(root, service.WithProvider(provider))
	check(t, err)
	t.Cleanup(func() { check(t, svc.Close()) })
	engine := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, provider, budget)

	path := filepath.Join(root, "grace.md")
	text := "# Chapter One\n\n虽然很多人质疑，但是 Grace is a gift. However, Grace remains a gift.\n"
	check(t, os.WriteFile(path, []byte(text), 0o644))
	_, err = svc.AddBook(ctx, path, service.AddOptions{Title: "Gift"})
	check(t, err)
	_, err = engine.RunBuild(ctx, BuildOptions{Concurrency: 1})
	check(t, err)

	pages, err := ListWikiPages(engine.Lib)
	check(t, err)
	anchorID := ""
	for _, p := range pages {
		if len(p.AnchorIDs) > 0 {
			anchorID = p.AnchorIDs[0]
			break
		}
	}
	if anchorID == "" {
		t.Fatal("build produced no anchor")
	}
	return engine, api, anchorID
}

func TestM5QuerySaveAndLintClean(t *testing.T) {
	ctx := t.Context()
	e, api, anchorID := m5Setup(t)
	res, err := e.Query(ctx, QueryOptions{
		Question:  "What is Grace?",
		Save:      true,
		SaveSlug:  "grace-synthesis",
		MaxWindow: 1,
	})
	check(t, err)
	if strings.Contains(res.Answer, "-id") || res.Question != "What is Grace?" || !strings.Contains(res.Answer, "Grace is a gift") || res.SpentUSD <= 0 {
		t.Fatalf("unexpected query result: %+v", res)
	}
	if !slices.Contains(res.CitedAnchorIDs, anchorID) || api.queryCalls.Load() == 0 {
		t.Fatalf("missing citation or query call: %+v", res)
	}
	if res.SavedSlug != "grace-synthesis" || res.SavedPath == "" {
		t.Fatalf("unexpected saved metadata: %+v", res)
	}
	page, err := ReadWikiPage(e.Lib, "grace-synthesis")
	check(t, err)
	if page.Frontmatter.PageType != "synthesis" || !strings.Contains(page.Body, "“Grace is a gift.”") {
		t.Fatalf("saved page: %+v", page)
	}
	if _, err := os.Stat(filepath.Join(e.Lib.WikiDir(), res.SavedPath)); err != nil {
		t.Fatalf("saved path %q: %v", res.SavedPath, err)
	}
	indexPage, err := ReadWikiPage(e.Lib, "index")
	check(t, err)
	if !strings.Contains(indexPage.RawMarkdown, "## 问答沉淀\n\n- [[grace-synthesis]]") {
		t.Fatalf("index missing saved link: %s", indexPage.RawMarkdown)
	}
	logPage, err := ReadWikiPage(e.Lib, "log")
	check(t, err)
	if !strings.Contains(logPage.Body, "[query]") {
		t.Fatalf("log missing query entry: %s", logPage.Body)
	}

	questionRes, err := e.Query(ctx, QueryOptions{
		Question: "Is Grace unconditional?",
		Save:     true,
		SaveSlug: "grace-question",
		PageType: "question",
	})
	check(t, err)
	if questionRes.SavedSlug != "grace-question" {
		t.Fatalf("question save: %+v", questionRes)
	}
	questionPage, err := ReadWikiPage(e.Lib, "grace-question")
	check(t, err)
	if questionPage.Frontmatter.PageType != "question" || !strings.HasPrefix(questionPage.RelPath, "questions/") {
		t.Fatalf("question page: %+v", questionPage)
	}

	report, err := e.Lint(ctx, LintOptions{Deep: false})
	check(t, err)
	if report.ErrorCount != 0 {
		t.Fatalf("saved page lint errors: %+v", report.Issues)
	}
	if report.PagesChecked == 0 || report.AnchorsChecked == 0 {
		t.Fatalf("unexpected lint report: %+v", report)
	}
}

func TestM5LintTamperedAnchorAndQuote(t *testing.T) {
	ctx := t.Context()
	e, _, anchorID := m5Setup(t)
	lines := []string{
		"---",
		"title: Tampered",
		"slug: tampered",
		"page_type: synthesis",
		"---",
		"",
		"## 原典证据链（原文明示）",
		"",
		"这是一个没有附带任何原文锚点的完整论断，应该触发未引用警告。",
		"",
		"可疑引用 [^a_deadbeef]",
		"",
		"有效引用 [^" + anchorID + "]",
		"",
		"[^" + anchorID + "]: 《Gift》(): \"被篡改的引文\"",
	}
	path := filepath.Join(e.Lib.WikiDir(), "syntheses", "tampered.md")
	check(t, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644))

	report, err := e.Lint(ctx, LintOptions{Deep: false})
	check(t, err)
	var missing, mismatch, uncited *LintIssue
	for i := range report.Issues {
		iss := &report.Issues[i]
		switch iss.Kind {
		case "missing_anchor":
			if iss.AnchorID == "a_deadbeef" {
				missing = iss
			}
		case "quote_mismatch":
			if iss.AnchorID == anchorID {
				mismatch = iss
			}
		case "uncited_claim":
			if iss.Line == 9 {
				uncited = iss
			}
		}
	}
	if missing == nil || missing.Severity != "error" || missing.File != "syntheses/tampered.md" || missing.Line != 11 {
		t.Fatalf("missing_anchor issue: %+v", missing)
	}
	if mismatch == nil || mismatch.Severity != "error" || mismatch.File != "syntheses/tampered.md" || mismatch.Line != 15 {
		t.Fatalf("quote_mismatch issue: %+v", mismatch)
	}
	if uncited == nil || uncited.Severity != "warning" || uncited.File != "syntheses/tampered.md" {
		t.Fatalf("uncited_claim issue: %+v", uncited)
	}
	if report.ErrorCount < 2 || report.WarningCount == 0 {
		t.Fatalf("lint counts: %+v", report)
	}
}

func TestM5LintDeepStanceInversion(t *testing.T) {
	ctx := t.Context()
	e, api, anchorID := m5Setup(t)
	report, err := e.Lint(ctx, LintOptions{Deep: true})
	check(t, err)
	if api.deepCalls.Load() == 0 {
		t.Fatal("deep lint did not call LLM")
	}
	found := false
	for _, iss := range report.Issues {
		if iss.Kind == "stance_inversion" && iss.Severity == "error" && iss.AnchorID == anchorID {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing stance_inversion issue: %+v", report.Issues)
	}
	if !slices.Contains(report.CoverageGaps, "缺少对立传统专论") {
		t.Fatalf("coverage gaps: %v", report.CoverageGaps)
	}
}
