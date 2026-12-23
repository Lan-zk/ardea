package ui

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
)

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
}
