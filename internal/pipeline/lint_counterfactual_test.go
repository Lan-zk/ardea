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
	"github.com/Lan-zk/ardea/internal/storage"
)

type stanceStore struct{ storage.MetaStore }

func (stanceStore) ListConcepts(context.Context) ([]model.Concept, error) { return nil, nil }
func (stanceStore) ListBooks(context.Context) ([]model.Book, error)       { return nil, nil }
func (stanceStore) GetAnchor(_ context.Context, id string) (*model.Anchor, error) {
	return &model.Anchor{AnchorID: id, BlockID: id, Exact: "X is true.", Status: model.AnchorActive}, nil
}
func (stanceStore) GetAttributionWindow(_ context.Context, id string, _ int) (*storage.AttributionWindow, error) {
	w := &storage.AttributionWindow{Target: model.Block{RawText: "X is true."}}
	if id == "a_12345678" {
		w.After = []model.Block{{RawText: "However, I refute this claim."}}
	}
	return w, nil
}

func TestCounterfactualAudit(t *testing.T) {
	for _, cfg := range []struct{ audit, strong, want string }{{"audit", "strong", "audit"}, {"", "strong", "strong"}, {"", "", "fast"}} {
		t.Run(cfg.want, func(t *testing.T) {
			lib := &library.Library{Root: t.TempDir()}
			lib.Config.LLM.AuditModel = cfg.audit
			lib.Config.LLM.StrongModel = cfg.strong
			lib.Config.LLM.FastModel = "fast"
			check(t, os.MkdirAll(lib.WikiDir(), 0755))
			body := "# Claim\n\nThe author endorses X. [^a_12345678]\nThe author refutes X. [^a_12345678]\nX is true. [^a_87654321]\n\n[^a_12345678]: However"
			check(t, os.WriteFile(filepath.Join(lib.WikiDir(), "claim.md"), []byte(body), 0644))
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var req struct {
					Model    string
					Messages []llm.Message
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 {
					t.Errorf("invalid request %+v %v", req, err)
					return
				}
				input := req.Messages[1].Content
				if req.Model != cfg.want || !strings.Contains(req.Messages[0].Content, "only reported") || !strings.Contains(input, "I refute this claim.") {
					t.Errorf("unexpected request %+v", req)
				}
				content := `{"stance_inversion":false}`
				if strings.Contains(input, "endorses") {
					content = `{"stance_inversion":true,"message":"refute, not endorse"}`
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
			}))
			defer srv.Close()
			e := &Engine{Lib: lib, Meta: stanceStore{}, Provider: llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: srv.URL})}
			_, err := e.Lint(t.Context(), LintOptions{})
			check(t, err)
			if calls.Load() != 0 {
				t.Fatal("audit was not requested")
			}
			report, err := e.Lint(t.Context(), LintOptions{Counterfactual: true})
			check(t, err)
			if calls.Load() != 2 || report.ErrorCount != 1 || len(report.Issues) != 1 {
				t.Fatalf("calls=%d report=%+v", calls.Load(), report)
			}
			want := LintIssue{Severity: "error", Kind: "stance_inversion", File: "claim.md", Line: 3, AnchorID: "a_12345678", Message: "refute, not endorse"}
			if report.Issues[0] != want {
				t.Fatal(report.Issues)
			}
		})
	}
}
