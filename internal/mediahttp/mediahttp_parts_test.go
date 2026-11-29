package mediahttp

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/playback/sessiontest"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

// partTimelineTranscoder reports sub-second runtimes per path, as ffprobe does.
type partTimelineTranscoder struct {
	fakeHLSTranscoder
	durations map[string]float64
}

func (f partTimelineTranscoder) Probe(_ context.Context, path string) (ffmpeg.Probe, error) {
	seconds := f.durations[path]
	return ffmpeg.Probe{DurationSeconds: int(math.Round(seconds)), ExactDurationSeconds: seconds}, nil
}

// TestDirectStreamsPartBySelector covers CORE-3636: when every Part of a
// multi-file book provably direct-plays, playbackInfo times the Parts on one
// timeline and the direct route streams a later Part through its selector
// under the primary stream's grant, refusing any selector that does not name
// a Part of the granted Media and Version. That grant carries the Parts flag,
// binds the Version's primary file and outlives the whole book; Parts carry
// their own type and are opened from the Library root.
func TestDirectStreamsPartBySelector(t *testing.T) {
	f := newPartBookFixture(t)
	bodies, durations := f.bodies, f.durations
	media, scope, now := f.media, f.scope, f.now
	selectors, tokens, clock := f.selectors, f.tokens, f.clock

	resp := f.playbackInfo(t, media, f.allCodecs)
	if resp.Decision != "direct-play" || len(resp.Streams) == 0 || len(resp.Parts) != 3 {
		t.Fatalf("playbackInfo = %s with %d streams and %d Parts, want direct-play of 3 Parts", resp.Decision, len(resp.Streams), len(resp.Parts))
	}
	// The timeline, and so the grant, runs the length of every Part.
	if resp.Timeline.DurationSeconds != 4513 {
		t.Fatalf("timeline duration = %d, want the Parts' summed 4513s", resp.Timeline.DurationSeconds)
	}
	if want := now().Add(2 * 4513 * time.Second).Format(time.RFC3339); resp.Streams[0].ExpiresAt != want {
		t.Fatalf("direct stream expiry = %s, want %s (twice the book)", resp.Streams[0].ExpiresAt, want)
	}
	wantStarts := []float64{0, 1801.25, 3600.75}
	for i, part := range resp.Parts {
		if part.DurationSeconds == nil || *part.DurationSeconds != durations[i] || part.StartSeconds == nil || *part.StartSeconds != wantStarts[i] {
			t.Fatalf("Part %d timeline = %v/%v, want duration %v start %v", i, part.DurationSeconds, part.StartSeconds, durations[i], wantStarts[i])
		}
	}

	get := f.get
	streamURL := resp.Streams[0].URL
	if rec := get(streamURL, ""); rec.Code != http.StatusOK || rec.Body.String() != bodies[0] {
		t.Fatalf("primary stream = %d %q, want Part 1 bytes", rec.Code, rec.Body.String())
	}
	if rec := get(streamURL+"/parts/"+resp.Parts[2].Selector, ""); rec.Code != http.StatusOK || rec.Body.String() != bodies[2] {
		t.Fatalf("Part 3 = %d %q, want Part 3 bytes", rec.Code, rec.Body.String())
	} else if ct := rec.Header().Get("Content-Type"); ct != "audio/flac" {
		t.Fatalf("Part 3 Content-Type = %q, want its own audio/flac, not the Media row's container", ct)
	}
	if rec := get(streamURL+"/parts/"+resp.Parts[2].Selector, "bytes=5-9"); rec.Code != http.StatusPartialContent || rec.Body.String() != "three" {
		t.Fatalf("Part 3 range = %d %q, want 206 \"three\"", rec.Code, rec.Body.String())
	}

	expiry := now().Add(time.Hour)
	refused := map[string]string{
		"cross-Media selector":   selectors.Mint(f.other.ID, scope.ProfileID, "", 0, expiry),
		"other Version selector": selectors.Mint(media.ID, scope.ProfileID, "abridged", 2, expiry),
		"absent Part selector":   selectors.Mint(media.ID, scope.ProfileID, "", 7, expiry),
		"other Profile selector": selectors.Mint(media.ID, "profile-someone-else", "", 2, expiry),
		"expired selector":       selectors.Mint(media.ID, scope.ProfileID, "", 2, now().Add(-time.Second)),
		"foreign-key selector":   playback.NewSelectorService([]byte("another key"), clock).Mint(media.ID, scope.ProfileID, "", 2, expiry),
		"garbage selector":       "not-a-selector",
		"nested selector path":   resp.Parts[2].Selector + "/extra",
	}
	for name, selector := range refused {
		rec := get(streamURL+"/parts/"+selector, "")
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "bytes") {
			t.Fatalf("%s = %d %q, want 404 without bytes", name, rec.Code, rec.Body.String())
		}
	}
	if rec := get(streamURL+"/parts/", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("empty selector = %d, want 404", rec.Code)
	}
	// The selector rides on the primary stream's grant: no valid token, no Part.
	if rec := get("/api/media/direct/not-a-token/parts/"+resp.Parts[2].Selector, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("Part with invalid token = %d %q, want 401", rec.Code, rec.Body.String())
	}
	// Without the selector service wired, Part requests fail closed.
	bare := NewHandler(f.store, f.auth, tokens, artwork.NewService(f.store, nil, t.TempDir()), f.sessions)
	rec := httptest.NewRecorder()
	bare.Direct(rec, httptest.NewRequest(http.MethodGet, streamURL+"/parts/"+resp.Parts[2].Selector, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("Part without selector service = %d, want 404", rec.Code)
	}
	// A grant bound to the Version's primary file but without the Parts flag
	// serves the primary and no Part: only a decision that proved every Part
	// direct-plays may stream them.
	for name, grant := range map[string]streamtoken.Grant{
		"unbound":       {},
		"no Parts flag": {FileFingerprint: f.files[0].ContentFingerprint},
	} {
		grant.Target, grant.MediaID, grant.DeviceID = streamtoken.TargetMediaDirect, media.ID, scope.DeviceID
		grant.SessionID, grant.ProfileID, grant.ExpiresAt = scope.SessionID, scope.ProfileID, now().Add(time.Hour)
		token, err := tokens.Issue(t.Context(), grant)
		if err != nil {
			t.Fatal(err)
		}
		if rec := get("/api/media/direct/"+token, ""); rec.Code != http.StatusOK {
			t.Fatalf("%s primary = %d, want 200", name, rec.Code)
		}
		if rec := get("/api/media/direct/"+token+"/parts/"+resp.Parts[2].Selector, ""); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "bytes") {
			t.Fatalf("Part under a grant %s = %d %q, want 404", name, rec.Code, rec.Body.String())
		}
	}

	// Two hours on, past the old one-hour default but inside the book, the
	// last Part still plays.
	f.advance(2 * time.Hour)
	if rec := get(streamURL+"/parts/"+resp.Parts[2].Selector, ""); rec.Code != http.StatusOK || rec.Body.String() != bodies[2] {
		t.Fatalf("Part 3 two hours in = %d %q, want Part 3 bytes", rec.Code, rec.Body.String())
	}

	// The Part is opened from the Library root: a book directory swapped for
	// a link out of the Library serves nothing, even where a same-named file
	// waits at the link's target.
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, f.names[2]), []byte("outside the library"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.bookDir, f.bookDir+" moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, f.bookDir); err != nil {
		t.Fatal(err)
	}
	if rec := get(streamURL+"/parts/"+resp.Parts[2].Selector, ""); rec.Code < http.StatusBadRequest || strings.Contains(rec.Body.String(), "outside") {
		t.Fatalf("Part through a swapped directory = %d %q, want a refusal without bytes", rec.Code, rec.Body.String())
	}
}

