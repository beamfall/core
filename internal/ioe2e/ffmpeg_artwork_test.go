//go:build io_e2e

package ioe2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestFrameArtworkJourney renders one frame of real media to in-memory JPEG
// artwork bytes.
//
// io:ffmpeg-frame-artwork
func TestFrameArtworkJourney(t *testing.T) {
	r := newRunner(t)
	src := fixtures(t).Path("av_basic")

	data, err := r.FrameArtwork(ctx(t), src, 1.0, 160)
	if err != nil {
		t.Fatalf("FrameArtwork(%s): %v", src, err)
	}
	if len(data) == 0 {
		t.Fatal("FrameArtwork returned no bytes")
	}
}

// TestNormalizeArtworkJourney re-encodes real image bytes (a rendered frame)
// in memory, both as JPEG and as PNG.
//
// io:ffmpeg-normalize-artwork
func TestNormalizeArtworkJourney(t *testing.T) {
	r := newRunner(t)
	seed, err := r.FrameArtwork(ctx(t), fixtures(t).Path("av_basic"), 1.0, 320)
	if err != nil {
		t.Fatalf("FrameArtwork seed: %v", err)
	}
	for _, png := range []bool{false, true} {
		data, err := r.NormalizeArtwork(ctx(t), seed, 120, png)
		if err != nil {
			t.Fatalf("NormalizeArtwork(png=%v): %v", png, err)
		}
		if len(data) == 0 {
			t.Fatalf("NormalizeArtwork(png=%v) returned no bytes", png)
		}
	}
}

// TestScaleArtworkJourney scales a real image file (a grabbed frame) to
// in-memory artwork bytes.
//
// io:ffmpeg-scale-artwork
func TestScaleArtworkJourney(t *testing.T) {
	r := newRunner(t)
	frame := filepath.Join(t.TempDir(), "frame.png")
	if err := r.FrameGrab(ctx(t), fixtures(t).Path("av_basic"), 1.0, 320, frame); err != nil {
		t.Fatalf("FrameGrab seed: %v", err)
	}
	data, err := r.ScaleArtwork(ctx(t), frame, 80, true)
	if err != nil {
		t.Fatalf("ScaleArtwork(%s): %v", frame, err)
	}
	if len(data) == 0 {
		t.Fatal("ScaleArtwork returned no bytes")
	}
}

// TestEmbeddedArtworkJourney extracts the attached cover from a real audio
// file, and returns nothing for a file without one.
//
// io:ffmpeg-embedded-artwork
func TestEmbeddedArtworkJourney(t *testing.T) {
	r := newRunner(t)
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skipf("ffmpeg not available: %v", err)
	}
	dir := t.TempDir()
	cover := filepath.Join(dir, "cover.png")
	if err := r.FrameGrab(ctx(t), fixtures(t).Path("av_basic"), 1.0, 160, cover); err != nil {
		t.Fatalf("FrameGrab seed: %v", err)
	}
	audio := fixtures(t).Path("audio_sine")
	withCover := filepath.Join(dir, "with_cover.m4a")
	// #nosec G204 -- resolved FFmpeg path, fixture inputs and t.TempDir output.
	cmd := exec.CommandContext(ctx(t), ffmpegPath, "-v", "error", "-i", audio, "-i", cover,
		"-map", "0:a", "-map", "1:v", "-c:a", "aac", "-c:v", "png",
		"-disposition:v:0", "attached_pic", "-y", withCover)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mux cover: %v\n%s", err, out)
	}
	if _, err := os.Stat(withCover); err != nil {
		t.Fatalf("muxed file: %v", err)
	}

	data, err := r.EmbeddedArtwork(ctx(t), withCover, 120)
	if err != nil {
		t.Fatalf("EmbeddedArtwork(%s): %v", withCover, err)
	}
	if len(data) == 0 {
		t.Fatal("EmbeddedArtwork returned no bytes for a file with a cover")
	}

	none, err := r.EmbeddedArtwork(ctx(t), audio, 120)
	if err != nil {
		t.Fatalf("EmbeddedArtwork(%s) without cover: %v", audio, err)
	}
	if len(none) != 0 {
		t.Fatalf("EmbeddedArtwork without cover returned %d bytes", len(none))
	}
}
