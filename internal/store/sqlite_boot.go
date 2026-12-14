package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"

	sqlite "modernc.org/sqlite"
)

func init() {
	// beamfall_seed_hash(seed, media_id) computes the deterministic 32-byte
	// SHA-256 permutation key in SQLite so random source / browse queries
	// sort and page with LIMIT/OFFSET inside SQLite without fetching or
	// sorting the entire catalog in Go memory.
	sqlite.MustRegisterDeterministicScalarFunction("beamfall_seed_hash", 2, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		seed, _ := args[0].(string)
		id, _ := args[1].(string)
		sum := sha256.Sum256([]byte(seed + "\x00" + id))
		return sum[:], nil
	})
}

// openSQLiteWriter returns the single-writer handle for one database file
// (ADR-0011 §1: one write connection, BEGIN IMMEDIATE, WAL).
func openSQLiteWriter(path string) (*sql.DB, error) {
	return openSQLiteWriterWithPragmas(path, nil)
}

func openSQLiteWriterWithPragmas(path string, pragmas []string) (*sql.DB, error) {
	return openSQLiteWriterHandle(path, pragmas, "", nil)
}

// openMonitoredSQLiteWriter opens a store writer whose errors feed health and
// whose statements are refused once corruption is latched (CORE-0483).
func openMonitoredSQLiteWriter(path, name string, health *sqliteHealth) (*sql.DB, error) {
	return openSQLiteWriterHandle(path, nil, name, health)
}

func openSQLiteWriterHandle(path string, pragmas []string, name string, health *sqliteHealth) (*sql.DB, error) {
	pragmas = append([]string{}, pragmas...)
	pragmas = append(pragmas, "foreign_keys(1)", "journal_mode(WAL)", "busy_timeout(10000)")
	dsn := sqliteDSN(path, pragmas, "immediate")
	db, err := openSQLiteDSN(dsn, name, path, true, health)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if _, err := db.Exec(`
		PRAGMA foreign_keys = ON;
		PRAGMA journal_mode = WAL;
		PRAGMA synchronous = FULL;
		PRAGMA wal_autocheckpoint = 1000;
		PRAGMA journal_size_limit = 67108864;
		PRAGMA busy_timeout = 10000;
	`); err != nil {
		_ = db.Close()
		return nil, err
	}
	var journalMode string
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&journalMode); err != nil {
		_ = db.Close()
		return nil, err
	}
	if !strings.EqualFold(journalMode, "wal") {
		_ = db.Close()
		return nil, fmt.Errorf("journal mode %q for %s, want wal", journalMode, path)
	}
	return db, nil
}

// openSQLiteReader returns a read pool so reads do not contend with the writer.
// cache_size and mmap_size are set per-connection on the read pool only (the
// single writer keeps its own semantics, ADR-0011 §1): a negative cache_size is
// a KiB page-cache budget (-65536 ≈ 64 MiB per reader) and mmap_size memory-maps
// the database so hot pages are served without read() syscalls — both are cheap
// read-throughput wins at the ADR-0011 §2 target scale.
func openSQLiteReader(path string) (*sql.DB, error) {
	return openSQLiteReaderWithPragmas(path, nil)
}

func openSQLiteReaderWithPragmas(path string, pragmas []string) (*sql.DB, error) {
	return openSQLiteReaderHandle(path, pragmas, "", nil)
}

// openMonitoredSQLiteReader opens a store read pool whose errors feed health.
func openMonitoredSQLiteReader(path, name string, health *sqliteHealth) (*sql.DB, error) {
	return openSQLiteReaderHandle(path, nil, name, health)
}

