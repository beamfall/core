package ffmpeg

import (
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestSandboxProfileDenyDefault asserts the generated SBPL profile is deny-all
// by default and grants exactly the allow-list paths: read-only
// for inputs, read+write for the staging/trash root, and no network.
func TestSandboxProfileDenyDefault(t *testing.T) {
	profile := sandboxProfile([]string{"/lib/in"}, []string{"/lib/stage"})

	mustContain := []string{
		"(deny default)",
		`(import "system.sb")`,
		"(deny network*)",
		`(allow file-read* (subpath "/lib/in"))`,
		`(allow file-read* (subpath "/lib/stage"))`,
		`(allow file-write* (subpath "/lib/stage"))`,
	}
	for _, want := range mustContain {
		if !strings.Contains(profile, want) {
			t.Errorf("profile missing %q\n---\n%s", want, profile)
		}
	}
	// A read-only input must never gain a write grant.
	if strings.Contains(profile, `(allow file-write* (subpath "/lib/in"))`) {
		t.Errorf("read-only input was granted write:\n%s", profile)
	}
}

// TestSandboxProfileQuotesMetacharacters asserts a path containing SBPL string
// metacharacters cannot break out of the quoted literal.
func TestSandboxProfileQuotesMetacharacters(t *testing.T) {
	profile := sandboxProfile([]string{`/lib/a"b\c`}, nil)
	if !strings.Contains(profile, `(subpath "/lib/a\"b\\c")`) {
		t.Errorf("metacharacters not escaped:\n%s", profile)
	}
}

// TestSandboxRuleSkipsEmpty asserts an empty allow-list path emits no rule.
func TestSandboxRuleSkipsEmpty(t *testing.T) {
	if got := sandboxRule("file-read*", ""); got != "" {
		t.Errorf("empty path produced a rule: %q", got)
	}
}

// TestSandboxProfileResolvesRelativePaths covers CORE-3600: Seatbelt subpath
// rules only match canonical absolute kernel paths, so relative ro/rw paths
// must be resolved to absolute (and symlink-resolved) paths before emission.
func TestSandboxProfileResolvesRelativePaths(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	if err := os.MkdirAll("in", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join("data", "subtitles"), 0o700); err != nil {
		t.Fatal(err)
	}

	profile := sandboxProfile([]string{"./in"}, []string{"./data/subtitles"})

	wantIn := filepath.Join(wd, "in")
	wantOut := filepath.Join(wd, "data", "subtitles")
	for _, want := range []string{
		`(allow file-read* (subpath ` + sandboxQuote(wantIn) + `))`,
		`(allow file-read* (subpath ` + sandboxQuote(wantOut) + `))`,
		`(allow file-write* (subpath ` + sandboxQuote(wantOut) + `))`,
	} {
		if !strings.Contains(profile, want) {
			t.Errorf("profile missing %s\n---\n%s", want, profile)
		}
	}
	for _, forbidden := range []string{
		`(subpath "./in")`,
		`(subpath "in")`,
		`(subpath "./data/subtitles")`,
		`(subpath "data/subtitles")`,
	} {
		if strings.Contains(profile, forbidden) {
			t.Errorf("profile emitted relative subpath rule %s\n---\n%s", forbidden, profile)
		}
	}
}

// TestSandboxProfileGrantsPhysicalParentOfSymlinkDotDot covers CORE-3600:
// "alias/.." names the symlink target's parent physically, so the profile must
// grant that directory and never the lexical parent of alias.
func TestSandboxProfileGrantsPhysicalParentOfSymlinkDotDot(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "elsewhere", "target")
	lexical := filepath.Join(root, "work")
	if err := os.MkdirAll(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(lexical, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(lexical, "alias")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(lexical)

	for _, in := range []string{"alias/..", filepath.Join(lexical, "alias") + "/.."} {
		got := sandboxResolvePaths([]string{in})
		want := filepath.Join(root, "elsewhere")
		if len(got) != 1 || got[0] != want {
			t.Errorf("sandboxResolvePaths(%q) = %v, want [%s]", in, got, want)
		}
	}
}

// TestSandboxProfileSkipsUnverifiableDotDot covers CORE-3600: a dangling
// "alias/.." cannot be resolved, so it must not grant alias's lexical parent.
func TestSandboxProfileSkipsUnverifiableDotDot(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "missing"), filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	for _, in := range []string{"alias/..", filepath.Join(root, "alias") + "/.."} {
		if got := sandboxResolvePaths([]string{in}); len(got) != 0 {
			t.Errorf("sandboxResolvePaths(%q) = %v, want none", in, got)
		}
	}
}

// TestSandboxRelativeOutputPathsSucceedOnDarwin covers CORE-3600 end to end on
// macOS: with a real Seatbelt sandbox (sandbox-exec), relative output paths
// under a relative data dir succeed for both subtitle WebVTT extraction and
// image-derivative scaling instead of failing with Operation not permitted.
func TestSandboxRelativeOutputPathsSucceedOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("sandbox-exec is darwin-only")
	}
	if !executableFile(sandboxExecPath) {
		t.Skipf("%s is not available", sandboxExecPath)
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}

	root := t.TempDir()
	t.Chdir(root)

	// Build a minimal compiled passthrough shim (like `beamfall ffmpeg-shim`)
	// so Runner exercises the exact darwin confinedArgv / sandbox-exec path
	// without /bin/sh trying to open /private/var/select/sh inside Seatbelt.
	shimDir := t.TempDir()
	shimSrc := filepath.Join(shimDir, "main.go")
	shimCode := `package main

import (
	"os"
	"syscall"
)

func main() {
	for i, arg := range os.Args[1:] {
		if arg == "--" && i+2 <= len(os.Args[1:]) {
			target := os.Args[i+2:]
			if err := syscall.Exec(target[0], target, os.Environ()); err != nil {
				os.Exit(126)
			}
		}
	}
	os.Exit(127)
}
`
	if err := os.WriteFile(shimSrc, []byte(shimCode), 0o600); err != nil {
		t.Fatal(err)
	}
	shimPath := filepath.Join(shimDir, "test-ffmpeg-shim")
	buildCmd := exec.Command("go", "build", "-o", shimPath, shimSrc) // #nosec G204 -- test builds local Go shim fixture
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("build test shim: %v\n%s", err, out)
	}

	if err := os.MkdirAll("media", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join("data", "subtitles"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join("data", "artwork", "item-1"), 0o700); err != nil {
		t.Fatal(err)
	}

	// Verify reserveOutput resolves relative destinations to an absolute Path.
	out, err := reserveOutput(filepath.Join("data", "subtitles", "probe.vtt"))
	if err != nil {
		t.Fatalf("reserveOutput: %v", err)
	}
	if !filepath.IsAbs(out.Path) {
		_ = out.discard()
		t.Fatalf("reserveOutput.Path = %q, want absolute path", out.Path)
	}
	if err := out.discard(); err != nil {
		t.Fatalf("discard reserved output: %v", err)
	}

	// Write a valid external .srt in an absolute library root (matching a real
	// library with a relative -data-dir) and a JPEG still at a relative path
	// (covering relative input + relative output as well).
	absLibraryDir := t.TempDir()
	srtPath := filepath.Join(absLibraryDir, "track.srt")
	if err := os.WriteFile(srtPath, []byte("1\n00:00:00,000 --> 00:00:02,000\nHello relative data-dir\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stillPath := filepath.Join("media", "still.jpg")
	img := image.NewRGBA(image.Rect(0, 0, 128, 96))
	for y := 0; y < 96; y++ {
		for x := 0; x < 128; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 40, G: 120, B: 200, A: 255})
		}
	}
	f, err := os.Create(stillPath) // #nosec G304 -- test fixture path inside t.TempDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(f, img, nil); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	r := New()
	r.SetHardeningShim(shimPath)

	// Relative subtitle VTT output path (as produced by a relative -data-dir).
	subDst := filepath.Join("data", "subtitles", "track.0.vtt")
	if err := r.ExtractSubtitleToWebVTT(context.Background(), srtPath, 0, subDst); err != nil {
		t.Fatalf("ExtractSubtitleToWebVTT with relative output failed: %v", err)
	}
	vtt, err := os.ReadFile(subDst) // #nosec G304 -- test output path inside t.TempDir()
	if err != nil {
		t.Fatalf("read extracted VTT: %v", err)
	}
	if !strings.Contains(string(vtt), "WEBVTT") || !strings.Contains(string(vtt), "Hello relative data-dir") {
		t.Fatalf("unexpected VTT output: %q", string(vtt))
	}

	// Relative image derivative output path (as produced by a library scan).
	imgDst := filepath.Join("data", "artwork", "item-1", "thumb.jpg")
	if err := r.ScaleImage(context.Background(), stillPath, 64, imgDst); err != nil {
		t.Fatalf("ScaleImage with relative output failed: %v", err)
	}
	if info, err := os.Stat(imgDst); err != nil || info.Size() == 0 {
		t.Fatalf("scaled derivative missing or empty: info=%v err=%v", info, err)
	}
}
