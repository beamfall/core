//go:build !beamfall_appstore && !beamfall_noagent

package graph

import (
	"runtime"
	"strings"
	"testing"
)

// TestCappedWriterBoundsProfileMemory: the writer keeps at most its limit and
// fails the write that crosses it, so a profile stops formatting at the cap.
func TestCappedWriterBoundsProfileMemory(t *testing.T) {
	t.Parallel()
	w := &cappedWriter{limit: 10}
	if n, err := w.Write([]byte("12345")); n != 5 || err != nil {
		t.Fatalf("first write = %d, %v", n, err)
	}
	if n, err := w.Write([]byte("6789012")); n != 5 || err != errProfileCapReached {
		t.Fatalf("crossing write = %d, %v", n, err)
	}
	if w.buf.String() != "1234567890" || !w.truncated || w.buf.Cap() > 64 {
		t.Fatalf("buffer = %q (cap %d) truncated=%v", w.buf.String(), w.buf.Cap(), w.truncated)
	}
}

// TestGoroutineProfileStaysWithinCap: a goroutine dump larger than the cap is
// truncated to it and flagged.
func TestGoroutineProfileStaysWithinCap(t *testing.T) {
	t.Parallel()
	release := make(chan struct{})
	defer close(release)
	for range 3000 {
		go func() { <-release }()
	}
	profile := profileText("goroutine")
	if len(profile.Text) > diagnosticsProfileMaxBytes || !profile.Truncated || !strings.HasPrefix(profile.Text, "goroutine ") {
		t.Fatalf("goroutine profile = %d bytes truncated=%v prefix %.40q", len(profile.Text), profile.Truncated, profile.Text)
	}
}

//go:noinline
func churnAllocSite(n int) []byte { return make([]byte, n) }

var churnSink []byte

// TestAllocsProfileLeadsWithTheLargestAllocator: a site that allocates heavily
// but keeps nothing live is the first record of the allocs profile, ahead of
// sites that hold memory, and it survives the size cap (CORE-3262).
func TestAllocsProfileLeadsWithTheLargestAllocator(t *testing.T) {
	old := runtime.MemProfileRate
	runtime.MemProfileRate = 1
	t.Cleanup(func() { runtime.MemProfileRate = old })
	for range 4096 {
		churnSink = churnAllocSite(64 << 10)
	}
	churnSink = nil
	runtime.GC()
	runtime.GC()
	profile := profileText("allocs")
	if !strings.HasPrefix(profile.Text, "heap profile: ") {
		t.Fatalf("allocs profile header = %.60q", profile.Text)
	}
	lines := strings.SplitN(profile.Text, "\n", 8)
	first := strings.Join(lines[1:min(len(lines), 7)], "\n")
	if !strings.Contains(first, "churnAllocSite") {
		t.Fatalf("first allocs record is not the churn site:\n%s", first)
	}
}
