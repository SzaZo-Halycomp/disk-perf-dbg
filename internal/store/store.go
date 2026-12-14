// Package store keeps everything fbmon measures in one SQLite file (WAL
// mode) through the pure-Go modernc.org/sqlite driver.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// Store is the SQLite database.
type Store struct {
	db   *sql.DB
	path string

	mu        sync.Mutex
	metricIDs map[metricKey]int64
	rawCutoff atomic.Int64 // see RawCutoff
	// compacting is set while Compact runs (one at a time).
	compacting atomic.Bool
}

type metricKey struct{ module, name, labels string }

// Open opens (or creates) the database at path and applies the core schema.
func Open(ctx context.Context, path string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}
	// auto_vacuum comes first: a new database frees pages incrementally
	// only if it is set before anything is written (SPEC §4.4). On an older
	// database it does nothing (see Maintain).
	dsn := "file:" + path +
		"?_pragma=auto_vacuum(INCREMENTAL)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=busy_timeout(5000)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=foreign_keys(ON)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	// One connection: SQLite has a single writer anyway, and this keeps
	// writes from ever failing with SQLITE_BUSY inside the process.
	db.SetMaxOpenConns(1)
	db.SetConnMaxIdleTime(0)

	s := &Store{db: db, path: path, metricIDs: make(map[metricKey]int64)}
	if err := s.Ping(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	var mode string
	if err := db.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		db.Close()
		return nil, fmt.Errorf("read journal mode: %w", err)
	}
	if mode != "wal" {
		db.Close()
		return nil, fmt.Errorf("journal mode is %q, want wal", mode)
	}
	if err := s.Migrate(ctx, "core", coreMigrations); err != nil {
		db.Close()
		return nil, err
	}
	cutoff, _, err := s.state(ctx, stateRawCutoff)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("read raw cutoff: %w", err)
	}
	s.rawCutoff.Store(cutoff)
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Ping checks that the database answers.
func (s *Store) Ping(ctx context.Context) error {
	var one int
	return s.db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
}

// DB exposes the handle for module-owned tables.
func (s *Store) DB() *sql.DB { return s.db }

