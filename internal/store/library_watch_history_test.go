package store

import (
	"context"
	"testing"
	"time"
)

func storedEvents(t *testing.T, st *Store, profile ProfileID) (n int) {
	t.Helper()
	if err := st.eventsW.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM engagement_event WHERE profile_id = ?", profile).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestLibraryWatchHistoryDefaultsOnAndPersists(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	read := func() map[LibraryID]bool {
		t.Helper()
		libraries, err := st.Libraries(ctx, LibraryFilter{Revealed: true, AllLibraries: true})
		if err != nil {
			t.Fatal(err)
		}
		got := map[LibraryID]bool{}
		for _, library := range libraries {
			got[library.ID] = library.WatchHistory
		}
		return got
	}
	if got := read(); !got["library-local"] || !got["library-archive"] {
		t.Fatalf("WatchHistory defaults = %v, want on everywhere", got)
	}
	for _, enabled := range []bool{false, true} {
		if err := st.SetLibraryWatchHistory(ctx, "library-local", enabled); err != nil {
			t.Fatal(err)
		}
		if got := read(); got["library-local"] != enabled || !got["library-archive"] {
			t.Fatalf("WatchHistory after setting %v = %v", enabled, got)
		}
	}
	for _, id := range []LibraryID{"library-missing", ""} {
		if err := st.SetLibraryWatchHistory(ctx, id, false); err == nil {
			t.Fatalf("SetLibraryWatchHistory accepted Library %q", id)
		}
	}
}

