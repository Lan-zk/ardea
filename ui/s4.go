package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/ui/views"
	v "github.com/vivaui/viva/ui"
)

// --- Pinboard-sourced Markdown / Outline generation -------------------------

func (a *App) generateOutputFromPinboard(kind string) {
	kind = strings.TrimSpace(kind)
	if kind != "md" && kind != "outline" {
		a.m.toasts.Show("无法生成产出", "仅支持基于证据板生成综述或大纲", v.ToastError)
		return
	}
	if a.svc == nil || a.svc.Lib == nil {
		a.m.toasts.Show("无法生成产出", "未打开书库", v.ToastError)
		return
	}
	if a.engine == nil {
		a.m.toasts.Show("无法生成产出", "检索引擎未就绪", v.ToastError)
		return
	}
	items := append([]views.PinboardItem(nil), a.m.pinboard.Items...)
	if len(items) == 0 {
		a.m.toasts.Show("证据板为空", "请先固定至少一条原典证据", v.ToastWarning)
		return
	}
	refs := make([]views.QueryRef, 0, len(items))
	for _, it := range items {
		ref := it.Ref
		if strings.TrimSpace(ref.BlockID) == "" {
			continue
		}
		refs = append(refs, ref)
	}
	if len(refs) == 0 {
		a.m.toasts.Show("无法生成产出", "证据板中的条目缺少可回投的原典段落", v.ToastError)
		return
	}
	title := "证据板综述"
	if kind == "outline" {
		title = "证据板大纲"
	}
	targetSvc := a.svc
	targetEngine := a.engine
	root := targetSvc.Lib.Root
	ctx, _, gen, done := a.beginBackground()
	a.m.status = "正在基于证据板生成..."
	a.m.toasts.Show("正在生成", "基于证据板整理 "+title, v.ToastInfo)
	go func() {
		defer done()
		doc, err := targetEngine.GenerateStructuredOutput(ctx, pipeline.StructuredOutputOptions{
			Question:         title,
			Kind:             kind,
			SelectedEvidence: refs,
		})
		a.post(func() {
			if a.libGenNow() != gen {
				return
			}
			if err != nil {
				a.m.status = "生成产出失败：" + err.Error()
				a.m.toasts.Show("生成产出失败", err.Error(), v.ToastError)
				return
			}
			if doc == nil {
				a.m.status = "生成产出失败：空结果"
				a.m.toasts.Show("生成产出失败", "模型返回了空结果", v.ToastError)
				return
			}
			if strings.TrimSpace(doc.Title) == "" {
				doc.Title = title
			}
			now := views.NowStamp()
			doc.CreatedAt = now
			doc.UpdatedAt = now
			if err := views.SaveOutput(root, doc); err != nil {
				a.m.status = "保存产出失败：" + err.Error()
				a.m.toasts.Show("保存产出失败", err.Error(), v.ToastError)
				return
			}
			saved := *doc
			a.m.workspace.Outputs = append([]views.OutputDoc{saved}, a.m.workspace.Outputs...)
			a.m.outputs.Items = a.m.workspace.Outputs
			a.m.outputs.SelectedID = saved.ID
			a.m.outputs.FilterKind = "all"
			a.verifyOutputByID(saved.ID)
			a.rebuildPaletteResults()
			a.m.status = "已基于证据板生成产出：" + saved.Title
			a.m.toasts.Show("已生成产出", saved.Title, v.ToastSuccess)
		})
	}()
}

// --- Multi-instance document tabs -------------------------------------------

func docTabKind(key string) string {
	if i := strings.IndexByte(key, ':'); i > 0 {
		return key[:i]
	}
	return key
}

func isDocTabKind(kind string) bool {
	return kind == "reader" || kind == "wiki" || kind == "thread"
}

func (a *App) currentTabKey() string {
	switch a.m.active {
	case "reader":
		if id := strings.TrimSpace(a.m.reader.BookID); id != "" {
			return "reader:" + id
		}
	case "wiki":
		if slug := strings.TrimSpace(a.m.wiki.Slug); slug != "" {
			return "wiki:" + slug
		}
	case "thread":
		if id := strings.TrimSpace(a.m.thread.ThreadID); id != "" {
			return "thread:" + id
		}
	}
	return a.m.active
}

func (a *App) normalizeTabKey(key string) string {
	if key == "" {
		return ""
	}
	if strings.Contains(key, ":") {
		return key
	}
	switch key {
	case "reader":
		if id := strings.TrimSpace(a.m.reader.BookID); id != "" {
			return "reader:" + id
		}
	case "wiki":
		if slug := strings.TrimSpace(a.m.wiki.Slug); slug != "" {
			return "wiki:" + slug
		}
	case "thread":
		if id := strings.TrimSpace(a.m.thread.ThreadID); id != "" {
			return "thread:" + id
		}
	}
	return key
}

func (a *App) ensureOpenTab(key string) {
	if key == "" {
		return
	}
	for _, t := range a.m.openTabs {
		if t == key {
			return
		}
	}
	kind := docTabKind(key)
	if kind != key {
		for i, t := range a.m.openTabs {
			if t == kind {
				a.m.openTabs[i] = key
				return
			}
		}
	}
	a.m.openTabs = append(a.m.openTabs, key)
}

func cloneModelScope(in model.Scope) model.Scope {
	return model.Scope{
		BookIDs:     append([]string(nil), in.BookIDs...),
		TagsAll:     append([]string(nil), in.TagsAll...),
		TagsAny:     append([]string(nil), in.TagsAny...),
		ExcludeTags: append([]string(nil), in.ExcludeTags...),
		Profiles:    append([]string(nil), in.Profiles...),
	}
}

