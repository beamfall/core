package mediahttp

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/beamfall/core/internal/artwork"
)

func TestArtworkCacheLRUEvictionAndLimits(t *testing.T) {
	cache := newArtworkCache(10)
	if cache == nil {
		t.Fatal("newArtworkCache(10) = nil")
	}

	k1 := artworkCacheKey{kind: "media", id: "m1", slot: "poster", bucket: "w320", version: "v1"}
	k2 := artworkCacheKey{kind: "media", id: "m2", slot: "poster", bucket: "w320", version: "v1"}
	k3 := artworkCacheKey{kind: "media", id: "m3", slot: "poster", bucket: "w320", version: "v1"}

	cache.put(artworkCacheEntry{key: k1, data: []byte("12345"), contentType: "image/jpeg"})
	cache.put(artworkCacheEntry{key: k2, data: []byte("67890"), contentType: "image/jpeg"})
	if count, used := cache.stats(); count != 2 || used != 10 {
		t.Fatalf("stats = (%d, %d), want (2, 10)", count, used)
	}

	// Touch k1 so k2 becomes the least recently used entry.
	if _, ok := cache.get(k1); !ok {
		t.Fatal("get(k1) = miss, want hit")
	}
	cache.put(artworkCacheEntry{key: k3, data: []byte("abcde"), contentType: "image/jpeg"})
	if _, ok := cache.get(k2); ok {
		t.Fatal("get(k2) = hit, want evicted")
	}
	if _, ok := cache.get(k1); !ok {
		t.Fatal("get(k1) = miss after k3 insert, want retained")
	}
	if _, ok := cache.get(k3); !ok {
		t.Fatal("get(k3) = miss, want hit")
	}

	// Oversized entry (> maxArtworkCacheEntryBytes) is skipped.
	big := newArtworkCache(4 << 20)
	oversized := bytes.Repeat([]byte{'x'}, int(maxArtworkCacheEntryBytes)+1)
	big.put(artworkCacheEntry{key: k1, data: oversized, contentType: "image/jpeg"})
	if count, used := big.stats(); count != 0 || used != 0 {
		t.Fatalf("oversized stats = (%d, %d), want (0, 0)", count, used)
	}
}

