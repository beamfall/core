package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

// CORE-4186: backup chunk PUTs and finalize ride on a short-lived grant bound
// to one upload session, never on the long-lived backup key.

var backupUploadChunkHeaders = map[string]string{"Upload-Offset": "5", "Upload-Chunk-SHA256": strings.Repeat("b", 64)}

func putBackupChunk(t *testing.T, srv *Server, path, grant string) *httptest.ResponseRecorder {
	t.Helper()
	return backupUploadRequest(t, srv, http.MethodPut, path, "", []byte("hello"), withUploadGrant(grant, backupUploadChunkHeaders))
}

// tamperedBackupUploadGrant returns a grant whose decoded secret differs from
// the original's. A grant is the raw URL base64 of a 32-byte secret, so its
// first character carries six full bits and replacing it always changes the
// decoded bytes. Rewriting the trailing characters does not: the last character
// holds only four significant bits, and a replacement that matched the existing
// tail left the grant unchanged, so the negative case could hit the valid path.
func tamperedBackupUploadGrant(t *testing.T, grant string) string {
	t.Helper()
	if grant == "" {
		t.Fatal("cannot tamper with an empty grant")
	}
	replacement := "A"
	if strings.HasPrefix(grant, replacement) {
		replacement = "B"
	}
	tampered := replacement + grant[1:]
	if tampered == grant {
		t.Fatalf("tampered grant equals the original: %q", grant)
	}
	return tampered
}

func finalizeBackupUpload(t *testing.T, srv *Server, path, grant string) *httptest.ResponseRecorder {
	t.Helper()
	return backupUploadRequest(t, srv, http.MethodPost, path, "", []byte(`{"fileName":"clip.mp4"}`), withUploadGrant(grant, nil))
}

type fakeGrantClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeGrantClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeGrantClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func TestBackupUploadCreateAndGetMintASessionGrant(t *testing.T) {
	t.Parallel()
	srv, fake, key := backupUploadServer(t)
	body := []byte(`{"sha256":"` + strings.Repeat("a", 64) + `","size":20,"contentType":"video/mp4"}`)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"create": backupUploadRequest(t, srv, http.MethodPost, backupUploadsPath, key, body, nil),
		"get":    backupUploadRequest(t, srv, http.MethodGet, backupUploadPath, key, nil, nil),
	} {
		var got v1BackupUploadResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s decode: %v", name, err)
		}
		if got.UploadGrant == nil || len(got.UploadGrant.Token) < 43 {
			t.Fatalf("%s minted no upload grant: %s", name, rec.Body.String())
		}
		if lifetime := time.Until(got.UploadGrant.ExpiresAt); lifetime <= 0 || lifetime > backupUploadGrantLifetime {
			t.Fatalf("%s grant lifetime = %v, want within (0, %v]", name, lifetime, backupUploadGrantLifetime)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s grant response is cacheable: %v", name, rec.Header())
		}
	}

	// A complete session takes no chunks, so it gets no grant.
	fake.session.Complete = true
	rec := backupUploadRequest(t, srv, http.MethodGet, backupUploadPath, key, nil, nil)
	if strings.Contains(rec.Body.String(), "uploadGrant") {
		t.Fatalf("complete session minted a grant: %s", rec.Body.String())
	}
}

