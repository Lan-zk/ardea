package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/workspace"
	"github.com/Lan-zk/ardea/ui/views"
	v "github.com/vivaui/viva/ui"
)

// --- Inspector: 观点 (claims) ------------------------------------------------

func claimViewItem(r storage.ClaimRecord) views.ClaimItem {
	return views.ClaimItem{
		ClaimID:       r.ClaimID,
		BookID:        r.BookID,
		BookTitle:     r.BookTitle,
		SectionID:     r.SectionID,
		AnchorID:      r.AnchorID,
		Proposer:      r.Proposer,
		Contributor:   r.Contributor,
		AuthorStance:  r.AuthorStance,
		Modality:      r.Modality,
		Proposition:   r.Proposition,
		EvidenceQuote: r.EvidenceQuote,
		DirectMatch:   r.DirectMatch,
	}
}

// sortClaimItems keeps direct-match claims first and preserves source order inside each group.
func sortClaimItems(items []views.ClaimItem) []views.ClaimItem {
	direct := make([]views.ClaimItem, 0, len(items))
	same := make([]views.ClaimItem, 0, len(items))
	for _, it := range items {
		if it.DirectMatch {
			direct = append(direct, it)
		} else {
			same = append(same, it)
		}
	}
	return append(direct, same...)
}

func (a *App) loadConceptClaims(slug string) {
	slug = strings.TrimSpace(slug)
	insp := &a.m.inspector
	if slug == "" || a.svc == nil || a.svc.Meta == nil {
		insp.Claims = nil
		insp.ClaimsForSection = false
		insp.ClaimsContext = ""
		insp.ClaimsShowSameSection = false
		return
	}
	recs, err := a.svc.Meta.ListClaimsByConcept(context.Background(), slug)
	if err != nil {
		insp.Claims = nil
		a.m.status = "加载观点失败：" + err.Error()
		return
	}
	items := make([]views.ClaimItem, 0, len(recs))
	for _, r := range recs {
		items = append(items, claimViewItem(r))
	}
	ctxKey := "concept:" + slug
	if insp.ClaimsContext != ctxKey {
		insp.ClaimsShowSameSection = false
	}
	insp.Claims = sortClaimItems(items)
	insp.ClaimsForSection = false
	insp.ClaimsContext = ctxKey
}

func (a *App) loadSectionClaims(sectionID string) {
	sectionID = strings.TrimSpace(sectionID)
	insp := &a.m.inspector
	if sectionID == "" || a.svc == nil || a.svc.Meta == nil {
		insp.Claims = nil
		insp.ClaimsForSection = true
		insp.ClaimsContext = ""
		insp.ClaimsShowSameSection = false
		return
	}
	recs, err := a.svc.Meta.ListClaimsBySection(context.Background(), sectionID)
	if err != nil {
		insp.Claims = nil
		a.m.status = "加载章节观点失败：" + err.Error()
		return
	}
	items := make([]views.ClaimItem, 0, len(recs))
	for _, r := range recs {
		items = append(items, claimViewItem(r))
	}
	ctxKey := "section:" + sectionID
	if insp.ClaimsContext != ctxKey {
		insp.ClaimsShowSameSection = false
	}
	insp.Claims = sortClaimItems(items)
	insp.ClaimsForSection = true
	insp.ClaimsContext = ctxKey
}

// onInspectorTab refreshes context-sensitive tab data when the user switches tabs.
func (a *App) onInspectorTab(tab string) {
	switch tab {
	case "claims", "stances":
		switch a.m.active {
		case "reader":
			a.loadSectionClaims(a.m.reader.SectionID)
		case "wiki":
			a.loadConceptClaims(a.m.wiki.Slug)
		default:
			a.m.inspector.Claims = nil
			a.m.inspector.ClaimsContext = ""
		}
	case "pinboard":
		a.syncPinboardView()
		a.verifyPinboardStatuses()
	}
}

