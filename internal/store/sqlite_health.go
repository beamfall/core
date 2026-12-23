package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// sqliteQuickCheckTimeout bounds the startup quick_check (CORE-0483). A check
// that runs out of time is not evidence of corruption: boot continues with a
// warning and runtime SQLITE_CORRUPT detection stays armed.
var sqliteQuickCheckTimeout = 60 * time.Second

// sqliteHealth is the store's database health state (CORE-0483). The first
// SQLITE_CORRUPT or SQLITE_NOTADB error seen on the catalog or events handles
// latches it; from then on every statement on a writer handle is refused with
// the recorded *DatabaseCorruptedError, so nothing writes to a damaged file.
// Reads keep flowing through the read pools. Nothing is ever moved or deleted:
// recovery is an operator restore that keeps the damaged file beside it.
type sqliteHealth struct {
	dataDir string
	logger  *slog.Logger
	corrupt atomic.Pointer[DatabaseCorruptedError]
	once    sync.Once
	// bootLogged keeps the degraded-boot guidance to one log line.
	bootLogged atomic.Bool
}

func newSQLiteHealth(dataDir string, logger *slog.Logger) *sqliteHealth {
	if logger == nil {
		logger = slog.Default()
	}
	return &sqliteHealth{dataDir: dataDir, logger: logger}
}

// corruption returns the latched corruption, or nil while healthy.
func (h *sqliteHealth) corruption() *DatabaseCorruptedError {
	if h == nil {
		return nil
	}
	return h.corrupt.Load()
}

// corruptedError builds the operator-facing error for one database, naming
// the newest local backup to restore from.
func (h *sqliteHealth) corruptedError(name, path, detail string) *DatabaseCorruptedError {
	e := &DatabaseCorruptedError{Name: name, Path: path, Detail: detail}
	if h != nil {
		e.DataDir = h.dataDir
		e.NewestBackup, e.RestoreCommand = newestLocalBackup(h.dataDir)
	}
	return e
}

// observe latches corruption when err is a SQLite corruption error and returns
// err unchanged, so callers keep their own error handling.
func (h *sqliteHealth) observe(name, path string, err error) error {
	if h == nil || !isSQLiteCorruption(err) {
		return err
	}
	h.once.Do(func() {
		e := h.corruptedError(name, path, err.Error())
		h.corrupt.Store(e)
		h.logger.Error("database corruption detected; refusing writes until restored",
			"database", name, "path", path, "detail", e.Detail,
			"newestBackup", e.NewestBackup, "restore", e.RestoreCommand)
	})
	return err
}

// latchAtBoot latches a startup quick_check corruption when degraded boot is
// allowed, and reports whether it did; any other error stays fatal to Open.
func (h *sqliteHealth) latchAtBoot(allowed bool, err error) bool {
	var corrupt *DatabaseCorruptedError
	if !allowed || !errors.As(err, &corrupt) {
		return false
	}
	h.once.Do(func() { h.corrupt.Store(corrupt) })
	if h.bootLogged.Swap(true) {
		return true
	}
	latched := h.corrupt.Load()
	h.logger.Error("database failed its startup integrity check; starting degraded with writes refused and migrations skipped until it is restored",
		"database", latched.Name, "path", latched.Path, "detail", latched.Detail,
		"newestBackup", latched.NewestBackup, "restore", latched.RestoreCommand, "guidance", latched.Error())
	return true
}

// isSQLiteCorruption reports whether err carries SQLITE_CORRUPT or
// SQLITE_NOTADB (any extended code), the two result codes that mean the file
// itself is damaged rather than busy, locked or out of space.
func isSQLiteCorruption(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}
	switch se.Code() & 0xff {
	case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB:
		return true
	}
	return false
}