func TestWatchHistoryOffSkipsOnlinePlays(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	const profile = ProfileID("profile-default")
	policy := ResumePolicy{Class: MediaClassVideo}
	play := func(media MediaID, position int, finished bool) {
		t.Helper()
		if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
			ProfileID: profile, MediaID: media, PositionSeconds: position, DurationSeconds: 1000,
		}, finished, policy); err != nil {
			t.Fatal(err)
		}
	}
	play("media-alpha", 300, false)
	before := mustProgress(t, st, profile)
	events := storedEvents(t, st, profile)
	if before.PositionSeconds != 300 || events == 0 {
		t.Fatalf("recorded play = %+v with %d events, want 300 s and a stored event", before, events)
	}

	if err := st.SetLibraryWatchHistory(ctx, "library-local", false); err != nil {
		t.Fatal(err)
	}
	play("media-alpha", 700, false)
	play("media-alpha", 1000, true)
	if got := mustProgress(t, st, profile); got.PositionSeconds != 300 || got.Watched || got.PlayCount != before.PlayCount || !got.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("progress with history off = %+v, want unchanged %+v", got, before)
	}
	if got := storedEvents(t, st, profile); got != events {
		t.Fatalf("events with history off = %d, want the %d kept", got, events)
	}

	// Another Library still records.
	play("media-archive", 200, false)
	if got, ok, err := st.PlaybackProgressFor(ctx, profile, "media-archive"); err != nil || !ok || got.PositionSeconds != 200 {
		t.Fatalf("other Library progress = %+v, %v, %v", got, ok, err)
	}

	// Deliberate actions and imports still write.
	if _, err := st.SetItemWatched(ctx, profile, ItemTarget{MediaID: "media-alpha"}, true, all); err != nil {
		t.Fatal(err)
	}
	if got := mustProgress(t, st, profile); !got.Watched {
		t.Fatalf("marked watched by hand = %+v", got)
	}
	if err := st.UpsertPlaybackProgressWithProvenance(ctx, PlaybackProgress{
		ProfileID: "profile-managed", MediaID: "media-alpha", PositionSeconds: 400, DurationSeconds: 1000,
	}, false, policy, EngagementProvenance{Source: "import-test", OccurredAt: time.Now().Add(-24 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if got := mustProgress(t, st, "profile-managed"); got.PositionSeconds != 400 {
		t.Fatalf("imported progress = %+v", got)
	}

	if err := st.SetLibraryWatchHistory(ctx, "library-local", true); err != nil {
		t.Fatal(err)
	}
	play("media-alpha", 250, false)
	if got := mustProgress(t, st, profile); got.PositionSeconds != 250 {
		t.Fatalf("progress after turning history on = %+v", got)
	}
}

func TestWatchHistoryOffSkipsOfflineReplay(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	if err := st.SetLibraryWatchHistory(ctx, "library-local", false); err != nil {
		t.Fatal(err)
	}
	ledger := func() (n int) {
		t.Helper()
		if err := st.eventsW.QueryRowContext(ctx, "SELECT COUNT(*) FROM offline_engagement_event").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	event := offlineEvent("profile-default", "evt-off", 0, true, time.Now().Add(-time.Hour))
	out, err := st.ApplyOfflineEngagementEvent(ctx, event)
	if err != nil || !out.HistoryOff || out.BecameWatched {
		t.Fatalf("replay with history off = %+v, %v", out, err)
	}
	if _, ok, err := st.PlaybackProgressFor(ctx, "profile-default", "media-alpha"); err != nil || ok {
		t.Fatalf("progress recorded with history off: ok=%v err=%v", ok, err)
	}
	if n := ledger(); n != 0 {
		t.Fatalf("replay ledger rows = %d, want none", n)
	}
}

func TestWatchHistoryOffSkipsPlayerAttribution(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	now := time.Now().UTC().Truncate(time.Millisecond)
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	player, err := st.CreateProfile(ctx, "Lounge", ProfilePlayer, all)
	if err != nil {
		t.Fatal(err)
	}
	alice, err := st.CreateProfile(ctx, "Alice", ProfileAdult, all)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.EnrollDevice(ctx,
		Device{
			ID: "device-lounge", Name: "Lounge", Role: DeviceRoleViewer, SecretHash: HashDeviceSecret("tv"),
			PlayerProfileID: player.ID, PlayerDisplayName: "Lounge", PlayerBindingGeneration: 1,
		},
		Session{ID: "sess-tv", DeviceID: "device-lounge", ProfileID: player.ID, ExpiresAt: now.Add(time.Hour)},
	); err != nil {
		t.Fatal(err)
	}
	if err := st.EnrollDevice(ctx,
		Device{ID: "device-alice", Name: "Phone", Role: DeviceRoleViewer, SecretHash: HashDeviceSecret("a")},
		Session{ID: "sess-alice", DeviceID: "device-alice", ProfileID: alice.ID, ExpiresAt: now.Add(time.Hour)},
	); err != nil {
		t.Fatal(err)
	}
	payload, err := NewSessionControlPayload(SessionCommandPlayMedia, SessionControlArgs{MediaID: "media-alpha"}, "device-alice", player.ID, "media-alpha")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.ControlRendererSessionForPlayer(ctx, "sess-tv", 0, "cmd_history_off_1", payload, nil, now, PlayerControlGuard{
		PlayerProfileID: player.ID, CallerProfileID: alice.ID, CallerSessionID: "sess-alice", BindingGeneration: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.CreatePlaybackGrant(ctx, PlaybackGrant{
		GrantID: "pg-off", SessionID: "sess-tv", DeviceID: "device-lounge", ProfileID: player.ID, MediaID: "media-alpha",
		OriginatorProfileID: alice.ID, OriginatorSessionID: "sess-alice",
		PlayerBindingGeneration: 1, CreatedAt: now, ExpiresAt: now.Add(time.Hour),
	}, 1, PlayerOriginatorPolicy{}); err != nil || !ok {
		t.Fatalf("CreatePlaybackGrant = %v, %v", ok, err)
	}
	if err := st.SetLibraryWatchHistory(ctx, "library-local", false); err != nil {
		t.Fatal(err)
	}
	seq := int64(1)
	res, err := st.RecordPlayerPlaybackReport(ctx, "sess-tv", "device-lounge", player.ID, 1, PlaybackProgress{
		MediaID: "media-alpha", GrantID: "pg-off", ReportSequence: &seq, PositionSeconds: 120, DurationSeconds: 120,
	}, true, ResumePolicy{Class: MediaClassVideo}, now)
	if err != nil || res.Accepted || res.DropReason != "history-off" || !res.Ended {
		t.Fatalf("report with history off = %+v, %v", res, err)
	}
	if _, ok, err := st.PlaybackProgressFor(ctx, alice.ID, "media-alpha"); err != nil || ok {
		t.Fatalf("Alice's progress recorded with history off: ok=%v err=%v", ok, err)
	}
}

// The Encrypted Library's Media lives in its own database, so the setting is
// found through the Media's Library rather than beside the Media row.
func TestWatchHistoryOffSkipsEncryptedLibraryAndChannelPlays(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, migratedDataDir(t), Options{SeedDevelopmentData: true, EnableEncryptedLibraryDBLifecycle: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	const library, profile = LibraryID("library-local"), ProfileID("profile-default")
	if err := st.SetLibraryBacking(ctx, library, false, true); err != nil {
		t.Fatal(err)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, library, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	media, _, err := st.ImportMediaFile(ctx, encryptedImport(library, "sha256:history-off", "/enc/history-off.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	play := func(id MediaID, channel bool) {
		t.Helper()
		if err := st.UpsertPlaybackProgress(ctx, PlaybackProgress{
			ProfileID: profile, MediaID: id, PositionSeconds: 300, DurationSeconds: 1000, ChannelContext: channel,
		}, false, ResumePolicy{Class: MediaClassVideo}); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []LibraryID{library, "library-archive"} {
		if err := st.SetLibraryWatchHistory(ctx, id, false); err != nil {
			t.Fatal(err)
		}
	}
	events := storedEvents(t, st, profile)
	play(media.ID, false)
	play("media-archive", true)
	if got := storedEvents(t, st, profile); got != events {
		t.Fatalf("stored events with history off = %d, want %d", got, events)
	}
	// A report in flight while the Library is sealed can no longer be placed in it.
	if err := st.SealEncryptedLibraryDB(ctx, library, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	play(media.ID, false)
	if got := storedEvents(t, st, profile); got != events {
		t.Fatalf("stored events after sealing with history off = %d, want %d", got, events)
	}
	if err := st.UnsealEncryptedLibraryDB(ctx, library, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []LibraryID{library, "library-archive"} {
		if err := st.SetLibraryWatchHistory(ctx, id, true); err != nil {
			t.Fatal(err)
		}
	}
	play(media.ID, false)
	play("media-archive", true)
	if got := storedEvents(t, st, profile); got != events+2 {
		t.Fatalf("stored events with history on = %d, want %d", got, events+2)
	}
	// Another, unencrypted Library's choice says nothing about a sealed one.
	if err := st.SetLibraryWatchHistory(ctx, "library-archive", false); err != nil {
		t.Fatal(err)
	}
	if err := st.SealEncryptedLibraryDB(ctx, library, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatal(err)
	}
	play(media.ID, false)
	if got := storedEvents(t, st, profile); got != events+3 {
		t.Fatalf("stored events after sealing with history on = %d, want %d", got, events+3)
	}
}
