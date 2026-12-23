package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
)

func TestDeepReadingAPIRoutes(t *testing.T) {
	libDir := t.TempDir()
	if _, err := library.Init(libDir); err != nil {
		t.Fatal(err)
	}
	svc, err := service.Open(libDir)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	src := filepath.Join(t.TempDir(), "b.md")
	if err := os.WriteFile(src, []byte("# 第一章\n\n自由需要制度约束。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	addRes, err := svc.AddBook(context.Background(), src, service.AddOptions{Title: "制度论"})
	if err != nil {
		t.Fatal(err)
	}
	readDir := filepath.Join(libDir, "build", "reading", addRes.BookID, addRes.RevisionID)
	if err := os.MkdirAll(readDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mmRaw, _ := json.Marshal(model.BookMindmap{BookID: addRes.BookID, RevisionID: addRes.RevisionID, Title: "制度论", Lens: model.LensExpository})
	mxRaw, _ := json.Marshal(model.BookMatrix{BookID: addRes.BookID, RevisionID: addRes.RevisionID, Title: "制度论", Lens: model.LensExpository})
	_ = os.WriteFile(filepath.Join(readDir, "mindmap.json"), mmRaw, 0o644)
	_ = os.WriteFile(filepath.Join(readDir, "matrix.json"), mxRaw, 0o644)

	srv := NewServer(svc)
	h := srv.Handler()

	// Mindmap & Matrix GET
	for _, path := range []string{
		"/api/v1/books/" + addRes.BookID + "/mindmap",
		"/api/v1/books/" + addRes.BookID + "/matrix",
		"/api/v1/impact",
		"/api/v1/impact?book_id=" + addRes.BookID,
	} {
		req := httptest.NewRequest("GET", path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	// Lens PUT (valid and invalid)
	badReq := httptest.NewRequest("PUT", "/api/v1/books/"+addRes.BookID+"/lens", bytes.NewBufferString(`{"primary_lens":"invalid"}`))
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid lens, got %d", badRec.Code)
	}
	okReq := httptest.NewRequest("PUT", "/api/v1/books/"+addRes.BookID+"/lens", bytes.NewBufferString(`{"primary_lens":"fiction","secondary_lenses":["expository"]}`))
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid lens, got %d: %s", okRec.Code, okRec.Body.String())
	}

	// Syntopical POST
	synReq := httptest.NewRequest("POST", "/api/v1/syntopical", bytes.NewBufferString(`{"question":"自由与制度"}`))
	synRec := httptest.NewRecorder()
	h.ServeHTTP(synRec, synReq)
	if synRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for syntopical, got %d: %s", synRec.Code, synRec.Body.String())
	}
}
