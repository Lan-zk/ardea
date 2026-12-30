package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lan-zk/ardea/internal/library"
	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

// ResolveScope translates a Scope into matching book IDs.
// An empty scope returns nil, nil; a non-empty scope with no matches returns
// an empty non-nil slice so callers can distinguish "no constraint" from "0 hits".
func (s *Service) ResolveScope(ctx context.Context, scope model.Scope) ([]string, error) {
	scope = model.NormalizeScope(scope)
	if scope.IsEmpty() {
		return nil, nil
	}
	if s.Meta == nil {
		return nil, errors.New("metadata store unavailable for scope resolution")
	}
	ids, err := s.Meta.ResolveBookIDsByScope(ctx, scope)
	if err != nil {
		return nil, err
	}
	if ids == nil {
		ids = []string{}
	}
	return ids, nil
}

// refreshCurationBooksLocked reloads curation/books.yaml into the library snapshot.
func (s *Service) refreshCurationBooksLocked() (model.CurationBooks, error) {
	cb, err := library.LoadCurationBooks(filepath.Join(s.Lib.Root, "curation"))
	if err != nil {
		return model.CurationBooks{}, err
	}
	s.Lib.Books = cb
	return cb, nil
}

// applyClassificationToBook overlays curation/books.yaml (or legacy Genre) onto b.
func (s *Service) applyClassificationToBook(b *model.Book) {
	if b == nil {
		return
	}
	if _, recorded := s.Lib.Books.Books[b.BookID]; !recorded &&
		strings.TrimSpace(b.TagSource) == model.TagSourceHuman &&
		(strings.TrimSpace(b.Profile) != "" || len(model.NormalizeTags(b.Tags)) > 0) {
		return
	}
	library.ApplyBookClassification(b, s.Lib.Classification(b.BookID, b.Genre))
}

func (s *Service) effectiveClassification(ctx context.Context, bookID, legacyGenre string) (model.BookClassification, error) {
	if _, ok := s.Lib.Books.Books[bookID]; ok {
		return s.Lib.Classification(bookID, legacyGenre), nil
	}
	if s.Meta != nil {
		b, err := s.Meta.GetBook(ctx, bookID)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				return model.BookClassification{}, err
			}
		} else if b != nil && (strings.TrimSpace(b.TagSource) != "" || strings.TrimSpace(b.Profile) != "" || len(model.NormalizeTags(b.Tags)) > 0 || strings.TrimSpace(b.WorkID) != "" || b.IndexOnly) {
			return model.BookClassification{
				Title:            b.Title,
				Author:           b.Author,
				WorkID:           b.WorkID,
				IndexOnly:        b.IndexOnly,
				Profile:          b.Profile,
				Tags:             b.Tags,
				TagSource:        b.TagSource,
				ParserHint:       b.ParserHint,
				SuggestedTags:    b.SuggestedTags,
				SuggestedProfile: b.SuggestedProfile,
			}, nil
		}
	}
	return s.Lib.Classification(bookID, legacyGenre), nil
}

// SetBookClassification records a human-confirmed classification in
// curation/books.yaml and refreshes SQLite and Bleve.
func (s *Service) SetBookClassification(ctx context.Context, bookID string, c model.BookClassification) error {
	return s.setBookClassification(ctx, bookID, &c)
}

func (s *Service) ResetBookParserHint(ctx context.Context, bookID string) error {
	return s.setBookClassification(ctx, bookID, nil)
}

func (s *Service) setBookClassification(ctx context.Context, bookID string, c *model.BookClassification) error {
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return errors.New("empty book_id")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()

	cb, err := s.refreshCurationBooksLocked()
	if err != nil {
		return err
	}
	rec := cb.Books[bookID]
	if c == nil {
		rec, err = s.effectiveClassification(ctx, bookID, "")
		if err != nil {
			return err
		}
		// An empty curation record would mask legacy genre and metadata defaults.
		if rec.ParserHint == "" {
			return nil
		}
		rec.ParserHint = ""
	} else {
		rec.Profile = model.NormalizeProfile(c.Profile)
		rec.Tags = model.NormalizeTags(c.Tags)
		rec.TagSource = model.TagSourceHuman
		rec.SuggestedTags = model.NormalizeTags(c.SuggestedTags)
		rec.SuggestedProfile = model.NormalizeProfile(c.SuggestedProfile)
		if hint := strings.TrimSpace(c.ParserHint); hint != "" {
			rec.ParserHint = hint
		}
		if t := strings.TrimSpace(c.Title); t != "" {
			rec.Title = t
		}
		if a := strings.TrimSpace(c.Author); a != "" {
			rec.Author = a
		}
		if w := strings.TrimSpace(c.WorkID); w != "" {
			rec.WorkID = w
		}
		if c.IndexOnly {
			rec.IndexOnly = true
		}
		if lens := strings.ToLower(strings.TrimSpace(c.PrimaryLens)); lens != "" {
			rec.PrimaryLens = lens
		}
		if len(c.SecondaryLenses) > 0 {
			rec.SecondaryLenses = normalizeLensList(c.SecondaryLenses)
		}
		if len(c.SectionLensOverrides) > 0 {
			rec.SectionLensOverrides = normalizeLensOverrides(c.SectionLensOverrides)
		}
	}
	if s.Meta != nil {
		if _, err := s.Meta.GetBook(ctx, bookID); err != nil {
			return err
		}
	}
	cb.Books[bookID] = rec
	if err := library.SaveCurationBooks(s.Lib.Root, cb); err != nil {
		return err
	}
	s.Lib.Books = cb
	if loaded, err := library.LoadCurationBooks(filepath.Join(s.Lib.Root, "curation")); err == nil {
		s.Lib.Books = loaded
		cb = loaded
	}
	return s.syncBookClassification(ctx, bookID, cb.Books[bookID])
}

