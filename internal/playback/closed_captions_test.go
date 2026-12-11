package playback

import (
	"strings"
	"testing"
)

// TestMasterPlaylistDeclaresNoClosedCaptions pins CORE-1959: every variant the
// server encodes, or that carries no video, declares CLOSED-CAPTIONS=NONE so
// AVPlayer lists no phantom CC option beside the subtitle overlay. A copied
// video stream keeps the source SEI, so its variant makes no claim.
func TestMasterPlaylistDeclaresNoClosedCaptions(t *testing.T) {
	t.Parallel()
	encoded := Rung{ID: "720p", Height: 720, Width: 1280, Bandwidth: 4256000}
	audioOnly := Rung{ID: "audio", Bandwidth: 256000, AudioOnly: true}
	copied := Rung{ID: "copy", Bandwidth: 9000000, CopyVideo: true}

	master := masterPlaylist([]Rung{encoded, audioOnly, copied}, masterCodecs{})
	for _, want := range []string{
		"#EXT-X-STREAM-INF:BANDWIDTH=4256000,RESOLUTION=1280x720,CLOSED-CAPTIONS=NONE\n720p/index.m3u8\n",
		"#EXT-X-STREAM-INF:BANDWIDTH=256000,CLOSED-CAPTIONS=NONE\naudio/index.m3u8\n",
		"#EXT-X-STREAM-INF:BANDWIDTH=9000000\ncopy/index.m3u8\n",
	} {
		if !strings.Contains(master, want) {
			t.Fatalf("master playlist missing %q:\n%s", want, master)
		}
	}
}

// TestPrecomputeMasterPlaylistDeclaresNoClosedCaptions covers the precomputed
// and encrypted renditions, which always re-encode the video.
func TestPrecomputeMasterPlaylistDeclaresNoClosedCaptions(t *testing.T) {
	t.Parallel()
	master := string(PrecomputeMasterPlaylist(PrecomputeSpec{RungID: "720p", Bandwidth: 4256000}))
	want := "#EXT-X-STREAM-INF:BANDWIDTH=4256000,CODECS=\"avc1.64001f,mp4a.40.2\",CLOSED-CAPTIONS=NONE\n720p/index.m3u8\n"
	if !strings.Contains(master, want) {
		t.Fatalf("precompute master missing %q:\n%s", want, master)
	}
}
