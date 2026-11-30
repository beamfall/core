package store

import (
	"errors"
	"testing"
)

func TestArtworkSelectionRejectsTrashedLibraryOnBothPlanes(t *testing.T) {
	for _, name := range []string{"shared", "private"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			var st *Store
			var media Media
			if name == "private" {
				st, media = seededEncryptedMedia(t, "artwork-trash")
			} else {
				st, media = seededSharedMedia(t)
			}
			const slot = "poster"
			const source = "https://img.example.test/cover.jpg"
			owner := WithArtworkOwner(ctx, media.LibraryID)
			if err := st.UpsertArtworkCandidate(owner, media.ID, slot, source, "", ""); err != nil {
				t.Fatal(err)
			}
			if err := st.DeleteLibrary(ctx, media.LibraryID); err != nil {
				t.Fatal(err)
			}
			id := ArtworkCandidateID(media.ID, slot, source)
			if err := st.PinArtworkCandidate(owner, id, media.LibraryID); !errors.Is(err, errPlaneMediaNotFound) {
				t.Fatalf("pin in trashed Library = %v, want hidden Media", err)
			}
			if err := st.RestoreLibrary(ctx, media.LibraryID); err != nil {
				t.Fatal(err)
			}
			candidate, err := st.ArtworkCandidate(ctx, id, LibraryFilter{AllLibraries: true, Revealed: true})
			if err != nil || candidate.Applied {
				t.Fatalf("candidate after restore = %+v, %v", candidate, err)
			}
		})
	}
}