func (a *App) jumpToClaimSource(item views.ClaimItem) {
	if a.svc == nil || a.svc.Meta == nil {
		return
	}
	ctx := context.Background()
	if strings.TrimSpace(item.AnchorID) != "" {
		if anc, err := a.svc.Meta.GetAnchor(ctx, item.AnchorID); err == nil && anc != nil {
			a.jumpToAnchorInReader(item.AnchorID)
			return
		}
	}
	if strings.TrimSpace(item.BookID) == "" {
		return
	}
	secID := strings.TrimSpace(item.SectionID)
	if secID == "" && strings.TrimSpace(item.AnchorID) != "" {
		if anc, err := a.svc.Meta.GetAnchor(ctx, item.AnchorID); err == nil && anc != nil {
			secID = anc.SectionID
		}
	}
	if secID != "" {
		a.openReaderAt(item.BookID, secID, item.EvidenceQuote, "", true)
		return
	}
	a.loadReaderBookCore(item.BookID, "", item.EvidenceQuote, "", false, false)
	a.setActiveTab("reader")
}

// --- Evidence Pinboard -------------------------------------------------------

func qrefIDFor(bookID, blockID string, start, end int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d", bookID, blockID, start, end)))
	return "qref_" + hex.EncodeToString(sum[:])[:12]
}

// queryRefContext returns up to 40 runes of raw prefix and suffix around the range.
func queryRefContext(raw string, start, end int) (string, string) {
	prefix := ""
	if start > 0 {
		r := []rune(raw[:start])
		if len(r) > 40 {
			r = r[len(r)-40:]
		}
		prefix = string(r)
	}
	suffix := ""
	if end < len(raw) {
		r := []rune(raw[end:])
		if len(r) > 40 {
			r = r[:40]
		}
		suffix = string(r)
	}
	return prefix, suffix
}

func makeQueryRef(bookID, revisionID string, blk model.Block, start, end int, sectionPath []string, pageLabel string) (workspace.QueryRef, bool) {
	if strings.TrimSpace(bookID) == "" || strings.TrimSpace(blk.BlockID) == "" {
		return workspace.QueryRef{}, false
	}
	if start < 0 || end > len(blk.RawText) || start >= end {
		return workspace.QueryRef{}, false
	}
	exact := blk.RawText[start:end]
	if !utf8.ValidString(exact) || strings.TrimSpace(exact) == "" {
		return workspace.QueryRef{}, false
	}
	pre, suf := queryRefContext(blk.RawText, start, end)
	if pageLabel == "" {
		pageLabel = blk.PageLabel
	}
	return workspace.QueryRef{
		QRefID:      qrefIDFor(bookID, blk.BlockID, start, end),
		BookID:      bookID,
		RevisionID:  revisionID,
		BlockID:     blk.BlockID,
		RawStart:    start,
		RawEnd:      end,
		Exact:       exact,
		Prefix:      pre,
		Suffix:      suf,
		SectionPath: append([]string(nil), sectionPath...),
		PageLabel:   pageLabel,
	}, true
}

func (a *App) queryRefForPassage(idx int) (workspace.QueryRef, string, bool) {
	r := &a.m.reader
	if a.svc == nil || a.svc.Meta == nil || idx < 0 || idx >= len(r.PassageBlocks) {
		return workspace.QueryRef{}, "", false
	}
	meta := r.PassageBlocks[idx]
	blocks := meta.Blocks
	if len(blocks) == 0 && strings.TrimSpace(meta.BlockID) != "" {
		blocks = []model.Block{{
			BlockID:    meta.BlockID,
			RawText:    meta.RawText,
			SectionID:  orDefaultStr(meta.SectionID, r.SectionID),
			BookID:     r.BookID,
			RevisionID: r.RevisionID,
			PageLabel:  meta.PageLabel,
			Locations:  append([]model.BlockLocation(nil), meta.Locations...),
		}}
	}
	if len(blocks) == 0 {
		return workspace.QueryRef{}, "", false
	}
	var blk model.Block
	start, end := 0, 0
	quote := ""
	if idx < len(r.Passages) {
		quote = strings.TrimSpace(r.Passages[idx])
	}
	if quote != "" {
		b, s, e, ok := findQuoteRangeInBlocks(blocks, quote)
		if !ok {
			if len(blocks) <= 1 {
				return workspace.QueryRef{}, "", false
			}
			// Continuation groups can span multiple raw blocks; anchor to the primary block verbatim.
			b = blocks[0]
			s, e = 0, len(b.RawText)
		}
		blk, start, end = b, s, e
	} else {
		for _, b := range blocks {
			if strings.TrimSpace(b.RawText) != "" {
				blk, start, end = b, 0, len(b.RawText)
				break
			}
		}
	}
	if blk.BlockID == "" {
		return workspace.QueryRef{}, "", false
	}
	ctx := context.Background()
	rev := strings.TrimSpace(r.RevisionID)
	title := r.BookTitle
	if bk, err := a.svc.Meta.GetBook(ctx, r.BookID); err == nil && bk != nil {
		if rev == "" {
			rev = bk.ActiveRevID
		}
		if strings.TrimSpace(title) == "" {
			title = bk.Title
		}
	}
	secID := blk.SectionID
	if strings.TrimSpace(secID) == "" {
		secID = orDefaultStr(meta.SectionID, r.SectionID)
	}
	var path []string
	if secID != "" {
		if sec, err := a.svc.Meta.GetSection(ctx, secID); err == nil && sec != nil {
			path = append(path, sec.HeadingPath...)
		}
	}
	ref, ok := makeQueryRef(r.BookID, rev, blk, start, end, path, meta.PageLabel)
	return ref, title, ok
}

