package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/api"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func mockLLM(t *testing.T, release <-chan struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []llm.Message
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		if len(req.Messages) < 2 {
			t.Error("missing messages")
			return
		}
		prompt, input := req.Messages[0].Content, req.Messages[1].Content
		var content string
		switch {
		case strings.Contains(prompt, "search terms"):
			content = `{"terms":["Grace","恩典"]}`
		case strings.Contains(prompt, "S1"):
			select {
			case <-release:
			case <-r.Context().Done():
				return
			case <-time.After(10 * time.Second):
				t.Error("build never released")
				return
			}
			content = `{"summary":"Grace","mentions":[{"surface":"Grace","kind":"concept"}],"claims":[{"proposition":"A gift","proposer":"author","author_stance":"endorse","evidence_quote":"Grace is a gift."}]}`
		case strings.Contains(prompt, "S2"):
			content = `{"merges":[]}`
		case strings.Contains(prompt, "S3"):
			content = `{"title":"Grace","intro":"A gift."}`
		case strings.Contains(prompt, "S4"):
			var in struct {
				Sections []string
				Cards    []model.SectionCard
			}
			if json.Unmarshal([]byte(input), &in) != nil || len(in.Sections) < 2 || len(in.Cards) == 0 || len(in.Cards[0].Claims) == 0 {
				t.Errorf("bad compile input %s", input)
				return
			}
			content = fmt.Sprintf("## %s\n\nMachine prose.\n\n## %s\n\nGrace [^%s]", in.Sections[0], in.Sections[1], in.Cards[0].Claims[0].AnchorID)
		default:
			id := regexp.MustCompile(`a_[0-9a-f]{8,32}`).FindString(input)
			content = "Grace is a gift. [^" + id + "]"
		}
		_ = enc.Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
	}
}

func openService(t *testing.T, opts ...service.Option) *service.Service {
	root := t.TempDir()
	_, err := library.Init(root)
	check(t, err)
	svc, err := service.Open(root, opts...)
	check(t, err)
	t.Cleanup(func() { check(t, svc.Close()) })
	return svc
}

