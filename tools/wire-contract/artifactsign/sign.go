package artifactsign

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

// SigningKeyFor returns the registry record for a private key's public half.
func SigningKeyFor(private ed25519.PrivateKey) SigningKey {
	public, _ := private.Public().(ed25519.PublicKey)
	return SigningKey{
		Algorithm: AlgorithmEd25519,
		KeyID:     KeyID(public),
		PublicKey: base64.StdEncoding.EncodeToString(public),
	}
}

// Sign produces the detached envelope for the artifact a registry row pins.
// It refuses bytes that do not match the pin, and, when the row already
// records a key, a private key that is not that key's pair.
func Sign(row Boundary, artifact []byte, private ed25519.PrivateKey) ([]byte, error) {
	if len(private) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("private key is %d bytes, want %d", len(private), ed25519.PrivateKeySize)
	}
	digest, err := pinnedDigest(row, artifact)
	if err != nil {
		return nil, err
	}
	key := SigningKeyFor(private)
	if row.ReleaseSigning != nil && *row.ReleaseSigning != key {
		return nil, fmt.Errorf("%s: private key %s is not the recorded release key %s", row.Boundary, key.KeyID, row.ReleaseSigning.KeyID)
	}
	statement := Statement(row.Boundary, row.Artifact, row.ActiveArtifactVersion, digest)
	env := Envelope{
		Schema:         EnvelopeSchema,
		Boundary:       row.Boundary,
		Artifact:       row.Artifact,
		Version:        row.ActiveArtifactVersion,
		ArtifactSHA256: row.ArtifactSHA256,
		Algorithm:      AlgorithmEd25519,
		KeyID:          key.KeyID,
		Signature:      base64.StdEncoding.EncodeToString(ed25519.Sign(private, statement)),
	}
	encoded, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}
