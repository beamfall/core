package playback

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

func TestEfficientHDAdmission(t *testing.T) {
	runner := ffmpeg.New()
	runner.SetHardwareEncode(ffmpeg.HardwareEncode{Accel: ffmpeg.HWAccelQSV, HEVC: true, AV1: true})
	svc := Service{sessions: newTestSessions(t, runner, t.TempDir(), nil)}
	defer svc.sessions.Close()
	for _, tc := range []struct {
		limit             int
		want1080, want720 string
	}{
		{0, "", ""}, {8320000, "", ""}, {6000000, "hevc", ""}, {5320000, "hevc", ""}, {5319999, "av1", ""}, {4320000, "av1", ""}, {4319999, "", "hevc"}, {2820000, "", "hevc"}, {2819999, "", "av1"}, {2319999, "", ""},
	} {
		profile := CapabilityProfile{VideoCodecs: []VideoCodecCap{{Codec: "h264"}, {Codec: "hevc"}, {Codec: "av1"}}}
		caps := svc.ladderCaps(profile, quirkOverlay{}.withClientCeiling(tc.limit), ffmpeg.AudioProfile{}, false)
		if caps.HD1080Codec != tc.want1080 || caps.HD720Codec != tc.want720 {
			t.Errorf("%+v got %+v", tc, caps)
		}
		data, err := json.Marshal(withHLSLadderGrant(streamtoken.Grant{}, caps))
		if err != nil {
			t.Fatal(err)
		}
		var g streamtoken.Grant
		if err := json.Unmarshal(data, &g); err != nil {
			t.Fatal(err)
		}
		if got := LadderCapsFromGrant(g); got != caps {
			t.Errorf("grant %+v want %+v", got, caps)
		}
		for _, r := range rungsForLadder(1920, 1080, caps) {
			if tc.limit > 0 && r.Bandwidth > tc.limit {
				t.Errorf("%+v exceeds %d", r, tc.limit)
			}
		}
	}
	for _, cap := range []VideoCodecCap{{Codec: "av1", MaxHeight: 720}, {Codec: "hevc", MaxBitrate: 5000000}, {Codec: "hevc", Profiles: []string{"Main 10"}}, {Codec: "av1", MaxLevel: 3}, {Codec: "hevc", MaxLevel: 90}, {Codec: "h264"}} {
		if got := svc.ladderCaps(CapabilityProfile{VideoCodecs: []VideoCodecCap{cap}}, quirkOverlay{}.withClientCeiling(6000000), ffmpeg.AudioProfile{}, false); got.HD1080Codec != "" {
			t.Errorf("ignored %+v: %+v", cap, got)
		}
	}
	profile := CapabilityProfile{VideoCodecs: []VideoCodecCap{{Codec: "hevc"}}}
	for _, ov := range []quirkOverlay{{DenyVideoCodecs: []string{"hevc"}}, {MaxHeight: 720}} {
		if c := svc.ladderCaps(profile, ov.withClientCeiling(6000000), ffmpeg.AudioProfile{}, false); c.HD1080Codec != "" {
			t.Errorf("ignored overlay %+v", ov)
		}
	}
	if c := svc.ladderCaps(profile, quirkOverlay{}.withClientCeiling(5320000), ffmpeg.AudioProfile{Codec: "eac3", Channels: 6}, false); c.HD1080Codec != "" {
		t.Error("surround audio omitted from budget")
	}
	runner.SetEncodePolicy(ffmpeg.EncodePolicy{H264Only: true})
	if c := svc.ladderCaps(profile, quirkOverlay{}.withClientCeiling(6000000), ffmpeg.AudioProfile{}, false); c.HD1080Codec != "" {
		t.Error("ignored H264-only policy")
	}
}

func TestEfficientHDSession(t *testing.T) {
	tr := &policyTranscoder{}
	s := newTestSessions(t, tr, t.TempDir(), nil)
	defer s.Close()
	svc := Service{sessions: s}
	profile := CapabilityProfile{VideoCodecs: []VideoCodecCap{{Codec: "hevc"}, {Codec: "h264"}}}
	caps := svc.ladderCaps(profile, quirkOverlay{}.withClientCeiling(6000000), ffmpeg.AudioProfile{}, false)
	key := SessionKey{SessionID: "efficient", MediaID: "video"}
	get := func(name string) string {
		path, err := s.FilePathPriorityWithBurnSubtitleAudioLadder(context.Background(), key, fakeSourcePath, 120, 1920, 1080, false, false, caps, VideoSignal{}, -1, ffmpeg.AudioProfile{}, PriorityNormal, name)
		if err != nil {
			t.Fatal(err)
		}
		return string(mustRead(t, path))
	}
	m := get(masterPlaylistName)
	for _, id := range []string{"1080p-hevc", "720p", "480p"} {
		if !strings.Contains(m, id+"/index.m3u8") {
			t.Fatalf("missing %s in %s", id, m)
		}
	}
	tr.setPolicy(ffmpeg.EncodePolicy{SoftwareOnly: true})
	get("1080p-hevc/seg00000.m4s")
	if got := tr.renditions[0]; got.VideoCodec != "hevc" || got.VideoKbps != 5000 {
		t.Fatalf("wrong variant %+v", got)
	}
	key.SessionID = "after"
	if m := get(masterPlaylistName); strings.Contains(m, "-hevc/") {
		t.Fatalf("new policy ignored %s", m)
	}
	h := &hlsSession{}
	h.forceSoftware.Store(true)
	for _, codec := range []string{"hevc", "av1"} {
		if _, err := s.launchEncoder(context.Background(), &encoderStart{session: h}, Rung{Codec: codec}, 0); err != errNoLegalVideoRung {
			t.Fatalf("%s substituted: %v", codec, err)
		}
	}
}

type encryptedHDTranscoder struct{ fakeEncryptedTranscoder }

func (*encryptedHDTranscoder) SupportsTranscodeCodec(string) bool { return true }

func TestEncryptedHDUsesSoftwareLadder(t *testing.T) {
	f := newEncryptedPrecomputeFixture(t)
	s := newTestSessions(t, &encryptedHDTranscoder{}, t.TempDir(), nil)
	defer s.Close()
	svc := Service{store: f.st, sessions: s}
	profile := CapabilityProfile{VideoCodecs: []VideoCodecCap{{Codec: "hevc"}, {Codec: "av1"}}}
	ov := quirkOverlay{}.withClientCeiling(6000000)
	old := svc.ladderCaps(profile, ov, ffmpeg.AudioProfile{}, false)
	if old.HD1080Codec != "hevc" {
		t.Fatal(old)
	}
	c, err := svc.liveLadderCaps(context.Background(), store.Media{LibraryID: "library-local"}, profile, ov, ffmpeg.AudioProfile{}, false)
	if err != nil || c.HEVC || c.HD1080Codec != "" {
		t.Fatalf("encrypted grant %+v %v", c, err)
	}
	key := SessionKey{SessionID: "secure", MediaID: f.mediaID}
	path, err := s.FilePathShaped(context.Background(), key, "", 120, 1920, 1080, false, false, old, VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{Encrypted: testEncryptedSource(nil)}, PriorityNormal, masterPlaylistName)
	if err != nil {
		t.Fatal(err)
	}
	m := string(readLiveArtifact(t, s, key, path))
	if strings.Contains(m, "-hevc/") || !strings.Contains(m, "720p/index.m3u8") {
		t.Fatal(m)
	}
}
