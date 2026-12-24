package store

import "testing"

// CORE-5049: re-identification must not delete identifiers it did not derive.
func TestReidentificationKeepsOperatorAndTagExternalIDs(t *testing.T) {
	ctx := t.Context()
	st, media := seededSharedMedia(t)
	defer st.Close()
	commit := func(candidate string) {
		t.Helper()
		title := "Title " + candidate
		if _, err := st.CommitMediaIdentification(ctx, media.ID, IdentificationCommit{
			Metadata:   MediaMetadata{Title: &title},
			Provenance: MediaMetadataProvenance{PluginID: "fixture", ScraperID: "scraper", CandidateID: candidate},
		}); err != nil {
			t.Fatal(err)
		}
	}
	commit("c-1")
	if err := st.AddMediaExternalID(ctx, media.ID, "example-db", "tt-42"); err != nil {
		t.Fatal(err)
	}
	commit("c-2")
	ids, err := st.MediaExternalIDs(ctx, media.ID)
	if err != nil || len(ids) != 1 {
		t.Fatalf("external IDs after re-identify = %#v, %v", ids, err)
	}
}
