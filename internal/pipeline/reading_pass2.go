package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/llm"
	"github.com/Lan-zk/ardea/internal/model"
)

// defaultStateBudgetTokens is the tunable Pass 2B running-ledger state
// injection cap. Primary source text is accounted separately and is never
// truncated by this budget.
const defaultStateBudgetTokens = 2000

const pass2AFormat = `JSON: {
 "units":[{"kind":"...","scope":"...","statement":"...","quote":"...","block_id":"...","term":"...","aliases":["..."],"lookup_keys":["..."],"voice":{"contributor":"","contributor_role":"","quoted_speaker":"","character":"","narrator":"","author_stance":"..."},"qualifiers":[{"text":"","quote":""}],"support_logic":"","epistemic_status":"fact_grounded|hypothesis|contested","story_time_order":0,"narrative_order":0,"unresolved_refs":["..."]}],
 "definitions":[{"term":"...","aliases":["..."],"statement":"...","quote":"...","block_id":"..."}],
 "unresolved_refs":["..."]
}`

const pass2BFormat = `JSON: {
 "units":[{"kind":"...","scope":"...","statement":"...","quote":"...","block_id":"...","lookup_keys":["..."],"voice":{"author_stance":"..."},"support_logic":"","epistemic_status":"fact_grounded|hypothesis|contested","story_time_order":0,"narrative_order":0,"unresolved_refs":["..."]}],
 "edges":[{"from_id":"u_... 或 local_0","to_id":"u_... 或 local_1","relation":"supports|qualifies|refutes|supersedes|resolves|foreshadows|defines|answers|cites|cross_ref","quote":"...","block_id":"..."}]
}`

var pass2ASchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"units": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
		"definitions": map[string]any{"type": "array", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"term": map[string]any{"type": "string"}, "aliases": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"statement": map[string]any{"type": "string"}, "quote": map[string]any{"type": "string"}, "block_id": map[string]any{"type": "string"},
			},
			"required": []string{"term", "statement", "quote"},
		}},
		"unresolved_refs": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	},
	"required": []string{"units", "definitions", "unresolved_refs"},
}

var pass2BSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"units": map[string]any{"type": "array", "items": map[string]any{"type": "object"}},
		"edges": map[string]any{"type": "array", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"from_id": map[string]any{"type": "string"}, "to_id": map[string]any{"type": "string"},
				"relation": map[string]any{"type": "string"}, "quote": map[string]any{"type": "string"}, "block_id": map[string]any{"type": "string"},
			},
			"required": []string{"from_id", "to_id", "relation", "quote"},
		}},
	},
	"required": []string{"units", "edges"},
}

type voiceDraft struct {
	Contributor     string `json:"contributor"`
	ContributorRole string `json:"contributor_role"`
	QuotedSpeaker   string `json:"quoted_speaker"`
	Character       string `json:"character"`
	Narrator        string `json:"narrator"`
	AuthorStance    string `json:"author_stance"`
}

type qualifierDraft struct {
	Text    string `json:"text"`
	Quote   string `json:"quote"`
	BlockID string `json:"block_id"`
}

type readingUnitDraft struct {
	Kind            string           `json:"kind"`
	Scope           string           `json:"scope"`
	Statement       string           `json:"statement"`
	Quote           string           `json:"quote"`
	BlockID         string           `json:"block_id"`
	Term            string           `json:"term"`
	Aliases         []string         `json:"aliases"`
	LookupKeys      []string         `json:"lookup_keys"`
	Voice           *voiceDraft      `json:"voice"`
	Qualifiers      []qualifierDraft `json:"qualifiers"`
	SupportLogic    string           `json:"support_logic"`
	EpistemicStatus string           `json:"epistemic_status"`
	StoryTimeOrder  int              `json:"story_time_order"`
	NarrativeOrder  int              `json:"narrative_order"`
	UnresolvedRefs  []string         `json:"unresolved_refs"`
}

type definitionDraft struct {
	Term      string   `json:"term"`
	Aliases   []string `json:"aliases"`
	Statement string   `json:"statement"`
	Quote     string   `json:"quote"`
	BlockID   string   `json:"block_id"`
}

type pass2AResponse struct {
	Units          []readingUnitDraft `json:"units"`
	Definitions    []definitionDraft  `json:"definitions"`
	UnresolvedRefs []string           `json:"unresolved_refs"`
}

type edgeDraft struct {
	FromID        string `json:"from_id"`
	ToID          string `json:"to_id"`
	From          string `json:"from"`
	To            string `json:"to"`
	Relation      string `json:"relation"`
	Quote         string `json:"quote"`
	EvidenceQuote string `json:"evidence_quote"`
	BlockID       string `json:"block_id"`
}

type pass2BResponse struct {
	Units          []readingUnitDraft `json:"units"`
	Edges          []edgeDraft        `json:"edges"`
	UnresolvedRefs []string           `json:"unresolved_refs"`
}

// readingUnit couples a persisted evidence unit with the verbatim quote and
// lookup metadata needed for deterministic ledger versioning.
type readingUnit struct {
	Unit       model.EvidenceUnit `json:"unit"`
	Quote      string             `json:"quote,omitempty"`
	Aliases    []string           `json:"aliases,omitempty"`
	LookupKeys []string           `json:"lookup_keys,omitempty"`
	Version    string             `json:"version"`
}

type pass2AShard struct {
	BookID         string        `json:"book_id"`
	RevisionID     string        `json:"revision_id"`
	SectionID      string        `json:"section_id"`
	Lens           string        `json:"lens,omitempty"`
	XRaySnippet    string        `json:"xray_snippet,omitempty"`
	Fingerprint    string        `json:"fingerprint"`
	OutputHash     string        `json:"output_hash"`
	Units          []readingUnit `json:"units"`
	UnresolvedRefs []string      `json:"unresolved_refs,omitempty"`
	Downgraded     []string      `json:"downgraded,omitempty"`
	Rejected       []string      `json:"rejected,omitempty"`
}

type readingEdgeEvidence struct {
	EdgeID  string `json:"edge_id"`
	Quote   string `json:"quote"`
	BlockID string `json:"block_id,omitempty"`
}

type pass2BShard struct {
	BookID            string                `json:"book_id"`
	RevisionID        string                `json:"revision_id"`
	SectionID         string                `json:"section_id"`
	Lens              string                `json:"lens,omitempty"`
	Fingerprint       string                `json:"fingerprint"`
	OutputHash        string                `json:"output_hash"`
	Pass2AFingerprint string                `json:"pass2a_fingerprint"`
	Pass2AOutputHash  string                `json:"pass2a_output_hash"`
	QueriedKeys       []string              `json:"queried_keys"`
	LookupOutcomes    []string              `json:"lookup_outcomes"`
	ReadEntryVersions []string              `json:"read_entry_versions"`
	StateBudgetTokens int                   `json:"state_budget_tokens"`
	StateTokens       int                   `json:"state_tokens"`
	SourceTokens      int                   `json:"source_tokens"`
	StateTruncated    bool                  `json:"state_truncated"`
	GapNote           string                `json:"gap_note,omitempty"`
	Units             []readingUnit         `json:"units"`
	Edges             []model.EvidenceEdge  `json:"edges"`
	EdgeEvidence      []readingEdgeEvidence `json:"edge_evidence,omitempty"`
	Downgraded        []string              `json:"downgraded,omitempty"`
	Rejected          []string              `json:"rejected,omitempty"`
	DroppedEdges      []string              `json:"dropped_edges,omitempty"`
}

type ledgerEntry struct {
	UnitID          string                `json:"unit_id"`
	SectionID       string                `json:"section_id"`
	EssayKey        string                `json:"essay_key,omitempty"`
	Kind            string                `json:"kind"`
	Scope           string                `json:"scope,omitempty"`
	Aliases         []string              `json:"aliases,omitempty"`
	Statement       string                `json:"statement"`
	Quote           string                `json:"quote,omitempty"`
	AnchorID        string                `json:"anchor_id,omitempty"`
	BlockID         string                `json:"block_id,omitempty"`
	EpistemicStatus string                `json:"epistemic_status,omitempty"`
	Version         string                `json:"version"`
	StoryTimeOrder  int                   `json:"story_time_order,omitempty"`
	NarrativeOrder  int                   `json:"narrative_order,omitempty"`
	Voice           model.VoiceProvenance `json:"voice"`
}

type readingLedger struct {
	entries []ledgerEntry
	byKey   map[string][]int
	seen    map[string]bool
}

func newReadingLedger() *readingLedger {
	return &readingLedger{byKey: map[string][]int{}, seen: map[string]bool{}}
}

func ledgerEntryKeys(e ledgerEntry) []string {
	set := map[string]bool{}
	add := func(k string) {
		if k = normalizeTerm(k); k != "" {
			set[k] = true
		}
	}
	add(e.Scope)
	for _, alias := range e.Aliases {
		add(alias)
	}
	return slices.Sorted(maps.Keys(set))
}

func (l *readingLedger) add(entries ...ledgerEntry) {
	for _, e := range entries {
		if e.UnitID == "" || l.seen[e.UnitID] {
			continue
		}
		l.seen[e.UnitID] = true
		idx := len(l.entries)
		l.entries = append(l.entries, e)
		for _, key := range ledgerEntryKeys(e) {
			l.byKey[key] = append(l.byKey[key], idx)
		}
	}
}

func (l *readingLedger) lookup(key string, eligible func(ledgerEntry) bool) []ledgerEntry {
	idxList := l.byKey[normalizeTerm(key)]
	if len(idxList) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []ledgerEntry
	for _, idx := range idxList {
		e := l.entries[idx]
		if seen[e.UnitID] {
			continue
		}
		if eligible != nil && !eligible(e) {
			continue
		}
		seen[e.UnitID] = true
		out = append(out, e)
	}
	return out
}

func ledgerEntryFromUnit(ru readingUnit, essayKey string) ledgerEntry {
	u := ru.Unit
	anchorID, blockID := "", ""
	for _, b := range u.Evidence {
		if b.AnchorID != "" && anchorID == "" {
			anchorID = b.AnchorID
		}
		if b.BlockID != "" && blockID == "" {
			blockID = b.BlockID
		}
	}
	return ledgerEntry{
		UnitID: u.ID, SectionID: u.SectionID, EssayKey: essayKey, Kind: u.Kind, Scope: u.Scope,
		Aliases: slices.Clone(ru.Aliases), Statement: u.Statement, Quote: ru.Quote,
		AnchorID: anchorID, BlockID: blockID, EpistemicStatus: u.EpistemicStatus, Version: ru.Version,
		StoryTimeOrder: u.StoryTimeOrder, NarrativeOrder: u.NarrativeOrder, Voice: u.Voice,
	}
}

func readingHashJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func normalizeTerm(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.Join(strings.Fields(s), " ")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func sortedUnique(items []string) []string {
	set := map[string]bool{}
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			set[item] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

func normalizedUnique(items []string) []string {
	set := map[string]bool{}
	for _, item := range items {
		if term := normalizeTerm(item); term != "" {
			set[term] = true
		}
	}
	return slices.Sorted(maps.Keys(set))
}

func readingUnitVersion(ru readingUnit) string {
	type versioned struct {
		Unit       model.EvidenceUnit `json:"unit"`
		Quote      string             `json:"quote"`
		Aliases    []string           `json:"aliases,omitempty"`
		LookupKeys []string           `json:"lookup_keys,omitempty"`
	}
	u := ru.Unit
	u.CreatedAt = u.CreatedAt.UTC()
	return readingHashJSON(versioned{Unit: u, Quote: ru.Quote, Aliases: ru.Aliases, LookupKeys: ru.LookupKeys})
}

func sectionBlocks(doc *model.CanonicalDocument, sectionID string) ([]model.Block, []model.Block) {
	var body, footnotes []model.Block
	for _, blk := range doc.Blocks {
		if blk.SectionID == sectionID {
			body = append(body, blk)
		}
	}
	seen := map[string]bool{}
	for _, blk := range body {
		seen[blk.BlockID] = true
	}
	for _, fn := range doc.Footnotes {
		if fn.SectionID == sectionID && !seen[fn.BlockID] {
			seen[fn.BlockID] = true
			footnotes = append(footnotes, fn)
		}
	}
	return body, footnotes
}

func sectionBlockIDSet(doc *model.CanonicalDocument, sectionID string) map[string]bool {
	out := map[string]bool{}
	body, footnotes := sectionBlocks(doc, sectionID)
	for _, blk := range body {
		out[blk.BlockID] = true
	}
	for _, blk := range footnotes {
		out[blk.BlockID] = true
	}
	return out
}

func sectionSourceText(doc *model.CanonicalDocument, sec model.Section) string {
	body, footnotes := sectionBlocks(doc, sec.SectionID)
	var sb strings.Builder
	for _, blk := range body {
		fmt.Fprintf(&sb, "[%s %s] %s\n", blk.BlockID, blk.Kind, blk.RawText)
	}
	for _, fn := range footnotes {
		fmt.Fprintf(&sb, "[%s footnote] 注：%s\n", fn.BlockID, fn.RawText)
	}
	return sb.String()
}

func sectionPlainText(doc *model.CanonicalDocument, sec model.Section) string {
	body, footnotes := sectionBlocks(doc, sec.SectionID)
	var sb strings.Builder
	for _, blk := range body {
		sb.WriteString(blk.RawText)
		sb.WriteString("\n")
	}
	for _, fn := range footnotes {
		sb.WriteString(fn.RawText)
		sb.WriteString("\n")
	}
	return sb.String()
}

func eligibleReadingSections(doc *model.CanonicalDocument) []model.Section {
	var out []model.Section
	for _, sec := range doc.Sections {
		if isNonContentSection(sec) {
			continue
		}
		out = append(out, sec)
	}
	return out
}

func essayKeyForSection(sec model.Section) string {
	if len(sec.HeadingPath) > 0 {
		for _, h := range sec.HeadingPath {
			if key := normalizeTerm(h); key != "" {
				return key
			}
		}
	}
	if key := normalizeTerm(sec.Title); key != "" {
		return key
	}
	if sec.SectionID != "" {
		return normalizeTerm(sec.SectionID)
	}
	return fmt.Sprintf("section_%d", sec.Seq)
}

func chapterKeyForSection(sec model.Section, lens string) string {
	if lens == model.LensAnthology {
		return essayKeyForSection(sec)
	}
	if len(sec.HeadingPath) > 0 {
		for _, h := range sec.HeadingPath {
			if key := normalizeTerm(h); key != "" {
				return key
			}
		}
	}
	if key := normalizeTerm(sec.Title); key != "" {
		return key
	}
	return fmt.Sprintf("section_%d", sec.Seq)
}

func safeReadingKey(key string) string {
	runes := []rune(key)
	var sb strings.Builder
	for _, r := range runes {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			sb.WriteRune(r)
		case r >= 0x4e00 && r <= 0x9fff:
			sb.WriteRune(r)
		default:
			sb.WriteByte('_')
		}
	}
	base := strings.Trim(sb.String(), "_")
	if base == "" {
		base = "chapter"
	}
	if r := []rune(base); len(r) > 40 {
		base = string(r[:40])
	}
	return base + "_" + readingHashJSON(key)[:8]
}

type blockFingerprint struct {
	BlockID         string `json:"block_id"`
	Kind            string `json:"kind"`
	PageLabel       string `json:"page_label,omitempty"`
	RawHash         string `json:"raw_hash"`
	RefByBlockID    string `json:"ref_by_block_id,omitempty"`
	Zone            string `json:"zone"`
	Contributor     string `json:"contributor,omitempty"`
	ContributorRole string `json:"contributor_role,omitempty"`
}

func pass2AFingerprint(lib *library.Library, doc *model.CanonicalDocument, sec model.Section, lens, snippet string) string {
	body, footnotes := sectionBlocks(doc, sec.SectionID)
	blocks := make([]blockFingerprint, 0, len(body)+len(footnotes))
	appendBlock := func(blk model.Block) {
		blocks = append(blocks, blockFingerprint{
			BlockID: blk.BlockID, Kind: string(blk.Kind), PageLabel: blk.PageLabel,
			RawHash:      fmt.Sprintf("%x", sha256.Sum256([]byte(blk.RawText))),
			RefByBlockID: blk.RefByBlockID, Zone: sec.Zone, Contributor: sec.Contributor,
			ContributorRole: sec.ContributorRole,
		})
	}
	for _, blk := range body {
		appendBlock(blk)
	}
	for _, fn := range footnotes {
		appendBlock(fn)
	}
	input := struct {
		BookID          string             `json:"book_id"`
		RevisionID      string             `json:"revision_id"`
		SectionID       string             `json:"section_id"`
		HeadingPath     []string           `json:"heading_path,omitempty"`
		Title           string             `json:"title,omitempty"`
		Zone            string             `json:"zone,omitempty"`
		Contributor     string             `json:"contributor,omitempty"`
		ContributorRole string             `json:"contributor_role,omitempty"`
		Lens            string             `json:"lens"`
		XRaySnippet     string             `json:"xray_snippet,omitempty"`
		PromptHash      string             `json:"prompt_hash"`
		ModelHash       string             `json:"model_hash"`
		Blocks          []blockFingerprint `json:"blocks"`
	}{
		BookID: doc.Book.BookID, RevisionID: readingRevision(doc), SectionID: sec.SectionID,
		HeadingPath: sec.HeadingPath, Title: sec.Title, Zone: sec.Zone,
		Contributor: sec.Contributor, ContributorRole: sec.ContributorRole,
		Lens: lens, XRaySnippet: snippet,
		PromptHash: readingPromptHash(lib.Prompts, "reading_pass2a.md", pass2AFormat, pass2ASchema),
		ModelHash:  readingModelHash(lib), Blocks: blocks,
	}
	return readingHashJSON(input)
}

func buildPass2AInput(doc *model.CanonicalDocument, sec model.Section, lens, snippet string) string {
	body, footnotes := sectionBlocks(doc, sec.SectionID)
	return buildPass2AInputForBlocks(doc, sec, body, footnotes, lens, snippet)
}

func buildPass2AInputForBlocks(doc *model.CanonicalDocument, sec model.Section, blocks, footnotes []model.Block, lens, snippet string) string {
	var sb strings.Builder
	sb.WriteString("Pass 2A 局部观察（仅本段）\n")
	sb.WriteString("书名: " + doc.Book.Title + "\n")
	fmt.Fprintf(&sb, "章节: seq=%d title=%s\n", sec.Seq, sec.Title)
	if len(sec.HeadingPath) > 0 {
		sb.WriteString("标题路径: " + strings.Join(sec.HeadingPath, " / ") + "\n")
	}
	fmt.Fprintf(&sb, "zone=%s contributor=%s contributor_role=%s\n", sec.Zone, sec.Contributor, sec.ContributorRole)
	fmt.Fprintf(&sb, "有效透镜 lens=%s\n", lens)
	if snippet != "" {
		sb.WriteString("X-Ray 目录提示片段: " + snippet + "\n")
	}
	sb.WriteString("\n## 本段原文（逐字引用必须来自这里）\n")
	for _, blk := range blocks {
		fmt.Fprintf(&sb, "[%s %s] %s\n", blk.BlockID, blk.Kind, blk.RawText)
	}
	for _, fn := range footnotes {
		fmt.Fprintf(&sb, "[%s footnote] 注：%s\n", fn.BlockID, fn.RawText)
	}
	return sb.String()
}

func (e *Engine) runPass2ABlocks(ctx context.Context, b *build, doc *model.CanonicalDocument, sec model.Section, blocks, footnotes []model.Block, lens, snippet string) (pass2AResponse, error) {
	input := buildPass2AInputForBlocks(doc, sec, blocks, footnotes, lens, snippet)
	var resp pass2AResponse
	_, err := b.chatWithSchema(ctx, "reading_pass2a.md", pass2AFormat, input, pass2ASchema, &resp)
	if err == nil {
		return resp, nil
	}
	if errors.Is(err, llm.ErrOutputTruncated) && len(blocks) > 1 {
		mid := len(blocks) / 2
		left, lErr := e.runPass2ABlocks(ctx, b, doc, sec, blocks[:mid], nil, lens, snippet)
		if lErr != nil {
			return pass2AResponse{}, lErr
		}
		right, rErr := e.runPass2ABlocks(ctx, b, doc, sec, blocks[mid:], footnotes, lens, snippet)
		if rErr != nil {
			return pass2AResponse{}, rErr
		}
		return pass2AResponse{
			Units:          append(append([]readingUnitDraft(nil), left.Units...), right.Units...),
			Definitions:    append(append([]definitionDraft(nil), left.Definitions...), right.Definitions...),
			UnresolvedRefs: sortedUnique(append(append([]string(nil), left.UnresolvedRefs...), right.UnresolvedRefs...)),
		}, nil
	}
	return pass2AResponse{}, err
}

type normalizeResult struct {
	Units      []readingUnit
	Anchors    []model.Anchor
	Downgraded []string
	Rejected   []string
	DraftIDs   []string
	Unresolved []string
}

func appendAnchorUnique(dst []model.Anchor, seen map[string]bool, a model.Anchor) []model.Anchor {
	if a.AnchorID == "" || seen[a.AnchorID] {
		return dst
	}
	seen[a.AnchorID] = true
	return append(dst, a)
}

func normalizeVoice(d model.VoiceProvenance, sec model.Section, fiction bool) model.VoiceProvenance {
	if strings.TrimSpace(d.Contributor) == "" {
		d.Contributor = sec.Contributor
	}
	if strings.TrimSpace(d.ContributorRole) == "" {
		d.ContributorRole = sec.ContributorRole
	}
	stance := strings.ToLower(strings.TrimSpace(string(d.AuthorStance)))
	if !model.ValidAuthorStance(model.AuthorStance(stance)) {
		stance = "unknown"
	}
	if fiction {
		role := strings.ToLower(d.ContributorRole)
		if strings.TrimSpace(d.Character) != "" || strings.TrimSpace(d.QuotedSpeaker) != "" ||
			strings.Contains(role, "character") || strings.Contains(role, "角色") {
			stance = "not_applicable"
		}
	}
	d.AuthorStance = model.AuthorStance(stance)
	return d
}

func normalizeDrafts(doc *model.CanonicalDocument, sec model.Section, lens string, fiction bool, defaultNarrative int, drafts []readingUnitDraft, extraUnresolved []string) normalizeResult {
	var res normalizeResult
	anchorSeen := map[string]bool{}
	unitSeen := map[string]bool{}
	noteSeen := map[string]bool{}
	blockSet := sectionBlockIDSet(doc, sec.SectionID)
	firstBlock := firstBodyBlockID(doc, sec.SectionID)
	if firstBlock == "" && len(sec.BlockIDs) > 0 {
		firstBlock = sec.BlockIDs[0]
	}

	addUnit := func(ru readingUnit, anchors []model.Anchor) {
		if ru.Unit.ID == "" || unitSeen[ru.Unit.ID] {
			return
		}
		unitSeen[ru.Unit.ID] = true
		res.Units = append(res.Units, ru)
		for _, a := range anchors {
			res.Anchors = appendAnchorUnique(res.Anchors, anchorSeen, a)
		}
	}

	addNote := func(key, quote, blockID string) {
		key = normalizeTerm(key)
		if key == "" || noteSeen[key] {
			return
		}
		noteSeen[key] = true
		blockID = strings.TrimSpace(blockID)
		if !blockSet[blockID] {
			blockID = ""
		}
		var a *model.Anchor
		if strings.TrimSpace(quote) != "" {
			ma, _, err := anchor.MintAnchorChecked(doc, sec.SectionID, quote)
			if err == nil && ma != nil {
				a = ma
				if blockID == "" {
					blockID = ma.BlockID
				}
			}
		}
		if blockID == "" {
			blockID = firstBlock
		}
		var ev []model.EvidenceBind
		if a != nil {
			ev = append(ev, model.EvidenceBind{AnchorID: a.AnchorID, BlockID: a.BlockID, Role: "primary", Required: true})
		} else if blockID != "" {
			ev = append(ev, model.EvidenceBind{BlockID: blockID, Role: "context", Required: false})
		}
		if len(ev) == 0 {
			return
		}
		u := model.EvidenceUnit{
			ID:              model.MintPersistentID("u", doc.Book.BookID, readingRevision(doc), sec.SectionID, "note", key),
			BookID:          doc.Book.BookID,
			RevisionID:      readingRevision(doc),
			SectionID:       sec.SectionID,
			Kind:            "note",
			Scope:           key,
			Statement:       "未解析引用：" + key,
			Evidence:        ev,
			EpistemicStatus: "hypothesis",
			Voice:           normalizeVoice(model.VoiceProvenance{}, sec, fiction),
		}
		ru := readingUnit{Unit: u, Quote: strings.TrimSpace(quote)}
		ru.Version = readingUnitVersion(ru)
		var anchors []model.Anchor
		if a != nil {
			anchors = []model.Anchor{*a}
		}
		addUnit(ru, anchors)
	}

	for _, draft := range drafts {
		draftID := ""
		kind := strings.ToLower(strings.TrimSpace(draft.Kind))
		if kind == "" {
			kind = "claim"
		}
		if !model.ValidUnitKind(kind) {
			res.Rejected = append(res.Rejected, fmt.Sprintf("%s: unknown kind %q", sec.SectionID, draft.Kind))
			res.DraftIDs = append(res.DraftIDs, "")
			continue
		}
		statement := strings.TrimSpace(draft.Statement)
		if statement == "" {
			statement = strings.TrimSpace(draft.Quote)
		}
		if statement == "" {
			res.Rejected = append(res.Rejected, fmt.Sprintf("%s: %s with empty statement", sec.SectionID, kind))
			res.DraftIDs = append(res.DraftIDs, "")
			continue
		}
		quote := strings.TrimSpace(draft.Quote)
		blockID := strings.TrimSpace(draft.BlockID)
		if !blockSet[blockID] {
			blockID = ""
		}
		var a *model.Anchor
		matchCount := 0
		var localAnchors []model.Anchor
		if quote != "" {
			ma, count, err := anchor.MintAnchorChecked(doc, sec.SectionID, quote)
			if err == nil && ma != nil {
				a = ma
				matchCount = count
				localAnchors = append(localAnchors, *ma)
				if blockID == "" {
					blockID = ma.BlockID
				}
			} else {
				res.Rejected = append(res.Rejected, fmt.Sprintf("%s: %s quote not found verbatim: %q", sec.SectionID, kind, clipRunes(quote, 80)))
				res.DraftIDs = append(res.DraftIDs, "")
				continue
			}
		}
		if blockID == "" {
			blockID = firstBlock
		}
		if blockID == "" {
			res.Rejected = append(res.Rejected, fmt.Sprintf("%s: %s has no block evidence", sec.SectionID, kind))
			res.DraftIDs = append(res.DraftIDs, "")
			continue
		}
		epi := strings.ToLower(strings.TrimSpace(draft.EpistemicStatus))
		switch epi {
		case "fact_grounded", "hypothesis", "contested":
		default:
			epi = ""
		}
		if epi == "" {
			if a != nil && matchCount == 1 {
				epi = "fact_grounded"
			} else {
				epi = "hypothesis"
			}
		}
		if epi == "fact_grounded" && (a == nil || matchCount != 1) {
			reason := "no verifiable verbatim anchor"
			if matchCount > 1 {
				reason = fmt.Sprintf("ambiguous verbatim quote (%d matches)", matchCount)
			}
			epi = "hypothesis"
			res.Downgraded = append(res.Downgraded, fmt.Sprintf("%s: downgraded %s to hypothesis: %s", sec.SectionID, kind, reason))
		}
		var evidence []model.EvidenceBind
		if a != nil {
			evidence = append(evidence, model.EvidenceBind{AnchorID: a.AnchorID, BlockID: a.BlockID, Role: "primary", Required: true})
		} else {
			evidence = append(evidence, model.EvidenceBind{BlockID: blockID, Role: "context", Required: false})
		}
		voice := model.VoiceProvenance{}
		if draft.Voice != nil {
			voice = model.VoiceProvenance{
				Contributor: draft.Voice.Contributor, ContributorRole: draft.Voice.ContributorRole,
				QuotedSpeaker: draft.Voice.QuotedSpeaker, Character: draft.Voice.Character,
				Narrator: draft.Voice.Narrator, AuthorStance: model.AuthorStance(draft.Voice.AuthorStance),
			}
		}
		voice = normalizeVoice(voice, sec, fiction)
		scope := normalizeTerm(draft.Scope)
		if kind == "definition" {
			if term := normalizeTerm(draft.Term); term != "" {
				scope = term
			}
		} else if scope == "" {
			scope = normalizeTerm(draft.Term)
		}
		aliases := normalizedUnique(draft.Aliases)
		lookupKeys := normalizedUnique(draft.LookupKeys)
		var qualifiers []model.QualifierRef
		for _, qd := range draft.Qualifiers {
			text := strings.TrimSpace(qd.Text)
			if text == "" {
				continue
			}
			ref := model.QualifierRef{Text: text}
			if qQuote := strings.TrimSpace(qd.Quote); qQuote != "" {
				if qa, _, err := anchor.MintAnchorChecked(doc, sec.SectionID, qQuote); err == nil && qa != nil {
					ref.Evidence = append(ref.Evidence, model.EvidenceBind{AnchorID: qa.AnchorID, BlockID: qa.BlockID, Role: "qualifier", Required: true})
					localAnchors = append(localAnchors, *qa)
				}
			}
			if len(ref.Evidence) == 0 {
				qBlock := strings.TrimSpace(qd.BlockID)
				if !blockSet[qBlock] {
					qBlock = blockID
				}
				if qBlock != "" {
					ref.Evidence = append(ref.Evidence, model.EvidenceBind{BlockID: qBlock, Role: "qualifier", Required: false})
				}
			}
			qualifiers = append(qualifiers, ref)
		}
		supportLogic := strings.ToLower(strings.TrimSpace(draft.SupportLogic))
		if supportLogic != "all" && supportLogic != "any" {
			supportLogic = ""
		}
		narrative := draft.NarrativeOrder
		if fiction && narrative == 0 && defaultNarrative > 0 {
			narrative = defaultNarrative
		}
		evidenceKey := "block:" + blockID
		if a != nil {
			evidenceKey = "anchor:" + a.AnchorID
		}
		id := model.MintPersistentID("u", doc.Book.BookID, readingRevision(doc), sec.SectionID, kind, scope, statement, evidenceKey)
		u := model.EvidenceUnit{
			ID: id, BookID: doc.Book.BookID, RevisionID: readingRevision(doc), SectionID: sec.SectionID,
			Kind: kind, Scope: scope, Voice: voice, Statement: statement, Qualifiers: qualifiers,
			Evidence: evidence, SupportLogic: supportLogic, EpistemicStatus: epi,
			StoryTimeOrder: draft.StoryTimeOrder, NarrativeOrder: narrative,
		}
		ru := readingUnit{Unit: u, Quote: quote, Aliases: aliases, LookupKeys: lookupKeys}
		ru.Version = readingUnitVersion(ru)
		draftID = u.ID
		addUnit(ru, localAnchors)
		res.DraftIDs = append(res.DraftIDs, draftID)
		for _, ref := range draft.UnresolvedRefs {
			if key := normalizeTerm(ref); key != "" {
				addNote(key, quote, blockID)
				res.Unresolved = append(res.Unresolved, key)
			}
		}
	}
	for _, ref := range extraUnresolved {
		if key := normalizeTerm(ref); key != "" {
			addNote(key, "", firstBlock)
			res.Unresolved = append(res.Unresolved, key)
		}
	}
	res.Unresolved = sortedUnique(res.Unresolved)
	res.Downgraded = sortedUnique(res.Downgraded)
	res.Rejected = sortedUnique(res.Rejected)
	return res
}

func definitionsToDrafts(defs []definitionDraft) []readingUnitDraft {
	out := make([]readingUnitDraft, 0, len(defs))
	for _, d := range defs {
		term := strings.TrimSpace(d.Term)
		statement := strings.TrimSpace(d.Statement)
		if term == "" && statement == "" {
			continue
		}
		if statement == "" {
			statement = "定义：" + term
		}
		epi := "hypothesis"
		if strings.TrimSpace(d.Quote) != "" {
			epi = "fact_grounded"
		}
		keys := append([]string{term}, d.Aliases...)
		out = append(out, readingUnitDraft{
			Kind: "definition", Scope: normalizeTerm(term), Term: term, Statement: statement,
			Quote: d.Quote, BlockID: d.BlockID, Aliases: d.Aliases,
			LookupKeys: normalizedUnique(keys), EpistemicStatus: epi,
		})
	}
	return out
}

func defaultNarrativeOrder(sec model.Section, lens string) int {
	if lens != model.LensFiction {
		return 0
	}
	if sec.Seq > 0 {
		return sec.Seq
	}
	return 1
}

func readingOutputHashUnits(units []readingUnit, extra []string) string {
	var versions []string
	for _, ru := range units {
		versions = append(versions, ru.Unit.ID+":"+ru.Version)
	}
	return readingHashJSON(struct {
		Units []string `json:"units"`
		Extra []string `json:"extra,omitempty"`
	}{Units: versions, Extra: extra})
}

func (e *Engine) runPass2AAll(ctx context.Context, b *build, doc *model.CanonicalDocument, states []*sectionReadingState) error {
	if len(states) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	totalPass2A := len(states)
	emitReadingProgress(b, "深读 Pass 2A", 0, totalPass2A, "开始深读 Pass 2A")
	var pass2AProgressDone atomic.Int64
	var pass2AProgressMu sync.Mutex
	emitPass2ADone := func(sectionID string) {
		pass2AProgressMu.Lock()
		done := int(pass2AProgressDone.Add(1))
		emitReadingProgress(b, "深读 Pass 2A", done, totalPass2A, sectionID)
		pass2AProgressMu.Unlock()
	}
	type pass2AResult struct {
		shard       pass2AShard
		anchors     []model.Anchor
		fingerprint string
		reused      bool
	}
	work, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	jobs := make(chan int, len(states))
	for i := range states {
		jobs <- i
	}
	close(jobs)
	results := make([]pass2AResult, len(states))
	var wg sync.WaitGroup
	workers := min(4, len(states))
	if workers < 1 {
		workers = 1
	}
	dir := filepath.Join(readingDir(e.Lib, doc.Book.BookID, readingRevision(doc)), "pass2a")
	for range workers {
		wg.Go(func() {
			for idx := range jobs {
				if work.Err() != nil {
					return
				}
				st := states[idx]
				fp := pass2AFingerprint(e.Lib, doc, st.Sec, st.Lens, st.Snippet)
				path := filepath.Join(dir, st.Sec.SectionID+".json")
				var existing pass2AShard
				if err := readJSONFile(path, &existing); err == nil &&
					existing.Fingerprint == fp && existing.BookID == doc.Book.BookID &&
					existing.RevisionID == readingRevision(doc) && existing.SectionID == st.Sec.SectionID {
					results[idx] = pass2AResult{shard: existing, fingerprint: fp, reused: true}
					emitPass2ADone(st.Sec.SectionID)
					continue
				}
				bodyBlocks, footnotes := sectionBlocks(doc, st.Sec.SectionID)
				resp, err := e.runPass2ABlocks(work, b, doc, st.Sec, bodyBlocks, footnotes, st.Lens, st.Snippet)
				if err != nil {
					cancel(fmt.Errorf("pass2a %s: %w", st.Sec.SectionID, err))
					return
				}
				fiction := st.Lens == model.LensFiction
				defaultNarrative := defaultNarrativeOrder(st.Sec, st.Lens)
				nr := normalizeDrafts(doc, st.Sec, st.Lens, fiction, defaultNarrative, resp.Units, nil)
				dr := normalizeDrafts(doc, st.Sec, st.Lens, fiction, defaultNarrative, definitionsToDrafts(resp.Definitions), resp.UnresolvedRefs)
				units := append(nr.Units, dr.Units...)
				anchors := append(nr.Anchors, dr.Anchors...)
				downgraded := sortedUnique(append(nr.Downgraded, dr.Downgraded...))
				rejected := sortedUnique(append(nr.Rejected, dr.Rejected...))
				unresolved := sortedUnique(append(nr.Unresolved, dr.Unresolved...))
				shard := pass2AShard{
					BookID: doc.Book.BookID, RevisionID: readingRevision(doc), SectionID: st.Sec.SectionID,
					Lens: st.Lens, XRaySnippet: st.Snippet, Fingerprint: fp, Units: units,
					UnresolvedRefs: unresolved, Downgraded: downgraded, Rejected: rejected,
				}
				shard.OutputHash = readingOutputHashUnits(shard.Units, shard.UnresolvedRefs)
				if err := writeJSONAtomic(path, shard); err != nil {
					cancel(fmt.Errorf("pass2a write %s: %w", st.Sec.SectionID, err))
					return
				}
				e.appendLLMAudit(LLMAuditRecord{
					Phase:        "reading_pass2a",
					PromptHash:   readingPromptHash(e.Lib.Prompts, "reading_pass2a.md", pass2AFormat, pass2ASchema),
					InputDigest:  fp,
					Model:        readingModelHash(e.Lib),
					OutputDigest: shard.OutputHash,
					Accepted:     len(shard.Units),
					Rejected:     shard.Rejected,
					Downgraded:   shard.Downgraded,
				})
				results[idx] = pass2AResult{shard: shard, anchors: anchors, fingerprint: fp, reused: false}
				emitPass2ADone(st.Sec.SectionID)
			}
		})
	}
	wg.Wait()
	if cause := context.Cause(work); cause != nil {
		return cause
	}
	for i, res := range results {
		if res.shard.SectionID == "" {
			return fmt.Errorf("pass2a missing result for %s", states[i].Sec.SectionID)
		}
		states[i].Pass2A = res.shard
		states[i].Pass2AFingerprint = res.fingerprint
		states[i].Pass2AReused = res.reused
		states[i].Anchors = append(states[i].Anchors, res.anchors...)
	}
	return nil
}

func readingOrder2BSections(states []*sectionReadingState, bookLens string) []int {
	n := len(states)
	order := make([]int, 0, n)
	if bookLens != model.LensReference {
		for i := range n {
			order = append(order, i)
		}
		return order
	}
	// Reference books skip sequential rolling state and process entries by
	// explicit cross-reference dependency.
	deps := make([][]int, n)
	for i, st := range states {
		keys := map[string]bool{}
		for _, ru := range st.Pass2A.Units {
			if ru.Unit.Kind != "definition" && ru.Unit.Kind != "entry_spec" {
				continue
			}
			for _, key := range ledgerEntryKeys(ledgerEntry{Scope: ru.Unit.Scope, Aliases: ru.Aliases}) {
				keys[key] = true
			}
		}
		for _, key := range st.Pass2A.UnresolvedRefs {
			keys[normalizeTerm(key)] = true
		}
		if len(keys) == 0 {
			continue
		}
		for j, other := range states {
			if i == j {
				continue
			}
			for _, ru := range other.Pass2A.Units {
				if ru.Unit.Kind != "definition" && ru.Unit.Kind != "entry_spec" {
					continue
				}
				matched := false
				for _, key := range ledgerEntryKeys(ledgerEntry{Scope: ru.Unit.Scope, Aliases: ru.Aliases}) {
					if keys[key] {
						matched = true
						break
					}
				}
				if matched {
					deps[i] = append(deps[i], j)
					break
				}
			}
		}
	}
	done := make([]bool, n)
	for len(order) < n {
		picked := -1
		for i := range n {
			if done[i] {
				continue
			}
			ready := true
			for _, d := range deps[i] {
				if !done[d] {
					ready = false
					break
				}
			}
			if ready {
				picked = i
				break
			}
		}
		if picked == -1 {
			for i := range n {
				if !done[i] {
					picked = i
					break
				}
			}
		}
		done[picked] = true
		order = append(order, picked)
	}
	return order
}

type lookupResolution struct {
	Keys     []string      `json:"keys"`
	Outcomes []string      `json:"outcomes"`
	Misses   []string      `json:"misses,omitempty"`
	Matched  []ledgerEntry `json:"-"`
}

func isUnresolvedEntry(e ledgerEntry) bool { return e.Kind == "note" }

func collectQueryKeys(shard pass2AShard, sourceText string, ledger *readingLedger, eligible func(ledgerEntry) bool) []string {
	set := map[string]bool{}
	add := func(k string) {
		if key := normalizeTerm(k); key != "" {
			set[key] = true
		}
	}
	for _, ru := range shard.Units {
		add(ru.Unit.Scope)
		for _, k := range ru.LookupKeys {
			add(k)
		}
		for _, a := range ru.Aliases {
			add(a)
		}
	}
	for _, key := range shard.UnresolvedRefs {
		add(key)
	}
	if sourceText != "" && ledger != nil {
		low := strings.ToLower(sourceText)
		for _, e := range ledger.entries {
			if e.Kind == "note" || (eligible != nil && !eligible(e)) {
				continue
			}
			for _, key := range ledgerEntryKeys(e) {
				if len([]rune(key)) >= 2 && strings.Contains(low, key) {
					set[key] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(set))
}

func resolveLookups(keys []string, ledger *readingLedger, eligible func(ledgerEntry) bool) lookupResolution {
	res := lookupResolution{Keys: slices.Clone(keys)}
	seen := map[string]bool{}
	for _, key := range keys {
		matches := ledger.lookup(key, eligible)
		if len(matches) == 0 {
			res.Outcomes = append(res.Outcomes, key+"=MISS")
			res.Misses = append(res.Misses, key)
			continue
		}
		versions := make([]string, 0, len(matches))
		for _, m := range matches {
			versions = append(versions, m.UnitID+"@"+m.Version)
			if !seen[m.UnitID] {
				seen[m.UnitID] = true
				res.Matched = append(res.Matched, m)
			}
		}
		sort.Strings(versions)
		res.Outcomes = append(res.Outcomes, key+"="+readingHashJSON(versions))
	}
	return res
}

func containsContrastMarker(text string) bool {
	low := strings.ToLower(text)
	for _, marker := range []string{"however", "but ", "although", "nevertheless", "on the other hand", "in contrast", "然而", "但是", "不过", "相反", "虽然", "尽管", "却", "但"} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func ledgerEntryPromptText(e ledgerEntry) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "unit_id=%s section=%s kind=%s scope=%q version=%s epistemic=%s",
		e.UnitID, e.SectionID, e.Kind, e.Scope, e.Version, e.EpistemicStatus)
	if e.EssayKey != "" {
		fmt.Fprintf(&sb, " essay=%q", e.EssayKey)
	}
	if e.StoryTimeOrder != 0 || e.NarrativeOrder != 0 {
		fmt.Fprintf(&sb, " narrative_order=%d story_time_order=%d", e.NarrativeOrder, e.StoryTimeOrder)
	}
	if e.AnchorID != "" {
		fmt.Fprintf(&sb, " anchor_id=%s", e.AnchorID)
	}
	if e.BlockID != "" {
		fmt.Fprintf(&sb, " block_id=%s", e.BlockID)
	}
	if e.Quote != "" {
		fmt.Fprintf(&sb, "\n  原句: %s", e.Quote)
	}
	fmt.Fprintf(&sb, "\n  陈述: %s", e.Statement)
	if len(e.Aliases) > 0 {
		fmt.Fprintf(&sb, "\n  别名: %s", strings.Join(e.Aliases, ", "))
	}
	return sb.String()
}

func selectStateEntries(matched []ledgerEntry, queried map[string]bool, unresolved map[string]bool, sectionText string, budget int) (selected []ledgerEntry, stateTokens int, truncated bool, gapNote string) {
	seen := map[string]bool{}
	candidates := make([]ledgerEntry, 0, len(matched))
	for _, e := range matched {
		if seen[e.UnitID] {
			continue
		}
		seen[e.UnitID] = true
		candidates = append(candidates, e)
	}
	sectionContrast := containsContrastMarker(sectionText)
	score := func(e ledgerEntry) int {
		s := 0
		for _, key := range ledgerEntryKeys(e) {
			if queried[key] {
				s += 100
				break
			}
		}
		if unresolved[e.Scope] {
			s += 60
		}
		if containsContrastMarker(e.Quote + " " + e.Statement) {
			s += 20
		}
		if sectionContrast {
			switch e.Kind {
			case "qualification", "counterargument", "claim":
				s += 10
			}
		}
		switch e.Kind {
		case "definition":
			s += 50
		case "entry_spec":
			s += 45
		case "claim":
			s += 30
		case "rule":
			s += 25
		case "qualification", "counterargument":
			s += 20
		case "motif":
			s += 15
		case "note":
			s += 10
		}
		return s
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		si, sj := score(candidates[i]), score(candidates[j])
		if si != sj {
			return si > sj
		}
		return candidates[i].UnitID < candidates[j].UnitID
	})
	omitted := 0
	for _, e := range candidates {
		text := ledgerEntryPromptText(e)
		toks := llm.EstimateTokens(text)
		if toks <= 0 {
			toks = 1
		}
		if stateTokens+toks > budget {
			omitted++
			continue
		}
		selected = append(selected, e)
		stateTokens += toks
	}
	if omitted > 0 {
		truncated = true
		gapNote = fmt.Sprintf("ledger state truncated: %d entries omitted due to %d token budget (primary source is never truncated)", omitted, budget)
	}
	return selected, stateTokens, truncated, gapNote
}

type pass2BFingerprintInput struct {
	Pass2AFingerprint string   `json:"pass2a_fingerprint"`
	Pass2AOutputHash  string   `json:"pass2a_output_hash"`
	Lens              string   `json:"lens"`
	XRaySnippet       string   `json:"xray_snippet,omitempty"`
	PromptHash        string   `json:"prompt_hash"`
	ModelHash         string   `json:"model_hash"`
	StateBudgetTokens int      `json:"state_budget_tokens"`
	QueriedKeys       []string `json:"queried_keys"`
	LookupOutcomes    []string `json:"lookup_outcomes"`
	ReadEntryVersions []string `json:"read_entry_versions"`
	StateTruncated    bool     `json:"state_truncated"`
}

func buildPass2BInput(doc *model.CanonicalDocument, sec model.Section, lens, snippet, bookLens string, shard pass2AShard, selected []ledgerEntry, lookups lookupResolution, truncated bool, gapNote string, stateBudget int) string {
	var sb strings.Builder
	sb.WriteString("Pass 2B 有界顺序状态阅读\n")
	sb.WriteString("书名: " + doc.Book.Title + "\n")
	fmt.Fprintf(&sb, "章节: seq=%d title=%s\n", sec.Seq, sec.Title)
	if len(sec.HeadingPath) > 0 {
		sb.WriteString("标题路径: " + strings.Join(sec.HeadingPath, " / ") + "\n")
	}
	fmt.Fprintf(&sb, "zone=%s contributor=%s contributor_role=%s\n", sec.Zone, sec.Contributor, sec.ContributorRole)
	fmt.Fprintf(&sb, "有效透镜 lens=%s book_lens=%s\n", lens, bookLens)
	if snippet != "" {
		sb.WriteString("X-Ray 目录提示片段: " + snippet + "\n")
	}
	switch lens {
	case model.LensAnthology:
		sb.WriteString("规则：文集按篇重置局部上下文；不得跨篇建立因果/支持/反驳边；只能通过共享索引 cross_ref/cites。\n")
	case model.LensReference:
		sb.WriteString("规则：参考书不做顺序滚动；仅按显式交叉引用依赖使用匹配条目；记录参数、版本、例外。\n")
	case model.LensFiction:
		sb.WriteString("规则：区分 narrative_order（叙述/揭示顺序）与 story_time_order（故事内时间顺序，倒叙可为负）；不要把后文揭示或倒叙知情状态倒灌到更早场景；不得强制生成作者问题树；角色对白 author_stance=not_applicable。\n")
	}
	fmt.Fprintf(&sb, "状态预算上限: %d tokens（原文另计、永不截断）\n", stateBudget)
	sb.WriteString("\n## 本段 Pass 2A 局部观察摘要\n")
	for _, ru := range shard.Units {
		fmt.Fprintf(&sb, "- [%s] id=%s kind=%s scope=%q epistemic=%s statement=%s quote=%q\n",
			ru.Unit.SectionID, ru.Unit.ID, ru.Unit.Kind, ru.Unit.Scope, ru.Unit.EpistemicStatus, ru.Unit.Statement, ru.Quote)
	}
	if len(shard.UnresolvedRefs) > 0 {
		sb.WriteString("2A unresolved_refs: " + strings.Join(shard.UnresolvedRefs, ", ") + "\n")
	}
	sb.WriteString("\n## 匹配到的运行台账条目（仅可使用这些 unit_id）\n")
	if len(selected) == 0 {
		sb.WriteString("(none)\n")
	}
	for _, e := range selected {
		sb.WriteString(ledgerEntryPromptText(e))
		sb.WriteString("\n---\n")
	}
	if truncated {
		sb.WriteString("[state truncated] " + gapNote + "\n")
	}
	if len(lookups.Misses) > 0 {
		sb.WriteString("[ledger miss] " + strings.Join(lookups.Misses, ", ") + "\n")
	}
	sb.WriteString("\n## 本段原文（永不截断）\n")
	sb.WriteString(sectionSourceText(doc, sec))
	return sb.String()
}

func resolveLocalReference(ref string, localUnits []readingUnit, known map[string]bool) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	low := strings.ToLower(ref)
	for _, prefix := range []string{"local_", "local:", "local[", "unit_", "unit:", "new_", "new:"} {
		if strings.HasPrefix(low, prefix) {
			idxStr := strings.TrimSuffix(low[len(prefix):], "]")
			if n, err := parsePositiveIndex(idxStr); err == nil && n >= 0 && n < len(localUnits) {
				return localUnits[n].Unit.ID
			}
		}
	}
	if known[ref] {
		return ref
	}
	return ""
}

func parsePositiveIndex(s string) (int, error) {
	var n int
	if s == "" {
		return 0, errors.New("empty index")
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, errors.New("not an index")
		}
		n = n*10 + int(r-'0')
	}
	return n, nil
}

