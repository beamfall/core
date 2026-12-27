package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/beamfall/core/internal/apptest/testbinary"
	"github.com/beamfall/core/internal/ffmpeg"
)

// rlimitReport is the JSON the re-exec target prints so the parent can confirm
// the shim lowered the child's rlimits before exec.
type rlimitReport struct {
	NoFileCur uint64 `json:"nofile_cur"`
	NoFileMax uint64 `json:"nofile_max"`
	FSizeCur  uint64 `json:"fsize_cur"`
	FSizeMax  uint64 `json:"fsize_max"`
	CPUMax    uint64 `json:"cpu_max"`
}

// shimReportEnv, when set, makes TestMain print this process's current rlimits as
// rlimitReport JSON and exit — letting the shim test exec "the ffmpeg binary"
// (this very test binary) and read back the limits it inherited.
const shimReportEnv = "BEAMFALL_SHIM_TEST_REPORT"

var shimBinary = testbinary.New(".", ".", "beamfall")

// TestMain gives the test binary two extra roles the rlimit end-to-end test
// re-execs into, because a `go test` binary never calls package main's main()/
// run() — so the real ffmpeg-shim dispatch must be reproduced here:
//
//   - shim role: args start with "ffmpeg-shim" → run the real ffmpegShim
//     (applies rlimits, then execs the next arg). This is the genuine shim code
//     path under test, not a reimplementation.
//   - report role: the shim execs the test binary in report mode (gated on the
//     BEAMFALL_SHIM_TEST_REPORT env, which only the final child honors because
//     the shim role is checked first) → print the inherited rlimits and exit.
//
// Everything else runs the normal test suite.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "ffmpeg-shim" {
		if err := ffmpegShim(context.Background(), os.Args[2:]); err != nil {
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0) // unreachable on success (exec replaces the image)
	}
	// Confinement-probe roles (confine_spawn_test.go): exits when one applies.
	runConfineProbeRoles()
	if os.Getenv(shimReportEnv) != "" {
		rep := rlimitReport{}
		var l unix.Rlimit
		if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &l); err == nil {
			rep.NoFileCur, rep.NoFileMax = l.Cur, l.Max
		}
		if err := unix.Getrlimit(unix.RLIMIT_FSIZE, &l); err == nil {
			rep.FSizeCur, rep.FSizeMax = l.Cur, l.Max
		}
		if err := unix.Getrlimit(unix.RLIMIT_CPU, &l); err == nil {
			rep.CPUMax = l.Max
		}
		_ = json.NewEncoder(os.Stdout).Encode(rep)
		os.Exit(0)
	}
	defer shimBinary.Close()
	m.Run()
}

// TestParseShimArgs pins the shim argv parser: --ro/--rw collect their paths,
// "--" terminates the flag section, and the remainder is the verbatim command.
func TestParseShimArgs(t *testing.T) {
	req, err := parseShimArgs([]string{
		"--ro", "/media/in",
		"--rw", "/var/out",
		"--rw", "/tmp/seg",
		"--",
		"/usr/bin/ffmpeg", "-i", "/media/in/m.mkv",
	})
	if err != nil {
		t.Fatalf("parseShimArgs: %v", err)
	}
	if !reflect.DeepEqual(req.ro, []string{"/media/in"}) {
		t.Errorf("ro = %q", req.ro)
	}
	if !reflect.DeepEqual(req.rw, []string{"/var/out", "/tmp/seg"}) {
		t.Errorf("rw = %q", req.rw)
	}
	if !reflect.DeepEqual(req.argv, []string{"/usr/bin/ffmpeg", "-i", "/media/in/m.mkv"}) {
		t.Errorf("argv = %q", req.argv)
	}
	if req.requireLandlock {
		t.Error("requireLandlock set without --require-landlock")
	}
	if req.gpu != (gpuGrant{}) {
		t.Errorf("gpu = %+v without --dri or --nvidia", req.gpu)
	}
}

// TestParseShimArgsRequireLandlock pins the mandatory-confinement flag: it is a
// bare flag before "--", and the same token after "--" stays part of the
// verbatim command.
func TestParseShimArgsRequireLandlock(t *testing.T) {
	req, err := parseShimArgs([]string{
		"--require-landlock", "--", "/usr/bin/ffmpeg", "--require-landlock",
	})
	if err != nil {
		t.Fatalf("parseShimArgs: %v", err)
	}
	if !req.requireLandlock {
		t.Error("requireLandlock not set")
	}
	if len(req.ro) != 0 || len(req.rw) != 0 {
		t.Errorf("ro = %q, rw = %q, want none", req.ro, req.rw)
	}
	if !reflect.DeepEqual(req.argv, []string{"/usr/bin/ffmpeg", "--require-landlock"}) {
		t.Errorf("argv = %q", req.argv)
	}
}

