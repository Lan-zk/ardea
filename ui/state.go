package ui

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/wiki"
	"github.com/Lan-zk/ardea/ui/views"
	v "github.com/vivaui/viva/ui"
)

// LibraryEntry represents one library group in the left Codex-style sidebar.
type LibraryEntry struct {
	Dir      string
	Name     string
	Expanded bool
	Active   bool
}

type uiState struct {
	active      string // "library" | "wiki" | "map" | "outputs" | "health" | "reader" | "thread" | "onboarding" | "settings"
	sidebarOpen bool
	openTabs    []string
	status      string
	tok         views.Tokens
	statePath   string

	libraries []LibraryEntry
	workspace views.WorkspaceData
	wikiPages map[string]*model.WikiPage

	library        views.LibraryViewState
	wiki           views.WikiViewState
	mapState       views.MapViewState
	outputs        views.OutputsViewState
	health         views.HealthViewState
	reader         views.ReaderViewState
	thread         views.ThreadViewState
	onboarding     views.OnboardingState
	settings       views.SettingsViewState
	inspector      views.InspectorState
	inspectorSplit v.SplitterState
	palette        views.PaletteState
	toasts         v.Toaster
	updater        updaterState
}

func newUIState(lib *library.Library) uiState {
	sp, _ := library.DefaultDesktopStatePath()
	ds, _ := library.LoadDesktopState(sp)

	density := ds.Density
	if density == "" {
		density = "comfortable"
	}
	fontSize := ds.FontSize
	if fontSize < 11 || fontSize > 18 {
		fontSize = 13
	}
	viewMode := ds.LibraryViewMode
	if viewMode == "" {
		viewMode = "shelf"
	}

	var tok views.Tokens
	if ds.DarkMode {
		tok = views.DarkTokens(density, fontSize)
	} else {
		tok = views.LightTokens(density, fontSize)
	}

	st := uiState{
		active:      "library",
		sidebarOpen: true,
		openTabs:    []string{"library", "wiki", "outputs"},
		status:      "就绪",
		tok:         tok,
		statePath:   sp,
		wikiPages: map[string]*model.WikiPage{},
		library: views.LibraryViewState{
			ViewMode: viewMode,
		},
		wiki: views.WikiViewState{
			TypeFilter: "all",
		},
		mapState: views.MapViewState{
			Zoom:       1,
			TypeFilter: "all",
		},
		outputs: views.OutputsViewState{
			FilterKind: "all",
		},
		health: views.HealthViewState{
			BuildMode: "preview",
			VectorOK:  true,
		},
		reader: views.ReaderViewState{
			Window: 2,
		},
		thread: views.ThreadViewState{
			Title:      "新对话",
			OutputMode: "chat",
		},
		onboarding: views.OnboardingState{
			Step: 1,
		},
		settings: views.SettingsViewState{
			Category:          "general",
			DarkMode:          ds.DarkMode,
			Density:           density,
			FontSize:          v.SliderState{Value: fontSize},
			AppVersion:        AppVersion,
			AppDisplayVersion: AppDisplayVersion,
		},
		updater: updaterState{
			status: "idle",
		},
		inspector: views.InspectorState{
			Tab: "source",
		},
		inspectorSplit: v.SplitterState{
			Pos:   760,
			Ratio: 0.70,
		},
	}

	if lib != nil {
		st.applyLibraryConfig(lib)
	}
	return st
}

