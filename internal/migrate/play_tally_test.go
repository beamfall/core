package migrate

import (
	"math"
	"testing"
	"time"
)

func TestPlayTallyRejectsInvalidCounts(t *testing.T) {
	tally := newPlayTally()
	if err := tally.add("p", "m", time.Time{}, "key", -1); err == nil || len(tally.order) != 0 {
		t.Fatal("negative count changed tally")
	}
	if err := tally.add("p", "m", time.Time{}, "key", math.MaxInt); err != nil {
		t.Fatal(err)
	}
	if err := tally.add("p", "m", time.Now(), "next", 0); err == nil || tally.count[tally.order[0]] != math.MaxInt {
		t.Fatal("legacy play wrapped aggregate total")
	}
}
