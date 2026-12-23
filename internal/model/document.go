package model

import "time"

// BlockKind distinguishes body blocks from footnotes and structural headings.
type BlockKind string

const (
	BlockHeading   BlockKind = "heading"
	BlockParagraph BlockKind = "paragraph"
	BlockQuote     BlockKind = "quote"
	BlockTable     BlockKind = "table"
	BlockEntry     BlockKind = "entry"
	BlockFootnote  BlockKind = "footnote"
)

// Contributor represents an author, translator, editor, or preface writer.
type Contributor struct {
	Name string `json:"name" yaml:"name"`
	Role string `json:"role,omitempty" yaml:"role,omitempty"` // author | translator | editor | preface_author
}

// Book represents a source book registered in the library.
type Book struct {
	BookID           string        `json:"book_id" yaml:"book_id"`
	Title            string        `json:"title" yaml:"title"`
	Author           string        `json:"author,omitempty" yaml:"author,omitempty"`
	Contributors     []Contributor `json:"contributors,omitempty" yaml:"contributors,omitempty"`
	Language         string        `json:"language,omitempty" yaml:"language,omitempty"`
	Genre            string        `json:"genre,omitempty" yaml:"genre,omitempty"`
	Profile          string        `json:"profile,omitempty" yaml:"profile,omitempty"`
	Tags             []string      `json:"tags,omitempty" yaml:"tags,omitempty"`
	TagSource        string        `json:"tag_source,omitempty" yaml:"tag_source,omitempty"`
	SuggestedTags    []string      `json:"suggested_tags,omitempty" yaml:"suggested_tags,omitempty"`
	SuggestedProfile string        `json:"suggested_profile,omitempty" yaml:"suggested_profile,omitempty"`
	ParserHint       string        `json:"parser_hint,omitempty" yaml:"parser_hint,omitempty"`
	WorkID           string        `json:"work_id,omitempty" yaml:"work_id,omitempty"`
	IndexOnly        bool          `json:"index_only,omitempty" yaml:"index_only,omitempty"`
	Format           string        `json:"format" yaml:"format"`
	SHA256           string        `json:"sha256" yaml:"sha256"`
	SourcePath       string        `json:"source_path" yaml:"source_path"`
	ActiveRevID      string        `json:"active_rev_id" yaml:"active_rev_id"`
	CreatedAt        time.Time     `json:"created_at" yaml:"created_at"`
	UpdatedAt        time.Time     `json:"updated_at" yaml:"updated_at"`
}

// Revision represents a specific parsed version of a book (e.g., pdfium vs docling).
type Revision struct {
	RevisionID string    `json:"revision_id"`
	BookID     string    `json:"book_id"`
	ParserName string    `json:"parser_name"`
	ParserVer  string    `json:"parser_ver,omitempty"`
	DocIRPath  string    `json:"doc_ir_path"`
	CharCount  int       `json:"char_count"`
	CreatedAt  time.Time `json:"created_at"`
}

// Section is a logical reading/card unit (typically 3,000-6,000 runes).
type Section struct {
	SectionID       string   `json:"section_id"`
	BookID          string   `json:"book_id"`
	RevisionID      string   `json:"revision_id"`
	Seq             int      `json:"seq"`
	HeadingPath     []string `json:"heading_path"`
	Title           string   `json:"title"`
	Zone            string   `json:"zone,omitempty"`             // body | front_paratext | back_matter | bibliography | index | unknown
	Contributor     string   `json:"contributor,omitempty"`      // section-level author/translator/editor if distinct from book author
	ContributorRole string   `json:"contributor_role,omitempty"` // author | translator | editor | preface_author
	PageStart       string   `json:"page_start,omitempty"`
	PageEnd         string   `json:"page_end,omitempty"`
	RuneCount       int      `json:"rune_count"`
	BlockIDs        []string `json:"block_ids,omitempty"`
}

// FootnoteRef links a body block to a footnote block ID.
type FootnoteRef struct {
	Label      string `json:"label"`
	FootnoteID string `json:"footnote_id"`
}

// Span maps an offset range in normalized text back to raw text.
type Span struct {
	NormStart int `json:"norm_start"`
	NormEnd   int `json:"norm_end"`
	RawStart  int `json:"raw_start"`
	RawEnd    int `json:"raw_end"`
}

// BlockLocation records where a block originated in the source file.
type BlockLocation struct {
	PageIndex int         `json:"page_index"`
	BBox      *[4]float64 `json:"bbox,omitempty"`
	TextRange *[2]int     `json:"text_range,omitempty"`
}

// Block is an immutable text unit in Canonical Document IR.
type Block struct {
	BlockID      string          `json:"block_id"`
	BookID       string          `json:"book_id"`
	RevisionID   string          `json:"revision_id"`
	SectionID    string          `json:"section_id"`
	Seq          int             `json:"seq"`
	Kind         BlockKind       `json:"kind"`
	HeadingLevel int             `json:"heading_level,omitempty"`
	PageLabel    string          `json:"page_label,omitempty"`
	RawText      string          `json:"raw_text"`
	NormText     string          `json:"norm_text"`
	NormToRaw    []Span          `json:"norm_to_raw,omitempty"`
	FootnoteRefs []FootnoteRef   `json:"footnote_refs,omitempty"`
	RefByBlockID string          `json:"ref_by_block_id,omitempty"`
	Locations    []BlockLocation `json:"locations,omitempty"`
}

// ParseQuality records deterministic parser quality signals for later gating.
type ParseQuality struct {
	Grade            string   `json:"grade,omitempty"`
	Score            float64  `json:"score,omitempty"`
	TextChars        int      `json:"text_chars,omitempty"`
	BlockCount       int      `json:"block_count,omitempty"`
	PageCount        int      `json:"page_count,omitempty"`
	TextPages        int      `json:"text_pages,omitempty"`
	LowTextPages     []int    `json:"low_text_pages,omitempty"`
	DuplicateRatio   float64  `json:"duplicate_ratio,omitempty"`
	GarbledRatio     float64  `json:"garbled_ratio,omitempty"`
	FootnoteCoverage float64  `json:"footnote_coverage,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
}

// CanonicalDocument is the unified parser output persisted to build/doc-ir/.
type CanonicalDocument struct {
	SchemaVersion string               `json:"schema_version"`
	Book          Book                 `json:"book"`
	Revision      Revision             `json:"revision"`
	Sections      []Section            `json:"sections"`
	Blocks        []Block              `json:"blocks"`
	Footnotes     []Block              `json:"footnotes"`
	Warnings      []string             `json:"warnings,omitempty"`
	QualityFlags  []string             `json:"quality_flags,omitempty"`
	Coverage      []BlockCoverageEntry `json:"coverage,omitempty"`
	NavAssets     *BookNavAssets       `json:"nav_assets,omitempty"`
	// VisualCompanions stores optional derived notes for non-text visual blocks;
	// future producers must keep them excluded from canonical text, hashing, and text anchors.
	VisualCompanions []VisualCompanion `json:"visual_companions,omitempty"`
	Quality          *ParseQuality     `json:"quality,omitempty"`
}