func TestLibraryAPI(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	release := make(chan struct{})
	mock := httptest.NewServer(mockLLM(t, release))
	defer mock.Close()
	svc := openService(t, service.WithProvider(llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: mock.URL})))
	srv := api.NewServer(svc)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	client := ts.Client()
	client.Timeout = 20 * time.Second
	base := ts.URL + "/api/v1/"
	call := func(method, path string, in, out any) {
		t.Helper()
		var buf bytes.Buffer
		if in != nil {
			check(t, json.NewEncoder(&buf).Encode(in))
		}
		req, err := http.NewRequest(method, base+path, &buf)
		check(t, err)
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		check(t, err)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		check(t, err)
		want := 200
		if path == "build" {
			want = 202
		}
		if resp.StatusCode != want || !json.Valid(data) {
			t.Fatalf("%s %s: %s %s", method, path, resp.Status, data)
		}
		if out != nil {
			check(t, json.Unmarshal(data, out))
		}
	}
	var health map[string]string
	call("GET", "health", nil, &health)
	if health["status"] != "ok" || health["library"] != svc.Lib.Config.Library.Name {
		t.Fatal(health)
	}
	path := filepath.Join(svc.Lib.Root, "grace.md")
	check(t, os.WriteFile(path, []byte("# Chapter One\n\n恩典 Grace is a gift.\n"), 0600))
	var added service.AddResult
	call("POST", "books", map[string]string{"path": path, "title": "Gift", "genre": "essay"}, &added)
	var books []model.Book
	call("GET", "books", nil, &books)
	if len(books) != 1 || books[0].BookID != added.BookID || books[0].Title != "Gift" {
		t.Fatal(books)
	}
	var hits []storage.SearchHit
	call("GET", "search?q=恩典&explain=true&book="+added.BookID+"&genre=essay&limit=1", nil, &hits)
	if len(hits) != 1 || hits[0].BookID != added.BookID || hits[0].Evidence == "" || len(hits[0].Explain) == 0 {
		t.Fatal(hits)
	}
	call("POST", "search", map[string]any{"q": "恩典", "expand": true, "explain": true, "book": added.BookID, "limit": 1}, &hits)
	if len(hits) != 1 || hits[0].BookID != added.BookID {
		t.Fatal(hits)
	}
	var win storage.AttributionWindow
	call("GET", "read?ref="+added.BookID+":2&window=0", nil, &win)
	if !strings.Contains(win.Target.RawText, "Grace") || len(win.Before) != 0 {
		t.Fatal(win)
	}
	call("GET", "read?ref="+win.Target.BlockID, nil, &win)
	var accepted map[string]string
	call("POST", "build", map[string]any{"mode": "full", "book_ids": []string{added.BookID}, "concurrency": 1}, &accepted)
	id := accepted["job_id"]
	if id == "" {
		t.Fatal("missing job id")
	}
	events := base + "jobs/" + id + "/events"
	resp, err := client.Get(events)
	check(t, err)
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(resp.Status)
	}
	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadString('\n')
	check(t, err)
	busy, err := client.Post(base+"reindex", "application/json", nil)
	close(release)
	check(t, err)
	busy.Body.Close()
	if busy.StatusCode != http.StatusConflict {
		t.Fatalf("reindex during build: %s", busy.Status)
	}
	if line != "event: progress\n" {
		t.Fatal(line)
	}
	tail, err := io.ReadAll(reader)
	check(t, err)
	if !bytes.Contains(tail, []byte("event: done")) || !bytes.Contains(tail, []byte(`"status":"completed"`)) {
		t.Fatalf("events: %s", tail)
	}
	// A reconnect after completion must terminate without waiting for a new event.
	replay, err := client.Get(events)
	check(t, err)
	data, err := io.ReadAll(replay.Body)
	replay.Body.Close()
	check(t, err)
	if !bytes.Contains(data, []byte("event: done")) {
		t.Fatalf("replay: %s", data)
	}
	var job model.Job
	call("GET", "jobs/"+id, nil, &job)
	if job.Status != model.JobCompleted || job.DoneItems == 0 || job.DoneItems != job.TotalItems {
		t.Fatal(job)
	}
	var jobs []model.Job
	call("GET", "jobs", nil, &jobs)
	if len(jobs) == 0 {
		t.Fatal("empty jobs")
	}
	var tree pipeline.MapTree
	call("GET", "map", nil, &tree)
	if len(tree.Concepts) != 1 || len(tree.Topics) == 0 {
		t.Fatal(tree)
	}
	var info struct {
		Count int `json:"book_count"`
		Wiki  int `json:"wiki_count"`
	}
	call("GET", "library", nil, &info)
	var pages []model.WikiPage
	call("GET", "wiki", nil, &pages)
	if len(pages) == 0 || len(pages) != info.Wiki || info.Count != 1 {
		t.Fatal(info)
	}
	var page model.WikiPage
	wikiPath := "wiki/" + added.BookID
	call("GET", wikiPath, nil, &page)
	if len(page.AnchorIDs) == 0 {
		t.Fatal(page)
	}
	call("GET", "anchors/"+page.AnchorIDs[0], nil, &win)
	if win.Anchor == nil || win.Anchor.AnchorID != page.AnchorIDs[0] {
		t.Fatal(win)
	}
	edited := strings.Replace(page.RawMarkdown, "Machine prose.", "Human notes.", 1)
	call("PUT", wikiPath, map[string]string{"markdown": edited}, &page)
	if !strings.Contains(page.Body, "Human notes.") || !strings.Contains(page.RawMarkdown, "human") {
		t.Fatal(page)
	}
	call("POST", wikiPath+"/rebuild", nil, &page)
	if !strings.Contains(page.Body, "Human notes.") {
		t.Fatal(page.Body)
	}
	var answer json.RawMessage
	call("POST", "query", map[string]any{"question": "恩典", "max_window": 2}, &answer)
	if !bytes.Contains(answer, []byte("Grace is a gift")) {
		t.Fatalf("query: %s", answer)
	}
	call("POST", "lint", map[string]bool{"deep": false}, nil)
	var result service.ReindexResult
	call("POST", "reindex", nil, &result)
	if result.BooksIndexed != 1 {
		t.Fatal(result)
	}
	call("GET", "books", nil, &books)
	if len(books) != 1 {
		t.Fatal(books)
	}
	call("POST", "build", map[string]any{"BookIDs": []string{"missing"}}, &accepted)
	resp, err = client.Get(base + "jobs/" + accepted["job_id"] + "/events")
	check(t, err)
	defer resp.Body.Close()
	tail, err = io.ReadAll(resp.Body)
	check(t, err)
	if !bytes.Contains(tail, []byte(`"status":"failed"`)) {
		t.Fatalf("failure: %s", tail)
	}
}