// TestParseShimArgsDRI pins the GPU grant flag (CORE-2158): a bare flag before
// "--" that sets nothing else, and a verbatim token after it.
func TestParseShimArgsDRI(t *testing.T) {
	req, err := parseShimArgs([]string{
		"--dri", "--ro", "/media/in", "--", "/usr/bin/ffmpeg", "--dri",
	})
	if err != nil {
		t.Fatalf("parseShimArgs: %v", err)
	}
	if !req.gpu.dri {
		t.Error("dri not set")
	}
	if req.requireLandlock {
		t.Error("--dri set requireLandlock")
	}
	if !reflect.DeepEqual(req.ro, []string{"/media/in"}) || len(req.rw) != 0 {
		t.Errorf("ro = %q, rw = %q", req.ro, req.rw)
	}
	if !reflect.DeepEqual(req.argv, []string{"/usr/bin/ffmpeg", "--dri"}) {
		t.Errorf("argv = %q", req.argv)
	}
	if req, err := parseShimArgs([]string{"--", "/usr/bin/ffmpeg", "--dri"}); err != nil || req.gpu.dri {
		t.Errorf("--dri after -- set dri = %v (err %v)", req.gpu.dri, err)
	}
}

// TestParseShimArgsNVIDIA pins the NVIDIA grant flag (CORE-2182): a bare flag
// before "--" that sets no other grant, combinable with --dri, and a verbatim
// token after "--".
func TestParseShimArgsNVIDIA(t *testing.T) {
	req, err := parseShimArgs([]string{"--nvidia", "--rw", "/out", "--", "/usr/bin/ffmpeg", "--nvidia"})
	if err != nil {
		t.Fatalf("parseShimArgs: %v", err)
	}
	if req.gpu != (gpuGrant{nvidia: true}) || req.requireLandlock {
		t.Errorf("gpu = %+v, requireLandlock = %v, want the NVIDIA grant only", req.gpu, req.requireLandlock)
	}
	if !reflect.DeepEqual(req.rw, []string{"/out"}) || !reflect.DeepEqual(req.argv, []string{"/usr/bin/ffmpeg", "--nvidia"}) {
		t.Errorf("rw = %q, argv = %q", req.rw, req.argv)
	}
	if req, err := parseShimArgs([]string{"--dri", "--nvidia", "--", "/usr/bin/ffmpeg"}); err != nil || req.gpu != (gpuGrant{dri: true, nvidia: true}) {
		t.Errorf("--dri --nvidia gpu = %+v (err %v), want both grants", req.gpu, err)
	}
	if req, err := parseShimArgs([]string{"--", "/usr/bin/ffmpeg", "--nvidia"}); err != nil || req.gpu.nvidia {
		t.Errorf("--nvidia after -- set nvidia = %v (err %v)", req.gpu.nvidia, err)
	}
}

func TestParseShimArgsRejectsMissingCommand(t *testing.T) {
	if _, err := parseShimArgs([]string{"--ro", "/x", "--"}); err == nil {
		t.Fatal("parseShimArgs accepted an empty command after --")
	}
	if _, err := parseShimArgs([]string{"--ro", "/x"}); err == nil {
		t.Fatal("parseShimArgs accepted args with no -- terminator")
	}
	if _, err := parseShimArgs([]string{"--ro"}); err == nil {
		t.Fatal("parseShimArgs accepted --ro with no path")
	}
	if _, err := parseShimArgs([]string{"--bogus", "--", "/bin/true"}); err == nil {
		t.Fatal("parseShimArgs accepted an unknown flag")
	}
}

// TestFFmpegShimAppliesRlimits is the real end-to-end check of criterion (a) on
// darwin: it runs the shim (this test binary's ffmpeg-shim subcommand) which
// lowers its rlimits and execs "the ffmpeg binary" — here the same test binary
// in report mode — and confirms the exec'd child inherited the lowered limits.
// This exercises the genuine syscall path (Getrlimit/Setrlimit + syscall.Exec),
// not a mock. Landlock is not exercised here (Linux-only); only the portable
// rlimit + exec half runs on darwin.
func TestFFmpegShimAppliesRlimits(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	dir := t.TempDir()
	// Shim argv: confine to a real dir (so the parse succeeds), then exec this
	// binary in report mode as the stand-in "ffmpeg".
	cmd := exec.Command(self, append([]string{"ffmpeg-shim", "--ro", dir, "--"}, self)...) // #nosec G204 -- test re-executes its own test binary (os.Executable) with fixed arguments
	cmd.Env = append(os.Environ(), shimReportEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("shim run failed: %v\n%s", err, out)
	}
	// The report is the last JSON line (the shim itself is silent on success).
	line := lastJSONLine(string(out))
	if line == "" {
		t.Fatalf("no rlimit report in output:\n%s", out)
	}
	var rep rlimitReport
	if err := json.Unmarshal([]byte(line), &rep); err != nil {
		t.Fatalf("decode report %q: %v", line, err)
	}

	want := ffmpeg.DefaultRlimits()
	// NOFILE and FSIZE are enforced on darwin and Linux alike; assert the child
	// inherited exactly the lowered ceilings (the host defaults are far higher).
	if rep.NoFileMax != want.NoFile {
		t.Errorf("child RLIMIT_NOFILE max = %d, want %d (shim did not lower it)", rep.NoFileMax, want.NoFile)
	}
	if rep.NoFileCur != want.NoFile {
		t.Errorf("child RLIMIT_NOFILE cur = %d, want %d", rep.NoFileCur, want.NoFile)
	}
	if rep.FSizeMax != want.FSizeBytes {
		t.Errorf("child RLIMIT_FSIZE max = %d, want %d", rep.FSizeMax, want.FSizeBytes)
	}
	if rep.CPUMax != want.CPUSeconds {
		t.Errorf("child RLIMIT_CPU max = %d, want %d", rep.CPUMax, want.CPUSeconds)
	}
}

