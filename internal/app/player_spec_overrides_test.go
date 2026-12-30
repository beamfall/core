package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playerspec"
	"github.com/beamfall/core/internal/store"
)

func overrideSeconds(v int) *int { return &v }

// offlinePlayerSpec asks POST /api/player-spec/resolve for the spec an
// offline pack would carry now, with the Profile's user layer beside it.
func offlinePlayerSpec(t *testing.T, beamfall *App, mediaID store.MediaID) playback.ResolvePlayerSpecResponse {
	t.Helper()
	body, err := json.Marshal(map[string]any{"mediaID": string(mediaID), "offline": true})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/player-spec/resolve", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	authorizePlayerSpecManager(req)
	rec := httptest.NewRecorder()
	beamfall.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("player-spec/resolve HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var resp playback.ResolvePlayerSpecResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

// filmSpec resolves a film with no plugin through the production source for
// one Profile.
func filmSpec(t *testing.T, beamfall *App, profileID store.ProfileID) playerspec.ResolvedPlayerSpec {
	t.Helper()
	film := store.Media{ID: "media-film", Class: store.MediaClassVideo}
	layers := newPlayerSpecSource(beamfall.store, nil)(t.Context(), auth.Scope{ProfileID: profileID}, film)
	return playerspec.Resolve(playerspec.Input{
		MediaClass: layers.MediaClass, User: layers.User, UserOverrides: layers.UserOverrides,
		Policy: playerspec.Policy{AutoplayAllowed: true}, Facts: playerspec.Facts{HasVideo: true},
	}).Spec
}

// TestProfileOverrideShapesOnlyItsSpecAndProfile covers CORE-3876 criterion
// (b): "podcasts skip 10/45" for one Profile changes that Profile's podcast
// spec only. Films and other Profiles are unchanged, the offline-pack spec
// keeps its digest, and the refreshed user layer carries the change, so a pack
// picks it up with no media download.
func TestProfileOverrideShapesOnlyItsSpecAndProfile(t *testing.T) {
	t.Parallel()
	beamfall, mediaID := playerSpecItem(t)
	ctx := t.Context()
	podcastBefore := playerSpecFromPlaybackInfo(t, beamfall, mediaID)
	offlineBefore := offlinePlayerSpec(t, beamfall, mediaID)
	filmBefore := filmSpec(t, beamfall, "profile-default")
	if offlineBefore.UserLayer == nil || offlineBefore.UserLayer.Skip != nil {
		t.Fatalf("offline user layer before = %+v, want an empty layer", offlineBefore.UserLayer)
	}

	if err := beamfall.store.SetPlayerSpecOverride(ctx, store.PlayerSpecOverride{
		ProfileID: "profile-default", PluginID: podcastBefore.Ref.PluginID, SpecID: podcastBefore.Ref.SpecID,
		SkipBack: overrideSeconds(10), SkipForward: overrideSeconds(45),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	podcast := playerSpecFromPlaybackInfo(t, beamfall, mediaID)
	if podcast.Skip.Back != 10 || podcast.Skip.Forward != 45 || podcast.Ref.Digest == podcastBefore.Ref.Digest {
		t.Fatalf("podcast skip = %+v digest %q, want 10/45 under a new digest", podcast.Skip, podcast.Ref.Digest)
	}
	if film := filmSpec(t, beamfall, "profile-default"); film.Ref != filmBefore.Ref || film.Skip != filmBefore.Skip {
		t.Fatalf("film = %+v %+v, want it unchanged", film.Ref, film.Skip)
	}
	media, err := beamfall.store.Media(ctx, mediaID, store.LibraryFilter{AllLibraries: true, Revealed: true})
	if err != nil {
		t.Fatal(err)
	}
	other := newPlayerSpecSource(beamfall.store, nil)(ctx, auth.Scope{ProfileID: "profile-managed"}, media)
	if other.UserOverrides != nil || other.User.Skip != nil {
		t.Fatalf("another Profile's user layers = %+v %+v, want none", other.User, other.UserOverrides)
	}

	offline := offlinePlayerSpec(t, beamfall, mediaID)
	if offline.PlayerSpec.Ref.Digest != offlineBefore.PlayerSpec.Ref.Digest {
		t.Fatalf("offline digest = %q, want the pack's %q: a user change must not re-key the pack", offline.PlayerSpec.Ref.Digest, offlineBefore.PlayerSpec.Ref.Digest)
	}
	if u := offline.UserLayer; u == nil || u.Skip == nil || *u.Skip.Back != 10 || *u.Skip.Forward != 45 {
		t.Fatalf("offline user layer = %+v, want the 10/45 override to apply locally", u)
	}

	// A Library change does re-key the pack spec: a client that compares
	// digests on reconnect swaps the spec in place.
	if err := beamfall.store.SetLibraryPlaybackOverride(ctx, store.LibraryPlaybackOverride{
		LibraryID: media.LibraryID, SkipBack: overrideSeconds(20),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	refreshed := offlinePlayerSpec(t, beamfall, mediaID)
	if refreshed.PlayerSpec.Ref.Digest == offlineBefore.PlayerSpec.Ref.Digest || refreshed.PlayerSpec.Skip.Back != 20 {
		t.Fatalf("offline spec after a Library change = %+v %+v, want skip back 20 under a new digest", refreshed.PlayerSpec.Ref, refreshed.PlayerSpec.Skip)
	}
	if online := playerSpecFromPlaybackInfo(t, beamfall, mediaID); online.Skip.Back != 10 || online.Skip.Forward != 45 {
		t.Fatalf("online skip = %+v, want the Profile's 10/45 over the Library's 20", online.Skip)
	}
}

// originatorPlayerSpecStore records which Profile's overrides were read.
type originatorPlayerSpecStore struct {
	fakePlayerSpecStore
	originator store.ProfileID
	asked      *[]store.ProfileID
	kind       store.ProfileKind
	profileErr error
}

func (f originatorPlayerSpecStore) Profile(_ context.Context, id store.ProfileID) (store.Profile, error) {
	kind := f.kind
	if kind == "" {
		kind = store.ProfileAdult
	}
	return store.Profile{ID: id, Kind: kind}, f.profileErr
}

func (f originatorPlayerSpecStore) ActiveGrantOriginatorForSession(context.Context, store.SessionID, store.MediaID, time.Time) (store.ProfileID, bool) {
	return f.originator, f.originator != ""
}

func (f originatorPlayerSpecStore) PlayerSpecOverrides(_ context.Context, id store.ProfileID) ([]store.PlayerSpecOverride, error) {
	*f.asked = append(*f.asked, id)
	return []store.PlayerSpecOverride{{ProfileID: id, SpecID: "video", SkipForward: overrideSeconds(60)}}, nil
}

// TestPlayerDisplayUsesTheOriginatorsOverrides covers ADR-0240 D5: on a
// player display the user layer is the originator Profile's, and a walk-up
// play with no originator gets none.
func TestPlayerDisplayUsesTheOriginatorsOverrides(t *testing.T) {
	t.Parallel()
	media := store.Media{ID: "media-film", Class: store.MediaClassVideo}
	display := auth.Scope{ProfileID: "profile-player", PlayerProfileID: "profile-player", SessionID: "session-display"}

	var asked []store.ProfileID
	st := originatorPlayerSpecStore{originator: "profile-alice", asked: &asked}
	layers := newPlayerSpecSource(st, nil)(t.Context(), display, media)
	if len(asked) != 1 || asked[0] != "profile-alice" {
		t.Fatalf("overrides read for %v, want the originator profile-alice", asked)
	}
	if o := layers.UserOverrides[playerspec.SpecKey{SpecID: "video"}]; o.Skip == nil || *o.Skip.Forward != 60 {
		t.Fatalf("user overrides = %+v, want the originator's", layers.UserOverrides)
	}

	if layers.UserManaged {
		t.Fatal("a standard originator marked the user layer managed")
	}
	child := originatorPlayerSpecStore{originator: "profile-kid", asked: &asked, kind: store.ProfileManaged}
	if !newPlayerSpecSource(child, nil)(t.Context(), display, media).UserManaged {
		t.Fatal("a managed originator on a display must carry the managed clamp")
	}
	unreadable := originatorPlayerSpecStore{originator: "profile-kid", asked: &asked, profileErr: errors.New("boom")}
	if !newPlayerSpecSource(unreadable, nil)(t.Context(), display, media).UserManaged {
		t.Fatal("an unreadable originator must fail closed to the managed clamp")
	}

	asked = nil
	walkUp := originatorPlayerSpecStore{asked: &asked}
	layers = newPlayerSpecSource(walkUp, nil)(t.Context(), display, media)
	if len(asked) != 0 || layers.UserOverrides != nil {
		t.Fatalf("walk-up read overrides for %v (%+v), want none", asked, layers.UserOverrides)
	}
}

// TestMigratedSkipIntervalReachesVideoSpecs covers criterion (c) end to end:
// the video-stage row a legacy skip interval migrates into shapes a film and
// leaves the podcast's audio spec alone.
func TestMigratedSkipIntervalReachesVideoSpecs(t *testing.T) {
	t.Parallel()
	beamfall, mediaID := playerSpecItem(t)
	if err := beamfall.store.SetPlayerSpecOverride(t.Context(), store.PlayerSpecOverride{
		ProfileID: "profile-default", SpecID: store.PlayerSpecVideoStageSpecID,
		SkipBack: overrideSeconds(30), SkipForward: overrideSeconds(30),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if film := filmSpec(t, beamfall, "profile-default"); film.Skip.Back != 30 || film.Skip.Forward != 30 {
		t.Fatalf("film skip = %+v, want the migrated 30/30", film.Skip)
	}
	if podcast := playerSpecFromPlaybackInfo(t, beamfall, mediaID); podcast.Skip.Back != 15 || podcast.Skip.Forward != 30 {
		t.Fatalf("podcast skip = %+v, want its own 15/30", podcast.Skip)
	}
}
