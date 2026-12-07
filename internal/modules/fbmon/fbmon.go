// Package fbmon polls the Firebird monitoring tables (SPEC §5.4 fb-mon):
// attachments, transactions, running statements and the database's I/O and
// record counters. fbmon's own attachment is always left out.
//
// Light profile: aggregates, running statements and the oldest transaction
// of each client. Detailed profile: every attachment and transaction too.
package fbmon

import (
	"context"
	"database/sql"
	"fmt"
	"net/netip"
	"sort"
	"strings"
	"time"

	"fbmon/internal/core"
	"fbmon/internal/firebird"
	"fbmon/internal/store"
)

// Module is the fb-mon module.
type Module struct {
	fb     *firebird.Client
	sqlMax int
	longMs int64 // incident trigger: a statement running longer (SPEC §4.3)
	env    core.ModuleEnv

	prev     dbStats
	prevAt   time.Time
	havePrev bool
}

// New returns the module; SQL text is cut at modules.fb-mon.sql_max_len.
func New(cfg *core.Config, fb *firebird.Client) *Module {
	mc, _ := cfg.Module("fb-mon")
	n := mc.Int("sql_max_len", 2000)
	if n < 100 || n > 30000 {
		n = 2000
	}
	return &Module{fb: fb, sqlMax: n, longMs: int64(cfg.Incidents.Thresholds.StatementRunningS) * 1000}
}

func (*Module) Name() string  { return "fb-mon" }
func (*Module) Group() string { return "firebird" }

var eventTables = []store.EventTable{
	{ID: "fb-statements", Title: "Statements", Table: "fb_statement", TSCol: "ts", Columns: []store.EventColumn{
		{Name: "ts", Title: "Seen", Type: "time"},
		{Name: "duration_ms", Title: "Running (ms)", Type: "number"},
		{Name: "user_name", Title: "User", Type: "text"},
		{Name: "ip", Title: "Client", Type: "text"},
		{Name: "process", Title: "Process", Type: "text"},
		{Name: "state", Title: "State", Type: "text"},
		{Name: "att_id", Title: "Att", Type: "number"},
		{Name: "tra_id", Title: "Tx", Type: "number"},
		{Name: "sql", Title: "SQL", Type: "text"},
		{Name: "plan", Title: "Plan", Type: "text"},
	}},
	{ID: "fb-transactions", Title: "Transactions", Table: "fb_transaction", TSCol: "ts", Columns: []store.EventColumn{
		{Name: "ts", Title: "Seen", Type: "time"},
		{Name: "age_s", Title: "Age (s)", Type: "number"},
		{Name: "tra_id", Title: "Tx", Type: "number"},
		{Name: "att_id", Title: "Att", Type: "number"},
		{Name: "user_name", Title: "User", Type: "text"},
		{Name: "ip", Title: "Client", Type: "text"},
		{Name: "isolation", Title: "Isolation", Type: "text"},
		{Name: "lock_timeout", Title: "Lock timeout", Type: "number"},
		{Name: "read_only", Title: "Read-only", Type: "number"},
	}},
	{ID: "fb-attachments", Title: "Attachments", Table: "fb_attachment", TSCol: "ts", Columns: []store.EventColumn{
		{Name: "ts", Title: "Seen", Type: "time"},
		{Name: "att_id", Title: "Att", Type: "number"},
		{Name: "user_name", Title: "User", Type: "text"},
		{Name: "ip", Title: "Client", Type: "text"},
		{Name: "process", Title: "Process", Type: "text"},
		{Name: "pid", Title: "PID", Type: "number"},
		{Name: "protocol", Title: "Protocol", Type: "text"},
		{Name: "auth", Title: "Auth", Type: "text"},
		{Name: "connected_s", Title: "Connected (s)", Type: "number"},
		{Name: "state", Title: "State", Type: "text"},
		{Name: "system", Title: "System", Type: "number"},
	}},
}

