package playback

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestCleanPrecomputeCacheRemovesSupersededBytesAndStaleStaging(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	const fp = "fp-clean-precompute"
	mediaID := importProbedMedia(t, st, fp, "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
	})
	cacheRoot := t.TempDir()
	now := time.Now().UTC()
	oldPath := filepath.Join(cacheRoot, "clean-old")
	newPath := filepath.Join(cacheRoot, "clean-new")
	writeCacheFile(t, oldPath, "old segment")
	writeCacheFile(t, newPath, "new segment")
	for _, r := range []struct {
		id, path string
		at       time.Time
	}{{"clean-old", oldPath, now.Add(-3 * time.Hour)}, {"clean-new", newPath, now.Add(-2 * time.Hour)}} {
		if err := st.UpsertPlaybackRendition(ctx, store.PlaybackRendition{
			ID: store.PlaybackRenditionID(r.id), MediaID: mediaID, ContentFingerprint: fp,
			Kind: store.PlaybackRenditionKindHLS, Status: store.PlaybackRenditionReady,
			RungID: "480p", Codec: "h264", Height: 480, Bandwidth: 1_756_000,
			Path: r.path, SizeBytes: 100, CreatedAt: r.at, LastUsedAt: r.at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// One staging directory a dead run abandoned two days ago, one a live run
	// is writing now.
	staging := filepath.Join(cacheRoot, ".precompute-staging")
	stale := filepath.Join(staging, "dead.stage")
	live := filepath.Join(staging, "live.stage")
	writeCacheFile(t, stale, "partial")
	writeCacheFile(t, live, "partial")
	old := now.Add(-48 * time.Hour)
	for _, path := range []string{filepath.Join(stale, "segment.m4s"), stale} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	// A long generation: its staging directory is old, but FFmpeg is still
	// writing a segment inside a rung subdirectory.
	longRun := filepath.Join(staging, "long.stage")
	writeCacheFile(t, filepath.Join(longRun, "720p"), "partial")
	if err := os.Chtimes(longRun, old, old); err != nil {
		t.Fatal(err)
	}

	result, err := CleanPrecomputeCache(ctx, st, cacheRoot, PrecomputeCleanupPolicy{MaxBytes: 1 << 30}, now)
	if err != nil {
		t.Fatalf("CleanPrecomputeCache: %v", err)
	}
	if result.Evicted[store.PlaybackRenditionEvictSuperseded] != 1 || result.BytesFreed != 100 || result.StagingRemoved != 1 {
		t.Fatalf("result = %+v, want one superseded, 100 bytes, one staging dir", result)
	}
	if _, err := os.Stat(oldPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("superseded bytes stat err = %v, want removed", err)
	}
	for _, kept := range []string{newPath, live, longRun} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("%s stat err = %v, want kept", kept, err)
		}
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale staging stat err = %v, want removed", err)
	}
}

func TestPrecomputeEvictJobHandlerCleanUsesAdaptiveBudgetAndRecordsStats(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	const fp = "fp-clean-budget"
	mediaID := importProbedMedia(t, st, fp, "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
	})
	cacheRoot := t.TempDir()
	now := time.Now().UTC()
	for i, rung := range []struct {
		id     string
		height int
	}{{"budget-480p", 480}, {"budget-720p", 720}} {
		path := filepath.Join(cacheRoot, rung.id)
		writeCacheFile(t, path, "segment")
		at := now.Add(-time.Duration(3-i) * time.Hour)
		if err := st.UpsertPlaybackRendition(ctx, store.PlaybackRendition{
			ID: store.PlaybackRenditionID(rung.id), MediaID: mediaID, ContentFingerprint: fp,
			Kind: store.PlaybackRenditionKindHLS, Status: store.PlaybackRenditionReady,
			RungID: rung.id[len("budget-"):], Codec: "h264", Height: rung.height, Bandwidth: 1_756_000,
			Path: path, SizeBytes: 100, CreatedAt: at, LastUsedAt: at,
		}); err != nil {
			t.Fatal(err)
		}
	}
	stats := NewPrecomputeCacheStats()
	handler := PrecomputeEvictJobHandler{
		Store: st,
		Now:   func() time.Time { return now },
		// Disk pressure shrank the budget below the configured 1 GiB.
		Budget: func(context.Context) int64 { return 150 },
		Stats:  stats,
	}
	result, err := handler.Clean(ctx, cacheRoot, 1<<30)
	if err != nil {
		t.Fatalf("Clean: %v", err)
	}
	if result.Evicted[store.PlaybackRenditionEvictBudget] != 1 {
		t.Fatalf("result = %+v, want one budget eviction", result)
	}
	if _, err := os.Stat(filepath.Join(cacheRoot, "budget-480p")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("least recently used rung stat err = %v, want removed", err)
	}
	snap := stats.Snapshot()
	if snap.Sweeps != 1 || snap.TotalBytesFreed != 100 || snap.LastSweep.Evicted[store.PlaybackRenditionEvictBudget] != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
}

