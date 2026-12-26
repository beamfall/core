package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func offlineEvent(profile ProfileID, eventID string, position int, completed bool, playedAt time.Time) OfflineEngagementEvent {
	return OfflineEngagementEvent{
		EventID: eventID,
		Progress: PlaybackProgress{
			ProfileID: profile, MediaID: "media-alpha", DeviceID: "device-phone",
			PositionSeconds: position, DurationSeconds: 1000,
		},
		Completed: completed,
		PlayedAt:  playedAt,
		Policy:    ResumePolicy{Class: MediaClassVideo},
	}
}

func mustProgress(t *testing.T, st *Store, profile ProfileID) PlaybackProgress {
	t.Helper()
	progress, ok, err := st.PlaybackProgressFor(context.Background(), profile, "media-alpha")
	if err != nil || !ok {
		t.Fatalf("progress read: ok=%v err=%v", ok, err)
	}
	return progress
}

func TestOfflineEngagementReplayIsIdempotentPerDeviceEvent(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Hour)
	ev := offlineEvent("profile-default", "evt-1", 0, true, at)
	out, err := st.ApplyOfflineEngagementEvent(ctx, ev)
	if err != nil || out.Duplicate || !out.BecameWatched {
		t.Fatalf("first apply = %+v, %v; want applied and watched", out, err)
	}
	first := mustProgress(t, st, "profile-default")
	if !first.Watched || first.PlayCount != 1 {
		t.Fatalf("after completion: %+v, want watched with one play", first)
	}
	out, err = st.ApplyOfflineEngagementEvent(ctx, ev)
	if err != nil || !out.Duplicate || out.BecameWatched {
		t.Fatalf("replay = %+v, %v; want duplicate", out, err)
	}
	if again := mustProgress(t, st, "profile-default"); again.PlayCount != 1 || !again.Watched || !again.UpdatedAt.Equal(first.UpdatedAt) {
		t.Fatalf("replay changed progress: %+v, want %+v", again, first)
	}
	// The same event ID from another Device is a different event.
	other := ev
	other.Progress.DeviceID = "device-tablet"
	if out, err := st.ApplyOfflineEngagementEvent(ctx, other); err != nil || out.Duplicate {
		t.Fatalf("other device = %+v, %v; want applied", out, err)
	}
}

func TestOfflineEngagementReplayIsProfileScoped(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Hour)
	if _, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-1", 300, false, at)); err != nil {
		t.Fatal(err)
	}
	out, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-managed", "evt-1", 600, false, at))
	if err != nil || out.Duplicate {
		t.Fatalf("second Profile = %+v, %v; want applied", out, err)
	}
	if got := mustProgress(t, st, "profile-default").PositionSeconds; got != 300 {
		t.Fatalf("default position = %d, want 300", got)
	}
	if got := mustProgress(t, st, "profile-managed").PositionSeconds; got != 600 {
		t.Fatalf("managed position = %d, want 600", got)
	}
}

func TestOfflineEngagementOlderPositionNeverOverwritesNewer(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Now()
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID: "profile-default", MediaID: "media-alpha",
		PositionSeconds: 500, DurationSeconds: 1000, EventTimeMS: now.Add(-time.Minute).UnixMilli(),
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-old", 120, false, now.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	if got := mustProgress(t, st, "profile-default").PositionSeconds; got != 500 {
		t.Fatalf("older offline position overwrote newer: %d, want 500", got)
	}
	// A newer offline position wins, and a future device clock is clamped.
	if _, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-new", 700, false, now.Add(24*time.Hour))); err != nil {
		t.Fatal(err)
	}
	progress := mustProgress(t, st, "profile-default")
	if progress.PositionSeconds != 700 {
		t.Fatalf("newer offline position = %d, want 700", progress.PositionSeconds)
	}
	if progress.EventTimeMS > time.Now().UnixMilli() {
		t.Fatalf("future played-at not clamped: event time %d", progress.EventTimeMS)
	}
}

func TestOfflineEngagementCompletionIsStickyAndCountsOnce(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Now()
	// A newer online partial position, then an older offline completion:
	// completion wins whatever its timestamp.
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID: "profile-default", MediaID: "media-alpha",
		PositionSeconds: 200, DurationSeconds: 1000, EventTimeMS: now.Add(-time.Minute).UnixMilli(),
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	out, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-done", 0, true, now.Add(-2*time.Hour)))
	if err != nil || !out.BecameWatched {
		t.Fatalf("older completion = %+v, %v; want watched", out, err)
	}
	progress := mustProgress(t, st, "profile-default")
	if !progress.Watched || progress.PositionSeconds != 0 || progress.PlayCount != 1 {
		t.Fatalf("after older completion: %+v, want watched, position 0, one play", progress)
	}
	// A later partial offline play leaves it watched and uncounted, and keeps
	// where it stopped (CORE-5144).
	out, err = st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-partial", 300, false, now.Add(-time.Second)))
	if err != nil || out.Duplicate || out.BecameWatched {
		t.Fatalf("partial on watched = %+v, %v", out, err)
	}
	if again := mustProgress(t, st, "profile-default"); !again.Watched || again.PlayCount != 1 || again.PositionSeconds != 300 {
		t.Fatalf("unfinished rewatch = %+v, want watched, one play, position 300", again)
	}
	// Crossing the threshold finishes the rewatch without the completed flag.
	out, err = st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-past", 990, false, now.Add(-time.Millisecond)))
	if err != nil || !out.BecameWatched {
		t.Fatalf("finished rewatch = %+v, %v; want a counted play", out, err)
	}
	if again := mustProgress(t, st, "profile-default"); !again.Watched || again.PlayCount != 2 || again.PositionSeconds != 0 {
		t.Fatalf("finished rewatch = %+v, want watched, two plays, position 0", again)
	}
}

// replayOffline applies events in order and returns the progress they leave.
func replayOffline(t *testing.T, st *Store, events ...OfflineEngagementEvent) PlaybackProgress {
	t.Helper()
	for _, ev := range events {
		if _, err := st.ApplyOfflineEngagementEvent(context.Background(), ev); err != nil {
			t.Fatalf("%s: %v", ev.EventID, err)
		}
	}
	return mustProgress(t, st, "profile-default")
}

