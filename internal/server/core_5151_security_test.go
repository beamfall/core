package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/moderation"
	"github.com/beamfall/core/internal/store"
)

type fakeFolderArtworkNoPolicyStore struct {
	data []byte
}

func (f *fakeFolderArtworkNoPolicyStore) SetFolderCoverImage(context.Context, store.LibraryID, string, []byte, store.LibraryFilter, time.Time) (store.FolderMetadata, error) {
	return store.FolderMetadata{}, nil
}

func (f *fakeFolderArtworkNoPolicyStore) ReadFolderCoverImage(context.Context, store.LibraryID, string, store.LibraryFilter) ([]byte, error) {
	return f.data, nil
}

func (f *fakeFolderArtworkNoPolicyStore) AppendActivity(context.Context, store.ActivityEntry) error {
	return nil
}

type fakeFolderArtworkPolicyStore struct {
	encrypted  bool
	restricted bool
	encErr     error
	resErr     error
	data       []byte
}

func (f *fakeFolderArtworkPolicyStore) SetFolderCoverImage(context.Context, store.LibraryID, string, []byte, store.LibraryFilter, time.Time) (store.FolderMetadata, error) {
	return store.FolderMetadata{}, nil
}

func (f *fakeFolderArtworkPolicyStore) ReadFolderCoverImage(context.Context, store.LibraryID, string, store.LibraryFilter) ([]byte, error) {
	return f.data, nil
}

func (f *fakeFolderArtworkPolicyStore) AppendActivity(context.Context, store.ActivityEntry) error {
	return nil
}

func (f *fakeFolderArtworkPolicyStore) LibraryEncrypted(context.Context, store.LibraryID) (bool, error) {
	return f.encrypted, f.encErr
}

func (f *fakeFolderArtworkPolicyStore) LibraryRestricted(context.Context, store.LibraryID) (bool, error) {
	return f.restricted, f.resErr
}

func TestServeFolderArtworkNoStoreForRestrictedAndEncrypted(t *testing.T) {
	t.Parallel()
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	for _, tc := range []struct {
		name      string
		store     folderArtworkStore
		wantCache string
	}{
		{name: "standard", store: &fakeFolderArtworkPolicyStore{data: pngBytes}, wantCache: "private, max-age=31536000, immutable"},
		{name: "restricted", store: &fakeFolderArtworkPolicyStore{restricted: true, data: pngBytes}, wantCache: "no-store"},
		{name: "encrypted", store: &fakeFolderArtworkPolicyStore{encrypted: true, data: pngBytes}, wantCache: "no-store"},
		{name: "policy_error", store: &fakeFolderArtworkPolicyStore{encErr: errors.New("boom"), data: pngBytes}, wantCache: "no-store"},
		{name: "no_policy_interface", store: &fakeFolderArtworkNoPolicyStore{data: pngBytes}, wantCache: "no-store"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newTestServer(t)
			srv.folderArtwork = tc.store
			req := httptest.NewRequest(http.MethodGet, "/api/media/folder-artwork/library-local/token123", nil)
			authorizeViewer(req)
			rec := httptest.NewRecorder()
			srv.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			if got := rec.Header().Get("Cache-Control"); got != tc.wantCache {
				t.Fatalf("Cache-Control = %q, want %q", got, tc.wantCache)
			}
			if got := rec.Header().Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
				t.Fatalf("CSP = %q, want sandbox CSP", got)
			}
		})
	}
}

func TestCORSRejectsCrossSchemeAndMalformedOriginsAndDirectTLSEmitsHSTS(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t)

	for _, origin := range []string{
		"http://beamfall.test",
		"https://user@beamfall.test",
		"https://beamfall.test/path",
		"https://beamfall.test?q=1",
		"https://beamfall.test#frag",
	} {
		req := newJSONRequest(http.MethodPost, "/api/graphql", bytes.NewReader([]byte(`{"query":"query { serverInfo { name } }"}`)))
		req.Host = "beamfall.test"
		req.TLS = &tls.ConnectionState{}
		req.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("origin %q: status = %d, want 403", origin, rec.Code)
		}
		if got := rec.Header().Get("Strict-Transport-Security"); got != "max-age=31536000" {
			t.Fatalf("origin %q: HSTS = %q, want max-age=31536000", origin, got)
		}
		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("origin %q: nosniff = %q, want nosniff", origin, got)
		}
	}
}

func TestWriteJSONDefaultsToNoStoreAndPreservesExplicitCacheControl(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, map[string]bool{"ok": true})
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("default Cache-Control = %q, want no-store", got)
	}

	custom := httptest.NewRecorder()
	custom.Header().Set("Cache-Control", "private, max-age=60")
	writeJSON(custom, http.StatusOK, map[string]bool{"ok": true})
	if got := custom.Header().Get("Cache-Control"); got != "private, max-age=60" {
		t.Fatalf("explicit Cache-Control = %q, want preserved", got)
	}
}

func TestEnrollDeviceRejectsBrowserOrigin(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t)
	req := newJSONRequest(http.MethodPost, "/api/enroll", bytes.NewReader([]byte(`{"code":"ABCDEFGH","deviceName":"Browser"}`)))
	req.Header.Set(auth.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "/api/web/enroll") {
		t.Fatalf("body = %q, want /api/web/enroll hint", rec.Body.String())
	}
}

