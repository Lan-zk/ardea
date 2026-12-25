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

func TestBookWorkbenchMindmapLensSyntopicalAndImpact(t *testing.T) {
	libDir := t.TempDir()
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(libDir)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "novel.md")
	if err := os.WriteFile(src, []byte("# 第一幕 启程\n\n他决定离开港口，追寻自由。\n"), 0o644); err != nil {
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
	xray := model.BookXRay{
		BookID: res.BookID, RevisionID: res.RevisionID,
		SuggestedPrimaryLens: model.LensExpository,
		Outline:              []string{"第一幕 启程"},
		Questions:            []string{"主角为何离开港口？"},
		Hypotheses:           []string{"待验证假设：本书实际是游记随笔"},
	}
	mm := model.BookMindmap{
		BookID: res.BookID, RevisionID: res.RevisionID, Title: "远航", Lens: model.LensFiction,
		Nodes: []model.MindmapNode{{
			ID: "n1", Title: "启程", NodeKind: "evidence_cell",
			Display: model.ReaderDisplayBadge{Group: "verified_evidence", Label: "可核验依据"},
		}},
	}
	mx := model.BookMatrix{
		BookID: res.BookID, RevisionID: res.RevisionID, Title: "远航", Lens: model.LensFiction,
		Rows: []string{"主角为何离开港口？"}, Columns: []string{"第一幕"},
		Cells: []model.MatrixCell{{
			RowKey: "主角为何离开港口？", ColKey: "第一幕", Text: "离港",
			Display: model.ReaderDisplayBadge{Group: "unexamined_or_lexical_only", Label: "尚未深读 / 仅词法"},
		}},
	}
	xrayRaw, _ := json.Marshal(xray)
	mmRaw, _ := json.Marshal(mm)
	mxRaw, _ := json.Marshal(mx)
	_ = os.WriteFile(filepath.Join(readDir, "xray.json"), xrayRaw, 0o644)
	_ = os.WriteFile(filepath.Join(readDir, "mindmap.json"), mmRaw, 0o644)
	_ = os.WriteFile(filepath.Join(readDir, "matrix.json"), mxRaw, 0o644)

	a := NewApp(svc, pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, svc.Provider, svc.Budget))
	defer a.Close()
	a.refreshAll()

	// openBookMindmap routes into unified Book Workbench ("reader" + BookSubView="structure"), no orphan tab.
	a.openBookMindmap(res.BookID)
	if a.m.active != "reader" || a.m.reader.BookSubView != "structure" || a.m.reader.Mindmap == nil || a.m.reader.Mindmap.Mindmap == nil || a.m.reader.Mindmap.Matrix == nil {
		t.Fatalf("expected unified book workbench structure view, active=%q sub=%q mm=%v", a.m.active, a.m.reader.BookSubView, a.m.reader.Mindmap)
	}
	for _, tab := range a.m.openTabs {
		if tab == "book_mindmap" {
			t.Fatalf("unexpected orphan book_mindmap top-level tab in %v", a.m.openTabs)
		}
	}

	// Canvas export works and rejects path traversal book IDs.
	a.exportBookMindmap("canvas")
	if !strings.HasSuffix(a.m.lastExportPath, ".canvas") {
		t.Fatalf("expected canvas export path, got %q", a.m.lastExportPath)
	}
	if _, err := os.Stat(a.m.lastExportPath); err != nil {
		t.Fatalf("expected exported canvas file: %v", err)
	}
	a.m.lastExportPath = ""
	a.m.bookMindmap.BookID = "../escape"
	a.exportBookMindmap("canvas")
	if a.m.lastExportPath != "" {
		t.Fatalf("expected traversal export rejected, got %q", a.m.lastExportPath)
	}
	if _, err := os.Stat(filepath.Join(libDir, "outputs", "escape.canvas")); !os.IsNotExist(err) {
		t.Fatalf("traversal export wrote outside outputs/mindmaps: %v", err)
	}

	// Reading Lens suggestion loaded and persisted via saveBookLens.
	a.selectLibraryBook(res.BookID)
	if a.m.library.ClassSuggestedLens != model.LensExpository {
		t.Fatalf("expected X-Ray suggested lens expository, got %q", a.m.library.ClassSuggestedLens)
	}
	a.saveBookLens(res.BookID, model.LensExpository, []string{model.LensHistory})
	reloaded, err := library.LoadCurationBooks(filepath.Join(libDir, "curation"))
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Books[res.BookID].PrimaryLens != model.LensExpository || len(reloaded.Books[res.BookID].SecondaryLenses) != 1 {
		t.Fatalf("lens not persisted: %+v", reloaded.Books[res.BookID])
	}

	// Verify 3-way friendlyVectorError distinction.
	if msg := friendlyVectorError(service.ErrReplayMissingShards); !strings.Contains(msg, "reembed") && !strings.Contains(msg, "补") {
		t.Fatalf("expected reembed hint for missing shards, got %q", msg)
	}
	if msg := friendlyVectorError(service.ErrMissingEmbedInputs); !strings.Contains(msg, "build") && !strings.Contains(msg, "重编") {
		t.Fatalf("expected build hint for missing embed inputs, got %q", msg)
	}

	// Verify cyclic mindmap + degraded structure + notes sub-view + background build bar render cleanly.
	a.m.bookMindmap.BookID = res.BookID
	cyclicMM := &model.BookMindmap{
		BookID: res.BookID, RevisionID: res.RevisionID, Title: "循环测试", Lens: model.LensFiction,
		Nodes: []model.MindmapNode{
			{ID: "n1", ParentID: "n2", Title: "节点一", NodeKind: "evidence_cell"},
			{ID: "n2", ParentID: "n1", Title: "节点二", NodeKind: "evidence_cell"},
		},
	}
	a.m.reader.Mindmap.Mindmap = cyclicMM
	a.m.reader.Mindmap.SelectedNodeID = "n1"
	a.m.health.Building = true
	a.m.health.BuildModeActive = "deep"
	a.m.health.BuildBookLabel = "远航"
	a.m.health.BuildStage = "深读 Pass 2A (1/3)"
	a.m.health.BuildProgress = 0.33
	d, err := vapp.NewDriver(a.Config(), &gfx.Canvas{})
	if err != nil {
		t.Fatal(err)
	}
	for _, layout := range []string{"balanced", "right", "down"} {
		a.m.reader.Mindmap.LayoutMode = layout
		a.m.reader.Mindmap.CrossEdgeMode = "all"
		repaint(t, a, d)
	}
	a.m.reader.Mindmap.InspectorCollapsed = true
	a.m.reader.Mindmap.CrossEdgeMode = "off"
	repaint(t, a, d)
	a.m.reader.Mindmap.InspectorCollapsed = false
	a.m.reader.Mindmap.SubMode = "matrix"
	a.m.reader.Mindmap.SelectedCellKey = "主角为何离开港口？\x00第一幕"
	repaint(t, a, d)
	// Degraded mode without mindmap/matrix renders X-Ray & fallback chapters cleanly.
	a.m.reader.Mindmap.Mindmap = nil
	a.m.reader.Mindmap.Matrix = nil
	a.m.reader.Mindmap.SubMode = "mindmap"
	repaint(t, a, d)
	// Notes sub-view empty state renders cleanly.
	a.m.reader.BookSubView = "notes"
	repaint(t, a, d)
	a.m.health.Building = false

	// Health impact preview loads cleanly.
	a.loadBookImpact(res.BookID)
	if a.m.health.ActiveImpact == nil || a.m.health.ActiveImpact.BookID != res.BookID {
		t.Fatalf("expected ActiveImpact populated for %s, got %+v", res.BookID, a.m.health.ActiveImpact)
	}

	// Thread syntopical mode populates structured matrix on assistant message.
	a.startNewThread()
	a.sendThreadQueryAsync("自由", "syntopical", "", "")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		repaint(t, a, d)
		if !a.m.thread.Busy && len(a.m.thread.Messages) >= 2 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(a.m.thread.Messages) < 2 {
		t.Fatalf("expected syntopical assistant reply, got %d messages", len(a.m.thread.Messages))
	}
	asst := a.m.thread.Messages[len(a.m.thread.Messages)-1]
	if a.m.thread.SyntopicalByMsg[asst.ID] == nil {
		t.Fatalf("expected SyntopicalByMsg entry for msg %s, got text=%q", asst.ID, asst.Text)
	}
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
