package model

import "time"

// Each block belongs to one stream, including unlinked or unreadable notes.
type BlockCoverageEntry struct {
	BlockID     string `json:"block_id"`
	SectionID   string `json:"section_id"`
	Stream      string `json:"stream"`      // body | footnote
	Disposition string `json:"disposition"` // content | paratext | navigation | bibliography | index | parse_anomaly
	Reason      string `json:"reason"`
	PageLabel   string `json:"page_label,omitempty"`
}

type IndexEntry struct {
	Term           string   `json:"term"`
	Subterm        string   `json:"subterm,omitempty"`
	PageLabels     []string `json:"page_labels,omitempty"`
	SeeAlso        []string `json:"see_also,omitempty"`
	TargetBlockIDs []string `json:"target_block_ids,omitempty"`
	Resolution     string   `json:"resolution"` // resolved | unresolved | ambiguous
}

// A citation implies neither endorsement nor possession of the cited book.
type BibliographyEntry struct {
	RawText      string `json:"raw_text"`
	BlockID      string `json:"block_id"`
	ParsedYear   int    `json:"parsed_year,omitempty"`
	AuthorHint   string `json:"author_hint,omitempty"`
	TitleHint    string `json:"title_hint,omitempty"`
	TargetBookID string `json:"target_book_id,omitempty"`
	InLibrary    bool   `json:"in_library"`
	Note         string `json:"note"`
}

type BookNavAssets struct {
	IndexEntries []IndexEntry        `json:"index_entries,omitempty"`
	Bibliography []BibliographyEntry `json:"bibliography,omitempty"`
	GeneratedAt  time.Time           `json:"generated_at"`
}

// VisualCompanion is model output, never Doc-IR text or an a_* anchor source.
type VisualCompanion struct {
	VisualID       string      `json:"visual_id"`
	BookID         string      `json:"book_id"`
	RevisionID     string      `json:"revision_id"`
	ImageSHA256    string      `json:"image_sha256"`
	PageIndex      int         `json:"page_index"`
	BBox           *[4]float64 `json:"bbox,omitempty"`
	CaptionBlockID string      `json:"caption_block_id,omitempty"`
	Model          string      `json:"model"`
	PromptVersion  string      `json:"prompt_version"`
	Description    string      `json:"description"`
}
