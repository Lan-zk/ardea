package ui

import (
	"context"
	"encoding/json"
	"fmt"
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

	importing      bool
	importProgress int

	// FocusScope is the current single-library Focus Scope applied to the
	// library shelf, knowledge map, Wiki list, and Q&A context.
	FocusScope     model.Scope
	FocusLabel     string
	FocusBookIDs   []string
	focusAnchorMap map[string]string // anchorID -> bookID for scoped Wiki/Map filtering

	libraries   []LibraryEntry
	workspace   views.WorkspaceData
	wikiPages   map[string]*model.WikiPage
	wikiPreview map[string]bool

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
	ocr            *views.BookOCRState
	lowTextCache   map[string]bool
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
	sortBy := ds.LibrarySort
	if sortBy == "" {
		sortBy = "imported_desc"
	}

	views.InitEmbeddedFonts()
	readingFont := ds.ReadingFont
	if readingFont == "" {
		readingFont = "waitforit"
	}
	views.ApplyInterfaceFont(ds.UIFont)

	var tok views.Tokens
	if ds.DarkMode {
		tok = views.DarkTokens(density, fontSize)
	} else {
		tok = views.LightTokens(density, fontSize)
	}
	tok.ReadingFace = views.ResolveReadingFace(readingFont)
	tok.MonoFace = views.ResolveMonoFace(ds.MonoFont)

	st := uiState{
		active:      "library",
		sidebarOpen: true,
		openTabs:    []string{"library", "wiki", "outputs"},
		status:      "就绪",
		tok:         tok,
		statePath:   sp,
		wikiPages:   map[string]*model.WikiPage{},
		library: views.LibraryViewState{
			ViewMode: viewMode,
			SortBy:   sortBy,
		},
		wiki: views.WikiViewState{
			TypeFilter: "all",
		},
		mapState: views.MapViewState{
			Zoom:         1,
			OnlyCompiled: true,
			HideOrphans:  true,
			HideIndex:    true,
			LocalDepth:   1,
			Physics:      views.DefaultMapPhysics(),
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
			UIFont:            ds.UIFont,
			ReadingFont:       readingFont,
			MonoFont:          ds.MonoFont,
			Density:           density,
			FontSize:          v.SliderState{Value: fontSize},
			AppVersion:        AppVersion,
			AppDisplayVersion: AppDisplayVersion,
		},
		updater: updaterState{
			status: "idle",
		},
		ocr:          &views.BookOCRState{},
		lowTextCache: map[string]bool{},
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
	pcfg := lib.Config.Parsers
	if pcfg.OCRFallback == "" {
		pcfg.OCRFallback = "prompt"
	}
	st.settings.ParserOCRFallback = pcfg.OCRFallback
	st.settings.ParserOCRParser = pcfg.OCRParser
	st.settings.ParserByExt = formatParserRouteMap(pcfg.ByExt)
	st.settings.ParserByProfile = formatParserRouteMap(pcfg.ByProfile)
	var pts []model.PageTypeSchema
	for _, pt := range lib.PageTypes {
		pts = append(pts, pt)
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].Type < pts[j].Type })
	st.settings.PageTypes = pts

	var promptNames []string
	promptBodies := make(map[string]string, len(lib.Prompts))
	for k, v := range lib.Prompts {
		promptNames = append(promptNames, k)
		promptBodies[k] = v
	}
	sort.Strings(promptNames)
	st.settings.PromptNames = promptNames
	st.settings.PromptBodies = promptBodies
	if st.settings.SelectedPrompt == "" && len(promptNames) > 0 {
		st.settings.SelectedPrompt = promptNames[0]
		st.settings.EditPromptBody = promptBodies[st.settings.SelectedPrompt]
	} else if st.settings.SelectedPrompt != "" {
		if body, ok := promptBodies[st.settings.SelectedPrompt]; ok {
			st.settings.EditPromptBody = body
		}
	}
	st.settings.WikiRequireAnchor = lib.WikiRules.RequireAnchorInClaim
	maxCards := lib.WikiRules.MaxCardsPerPage
	if maxCards <= 0 {
		maxCards = 24
	}
	st.settings.WikiMaxCards = fmt.Sprintf("%d", maxCards)
	st.settings.WikiEpistemicLabels = strings.Join(lib.WikiRules.EpistemicLabels, ", ")
	st.settings.WikiStanceValues = strings.Join(lib.WikiRules.StanceValues, ", ")
	st.settings.WikiPinnedPages = append([]string(nil), lib.WikiRules.PinnedPages...)

	modelOpts := []views.ModelChoice{{ID: "", Label: "默认模型 (Auto)"}}
	seenModel := map[string]bool{"": true}
	addModelOpt := func(id, prefix string) {
		id = strings.TrimSpace(id)
		if id == "" || seenModel[id] {
			return
		}
		seenModel[id] = true
		modelOpts = append(modelOpts, views.ModelChoice{ID: id, Label: prefix + " · " + id})
	}
	addModelOpt(lib.Config.LLM.StrongModel, "Strong")
	addModelOpt(lib.Config.LLM.FastModel, "Fast")
	addModelOpt(lib.Config.LLM.AuditModel, "Audit")
	st.thread.ModelOptions = modelOpts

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
	views.ApplyInterfaceFont(a.m.settings.UIFont)
	a.m.tok.ReadingFace = views.ResolveReadingFace(a.m.settings.ReadingFont)
	a.m.tok.MonoFace = views.ResolveMonoFace(a.m.settings.MonoFont)
	a.theme = views.BuildTheme(a.m.tok, density)
}

func (a *App) persistPrefs() {
	if strings.TrimSpace(a.m.statePath) == "" {
		return
	}
	if err := library.SaveDesktopPrefs(a.m.statePath, func(ds *library.DesktopState) {
		ds.DarkMode = a.m.settings.DarkMode
		ds.Density = a.m.settings.Density
		ds.FontSize = a.m.settings.FontSize.Value
		ds.LibraryViewMode = a.m.library.ViewMode
		ds.LibrarySort = a.m.library.SortBy
		ds.UIFont = a.m.settings.UIFont
		ds.ReadingFont = a.m.settings.ReadingFont
		ds.MonoFont = a.m.settings.MonoFont
	}); err != nil {
		a.m.toasts.Show("保存偏好失败", err.Error(), v.ToastError)
	}
}

