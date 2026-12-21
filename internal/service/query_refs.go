package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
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
	if s.Meta == nil {
		return "orphaned", "", errors.New("metadata store unavailable")
	}
	bk, err := s.Meta.GetBook(ctx, ref.BookID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "source_removed", "", nil
		}
		return "orphaned", "", err
	}
	bookTitle = bk.Title
	if bk.ActiveRevID != ref.RevisionID {
		return "needs_review", bookTitle, nil
	}
	blk, err := s.Meta.GetBlock(ctx, ref.BlockID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "orphaned", bookTitle, nil
		}
		return "orphaned", bookTitle, err
	}
	if ref.RawStart < 0 || ref.RawEnd > len(blk.RawText) || ref.RawStart >= ref.RawEnd {
		return "needs_review", bookTitle, nil
	}
	if blk.RawText[ref.RawStart:ref.RawEnd] != ref.Exact {
		return "needs_review", bookTitle, nil
	}
	return "active", bookTitle, nil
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

	replacedMD := markdown
	for _, ref := range refs {
		if ref.QRefID == "" || !strings.Contains(replacedMD, ref.QRefID) {
			continue
		}
		bk, err := s.Meta.GetBook(ctx, ref.BookID)
		if err != nil {
			return nil, fmt.Errorf("promote %s: source book missing: %w", ref.QRefID, err)
		}
		doc, err := readDocument(s.Lib.DocIRPath(bk.BookID, bk.ActiveRevID))
		if err != nil {
			return nil, fmt.Errorf("promote %s: load doc-ir: %w", ref.QRefID, err)
		}
		if bk.ActiveRevID != ref.RevisionID {
			return nil, fmt.Errorf("promote %s: source revision changed (%s -> %s)", ref.QRefID, ref.RevisionID, bk.ActiveRevID)
		}
		a, err := anchor.MintAnchorAt(doc, ref.BlockID, ref.RawStart, ref.RawEnd)
		if err != nil {
			return nil, fmt.Errorf("promote %s: %w", ref.QRefID, err)
		}
		if a.Exact != ref.Exact {
			return nil, fmt.Errorf("promote %s: quote mismatch", ref.QRefID)
		}
		if err := s.Meta.SaveAnchor(ctx, a); err != nil {
			return nil, err
		}
		existing, _, _ := s.loadAnchorRecords(bk.BookID)
		found := false
		for _, ea := range existing {
			if ea.AnchorID == a.AnchorID {
				found = true
				break
			}
		}
		if !found {
			existing = append(existing, *a)
			if err := persistBookAnchors(s.Lib, bk.BookID, existing); err != nil {
				return nil, err
			}
		}
		replacedMD = strings.ReplaceAll(replacedMD, ref.QRefID, a.AnchorID)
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
	return s.writeWikiPage(ctx, "notes/"+fm.Slug+".md", rendered)
}

var _ = os.ErrNotExist