func (a *App) queryRefFromAnchor(anchorID string) (workspace.QueryRef, string, bool) {
	if a.svc == nil || a.svc.Meta == nil || strings.TrimSpace(anchorID) == "" {
		return workspace.QueryRef{}, "", false
	}
	ctx := context.Background()
	anc, err := a.svc.Meta.GetAnchor(ctx, anchorID)
	if err != nil || anc == nil {
		return workspace.QueryRef{}, "", false
	}
	blk, err := a.svc.Meta.GetBlock(ctx, anc.BlockID)
	if err != nil || blk == nil {
		return workspace.QueryRef{}, "", false
	}
	found, start, end, ok := findQuoteRangeInBlocks([]model.Block{*blk}, anc.Exact)
	if !ok {
		return workspace.QueryRef{}, "", false
	}
	rev := anc.RevisionID
	title := ""
	if bk, err := a.svc.Meta.GetBook(ctx, anc.BookID); err == nil && bk != nil {
		title = bk.Title
		if rev == "" {
			rev = bk.ActiveRevID
		}
	}
	path := anc.SectionPath
	if len(path) == 0 && strings.TrimSpace(anc.SectionID) != "" {
		if sec, err := a.svc.Meta.GetSection(ctx, anc.SectionID); err == nil && sec != nil {
			path = sec.HeadingPath
		}
	}
	ref, ok := makeQueryRef(anc.BookID, rev, found, start, end, path, anc.PageLabel)
	return ref, title, ok
}

func (a *App) queryRefFromSearchHit(hit views.SearchHitItem) (workspace.QueryRef, string, bool) {
	if a.svc == nil || a.svc.Meta == nil {
		return workspace.QueryRef{}, "", false
	}
	if strings.TrimSpace(hit.AnchorID) != "" {
		if ref, title, ok := a.queryRefFromAnchor(hit.AnchorID); ok {
			return ref, title, true
		}
	}
	if strings.TrimSpace(hit.BlockID) == "" {
		return workspace.QueryRef{}, "", false
	}
	ctx := context.Background()
	blk, err := a.svc.Meta.GetBlock(ctx, hit.BlockID)
	if err != nil || blk == nil || strings.TrimSpace(blk.RawText) == "" {
		return workspace.QueryRef{}, "", false
	}
	bookID := orDefaultStr(strings.TrimSpace(hit.BookID), blk.BookID)
	rev := blk.RevisionID
	title := ""
	if bk, err := a.svc.Meta.GetBook(ctx, bookID); err == nil && bk != nil {
		title = bk.Title
		if rev == "" {
			rev = bk.ActiveRevID
		}
	}
	secID := orDefaultStr(strings.TrimSpace(hit.SectionID), blk.SectionID)
	var path []string
	if secID != "" {
		if sec, err := a.svc.Meta.GetSection(ctx, secID); err == nil && sec != nil {
			path = append(path, sec.HeadingPath...)
		}
	}
	ref, ok := makeQueryRef(bookID, rev, *blk, 0, len(blk.RawText), path, blk.PageLabel)
	return ref, title, ok
}

func (a *App) syncPinboardView() {
	a.m.inspector.Pinboard = a.m.pinboard.Items
	a.m.outputs.PinboardCount = len(a.m.pinboard.Items)
	if a.m.inspector.PinboardStatus == nil {
		a.m.inspector.PinboardStatus = map[string]string{}
	}
}

