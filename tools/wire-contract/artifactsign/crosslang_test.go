package artifactsign

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

// rfc8032Test1Seed is the published RFC 8032 section 7.1 TEST 1 secret key.
// It is public test data, not a release key: it lets the Swift and Kotlin
// consumer verifiers check a byte-identical envelope without any secret.
const rfc8032Test1Seed = "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"

const crossLanguageEnvelope = "testdata/crosslang/offline-pack-wrap-vectors.rfc8032-test1.sig.json"

func rfc8032Test1Key(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	seed, err := hex.DecodeString(rfc8032Test1Seed)
	if err != nil {
		t.Fatal(err)
	}
	return ed25519.NewKeyFromSeed(seed)
}

// TestCrossLanguageEnvelopeFixture pins the consumer fixture: an envelope
// over the real W-series corpus under the RFC 8032 TEST 1 key. Consumers
// vendor it to prove their verifier agrees with this one. Regenerate with
// UPDATE_CROSSLANG=1 when the corpus pin moves.
func TestCrossLanguageEnvelopeFixture(t *testing.T) {
	artifactPath := filepath.Join("..", "..", "..", "internal", "conformance", "testdata", "offlinepack-wrap", "v1.0.0", "vectors.json")
	artifact, err := os.ReadFile(artifactPath) //nolint:gosec // fixed repository path.
	if err != nil {
		t.Fatal(err)
	}
	private := rfc8032Test1Key(t)
	key := SigningKeyFor(private)
	if key.PublicKey != "11qYAYKxCrfVS/7TyWQHOg7hcvPapiMlrwIaaPcHURo=" {
		t.Fatalf("RFC 8032 TEST 1 public key = %s", key.PublicKey)
	}
	row := pinnedRow(artifact, &key)
	envelope, err := Sign(row, artifact, private)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("UPDATE_CROSSLANG") == "1" {
		if err := os.MkdirAll(filepath.Dir(crossLanguageEnvelope), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(crossLanguageEnvelope, envelope, 0o644); err != nil { //nolint:gosec // public test fixture.
			t.Fatal(err)
		}
	}
	golden, err := os.ReadFile(crossLanguageEnvelope)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(golden, envelope) {
		t.Fatalf("%s is stale; rerun with UPDATE_CROSSLANG=1", crossLanguageEnvelope)
	}
	if err := VerifyPublication(row, artifact, golden, &key); err != nil {
		t.Fatal(err)
	}
}