func (st *uiState) applyLibraryConfig(lib *library.Library) {
	if lib == nil {
		return
	}
	st.library.LibraryDir = lib.Root
	st.library.LibraryName = filepath.Base(lib.Root)
	st.onboarding.LibraryDir = lib.Root
	st.onboarding.HasModels = strings.TrimSpace(lib.Config.LLM.StrongModel) != "" &&
		strings.TrimSpace(lib.Config.Embedding.Model) != ""

	st.settings.LibraryDir = lib.Root
	st.settings.ChatProvider = lib.Config.LLM.Provider
	st.settings.ChatBaseURL = lib.Config.LLM.BaseURL
	st.settings.ChatModel = lib.Config.LLM.StrongModel
	st.settings.FastModel = lib.Config.LLM.FastModel
	st.settings.StrongModel = lib.Config.LLM.StrongModel
	st.settings.AuditModel = lib.Config.LLM.AuditModel
	st.settings.Temperature = v.SliderState{Value: float32(lib.Config.LLM.Temperature)}
	st.settings.MaxConcurrency = fmt.Sprintf("%d", maxInt(lib.Config.LLM.MaxConcurrency, 4))
	st.settings.CacheEnabled = lib.Config.LLM.CacheEnabled
	if st.settings.ChatModel == "" {
		st.settings.ChatModel = lib.Config.LLM.FastModel
	}
	st.settings.EmbedProvider = lib.Config.Embedding.Provider
	st.settings.EmbedBaseURL = lib.Config.Embedding.BaseURL
	st.settings.EmbedModel = lib.Config.Embedding.Model
	st.settings.DefaultMode = lib.Config.Build.DefaultMode
	if st.settings.DefaultMode == "" {
		st.settings.DefaultMode = "preview"
	}
	if lib.Config.Build.SectionMaxRune > 0 {
		st.settings.MaxPageTokens = fmt.Sprintf("%d", lib.Config.Build.SectionMaxRune)
	}
	if lib.Config.Build.DefaultBudget > 0 {
		st.settings.BudgetUSD = fmt.Sprintf("%.2f", lib.Config.Build.DefaultBudget)
	}
	if st.settings.ExportDir == "" {
		st.settings.ExportDir = filepath.Join(lib.Root, "export")
	}
	var pts []model.PageTypeSchema
	for _, pt := range lib.PageTypes {
		pts = append(pts, pt)
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].Type < pts[j].Type })
	st.settings.PageTypes = pts
	if snap, err := configimport.DiscoverMagpie(""); err == nil && snap != nil {
		st.settings.MagpieSources = snap.Sources
	}
}

func (a *App) refreshTheme() {
	density := a.m.settings.Density
	if density == "" {
		density = "comfortable"
	}
	fs := a.m.settings.FontSize.Value
	if fs < 11 || fs > 18 {
		fs = 13
	}
	if a.m.settings.DarkMode {
		a.m.tok = views.DarkTokens(density, fs)
	} else {
		a.m.tok = views.LightTokens(density, fs)
	}
	a.theme = views.BuildTheme(a.m.tok, density)
}

func (a *App) persistPrefs() {
	if strings.TrimSpace(a.m.statePath) == "" {
		return
	}
	_ = library.SaveDesktopPrefs(a.m.statePath, func(ds *library.DesktopState) {
		ds.DarkMode = a.m.settings.DarkMode
		ds.Density = a.m.settings.Density
		ds.FontSize = a.m.settings.FontSize.Value
		ds.LibraryViewMode = a.m.library.ViewMode
	})
}

