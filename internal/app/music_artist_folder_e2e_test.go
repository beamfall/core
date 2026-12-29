package app

import (
	"context"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/ffmpeg"
	"github.com/beamfall/core/internal/identify"
	scanpkg "github.com/beamfall/core/internal/scan"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// In an Artist/Album/tracks music Library the artist folder's artist.jpg and
// fanart.jpg become the album artist's poster and backdrop ahead of the
// album-cover fallback, the album keeps its own cover, an artist without one
// keeps the fallback, and a rescan follows a replaced artist.jpg (CORE-4264).
func TestMusicE2EArtistFolderImageBecomesArtistArtwork(t *testing.T) {
	t.Parallel()
	requireFFmpegTools(t)
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.MigratedDataDir(t), store.Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()

	lib, err := st.CreateLibrary(ctx, "Music", false, "music", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	redJPG := solidJPEG(t, color.RGBA{R: 230, G: 20, B: 20, A: 255})
	greenJPG := solidJPEG(t, color.RGBA{R: 20, G: 220, B: 30, A: 255})
	blueJPG := solidJPEG(t, color.RGBA{R: 20, G: 30, B: 230, A: 255})

	writeSettledFile(t, root, "Photo Artist/artist.jpg", string(greenJPG))
	writeSettledFile(t, root, "Photo Artist/fanart.jpg", string(redJPG))
	writeSettledFile(t, root, "Photo Artist/Album/cover.jpg", string(blueJPG))
	writeAudioFixture(t, root, "Photo Artist/Album/01 - One.mp3", "Photo Artist", "Album", "One", nil)
	writeSettledFile(t, root, "Plain Artist/Plain Album/cover.jpg", string(blueJPG))
	writeAudioFixture(t, root, "Plain Artist/Plain Album/01 - One.mp3", "Plain Artist", "Plain Album", "One", nil)

	runner := ffmpeg.New()
	svc := artwork.NewService(st, runner, t.TempDir())
	svc.SetEntityPosterRules(testMusicPosterRules())
	idSvc := newTestMusicIdentifyService(st, musicCAATestEngine{}, &recordingCAATestFetcher{}, svc)
	idSvc.SetFolderOwnerRules([]FolderOwnerRule{{PluginID: "music", ContainerKind: "album", Relation: "album-artist"}})
	scan := func() {
		t.Helper()
		if _, err := scanpkg.ScanWithWorkerGovernor(ctx, st, runner, runner, nil, nil, &scanIdentifier{service: idSvc}, nil,
			map[string]scanpkg.MetadataHydrator{"music": testMusicHydrator{st: st}},
			nil, scanpkg.Request{LibraryID: lib.ID, Root: root}, svc); err != nil {
			t.Fatalf("ScanWithWorkerGovernor: %v", err)
		}
		runMusicArtworkSweep(t, ctx, st, svc)
	}
	scan()

	photoArtist := identify.EntityIDForName(lib.ID, "artist", "Photo Artist")
	plainArtist := identify.EntityIDForName(lib.ID, "artist", "Plain Artist")
	if !svc.IsEntityArtworkLocked(photoArtist, artwork.SlotPoster) {
		t.Fatal("artist poster is not locally locked")
	}
	if got := dominantRGBChannel(t, svc.EntityPosterPath(photoArtist)); got != "green" {
		t.Fatalf("artist poster color = %s, want green artist.jpg", got)
	}
	if got := dominantRGBChannel(t, svc.EntityArtworkPath(photoArtist, artwork.SlotBackdrop)); got != "red" {
		t.Fatalf("artist backdrop color = %s, want red fanart.jpg", got)
	}
	for _, album := range []string{"Album", "Plain Album"} {
		if got := dominantRGBChannel(t, svc.EntityPosterPath(identify.EntityIDForName(lib.ID, "album", album))); got != "blue" {
			t.Fatalf("%s poster color = %s, want blue cover.jpg", album, got)
		}
	}
	if svc.IsEntityArtworkLocked(plainArtist, artwork.SlotPoster) || svc.HasEntityArtwork(plainArtist, artwork.SlotBackdrop) {
		t.Fatal("artist without an artist-level image got local artwork")
	}
	if got := dominantRGBChannel(t, svc.EntityPosterPath(plainArtist)); got != "blue" {
		t.Fatalf("plain artist poster color = %s, want the blue album-cover fallback", got)
	}

	photo := filepath.Join(root, "Photo Artist/artist.jpg")
	if err := os.WriteFile(photo, blueJPG, 0o600); err != nil {
		t.Fatal(err)
	}
	settled := time.Now().Add(-30 * time.Minute)
	if err := os.Chtimes(photo, settled, settled); err != nil {
		t.Fatal(err)
	}
	scan()
	if got := dominantRGBChannel(t, svc.EntityPosterPath(photoArtist)); got != "blue" {
		t.Fatalf("artist poster color after replace = %s, want the replaced blue artist.jpg", got)
	}
}
