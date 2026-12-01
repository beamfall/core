package artifactsign

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// Decode decodes and checks a recorded signing key: the algorithm must be
// Ed25519 and the key id must be the one derived from the key bytes.
func (k SigningKey) Decode() (ed25519.PublicKey, error) {
	if k.Algorithm != AlgorithmEd25519 {
		return nil, fmt.Errorf("signing key algorithm %q, want %q", k.Algorithm, AlgorithmEd25519)
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(k.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("signing key public key: %w", err)
	}
	if len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("signing key public key is %d bytes, want %d", len(raw), ed25519.PublicKeySize)
	}
	if got := KeyID(raw); got != k.KeyID {
		return nil, fmt.Errorf("signing key id %q does not match its public key (%s)", k.KeyID, got)
	}
	return ed25519.PublicKey(raw), nil
}

// pinnedDigest checks the row is signable and the artifact matches its pin.
func pinnedDigest(row Boundary, artifact []byte) ([32]byte, error) {
	if !row.singleFile() {
		return [32]byte{}, fmt.Errorf("%s: release signing needs a single-file artifact, got %q", row.Boundary, row.Artifact)
	}
	if row.ActiveArtifactVersion == "" {
		return [32]byte{}, fmt.Errorf("%s: activeArtifactVersion is empty", row.Boundary)
	}
	sum := sha256.Sum256(artifact)
	if got := hex.EncodeToString(sum[:]); got != row.ArtifactSHA256 {
		return [32]byte{}, fmt.Errorf("%s: artifact sha256 %s does not match registry pin %q", row.Boundary, got, row.ArtifactSHA256)
	}
	return sum, nil
}

// resolveKey picks the verification key. A consumer that pinned the
// producer key out of band passes it as trusted, and the registry row must
// then carry that same key: a registry that swapped keys is rejected even if
// the swapped key signed the artifact.
func resolveKey(row Boundary, trusted *SigningKey) (SigningKey, ed25519.PublicKey, error) {
	if row.ReleaseSigning == nil {
		return SigningKey{}, nil, fmt.Errorf("%s: registry row records no releaseSigning key", row.Boundary)
	}
	key := *row.ReleaseSigning
	if trusted != nil && *trusted != key {
		return SigningKey{}, nil, fmt.Errorf("%s: registry signing key %s is not the trusted key %s", row.Boundary, key.KeyID, trusted.KeyID)
	}
	public, err := key.Decode()
	if err != nil {
		return SigningKey{}, nil, fmt.Errorf("%s: %w", row.Boundary, err)
	}
	return key, public, nil
}

// VerifyPublication is the reference verifier. It accepts (artifact bytes,
// registry row, detached envelope) only when the artifact matches the row's
// sha256 pin, the envelope names that boundary, path, version and digest,
// and the envelope signature verifies under the row's recorded key (and, if
// trusted is non-nil, that key is the consumer's pinned key).
func VerifyPublication(row Boundary, artifact, envelope []byte, trusted *SigningKey) error {
	digest, err := pinnedDigest(row, artifact)
	if err != nil {
		return err
	}
	key, public, err := resolveKey(row, trusted)
	if err != nil {
		return err
	}
	env, err := decodeEnvelope(envelope)
	if err != nil {
		return fmt.Errorf("%s: %w", row.Boundary, err)
	}
	want := Envelope{
		Schema:         EnvelopeSchema,
		Boundary:       row.Boundary,
		Artifact:       row.Artifact,
		Version:        row.ActiveArtifactVersion,
		ArtifactSHA256: row.ArtifactSHA256,
		Algorithm:      AlgorithmEd25519,
		KeyID:          key.KeyID,
		Signature:      env.Signature,
	}
	if env != want {
		return fmt.Errorf("%s: signature envelope does not describe the pinned artifact: got %+v", row.Boundary, env)
	}
	signature, err := base64.StdEncoding.Strict().DecodeString(env.Signature)
	if err != nil || len(signature) != ed25519.SignatureSize {
		return fmt.Errorf("%s: signature is not a base64 %d-byte Ed25519 signature", row.Boundary, ed25519.SignatureSize)
	}
	statement := Statement(row.Boundary, row.Artifact, row.ActiveArtifactVersion, digest)
	if !ed25519.Verify(public, statement, signature) {
		return fmt.Errorf("%s: release signature does not verify under key %s", row.Boundary, key.KeyID)
	}
	return nil
}

func decodeEnvelope(encoded []byte) (Envelope, error) {
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	var env Envelope
	if err := decoder.Decode(&env); err != nil {
		return Envelope{}, fmt.Errorf("decode signature envelope: %w", err)
	}
	if decoder.More() {
		return Envelope{}, errors.New("decode signature envelope: trailing data")
	}
	return env, nil
}