func mintAnchorFlexible(doc *model.CanonicalDocument, sectionID, quote, blockID string) (*model.Anchor, int, error) {
	if strings.TrimSpace(quote) == "" {
		return nil, 0, errors.New("empty quote")
	}
	a, count, err := anchor.MintAnchorChecked(doc, sectionID, quote)
	if err == nil && a != nil {
		return a, count, nil
	}
	blockID = strings.TrimSpace(blockID)
	blockSec := ""
	if blockID != "" {
		for _, blk := range doc.Blocks {
			if blk.BlockID == blockID {
				blockSec = blk.SectionID
				break
			}
		}
		for _, blk := range doc.Footnotes {
			if blk.BlockID == blockID && blockSec == "" {
				blockSec = blk.SectionID
				break
			}
		}
	}
	if blockSec != "" && blockSec != sectionID {
		if a, count, err := anchor.MintAnchorChecked(doc, blockSec, quote); err == nil && a != nil {
			return a, count, nil
		}
	}
	for _, sec := range doc.Sections {
		if sec.SectionID == sectionID || sec.SectionID == blockSec {
			continue
		}
		if a, count, err := anchor.MintAnchorChecked(doc, sec.SectionID, quote); err == nil && a != nil {
			return a, count, nil
		}
	}
	return nil, 0, err
}

