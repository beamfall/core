package scan

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// copyingArtworkTools is a frame grabber that counts grabs and a scaler that
// copies bytes verbatim, so imported sidecar bytes stay comparable.
type copyingArtworkTools struct {
	mu    sync.Mutex
	grabs int
}

func (c *copyingArtworkTools) FrameArtwork(context.Context, string, float64, int) ([]byte, error) {
	c.mu.Lock()
	c.grabs++
	c.mu.Unlock()
	return []byte("grabbed frame"), nil
}

func (*copyingArtworkTools) ScaleArtwork(_ context.Context, src string, _ int, _ bool) ([]byte, error) {
	return os.ReadFile(src) // #nosec G304 -- fixture source.
}

func (*copyingArtworkTools) NormalizeArtwork(_ context.Context, data []byte, _ int, _ bool) ([]byte, error) {
	return data, nil
}

func jpegBytes(label string) []byte {
	return append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, label...)
}

func scanWithArtwork(t *testing.T, st *store.Store, root string, identifier Identifier, svc *artwork.Service) Result {
	t.Helper()
	result, err := ScanWithWorkerGovernor(context.Background(), st, nil, nil, nil, nil, identifier, nil, nil, fixedGovernor(4), Request{
		LibraryID: "library-local",
		Root:      root,
	}, svc)
	if err != nil {
		t.Fatalf("ScanWithWorkerGovernor: %v", err)
	}
	return result
}

func mediaIDForPath(t *testing.T, result Result, suffix string) store.MediaID {
	t.Helper()
	for _, file := range result.Files {
		if strings.HasSuffix(filepath.ToSlash(file.Path), suffix) {
			return file.MediaID
		}
	}
	t.Fatalf("no imported file ends with %q in %#v", suffix, result.Files)
	return ""
}

func slotBytes(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- path is an artwork slot under this test's t.TempDir().
	if err != nil {
		t.Fatalf("reading slot %s: %v", path, err)
	}
	return string(data)
}

func TestLocalArtworkFolderSidecarsFillSlotsWithoutFrameGrab(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "Movie (2020)/Movie (2020).mkv", []byte("video bytes"))
	writeScanFile(t, root, "Movie (2020)/poster.jpg", jpegBytes("poster"))
	writeScanFile(t, root, "Movie (2020)/fanart.jpg", jpegBytes("fanart"))
	st := storetest.Open(t)
	tools := &copyingArtworkTools{}
	svc := artwork.NewService(st, tools, t.TempDir())

	result := scanWithArtwork(t, st, root, nil, svc)
	id := mediaIDForPath(t, result, "Movie (2020).mkv")
	if got := slotBytes(t, svc.ArtworkPath(id, artwork.SlotPoster)); got != string(jpegBytes("poster")) {
		t.Fatalf("poster = %q, want poster.jpg bytes", got)
	}
	if got := slotBytes(t, svc.ArtworkPath(id, artwork.SlotBackdrop)); got != string(jpegBytes("fanart")) {
		t.Fatalf("backdrop = %q, want fanart.jpg bytes", got)
	}
	if err := svc.GeneratePoster(context.Background(), id); err != nil {
		t.Fatalf("GeneratePoster: %v", err)
	}
	if tools.grabs != 0 {
		t.Fatalf("frame grabs = %d, want 0 with a local poster", tools.grabs)
	}
	if got := slotBytes(t, svc.ArtworkPath(id, artwork.SlotPoster)); got != string(jpegBytes("poster")) {
		t.Fatalf("poster after GeneratePoster = %q, want local bytes", got)
	}
}

func TestLocalArtworkFileLevelSidecarWinsOverFolder(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "Clip/Clip.mkv", []byte("video bytes"))
	writeScanFile(t, root, "Clip/Clip-thumb.jpg", jpegBytes("file thumb"))
	writeScanFile(t, root, "Clip/thumb.jpg", jpegBytes("folder thumb"))
	st := storetest.Open(t)
	svc := artwork.NewService(st, &copyingArtworkTools{}, t.TempDir())

	result := scanWithArtwork(t, st, root, nil, svc)
	id := mediaIDForPath(t, result, "Clip/Clip.mkv")
	if got := slotBytes(t, svc.ArtworkPath(id, artwork.SlotThumb)); got != string(jpegBytes("file thumb")) {
		t.Fatalf("thumb = %q, want <stem>-thumb.jpg bytes", got)
	}
}

