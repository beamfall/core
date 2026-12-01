// Package artifactsign signs and verifies producer-owned conformance
// artifacts published through contracts/registry.json (ticket CORE-0496,
// XCONTRACT-WRAPVEC-SIGN-1).
//
// The registry sha256 pin proves only that an artifact matches the pin
// committed next to it; anyone who can edit the tree can replace both
// together. A release signature adds what the pin cannot: proof that an
// operator holding a key the source tree never contains published the
// exact bytes. The private key lives in the operator's keychain and is read
// only by the release-time signing step; the merge gate verifies with the
// public key recorded in the registry and needs no secret.
package artifactsign

import (
	"crypto/sha256"
	"encoding/hex"
)

// EnvelopeSchema names the detached signature envelope format.
const EnvelopeSchema = "beamfall.contract-artifact-signature/v1"

// AlgorithmEd25519 is the only accepted signature algorithm.
const AlgorithmEd25519 = "ed25519"

// EnvelopeSuffix is appended to a single-file artifact path to locate its
// detached signature envelope.
const EnvelopeSuffix = ".sig.json"

// statementDomain separates artifact signatures from every other use of the
// same key.
const statementDomain = "beamfall-contract-artifact-signature-v1"

// Envelope is the detached signature published beside an artifact. Every
// field except Signature is covered by the signature through Statement.
type Envelope struct {
	Schema         string `json:"schema"`
	Boundary       string `json:"boundary"`
	Artifact       string `json:"artifact"`
	Version        string `json:"version"`
	ArtifactSHA256 string `json:"artifactSHA256"`
	Algorithm      string `json:"algorithm"`
	KeyID          string `json:"keyId"`
	Signature      string `json:"signature"`
}

// SigningKey is the public half recorded on a registry boundary row under
// "releaseSigning". PublicKey is the standard base64 of the raw 32-byte
// Ed25519 public key.
type SigningKey struct {
	Algorithm string `json:"algorithm"`
	KeyID     string `json:"keyId"`
	PublicKey string `json:"publicKey"`
}

// KeyID derives the key id from a raw public key: the first 16 hex digits
// of its SHA-256. Deriving it means a registry row cannot pair a public key
// with an arbitrary label.
func KeyID(publicKey []byte) string {
	sum := sha256.Sum256(publicKey)
	return "ed25519:" + hex.EncodeToString(sum[:8])
}

// Statement returns the exact bytes the release key signs. It binds the
// boundary, artifact path, version and artifact digest under a domain
// label, each field NUL-terminated so no field can absorb its neighbour.
func Statement(boundary, artifact, version string, artifactSHA256 [32]byte) []byte {
	out := make([]byte, 0, len(statementDomain)+len(boundary)+len(artifact)+len(version)+68)
	for _, field := range []string{statementDomain, boundary, artifact, version} {
		out = append(out, field...)
		out = append(out, 0)
	}
	return append(out, artifactSHA256[:]...)
}
