package pipeline

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
)

type readingCellKey struct {
	Row string
	Col string
}

var allReadingLenses = []model.ReadingLens{
	model.LensExpository, model.LensPractical, model.LensFiction,
	model.LensHistory, model.LensAnthology, model.LensReference,
}

// readingLayoutOverlay is an optional presentation-only overlay. It may
// reorder or hide rows/columns/nodes for display, and must never feed back
// into fact tables, evidence bindings or status.
type readingLayoutOverlay struct {
	BookID        string   `json:"book_id,omitempty"`
	RowOrder      []string `json:"row_order,omitempty"`
	ColumnOrder   []string `json:"column_order,omitempty"`
	HiddenRows    []string `json:"hidden_rows,omitempty"`
	HiddenColumns []string `json:"hidden_columns,omitempty"`
	NodeOrder     []string `json:"node_order,omitempty"`
	HiddenNodes   []string `json:"hidden_nodes,omitempty"`
}

func loadReadingLayoutOverlay(lib *library.Library, bookID string) readingLayoutOverlay {
	var overlay readingLayoutOverlay
	if lib == nil {
		return overlay
	}
	for _, rel := range []string{filepath.Join("curation", "reading_layout.json"), filepath.Join("workspace", "reading_layout.json")} {
		var candidate readingLayoutOverlay
		if err := readJSONFile(filepath.Join(lib.Root, rel), &candidate); err != nil {
			continue
		}
		if candidate.BookID != "" && candidate.BookID != bookID {
			continue
		}
		if len(candidate.RowOrder) > 0 {
			overlay.RowOrder = candidate.RowOrder
		}
		if len(candidate.ColumnOrder) > 0 {
			overlay.ColumnOrder = candidate.ColumnOrder
		}
		if len(candidate.HiddenRows) > 0 {
			overlay.HiddenRows = candidate.HiddenRows
		}
		if len(candidate.HiddenColumns) > 0 {
			overlay.HiddenColumns = candidate.HiddenColumns
		}
		if len(candidate.NodeOrder) > 0 {
			overlay.NodeOrder = candidate.NodeOrder
		}
		if len(candidate.HiddenNodes) > 0 {
			overlay.HiddenNodes = candidate.HiddenNodes
		}
	}
	return overlay
}

func reorderByOverlay(keys, preferred []string) []string {
	if len(preferred) == 0 || len(keys) == 0 {
		return keys
	}
	present := map[string]bool{}
	for _, k := range keys {
		present[k] = true
	}
	var out []string
	used := map[string]bool{}
	for _, k := range preferred {
		if present[k] && !used[k] {
			out = append(out, k)
			used[k] = true
		}
	}
	for _, k := range keys {
		if !used[k] {
			out = append(out, k)
		}
	}
	return out
}

func filterHidden(keys, hidden []string) []string {
	if len(hidden) == 0 {
		return keys
	}
	hide := map[string]bool{}
	for _, k := range hidden {
		hide[k] = true
	}
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		if !hide[k] {
			out = append(out, k)
		}
	}
	return out
}

type lensAxisSpec struct {
	Columns    []string
	ColumnDesc map[string]string
}

func axesForLens(lens model.ReadingLens) lensAxisSpec {
	switch lens {
	case model.LensExpository:
		return lensAxisSpec{Columns: []string{"claim", "condition", "counterargument"}, ColumnDesc: map[string]string{
			"claim": "主张", "condition": "条件/限定", "counterargument": "反论",
		}}
	case model.LensPractical:
		return lensAxisSpec{Columns: []string{"prerequisite", "steps", "pitfall"}, ColumnDesc: map[string]string{
			"prerequisite": "前提/前置条件", "steps": "步骤", "pitfall": "陷阱/失败模式",
		}}
	case model.LensFiction:
		return lensAxisSpec{Columns: nil, ColumnDesc: map[string]string{}}
	case model.LensHistory:
		return lensAxisSpec{Columns: []string{"source", "time", "interpretation"}, ColumnDesc: map[string]string{
			"source": "史料/出处", "time": "时间", "interpretation": "解释/论点",
		}}
	case model.LensAnthology:
		return lensAxisSpec{Columns: []string{"motif", "voice"}, ColumnDesc: map[string]string{
			"motif": "母题", "voice": "声音/叙事者",
		}}
	case model.LensReference:
		return lensAxisSpec{Columns: []string{"parameter", "version", "exception"}, ColumnDesc: map[string]string{
			"parameter": "参数/条目", "version": "版本", "exception": "例外",
		}}
	default:
		return lensAxisSpec{Columns: []string{"statement", "qualification", "context"}, ColumnDesc: map[string]string{
			"statement": "陈述", "qualification": "限定", "context": "语境",
		}}
	}
}

// isHeadingOnlySection reports whether a section has no meaningful body text
// beyond its heading (fewer than 40 non-heading runes).
func isHeadingOnlySection(doc *model.CanonicalDocument, sec model.Section) bool {
	if doc == nil {
		return false
	}
	body, footnotes := sectionBlocks(doc, sec.SectionID)
	total := 0
	for _, blocks := range [][]model.Block{body, footnotes} {
		for _, blk := range blocks {
			if blk.Kind == model.BlockHeading {
				continue
			}
			total += utf8.RuneCountInString(blk.RawText)
			if total >= 40 {
				return false
			}
		}
	}
	return total < 40
}

func isBoilerplateReadingUnit(ru readingUnit) bool {
	for _, text := range []string{ru.Unit.Statement, ru.Quote} {
		if strings.Contains(text, "仅含标题") || strings.Contains(text, "尚无正文论述") {
			return true
		}
	}
	return false
}

func isUnitKindPrefixTag(tag string) bool {
	t := strings.ToLower(strings.TrimSpace(tag))
	if t == "" || utf8.RuneCountInString(t) > 24 || strings.ContainsAny(t, " \t\r\n") {
		return false
	}
	if model.ValidUnitKind(t) {
		return true
	}
	hasLetter := false
	for _, r := range t {
		if unicode.IsLetter(r) {
			hasLetter = true
			continue
		}
		if r != '_' && r != '-' {
			return false
		}
	}
	return hasLetter
}