// newestLocalBackup returns the newest restorable local backup — a published
// Backup Set under <dataDir>/backups or a pre-migration session snapshot in
// either snapshot location — and the offline `beamfall restore` command for it. Both restore
// paths keep the replaced (damaged) data beside the restored copy. Empty
// strings mean no local backup was found.
func newestLocalBackup(dataDir string) (string, string) {
	if dataDir == "" {
		return "", ""
	}
	root := filepath.Join(dataDir, "backups")
	var newestPath, newestCmd string
	var newestAt time.Time
	if entries, err := os.ReadDir(root); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || !publishedBackupSetName(entry.Name()) {
				continue
			}
			at, err := time.Parse("20060102T150405.000000000Z", strings.TrimPrefix(entry.Name(), "beamfall-"))
			if err != nil || !at.After(newestAt) {
				continue
			}
			setDir := filepath.Join(root, entry.Name())
			manifest := filepath.Join(setDir, backupEnvelopeBasename)
			cmd := "beamfall restore --data-dir " + dataDir + " --manifest " + manifest + " --key <backup key>"
			if _, err := os.Stat(manifest); err != nil { // #nosec G703 -- fixed set file under the operator's data directory
				manifest = filepath.Join(setDir, backupManifestBasename)
				if _, err := os.Stat(manifest); err != nil { // #nosec G703 -- fixed manifest under the operator's data directory
					continue
				}
				cmd = "beamfall restore --data-dir " + dataDir + " --manifest " + manifest
			}
			newestAt, newestPath, newestCmd = at, manifest, cmd
		}
	}
	if sessions, err := allMigrationSnapshots(dataDir); err == nil && len(sessions) > 0 {
		latest := sessions[len(sessions)-1]
		if latest.createdAt.After(newestAt) {
			manifest := filepath.Join(latest.path, backupManifestBasename)
			newestPath = manifest
			newestCmd = "beamfall restore --data-dir " + dataDir + " --rollback-manifest " + manifest
		}
	}
	return newestPath, newestCmd
}

var registeredSQLiteDriver = sync.OnceValue(func() driver.Driver {
	db, err := sql.Open("sqlite", "")
	if err != nil {
		panic(err) // the driver is registered by this package's import
	}
	drv := db.Driver()
	_ = db.Close()
	return drv
})

// openMonitoredSQLite opens dsn through a connector that reports corruption
// errors to health and, for a writer handle, refuses every statement once
// corruption is latched.
func openMonitoredSQLite(dsn, name, path string, writer bool, health *sqliteHealth) *sql.DB {
	return sql.OpenDB(&monitoredConnector{dsn: dsn, name: name, path: path, writer: writer, health: health})
}

type monitoredConnector struct {
	dsn, name, path string
	writer          bool
	health          *sqliteHealth
}

func (c *monitoredConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := registeredSQLiteDriver().Open(c.dsn)
	if err != nil {
		return nil, c.observe(err)
	}
	return &monitoredConn{Conn: conn, c: c, stmts: newStmtCache(stmtCacheSize)}, nil
}

func (c *monitoredConnector) Driver() driver.Driver { return registeredSQLiteDriver() }

func (c *monitoredConnector) observe(err error) error {
	if err == nil || errors.Is(err, io.EOF) {
		return err
	}
	return c.health.observe(c.name, c.path, err)
}

// refuse returns the latched corruption for writer handles.
func (c *monitoredConnector) refuse() error {
	if !c.writer {
		return nil
	}
	if e := c.health.corruption(); e != nil {
		return e
	}
	return nil
}

type monitoredConn struct {
	driver.Conn
	c     *monitoredConnector
	stmts *stmtCache
}

func (m *monitoredConn) Close() error {
	// Closing the connection finalizes every statement, including those of rows
	// still open, so closeAll afterwards only frees each statement's SQL buffer.
	if err := m.Conn.Close(); err != nil {
		return err
	}
	m.stmts.closeAll()
	return nil
}

func (m *monitoredConn) Prepare(query string) (driver.Stmt, error) {
	return m.PrepareContext(context.Background(), query)
}

func (m *monitoredConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := m.c.refuse(); err != nil {
		return nil, err
	}
	stmt, err := m.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
	if err != nil {
		return nil, m.c.observe(err)
	}
	return &monitoredStmt{Stmt: stmt, c: m.c}, nil
}

func (m *monitoredConn) Begin() (driver.Tx, error) {
	return m.BeginTx(context.Background(), driver.TxOptions{})
}

