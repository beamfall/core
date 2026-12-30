package store

import (
	"strings"
	"testing"
)

// The manual ordinal keeps the parent row an operator chose (CORE-3814), so a
// refresh looks up the same release, and the catalog export carries it.
func TestMediaOperatorOrdinalParentRoundTripsAndExports(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	ctx := t.Context()
	const id = MediaID("media-alpha")
	title := "Track Seven"
	provenance := MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "rec-1"}
	want := MediaOrdinal{Sequence: "2", Index: 3, Parent: "rel-2"}
	if err := st.ApplyMediaIdentification(ctx, id, MediaMetadata{Title: &title, OperatorOrdinal: &want, OrdinalActor: "profile-default"}, provenance, nil); err != nil {
		t.Fatal(err)
	}
	got, err := st.MediaOperatorOrdinal(ctx, id)
	if err != nil || got == nil || *got != want {
		t.Fatalf("ordinal = %+v, %v; want %+v", got, err, want)
	}
	export, err := st.ExportCatalog(ctx, LibraryFilter{AllowedIDs: []LibraryID{"library-local"}})
	if err != nil {
		t.Fatal(err)
	}
	var exported *MediaOrdinal
	for _, item := range export.Media {
		if item.Media.ID == id {
			exported = item.OperatorOrdinal
		}
	}
	if exported == nil || *exported != want {
		t.Fatalf("exported ordinal = %+v, want %+v", exported, want)
	}

	// A later ordinal without a parent clears the stored one.
	plain := MediaOrdinal{Sequence: "1", Index: 4}
	if err := st.ApplyMediaIdentification(ctx, id, MediaMetadata{Title: &title, OperatorOrdinal: &plain, OrdinalActor: "profile-default"}, provenance, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := st.MediaOperatorOrdinal(ctx, id); err != nil || got == nil || *got != plain {
		t.Fatalf("ordinal after plain apply = %+v, %v; want %+v", got, err, plain)
	}

	// The column refuses a key longer than a child key may be.
	long := MediaOrdinal{Sequence: "1", Index: 4, Parent: strings.Repeat("k", 129)}
	if err := st.ApplyMediaIdentification(ctx, id, MediaMetadata{Title: &title, OperatorOrdinal: &long, OrdinalActor: "profile-default"}, provenance, nil); err == nil {
		t.Fatal("a 129-character parent key was stored")
	}
}
