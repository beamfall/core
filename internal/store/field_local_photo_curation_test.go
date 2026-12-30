package store

import (
	"context"
	"testing"
)

// feature:field-locks

// TestPhotoSidecarCurationSurvivesLaterScrapes (CORE-0307): the rating,
// keywords and caption an .xmp sidecar states land at the locked local tier.
// A rescan's scan-tier extraction (which re-reads the embedded XMP/IPTC) and a
// later identification do not change or clear them, and the lock listing
// reports each as a local lock.
func TestPhotoSidecarCurationSurvivesLaterScrapes(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	media, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/media/photo.jpg", Title: "photo",
		Container: "jpeg", Codec: "mjpeg", ContentFingerprint: "fp-photo-curation",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"rating": "5", "keywords": "fireworks, lake, summer", "caption": "Fireworks over the lake"}
	sidecar := []MediaField{
		{Name: "rating", Type: EntityFieldText, Text: want["rating"]},
		{Name: "keywords", Type: EntityFieldText, Text: want["keywords"]},
		{Name: "caption", Type: EntityFieldText, Text: want["caption"]},
	}
	if err := st.ApplyLocalMetadata(ctx, media.ID, LocalMetadata{
		Fields: sidecar, SignatureField: "xmp-signature", Signature: "sig-1",
	}); err != nil {
		t.Fatal(err)
	}

	// A rescan writes the embedded values at the scan tier.
	if err := st.ApplyLocalExtraction(ctx, LocalExtractionInput{
		LibraryID: "library-local", MediaID: media.ID,
		FieldBatches: [][]MediaField{{
			{Name: "rating", Type: EntityFieldText, Text: "1"},
			{Name: "keywords", Type: EntityFieldText, Text: "embedded"},
			{Name: "caption", Type: EntityFieldText, Text: "Embedded caption"},
		}},
	}); err != nil {
		t.Fatal(err)
	}
	// An identification writes at the operator tier.
	if err := st.UpsertMediaFieldsWithSource(ctx, media.ID, []MediaField{
		{Name: "rating", Type: EntityFieldText, Text: "2"},
		{Name: "keywords", Type: EntityFieldText, Text: "identified"},
		{Name: "caption", Type: EntityFieldText, Text: "Identified caption"},
	}, MutationSourceOperator); err != nil {
		t.Fatal(err)
	}

	locks, err := st.MediaFieldLocks(ctx, media.ID, LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range want {
		if got := mediaFieldText(t, st, media.ID, name); got != text {
			t.Errorf("%s = %q, want %q kept", name, got, text)
		}
		if got := provenanceSource(t, st, media.ID, name); got != "local" {
			t.Errorf("%s provenance = %q, want local", name, got)
		}
		locked := false
		for _, lock := range locks {
			if lock.Field == name && lock.Locked && lock.Local {
				locked = true
			}
		}
		if !locked {
			t.Errorf("%s not reported as a local lock (locks %+v)", name, locks)
		}
	}
}
