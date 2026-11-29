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

// TestDirectStreamsPartBySelector covers CORE-3636: playbackInfo times each
// Part of a multi-file book on one timeline, and the direct route streams a
// later Part through its selector under the primary stream's grant, refusing
// any selector that does not name a Part of the granted Media and Version.
func TestDirectStreamsPartBySelector(t *testing.T) {
	ctx := t.Context()
	st := storetest.Open(t)
	dir := t.TempDir()
	bodies := []string{"part one bytes", "part two bytes", "part three bytes, the finale"}
	durations := []float64{1801.25, 1799.5, 912.125}
	transcoder := partTimelineTranscoder{durations: map[string]float64{}}
	var imported []store.ImportMediaFilePart
	for i, body := range bodies {
		path := filepath.Join(dir, "Part "+string(rune('1'+i))+".mp3")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		fingerprint, err := store.SampleMediaFileContentChecked(ctx, path, nil)
		if err != nil {
			t.Fatal(err)
		}
		transcoder.durations[path] = durations[i]
		imported = append(imported, store.ImportMediaFilePart{SourceOrdinal: i + 1, File: store.ImportMediaFile{
			LibraryID: "library-local", Title: "Long Book", Class: store.MediaClassAudio,
			Container: "mp3", Codec: "mp3", Path: path, ContentFingerprint: fingerprint,
		}})
	}
	media, files, err := st.ImportMediaFileParts(ctx, imported)
	if err != nil || len(files) != 3 {
		t.Fatalf("fixture has %d Parts, error = %v", len(files), err)
	}
	otherPath := filepath.Join(dir, "Other.mp3")
	if err := os.WriteFile(otherPath, []byte("other media bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	other, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID: "library-local", Path: otherPath, Title: "Other", Container: "mp3", Codec: "mp3",
		Class: store.MediaClassAudio, ContentFingerprint: "sha256:other-media",
	})
	if err != nil {
		t.Fatal(err)
	}

	authService := auth.NewService(st)
	scope, err := authService.Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(100, 0).UTC()
	clock := func() time.Time { return now }
	tokens := streamtoken.NewService([]byte("part-stream-test"), clock)
	selectors := playback.NewSelectorService([]byte("part-stream-test"), clock)
	sessions := sessiontest.New(t, transcoder, t.TempDir(), nil)
	info := playback.NewService(st, tokens, clock)
	info.SetSessions(sessions)
	info.SetSelector(selectors)
	resp, err := info.Info(ctx, scope, playback.InfoRequest{
		MediaID: string(media.ID),
		CapabilityProfile: playback.CapabilityProfile{
			Client: "beamfall-test", Containers: []string{"mp3"},
			AudioCodecs: []playback.AudioCodecCap{{Codec: "mp3", MaxChannels: 2}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Decision != "direct-play" || len(resp.Streams) == 0 || len(resp.Parts) != 3 {
		t.Fatalf("playbackInfo = %s with %d streams and %d Parts, want direct-play of 3 Parts", resp.Decision, len(resp.Streams), len(resp.Parts))
	}
	wantStarts := []float64{0, 1801.25, 3600.75}
	for i, part := range resp.Parts {
		if part.DurationSeconds == nil || *part.DurationSeconds != durations[i] || part.StartSeconds == nil || *part.StartSeconds != wantStarts[i] {
			t.Fatalf("Part %d timeline = %v/%v, want duration %v start %v", i, part.DurationSeconds, part.StartSeconds, durations[i], wantStarts[i])
		}
	}

	handler := NewHandler(st, authService, tokens, artwork.NewService(st, nil, t.TempDir()), sessions)
	handler.SetSelectors(selectors)
	get := func(url, byteRange string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, url, nil)
		if byteRange != "" {
			req.Header.Set("Range", byteRange)
		}
		rec := httptest.NewRecorder()
		handler.Direct(rec, req)
		return rec
	}
	streamURL := resp.Streams[0].URL
	if rec := get(streamURL, ""); rec.Code != http.StatusOK || rec.Body.String() != bodies[0] {
		t.Fatalf("primary stream = %d %q, want Part 1 bytes", rec.Code, rec.Body.String())
	}
	if rec := get(streamURL+"/parts/"+resp.Parts[2].Selector, ""); rec.Code != http.StatusOK || rec.Body.String() != bodies[2] {
		t.Fatalf("Part 3 = %d %q, want Part 3 bytes", rec.Code, rec.Body.String())
	}
	if rec := get(streamURL+"/parts/"+resp.Parts[2].Selector, "bytes=5-9"); rec.Code != http.StatusPartialContent || rec.Body.String() != "three" {
		t.Fatalf("Part 3 range = %d %q, want 206 \"three\"", rec.Code, rec.Body.String())
	}

	expiry := now.Add(time.Hour)
	refused := map[string]string{
		"cross-Media selector":   selectors.Mint(other.ID, scope.ProfileID, "", 0, expiry),
		"other Version selector": selectors.Mint(media.ID, scope.ProfileID, "abridged", 2, expiry),
		"absent Part selector":   selectors.Mint(media.ID, scope.ProfileID, "", 7, expiry),
		"other Profile selector": selectors.Mint(media.ID, "profile-someone-else", "", 2, expiry),
		"expired selector":       selectors.Mint(media.ID, scope.ProfileID, "", 2, now.Add(-time.Second)),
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
	bare := NewHandler(st, authService, tokens, artwork.NewService(st, nil, t.TempDir()), sessions)
	rec := httptest.NewRecorder()
	bare.Direct(rec, httptest.NewRequest(http.MethodGet, streamURL+"/parts/"+resp.Parts[2].Selector, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("Part without selector service = %d, want 404", rec.Code)
	}
}
