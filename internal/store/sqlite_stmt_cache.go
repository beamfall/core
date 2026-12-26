package store

import (
	"context"
	"database/sql/driver"
	"hash/maphash"
	"slices"
	"strings"
)

// Statement reuse (CORE-5033): the driver parses and plans SQL text on every
// call, so each monitored connection keeps the prepared form of the data
// statements it runs repeatedly.
const (
	// stmtCacheSize is how many statements one connection keeps.
	stmtCacheSize = 128
	// stmtCacheMaxSQL is the longest SQL text, in bytes, a connection keeps.
	stmtCacheMaxSQL = 8 << 10
	// stmtCacheMaxText is how much SQL text, in bytes, a connection's kept
	// statements have in total. A prepared statement grows with its text, to
	// about 65 times its size for a long parameter list, so a count alone would
	// let generated lists take tens of megabytes per connection.
	stmtCacheMaxText = 64 << 10
	// stmtCacheRecent is how many SQL texts run once a connection remembers,
	// so that it keeps a statement only from its second recent run.
	stmtCacheRecent = 256
)

// stmtCache holds one connection's reusable statements. database/sql never
// makes two driver calls on a connection at once, closing rows included, so it
// needs no lock.
type stmtCache struct {
	size    int
	entries map[string]*cachedStmt
	text    int // Total length of the kept SQL, in bytes.
	clock   uint64

	seed   maphash.Seed
	recent []uint64 // Hashes of SQL run once, oldest overwritten first.
	next   int
}

type cachedStmt struct {
	driver.Stmt
	query    string
	lastUsed uint64
	// busy is true while rows of the statement are open. They share its
	// cursor, so running or closing it then would break them.
	busy bool
}

func newStmtCache(size int) *stmtCache {
	return &stmtCache{size: size, entries: map[string]*cachedStmt{}, seed: maphash.MakeSeed()}
}

// acquire returns the statement to run query with, or nil when the caller
// should pass the SQL text to conn instead. An error is the one conn gave for
// the SQL.
func (c *stmtCache) acquire(ctx context.Context, conn driver.Conn, query string) (*cachedStmt, error) {
	if e := c.entries[query]; e != nil {
		if e.busy {
			return nil, nil
		}
		c.clock++
		e.lastUsed = c.clock
		return e, nil
	}
	if !reusableSQL(query) || !c.ranRecently(query) || !c.makeRoom(len(query)) {
		return nil, nil
	}
	stmt, err := conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	c.clock++
	e := &cachedStmt{Stmt: stmt, query: query, lastUsed: c.clock}
	c.entries[query] = e
	c.text += len(query)
	return e, nil
}

// release ends one use of e. A statement that failed is closed, so that no
// state of the failure reaches a later caller.
func (c *stmtCache) release(e *cachedStmt, err error) {
	e.busy = false
	if err != nil {
		c.remove(e)
	}
}

func (c *stmtCache) remove(e *cachedStmt) {
	delete(c.entries, e.query)
	c.text -= len(e.query)
	// Closing reports the statement's last failure again; its caller has it.
	_ = e.Close()
}

// makeRoom closes the least recently used idle statements until one more, with
// text bytes of SQL, fits. It reports false when open rows prevent that.
func (c *stmtCache) makeRoom(text int) bool {
	for len(c.entries) >= c.size || c.text+text > stmtCacheMaxText {
		var oldest *cachedStmt
		for _, e := range c.entries {
			if !e.busy && (oldest == nil || e.lastUsed < oldest.lastUsed) {
				oldest = e
			}
		}
		if oldest == nil {
			return false
		}
		c.remove(oldest)
	}
	return true
}

// ranRecently reports whether query is among the SQL texts remembered from an
// earlier run, and remembers it.
func (c *stmtCache) ranRecently(query string) bool {
	h := maphash.String(c.seed, query)
	if slices.Contains(c.recent, h) {
		return true
	}
	if len(c.recent) < stmtCacheRecent {
		c.recent = append(c.recent, h)
		return false
	}
	c.recent[c.next] = h
	c.next = (c.next + 1) % stmtCacheRecent
	return false
}

// closeAll frees the statements of a connection that is already closed. The
// driver finalized them then, and rows still open on one no longer use it.
func (c *stmtCache) closeAll() {
	for _, e := range c.entries {
		c.remove(e)
	}
}

// reusableSQL reports whether query is one data statement of moderate length.
// The driver parses a script again on each run, so keeping one gains nothing.
// Any semicolon counts as a script: one in a comment or string literal only
// costs that statement its reuse.
func reusableSQL(query string) bool {
	if len(query) > stmtCacheMaxSQL || strings.Contains(query, ";") {
		return false
	}
	verb := strings.TrimLeft(query, " \t\r\n")
	if end := strings.IndexAny(verb, " \t\r\n("); end >= 0 {
		verb = verb[:end]
	}
	switch strings.ToUpper(verb) {
	case "SELECT", "INSERT", "UPDATE", "DELETE", "REPLACE", "WITH":
		return true
	}
	return false
}
