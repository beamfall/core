package ffmpeg

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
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

func TestScaleArtworkAcceptsLiteralImageNames(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s unavailable", tool)
		}
	}
	runner := New()
	source := image.NewNRGBA(image.Rect(0, 0, 48, 32))
	dir := t.TempDir()
	for _, name := range []string{"Portrait (1).jpg", "Question?.jpg", "Portrait {one}.png", "Frame %02d.jpg", "Album %02d/Plain.jpg"} {
		t.Run(name, func(t *testing.T) {
			var input bytes.Buffer
			var err error
			if filepath.Ext(name) == ".png" {
				err = png.Encode(&input, source)
			} else {
				err = jpeg.Encode(&input, source, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, input.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := runner.Probe(t.Context(), path); err != nil {
				t.Fatalf("probe literal photo: %v", err)
			}
			preview, err := runner.ScaleArtwork(t.Context(), path, 24, false)
			if err != nil {
				t.Fatalf("scale literal photo: %v", err)
			}
			config, err := jpeg.DecodeConfig(bytes.NewReader(preview))
			if err != nil || config.Width != 24 || config.Height != 16 {
				t.Fatalf("JPEG preview = %#v, %v", config, err)
			}
			if err := runner.ScaleImage(t.Context(), path, 24, filepath.Join(dir, "preview.jpg")); err != nil {
				t.Fatalf("write literal photo derivative: %v", err)
			}
		})
	}
}

func TestAnimatedPNGArtworkAcceptsLiteralName(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s unavailable", tool)
		}
	}
	const width, height = 32, 24
	// A two-frame APNG with a solid red first frame and a solid blue second frame.
	const fixture = "iVBORw0KGgoAAAANSUhEUgAAACAAAAAYCAIAAAAUMWhjAAAACXBIWXMAAAAAAAAAAQCEeRdz" +
		"AAAACGFjVEwAAAACAAAAAYSKo+YAAAAaZmNUTAAAAAAAAAAgAAAAGAAAAAAAAAAAAAEAAQAA" +
		"lVyhXQAAACRJREFUeJxj/M9AW8BCY/NHLRi1YNSCUQtGLRi1YNSCUQuoBADC/wFdbstkGwAA" +
		"ABpmY1RMAAAAAQAAACAAAAAYAAAAAAAAAAAAAQABAAAOL0uJAAAAKmZkQVQAAAACeJxjZGD4" +
		"z0BLwEJT00ctGLVg1IJRC0YtGLVg1IJRC6gGAMEBAV22azyiAAAAAElFTkSuQmCC"
	input, err := base64.StdEncoding.DecodeString(fixture)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "Animation %02d.png")
	if err := os.WriteFile(path, input, 0600); err != nil {
		t.Fatal(err)
	}
	runner := New()
	probe, err := runner.Probe(t.Context(), path)
	if err != nil || probe.Container != "apng" {
		t.Fatalf("probe animated PNG = %q, %v", probe.Container, err)
	}
	for _, tc := range []struct {
		name   string
		render func() ([]byte, error)
	}{
		{"from bytes", func() ([]byte, error) {
			return runner.NormalizeArtwork(t.Context(), input, width, true)
		}},
		{"from file", func() ([]byte, error) {
			return runner.ScaleArtwork(t.Context(), path, width, true)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := tc.render()
			if err != nil {
				t.Fatal(err)
			}
			preview, err := png.Decode(bytes.NewReader(out))
			if err != nil {
				t.Fatal(err)
			}
			if preview.Bounds() != image.Rect(0, 0, width, height) {
				t.Fatalf("preview size = %v", preview.Bounds())
			}
			r, g, b, a := preview.At(width/2, height/2).RGBA()
			if r != 0xffff || g != 0 || b != 0 || a != 0xffff {
				t.Fatalf("expected the red first animation frame, got RGBA %x %x %x %x", r, g, b, a)
			}
		})
	}
}
