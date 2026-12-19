//go:build beamfall_dev_live && !beamfall_appstore

package devlive

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Two programmes encoded back to back, as at a programme boundary, both yield
// MPEG-TS on one clock, and a programme's deadline stops its encoder.
func TestPrivatePlayoutEncodeBoundary(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	clip := filepath.Join(t.TempDir(), "clip.mp4")
	gen := exec.Command("ffmpeg", "-nostdin", "-loglevel", "error", // #nosec G204 -- fixed test argv.
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=25", "-f", "lavfi", "-i", "sine=frequency=440",
		"-t", "30", "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart", clip)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("cannot generate fixture clip: %v %s", err, out)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, clip)
	}))
	defer server.Close()

	var stream bytes.Buffer
	for i, offset := range []time.Duration{0, 1500 * time.Millisecond} {
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		before := stream.Len()
		started := time.Now()
		err := encode(ctx, server.URL+"/clip.mp4", &stream, 0, offset)
		cancel()
		if ctx.Err() == nil {
			t.Fatalf("programme %d ended before its deadline: %v", i, err)
		}
		if elapsed := time.Since(started); elapsed > 5*time.Second {
			t.Fatalf("programme %d encoder outlived its deadline by %v", i, elapsed)
		}
		chunk := stream.Bytes()[before:]
		if len(chunk) < 188 || chunk[0] != 0x47 {
			t.Fatalf("programme %d produced no MPEG-TS (%d bytes)", i, len(chunk))
		}
	}
	if _, err := exec.LookPath("ffprobe"); err == nil {
		joined := filepath.Join(t.TempDir(), "joined.ts")
		if err := os.WriteFile(joined, stream.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		probe, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0", joined).Output() // #nosec G204 -- fixed test argv.
		if err != nil || !strings.Contains(string(probe), "h264") || !strings.Contains(string(probe), "aac") {
			t.Fatalf("joined stream is not h264/aac: %q %v", probe, err)
		}
	}
}

// FFmpeg's error output reaches the failure, bounded.
func TestPrivatePlayoutEncoderDiagnostics(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\necho 'Unknown encoder libx264' >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(script), 0o700); err != nil { // #nosec G306 -- the stand-in encoder must be executable.
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	err := encode(t.Context(), "http://127.0.0.1:1/x.mp4", &bytes.Buffer{}, 0, 0)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || !strings.Contains(err.Error(), "Unknown encoder libx264") {
		t.Fatalf("encoder failure lost its cause: %v", err)
	}
	var b tailBuffer
	_, _ = b.Write(bytes.Repeat([]byte("x"), 4*tailLimit))
	if len(b.String()) != tailLimit {
		t.Fatalf("diagnostic not bounded: %d", len(b.String()))
	}
}
