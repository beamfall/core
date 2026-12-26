//go:build linux || darwin

package encderiv

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// limitedUnixRun is startUnixRun with a publication limit the test moves
// (CORE-4202), starting at limit.
func limitedUnixRun(t *testing.T, limit int, edit func(*LiveRunConfig)) (*unixRunFixture, *atomic.Int64) {
	t.Helper()
	var at atomic.Int64
	at.Store(int64(limit))
	f := startUnixRun(t, func(c *LiveRunConfig) {
		c.PublishLimit = func() int { return int(at.Load()) }
		if edit != nil {
			edit(c)
		}
	})
	return f, &at
}

// assertUnpublished checks, after the run had time to act, that none of
// names is public.
func (f *unixRunFixture) assertUnpublished(t *testing.T, names ...string) {
	t.Helper()
	time.Sleep(50 * time.Millisecond)
	for _, name := range names {
		if f.published(name) {
			t.Fatalf("%s was published past the publication limit", name)
		}
	}
}

// TestUploadedPublishLimitHoldsConfirmedSegments: confirmed segments past
// the limit stay staged, and raising the limit publishes them in order.
func TestUploadedPublishLimitHoldsConfirmedSegments(t *testing.T) {
	t.Parallel()
	f, limit := limitedUnixRun(t, 1, nil)
	f.send(t, liveInitName, testInitSegment())
	for i := range 4 {
		f.send(t, segmentName(i), testMediaSegment(i))
	}
	f.send(t, livePlaylistName, testPlaylist(3))
	f.waitPublished(t, liveInitName)
	f.waitPublished(t, segmentName(0))
	f.waitPublished(t, segmentName(1))
	// Each segment's connection has its own handler, so seg00003 can be staged
	// before seg00002: wait for both.
	for _, k := range []int{2, 3} {
		waitUntil(t, segmentName(k)+" staged", func() bool { return f.staged(t, segmentName(k)) })
	}
	f.assertUnpublished(t, segmentName(2), segmentName(3))

	limit.Store(2)
	f.run.Publish()
	f.waitPublished(t, segmentName(2))
	f.assertUnpublished(t, segmentName(3))

	limit.Store(math.MaxInt)
	f.run.Publish()
	f.waitPublished(t, segmentName(3))
	f.run.Finish()
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

// TestUploadedPublishLimitFinishKeepsLimit: Finish publishes nothing past
// the limit, and a listed segment the limit holds is not a lost one.
func TestUploadedPublishLimitFinishKeepsLimit(t *testing.T) {
	t.Parallel()
	f, _ := limitedUnixRun(t, 0, nil)
	f.send(t, liveInitName, testInitSegment())
	f.send(t, segmentName(0), testMediaSegment(0))
	f.send(t, segmentName(1), testMediaSegment(1))
	f.send(t, livePlaylistName, testPlaylist(1))
	f.waitPublished(t, segmentName(0))
	waitUntil(t, "seg00001 staged", func() bool { return f.staged(t, segmentName(1)) })
	f.run.Finish()
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v, want a held segment not counted lost", err)
	}
	if f.published(segmentName(1)) {
		t.Fatal("Finish published a segment past the limit")
	}
	if f.staged(t, segmentName(1)) {
		t.Fatal("Finish left the held segment's staged file behind")
	}
}

