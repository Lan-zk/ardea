package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
)

const readingReconcileFormat = `JSON: {
 "edges":[{"from_id":"u_...","to_id":"u_...","relation":"supersedes|qualifies|resolves|refutes|foreshadows","quote":"逐字引文","block_id":"b_...","note":"..."}],
 "notes":["..."]
}`

var readingReconcileSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"edges": map[string]any{"type": "array", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"from_id": map[string]any{"type": "string"}, "to_id": map[string]any{"type": "string"},
				"relation": map[string]any{"type": "string"}, "quote": map[string]any{"type": "string"},
				"block_id": map[string]any{"type": "string"}, "note": map[string]any{"type": "string"},
			},
			"required": []string{"from_id", "to_id", "relation", "quote"},
		}},
		"notes": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	},
	"required": []string{"edges", "notes"},
}

const readingAuditFormat = `JSON: {
 "discrepancies":[{"kind":"omission|negation|qualifier|stance|exception|distant_revision|nuance","unit_id":"u_... 或空","description":"...","quote":"逐字原文引文","block_id":"b_..."}],
 "notes":["..."]
}`

var readingAuditSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"discrepancies": map[string]any{"type": "array", "items": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind": map[string]any{"type": "string"}, "unit_id": map[string]any{"type": "string"},
				"description": map[string]any{"type": "string"}, "quote": map[string]any{"type": "string"},
				"block_id": map[string]any{"type": "string"},
			},
			"required": []string{"kind", "description", "quote"},
		}},
		"notes": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
	},
	"required": []string{"discrepancies", "notes"},
}

type reconcileOutcome struct {
	Edges        []model.EvidenceEdge
	EdgeEvidence []readingEdgeEvidence
	Notes        []string
	Anchors      []model.Anchor
}

type reconcileLLMResponse struct {
	Edges []edgeDraft `json:"edges"`
	Notes []string    `json:"notes"`
}

type pass3LLMCache struct {
	Fingerprint string               `json:"fingerprint"`
	Response    reconcileLLMResponse `json:"response"`
}

func unitKeysOf(ru readingUnit) []string {
	set := map[string]bool{}
	add := func(k string) {
		if key := normalizeTerm(k); key != "" {
			set[key] = true
		}
	}
	add(ru.Unit.Scope)
	for _, a := range ru.Aliases {
		add(a)
	}
	for _, k := range ru.LookupKeys {
		add(k)
	}
	return sortedMapKeys(set)
}

func unitScopeAliasKeys(ru readingUnit) []string {
	set := map[string]bool{}
	add := func(k string) {
		if key := normalizeTerm(k); key != "" {
			set[key] = true
		}
	}
	add(ru.Unit.Scope)
	for _, a := range ru.Aliases {
		add(a)
	}
	return sortedMapKeys(set)
}

func readingUnitRefutes(ru readingUnit) bool {
	if ru.Unit.Kind == "counterargument" || ru.Unit.Voice.AuthorStance == model.StanceRefute {
		return true
	}
	return containsAnyMarker(ru.Unit.Statement, refuteMarkers)
}

func readingUnitQualifies(ru readingUnit) bool {
	return ru.Unit.Kind == "qualification" || len(ru.Unit.Qualifiers) > 0
}

func sortedMapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func containsAnyMarker(text string, markers []string) bool {
	low := strings.ToLower(text)
	for _, marker := range markers {
		if strings.Contains(low, strings.ToLower(marker)) {
			return true
		}
	}
	return false
}

var qualifierMarkers = []string{"however", "but ", "except", "unless", "only ", "at least", "at most", "on the other hand", "in contrast", "qualif", "修正", "限定", "例外", "除非", "但是", "然而", "不过", "仅", "只", "除了", "至少", "最多", "相反"}
var refuteMarkers = []string{"refute", "refutes", "false", "incorrect", "not true", "is not", "does not", "is wrong", "反驳", "推翻", "并非", "不是", "错误", "不成立", "否定", "并不"}

func excerptUnitQuote(ru readingUnit) string {
	if strings.TrimSpace(ru.Quote) != "" {
		return ru.Quote
	}
	return ""
}

