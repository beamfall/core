package mediahttp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

type prewarmTestTranscoder struct {
	mu            sync.Mutex
	holdChild     bool
	starts        int
	segmentStarts []int
}

func (f *prewarmTestTranscoder) StartHLS(_ context.Context, _, dir string, _ ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	if err := os.WriteFile(filepath.Join(dir, "index.m3u8"), []byte("#EXTM3U\n"), 0o600); err != nil {
		return nil, err
	}
	return &ffmpeg.HLSProcess{}, nil
}

func (f *prewarmTestTranscoder) StartHLSSegments(ctx context.Context, _, dir string, startSegment, _ int, _ ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	f.mu.Lock()
	f.starts++
	f.segmentStarts = append(f.segmentStarts, startSegment)
	f.mu.Unlock()
	if err := os.WriteFile(filepath.Join(dir, "init.mp4"), []byte("init"), 0o600); err != nil {
		return nil, err
	}
	for i := startSegment; i < startSegment+2; i++ {
		name := filepath.Join(dir, fmt.Sprintf("seg%05d.m4s", i))
		if err := os.WriteFile(name, []byte("m4s"), 0o600); err != nil {
			return nil, err
		}
	}
	if f.holdChild {
		return ffmpeg.StartHLSCommand(exec.CommandContext(ctx, "sleep", "60"))
	}
	return &ffmpeg.HLSProcess{}, nil
}

type prewarmSubtitleConverter struct {
	mu      sync.Mutex
	calls   int
	streams []int
}

func (c *prewarmSubtitleConverter) ExtractSubtitleToWebVTT(_ context.Context, _ string, streamIndex int, dst string) error {
	c.mu.Lock()
	c.calls++
	c.streams = append(c.streams, streamIndex)
	c.mu.Unlock()
	return os.WriteFile(dst, []byte("WEBVTT\n\n00:00:00.000 --> 00:00:01.000\nhello\n"), 0o600)
}

func importPrewarmMedia(t *testing.T, st *store.Store, codec string, streams []store.MediaFileStream) (store.Media, store.MediaFile) {
	t.Helper()
	return importSizedPrewarmMedia(t, st, codec, streams, 1280, 720)
}
func importSizedPrewarmMedia(t *testing.T, st *store.Store, codec string, streams []store.MediaFileStream, width, height int) (store.Media, store.MediaFile) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "movie.mkv")
	if err := os.WriteFile(src, make([]byte, 128*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{dir}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}
	media, file, err := st.ImportMediaFile(context.Background(), store.ImportMediaFile{
		LibraryID:           "library-local",
		Path:                src,
		Title:               "Prewarm Test Movie",
		Container:           "mkv",
		Codec:               codec,
		Class:               store.MediaClassVideo,
		ContentFingerprint:  "sha256:prewarm-" + codec,
		DurationSecondsHint: 120,
		VideoWidthHint:      width,
		VideoHeightHint:     height,
		Streams:             streams,
	})
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}
	return media, file
}

const (
	prewarmTestDevice  = store.DeviceID("device-prewarm-test")
	prewarmTestSession = store.SessionID("session-prewarm-test")
	prewarmTestSecret  = "prewarm-secret" // #nosec G101 -- test fixture
)

func newPrewarmTestFixture(t *testing.T, transcoder playback.Transcoder, clock func() time.Time) (*Handler, *store.Store, *playback.Sessions, *playback.Service, *streamtoken.Service) {
	t.Helper()
	if clock == nil {
		clock = func() time.Time { return time.Unix(5000, 0).UTC() }
	}
	st := storetest.Open(t)
	if err := st.EnrollDevice(context.Background(), store.Device{
		ID: prewarmTestDevice, Name: "PrewarmTest", Role: store.DeviceRoleViewer,
		SecretHash: store.HashDeviceSecret(prewarmTestSecret),
	}, store.Session{
		ID: prewarmTestSession, DeviceID: prewarmTestDevice, ProfileID: "profile-default",
		ExpiresAt: store.SeedSessionExpiry,
	}); err != nil {
		t.Fatalf("EnrollDevice: %v", err)
	}
	authService := auth.NewServiceWithClock(st, clock)
	tokens := streamtoken.NewService([]byte("test-prewarm-token-key"), clock)
	sessions := sessiontest.New(t, transcoder, t.TempDir(), clock)
	t.Cleanup(func() { _ = sessions.Close() })

	pb := playback.NewService(st, tokens, clock)
	pb.SetAuth(authService)
	pb.SetSessions(sessions)

	handler := NewHandler(st, authService, tokens, artwork.NewService(st, nil, t.TempDir()), sessions)
	handler.SetPlayback(pb)
	return handler, st, sessions, pb, tokens
}

