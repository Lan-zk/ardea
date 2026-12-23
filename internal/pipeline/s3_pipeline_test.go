package pipeline

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/workspace"
)

func TestAssignTopicIDsJaccardStability(t *testing.T) {
	prior := []TopicCluster{
		{TopicID: "t_prior1", ConceptIDs: []string{"c1", "c2", "c3", "c4"}},
		{TopicID: "t_tie1", ConceptIDs: []string{"x1", "x2"}},
		{TopicID: "t_tie2", ConceptIDs: []string{"x1", "x2"}},
	}
	groups := [][]string{
		{"c1", "c2", "c3", "c5"}, // Jaccard = 3/5 = 0.6 -> keeps t_prior1
		{"x1", "x2"},             // tied best -> new ID
		{"z1", "z2"},             // < 0.6 -> new ID
	}
	got := assignTopicIDs(groups, prior)
	if got[0] != "t_prior1" {
		t.Fatalf("expected Jaccard=0.6 to reuse t_prior1, got %q", got[0])
	}
	if got[1] == "t_tie1" || got[1] == "t_tie2" || got[1] == "" {
		t.Fatalf("expected tied group to mint fresh TopicID, got %q", got[1])
	}
	if got[2] == "t_prior1" || got[2] == "" {
		t.Fatalf("expected low-overlap group to mint fresh TopicID, got %q", got[2])
	}
}

func TestS3SelectedEvidenceAndEphemeralQRef(t *testing.T) {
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

	mdPath := filepath.Join(t.TempDir(), "gift.md")
	if err := os.WriteFile(mdPath, []byte("# 第一章\n\n礼物是无偿的，不可等价交换。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	addRes, err := svc.AddBook(ctx, mdPath, service.AddOptions{Title: "礼物论"})
	if err != nil {
		t.Fatal(err)
	}
	bk, err := svc.Meta.GetBook(ctx, addRes.BookID)
	if err != nil {
		t.Fatal(err)
	}
	secs, err := svc.Meta.ListSections(ctx, addRes.BookID, bk.ActiveRevID)
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections: %v (%d)", err, len(secs))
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

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		promptText := req.Messages[len(req.Messages)-1].Content
		calls.Add(1)

		var answer string
		if strings.Contains(promptText, "Selected Evidence Only") {
			// Cite the provided qref AND inject an unauthorized a_bad12345 to verify quarantine.
			answer = "根据所选证据，礼物不可等价交换 [^qref_sel01]。\n未授权句 [^a_bad12345]。"
		} else {
			// Extract minted qref_ ID from promptText.
			idx := strings.Index(promptText, "[^qref_")
			qref := "qref_missing"
			if idx >= 0 {
				rest := promptText[idx+2:]
				if end := strings.Index(rest, "]"); end > 0 {
					qref = rest[:end]
				}
			}
			answer = "召回原文说明礼物是无偿的 [^" + qref + "]。"
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": answer}}},
		})
	}))
	defer srv.Close()

	svc.Lib.Config.Embedding.Provider = "local"
	provider := &llm.CompositeProvider{
		UseLocal: true,
		Local:    llm.NewLocalEmbedder(512),
		Chat:     llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: srv.URL}),
	}
	eng := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, provider, nil)

	// 1. SelectedEvidence mode: verbatim verify + quarantine unauthorized a_* + zero full recall.
	selRes, err := eng.Query(ctx, QueryOptions{
		Question: "礼物是否可交换？",
		SelectedEvidence: []workspace.QueryRef{{
			QRefID:     "qref_sel01",
			BookID:     addRes.BookID,
			RevisionID: bk.ActiveRevID,
			BlockID:    targetBlk.BlockID,
			RawStart:   0,
			RawEnd:     len(targetBlk.RawText),
			Exact:      targetBlk.RawText,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(selRes.QueryRefs) != 1 || selRes.QueryRefs[0].QRefID != "qref_sel01" {
		t.Fatalf("expected 1 cited QueryRef, got %+v", selRes.QueryRefs)
	}
	if !strings.Contains(selRes.Answer, quarantineMarker) || strings.Contains(selRes.Answer, "a_bad12345") {
		t.Fatalf("expected unauthorized anchor quarantined, got %s", selRes.Answer)
	}

	// 2. Normal Query on block with no S1 anchors mints ephemeral qref_* without writing build/anchors/.
	normRes, err := eng.Query(ctx, QueryOptions{Question: "礼物无偿吗？"})
	if err != nil {
		t.Fatal(err)
	}
	if len(normRes.QueryRefs) != 1 || !strings.HasPrefix(normRes.QueryRefs[0].QRefID, "qref_") {
		t.Fatalf("expected ephemeral qref_* minted, got %+v", normRes.QueryRefs)
	}
	if _, err := os.Stat(filepath.Join(svc.Lib.Root, "build", "anchors", addRes.BookID+".jsonl")); !os.IsNotExist(err) {
		t.Fatalf("expected ordinary Query not to write build/anchors/, err=%v", err)
	}
	anchorsInDB, err := svc.Meta.ListAnchorsByBook(ctx, addRes.BookID)
	if err != nil {
		t.Fatal(err)
	}
	if len(anchorsInDB) != 0 {
		t.Fatalf("expected 0 SQLite anchors after ordinary Query, got %+v", anchorsInDB)
	}
	_ = calls.Load()
}

func TestS3QuerySelectedEvidencePartialInvalidation(t *testing.T) {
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

	mdPath := filepath.Join(t.TempDir(), "gift.md")
	if err := os.WriteFile(mdPath, []byte("# 第一章\n\n礼物是无偿的，不可等价交换。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	addRes, err := svc.AddBook(ctx, mdPath, service.AddOptions{Title: "礼物论"})
	if err != nil {
		t.Fatal(err)
	}
	bk, err := svc.Meta.GetBook(ctx, addRes.BookID)
	if err != nil {
		t.Fatal(err)
	}
	secs, err := svc.Meta.ListSections(ctx, addRes.BookID, bk.ActiveRevID)
	if err != nil || len(secs) == 0 {
		t.Fatalf("ListSections: %v (%d)", err, len(secs))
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

	var seenUser string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		seenUser = req.Messages[len(req.Messages)-1].Content
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": "根据选文 [^qref_sel01]。"}}},
		})
	}))
	defer srv.Close()

	svc.Lib.Config.Embedding.Provider = "local"
	provider := &llm.CompositeProvider{
		UseLocal: true,
		Local:    llm.NewLocalEmbedder(512),
		Chat:     llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: srv.URL}),
	}
	eng := NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, provider, nil)
	_, err = eng.Query(ctx, QueryOptions{
		Question: "礼物是否可交换？",
		SelectedEvidence: []workspace.QueryRef{
			{
				QRefID:     "qref_sel01",
				BookID:     addRes.BookID,
				RevisionID: bk.ActiveRevID,
				BlockID:    targetBlk.BlockID,
				RawStart:   0,
				RawEnd:     len(targetBlk.RawText),
				Exact:      targetBlk.RawText,
			},
			{
				QRefID:     "qref_stale02",
				BookID:     addRes.BookID,
				RevisionID: bk.ActiveRevID,
				BlockID:    targetBlk.BlockID,
				RawStart:   0,
				RawEnd:     6,
				Exact:      "伪造",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seenUser, "Verified selected excerpts available: 1/2") || !strings.Contains(seenUser, SelectedEvidenceConstraint) {
		t.Fatalf("expected partial availability 1/2 and shared constraint, got:\n%s", seenUser)
	}
}