// TestPartsFallBackToThePrimaryUnlessEveryPartProvablyDirectPlays covers
// CORE-3636: a book whose Parts cannot all be shown to direct-play keeps the
// pre-Part shape: the primary file's own timeline and credential lifetime
// (not the whole book's, which the Media row records), no Part timing, and a
// grant bound to the primary file that the Part route refuses.
func TestPartsFallBackToThePrimaryUnlessEveryPartProvablyDirectPlays(t *testing.T) {
	f := newPartBookFixture(t)
	mp3Only := playback.CapabilityProfile{
		Client: "beamfall-test", Containers: []string{"mp3", "flac"},
		AudioCodecs: []playback.AudioCodecCap{{Codec: "mp3", MaxChannels: 2}},
	}
	noInventory, _ := f.importBook(t, "Uninventoried Book", [][]store.MediaFileStream{f.streams[0], nil, f.streams[2]})
	cases := map[string]struct {
		media   store.Media
		profile playback.CapabilityProfile
	}{
		// The flac Part's own codec is outside the client's envelope.
		"a Part the client cannot direct-play": {f.media, mp3Only},
		// A later Part with no recorded streams never borrows the primary's.
		"a Part without its own stream inventory": {noInventory, f.allCodecs},
		// No Part direct-plays: the Version transcodes from the primary.
		"a transcode": {f.media, playback.CapabilityProfile{Client: "beamfall-test", Containers: []string{"mp4"}, AudioCodecs: []playback.AudioCodecCap{{Codec: "aac", MaxChannels: 2}}}},
	}
	for name, tc := range cases {
		resp := f.playbackInfo(t, tc.media, tc.profile)
		if len(resp.Streams) == 0 {
			t.Fatalf("%s: playbackInfo = %s without streams", name, resp.Decision)
		}
		if tc.media.DurationSeconds != 4513 {
			t.Fatalf("%s: Media runtime = %d, want the book's summed 4513s", name, tc.media.DurationSeconds)
		}
		if resp.Timeline.DurationSeconds != 1802 {
			t.Fatalf("%s: timeline = %d, want the primary Part's own 1801.25s rounded up", name, resp.Timeline.DurationSeconds)
		}
		if want := f.now().Add(2 * 1802 * time.Second).Format(time.RFC3339); resp.Streams[0].ExpiresAt != want {
			t.Fatalf("%s: stream expiry = %s, want twice the primary Part's runtime %s", name, resp.Streams[0].ExpiresAt, want)
		}
		if len(resp.Parts) != 3 {
			t.Fatalf("%s: %d Parts, want the 3 listed as before", name, len(resp.Parts))
		}
		for i, part := range resp.Parts {
			if part.DurationSeconds != nil || part.StartSeconds != nil {
				t.Fatalf("%s: Part %d timed %v/%v, want no Part timing", name, i, part.DurationSeconds, part.StartSeconds)
			}
		}
		if resp.Decision != "direct-play" {
			continue
		}
		if rec := f.get(resp.Streams[0].URL, ""); rec.Code != http.StatusOK {
			t.Fatalf("%s: primary = %d, want 200", name, rec.Code)
		}
		if rec := f.get(resp.Streams[0].URL+"/parts/"+resp.Parts[1].Selector, ""); rec.Code != http.StatusNotFound {
			t.Fatalf("%s: Part under the fallback grant = %d, want 404", name, rec.Code)
		}
	}
	if resp := f.playbackInfo(t, f.media, mp3Only); resp.Decision != "direct-play" {
		t.Fatalf("mp3-only playbackInfo = %s, want direct play of the primary", resp.Decision)
	}

	// An encrypted Library never offers Parts, and the Part route refuses
	// them there even under a grant minted before the Library was encrypted.
	resp := f.playbackInfo(t, f.media, f.allCodecs)
	if len(resp.Parts) != 3 || resp.Parts[2].DurationSeconds == nil {
		t.Fatalf("unencrypted playbackInfo Parts = %v, want timed Parts", resp.Parts)
	}
	if err := f.store.SetLibraryBacking(t.Context(), "library-local", false, true); err != nil {
		t.Fatal(err)
	}
	f.handler.SetEncryptedBytes(&fakeEncryptedByteDecryptor{body: []byte("decrypted")})
	if rec := f.get(resp.Streams[0].URL+"/parts/"+resp.Parts[2].Selector, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("Part in an encrypted Library = %d %q, want 404", rec.Code, rec.Body.String())
	}
	// A walk-up Player display, so the decision persists a player grant.
	player, err := f.store.CreateProfile(t.Context(), "Lounge", store.ProfilePlayer, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetPlayerWalkUp(t.Context(), player.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := f.store.EnrollDevice(t.Context(),
		store.Device{ID: "device-lounge", Name: "Lounge TV", Role: store.DeviceRoleViewer, Surface: store.DeviceSurfaceTVOSViewer,
			SecretHash: store.HashDeviceSecret("lounge-secret"), PlayerProfileID: player.ID, PlayerBindingGeneration: 1},
		store.Session{ID: "session-lounge", DeviceID: "device-lounge", ProfileID: player.ID, ExpiresAt: time.Now().Add(24 * time.Hour)},
	); err != nil {
		t.Fatal(err)
	}
	display, err := f.auth.Scope(t.Context(), "session-lounge")
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := f.info.Info(t.Context(), display, playback.InfoRequest{MediaID: string(f.media.ID), CapabilityProfile: f.allCodecs})
	if err != nil {
		t.Fatal(err)
	}
	// No file in an encrypted Library is probed, so the primary Part's own
	// runtime is unknown: its timeline says so, and the book runtime only
	// bounds its credential's lifetime, the persisted player grant's included.
	if encrypted.Timeline.DurationSeconds != 0 || len(encrypted.Streams) == 0 {
		t.Fatalf("encrypted timeline = %d with %d streams, want unknown", encrypted.Timeline.DurationSeconds, len(encrypted.Streams))
	}
	want := f.now().Add(2 * 4513 * time.Second)
	if encrypted.Streams[0].ExpiresAt != want.Format(time.RFC3339) {
		t.Fatalf("encrypted stream expiry = %s, want the book-bounded %s", encrypted.Streams[0].ExpiresAt, want.Format(time.RFC3339))
	}
	if grant, ok, err := f.store.PlaybackGrant(t.Context(), encrypted.GrantID); err != nil || !ok || !grant.ExpiresAt.Equal(want) {
		t.Fatalf("player grant = %+v, %v, %v, want one expiring with its stream at %s", grant, ok, err, want)
	}
	for i, part := range encrypted.Parts {
		if part.DurationSeconds != nil {
			t.Fatalf("encrypted Library Part %d timed %v, want no Part timing", i, *part.DurationSeconds)
		}
	}
}

// TestPartsFallbackGrantStaysBoundToThePrimaryFile covers CORE-3636: the
// primary-only grant of a multi-Part Version binds the negotiated primary
// file, without the Parts flag, so once that file goes missing its URL
// refuses rather than following PrimaryMediaFile to a later Part this
// decision never judged.
func TestPartsFallbackGrantStaysBoundToThePrimaryFile(t *testing.T) {
	f := newPartBookFixture(t)
	mp3Only := playback.CapabilityProfile{
		Client: "beamfall-test", Containers: []string{"mp3", "flac"},
		AudioCodecs: []playback.AudioCodecCap{{Codec: "mp3", MaxChannels: 2}},
	}
	resp := f.playbackInfo(t, f.media, mp3Only)
	if resp.Decision != "direct-play" || len(resp.Streams) == 0 || resp.Parts[2].DurationSeconds != nil {
		t.Fatalf("playbackInfo = %s with Parts %v, want primary-only direct play", resp.Decision, resp.Parts)
	}
	grant, err := f.tokens.UnverifiedGrant(resp.Streams[0].Token, streamtoken.TargetMediaDirect)
	if err != nil {
		t.Fatal(err)
	}
	if grant.FileFingerprint != f.files[0].ContentFingerprint || grant.Parts {
		t.Fatalf("fallback grant binds %q with Parts %v, want the primary %q without Parts", grant.FileFingerprint, grant.Parts, f.files[0].ContentFingerprint)
	}
	// The Version stays multi-Part with its later Parts missing: the primary
	// alone is timed on its own runtime and its grant stays bound to it.
	for _, file := range f.files[1:] {
		if err := f.store.MarkMediaFileMissing(t.Context(), "library-local", file.Path); err != nil {
			t.Fatal(err)
		}
	}
	alone := f.playbackInfo(t, f.media, f.allCodecs)
	if alone.Decision != "direct-play" || len(alone.Streams) == 0 || alone.Timeline.DurationSeconds != 1802 {
		t.Fatalf("primary-only playbackInfo = %s with timeline %d, want direct play on the primary's own 1802s", alone.Decision, alone.Timeline.DurationSeconds)
	}
	if grant, err := f.tokens.UnverifiedGrant(alone.Streams[0].Token, streamtoken.TargetMediaDirect); err != nil || grant.FileFingerprint != f.files[0].ContentFingerprint || grant.Parts {
		t.Fatalf("primary-only grant = %+v, %v, want the primary %q without Parts", grant, err, f.files[0].ContentFingerprint)
	}
	if err := f.store.MarkMediaFileMissing(t.Context(), "library-local", f.files[0].Path); err != nil {
		t.Fatal(err)
	}
	if rec := f.get(resp.Streams[0].URL, ""); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), f.bodies[1]) {
		t.Fatalf("fallback URL after its file went missing = %d %q, want 404 without a later Part's bytes", rec.Code, rec.Body.String())
	}
}

