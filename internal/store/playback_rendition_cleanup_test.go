package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

type seededSource struct {
	media       MediaID
	fingerprint string
}

// seededSources imports n Media into the seeded store, each with a present
// source file carrying a content fingerprint.
func seededSources(t *testing.T, st *Store, n int) []seededSource {
	t.Helper()
	out := make([]seededSource, 0, n)
	for i := 0; i < n; i++ {
		suffix := string(rune('a' + i))
		media, _, err := st.ImportMediaFile(context.Background(), ImportMediaFile{
			LibraryID:          "library-local",
			Path:               "/media/cache-" + suffix + ".mp4",
			Title:              "Cache Item " + suffix,
			Container:          "mp4",
			Codec:              "h264",
			ContentFingerprint: "fp-cache-" + suffix,
		})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, seededSource{media: media.ID, fingerprint: "fp-cache-" + suffix})
	}
	return out
}

func putReadyRendition(t *testing.T, st *Store, id string, src seededSource, created, used time.Time, size int64) {
	t.Helper()
	if err := st.UpsertPlaybackRendition(context.Background(), PlaybackRendition{
		ID:                 PlaybackRenditionID(id),
		MediaID:            src.media,
		ContentFingerprint: src.fingerprint,
		Kind:               PlaybackRenditionKindHLS,
		Status:             PlaybackRenditionReady,
		RungID:             "480p",
		Codec:              "h264",
		Height:             480,
		Bandwidth:          1_756_000,
		Path:               filepath.Join(t.TempDir(), id),
		SizeBytes:          size,
		CreatedAt:          created,
		LastUsedAt:         used,
	}); err != nil {
		t.Fatalf("Upsert %s: %v", id, err)
	}
}

func evictedReasons(evicted []EvictedPlaybackRendition) map[PlaybackRenditionID]PlaybackRenditionEvictReason {
	out := map[PlaybackRenditionID]PlaybackRenditionEvictReason{}
	for _, e := range evicted {
		out[e.ID] = e.Reason
	}
	return out
}

func TestCleanPlaybackRenditionCacheRemovesOrphansSupersededAndIdle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	srcs := seededSources(t, st, 5)
	now := time.Unix(10_000_000, 0).UTC()
	hourAgo := now.Add(-2 * time.Hour)

	// Superseded: an older copy of the same Media, fingerprint and rung.
	putReadyRendition(t, st, "old-copy", srcs[0], hourAgo.Add(-time.Minute), hourAgo, 10)
	putReadyRendition(t, st, "new-copy", srcs[0], hourAgo, hourAgo, 10)
	// Source gone: a fingerprint no present file has.
	putReadyRendition(t, st, "stale-fp", seededSource{media: srcs[1].media, fingerprint: "sha256:changed"}, hourAgo, hourAgo, 10)
	// Media gone: the Media went to the trash.
	putReadyRendition(t, st, "orphan", srcs[3], hourAgo, hourAgo, 10)
	// Idle: published long ago and never served since.
	putReadyRendition(t, st, "idle", seededSource{media: srcs[2].media, fingerprint: srcs[2].fingerprint}, now.Add(-40*24*time.Hour), now.Add(-40*24*time.Hour), 10)
	// In use: served a minute ago, so even a superseded or orphaned row stays.
	putReadyRendition(t, st, "serving-orphan", srcs[4], hourAgo, now.Add(-time.Minute), 10)
	for _, src := range srcs[3:] {
		if err := st.TrashMedia(ctx, src.media, LibraryFilter{AllLibraries: true, Revealed: true}); err != nil {
			t.Fatalf("TrashMedia: %v", err)
		}
	}

	evicted, err := st.CleanPlaybackRenditionCache(ctx, PlaybackRenditionCleanupPolicy{
		MaxBytes:           -1,
		IdleAfter:          30 * 24 * time.Hour,
		SourceMissingGrace: 7 * 24 * time.Hour,
		InUseGrace:         time.Hour,
		Now:                now,
	})
	if err != nil {
		t.Fatalf("CleanPlaybackRenditionCache: %v", err)
	}
	got := evictedReasons(evicted)
	want := map[PlaybackRenditionID]PlaybackRenditionEvictReason{
		"old-copy": PlaybackRenditionEvictSuperseded,
		"stale-fp": PlaybackRenditionEvictSourceGone,
		"orphan":   PlaybackRenditionEvictMediaGone,
		"idle":     PlaybackRenditionEvictIdle,
	}
	if len(got) != len(want) {
		t.Fatalf("evicted = %v, want %v", got, want)
	}
	for id, reason := range want {
		if got[id] != reason {
			t.Fatalf("evicted[%s] = %q, want %q (all: %v)", id, got[id], reason, got)
		}
	}
	// Evicted rows stay as evicted, so the composed sweep does not re-render
	// them; the kept rows stay ready.
	for _, id := range []PlaybackRenditionID{"old-copy", "stale-fp"} {
		r, err := st.PlaybackRendition(ctx, id, LibraryFilter{AllLibraries: true, Revealed: true})
		if err != nil || r.Status != PlaybackRenditionEvicted {
			t.Fatalf("%s after cleanup = %+v, %v; want evicted row", id, r, err)
		}
	}
	r, err := st.PlaybackRendition(ctx, "new-copy", LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil || r.Status != PlaybackRenditionReady {
		t.Fatalf("new-copy after cleanup = %+v, %v; want ready", r, err)
	}
}

