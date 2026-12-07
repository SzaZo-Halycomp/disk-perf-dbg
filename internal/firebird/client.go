// Package firebird is fbmon's connection to the monitored Firebird server
// (SPEC §5.4): one shared attachment to the monitored database, used only
// in read-only, read-committed transactions (SPEC §10.1), plus helpers to
// open other databases on the same server (the probe database).
package firebird

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nakagami/firebirdsql"

	"fbmon/internal/core"
)

// Client is the shared connection to the monitored database.
type Client struct {
	cfg core.FirebirdConfig

	mu sync.Mutex
	db *sql.DB

	ownTx atomic.Uint64 // transactions fbmon started in the monitored database
}

// NewClient returns a client for cfg, or nil when Firebird is not configured.
// It does not connect; the first query does.
func NewClient(cfg *core.Config) *Client {
	if cfg.Firebird == nil {
		return nil
	}
	return &Client{cfg: *cfg.Firebird}
}

// Config returns the connection settings (the password included: do not log it).
func (c *Client) Config() core.FirebirdConfig { return c.cfg }

// Problem returns why the client cannot work, or "" when it can try.
func (c *Client) Problem() string {
	switch {
	case c == nil:
		return "no firebird configured"
	case c.cfg.Host == "":
		return "firebird.host not set"
	case c.cfg.Database == "":
		return "firebird.database not set"
	}
	return ""
}

// DSN returns the driver connection string for database on the configured
// server.
func (c *Client) DSN(database string) string {
	q := url.Values{}
	q.Set("wire_crypt", strings.ToLower(c.cfg.WireCrypt))
	q.Set("auth_plugin_name", c.cfg.AuthPlugin)
	q.Set("charset", "UTF8")
	if c.cfg.Role != "" {
		q.Set("role", c.cfg.Role)
	}
	// host:port/<database>: an absolute path keeps its leading slash
	// (host:port//var/db.fdb); an alias does not (host:port/employee).
	segs := strings.Split(database, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return url.UserPassword(c.cfg.User, c.cfg.Password).String() + "@" +
		net.JoinHostPort(c.cfg.Host, strconv.Itoa(c.cfg.Port)) + "/" + strings.Join(segs, "/") +
		"?" + q.Encode()
}

func (c *Client) handle() *sql.DB {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.db == nil {
		db, _ := sql.Open("firebirdsql", c.DSN(c.cfg.Database)) // never fails: it only parses lazily
		// One attachment for all of fbmon's monitoring queries, kept open.
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		db.SetConnMaxIdleTime(0)
		db.SetConnMaxLifetime(0)
		c.db = db
	}
	return c.db
}

// ReadOnly runs fn in a new read-only, read-committed transaction on the
// monitored database. MON$ tables are a snapshot taken at the first access in
// a transaction, so every poll needs its own.
func (c *Client) ReadOnly(ctx context.Context, fn func(*sql.Tx) error) error {
	if p := c.Problem(); p != "" {
		return errors.New(p)
	}
	// A dead attachment (server restart) needs no handling here: the driver
	// reports it as driver.ErrBadConn and database/sql dials a new one.
	tx, err := c.handle().BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: true})
	if err != nil {
		return fmt.Errorf("firebird %s: %w", c.where(), err)
	}
	c.ownTx.Add(1)
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// OwnTransactions is how many transactions fbmon has started in the
// monitored database; fb-header subtracts them from the tps.
func (c *Client) OwnTransactions() uint64 { return c.ownTx.Load() }

// where names the server for error messages (never the password).
func (c *Client) where() string {
	return net.JoinHostPort(c.cfg.Host, strconv.Itoa(c.cfg.Port)) + ":" + c.cfg.Database
}

// Close detaches.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.db == nil {
		return nil
	}
	err := c.db.Close()
	c.db = nil
	return err
}

// ServerInfo is what the connection test shows.
type ServerInfo struct {
	EngineVersion string `json:"engine_version"`
	ODS           string `json:"ods"`
	PageSize      int    `json:"page_size"`
	ForcedWrites  bool   `json:"forced_writes"`
	SQLDialect    int    `json:"sql_dialect"`
	AuthMethod    string `json:"auth_method"`
	WireEncrypted bool   `json:"wire_encrypted"`
	WireCrypt     string `json:"wire_crypt_plugin,omitempty"`
	Protocol      string `json:"protocol"`
	ElapsedMs     int64  `json:"elapsed_ms"`
}

