package release

import (
	"crypto/mldsa"
	"encoding/base64"
	"errors"

	"github.com/beamfall/core/internal/signatureagility"
)

// The build injects only the public key. A configured pin makes stripping
// the extension fatal, even for a manifest with a valid Ed25519 signature.
var pinnedMLDSA65B64 string

const releaseKeyID = "release"

func (m Manifest) verifyCompanion(payload []byte) error {
	if pinnedMLDSA65B64 == "" {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(pinnedMLDSA65B64)
	if err != nil {
		return errNoPinnedKey
	}
	key, err := mldsa.NewPublicKey(mldsa.MLDSA65(), raw)
	if err != nil {
		return errNoPinnedKey
	}
	return m.SignatureExtension.RequireMLDSA65(signatureagility.DomainReleaseManifest, releaseKeyID, payload, key)
}

func (m *Manifest) signCompanion(seed []byte) error {
	if pinnedMLDSA65B64 == "" && len(seed) == 0 {
		return nil
	}
	key, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed)
	if err != nil || base64.StdEncoding.EncodeToString(key.PublicKey().Bytes()) != pinnedMLDSA65B64 {
		return errors.New("release: missing or mismatched ML-DSA-65 seed and pin")
	}
	payload, err := m.SigningBytes()
	if err != nil {
		return err
	}
	entry, err := signatureagility.SignMLDSA65(signatureagility.DomainReleaseManifest, releaseKeyID, payload, key)
	if err != nil {
		return err
	}
	m.SignatureExtension = &signatureagility.Container{Version: signatureagility.Version1, Signatures: []signatureagility.Entry{entry}}
	return m.verifyCompanion(payload)
}