func (a *App) refreshAll() {
	if a.isClosed() || a.svc == nil || a.svc.Lib == nil || a.svc.Meta == nil {
		return
	}
	ctx := context.Background()
	lib := a.svc.Lib
	a.m.applyLibraryConfig(lib)
	a.syncFocusState(ctx)
	ws, wsErr := views.LoadWorkspaceData(lib.Root)
	if wsErr != nil {
		a.m.workspace = views.WorkspaceData{}
		a.m.status = "加载工作区失败：" + wsErr.Error()
		a.m.toasts.Show("加载工作区失败", wsErr.Error(), v.ToastError)
	} else {
		a.m.workspace = ws
	}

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
	var recentOpts []views.LibrarySwitchOption
	for _, l := range libs {
		recentOpts = append(recentOpts, views.LibrarySwitchOption{
			Dir:    l.Dir,
			Name:   l.Name,
			Active: l.Active,
		})
	}
	a.m.library.RecentLibraries = recentOpts

	// Load books.
	books, _ := a.svc.Meta.ListBooks(ctx)
	var cards []views.BookCard
	a.m.focusAnchorMap = map[string]string{}
	for _, b := range books {
		secs, _ := a.svc.Meta.ListSections(ctx, b.BookID, b.ActiveRevID)
		anchors, _ := a.svc.Meta.ListAnchorsByBook(ctx, b.BookID)
		for _, anc := range anchors {
			if strings.TrimSpace(anc.AnchorID) != "" {
				a.m.focusAnchorMap[anc.AnchorID] = b.BookID
			}
		}
		class := a.effectiveBookClassification(lib, &b)
		cards = append(cards, views.BookCard{
			ID:               b.BookID,
			Title:            b.Title,
			Author:           b.Author,
			Format:           b.Format,
			Lang:             b.Language,
			Sections:         len(secs),
			WikiCount:        len(anchors),
			Indexed:          b.ActiveRevID != "",
			CreatedAt:        b.CreatedAt,
			UpdatedAt:        b.UpdatedAt,
			Tags:             class.Tags,
			Profile:          class.Profile,
			TagSource:        class.TagSource,
			SuggestedTags:    class.SuggestedTags,
			SuggestedProfile: class.SuggestedProfile,
			LowText:          a.bookLowText(b.BookID, b.ActiveRevID),
		})
	}
	a.m.library.Books = cards

	var shelves []views.ShelfOption
	for _, sh := range lib.Taxonomy.Shelves {
		shelves = append(shelves, views.ShelfOption{
			ID:   sh.ID,
			Name: sh.Name,
			Scope: model.Scope{
				TagsAll:     append([]string(nil), sh.TagsAll...),
				TagsAny:     append([]string(nil), sh.TagsAny...),
				ExcludeTags: append([]string(nil), sh.ExcludeTags...),
				Profiles:    append([]string(nil), sh.Profiles...),
			},
		})
	}
	a.m.library.Shelves = shelves

	a.syncThreadBookChoices(cards)
	a.m.onboarding.HasBooks = len(cards) > 0
	a.m.health.BookCount = len(cards)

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
	a.verifyOutputByID(a.m.outputs.SelectedID)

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
		a.m.health.VectorMessage = friendlyVectorError(err)
	} else {
		a.m.health.VectorOK = true
		exp := a.svc.ExpectedVectorSpace()
		a.m.health.VectorMessage = fmt.Sprintf("向量模型一致：%s (%s)", exp.Model, exp.Provider)
	}

	// Refresh plugin/parser settings state.
	a.refreshPluginsState()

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
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != wikiDir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".md") {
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
		cites := wiki.ExtractAnchorIDsWithMap(pg.Body, pg.Frontmatter.Anchors)
		if scopeSet := a.activeFocusBookSet(); scopeSet != nil && !a.wikiCitesInScope(cites, scopeSet) {
			return nil
		}
		items = append(items, views.WikiItem{
			Slug:      pg.Slug,
			Title:     pg.Frontmatter.Title,
			PageType:  pg.Frontmatter.PageType,
			Locked:    pg.Frontmatter.Locked,
			CiteCount: len(cites),
		})
		return nil
	})
	a.m.wikiPreview = a.computeWikiPreview(context.Background())
	for i := range items {
		if a.m.wikiPreview[items[i].Slug] {
			items[i].Status = "preview"
		} else {
			items[i].Status = "active"
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Slug < items[j].Slug })
	disambiguateWikiItemTitles(items)
	a.m.wiki.Items = items
	a.m.health.WikiCount = len(items)
	visibleSet := make(map[string]bool, len(items))
	for _, it := range items {
		visibleSet[it.Slug] = true
	}
	if a.m.wiki.Slug == "" && len(items) > 0 {
		a.selectWikiPage(items[0].Slug)
	} else if a.m.wiki.Slug != "" {
		if visibleSet[a.m.wiki.Slug] || len(items) == 0 {
			a.selectWikiPage(a.m.wiki.Slug)
		} else {
			a.selectWikiPage(items[0].Slug)
		}
	}
}

// incompleteExtractionBooks reports books whose active revision has sections
// without an S1 card, so preview status reflects real coverage instead of a
// fingerprint string.
func (a *App) incompleteExtractionBooks(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	if a.svc == nil || a.svc.Lib == nil || a.svc.Meta == nil {
		return out
	}
	books, err := a.svc.Meta.ListBooks(ctx)
	if err != nil {
		return out
	}
	for _, bk := range books {
		secs, err := a.svc.Meta.ListSections(ctx, bk.BookID, bk.ActiveRevID)
		if err != nil || len(secs) == 0 {
			continue
		}
		valid := make(map[string]bool, len(secs))
		for _, sec := range secs {
			valid[sec.SectionID] = true
		}
		extracted := map[string]bool{}
		if f, err := os.Open(a.svc.Lib.CardsPath(bk.BookID)); err == nil {
			dec := json.NewDecoder(f)
			for {
				var card struct {
					SectionID  string `json:"section_id"`
					RevisionID string `json:"revision_id"`
				}
				if err := dec.Decode(&card); err != nil {
					break
				}
				if card.RevisionID == bk.ActiveRevID && valid[card.SectionID] {
					extracted[card.SectionID] = true
				}
			}
			_ = f.Close()
		}
		if len(extracted) < len(valid) {
			out[bk.BookID] = true
		}
	}
	return out
}

