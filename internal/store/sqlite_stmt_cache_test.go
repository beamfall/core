package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"modernc.org/sqlite"
)

// stmtCacheFixture is a monitored writer on one connection, over a table t of
// ids 1 to 5 whose v is "v<id>".
type stmtCacheFixture struct {
	*testing.T
	db   *sql.DB
	path string
}

func newStmtCacheFixture(t *testing.T) stmtCacheFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stmts.db")
	db, err := openSQLiteWriterHandle(path, nil, "catalog", newSQLiteHealth(t.TempDir(), nil))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f := stmtCacheFixture{T: t, db: db, path: path}
	f.exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT UNIQUE)`)
	for i := 1; i <= 5; i++ {
		f.exec(fmt.Sprintf(`INSERT INTO t VALUES (%d, 'v%d')`, i, i))
	}
	return f
}

func (f stmtCacheFixture) exec(query string, args ...any) {
	f.Helper()
	if _, err := f.db.Exec(query, args...); err != nil {
		f.Fatalf("%s: %v", query, err)
	}
}

func (f stmtCacheFixture) strings(query string, args ...any) []string {
	f.Helper()
	rows, err := f.db.Query(query, args...)
	if err != nil {
		f.Fatalf("%s: %v", query, err)
	}
	return drainStrings(f.T, rows)
}

func drainStrings(t *testing.T, rows *sql.Rows) []string {
	t.Helper()
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// conn returns the pool's one connection.
func (f stmtCacheFixture) conn() *monitoredConn {
	f.Helper()
	c, err := f.db.Conn(context.Background())
	if err != nil {
		f.Fatal(err)
	}
	defer c.Close()
	var m *monitoredConn
	if err := c.Raw(func(dc any) error { m = dc.(*monitoredConn); return nil }); err != nil {
		f.Fatal(err)
	}
	return m
}

// kept returns the statement kept for query, or nil.
func (f stmtCacheFixture) kept(query string) *cachedStmt { return f.conn().stmts.entries[query] }

func (f stmtCacheFixture) stmtBytes() int {
	f.Helper()
	used, _, err := f.conn().Conn.(sqlite.DBStatus).Status(sqlite.DBStatusStmtUsed, false)
	if err != nil {
		f.Fatal(err)
	}
	return used
}

func wantStrings(t *testing.T, got []string, want ...string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestStmtCacheReusesRepeatedSQL(t *testing.T) {
	t.Parallel()
	f := newStmtCacheFixture(t)
	const q = `SELECT v FROM t WHERE id = ?`
	wantStrings(t, f.strings(q, 1), "v1")
	if f.kept(q) != nil {
		t.Fatal("kept a statement on its first run")
	}
	wantStrings(t, f.strings(q, 2), "v2")
	first := f.kept(q)
	if first == nil {
		t.Fatal("did not keep a statement on its second run")
	}
	wantStrings(t, f.strings(q, 3), "v3")
	wantStrings(t, f.strings(q, 99))
	wantStrings(t, f.strings(q, 4), "v4")
	if f.kept(q) != first {
		t.Fatal("prepared the statement again instead of reusing it")
	}

	const upd = `UPDATE t SET v = v || ? WHERE id <= ?`
	for i := 1; i <= 4; i++ {
		res, err := f.db.Exec(upd, "x", i)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := res.RowsAffected(); n != int64(i) {
			t.Fatalf("run %d changed %d rows, want %d", i, n, i)
		}
	}
	if f.kept(upd) == nil {
		t.Fatal("did not keep a repeated write")
	}
	wantStrings(t, f.strings(`SELECT v FROM t ORDER BY id`), "v1xxxx", "v2xxx", "v3xx", "v4x", "v5")
}

func TestStmtCacheSkipsOtherSQL(t *testing.T) {
	t.Parallel()
	f := newStmtCacheFixture(t)
	for _, q := range []string{
		`PRAGMA user_version`,
		`CREATE TABLE IF NOT EXISTS u (id INTEGER)`,
		`EXPLAIN SELECT 1`,
		`SELECT 1;`,
		`SELECT ';'`,
		`-- note` + "\n" + `SELECT 1`,
		`SELECT 1 /*` + strings.Repeat("x", stmtCacheMaxSQL) + `*/`,
		``,
	} {
		for range 3 {
			f.exec(q)
		}
	}
	// A script runs in full every time.
	const script = `INSERT INTO t(v) VALUES ('a'); DELETE FROM t WHERE v = 'a'; UPDATE t SET v = v || 'z' WHERE id = 1`
	for range 3 {
		f.exec(script)
	}
	if n := len(f.conn().stmts.entries); n != 0 {
		t.Fatalf("kept %d statements, want none", n)
	}
	wantStrings(t, f.strings(`SELECT v FROM t WHERE id = 1`), "v1zzz")

	for _, q := range []string{"select 1", "\n\t\tSELECT 2", "WITH a AS (SELECT 1) SELECT * FROM a", "SELECT(3)", "REPLACE INTO t VALUES (9, 'r')"} {
		f.exec(q)
		f.exec(q)
		if f.kept(q) == nil {
			t.Errorf("did not keep %q", q)
		}
	}
}

func TestStmtCacheIsBounded(t *testing.T) {
	t.Parallel()
	f := newStmtCacheFixture(t)
	const hot = `SELECT v FROM t WHERE id = ?`
	f.strings(hot, 1)
	f.strings(hot, 1)
	keep := f.kept(hot)

	// One-off SQL is not kept, however much of it runs.
	for i := range 3 * stmtCacheRecent {
		f.strings(fmt.Sprintf(`SELECT v FROM t WHERE id = %d`, 1000+i))
	}
	if m := f.conn(); len(m.stmts.entries) != 1 || len(m.stmts.recent) != stmtCacheRecent || m.stmts.entries[hot] != keep {
		t.Fatalf("after one-off SQL: %d kept, %d remembered", len(m.stmts.entries), len(m.stmts.recent))
	}

	// Repeated SQL past the limit evicts the least recently used.
	repeated := func(i int) string { return fmt.Sprintf(`SELECT v || %d FROM t WHERE id = ?`, i) }
	var full int
	for i := range 3 * stmtCacheSize {
		f.strings(repeated(i), 1)
		f.strings(repeated(i), 1)
		wantStrings(t, f.strings(hot, 2), "v2")
		if n := len(f.conn().stmts.entries); n > stmtCacheSize {
			t.Fatalf("kept %d statements, limit %d", n, stmtCacheSize)
		}
		if i == stmtCacheSize {
			full = f.stmtBytes()
		}
	}
	if f.kept(hot) != keep {
		t.Fatal("evicted the most recently used statement")
	}
	if f.kept(repeated(0)) != nil || f.kept(repeated(3*stmtCacheSize-1)) == nil {
		t.Fatal("did not evict the least recently used statement")
	}
	if used := f.stmtBytes(); used > full+full/10 {
		t.Fatalf("statement memory grew from %d to %d bytes with a full cache", full, used)
	}
	wantStrings(t, f.strings(repeated(0), 1), "v10")
}

func TestStmtCacheBoundsGeneratedLists(t *testing.T) {
	t.Parallel()
	f := newStmtCacheFixture(t)
	const hot = `SELECT v FROM t WHERE id = ?`
	for i := range 200 {
		n := 3000 + i
		args := make([]any, n)
		for j := range args {
			args[j] = j
		}
		q := `SELECT v FROM t WHERE id IN (?` + strings.Repeat(`,?`, n-1) + `) ORDER BY id`
		for range 2 {
			wantStrings(t, f.strings(q, args...), "v1", "v2", "v3", "v4", "v5")
			f.strings(hot, 1)
		}
		if f.kept(q) == nil || f.kept(hot) == nil {
			t.Fatalf("list %d: statements not kept", i)
		}
		text := 0
		for kept := range f.conn().stmts.entries {
			text += len(kept)
		}
		if c := f.conn().stmts; text != c.text || text > stmtCacheMaxText {
			t.Fatalf("list %d: kept %d bytes of SQL, counted %d, limit %d", i, text, c.text, stmtCacheMaxText)
		}
	}
	if used := f.stmtBytes(); used > 8<<20 {
		t.Fatalf("generated lists hold %d bytes of statement memory", used)
	}
}

func TestStmtCacheLongSQLEvictsSeveralShort(t *testing.T) {
	t.Parallel()
	f := newStmtCacheFixture(t)
	padded := func(i, length int) string {
		q := fmt.Sprintf(`SELECT v || %d FROM t WHERE id = ?`, i)
		return q + strings.Repeat(" ", length-len(q))
	}
	const short, long = stmtCacheMaxText / 100, stmtCacheMaxSQL
	for i := range 100 {
		f.strings(padded(i, short), 1)
		f.strings(padded(i, short), 1)
	}
	if n := len(f.conn().stmts.entries); n != 100 {
		t.Fatalf("kept %d short statements, want 100", n)
	}
	for i := range 3 {
		f.strings(padded(i, long), 1)
		f.strings(padded(i, long), 1)
		if c := f.conn().stmts; c.text > stmtCacheMaxText || f.kept(padded(i, long)) == nil {
			t.Fatalf("long statement %d: kept %d bytes of SQL, limit %d", i, c.text, stmtCacheMaxText)
		}
	}
	if f.kept(padded(0, short)) != nil || f.kept(padded(99, short)) == nil {
		t.Fatal("did not evict the least recently used statements first")
	}
}

func TestStmtCacheLeavesOpenRowsAlone(t *testing.T) {
	t.Parallel()
	f := newStmtCacheFixture(t)
	const q = `SELECT v FROM t WHERE id >= ? ORDER BY id`
	f.strings(q, 1)
	f.strings(q, 1)
	tx, err := f.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	outer, err := tx.Query(q, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer outer.Close()
	var got []string
	for outer.Next() {
		var v string
		if err := outer.Scan(&v); err != nil {
			t.Fatal(err)
		}
		got = append(got, v)
		inner, err := tx.Query(q, 4)
		if err != nil {
			t.Fatal(err)
		}
		wantStrings(t, drainStrings(t, inner), "v4", "v5")
		// Fill the cache: the statement in use must survive.
		if len(got) == 1 {
			for i := range 2 * stmtCacheSize {
				for range 2 {
					var n int
					if err := tx.QueryRow(fmt.Sprintf(`SELECT %d`, i)).Scan(&n); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
	if err := outer.Err(); err != nil {
		t.Fatal(err)
	}
	wantStrings(t, got, "v1", "v2", "v3", "v4", "v5")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if e := f.kept(q); e == nil || e.busy {
		t.Fatalf("statement after its rows closed = %+v, want kept and idle", e)
	}
	wantStrings(t, f.strings(q, 5), "v5")
}

// A cache whose statements all have open rows keeps no more, and evicts none.
func TestStmtCacheFullOfOpenRows(t *testing.T) {
	t.Parallel()
	f := newStmtCacheFixture(t)
	f.conn().stmts.size = 1
	const q = `SELECT v FROM t ORDER BY id`
	f.strings(q)
	tx, err := f.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	outer, err := tx.Query(q)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := tx.Exec(`UPDATE t SET v = v || 'x' WHERE id = ?`, 5); err != nil {
			t.Fatal(err)
		}
	}
	wantStrings(t, drainStrings(t, outer)[:4], "v1", "v2", "v3", "v4")
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if n := len(f.conn().stmts.entries); n != 1 || f.kept(q) == nil {
		t.Fatalf("kept %d statements, want only the one that was in use", n)
	}
}

func TestStmtCacheFollowsSchemaChanges(t *testing.T) {
	t.Parallel()
	f := newStmtCacheFixture(t)
	const all = `SELECT * FROM t WHERE id = 1`
	columns := func() []string {
		t.Helper()
		rows, err := f.db.Query(all)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		cols, err := rows.Columns()
		if err != nil {
			t.Fatal(err)
		}
		if !rows.Next() {
			t.Fatalf("no row: %v", rows.Err())
		}
		return cols
	}
	columns()
	columns()
	if f.kept(all) == nil {
		t.Fatal("statement not kept")
	}
	f.exec(`ALTER TABLE t ADD COLUMN extra TEXT DEFAULT 'e'`)
	wantStrings(t, columns(), "id", "v", "extra")

	// Another connection's change reaches this one too.
	other, err := openSQLite(f.path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := other.Exec(`ALTER TABLE t RENAME COLUMN extra TO renamed`); err != nil {
		t.Fatal(err)
	}
	wantStrings(t, columns(), "id", "v", "renamed")

	// A dropped table fails as it does without reuse, and works once it is back.
	const v = `SELECT v FROM t WHERE id = 1`
	f.strings(v)
	f.strings(v)
	f.exec(`ALTER TABLE t RENAME TO gone`)
	_, errKept := f.db.Query(v)
	_, errFresh := f.db.Query(v + ` `)
	if errKept == nil || errFresh == nil || errKept.Error() != errFresh.Error() {
		t.Fatalf("missing table: kept %v, fresh %v", errKept, errFresh)
	}
	f.exec(`ALTER TABLE gone RENAME TO t`)
	wantStrings(t, f.strings(v), "v1")

	// A temporary table hides the main one, and foreign_keys changes how a
	// write compiles.
	f.exec(`CREATE TEMP TABLE t (id INTEGER, v TEXT)`)
	f.exec(`INSERT INTO temp.t VALUES (1, 'temporary')`)
	wantStrings(t, f.strings(v), "temporary")
	f.exec(`DROP TABLE temp.t`)
	wantStrings(t, f.strings(v), "v1")

	f.exec(`CREATE TABLE child (id INTEGER REFERENCES t(id))`)
	const ins = `INSERT INTO child VALUES (?)`
	f.exec(ins, 1)
	f.exec(ins, 1)
	f.exec(`PRAGMA foreign_keys = OFF`)
	f.exec(ins, 77)
	f.exec(`PRAGMA foreign_keys = ON`)
	if _, err := f.db.Exec(ins, 78); err == nil {
		t.Fatal("kept write ignored foreign_keys = ON")
	}
	f.exec(`VACUUM`)
}

func TestStmtCacheErrorsMatchUncached(t *testing.T) {
	t.Parallel()
	f := newStmtCacheFixture(t)
	const ins = `INSERT INTO t(v) VALUES (?)`
	f.exec(ins, "a")
	f.exec(ins, "b")
	if f.kept(ins) == nil {
		t.Fatal("statement not kept")
	}
	_, errKept := f.db.Exec(ins, "a")
	_, errFresh := f.db.Exec(ins+` `, "a")
	if errKept == nil || errFresh == nil || errKept.Error() != errFresh.Error() {
		t.Fatalf("duplicate: kept %v, fresh %v", errKept, errFresh)
	}
	if f.kept(ins) != nil {
		t.Fatal("kept a statement that failed")
	}
	f.exec(ins, "c")

	// Preparing for keeping reports the same error as running the text.
	const bad = `SELECT nope FROM t`
	_, first := f.db.Query(bad)
	_, second := f.db.Query(bad)
	if first == nil || second == nil || first.Error() != second.Error() {
		t.Fatalf("bad column: first %v, second %v", first, second)
	}
	const missing = `SELECT v FROM t WHERE id = ? AND v = ?`
	_, first = f.db.Query(missing, 1)
	_, second = f.db.Query(missing, 1)
	if first == nil || second == nil || first.Error() != second.Error() {
		t.Fatalf("missing argument: first %v, second %v", first, second)
	}

	// An error while reading rows closes the statement with them.
	const late = `SELECT CASE WHEN id < 3 THEN v ELSE json(v) END FROM t ORDER BY id`
	for range 3 {
		rows, err := f.db.Query(late)
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for rows.Next() {
			n++
		}
		if n != 2 || rows.Err() == nil {
			t.Fatalf("read %d rows, err %v; want 2 rows and an error", n, rows.Err())
		}
		_ = rows.Close()
		if f.kept(late) != nil {
			t.Fatal("kept a statement whose rows failed")
		}
	}
}

func TestStmtCacheCancellation(t *testing.T) {
	f := newStmtCacheFixture(t)
	const q = `SELECT v FROM t WHERE id >= ? ORDER BY id`
	const slow = `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?) SELECT count(*) FROM n`
	for range 2 {
		f.strings(q, 1)
		f.strings(slow, 3)
	}
	if f.kept(q) == nil || f.kept(slow) == nil {
		t.Fatal("statements not kept")
	}
	// Before the run. A Conn keeps database/sql from checking the context first.
	conn := f.conn()
	done, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := conn.QueryContext(done, q, []driver.NamedValue{{Ordinal: 1, Value: int64(1)}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled query = %v", err)
	}
	wantStrings(t, f.strings(q, 4), "v4", "v5")

	// During the run.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	var n int
	if err := f.db.QueryRowContext(ctx, slow, int64(1)<<40).Scan(&n); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("query past its deadline = %v", err)
	}
	wantStrings(t, f.strings(slow, 3), "3")

	// During the run in a transaction, which keeps its connection afterwards.
	for range 2 {
		f.strings(q, 1)
		f.strings(slow, 3)
	}
	conn = f.conn()
	tx, err := f.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	ctx, cancel = context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := tx.QueryRowContext(ctx, slow, int64(1)<<40).Scan(&n); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("query past its deadline in a transaction = %v", err)
	}
	if conn.stmts.entries[slow] != nil {
		t.Fatal("kept a cancelled statement")
	}
	if err := tx.QueryRow(slow, 3).Scan(&n); err != nil || n != 3 {
		t.Fatalf("same SQL after cancellation = %d, %v", n, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Between rows.
	f.strings(q, 1)
	f.strings(q, 1)
	if f.kept(q) == nil {
		t.Fatal("statement not kept")
	}
	ctx, cancel = context.WithCancel(context.Background())
	rows, err := f.db.QueryContext(ctx, q, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Fatal(rows.Err())
	}
	cancel()
	for rows.Next() {
	}
	if err := rows.Err(); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("rows after cancel = %v", err)
	}
	_ = rows.Close()
	wantStrings(t, f.strings(q, 1), "v1", "v2", "v3", "v4", "v5")
}

func TestStmtCacheClosesWithConnection(t *testing.T) {
	t.Parallel()
	f := newStmtCacheFixture(t)
	const q = `SELECT v FROM t WHERE id = ?`
	f.strings(q, 1)
	f.strings(q, 1)
	discarded := f.conn()
	c, err := f.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Raw(func(any) error { return driver.ErrBadConn }); !errors.Is(err, driver.ErrBadConn) {
		t.Fatal(err)
	}
	_ = c.Close()
	if n := len(discarded.stmts.entries); n != 0 {
		t.Fatalf("discarded connection still holds %d statements", n)
	}
	wantStrings(t, f.strings(q, 2), "v2")
	if f.conn() == discarded {
		t.Fatal("pool reused the discarded connection")
	}

	// Rows open when their connection closes stop cleanly.
	raw, err := (&monitoredConnector{dsn: sqliteDSN(f.path, nil, ""), name: "catalog", path: f.path}).Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m := raw.(*monitoredConn)
	args := []driver.NamedValue{{Ordinal: 1, Value: int64(1)}}
	var rows driver.Rows
	for range 3 {
		if rows != nil {
			if err := rows.Close(); err != nil {
				t.Fatal(err)
			}
		}
		if rows, err = m.QueryContext(context.Background(), q, args); err != nil {
			t.Fatal(err)
		}
	}
	if !m.stmts.entries[q].busy {
		t.Fatal("statement with open rows is not marked in use")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := rows.Close(); err != nil {
			t.Fatalf("closing rows after their connection: %v", err)
		}
	}
	if len(m.stmts.entries) != 0 {
		t.Fatal("closed connection still holds statements")
	}
}

// TestStmtCacheReportsCorruption: corruption met by a kept statement latches
// the store's health, and a kept write is refused afterwards.
func TestStmtCacheReportsCorruption(t *testing.T) {
	t.Parallel()
	f := newStmtCacheFixture(t)
	f.exec(`CREATE TABLE big (id INTEGER PRIMARY KEY, v TEXT)`)
	const ins = `INSERT INTO big(v) VALUES (?)`
	for range 400 {
		f.exec(ins, strings.Repeat("x", 64))
	}
	f.exec(`PRAGMA wal_checkpoint(TRUNCATE)`)

	health := newSQLiteHealth(t.TempDir(), nil)
	open := func(health *sqliteHealth, writer bool) *sql.DB {
		db := openMonitoredSQLite(sqliteDSN(f.path, nil, ""), "catalog", f.path, writer, health)
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = db.Close() })
		return db
	}
	reader, writer := open(health, false), open(health, true)
	// The write that meets the damage itself, on a store of its own.
	hitHealth := newSQLiteHealth(t.TempDir(), nil)
	hit := open(hitHealth, true)
	const hitSQL = `UPDATE big SET v = ? WHERE id = ?`
	const q = `SELECT v FROM big WHERE id = ?`
	var v string
	for range 2 {
		if err := reader.QueryRow(q, 1).Scan(&v); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Exec(`UPDATE t SET v = ? WHERE id = 1`, "w"); err != nil {
			t.Fatal(err)
		}
		if _, err := hit.Exec(hitSQL, "w", 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := writer.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}

	// Damage every page after the first four on disk.
	file, err := os.OpenFile(f.path, os.O_RDWR, 0o600) // #nosec G304 -- test temp dir
	if err != nil {
		t.Fatal(err)
	}
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	const keep = 4 * 4096
	if _, err := file.WriteAt([]byte(strings.Repeat("\xff", int(info.Size()-keep))), keep); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	if health.corruption() != nil {
		t.Fatal("latched before any corrupt read")
	}
	if err := reader.QueryRow(q, 390).Scan(&v); !isSQLiteCorruption(err) {
		t.Fatalf("read of damaged page = %v, want SQLITE_CORRUPT", err)
	}
	if health.corruption() == nil {
		t.Fatal("corruption from a kept statement did not latch")
	}
	if _, err := hit.Exec(hitSQL, "w", 390); !isSQLiteCorruption(err) {
		t.Fatalf("write to damaged page = %v, want SQLITE_CORRUPT", err)
	}
	if hitHealth.corruption() == nil {
		t.Fatal("corruption from a kept write did not latch")
	}
	var refused *DatabaseCorruptedError
	if _, err := writer.Exec(`UPDATE t SET v = ? WHERE id = 1`, "w"); !errors.As(err, &refused) {
		t.Fatalf("kept write after corruption = %v, want refusal", err)
	}
}

// TestStmtCacheReportsCorruptionWhilePreparing: corruption met while preparing
// a statement to keep latches health and refuses later writes.
func TestStmtCacheReportsCorruptionWhilePreparing(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "corrupt.db")
	seed, err := sql.Open("sqlite", sqliteDSN(path, nil, ""))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if _, err := seed.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`); err != nil {
		_ = seed.Close()
		t.Fatalf("create: %v", err)
	}
	if err := seed.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// Smash page 1 past the 100-byte header so sqlite_schema fails in prepare.
	smashFrom(t, path, 100)

	cases := []struct {
		name  string
		query string
		run   func(*sql.DB, string) error
	}{
		{
			name:  "exec",
			query: `UPDATE t SET v = ? WHERE id = ?`,
			run: func(db *sql.DB, q string) error {
				_, err := db.Exec(q, "w", 1)
				return err
			},
		},
		{
			name:  "query",
			query: `SELECT v FROM t WHERE id = ?`,
			run: func(db *sql.DB, q string) error {
				rows, err := db.Query(q, 1)
				if err == nil {
					_ = rows.Close()
				}
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			health := newSQLiteHealth(t.TempDir(), nil)
			db := openMonitoredSQLite(sqliteDSN(path, nil, ""), "catalog", path, true, health)
			db.SetMaxOpenConns(1)
			t.Cleanup(func() { _ = db.Close() })

			// Prime the recent filter on the fresh connection so the first run
			// prepares through stmtCache.acquire instead of m.Conn.
			conn, err := db.Conn(context.Background())
			if err != nil {
				t.Fatalf("conn: %v", err)
			}
			var m *monitoredConn
			if err := conn.Raw(func(dc any) error {
				m = dc.(*monitoredConn)
				m.stmts.ranRecently(tc.query)
				return nil
			}); err != nil {
				_ = conn.Close()
				t.Fatalf("raw: %v", err)
			}
			if err := conn.Close(); err != nil {
				t.Fatalf("release conn: %v", err)
			}
			if health.corruption() != nil {
				t.Fatal("latched before prepare")
			}

			if err := tc.run(db, tc.query); !isSQLiteCorruption(err) {
				t.Fatalf("%s prepare on damaged schema = %v, want SQLITE_CORRUPT", tc.name, err)
			}
			if m.stmts.entries[tc.query] != nil {
				t.Fatal("kept a statement whose prepare failed")
			}
			if health.corruption() == nil {
				t.Fatalf("corruption while preparing %s did not latch", tc.name)
			}
			var refused *DatabaseCorruptedError
			if _, err := db.Exec(`UPDATE t SET v = ? WHERE id = 1`, "w"); !errors.As(err, &refused) {
				t.Fatalf("write after prepare corruption = %v, want refusal", err)
			}
		})
	}
}
