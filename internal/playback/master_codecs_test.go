package playback

import (
	"os"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
)

func TestMasterCodecsRungTag(t *testing.T) {
	t.Parallel()
	soft := masterCodecs{audio: "mp4a.40.2", softwareH264: true}
	hw := masterCodecs{audio: "mp4a.40.2"}
	withSource := func(v VideoSignal) masterCodecs { return masterCodecs{audio: "mp4a.40.2", source: v} }
	for _, tc := range []struct {
		name  string
		codec masterCodecs
		rung  Rung
		want  string
	}{
		{"1080p software", soft, Rung{ID: "1080p", Height: 1080}, "avc1.64002a,mp4a.40.2"},
		{"source size", soft, Rung{ID: sourceRungID}, ""},
		{"h264 hardware encoder", hw, Rung{ID: "720p", Height: 720}, ""},
		{"h264 above pinned level", soft, Rung{ID: "2160p", Height: 2160}, ""},
		{"audio only", soft, Rung{ID: audioOnlyRungID, AudioOnly: true}, ""},
		{"no audio token", masterCodecs{softwareH264: true}, Rung{ID: "720p", Height: 720}, ""},
		{"hevc 2160p", hw, Rung{ID: "2160p-hevc", Codec: "hevc", Height: 2160}, "hvc1.1.6.L153.B0,mp4a.40.2"},
		{"hevc 1440p", hw, Rung{ID: "1440p-hevc", Codec: "hevc", Height: 1440}, "hvc1.1.6.L150.B0,mp4a.40.2"},
		{"hevc 1080p", hw, Rung{ID: "1080p-hevc", Codec: "hevc", Height: 1080}, "hvc1.1.6.L123.B0,mp4a.40.2"},
		{"hevc unknown size", hw, Rung{ID: "hevc", Codec: "hevc"}, ""},
		{"copy hevc main 10", withSource(VideoSignal{Codec: "hevc", Profile: "Main 10", Level: 153}), Rung{ID: audioCopyRungID, CopyVideo: true}, "hvc1.2.4.L153.B0,mp4a.40.2"},
		{"copy hevc main", withSource(VideoSignal{Codec: "hevc", Profile: "Main", Level: 120}), Rung{ID: audioCopyRungID, CopyVideo: true}, "hvc1.1.6.L120.B0,mp4a.40.2"},
		{"copy h264 high 4.1", withSource(VideoSignal{Codec: "h264", Profile: "High", Level: 41}), Rung{ID: audioCopyRungID, CopyVideo: true}, "avc1.640029,mp4a.40.2"},
		{"copy h264 constrained baseline", withSource(VideoSignal{Codec: "h264", Profile: "Constrained Baseline", Level: 31}), Rung{ID: audioCopyRungID, CopyVideo: true}, "avc1.42401F,mp4a.40.2"},
		{"copy unknown level", withSource(VideoSignal{Codec: "hevc", Profile: "Main", Level: 0}), Rung{ID: audioCopyRungID, CopyVideo: true}, ""},
		{"copy unknown profile", withSource(VideoSignal{Codec: "hevc", Level: 153}), Rung{ID: audioCopyRungID, CopyVideo: true}, ""},
		{"copy unsupported codec", withSource(VideoSignal{Codec: "av1", Profile: "Main", Level: 8}), Rung{ID: audioCopyRungID, CopyVideo: true}, ""},
		{"copy no probe", hw, Rung{ID: audioCopyRungID, CopyVideo: true}, ""},
	} {
		if got := tc.codec.rungTag(tc.rung); got != tc.want {
			t.Errorf("%s: rungTag = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestMasterPlaylistDeclaresCodecsOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	rungs := []Rung{{ID: "720p", Height: 720, Width: 1280, Bandwidth: 4320000}, {ID: audioCopyRungID, CopyVideo: true, Bandwidth: 9000000}}
	with := masterPlaylist(rungs, masterCodecs{audio: "mp4a.40.2", softwareH264: true})
	if !strings.Contains(with, `#EXT-X-STREAM-INF:BANDWIDTH=4320000,RESOLUTION=1280x720,CODECS="avc1.64002a,mp4a.40.2",CLOSED-CAPTIONS=NONE`+"\n720p/index.m3u8") {
		t.Fatalf("master missing CODECS for the encoded rung:\n%s", with)
	}
	if strings.Count(with, "CODECS=") != 1 {
		t.Fatalf("copied-video rung must not declare CODECS:\n%s", with)
	}
	if without := masterPlaylist(rungs, masterCodecs{}); strings.Contains(without, "CODECS=") {
		t.Fatalf("CODECS declared without the flag:\n%s", without)
	}
}

// codecsTranscoder is a fake transcoder with an encode policy and a software
// or hardware H.264 path.
type codecsTranscoder struct {
	fakeTranscoder
	policy   ffmpeg.EncodePolicy
	software bool
}

func (p *codecsTranscoder) EncodePolicy() ffmpeg.EncodePolicy { return p.policy }

func (*codecsTranscoder) SupportsTranscodeCodecUnder(_ ffmpeg.EncodePolicy, codec string) bool {
	return codec == "" || codec == "h264"
}

func (p *codecsTranscoder) SoftwareH264Under(ffmpeg.EncodePolicy) bool { return p.software }

func TestSessionMasterDeclaresCodecsOnlyOnSoftwareEncoders(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		transcoder Transcoder
		want       bool
	}{
		{"software encoder", &codecsTranscoder{software: true}, true},
		{"hardware encoder", &codecsTranscoder{}, false},
		{"no encode policy", &fakeTranscoder{}, false},
	} {
		sessions := newTestSessions(t, tc.transcoder, t.TempDir(), nil)
		key := SessionKey{SessionID: "session-default", MediaID: "media-alpha"}
		path, err := filePath720(sessions, key, "master.m3u8")
		if err != nil {
			t.Fatalf("%s: master.m3u8: %v", tc.name, err)
		}
		data, err := os.ReadFile(path) //nolint:gosec // the test reads its own session directory
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(string(data), `CODECS="avc1.64002a,mp4a.40.2"`); got != tc.want {
			t.Errorf("%s: CODECS declared = %v, want %v:\n%s", tc.name, got, tc.want, data)
		}
		_ = sessions.Close()
	}
}