func postPrewarmRequest(handler *Handler, sessionID string, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/playback-prewarm", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if sessionID != "" {
		req.Header.Set("X-Beamfall-Session", sessionID)
		req.Header.Set("X-Beamfall-Device", string(prewarmTestDevice))
		req.Header.Set("X-Beamfall-Device-Secret", prewarmTestSecret)
	}
	rec := httptest.NewRecorder()
	handler.PlaybackPrewarm(rec, req)
	return rec
}

func TestPlaybackPrewarmAuthAndSealedFailClosed(t *testing.T) {
	t.Parallel()
	transcoder := &prewarmTestTranscoder{}
	handler, st, _, _, _ := newPrewarmTestFixture(t, transcoder, nil)
	media, _ := importPrewarmMedia(t, st, "hevc", []store.MediaFileStream{
		{Index: 0, Type: "video", Codec: "hevc"},
		{Index: 1, Type: "audio", Codec: "aac", Channels: 2, Language: "eng", Default: true},
	})

	// Unauthenticated -> 401.
	if rec := postPrewarmRequest(handler, "", fmt.Sprintf(`{"mediaID":%q}`, media.ID)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401: %s", rec.Code, rec.Body.String())
	}

	// Unknown media -> 404.
	unknownRec := postPrewarmRequest(handler, string(prewarmTestSession), `{"mediaID":"media-does-not-exist"}`)
	if unknownRec.Code != http.StatusNotFound {
		t.Fatalf("unknown media status = %d, want 404: %s", unknownRec.Code, unknownRec.Body.String())
	}

	// Sealed library -> 404 identical to unknown media, no transcode triggered.
	var sealed atomic.Bool
	sealed.Store(true)
	handler.SetSealed(func(lib store.LibraryID) bool {
		return sealed.Load() && lib == media.LibraryID
	})
	sealedRec := postPrewarmRequest(handler, string(prewarmTestSession), fmt.Sprintf(`{"mediaID":%q,"mode":"transcode"}`, media.ID))
	if sealedRec.Code != http.StatusNotFound || sealedRec.Body.String() != unknownRec.Body.String() {
		t.Fatalf("sealed response = %d/%q, want 404/%q", sealedRec.Code, sealedRec.Body.String(), unknownRec.Body.String())
	}
	handler.WaitPrewarmForTest()
	transcoder.mu.Lock()
	starts := transcoder.starts
	transcoder.mu.Unlock()
	if starts != 0 {
		t.Fatalf("transcoder starts = %d, want 0 for sealed library", starts)
	}
}

