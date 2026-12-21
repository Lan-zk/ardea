package pipeline

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
)

func TestStructuredOffline(t *testing.T) {
	long := strings.Repeat("完整段落", 60)
	opts := StructuredOutputOptions{Kind: "ppt", Question: "题", Answer: "# 一\n" + long + "[^a_one]\n\n## 二\n下一段[^a_two]", CitedAnchorIDs: []string{"a_one", "a_two"}}
	for _, e := range []*Engine{{}, {Provider: &taxAIProv{chatJSONFn: func(llm.ChatRequest) (string, error) { return "", errors.New("offline") }}}} {
		doc, err := e.GenerateStructuredOutput(t.Context(), opts)
		if err != nil || len(doc.Slides) != 2 || !strings.Contains(doc.Slides[0].Bullets[0], long) || !slices.Equal(doc.Slides[1].Cites, []string{"a_two"}) {
			t.Fatalf("%+v %v", doc, err)
		}
	}
}

func TestStructuredModel(t *testing.T) {
	for kind, body := range map[string]string{
		"ppt":     `"slides":[{"title":"A","bullets":["A"],"cites":["a_ok","a_bad"]},{"title":"B","bullets":["B"],"cites":["a_bad"]}]`,
		"outline": `"rows":[{"section":"S","claim":"C","support":"E","cites":["a_ok","a_bad"]}]`,
		"md":      `"markdown":"综述[^a_ok][^a_bad]"`} {
		p := &taxAIProv{chatJSONFn: func(req llm.ChatRequest) (string, error) {
			if req.JSONSchema == nil || req.Model != "strong" {
				t.Fatal(req)
			}
			return `{"title":"T","summary":"S","cites":["a_ok","a_bad"],` + body + "}", nil
		}}
		e := Engine{Provider: p}
		doc, err := e.GenerateStructuredOutput(t.Context(), StructuredOutputOptions{Answer: "answer", Kind: kind, CitedAnchorIDs: []string{"a_ok"}, Model: "strong"})
		if err != nil || doc.Title != "T" || !slices.Equal(doc.Cites, []string{"a_ok"}) {
			t.Fatalf("%+v %v", doc, err)
		}
		switch kind {
		case "ppt":
			if !slices.Equal(doc.Slides[0].Cites, doc.Cites) || len(doc.Slides[1].Cites) != 0 {
				t.Fatal(doc)
			}
		case "outline":
			if doc.Rows[0].Source != "a_ok" {
				t.Fatal(doc)
			}
		case "md":
			if doc.Markdown != "综述[^a_ok]" {
				t.Fatal(doc)
			}
		}
	}
}

type outputMeta struct{ storage.MetaStore }

func (outputMeta) GetAnchor(_ context.Context, id string) (*model.Anchor, error) {
	if id == "missing" {
		return nil, sql.ErrNoRows
	}
	if id == "failure" {
		return nil, errors.New("store unavailable")
	}
	return &model.Anchor{AnchorID: id, BookID: id, Status: model.AnchorStatus(id), Exact: "原文", PageLabel: "ii"}, nil
}
func (outputMeta) GetBook(_ context.Context, id string) (*model.Book, error) {
	if id == "source_removed" {
		return nil, sql.ErrNoRows
	}
	return &model.Book{BookID: id}, nil
}
func TestVerifyOutputCitations(t *testing.T) {
	ids := []string{"active", "needs_review", "orphaned", "source_removed", "missing"}
	doc := workspace.OutputDoc{ID: "out", Cites: ids[:1], Slides: []workspace.OutputSlide{{Cites: ids}}}
	r, err := VerifyOutputCitations(t.Context(), outputMeta{}, doc)
	if err != nil || r.Valid || len(r.Items) != 5 || r.Items[0].Exact != "原文" || r.Items[0].PageLabel != "ii" {
		t.Fatalf("%+v %v", r, err)
	}
	for i, item := range r.Items {
		if item.Status != ids[i] {
			t.Fatal(item)
		}
	}
	doc.Cites = []string{"failure"}
	if _, err := VerifyOutputCitations(t.Context(), outputMeta{}, doc); err == nil {
		t.Fatal("ignored storage error")
	}
}

func TestOutputBookScopeAndCancellation(t *testing.T) {
	opts := StructuredOutputOptions{Kind: "outline", Answer: "第一段\n\n第二段", BookIDs: []string{"active"}, CitedAnchorIDs: []string{"active", "orphaned"}}
	e := Engine{Meta: outputMeta{}}
	doc, err := e.GenerateStructuredOutput(t.Context(), opts)
	if err != nil || !slices.Equal(doc.Cites, opts.BookIDs) || len(doc.Rows) != 2 || doc.Rows[0].Source != "active" {
		t.Fatalf("%+v %v", doc, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := e.GenerateStructuredOutput(ctx, opts); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
