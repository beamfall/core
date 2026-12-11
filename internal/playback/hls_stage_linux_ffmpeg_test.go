//go:build linux && ffmpeg

package playback

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/store"
)

// landlockABI asks the kernel for its Landlock ABI version; 0 means none.
func landlockABI() int {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0
	}
	return int(abi) // #nosec G115 -- the kernel returns a small ABI version
}

// fileOutputRunner exposes only the real Runner's file-output launches. The
// Runner also implements uploadedTranscoder, which Sessions prefers (CORE-3940),
// and uploaded runs are never staged.
type fileOutputRunner struct{ runner *ffmpeg.Runner }

func (f fileOutputRunner) StartHLS(ctx context.Context, src, dir string, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return f.runner.StartHLS(ctx, src, dir, rendition)
}

func (f fileOutputRunner) StartHLSSegments(ctx context.Context, src, dir string, startSegment, segmentSeconds int, rendition ffmpeg.Rendition) (*ffmpeg.HLSProcess, error) {
	return f.runner.StartHLSSegments(ctx, src, dir, startSegment, segmentSeconds, rendition)
}

// stageDirsIn lists rungDir's stage directories.
func stageDirsIn(t *testing.T, rungDir string) []string {
	t.Helper()
	var out []string
	for _, name := range generationDirs(t, rungDir) {
		if strings.HasPrefix(name, stageDirPrefix) {
			out = append(out, name)
		}
	}
	return out
}

// TestStagedRunUnderLandlockShim runs staged composed timed-text encodes with
// real FFmpeg through the production hardening shim on a Landlock kernel, so
// the stage directory is the encoder's only read-write grant. A cold launch
// and a far-seek restart of the composed rung must each publish a validated
// init and fragment, and the restart must remove the first generation.
func TestStagedRunUnderLandlockShim(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not available")
	}
	if abi := landlockABI(); abi < 3 {
		t.Fatalf("kernel Landlock ABI %d: this lane must enforce Landlock (ABI >= 3)", abi)
	}
	bin := filepath.Join(t.TempDir(), "beamfall")
	// #nosec G204 -- bin is an output under this test's temporary directory.
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../cmd/beamfall").CombinedOutput(); err != nil {
		t.Fatalf("build beamfall: %v\n%s", err, out)
	}
	audio := filepath.Join(t.TempDir(), "song.mp3")
	// #nosec G204 -- audio is an output under this test's temporary directory.
	if out, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=duration=180", "-y", audio).CombinedOutput(); err != nil {
		t.Fatalf("synthesize audio: %v\n%s", err, out)
	}
	runner := ffmpeg.New()
	runner.SetHardeningShim(bin)
	runner.SetEncodePolicy(ffmpeg.EncodePolicy{SoftwareOnly: true})
	sessions := newTestSessions(t, fileOutputRunner{runner}, t.TempDir(), nil)
	sessions.stagedOutput = true
	sessions.SetPictureComposer(func(context.Context, store.MediaID, string) (ComposedPicture, bool, error) {
		return ComposedPicture{TimedText: composedTestText}, true, nil
	})
	key := SessionKey{SessionID: "session-staged-shim", MediaID: "media-song"}
	shape := StreamShape{ComposedPicture: true}
	fetch := func(name string) string {
		t.Helper()
		path, err := sessions.FilePathShaped(t.Context(), key, audio, 180, 0, 0, false, false,
			copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, shape, PriorityNormal, name)
		if err != nil {
			t.Fatalf("%s through the staged shim run: %v", name, err)
		}
		return path
	}
	rungDir := filepath.Join(filepath.Dir(fetch(masterPlaylistName)), ComposedRungID)
	assertPlayable := func(segment string) {
		t.Helper()
		path := fetch(ComposedRungID + "/" + segment)
		if filepath.Dir(path) != rungDir {
			t.Fatalf("%s served from %s, want the rung directory", segment, path)
		}
		f, err := os.Open(path) // #nosec G304 -- path is beneath the test's scratch directory.
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		if hasMedia, err := fragmentHasMedia(f, info.Size()); err != nil || !hasMedia {
			t.Fatalf("%s: media %v err %v", segment, hasMedia, err)
		}
		if init, err := os.Stat(fetch(ComposedRungID + "/" + initSegmentName)); err != nil || init.Size() == 0 {
			t.Fatalf("public init: %v", err)
		}
	}

	assertPlayable("seg00000.m4s")
	first := stageDirsIn(t, rungDir)
	t.Logf("cold launch stage dirs: %v", first)

	// A seek far past the frontier restarts the composed rung.
	assertPlayable("seg00060.m4s")
	restarted := stageDirsIn(t, rungDir)
	t.Logf("restart stage dirs: %v", restarted)
	if len(first) != 1 || len(restarted) != 1 || first[0] == restarted[0] {
		t.Fatalf("stage dirs: cold %v, after restart %v; want one running generation each, replaced", first, restarted)
	}
	if err := sessions.Close(); err != nil {
		t.Fatal(err)
	}
	waitNoGenerationDirs(t, rungDir)
}
