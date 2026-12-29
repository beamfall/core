package server

import (
	"encoding/json"
	"fmt"
	"hash/crc64"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// importLACMedia imports one file into a library and returns its Media.
func importLACMedia(t *testing.T, st *store.Store, library store.LibraryID, path string) store.MediaID {
	t.Helper()
	media, _, err := st.ImportMediaFile(t.Context(), store.ImportMediaFile{
		LibraryID:          library,
		Path:               path,
		Title:              "Automation " + path,
		Container:          "mkv",
		Codec:              "h264",
		ContentFingerprint: fmt.Sprintf("fp-%016x", crc64.Checksum([]byte(path), crc64.MakeTable(crc64.ISO))),
		OSHash:             fmt.Sprintf("%016x", crc64.Checksum([]byte(path), crc64.MakeTable(crc64.ISO))),
	})
	if err != nil {
		t.Fatalf("ImportMediaFile(%s): %v", path, err)
	}
	return media.ID
}

func decodeAvailability(t *testing.T, rec *httptest.ResponseRecorder) v1AvailabilityResponse {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("availability status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var resp v1AvailabilityResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode availability: %v", err)
	}
	return resp
}

// TestV1LookupMediaByPath pins CORE-4258: an integration that knows an item
// only by where it wrote the file can find its Media, and hidden Media answer
// exactly like absent ones.
func TestV1LookupMediaByPath(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	visible := importLACMedia(t, st, "library-local", "/media/local/lac/one.mkv")
	importLACMedia(t, st, "library-archive", "/media/archive/lac/two.mkv")
	if err := st.AddMediaExternalID(t.Context(), visible, "example.db", "item-1"); err != nil {
		t.Fatalf("AddMediaExternalID: %v", err)
	}
	key := mintKey(t, st, "lookup", "profile-managed", store.ScopeReadCatalog)

	rec := v1Get(t, srv, "/v1/lookup/path?path=/media/local/lac/one.mkv", key)
	var found v1MediaLookupResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &found); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("path lookup = %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	if len(found.Media) != 1 || found.Media[0].ID != string(visible) ||
		len(found.Media[0].ExternalIDs) != 1 || found.Media[0].ExternalIDs[0].Value != "item-1" {
		t.Fatalf("path lookup = %#v, want %s with its identifier", found.Media, visible)
	}

	rec = v1DeviceRequest(t, srv, http.MethodGet, "/v1/lookup/path?path=/media/local/lac/one.mkv", "", "", authorizeManaged)
	if err := json.Unmarshal(rec.Body.Bytes(), &found); err != nil || rec.Code != http.StatusOK || len(found.Media) != 1 {
		t.Fatalf("device session path lookup = %d %s (%v)", rec.Code, rec.Body.String(), err)
	}

	for _, path := range []string{"/media/archive/lac/two.mkv", "/media/local/lac/absent.mkv"} {
		rec := v1Get(t, srv, "/v1/lookup/path?path="+path, key)
		if rec.Code != http.StatusOK || rec.Body.String() != "{\"media\":[]}\n" {
			t.Fatalf("hidden or absent path %s = %d %q, want 200 with an empty list", path, rec.Code, rec.Body.String())
		}
	}
	for _, path := range []string{"/v1/lookup/path", "/v1/lookup/path?path=", "/v1/lookup/path?path=lac/one.mkv"} {
		if rec := v1Get(t, srv, path, key); rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d, want 400: %s", path, rec.Code, rec.Body.String())
		}
	}
	ingestKey := mintKey(t, st, "ingest", "", store.ScopeIngest)
	if rec := v1Get(t, srv, "/v1/lookup/path?path=/media/local/lac/one.mkv", ingestKey); rec.Code != http.StatusForbidden {
		t.Fatalf("ingest key path lookup = %d, want 403", rec.Code)
	}
	if rec := v1Get(t, srv, "/v1/lookup/path?path=/media/local/lac/one.mkv", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous path lookup = %d, want 401", rec.Code)
	}
}

