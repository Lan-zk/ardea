// Package mcp exposes a stateless newline-delimited JSON-RPC 2.0 MCP server
// over stdio for an Ardea library.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
)

// Server serves read-only-first MCP tools for a single Ardea library.
type Server struct {
	svc *service.Service
}

// NewServer creates a stateless MCP server bound to svc.
func NewServer(svc *service.Service) *Server {
	return &Server{svc: svc}
}

func (s *Server) engine() *pipeline.Engine {
	v := s.svc
	return pipeline.NewEngine(v.Lib, v.Meta, v.Lexical, v.Provider, v.Budget)
}

type toolProp struct {
	Type        string         `json:"type"`
	Description string         `json:"description"`
	Enum        []string       `json:"enum,omitempty"`
	Items       map[string]any `json:"items,omitempty"`
}

// stringList accepts either a JSON string or an array of strings.
type stringList []string

func (s *stringList) UnmarshalJSON(data []byte) error {
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		*s = nil
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var v string
		if err := json.Unmarshal(data, &v); err != nil {
			return err
		}
		*s = []string{v}
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return err
	}
	*s = list
	return nil
}

var tagListProp = toolProp{Type: "array", Items: map[string]any{"type": "string"}}

type inputSchema struct {
	Type       string              `json:"type"`
	Properties map[string]toolProp `json:"properties,omitempty"`
	Required   []string            `json:"required,omitempty"`
}

type toolDef struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema inputSchema `json:"inputSchema"`
}

var tools = []toolDef{
	{
		Name:        "search_library",
		Description: "Search book library; returns ranked passages.",
		InputSchema: inputSchema{
			Type: "object",
			Properties: map[string]toolProp{
				"query":        {Type: "string", Description: "Search query"},
				"expand":       {Type: "boolean", Description: "Use fast Chat LLM to expand query terms with bounded-weight RRF (default false)"},
				"explain":      {Type: "boolean", Description: "Include per-hit match evidence and scoring breakdown (default false)"},
				"limit":        {Type: "integer", Description: "Max hits (default 10)"},
				"tags_all":     {Type: tagListProp.Type, Description: "Tags that must all match (prefix-aware)", Items: tagListProp.Items},
				"tags_any":     {Type: tagListProp.Type, Description: "Tags where any may match", Items: tagListProp.Items},
				"exclude_tags": {Type: tagListProp.Type, Description: "Tags to exclude", Items: tagListProp.Items},
				"profiles":     {Type: tagListProp.Type, Description: "Book profiles to include", Items: tagListProp.Items},
			},
			Required: []string{"query"},
		},
	},
	{
		Name:        "get_knowledge_map",
		Description: "Load the hierarchical topic and concept map.",
		InputSchema: inputSchema{
			Type: "object",
			Properties: map[string]toolProp{
				"depth": {Type: "integer", Description: "1 topics; 2 +subtopics/concepts (default); 3 +edges"},
			},
		},
	},
	{
		Name:        "read_wiki_page",
		Description: "Read a compiled Wiki page by slug.",
		InputSchema: inputSchema{
			Type: "object",
			Properties: map[string]toolProp{
				"slug": {Type: "string", Description: "Wiki page slug"},
			},
			Required: []string{"slug"},
		},
	},
	{
		Name:        "read_anchor_window",
		Description: "Read a passage with context, footnotes, and Wiki backlinks.",
		InputSchema: inputSchema{
			Type: "object",
			Properties: map[string]toolProp{
				"ref":    {Type: "string", Description: "anchor id, book_id:seq, or block id"},
				"window": {Type: "integer", Description: "Context blocks each side (default library setting)"},
			},
			Required: []string{"ref"},
		},
	},
	{
		Name:        "query_library",
		Description: "Ask a grounded cross-book question with anchor citations; spends LLM tokens.",
		InputSchema: inputSchema{
			Type: "object",
			Properties: map[string]toolProp{
				"question":     {Type: "string", Description: "Question"},
				"save":         {Type: "boolean", Description: "Save answer as a Wiki page"},
				"slug":         {Type: "string", Description: "Saved page slug (implies save)"},
				"tags_all":     {Type: tagListProp.Type, Description: "Tags that must all match (prefix-aware)", Items: tagListProp.Items},
				"tags_any":     {Type: tagListProp.Type, Description: "Tags where any may match", Items: tagListProp.Items},
				"exclude_tags": {Type: tagListProp.Type, Description: "Tags to exclude", Items: tagListProp.Items},
				"profiles":     {Type: tagListProp.Type, Description: "Book profiles to include", Items: tagListProp.Items},
			},
			Required: []string{"question"},
		},
	},
}

// ToolsListJSON returns the exact result payload of tools/list.
func (s *Server) ToolsListJSON() ([]byte, error) {
	return json.Marshal(struct {
		Tools []toolDef `json:"tools"`
	}{Tools: tools})
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve reads newline-delimited JSON-RPC 2.0 requests from r and writes
// responses to w until EOF or context cancellation. Notifications produce no
// response.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !sc.Scan() {
			return sc.Err()
		}
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		resp := s.handle(ctx, line)
		if resp == nil {
			continue
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
}

func (s *Server) handle(ctx context.Context, line []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return &rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: -32700, Message: "parse error"}}
	}
	notification := len(req.ID) == 0 || string(req.ID) == "null"
	if req.Method == "" {
		if notification {
			return nil
		}
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32600, Message: "invalid request"}}
	}
	result, rpcErr := s.dispatch(ctx, req.Method, req.Params)
	if notification {
		return nil
	}
	if rpcErr != nil {
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}
	}
	return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result}
}

