package plugin

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/beamfall/core/internal/signatureagility"
)

func pairedKey(t *testing.T) *mldsa.PrivateKey {
	t.Helper()
	key, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func companion(t *testing.T, id string, data []byte, key *mldsa.PrivateKey) signatureagility.Entry {
	t.Helper()
	e, err := signatureagility.SignMLDSA65(signatureagility.DomainPluginArtifact, id, data, key)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestPairedArtifact(t *testing.T) {
	keys, vectors := loadTrustContract(t)
	roots := contractTrustRoots(t, keys)
	valid := findTrustVector(t, vectors, "valid")
	artifact := decodeTrustArtifact(t, valid)
	var doc countersignedArtifact
	if err := decodeTrustEnvelope(valid.Envelope, &doc); err != nil {
		t.Fatal(err)
	}
	author, registry := pairedKey(t), pairedKey(t)
	aid, rid := "author:"+doc.AuthorSigned.Manifest.AuthorKeyID, "registry:"+doc.RegistryKeyID
	roots.MLDSA65 = map[string]*mldsa.PublicKey{aid: author.PublicKey(), rid: registry.PublicKey()}
	manifest, err := canonicalManifest(doc.AuthorSigned.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := canonicalAuthorSigned(doc.AuthorSigned)
	if err != nil {
		t.Fatal(err)
	}
	a, r := companion(t, aid, manifest, author), companion(t, rid, signed, registry)
	check := func(want PluginTrustState, entries ...signatureagility.Entry) {
		t.Helper()
		doc.SignatureExtension = &signatureagility.Container{Version: 1, Signatures: entries}
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if got := AssessPluginTrust(artifact, raw, roots, nil); got != trustAssessment(want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	check(PluginTrusted, a, r)
	t.Run("unpaired author alias", func(t *testing.T) {
		legacy := cloneTrustRoots(roots)
		delete(legacy.MLDSA65, aid)
		legacy.MLDSA65["author:paired"] = author.PublicKey()
		pub, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		legacy.Authors["paired"] = pub
		rawDoc := doc
		rawDoc.SignatureExtension = &signatureagility.Container{Version: 1, Signatures: []signatureagility.Entry{r}}
		raw, err := json.Marshal(rawDoc)
		if err != nil {
			t.Fatal(err)
		}
		if got := AssessPluginTrust(artifact, raw, legacy, nil); got != trustAssessment(PluginTrusted) {
			t.Fatalf("unrelated legacy author rejected: %v", got)
		}
		legacy.Authors["paired"] = legacy.Authors[doc.AuthorSigned.Manifest.AuthorKeyID]
		if got := AssessPluginTrust(artifact, raw, legacy, nil); got != trustAssessment(PluginTampered) {
			t.Fatalf("unpaired alias accepted: %v", got)
		}
	})
	check(PluginTampered, a)
	check(PluginTampered, r)
	check(PluginTampered, a, companion(t, rid, signed, author))
	roots.Registries["alias"] = roots.Registries[doc.RegistryKeyID]
	doc.RegistryKeyID = "alias"
	check(PluginTampered, a)
}

func TestPairedRegistry(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := pairedKey(t)
	encode := base64.RawURLEncoding.EncodeToString
	config := fmt.Sprintf(`{"registries":{"test":{"publicKey":"%s","checksVersions":["v1"]}},"mlDsa65":{"registry:test":"%s"}}`, encode(pub), encode(key.PublicKey().Bytes()))
	roots, err := ParseTrustRootsJSON([]byte(config))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{config[:len(config)-1] + `,"MLDSA65":null}`, `{"mlDsa65":{"registry:orphan":"AA"}}`, `{"mlDsa65":null}`} {
		if _, err := ParseTrustRootsJSON([]byte(bad)); err == nil {
			t.Fatal("invalid companion config accepted")
		}
	}
	manager := AddonManager{roots: roots}
	roots, _, err = manager.rootsForRegistry(DefaultRegistryConfig(roots).Registries[0])
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "cache")
	catalog := NewCatalogConsumer(path, roots)
	rev, err := NewRevocationConsumer(RevocationsURL, path, roots)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kind string
		raw  []byte
		read func() error
	}{
		{"catalog", signedCatalog(t, priv, 7, "filmtv"), func() error { _, err := catalog.CachedOnly(); return err }},
		{"revocations", signedRevocationJSON(t, priv, "test", 1, []string{"old"}), func() error { _, err := rev.CachedOnly(); return err }},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			check := func(data []byte, ok bool) {
				t.Helper()
				if err := os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
				if err := tc.read(); (err == nil) != ok {
					t.Fatalf("want success %t, got %v", ok, err)
				}
			}
			wrap := func(id string) []byte {
				ext := signatureagility.Container{Version: 1, Signatures: []signatureagility.Entry{companion(t, id, tc.raw, key)}}
				b, err := ext.MarshalCanonical()
				if err != nil {
					t.Fatal(err)
				}
				return fmt.Appendf(nil, `{"signed_document":%s,"signature_extension":%s}`, tc.raw, b)
			}
			check(wrap(tc.kind+":test"), true)
			check(tc.raw, false)
			aliasRoots := cloneTrustRoots(roots)
			aliasRoots.Registries["paired"] = aliasRoots.Registries["test"]
			aliasRoots.MLDSA65 = map[string]*mldsa.PublicKey{"registry:paired": key.PublicKey()}
			if _, err := aliasRoots.RegistryDocument(tc.kind, tc.raw); err == nil {
				t.Error("unpaired registry alias accepted")
			}
			check(wrap("registry:test"), false)
		})
	}
}

func TestPairedRegistryMigrationKeepsRollbackFloor(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := pairedKey(t)
	legacy := PluginTrustRoots{Registries: map[string]RegistryTrustRoot{"test": {PublicKey: pub}}}
	roots := legacy
	roots.MLDSA65 = map[string]*mldsa.PublicKey{"registry:test": key.PublicKey()}
	wrap := func(name string, raw []byte) []byte {
		ext := signatureagility.Container{Version: 1, Signatures: []signatureagility.Entry{companion(t, name+":test", raw, key)}}
		b, err := ext.MarshalCanonical()
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Appendf(nil, `{"signed_document":%s,"signature_extension":%s}`, raw, b)
	}
	t.Run("catalog", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "catalog")
		raw := signedCatalog(t, priv, 8, "music")
		old := NewCatalogConsumer(path, legacy)
		old.client = catalogClient(t, raw, nil)
		if got, err := old.CheckAll(t.Context()); err != nil || len(got.Entries) != 1 {
			t.Fatalf("seed: %v %v", got, err)
		}
		c := NewCatalogConsumer(path, roots)
		c.client = catalogClient(t, wrap("catalog", signedCatalog(t, priv, 7, "filmtv")), nil)
		if got, err := c.CheckAll(t.Context()); !errors.Is(err, ErrCatalogRollback) || len(got.Entries) != 0 || got.Stale {
			t.Fatalf("rollback: %v %v", got, err)
		}
		b, err := os.ReadFile(path) // #nosec G304 -- fixed filename under t.TempDir().
		if err != nil || !bytes.Equal(b, raw) {
			t.Fatalf("legacy cache changed: %v", err)
		}
		c.client = catalogClient(t, wrap("catalog", raw), nil)
		if got, err := c.CheckAll(t.Context()); err != nil || len(got.Entries) != 1 {
			t.Fatalf("upgrade: %v %v", got, err)
		}
		if _, err := c.CachedOnly(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("revocations", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "revocations")
		raw := signedRevocationJSON(t, priv, "test", 8, []string{"revoked"})
		c, err := NewRevocationConsumer(CatalogURL, path, legacy)
		if err != nil {
			t.Fatal(err)
		}
		c.client = catalogClient(t, raw, nil)
		if got, err := c.Check(t.Context()); err != nil || got.List.Version != 8 {
			t.Fatalf("seed: %v %v", got, err)
		}
		c.roots = roots
		c.client = catalogClient(t, wrap("revocations", signedRevocationJSON(t, priv, "test", 7, nil)), nil)
		if got, err := c.Check(t.Context()); !errors.Is(err, ErrRevocationRollback) || got.List.Version != 0 || got.Stale {
			t.Fatalf("rollback: %v %v", got, err)
		}
		b, err := os.ReadFile(path) // #nosec G304 -- fixed filename under t.TempDir().
		if err != nil || !bytes.Equal(b, raw) {
			t.Fatalf("legacy cache changed: %v", err)
		}
		c.client = catalogClient(t, wrap("revocations", raw), nil)
		if got, err := c.Check(t.Context()); err != nil || got.List.Version != 8 {
			t.Fatalf("upgrade: %v %v", got, err)
		}
		if _, err := c.CachedOnly(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("implicit 404 with legacy cache", func(t *testing.T) {
		m := NewAddonManager(t.TempDir(), nil, roots)
		cfg := DefaultRegistryConfig(roots)
		cfg.Registries[0].RevocationsURL = ""
		if _, err := m.SaveConfig(cfg); err != nil {
			t.Fatal(err)
		}
		path := m.cachePath(cfg.Registries[0].ID, "revocations")
		c, err := NewRevocationConsumer(CatalogURL, path, legacy)
		if err != nil {
			t.Fatal(err)
		}
		c.client = catalogClient(t, signedRevocationJSON(t, priv, "test", 8, []string{"revoked"}), nil)
		if got, err := c.Check(t.Context()); err != nil || got.List.Version != 8 {
			t.Fatalf("seed: %v %v", got, err)
		}
		catalog := wrap("catalog", signedCatalog(t, priv, 8, "music"))
		fetched, downloaded := false, false
		m.SetHTTPClient(&http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case CatalogURL:
				return catalogResponse(catalog), nil
			case RevocationsURL:
				fetched = true
			default:
				downloaded = true
			}
			resp := catalogResponse(nil)
			resp.StatusCode = http.StatusNotFound
			return resp, nil
		})})
		_, err = m.InstallFromCatalog(t.Context(), cfg.Registries[0].ID, "music", "")
		if !fetched || !errors.Is(err, ErrRevocationCorrupt) || !errors.Is(err, ErrRevocationUnavailable) {
			t.Fatalf("404 with legacy cache: %v, fetched=%t", err, fetched)
		}
		if downloaded {
			t.Fatal("download attempted without current revocations")
		}
	})
	for _, kind := range []string{"catalog", "revocations"} {
		t.Run(kind+" reversed responses", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), kind)
			raw := signedRevocationJSON(t, priv, "test", 8, nil)
			newer := signedRevocationJSON(t, priv, "test", 9, []string{"revoked"})
			rollback := ErrRevocationRollback
			if kind == "catalog" {
				raw = signedCatalog(t, priv, 8, "music")
				newer = signedCatalog(t, priv, 9, "filmtv")
				rollback = ErrCatalogRollback
			}
			check := func(r PluginTrustRoots, client *http.Client) error {
				if kind == "catalog" {
					c := NewCatalogConsumer(path, r)
					c.client = client
					_, err := c.CheckAll(t.Context())
					return err
				}
				c, err := NewRevocationConsumer(CatalogURL, path, r)
				if err != nil {
					return err
				}
				c.client = client
				_, err = c.Check(t.Context())
				return err
			}
			if err := check(legacy, catalogClient(t, raw, nil)); err != nil {
				t.Fatal(err)
			}
			slow, fast := wrap(kind, raw), wrap(kind, newer)
			started, release := make(chan struct{}), make(chan struct{})
			delayed := &http.Client{Transport: catalogRoundTripper(func(*http.Request) (*http.Response, error) {
				close(started)
				select {
				case <-release:
					return catalogResponse(slow), nil
				case <-time.After(10 * time.Second):
					return nil, errors.New("timed out waiting for newer refresh")
				}
			})}
			result := make(chan error, 1)
			go func() { result <- check(roots, delayed) }()
			select {
			case <-started:
			case err := <-result:
				t.Fatalf("fetch not reached: %v", err)
			}
			fastErr := check(roots, catalogClient(t, fast, nil))
			close(release)
			slowErr := <-result
			if fastErr != nil || !errors.Is(slowErr, rollback) {
				t.Fatalf("newer: %v, delayed: %v", fastErr, slowErr)
			}
			b, err := os.ReadFile(path) // #nosec G304 -- fixed filename under t.TempDir().
			if err != nil || !bytes.Equal(b, fast) {
				t.Fatalf("newer cache replaced: %v", err)
			}
		})
	}
}
