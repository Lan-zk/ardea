package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
	"github.com/Lan-zk/ardea/internal/workspace"
)

// turnLedger tracks all verified anchors and ephemeral QueryRefs surfaced to the
// model during a single agent turn so post-run grounding can enforce strict whitelisting.
type turnLedger struct {
	mu             sync.Mutex
	lib            *library.Library
	meta           storage.MetaStore
	lex            storage.LexicalIndex
	vec            storage.VectorIndex
	provider       llm.ModelProvider
	bookIDs        []string
	wantedBooks    map[string]bool
	restricted     bool
	maxWindow      int
	allowedAnchors map[string]bool
	ephemeralQRefs map[string]workspace.QueryRef
	qrefTitles     map[string]string
	docCache       map[string]*model.CanonicalDocument
	evidenceCount  int
}

func newTurnLedger(lib *library.Library, meta storage.MetaStore, lex storage.LexicalIndex, vec storage.VectorIndex, prov llm.ModelProvider, bookIDs []string, restricted bool, maxWindow int) *turnLedger {
	wanted := make(map[string]bool, len(bookIDs))
	for _, id := range bookIDs {
		wanted[id] = true
	}
	if maxWindow <= 0 {
		maxWindow = 1
	}
	return &turnLedger{
		lib:            lib,
		meta:           meta,
		lex:            lex,
		vec:            vec,
		provider:       prov,
		bookIDs:        bookIDs,
		wantedBooks:    wanted,
		restricted:     restricted,
		maxWindow:      maxWindow,
		allowedAnchors: map[string]bool{},
		ephemeralQRefs: map[string]workspace.QueryRef{},
		qrefTitles:     map[string]string{},
		docCache:       map[string]*model.CanonicalDocument{},
	}
}

func (l *turnLedger) inScopeBook(bookID string) bool {
	if !l.restricted {
		return true
	}
	return l.wantedBooks[bookID]
}

func (l *turnLedger) activeAnchorsForBlock(ctx context.Context, bookID, blockID string) []model.Anchor {
	if l.meta == nil || blockID == "" {
		return nil
	}
	all, err := l.meta.ListAnchorsByBook(ctx, bookID)
	if err != nil {
		return nil
	}
	var out []model.Anchor
	for _, a := range all {
		if a.BlockID == blockID && a.Status == model.AnchorActive {
			out = append(out, a)
		}
	}
	return out
}

func (l *turnLedger) loadDocIR(bookID, revID string) *model.CanonicalDocument {
	if l.lib == nil || bookID == "" || revID == "" {
		return nil
	}
	key := bookID + "@" + revID
	l.mu.Lock()
	if doc, ok := l.docCache[key]; ok {
		l.mu.Unlock()
		return doc
	}
	l.mu.Unlock()

	data, err := os.ReadFile(l.lib.DocIRPath(bookID, revID))
	if err != nil {
		l.mu.Lock()
		l.docCache[key] = nil
		l.mu.Unlock()
		return nil
	}
	var doc model.CanonicalDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		l.mu.Lock()
		l.docCache[key] = nil
		l.mu.Unlock()
		return nil
	}
	l.mu.Lock()
	l.docCache[key] = &doc
	l.mu.Unlock()
	return &doc
}

