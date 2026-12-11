// Package sessiontest supplies scratch-owning session managers for tests. Their
// scratch capacity probe is faked, so results do not depend on host disk usage.
package sessiontest

import (
	"testing"
	"time"

	"github.com/beamfall/core/internal/playback"
)

func New(t testing.TB, transcoder playback.Transcoder, dataDir string, now func() time.Time) *playback.Sessions {
	t.Helper()
	s, err := playback.NewSessions(transcoder, dataDir, now, playback.WithAmpleScratchSpace())
	if err != nil {
		t.Fatal(err)
	}
	// Admission otherwise keeps max(5 GiB, 10% of the filesystem) free, so
	// every request fails for capacity on a host disk over 90% full. Match the
	// package's own test sessions; budget tests set their own (CORE-4096).
	s.SetScratchBudget(0, 1)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}