// TestParseShimArgsFileSize pins --fsize (CORE-2639): a positive byte count
// lowers the per-file ceiling, never raises it, and anything else is refused.
func TestParseShimArgsFileSize(t *testing.T) {
	req, err := parseShimArgs([]string{"--fsize", "268435456", "--rw", "/out", "--", "/usr/bin/ffmpeg"})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if req.fsize != 256<<20 || req.rlimits().FSizeBytes != 256<<20 {
		t.Fatalf("fsize %d, applied %d; want %d", req.fsize, req.rlimits().FSizeBytes, 256<<20)
	}
	def := ffmpeg.DefaultRlimits()
	if got := (ffmpegShimRequest{fsize: def.FSizeBytes * 2}).rlimits(); got != def {
		t.Fatalf("an --fsize above the default raised the ceilings: %+v, want %+v", got, def)
	}
	if got := (ffmpegShimRequest{}).rlimits(); got != def {
		t.Fatalf("no --fsize changed the ceilings: %+v, want %+v", got, def)
	}
	for _, bad := range [][]string{
		{"--fsize", "--", "/usr/bin/ffmpeg"},
		{"--fsize", "0", "--", "/usr/bin/ffmpeg"},
		{"--fsize", "-1", "--", "/usr/bin/ffmpeg"},
		{"--fsize", "1k", "--", "/usr/bin/ffmpeg"},
		{"--fsize"},
	} {
		if _, err := parseShimArgs(bad); err == nil {
			t.Errorf("parseShimArgs(%q) accepted a bad --fsize", bad)
		}
	}
}

// TestFFmpegShimAppliesFileSizeLimit proves the child inherits the lowered
// per-file ceiling --fsize asks for.
func TestFFmpegShimAppliesFileSizeLimit(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.Command(self, "ffmpeg-shim", "--fsize", "268435456", "--ro", t.TempDir(), "--", self) // #nosec G204 -- re-execs the test binary.
	cmd.Env = append(os.Environ(), shimReportEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("shim run failed: %v\n%s", err, out)
	}
	var rep rlimitReport
	if err := json.Unmarshal([]byte(lastJSONLine(string(out))), &rep); err != nil {
		t.Fatalf("decode report from %q: %v", out, err)
	}
	if rep.FSizeCur != 256<<20 || rep.FSizeMax != 256<<20 {
		t.Fatalf("child RLIMIT_FSIZE = %d/%d, want %d", rep.FSizeCur, rep.FSizeMax, 256<<20)
	}
}

// TestFFmpegShimRejectsBadArgs proves the shim surfaces a parse error rather
// than exec'ing something unexpected.
func TestFFmpegShimRejectsBadArgs(t *testing.T) {
	status := stubShimFailureExit(t)
	if err := ffmpegShim(context.Background(), []string{"--ro", "/x"}); err == nil {
		t.Fatal("ffmpegShim accepted args with no command")
	}
	if *status != ffmpeg.ShimFailureExitCode {
		t.Fatalf("shim failure exit = %d, want ffmpeg.ShimFailureExitCode (%d)", *status, ffmpeg.ShimFailureExitCode)
	}
}

// TestFFmpegShimFailureExitStatusIsDistinct runs the real shim as a child with
// an argv it must refuse and proves the parent sees ShimFailureExitCode, not
// the generic status 1 FFmpeg also uses for a failed decode (CORE-0700).
func TestFFmpegShimFailureExitStatusIsDistinct(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Skipf("os.Executable: %v", err)
	}
	cmd := exec.Command(exe, "ffmpeg-shim", "--ro", t.TempDir()) // #nosec G204 -- the test binary itself; no "--" command, so the shim refuses before exec
	out, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("shim child error = %v, want an exit status (output %q)", err, out)
	}
	if got := exitErr.ExitCode(); got != ffmpeg.ShimFailureExitCode {
		t.Fatalf("shim child exit = %d, want %d (output %q)", got, ffmpeg.ShimFailureExitCode, out)
	}
	if !strings.Contains(string(out), "ffmpeg-shim:") {
		t.Fatalf("shim child output %q lacks its diagnostic", out)
	}
}

// stubShimFailureExit replaces the shim's process exit for one in-process test
// and returns where the requested status is recorded (-1 when never called).
func stubShimFailureExit(t *testing.T) *int {
	t.Helper()
	status := -1
	prev := shimFailureExit
	shimFailureExit = func(code int) { status = code }
	t.Cleanup(func() { shimFailureExit = prev })
	return &status
}

func lastJSONLine(out string) string {
	var last string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "{") && strings.HasSuffix(l, "}") {
			last = l
		}
	}
	return last
}