// TestVideoPartsWithASelectedSubtitleFallBackToThePrimary covers CORE-3636:
// a video whose viewer selected a subtitle track keeps the primary-only
// shape, even where the client renders that track and every Part would
// otherwise direct-play, and so does one with a later Part lacking its own
// stream inventory.
func TestVideoPartsWithASelectedSubtitleFallBackToThePrimary(t *testing.T) {
	f := newPartBookFixture(t)
	inventory := []store.MediaFileStream{
		{Index: 0, Type: "video", Codec: "h264"},
		{Index: 1, Type: "audio", Codec: "aac", Channels: 2},
		{Index: 2, Type: "subtitle", Codec: "subrip"},
	}
	film, _ := f.importParts(t, "Long Film", store.MediaClassVideo, "matroska", "h264",
		[]string{"Part 1.mkv", "Part 2.mkv", "Part 3.mkv"}, [][]store.MediaFileStream{inventory, inventory, inventory})
	profile := playback.CapabilityProfile{
		Client: "beamfall-test", Containers: []string{"matroska", "mkv"},
		VideoCodecs:     []playback.VideoCodecCap{{Codec: "h264"}},
		AudioCodecs:     []playback.AudioCodecCap{{Codec: "aac", MaxChannels: 2}},
		SubtitleFormats: []string{"subrip"},
	}
	info := func(subtitle *int) playback.InfoResponse {
		t.Helper()
		resp, err := f.info.Info(t.Context(), f.scope, playback.InfoRequest{MediaID: string(film.ID), CapabilityProfile: profile, SelectedSubtitleIndex: subtitle})
		if err != nil {
			t.Fatal(err)
		}
		if resp.Decision != "direct-play" || len(resp.Parts) != 3 {
			t.Fatalf("playbackInfo = %s with %d Parts, want direct play listing 3 Parts", resp.Decision, len(resp.Parts))
		}
		return resp
	}
	if resp := info(nil); resp.Parts[2].DurationSeconds == nil {
		t.Fatal("Parts untimed without a subtitle, want every Part delivered")
	}
	subtitle := 2
	resp := info(&subtitle)
	for i, part := range resp.Parts {
		if part.DurationSeconds != nil {
			t.Fatalf("Part %d timed %v with a subtitle selected, want no Part timing", i, *part.DurationSeconds)
		}
	}
	if rec := f.get(resp.Streams[0].URL+"/parts/"+resp.Parts[1].Selector, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("Part with a subtitle selected = %d, want 404", rec.Code)
	}

	// A later video Part without its own inventory is never judged on the
	// primary's codec.
	film, _ = f.importParts(t, "Uninventoried Film", store.MediaClassVideo, "matroska", "h264",
		[]string{"Part 1.mkv", "Part 2.mkv", "Part 3.mkv"}, [][]store.MediaFileStream{inventory, nil, inventory})
	for i, part := range info(nil).Parts {
		if part.DurationSeconds != nil {
			t.Fatalf("uninventoried film Part %d timed %v, want no Part timing", i, *part.DurationSeconds)
		}
	}
}

