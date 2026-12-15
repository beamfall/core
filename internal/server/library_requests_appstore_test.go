//go:build beamfall_appstore

package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/auth"
)

func TestLibraryRequestsDisabledInAppStoreBuild(t *testing.T) {
	srv := newTestServer(t)

	// Viewer status always reports disabled in App Store builds.
	req := httptest.NewRequest(http.MethodGet, "/api/library-requests/status", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	authorizeViewer(req)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var status libraryRequestsStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.Enabled || status.SearchSupported {
		t.Fatalf("expected disabled status in App Store build, got %+v", status)
	}

	// Console request-bridge endpoints are refused in App Store builds.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/console/request-bridge", ""},
		{http.MethodPut, "/api/console/request-bridge", `{"enabled":true,"mode":"manual"}`},
		{http.MethodPost, "/api/console/request-bridge/test", `{}`},
		{http.MethodPost, "/api/console/request-bridge/sync", `{}`},
		{http.MethodPost, "/api/console/library-requests/req-1/status", `{"status":"approved"}`},
	} {
		var r *http.Request
		if tc.body == "" {
			r = httptest.NewRequest(tc.method, tc.path, nil)
			r.RemoteAddr = "127.0.0.1:5000"
		} else {
			r = newJSONRequest(tc.method, tc.path, strings.NewReader(tc.body))
		}
		authorizeManager(r)
		r.Header.Set(auth.CSRFHeader, "1")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s %s = %d, want 403 in App Store build: %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}