func openSQLiteReaderHandle(path string, pragmas []string, name string, health *sqliteHealth) (*sql.DB, error) {
	pragmas = append([]string{}, pragmas...)
	pragmas = append(pragmas, "query_only(1)", "busy_timeout(10000)", "cache_size(-65536)", "mmap_size(268435456)")
	dsn := sqliteDSN(path, pragmas, "")
	db, err := openSQLiteDSN(dsn, name, path, false, health)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	db.SetMaxIdleConns(4)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// openSQLiteDSN opens dsn directly, or through the corruption-monitoring
// connector when health is set.
func openSQLiteDSN(dsn, name, path string, writer bool, health *sqliteHealth) (*sql.DB, error) {
	if health == nil {
		return sql.Open("sqlite", dsn)
	}
	return openMonitoredSQLite(dsn, name, path, writer, health), nil
}

// openSQLite opens a standalone read/write handle for tooling and tests.
func openSQLite(path string) (*sql.DB, error) {
	return openSQLiteWriter(path)
}

func sqliteDSN(path string, pragmas []string, txlock string) string {
	dsn := (&url.URL{Scheme: "file", Path: path}).String()
	var query []string
	for _, pragma := range pragmas {
		query = append(query, "_pragma="+url.QueryEscape(pragma))
	}
	if txlock != "" {
		query = append(query, "_txlock="+url.QueryEscape(txlock))
	}
	if len(query) == 0 {
		return dsn
	}
	return dsn + "?" + strings.Join(query, "&")
}

// DatabaseCorruptedError reports a damaged catalog or events database
// (PANEL-10 / CORE-0483, ADR-0011 reliability). Open returns it when the
// startup quick_check fails, and the store latches it when a statement fails
// with SQLITE_CORRUPT or SQLITE_NOTADB at runtime; from then on writes are
// refused and Ready reports it. It is recoverable by construction (invariant
// #6): the corrupt file is left in place untouched (never auto-deleted, never
// replaced with a fresh empty database — that would silently lose the
// catalog), and the operator restores the newest backup, whose restore keeps
// the replaced files beside it.
type DatabaseCorruptedError struct {
	Name           string // "catalog" | "events"
	Path           string
	Detail         string // first integrity-check failure line or SQLite error
	DataDir        string
	NewestBackup   string // newest local Backup Set or pre-migration manifest; empty when none
	RestoreCommand string // offline restore command for NewestBackup; empty when none
}

func (e *DatabaseCorruptedError) Error() string {
	restore := "no local backup was found under " + filepath.Join(e.DataDir, "backups") +
		"; restore a Backup Set from its destination"
	if e.RestoreCommand != "" {
		restore = "the newest local backup is " + e.NewestBackup + "; stop the server and run `" +
			e.RestoreCommand + "` (the replaced files are kept beside the restored copy)"
	}
	return fmt.Sprintf("%s database at %s is corrupt (%s); Beamfall will not write to it "+
		"and leaves the file in place. To recover, %s. Guided restore flow: "+
		"/console/backups#restore. To salvage rows instead, run `sqlite3 %q .recover` "+
		"on a copy.",
		e.Name, e.Path, e.Detail, restore, e.Path)
}

// checkIntegrity runs PRAGMA quick_check — a fast structural b-tree
// validation, the ADR-0011-audit-recommended boot check (cheaper than the full
// integrity_check and without its false-positive sensitivity to in-flight WAL
// states). A healthy database returns exactly one row, "ok"; anything else is
// treated as corruption and surfaced as a *DatabaseCorruptedError so the caller
// refuses startup with restore guidance rather than failing later mid-query.
// The check is bounded by sqliteQuickCheckTimeout: running out of time is not
// corruption, so boot continues with a warning (runtime detection stays armed).
func (h *sqliteHealth) checkIntegrity(ctx context.Context, db *sql.DB, name, path string) error {
	checkCtx, cancel := context.WithTimeout(ctx, sqliteQuickCheckTimeout)
	defer cancel()
	results, err := quickCheck(checkCtx, db)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if checkCtx.Err() != nil {
			logger := slog.Default()
			if h != nil {
				logger = h.logger
			}
			logger.WarnContext(ctx, "startup quick_check exceeded its time budget; continuing without it",
				"database", name, "path", path, "budget", sqliteQuickCheckTimeout.String())
			return nil
		}
		return h.corruptedError(name, path, err.Error())
	}
	if len(results) == 1 && strings.EqualFold(results[0], "ok") {
		return nil
	}
	detail := "quick_check returned no rows"
	if len(results) > 0 {
		detail = results[0]
	}
	return h.corruptedError(name, path, detail)
}

func quickCheck(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, "PRAGMA quick_check")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var results []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return nil, err
		}
		results = append(results, line)
	}
	return results, rows.Err()
}
