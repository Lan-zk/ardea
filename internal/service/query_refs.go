package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
	"github.com/Lan-zk/ardea/internal/wiki"
	"github.com/Lan-zk/ardea/internal/workspace"
)

// PreflightResult summarizes fast local index probing before running a full LLM query.
type PreflightResult struct {
	TotalHits          int            `json:"total_hits"`
	TagCounts          map[string]int `json:"tag_counts,omitempty"`
	CrossDomainWarning string         `json:"cross_domain_warning,omitempty"`
	OutOfScopeCount    int            `json:"out_of_scope_count,omitempty"`
}

// PreflightQuery runs a fast, local-only lexical + SQLite tag distribution probe
// (zero remote embedding calls) to detect cross-domain ambiguity or out-of-scope hits.
func (s *Service) PreflightQuery(ctx context.Context, scope model.Scope, question string) (*PreflightResult, error) {
	res := &PreflightResult{TagCounts: map[string]int{}}
	if s.Lexical == nil || s.Meta == nil || strings.TrimSpace(question) == "" {
		return res, nil
	}
	scope = model.NormalizeScope(scope)
	var scopedIDs []string
	if !scope.IsEmpty() {
		var err error
		scopedIDs, err = s.ResolveScope(ctx, scope)
		if err != nil {
			return nil, err
		}
	}
	hits, err := s.Lexical.Search(ctx, storage.SearchQuery{Query: question, Limit: 24})
	if err != nil {
		return nil, err
	}
	books, err := s.Meta.ListBooks(ctx)
	if err != nil {
		return nil, err
	}
	bookMap := make(map[string]model.Book, len(books))
	for _, b := range books {
		bookMap[b.BookID] = b
	}
	inScope := map[string]bool{}
	for _, id := range scopedIDs {
		inScope[id] = true
	}

	topTags := map[string]int{}
	for _, h := range hits {
		res.TotalHits++
		if !scope.IsEmpty() && !inScope[h.BookID] {
			res.OutOfScopeCount++
			continue
		}
		bk := bookMap[h.BookID]
		for _, tag := range bk.Tags {
			top := strings.SplitN(tag, "/", 2)[0]
			if top != "" {
				topTags[top]++
			}
		}
	}
	res.TagCounts = topTags
	if len(topTags) >= 2 {
		distinct := 0
		for _, cnt := range topTags {
			if cnt >= 2 {
				distinct++
			}
		}
		if distinct >= 2 {
			res.CrossDomainWarning = fmt.Sprintf("检索同时命中 %d 个不同学科标签域，建议按需收窄范围或做跨领域对比", distinct)
		}
	}
	return res, nil
}

// VerifyQueryRef checks whether a workspace-private QueryRef still resolves verbatim
// against the active revision of its source book.
func (s *Service) VerifyQueryRef(ctx context.Context, ref workspace.QueryRef) (status string, bookTitle string, err error) {
	return storage.VerifyQueryRefSpan(ctx, s.Meta, ref.BookID, ref.RevisionID, ref.BlockID, ref.Exact, ref.RawStart, ref.RawEnd)
}

// PromoteQueryRefsAndSaveNote promotes workspace-private qref_* citations into durable
// shared anchors under library lock before publishing a user thread note to wiki/.
func (s *Service) PromoteQueryRefsAndSaveNote(ctx context.Context, threadID, msgID, title, markdown string, refs []workspace.QueryRef) (*model.WikiPage, error) {
	if !noteMessageID.MatchString(msgID) {
		return nil, errors.New("invalid message ID")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return nil, err
	}
	defer unlock()

	// Phase 1: Validate all referenced qrefs and read existing anchor files strictly before writing anything.
	type preparedPromotion struct {
		qrefID string
		anchor model.Anchor
	}
	var promotions []preparedPromotion
	byBook := map[string][]model.Anchor{}
	seenBookOrder := []string{}
	docCache := map[string]*model.CanonicalDocument{}
	replacedMD := markdown
	for _, ref := range refs {
		if ref.QRefID == "" || !strings.Contains(replacedMD, ref.QRefID) {
			continue
		}
		bk, err := s.Meta.GetBook(ctx, ref.BookID)
		if err != nil {
			return nil, fmt.Errorf("promote %s: source book missing: %w", ref.QRefID, err)
		}
		if ref.RevisionID == "" || bk.ActiveRevID != ref.RevisionID {
			return nil, fmt.Errorf("promote %s: source revision changed (%s -> %s)", ref.QRefID, ref.RevisionID, bk.ActiveRevID)
		}
		doc := docCache[bk.BookID]
		if doc == nil {
			doc, err = readDocument(s.Lib.DocIRPath(bk.BookID, bk.ActiveRevID))
			if err != nil {
				return nil, fmt.Errorf("promote %s: load doc-ir: %w", ref.QRefID, err)
			}
			docCache[bk.BookID] = doc
		}
		a, err := anchor.MintAnchorAt(doc, ref.BlockID, ref.RawStart, ref.RawEnd)
		if err != nil {
			return nil, fmt.Errorf("promote %s: %w", ref.QRefID, err)
		}
		if ref.Exact == "" || a.Exact != ref.Exact {
			return nil, fmt.Errorf("promote %s: quote mismatch", ref.QRefID)
		}
		if _, loaded := byBook[bk.BookID]; !loaded {
			existing, _, loadErr := s.loadAnchorRecords(bk.BookID)
			if loadErr != nil {
				return nil, fmt.Errorf("promote %s: load existing anchors: %w", ref.QRefID, loadErr)
			}
			byBook[bk.BookID] = existing
			seenBookOrder = append(seenBookOrder, bk.BookID)
		}
		promotions = append(promotions, preparedPromotion{qrefID: ref.QRefID, anchor: *a})
		replacedMD = strings.ReplaceAll(replacedMD, ref.QRefID, a.AnchorID)
	}

	rel := "notes/thread-" + msgID + ".md"
	if existing, done, err := s.checkExistingThreadNoteLocked(rel, replacedMD); err != nil {
		return nil, err
	} else if done {
		return existing, nil
	}

	// Phase 2: Persist deduplicated anchors atomically per book and into SQLite.
	var toSaveSQLite []model.Anchor
	for _, p := range promotions {
		existing := byBook[p.anchor.BookID]
		found := false
		for _, ea := range existing {
			if ea.AnchorID == p.anchor.AnchorID {
				found = true
				break
			}
		}
		if !found {
			byBook[p.anchor.BookID] = append(existing, p.anchor)
		}
		toSaveSQLite = append(toSaveSQLite, p.anchor)
	}
	for _, bookID := range seenBookOrder {
		if err := persistBookAnchors(s.Lib, bookID, byBook[bookID]); err != nil {
			return nil, err
		}
	}
	if len(toSaveSQLite) > 0 {
		if err := s.Meta.SaveAnchors(ctx, toSaveSQLite); err != nil {
			return nil, err
		}
	}

	fm := model.WikiFrontmatter{
		Title:     title,
		Slug:      "thread-" + msgID,
		PageType:  "note",
		Locked:    true,
		UpdatedAt: time.Now().UTC(),
	}
	rendered, err := wiki.RenderHumanEditedPage(nil, fm, replacedMD)
	if err != nil {
		return nil, err
	}
	page, err := s.writeWikiPage(ctx, rel, rendered)
	if err != nil {
		return nil, err
	}
	if err := s.indexAndLogThreadNote(fm.Slug, fm.Title); err != nil {
		return nil, err
	}
	return page, nil
}
