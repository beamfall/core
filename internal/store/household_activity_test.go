package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestHouseholdShareWatchActivityDefaultOffAndToggle(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	open := LibraryFilter{AllLibraries: true, Revealed: true}

	alex, err := st.CreateProfile(ctx, "Alex", ProfileAdult, open)
	if err != nil {
		t.Fatal(err)
	}
	sam, err := st.CreateProfile(ctx, "Sam", ProfileAdult, open)
	if err != nil {
		t.Fatal(err)
	}
	disabledProf, err := st.CreateProfile(ctx, "Paused", ProfileAdult, open)
	if err != nil {
		t.Fatal(err)
	}
	disabled := true
	if _, err := st.UpdateProfileSettings(ctx, disabledProf.ID, ProfileSettings{Disabled: &disabled}); err != nil {
		t.Fatal(err)
	}

	// Default OFF for all profiles.
	for _, pid := range []ProfileID{"profile-default", alex.ID, sam.ID} {
		enabled, err := st.ShareWatchActivity(ctx, pid)
		if err != nil {
			t.Fatalf("ShareWatchActivity(%s): %v", pid, err)
		}
		if enabled {
			t.Fatalf("ShareWatchActivity(%s) = true, want default false", pid)
		}
	}
	if shared, err := st.SharedWatchProfiles(ctx, "profile-default"); err != nil || len(shared) != 0 {
		t.Fatalf("SharedWatchProfiles = %+v, err=%v; want empty", shared, err)
	}

	// Opt in Alex, Sam, and disabled profile.
	for _, pid := range []ProfileID{alex.ID, sam.ID, disabledProf.ID} {
		if err := st.SetShareWatchActivity(ctx, pid, true); err != nil {
			t.Fatalf("SetShareWatchActivity(%s, true): %v", pid, err)
		}
	}
	if enabled, err := st.ShareWatchActivity(ctx, alex.ID); err != nil || !enabled {
		t.Fatalf("ShareWatchActivity(alex) = %v, %v; want true", enabled, err)
	}

	shared, err := st.SharedWatchProfiles(ctx, alex.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Excludes alex (caller) and disabledProf (disabled).
	if len(shared) != 1 || shared[0].ID != sam.ID {
		t.Fatalf("SharedWatchProfiles(exclude alex) = %+v, want [Sam]", shared)
	}

	allShared, err := st.SharedWatchProfiles(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(allShared) != 2 {
		t.Fatalf("SharedWatchProfiles(\"\") = %+v, want 2 active profiles", allShared)
	}

	// Turn Sam back off.
	if err := st.SetShareWatchActivity(ctx, sam.ID, false); err != nil {
		t.Fatal(err)
	}
	sharedAfter, err := st.SharedWatchProfiles(ctx, alex.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sharedAfter) != 0 {
		t.Fatalf("SharedWatchProfiles after opt-out = %+v, want empty", sharedAfter)
	}
}

func TestHouseholdItemActivityMediaAndEntity(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	open := LibraryFilter{AllLibraries: true}

	alex, err := st.CreateProfile(ctx, "Alex", ProfileAdult, open)
	if err != nil {
		t.Fatal(err)
	}
	sam, err := st.CreateProfile(ctx, "Sam", ProfileAdult, open)
	if err != nil {
		t.Fatal(err)
	}
	privateUser, err := st.CreateProfile(ctx, "Morgan", ProfileAdult, open)
	if err != nil {
		t.Fatal(err)
	}

	if err := st.SetShareWatchActivity(ctx, alex.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetShareWatchActivity(ctx, sam.ID, true); err != nil {
		t.Fatal(err)
	}
	// privateUser stays opted out (default false).

	film, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/household/film.mkv", Title: "Shared Film",
		Container: "mkv", Codec: "h264", ContentFingerprint: "fp-hh-film", DurationSecondsHint: 5400,
	})
	if err != nil {
		t.Fatal(err)
	}

	show := Entity{ID: "hh-show", LibraryID: "library-local", Kind: "series", Title: "Shared Show"}
	season := Entity{ID: "hh-season", LibraryID: "library-local", Kind: "season", Title: "Season 1"}
	if err := st.UpsertEntity(ctx, show); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(ctx, season); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: season.ID, Name: "season-of", ToEntityID: show.ID,
	}); err != nil {
		t.Fatal(err)
	}
	ep, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/household/ep1.mkv", Title: "Pilot",
		Container: "mkv", Codec: "h264", ContentFingerprint: "fp-hh-ep1", DurationSecondsHint: 2700,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: season.ID, Name: "contains", ToMediaID: ep.ID,
	}); err != nil {
		t.Fatal(err)
	}

	// Record engagement: Alex watched & rated film earlier; Sam watched & favorited film later.
	if _, err := st.SetItemWatched(ctx, alex.ID, ItemTarget{MediaID: film.ID}, true, open); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemRating(ctx, alex.ID, ItemTarget{MediaID: film.ID}, 8, open); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetItemWatched(ctx, privateUser.ID, ItemTarget{MediaID: film.ID}, true, open); err != nil {
		t.Fatal(err)
	}
	// Backdate Alex's film timestamps so Sam is strictly more recent.
	if _, err := st.eventsW.ExecContext(ctx,
		`UPDATE playback_progress SET updated_at_ms = 1000, last_played_at_ms = 1000 WHERE profile_id = ? AND media_id = ?`,
		alex.ID, film.ID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := st.eventsW.ExecContext(ctx,
		`UPDATE item_rating SET rated_at_ms = 1500 WHERE profile_id = ? AND target_kind = 'media' AND target_id = ?`,
		alex.ID, film.ID,
	); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetItemWatched(ctx, sam.ID, ItemTarget{MediaID: film.ID}, true, open); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemFavorite(ctx, sam.ID, ItemTarget{MediaID: film.ID}, true, open); err != nil {
		t.Fatal(err)
	}

	viewers, err := st.HouseholdItemActivity(ctx, "profile-default", open, film.ID, "")
	if err != nil {
		t.Fatalf("HouseholdItemActivity(media): %v", err)
	}
	if len(viewers) != 2 {
		t.Fatalf("got %d viewers %+v, want 2 (Sam, Alex; Morgan opted out)", len(viewers), viewers)
	}
	if viewers[0].ProfileID != sam.ID || !viewers[0].Watched || !viewers[0].Favorited {
		t.Fatalf("viewers[0] = %+v, want Sam watched+favorited", viewers[0])
	}
	if viewers[1].ProfileID != alex.ID || !viewers[1].Watched || viewers[1].Rating != 8 {
		t.Fatalf("viewers[1] = %+v, want Alex watched+rated 8", viewers[1])
	}

	// Excluding viewerProfileID hides caller's own activity.
	asSam, err := st.HouseholdItemActivity(ctx, sam.ID, open, film.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(asSam) != 1 || asSam[0].ProfileID != alex.ID {
		t.Fatalf("asSam = %+v, want only Alex", asSam)
	}

	// Entity aggregation across child season -> episode + entity favorite.
	if _, err := st.SetItemWatched(ctx, alex.ID, ItemTarget{MediaID: ep.ID}, true, open); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemFavorite(ctx, sam.ID, ItemTarget{EntityID: show.ID}, true, open); err != nil {
		t.Fatal(err)
	}
	showViewers, err := st.HouseholdItemActivity(ctx, "profile-default", open, "", show.ID)
	if err != nil {
		t.Fatalf("HouseholdItemActivity(entity): %v", err)
	}
	if len(showViewers) != 2 {
		t.Fatalf("showViewers = %+v, want 2", showViewers)
	}
}

func TestHouseholdItemActivityRestrictedLibraryNeverLeaks(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	revealed := LibraryFilter{AllLibraries: true, Revealed: true}

	alex, err := st.CreateProfile(ctx, "Alex", ProfileAdult, revealed)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetShareWatchActivity(ctx, alex.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetShareWatchActivity(ctx, "profile-default", true); err != nil {
		t.Fatal(err)
	}

	restrictedMedia, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-archive", Path: "/archive/secret.mkv", Title: "Secret",
		Container: "mkv", Codec: "h264", ContentFingerprint: "fp-hh-secret", DurationSecondsHint: 1800,
	})
	if err != nil {
		t.Fatal(err)
	}
	restrictedEntity := Entity{ID: "hh-restricted-entity", LibraryID: "library-archive", Kind: "series", Title: "Secret Show"}
	if err := st.UpsertEntity(ctx, restrictedEntity); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: restrictedEntity.ID, Name: "contains", ToMediaID: restrictedMedia.ID,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := st.SetItemWatched(ctx, alex.ID, ItemTarget{MediaID: restrictedMedia.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemFavorite(ctx, alex.ID, ItemTarget{MediaID: restrictedMedia.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemFavorite(ctx, alex.ID, ItemTarget{EntityID: restrictedEntity.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}

	// Even with Revealed: true, HouseholdItemActivity MUST return empty for restricted libraries.
	if got, err := st.HouseholdItemActivity(ctx, "profile-default", revealed, restrictedMedia.ID, ""); err != nil || len(got) != 0 {
		t.Fatalf("HouseholdItemActivity(restricted media, revealed) = %+v, err=%v; want empty", got, err)
	}
	if got, err := st.HouseholdItemActivity(ctx, "profile-default", revealed, "", restrictedEntity.ID); err != nil || len(got) != 0 {
		t.Fatalf("HouseholdItemActivity(restricted entity, revealed) = %+v, err=%v; want empty", got, err)
	}
}

func TestFamilyEnjoyingHomeShelfAndDefaultHomeConfig(t *testing.T) {
	def := DefaultHomeConfig()
	var ids []string
	for _, sh := range def.Shelves {
		ids = append(ids, sh.ID)
	}
	airedIdx := slices.Index(ids, "recently-aired")
	famIdx := slices.Index(ids, "family-enjoying")
	if airedIdx < 0 || famIdx != airedIdx+1 {
		t.Fatalf("DefaultHomeConfig shelves = %v, want family-enjoying immediately after recently-aired", ids)
	}
	if def.Shelves[famIdx].Title != "Enjoyed by Family" || def.Shelves[famIdx].Source.BuiltinKind != "family-enjoying" {
		t.Fatalf("family-enjoying shelf = %+v", def.Shelves[famIdx])
	}

	st := openSeeded(t)
	ctx := context.Background()
	revealed := LibraryFilter{AllLibraries: true, Revealed: true}

	alex, err := st.CreateProfile(ctx, "Alex", ProfileAdult, revealed)
	if err != nil {
		t.Fatal(err)
	}
	sam, err := st.CreateProfile(ctx, "Sam", ProfileAdult, revealed)
	if err != nil {
		t.Fatal(err)
	}
	mia, err := st.CreateProfile(ctx, "Mia", ProfileAdult, revealed)
	if err != nil {
		t.Fatal(err)
	}

	// Initially nobody is opted in -> empty shelf.
	if empty, err := st.SourceItems(ctx, revealed, SourceQuery{Kind: "family-enjoying", ProfileID: "profile-default", Limit: 20}); err != nil || len(empty) != 0 {
		t.Fatalf("SourceItems(family-enjoying) before opt-in = %+v, err=%v; want empty", empty, err)
	}

	for _, pid := range []ProfileID{alex.ID, sam.ID, mia.ID} {
		if err := st.SetShareWatchActivity(ctx, pid, true); err != nil {
			t.Fatal(err)
		}
	}

	movieLoved, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/fam/loved.mkv", Title: "Loved Movie",
		Container: "mkv", Codec: "h264", ContentFingerprint: "fp-fam-loved", DurationSecondsHint: 6000,
	})
	if err != nil {
		t.Fatal(err)
	}
	movieWatchedMulti, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/fam/watched.mkv", Title: "Watched Multi",
		Container: "mkv", Codec: "h264", ContentFingerprint: "fp-fam-watched", DurationSecondsHint: 5000,
	})
	if err != nil {
		t.Fatal(err)
	}
	audioItem, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/fam/song.flac", Title: "Audio Track",
		Container: "flac", Codec: "flac", Class: MediaClassAudio, ContentFingerprint: "fp-fam-audio", DurationSecondsHint: 240,
	})
	if err != nil {
		t.Fatal(err)
	}
	restrictedItem, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-archive", Path: "/archive/private.mkv", Title: "Private Item",
		Container: "mkv", Codec: "h264", ContentFingerprint: "fp-fam-restricted", DurationSecondsHint: 3000,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Alex + Mia watched movieWatchedMulti (not loved).
	if _, err := st.SetItemWatched(ctx, mia.ID, ItemTarget{MediaID: movieWatchedMulti.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetItemWatched(ctx, alex.ID, ItemTarget{MediaID: movieWatchedMulti.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}
	// Alex listened to audioItem.
	if _, err := st.SetItemWatched(ctx, alex.ID, ItemTarget{MediaID: audioItem.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}
	// Sam rated movieLoved >= 4 (loved), and Alex watched restrictedItem.
	if err := st.SetItemRating(ctx, sam.ID, ItemTarget{MediaID: movieLoved.ID}, 5, revealed); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetItemWatched(ctx, alex.ID, ItemTarget{MediaID: restrictedItem.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemFavorite(ctx, sam.ID, ItemTarget{MediaID: restrictedItem.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}

	// Set deterministic recency timestamps: movieLoved (3000) > audioItem (2000) > movieWatchedMulti (1000/900).
	for _, stmt := range []struct {
		q    string
		args []any
	}{
		{`UPDATE item_rating SET rated_at_ms = 3000 WHERE target_id = ?`, []any{movieLoved.ID}},
		{`UPDATE playback_progress SET updated_at_ms = 2000, last_played_at_ms = 2000 WHERE media_id = ?`, []any{audioItem.ID}},
		{`UPDATE playback_progress SET updated_at_ms = 1000, last_played_at_ms = 1000 WHERE media_id = ? AND profile_id = ?`, []any{movieWatchedMulti.ID, alex.ID}},
		{`UPDATE playback_progress SET updated_at_ms = 900, last_played_at_ms = 900 WHERE media_id = ? AND profile_id = ?`, []any{movieWatchedMulti.ID, mia.ID}},
	} {
		if _, err := st.eventsW.ExecContext(ctx, stmt.q, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}

	// Query as profile-default with Revealed: true -> restrictedItem MUST NOT appear!
	items, err := st.SourceItems(ctx, revealed, SourceQuery{
		Kind:      "family-enjoying",
		ProfileID: "profile-default",
		Limit:     20,
	})
	if err != nil {
		t.Fatalf("SourceItems(family-enjoying): %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("got %d items %+v, want 3 (restricted item excluded)", len(items), items)
	}
	if items[0].ID != movieLoved.ID || items[0].Subtitle["en"] != "Loved by Sam" {
		t.Fatalf("items[0] = %+v, want Loved Movie with 'Loved by Sam'", items[0])
	}
	if items[1].ID != audioItem.ID || items[1].Subtitle["en"] != "Listened by Alex" {
		t.Fatalf("items[1] = %+v, want Audio Track with 'Listened by Alex'", items[1])
	}
	if items[2].ID != movieWatchedMulti.ID || items[2].Subtitle["en"] != "Watched by Alex +1" {
		t.Fatalf("items[2] = %+v, want Watched Multi with 'Watched by Alex +1'", items[2])
	}
}

func TestHouseholdWatchedSummaryAndProfileAvatars(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	revealed := LibraryFilter{AllLibraries: true, Revealed: true}
	now := time.Date(2026, 12, 15, 16, 0, 0, 0, time.UTC)

	// Fast empty summary when nobody is opted in.
	empty, err := st.HouseholdWatchedSummary(ctx, "profile-default", revealed)
	if err != nil {
		t.Fatal(err)
	}
	if empty.Enabled || len(empty.ByMedia) != 0 || len(empty.ByEntity) != 0 {
		t.Fatalf("empty summary = %+v, want disabled and empty maps", empty)
	}

	alex, err := st.CreateProfile(ctx, "Alex", ProfileAdult, revealed)
	if err != nil {
		t.Fatal(err)
	}
	sam, err := st.CreateProfile(ctx, "Sam", ProfileAdult, revealed)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetShareWatchActivity(ctx, alex.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetShareWatchActivity(ctx, sam.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetClientPref(ctx, alex.ID, ProfileAvatarPrefKey, "fox.0", now); err != nil {
		t.Fatal(err)
	}
	version, err := st.SetProfilePicture(ctx, sam.ID, []byte{0xff, 0xd8, 0xff, 0xd9}, now)
	if err != nil {
		t.Fatal(err)
	}

	show := Entity{ID: "sum-show", LibraryID: "library-local", Kind: "series", Title: "Summary Show"}
	season := Entity{ID: "sum-season", LibraryID: "library-local", Kind: "season", Title: "Season 1"}
	if err := st.UpsertEntity(ctx, show); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntity(ctx, season); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: season.ID, Name: "season-of", ToEntityID: show.ID,
	}); err != nil {
		t.Fatal(err)
	}
	ep, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/sum/ep1.mkv", Title: "Episode 1",
		Container: "mkv", Codec: "h264", ContentFingerprint: "fp-sum-ep1", DurationSecondsHint: 2400,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: season.ID, Name: "contains", ToMediaID: ep.ID,
	}); err != nil {
		t.Fatal(err)
	}

	restrictedMedia, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-archive", Path: "/archive/sum-secret.mkv", Title: "Secret Summary",
		Container: "mkv", Codec: "h264", ContentFingerprint: "fp-sum-secret", DurationSecondsHint: 1200,
	})
	if err != nil {
		t.Fatal(err)
	}
	restrictedEntity := Entity{ID: "sum-restricted-entity", LibraryID: "library-archive", Kind: "series", Title: "Secret Series"}
	if err := st.UpsertEntity(ctx, restrictedEntity); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertEntityRelation(ctx, EntityRelation{
		FromEntityID: restrictedEntity.ID, Name: "contains", ToMediaID: restrictedMedia.ID,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := st.SetItemWatched(ctx, alex.ID, ItemTarget{MediaID: ep.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemFavorite(ctx, sam.ID, ItemTarget{EntityID: show.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetItemWatched(ctx, alex.ID, ItemTarget{MediaID: restrictedMedia.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemFavorite(ctx, sam.ID, ItemTarget{EntityID: restrictedEntity.ID}, true, revealed); err != nil {
		t.Fatal(err)
	}

	summary, err := st.HouseholdWatchedSummary(ctx, "profile-default", revealed)
	if err != nil {
		t.Fatalf("HouseholdWatchedSummary: %v", err)
	}
	if !summary.Enabled {
		t.Fatalf("summary.Enabled = false, want true")
	}
	epViewers := summary.ByMedia[ep.ID]
	if len(epViewers) != 1 || epViewers[0].ProfileID != alex.ID || epViewers[0].Avatar != "fox.0" {
		t.Fatalf("ByMedia[ep] = %+v, want Alex with avatar fox.0", epViewers)
	}
	showViewers := summary.ByEntity[show.ID]
	if len(showViewers) != 2 {
		t.Fatalf("ByEntity[show] = %+v, want 2 viewers (Alex + Sam)", showViewers)
	}
	var sawSam bool
	for _, v := range showViewers {
		if v.ProfileID == sam.ID {
			sawSam = true
			if v.PictureURL != ProfilePictureURL(sam.ID, version) {
				t.Fatalf("Sam PictureURL = %q, want %q", v.PictureURL, ProfilePictureURL(sam.ID, version))
			}
		}
	}
	if !sawSam {
		t.Fatalf("ByEntity[show] missing Sam: %+v", showViewers)
	}
	if _, leaked := summary.ByMedia[restrictedMedia.ID]; leaked {
		t.Fatalf("summary.ByMedia leaked restricted media")
	}
	if _, leaked := summary.ByEntity[restrictedEntity.ID]; leaked {
		t.Fatalf("summary.ByEntity leaked restricted entity")
	}
}
