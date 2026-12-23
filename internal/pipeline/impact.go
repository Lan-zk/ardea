package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

const pendingAlignmentRel = "build/pending-alignment.json"

// PendingAlignmentEntry records one book whose cross-book S2/S3 alignment is stale.
type PendingAlignmentEntry struct {
	BookID    string `json:"book_id"`
	Reason    string `json:"reason,omitempty"`
	Timestamp string `json:"timestamp,omitempty"`
}

// PendingAlignmentManifest is persisted at build/pending-alignment.json.
type PendingAlignmentManifest struct {
	BookIDs   []string                `json:"book_ids"`
	Reason    string                  `json:"reason,omitempty"`
	Timestamp string                  `json:"timestamp,omitempty"`
	Entries   []PendingAlignmentEntry `json:"entries"`
}

func pendingAlignmentPath(lib *library.Library) (string, error) {
	if lib == nil || strings.TrimSpace(lib.Root) == "" {
		return "", errors.New("library root unavailable")
	}
	return filepath.Join(lib.Root, "build", "pending-alignment.json"), nil
}

// ListPendingAlignments reads the pending cross-book alignment manifest.
func ListPendingAlignments(lib *library.Library) (*PendingAlignmentManifest, error) {
	path, err := pendingAlignmentPath(lib)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &PendingAlignmentManifest{BookIDs: []string{}, Entries: []PendingAlignmentEntry{}}, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return &PendingAlignmentManifest{BookIDs: []string{}, Entries: []PendingAlignmentEntry{}}, nil
	}
	var manifest PendingAlignmentManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, fmt.Errorf("parse %s: %w", pendingAlignmentRel, err)
	}
	ids := make([]string, 0, len(manifest.BookIDs)+len(manifest.Entries))
	for _, id := range manifest.BookIDs {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	entries := make([]PendingAlignmentEntry, 0, len(manifest.Entries))
	for _, entry := range manifest.Entries {
		entry.BookID = strings.TrimSpace(entry.BookID)
		if entry.BookID == "" {
			continue
		}
		entries = append(entries, entry)
		if !slices.Contains(ids, entry.BookID) {
			ids = append(ids, entry.BookID)
		}
	}
	manifest.BookIDs = ids
	manifest.Entries = entries
	return &manifest, nil
}

func writePendingAlignmentManifest(lib *library.Library, manifest *PendingAlignmentManifest) error {
	path, err := pendingAlignmentPath(lib)
	if err != nil {
		return err
	}
	if manifest == nil {
		manifest = &PendingAlignmentManifest{}
	}
	if manifest.BookIDs == nil {
		manifest.BookIDs = []string{}
	}
	if manifest.Entries == nil {
		manifest.Entries = []PendingAlignmentEntry{}
	}
	slices.Sort(manifest.BookIDs)
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(path, append(data, '\n'))
}

func recordPendingAlignments(lib *library.Library, bookIDs []string, reason string) error {
	clean := make([]string, 0, len(bookIDs))
	for _, id := range bookIDs {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(clean, id) {
			clean = append(clean, id)
		}
	}
	if len(clean) == 0 {
		return nil
	}
	manifest, err := ListPendingAlignments(lib)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	byID := map[string]PendingAlignmentEntry{}
	for _, entry := range manifest.Entries {
		if id := strings.TrimSpace(entry.BookID); id != "" {
			byID[id] = entry
		}
	}
	for _, id := range clean {
		byID[id] = PendingAlignmentEntry{BookID: id, Reason: reason, Timestamp: now}
	}
	ids := slices.Sorted(func(yield func(string) bool) {
		for id := range byID {
			if !yield(id) {
				return
			}
		}
	})
	entries := make([]PendingAlignmentEntry, 0, len(ids))
	for _, id := range ids {
		entries = append(entries, byID[id])
	}
	return writePendingAlignmentManifest(lib, &PendingAlignmentManifest{
		BookIDs: ids, Reason: reason, Timestamp: now, Entries: entries,
	})
}

