package main

import (
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/ffmpeg"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	books "github.com/beamfall/plugin-audiobook"
)

type audiobookCoverIdentifier struct{}

func (audiobookCoverIdentifier) AutoIdentify(context.Context, store.MediaID, string, string, scanpkg.ParsedMedia) error {
	return nil
}

func (audiobookCoverIdentifier) PluginMediaClasses(pluginID string) []store.MediaClass {
	if pluginID == books.PluginID {
		return []store.MediaClass{store.MediaClassAudio}
	}
	return nil
}

func TestAudiobookScanCoverPrecedence(t *testing.T) {
	for _, tool := range []string{"ffmpeg", "ffprobe"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is unavailable: %v", tool, err)
		}
	}
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Books", false, books.PluginID, "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	root, dataDir := t.TempDir(), t.TempDir()
	red := color.RGBA{R: 255, A: 255}
	green := color.RGBA{G: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	embedded := audiobookFixtureJPEG(t, t.TempDir(), "embedded.jpg", red)
	other := audiobookFixtureJPEG(t, t.TempDir(), "embedded.jpg", blue)
	first := audiobookFixtureAudio(t, root, "Author/Grouped/CD 2/1.mp3", embedded)
	second := audiobookFixtureAudio(t, root, "Author/Grouped/CD 10/1.mp3", other)
	audiobookFixtureJPEG(t, root, "Author/Grouped/CD 2/cover.jpg", blue)
	named := audiobookFixtureJPEG(t, root, "Author/Grouped/COVER.JPEG", blue)
	naturalFirst := audiobookFixtureJPEG(t, root, "Author/Grouped/Image 2.jpg", green)
	naturalLast := audiobookFixtureJPEG(t, root, "Author/Grouped/Image 10.jpg", blue)
	standalone := audiobookFixtureAudio(t, root, "Author/Standalone/Whole.m4b", embedded)
	audiobookFixtureAudio(t, root, "Author/Later Only/2.mp3", other)
	laterOnly := audiobookFixtureAudio(t, root, "Author/Later Only/1.mp3", "")

	runner := ffmpeg.New()
	parsers := firstPartyHooks().Parsers
	// Reopen the artwork service each time so rescan checks use durable files.
	runScan := func() (*artwork.Service, map[string]store.MediaID) {
		t.Helper()
		service := artwork.NewService(st, runner, dataDir)
		result, err := scanpkg.ScanWithWorkerGovernor(ctx, st, runner, nil, parsers, nil, audiobookCoverIdentifier{}, nil, nil, nil, scanpkg.Request{
			LibraryID: lib.ID,
			Root:      root,
		}, service)
		if err != nil {
			t.Fatalf("scan: %v", err)
		}
		files, err := st.MediaFilesForLibrary(ctx, lib.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(files) != 5 || result.MediaImported != 3 {
			t.Fatalf("catalogue has %d files and %d imported Media, want 5 audio files and 3 Media", len(files), result.MediaImported)
		}
		ids := make(map[string]store.MediaID, len(files))
		for _, file := range files {
			ids[file.Path] = file.MediaID
		}
		if ids[first] == "" || ids[first] != ids[second] || ids[standalone] == "" || ids[laterOnly] == "" {
			t.Fatalf("unexpected Media grouping: %v", ids)
		}
		return service, ids
	}

	service, ids := runScan()
	assertAudiobookPosterColor(t, service.PosterPath(ids[first]), blue)
	assertAudiobookPosterColor(t, service.PosterPath(ids[standalone]), red)
	if !service.IsEmbeddedArtwork(ids[standalone], artwork.SlotPoster) {
		t.Fatal("M4B covr poster lacks embedded provenance")
	}
	if service.HasPoster(ids[laterOnly]) {
		t.Fatal("a cover on the second Part filled the poster")
	}

	if err := os.Remove(named); err != nil {
		t.Fatal(err)
	}
	service, ids = runScan()
	assertAudiobookPosterColor(t, service.PosterPath(ids[first]), green)

	for _, path := range []string{naturalFirst, naturalLast} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	service, ids = runScan()
	assertAudiobookPosterColor(t, service.PosterPath(ids[first]), red)
	if service.IsArtworkLocked(ids[first], artwork.SlotPoster) || !service.IsEmbeddedArtwork(ids[first], artwork.SlotPoster) {
		t.Fatal("MP3 APIC fallback did not replace the local lock with embedded provenance")
	}
	manual, err := os.ReadFile(other) // #nosec G304 -- test artwork under t.TempDir.
	if err != nil {
		t.Fatal(err)
	}
	if err := service.ImportManualArtwork(ctx, ids[first], artwork.SlotPoster, manual); err != nil {
		t.Fatal(err)
	}
	service, ids = runScan()
	assertAudiobookPosterColor(t, service.PosterPath(ids[first]), blue)
}

func audiobookFixtureJPEG(t *testing.T, root, name string, fill color.RGBA) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 32, 32))
	for y := range 32 {
		for x := range 32 {
			img.SetRGBA(x, y, fill)
		}
	}
	f, err := os.Create(path) // #nosec G304 -- test-owned path under t.TempDir.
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
	ageAudiobookFixture(t, path)
	return path
}

func audiobookFixtureAudio(t *testing.T, root, name, cover string) string {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	args := []string{"-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1"}
	if cover != "" {
		args = append(args, "-i", cover, "-map", "0:a", "-map", "1:v", "-c:v", "copy", "-disposition:v", "attached_pic")
	}
	if filepath.Ext(path) == ".m4b" {
		args = append(args, "-c:a", "aac", "-f", "ipod")
	} else {
		args = append(args, "-c:a", "libmp3lame", "-id3v2_version", "3")
	}
	args = append(args, "-metadata", "title="+name, path)
	if out, err := exec.Command("ffmpeg", args...).CombinedOutput(); err != nil {
		t.Fatalf("create %s: %v\n%s", name, err, out)
	}
	ageAudiobookFixture(t, path)
	return path
}

func ageAudiobookFixture(t *testing.T, path string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func assertAudiobookPosterColor(t *testing.T, path string, want color.RGBA) {
	t.Helper()
	f, err := os.Open(path) // #nosec G304 -- test poster under t.TempDir.
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := jpeg.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	got := color.RGBAModel.Convert(img.At(0, 0)).(color.RGBA)
	if (got.R > 200) != (want.R > 200) || (got.G > 200) != (want.G > 200) || (got.B > 200) != (want.B > 200) {
		t.Fatalf("poster color = %v, want %v", got, want)
	}
}
