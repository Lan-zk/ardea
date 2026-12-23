package storage

import (
	"context"
	"fmt"
	"sort"

	"github.com/Lan-zk/ardea/internal/model"
)

// SearchMode selects lexical, semantic, or hybrid RRF retrieval.
type SearchMode string

const (
	SearchLexical  SearchMode = "lexical"
	SearchSemantic SearchMode = "semantic"
	SearchHybrid   SearchMode = "hybrid"
)

// SearchQuery captures unified retrieval parameters.
type SearchQuery struct {
	Query       string
	Mode        SearchMode
	BookIDs     []string
	Genres      []string
	Scope       model.Scope
	ConceptIDs  []string
	Limit       int
	MaxPerBook  int
	RRFK        int
	ExactPhrase bool
}

// SearchHit is a ranked hit from lexical, semantic, or hybrid search.
type SearchHit struct {
	DocID       string   `json:"doc_id"`
	Kind        string   `json:"kind"` // block | section | concept
	BookID      string   `json:"book_id"`
	BookTitle   string   `json:"book_title,omitempty"`
	SectionID   string   `json:"section_id"`
	BlockID     string   `json:"block_id,omitempty"`
	AnchorID    string   `json:"anchor_id,omitempty"`
	PageLabel   string   `json:"page_label,omitempty"`
	SectionPath []string `json:"section_path,omitempty"`
	Snippet     string   `json:"snippet"`
	Score       float64  `json:"score"`
	Source      string   `json:"source"` // lexical | semantic | hybrid
	MatchedTerm string   `json:"matched_term,omitempty"`
}

// BookStats holds aggregated per-book counts computed in bulk SQL.
type BookStats struct {
	BookID            string `json:"book_id"`
	SectionCount      int    `json:"section_count"`
	AnchorCount       int    `json:"anchor_count"`
	ActiveAnchorCount int    `json:"active_anchor_count"`
	NeedsReviewCount  int    `json:"needs_review_count"`
	OrphanedCount     int    `json:"orphaned_count"`
	CardCount         int    `json:"card_count"`
}

// ClaimRecord is a rebuildable SQLite-indexed claim joined with book, section, and anchor metadata.
type ClaimRecord struct {
	ClaimID       string `json:"claim_id"`
	CardID        string `json:"card_id"`
	BookID        string `json:"book_id"`
	BookTitle     string `json:"book_title,omitempty"`
	SectionID     string `json:"section_id"`
	AnchorID      string `json:"anchor_id"`
	AnchorStatus  string `json:"anchor_status,omitempty"`
	Proposer      string `json:"proposer"`
	Contributor   string `json:"contributor,omitempty"`
	AuthorStance  string `json:"author_stance"`
	Modality      string `json:"modality"`
	Proposition   string `json:"proposition"`
	EvidenceQuote string `json:"evidence_quote"`
	DirectMatch   bool   `json:"direct_match"`
}

// WorkMentionCandidate is a work surface mentioned across books that has not matched a library book.
type WorkMentionCandidate struct {
	Surface      string   `json:"surface"`
	BookCount    int      `json:"book_count"`
	MentionCount int      `json:"mention_count"`
	SampleBooks  []string `json:"sample_books,omitempty"`
}

// AttributionWindow returns a target passage with surrounding context, footnotes, and backlinks.
type AttributionWindow struct {
	Book             model.Book               `json:"book"`
	Section          model.Section            `json:"section"`
	Target           model.Block              `json:"target"`
	Anchor           *model.Anchor            `json:"anchor,omitempty"`
	Before           []model.Block            `json:"before,omitempty"`
	After            []model.Block            `json:"after,omitempty"`
	Footnotes        []model.Block            `json:"footnotes,omitempty"`
	Backlinks        []model.Backlink         `json:"backlinks,omitempty"`
	NeighborSections map[string]model.Section `json:"neighbor_sections,omitempty"`
}