// runPass3Reconcile performs backward global reconciliation. It only appends
// evidence-backed edges and never edits or deletes prior Pass 2 observations.
func (e *Engine) runPass3Reconcile(ctx context.Context, b *build, doc *model.CanonicalDocument, units []readingUnit, baseEdges []model.EvidenceEdge, lensBySection map[string]model.ReadingLens, bookLens model.ReadingLens) (reconcileOutcome, error) {
	var out reconcileOutcome
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if doc == nil {
		return out, errors.New("pass3: nil document")
	}
	bookID := doc.Book.BookID
	revID := readingRevision(doc)
	unitByID := map[string]readingUnit{}
	unitKind := map[string]string{}
	sectionOrder := map[string]int{}
	sectionByID := map[string]model.Section{}
	for i, sec := range doc.Sections {
		sectionOrder[sec.SectionID] = i
		sectionByID[sec.SectionID] = sec
	}
	for _, ru := range units {
		if ru.Unit.ID == "" {
			continue
		}
		unitByID[ru.Unit.ID] = ru
		unitKind[ru.Unit.ID] = ru.Unit.Kind
	}
	edgeSeen := map[string]bool{}
	addEdge := func(fromID, toID, relation, quote, blockID, sourceSectionID string) bool {
		fromKind, okFrom := unitKind[fromID]
		toKind, okTo := unitKind[toID]
		if !okFrom || !okTo {
			return false
		}
		if err := model.ValidateEdge(fromKind, relation, toKind); err != nil {
			out.Notes = append(out.Notes, fmt.Sprintf("pass3 drop %s -%s-> %s: %v", fromID, relation, toID, err))
			return false
		}
		if (bookLens == model.LensAnthology || lensBySection[segmentSection(unitByID, fromID)] == model.LensAnthology || lensBySection[segmentSection(unitByID, toID)] == model.LensAnthology) &&
			relation != "cites" && relation != "cross_ref" {
			essayFrom := essayKeyForSection(sectionByID[segmentSection(unitByID, fromID)])
			essayTo := essayKeyForSection(sectionByID[segmentSection(unitByID, toID)])
			if essayFrom != "" && essayTo != "" && essayFrom != essayTo {
				return false
			}
		}
		quote = strings.TrimSpace(quote)
		if quote == "" {
			return false
		}
		a, count, err := mintAnchorFlexible(doc, sourceSectionID, quote, blockID)
		if err != nil || a == nil || count != 1 {
			return false
		}
		edgeID := model.MintPersistentID("e", bookID, revID, fromID, relation, toID, a.AnchorID)
		epKey := fromID + "|" + relation + "|" + toID
		if edgeSeen[edgeID] || edgeSeen[epKey] {
			return false
		}
		edgeSeen[edgeID] = true
		edgeSeen[epKey] = true
		out.Edges = append(out.Edges, model.EvidenceEdge{
			ID: edgeID, BookID: bookID, RevisionID: revID, FromID: fromID, Relation: relation, ToID: toID,
			Evidence: []model.EvidenceBind{{AnchorID: a.AnchorID, BlockID: a.BlockID, Role: "primary", Required: true}},
			Status:   "active",
		})
		out.EdgeEvidence = append(out.EdgeEvidence, readingEdgeEvidence{EdgeID: edgeID, Quote: quote, BlockID: a.BlockID})
		out.Anchors = appendAnchorUnique(out.Anchors, anchorIDSet(out.Anchors), *a)
		return true
	}

	// Deterministic reconciliation candidates (append-only, evidence-backed).
	keyToUnits := map[string][]readingUnit{}
	for _, ru := range units {
		if ru.Unit.Kind == "note" {
			continue
		}
		for _, key := range unitKeysOf(ru) {
			keyToUnits[key] = append(keyToUnits[key], ru)
		}
	}
	for key := range keyToUnits {
		sort.SliceStable(keyToUnits[key], func(i, j int) bool {
			si, sj := sectionOrder[keyToUnits[key][i].Unit.SectionID], sectionOrder[keyToUnits[key][j].Unit.SectionID]
			if si != sj {
				return si < sj
			}
			return keyToUnits[key][i].Unit.ID < keyToUnits[key][j].Unit.ID
		})
	}

	// 1) resolves: connect unresolved notes to explicit definitions/entry specs.
	var notes []readingUnit
	for _, ru := range units {
		if ru.Unit.Kind == "note" {
			notes = append(notes, ru)
		}
	}
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].Unit.ID < notes[j].Unit.ID })
	for _, note := range notes {
		key := normalizeTerm(note.Unit.Scope)
		if key == "" {
			continue
		}
		var defs []readingUnit
		for _, def := range units {
			if def.Unit.ID == note.Unit.ID {
				continue
			}
			if def.Unit.Kind != "definition" && def.Unit.Kind != "entry_spec" {
				continue
			}
			if slices.Contains(unitKeysOf(def), key) {
				defs = append(defs, def)
			}
		}
		sort.SliceStable(defs, func(i, j int) bool {
			si, sj := sectionOrder[defs[i].Unit.SectionID], sectionOrder[defs[j].Unit.SectionID]
			if si != sj {
				return si < sj
			}
			return defs[i].Unit.ID < defs[j].Unit.ID
		})
		for _, def := range defs {
			addEdge(def.Unit.ID, note.Unit.ID, "resolves", excerptUnitQuote(def), evidenceBlockID(def), def.Unit.SectionID)
			break
		}
	}

	allIDs := make([]string, 0, len(keyToUnits))
	for key := range keyToUnits {
		allIDs = append(allIDs, key)
	}
	sort.Strings(allIDs)

	// 2) supersedes / qualifies / refutes between later and earlier sections.
	// Key on Scope + Aliases only (never broad LookupKeys), and link each later
	// unit to at most ONE most-recent earlier unit per relation.
	scopeKeyToUnits := map[string][]readingUnit{}
	for _, ru := range units {
		if ru.Unit.Kind == "note" {
			continue
		}
		for _, key := range unitScopeAliasKeys(ru) {
			scopeKeyToUnits[key] = append(scopeKeyToUnits[key], ru)
		}
	}
	for key := range scopeKeyToUnits {
		sort.SliceStable(scopeKeyToUnits[key], func(i, j int) bool {
			si, sj := sectionOrder[scopeKeyToUnits[key][i].Unit.SectionID], sectionOrder[scopeKeyToUnits[key][j].Unit.SectionID]
			if si != sj {
				return si < sj
			}
			return scopeKeyToUnits[key][i].Unit.ID < scopeKeyToUnits[key][j].Unit.ID
		})
	}
	scopeKeys := make([]string, 0, len(scopeKeyToUnits))
	for key := range scopeKeyToUnits {
		scopeKeys = append(scopeKeys, key)
	}
	sort.Strings(scopeKeys)
	const genericScopeKeyThreshold = 12
	linkedSupersedes := map[string]bool{}
	linkedRefutes := map[string]bool{}
	linkedQualifies := map[string]bool{}
	for _, key := range scopeKeys {
		list := scopeKeyToUnits[key]
		generic := len(list) > genericScopeKeyThreshold
		for j := 0; j < len(list); j++ {
			later := list[j]
			li := sectionOrder[later.Unit.SectionID]
			// supersedes: later definition/entry spec supersedes earlier same-kind unit.
			if !linkedSupersedes[later.Unit.ID] {
				for i := j - 1; i >= 0; i-- {
					earlier := list[i]
					if earlier.Unit.ID == later.Unit.ID || sectionOrder[earlier.Unit.SectionID] >= li {
						continue
					}
					supersedes := (later.Unit.Kind == "definition" && earlier.Unit.Kind == "definition") ||
						(later.Unit.Kind == "entry_spec" && (earlier.Unit.Kind == "entry_spec" || earlier.Unit.Kind == "rule")) ||
						(later.Unit.Kind == "rule" && earlier.Unit.Kind == "entry_spec")
					if !supersedes {
						continue
					}
					if addEdge(later.Unit.ID, earlier.Unit.ID, "supersedes", excerptUnitQuote(later), evidenceBlockID(later), later.Unit.SectionID) {
						linkedSupersedes[later.Unit.ID] = true
						break
					}
				}
			}
			if generic {
				continue
			}
			if !linkedRefutes[later.Unit.ID] && readingUnitRefutes(later) {
				for i := j - 1; i >= 0; i-- {
					earlier := list[i]
					if earlier.Unit.ID == later.Unit.ID || sectionOrder[earlier.Unit.SectionID] >= li {
						continue
					}
					if addEdge(later.Unit.ID, earlier.Unit.ID, "refutes", excerptUnitQuote(later), evidenceBlockID(later), later.Unit.SectionID) {
						linkedRefutes[later.Unit.ID] = true
						break
					}
				}
			}
			if !linkedQualifies[later.Unit.ID] && readingUnitQualifies(later) {
				for i := j - 1; i >= 0; i-- {
					earlier := list[i]
					if earlier.Unit.ID == later.Unit.ID || sectionOrder[earlier.Unit.SectionID] >= li {
						continue
					}
					if addEdge(later.Unit.ID, earlier.Unit.ID, "qualifies", excerptUnitQuote(later), evidenceBlockID(later), later.Unit.SectionID) {
						linkedQualifies[later.Unit.ID] = true
						break
					}
				}
			}
		}
	}

	// 3) foreshadows for fiction narrative units across sections.
	for _, key := range allIDs {
		list := keyToUnits[key]
		var narrative []readingUnit
		for _, ru := range list {
			if isNarrativeKind(ru.Unit.Kind) {
				narrative = append(narrative, ru)
			}
		}
		for i := 0; i+1 < len(narrative); i++ {
			earlier, later := narrative[i], narrative[i+1]
			if sectionOrder[later.Unit.SectionID] <= sectionOrder[earlier.Unit.SectionID] {
				continue
			}
			addEdge(earlier.Unit.ID, later.Unit.ID, "foreshadows", excerptUnitQuote(later), evidenceBlockID(later), later.Unit.SectionID)
		}
	}

	// 4) LLM-assisted reconciliation, cached by exact global input fingerprint.
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if b != nil && e != nil && e.Lib != nil {
		versions := make([]string, 0, len(units))
		for _, ru := range units {
			versions = append(versions, ru.Unit.ID+":"+ru.Version)
		}
		fp := readingHashJSON(struct {
			Versions   []string `json:"versions"`
			PromptHash string   `json:"prompt_hash"`
			ModelHash  string   `json:"model_hash"`
			Lens       string   `json:"lens"`
		}{
			Versions:   versions,
			PromptHash: readingPromptHash(e.Lib.Prompts, "reading_reconcile.md", readingReconcileFormat, readingReconcileSchema),
			ModelHash:  readingModelHash(e.Lib),
			Lens:       string(bookLens),
		})
		var resp reconcileLLMResponse
		cachePath := filepath.Join(readingDir(e.Lib, bookID, revID), "pass3-llm.json")
		var cached pass3LLMCache
		if err := readJSONFile(cachePath, &cached); err == nil && cached.Fingerprint == fp {
			resp = cached.Response
		} else {
			input := buildPass3Input(doc, units, lensBySection, bookLens)
			if _, err := b.chatWithSchema(ctx, "reading_reconcile.md", readingReconcileFormat, input, readingReconcileSchema, &resp); err != nil {
				return out, fmt.Errorf("pass3: %w", err)
			}
			if err := writeJSONAtomic(cachePath, pass3LLMCache{Fingerprint: fp, Response: resp}); err != nil {
				return out, err
			}
		}
		for _, d := range resp.Edges {
			fromID := strings.TrimSpace(firstNonEmpty(d.FromID, d.From))
			toID := strings.TrimSpace(firstNonEmpty(d.ToID, d.To))
			if _, ok := unitByID[fromID]; !ok {
				out.Notes = append(out.Notes, fmt.Sprintf("pass3 drop unknown from %q", fromID))
				continue
			}
			if _, ok := unitByID[toID]; !ok {
				out.Notes = append(out.Notes, fmt.Sprintf("pass3 drop unknown to %q", toID))
				continue
			}
			relation := strings.ToLower(strings.TrimSpace(d.Relation))
			switch relation {
			case "supersedes", "qualifies", "resolves", "refutes", "foreshadows":
			default:
				out.Notes = append(out.Notes, fmt.Sprintf("pass3 drop unsupported relation %q", relation))
				continue
			}
			quote := firstNonEmpty(d.Quote, d.EvidenceQuote)
			blockID := d.BlockID
			if !addEdge(fromID, toID, relation, quote, blockID, unitByID[fromID].Unit.SectionID) {
				out.Notes = append(out.Notes, fmt.Sprintf("pass3 drop unverifiable edge %s -%s-> %s", fromID, relation, toID))
			}
		}
		for _, note := range resp.Notes {
			if n := strings.TrimSpace(note); n != "" {
				out.Notes = append(out.Notes, n)
			}
		}
	}
	out.Notes = sortedUnique(out.Notes)
	return out, nil
}