// TestDirectMediaContentTypeMatroskaAudio covers CORE-3636: a Matroska audio
// file (.mka) is served as audio, whatever container the row records.
func TestDirectMediaContentTypeMatroskaAudio(t *testing.T) {
	for _, tc := range []struct{ container, path, want string }{
		{"matroska", "/m/a.mka", "audio/x-matroska"},
		{"", "/m/a.mka", "audio/x-matroska"},
		{"matroska,webm", "/m/a.MKA", "audio/x-matroska"},
		{"matroska", "/m/a.mkv", "video/x-matroska"},
		{"", "/m/a.mkv", "video/x-matroska"},
		{"matroska,webm", "/m/a.webm", "video/webm"},
	} {
		if got := directMediaContentType(tc.container, tc.path); got != tc.want {
			t.Errorf("directMediaContentType(%q, %q) = %q, want %q", tc.container, tc.path, got, tc.want)
		}
	}
}

// partBookFixture is a three-Part book (two mp3 Parts and a flac finale),
// each with its own recorded stream inventory, in an unencrypted Library.
type partBookFixture struct {
	store      *store.Store
	auth       *auth.Service
	tokens     *streamtoken.Service
	selectors  *playback.SelectorService
	sessions   *playback.Sessions
	info       *playback.Service
	handler    *Handler
	scope      auth.Scope
	clock      func() time.Time
	at         time.Time
	transcoder partTimelineTranscoder
	dir        string
	bookDir    string
	names      []string
	bodies     []string
	durations  []float64
	streams    [][]store.MediaFileStream
	media      store.Media
	files      []store.MediaFile
	other      store.Media
	allCodecs  playback.CapabilityProfile
}

