package model

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"time"
)

// Reading lenses are independent of the single library profile.
type ReadingLens = string

const (
	LensExpository ReadingLens = "expository"
	LensPractical  ReadingLens = "practical"
	LensFiction    ReadingLens = "fiction"
	LensHistory    ReadingLens = "history"
	LensAnthology  ReadingLens = "anthology"
	LensReference  ReadingLens = "reference"
)

func ValidReadingLens(lens string) bool {
	switch lens {
	case LensExpository, LensPractical, LensFiction, LensHistory, LensAnthology, LensReference:
		return true
	}
	return false
}

type SectionLensOverride struct {
	SectionID     string      `json:"section_id,omitempty" yaml:"section_id,omitempty"`
	HeadingPrefix string      `json:"heading_prefix,omitempty" yaml:"heading_prefix,omitempty"`
	Lens          ReadingLens `json:"lens" yaml:"lens"`
}

// MintPersistentID frames each part by byte length, so delimiters in source
// text cannot turn different sequences of identity fields into the same ID.
func MintPersistentID(prefix string, parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		fmt.Fprintf(h, "%d:%s", len(part), part)
	}
	return fmt.Sprintf("%s_%x", prefix, h.Sum(nil)[:16])
}

func ValidUnitKind(kind string) bool {
	switch kind {
	case "claim", "definition", "premise", "evidence", "qualification", "counterargument", "open_question", "event", "character_state", "motif", "rule", "entry_spec", "note":
		return true
	}
	return false
}

// ValidateEdge checks the directed relation, not its evidential support.
func ValidateEdge(fromKind, relation, toKind string) error {
	if !ValidUnitKind(fromKind) || !ValidUnitKind(toKind) {
		return fmt.Errorf("unknown unit kind in %s -> %s", fromKind, toKind)
	}
	narrative := func(k string) bool { return k == "event" || k == "motif" || k == "character_state" }
	var ok bool
	switch relation {
	case "defines":
		ok = fromKind == "definition" || fromKind == "entry_spec"
	case "answers":
		ok = toKind == "open_question" && fromKind != "open_question"
	case "supports", "refutes":
		ok = fromKind != "open_question" && (toKind == "claim" || toKind == "premise" || toKind == "rule" || toKind == "counterargument" || toKind == "definition" || toKind == "entry_spec")
	case "qualifies":
		ok = (fromKind == "qualification" || fromKind == "rule" || fromKind == "entry_spec" || fromKind == "claim") && toKind != "open_question"
	case "supersedes":
		ok = fromKind == toKind || (fromKind == "rule" && toKind == "entry_spec") || (fromKind == "entry_spec" && toKind == "rule")
	case "resolves":
		ok = fromKind != "open_question" && (toKind == "open_question" || toKind == "note" || narrative(toKind))
	case "foreshadows":
		ok = narrative(fromKind) && narrative(toKind)
	case "cites", "cross_ref":
		ok = true
	default:
		return fmt.Errorf("unknown evidence relation %q", relation)
	}
	if !ok {
		return fmt.Errorf("invalid evidence edge %s -%s-> %s", fromKind, relation, toKind)
	}
	return nil
}

type VoiceProvenance struct {
	Contributor     string       `json:"contributor,omitempty"`
	ContributorRole string       `json:"contributor_role,omitempty"`
	QuotedSpeaker   string       `json:"quoted_speaker,omitempty"`
	Character       string       `json:"character,omitempty"`
	Narrator        string       `json:"narrator,omitempty"`
	AuthorStance    AuthorStance `json:"author_stance,omitempty"`
}

type EvidenceBind struct {
	AnchorID string `json:"anchor_id,omitempty"`
	QRefID   string `json:"qref_id,omitempty"`
	BlockID  string `json:"block_id,omitempty"`
	Role     string `json:"role"`
	Required bool   `json:"required"`
}

type QualifierRef struct {
	Text     string         `json:"text,omitempty"`
	UnitID   string         `json:"unit_id,omitempty"`
	Evidence []EvidenceBind `json:"evidence,omitempty"`
}