func (*Module) Describe() core.ModuleInfo {
	return core.ModuleInfo{
		Title:       "Firebird monitoring",
		Description: "MON$ATTACHMENTS, MON$TRANSACTIONS, running MON$STATEMENTS and the database's I/O and record counters (fbmon's own attachment excluded).",
		Metrics: []core.MetricInfo{
			{Name: "fb.attachments", Description: "user attachments; label ip for each client"},
			{Name: "fb.transactions"}, {Name: "fb.oldest_tx_age_s", Unit: "s"},
			{Name: "fb.statements_running"}, {Name: "fb.longest_statement_ms", Unit: "ms"},
			{Name: "fb.fetches_s", Unit: "/s"}, {Name: "fb.reads_s", Unit: "/s"},
			{Name: "fb.writes_s", Unit: "/s"}, {Name: "fb.marks_s", Unit: "/s"},
			{Name: "fb.cache_hit_pct", Unit: "%", Description: "1 − reads/fetches over the interval"},
			{Name: "fb.inserts_s", Unit: "/s"}, {Name: "fb.updates_s", Unit: "/s"}, {Name: "fb.deletes_s", Unit: "/s"},
			{Name: "fb.backouts_s", Unit: "/s"}, {Name: "fb.purges_s", Unit: "/s"}, {Name: "fb.expunges_s", Unit: "/s"},
		},
		EventTables:     eventTables,
		DefaultLight:    30 * time.Second,
		DefaultDetailed: 5 * time.Second,
	}
}

func (*Module) Migrations() []string {
	return []string{
		`CREATE TABLE fb_attachment (ts INTEGER NOT NULL, att_id INTEGER, user_name TEXT, role TEXT, ip TEXT,
			process TEXT, pid INTEGER, protocol TEXT, auth TEXT, connected_s INTEGER, state TEXT,
			system INTEGER, run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX fb_attachment_ts ON fb_attachment(ts)`,
		`CREATE TABLE fb_transaction (ts INTEGER NOT NULL, tra_id INTEGER, att_id INTEGER, user_name TEXT,
			ip TEXT, age_s INTEGER, isolation TEXT, lock_timeout INTEGER, read_only INTEGER,
			run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX fb_transaction_ts ON fb_transaction(ts)`,
		`CREATE TABLE fb_statement (ts INTEGER NOT NULL, stmt_id INTEGER, att_id INTEGER, tra_id INTEGER,
			user_name TEXT, ip TEXT, process TEXT, state TEXT, duration_ms INTEGER, sql TEXT, plan TEXT,
			run_id INTEGER, incident_id INTEGER)`,
		`CREATE INDEX fb_statement_ts ON fb_statement(ts)`,
	}
}

func (m *Module) Check(context.Context) core.PrereqResult {
	if p := m.fb.Problem(); p != "" {
		return core.Unavailable(p)
	}
	return core.Available()
}

func (m *Module) Start(_ context.Context, env core.ModuleEnv) error {
	m.env = env
	m.havePrev = false
	return nil
}

func (*Module) Stop(context.Context) error { return nil }
func (*Module) Rules() []core.Rule         { return nil }
func (*Module) ReportSection(context.Context, core.TimeRange) (core.Section, error) {
	return core.Section{}, nil
}

// ---- snapshot ----------------------------------------------------------------

type attachment struct {
	id                      int64
	user, role, ip, process string
	pid                     int64
	protocol, auth          string
	connectedS              int64
	state                   int64
	system                  bool
}

type transaction struct {
	id, attID, ageS int64
	isolation       int64
	lockTimeout     int64
	readOnly        bool
}

type statement struct {
	id, attID, traID int64
	state            int64
	durationMs       int64
	sql, plan        string
}

// dbStats are cumulative counters: the database's minus fbmon's own attachment.
type dbStats struct {
	reads, writes, fetches, marks                         int64
	inserts, updates, deletes, backouts, purges, expunges int64
}