func TestPlaybackPrewarmDirectPlaySkipsTier2AndWarmsSubtitles(t *testing.T) {
	t.Parallel()
	transcoder := &prewarmTestTranscoder{}
	handler, st, _, _, _ := newPrewarmTestFixture(t, transcoder, nil)
	subtitles := &prewarmSubtitleConverter{}
	handler.SetSubtitles(subtitles, filepath.Join(t.TempDir(), "subs"))

	subMode := store.SubtitleModeAlways
	subLangs := []string{"eng"}
	if _, err := st.UpdateProfileSettings(context.Background(), "profile-default", store.ProfileSettings{
		SubtitleMode:      &subMode,
		SubtitleLanguages: &subLangs,
	}); err != nil {
		t.Fatalf("UpdateProfileSettings: %v", err)
	}

	media, _ := importPrewarmMedia(t, st, "h264", []store.MediaFileStream{
		{Index: 0, Type: "video", Codec: "h264"},
		{Index: 1, Type: "audio", Codec: "aac", Channels: 2, Language: "eng", Default: true},
		{Index: 2, Type: "subtitle", Codec: "subrip", Language: "eng", Forced: true},
	})

	// Capability supports mkv + h264 + aac + webvtt -> direct-play.
	body := fmt.Sprintf(`{"mediaID":%q,"mode":"transcode","capability":{"client":"web","containers":["mkv","mp4"],"directCodecs":["h264","aac"],"subtitleFormats":["webvtt","srt"]}}`, media.ID)
	rec := postPrewarmRequest(handler, string(prewarmTestSession), body)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var resp PlaybackPrewarmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Decision != playback.DecisionDirectPlay {
		t.Fatalf("decision = %q, want direct-play", resp.Decision)
	}
	if resp.Status != "skipped" {
		t.Fatalf("status = %q, want skipped (direct-play skips Tier 2)", resp.Status)
	}
	handler.WaitPrewarmForTest()

	transcoder.mu.Lock()
	starts := transcoder.starts
	transcoder.mu.Unlock()
	if starts != 0 {
		t.Fatalf("transcoder starts = %d, want 0 for direct-play", starts)
	}

	// Wait briefly for detached background subtitle extraction to complete.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		subtitles.mu.Lock()
		calls := subtitles.calls
		subtitles.mu.Unlock()
		if calls > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	subtitles.mu.Lock()
	defer subtitles.mu.Unlock()
	if subtitles.calls == 0 {
		t.Fatal("expected Tier 1 to trigger background subtitle extraction for selected muxed text track")
	}
}

func TestPlaybackPrewarmBusyWhenIdleRealHoldsCapReturnsSkippedBusy(t *testing.T) {
	t.Parallel()
	nowUnix := atomic.Int64{}
	nowUnix.Store(time.Unix(6000, 0).UnixNano())
	clock := func() time.Time { return time.Unix(0, nowUnix.Load()).UTC() }

	transcoder := &prewarmTestTranscoder{holdChild: true}
	handler, st, sessions, _, _ := newPrewarmTestFixture(t, transcoder, clock)
	sessions.SetTranscodeCap(1)

	media, file := importPrewarmMedia(t, st, "hevc", []store.MediaFileStream{
		{Index: 0, Type: "video", Codec: "hevc"},
		{Index: 1, Type: "audio", Codec: "aac", Channels: 2, Language: "eng", Default: true},
	})

	// Start a real PriorityNormal transcode on another session and let it become
	// idle past preemptIdleAfter (30s): playback.Info sees a slot is preemptable
	// for a real PriorityNormal start (so Decision == transcode), while
	// HasSpeculativeHeadroom() sees active real transcodes (1) >= cap (1) and
	// returns skipped-busy so speculative prewarm never evicts a real session!
	realKey := playback.SessionKey{SessionID: "session-other", MediaID: media.ID}
	art, err := sessions.LiveArtifactShaped(context.Background(), realKey, file.Path, 120, 1280, 720, false, false, playback.LadderCapsFromGrant(streamtoken.Grant{}), playback.VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, playback.StreamShape{LibraryID: media.LibraryID}, playback.PriorityNormal, "720p/seg00000.m4s")
	if err != nil {
		t.Fatalf("real stream start: %v", err)
	}
	defer art.Release()

	nowUnix.Add(int64(35 * time.Second))

	body := fmt.Sprintf(`{"mediaID":%q,"mode":"transcode","capability":{"client":"web","containers":["mp4"],"directCodecs":["h264","aac"]}}`, media.ID)
	rec := postPrewarmRequest(handler, string(prewarmTestSession), body)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var resp PlaybackPrewarmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "skipped-busy" {
		t.Fatalf("status = %q, want skipped-busy", resp.Status)
	}
	handler.WaitPrewarmForTest()

	transcoder.mu.Lock()
	starts := transcoder.starts
	transcoder.mu.Unlock()
	if starts != 1 {
		t.Fatalf("transcoder starts = %d, want 1 (speculative prewarm must not start or evict real session)", starts)
	}
}

