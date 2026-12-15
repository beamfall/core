//go:build !beamfall_appstore

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

func TestLibraryRequestsViewerAndConsoleFlow(t *testing.T) {
	srv, st := newTestServerWithStore(t)

	// Mock Seerr upstream.
	seerr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "seerr-secret-9999" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/status":
			_, _ = w.Write([]byte(`{"version":"2.3.0"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/search":
			_, _ = w.Write([]byte(`{
				"results": [
					{"id": 603, "mediaType": "movie", "title": "The Matrix", "releaseDate": "1999-03-30", "posterPath": "/m.jpg", "overview": "Simulation."},
					{"id": 424242, "mediaType": "movie", "title": "Alpha Film", "releaseDate": "2020-01-01", "posterPath": "/a.jpg", "overview": "Already local."}
				]
			}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/request":
			_, _ = w.Write([]byte(`{"id": 501, "status": 1, "media": {"status": 2}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/request":
			_, _ = w.Write([]byte(`{"results": [{"id": 501, "status": 2, "type": "movie", "media": {"tmdbId": 603, "mediaType": "movie", "status": 5}}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer seerr.Close()

	// Seed local external ID match for 424242.
	if err := st.AddMediaExternalID(context.Background(), "media-alpha", "tmdb", "424242"); err != nil {
		t.Fatalf("AddMediaExternalID: %v", err)
	}

	call := func(method, path, body string, setup func(*http.Request)) *httptest.ResponseRecorder {
		var req *http.Request
		if body == "" {
			req = httptest.NewRequest(method, path, nil)
			req.RemoteAddr = "127.0.0.1:5000"
		} else {
			req = newJSONRequest(method, path, strings.NewReader(body))
		}
		if setup != nil {
			setup(req)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	adminCall := func(method, path, body string) *httptest.ResponseRecorder {
		return call(method, path, body, func(r *http.Request) {
			authorizeManager(r)
			r.Header.Set(auth.CSRFHeader, "1")
		})
	}

	// 1. Fresh server advertises enabled=false to viewer; unauthenticated returns 401.
	if rec := call(http.MethodGet, "/api/library-requests/status", "", nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anon status = %d, want 401", rec.Code)
	}
	rec := call(http.MethodGet, "/api/library-requests/status", "", authorizeViewer)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer status = %d: %s", rec.Code, rec.Body.String())
	}
	var stResp libraryRequestsStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &stResp); err != nil {
		t.Fatal(err)
	}
	if stResp.Enabled || stResp.SearchSupported {
		t.Fatalf("fresh status = %+v, want disabled", stResp)
	}

	// Viewer cannot hit console endpoints.
	if rec := call(http.MethodGet, "/api/console/request-bridge", "", authorizeViewer); rec.Code != http.StatusForbidden {
		t.Fatalf("viewer console GET = %d, want 403", rec.Code)
	}

	// 2. Console tests & configures Seerr bridge.
	rec = adminCall(http.MethodPost, "/api/console/request-bridge/test", `{"seerrURL":"`+seerr.URL+`","seerrAPIKey":"seerr-secret-9999"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("test connection = %d: %s", rec.Code, rec.Body.String())
	}

	rec = adminCall(http.MethodPut, "/api/console/request-bridge", `{"enabled":true,"mode":"seerr","seerrURL":"`+seerr.URL+`","seerrAPIKey":"seerr-secret-9999","autoApprove":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put config = %d: %s", rec.Code, rec.Body.String())
	}

	// Saving again with blank API key preserves existing secret, and GET masks it.
	rec = adminCall(http.MethodPut, "/api/console/request-bridge", `{"enabled":true,"mode":"seerr","seerrURL":"`+seerr.URL+`","seerrAPIKey":"","autoApprove":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put config blank key = %d: %s", rec.Code, rec.Body.String())
	}
	rec = adminCall(http.MethodGet, "/api/console/request-bridge", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get config = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "seerr-secret-9999") {
		t.Fatalf("GET leaked raw API key: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "••••9999") {
		t.Fatalf("GET missing masked API key: %s", rec.Body.String())
	}

	// 3. Viewer sees enabled + searchSupported, searches, and creates request.
	rec = call(http.MethodGet, "/api/library-requests/status", "", authorizeViewer)
	_ = json.Unmarshal(rec.Body.Bytes(), &stResp)
	if !stResp.Enabled || !stResp.SearchSupported {
		t.Fatalf("enabled status = %+v", stResp)
	}

	rec = call(http.MethodGet, "/api/library-requests/search?q=matrix", "", authorizeViewer)
	if rec.Code != http.StatusOK {
		t.Fatalf("search = %d: %s", rec.Code, rec.Body.String())
	}
	var searchBody struct {
		Results []librarySearchResultPayload `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &searchBody); err != nil {
		t.Fatal(err)
	}
	if len(searchBody.Results) != 2 {
		t.Fatalf("search results = %+v", searchBody.Results)
	}
	if searchBody.Results[0].InLibrary || !searchBody.Results[1].InLibrary || searchBody.Results[1].LocalMediaID != "media-alpha" {
		t.Fatalf("catalog match annotation = %+v", searchBody.Results)
	}

	rec = call(http.MethodPost, "/api/library-requests", `{"mediaType":"movie","externalID":"603","title":"The Matrix","year":1999}`, authorizeViewer)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	var createResp struct {
		Request store.LibraryRequest `json:"request"`
		Created bool                 `json:"created"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createResp); err != nil {
		t.Fatal(err)
	}
	if !createResp.Created || createResp.Request.ExternalRequestID != "501" {
		t.Fatalf("createResp = %+v", createResp)
	}

	// 4. Sync updates status from Seerr.
	rec = adminCall(http.MethodPost, "/api/console/request-bridge/sync", `{}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("sync = %d: %s", rec.Code, rec.Body.String())
	}
	var syncResp struct {
		Updated  int                    `json:"updated"`
		Requests []store.LibraryRequest `json:"requests"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &syncResp); err != nil {
		t.Fatal(err)
	}
	if syncResp.Updated != 1 || len(syncResp.Requests) != 1 || syncResp.Requests[0].Status != store.LibraryRequestStatusAvailable {
		t.Fatalf("syncResp = %+v", syncResp)
	}

	// 5. Console can update status manually; viewer can delete own pending request.
	rec = adminCall(http.MethodPost, "/api/console/library-requests/"+createResp.Request.ID+"/status", `{"status":"pending"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin status update = %d: %s", rec.Code, rec.Body.String())
	}
	rec = call(http.MethodDelete, "/api/library-requests/"+createResp.Request.ID, "", authorizeViewer)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer delete pending = %d: %s", rec.Code, rec.Body.String())
	}
}