func cloneReaderViewState(in views.ReaderViewState) views.ReaderViewState {
	out := in
	out.Chapters = append([]views.ReaderChapter(nil), in.Chapters...)
	out.Passages = append([]string(nil), in.Passages...)
	out.PassageBlocks = append([]views.ReaderPassage(nil), in.PassageBlocks...)
	out.PassageMDs = append([]views.MarkdownBlockState(nil), in.PassageMDs...)
	out.Footnotes = append([]views.ReaderFootnote(nil), in.Footnotes...)
	out.Bookmarks = append([]views.Bookmark(nil), in.Bookmarks...)
	out.CompareChapters = append([]views.ReaderChapter(nil), in.CompareChapters...)
	out.ComparePassages = append([]string(nil), in.ComparePassages...)
	out.ComparePassageBlocks = append([]views.ReaderPassage(nil), in.ComparePassageBlocks...)
	out.ComparePassageMDs = append([]views.MarkdownBlockState(nil), in.ComparePassageMDs...)
	out.CompareBooks = append([]views.BookChoice(nil), in.CompareBooks...)
	out.CompareWikiPages = append([]views.BookChoice(nil), in.CompareWikiPages...)
	if in.PagePreview.PNG != nil {
		out.PagePreview.PNG = append([]byte(nil), in.PagePreview.PNG...)
	}
	return out
}

func cloneWikiViewState(in views.WikiViewState) views.WikiViewState {
	out := in
	out.Paragraphs = append([]views.WikiParagraph(nil), in.Paragraphs...)
	out.Backlinks = append([]string(nil), in.Backlinks...)
	out.Incoming = append([]string(nil), in.Incoming...)
	out.Outgoing = append([]string(nil), in.Outgoing...)
	out.CustomTypeFilters = append([]views.WikiTypeFilter(nil), in.CustomTypeFilters...)
	if in.AnchorMap != nil {
		out.AnchorMap = make(map[string]string, len(in.AnchorMap))
		for k, v := range in.AnchorMap {
			out.AnchorMap[k] = v
		}
	}
	return out
}

func cloneThreadViewState(in views.ThreadViewState) views.ThreadViewState {
	out := in
	out.BookNames = append([]string(nil), in.BookNames...)
	out.OutOfScopeHints = append([]string(nil), in.OutOfScopeHints...)
	out.Scope = cloneModelScope(in.Scope)
	out.ScopeShelfIDs = append([]string(nil), in.ScopeShelfIDs...)
	out.TagChoices = append([]string(nil), in.TagChoices...)
	out.ProfileChoices = append([]string(nil), in.ProfileChoices...)
	out.ShelfChoices = append([]views.ShelfOption(nil), in.ShelfChoices...)
	out.ModelOptions = append([]views.ModelChoice(nil), in.ModelOptions...)
	out.BookChoices = append([]views.BookChoice(nil), in.BookChoices...)
	out.SelectedEvidence = append([]views.QueryRef(nil), in.SelectedEvidence...)
	out.Messages = make([]views.ThreadMessage, len(in.Messages))
	for i, msg := range in.Messages {
		cp := msg
		cp.Cites = append([]string(nil), msg.Cites...)
		cp.QueryRefs = append([]views.QueryRef(nil), msg.QueryRefs...)
		cp.ScopeBookIDs = append([]string(nil), msg.ScopeBookIDs...)
		cp.Trace = append([]views.AgentTraceStep(nil), msg.Trace...)
		out.Messages[i] = cp
	}
	out.StreamingTrace = append([]views.AgentTraceStep(nil), in.StreamingTrace...)
	if in.TraceExpanded != nil {
		out.TraceExpanded = make(map[string]bool, len(in.TraceExpanded))
		for k, v := range in.TraceExpanded {
			out.TraceExpanded[k] = v
		}
	}
	if in.QueryRefStatus != nil {
		out.QueryRefStatus = make(map[string]string, len(in.QueryRefStatus))
		for k, v := range in.QueryRefStatus {
			out.QueryRefStatus[k] = v
		}
	}
	return out
}

func (a *App) saveReaderSnapshot() {
	if a.m.readerTabs == nil {
		a.m.readerTabs = map[string]views.ReaderViewState{}
	}
	if id := strings.TrimSpace(a.m.reader.BookID); id != "" {
		// Do not create a new snapshot map entry while clearing a library.
		if a.svc == nil || a.svc.Lib == nil {
			return
		}
		a.m.readerTabs["reader:"+id] = cloneReaderViewState(a.m.reader)
	}
}

func (a *App) saveWikiSnapshot() {
	if a.m.wikiTabs == nil {
		a.m.wikiTabs = map[string]views.WikiViewState{}
	}
	if slug := strings.TrimSpace(a.m.wiki.Slug); slug != "" {
		if a.svc == nil || a.svc.Lib == nil {
			return
		}
		a.m.wikiTabs["wiki:"+slug] = cloneWikiViewState(a.m.wiki)
	}
}

func (a *App) saveThreadSnapshot() {
	if a.m.threadTabs == nil {
		a.m.threadTabs = map[string]views.ThreadViewState{}
	}
	if id := strings.TrimSpace(a.m.thread.ThreadID); id != "" {
		if a.svc == nil || a.svc.Lib == nil {
			return
		}
		a.m.threadTabs["thread:"+id] = cloneThreadViewState(a.m.thread)
	}
}

func (a *App) saveCurrentDocSnapshot() {
	switch a.m.active {
	case "reader":
		a.saveReaderSnapshot()
	case "wiki":
		a.saveWikiSnapshot()
	case "thread":
		a.saveThreadSnapshot()
	}
}

func (a *App) loadThreadFromWorkspace(threadID string) bool {
	for _, th := range a.m.workspace.Threads {
		if th.ID != threadID {
			continue
		}
		a.m.thread.ThreadID = th.ID
		a.m.thread.Title = th.Title
		a.m.thread.Messages = th.Messages
		a.m.thread.Pinned = th.Pinned
		a.m.thread.Archived = th.Archived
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
		if len(th.BookIDs) > 0 {
			a.m.thread.SelectedBookID = th.BookIDs[0]
		}
		return true
	}
	return false
}

