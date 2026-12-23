package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/pipeline"
	"github.com/Lan-zk/ardea/internal/retrieval"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
)

// turnLedger tracks all verified anchors and ephemeral QueryRefs surfaced to the
// model during a single agent turn so post-run grounding can enforce strict whitelisting.
type turnLedger struct {
	mu              sync.Mutex
	lib             *library.Library
	meta            storage.MetaStore
	lex             storage.LexicalIndex
	vec             storage.VectorIndex
	provider        llm.ModelProvider
	bookIDs         []string
	wantedBooks     map[string]bool
	restricted      bool
	maxWindow       int
	allowedAnchors  map[string]bool
	ephemeralQRefs  map[string]workspace.QueryRef
	qrefTitles      map[string]string
	searchedBlocks  map[string]bool
	readBlocks      map[string]bool
	readBlockIDs    map[string]bool
	readBooks       map[string]bool
	docCache        map[string]*model.CanonicalDocument
	evidenceCount   int
	fatalGateErr    error
	visibleEvidence []VisibleEvidence
	visibleIndex    map[string]int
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
		searchedBlocks: map[string]bool{},
		readBlocks:     map[string]bool{},
		readBlockIDs:   map[string]bool{},
		readBooks:      map[string]bool{},
		docCache:       map[string]*model.CanonicalDocument{},
		visibleIndex:   map[string]int{},
	}
}

func (l *turnLedger) markSearched(blockID string) {
	if blockID == "" {
		return
	}
	l.mu.Lock()
	l.searchedBlocks[blockID] = true
	l.mu.Unlock()
}

func (l *turnLedger) snapshotReadBlockIDs() map[string]bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.readBlockIDs) == 0 {
		return nil
	}
	out := make(map[string]bool, len(l.readBlockIDs))
	for k, v := range l.readBlockIDs {
		out[k] = v
	}
	return out
}

func (l *turnLedger) missingReadBooks(requested []string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var missing []string
	for _, id := range requested {
		if id = strings.TrimSpace(id); id != "" && !l.readBooks[id] {
			missing = append(missing, id)
		}
	}
	return missing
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

// registerBlockEvidence mints a block-level ephemeral [^qref_...] tag for blk and
// formats up to 4 active anchors with their exact text, whitelisting ONLY the anchors
// actually rendered to the model.
func (l *turnLedger) registerBlockEvidence(ctx context.Context, book model.Book, sec model.Section, blk model.Block, focusAnchorID string) (string, string) {
	if strings.TrimSpace(blk.RawText) == "" {
		return "", ""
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
	anchors := l.activeAnchorsForBlock(ctx, book.BookID, blk.BlockID)
	if focusAnchorID != "" && len(anchors) > 1 {
		for i, a := range anchors {
			if a.AnchorID == focusAnchorID && i > 0 {
				anchors[0], anchors[i] = anchors[i], anchors[0]
				break
			}
		}
	}
	var anchorBuf strings.Builder
	const maxBlockAnchors = 4
	shown := 0
	var shownAnchorIDs []string
	var shownAnchorExact []string
	for _, a := range anchors {
		if shown >= maxBlockAnchors {
			break
		}
		shownAnchorIDs = append(shownAnchorIDs, a.AnchorID)
		shownAnchorExact = append(shownAnchorExact, a.Exact)
		shown++
	}
	l.mu.Lock()
	l.ephemeralQRefs[qref.QRefID] = qref
	l.qrefTitles[qref.QRefID] = book.Title
	if book.BookID != "" {
		l.readBooks[book.BookID] = true
	}
	if blk.BlockID != "" {
		l.readBlockIDs[blk.BlockID] = true
		l.readBlocks[book.BookID+"@"+book.ActiveRevID+"#"+blk.BlockID] = true
	}
	shown = 0
	for _, a := range anchors {
		if shown >= maxBlockAnchors {
			break
		}
		l.allowedAnchors[a.AnchorID] = true
		fmt.Fprintf(&anchorBuf, "   - 已建锚点 [^%s] 原文：%q\n", a.AnchorID, a.Exact)
		shown++
	}
	l.recordVisibleEvidenceLocked(VisibleEvidence{
		Ref:             "[^" + qref.QRefID + "]",
		Kind:            "block",
		BookID:          book.BookID,
		BookTitle:       book.Title,
		BookAuthor:      book.Author,
		WorkID:          book.WorkID,
		RevisionID:      book.ActiveRevID,
		BlockID:         blk.BlockID,
		SectionID:       sec.SectionID,
		SectionPath:     append([]string(nil), sec.HeadingPath...),
		Zone:            sec.Zone,
		Contributor:     sec.Contributor,
		ContributorRole: sec.ContributorRole,
		PageLabel:       blk.PageLabel,
		BlockKind:       string(blk.Kind),
		Quote:           blk.RawText,
		QRefID:          qref.QRefID,
		AnchorIDs:       shownAnchorIDs,
		AnchorExact:     shownAnchorExact,
	})
	l.evidenceCount++
	l.mu.Unlock()
	return "[^" + qref.QRefID + "]", anchorBuf.String()
}

// recordVisibleEvidenceLocked appends or refreshes one evidence snapshot actually
// rendered to the model in this turn. Caller must hold l.mu.
func (l *turnLedger) recordVisibleEvidenceLocked(item VisibleEvidence) {
	if l.visibleIndex == nil {
		l.visibleIndex = map[string]int{}
	}
	key := item.Ref
	if key == "" {
		key = item.Kind + ":" + item.BookID + ":" + item.RevisionID + ":" + item.BlockID + ":" + item.AnchorID
		item.Ref = key
	}
	if idx, ok := l.visibleIndex[key]; ok {
		prev := l.visibleEvidence[idx]
		// Preserve richer fields when the same ref is rendered again.
		if item.Quote == "" {
			item.Quote = prev.Quote
		}
		if len(item.Context) == 0 {
			item.Context = prev.Context
		}
		if len(item.AnchorIDs) == 0 {
			item.AnchorIDs = prev.AnchorIDs
			item.AnchorExact = prev.AnchorExact
		}
		if !item.AttributionDrift {
			item.AttributionDrift = prev.AttributionDrift
		}
		if item.AttributionDriftNote == "" {
			item.AttributionDriftNote = prev.AttributionDriftNote
		}
		if item.Stance == "" {
			item.Stance = prev.Stance
		}
		if item.Proposer == "" {
			item.Proposer = prev.Proposer
		}
		if item.Proposition == "" {
			item.Proposition = prev.Proposition
		}
		if item.Zone == "" {
			item.Zone = prev.Zone
		}
		if item.Contributor == "" {
			item.Contributor = prev.Contributor
		}
		if item.ContributorRole == "" {
			item.ContributorRole = prev.ContributorRole
		}
		l.visibleEvidence[idx] = item
		return
	}
	l.visibleIndex[key] = len(l.visibleEvidence)
	l.visibleEvidence = append(l.visibleEvidence, item)
}

func (l *turnLedger) attachVisibleWindow(w *storage.AttributionWindow) {
	if w == nil || l == nil {
		return
	}
	var contextLines []string
	addBlock := func(prefix string, blk model.Block) {
		if strings.TrimSpace(blk.RawText) == "" {
			return
		}
		blkSec := w.SectionFor(blk)
		label := prefix
		if blkSec.SectionID != "" && blkSec.SectionID != w.Section.SectionID {
			label += "[" + pipeline.FormatSectionAttribution(blkSec) + "]"
		}
		contextLines = append(contextLines, label+": "+blk.RawText)
	}
	for _, blk := range w.Before {
		addBlock("前文", blk)
	}
	for _, blk := range w.After {
		addBlock("后文", blk)
	}
	for _, fn := range w.Footnotes {
		fnSec := w.SectionFor(fn)
		contextLines = append(contextLines, "脚注（独立作者未确认，关联节 "+pipeline.FormatSectionAttribution(fnSec)+"）: "+fn.RawText)
	}
	if len(contextLines) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.visibleEvidence {
		item := &l.visibleEvidence[i]
		if item.Kind == "block" && item.BookID == w.Book.BookID && item.RevisionID == w.Book.ActiveRevID && item.BlockID == w.Target.BlockID {
			item.Context = append([]string(nil), contextLines...)
			return
		}
	}
}

func (l *turnLedger) snapshotVisibleEvidence() []VisibleEvidence {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]VisibleEvidence, 0, len(l.visibleEvidence))
	for _, item := range l.visibleEvidence {
		cp := item
		cp.SectionPath = append([]string(nil), item.SectionPath...)
		cp.AnchorIDs = append([]string(nil), item.AnchorIDs...)
		cp.AnchorExact = append([]string(nil), item.AnchorExact...)
		cp.Context = append([]string(nil), item.Context...)
		cp.Qualifiers = append([]string(nil), item.Qualifiers...)
		out = append(out, cp)
	}
	return out
}

