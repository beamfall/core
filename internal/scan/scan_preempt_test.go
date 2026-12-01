package scan

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestPreemptedScanStopsWalkingSkippedEntries proves a cancelled scan stops
// at the next directory entry even when the walk admits nothing: the count
// pass and a walk over skipped files reached no context check, so a scan
// preempted by playback kept listing the share (CORE-2430).
func TestPreemptedScanStopsWalkingSkippedEntries(t *testing.T) {
	const files = 60
	for _, workers := range []int{1, 4} {
		// Every file is inside the stability window, so each one costs
		// one clock read in the count pass and one in the walk.
		for _, phase := range []struct {
			name     string
			cancelAt int64
		}{{"count pass", 3}, {"walk", files + 3}} {
			t.Run(fmt.Sprintf("workers %d %s", workers, phase.name), func(t *testing.T) {
				root := t.TempDir()
				for i := 0; i < files; i++ {
					writeScanFile(t, root, fmt.Sprintf("d%02d/clip-%02d.mp4", i/6, i), []byte(fmt.Sprintf("clip %d", i)))
				}
				st := storetest.Open(t)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var reads atomic.Int64
				realNow := now
				now = func() time.Time {
					if reads.Add(1) == phase.cancelAt {
						cancel()
					}
					return time.Now()
				}
				t.Cleanup(func() { now = realNow })
				_, err := ScanWithWorkerGovernor(ctx, st, nil, nil, nil, nil, nil, nil, nil, fixedGovernor(workers), Request{LibraryID: "library-local", Root: root})
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("scan error = %v, want context.Canceled", err)
				}
				if got := reads.Load(); got != phase.cancelAt {
					t.Fatalf("scan looked at %d files, want it to stop at file %d, the one that cancelled it", got, phase.cancelAt)
				}
			})
		}
	}
}

// cancellingProber cancels the scan on its cancelAt-th probe and counts the
// probes that still start afterwards.
type cancellingProber struct {
	cancel   context.CancelFunc
	cancelAt int64
	calls    atomic.Int64
}

func (p *cancellingProber) Probe(ctx context.Context, _ string) (ffmpeg.Probe, error) {
	if p.calls.Add(1) == p.cancelAt {
		p.cancel()
	}
	if err := ctx.Err(); err != nil {
		return ffmpeg.Probe{}, err
	}
	return ffmpeg.Probe{DurationSeconds: 60, VideoCodec: "h264", HasVideo: true}, nil
}

// evidenceCountingParser records every parse the contextual preflight asks
// for, so a test can tell whether the plugin was asked to decide.
type evidenceCountingParser struct {
	mu     *sync.Mutex
	parses *int
}

func (p evidenceCountingParser) Parse(string, ParseProbe) (ParsedMedia, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	*p.parses++
	return ParsedMedia{Title: "Grouped Item", Class: "collection"}, true
}

func (p evidenceCountingParser) ParseWithContext(path string, probe ParseProbe, _ ParseContext) (ParsedMedia, bool) {
	// Refuses a file it has no probe evidence for, as an embedded-tag
	// parser does.
	if !probe.HasVideo {
		return ParsedMedia{}, false
	}
	return ParsedMedia{Title: "Grouped Item", Class: "collection"}, true
}

// TestPreemptedScanLeavesFolderPreflightUndecided cancels a scan inside the
// per-folder sibling probes. The preflight must stop there: before
// CORE-2430 it went on to decide the folder on the empty probes the
// cancelled siblings left, and logged a plugin refusal for it.
func TestPreemptedScanLeavesFolderPreflightUndecided(t *testing.T) {
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("workers %d", workers), func(t *testing.T) {
			root := t.TempDir()
			for i := 0; i < 40; i++ {
				writeScanFile(t, root, fmt.Sprintf("folder/part-%02d.mkv", i), []byte(fmt.Sprintf("part %d", i)))
			}
			st := storetest.Open(t)
			library, err := st.CreateLibrary(context.Background(), "Contextual", false, "contextual", "profile-default")
			if err != nil {
				t.Fatalf("CreateLibrary: %v", err)
			}
			var mu sync.Mutex
			parses := 0
			parsers := map[string]FilenameParser{"contextual": evidenceCountingParser{mu: &mu, parses: &parses}}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			// Each worker fill probes one file first; cancel inside the
			// preflight's sibling probes that follow.
			prober := &cancellingProber{cancel: cancel, cancelAt: int64(workers) + 12}
			_, err = ScanWithWorkerGovernor(ctx, st, prober, nil, parsers, nil, nil, nil, nil, fixedGovernor(workers), Request{LibraryID: library.ID, Root: root})
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("scan error = %v, want context.Canceled", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if parses != 0 {
				t.Fatalf("plugin was asked to parse %d files on probes a cancelled scan never ran", parses)
			}
			if limit := prober.cancelAt + int64(workers); prober.calls.Load() > limit {
				t.Fatalf("%d probes started, want at most %d after cancelling on probe %d", prober.calls.Load(), limit, prober.cancelAt)
			}
		})
	}
}