func TestOIDCStartAndModerationRateLimits(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t)
	srv.SetOIDC(&OIDCController{providerName: "TestOIDC"})
	srv.oidcStartLimiter = newFixedWindowLimiter(2, time.Minute, 16)

	for i := 0; i < 2; i++ {
		req := newJSONRequest(http.MethodPost, "/api/web/oidc/start", bytes.NewReader([]byte(`{}`)))
		req.RemoteAddr = "198.51.100.10:1234"
		req.TLS = &tls.ConnectionState{}
		req.Header.Set(auth.CSRFHeader, "1")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code == http.StatusTooManyRequests {
			t.Fatalf("attempt %d unexpectedly rate limited", i)
		}
	}
	req := newJSONRequest(http.MethodPost, "/api/web/oidc/start", bytes.NewReader([]byte(`{}`)))
	req.RemoteAddr = "198.51.100.10:1234"
	req.TLS = &tls.ConnectionState{}
	req.Header.Set(auth.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd OIDC start status = %d, want 429", rec.Code)
	}

	modSvc, err := moderation.Open(t.TempDir()+"/mod.json", moderation.ContactInfo{})
	if err != nil {
		t.Fatalf("moderation.Open: %v", err)
	}
	srv.moderation = modSvc
	srv.moderationLimiter = newFixedWindowLimiter(2, time.Minute, 16)
	for i := 0; i < 2; i++ {
		mreq := newJSONRequest(http.MethodPost, "/api/moderation/block", bytes.NewReader([]byte(`{"targetType":"media","targetId":"m1"}`)))
		authorizeViewer(mreq)
		mreq.Header.Set(auth.CSRFHeader, "1")
		mrec := httptest.NewRecorder()
		srv.ServeHTTP(mrec, mreq)
		if mrec.Code != http.StatusOK {
			t.Fatalf("block %d status = %d, want 200: %s", i, mrec.Code, mrec.Body.String())
		}
	}
	mreq := newJSONRequest(http.MethodPost, "/api/moderation/block", bytes.NewReader([]byte(`{"targetType":"media","targetId":"m2"}`)))
	authorizeViewer(mreq)
	mreq.Header.Set(auth.CSRFHeader, "1")
	mrec := httptest.NewRecorder()
	srv.ServeHTTP(mrec, mreq)
	if mrec.Code != http.StatusTooManyRequests {
		t.Fatalf("3rd block status = %d, want 429", mrec.Code)
	}
}

func TestHSTSFollowsTrustedProxyResolution(t *testing.T) {
	t.Parallel()
	srv := newTestServer(t)
	kp, err := ParseKnownProxies("10.0.0.10", false)
	if err != nil {
		t.Fatalf("ParseKnownProxies: %v", err)
	}
	srv.knownProxies = kp

	// Trusted proxy declaring https emits HSTS.
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.RemoteAddr = "10.0.0.10:54321"
	req.Header.Set("X-Forwarded-For", "198.51.100.7")
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if got := rec.Header().Get("Strict-Transport-Security"); got != "max-age=31536000" {
		t.Fatalf("trusted proxy https HSTS = %q, want max-age=31536000", got)
	}

	// Untrusted peer spoofing X-Forwarded-Proto: https does NOT emit HSTS.
	untrusted := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	untrusted.RemoteAddr = "198.51.100.9:54321"
	untrusted.Header.Set("X-Forwarded-For", "198.51.100.7")
	untrusted.Header.Set("X-Forwarded-Proto", "https")
	urec := httptest.NewRecorder()
	srv.ServeHTTP(urec, untrusted)
	if got := urec.Header().Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("untrusted proxy https HSTS = %q, want empty", got)
	}
}

func TestRequestRemoteIPNormalizationAndLimiterEviction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		remoteAddr string
		want       string
	}{
		{"", ""},
		{"   ", ""},
		{":1234", ""},
		{"198.51.100.10:1234", "198.51.100.10/32"},
		{"[::ffff:198.51.100.10]:1234", "198.51.100.10/32"},
		{"[2001:db8:1:2:aaaa:bbbb:cccc:dddd]:443", "2001:db8:1:2::/64"},
		{"[2001:db8:1:2:1111:2222:3333:4444%eth0]:443", "2001:db8:1:2::/64"},
	} {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.RemoteAddr = tc.remoteAddr
		if got := requestRemoteIP(req); got != tc.want {
			t.Fatalf("requestRemoteIP(%q) = %q, want %q", tc.remoteAddr, got, tc.want)
		}
	}

	now := time.Unix(1000, 0)
	lim := newFixedWindowLimiter(2, time.Minute, 2)
	lim.now = func() time.Time { return now }

	if !lim.allow("k1") {
		t.Fatal("k1 should be allowed")
	}
	now = now.Add(10 * time.Second)
	if !lim.allow("k2") {
		t.Fatal("k2 should be allowed")
	}
	now = now.Add(10 * time.Second)
	// At capacity with no expired entries: k1 expires soonest and must be evicted.
	if !lim.allow("k3") {
		t.Fatal("k3 should be allowed")
	}
	if _, ok := lim.buckets["k1"]; ok {
		t.Fatal("expected soonest-expiring key k1 to be evicted")
	}
	if _, ok := lim.buckets["k2"]; !ok {
		t.Fatal("expected newer key k2 to remain")
	}
	if _, ok := lim.buckets["k3"]; !ok {
		t.Fatal("expected inserted key k3 to remain")
	}
}
