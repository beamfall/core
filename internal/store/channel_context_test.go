package store

import (
	"context"
	"database/sql"
	"testing"
)

// TestChannelContextExcludedFromResumeProjection pins CHAN-3 (ADR-0158
// Decision 4): a channel-context partial play is flagged and EXCLUDED from the
// continue-watching/resume projection, while direct playback is unaffected and
// the real signals (watched-marking + history) still apply.
func TestChannelContextExcludedFromResumeProjection(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	filter := LibraryFilter{Revealed: true, AllLibraries: true}
	video := ResumePolicy{Class: MediaClassVideo}

	media := importChannelMedia(t, st, 2)
	chanMedia, directMedia := media[0], media[1]

	// A channel-context partial play: past the resume floor, not finished.
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID:       "profile-default",
		MediaID:         chanMedia,
		PositionSeconds: 45,
		DurationSeconds: 120,
		ChannelContext:  true,
	}, false, video); err != nil {
		t.Fatal(err)
	}
	// A direct partial play on a different item, same numbers.
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID:       "profile-default",
		MediaID:         directMedia,
		PositionSeconds: 45,
		DurationSeconds: 120,
	}, false, video); err != nil {
		t.Fatal(err)
	}

	// The channel play DID write a resumable row (position preserved) — it is the
	// projection that excludes it, not a dropped write.
	stored, ok, err := st.PlaybackProgressFor(ctx, "profile-default", chanMedia)
	if err != nil || !ok {
		t.Fatalf("channel progress read: ok=%v err=%v", ok, err)
	}
	if stored.PositionSeconds != 45 {
		t.Fatalf("channel position = %d, want 45 (written but excluded)", stored.PositionSeconds)
	}

	// Continue-watching shows ONLY the direct play; the channel play is excluded.
	items := mustSourceItems(t, st, filter, SourceQuery{Kind: "continue-watching", ProfileID: "profile-default"})
	ids := sourceItemIDs(items)
	if len(ids) != 1 || ids[0] != directMedia {
		t.Fatalf("continue-watching = %v, want [%s] (channel play excluded)", ids, directMedia)
	}

	// The resume-progress "in-progress" band shares the projection: same exclusion.
	resume := mustSourceItems(t, st, filter, SourceQuery{Kind: "resume-progress", Value: "in-progress", ProfileID: "profile-default"})
	if resumeIDs := sourceItemIDs(resume); len(resumeIDs) != 1 || resumeIDs[0] != directMedia {
		t.Fatalf("resume-progress = %v, want [%s]", resumeIDs, directMedia)
	}

	// A channel play PAST the completion threshold still marks watched and counts
	// a play (history) — the real signals survive the flag.
	if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
		ProfileID:       "profile-default",
		MediaID:         chanMedia,
		PositionSeconds: 120,
		DurationSeconds: 120,
		ChannelContext:  true,
	}, false, video); err != nil {
		t.Fatal(err)
	}
	watched, ok, err := st.PlaybackProgressFor(ctx, "profile-default", chanMedia)
	if err != nil || !ok {
		t.Fatalf("watched read: ok=%v err=%v", ok, err)
	}
	if !watched.Watched {
		t.Fatal("channel play past threshold did not mark watched")
	}
	if watched.PlayCount < 1 {
		t.Fatalf("channel watched play count = %d, want >= 1 (history)", watched.PlayCount)
	}
	// Still excluded from continue-watching (watched + channel-flagged).
	after := mustSourceItems(t, st, filter, SourceQuery{Kind: "continue-watching", ProfileID: "profile-default"})
	if afterIDs := sourceItemIDs(after); len(afterIDs) != 1 || afterIDs[0] != directMedia {
		t.Fatalf("after watched: continue-watching = %v, want [%s]", afterIDs, directMedia)
	}
}

