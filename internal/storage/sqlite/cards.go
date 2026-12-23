package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

func upsertCardTx(ctx context.Context, tx *sql.Tx, card model.SectionCard, contributor string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO cards (card_id, book_id, revision_id, section_id, summary, claims_count, updated_at)
 VALUES (?,?,?,?,?,?,?)
 ON CONFLICT(card_id) DO UPDATE SET book_id=excluded.book_id, revision_id=excluded.revision_id,
 section_id=excluded.section_id, summary=excluded.summary, claims_count=excluded.claims_count, updated_at=excluded.updated_at`,
		card.CardID, card.BookID, card.RevisionID, card.SectionID, card.Summary, len(card.Claims), card.CreatedAt.UTC()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM card_mentions WHERE card_id=?`, card.CardID); err != nil {
		return err
	}
	for _, m := range card.Mentions {
		surf := strings.TrimSpace(m.Surface)
		kind := strings.TrimSpace(m.Kind)
		if surf == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO card_mentions (card_id, book_id, surface, kind) VALUES (?,?,?,?)`,
			card.CardID, card.BookID, surf, kind); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM claims WHERE card_id=?`, card.CardID); err != nil {
		return err
	}
	duplicates := make(map[string]int)
	for _, cl := range card.Claims {
		claimID := cl.ClaimID
		if claimID == "" {
			base := model.MintPersistentID("cl", card.BookID, card.SectionID, cl.AnchorID, cl.Proposer, cl.Proposition)
			claimID = base
			if n := duplicates[base]; n > 0 {
				claimID = model.MintPersistentID("cl", base, fmt.Sprint(n))
			}
			duplicates[base]++
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO claims (claim_id, card_id, book_id, section_id, anchor_id, proposer, contributor, author_stance, modality, proposition, evidence_quote)
 VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			claimID, card.CardID, card.BookID, card.SectionID, cl.AnchorID, cl.Proposer, contributor,
			string(cl.AuthorStance), string(cl.Modality), cl.Proposition, cl.EvidenceQuote); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) UpsertCard(ctx context.Context, card model.SectionCard, contributor string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		return upsertCardTx(ctx, tx, card, contributor)
	})
}

func (s *Store) ReplaceBookCards(ctx context.Context, bookID string, cards []model.SectionCard, contributorBySection map[string]string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM card_concepts WHERE card_id IN (SELECT card_id FROM cards WHERE book_id=?)`, bookID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM claims WHERE book_id=?`, bookID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM card_mentions WHERE book_id=?`, bookID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM cards WHERE book_id=?`, bookID); err != nil {
			return err
		}
		for _, c := range cards {
			if err := upsertCardTx(ctx, tx, c, contributorBySection[c.SectionID]); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) DeleteBookCards(ctx context.Context, bookID string) error {
	return s.ReplaceBookCards(ctx, bookID, nil, nil)
}