// TestUploadedBackPressureBindsNoSocketPastWindow: once a window of
// confirmed segments waits unpublished, the next segment is held unread, so
// the encoder blocks writing it and no socket is bound past the window,
// until publication catches up.
func TestUploadedBackPressureBindsNoSocketPastWindow(t *testing.T) {
	t.Parallel()
	f, limit := limitedUnixRun(t, -1, func(c *LiveRunConfig) { c.IdleTimeout = time.Second })
	bound := func(i int) bool {
		_, err := os.Lstat(filepath.Join(f.dir, segmentName(i)))
		return err == nil
	}
	f.send(t, liveInitName, testInitSegment())
	for i := range unixSegmentWindow {
		f.send(t, segmentName(i), testMediaSegment(i))
	}
	f.send(t, livePlaylistName, testPlaylist(unixSegmentWindow-1))
	waitUntil(t, "the window staged", func() bool { return f.staged(t, segmentName(unixSegmentWindow-1)) })
	waitUntil(t, "the last window socket", func() bool { return bound(2*unixSegmentWindow - 1) })

	// The encoder's next segment is larger than any socket buffer, so its
	// write blocks until the output reads it.
	held := unixSegmentWindow
	conn, err := net.Dial("unix", filepath.Join(f.dir, segmentName(held)))
	if err != nil {
		t.Fatal(err)
	}
	body := append(mp4Box("moof", []byte("moof-held")), mp4Box("mdat", testPayload(8<<20))...)
	wrote := make(chan error, 1)
	go func() {
		_, err := conn.Write(body)
		if cerr := conn.Close(); err == nil {
			err = cerr
		}
		wrote <- err
	}()
	// Held across more than the idle timeout: the hold is not a stall.
	select {
	case err := <-wrote:
		t.Fatalf("the encoder's write past the window finished (%v); want it blocked", err)
	case <-f.run.Failed():
		t.Fatalf("the held segment failed the run: %v", f.run.Err())
	case <-time.After(1500 * time.Millisecond):
	}
	if bound(2 * unixSegmentWindow) {
		t.Fatal("a socket was bound past the window while the window was full")
	}
	if f.staged(t, segmentName(held)) {
		t.Fatal("the held segment was read into scratch")
	}
	f.assertUnpublished(t, liveInitName, segmentName(0))

	limit.Store(math.MaxInt)
	f.run.Publish()
	f.waitPublished(t, segmentName(0))
	select {
	case err := <-wrote:
		if err != nil {
			t.Fatalf("held write: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the held write did not resume once publication caught up")
	}
	waitUntil(t, "the window to move", func() bool { return bound(2 * unixSegmentWindow) })
	f.send(t, segmentName(held+1), testMediaSegment(held+1))
	f.waitPublished(t, segmentName(held))
	if err := f.run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

// TestUploadedBackPressureFinishReleasesHeldSegment: an encoder that exits
// while a segment is held does not leave Finish waiting for the limit.
func TestUploadedBackPressureFinishReleasesHeldSegment(t *testing.T) {
	t.Parallel()
	f, _ := limitedUnixRun(t, -1, nil)
	f.send(t, liveInitName, testInitSegment())
	for i := range unixSegmentWindow + 1 {
		f.waitListening(t, i)
		f.send(t, segmentName(i), testMediaSegment(i))
	}
	done := make(chan struct{})
	go func() {
		f.run.Finish()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Finish waited on a held segment")
	}
	if f.published(segmentName(0)) || f.published(liveInitName) {
		t.Fatal("Finish published past the limit")
	}
}

// TestUploadedPublishLimitBudgetRefusalFailsRun: staged segments are charged
// to the run's upload budget, and a refusal fails the run before anything
// held is published.
func TestUploadedPublishLimitBudgetRefusalFailsRun(t *testing.T) {
	t.Parallel()
	f, limit := limitedUnixRun(t, -1, nil)
	sink := f.run.ep.out.sink
	f.send(t, liveInitName, testInitSegment())
	f.send(t, segmentName(0), testMediaSegment(0))
	waitUntil(t, "seg00000 staged", func() bool { return f.staged(t, segmentName(0)) })
	// The staged marker can be visible before the upload is charged, so wait
	// for the charge instead of sampling it once.
	want := int64(len(testInitSegment()) + len(testMediaSegment(0)))
	waitUntil(t, "staged uploads charged", func() bool {
		f.session.uploadMu.Lock()
		defer f.session.uploadMu.Unlock()
		return sink.uploadedBytes > want
	})
	f.session.uploadMu.Lock()
	sink.uploadedBytes = liveRunUploadBytes - 1
	f.session.uploadMu.Unlock()
	f.sendRefused(t, segmentName(1), testMediaSegment(1))
	if err := f.waitFailed(t); !errors.Is(err, errUploadBudget) {
		t.Fatalf("run error = %v, want the upload budget", err)
	}
	limit.Store(math.MaxInt)
	f.run.Publish()
	f.assertUnpublished(t, liveInitName, segmentName(0), segmentName(1))
}

// TestUploadedInitFirstColdLaunchServesValidatedInit mirrors CORE-2638's
// TestInitFirstColdLaunchServesValidatedInit for the Unix socket stage: a
// cold launch's init.mp4 is public no earlier than its first validated
// segment, and a restarted encoder's init replaces the public copy only
// with its own first validated segment.
func TestUploadedInitFirstColdLaunchServesValidatedInit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, testLiveRung), 0o700); err != nil {
		t.Fatal(err)
	}
	session, err := NewPlainLiveSession(dir)
	if err != nil {
		t.Fatal(err)
	}
	unlimited := func() int { return math.MaxInt }
	f := startUnixRun(t, func(c *LiveRunConfig) { c.Session, c.PublishLimit = session, unlimited })

	f.send(t, liveInitName, testInitSegment())
	f.send(t, segmentName(0), testMediaSegment(0))
	waitUntil(t, "seg00000 staged", func() bool { return f.staged(t, segmentName(0)) })
	// seg00000 has arrived, which confirms init.mp4, but no segment is
	// validated yet: nothing is public.
	f.assertUnpublished(t, liveInitName, segmentName(0))
	f.send(t, segmentName(1), testMediaSegment(1))
	f.waitPublished(t, segmentName(0))
	if got := f.content(liveInitName); got != string(testInitSegment()) {
		t.Fatalf("public init = %q, want the run's validated init", got)
	}
	f.send(t, livePlaylistName, testPlaylist(1))
	f.waitPublished(t, segmentName(1))
	f.run.Finish()
	if err := f.run.Err(); err != nil {
		t.Fatalf("cold run error = %v", err)
	}

	// A far-seek restart of the encoder from segment 5 with a new init.
	restartInit := append(mp4Box("ftyp", []byte("iso6\x00\x00\x00\x00iso6")), mp4Box("moov", bytes.Repeat([]byte{7}, 24))...)
	const first = 5
	r := startUnixRun(t, func(c *LiveRunConfig) {
		c.Session, c.PublishLimit, c.StartSegment = session, unlimited, first
	})
	r.send(t, liveInitName, restartInit)
	r.send(t, segmentName(first), testMediaSegment(first))
	waitUntil(t, "the restart's first segment staged", func() bool { return r.staged(t, segmentName(first)) })
	time.Sleep(50 * time.Millisecond)
	if got := r.content(liveInitName); got != string(testInitSegment()) {
		t.Fatalf("public init before the restart's first segment validated = %q, want the cold run's", got)
	}
	r.send(t, segmentName(first+1), testMediaSegment(first+1))
	r.waitPublished(t, segmentName(first))
	if got := r.content(liveInitName); got != string(restartInit) {
		t.Fatalf("public init after the restart's first segment = %q, want the restart's", got)
	}
	if err := r.run.Err(); err != nil {
		t.Fatalf("restart run error = %v", err)
	}
}

