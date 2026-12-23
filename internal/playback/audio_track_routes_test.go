package playback

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

// CORE-1874: passthrough is decided on the track the stream maps. A client
// that bitstreams TrueHD must not be handed a selected plain DTS track as a
// copy because the file's default track happens to be TrueHD; picking the
// TrueHD track of a file whose default is DTS does pass it through.
func TestInfoPassthroughFollowsSelectedAudioTrack(t *testing.T) {
	service, st, scope := capabilityTestService(t)
	truehd := audioStream(1, "truehd", 8)
	truehd.Default = true
	dts := audioStream(2, "dts", 6)
	dts.Profile = "DTS"
	mediaID := importProbedMedia(t, st, "fp-passthrough-pick", "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
		videoStream("hevc", "Main 10", 0, ""),
		truehd,
		dts,
	})
	profile := main10_1080p
	profile.AudioCodecs = append([]AudioCodecCap{{Codec: "truehd", MaxChannels: 8}}, profile.AudioCodecs...)
	profile.DownstreamAudio = "passthrough"

	hlsGrant := func(selected int) streamtoken.Grant {
		t.Helper()
		resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: profile, SelectedAudioIndex: &selected})
		if err != nil {
			t.Fatalf("Info(selected %d): %v", selected, err)
		}
		for _, stream := range resp.Streams {
			if stream.Kind != "hls" {
				continue
			}
			grant, err := service.tokens.UnverifiedGrant(stream.Token, streamtoken.TargetMediaHLS)
			if err != nil {
				t.Fatalf("HLS token: %v", err)
			}
			return grant
		}
		t.Fatalf("Info(selected %d) streams = %+v, want an HLS stream", selected, resp.Streams)
		return streamtoken.Grant{}
	}

	picked := hlsGrant(2)
	if picked.AudioStreamIndex != 3 || picked.HLSAudioCodec != "eac3" {
		t.Fatalf("selected DTS grant = AudioStreamIndex %d codec %q, want stream 2 encoded to E-AC-3, not copied", picked.AudioStreamIndex, picked.HLSAudioCodec)
	}
	if got := hlsGrant(1); got.AudioStreamIndex != 2 || got.HLSAudioCodec != "copy" {
		t.Fatalf("default TrueHD grant = AudioStreamIndex %d codec %q, want passthrough", got.AudioStreamIndex, got.HLSAudioCodec)
	}
}

func fillPartyEncoderCapacity(t *testing.T, service *Service) {
	t.Helper()
	sessions := newTestSessions(t, &fakeTranscoder{holdChild: true}, t.TempDir(), nil)
	t.Cleanup(func() {
		if err := sessions.Close(); err != nil {
			t.Errorf("close party sessions: %v", err)
		}
	})
	sessions.SetTranscodeCap(1)
	service.SetSessions(sessions)
	service.SetPartyRoster(stubRoster{member: true})
	startTranscode(t, sessions, SessionKey{SessionID: "session-managed", MediaID: "media-alpha"})
}

func TestSelectedAudioOnlyNeverCopiesVideo(t *testing.T) {
	for name, degraded := range map[string]bool{"normal": false, "degraded": true} {
		t.Run(name, func(t *testing.T) {
			service, st, scope := capabilityTestService(t)
			if degraded {
				fillPartyEncoderCapacity(t, service)
			}
			// A declared container lets the track override reach the copy
			// predicate without first being rejected by remuxPreservesHDR.
			path := filepath.Join(t.TempDir(), "song.m4a")
			if err := os.WriteFile(path, []byte("beamfall audio bytes"), 0o600); err != nil {
				t.Fatal(err)
			}
			picked := 1
			media, _, err := st.ImportMediaFile(t.Context(), store.ImportMediaFile{
				LibraryID: "library-local", Path: path, Title: "Song", Container: "mp4", Codec: "aac",
				Class: store.MediaClassAudio, ContentFingerprint: "fp-audio-pick", DurationSecondsHint: 30,
				Streams: []store.MediaFileStream{audioStream(0, "aac", 2), audioStream(picked, "aac", 2)},
			})
			if err != nil {
				t.Fatal(err)
			}
			resp, err := service.Info(t.Context(), scope, InfoRequest{MediaID: string(media.ID), CapabilityProfile: main10_1080p, SelectedAudioIndex: &picked})
			if err != nil {
				t.Fatal(err)
			}
			if len(resp.Streams) != 1 || resp.Streams[0].Kind != "hls" {
				t.Fatalf("want one HLS stream, got %s/%s", resp.Decision, resp.Reason)
			}
			grant := hlsGrant(t, resp.Streams[0].Token)
			if grant.AudioCopy || grant.HLSCopyPeakBPS != 0 || grant.AudioStreamIndex != picked+1 || grant.Degraded != degraded {
				t.Errorf("video copy=%v peak=%d index=%d degraded=%v", grant.AudioCopy, grant.HLSCopyPeakBPS, grant.AudioStreamIndex, grant.Degraded)
			}
			if rungs := resp.Streams[0].Renditions; len(rungs) != 1 || rungs[0].ID != audioOnlyRungID {
				t.Errorf("want only the audio rendition, got %+v", rungs)
			}
		})
	}
}