func assertPlays(t *testing.T, when string, got PlaybackProgress, plays, position int) {
	t.Helper()
	if !got.Watched || got.PlayCount != plays || got.PositionSeconds != position {
		t.Fatalf("%s: watched=%v plays=%d position=%d; want watched, %d plays, position %d",
			when, got.Watched, got.PlayCount, got.PositionSeconds, plays, position)
	}
}

// assertRebuildKeeps replays the engagement log and requires the same row.
func assertRebuildKeeps(t *testing.T, st *Store) {
	t.Helper()
	before := mustProgress(t, st, "profile-default")
	if err := st.rebuildEngagementProjections(context.Background()); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if after := mustProgress(t, st, "profile-default"); after != before {
		t.Fatalf("rebuild changed progress: %+v, want %+v", after, before)
	}
}

// CORE-5144: a title finished twice offline is two plays, with or without a
// report of the rewatch between them, and resending the backlog adds none.
func TestOfflineEngagementCountsEachOfflineFinish(t *testing.T) {
	now := time.Now()
	first := offlineEvent("profile-default", "evt-first", 1000, true, now.Add(-5*time.Hour))
	restart := offlineEvent("profile-default", "evt-restart", 200, false, now.Add(-4*time.Hour))
	second := offlineEvent("profile-default", "evt-second", 1000, true, now.Add(-3*time.Hour))
	for name, backlog := range map[string][]OfflineEngagementEvent{
		"finishes only":  {first, second},
		"with a restart": {first, restart, second},
		// Another Device's older finish can sync after a newer one.
		"newest first": {second, first},
	} {
		t.Run(name, func(t *testing.T) {
			st := openSeeded(t)
			progress := replayOffline(t, st, backlog...)
			assertPlays(t, "replayed", progress, 2, 0)
			if want := second.PlayedAt.UnixMilli(); progress.EventTimeMS != want {
				t.Fatalf("event time = %d, want the later finish %d", progress.EventTimeMS, want)
			}
			for _, ev := range backlog {
				if out, err := st.ApplyOfflineEngagementEvent(t.Context(), ev); err != nil || !out.Duplicate || out.BecameWatched {
					t.Fatalf("resent %s = %+v, %v; want duplicate", ev.EventID, out, err)
				}
			}
			if again := mustProgress(t, st, "profile-default"); again != progress {
				t.Fatalf("resend changed progress: %+v, want %+v", again, progress)
			}
			assertRebuildKeeps(t, st)
		})
	}
}

