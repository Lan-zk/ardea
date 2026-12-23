package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Lan-zk/ardea/internal/model"
	"github.com/Lan-zk/ardea/internal/storage"
)

type Store struct{ db *sql.DB }

var _ storage.MetaStore = (*Store)(nil)

const backlinkSchema = `CREATE TABLE IF NOT EXISTS backlinks (
 anchor_id TEXT, block_id TEXT, book_id TEXT, wiki_slug TEXT, wiki_title TEXT,
 role TEXT NOT NULL DEFAULT 'citation', PRIMARY KEY(anchor_id,wiki_slug,role)
);
CREATE INDEX IF NOT EXISTS idx_backlinks_block ON backlinks(block_id);
`

const schema = `
CREATE TABLE IF NOT EXISTS books (
 book_id TEXT PRIMARY KEY, title TEXT, author TEXT, language TEXT, genre TEXT, format TEXT,
 sha256 TEXT UNIQUE, source_path TEXT, active_rev_id TEXT, created_at DATETIME, updated_at DATETIME,
 profile TEXT NOT NULL DEFAULT '', parser_hint TEXT NOT NULL DEFAULT '', tag_source TEXT NOT NULL DEFAULT '',
 work_id TEXT NOT NULL DEFAULT '', index_only INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS book_tags (
 book_id TEXT REFERENCES books(book_id) ON DELETE CASCADE, tag TEXT, PRIMARY KEY(book_id, tag)
);
CREATE TABLE IF NOT EXISTS revisions (
 revision_id TEXT PRIMARY KEY, book_id TEXT REFERENCES books, parser_name TEXT, parser_ver TEXT,
 doc_ir_path TEXT, char_count INTEGER, created_at DATETIME
);
CREATE TABLE IF NOT EXISTS sections (
 section_id TEXT PRIMARY KEY, book_id TEXT REFERENCES books, revision_id TEXT REFERENCES revisions,
 seq INTEGER, heading_path_json TEXT, title TEXT, page_start TEXT, page_end TEXT, rune_count INTEGER, block_ids_json TEXT,
 zone TEXT NOT NULL DEFAULT '', contributor TEXT NOT NULL DEFAULT '', contributor_role TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS blocks (
 block_id TEXT PRIMARY KEY, book_id TEXT REFERENCES books, revision_id TEXT REFERENCES revisions,
 section_id TEXT, seq INTEGER, kind TEXT, heading_level INTEGER, page_label TEXT, raw_text TEXT,
 norm_text TEXT, norm_to_raw_json TEXT, footnote_refs_json TEXT, ref_by_block_id TEXT,
 locations_json TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS anchors (
 anchor_id TEXT PRIMARY KEY, book_id TEXT, revision_id TEXT, section_id TEXT, block_id TEXT,
 section_path_json TEXT, page_label TEXT, exact TEXT, prefix TEXT, suffix TEXT,
 norm_offset_hint INTEGER, status TEXT NOT NULL DEFAULT 'active' CHECK(status IN ('active','needs_review','orphaned')),
 candidate_block_id TEXT, candidate_exact TEXT, candidate_prefix TEXT, candidate_suffix TEXT, migration_note TEXT,
 attribution_json TEXT NOT NULL DEFAULT 'null', attribution_drift INTEGER NOT NULL DEFAULT 0,
 attribution_drift_note TEXT NOT NULL DEFAULT '', created_at DATETIME
);
CREATE TABLE IF NOT EXISTS concepts (
 concept_id TEXT PRIMARY KEY, canonical TEXT, kind TEXT, aliases_json TEXT, description TEXT, topic_id TEXT, updated_at DATETIME
);
CREATE TABLE IF NOT EXISTS links (
 source_slug TEXT, target_slug TEXT, kind TEXT, weight REAL, PRIMARY KEY(source_slug,target_slug,kind)
);
CREATE TABLE IF NOT EXISTS evidence_units (
 unit_id TEXT PRIMARY KEY, book_id TEXT NOT NULL, revision_id TEXT NOT NULL, section_id TEXT NOT NULL,
 kind TEXT NOT NULL, scope TEXT, voice_json TEXT, statement TEXT, qualifiers_json TEXT,
 support_logic TEXT, epistemic_status TEXT, story_time_order INTEGER, narrative_order INTEGER, created_at DATETIME
);
CREATE TABLE IF NOT EXISTS evidence_edges (
 edge_id TEXT PRIMARY KEY, book_id TEXT NOT NULL, revision_id TEXT NOT NULL,
 from_id TEXT NOT NULL REFERENCES evidence_units(unit_id), relation TEXT NOT NULL,
 to_id TEXT NOT NULL REFERENCES evidence_units(unit_id), evidence_json TEXT, status TEXT
);
CREATE TABLE IF NOT EXISTS unit_evidence (
 unit_id TEXT NOT NULL REFERENCES evidence_units(unit_id) ON DELETE CASCADE,
 anchor_id TEXT NOT NULL, qref_id TEXT NOT NULL, block_id TEXT NOT NULL, role TEXT NOT NULL, required INTEGER NOT NULL,
 PRIMARY KEY(unit_id,anchor_id,qref_id,block_id,role)
);
CREATE INDEX IF NOT EXISTS idx_units_book ON evidence_units(book_id);
CREATE INDEX IF NOT EXISTS idx_units_section ON evidence_units(section_id);
CREATE INDEX IF NOT EXISTS idx_edges_book ON evidence_edges(book_id);
CREATE INDEX IF NOT EXISTS idx_edges_from ON evidence_edges(from_id);
CREATE INDEX IF NOT EXISTS idx_edges_to ON evidence_edges(to_id);
CREATE TABLE IF NOT EXISTS cards (
 card_id TEXT PRIMARY KEY, book_id TEXT, revision_id TEXT, section_id TEXT,
 summary TEXT, claims_count INTEGER NOT NULL DEFAULT 0, updated_at DATETIME
);
CREATE TABLE IF NOT EXISTS card_mentions (
 card_id TEXT, book_id TEXT, surface TEXT, kind TEXT, PRIMARY KEY(card_id, surface, kind)
);
CREATE TABLE IF NOT EXISTS claims (
 claim_id TEXT PRIMARY KEY, card_id TEXT, book_id TEXT, section_id TEXT, anchor_id TEXT,
 proposer TEXT, contributor TEXT, author_stance TEXT, modality TEXT, proposition TEXT, evidence_quote TEXT
);
CREATE TABLE IF NOT EXISTS card_concepts (
 card_id TEXT, concept_id TEXT, direct_match INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(card_id, concept_id)
);
CREATE INDEX IF NOT EXISTS idx_cards_book_rev ON cards(book_id, revision_id);
CREATE INDEX IF NOT EXISTS idx_card_mentions_kind_surface ON card_mentions(kind, surface);
CREATE INDEX IF NOT EXISTS idx_claims_section ON claims(section_id);
CREATE INDEX IF NOT EXISTS idx_claims_book ON claims(book_id);
CREATE INDEX IF NOT EXISTS idx_card_concepts_concept ON card_concepts(concept_id);
CREATE TABLE IF NOT EXISTS jobs (
 job_id TEXT PRIMARY KEY, kind TEXT, mode TEXT, status TEXT, budget_usd REAL, spent_usd REAL,
 total_items INTEGER, done_items INTEGER, error_msg TEXT, created_at DATETIME, updated_at DATETIME
);
CREATE TABLE IF NOT EXISTS job_items (
 job_id TEXT REFERENCES jobs, item_key TEXT, status TEXT, error_msg TEXT, updated_at DATETIME, PRIMARY KEY(job_id,item_key)
);
CREATE INDEX IF NOT EXISTS idx_blocks_book_seq ON blocks(book_id,revision_id,seq);
CREATE INDEX IF NOT EXISTS idx_blocks_section ON blocks(section_id,seq);
CREATE INDEX IF NOT EXISTS idx_anchors_book ON anchors(book_id,revision_id,block_id);
CREATE INDEX IF NOT EXISTS idx_book_tags_tag ON book_tags(tag);
` + backlinkSchema