func TestSilentVideoRemuxClassification(t *testing.T) {
	for name, degraded := range map[string]bool{"normal": false, "degraded": true} {
		t.Run(name, func(t *testing.T) {
			service, st, scope := capabilityTestService(t)
			reason, cause := "container-remux", PlayReasonContainer
			if degraded {
				fillPartyEncoderCapacity(t, service)
				reason, cause = "capacity-degraded", PlayReasonCapacity
			}
			profile := main10_1080p
			profile.Containers = []string{"mp4"}
			id := importProbedMedia(t, st, "fp-silent-remux", "mkv", "hevc", 1920, 1080,
				[]store.MediaFileStream{videoStream("hevc", "Main 10", 0, "")})
			resp, err := service.Info(t.Context(), scope, InfoRequest{MediaID: string(id), CapabilityProfile: profile})
			if err != nil {
				t.Fatal(err)
			}
			if resp.Decision != "direct-stream" || resp.Reason != reason {
				t.Errorf("got %s/%s, want direct-stream/%s", resp.Decision, resp.Reason, reason)
			}
			if len(resp.Streams) != 1 || resp.Streams[0].Kind != "hls" {
				t.Fatal("want one HLS stream")
			}
			grant := hlsGrant(t, resp.Streams[0].Token)
			if !grant.AudioCopy || grant.Degraded != degraded || grant.AudioStreamIndex != 0 {
				t.Errorf("video copy=%v degraded=%v audio index=%d", grant.AudioCopy, grant.Degraded, grant.AudioStreamIndex)
			}
			if obs, ok := service.PlayObservation(scope.SessionID, id); !ok || obs.Method != PlayMethodRemux || obs.Reason != cause {
				t.Errorf("observation = %+v, want remux/%s", obs, cause)
			}
		})
	}
}

func TestSelectedAudioCopyClassification(t *testing.T) {
	for _, tc := range []struct {
		codec, output, reason string
		degraded              bool
	}{
		{"ac3", "copy", "container-remux", false},
		{"dts", "eac3", "audio-transcode-only", false},
		{"ac3", "copy", "capacity-degraded", true},
		{"dts", "eac3", "capacity-degraded", true},
	} {
		t.Run(tc.codec+"/"+tc.reason, func(t *testing.T) {
			service, st, scope := capabilityTestService(t)
			if tc.degraded {
				fillPartyEncoderCapacity(t, service)
			}
			profile := main10_1080p
			profile.AudioCodecs = append([]AudioCodecCap{{Codec: "ac3", MaxChannels: 6}}, profile.AudioCodecs...)
			picked := 2
			id := importProbedMedia(t, st, "fp-selected-copy", "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
				videoStream("hevc", "Main 10", 0, ""), audioStream(1, "aac", 2), audioStream(picked, tc.codec, 6),
			})
			resp, err := service.Info(t.Context(), scope, InfoRequest{MediaID: string(id), CapabilityProfile: profile, SelectedAudioIndex: &picked})
			if err != nil {
				t.Fatal(err)
			}
			if len(resp.Streams) != 1 || resp.Streams[0].Kind != "hls" {
				t.Fatalf("want one HLS choice, got %s/%s", resp.Decision, resp.Reason)
			}
			grant, err := service.tokens.UnverifiedGrant(resp.Streams[0].Token, streamtoken.TargetMediaHLS)
			if err != nil {
				t.Fatal(err)
			}
			if !grant.AudioCopy || grant.AudioStreamIndex != picked+1 || grant.HLSAudioCodec != tc.output || grant.Degraded != tc.degraded {
				t.Fatalf("video copy=%v index=%d codec=%q degraded=%v", grant.AudioCopy, grant.AudioStreamIndex, grant.HLSAudioCodec, grant.Degraded)
			}
			want := Decision("direct-stream")
			if tc.degraded && tc.output != "copy" {
				want = "transcode"
			}
			if resp.Decision != want || resp.Reason != tc.reason {
				t.Errorf("got %s/%s, want %s/%s", resp.Decision, resp.Reason, want, tc.reason)
			}
			obs, ok := service.PlayObservation(scope.SessionID, id)
			if !ok || (tc.output == "copy" && obs.Method != PlayMethodRemux) || (tc.output != "copy" && obs.Method != PlayMethodTranscode) || (tc.degraded && obs.Reason != PlayReasonCapacity) {
				t.Errorf("unexpected observation: %+v (found=%v)", obs, ok)
			}
		})
	}
}