func TestEffectivePrecomputeBudget(t *testing.T) {
	const gib = int64(1 << 30)
	cases := []struct {
		name        string
		configured  int64
		explicit    bool
		free, ready int64
		diskKnown   bool
		want        int64
	}{
		{"unknown disk keeps cap", 20 * gib, false, 0, 0, false, 20 * gib},
		{"roomy disk keeps cap", 20 * gib, false, 500 * gib, 10 * gib, true, 20 * gib},
		{"small disk takes a share", 20 * gib, false, 30 * gib, 10 * gib, true, 10 * gib},
		{"explicit cap ignores share", 20 * gib, true, 30 * gib, 10 * gib, true, 20 * gib},
		{"pressure shrinks below ready", 20 * gib, true, 2 * gib, 10 * gib, true, 7 * gib},
		{"pressure past the cache empties it", 20 * gib, false, 1 * gib, 2 * gib, true, 0},
		{"disabled stays disabled", 0, true, 500 * gib, 0, true, 0},
		{"overflowing free space keeps cap", 20 * gib, false, math.MaxInt64, 10 * gib, true, 20 * gib},
	}
	for _, tc := range cases {
		if got := EffectivePrecomputeBudget(tc.configured, tc.explicit, tc.free, tc.ready, tc.diskKnown); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}

// Shrinking the budget while generations reserve must never admit more than
// the budget in force at admission, and must not race (run with -race).
func TestPrecomputeGovernorSetBudgetConcurrentWithReserve(t *testing.T) {
	g := NewPrecomputeResourceGovernor(1000)
	ready := func() (int64, error) { return 0, nil }
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				r, err := g.Reserve(100, ready)
				if err == nil {
					if reserved := g.reservedBytes(); reserved > 1000 {
						t.Errorf("reserved %d over the largest budget", reserved)
					}
					r.Release()
				} else if !errors.Is(err, ErrPrecomputeAdmission) {
					t.Errorf("Reserve: %v", err)
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 200; j++ {
			g.SetBudget(int64(100 * (j % 11)))
		}
	}()
	wg.Wait()
	g.SetBudget(0)
	if _, err := g.Reserve(1, ready); !errors.Is(err, ErrPrecomputeAdmission) {
		t.Fatalf("Reserve at zero budget err = %v, want admission refusal", err)
	}
	if g.Budget() != 0 {
		t.Fatalf("Budget = %d, want 0", g.Budget())
	}
}

func TestPrecomputeCacheStatsCountsLookups(t *testing.T) {
	var nilStats *PrecomputeCacheStats
	nilStats.RecordLookup(true) // must not panic
	stats := NewPrecomputeCacheStats()
	stats.RecordLookup(true)
	stats.RecordLookup(false)
	stats.RecordLookup(true)
	if snap := stats.Snapshot(); snap.Hits != 2 || snap.Misses != 1 {
		t.Fatalf("snapshot = %+v, want 2 hits 1 miss", snap)
	}
}

// A staging directory that is a symlink is refused, so cleanup never walks
// into a directory outside the cache.
func TestRemoveStaleStagingRefusesSymlinkedStaging(t *testing.T) {
	cacheRoot := t.TempDir()
	outside := t.TempDir()
	victim := filepath.Join(outside, "user-media")
	writeCacheFile(t, victim, "keep me")
	old := time.Now().Add(-48 * time.Hour)
	for _, path := range []string{filepath.Join(victim, "segment.m4s"), victim} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(cacheRoot, ".precompute-staging")); err != nil {
		t.Fatal(err)
	}
	removed, err := removeStaleStaging(cacheRoot, time.Now().Add(-24*time.Hour))
	if err == nil || removed != 0 {
		t.Fatalf("removed = %d, err = %v; want refusal", removed, err)
	}
	if _, err := os.Stat(filepath.Join(victim, "segment.m4s")); err != nil {
		t.Fatalf("outside file stat err = %v, want kept", err)
	}
}