func (a *App) computeWikiPreview(ctx context.Context) map[string]bool {
	flags := map[string]bool{}
	incomplete := a.incompleteExtractionBooks(ctx)
	if len(incomplete) == 0 {
		return flags
	}
	bookForAnchor := map[string]string{}
	resolveBook := func(anchorID string) string {
		if id, ok := bookForAnchor[anchorID]; ok {
			return id
		}
		bookID := a.m.focusAnchorMap[anchorID]
		if bookID == "" && a.svc != nil && a.svc.Meta != nil {
			if anc, err := a.svc.Meta.GetAnchor(ctx, anchorID); err == nil && anc != nil {
				bookID = anc.BookID
			}
		}
		bookForAnchor[anchorID] = bookID
		return bookID
	}
	for slug, pg := range a.m.wikiPages {
		if pg == nil {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(pg.Frontmatter.PageType), "source") {
			if incomplete[pg.Slug] {
				flags[slug] = true
			}
			continue
		}
		cites := wiki.ExtractAnchorIDsWithMap(pg.Body, pg.Frontmatter.Anchors)
		checked := false
		for _, id := range cites {
			bookID := resolveBook(id)
			if bookID == "" {
				continue
			}
			checked = true
			if incomplete[bookID] {
				flags[slug] = true
				break
			}
		}
		if !checked && !flags[slug] && strings.TrimSpace(pg.Frontmatter.SourceCardsHash) == "" {
			flags[slug] = true
		}
	}
	return flags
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
	a.m.wiki.Preview = a.m.wikiPreview[pg.Slug]
	a.m.wiki.Markdown = pg.Body
	a.m.wiki.AnchorMap = pg.Frontmatter.Anchors
	a.m.wiki.EditBody = pg.Body
	a.m.wiki.Editing = false
	a.m.wiki.Mode = "read"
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
		a.m.mapState.AllNodes = nil
		a.m.mapState.AllEdges = nil
		a.m.mapState.Nodes = nil
		a.m.mapState.Edges = nil
		return
	}

	aliasToSlug := map[string]string{}
	nodeBySlug := map[string]*views.MapNode{}
	clusterByTopic := map[string]int{}
	nextCluster := 0
	clusterFor := func(topicID, pageType string) int {
		key := strings.TrimSpace(topicID)
		if key == "" {
			key = "type:" + strings.ToLower(strings.TrimSpace(pageType))
		}
		if c, ok := clusterByTopic[key]; ok {
			return c
		}
		c := nextCluster
		nextCluster++
		clusterByTopic[key] = c
		return c
	}

	// 1. Seed all compiled Wiki pages first so every Wiki page is guaranteed a node.
	for slug, pg := range a.m.wikiPages {
		pt := pg.Frontmatter.PageType
		if pt == "" {
			pt = "concept"
		}
		base := filepath.Base(slug)
		isIdx := slug == "index" || slug == "log" || base == "index" || base == "log"
		n := &views.MapNode{
			Slug:        slug,
			WikiSlug:    slug,
			Title:       pg.Frontmatter.Title,
			PageType:    pt,
			TopicID:     pg.Frontmatter.Topic,
			Cluster:     clusterFor(pg.Frontmatter.Topic, pt),
			Radius:      10,
			Active:      true,
			Locked:      pg.Frontmatter.Locked,
			Preview:     a.m.wikiPreview[slug],
			IsIndex:     isIdx,
			AnchorRatio: 1.0,
		}
		nodeBySlug[slug] = n
		aliasToSlug[slug] = slug
		if base != "" && aliasToSlug[base] == "" {
			aliasToSlug[base] = slug
		}
		if pg.Frontmatter.Title != "" && aliasToSlug[strings.ToLower(pg.Frontmatter.Title)] == "" {
			aliasToSlug[strings.ToLower(pg.Frontmatter.Title)] = slug
		}
	}

	// 2. Merge concepts from MapTree, unifying with matching Wiki pages.
	for _, c := range mt.Concepts {
		canonicalSlug := aliasToSlug[c.ConceptID]
		if canonicalSlug == "" && c.Canonical != "" {
			canonicalSlug = aliasToSlug[strings.ToLower(c.Canonical)]
		}
		if canonicalSlug != "" {
			aliasToSlug[c.ConceptID] = canonicalSlug
			if node := nodeBySlug[canonicalSlug]; node != nil && node.TopicID == "" && c.TopicID != "" {
				node.TopicID = c.TopicID
				node.Cluster = clusterFor(c.TopicID, node.PageType)
			}
			continue
		}
		pt := c.Kind
		if pt == "" {
			pt = "concept"
		}
		nodeBySlug[c.ConceptID] = &views.MapNode{
			Slug:        c.ConceptID,
			Title:       c.Canonical,
			PageType:    pt,
			TopicID:     c.TopicID,
			Cluster:     clusterFor(c.TopicID, pt),
			Radius:      8,
			Active:      false,
			AnchorRatio: 1.0,
		}
		aliasToSlug[c.ConceptID] = c.ConceptID
	}

	// 3. Collect all edges from MapTree and MetaStore links, resolving through aliasToSlug.
	type edgeKey struct{ from, to, kind string }
	edgeMap := map[edgeKey]views.MapEdge{}
	directedSet := map[[2]string]bool{}
	addRawEdge := func(src, dst, kind string, weight float32) {
		u := aliasToSlug[src]
		if u == "" {
			u = aliasToSlug[strings.ToLower(src)]
		}
		v := aliasToSlug[dst]
		if v == "" {
			v = aliasToSlug[strings.ToLower(dst)]
		}
		if u == "" || v == "" || u == v {
			return
		}
		if kind == "" {
			kind = "wikilink"
		}
		k := edgeKey{from: u, to: v, kind: kind}
		if existing, ok := edgeMap[k]; ok {
			if weight > existing.Weight {
				existing.Weight = weight
				edgeMap[k] = existing
			}
			return
		}
		edgeMap[k] = views.MapEdge{
			From:   u,
			To:     v,
			Kind:   kind,
			Weight: weight,
		}
		directedSet[[2]string{u, v}] = true
	}

	for _, e := range mt.Edges {
		addRawEdge(e.SourceSlug, e.TargetSlug, e.Kind, float32(e.Weight))
	}
	if a.svc != nil && a.svc.Meta != nil {
		if links, err := a.svc.Meta.ListLinks(ctx); err == nil {
			for _, l := range links {
				addRawEdge(l.SourceSlug, l.TargetSlug, l.Kind, float32(l.Weight))
			}
		}
	}

	var allEdges []views.MapEdge
	for _, e := range edgeMap {
		if directedSet[[2]string{e.To, e.From}] {
			e.Bidirectional = true
		}
		allEdges = append(allEdges, e)
	}
	sort.Slice(allEdges, func(i, j int) bool {
		if allEdges[i].From != allEdges[j].From {
			return allEdges[i].From < allEdges[j].From
		}
		if allEdges[i].To != allEdges[j].To {
			return allEdges[i].To < allEdges[j].To
		}
		return allEdges[i].Kind < allEdges[j].Kind
	})

	allNodes := make([]views.MapNode, 0, len(nodeBySlug))
	for _, n := range nodeBySlug {
		allNodes = append(allNodes, *n)
	}
	sort.Slice(allNodes, func(i, j int) bool { return allNodes[i].Slug < allNodes[j].Slug })

	if scopeSet := a.activeFocusBookSet(); scopeSet != nil {
		keep := make(map[string]bool, len(allNodes))
		for _, n := range allNodes {
			slug := n.WikiSlug
			if slug == "" {
				slug = n.Slug
			}
			if pg := a.m.wikiPages[slug]; pg != nil && a.wikiPageInFocus(pg, scopeSet) {
				keep[n.Slug] = true
			}
		}
		filteredNodes := make([]views.MapNode, 0, len(keep))
		for _, n := range allNodes {
			if keep[n.Slug] {
				filteredNodes = append(filteredNodes, n)
			}
		}
		filteredEdges := make([]views.MapEdge, 0, len(allEdges))
		for _, e := range allEdges {
			if keep[e.From] && keep[e.To] {
				filteredEdges = append(filteredEdges, e)
			}
		}
		allNodes = filteredNodes
		allEdges = filteredEdges
	}

	a.m.mapState.AllNodes = allNodes
	a.m.mapState.AllEdges = allEdges
	a.m.mapState.OnlyCompiled = len(a.m.wikiPages) >= 5 && len(allNodes) > 150
	a.m.mapState.HideOrphans = true
	a.m.mapState.HideIndex = true
	a.m.mapState.RebuildVisibleAndLayout()
}