// Migrate applies, in order, the statements of scope that have not been
// applied yet. Statement i is recorded as (scope, i), so a scope may only
// ever append statements, never change or reorder old ones.
func (s *Store) Migrate(ctx context.Context, scope string, stmts []string) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migration (
		scope TEXT NOT NULL, idx INTEGER NOT NULL, applied_at INTEGER NOT NULL,
		PRIMARY KEY(scope, idx)) WITHOUT ROWID`); err != nil {
		return fmt.Errorf("migrations table: %w", err)
	}
	var applied int
	if err := s.db.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM schema_migration WHERE scope = ?", scope).Scan(&applied); err != nil {
		return fmt.Errorf("migrations of %s: %w", scope, err)
	}
	if applied > len(stmts) {
		return fmt.Errorf("migrations of %s: database has %d, code has only %d (database is newer than this build)",
			scope, applied, len(stmts))
	}
	for i := applied; i < len(stmts); i++ {
		err := s.inTx(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, stmts[i]); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx,
				"INSERT INTO schema_migration(scope, idx, applied_at) VALUES (?, ?, ?)",
				scope, i, time.Now().UnixMilli())
			return err
		})
		if err != nil {
			return fmt.Errorf("migration %s #%d: %w", scope, i, err)
		}
	}
	return nil
}

func (s *Store) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}
	return tx.Commit()
}

// Point is one sample of a metric (SPEC §6.1).
type Point struct {
	Module string
	Name   string            // "disk.f_await_ms"
	Labels map[string]string // {"dev": "sdd"}; nil means none
	Unit   string
	TS     int64 // UTC epoch ms
	Value  float64
}

// Batch collects the writes of one collect cycle into one transaction.
type Batch struct {
	ctx   context.Context
	s     *Store
	tx    *sql.Tx
	ins   *sql.Stmt
	newID map[metricKey]int64 // ids first seen in this transaction
}

// WriteBatch runs fn inside one transaction and commits when fn returns nil.
func (s *Store) WriteBatch(ctx context.Context, fn func(*Batch) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin batch: %w", err)
	}
	ins, err := tx.PrepareContext(ctx, "INSERT INTO point(metric_id, ts, value) VALUES (?, ?, ?)")
	if err != nil {
		return errors.Join(fmt.Errorf("prepare batch: %w", err), tx.Rollback())
	}
	b := &Batch{ctx: ctx, s: s, tx: tx, ins: ins, newID: make(map[metricKey]int64)}
	err = fn(b)
	ins.Close()
	if err != nil {
		return errors.Join(err, tx.Rollback())
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit batch: %w", err)
	}
	// Only now are the new metric ids real; a rolled-back id must not be cached.
	s.mu.Lock()
	for k, id := range b.newID {
		s.metricIDs[k] = id
	}
	s.mu.Unlock()
	return nil
}

// Tx is the batch's transaction, for writes to module-owned tables.
func (b *Batch) Tx() *sql.Tx { return b.tx }

// Point stores one sample.
func (b *Batch) Point(p Point) error {
	id, err := b.metricID(p)
	if err != nil {
		return err
	}
	if _, err := b.ins.ExecContext(b.ctx, id, p.TS, p.Value); err != nil {
		return fmt.Errorf("insert point %s: %w", p.Name, err)
	}
	return nil
}

func (b *Batch) metricID(p Point) (int64, error) {
	labels := "{}"
	if len(p.Labels) > 0 {
		raw, err := json.Marshal(p.Labels) // map keys come out sorted: stable text
		if err != nil {
			return 0, err
		}
		labels = string(raw)
	}
	k := metricKey{p.Module, p.Name, labels}
	if id, ok := b.newID[k]; ok {
		return id, nil
	}
	b.s.mu.Lock()
	id, ok := b.s.metricIDs[k]
	b.s.mu.Unlock()
	if ok {
		return id, nil
	}
	if _, err := b.tx.ExecContext(b.ctx,
		"INSERT INTO metric(module, name, labels, unit) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING",
		p.Module, p.Name, labels, nullIfEmpty(p.Unit)); err != nil {
		return 0, fmt.Errorf("insert metric %s: %w", p.Name, err)
	}
	if err := b.tx.QueryRowContext(b.ctx,
		"SELECT id FROM metric WHERE module = ? AND name = ? AND labels = ?",
		p.Module, p.Name, labels).Scan(&id); err != nil {
		return 0, fmt.Errorf("find metric %s: %w", p.Name, err)
	}
	b.newID[k] = id
	return id, nil
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// ModuleState is a module's row in module_state (SPEC §6.2), shown on the
// Modules page.
type ModuleState struct {
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
	LastOK    int64  `json:"last_ok,omitempty"` // UTC epoch ms
	LastError string `json:"last_error,omitempty"`
}

// SetModuleState writes enabled, available and reason; it keeps the last
// collect result.
func (s *Store) SetModuleState(ctx context.Context, m ModuleState) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO module_state(name, enabled, available, reason)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET enabled = excluded.enabled,
			available = excluded.available, reason = excluded.reason`,
		m.Name, m.Enabled, m.Available, nullIfEmpty(m.Reason))
	if err != nil {
		return fmt.Errorf("module state %s: %w", m.Name, err)
	}
	return nil
}

// RecordCollect stores the result of one collect cycle. A success clears
// the last error.
func (s *Store) RecordCollect(ctx context.Context, name string, ts int64, collectErr error) error {
	var err error
	if collectErr == nil {
		_, err = s.db.ExecContext(ctx,
			"UPDATE module_state SET last_ok = ?, last_error = NULL WHERE name = ?", ts, name)
	} else {
		_, err = s.db.ExecContext(ctx,
			"UPDATE module_state SET last_error = ? WHERE name = ?", collectErr.Error(), name)
	}
	if err != nil {
		return fmt.Errorf("record collect %s: %w", name, err)
	}
	return nil
}

// ModuleStates returns every module_state row, by name.
func (s *Store) ModuleStates(ctx context.Context) ([]ModuleState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT name, enabled, available,
		COALESCE(reason, ''), COALESCE(last_ok, 0), COALESCE(last_error, '')
		FROM module_state ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("module states: %w", err)
	}
	defer rows.Close()
	var out []ModuleState
	for rows.Next() {
		var m ModuleState
		if err := rows.Scan(&m.Name, &m.Enabled, &m.Available, &m.Reason, &m.LastOK, &m.LastError); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
