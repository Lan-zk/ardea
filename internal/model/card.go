package model

import (
	"strings"
	"time"
)

// AuthorStance classifies how the book's author relates to a claim.
type AuthorStance string

const (
	StanceEndorse       AuthorStance = "endorse"
	StanceReport        AuthorStance = "report"
	StanceRefute        AuthorStance = "refute"
	StanceIronic        AuthorStance = "ironic"
	StanceNotApplicable AuthorStance = "not_applicable"
	StanceUnknown       AuthorStance = "unknown"
	StanceUncertain     AuthorStance = "uncertain"
)

// ValidAuthorStance reports whether s is one of the allowed stance values.
func ValidAuthorStance(s AuthorStance) bool {
	switch s {
	case StanceEndorse, StanceReport, StanceRefute, StanceIronic, StanceUncertain, StanceNotApplicable, StanceUnknown:
		return true
	default:
		return false
	}
}

// Modality captures claim certainty.
type Modality string

const (
	ModalityCertain      Modality = "certain"
	ModalityProbable     Modality = "probable"
	ModalityHypothetical Modality = "hypothetical"
)

// Mention is a surface term extracted from a section.
type Mention struct {
	Surface      string   `json:"surface"`
	Kind         string   `json:"kind"`                    // concept | entity | work | term
	CanonicalKey string   `json:"canonical_key,omitempty"` // standardized lowercase English/original academic term
	Aliases      []string `json:"aliases,omitempty"`       // up to 2 well-established alternate translations/abbreviations
}

// ClaimVerificationStatus tracks whether a claim's citation/stance has been verified.
type ClaimVerificationStatus string

const (
	ClaimVerified         ClaimVerificationStatus = "verified"
	ClaimUnverifiedAnchor ClaimVerificationStatus = "unverified_anchor"
	ClaimStanceMismatch   ClaimVerificationStatus = "stance_mismatch"
	ClaimNeedsHumanReview ClaimVerificationStatus = "needs_human_review"
)

// Claim is a structured proposition tied to a verified verbatim anchor.
type Claim struct {
	ClaimID            string                  `json:"claim_id,omitempty"`
	Proposition        string                  `json:"proposition"`
	Proposer           string                  `json:"proposer"`
	AuthorStance       AuthorStance            `json:"author_stance"`
	Modality           Modality                `json:"modality"`
	EvidenceQuote      string                  `json:"evidence_quote,omitempty"`
	AnchorID           string                  `json:"anchor_id"`
	VerificationStatus ClaimVerificationStatus `json:"verification_status,omitempty"`
}

// SectionCard is the intermediate knowledge unit bridging books and Wiki pages.
type SectionCard struct {
	UnitIDs     []string  `json:"unit_ids,omitempty"`
	CardID      string    `json:"card_id"`
	BookID      string    `json:"book_id"`
	RevisionID  string    `json:"revision_id"`
	SectionID   string    `json:"section_id"`
	HeadingPath []string  `json:"heading_path"`
	Summary     string    `json:"summary"`
	Mentions    []Mention `json:"mentions"`
	Claims      []Claim   `json:"claims"`
	Model       string    `json:"model"`
	PromptHash  string    `json:"prompt_hash"`
	CreatedAt   time.Time `json:"created_at"`
}

// IsNonContentSection returns true for frontmatter/TOC sections with zero claims
// so they do not pollute card and lexical retrieval.
func IsNonContentSection(headingPath []string, title string, claimsCount int) bool {
	if claimsCount > 0 {
		return false
	}
	joined := strings.ToLower(strings.TrimSpace(strings.Join(append(append([]string(nil), headingPath...), title), " ")))
	for _, kw := range []string{"目录", "版权", "封面", "扉页", "contents", "table of contents", "copyright"} {
		if strings.Contains(joined, kw) {
			return true
		}
	}
	return false
}
