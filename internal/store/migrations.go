package store

// coreMigrations is the core schema (SPEC §6.1, §6.2). Append only: each
// statement's position is its migration id.
var coreMigrations = []string{
	`CREATE TABLE metric (
		id      INTEGER PRIMARY KEY,
		module  TEXT NOT NULL,
		name    TEXT NOT NULL,
		labels  TEXT NOT NULL DEFAULT '{}',
		unit    TEXT,
		UNIQUE(module, name, labels)
	)`,
	`CREATE TABLE point (
		metric_id INTEGER NOT NULL,
		ts        INTEGER NOT NULL,
		value     REAL NOT NULL
	)`,
	`CREATE INDEX point_metric_ts ON point(metric_id, ts)`,
	`CREATE TABLE point_1m (
		metric_id INTEGER NOT NULL, ts INTEGER NOT NULL,
		min REAL, avg REAL, max REAL, cnt INTEGER,
		PRIMARY KEY(metric_id, ts)
	) WITHOUT ROWID`,
	`CREATE TABLE run (id INTEGER PRIMARY KEY, name TEXT, notes TEXT,
		started_at INTEGER, ended_at INTEGER, profile TEXT, keep INTEGER DEFAULT 0)`,
	`CREATE TABLE mark (id INTEGER PRIMARY KEY, ts INTEGER, note TEXT, source TEXT, run_id INTEGER)`,
	`CREATE INDEX mark_ts ON mark(ts)`,
	`CREATE TABLE incident (id INTEGER PRIMARY KEY, opened_at INTEGER, closed_at INTEGER,
		triggers TEXT, summary TEXT, run_id INTEGER)`,
	`CREATE INDEX incident_opened_at ON incident(opened_at)`,
	`CREATE TABLE module_state (name TEXT PRIMARY KEY, enabled INTEGER,
		available INTEGER, reason TEXT, last_ok INTEGER, last_error TEXT)`,
	`CREATE TABLE report (id INTEGER PRIMARY KEY, created_at INTEGER,
		range_from INTEGER, range_to INTEGER, run_id INTEGER, path TEXT, verdicts TEXT)`,
	// M7: what the report covers and how it was made.
	`ALTER TABLE report ADD COLUMN name TEXT`,
	`ALTER TABLE report ADD COLUMN scope TEXT`,
	`ALTER TABLE report ADD COLUMN incident_id INTEGER`,
	`ALTER TABLE report ADD COLUMN sql_detail TEXT`,
	`ALTER TABLE report ADD COLUMN anonymized INTEGER`,
	`ALTER TABLE report ADD COLUMN top_verdict TEXT`,
	// M9: retention and rollup bookkeeping (SPEC §4.4).
	`CREATE TABLE store_state (key TEXT PRIMARY KEY, value INTEGER NOT NULL) WITHOUT ROWID`,
}
