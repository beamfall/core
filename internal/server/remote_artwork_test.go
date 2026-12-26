package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

type recordingRemoteArtwork struct {
	key  string
	user string
}

func (r *recordingRemoteArtwork) Serve(w http.ResponseWriter, _ *http.Request, key, user string) {
	r.key = key
	r.user = user
	w.WriteHeader(http.StatusOK)
}

func TestRemoteArtworkRouteNeedsASessionAndAWiredProxy(t *testing.T) {
	srv := newTestServer(t)
	get := func(authorize bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/remote-artwork/0123456789abcdef0123456789abcdef", nil)
		if authorize {
			authorizeViewerCookies(req)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	if rec := get(false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: status %d, want 401", rec.Code)
	}
	if rec := get(true); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unwired: status %d, want 503", rec.Code)
	}
	proxy := &recordingRemoteArtwork{}
	srv.SetRemoteArtwork(proxy)
	if rec := get(true); rec.Code != http.StatusOK || proxy.key != "0123456789abcdef0123456789abcdef" {
		t.Fatalf("wired: status %d key %q", rec.Code, proxy.key)
	}
	if proxy.user == "" {
		t.Fatal("proxy did not receive the authenticated user for its rate limit")
	}
}
