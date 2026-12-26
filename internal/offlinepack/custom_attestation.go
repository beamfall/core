package offlinepack

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
)

// ChallengeRedeemer spends the live server challenge the matching function
// accepts, among those issued to the registering enrollment and Session.
type ChallengeRedeemer func(matches func(nonce []byte) bool) error

// RegisteringDeviceKeyVerifier is a custom DeviceKeyAttestationVerifier that
// supports POST /api/pack/device-key.
type RegisteringDeviceKeyVerifier interface {
	DeviceKeyAttestationVerifier
	// VerifyRegistration verifies a fresh attestation of publicKey over a
	// server challenge, which it must spend through redeem, and returns what
	// CheckRegistration later needs. The server stores that evidence only if
	// this succeeds.
	VerifyRegistration(ctx context.Context, enrollmentID string, publicKey, attestation []byte, redeem ChallengeRedeemer) ([]byte, error)
	// CheckRegistration re-checks a registered key against current policy and
	// revocation before each pack build.
	CheckRegistration(ctx context.Context, enrollmentID string, publicKey, evidence []byte) error
}

const (
	customPlatform         = "custom"
	maxCustomEvidenceBytes = 64 << 10
)

type registeringVerifier struct {
	custom     RegisteringDeviceKeyVerifier
	registry   *VerifiedDeviceKeyRegistry
	challenges *AttestationChallenges
}

// NewRegisteringAttestationVerifier serves registration and registered keys for
// a custom verifier. Other attestations go to its VerifyDeviceKey.
func NewRegisteringAttestationVerifier(custom RegisteringDeviceKeyVerifier, registry *VerifiedDeviceKeyRegistry, challenges *AttestationChallenges) DeviceKeyAttestationVerifier {
	return &registeringVerifier{custom: custom, registry: registry, challenges: challenges}
}

func (v *registeringVerifier) VerifyDeviceKey(ctx context.Context, enrollmentID string, publicKey, attestation []byte) error {
	if registration, ok := ctx.Value(registrationEvidenceKey{}).(*VerifiedDeviceKey); ok {
		return v.register(ctx, registration, enrollmentID, publicKey, attestation)
	}
	if !bytes.Equal(attestation, RegisteredDeviceKeyAttestation) {
		return v.custom.VerifyDeviceKey(ctx, enrollmentID, publicKey, attestation)
	}
	rec, ok := v.registry.Lookup(enrollmentID)
	if !ok || rec.Platform != customPlatform || len(publicKey) == 0 || !bytes.Equal(rec.PublicKey, publicKey) {
		return errors.New("device key is not registered")
	}
	return v.custom.CheckRegistration(ctx, enrollmentID, rec.PublicKey, rec.CustomEvidence)
}

func (v *registeringVerifier) register(ctx context.Context, registration *VerifiedDeviceKey, enrollmentID string, publicKey, attestation []byte) error {
	var redeemed atomic.Bool
	evidence, err := v.custom.VerifyRegistration(ctx, enrollmentID, bytes.Clone(publicKey), attestation,
		func(matches func(nonce []byte) bool) error {
			if v.challenges == nil {
				return errAttestationChallengeInvalid
			}
			err := v.challenges.RedeemMatch(enrollmentID, attestationSession(ctx), matches)
			if err == nil {
				redeemed.Store(true)
			}
			return err
		})
	if err != nil {
		return err
	}
	if !redeemed.Load() {
		return errors.New("registration requires a fresh server challenge")
	}
	if len(evidence) > maxCustomEvidenceBytes {
		return errors.New("registration evidence is too large")
	}
	registration.Platform = customPlatform
	registration.CustomEvidence = bytes.Clone(evidence)
	return nil
}