// contextRecordingArtwork is a local artwork importer that records the
// context state each release ran under.
type contextRecordingArtwork struct {
	mu        sync.Mutex
	released  int
	cancelled int
	refreshed int
	block     time.Duration
}

func (a *contextRecordingArtwork) DeriveImage(context.Context, store.MediaID, string, string) error {
	return nil
}

func (a *contextRecordingArtwork) ImportLocalArtwork(context.Context, store.MediaID, string, string, string) (bool, error) {
	return false, nil
}

func (a *contextRecordingArtwork) ReleaseLocalArtwork(ctx context.Context, _ store.MediaID, _ string, _ time.Time) error {
	if a.block > 0 {
		select {
		case <-time.After(a.block):
		case <-ctx.Done():
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.released++
	if ctx.Err() != nil {
		a.cancelled++
		return ctx.Err()
	}
	return nil
}

func (a *contextRecordingArtwork) RefreshEmbeddedPoster(context.Context, store.MediaID, time.Time) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.refreshed++
	return nil
}

// TestPreemptedScanWritesArtworkReleasesOnLiveContext cancels a scan after
// some Media completed with no sidecar artwork. Their lock releases must
// still be written, on a context the store accepts: before CORE-2430 a
// cancelled scan dropped them, or ran them on the cancelled context and
// logged one failure per Media.
func TestPreemptedScanWritesArtworkReleasesOnLiveContext(t *testing.T) {
	for _, workers := range []int{1, 4} {
		t.Run(fmt.Sprintf("workers %d", workers), func(t *testing.T) {
			root := t.TempDir()
			for i := 0; i < 30; i++ {
				writeScanFile(t, root, fmt.Sprintf("clip-%02d.mp4", i), []byte(fmt.Sprintf("clip %d", i)))
			}
			st := storetest.Open(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			recorder := &contextRecordingArtwork{}
			prober := &cancellingProber{cancel: cancel, cancelAt: 12}
			_, err := ScanWithWorkerGovernor(ctx, st, prober, nil, nil, nil, nil, nil, nil, fixedGovernor(workers), Request{LibraryID: "library-local", Root: root}, recorder)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("scan error = %v, want context.Canceled", err)
			}
			recorder.mu.Lock()
			defer recorder.mu.Unlock()
			if recorder.released == 0 {
				t.Fatal("a cancelled scan wrote none of the artwork releases of the Media it completed")
			}
			if recorder.cancelled != 0 {
				t.Fatalf("%d of %d artwork releases ran on a cancelled context", recorder.cancelled, recorder.released)
			}
		})
	}
}

// preemptedWalkState is a walk state whose scan context is already cancelled
// and that holds count pending local artwork releases.
func preemptedWalkState(recorder *contextRecordingArtwork, count int, folderPosters bool) *scanWalkState {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &scanWalkState{
		ctx:           ctx,
		localArtwork:  recorder,
		folderPosters: folderPosters,
		containerArt:  map[store.EntityID]*containerArtChoice{},
		localReleases: map[localArtSlot]bool{},
		localMatched:  map[localArtSlot]bool{},
		startedAt:     time.Now(),
	}
	for i := 0; i < count; i++ {
		s.localReleases[localArtSlot{media: store.MediaID(fmt.Sprintf("media-%03d", i)), slot: "poster"}] = true
	}
	return s
}

// TestPreemptedArtworkFlushIsBounded proves the flush of a stopping scan
// cannot outlast its grace however many releases are pending or however slow
// each one is.
func TestPreemptedArtworkFlushIsBounded(t *testing.T) {
	realGrace := deferredArtworkGrace
	deferredArtworkGrace = 100 * time.Millisecond
	t.Cleanup(func() { deferredArtworkGrace = realGrace })
	recorder := &contextRecordingArtwork{block: time.Minute}
	s := preemptedWalkState(recorder, 200, false)
	start := time.Now()
	s.applyDeferredArtwork()
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("flush took %s, want it bounded by the %s grace", took, deferredArtworkGrace)
	}
	if recorder.released != 1 {
		t.Fatalf("%d releases started, want only the one in flight when the grace ran out", recorder.released)
	}
	if len(s.localReleases) != 0 {
		t.Fatal("pending releases survived the flush")
	}
}

// TestPreemptedArtworkFlushSkipsEmbeddedPosterRefresh keeps a stopping scan
// from decoding media files for embedded posters: that is the disk work
// playback preempted it to stop.
func TestPreemptedArtworkFlushSkipsEmbeddedPosterRefresh(t *testing.T) {
	recorder := &contextRecordingArtwork{}
	preemptedWalkState(recorder, 5, true).applyDeferredArtwork()
	if recorder.refreshed != 0 || recorder.released != 0 {
		t.Fatalf("stopping flush ran %d embedded refreshes and %d releases, want none", recorder.refreshed, recorder.released)
	}
	running := preemptedWalkState(recorder, 5, true)
	running.ctx = context.Background()
	running.applyDeferredArtwork()
	if recorder.refreshed != 5 {
		t.Fatalf("running flush ran %d embedded refreshes, want 5", recorder.refreshed)
	}
}
