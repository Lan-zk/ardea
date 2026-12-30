// Package api serves a single local Ardea library.
package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/export"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
)

type Server struct {
	svc    *service.Service
	stores sync.RWMutex // Reindex replaces all store handles. Config writes replace Lib.Config.
	writer sync.Mutex   // One library mutation at a time, including background builds.
	ctx    context.Context
	cancel context.CancelFunc
	socket string
	token  string // bearer token enforced when non-empty (required for remote listen)
	latest atomic.Pointer[stream]
}

func NewServer(svc *service.Service) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{svc: svc, ctx: ctx, cancel: cancel}
}

type budgetedProvider interface {
	WithBudget(*llm.BudgetTracker) llm.ModelProvider
}

func (s *Server) engine() *pipeline.Engine {
	v := s.svc
	limit := v.Lib.Config.Build.DefaultBudget
	if v.Budget != nil {
		limit = v.Budget.LimitUSD()
	}
	budget := llm.NewBudgetTracker(limit)
	provider := v.Provider
	if p, ok := provider.(budgetedProvider); ok {
		provider = p.WithBudget(budget)
	}
	return pipeline.NewEngine(v.Lib, v.Meta, v.Lexical, provider, budget)
}

func (s *Server) ListenAndServe(ctx context.Context, addr, unixSock string) error {
	network := "tcp"
	if unixSock != "" {
		network, addr = "unix", unixSock
		if err := os.MkdirAll(filepath.Dir(addr), 0700); err != nil {
			return err
		}
	} else if addr == "" {
		addr = "127.0.0.1:7331"
	} else {
		host, _, splitErr := net.SplitHostPort(addr)
		if splitErr != nil {
			host = addr
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		remote := host != "localhost" && (ip == nil || !ip.IsLoopback())
		if remote && os.Getenv("ARDEA_ALLOW_REMOTE") != "1" {
			return fmt.Errorf("refusing non-loopback listen address %q without ARDEA_ALLOW_REMOTE=1", addr)
		}
		if remote {
			token := strings.TrimSpace(os.Getenv("ARDEA_API_TOKEN"))
			if token == "" {
				return fmt.Errorf("refusing remote listen on %q without ARDEA_API_TOKEN set", addr)
			}
			s.token = token
		} else if token := strings.TrimSpace(os.Getenv("ARDEA_API_TOKEN")); token != "" {
			s.token = token
		}
	}
	ln, err := net.Listen(network, addr)
	if err != nil {
		return err
	}
	defer ln.Close()
	if network == "unix" {
		if err = os.Chmod(addr, 0600); err != nil {
			return err
		}
		s.socket, err = filepath.Abs(addr)
		if err != nil {
			return err
		}
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		s.cancel()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err = srv.Shutdown(shutdown)
		if err != nil {
			_ = srv.Close()
		}
		<-done
	}
	s.cancel()
	// The caller can close the service as soon as we return.
	s.writer.Lock()
	s.writer.Unlock()
	return err
}

type clientError struct{ error }

func invalid(msg string) error { return clientError{errors.New(msg)} }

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

type ScopeFields struct {
	Scope       model.Scope `json:"scope"`
	Tag         stringList  `json:"tag"`
	AnyTag      stringList  `json:"any_tag"`
	ExcludeTag  stringList  `json:"exclude_tag"`
	Profile     stringList  `json:"profile"`
	TagsAll     stringList  `json:"tags_all"`
	TagsAny     stringList  `json:"tags_any"`
	ExcludeTags stringList  `json:"exclude_tags"`
	Profiles    stringList  `json:"profiles"`
}

func (f ScopeFields) scope() model.Scope {
	s := f.Scope
	s.TagsAll = append(append(s.TagsAll, f.Tag...), f.TagsAll...)
	s.TagsAny = append(append(s.TagsAny, f.AnyTag...), f.TagsAny...)
	s.ExcludeTags = append(append(s.ExcludeTags, f.ExcludeTag...), f.ExcludeTags...)
	s.Profiles = append(append(s.Profiles, f.Profile...), f.Profiles...)
	return model.NormalizeScope(s)
}

func queryScope(q url.Values) model.Scope {
	return model.NormalizeScope(model.Scope{
		TagsAll:     append(append([]string{}, q["tag"]...), q["tags_all"]...),
		TagsAny:     append(append([]string{}, q["any_tag"]...), q["tags_any"]...),
		ExcludeTags: append(append([]string{}, q["exclude_tag"]...), q["exclude_tags"]...),
		Profiles:    append(append([]string{}, q["profile"]...), q["profiles"]...),
	})
}

func resolveScopedBookIDs(ctx context.Context, svc *service.Service, scope model.Scope, bookIDs []string) ([]string, error) {
	if scope.IsEmpty() {
		return bookIDs, nil
	}
	ids, err := svc.ResolveScope(ctx, scope)
	if err != nil {
		return nil, err
	}
	if len(bookIDs) == 0 {
		return ids, nil
	}
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	merged := []string{}
	for _, id := range bookIDs {
		if allowed[id] {
			merged = append(merged, id)
		}
	}
	return merged, nil
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	respond(w, status, map[string]string{"error": msg})
}

func decode[T any](r *http.Request, v *T) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return invalid(err.Error())
	}
	if v == nil || dec.Decode(new(any)) != io.EOF {
		return invalid("expected one JSON object")
	}
	return nil
}