func stripUnitKindPrefix(s string) string {
	s = strings.TrimSpace(s)
	for strings.HasPrefix(s, "[") {
		end := strings.Index(s, "]")
		if end <= 1 || end > 32 {
			break
		}
		if !isUnitKindPrefixTag(s[1:end]) {
			break
		}
		s = strings.TrimSpace(s[end+1:])
	}
	return s
}

func readingUnitSignalRank(ru readingUnit) int {
	rank := 30
	switch strings.ToLower(strings.TrimSpace(ru.Unit.EpistemicStatus)) {
	case "fact_grounded":
		rank = 0
	case "hypothesis":
		rank = 10
	case "contested":
		rank = 20
	}
	if strings.TrimSpace(ru.Unit.Statement) == "" {
		rank += 3
	}
	if len(unitAnchorIDs(ru)) == 0 {
		rank += 5
	}
	return rank
}

func conciseUnitText(ru readingUnit, lens model.ReadingLens) string {
	if lens == model.LensFiction {
		return matrixCellText(ru, lens)
	}
	statement := stripUnitKindPrefix(ru.Unit.Statement)
	if statement == "" {
		statement = stripUnitKindPrefix(ru.Quote)
	}
	return statement
}

func conciseCellBody(us []readingUnit, lensOf func(readingUnit) model.ReadingLens) (string, string) {
	if len(us) == 0 {
		return "", ""
	}
	ordered := append([]readingUnit(nil), us...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return readingUnitSignalRank(ordered[i]) < readingUnitSignalRank(ordered[j])
	})
	limit := 2
	if len(ordered) < limit {
		limit = len(ordered)
	}
	parts := make([]string, 0, limit)
	for _, ru := range ordered[:limit] {
		if text := strings.TrimSpace(conciseUnitText(ru, lensOf(ru))); text != "" {
			parts = append(parts, text)
		}
	}
	suffix := ""
	if len(us) > 2 {
		suffix = fmt.Sprintf("（共 %d 条依据）", len(us))
	}
	return strings.Join(parts, "；"), suffix
}

const readingCellTextLimit = 220

func conciseCellText(us []readingUnit, lensOf func(readingUnit) model.ReadingLens) string {
	body, suffix := conciseCellBody(us, lensOf)
	budget := readingCellTextLimit - utf8.RuneCountInString(suffix)
	if budget < 1 {
		budget = 1
	}
	return clipRunes(body, budget) + suffix
}

func conciseCellTitle(label string, us []readingUnit, lensOf func(readingUnit) model.ReadingLens) string {
	body, suffix := conciseCellBody(us, lensOf)
	prefix := label + ": "
	budget := readingCellTextLimit - utf8.RuneCountInString(prefix) - utf8.RuneCountInString(suffix)
	if budget < 1 {
		budget = 1
	}
	return clipRunes(prefix+body, readingCellTextLimit-utf8.RuneCountInString(suffix)) + suffix
}

// structuralGroupStatus aggregates child badges without fabricating review
// failures: a group is verified when any child is verified; otherwise review.
func structuralGroupStatus(doc *model.CanonicalDocument, childDisplays []model.ReaderDisplayBadge) (model.FiveDimStatus, model.ScopeDisplayContext, model.ReaderDisplayBadge) {
	revisionID := ""
	if doc != nil {
		revisionID = doc.Revision.RevisionID
	}
	verified := false
	for _, d := range childDisplays {
		if d.Group == "verified_evidence" {
			verified = true
			break
		}
	}
	status := model.FiveDimStatus{
		Support:       model.SupportAndAttributionStatus{LogicMode: "all"},
		Coverage:      model.CoverageAndChannelStatus{Parsed: true, LexicalIndexed: true, VectorIndexed: true, Interpreted: true, Citable: verified},
		Applicability: model.ApplicabilityAndComparabilityStatus{State: "applicable"},
	}
	if verified {
		status.Anchor = model.AnchorActive
		status.Support.Status = "supported"
	} else {
		status.Anchor = model.AnchorNeedsReview
		status.Support.Status = "partial"
	}
	ctx := model.ScopeDisplayContext{RevisionID: revisionID}
	return status, ctx, synthesizeDisplay(status, ctx)
}

func sectionByIDMap(doc *model.CanonicalDocument) map[string]model.Section {
	out := map[string]model.Section{}
	if doc == nil {
		return out
	}
	for _, sec := range doc.Sections {
		out[sec.SectionID] = sec
	}
	return out
}

func firstUnitSectionOrder(order map[string]int, units []readingUnit) int {
	best := 1 << 30
	for _, ru := range units {
		if o, ok := order[ru.Unit.SectionID]; ok && o < best {
			best = o
		}
	}
	if best == 1<<30 {
		return 0
	}
	return best
}

func bigramOverlapScore(query, text string) int {
	q := []rune(strings.ToLower(query))
	t := []rune(strings.ToLower(text))
	if len(q) == 0 || len(t) == 0 {
		return 0
	}
	if len(q) < 2 {
		return strings.Count(text, query)
	}
	tSeen := map[string]bool{}
	for i := 0; i+1 < len(t); i++ {
		tSeen[string(t[i:i+2])] = true
	}
	score := 0
	for i := 0; i+1 < len(q); i++ {
		if tSeen[string(q[i:i+2])] {
			score++
		}
	}
	return score
}

