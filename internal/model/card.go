package model

import "time"

// AuthorStance classifies how the book's author relates to a claim.
type AuthorStance string

const (
	StanceEndorse   AuthorStance = "endorse"
	StanceReport    AuthorStance = "report"
	StanceRefute    AuthorStance = "refute"
	StanceIronic    AuthorStance = "ironic"
	StanceUncertain AuthorStance = "uncertain"
)

// ValidAuthorStance reports whether s is one of the 5 allowed stance values.
func ValidAuthorStance(s AuthorStance) bool {
	switch s {
	case StanceEndorse, StanceReport, StanceRefute, StanceIronic, StanceUncertain:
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
	Surface string `json:"surface"`
	Kind    string `json:"kind"` // concept | entity | work | term
}

// Claim is a structured proposition tied to a verified verbatim anchor.
type Claim struct {
	Claim         string       `json:"claim"`
	Speaker       string       `json:"speaker"`
	AuthorStance  AuthorStance `json:"author_stance"`
	Modality      Modality     `json:"modality"`
	EvidenceQuote string       `json:"evidence_quote,omitempty"`
	AnchorID      string       `json:"anchor_id"`
}

// SectionCard is the intermediate knowledge unit bridging books and Wiki pages.
type SectionCard struct {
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
