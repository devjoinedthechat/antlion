package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	_ "modernc.org/sqlite"

	"github.com/devjoinedthechat/antlion/internal/domain"
)

const schema = `
CREATE TABLE IF NOT EXISTS meta (
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS projects (
  id         TEXT PRIMARY KEY,
  name       TEXT NOT NULL,
  key_hash   TEXT NOT NULL UNIQUE,
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS traps (
  id          TEXT PRIMARY KEY,
  project_id  TEXT NOT NULL REFERENCES projects(id),
  token       TEXT NOT NULL UNIQUE,
  kind        TEXT NOT NULL,
  name        TEXT NOT NULL,
  note        TEXT NOT NULL DEFAULT '',
  params      TEXT NOT NULL DEFAULT '{}',
  created_at  INTEGER NOT NULL,
  disabled_at INTEGER
);
CREATE INDEX IF NOT EXISTS traps_project ON traps(project_id, created_at);
CREATE TABLE IF NOT EXISTS bites (
  id         TEXT PRIMARY KEY,
  trap_id    TEXT NOT NULL REFERENCES traps(id),
  project_id TEXT NOT NULL,
  at         INTEGER NOT NULL,
  channel    TEXT NOT NULL,
  source_ip  TEXT NOT NULL DEFAULT '',
  client     TEXT NOT NULL DEFAULT '',
  user_agent TEXT NOT NULL DEFAULT '',
  method     TEXT NOT NULL DEFAULT '',
  path       TEXT NOT NULL DEFAULT '',
  dns_name   TEXT NOT NULL DEFAULT '',
  dns_type   TEXT NOT NULL DEFAULT '',
  tool       TEXT NOT NULL DEFAULT '',
  session    TEXT NOT NULL DEFAULT '',
  detail     TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS bites_project_at ON bites(project_id, at DESC);
CREATE INDEX IF NOT EXISTS bites_trap_at ON bites(trap_id, at DESC);
CREATE TABLE IF NOT EXISTS sinks (
  id         TEXT PRIMARY KEY,
  project_id TEXT NOT NULL REFERENCES projects(id),
  kind       TEXT NOT NULL,
  url        TEXT NOT NULL,
  secret     TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS alerts (
  id         TEXT PRIMARY KEY,
  project_id TEXT NOT NULL,
  sink_id    TEXT NOT NULL,
  bite_id    TEXT NOT NULL,
  payload    BLOB NOT NULL,
  attempts   INTEGER NOT NULL DEFAULT 0,
  next_at    INTEGER NOT NULL,
  done_at    INTEGER,
  dead       INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS alerts_due ON alerts(next_at) WHERE done_at IS NULL;
`

// SQLite is a Store backed by one SQLite file in write-ahead-log mode.
type SQLite struct{ db *sql.DB }

// OpenSQLite opens (and if needed creates) the database at path.
func OpenSQLite(path string) (*SQLite, error) {
	q := url.Values{}
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Set("_txlock", "immediate")
	db, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	// SQLite allows one writer. A small pool keeps readers from queueing
	// behind it while busy_timeout absorbs the rare write collision.
	db.SetMaxOpenConns(4)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return &SQLite{db: db}, nil
}

// migrations run once each, in order. The schema constant is version 1; a
// change to an existing table is added here and never edited afterwards.
var migrations = []string{
	`ALTER TABLE traps ADD COLUMN location TEXT NOT NULL DEFAULT ''`,
	`CREATE INDEX IF NOT EXISTS alerts_done ON alerts(done_at) WHERE done_at IS NOT NULL`,
}