func TestLocalArtworkFolderSidecarSkipsSharedFolders(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "Shared/one.mkv", []byte("video one"))
	writeScanFile(t, root, "Shared/two.mkv", []byte("video two"))
	writeScanFile(t, root, "Shared/poster.jpg", jpegBytes("poster"))
	writeScanFile(t, root, "Shared/two-poster.png", []byte("\x89PNG\r\n\x1a\ntwo"))
	st := storetest.Open(t)
	svc := artwork.NewService(st, &copyingArtworkTools{}, t.TempDir())

	result := scanWithArtwork(t, st, root, nil, svc)
	if svc.HasPoster(mediaIDForPath(t, result, "Shared/one.mkv")) {
		t.Fatal("folder poster applied in a folder with two media files")
	}
	if got := slotBytes(t, svc.PosterPath(mediaIDForPath(t, result, "Shared/two.mkv"))); got != "\x89PNG\r\n\x1a\ntwo" {
		t.Fatalf("two poster = %q, want its file-level png", got)
	}
}

func TestLocalArtworkLocksScrapesFollowsEditsAndReleasesOnRemoval(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	writeScanFile(t, root, "Movie (2020)/Movie (2020).mkv", []byte("video bytes"))
	poster := writeScanFile(t, root, "Movie (2020)/poster.jpg", jpegBytes("first"))
	st := storetest.Open(t)
	svc := artwork.NewService(st, &copyingArtworkTools{}, t.TempDir())

	id := mediaIDForPath(t, scanWithArtwork(t, st, root, nil, svc), "Movie (2020).mkv")
	if err := svc.ImportArtwork(ctx, id, artwork.SlotPoster, jpegBytes("scraped")); !errors.Is(err, artwork.ErrSlotLocked) {
		t.Fatalf("scrape over local poster = %v, want ErrSlotLocked", err)
	}
	if got := slotBytes(t, svc.PosterPath(id)); got != string(jpegBytes("first")) {
		t.Fatalf("poster after scrape = %q, want local bytes", got)
	}

	// Edit the sidecar only; the media file is unchanged.
	if err := os.WriteFile(poster, jpegBytes("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	edited := time.Now().Add(-30 * time.Minute)
	if err := os.Chtimes(poster, edited, edited); err != nil {
		t.Fatal(err)
	}
	scanWithArtwork(t, st, root, nil, svc)
	if got := slotBytes(t, svc.PosterPath(id)); got != string(jpegBytes("edited")) {
		t.Fatalf("poster after edit = %q, want edited sidecar bytes", got)
	}

	if err := os.Remove(poster); err != nil {
		t.Fatal(err)
	}
	scanWithArtwork(t, st, root, nil, svc)
	if svc.IsArtworkLocked(id, artwork.SlotPoster) {
		t.Fatal("lock survived the sidecar's removal")
	}
	if got := slotBytes(t, svc.PosterPath(id)); got != string(jpegBytes("edited")) {
		t.Fatalf("poster after removal = %q, want art kept", got)
	}
	if err := svc.ImportArtwork(ctx, id, artwork.SlotPoster, jpegBytes("scraped")); err != nil {
		t.Fatalf("scrape after release = %v", err)
	}
}

func TestLocalArtworkSealedLibraryImportsNothing(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "Movie (2020)/Movie (2020).mkv", []byte("video bytes"))
	writeScanFile(t, root, "Movie (2020)/poster.jpg", jpegBytes("poster"))
	writeScanFile(t, root, "Movie (2020)/Movie (2020)-fanart.jpg", jpegBytes("fanart"))
	st := storetest.Open(t)
	svc := artwork.NewService(st, &copyingArtworkTools{}, t.TempDir())
	svc.SetSealed(func(id store.LibraryID) bool { return id == "library-local" })

	result := scanWithArtwork(t, st, root, nil, svc)
	id := mediaIDForPath(t, result, "Movie (2020).mkv")
	for _, slot := range []string{artwork.SlotPoster, artwork.SlotBackdrop, artwork.SlotThumb} {
		path := svc.ArtworkPath(id, slot)
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("Sealed Library wrote %s: %v", path, err)
		}
		if svc.IsArtworkLocked(id, slot) {
			t.Fatalf("Sealed Library wrote a %s lock", slot)
		}
	}
}