func clearPendingAlignments(lib *library.Library, bookIDs []string) error {
	if lib == nil || strings.TrimSpace(lib.Root) == "" {
		return nil
	}
	path, err := pendingAlignmentPath(lib)
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(path); errors.Is(statErr, os.ErrNotExist) {
		return nil
	}
	manifest, err := ListPendingAlignments(lib)
	if err != nil {
		return err
	}
	if len(manifest.BookIDs) == 0 {
		return nil
	}
	remove := map[string]bool{}
	for _, id := range bookIDs {
		remove[strings.TrimSpace(id)] = true
	}
	var keptIDs []string
	var keptEntries []PendingAlignmentEntry
	for _, entry := range manifest.Entries {
		if entry.BookID != "" && !remove[entry.BookID] {
			keptEntries = append(keptEntries, entry)
		}
	}
	for _, id := range manifest.BookIDs {
		if id != "" && !remove[id] && !slices.Contains(keptIDs, id) {
			keptIDs = append(keptIDs, id)
			if !slices.ContainsFunc(keptEntries, func(e PendingAlignmentEntry) bool { return e.BookID == id }) {
				keptEntries = append(keptEntries, PendingAlignmentEntry{BookID: id, Reason: manifest.Reason, Timestamp: manifest.Timestamp})
			}
		}
	}
	slices.Sort(keptIDs)
	now := time.Now().UTC().Format(time.RFC3339)
	manifest.BookIDs = keptIDs
	manifest.Entries = keptEntries
	manifest.Timestamp = now
	if len(keptIDs) == 0 {
		manifest.Reason = ""
	}
	return writePendingAlignmentManifest(lib, manifest)
}

// ImpactPage is a Wiki page whose evidence or attribution needs review after a book change.
type ImpactPage struct {
	Slug             string   `json:"slug"`
	Title            string   `json:"title,omitempty"`
	RelPath          string   `json:"rel_path,omitempty"`
	Reason           string   `json:"reason"`
	AnchorIDs        []string `json:"anchor_ids,omitempty"`
	BookID           string   `json:"book_id,omitempty"`
	AttributionDrift bool     `json:"attribution_drift,omitempty"`
}

// ImpactGapCandidate is an existing concept/question that the new book can fill.
type ImpactGapCandidate struct {
	BookID      string `json:"book_id,omitempty"`
	Slug        string `json:"slug"`
	WikiSlug    string `json:"wiki_slug"`
	Title       string `json:"title,omitempty"`
	Term        string `json:"term"`
	CardID      string `json:"card_id,omitempty"`
	AnchorID    string `json:"anchor_id,omitempty"`
	Proposition string `json:"proposition,omitempty"`
	Reason      string `json:"reason"`
}

// ImpactCounterevidenceCandidate is a matched subscription contradicted by the new book.
type ImpactCounterevidenceCandidate struct {
	BookID      string `json:"book_id,omitempty"`
	Slug        string `json:"slug"`
	WikiSlug    string `json:"wiki_slug"`
	Title       string `json:"title,omitempty"`
	Term        string `json:"term"`
	CardID      string `json:"card_id,omitempty"`
	AnchorID    string `json:"anchor_id,omitempty"`
	ClaimID     string `json:"claim_id,omitempty"`
	Proposition string `json:"proposition,omitempty"`
	Stance      string `json:"stance,omitempty"`
	Reason      string `json:"reason"`
}

// ImpactAttributionDrift records an anchor whose attribution drifted.
type ImpactAttributionDrift struct {
	AnchorID    string                     `json:"anchor_id"`
	BookID      string                     `json:"book_id"`
	RevisionID  string                     `json:"revision_id,omitempty"`
	SectionID   string                     `json:"section_id,omitempty"`
	BlockID     string                     `json:"block_id,omitempty"`
	Note        string                     `json:"note,omitempty"`
	Reason      string                     `json:"reason"`
	WikiSlugs   []string                   `json:"wiki_slugs,omitempty"`
	Attribution *model.AttributionSnapshot `json:"attribution,omitempty"`
}

// ImpactReport is a read-only diff; computing it never rewrites Wiki pages.
type ImpactReport struct {
	BookID                    string                           `json:"book_id"`
	AffectedPages             []ImpactPage                     `json:"affected_pages"`
	GapCandidates             []ImpactGapCandidate             `json:"gap_candidates"`
	CounterevidenceCandidates []ImpactCounterevidenceCandidate `json:"counterevidence_candidates"`
	AttributionDrifts         []ImpactAttributionDrift         `json:"attribution_drifts"`
}

