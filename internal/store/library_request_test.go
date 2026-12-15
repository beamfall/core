package store

import (
	"context"
	"errors"
	"testing"
)

func openTestLibraryRequestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), t.TempDir(), Options{SeedDevelopmentData: true})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestLibraryRequestConfigDefaultsValidationAndRoundTrip(t *testing.T) {
	ctx := context.Background()
	st := openTestLibraryRequestStore(t)

	def, err := st.LibraryRequestConfig(ctx)
	if err != nil {
		t.Fatalf("LibraryRequestConfig default: %v", err)
	}
	if def.Enabled || def.Mode != RequestBridgeModeManual || def.SeerrURL != "" || def.SeerrAPIKey != "" || def.AutoApprove {
		t.Fatalf("unexpected default config: %+v", def)
	}

	saved, err := st.SetLibraryRequestConfig(ctx, LibraryRequestConfig{
		Enabled:     true,
		Mode:        RequestBridgeModeSeerr,
		SeerrURL:    "https://requests.example.com/",
		SeerrAPIKey: "secret-key-1234",
		AutoApprove: true,
	})
	if err != nil {
		t.Fatalf("SetLibraryRequestConfig: %v", err)
	}
	if !saved.Enabled || saved.Mode != RequestBridgeModeSeerr || saved.SeerrURL != "https://requests.example.com" || saved.SeerrAPIKey != "secret-key-1234" || !saved.AutoApprove {
		t.Fatalf("saved config mismatch: %+v", saved)
	}

	got, err := st.LibraryRequestConfig(ctx)
	if err != nil {
		t.Fatalf("LibraryRequestConfig reload: %v", err)
	}
	if got.Enabled != saved.Enabled || got.Mode != saved.Mode || got.SeerrURL != saved.SeerrURL || got.SeerrAPIKey != saved.SeerrAPIKey || got.AutoApprove != saved.AutoApprove {
		t.Fatalf("reloaded config = %+v, want %+v", got, saved)
	}

	for _, bad := range []LibraryRequestConfig{
		{Mode: "invalid"},
		{Mode: RequestBridgeModeSeerr, SeerrURL: "ftp://bad.example"},
		{Mode: RequestBridgeModeSeerr, SeerrURL: "not-a-url"},
	} {
		if _, err := st.SetLibraryRequestConfig(ctx, bad); err == nil {
			t.Fatalf("expected validation error for %+v", bad)
		}
	}
}

