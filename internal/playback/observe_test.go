package playback

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

func TestInfoRecordsPlayObservationForLiveSessions(t *testing.T) {
	cases := []struct {
		name       string
		profile    CapabilityProfile
		wantMethod string
		wantReason string
	}{
		{
			name:       "direct play",
			profile:    CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}},
			wantMethod: PlayMethodDirect,
		},
		{
			name:       "container refused",
			profile:    CapabilityProfile{Containers: []string{"mkv"}, DirectCodecs: []string{"h264"}},
			wantMethod: PlayMethodTranscode,
			wantReason: PlayReasonContainer,
		},
		{
			name:       "video codec refused",
			profile:    CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"av1"}},
			wantMethod: PlayMethodTranscode,
			wantReason: PlayReasonVideoCodec,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service, scope := newTestServiceWithMediaFile(t, "session-default", "media-alpha")
			if _, ok := service.PlayObservation(scope.SessionID, "media-alpha"); ok {
				t.Fatal("observation present before any decision")
			}
			if _, err := service.Info(context.Background(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: tc.profile}); err != nil {
				t.Fatalf("Info returned error: %v", err)
			}
			obs, ok := service.PlayObservation(scope.SessionID, "media-alpha")
			if !ok {
				t.Fatal("no observation after Info")
			}
			if obs.Method != tc.wantMethod || obs.Reason != tc.wantReason {
				t.Fatalf("observation = %q/%q, want %q/%q", obs.Method, obs.Reason, tc.wantMethod, tc.wantReason)
			}
			if obs.Method == PlayMethodTranscode && obs.Bitrate <= 0 {
				t.Fatalf("transcode bitrate = %d, want the top rendition bandwidth", obs.Bitrate)
			}
		})
	}
}

// A viewer offered direct play who picks a lower quality is on a transcode for
// as long as the session lasts, including after the encoder has finished the
// item and exited.
func TestPlayObservationKeepsTheChosenQualityAfterTheEncoderFinishes(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-default", "media-alpha")
	direct := CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}}
	if _, err := service.Info(context.Background(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: direct}); err != nil {
		t.Fatalf("Info returned error: %v", err)
	}
	source, _ := service.PlayObservation(scope.SessionID, "media-alpha")
	if source.Method != PlayMethodDirect {
		t.Fatalf("method before a quality choice = %q, want direct", source.Method)
	}

	rung := Rung{ID: "low", Bandwidth: 1_500_000}
	session := &hlsSession{rungs: []Rung{rung}}
	service.sessions = newTestSessionsInDir(t, nil, t.TempDir(), time.Now)
	service.sessions.sessions[SessionKey{SessionID: scope.SessionID, MediaID: "media-alpha"}] = session

	if obs, _ := service.PlayObservation(scope.SessionID, "media-alpha"); obs.Method != PlayMethodDirect {
		t.Fatalf("method with a session that never started an encoder = %q, want direct", obs.Method)
	}

	// The encoder starts, then finishes and is reaped.
	session.started, session.currentRung, session.deliveredRung = true, rung.ID, rung.ID
	session.lastAccess = service.now().Add(time.Second)
	session.currentRung = ""
	obs, ok := service.PlayObservation(scope.SessionID, "media-alpha")
	if !ok || obs.Method != PlayMethodTranscode || obs.Reason != PlayReasonQualityChoice || obs.Bitrate != rung.Bandwidth {
		t.Fatalf("observation after the encoder finished = %#v, want a quality-choice transcode at the chosen rendition", obs)
	}

	// A reloaded player decides afresh; the idle transcode no longer counts.
	service.now = func() time.Time { return session.lastAccess.Add(time.Second) }
	if _, err := service.Info(context.Background(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: direct}); err != nil {
		t.Fatalf("Info returned error: %v", err)
	}
	if obs, _ := service.PlayObservation(scope.SessionID, "media-alpha"); obs.Method != PlayMethodDirect {
		t.Fatalf("method after the player reloaded onto direct play = %q, want direct", obs.Method)
	}
	session.lastAccess = service.now().Add(time.Second)
	if obs, _ := service.PlayObservation(scope.SessionID, "media-alpha"); obs.Method != PlayMethodTranscode {
		t.Fatalf("method once the transcode is read again = %q, want transcode", obs.Method)
	}

	// Ending the session returns the reading to the recorded decision.
	delete(service.sessions.sessions, SessionKey{SessionID: scope.SessionID, MediaID: "media-alpha"})
	if obs, _ := service.PlayObservation(scope.SessionID, "media-alpha"); obs.Method != PlayMethodDirect || obs.Bitrate != source.Bitrate {
		t.Fatalf("observation after the session ended = %#v, want the direct source reading", obs)
	}
}