func (a *App) restoreDocTabKey(key string) bool {
	kind := docTabKind(key)
	id := strings.TrimPrefix(key, kind+":")
	if id == key || id == "" {
		return false
	}
	switch kind {
	case "reader":
		if st, ok := a.m.readerTabs[key]; ok {
			a.m.reader = cloneReaderViewState(st)
			a.m.readerTabs[key] = cloneReaderViewState(st)
			a.m.inspector.SelectedQuote = a.m.reader.SelectionQuote
			if a.m.reader.SelectedPassage >= 0 && a.m.reader.SelectedPassage < len(a.m.reader.Passages) {
				a.m.inspector.SelectedPassageNum = a.m.reader.SelectedPassage + 1
			} else {
				a.m.inspector.SelectedPassageNum = 0
			}
			a.syncReaderAnnotations()
			a.refreshReaderBacklinks(context.Background(), a.m.reader.BookID, a.m.reader.SectionID, nil)
			a.loadSectionClaims(a.m.reader.SectionID)
			return true
		}
		a.loadReaderBookCore(id, "", "", "", false, false)
		return a.m.reader.BookID == id
	case "wiki":
		if st, ok := a.m.wikiTabs[key]; ok {
			a.m.wiki = cloneWikiViewState(st)
			a.loadConceptClaims(a.m.wiki.Slug)
			return true
		}
		if _, ok := a.m.wikiPages[id]; !ok {
			if pg := a.lookupWikiPage(id); pg != nil {
				a.m.wikiPages[id] = pg
			} else {
				return false
			}
		}
		a.selectWikiPage(id)
		return a.m.wiki.Slug == id
	case "thread":
		if st, ok := a.m.threadTabs[key]; ok {
			a.m.thread = cloneThreadViewState(st)
			return true
		}
		if a.loadThreadFromWorkspace(id) {
			a.saveThreadSnapshot()
			return true
		}
		return false
	}
	return false
}

func (a *App) closeTabKey(tabKey string) {
	if len(a.m.openTabs) <= 1 {
		return
	}
	idx := -1
	for i, t := range a.m.openTabs {
		if t == tabKey {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	kind := docTabKind(tabKey)
	if kind == "wiki" {
		var ws views.WikiViewState
		hasState := false
		if a.currentTabKey() == tabKey {
			ws = a.m.wiki
			hasState = true
		} else if st, ok := a.m.wikiTabs[tabKey]; ok {
			ws = st
			hasState = true
		}
		if hasState && ws.Editing && strings.TrimSpace(ws.EditBody) != strings.TrimSpace(ws.Markdown) {
			a.m.toasts.Show("未保存草稿", "该 Wiki 标签有未保存草稿，请先保存或放弃编辑", v.ToastWarning)
			return
		}
	}
	if kind != tabKey {
		switch kind {
		case "reader":
			delete(a.m.readerTabs, tabKey)
		case "wiki":
			delete(a.m.wikiTabs, tabKey)
		case "thread":
			delete(a.m.threadTabs, tabKey)
		}
	}
	next := append(append([]string(nil), a.m.openTabs[:idx]...), a.m.openTabs[idx+1:]...)
	a.m.openTabs = next
	curKey := a.currentTabKey()
	isActive := curKey == tabKey || (tabKey == a.m.active && !strings.Contains(tabKey, ":"))
	if !isActive {
		return
	}
	if len(next) == 0 {
		return
	}
	nextIdx := idx - 1
	if nextIdx < 0 {
		nextIdx = 0
	}
	if nextIdx >= len(next) {
		nextIdx = len(next) - 1
	}
	a.setActiveTabInternal(next[nextIdx], false)
}

// --- Synoptic dual-pane reader ----------------------------------------------

func (a *App) readerCompareChoices() {
	r := &a.m.reader
	primaryBookID := r.BookID
	primaryWorkID := ""
	for _, b := range a.m.library.Books {
		if b.ID == primaryBookID {
			primaryWorkID = strings.TrimSpace(b.WorkID)
			break
		}
	}
	var books []views.BookChoice
	type cand struct {
		choice views.BookChoice
		same   bool
		title  string
	}
	var cands []cand
	for _, b := range a.m.library.Books {
		if b.ID == primaryBookID {
			continue
		}
		title := strings.TrimSpace(b.Title)
		if title == "" {
			title = b.ID
		}
		same := primaryWorkID != "" && strings.EqualFold(strings.TrimSpace(b.WorkID), primaryWorkID)
		cands = append(cands, cand{choice: views.BookChoice{ID: b.ID, Title: title}, same: same, title: title})
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].same != cands[j].same {
			return cands[i].same
		}
		if cands[i].title != cands[j].title {
			return cands[i].title < cands[j].title
		}
		return cands[i].choice.ID < cands[j].choice.ID
	})
	for _, c := range cands {
		books = append(books, c.choice)
	}
	r.CompareBooks = books

	var pages []views.BookChoice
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
		title := strings.TrimSpace(pg.Frontmatter.Title)
		if title == "" {
			title = slug
		}
		pages = append(pages, views.BookChoice{ID: slug, Title: title})
	}
	r.CompareWikiPages = pages
}