func segmentSection(unitByID map[string]readingUnit, id string) string {
	if ru, ok := unitByID[id]; ok {
		return ru.Unit.SectionID
	}
	return ""
}

func anchorIDSet(anchors []model.Anchor) map[string]bool {
	out := make(map[string]bool, len(anchors))
	for _, a := range anchors {
		out[a.AnchorID] = true
	}
	return out
}

func evidenceBlockID(ru readingUnit) string {
	for _, b := range ru.Unit.Evidence {
		if b.BlockID != "" {
			return b.BlockID
		}
	}
	return ""
}

func buildPass3Input(doc *model.CanonicalDocument, units []readingUnit, lensBySection map[string]model.ReadingLens, bookLens model.ReadingLens) string {
	var sb strings.Builder
	sb.WriteString("Pass 3 向后全局对账（只追加证据边，不修改既有单元）\n")
	sb.WriteString("书名: " + doc.Book.Title + "\n")
	fmt.Fprintf(&sb, "book_lens=%s\n", bookLens)
	sb.WriteString("\n## 既有证据单元\n")
	for _, ru := range units {
		u := ru.Unit
		fmt.Fprintf(&sb, "- id=%s section=%s lens=%s kind=%s scope=%q epistemic=%s stance=%s\n  statement: %s\n  quote: %q\n",
			u.ID, u.SectionID, lensBySection[u.SectionID], u.Kind, u.Scope, u.EpistemicStatus, u.Voice.AuthorStance, u.Statement, ru.Quote)
		if u.StoryTimeOrder != 0 || u.NarrativeOrder != 0 {
			fmt.Fprintf(&sb, "  narrative_order=%d story_time_order=%d\n", u.NarrativeOrder, u.StoryTimeOrder)
		}
	}
	sb.WriteString("\n请仅输出经逐字引文核验的对账边：resolves（连接未解析引用/note 与显式定义）、supersedes（后文替代先前定义/条目）、qualifies（后文限定先前主张）、refutes（后文反驳先前主张）、foreshadows（仅叙事单元）。不得修改或删除任何单元。\n")
	return sb.String()
}

