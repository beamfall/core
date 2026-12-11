package playback

import (
	"os"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/ffmpeg"
)

func TestRungCodecsOnlyForSoftwareH264(t *testing.T) {
	t.Parallel()
	const want = "avc1.64002a,mp4a.40.2"
	for _, tc := range []struct {
		name string
		rung Rung
		want string
	}{
		{"1080p", Rung{ID: "1080p", Height: 1080}, want},
		{"480p", Rung{ID: "480p", Height: 480}, want},
		{"source size", Rung{ID: sourceRungID}, ""},
		{"hevc", Rung{ID: "2160p-hevc", Codec: "hevc", Height: 2160}, ""},
		{"copied video", Rung{ID: audioCopyRungID, CopyVideo: true}, ""},
		{"audio only", Rung{ID: audioOnlyRungID, AudioOnly: true}, ""},
		{"above pinned level", Rung{ID: "2160p", Height: 2160}, ""},
	} {
		if got := rungCodecs(tc.rung); got != tc.want {
			t.Errorf("%s: rungCodecs = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestMasterPlaylistDeclaresCodecsOnlyWhenAsked(t *testing.T) {
	t.Parallel()
	rungs := []Rung{{ID: "720p", Height: 720, Width: 1280, Bandwidth: 4320000}, {ID: audioCopyRungID, CopyVideo: true, Bandwidth: 9000000}}
	with := masterPlaylist(rungs, true)
	if !strings.Contains(with, `#EXT-X-STREAM-INF:BANDWIDTH=4320000,RESOLUTION=1280x720,CODECS="avc1.64002a,mp4a.40.2",CLOSED-CAPTIONS=NONE`+"\n720p/index.m3u8") {
		t.Fatalf("master missing CODECS for the encoded rung:\n%s", with)
	}
	if strings.Count(with, "CODECS=") != 1 {
		t.Fatalf("copied-video rung must not declare CODECS:\n%s", with)
	}
	if without := masterPlaylist(rungs, false); strings.Contains(without, "CODECS=") {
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
