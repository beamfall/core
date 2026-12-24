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
	emptyNonNil := main10_1080p
	emptyNonNil.HDRFormats = []string{}
	ungated := main10_1080p
	ungated.HDRFormats = nil

	if canDirectPlay(media, store.MediaFile{}, hdr, profile, nil, quirkOverlay{}) {
		t.Fatal("sdr-declared profile direct-plays an HDR10 source, want transcode (tone-map)")
	}
	if !canDirectPlay(media, store.MediaFile{}, sdr, profile, nil, quirkOverlay{}) {
		t.Fatal("sdr-declared profile rejects an SDR source, want direct play")
	}
	if canDirectPlay(media, store.MediaFile{}, hdr, emptyNonNil, nil, quirkOverlay{}) {
		t.Fatal("explicit non-nil empty hdrFormats direct-plays an HDR10 source, want transcode (tone-map)")
	}
	if !canDirectPlay(media, store.MediaFile{}, sdr, emptyNonNil, nil, quirkOverlay{}) {
		t.Fatal("explicit non-nil empty hdrFormats rejects an SDR source, want direct play")
	}
	if !canDirectPlay(media, store.MediaFile{}, hdr, ungated, nil, quirkOverlay{}) {
		t.Fatal("nil hdrFormats gated an HDR10 source, want today's ungated result")
	}
	if hdr10BaseLayerRenderable(profile) || hdr10BaseLayerRenderable(emptyNonNil) {
		t.Fatal("hdr10BaseLayerRenderable = true for SDR-only/empty-non-nil hdrFormats, want false")
	}
	if !hdr10BaseLayerRenderable(ungated) {
		t.Fatal("hdr10BaseLayerRenderable = false for nil hdrFormats, want true")
	}
	if got := videoRefusalCause(media, store.MediaFile{}, hdr, emptyNonNil); got != PlayReasonHDR {
		t.Fatalf("videoRefusalCause(emptyNonNil) = %q, want %q", got, PlayReasonHDR)
	}
}

func TestFlatCodecHDRRefusal(t *testing.T) {
	media := store.Media{Codec: "hevc"}
	streams := []store.MediaFileStream{videoStream("hevc", "Main 10", 0, "smpte2084")}
	for _, tc := range []struct {
		name, codec string
		formats     []string
		want        string
	}{
		{"legacy", "hevc", nil, ""},
		{"supported", "hevc", []string{"hdr10"}, ""},
		{"empty", "hevc", []string{}, PlayReasonHDR},
		{"SDR", "hevc", []string{HDRFormatSDR}, PlayReasonHDR},
		{"wrong format", "hevc", []string{"hlg"}, PlayReasonHDR},
		{"codec first", "h264", []string{}, PlayReasonVideoCodec},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := CapabilityProfile{DirectCodecs: []string{tc.codec}, HDRFormats: tc.formats}
			if got := videoDirectPlayable(media, store.MediaFile{}, streams, profile); got != (tc.want == "") {
				t.Errorf("playable = %v, want refusal %q", got, tc.want)
			}
			if got := videoRefusalCause(media, store.MediaFile{}, streams, profile); got != tc.want {
				t.Errorf("refusal = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestQuirkDenyingSDRTokenIsRejected(t *testing.T) {
	data := `{"version":"t","license":"CC0-1.0","entries":[{"id":"a","note":"n","selector":{"client":"c"},"override":{"denyHDRFormats":["sdr"]}}]}`
	if _, err := ParseQuirkDB([]byte(data)); err == nil {
		t.Fatal("a quirk denying the sdr declaration token was accepted")
	}
}
