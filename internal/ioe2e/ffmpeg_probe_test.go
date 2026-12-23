//go:build io

package ioe2e

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// TestProbeJourney exercises the ffmpeg probe path over real generated media.
//
// io:ffmpeg-probe
func TestProbeJourney(t *testing.T) {
	r := newRunner(t)
	src := fixtures(t).Path("av_basic")

	p, err := r.Probe(ctx(t), src)
	if err != nil {
		t.Fatalf("Probe(%s): %v", src, err)
	}
	if !p.HasVideo {
		t.Errorf("av_basic probed HasVideo=false, want true")
	}
	if p.VideoCodec != "h264" {
		t.Errorf("av_basic VideoCodec=%q, want h264", p.VideoCodec)
	}
	if p.DurationSeconds < 1 {
		t.Errorf("av_basic DurationSeconds=%d, want >=1", p.DurationSeconds)
	}
	if p.VideoWidth != 640 || p.VideoHeight != 360 {
		t.Errorf("av_basic frame size=%dx%d, want 640x360", p.VideoWidth, p.VideoHeight)
	}
}

// TestProbeOriginJourney verifies that the worker probes an already-open file
// even when the display name cannot be used to reopen it, then hashes all bytes.
//
// io:ffmpeg-probe-origin
func TestProbeOriginJourney(t *testing.T) {
	r := newRunner(t)
	media := fixtures(t)
	src := media.Path("av_basic")
	f, err := os.OpenInRoot(filepath.Dir(src), filepath.Base(src))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	p, err := r.ProbeOrigin(ctx(t), f, filepath.Join(t.TempDir(), "display-only.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	if !p.HasVideo || p.VideoCodec != "h264" || p.VideoWidth != 640 || p.VideoHeight != 360 || p.AudioCodec != "aac" {
		t.Fatalf("unexpected satellite probe: video=%s %dx%d audio=%s", p.VideoCodec, p.VideoWidth, p.VideoHeight, p.AudioCodec)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	if got, want := hex.EncodeToString(h.Sum(nil)), media.Digest("av_basic"); got != want {
		t.Fatalf("fixture digest after ProbeOrigin = %s, want %s", got, want)
	}
}