func (s *Server) dispatch(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "ardea", "version": "1.0.0"},
		}, nil
	case "notifications/initialized":
		return map[string]any{}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": tools}, nil
	case "tools/call":
		var call struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if len(params) == 0 || json.Unmarshal(params, &call) != nil || call.Name == "" {
			return nil, &rpcError{Code: -32602, Message: "invalid params"}
		}
		text, isErr := s.callTool(ctx, call.Name, call.Arguments)
		return map[string]any{
			"content": []map[string]any{{"type": "text", "text": text}},
			"isError": isErr,
		}, nil
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found"}
	}
}

func decodeArgs(raw json.RawMessage, v any) error {
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func jsonText(v any) (string, bool) {
	data, err := json.Marshal(v)
	if err != nil {
		return err.Error(), true
	}
	return string(data), false
}

func (s *Server) callTool(ctx context.Context, name string, raw json.RawMessage) (string, bool) {
	switch name {
	case "search_library":
		var a struct {
			Query       string     `json:"query"`
			Expand      bool       `json:"expand"`
			Explain     bool       `json:"explain"`
			Limit       int        `json:"limit"`
			TagsAll     stringList `json:"tags_all"`
			TagsAny     stringList `json:"tags_any"`
			ExcludeTags stringList `json:"exclude_tags"`
			Profiles    stringList `json:"profiles"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return "invalid arguments: " + err.Error(), true
		}
		if strings.TrimSpace(a.Query) == "" {
			return "missing query", true
		}
		if a.Limit < 0 {
			return "invalid limit", true
		}
		if a.Limit == 0 {
			a.Limit = 10
		}
		scope := model.NormalizeScope(model.Scope{
			TagsAll:     a.TagsAll,
			TagsAny:     a.TagsAny,
			ExcludeTags: a.ExcludeTags,
			Profiles:    a.Profiles,
		})
		hits, err := s.svc.Search(ctx, storage.SearchQuery{
			Query:   a.Query,
			Expand:  a.Expand,
			Explain: a.Explain,
			Limit:   a.Limit,
			Scope:   scope,
		})
		if err != nil {
			return err.Error(), true
		}
		return jsonText(hits)

	case "get_knowledge_map":
		var a struct {
			Depth int `json:"depth"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return "invalid arguments: " + err.Error(), true
		}
		tree, err := s.engine().LoadMap(ctx)
		if err != nil {
			return err.Error(), true
		}
		depth := a.Depth
		if depth <= 0 {
			depth = 2
		}
		if depth > 3 {
			depth = 3
		}
		trimMap(tree, depth)
		return jsonText(tree)

	case "read_wiki_page":
		var a struct {
			Slug string `json:"slug"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return "invalid arguments: " + err.Error(), true
		}
		if strings.TrimSpace(a.Slug) == "" {
			return "missing slug", true
		}
		page, err := pipeline.ReadWikiPage(s.svc.Lib, a.Slug)
		if err != nil {
			return err.Error(), true
		}
		return jsonText(map[string]any{
			"slug": page.Slug, "rel_path": page.RelPath, "frontmatter": page.Frontmatter,
			"body": page.Body, "anchor_ids": page.AnchorIDs, "wiki_links": page.WikiLinks,
		})

	case "read_anchor_window":
		var a struct {
			Ref    string `json:"ref"`
			Window *int   `json:"window"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return "invalid arguments: " + err.Error(), true
		}
		if strings.TrimSpace(a.Ref) == "" {
			return "missing ref", true
		}
		window := -1
		if a.Window != nil {
			window = *a.Window
		}
		win, err := s.svc.Read(ctx, a.Ref, window)
		if err != nil {
			return err.Error(), true
		}
		return jsonText(win)

	case "query_library":
		var a struct {
			Question    string     `json:"question"`
			Save        bool       `json:"save"`
			Slug        string     `json:"slug"`
			TagsAll     stringList `json:"tags_all"`
			TagsAny     stringList `json:"tags_any"`
			ExcludeTags stringList `json:"exclude_tags"`
			Profiles    stringList `json:"profiles"`
		}
		if err := decodeArgs(raw, &a); err != nil {
			return "invalid arguments: " + err.Error(), true
		}
		if strings.TrimSpace(a.Question) == "" {
			return "missing question", true
		}
		slug := strings.TrimSpace(a.Slug)
		if (a.Save || slug != "") && os.Getenv("ARDEA_MCP_ALLOW_WRITES") != "1" {
			return "write access is disabled; set ARDEA_MCP_ALLOW_WRITES=1 to allow saving query answers to the Wiki", true
		}
		scope := model.NormalizeScope(model.Scope{
			TagsAll:     a.TagsAll,
			TagsAny:     a.TagsAny,
			ExcludeTags: a.ExcludeTags,
			Profiles:    a.Profiles,
		})
		res, err := s.engine().Query(ctx, pipeline.QueryOptions{
			Question: a.Question, Scope: scope,
			Save:     a.Save || slug != "",
			SaveSlug: slug,
		})
		if err != nil {
			return err.Error(), true
		}
		return jsonText(res)

	default:
		return "unknown tool: " + name, true
	}
}

func trimMap(tree *pipeline.MapTree, depth int) {
	switch {
	case depth <= 1:
		for i := range tree.Topics {
			tree.Topics[i].Subtopics = nil
		}
		tree.Concepts = nil
		tree.Edges = nil
	case depth == 2:
		tree.Edges = nil
	}
}