func (a *App) savePinboard() error {
	if a.svc == nil || a.svc.Lib == nil {
		return fmt.Errorf("未打开书库")
	}
	a.m.pinboard.UpdatedAt = views.NowStamp()
	if err := views.SavePinboard(a.svc.Lib.Root, &a.m.pinboard); err != nil {
		a.m.status = "保存证据板失败：" + err.Error()
		a.m.toasts.Show("保存证据板失败", err.Error(), v.ToastError)
		return err
	}
	a.syncPinboardView()
	return nil
}

func (a *App) verifyPinboardStatuses() {
	if a.m.inspector.PinboardStatus == nil {
		a.m.inspector.PinboardStatus = map[string]string{}
	}
	if a.svc == nil || a.svc.Meta == nil {
		return
	}
	ctx := context.Background()
	statuses := make(map[string]string, len(a.m.pinboard.Items))
	for _, it := range a.m.pinboard.Items {
		if strings.TrimSpace(it.ID) == "" {
			continue
		}
		st, _, err := a.svc.VerifyQueryRef(ctx, it.Ref)
		if err != nil {
			st = "orphaned"
		}
		statuses[it.ID] = st
	}
	a.m.inspector.PinboardStatus = statuses
}

func (a *App) verifyPinboardItem(id string) {
	if a.svc == nil || a.svc.Meta == nil {
		return
	}
	if a.m.inspector.PinboardStatus == nil {
		a.m.inspector.PinboardStatus = map[string]string{}
	}
	ctx := context.Background()
	verify := func(it views.PinboardItem) {
		st, _, err := a.svc.VerifyQueryRef(ctx, it.Ref)
		if err != nil {
			st = "orphaned"
		}
		a.m.inspector.PinboardStatus[it.ID] = st
	}
	if strings.TrimSpace(id) == "" {
		for _, it := range a.m.pinboard.Items {
			verify(it)
		}
		a.m.status = fmt.Sprintf("已校验证据板 %d 条证据", len(a.m.pinboard.Items))
		return
	}
	for _, it := range a.m.pinboard.Items {
		if it.ID == id {
			verify(it)
			a.m.status = fmt.Sprintf("证据状态：%s", a.m.inspector.PinboardStatus[id])
			return
		}
	}
}

func (a *App) addPinboardRef(ref workspace.QueryRef, bookTitle string) {
	if a.svc == nil || a.svc.Lib == nil {
		a.m.toasts.Show("无法钉入", "未打开书库", v.ToastError)
		return
	}
	for _, it := range a.m.pinboard.Items {
		if it.Ref.QRefID == ref.QRefID && ref.QRefID != "" {
			a.m.status = "该证据已在证据板中"
			a.m.toasts.Show("已在证据板", views.TruncateLabel(ref.Exact, 28), v.ToastInfo)
			return
		}
	}
	old := a.m.pinboard
	item := views.PinboardItem{
		ID:        workspace.NewID("pin"),
		BookTitle: bookTitle,
		Ref:       ref,
		AddedAt:   views.NowStamp(),
	}
	a.m.pinboard.Items = append(append([]views.PinboardItem(nil), old.Items...), item)
	if err := a.savePinboard(); err != nil {
		a.m.pinboard = old
		a.syncPinboardView()
		return
	}
	a.verifyPinboardStatuses()
	a.m.status = "已钉入证据板：" + views.TruncateLabel(ref.Exact, 24)
	a.m.toasts.Show("已钉入证据板", "", v.ToastSuccess)
}

func (a *App) pinReaderPassage(idx int) {
	ref, title, ok := a.queryRefForPassage(idx)
	if !ok {
		a.m.toasts.Show("无法钉入证据", "当前段落缺少可追溯的原典块", v.ToastError)
		return
	}
	a.addPinboardRef(ref, title)
}

func (a *App) pinWikiCitation(anchorID string) {
	ref, title, ok := a.queryRefFromAnchor(anchorID)
	if !ok {
		a.m.toasts.Show("无法钉入证据", "该引文无法逐字定位到原典块", v.ToastError)
		return
	}
	a.addPinboardRef(ref, title)
}