func (a *App) loadReaderBook(bookID, sectionID, highlight string) {
	if a.svc == nil {
		return
	}
	if a.ocr != nil && a.ocr.Active() && a.ocr.BookID != "" && a.ocr.BookID != bookID {
		a.cancelOCRFlow()
	}
	ctx := context.Background()
	bk, err := a.svc.Meta.GetBook(ctx, bookID)
	if err != nil || bk == nil {
		return
	}
	secs, _ := a.svc.Meta.ListSections(ctx, bk.BookID, bk.ActiveRevID)
	titleTotals := map[string]int{}
	for _, s := range secs {
		titleTotals[s.Title]++
	}
	titleSeen := map[string]int{}
	var chapters []views.ReaderChapter
	for i, s := range secs {
		chTitle := s.Title
		if titleTotals[s.Title] > 1 {
			titleSeen[s.Title]++
			chTitle = fmt.Sprintf("%s (%d/%d)", s.Title, titleSeen[s.Title], titleTotals[s.Title])
		}
		chapters = append(chapters, views.ReaderChapter{
			SectionID: s.SectionID,
			Title:     chTitle,
			Order:     i,
		})
	}
	if sectionID == "" && len(chapters) > 0 {
		sectionID = chapters[0].SectionID
	}
	secTitle := ""
	var passages []string
	var metas []views.ReaderPassage
	if sectionID != "" {
		for _, ch := range chapters {
			if ch.SectionID == sectionID {
				secTitle = ch.Title
				break
			}
		}
		if secTitle == "" {
			if sec, err := a.svc.Meta.GetSection(ctx, sectionID); err == nil && sec != nil {
				secTitle = sec.Title
			}
		}
		blocks, _ := a.svc.Meta.ListSectionBlocks(ctx, sectionID)
		passages, metas = normalizeReaderPassagesWithMeta(blocks)
	}
	selected := 0
	for i, meta := range metas {
		if firstPageIndex(meta.Locations) > 0 {
			selected = i
			break
		}
	}
	if len(metas) == 0 {
		selected = 0
	}
	a.m.reader.BookID = bk.BookID
	a.m.reader.BookTitle = bk.Title
	a.m.reader.RevisionID = bk.ActiveRevID
	a.m.reader.SectionID = sectionID
	a.m.reader.SectionTitle = secTitle
	a.m.reader.Chapters = chapters
	a.m.reader.Passages = passages
	a.m.reader.PassageBlocks = metas
	a.m.reader.PassageMDs = nil
	a.m.reader.Highlight = highlight
	a.m.reader.SelectedPassage = selected
	a.m.reader.SelectionQuote = ""
	a.m.inspector.SelectedQuote = ""
	a.m.inspector.SelectedPassageNum = 0
	if selected >= 0 && selected < len(passages) {
		a.m.reader.SelectionQuote = strings.TrimSpace(passages[selected])
		a.m.inspector.SelectedQuote = a.m.reader.SelectionQuote
		a.m.inspector.SelectedPassageNum = selected + 1
	}
	a.m.reader.BookIsPDF = strings.EqualFold(strings.TrimSpace(bk.Format), "pdf") || strings.EqualFold(filepath.Ext(bk.SourcePath), ".pdf")
	a.m.reader.PDFPageCount = 0
	if a.m.reader.BookIsPDF {
		if doc, err := a.loadCanonicalDocIR(bk.BookID, bk.ActiveRevID); err == nil && doc != nil {
			if doc.Quality != nil && doc.Quality.PageCount > 0 {
				a.m.reader.PDFPageCount = doc.Quality.PageCount
			}
			a.cacheDocLowText(bk.BookID, bk.ActiveRevID, doc)
		}
		if a.m.reader.PDFPageCount == 0 {
			maxPage := 0
			for _, meta := range metas {
				for _, loc := range meta.Locations {
					if loc.PageIndex > maxPage {
						maxPage = loc.PageIndex
					}
				}
			}
			a.m.reader.PDFPageCount = maxPage
		}
	}
	a.m.reader.LowText = a.bookLowText(bk.BookID, bk.ActiveRevID)
	a.m.reader.OCR = a.ocr
	a.m.reader.PagePreview = views.PagePreviewState{}
	a.updateReaderPageTarget()

	// Sync annotations for this section.
	a.syncReaderAnnotations()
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
		a.m.inspector.BookTitle = ""
		a.m.inspector.SectionTitle = ""
		a.m.inspector.Status = "missing"
		a.m.inspector.Excerpt = "未在当前书库中找到该原文锚点。"
		a.m.inspector.OldExcerpt = ""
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
	a.m.inspector.BookTitle = ""
	if bk != nil {
		a.m.inspector.BookTitle = bk.Title
	}
	a.m.inspector.SectionTitle = secTitle
	a.m.inspector.Status = string(anc.Status)
	if bk == nil {
		a.m.inspector.Status = "source_removed"
	}
	if strings.TrimSpace(anc.CandidateExact) != "" {
		a.m.inspector.OldExcerpt = anc.Exact
		a.m.inspector.Excerpt = anc.CandidateExact
	} else {
		a.m.inspector.OldExcerpt = ""
		a.m.inspector.Excerpt = anc.Exact
	}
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

func friendlyVectorError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "provenance metadata") || strings.Contains(lower, "ardea reindex") {
		return "当前向量索引元数据不完整，请点击右侧「重建索引」。"
	}
	if strings.Contains(lower, "mismatch") || strings.Contains(lower, "dim") {
		return "当前向量索引与所选模型不一致，请点击右侧「重建索引」。"
	}
	return msg
}