func TestLibraryRequestLifecycleAndIdempotency(t *testing.T) {
	ctx := context.Background()
	st := openTestLibraryRequestStore(t)

	first, created, err := st.CreateLibraryRequest(ctx, CreateLibraryRequestInput{
		ProfileID:  "profile-default",
		MediaType:  LibraryRequestMediaMovie,
		ExternalID: "603",
		Title:      "The Matrix",
		Year:       1999,
		PosterURL:  "https://image.tmdb.org/t/p/w342/matrix.jpg",
		Overview:   "Welcome to the real world.",
	})
	if err != nil {
		t.Fatalf("CreateLibraryRequest: %v", err)
	}
	if !created {
		t.Fatal("expected created=true on first request")
	}
	if first.Status != LibraryRequestStatusPending {
		t.Fatalf("status = %q, want pending", first.Status)
	}

	// Duplicate active request for same (mediaType, externalID) returns existing row.
	dup, createdDup, err := st.CreateLibraryRequest(ctx, CreateLibraryRequestInput{
		ProfileID:  "profile-kids",
		MediaType:  LibraryRequestMediaMovie,
		ExternalID: "603",
		Title:      "The Matrix",
		Year:       1999,
	})
	if err != nil {
		t.Fatalf("duplicate CreateLibraryRequest: %v", err)
	}
	if createdDup {
		t.Fatal("expected created=false on duplicate active request")
	}
	if dup.ID != first.ID {
		t.Fatalf("duplicate ID = %q, want %q", dup.ID, first.ID)
	}

	// TV request with seasons.
	tvReq, tvCreated, err := st.CreateLibraryRequest(ctx, CreateLibraryRequestInput{
		ProfileID:  "profile-default",
		MediaType:  LibraryRequestMediaTV,
		ExternalID: "95396",
		Title:      "Severance",
		Year:       2022,
		Seasons:    []int{2, 1, 2},
	})
	if err != nil || !tvCreated {
		t.Fatalf("CreateLibraryRequest tv: %v created=%v", err, tvCreated)
	}
	if len(tvReq.Seasons) != 2 || tvReq.Seasons[0] != 1 || tvReq.Seasons[1] != 2 {
		t.Fatalf("normalized seasons = %v, want [1 2]", tvReq.Seasons)
	}

	// Update status and note.
	updated, err := st.UpdateLibraryRequestStatus(ctx, first.ID, LibraryRequestStatusDeclined, "Already on shelf")
	if err != nil {
		t.Fatalf("UpdateLibraryRequestStatus: %v", err)
	}
	if updated.Status != LibraryRequestStatusDeclined || updated.Note != "Already on shelf" {
		t.Fatalf("updated = %+v", updated)
	}

	// Declined request is no longer active, so a new request can be created.
	reReq, reCreated, err := st.CreateLibraryRequest(ctx, CreateLibraryRequestInput{
		ProfileID:  "profile-default",
		MediaType:  LibraryRequestMediaMovie,
		ExternalID: "603",
		Title:      "The Matrix",
		Year:       1999,
	})
	if err != nil || !reCreated || reReq.ID == first.ID {
		t.Fatalf("re-request after declined = (%+v, %v, %v)", reReq, reCreated, err)
	}

	// List all vs by profile.
	all, err := st.ListLibraryRequests(ctx, "")
	if err != nil {
		t.Fatalf("ListLibraryRequests: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("len(all) = %d, want 3", len(all))
	}

	// Delete one.
	if err := st.DeleteLibraryRequest(ctx, tvReq.ID); err != nil {
		t.Fatalf("DeleteLibraryRequest: %v", err)
	}
	if _, err := st.GetLibraryRequest(ctx, tvReq.ID); !errors.Is(err, ErrLibraryRequestNotFound) {
		t.Fatalf("GetLibraryRequest after delete = %v, want ErrLibraryRequestNotFound", err)
	}
}

func TestMatchLibraryCatalogItemExternalIDAndTitleYear(t *testing.T) {
	ctx := context.Background()
	st := openTestLibraryRequestStore(t)

	// Attach TMDB external ID to seeded media-alpha.
	if err := st.AddMediaExternalID(ctx, "media-alpha", "tmdb", "424242"); err != nil {
		t.Fatalf("AddMediaExternalID: %v", err)
	}
	match, err := st.MatchLibraryCatalogItem(ctx, LibraryRequestMediaMovie, "424242", "Unrelated Title", 2020)
	if err != nil {
		t.Fatalf("MatchLibraryCatalogItem by tmdb: %v", err)
	}
	if !match.InLibrary || match.LocalMediaID != "media-alpha" {
		t.Fatalf("tmdb match = %+v, want inLibrary with media-alpha", match)
	}

	// Normalized title + year fallback against seeded entity or media.
	if _, err := st.catalogW.ExecContext(ctx, `
		INSERT INTO media (id, library_id, title, duration_seconds, container, codec, year)
		VALUES ('media-matrix', 'library-local', 'The Matrix', 8160, 'mkv', 'h264', 1999)
	`); err != nil {
		t.Fatalf("insert test media: %v", err)
	}
	titleMatch, err := st.MatchLibraryCatalogItem(ctx, LibraryRequestMediaMovie, "999999", "the matrix!", 1999)
	if err != nil {
		t.Fatalf("MatchLibraryCatalogItem by title+year: %v", err)
	}
	if !titleMatch.InLibrary || titleMatch.LocalMediaID != "media-matrix" {
		t.Fatalf("title+year match = %+v, want media-matrix", titleMatch)
	}

	// Wrong year should not match.
	wrongYear, err := st.MatchLibraryCatalogItem(ctx, LibraryRequestMediaMovie, "999999", "The Matrix", 2021)
	if err != nil {
		t.Fatalf("MatchLibraryCatalogItem wrong year: %v", err)
	}
	if wrongYear.InLibrary {
		t.Fatalf("expected no match for wrong year, got %+v", wrongYear)
	}
}