func (a dbStats) sub(b dbStats) dbStats {
	return dbStats{a.reads - b.reads, a.writes - b.writes, a.fetches - b.fetches, a.marks - b.marks,
		a.inserts - b.inserts, a.updates - b.updates, a.deletes - b.deletes,
		a.backouts - b.backouts, a.purges - b.purges, a.expunges - b.expunges}
}

func (a dbStats) anyNegative() bool {
	return a.reads < 0 || a.writes < 0 || a.fetches < 0 || a.marks < 0 || a.inserts < 0 ||
		a.updates < 0 || a.deletes < 0 || a.backouts < 0 || a.purges < 0 || a.expunges < 0
}

type snapshot struct {
	atts  []attachment
	txs   []transaction
	stmts []statement
	stats dbStats
}

const attQuery = `SELECT a.MON$ATTACHMENT_ID, TRIM(COALESCE(a.MON$USER, '')), TRIM(COALESCE(a.MON$ROLE, '')),
	TRIM(COALESCE(a.MON$REMOTE_ADDRESS, '')), TRIM(COALESCE(a.MON$REMOTE_PROCESS, '')),
	COALESCE(a.MON$REMOTE_PID, 0), TRIM(COALESCE(a.MON$REMOTE_PROTOCOL, '')),
	TRIM(COALESCE(a.MON$AUTH_METHOD, '')), CAST(DATEDIFF(SECOND FROM a.MON$TIMESTAMP TO CURRENT_TIMESTAMP) AS BIGINT),
	a.MON$STATE, a.MON$SYSTEM_FLAG
	FROM MON$ATTACHMENTS a WHERE a.MON$ATTACHMENT_ID <> CURRENT_CONNECTION`

const txQuery = `SELECT t.MON$TRANSACTION_ID, t.MON$ATTACHMENT_ID,
	CAST(DATEDIFF(SECOND FROM t.MON$TIMESTAMP TO CURRENT_TIMESTAMP) AS BIGINT),
	t.MON$ISOLATION_MODE, t.MON$LOCK_TIMEOUT, t.MON$READ_ONLY
	FROM MON$TRANSACTIONS t WHERE t.MON$ATTACHMENT_ID <> CURRENT_CONNECTION`

// stmtQuery cuts SQL text and plan on the server, so no blob is fetched.
// %d is the configured SQL length (an int from config, not user input).
const stmtQuery = `SELECT s.MON$STATEMENT_ID, s.MON$ATTACHMENT_ID, COALESCE(s.MON$TRANSACTION_ID, 0),
	s.MON$STATE, CAST(DATEDIFF(MILLISECOND FROM s.MON$TIMESTAMP TO CURRENT_TIMESTAMP) AS BIGINT),
	CAST(COALESCE(SUBSTRING(s.MON$SQL_TEXT FROM 1 FOR %[1]d), '') AS VARCHAR(%[1]d)),
	CAST(COALESCE(SUBSTRING(s.MON$EXPLAINED_PLAN FROM 1 FOR 4000), '') AS VARCHAR(4000))
	FROM MON$STATEMENTS s
	WHERE s.MON$STATE <> 0 AND s.MON$ATTACHMENT_ID <> CURRENT_CONNECTION`