func disambiguateWikiItemTitles(items []views.WikiItem) {
	groups := map[string][]int{}
	for i, it := range items {
		label := views.TruncateLabel(strings.TrimSpace(it.Title), 14)
		if label == "" {
			label = views.TruncateLabel(it.Slug, 14)
		}
		groups[label] = append(groups[label], i)
	}
	for _, idxs := range groups {
		if len(idxs) <= 1 {
			continue
		}
		total := len(idxs)
		for pos, idx := range idxs {
			suffix := fmt.Sprintf(" (%d/%d)", pos+1, total)
			base := strings.TrimSpace(items[idx].Title)
			if base == "" {
				base = items[idx].Slug
			}
			r := []rune(base)
			if len(r) > 9 {
				base = string(r[:9]) + "…"
			}
			items[idx].Title = base + suffix
		}
	}
}

func firstPageIndex(locs []model.BlockLocation) int {
	for _, loc := range locs {
		if loc.PageIndex > 0 {
			return loc.PageIndex
		}
	}
	return 0
}

func normalizeReaderPassages(blocks []model.Block) []string {
	passages, _ := normalizeReaderPassagesWithMeta(blocks)
	return passages
}

func normalizeReaderPassagesWithMeta(blocks []model.Block) ([]string, []views.ReaderPassage) {
	var passages []string
	var metas []views.ReaderPassage
	for _, blk := range blocks {
		raw := strings.TrimSpace(blk.RawText)
		if raw == "" {
			continue
		}
		cleaned := cleanPassageLineBreaks(raw)
		if len(passages) > 0 && startsWithContinuationPunct(cleaned) {
			passages[len(passages)-1] += cleaned
			metas[len(metas)-1].Blocks = append(metas[len(metas)-1].Blocks, blk)
			if len(metas[len(metas)-1].Locations) == 0 && len(blk.Locations) > 0 {
				metas[len(metas)-1].Locations = append([]model.BlockLocation(nil), blk.Locations...)
			}
			continue
		}
		passages = append(passages, cleaned)
		metas = append(metas, views.ReaderPassage{
			BlockID:   blk.BlockID,
			RawText:   blk.RawText,
			PageLabel: blk.PageLabel,
			SectionID: blk.SectionID,
			Locations: append([]model.BlockLocation(nil), blk.Locations...),
			Blocks:    []model.Block{blk},
		})
	}
	return passages, metas
}

func cleanPassageLineBreaks(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if !strings.Contains(s, "\n") {
		return s
	}
	lines := strings.Split(s, "\n")
	var b strings.Builder
	for i, line := range lines {
		part := strings.TrimSpace(line)
		if part == "" {
			continue
		}
		if b.Len() > 0 && i > 0 {
			if startsWithContinuationPunct(part) {
				b.WriteString(part)
				continue
			}
			b.WriteByte(' ')
		}
		b.WriteString(part)
	}
	return b.String()
}

func startsWithContinuationPunct(s string) bool {
	for _, r := range s {
		switch r {
		case '，', '。', '；', '：', '、', '！', '？', '”', '’', '）', '】', '》', '.', ',', ';', ':', '!', '?', ')':
			return true
		default:
			return false
		}
	}
	return false
}

func formatParserRouteMap(m map[string]string) string {
	if len(m) == 0 {
		return ""
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+m[k])
	}
	return strings.Join(parts, ", ")
}

func (a *App) effectiveBookClassification(lib *library.Library, b *model.Book) model.BookClassification {
	var c model.BookClassification
	if lib != nil {
		if recorded, ok := lib.Books.Books[b.BookID]; ok {
			c = recorded
		}
	}
	if c.Profile == "" && len(c.Tags) == 0 && c.TagSource == "" && c.SuggestedProfile == "" && len(c.SuggestedTags) == 0 {
		if b.Profile != "" || len(b.Tags) > 0 || b.TagSource != "" || b.SuggestedProfile != "" || len(b.SuggestedTags) > 0 {
			c = model.BookClassification{
				Profile:          b.Profile,
				Tags:             b.Tags,
				TagSource:        b.TagSource,
				SuggestedTags:    b.SuggestedTags,
				SuggestedProfile: b.SuggestedProfile,
				ParserHint:       b.ParserHint,
			}
		} else if lib != nil {
			c = lib.Classification(b.BookID, b.Genre)
		}
	}
	c.Profile = model.NormalizeProfile(c.Profile)
	c.Tags = model.NormalizeTags(c.Tags)
	c.SuggestedTags = model.NormalizeTags(c.SuggestedTags)
	c.SuggestedProfile = model.NormalizeProfile(c.SuggestedProfile)
	c.TagSource = strings.TrimSpace(c.TagSource)
	c.ParserHint = strings.TrimSpace(c.ParserHint)
	return c
}

