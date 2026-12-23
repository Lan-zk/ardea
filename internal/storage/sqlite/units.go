package sqlite

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Lan-zk/ardea/internal/model"
)

func deleteReadingGraph(ctx context.Context, tx *sql.Tx, bookID string) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM evidence_edges WHERE book_id=?", bookID); err != nil {
		return err
	}
	// unit_evidence is owned by the unit and cascades with it.
	_, err := tx.ExecContext(ctx, "DELETE FROM evidence_units WHERE book_id=?", bookID)
	return err
}

func (s *Store) DeleteBookReadingGraph(ctx context.Context, bookID string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error { return deleteReadingGraph(ctx, tx, bookID) })
}

func validateBindings(binds []model.EvidenceBind) error {
	for _, b := range binds {
		if b.AnchorID == "" && b.QRefID == "" && b.BlockID == "" {
			return fmt.Errorf("missing evidence reference")
		}
		switch b.Role {
		case "primary", "supporting", "qualifier", "context":
		default:
			return fmt.Errorf("invalid evidence role %q", b.Role)
		}
	}
	return nil
}

func validateReadingGraph(bookID string, units []model.EvidenceUnit, edges []model.EvidenceEdge) error {
	if bookID == "" {
		return fmt.Errorf("missing book ID")
	}
	kinds := make(map[string]string, len(units))
	var revision string
	for i, u := range units {
		if i == 0 {
			revision = u.RevisionID
		}
		if u.ID == "" || u.BookID != bookID || u.RevisionID != revision || !model.ValidUnitKind(u.Kind) {
			return fmt.Errorf("invalid unit %q (book %q, revision %q, kind %q)", u.ID, u.BookID, u.RevisionID, u.Kind)
		}
		if u.SupportLogic != "" && u.SupportLogic != "all" && u.SupportLogic != "any" {
			return fmt.Errorf("invalid support logic %q", u.SupportLogic)
		}
		switch u.EpistemicStatus {
		case "", "fact_grounded", "hypothesis", "contested":
		default:
			return fmt.Errorf("invalid epistemic status %q", u.EpistemicStatus)
		}
		if err := validateBindings(u.Evidence); err != nil {
			return fmt.Errorf("unit %s: %w", u.ID, err)
		}
		kinds[u.ID] = u.Kind
	}
	for _, u := range units {
		for _, q := range u.Qualifiers {
			if q.UnitID != "" && kinds[q.UnitID] == "" {
				return fmt.Errorf("unknown qualifier unit %q", q.UnitID)
			}
			if err := validateBindings(q.Evidence); err != nil {
				return fmt.Errorf("qualifier of %s: %w", u.ID, err)
			}
		}
	}
	for _, e := range edges {
		if e.ID == "" || e.BookID != bookID || e.RevisionID != revision {
			return fmt.Errorf("invalid edge identity %q", e.ID)
		}
		if err := model.ValidateEdge(kinds[e.FromID], e.Relation, kinds[e.ToID]); err != nil {
			return fmt.Errorf("edge %s: %w", e.ID, err)
		}
		if err := validateBindings(e.Evidence); err != nil {
			return fmt.Errorf("edge %s: %w", e.ID, err)
		}
	}
	return nil
}

const edgeColumns = "edge_id,book_id,revision_id,from_id,relation,to_id,evidence_json,status"