func (s *Store) ReplaceCardConcepts(ctx context.Context, cardConcepts map[string][]string, directMatches map[string]map[string]bool) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM card_concepts`); err != nil {
			return err
		}
		if len(cardConcepts) == 0 {
			return nil
		}
		stmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO card_concepts (card_id, concept_id, direct_match) VALUES (?,?,?)`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for cardID, conceptIDs := range cardConcepts {
			dm := directMatches[cardID]
			for _, cid := range conceptIDs {
				directInt := 0
				if dm != nil && dm[cid] {
					directInt = 1
				}
				if _, err := stmt.ExecContext(ctx, cardID, cid, directInt); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (s *Store) ListClaimsByConcept(ctx context.Context, conceptID string) ([]storage.ClaimRecord, error) {
	var terms []string
	var canonical, aliasesJSON string
	if err := s.db.QueryRowContext(ctx, `SELECT canonical, aliases_json FROM concepts WHERE concept_id = ?`, conceptID).Scan(&canonical, &aliasesJSON); err == nil {
		if c := strings.ToLower(strings.TrimSpace(canonical)); c != "" {
			terms = append(terms, c)
		}
		var aliases []string
		if aliasesJSON != "" && json.Unmarshal([]byte(aliasesJSON), &aliases) == nil {
			for _, a := range aliases {
				if al := strings.ToLower(strings.TrimSpace(a)); al != "" {
					terms = append(terms, al)
				}
			}
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT cl.claim_id, cl.card_id, cl.book_id, COALESCE(b.title,''), cl.section_id,
 cl.anchor_id, COALESCE(a.status,''), cl.proposer, cl.contributor, cl.author_stance, cl.modality,
 cl.proposition, cl.evidence_quote, cc.direct_match
 FROM card_concepts cc
 JOIN claims cl ON cl.card_id = cc.card_id
 LEFT JOIN books b ON b.book_id = cl.book_id
 LEFT JOIN anchors a ON a.anchor_id = cl.anchor_id
 WHERE cc.concept_id = ?
 ORDER BY cc.direct_match DESC, cl.book_id, cl.claim_id`, conceptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storage.ClaimRecord
	for rows.Next() {
		var r storage.ClaimRecord
		var directInt int
		if err := rows.Scan(&r.ClaimID, &r.CardID, &r.BookID, &r.BookTitle, &r.SectionID,
			&r.AnchorID, &r.AnchorStatus, &r.Proposer, &r.Contributor, &r.AuthorStance,
			&r.Modality, &r.Proposition, &r.EvidenceQuote, &directInt); err != nil {
			return nil, err
		}
		if len(terms) > 0 {
			hay := strings.ToLower(r.Proposition + "\n" + r.EvidenceQuote)
			for _, t := range terms {
				if strings.Contains(hay, t) {
					r.DirectMatch = true
					break
				}
			}
		} else {
			r.DirectMatch = directInt != 0
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].DirectMatch != out[j].DirectMatch {
			return out[i].DirectMatch
		}
		if out[i].BookID != out[j].BookID {
			return out[i].BookID < out[j].BookID
		}
		return out[i].ClaimID < out[j].ClaimID
	})
	return out, nil
}

func (s *Store) ListClaimsBySection(ctx context.Context, sectionID string) ([]storage.ClaimRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT cl.claim_id, cl.card_id, cl.book_id, COALESCE(b.title,''), cl.section_id,
 cl.anchor_id, COALESCE(a.status,''), cl.proposer, cl.contributor, cl.author_stance, cl.modality,
 cl.proposition, cl.evidence_quote
 FROM claims cl
 LEFT JOIN books b ON b.book_id = cl.book_id
 LEFT JOIN anchors a ON a.anchor_id = cl.anchor_id
 WHERE cl.section_id = ?
 ORDER BY cl.claim_id`, sectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []storage.ClaimRecord
	for rows.Next() {
		var r storage.ClaimRecord
		if err := rows.Scan(&r.ClaimID, &r.CardID, &r.BookID, &r.BookTitle, &r.SectionID,
			&r.AnchorID, &r.AnchorStatus, &r.Proposer, &r.Contributor, &r.AuthorStance,
			&r.Modality, &r.Proposition, &r.EvidenceQuote); err != nil {
			return nil, err
		}
		r.DirectMatch = true
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ListUnmatchedWorkMentions(ctx context.Context, limit int) ([]storage.WorkMentionCandidate, error) {
	if limit <= 0 {
		limit = 20
	}
	bookRows, err := s.db.QueryContext(ctx, `SELECT LOWER(TRIM(title)) FROM books`)
	if err != nil {
		return nil, err
	}
	ownedTitles := map[string]bool{}
	for bookRows.Next() {
		var t string
		if err := bookRows.Scan(&t); err != nil {
			bookRows.Close()
			return nil, err
		}
		if t != "" {
			ownedTitles[t] = true
		}
	}
	bookRows.Close()
	if err := bookRows.Err(); err != nil {
		return nil, err
	}

	rows, err := s.db.QueryContext(ctx, `SELECT cm.surface, cm.book_id, COALESCE(b.title, cm.book_id)
 FROM card_mentions cm
 LEFT JOIN books b ON b.book_id = cm.book_id
 WHERE LOWER(cm.kind) = 'work'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type agg struct {
		surface string
		books   map[string]string
		count   int
	}
	bySurface := map[string]*agg{}
	for rows.Next() {
		var surface, bookID, bookTitle string
		if err := rows.Scan(&surface, &bookID, &bookTitle); err != nil {
			return nil, err
		}
		norm := strings.ToLower(strings.TrimSpace(surface))
		if norm == "" || ownedTitles[norm] {
			continue
		}
		a := bySurface[norm]
		if a == nil {
			a = &agg{surface: strings.TrimSpace(surface), books: map[string]string{}}
			bySurface[norm] = a
		}
		a.count++
		a.books[bookID] = bookTitle
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var out []storage.WorkMentionCandidate
	for _, a := range bySurface {
		var sample []string
		for _, title := range a.books {
			sample = append(sample, title)
		}
		sort.Strings(sample)
		if len(sample) > 5 {
			sample = sample[:5]
		}
		out = append(out, storage.WorkMentionCandidate{
			Surface:      a.surface,
			BookCount:    len(a.books),
			MentionCount: a.count,
			SampleBooks:  sample,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].BookCount != out[j].BookCount {
			return out[i].BookCount > out[j].BookCount
		}
		if out[i].MentionCount != out[j].MentionCount {
			return out[i].MentionCount > out[j].MentionCount
		}
		return out[i].Surface < out[j].Surface
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}