func assignMatrixCellKey(ru readingUnit, lens model.ReadingLens, sec model.Section, xray *model.BookXRay, sectionOrder int) (rowKey, colKey string) {
	u := ru.Unit
	text := u.Statement + " " + ru.Quote + " " + u.Scope
	switch lens {
	case model.LensExpository:
		if xray != nil && len(xray.Questions) > 0 {
			bestIdx := 0
			bestScore := -1
			for i, q := range xray.Questions {
				score := bigramOverlapScore(q, text)
				if score > bestScore {
					bestScore = score
					bestIdx = i
				}
			}
			rowKey = strings.TrimSpace(xray.Questions[bestIdx])
		}
		if rowKey == "" {
			rowKey = strings.TrimSpace(u.Scope)
		}
		if rowKey == "" {
			rowKey = strings.TrimSpace(sec.Title)
		}
		if rowKey == "" {
			rowKey = "general"
		}
		switch {
		case u.Kind == "counterargument":
			colKey = "counterargument"
		case u.Kind == "qualification" || len(u.Qualifiers) > 0 || containsAnyMarker(text, []string{"however", "unless", "except", "但是", "然而", "除非", "例外", "仅", "只"}):
			colKey = "condition"
		default:
			colKey = "claim"
		}
	case model.LensPractical:
		rowKey = strings.TrimSpace(u.Scope)
		if rowKey == "" {
			rowKey = strings.TrimSpace(sec.Title)
		}
		if rowKey == "" {
			rowKey = "general"
		}
		switch {
		case u.Kind == "qualification" || u.Kind == "counterargument" || containsAnyMarker(text, []string{"pitfall", "fail", "mistake", "warning", "error", "陷阱", "失败", "注意", "错误"}):
			colKey = "pitfall"
		case u.Kind == "definition" || u.Kind == "rule" || u.Kind == "premise" || containsAnyMarker(text, []string{"prerequisite", "require", "prepare", "前提", "准备", "必须"}):
			colKey = "prerequisite"
		default:
			colKey = "steps"
		}
	case model.LensFiction:
		switch {
		case strings.TrimSpace(u.Voice.Character) != "":
			rowKey = strings.TrimSpace(u.Voice.Character)
		case strings.TrimSpace(u.Voice.QuotedSpeaker) != "":
			rowKey = strings.TrimSpace(u.Voice.QuotedSpeaker)
		case u.Kind == "character_state" && strings.TrimSpace(u.Scope) != "":
			rowKey = strings.TrimSpace(u.Scope)
		default:
			rowKey = "narrator"
		}
		colKey = strings.TrimSpace(sec.Title)
		if colKey == "" {
			colKey = fmt.Sprintf("scene-%d", sec.Seq)
		}
	case model.LensHistory:
		rowKey = strings.TrimSpace(u.Scope)
		if rowKey == "" {
			rowKey = strings.TrimSpace(sec.Title)
		}
		if rowKey == "" {
			rowKey = "general"
		}
		switch {
		case u.StoryTimeOrder != 0 || containsAnyMarker(text, []string{"year", "century", "timeline", "年", "世纪", "时期", "朝代"}):
			colKey = "time"
		case strings.TrimSpace(u.Voice.Contributor) != "" || strings.TrimSpace(u.Voice.Narrator) != "" || u.Kind == "evidence" || u.Kind == "motif":
			colKey = "source"
		default:
			colKey = "interpretation"
		}
	case model.LensAnthology:
		rowKey = essayKeyForSection(sec)
		if rowKey == "" {
			rowKey = fmt.Sprintf("essay-%d", sectionOrder)
		}
		switch {
		case u.Kind == "motif" || strings.Contains(strings.ToLower(u.Kind), "motif"):
			colKey = "motif"
		case strings.TrimSpace(u.Voice.Contributor) != "" || strings.TrimSpace(u.Voice.Narrator) != "" || strings.TrimSpace(u.Voice.ContributorRole) != "" || u.Kind == "character_state":
			colKey = "voice"
		default:
			colKey = "motif"
		}
	case model.LensReference:
		rowKey = strings.TrimSpace(u.Scope)
		if rowKey == "" || (u.Kind != "definition" && u.Kind != "entry_spec" && u.Kind != "rule") {
			if strings.TrimSpace(sec.Title) != "" {
				rowKey = strings.TrimSpace(sec.Title)
			}
		}
		if rowKey == "" {
			rowKey = "general"
		}
		switch {
		case u.Kind == "qualification" || containsAnyMarker(text, []string{"except", "unless", "not applicable", "例外", "不适用", "除"}):
			colKey = "exception"
		case containsAnyMarker(text, []string{"version", "edition", "deprecated", "版本", "修订", "旧版"}):
			colKey = "version"
		default:
			colKey = "parameter"
		}
	default:
		rowKey = strings.TrimSpace(sec.Title)
		if rowKey == "" {
			rowKey = strings.TrimSpace(u.Scope)
		}
		if rowKey == "" {
			rowKey = "general"
		}
		switch {
		case u.Kind == "qualification" || len(u.Qualifiers) > 0:
			colKey = "qualification"
		case u.Kind == "claim" || u.Kind == "premise" || u.Kind == "evidence" || u.Kind == "counterargument":
			colKey = "statement"
		default:
			colKey = "context"
		}
	}
	return rowKey, colKey
}

func matrixCellText(ru readingUnit, lens model.ReadingLens) string {
	u := ru.Unit
	statement := clipRunes(strings.TrimSpace(u.Statement), 300)
	switch lens {
	case model.LensFiction:
		knowledge := u.Kind == "character_state" || containsAnyMarker(statement, []string{"knows", "thinks", "believes", "fears", "remembers", "知道", "认为", "相信", "记得", "担心", "以为"})
		if knowledge && strings.TrimSpace(u.Voice.Character) != "" {
			return "角色所知（" + u.Voice.Character + "）：" + statement
		}
		if u.Kind == "event" || u.Kind == "motif" || strings.TrimSpace(u.Voice.Narrator) != "" || u.Voice.AuthorStance == model.StanceNotApplicable {
			return "实际事件：" + statement
		}
		return "角色所知：" + statement
	default:
		kind := u.Kind
		if kind == "" {
			kind = "note"
		}
		return "[" + kind + "] " + statement
	}
}

func unitAnchorIDs(ru readingUnit) []string {
	set := map[string]bool{}
	for _, b := range ru.Unit.Evidence {
		if b.AnchorID != "" {
			set[b.AnchorID] = true
		}
	}
	return sortedMapKeys(set)
}