func newPartBookFixture(t *testing.T) *partBookFixture {
	t.Helper()
	ctx := t.Context()
	f := &partBookFixture{
		store:     storetest.Open(t),
		dir:       t.TempDir(),
		names:     []string{"Part 1.mp3", "Part 2.mp3", "Part 3.flac"},
		bodies:    []string{"part one bytes", "part two bytes", "part three bytes, the finale"},
		durations: []float64{1801.25, 1799.5, 912.125},
		streams: [][]store.MediaFileStream{
			{{Index: 0, Type: "audio", Codec: "mp3", Channels: 2}},
			{{Index: 0, Type: "audio", Codec: "mp3", Channels: 2}},
			{{Index: 0, Type: "audio", Codec: "flac", Channels: 2}},
		},
		transcoder: partTimelineTranscoder{durations: map[string]float64{}},
		at:         time.Unix(100, 0).UTC(),
		allCodecs: playback.CapabilityProfile{
			Client: "beamfall-test", Containers: []string{"mp3", "flac"},
			AudioCodecs: []playback.AudioCodecCap{{Codec: "mp3", MaxChannels: 2}, {Codec: "flac", MaxChannels: 2}},
		},
	}
	f.clock = func() time.Time { return f.at }
	if err := f.store.SetLibraryRoots(ctx, "library-local", []string{f.dir}); err != nil {
		t.Fatal(err)
	}
	f.media, f.files = f.importBook(t, "Long Book", f.streams)
	f.bookDir = filepath.Join(f.dir, "Long Book")
	otherPath := filepath.Join(f.dir, "Other.mp3")
	if err := os.WriteFile(otherPath, []byte("other media bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	var err error
	f.other, _, err = f.store.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: otherPath, Title: "Other", Container: "mp3", Codec: "mp3",
		Class: store.MediaClassAudio, ContentFingerprint: "sha256:other-media",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.auth = auth.NewService(f.store)
	if f.scope, err = f.auth.Scope(ctx, "session-default"); err != nil {
		t.Fatal(err)
	}
	f.tokens = streamtoken.NewService([]byte("part-stream-test"), f.clock)
	f.selectors = playback.NewSelectorService([]byte("part-stream-test"), f.clock)
	f.sessions = sessiontest.New(t, f.transcoder, t.TempDir(), nil)
	f.info = playback.NewService(f.store, f.tokens, f.clock)
	f.info.SetSessions(f.sessions)
	f.info.SetSelector(f.selectors)
	f.handler = NewHandler(f.store, f.auth, f.tokens, artwork.NewService(f.store, nil, t.TempDir()), f.sessions)
	f.handler.SetSelectors(f.selectors)
	return f
}

// importBook writes and catalogs a three-Part audio book under title,
// recording streams[i] (nil for none) as Part i's own inventory.
func (f *partBookFixture) importBook(t *testing.T, title string, streams [][]store.MediaFileStream) (store.Media, []store.MediaFile) {
	t.Helper()
	return f.importParts(t, title, store.MediaClassAudio, "mp3", "mp3", f.names, streams)
}

// importParts writes and catalogs a three-Part Media of class under title,
// its row recording container and codec, with Part i named names[i] and
// recording streams[i] (nil for none) as its own inventory.
func (f *partBookFixture) importParts(t *testing.T, title string, class store.MediaClass, container, codec string, names []string, streams [][]store.MediaFileStream) (store.Media, []store.MediaFile) {
	t.Helper()
	ctx := t.Context()
	bookDir := filepath.Join(f.dir, title)
	if err := os.Mkdir(bookDir, 0o700); err != nil {
		t.Fatal(err)
	}
	var imported []store.ImportMediaFilePart
	for i, body := range f.bodies {
		path := filepath.Join(bookDir, names[i])
		// Another book's bytes differ, so its files are distinct content.
		if title != "Long Book" {
			body = title + ": " + body
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		fingerprint, err := store.SampleMediaFileContentChecked(ctx, path, nil)
		if err != nil {
			t.Fatal(err)
		}
		f.transcoder.durations[path] = f.durations[i]
		imported = append(imported, store.ImportMediaFilePart{SourceOrdinal: i + 1, File: store.ImportMediaFile{
			LibraryID: "library-local", Title: title, Class: class,
			Container: container, Codec: codec, Path: path, ContentFingerprint: fingerprint, Streams: streams[i],
			// The scan's runtime hints, which the store sums onto the Media row.
			DurationSecondsHint: int(math.Round(f.durations[i])),
		}})
	}
	media, files, err := f.store.ImportMediaFileParts(ctx, imported)
	if err != nil || len(files) != 3 {
		t.Fatalf("%s has %d Parts, error = %v", title, len(files), err)
	}
	return media, files
}

func (f *partBookFixture) now() time.Time { return f.at }

func (f *partBookFixture) advance(d time.Duration) { f.at = f.at.Add(d) }

func (f *partBookFixture) playbackInfo(t *testing.T, media store.Media, profile playback.CapabilityProfile) playback.InfoResponse {
	t.Helper()
	resp, err := f.info.Info(t.Context(), f.scope, playback.InfoRequest{MediaID: string(media.ID), CapabilityProfile: profile})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (f *partBookFixture) get(url, byteRange string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, url, nil)
	if byteRange != "" {
		req.Header.Set("Range", byteRange)
	}
	rec := httptest.NewRecorder()
	f.handler.Direct(rec, req)
	return rec
}
