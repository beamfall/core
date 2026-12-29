package store

import (
	"testing"
	"time"
)

func TestPlaybackPauseTimesMSFollowSavedPosition(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	dir := migratedDataDir(t)
	st, err := Open(ctx, dir, Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if st != nil {
			_ = st.Close()
		}
	})
	firstReceipt := time.Unix(100, 0)
	now := firstReceipt
	clock := func() time.Time { return now }
	st.now = clock

	report := func(position int, eventTime int64, paused bool) {
		t.Helper()
		if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
			ProfileID: "profile-default", MediaID: "media-alpha",
			PositionSeconds: position, DurationSeconds: 900,
			EventTimeMS: eventTime, Paused: &paused, PlaybackID: "play-1",
		}, false, ResumePolicy{Class: MediaClassAudio, Override: new(true)}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(position int, pausedAtMS, receivedAtMS int64) {
		t.Helper()
		progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", "media-alpha")
		if err != nil || !ok || progress.PositionSeconds != position {
			t.Fatalf("PlaybackProgressFor = %+v, %v, %v, want position %d", progress, ok, err, position)
		}
		pausedAt, receivedAt, err := st.PlaybackPauseTimesMS(ctx, progress)
		if err != nil || pausedAt != pausedAtMS || receivedAt != receivedAtMS {
			t.Fatalf("PlaybackPauseTimesMS = %d, %d, %v, want %d, %d", pausedAt, receivedAt, err, pausedAtMS, receivedAtMS)
		}
	}

	report(90, 2000, true)
	now = now.Add(time.Second)
	report(55, 1000, false)
	now = firstReceipt.Add(-time.Second) // Server clock correction during a paused seek.
	report(85, 2500, true)
	check(85, 2000, firstReceipt.UnixMilli())
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	st.now = clock
	check(85, 2000, firstReceipt.UnixMilli())
	if err := st.rebuildEngagementProjections(ctx); err != nil {
		t.Fatal(err)
	}
	check(85, 2000, firstReceipt.UnixMilli())

	now = firstReceipt.Add(3 * time.Second)
	report(75, 3000, false)
	now = now.Add(time.Second)
	report(90, 2000, true)
	check(75, 0, 0)
	now = now.Add(time.Second)
	report(79, 4000, true)
	check(79, 4000, now.UnixMilli())
}
