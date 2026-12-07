package store

import (
	"context"
	"errors"
	"time"

	"golang.org/x/crypto/argon2"
)

// ErrCredentialKDFBusy means all bounded Argon2id verification slots are busy
// and none became free within credentialKDFSlotWait.
var ErrCredentialKDFBusy = errors.New("credential verification is busy")

// credentialKDFSlotCount bounds concurrent network-reachable Argon2id
// derivations process-wide (64 MiB each) while leaving headroom above
// internal/auth's adminKDFSlotCount = 2 so admin checks never deadlock.
const credentialKDFSlotCount = 4

var (
	credentialKDFSlots    = make(chan struct{}, credentialKDFSlotCount)
	credentialKDFSlotWait = 2 * time.Second
)

// CredentialDerivation describes a completed Argon2id derivation without
// exposing the credential, salt, or derived key.
type CredentialDerivation struct {
	SaltBytes int
	Passes    uint32
	MemoryKiB uint32
	Lanes     uint8
	KeyBytes  uint32
}

type credentialDerivationObserverKey struct{}

// WithCredentialDerivationObserver lets tests observe the real KDF on a request.
func WithCredentialDerivationObserver(ctx context.Context, observe func(CredentialDerivation)) context.Context {
	return context.WithValue(ctx, credentialDerivationObserverKey{}, observe)
}

func deriveCredentialKey(ctx context.Context, credential string, salt []byte, passes, memory uint32, lanes uint8, keyLen uint32) []byte {
	key := argon2.IDKey([]byte(credential), salt, passes, memory, lanes, keyLen)
	if observe, ok := ctx.Value(credentialDerivationObserverKey{}).(func(CredentialDerivation)); ok {
		observe(CredentialDerivation{SaltBytes: len(salt), Passes: passes, MemoryKiB: memory, Lanes: lanes, KeyBytes: keyLen})
	}
	return key
}

func deriveCredentialKeyBounded(ctx context.Context, credential string, salt []byte, passes, memory uint32, lanes uint8, keyLen uint32) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, ErrCredentialKDFBusy
	}
	timer := time.NewTimer(credentialKDFSlotWait)
	defer timer.Stop()
	select {
	case credentialKDFSlots <- struct{}{}:
	case <-timer.C:
		return nil, ErrCredentialKDFBusy
	case <-ctx.Done():
		return nil, ErrCredentialKDFBusy
	}
	defer func() { <-credentialKDFSlots }()
	return deriveCredentialKey(ctx, credential, salt, passes, memory, lanes, keyLen), nil
}
