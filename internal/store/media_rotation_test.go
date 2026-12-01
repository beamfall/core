package store

import (
	"context"
	"testing"
)

// TestMediaRotationSurvivesRescan is CORE-2991's store acceptance: an override
// set on a photo is kept when the scan imports the same file again, changes
// and clears through the same write, and is refused for an invalid angle or an
// unknown Media.
func TestMediaRotationSurvivesRescan(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()
	photo := ImportMediaFile{
		LibraryID: "library-local", Path: "/media/photos/beach.jpg", Title: "beach",
		Container: "jpeg", Codec: "mjpeg", Class: MediaClassImage, ContentFingerprint: "sha256:beach",
	}
	media, _, err := st.ImportMediaFile(ctx, photo)
	if err != nil {
		t.Fatal(err)
	}
	assertRotation := func(want int) {
		t.Helper()
		got, err := st.MediaRotation(ctx, media.ID)
		if err != nil || got != want {
			t.Fatalf("MediaRotation = %d, %v; want %d", got, err, want)
		}
	}
	assertRotation(0)
	if err := st.SetMediaRotation(ctx, media.ID, 90, allLibraries); err != nil {
		t.Fatal(err)
	}
	assertRotation(90)

	rescanned, _, err := st.ImportMediaFile(ctx, photo)
	if err != nil {
		t.Fatal(err)
	}
	if rescanned.ID != media.ID {
		t.Fatalf("rescan Media = %s, want %s", rescanned.ID, media.ID)
	}
	assertRotation(90)

	if err := st.SetMediaRotation(ctx, media.ID, 270, allLibraries); err != nil {
		t.Fatal(err)
	}
	assertRotation(270)
	if err := st.SetMediaRotation(ctx, media.ID, 0, allLibraries); err != nil {
		t.Fatal(err)
	}
	assertRotation(0)

	if err := st.SetMediaRotation(ctx, media.ID, 45, allLibraries); err == nil {
		t.Fatal("SetMediaRotation(45) succeeded, want a validation error")
	}
	if err := st.SetMediaRotation(ctx, "media-missing", 90, allLibraries); err == nil {
		t.Fatal("SetMediaRotation(unknown) succeeded, want not found")
	}
}