func unitStatusForDisplay(doc *model.CanonicalDocument, units []readingUnit) (model.FiveDimStatus, model.ScopeDisplayContext) {
	status := model.FiveDimStatus{}
	status.Coverage = model.CoverageAndChannelStatus{
		Parsed: true, LexicalIndexed: true, VectorIndexed: true, Interpreted: true,
		Citable: len(units) > 0,
	}
	status.Applicability = model.ApplicabilityAndComparabilityStatus{State: "applicable"}
	status.Support = model.SupportAndAttributionStatus{Status: "supported", LogicMode: "all"}
	status.Anchor = model.AnchorActive
	status.Publication = model.PublicationStatus{Published: false}
	scopeCtx := model.ScopeDisplayContext{RevisionID: doc.Revision.RevisionID}
	if len(units) == 0 {
		status.Anchor = model.AnchorNeedsReview
		status.Support.Status = "missing"
		status.Coverage.Interpreted = true
		status.Coverage.Citable = false
	}
	for _, ru := range units {
		hasAnchor := false
		for _, b := range ru.Unit.Evidence {
			if b.AnchorID != "" {
				hasAnchor = true
				break
			}
		}
		if !hasAnchor {
			status.Anchor = model.AnchorNeedsReview
			status.Coverage.Citable = false
			status.Support.Status = "missing"
		}
		if scopeCtx.Scope == "" && ru.Unit.Scope != "" {
			scopeCtx.Scope = ru.Unit.Scope
		}
	}
	if doc != nil {
		var uncovered []string
		for _, cov := range doc.Coverage {
			if cov.BlockID == "" || cov.Disposition == "" {
				continue
			}
			if cov.Disposition == "parse_anomaly" {
				uncovered = append(uncovered, firstNonEmpty(cov.Reason, cov.BlockID))
			}
		}
		if len(uncovered) > 0 {
			sort.Strings(uncovered)
			scopeCtx.UncoveredItems = sortedUnique(uncovered)
		}
	}
	if len(units) > 0 && status.Support.Status == "supported" && status.Anchor == model.AnchorActive {
		status.Support.Status = "supported"
	} else if len(units) > 0 && status.Support.Status == "supported" {
		status.Support.Status = "partial"
	}
	return status, scopeCtx
}

func synthesizeDisplay(status model.FiveDimStatus, scopeCtx model.ScopeDisplayContext) model.ReaderDisplayBadge {
	return model.SynthesizeReaderDisplay(status, scopeCtx)
}

func recordIndexByKey(rows []string) map[string]int {
	out := make(map[string]int, len(rows))
	for i, r := range rows {
		out[r] = i
	}
	return out
}

func unionAnchorIDs(units []readingUnit) []string {
	set := map[string]bool{}
	for _, ru := range units {
		for _, id := range unitAnchorIDs(ru) {
			set[id] = true
		}
	}
	return sortedMapKeys(set)
}

func unitIDsOf(units []readingUnit) []string {
	set := map[string]bool{}
	for _, ru := range units {
		if ru.Unit.ID != "" {
			set[ru.Unit.ID] = true
		}
	}
	return sortedMapKeys(set)
}

type mindmapCell struct {
	RowKey   string
	ColKey   string
	Units    []readingUnit
	Section  string
	Text     string
	UnitIDs  []string
	Anchors  []string
	Status   model.FiveDimStatus
	ScopeCtx model.ScopeDisplayContext
	Display  model.ReaderDisplayBadge
}