func Open(dbPath string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0755); err != nil {
		return nil, err
	}
	db, err := openSQLiteDB(dbPath)
	if err != nil {
		return nil, err
	}
	// Keep connection-local pragmas consistent across all operations.
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`PRAGMA busy_timeout=5000; PRAGMA journal_mode=WAL; PRAGMA foreign_keys=ON; PRAGMA synchronous=NORMAL;` + schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize sqlite: %w", err)
	}
	if err = ensureBacklinkRoles(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate sqlite backlinks: %w", err)
	}
	if err = ensureAnchorColumns(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate sqlite anchors: %w", err)
	}
	if err = ensureColumns(db, "books", []string{"profile", "parser_hint", "tag_source", "work_id"}); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate sqlite books: %w", err)
	}
	if err = ensureColumnDef(db, "books", "index_only", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate sqlite books index_only: %w", err)
	}
	if err = ensureColumns(db, "sections", []string{"zone", "contributor", "contributor_role"}); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate sqlite sections: %w", err)
	}
	if err = ensureColumns(db, "blocks", []string{"locations_json"}); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate sqlite blocks: %w", err)
	}
	return &Store{db}, nil
}

func ensureColumns(db *sql.DB, table string, columns []string) error {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	existing := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, col := range columns {
		if !existing[col] {
			if _, err := db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
	}
	return nil
}

func ensureColumnDef(db *sql.DB, table, col, def string) error {
	rows, err := db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return err
		}
		if name == col {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + def)
	return err
}