func (a *App) toggleReaderCompare() {
	r := &a.m.reader
	r.CompareOpen = !r.CompareOpen
	if r.CompareOpen {
		// Auto-collapse Inspector and Reader TOC so 1080x680 dual-pane comparison fits without horizontal clipping.
		a.m.inspector.Open = false
		r.TOCCollapsed = true
		if r.CompareSplit.Ratio <= 0 && r.CompareSplit.Pos <= 0 {
			r.CompareSplit = v.SplitterState{Pos: 380, Ratio: 0.56}
		}
		if r.CompareMode == "" {
			r.CompareMode = "book"
		}
		a.readerCompareChoices()
		if r.CompareMode == "book" {
			if r.CompareBookID == "" || r.CompareBookID == r.BookID {
				if len(r.CompareBooks) > 0 {
					a.loadReaderCompareBook(r.CompareBooks[0].ID)
				} else if len(r.CompareWikiPages) > 0 {
					r.CompareMode = "wiki"
					a.loadReaderCompareWiki(r.CompareWikiPages[0].ID)
				} else {
					r.CompareError = "暂无可对照的书籍或 Wiki 页面"
				}
			} else if len(r.ComparePassages) == 0 && len(r.CompareChapters) == 0 {
				a.loadReaderCompareBook(r.CompareBookID)
			}
		} else if r.CompareMode == "wiki" {
			if r.CompareWikiSlug == "" && len(r.CompareWikiPages) > 0 {
				a.loadReaderCompareWiki(r.CompareWikiPages[0].ID)
			} else if r.CompareWikiSlug != "" && r.CompareWikiMarkdown == "" {
				a.loadReaderCompareWiki(r.CompareWikiSlug)
			}
		}
	}
	a.saveReaderSnapshot()
}

func (a *App) setReaderCompareMode(mode string) {
	r := &a.m.reader
	if mode != "book" && mode != "wiki" {
		return
	}
	r.CompareMode = mode
	r.CompareError = ""
	a.readerCompareChoices()
	if mode == "wiki" {
		if native := r.CompareWikiSlug; native != "" && a.wikiCompareSlugExists(native) {
			a.loadReaderCompareWiki(native)
		} else if len(r.CompareWikiPages) > 0 {
			a.loadReaderCompareWiki(r.CompareWikiPages[0].ID)
		} else {
			r.CompareError = "暂无可对照的 Wiki 页面"
		}
	} else {
		if len(r.CompareBooks) == 0 {
			r.CompareError = "暂无可对照的书籍"
		} else if r.CompareBookID == "" {
			a.loadReaderCompareBook(r.CompareBooks[0].ID)
		} else if len(r.CompareChapters) == 0 {
			a.loadReaderCompareBook(r.CompareBookID)
		}
	}
	a.saveReaderSnapshot()
}

func (a *App) wikiCompareSlugExists(slug string) bool {
	if _, ok := a.m.wikiPages[slug]; ok {
		return true
	}
	if pg := a.lookupWikiPage(slug); pg != nil {
		a.m.wikiPages[slug] = pg
		return true
	}
	return false
}

func (a *App) loadReaderCompareBook(bookID string) {
	r := &a.m.reader
	bookID = strings.TrimSpace(bookID)
	if bookID == "" || a.svc == nil || a.svc.Meta == nil {
		return
	}
	if bookID == r.BookID {
		r.CompareError = "主阅读与对照栏不能是同一本书"
		return
	}
	ctx := context.Background()
	bk, err := a.svc.Meta.GetBook(ctx, bookID)
	if err != nil || bk == nil {
		r.CompareError = "无法加载对照书籍"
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
		chapters = append(chapters, views.ReaderChapter{SectionID: s.SectionID, Title: chTitle, Order: i})
	}
	r.CompareMode = "book"
	r.CompareBookID = bk.BookID
	r.CompareBookTitle = bk.Title
	r.CompareRevisionID = bk.ActiveRevID
	r.CompareChapters = chapters
	r.CompareError = ""
	sectionID := ""
	if len(chapters) > 0 {
		sectionID = chapters[0].SectionID
	}
	a.loadReaderCompareSection(sectionID)
	a.saveReaderSnapshot()
}

func (a *App) loadReaderCompareSection(sectionID string) {
	r := &a.m.reader
	r.CompareSectionID = sectionID
	r.CompareSectionTitle = ""
	r.ComparePassages = nil
	r.ComparePassageBlocks = nil
	r.ComparePassageMDs = nil
	r.CompareScrollTo = false
	r.CompareScrollPassage = 0
	if sectionID == "" || a.svc == nil || a.svc.Meta == nil {
		return
	}
	for _, ch := range r.CompareChapters {
		if ch.SectionID == sectionID {
			r.CompareSectionTitle = ch.Title
			break
		}
	}
	blocks, err := a.svc.Meta.ListSectionBlocks(context.Background(), sectionID)
	if err != nil {
		r.CompareError = "无法加载对照章节：" + err.Error()
		return
	}
	passages, metas := normalizeReaderPassagesWithMeta(blocks)
	r.ComparePassages = passages
	r.ComparePassageBlocks = metas
	r.ComparePassageMDs = make([]views.MarkdownBlockState, len(passages))
	r.CompareScrollPassage = 0
	r.CompareScrollTo = len(passages) > 0
	a.saveReaderSnapshot()
}

func (a *App) selectReaderCompareBook(bookID string) {
	a.loadReaderCompareBook(bookID)
}

func (a *App) selectReaderCompareChapter(sectionID string) {
	a.loadReaderCompareSection(sectionID)
}

func (a *App) moveReaderCompareChapter(delta int) {
	r := &a.m.reader
	if len(r.CompareChapters) == 0 {
		return
	}
	idx := -1
	for i, ch := range r.CompareChapters {
		if ch.SectionID == r.CompareSectionID {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = 0
	}
	next := idx + delta
	if next < 0 || next >= len(r.CompareChapters) {
		return
	}
	a.loadReaderCompareSection(r.CompareChapters[next].SectionID)
}

func (a *App) loadReaderCompareWiki(slug string) {
	r := &a.m.reader
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return
	}
	if !a.wikiCompareSlugExists(slug) {
		r.CompareError = "无法加载对照 Wiki 页面"
		return
	}
	pg := a.m.wikiPages[slug]
	if pg == nil {
		r.CompareError = "无法加载对照 Wiki 页面"
		return
	}
	r.CompareMode = "wiki"
	r.CompareWikiSlug = pg.Slug
	r.CompareWikiTitle = pg.Frontmatter.Title
	r.CompareWikiMarkdown = pg.Body
	r.CompareWikiMD = views.MarkdownBlockState{}
	r.CompareError = ""
	a.saveReaderSnapshot()
}

