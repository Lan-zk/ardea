package api_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/api"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/parser"
	"github.com/Lan-zk/ardea/internal/service"
)

type pausedOCR chan string

func (pausedOCR) Name() string         { return "ocr" }
func (pausedOCR) Supports(string) bool { return true }
func (p pausedOCR) Parse(ctx context.Context, o parser.ParseOptions) (*model.CanonicalDocument, error) {
	p <- o.BookID
	<-ctx.Done()
	return nil, ctx.Err()
}
func TestHTTPImportAllowsReindexAndDelete(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	p := make(pausedOCR, 1)
	reg := parser.NewRegistry()
	reg.Register(p)
	svc := openService(t, service.WithParserRegistry(reg))
	h := api.NewServer(svc).Handler()
	path := filepath.Join(t.TempDir(), "input.md")
	check(t, os.WriteFile(path, []byte("test"), 0600))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	body := fmt.Sprintf(`{"path":%q}`, path)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "POST", "/api/v1/books", strings.NewReader(body)))
	}()
	var id string
	select {
	case id = <-p:
	case <-done:
		t.Fatal("OCR did not start")
	}
	for _, tc := range []struct {
		method, path, body string
		code               int
	}{
		{"POST", "books", body, 409}, {"GET", "books", "", 200}, {"POST", "reindex", "{}", 200}, {"DELETE", "books/" + id, "", 200},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/v1/"+tc.path, strings.NewReader(tc.body)))
		if w.Code != tc.code {
			t.Fatal(tc.path, w.Code, w.Body.String())
		}
	}
	select {
	case <-done:
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
	case <-time.After(time.Second):
		t.Fatal("delete failed to cancel OCR")
	}
}