func TestPlayObservationFollowsTheRouteReadMostRecently(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-default", "media-alpha")
	direct := CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}}
	if _, err := service.Info(context.Background(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: direct}); err != nil {
		t.Fatalf("Info returned error: %v", err)
	}
	start := time.Date(2026, 11, 12, 20, 0, 0, 0, time.UTC)
	rungs := []Rung{{ID: "high", Bandwidth: 8_000_000}, {ID: "low", Bandwidth: 1_500_000}}
	sender := &hlsSession{rungs: rungs, started: true, deliveredRung: "high", deliveredAt: start, lastAccess: start}
	receiver := &hlsSession{rungs: rungs, started: true, deliveredRung: "low", deliveredAt: start.Add(time.Minute), lastAccess: start.Add(time.Minute)}
	service.sessions = newTestSessionsInDir(t, nil, t.TempDir(), time.Now)
	service.sessions.sessions[SessionKey{SessionID: scope.SessionID, MediaID: "media-alpha", ProfileCapability: "sender"}] = sender
	service.sessions.sessions[SessionKey{SessionID: scope.SessionID, MediaID: "media-alpha", ProfileCapability: "receiver"}] = receiver

	// Map order must not decide: read often enough to meet both orders.
	for range 64 {
		if obs, _ := service.PlayObservation(scope.SessionID, "media-alpha"); obs.Bitrate != 1_500_000 {
			t.Fatalf("bitrate on the receiver route = %d, want the receiver's 1500000", obs.Bitrate)
		}
	}
	sender.lastAccess = start.Add(2 * time.Minute)
	sender.deliveredAt = sender.lastAccess
	if obs, _ := service.PlayObservation(scope.SessionID, "media-alpha"); obs.Bitrate != 8_000_000 {
		t.Fatalf("bitrate back on the sender route = %d, want 8000000", obs.Bitrate)
	}
}

// A rendition that copies the video carries the ladder's placeholder
// bandwidth; the dashboard keeps the source estimate instead.
func TestPlayObservationKeepsSourceBitrateForCopiedVideo(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-default", "media-alpha")
	direct := CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}}
	if _, err := service.Info(context.Background(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: direct}); err != nil {
		t.Fatalf("Info returned error: %v", err)
	}
	source, _ := service.PlayObservation(scope.SessionID, "media-alpha")
	copied := Rung{ID: audioCopyRungID, CopyVideo: true, Bandwidth: 9_000_000}
	session := &hlsSession{rungs: []Rung{copied}, started: true, deliveredRung: copied.ID, lastAccess: service.now().Add(time.Second)}
	service.sessions = newTestSessionsInDir(t, nil, t.TempDir(), time.Now)
	service.sessions.sessions[SessionKey{SessionID: scope.SessionID, MediaID: "media-alpha"}] = session

	obs, _ := service.PlayObservation(scope.SessionID, "media-alpha")
	if obs.Method != PlayMethodTranscode || obs.Bitrate != source.Bitrate || obs.Bitrate == copied.Bandwidth {
		t.Fatalf("observation on a copied-video rendition = %#v, want a transcode at the source bitrate %d", obs, source.Bitrate)
	}
}

// Copying the video while converting the audio is a transcode on the
// dashboard; repackaging alone is a remux.
func TestPlayObservationTellsAudioConversionFromRemux(t *testing.T) {
	cases := []struct {
		name       string
		override   QuirkOverride
		wantMethod string
	}{
		{"audio converted", QuirkOverride{DenyAudioCodecs: []string{"eac3"}}, PlayMethodTranscode},
		{"repackaged only", QuirkOverride{ForceRemux: true}, PlayMethodRemux},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service, st, scope := capabilityTestService(t)
			installQuirks(t, service, QuirkEntry{ID: "tv-x-fixture", Note: "fixture", Selector: QuirkSelector{Client: "tv-x"}, Override: tc.override})
			mediaID := importQuirkMedia(t, st, "fp-quirk-fixture")
			resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: quirkProfile("gen1", "2.4.0")})
			if err != nil || resp.Decision != "direct-stream" {
				t.Fatalf("Info = %q (err %v), want direct-stream", resp.Decision, err)
			}
			obs, ok := service.PlayObservation(scope.SessionID, mediaID)
			if !ok || obs.Method != tc.wantMethod || obs.Reason != PlayReasonDeviceQuirk {
				t.Fatalf("observation = %#v, want %s because of a device quirk", obs, tc.wantMethod)
			}
		})
	}
}

// TestDirectPlayRefusalNamesAudioForTracks keeps a track with no video stream
// from being refused for its video codec: its codec is the audio codec.
func TestDirectPlayRefusalNamesAudioForTracks(t *testing.T) {
	media := store.Media{Class: store.MediaClassAudio, Container: "flac", Codec: "flac"}
	streams := []store.MediaFileStream{{Type: "audio", Codec: "flac", Channels: 2}}
	profiles := map[string]CapabilityProfile{
		"legacy": {Containers: []string{"flac"}, DirectCodecs: []string{"aac"}},
		"enveloped": {
			Containers:  []string{"flac"},
			VideoCodecs: []VideoCodecCap{{Codec: "h264"}},
			AudioCodecs: []AudioCodecCap{{Codec: "aac"}},
		},
	}
	for name, profile := range profiles {
		if got := directPlayRefusalCause(media, store.MediaFile{}, streams, profile, nil, quirkOverlay{}, false); got != PlayReasonAudio {
			t.Errorf("%s profile: refusal cause = %q, want %q", name, got, PlayReasonAudio)
		}
	}
}

