package ffmpeg

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os/exec"
	"testing"
)

func TestNormalizeArtworkPipesWithDestinationFormatAndAlpha(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	source := image.NewNRGBA(image.Rect(0, 0, 32, 24))
	source.SetNRGBA(25, 10, color.NRGBA{R: 200, A: 255})
	var input bytes.Buffer
	if err := png.Encode(&input, source); err != nil {
		t.Fatal(err)
	}
	runner := New()
	for _, format := range []string{"png", "jpeg"} {
		out, err := runner.NormalizeArtwork(t.Context(), input.Bytes(), 32, format == "png")
		if err != nil {
			t.Fatal(err)
		}
		decoded, gotFormat, err := image.Decode(bytes.NewReader(out))
		if err != nil || gotFormat != format || decoded.Bounds() != source.Bounds() {
			t.Fatalf("%s output: %q, %v", format, gotFormat, err)
		}
		if format == "png" {
			_, _, _, alpha := decoded.At(0, 0).RGBA()
			if alpha != 0 {
				t.Fatalf("transparent pixel alpha = %d", alpha)
			}
		}
	}
}