func TestChosenStreamsKeepsOnlyTheChosenAudio(t *testing.T) {
	streams := multiAudioStreams()
	picked := 2
	got := resolveAudioTrack(streams, &picked, nil).chosenStreams(streams)
	var audio []int
	for _, stream := range got {
		if stream.Type == "audio" {
			audio = append(audio, stream.Index)
		}
	}
	if len(got) != 3 || len(audio) != 1 || audio[0] != 2 {
		t.Fatalf("chosenStreams = %+v, want video, audio 2 and the subtitle", got)
	}
	silent := []store.MediaFileStream{videoStream("h264", "High", 0, "")}
	if got := resolveAudioTrack(silent, nil, nil).chosenStreams(silent); len(got) != 1 {
		t.Fatalf("silent chosenStreams = %+v, want the input unchanged", got)
	}
}

// CORE-1873: a non-default audio track on a composed-picture song is composed
// live with that track named in the grant, even when a precomputed composed
// rendition (which carries the default track) is Ready; the live session's
// rendition then maps it.
func TestComposedPictureFollowsSelectedAudioTrack(t *testing.T) {
	ctx := context.Background()
	service, st, scope := liveComposedService(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "song.mka")
	if err := os.WriteFile(path, []byte("beamfall audio bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	main := audioStream(0, "aac", 2)
	main.Default = true
	alternate := audioStream(1, "aac", 2)
	media, _, err := st.ImportMediaFile(ctx, store.ImportMediaFile{
		LibraryID:           "library-local",
		Path:                path,
		Title:               "Song fp-two-tracks",
		Container:           "mka",
		Codec:               "aac",
		Class:               store.MediaClassAudio,
		ContentFingerprint:  "fp-two-tracks",
		DurationSecondsHint: 3,
		Streams:             []store.MediaFileStream{main, alternate},
	})
	if err != nil {
		t.Fatal(err)
	}
	picture := ComposedPicture{TimedText: composedTestText}
	id := insertComposedRendition(t, st, media, "fp-two-tracks", picture)
	service.SetPictureComposer(staticComposer(picture, true, nil))

	resp, err := service.Info(ctx, scope, InfoRequest{MediaID: string(media.ID), CapabilityProfile: videoClient})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Decision != "precomputed-rendition" {
		t.Fatalf("default track decision = %q, want the Ready rendition %q", resp.Decision, id)
	}

	selected := 1
	resp, err = service.Info(ctx, scope, InfoRequest{MediaID: string(media.ID), CapabilityProfile: videoClient, SelectedAudioIndex: &selected})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Decision != "transcode" || resp.Reason != "composed-picture" || len(resp.Streams) != 1 {
		t.Fatalf("selected track decision = %q reason %q streams %+v, want a live composed stream", resp.Decision, resp.Reason, resp.Streams)
	}
	grant, err := service.tokens.UnverifiedGrant(resp.Streams[0].Token, streamtoken.TargetMediaHLS)
	if err != nil || !grant.ComposedPicture || grant.AudioStreamIndex != selected+1 {
		t.Fatalf("grant = %+v err %v, want a live composed grant naming stream %d", grant, err, selected)
	}

	transcoder := &fakeTranscoder{}
	sessions := newTestSessions(t, transcoder, t.TempDir(), nil)
	defer sessions.Close()
	sessions.SetPictureComposer(func(context.Context, store.MediaID, string) (ComposedPicture, bool, error) {
		return picture, true, nil
	})
	index := grant.AudioStreamIndex - 1
	key := SessionKey{SessionID: "session-default", MediaID: media.ID}
	if _, err := sessions.FilePathShaped(ctx, key, path, 30, 0, 0, false, false, copyEvidenceCaps(), VideoSignal{}, -1,
		ffmpeg.AudioProfile{}, &index, StreamShape{ComposedPicture: true}, PriorityNormal, ComposedRungID+"/seg00000.m4s"); err != nil {
		t.Fatal(err)
	}
	if len(transcoder.renditions) != 1 {
		t.Fatalf("encodes = %d, want 1", len(transcoder.renditions))
	}
	rendition := transcoder.renditions[0]
	if _, ok := rendition.Picture(); !ok || rendition.AudioStreamIndex == nil || *rendition.AudioStreamIndex != selected {
		t.Fatalf("composed rendition audio = %v, want stream %d", rendition.AudioStreamIndex, selected)
	}
}

func TestChosenStreamsConsistencyAcrossRoutes(t *testing.T) {
	ctx := context.Background()
	truehd := audioStream(1, "truehd", 8)
	ac3 := audioStream(2, "ac3", 6)
	ac3.Default = true
	baseProfile := main10_1080p
	baseProfile.AudioCodecs = []AudioCodecCap{{Codec: "ac3", MaxChannels: 6}}

	t.Run("direct-play with unsupported track 0 and default supported track 1", func(t *testing.T) {
		service, st, scope := capabilityTestService(t)
		mediaID := importProbedMedia(t, st, "fp-chosen-dp", "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
			videoStream("hevc", "Main 10", 0, ""),
			truehd,
			ac3,
		})
		resp, err := service.Info(ctx, scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: baseProfile})
		if err != nil {
			t.Fatalf("Info: %v", err)
		}
		if resp.Decision != "direct-play" {
			t.Fatalf("Decision = %q/%q, want direct-play", resp.Decision, resp.Reason)
		}
		obs, ok := service.PlayObservation(scope.SessionID, mediaID)
		if !ok || obs.Method != PlayMethodDirect || obs.Reason != "" {
			t.Fatalf("observation = %+v (%v), want direct with empty reason", obs, ok)
		}
	})

	t.Run("container-remux with unsupported track 0 and default supported track 1", func(t *testing.T) {
		service, st, scope := capabilityTestService(t)
		mediaID := importProbedMedia(t, st, "fp-chosen-remux", "mkv", "hevc", 1920, 1080, []store.MediaFileStream{
			videoStream("hevc", "Main 10", 0, ""),
			truehd,
			ac3,
		})
		mp4Profile := baseProfile
		mp4Profile.Containers = []string{"mp4"}
		resp, err := service.Info(ctx, scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: mp4Profile})
		if err != nil {
			t.Fatalf("Info: %v", err)
		}
		if resp.Decision != "direct-stream" || resp.Reason != "container-remux" {
			t.Fatalf("Decision = %q/%q, want direct-stream/container-remux", resp.Decision, resp.Reason)
		}
		obs, ok := service.PlayObservation(scope.SessionID, mediaID)
		if !ok || obs.Method != PlayMethodRemux || obs.Reason != PlayReasonContainer {
			t.Fatalf("observation = %+v (%v), want remux/%s", obs, ok, PlayReasonContainer)
		}
	})

	t.Run("bitrate-ceiling fallback with unsupported track 0 and default supported track 1", func(t *testing.T) {
		service, st, scope := capabilityTestService(t)
		mediaID := importProbedMediaSized(t, st, "fp-chosen-ceil-def", "mkv", "hevc", 1920, 1080, ceilingSourceBytes, []store.MediaFileStream{
			videoStream("hevc", "Main 10", 0, ""),
			truehd,
			ac3,
		})
		ceilProfile := withCeiling(baseProfile, 5_000_000)
		resp, err := service.Info(ctx, scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: ceilProfile})
		if err != nil {
			t.Fatalf("Info: %v", err)
		}
		if resp.Decision != "transcode" || resp.Reason != bitrateCeilingReason {
			t.Fatalf("Decision = %q/%q, want transcode/%s", resp.Decision, resp.Reason, bitrateCeilingReason)
		}
		obs, ok := service.PlayObservation(scope.SessionID, mediaID)
		if !ok || obs.Method != PlayMethodTranscode || obs.Reason != PlayReasonBitrate {
			t.Fatalf("observation = %+v (%v), want transcode/%s", obs, ok, PlayReasonBitrate)
		}
	})

	t.Run("bitrate-ceiling fallback with default unsupported track 0 and selected supported track 1", func(t *testing.T) {
		service, st, scope := capabilityTestService(t)
		defaultTrueHD := audioStream(1, "truehd", 8)
		defaultTrueHD.Default = true
		altAC3 := audioStream(2, "ac3", 6)
		mediaID := importProbedMediaSized(t, st, "fp-chosen-ceil-sel", "mkv", "hevc", 1920, 1080, ceilingSourceBytes, []store.MediaFileStream{
			videoStream("hevc", "Main 10", 0, ""),
			defaultTrueHD,
			altAC3,
		})
		ceilProfile := withCeiling(baseProfile, 5_000_000)
		selected := 2
		resp, err := service.Info(ctx, scope, InfoRequest{
			MediaID:            string(mediaID),
			CapabilityProfile:  ceilProfile,
			SelectedAudioIndex: &selected,
		})
		if err != nil {
			t.Fatalf("Info: %v", err)
		}
		if resp.Decision != "transcode" || resp.Reason != bitrateCeilingReason {
			t.Fatalf("Decision = %q/%q, want transcode/%s", resp.Decision, resp.Reason, bitrateCeilingReason)
		}
		obs, ok := service.PlayObservation(scope.SessionID, mediaID)
		if !ok || obs.Method != PlayMethodTranscode || obs.Reason != PlayReasonBitrate {
			t.Fatalf("observation = %+v (%v), want transcode/%s", obs, ok, PlayReasonBitrate)
		}
	})
}
