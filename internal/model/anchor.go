package model

import "time"

// AnchorStatus tracks whether an anchor resolves cleanly in its revision.
type AnchorStatus string

const (
	AnchorActive   AnchorStatus = "active"
	AnchorOrphaned AnchorStatus = "orphaned"
)

// Anchor is a W3C TextQuote-style drift-resistant citation handle.
type Anchor struct {
	AnchorID       string       `json:"anchor_id"`
	BookID         string       `json:"book_id"`
	RevisionID     string       `json:"revision_id"`
	SectionID      string       `json:"section_id"`
	BlockID        string       `json:"block_id"`
	SectionPath    []string     `json:"section_path"`
	PageLabel      string       `json:"page_label,omitempty"`
	Exact          string       `json:"exact"`
	Prefix         string       `json:"prefix"`
	Suffix         string       `json:"suffix"`
	NormOffsetHint int          `json:"norm_offset_hint"`
	Status         AnchorStatus `json:"status"`
	CreatedAt      time.Time    `json:"created_at"`
}