// formatBlockCitation returns a verified [^a_...] or ephemeral [^qref_...] tag for a block
// and records it into the turn ledger without mutating shared build/anchors/.
func (l *turnLedger) registerBlockRef(ctx context.Context, book model.Book, sec model.Section, blk model.Block) string {
	if strings.TrimSpace(blk.RawText) == "" {
		return ""
	}
	anchors := l.activeAnchorsForBlock(ctx, book.BookID, blk.BlockID)
	if len(anchors) > 0 {
		l.mu.Lock()
		for _, a := range anchors {
			l.allowedAnchors[a.AnchorID] = true
		}
		l.evidenceCount++
		l.mu.Unlock()
		return "[^" + anchors[0].AnchorID + "]"
	}
	var qref workspace.QueryRef
	if doc := l.loadDocIR(book.BookID, book.ActiveRevID); doc != nil {
		if a, err := anchor.MintAnchorAt(doc, blk.BlockID, 0, len(blk.RawText)); err == nil && a != nil {
			qref = workspace.QueryRef{
				QRefID:      pipeline.MakeQRefID(book.BookID, blk.BlockID, 0, len(blk.RawText)),
				BookID:      book.BookID,
				RevisionID:  book.ActiveRevID,
				BlockID:     blk.BlockID,
				RawStart:    0,
				RawEnd:      len(blk.RawText),
				Exact:       a.Exact,
				Prefix:      a.Prefix,
				Suffix:      a.Suffix,
				SectionPath: append([]string(nil), sec.HeadingPath...),
				PageLabel:   blk.PageLabel,
			}
		}
	}
	if qref.QRefID == "" {
		qref = workspace.QueryRef{
			QRefID:      pipeline.MakeQRefID(book.BookID, blk.BlockID, 0, len(blk.RawText)),
			BookID:      book.BookID,
			RevisionID:  book.ActiveRevID,
			BlockID:     blk.BlockID,
			RawStart:    0,
			RawEnd:      len(blk.RawText),
			Exact:       blk.RawText,
			SectionPath: append([]string(nil), sec.HeadingPath...),
			PageLabel:   blk.PageLabel,
		}
	}
	l.mu.Lock()
	l.ephemeralQRefs[qref.QRefID] = qref
	l.qrefTitles[qref.QRefID] = book.Title
	l.evidenceCount++
	l.mu.Unlock()
	return "[^" + qref.QRefID + "]"
}

func (l *turnLedger) registerAnchorID(ctx context.Context, anchorID string) bool {
	if l.meta == nil || strings.TrimSpace(anchorID) == "" {
		return false
	}
	a, err := l.meta.GetAnchor(ctx, anchorID)
	if err != nil || a == nil || a.Status != model.AnchorActive {
		return false
	}
	if !l.inScopeBook(a.BookID) {
		return false
	}
	l.mu.Lock()
	l.allowedAnchors[a.AnchorID] = true
	l.evidenceCount++
	l.mu.Unlock()
	return true
}

func researchTools() []llm.ToolDefinition {
	obj := func(props map[string]any, req ...string) map[string]any {
		m := map[string]any{
			"type":       "object",
			"properties": props,
		}
		if len(req) > 0 {
			m["required"] = req
		}
		return m
	}
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	integer := func(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }

	return []llm.ToolDefinition{
		{
			Name:        "list_books",
			Description: "列出当前检索范围内的馆藏书目、作者、作品ID、标签与章节数，用于了解藏书概况或定位书目ID。",
			Parameters:  obj(map[string]any{}),
		},
		{
			Name:        "search_passages",
			Description: "在当前范围内的原典段落中执行关键词/语义检索，返回命中块ID、所在章节、正文摘要及可引用标记（[^a_...] 或 [^qref_...]）。",
			Parameters: obj(map[string]any{
				"query":   str("检索关键词或短语"),
				"book_id": str("可选，进一步限定到单本书的 book_id"),
				"limit":   integer("返回条数上限，默认 8，最大 16"),
			}, "query"),
		},
		{
			Name:        "read_section",
			Description: "读取指定书籍的章节目录（当 section_id 为空时）或某章节的完整原典段落与脚注（带可引用标记）。",
			Parameters: obj(map[string]any{
				"book_id":    str("目标书籍 ID"),
				"section_id": str("可选，章节 ID；留空则返回该书章节目录"),
				"offset":     integer("可选，段落起始偏移，默认 0"),
				"limit":      integer("可选，返回段落数上限，默认 12"),
			}, "book_id"),
		},
		{
			Name:        "get_attribution_window",
			Description: "按 block_id 或 anchor_id 获取精确上下文窗口（前文、目标段、后文、脚注及副文本分区/贡献者归属）。",
			Parameters: obj(map[string]any{
				"block_id":  str("段落 block_id（与 anchor_id 二选一）"),
				"anchor_id": str("锚点 anchor_id（与 block_id 二选一）"),
				"window":    integer("前后文扩展段数，默认 2"),
			}),
		},
		{
			Name:        "read_wiki",
			Description: "列出已编译 Wiki 页面（slug 留空时）或读取指定 Wiki 页面的完整内容与活跃引用。",
			Parameters: obj(map[string]any{
				"slug":  str("Wiki 页面 slug；留空则按 query 筛选页面列表"),
				"query": str("可选，slug 为空时按标题/关键词过滤"),
			}),
		},
		{
			Name:        "list_claims",
			Description: "查询已抽取的结构化命题卡片（按 concept_name/concept_id 或 section_id），包含提出者、副文本贡献者、立场与原文引文。",
			Parameters: obj(map[string]any{
				"concept":    str("概念名或 concept_id"),
				"section_id": str("章节 ID（与 concept 二选一）"),
			}),
		},
	}
}