func (a *App) refreshAll() {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	ctx := context.Background()
	lib := a.svc.Lib
	a.m.applyLibraryConfig(lib)
	a.m.workspace = views.LoadWorkspaceData(lib.Root)

	// Load libraries list for the Codex-style sidebar, filtering stale or temp-dir entries.
	ds, _ := library.LoadDesktopState(a.m.statePath)
	seen := map[string]bool{}
	var libs []LibraryEntry
	tmpDir := filepath.Clean(os.TempDir())
	addLib := func(dir string, active bool) {
		dir = filepath.Clean(strings.TrimSpace(dir))
		if dir == "" || dir == "." || seen[dir] {
			return
		}
		if !active {
			if strings.HasPrefix(dir, tmpDir) || strings.Contains(dir, "/var/folders/") {
				return
			}
			if _, err := os.Stat(filepath.Join(dir, "ardea.toml")); err != nil {
				return
			}
		}
		seen[dir] = true
		libs = append(libs, LibraryEntry{
			Dir:      dir,
			Name:     filepath.Base(dir),
			Expanded: active,
			Active:   active,
		})
	}
	addLib(lib.Root, true)
	for _, r := range ds.RecentLibraries {
		addLib(r, false)
	}
	a.m.libraries = libs

	// Load books.
	books, _ := a.svc.Meta.ListBooks(ctx)
	var cards []views.BookCard
	for _, b := range books {
		secs, _ := a.svc.Meta.ListSections(ctx, b.BookID, b.ActiveRevID)
		anchors, _ := a.svc.Meta.ListAnchorsByBook(ctx, b.BookID)
		cards = append(cards, views.BookCard{
			ID:        b.BookID,
			Title:     b.Title,
			Author:    b.Author,
			Format:    b.Format,
			Lang:      b.Language,
			Sections:  len(secs),
			WikiCount: len(anchors),
			Indexed:   b.ActiveRevID != "",
		})
	}
	a.m.library.Books = cards
	a.m.onboarding.HasBooks = len(cards) > 0

	// Ensure default reader book if none selected.
	if a.m.reader.BookID == "" && len(cards) > 0 {
		a.loadReaderBook(cards[0].ID, "", "")
	}

	// Load Wiki pages from disk.
	a.loadWikiDirectory()

	// Load Map tree.
	a.loadMapTree(ctx)

	// Sync Outputs view.
	a.m.outputs.Items = a.m.workspace.Outputs
	if a.m.outputs.SelectedID == "" && len(a.m.outputs.Items) > 0 {
		a.m.outputs.SelectedID = a.m.outputs.Items[0].ID
	}

	// Sync active Thread.
	if len(a.m.workspace.Threads) > 0 {
		var cur *views.Thread
		for i := range a.m.workspace.Threads {
			if a.m.workspace.Threads[i].ID == a.m.thread.ThreadID {
				cur = &a.m.workspace.Threads[i]
				break
			}
		}
		if cur == nil {
			cur = &a.m.workspace.Threads[0]
		}
		a.m.thread.ThreadID = cur.ID
		a.m.thread.Title = cur.Title
		a.m.thread.Messages = cur.Messages
	}

	// Check VectorSpace health.
	if err := a.svc.VerifyVectorSpace(); err != nil {
		a.m.health.VectorOK = false
		a.m.health.VectorMessage = err.Error()
	} else {
		a.m.health.VectorOK = true
		exp := a.svc.ExpectedVectorSpace()
		a.m.health.VectorMessage = fmt.Sprintf("向量模型一致：%s (%s)", exp.Model, exp.Provider)
	}

	// Refresh Command Palette index.
	a.rebuildPaletteResults()
}

func (a *App) loadWikiDirectory() {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	wikiDir := a.svc.Lib.WikiDir()
	a.m.wikiPages = map[string]*model.WikiPage{}
	var items []views.WikiItem

	_ = filepath.WalkDir(wikiDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		rel, err := filepath.Rel(wikiDir, path)
		if err != nil {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		pg, err := wiki.ParsePage(filepath.ToSlash(rel), string(raw))
		if err != nil {
			return nil
		}
		a.m.wikiPages[pg.Slug] = pg
		cites := wiki.ExtractAnchorIDs(pg.Body)
		status := "active"
		if strings.Contains(strings.ToLower(pg.Frontmatter.BuildFingerprint), "preview") {
			status = "preview"
		}
		items = append(items, views.WikiItem{
			Slug:      pg.Slug,
			Title:     pg.Frontmatter.Title,
			PageType:  pg.Frontmatter.PageType,
			Status:    status,
			Locked:    pg.Frontmatter.Locked,
			CiteCount: len(cites),
		})
		return nil
	})
	sort.Slice(items, func(i, j int) bool { return items[i].Slug < items[j].Slug })
	a.m.wiki.Items = items
	if a.m.wiki.Slug == "" && len(items) > 0 {
		a.selectWikiPage(items[0].Slug)
	} else if a.m.wiki.Slug != "" {
		a.selectWikiPage(a.m.wiki.Slug)
	}
}