// TestChannelGrazeKeepsDirectResume pins ADR-0214 B: a Media made resumable by
// direct playback is not un-resumed by a partial Channel play.
func TestChannelGrazeKeepsDirectResume(t *testing.T) {
	const profile ProfileID = "profile-default"
	direct := func(position int, at int64) PlaybackProgress {
		return PlaybackProgress{PositionSeconds: position, DurationSeconds: 3600, EventTimeMS: at}
	}
	channel := func(position int, at int64) PlaybackProgress {
		return PlaybackProgress{PositionSeconds: position, DurationSeconds: 3600, EventTimeMS: at, ChannelContext: true}
	}
	cases := []struct {
		name      string
		plays     []PlaybackProgress
		position  int
		watched   bool
		playCount int
		resumable bool
	}{
		{"later graze", []PlaybackProgress{direct(900, 0), channel(700, 0)}, 900, false, 0, true},
		{"later timed graze", []PlaybackProgress{direct(900, 100), channel(700, 200)}, 900, false, 0, true},
		{"graze without a duration", []PlaybackProgress{direct(900, 0), {PositionSeconds: 700, ChannelContext: true}}, 900, false, 0, true},
		{"direct play synced after a newer graze", []PlaybackProgress{channel(700, 200), direct(900, 100)}, 900, false, 0, true},
		{"later direct play", []PlaybackProgress{direct(900, 100), channel(700, 200), direct(1200, 300)}, 1200, false, 0, true},
		{"older direct play", []PlaybackProgress{direct(900, 100), channel(700, 200), direct(300, 50)}, 900, false, 0, true},
		{"graze then completion", []PlaybackProgress{direct(900, 100), channel(700, 200), channel(3600, 300)}, 3600, true, 1, false},
		{"channel only", []PlaybackProgress{channel(700, 100), channel(800, 200)}, 800, false, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			st := openSeeded(t)
			id := importChannelMedia(t, st, 1)[0]
			for _, play := range tc.plays {
				play.ProfileID, play.MediaID = profile, id
				if err := st.UpsertPlaybackProgress(ctx, play, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
					t.Fatal(err)
				}
			}
			got, ok, err := st.PlaybackProgressFor(ctx, profile, id)
			if err != nil || !ok {
				t.Fatalf("progress read: ok=%v err=%v", ok, err)
			}
			if got.Watched != tc.watched || got.PlayCount != tc.playCount || (!tc.watched && got.PositionSeconds != tc.position) || got.DurationSeconds != 3600 {
				t.Fatalf("progress = %+v, want position %d watched %v plays %d", got, tc.position, tc.watched, tc.playCount)
			}
			var lastPlayed sql.NullInt64
			if err := st.eventsR.QueryRowContext(ctx, `SELECT last_played_at_ms FROM playback_progress WHERE profile_id = ? AND media_id = ?`,
				profile, id).Scan(&lastPlayed); err != nil {
				t.Fatal(err)
			}
			if lastPlayed.Valid != tc.watched {
				t.Fatalf("last played = %v, want set %v", lastPlayed, tc.watched)
			}
			filter := LibraryFilter{Revealed: true, AllLibraries: true}
			for _, query := range []SourceQuery{
				{Kind: "continue-watching", ProfileID: profile},
				{Kind: "resume-progress", Value: "in-progress", ProfileID: profile},
			} {
				if shown := mediaIDSet(mustSourceItems(t, st, filter, query))[id]; shown != tc.resumable {
					t.Fatalf("%s shows item = %v, want %v", query.Kind, shown, tc.resumable)
				}
			}
			live := snapshotEngagementProjections(t, st.eventsR)
			if err := st.rebuildEngagementProjections(ctx); err != nil {
				t.Fatal(err)
			}
			if name := firstDifferingProjection(live, snapshotEngagementProjections(t, st.eventsR)); name != "" {
				t.Fatalf("rebuild differs from live projection %q", name)
			}
		})
	}
}

// TestDirectPlayOlderThanCompletionStaysFinished: a direct play synced after a
// completion newer than it does not bring back its resume point, even when a
// Channel play has since cleared the watched mark.
func TestDirectPlayOlderThanCompletionStaysFinished(t *testing.T) {
	ctx := context.Background()
	st := openSeeded(t)
	id := importChannelMedia(t, st, 1)[0]
	for _, play := range []PlaybackProgress{
		{PositionSeconds: 3600, EventTimeMS: 100},
		{PositionSeconds: 700, EventTimeMS: 200, ChannelContext: true},
		{PositionSeconds: 900, EventTimeMS: 50},
	} {
		play.ProfileID, play.MediaID, play.DurationSeconds = "profile-default", id, 3600
		if err := st.UpsertPlaybackProgress(ctx, play, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
			t.Fatal(err)
		}
	}
	got, _, err := st.PlaybackProgressFor(ctx, "profile-default", id)
	if err != nil {
		t.Fatal(err)
	}
	if got.PositionSeconds != 700 {
		t.Fatalf("position = %d, want 700", got.PositionSeconds)
	}
}