// Test connects with a fresh attachment (not the shared one) and returns
// what the server says about itself and this connection.
func (c *Client) Test(ctx context.Context) (ServerInfo, error) {
	var info ServerInfo
	if p := c.Problem(); p != "" {
		return info, errors.New(p)
	}
	t0 := time.Now()
	db, err := sql.Open("firebirdsql", c.DSN(c.cfg.Database))
	if err != nil {
		return info, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted, ReadOnly: true})
	if err != nil {
		return info, fmt.Errorf("connect to %s: %w", c.where(), err)
	}
	defer tx.Rollback()
	c.ownTx.Add(1)
	var odsMajor, odsMinor, fw int
	err = tx.QueryRowContext(ctx, `SELECT RDB$GET_CONTEXT('SYSTEM', 'ENGINE_VERSION'),
		d.MON$ODS_MAJOR, d.MON$ODS_MINOR, d.MON$PAGE_SIZE, d.MON$FORCED_WRITES, d.MON$SQL_DIALECT,
		TRIM(COALESCE(a.MON$AUTH_METHOD, '')), COALESCE(a.MON$WIRE_ENCRYPTED, FALSE),
		TRIM(COALESCE(a.MON$WIRE_CRYPT_PLUGIN, '')), TRIM(COALESCE(a.MON$REMOTE_PROTOCOL, ''))
		FROM MON$DATABASE d CROSS JOIN MON$ATTACHMENTS a
		WHERE a.MON$ATTACHMENT_ID = CURRENT_CONNECTION`).Scan(
		&info.EngineVersion, &odsMajor, &odsMinor, &info.PageSize, &fw, &info.SQLDialect,
		&info.AuthMethod, &info.WireEncrypted, &info.WireCrypt, &info.Protocol)
	if err != nil {
		return info, fmt.Errorf("query server info: %w", err)
	}
	info.ODS = fmt.Sprintf("%d.%d", odsMajor, odsMinor)
	info.ForcedWrites = fw == 1
	info.ElapsedMs = time.Since(t0).Milliseconds()
	return info, nil
}

// OpenOther returns a fresh pool for another database on the same server
// (for the probe database). The caller closes it.
func (c *Client) OpenOther(database string) (*sql.DB, error) {
	return sql.Open("firebirdsql", c.DSN(database))
}

// CreateDatabase creates database on the server.
func (c *Client) CreateDatabase(ctx context.Context, database string) error {
	db, err := sql.Open("firebirdsql_createdb", c.DSN(database))
	if err != nil {
		return err
	}
	defer db.Close()
	return db.PingContext(ctx)
}

// SetForcedWrites switches forced writes of database through the services API.
func (c *Client) SetForcedWrites(database string, on bool) error {
	mm, err := firebirdsql.NewMaintenanceManager(net.JoinHostPort(c.cfg.Host, strconv.Itoa(c.cfg.Port)),
		c.cfg.User, c.cfg.Password, firebirdsql.NewServiceManagerOptions())
	if err != nil {
		return fmt.Errorf("services API: %w", err)
	}
	// Each call opens and closes its own service connection.
	if on {
		return mm.SetWriteModeSync(database)
	}
	return mm.SetWriteModeAsync(database)
}

// IsMissingDatabase reports whether err says the database file does not exist.
func IsMissingDatabase(err error) bool {
	var fe *firebirdsql.FbError
	if errors.As(err, &fe) {
		for _, code := range fe.GDSCodes {
			if code == 335544344 || code == 335544734 { // isc_io_error, isc_io_open_err
				return true
			}
		}
	}
	return err != nil && strings.Contains(err.Error(), "No such file")
}

// SiblingPath returns name in the folder of database (a server-side path).
func SiblingPath(database, name string) string {
	if i := strings.LastIndexAny(database, `/\`); i >= 0 {
		return database[:i+1] + name
	}
	return name // an alias: the server's default folder
}

// SamePath reports whether two server-side database paths are the same file
// (case-insensitively on the name, to be safe on Windows servers).
func SamePath(a, b string) bool {
	clean := func(p string) string { return strings.ToLower(path.Clean(strings.ReplaceAll(p, `\`, "/"))) }
	return clean(a) == clean(b)
}