func normalizeLensList(lenses []string) []string {
	if len(lenses) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(lenses))
	out := make([]string, 0, len(lenses))
	for _, raw := range lenses {
		l := strings.ToLower(strings.TrimSpace(raw))
		if l == "" || seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeLensOverrides(overrides []model.SectionLensOverride) []model.SectionLensOverride {
	if len(overrides) == 0 {
		return nil
	}
	out := make([]model.SectionLensOverride, 0, len(overrides))
	for _, ov := range overrides {
		ov.Lens = strings.ToLower(strings.TrimSpace(ov.Lens))
		out = append(out, ov)
	}
	return out
}

// SetBookLens explicitly updates (or clears when empty) a book's reading lens
// configuration in curation/books.yaml without overwriting other fields.
func (s *Service) SetBookLens(ctx context.Context, bookID string, primary string, secondary []string, overrides []model.SectionLensOverride) (model.BookClassification, error) {
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return model.BookClassification{}, errors.New("empty book_id")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return model.BookClassification{}, err
	}
	defer unlock()

	cb, err := s.refreshCurationBooksLocked()
	if err != nil {
		return model.BookClassification{}, err
	}
	if s.Meta != nil {
		if _, err := s.Meta.GetBook(ctx, bookID); err != nil {
			return model.BookClassification{}, err
		}
	}
	rec := cb.Books[bookID]
	rec.PrimaryLens = strings.ToLower(strings.TrimSpace(primary))
	rec.SecondaryLenses = normalizeLensList(secondary)
	rec.SectionLensOverrides = normalizeLensOverrides(overrides)
	cb.Books[bookID] = rec
	if err := library.SaveCurationBooks(s.Lib.Root, cb); err != nil {
		return model.BookClassification{}, err
	}
	s.Lib.Books = cb
	if loaded, err := library.LoadCurationBooks(filepath.Join(s.Lib.Root, "curation")); err == nil {
		s.Lib.Books = loaded
		cb = loaded
	}
	if err := s.syncBookClassification(ctx, bookID, cb.Books[bookID]); err != nil {
		return model.BookClassification{}, err
	}
	return cb.Books[bookID], nil
}

// ApplyAISuggestedTags stores AI-suggested tags/profile without ever overriding
// human-confirmed Tags or Profile.
func (s *Service) ApplyAISuggestedTags(ctx context.Context, bookID string, tags []string, profile string) error {
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return errors.New("empty book_id")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()
	return s.applyAISuggestedTagsLocked(ctx, bookID, tags, profile)
}

func (s *Service) applyAISuggestedTagsLocked(ctx context.Context, bookID string, tags []string, profile string) error {
	cb, err := s.refreshCurationBooksLocked()
	if err != nil {
		return err
	}
	var legacyGenre string
	if s.Meta != nil {
		b, err := s.Meta.GetBook(ctx, bookID)
		if err != nil {
			return err
		}
		legacyGenre = b.Genre
	}
	current, err := s.effectiveClassification(ctx, bookID, legacyGenre)
	if err != nil {
		return err
	}
	updated := library.MergeAISuggestedClassification(current, tags, profile)
	cb.Books[bookID] = updated
	if err := library.SaveCurationBooks(s.Lib.Root, cb); err != nil {
		return err
	}
	s.Lib.Books = cb
	if loaded, err := library.LoadCurationBooks(filepath.Join(s.Lib.Root, "curation")); err == nil {
		s.Lib.Books = loaded
	}
	if s.Meta == nil || strings.TrimSpace(current.TagSource) == model.TagSourceHuman {
		return nil
	}
	return s.syncBookClassification(ctx, bookID, updated)
}

