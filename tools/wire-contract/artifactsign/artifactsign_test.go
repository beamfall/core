package artifactsign

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

// Keys are generated per run; no private key material is committed.
func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return private
}

func pinnedRow(artifact []byte, key *SigningKey) Boundary {
	sum := sha256.Sum256(artifact)
	return Boundary{
		Boundary:              "offline-pack-wrap-vectors",
		Producer:              "beamfall",
		Artifact:              "internal/conformance/testdata/offlinepack-wrap/v1.0.0/vectors.json",
		ArtifactSHA256:        hex.EncodeToString(sum[:]),
		Version:               "1.0.0",
		ActiveArtifactVersion: "1.0.0",
		ReleaseSigning:        key,
	}
}

func signed(t *testing.T, artifact []byte, private ed25519.PrivateKey) (Boundary, []byte) {
	t.Helper()
	key := SigningKeyFor(private)
	row := pinnedRow(artifact, &key)
	envelope, err := Sign(row, artifact, private)
	if err != nil {
		t.Fatal(err)
	}
	return row, envelope
}

func TestVerifyPublicationAcceptsSignedPinnedArtifact(t *testing.T) {
	private := newKey(t)
	artifact := []byte(`{"vectors":["W01"]}` + "\n")
	row, envelope := signed(t, artifact, private)
	trusted := SigningKeyFor(private)
	if err := VerifyPublication(row, artifact, envelope, &trusted); err != nil {
		t.Fatalf("signed artifact rejected: %v", err)
	}
	if status, err := CheckBoundary(row, artifact, envelope); err != nil || status != StatusVerified {
		t.Fatalf("CheckBoundary = %q, %v", status, err)
	}
}

// The residual this ticket closes: corpus and registry pin replaced together.
func TestVerifyPublicationRejectsCorpusAndPinReplacedTogether(t *testing.T) {
	private := newKey(t)
	original := []byte(`{"vectors":["W01"]}` + "\n")
	row, envelope := signed(t, original, private)
	forged := []byte(`{"vectors":["W01-forged"]}` + "\n")
	forgedRow := pinnedRow(forged, row.ReleaseSigning)

	// The pin matches the forged corpus, but the old envelope does not.
	if err := VerifyPublication(forgedRow, forged, envelope, nil); err == nil {
		t.Fatal("forged corpus + pin verified with the original envelope")
	}
	// Rewriting the envelope's digest without the key breaks the signature.
	var env Envelope
	if err := json.Unmarshal(envelope, &env); err != nil {
		t.Fatal(err)
	}
	env.ArtifactSHA256 = forgedRow.ArtifactSHA256
	rewritten, _ := json.Marshal(env)
	err := VerifyPublication(forgedRow, forged, rewritten, nil)
	if err == nil || !strings.Contains(err.Error(), "does not verify") {
		t.Fatalf("rewritten envelope: err = %v, want signature failure", err)
	}
	if _, err := CheckBoundary(forgedRow, forged, rewritten); err == nil {
		t.Fatal("gate policy accepted a rewritten envelope")
	}
}

// An attacker who also swaps the registry key and re-signs passes the
// in-tree check but not a consumer that pinned the producer key.
func TestVerifyPublicationRejectsSwappedRegistryKeyAgainstPinnedKey(t *testing.T) {
	producer := newKey(t)
	attacker := newKey(t)
	forged := []byte(`{"vectors":["forged"]}` + "\n")
	row, envelope := signed(t, forged, attacker)
	if err := VerifyPublication(row, forged, envelope, nil); err != nil {
		t.Fatalf("self-consistent forgery should pass the in-tree check: %v", err)
	}
	trusted := SigningKeyFor(producer)
	if err := VerifyPublication(row, forged, envelope, &trusted); err == nil {
		t.Fatal("swapped registry key passed a consumer's pinned key")
	}
}

func TestVerifyPublicationRejectsEnvelopeFromAnotherKey(t *testing.T) {
	artifact := []byte("corpus\n")
	recorded := SigningKeyFor(newKey(t))
	row := pinnedRow(artifact, nil)
	envelope, err := Sign(row, artifact, newKey(t))
	if err != nil {
		t.Fatal(err)
	}
	row.ReleaseSigning = &recorded
	if err := VerifyPublication(row, artifact, envelope, nil); err == nil {
		t.Fatal("envelope signed by an unrecorded key verified")
	}
}

