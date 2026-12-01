package ffmpeg

import (
	"slices"
	"strings"
	"testing"
)

// GCR-005-C (ADR-0010, ADR-0156): HDR metadata is either preserved untouched or
// replaced by a truthful SDR description, never left half-rewritten.

// bt709Tags is the colour description a tone-mapped output must carry, so a
// player does not read SDR pixels as PQ/HLG.
var bt709Tags = []string{"-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709", "-color_range", "tv"}

func TestToneMappedRenditionTagsOutputAsBT709(t *testing.T) {
	withToneMapSupport(t, true)
	for _, rendition := range []Rendition{
		{Height: 720, ColorTransfer: "smpte2084"},
		{Height: 720, ColorTransfer: "arib-std-b67"},
		{Height: 720, DoViProfile: 8},
	} {
		args := rendition.videoArgs()
		if !containsRun(args, bt709Tags) {
			t.Errorf("tone-mapped %+v: video args %v lack the BT.709 colour tags %v", rendition, args, bt709Tags)
		}
		if filters := strings.Join(rendition.videoFilters(), ","); !strings.Contains(filters, hdrToSDRFilters()[0]) {
			t.Errorf("tone-mapped %+v: filters %q lack the tone-map chain", rendition, filters)
		}
	}
}

func TestCopiedHDRVideoKeepsSourceMetadata(t *testing.T) {
	withToneMapSupport(t, true)
	for _, transfer := range []string{"smpte2084", "arib-std-b67"} {
		rendition := Rendition{Height: 720, ColorTransfer: transfer, CopyVideo: true}
		args := rendition.videoArgs()
		if !slices.Equal(args, []string{"-c:v", "copy"}) {
			t.Errorf("copied %s video args = %v, want a bare stream copy", transfer, args)
		}
		for _, flag := range []string{"-color_primaries", "-color_trc", "-colorspace", "-pix_fmt"} {
			if slices.Contains(rendition.args(), flag) {
				t.Errorf("copied %s video rewrites %s, which would mislabel the preserved HDR stream", transfer, flag)
			}
		}
	}
}

func TestSDRRenditionAddsNoColourRewrite(t *testing.T) {
	args := (Rendition{Height: 720}).videoArgs()
	for _, flag := range []string{"-color_primaries", "-color_trc", "-colorspace"} {
		if slices.Contains(args, flag) {
			t.Errorf("SDR rendition rewrites %s: %v", flag, args)
		}
	}
}

// containsRun reports whether want appears in args as one contiguous run.
func containsRun(args, want []string) bool {
	for i := 0; i+len(want) <= len(args); i++ {
		if slices.Equal(args[i:i+len(want)], want) {
			return true
		}
	}
	return false
}