func (a *App) pinSearchHit(hit views.SearchHitItem) {
	ref, title, ok := a.queryRefFromSearchHit(hit)
	if !ok {
		a.m.toasts.Show("无法钉入证据", "该搜索结果缺少可追溯的原典块", v.ToastError)
		return
	}
	a.addPinboardRef(ref, title)
}

func (a *App) removePinboardItem(id string) {
	old := a.m.pinboard
	next := make([]views.PinboardItem, 0, len(old.Items))
	for _, it := range old.Items {
		if it.ID != id {
			next = append(next, it)
		}
	}
	if len(next) == len(old.Items) {
		return
	}
	a.m.pinboard.Items = next
	if err := a.savePinboard(); err != nil {
		a.m.pinboard = old
		a.syncPinboardView()
		return
	}
	if a.m.inspector.PinboardStatus != nil {
		delete(a.m.inspector.PinboardStatus, id)
	}
}

func (a *App) movePinboardItem(id string, delta int) {
	items := a.m.pinboard.Items
	idx := -1
	for i, it := range items {
		if it.ID == id {
			idx = i
			break
		}
	}
	target := idx + delta
	if idx < 0 || target < 0 || target >= len(items) {
		return
	}
	old := a.m.pinboard
	next := append([]views.PinboardItem(nil), items...)
	next[idx], next[target] = next[target], next[idx]
	a.m.pinboard.Items = next
	if err := a.savePinboard(); err != nil {
		a.m.pinboard = old
		a.syncPinboardView()
	}
}

func (a *App) editPinboardNote(id, note string) {
	for i := range a.m.pinboard.Items {
		if a.m.pinboard.Items[i].ID != id {
			continue
		}
		if a.m.pinboard.Items[i].Note == note {
			return
		}
		old := a.m.pinboard
		next := append([]views.PinboardItem(nil), old.Items...)
		next[i].Note = note
		a.m.pinboard.Items = next
		if err := a.savePinboard(); err != nil {
			a.m.pinboard = old
			a.syncPinboardView()
		}
		return
	}
}

func (a *App) askPinboard() {
	if len(a.m.pinboard.Items) == 0 {
		a.m.toasts.Show("证据板为空", "请先钉入至少一条证据", v.ToastInfo)
		return
	}
	refs := make([]workspace.QueryRef, 0, len(a.m.pinboard.Items))
	for _, it := range a.m.pinboard.Items {
		refs = append(refs, it.Ref)
	}
	if !a.startNewThread() {
		return
	}
	a.m.inspector.Open = false
	a.m.thread.SelectedEvidence = refs
	a.m.thread.Preflight = nil
	a.persistCurrentThreadContext()
	a.m.status = fmt.Sprintf("已载入证据板 %d 条证据，仅基于所选证据提问", len(refs))
}

func (a *App) clearPinboard() {
	if len(a.m.pinboard.Items) == 0 {
		return
	}
	old := a.m.pinboard
	a.m.pinboard.Items = nil
	if err := a.savePinboard(); err != nil {
		a.m.pinboard = old
		a.syncPinboardView()
		return
	}
	a.m.inspector.PinboardStatus = map[string]string{}
	a.m.status = "已清空证据板"
	a.m.toasts.Show("已清空证据板", "", v.ToastInfo)
}

func (a *App) askAboutPassage(idx int) {
	ref, title, ok := a.queryRefForPassage(idx)
	if !ok {
		a.m.toasts.Show("无法继续提问", "当前段落缺少可追溯的原典块", v.ToastError)
		return
	}
	if !a.startNewThread() {
		return
	}
	a.m.thread.SelectedEvidence = []workspace.QueryRef{ref}
	a.m.thread.Preflight = nil
	a.m.status = fmt.Sprintf("已载入选中段落作为限定证据：%s", views.TruncateLabel(title, 24))
}

