package plugin

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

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
}
