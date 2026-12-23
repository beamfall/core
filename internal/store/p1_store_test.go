package store

import (
	"context"
	"testing"
)

func TestCommitMediaIdentificationPurgesResidueAndClearsUnmatched(t *testing.T) {
	st := openSeeded(t)
	ctx := context.Background()

	title := "Alpha"
	// Seed an initial identification on media-alpha for candidate "cand-1".
	if _, err := st.CommitMediaIdentification(ctx, "media-alpha", IdentificationCommit{
		Metadata:   MediaMetadata{Title: &title},
		Provenance: MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "cand-1"},
	}); err != nil {
		t.Fatalf("initial commit: %v", err)
	}

	// Seed an unmatched row, a scraper-owned artwork candidate, an operator artwork
	// candidate (empty plugin_id/scraper_id), an auto-derived external ID, and a
	// feed-guid external ID.
	if err := st.QueueUnmatched(ctx, UnmatchedItem{
		MediaID: "media-alpha", PluginID: "demo", ScraperID: "lookup",
	}); err != nil {
		t.Fatalf("QueueUnmatched: %v", err)
	}
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO artwork_candidate(id, media_id, slot, source_url, plugin_id, scraper_id, created_at_ms)
		VALUES ('ac-scraper', 'media-alpha', 'poster', 'https://example.test/s.jpg', 'demo', 'lookup', 1),
		       ('ac-operator', 'media-alpha', 'poster', 'https://example.test/op.jpg', '', '', 2)
	`); err != nil {
		t.Fatalf("insert artwork_candidate: %v", err)
	}
	if err := st.AddMediaExternalID(ctx, "media-alpha", "tmdb", "100"); err != nil {
		t.Fatalf("AddMediaExternalID tmdb: %v", err)
	}
	if err := st.AddMediaExternalID(ctx, "media-alpha", subscriptionFeedGUIDScheme, "guid-keep"); err != nil {
		t.Fatalf("AddMediaExternalID feed-guid: %v", err)
	}

	// Same candidate refresh should NOT purge artwork_candidate or media_external_id.
	if _, err := st.CommitMediaIdentification(ctx, "media-alpha", IdentificationCommit{
		Metadata:       MediaMetadata{Title: &title},
		Provenance:     MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "cand-1"},
		ClearUnmatched: true,
	}); err != nil {
		t.Fatalf("same-candidate commit: %v", err)
	}
	var unmatchedCount int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM unmatched_queue WHERE media_id = 'media-alpha'`).Scan(&unmatchedCount); err != nil {
		t.Fatal(err)
	}
	if unmatchedCount != 0 {
		t.Fatalf("unmatched_queue count = %d, want 0 after ClearUnmatched", unmatchedCount)
	}
	var acCount int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM artwork_candidate WHERE media_id = 'media-alpha'`).Scan(&acCount); err != nil {
		t.Fatal(err)
	}
	if acCount != 2 {
		t.Fatalf("artwork_candidate count = %d, want 2 on same-candidate refresh", acCount)
	}

	// Changing candidate to "cand-2" purges scraper-owned artwork_candidate and
	// auto-derived media_external_id, while keeping operator artwork and feed-guid.
	if _, err := st.CommitMediaIdentification(ctx, "media-alpha", IdentificationCommit{
		Metadata:   MediaMetadata{Title: &title},
		Provenance: MediaMetadataProvenance{PluginID: "demo", ScraperID: "lookup", CandidateID: "cand-2"},
	}); err != nil {
		t.Fatalf("candidate-change commit: %v", err)
	}
	var scraperAC, opAC int
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM artwork_candidate WHERE id = 'ac-scraper'`).Scan(&scraperAC); err != nil {
		t.Fatal(err)
	}
	if err := st.catalogR.QueryRowContext(ctx, `SELECT COUNT(*) FROM artwork_candidate WHERE id = 'ac-operator'`).Scan(&opAC); err != nil {
		t.Fatal(err)
	}
	if scraperAC != 0 || opAC != 1 {
		t.Fatalf("scraperAC=%d opAC=%d, want 0 and 1", scraperAC, opAC)
	}
	ids, err := st.MediaExternalIDs(ctx, "media-alpha")
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0].Scheme != subscriptionFeedGUIDScheme {
		t.Fatalf("external IDs = %+v, want only feed-guid preserved", ids)
	}
}