// TestHTTPUploadRouteUnpaced: the loopback HTTP upload route, the fallback
// where there is no Unix socket output, ignores the publication limit and
// publishes each upload directly.
func TestHTTPUploadRouteUnpaced(t *testing.T) {
	t.Parallel()
	session := newTestLiveSession(t)
	source := &countingOpener{data: testPayload(1000)}
	run, err := StartLiveRun(LiveRunConfig{
		Session:      session,
		Rung:         testLiveRung,
		Open:         source.open,
		Size:         1000,
		peer:         acceptPeer,
		httpOutput:   true,
		PublishLimit: func() int { return -1 },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(run.Revoke)
	if run.ep.out != nil {
		t.Fatal("the HTTP route started a Unix socket output")
	}
	f := &liveRunFixture{run: run, session: session}
	for _, name := range []string{liveInitName, segmentName(0)} {
		if got := f.put(t, name, testMediaSegment(0), nil); got.status != http.StatusCreated {
			t.Fatalf("%s upload status = %d, want 201", name, got.status)
		}
		if _, err := os.Stat(filepath.Join(session.Dir(), testLiveRung, name)); err != nil {
			t.Fatalf("%s not published directly under a limit of -1: %v", name, err)
		}
	}
	run.Publish() // no Unix output: nothing to do
	if err := run.Err(); err != nil {
		t.Fatalf("run error = %v", err)
	}
}

// segmentNameMatchesFFmpeg guards segmentName against the pattern FFmpeg is
// given.
func TestSegmentNameMatchesUploadPattern(t *testing.T) {
	t.Parallel()
	for _, k := range []int{0, 7, 99999, 123456} {
		if name := segmentName(k); !liveSegmentName.MatchString(name) || name != fmt.Sprintf("seg%05d.m4s", k) {
			t.Fatalf("segmentName(%d) = %q", k, name)
		}
	}
}