func (m *monitoredConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if err := m.c.refuse(); err != nil {
		return nil, err
	}
	tx, err := m.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, m.c.observe(err)
	}
	return &monitoredTx{Tx: tx, c: m.c}, nil
}

func (m *monitoredConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := m.c.refuse(); err != nil {
		return nil, err
	}
	stmt, err := m.stmts.acquire(ctx, m.Conn, query)
	if err != nil {
		return nil, m.c.observe(err)
	}
	if stmt == nil {
		res, err := m.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
		return res, m.c.observe(err)
	}
	res, err := stmt.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
	m.stmts.release(stmt, err)
	return res, m.c.observe(err)
}

func (m *monitoredConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := m.c.refuse(); err != nil {
		return nil, err
	}
	stmt, err := m.stmts.acquire(ctx, m.Conn, query)
	if err != nil {
		return nil, m.c.observe(err)
	}
	if stmt == nil {
		rows, err := m.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
		if err != nil {
			return nil, m.c.observe(err)
		}
		return &monitoredRows{Rows: rows, c: m.c}, nil
	}
	rows, err := stmt.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
	if err != nil {
		m.stmts.release(stmt, err)
		return nil, m.c.observe(err)
	}
	stmt.busy = true
	return &monitoredRows{Rows: rows, c: m.c, stmts: m.stmts, stmt: stmt}, nil
}

func (m *monitoredConn) Ping(ctx context.Context) error {
	return m.c.observe(m.Conn.(driver.Pinger).Ping(ctx))
}

func (m *monitoredConn) ResetSession(ctx context.Context) error {
	return m.Conn.(driver.SessionResetter).ResetSession(ctx)
}

func (m *monitoredConn) IsValid() bool { return m.Conn.(driver.Validator).IsValid() }

type monitoredTx struct {
	driver.Tx
	c *monitoredConnector
}

func (t *monitoredTx) Commit() error { return t.c.observe(t.Tx.Commit()) }

type monitoredStmt struct {
	driver.Stmt
	c *monitoredConnector
}

func (s *monitoredStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if err := s.c.refuse(); err != nil {
		return nil, err
	}
	res, err := s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
	return res, s.c.observe(err)
}

func (s *monitoredStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if err := s.c.refuse(); err != nil {
		return nil, err
	}
	rows, err := s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
	if err != nil {
		return nil, s.c.observe(err)
	}
	return &monitoredRows{Rows: rows, c: s.c}, nil
}

type monitoredRows struct {
	driver.Rows
	c *monitoredConnector

	// stmt is the kept statement the rows read from, nil when they own theirs.
	stmts *stmtCache
	stmt  *cachedStmt
}

func (r *monitoredRows) Close() error {
	err := r.Rows.Close()
	if r.stmt != nil {
		r.stmts.release(r.stmt, err)
		r.stmt = nil
	}
	return r.c.observe(err)
}

func (r *monitoredRows) Next(dest []driver.Value) error { return r.c.observe(r.Rows.Next(dest)) }

func (r *monitoredRows) ColumnTypeDatabaseTypeName(index int) string {
	return r.Rows.(driver.RowsColumnTypeDatabaseTypeName).ColumnTypeDatabaseTypeName(index)
}

func (r *monitoredRows) ColumnTypeLength(index int) (int64, bool) {
	return r.Rows.(driver.RowsColumnTypeLength).ColumnTypeLength(index)
}

func (r *monitoredRows) ColumnTypeNullable(index int) (bool, bool) {
	return r.Rows.(driver.RowsColumnTypeNullable).ColumnTypeNullable(index)
}

func (r *monitoredRows) ColumnTypePrecisionScale(index int) (int64, int64, bool) {
	return r.Rows.(driver.RowsColumnTypePrecisionScale).ColumnTypePrecisionScale(index)
}

func (r *monitoredRows) ColumnTypeScanType(index int) reflect.Type {
	return r.Rows.(driver.RowsColumnTypeScanType).ColumnTypeScanType(index)
}

// Corruption returns the latched database corruption, or nil while the
// catalog and events databases are healthy (CORE-0483). Once set, writes are
// refused until the operator restores from a backup and restarts.
func (s *Store) Corruption() *DatabaseCorruptedError {
	return s.health.corruption()
}