func (s *Store) ReplaceBookReadingGraph(ctx context.Context, bookID string, units []model.EvidenceUnit, edges []model.EvidenceEdge) error {
	if err := validateReadingGraph(bookID, units, edges); err != nil {
		return err
	}
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if err := deleteReadingGraph(ctx, tx, bookID); err != nil {
			return err
		}
		for _, u := range units {
			_, err := tx.ExecContext(ctx, `INSERT INTO evidence_units
 (unit_id,book_id,revision_id,section_id,kind,scope,voice_json,statement,qualifiers_json,support_logic,epistemic_status,story_time_order,narrative_order,created_at)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, u.ID, u.BookID, u.RevisionID, u.SectionID, u.Kind, u.Scope, jsonField{u.Voice}, u.Statement, jsonField{u.Qualifiers}, u.SupportLogic, u.EpistemicStatus, u.StoryTimeOrder, u.NarrativeOrder, u.CreatedAt.UTC())
			if err != nil {
				return err
			}
			for _, b := range u.Evidence {
				if _, err := tx.ExecContext(ctx, `INSERT INTO unit_evidence (unit_id,anchor_id,qref_id,block_id,role,required) VALUES (?,?,?,?,?,?)`, u.ID, b.AnchorID, b.QRefID, b.BlockID, b.Role, b.Required); err != nil {
					return err
				}
			}
		}
		for _, e := range edges {
			if _, err := tx.ExecContext(ctx, `INSERT INTO evidence_edges (`+edgeColumns+`) VALUES (?,?,?,?,?,?,?,?)`, e.ID, e.BookID, e.RevisionID, e.FromID, e.Relation, e.ToID, jsonField{e.Evidence}, e.Status); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) ListUnitsByBook(ctx context.Context, bookID string) ([]model.EvidenceUnit, error) {
	return s.listUnits(ctx, "u.book_id=?", bookID)
}

func (s *Store) ListUnitsBySection(ctx context.Context, sectionID string) ([]model.EvidenceUnit, error) {
	return s.listUnits(ctx, "u.section_id=?", sectionID)
}

// One statement reads a consistent graph even during replacement. Preserve
// manifest order within the projection without using it for identity.
func (s *Store) listUnits(ctx context.Context, filter, id string) ([]model.EvidenceUnit, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.unit_id,u.book_id,u.revision_id,u.section_id,u.kind,u.scope,u.voice_json,
 u.statement,u.qualifiers_json,u.support_logic,u.epistemic_status,u.story_time_order,u.narrative_order,u.created_at,
 b.anchor_id,b.qref_id,b.block_id,b.role,b.required
 FROM evidence_units u LEFT JOIN unit_evidence b ON b.unit_id=u.unit_id WHERE `+filter+` ORDER BY u.rowid,b.rowid`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var units []model.EvidenceUnit
	for rows.Next() {
		var u model.EvidenceUnit
		var a, q, block, role sql.NullString
		var required sql.NullBool
		if err := rows.Scan(&u.ID, &u.BookID, &u.RevisionID, &u.SectionID, &u.Kind, &u.Scope, jsonField{&u.Voice}, &u.Statement, jsonField{&u.Qualifiers}, &u.SupportLogic, &u.EpistemicStatus, &u.StoryTimeOrder, &u.NarrativeOrder, &u.CreatedAt, &a, &q, &block, &role, &required); err != nil {
			return nil, err
		}
		if len(units) == 0 || units[len(units)-1].ID != u.ID {
			units = append(units, u)
		}
		if role.Valid {
			last := &units[len(units)-1]
			last.Evidence = append(last.Evidence, model.EvidenceBind{AnchorID: a.String, QRefID: q.String, BlockID: block.String, Role: role.String, Required: required.Bool})
		}
	}
	return units, rows.Err()
}

func scanEdge(row scanner) (*model.EvidenceEdge, error) {
	var e model.EvidenceEdge
	err := row.Scan(&e.ID, &e.BookID, &e.RevisionID, &e.FromID, &e.Relation, &e.ToID, jsonField{&e.Evidence}, &e.Status)
	return &e, err
}

func (s *Store) ListEdgesByBook(ctx context.Context, bookID string) ([]model.EvidenceEdge, error) {
	return list(ctx, s.db, scanEdge, "SELECT "+edgeColumns+" FROM evidence_edges WHERE book_id=? ORDER BY rowid", bookID)
}

func (s *Store) ListEdgesByUnit(ctx context.Context, unitID string) ([]model.EvidenceEdge, error) {
	return list(ctx, s.db, scanEdge, "SELECT "+edgeColumns+" FROM evidence_edges WHERE from_id=? OR to_id=? ORDER BY rowid", unitID, unitID)
}
