package store

import (
	"context"
	"errors"
	"testing"
)

// CORE-2991: the orientation override lives on the Media row in the owning
// plane, survives a rescan of the same file, and is refused for a viewer the
// Library is hidden from and for non-image Media.
func TestEncryptedLibraryMediaOrientationOverrideSurvivesRescan(t *testing.T) {
	ctx := context.Background()
	st, video := seededEncryptedMedia(t, "Private Film 2991")
	defer func() { _ = st.Close() }()
	imported := encryptedImport(video.LibraryID, "sha256:photo-2991", "/enc/photo-2991.jpg")
	imported.Title = "Private Photo 2991"
	imported.Class = MediaClassImage
	imported.Container = "jpg"
	photo, _, err := st.ImportMediaFile(ctx, imported)
	if err != nil {
		t.Fatalf("ImportMediaFile: %v", err)
	}
	all := LibraryFilter{AllLibraries: true}
	hidden := LibraryFilter{AllowedIDs: []LibraryID{"library-other"}}
	if err := st.SetMediaOrientationOverride(ctx, photo.ID, hidden, 90); err == nil {
		t.Fatal("a viewer without the Library rotated its image")
	}
	if err := st.SetMediaOrientationOverride(ctx, video.ID, all, 90); !errors.Is(err, ErrMediaNotRotatable) {
		t.Fatalf("rotating a video = %v, want ErrMediaNotRotatable", err)
	}
	if err := st.SetMediaOrientationOverride(ctx, photo.ID, all, 45); err == nil {
		t.Fatal("45 degree rotation accepted")
	}
	if err := st.SetMediaOrientationOverride(ctx, photo.ID, all, 270); err != nil {
		t.Fatalf("SetMediaOrientationOverride: %v", err)
	}
	if _, _, err := st.ImportMediaFile(ctx, imported); err != nil {
		t.Fatalf("rescan ImportMediaFile: %v", err)
	}
	if got, err := st.MediaOrientationOverride(ctx, photo.ID); err != nil || got != 270 {
		t.Fatalf("override after rescan = %d, %v; want 270", got, err)
	}
	var plain int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM media WHERE id = ?`, photo.ID).Scan(&plain); err != nil || plain != 0 {
		t.Fatalf("encrypted photo rows in catalog.db = %d, %v; want 0", plain, err)
	}
}
