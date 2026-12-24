package pluginserver

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An artifact replaced by one of the same size and mtime must not be served
// under the digest verified for the bytes it replaced.
func TestServerRejectsArtifactReplacedWithSameSizeAndMtime(t *testing.T) {
	const ref = "community-comics-1.0.0.bfp"
	original := []byte("verified plugin artifact bytes")
	tampered := bytes.Repeat([]byte("x"), len(original))
	digest := sha256.Sum256(original)

	for name, replace := range map[string]func(t *testing.T, path string){
		"in place": func(t *testing.T, path string) {
			if err := os.WriteFile(path, tampered, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"by rename": func(t *testing.T, path string) {
			if err := os.WriteFile(path+".new", tampered, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path+".new", path); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			catalogPath := filepath.Join(dir, "catalog-index.v2.json")
			catalog := buildSignedCatalog(t, priv, "comm-1", 1, "community-comics", ref, hex.EncodeToString(digest[:]))
			if err := os.WriteFile(catalogPath, catalog, 0o600); err != nil {
				t.Fatal(err)
			}
			artifacts := filepath.Join(dir, "artifacts")
			if err := os.Mkdir(artifacts, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(artifacts, ref)
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatal(err)
			}
			mtime := time.Now().Add(-time.Hour)
			if err := os.Chtimes(path, mtime, mtime); err != nil {
				t.Fatal(err)
			}
			srv, err := NewServer(ServerConfig{
				CatalogPath: catalogPath, ArtifactsDir: artifacts, AllowThirdParty: true,
				TrustedKeys: map[string]ed25519.PublicKey{"comm-1": pub},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = srv.Close() }()
			get := func() *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/artifacts/"+ref, nil))
				return rec
			}

			if rec := get(); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), original) {
				t.Fatalf("GET original = %d %q", rec.Code, rec.Body)
			}
			replace(t, path)
			if err := os.Chtimes(path, mtime, mtime); err != nil {
				t.Fatal(err)
			}
			if rec := get(); rec.Code != http.StatusInternalServerError || rec.Header().Get("Cache-Control") != "" {
				t.Fatalf("GET replaced = %d, Cache-Control %q; want 500 and no caching", rec.Code, rec.Header().Get("Cache-Control"))
			}
		})
	}
}

// A settled, untouched file is served without hashing it again; any change to
// it, even one that restores the size and mtime, needs a new check.
func TestVerifiedArtifactDigestCoversOnlyTheHashedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "artifact.bfp")
	if err := os.WriteFile(path, []byte("artifact"), 0o600); err != nil {
		t.Fatal(err)
	}
	stat := func() os.FileInfo {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	info := stat()
	changed, ok := fileChangeTime(info)
	if !ok {
		t.Skip("no change time on this platform: every request is verified")
	}
	settled := verifiedArtifactDigest{info: info, checkedAt: changed.Add(changeTimeSettle + time.Second)}
	if !settled.covers(stat()) {
		t.Fatal("untouched file needs a new check")
	}
	recent := verifiedArtifactDigest{info: info, checkedAt: changed.Add(changeTimeSettle / 2)}
	if recent.covers(stat()) {
		t.Fatal("trusted a digest taken within the settle time of the last change")
	}

	// Another file under the same name keeps the size and mtime.
	if err := os.WriteFile(path+".new", []byte("replaced"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if now := stat(); settled.covers(now) || now.Size() != info.Size() || !now.ModTime().Equal(info.ModTime()) {
		t.Fatal("trusted the digest of the replaced file")
	}
}
