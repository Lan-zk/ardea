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
	okReq := httptest.NewRequest("PUT", "/api/v1/books/"+addRes.BookID+"/lens", bytes.NewBufferString(`{"primary_lens":"fiction","secondary_lenses":["expository"],"section_lens_overrides":[{"section_id":"s1","lens":"history"}]}`))
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid lens, got %d: %s", okRec.Code, okRec.Body.String())
	}
	reloaded, err := library.LoadCurationBooks(filepath.Join(libDir, "curation"))
	if err != nil {
		t.Fatalf("reload curation books: %v", err)
	}
	gotLens := reloaded.Books[addRes.BookID]
	if gotLens.PrimaryLens != "fiction" || len(gotLens.SecondaryLenses) != 1 || gotLens.SecondaryLenses[0] != "expository" || len(gotLens.SectionLensOverrides) != 1 || gotLens.SectionLensOverrides[0].SectionID != "s1" || gotLens.SectionLensOverrides[0].Lens != "history" {
		t.Fatalf("lens not persisted in curation/books.yaml: %+v", gotLens)
	}
	// Updating only tags via SetBookClassification must preserve persisted lenses.
	if err := svc.SetBookClassification(context.Background(), addRes.BookID, model.BookClassification{Tags: []string{"小说"}}); err != nil {
		t.Fatalf("SetBookClassification tags: %v", err)
	}
	reloaded, err = library.LoadCurationBooks(filepath.Join(libDir, "curation"))
	if err != nil {
		t.Fatalf("reload after tags update: %v", err)
	}
	if reloaded.Books[addRes.BookID].PrimaryLens != "fiction" || len(reloaded.Books[addRes.BookID].SecondaryLenses) != 1 {
		t.Fatalf("tag update wiped lens: %+v", reloaded.Books[addRes.BookID])
	}
	// Explicitly clearing via PUT /lens persists empty values.
	clearReq := httptest.NewRequest("PUT", "/api/v1/books/"+addRes.BookID+"/lens", bytes.NewBufferString(`{"primary_lens":"","secondary_lenses":[],"section_lens_overrides":[]}`))
	clearRec := httptest.NewRecorder()
	h.ServeHTTP(clearRec, clearReq)
	if clearRec.Code != http.StatusOK {
		t.Fatalf("expected 200 clearing lens, got %d: %s", clearRec.Code, clearRec.Body.String())
	}
	reloaded, err = library.LoadCurationBooks(filepath.Join(libDir, "curation"))
	if err != nil {
		t.Fatalf("reload after clear: %v", err)
	}
	if cleared := reloaded.Books[addRes.BookID]; cleared.PrimaryLens != "" || len(cleared.SecondaryLenses) != 0 || len(cleared.SectionLensOverrides) != 0 {
		t.Fatalf("lens clear did not persist: %+v", cleared)
	}

	// Syntopical POST
	synReq := httptest.NewRequest("POST", "/api/v1/syntopical", bytes.NewBufferString(`{"question":"自由与制度"}`))
	synRec := httptest.NewRecorder()
	h.ServeHTTP(synRec, synReq)
	if synRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for syntopical, got %d: %s", synRec.Code, synRec.Body.String())
	}
}