func ensureBacklinkRoles(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var rolePK int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(pk),0) FROM pragma_table_info('backlinks') WHERE name='role'`).Scan(&rolePK); err != nil {
		return err
	}
	if rolePK == 0 {
		// Rebuild the key and its index together. A failed copy leaves the old table intact.
		if _, err := tx.Exec(`ALTER TABLE backlinks RENAME TO backlinks_old;
 DROP INDEX IF EXISTS idx_backlinks_block;` + backlinkSchema + `
 INSERT INTO backlinks(anchor_id,block_id,book_id,wiki_slug,wiki_title)
 SELECT anchor_id,block_id,book_id,wiki_slug,wiki_title FROM backlinks_old;
 DROP TABLE backlinks_old;`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func ensureAnchorColumns(db *sql.DB) error {
	if err := ensureColumns(db, "anchors", []string{"candidate_block_id", "candidate_exact", "candidate_prefix", "candidate_suffix", "migration_note", "attribution_drift_note"}); err != nil {
		return err
	}
	if err := ensureColumnDef(db, "anchors", "attribution_json", "TEXT NOT NULL DEFAULT 'null'"); err != nil {
		return err
	}
	if err := ensureColumnDef(db, "anchors", "attribution_drift", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return err
	}
	for _, trg := range []string{
		`CREATE TRIGGER IF NOT EXISTS trg_anchors_status_insert BEFORE INSERT ON anchors
		 WHEN NEW.status NOT IN ('active','needs_review','orphaned')
		 BEGIN SELECT RAISE(ABORT, 'invalid anchor status'); END;`,
		`CREATE TRIGGER IF NOT EXISTS trg_anchors_status_update BEFORE UPDATE ON anchors
		 WHEN NEW.status NOT IN ('active','needs_review','orphaned')
		 BEGIN SELECT RAISE(ABORT, 'invalid anchor status'); END;`,
		`CREATE TRIGGER IF NOT EXISTS trg_anchors_revoke_backlinks AFTER UPDATE OF status,attribution_drift ON anchors
   WHEN NEW.status <> 'active' OR NEW.attribution_drift <> 0
   BEGIN DELETE FROM backlinks WHERE anchor_id = NEW.anchor_id; END;`,
	} {
		if _, err := db.Exec(trg); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) transaction(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// jsonField binds slice fields as JSON text and restores nil and empty slices distinctly.
type jsonField struct{ field any }

func (j jsonField) Value() (driver.Value, error) {
	b, err := json.Marshal(j.field)
	return string(b), err
}

func (j jsonField) Scan(src any) error {
	v, ok := src.(string)
	if !ok {
		return fmt.Errorf("expected JSON text, got %T", src)
	}
	return json.Unmarshal([]byte(v), j.field)
}

// blockLocations stores optional block locations, treating the legacy empty default as nil.
type blockLocations struct{ target *[]model.BlockLocation }

func (j blockLocations) Value() (driver.Value, error) {
	if j.target == nil || *j.target == nil {
		return "", nil
	}
	b, err := json.Marshal(*j.target)
	return string(b), err
}

func (j blockLocations) Scan(src any) error {
	v, ok := src.(string)
	if !ok {
		return fmt.Errorf("expected JSON text, got %T", src)
	}
	if strings.TrimSpace(v) == "" {
		*j.target = nil
		return nil
	}
	return json.Unmarshal([]byte(v), j.target)
}

type scanner interface{ Scan(...any) error }
type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}
type querier interface {
	queryer
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func list[T any](ctx context.Context, q queryer, scan func(scanner) (*T, error), query string, args ...any) ([]T, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, *v)
	}
	return result, rows.Err()
}

const bookCols = "book_id,title,author,language,genre,format,sha256,source_path,active_rev_id,profile,parser_hint,tag_source,work_id,index_only,created_at,updated_at"
const sectionCols = "section_id,book_id,revision_id,seq,heading_path_json,title,page_start,page_end,rune_count,block_ids_json,zone,contributor,contributor_role"
const blockCols = "block_id,book_id,revision_id,section_id,seq,kind,heading_level,page_label,raw_text,norm_text,norm_to_raw_json,footnote_refs_json,ref_by_block_id,locations_json"

func (s *Store) UpsertDocument(ctx context.Context, doc *model.CanonicalDocument) error {
	b, r := doc.Book, doc.Revision
	return s.transaction(ctx, func(tx *sql.Tx) error {
		indexOnlyInt := 0
		if b.IndexOnly {
			indexOnlyInt = 1
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO books (`+bookCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(book_id) DO UPDATE SET title=excluded.title,author=excluded.author,language=excluded.language,
 genre=excluded.genre,format=excluded.format,sha256=excluded.sha256,source_path=excluded.source_path,
 active_rev_id=excluded.active_rev_id,profile=excluded.profile,parser_hint=excluded.parser_hint,
 tag_source=excluded.tag_source,work_id=excluded.work_id,index_only=excluded.index_only,updated_at=excluded.updated_at`,
			b.BookID, b.Title, b.Author, b.Language, b.Genre, b.Format, b.SHA256, b.SourcePath, r.RevisionID,
			b.Profile, b.ParserHint, b.TagSource, strings.TrimSpace(b.WorkID), indexOnlyInt, b.CreatedAt.UTC(), b.UpdatedAt.UTC())
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM book_tags WHERE book_id=?", b.BookID); err != nil {
			return err
		}
		for _, tag := range model.NormalizeTags(b.Tags) {
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO book_tags (book_id,tag) VALUES (?,?)", b.BookID, tag); err != nil {
				return err
			}
		}

		res, err := tx.ExecContext(ctx, `INSERT INTO revisions (revision_id,book_id,parser_name,parser_ver,doc_ir_path,char_count,created_at)
 VALUES (?,?,?,?,?,?,?) ON CONFLICT(revision_id) DO UPDATE SET parser_name=excluded.parser_name,
 parser_ver=excluded.parser_ver,doc_ir_path=excluded.doc_ir_path,char_count=excluded.char_count
 WHERE revisions.book_id=excluded.book_id`, r.RevisionID, b.BookID, r.ParserName, r.ParserVer, r.DocIRPath, r.CharCount, r.CreatedAt.UTC())
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return fmt.Errorf("revision %q belongs to another book", r.RevisionID)
		}

		// Parser IDs can repeat across revisions. Keep revision metadata and only the active text.
		if _, err := tx.ExecContext(ctx, "DELETE FROM blocks WHERE book_id=?", b.BookID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM sections WHERE book_id=?", b.BookID); err != nil {
			return err
		}
		for _, v := range doc.Sections {
			_, err := tx.ExecContext(ctx, "INSERT INTO sections ("+sectionCols+") VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)", v.SectionID, b.BookID, r.RevisionID, v.Seq, jsonField{v.HeadingPath}, v.Title, v.PageStart, v.PageEnd, v.RuneCount, jsonField{v.BlockIDs}, v.Zone, v.Contributor, v.ContributorRole)
			if err != nil {
				return err
			}
		}

		stmt, err := tx.PrepareContext(ctx, "INSERT INTO blocks ("+blockCols+") VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)")
		if err != nil {
			return err
		}
		defer stmt.Close()
		for _, blocks := range [][]model.Block{doc.Blocks, doc.Footnotes} {
			for _, v := range blocks {
				_, err := stmt.ExecContext(ctx, v.BlockID, b.BookID, r.RevisionID, v.SectionID, v.Seq, v.Kind, v.HeadingLevel, v.PageLabel, v.RawText, v.NormText, jsonField{v.NormToRaw}, jsonField{v.FootnoteRefs}, v.RefByBlockID, blockLocations{&v.Locations})
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func scanBookRow(row scanner) (*model.Book, error) {
	var v model.Book
	var indexOnlyInt int
	err := row.Scan(&v.BookID, &v.Title, &v.Author, &v.Language, &v.Genre, &v.Format, &v.SHA256, &v.SourcePath, &v.ActiveRevID, &v.Profile, &v.ParserHint, &v.TagSource, &v.WorkID, &indexOnlyInt, &v.CreatedAt, &v.UpdatedAt)
	if err != nil {
		return nil, err
	}
	v.IndexOnly = indexOnlyInt != 0
	return &v, nil
}

func loadBookTags(ctx context.Context, q queryer, book *model.Book) error {
	rows, err := q.QueryContext(ctx, "SELECT tag FROM book_tags WHERE book_id=? ORDER BY tag", book.BookID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var tags []string
	for rows.Next() {
		var tag string
		if err := rows.Scan(&tag); err != nil {
			return err
		}
		tags = append(tags, tag)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	book.Tags = tags
	return nil
}

func (s *Store) getBook(ctx context.Context, q querier, query string, args ...any) (*model.Book, error) {
	book, err := scanBookRow(q.QueryRowContext(ctx, query, args...))
	if err != nil {
		return nil, err
	}
	if err := loadBookTags(ctx, q, book); err != nil {
		return nil, err
	}
	return book, nil
}

func (s *Store) DeleteBook(ctx context.Context, bookID string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if err := deleteReadingGraph(ctx, tx, bookID); err != nil {
			return err
		}
		for _, q := range []string{
			"DELETE FROM card_concepts WHERE card_id IN (SELECT card_id FROM cards WHERE book_id=?)",
			"DELETE FROM claims WHERE book_id=?",
			"DELETE FROM card_mentions WHERE book_id=?",
			"DELETE FROM cards WHERE book_id=?",
			"DELETE FROM backlinks WHERE book_id=?",
			"DELETE FROM anchors WHERE book_id=?",
			"DELETE FROM blocks WHERE book_id=?",
			"DELETE FROM sections WHERE book_id=?",
			"DELETE FROM revisions WHERE book_id=?",
			"DELETE FROM book_tags WHERE book_id=?",
			"DELETE FROM books WHERE book_id=?",
		} {
			if _, err := tx.ExecContext(ctx, q, bookID); err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) GetBook(ctx context.Context, id string) (*model.Book, error) {
	return s.getBook(ctx, s.db, "SELECT "+bookCols+" FROM books WHERE book_id=?", id)
}

func (s *Store) FindBookBySHA256(ctx context.Context, hash string) (*model.Book, error) {
	return s.getBook(ctx, s.db, "SELECT "+bookCols+" FROM books WHERE sha256=?", hash)
}

func (s *Store) ListBooks(ctx context.Context) ([]model.Book, error) {
	books, err := list(ctx, s.db, scanBookRow, "SELECT "+bookCols+" FROM books ORDER BY title,book_id")
	if err != nil {
		return nil, err
	}
	for i := range books {
		if err := loadBookTags(ctx, s.db, &books[i]); err != nil {
			return nil, err
		}
	}
	return books, nil
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// tagMatchClause returns a predicate matching hierarchical tags (with '/' prefixes)
// and legacy books.genre for a single tag.
func tagMatchClause(alias string, tag string) (string, []any) {
	esc := escapeLike(tag)
	prefix := esc + "/%"
	return `(LOWER(` + alias + `.genre) = LOWER(?) OR LOWER(` + alias + `.genre) LIKE LOWER(?) ESCAPE '\' OR EXISTS (SELECT 1 FROM book_tags bt WHERE bt.book_id=` + alias + `.book_id AND (LOWER(bt.tag) = LOWER(?) OR LOWER(bt.tag) LIKE LOWER(?) ESCAPE '\')))`,
		[]any{tag, prefix, tag, prefix}
}