func normalizeEdges(
	doc *model.CanonicalDocument,
	sec model.Section,
	bookID, revID string,
	lens, bookLens string,
	drafts []edgeDraft,
	localUnits []readingUnit,
	knownKinds map[string]string,
	unitEssay map[string]string,
	unitSection map[string]string,
	currentEssay string,
) (edges []model.EvidenceEdge, evidence []readingEdgeEvidence, anchors []model.Anchor, dropped []string) {
	anchorSeen := map[string]bool{}
	edgeSeen := map[string]bool{}
	blockSet := sectionBlockIDSet(doc, sec.SectionID)
	fiction := lens == model.LensFiction || bookLens == model.LensFiction
	anthology := lens == model.LensAnthology || bookLens == model.LensAnthology
	for _, d := range drafts {
		fromRef := firstNonEmpty(d.FromID, d.From)
		toRef := firstNonEmpty(d.ToID, d.To)
		fromID := resolveLocalReference(fromRef, localUnits, mapKeys(knownKinds))
		toID := resolveLocalReference(toRef, localUnits, mapKeys(knownKinds))
		if fromID == "" || toID == "" {
			dropped = append(dropped, fmt.Sprintf("unknown endpoint %q -> %q", fromRef, toRef))
			continue
		}
		fromKind, okFrom := knownKinds[fromID]
		toKind, okTo := knownKinds[toID]
		if !okFrom || !okTo {
			dropped = append(dropped, fmt.Sprintf("missing unit kind %s -> %s", fromID, toID))
			continue
		}
		relation := strings.ToLower(strings.TrimSpace(d.Relation))
		if err := model.ValidateEdge(fromKind, relation, toKind); err != nil {
			dropped = append(dropped, fmt.Sprintf("invalid edge %s -%s-> %s: %v", fromKind, relation, toKind, err))
			continue
		}
		if anthology {
			fromEssay, toEssay := unitEssay[fromID], unitEssay[toID]
			if fromEssay != "" && toEssay != "" && fromEssay != toEssay && relation != "cites" && relation != "cross_ref" {
				dropped = append(dropped, fmt.Sprintf("cross-essay %s dropped: %s -%s-> %s", relation, fromEssay, relation, toEssay))
				continue
			}
		}
		if fiction {
			// Foreshadowing/hindsight is allowed only as narrative-to-narrative
			// and never rewrites earlier unit statements.
			if relation == "foreshadows" {
				if fromKind != toKind && !(isNarrativeKind(fromKind) && isNarrativeKind(toKind)) {
					dropped = append(dropped, "foreshadows requires narrative units")
					continue
				}
			}
		}
		quote := strings.TrimSpace(firstNonEmpty(d.Quote, d.EvidenceQuote))
		if quote == "" {
			dropped = append(dropped, fmt.Sprintf("edge %s -%s-> %s has no verbatim evidence", fromID, relation, toID))
			continue
		}
		blockID := strings.TrimSpace(d.BlockID)
		if !blockSet[blockID] {
			blockID = ""
		}
		a, count, err := mintAnchorFlexible(doc, sec.SectionID, quote, blockID)
		if err != nil || a == nil {
			dropped = append(dropped, fmt.Sprintf("edge quote not verifiable: %q", clipRunes(quote, 60)))
			continue
		}
		if count != 1 {
			dropped = append(dropped, fmt.Sprintf("edge quote ambiguous (%d matches): %q", count, clipRunes(quote, 60)))
			continue
		}
		if blockID == "" {
			blockID = a.BlockID
		}
		edgeID := model.MintPersistentID("e", bookID, revID, fromID, relation, toID, a.AnchorID)
		if edgeSeen[edgeID] {
			continue
		}
		edgeSeen[edgeID] = true
		edge := model.EvidenceEdge{
			ID: edgeID, BookID: bookID, RevisionID: revID, FromID: fromID, Relation: relation, ToID: toID,
			Evidence: []model.EvidenceBind{{AnchorID: a.AnchorID, BlockID: a.BlockID, Role: "primary", Required: true}},
			Status:   "active",
		}
		edges = append(edges, edge)
		evidence = append(evidence, readingEdgeEvidence{EdgeID: edgeID, Quote: quote, BlockID: a.BlockID})
		anchors = appendAnchorUnique(anchors, anchorSeen, *a)
		_ = unitSection
	}
	return edges, evidence, anchors, sortedUnique(dropped)
}