// SectionFor returns the Section metadata for blk when available (supporting cross-section
// neighbors in Before/After/Footnotes), falling back to w.Section.
func (w *AttributionWindow) SectionFor(blk model.Block) model.Section {
	if w == nil {
		return model.Section{}
	}
	if blk.SectionID != "" && w.NeighborSections != nil {
		if sec, ok := w.NeighborSections[blk.SectionID]; ok {
			return sec
		}
	}
	return w.Section
}

// MetaStore persists relational metadata, anchors, concepts, links, and resumable job state.
type MetaStore interface {
	Close() error

	// Books & Revisions
	UpsertDocument(ctx context.Context, doc *model.CanonicalDocument) error
	DeleteBook(ctx context.Context, bookID string) error
	GetBook(ctx context.Context, bookID string) (*model.Book, error)
	FindBookBySHA256(ctx context.Context, sha256Hex string) (*model.Book, error)
	ListBooks(ctx context.Context) ([]model.Book, error)
	ListSections(ctx context.Context, bookID, revID string) ([]model.Section, error)
	GetSection(ctx context.Context, sectionID string) (*model.Section, error)
	GetBlock(ctx context.Context, blockID string) (*model.Block, error)
	GetBlockByBookSeq(ctx context.Context, bookID string, seq int) (*model.Block, error)
	ListSectionBlocks(ctx context.Context, sectionID string) ([]model.Block, error)
	ListSectionFootnotes(ctx context.Context, sectionID string) ([]model.Block, error)
	ListBookStats(ctx context.Context) (map[string]BookStats, error)
	GetAttributionWindow(ctx context.Context, blockID string, window int) (*AttributionWindow, error)

	// Scope resolution and book classification
	ResolveBookIDsByScope(ctx context.Context, scope model.Scope) ([]string, error)
	UpdateBookClassification(ctx context.Context, bookID string, c model.BookClassification) error

	// Anchors
	SaveAnchor(ctx context.Context, anchor *model.Anchor) error
	SaveAnchors(ctx context.Context, anchors []model.Anchor) error
	GetAnchor(ctx context.Context, anchorID string) (*model.Anchor, error)
	ListAnchorsByBook(ctx context.Context, bookID string) ([]model.Anchor, error)
	UpdateAnchorStatus(ctx context.Context, anchorID string, status model.AnchorStatus) error

	// Concepts, Links & Backlinks
	ReplaceConcepts(ctx context.Context, concepts []model.Concept) error
	ListConcepts(ctx context.Context) ([]model.Concept, error)
	ReplaceWikiLinks(ctx context.Context, sourceSlug string, links []model.Link, backlinks []model.Backlink) error
	PruneWikiLinks(ctx context.Context, activeSlugs []string) error
	ListLinks(ctx context.Context) ([]model.Link, error)
	ListBacklinksForAnchor(ctx context.Context, anchorID string) ([]model.Backlink, error)
	ListBacklinksForBlock(ctx context.Context, blockID string) ([]model.Backlink, error)

	// Derived index of the published reading graph.
	ReplaceBookReadingGraph(ctx context.Context, bookID string, units []model.EvidenceUnit, edges []model.EvidenceEdge) error
	DeleteBookReadingGraph(ctx context.Context, bookID string) error
	ListUnitsByBook(ctx context.Context, bookID string) ([]model.EvidenceUnit, error)
	ListUnitsBySection(ctx context.Context, sectionID string) ([]model.EvidenceUnit, error)
	ListEdgesByBook(ctx context.Context, bookID string) ([]model.EvidenceEdge, error)
	ListEdgesByUnit(ctx context.Context, unitID string) ([]model.EvidenceEdge, error)

	// Rebuildable Derived Card & Claim Indexes
	UpsertCard(ctx context.Context, card model.SectionCard, contributor string) error
	ReplaceBookCards(ctx context.Context, bookID string, cards []model.SectionCard, contributorBySection map[string]string) error
	DeleteBookCards(ctx context.Context, bookID string) error
	ReplaceCardConcepts(ctx context.Context, cardConcepts map[string][]string, directMatches map[string]map[string]bool) error
	ListClaimsByConcept(ctx context.Context, conceptID string) ([]ClaimRecord, error)
	ListClaimsBySection(ctx context.Context, sectionID string) ([]ClaimRecord, error)
	ListUnmatchedWorkMentions(ctx context.Context, limit int) ([]WorkMentionCandidate, error)

	// Resumable Jobs
	UpsertJob(ctx context.Context, job *model.Job) error
	GetJob(ctx context.Context, jobID string) (*model.Job, error)
	ListJobs(ctx context.Context, limit int) ([]model.Job, error)
	MarkJobItem(ctx context.Context, item model.JobItem) error
	ListDoneJobItems(ctx context.Context, jobID string) (map[string]bool, error)
}