func TestArtworkCacheServesMediaAndEntityFromMemoryAndSkipsEncrypted(t *testing.T) {
	handler, svc, scaler := newCountingArtworkHandler(t)
	writeTestPoster(t, svc, "media-alpha")
	version, ok := svc.ArtworkVersion("media-alpha", artwork.SlotPoster)
	if !ok {
		t.Fatal("ArtworkVersion = absent")
	}

	// First request populates cache.
	rec1 := httptest.NewRecorder()
	handler.Artwork(rec1, artworkRequest("media-alpha", "poster?bucket=w320&v="+version))
	if rec1.Code != http.StatusOK || rec1.Body.String() != "scaled jpeg bytes" {
		t.Fatalf("first media artwork = %d %q", rec1.Code, rec1.Body.String())
	}
	if count, _ := handler.artworkCache.stats(); count != 1 {
		t.Fatalf("cache count = %d, want 1", count)
	}

	// Remove the scaled derivative file on disk to prove the second request
	// is served from the in-memory LRU cache without touching the file.
	scaledPath := svc.PosterPath("media-alpha")
	_ = os.Remove(scaledPath[:len(scaledPath)-4] + ".w320.jpg")
	scalesBefore := scaler.scales.Load()

	rec2 := httptest.NewRecorder()
	handler.Artwork(rec2, artworkRequest("media-alpha", "poster?bucket=w320&v="+version))
	if rec2.Code != http.StatusOK || rec2.Body.String() != "scaled jpeg bytes" {
		t.Fatalf("cached media artwork = %d %q", rec2.Code, rec2.Body.String())
	}
	if got := rec2.Header().Get("Content-Type"); got != "image/jpeg" {
		t.Fatalf("Content-Type = %q, want image/jpeg", got)
	}
	if got := rec2.Header().Get("Cache-Control"); got != "private, max-age=31536000, immutable" {
		t.Fatalf("Cache-Control = %q, want immutable", got)
	}
	if scaler.scales.Load() != scalesBefore {
		t.Fatalf("scaler ran on cache hit: got %d want %d", scaler.scales.Load(), scalesBefore)
	}

	// Compat-bound request hitting the same cache entry keeps revalidating headers and omits Last-Modified.
	boundReq := boundArtworkRequest("media-alpha", "poster", version, "7", "session:session-default")
	boundReq.URL.RawQuery = "bucket=w320&v=" + version
	boundRec := httptest.NewRecorder()
	handler.Artwork(boundRec, boundReq)
	if boundRec.Code != http.StatusOK || boundRec.Header().Get("Cache-Control") != "private, no-cache" {
		t.Fatalf("bound cache hit = %d %q", boundRec.Code, boundRec.Header().Get("Cache-Control"))
	}
	if lm := boundRec.Header().Get("Last-Modified"); lm != "" {
		t.Fatalf("bound cache hit Last-Modified = %q, want empty", lm)
	}

	// Entity artwork also populates and serves from cache.
	upsertTestEntity(t, handler, "library-local", "entity-maker")
	writeTestEntityPoster(t, svc, "entity-maker")
	eVersion, ok := svc.EntityArtworkVersion("entity-maker", artwork.SlotPoster)
	if !ok {
		t.Fatal("EntityArtworkVersion = absent")
	}
	eRec1 := httptest.NewRecorder()
	handler.EntityArtwork(eRec1, entityArtworkRequest("entity-maker", "poster?bucket=w320&v="+eVersion))
	if eRec1.Code != http.StatusOK {
		t.Fatalf("first entity artwork = %d", eRec1.Code)
	}
	if count, _ := handler.artworkCache.stats(); count != 2 {
		t.Fatalf("cache count after entity = %d, want 2", count)
	}
	eRec2 := httptest.NewRecorder()
	handler.EntityArtwork(eRec2, entityArtworkRequest("entity-maker", "poster?bucket=w320&v="+eVersion))
	if eRec2.Code != http.StatusOK || eRec2.Body.String() != "scaled jpeg bytes" {
		t.Fatalf("cached entity artwork = %d %q", eRec2.Code, eRec2.Body.String())
	}

	// Encrypted libraries never read or write the cache.
	if err := handler.store.SetLibraryBacking(context.Background(), "library-local", false, true); err != nil {
		t.Fatalf("SetLibraryBacking: %v", err)
	}
	handler.SetEncryptedBytes(&fakeEncryptedByteDecryptor{body: []byte("decrypted artwork")})
	encRec := httptest.NewRecorder()
	handler.Artwork(encRec, artworkRequest("media-alpha", "poster?bucket=w320&v="+version))
	if encRec.Code != http.StatusOK || encRec.Body.String() != "decrypted artwork" {
		t.Fatalf("encrypted artwork = %d %q, want decrypted bytes (not cached plaintext)", encRec.Code, encRec.Body.String())
	}
	if count, _ := handler.artworkCache.stats(); count != 2 {
		t.Fatalf("cache count after encrypted = %d, want 2", count)
	}
}

func TestArtworkCacheHitRespectsModTimeAndVersionChange(t *testing.T) {
	handler, svc := newArtworkTestHandler(t)
	writeTestPoster(t, svc, "media-alpha")
	v1, _ := svc.ArtworkVersion("media-alpha", artwork.SlotPoster)

	rec1 := httptest.NewRecorder()
	handler.Artwork(rec1, artworkRequest("media-alpha", "poster?v="+v1))
	if rec1.Code != http.StatusOK || rec1.Body.String() != "jpeg bytes" {
		t.Fatalf("v1 = %d %q", rec1.Code, rec1.Body.String())
	}

	// Replace poster with new bytes; version changes so old cache entry is bypassed.
	if err := os.WriteFile(svc.PosterPath("media-alpha"), []byte("new jpeg bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	v2, _ := svc.ArtworkVersion("media-alpha", artwork.SlotPoster)
	if v2 == v1 {
		t.Fatalf("expected new version after write, still %q", v2)
	}
	rec2 := httptest.NewRecorder()
	handler.Artwork(rec2, artworkRequest("media-alpha", "poster?v="+v2))
	if rec2.Code != http.StatusOK || rec2.Body.String() != "new jpeg bytes" {
		t.Fatalf("v2 = %d %q, want new bytes", rec2.Code, rec2.Body.String())
	}
	_ = time.Second
}
