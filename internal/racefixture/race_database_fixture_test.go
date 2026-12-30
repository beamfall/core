package racefixture

import (
	"os"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store/storetest"
)

// TestDeliberateDatabaseRace changes a buffer while the SQLite driver reads it.
// The race tiers build SQLite's translated C code without instrumentation
// (script/race-test.sh, CORE-4955); this proves that a race between our code and
// the driver is still reported under those build flags.
func TestDeliberateDatabaseRace(t *testing.T) {
	if os.Getenv("BEAMFALL_PROVE_RACE") != "1" {
		t.Skip("set BEAMFALL_PROVE_RACE=1 (under -race) to prove the detector is live; see make race-prove")
	}

	db := storetest.OpenSQLiteDB(t)
	payload := make([]byte, 64)
	done := make(chan struct{})
	go func() {
		defer close(done)
		payload[0] = 1 // unsynchronized with the driver's read: the deliberate race
	}()
	// Let the write land first. One write keeps it in the detector's short
	// history, and a sleep does not synchronize the goroutines.
	time.Sleep(50 * time.Millisecond)
	var size int
	if err := db.QueryRowContext(t.Context(), "SELECT length(?)", payload).Scan(&size); err != nil {
		t.Error(err)
	}
	<-done
}