// ReadingAuditDiscrepancy is one evidence-backed semantic audit finding.
type ReadingAuditDiscrepancy struct {
	SectionID   string `json:"section_id,omitempty"`
	Kind        string `json:"kind"`
	UnitID      string `json:"unit_id,omitempty"`
	Description string `json:"description"`
	Quote       string `json:"quote"`
	BlockID     string `json:"block_id,omitempty"`
	AnchorID    string `json:"anchor_id,omitempty"`
}

// StructuralAuditIssue is one deterministic Pass 4 structural finding.
type StructuralAuditIssue struct {
	Kind      string `json:"kind"`
	Severity  string `json:"severity,omitempty"`
	SectionID string `json:"section_id,omitempty"`
	BlockID   string `json:"block_id,omitempty"`
	UnitID    string `json:"unit_id,omitempty"`
	EdgeID    string `json:"edge_id,omitempty"`
	AnchorID  string `json:"anchor_id,omitempty"`
	Message   string `json:"message"`
}

// ReadingAuditReport is the complete Pass 4 output persisted to audit.json.
type ReadingAuditReport struct {
	BookID                string                    `json:"book_id"`
	RevisionID            string                    `json:"revision_id"`
	StructuralIssues      []StructuralAuditIssue    `json:"structural_issues"`
	Discrepancies         []ReadingAuditDiscrepancy `json:"discrepancies"`
	SemanticDiscrepancies []ReadingAuditDiscrepancy `json:"semantic_discrepancies,omitempty"`
	AuditedSections       []string                  `json:"audited_sections,omitempty"`
	TargetedSections      []string                  `json:"targeted_sections,omitempty"`
	SampledSections       []string                  `json:"sampled_sections,omitempty"`
	EstimatedMissRate     float64                   `json:"estimated_miss_rate"`
	MissRateMethod        string                    `json:"miss_rate_method,omitempty"`
	Notes                 []string                  `json:"notes,omitempty"`
}

type auditDiscrepancyDraft struct {
	Kind        string `json:"kind"`
	UnitID      string `json:"unit_id"`
	Description string `json:"description"`
	Quote       string `json:"quote"`
	BlockID     string `json:"block_id"`
}

type auditLLMResponse struct {
	Discrepancies []auditDiscrepancyDraft `json:"discrepancies"`
	Notes         []string                `json:"notes"`
}

type auditSectionCache struct {
	SectionID     string                    `json:"section_id"`
	Fingerprint   string                    `json:"fingerprint"`
	Discrepancies []ReadingAuditDiscrepancy `json:"discrepancies"`
	Notes         []string                  `json:"notes,omitempty"`
}

var (
	enumParenRe  = regexp.MustCompile(`[\(（]\s*(\d+)\s*[\)）]`)
	enumLineRe   = regexp.MustCompile(`(?m)^\s*(\d+)\s*[.、:：)）]\s*`)
	totalCountRe = regexp.MustCompile(`(?:共|以下|如下|following|total)[^0-9]{0,6}(\d+)\s*(?:项|点|条|个|steps?|points?|items?)`)
)