// decodeOptional accepts an empty request body and leaves v at its zero value.
func decodeOptional[T any](r *http.Request, v *T) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return invalid(err.Error())
	}
	if v == nil || dec.Decode(new(any)) != io.EOF {
		return invalid("expected one JSON object")
	}
	return nil
}

func number(q url.Values, key string, fallback int) (int, error) {
	if !q.Has(key) {
		return fallback, nil
	}
	n, err := strconv.Atoi(q.Get(key))
	if err != nil || n < 0 {
		return 0, invalid("invalid " + key)
	}
	return n, nil
}

func boolean(q url.Values, key string) (bool, error) {
	if !q.Has(key) {
		return false, nil
	}
	v, err := strconv.ParseBool(q.Get(key))
	if err != nil {
		return false, invalid("invalid " + key)
	}
	return v, nil
}

func localOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	return u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
}

// Expose only public metadata. Doctor paths and lookup errors can reveal local commands.
func publicPlugin(p service.PluginStatus) map[string]any {
	return map[string]any{
		"id": p.ID, "name": p.Name, "description": p.Description, "version": p.Version,
		"source": p.Source, "processing": p.Processing, "enabled": p.Enabled,
		"config_status": p.ConfigStatus, "effective_processing": p.EffectiveProcessing, "has_settings": p.HasSettings,
		"extensions": p.Extensions, "capabilities": p.Capabilities, "timeout_sec": p.TimeoutSec,
		"allow_auto": p.AllowAuto, "library_granted": p.LibraryGranted,
		"ocr_fallback": p.OCRFallback, "ocr_target": p.OCRTarget,
		"by_profile": p.ByProfile, "by_ext": p.ByExt,
	}
}