func TestPlaybackPrewarmTranscodeTriggersTier2AndWarmsResumeSegments(t *testing.T) {
	t.Parallel()
	transcoder := &prewarmTestTranscoder{holdChild: true}
	handler, st, sessions, _, _ := newPrewarmTestFixture(t, transcoder, nil)

	ctx := context.Background()
	media, _ := importPrewarmMedia(t, st, "hevc", []store.MediaFileStream{
		{Index: 0, Type: "video", Codec: "hevc"},
		{Index: 1, Type: "audio", Codec: "aac", Channels: 2, Language: "eng", Default: true},
	})
	// Seed user resume at 16s -> segment 4 (16 / 4 = 4).
	if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{
		ProfileID:       "profile-default",
		MediaID:         media.ID,
		PositionSeconds: 16,
		DurationSeconds: 120,
	}, false, store.ResumePolicy{Class: store.MediaClassVideo}); err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf(`{"mediaID":%q,"mode":"transcode","capability":{"client":"web","containers":["mp4"],"directCodecs":["h264","aac"]}}`, media.ID)
	rec := postPrewarmRequest(handler, string(prewarmTestSession), body)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var resp PlaybackPrewarmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "warming" || resp.Decision != playback.DecisionTranscode {
		t.Fatalf("resp = %+v, want status=warming decision=transcode", resp)
	}

	handler.WaitPrewarmForTest()

	transcoder.mu.Lock()
	starts := transcoder.starts
	segStarts := append([]int(nil), transcoder.segmentStarts...)
	transcoder.mu.Unlock()
	if starts != 1 || len(segStarts) != 1 || segStarts[0] != 4 {
		t.Fatalf("starts=%d segStarts=%v, want 1 start at resume segment 4", starts, segStarts)
	}
	// FFmpeg must have stopped and released its slot after producing init + 2 segments.
	if used, _ := sessions.TranscodeLoad(); used != 0 {
		t.Fatalf("TranscodeLoad used = %d, want 0 after prewarm stops FFmpeg", used)
	}
}

func importPrewarmMediaInLibrary(t *testing.T, st *store.Store, title, pluginID string, streams []store.MediaFileStream) store.Media {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, pluginID+".mkv")
	if err := os.WriteFile(src, make([]byte, 128*1024), 0o600); err != nil {
		t.Fatal(err)
	}
	lib, err := st.CreateLibraryWithRoots(ctx, title, false, pluginID, "profile-default", []string{dir}, "")
	if err != nil {
		t.Fatalf("CreateLibraryWithRoots(%s): %v", pluginID, err)
	}
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:           lib.ID,
		Path:                src,
		Title:               title + " Item",
		Container:           "mkv",
		Codec:               "hevc",
		Class:               store.MediaClassVideo,
		ContentFingerprint:  "sha256:prewarm-" + pluginID + "-" + title,
		DurationSecondsHint: 120,
		VideoWidthHint:      1280,
		VideoHeightHint:     720,
		Streams:             streams,
	})
	if err != nil {
		t.Fatalf("ImportMediaFile(%s): %v", pluginID, err)
	}
	return media
}