// openQueryRef verifies a QueryRef and jumps to the original Reader block.
func (a *App) openQueryRef(ref workspace.QueryRef) {
	if a.svc == nil || a.svc.Meta == nil {
		return
	}
	ctx := context.Background()
	status, title, err := a.svc.VerifyQueryRef(ctx, ref)
	if err != nil {
		status = "orphaned"
	}
	if a.m.thread.QueryRefStatus == nil {
		a.m.thread.QueryRefStatus = map[string]string{}
	}
	if strings.TrimSpace(ref.QRefID) != "" {
		a.m.thread.QueryRefStatus[ref.QRefID] = status
	}
	if a.m.inspector.PinboardStatus == nil {
		a.m.inspector.PinboardStatus = map[string]string{}
	}
	for _, it := range a.m.pinboard.Items {
		if ref.QRefID != "" && it.Ref.QRefID == ref.QRefID {
			a.m.inspector.PinboardStatus[it.ID] = status
		}
	}
	secID := ""
	if strings.TrimSpace(ref.BlockID) != "" {
		if blk, bErr := a.svc.Meta.GetBlock(ctx, ref.BlockID); bErr == nil && blk != nil {
			secID = blk.SectionID
		}
	}
	if strings.TrimSpace(ref.BookID) != "" && status != "source_removed" {
		a.openReaderAt(ref.BookID, secID, ref.Exact, ref.BlockID, true)
	}
	label := orDefaultStr(strings.TrimSpace(ref.QRefID), "QueryRef")
	a.m.status = fmt.Sprintf("引文 %s 状态：%s", label, status)
	detail := views.TruncateLabel(ref.Exact, 32)
	if strings.TrimSpace(title) != "" {
		detail = views.TruncateLabel(title, 18) + " · " + detail
	}
	toastType := v.ToastSuccess
	if strings.ToLower(strings.TrimSpace(status)) != "active" {
		toastType = v.ToastWarning
	}
	a.m.toasts.Show("引文状态："+status, detail, toastType)
}

// --- Thread: scope picker, evidence mode, preflight --------------------------

