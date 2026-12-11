package scan

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// folderOwnerTestIdentifier is directAlbumTestIdentifier plus a fixed album to
// album-artist map for the folder owner seam.
type folderOwnerTestIdentifier struct {
	directAlbumTestIdentifier
	owners map[store.EntityID][]store.EntityID
}

func (f *folderOwnerTestIdentifier) FolderOwnersForContainer(_ context.Context, id store.EntityID) ([]store.EntityID, error) {
	return f.owners[id], nil
}

// An artist folder's artist.jpg and fanart.jpg fill the album artist's poster
// and backdrop, the album keeps its own folder.jpg, generic names in a folder
// holding media or the Library root fill nothing, and a rescan follows an
// added or replaced artist.jpg (CORE-4264).
func TestLocalArtworkArtistFolderFillsAlbumArtist(t *testing.T) {
	root := t.TempDir()
	artistPhoto := writeScanFile(t, root, "Artist/artist.jpg", jpegBytes("artist photo"))
	writeScanFile(t, root, "Artist/folder.jpg", jpegBytes("artist folder"))
	writeScanFile(t, root, "Artist/fanart.jpg", jpegBytes("artist fanart"))
	writeScanFile(t, root, "Artist/Album/01.mp3", []byte("track one"))
	writeScanFile(t, root, "Artist/Album/folder.jpg", jpegBytes("album cover"))
	writeScanFile(t, root, "Artist/DiscAlbum/CD 1/01.mp3", []byte("disc one"))
	writeScanFile(t, root, "Plain/PlainAlbum/01.mp3", []byte("plain track"))
	writeScanFile(t, root, "Plain/PlainAlbum/folder.jpg", jpegBytes("plain cover"))
	writeScanFile(t, root, "Loose/single.mp3", []byte("loose single"))
	writeScanFile(t, root, "Loose/folder.jpg", jpegBytes("loose folder"))
	writeScanFile(t, root, "Loose/LooseAlbum/01.mp3", []byte("loose track"))
	writeScanFile(t, root, "artist.jpg", jpegBytes("library root"))
	writeScanFile(t, root, "RootAlbum/01.mp3", []byte("root track"))

	st := storetest.Open(t)
	lib, err := st.CreateLibrary(context.Background(), "Music", false, "music", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	svc := artwork.NewService(st, &copyingArtworkTools{}, t.TempDir())
	identifier := &folderOwnerTestIdentifier{
		directAlbumTestIdentifier: directAlbumTestIdentifier{st: st, svc: svc},
		owners: map[store.EntityID][]store.EntityID{
			"album-Album":      {"artist-Artist"},
			"album-DiscAlbum":  {"artist-Artist"},
			"album-PlainAlbum": {"artist-Plain"},
			"album-LooseAlbum": {"artist-Loose"},
			"album-RootAlbum":  {"artist-Root"},
		},
	}
	scan := func() {
		t.Helper()
		if _, err := ScanWithWorkerGovernor(context.Background(), st, nil, nil, nil, nil, identifier, nil, nil, fixedGovernor(2), Request{
			LibraryID: lib.ID,
			Root:      root,
		}, svc); err != nil {
			t.Fatalf("ScanWithWorkerGovernor: %v", err)
		}
	}
	scan()

	if got := slotBytes(t, svc.EntityPosterPath("artist-Artist")); got != string(jpegBytes("artist photo")) {
		t.Fatalf("artist poster = %q, want Artist/artist.jpg", got)
	}
	if !svc.IsEntityArtworkLocked("artist-Artist", artwork.SlotPoster) {
		t.Fatal("artist poster is not locally locked")
	}
	if got := slotBytes(t, svc.EntityArtworkPath("artist-Artist", artwork.SlotBackdrop)); got != string(jpegBytes("artist fanart")) {
		t.Fatalf("artist backdrop = %q, want Artist/fanart.jpg", got)
	}
	if got := slotBytes(t, svc.EntityPosterPath("album-Album")); got != string(jpegBytes("album cover")) {
		t.Fatalf("album poster = %q, want Album/folder.jpg", got)
	}
	for _, id := range []store.EntityID{"artist-Plain", "artist-Loose", "artist-Root"} {
		if svc.HasEntityPoster(id) || svc.HasEntityArtwork(id, artwork.SlotBackdrop) {
			t.Fatalf("%s got artwork with no artist-level image of its own", id)
		}
	}

	if err := os.WriteFile(artistPhoto, jpegBytes("new artist photo"), 0o600); err != nil {
		t.Fatal(err)
	}
	settled := time.Now().Add(-30 * time.Minute)
	if err := os.Chtimes(artistPhoto, settled, settled); err != nil {
		t.Fatal(err)
	}
	writeScanFile(t, root, "Plain/artist.jpg", jpegBytes("plain artist"))
	scan()

	if got := slotBytes(t, svc.EntityPosterPath("artist-Artist")); got != string(jpegBytes("new artist photo")) {
		t.Fatalf("artist poster after replace = %q, want the replaced artist.jpg", got)
	}
	if got := slotBytes(t, svc.EntityPosterPath("artist-Plain")); got != string(jpegBytes("plain artist")) {
		t.Fatalf("plain artist poster after add = %q, want Plain/artist.jpg", got)
	}
	if got := slotBytes(t, svc.EntityPosterPath("album-PlainAlbum")); got != string(jpegBytes("plain cover")) {
		t.Fatalf("plain album poster = %q, want PlainAlbum/folder.jpg", got)
	}
}
