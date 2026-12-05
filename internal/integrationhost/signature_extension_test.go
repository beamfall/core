package integrationhost

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/beamfall/core/internal/signatureagility"
)

func TestSignatureExtensionCannotReplaceArtifactPin(t *testing.T) {
	data := []byte("artifact")
	extension := &signatureagility.Container{Version: 1, Signatures: []signatureagility.Entry{{
		Algorithm: signatureagility.AlgorithmEd25519,
		KeyID:     "future-key",
		Signature: base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.SignatureSize)),
	}}}
	if err := verifyArtifactBytes(data, Pin{Kind: PinHash, Hash: hashBytes(data), SignatureExtension: extension}); err != nil {
		t.Fatalf("valid hash with extension: %v", err)
	}
	if err := verifyArtifactBytes(data, Pin{Kind: PinHash, Hash: hashBytes([]byte("other")), SignatureExtension: extension}); err == nil {
		t.Fatal("extension rescued invalid hash pin")
	}
	extension.Version = 2
	if err := verifyArtifactBytes(data, Pin{Kind: PinHash, Hash: hashBytes(data), SignatureExtension: extension}); err == nil {
		t.Fatal("malformed extension accepted")
	}
}

func hashBytes(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}