// LexicalIndex provides full-text multi-channel retrieval (gse + CJK Bigram + concept_ids).
type LexicalIndex interface {
	Close() error
	AddTerms(terms []string)
	IndexDocument(ctx context.Context, doc *model.CanonicalDocument, conceptMap map[string][]string) error
	DeleteBook(ctx context.Context, bookID string) error
	Search(ctx context.Context, q SearchQuery) ([]SearchHit, error)
}

// VectorSpaceMeta records provenance for a vector index so mixed embedding
// spaces (different model, endpoint, input version, or dimension) are caught.
type VectorSpaceMeta struct {
	Provider     string `json:"provider,omitempty"`
	BaseURL      string `json:"base_url,omitempty"`
	Model        string `json:"model,omitempty"`
	InputVersion string `json:"input_version,omitempty"`
	Dim          int    `json:"dim,omitempty"`
}

// VectorIndex provides section-level approximate nearest neighbor search.
type VectorIndex interface {
	Close() error
	Upsert(id string, vec []float32, meta map[string]string) error
	DeleteByBook(bookID string) error
	Search(query []float32, topK int, filterBookIDs []string) ([]SearchHit, error)
	Save() error
	Len() int
	Has(id string) bool
	Provenance() VectorSpaceMeta
	SetProvenance(meta VectorSpaceMeta) error
}

// VerifyVectorSpace checks that non-empty vector indexes have complete, compatible provenance with expected.
func VerifyVectorSpace(vec VectorIndex, expected VectorSpaceMeta) error {
	if vec == nil || vec.Len() == 0 {
		return nil
	}
	prov := vec.Provenance()
	if prov.Provider == "" || prov.BaseURL == "" || prov.Model == "" || prov.InputVersion == "" || prov.Dim <= 0 {
		return fmt.Errorf("vector index has %d vectors without complete provenance metadata (provider=%q base_url=%q model=%q input_version=%q dim=%d): run 'ardea reindex' to rebuild vectors",
			vec.Len(), prov.Provider, prov.BaseURL, prov.Model, prov.InputVersion, prov.Dim)
	}
	if expected == (VectorSpaceMeta{}) {
		return nil
	}
	if (expected.Provider != "" && prov.Provider != expected.Provider) ||
		(expected.BaseURL != "" && prov.BaseURL != expected.BaseURL) ||
		(expected.Model != "" && prov.Model != expected.Model) ||
		(expected.InputVersion != "" && prov.InputVersion != expected.InputVersion) ||
		(expected.Dim > 0 && prov.Dim != expected.Dim) {
		return fmt.Errorf("vector space mismatch (index=%s/%s %s dim=%d, configured=%s/%s %s dim=%d): run 'ardea reindex' to rebuild vectors",
			prov.Provider, prov.Model, prov.InputVersion, prov.Dim,
			expected.Provider, expected.Model, expected.InputVersion, expected.Dim)
	}
	return nil
}

// RRFMerge combines multiple ranked hit lists using Reciprocal Rank Fusion (k=60 default)
// and enforces an optional per-book diversity cap.
func RRFMerge(lists [][]SearchHit, k, limit, maxPerBook int) []SearchHit {
	return RRFMergeWeighted(lists, nil, k, limit, maxPerBook)
}

