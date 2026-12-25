package ffmpeg

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// forbiddenCapturePatterns are the raw exec-and-capture calls production ffmpeg
// code must never make: they buffer unbounded child output and reap nothing on
// cancel/timeout. Every production spawn goes through the bounded fail-closed
// supervisor (Runner.run/runWith/supervise) instead. supervisor.go is the one
// file allowed to touch the exec plumbing directly.
var forbiddenCapturePatterns = []string{".CombinedOutput()", ".Output()", "cmd.Run()"}

// supervisorSourceFile is the single production file exempt from the raw-capture
// ban — it IS the supervisor, so it owns Start/Wait/kill on the child.
const supervisorSourceFile = "supervisor.go"

// TestNoRawExecCaptureInProductionCode enforces "prohibit raw production exec/
// capture": a static scan of every non-test .go file in the
// package fails if any raw capture call survives outside the supervisor. This is
// the guard that keeps a future spawn from bypassing the bounded supervisor.
func TestNoRawExecCaptureInProductionCode(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if name == supervisorSourceFile {
			continue
		}
		data, err := os.ReadFile(name) // #nosec G304 -- test scans this package's own source files by name
		if err != nil {
			t.Fatal(err)
		}
		src := string(data)
		for _, bad := range forbiddenCapturePatterns {
			if strings.Contains(src, bad) {
				t.Errorf("%s contains raw capture %q — route the spawn through the bounded supervisor (Runner.run/runWith)", name, bad)
			}
		}
	}
}

// TestInputProtocolArgsIsLeastPrivilege pins the least-privilege format and
// protocol allowlists: local files only, and single-resource formats only
// (no hls, dash, concat, subfile, or multi-file image sequence demuxers).
func TestInputProtocolArgsIsLeastPrivilege(t *testing.T) {
	got := inputProtocolArgs()
	want := []string{
		"-format_whitelist", productionFormatAllowlist,
		"-protocol_whitelist", "file",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("inputProtocolArgs() = %v, want %v", got, want)
	}
	formats := strings.Split(productionFormatAllowlist, ",")
	for _, forbidden := range []string{"hls", "dash", "webm_dash_manifest", "concat", "subfile", "image2", "image2pipe", "lavfi"} {
		if slices.Contains(formats, forbidden) {
			t.Fatalf("productionFormatAllowlist must not contain %q", forbidden)
		}
	}
}

// TestSyntheticInputArgsIsLeastPrivilege pins syntheticInputArgs to lavfi +
// file-only protocol, strictly for internal synthetic probes.
func TestSyntheticInputArgsIsLeastPrivilege(t *testing.T) {
	got := syntheticInputArgs()
	want := []string{
		"-format_whitelist", "lavfi",
		"-protocol_whitelist", "file",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("syntheticInputArgs() = %v, want %v", got, want)
	}
}

// TestHLSArgsCarryFileOnlyProtocolAllowlist proves the shipping transcode path
// applies the least-privilege allowlist as an input option immediately before
// the -i it guards.
func TestHLSArgsCarryFileOnlyProtocolAllowlist(t *testing.T) {
	args := hlsArgs("/src/movie.mkv", "/out", Rendition{Height: 720, VideoKbps: 4000})
	iIdx := slices.Index(args, "-i")
	if iIdx < 2 {
		t.Fatalf("no -i in hlsArgs output: %v", args)
	}
	if args[iIdx-2] != "-protocol_whitelist" || args[iIdx-1] != "file" {
		t.Fatalf("protocol allowlist not immediately before -i: %v", args)
	}
}

// TestProtocolAllowlistDeniesNetworkInput proves the allowlist actually denies a
// network protocol at the ffmpeg layer: ffprobe with `-protocol_whitelist file`
// rejects an http input up front (before any network I/O) rather than dialing
// out. This is the defense-in-depth that stops a crafted container from making
// ffmpeg fetch a URL.
func TestProtocolAllowlistDeniesNetworkInput(t *testing.T) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed; skipping real-binary protocol-denial test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// A link-local address that will not be dialed: the whitelist rejects the
	// protocol before any connection attempt.
	args := append(append([]string{"-v", "error"}, inputProtocolArgs()...),
		"-i", "http://169.254.169.254/latest/meta-data")
	out, err := exec.CommandContext(ctx, ffprobe, args...).CombinedOutput() // #nosec G204 -- fixed test args: file-only allowlist + a static URL
	if err == nil {
		t.Fatalf("ffprobe accepted an http input under a file-only allowlist:\n%s", out)
	}
	lower := strings.ToLower(string(out))
	if !strings.Contains(lower, "whitelist") && !strings.Contains(lower, "protocol") {
		t.Fatalf("http input failed for an unexpected reason (want a protocol/whitelist rejection):\n%s", out)
	}
}