func TestCheckBoundaryGatePolicy(t *testing.T) {
	private := newKey(t)
	artifact := []byte("corpus\n")
	key := SigningKeyFor(private)
	signedRow, envelope := signed(t, artifact, private)

	// Before first publication: no key, no envelope -> skipped, key-free.
	if status, err := CheckBoundary(pinnedRow(artifact, nil), artifact, nil); err != nil || status != StatusUnsigned {
		t.Fatalf("unsigned boundary: %q, %v", status, err)
	}
	// After publication the envelope is required (fail closed on deletion).
	if _, err := CheckBoundary(pinnedRow(artifact, &key), artifact, nil); err == nil ||
		!strings.Contains(err.Error(), "required") {
		t.Fatalf("missing envelope after publication: err = %v", err)
	}
	// An envelope the registry has no key for cannot be silently ignored.
	if _, err := CheckBoundary(pinnedRow(artifact, nil), artifact, envelope); err == nil {
		t.Fatal("envelope without a recorded key passed")
	}
	// A corpus regenerated after publication stays red until re-signed.
	changed := []byte("corpus v2\n")
	if _, err := CheckBoundary(pinnedRow(changed, &key), changed, envelope); err == nil {
		t.Fatal("re-pinned corpus passed with the previous envelope")
	}
	if _, err := CheckBoundary(signedRow, artifact, envelope); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyPublicationRejectsEnvelopeFieldTampering(t *testing.T) {
	private := newKey(t)
	artifact := []byte("corpus\n")
	row, envelope := signed(t, artifact, private)
	for name, mutate := range map[string]func(*Envelope){
		"schema":    func(e *Envelope) { e.Schema = "other/v1" },
		"boundary":  func(e *Envelope) { e.Boundary = "client-core-wire" },
		"artifact":  func(e *Envelope) { e.Artifact = "other.json" },
		"version":   func(e *Envelope) { e.Version = "0.9.0" },
		"algorithm": func(e *Envelope) { e.Algorithm = "rsa" },
		"keyId":     func(e *Envelope) { e.KeyID = "ed25519:0000000000000000" },
		"signature": func(e *Envelope) { e.Signature = "AAAA" },
	} {
		var env Envelope
		if err := json.Unmarshal(envelope, &env); err != nil {
			t.Fatal(err)
		}
		mutate(&env)
		tampered, _ := json.Marshal(env)
		if err := VerifyPublication(row, artifact, tampered, nil); err == nil {
			t.Errorf("%s tamper verified", name)
		}
	}
	extra := strings.Replace(string(envelope), "{", `{"note":"x",`, 1)
	if err := VerifyPublication(row, artifact, []byte(extra), nil); err == nil {
		t.Error("envelope with an unknown field verified")
	}
}

func TestSigningKeyRecordRejectsMismatchedKeyID(t *testing.T) {
	key := SigningKeyFor(newKey(t))
	key.KeyID = "ed25519:ffffffffffffffff"
	if _, err := key.Decode(); err == nil {
		t.Fatal("key id not derived from the public key was accepted")
	}
}

func TestSignRefusesUnpinnedBytesAndWrongKey(t *testing.T) {
	artifact := []byte("corpus\n")
	recorded := SigningKeyFor(newKey(t))
	if _, err := Sign(pinnedRow(artifact, &recorded), artifact, newKey(t)); err == nil {
		t.Fatal("signed with a key other than the recorded one")
	}
	if _, err := Sign(pinnedRow(artifact, nil), []byte("other\n"), newKey(t)); err == nil {
		t.Fatal("signed bytes that do not match the registry pin")
	}
	multi := pinnedRow(artifact, nil)
	multi.Artifact = "a.json + b.json"
	if _, err := Sign(multi, artifact, newKey(t)); err == nil {
		t.Fatal("signed a multi-file artifact")
	}
}

func TestLoadPrivateKeySources(t *testing.T) {
	private := newKey(t)
	seed := base64.StdEncoding.EncodeToString(private.Seed())
	ctx := context.Background()
	var gotService, gotAccount string
	keychain := func(_ context.Context, service, account string) ([]byte, error) {
		gotService, gotAccount = service, account
		return []byte(seed + "\n"), nil
	}
	fromKeychain, err := LoadPrivateKey(ctx, "keychain:svc:acct", keychain, nil)
	if err != nil || !fromKeychain.Equal(private) || gotService != "svc" || gotAccount != "acct" {
		t.Fatalf("keychain source: %v (service %q account %q)", err, gotService, gotAccount)
	}
	getenv := func(name string) string {
		if name == "RELEASE_SEED" {
			return seed
		}
		return ""
	}
	fromEnv, err := LoadPrivateKey(ctx, "env:RELEASE_SEED", keychain, getenv)
	if err != nil || !fromEnv.Equal(private) {
		t.Fatalf("env source: %v", err)
	}
	for _, bad := range []string{"", "file:/tmp/key", "keychain:svc", "env:", "env:MISSING"} {
		if _, err := LoadPrivateKey(ctx, bad, keychain, getenv); err == nil {
			t.Errorf("key source %q accepted", bad)
		}
	}
}