func (a *App) selectReaderCompareWiki(slug string) {
	a.loadReaderCompareWiki(slug)
}

// --- Multi-view knowledge map -----------------------------------------------

func mapRelationFromModel(r model.ConceptRelation) views.MapRelation {
	return views.MapRelation{
		Subject:  r.Subject,
		Broader:  append([]string(nil), r.Broader...),
		Narrower: append([]string(nil), r.Narrower...),
		Related:  append([]string(nil), r.Related...),
		Source:   r.Source,
	}
}

func mapRelationsFromModel(rel []model.ConceptRelation) []views.MapRelation {
	out := make([]views.MapRelation, 0, len(rel))
	for _, r := range rel {
		out = append(out, mapRelationFromModel(r))
	}
	return out
}

func mapRelationsToModel(rel []views.MapRelation) []model.ConceptRelation {
	out := make([]model.ConceptRelation, 0, len(rel))
	for _, r := range rel {
		out = append(out, model.ConceptRelation{
			Subject:  r.Subject,
			Broader:  append([]string(nil), r.Broader...),
			Narrower: append([]string(nil), r.Narrower...),
			Related:  append([]string(nil), r.Related...),
			Source:   r.Source,
		})
	}
	return out
}

func (a *App) setMapMode(mode string) {
	st := &a.m.mapState
	if st.Mode == "" {
		st.Mode = "concept"
	}
	if mode == "" || st.Mode == mode {
		return
	}
	prevMode := st.Mode
	prevNodes := append([]views.MapNode(nil), st.AllNodes...)
	prevEdges := append([]views.MapEdge(nil), st.AllEdges...)
	switch prevMode {
	case "concept":
		st.ConceptNodes = prevNodes
		st.ConceptEdges = prevEdges
	case "taxonomy":
		st.TaxonomyNodes = prevNodes
		st.TaxonomyEdges = prevEdges
	case "works":
		st.WorksNodes = prevNodes
		st.WorksEdges = prevEdges
	}
	st.Mode = mode
	switch mode {
	case "concept":
		st.AllNodes = append([]views.MapNode(nil), st.ConceptNodes...)
		st.AllEdges = append([]views.MapEdge(nil), st.ConceptEdges...)
	case "taxonomy":
		if len(st.TaxonomyNodes) == 0 {
			a.rebuildTaxonomyDataset()
		}
		st.AllNodes = append([]views.MapNode(nil), st.TaxonomyNodes...)
		st.AllEdges = append([]views.MapEdge(nil), st.TaxonomyEdges...)
	case "works":
		if len(st.WorksNodes) == 0 {
			a.rebuildWorksDataset(context.Background())
		}
		st.AllNodes = append([]views.MapNode(nil), st.WorksNodes...)
		st.AllEdges = append([]views.MapEdge(nil), st.WorksEdges...)
	}
	st.SelectedSlug = ""
	st.LocalMode = false
	if mode == "taxonomy" {
		st.ShowRelations = true
		st.ShowSettings = false
	} else {
		st.ShowRelations = false
	}
	st.RebuildVisibleAndLayout()
}

func (a *App) rebuildTaxonomyDataset() {
	st := &a.m.mapState
	conceptNodes := st.ConceptNodes
	conceptEdges := st.ConceptEdges
	if len(conceptNodes) == 0 && len(st.AllNodes) > 0 {
		if st.Mode == "" || st.Mode == "concept" {
			conceptNodes = append([]views.MapNode(nil), st.AllNodes...)
			conceptEdges = append([]views.MapEdge(nil), st.AllEdges...)
		}
	}
	var relations []model.ConceptRelation
	if a.svc != nil && a.svc.Lib != nil {
		relations = append([]model.ConceptRelation(nil), a.svc.Lib.Taxonomy.Relations...)
	}
	nodes, edges := buildTaxonomyGraph(conceptNodes, conceptEdges, a.m.mapTopics, relations)
	st.TaxonomyNodes = nodes
	st.TaxonomyEdges = edges
	st.Relations = mapRelationsFromModel(relations)
	if st.Mode == "taxonomy" {
		st.AllNodes = append([]views.MapNode(nil), nodes...)
		st.AllEdges = append([]views.MapEdge(nil), edges...)
		st.RebuildVisibleAndLayout()
	}
	a.refreshMapTagChoices()
}