func migrate(db *sql.DB) error {
	var have int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&have); err != nil {
		return err
	}
	for i := have; i < len(migrations); i++ {
		tx, err := db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("step %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLite) Close() error { return s.db.Close() }

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMS(v int64) time.Time { return time.UnixMilli(v).UTC() }

func ptrTime(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := fromMS(v.Int64)
	return &t
}

func notFound(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (s *SQLite) CreateProject(ctx context.Context, p domain.Project) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO projects(id,name,key_hash,created_at) VALUES(?,?,?,?)`,
		p.ID, p.Name, p.KeyHash, ms(p.CreatedAt))
	return err
}

func (s *SQLite) scanProject(row *sql.Row) (domain.Project, error) {
	var p domain.Project
	var created int64
	if err := row.Scan(&p.ID, &p.Name, &p.KeyHash, &created); err != nil {
		return p, notFound(err)
	}
	p.CreatedAt = fromMS(created)
	return p, nil
}

func (s *SQLite) ProjectByKeyHash(ctx context.Context, keyHash string) (domain.Project, error) {
	return s.scanProject(s.db.QueryRowContext(ctx, `SELECT id,name,key_hash,created_at FROM projects WHERE key_hash=?`, keyHash))
}

func (s *SQLite) ProjectByID(ctx context.Context, id string) (domain.Project, error) {
	return s.scanProject(s.db.QueryRowContext(ctx, `SELECT id,name,key_hash,created_at FROM projects WHERE id=?`, id))
}

func (s *SQLite) CountProjects(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM projects`).Scan(&n)
	return n, err
}

func (s *SQLite) Projects(ctx context.Context) ([]domain.Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,name,key_hash,created_at FROM projects ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Project
	for rows.Next() {
		var p domain.Project
		var created int64
		if err := rows.Scan(&p.ID, &p.Name, &p.KeyHash, &created); err != nil {
			return nil, err
		}
		p.CreatedAt = fromMS(created)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *SQLite) SetProjectKeyHash(ctx context.Context, id, keyHash string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE projects SET key_hash=? WHERE id=?`, keyHash, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLite) CreateTrap(ctx context.Context, t domain.Trap) error {
	params, err := json.Marshal(t.Params)
	if err != nil {
		return err
	}
	if t.Params == nil {
		params = []byte("{}")
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO traps(id,project_id,token,kind,name,note,location,params,created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		t.ID, t.ProjectID, t.Token, string(t.Kind), t.Name, t.Note, t.Location, string(params), ms(t.CreatedAt))
	return err
}

const trapCols = `t.id,t.project_id,t.token,t.kind,t.name,t.note,t.location,t.params,t.created_at,t.disabled_at`

type scanner interface{ Scan(dest ...any) error }

func scanTrap(row scanner, extra ...any) (domain.Trap, error) {
	var t domain.Trap
	var kind, params string
	var created int64
	var disabled sql.NullInt64
	dest := append([]any{&t.ID, &t.ProjectID, &t.Token, &kind, &t.Name, &t.Note, &t.Location, &params, &created, &disabled}, extra...)
	if err := row.Scan(dest...); err != nil {
		return t, notFound(err)
	}
	t.Kind = domain.Kind(kind)
	t.CreatedAt = fromMS(created)
	t.DisabledAt = ptrTime(disabled)
	if params != "" && params != "{}" {
		if err := json.Unmarshal([]byte(params), &t.Params); err != nil {
			return t, fmt.Errorf("trap %s params: %w", t.ID, err)
		}
	}
	return t, nil
}

func (s *SQLite) TrapByToken(ctx context.Context, token string) (domain.Trap, error) {
	return scanTrap(s.db.QueryRowContext(ctx, `SELECT `+trapCols+` FROM traps t WHERE t.token=?`, token))
}

func (s *SQLite) TrapByID(ctx context.Context, projectID, id string) (domain.Trap, error) {
	return scanTrap(s.db.QueryRowContext(ctx, `SELECT `+trapCols+` FROM traps t WHERE t.project_id=? AND t.id=?`, projectID, id))
}

func (s *SQLite) ListTraps(ctx context.Context, projectID string) ([]domain.TrapSummary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+trapCols+`,
  (SELECT COUNT(*) FROM bites b WHERE b.trap_id=t.id),
  (SELECT MAX(at) FROM bites b WHERE b.trap_id=t.id)
FROM traps t WHERE t.project_id=? ORDER BY t.created_at DESC, t.id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.TrapSummary
	for rows.Next() {
		var n int
		var last sql.NullInt64
		t, err := scanTrap(rows, &n, &last)
		if err != nil {
			return nil, err
		}
		out = append(out, domain.TrapSummary{Trap: t, Bites: n, LastBite: ptrTime(last)})
	}
	return out, rows.Err()
}

func (s *SQLite) DisableTrap(ctx context.Context, projectID, id string, at time.Time) error {
	res, err := s.db.ExecContext(ctx, `UPDATE traps SET disabled_at=COALESCE(disabled_at,?) WHERE project_id=? AND id=?`, ms(at), projectID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLite) RecordBite(ctx context.Context, b domain.Bite, alerts []domain.Alert) error {
	detail := []byte("{}")
	if len(b.Detail) > 0 {
		var err error
		if detail, err = json.Marshal(b.Detail); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO bites(id,trap_id,project_id,at,channel,source_ip,client,user_agent,method,path,dns_name,dns_type,tool,session,detail)
VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		b.ID, b.TrapID, b.ProjectID, ms(b.At), string(b.Channel), b.SourceIP, b.Client, b.UserAgent, b.Method, b.Path, b.DNSName, b.DNSType, b.Tool, b.Session, string(detail)); err != nil {
		return err
	}
	for _, a := range alerts {
		if _, err := tx.ExecContext(ctx, `INSERT INTO alerts(id,project_id,sink_id,bite_id,payload,next_at) VALUES(?,?,?,?,?,?)`,
			a.ID, a.ProjectID, a.SinkID, a.BiteID, a.Payload, ms(a.NextAt)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLite) ListBites(ctx context.Context, projectID string, f BiteFilter) ([]domain.Bite, error) {
	if f.Limit <= 0 {
		f.Limit = 100
	}
	if f.Limit > 10000 {
		f.Limit = 10000
	}
	q := `SELECT id,trap_id,project_id,at,channel,source_ip,client,user_agent,method,path,dns_name,dns_type,tool,session,detail FROM bites WHERE project_id=?`
	args := []any{projectID}
	if f.TrapID != "" {
		q += ` AND trap_id=?`
		args = append(args, f.TrapID)
	}
	if f.Channel != "" {
		q += ` AND channel=?`
		args = append(args, string(f.Channel))
	}
	if !f.Since.IsZero() {
		q += ` AND at>=?`
		args = append(args, ms(f.Since))
	}
	if !f.Before.IsZero() {
		q += ` AND at<?`
		args = append(args, ms(f.Before))
	}
	q += ` ORDER BY at DESC, rowid DESC LIMIT ?`
	args = append(args, f.Limit)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Bite
	for rows.Next() {
		var b domain.Bite
		var at int64
		var channel, detail string
		if err := rows.Scan(&b.ID, &b.TrapID, &b.ProjectID, &at, &channel, &b.SourceIP, &b.Client, &b.UserAgent, &b.Method, &b.Path, &b.DNSName, &b.DNSType, &b.Tool, &b.Session, &detail); err != nil {
			return nil, err
		}
		b.At = fromMS(at)
		b.Channel = domain.Channel(channel)
		if detail != "" && detail != "{}" {
			if err := json.Unmarshal([]byte(detail), &b.Detail); err != nil {
				return nil, fmt.Errorf("bite %s detail: %w", b.ID, err)
			}
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *SQLite) BiteHistogram(ctx context.Context, projectID string, since time.Time, bucket time.Duration) (map[time.Time]int, error) {
	width := bucket.Milliseconds()
	if width <= 0 {
		return nil, fmt.Errorf("bucket must be positive")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT (at/?)*?, COUNT(*) FROM bites WHERE project_id=? AND at>=? GROUP BY 1`, width, width, projectID, ms(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[time.Time]int{}
	for rows.Next() {
		var start int64
		var n int
		if err := rows.Scan(&start, &n); err != nil {
			return nil, err
		}
		out[fromMS(start)] = n
	}
	return out, rows.Err()
}

func (s *SQLite) CreateSink(ctx context.Context, k domain.Sink) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO sinks(id,project_id,kind,url,secret,created_at) VALUES(?,?,?,?,?,?)`,
		k.ID, k.ProjectID, k.Kind, k.URL, k.Secret, ms(k.CreatedAt))
	return err
}

func scanSink(row scanner) (domain.Sink, error) {
	var k domain.Sink
	var created int64
	if err := row.Scan(&k.ID, &k.ProjectID, &k.Kind, &k.URL, &k.Secret, &created); err != nil {
		return k, notFound(err)
	}
	k.CreatedAt = fromMS(created)
	return k, nil
}

func (s *SQLite) ListSinks(ctx context.Context, projectID string) ([]domain.Sink, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,project_id,kind,url,secret,created_at FROM sinks WHERE project_id=? ORDER BY created_at, id`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Sink
	for rows.Next() {
		k, err := scanSink(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func (s *SQLite) SinkByID(ctx context.Context, projectID, id string) (domain.Sink, error) {
	return scanSink(s.db.QueryRowContext(ctx, `SELECT id,project_id,kind,url,secret,created_at FROM sinks WHERE project_id=? AND id=?`, projectID, id))
}

func (s *SQLite) DeleteSink(ctx context.Context, projectID, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sinks WHERE project_id=? AND id=?`, projectID, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *SQLite) DueAlerts(ctx context.Context, now time.Time, limit int) ([]domain.Alert, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,project_id,sink_id,bite_id,payload,attempts,next_at,last_error FROM alerts
WHERE done_at IS NULL AND next_at<=? ORDER BY next_at LIMIT ?`, ms(now), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Alert
	for rows.Next() {
		var a domain.Alert
		var next int64
		if err := rows.Scan(&a.ID, &a.ProjectID, &a.SinkID, &a.BiteID, &a.Payload, &a.Attempts, &next, &a.LastError); err != nil {
			return nil, err
		}
		a.NextAt = fromMS(next)
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *SQLite) AlertDone(ctx context.Context, id string, at time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE alerts SET done_at=?, last_error='' WHERE id=?`, ms(at), id)
	return err
}

func (s *SQLite) AlertFailed(ctx context.Context, id string, attempts int, nextAt time.Time, lastErr string, dead bool) error {
	if dead {
		_, err := s.db.ExecContext(ctx, `UPDATE alerts SET attempts=?, last_error=?, dead=1, done_at=? WHERE id=?`, attempts, lastErr, ms(nextAt), id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE alerts SET attempts=?, last_error=?, next_at=? WHERE id=?`, attempts, lastErr, ms(nextAt), id)
	return err
}

func (s *SQLite) Meta(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, key).Scan(&v)
	return v, notFound(err)
}

func (s *SQLite) SetMeta(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

// pruneBatch is how many rows one pruning transaction deletes. Small
// batches keep the write lock short, so a bite arriving meanwhile waits
// milliseconds, well inside the busy timeout.
var pruneBatch = 2000

func (s *SQLite) Prune(ctx context.Context, r Retention, now time.Time) (Pruned, error) {
	var out Pruned
	if r.MaxBitesPerTrap > 0 {
		rows, err := s.db.QueryContext(ctx, `SELECT trap_id FROM bites GROUP BY trap_id HAVING COUNT(*) > ?`, r.MaxBitesPerTrap)
		if err != nil {
			return out, err
		}
		var over []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return out, err
			}
			over = append(over, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return out, err
		}
		for _, id := range over {
			n, err := s.pruneTrap(ctx, id, r.MaxBitesPerTrap)
			out.Bites += n
			if err != nil {
				return out, err
			}
		}
	}
	if r.KeepAlerts > 0 {
		before := ms(now.Add(-r.KeepAlerts))
		n, err := s.deleteInBatches(ctx, func(tx *sql.Tx) (sql.Result, error) {
			return tx.ExecContext(ctx, `DELETE FROM alerts WHERE rowid IN (SELECT rowid FROM alerts WHERE done_at IS NOT NULL AND done_at < ? LIMIT ?)`, before, pruneBatch)
		})
		out.Alerts += n
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

// pruneTrap deletes one trap's bites older than its newest keep. Bites are
// ordered as ListBites orders them, so the ones kept are the ones listed.
func (s *SQLite) pruneTrap(ctx context.Context, trapID string, keep int) (int64, error) {
	return s.deleteInBatches(ctx, func(tx *sql.Tx) (sql.Result, error) {
		// The cutoff is found again in every batch, inside the same
		// transaction as the delete, so bites that arrived since are counted.
		var at, rowid int64
		err := tx.QueryRowContext(ctx, `SELECT at, rowid FROM bites WHERE trap_id=? ORDER BY at DESC, rowid DESC LIMIT 1 OFFSET ?`, trapID, keep).Scan(&at, &rowid)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return tx.ExecContext(ctx, `DELETE FROM bites WHERE rowid IN (SELECT rowid FROM bites WHERE trap_id=? AND (at < ? OR (at = ? AND rowid <= ?)) LIMIT ?)`,
			trapID, at, at, rowid, pruneBatch)
	})
}

// deleteInBatches runs del in its own transaction until it deletes fewer
// than a whole batch, and returns the rows deleted. del returns a nil result
// when there is nothing left to delete.
func (s *SQLite) deleteInBatches(ctx context.Context, del func(*sql.Tx) (sql.Result, error)) (int64, error) {
	var total int64
	for {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return total, err
		}
		res, err := del(tx)
		if err != nil {
			tx.Rollback()
			return total, err
		}
		var n int64
		if res != nil {
			n, _ = res.RowsAffected()
		}
		if err := tx.Commit(); err != nil {
			return total, err
		}
		total += n
		if n < int64(pruneBatch) {
			return total, nil
		}
	}
}