func TestPlaybackPrewarmPolicyGlobalOff(t *testing.T) {
	t.Parallel()
	transcoder := &prewarmTestTranscoder{holdChild: true}
	handler, st, _, _, _ := newPrewarmTestFixture(t, transcoder, nil)
	subtitles := &prewarmSubtitleConverter{}
	handler.SetSubtitles(subtitles, t.TempDir())

	if _, err := st.SetPrewarmConfig(context.Background(), store.PrewarmConfig{
		Mode: store.PrewarmModeOff,
	}); err != nil {
		t.Fatal(err)
	}

	media, _ := importPrewarmMedia(t, st, "hevc", []store.MediaFileStream{
		{Index: 0, Type: "video", Codec: "hevc"},
		{Index: 1, Type: "audio", Codec: "aac", Channels: 2, Language: "eng", Default: true},
		{Index: 2, Type: "subtitle", Codec: "subrip", Language: "eng", Default: true},
	})

	body := fmt.Sprintf(`{"mediaID":%q,"mode":"transcode","capability":{"client":"web","containers":["mp4"],"directCodecs":["h264","aac"]}}`, media.ID)
	rec := postPrewarmRequest(handler, string(prewarmTestSession), body)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var resp PlaybackPrewarmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "disabled" {
		t.Fatalf("status = %q, want disabled", resp.Status)
	}
	handler.WaitPrewarmForTest()

	transcoder.mu.Lock()
	starts := transcoder.starts
	transcoder.mu.Unlock()
	if starts != 0 {
		t.Fatalf("transcoder starts = %d, want 0 when policy is off", starts)
	}
	subtitles.mu.Lock()
	subCalls := subtitles.calls
	subtitles.mu.Unlock()
	if subCalls != 0 {
		t.Fatalf("subtitle calls = %d, want 0 when policy is off", subCalls)
	}
}

func TestPlaybackPrewarmPolicyGlobalMetadataCapsTier2(t *testing.T) {
	t.Parallel()
	transcoder := &prewarmTestTranscoder{holdChild: true}
	handler, st, _, _, _ := newPrewarmTestFixture(t, transcoder, nil)
	subtitles := &prewarmSubtitleConverter{}
	handler.SetSubtitles(subtitles, filepath.Join(t.TempDir(), "subs"))

	subMode := store.SubtitleModeAlways
	subLangs := []string{"eng"}
	if _, err := st.UpdateProfileSettings(context.Background(), "profile-default", store.ProfileSettings{
		SubtitleMode:      &subMode,
		SubtitleLanguages: &subLangs,
	}); err != nil {
		t.Fatalf("UpdateProfileSettings: %v", err)
	}

	if _, err := st.SetPrewarmConfig(context.Background(), store.PrewarmConfig{
		Mode: store.PrewarmModeMetadata,
	}); err != nil {
		t.Fatal(err)
	}

	media, _ := importPrewarmMedia(t, st, "hevc", []store.MediaFileStream{
		{Index: 0, Type: "video", Codec: "hevc"},
		{Index: 1, Type: "audio", Codec: "aac", Channels: 2, Language: "eng", Default: true},
		{Index: 2, Type: "subtitle", Codec: "subrip", Language: "eng", Forced: true},
	})

	body := fmt.Sprintf(`{"mediaID":%q,"mode":"transcode","capability":{"client":"web","containers":["mp4"],"directCodecs":["h264","aac"],"subtitleFormats":["webvtt","srt"]}}`, media.ID)
	rec := postPrewarmRequest(handler, string(prewarmTestSession), body)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
	}
	var resp PlaybackPrewarmResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "warmed" {
		t.Fatalf("status = %q, want warmed (capped to Tier 1)", resp.Status)
	}
	handler.WaitPrewarmForTest()

	transcoder.mu.Lock()
	starts := transcoder.starts
	transcoder.mu.Unlock()
	if starts != 0 {
		t.Fatalf("transcoder starts = %d, want 0 when policy is metadata", starts)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		subtitles.mu.Lock()
		calls := subtitles.calls
		subtitles.mu.Unlock()
		if calls > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	subtitles.mu.Lock()
	subCalls := subtitles.calls
	subtitles.mu.Unlock()
	if subCalls == 0 {
		t.Fatal("expected Tier 1 subtitle extraction to run when policy is metadata")
	}
}

