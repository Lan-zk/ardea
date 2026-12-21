package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
)

type pageMeta struct{ storage.MetaStore }

func (pageMeta) GetBook(_ context.Context, id string) (*model.Book, error) {
	return &model.Book{SourcePath: id}, nil
}
func TestBookPageAndExport(t *testing.T) {
	root := t.TempDir()
	s := Service{Lib: &library.Library{Root: root}, Meta: pageMeta{}}
	path := filepath.Join(root, "test.PDF")
	if err := os.WriteFile(path, parser.DoctorPDF(false), 0600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{path, filepath.Base(path)} {
		b, w, h, err := s.RenderBookPage(t.Context(), id, 1, 72)
		if err != nil || len(b) == 0 || w <= 0 || h <= 0 {
			t.Fatalf("%d %d %v", w, h, err)
		}
	}
	if _, _, _, err := s.RenderBookPage(t.Context(), "test.epub", 1, 72); err == nil {
		t.Fatal("accepted EPUB")
	}
	if err := s.ExportOutputPPTX(t.Context(), workspace.OutputDoc{Title: "test"}, filepath.Join(root, "test.pptx")); err != nil {
		t.Fatal(err)
	}
}
