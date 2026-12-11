package playback

import (
	"testing"

	"github.com/beamfall/core/internal/store"
)

func TestSDRDeclarationGatesHDRSources(t *testing.T) {
	media := store.Media{Container: "mkv", Codec: "hevc", VideoHeight: 1080}
	hdr := []store.MediaFileStream{videoStream("hevc", "Main 10", 0, "smpte2084"), audioStream(1, "eac3", 6)}
	sdr := []store.MediaFileStream{videoStream("hevc", "Main 10", 0, ""), audioStream(1, "eac3", 6)}
	profile := main10_1080p
	profile.HDRFormats = []string{HDRFormatSDR}
	ungated := main10_1080p
	ungated.HDRFormats = nil

	if canDirectPlay(media, store.MediaFile{}, hdr, profile, nil, quirkOverlay{}) {
		t.Fatal("sdr-declared profile direct-plays an HDR10 source, want transcode (tone-map)")
	}
	if !canDirectPlay(media, store.MediaFile{}, sdr, profile, nil, quirkOverlay{}) {
		t.Fatal("sdr-declared profile rejects an SDR source, want direct play")
	}
	if !canDirectPlay(media, store.MediaFile{}, hdr, ungated, nil, quirkOverlay{}) {
		t.Fatal("empty hdrFormats gated an HDR10 source, want today's ungated result")
	}
}

func TestQuirkDenyingSDRTokenIsRejected(t *testing.T) {
	data := `{"version":"t","license":"CC0-1.0","entries":[{"id":"a","note":"n","selector":{"client":"c"},"override":{"denyHDRFormats":["sdr"]}}]}`
	if _, err := ParseQuirkDB([]byte(data)); err == nil {
		t.Fatal("a quirk denying the sdr declaration token was accepted")
	}
}