var reImpactAnchorID = regexp.MustCompile(`\ba_[0-9a-f]{8,32}\b`)

func safeMeta[T any](fn func() (T, error)) (out T, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("metadata store unavailable: %v", r)
		}
	}()
	return fn()
}

func pageAnchorIDs(p model.WikiPage) []string {
	seen := map[string]bool{}
	var out []string
	for _, id := range p.AnchorIDs {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, id := range p.Frontmatter.Anchors {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, id := range reImpactAnchorID.FindAllString(p.Body, -1) {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func impactPageTitle(pages []model.WikiPage, slug string, backlinks []model.Backlink) (model.WikiPage, bool) {
	for _, p := range pages {
		if p.Slug == slug {
			return p, true
		}
	}
	for _, bl := range backlinks {
		if bl.WikiSlug == slug {
			return model.WikiPage{Slug: slug, Frontmatter: model.WikiFrontmatter{Title: bl.WikiTitle}}, true
		}
	}
	return model.WikiPage{Slug: slug}, false
}

// ComputeBookImpact reports reverse-dependency breakage, attribution drift, and
// stale subscription matches for bookID without mutating the Wiki.
func (e *Engine) ComputeBookImpact(ctx context.Context, bookID string) (*ImpactReport, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return nil, errors.New("impact: empty book id")
	}
	if e.Lib == nil {
		return nil, errors.New("impact: library unavailable")
	}
	report := &ImpactReport{
		BookID:                    bookID,
		AffectedPages:             []ImpactPage{},
		GapCandidates:             []ImpactGapCandidate{},
		CounterevidenceCandidates: []ImpactCounterevidenceCandidate{},
		AttributionDrifts:         []ImpactAttributionDrift{},
	}
	pages, err := ListWikiPages(e.Lib)
	if err != nil {
		return nil, err
	}
	var concepts []model.Concept
	if e.Meta != nil {
		if cs, cErr := safeMeta(func() ([]model.Concept, error) { return e.Meta.ListConcepts(ctx) }); cErr == nil {
			concepts = cs
		}
	}
	pageByAnchor := map[string][]string{}
	pageIdx := map[string]model.WikiPage{}
	for _, p := range pages {
		pageIdx[p.Slug] = p
		for _, id := range pageAnchorIDs(p) {
			pageByAnchor[id] = append(pageByAnchor[id], p.Slug)
		}
	}
	affected := map[string]*ImpactPage{}
	addAffected := func(slug, title, rel, reason, anchorID string, drift bool) {
		slug = strings.TrimSpace(slug)
		if slug == "" || slug == "index" || slug == "log" {
			return
		}
		key := slug
		entry, ok := affected[key]
		if !ok {
			if p, found := pageIdx[slug]; found {
				rel = p.RelPath
				if title == "" {
					title = p.Frontmatter.Title
				}
			}
			entry = &ImpactPage{Slug: slug, Title: title, RelPath: rel, BookID: bookID, Reason: reason}
			affected[key] = entry
		}
		if entry.Reason == "" || reason < entry.Reason {
			entry.Reason = reason
		}
		if anchorID != "" && !slices.Contains(entry.AnchorIDs, anchorID) {
			entry.AnchorIDs = append(entry.AnchorIDs, anchorID)
		}
		if drift {
			entry.AttributionDrift = true
		}
	}
	addBacklinkAffected := func(anchorID, reason string, drift bool) {
		var backlinks []model.Backlink
		if e.Meta != nil {
			if bls, bErr := safeMeta(func() ([]model.Backlink, error) {
				return e.Meta.ListBacklinksForAnchor(ctx, anchorID)
			}); bErr == nil {
				backlinks = bls
			}
		}
		slugs := append([]string(nil), pageByAnchor[anchorID]...)
		for _, bl := range backlinks {
			if bl.WikiSlug != "" && !slices.Contains(slugs, bl.WikiSlug) {
				slugs = append(slugs, bl.WikiSlug)
			}
		}
		for _, slug := range slugs {
			p, ok := pageIdx[slug]
			if !ok {
				for _, bl := range backlinks {
					if bl.WikiSlug == slug {
						p = model.WikiPage{Slug: slug, Frontmatter: model.WikiFrontmatter{Title: bl.WikiTitle}}
						ok = true
						break
					}
				}
			}
			if !ok {
				continue
			}
			addAffected(p.Slug, p.Frontmatter.Title, p.RelPath, reason, anchorID, drift)
		}
	}
	var bookAnchors []model.Anchor
	if e.Meta != nil {
		if ancs, aErr := safeMeta(func() ([]model.Anchor, error) { return e.Meta.ListAnchorsByBook(ctx, bookID) }); aErr == nil {
			bookAnchors = ancs
		}
	}
	var bookCards []model.SectionCard
	if cards, cErr := loadCards(e.Lib.CardsPath(bookID)); cErr == nil {
		bookCards = cards
	}
	if len(bookCards) == 0 && e.Meta != nil {
		bk, bkErr := safeMeta(func() (*model.Book, error) { return e.Meta.GetBook(ctx, bookID) })
		if bkErr == nil && bk != nil {
			secs, secErr := safeMeta(func() ([]model.Section, error) { return e.Meta.ListSections(ctx, bookID, bk.ActiveRevID) })
			if secErr == nil {
				seenClaim := map[string]bool{}
				for _, sec := range secs {
					records, recErr := safeMeta(func() ([]storage.ClaimRecord, error) { return e.Meta.ListClaimsBySection(ctx, sec.SectionID) })
					if recErr != nil {
						continue
					}
					for _, rec := range records {
						if rec.BookID != "" && rec.BookID != bookID {
							continue
						}
						if rec.ClaimID != "" && seenClaim[rec.ClaimID] {
							continue
						}
						if rec.ClaimID != "" {
							seenClaim[rec.ClaimID] = true
						}
						cardID := rec.CardID
						if cardID == "" {
							cardID = "claim:" + rec.ClaimID
						}
						bookCards = append(bookCards, model.SectionCard{
							CardID: cardID, BookID: bookID, RevisionID: bk.ActiveRevID,
							SectionID: rec.SectionID,
							Claims: []model.Claim{{
								ClaimID: rec.ClaimID, Proposition: rec.Proposition,
								Proposer: rec.Proposer, AuthorStance: model.AuthorStance(rec.AuthorStance),
								Modality: model.Modality(rec.Modality), EvidenceQuote: rec.EvidenceQuote,
								AnchorID: rec.AnchorID,
							}},
						})
					}
				}
			}
		}
	}
	var bookUnits []model.EvidenceUnit
	if e.Meta != nil {
		if units, uErr := safeMeta(func() ([]model.EvidenceUnit, error) { return e.Meta.ListUnitsByBook(ctx, bookID) }); uErr == nil {
			bookUnits = units
		}
	}
	for _, a := range bookAnchors {
		if a.AttributionDrift {
			drift := ImpactAttributionDrift{
				AnchorID: a.AnchorID, BookID: a.BookID, RevisionID: a.RevisionID,
				SectionID: a.SectionID, BlockID: a.BlockID, Note: a.AttributionDriftNote,
				Reason: "attribution_drift", Attribution: a.Attribution,
			}
			addBacklinkAffected(a.AnchorID, "attribution_drift", true)
			drift.WikiSlugs = slices.Sorted(func(yield func(string) bool) {
				seen := map[string]bool{}
				for _, p := range pages {
					if slices.Contains(pageAnchorIDs(p), a.AnchorID) {
						if !seen[p.Slug] {
							seen[p.Slug] = true
							if !yield(p.Slug) {
								return
							}
						}
					}
				}
				if e.Meta != nil {
					if bls, bErr := safeMeta(func() ([]model.Backlink, error) {
						return e.Meta.ListBacklinksForAnchor(ctx, a.AnchorID)
					}); bErr == nil {
						for _, bl := range bls {
							if bl.WikiSlug != "" && !seen[bl.WikiSlug] {
								seen[bl.WikiSlug] = true
								if !yield(bl.WikiSlug) {
									return
								}
							}
						}
					}
				}
			})
			report.AttributionDrifts = append(report.AttributionDrifts, drift)
		}
		switch a.Status {
		case model.AnchorOrphaned:
			addBacklinkAffected(a.AnchorID, "anchor_orphaned", false)
		case model.AnchorNeedsReview:
			addBacklinkAffected(a.AnchorID, "anchor_needs_review", false)
		case model.AnchorActive:
			if a.RevisionID != "" {
				if bk, bErr := safeMeta(func() (*model.Book, error) { return e.Meta.GetBook(ctx, bookID) }); bErr == nil && bk != nil && bk.ActiveRevID != "" && bk.ActiveRevID != a.RevisionID {
					addBacklinkAffected(a.AnchorID, "revision_mismatch", false)
				}
			}
			if a.BlockID != "" && e.Meta != nil {
				if _, blkErr := safeMeta(func() (*model.Block, error) { return e.Meta.GetBlock(ctx, a.BlockID) }); blkErr != nil {
					addBacklinkAffected(a.AnchorID, "missing_block", false)
				}
			}
		}
	}
	// A source page whose stored card hashes no longer match the current cards is stale.
	if sourcePage, ok := pageIdx[bookID]; ok && len(bookCards) > 0 {
		_, curHash, hErr := cardHashes(bookCards)
		if hErr == nil && sourcePage.Frontmatter.SourceCardsHash != "" && sourcePage.Frontmatter.SourceCardsHash != curHash {
			addAffected(sourcePage.Slug, sourcePage.Frontmatter.Title, sourcePage.RelPath, "source_cards_changed", "", false)
		}
	}
	// Subscription matching: match new book claims/mentions against existing concepts and questions.
	conceptByID := map[string]model.Concept{}
	var subs []struct {
		slug  string
		title string
		terms []string
		kind  string
		gap   bool
	}
	addSub := func(slug, title, kind string, terms []string, gap bool) {
		clean := make([]string, 0, len(terms))
		for _, t := range terms {
			t = strings.TrimSpace(strings.ToLower(t))
			if t != "" && utf8.RuneCountInString(t) >= 2 && !slices.Contains(clean, t) {
				clean = append(clean, t)
			}
		}
		if len(clean) > 0 {
			subs = append(subs, struct {
				slug  string
				title string
				terms []string
				kind  string
				gap   bool
			}{slug, title, clean, kind, gap})
		}
	}
	for _, c := range concepts {
		conceptByID[c.ConceptID] = c
		terms := append([]string{c.Canonical, c.ConceptID}, c.Aliases...)
		addSub(c.ConceptID, c.Canonical, "concept", terms, false)
	}
	gapMarkers := []string{"库中空白", "暂无", "空白", "未覆盖", "待补充", "未找到", "缺少", "尚无", "gap", "not found", "no direct evidence", "本次已核范围未找到"}
	for _, p := range pages {
		if p.Slug == "index" || p.Slug == "log" || p.Slug == bookID {
			continue
		}
		kind := p.Frontmatter.PageType
		if kind != "question" && kind != "concept" && kind != "entity" && kind != "topic" && kind != "work" {
			continue
		}
		bodyLower := strings.ToLower(p.Body)
		hasGap := kind == "question"
		if !hasGap {
			for _, marker := range gapMarkers {
				if strings.Contains(bodyLower, marker) {
					hasGap = true
					break
				}
			}
		}
		terms := []string{p.Frontmatter.Title, strings.TrimPrefix(p.Slug, "q_"), strings.TrimPrefix(p.Slug, "c_")}
		terms = append(terms, p.Frontmatter.Concepts...)
		for _, cid := range p.Frontmatter.Concepts {
			if c, ok := conceptByID[cid]; ok {
				terms = append(terms, c.Canonical)
				terms = append(terms, c.Aliases...)
			}
		}
		addSub(p.Slug, p.Frontmatter.Title, kind, terms, hasGap)
	}
	type claimHay struct {
		cardID      string
		anchorID    string
		claimID     string
		proposition string
		stance      model.AuthorStance
		counter     bool
	}
	var hays []claimHay
	for _, card := range bookCards {
		for _, cl := range card.Claims {
			stance := cl.AuthorStance
			propLower := strings.ToLower(cl.Proposition)
			counter := stance == model.StanceRefute || stance == model.StanceIronic
			for _, kw := range []string{"反例", "反驳", "并非", "并不", "不是", "不成立", "相反", "质疑", "counterexample", "refute", "contrary", "opposes", "not true"} {
				if strings.Contains(propLower, kw) {
					counter = true
					break
				}
			}
			hays = append(hays, claimHay{
				cardID: card.CardID, anchorID: cl.AnchorID, claimID: cl.ClaimID,
				proposition: cl.Proposition, stance: stance, counter: counter,
			})
		}
		hayMentions := make([]string, 0, len(card.Mentions))
		for _, m := range card.Mentions {
			hayMentions = append(hayMentions, m.Surface)
		}
		if len(card.Claims) == 0 && (strings.TrimSpace(card.Summary) != "" || len(hayMentions) > 0) {
			hays = append(hays, claimHay{
				cardID: card.CardID, proposition: strings.Join(append([]string{card.Summary}, hayMentions...), " "),
			})
		}
	}
	for _, unit := range bookUnits {
		counter := unit.Kind == "counterargument" || strings.Contains(strings.ToLower(unit.Statement), "反例") || strings.Contains(strings.ToLower(unit.Statement), "反驳")
		anchorID := ""
		for _, ev := range unit.Evidence {
			if ev.AnchorID != "" {
				anchorID = ev.AnchorID
				break
			}
		}
		hays = append(hays, claimHay{
			anchorID: anchorID, proposition: unit.Statement,
			stance: model.AuthorStance(strings.ToLower(string(unit.Voice.AuthorStance))), counter: counter,
		})
	}
	gapSeen := map[string]bool{}
	counterSeen := map[string]bool{}
	for _, hay := range hays {
		proposition := strings.TrimSpace(hay.proposition)
		if proposition == "" {
			continue
		}
		hayLower := strings.ToLower(proposition)
		for _, sub := range subs {
			matchedTerm := ""
			for _, term := range sub.terms {
				if strings.Contains(hayLower, term) {
					matchedTerm = term
					break
				}
			}
			if matchedTerm == "" {
				continue
			}
			if sub.gap {
				key := sub.slug + "\x1f" + hay.cardID + "\x1f" + proposition
				if !gapSeen[key] {
					gapSeen[key] = true
					report.GapCandidates = append(report.GapCandidates, ImpactGapCandidate{
						BookID: bookID, Slug: sub.slug, WikiSlug: sub.slug, Title: sub.title,
						Term: matchedTerm, CardID: hay.cardID, AnchorID: hay.anchorID,
						Proposition: proposition, Reason: "gap_fill",
					})
				}
			}
			if hay.counter {
				key := sub.slug + "\x1f" + hay.cardID + "\x1f" + proposition
				if !counterSeen[key] {
					counterSeen[key] = true
					report.CounterevidenceCandidates = append(report.CounterevidenceCandidates, ImpactCounterevidenceCandidate{
						BookID: bookID, Slug: sub.slug, WikiSlug: sub.slug, Title: sub.title,
						Term: matchedTerm, CardID: hay.cardID, AnchorID: hay.anchorID,
						ClaimID: hay.claimID, Proposition: proposition, Stance: string(hay.stance),
						Reason: "new_counterexample",
					})
				}
			}
		}
	}
	slugs := make([]string, 0, len(affected))
	for slug := range affected {
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)
	for _, slug := range slugs {
		entry := affected[slug]
		slices.Sort(entry.AnchorIDs)
		report.AffectedPages = append(report.AffectedPages, *entry)
	}
	sort.Slice(report.AttributionDrifts, func(i, j int) bool {
		return report.AttributionDrifts[i].AnchorID < report.AttributionDrifts[j].AnchorID
	})
	sort.SliceStable(report.GapCandidates, func(i, j int) bool {
		a, b := report.GapCandidates[i], report.GapCandidates[j]
		if a.Slug != b.Slug {
			return a.Slug < b.Slug
		}
		if a.CardID != b.CardID {
			return a.CardID < b.CardID
		}
		return a.Proposition < b.Proposition
	})
	sort.SliceStable(report.CounterevidenceCandidates, func(i, j int) bool {
		a, b := report.CounterevidenceCandidates[i], report.CounterevidenceCandidates[j]
		if a.Slug != b.Slug {
			return a.Slug < b.Slug
		}
		if a.CardID != b.CardID {
			return a.CardID < b.CardID
		}
		return a.Proposition < b.Proposition
	})
	return report, nil
}
