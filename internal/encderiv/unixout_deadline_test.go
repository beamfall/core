//go:build linux || darwin

package encderiv

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestAwaitWindowHoldEndsAtTokenDeadline: a segment held past the publication
// window whose window never advances fails the run with ErrExpired at the
// token's TTL, and the held connection is released, instead of pinning the
// connection and its scratch forever.
func TestAwaitWindowHoldEndsAtTokenDeadline(t *testing.T) {
	t.Parallel()
	f, _ := limitedUnixRun(t, -1, func(c *LiveRunConfig) { c.TTL = 2 * time.Second })
	f.send(t, liveInitName, testInitSegment())
	for i := range unixSegmentWindow {
		f.send(t, segmentName(i), testMediaSegment(i))
	}
	f.send(t, livePlaylistName, testPlaylist(unixSegmentWindow-1))
	waitUntil(t, "the window staged", func() bool { return f.staged(t, segmentName(unixSegmentWindow-1)) })
	waitUntil(t, "the last window socket", func() bool {
		_, err := os.Lstat(filepath.Join(f.dir, segmentName(2*unixSegmentWindow-1)))
		return err == nil
	})

	conn, err := net.Dial("unix", filepath.Join(f.dir, segmentName(unixSegmentWindow)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	body := append(mp4Box("moof", []byte("moof-held")), mp4Box("mdat", testPayload(8<<20))...)
	wrote := make(chan error, 1)
	go func() {
		_, err := conn.Write(body)
		wrote <- err
	}()

	if err := f.waitFailed(t); !errors.Is(err, ErrExpired) {
		t.Fatalf("run error = %v, want ErrExpired once the held segment reached the deadline", err)
	}
	select {
	case err := <-wrote:
		if err == nil {
			t.Fatal("the held write completed; want it cut off at the deadline")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the held connection was not released at the deadline")
	}
}