// TestFormatAllowlistDeniesForbiddenDemuxers proves -format_whitelist rejects
// multi-file / playlist demuxers such as concat and hls at the ffmpeg layer.
func TestFormatAllowlistDeniesForbiddenDemuxers(t *testing.T) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed; skipping real-binary format-denial test")
	}
	dir := t.TempDir()
	concatFile := dir + "/list.txt"
	if err := os.WriteFile(concatFile, []byte("ffconcat version 1.0\nfile '/etc/passwd'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := append(append([]string{"-v", "error"}, inputProtocolArgs()...),
		"-f", "concat", "-i", concatFile)
	out, err := exec.CommandContext(ctx, ffprobe, args...).CombinedOutput() // #nosec G204 -- fixed test args
	if err == nil {
		t.Fatalf("ffprobe accepted a concat input under the format allowlist:\n%s", out)
	}
	lower := strings.ToLower(string(out))
	if !strings.Contains(lower, "whitelist") && !strings.Contains(lower, "format") && !strings.Contains(lower, "concat") {
		t.Fatalf("concat input failed for an unexpected reason:\n%s", out)
	}
}

// TestFormatAllowlistDeniesLavfi proves inputProtocolArgs rejects virtual
// filtergraph inputs (-f lavfi) at the ffprobe layer while syntheticInputArgs
// permits them.
func TestFormatAllowlistDeniesLavfi(t *testing.T) {
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not installed; skipping real-binary lavfi-denial test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := append(append([]string{"-v", "error"}, inputProtocolArgs()...),
		"-f", "lavfi", "-i", "color=c=black:s=16x16:d=0.1")
	out, err := exec.CommandContext(ctx, ffprobe, args...).CombinedOutput() // #nosec G204 -- fixed test args
	if err == nil {
		t.Fatalf("ffprobe accepted a lavfi input under production inputProtocolArgs:\n%s", out)
	}
	lower := strings.ToLower(string(out))
	if !strings.Contains(lower, "whitelist") && !strings.Contains(lower, "format") && !strings.Contains(lower, "lavfi") {
		t.Fatalf("lavfi input failed for an unexpected reason:\n%s", out)
	}

	okArgs := append(append([]string{"-v", "error"}, syntheticInputArgs()...),
		"-f", "lavfi", "-i", "color=c=black:s=16x16:d=0.1")
	okOut, okErr := exec.CommandContext(ctx, ffprobe, okArgs...).CombinedOutput() // #nosec G204 -- fixed test args
	if okErr != nil {
		t.Fatalf("ffprobe rejected a lavfi input under syntheticInputArgs: %v\n%s", okErr, okOut)
	}
}

// TestScaleArtworkRejectsHLSPlaylistDisguisedAsJPEG proves the real
// ScaleArtwork path applies -format_whitelist so a playlist file named .jpg
// cannot trigger secondary reads via the HLS demuxer.
func TestScaleArtworkRejectsHLSPlaylistDisguisedAsJPEG(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed; skipping real-binary artwork format-denial test")
	}
	dir := t.TempDir()
	secret := dir + "/secret.ts"
	if err := os.WriteFile(secret, []byte("not-a-video"), 0o600); err != nil {
		t.Fatal(err)
	}
	playlist := dir + "/cover.jpg"
	body := "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:1\n#EXTINF:1.0,\n" + secret + "\n#EXT-X-ENDLIST\n"
	if err := os.WriteFile(playlist, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r := New()
	if _, err := r.ScaleArtwork(ctx, playlist, 64, false); err == nil {
		t.Fatal("ScaleArtwork accepted an HLS playlist disguised as .jpg")
	} else if lower := strings.ToLower(err.Error()); !strings.Contains(lower, "whitelist") && !strings.Contains(lower, "format") && !strings.Contains(lower, "invalid data") && !strings.Contains(lower, "hls") {
		t.Fatalf("ScaleArtwork failed for an unexpected reason: %v", err)
	}
}

// TestProductionInputWhitelistAlwaysIncludesFormatAllowlist prevents new or
// edited ffmpeg callers from passing bare -protocol_whitelist without
// -format_whitelist (CORE-5153).
func TestProductionInputWhitelistAlwaysIncludesFormatAllowlist(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		if name == "supervisor.go" || name == "artwork_memory.go" {
			continue
		}
		data, err := os.ReadFile(name) // #nosec G304 -- reading package source files
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), `"-protocol_whitelist", productionProtocolAllowlist`) {
			t.Errorf("%s passes bare productionProtocolAllowlist; use inputProtocolArgs()", name)
		}
	}
}