// projectReadingViews projects the same-revision reading graph into the
// single-book mindmap, 2D matrix and stable page partition manifest.
func (e *Engine) projectReadingViews(doc *model.CanonicalDocument, units []readingUnit, edges []model.EvidenceEdge, xray *model.BookXRay, cls model.BookClassification, lensBySection map[string]model.ReadingLens) (string, string, string, error) {
	if e == nil || e.Lib == nil {
		return "", "", "", errors.New("reading views: missing library")
	}
	if doc == nil {
		return "", "", "", errors.New("reading views: nil document")
	}
	bookID := doc.Book.BookID
	revID := readingRevision(doc)
	dir := readingDir(e.Lib, bookID, revID)
	overlay := loadReadingLayoutOverlay(e.Lib, bookID)
	sectionOrder := map[string]int{}
	sections := sectionByIDMap(doc)
	for i, sec := range doc.Sections {
		sectionOrder[sec.SectionID] = i
	}
	bookLens := bookEffectiveLens(cls, xray)
	if !model.ValidReadingLens(string(bookLens)) {
		for _, l := range lensBySection {
			if model.ValidReadingLens(string(l)) {
				bookLens = l
				break
			}
		}
	}
	lensOf := func(ru readingUnit) model.ReadingLens {
		if l := lensBySection[ru.Unit.SectionID]; model.ValidReadingLens(string(l)) {
			return l
		}
		if model.ValidReadingLens(string(bookLens)) {
			return bookLens
		}
		return ""
	}
	hubSlug := ""
	if info, statErr := os.Stat(filepath.Join(e.Lib.WikiDir(), "sources", bookID+".md")); statErr == nil && !info.IsDir() {
		hubSlug = bookID
	}
	viewUnits := make([]readingUnit, 0, len(units))
	for _, ru := range units {
		if ru.Unit.ID == "" {
			continue
		}
		if sec, ok := sections[ru.Unit.SectionID]; ok && isHeadingOnlySection(doc, sec) {
			continue
		}
		if isBoilerplateReadingUnit(ru) {
			continue
		}
		viewUnits = append(viewUnits, ru)
	}

	// Group units into cells, with dynamic row/column ordering.
	cells := map[readingCellKey][]readingUnit{}
	rowFirstOrder := map[string]int{}
	colFirstOrder := map[string]int{}
	rowsSeen := map[string]bool{}
	colsSeen := map[string]bool{}
	rowLens := map[string]model.ReadingLens{}
	unitCell := map[string]readingCellKey{}
	for _, ru := range viewUnits {
		if ru.Unit.ID == "" {
			continue
		}
		lens := lensOf(ru)
		sec := sections[ru.Unit.SectionID]
		rowKey, colKey := assignMatrixCellKey(ru, lens, sec, xray, sectionOrder[ru.Unit.SectionID])
		key := readingCellKey{Row: rowKey, Col: colKey}
		cells[key] = append(cells[key], ru)
		ord := sectionOrder[ru.Unit.SectionID]
		if !rowsSeen[rowKey] {
			rowsSeen[rowKey] = true
			rowFirstOrder[rowKey] = ord
			rowLens[rowKey] = lens
		}
		if !colsSeen[colKey] {
			colsSeen[colKey] = true
			colFirstOrder[colKey] = ord
		}
		unitCell[ru.Unit.ID] = key
	}

	primaryLens := bookLens
	if !model.ValidReadingLens(string(primaryLens)) {
		primaryLens = ""
	}
	axisSpec := axesForLens(primaryLens)

	// Matrix rows/columns: start from canonical axes, add dynamic values.
	var cols []string
	definiteCols := map[string]bool{}
	for _, c := range axisSpec.Columns {
		cols = append(cols, c)
		definiteCols[c] = true
	}
	var dynamicCols []string
	for c := range colsSeen {
		if !definiteCols[c] {
			dynamicCols = append(dynamicCols, c)
		}
	}
	sort.SliceStable(dynamicCols, func(i, j int) bool {
		if colFirstOrder[dynamicCols[i]] != colFirstOrder[dynamicCols[j]] {
			return colFirstOrder[dynamicCols[i]] < colFirstOrder[dynamicCols[j]]
		}
		return dynamicCols[i] < dynamicCols[j]
	})
	cols = append(cols, dynamicCols...)

	rows := make([]string, 0, len(rowsSeen))
	for r := range rowsSeen {
		rows = append(rows, r)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rowFirstOrder[rows[i]] != rowFirstOrder[rows[j]] {
			return rowFirstOrder[rows[i]] < rowFirstOrder[rows[j]]
		}
		return rows[i] < rows[j]
	})

	// Presentation overlay applies to the view only; keep canonical rows for
	// the stable partition manifest.
	allRows := append([]string{}, rows...)
	rows = filterHidden(reorderByOverlay(rows, overlay.RowOrder), overlay.HiddenRows)
	cols = filterHidden(reorderByOverlay(cols, overlay.ColumnOrder), overlay.HiddenColumns)
	rowVisible := map[string]bool{}
	for _, r := range rows {
		rowVisible[r] = true
	}
	colVisible := map[string]bool{}
	for _, c := range cols {
		colVisible[c] = true
	}

	// Matrix.
	matrix := model.BookMatrix{
		BookID: bookID, RevisionID: revID, Title: doc.Book.Title, Lens: string(primaryLens),
		Rows: append([]string{}, rows...), Columns: append([]string{}, cols...),
	}
	cellDisplays := map[readingCellKey]model.ReaderDisplayBadge{}
	for _, r := range rows {
		for _, c := range cols {
			key := readingCellKey{Row: r, Col: c}
			us := cells[key]
			if len(us) == 0 {
				continue
			}
			status, scopeCtx := unitStatusForDisplay(doc, us)
			display := synthesizeDisplay(status, scopeCtx)
			cellDisplays[key] = display
			matrix.Cells = append(matrix.Cells, model.MatrixCell{
				RowKey: r, ColKey: c, Text: conciseCellText(us, lensOf),
				UnitIDs: unitIDsOf(us), AnchorIDs: unionAnchorIDs(us),
				WikiSlug: hubSlug,
				Status:   status, Display: display, ScopeNote: scopeCtx,
			})
		}
	}
	matrixHash := readingHashJSON(matrix)
	if err := writeJSONAtomic(filepath.Join(dir, "matrix.json"), matrix); err != nil {
		return "", "", "", err
	}

	// Mindmap: root structural group -> row groups -> evidence cells.
	rootID := model.MintPersistentID("mm", bookID, revID, "root", string(primaryLens))
	rootStatus, _, rootDisplay := structuralGroupStatus(doc, nil)
	mindmap := model.BookMindmap{
		BookID: bookID, RevisionID: revID, Title: doc.Book.Title, Lens: string(primaryLens),
	}
	mindmap.Nodes = append(mindmap.Nodes, model.MindmapNode{
		ID: rootID, ParentID: "", Title: fmt.Sprintf("%s（%d 章 / %d 单元 / %d 边）", doc.Book.Title, len(doc.Sections), len(viewUnits), len(edges)),
		NodeKind: "structural_group", Status: rootStatus, Display: rootDisplay,
	})
	rowGroupIDs := map[string]string{}
	var rowGroupDisplays []model.ReaderDisplayBadge
	for _, r := range rows {
		children := make([]mindmapCell, 0)
		for _, c := range cols {
			us := cells[readingCellKey{Row: r, Col: c}]
			if len(us) == 0 {
				continue
			}
			status, scopeCtx := unitStatusForDisplay(doc, us)
			display := synthesizeDisplay(status, scopeCtx)
			children = append(children, mindmapCell{
				RowKey: r, ColKey: c, Units: us, Section: us[0].Unit.SectionID,
				Text: conciseCellText(us, lensOf), UnitIDs: unitIDsOf(us), Anchors: unionAnchorIDs(us),
				Status: status, ScopeCtx: scopeCtx, Display: display,
			})
		}
		if len(children) == 0 {
			continue
		}
		groupID := model.MintPersistentID("mm", bookID, revID, "row", r)
		rowGroupIDs[r] = groupID
		childDisplays := make([]model.ReaderDisplayBadge, 0, len(children))
		for _, ch := range children {
			childDisplays = append(childDisplays, ch.Display)
		}
		groupStatus, _, groupDisplay := structuralGroupStatus(doc, childDisplays)
		rowGroupDisplays = append(rowGroupDisplays, groupDisplay)
		mindmap.Nodes = append(mindmap.Nodes, model.MindmapNode{
			ID: groupID, ParentID: rootID, Title: fmt.Sprintf("%s（%d 个交叉格）", r, len(children)),
			NodeKind: "structural_group", Status: groupStatus, Display: groupDisplay,
			// Structural groups aggregate child stats only; they never carry
			// UnitIDs or AnchorIDs (no fabricated evidence bindings).
		})
		// Preserve column order regardless of overlay hiding when projecting
		// evidence nodes: hidden columns remain accessible in the mindmap.
		orderedChildren := make([]mindmapCell, 0, len(children))
		for _, c := range cols {
			for _, ch := range children {
				if ch.ColKey == c {
					orderedChildren = append(orderedChildren, ch)
				}
			}
		}
		if len(orderedChildren) != len(children) {
			orderedChildren = children
		}
		for _, ch := range orderedChildren {
			leafID := model.MintPersistentID("mm", bookID, revID, "cell", ch.RowKey, ch.ColKey)
			label := axisSpec.ColumnDesc[ch.ColKey]
			if label == "" {
				label = ch.ColKey
			}
			mindmap.Nodes = append(mindmap.Nodes, model.MindmapNode{
				ID: leafID, ParentID: groupID, Title: conciseCellTitle(label, ch.Units, lensOf),
				NodeKind: "evidence_cell", SectionID: ch.Section,
				UnitIDs: ch.UnitIDs, AnchorIDs: ch.Anchors, WikiSlug: hubSlug,
				Status: ch.Status, Display: ch.Display,
			})
		}
	}
	rootStatus, _, rootDisplay = structuralGroupStatus(doc, rowGroupDisplays)
	mindmap.Nodes[0].Status = rootStatus
	mindmap.Nodes[0].Display = rootDisplay

	// Secondary lenses add filter/view groups without duplicating evidence
	// bindings or double-counting the same units.
	seenLens := map[model.ReadingLens]bool{}
	if primaryLens != "" {
		seenLens[primaryLens] = true
	}
	secondary := append([]string{}, cls.SecondaryLenses...)
	if xray != nil {
		secondary = append(secondary, xray.SuggestedSecondaryLenses...)
	}
	var secondaryLensList []model.ReadingLens
	for _, s := range secondary {
		l := model.ReadingLens(s)
		if !model.ValidReadingLens(string(l)) || seenLens[l] {
			continue
		}
		seenLens[l] = true
		secondaryLensList = append(secondaryLensList, l)
	}
	sort.SliceStable(secondaryLensList, func(i, j int) bool { return secondaryLensList[i] < secondaryLensList[j] })
	for _, l := range secondaryLensList {
		viewID := model.MintPersistentID("mm", bookID, revID, "secondary_view", string(l))
		var matched []readingUnit
		for _, ru := range viewUnits {
			if lensOf(ru) == l {
				matched = append(matched, ru)
			}
		}
		var matchedDisplays []model.ReaderDisplayBadge
		for _, ru := range matched {
			if k, ok := unitCell[ru.Unit.ID]; ok {
				if d, ok := cellDisplays[k]; ok {
					matchedDisplays = append(matchedDisplays, d)
				}
			}
		}
		viewStatus, _, viewDisplay := structuralGroupStatus(doc, matchedDisplays)
		mindmap.Nodes = append(mindmap.Nodes, model.MindmapNode{
			ID: viewID, ParentID: rootID,
			Title:    fmt.Sprintf("辅助视角 %s（过滤视图，%d 单元）", l, len(matched)),
			NodeKind: "structural_group", Status: viewStatus, Display: viewDisplay, WikiSlug: "",
		})
		// View leaves list existing cell coordinates as pure presentation
		// filters; no evidence bindings are duplicated here.
		seenCoord := map[readingCellKey]bool{}
		for _, ru := range matched {
			k, ok := unitCell[ru.Unit.ID]
			if !ok || seenCoord[k] {
				continue
			}
			seenCoord[k] = true
			filterID := model.MintPersistentID("mm", bookID, revID, "secondary_filter", string(l), k.Row, k.Col)
			display := cellDisplays[k]
			if display.Group == "" {
				display = viewDisplay
			}
			mindmap.Nodes = append(mindmap.Nodes, model.MindmapNode{
				ID: filterID, ParentID: viewID,
				Title:    fmt.Sprintf("%s × %s（见主视图，不重复计入证据）", k.Row, k.Col),
				NodeKind: "lens_filter", SectionID: ru.Unit.SectionID, WikiSlug: hubSlug,
				Status: viewStatus, Display: display,
			})
		}
	}

	// Edges between evidence cells.
	leafByUnit := map[string]string{}
	for _, ru := range viewUnits {
		if ru.Unit.ID == "" {
			continue
		}
		k, ok := unitCell[ru.Unit.ID]
		if !ok {
			continue
		}
		if !rowVisible[k.Row] || !colVisible[k.Col] {
			continue
		}
		leafByUnit[ru.Unit.ID] = model.MintPersistentID("mm", bookID, revID, "cell", k.Row, k.Col)
	}
	edgeSeen := map[string]bool{}
	var viewEdges []model.MindmapEdge
	for _, ed := range edges {
		from := leafByUnit[ed.FromID]
		to := leafByUnit[ed.ToID]
		if from == "" || to == "" || from == to {
			continue
		}
		id := model.MintPersistentID("me", bookID, revID, ed.ID)
		key := from + "|" + ed.Relation + "|" + to
		if edgeSeen[id] || edgeSeen[key] {
			continue
		}
		edgeSeen[id] = true
		edgeSeen[key] = true
		var anchors []string
		for _, b := range ed.Evidence {
			if b.AnchorID != "" {
				anchors = append(anchors, b.AnchorID)
			}
		}
		sort.Strings(anchors)
		viewEdges = append(viewEdges, model.MindmapEdge{
			ID: id, FromID: from, ToID: to, Relation: ed.Relation, AnchorIDs: sortedUnique(anchors),
		})
	}
	edgePriority := func(rel string) int {
		switch rel {
		case "supersedes":
			return 0
		case "refutes":
			return 1
		case "resolves":
			return 2
		case "qualifies":
			return 3
		case "supports":
			return 4
		default:
			return 5
		}
	}
	sort.SliceStable(viewEdges, func(i, j int) bool {
		pi, pj := edgePriority(viewEdges[i].Relation), edgePriority(viewEdges[j].Relation)
		if pi != pj {
			return pi < pj
		}
		if viewEdges[i].ID != viewEdges[j].ID {
			return viewEdges[i].ID < viewEdges[j].ID
		}
		if viewEdges[i].FromID != viewEdges[j].FromID {
			return viewEdges[i].FromID < viewEdges[j].FromID
		}
		if viewEdges[i].ToID != viewEdges[j].ToID {
			return viewEdges[i].ToID < viewEdges[j].ToID
		}
		return viewEdges[i].Relation < viewEdges[j].Relation
	})
	const maxMindmapEdges = 40
	if len(viewEdges) > maxMindmapEdges {
		viewEdges = viewEdges[:maxMindmapEdges]
	}
	mindmap.Edges = append(mindmap.Edges, viewEdges...)
	mindmapHash := readingHashJSON(mindmap)
	if err := writeJSONAtomic(filepath.Join(dir, "mindmap.json"), mindmap); err != nil {
		return "", "", "", err
	}

	// Stable partition manifest with persistent IDs and monotonic, never
	// reused SubpageNum / _dN slugs.
	partitions, err := e.buildPartitions(doc, allRows, cells, lensOf, unitCell)
	if err != nil {
		return "", "", "", err
	}
	partitionsHash := readingHashJSON(partitions)
	if err := writeJSONAtomic(filepath.Join(dir, "partitions.json"), partitions); err != nil {
		return "", "", "", err
	}
	return mindmapHash, matrixHash, partitionsHash, nil
}