// The drop-watched job removes a watched Media's rendition and its bytes,
// keeps it while the Media is still in progress, and is idempotent.
func TestPrecomputeDropWatchedJobDropsOnlyWatchedMedia(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	const fp = "fp-drop-watched"
	mediaID := importProbedMedia(t, st, fp, "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
	})
	cacheRoot := t.TempDir()
	now := time.Now().UTC()
	path := filepath.Join(cacheRoot, "drop-480p")
	writeCacheFile(t, path, "segment")
	at := now.Add(-time.Hour)
	if err := st.UpsertPlaybackRendition(ctx, store.PlaybackRendition{
		ID: "drop-480p", MediaID: mediaID, ContentFingerprint: fp,
		Kind: store.PlaybackRenditionKindHLS, Status: store.PlaybackRenditionReady,
		RungID: "480p", Codec: "h264", Height: 480, Bandwidth: 1_756_000,
		Path: path, SizeBytes: 100, CreatedAt: at, LastUsedAt: at,
	}); err != nil {
		t.Fatal(err)
	}
	video := store.ResumePolicy{Class: store.MediaClassVideo}
	progress := store.PlaybackProgress{ProfileID: "profile-default", MediaID: mediaID, PositionSeconds: 600, DurationSeconds: 3600}
	if err := st.UpsertPlaybackProgress(ctx, progress, false, video); err != nil {
		t.Fatal(err)
	}
	job, err := RequestPrecomputeDropWatched(ctx, st, cacheRoot, mediaID, now)
	if err != nil {
		t.Fatal(err)
	}
	if !job.RunAfter.After(now) {
		t.Fatalf("RunAfter = %v, want after %v so the finishing play winds down", job.RunAfter, now)
	}
	stats := NewPrecomputeCacheStats()
	handler := PrecomputeEvictJobHandler{Store: st, Now: func() time.Time { return now }, Stats: stats}
	if err := handler.HandleDropWatched(ctx, job); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("in-progress rendition stat err = %v, want kept", err)
	}
	progress.PositionSeconds, progress.Watched = 3600, true
	if err := st.UpsertPlaybackProgress(ctx, progress, true, video); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := handler.HandleDropWatched(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("watched rendition stat err = %v, want removed", err)
	}
	if snap := stats.Snapshot(); snap.WatchedDropped != 1 || snap.TotalBytesFreed != 100 || snap.Sweeps != 0 {
		t.Fatalf("snapshot = %+v, want one watched drop of 100 bytes", snap)
	}
}