// Handler shares build state across HTTP connections to this library.
func (s *Server) Handler() http.Handler {
	mux := s.buildMux()
	token := strings.TrimSpace(s.token)
	if token == "" {
		return mux
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		const prefix = "Bearer "
		if len(auth) <= len(prefix) || !strings.EqualFold(auth[:len(prefix)], prefix) ||
			subtle.ConstantTimeCompare([]byte(auth[len(prefix):]), []byte(token)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="ardea"`)
			fail(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Server) buildMux() http.Handler {
	type pagePNG []byte
	const doctorRoute = "POST /api/v1/plugins/{id}/doctor"
	const buildRoute = "POST /api/v1/build"
	const classificationRoute = "PUT /api/v1/books/{id}/classification"
	mux := http.NewServeMux()
	svc := s.svc
	route := func(pattern string, fn func(*http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if pattern == doctorRoute {
				if run, _ := strconv.ParseBool(r.URL.Query().Get("run")); run {
					fail(w, http.StatusForbidden, "plugin execution via HTTP doctor is forbidden")
					return
				}
			}
			importing := pattern == "POST /api/v1/books"
			readOnlyPost := pattern == "POST /api/v1/search"
			if !importing && !readOnlyPost && (r.Method == "POST" || r.Method == "PUT" || r.Method == "DELETE") {
				if !s.writer.TryLock() {
					w.Header().Set("Retry-After", "1")
					fail(w, 409, "library is busy")
					return
				}
				// A successful build transfers the lock to the background worker.
				if pattern != buildRoute {
					defer s.writer.Unlock()
				}
			}
			if pattern == "POST /api/v1/reindex" || pattern == "PUT /api/v1/config" || pattern == "POST /api/v1/config/import-magpie" || pattern == classificationRoute {
				s.stores.Lock()
				defer s.stores.Unlock()
			} else if !importing {
				s.stores.RLock()
				defer s.stores.RUnlock()
			}
			if pattern == "PUT /api/v1/config" || pattern == "POST /api/v1/config/import-magpie" {
				unlock, err := library.AcquireLock(r.Context(), svc.Lib.Root)
				if err != nil {
					fail(w, 409, err.Error())
					return
				}
				defer unlock()
			}
			result, err := fn(r)
			status := http.StatusOK
			if pattern == buildRoute {
				if err != nil {
					s.writer.Unlock()
				}
				status = http.StatusAccepted
			}
			if err != nil {
				switch {
				case errors.Is(err, os.ErrNotExist), errors.Is(err, sql.ErrNoRows):
					status = 404
				case errors.Is(err, service.ErrBookImportBusy), errors.Is(err, service.ErrConcurrentBookMutation):
					status = 409
				case errors.As(err, new(clientError)):
					status = 400
				default:
					status = 500
				}
				fail(w, status, err.Error())
				return
			}
			if data, ok := result.(pagePNG); ok {
				w.Header().Set("Content-Type", "image/png")
				w.Header().Set("Cache-Control", "no-store")
				_, _ = w.Write(data)
				return
			}
			respond(w, status, result)
		})
	}
	route("GET /api/v1/books/{id}/mindmap", func(r *http.Request) (any, error) {
		bk, err := svc.Meta.GetBook(r.Context(), r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return pipeline.LoadBookMindmap(svc.Lib, bk.BookID, bk.ActiveRevID)
	})
	route("GET /api/v1/books/{id}/matrix", func(r *http.Request) (any, error) {
		bk, err := svc.Meta.GetBook(r.Context(), r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		return pipeline.LoadBookMatrix(svc.Lib, bk.BookID, bk.ActiveRevID)
	})
	route("PUT /api/v1/books/{id}/lens", func(r *http.Request) (any, error) {
		var in struct {
			PrimaryLens          string                      `json:"primary_lens"`
			SecondaryLenses      []string                    `json:"secondary_lenses"`
			SectionLensOverrides []model.SectionLensOverride `json:"section_lens_overrides"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		primary := strings.ToLower(strings.TrimSpace(in.PrimaryLens))
		if primary != "" && !model.ValidReadingLens(primary) {
			return nil, invalid("invalid primary_lens")
		}
		var secondary []string
		for _, l := range in.SecondaryLenses {
			l = strings.ToLower(strings.TrimSpace(l))
			if l == "" {
				continue
			}
			if !model.ValidReadingLens(l) {
				return nil, invalid("invalid secondary_lens: " + l)
			}
			secondary = append(secondary, l)
		}
		overrides := make([]model.SectionLensOverride, 0, len(in.SectionLensOverrides))
		for _, ov := range in.SectionLensOverrides {
			ov.Lens = strings.ToLower(strings.TrimSpace(ov.Lens))
			if !model.ValidReadingLens(ov.Lens) {
				return nil, invalid("invalid section override lens: " + ov.Lens)
			}
			overrides = append(overrides, ov)
		}
		bookID := r.PathValue("id")
		cls, err := svc.SetBookLens(r.Context(), bookID, primary, secondary, overrides)
		if err != nil {
			return nil, err
		}
		return cls, nil
	})
	route("POST /api/v1/syntopical", func(r *http.Request) (any, error) {
		var in struct {
			pipeline.SyntopicalOptions
			Tag         stringList `json:"tag"`
			AnyTag      stringList `json:"any_tag"`
			ExcludeTag  stringList `json:"exclude_tag"`
			Profile     stringList `json:"profile"`
			TagsAll     stringList `json:"tags_all"`
			TagsAny     stringList `json:"tags_any"`
			ExcludeTags stringList `json:"exclude_tags"`
			Profiles    stringList `json:"profiles"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		opts := in.SyntopicalOptions
		sf := ScopeFields{
			Scope:       opts.Scope,
			Tag:         in.Tag,
			AnyTag:      in.AnyTag,
			ExcludeTag:  in.ExcludeTag,
			Profile:     in.Profile,
			TagsAll:     in.TagsAll,
			TagsAny:     in.TagsAny,
			ExcludeTags: in.ExcludeTags,
			Profiles:    in.Profiles,
		}
		if sc := sf.scope(); !sc.IsEmpty() {
			opts.Scope = sc
		}
		return s.engine().SyntopicalMatrix(r.Context(), opts)
	})
	route("GET /api/v1/impact", func(r *http.Request) (any, error) {
		if bid := strings.TrimSpace(r.URL.Query().Get("book_id")); bid != "" {
			return s.engine().ComputeBookImpact(r.Context(), bid)
		}
		return pipeline.ListPendingAlignments(svc.Lib)
	})
	route("GET /api/v1/books/{id}/pages/{page}", func(r *http.Request) (any, error) {
		page, err := strconv.Atoi(r.PathValue("page"))
		if err != nil || page < 1 {
			return nil, invalid("expected positive page number")
		}
		dpi := 150
		if raw := r.URL.Query().Get("dpi"); raw != "" {
			dpi, err = strconv.Atoi(raw)
			if err != nil {
				return nil, invalid("expected integer dpi")
			}
		}
		data, _, _, err := svc.RenderBookPage(r.Context(), r.PathValue("id"), page, dpi)
		if errors.Is(err, service.ErrInvalidBookPage) {
			return nil, invalid(err.Error())
		}
		return pagePNG(data), err
	})
	route("GET /api/v1/plugins", func(r *http.Request) (any, error) {
		items, err := svc.ListPlugins()
		if err != nil {
			return nil, errors.New("plugin registry unavailable")
		}
		out := make([]map[string]any, len(items))
		for i, item := range items {
			out[i] = publicPlugin(item)
		}
		return out, nil
	})
	route(doctorRoute, func(r *http.Request) (any, error) {
		reports, err := svc.DoctorPlugins(r.Context(), r.PathValue("id"), false)
		if err != nil {
			return nil, invalid("plugin diagnostics unavailable")
		}
		out := make([]map[string]any, len(reports))
		for i, report := range reports {
			item := publicPlugin(report.PluginStatus)
			item["ok"], item["ran"] = report.OK, false
			out[i] = item
		}
		return out, nil
	})
	route("GET /api/v1/health", func(r *http.Request) (any, error) {
		return map[string]string{"status": "ok", "library": svc.Lib.Config.Library.Name}, nil
	})
	route("GET /api/v1/library", s.libraryInfo)
	route("GET /api/v1/books", func(r *http.Request) (any, error) { return svc.Meta.ListBooks(r.Context()) })
	route("POST /api/v1/books", func(r *http.Request) (any, error) {
		var in struct {
			Path string
			service.AddOptions
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.Path) == "" {
			return nil, invalid("missing path")
		}
		path, err := s.externalPath(in.Path)
		if err != nil {
			return nil, err
		}
		in.AddOptions.FromAPI = true
		return svc.AddBook(r.Context(), path, in.AddOptions)
	})
	route("DELETE /api/v1/books/{id}", func(r *http.Request) (any, error) {
		return svc.RemoveBook(r.Context(), r.PathValue("id"))
	})
	route("PUT /api/v1/books/{id}/classification", func(r *http.Request) (any, error) {
		var in struct {
			Profile          string     `json:"profile"`
			Tags             stringList `json:"tags"`
			Tag              stringList `json:"tag"`
			ParserHint       string     `json:"parser_hint"`
			TagSource        string     `json:"tag_source"`
			SuggestedTags    stringList `json:"suggested_tags"`
			SuggestedProfile string     `json:"suggested_profile"`
			ClearTags        bool       `json:"clear_tags"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		tags := []string(in.Tags)
		if len(tags) == 0 {
			tags = append(tags, in.Tag...)
		}
		if in.ClearTags {
			tags = nil
		}
		id := r.PathValue("id")
		c := model.BookClassification{
			Profile:          in.Profile,
			Tags:             tags,
			ParserHint:       in.ParserHint,
			TagSource:        in.TagSource,
			SuggestedTags:    in.SuggestedTags,
			SuggestedProfile: in.SuggestedProfile,
		}
		if err := svc.SetBookClassification(r.Context(), id, c); err != nil {
			return nil, err
		}
		return svc.Meta.GetBook(r.Context(), id)
	})
	route("GET /api/v1/map", func(r *http.Request) (any, error) { return s.engine().LoadMap(r.Context()) })
	route("GET /api/v1/wiki", func(r *http.Request) (any, error) { return pipeline.ListWikiPages(svc.Lib) })
	route("GET /api/v1/wiki/{slug}", func(r *http.Request) (any, error) { return pipeline.ReadWikiPage(svc.Lib, r.PathValue("slug")) })
	route("PUT /api/v1/wiki/{slug}", s.editWiki)
	route("POST /api/v1/wiki/{slug}/rebuild", func(r *http.Request) (any, error) {
		return s.engine().RebuildWikiPage(r.Context(), r.PathValue("slug"))
	})
	route("GET /api/v1/read", func(r *http.Request) (any, error) {
		q := r.URL.Query()
		window, err := number(q, "window", -1)
		if err != nil {
			return nil, err
		}
		ref := q.Get("ref")
		if ref == "" {
			return nil, invalid("missing ref")
		}
		if _, seq, ok := strings.Cut(ref, ":"); ok {
			if _, err := strconv.Atoi(seq); err != nil {
				return nil, invalid("invalid book:seq reference")
			}
		}
		return svc.Read(r.Context(), ref, window)
	})
	route("GET /api/v1/anchors/{id}", func(r *http.Request) (any, error) { return svc.Read(r.Context(), r.PathValue("id"), 1) })
	searchHandler := func(r *http.Request) (any, error) {
		q := r.URL.Query()
		if q.Has("mode") {
			return nil, invalid("search mode is not supported")
		}
		limit, err := number(q, "limit", 20)
		if err != nil {
			return nil, err
		}
		expand, err := boolean(q, "expand")
		if err != nil {
			return nil, err
		}
		explain, err := boolean(q, "explain")
		if err != nil {
			return nil, err
		}
		var in struct {
			ScopeFields
			Q       string     `json:"q"`
			Query   string     `json:"query"`
			BookIDs []string   `json:"book_ids"`
			Book    stringList `json:"book"`
			Genres  []string   `json:"genres"`
			Genre   stringList `json:"genre"`
			Limit   *int       `json:"limit"`
			Expand  *bool      `json:"expand"`
			Explain *bool      `json:"explain"`
		}
		if r.Body != nil {
			if err := decodeOptional(r, &in); err != nil {
				return nil, err
			}
		}
		queryText := q.Get("q")
		if strings.TrimSpace(queryText) == "" {
			queryText = in.Q
		}
		if strings.TrimSpace(queryText) == "" {
			queryText = in.Query
		}
		if strings.TrimSpace(queryText) == "" {
			return nil, invalid("missing q")
		}
		if in.Limit != nil {
			if *in.Limit < 0 {
				return nil, invalid("invalid limit")
			}
			limit = *in.Limit
		}
		if in.Expand != nil {
			expand = *in.Expand
		}
		if in.Explain != nil {
			explain = *in.Explain
		}
		bookIDs := append([]string{}, q["book"]...)
		bookIDs = append(bookIDs, in.BookIDs...)
		bookIDs = append(bookIDs, in.Book...)
		genres := append([]string{}, q["genre"]...)
		genres = append(genres, in.Genres...)
		genres = append(genres, in.Genre...)
		sc := queryScope(q)
		bodyScope := in.scope()
		sc = model.NormalizeScope(model.Scope{
			BookIDs:     append(sc.BookIDs, bodyScope.BookIDs...),
			TagsAll:     append(sc.TagsAll, bodyScope.TagsAll...),
			TagsAny:     append(sc.TagsAny, bodyScope.TagsAny...),
			ExcludeTags: append(sc.ExcludeTags, bodyScope.ExcludeTags...),
			Profiles:    append(sc.Profiles, bodyScope.Profiles...),
		})
		return svc.Search(r.Context(), storage.SearchQuery{
			Query: queryText, BookIDs: bookIDs, Genres: genres, Scope: sc, Limit: limit, Expand: expand, Explain: explain,
		})
	}
	route("GET /api/v1/search", searchHandler)
	route("POST /api/v1/search", searchHandler)
	route("POST /api/v1/query", func(r *http.Request) (any, error) {
		var in struct {
			ScopeFields
			Question  string   `json:"question"`
			BookIDs   []string `json:"book_ids"`
			Save      bool     `json:"save"`
			SaveSlug  string   `json:"save_slug"`
			PageType  string   `json:"page_type"`
			MaxWindow int      `json:"max_window"`
		}
		if err := decode(r, &in); err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.Question) == "" || in.MaxWindow < 0 {
			return nil, invalid("invalid question or max_window")
		}
		return s.engine().Query(r.Context(), pipeline.QueryOptions{
			Question: in.Question, BookIDs: in.BookIDs, Scope: in.scope(), Save: in.Save, SaveSlug: in.SaveSlug,
			PageType: in.PageType, MaxWindow: in.MaxWindow,
		})
	})
	route(buildRoute, s.startBuild)
	route("POST /api/v1/export", func(r *http.Request) (any, error) {
		return s.handleExport(r, "")
	})
	route("POST /api/v1/export/{format}", func(r *http.Request) (any, error) {
		return s.handleExport(r, r.PathValue("format"))
	})
	route("POST /api/v1/lint", func(r *http.Request) (any, error) {
		var opts pipeline.LintOptions
		if err := decodeOptional(r, &opts); err != nil {
			return nil, err
		}
		return s.engine().Lint(r.Context(), opts)
	})
	route("POST /api/v1/reindex", s.reindex)
	route("GET /api/v1/jobs", func(r *http.Request) (any, error) {
		limit, err := number(r.URL.Query(), "limit", 0)
		if err != nil {
			return nil, err
		}
		return svc.Meta.ListJobs(r.Context(), limit)
	})
	route("GET /api/v1/jobs/{id}", func(r *http.Request) (any, error) { return svc.Meta.GetJob(r.Context(), r.PathValue("id")) })
	mux.HandleFunc("GET /api/v1/jobs/{id}/events", s.events)
	route("GET /api/v1/config", func(r *http.Request) (any, error) { return publicConfig(svc.Lib.Config), nil })
	route("PUT /api/v1/config", s.updateConfig)
	route("GET /api/v1/config/magpie", s.discoverMagpie)
	route("POST /api/v1/config/import-magpie", s.importMagpie)
	route("POST /api/v1/config/test", s.testConfig)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Add("Vary", "Origin")
		if origin := r.Header.Get("Origin"); origin != "" {
			if !localOrigin(origin) {
				fail(w, 403, "origin denied")
				return
			}
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "Content-Type")
		}
		if r.Method == "OPTIONS" {
			w.WriteHeader(204)
			return
		}
		if handler, pattern := mux.Handler(r); pattern == "" {
			// Preserve ServeMux's Allow header while replacing its text error.
			handler.ServeHTTP(errorWriter{w}, r)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 16<<20)
		mux.ServeHTTP(w, r)
	})
}

