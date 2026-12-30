package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestIntegrationUpdateSourceDownload drives the update-source download path
// against a real HTTP server: the artifact and manifest GETs, the optional
// manifest's 404, a non-200 refusal and the size bound. The hardened client
// itself must refuse a loopback source and never follow a redirect.
//
// io:egress-integration-update-source
func TestIntegrationUpdateSourceDownload(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/plugin":
			_, _ = w.Write([]byte("artifact-bytes"))
		case "/plugin.manifest":
			http.NotFound(w, r)
		case "/big":
			_, _ = w.Write([]byte(strings.Repeat("x", 64)))
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	client := srv.Client()

	raw, found, err := downloadBoundedURL(ctx, client, srv.URL+"/plugin", 1024, false)
	if err != nil || string(raw) != "artifact-bytes" {
		t.Fatalf("artifact download = %q, %v, %v", raw, found, err)
	}
	if raw, found, err := downloadBoundedURL(ctx, client, srv.URL+"/plugin.manifest", 1024, true); err != nil || found || raw != nil {
		t.Fatalf("optional manifest 404 = %q, %v, %v; want absent without error", raw, found, err)
	}
	if _, _, err := downloadBoundedURL(ctx, client, srv.URL+"/plugin.manifest", 1024, false); err == nil {
		t.Fatal("required download accepted a 404")
	}
	if _, _, err := downloadBoundedURL(ctx, client, srv.URL+"/error", 1024, false); err == nil {
		t.Fatal("download accepted HTTP 500")
	}
	if _, _, err := downloadBoundedURL(ctx, client, srv.URL+"/big", 16, false); err == nil {
		t.Fatal("download accepted a response over its size bound")
	}

	hardened := hardenedUpdateDownloadClient()
	if _, _, err := downloadBoundedURL(ctx, hardened, srv.URL+"/plugin", 1024, false); err == nil {
		t.Fatal("hardened update client reached a loopback source")
	}
	req, err := http.NewRequest(http.MethodGet, "https://updates.example.com/plugin", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := hardened.CheckRedirect(req, []*http.Request{req}); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("CheckRedirect = %v, want http.ErrUseLastResponse", err)
	}
}