// containerIdentifier resolves Media under one folder to an ordered container.
type containerIdentifier struct {
	folder   string
	entityID store.EntityID
	ordinal  int
	st       *store.Store
}

func (c *containerIdentifier) AutoIdentify(context.Context, store.MediaID, string, string, ParsedMedia) error {
	return nil
}

func (c *containerIdentifier) ContainerEntitiesForMedia(ctx context.Context, id store.MediaID) ([]ContainerEntity, error) {
	file, err := c.st.PrimaryMediaFile(ctx, id, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		return nil, err
	}
	if filepath.Base(filepath.Dir(file.Path)) != c.folder {
		return nil, nil
	}
	return []ContainerEntity{{ID: c.entityID, Ordinal: c.ordinal, Ordered: true}}, nil
}

func TestLocalArtworkContainerPosterLandsOnContainerEntity(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "Show/season01-poster.jpg", jpegBytes("container one"))
	writeScanFile(t, root, "Show/season02-poster.jpg", jpegBytes("container two"))
	writeScanFile(t, root, "Show/Season 1/Show S01E01.mkv", []byte("video one"))
	writeScanFile(t, root, "Show/Season 1/Show S01E02.mkv", []byte("video two"))
	st := storetest.Open(t)
	svc := artwork.NewService(st, &copyingArtworkTools{}, t.TempDir())
	identifier := &containerIdentifier{folder: "Season 1", entityID: "entity-container-1", ordinal: 1, st: st}

	scanWithArtwork(t, st, root, identifier, svc)
	if got := slotBytes(t, svc.EntityPosterPath("entity-container-1")); got != string(jpegBytes("container one")) {
		t.Fatalf("container poster = %q, want season01-poster.jpg bytes", got)
	}
	if err := svc.ImportEntityPoster(context.Background(), "entity-container-1", jpegBytes("scraped")); !errors.Is(err, artwork.ErrSlotLocked) {
		t.Fatalf("scrape over container poster = %v, want ErrSlotLocked", err)
	}
}

func TestLocalArtworkVocabularyTargetsKnownSlots(t *testing.T) {
	wantOverlay := map[string]string{
		"logo":      artwork.SlotLogo,
		"clearlogo": artwork.SlotLogo,
		"banner":    artwork.SlotBanner,
		"clearart":  artwork.SlotClearart,
		"discart":   artwork.SlotDisc,
		"disc":      artwork.SlotDisc,
	}
	for _, row := range localArtworkVocabulary {
		if row.Slot != "" && !artwork.ValidSlot(row.Slot) {
			t.Fatalf("vocabulary row %+v targets unknown slot", row)
		}
		if row.Scope == localArtworkFile || row.Scope == localArtworkFolder {
			if want, ok := wantOverlay[row.Name]; ok && row.Slot != want {
				t.Fatalf("vocabulary row %+v targets %q, want %q", row, row.Slot, want)
			}
		}
	}
	for _, ext := range localArtworkExts {
		switch ext {
		case "jpg", "jpeg", "png", "webp":
		default:
			t.Fatalf("unexpected local artwork format %q", ext)
		}
	}
	if slots := localArtworkMediaSlots(); strings.Join(slots, ",") != "poster,backdrop,thumb,logo,banner,clearart,disc" {
		t.Fatalf("media slots = %v, want poster,backdrop,thumb,logo,banner,clearart,disc", slots)
	}
}

func TestLocalArtworkContainerPosterReleasesAtLibraryRoot(t *testing.T) {
	root := t.TempDir()
	poster := writeScanFile(t, root, "season01-poster.jpg", jpegBytes("container one"))
	writeScanFile(t, root, "Show S01E01.mkv", []byte("video one"))
	st := storetest.Open(t)
	svc := artwork.NewService(st, &copyingArtworkTools{}, t.TempDir())
	identifier := &containerIdentifier{folder: filepath.Base(root), entityID: "entity-container-1", ordinal: 1, st: st}

	scanWithArtwork(t, st, root, identifier, svc)
	if !svc.IsEntityArtworkLocked("entity-container-1", artwork.SlotPoster) {
		t.Fatal("root-level container poster was not imported and locked")
	}
	if err := os.Remove(poster); err != nil {
		t.Fatal(err)
	}
	scanWithArtwork(t, st, root, identifier, svc)
	if svc.IsEntityArtworkLocked("entity-container-1", artwork.SlotPoster) {
		t.Fatal("root-level container lock survived its sidecar's removal")
	}
	if got := slotBytes(t, svc.EntityPosterPath("entity-container-1")); got != string(jpegBytes("container one")) {
		t.Fatalf("container poster after removal = %q, want art kept", got)
	}
}

