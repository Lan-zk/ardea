package storage

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// VerifyQueryRefSpan strictly verifies a QueryRef's book, active revision, block ownership,
// and verbatim UTF-8 byte span against MetaStore.
func VerifyQueryRefSpan(ctx context.Context, meta MetaStore, bookID, revID, blockID, exact string, rawStart, rawEnd int) (status, bookTitle string, err error) {
	if meta == nil {
		return "orphaned", "", errors.New("metadata store unavailable")
	}
	if strings.TrimSpace(bookID) == "" || strings.TrimSpace(blockID) == "" || strings.TrimSpace(exact) == "" {
		return "needs_review", "", nil
	}
	bk, err := meta.GetBook(ctx, bookID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "source_removed", "", nil
		}
		return "orphaned", "", err
	}
	bookTitle = bk.Title
	if strings.TrimSpace(revID) == "" || bk.ActiveRevID != revID {
		return "needs_review", bookTitle, nil
	}
	blk, err := meta.GetBlock(ctx, blockID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "orphaned", bookTitle, nil
		}
		return "orphaned", bookTitle, err
	}
	if blk.BookID != bookID || (blk.RevisionID != "" && blk.RevisionID != bk.ActiveRevID) {
		return "needs_review", bookTitle, nil
	}
	if rawStart > 0 || rawEnd > 0 {
		if rawStart < 0 || rawStart >= rawEnd || rawEnd > len(blk.RawText) {
			return "needs_review", bookTitle, nil
		}
		if blk.RawText[rawStart:rawEnd] != exact {
			return "needs_review", bookTitle, nil
		}
	} else if strings.Count(blk.RawText, exact) != 1 {
		return "needs_review", bookTitle, nil
	}
	return "active", bookTitle, nil
}