func structuralAudit(doc *model.CanonicalDocument, units []readingUnit, edges []model.EvidenceEdge, anchors []model.Anchor) []StructuralAuditIssue {
	var issues []StructuralAuditIssue
	add := func(issue StructuralAuditIssue) {
		if issue.Severity == "" {
			issue.Severity = "warning"
		}
		issues = append(issues, issue)
	}
	blockMap := map[string]model.Block{}
	sectionMap := map[string]model.Section{}
	sectionBlocks := map[string]map[string]bool{}
	for _, sec := range doc.Sections {
		sectionMap[sec.SectionID] = sec
		set := map[string]bool{}
		for _, id := range sec.BlockIDs {
			set[id] = true
		}
		sectionBlocks[sec.SectionID] = set
	}
	for _, blk := range doc.Blocks {
		if _, dup := blockMap[blk.BlockID]; dup {
			add(StructuralAuditIssue{Kind: "duplicate_block", SectionID: blk.SectionID, BlockID: blk.BlockID, Message: "duplicate block id"})
		}
		blockMap[blk.BlockID] = blk
		if blk.SectionID == "" {
			add(StructuralAuditIssue{Kind: "unmapped_block", BlockID: blk.BlockID, Message: "block has no section id"})
		} else if sec, ok := sectionMap[blk.SectionID]; !ok {
			add(StructuralAuditIssue{Kind: "unmapped_block", SectionID: blk.SectionID, BlockID: blk.BlockID, Message: "block references unknown section"})
		} else if !sectionBlocks[sec.SectionID][blk.BlockID] {
			add(StructuralAuditIssue{Kind: "unmapped_block", SectionID: blk.SectionID, BlockID: blk.BlockID, Message: "block is not listed in section block ids"})
		}
	}
	footnoteMap := map[string]model.Block{}
	for _, fn := range doc.Footnotes {
		footnoteMap[fn.BlockID] = fn
		if _, exists := blockMap[fn.BlockID]; !exists {
			blockMap[fn.BlockID] = fn
		}
		if fn.SectionID != "" {
			if _, ok := sectionMap[fn.SectionID]; !ok {
				add(StructuralAuditIssue{Kind: "unmapped_block", SectionID: fn.SectionID, BlockID: fn.BlockID, Message: "footnote references unknown section"})
			}
		}
	}
	for _, sec := range doc.Sections {
		for _, id := range sec.BlockIDs {
			if _, ok := blockMap[id]; !ok {
				add(StructuralAuditIssue{Kind: "missing_block", SectionID: sec.SectionID, BlockID: id, Message: "section references missing block"})
			}
		}
	}
	for _, cov := range doc.Coverage {
		if cov.BlockID != "" {
			if _, ok := blockMap[cov.BlockID]; !ok {
				add(StructuralAuditIssue{Kind: "missing_block", SectionID: cov.SectionID, BlockID: cov.BlockID, Message: "coverage entry references missing block"})
			}
		}
	}
	// Footnote reference integrity.
	referencedFootnotes := map[string]bool{}
	scanRefs := func(blk model.Block) {
		for _, ref := range blk.FootnoteRefs {
			if strings.TrimSpace(ref.FootnoteID) == "" {
				add(StructuralAuditIssue{Kind: "dangling_footnote", SectionID: blk.SectionID, BlockID: blk.BlockID, Message: fmt.Sprintf("footnote ref %q has no target", ref.Label)})
				continue
			}
			referencedFootnotes[ref.FootnoteID] = true
			if _, ok := footnoteMap[ref.FootnoteID]; !ok {
				add(StructuralAuditIssue{Kind: "dangling_footnote", SectionID: blk.SectionID, BlockID: blk.BlockID, Message: fmt.Sprintf("footnote ref %q targets missing footnote %s", ref.Label, ref.FootnoteID)})
			}
		}
	}
	for _, blk := range doc.Blocks {
		scanRefs(blk)
	}
	for _, fn := range doc.Footnotes {
		if !referencedFootnotes[fn.BlockID] {
			add(StructuralAuditIssue{Kind: "dangling_footnote", SectionID: fn.SectionID, BlockID: fn.BlockID, Message: "footnote is not referenced by any block"})
		}
		scanRefs(fn)
	}
	// Invalid spans.
	for _, blk := range doc.Blocks {
		var issue string
		prevNormEnd := -1
		for _, sp := range blk.NormToRaw {
			if sp.NormStart < 0 || sp.NormEnd < sp.NormStart || sp.NormEnd > len(blk.NormText) ||
				sp.RawStart < 0 || sp.RawEnd < sp.RawStart || sp.RawEnd > len(blk.RawText) ||
				sp.NormStart < prevNormEnd {
				issue = fmt.Sprintf("invalid span [norm %d:%d raw %d:%d] for norm len %d raw len %d", sp.NormStart, sp.NormEnd, sp.RawStart, sp.RawEnd, len(blk.NormText), len(blk.RawText))
				break
			}
			prevNormEnd = sp.NormEnd
		}
		if issue != "" {
			add(StructuralAuditIssue{Kind: "invalid_span", SectionID: blk.SectionID, BlockID: blk.BlockID, Message: issue})
		}
	}
	// Missing numbered items.
	checkNumbered := func(sectionID, blockID, text string) {
		if strings.TrimSpace(text) == "" {
			return
		}
		numSet := map[int]bool{}
		for _, m := range enumParenRe.FindAllStringSubmatch(text, -1) {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				numSet[n] = true
			}
		}
		for _, m := range enumLineRe.FindAllStringSubmatch(text, -1) {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				numSet[n] = true
			}
		}
		if len(numSet) == 0 {
			return
		}
		maxN := 0
		for n := range numSet {
			if n > maxN {
				maxN = n
			}
		}
		var missing []int
		for n := 1; n <= maxN; n++ {
			if !numSet[n] {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			add(StructuralAuditIssue{Kind: "missing_numbered_item", SectionID: sectionID, BlockID: blockID, Message: fmt.Sprintf("numbered list is missing items %v", missing)})
		}
		if m := totalCountRe.FindStringSubmatch(text); len(m) == 2 {
			if total, err := strconv.Atoi(m[1]); err == nil && total > len(numSet) {
				add(StructuralAuditIssue{Kind: "missing_numbered_item", SectionID: sectionID, BlockID: blockID, Message: fmt.Sprintf("text announces %d items but only %d numbered markers were found", total, len(numSet))})
			}
		}
	}
	for _, blk := range doc.Blocks {
		checkNumbered(blk.SectionID, blk.BlockID, blk.RawText)
	}
	for _, fn := range doc.Footnotes {
		checkNumbered(fn.SectionID, fn.BlockID, fn.RawText)
	}

	// Unit and edge link integrity.
	anchorMap := map[string]model.Anchor{}
	for _, a := range anchors {
		anchorMap[a.AnchorID] = a
		if !anchor.VerifyAnchor(doc, a) {
			add(StructuralAuditIssue{Kind: "broken_anchor_link", SectionID: a.SectionID, BlockID: a.BlockID, AnchorID: a.AnchorID, Message: "anchor failed verbatim verification"})
		}
	}
	unitKinds := map[string]string{}
	for _, ru := range units {
		u := ru.Unit
		if u.ID == "" {
			add(StructuralAuditIssue{Kind: "broken_unit_link", SectionID: u.SectionID, Message: "unit has empty id"})
			continue
		}
		if _, dup := unitKinds[u.ID]; dup {
			add(StructuralAuditIssue{Kind: "broken_unit_link", SectionID: u.SectionID, UnitID: u.ID, Message: "duplicate unit id"})
		}
		unitKinds[u.ID] = u.Kind
		if !model.ValidUnitKind(u.Kind) {
			add(StructuralAuditIssue{Kind: "broken_unit_link", SectionID: u.SectionID, UnitID: u.ID, Message: fmt.Sprintf("invalid unit kind %q", u.Kind)})
		}
		if u.SectionID != "" {
			if _, ok := sectionMap[u.SectionID]; !ok {
				add(StructuralAuditIssue{Kind: "broken_unit_link", SectionID: u.SectionID, UnitID: u.ID, Message: "unit references unknown section"})
			}
		}
		if u.EpistemicStatus != "" && u.EpistemicStatus != "fact_grounded" && u.EpistemicStatus != "hypothesis" && u.EpistemicStatus != "contested" {
			add(StructuralAuditIssue{Kind: "broken_unit_link", SectionID: u.SectionID, UnitID: u.ID, Message: fmt.Sprintf("invalid epistemic status %q", u.EpistemicStatus)})
		}
		if u.SupportLogic != "" && u.SupportLogic != "all" && u.SupportLogic != "any" {
			add(StructuralAuditIssue{Kind: "broken_unit_link", SectionID: u.SectionID, UnitID: u.ID, Message: fmt.Sprintf("invalid support logic %q", u.SupportLogic)})
		}
		if len(u.Evidence) == 0 {
			add(StructuralAuditIssue{Kind: "broken_unit_link", SectionID: u.SectionID, UnitID: u.ID, Message: "unit has no evidence binding"})
		}
		for _, bind := range u.Evidence {
			if bind.AnchorID == "" && bind.QRefID == "" && bind.BlockID == "" {
				add(StructuralAuditIssue{Kind: "broken_unit_link", SectionID: u.SectionID, UnitID: u.ID, Message: "empty evidence binding"})
			}
			if bind.AnchorID != "" {
				if _, ok := anchorMap[bind.AnchorID]; !ok {
					add(StructuralAuditIssue{Kind: "broken_anchor_link", SectionID: u.SectionID, UnitID: u.ID, AnchorID: bind.AnchorID, Message: "unit references missing anchor"})
				}
			}
			if bind.BlockID != "" {
				if _, ok := blockMap[bind.BlockID]; !ok {
					add(StructuralAuditIssue{Kind: "broken_unit_link", SectionID: u.SectionID, UnitID: u.ID, BlockID: bind.BlockID, Message: "unit evidence references missing block"})
				}
			}
		}
		for _, q := range u.Qualifiers {
			if q.UnitID != "" {
				if _, ok := unitKinds[q.UnitID]; !ok {
					// Qualifier targets may appear later in the slice; checked below.
					_ = q
				}
			}
		}
	}
	knownUnitIDs := map[string]bool{}
	for id := range unitKinds {
		knownUnitIDs[id] = true
	}
	for _, ru := range units {
		for _, q := range ru.Unit.Qualifiers {
			if q.UnitID != "" && !knownUnitIDs[q.UnitID] {
				add(StructuralAuditIssue{Kind: "broken_unit_link", SectionID: ru.Unit.SectionID, UnitID: ru.Unit.ID, Message: fmt.Sprintf("qualifier references missing unit %s", q.UnitID)})
			}
		}
	}
	edgeSeen := map[string]bool{}
	for _, e := range edges {
		if e.ID == "" {
			add(StructuralAuditIssue{Kind: "broken_edge_link", Message: "edge has empty id"})
			continue
		}
		if edgeSeen[e.ID] {
			add(StructuralAuditIssue{Kind: "broken_edge_link", EdgeID: e.ID, Message: "duplicate edge id"})
		}
		edgeSeen[e.ID] = true
		fromKind, okFrom := unitKinds[e.FromID]
		toKind, okTo := unitKinds[e.ToID]
		if !okFrom || !okTo {
			add(StructuralAuditIssue{Kind: "broken_edge_link", EdgeID: e.ID, Message: fmt.Sprintf("edge endpoints missing (%s -> %s)", e.FromID, e.ToID)})
		} else if err := model.ValidateEdge(fromKind, e.Relation, toKind); err != nil {
			add(StructuralAuditIssue{Kind: "invalid_edge", EdgeID: e.ID, Message: err.Error()})
		}
		if len(e.Evidence) == 0 {
			add(StructuralAuditIssue{Kind: "broken_edge_link", EdgeID: e.ID, Message: "edge has no evidence binding"})
		}
		for _, bind := range e.Evidence {
			if bind.AnchorID != "" {
				if _, ok := anchorMap[bind.AnchorID]; !ok {
					add(StructuralAuditIssue{Kind: "broken_anchor_link", EdgeID: e.ID, AnchorID: bind.AnchorID, Message: "edge references missing anchor"})
				}
			}
		}
	}
	sortStructuralIssues(issues)
	return issues
}