func isNarrativeKind(kind string) bool {
	return kind == "event" || kind == "motif" || kind == "character_state"
}

func mapKeys[V any](m map[string]V) map[string]bool {
	out := make(map[string]bool, len(m))
	for k := range m {
		out[k] = true
	}
	return out
}

type sectionReadingState struct {
	Sec               model.Section
	Index             int
	Lens              model.ReadingLens
	Snippet           string
	EssayKey          string
	ChapterKey        string
	Pass2A            pass2AShard
	Pass2AFingerprint string
	Pass2AReused      bool
	Pass2B            pass2BShard
	Pass2BReused      bool
	Anchors           []model.Anchor
}

type readingManifestSection struct {
	SectionID          string `json:"section_id"`
	Lens               string `json:"lens,omitempty"`
	Pass2AFingerprint  string `json:"pass2a_fingerprint"`
	Pass2BOutputHash   string `json:"pass2b_output_hash"`
	Pass2AFingerprint2 string `json:"pass2a_output_hash,omitempty"`
	StateTokens        int    `json:"state_tokens"`
	SourceTokens       int    `json:"source_tokens"`
	StateBudgetTokens  int    `json:"state_budget_tokens"`
	StateTruncated     bool   `json:"state_truncated"`
	QueriedKeysCount   int    `json:"queried_keys_count"`
	ReadEntryCount     int    `json:"read_entry_versions_count"`
}

