package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/configimport"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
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
	active      string // "library" | "wiki" | "map" | "book_mindmap" | "outputs" | "health" | "reader" | "thread" | "onboarding" | "settings"
	sidebarOpen bool
	openTabs    []string
	status      string
	tok         views.Tokens
	statePath   string

	importing      bool
	importProgress int

	// Per-instance document tab snapshots keyed by "reader:<bookID>",
	// "wiki:<slug>", or "thread:<threadID>".
	readerTabs map[string]views.ReaderViewState
	wikiTabs   map[string]views.WikiViewState
	threadTabs map[string]views.ThreadViewState
	mapTopics  []model.TopicCluster

	// FocusScope is the current single-library Focus Scope applied to the
	// library shelf, knowledge map, Wiki list, and Q&A context.
	FocusScope     model.Scope
	FocusLabel     string
	FocusBookIDs   []string
	focusAnchorMap map[string]string // anchorID -> bookID for scoped Wiki/Map filtering

	libraries      []LibraryEntry
	workspace      views.WorkspaceData
	pinboard       views.Pinboard
	bookmarks      views.Bookmarks
	lastExportPath string
	wikiPages      map[string]*model.WikiPage
	wikiPreview    map[string]bool

	library        views.LibraryViewState
	wiki           views.WikiViewState
	search         views.SearchViewState
	mapState       views.MapViewState
	bookMindmap    views.BookMindmapViewState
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

	// Sidebar thread filtering, context menu, and modals.
	threadFilterOpen    bool
	threadFilterQuery   string
	showArchivedThreads bool
	threadMenuID        string
	threadMenuOpen      bool
	renameThreadOpen    bool
	renameThreadID      string
	renameThreadInput   string
	deleteThreadOpen    bool
	deleteThreadID      string
	deleteThreadTitle   string

	// Apple Books × Vibrancy shell state.
	ambient          views.AmbientState
	maintDrawerOpen  bool
	scanOnlyFilter   bool
	atlasSub         string // "graph" | "mindmap" | "matrix"
	libSwitchOpen    bool
	companionTab     string // "trace" | "agent"
	readerAgentInput string
	readerAgentScope string // "book" | "shelf"

	// Global back/forward navigation history.
	navBack      []navSnapshot
	navForward   []navSnapshot
	navRestoring bool
}