// statsQuery returns the database counters (row 1) and fbmon's own (row 2).
const statsQuery = `SELECT 1, io.MON$PAGE_READS, io.MON$PAGE_WRITES, io.MON$PAGE_FETCHES, io.MON$PAGE_MARKS,
	r.MON$RECORD_INSERTS, r.MON$RECORD_UPDATES, r.MON$RECORD_DELETES,
	r.MON$RECORD_BACKOUTS, r.MON$RECORD_PURGES, r.MON$RECORD_EXPUNGES
	FROM MON$DATABASE d JOIN MON$IO_STATS io ON io.MON$STAT_ID = d.MON$STAT_ID
	JOIN MON$RECORD_STATS r ON r.MON$STAT_ID = d.MON$STAT_ID
	UNION ALL
	SELECT 2, io.MON$PAGE_READS, io.MON$PAGE_WRITES, io.MON$PAGE_FETCHES, io.MON$PAGE_MARKS,
	r.MON$RECORD_INSERTS, r.MON$RECORD_UPDATES, r.MON$RECORD_DELETES,
	r.MON$RECORD_BACKOUTS, r.MON$RECORD_PURGES, r.MON$RECORD_EXPUNGES
	FROM MON$ATTACHMENTS a JOIN MON$IO_STATS io ON io.MON$STAT_ID = a.MON$STAT_ID
	JOIN MON$RECORD_STATS r ON r.MON$STAT_ID = a.MON$STAT_ID
	WHERE a.MON$ATTACHMENT_ID = CURRENT_CONNECTION`

func (m *Module) read(ctx context.Context) (snapshot, error) {
	var s snapshot
	err := m.fb.ReadOnly(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, attQuery)
		if err != nil {
			return fmt.Errorf("MON$ATTACHMENTS: %w", err)
		}
		for rows.Next() {
			var a attachment
			var sys int64
			if err := rows.Scan(&a.id, &a.user, &a.role, &a.ip, &a.process, &a.pid, &a.protocol,
				&a.auth, &a.connectedS, &a.state, &sys); err != nil {
				rows.Close()
				return err
			}
			a.system = sys == 1
			s.atts = append(s.atts, a)
		}
		rows.Close()

		rows, err = tx.QueryContext(ctx, txQuery)
		if err != nil {
			return fmt.Errorf("MON$TRANSACTIONS: %w", err)
		}
		for rows.Next() {
			var t transaction
			var ro int64
			if err := rows.Scan(&t.id, &t.attID, &t.ageS, &t.isolation, &t.lockTimeout, &ro); err != nil {
				rows.Close()
				return err
			}
			t.readOnly = ro == 1
			s.txs = append(s.txs, t)
		}
		rows.Close()

		rows, err = tx.QueryContext(ctx, fmt.Sprintf(stmtQuery, m.sqlMax))
		if err != nil {
			return fmt.Errorf("MON$STATEMENTS: %w", err)
		}
		for rows.Next() {
			var st statement
			if err := rows.Scan(&st.id, &st.attID, &st.traID, &st.state, &st.durationMs, &st.sql, &st.plan); err != nil {
				rows.Close()
				return err
			}
			s.stmts = append(s.stmts, st)
		}
		rows.Close()

		rows, err = tx.QueryContext(ctx, statsQuery)
		if err != nil {
			return fmt.Errorf("MON$IO_STATS: %w", err)
		}
		var db, own dbStats
		for rows.Next() {
			var which int64
			var d dbStats
			if err := rows.Scan(&which, &d.reads, &d.writes, &d.fetches, &d.marks, &d.inserts, &d.updates,
				&d.deletes, &d.backouts, &d.purges, &d.expunges); err != nil {
				rows.Close()
				return err
			}
			if which == 1 {
				db = d
			} else {
				own = d
			}
		}
		rows.Close()
		s.stats = db.sub(own)
		return rows.Err()
	})
	return s, err
}

// ---- collect -----------------------------------------------------------------