type readingManifest struct {
	BookID            string                   `json:"book_id"`
	RevisionID        string                   `json:"revision_id"`
	GlobalHash        string                   `json:"global_hash"`
	XRayHash          string                   `json:"xray_hash"`
	ModelHash         string                   `json:"model_hash"`
	PromptHashes      map[string]string        `json:"prompt_hashes"`
	Sections          []readingManifestSection `json:"sections"`
	UnitCount         int                      `json:"unit_count"`
	EdgeCount         int                      `json:"edge_count"`
	Pass3EdgeCount    int                      `json:"pass3_edge_count"`
	AuditHash         string                   `json:"audit_hash"`
	MindmapHash       string                   `json:"mindmap_hash"`
	MatrixHash        string                   `json:"matrix_hash"`
	PartitionsHash    string                   `json:"partitions_hash"`
	DefaultStateToken int                      `json:"default_state_budget_tokens"`
}

type readingRunReport struct {
	BookID               string   `json:"book_id"`
	RevisionID           string   `json:"revision_id"`
	Recomputed2A         []string `json:"recomputed_pass2a"`
	Reused2A             []string `json:"reused_pass2a"`
	Recomputed2B         []string `json:"recomputed_pass2b"`
	Reused2B             []string `json:"reused_pass2b"`
	WholeBookInvalidated bool     `json:"whole_book_invalidated"`
	GlobalInputChanged   bool     `json:"global_input_changed"`
	Notes                []string `json:"notes,omitempty"`
}

type pass3Shard struct {
	BookID       string                `json:"book_id"`
	RevisionID   string                `json:"revision_id"`
	Edges        []model.EvidenceEdge  `json:"edges"`
	EdgeEvidence []readingEdgeEvidence `json:"edge_evidence,omitempty"`
	Notes        []string              `json:"notes,omitempty"`
}

type snapshotShard struct {
	BookID     string        `json:"book_id"`
	RevisionID string        `json:"revision_id"`
	ChapterKey string        `json:"chapter_key"`
	SectionIDs []string      `json:"section_ids"`
	Entries    []ledgerEntry `json:"entries"`
}

// RunDeepReading runs Pass 1 (X-Ray hypotheses), Pass 2A/2B bounded reading,
// Pass 3 backward reconciliation, Pass 4 structural + targeted semantic
// audit, and projects the single-book mindmap, matrix and partition manifest.
func (e *Engine) RunDeepReading(ctx context.Context, docs []*model.CanonicalDocument, stateBudgetTokens int) error {
	if e == nil || e.Lib == nil {
		return errors.New("deep reading: missing library")
	}
	return e.runDeepReadingWithBuild(ctx, e.newBuild(BuildOptions{Mode: "deep"}), docs, stateBudgetTokens)
}