// TestCleanPrecomputeCacheRemovesUntrackedPublishedBytes pins CORE-4033: a
// purge cascades the rendition rows away, so the hourly pass removes
// published directories no ready row references once they are older than the
// in-use grace, and keeps referenced ones and ones still being published.
func TestCleanPrecomputeCacheRemovesUntrackedPublishedBytes(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	const fp = "fp-untracked-published"
	mediaID := importProbedMedia(t, st, fp, "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
	})
	cacheRoot := t.TempDir()
	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)
	published := filepath.Join(cacheRoot, ".precompute-published")
	tracked := filepath.Join(published, "6d65646961", "tracked")
	purged := filepath.Join(published, "707572676564", "gone")
	fresh := filepath.Join(published, "6d65646961", "just-renamed")
	for _, dir := range []string{tracked, purged, fresh} {
		writeCacheFile(t, dir, "segment")
	}
	for _, path := range []string{tracked, filepath.Join(tracked, "segment.m4s"), purged, filepath.Join(purged, "segment.m4s")} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertPlaybackRendition(ctx, store.PlaybackRendition{
		ID: "untracked-kept", MediaID: mediaID, ContentFingerprint: fp,
		Kind: store.PlaybackRenditionKindHLS, Status: store.PlaybackRenditionReady,
		RungID: "480p", Codec: "h264", Height: 480, Bandwidth: 1_756_000,
		Path: tracked, SizeBytes: 100, CreatedAt: now, LastUsedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	// While an Encrypted Library is sealed its rows are unreadable, so the
	// pass removes nothing.
	if err := st.SetLibraryBacking(ctx, "library-local", false, true); err != nil {
		t.Fatalf("SetLibraryBacking encrypted: %v", err)
	}
	result, err := CleanPrecomputeCache(ctx, st, cacheRoot, PrecomputeCleanupPolicy{MaxBytes: 1 << 30}, now)
	if err != nil {
		t.Fatalf("CleanPrecomputeCache sealed: %v", err)
	}
	if result.UntrackedRemoved != 0 {
		t.Fatalf("sealed: removed %d untracked dirs, want 0", result.UntrackedRemoved)
	}
	if _, err := os.Stat(purged); err != nil {
		t.Fatalf("sealed: purged dir stat err = %v, want kept", err)
	}

	if err := st.SetLibraryBacking(ctx, "library-local", false, false); err != nil {
		t.Fatalf("SetLibraryBacking plain: %v", err)
	}
	result, err = CleanPrecomputeCache(ctx, st, cacheRoot, PrecomputeCleanupPolicy{MaxBytes: 1 << 30}, now)
	if err != nil {
		t.Fatalf("CleanPrecomputeCache: %v", err)
	}
	if result.UntrackedRemoved != 1 {
		t.Fatalf("removed %d untracked dirs, want 1", result.UntrackedRemoved)
	}
	if _, err := os.Stat(filepath.Dir(purged)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("purged media dir stat err = %v, want removed", err)
	}
	for _, kept := range []string{tracked, fresh} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("%s stat err = %v, want kept", kept, err)
		}
	}
}

// Two Libraries of unequal budget share the global budget (CORE-3526): each
// is held to its own cap, a Library at its cap leaves the other's room alone,
// a zero budget refuses everything, and the global budget stays the ceiling.
func TestPrecomputeGovernorReserveForLibraryHoldsEachLibraryToItsBudget(t *testing.T) {
	g := NewPrecomputeResourceGovernor(1000)
	global := func() (int64, error) { return 0, nil }
	ready := func(n int64) func() (int64, error) { return func() (int64, error) { return n, nil } }
	small, large, off := int64(100), int64(700), int64(0)

	a1, err := g.ReserveForLibrary("small", &small, 100, global, ready(0))
	if err != nil {
		t.Fatalf("small first reserve: %v", err)
	}
	if _, err := g.ReserveForLibrary("small", &small, 1, global, ready(0)); !errors.Is(err, ErrPrecomputeAdmission) {
		t.Fatalf("small over its budget = %v, want admission refusal", err)
	}
	if _, err := g.ReserveForLibrary("small", &small, 60, global, ready(50)); !errors.Is(err, ErrPrecomputeAdmission) {
		t.Fatalf("ready bytes not counted against the Library budget: %v", err)
	}
	b1, err := g.ReserveForLibrary("large", &large, 700, global, ready(0))
	if err != nil {
		t.Fatalf("large reserve while small is full: %v", err)
	}
	if _, err := g.ReserveForLibrary("off", &off, 1, global, ready(0)); !errors.Is(err, ErrPrecomputeAdmission) {
		t.Fatalf("zero budget admitted: %v", err)
	}
	// An unset Library inherits the global budget alone: 1000-800 left.
	if _, err := g.ReserveForLibrary("inherit", nil, 300, global, ready(0)); !errors.Is(err, ErrPrecomputeAdmission) {
		t.Fatalf("global ceiling not enforced: %v", err)
	}
	inherit, err := g.ReserveForLibrary("inherit", nil, 200, global, ready(0))
	if err != nil {
		t.Fatalf("inherit within global room: %v", err)
	}
	a1.Release()
	a1.Release()
	if _, err := g.ReserveForLibrary("small", &small, 100, global, ready(0)); err != nil {
		t.Fatalf("small after release: %v", err)
	}
	b1.Release()
	inherit.Release()
}