func (s *Store) ResolveBookIDsByScope(ctx context.Context, scope model.Scope) ([]string, error) {
	scope = model.NormalizeScope(scope)
	if scope.IsEmpty() {
		return nil, nil
	}
	query := "SELECT b.book_id FROM books b WHERE 1=1"
	var args []any
	if len(scope.BookIDs) > 0 {
		query += " AND b.book_id IN (" + strings.Repeat(",?", len(scope.BookIDs))[1:] + ")"
		for _, id := range scope.BookIDs {
			args = append(args, id)
		}
	}
	for _, tag := range scope.TagsAll {
		clause, cargs := tagMatchClause("b", tag)
		query += " AND " + clause
		args = append(args, cargs...)
	}
	if len(scope.TagsAny) > 0 {
		parts := make([]string, 0, len(scope.TagsAny))
		for _, tag := range scope.TagsAny {
			clause, cargs := tagMatchClause("b", tag)
			parts = append(parts, clause)
			args = append(args, cargs...)
		}
		query += " AND (" + strings.Join(parts, " OR ") + ")"
	}
	for _, tag := range scope.ExcludeTags {
		clause, cargs := tagMatchClause("b", tag)
		query += " AND NOT " + clause
		args = append(args, cargs...)
	}
	if len(scope.Profiles) > 0 {
		ph := strings.Repeat(",?", len(scope.Profiles))[1:]
		query += " AND (LOWER(b.profile) IN (" + ph + ") OR (b.profile = '' AND LOWER(b.genre) IN (" + ph + ")))"
		for _, p := range scope.Profiles {
			args = append(args, p)
		}
		for _, p := range scope.Profiles {
			args = append(args, p)
		}
	}
	query += " ORDER BY b.book_id"
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *Store) UpdateBookClassification(ctx context.Context, bookID string, c model.BookClassification) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		indexOnlyInt := 0
		if c.IndexOnly {
			indexOnlyInt = 1
		}
		res, err := tx.ExecContext(ctx, `UPDATE books SET
 title=CASE WHEN ?<>'' THEN ? ELSE title END,
 author=CASE WHEN ?<>'' THEN ? ELSE author END,
 work_id=?, index_only=?, profile=?, parser_hint=?, tag_source=?
 WHERE book_id=?`,
			strings.TrimSpace(c.Title), strings.TrimSpace(c.Title),
			strings.TrimSpace(c.Author), strings.TrimSpace(c.Author),
			strings.TrimSpace(c.WorkID), indexOnlyInt,
			model.NormalizeProfile(c.Profile), strings.TrimSpace(c.ParserHint), strings.TrimSpace(c.TagSource), bookID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return sql.ErrNoRows
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM book_tags WHERE book_id=?", bookID); err != nil {
			return err
		}
		for _, tag := range model.NormalizeTags(c.Tags) {
			if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO book_tags (book_id,tag) VALUES (?,?)", bookID, tag); err != nil {
				return err
			}
		}
		return nil
	})
}

