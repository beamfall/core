package plugin

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func signedRevocationJSON(t *testing.T, priv ed25519.PrivateKey, keyID string, version int, revoked []string) []byte {
	t.Helper()
	list := RevocationList{
		Version:       version,
		IssuedAt:      time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC),
		RevokedKeyIDs: revoked,
	}
	canonical, err := canonicalRevocationPayload(list, keyID)
	if err != nil {
		t.Fatal(err)
	}
	doc := SignedRevocationList{
		List:          list,
		RegistryKeyID: keyID,
		Signature:     base64.RawURLEncoding.EncodeToString(ed25519.Sign(priv, canonical)),
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestParseAndVerifyRevocationList(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	roots := PluginTrustRoots{Registries: map[string]RegistryTrustRoot{"reg-1": {PublicKey: pub}}}
	valid := signedRevocationJSON(t, priv, "reg-1", 4, []string{"author-1", "author-2"})

	list, err := ParseAndVerifyRevocationList(valid, roots)
	if err != nil {
		t.Fatalf("ParseAndVerifyRevocationList: %v", err)
	}
	if list.Version != 4 || !slices.Equal(list.RevokedKeyIDs, []string{"author-1", "author-2"}) {
		t.Fatalf("parsed list = %#v", list)
	}

	tampered := bytes.Replace(valid, []byte("author-2"), []byte("author-9"), 1)
	if _, err := ParseAndVerifyRevocationList(tampered, roots); !errors.Is(err, ErrRevocationCorrupt) {
		t.Fatalf("tampered err = %v, want ErrRevocationCorrupt", err)
	}

	dupKey := []byte(`{"registry_key_id":"reg-1","registry_key_id":"reg-1","signature":"abc","list":{"version":1,"issued_at":"2026-10-20T00:00:00Z","revoked_key_ids":[]}}`)
	if _, err := ParseAndVerifyRevocationList(dupKey, roots); !errors.Is(err, ErrRevocationCorrupt) {
		t.Fatalf("duplicate key err = %v, want ErrRevocationCorrupt", err)
	}

	unknownKey := signedRevocationJSON(t, priv, "other-reg", 4, []string{"author-1"})
	if _, err := ParseAndVerifyRevocationList(unknownKey, roots); !errors.Is(err, ErrRevocationCorrupt) {
		t.Fatalf("unknown key err = %v, want ErrRevocationCorrupt", err)
	}
}

func TestRevocationConsumerLifecycleAndRollback(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	roots := PluginTrustRoots{Registries: map[string]RegistryTrustRoot{"reg-1": {PublicKey: pub}}}
	v1 := signedRevocationJSON(t, priv, "reg-1", 1, []string{"author-1"})
	v2 := signedRevocationJSON(t, priv, "reg-1", 2, []string{"author-1", "author-2"})
	corrupt := bytes.Replace(v2, []byte("author-2"), []byte("author-x"), 1)

	var (
		served []byte
		status = http.StatusOK
	)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/revocations.json" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write(served)
	}))
	defer ts.Close()

	cachePath := filepath.Join(t.TempDir(), "revocations.json")
	consumer, err := NewRevocationConsumer(ts.URL+"/revocations.json", cachePath, roots)
	if err != nil {
		t.Fatalf("NewRevocationConsumer: %v", err)
	}
	if consumer.URL() != ts.URL+"/revocations.json" {
		t.Fatalf("URL() = %q", consumer.URL())
	}

	allowLocalCtx := withAllowLocalRegistry(context.Background(), true)

	// Fresh fetch caches v2.
	served = v2
	got, err := consumer.Check(allowLocalCtx)
	if err != nil || got.Stale || got.List.Version != 2 {
		t.Fatalf("fresh Check = %#v, %v", got, err)
	}
	cached, err := os.ReadFile(cachePath) // #nosec G304 -- path is beneath t.TempDir()
	if err != nil || !bytes.Equal(cached, v2) {
		t.Fatalf("cached bytes mismatch: err=%v", err)
	}

	// Rollback to v1 must return ErrRevocationRollback and fail closed, while keeping v2 cached.
	served = v1
	got, err = consumer.Check(allowLocalCtx)
	if !errors.Is(err, ErrRevocationRollback) || got.Stale || got.List.Version != 0 {
		t.Fatalf("rollback Check = %#v, %v", got, err)
	}

	// Corrupt response must return ErrRevocationCorrupt and fail closed, while keeping v2 cached.
	served = corrupt
	got, err = consumer.Check(allowLocalCtx)
	if !errors.Is(err, ErrRevocationCorrupt) || got.Stale || got.List.Version != 0 {
		t.Fatalf("corrupt Check = %#v, %v", got, err)
	}

	// Same-version byte mismatch must fail closed with ErrRevocationCorrupt.
	v2Mismatch := signedRevocationJSON(t, priv, "reg-1", 2, []string{"author-1", "author-3"})
	served = v2Mismatch
	got, err = consumer.Check(allowLocalCtx)
	if !errors.Is(err, ErrRevocationCorrupt) || got.Stale || got.List.Version != 0 {
		t.Fatalf("same-version mismatch Check = %#v, %v", got, err)
	}

	// Unavailable (503) within 24h grace falls back to stale v2.
	status = http.StatusServiceUnavailable
	got, err = consumer.Check(allowLocalCtx)
	if !errors.Is(err, ErrRevocationUnavailable) || !got.Stale || got.List.Version != 2 {
		t.Fatalf("unavailable Check = %#v, %v", got, err)
	}

	// Offline CachedOnly reads cached v2 within 24h grace without hitting the server.
	cachedGot, err := consumer.CachedOnly()
	if err != nil || !cachedGot.Stale || cachedGot.List.Version != 2 {
		t.Fatalf("CachedOnly = %#v, %v", cachedGot, err)
	}

	// A clock rollback must not extend grace indefinitely.
	consumer.now = func() time.Time { return time.Now().Add(-time.Hour) }
	if future, err := consumer.CachedOnly(); !errors.Is(err, ErrRevocationUnavailable) || future.List.Version != 0 {
		t.Fatalf("future-dated cache = %#v, %v", future, err)
	}

	// After 24h grace expires, both Check (503) and CachedOnly fail closed.
	consumer.now = func() time.Time { return time.Now().Add(25 * time.Hour) }
	got, err = consumer.Check(allowLocalCtx)
	if !errors.Is(err, ErrRevocationUnavailable) || got.Stale || got.List.Version != 0 {
		t.Fatalf("expired unavailable Check = %#v, %v", got, err)
	}
	if expiredCached, err := consumer.CachedOnly(); !errors.Is(err, ErrRevocationUnavailable) || expiredCached.Stale || expiredCached.List.Version != 0 {
		t.Fatalf("expired CachedOnly = %#v, %v", expiredCached, err)
	}
	ts.Close()
}

func TestRevocationNotFoundAfterCacheKeepsRevocations(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	roots := PluginTrustRoots{Registries: map[string]RegistryTrustRoot{"reg-1": {PublicKey: pub}}}
	served := signedRevocationJSON(t, priv, "reg-1", 1, []string{"author-1"})
	gone := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gone {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(served)
	}))
	defer ts.Close()
	consumer, err := NewRevocationConsumer(ts.URL+"/revocations.json", filepath.Join(t.TempDir(), "revocations.json"), roots)
	if err != nil {
		t.Fatal(err)
	}
	allowLocalCtx := withAllowLocalRegistry(context.Background(), true)
	if _, err := consumer.Check(allowLocalCtx); err != nil {
		t.Fatal(err)
	}
	gone = true
	got, err := consumer.Check(allowLocalCtx)
	// Install treats only the bare sentinel as an optional endpoint.
	if err == errRevocationNotFound || !errors.Is(err, errRevocationNotFound) { //nolint:errorlint // identity is the contract
		t.Fatalf("404 with a cache err = %v, want a blocking wrapped not-found", err)
	}
	if len(got.List.RevokedKeyIDs) != 1 {
		t.Fatalf("404 with a cache dropped revocations: %#v", got)
	}
}