// Two offline finishes are two plays even when a newer online position is
// stored, and a last-played time never moves back.
func TestOfflineEngagementFinishesOlderThanOnlinePosition(t *testing.T) {
	st := openSeeded(t)
	now := time.Now()
	if err := st.UpsertPlaybackProgress(t.Context(), PlaybackProgress{
		ProfileID: "profile-default", MediaID: "media-alpha", PositionSeconds: 200, DurationSeconds: 1000,
		EventTimeMS: now.Add(-time.Minute).UnixMilli(),
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	progress := replayOffline(t, st,
		offlineEvent("profile-default", "evt-first", 1000, true, now.Add(-3*time.Hour)),
		offlineEvent("profile-default", "evt-second", 1000, true, now.Add(-2*time.Hour)))
	assertPlays(t, "older finishes", progress, 2, 0)
	assertRebuildKeeps(t, st)
}

// A finish the server already knows about is not a second play: one reported
// online, marked by hand, or resent by a Device that came back under a new ID.
func TestOfflineEngagementKnownFinishIsNotCountedAgain(t *testing.T) {
	playedAt := time.Now().Add(-time.Hour)
	finish := offlineEvent("profile-default", "evt-finish", 1000, true, playedAt)
	otherDevice := finish
	otherDevice.Progress.DeviceID = "device-restored"
	for name, known := range map[string]func(*testing.T, *Store){
		"online finish": func(t *testing.T, st *Store) {
			if err := st.UpsertPlaybackProgress(t.Context(), PlaybackProgress{
				ProfileID: "profile-default", MediaID: "media-alpha", PositionSeconds: 1000, DurationSeconds: 1000,
			}, true, ResumePolicy{Class: MediaClassVideo}); err != nil {
				t.Fatal(err)
			}
		},
		"marked watched": func(t *testing.T, st *Store) {
			if _, err := st.SetItemWatched(t.Context(), "profile-default", ItemTarget{MediaID: "media-alpha"}, true, LibraryFilter{AllLibraries: true}); err != nil {
				t.Fatal(err)
			}
		},
		"same play from a restored device": func(t *testing.T, st *Store) { replayOffline(t, st, otherDevice) },
	} {
		t.Run(name, func(t *testing.T) {
			st := openSeeded(t)
			known(t, st)
			// A fast clock can clamp a later finish to exactly the timestamp
			// of the earlier online report. The two plays are still distinct.
			now := mustProgress(t, st, "profile-default").UpdatedAt
			st.now = func() time.Time { return now }
			out, err := st.ApplyOfflineEngagementEvent(t.Context(), finish)
			if err != nil || out.Duplicate || out.BecameWatched {
				t.Fatalf("known finish = %+v, %v; want applied with no play", out, err)
			}
			assertPlays(t, name, mustProgress(t, st, "profile-default"), 1, 0)
			// A later offline finish is a new play.
			later := offlineEvent("profile-default", "evt-later", 1000, true, time.Now().Add(time.Hour))
			assertPlays(t, "later finish", replayOffline(t, st, later), 2, 0)
			assertRebuildKeeps(t, st)
		})
	}
}

// CORE-5144: a rewatch left unfinished offline keeps the title watched and its
// plays, and stores where it stopped when that is the latest position.
func TestOfflineEngagementUnfinishedRewatchKeepsPositionAndCompletion(t *testing.T) {
	st := openSeeded(t)
	now := time.Now()
	finish := offlineEvent("profile-default", "evt-finish", 1000, true, now.Add(-5*time.Hour))
	rewatch := offlineEvent("profile-default", "evt-rewatch", 400, false, now.Add(-3*time.Hour))
	progress := replayOffline(t, st, finish, rewatch)
	assertPlays(t, "unfinished rewatch", progress, 1, 400)
	if progress.EventTimeMS != rewatch.PlayedAt.UnixMilli() {
		t.Fatalf("event time = %d, want the rewatch's %d", progress.EventTimeMS, rewatch.PlayedAt.UnixMilli())
	}
	if again := replayOffline(t, st, finish, rewatch); again != progress {
		t.Fatalf("resend changed progress: %+v, want %+v", again, progress)
	}
	// An older rewatch, and an older finish from another Device, leave the
	// latest position alone; the finish is still a play.
	assertPlays(t, "older rewatch", replayOffline(t, st, offlineEvent("profile-default", "evt-old", 700, false, now.Add(-4*time.Hour))), 1, 400)
	assertPlays(t, "older finish", replayOffline(t, st, offlineEvent("profile-default", "evt-older-finish", 1000, true, now.Add(-6*time.Hour))), 2, 400)
	assertRebuildKeeps(t, st)
	assertPlays(t, "finished rewatch", replayOffline(t, st, offlineEvent("profile-default", "evt-done", 1000, true, now.Add(-time.Hour))), 3, 0)
	assertRebuildKeeps(t, st)
}

// A report can arrive long after the play it describes. A finish reported online
// is known by when it was played, so a separate offline finish between that and
// the report's arrival is a play of its own. A Device clock ahead of the server
// is held to the arrival time.
func TestOfflineEngagementDelayedOnlineFinishKeepsLaterOfflinePlay(t *testing.T) {
	now := time.Now()
	for name, tc := range map[string]struct {
		online, offline time.Time
		plays           int
	}{
		"offline finish after the online play": {now.Add(-2 * time.Hour), now.Add(-time.Hour), 2},
		"offline finish at the online play":    {now.Add(-time.Hour), now.Add(-time.Hour), 1},
		"online clock ahead":                   {now.Add(48 * time.Hour), now.Add(24 * time.Hour), 2},
	} {
		t.Run(name, func(t *testing.T) {
			st := openSeeded(t)
			if err := st.UpsertPlaybackProgress(t.Context(), PlaybackProgress{
				ProfileID: "profile-default", MediaID: "media-alpha", PositionSeconds: 1000, DurationSeconds: 1000,
				EventTimeMS: tc.online.UnixMilli(),
			}, true, ResumePolicy{Class: MediaClassVideo}); err != nil {
				t.Fatal(err)
			}
			// The offline finish syncs after the report arrived.
			st.now = func() time.Time { return now.Add(72 * time.Hour) }
			out, err := st.ApplyOfflineEngagementEvent(t.Context(), offlineEvent("profile-default", "evt-separate", 1000, true, tc.offline))
			if err != nil || out.BecameWatched != (tc.plays == 2) {
				t.Fatalf("offline finish = %+v, %v; want counted %v", out, err, tc.plays == 2)
			}
			assertPlays(t, name, mustProgress(t, st, "profile-default"), tc.plays, 0)
			assertRebuildKeeps(t, st)
		})
	}
}

// A rewatch that sets the position is a native play, so the row no longer says
// it came from an import. One that leaves the position alone keeps the label.
func TestOfflineEngagementRewatchClearsImportLabels(t *testing.T) {
	importedAt := time.Now().Add(-48 * time.Hour)
	for name, ev := range map[string]OfflineEngagementEvent{
		"unfinished": offlineEvent("profile-default", "evt-rewatch", 400, false, time.Now().Add(time.Hour)),
		"finished":   offlineEvent("profile-default", "evt-finish", 1000, true, time.Now().Add(time.Hour)),
	} {
		t.Run(name, func(t *testing.T) {
			st := openSeeded(t)
			if err := st.UpsertPlaybackProgressWithProvenance(t.Context(), PlaybackProgress{
				ProfileID: "profile-default", MediaID: "media-alpha", PositionSeconds: 1000, DurationSeconds: 1000,
			}, true, ResumePolicy{Class: MediaClassVideo}, EngagementProvenance{
				Source: "import", OccurredAt: importedAt, RunID: "run-1", ImporterID: "importer-1", MatchMethod: "path",
			}); err != nil {
				t.Fatal(err)
			}
			if got := mustProgress(t, st, "profile-default"); got.Provenance != "import" || got.ImportRunID != "run-1" {
				t.Fatalf("imported row = %+v, want import labels", got)
			}
			st.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
			// Older than the import's row: a play at most, never the position.
			older := offlineEvent("profile-default", "evt-older", 1000, true, importedAt.Add(time.Hour))
			if got := replayOffline(t, st, older); got.ImportRunID != "run-1" {
				t.Fatalf("older finish = %+v, want import labels kept", got)
			}
			got := replayOffline(t, st, ev)
			if got.Provenance != "" || !got.OccurredAt.IsZero() || got.ImportRunID != "" || got.ImportImporterID != "" || got.ImportMatchMethod != "" {
				t.Fatalf("rewatch = %+v, want no import labels", got)
			}
			assertRebuildKeeps(t, st)
		})
	}
}

// onlineReport stores one timed online report from device.
func onlineReport(t *testing.T, st *Store, device DeviceID, position int, finished bool, at time.Time) {
	t.Helper()
	if err := st.UpsertPlaybackProgress(t.Context(), PlaybackProgress{
		ProfileID: "profile-default", MediaID: "media-alpha", DeviceID: device,
		PositionSeconds: position, DurationSeconds: 1000, EventTimeMS: at.UnixMilli(),
	}, finished, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
}

// Which finishes are one play (CORE-5144): a Device that passed the watched
// threshold and then played out the end finished once, and other Devices, other
// Devices' event IDs and imported history never hide a play.
func TestOfflineEngagementTellsPlaysApart(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	finish := func(id string, at time.Time) OfflineEngagementEvent {
		return offlineEvent("profile-default", id, 1000, true, at)
	}
	tablet := finish("evt-1", ago(3*time.Hour))
	tablet.Progress.DeviceID = "device-tablet"
	phone := offlineEvent("", "", 0, false, now).Progress.DeviceID
	for name, tc := range map[string]struct {
		before func(*testing.T, *Store)
		events []OfflineEngagementEvent
		plays  int
	}{
		"ignored online threshold, end offline": {
			func(t *testing.T, st *Store) {
				onlineReport(t, st, phone, 200, false, ago(time.Minute))
				onlineReport(t, st, phone, 955, false, ago(time.Hour))
				if got := mustProgress(t, st, "profile-default"); got.Watched || got.PlayCount != 0 || got.PositionSeconds != 200 {
					t.Fatalf("stale online finish was not ignored: %+v", got)
				}
			},
			[]OfflineEngagementEvent{finish("evt-1", ago(time.Hour).Add(45*time.Second))}, 1,
		},
		"fast device threshold and end offline": {
			nil,
			[]OfflineEngagementEvent{offlineEvent("profile-default", "evt-1", 955, false, now.Add(2*time.Hour)), finish("evt-2", now.Add(2*time.Hour+45*time.Second))}, 1,
		},
		"fast device separate plays": {
			nil,
			[]OfflineEngagementEvent{finish("evt-1", now.Add(2*time.Hour)), finish("evt-2", now.Add(3*time.Hour))}, 2,
		},
		"threshold online, end offline": {
			func(t *testing.T, st *Store) { onlineReport(t, st, phone, 955, false, ago(time.Hour)) },
			[]OfflineEngagementEvent{finish("evt-1", ago(time.Hour).Add(45*time.Second))}, 1,
		},
		"threshold offline, end offline": {
			nil,
			[]OfflineEngagementEvent{offlineEvent("profile-default", "evt-1", 955, false, ago(time.Hour)), finish("evt-2", ago(time.Hour).Add(45*time.Second))}, 1,
		},
		"lost answer with the clock ahead": {
			func(t *testing.T, st *Store) { onlineReport(t, st, phone, 1000, true, now.Add(30*time.Second)) },
			[]OfflineEngagementEvent{finish("evt-1", now.Add(30*time.Second))}, 1,
		},
		"undated import": {
			func(t *testing.T, st *Store) {
				if err := st.UpsertPlaybackProgressWithProvenance(t.Context(), PlaybackProgress{
					ProfileID: "profile-default", MediaID: "media-alpha", PositionSeconds: 1000, DurationSeconds: 1000,
				}, true, ResumePolicy{Class: MediaClassVideo}, EngagementProvenance{Source: "import"}); err != nil {
					t.Fatal(err)
				}
			},
			[]OfflineEngagementEvent{finish("evt-1", ago(5*time.Hour)), finish("evt-2", ago(3*time.Hour))}, 3,
		},
		"one event ID on two Devices": {
			nil, []OfflineEngagementEvent{finish("evt-1", ago(5*time.Hour)), tablet}, 2,
		},
		"later online finish on another Device": {
			func(t *testing.T, st *Store) { onlineReport(t, st, "device-tv", 1000, true, ago(time.Hour)) },
			[]OfflineEngagementEvent{finish("evt-1", ago(24*time.Hour))}, 2,
		},
	} {
		t.Run(name, func(t *testing.T) {
			st := openSeeded(t)
			if tc.before != nil {
				tc.before(t, st)
			}
			st.now = func() time.Time { return now.Add(time.Hour) }
			assertPlays(t, name, replayOffline(t, st, tc.events...), tc.plays, 0)
			assertRebuildKeeps(t, st)
		})
	}
}

// A finish the server already has does not undo the online rewatch begun since.
func TestOfflineEngagementKnownFinishKeepsOnlineRewatch(t *testing.T) {
	st := openSeeded(t)
	finish := offlineEvent("profile-default", "evt-1", 1000, true, time.Now().Add(-3*time.Hour))
	onlineReport(t, st, finish.Progress.DeviceID, 1000, true, finish.PlayedAt)
	onlineReport(t, st, finish.Progress.DeviceID, 200, false, time.Now().Add(-time.Hour))
	if got := replayOffline(t, st, finish); got.Watched || got.PlayCount != 1 || got.PositionSeconds != 200 {
		t.Fatalf("progress = %+v, want the rewatch kept: unwatched, one play, position 200", got)
	}
	assertRebuildKeeps(t, st)
}

func TestOfflineEngagementKnownThresholdKeepsInterveningResume(t *testing.T) {
	for _, source := range []string{"online", "offline"} {
		t.Run(source, func(t *testing.T) {
			st := openSeeded(t)
			start := time.Now().Add(-time.Hour)
			threshold := offlineEvent("profile-default", "evt-threshold", 955, false, start)
			if source == "online" {
				onlineReport(t, st, threshold.Progress.DeviceID, 955, false, start)
			} else {
				replayOffline(t, st, threshold)
			}
			onlineReport(t, st, "device-tv", 200, false, start.Add(10*time.Second))
			before := mustProgress(t, st, "profile-default")
			if before.Watched || before.PlayCount != 1 || before.PositionSeconds != 200 {
				t.Fatalf("intervening TV resume: %+v", before)
			}
			end := offlineEvent("profile-default", "evt-end", 1000, true, start.Add(45*time.Second))
			if after := replayOffline(t, st, end, end); after != before {
				t.Fatalf("known finish changed TV resume: %+v, want %+v", after, before)
			}
			assertRebuildKeeps(t, st)
		})
	}
}

func TestOfflineEngagementThresholdMarksWatched(t *testing.T) {
	st := openSeeded(t)
	out, err := st.ApplyOfflineEngagementEvent(context.Background(), offlineEvent("profile-default", "evt-1", 960, false, time.Now().Add(-time.Hour)))
	if err != nil || !out.BecameWatched {
		t.Fatalf("past threshold = %+v, %v; want watched", out, err)
	}
	if progress := mustProgress(t, st, "profile-default"); !progress.Watched || progress.PlayCount != 1 {
		t.Fatalf("past threshold: %+v", progress)
	}
}

func TestOfflineEngagementSurvivesProjectionRebuild(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	now := time.Now()
	for _, ev := range []OfflineEngagementEvent{
		offlineEvent("profile-default", "evt-a", 300, false, now.Add(-3*time.Hour)),
		offlineEvent("profile-default", "evt-b", 0, true, now.Add(-2*time.Hour)),
		offlineEvent("profile-default", "evt-c", 100, false, now.Add(-time.Hour)),
	} {
		if _, err := st.ApplyOfflineEngagementEvent(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	before := mustProgress(t, st, "profile-default")
	st.mu.RLock()
	err := st.rebuildEngagementProjections(ctx)
	st.mu.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	after := mustProgress(t, st, "profile-default")
	if after.Watched != before.Watched || after.PlayCount != before.PlayCount || after.PositionSeconds != before.PositionSeconds || after.EventTimeMS != before.EventTimeMS {
		t.Fatalf("rebuild changed progress: before %+v after %+v", before, after)
	}
}

func TestOfflineEngagementRejectsInvalidEvents(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	at := time.Now().Add(-time.Hour)
	for name, ev := range map[string]OfflineEngagementEvent{
		"missing id":      offlineEvent("profile-default", "", 10, false, at),
		"padded id":       offlineEvent("profile-default", " evt ", 10, false, at),
		"missing time":    offlineEvent("profile-default", "evt-1", 10, false, time.Time{}),
		"negative":        offlineEvent("profile-default", "evt-2", -1, false, at),
		"missing profile": offlineEvent("", "evt-3", 10, false, at),
	} {
		_, err := st.ApplyOfflineEngagementEvent(ctx, ev)
		var validation ValidationError
		if !errors.As(err, &validation) {
			t.Fatalf("%s: err = %v, want validation error", name, err)
		}
	}
	// A rejected event is not recorded, so a corrected resend applies.
	if out, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-2", 10, false, at)); err != nil || out.Duplicate {
		t.Fatalf("resend after rejection = %+v, %v", out, err)
	}
}

func TestOfflineEngagementLedgerClearedWithProfileMedia(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	ev := offlineEvent("profile-default", "evt-1", 300, false, time.Now().Add(-time.Hour))
	if _, err := st.ApplyOfflineEngagementEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteProfileFootprint(ctx, "profile-default"); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := st.eventsR.QueryRowContext(ctx, `SELECT COUNT(*) FROM offline_engagement_event`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("ledger rows after Profile erasure = %d, want 0", rows)
	}
}

// A report that carried no event time is timed by when the server received
// it, so an older offline event changes neither its position nor its
// duration (Codex review of CORE-3182).
func TestOfflineEngagementStaleEventKeepsUntimedNewerState(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID: "profile-default", MediaID: "media-alpha",
		PositionSeconds: 600, DurationSeconds: 1200,
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	stale := offlineEvent("profile-default", "evt-stale", 30, false, time.Now().Add(-24*time.Hour))
	stale.Progress.DurationSeconds = 300
	out, err := st.ApplyOfflineEngagementEvent(ctx, stale)
	if err != nil || out.Duplicate {
		t.Fatalf("stale apply = %+v, %v; want applied", out, err)
	}
	if got := mustProgress(t, st, "profile-default"); got.PositionSeconds != 600 || got.DurationSeconds != 1200 {
		t.Fatalf("stale offline event changed state: %+v, want 600 of 1200", got)
	}
	if out, err := st.ApplyOfflineEngagementEvent(ctx, stale); err != nil || !out.Duplicate {
		t.Fatalf("stale resend = %+v, %v; want duplicate", out, err)
	}
}

// A Channel play that left a direct position alone does not time it, so an
// offline direct play between the two still moves it (ADR-0214 B).
func TestOfflineEngagementChannelGrazeDoesNotHideNewerPlay(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	play := PlaybackProgress{ProfileID: "profile-default", MediaID: "media-alpha", PositionSeconds: 100, DurationSeconds: 1200}
	if err := st.UpsertPlaybackProgress(ctx, play, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * time.Millisecond)
	playedAt := time.Now()
	time.Sleep(5 * time.Millisecond)
	play.PositionSeconds, play.ChannelContext = 50, true
	if err := st.UpsertPlaybackProgress(ctx, play, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-between", 300, false, playedAt)); err != nil {
		t.Fatal(err)
	}
	if got := mustProgress(t, st, "profile-default"); got.PositionSeconds != 300 {
		t.Fatalf("position = %d, want 300 from the offline play after the direct one", got.PositionSeconds)
	}
	older := offlineEvent("profile-default", "evt-before", 30, false, playedAt.Add(-time.Hour))
	if _, err := st.ApplyOfflineEngagementEvent(ctx, older); err != nil {
		t.Fatal(err)
	}
	if got := mustProgress(t, st, "profile-default"); got.PositionSeconds != 300 {
		t.Fatalf("position = %d, want 300 kept over an older offline play", got.PositionSeconds)
	}
}

// An import moves updated_at_ms without moving the position, so it must not
// make an offline play that is newer than the position look stale.
func TestOfflineEngagementImportDoesNotHideNewerPlay(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID: "profile-default", MediaID: "media-alpha",
		PositionSeconds: 100, DurationSeconds: 1200,
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	playedAt := time.Now().Add(time.Second)
	// Push the row's updated_at_ms past the play, as a later import does.
	if _, err := st.eventsW.ExecContext(ctx, `UPDATE playback_progress SET updated_at_ms = ? WHERE profile_id = 'profile-default' AND media_id = 'media-alpha'`,
		playedAt.Add(time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	ev := offlineEvent("profile-default", "evt-after-import", 300, false, playedAt)
	if _, err := st.ApplyOfflineEngagementEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if got := mustProgress(t, st, "profile-default"); got.PositionSeconds != 300 {
		t.Fatalf("position = %d, want 300 from the newer offline play", got.PositionSeconds)
	}
}

// A position only an import or merge has dated is undated: a later import
// timestamp must not make an offline play look stale and lose it for good.
func TestOfflineEngagementImportOnlyRowTakesOfflinePlay(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	later := time.Now().Add(2 * time.Hour).UnixMilli()
	if _, err := st.eventsW.ExecContext(ctx, `INSERT INTO playback_progress(profile_id, media_id, position_seconds, duration_seconds, watched, updated_at_ms, play_count)
		VALUES ('profile-default', 'media-alpha', 0, 0, 0, ?, 3)`, later); err != nil {
		t.Fatal(err)
	}
	ev := offlineEvent("profile-default", "evt-import-only", 300, false, time.Now().Add(-time.Hour))
	if _, err := st.ApplyOfflineEngagementEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	if got := mustProgress(t, st, "profile-default"); got.PositionSeconds != 300 {
		t.Fatalf("position = %d, want 300 from the offline play", got.PositionSeconds)
	}
}

// An older offline completion over newer untimed state still completes, but
// never moves the stored event time backward.
func TestOfflineEngagementOldCompletionKeepsEventTime(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID: "profile-default", MediaID: "media-alpha",
		PositionSeconds: 600, DurationSeconds: 1200,
	}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
		t.Fatal(err)
	}
	before := time.Now().UnixMilli()
	ev := offlineEvent("profile-default", "evt-old-done", 1200, true, time.Now().Add(-2*time.Hour))
	out, err := st.ApplyOfflineEngagementEvent(ctx, ev)
	if err != nil || !out.BecameWatched {
		t.Fatalf("old completion = %+v, %v; want watched", out, err)
	}
	got := mustProgress(t, st, "profile-default")
	if !got.Watched || got.EventTimeMS < before-60_000 {
		t.Fatalf("progress = %+v; want watched with event time no older than the untimed report", got)
	}
}

func TestOfflineEngagementFarFutureClockIsClamped(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	ev := offlineEvent("profile-default", "evt-2300", 400, false, time.Date(2300, 1, 1, 0, 0, 0, 0, time.UTC))
	if _, err := st.ApplyOfflineEngagementEvent(ctx, ev); err != nil {
		t.Fatal(err)
	}
	progress := mustProgress(t, st, "profile-default")
	if progress.PositionSeconds != 400 || progress.EventTimeMS <= 0 || progress.EventTimeMS > time.Now().UnixMilli() {
		t.Fatalf("far-future event = %+v, want position 400 with a clamped event time", progress)
	}
}

// A replay that races a Media purge can leave a ledger row behind; the orphan
// sweep must find it even when nothing else references the Media.
func TestOfflineEngagementOrphanLedgerIsSwept(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	if _, err := st.eventsW.ExecContext(ctx, `
		INSERT INTO offline_engagement_event(profile_id, device_id, event_id, media_id, played_at_ms, applied_at_ms)
		VALUES ('profile-default', 'device-phone', 'evt-orphan', 'media-purged', 1, 1)
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PruneOrphanedEngagementRows(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := st.eventsR.QueryRowContext(ctx, `SELECT COUNT(*) FROM offline_engagement_event`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("orphan ledger rows left = %d, want 0", n)
	}
}

func TestOfflineEngagementLegacyThreshold(t *testing.T) {
	for _, stale := range []bool{false, true} {
		st := openSeeded(t)
		start := time.Now().Add(-time.Hour)
		if stale {
			onlineReport(t, st, "device-tv", 200, false, start.Add(10*time.Second))
		}
		onlineReport(t, st, "device-phone", 955, false, start)
		if stale {
			// Emulate a pre-upgrade stale report. Verify the fixture really lost its marker.
			result, err := st.eventsW.ExecContext(t.Context(), `UPDATE engagement_event SET payload=json_remove(payload,'$.uncountedFinish') WHERE json_extract(payload,'$.uncountedFinish')=1`)
			if err != nil {
				t.Fatal(err)
			}
			if n, err := result.RowsAffected(); n != 1 || err != nil {
				t.Fatalf("legacy rows = %d, %v", n, err)
			}
		} else {
			onlineReport(t, st, "device-tv", 200, false, start.Add(10*time.Second))
		}
		end := offlineEvent("profile-default", "evt-end", 1000, true, start.Add(45*time.Second))
		outcome, err := st.ApplyOfflineEngagementEvent(t.Context(), end)
		if err != nil || outcome.BecameWatched != stale {
			t.Fatalf("stale=%v, outcome=%+v, error=%v", stale, outcome, err)
		}
		got := mustProgress(t, st, "profile-default")
		if got.PlayCount != 1 || got.Watched != stale || (!stale && got.PositionSeconds != 200) {
			t.Fatalf("stale=%v, got %+v", stale, got)
		}
		assertRebuildKeeps(t, st)
	}
}

func TestOfflineEngagementFastClockNewDeviceID(t *testing.T) {
	st := openSeeded(t)
	ev := offlineEvent("profile-default", "evt-first", 1000, true, time.Now().Add(2*time.Hour))
	before := replayOffline(t, st, ev)
	if before.EventTimeMS > time.Now().UnixMilli() {
		t.Fatal("future position not clamped")
	}
	ev.Progress.DeviceID = "device-tv"
	ev.EventID = "evt-second"
	outcome, err := st.ApplyOfflineEngagementEvent(t.Context(), ev)
	if err != nil || outcome.BecameWatched {
		t.Fatalf("resend outcome=%+v, error=%v", outcome, err)
	}
	if got := mustProgress(t, st, "profile-default"); got != before {
		t.Fatalf("resend changed playback from %+v to %+v", before, got)
	}
	ev.EventID = "evt-different"
	ev.PlayedAt = ev.PlayedAt.Add(time.Hour)
	assertPlays(t, "different play", replayOffline(t, st, ev), 2, 0)
	assertRebuildKeeps(t, st)
}

// CORE-5144: a version merge initializes an empty survivor's event time to the
// merged row's T, so a pre-upgrade stale threshold report at T-10s is rejected
// and must not hide a real offline finish at T+30s. An existing survivor keeps
// its own event time.
func TestOfflineEngagementVersionMergeEventTime(t *testing.T) {
	for _, tc := range []struct {
		name         string
		setup        func(t *testing.T, st *Store, base time.Time)
		wantWatched  bool
		wantPlayAdds bool
	}{
		{
			name:         "empty survivor",
			wantWatched:  true,
			wantPlayAdds: true,
		},
		{
			name: "existing survivor",
			setup: func(t *testing.T, st *Store, base time.Time) {
				onlineReport(t, st, "device-tv", 200, false, base.Add(-20*time.Second))
			},
			wantWatched:  false,
			wantPlayAdds: false,
		},
		{
			name: "existing import survivor",
			setup: func(t *testing.T, st *Store, base time.Time) {
				if err := st.ApplyImportedPlays(t.Context(), "profile-default", "media-alpha", 1, base.Add(-20*time.Second), EngagementProvenance{Source: "import", RunID: "run-1", ImporterID: "imp", MatchMethod: "exact"}); err != nil {
					t.Fatal(err)
				}
			},
			wantWatched:  false,
			wantPlayAdds: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := openSeeded(t)
			ctx := t.Context()
			base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
			// Loser row carries event_time_ms = T (base).
			if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
				ProfileID: "profile-default", MediaID: "media-beta", DeviceID: "device-tv",
				PositionSeconds: 300, DurationSeconds: 1000, EventTimeMS: base.UnixMilli(),
			}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
				t.Fatal(err)
			}
			if tc.setup != nil {
				tc.setup(t, st, base)
			}
			// Verified copy merge emits merge-version even when survivor already has a row.
			tx, err := st.eventsW.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			events, err := versionMergeProgressEventsTx(ctx, tx, "media-beta", "media-alpha", true)
			if err != nil {
				_ = tx.Rollback()
				t.Fatal(err)
			}
			if len(events) != 1 {
				_ = tx.Rollback()
				t.Fatalf("merge events = %d, want 1", len(events))
			}
			for _, event := range events {
				if err := recordVersionMergeProgressTx(ctx, tx, event); err != nil {
					_ = tx.Rollback()
					t.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			// Online threshold report at T-10s: stale on an empty survivor (initialized at T),
			// accepted on an existing survivor (still at T-20s or undated import).
			onlineReport(t, st, "device-phone", 955, false, base.Add(-10*time.Second))
			if tc.name == "empty survivor" {
				result, err := st.eventsW.ExecContext(ctx, `UPDATE engagement_event SET payload=json_remove(payload,'$.uncountedFinish') WHERE json_extract(payload,'$.uncountedFinish')=1`)
				if err != nil {
					t.Fatal(err)
				}
				if n, err := result.RowsAffected(); n != 1 || err != nil {
					t.Fatalf("legacy rows = %d, %v", n, err)
				}
			}
			end := offlineEvent("profile-default", "evt-end", 1000, true, base.Add(30*time.Second))
			outcome, err := st.ApplyOfflineEngagementEvent(ctx, end)
			if err != nil {
				t.Fatal(err)
			}
			if outcome.BecameWatched != tc.wantPlayAdds {
				t.Fatalf("outcome = %+v, want BecameWatched=%v", outcome, tc.wantPlayAdds)
			}
			got := mustProgress(t, st, "profile-default")
			wantPlays := 1
			if tc.name == "existing import survivor" {
				wantPlays = 2
			}
			if got.PlayCount != wantPlays || !got.Watched {
				t.Fatalf("got %+v, want PlayCount=%d Watched=true", got, wantPlays)
			}
			if tc.wantWatched && got.PositionSeconds != 0 {
				t.Fatalf("empty survivor position = %d, want 0", got.PositionSeconds)
			}
			assertRebuildKeeps(t, st)
		})
	}
}

// CORE-5144: combine-parts initializes an empty row (including event_time_ms)
// and on an existing row updates position, duration and watched while keeping
// event_time_ms and channel_context, matching applyCombinePartsProjectionEvent.
func TestOfflineEngagementCombinePartsState(t *testing.T) {
	appendAndApply := func(t *testing.T, st *Store, event playbackProjectionEvent) {
		t.Helper()
		ctx := t.Context()
		tx, err := st.eventsW.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := appendPlaybackProjectionEvent(ctx, tx, event); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := applyPlaybackProjectionEvent(ctx, tx, event); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	dropUncounted := func(t *testing.T, st *Store) {
		t.Helper()
		result, err := st.eventsW.ExecContext(t.Context(), `UPDATE engagement_event SET payload=json_remove(payload,'$.uncountedFinish') WHERE json_extract(payload,'$.uncountedFinish')=1`)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := result.RowsAffected(); n != 1 || err != nil {
			t.Fatalf("legacy rows = %d, %v", n, err)
		}
	}

	t.Run("empty target", func(t *testing.T) {
		st := openSeeded(t)
		base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
		eventTime := base.UnixMilli()
		appendAndApply(t, st, playbackProjectionEvent{
			Operation: playbackProjectionOperationCombineParts, ProfileID: "profile-default", MediaID: "media-alpha",
			PositionSeconds: 300, DurationSeconds: 1000, UpdatedAtMS: eventTime, EventTimeMS: &eventTime,
		})
		onlineReport(t, st, "device-phone", 955, false, base.Add(-10*time.Second))
		dropUncounted(t, st)
		outcome, err := st.ApplyOfflineEngagementEvent(t.Context(), offlineEvent("profile-default", "evt-end", 1000, true, base.Add(30*time.Second)))
		if err != nil {
			t.Fatal(err)
		}
		if !outcome.BecameWatched {
			t.Fatalf("outcome = %+v, want BecameWatched=true", outcome)
		}
		got := mustProgress(t, st, "profile-default")
		if got.PlayCount != 1 || !got.Watched || got.PositionSeconds != 0 {
			t.Fatalf("got %+v, want PlayCount=1 Watched=true PositionSeconds=0", got)
		}
		assertRebuildKeeps(t, st)
	})

	t.Run("existing row preserves event time and channel while updating position", func(t *testing.T) {
		st := openSeeded(t)
		ctx := t.Context()
		base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
		onlineReport(t, st, "device-tv", 0, false, base.Add(-20*time.Second))
		eventTime := base.UnixMilli()
		// Sets position to 300 while keeping event_time_ms=T-20s and channel_context=false.
		appendAndApply(t, st, playbackProjectionEvent{
			Operation: playbackProjectionOperationCombineParts, ProfileID: "profile-default", MediaID: "media-alpha",
			PositionSeconds: 300, DurationSeconds: 1000, UpdatedAtMS: eventTime, EventTimeMS: &eventTime, ChannelContext: true,
		})
		// A channel graze at T must be ignored because position became 300 with channel_context=false.
		if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
			ProfileID: "profile-default", MediaID: "media-alpha", DeviceID: "device-tv",
			PositionSeconds: 50, DurationSeconds: 1000, EventTimeMS: eventTime, ChannelContext: true,
		}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
			t.Fatal(err)
		}
		// Accepted at T-10s because event_time_ms stayed at T-20s.
		onlineReport(t, st, "device-phone", 955, false, base.Add(-10*time.Second))
		outcome, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-end", 1000, true, base.Add(30*time.Second)))
		if err != nil {
			t.Fatal(err)
		}
		if outcome.BecameWatched {
			t.Fatalf("outcome = %+v, want BecameWatched=false", outcome)
		}
		got := mustProgress(t, st, "profile-default")
		if got.PlayCount != 1 || !got.Watched {
			t.Fatalf("got %+v, want PlayCount=1 Watched=true", got)
		}
		assertRebuildKeeps(t, st)
	})

	t.Run("existing row updates watched allowing channel progress", func(t *testing.T) {
		st := openSeeded(t)
		ctx := t.Context()
		base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
		onlineReport(t, st, "device-tv", 300, false, base.Add(-20*time.Second))
		eventTime := base.UnixMilli()
		// Sets watched=true, position=0, duration=1200; live row stays watched while keeping event_time_ms=T-20s.
		appendAndApply(t, st, playbackProjectionEvent{
			Operation: playbackProjectionOperationCombineParts, ProfileID: "profile-default", MediaID: "media-alpha",
			PositionSeconds: 0, DurationSeconds: 1200, Watched: true, UpdatedAtMS: eventTime, EventTimeMS: &eventTime,
		})
		// Not blocked as a channel graze because watched is now true, so event_time_ms advances to T.
		if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
			ProfileID: "profile-default", MediaID: "media-alpha", DeviceID: "device-tv",
			PositionSeconds: 50, DurationSeconds: 1200, EventTimeMS: eventTime, ChannelContext: true,
		}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
			t.Fatal(err)
		}
		onlineReport(t, st, "device-phone", 955, false, base.Add(-10*time.Second))
		dropUncounted(t, st)
		outcome, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-end", 1000, true, base.Add(30*time.Second)))
		if err != nil {
			t.Fatal(err)
		}
		if !outcome.BecameWatched {
			t.Fatalf("outcome = %+v, want BecameWatched=true", outcome)
		}
		got := mustProgress(t, st, "profile-default")
		if got.PlayCount != 1 || !got.Watched || got.PositionSeconds != 0 {
			t.Fatalf("got %+v, want PlayCount=1 Watched=true PositionSeconds=0", got)
		}
		assertRebuildKeeps(t, st)
	})
}

// CORE-5144: a pre-upgrade non-rewatch watched progress report received while
// the title is already watched adds no play and must not suppress a queued
// offline rewatch replay at the same timestamp/window.
func TestOfflineEngagementAlreadyWatchedOnlineReportDoesNotHideRewatch(t *testing.T) {
	st := openSeeded(t)
	ctx := t.Context()
	base := time.Now().Add(-time.Hour).Truncate(time.Millisecond)
	firstFinish := base.Add(-time.Hour)
	// First online finish transitions unwatched -> watched (play_count = 1).
	onlineReport(t, st, "device-phone", 1000, true, firstFinish)
	if got := mustProgress(t, st, "profile-default"); !got.Watched || got.PlayCount != 1 {
		t.Fatalf("after first finish = %+v, want Watched=true PlayCount=1", got)
	}
	// Online end report for a rewatch received while already watched adds 0 plays.
	onlineReport(t, st, "device-phone", 1000, true, base)
	if got := mustProgress(t, st, "profile-default"); !got.Watched || got.PlayCount != 1 {
		t.Fatalf("after already-watched report = %+v, want Watched=true PlayCount=1", got)
	}
	// Emulate pre-upgrade event by stripping uncountedFinish.
	result, err := st.eventsW.ExecContext(ctx, `UPDATE engagement_event SET payload=json_remove(payload,'$.uncountedFinish') WHERE json_extract(payload,'$.uncountedFinish')=1`)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); n != 1 || err != nil {
		t.Fatalf("legacy rows = %d, %v", n, err)
	}
	// Queued offline rewatch finish at the same timestamp must still count play #2.
	outcome, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-rewatch", 1000, true, base))
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.BecameWatched {
		t.Fatalf("rewatch outcome = %+v, want BecameWatched=true", outcome)
	}
	got := mustProgress(t, st, "profile-default")
	if got.PlayCount != 2 || !got.Watched || got.PositionSeconds != 0 {
		t.Fatalf("after rewatch replay = %+v, want PlayCount=2 Watched=true PositionSeconds=0", got)
	}
	// The first counted online finish still suppresses a resend of play #1.
	resend, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-first-resend", 1000, true, firstFinish))
	if err != nil {
		t.Fatal(err)
	}
	if resend.BecameWatched {
		t.Fatalf("resend of first finish = %+v, want BecameWatched=false", resend)
	}
	// The rewatch finish itself now suppresses a resend under a new event ID.
	rewatchResend, err := st.ApplyOfflineEngagementEvent(ctx, offlineEvent("profile-default", "evt-rewatch-resend", 1000, true, base))
	if err != nil {
		t.Fatal(err)
	}
	if rewatchResend.BecameWatched {
		t.Fatalf("resend of rewatch finish = %+v, want BecameWatched=false", rewatchResend)
	}
	assertRebuildKeeps(t, st)
}