func (s *Service) syncBookClassification(ctx context.Context, bookID string, c model.BookClassification) error {
	if s.Meta == nil {
		return nil
	}
	book, err := s.Meta.GetBook(ctx, bookID)
	if err != nil {
		return err
	}
	var doc *model.CanonicalDocument
	if loaded, rErr := readDocument(s.Lib.DocIRPath(bookID, book.ActiveRevID)); rErr == nil {
		doc = loaded
	} else if !os.IsNotExist(rErr) {
		return fmt.Errorf("read doc-ir for %s: %w", bookID, rErr)
	}
	resolved := c
	if doc != nil {
		if strings.TrimSpace(resolved.Title) == "" {
			resolved.Title = doc.Book.Title
		}
		if strings.TrimSpace(resolved.Author) == "" {
			resolved.Author = doc.Book.Author
		}
	}
	if err := s.Meta.UpdateBookClassification(ctx, bookID, resolved); err != nil {
		return err
	}
	if s.Lexical == nil || doc == nil {
		return nil
	}
	library.ApplyBookClassification(&doc.Book, resolved)
	if err := s.Lexical.DeleteBook(ctx, bookID); err != nil {
		return err
	}
	syncBleveDisambiguation(s.Lib, s.Lexical)
	return s.Lexical.IndexDocument(ctx, doc, s.buildConceptMap(ctx))
}

// UpdateBookMetadata updates a book's curated title, author, work_id, and index_only flag.
func (s *Service) UpdateBookMetadata(ctx context.Context, bookID, title, author, workID string, indexOnly bool) error {
	bookID = strings.TrimSpace(bookID)
	if bookID == "" {
		return errors.New("empty book_id")
	}
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()

	cb, err := s.refreshCurationBooksLocked()
	if err != nil {
		return err
	}
	rec := cb.Books[bookID]
	rec.Title = strings.TrimSpace(title)
	rec.Author = strings.TrimSpace(author)
	rec.WorkID = strings.TrimSpace(workID)
	rec.IndexOnly = indexOnly
	if rec.TagSource == "" {
		rec.TagSource = model.TagSourceHuman
	}
	if s.Meta != nil {
		if _, err := s.Meta.GetBook(ctx, bookID); err != nil {
			return err
		}
	}
	cb.Books[bookID] = rec
	if err := library.SaveCurationBooks(s.Lib.Root, cb); err != nil {
		return err
	}
	s.Lib.Books = cb
	return s.syncBookClassification(ctx, bookID, rec)
}

// SaveShelves persists custom saved shelves in curation/taxonomy.yaml while preserving SKOS relations.
func (s *Service) SaveShelves(ctx context.Context, shelves []model.ShelfDefinition) error {
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()
	existing, err := library.LoadCurationTaxonomy(filepath.Join(s.Lib.Root, "curation"))
	if err != nil {
		return err
	}
	ct := model.CurationTaxonomy{Shelves: shelves, Relations: existing.Relations}
	if err := library.SaveCurationTaxonomy(s.Lib.Root, ct); err != nil {
		return err
	}
	loaded, err := library.LoadCurationTaxonomy(filepath.Join(s.Lib.Root, "curation"))
	if err != nil {
		return err
	}
	s.Lib.SetTaxonomy(loaded)
	s.syncBleveCuration()
	return nil
}

// SaveConceptRelations persists SKOS concept relations in curation/taxonomy.yaml while preserving shelves.
func (s *Service) SaveConceptRelations(ctx context.Context, relations []model.ConceptRelation) error {
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()
	existing, err := library.LoadCurationTaxonomy(filepath.Join(s.Lib.Root, "curation"))
	if err != nil {
		return err
	}
	ct := model.CurationTaxonomy{Shelves: existing.Shelves, Relations: relations}
	if err := library.SaveCurationTaxonomy(s.Lib.Root, ct); err != nil {
		return err
	}
	loaded, err := library.LoadCurationTaxonomy(filepath.Join(s.Lib.Root, "curation"))
	if err != nil {
		return err
	}
	s.Lib.SetTaxonomy(loaded)
	s.syncBleveCuration()
	return nil
}

// SetPinnedPages persists the authoritative pinned Wiki slugs in curation/pins.yaml.
func (s *Service) SetPinnedPages(ctx context.Context, slugs []string) error {
	unlock, err := library.AcquireLock(ctx, s.Lib.Root)
	if err != nil {
		return err
	}
	defer unlock()
	_, _, pins, err := library.LoadCuration(filepath.Join(s.Lib.Root, "curation"))
	if err != nil {
		return err
	}
	pins.PinnedPages = model.NormalizeTags(slugs)
	if err := library.SaveCurationPins(s.Lib.Root, pins); err != nil {
		return err
	}
	s.Lib.Pins = pins
	return nil
}

// ListBookStats returns per-book section, anchor, and active-revision card counts.
func (s *Service) ListBookStats(ctx context.Context) (map[string]storage.BookStats, error) {
	if s.Meta == nil {
		return nil, errors.New("metadata store unavailable")
	}
	stats, err := s.Meta.ListBookStats(ctx)
	if err != nil {
		return nil, err
	}
	books, err := s.Meta.ListBooks(ctx)
	if err != nil {
		return nil, err
	}
	for _, bk := range books {
		st := stats[bk.BookID]
		st.BookID = bk.BookID
		if s.Lib != nil && bk.ActiveRevID != "" {
			if cards, cErr := readCardsFile(s.Lib.CardsPath(bk.BookID)); cErr == nil {
				for _, c := range cards {
					if c.RevisionID == bk.ActiveRevID {
						st.CardCount++
					}
				}
			}
		}
		stats[bk.BookID] = st
	}
	return stats, nil
}