func sortStructuralIssues(issues []StructuralAuditIssue) {
	sort.SliceStable(issues, func(i, j int) bool {
		a, b := issues[i], issues[j]
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.SectionID != b.SectionID {
			return a.SectionID < b.SectionID
		}
		if a.BlockID != b.BlockID {
			return a.BlockID < b.BlockID
		}
		if a.UnitID != b.UnitID {
			return a.UnitID < b.UnitID
		}
		if a.EdgeID != b.EdgeID {
			return a.EdgeID < b.EdgeID
		}
		return a.Message < b.Message
	})
}

func semanticAuditRisk(sectionText string, units []readingUnit, lens model.ReadingLens) bool {
	if containsAnyMarker(sectionText, []string{"not ", "never", "no ", "except", "unless", "only ", "but ", "however", "although", "despite", "at least", "at most", "不", "并非", "没有", "未", "除非", "仅", "只", "除了", "但是", "然而", "不过", "相反", "至少", "最多", "例外"}) {
		return true
	}
	if lens == model.LensReference && containsAnyMarker(sectionText, []string{"version", "edition", "except", "版本", "例外", "适用", "修订"}) {
		return true
	}
	for _, ru := range units {
		if ru.Unit.Kind == "qualification" || ru.Unit.Kind == "counterargument" || len(ru.Unit.Qualifiers) > 0 {
			return true
		}
		switch strings.ToLower(string(ru.Unit.Voice.AuthorStance)) {
		case "report", "refute", "ironic", "uncertain":
			return true
		}
		if containsAnyMarker(ru.Unit.Statement+" "+ru.Quote, []string{"not ", "never", "except", "unless", "并非", "不是", "错误", "例外", "反驳", "推翻"}) {
			return true
		}
	}
	return false
}

func buildAuditInput(doc *model.CanonicalDocument, sec model.Section, lens model.ReadingLens, units []readingUnit) string {
	var sb strings.Builder
	sb.WriteString("Pass 4 独立语义审计：先阅读原始段落，再与已抽取单元比较，只报告有逐字证据的差异。\n")
	sb.WriteString("书名: " + doc.Book.Title + "\n")
	fmt.Fprintf(&sb, "章节: seq=%d title=%s lens=%s zone=%s\n", sec.Seq, sec.Title, lens, sec.Zone)
	sb.WriteString("\n## 原始段落（先读）\n")
	sb.WriteString(sectionSourceText(doc, sec))
	sb.WriteString("\n## 已抽取单元（后对照）\n")
	for _, ru := range units {
		u := ru.Unit
		fmt.Fprintf(&sb, "- id=%s kind=%s scope=%q epistemic=%s stance=%s\n  statement: %s\n  quote: %q\n",
			u.ID, u.Kind, u.Scope, u.EpistemicStatus, u.Voice.AuthorStance, u.Statement, ru.Quote)
		if len(u.Qualifiers) > 0 {
			var parts []string
			for _, q := range u.Qualifiers {
				parts = append(parts, q.Text)
			}
			sb.WriteString("  qualifiers: " + strings.Join(parts, "; ") + "\n")
		}
	}
	return sb.String()
}

