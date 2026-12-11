//go:build linux && ffmpeg

package playback

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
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

// encoderPIDWriting finds the process whose argv names a path inside dir.
func encoderPIDWriting(t *testing.T, dir string) (int, string) {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", e.Name(), "cmdline")) // #nosec G304 -- a /proc entry.
		if err != nil {
			continue
		}
		argv := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
		for _, arg := range argv {
			if strings.HasPrefix(arg, dir+string(filepath.Separator)) {
				return pid, argv[0]
			}
		}
	}
	t.Fatalf("no running process writes into %s", dir)
	return 0, ""
}

// maxFileSize reads the soft and hard RLIMIT_FSIZE of pid from /proc.
func maxFileSize(t *testing.T, pid int) (soft, hard string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "limits")) // #nosec G304 -- a /proc entry.
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if rest, ok := strings.CutPrefix(line, "Max file size"); ok {
			if f := strings.Fields(rest); len(f) >= 2 {
				return f[0], f[1]
			}
		}
	}
	t.Fatalf("no Max file size in /proc/%d/limits:\n%s", pid, raw)
	return "", ""
}

// TestStagedRunPerFileRlimitUnderShim proves a staged run's real FFmpeg,
// launched through the production hardening shim, runs with the per-run
// RLIMIT_FSIZE of stagedFileSizeLimit (CORE-2639), not the 32 GiB default.
func TestStagedRunPerFileRlimitUnderShim(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not available")
	}
	bin := filepath.Join(t.TempDir(), "beamfall")
	// #nosec G204 -- bin is an output under this test's temporary directory.
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../cmd/beamfall").CombinedOutput(); err != nil {
		t.Fatalf("build beamfall: %v\n%s", err, out)
	}
	// A long source keeps the encoder running while the test inspects it.
	const seconds = 1800
	audio := filepath.Join(t.TempDir(), "song.mp3")
	// #nosec G204 -- audio is an output under this test's temporary directory.
	if out, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=duration="+strconv.Itoa(seconds), "-y", audio).CombinedOutput(); err != nil {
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
	key := SessionKey{SessionID: "session-staged-fsize", MediaID: "media-song"}
	fetch := func(name string) string {
		t.Helper()
		path, err := sessions.FilePathShaped(t.Context(), key, audio, seconds, 0, 0, false, false,
			copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, StreamShape{ComposedPicture: true}, PriorityNormal, name)
		if err != nil {
			t.Fatalf("%s through the staged shim run: %v", name, err)
		}
		return path
	}
	rungDir := filepath.Join(filepath.Dir(fetch(masterPlaylistName)), ComposedRungID)
	fetch(ComposedRungID + "/seg00000.m4s")
	stages := stageDirsIn(t, rungDir)
	if len(stages) != 1 {
		t.Fatalf("stage dirs %v, want the one running generation", stages)
	}

	pid, exe := encoderPIDWriting(t, filepath.Join(rungDir, stages[0]))
	soft, hard := maxFileSize(t, pid)
	t.Logf("encoder pid %d (%s) Max file size soft %s hard %s", pid, exe, soft, hard)
	if filepath.Base(exe) != "ffmpeg" {
		t.Fatalf("process writing the stage is %s, want ffmpeg exec'd by the shim", exe)
	}
	want := strconv.Itoa(stagedFileSizeLimit)
	if soft != want || hard != want {
		t.Fatalf("staged encoder RLIMIT_FSIZE soft %s hard %s, want %s", soft, hard, want)
	}
	if err := sessions.Close(); err != nil {
		t.Fatal(err)
	}
	waitNoGenerationDirs(t, rungDir)
}

// TestUploadedRunUnderLandlockShim is TestStagedRunUnderLandlockShim for the
// production launch, an uploaded run whose stage is encderiv's Unix socket
// output (CORE-4202): real FFmpeg through the production hardening shim on a
// Landlock kernel with no read-write grant at all. A cold launch and a
// far-seek restart of the composed rung must each publish a validated init
// and fragment.
func TestUploadedRunUnderLandlockShim(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not available")
	}
	if abi := landlockABI(); abi < 3 {
		t.Fatalf("kernel Landlock ABI %d: this lane must enforce Landlock (ABI >= 3)", abi)
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "beamfall")
	// #nosec G204 -- bin is an output under this test's temporary directory.
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../cmd/beamfall").CombinedOutput(); err != nil {
		t.Fatalf("build beamfall: %v\n%s", err, out)
	}
	// The shim the Runner launches logs its argv, then runs the real shim.
	argvLog := filepath.Join(tmp, "shim-argv.log")
	shim := filepath.Join(tmp, "shim.sh")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done >>'" + argvLog + "'\necho '#end' >>'" + argvLog + "'\nexec '" + bin + "' \"$@\"\n"
	if err := os.WriteFile(shim, []byte(script), 0o700); err != nil { // #nosec G306 -- the test's own executable wrapper
		t.Fatal(err)
	}
	audio := filepath.Join(tmp, "song.mp3")
	// #nosec G204 -- audio is an output under this test's temporary directory.
	if out, err := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=duration=180", "-y", audio).CombinedOutput(); err != nil {
		t.Fatalf("synthesize audio: %v\n%s", err, out)
	}
	runner := ffmpeg.New()
	runner.SetHardeningShim(shim)
	runner.SetEncodePolicy(ffmpeg.EncodePolicy{SoftwareOnly: true})
	sessions := newTestSessions(t, runner, t.TempDir(), nil)
	sessions.stagedOutput = true
	sessions.SetPictureComposer(func(context.Context, store.MediaID, string) (ComposedPicture, bool, error) {
		return ComposedPicture{TimedText: composedTestText}, true, nil
	})
	key := SessionKey{SessionID: "session-uploaded-shim", MediaID: "media-song"}
	shape := StreamShape{ComposedPicture: true}
	fetch := func(name string) string {
		t.Helper()
		path, err := sessions.FilePathShaped(t.Context(), key, audio, 180, 0, 0, false, false,
			copyEvidenceCaps(), VideoSignal{}, -1, ffmpeg.AudioProfile{}, nil, shape, PriorityNormal, name)
		if err != nil {
			t.Fatalf("%s through the uploaded shim run: %v", name, err)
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
	// A seek far past the frontier restarts the composed rung.
	assertPlayable("seg00060.m4s")
	if left := generationDirs(t, rungDir); len(left) != 0 {
		t.Fatalf("an uploaded run made generation directories: %v", left)
	}
	if err := sessions.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(argvLog) // #nosec G304 -- the test's own log
	if err != nil {
		t.Fatalf("the shim was not used: %v", err)
	}
	launches := 0
	for _, argv := range strings.Split(strings.TrimSuffix(string(raw), "#end\n"), "#end\n") {
		args := strings.Split(strings.TrimSuffix(argv, "\n"), "\n")
		if len(args) == 0 || args[0] != "ffmpeg-shim" {
			continue
		}
		flags, _, _ := strings.Cut(argv, "\n--\n")
		if !strings.Contains(argv, "unix:") {
			continue // a probe, not an encoder launch
		}
		launches++
		if strings.Contains("\n"+flags+"\n", "\n--rw\n") {
			t.Fatalf("an uploaded encoder launch has a read-write grant:\n%s", flags)
		}
	}
	if launches < 2 {
		t.Fatalf("shim saw %d uploaded encoder launches, want the cold launch and the restart", launches)
	}
}