func TestCleanPlaybackRenditionCacheKeepsSourceDuringMissingGrace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	src := seededSources(t, st, 1)[0]
	now := time.Now().UTC()
	putReadyRendition(t, st, "offline-share", src, now.Add(-2*time.Hour), now.Add(-2*time.Hour), 10)
	if _, err := st.catalogW.ExecContext(ctx, `UPDATE media_file SET missing_at_ms = ? WHERE media_id = ?`, timeToMillis(now.Add(-time.Hour)), src.media); err != nil {
		t.Fatal(err)
	}
	policy := PlaybackRenditionCleanupPolicy{MaxBytes: -1, SourceMissingGrace: 7 * 24 * time.Hour, InUseGrace: time.Minute, Now: now}
	if evicted, err := st.CleanPlaybackRenditionCache(ctx, policy); err != nil || len(evicted) != 0 {
		t.Fatalf("inside grace: evicted %v, %v; want none", evicted, err)
	}
	policy.Now = now.Add(8 * 24 * time.Hour)
	evicted, err := st.CleanPlaybackRenditionCache(ctx, policy)
	if err != nil || len(evicted) != 1 || evicted[0].Reason != PlaybackRenditionEvictSourceGone {
		t.Fatalf("after grace: evicted %v, %v; want offline-share source-gone", evicted, err)
	}
}

func TestCleanPlaybackRenditionCacheEvictsByValueOverBudget(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	srcs := seededSources(t, st, 3)
	now := time.Now().UTC()
	video := ResumePolicy{Class: MediaClassVideo}
	// srcs[0] in progress (active), srcs[1] watched (spent), srcs[2] untouched
	// (cold). The in-progress one is the least recently used.
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{ProfileID: "profile-default", MediaID: srcs[0].media, PositionSeconds: 600, DurationSeconds: 3600}, false, video); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{ProfileID: "profile-default", MediaID: srcs[1].media, PositionSeconds: 3600, DurationSeconds: 3600, Watched: true}, true, video); err != nil {
		t.Fatal(err)
	}
	putReadyRendition(t, st, "active", srcs[0], now.Add(-5*time.Hour), now.Add(-5*time.Hour), 100)
	putReadyRendition(t, st, "spent", srcs[1], now.Add(-2*time.Hour), now.Add(-2*time.Hour), 100)
	putReadyRendition(t, st, "cold", srcs[2], now.Add(-3*time.Hour), now.Add(-3*time.Hour), 100)

	evicted, err := st.EvictPlaybackRenditionsOverBudget(ctx, 150, now)
	if err != nil {
		t.Fatalf("EvictPlaybackRenditionsOverBudget: %v", err)
	}
	if len(evicted) != 2 || evicted[0].ID != "spent" || evicted[1].ID != "cold" {
		t.Fatalf("evicted = %+v, want spent then cold (in-progress kept despite oldest use)", evicted)
	}
}

func TestCleanPlaybackRenditionCacheRejectsNegativeDurations(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	if _, err := st.CleanPlaybackRenditionCache(context.Background(), PlaybackRenditionCleanupPolicy{IdleAfter: -time.Second, Now: time.Now()}); err == nil {
		t.Fatal("negative IdleAfter accepted")
	}
}

func addTestProfile(t *testing.T, st *Store, id ProfileID) {
	t.Helper()
	if _, err := st.catalogW.Exec("INSERT INTO profile(id, name, kind) VALUES (?, 'Second', 'adult')", id); err != nil {
		t.Fatal(err)
	}
}