func appendUniqueStrings(base []string, extra ...string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, s := range base {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, s := range extra {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// effectiveThreadScope combines the Thread multi-select picker, saved shelves,
// and the library Focus Scope.
func (a *App) effectiveThreadScope() model.Scope {
	scope := model.NormalizeScope(a.m.thread.Scope)
	for _, sid := range a.m.thread.ScopeShelfIDs {
		for _, sh := range a.m.library.Shelves {
			if sh.ID != sid {
				continue
			}
			s := model.NormalizeScope(sh.Scope)
			scope.BookIDs = appendUniqueStrings(scope.BookIDs, s.BookIDs...)
			scope.TagsAll = appendUniqueStrings(scope.TagsAll, s.TagsAll...)
			scope.TagsAny = appendUniqueStrings(scope.TagsAny, s.TagsAny...)
			scope.ExcludeTags = appendUniqueStrings(scope.ExcludeTags, s.ExcludeTags...)
			scope.Profiles = appendUniqueStrings(scope.Profiles, s.Profiles...)
		}
	}
	if fs := model.NormalizeScope(a.m.FocusScope); !fs.IsEmpty() {
		scope.BookIDs = appendUniqueStrings(scope.BookIDs, fs.BookIDs...)
		scope.TagsAll = appendUniqueStrings(scope.TagsAll, fs.TagsAll...)
		scope.TagsAny = appendUniqueStrings(scope.TagsAny, fs.TagsAny...)
		scope.ExcludeTags = appendUniqueStrings(scope.ExcludeTags, fs.ExcludeTags...)
		scope.Profiles = appendUniqueStrings(scope.Profiles, fs.Profiles...)
	}
	return model.NormalizeScope(scope)
}

func (a *App) threadQueryScope(bookIDs []string) (model.Scope, string, []string) {
	scope := a.effectiveThreadScope()
	allBookIDs := append([]string(nil), scope.BookIDs...)
	allBookIDs = appendUniqueStrings(allBookIDs, bookIDs...)
	resolved := make([]string, 0, len(allBookIDs))
	if !scope.IsEmpty() && a.svc != nil {
		if ids, err := a.svc.ResolveScope(context.Background(), scope); err == nil {
			resolved = appendUniqueStrings(resolved, ids...)
		}
		if len(allBookIDs) > 0 {
			allowed := make(map[string]bool, len(resolved))
			for _, id := range resolved {
				allowed[id] = true
			}
			filtered := make([]string, 0, len(allBookIDs))
			for _, id := range allBookIDs {
				if allowed[id] {
					filtered = append(filtered, id)
				}
			}
			resolved = filtered
		}
	} else {
		resolved = appendUniqueStrings(resolved, allBookIDs...)
	}
	sort.Strings(resolved)
	summary := formatThreadScopeSummary(scope, allBookIDs, a.m.library.Books)
	if summary == "" {
		summary = "全部书目"
	}
	return scope, summary, resolved
}

func formatThreadScopeSummary(scope model.Scope, bookIDs []string, cards []views.BookCard) string {
	s := model.NormalizeScope(scope)
	ids := appendUniqueStrings(nil, s.BookIDs...)
	ids = appendUniqueStrings(ids, bookIDs...)
	sort.Strings(ids)
	var parts []string
	if len(ids) > 0 {
		titleByID := make(map[string]string, len(cards))
		for _, c := range cards {
			titleByID[c.ID] = c.Title
		}
		titles := make([]string, 0, len(ids))
		for _, id := range ids {
			t := strings.TrimSpace(titleByID[id])
			if t == "" {
				t = id
			}
			titles = append(titles, views.TruncateLabel(t, 18))
		}
		parts = append(parts, "书籍: "+strings.Join(titles, "、"))
	}
	if len(s.TagsAll) > 0 {
		parts = append(parts, "标签(全): "+strings.Join(s.TagsAll, "、"))
	}
	if len(s.TagsAny) > 0 {
		parts = append(parts, "标签: "+strings.Join(s.TagsAny, "、"))
	}
	if len(s.ExcludeTags) > 0 {
		parts = append(parts, "排除: "+strings.Join(s.ExcludeTags, "、"))
	}
	if len(s.Profiles) > 0 {
		labels := make([]string, 0, len(s.Profiles))
		for _, p := range s.Profiles {
			labels = append(labels, humanProfileName(p))
		}
		parts = append(parts, "体裁: "+strings.Join(labels, "、"))
	}
	return strings.Join(parts, " · ")
}

func humanProfileName(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case model.ProfileAcademic:
		return "学术专论"
	case model.ProfileFiction:
		return "文学虚构"
	case model.ProfileReference:
		return "工具参考书"
	case model.ProfilePrimarySource:
		return "原典史料"
	default:
		return "非虚构论著"
	}
}

func (a *App) runThreadPreflight() {
	if a.svc == nil || a.svc.Meta == nil {
		a.m.thread.Preflight = nil
		return
	}
	q := strings.TrimSpace(a.m.thread.Input)
	if q == "" {
		a.m.thread.Preflight = nil
		a.m.status = "请输入问题后再运行范围预检"
		return
	}
	scope := a.effectiveThreadScope()
	if bid := strings.TrimSpace(a.m.thread.SelectedBookID); bid != "" {
		scope.BookIDs = appendUniqueStrings(scope.BookIDs, bid)
		scope = model.NormalizeScope(scope)
	}
	res, err := a.svc.PreflightQuery(context.Background(), scope, q)
	if err != nil {
		a.m.status = "范围预检失败：" + err.Error()
		a.m.toasts.Show("范围预检失败", err.Error(), v.ToastError)
		return
	}
	pf := &views.PreflightInfo{}
	if res != nil {
		pf.TotalHits = res.TotalHits
		pf.TagCounts = res.TagCounts
		pf.CrossDomainWarning = res.CrossDomainWarning
		pf.OutOfScopeCount = res.OutOfScopeCount
	}
	a.m.thread.Preflight = pf
	a.m.status = fmt.Sprintf("范围预检完成：命中 %d 条（范围外 %d 条）", pf.TotalHits, pf.OutOfScopeCount)
}

func (a *App) clearThreadEvidence() {
	a.m.thread.SelectedEvidence = nil
	a.m.status = "已清除证据限定，恢复全库检索问答"
}

// --- Health: unmatched works -------------------------------------------------

func (a *App) refreshUnmatchedWorks(ctx context.Context) {
	if a.svc == nil || a.svc.Meta == nil {
		a.m.health.UnmatchedWorks = nil
		return
	}
	rows, err := a.svc.Meta.ListUnmatchedWorkMentions(ctx, 20)
	if err != nil {
		a.m.health.UnmatchedWorks = nil
		return
	}
	items := make([]views.UnmatchedWorkItem, 0, len(rows))
	for _, r := range rows {
		items = append(items, views.UnmatchedWorkItem{
			Surface:      r.Surface,
			BookCount:    r.BookCount,
			MentionCount: r.MentionCount,
			SampleBooks:  append([]string(nil), r.SampleBooks...),
		})
	}
	a.m.health.UnmatchedWorks = items
}