type EvidenceUnit struct {
	ID              string          `json:"id"`
	BookID          string          `json:"book_id"`
	RevisionID      string          `json:"revision_id"`
	SectionID       string          `json:"section_id"`
	Kind            string          `json:"kind"`
	Scope           string          `json:"scope"`
	Voice           VoiceProvenance `json:"voice"`
	Statement       string          `json:"statement"`
	Qualifiers      []QualifierRef  `json:"qualifiers,omitempty"`
	Evidence        []EvidenceBind  `json:"evidence"`
	SupportLogic    string          `json:"support_logic"`
	EpistemicStatus string          `json:"epistemic_status"`
	StoryTimeOrder  int             `json:"story_time_order,omitempty"`
	NarrativeOrder  int             `json:"narrative_order,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
}

type EvidenceEdge struct {
	ID         string         `json:"id"`
	BookID     string         `json:"book_id"`
	RevisionID string         `json:"revision_id"`
	FromID     string         `json:"from_id"`
	Relation   string         `json:"relation"`
	ToID       string         `json:"to_id"`
	Evidence   []EvidenceBind `json:"evidence"`
	Status     string         `json:"status"`
}

type AttributionSnapshot struct {
	Zone            string    `json:"zone"`
	Contributor     string    `json:"contributor"`
	ContributorRole string    `json:"contributor_role"`
	BlockKind       BlockKind `json:"block_kind"`
	RefByBlockID    string    `json:"ref_by_block_id"`
}

func (a AttributionSnapshot) Equal(other AttributionSnapshot) bool { return a == other }

type SupportAndAttributionStatus struct {
	Status                  string               `json:"status"`
	AttributionDrift        bool                 `json:"attribution_drift"`
	OldAttribution          *AttributionSnapshot `json:"old_attribution,omitempty"`
	NewAttribution          *AttributionSnapshot `json:"new_attribution,omitempty"`
	MissingRequiredEvidence []string             `json:"missing_required_evidence,omitempty"`
	LogicMode               string               `json:"logic_mode"`
}

type CoverageAndChannelStatus struct {
	Parsed         bool     `json:"parsed"`
	LexicalIndexed bool     `json:"lexical_indexed"`
	VectorIndexed  bool     `json:"vector_indexed"`
	Interpreted    bool     `json:"interpreted"`
	Citable        bool     `json:"citable"`
	IndexOnly      bool     `json:"index_only"`
	UncoveredScope []string `json:"uncovered_scope,omitempty"`
}

type ApplicabilityAndComparabilityStatus struct {
	State             string `json:"state"`
	Reason            string `json:"reason,omitempty"`
	CounterpartBookID string `json:"counterpart_book_id,omitempty"`
}

type PublicationStatus struct {
	Published    bool   `json:"published"`
	WikiSlug     string `json:"wiki_slug,omitempty"`
	HubSlug      string `json:"hub_slug,omitempty"`
	BacklinkRole string `json:"backlink_role,omitempty"`
}

type FiveDimStatus struct {
	Anchor        AnchorStatus                        `json:"anchor"`
	Support       SupportAndAttributionStatus         `json:"support"`
	Coverage      CoverageAndChannelStatus            `json:"coverage"`
	Applicability ApplicabilityAndComparabilityStatus `json:"applicability"`
	Publication   PublicationStatus                   `json:"publication"`
}

type ScopeDisplayContext struct {
	Question       string   `json:"question,omitempty"`
	RevisionID     string   `json:"revision_id,omitempty"`
	Scope          string   `json:"scope,omitempty"`
	UncoveredItems []string `json:"uncovered_items,omitempty"`
}

type ReaderDisplayBadge struct {
	Group string `json:"group"`
	Label string `json:"label"`
}

type BookXRay struct {
	BookID                   string   `json:"book_id"`
	RevisionID               string   `json:"revision_id"`
	SuggestedPrimaryLens     string   `json:"suggested_primary_lens,omitempty"`
	SuggestedSecondaryLenses []string `json:"suggested_secondary_lenses,omitempty"`
	Outline                  []string `json:"outline,omitempty"`
	Questions                []string `json:"questions,omitempty"`
	Hypotheses               []string `json:"hypotheses,omitempty"`
}

type BookMindmap struct {
	BookID     string        `json:"book_id"`
	RevisionID string        `json:"revision_id"`
	Title      string        `json:"title"`
	Lens       string        `json:"lens,omitempty"`
	Nodes      []MindmapNode `json:"nodes"`
	Edges      []MindmapEdge `json:"edges"`
}

type MindmapNode struct {
	ID        string             `json:"id"`
	ParentID  string             `json:"parent_id,omitempty"`
	Title     string             `json:"title"`
	NodeKind  string             `json:"node_kind"`
	SectionID string             `json:"section_id,omitempty"`
	UnitIDs   []string           `json:"unit_ids,omitempty"`
	AnchorIDs []string           `json:"anchor_ids,omitempty"`
	WikiSlug  string             `json:"wiki_slug,omitempty"`
	Status    FiveDimStatus      `json:"status"`
	Display   ReaderDisplayBadge `json:"display"`
}

type MindmapEdge struct {
	ID        string   `json:"id"`
	FromID    string   `json:"from_id"`
	ToID      string   `json:"to_id"`
	Relation  string   `json:"relation"`
	AnchorIDs []string `json:"anchor_ids,omitempty"`
}

type BookMatrix struct {
	BookID     string       `json:"book_id"`
	RevisionID string       `json:"revision_id"`
	Title      string       `json:"title"`
	Lens       string       `json:"lens,omitempty"`
	Rows       []string     `json:"rows"`
	Columns    []string     `json:"columns"`
	Cells      []MatrixCell `json:"cells"`
}

type MatrixCell struct {
	RowKey    string              `json:"row_key"`
	ColKey    string              `json:"col_key"`
	Text      string              `json:"text,omitempty"`
	UnitIDs   []string            `json:"unit_ids,omitempty"`
	AnchorIDs []string            `json:"anchor_ids,omitempty"`
	WikiSlug  string              `json:"wiki_slug,omitempty"`
	Status    FiveDimStatus       `json:"status"`
	Display   ReaderDisplayBadge  `json:"display"`
	ScopeNote ScopeDisplayContext `json:"scope_note"`
}

type PagePartitionManifest struct {
	BookID     string               `json:"book_id"`
	RevisionID string               `json:"revision_id"`
	Entries    []PagePartitionEntry `json:"entries"`
}

type PagePartitionEntry struct {
	PartitionID string   `json:"partition_id"`
	SubpageNum  int      `json:"subpage_num"`
	Slug        string   `json:"slug"`
	Title       string   `json:"title"`
	SectionIDs  []string `json:"section_ids"`
	AnchorIDs   []string `json:"anchor_ids"`
	Retired     bool     `json:"retired"`
}

// SynthesizeReaderDisplay prioritizes loss of a citation and unresolved review
// over a positive judgment. Publication never determines evidence quality.
func SynthesizeReaderDisplay(s FiveDimStatus, ctx ScopeDisplayContext) ReaderDisplayBadge {
	support, c := s.Support, s.Coverage
	review := ReaderDisplayBadge{"needs_review", "待核对"}
	unexamined := ReaderDisplayBadge{"unexamined_or_lexical_only", "尚未深读 / 仅词法"}
	switch {
	case s.Anchor == AnchorOrphaned:
		return ReaderDisplayBadge{"citation_missing", "引用缺失"}
	case s.Anchor == AnchorNeedsReview || support.AttributionDrift || support.Status == "attribution_review" || support.Status == "suspended" || (len(support.MissingRequiredEvidence) > 0 && support.LogicMode != "any"):
		return review
	case s.Applicability.State == "not_applicable" || s.Applicability.State == "incommensurable":
		label := "不适用 / 不可通约"
		if s.Applicability.Reason != "" {
			label += "（" + s.Applicability.Reason + "）"
		}
		return ReaderDisplayBadge{"not_applicable_or_incommensurable", label}
	case !c.Interpreted && (c.IndexOnly || c.Parsed || c.LexicalIndexed || c.VectorIndexed):
		return unexamined
	case s.Anchor == AnchorActive:
		if support.Status == "supported" {
			return ReaderDisplayBadge{"verified_evidence", "可核验依据"}
		}
		return review
	case support.Status == "supported":
		return ReaderDisplayBadge{"citation_missing", "引用缺失"}
	case c.Interpreted && !c.Citable && (ctx.Question != "" || ctx.Scope != ""):
		parts := []string{}
		if ctx.Question != "" {
			parts = append(parts, "问题："+ctx.Question)
		}
		if ctx.RevisionID != "" {
			parts = append(parts, "版本："+ctx.RevisionID)
		}
		if ctx.Scope != "" {
			parts = append(parts, "范围："+ctx.Scope)
		}
		uncovered := NormalizeTags(append(append([]string(nil), ctx.UncoveredItems...), c.UncoveredScope...))
		if len(uncovered) > 0 {
			parts = append(parts, "未覆盖："+strings.Join(uncovered, "、"))
		}
		return ReaderDisplayBadge{"not_found_in_audited_scope", "本次已核范围未找到直接依据（" + strings.Join(parts, "；") + "）"}
	case c.Interpreted:
		return review
	default:
		return unexamined
	}
}