func scopeFallbackLabel(scope model.Scope) string {
	scope = model.NormalizeScope(scope)
	var parts []string
	if len(scope.TagsAll) > 0 {
		parts = append(parts, "标签 "+strings.Join(scope.TagsAll, " + "))
	}
	if len(scope.TagsAny) > 0 {
		parts = append(parts, "标签任一 "+strings.Join(scope.TagsAny, " / "))
	}
	if len(scope.Profiles) > 0 {
		parts = append(parts, "画像 "+strings.Join(scope.Profiles, ", "))
	}
	if len(scope.ExcludeTags) > 0 {
		parts = append(parts, "排除 "+strings.Join(scope.ExcludeTags, ", "))
	}
	if len(parts) == 0 && len(scope.BookIDs) > 0 {
		parts = append(parts, fmt.Sprintf("%d 本指定藏书", len(scope.BookIDs)))
	}
	if len(parts) == 0 {
		return "自定义范围"
	}
	return strings.Join(parts, " · ")
}

// syncFocusState resolves FocusScope into book IDs and mirrors it into the
// Library view and Thread composer for the current library.
func (a *App) syncFocusState(ctx context.Context) {
	active := !a.m.FocusScope.IsEmpty()
	if !active {
		a.m.FocusScope = model.Scope{}
		a.m.FocusBookIDs = nil
		a.m.FocusLabel = ""
	} else {
		ids := []string{}
		if a.svc != nil {
			if resolved, err := a.svc.ResolveScope(ctx, a.m.FocusScope); err == nil {
				ids = append(ids, resolved...)
			}
		}
		a.m.FocusBookIDs = ids
		a.m.FocusLabel = strings.TrimSpace(a.m.FocusLabel)
		if a.m.FocusLabel == "" {
			a.m.FocusLabel = scopeFallbackLabel(a.m.FocusScope)
		}
	}
	a.m.library.FocusScope = a.m.FocusScope
	a.m.library.FocusLabel = a.m.FocusLabel
	a.m.library.FocusActive = active
	if active {
		a.m.library.FocusBookIDs = append([]string(nil), a.m.FocusBookIDs...)
	} else {
		a.m.library.FocusBookIDs = nil
	}
	a.m.thread.ScopeLabel = a.m.FocusLabel
}

func (a *App) activeFocusBookSet() map[string]bool {
	if a.m.FocusScope.IsEmpty() {
		return nil
	}
	if a.m.FocusBookIDs == nil {
		ids := []string{}
		if a.svc != nil {
			if resolved, err := a.svc.ResolveScope(context.Background(), a.m.FocusScope); err == nil {
				ids = append(ids, resolved...)
			}
		}
		a.m.FocusBookIDs = ids
	}
	set := make(map[string]bool, len(a.m.FocusBookIDs))
	for _, id := range a.m.FocusBookIDs {
		set[id] = true
	}
	return set
}

func (a *App) wikiCitesInScope(cites []string, scopeSet map[string]bool) bool {
	if len(cites) == 0 {
		return false
	}
	for _, id := range cites {
		if bid := a.m.focusAnchorMap[id]; bid != "" && scopeSet[bid] {
			return true
		}
	}
	return false
}

func (a *App) wikiPageInFocus(pg *model.WikiPage, scopeSet map[string]bool) bool {
	if pg == nil {
		return false
	}
	cites := wiki.ExtractAnchorIDsWithMap(pg.Body, pg.Frontmatter.Anchors)
	return a.wikiCitesInScope(cites, scopeSet)
}

func (a *App) syncThreadBookChoices(cards []views.BookCard) {
	scopeSet := a.activeFocusBookSet()
	choices := []views.BookChoice{{ID: "", Title: "全部书目"}}
	allowed := map[string]bool{}
	for _, c := range cards {
		if scopeSet != nil && !scopeSet[c.ID] {
			continue
		}
		allowed[c.ID] = true
		choices = append(choices, views.BookChoice{ID: c.ID, Title: views.TruncateLabel(c.Title, 18)})
	}
	a.m.thread.BookChoices = choices
	if a.m.thread.SelectedBookID != "" && !allowed[a.m.thread.SelectedBookID] {
		a.m.thread.SelectedBookID = ""
	}
}

func (a *App) setFocusScope(scope model.Scope, label string) {
	scope = model.NormalizeScope(scope)
	if scope.IsEmpty() {
		a.clearFocusScope()
		return
	}
	a.m.FocusScope = scope
	a.m.FocusLabel = strings.TrimSpace(label)
	a.syncFocusState(context.Background())
	a.syncThreadBookChoices(a.m.library.Books)
	a.loadWikiDirectory()
	if a.engine != nil {
		a.loadMapTree(context.Background())
	}
	a.m.status = fmt.Sprintf("已进入专注范围：%s（%d 本）", a.m.FocusLabel, len(a.m.FocusBookIDs))
	a.rebuildPaletteResults()
}

func (a *App) clearFocusScope() {
	a.m.FocusScope = model.Scope{}
	a.m.FocusLabel = ""
	a.m.FocusBookIDs = nil
	a.syncFocusState(context.Background())
	a.syncThreadBookChoices(a.m.library.Books)
	a.loadWikiDirectory()
	if a.engine != nil {
		a.loadMapTree(context.Background())
	}
	a.m.status = "已清除专注范围，恢复全部藏书"
	a.rebuildPaletteResults()
}

func (a *App) selectLibraryBook(bookID string) {
	a.m.library.SelectedBookID = bookID
	var book *views.BookCard
	for i := range a.m.library.Books {
		if a.m.library.Books[i].ID == bookID {
			b := a.m.library.Books[i]
			book = &b
			break
		}
	}
	if book == nil {
		a.m.library.ClassBookID = ""
		return
	}
	a.m.library.ClassBookID = book.ID
	a.m.library.ClassTags = append([]string(nil), model.NormalizeTags(book.Tags)...)
	a.m.library.ClassProfile = model.NormalizeProfile(book.Profile)
	if a.m.library.ClassProfile == "" {
		a.m.library.ClassProfile = model.ProfileNonfiction
	}
	a.m.library.ClassTagSource = strings.TrimSpace(book.TagSource)
	a.m.library.ClassSuggestedTags = append([]string(nil), model.NormalizeTags(book.SuggestedTags)...)
	a.m.library.ClassSuggestedProfile = model.NormalizeProfile(book.SuggestedProfile)
	a.m.library.ClassTagInput = ""
	a.m.library.ClassStatus = ""
}