func auditSectionFingerprint(lib *library.Library, doc *model.CanonicalDocument, sec model.Section, lens model.ReadingLens, units []readingUnit) string {
	type raw struct {
		BlockID string `json:"block_id"`
		Kind    string `json:"kind"`
		Hash    string `json:"hash"`
	}
	body, footnotes := sectionBlocks(doc, sec.SectionID)
	var rawBlocks []raw
	for _, blk := range body {
		rawBlocks = append(rawBlocks, raw{BlockID: blk.BlockID, Kind: string(blk.Kind), Hash: readingHashJSON(blk.RawText)})
	}
	for _, fn := range footnotes {
		rawBlocks = append(rawBlocks, raw{BlockID: fn.BlockID, Kind: string(fn.Kind), Hash: readingHashJSON(fn.RawText)})
	}
	versions := make([]string, 0, len(units))
	for _, ru := range units {
		versions = append(versions, ru.Unit.ID+":"+ru.Version)
	}
	return readingHashJSON(struct {
		SectionID       string   `json:"section_id"`
		Zone            string   `json:"zone"`
		Contributor     string   `json:"contributor"`
		ContributorRole string   `json:"contributor_role"`
		Lens            string   `json:"lens"`
		Raw             []raw    `json:"raw"`
		UnitVersions    []string `json:"unit_versions"`
		PromptHash      string   `json:"prompt_hash"`
		ModelHash       string   `json:"model_hash"`
	}{
		SectionID: sec.SectionID, Zone: sec.Zone, Contributor: sec.Contributor,
		ContributorRole: sec.ContributorRole, Lens: string(lens), Raw: rawBlocks,
		UnitVersions: versions,
		PromptHash:   readingPromptHash(lib.Prompts, "reading_audit.md", readingAuditFormat, readingAuditSchema),
		ModelHash:    readingModelHash(lib),
	})
}

