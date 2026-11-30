package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// schemaVersion is bumped whenever a one-shot data migration is added.
const schemaVersion = 2

// Store persists dossier snapshots, amendments and activity events in SQLite.
type Store struct {
	db *sql.DB
}

// sqliteDSN builds a modernc.org/sqlite DSN with per-connection pragmas so
// that every pooled connection gets WAL, busy_timeout and immediate write
// transactions (avoids SQLITE_BUSY on read→write lock upgrades).
func sqliteDSN(path string) string {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_txlock", "immediate")
	return "file:" + path + "?" + q.Encode()
}

func OpenStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return s, nil
}

// migrate creates tables, then adds missing columns, then creates indexes.
// Indexes must come last: an index on a column added by ALTER TABLE cannot be
// created before that column exists on a legacy database.
func (s *Store) migrate() error {
	tables := `
CREATE TABLE IF NOT EXISTS dossiers (
  id TEXT PRIMARY KEY,
  uid TEXT,
  title TEXT,
  short_title TEXT,
  dossier_url TEXT,
  stage TEXT,
  progress_pct REAL,
  active_in_seance INTEGER,
  current_article TEXT,
  amendments_total INTEGER,
  amendments_examined INTEGER,
  amendments_adopted INTEGER,
  amendments_rejected INTEGER,
  amendments_remaining INTEGER,
  whats_advancing TEXT,
  whats_blocking TEXT,
  last_event TEXT,
  updated_at TEXT
);
CREATE TABLE IF NOT EXISTS activity_events (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  timestamp TEXT,
  dossier_id TEXT,
  dossier_title TEXT,
  kind TEXT,
  summary TEXT
);
CREATE TABLE IF NOT EXISTS amendments (
  id TEXT PRIMARY KEY,
  dossier_id TEXT,
  number INTEGER,
  article TEXT,
  author TEXT,
  political_group TEXT,
  status TEXT,
  summary TEXT,
  before_text TEXT,
  after_text TEXT,
  updated_at TEXT
);
CREATE TABLE IF NOT EXISTS meta (
  key TEXT PRIMARY KEY,
  value TEXT
);`
	if _, err := s.db.Exec(tables); err != nil {
		return err
	}

	// Column migration: event_key on legacy activity_events tables.
	var hasKey int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('activity_events') WHERE name='event_key'`).Scan(&hasKey); err != nil {
		return err
	}
	if hasKey == 0 {
		if _, err := s.db.Exec(`ALTER TABLE activity_events ADD COLUMN event_key TEXT`); err != nil {
			return err
		}
	}
	// Backfill keys and drop duplicates so the unique index can be built.
	if _, err := s.db.Exec(`UPDATE activity_events SET event_key = dossier_id || '|' || kind || '|' || summary WHERE event_key IS NULL`); err != nil {
		return err
	}
	if _, err := s.db.Exec(`DELETE FROM activity_events WHERE id NOT IN (SELECT MIN(id) FROM activity_events GROUP BY event_key)`); err != nil {
		return err
	}

	indexes := `
CREATE UNIQUE INDEX IF NOT EXISTS idx_activity_events_key ON activity_events(event_key);
CREATE INDEX IF NOT EXISTS idx_activity_events_ts ON activity_events(timestamp DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_activity_events_dossier ON activity_events(dossier_id);
CREATE INDEX IF NOT EXISTS idx_amendments_dossier_number ON amendments(dossier_id, number);`
	if _, err := s.db.Exec(indexes); err != nil {
		return err
	}
	if _, err := s.db.Exec(followsSchema); err != nil {
		return err
	}
	if err := s.migrateLegis(); err != nil {
		return fmt.Errorf("legislature schema: %w", err)
	}

	return s.migrateData()
}

// migrateData runs one-shot data fixes, gated by meta.schema_version.
func (s *Store) migrateData() error {
	v, err := s.GetMeta("schema_version")
	if err != nil {
		return err
	}
	var cur int
	fmt.Sscan(v, &cur)
	if cur >= schemaVersion {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if cur < 2 {
		// v1 re-keyed demo amendments onto real dossiers in live mode. The
		// official site never served amendment JSON, so every amendment (and
		// derived "Amendement N …" event) attached to a non-demo dossier is fake.
		if _, err := tx.Exec(`DELETE FROM amendments WHERE dossier_id NOT LIKE 'demo-%'`); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM activity_events WHERE dossier_id NOT LIKE 'demo-%' AND summary LIKE 'Amendement %'`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES ('schema_version', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, fmt.Sprint(schemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Close() error { return s.db.Close() }

// SaveAmendments upserts amendments.
func (s *Store) SaveAmendments(amendments []Amendment) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := upsertAmendments(tx, amendments); err != nil {
		return err
	}
	return tx.Commit()
}

// ReplaceAmendments makes the amendments of the given dossiers exactly match
// the provided set: stale rows for those dossiers are removed, others upserted.
func (s *Store) ReplaceAmendments(dossierIDs []string, amendments []Amendment) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	keep := map[string]bool{}
	for _, a := range amendments {
		keep[a.ID] = true
	}
	for _, did := range dossierIDs {
		rows, err := tx.Query(`SELECT id FROM amendments WHERE dossier_id = ?`, did)
		if err != nil {
			return err
		}
		var stale []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			if !keep[id] {
				stale = append(stale, id)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for _, id := range stale {
			if _, err := tx.Exec(`DELETE FROM amendments WHERE id = ?`, id); err != nil {
				return err
			}
		}
	}
	if err := upsertAmendments(tx, amendments); err != nil {
		return err
	}
	return tx.Commit()
}

func upsertAmendments(tx *sql.Tx, amendments []Amendment) error {
	stmt, err := tx.Prepare(`INSERT INTO amendments (id, dossier_id, number, article, author, political_group, status, summary, before_text, after_text, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET dossier_id=excluded.dossier_id, number=excluded.number, article=excluded.article, author=excluded.author, political_group=excluded.political_group, status=excluded.status, summary=excluded.summary, before_text=excluded.before_text, after_text=excluded.after_text, updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, a := range amendments {
		if _, err := stmt.Exec(a.ID, a.DossierID, a.Number, a.Article, a.Author, a.Group, a.Status, a.Summary, a.BeforeText, a.AfterText, a.UpdatedAt.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return nil
}

// ListAmendments returns amendments for a dossier, ordered by number.
func (s *Store) ListAmendments(dossierID string) ([]Amendment, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(dossier_id,''), COALESCE(number,0), COALESCE(article,''), COALESCE(author,''), COALESCE(political_group,''), COALESCE(status,''), COALESCE(summary,''), COALESCE(before_text,''), COALESCE(after_text,''), COALESCE(updated_at,'') FROM amendments WHERE dossier_id = ? ORDER BY number ASC`, dossierID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Amendment
	for rows.Next() {
		var a Amendment
		var ts string
		if err := rows.Scan(&a.ID, &a.DossierID, &a.Number, &a.Article, &a.Author, &a.Group, &a.Status, &a.Summary, &a.BeforeText, &a.AfterText, &ts); err != nil {
			return nil, err
		}
		a.UpdatedAt, _ = time.Parse(time.RFC3339, ts)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Store) SaveDossiers(dossiers []DossierLegislatif) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO dossiers (id, uid, title, short_title, dossier_url, stage, progress_pct, active_in_seance, current_article, amendments_total, amendments_examined, amendments_adopted, amendments_rejected, amendments_remaining, whats_advancing, whats_blocking, last_event, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET uid=excluded.uid, title=excluded.title, short_title=excluded.short_title, dossier_url=excluded.dossier_url, stage=excluded.stage, progress_pct=excluded.progress_pct, active_in_seance=excluded.active_in_seance, current_article=excluded.current_article, amendments_total=excluded.amendments_total, amendments_examined=excluded.amendments_examined, amendments_adopted=excluded.amendments_adopted, amendments_rejected=excluded.amendments_rejected, amendments_remaining=excluded.amendments_remaining, whats_advancing=excluded.whats_advancing, whats_blocking=excluded.whats_blocking, last_event=excluded.last_event, updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, d := range dossiers {
		adv, _ := json.Marshal(d.WhatsAdvancing)
		blk, _ := json.Marshal(d.WhatsBlocking)
		if _, err := stmt.Exec(d.ID, d.UID, d.Title, d.ShortTitle, d.DossierURL, d.Stage, d.ProgressPct, boolToInt(d.ActiveInSeance), d.CurrentArticle, d.AmendmentsTotal, d.AmendmentsExamined, d.AmendmentsAdopted, d.AmendmentsRejected, d.AmendmentsRemaining, string(adv), string(blk), d.LastEvent, d.UpdatedAt.UTC().Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PruneDossiersNotIn deletes every dossier (with its amendments and activity
// events) whose id is not in keep. An empty keep set is refused so that a
// transient empty snapshot can never wipe the database.
func (s *Store) PruneDossiersNotIn(keep []string) (int64, error) {
	if len(keep) == 0 {
		return 0, fmt.Errorf("prune: empty keep set refused")
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(keep)), ",")
	args := make([]any, len(keep))
	for i, id := range keep {
		args[i] = id
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM dossiers WHERE id NOT IN (`+ph+`)`, args...)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if _, err := tx.Exec(`DELETE FROM amendments WHERE dossier_id NOT IN (`+ph+`)`, args...); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM activity_events WHERE dossier_id NOT IN (`+ph+`)`, args...); err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// PruneDemoDossiers deletes demo-* dossiers with their amendments and events.
func (s *Store) PruneDemoDossiers() (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM dossiers WHERE id LIKE 'demo-%'`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	if _, err := tx.Exec(`DELETE FROM amendments WHERE dossier_id LIKE 'demo-%'`); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM activity_events WHERE dossier_id LIKE 'demo-%'`); err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// CountDossiers returns the number of stored dossiers.
func (s *Store) CountDossiers() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM dossiers`).Scan(&n)
	return n, err
}

func eventKey(e ActivityEvent) string {
	return fmt.Sprintf("%s|%s|%s", e.DossierID, e.Kind, e.Summary)
}

func (s *Store) SaveActivity(events []ActivityEvent) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO activity_events (timestamp, dossier_id, dossier_title, kind, summary, event_key) VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range events {
		if _, err := stmt.Exec(e.Timestamp.UTC().Format(time.RFC3339), e.DossierID, e.DossierTitle, e.Kind, e.Summary, eventKey(e)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ListDossiers() ([]DossierLegislatif, error) {
	rows, err := s.db.Query(`SELECT id, uid, title, short_title, dossier_url, stage, progress_pct, active_in_seance, current_article, amendments_total, amendments_examined, amendments_adopted, amendments_rejected, amendments_remaining, whats_advancing, whats_blocking, last_event, updated_at FROM dossiers ORDER BY updated_at DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DossierLegislatif
	for rows.Next() {
		var d DossierLegislatif
		var active int
		var adv, blk sql.NullString
		var updated string
		if err := rows.Scan(&d.ID, &d.UID, &d.Title, &d.ShortTitle, &d.DossierURL, &d.Stage, &d.ProgressPct, &active, &d.CurrentArticle, &d.AmendmentsTotal, &d.AmendmentsExamined, &d.AmendmentsAdopted, &d.AmendmentsRejected, &d.AmendmentsRemaining, &adv, &blk, &d.LastEvent, &updated); err != nil {
			return nil, err
		}
		d.ActiveInSeance = active != 0
		json.Unmarshal([]byte(adv.String), &d.WhatsAdvancing)
		json.Unmarshal([]byte(blk.String), &d.WhatsBlocking)
		d.UpdatedAt, _ = time.Parse(time.RFC3339, updated)
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) ListActivity(limit int) ([]ActivityEvent, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(timestamp,''), COALESCE(dossier_id,''), COALESCE(dossier_title,''), COALESCE(kind,''), COALESCE(summary,'') FROM activity_events ORDER BY timestamp DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActivityEvent
	for rows.Next() {
		var e ActivityEvent
		var ts string
		if err := rows.Scan(&e.ID, &ts, &e.DossierID, &e.DossierTitle, &e.Kind, &e.Summary); err != nil {
			return nil, err
		}
		e.Timestamp, _ = time.Parse(time.RFC3339, ts)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) SetMeta(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func (s *Store) GetMeta(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key=?`, key).Scan(&v)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return v, err
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