func (l *turnLedger) executeTool(ctx context.Context, tc llm.ToolCall) (output string, summary string, err error) {
	switch tc.Name {
	case "list_books":
		return l.toolListBooks(ctx)
	case "search_passages":
		var args struct {
			Query  string `json:"query"`
			BookID string `json:"book_id"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return "", "参数解析失败", fmt.Errorf("invalid search_passages args: %w", err)
		}
		return l.toolSearchPassages(ctx, args.Query, args.BookID, args.Limit)
	case "read_section":
		var args struct {
			BookID    string `json:"book_id"`
			SectionID string `json:"section_id"`
			Offset    int    `json:"offset"`
			Limit     int    `json:"limit"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return "", "参数解析失败", fmt.Errorf("invalid read_section args: %w", err)
		}
		return l.toolReadSection(ctx, args.BookID, args.SectionID, args.Offset, args.Limit)
	case "get_attribution_window":
		var args struct {
			BlockID  string `json:"block_id"`
			AnchorID string `json:"anchor_id"`
			Window   int    `json:"window"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return "", "参数解析失败", fmt.Errorf("invalid get_attribution_window args: %w", err)
		}
		return l.toolGetWindow(ctx, args.BlockID, args.AnchorID, args.Window)
	case "read_wiki":
		var args struct {
			Slug  string `json:"slug"`
			Query string `json:"query"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return "", "参数解析失败", fmt.Errorf("invalid read_wiki args: %w", err)
		}
		return l.toolReadWiki(ctx, args.Slug, args.Query)
	case "list_claims":
		var args struct {
			Concept   string `json:"concept"`
			SectionID string `json:"section_id"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return "", "参数解析失败", fmt.Errorf("invalid list_claims args: %w", err)
		}
		return l.toolListClaims(ctx, args.Concept, args.SectionID)
	default:
		return "", "未知工具", fmt.Errorf("unknown tool %q", tc.Name)
	}
}

func (l *turnLedger) toolListBooks(ctx context.Context) (string, string, error) {
	if l.meta == nil {
		return "元数据存储不可用。", "无元数据", nil
	}
	books, err := l.meta.ListBooks(ctx)
	if err != nil {
		return "", "读取书目失败", err
	}
	var b strings.Builder
	inScope := 0
	for _, bk := range books {
		if !l.inScopeBook(bk.BookID) {
			continue
		}
		inScope++
		fmt.Fprintf(&b, "- `%s` 《%s》 | 作者：%s | 标签：%s | 画像：%s",
			bk.BookID, bk.Title, bk.Author, strings.Join(bk.Tags, ","), bk.Profile)
		if bk.WorkID != "" {
			fmt.Fprintf(&b, " | work_id=%s", bk.WorkID)
		}
		if bk.IndexOnly {
			b.WriteString(" | [仅索引]")
		}
		b.WriteByte('\n')
	}
	if inScope == 0 {
		return fmt.Sprintf("当前检索范围内共有 0 本书（全库共 %d 本书）。", len(books)), "0 本书在范围内", nil
	}
	header := fmt.Sprintf("当前范围书目（%d/%d 本）：\n", inScope, len(books))
	return header + b.String(), fmt.Sprintf("列出 %d 本书", inScope), nil
}

func (l *turnLedger) toolSearchPassages(ctx context.Context, query, bookID string, limit int) (string, string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "请提供检索关键词。", "空检索词", nil
	}
	if limit <= 0 || limit > 16 {
		limit = 8
	}
	targetBooks := l.bookIDs
	if bookID = strings.TrimSpace(bookID); bookID != "" {
		if !l.inScopeBook(bookID) {
			return fmt.Sprintf("书目 %s 不在当前检索范围内。", bookID), "书目超出范围", nil
		}
		targetBooks = []string{bookID}
	}
	if l.restricted && len(targetBooks) == 0 {
		return "当前筛选范围内没有书目。", "空范围", nil
	}

	lexQuery := query
	if l.lib != nil {
		if rels := l.lib.GetTaxonomy().Relations; len(rels) > 0 {
			if extra := model.ExpandNarrowerTerms(rels, query, 8); len(extra) > 0 {
				lexQuery += " " + strings.Join(extra, " ")
			}
		}
	}

	var lexHits, semHits []storage.SearchHit
	if l.lex != nil {
		hits, err := l.lex.Search(ctx, storage.SearchQuery{Query: lexQuery, BookIDs: targetBooks, Limit: limit * 2})
		if err != nil {
			return "", "词法检索失败", err
		}
		lexHits = hits
	}
	var semNote string
	if l.vec != nil && l.vec.Len() > 0 && l.provider != nil {
		if vecs, err := l.provider.Embed(ctx, []string{query}); err == nil && len(vecs) > 0 {
			if hits, sErr := l.vec.Search(vecs[0], limit*2, targetBooks); sErr == nil {
				semHits = hits
			}
		} else if err != nil {
			semNote = "（注：本次语义向量检索不可用，仅使用词法检索）\n"
		}
	}

	resolveHits := func(hits []storage.SearchHit) []storage.SearchHit {
		out := make([]storage.SearchHit, 0, len(hits))
		for _, h := range hits {
			if !l.inScopeBook(h.BookID) {
				continue
			}
			id := h.BlockID
			if id == "" && h.SectionID != "" && l.meta != nil {
				if blks, bErr := l.meta.ListSectionBlocks(ctx, h.SectionID); bErr == nil {
					for _, blk := range blks {
						if blk.Kind != model.BlockHeading && strings.TrimSpace(blk.RawText) != "" {
							id = blk.BlockID
							break
						}
					}
				}
			}
			if id == "" {
				continue
			}
			h.BlockID = id
			h.DocID = id
			h.SectionID = ""
			out = append(out, h)
		}
		return out
	}

	semW := 1.0
	k := 60
	if l.lib != nil {
		if l.lib.Config.Search.SemanticWeight > 0 {
			semW = l.lib.Config.Search.SemanticWeight
		}
		if l.lib.Config.Search.RRFK > 0 {
			k = l.lib.Config.Search.RRFK
		}
	}
	fused := storage.RRFMergeWeighted(
		[][]storage.SearchHit{resolveHits(lexHits), resolveHits(semHits)},
		[]float64{1.0, semW},
		k, 4, limit,
	)
	if len(fused) == 0 {
		return semNote + "当前范围内未检索到匹配段落。可尝试换用同义词、概念名或使用 list_books / read_wiki 浏览。", "命中 0 条", nil
	}

	var b strings.Builder
	b.WriteString(semNote)
	count := 0
	for _, h := range fused {
		if l.meta == nil {
			continue
		}
		w, err := l.meta.GetAttributionWindow(ctx, h.BlockID, 0)
		if err != nil || w == nil || !l.inScopeBook(w.Book.BookID) {
			continue
		}
		cite := l.registerBlockRef(ctx, w.Book, w.Section, w.Target)
		count++
		fmt.Fprintf(&b, "%d. 《%s》 — %s (block=%s, section=%s)\n   引用标记：%s\n   原文：%s\n",
			count, w.Book.Title, strings.Join(w.Section.HeadingPath, " / "),
			w.Target.BlockID, w.Section.SectionID, cite, w.Target.RawText)
	}
	if count == 0 {
		return semNote + "当前范围内未检索到可用原典段落。", "命中 0 条", nil
	}
	return b.String(), fmt.Sprintf("检索 %q 命中 %d 条", query, count), nil
}

func (l *turnLedger) toolReadSection(ctx context.Context, bookID, sectionID string, offset, limit int) (string, string, error) {
	if l.meta == nil {
		return "元数据存储不可用。", "无元数据", nil
	}
	bookID = strings.TrimSpace(bookID)
	if bookID == "" || !l.inScopeBook(bookID) {
		return fmt.Sprintf("书目 %q 不存在或不在当前检索范围内。", bookID), "书目超出范围", nil
	}
	bk, err := l.meta.GetBook(ctx, bookID)
	if err != nil || bk == nil {
		return "", "读取书目失败", err
	}
	if strings.TrimSpace(sectionID) == "" {
		secs, err := l.meta.ListSections(ctx, bk.BookID, bk.ActiveRevID)
		if err != nil {
			return "", "读取目录失败", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "《%s》章节目录（共 %d 节）：\n", bk.Title, len(secs))
		for _, s := range secs {
			fmt.Fprintf(&b, "- `%s` %s | zone=%s", s.SectionID, s.Title, s.Zone)
			if s.Contributor != "" {
				fmt.Fprintf(&b, " | contributor=%s(%s)", s.Contributor, s.ContributorRole)
			}
			if s.PageStart != "" {
				fmt.Fprintf(&b, " | %s", s.PageStart)
			}
			b.WriteByte('\n')
		}
		return b.String(), fmt.Sprintf("读取《%s》目录 (%d 节)", bk.Title, len(secs)), nil
	}

	sec, err := l.meta.GetSection(ctx, sectionID)
	if err != nil || sec == nil || sec.BookID != bk.BookID {
		return fmt.Sprintf("未找到属于《%s》的章节 %q。", bk.Title, sectionID), "章节不存在", nil
	}
	blocks, err := l.meta.ListSectionBlocks(ctx, sectionID)
	if err != nil {
		return "", "读取章节失败", err
	}
	if offset < 0 {
		offset = 0
	}
	if limit <= 0 || limit > 20 {
		limit = 12
	}
	var b strings.Builder
	fmt.Fprintf(&b, "《%s》 — %s (zone=%s", bk.Title, strings.Join(sec.HeadingPath, " / "), sec.Zone)
	if sec.Contributor != "" {
		fmt.Fprintf(&b, ", contributor=%s", sec.Contributor)
	}
	fmt.Fprintf(&b, ", 共 %d 段，当前 offset=%d)：\n\n", len(blocks), offset)
	shown := 0
	for i := offset; i < len(blocks) && shown < limit; i++ {
		blk := blocks[i]
		if strings.TrimSpace(blk.RawText) == "" {
			continue
		}
		if blk.Kind == model.BlockHeading {
			fmt.Fprintf(&b, "### %s\n", blk.RawText)
		} else {
			cite := l.registerBlockRef(ctx, *bk, *sec, blk)
			fmt.Fprintf(&b, "[%s] %s %s\n", blk.BlockID, blk.RawText, cite)
		}
		shown++
		if len([]rune(b.String())) > 4000 {
			break
		}
	}
	if fns, fErr := l.meta.ListSectionFootnotes(ctx, sectionID); fErr == nil && len(fns) > 0 {
		b.WriteString("\n脚注：\n")
		for _, fn := range fns {
			cite := l.registerBlockRef(ctx, *bk, *sec, fn)
			fmt.Fprintf(&b, "- %s %s\n", fn.RawText, cite)
		}
	}
	return b.String(), fmt.Sprintf("精读 %s (%d 段)", sec.Title, shown), nil
}

func (l *turnLedger) toolGetWindow(ctx context.Context, blockID, anchorID string, window int) (string, string, error) {
	if l.meta == nil {
		return "元数据存储不可用。", "无元数据", nil
	}
	if window <= 0 || window > 4 {
		window = l.maxWindow
	}
	if strings.TrimSpace(blockID) == "" && strings.TrimSpace(anchorID) != "" {
		a, err := l.meta.GetAnchor(ctx, strings.TrimSpace(anchorID))
		if err != nil || a == nil {
			return fmt.Sprintf("未找到锚点 %q。", anchorID), "锚点不存在", nil
		}
		blockID = a.BlockID
	}
	if strings.TrimSpace(blockID) == "" {
		return "请提供 block_id 或 anchor_id。", "缺少参数", nil
	}
	w, err := l.meta.GetAttributionWindow(ctx, blockID, window)
	if err != nil || w == nil {
		return fmt.Sprintf("未找到段落 %q。", blockID), "段落不存在", nil
	}
	if !l.inScopeBook(w.Book.BookID) {
		return "该段落不在当前检索范围内。", "超出范围", nil
	}
	cite := l.registerBlockRef(ctx, w.Book, w.Section, w.Target)
	var b strings.Builder
	fmt.Fprintf(&b, "《%s》 — %s (zone=%s", w.Book.Title, strings.Join(w.Section.HeadingPath, " / "), w.Section.Zone)
	if w.Section.Contributor != "" {
		fmt.Fprintf(&b, ", contributor=%s", w.Section.Contributor)
	}
	b.WriteString(")\n")
	for _, blk := range w.Before {
		fmt.Fprintf(&b, "前文：%s\n", blk.RawText)
	}
	fmt.Fprintf(&b, "目标段 (%s)：%s\n", cite, w.Target.RawText)
	for _, blk := range w.After {
		fmt.Fprintf(&b, "后文：%s\n", blk.RawText)
	}
	for _, fn := range w.Footnotes {
		fnCite := l.registerBlockRef(ctx, w.Book, w.Section, fn)
		fmt.Fprintf(&b, "脚注 (%s)：%s\n", fnCite, fn.RawText)
	}
	return b.String(), fmt.Sprintf("查看上下文《%s》", w.Book.Title), nil
}

func (l *turnLedger) toolReadWiki(ctx context.Context, slug, query string) (string, string, error) {
	if l.lib == nil {
		return "书库未打开。", "无书库", nil
	}
	pages, err := pipeline.ListWikiPages(l.lib)
	if err != nil {
		return "", "读取 Wiki 失败", err
	}
	slug = strings.TrimSpace(slug)
	if slug == "" {
		q := strings.ToLower(strings.TrimSpace(query))
		var b strings.Builder
		matched := 0
		for _, p := range pages {
			base := filepath.Base(p.RelPath)
			if base == "index.md" || base == "log.md" {
				continue
			}
			if l.restricted && (p.Frontmatter.PageType != "source" || !l.inScopeBook(p.Slug)) {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(p.Frontmatter.Title+" "+p.Slug+" "+p.Body), q) {
				continue
			}
			matched++
			fmt.Fprintf(&b, "- `%s` %s (type=%s)\n", p.Slug, p.Frontmatter.Title, p.Frontmatter.PageType)
			if matched >= 20 {
				break
			}
		}
		if matched == 0 {
			return "当前范围内暂无匹配的 Wiki 页面。", "0 页 Wiki", nil
		}
		return b.String(), fmt.Sprintf("列出 %d 页 Wiki", matched), nil
	}

	for _, p := range pages {
		if p.Slug != slug {
			continue
		}
		if l.restricted && (p.Frontmatter.PageType != "source" || !l.inScopeBook(p.Slug)) {
			return fmt.Sprintf("Wiki 页面 %q 包含当前范围外书目，已按范围隔离。", slug), "Wiki 超出范围", nil
		}
		expanded := anchor.ExpandNumberedCitations(p.Body, p.Frontmatter.Anchors)
		for _, id := range wiki.ExtractAnchorIDs(expanded) {
			l.registerAnchorID(ctx, id)
		}
		runes := []rune(expanded)
		if len(runes) > 4500 {
			expanded = string(runes[:4500]) + "\n...(已截断)"
		}
		return fmt.Sprintf("# %s (%s)\n\n%s", p.Frontmatter.Title, p.Slug, expanded), fmt.Sprintf("阅读 Wiki [[%s]]", p.Slug), nil
	}
	return fmt.Sprintf("未找到 Wiki 页面 %q。", slug), "Wiki 不存在", nil
}

func (l *turnLedger) toolListClaims(ctx context.Context, concept, sectionID string) (string, string, error) {
	if l.meta == nil {
		return "元数据存储不可用。", "无元数据", nil
	}
	var claims []storage.ClaimRecord
	var label string
	if secID := strings.TrimSpace(sectionID); secID != "" {
		sec, err := l.meta.GetSection(ctx, secID)
		if err != nil || sec == nil || !l.inScopeBook(sec.BookID) {
			return "章节不存在或不在当前检索范围内。", "章节超出范围", nil
		}
		var cErr error
		claims, cErr = l.meta.ListClaimsBySection(ctx, secID)
		if cErr != nil {
			return "", "查询命题失败", cErr
		}
		label = sec.Title
	} else if cName := strings.TrimSpace(concept); cName != "" {
		concepts, err := l.meta.ListConcepts(ctx)
		if err != nil {
			return "", "查询概念失败", err
		}
		targetID := ""
		lower := strings.ToLower(cName)
		for _, c := range concepts {
			if strings.EqualFold(c.ConceptID, cName) || strings.ToLower(c.Canonical) == lower || slices.ContainsFunc(c.Aliases, func(a string) bool { return strings.ToLower(a) == lower }) {
				targetID = c.ConceptID
				label = c.Canonical
				break
			}
		}
		if targetID == "" {
			return fmt.Sprintf("未找到概念 %q。", cName), "概念不存在", nil
		}
		var cErr error
		claims, cErr = l.meta.ListClaimsByConcept(ctx, targetID)
		if cErr != nil {
			return "", "查询命题失败", cErr
		}
	} else {
		return "请提供 concept 或 section_id。", "缺少参数", nil
	}

	var b strings.Builder
	count := 0
	for _, cl := range claims {
		if !l.inScopeBook(cl.BookID) {
			continue
		}
		if cl.AnchorID != "" && !l.registerAnchorID(ctx, cl.AnchorID) {
			continue
		}
		count++
		fmt.Fprintf(&b, "%d. 《%s》 | proposer=%s", count, cl.BookTitle, cl.Proposer)
		if cl.Contributor != "" {
			fmt.Fprintf(&b, " | contributor=%s", cl.Contributor)
		}
		fmt.Fprintf(&b, " | stance=%s | direct=%v | [^%s]\n   命题：%s\n   原文：%q\n",
			cl.AuthorStance, cl.DirectMatch, cl.AnchorID, cl.Proposition, cl.EvidenceQuote)
		if count >= 15 {
			break
		}
	}
	if count == 0 {
		return fmt.Sprintf("%q 在当前范围内暂无已抽取命题。", label), "0 条命题", nil
	}
	return b.String(), fmt.Sprintf("查询 %s 命题 (%d 条)", label, count), nil
}