func TestLocalArtworkReleasesWhenFolderSidecarStopsMatching(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "Movie (2020)/Movie (2020).mkv", []byte("video bytes"))
	writeScanFile(t, root, "Movie (2020)/poster.jpg", jpegBytes("folder"))
	st := storetest.Open(t)
	svc := artwork.NewService(st, &copyingArtworkTools{}, t.TempDir())

	id := mediaIDForPath(t, scanWithArtwork(t, st, root, nil, svc), "Movie (2020).mkv")
	if !svc.IsArtworkLocked(id, artwork.SlotPoster) {
		t.Fatal("folder poster was not imported and locked")
	}
	// A second media file makes poster.jpg ambiguous; it still exists but no
	// longer matches the first Media, so the lock goes and the art stays.
	writeScanFile(t, root, "Movie (2020)/Sequel (2022).mkv", []byte("other video"))
	scanWithArtwork(t, st, root, nil, svc)
	if svc.IsArtworkLocked(id, artwork.SlotPoster) {
		t.Fatal("lock survived although no sidecar matches the slot any more")
	}
	if got := slotBytes(t, svc.PosterPath(id)); got != string(jpegBytes("folder")) {
		t.Fatalf("poster after release = %q, want art kept", got)
	}
}

// recordingLocalArtwork records releases for the deferred-release tests.
type recordingLocalArtwork struct {
	released map[localArtSlot]time.Time
}

func (r *recordingLocalArtwork) ImportLocalArtwork(context.Context, store.MediaID, string, string, string) (bool, error) {
	return false, nil
}

func (r *recordingLocalArtwork) ReleaseLocalArtwork(_ context.Context, id store.MediaID, slot string, observedAt time.Time) error {
	r.released[localArtSlot{media: id, slot: slot}] = observedAt
	return nil
}

func TestDeferredLocalReleaseSkipsSlotsAnotherPartMatched(t *testing.T) {
	recorder := &recordingLocalArtwork{released: map[localArtSlot]time.Time{}}
	started := time.Now().Add(-time.Minute)
	s := &scanWalkState{
		ctx:           context.Background(),
		localArtwork:  recorder,
		containerArt:  map[store.EntityID]*containerArtChoice{},
		localReleases: map[localArtSlot]bool{},
		localMatched:  map[localArtSlot]bool{},
		startedAt:     started,
	}
	matched := localArtSlot{media: "media-parts", slot: artwork.SlotPoster}
	unmatched := localArtSlot{media: "media-parts", slot: artwork.SlotBackdrop}
	// One part of the Media found no poster, another part did.
	s.localReleases[matched] = true
	s.localMatched[matched] = true
	s.localReleases[unmatched] = true

	s.applyDeferredArtwork()
	if _, ok := recorder.released[matched]; ok {
		t.Fatal("released a slot another file of the same Media matched")
	}
	if got, ok := recorder.released[unmatched]; !ok || !got.Equal(started) {
		t.Fatalf("unmatched release = %v, %v; want the walk start time", got, ok)
	}
	if len(s.localReleases) != 0 || len(s.localMatched) != 0 {
		t.Fatal("deferred release state was not cleared")
	}
}

type directAlbumTestIdentifier struct {
	st                  *store.Store
	svc                 *artwork.Service
	identifiedPosterSet map[store.MediaID]bool
}

func (d *directAlbumTestIdentifier) AutoIdentify(_ context.Context, id store.MediaID, _, _ string, _ ParsedMedia) error {
	if d.identifiedPosterSet == nil {
		d.identifiedPosterSet = map[store.MediaID]bool{}
	}
	d.identifiedPosterSet[id] = d.svc.IsArtworkLocked(id, artwork.SlotPoster)
	return nil
}