func (l *turnLedger) annotateVisibleClaim(anchorID string, cl storage.ClaimRecord) {
	if l == nil || anchorID == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.visibleEvidence {
		item := &l.visibleEvidence[i]
		if item.Kind == "anchor" && item.AnchorID == anchorID {
			item.Stance = string(cl.AuthorStance)
			item.Proposer = cl.Proposer
			item.Proposition = cl.Proposition
			if item.Contributor == "" {
				item.Contributor = cl.Contributor
			}
			if item.Quote == "" {
				item.Quote = cl.EvidenceQuote
			}
			return
		}
	}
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
	item := VisibleEvidence{
		Ref:                  "[^" + a.AnchorID + "]",
		Kind:                 "anchor",
		AnchorID:             a.AnchorID,
		BookID:               a.BookID,
		RevisionID:           a.RevisionID,
		BlockID:              a.BlockID,
		SectionID:            a.SectionID,
		SectionPath:          append([]string(nil), a.SectionPath...),
		Quote:                a.Exact,
		PageLabel:            a.PageLabel,
		AttributionDrift:     a.AttributionDrift,
		AttributionDriftNote: a.AttributionDriftNote,
	}
	if a.Attribution != nil {
		item.Zone = a.Attribution.Zone
		item.Contributor = a.Attribution.Contributor
		item.ContributorRole = a.Attribution.ContributorRole
		item.BlockKind = string(a.Attribution.BlockKind)
	}
	if bk, bkErr := l.meta.GetBook(ctx, a.BookID); bkErr == nil && bk != nil {
		item.BookTitle = bk.Title
		item.BookAuthor = bk.Author
		item.WorkID = bk.WorkID
	}
	l.recordVisibleEvidenceLocked(item)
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
			Description: "List all books in the current scope with book_id, title, author, tags, work_id (shared work grouping), and card-extraction progress.",
			Parameters:  obj(map[string]any{}),
		},
		{
			Name:        "search_passages",
			Description: "Search primary-text passages in the current scope, returning verbatim hits or section navigation clues. Provide either query or terms.",
			Parameters: obj(map[string]any{
				"query":        str("A question or search expression. Runs lexical search, combined with semantic search when available."),
				"terms":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "List of up to 12 distinct terms (proper names, alternate translations, original-language forms) searched lexically one by one and interleaved. When non-empty, replaces query."},
				"exact_phrase": map[string]any{"type": "boolean", "description": "Require contiguous lexical phrase matching (case-insensitive, normalized whitespace) for query or each item in terms."},
				"exclude_read": map[string]any{"type": "boolean", "description": "Skip blocks already returned as primary-text evidence in this turn to surface new passages."},
				"book_id":      str("Restrict search to a single book_id within the current scope."),
				"limit":        integer("Maximum total results to return (1-16, default 8)."),
			}),
		},
		{
			Name:        "read_section",
			Description: "List a book's table of contents (when section_id is omitted) or read blocks and footnotes from a section in order.",
			Parameters: obj(map[string]any{
				"book_id":    str("Target book_id (required)."),
				"section_id": str("Section ID to read; omit to list the book's sections."),
				"offset":     integer("Zero-based block offset within the section (default 0). Use the returned next_offset to continue."),
				"limit":      integer("Maximum blocks to show including headings (1-20, default 12). Long sections may stop early."),
			}, "book_id"),
		},
		{
			Name:        "get_attribution_window",
			Description: "Inspect the surrounding context and attribution of a passage: target block, neighboring blocks, cross-section zone/contributor shifts, and linked footnotes.",
			Parameters: obj(map[string]any{
				"block_id":  str("Target block_id (provide either block_id or anchor_id)."),
				"anchor_id": str("Bare anchor ID starting with a_. For whole-block qref citations, pass block_id instead."),
				"window":    integer("Number of neighboring blocks before and after to include (1-4; omit to use the turn default)."),
			}),
		},
		{
			Name:        "read_wiki",
			Description: "List compiled wiki pages (when slug is omitted) or read a wiki page by slug. When book scope is restricted, only in-scope source pages are accessible.",
			Parameters: obj(map[string]any{
				"slug":  str("Wiki page slug to read; omit to list up to 20 matching pages."),
				"query": str("Substring filter over title, slug, and body (used only when listing pages)."),
			}),
		},
		{
			Name:        "list_claims",
			Description: "List extracted claim cards (proposer, contributor, author stance, proposition, and quote) by concept or section, up to 15 items.",
			Parameters: obj(map[string]any{
				"concept":    str("Exact match (case-insensitive) against concept canonical name, alias, or concept_id. Provide either concept or section_id."),
				"section_id": str("Restrict to claims from this section; takes precedence if both parameters are set."),
			}),
		},
		{
			Name:        "read_book_structure",
			Description: "Read-only concise navigation clues for one in-scope book from xray.json/mindmap.json/matrix.json under build/reading/<book_id>/<rev_id>/, or EvidenceUnit/EvidenceEdge metadata. Never mints citations or treats unread blocks as quoted evidence.",
			Parameters: obj(map[string]any{
				"book_id": str("Target book_id within the current scope."),
			}, "book_id"),
		},
	}
}