func (e *Engine) buildPartitions(doc *model.CanonicalDocument, rows []string, cells map[readingCellKey][]readingUnit, lensOf func(readingUnit) model.ReadingLens, unitCell map[string]readingCellKey) (*model.PagePartitionManifest, error) {
	bookID := doc.Book.BookID
	revID := readingRevision(doc)
	dir := readingDir(e.Lib, bookID, revID)
	var prior model.PagePartitionManifest
	if err := readJSONFile(filepath.Join(dir, "partitions.json"), &prior); err != nil {
		// If no manifest exists for this revision, look for the most recent
		// previous revision manifest for the same book.
		bookRoot := filepath.Join(e.Lib.Root, "build", "reading", bookID)
		if entries, derr := osReadDirBookRoot(bookRoot); derr == nil {
			for i := len(entries) - 1; i >= 0; i-- {
				if entries[i] == revID {
					continue
				}
				var candidate model.PagePartitionManifest
				if err := readJSONFile(filepath.Join(bookRoot, entries[i], "partitions.json"), &candidate); err == nil && len(candidate.Entries) > 0 {
					prior = candidate
					break
				}
			}
		}
	}
	type partitionDraft struct {
		Title    string
		Sections []string
		Anchors  []string
		Order    int
	}
	var drafts []partitionDraft
	sectionOrder := map[string]int{}
	for i, sec := range doc.Sections {
		sectionOrder[sec.SectionID] = i
	}
	for i, r := range rows {
		byCol := map[string][]readingUnit{}
		for k, us := range cells {
			if k.Row == r {
				byCol[k.Col] = us
			}
		}
		if len(byCol) == 0 {
			continue
		}
		var cols []string
		for c := range byCol {
			cols = append(cols, c)
		}
		sort.Strings(cols)
		var all []readingUnit
		for _, c := range cols {
			all = append(all, byCol[c]...)
		}
		secSet := map[string]bool{}
		for _, ru := range all {
			if ru.Unit.SectionID != "" {
				secSet[ru.Unit.SectionID] = true
			}
		}
		secs := sortedMapKeys(secSet)
		sort.SliceStable(secs, func(a, b int) bool {
			oa, ob := sectionOrder[secs[a]], sectionOrder[secs[b]]
			if oa != ob {
				return oa < ob
			}
			return secs[a] < secs[b]
		})
		drafts = append(drafts, partitionDraft{Title: r, Sections: secs, Anchors: unionAnchorIDs(all), Order: i})
	}
	// Deterministic overlap-based matching, mutual unique best only.
	priorEntries := append([]model.PagePartitionEntry{}, prior.Entries...)
	sort.SliceStable(priorEntries, func(i, j int) bool {
		if priorEntries[i].SubpageNum != priorEntries[j].SubpageNum {
			return priorEntries[i].SubpageNum < priorEntries[j].SubpageNum
		}
		return priorEntries[i].PartitionID < priorEntries[j].PartitionID
	})
	overlap := func(d partitionDraft, p model.PagePartitionEntry) int {
		secs := map[string]bool{}
		for _, s := range p.SectionIDs {
			secs[s] = true
		}
		anchors := map[string]bool{}
		for _, a := range p.AnchorIDs {
			anchors[a] = true
		}
		score := 0
		for _, s := range d.Sections {
			if secs[s] {
				score += 2
			}
		}
		for _, a := range d.Anchors {
			if anchors[a] {
				score++
			}
		}
		return score
	}
	scores := make([][]int, len(drafts))
	for i := range drafts {
		scores[i] = make([]int, len(priorEntries))
		for j := range priorEntries {
			scores[i][j] = overlap(drafts[i], priorEntries[j])
		}
	}
	// For each prior, find best new draft score.
	priorBest := make([]int, len(priorEntries))
	priorBestCount := make([]int, len(priorEntries))
	for j := range priorEntries {
		best := 0
		for i := range drafts {
			if s := scores[i][j]; s > best {
				best = s
			}
		}
		priorBest[j] = best
		count := 0
		for i := range drafts {
			if scores[i][j] == best && best > 0 {
				count++
			}
		}
		priorBestCount[j] = count
	}
	maxSub := 0
	priorByID := map[string]int{}
	for j, p := range priorEntries {
		if p.SubpageNum > maxSub {
			maxSub = p.SubpageNum
		}
		priorByID[p.PartitionID] = j
	}
	usedPrior := make([]bool, len(priorEntries))
	entries := make([]model.PagePartitionEntry, 0, len(drafts)+len(priorEntries))
	for i, d := range drafts {
		bestPrior := -1
		bestScore := 0
		bestCount := 0
		for j := range priorEntries {
			if usedPrior[j] || priorEntries[j].Retired {
				continue
			}
			if scores[i][j] > bestScore {
				bestScore = scores[i][j]
				bestPrior = j
				bestCount = 1
			} else if scores[i][j] == bestScore && bestScore > 0 {
				bestCount++
			}
		}
		mutualUnique := bestPrior >= 0 && bestScore > 0 && bestCount == 1 && priorBest[bestPrior] == bestScore && priorBestCount[bestPrior] == 1
		title := d.Title
		if mutualUnique {
			p := priorEntries[bestPrior]
			usedPrior[bestPrior] = true
			entries = append(entries, model.PagePartitionEntry{
				PartitionID: p.PartitionID, SubpageNum: p.SubpageNum, Slug: p.Slug,
				Title: title, SectionIDs: d.Sections, AnchorIDs: d.Anchors, Retired: false,
			})
			continue
		}
		if bestScore > 0 && !mutualUnique {
			title = title + "（分区匹配不唯一，待人工复核）"
		}
		maxSub++
		subpageNum := maxSub
		slug := "_d" + strconv.Itoa(subpageNum)
		entries = append(entries, model.PagePartitionEntry{
			PartitionID: model.MintPersistentID("part", bookID, d.Title),
			SubpageNum:  subpageNum, Slug: slug, Title: title,
			SectionIDs: d.Sections, AnchorIDs: d.Anchors, Retired: false,
		})
	}
	// Preserve unmatched prior partitions as retired entries; never reuse
	// their IDs or subpage numbers.
	for j, p := range priorEntries {
		if usedPrior[j] {
			continue
		}
		if p.Retired {
			// Keep already-retired entries untouched.
			entries = append(entries, p)
			continue
		}
		p.Retired = true
		entries = append(entries, p)
	}
	manifest := &model.PagePartitionManifest{BookID: bookID, RevisionID: revID, Entries: entries}
	_ = priorByID
	_ = lensOf
	_ = unitCell
	return manifest, nil
}