func (e *Engine) runDeepReadingWithBuild(ctx context.Context, b *build, docs []*model.CanonicalDocument, stateBudgetTokens int) error {
	if e == nil || e.Lib == nil {
		return errors.New("deep reading: missing library")
	}
	if b == nil {
		b = e.newBuild(BuildOptions{Mode: "deep"})
	}
	if stateBudgetTokens <= 0 {
		stateBudgetTokens = defaultStateBudgetTokens
	}
	for _, doc := range docs {
		if doc == nil {
			continue
		}
		if err := e.runBookDeepReadingWithBuild(ctx, b, doc, stateBudgetTokens); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) runBookDeepReadingWithBuild(ctx context.Context, b *build, doc *model.CanonicalDocument, stateBudget int) error {
	if doc.Book.IndexOnly {
		return nil
	}
	bookID := doc.Book.BookID
	revID := readingRevision(doc)
	if bookID == "" || revID == "" {
		return errors.New("deep reading: missing book or revision id")
	}
	if b == nil {
		b = e.newBuild(BuildOptions{Mode: "deep"})
	}
	dir := readingDir(e.Lib, bookID, revID)
	for _, sub := range []string{"pass2a", "pass2b", "snapshots", "audit-sections"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			return err
		}
	}
	xray, err := LoadBookXRay(e.Lib, bookID, revID)
	if err != nil {
		xray, err = e.runBookInspectXRayWithBuild(ctx, b, doc)
		if err != nil {
			return err
		}
	}
	cls := e.effectiveBookClassification(doc.Book)
	if e.Lib != nil {
		cur := e.Lib.Classification(doc.Book.BookID, doc.Book.Genre)
		if cur.PrimaryLens != "" {
			cls.PrimaryLens = cur.PrimaryLens
		}
		if len(cur.SecondaryLenses) > 0 {
			cls.SecondaryLenses = cur.SecondaryLenses
		}
		if len(cur.SectionLensOverrides) > 0 {
			cls.SectionLensOverrides = cur.SectionLensOverrides
		}
	}
	sections := eligibleReadingSections(doc)
	states := make([]*sectionReadingState, 0, len(sections))
	lensBySection := map[string]model.ReadingLens{}
	for idx, sec := range sections {
		lens := EffectiveLens(cls, xray, sec)
		lensBySection[sec.SectionID] = lens
		states = append(states, &sectionReadingState{
			Sec: sec, Index: idx, Lens: lens, Snippet: xrayOutlineSnippet(xray, sec),
			EssayKey: essayKeyForSection(sec), ChapterKey: chapterKeyForSection(sec, lens),
		})
	}
	bookLens := bookEffectiveLens(cls, xray)
	if bookLens == "" {
		for _, st := range states {
			if st.Lens != "" {
				bookLens = st.Lens
				break
			}
		}
	}
	modelHash := readingModelHash(e.Lib)
	promptHashes := map[string]string{
		"reading_xray.md":      readingPromptHash(e.Lib.Prompts, "reading_xray.md", readingXRayFormat, readingXRaySchema),
		"reading_pass2a.md":    readingPromptHash(e.Lib.Prompts, "reading_pass2a.md", pass2AFormat, pass2ASchema),
		"reading_pass2b.md":    readingPromptHash(e.Lib.Prompts, "reading_pass2b.md", pass2BFormat, pass2BSchema),
		"reading_reconcile.md": readingPromptHash(e.Lib.Prompts, "reading_reconcile.md", readingReconcileFormat, readingReconcileSchema),
		"reading_audit.md":     readingPromptHash(e.Lib.Prompts, "reading_audit.md", readingAuditFormat, readingAuditSchema),
	}
	globalHash := readingHashJSON(map[string]any{"prompts": promptHashes, "model": modelHash})
	var prior readingManifest
	priorExists := readJSONFile(filepath.Join(dir, "manifest.json"), &prior) == nil

	if err := e.runPass2AAll(ctx, b, doc, states); err != nil {
		return err
	}

	ledger := newReadingLedger()
	knownKinds := map[string]string{}
	unitEssay := map[string]string{}
	unitSection := map[string]string{}
	addKnown := func(ru readingUnit, essayKey string) {
		knownKinds[ru.Unit.ID] = ru.Unit.Kind
		unitEssay[ru.Unit.ID] = essayKey
		unitSection[ru.Unit.ID] = ru.Unit.SectionID
	}
	if bookLens == model.LensReference {
		for _, st := range states {
			for _, ru := range st.Pass2A.Units {
				addKnown(ru, st.EssayKey)
				ledger.add(ledgerEntryFromUnit(ru, st.EssayKey))
			}
		}
	}
	order := readingOrder2BSections(states, bookLens)
	runReport := readingRunReport{BookID: bookID, RevisionID: revID}
	if len(order) > 0 {
		emitReadingProgress(b, "深读 Pass 2B", 0, len(order), "开始深读 Pass 2B")
	}
	for pos, idx := range order {
		if err := ctx.Err(); err != nil {
			return err
		}
		st := states[idx]
		sectionLens := st.Lens
		if sectionLens == "" {
			sectionLens = bookLens
		}
		essayKey := st.EssayKey
		if sectionLens != model.LensAnthology {
			// Essay key only partitions context for anthology; keep the section
			// key available for diagnostics.
			essayKey = st.EssayKey
		}
		eligible := eligibilityForSection(sectionLens, essayKey, st.Sec.SectionID, st.Sec.Seq)
		sourceText := sectionSourceText(doc, st.Sec)
		sourceTokens := llm.EstimateTokens(sectionPlainText(doc, st.Sec))
		queryKeys := collectQueryKeys(st.Pass2A, sourceText, ledger, eligible)
		lookups := resolveLookups(queryKeys, ledger, eligible)
		queriedSet := map[string]bool{}
		for _, k := range queryKeys {
			queriedSet[k] = true
		}
		unresolvedSet := map[string]bool{}
		for _, ru := range st.Pass2A.Units {
			if ru.Unit.Kind == "note" {
				unresolvedSet[normalizeTerm(ru.Unit.Scope)] = true
			}
		}
		selected, stateTokens, truncated, gapNote := selectStateEntries(lookups.Matched, queriedSet, unresolvedSet, sourceText, stateBudget)
		readVersions := make([]string, 0, len(selected))
		for _, e := range selected {
			readVersions = append(readVersions, e.UnitID+"@"+e.Version)
		}
		sort.Strings(readVersions)
		fpInput := pass2BFingerprintInput{
			Pass2AFingerprint: st.Pass2AFingerprint, Pass2AOutputHash: st.Pass2A.OutputHash,
			Lens: sectionLens, XRaySnippet: st.Snippet,
			PromptHash: readingPromptHash(e.Lib.Prompts, "reading_pass2b.md", pass2BFormat, pass2BSchema),
			ModelHash:  modelHash, StateBudgetTokens: stateBudget,
			QueriedKeys: queryKeys, LookupOutcomes: lookups.Outcomes,
			ReadEntryVersions: readVersions, StateTruncated: truncated,
		}
		fp := readingHashJSON(fpInput)
		path2B := filepath.Join(dir, "pass2b", st.Sec.SectionID+".json")
		var existing pass2BShard
		reused := false
		if err := readJSONFile(path2B, &existing); err == nil && existing.Fingerprint == fp &&
			existing.BookID == bookID && existing.RevisionID == revID && existing.SectionID == st.Sec.SectionID {
			st.Pass2B = existing
			st.Pass2BReused = true
			reused = true
		}
		if reused {
			runReport.Reused2B = append(runReport.Reused2B, st.Sec.SectionID)
		} else {
			input := buildPass2BInput(doc, st.Sec, sectionLens, st.Snippet, bookLens, st.Pass2A, selected, lookups, truncated, gapNote, stateBudget)
			var resp pass2BResponse
			if _, err := b.chatWithSchema(ctx, "reading_pass2b.md", pass2BFormat, input, pass2BSchema, &resp); err != nil {
				return fmt.Errorf("pass2b %s: %w", st.Sec.SectionID, err)
			}
			fiction := sectionLens == model.LensFiction
			nr := normalizeDrafts(doc, st.Sec, sectionLens, fiction, defaultNarrativeOrder(st.Sec, sectionLens), resp.Units, resp.UnresolvedRefs)
			for _, ru := range st.Pass2A.Units {
				addKnown(ru, st.EssayKey)
			}
			for _, ru := range nr.Units {
				addKnown(ru, st.EssayKey)
			}
			edges, edgeEvidence, edgeAnchors, dropped := normalizeEdges(
				doc, st.Sec, bookID, revID, sectionLens, bookLens, resp.Edges, nr.Units,
				knownKinds, unitEssay, unitSection, st.EssayKey,
			)
			shard := pass2BShard{
				BookID: bookID, RevisionID: revID, SectionID: st.Sec.SectionID, Lens: sectionLens,
				Fingerprint: fp, Pass2AFingerprint: st.Pass2AFingerprint, Pass2AOutputHash: st.Pass2A.OutputHash,
				QueriedKeys: queryKeys, LookupOutcomes: lookups.Outcomes, ReadEntryVersions: readVersions,
				StateBudgetTokens: stateBudget, StateTokens: stateTokens, SourceTokens: sourceTokens,
				StateTruncated: truncated, GapNote: gapNote, Units: nr.Units, Edges: edges,
				EdgeEvidence: edgeEvidence, Downgraded: nr.Downgraded, Rejected: nr.Rejected, DroppedEdges: dropped,
			}
			edgeIDs := make([]string, 0, len(edges))
			for _, e := range edges {
				edgeIDs = append(edgeIDs, e.ID+":"+e.Relation+":"+e.FromID+":"+e.ToID)
			}
			shard.OutputHash = readingHashJSON(struct {
				Units []string `json:"units"`
				Edges []string `json:"edges"`
			}{Units: unitVersionList(nr.Units), Edges: edgeIDs})
			if err := writeJSONAtomic(path2B, shard); err != nil {
				return err
			}
			st.Pass2B = shard
			st.Anchors = append(st.Anchors, nr.Anchors...)
			st.Anchors = append(st.Anchors, edgeAnchors...)
			runReport.Recomputed2B = append(runReport.Recomputed2B, st.Sec.SectionID)
		}
		for _, ru := range st.Pass2A.Units {
			addKnown(ru, st.EssayKey)
		}
		for _, ru := range st.Pass2B.Units {
			addKnown(ru, st.EssayKey)
		}
		if bookLens != model.LensReference {
			for _, ru := range st.Pass2A.Units {
				ledger.add(ledgerEntryFromUnit(ru, st.EssayKey))
			}
			for _, ru := range st.Pass2B.Units {
				ledger.add(ledgerEntryFromUnit(ru, st.EssayKey))
			}
		}
		emitReadingProgress(b, "深读 Pass 2B", pos+1, len(order), st.Sec.SectionID)
	}

	// Record 2A reuse/recompute diagnostics.
	for _, st := range states {
		if st.Pass2AReused {
			runReport.Reused2A = append(runReport.Reused2A, st.Sec.SectionID)
		} else {
			runReport.Recomputed2A = append(runReport.Recomputed2A, st.Sec.SectionID)
		}
	}

	// Freeze chapter snapshots from the final ledger in document order.
	if err := writeChapterSnapshots(dir, bookID, revID, states, ledger, bookLens); err != nil {
		return err
	}

	// Assemble final reading units in document order (2A then 2B per section).
	var finalUnits []readingUnit
	unitSeen := map[string]bool{}
	for _, st := range states {
		for _, ru := range append(append([]readingUnit{}, st.Pass2A.Units...), st.Pass2B.Units...) {
			if ru.Unit.ID == "" || unitSeen[ru.Unit.ID] {
				continue
			}
			unitSeen[ru.Unit.ID] = true
			finalUnits = append(finalUnits, ru)
		}
	}

	// Collect Pass 2B edges deterministically.
	var baseEdges []model.EvidenceEdge
	edgeSeen := map[string]bool{}
	for _, st := range states {
		for _, e := range st.Pass2B.Edges {
			if edgeSeen[e.ID] {
				continue
			}
			edgeSeen[e.ID] = true
			baseEdges = append(baseEdges, e)
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	emitReadingProgress(b, "跨章核对", 0, 1, "开始跨章核对")
	reconcile, err := e.runPass3Reconcile(ctx, b, doc, finalUnits, baseEdges, lensBySection, bookLens)
	if err != nil {
		return err
	}
	emitReadingProgress(b, "跨章核对", 1, 1, "跨章核对完成")
	pass3 := pass3Shard{BookID: bookID, RevisionID: revID, Edges: reconcile.Edges, EdgeEvidence: reconcile.EdgeEvidence, Notes: reconcile.Notes}
	if err := writeJSONAtomic(filepath.Join(dir, "pass3.json"), pass3); err != nil {
		return err
	}
	allEdges := append(append([]model.EvidenceEdge{}, baseEdges...), reconcile.Edges...)
	// Deduplicate any edge IDs introduced by reconciliation.
	dedupEdges := make([]model.EvidenceEdge, 0, len(allEdges))
	edgeSeen = map[string]bool{}
	for _, e := range allEdges {
		if e.ID == "" || edgeSeen[e.ID] {
			continue
		}
		edgeSeen[e.ID] = true
		dedupEdges = append(dedupEdges, e)
	}
	allEdges = dedupEdges

	// Persist anchors referenced by units/edges (reconstructing from quotes so
	// resumed runs that reuse immutable shards still repopulate the anchors DB).
	anchors := collectReadingAnchors(doc, finalUnits, states, reconcile.Anchors)
	if e.Meta != nil && len(anchors) > 0 {
		if err := e.Meta.SaveAnchors(ctx, anchors); err != nil {
			return err
		}
	}

	// Persist the unified reading graph into SQLite.
	if e.Meta != nil {
		graphUnits := make([]model.EvidenceUnit, 0, len(finalUnits))
		for _, ru := range finalUnits {
			u := ru.Unit
			u.BookID = bookID
			u.RevisionID = revID
			u.Qualifiers = sanitizeQualifiers(u.Qualifiers, unitSeen)
			graphUnits = append(graphUnits, u)
		}
		if err := e.Meta.ReplaceBookReadingGraph(ctx, bookID, graphUnits, allEdges); err != nil {
			return fmt.Errorf("replace reading graph: %w", err)
		}
	}

	auditReport, err := e.runPass4Audit(ctx, b, doc, finalUnits, allEdges, lensBySection, stateBudget, states, anchors)
	if err != nil {
		return err
	}
	auditHash := readingHashJSON(auditReport)
	mindmapHash, matrixHash, partitionsHash, err := e.projectReadingViews(doc, finalUnits, allEdges, xray, cls, lensBySection)
	if err != nil {
		return err
	}
	emitReadingProgress(b, "生成导图与矩阵", 1, 1, "导图与矩阵已生成")

	// Stable manifest (independent of whether this run resumed or ran clean).
	manifest := readingManifest{
		BookID: bookID, RevisionID: revID, GlobalHash: globalHash, XRayHash: readingHashJSON(xray),
		ModelHash: modelHash, PromptHashes: promptHashes, UnitCount: len(finalUnits),
		EdgeCount: len(allEdges), Pass3EdgeCount: len(reconcile.Edges), AuditHash: auditHash,
		MindmapHash: mindmapHash, MatrixHash: matrixHash, PartitionsHash: partitionsHash,
		DefaultStateToken: defaultStateBudgetTokens,
	}
	for _, st := range states {
		manifest.Sections = append(manifest.Sections, readingManifestSection{
			SectionID: st.Sec.SectionID, Lens: st.Lens, Pass2AFingerprint: st.Pass2AFingerprint,
			Pass2AFingerprint2: st.Pass2A.OutputHash, Pass2BOutputHash: st.Pass2B.OutputHash,
			StateTokens: st.Pass2B.StateTokens, SourceTokens: st.Pass2B.SourceTokens,
			StateBudgetTokens: st.Pass2B.StateBudgetTokens, StateTruncated: st.Pass2B.StateTruncated,
			QueriedKeysCount: len(st.Pass2B.QueriedKeys), ReadEntryCount: len(st.Pass2B.ReadEntryVersions),
		})
	}
	if err := writeJSONAtomic(filepath.Join(dir, "manifest.json"), manifest); err != nil {
		return err
	}
	runReport.GlobalInputChanged = priorExists && prior.GlobalHash != globalHash
	runReport.WholeBookInvalidated = runReport.GlobalInputChanged ||
		(priorExists && len(states) > 0 && len(runReport.Recomputed2B) == len(states) && len(runReport.Reused2B) == 0 && len(states) > 1 && prior.GlobalHash == globalHash && len(prior.Sections) > 0 && prior.Sections[0].Pass2AFingerprint != "")
	if runReport.WholeBookInvalidated {
		runReport.Notes = append(runReport.Notes, "whole book invalidated: every section was recomputed")
	}
	if err := writeJSONAtomic(filepath.Join(dir, "run-report.json"), runReport); err != nil {
		return err
	}
	return nil
}

func unitVersionList(units []readingUnit) []string {
	out := make([]string, 0, len(units))
	for _, ru := range units {
		out = append(out, ru.Unit.ID+":"+ru.Version)
	}
	return out
}

func eligibilityForSection(lens, essayKey, sectionID string, seq int) func(ledgerEntry) bool {
	switch lens {
	case model.LensAnthology:
		return func(e ledgerEntry) bool {
			if e.SectionID == sectionID {
				return false
			}
			if e.EssayKey == essayKey {
				return true
			}
			return e.Kind == "definition" || e.Kind == "motif"
		}
	case model.LensFiction:
		bound := seq
		if bound <= 0 {
			bound = 1
		}
		return func(e ledgerEntry) bool {
			if e.SectionID == sectionID {
				return false
			}
			return e.NarrativeOrder == 0 || e.NarrativeOrder <= bound
		}
	case model.LensReference:
		return func(e ledgerEntry) bool {
			return e.SectionID != sectionID
		}
	default:
		return func(e ledgerEntry) bool {
			return e.SectionID != sectionID
		}
	}
}

func sanitizeQualifiers(refs []model.QualifierRef, known map[string]bool) []model.QualifierRef {
	out := make([]model.QualifierRef, 0, len(refs))
	for _, q := range refs {
		if q.UnitID != "" && !known[q.UnitID] {
			q.UnitID = ""
		}
		out = append(out, q)
	}
	return out
}

func collectReadingAnchors(doc *model.CanonicalDocument, units []readingUnit, states []*sectionReadingState, extra []model.Anchor) []model.Anchor {
	seen := map[string]bool{}
	var out []model.Anchor
	for _, ru := range units {
		if strings.TrimSpace(ru.Quote) == "" {
			continue
		}
		wantsAnchor := false
		for _, b := range ru.Unit.Evidence {
			if b.AnchorID != "" {
				wantsAnchor = true
				break
			}
		}
		if !wantsAnchor {
			continue
		}
		a, _, err := anchor.MintAnchorChecked(doc, ru.Unit.SectionID, ru.Quote)
		if err != nil || a == nil {
			continue
		}
		out = appendAnchorUnique(out, seen, *a)
	}
	for _, st := range states {
		for _, ev := range st.Pass2B.EdgeEvidence {
			if strings.TrimSpace(ev.Quote) == "" {
				continue
			}
			a, _, err := mintAnchorFlexible(doc, st.Sec.SectionID, ev.Quote, ev.BlockID)
			if err == nil && a != nil {
				out = appendAnchorUnique(out, seen, *a)
			}
		}
	}
	for _, a := range extra {
		out = appendAnchorUnique(out, seen, a)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].AnchorID < out[j].AnchorID })
	return out
}

