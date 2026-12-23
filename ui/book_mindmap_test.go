package ui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	vapp "github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

type stubMindmapProvider struct{}

func (stubMindmapProvider) ChatText(context.Context, llm.ChatRequest) (*llm.ChatResponse, error) {
	return &llm.ChatResponse{Content: `{"summary":"摘要","mentions":[],"claims":[]}`, Model: "stub"}, nil
}
func (stubMindmapProvider) ChatJSON(ctx context.Context, req llm.ChatRequest, target any) (*llm.ChatResponse, error) {
	raw := `{"summary":"摘要","mentions":[],"claims":[]}`
	if err := json.Unmarshal([]byte(raw), target); err != nil {
		return nil, err
	}
	return &llm.ChatResponse{Content: raw, Model: "stub"}, nil
}
func (stubMindmapProvider) Embed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = []float32{1, 0}
	}
	return out, nil
}
func (stubMindmapProvider) EstimateCost(string, int, int) float64 { return 0 }

func TestBookMindmapViewAndErrorClassification(t *testing.T) {
	libDir := t.TempDir()
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(libDir)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "novel.md")
	if err := os.WriteFile(src, []byte("# 第一幕 启程\n\n他决定离开港口。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := svc.AddBook(context.Background(), src, service.AddOptions{Title: "远航"})
	if err != nil {
		t.Fatal(err)
	}
	readDir := filepath.Join(libDir, "build", "reading", res.BookID, res.RevisionID)
	if err := os.MkdirAll(readDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mm := model.BookMindmap{
		BookID: res.BookID, RevisionID: res.RevisionID, Title: "远航", Lens: model.LensFiction,
		Nodes: []model.MindmapNode{{
			ID: "n1", Title: "启程", NodeKind: "content",
			Display: model.ReaderDisplayBadge{Group: "verified_evidence", Label: "可核验依据"},
		}},
	}
	mx := model.BookMatrix{
		BookID: res.BookID, RevisionID: res.RevisionID, Title: "远航", Lens: model.LensFiction,
		Rows: []string{"主角"}, Columns: []string{"第一幕"},
		Cells: []model.MatrixCell{{
			RowKey: "主角", ColKey: "第一幕", Text: "离港",
			Display: model.ReaderDisplayBadge{Group: "unexamined_or_lexical_only", Label: "尚未深读 / 仅词法"},
		}},
	}
	mmRaw, _ := json.Marshal(mm)
	mxRaw, _ := json.Marshal(mx)
	_ = os.WriteFile(filepath.Join(readDir, "mindmap.json"), mmRaw, 0o644)
	_ = os.WriteFile(filepath.Join(readDir, "matrix.json"), mxRaw, 0o644)

	app := NewApp(svc, pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, svc.Provider, svc.Budget))
	defer app.Close()

	app.openBookMindmap(res.BookID)
	if app.m.active != "book_mindmap" || app.m.bookMindmap.Mindmap == nil || app.m.bookMindmap.Matrix == nil {
		t.Fatalf("expected book_mindmap loaded, active=%q mm=%v mx=%v", app.m.active, app.m.bookMindmap.Mindmap, app.m.bookMindmap.Matrix)
	}
	app.exportBookMindmap("canvas")
	if !strings.HasSuffix(app.m.lastExportPath, ".canvas") {
		t.Fatalf("expected canvas export path, got %q", app.m.lastExportPath)
	}
	if _, err := os.Stat(app.m.lastExportPath); err != nil {
		t.Fatalf("expected exported canvas file: %v", err)
	}

	// Verify 3-way friendlyVectorError distinction
	if msg := friendlyVectorError(service.ErrReplayMissingShards); !strings.Contains(msg, "reembed") && !strings.Contains(msg, "补") {
		t.Fatalf("expected reembed hint for missing shards, got %q", msg)
	}
	if msg := friendlyVectorError(service.ErrMissingEmbedInputs); !strings.Contains(msg, "build") && !strings.Contains(msg, "重编") {
		t.Fatalf("expected build hint for missing embed inputs, got %q", msg)
	}

	// Verify exportBookMindmap rejects path-traversal book IDs.
	app.m.lastExportPath = ""
	app.m.bookMindmap.BookID = "../escape"
	app.exportBookMindmap("canvas")
	if app.m.lastExportPath != "" {
		t.Fatalf("expected traversal export rejected, got %q", app.m.lastExportPath)
	}
	if _, err := os.Stat(filepath.Join(libDir, "outputs", "escape.canvas")); !os.IsNotExist(err) {
		t.Fatalf("traversal export wrote outside outputs/mindmaps: %v", err)
	}

	// Verify malformed cyclic mindmap renders without infinite recursion or panic.
	app.m.bookMindmap.BookID = res.BookID
	app.m.bookMindmap.Mindmap = &model.BookMindmap{
		BookID: res.BookID, RevisionID: res.RevisionID, Title: "循环测试", Lens: model.LensFiction,
		Nodes: []model.MindmapNode{
			{ID: "n1", ParentID: "n2", Title: "节点一", NodeKind: "content"},
			{ID: "n2", ParentID: "n1", Title: "节点二", NodeKind: "content"},
		},
	}
	d, err := vapp.NewDriver(app.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatal(err)
	}
	repaint(t, app, d)
}

func TestMindmapDeepBuildScopesToSingleBook(t *testing.T) {
	t.Setenv("ARDEA_ALLOW_LOCAL_EMBED", "1")
	libDir := t.TempDir()
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	add := func(name, body string) string {
		p := filepath.Join(t.TempDir(), name+".md")
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := svc.AddBook(context.Background(), p, service.AddOptions{Title: name})
		if err != nil {
			t.Fatal(err)
		}
		return r.BookID
	}
	book1 := add("book-one", "# 第一章\n\n第一本书正文。\n")
	book2 := add("book-two", "# 第一章\n\n第二本书正文。\n")

	svc.Lib.Config.LLM.Provider = "openai"
	svc.Lib.Config.LLM.FastModel = "m"
	svc.Lib.Config.LLM.StrongModel = "m"
	svc.Lib.Config.Embedding.Model = "e"

	var mu sync.Mutex
	var gotBooks []string
	doneCh := make(chan struct{}, 1)
	eng := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, stubMindmapProvider{}, svc.Budget)
	eng.DeepReadingHook = func(_ context.Context, docs []*model.CanonicalDocument) error {
		mu.Lock()
		for _, doc := range docs {
			gotBooks = append(gotBooks, doc.Book.BookID)
		}
		mu.Unlock()
		select {
		case doneCh <- struct{}{}:
		default:
		}
		return nil
	}

	uiApp := NewApp(svc, eng)
	defer uiApp.Close()
	uiApp.m.onboarding.HasModels = true

	uiApp.triggerBookDeepBuild(book1)
	select {
	case <-doneCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for single-book deep build hook")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gotBooks) != 1 || gotBooks[0] != book1 {
		t.Fatalf("expected deep build scoped strictly to [%s], got %v (book2=%s)", book1, gotBooks, book2)
	}
}
