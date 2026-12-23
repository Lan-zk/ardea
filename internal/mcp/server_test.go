package mcp_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/mcp"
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

func TestToolsListTokenBudget(t *testing.T) {
	data, err := mcp.NewServer(nil).ToolsListJSON()
	check(t, err)
	tokens := llm.EstimateTokens(string(data))
	t.Logf("tools/list JSON: %d bytes, ~%d estimated tokens", len(data), tokens)
	if tokens >= 2000 {
		t.Fatalf("tools/list schema is %d tokens, want < 2000", tokens)
	}
	var payload struct {
		Tools []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			InputSchema struct {
				Type       string         `json:"type"`
				Properties map[string]any `json:"properties"`
			} `json:"inputSchema"`
		} `json:"tools"`
	}
	check(t, json.Unmarshal(data, &payload))
	if len(payload.Tools) != 5 {
		t.Fatalf("got %d tools, want 5", len(payload.Tools))
	}
	for _, tool := range payload.Tools {
		if tool.Name == "" || tool.Description == "" || tool.InputSchema.Type != "object" {
			t.Fatalf("incomplete tool definition: %+v", tool)
		}
	}
}

func TestStdioEndToEnd(t *testing.T) {
	ctx := t.Context()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input    []string      `json:"input"`
			Messages []llm.Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			var data []any
			for i := range req.Input {
				data = append(data, map[string]any{"index": i, "embedding": []float32{1, 0}})
			}
			_ = enc.Encode(map[string]any{"data": data, "usage": map[string]int{"prompt_tokens": 10}})
			return
		}
		if len(req.Messages) < 2 {
			t.Errorf("missing messages: %v", req.Messages)
			return
		}
		prompt, input := req.Messages[0].Content, req.Messages[1].Content
		var content string
		switch {
		case strings.Contains(prompt, "S1"):
			content = `{"summary":"Grace","mentions":[{"surface":"Grace","kind":"concept"}],"claims":[{"proposition":"Grace is a gift","proposer":"author","author_stance":"endorse","evidence_quote":"Grace is a gift."}]}`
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
				t.Errorf("bad S4 input: %s", input)
				return
			}
			id := in.Cards[0].Claims[0].AnchorID
			content = fmt.Sprintf("## %s\n\nGrace is a gift. [^%s]\n\n## %s\n\nGrace is a gift. [^%s]",
				in.Sections[0], id, in.Sections[1], id)
		case strings.Contains(prompt, "Query") || strings.Contains(prompt, "Answer the reader's question"):
			id := regexp.MustCompile(`a_[0-9a-f]{8,32}`).FindString(input)
			if id == "" {
				t.Errorf("query input has no anchor: %s", input)
				return
			}
			content = fmt.Sprintf("## 原典证据链（原文明示）\n\n{{quote:%s}} Grace is a gift. [^%s]", id, id)
		default:
			t.Errorf("unexpected prompt: %s", prompt)
			return
		}
		_ = enc.Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
			"usage":   map[string]int{"prompt_tokens": 100, "completion_tokens": 40},
		})
	}))
	defer mock.Close()

	root := t.TempDir()
	_, err := library.Init(root)
	check(t, err)
	svc, err := service.Open(root, service.WithProvider(llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:        mock.URL,
		EmbeddingModel: "text-embedding-3-small",
	})))
	check(t, err)
	defer func() { check(t, svc.Close()) }()

	bookPath := filepath.Join(root, "grace.md")
	check(t, os.WriteFile(bookPath, []byte("# Chapter One\n\n恩典 Grace is a gift. 虽然很多人质疑，但是 Grace remains a gift.\n"), 0o644))
	added, err := svc.AddBook(ctx, bookPath, service.AddOptions{Title: "Gift"})
	check(t, err)
	engine := pipeline.NewEngine(svc.Lib, svc.Meta, svc.Lexical, svc.Vector, svc.Provider, svc.Budget)
	_, err = engine.RunBuild(ctx, pipeline.BuildOptions{Concurrency: 1})
	check(t, err)

	pages, err := pipeline.ListWikiPages(svc.Lib)
	check(t, err)
	var slug, anchorID string
	for _, p := range pages {
		if len(p.AnchorIDs) > 0 {
			slug, anchorID = p.Slug, p.AnchorIDs[0]
			break
		}
	}
	if slug == "" || anchorID == "" {
		t.Fatalf("build produced no wiki page anchor: %+v", pages)
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outR.Close()
	})
	done := make(chan error, 1)
	go func() {
		done <- mcp.NewServer(svc).Serve(ctx, inR, outW)
		_ = outW.Close()
	}()
	reader := bufio.NewReader(outR)
	nextID := 0
	send := func(method string, params any, notification bool) map[string]any {
		t.Helper()
		req := map[string]any{"jsonrpc": "2.0", "method": method}
		if !notification {
			nextID++
			req["id"] = nextID
		}
		if params != nil {
			req["params"] = params
		}
		data, err := json.Marshal(req)
		check(t, err)
		_, err = inW.Write(append(data, '\n'))
		check(t, err)
		if notification {
			return nil
		}
		line, err := reader.ReadBytes('\n')
		check(t, err)
		var resp map[string]any
		check(t, json.Unmarshal(line, &resp))
		if resp["jsonrpc"] != "2.0" {
			t.Fatalf("bad jsonrpc envelope: %s", line)
		}
		if got, _ := resp["id"].(float64); int(got) != nextID {
			t.Fatalf("id mismatch: want %d got %v (%s)", nextID, resp["id"], line)
		}
		if e := resp["error"]; e != nil {
			t.Fatalf("%s returned error: %v", method, e)
		}
		return resp
	}
	callTool := func(name string, args any) (string, bool) {
		t.Helper()
		resp := send("tools/call", map[string]any{"name": name, "arguments": args}, false)
		result, ok := resp["result"].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing result: %v", name, resp)
		}
		isErr, _ := result["isError"].(bool)
		content, ok := result["content"].([]any)
		if !ok || len(content) != 1 {
			t.Fatalf("%s: bad content: %v", name, result)
		}
		item, ok := content[0].(map[string]any)
		if !ok || item["type"] != "text" {
			t.Fatalf("%s: bad content item: %v", name, content[0])
		}
		text, ok := item["text"].(string)
		if !ok {
			t.Fatalf("%s: text is not a string", name)
		}
		return text, isErr
	}

	init := send("initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "test", "version": "1.0.0"},
	}, false)
	initResult, ok := init["result"].(map[string]any)
	if !ok || initResult["protocolVersion"] != "2024-11-05" {
		t.Fatalf("initialize: %v", init)
	}
	if caps, ok := initResult["capabilities"].(map[string]any); !ok || caps["tools"] == nil {
		t.Fatalf("initialize capabilities: %v", initResult)
	}
	if info, ok := initResult["serverInfo"].(map[string]any); !ok || info["name"] != "ardea" || info["version"] != "1.0.0" {
		t.Fatalf("initialize serverInfo: %v", initResult)
	}

	// A notification must not produce a response; the next send must receive ping's response.
	send("notifications/initialized", nil, true)
	ping := send("ping", nil, false)
	if res, ok := ping["result"].(map[string]any); !ok || len(res) != 0 {
		t.Fatalf("ping: %v", ping)
	}

	list := send("tools/list", nil, false)
	listResult, ok := list["result"].(map[string]any)
	if !ok {
		t.Fatalf("tools/list: %v", list)
	}
	toolList, ok := listResult["tools"].([]any)
	if !ok || len(toolList) != 5 {
		t.Fatalf("tools/list result: %v", listResult)
	}
	names := map[string]bool{}
	for _, raw := range toolList {
		tm, _ := raw.(map[string]any)
		name, _ := tm["name"].(string)
		names[name] = true
	}
	for _, want := range []string{"search_library", "get_knowledge_map", "read_wiki_page", "read_anchor_window", "query_library"} {
		if !names[want] {
			t.Fatalf("tools/list missing %s: %v", want, names)
		}
	}

	text, isErr := callTool("search_library", map[string]any{"query": "恩典", "mode": "lexical", "limit": 2})
	if isErr {
		t.Fatalf("search_library: %s", text)
	}
	var hits []storage.SearchHit
	check(t, json.Unmarshal([]byte(text), &hits))
	if len(hits) == 0 || hits[0].BookID != added.BookID {
		t.Fatalf("search_library hits: %s", text)
	}

	text, isErr = callTool("get_knowledge_map", map[string]any{"depth": 2})
	if isErr {
		t.Fatalf("get_knowledge_map: %s", text)
	}
	var tree pipeline.MapTree
	check(t, json.Unmarshal([]byte(text), &tree))
	if len(tree.Topics) == 0 || len(tree.Concepts) == 0 || len(tree.Edges) != 0 {
		t.Fatalf("get_knowledge_map: %s", text)
	}

	text, isErr = callTool("read_wiki_page", map[string]any{"slug": slug})
	if isErr {
		t.Fatalf("read_wiki_page: %s", text)
	}
	var page model.WikiPage
	check(t, json.Unmarshal([]byte(text), &page))
	if page.Slug != slug || len(page.AnchorIDs) == 0 {
		t.Fatalf("read_wiki_page: %s", text)
	}

	text, isErr = callTool("read_anchor_window", map[string]any{"ref": anchorID, "window": 1})
	if isErr {
		t.Fatalf("read_anchor_window: %s", text)
	}
	var win storage.AttributionWindow
	check(t, json.Unmarshal([]byte(text), &win))
	if !strings.Contains(win.Target.RawText, "Grace") || win.Anchor == nil || win.Anchor.AnchorID != anchorID {
		t.Fatalf("read_anchor_window: %s", text)
	}

	text, isErr = callTool("query_library", map[string]any{"question": "What is Grace?"})
	if isErr {
		t.Fatalf("query_library: %s", text)
	}
	var qr pipeline.QueryResult
	check(t, json.Unmarshal([]byte(text), &qr))
	if !strings.Contains(qr.Answer, "Grace is a gift") || qr.SpentUSD <= 0 {
		t.Fatalf("query_library: %s", text)
	}

	text, isErr = callTool("no_such_tool", map[string]any{})
	if !isErr || !strings.Contains(text, "unknown tool") {
		t.Fatalf("unknown tool: isErr=%v text=%s", isErr, text)
	}

	check(t, inW.Close())
	select {
	case err := <-done:
		check(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("mcp server did not exit after EOF")
	}
}
