package store

import (
	"context"
	"testing"
)

func TestLibraryVisibleMedia(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	all := LibraryFilter{AllLibraries: true}
	added, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/visible/added.mkv", Title: "Added", Container: "mkv", Codec: "h264",
		Class: MediaClassVideo, Year: 2020, ContentFingerprint: "visible-added", VideoWidthHint: 3840, VideoHeightHint: 2160,
	})
	if err != nil {
		t.Fatal(err)
	}
	trashed, _, err := st.ImportMediaFile(ctx, ImportMediaFile{
		LibraryID: "library-local", Path: "/visible/trashed.mkv", Title: "Trashed", Container: "mkv", Codec: "h264",
		Class: MediaClassVideo, ContentFingerprint: "visible-trashed",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TrashMedia(ctx, trashed.ID, all); err != nil {
		t.Fatal(err)
	}
	items, err := st.LibraryVisibleMedia(ctx, all, "library-local")
	if err != nil {
		t.Fatal(err)
	}
	byID := map[MediaID]VisibleMedia{}
	for _, item := range items {
		byID[item.ID] = item
	}
	alpha, ok := byID["media-alpha"]
	if !ok || alpha.Width != 1280 || alpha.Height != 720 {
		t.Fatalf("media-alpha = %+v (present %v), want 1280x720", alpha, ok)
	}
	got := byID[added.ID]
	if got.Title != "Added" || got.Year != 2020 || got.Width != 3840 || got.Height != 2160 || got.Order <= alpha.Order {
		t.Fatalf("added = %+v, want 3840x2160 ordered after media-alpha (%d)", got, alpha.Order)
	}
	if _, ok := byID[trashed.ID]; ok {
		t.Fatal("a trashed item is visible")
	}

	for name, filter := range map[string]LibraryFilter{
		"restricted without Reveal": all,
		"not granted":               {AllowedIDs: []LibraryID{"library-local"}},
	} {
		items, err := st.LibraryVisibleMedia(ctx, filter, "library-archive")
		if err != nil || len(items) != 0 {
			t.Fatalf("%s: archive items = %v (%v), want none", name, items, err)
		}
	}
	if items, err := st.LibraryVisibleMedia(ctx, LibraryFilter{AllLibraries: true, Revealed: true}, "library-archive"); err != nil || len(items) == 0 {
		t.Fatalf("revealed archive items = %v (%v), want the archive media", items, err)
	}
}

func TestMediaMetadataProvenanceBatch(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := context.Background()
	if err := st.SetMediaMetadataProvenance(ctx, "media-alpha", "demo", "lookup", "cand-1"); err != nil {
		t.Fatal(err)
	}
	got, err := st.MediaMetadataProvenanceBatch(ctx, []MediaID{"media-alpha", "media-missing"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["media-alpha"] != (MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "cand-1"}) {
		t.Fatalf("provenance batch = %#v", got)
	}
	if empty, err := st.MediaMetadataProvenanceBatch(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty batch = %v (%v)", empty, err)
	}
}

// A certification ceiling removes above-ceiling and unrated items before the
// list is built, so a count of the list never includes them.
func TestLibraryVisibleMediaAppliesCertification(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	libraryID, ids := seedCertifiedLibrary(t, st, "filmtv", false, "low", "mid", "high", "")
	filter := LibraryFilter{AllLibraries: true, Certification: []CertificationConstraint{
		{PluginID: "filmtv", Allowed: []string{"low", "mid"}},
	}}
	items, err := st.LibraryVisibleMedia(t.Context(), filter, libraryID)
	if err != nil {
		t.Fatal(err)
	}
	got := map[MediaID]bool{}
	for _, item := range items {
		got[item.ID] = true
	}
	want := map[MediaID]bool{ids["low"]: true, ids["mid"]: true}
	if len(items) != len(want) || !got[ids["low"]] || !got[ids["mid"]] {
		t.Fatalf("LibraryVisibleMedia under a ceiling = %v, want only %v", got, want)
	}
}

// TestMediaMetadataProvenanceBatchReadsEncryptedPlane is CORE-3511 gap 6: a
// private Media's provenance lives on its own plane, so the batch must read it
// there while unsealed and return nothing for it once sealed.
func TestMediaMetadataProvenanceBatchReadsEncryptedPlane(t *testing.T) {
	ctx := context.Background()
	st, media := seededEncryptedMedia(t, "encrypted-provenance-batch")
	defer func() { _ = st.Close() }()
	if err := st.SetMediaMetadataProvenance(ctx, media.ID, "demo", "lookup", "cand-private"); err != nil {
		t.Fatalf("SetMediaMetadataProvenance: %v", err)
	}
	if n := identificationRowCount(t, st.catalogR, `SELECT COUNT(*) FROM media_metadata_provenance WHERE media_id = ?`, media.ID); n != 0 {
		t.Fatalf("catalog provenance rows for a private Media = %d, want 0", n)
	}
	got, err := st.MediaMetadataProvenanceBatch(ctx, []MediaID{media.ID})
	if err != nil {
		t.Fatalf("MediaMetadataProvenanceBatch: %v", err)
	}
	if got[media.ID] != (MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "cand-private"}) {
		t.Fatalf("encrypted provenance batch = %#v", got)
	}
	if err := st.SealEncryptedLibraryDB(ctx, media.LibraryID, copyEncryptedLibraryDBCipher{}); err != nil {
		t.Fatalf("Seal: %v", err)
	}
	if got, err := st.MediaMetadataProvenanceBatch(ctx, []MediaID{media.ID}); err != nil || len(got) != 0 {
		t.Fatalf("sealed provenance batch = %#v, %v; want none", got, err)
	}
}
