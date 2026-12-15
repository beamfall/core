//go:build !beamfall_appstore

package requestbridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSeerrClientEndpoints(t *testing.T) {
	var seenAPIKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAPIKey = r.Header.Get("X-Api-Key")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/status":
			_, _ = w.Write([]byte(`{"version":"2.1.0"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/search":
			if got := r.URL.Query().Get("query"); got != "matrix" {
				t.Fatalf("search query = %q, want matrix", got)
			}
			_, _ = w.Write([]byte(`{
				"page": 1,
				"results": [
					{
						"id": 603,
						"mediaType": "movie",
						"title": "The Matrix",
						"releaseDate": "1999-03-30",
						"posterPath": "/matrix.jpg",
						"overview": "Red pill or blue pill.",
						"mediaInfo": {"status": 5}
					},
					{
						"id": 95396,
						"mediaType": "tv",
						"name": "Severance",
						"firstAirDate": "2022-02-18",
						"posterPath": "/sev.jpg",
						"overview": "Lumon Industries.",
						"mediaInfo": {"status": 2}
					},
					{
						"id": 123,
						"mediaType": "person",
						"name": "Keanu Reeves"
					}
				]
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/request":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			if body["mediaType"] != "tv" || int(body["mediaId"].(float64)) != 95396 {
				t.Fatalf("unexpected request body: %+v", body)
			}
			_, _ = w.Write([]byte(`{"id": 77, "status": 2, "media": {"status": 3}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/request":
			_, _ = w.Write([]byte(`{
				"results": [
					{
						"id": 77,
						"status": 2,
						"type": "tv",
						"media": {"tmdbId": 95396, "mediaType": "tv", "status": 5}
					}
				]
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewSeerrClient()
	ctx := context.Background()

	status, err := client.TestConnection(ctx, srv.URL, "api-key-1")
	if err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	if status.Version != "2.1.0" || seenAPIKey != "api-key-1" {
		t.Fatalf("TestConnection got %+v key=%q", status, seenAPIKey)
	}

	results, err := client.Search(ctx, srv.URL, "api-key-1", "matrix", 1)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("len(results) = %d, want 2 (person filtered out)", len(results))
	}
	if results[0].TMDBID != 603 || results[0].Year != 1999 || results[0].PosterURL != "https://image.tmdb.org/t/p/w342/matrix.jpg" || results[0].SeerrStatus != "available" {
		t.Fatalf("result[0] = %+v", results[0])
	}
	if results[1].TMDBID != 95396 || results[1].MediaType != "tv" || results[1].Title != "Severance" || results[1].SeerrStatus != "pending" {
		t.Fatalf("result[1] = %+v", results[1])
	}

	created, err := client.CreateRequest(ctx, srv.URL, "api-key-1", "tv", 95396, []int{1, 2})
	if err != nil {
		t.Fatalf("CreateRequest: %v", err)
	}
	if created.ExternalRequestID != "77" || created.Status != "processing" {
		t.Fatalf("CreateRequest = %+v", created)
	}

	synced, err := client.SyncStatuses(ctx, srv.URL, "api-key-1")
	if err != nil {
		t.Fatalf("SyncStatuses: %v", err)
	}
	if len(synced) != 1 || synced[0].ExternalRequestID != "77" || synced[0].TMDBID != 95396 || synced[0].Status != "available" {
		t.Fatalf("SyncStatuses = %+v", synced)
	}
}

func TestSeerrClientValidationAndErrors(t *testing.T) {
	client := NewSeerrClient()
	ctx := context.Background()

	if _, err := client.TestConnection(ctx, "", "k"); err == nil {
		t.Fatal("expected error for blank URL")
	}
	if _, err := client.TestConnection(ctx, "ftp://example.com", "k"); err == nil {
		t.Fatal("expected error for non-http scheme")
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Invalid API key"}`))
	}))
	defer bad.Close()

	if _, err := client.TestConnection(ctx, bad.URL, "wrong"); err == nil {
		t.Fatal("expected error on 401")
	}
}