func TestConfigAndErrors(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	t.Setenv("OPENAI_API_KEY", "environment-secret")
	svc := openService(t)
	h := api.NewServer(svc).Handler()
	for _, tc := range []struct {
		method, path, body, origin string
		status                     int
	}{
		{"OPTIONS", "books", "", "http://localhost:5173", 204},
		{"POST", "build", "{}", "https://localhost.example.org", 403},
		{"GET", "config", "", "http://127.0.0.1:8080", 200},
		{"GET", "library", "", "", 200},
		{"GET", "unknown", "", "", 404},
		{"DELETE", "books", "", "", 405},
		{"POST", "books", "{}", "", 400},
		{"POST", "build", "null", "", 400},
		{"POST", "build", "{} {}", "", 400},
		{"POST", "build", `{"mode":"bad"}`, "", 400},
		{"GET", "read?ref=x&window=x", "", "", 400},
		{"GET", "search?q=grace&mode=hybrid", "", "", 400},
		{"POST", "reindex", `{"reembed":true}`, "", 400},
		{"GET", "jobs/missing/events", "", "", 404},
		{"PUT", "wiki/index", `{"markdown":"---\nslug: [\n---\n"}`, "", 400},
		{"PUT", "config", `{"library":{"name":"Changed"}}`, "", 200},
		{"PUT", "config", `{"unknown":true}`, "", 400},
	} {
		req := httptest.NewRequest(tc.method, "/api/v1/"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Origin", tc.origin)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.status || strings.Contains(rec.Body.String(), "environment-secret") {
			t.Fatalf("%s %d %s", tc.path, rec.Code, rec.Body.String())
		}
		if tc.status >= 400 {
			var body map[string]string
			check(t, json.Unmarshal(rec.Body.Bytes(), &body))
			if body["error"] == "" {
				t.Fatal(rec.Body.String())
			}
		}
		if tc.status < 400 && rec.Header().Get("Access-Control-Allow-Origin") != tc.origin {
			t.Fatal(rec.Header())
		}
	}
	data, err := os.ReadFile(filepath.Join(svc.Lib.Root, "ardea.toml"))
	check(t, err)
	if bytes.Contains(data, []byte("environment-secret")) || !bytes.Contains(data, []byte("Changed")) || svc.Lib.Config.LLM.APIKey != "environment-secret" {
		t.Fatal("config round trip failed")
	}
}

func TestUnixSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix domain socket chmod/stat test is unix-only")
	}
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	// Keep the path below sockaddr_un's length limit on macOS.
	root, err := os.MkdirTemp("/tmp", "ardea-")
	check(t, err)
	defer os.RemoveAll(root)
	_, err = library.Init(root)
	check(t, err)
	started := make(chan struct{}, 1)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		started <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("provider request was not canceled")
		}
	}))
	defer mock.Close()
	svc, err := service.Open(root, service.WithProvider(llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: mock.URL})))
	check(t, err)
	defer svc.Close()
	path := filepath.Join(root, "test.md")
	check(t, os.WriteFile(path, []byte("# Chapter\n\nA passage.\n"), 0600))
	_, err = svc.AddBook(t.Context(), path, service.AddOptions{})
	check(t, err)
	socket := filepath.Join(root, ".ardea", "api.sock")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- api.NewServer(svc).ListenAndServe(ctx, "", socket) }()
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	for deadline := time.Now().Add(3 * time.Second); ; {
		if _, err = os.Stat(socket); err == nil {
			break
		}
		select {
		case err = <-done:
			t.Fatalf("listener exited: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("listener did not start")
		}
	}
	for _, method := range []string{"POST", "GET"} {
		path := "health"
		if method == "POST" {
			path = "reindex"
		}
		req, err := http.NewRequest(method, "http://localhost/api/v1/"+path, nil)
		check(t, err)
		resp, err := client.Do(req)
		check(t, err)
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		check(t, err)
		if resp.StatusCode != 200 {
			t.Fatal(string(data))
		}
	}
	resp, err := client.Post("http://localhost/api/v1/build", "application/json", strings.NewReader("{}"))
	check(t, err)
	var accepted map[string]string
	err = json.NewDecoder(resp.Body).Decode(&accepted)
	resp.Body.Close()
	check(t, err)
	if resp.StatusCode != 202 {
		t.Fatal(accepted)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("build never reached provider")
	}
	cancel()
	select {
	case err = <-done:
		check(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown timed out")
	}
	job, err := svc.Meta.GetJob(t.Context(), accepted["job_id"])
	check(t, err)
	if job.Status != model.JobCanceled {
		t.Fatal(job)
	}
	if _, err = os.Stat(socket); !os.IsNotExist(err) {
		t.Fatalf("socket still exists: %v", err)
	}
}

func TestConfigCredentialIsolationAndDeleteLockCORS(t *testing.T) {
	t.Setenv("ARDEA_PLUGINS_CONFIG", filepath.Join(t.TempDir(), "plugins.toml"))
	t.Setenv("OPENAI_API_KEY", "ardea-review-synthetic-marker")
	ctx := t.Context()
	root := t.TempDir()
	_, err := library.Init(root)
	check(t, err)

	var oldHits, newHits int
	var newSawAuth string
	oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldHits++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer oldSrv.Close()
	newSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newHits++
		newSawAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer newSrv.Close()

	svc, err := service.Open(root)
	check(t, err)
	defer svc.Close()

	h := api.NewServer(svc).Handler()
	// 1. Set initial LLM base_url + secret api_key.
	body1, _ := json.Marshal(map[string]any{
		"llm": map[string]any{
			"provider":     "openai",
			"base_url":     oldSrv.URL + "/v1",
			"fast_model":   "m1",
			"strong_model": "m1",
			"api_key":      "secret-old-key",
		},
	})
	req1 := httptest.NewRequest("PUT", "/api/v1/config", bytes.NewReader(body1))
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != 200 {
		t.Fatalf("PUT config 1 failed: %d %s", rec1.Code, rec1.Body.String())
	}

	// 2. Switch base_url WITHOUT sending api_key: old key must be cleared, not inherited!
	body2, _ := json.Marshal(map[string]any{
		"llm": map[string]any{
			"provider":     "openai",
			"base_url":     newSrv.URL + "/v1",
			"fast_model":   "m1",
			"strong_model": "m1",
		},
	})
	req2 := httptest.NewRequest("PUT", "/api/v1/config", bytes.NewReader(body2))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != 200 {
		t.Fatalf("PUT config 2 failed: %d %s", rec2.Code, rec2.Body.String())
	}
	if svc.Lib.Config.LLM.APIKey != "" {
		t.Fatalf("expected old APIKey cleared on base_url change (len=%d)", len(svc.Lib.Config.LLM.APIKey))
	}
	if svc.Lib.Config.LLM.APIKeyEnv != "" {
		t.Fatalf("expected old APIKeyEnv cleared on base_url change, got %q", svc.Lib.Config.LLM.APIKeyEnv)
	}
	testReq := httptest.NewRequest("POST", "/api/v1/config/test", nil)
	testRec := httptest.NewRecorder()
	h.ServeHTTP(testRec, testReq)
	if newHits == 0 {
		t.Fatal("expected testConfig to hit newSrv")
	}
	if newSawAuth != "" {
		t.Fatalf("old credential leaked to new base_url (auth len=%d)", len(newSawAuth))
	}
	_ = oldHits
	_ = ctx

	// 3. CORS preflight advertises DELETE.
	optReq := httptest.NewRequest("OPTIONS", "/api/v1/books/b1", nil)
	optReq.Header.Set("Origin", "http://localhost:5173")
	optRec := httptest.NewRecorder()
	h.ServeHTTP(optRec, optReq)
	if !strings.Contains(optRec.Header().Get("Access-Control-Allow-Methods"), "DELETE") {
		t.Fatalf("expected DELETE in Allow-Methods, got %q", optRec.Header().Get("Access-Control-Allow-Methods"))
	}

	// 4. Concurrent DELETE returns 409 while a build holds the writer lock.
	gate := make(chan struct{})
	released := make(chan struct{})
	blockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-gate:
		default:
			close(gate)
		}
		<-released
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{}"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer blockSrv.Close()

	// Import one book and trigger a build that blocks in provider, then test DELETE -> 409.
	bookPath := filepath.Join(t.TempDir(), "b.md")
	check(t, os.WriteFile(bookPath, []byte("# Title\n\nBody.\n"), 0o644))
	added, err := svc.AddBook(ctx, bookPath, service.AddOptions{Title: "LockTest"})
	check(t, err)
	svc.Provider = llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:   blockSrv.URL + "/v1",
		ChatModel: "m1",
	})
	buildReq := httptest.NewRequest("POST", "/api/v1/build", strings.NewReader(`{"mode":"preview"}`))
	buildRec := httptest.NewRecorder()
	h.ServeHTTP(buildRec, buildReq)
	if buildRec.Code != http.StatusAccepted {
		close(released)
		t.Fatalf("expected 202 for build, got %d %s", buildRec.Code, buildRec.Body.String())
	}
	var buildResp map[string]string
	check(t, json.Unmarshal(buildRec.Body.Bytes(), &buildResp))
	<-gate
	delReq := httptest.NewRequest("DELETE", "/api/v1/books/"+added.BookID, nil)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	close(released)
	// Drain the build job SSE stream so background goroutines finish before svc.Close() runs.
	evReq := httptest.NewRequest("GET", "/api/v1/jobs/"+buildResp["job_id"]+"/events", nil)
	evRec := httptest.NewRecorder()
	h.ServeHTTP(evRec, evReq)
	if delRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict during active build, got %d %s", delRec.Code, delRec.Body.String())
	}
}