func (a *App) saveBookClassification(bookID string, c model.BookClassification) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.library.ClassStatus = "保存分类失败：未打开书库"
		a.m.toasts.Show("保存分类失败", "未打开书库", v.ToastError)
		return
	}
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return
	}
	updated := model.BookClassification{
		Profile:    model.NormalizeProfile(c.Profile),
		Tags:       model.NormalizeTags(c.Tags),
		ParserHint: strings.TrimSpace(c.ParserHint),
	}
	if err := a.svc.SetBookClassification(context.Background(), bookID, updated); err != nil {
		a.m.library.ClassStatus = "保存分类失败：" + err.Error()
		a.m.status = "保存分类失败：" + err.Error()
		a.m.toasts.Show("保存分类失败", err.Error(), v.ToastError)
		return
	}
	a.refreshAll()
	// refreshAll rebuilt classification fields; mirror saved values into the open editor.
	a.m.library.ClassTags = model.NormalizeTags(updated.Tags)
	a.m.library.ClassProfile = model.NormalizeProfile(updated.Profile)
	if a.m.library.ClassProfile == "" {
		a.m.library.ClassProfile = model.ProfileNonfiction
	}
	a.m.library.ClassTagSource = model.TagSourceHuman
	a.m.library.ClassTagInput = ""
	a.m.library.ClassStatus = "已保存分类（人工确认 · human）"
	a.m.status = "书籍分类已保存（人工标签受保护）"
	a.m.toasts.Show("分类已保存", views.TruncateLabel(bookID, 24), v.ToastSuccess)
}

func (a *App) refreshPluginsState() {
	if a.svc == nil || a.svc.Lib == nil {
		a.syncPluginDerivedState()
		return
	}
	if path, err := library.DefaultPluginsConfigPath(); err == nil {
		a.m.settings.PluginsConfigPath = path
	}
	a.m.settings.PluginWarnings = a.svc.LegacyPluginWarnings()
	purge := map[string]bool{}
	for _, old := range a.m.settings.Plugins {
		purge[old.ID] = old.PurgeData
	}
	statuses, err := a.svc.ListPlugins()
	if err != nil {
		a.m.settings.Plugins = nil
		a.m.settings.PluginStatusMsg = "读取本机插件配置失败：" + err.Error()
		a.syncPluginDerivedState()
		return
	}
	plugins := make([]views.PluginInfo, 0, len(statuses))
	canonicalLib, libIdentity := "", ""
	if a.svc != nil && a.svc.Lib != nil {
		canonicalLib, libIdentity, _ = library.DirectoryIdentity(a.svc.Lib.Root)
	}
	var autoGrants []library.AutoGrant
	if strings.TrimSpace(a.m.settings.PluginsConfigPath) != "" {
		if mcfg, err := library.LoadMachinePlugins(a.m.settings.PluginsConfigPath); err == nil {
			autoGrants = mcfg.AutoGrants
		}
	}
	for _, p := range statuses {
		grantStatus := "not_granted"
		if p.LibraryGranted {
			grantStatus = "granted"
		} else {
			for _, g := range autoGrants {
				if g.PluginID == p.ID && g.LibraryPath == canonicalLib && (libIdentity == "" || g.LibraryIdentity == libIdentity) {
					grantStatus = "stale"
					break
				}
			}
		}
		info := views.PluginInfo{
			ID:                  p.ID,
			Name:                p.Name,
			Description:         p.Description,
			Version:             p.Version,
			Source:              p.Source,
			Processing:          p.Processing,
			Digest:              library.EffectiveDigest(p.MachineParserEntry),
			Command:             p.Command,
			Args:                append([]string(nil), p.Args...),
			Extensions:          append([]string(nil), p.Extensions...),
			Capabilities:        append([]string(nil), p.Capabilities...),
			AllowAuto:           p.AllowAuto,
			TimeoutSec:          p.TimeoutSec,
			EnvPass:             append([]string(nil), p.EnvPass...),
			OCRFallback:         p.OCRFallback,
			OCRTarget:           p.OCRTarget,
			ByProfile:           append([]string(nil), p.ByProfile...),
			ByExt:               append([]string(nil), p.ByExt...),
			Enabled:             p.Enabled,
			LibraryGranted:      p.LibraryGranted,
			HasSettings:         p.HasSettings,
			ConfigStatus:        p.ConfigStatus,
			ConfigRev:           p.ConfigRev,
			ConfigTrustDigest:   p.ConfigTrustDigest,
			EffectiveProcessing: p.EffectiveProcessing,
			ActiveEndpoints:     append([]string(nil), p.ActiveEndpoints...),
			GrantStatus:         grantStatus,
			PurgeData:           purge[p.ID],
		}
		if strings.TrimSpace(info.Name) == "" {
			info.Name = p.ID
		}
		if strings.TrimSpace(info.Processing) == "" {
			info.Processing = "local"
		}
		if strings.TrimSpace(info.EffectiveProcessing) == "" {
			info.EffectiveProcessing = info.Processing
		}
		if strings.TrimSpace(info.Source) == "" {
			info.Source = "manual"
		}
		if res, ok := a.pluginTests[p.ID]; ok && res.Digest == info.Digest && res.ConfigRev == info.ConfigRev {
			info.TestStatus = res.Status
			info.TestErrors = append([]string(nil), res.Errors...)
		}
		if a.pluginTesting[p.ID] {
			info.Testing = true
		}
		plugins = append(plugins, info)
	}
	a.m.settings.Plugins = plugins
	a.syncPluginDerivedState()
}

func (a *App) syncPluginDerivedState() {
	if a.ocr == nil {
		a.ocr = &views.BookOCRState{}
	}
	a.m.library.OCR = a.ocr
	a.m.reader.OCR = a.ocr
	a.m.library.SupportedFormats = a.importFormatLabels()
	choice := a.selectOCRPlugin()
	a.m.library.OCRPluginID = choice.ID
	a.m.library.OCRPluginName = choice.Name
	a.m.library.OCRPluginHint = choice.TargetHint
	a.m.library.OCRNeedsConfig = choice.NeedsConfig
	a.m.reader.OCRPluginID = choice.ID
	a.m.reader.OCRPluginName = choice.Name
	a.m.reader.OCRPluginHint = choice.TargetHint
	a.m.reader.OCRNeedsConfig = choice.NeedsConfig
}

var builtinImportExtensions = []string{".epub", ".pdf", ".md", ".txt"}