// TestV1AvailabilityCountsTrashAndContainers pins CORE-4258: availability
// counts a container identifier's members through the scraper that matched
// them, trashed Media are known but not present, and purged or hidden Media
// count in neither.
func TestV1AvailabilityCountsTrashAndContainers(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	ctx := t.Context()
	srv.SetV1ProviderSchemes(map[string][]store.MetadataScraper{
		"example.db": {{PluginID: "plugin.lac", ScraperID: "by-id"}},
	})
	first := importLACMedia(t, st, "library-local", "/media/local/lac/s1/e1.mkv")
	second := importLACMedia(t, st, "library-local", "/media/local/lac/s1/e2.mkv")
	hidden := importLACMedia(t, st, "library-archive", "/media/archive/lac/s1/e3.mkv")
	for _, id := range []store.MediaID{first, second, hidden} {
		if err := st.SetMediaMetadataProvenance(ctx, id, "plugin.lac", "by-id", "show-9"); err != nil {
			t.Fatalf("SetMediaMetadataProvenance: %v", err)
		}
	}
	// A leaf identifier carried directly, plus the same value under another
	// scraper the scheme does not name, which must not count.
	if err := st.AddMediaExternalID(ctx, first, "example.db", "episode-1"); err != nil {
		t.Fatalf("AddMediaExternalID: %v", err)
	}
	other := importLACMedia(t, st, "library-local", "/media/local/lac/other.mkv")
	if err := st.SetMediaMetadataProvenance(ctx, other, "plugin.lac", "search", "show-9"); err != nil {
		t.Fatalf("SetMediaMetadataProvenance: %v", err)
	}
	key := mintKey(t, st, "availability", "profile-managed", store.ScopeReadCatalog)

	got := decodeAvailability(t, v1Get(t, srv, "/v1/availability?scheme=example.db&value=show-9", key))
	if got.Status != v1AvailabilityAvailable || got.Known != 2 || got.Present != 2 || len(got.Media) != 2 {
		t.Fatalf("whole container = %+v, want available 2/2", got)
	}
	got = decodeAvailability(t, v1Get(t, srv, "/v1/availability?scheme=example.db&value=episode-1", key))
	if got.Status != v1AvailabilityAvailable || got.Known != 1 || len(got.Media) != 1 || got.Media[0].ID != string(first) {
		t.Fatalf("leaf identifier = %+v, want %s available", got, first)
	}

	all := store.LibraryFilter{AllLibraries: true, Revealed: true}
	if err := st.TrashMedia(ctx, second, all); err != nil {
		t.Fatalf("TrashMedia: %v", err)
	}
	got = decodeAvailability(t, v1Get(t, srv, "/v1/availability?scheme=example.db&value=show-9", key))
	if got.Status != v1AvailabilityPartial || got.Known != 2 || got.Present != 1 || len(got.Media) != 1 || got.Media[0].ID != string(first) {
		t.Fatalf("trashed member = %+v, want partial 1/2", got)
	}
	got = decodeAvailability(t, v1Get(t, srv, "/v1/availability?mediaID="+string(second), key))
	if got.Status != v1AvailabilityUnavailable || got.Known != 1 || got.Present != 0 || len(got.Media) != 0 {
		t.Fatalf("trashed item = %+v, want unavailable 0/1", got)
	}

	if _, err := st.PurgeTrashedBefore(ctx, time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("PurgeTrashedBefore: %v", err)
	}
	got = decodeAvailability(t, v1Get(t, srv, "/v1/availability?mediaID="+string(second), key))
	if got.Status != v1AvailabilityUnavailable || got.Known != 0 || got.Present != 0 {
		t.Fatalf("purged item = %+v, want unavailable 0/0", got)
	}
	got = decodeAvailability(t, v1Get(t, srv, "/v1/availability?scheme=example.db&value=show-9", key))
	if got.Status != v1AvailabilityAvailable || got.Known != 1 || got.Present != 1 {
		t.Fatalf("after purge = %+v, want available 1/1", got)
	}

	// Hidden and unknown Media answer the same way: nothing.
	for _, id := range []store.MediaID{hidden, "media-unknown"} {
		rec := v1Get(t, srv, "/v1/availability?mediaID="+string(id), key)
		if rec.Code != http.StatusOK || rec.Body.String() != "{\"status\":\"unavailable\",\"known\":0,\"present\":0,\"media\":[]}\n" {
			t.Fatalf("hidden or unknown %s = %d %q", id, rec.Code, rec.Body.String())
		}
	}

	rec := v1DeviceRequest(t, srv, http.MethodGet, "/v1/availability?scheme=example.db&value=show-9", "", "", authorizeManaged)
	if got := decodeAvailability(t, rec); got.Known != 1 {
		t.Fatalf("device session availability = %+v, want the same filtered answer", got)
	}
}

func TestV1AvailabilityRejectsBadQueriesAndScopes(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	key := mintKey(t, st, "availability", "profile-managed", store.ScopeReadCatalog)
	for _, path := range []string{
		"/v1/availability",
		"/v1/availability?scheme=example.db",
		"/v1/availability?value=item-7",
		"/v1/availability?scheme=example.db&value=item-7&mediaID=media-alpha",
		"/v1/availability?value=item-7&mediaID=media-alpha",
		"/v1/availability?scheme=Not%20A%20Scheme&value=item-7",
	} {
		if rec := v1Get(t, srv, path, key); rec.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d, want 400: %s", path, rec.Code, rec.Body.String())
		}
	}
	ingestKey := mintKey(t, st, "ingest", "", store.ScopeIngest)
	if rec := v1Get(t, srv, "/v1/availability?mediaID=media-alpha", ingestKey); rec.Code != http.StatusForbidden {
		t.Fatalf("ingest key availability = %d, want 403", rec.Code)
	}
	if rec := v1Get(t, srv, "/v1/availability?mediaID=media-alpha", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous availability = %d, want 401", rec.Code)
	}
}