func (d *directAlbumTestIdentifier) ContainerEntitiesForMedia(ctx context.Context, id store.MediaID) ([]ContainerEntity, error) {
	file, err := d.st.PrimaryMediaFile(ctx, id, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(file.Path)
	name := filepath.Base(dir)
	if discSubdirPattern.MatchString(name) {
		name = filepath.Base(filepath.Dir(dir))
	}
	return []ContainerEntity{{ID: store.EntityID("album-" + name), Ordered: false}}, nil
}

func TestLocalArtworkAlbumCoverReachesContainerAndTracksBeforeIdentify(t *testing.T) {
	root := t.TempDir()
	writeScanFile(t, root, "Artist/poster.jpg", jpegBytes("artist poster"))
	writeScanFile(t, root, "Artist/Album/01.mp3", []byte("track one"))
	writeScanFile(t, root, "Artist/Album/02.mp3", []byte("track two"))
	writeScanFile(t, root, "Artist/Album/cover.jpg", jpegBytes("album cover"))
	writeScanFile(t, root, "Artist/Album/01-poster.png", []byte("\x89PNG\r\n\x1a\ntrack one poster"))
	writeScanFile(t, root, "Artist/DiscAlbum/CD 1/01.mp3", []byte("disc one"))
	writeScanFile(t, root, "Artist/DiscAlbum/CD 2/01.mp3", []byte("disc two"))
	writeScanFile(t, root, "Artist/DiscAlbum/folder.jpg", jpegBytes("disc folder"))
	writeScanFile(t, root, "Artist/OtherAlbum/01.mp3", []byte("other track"))

	st := storetest.Open(t)
	lib, err := st.CreateLibrary(context.Background(), "Music", false, "music", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	svc := artwork.NewService(st, &copyingArtworkTools{}, t.TempDir())
	identifier := &directAlbumTestIdentifier{st: st, svc: svc}

	result, err := ScanWithWorkerGovernor(context.Background(), st, nil, nil, nil, nil, identifier, nil, nil, fixedGovernor(2), Request{
		LibraryID: lib.ID,
		Root:      root,
	}, svc)
	if err != nil {
		t.Fatalf("ScanWithWorkerGovernor: %v", err)
	}

	track1 := mediaIDForPath(t, result, "Artist/Album/01.mp3")
	track2 := mediaIDForPath(t, result, "Artist/Album/02.mp3")
	disc1 := mediaIDForPath(t, result, "Artist/DiscAlbum/CD 1/01.mp3")
	disc2 := mediaIDForPath(t, result, "Artist/DiscAlbum/CD 2/01.mp3")
	other := mediaIDForPath(t, result, "Artist/OtherAlbum/01.mp3")

	for _, id := range []store.MediaID{track1, track2, disc1, disc2} {
		locked, called := identifier.identifiedPosterSet[id]
		if !called || !locked {
			t.Fatalf("track %s AutoIdentify state called=%v locked=%v, want true, true", id, called, locked)
		}
	}
	if got := slotBytes(t, svc.PosterPath(track1)); got != "\x89PNG\r\n\x1a\ntrack one poster" {
		t.Fatalf("track1 poster = %q, want 01-poster.png override", got)
	}
	if got := slotBytes(t, svc.PosterPath(track2)); got != string(jpegBytes("album cover")) {
		t.Fatalf("track2 poster = %q, want Album/cover.jpg", got)
	}
	if got := slotBytes(t, svc.EntityPosterPath("album-Album")); got != string(jpegBytes("album cover")) {
		t.Fatalf("album-Album poster = %q, want Album/cover.jpg", got)
	}
	if !svc.IsEntityArtworkLocked("album-Album", artwork.SlotPoster) {
		t.Fatal("album-Album poster is not locally locked")
	}
	for _, id := range []store.MediaID{disc1, disc2} {
		if got := slotBytes(t, svc.PosterPath(id)); got != string(jpegBytes("disc folder")) {
			t.Fatalf("disc track %s poster = %q, want DiscAlbum/folder.jpg", id, got)
		}
	}
	if got := slotBytes(t, svc.EntityPosterPath("album-DiscAlbum")); got != string(jpegBytes("disc folder")) {
		t.Fatalf("album-DiscAlbum poster = %q, want DiscAlbum/folder.jpg", got)
	}
	if svc.HasPoster(other) || svc.HasEntityPoster("album-OtherAlbum") {
		t.Fatal("Artist/poster.jpg leaked onto OtherAlbum or its track")
	}
}
