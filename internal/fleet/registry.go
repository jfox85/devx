// Package fleet maintains an optional, read-only view of worker-owned sessions.
// It never opens the local DevX store or starts a session.
package fleet

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"time"

	"github.com/jfox85/devx/internal/directory"
	_ "modernc.org/sqlite"
)

const (
	heartbeatInterval = 10 * time.Second
	offlineAfter      = 90 * time.Second
)

type Registry struct {
	db       *sql.DB
	now      func() time.Time
	OnChange func(worker string)
}

const schema = `
CREATE TABLE IF NOT EXISTS workers (
 id TEXT PRIMARY KEY,
 generation INTEGER NOT NULL,
 sequence INTEGER NOT NULL,
 last_seen INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
 id TEXT PRIMARY KEY,
 worker TEXT NOT NULL REFERENCES workers(id),
 session_id TEXT NOT NULL,
 name TEXT NOT NULL,
 project TEXT NOT NULL,
 branch TEXT NOT NULL,
 agent TEXT NOT NULL,
 activity INTEGER NOT NULL DEFAULT 0,
 state TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS worker_sessions ON sessions(worker,id);
`

func Open(path string) (*Registry, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	// URL-escape filesystem names so '?' and '#' cannot change SQLite options.
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	if filepath.VolumeName(path) != "" {
		u.Path = "/" + u.Path
	}
	db, err := sql.Open("sqlite", u.String()+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(3000)")
	if err != nil {
		return nil, err
	}
	// Serialize short transactions, including the sequence check and write.
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Databases created by the initial directory release have no activity column.
	var n int
	err = db.QueryRow("SELECT count(*) FROM pragma_table_info('sessions') WHERE name='activity'").Scan(&n)
	if err == nil && n == 0 {
		_, err = db.Exec("ALTER TABLE sessions ADD COLUMN activity INTEGER NOT NULL DEFAULT 0")
	}
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &Registry{db: db, now: time.Now}, nil
}

func (r *Registry) Close() error { return r.db.Close() }

type Summary = directory.Summary
type Report = directory.Report
type Receipt = directory.Receipt

var errConflict = errors.New("worker generation or sequence conflict")

// sync handles both heartbeats (no report) and updates. A generation changes
// only when a full replacement has committed, never just because a reporter
// restarted. A late snapshot cannot erase a newer generation.
func (r *Registry) sync(ctx context.Context, worker string, generation int64, report *Report) (Receipt, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return Receipt{}, err
	}
	defer func() { _ = tx.Rollback() }()
	var gen, seq, seen int64
	err = tx.QueryRowContext(ctx, "SELECT generation, sequence, last_seen FROM workers WHERE id=?", worker).Scan(&gen, &seq, &seen)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, err
	}

	reply := Receipt{Generation: gen, NextSequence: seq + 1, SnapshotRequired: generation != gen || gen == 0}
	if generation < gen {
		return reply, errConflict
	}
	now := r.now().UnixMilli()
	if report == nil {
		if generation == gen && now-seen >= heartbeatInterval.Milliseconds() {
			if _, err = tx.ExecContext(ctx, "UPDATE workers SET last_seen=? WHERE id=?", now, worker); err != nil {
				return Receipt{}, err
			}
		}
		return reply, tx.Commit()
	}
	if gen == generation && report.Sequence <= seq {
		return reply, nil
	}
	if report.Kind == "delta" && (gen != generation || report.Sequence != seq+1) {
		reply.SnapshotRequired = true
		return reply, errConflict
	}

	_, err = tx.ExecContext(ctx, `INSERT INTO workers(id,generation,sequence,last_seen) VALUES (?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET generation=excluded.generation,sequence=excluded.sequence,last_seen=excluded.last_seen`, worker, generation, report.Sequence, now)
	if err != nil {
		return Receipt{}, err
	}
	if report.Kind == "snapshot" {
		if _, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE worker=?", worker); err != nil {
			return Receipt{}, err
		}
	}
	for _, id := range report.Removed {
		if _, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE worker=? AND session_id=?", worker, id); err != nil {
			return Receipt{}, err
		}
	}
	if len(report.Sessions) > 0 {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO sessions(id,worker,session_id,name,project,branch,agent,state,activity)
 VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,project=excluded.project,
 branch=excluded.branch,agent=excluded.agent,state=excluded.state,activity=excluded.activity`)
		if err != nil {
			return Receipt{}, err
		}
		defer func() { _ = stmt.Close() }()
		for _, s := range report.Sessions {
			if _, err = stmt.ExecContext(ctx, worker+"~"+s.SessionID, worker, s.SessionID, s.Name, s.Project, s.Branch, s.Agent, s.State, s.Activity); err != nil {
				return Receipt{}, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return Receipt{}, err
	}
	if r.OnChange != nil {
		r.OnChange(worker)
	}
	return Receipt{Generation: generation, NextSequence: report.Sequence + 1}, nil
}

type Session = directory.Session
type Page = directory.Page

type query struct {
	id, worker, state, after string
	limit                    int
}

func (r *Registry) read(ctx context.Context, q query) (Page, error) {
	statement := `SELECT s.id,s.worker,s.session_id,s.name,s.project,s.branch,s.agent,s.state,s.activity,w.last_seen
 FROM sessions s JOIN workers w ON w.id=s.worker WHERE s.id>?`
	args := []any{q.after}
	if q.id != "" {
		statement += " AND s.id=?"
		args = append(args, q.id)
	}
	if q.worker != "" {
		statement += " AND s.worker=?"
		args = append(args, q.worker)
	}
	if q.state != "" {
		statement += " AND s.state=?"
		args = append(args, q.state)
	}
	rows, err := r.db.QueryContext(ctx, statement+" ORDER BY s.id LIMIT ?", append(args, q.limit+1)...)
	if err != nil {
		return Page{}, err
	}
	defer func() { _ = rows.Close() }()
	now := r.now()
	page := Page{Sessions: make([]Session, 0, q.limit)}
	for rows.Next() {
		if len(page.Sessions) == q.limit {
			page.Next = page.Sessions[q.limit-1].ID
			break
		}
		var s Session
		var ms int64
		if err := rows.Scan(&s.ID, &s.Worker, &s.SessionID, &s.Name, &s.Project, &s.Branch, &s.Agent, &s.State, &s.Activity, &ms); err != nil {
			return Page{}, err
		}
		s.LastSeen = time.UnixMilli(ms).UTC()
		s.Online = now.Sub(s.LastSeen) < offlineAfter
		page.Sessions = append(page.Sessions, s)
	}
	return page, rows.Err()
}
