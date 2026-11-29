package store

import "testing"

func TestPlaybackPauseTimeMSFollowsSavedPosition(t *testing.T) {
	ctx := t.Context()
	dir := migratedDataDir(t)
	st, err := Open(ctx, dir, Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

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
	check := func(position int, pausedAtMS int64) {
		t.Helper()
		progress, ok, err := st.PlaybackProgressFor(ctx, "profile-default", "media-alpha")
		if err != nil || !ok || progress.PositionSeconds != position {
			t.Fatalf("PlaybackProgressFor = %+v, %v, %v, want position %d", progress, ok, err, position)
		}
		got, err := st.PlaybackPauseTimeMS(ctx, progress)
		if err != nil || got != pausedAtMS {
			t.Fatalf("PlaybackPauseTimeMS = %d, %v, want %d", got, err, pausedAtMS)
		}
	}

	report(90, 2000, true)
	report(55, 1000, false)
	report(85, 2500, true)
	check(85, 2000)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st, err = Open(ctx, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	check(85, 2000)
	if err := st.rebuildEngagementProjections(ctx); err != nil {
		t.Fatal(err)
	}
	check(85, 2000)

	report(75, 3000, false)
	report(90, 2000, true)
	check(75, 0)
	report(79, 4000, true)
	check(79, 4000)
}
