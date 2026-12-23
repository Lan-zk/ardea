package model

import "time"

// Concept represents a canonical merged concept or entity across books/languages.
type Concept struct {
	ConceptID   string    `json:"concept_id"`
	Canonical   string    `json:"canonical"`
	Kind        string    `json:"kind"` // concept | entity | topic
	Aliases     []string  `json:"aliases,omitempty"`
	Description string    `json:"description,omitempty"`
	TopicID     string    `json:"topic_id,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// WikiFrontmatter stores machine metadata and human-ownership hashes in a Wiki page.
type WikiFrontmatter struct {
	Title            string            `yaml:"title" json:"title"`
	Slug             string            `yaml:"slug" json:"slug"`
	PageType         string            `yaml:"page_type" json:"page_type"`
	Topic            string            `yaml:"topic,omitempty" json:"topic,omitempty"`
	Concepts         []string          `yaml:"concepts,omitempty" json:"concepts,omitempty"`
	Subpages         []string          `yaml:"subpages,omitempty" json:"subpages,omitempty"`
	Locked           bool              `yaml:"locked" json:"locked"`
	OnDemand         bool              `yaml:"on_demand,omitempty" json:"on_demand,omitempty"`
	Anchors          map[string]string `yaml:"anchors,omitempty" json:"anchors,omitempty"`
	SourceCardsHash  string            `yaml:"source_cards_hash,omitempty" json:"source_cards_hash,omitempty"`
	SourceCardHashes []string          `yaml:"source_card_hashes,omitempty" json:"source_card_hashes,omitempty"`
	BuildFingerprint string            `yaml:"build_fingerprint,omitempty" json:"build_fingerprint,omitempty"`
	ScopeSummary     string            `yaml:"scope,omitempty" json:"scope,omitempty"`
	ScopeBooks       []string          `yaml:"scope_books,omitempty" json:"scope_books,omitempty"`
	SectionHashes    map[string]string `yaml:"section_hashes,omitempty" json:"section_hashes,omitempty"`
	UpdatedAt        time.Time         `yaml:"updated_at" json:"updated_at"`
}

// WikiPage represents a Markdown knowledge page under wiki/.
type WikiPage struct {
	Slug        string          `json:"slug"`
	RelPath     string          `json:"rel_path"`
	Frontmatter WikiFrontmatter `json:"frontmatter"`
	Body        string          `json:"body"`
	RawMarkdown string          `json:"raw_markdown"`
	AnchorIDs   []string        `json:"anchor_ids,omitempty"`
	WikiLinks   []string        `json:"wiki_links,omitempty"`
}

// Link represents a directed graph edge between wiki pages or concepts.
type Link struct {
	SourceSlug string  `json:"source_slug"`
	TargetSlug string  `json:"target_slug"`
	Kind       string  `json:"kind"` // wikilink | cooccur | concept
	Weight     float64 `json:"weight"`
}

// Backlink records which Wiki page cites a given anchor/block.
type Backlink struct {
	Role      string `json:"role,omitempty"` // Empty means citation.
	AnchorID  string `json:"anchor_id"`
	BlockID   string `json:"block_id"`
	BookID    string `json:"book_id"`
	WikiSlug  string `json:"wiki_slug"`
	WikiTitle string `json:"wiki_title"`
}

// JobStatus tracks pipeline execution state.
type JobStatus string

const (
	JobPending   JobStatus = "pending"
	JobRunning   JobStatus = "running"
	JobCompleted JobStatus = "completed"
	JobFailed    JobStatus = "failed"
	JobCanceled  JobStatus = "canceled"
)

// Job records a resumable build/ingest/lint task and its budget ledger.
type Job struct {
	JobID      string    `json:"job_id"`
	Kind       string    `json:"kind"` // build | add | lint | query
	Mode       string    `json:"mode,omitempty"`
	Status     JobStatus `json:"status"`
	BudgetUSD  float64   `json:"budget_usd"`
	SpentUSD   float64   `json:"spent_usd"`
	TotalItems int       `json:"total_items"`
	DoneItems  int       `json:"done_items"`
	ErrorMsg   string    `json:"error_msg,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// JobItem records per-section checkpoint completion.
type JobItem struct {
	JobID     string    `json:"job_id"`
	ItemKey   string    `json:"item_key"` // e.g. revision_id:section_id
	Status    JobStatus `json:"status"`
	ErrorMsg  string    `json:"error_msg,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}
