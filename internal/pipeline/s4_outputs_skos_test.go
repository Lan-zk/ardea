package pipeline

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/workspace"
)

func TestS4OutputsSelectedEvidenceTopicPathAndSKOSQuery(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if _, err := library.Init(root); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// 1. topic.toml includes LibGuide reading path section.
	topicSchema, ok := svc.Lib.PageTypes["topic"]
	if !ok || !slices.Contains(topicSchema.Sections, "推荐阅读路径（入门→进阶）") {
		t.Fatalf("expected topic.toml to include 推荐阅读路径（入门→进阶）, got %+v", topicSchema.Sections)
	}

	// 2. Add a book for SelectedEvidence + SKOS 1-hop narrower Query test.
	mdPath := filepath.Join(t.TempDir(), "s4.md")
	if err := os.WriteFile(mdPath, []byte("# 恩典论\n\n前定论探讨神圣预定与自由意志的关系。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	addRes, err := svc.AddBook(ctx, mdPath, service.AddOptions{Title: "恩典与自由"})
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
	var targetBlk model.Block
	for _, b := range blks {
		if b.Kind != model.BlockHeading {
			targetBlk = b
			break
		}
	}

	// 3. GenerateStructuredOutput with SelectedEvidence (offline + VerifyOutputCitations).
	qref := workspace.QueryRef{
		QRefID:     "qref_s4out",
		BookID:     addRes.BookID,
		RevisionID: bk.ActiveRevID,
		BlockID:    targetBlk.BlockID,
		RawStart:   0,
		RawEnd:     len(targetBlk.RawText),
		Exact:      targetBlk.RawText,
	}
	engOffline := NewEngine(svc.Lib, svc.Meta, svc.Lexical, nil, nil)
	doc, err := engOffline.GenerateStructuredOutput(ctx, StructuredOutputOptions{
		Question:         "前定论核心",
		Kind:             "outline",
		SelectedEvidence: []workspace.QueryRef{qref},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.QueryRefs) != 1 || doc.QueryRefs[0].QRefID != "qref_s4out" || len(doc.Rows) == 0 {
		t.Fatalf("unexpected pinboard outline output: %+v", doc)
	}
	rep, err := VerifyOutputCitations(ctx, svc.Meta, *doc)
	if err != nil || !rep.Valid || len(rep.Items) != 1 || rep.Items[0].Status != "active" {
		t.Fatalf("expected valid active QueryRef verification, got %+v (err=%v)", rep, err)
	}
	badDoc := *doc
	badDoc.QueryRefs = []workspace.QueryRef{{
		QRefID: "qref_s4out", BookID: addRes.BookID, RevisionID: bk.ActiveRevID,
		BlockID: targetBlk.BlockID, RawStart: 0, RawEnd: len(targetBlk.RawText), Exact: "篡改原文",
	}}
	badRep, err := VerifyOutputCitations(ctx, svc.Meta, badDoc)
	if err != nil || badRep.Valid || badRep.Items[0].Status != "needs_review" {
		t.Fatalf("expected needs_review on modified QueryRef, got %+v (err=%v)", badRep, err)
	}

	// 4. SKOS 1-hop narrower expansion in Query (ignores ai_suggested and 2-hop).
	if err := svc.SaveConceptRelations(ctx, []model.ConceptRelation{
		{Subject: "恩典论", Narrower: []string{"前定论"}, Source: model.TagSourceHuman},
		{Subject: "前定论", Narrower: []string{"二跳禁扩"}, Source: model.TagSourceHuman},
		{Subject: "恩典论", Narrower: []string{"AI未确认词"}, Source: model.TagSourceAISuggested},
	}); err != nil {
		t.Fatal(err)
	}
	var seenPrompt string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if len(req.Messages) > 0 && strings.Contains(req.Messages[0].Content, "Extract 3-6 concise domain") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{"message": map[string]any{"content": `{"terms":[]}`}}},
			})
			return
		}
		seenPrompt = req.Messages[len(req.Messages)-1].Content
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": "ok"}}},
		})
	}))
	defer srv.Close()

	engLLM := NewEngine(svc.Lib, svc.Meta, svc.Lexical, &llm.CompositeProvider{
		Chat: llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: srv.URL}),
	}, nil)
	if _, err := engLLM.Query(ctx, QueryOptions{Question: "恩典论"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seenPrompt, "前定论探讨神圣预定与自由意志的关系") {
		t.Fatalf("expected 1-hop human narrower term to recall block, got prompt: %s", seenPrompt)
	}
	extra := model.ExpandNarrowerTerms(svc.Lib.Taxonomy.Relations, "恩典论", 8)
	if !slices.Equal(extra, []string{"前定论"}) {
		t.Fatalf("expected only 1-hop human narrower [前定论], got %+v", extra)
	}
}