type errorWriter struct{ http.ResponseWriter }

func (w errorWriter) WriteHeader(status int)      { fail(w.ResponseWriter, status, http.StatusText(status)) }
func (w errorWriter) Write(p []byte) (int, error) { return len(p), nil }

func publicConfig(cfg model.LibraryConfig) model.LibraryConfig {
	cfg.LLM.APIKey = ""
	cfg.Plugins = nil
	return cfg
}

func (s *Server) libraryInfo(r *http.Request) (any, error) {
	v := s.svc
	books, err := v.Meta.ListBooks(r.Context())
	if err != nil {
		return nil, err
	}
	concepts, err := v.Meta.ListConcepts(r.Context())
	if err != nil {
		return nil, err
	}
	pages, err := pipeline.ListWikiPages(v.Lib)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"config": publicConfig(v.Lib.Config), "book_count": len(books), "concept_count": len(concepts), "wiki_count": len(pages),
		"curation": map[string]any{"aliases": v.Lib.Aliases.Aliases, "merges": v.Lib.Merges, "pins": v.Lib.Pins, "books": v.Lib.Books, "taxonomy": v.Lib.Taxonomy},
	}, nil
}

func replace(dir, path string, data []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tmp := ".ardea-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return root.Rename(tmp, path)
}

func (s *Server) editWiki(r *http.Request) (any, error) {
	var in struct{ Markdown *string }
	if err := decode(r, &in); err != nil {
		return nil, err
	}
	if in.Markdown == nil {
		return nil, invalid("missing markdown")
	}
	lib := s.svc.Lib
	unlock, err := library.AcquireLock(r.Context(), lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()
	old, err := pipeline.ReadWikiPage(lib, r.PathValue("slug"))
	if err != nil {
		return nil, err
	}
	// ParsePage treats an unclosed frontmatter block as plain Markdown.
	raw := strings.ReplaceAll(*in.Markdown, "\r\n", "\n")
	if strings.HasPrefix(raw, "---\n") && !strings.Contains(raw[4:], "\n---\n") {
		return nil, invalid("unclosed frontmatter")
	}
	page, err := wiki.ParsePage(old.RelPath, *in.Markdown)
	if err != nil {
		return nil, invalid(err.Error())
	}
	if page.Slug != old.Slug {
		return nil, invalid("cannot change page slug")
	}
	rendered, err := wiki.RenderHumanEditedPage(old, page.Frontmatter, page.Body)
	if err != nil {
		return nil, err
	}
	page, err = wiki.ParsePage(old.RelPath, rendered)
	if err != nil {
		return nil, err
	}
	if err := replace(lib.WikiDir(), page.RelPath, []byte(page.RawMarkdown)); err != nil {
		return nil, err
	}
	if err := pipeline.SyncWikiPage(r.Context(), s.svc.Meta, page); err != nil {
		_ = wiki.MarkPendingWikiSync(lib, page.RelPath)
		return nil, err
	}
	return page, nil
}

// Service.Open constructs the provider and parser registry once. Changes to
// those settings take effect when the service is reopened.
func (s *Server) updateConfig(r *http.Request) (any, error) {
	lib := s.svc.Lib
	path := filepath.Join(lib.Root, "ardea.toml")
	// Start with disk values so environment secrets never enter ardea.toml.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg model.LibraryConfig
	if err = toml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	credPath := filepath.Join(lib.Root, ".ardea.credentials.toml")
	var stored struct {
		LLM struct {
			APIKey string `toml:"api_key"`
		} `toml:"llm"`
	}
	if credData, credErr := os.ReadFile(credPath); credErr == nil {
		if err = toml.Unmarshal(credData, &stored); err != nil {
			return nil, err
		}
	} else if !errors.Is(credErr, os.ErrNotExist) {
		return nil, credErr
	}
	llmKey := cfg.LLM.APIKey
	if stored.LLM.APIKey != "" {
		llmKey = stored.LLM.APIKey
	}
	oldLLMProv, oldLLMBase, oldLLMEnv := cfg.LLM.Provider, cfg.LLM.BaseURL, cfg.LLM.APIKeyEnv
	cfg.LLM.APIKey = ""
	cfg.LLM.APIKeyEnv = ""
	// Decode into fresh maps so a request cannot mutate legacy commands in place.
	legacy := cfg.Plugins
	cfg.Plugins = nil
	if err = decode(r, &cfg); err != nil {
		return nil, err
	}
	cfg.Plugins = legacy
	if sameProviderEndpoint(oldLLMProv, oldLLMBase, cfg.LLM.Provider, cfg.LLM.BaseURL) {
		if cfg.LLM.APIKey == "" && cfg.LLM.APIKeyEnv == "" {
			cfg.LLM.APIKey = llmKey
			cfg.LLM.APIKeyEnv = oldLLMEnv
		} else if cfg.LLM.APIKey == "" && cfg.LLM.APIKeyEnv == oldLLMEnv {
			cfg.LLM.APIKey = llmKey
		}
	} else if oldLLMEnv != "" && cfg.LLM.APIKeyEnv == oldLLMEnv {
		cfg.LLM.APIKeyEnv = ""
	}
	if err = configimport.SaveConfigAtomic(lib.Root, cfg); err != nil {
		return nil, err
	}
	if err = s.svc.ReloadLibraryConfig(); err != nil {
		return nil, err
	}
	return publicConfig(s.svc.Lib.Config), nil
}

func sameProviderEndpoint(oldProv, oldBase, newProv, newBase string) bool {
	if !strings.EqualFold(strings.TrimSpace(oldProv), strings.TrimSpace(newProv)) {
		return false
	}
	return normalizeEndpointURL(oldBase) == normalizeEndpointURL(newBase)
}

func normalizeEndpointURL(raw string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return trimmed
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	return strings.TrimRight(u.String(), "/")
}

func (s *Server) discoverMagpie(r *http.Request) (any, error) {
	dir := r.URL.Query().Get("dir")
	snap, err := s.externalMagpie(dir)
	if err != nil {
		return nil, err
	}
	// APIKey fields have json:"-", so only redacted boolean has_key is serialized.
	return snap, nil
}

func (s *Server) importMagpie(r *http.Request) (any, error) {
	var req struct {
		SourceID    string `json:"source_id"`
		FastModel   string `json:"fast_model"`
		StrongModel string `json:"strong_model"`
		Dir         string `json:"dir"`
	}
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	snap, err := s.externalMagpie(req.Dir)
	if err != nil {
		return nil, err
	}
	src, err := snap.FindSource(req.SourceID)
	if err != nil {
		return nil, err
	}
	// Load disk config + credentials directly so environment secrets are not persisted into credentials file.
	diskData, err := os.ReadFile(filepath.Join(s.svc.Lib.Root, "ardea.toml"))
	if err != nil {
		return nil, err
	}
	var cfg model.LibraryConfig
	if err := toml.Unmarshal(diskData, &cfg); err != nil {
		return nil, err
	}
	if credData, credErr := os.ReadFile(filepath.Join(s.svc.Lib.Root, ".ardea.credentials.toml")); credErr == nil {
		var creds struct {
			LLM struct {
				APIKey string `toml:"api_key"`
			} `toml:"llm"`
		}
		if err := toml.Unmarshal(credData, &creds); err != nil {
			return nil, err
		}
		if creds.LLM.APIKey != "" {
			cfg.LLM.APIKey = creds.LLM.APIKey
		}
	} else if !errors.Is(credErr, os.ErrNotExist) {
		return nil, credErr
	}
	configimport.ApplyMagpieSource(&cfg, src, req.FastModel, req.StrongModel)
	if err := configimport.SaveConfigAtomic(s.svc.Lib.Root, cfg); err != nil {
		return nil, err
	}
	if err := s.svc.ReloadLibraryConfig(); err != nil {
		return nil, err
	}
	return publicConfig(s.svc.Lib.Config), nil
}

func (s *Server) testConfig(r *http.Request) (any, error) {
	var req struct {
		Model string `json:"model"`
	}
	_ = decode(r, &req)
	modelName := strings.TrimSpace(req.Model)
	if modelName == "" {
		modelName = s.svc.Lib.Config.LLM.FastModel
	}
	dur, reply, err := llm.ProbeConnection(r.Context(), s.svc.Provider, modelName)
	if err != nil {
		return map[string]any{
			"ok":         false,
			"model":      modelName,
			"latency_ms": dur.Milliseconds(),
			"error":      err.Error(),
		}, nil
	}
	return map[string]any{
		"ok":         true,
		"model":      modelName,
		"latency_ms": dur.Milliseconds(),
		"reply":      reply,
	}, nil
}

// Reindex removes .ardea, which may also contain the live listener.
func (s *Server) reindex(r *http.Request) (result any, err error) {
	var opts struct{}
	if err = decodeOptional(r, &opts); err != nil {
		return nil, err
	}
	dir := filepath.Join(s.svc.Lib.Root, ".ardea")
	if strings.HasPrefix(s.socket, dir+string(os.PathSeparator)) {
		tmp := filepath.Join(s.svc.Lib.Root, ".api-"+rand.Text())
		if err = os.Rename(s.socket, tmp); err != nil {
			return nil, err
		}
		defer func() {
			if mkdirErr := os.MkdirAll(filepath.Dir(s.socket), 0700); mkdirErr != nil {
				err = errors.Join(err, mkdirErr)
				return
			}
			err = errors.Join(err, os.Rename(tmp, s.socket))
		}()
	}
	s.latest.Store(nil)
	return s.svc.Reindex(r.Context())
}

// Keep the latest progress and terminal event. Slow clients can skip intermediate
// updates without blocking the pipeline or losing the final result.
type stream struct {
	id                 string
	mu                 sync.Mutex
	progress, terminal string
	changed            chan struct{}
}

func (b *stream) publish(kind string, data any) {
	raw, _ := json.Marshal(data)
	event := fmt.Sprintf("event: %s\ndata: %s\n\n", kind, raw)
	b.mu.Lock()
	defer b.mu.Unlock()
	if kind == "progress" {
		b.progress = event
	} else {
		b.terminal = event
	}
	close(b.changed)
	b.changed = make(chan struct{})
}

func (s *Server) handleExport(r *http.Request, pathFormat string) (any, error) {
	var in struct {
		ScopeFields
		Format  string     `json:"format"`
		OutDir  string     `json:"out_dir"`
		BookIDs []string   `json:"book_ids"`
		Tag2    stringList `json:"tags"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return nil, err
	}
	format := strings.ToLower(strings.TrimSpace(pathFormat))
	if format == "" {
		format = strings.ToLower(strings.TrimSpace(in.Format))
	}
	if format == "" {
		format = "obsidian"
	}
	outDir := strings.TrimSpace(in.OutDir)
	if outDir == "" {
		outDir = filepath.Join(s.svc.Lib.Root, "export", format)
	}
	destination, err := s.externalPath(outDir)
	if err != nil {
		return nil, err
	}
	scopeVal := in.scope()
	// "tags" is an alias for "tag" for client convenience.
	if len(in.Tag2) > 0 {
		scopeVal = model.NormalizeScope(model.Scope{
			BookIDs:     scopeVal.BookIDs,
			TagsAll:     append(scopeVal.TagsAll, []string(in.Tag2)...),
			TagsAny:     scopeVal.TagsAny,
			ExcludeTags: scopeVal.ExcludeTags,
			Profiles:    scopeVal.Profiles,
		})
	}
	resolved, err := resolveScopedBookIDs(r.Context(), s.svc, scopeVal, in.BookIDs)
	if err != nil {
		return nil, err
	}
	var exportOpts []any
	if !scopeVal.IsEmpty() || in.BookIDs != nil {
		if resolved == nil {
			resolved = []string{}
		}
		exportOpts = append(exportOpts, export.ExportOptions{BookIDs: resolved})
	}
	var result *export.ExportResult
	switch format {
	case "obsidian", "md":
		result, err = export.ExportObsidian(r.Context(), s.svc.Lib, s.svc.Meta, destination, exportOpts...)
	case "html":
		result, err = export.ExportHTML(r.Context(), s.svc.Lib, s.svc.Meta, destination, exportOpts...)
	default:
		return nil, invalid("unsupported export format")
	}
	if err != nil {
		return nil, err
	}
	// Keep the client-facing path even when the OS resolves a directory alias.
	result.OutDir = outDir
	return result, nil
}

func (s *Server) startBuild(r *http.Request) (any, error) {
	// Accept both Go field names and snake_case clients.
	var in struct {
		pipeline.BuildOptions
		ScopeFields
		Budget *float64 `json:"budget_usd"`
		Dry    *bool    `json:"dry_run"`
		Books  []string `json:"book_ids"`
		Force  *bool    `json:"force_rebuild"`
	}
	if err := decodeOptional(r, &in); err != nil {
		return nil, err
	}
	opts := in.BuildOptions
	if in.Budget != nil {
		opts.BudgetUSD = *in.Budget
	}
	if in.Dry != nil {
		opts.DryRun = *in.Dry
	}
	if in.Books != nil {
		opts.BookIDs = in.Books
	}
	if in.Force != nil {
		opts.ForceRebuild = *in.Force
	}
	if scopeVal := in.scope(); !scopeVal.IsEmpty() {
		resolved, err := resolveScopedBookIDs(r.Context(), s.svc, scopeVal, opts.BookIDs)
		if err != nil {
			return nil, err
		}
		if len(resolved) == 0 {
			return nil, invalid("no books match scope")
		}
		opts.BookIDs = resolved
	}
	if opts.Mode == "" {
		opts.Mode = s.svc.Lib.Config.Build.DefaultMode
	}
	if opts.Mode == "" {
		opts.Mode = "full"
	}
	switch strings.ToLower(strings.TrimSpace(opts.Mode)) {
	case "inspect", "full", "deep", "preview":
	default:
		return nil, invalid("invalid build options")
	}
	if opts.BudgetUSD < 0 || opts.Concurrency < 0 {
		return nil, invalid("invalid build options")
	}
	now := time.Now().UTC()
	job := model.Job{JobID: "build_" + rand.Text(), Kind: "build", Status: model.JobRunning, Mode: opts.Mode, BudgetUSD: opts.BudgetUSD, CreatedAt: now, UpdatedAt: now}
	if err := s.svc.Meta.UpsertJob(r.Context(), &job); err != nil {
		return nil, err
	}
	b := &stream{id: job.JobID, changed: make(chan struct{})}
	s.latest.Store(b)
	go s.runBuild(b, job, opts)
	return map[string]string{"job_id": job.JobID}, nil
}

func (s *Server) runBuild(b *stream, job model.Job, opts pipeline.BuildOptions) {
	defer s.writer.Unlock()
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	var progMu sync.Mutex
	var saveErr error
	opts.ProgressFn = func(stage string, done, total int, msg string) {
		progMu.Lock()
		job.DoneItems, job.TotalItems, job.UpdatedAt = done, total, time.Now().UTC()
		if saveErr == nil {
			saveErr = s.svc.Meta.UpsertJob(ctx, &job)
			if saveErr != nil {
				cancel()
			}
		}
		progMu.Unlock()
		b.publish("progress", map[string]any{"job_id": job.JobID, "stage": stage, "done": done, "total": total, "message": msg})
	}
	result, err := s.engine().RunBuild(ctx, opts)
	if result != nil {
		job.SpentUSD = result.SpentUSD
	}
	job.Status = model.JobCompleted
	if err = errors.Join(err, saveErr); err != nil {
		job.Status = model.JobFailed
		if s.ctx.Err() != nil {
			job.Status = model.JobCanceled
		}
		job.ErrorMsg = err.Error()
	}
	job.UpdatedAt = time.Now().UTC()
	if err = s.svc.Meta.UpsertJob(context.WithoutCancel(ctx), &job); err != nil {
		job.Status = model.JobFailed
		job.ErrorMsg = err.Error()
	}
	b.publish("done", struct {
		model.Job
		Result *pipeline.BuildResult `json:"result,omitempty"`
	}{job, result})
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	b := s.latest.Load()
	if b == nil || b.id != id {
		s.stores.RLock()
		job, err := s.svc.Meta.GetJob(r.Context(), id)
		s.stores.RUnlock()
		if errors.Is(err, sql.ErrNoRows) {
			fail(w, 404, "job not found")
			return
		}
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		if job.Status == model.JobRunning || job.Status == model.JobPending {
			fail(w, 409, "no active stream for job")
			return
		}
		b = &stream{changed: make(chan struct{})}
		b.publish("done", job)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	last := ""
	for {
		b.mu.Lock()
		progress, terminal, changed := b.progress, b.terminal, b.changed
		b.mu.Unlock()
		if progress != last {
			if _, err := io.WriteString(w, progress); err != nil {
				return
			}
			last = progress
		}
		if terminal != "" {
			_, _ = io.WriteString(w, terminal)
			return
		}
		if rc.Flush() != nil {
			return
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		}
	}
}