func (e *Engine) runPass4Audit(ctx context.Context, b *build, doc *model.CanonicalDocument, units []readingUnit, edges []model.EvidenceEdge, lensBySection map[string]model.ReadingLens, stateBudget int, states []*sectionReadingState, anchors []model.Anchor) (*ReadingAuditReport, error) {
	bookID := doc.Book.BookID
	revID := readingRevision(doc)
	dir := readingDir(e.Lib, bookID, revID)
	report := &ReadingAuditReport{
		BookID: bookID, RevisionID: revID,
		StructuralIssues: structuralAudit(doc, units, edges, anchors),
		MissRateMethod:   "unverified-to-verified discrepancy ratio on deterministic low-risk sample",
	}
	unitsBySection := map[string][]readingUnit{}
	for _, ru := range units {
		unitsBySection[ru.Unit.SectionID] = append(unitsBySection[ru.Unit.SectionID], ru)
	}
	// Sections touched by cross-section reconciliation edges are high-risk
	// distant-revision targets.
	distant := map[string]bool{}
	for _, e := range edges {
		switch e.Relation {
		case "qualifies", "refutes", "supersedes", "resolves", "foreshadows":
			distant[sectionOfUnit(units, e.FromID)] = true
			distant[sectionOfUnit(units, e.ToID)] = true
		}
	}
	var targeted, lowRisk []model.Section
	for _, sec := range eligibleReadingSections(doc) {
		text := sectionPlainText(doc, sec)
		lens := lensBySection[sec.SectionID]
		if distant[sec.SectionID] || semanticAuditRisk(text, unitsBySection[sec.SectionID], lens) {
			targeted = append(targeted, sec)
		} else if !isHeadingOnlySection(doc, sec) {
			lowRisk = append(lowRisk, sec)
		}
	}
	// Deterministic sample of low-risk sections ordered by stable hash of id.
	sort.SliceStable(lowRisk, func(i, j int) bool {
		hi, hj := readingHashJSON(lowRisk[i].SectionID), readingHashJSON(lowRisk[j].SectionID)
		if hi != hj {
			return hi < hj
		}
		return lowRisk[i].SectionID < lowRisk[j].SectionID
	})
	sampleN := 0
	if len(lowRisk) > 0 {
		sampleN = max(1, len(lowRisk)/5)
		if sampleN > 3 {
			sampleN = 3
		}
		if sampleN > len(lowRisk) {
			sampleN = len(lowRisk)
		}
	}
	sampled := lowRisk[:sampleN]
	sampledSet := map[string]bool{}
	for _, sec := range sampled {
		sampledSet[sec.SectionID] = true
		report.SampledSections = append(report.SampledSections, sec.SectionID)
	}
	targetedSet := map[string]bool{}
	for _, sec := range targeted {
		targetedSet[sec.SectionID] = true
		report.TargetedSections = append(report.TargetedSections, sec.SectionID)
	}
	toAudit := map[string]bool{}
	for id := range targetedSet {
		toAudit[id] = true
	}
	for id := range sampledSet {
		toAudit[id] = true
	}
	var auditAnchors []model.Anchor
	anchorSeen := anchorIDSet(anchors)
	var discrepancyNotes []string
	sampledDiscrepancyCount := 0
	sectionOrder := map[string]int{}
	for i, sec := range doc.Sections {
		sectionOrder[sec.SectionID] = i
	}
	var audited []model.Section
	for _, sec := range eligibleReadingSections(doc) {
		if toAudit[sec.SectionID] {
			audited = append(audited, sec)
		}
	}
	if len(audited) == 0 {
		report.Discrepancies = []ReadingAuditDiscrepancy{}
		report.SemanticDiscrepancies = []ReadingAuditDiscrepancy{}
		emitReadingProgress(b, "语义审计", 1, 1, "无需语义审计")
	} else if err := os.MkdirAll(filepath.Join(dir, "audit-sections"), 0o755); err != nil {
		return nil, err
	} else {
		emitReadingProgress(b, "语义审计", 0, len(audited), "开始语义审计")
	}
	for idx, sec := range audited {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		lens := lensBySection[sec.SectionID]
		secUnits := unitsBySection[sec.SectionID]
		fp := auditSectionFingerprint(e.Lib, doc, sec, lens, secUnits)
		cachePath := filepath.Join(dir, "audit-sections", sec.SectionID+".json")
		var cached auditSectionCache
		var discrepancies []ReadingAuditDiscrepancy
		var notes []string
		reused := false
		if err := readJSONFile(cachePath, &cached); err == nil && cached.Fingerprint == fp && cached.SectionID == sec.SectionID {
			discrepancies = cached.Discrepancies
			notes = cached.Notes
			reused = true
		}
		if !reused {
			if b == nil {
				return nil, errors.New("pass4 audit: missing build context")
			}
			input := buildAuditInput(doc, sec, lens, secUnits)
			var resp auditLLMResponse
			if _, err := b.chatWithSchema(ctx, "reading_audit.md", readingAuditFormat, input, readingAuditSchema, &resp); err != nil {
				return nil, fmt.Errorf("pass4 audit %s: %w", sec.SectionID, err)
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			blockSet := sectionBlockIDSet(doc, sec.SectionID)
			unitIDs := map[string]bool{}
			for _, ru := range secUnits {
				unitIDs[ru.Unit.ID] = true
			}
			seen := map[string]bool{}
			for _, d := range resp.Discrepancies {
				desc := strings.TrimSpace(d.Description)
				quote := strings.TrimSpace(d.Quote)
				if desc == "" || quote == "" {
					continue
				}
				kind := strings.ToLower(strings.TrimSpace(d.Kind))
				switch kind {
				case "omission", "negation", "qualifier", "stance", "exception", "distant_revision", "nuance":
				default:
					kind = "nuance"
				}
				// Evidence-backed only: drop any discrepancy whose quote does
				// not project verbatim in this section.
				a, _, err := anchor.MintAnchorChecked(doc, sec.SectionID, quote)
				if err != nil || a == nil {
					notes = append(notes, "dropped unverified audit discrepancy: "+clipRunes(quote, 60))
					continue
				}
				blockID := strings.TrimSpace(d.BlockID)
				if !blockSet[blockID] {
					blockID = a.BlockID
				}
				unitID := strings.TrimSpace(d.UnitID)
				if unitID != "" && !unitIDs[unitID] {
					unitID = ""
				}
				key := kind + "\x00" + quote + "\x00" + desc
				if seen[key] {
					continue
				}
				seen[key] = true
				discrepancies = append(discrepancies, ReadingAuditDiscrepancy{
					SectionID: sec.SectionID, Kind: kind, UnitID: unitID, Description: desc,
					Quote: quote, BlockID: blockID, AnchorID: a.AnchorID,
				})
			}
			for _, n := range resp.Notes {
				if n = strings.TrimSpace(n); n != "" {
					notes = append(notes, n)
				}
			}
			notes = sortedUnique(notes)
			discrepancies = sortedDiscrepancies(discrepancies)
			if err := writeJSONAtomic(cachePath, auditSectionCache{SectionID: sec.SectionID, Fingerprint: fp, Discrepancies: discrepancies, Notes: notes}); err != nil {
				return nil, err
			}
		}
		report.AuditedSections = append(report.AuditedSections, sec.SectionID)
		if targetedSet[sec.SectionID] {
			// targeted placement continues below
		}
		for _, d := range discrepancies {
			report.Discrepancies = append(report.Discrepancies, d)
			discrepancyNotes = append(discrepancyNotes, d.SectionID+":"+d.Kind)
			if sampledSet[sec.SectionID] {
				sampledDiscrepancyCount++
			}
			if d.Quote != "" {
				if a, _, err := anchor.MintAnchorChecked(doc, sec.SectionID, d.Quote); err == nil && a != nil {
					auditAnchors = appendAnchorUnique(auditAnchors, anchorSeen, *a)
				}
			}
		}
		for _, n := range notes {
			report.Notes = append(report.Notes, sec.SectionID+": "+n)
		}
		emitReadingProgress(b, "语义审计", idx+1, len(audited), sec.SectionID)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(report.AuditedSections, func(i, j int) bool {
		return sectionOrder[report.AuditedSections[i]] < sectionOrder[report.AuditedSections[j]]
	})
	sort.SliceStable(report.Discrepancies, func(i, j int) bool {
		si, sj := sectionOrder[report.Discrepancies[i].SectionID], sectionOrder[report.Discrepancies[j].SectionID]
		if si != sj {
			return si < sj
		}
		if report.Discrepancies[i].Kind != report.Discrepancies[j].Kind {
			return report.Discrepancies[i].Kind < report.Discrepancies[j].Kind
		}
		return report.Discrepancies[i].Quote < report.Discrepancies[j].Quote
	})
	report.SemanticDiscrepancies = slices.Clone(report.Discrepancies)
	if len(sampled) > 0 {
		report.EstimatedMissRate = float64(sampledDiscrepancyCount) / float64(len(sampled))
	} else {
		report.EstimatedMissRate = -1
		report.MissRateMethod = "not estimable: no low-risk sections sampled"
	}
	report.Notes = sortedUnique(report.Notes)
	if e.Meta != nil && len(auditAnchors) > 0 {
		if err := e.Meta.SaveAnchors(ctx, auditAnchors); err != nil {
			return nil, err
		}
	}
	if err := writeJSONAtomic(filepath.Join(dir, "audit.json"), report); err != nil {
		return nil, err
	}
	_ = stateBudget
	_ = states
	return report, nil
}

func sectionOfUnit(units []readingUnit, id string) string {
	for _, ru := range units {
		if ru.Unit.ID == id {
			return ru.Unit.SectionID
		}
	}
	return ""
}

func sortedDiscrepancies(in []ReadingAuditDiscrepancy) []ReadingAuditDiscrepancy {
	out := slices.Clone(in)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Quote != out[j].Quote {
			return out[i].Quote < out[j].Quote
		}
		return out[i].Description < out[j].Description
	})
	return out
}

// LoadBookAudit reads the persisted Pass 4 report (audit.json) for a revision.
func LoadBookAudit(lib *library.Library, bookID, revID string) (*ReadingAuditReport, error) {
	if lib == nil {
		return nil, errors.New("load audit: nil library")
	}
	path := filepath.Join(readingDir(lib, bookID, revID), "audit.json")
	var report ReadingAuditReport
	if err := readJSONFile(path, &report); err != nil {
		return nil, err
	}
	if report.Discrepancies == nil && len(report.SemanticDiscrepancies) > 0 {
		report.Discrepancies = report.SemanticDiscrepancies
	}
	if report.SemanticDiscrepancies == nil {
		report.SemanticDiscrepancies = report.Discrepancies
	}
	return &report, nil
}
