// Package testparallel limits how many tests a SQLite-heavy package runs at once.
//
// A test that opens an encrypted library database must not call t.Parallel.
// Those databases set SQLite's temp_store_directory, which is one value for the
// whole process, so another test's temporary file can appear in the library's
// working directory while it is being sealed and make the seal fail (CORE-5259).
package testparallel

import (
	"flag"
	"strconv"
	"testing"
)

// sqliteWorkers is a measured limit, not a guess at the CPU count. Every SQLite
// connection in a process allocates through one lock in modernc.org/libc, so
// past a few workers tests queue on that lock: on a 12-CPU Mac the store
// package took 76 s with 4 workers, 98 s with 8 and 141 s with 12.
const sqliteWorkers = 4

// LimitSQLite lowers the default -parallel value for packages whose tests each
// open their own stores. Call it from TestMain before m.Run. A -parallel value
// given on the command line always wins, and a smaller default is kept.
func LimitSQLite() {
	if !flag.Parsed() {
		flag.Parse()
	}
	limit(flag.CommandLine, sqliteWorkers)
}

func limit(flags *flag.FlagSet, workers int) {
	const name = "test.parallel"
	explicit := false
	flags.Visit(func(f *flag.Flag) { explicit = explicit || f.Name == name })
	current := flags.Lookup(name)
	if explicit || current == nil {
		return
	}
	if n, err := strconv.Atoi(current.Value.String()); err != nil || n <= workers {
		return
	}
	if err := flags.Set(name, strconv.Itoa(workers)); err != nil {
		panic("testparallel: " + err.Error())
	}
}

// Main is a TestMain body for packages that need only the limit.
func Main(m *testing.M) {
	LimitSQLite()
	m.Run()
}