func buildTaxonomyGraph(conceptNodes []views.MapNode, conceptEdges []views.MapEdge, topics []model.TopicCluster, relations []model.ConceptRelation) ([]views.MapNode, []views.MapEdge) {
	nodeByKey := map[string]views.MapNode{}
	var nodes []views.MapNode
	titleToSlug := map[string]string{}
	addNode := func(n views.MapNode) {
		if n.Slug == "" {
			return
		}
		if _, exists := nodeByKey[n.Slug]; exists {
			return
		}
		if n.Radius <= 0 {
			n.Radius = 9
		}
		n.Active = true
		nodeByKey[n.Slug] = n
		nodes = append(nodes, n)
		if n.Title != "" {
			titleToSlug[strings.ToLower(strings.TrimSpace(n.Title))] = n.Slug
		}
	}
	resolveSlug := func(term string) string {
		term = strings.TrimSpace(term)
		if term == "" {
			return ""
		}
		if _, ok := nodeByKey[term]; ok {
			return term
		}
		if slug, ok := titleToSlug[strings.ToLower(term)]; ok {
			return slug
		}
		for _, n := range nodes {
			if strings.EqualFold(n.Slug, term) {
				return n.Slug
			}
		}
		return ""
	}
	ensureTermNode := func(term string) string {
		term = strings.TrimSpace(term)
		if term == "" {
			return ""
		}
		if slug := resolveSlug(term); slug != "" {
			return slug
		}
		slug := "term:" + term
		addNode(views.MapNode{
			Slug:     slug,
			Title:    term,
			PageType: "concept",
			Cluster:  0,
			Radius:   8,
			Tags:     []string{},
		})
		return slug
	}

	// Include concept nodes first so hierarchy edges can resolve them.
	for _, n := range conceptNodes {
		if n.IsIndex {
			continue
		}
		cp := n
		cp.Active = true
		addNode(cp)
	}

	type edgeKey struct{ from, to, kind, label string }
	seenEdge := map[edgeKey]bool{}
	var edges []views.MapEdge
	addEdge := func(from, to, kind, label string, weight float32) {
		if from == "" || to == "" || from == to {
			return
		}
		if weight <= 0 {
			weight = 1
		}
		k := edgeKey{from: from, to: to, kind: kind, label: label}
		if seenEdge[k] {
			return
		}
		seenEdge[k] = true
		edges = append(edges, views.MapEdge{From: from, To: to, Kind: kind, Weight: weight, Label: label})
	}

	// Topic -> subtopic -> concept hierarchy.
	clusterIdx := 0
	for ti, topic := range topics {
		topicTitle := strings.TrimSpace(topic.Title)
		if topicTitle == "" {
			topicTitle = strings.TrimSpace(topic.TopicID)
		}
		if topicTitle == "" {
			continue
		}
		topicKey := strings.TrimSpace(topic.TopicID)
		if topicKey == "" {
			topicKey = fmt.Sprintf("topic-%d", ti)
		}
		topicSlug := "topic:" + topicKey
		var topicTags []string
		tagSet := map[string]bool{}
		for _, cid := range topic.ConceptIDs {
			if n, ok := nodeByKey[resolveSlug(cid)]; ok {
				for _, tag := range n.Tags {
					if !tagSet[tag] {
						tagSet[tag] = true
						topicTags = append(topicTags, tag)
					}
				}
			}
		}
		sort.Strings(topicTags)
		addNode(views.MapNode{
			Slug:     topicSlug,
			Title:    topicTitle,
			PageType: "topic",
			TopicID:  topic.TopicID,
			Cluster:  clusterIdx,
			Radius:   13,
			Tags:     topicTags,
		})
		clusterIdx++
		for _, cid := range topic.ConceptIDs {
			if slug := resolveSlug(cid); slug != "" && slug != topicSlug {
				addEdge(topicSlug, slug, "hierarchy", "主题层级", 1)
			}
		}
		for si, sub := range topic.Subtopics {
			subTitle := strings.TrimSpace(sub.Title)
			if subTitle == "" {
				continue
			}
			subSlug := fmt.Sprintf("subtopic:%s:%d", topicKey, si)
			addNode(views.MapNode{
				Slug:     subSlug,
				Title:    subTitle,
				PageType: "topic",
				TopicID:  topic.TopicID,
				Cluster:  clusterIdx,
				Radius:   10,
				Tags:     append([]string(nil), topicTags...),
			})
			addEdge(topicSlug, subSlug, "hierarchy", "主题层级", 1)
			for _, cid := range sub.ConceptIDs {
				if slug := resolveSlug(cid); slug != "" {
					addEdge(subSlug, slug, "hierarchy", "主题层级", 1)
				}
			}
		}
	}

	// Preserve concept-level co-occurrence semantics as concept edges if present.
	for _, e := range conceptEdges {
		if e.Kind == "" || e.Kind == "concept" || e.Kind == "cooccur" || e.Kind == "semantic" {
			if _, okF := nodeByKey[e.From]; !okF {
				continue
			}
			if _, okT := nodeByKey[e.To]; !okT {
				continue
			}
			addEdge(e.From, e.To, e.Kind, e.Label, e.Weight)
		}
	}

	// Human-confirmed SKOS relations.
	for _, r := range relations {
		subj := ensureTermNode(r.Subject)
		if subj == "" {
			continue
		}
		for _, b := range r.Broader {
			if target := ensureTermNode(b); target != "" {
				addEdge(subj, target, "skos_broader", "上位 (BT)", 1)
			}
		}
		for _, n := range r.Narrower {
			if target := ensureTermNode(n); target != "" {
				addEdge(subj, target, "skos_narrower", "下位 (NT)", 1)
			}
		}
		for _, rt := range r.Related {
			if target := ensureTermNode(rt); target != "" {
				addEdge(subj, target, "skos_related", "关联 (RT)", 1)
			}
		}
	}

	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Slug < nodes[j].Slug })
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		if edges[i].To != edges[j].To {
			return edges[i].To < edges[j].To
		}
		if edges[i].Kind != edges[j].Kind {
			return edges[i].Kind < edges[j].Kind
		}
		return edges[i].Label < edges[j].Label
	})
	return nodes, edges
}