// A rendition of watched Media is dropped only once no Profile has it in
// progress, and dropping it again is a no-op.
func TestEvictWatchedPlaybackRenditionsWaitsForEveryProfile(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	addTestProfile(t, st, "profile-second")
	srcs := seededSources(t, st, 2)
	now := time.Now().UTC()
	video := ResumePolicy{Class: MediaClassVideo}
	putReadyRendition(t, st, "watched-480p", srcs[0], now.Add(-time.Hour), now.Add(-time.Minute), 100)
	putReadyRendition(t, st, "other", srcs[1], now.Add(-time.Hour), now.Add(-time.Minute), 100)
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{ProfileID: "profile-default", MediaID: srcs[0].media, PositionSeconds: 3600, DurationSeconds: 3600, Watched: true}, true, video); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{ProfileID: "profile-second", MediaID: srcs[0].media, PositionSeconds: 600, DurationSeconds: 3600}, false, video); err != nil {
		t.Fatal(err)
	}

	evicted, err := st.EvictWatchedPlaybackRenditions(ctx, srcs[0].media, 0, now)
	if err != nil || len(evicted) != 0 {
		t.Fatalf("with a second Profile part way: evicted = %+v, %v; want none", evicted, err)
	}
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{ProfileID: "profile-second", MediaID: srcs[0].media, PositionSeconds: 3600, DurationSeconds: 3600, Watched: true}, true, video); err != nil {
		t.Fatal(err)
	}
	evicted, err = st.EvictWatchedPlaybackRenditions(ctx, srcs[0].media, 0, now)
	if err != nil || len(evicted) != 1 || evicted[0].ID != "watched-480p" || evicted[0].Reason != PlaybackRenditionEvictWatched {
		t.Fatalf("after both watched: evicted = %+v, %v; want watched-480p", evicted, err)
	}
	if again, err := st.EvictWatchedPlaybackRenditions(ctx, srcs[0].media, 0, now); err != nil || len(again) != 0 {
		t.Fatalf("repeat: evicted = %+v, %v; want none", again, err)
	}
	// Unwatched Media is never touched.
	if none, err := st.EvictWatchedPlaybackRenditions(ctx, srcs[1].media, 0, now); err != nil || len(none) != 0 {
		t.Fatalf("unwatched Media: evicted = %+v, %v; want none", none, err)
	}
	r, err := st.PlaybackRendition(ctx, "other", LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil || r.Status != PlaybackRenditionReady {
		t.Fatalf("other = %+v, %v; want ready", r, err)
	}
}

// The hourly pass is the backstop for a missed watched event, and still
// spares a rendition served within the in-use grace.
func TestCleanPlaybackRenditionCacheDropsWatchedOutsideInUseGrace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	srcs := seededSources(t, st, 2)
	now := time.Now().UTC()
	video := ResumePolicy{Class: MediaClassVideo}
	for _, src := range srcs {
		if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{ProfileID: "profile-default", MediaID: src.media, PositionSeconds: 3600, DurationSeconds: 3600, Watched: true}, true, video); err != nil {
			t.Fatal(err)
		}
	}
	putReadyRendition(t, st, "watched-old", srcs[0], now.Add(-3*time.Hour), now.Add(-2*time.Hour), 100)
	putReadyRendition(t, st, "watched-serving", srcs[1], now.Add(-3*time.Hour), now.Add(-time.Minute), 100)
	evicted, err := st.CleanPlaybackRenditionCache(ctx, PlaybackRenditionCleanupPolicy{MaxBytes: -1, InUseGrace: time.Hour, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if len(evicted) != 1 || evicted[0].ID != "watched-old" || evicted[0].Reason != PlaybackRenditionEvictWatched {
		t.Fatalf("evicted = %+v, want watched-old only", evicted)
	}
}

// A rendition being served keeps its bytes even when the budget is zero.
func TestCleanPlaybackRenditionCacheBudgetSparesInUse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	srcs := seededSources(t, st, 2)
	now := time.Now().UTC()
	putReadyRendition(t, st, "serving", srcs[0], now.Add(-3*time.Hour), now.Add(-time.Minute), 100)
	putReadyRendition(t, st, "cold", srcs[1], now.Add(-3*time.Hour), now.Add(-2*time.Hour), 100)
	evicted, err := st.CleanPlaybackRenditionCache(ctx, PlaybackRenditionCleanupPolicy{MaxBytes: 0, InUseGrace: time.Hour, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if len(evicted) != 1 || evicted[0].ID != "cold" {
		t.Fatalf("evicted = %+v, want cold only", evicted)
	}
}
