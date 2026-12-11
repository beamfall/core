package store

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"testing"
	"time"
)

// motionFixture imports one file into the seeded local Library.
func motionFixture(t *testing.T, st *Store, path string, class MediaClass, seconds int) Media {
	t.Helper()
	imported := ImportMediaFile{
		LibraryID: "library-local", Path: path, Title: path, Class: class,
		Container: "mov", Codec: "h264", ContentFingerprint: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(path))),
		DurationSecondsHint: seconds,
	}
	if class == MediaClassImage {
		imported.Container, imported.Codec = "heic", ""
	}
	media, _, err := st.ImportMediaFile(context.Background(), imported)
	if err != nil {
		t.Fatalf("ImportMediaFile(%s): %v", path, err)
	}
	return media
}

func allItemIDs(t *testing.T, st *Store) []MediaID {
	t.Helper()
	items := mustSourceItems(t, st, LibraryFilter{Revealed: true, AllLibraries: true}, SourceQuery{Kind: "all-items"})
	ids := make([]MediaID, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

func partRoles(t *testing.T, st *Store, id MediaID, filter LibraryFilter) []string {
	t.Helper()
	parts, err := st.MediaParts(context.Background(), id, filter)
	if err != nil {
		t.Fatalf("MediaParts: %v", err)
	}
	roles := make([]string, 0, len(parts))
	for _, part := range parts {
		roles = append(roles, part.Role+":"+part.File.Path)
	}
	return roles
}

// CORE-2987: a still and the short clip beside it read as one Media with a
// primary and a motion Part, and the clip leaves the grid.
func TestPairMotionPartsYieldsOneMediaWithTwoParts(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	still := motionFixture(t, st, "/photos/2026/IMG_0001.HEIC", MediaClassImage, 0)
	clip := motionFixture(t, st, "/photos/2026/IMG_0001.MOV", MediaClassVideo, 3)
	if !slices.Contains(allItemIDs(t, st), clip.ID) {
		t.Fatal("unpaired clip missing from all-items")
	}
	added, err := st.PairMotionParts(ctx, "library-local")
	if err != nil || added != 1 {
		t.Fatalf("PairMotionParts = %d, %v; want 1", added, err)
	}
	if again, err := st.PairMotionParts(ctx, "library-local"); err != nil || again != 0 {
		t.Fatalf("second PairMotionParts = %d, %v; want 0", again, err)
	}
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	want := []string{"primary:/photos/2026/IMG_0001.HEIC", "motion:/photos/2026/IMG_0001.MOV"}
	if got := partRoles(t, st, still.ID, all); !slices.Equal(got, want) {
		t.Fatalf("parts = %v, want %v", got, want)
	}
	ids := allItemIDs(t, st)
	if slices.Contains(ids, clip.ID) || !slices.Contains(ids, still.ID) {
		t.Fatalf("all-items after pairing = %v; want the still without the clip", ids)
	}
	hidden := LibraryFilter{AllowedIDs: []LibraryID{"library-other"}}
	if _, err := st.MediaParts(ctx, still.ID, hidden); err == nil {
		t.Fatal("a viewer without the Library read the still's Parts")
	}
	// A rescan of both files keeps the pair and its Parts.
	motionFixture(t, st, "/photos/2026/IMG_0001.HEIC", MediaClassImage, 0)
	motionFixture(t, st, "/photos/2026/IMG_0001.MOV", MediaClassVideo, 3)
	if got := partRoles(t, st, still.ID, all); !slices.Equal(got, want) {
		t.Fatalf("parts after rescan = %v, want %v", got, want)
	}
}

// CORE-2987: trashing the still shows the clip again, restoring it pairs them
// once more, and purging the still leaves the clip as its own Media.
func TestMotionPartUnpairsRecoverablyOnDelete(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	still := motionFixture(t, st, "/photos/IMG_0002.HEIC", MediaClassImage, 0)
	clip := motionFixture(t, st, "/photos/IMG_0002.MOV", MediaClassVideo, 2)
	if _, err := st.PairMotionParts(ctx, "library-local"); err != nil {
		t.Fatal(err)
	}
	if err := st.TrashMedia(ctx, still.ID, all); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(allItemIDs(t, st), clip.ID) {
		t.Fatal("clip hidden while its still is in the trash")
	}
	if err := st.RestoreMedia(ctx, still.ID, all); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(allItemIDs(t, st), clip.ID) {
		t.Fatal("clip shown after its still was restored")
	}
	if got := partRoles(t, st, still.ID, all); len(got) != 2 {
		t.Fatalf("parts after restore = %v, want two", got)
	}
	if err := st.TrashMedia(ctx, still.ID, all); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PurgeTrashedBefore(ctx, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var pairs int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_motion_part`).Scan(&pairs); err != nil || pairs != 0 {
		t.Fatalf("pairs after purge = %d, %v; want 0", pairs, err)
	}
	if !slices.Contains(allItemIDs(t, st), clip.ID) {
		t.Fatal("clip missing after its still was purged")
	}
	if got := partRoles(t, st, clip.ID, all); !slices.Equal(got, []string{"primary:/photos/IMG_0002.MOV"}) {
		t.Fatalf("clip parts after purge = %v", got)
	}
}

// CORE-2987: only an unambiguous short clip in the still's own folder pairs;
// the basename match ignores case.
func TestPairMotionPartsSkipsAmbiguousAndLongClips(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	motionFixture(t, st, "/photos/IMG_0003.HEIC", MediaClassImage, 0)
	motionFixture(t, st, "/photos/IMG_0003.JPG", MediaClassImage, 0)
	motionFixture(t, st, "/photos/IMG_0003.MOV", MediaClassVideo, 3)
	motionFixture(t, st, "/photos/holiday.jpg", MediaClassImage, 0)
	motionFixture(t, st, "/photos/holiday.mov", MediaClassVideo, 7200)
	motionFixture(t, st, "/photos/a/IMG_0004.HEIC", MediaClassImage, 0)
	motionFixture(t, st, "/photos/b/IMG_0004.MOV", MediaClassVideo, 3)
	motionFixture(t, st, "/photos/IMG_0005.HEIC", MediaClassImage, 0)
	motionFixture(t, st, "/photos/IMG_0005.mp4", MediaClassVideo, 3)
	still := motionFixture(t, st, "/photos/IMG_0006.heic", MediaClassImage, 0)
	motionFixture(t, st, "/photos/img_0006.MOV", MediaClassVideo, 2)
	added, err := st.PairMotionParts(ctx, "library-local")
	if err != nil || added != 1 {
		t.Fatalf("PairMotionParts = %d, %v; want only IMG_0006 paired", added, err)
	}
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	if got := partRoles(t, st, still.ID, all); len(got) != 2 {
		t.Fatalf("IMG_0006 parts = %v, want two", got)
	}
}

// CORE-2987: an encrypted Library pairs in its own plane, never in catalog.db.
func TestPairMotionPartsInEncryptedLibraryPlane(t *testing.T) {
	ctx := context.Background()
	st, _ := seededEncryptedMedia(t, "Private Film 2987")
	defer func() { _ = st.Close() }()
	still := motionFixture(t, st, "/enc/IMG_0007.HEIC", MediaClassImage, 0)
	clip := motionFixture(t, st, "/enc/IMG_0007.MOV", MediaClassVideo, 3)
	if added, err := st.PairMotionParts(ctx, "library-local"); err != nil || added != 1 {
		t.Fatalf("PairMotionParts = %d, %v; want 1", added, err)
	}
	all := LibraryFilter{Revealed: true, AllLibraries: true}
	if got := partRoles(t, st, still.ID, all); len(got) != 2 {
		t.Fatalf("parts = %v, want two", got)
	}
	if slices.Contains(allItemIDs(t, st), clip.ID) {
		t.Fatal("paired clip shown in all-items")
	}
	var plain int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM media_motion_part`).Scan(&plain); err != nil || plain != 0 {
		t.Fatalf("encrypted pairs in catalog.db = %d, %v; want 0", plain, err)
	}
}