// RRFMergeWeighted combines multiple ranked hit lists with optional per-list weights.
func RRFMergeWeighted(lists [][]SearchHit, weights []float64, k, limit, maxPerBook int) []SearchHit {
	if k <= 0 {
		k = 60
	}
	if limit <= 0 {
		limit = 20
	}

	type agg struct {
		hit   SearchHit
		score float64
	}
	merged := make(map[string]*agg)
	for listIdx, list := range lists {
		w := 1.0
		if listIdx < len(weights) && weights[listIdx] > 0 {
			w = weights[listIdx]
		}
		seenInList := make(map[string]bool, len(list))
		for rank, h := range list {
			key := h.SectionID
			if key == "" {
				key = h.BlockID
			}
			if key == "" {
				key = h.DocID
			}
			if seenInList[key] {
				if existing, ok := merged[key]; ok {
					if h.Kind == "block" && h.BlockID != "" && existing.hit.Kind != "block" {
						existing.hit.BlockID = h.BlockID
						existing.hit.Kind = h.Kind
						if h.DocID != "" {
							existing.hit.DocID = h.DocID
						}
						if h.PageLabel != "" {
							existing.hit.PageLabel = h.PageLabel
						}
						if h.Snippet != "" {
							existing.hit.Snippet = h.Snippet
						}
					}
				}
				continue
			}
			seenInList[key] = true
			contrib := w / float64(k+rank+1)
			if existing, ok := merged[key]; ok {
				existing.score += contrib
				if existing.hit.Snippet == "" && h.Snippet != "" {
					existing.hit.Snippet = h.Snippet
				}
				if h.Kind == "block" && h.BlockID != "" && existing.hit.Kind != "block" {
					existing.hit.BlockID = h.BlockID
					existing.hit.Kind = h.Kind
					if h.DocID != "" {
						existing.hit.DocID = h.DocID
					}
					if h.PageLabel != "" {
						existing.hit.PageLabel = h.PageLabel
					}
					if h.Snippet != "" {
						existing.hit.Snippet = h.Snippet
					}
				} else if existing.hit.BlockID == "" && h.BlockID != "" {
					existing.hit.BlockID = h.BlockID
				}
			} else {
				copyHit := h
				copyHit.Source = "hybrid"
				merged[key] = &agg{hit: copyHit, score: contrib}
			}
		}
	}

	ranked := make([]SearchHit, 0, len(merged))
	for _, item := range merged {
		item.hit.Score = item.score
		ranked = append(ranked, item.hit)
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].Score == ranked[j].Score {
			return ranked[i].DocID < ranked[j].DocID
		}
		return ranked[i].Score > ranked[j].Score
	})

	if maxPerBook <= 0 {
		if len(ranked) > limit {
			return ranked[:limit]
		}
		return ranked
	}

	out := make([]SearchHit, 0, limit)
	perBook := make(map[string]int)
	for _, h := range ranked {
		if h.BookID != "" && perBook[h.BookID] >= maxPerBook {
			continue
		}
		if h.BookID != "" {
			perBook[h.BookID]++
		}
		out = append(out, h)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// BatchItem is a single vector mutation. Stores copy caller-owned slices and maps.
type BatchItem struct {
	ID   string
	Vec  []float32
	Meta map[string]string
}

func VectorHit(id string, meta map[string]string, score float64) SearchHit {
	hit := SearchHit{DocID: meta["doc_id"], Kind: meta["kind"], BookID: meta["book_id"], BookTitle: meta["book_title"], SectionID: meta["section_id"], BlockID: meta["block_id"], AnchorID: meta["anchor_id"], PageLabel: meta["page_label"], Snippet: meta["snippet"], Score: score, Source: "semantic"}
	if hit.DocID == "" {
		hit.DocID = id
	}
	if hit.Kind == "" {
		hit.Kind = "section"
	}
	if hit.SectionID == "" {
		hit.SectionID = id
	}
	return hit
}