func (a *App) rebuildWorksDataset(ctx context.Context) {
	st := &a.m.mapState
	if a.svc == nil || a.svc.Lib == nil {
		st.WorksNodes = nil
		st.WorksEdges = nil
		a.refreshMapTagChoices()
		return
	}
	rawBooks, _ := a.svc.Meta.ListBooks(ctx)
	rawTitleByID := make(map[string]string, len(rawBooks))
	for _, raw := range rawBooks {
		rawTitleByID[raw.BookID] = strings.TrimSpace(raw.Title)
	}
	var worksNodes []views.MapNode
	titleToSlug := map[string]string{}
	bookSlugByID := map[string]string{}
	for i, b := range a.m.library.Books {
		slug := "book:" + b.ID
		title := strings.TrimSpace(b.Title)
		rawTitle := rawTitleByID[b.ID]
		if title == "" {
			if rawTitle != "" {
				title = rawTitle
			} else {
				title = b.ID
			}
		}
		bookSlugByID[b.ID] = slug
		titleToSlug[strings.ToLower(strings.TrimSpace(title))] = slug
		if rawTitle != "" {
			if _, ok := titleToSlug[strings.ToLower(rawTitle)]; !ok {
				titleToSlug[strings.ToLower(rawTitle)] = slug
			}
		}
		worksNodes = append(worksNodes, views.MapNode{
			Slug:     slug,
			Title:    title,
			PageType: "work",
			BookID:   b.ID,
			WorkID:   strings.TrimSpace(b.WorkID),
			Cluster:  i,
			Radius:   13,
			Active:   true,
			Tags:     append([]string(nil), b.Tags...),
		})
	}
	// Include raw books missing from library cards (e.g. direct test setup).
	for i, raw := range rawBooks {
		if _, ok := bookSlugByID[raw.BookID]; ok {
			continue
		}
		slug := "book:" + raw.BookID
		title := strings.TrimSpace(raw.Title)
		if title == "" {
			title = raw.BookID
		}
		bookSlugByID[raw.BookID] = slug
		titleToSlug[strings.ToLower(title)] = slug
		worksNodes = append(worksNodes, views.MapNode{
			Slug:     slug,
			Title:    title,
			PageType: "work",
			BookID:   raw.BookID,
			WorkID:   strings.TrimSpace(raw.WorkID),
			Cluster:  len(a.m.library.Books) + i,
			Radius:   13,
			Active:   true,
		})
	}

	type edgeKey struct{ from, to, kind, label string }
	seenEdge := map[edgeKey]bool{}
	var edges []views.MapEdge
	addEdge := func(from, to, kind, label string, weight float32) {
		if from == "" || to == "" || from == to {
			return
		}
		if weight <= 0 {
			weight = 1
		}
		k := edgeKey{from: from, to: to, kind: kind, label: label}
		if seenEdge[k] {
			return
		}
		seenEdge[k] = true
		edges = append(edges, views.MapEdge{From: from, To: to, Kind: kind, Weight: weight, Label: label})
	}

	// Edition links for books sharing a work_id, and shared-tag cross-book links.
	byWork := map[string][]string{}
	byTag := map[string][]string{}
	bookTags := map[string][]string{}
	for i, n := range worksNodes {
		if i < len(a.m.library.Books) {
			bookTags[n.Slug] = append([]string(nil), a.m.library.Books[i].Tags...)
		}
		if n.WorkID != "" {
			byWork[strings.ToLower(n.WorkID)] = append(byWork[strings.ToLower(n.WorkID)], n.Slug)
		}
		for _, tag := range n.Tags {
			byTag[tag] = append(byTag[tag], n.Slug)
		}
	}
	for work, slugs := range byWork {
		for i := 0; i < len(slugs); i++ {
			for j := i + 1; j < len(slugs); j++ {
				addEdge(slugs[i], slugs[j], "edition", "同一作品版本 ("+work+")", 1)
			}
		}
	}
	tags := make([]string, 0, len(byTag))
	for tag := range byTag {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	for _, tag := range tags {
		slugs := byTag[tag]
		if len(slugs) > 12 {
			slugs = slugs[:12]
		}
		for i := 0; i < len(slugs); i++ {
			for j := i + 1; j < len(slugs); j++ {
				addEdge(slugs[i], slugs[j], "cross_book", "共同主题标签: "+tag, 1)
			}
		}
	}

	// Unmatched work mentions from the SQLite card index.
	mentions, _ := a.svc.Meta.ListUnmatchedWorkMentions(ctx, 50)
	for _, m := range mentions {
		surface := strings.TrimSpace(m.Surface)
		if surface == "" {
			continue
		}
		mentionSlug := "mention:" + surface
		nameToSlug := map[string]string{}
		tagSeen := map[string]bool{}
		var mentionTags []string
		for _, sample := range m.SampleBooks {
			key := strings.ToLower(strings.TrimSpace(sample))
			if slug, ok := titleToSlug[key]; ok {
				nameToSlug[slug] = slug
				for _, tag := range bookTags[slug] {
					if !tagSeen[tag] {
						tagSeen[tag] = true
						mentionTags = append(mentionTags, tag)
					}
				}
				addEdge(mentionSlug, slug, "mention", "外部著作提及", float32(maxInt(m.BookCount, 1)))
			}
		}
		sort.Strings(mentionTags)
		worksNodes = append(worksNodes, views.MapNode{
			Slug:     mentionSlug,
			Title:    surface,
			PageType: "work_mention",
			Cluster:  4,
			Radius:   9,
			Active:   true,
			Tags:     mentionTags,
		})
		if len(nameToSlug) >= 2 {
			var matched []string
			for slug := range nameToSlug {
				matched = append(matched, slug)
			}
			sort.Strings(matched)
			for i := 0; i < len(matched); i++ {
				for j := i + 1; j < len(matched); j++ {
					addEdge(matched[i], matched[j], "cross_book", "共同提及《"+surface+"》", float32(maxInt(m.BookCount, 2)))
				}
			}
		}
	}

	sort.Slice(worksNodes, func(i, j int) bool { return worksNodes[i].Slug < worksNodes[j].Slug })
	st.WorksNodes = worksNodes
	st.WorksEdges = edges
	if st.Mode == "works" {
		st.AllNodes = append([]views.MapNode(nil), worksNodes...)
		st.AllEdges = append([]views.MapEdge(nil), edges...)
		st.RebuildVisibleAndLayout()
	}
	a.refreshMapTagChoices()
}

func (a *App) refreshMapTagChoices() {
	st := &a.m.mapState
	seen := map[string]bool{}
	for _, n := range st.ConceptNodes {
		for _, tag := range n.Tags {
			seen[tag] = true
		}
	}
	for _, n := range st.WorksNodes {
		for _, tag := range n.Tags {
			seen[tag] = true
		}
	}
	for _, n := range st.TaxonomyNodes {
		for _, tag := range n.Tags {
			seen[tag] = true
		}
	}
	tags := make([]string, 0, len(seen))
	for tag := range seen {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	st.TagChoices = tags
}

func relationKindField(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "broader", "bt", "上位", "skos_broader":
		return "broader"
	case "narrower", "nt", "下位", "skos_narrower":
		return "narrower"
	case "related", "rt", "关联", "skos_related":
		return "related"
	default:
		return ""
	}
}

func (a *App) addConceptRelation(subject, target, kind string) {
	subject = strings.TrimSpace(subject)
	target = strings.TrimSpace(target)
	field := relationKindField(kind)
	a.m.mapState.RelationMessage = ""
	if subject == "" || target == "" {
		a.m.mapState.RelationMessage = "主体与目标概念都不能为空"
		return
	}
	if strings.EqualFold(subject, target) {
		a.m.mapState.RelationMessage = "主体与目标概念不能相同"
		return
	}
	if field == "" {
		a.m.mapState.RelationMessage = "请选择关系类型（BT/NT/RT）"
		return
	}
	if a.svc == nil || a.svc.Lib == nil {
		a.m.mapState.RelationMessage = "未打开书库"
		return
	}
	rel := append([]model.ConceptRelation(nil), a.svc.Lib.GetTaxonomy().Relations...)
	foundHuman := false
	for i := range rel {
		if !strings.EqualFold(strings.TrimSpace(rel[i].Subject), subject) {
			continue
		}
		src := strings.ToLower(strings.TrimSpace(rel[i].Source))
		if src != "" && src != model.TagSourceHuman {
			// Remove only the newly confirmed edge from any sibling AI-suggested record without promoting the whole group.
			switch field {
			case "broader":
				rel[i].Broader = removeFold(rel[i].Broader, target)
			case "narrower":
				rel[i].Narrower = removeFold(rel[i].Narrower, target)
			case "related":
				rel[i].Related = removeFold(rel[i].Related, target)
			}
			continue
		}
		foundHuman = true
		switch field {
		case "broader":
			if !containsFold(rel[i].Broader, target) {
				rel[i].Broader = append(rel[i].Broader, target)
			}
		case "narrower":
			if !containsFold(rel[i].Narrower, target) {
				rel[i].Narrower = append(rel[i].Narrower, target)
			}
		case "related":
			if !containsFold(rel[i].Related, target) {
				rel[i].Related = append(rel[i].Related, target)
			}
		}
		rel[i].Source = model.TagSourceHuman
		break
	}
	if !foundHuman {
		entry := model.ConceptRelation{Subject: subject, Source: model.TagSourceHuman}
		switch field {
		case "broader":
			entry.Broader = []string{target}
		case "narrower":
			entry.Narrower = []string{target}
		case "related":
			entry.Related = []string{target}
		}
		rel = append(rel, entry)
	}
	if err := a.svc.SaveConceptRelations(context.Background(), rel); err != nil {
		a.m.mapState.RelationMessage = "保存关系失败：" + err.Error()
		a.m.toasts.Show("保存关系失败", err.Error(), v.ToastError)
		return
	}
	a.m.mapState.Relations = mapRelationsFromModel(rel)
	a.rebuildTaxonomyDataset()
	a.m.mapState.RelationSubject = ""
	a.m.mapState.RelationTarget = ""
	a.m.mapState.RelationMessage = "已保存人工确认关系"
	a.m.toasts.Show("已保存关系", subject+" → "+target, v.ToastSuccess)
	a.rebuildPaletteResults()
}

func (a *App) removeConceptRelation(subject, target, kind string) {
	subject = strings.TrimSpace(subject)
	target = strings.TrimSpace(target)
	field := relationKindField(kind)
	if subject == "" || target == "" || field == "" {
		return
	}
	if a.svc == nil || a.svc.Lib == nil {
		a.m.mapState.RelationMessage = "未打开书库"
		return
	}
	rel := append([]model.ConceptRelation(nil), a.svc.Lib.Taxonomy.Relations...)
	var next []model.ConceptRelation
	for _, r := range rel {
		if strings.EqualFold(strings.TrimSpace(r.Subject), subject) {
			switch field {
			case "broader":
				r.Broader = removeFold(r.Broader, target)
			case "narrower":
				r.Narrower = removeFold(r.Narrower, target)
			case "related":
				r.Related = removeFold(r.Related, target)
			}
		}
		if strings.TrimSpace(r.Subject) == "" || (len(r.Broader) == 0 && len(r.Narrower) == 0 && len(r.Related) == 0) {
			continue
		}
		next = append(next, r)
	}
	if err := a.svc.SaveConceptRelations(context.Background(), next); err != nil {
		a.m.mapState.RelationMessage = "删除关系失败：" + err.Error()
		a.m.toasts.Show("删除关系失败", err.Error(), v.ToastError)
		return
	}
	a.m.mapState.Relations = mapRelationsFromModel(next)
	a.rebuildTaxonomyDataset()
	a.m.mapState.RelationMessage = "已删除人工确认关系"
	a.m.toasts.Show("已删除关系", subject+" → "+target, v.ToastSuccess)
	a.rebuildPaletteResults()
}

func containsFold(items []string, target string) bool {
	for _, it := range items {
		if strings.EqualFold(strings.TrimSpace(it), target) {
			return true
		}
	}
	return false
}

func removeFold(items []string, target string) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		if strings.EqualFold(strings.TrimSpace(it), target) {
			continue
		}
		out = append(out, it)
	}
	return out
}
