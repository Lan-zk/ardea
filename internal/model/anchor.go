package model

import "time"

// AnchorStatus tracks whether an anchor resolves cleanly in its revision.
type AnchorStatus string

const (
	AnchorActive      AnchorStatus = "active"
	AnchorNeedsReview AnchorStatus = "needs_review"
	AnchorOrphaned    AnchorStatus = "orphaned"
)

// ValidAnchorStatus reports whether s is one of the closed three-state anchor statuses.
func ValidAnchorStatus(s AnchorStatus) bool {
	return s == AnchorActive || s == AnchorNeedsReview || s == AnchorOrphaned
}

// Anchor is a W3C TextQuote-style drift-resistant citation handle.
type Anchor struct {
	Attribution          *AttributionSnapshot `json:"attribution,omitempty"`
	AttributionDrift     bool                 `json:"attribution_drift,omitempty"`
	AttributionDriftNote string               `json:"attribution_drift_note,omitempty"`
	AnchorID             string               `json:"anchor_id"`
	BookID               string               `json:"book_id"`
	RevisionID           string               `json:"revision_id"`
	SectionID            string               `json:"section_id"`
	BlockID              string               `json:"block_id"`
	SectionPath          []string             `json:"section_path"`
	PageLabel            string               `json:"page_label,omitempty"`
	Exact                string               `json:"exact"`
	Prefix               string               `json:"prefix"`
	Suffix               string               `json:"suffix"`
	NormOffsetHint       int                  `json:"norm_offset_hint"`
	Status               AnchorStatus         `json:"status"`
	CandidateBlockID     string               `json:"candidate_block_id,omitempty"`
	CandidateExact       string               `json:"candidate_exact,omitempty"`
	CandidatePrefix      string               `json:"candidate_prefix,omitempty"`
	CandidateSuffix      string               `json:"candidate_suffix,omitempty"`
	MigrationNote        string               `json:"migration_note,omitempty"`
	CreatedAt            time.Time            `json:"created_at"`
}