func osReadDirBookRoot(root string) ([]string, error) {
	entries, err := osReadDir(root)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// LoadBookMindmap reads the persisted single-book mindmap.
func LoadBookMindmap(lib *library.Library, bookID, revID string) (*model.BookMindmap, error) {
	if lib == nil {
		return nil, errors.New("load mindmap: nil library")
	}
	var mm model.BookMindmap
	if err := readJSONFile(filepath.Join(readingDir(lib, bookID, revID), "mindmap.json"), &mm); err != nil {
		return nil, err
	}
	return &mm, nil
}

// LoadBookMatrix reads the persisted single-book 2D matrix.
func LoadBookMatrix(lib *library.Library, bookID, revID string) (*model.BookMatrix, error) {
	if lib == nil {
		return nil, errors.New("load matrix: nil library")
	}
	var m model.BookMatrix
	if err := readJSONFile(filepath.Join(readingDir(lib, bookID, revID), "matrix.json"), &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// LoadPagePartitions reads the persisted page partition manifest.
func LoadPagePartitions(lib *library.Library, bookID, revID string) (*model.PagePartitionManifest, error) {
	if lib == nil {
		return nil, errors.New("load partitions: nil library")
	}
	var m model.PagePartitionManifest
	if err := readJSONFile(filepath.Join(readingDir(lib, bookID, revID), "partitions.json"), &m); err != nil {
		return nil, err
	}
	return &m, nil
}

func normalizeWikiSlug(hubSlug, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.TrimSuffix(raw, ".md")
	if strings.ContainsAny(raw, `/\`) {
		raw = filepath.Base(raw)
	}
	if strings.HasPrefix(raw, "_d") {
		return hubSlug + raw
	}
	return raw
}

// RefreshReadingViewWikiSlugs atomically updates wiki_slug bindings on the
// persisted mindmap and matrix after a book's source hub (and _dN subpages)
// are published.
func RefreshReadingViewWikiSlugs(lib *library.Library, bookID, revID, hubSlug string, partitionSlugs map[string]string) error {
	if lib == nil {
		return errors.New("refresh reading wiki slugs: nil library")
	}
	bookID = strings.TrimSpace(bookID)
	revID = strings.TrimSpace(revID)
	hubSlug = strings.TrimSpace(hubSlug)
	if bookID == "" || revID == "" {
		return errors.New("refresh reading wiki slugs: missing book or revision")
	}
	if hubSlug == "" {
		hubSlug = bookID
	}
	dir := readingDir(lib, bookID, revID)
	mindmapPath := filepath.Join(dir, "mindmap.json")
	matrixPath := filepath.Join(dir, "matrix.json")
	var mindmap model.BookMindmap
	mmErr := readJSONFile(mindmapPath, &mindmap)
	mmExists := true
	if mmErr != nil {
		if errors.Is(mmErr, os.ErrNotExist) {
			mmExists = false
		} else {
			return mmErr
		}
	}
	var matrix model.BookMatrix
	mxErr := readJSONFile(matrixPath, &matrix)
	mxExists := true
	if mxErr != nil {
		if errors.Is(mxErr, os.ErrNotExist) {
			mxExists = false
		} else {
			return mxErr
		}
	}
	if !mmExists && !mxExists {
		return nil
	}
	hubExists := false
	if info, err := os.Stat(filepath.Join(lib.WikiDir(), "sources", hubSlug+".md")); err == nil && !info.IsDir() {
		hubExists = true
	}
	sectionSlugs := map[string]string{}
	entrySections := map[string][]string{}
	manifest, manifestErr := LoadPagePartitions(lib, bookID, revID)
	if manifestErr == nil && manifest != nil {
		for _, e := range manifest.Entries {
			if e.Retired || e.Slug == "" {
				continue
			}
			slug := normalizeWikiSlug(hubSlug, e.Slug)
			if slug == "" {
				continue
			}
			entrySections[e.PartitionID] = append([]string(nil), e.SectionIDs...)
			entrySections[e.Slug] = append([]string(nil), e.SectionIDs...)
			for _, sid := range e.SectionIDs {
				if sid != "" && sectionSlugs[sid] == "" {
					sectionSlugs[sid] = slug
				}
			}
		}
	}
	for key, raw := range partitionSlugs {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		slug := normalizeWikiSlug(hubSlug, raw)
		if secs := entrySections[key]; len(secs) > 0 {
			for _, sid := range secs {
				if sid != "" {
					if slug != "" {
						sectionSlugs[sid] = slug
					}
				}
			}
			continue
		}
		if slug != "" {
			sectionSlugs[key] = slug
		}
	}
	unitSlug := map[string]string{}
	if mmExists {
		for i := range mindmap.Nodes {
			node := &mindmap.Nodes[i]
			if node.NodeKind == "structural_group" {
				node.WikiSlug = ""
				continue
			}
			slug := ""
			if node.SectionID != "" {
				slug = sectionSlugs[node.SectionID]
			}
			if slug == "" && hubExists {
				slug = hubSlug
			}
			node.WikiSlug = slug
			if node.NodeKind == "evidence_cell" {
				for _, uid := range node.UnitIDs {
					if uid != "" {
						unitSlug[uid] = slug
					}
				}
			}
		}
		if err := writeJSONAtomic(mindmapPath, mindmap); err != nil {
			return err
		}
	}
	if mxExists {
		for i := range matrix.Cells {
			cell := &matrix.Cells[i]
			slug := ""
			counts := map[string]int{}
			for _, uid := range cell.UnitIDs {
				if s := unitSlug[uid]; s != "" {
					counts[s]++
				}
			}
			bestCount := 0
			for s, n := range counts {
				if n > bestCount || (n == bestCount && (slug == "" || s < slug)) {
					slug, bestCount = s, n
				}
			}
			if slug == "" && hubExists {
				slug = hubSlug
			}
			cell.WikiSlug = slug
		}
		if err := writeJSONAtomic(matrixPath, matrix); err != nil {
			return err
		}
	}
	return nil
}

func osReadDir(path string) ([]string, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			out = append(out, entry.Name())
		}
	}
	return out, nil
}