func normalizeImportExt(raw string) string {
	ext := strings.ToLower(strings.TrimSpace(raw))
	if ext == "" {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return ext
}

func (a *App) importExtensions() []string {
	exts := append([]string(nil), builtinImportExtensions...)
	seen := map[string]bool{}
	for _, e := range exts {
		seen[e] = true
	}
	for _, p := range a.m.settings.Plugins {
		if !p.Enabled {
			continue
		}
		for _, raw := range p.Extensions {
			e := normalizeImportExt(raw)
			if e == "" || seen[e] {
				continue
			}
			seen[e] = true
			exts = append(exts, e)
		}
	}
	return exts
}

func importFormatTitle(ext string) string {
	switch ext {
	case ".epub":
		return "EPUB"
	case ".pdf":
		return "PDF"
	case ".md", ".markdown":
		return "Markdown"
	case ".txt":
		return "TXT"
	case ".docx":
		return "DOCX"
	case ".doc":
		return "DOC"
	case ".html", ".htm":
		return "HTML"
	case ".rtf":
		return "RTF"
	case ".pptx":
		return "PPTX"
	case ".xlsx":
		return "XLSX"
	default:
		return strings.ToUpper(strings.TrimPrefix(ext, "."))
	}
}

func (a *App) importFormatLabels() []string {
	exts := a.importExtensions()
	labels := make([]string, 0, len(exts))
	for _, e := range exts {
		labels = append(labels, importFormatTitle(e))
	}
	return labels
}

func (a *App) bookPickerOptions() (string, string) {
	exts := a.importExtensions()
	patterns := make([]string, 0, len(exts))
	titles := make([]string, 0, len(exts))
	for _, e := range exts {
		patterns = append(patterns, "*"+e)
		titles = append(titles, importFormatTitle(e))
	}
	return "选择电子书 (" + strings.Join(titles, " / ") + ")", strings.Join(patterns, ";")
}

func pluginSupportsImportExt(p views.PluginInfo, want string) bool {
	want = normalizeImportExt(want)
	for _, raw := range p.Extensions {
		if normalizeImportExt(raw) == want {
			return true
		}
	}
	return false
}

func pluginHasImportCapability(p views.PluginInfo, want string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	for _, c := range p.Capabilities {
		if strings.ToLower(strings.TrimSpace(c)) == want {
			return true
		}
	}
	return false
}

type ocrPluginChoice struct {
	ID          string
	Name        string
	TargetHint  string
	NeedsConfig bool
}

func pluginInfoNeedsConfig(p views.PluginInfo) bool {
	if !p.HasSettings {
		return false
	}
	return p.ConfigStatus != "ready" && p.ConfigStatus != "not_applicable"
}

func (a *App) selectOCRPlugin() ocrPluginChoice {
	configured := strings.TrimSpace(a.m.settings.ParserOCRParser)
	var fallback *ocrPluginChoice
	choiceFor := func(p views.PluginInfo) ocrPluginChoice {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			name = p.ID
		}
		choice := ocrPluginChoice{ID: p.ID, Name: name}
		if pluginInfoNeedsConfig(p) {
			choice.NeedsConfig = true
			return choice
		}
		mode := strings.ToLower(strings.TrimSpace(p.EffectiveProcessing))
		if mode == "" {
			mode = strings.ToLower(strings.TrimSpace(p.Processing))
		}
		if len(p.ActiveEndpoints) > 0 {
			switch mode {
			case "remote_service":
				choice.TargetHint = "远端服务：" + strings.Join(p.ActiveEndpoints, "、")
			case "local_service":
				choice.TargetHint = "本机服务：" + strings.Join(p.ActiveEndpoints, "、")
			}
		}
		return choice
	}
	for _, p := range a.m.settings.Plugins {
		if !p.Enabled || !pluginSupportsImportExt(p, ".pdf") || !pluginHasImportCapability(p, "ocr") {
			continue
		}
		choice := choiceFor(p)
		if fallback == nil {
			fc := choice
			fallback = &fc
		}
		if configured != "" && strings.EqualFold(configured, p.ID) {
			return choice
		}
	}
	if configured != "" && fallback == nil {
		return ocrPluginChoice{}
	}
	if fallback != nil {
		return *fallback
	}
	return ocrPluginChoice{}
}

func docLowText(doc *model.CanonicalDocument) bool {
	if doc == nil {
		return false
	}
	for _, flag := range doc.QualityFlags {
		if strings.EqualFold(strings.TrimSpace(flag), "low_text") {
			return true
		}
	}
	if doc.Quality != nil && doc.Quality.PageCount > 0 && len(doc.Quality.LowTextPages) > 0 {
		if 5*len(doc.Quality.LowTextPages) >= doc.Quality.PageCount {
			return true
		}
	}
	return false
}

func (a *App) cacheDocLowText(bookID, revID string, doc *model.CanonicalDocument) {
	if strings.TrimSpace(bookID) == "" || strings.TrimSpace(revID) == "" {
		return
	}
	if a.lowTextCache == nil {
		a.lowTextCache = map[string]bool{}
	}
	a.lowTextCache[bookID+"@"+revID] = docLowText(doc)
}

func readLowTextTail(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= 0 {
		return false
	}
	const maxTail = int64(64 * 1024)
	size := info.Size()
	if size > maxTail {
		size = maxTail
	}
	buf := make([]byte, size)
	if _, err := f.ReadAt(buf, info.Size()-size); err != nil && err.Error() != "EOF" {
		return false
	}
	tail := string(buf)
	idx := strings.LastIndex(tail, `"quality_flags"`)
	if idx < 0 {
		return false
	}
	rest := tail[idx:]
	colon := strings.Index(rest, ":")
	if colon < 0 {
		return false
	}
	rest = rest[colon+1:]
	start := strings.Index(rest, "[")
	if start < 0 {
		return false
	}
	arr := rest[start:]
	if end := strings.Index(arr, "]"); end >= 0 {
		arr = arr[:end+1]
	}
	return strings.Contains(arr, `"low_text"`)
}

func (a *App) bookLowText(bookID, revID string) bool {
	bookID, revID = strings.TrimSpace(bookID), strings.TrimSpace(revID)
	if a.svc == nil || a.svc.Lib == nil || bookID == "" || revID == "" {
		return false
	}
	key := bookID + "@" + revID
	if low, ok := a.lowTextCache[key]; ok {
		return low
	}
	low := readLowTextTail(a.svc.Lib.DocIRPath(bookID, revID))
	if a.lowTextCache == nil {
		a.lowTextCache = map[string]bool{}
	}
	a.lowTextCache[key] = low
	return low
}
