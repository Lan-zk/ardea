package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
)

func runCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	root := newRootCmd()
	root.SetArgs(args)
	execErr := root.Execute()
	_ = w.Close()
	os.Stdout = origStdout
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	_ = r.Close()
	return buf.String(), execErr
}

func TestDeepReadingCLISubcommands(t *testing.T) {
	libDir := t.TempDir()
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "book.md")
	if err := os.WriteFile(src, []byte("# 第一章 自由\n\n作者认为自由必须以法治为条件。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(libDir)
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.AddBook(context.Background(), src, service.AddOptions{Title: "自由论"})
	if err != nil {
		t.Fatal(err)
	}
	_ = svc.Close()

	// Seed mindmap and matrix files under build/reading/<book>/<rev>/
	readDir := filepath.Join(libDir, "build", "reading", res.BookID, res.RevisionID)
	if err := os.MkdirAll(readDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mm := model.BookMindmap{
		BookID: res.BookID, RevisionID: res.RevisionID, Title: "自由论", Lens: model.LensExpository,
		Nodes: []model.MindmapNode{{
			ID: "n1", Title: "自由与法治", NodeKind: "content",
			Display: model.ReaderDisplayBadge{Group: "verified_evidence", Label: "可核验依据"},
		}},
	}
	mx := model.BookMatrix{
		BookID: res.BookID, RevisionID: res.RevisionID, Title: "自由论", Lens: model.LensExpository,
		Rows: []string{"核心问题"}, Columns: []string{"主张"},
		Cells: []model.MatrixCell{{
			RowKey: "核心问题", ColKey: "主张", Text: "法治为条件",
			Display: model.ReaderDisplayBadge{Group: "verified_evidence", Label: "可核验依据"},
		}},
	}
	mmRaw, _ := json.Marshal(mm)
	mxRaw, _ := json.Marshal(mx)
	if err := os.WriteFile(filepath.Join(readDir, "mindmap.json"), mmRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(readDir, "matrix.json"), mxRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := runCLI(t, "-L", libDir, "mindmap", res.BookID, "--format", "markmap")
	if err != nil || !strings.Contains(out, "自由与法治") {
		t.Fatalf("mindmap markmap failed: err=%v out=%s", err, out)
	}
	out, err = runCLI(t, "-L", libDir, "mindmap", res.BookID, "--format", "canvas")
	if err != nil || !strings.Contains(out, `"nodes"`) {
		t.Fatalf("mindmap canvas failed: err=%v out=%s", err, out)
	}
	out, err = runCLI(t, "-L", libDir, "matrix", res.BookID, "--format", "markdown")
	if err != nil || !strings.Contains(out, "法治为条件") {
		t.Fatalf("matrix markdown failed: err=%v out=%s", err, out)
	}
	out, err = runCLI(t, "-L", libDir, "impact", "--json")
	if err != nil || !strings.Contains(out, "book_ids") {
		t.Fatalf("impact pending failed: err=%v out=%s", err, out)
	}
	out, err = runCLI(t, "-L", libDir, "impact", res.BookID, "--json")
	if err != nil || !strings.Contains(out, res.BookID) {
		t.Fatalf("impact book failed: err=%v out=%s", err, out)
	}
	out, err = runCLI(t, "-L", libDir, "syntopical", "自由与法治", "--json")
	if err != nil || !strings.Contains(out, "issues") {
		t.Fatalf("syntopical failed: err=%v out=%s", err, out)
	}
	out, err = runCLI(t, "-L", libDir, "reindex", "--json")
	if err != nil || !strings.Contains(out, `"books_indexed": 1`) {
		t.Fatalf("offline reindex failed: err=%v out=%s", err, out)
	}
	out, err = runCLI(t, "-L", libDir, "search", "法治", "--explain")
	if err != nil || !strings.Contains(out, "evidence:") || !strings.Contains(out, "explain:") {
		t.Fatalf("search --explain failed: err=%v out=%s", err, out)
	}
	out, err = runCLI(t, "-L", libDir, "config", "show")
	if err != nil || strings.Contains(out, "Embed:") || strings.Contains(out, "embedding:") {
		t.Fatalf("config show unexpected output: err=%v out=%s", err, out)
	}
	if _, err = runCLI(t, "-L", libDir, "search", "法治", "--mode", "hybrid"); err == nil {
		t.Fatal("expected removed --mode flag to fail")
	}
	if _, err = runCLI(t, "-L", libDir, "reindex", "--reembed"); err == nil {
		t.Fatal("expected removed --reembed flag to fail")
	}
}