func (m *Module) Collect(ctx context.Context, profile core.Profile) error {
	snap, err := m.read(ctx)
	if err != nil {
		return err
	}
	now := m.env.Clock.Now()
	ts := now.UnixMilli()
	byAtt := make(map[int64]attachment, len(snap.atts))
	for _, a := range snap.atts {
		byAtt[a.id] = a
	}

	pts := aggregates(snap, byAtt, ts)
	if m.havePrev {
		if d := snap.stats.sub(m.prev); !d.anyNegative() {
			pts = append(pts, rates(d, now.Sub(m.prevAt), ts)...)
		} // else: the counters restarted (database closed by its last user)
	}
	m.prev, m.prevAt, m.havePrev = snap.stats, now, true

	var runID any
	if id := m.env.Store.ActiveRunID(ctx); id != 0 {
		runID = id
	}
	txs := snap.txs
	if profile != core.ProfileDetailed {
		txs = oldestPerClient(snap.txs, byAtt)
	}
	err = m.env.Store.WriteBatch(ctx, func(b *store.Batch) error {
		for _, p := range pts {
			if err := b.Point(p); err != nil {
				return err
			}
		}
		exec := func(q string, args ...any) error {
			_, err := b.Tx().ExecContext(ctx, q, args...)
			return err
		}
		for _, st := range snap.stmts {
			a := byAtt[st.attID]
			if err := exec(`INSERT INTO fb_statement(ts, stmt_id, att_id, tra_id, user_name, ip, process, state,
				duration_ms, sql, plan, run_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ts, st.id, st.attID, st.traID, a.user, a.ip, a.process, stmtState(st.state),
				st.durationMs, st.sql, st.plan, runID); err != nil {
				return err
			}
		}
		for _, t := range txs {
			a := byAtt[t.attID]
			if err := exec(`INSERT INTO fb_transaction(ts, tra_id, att_id, user_name, ip, age_s, isolation,
				lock_timeout, read_only, run_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ts, t.id, t.attID, a.user, a.ip, t.ageS, isolationName(t.isolation), t.lockTimeout,
				t.readOnly, runID); err != nil {
				return err
			}
		}
		if profile == core.ProfileDetailed {
			for _, a := range snap.atts {
				if err := exec(`INSERT INTO fb_attachment(ts, att_id, user_name, role, ip, process, pid, protocol,
					auth, connected_s, state, system, run_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					ts, a.id, a.user, a.role, a.ip, a.process, a.pid, a.protocol, a.auth, a.connectedS,
					attState(a.state), a.system, runID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err == nil {
		m.publishClients(snap, ts)
		m.publishLong(snap, ts)
	}
	return err
}

// publishLong publishes the longest running statement when it runs longer
// than the incident threshold (fb.long_statement, SPEC §4.3).
func (m *Module) publishLong(s snapshot, ts int64) {
	if m.longMs <= 0 {
		return
	}
	var long *statement
	for i := range s.stmts {
		if st := &s.stmts[i]; st.durationMs >= m.longMs && (long == nil || st.durationMs > long.durationMs) {
			long = st
		}
	}
	if long == nil {
		return
	}
	data := map[string]any{"duration_ms": long.durationMs, "stmt_id": long.id, "att_id": long.attID, "running": len(s.stmts)}
	for _, a := range s.atts {
		if a.id == long.attID {
			data["ip"], data["process"] = clientIP(a.ip), a.process
		}
	}
	m.env.Bus.Publish(core.Event{Topic: "fb.long_statement", TS: ts - long.durationMs, Module: "fb-mon", Data: data})
}

// publishClients tells the network modules (ping) which client addresses
// are attached.
func (m *Module) publishClients(s snapshot, ts int64) {
	seen := map[string]bool{}
	var ips []string
	for _, a := range s.atts {
		if a.system {
			continue
		}
		addr, err := netip.ParseAddr(clientIP(a.ip))
		if err != nil || seen[addr.String()] {
			continue // local (XNET/embedded) or not an address
		}
		seen[addr.String()] = true
		ips = append(ips, addr.String())
	}
	// An empty list too: the clients that left must not be pinged any more.
	sort.Strings(ips)
	m.env.Bus.Publish(core.Event{Topic: "clients.seen", TS: ts, Module: "fb-mon", Data: map[string]any{"ips": ips}})
}

func point(name, unit string, ts int64, v float64, labels map[string]string) store.Point {
	return store.Point{Module: "fb-mon", Name: name, Unit: unit, Labels: labels, TS: ts, Value: v}
}

// aggregates are the light-profile numbers.
func aggregates(s snapshot, byAtt map[int64]attachment, ts int64) []store.Point {
	perIP := map[string]int{}
	users := 0
	for _, a := range s.atts {
		if a.system {
			continue
		}
		users++
		perIP[clientIP(a.ip)]++
	}
	var oldest int64
	for _, t := range s.txs {
		if byAtt[t.attID].system {
			continue
		}
		if t.ageS > oldest {
			oldest = t.ageS
		}
	}
	var longest int64
	for _, st := range s.stmts {
		if st.durationMs > longest {
			longest = st.durationMs
		}
	}
	pts := []store.Point{
		point("fb.attachments", "", ts, float64(users), nil),
		point("fb.transactions", "", ts, float64(len(s.txs)), nil),
		point("fb.oldest_tx_age_s", "s", ts, float64(oldest), nil),
		point("fb.statements_running", "", ts, float64(len(s.stmts)), nil),
		point("fb.longest_statement_ms", "ms", ts, float64(longest), nil),
	}
	ips := make([]string, 0, len(perIP))
	for ip := range perIP {
		ips = append(ips, ip)
	}
	sort.Strings(ips)
	for _, ip := range ips {
		pts = append(pts, point("fb.client_attachments", "", ts, float64(perIP[ip]), map[string]string{"ip": ip}))
	}
	return pts
}

// rates turns counter deltas over dt into per-second metrics.
func rates(d dbStats, dt time.Duration, ts int64) []store.Point {
	sec := dt.Seconds()
	if sec <= 0 {
		return nil
	}
	r := func(name string, v int64) store.Point { return point(name, "/s", ts, float64(v)/sec, nil) }
	pts := []store.Point{
		r("fb.fetches_s", d.fetches), r("fb.reads_s", d.reads), r("fb.writes_s", d.writes), r("fb.marks_s", d.marks),
		r("fb.inserts_s", d.inserts), r("fb.updates_s", d.updates), r("fb.deletes_s", d.deletes),
		r("fb.backouts_s", d.backouts), r("fb.purges_s", d.purges), r("fb.expunges_s", d.expunges),
	}
	if d.fetches > 0 {
		hit := 100 * (1 - float64(d.reads)/float64(d.fetches))
		if hit < 0 {
			hit = 0
		}
		pts = append(pts, point("fb.cache_hit_pct", "%", ts, hit, nil))
	}
	return pts
}

// oldestPerClient keeps each client's oldest transaction (light profile).
func oldestPerClient(txs []transaction, byAtt map[int64]attachment) []transaction {
	best := map[string]transaction{}
	for _, t := range txs {
		a := byAtt[t.attID]
		if a.system {
			continue
		}
		k := clientIP(a.ip) + "|" + a.user
		if cur, ok := best[k]; !ok || t.ageS > cur.ageS {
			best[k] = t
		}
	}
	out := make([]transaction, 0, len(best))
	for _, t := range best {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out
}

// clientIP drops a "/port" suffix, if the server adds one.
func clientIP(addr string) string {
	if addr == "" {
		return "local"
	}
	if i := strings.LastIndexByte(addr, '/'); i > 0 {
		return addr[:i]
	}
	return addr
}

func isolationName(v int64) string {
	switch v {
	case 0:
		return "consistency"
	case 1:
		return "snapshot"
	case 2:
		return "read committed record version"
	case 3:
		return "read committed no record version"
	case 4:
		return "read committed read consistency"
	}
	return fmt.Sprint(v)
}

func stmtState(v int64) string {
	switch v {
	case 1:
		return "active"
	case 2:
		return "stalled"
	}
	return fmt.Sprint(v)
}

func attState(v int64) string {
	if v == 1 {
		return "active"
	}
	return "idle"
}