func TestBackupUploadGrantIsBoundToItsSession(t *testing.T) {
	t.Parallel()
	srv, fake, key := backupUploadServer(t)
	grant := backupUploadGrant(t, srv, fake, key)

	otherUpload := strings.Replace(backupUploadPath, testBackupUploadID, strings.Repeat("f", 32), 1)
	otherLibrary := strings.Replace(backupUploadPath, "library-local", "library-archive", 1)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"other session PUT":      putBackupChunk(t, srv, otherUpload, grant),
		"other library PUT":      putBackupChunk(t, srv, otherLibrary, grant),
		"other session finalize": finalizeBackupUpload(t, srv, otherUpload+"/finalize", grant),
		"GET with grant":         backupUploadRequest(t, srv, http.MethodGet, backupUploadPath, "", nil, withUploadGrant(grant, nil)),
		"DELETE with grant":      backupUploadRequest(t, srv, http.MethodDelete, backupUploadPath, "", nil, withUploadGrant(grant, nil)),
		"create with grant":      backupUploadRequest(t, srv, http.MethodPost, backupUploadsPath, "", []byte(`{}`), withUploadGrant(grant, nil)),
		"grant as bearer":        backupUploadRequest(t, srv, http.MethodPut, backupUploadPath, grant, []byte("hello"), backupUploadChunkHeaders),
		"tampered grant":         putBackupChunk(t, srv, backupUploadPath, tamperedBackupUploadGrant(t, grant)),
	} {
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401: %s", name, rec.Code, rec.Body.String())
		}
	}
	if len(fake.calls) != 0 {
		t.Fatalf("store reached with a misused grant: %v", fake.calls)
	}

	if rec := putBackupChunk(t, srv, backupUploadPath, grant); rec.Code != http.StatusOK {
		t.Fatalf("own session PUT = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if rec := finalizeBackupUpload(t, srv, backupUploadFinalizePath, grant); rec.Code != http.StatusOK {
		t.Fatalf("own session finalize = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestBackupUploadChunkAndFinalizeRefuseTheScopedKey(t *testing.T) {
	t.Parallel()
	srv, fake, key := backupUploadServer(t)
	if rec := backupUploadRequest(t, srv, http.MethodPut, backupUploadPath, key, []byte("hello"), backupUploadChunkHeaders); rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT with scoped key = %d, want 401: %s", rec.Code, rec.Body.String())
	}
	if rec := backupUploadRequest(t, srv, http.MethodPost, backupUploadFinalizePath, key, []byte(`{}`), nil); rec.Code != http.StatusUnauthorized {
		t.Fatalf("finalize with scoped key = %d, want 401: %s", rec.Code, rec.Body.String())
	}
	if len(fake.calls) != 0 {
		t.Fatalf("store reached with the scoped key: %v", fake.calls)
	}
}

func TestBackupUploadGrantExpires(t *testing.T) {
	t.Parallel()
	srv, fake, key := backupUploadServer(t)
	clock := &fakeGrantClock{now: time.Now().UTC()}
	srv.uploadGrants.now = clock.Now

	grant := backupUploadGrant(t, srv, fake, key)
	clock.advance(backupUploadGrantLifetime - time.Second)
	if rec := putBackupChunk(t, srv, backupUploadPath, grant); rec.Code != http.StatusOK {
		t.Fatalf("PUT before expiry = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	clock.advance(time.Second)
	if rec := putBackupChunk(t, srv, backupUploadPath, grant); rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT at expiry = %d, want 401: %s", rec.Code, rec.Body.String())
	}

	// A session that ends sooner ends its grant with it.
	fake.session.ExpiresAt = clock.Now().Add(time.Minute).Truncate(time.Millisecond)
	rec := backupUploadRequest(t, srv, http.MethodGet, backupUploadPath, key, nil, nil)
	var got v1BackupUploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.UploadGrant == nil {
		t.Fatalf("mint = %d %v: %s", rec.Code, err, rec.Body.String())
	}
	if !got.UploadGrant.ExpiresAt.Equal(fake.session.ExpiresAt) {
		t.Fatalf("grant expiresAt = %v, want the session's %v", got.UploadGrant.ExpiresAt, fake.session.ExpiresAt)
	}
	clock.advance(time.Minute)
	if rec := putBackupChunk(t, srv, backupUploadPath, got.UploadGrant.Token); rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT after session expiry = %d, want 401: %s", rec.Code, rec.Body.String())
	}
}

func TestBackupUploadGrantDiesWithItsKey(t *testing.T) {
	t.Parallel()
	srv, fake, key := backupUploadServer(t)
	grant := backupUploadGrant(t, srv, fake, key)
	keys, err := fake.ScopedAPIKeys(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if k.Name == "backup-profile" {
			if err := fake.RevokeScopedAPIKey(context.Background(), k.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	if rec := putBackupChunk(t, srv, backupUploadPath, grant); rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT after key revocation = %d, want 401: %s", rec.Code, rec.Body.String())
	}
	if len(fake.calls) != 0 {
		t.Fatalf("store reached after key revocation: %v", fake.calls)
	}
}

// TestBackupUploadGrantIsBoundToItsMintingDevice: each device holds its own
// backup key, and a grant is bound to the key that minted it, not merely to the
// Profile. Revoking one device's key kills that device's grant while another
// device of the same Profile, minting for the same session, keeps working.
func TestBackupUploadGrantIsBoundToItsMintingDevice(t *testing.T) {
	t.Parallel()
	srv, fake, deviceA := backupUploadServer(t)
	deviceB := mintKey(t, fake.Store, "backup-second-device", "profile-default", store.ScopeBackup)
	grantA := backupUploadGrant(t, srv, fake, deviceA)
	grantB := backupUploadGrant(t, srv, fake, deviceB)

	keys, err := fake.ScopedAPIKeys(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	revoked := false
	for _, k := range keys {
		if k.Name == "backup-profile" {
			if err := fake.RevokeScopedAPIKey(context.Background(), k.ID); err != nil {
				t.Fatal(err)
			}
			revoked = true
		}
	}
	if !revoked {
		t.Fatal("device A's key not found")
	}

	// Device B's live key, sent alongside device A's grant, does not revive it.
	withDeviceB := withUploadGrant(grantA, backupUploadChunkHeaders)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"device A grant":                putBackupChunk(t, srv, backupUploadPath, grantA),
		"device A grant + device B key": backupUploadRequest(t, srv, http.MethodPut, backupUploadPath, deviceB, []byte("hello"), withDeviceB),
		"device A grant finalize":       finalizeBackupUpload(t, srv, backupUploadFinalizePath, grantA),
	} {
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s after device A's key was revoked = %d, want 401: %s", name, rec.Code, rec.Body.String())
		}
	}
	if len(fake.calls) != 0 {
		t.Fatalf("store reached with a revoked device's grant: %v", fake.calls)
	}
	if rec := putBackupChunk(t, srv, backupUploadPath, grantB); rec.Code != http.StatusOK {
		t.Fatalf("device B grant PUT = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// TestBackupUploadRedirectReplayCarriesNoReusableCredential replays exactly
// the headers a client sent on a chunk PUT, as a followed redirect would, at
// every other backup and catalog route: the grant opens none of them, and
// after finalize it no longer opens its own session either.
func TestBackupUploadRedirectReplayCarriesNoReusableCredential(t *testing.T) {
	t.Parallel()
	srv, fake, key := backupUploadServer(t)
	grant := backupUploadGrant(t, srv, fake, key)
	sent := withUploadGrant(grant, backupUploadChunkHeaders)
	if _, ok := sent["Authorization"]; ok {
		t.Fatal("chunk PUT carries an Authorization header")
	}
	otherUpload := strings.Replace(backupUploadPath, testBackupUploadID, strings.Repeat("e", 32), 1)
	for _, target := range []struct{ method, path string }{
		{http.MethodPut, otherUpload},
		{http.MethodPost, otherUpload + "/finalize"},
		{http.MethodGet, backupUploadPath},
		{http.MethodDelete, backupUploadPath},
		{http.MethodPost, backupUploadsPath},
		{http.MethodGet, "/v1/backups/library-local/status"},
		{http.MethodPost, "/v1/backups/media"},
		{http.MethodGet, "/v1/libraries"},
	} {
		rec := backupUploadRequest(t, srv, target.method, target.path, "", []byte("hello"), sent)
		if rec.Code < 400 {
			t.Errorf("replayed %s %s = %d, want a refusal", target.method, target.path, rec.Code)
		}
	}
	if rec := finalizeBackupUpload(t, srv, backupUploadFinalizePath, grant); rec.Code != http.StatusOK {
		t.Fatalf("finalize = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"PUT after finalize":      putBackupChunk(t, srv, backupUploadPath, grant),
		"finalize after finalize": finalizeBackupUpload(t, srv, backupUploadFinalizePath, grant),
	} {
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s = %d, want 401", name, rec.Code)
		}
	}

	grant = backupUploadGrant(t, srv, fake, key)
	if rec := backupUploadRequest(t, srv, http.MethodDelete, backupUploadPath, key, nil, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("cancel = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if rec := putBackupChunk(t, srv, backupUploadPath, grant); rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT after cancel = %d, want 401", rec.Code)
	}
}

// TestBackupUploadRoutesNeverRedirect sends every upload route, canonical and
// in the non-canonical spellings the mux would otherwise 301 to their clean
// form, with each credential a client holds: no response is a 3xx.
func TestBackupUploadRoutesNeverRedirect(t *testing.T) {
	t.Parallel()
	srv, fake, key := backupUploadServer(t)
	grant := backupUploadGrant(t, srv, fake, key)
	variants := func(p string) []string {
		trimmed := strings.TrimPrefix(p, "/v1/backups/")
		return []string{
			p,
			p + "/",
			strings.Replace(p, "/uploads", "//uploads", 1),
			"/v1//backups/" + trimmed,
			"/v1/backups/./" + trimmed,
			"/v1/backups/x/../" + trimmed,
			"/v1/backups/%2e%2e/backups/" + trimmed,
		}
	}
	routes := []struct{ method, path string }{
		{http.MethodPost, backupUploadsPath},
		{http.MethodGet, backupUploadPath},
		{http.MethodHead, backupUploadPath},
		{http.MethodPut, backupUploadPath},
		{http.MethodPost, backupUploadFinalizePath},
		{http.MethodDelete, backupUploadPath},
	}
	for _, route := range routes {
		for _, target := range variants(route.path) {
			for name, headers := range map[string]map[string]string{
				"grant": withUploadGrant(grant, backupUploadChunkHeaders),
				"key":   {"Authorization": "Bearer " + key},
				"none":  nil,
			} {
				req := httptest.NewRequest(route.method, target, bytes.NewReader([]byte("hello")))
				req.Header.Set("Content-Type", "application/json")
				for h, v := range headers {
					req.Header.Set(h, v)
				}
				rec := httptest.NewRecorder()
				srv.ServeHTTP(rec, req)
				if rec.Code >= 300 && rec.Code < 400 {
					t.Errorf("%s %s with %s = %d (Location %q), want no redirect", route.method, target, name, rec.Code, rec.Header().Get("Location"))
				}
			}
		}
	}
}

// TestBackupUploadGrantIsNeverLogged captures every log line of a grant's life
// (mint, use, misuse, expiry, finalize) and every refusal body: the secret
// appears in none of them.
func TestBackupUploadGrantIsNeverLogged(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	srv, fake, key := backupUploadServer(t)
	grant := backupUploadGrant(t, srv, fake, key)
	otherUpload := strings.Replace(backupUploadPath, testBackupUploadID, strings.Repeat("d", 32), 1)
	fake.errs["put"] = store.ErrBackupUploadOffsetConflict
	recs := []*httptest.ResponseRecorder{
		putBackupChunk(t, srv, backupUploadPath, grant),
		putBackupChunk(t, srv, otherUpload, grant),
		backupUploadRequest(t, srv, http.MethodGet, backupUploadPath, grant, nil, nil),
		finalizeBackupUpload(t, srv, backupUploadFinalizePath, grant),
		putBackupChunk(t, srv, backupUploadPath, grant),
	}
	for i, rec := range recs {
		if strings.Contains(rec.Body.String(), grant) {
			t.Errorf("response %d echoes the grant: %s", i, rec.Body.String())
		}
		for name, values := range rec.Header() {
			if strings.Contains(strings.Join(values, " "), grant) {
				t.Errorf("response %d header %s carries the grant", i, name)
			}
		}
	}
	if logs.Len() == 0 {
		t.Fatal("no log lines captured; the check would prove nothing")
	}
	if strings.Contains(logs.String(), grant) {
		t.Fatalf("grant secret reached the log:\n%s", logs.String())
	}
}

func TestBackupUploadGrantRegistryIsBounded(t *testing.T) {
	t.Parallel()
	grants := newBackupUploadGrants(time.Now)
	binding := backupUploadGrantBinding{libraryID: "library-local", profileID: "profile-default", uploadID: testBackupUploadID, apiKeyID: "key"}
	var tokens []string
	for range backupUploadGrantsPerUpload + 2 {
		grant, err := grants.issue(binding, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, grant.Token)
	}
	if len(grants.byHash) != backupUploadGrantsPerUpload {
		t.Fatalf("live grants for one session = %d, want %d", len(grants.byHash), backupUploadGrantsPerUpload)
	}
	if _, ok := grants.redeem(tokens[len(tokens)-1], binding.libraryID, binding.uploadID); !ok {
		t.Fatal("newest grant was evicted")
	}

	for i := len(grants.byHash); i < backupUploadGrantsMax; i++ {
		other := binding
		other.uploadID = fmt.Sprintf("upload-%d", i)
		if _, err := grants.issue(other, time.Time{}); err != nil {
			t.Fatalf("issue %d: %v", i, err)
		}
	}
	other := binding
	other.uploadID = "overflow"
	if _, err := grants.issue(other, time.Time{}); err != errBackupUploadGrantsFull {
		t.Fatalf("issue past the cap = %v, want errBackupUploadGrantsFull", err)
	}
}
