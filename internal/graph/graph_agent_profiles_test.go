//go:build !beamfall_appstore && !beamfall_noagent

package graph

import (
	"strings"
	"testing"
)

// TestCappedWriterBoundsProfileMemory: the writer keeps at most its limit and
// fails the write that crosses it, so a profile stops formatting at the cap.
func TestCappedWriterBoundsProfileMemory(t *testing.T) {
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
