// Package eval scores single-relevant-passage retrieval and grounded book claims.
package eval

import (
	"context"
	"fmt"
	"slices"

	"github.com/Lan-zk/ardea/internal/anchor"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/service"
	"github.com/Lan-zk/ardea/internal/storage"
)

type EvalReport struct {
	LexicalRecall, SemanticRecall, HybridRecall               float64
	AliasMergeAccuracy, StanceAccuracy, QuoteBackfillAccuracy float64
	TotalCases                                                int
}

type retrievalCase struct {
	query, book, section string
}

// Each query has one relevant section. Score lexical and semantic at 1,
// and require both channel leaders to survive fusion at 2.
func retrieve(ctx context.Context, s *service.Service, mode storage.SearchMode, c retrievalCase, lexicalBook string) error {
	q := storage.SearchQuery{Mode: mode, Query: c.query, Limit: 1, MaxPerBook: 1, RRFK: 60}
	if mode == storage.SearchHybrid {
		// Request more than the corpus size so duplicate books cannot hide below the cutoff.
		q.Limit = 20
	}
	hits, err := s.Search(ctx, q)
	if err != nil {
		return err
	}
	if len(hits) == 0 {
		return fmt.Errorf("no hits")
	}
	if mode == storage.SearchHybrid {
		seen := map[string]bool{}
		for _, h := range hits {
			if seen[h.BookID] {
				return fmt.Errorf("book cap exceeded for %s", h.BookTitle)
			}
			seen[h.BookID] = true
		}
		if len(hits) < 2 || hits[0].Score < 1.0/61-1e-12 || hits[1].Score < 1.0/61-1e-12 {
			return fmt.Errorf("expected two distinct rank-one RRF contributions, got %v", hits)
		}
		hits = hits[:2]
		if hits[0].BookTitle != lexicalBook && hits[1].BookTitle != lexicalBook {
			return fmt.Errorf("missing lexical leader %s", lexicalBook)
		}
	}
	for _, h := range hits {
		if h.Source != string(mode) {
			return fmt.Errorf("unexpected source %s", h.Source)
		}
		if h.BookTitle == c.book {
			sec, err := s.Meta.GetSection(ctx, h.SectionID)
			if err != nil {
				return err
			}
			if sec != nil && sec.Title == c.section {
				return nil
			}
		}
	}
	return fmt.Errorf("want %s/%s, got %v", c.book, c.section, hits)
}

func exactQuote(ctx context.Context, s *service.Service, id, bookID, title, want string) error {
	lookup := func(key string) (*model.Anchor, *model.Book, error) {
		a, err := s.Meta.GetAnchor(ctx, key)
		if err != nil || a == nil {
			return nil, nil, fmt.Errorf("anchor %s unavailable: %v", key, err)
		}
		b, err := s.Meta.GetBook(ctx, a.BookID)
		return a, b, err
	}
	a, _, err := lookup(id)
	if err != nil {
		return err
	}
	if a.BookID != bookID {
		return fmt.Errorf("wrong source book %s", a.BookID)
	}
	// An existing, forged definition must be replaced along with the inline placeholder.
	input := fmt.Sprintf("{{quote:%s}}\n\n[^%s]: altered\n", id, id)
	got, ids, err := anchor.BackfillMarkdown(input, lookup)
	if err != nil {
		return err
	}
	loc := ""
	if a.PageLabel != "" {
		loc = "(" + a.PageLabel + ")"
	}
	expected := fmt.Sprintf("“%s”[^%s]\n\n[^%s]: 《%s》%s: \"%s\"\n", want, id, id, title, loc, want)
	if got != expected || !slices.Equal(ids, []string{id}) {
		return fmt.Errorf("want %q, got %q (%v)", expected, got, ids)
	}
	return nil
}