func TestPlayObservationMarksRemoteClients(t *testing.T) {
	for _, remote := range []bool{false, true} {
		service, scope := newTestServiceWithMediaFile(t, "session-default", "media-alpha")
		profile := CapabilityProfile{Containers: []string{"mp4"}, DirectCodecs: []string{"h264"}}
		if _, err := service.Info(context.Background(), scope, InfoRequest{MediaID: "media-alpha", CapabilityProfile: profile, RemoteClient: remote}); err != nil {
			t.Fatalf("Info returned error: %v", err)
		}
		if obs, ok := service.PlayObservation(scope.SessionID, "media-alpha"); !ok || obs.Remote != remote {
			t.Fatalf("observation = %#v (held %v), want Remote %v", obs, ok, remote)
		}
	}
}

// Stall diagnosis reads how far the live encoder is ahead of the player and
// whether it idles because it is ahead (CORE-3842).
func TestEncodeStateReportsLeadAndPause(t *testing.T) {
	service, scope := newTestServiceWithMediaFile(t, "session-default", "media-alpha")
	if _, ok := service.EncodeState(scope.SessionID, "media-alpha"); ok {
		t.Fatal("encode state without sessions")
	}
	service.sessions = newTestSessionsInDir(t, nil, t.TempDir(), time.Now)
	rung := Rung{ID: "720p", Bandwidth: 4_000_000}
	session := &hlsSession{rungs: []Rung{rung}, started: true, currentRung: rung.ID, frontier: 9, requestedFrontier: 6}
	key := SessionKey{SessionID: scope.SessionID, MediaID: "media-alpha"}
	service.sessions.sessions[key] = session
	// The hand-built session has no real encoder to tear down; drop it
	// before the Sessions cleanup (registered earlier, so run later) closes.
	t.Cleanup(func() { delete(service.sessions.sessions, key) })
	if _, ok := service.EncodeState(scope.SessionID, "media-alpha"); ok {
		t.Fatal("encode state without a running encoder")
	}

	session.proc = &ffmpeg.HLSProcess{}
	run := &encoderRun{session: session, proc: session.proc}
	session.run = run
	st, ok := service.EncodeState(scope.SessionID, "media-alpha")
	want := time.Duration(3*rungSegmentSeconds(rung)) * time.Second
	if !ok || !st.LeadKnown || st.Lead != want || st.Paused || st.SpeedKnown {
		t.Fatalf("encode state = %#v (ok %v), want lead %v, running, speed unknown", st, ok, want)
	}

	session.requestedFrontier = 12 // the player is waiting past what is produced
	run.paused.Store(true)
	if st, _ = service.EncodeState(scope.SessionID, "media-alpha"); st.Lead != 0 || !st.Paused {
		t.Fatalf("encode state = %#v, want no lead and paused", st)
	}

	// A shared-encoder follower has no encoder of its own; it reads its
	// leader's pause (and speed) but claims no lead.
	follower := &hlsSession{rungs: []Rung{rung}, started: true, currentRung: rung.ID, frontier: 9, requestedFrontier: 0,
		sharedGroup: &sharedGroup{leader: session}}
	followerKey := SessionKey{SessionID: "session-follower", MediaID: "media-alpha"}
	service.sessions.sessions[followerKey] = follower
	t.Cleanup(func() { delete(service.sessions.sessions, followerKey) })
	st, ok = service.EncodeState("session-follower", "media-alpha")
	if !ok || !st.Paused || st.LeadKnown {
		t.Fatalf("follower encode state = %#v (ok %v), want leader's pause and no lead", st, ok)
	}
}

// A container the client does not declare is a remux by reason, but the
// operator still pays for audio that HLS packaging re-encodes.
func TestPlayObservationCountsReencodedAudioInARemuxAsTranscode(t *testing.T) {
	service, st, scope := capabilityTestService(t)
	mediaID := importProbedMedia(t, st, "fp-mkv-opus-observation", "matroska", "h264", 1920, 1080,
		[]store.MediaFileStream{videoStream("h264", "High", 0, ""), audioStream(1, "opus", 2)})
	profile := browserProfile
	profile.AudioCodecs = append(slices.Clone(profile.AudioCodecs), AudioCodecCap{Codec: "opus"})
	resp, err := service.Info(context.Background(), scope, InfoRequest{MediaID: string(mediaID), CapabilityProfile: profile})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if resp.Decision != "direct-stream" || resp.Reason != "container-remux" {
		t.Fatalf("Decision/Reason = %q/%q, want direct-stream/container-remux", resp.Decision, resp.Reason)
	}
	obs, ok := service.PlayObservation(scope.SessionID, mediaID)
	if !ok || obs.Method != PlayMethodTranscode {
		t.Fatalf("observation = %#v, want transcode for re-encoded audio", obs)
	}
}