func (a *App) selectWikiPage(slug string) {
	pg, ok := a.m.wikiPages[slug]
	if !ok {
		return
	}
	a.m.wiki.Slug = pg.Slug
	a.m.wiki.Title = pg.Frontmatter.Title
	a.m.wiki.PageType = pg.Frontmatter.PageType
	a.m.wiki.Locked = pg.Frontmatter.Locked
	a.m.wiki.Preview = strings.Contains(strings.ToLower(pg.Frontmatter.BuildFingerprint), "preview")
	a.m.wiki.Markdown = pg.Body
	a.m.wiki.EditBody = pg.Body
	a.m.wiki.Editing = false
	a.m.wiki.Backlinks = wiki.ExtractWikiLinks(pg.Body)
	if a.m.wiki.Preview {
		a.m.wiki.Status = "preview"
	} else {
		a.m.wiki.Status = "active"
	}

	_, sections := wiki.SplitSections(pg.Body)
	var paras []views.WikiParagraph
	if len(sections) == 0 && strings.TrimSpace(pg.Body) != "" {
		paras = append(paras, views.WikiParagraph{
			Kind:  "neutral",
			Text:  strings.TrimSpace(pg.Body),
			Cites: wiki.ExtractAnchorIDs(pg.Body),
		})
	} else {
		for _, sec := range sections {
			kind := "neutral"
			hLower := strings.ToLower(sec.Heading)
			if strings.Contains(hLower, "共识") || strings.Contains(hLower, "consensus") {
				kind = "consensus"
			} else if strings.Contains(hLower, "分歧") || strings.Contains(hLower, "对比") || strings.Contains(hLower, "contrast") {
				kind = "contrast"
			}
			paras = append(paras, views.WikiParagraph{
				Kind:    kind,
				Heading: sec.Heading,
				Text:    strings.TrimSpace(sec.Body),
				Cites:   wiki.ExtractAnchorIDs(sec.Body),
			})
		}
	}
	a.m.wiki.Paragraphs = paras
}

func (a *App) loadMapTree(ctx context.Context) {
	if a.engine == nil {
		return
	}
	mt, err := a.engine.LoadMap(ctx)
	if err != nil || mt == nil {
		a.m.mapState.Nodes = nil
		a.m.mapState.Edges = nil
		return
	}
	degree := map[string]int{}
	for _, e := range mt.Edges {
		degree[e.SourceSlug]++
		degree[e.TargetSlug]++
	}
	n := len(mt.Concepts)
	var nodes []views.MapNode
	for i, c := range mt.Concepts {
		angle := 2 * math.Pi * float64(i) / float64(maxInt(n, 1))
		radius := 150.0 + float64(i%3)*55.0
		slug := c.ConceptID
		pg, active := a.m.wikiPages[slug]
		if !active {
			for k, candidate := range a.m.wikiPages {
				if strings.EqualFold(candidate.Frontmatter.Title, c.Canonical) || strings.HasSuffix(k, "/"+slug) {
					slug = k
					pg = candidate
					active = true
					break
				}
			}
		}
		pt := c.Kind
		if pt == "" {
			pt = "concept"
		}
		locked := false
		preview := false
		if active && pg != nil {
			if pg.Frontmatter.PageType != "" {
				pt = pg.Frontmatter.PageType
			}
			locked = pg.Frontmatter.Locked
			preview = strings.Contains(strings.ToLower(pg.Frontmatter.BuildFingerprint), "preview")
		}
		nodes = append(nodes, views.MapNode{
			Slug:        slug,
			Title:       c.Canonical,
			PageType:    pt,
			X:           float32(radius * math.Cos(angle)),
			Y:           float32(radius * math.Sin(angle)),
			Radius:      14,
			Degree:      degree[slug],
			Active:      active,
			Locked:      locked,
			Preview:     preview,
			AnchorRatio: 1.0,
		})
	}
	var edges []views.MapEdge
	for _, e := range mt.Edges {
		edges = append(edges, views.MapEdge{
			From:   e.SourceSlug,
			To:     e.TargetSlug,
			Weight: float32(e.Weight),
		})
	}
	a.m.mapState.Nodes = nodes
	a.m.mapState.Edges = edges
}

func (a *App) loadReaderBook(bookID, sectionID, highlight string) {
	if a.svc == nil {
		return
	}
	ctx := context.Background()
	bk, err := a.svc.Meta.GetBook(ctx, bookID)
	if err != nil || bk == nil {
		return
	}
	secs, _ := a.svc.Meta.ListSections(ctx, bk.BookID, bk.ActiveRevID)
	var chapters []views.ReaderChapter
	for i, s := range secs {
		chapters = append(chapters, views.ReaderChapter{
			SectionID: s.SectionID,
			Title:     s.Title,
			Order:     i,
		})
	}
	if sectionID == "" && len(chapters) > 0 {
		sectionID = chapters[0].SectionID
	}
	secTitle := ""
	var passages []string
	if sectionID != "" {
		if sec, err := a.svc.Meta.GetSection(ctx, sectionID); err == nil && sec != nil {
			secTitle = sec.Title
		}
		blocks, _ := a.svc.Meta.ListSectionBlocks(ctx, sectionID)
		for _, blk := range blocks {
			if strings.TrimSpace(blk.RawText) != "" {
				passages = append(passages, blk.RawText)
			}
		}
	}
	a.m.reader.BookID = bk.BookID
	a.m.reader.BookTitle = bk.Title
	a.m.reader.SectionID = sectionID
	a.m.reader.SectionTitle = secTitle
	a.m.reader.Chapters = chapters
	a.m.reader.Passages = passages
	a.m.reader.Highlight = highlight

	// Sync annotations for this section.
	var anns []views.Annotation
	for _, an := range a.m.workspace.Annotations {
		if an.BookID == bk.BookID && (sectionID == "" || an.SectionID == sectionID) {
			anns = append(anns, an)
		}
	}
	a.m.inspector.Annotations = anns
}