func (l *turnLedger) executeTool(ctx context.Context, tc llm.ToolCall) (output string, summary string, err error) {
	switch tc.Name {
	case "list_books":
		return l.toolListBooks(ctx)
	case "search_passages":
		var args struct {
			Query       string   `json:"query"`
			Terms       []string `json:"terms"`
			ExactPhrase bool     `json:"exact_phrase"`
			ExcludeRead bool     `json:"exclude_read"`
			BookID      string   `json:"book_id"`
			Limit       int      `json:"limit"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return "", "参数解析失败", fmt.Errorf("invalid search_passages args: %w", err)
		}
		return l.toolSearchPassages(ctx, args.Query, args.Terms, args.ExactPhrase, args.ExcludeRead, args.BookID, args.Limit)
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
	case "read_book_structure":
		var args struct {
			BookID string `json:"book_id"`
		}
		if err := json.Unmarshal([]byte(tc.Arguments), &args); err != nil {
			return "", "参数解析失败", fmt.Errorf("invalid read_book_structure args: %w", err)
		}
		return l.toolReadBookStructure(ctx, args.BookID)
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
	stats, _ := l.meta.ListBookStats(ctx)
	var b strings.Builder
	inScope := 0
	for _, bk := range books {
		if !l.inScopeBook(bk.BookID) {
			continue
		}
		inScope++
		st := stats[bk.BookID]
		var ch string
		switch {
		case bk.IndexOnly:
			ch = "仅词法(index_only)"
		case st.CardCount == 0:
			ch = "仅词法(未建卡)"
		case st.SectionCount > 0 && st.CardCount < st.SectionCount:
			ch = "部分语义+全词法"
		default:
			ch = "语义+词法"
		}
		fmt.Fprintf(&b, "- `%s` 《%s》 | 作者：%s | 标签：%s | 画像：%s | 已抽取 %d/%d 节 (%s)",
			bk.BookID, bk.Title, bk.Author, strings.Join(bk.Tags, ","), bk.Profile, st.CardCount, st.SectionCount, ch)
		if bk.WorkID != "" {
			fmt.Fprintf(&b, " | work_id=%s", bk.WorkID)
		}
		b.WriteByte('\n')
	}
	if inScope == 0 {
		return fmt.Sprintf("当前检索范围内共有 0 本书（全库共 %d 本书）。", len(books)), "0 本书在范围内", nil
	}
	header := fmt.Sprintf("当前范围书目（%d/%d 本）：\n", inScope, len(books))
	return header + b.String(), fmt.Sprintf("列出 %d 本书", inScope), nil
}

func (l *turnLedger) toolSearchPassages(ctx context.Context, query string, terms []string, exactPhrase, excludeRead bool, bookID string, limit int) (string, string, error) {
	query = strings.TrimSpace(query)
	if query == "" && len(terms) == 0 {
		return "请提供检索关键词或 terms 词项列表。", "空检索词", nil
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

	var excludeSet map[string]bool
	if excludeRead {
		excludeSet = l.snapshotReadBlockIDs()
	}

	if len(terms) > 0 {
		if l.lex == nil {
			return "词法索引不可用。", "无词法索引", nil
		}
		hits, err := retrieval.InterleavedMultiTermSearch(ctx, l.lex, storage.SearchQuery{
			BookIDs:     targetBooks,
			ExactPhrase: exactPhrase,
		}, terms, excludeSet, limit)
		if err != nil {
			return "", "多词交错检索失败", err
		}
		if len(hits) == 0 {
			if excludeRead {
				return "这批候选中未命中新段落（已跳过本轮已读段落）。", "命中 0 条", nil
			}
			return "多词交错检索未命中新段落。", "命中 0 条", nil
		}
		var b strings.Builder
		count := 0
		for _, h := range hits {
			if l.meta == nil || !l.inScopeBook(h.BookID) {
				continue
			}
			id := h.BlockID
			navOnly := false
			if (id == "" || h.Kind == "section") && h.SectionID != "" {
				if resolved, matched := retrieval.ResolveSectionBlocks(ctx, l.meta, h.SectionID, h.MatchedTerm, 1); len(resolved) > 0 {
					id = resolved[0].BlockID
					navOnly = !matched
				}
			}
			if id == "" || (excludeSet != nil && excludeSet[id]) {
				continue
			}
			w, wErr := l.meta.GetAttributionWindow(ctx, id, 1)
			if wErr != nil || w == nil || !l.inScopeBook(w.Book.BookID) {
				continue
			}
			l.markSearched(w.Target.BlockID)
			count++
			if navOnly {
				fmt.Fprintf(&b, "%d. 《%s》 — %s (book_id=%s, section_id=%s, block_id=%s, 命中词=%q) [首段仅作导航，尚未定位相关原段；可用 read_section(book_id=%s, section_id=%s) 查看本节]\n   首段预览：%s\n",
					count, w.Book.Title, strings.Join(w.Section.HeadingPath, " / "),
					w.Book.BookID, w.Section.SectionID, w.Target.BlockID, h.MatchedTerm, w.Book.BookID, w.Section.SectionID, w.Target.RawText)
				continue
			}
			cite, anchorLines := l.registerBlockEvidence(ctx, w.Book, w.Section, w.Target, "")
			l.attachVisibleWindow(w)
			fmt.Fprintf(&b, "%d. 《%s》 — %s (book_id=%s, section_id=%s, block_id=%s, 命中词=%q, %s)\n   整段引用：%s\n%s%s   原文：%s\n",
				count, w.Book.Title, strings.Join(w.Section.HeadingPath, " / "),
				w.Book.BookID, w.Section.SectionID, w.Target.BlockID, h.MatchedTerm, pipeline.FormatSectionAttribution(w.Section), cite, anchorLines, formatCompactWindowContext(w), w.Target.RawText)
		}
		if count == 0 {
			if excludeRead {
				return "这批候选中未命中新段落（已跳过本轮已读段落）。", "命中 0 条", nil
			}
			return "多词交错检索未命中可用新段落。", "命中 0 条", nil
		}
		return b.String(), fmt.Sprintf("多词交错检索命中 %d 条", count), nil
	}

	lexQuery := query
	if !exactPhrase && l.lib != nil {
		if rels := l.lib.GetTaxonomy().Relations; len(rels) > 0 {
			if extra := model.ExpandNarrowerTerms(rels, query, 8); len(extra) > 0 {
				lexQuery += " " + strings.Join(extra, " ")
			}
		}
	}

	var lexHits, semHits []storage.SearchHit
	if l.lex != nil {
		hits, err := l.lex.Search(ctx, storage.SearchQuery{Query: lexQuery, BookIDs: targetBooks, Limit: limit * 2, ExactPhrase: exactPhrase})
		if err != nil {
			return "", "词法检索失败", err
		}
		lexHits = hits
	}
	var semNote string
	if !exactPhrase && l.vec != nil && l.vec.Len() > 0 && l.provider != nil {
		if gateErr := retrieval.CheckSemanticGate(ctx, l.lib, l.vec, l.provider); gateErr != nil {
			l.fatalGateErr = gateErr
			return "", "语义检索门禁未通过", gateErr
		}
		eligible, idxOnlyCount, fErr := retrieval.FilterSemanticEligibleBooks(ctx, l.meta, targetBooks, l.restricted || len(targetBooks) > 0)
		if fErr != nil {
			return "", "语义检索范围过滤失败", fErr
		}
		if retrieval.ShouldSkipSemanticSearch(l.restricted || len(targetBooks) > 0, eligible, idxOnlyCount) {
			if idxOnlyCount > 0 {
				semNote = "（注：当前检索范围内的书目均为 index_only，仅使用词法检索）\n"
			} else {
				semNote = "（注：当前检索范围内没有可用的语义书目，仅使用词法检索）\n"
			}
		} else {
			vecs, err := l.provider.Embed(ctx, []string{query})
			if err != nil {
				return "", "语义向量编码失败", err
			}
			if len(vecs) > 0 {
				if vErr := retrieval.VerifyEmbeddedSpace(ctx, l.vec, l.provider, len(vecs[0])); vErr != nil {
					l.fatalGateErr = vErr
					return "", "语义向量空间校验未通过", vErr
				}
				filterIDs := targetBooks
				if eligible != nil {
					filterIDs = eligible
				}
				hits, sErr := l.vec.Search(vecs[0], limit*2, filterIDs)
				if sErr != nil {
					return "", "语义向量检索失败", sErr
				}
				semHits = hits
			}
		}
	}

	unmatchedSections := map[string]bool{}
	matchedBlocks := map[string]bool{}
	resolveHits := func(hits []storage.SearchHit) []storage.SearchHit {
		out := make([]storage.SearchHit, 0, len(hits))
		for _, h := range hits {
			if !l.inScopeBook(h.BookID) {
				continue
			}
			id := h.BlockID
			if (id == "" || h.Kind == "section") && h.SectionID != "" && l.meta != nil {
				if resolved, matched := retrieval.ResolveSectionBlocks(ctx, l.meta, h.SectionID, query, 1); len(resolved) > 0 {
					id = resolved[0].BlockID
					if matched {
						matchedBlocks[id] = true
					} else {
						unmatchedSections[id] = true
					}
				}
			} else if id != "" {
				matchedBlocks[id] = true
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
	maxPerBook := 0
	if len(targetBooks) != 1 {
		maxPerBook = max(2, (limit+1)/2)
	}
	fused := storage.RRFMergeWeighted(
		[][]storage.SearchHit{resolveHits(lexHits), resolveHits(semHits)},
		[]float64{1.0, semW},
		k, limit, maxPerBook,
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
		if excludeSet != nil && excludeSet[h.BlockID] {
			continue
		}
		w, err := l.meta.GetAttributionWindow(ctx, h.BlockID, 1)
		if err != nil || w == nil || !l.inScopeBook(w.Book.BookID) {
			continue
		}
		l.markSearched(w.Target.BlockID)
		count++
		if unmatchedSections[w.Target.BlockID] && !matchedBlocks[w.Target.BlockID] {
			fmt.Fprintf(&b, "%d. 《%s》 — %s (book_id=%s, section_id=%s, block_id=%s) [首段仅作导航，尚未定位相关原段；可用 read_section(book_id=%s, section_id=%s) 查看本节]\n   首段预览：%s\n",
				count, w.Book.Title, strings.Join(w.Section.HeadingPath, " / "),
				w.Book.BookID, w.Section.SectionID, w.Target.BlockID, w.Book.BookID, w.Section.SectionID, w.Target.RawText)
			continue
		}
		cite, anchorLines := l.registerBlockEvidence(ctx, w.Book, w.Section, w.Target, "")
		l.attachVisibleWindow(w)
		fmt.Fprintf(&b, "%d. 《%s》 — %s (book_id=%s, section_id=%s, block_id=%s, %s)\n   整段引用：%s\n%s%s   原文：%s\n",
			count, w.Book.Title, strings.Join(w.Section.HeadingPath, " / "),
			w.Book.BookID, w.Section.SectionID, w.Target.BlockID, pipeline.FormatSectionAttribution(w.Section), cite, anchorLines, formatCompactWindowContext(w), w.Target.RawText)
	}
	if count == 0 {
		if excludeRead {
			return semNote + "这批候选中未命中新段落（已跳过本轮已读段落）。", "命中 0 条", nil
		}
		return semNote + "当前范围内未检索到可用原典段落。", "命中 0 条", nil
	}
	return b.String(), fmt.Sprintf("检索 %q 命中 %d 条", query, count), nil
}

func formatCompactWindowContext(w *storage.AttributionWindow) string {
	if w == nil {
		return ""
	}
	var b strings.Builder
	for _, blk := range w.Before {
		blkSec := w.SectionFor(blk)
		if blkSec.SectionID != "" && blkSec.SectionID != w.Section.SectionID {
			fmt.Fprintf(&b, "   前文 (block_id=%s, 跨节归属 %s)：%s\n", blk.BlockID, pipeline.FormatSectionAttribution(blkSec), blk.RawText)
		} else {
			fmt.Fprintf(&b, "   前文 (block_id=%s)：%s\n", blk.BlockID, blk.RawText)
		}
	}
	for _, blk := range w.After {
		blkSec := w.SectionFor(blk)
		if blkSec.SectionID != "" && blkSec.SectionID != w.Section.SectionID {
			fmt.Fprintf(&b, "   后文 (block_id=%s, 跨节归属 %s)：%s\n", blk.BlockID, pipeline.FormatSectionAttribution(blkSec), blk.RawText)
		} else {
			fmt.Fprintf(&b, "   后文 (block_id=%s)：%s\n", blk.BlockID, blk.RawText)
		}
	}
	for _, fn := range w.Footnotes {
		fnSec := w.SectionFor(fn)
		fmt.Fprintf(&b, "   脚注（独立作者未确认，关联节 %s）：%s\n", pipeline.FormatSectionAttribution(fnSec), fn.RawText)
	}
	return b.String()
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
	nextIdx := offset
	var readContent []model.Block
	for i := offset; i < len(blocks) && shown < limit; i++ {
		nextIdx = i + 1
		blk := blocks[i]
		if strings.TrimSpace(blk.RawText) == "" {
			continue
		}
		if blk.Kind == model.BlockHeading {
			fmt.Fprintf(&b, "### %s\n", blk.RawText)
		} else {
			cite, anchorLines := l.registerBlockEvidence(ctx, *bk, *sec, blk, "")
			fmt.Fprintf(&b, "[%s] %s %s\n%s", blk.BlockID, blk.RawText, cite, anchorLines)
			readContent = append(readContent, blk)
		}
		shown++
		if utf8.RuneCountInString(b.String()) > 4000 {
			break
		}
	}
	nextOffset := -1
	for k := nextIdx; k < len(blocks); k++ {
		if strings.TrimSpace(blocks[k].RawText) != "" {
			nextOffset = k
			break
		}
	}
	if nextOffset >= 0 {
		fmt.Fprintf(&b, "\n本节未完，可继续调用 read_section(book_id=%s, section_id=%s, offset=%d)（next_offset=%d）。\n", bk.BookID, sec.SectionID, nextOffset, nextOffset)
	}
	var readNotes []model.Block
	if fns, fErr := l.meta.ListSectionFootnotes(ctx, sectionID); fErr == nil && len(fns) > 0 && utf8.RuneCountInString(b.String()) <= 4000 {
		b.WriteString("\n脚注（独立作者未确认）：\n")
		omittedNotes := 0
		for idx, fn := range fns {
			if utf8.RuneCountInString(b.String()) > 4000 {
				omittedNotes = len(fns) - idx
				break
			}
			cite, anchorLines := l.registerBlockEvidence(ctx, *bk, *sec, fn, "")
			fmt.Fprintf(&b, "- %s %s\n%s", fn.RawText, cite, anchorLines)
			readNotes = append(readNotes, fn)
		}
		if omittedNotes > 0 {
			fmt.Fprintf(&b, "（另有 %d 条脚注因单次预算未展开）\n", omittedNotes)
		}
	}
	if clues := extractReadOnlyClues(readContent, readNotes, 4); len(clues) > 0 {
		b.WriteString("\n【只读线索提示（可追查词语与来源）】\n")
		for _, cl := range clues {
			fmt.Fprintf(&b, "- %s\n", cl)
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
	focusAnchorID := strings.TrimSpace(anchorID)
	if strings.TrimSpace(blockID) == "" && focusAnchorID != "" {
		a, err := l.meta.GetAnchor(ctx, focusAnchorID)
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
	cite, anchorLines := l.registerBlockEvidence(ctx, w.Book, w.Section, w.Target, focusAnchorID)
	l.attachVisibleWindow(w)
	var b strings.Builder
	fmt.Fprintf(&b, "《%s》 — %s（%s）\n", w.Book.Title, strings.Join(w.Section.HeadingPath, " / "), pipeline.FormatSectionAttribution(w.Section))
	for _, blk := range w.Before {
		blkSec := w.SectionFor(blk)
		if blkSec.SectionID != "" && blkSec.SectionID != w.Section.SectionID {
			fmt.Fprintf(&b, "前文 (block_id=%s, 跨节归属 %s)：%s\n", blk.BlockID, pipeline.FormatSectionAttribution(blkSec), blk.RawText)
		} else {
			fmt.Fprintf(&b, "前文 (block_id=%s)：%s\n", blk.BlockID, blk.RawText)
		}
	}
	fmt.Fprintf(&b, "目标段 (%s)：%s\n%s", cite, w.Target.RawText, anchorLines)
	for _, blk := range w.After {
		blkSec := w.SectionFor(blk)
		if blkSec.SectionID != "" && blkSec.SectionID != w.Section.SectionID {
			fmt.Fprintf(&b, "后文 (block_id=%s, 跨节归属 %s)：%s\n", blk.BlockID, pipeline.FormatSectionAttribution(blkSec), blk.RawText)
		} else {
			fmt.Fprintf(&b, "后文 (block_id=%s)：%s\n", blk.BlockID, blk.RawText)
		}
	}
	for _, fn := range w.Footnotes {
		fnSec := w.SectionFor(fn)
		fnCite, fnAnchorLines := l.registerBlockEvidence(ctx, w.Book, fnSec, fn, focusAnchorID)
		fmt.Fprintf(&b, "脚注（独立作者未确认，关联节 %s，%s）：%s\n%s", pipeline.FormatSectionAttribution(fnSec), fnCite, fn.RawText, fnAnchorLines)
	}
	if clues := extractReadOnlyClues([]model.Block{w.Target}, w.Footnotes, 3); len(clues) > 0 {
		b.WriteString("\n【只读线索提示（可追查词语与来源）】\n")
		for _, cl := range clues {
			fmt.Fprintf(&b, "- %s\n", cl)
		}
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
		expanded = truncateWikiSafely(expanded, 4500)
		pageAllowed := map[string]bool{}
		for _, id := range extractWikiAnyAnchorIDs(expanded) {
			if l.registerAnchorID(ctx, id) {
				pageAllowed[id] = true
			}
		}
		expanded = pipeline.QuarantineInvalidAnchors(expanded, pageAllowed)
		expanded = pipeline.QuarantineInvalidQRefs(expanded, nil)
		return fmt.Sprintf("# %s ([[%s]])\nCompiled wiki page. Use get_attribution_window on an anchor to inspect original passage context.\n\n%s", p.Frontmatter.Title, p.Slug, expanded), fmt.Sprintf("阅读 Wiki [[%s]]", p.Slug), nil
	}
	return fmt.Sprintf("未找到 Wiki 页面 %q。", slug), "Wiki 不存在", nil
}

func (l *turnLedger) toolListClaims(ctx context.Context, concept, sectionID string) (string, string, error) {
	if l.meta == nil {
		return "元数据存储不可用。", "无元数据", nil
	}
	var claims []storage.ClaimRecord
	var label string
	byConcept := false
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
		byConcept = true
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

	if byConcept && len(claims) > 1 {
		claims = balanceClaimsByWorkAndStance(ctx, l.meta, claims)
	}

	var b strings.Builder
	b.WriteString("Extracted claims and stances (check quotes or get_attribution_window for context):\n")
	count := 0
	for _, cl := range claims {
		if !l.inScopeBook(cl.BookID) {
			continue
		}
		quote := cl.EvidenceQuote
		if cl.AnchorID != "" {
			if !l.registerAnchorID(ctx, cl.AnchorID) {
				continue
			}
			if a, aErr := l.meta.GetAnchor(ctx, cl.AnchorID); aErr == nil && a != nil && a.Exact != "" {
				quote = a.Exact
			}
			l.annotateVisibleClaim(cl.AnchorID, cl)
		}
		count++
		fmt.Fprintf(&b, "%d. 《%s》 | proposer=%s", count, cl.BookTitle, cl.Proposer)
		if cl.Contributor != "" {
			fmt.Fprintf(&b, " | contributor=%s", cl.Contributor)
		}
		fmt.Fprintf(&b, " | stance=%s | direct=%v", cl.AuthorStance, cl.DirectMatch)
		if cl.AnchorID != "" {
			fmt.Fprintf(&b, " | [^%s]", cl.AnchorID)
		}
		fmt.Fprintf(&b, "\n   命题：%s\n   原文：%q\n", cl.Proposition, quote)
		if count >= 15 {
			break
		}
	}
	if count == 0 {
		return fmt.Sprintf("%q 在当前范围内暂无已抽取命题。", label), "0 条命题", nil
	}
	return b.String(), fmt.Sprintf("查询 %s 命题 (%d 条)", label, count), nil
}

func (l *turnLedger) toolReadBookStructure(ctx context.Context, bookID string) (string, string, error) {
	bookID = strings.TrimSpace(bookID)
	if bookID == "" || !l.inScopeBook(bookID) {
		return fmt.Sprintf("书目 %q 不存在或不在当前检索范围内。", bookID), "书目超出范围", nil
	}
	if l.lib == nil {
		return "书库未打开，无法读取结构线索。", "无书库", nil
	}
	var bk *model.Book
	revID := ""
	if l.meta != nil {
		if got, err := l.meta.GetBook(ctx, bookID); err == nil && got != nil {
			bk = got
			if !l.inScopeBook(bk.BookID) {
				return fmt.Sprintf("书目 %q 不在当前检索范围内。", bookID), "书目超出范围", nil
			}
			revID = strings.TrimSpace(bk.ActiveRevID)
		}
	}
	readingRoot := filepath.Join(l.lib.Root, "build", "reading", bookID)
	tryDirs := make([]string, 0, 2)
	if revID != "" {
		tryDirs = append(tryDirs, filepath.Join(readingRoot, revID))
	}
	tryDirs = append(tryDirs, readingRoot)
	artifacts := []string{"xray.json", "mindmap.json", "matrix.json"}
	var b strings.Builder
	title := bookID
	if bk != nil && strings.TrimSpace(bk.Title) != "" {
		title = bk.Title
	}
	fmt.Fprintf(&b, "《%s》 只读结构线索 (book_id=%s", title, bookID)
	if revID != "" {
		fmt.Fprintf(&b, ", revision_id=%s", revID)
	}
	b.WriteString("；仅为导航线索，不构成引用，不能用于替代原典阅读)：\n")
	foundArtifacts := 0
	for _, name := range artifacts {
		var data []byte
		var usedDir string
		for _, dir := range tryDirs {
			raw, err := os.ReadFile(filepath.Join(dir, name))
			if err == nil {
				data = raw
				usedDir = dir
				break
			}
		}
		if data == nil {
			continue
		}
		// If only the shared book directory matched, prefer a revision subdir when present.
		if usedDir == readingRoot {
			if entries, err := os.ReadDir(readingRoot); err == nil {
				var revDirs []string
				for _, ent := range entries {
					if ent.IsDir() {
						revDirs = append(revDirs, ent.Name())
					}
				}
				slices.Sort(revDirs)
				for i := len(revDirs) - 1; i >= 0; i-- {
					if raw, err := os.ReadFile(filepath.Join(readingRoot, revDirs[i], name)); err == nil {
						data = raw
						break
					}
				}
			}
		}
		clues := summarizeStructureJSON(name, data, 16)
		if len(clues) == 0 {
			continue
		}
		foundArtifacts++
		fmt.Fprintf(&b, "- %s:\n", name)
		for _, clue := range clues {
			fmt.Fprintf(&b, "  - %s\n", clue)
		}
	}
	if foundArtifacts == 0 && l.meta != nil {
		fmt.Fprintf(&b, "未找到已生成的结构文件；以下为 EvidenceUnit/EvidenceEdge 只读导航线索：\n")
		units, uErr := l.meta.ListUnitsByBook(ctx, bookID)
		if uErr == nil && len(units) > 0 {
			shown := 0
			for _, u := range units {
				if !l.inScopeBook(u.BookID) {
					continue
				}
				if strings.TrimSpace(u.Statement) == "" && len(u.Qualifiers) == 0 {
					continue
				}
				voice := u.Voice.Contributor
				if u.Voice.ContributorRole != "" {
					voice += "(" + u.Voice.ContributorRole + ")"
				}
				if voice == "" && u.Voice.QuotedSpeaker != "" {
					voice = "quoted:" + u.Voice.QuotedSpeaker
				}
				if voice == "" {
					voice = "unspecified"
				}
				qual := ""
				for _, q := range u.Qualifiers {
					if strings.TrimSpace(q.Text) != "" {
						qual = " | qualifiers=" + sanitizeStructureClue(q.Text, 120)
						break
					}
				}
				fmt.Fprintf(&b, "- [%s] %s | section=%s | voice=%s | stance=%s | scope=%s%s\n",
					sanitizeStructureClue(u.Kind, 40), sanitizeStructureClue(u.ID, 80),
					sanitizeStructureClue(u.SectionID, 80), sanitizeStructureClue(voice, 80),
					sanitizeStructureClue(string(u.Voice.AuthorStance), 40),
					sanitizeStructureClue(u.Scope, 80), qual)
				if stmt := sanitizeStructureClue(u.Statement, 180); stmt != "" {
					fmt.Fprintf(&b, "  说明：%s\n", stmt)
				}
				shown++
				if shown >= 18 {
					break
				}
			}
			if shown == 0 {
				fmt.Fprintf(&b, "- 暂无可用 EvidenceUnit（可能尚未抽取证据单元）。\n")
			}
		} else {
			fmt.Fprintf(&b, "- 暂无可用 EvidenceUnit。\n")
		}
		edges, eErr := l.meta.ListEdgesByBook(ctx, bookID)
		if eErr == nil && len(edges) > 0 {
			shown := 0
			for _, e := range edges {
				if !l.inScopeBook(e.BookID) {
					continue
				}
				fmt.Fprintf(&b, "- edge %s -[%s]-> %s | status=%s\n",
					sanitizeStructureClue(e.FromID, 80), sanitizeStructureClue(e.Relation, 40),
					sanitizeStructureClue(e.ToID, 80), sanitizeStructureClue(e.Status, 40))
				shown++
				if shown >= 24 {
					break
				}
			}
		}
	}
	out := b.String()
	if runes := []rune(out); len(runes) > 4200 {
		out = string(runes[:4200]) + "\n...(已截断)"
	}
	if foundArtifacts == 0 && !strings.Contains(out, "EvidenceUnit") && !strings.Contains(out, "- edge ") {
		return fmt.Sprintf("《%s》暂无可用结构线索。仅可将其视为未阅读导航占位，不得据此引用原典。", title), fmt.Sprintf("无结构线索《%s》", title), nil
	}
	return out, fmt.Sprintf("读取《%s》结构线索", title), nil
}

var reStructureCitation = regexp.MustCompile(`\[\^[^\]]*\]|\{\{quote:[^}]*\}\}`)

func sanitizeStructureClue(s string, maxRunes int) string {
	s = reStructureCitation.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.Join(strings.Fields(s), " ")
	if maxRunes > 0 {
		if rs := []rune(s); len(rs) > maxRunes {
			s = string(rs[:maxRunes]) + "…"
		}
	}
	return s
}

func summarizeStructureJSON(name string, data []byte, maxClues int) []string {
	if len(data) == 0 {
		return nil
	}
	if maxClues <= 0 {
		maxClues = 12
	}
	var v any
	var clues []string
	seen := map[string]bool{}
	add := func(s string) {
		s = sanitizeStructureClue(s, 180)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		clues = append(clues, s)
	}
	if err := json.Unmarshal(data, &v); err != nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = sanitizeStructureClue(line, 180)
			if line != "" && !strings.HasPrefix(line, "{") && !strings.HasPrefix(line, "[") && len(clues) < maxClues {
				add(line)
			}
		}
		if len(clues) > 0 {
			return clues
		}
		return []string{sanitizeStructureClue(name+"（已生成结构文件，但无法解析）", 120)}
	}
	visits := 0
	var walk func(node any, path string, depth int)
	walk = func(node any, path string, depth int) {
		if len(clues) >= maxClues || depth > 7 || visits > 500 {
			return
		}
		visits++
		switch x := node.(type) {
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				if len(clues) >= maxClues {
					return
				}
				lower := strings.ToLower(k)
				if strings.Contains(lower, "anchor") || strings.Contains(lower, "qref") || strings.Contains(lower, "citation") {
					continue
				}
				childPath := k
				if path != "" {
					childPath = path + "." + k
				}
				walk(x[k], childPath, depth+1)
			}
		case []any:
			for i, it := range x {
				if len(clues) >= maxClues {
					return
				}
				if i >= 40 {
					break
				}
				walk(it, path, depth+1)
			}
		case string:
			val := strings.TrimSpace(x)
			if val == "" {
				return
			}
			if path != "" {
				add(path + ": " + val)
			} else {
				add(val)
			}
		case float64, bool:
			if path != "" {
				add(fmt.Sprintf("%s: %v", path, x))
			}
		}
	}
	walk(v, "", 0)
	if len(clues) == 0 {
		clues = append(clues, sanitizeStructureClue(name+"（已生成结构文件，包含敏感锚点字段已省略）", 120))
	}
	return clues
}

func balanceClaimsByWorkAndStance(ctx context.Context, meta storage.MetaStore, claims []storage.ClaimRecord) []storage.ClaimRecord {
	workByBook := map[string]string{}
	if meta != nil {
		if books, err := meta.ListBooks(ctx); err == nil {
			for _, bk := range books {
				if bk.WorkID != "" {
					workByBook[bk.BookID] = "work:" + bk.WorkID
				} else {
					workByBook[bk.BookID] = "book:" + bk.BookID
				}
			}
		}
	}
	type groupKey struct {
		work   string
		stance string
	}
	var order []groupKey
	buckets := map[groupKey][]storage.ClaimRecord{}
	for _, cl := range claims {
		wk := workByBook[cl.BookID]
		if wk == "" {
			wk = "book:" + cl.BookID
		}
		k := groupKey{work: wk, stance: cl.AuthorStance}
		if _, exists := buckets[k]; !exists {
			order = append(order, k)
		}
		buckets[k] = append(buckets[k], cl)
	}
	out := make([]storage.ClaimRecord, 0, len(claims))
	for idx := 0; len(out) < len(claims); idx++ {
		progressed := false
		for _, k := range order {
			list := buckets[k]
			if idx < len(list) {
				out = append(out, list[idx])
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
	return out
}

var (
	reClueBookTitle   = regexp.MustCompile(`《([^《》\n]{2,32})》`)
	reClueOrigTerm    = regexp.MustCompile(`(?:[（(]\s*([A-Za-z\p{Greek}\p{Hebrew}][\p{L}\p{N}\s\-’']{1,30})\s*[)）]|\b([A-Z][a-z]+(?:\s+[A-Z][a-z]+)+)\b)`)
	reWikiAnyAnchorID = regexp.MustCompile(`\{\{quote:(a_[\w-]+)\}\}|\[\^(a_[\w-]+)\]`)
)

func truncateWikiSafely(expanded string, maxRunes int) string {
	runes := []rune(expanded)
	if len(runes) <= maxRunes {
		return expanded
	}
	cut := string(runes[:maxRunes])
	trimAt := len(cut)
	if idx := strings.LastIndex(cut, "[^"); idx >= 0 && !strings.Contains(cut[idx:], "]") {
		trimAt = min(trimAt, idx)
	}
	if idx := strings.LastIndex(cut, "{{quote:"); idx >= 0 && !strings.Contains(cut[idx:], "}}") {
		trimAt = min(trimAt, idx)
	}
	return cut[:trimAt] + "\n...(已截断)"
}

func extractWikiAnyAnchorIDs(md string) []string {
	matches := reWikiAnyAnchorID.FindAllStringSubmatch(md, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		id := m[1]
		if id == "" {
			id = m[2]
		}
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func extractReadOnlyClues(blocks []model.Block, footnotes []model.Block, limit int) []string {
	if limit <= 0 {
		limit = 4
	}
	seen := map[string]bool{}
	var clues []string
	scan := func(srcLabel string, list []model.Block) {
		for _, blk := range list {
			if len(clues) >= limit {
				return
			}
			txt := strings.TrimSpace(blk.RawText)
			if txt == "" {
				continue
			}
			snippet := txt
			if rs := []rune(snippet); len(rs) > 48 {
				snippet = string(rs[:48]) + "…"
			}
			for _, m := range reClueBookTitle.FindAllStringSubmatch(txt, -1) {
				term := strings.TrimSpace(m[1])
				if term != "" && !seen[term] {
					seen[term] = true
					clues = append(clues, fmt.Sprintf("《%s》（%s：%q）", term, srcLabel, snippet))
					if len(clues) >= limit {
						return
					}
				}
			}
			for _, m := range reClueOrigTerm.FindAllStringSubmatch(txt, -1) {
				term := strings.TrimSpace(m[1])
				if term == "" {
					term = strings.TrimSpace(m[2])
				}
				if term != "" && !seen[strings.ToLower(term)] {
					seen[strings.ToLower(term)] = true
					clues = append(clues, fmt.Sprintf("%s（%s：%q）", term, srcLabel, snippet))
					if len(clues) >= limit {
						return
					}
				}
			}
		}
	}
	scan("正文", blocks)
	scan("脚注", footnotes)
	return clues
}