func writeChapterSnapshots(dir, bookID, revID string, states []*sectionReadingState, ledger *readingLedger, bookLens string) error {
	type chapterGroup struct {
		key      string
		section  map[string]bool
		secOrder []string
	}
	var groups []*chapterGroup
	byKey := map[string]*chapterGroup{}
	sectionChapter := map[string]int{}
	for i, st := range states {
		key := st.ChapterKey
		g := byKey[key]
		if g == nil {
			g = &chapterGroup{key: key, section: map[string]bool{}}
			byKey[key] = g
			groups = append(groups, g)
		}
		g.section[st.Sec.SectionID] = true
		g.secOrder = append(g.secOrder, st.Sec.SectionID)
		sectionChapter[st.Sec.SectionID] = i
	}
	sectionOrder := map[string]int{}
	for i, st := range states {
		sectionOrder[st.Sec.SectionID] = i
	}
	for ci, g := range groups {
		var entries []ledgerEntry
		for _, e := range ledger.entries {
			idx, ok := sectionOrder[e.SectionID]
			if !ok {
				continue
			}
			if bookLens == model.LensReference {
				// Reference snapshots carry the whole explicit index as of
				// processing; still deterministic by section order.
				entries = append(entries, e)
				continue
			}
			if idx <= maxSectionIndexForChapter(states, ci) {
				entries = append(entries, e)
			}
		}
		sort.SliceStable(entries, func(i, j int) bool {
			si, sj := sectionOrder[entries[i].SectionID], sectionOrder[entries[j].SectionID]
			if si != sj {
				return si < sj
			}
			return entries[i].UnitID < entries[j].UnitID
		})
		snap := snapshotShard{BookID: bookID, RevisionID: revID, ChapterKey: g.key, SectionIDs: slices.Clone(g.secOrder), Entries: entries}
		path := filepath.Join(dir, "snapshots", safeReadingKey(g.key)+".json")
		if err := writeJSONAtomic(path, snap); err != nil {
			return err
		}
	}
	return nil
}

func maxSectionIndexForChapter(states []*sectionReadingState, chapterIdx int) int {
	keySet := map[string]bool{}
	// recompute grouping deterministically in the same order as writeChapterSnapshots
	seen := map[string]bool{}
	order := make([]string, 0)
	for _, st := range states {
		if !seen[st.ChapterKey] {
			seen[st.ChapterKey] = true
			order = append(order, st.ChapterKey)
		}
	}
	if chapterIdx < 0 || chapterIdx >= len(order) {
		return len(states) - 1
	}
	target := order[chapterIdx]
	for i := range order {
		keySet[order[i]] = i <= chapterIdx
	}
	last := -1
	for i, st := range states {
		if keySet[st.ChapterKey] {
			last = i
		}
	}
	_ = target
	return last
}