func scanSection(row scanner) (*model.Section, error) {
	var v model.Section
	err := row.Scan(&v.SectionID, &v.BookID, &v.RevisionID, &v.Seq, jsonField{&v.HeadingPath}, &v.Title, &v.PageStart, &v.PageEnd, &v.RuneCount, jsonField{&v.BlockIDs}, &v.Zone, &v.Contributor, &v.ContributorRole)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

const sectionByID = "SELECT " + sectionCols + " FROM sections WHERE section_id=?"

func (s *Store) GetSection(ctx context.Context, id string) (*model.Section, error) {
	return scanSection(s.db.QueryRowContext(ctx, sectionByID, id))
}

func (s *Store) ListSections(ctx context.Context, bookID, revID string) ([]model.Section, error) {
	return list(ctx, s.db, scanSection, `SELECT `+sectionCols+` FROM sections WHERE book_id=?
 AND revision_id=COALESCE(NULLIF(?,''),(SELECT active_rev_id FROM books WHERE book_id=?)) ORDER BY seq`, bookID, revID, bookID)
}

func scanBlock(row scanner) (*model.Block, error) {
	var v model.Block
	err := row.Scan(&v.BlockID, &v.BookID, &v.RevisionID, &v.SectionID, &v.Seq, &v.Kind, &v.HeadingLevel, &v.PageLabel, &v.RawText, &v.NormText, jsonField{&v.NormToRaw}, jsonField{&v.FootnoteRefs}, &v.RefByBlockID, blockLocations{&v.Locations})
	if err != nil {
		return nil, err
	}
	return &v, nil
}

const blockByID = "SELECT " + blockCols + " FROM blocks WHERE block_id=?"

func (s *Store) GetBlock(ctx context.Context, id string) (*model.Block, error) {
	return scanBlock(s.db.QueryRowContext(ctx, blockByID, id))
}

func (s *Store) GetBlockByBookSeq(ctx context.Context, id string, seq int) (*model.Block, error) {
	return scanBlock(s.db.QueryRowContext(ctx, `SELECT `+blockCols+` FROM blocks WHERE book_id=? AND seq=? AND kind<>?
 AND revision_id=(SELECT active_rev_id FROM books WHERE book_id=?)`, id, seq, model.BlockFootnote, id))
}

func (s *Store) ListSectionBlocks(ctx context.Context, id string) ([]model.Block, error) {
	return list(ctx, s.db, scanBlock, "SELECT "+blockCols+" FROM blocks WHERE section_id=? AND kind<>? ORDER BY seq", id, model.BlockFootnote)
}

func (s *Store) ListSectionFootnotes(ctx context.Context, id string) ([]model.Block, error) {
	return list(ctx, s.db, scanBlock, "SELECT "+blockCols+" FROM blocks WHERE section_id=? AND kind=? ORDER BY seq", id, model.BlockFootnote)
}

func (s *Store) ListBookStats(ctx context.Context) (map[string]storage.BookStats, error) {
	out := make(map[string]storage.BookStats)
	secRows, err := s.db.QueryContext(ctx, `SELECT s.book_id, COUNT(*)
 FROM sections s JOIN books b ON b.book_id = s.book_id AND b.active_rev_id = s.revision_id
 GROUP BY s.book_id`)
	if err != nil {
		return nil, err
	}
	defer secRows.Close()
	for secRows.Next() {
		var bookID string
		var cnt int
		if err := secRows.Scan(&bookID, &cnt); err != nil {
			return nil, err
		}
		st := out[bookID]
		st.BookID = bookID
		st.SectionCount = cnt
		out[bookID] = st
	}
	if err := secRows.Err(); err != nil {
		return nil, err
	}

	ancRows, err := s.db.QueryContext(ctx, `SELECT a.book_id,
 COUNT(*),
 COALESCE(SUM(CASE WHEN a.status='active' THEN 1 ELSE 0 END), 0),
 COALESCE(SUM(CASE WHEN a.status='needs_review' THEN 1 ELSE 0 END), 0),
 COALESCE(SUM(CASE WHEN a.status='orphaned' THEN 1 ELSE 0 END), 0)
 FROM anchors a JOIN books b ON b.book_id = a.book_id AND b.active_rev_id = a.revision_id
 GROUP BY a.book_id`)
	if err != nil {
		return nil, err
	}
	defer ancRows.Close()
	for ancRows.Next() {
		var bookID string
		var total, active, review, orphaned int
		if err := ancRows.Scan(&bookID, &total, &active, &review, &orphaned); err != nil {
			return nil, err
		}
		st := out[bookID]
		st.BookID = bookID
		st.AnchorCount = total
		st.ActiveAnchorCount = active
		st.NeedsReviewCount = review
		st.OrphanedCount = orphaned
		out[bookID] = st
	}
	if err := ancRows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetAttributionWindow reads one snapshot even if another connection imports a new revision.
func (s *Store) GetAttributionWindow(ctx context.Context, id string, window int) (*storage.AttributionWindow, error) {
	var w storage.AttributionWindow
	err := s.transaction(ctx, func(tx *sql.Tx) error {
		target, err := scanBlock(tx.QueryRowContext(ctx, blockByID, id))
		if err != nil {
			return err
		}
		book, err := scanBookRow(tx.QueryRowContext(ctx, "SELECT "+bookCols+" FROM books WHERE book_id=?", target.BookID))
		if err != nil {
			return err
		}
		if err := loadBookTags(ctx, tx, book); err != nil {
			return err
		}
		section, err := scanSection(tx.QueryRowContext(ctx, sectionByID, target.SectionID))
		if err != nil {
			return err
		}
		w.Target, w.Book, w.Section = *target, *book, *section

		if window > 0 {
			if target.Kind == model.BlockFootnote {
				if target.RefByBlockID != "" {
					if refBlk, refErr := scanBlock(tx.QueryRowContext(ctx, blockByID, target.RefByBlockID)); refErr == nil && refBlk != nil {
						const neighbors = "SELECT " + blockCols + " FROM blocks WHERE book_id=? AND revision_id=? AND kind<>? AND seq "
						args := []any{refBlk.BookID, refBlk.RevisionID, model.BlockFootnote, refBlk.Seq, window}
						w.Before, err = list(ctx, tx, scanBlock, neighbors+"< ? ORDER BY seq DESC LIMIT ?", args...)
						if err != nil {
							return err
						}
						slices.Reverse(w.Before)
						w.Before = append(w.Before, *refBlk)
						w.After, err = list(ctx, tx, scanBlock, neighbors+"> ? ORDER BY seq LIMIT ?", args...)
						if err != nil {
							return err
						}
					}
				} else {
					const secNeighbors = "SELECT " + blockCols + " FROM blocks WHERE book_id=? AND revision_id=? AND section_id=? AND kind<>? ORDER BY seq LIMIT ?"
					w.Before, err = list(ctx, tx, scanBlock, secNeighbors, target.BookID, target.RevisionID, target.SectionID, model.BlockFootnote, window)
					if err != nil {
						return err
					}
				}
			} else {
				const neighbors = "SELECT " + blockCols + " FROM blocks WHERE book_id=? AND revision_id=? AND kind<>? AND seq "
				args := []any{target.BookID, target.RevisionID, model.BlockFootnote, target.Seq, window}
				w.Before, err = list(ctx, tx, scanBlock, neighbors+"< ? ORDER BY seq DESC LIMIT ?", args...)
				if err != nil {
					return err
				}
				slices.Reverse(w.Before)
				w.After, err = list(ctx, tx, scanBlock, neighbors+"> ? ORDER BY seq LIMIT ?", args...)
				if err != nil {
					return err
				}
			}
		}

		seen := map[string]bool{}
		for _, group := range [][]model.Block{w.Before, {*target}, w.After} {
			for _, b := range group {
				for _, ref := range b.FootnoteRefs {
					if seen[ref.FootnoteID] {
						continue
					}
					seen[ref.FootnoteID] = true
					note, err := scanBlock(tx.QueryRowContext(ctx, blockByID+" AND book_id=? AND revision_id=? AND kind=?", ref.FootnoteID, target.BookID, target.RevisionID, model.BlockFootnote))
					if err == sql.ErrNoRows {
						continue
					}
					if err != nil {
						return err
					}
					w.Footnotes = append(w.Footnotes, *note)
				}
			}
		}

		w.Anchor, err = scanAnchor(tx.QueryRowContext(ctx, `SELECT `+anchorCols+` FROM anchors
 WHERE book_id=? AND revision_id=? AND block_id=? AND status=? ORDER BY created_at,anchor_id LIMIT 1`, target.BookID, target.RevisionID, id, model.AnchorActive))
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		for _, group := range [][]model.Block{w.Before, w.After, w.Footnotes} {
			for _, blk := range group {
				if blk.SectionID == "" || blk.SectionID == w.Section.SectionID {
					continue
				}
				if w.NeighborSections != nil {
					if _, ok := w.NeighborSections[blk.SectionID]; ok {
						continue
					}
				}
				sec, sErr := scanSection(tx.QueryRowContext(ctx, sectionByID, blk.SectionID))
				if sErr == nil && sec != nil {
					if w.NeighborSections == nil {
						w.NeighborSections = map[string]model.Section{}
					}
					w.NeighborSections[blk.SectionID] = *sec
				}
			}
		}
		w.Backlinks, err = list(ctx, tx, scanBacklink, backlinksByBlock, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &w, nil
}

const anchorCols = "anchor_id,book_id,revision_id,section_id,block_id,section_path_json,page_label,exact,prefix,suffix,norm_offset_hint,status,candidate_block_id,candidate_exact,candidate_prefix,candidate_suffix,migration_note,created_at,attribution_json,attribution_drift,attribution_drift_note"

func (s *Store) SaveAnchor(ctx context.Context, a *model.Anchor) error {
	return s.SaveAnchors(ctx, []model.Anchor{*a})
}

func (s *Store) SaveAnchors(ctx context.Context, anchors []model.Anchor) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		for _, a := range anchors {
			if a.Status == "" {
				a.Status = model.AnchorActive
			}
			if !model.ValidAnchorStatus(a.Status) {
				return fmt.Errorf("invalid anchor status %q for %s", a.Status, a.AnchorID)
			}
			var existingBookID string
			if err := tx.QueryRowContext(ctx, `SELECT book_id FROM anchors WHERE anchor_id=?`, a.AnchorID).Scan(&existingBookID); err == nil {
				if existingBookID != a.BookID {
					return fmt.Errorf("anchor ID collision %s: existing book %s != %s", a.AnchorID, existingBookID, a.BookID)
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO anchors (`+anchorCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(anchor_id) DO UPDATE SET book_id=excluded.book_id,revision_id=excluded.revision_id,
 section_id=excluded.section_id,block_id=excluded.block_id,section_path_json=excluded.section_path_json,
 page_label=excluded.page_label,exact=excluded.exact,prefix=excluded.prefix,suffix=excluded.suffix,
 norm_offset_hint=excluded.norm_offset_hint,status=excluded.status,
 candidate_block_id=excluded.candidate_block_id,candidate_exact=excluded.candidate_exact,
 candidate_prefix=excluded.candidate_prefix,candidate_suffix=excluded.candidate_suffix,
 migration_note=excluded.migration_note,attribution_json=excluded.attribution_json,
 attribution_drift=excluded.attribution_drift,attribution_drift_note=excluded.attribution_drift_note`, a.AnchorID, a.BookID, a.RevisionID, a.SectionID, a.BlockID, jsonField{a.SectionPath}, a.PageLabel, a.Exact, a.Prefix, a.Suffix, a.NormOffsetHint, a.Status, a.CandidateBlockID, a.CandidateExact, a.CandidatePrefix, a.CandidateSuffix, a.MigrationNote, a.CreatedAt.UTC(), jsonField{a.Attribution}, a.AttributionDrift, a.AttributionDriftNote)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func scanAnchor(row scanner) (*model.Anchor, error) {
	var v model.Anchor
	err := row.Scan(&v.AnchorID, &v.BookID, &v.RevisionID, &v.SectionID, &v.BlockID, jsonField{&v.SectionPath}, &v.PageLabel, &v.Exact, &v.Prefix, &v.Suffix, &v.NormOffsetHint, &v.Status, &v.CandidateBlockID, &v.CandidateExact, &v.CandidatePrefix, &v.CandidateSuffix, &v.MigrationNote, &v.CreatedAt, jsonField{&v.Attribution}, &v.AttributionDrift, &v.AttributionDriftNote)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Store) GetAnchor(ctx context.Context, id string) (*model.Anchor, error) {
	return scanAnchor(s.db.QueryRowContext(ctx, "SELECT "+anchorCols+" FROM anchors WHERE anchor_id=?", id))
}

func (s *Store) ListAnchorsByBook(ctx context.Context, id string) ([]model.Anchor, error) {
	return list(ctx, s.db, scanAnchor, "SELECT "+anchorCols+" FROM anchors WHERE book_id=? ORDER BY created_at,anchor_id", id)
}

func (s *Store) UpdateAnchorStatus(ctx context.Context, id string, status model.AnchorStatus) error {
	if !model.ValidAnchorStatus(status) {
		return fmt.Errorf("invalid anchor status %q", status)
	}
	res, err := s.db.ExecContext(ctx, "UPDATE anchors SET status=? WHERE anchor_id=?", status, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (s *Store) ReplaceConcepts(ctx context.Context, concepts []model.Concept) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM concepts"); err != nil {
			return err
		}
		for _, v := range concepts {
			_, err := tx.ExecContext(ctx, `INSERT INTO concepts (concept_id,canonical,kind,aliases_json,description,topic_id,updated_at)
 VALUES (?,?,?,?,?,?,?)`, v.ConceptID, v.Canonical, v.Kind, jsonField{v.Aliases}, v.Description, v.TopicID, v.UpdatedAt.UTC())
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) ListConcepts(ctx context.Context) ([]model.Concept, error) {
	return list(ctx, s.db, func(row scanner) (*model.Concept, error) {
		var v model.Concept
		err := row.Scan(&v.ConceptID, &v.Canonical, &v.Kind, jsonField{&v.Aliases}, &v.Description, &v.TopicID, &v.UpdatedAt)
		return &v, err
	}, "SELECT concept_id,canonical,kind,aliases_json,description,topic_id,updated_at FROM concepts ORDER BY canonical,concept_id")
}

func (s *Store) ReplaceWikiLinks(ctx context.Context, slug string, links []model.Link, backlinks []model.Backlink) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM links WHERE source_slug=?", slug); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM backlinks WHERE wiki_slug=?", slug); err != nil {
			return err
		}
		for _, v := range links {
			_, err := tx.ExecContext(ctx, "INSERT INTO links (source_slug,target_slug,kind,weight) VALUES (?,?,?,?)", slug, v.TargetSlug, v.Kind, v.Weight)
			if err != nil {
				return err
			}
		}
		for _, v := range backlinks {
			if v.Role == "" {
				v.Role = "citation"
			}
			_, err := tx.ExecContext(ctx, "INSERT INTO backlinks (anchor_id,block_id,book_id,wiki_slug,wiki_title,role) VALUES (?,?,?,?,?,?)", v.AnchorID, v.BlockID, v.BookID, slug, v.WikiTitle, v.Role)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *Store) PruneWikiLinks(ctx context.Context, activeSlugs []string) error {
	return s.transaction(ctx, func(tx *sql.Tx) error {
		if len(activeSlugs) == 0 {
			if _, err := tx.ExecContext(ctx, "DELETE FROM links"); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "DELETE FROM backlinks")
			return err
		}
		placeholders := strings.Repeat(",?", len(activeSlugs))[1:]
		args := make([]any, len(activeSlugs))
		for i, slug := range activeSlugs {
			args[i] = slug
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM links WHERE source_slug NOT IN ("+placeholders+")", args...); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM backlinks WHERE wiki_slug NOT IN ("+placeholders+")", args...); err != nil {
			return err
		}
		return nil
	})
}

func (s *Store) ListLinks(ctx context.Context) ([]model.Link, error) {
	return list(ctx, s.db, func(row scanner) (*model.Link, error) {
		var v model.Link
		err := row.Scan(&v.SourceSlug, &v.TargetSlug, &v.Kind, &v.Weight)
		return &v, err
	}, "SELECT source_slug,target_slug,kind,weight FROM links ORDER BY source_slug,target_slug,kind")
}

const backlinkSelect = "SELECT anchor_id,block_id,book_id,wiki_slug,wiki_title,role FROM backlinks "
const backlinksByBlock = backlinkSelect + "WHERE block_id=? ORDER BY wiki_slug,anchor_id,role"

func scanBacklink(row scanner) (*model.Backlink, error) {
	var v model.Backlink
	err := row.Scan(&v.AnchorID, &v.BlockID, &v.BookID, &v.WikiSlug, &v.WikiTitle, &v.Role)
	return &v, err
}

func (s *Store) ListBacklinksForAnchor(ctx context.Context, id string) ([]model.Backlink, error) {
	return list(ctx, s.db, scanBacklink, backlinkSelect+"WHERE anchor_id=? ORDER BY wiki_slug,role", id)
}

func (s *Store) ListBacklinksForBlock(ctx context.Context, id string) ([]model.Backlink, error) {
	return list(ctx, s.db, scanBacklink, backlinksByBlock, id)
}

const jobCols = "job_id,kind,mode,status,budget_usd,spent_usd,total_items,done_items,error_msg,created_at,updated_at"

func (s *Store) UpsertJob(ctx context.Context, v *model.Job) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO jobs (`+jobCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(job_id) DO UPDATE SET kind=excluded.kind,mode=excluded.mode,status=excluded.status,
 budget_usd=excluded.budget_usd,spent_usd=excluded.spent_usd,total_items=excluded.total_items,
 done_items=excluded.done_items,error_msg=excluded.error_msg,updated_at=excluded.updated_at`,
		v.JobID, v.Kind, v.Mode, v.Status, v.BudgetUSD, v.SpentUSD, v.TotalItems, v.DoneItems, v.ErrorMsg, v.CreatedAt.UTC(), v.UpdatedAt.UTC())
	return err
}

func scanJob(row scanner) (*model.Job, error) {
	var v model.Job
	err := row.Scan(&v.JobID, &v.Kind, &v.Mode, &v.Status, &v.BudgetUSD, &v.SpentUSD, &v.TotalItems, &v.DoneItems, &v.ErrorMsg, &v.CreatedAt, &v.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (s *Store) GetJob(ctx context.Context, id string) (*model.Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, "SELECT "+jobCols+" FROM jobs WHERE job_id=?", id))
}

func (s *Store) ListJobs(ctx context.Context, limit int) ([]model.Job, error) {
	if limit <= 0 {
		limit = -1
	}
	return list(ctx, s.db, scanJob, "SELECT "+jobCols+" FROM jobs ORDER BY updated_at DESC,job_id LIMIT ?", limit)
}

func (s *Store) MarkJobItem(ctx context.Context, v model.JobItem) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO job_items (job_id,item_key,status,error_msg,updated_at) VALUES (?,?,?,?,?)
 ON CONFLICT(job_id,item_key) DO UPDATE SET status=excluded.status,error_msg=excluded.error_msg,updated_at=excluded.updated_at`,
		v.JobID, v.ItemKey, v.Status, v.ErrorMsg, v.UpdatedAt.UTC())
	return err
}

func (s *Store) ListDoneJobItems(ctx context.Context, id string) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT item_key FROM job_items WHERE job_id=? AND status=?", id, model.JobCompleted)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	done := map[string]bool{}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		done[key] = true
	}
	return done, rows.Err()
}