func TestPlaybackPrewarmPolicyPerPluginAndEnvOverride(t *testing.T) {
	t.Parallel()
	transcoder := &prewarmTestTranscoder{holdChild: true}
	handler, st, _, _, _ := newPrewarmTestFixture(t, transcoder, nil)

	streams := []store.MediaFileStream{
		{Index: 0, Type: "video", Codec: "hevc"},
		{Index: 1, Type: "audio", Codec: "aac", Channels: 2, Language: "eng", Default: true},
	}
	moviesMedia := importPrewarmMediaInLibrary(t, st, "Movies", "movies", streams)
	musicMedia := importPrewarmMediaInLibrary(t, st, "Music", "music", streams)

	// 1. Global metadata + movies transcode: movies warms Tier 2, music stays Tier 1.
	if _, err := st.SetPrewarmConfig(context.Background(), store.PrewarmConfig{
		Mode: store.PrewarmModeMetadata,
		PluginModes: map[string]string{
			"movies": store.PrewarmModeTranscode,
		},
	}); err != nil {
		t.Fatal(err)
	}

	postMode := func(id store.MediaID) PlaybackPrewarmResponse {
		body := fmt.Sprintf(`{"mediaID":%q,"mode":"transcode","capability":{"client":"web","containers":["mp4"],"directCodecs":["h264","aac"]}}`, id)
		rec := postPrewarmRequest(handler, string(prewarmTestSession), body)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202: %s", rec.Code, rec.Body.String())
		}
		var resp PlaybackPrewarmResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatal(err)
		}
		handler.WaitPrewarmForTest()
		return resp
	}

	if got := postMode(moviesMedia.ID); got.Status != "warming" {
		t.Fatalf("movies status = %q, want warming", got.Status)
	}
	if got := postMode(musicMedia.ID); got.Status != "warmed" {
		t.Fatalf("music status = %q, want warmed", got.Status)
	}

	// 2. Global transcode + music off: music returns disabled, movies warms Tier 2.
	if _, err := st.SetPrewarmConfig(context.Background(), store.PrewarmConfig{
		Mode: store.PrewarmModeTranscode,
		PluginModes: map[string]string{
			"music": store.PrewarmModeOff,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if got := postMode(musicMedia.ID); got.Status != "disabled" {
		t.Fatalf("music status = %q, want disabled", got.Status)
	}
	if got := postMode(moviesMedia.ID); got.Status != "warming" {
		t.Fatalf("movies status = %q, want warming", got.Status)
	}

	// 3. Env override BEAMFALL_PREWARM_MODE overrides global default ("transcode" -> "off")
	// while keeping explicit per-plugin overrides ("movies": "transcode").
	if _, err := st.SetPrewarmConfig(context.Background(), store.PrewarmConfig{
		Mode: store.PrewarmModeTranscode,
		PluginModes: map[string]string{
			"movies": store.PrewarmModeTranscode,
		},
	}); err != nil {
		t.Fatal(err)
	}
	handler.SetPrewarmEnvMode(store.PrewarmModeOff)
	if got := postMode(musicMedia.ID); got.Status != "disabled" {
		t.Fatalf("music status under env off = %q, want disabled", got.Status)
	}
	if got := postMode(moviesMedia.ID); got.Status != "warming" {
		t.Fatalf("movies status under env off + override transcode = %q, want warming", got.Status)
	}
}

func TestIdlePreparationAdmission(t *testing.T) {
	handler, _, sessions, _, _ := newPrewarmTestFixture(t, &prewarmTestTranscoder{}, nil)
	ctx := context.Background()
	if handler.idleForPreparation(ctx) {
		t.Fatal("missing governor allowed focus preparation")
	}
	handler.ActiveTranscodes = func() int { return 1 }
	if handler.idleForPreparation(ctx) {
		t.Fatal("active encoder allowed focus preparation")
	}
	handler.ActiveTranscodes = func() int { return 0 }
	if !handler.idleForPreparation(ctx) {
		t.Fatal("idle server declined preparation")
	}
	sessions.SetExternalTranscodes(func() int { return 1 })
	if handler.idleForPreparation(ctx) {
		t.Fatal("external encoder allowed focus preparation")
	}
}

type idleUHDTranscoder struct{ prewarmTestTranscoder }

func (*idleUHDTranscoder) SupportsTranscodeCodec(codec string) bool { return codec == "hevc" }

func TestPlaybackPrewarmIdleUHD(t *testing.T) {
	for _, beginning := range []bool{false, true} {
		t.Run(fmt.Sprintf("beginning=%t", beginning), func(t *testing.T) {
			tr := &idleUHDTranscoder{}
			tr.holdChild = true
			h, st, sessions, _, tokens := newPrewarmTestFixture(t, tr, time.Now)
			tokens.SetRecorder(st)
			h.ActiveTranscodes = func() int { return 0 }
			ctx := context.Background()
			media, _ := importSizedPrewarmMedia(t, st, "h264", []store.MediaFileStream{
				{Index: 0, Type: "video", Codec: "h264"}, {Index: 1, Type: "audio", Codec: "aac", Channels: 2, Default: true},
			}, 3840, 2160)
			if err := st.UpsertPlaybackProgress(ctx, store.PlaybackProgress{ProfileID: "profile-default", MediaID: media.ID, PositionSeconds: 16, DurationSeconds: 120}, false, store.ResumePolicy{Class: store.MediaClassVideo}); err != nil {
				t.Fatal(err)
			}
			body := fmt.Sprintf(`{"mode":"idle-uhd","mediaID":%q,"fromBeginning":%t,"capability":{"client":"hevc-4k-tv","containers":["mp4"],"videoCodecs":[{"codec":"hevc","maxHeight":2160},{"codec":"h264","maxHeight":1080}],"audioCodecs":[{"codec":"aac","maxChannels":6}]}}`, media.ID, beginning)
			check := func(want string) {
				t.Helper()
				rec := postPrewarmRequest(h, string(prewarmTestSession), body)
				var response PlaybackPrewarmResponse
				if rec.Code != 202 || json.Unmarshal(rec.Body.Bytes(), &response) != nil || response.Status != want {
					t.Fatalf("want %s, got %d %s", want, rec.Code, rec.Body.String())
				}
			}
			h.idlePreparation.Lock()
			check("skipped-busy")
			h.idlePreparation.Unlock()
			if err := st.RecordStreamToken(ctx, "session-default", "profile-default", "device-tv", "media-direct", "media-alpha", false, time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			check("skipped-busy")
			if err := st.EndPlayback(ctx, "session-default", "media-alpha"); err != nil {
				t.Fatal(err)
			}
			check("prepared")
			if n, err := st.ActiveSessionCount(ctx, time.Now()); err != nil || n != 0 {
				t.Fatalf("focus recorded playback: %d %v", n, err)
			}
			if used, _ := sessions.TranscodeLoad(); used != 0 {
				t.Fatalf("encoder still active: %d", used)
			}
			expected := 8
			if beginning {
				expected = 0
			}
			// A fresh viewer decision must reuse both prepared UHD segments.
			var req PlaybackPrewarmRequest
			if err := json.Unmarshal([]byte(body), &req); err != nil {
				t.Fatal(err)
			}
			scope, err := h.auth.Scope(ctx, prewarmTestSession)
			if err != nil {
				t.Fatal(err)
			}
			info, err := h.playback.Info(ctx, scope, playback.InfoRequest{MediaID: string(media.ID), CapabilityProfile: *req.Capability})
			if err != nil || len(info.Streams) == 0 || info.Streams[0].Token == "" {
				t.Fatalf("missing activation grant: %v", err)
			}
			for _, segment := range []int{expected, expected + 1} {
				path := fmt.Sprintf("/api/media/hls/%s/2160p-hevc/seg%05d.m4s", info.Streams[0].Token, segment)
				rec := httptest.NewRecorder()
				h.HLS(rec, httptest.NewRequest(http.MethodGet, path, nil))
				if rec.Code != 200 || rec.Body.String() != "m4s" {
					t.Fatalf("prepared segment %d: %d", segment, rec.Code)
				}
			}
			tr.mu.Lock()
			defer tr.mu.Unlock()
			if tr.starts != 1 || tr.segmentStarts[0] != expected {
				t.Fatalf("wanted segment %d, got %v", expected, tr.segmentStarts)
			}
		})
	}
}
