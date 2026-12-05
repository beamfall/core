package release

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/signatureagility"
)

func TestSignatureExtensionCannotReplaceLegacySignature(t *testing.T) {
	seed := make([]byte, ed25519.SeedSize)
	private := ed25519.NewKeyFromSeed(seed)
	manifest := Manifest{Version: "1.0.0", Channel: "stable", Artifacts: []Artifact{}}
	legacySigningBytes, err := manifest.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	legacyJSON, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(legacyJSON), "signatureExtension") {
		t.Fatal("absent extension changed the legacy wire encoding")
	}
	var decodedLegacy Manifest
	if err := json.Unmarshal(legacyJSON, &decodedLegacy); err != nil {
		t.Fatalf("legacy manifest no longer decodes: %v", err)
	}
	if err := json.Unmarshal([]byte(`{"version":"1.0.0","channel":"stable","artifacts":[],"signatureExtension":null}`), &decodedLegacy); err == nil {
		t.Fatal("explicit null signature extension accepted")
	}
	if err := json.Unmarshal([]byte(`{"version":"1.0.0","channel":"stable","artifacts":[],"signatureExtension":{"version":1,"signatures":[{"algorithm":"Ed25519","key_id":"a","signature":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}]},"signatureExtension":{"version":1,"signatures":[{"algorithm":"Ed25519","key_id":"b","signature":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}]}}`), &decodedLegacy); err == nil {
		t.Fatal("duplicate signature extension accepted")
	}
	signature, err := Sign(seed, manifest)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Signature = signature
	manifest.SignatureExtension = &signatureagility.Container{Version: 1, Signatures: []signatureagility.Entry{{
		Algorithm: signatureagility.AlgorithmEd25519,
		KeyID:     "future-key",
		Signature: base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
	}}}
	withExtensionSigningBytes, err := manifest.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(legacySigningBytes, withExtensionSigningBytes) {
		t.Fatal("extension changed the legacy Ed25519 signing payload")
	}
	if err := Verify(private.Public().(ed25519.PublicKey), manifest); err != nil {
		t.Fatalf("valid legacy signature with extension: %v", err)
	}
	manifest.Signature = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	if err := Verify(private.Public().(ed25519.PublicKey), manifest); err == nil {
		t.Fatal("extension rescued invalid legacy signature")
	}
	manifest.SignatureExtension.Version = 2
	if err := Verify(private.Public().(ed25519.PublicKey), manifest); err == nil {
		t.Fatal("malformed extension accepted")
	}
}