func (a *App) inspectAnchor(anchorID string) {
	if a.svc == nil || strings.TrimSpace(anchorID) == "" {
		return
	}
	ctx := context.Background()
	anc, err := a.svc.Meta.GetAnchor(ctx, anchorID)
	if err != nil || anc == nil {
		a.m.inspector.Open = true
		a.m.inspector.Tab = "source"
		a.m.inspector.AnchorID = anchorID
		a.m.inspector.Status = "missing"
		a.m.inspector.Excerpt = "未在当前书库中找到该原文锚点。"
		return
	}
	bk, _ := a.svc.Meta.GetBook(ctx, anc.BookID)
	blk, _ := a.svc.Meta.GetBlock(ctx, anc.BlockID)
	var secTitle string
	if blk != nil {
		if sec, err := a.svc.Meta.GetSection(ctx, blk.SectionID); err == nil && sec != nil {
			secTitle = sec.Title
		}
	}
	a.m.inspector.Open = true
	a.m.inspector.Tab = "source"
	a.m.inspector.AnchorID = anc.AnchorID
	if bk != nil {
		a.m.inspector.BookTitle = bk.Title
	}
	a.m.inspector.SectionTitle = secTitle
	a.m.inspector.Status = string(anc.Status)
	a.m.inspector.Excerpt = anc.Exact
	a.m.inspector.OldExcerpt = anc.CandidateExact
}

func (a *App) rebuildPaletteResults() {
	items := []views.PaletteItem{
		{Kind: "view", ID: "library", Title: "书库 (Library Shelf)", Subtitle: "浏览与导入藏书"},
		{Kind: "view", ID: "wiki", Title: "Wiki 知识库", Subtitle: "多类型概念与条目"},
		{Kind: "view", ID: "map", Title: "知识地图", Subtitle: "2D 向量图谱与别名合并"},
		{Kind: "view", ID: "outputs", Title: "产出工作台", Subtitle: "MD / PPT / 对比大纲"},
		{Kind: "view", ID: "health", Title: "体检与编译", Subtitle: "S1-S4 / Reindex / Lint"},
		{Kind: "view", ID: "reader", Title: "原典精读器", Subtitle: "沉浸式分章阅读"},
		{Kind: "view", ID: "thread", Title: "问答与综合", Subtitle: "跨书检索与生成"},
		{Kind: "view", ID: "settings", Title: "设置中心", Subtitle: "外观 / 模型 / 导出"},
		{Kind: "view", ID: "onboarding", Title: "新手引导", Subtitle: "三步初始化向导"},
		{Kind: "action", ID: "toggle_theme", Title: "切换深色 / 浅色主题", Subtitle: "外观"},
		{Kind: "action", ID: "toggle_inspector", Title: "展开 / 收起伴读检视器", Subtitle: "右侧栏"},
	}
	for _, b := range a.m.library.Books {
		items = append(items, views.PaletteItem{
			Kind:     "book",
			ID:       b.ID,
			Title:    b.Title,
			Subtitle: b.Author,
		})
	}
	for _, w := range a.m.wiki.Items {
		items = append(items, views.PaletteItem{
			Kind:     "wiki",
			ID:       w.Slug,
			Title:    w.Title,
			Subtitle: views.WikiTypeLabel(w.PageType),
		})
	}
	for _, o := range a.m.outputs.Items {
		items = append(items, views.PaletteItem{
			Kind:     "output",
			ID:       o.ID,
			Title:    o.Title,
			Subtitle: o.Kind,
		})
	}
	a.m.palette.Results = items
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// Keep pipeline imported for future compile calls.
var _ = pipeline.BuildOptions{}
