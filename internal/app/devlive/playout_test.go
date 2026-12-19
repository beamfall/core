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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/scrape"
)

// clip writes a test-pattern MP4 of the given length, or skips without FFmpeg.
func clip(t *testing.T, seconds string) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	path := filepath.Join(t.TempDir(), "clip.mp4")
	gen := exec.Command("ffmpeg", "-nostdin", "-loglevel", "error", // #nosec G204 -- fixed test argv.
		"-f", "lavfi", "-i", "testsrc=size=320x240:rate=25", "-f", "lavfi", "-i", "sine=frequency=440",
		"-t", seconds, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart", path)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("cannot generate fixture clip: %v %s", err, out)
	}
	return path
}

func serveClip(t *testing.T, path string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, path)
	}))
	t.Cleanup(server.Close)
	return server.URL + "/clip.mp4"
}

// loopbackEngine lets playProgramme's range proxy read a test server.
var loopbackEngine = scrape.New(scrape.WithInsecureLoopback())

// Two programmes played back to back through the range proxy, as the schedule
// airs them, join into one MPEG-TS whose video timestamps keep rising across the boundary.
func TestPrivatePlayoutEncodeBoundary(t *testing.T) {
	url := serveClip(t, clip(t, "2"))
	var stream bytes.Buffer
	for i, offset := range []time.Duration{0, 2 * time.Second} {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		before := stream.Len()
		err := playProgramme(ctx, loopbackEngine, &stream, programme{title: "fixture", url: url, seconds: 2}, 0, offset)
		cancel()
		if err != nil {
			t.Fatalf("programme %d: %v", i, err)
		}
		chunk := stream.Bytes()[before:]
		if len(chunk) < 188 || chunk[0] != 0x47 {
			t.Fatalf("programme %d produced no MPEG-TS (%d bytes)", i, len(chunk))
		}
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		return
	}
	joined := filepath.Join(t.TempDir(), "joined.ts")
	if err := os.WriteFile(joined, stream.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	probe, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0", joined).Output() // #nosec G204 -- fixed test argv.
	if err != nil || !strings.Contains(string(probe), "h264") || !strings.Contains(string(probe), "aac") {
		t.Fatalf("joined stream is not h264/aac: %q %v", probe, err)
	}
	packets, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0", "-show_entries", "packet=dts_time", "-of", "csv=p=0", joined).Output() // #nosec G204 -- fixed test argv.
	if err != nil {
		t.Fatal(err)
	}
	last, count := -1.0, 0
	for _, line := range strings.Fields(string(packets)) {
		dts, err := strconv.ParseFloat(strings.TrimSuffix(line, ","), 64)
		if err != nil {
			continue
		}
		if dts <= last {
			t.Fatalf("video dts went back at packet %d: %.3f after %.3f", count, dts, last)
		}
		last, count = dts, count+1
	}
	if last < 3.5 {
		t.Fatalf("second programme did not follow the first: last dts %.3f over %d packets", last, count)
	}
}

// A programme that overruns its slot is stopped at the slot's deadline.
func TestPrivatePlayoutEncodeDeadline(t *testing.T) {
	url := serveClip(t, clip(t, "30"))
	ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	started := time.Now()
	_ = playProgramme(ctx, loopbackEngine, &out, programme{title: "fixture", url: url, seconds: 30}, 0, 0)
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		t.Fatalf("encoder ended before its deadline after %v", time.Since(started))
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("encoder outlived its deadline by %v", elapsed)
	}
	if out.Len() < 188 || out.Bytes()[0] != 0x47 {
		t.Fatalf("no MPEG-TS before the deadline (%d bytes)", out.Len())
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
