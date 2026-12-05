package producer

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"io"
)

const capabilityEntropyBytes = 32

type CapabilityKind string

const (
	CapabilityInput       CapabilityKind = "input"
	CapabilityArtifact    CapabilityKind = "artifact"
	CapabilitySink        CapabilityKind = "sink"
	CapabilityReservation CapabilityKind = "reservation"
)

const capabilityFingerprintDomain = "beamfall-producer-capability/v1\x00"

// IssueCapability creates an opaque bearer token from the process CSPRNG and
// returns its durable SHA-256 fingerprint. Callers return the token once over a
// protected local channel and persist only the fingerprint.
func IssueCapability(kind CapabilityKind) (token, fingerprint string, err error) {
	return issueCapability(kind, rand.Reader)
}

// issueCapability permits deterministic fault injection only to package tests.
// Production callers cannot substitute a predictable entropy source.
func issueCapability(kind CapabilityKind, random io.Reader) (token, fingerprint string, err error) {
	if !validCapabilityKind(kind) {
		return "", "", ErrInvalidRecord
	}
	if random == nil {
		return "", "", ErrInvalidRecord
	}
	raw := make([]byte, capabilityEntropyBytes)
	if _, err := io.ReadFull(random, raw); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	digest := capabilityFingerprint(kind, token)
	return token, hex.EncodeToString(digest[:]), nil
}

// CapabilityMatches compares a presented bearer token with a durable
// fingerprint in constant time. It deliberately returns only a generic denial.
func CapabilityMatches(kind CapabilityKind, token, fingerprint string) error {
	if !validCapabilityKind(kind) || !validBearer(token) || !digestPattern.MatchString(fingerprint) {
		return ErrCapabilityDenied
	}
	digest := capabilityFingerprint(kind, token)
	want, err := hex.DecodeString(fingerprint)
	if err != nil || subtle.ConstantTimeCompare(digest[:], want) != 1 {
		return ErrCapabilityDenied
	}
	return nil
}

func capabilityFingerprint(kind CapabilityKind, token string) [sha256.Size]byte {
	return sha256.Sum256([]byte(capabilityFingerprintDomain + string(kind) + "\x00" + token))
}

func validCapabilityKind(kind CapabilityKind) bool {
	switch kind {
	case CapabilityInput, CapabilityArtifact, CapabilitySink, CapabilityReservation:
		return true
	default:
		return false
	}
}

func validBearer(token string) bool {
	if len(token) != base64.RawURLEncoding.EncodedLen(capabilityEntropyBytes) {
		return false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(decoded) == capabilityEntropyBytes
}
