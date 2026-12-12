package playback

import (
	"testing"

	"github.com/beamfall/core/internal/store"
)

// TestSingleFileMKVDirectPlaysForMkvAndMatroskaClients covers CORE-4475. The
// scan stores containerFrom's first ffprobe name for a single-file MKV, which
// is "matroska" (pinned by the {"matroska,webm", "a.mkv", "matroska"} case in
// internal/ffmpeg TestContainerFrom). Android kit clients declare "mkv".
func TestSingleFileMKVDirectPlaysForMkvAndMatroskaClients(t *testing.T) {
	const scanStoredMKV = "matroska"
	streams := []store.MediaFileStream{videoStream("h264", "High", 0, ""), audioStream(1, "aac", 2)}
	file := store.MediaFile{SizeBytes: 1 << 20}
	tests := []struct {
		name       string
		container  string
		containers []string
		want       bool
	}{
		{"mkv client matches stored matroska", scanStoredMKV, []string{"mp4", "mkv"}, true},
		{"matroska client matches stored matroska", scanStoredMKV, []string{"mp4", "matroska"}, true},
		{"matroska client matches extension-form mkv", "mkv", []string{"mp4", "matroska"}, true},
		{"webm-only client does not play matroska", scanStoredMKV, []string{"mp4", "webm"}, false},
		{"mkv-only client does not play webm", "webm", []string{"mp4", "mkv"}, false},
		{"webm client plays webm", "webm", []string{"webm"}, true},
		{"mp4-only client does not play matroska", scanStoredMKV, []string{"mp4"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			media := store.Media{Class: store.MediaClassVideo, Container: tc.container, Codec: "h264", DurationSeconds: 120, VideoHeight: 1080}
			profile := CapabilityProfile{Client: "beamfall-test", Containers: tc.containers, DirectCodecs: []string{"h264", "aac"}}
			if got := canDirectPlay(media, file, streams, profile, nil, quirkOverlay{}); got != tc.want {
				t.Fatalf("canDirectPlay(container=%q, profile=%v) = %v, want %v", tc.container, tc.containers, got, tc.want)
			}
			if got := deviceRefusalCause(media, file, streams, profile, nil, quirkOverlay{}) != PlayReasonContainer; got != tc.want {
				t.Fatalf("deviceRefusalCause container-ok = %v, want %v", got, tc.want)
			}
		})
	}
}
