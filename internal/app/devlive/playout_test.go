//go:build beamfall_dev_live && !beamfall_appstore

package devlive

import (
	"bytes"
	"context"
	"crypto/rand"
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
// airs them, join into one MPEG-TS whose video and audio timestamps keep
// rising across the boundary, whether the viewer tuned in at a programme's
// start or part way through.
func TestPrivatePlayoutEncodeBoundary(t *testing.T) {
	url := serveClip(t, clip(t, "2"))
	for _, seek := range []time.Duration{0, 500 * time.Millisecond} {
		t.Run(seek.String(), func(t *testing.T) {
			var stream bytes.Buffer
			plays := []struct{ seek, offset time.Duration }{{seek, 0}, {0, 2*time.Second - seek}}
			for i, play := range plays {
				ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
				before := stream.Len()
				err := playProgramme(ctx, loopbackEngine, &stream, programme{title: "fixture", url: url, seconds: 2}, play.seek, play.offset)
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
			// Both tracks must reach well into the second programme.
			for _, track := range []string{"v:0", "a:0"} {
				if last := risingDTS(t, joined, track); last < 3.5-seek.Seconds() {
					t.Fatalf("second programme did not follow the first on %s: last dts %.3f", track, last)
				}
			}
		})
	}
}

// risingDTS fails unless each packet of the stream starts at or after the
// previous packet's end, and returns the last dts.
func risingDTS(t *testing.T, path, stream string) float64 {
	t.Helper()
	packets, err := exec.Command("ffprobe", "-v", "error", "-select_streams", stream, "-show_entries", "packet=dts_time,duration_time", "-of", "csv=p=0", path).Output() // #nosec G204 -- fixed test argv.
	if err != nil {
		t.Fatal(err)
	}
	last, end, count := -1.0, -1.0, 0
	for _, line := range strings.Fields(string(packets)) {
		fields := strings.Split(strings.TrimSuffix(line, ","), ",")
		dts, err := strconv.ParseFloat(fields[0], 64)
		if err != nil {
			continue
		}
		duration := 0.0
		if len(fields) > 1 {
			duration, _ = strconv.ParseFloat(fields[1], 64)
		}
		if dts <= last || dts < end-0.0005 {
			t.Fatalf("%s dts went back at packet %d: %.4f after %.4f (previous ended %.4f)", stream, count, dts, last, end)
		}
		last, end, count = dts, dts+duration, count+1
	}
	if count == 0 {
		t.Fatalf("%s has no packets", stream)
	}
	return last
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
	err := encode(t.Context(), "http://127.0.0.1:1/x.mp4", &bytes.Buffer{}, 0, 0, time.Second)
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

// Hostile encoder input is refused before FFmpeg starts (Aikido core #75).
func TestPrivatePlayoutRefusesHostileEncoderInput(t *testing.T) {
	bin := t.TempDir()
	marker := filepath.Join(bin, "ran")
	// A redirection, not touch: PATH holds only the stand-in.
	script := "#!/bin/sh\n: >'" + marker + "'\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "ffmpeg"), []byte(script), 0o700); err != nil { // #nosec G306 -- the stand-in encoder must be executable.
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	for _, tc := range []struct {
		name         string
		url          string
		seek, offset time.Duration
	}{
		{"option", "-f lavfi -i testsrc", 0, 0},
		{"option url", "-http://127.0.0.1:1/x.mp4", 0, 0},
		{"file", "file:///etc/passwd", 0, 0},
		{"remote host", "http://example.com:80/x.mp4", 0, 0},
		{"private address", "http://10.0.0.1:80/x.mp4", 0, 0},
		{"no port", "http://127.0.0.1/x.mp4", 0, 0},
		{"zero port", "http://127.0.0.1:0/x.mp4", 0, 0},
		{"userinfo", "http://a@127.0.0.1:1/x.mp4", 0, 0},
		{"query", "http://127.0.0.1:1/x.mp4?a=b", 0, 0},
		{"fragment", "http://127.0.0.1:1/x.mp4#a", 0, 0},
		{"traversal", "http://127.0.0.1:1/../x.mp4", 0, 0},
		{"encoded", "http://127.0.0.1:1/%2Dx.mp4", 0, 0},
		{"concat", "concat:http://127.0.0.1:1/x.mp4", 0, 0},
		{"negative seek", "http://127.0.0.1:1/x.mp4", -time.Second, 0},
		{"negative offset", "http://127.0.0.1:1/x.mp4", 0, -time.Second},
	} {
		err := encode(t.Context(), tc.url, &bytes.Buffer{}, tc.seek, tc.offset, time.Second)
		if !errors.Is(err, errUnsafeEncodeInput) {
			t.Errorf("%s: encode(%q) = %v, want refusal", tc.name, tc.url, err)
		}
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("FFmpeg ran for refused input: %v", err)
	}
	for _, ok := range []string{"http://127.0.0.1:41234/" + rand.Text() + ".mp4", "http://[::1]:8080/x.mp4"} {
		if err := checkEncodeInput(ok, time.Second, time.Second); err != nil {
			t.Errorf("checkEncodeInput(%q) = %v, want accepted", ok, err)
		}
	}
}