type navSnapshot struct {
	Active          string
	WikiSlug        string
	ReaderBookID    string
	ReaderSectionID string
	ReaderBlockID   string
	ThreadID        string
	OutputID        string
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
		readerTabs:  map[string]views.ReaderViewState{},
		wikiTabs:    map[string]views.WikiViewState{},
		threadTabs:  map[string]views.ThreadViewState{},
		library: views.LibraryViewState{
			ViewMode: viewMode,
			SortBy:   sortBy,
		},
		wiki: views.WikiViewState{
			TypeFilter: "all",
		},
		search: views.SearchViewState{
			Filter: "all",
		},
		mapState: views.MapViewState{
			Mode:          "concept",
			Zoom:          1,
			OnlyCompiled:  true,
			HideOrphans:   true,
			HideIndex:     true,
			LocalDepth:    1,
			RelationKind:  "broader",
			EdgeThreshold: 0,
			Physics:       views.DefaultMapPhysics(),
		},
		outputs: views.OutputsViewState{
			FilterKind: "all",
		},
		health: views.HealthViewState{
			BuildMode: "inspect",
		},
		reader: views.ReaderViewState{
			Window:           2,
			TOCCollapsed:     true,
			SelectedPassage:  -1,
			CompareMode:      "book",
			ReaderFontSize:   16.5,
			ReaderLineHeight: 1.92,
		},
		thread: views.ThreadViewState{
			Title:      "新对话",
			OutputMode: "chat",
		},
		onboarding: views.OnboardingState{
			Step: 1,
		},
		settings: views.SettingsViewState{
			Category:             "general",
			DarkMode:             ds.DarkMode,
			UIFont:               ds.UIFont,
			ReadingFont:          readingFont,
			MonoFont:             ds.MonoFont,
			Density:              density,
			FontSize:             v.SliderState{Value: fontSize},
			AppVersion:           AppVersion,
			AppDisplayVersion:    AppDisplayVersion,
			UpdateSource:         library.NormalizeUpdateSource(ds.UpdateSource),
			AutoCheckUpdates:     ds.EffectiveAutoCheckUpdates(),
			SkippedUpdateVersion: ds.SkippedUpdateVersion,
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
		atlasSub:         "graph",
		companionTab:     "trace",
		readerAgentScope: "book",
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
	st.onboarding.HasModels = strings.TrimSpace(lib.Config.LLM.StrongModel) != ""
	st.library.HasModels = st.onboarding.HasModels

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
	st.settings.DefaultMode = lib.Config.Build.DefaultMode
	if st.settings.DefaultMode == "" || st.settings.DefaultMode == "preview" {
		st.settings.DefaultMode = "inspect"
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
	st.wiki.CustomTypeFilters = customWikiTypeFilters(pts)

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
	st.onboarding.HasMagpie = len(st.settings.MagpieSources) > 0
}

func (a *App) syncLibraryBuildMeta() {
	a.m.library.HasModels = a.m.onboarding.HasModels
	a.m.library.Building = a.m.health.Building
	a.m.library.BuildStage = a.m.health.BuildStage
	a.m.library.BuildProgress = a.m.health.BuildProgress
	a.m.library.UnmatchedWorks = a.m.health.UnmatchedWorks
}

func (a *App) resolveAnchorLabels(ctx context.Context, anchorIDs []string) map[string]string {
	if len(anchorIDs) == 0 || a.svc == nil || a.svc.Meta == nil {
		return nil
	}
	titleByBook := make(map[string]string, len(a.m.library.Books))
	for _, b := range a.m.library.Books {
		titleByBook[b.ID] = b.Title
	}
	out := make(map[string]string, len(anchorIDs))
	idx := 0
	for _, aid := range anchorIDs {
		aid = strings.TrimSpace(aid)
		if aid == "" {
			continue
		}
		if _, exists := out[aid]; exists {
			continue
		}
		idx++
		anc, err := a.svc.Meta.GetAnchor(ctx, aid)
		if err != nil || anc == nil {
			out[aid] = fmt.Sprintf("[引文 %d]", idx)
			continue
		}
		bookTitle := strings.TrimSpace(titleByBook[anc.BookID])
		if bookTitle == "" {
			out[aid] = fmt.Sprintf("[引文 %d]", idx)
			continue
		}
		shortTitle := views.TruncateLabel(bookTitle, 10)
		if anc.PageLabel != "" {
			out[aid] = fmt.Sprintf("[%d] 《%s》 p.%s", idx, shortTitle, anc.PageLabel)
		} else {
			out[aid] = fmt.Sprintf("[%d] 《%s》", idx, shortTitle)
		}
	}
	return out
}

func (a *App) resolveAnchorPreviews(ctx context.Context, anchorIDs []string) map[string]views.CitePreview {
	if len(anchorIDs) == 0 || a.svc == nil || a.svc.Meta == nil {
		return nil
	}
	titleByBook := make(map[string]string, len(a.m.library.Books))
	for _, b := range a.m.library.Books {
		titleByBook[b.ID] = b.Title
	}
	out := make(map[string]views.CitePreview, len(anchorIDs))
	for _, aid := range anchorIDs {
		aid = strings.TrimSpace(aid)
		if aid == "" {
			continue
		}
		if _, exists := out[aid]; exists {
			continue
		}
		anc, err := a.svc.Meta.GetAnchor(ctx, aid)
		if err != nil || anc == nil {
			continue
		}
		secLabel := anc.SectionID
		if anc.PageLabel != "" {
			secLabel = "p." + anc.PageLabel
		}
		out[aid] = views.CitePreview{
			BookID:       anc.BookID,
			BookTitle:    orDefaultStr(titleByBook[anc.BookID], anc.BookID),
			SectionTitle: secLabel,
			Excerpt:      anc.Exact,
			Status:       string(anc.Status),
		}
	}
	return out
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
	if pb, pbErr := views.LoadPinboard(lib.Root); pbErr != nil {
		a.m.pinboard = views.Pinboard{}
		a.m.status = "加载证据板失败：" + pbErr.Error()
		a.m.toasts.Show("加载证据板失败", pbErr.Error(), v.ToastError)
	} else {
		a.m.pinboard = pb
	}
	a.syncPinboardView()
	a.verifyPinboardStatuses()
	if bm, bmErr := views.LoadBookmarks(lib.Root); bmErr != nil {
		a.m.bookmarks = views.Bookmarks{}
		a.m.toasts.Show("加载书签失败", bmErr.Error(), v.ToastError)
	} else {
		a.m.bookmarks = bm
	}
	a.syncBookmarksView()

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
	a.m.settings.RecentLibraries = recentOpts

	// Load books with bulk stats (avoids per-book ListSections/ListAnchorsByBook N+1).
	books, _ := a.svc.Meta.ListBooks(ctx)
	stats, _ := a.svc.ListBookStats(ctx)
	var cards []views.BookCard
	a.m.focusAnchorMap = map[string]string{}
	for _, b := range books {
		st := stats[b.BookID]
		class := a.effectiveBookClassification(lib, &b)
		title := strings.TrimSpace(class.Title)
		if title == "" {
			title = b.Title
		}
		author := strings.TrimSpace(class.Author)
		if author == "" {
			author = b.Author
		}
		workID := strings.TrimSpace(class.WorkID)
		if workID == "" {
			workID = b.WorkID
		}
		cards = append(cards, views.BookCard{
			ID:               b.BookID,
			Title:            title,
			Author:           author,
			WorkID:           workID,
			IndexOnly:        class.IndexOnly || b.IndexOnly,
			Format:           b.Format,
			Lang:             b.Language,
			Sections:         st.SectionCount,
			CardCount:        st.CardCount,
			WikiCount:        st.AnchorCount,
			NeedsReviewCount: st.NeedsReviewCount,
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
	a.refreshReviewQueues(ctx, books, stats)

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
	a.refreshCurationItems(lib)
	a.refreshUnmatchedWorks(ctx)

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
			for i := range a.m.workspace.Threads {
				if !a.m.workspace.Threads[i].Archived {
					cur = &a.m.workspace.Threads[i]
					break
				}
			}
		}
		if cur == nil {
			cur = &a.m.workspace.Threads[0]
		}
		a.m.thread.ThreadID = cur.ID
		a.m.thread.Title = cur.Title
		a.m.thread.Messages = cur.Messages
		a.m.thread.Pinned = cur.Pinned
		a.m.thread.Archived = cur.Archived
		a.m.thread.SelectedModel = cur.Model
		if cur.Depth != "" {
			a.m.thread.Depth = cur.Depth
		} else if a.m.thread.Depth == "" {
			a.m.thread.Depth = "standard"
		}
		a.m.thread.Scope = cloneModelScope(cur.Scope)
		a.m.thread.ScopeShelfIDs = append([]string(nil), cur.ScopeShelfIDs...)
		a.m.thread.SelectedEvidence = append([]views.QueryRef(nil), cur.SelectedEvidence...)
		if a.m.thread.OutputMode == "" {
			a.m.thread.OutputMode = "chat"
		}
		var citeIDs []string
		for _, m := range cur.Messages {
			citeIDs = append(citeIDs, m.Cites...)
		}
		a.m.thread.AnchorLabels = a.resolveAnchorLabels(ctx, citeIDs)
		a.saveThreadSnapshot()
	}

	if pending, pErr := pipeline.ListPendingAlignments(a.svc.Lib); pErr == nil && pending != nil {
		a.m.health.PendingAlignments = append([]string(nil), pending.BookIDs...)
	} else {
		a.m.health.PendingAlignments = nil
	}

	// Refresh plugin/parser settings state.
	a.refreshPluginsState()

	// Refresh unmatched works & review queue counts for the library and status bar.
	a.refreshUnmatchedWorks(ctx)
	a.syncLibraryBuildMeta()

	// Refresh Command Palette index.
	a.rebuildPaletteResults()
}

func (a *App) refreshReviewQueues(ctx context.Context, books []model.Book, stats map[string]storage.BookStats) {
	titleByBook := make(map[string]string, len(books))
	for _, b := range books {
		titleByBook[b.BookID] = b.Title
	}
	var items []views.HealthReviewItem
	for _, b := range books {
		if stats[b.BookID].NeedsReviewCount <= 0 {
			continue
		}
		anchors, err := a.svc.Meta.ListAnchorsByBook(ctx, b.BookID)
		if err != nil {
			continue
		}
		for _, anc := range anchors {
			if anc.Status != model.AnchorNeedsReview {
				continue
			}
			items = append(items, views.HealthReviewItem{
				AnchorID:         anc.AnchorID,
				BookID:           anc.BookID,
				BookTitle:        titleByBook[anc.BookID],
				SectionID:        anc.SectionID,
				Exact:            anc.Exact,
				CandidateExact:   anc.CandidateExact,
				CandidateBlockID: anc.CandidateBlockID,
				Note:             anc.MigrationNote,
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].BookID != items[j].BookID {
			return items[i].BookID < items[j].BookID
		}
		return items[i].AnchorID < items[j].AnchorID
	})
	a.m.health.ReviewItems = items
}

func (a *App) refreshCurationItems(lib *library.Library) {
	var items []views.CurationReviewItem
	if lib == nil {
		a.m.health.CurationItems = nil
		return
	}
	keys := make([]string, 0, len(lib.Aliases.Aliases))
	for k := range lib.Aliases.Aliases {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		aliases := lib.Aliases.Aliases[k]
		if len(aliases) == 0 {
			continue
		}
		items = append(items, views.CurationReviewItem{
			Kind:   "alias",
			Title:  k,
			Detail: "别名：" + strings.Join(aliases, "、"),
		})
	}
	for _, group := range lib.Merges.ForceMerge {
		if len(group) == 0 {
			continue
		}
		items = append(items, views.CurationReviewItem{
			Kind:   "merge",
			Title:  strings.Join(group, " → "),
			Detail: "强制合并为同一概念",
		})
	}
	for _, group := range lib.Merges.DoNotMerge {
		if len(group) == 0 {
			continue
		}
		items = append(items, views.CurationReviewItem{
			Kind:   "do_not_merge",
			Title:  strings.Join(group, " ≠ "),
			Detail: "禁止合并，保留独立条目",
		})
	}
	for _, d := range lib.Merges.Disambiguate {
		if strings.TrimSpace(d.Term) == "" {
			continue
		}
		var slugs []string
		for _, s := range d.Senses {
			if strings.TrimSpace(s.Slug) != "" {
				slugs = append(slugs, s.Slug)
			}
		}
		items = append(items, views.CurationReviewItem{
			Kind:   "disambiguate",
			Title:  d.Term,
			Detail: "歧义消解：" + strings.Join(slugs, " / "),
		})
	}
	a.m.health.CurationItems = items
}

func customWikiTypeFilters(pts []model.PageTypeSchema) []views.WikiTypeFilter {
	builtin := map[string]bool{
		"all": true, "topic": true, "theme": true, "concept": true,
		"person": true, "author": true, "figure": true, "place": true, "location": true,
		"event": true, "timeline": true, "work": true, "book": true,
		"claim": true, "proposition": true, "source": true, "primary_source": true,
		"overview": true, "index": true,
	}
	seen := map[string]bool{}
	var out []views.WikiTypeFilter
	for _, pt := range pts {
		key := strings.ToLower(strings.TrimSpace(pt.Type))
		if key == "" || builtin[key] || seen[key] {
			continue
		}
		seen[key] = true
		label := strings.TrimSpace(pt.TitlePrefix)
		if label == "" {
			label = views.WikiTypeLabel(key)
		}
		out = append(out, views.WikiTypeFilter{Key: key, Label: label})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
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
	if a.m.reader.BookID != "" && a.m.reader.SectionID != "" {
		ctx := context.Background()
		if blocks, err := a.svc.Meta.ListSectionBlocks(ctx, a.m.reader.SectionID); err == nil {
			a.refreshReaderBacklinks(ctx, a.m.reader.BookID, a.m.reader.SectionID, blocks)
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
	if strings.TrimSpace(a.m.wiki.Slug) != "" {
		a.saveWikiSnapshot()
	}
	a.m.wiki.Slug = pg.Slug
	a.m.wiki.Title = pg.Frontmatter.Title
	a.m.wiki.PageType = pg.Frontmatter.PageType
	a.m.wiki.Locked = pg.Frontmatter.Locked
	a.m.wiki.Preview = a.m.wikiPreview[pg.Slug]
	a.m.wiki.Markdown = pg.Body
	a.m.wiki.AnchorMap = pg.Frontmatter.Anchors
	var wikiAnchorIDs []string
	for _, aid := range pg.Frontmatter.Anchors {
		wikiAnchorIDs = append(wikiAnchorIDs, aid)
	}
	wikiAnchorIDs = append(wikiAnchorIDs, wiki.ExtractAnchorIDs(pg.Body)...)
	a.m.wiki.AnchorLabels = a.resolveAnchorLabels(context.Background(), wikiAnchorIDs)
	a.m.wiki.CitePreviews = a.resolveAnchorPreviews(context.Background(), wikiAnchorIDs)
	a.m.wiki.EditBody = pg.Body
	a.m.wiki.Editing = false
	a.m.wiki.Mode = "read"
	a.m.wiki.Backlinks = wiki.ExtractWikiLinks(pg.Body)
	a.m.wiki.Outgoing = append([]string(nil), pg.WikiLinks...)
	if len(a.m.wiki.Outgoing) == 0 {
		a.m.wiki.Outgoing = wiki.ExtractWikiLinks(pg.Body)
	}
	incoming := a.wikiIncomingBacklinks(pg.Slug)
	a.m.wiki.Incoming = incoming
	a.m.wiki.TOCJumpPending = false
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
	a.loadConceptClaims(pg.Slug)
	a.saveWikiSnapshot()
}

func (a *App) wikiIncomingBacklinks(slug string) []string {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil
	}
	seen := map[string]bool{}
	var incoming []string
	add := func(src string) {
		src = strings.TrimSpace(src)
		if src == "" || src == slug || seen[src] {
			return
		}
		seen[src] = true
		incoming = append(incoming, src)
	}
	if a.svc != nil && a.svc.Meta != nil {
		if links, err := a.svc.Meta.ListLinks(context.Background()); err == nil {
			for _, l := range links {
				if strings.TrimSpace(l.TargetSlug) == slug && strings.TrimSpace(l.SourceSlug) != slug {
					add(l.SourceSlug)
				}
			}
		}
	}
	// Fallback / supplement: scan loaded pages' outgoing wiki links so directly authored pages still resolve.
	slugs := make([]string, 0, len(a.m.wikiPages))
	for s := range a.m.wikiPages {
		slugs = append(slugs, s)
	}
	sort.Strings(slugs)
	for _, srcSlug := range slugs {
		pg := a.m.wikiPages[srcSlug]
		if pg == nil || pg.Slug == slug {
			continue
		}
		for _, target := range wiki.ExtractWikiLinks(pg.Body) {
			if wikiLinkTargetMatches(target, slug) {
				add(srcSlug)
				break
			}
		}
	}
	sort.Strings(incoming)
	return incoming
}

func wikiLinkTargetMatches(target, slug string) bool {
	t := strings.TrimSpace(target)
	s := strings.TrimSpace(slug)
	if t == "" || s == "" {
		return false
	}
	if t == s || strings.EqualFold(strings.TrimSuffix(t, ".md"), s) {
		return true
	}
	return filepath.Base(t) == filepath.Base(s)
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
		a.m.mapState.ConceptNodes = nil
		a.m.mapState.ConceptEdges = nil
		a.m.mapState.TaxonomyNodes = nil
		a.m.mapState.TaxonomyEdges = nil
		a.m.mapState.WorksNodes = nil
		a.m.mapState.WorksEdges = nil
		a.m.mapTopics = nil
		return
	}
	a.m.mapTopics = append([]model.TopicCluster(nil), mt.Topics...)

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

	// Attach book tag distributions to concept nodes for tag filtering.
	if len(mt.ConceptTagCounts) > 0 {
		tagsBySlug := map[string]map[string]int{}
		for cid, counts := range mt.ConceptTagCounts {
			slug := aliasToSlug[cid]
			if slug == "" {
				slug = cid
			}
			if tagsBySlug[slug] == nil {
				tagsBySlug[slug] = map[string]int{}
			}
			for tag, n := range counts {
				tagsBySlug[slug][tag] += n
			}
		}
		for i := range allNodes {
			counts := tagsBySlug[allNodes[i].Slug]
			if len(counts) == 0 {
				continue
			}
			tags := make([]string, 0, len(counts))
			for tag := range counts {
				tags = append(tags, tag)
			}
			sort.Strings(tags)
			allNodes[i].Tags = tags
		}
	}

	st := &a.m.mapState
	st.ConceptNodes = append([]views.MapNode(nil), allNodes...)
	st.ConceptEdges = append([]views.MapEdge(nil), allEdges...)
	if st.Mode == "" {
		st.Mode = "concept"
	}
	st.OnlyCompiled = len(a.m.wikiPages) >= 5 && len(allNodes) > 150
	st.HideOrphans = true
	st.HideIndex = true
	st.OnlyCompiled = st.OnlyCompiled && st.Mode == "concept"
	a.rebuildTaxonomyDataset()
	a.rebuildWorksDataset(ctx)
	if st.Mode == "concept" {
		st.AllNodes = append([]views.MapNode(nil), st.ConceptNodes...)
		st.AllEdges = append([]views.MapEdge(nil), st.ConceptEdges...)
		st.RebuildVisibleAndLayout()
	}
	a.refreshMapTagChoices()
}

func (a *App) loadReaderBook(bookID, sectionID, highlight string) {
	a.loadReaderBookCore(bookID, sectionID, highlight, "", false, true)
}

// openReaderAt is a history-recording navigation entry into the Reader at an exact section/passage.
func (a *App) openReaderAt(bookID, sectionID, highlight, targetBlockID string, recordHistory bool) {
	if recordHistory && !a.m.navRestoring {
		a.pushNav(a.captureNav())
	}
	a.loadReaderBookCore(bookID, sectionID, highlight, targetBlockID, true, true)
	a.setActiveTab("reader")
}

func (a *App) loadReaderBookCore(bookID, sectionID, highlight, targetBlockID string, highlightTarget, resume bool) {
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
	explicit := strings.TrimSpace(sectionID) != "" || strings.TrimSpace(highlight) != "" || strings.TrimSpace(targetBlockID) != ""
	resumeSeq := -1
	if resume && !explicit && strings.TrimSpace(bookID) != "" {
		if ds, err := library.LoadDesktopState(a.m.statePath); err == nil {
			if pos, ok := ds.BookReadingPos[bookID]; ok {
				resumeSeq = pos.Seq
				if strings.TrimSpace(sectionID) == "" && strings.TrimSpace(pos.SectionID) != "" {
					for _, ch := range chapters {
						if ch.SectionID == pos.SectionID {
							sectionID = pos.SectionID
							break
						}
					}
				}
			}
		}
	}
	if sectionID == "" && len(chapters) > 0 {
		sectionID = chapters[0].SectionID
	}
	secTitle := ""
	var passages []string
	var metas []views.ReaderPassage
	var blocks []model.Block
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
		blocks, _ = a.svc.Meta.ListSectionBlocks(ctx, sectionID)
		passages, metas = normalizeReaderPassagesWithMeta(blocks)
	}
	targetIdx := -1
	if strings.TrimSpace(targetBlockID) != "" {
		for i, meta := range metas {
			if meta.BlockID == targetBlockID {
				targetIdx = i
				break
			}
			for _, blk := range meta.Blocks {
				if blk.BlockID == targetBlockID {
					targetIdx = i
					break
				}
			}
			if targetIdx >= 0 {
				break
			}
		}
	}
	highlightIdx := -1
	if strings.TrimSpace(highlight) != "" {
		for i, text := range passages {
			if strings.Contains(text, highlight) {
				highlightIdx = i
				break
			}
		}
	}
	scrollIdx := -1
	if targetIdx >= 0 {
		scrollIdx = targetIdx
	} else if highlightIdx >= 0 {
		scrollIdx = highlightIdx
	} else if resumeSeq >= 0 && resumeSeq < len(passages) {
		scrollIdx = resumeSeq
	} else {
		scrollIdx = 0
		for i, meta := range metas {
			if firstPageIndex(meta.Locations) > 0 {
				scrollIdx = i
				break
			}
		}
	}
	if len(passages) == 0 {
		scrollIdx = 0
	}
	// Leave passage unselected on calm normal opens; pre-select only for explicit jumps.
	selected := -1
	if targetIdx >= 0 {
		selected = targetIdx
	} else if highlightIdx >= 0 {
		selected = highlightIdx
	}

	// Chapter footnotes with labels resolved from footnote references.
	var footnotes []views.ReaderFootnote
	if sectionID != "" {
		labelByID := map[string]string{}
		for _, blk := range blocks {
			for _, ref := range blk.FootnoteRefs {
				if ref.FootnoteID != "" && strings.TrimSpace(ref.Label) != "" {
					labelByID[ref.FootnoteID] = ref.Label
				}
			}
		}
		if fnBlocks, err := a.svc.Meta.ListSectionFootnotes(ctx, sectionID); err == nil {
			for i, fn := range fnBlocks {
				label := labelByID[fn.BlockID]
				if label == "" {
					label = footnoteLabelFromText(fn.RawText, i+1)
				}
				footnotes = append(footnotes, views.ReaderFootnote{
					BlockID:   fn.BlockID,
					Label:     label,
					Text:      strings.TrimSpace(fn.RawText),
					PageLabel: fn.PageLabel,
				})
			}
		}
	}

	a.saveReaderSnapshot()
	if prevBookID := strings.TrimSpace(a.m.reader.BookID); prevBookID != "" && prevBookID != bk.BookID {
		a.m.reader.CompareBookID = ""
		a.m.reader.CompareBookTitle = ""
		a.m.reader.CompareRevisionID = ""
		a.m.reader.CompareSectionID = ""
		a.m.reader.CompareSectionTitle = ""
		a.m.reader.CompareChapters = nil
		a.m.reader.ComparePassages = nil
		a.m.reader.ComparePassageBlocks = nil
		a.m.reader.ComparePassageMDs = nil
		a.m.reader.CompareBooks = nil
		a.m.reader.CompareError = ""
	}
	a.m.reader.BookID = bk.BookID
	a.m.reader.BookTitle = bk.Title
	a.m.reader.BookOrganized = false
	for _, card := range a.m.library.Books {
		if card.ID == bk.BookID {
			a.m.reader.BookOrganized = card.CardCount > 0
			break
		}
	}
	a.m.reader.RevisionID = bk.ActiveRevID
	a.m.reader.SectionID = sectionID
	a.m.reader.SectionTitle = secTitle
	a.m.reader.Chapters = chapters
	a.m.reader.Passages = passages
	a.m.reader.PassageBlocks = metas
	a.m.reader.PassageMDs = nil
	a.m.reader.Highlight = highlight
	a.m.reader.TargetBlockID = ""
	if highlightTarget {
		a.m.reader.TargetBlockID = strings.TrimSpace(targetBlockID)
	}
	a.m.reader.ScrollPassage = scrollIdx
	a.m.reader.ScrollToPassage = len(passages) > 0
	fnTargetIdx := -1
	if strings.TrimSpace(targetBlockID) != "" {
		for i, fn := range footnotes {
			if fn.BlockID == targetBlockID {
				fnTargetIdx = i
				break
			}
		}
	}
	a.m.reader.Footnotes = footnotes
	a.m.reader.FootnotesCollapsed = false
	a.m.reader.FootnoteScroll = fnTargetIdx >= 0
	a.m.reader.FootnoteScrollIndex = fnTargetIdx
	a.m.reader.HighlightFootnoteID = ""
	if fnTargetIdx >= 0 {
		a.m.reader.HighlightFootnoteID = targetBlockID
	}
	a.m.reader.FindQuery = ""
	a.m.reader.FindMatch = 0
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

	// Sync annotations and real inspector backlinks for this section.
	a.syncReaderAnnotations()
	a.refreshReaderBacklinks(ctx, bk.BookID, sectionID, blocks)
	a.loadSectionClaims(sectionID)
	if len(passages) > 0 {
		a.persistReaderPosition(bk.BookID, sectionID, selected)
	}
	if a.m.reader.CompareOpen {
		a.readerCompareChoices()
	}
	a.saveReaderSnapshot()
}

func footnoteLabelFromText(raw string, fallback int) string {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "[^") {
		if end := strings.Index(raw, "]"); end > 2 {
			return raw[2:end]
		}
	}
	return strconv.Itoa(fallback)
}

func (a *App) persistReaderPosition(bookID, sectionID string, seq int) {
	if strings.TrimSpace(bookID) == "" || strings.TrimSpace(a.m.statePath) == "" {
		return
	}
	_ = library.SaveDesktopPrefs(a.m.statePath, func(ds *library.DesktopState) {
		if ds.BookReadingPos == nil {
			ds.BookReadingPos = map[string]library.ReadingPosition{}
		}
		ds.BookReadingPos[bookID] = library.ReadingPosition{SectionID: sectionID, Seq: seq}
	})
}

func (a *App) lookupWikiPage(slug string) *model.WikiPage {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil
	}
	if pg := a.m.wikiPages[slug]; pg != nil {
		return pg
	}
	if a.svc == nil || a.svc.Lib == nil {
		return nil
	}
	rel := strings.TrimSuffix(filepath.ToSlash(slug), ".md")
	path := filepath.Join(a.svc.Lib.WikiDir(), filepath.FromSlash(rel)+".md")
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	pg, err := wiki.ParsePage(rel+".md", string(raw))
	if err != nil {
		return nil
	}
	return pg
}

func wikiCitationSnippet(body, anchorID string) string {
	var lines []string
	for _, line := range strings.Split(body, "\n") {
		lines = append(lines, line)
	}
	if anchorID != "" {
		marker := "[^" + anchorID + "]"
		for _, line := range lines {
			if strings.Contains(line, marker) {
				s := strings.TrimSpace(strings.ReplaceAll(line, marker, ""))
				s = strings.TrimSpace(strings.TrimLeft(s, "#>-* "))
				if s != "" {
					return views.TruncateLabel(s, 120)
				}
			}
		}
	}
	for _, line := range lines {
		s := strings.TrimSpace(strings.TrimLeft(line, "#>-* "))
		if s != "" {
			return views.TruncateLabel(s, 120)
		}
	}
	return ""
}

func (a *App) refreshReaderBacklinks(ctx context.Context, bookID, sectionID string, blocks []model.Block) {
	seen := map[string]bool{}
	var items []views.BacklinkItem
	add := func(bl model.Backlink) {
		slug := strings.TrimSpace(bl.WikiSlug)
		if slug == "" || seen[slug] {
			return
		}
		seen[slug] = true
		pg := a.lookupWikiPage(slug)
		title := strings.TrimSpace(bl.WikiTitle)
		pageType := ""
		body := ""
		if pg != nil {
			if title == "" {
				title = pg.Frontmatter.Title
			}
			pageType = pg.Frontmatter.PageType
			body = pg.Body
		}
		if title == "" {
			title = slug
		}
		snippet := ""
		if body != "" {
			snippet = wikiCitationSnippet(body, bl.AnchorID)
		}
		if snippet == "" {
			snippet = "引用了本章节原典内容。"
		}
		items = append(items, views.BacklinkItem{Slug: slug, Title: title, PageType: pageType, Snippet: snippet})
	}
	for _, blk := range blocks {
		if strings.TrimSpace(blk.BlockID) == "" {
			continue
		}
		if bls, err := a.svc.Meta.ListBacklinksForBlock(ctx, blk.BlockID); err == nil {
			for _, b := range bls {
				add(b)
			}
		}
	}
	var sectionAnchorIDs []string
	if sectionID != "" {
		blockIDs := make(map[string]bool, len(blocks))
		for _, blk := range blocks {
			blockIDs[blk.BlockID] = true
		}
		if anchors, err := a.svc.Meta.ListAnchorsByBook(ctx, bookID); err == nil {
			for _, anc := range anchors {
				if anc.SectionID != sectionID && !blockIDs[anc.BlockID] {
					continue
				}
				sectionAnchorIDs = append(sectionAnchorIDs, anc.AnchorID)
				if bls, err := a.svc.Meta.ListBacklinksForAnchor(ctx, anc.AnchorID); err == nil {
					for _, b := range bls {
						add(b)
					}
				}
			}
		}
	}
	// Exact citation fallback: directly-authored Wiki pages that cite a known section anchor.
	if len(sectionAnchorIDs) > 0 && len(a.m.wikiPages) > 0 {
		slugs := make([]string, 0, len(a.m.wikiPages))
		for slug := range a.m.wikiPages {
			slugs = append(slugs, slug)
		}
		sort.Strings(slugs)
		for _, slug := range slugs {
			pg := a.m.wikiPages[slug]
			if pg == nil {
				continue
			}
			for _, aid := range sectionAnchorIDs {
				if strings.Contains(pg.Body, "[^"+aid+"]") {
					title := pg.Frontmatter.Title
					if title == "" {
						title = pg.Slug
					}
					add(model.Backlink{AnchorID: aid, WikiSlug: pg.Slug, WikiTitle: title})
					break
				}
			}
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Slug < items[j].Slug })
	a.m.inspector.Backlinks = items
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
		{Kind: "view", ID: "map", Title: "知识地图", Subtitle: "2D 概念图谱与别名合并"},
		{Kind: "view", ID: "outputs", Title: "产出工作台", Subtitle: "长文报告 / PPT / 对比大纲"},
		{Kind: "view", ID: "health", Title: "校对与维护", Subtitle: "AI 整理 / 索引 / 一致性检查"},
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
	for _, th := range a.m.workspace.Threads {
		sub := "对话"
		if th.Archived {
			sub = "已归档"
		} else if th.Pinned {
			sub = "已置顶"
		}
		items = append(items, views.PaletteItem{
			Kind:     "thread",
			ID:       th.ID,
			Title:    orDefaultStr(th.Title, "新对话"),
			Subtitle: sub,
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
		bid := a.m.focusAnchorMap[id]
		if bid == "" && a.svc != nil && a.svc.Meta != nil {
			if anc, err := a.svc.Meta.GetAnchor(context.Background(), id); err == nil && anc != nil {
				bid = anc.BookID
				if a.m.focusAnchorMap != nil && bid != "" {
					a.m.focusAnchorMap[id] = bid
				}
			}
		}
		if bid != "" && scopeSet[bid] {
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
	tagSet := map[string]bool{}
	profileSet := map[string]bool{}
	for _, c := range cards {
		for _, tag := range c.Tags {
			if tag = strings.TrimSpace(tag); tag != "" {
				tagSet[tag] = true
			}
		}
		if pf := strings.TrimSpace(c.Profile); pf != "" {
			profileSet[pf] = true
		}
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
	tags := make([]string, 0, len(tagSet))
	for tag := range tagSet {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	a.m.thread.TagChoices = tags
	profiles := make([]string, 0, len(profileSet))
	for pf := range profileSet {
		profiles = append(profiles, pf)
	}
	sort.Strings(profiles)
	a.m.thread.ProfileChoices = profiles
	a.m.thread.ShelfChoices = append([]views.ShelfOption(nil), a.m.library.Shelves...)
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
	a.m.library.ClassTitle = book.Title
	a.m.library.ClassAuthor = book.Author
	a.m.library.ClassWorkID = book.WorkID
	a.m.library.ClassIndexOnly = book.IndexOnly
	a.m.library.ClassConfirmDelete = false
	a.m.library.ClassTags = append([]string(nil), model.NormalizeTags(book.Tags)...)
	a.m.library.ClassProfile = model.NormalizeProfile(book.Profile)
	if a.m.library.ClassProfile == "" {
		a.m.library.ClassProfile = model.ProfileNonfiction
	}
	a.m.library.ClassPrimaryLens = ""
	a.m.library.ClassSecondaryLenses = nil
	a.m.library.ClassSuggestedLens = ""
	if a.svc != nil && a.svc.Lib != nil {
		cls := a.svc.Lib.Classification(book.ID, "")
		a.m.library.ClassPrimaryLens = strings.ToLower(strings.TrimSpace(cls.PrimaryLens))
		a.m.library.ClassSecondaryLenses = append([]string(nil), cls.SecondaryLenses...)
		if a.svc.Meta != nil {
			if bk, bErr := a.svc.Meta.GetBook(context.Background(), book.ID); bErr == nil && bk != nil {
				if xray, xErr := pipeline.LoadBookXRay(a.svc.Lib, bk.BookID, bk.ActiveRevID); xErr == nil && xray != nil {
					a.m.library.ClassSuggestedLens = strings.ToLower(strings.TrimSpace(xray.SuggestedPrimaryLens))
				}
			}
		}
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
		Title:      strings.TrimSpace(c.Title),
		Author:     strings.TrimSpace(c.Author),
		WorkID:     strings.TrimSpace(c.WorkID),
		IndexOnly:  c.IndexOnly,
		Profile:    model.NormalizeProfile(c.Profile),
		Tags:       model.NormalizeTags(c.Tags),
		ParserHint: strings.TrimSpace(c.ParserHint),
	}
	var existing *views.BookCard
	for i := range a.m.library.Books {
		if a.m.library.Books[i].ID == bookID {
			existing = &a.m.library.Books[i]
			break
		}
	}
	if updated.Title == "" && existing != nil {
		updated.Title = strings.TrimSpace(existing.Title)
	}
	metaChanged := existing != nil && (existing.Title != updated.Title || existing.Author != updated.Author || existing.WorkID != updated.WorkID || existing.IndexOnly != updated.IndexOnly)
	ctx := context.Background()
	if updated.Title != "" || updated.Author != "" || updated.WorkID != "" || updated.IndexOnly || metaChanged {
		if err := a.svc.UpdateBookMetadata(ctx, bookID, updated.Title, updated.Author, updated.WorkID, updated.IndexOnly); err != nil {
			a.m.library.ClassStatus = "保存档案失败：" + err.Error()
			a.m.status = "保存档案失败：" + err.Error()
			a.m.toasts.Show("保存失败", err.Error(), v.ToastError)
			return
		}
	}
	if err := a.svc.SetBookClassification(ctx, bookID, updated); err != nil {
		a.m.library.ClassStatus = "保存分类失败：" + err.Error()
		a.m.status = "保存分类失败：" + err.Error()
		a.m.toasts.Show("保存分类失败", err.Error(), v.ToastError)
		return
	}
	a.refreshAll()
	// refreshAll rebuilt classification fields; mirror saved values into the open editor.
	a.m.library.ClassTitle = updated.Title
	a.m.library.ClassAuthor = updated.Author
	a.m.library.ClassWorkID = updated.WorkID
	a.m.library.ClassIndexOnly = updated.IndexOnly
	a.m.library.ClassTags = model.NormalizeTags(updated.Tags)
	a.m.library.ClassProfile = model.NormalizeProfile(updated.Profile)
	if a.m.library.ClassProfile == "" {
		a.m.library.ClassProfile = model.ProfileNonfiction
	}
	a.m.library.ClassTagSource = model.TagSourceHuman
	a.m.library.ClassSuggestedTags = model.NormalizeTags(updated.SuggestedTags)
	a.m.library.ClassSuggestedProfile = model.NormalizeProfile(updated.SuggestedProfile)
	a.m.library.ClassTagInput = ""
	a.m.library.ClassConfirmDelete = false
	a.m.library.ClassStatus = "已保存书籍信息"
	a.m.status = "已保存书籍信息"
	a.m.toasts.Show("已保存书籍信息", views.TruncateLabel(updated.Title, 24), v.ToastSuccess)
}

func (a *App) friendlyLockMsg(err error) string {
	if err == nil {
		return ""
	}
	if a.m.health.Building && strings.Contains(strings.ToLower(err.Error()), "lock") {
		return "后台深研正在运行，请先点击顶部「暂停」后再修改书目，已完成的深研进度会自动保留。"
	}
	return err.Error()
}

func (a *App) saveBookLens(bookID, primary string, secondary []string) {
	if a.svc == nil || a.svc.Lib == nil {
		return
	}
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return
	}
	cls, err := a.svc.SetBookLens(context.Background(), bookID, primary, secondary, nil)
	if err != nil {
		msg := a.friendlyLockMsg(err)
		a.m.library.ClassStatus = "保存阅读方式失败：" + msg
		a.m.toasts.Show("保存阅读方式失败", msg, v.ToastError)
		return
	}
	a.m.library.ClassPrimaryLens = cls.PrimaryLens
	a.m.library.ClassSecondaryLenses = append([]string(nil), cls.SecondaryLenses...)
	a.m.library.ClassStatus = "已更新阅读方式"
	if a.m.bookMindmap.BookID == bookID {
		a.m.bookMindmap.CurrentLens = cls.PrimaryLens
		a.m.bookMindmap.LensLabel = views.ReadingLensLabel(cls.PrimaryLens)
		if a.m.reader.BookID == bookID && a.m.reader.Mindmap != nil {
			a.m.reader.Mindmap.CurrentLens = cls.PrimaryLens
			a.m.reader.Mindmap.LensLabel = a.m.bookMindmap.LensLabel
		}
	}
	a.m.toasts.Show("已更新阅读方式", views.ReadingLensLabel(cls.PrimaryLens), v.ToastSuccess)
}

func (a *App) loadBookNotesState(bookID string) {
	a.m.reader.NotesPages = nil
	a.m.reader.NotesActiveSlug = ""
	a.m.reader.NotesTitle = ""
	a.m.reader.NotesMarkdown = ""
	a.m.reader.NotesAnchorMap = nil
	if a.svc == nil || a.svc.Lib == nil || strings.TrimSpace(bookID) == "" {
		return
	}
	prefix := bookID + "_d"
	var pages []views.WikiItem
	for _, it := range a.m.wiki.Items {
		if it.Slug == bookID || strings.HasPrefix(it.Slug, prefix) {
			pages = append(pages, it)
		}
	}
	sort.SliceStable(pages, func(i, j int) bool {
		if pages[i].Slug == bookID {
			return true
		}
		if pages[j].Slug == bookID {
			return false
		}
		return pages[i].Slug < pages[j].Slug
	})
	a.m.reader.NotesPages = pages
	if len(pages) > 0 {
		a.selectBookNoteSlug(pages[0].Slug)
		return
	}
	if pg, err := pipeline.ReadWikiPage(a.svc.Lib, bookID); err == nil && pg != nil {
		a.m.reader.NotesPages = []views.WikiItem{{Slug: bookID, Title: pg.Frontmatter.Title, PageType: pg.Frontmatter.PageType}}
		a.selectBookNoteSlug(bookID)
	}
}

func (a *App) selectBookNoteSlug(slug string) {
	if a.svc == nil || a.svc.Lib == nil || strings.TrimSpace(slug) == "" {
		return
	}
	pg, err := pipeline.ReadWikiPage(a.svc.Lib, slug)
	if err != nil || pg == nil {
		return
	}
	a.m.reader.NotesActiveSlug = slug
	a.m.reader.NotesTitle = pg.Frontmatter.Title
	a.m.reader.NotesMarkdown = pg.Body
	amap := map[string]string{}
	for _, id := range pg.Frontmatter.Anchors {
		amap[id] = id
	}
	a.m.reader.NotesAnchorMap = amap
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

// --- Navigation history -----------------------------------------------------

func (a *App) captureNav() navSnapshot {
	snap := navSnapshot{
		Active:          a.m.active,
		WikiSlug:        a.m.wiki.Slug,
		ReaderBookID:    a.m.reader.BookID,
		ReaderSectionID: a.m.reader.SectionID,
		ReaderBlockID:   a.m.reader.TargetBlockID,
		ThreadID:        a.m.thread.ThreadID,
		OutputID:        a.m.outputs.SelectedID,
	}
	if snap.ReaderBlockID == "" && a.m.reader.SelectedPassage >= 0 && a.m.reader.SelectedPassage < len(a.m.reader.PassageBlocks) {
		snap.ReaderBlockID = a.m.reader.PassageBlocks[a.m.reader.SelectedPassage].BlockID
	}
	return snap
}

func (a *App) pushNav(snap navSnapshot) {
	if a.m.navRestoring {
		return
	}
	a.m.navBack = append(a.m.navBack, snap)
	if len(a.m.navBack) > 60 {
		a.m.navBack = a.m.navBack[len(a.m.navBack)-60:]
	}
	a.m.navForward = nil
}

func (a *App) goBack() {
	if len(a.m.navBack) == 0 {
		return
	}
	cur := a.captureNav()
	target := a.m.navBack[len(a.m.navBack)-1]
	a.m.navBack = a.m.navBack[:len(a.m.navBack)-1]
	a.m.navForward = append(a.m.navForward, cur)
	a.restoreNav(target)
}

func (a *App) goForward() {
	if len(a.m.navForward) == 0 {
		return
	}
	cur := a.captureNav()
	target := a.m.navForward[len(a.m.navForward)-1]
	a.m.navForward = a.m.navForward[:len(a.m.navForward)-1]
	a.m.navBack = append(a.m.navBack, cur)
	a.restoreNav(target)
}

func (a *App) restoreNav(snap navSnapshot) {
	a.m.navRestoring = true
	defer func() { a.m.navRestoring = false }()
	switch snap.Active {
	case "reader":
		if strings.TrimSpace(snap.ReaderBookID) != "" {
			a.loadReaderBookCore(snap.ReaderBookID, snap.ReaderSectionID, "", snap.ReaderBlockID, true, false)
		}
		a.setActiveTab("reader")
	case "wiki":
		if strings.TrimSpace(snap.WikiSlug) != "" {
			a.selectWikiPage(snap.WikiSlug)
		}
		a.setActiveTab("wiki")
	case "thread":
		if strings.TrimSpace(snap.ThreadID) != "" {
			a.openThreadByID(snap.ThreadID, false)
		} else {
			a.setActiveTab("thread")
		}
	case "outputs":
		if strings.TrimSpace(snap.OutputID) != "" {
			a.m.outputs.SelectedID = snap.OutputID
			a.verifyOutputByID(snap.OutputID)
		}
		a.setActiveTab("outputs")
	case "search":
		a.setActiveTab("search")
	default:
		if snap.Active != "" {
			a.setActiveTab(snap.Active)
		}
	}
}

func (a *App) openWikiPage(slug string, recordHistory bool) {
	if slug == "" {
		return
	}
	if _, ok := a.m.wikiPages[slug]; !ok {
		if pg := a.lookupWikiPage(slug); pg != nil {
			a.m.wikiPages[slug] = pg
		} else {
			return
		}
	}
	if recordHistory && !a.m.navRestoring {
		a.pushNav(a.captureNav())
	}
	tabKey := "wiki:" + slug
	if a.m.wiki.Slug == slug || a.m.wikiTabs[tabKey].Slug == slug {
		a.setActiveTab(tabKey)
		return
	}
	a.selectWikiPage(slug)
	a.setActiveTab(tabKey)
}

func (a *App) openThreadByID(threadID string, recordHistory bool) {
	tabKey := "thread:" + threadID
	if a.m.thread.ThreadID == threadID || a.m.threadTabs[tabKey].ThreadID == threadID {
		if a.m.thread.ThreadID == threadID {
			a.m.thread.ScopeOpen = false
			a.saveThreadSnapshot()
		} else if snap, ok := a.m.threadTabs[tabKey]; ok {
			snap.ScopeOpen = false
			a.m.threadTabs[tabKey] = snap
		}
		if recordHistory && !a.m.navRestoring {
			a.pushNav(a.captureNav())
		}
		a.setActiveTab(tabKey)
		return
	}
	for _, th := range a.m.workspace.Threads {
		if th.ID != threadID {
			continue
		}
		if recordHistory && !a.m.navRestoring {
			a.pushNav(a.captureNav())
		}
		a.saveCurrentDocSnapshot()
		a.m.thread.ThreadID = th.ID
		a.m.thread.Title = th.Title
		a.m.thread.Messages = th.Messages
		a.m.thread.Pinned = th.Pinned
		a.m.thread.Archived = th.Archived
		a.m.thread.Input = ""
		a.m.thread.SelectedBookID = ""
		a.m.thread.SelectedModel = th.Model
		if th.Depth != "" {
			a.m.thread.Depth = th.Depth
		} else {
			a.m.thread.Depth = "standard"
		}
		a.m.thread.Busy = false
		a.m.thread.BusyNote = ""
		a.m.thread.OutOfScopeHints = nil
		a.m.thread.SelectedEvidence = append([]views.QueryRef(nil), th.SelectedEvidence...)
		a.m.thread.Scope = cloneModelScope(th.Scope)
		a.m.thread.ScopeShelfIDs = append([]string(nil), th.ScopeShelfIDs...)
		a.m.thread.Preflight = nil
		a.m.thread.ScopeOpen = false
		var citeIDs []string
		for _, m := range th.Messages {
			citeIDs = append(citeIDs, m.Cites...)
		}
		a.m.thread.AnchorLabels = a.resolveAnchorLabels(context.Background(), citeIDs)
		if len(th.BookIDs) > 0 {
			a.m.thread.SelectedBookID = th.BookIDs[0]
		}
		a.saveThreadSnapshot()
		a.setActiveTab(tabKey)
		return
	}
}

func (a *App) openOutputByID(outputID string, recordHistory bool) {
	if outputID == "" {
		return
	}
	if recordHistory && !a.m.navRestoring {
		a.pushNav(a.captureNav())
	}
	a.m.outputs.SelectedID = outputID
	a.verifyOutputByID(outputID)
	a.setActiveTab("outputs")
}

// --- Full-text discovery ----------------------------------------------------

func (a *App) openSearchView(query string) {
	if !a.m.navRestoring {
		a.pushNav(a.captureNav())
	}
	a.m.search.Query = strings.TrimSpace(query)
	a.setActiveTab("search")
	a.runSearch(a.m.search.Query)
}

func (a *App) openSearchHit(hit views.SearchHitItem) {
	if a.svc == nil {
		return
	}
	if !a.m.navRestoring {
		a.pushNav(a.captureNav())
	}
	ctx := context.Background()
	switch hit.Kind {
	case "passage":
		bookID := hit.BookID
		secID := hit.SectionID
		blockID := hit.BlockID
		if secID == "" && blockID != "" {
			if blk, err := a.svc.Meta.GetBlock(ctx, blockID); err == nil && blk != nil {
				secID = blk.SectionID
				if bookID == "" {
					bookID = blk.BookID
				}
			}
		}
		if (bookID == "" || secID == "") && hit.AnchorID != "" {
			if anc, err := a.svc.Meta.GetAnchor(ctx, hit.AnchorID); err == nil && anc != nil {
				if bookID == "" {
					bookID = anc.BookID
				}
				if blockID == "" {
					blockID = anc.BlockID
				}
				if secID == "" {
					if blk, err := a.svc.Meta.GetBlock(ctx, blockID); err == nil && blk != nil {
						secID = blk.SectionID
					}
				}
			}
		}
		if bookID == "" {
			return
		}
		a.loadReaderBookCore(bookID, secID, "", blockID, true, false)
		a.setActiveTab("reader")
	case "book":
		if hit.BookID == "" {
			return
		}
		a.loadReaderBookCore(hit.BookID, "", "", "", false, false)
		a.setActiveTab("reader")
	case "wiki":
		if hit.Slug == "" {
			return
		}
		a.selectWikiPage(hit.Slug)
		a.setActiveTab("wiki")
	case "thread":
		a.openThreadByID(hit.ThreadID, false)
	case "output":
		a.openOutputByID(hit.OutputID, false)
	case "annotation":
		var ann *views.Annotation
		for i := range a.m.workspace.Annotations {
			if a.m.workspace.Annotations[i].ID == hit.ID {
				ann = &a.m.workspace.Annotations[i]
				break
			}
		}
		if ann == nil {
			return
		}
		secID := ann.SectionID
		blockID := ""
		if ann.Anchor != nil {
			blockID = ann.Anchor.BlockID
			if secID == "" {
				secID = ann.Anchor.SectionID
			}
		}
		if secID == "" && blockID != "" {
			if blk, err := a.svc.Meta.GetBlock(ctx, blockID); err == nil && blk != nil {
				secID = blk.SectionID
			}
		}
		bookID := ann.BookID
		if bookID == "" {
			bookID = hit.BookID
		}
		if bookID == "" {
			return
		}
		a.loadReaderBookCore(bookID, secID, ann.Quote, blockID, true, false)
		a.setActiveTab("reader")
	}
}

func (a *App) runSearch(query string) {
	q := strings.TrimSpace(query)
	st := &a.m.search
	st.Query = q
	st.LastQuery = q
	st.ScopeLabel = a.m.FocusLabel
	st.ScopeActive = !a.m.FocusScope.IsEmpty()
	st.Message = ""
	st.Searching = false
	if q == "" {
		st.Hits = nil
		return
	}
	if a.svc == nil || a.svc.Lib == nil || a.svc.Meta == nil {
		st.Hits = nil
		st.Message = "书库尚未就绪，无法执行检索。"
		return
	}
	ctx := context.Background()
	lower := strings.ToLower(q)
	scopeSet := a.activeFocusBookSet()
	bookTitle := map[string]string{}
	for _, b := range a.m.library.Books {
		bookTitle[b.ID] = b.Title
	}
	var hits []views.SearchHitItem
	seen := map[string]bool{}
	add := func(h views.SearchHitItem) {
		key := h.Kind + "|" + h.ID + "|" + h.BlockID + "|" + h.Slug
		if seen[key] {
			return
		}
		seen[key] = true
		hits = append(hits, h)
	}

	// Passage hits (lexical + concept bridge retrieval, with optional bounded LLM term expansion).
	searchCtx := ctx
	if st.SearchExpand {
		var cancel context.CancelFunc
		searchCtx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	searchHits, err := a.svc.Search(searchCtx, storage.SearchQuery{
		Query:  q,
		Expand: st.SearchExpand,
		Scope:  a.m.FocusScope,
		Limit:  30,
	})
	if err != nil {
		st.Message = "原典检索暂不可用：" + err.Error() + "（仍显示本地匹配结果）"
	}
	for _, h := range searchHits {
		kind := strings.ToLower(strings.TrimSpace(h.Kind))
		if kind == "concept" && h.BookID == "" {
			continue
		}
		secID := h.SectionID
		blockID := h.BlockID
		bookID := h.BookID
		if bookID == "" && blockID != "" {
			if blk, gErr := a.svc.Meta.GetBlock(ctx, blockID); gErr == nil && blk != nil {
				bookID = blk.BookID
				if secID == "" {
					secID = blk.SectionID
				}
			}
		}
		if secID == "" && blockID != "" {
			if blk, gErr := a.svc.Meta.GetBlock(ctx, blockID); gErr == nil && blk != nil {
				secID = blk.SectionID
			}
		}
		if bookID == "" && h.AnchorID != "" {
			if anc, gErr := a.svc.Meta.GetAnchor(ctx, h.AnchorID); gErr == nil && anc != nil {
				bookID = anc.BookID
			}
		}
		if bookID == "" {
			continue
		}
		title := strings.TrimSpace(h.BookTitle)
		if title == "" {
			title = bookTitle[bookID]
		}
		sectionLabel := ""
		if len(h.SectionPath) > 0 {
			sectionLabel = strings.Join(h.SectionPath, " / ")
		}
		if title != "" && sectionLabel != "" {
			title = title + " · " + sectionLabel
		}
		subtitle := h.PageLabel
		if subtitle == "" {
			subtitle = h.Source
		}
		id := h.DocID
		if id == "" {
			id = blockID
		}
		add(views.SearchHitItem{
			Kind:      "passage",
			ID:        id,
			Title:     title,
			Subtitle:  subtitle,
			Snippet:   h.Snippet,
			BookID:    bookID,
			SectionID: secID,
			BlockID:   blockID,
			AnchorID:  h.AnchorID,
		})
	}

	// Wiki pages (local match, scope filtered).
	slugs := make([]string, 0, len(a.m.wikiPages))
	for slug := range a.m.wikiPages {
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)
	for _, slug := range slugs {
		pg := a.m.wikiPages[slug]
		if pg == nil {
			continue
		}
		if scopeSet != nil && !a.wikiPageInFocus(pg, scopeSet) {
			continue
		}
		text := pg.Frontmatter.Title + "\n" + pg.Slug + "\n" + pg.Body
		if !strings.Contains(strings.ToLower(text), lower) {
			continue
		}
		add(views.SearchHitItem{
			Kind:     "wiki",
			ID:       pg.Slug,
			Title:    orDefaultStr(pg.Frontmatter.Title, pg.Slug),
			Subtitle: "Wiki · " + pg.Frontmatter.PageType,
			Snippet:  localMatchSnippet(pg.Body, lower),
			Slug:     pg.Slug,
		})
	}

	// Books (local match).
	for _, b := range a.m.library.Books {
		if scopeSet != nil && !scopeSet[b.ID] {
			continue
		}
		text := strings.ToLower(strings.Join([]string{b.Title, b.Author, b.WorkID, b.ID, strings.Join(b.Tags, " ")}, "\n"))
		if !strings.Contains(text, lower) {
			continue
		}
		subtitle := b.Author
		if subtitle == "" {
			subtitle = b.Format
		}
		add(views.SearchHitItem{
			Kind:     "book",
			ID:       b.ID,
			Title:    b.Title,
			Subtitle: "书目 · " + subtitle,
			Snippet:  views.FormatBookCoverageText(b.CardCount, b.Sections),
			BookID:   b.ID,
		})
	}

	// Workspace threads (local match).
	for _, th := range a.m.workspace.Threads {
		if scopeSet != nil && len(th.BookIDs) > 0 {
			matched := false
			for _, id := range th.BookIDs {
				if scopeSet[id] {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		var sb strings.Builder
		sb.WriteString(th.Title)
		for _, msg := range th.Messages {
			sb.WriteString("\n")
			sb.WriteString(msg.Text)
		}
		if !strings.Contains(strings.ToLower(sb.String()), lower) {
			continue
		}
		sub := fmt.Sprintf("问答 · %d 条消息", len(th.Messages))
		if th.Archived {
			sub = "已归档 · " + sub
		}
		add(views.SearchHitItem{
			Kind:     "thread",
			ID:       th.ID,
			Title:    orDefaultStr(th.Title, "问答"),
			Subtitle: sub,
			Snippet:  localMatchSnippet(sb.String(), lower),
			ThreadID: th.ID,
		})
	}

	// Outputs (local match).
	for _, out := range a.m.workspace.Outputs {
		if scopeSet != nil && len(out.Cites) > 0 && !a.wikiCitesInScope(out.Cites, scopeSet) {
			continue
		}
		var sb strings.Builder
		sb.WriteString(out.Title)
		sb.WriteString("\n")
		sb.WriteString(out.Summary)
		sb.WriteString("\n")
		sb.WriteString(out.Markdown)
		for _, sl := range out.Slides {
			sb.WriteString("\n")
			sb.WriteString(sl.Title)
			for _, bl := range sl.Bullets {
				sb.WriteString("\n")
				sb.WriteString(bl)
			}
		}
		for _, row := range out.Rows {
			sb.WriteString("\n")
			sb.WriteString(row.Section + "\n" + row.Claim + "\n" + row.Support)
		}
		if !strings.Contains(strings.ToLower(sb.String()), lower) {
			continue
		}
		add(views.SearchHitItem{
			Kind:     "output",
			ID:       out.ID,
			Title:    orDefaultStr(out.Title, "产出"),
			Subtitle: "产出 · " + out.Kind,
			Snippet:  localMatchSnippet(sb.String(), lower),
			OutputID: out.ID,
		})
	}

	// Annotations (local match).
	for _, an := range a.m.workspace.Annotations {
		if scopeSet != nil && !scopeSet[an.BookID] {
			continue
		}
		text := strings.ToLower(strings.Join([]string{an.Note, an.Quote, strings.Join(an.Tags, " ")}, "\n"))
		if !strings.Contains(text, lower) {
			continue
		}
		title := orDefaultStr(bookTitle[an.BookID], an.BookID)
		snippet := strings.TrimSpace(an.Note)
		if snippet == "" {
			snippet = strings.TrimSpace(an.Quote)
		}
		item := views.SearchHitItem{
			Kind:      "annotation",
			ID:        an.ID,
			Title:     title,
			Subtitle:  "批注",
			Snippet:   views.TruncateLabel(snippet, 140),
			BookID:    an.BookID,
			SectionID: an.SectionID,
		}
		if an.Anchor != nil {
			item.BlockID = an.Anchor.BlockID
			item.AnchorID = an.Anchor.AnchorID
			if item.SectionID == "" {
				item.SectionID = an.Anchor.SectionID
			}
		}
		add(item)
	}

	st.Hits = hits
}

func localMatchSnippet(text, lowerQuery string) string {
	if lowerQuery == "" {
		return ""
	}
	lowerText := strings.ToLower(text)
	idx := strings.Index(lowerText, lowerQuery)
	if idx < 0 {
		idx = 0
	}
	start := idx - 30
	if start < 0 {
		start = 0
	}
	end := idx + len(lowerQuery) + 80
	if end > len(text) {
		end = len(text)
	}
	if start > len(text) {
		start = 0
	}
	s := strings.TrimSpace(strings.ReplaceAll(text[start:end], "\n", " "))
	return views.TruncateLabel(s, 140)
}

// --- Library dossier & shelf actions ---------------------------------------

func (a *App) saveShelf(def model.ShelfDefinition) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.library.ShelfStatus = "保存书架失败：未打开书库"
		a.m.toasts.Show("保存书架失败", "未打开书库", v.ToastError)
		return
	}
	name := strings.TrimSpace(def.Name)
	if name == "" {
		a.m.library.ShelfStatus = "书架名称不能为空"
		return
	}
	existing := append([]model.ShelfDefinition(nil), a.svc.Lib.Taxonomy.Shelves...)
	def.ID = strings.TrimSpace(def.ID)
	if def.ID == "" {
		used := map[string]bool{}
		for _, sh := range existing {
			used[sh.ID] = true
		}
		for i := 1; ; i++ {
			cand := "shelf-" + strconv.Itoa(i)
			if !used[cand] {
				def.ID = cand
				break
			}
		}
	}
	def.Name = name
	def.TagsAll = model.NormalizeTags(def.TagsAll)
	def.TagsAny = model.NormalizeTags(def.TagsAny)
	def.ExcludeTags = model.NormalizeTags(def.ExcludeTags)
	replaced := false
	for i := range existing {
		if existing[i].ID == def.ID {
			existing[i] = def
			replaced = true
			break
		}
	}
	if !replaced {
		existing = append(existing, def)
	}
	if err := a.svc.SaveShelves(context.Background(), existing); err != nil {
		a.m.library.ShelfStatus = "保存书架失败：" + err.Error()
		a.m.status = "保存书架失败：" + err.Error()
		a.m.toasts.Show("保存书架失败", err.Error(), v.ToastError)
		return
	}
	a.refreshAll()
	a.m.library.ShelfEditorOpen = false
	a.m.library.ShelfEditID = ""
	a.m.library.ShelfName = ""
	a.m.library.ShelfTagsAll = ""
	a.m.library.ShelfTagsAny = ""
	a.m.library.ShelfExcludeTags = ""
	a.m.library.ShelfProfiles = ""
	a.m.library.ShelfStatus = "已保存书架：" + name
	a.m.status = "已保存书架：" + name
	a.m.toasts.Show("书架已保存", name, v.ToastSuccess)
}

func (a *App) deleteShelf(id string) {
	if a.svc == nil || a.svc.Lib == nil || strings.TrimSpace(id) == "" {
		return
	}
	var kept []model.ShelfDefinition
	for _, sh := range a.svc.Lib.Taxonomy.Shelves {
		if sh.ID != id {
			kept = append(kept, sh)
		}
	}
	if err := a.svc.SaveShelves(context.Background(), kept); err != nil {
		a.m.library.ShelfStatus = "删除书架失败：" + err.Error()
		a.m.toasts.Show("删除书架失败", err.Error(), v.ToastError)
		return
	}
	a.refreshAll()
	a.m.library.ShelfStatus = "已删除书架"
	a.m.status = "已删除书架"
}

func (a *App) deleteLibraryBook(bookID string) {
	if a.svc == nil || a.svc.Meta == nil || strings.TrimSpace(bookID) == "" {
		return
	}
	res, err := a.svc.RemoveBook(context.Background(), bookID)
	if err != nil {
		a.m.library.ClassStatus = "删除书籍失败：" + err.Error()
		a.m.status = "删除书籍失败：" + err.Error()
		a.m.toasts.Show("删除书籍失败", err.Error(), v.ToastError)
		return
	}
	if a.m.library.ClassBookID == bookID {
		a.m.library.ClassBookID = ""
		a.m.library.ClassConfirmDelete = false
	}
	if a.m.library.DeleteBookID == bookID {
		a.m.library.DeleteBookID = ""
		a.m.library.DeleteBookTitle = ""
	}
	if a.m.library.SelectedBookID == bookID {
		a.m.library.SelectedBookID = ""
	}
	if a.m.reader.BookID == bookID {
		a.m.reader.BookID = ""
	}
	a.closeTabKey("reader:" + bookID)
	a.refreshAll()
	title := bookID
	if res != nil && strings.TrimSpace(res.Title) != "" {
		title = res.Title
	}
	a.m.status = "已删除书籍：" + title
	a.m.toasts.Show("书籍已删除", title, v.ToastSuccess)
}

func (a *App) reparseLibraryBook(bookID string) {
	if a.svc == nil || a.svc.Meta == nil || a.svc.Lib == nil || strings.TrimSpace(bookID) == "" {
		return
	}
	ctx := context.Background()
	bk, err := a.svc.Meta.GetBook(ctx, bookID)
	if err != nil || bk == nil {
		a.m.library.ClassStatus = "重新解析失败：未找到书籍"
		a.m.toasts.Show("重新解析失败", "未找到书籍", v.ToastError)
		return
	}
	srcPath := strings.TrimSpace(bk.SourcePath)
	if srcPath != "" && !filepath.IsAbs(srcPath) {
		srcPath = filepath.Join(a.svc.Lib.Root, filepath.FromSlash(srcPath))
	}
	if srcPath == "" {
		a.m.library.ClassStatus = "重新解析失败：缺少源文件路径"
		a.m.toasts.Show("重新解析失败", "缺少源文件路径", v.ToastError)
		return
	}
	if _, err := os.Stat(srcPath); err != nil {
		a.m.library.ClassStatus = "重新解析失败：源文件不可读"
		a.m.toasts.Show("重新解析失败", err.Error(), v.ToastError)
		return
	}
	a.m.library.ClassStatus = "正在重新解析…"
	res, err := a.svc.AddBook(ctx, srcPath, service.AddOptions{Reparse: true})
	if err != nil {
		a.m.library.ClassStatus = "重新解析失败：" + err.Error()
		a.m.status = "重新解析失败：" + err.Error()
		a.m.toasts.Show("重新解析失败", err.Error(), v.ToastError)
		return
	}
	a.refreshAll()
	msg := "重新解析完成"
	if res != nil {
		if res.Skipped {
			msg = "源文件未变化，已跳过重新解析"
		} else {
			msg = fmt.Sprintf("重新解析完成：%d 章 / %d 块", res.Sections, res.Blocks)
		}
	}
	a.m.library.ClassStatus = msg
	a.m.status = msg
	a.m.toasts.Show("重新解析", msg, v.ToastSuccess)
}
