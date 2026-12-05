package offlinepack

import (
	"bytes"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
)

const (
	// HybridWrapSuite is the capability-gated BFKW v2 suite. The classical
	// P-256 component is required to equal the device's already-attested key.
	HybridWrapSuite = "BFOP-HPKE-MLKEM768-P256-HKDF-SHA256-A256GCM-v2"

	// ML-KEM-768+P-256 HPKE serializes a 1184+65 byte recipient key and a
	// 1088+65 byte encapsulated key. The 32-byte CEK carries a 16-byte tag.
	HybridRecipientPublicKeySize = 1249
	HybridHPKEEncapsulationSize  = 1153
	HybridHPKECiphertextSize     = 1201
	HybridEnvelopeSize           = 8 + sha256.Size + HybridHPKECiphertextSize
	HybridEnvelopeEncodedSize    = 1655
)

var hybridBFKWPrefix = [8]byte{'B', 'F', 'K', 'W', 2, 1, 0, 0}

// HybridBFKWEnvelope is the strictly parsed BFKW v2 envelope.
type HybridBFKWEnvelope struct {
	DeviceKID  [sha256.Size]byte
	Ciphertext [HybridHPKECiphertextSize]byte
}

// HybridDeviceKID identifies the complete ML-KEM-768+P-256 recipient key.
func HybridDeviceKID(recipientPublicKey []byte) (string, error) {
	kid, err := hybridDeviceKIDBytes(recipientPublicKey)
	if err != nil {
		return "", err
	}
	return strictBase64URL.EncodeToString(kid[:]), nil
}

func hybridDeviceKIDBytes(recipientPublicKey []byte) ([sha256.Size]byte, error) {
	if _, err := parseHybridRecipientPublicKey(recipientPublicKey); err != nil {
		return [sha256.Size]byte{}, err
	}
	return hybridDeviceKIDBytesCanonical(recipientPublicKey), nil
}

func hybridDeviceKIDBytesCanonical(recipientPublicKey []byte) [sha256.Size]byte {
	h := sha256.New()
	_, _ = h.Write([]byte("BFOP-devkey-v2\x00"))
	_, _ = h.Write([]byte(HybridWrapSuite))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(recipientPublicKey)
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out
}

func parseHybridRecipientPublicKey(encoded []byte) (hpke.PublicKey, error) {
	if len(encoded) != HybridRecipientPublicKeySize {
		return nil, fmt.Errorf("%w: hybrid recipient public key length must be %d", errInvalidOfflinePackBytes, HybridRecipientPublicKeySize)
	}
	key, err := hpke.MLKEM768P256().NewPublicKey(encoded)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid hybrid recipient public key", errInvalidOfflinePackBytes)
	}
	if !bytes.Equal(key.Bytes(), encoded) {
		return nil, fmt.Errorf("%w: hybrid recipient public key is not canonical", errInvalidOfflinePackBytes)
	}
	return key, nil
}

// ValidateHybridRecipientBinding requires the classical component of the
// hybrid recipient key to be the P-256 key covered by device attestation.
func ValidateHybridRecipientBinding(recipientPublicKey, attestedP256PublicKey []byte) error {
	if _, err := parseP256PublicKey(attestedP256PublicKey); err != nil {
		return err
	}
	if _, err := parseHybridRecipientPublicKey(recipientPublicKey); err != nil {
		return err
	}
	classical := recipientPublicKey[len(recipientPublicKey)-65:]
	if !bytes.Equal(classical, attestedP256PublicKey) {
		return fmt.Errorf("%w: hybrid recipient P-256 component does not match attested device key", errInvalidOfflinePackBytes)
	}
	return nil
}

// WrapHybridCEK wraps one CEK using capability-gated HPKE hybrid KEM.
func WrapHybridCEK(recipientPublicKey, aad, cek []byte) ([]byte, error) {
	if len(cek) != sha256.Size {
		return nil, fmt.Errorf("%w: CEK must be 32 bytes", errInvalidOfflinePackBytes)
	}
	publicKey, err := parseHybridRecipientPublicKey(recipientPublicKey)
	if err != nil {
		return nil, err
	}
	kid := hybridDeviceKIDBytesCanonical(recipientPublicKey)
	fields, err := parseWrapAADForSuite(aad, HybridWrapSuite)
	if err != nil {
		return nil, err
	}
	claimKID, err := decodeDigestText(fields[4])
	if err != nil || !bytes.Equal(claimKID, kid[:]) {
		return nil, fmt.Errorf("%w: hybrid device_kid does not match device_key_thumbprint", errInvalidOfflinePackBytes)
	}
	info := hybridHPKEInfo(kid, aad)
	enc, sender, err := hpke.NewSender(publicKey, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
	if err != nil {
		return nil, fmt.Errorf("create hybrid HPKE sender: %w", err)
	}
	wrapped, err := sender.Seal(aad, cek)
	if err != nil {
		return nil, fmt.Errorf("seal hybrid CEK: %w", err)
	}
	if len(enc) != HybridHPKEEncapsulationSize || len(wrapped) != sha256.Size+16 {
		return nil, fmt.Errorf("%w: invalid hybrid HPKE ciphertext length", errInvalidOfflinePackBytes)
	}

	out := make([]byte, HybridEnvelopeSize)
	copy(out, hybridBFKWPrefix[:])
	copy(out[8:40], kid[:])
	copy(out[40:], enc)
	copy(out[40+len(enc):], wrapped)
	return out, nil
}

// UnwrapHybridCEK validates every suite, recipient, digest and context binding.
func UnwrapHybridCEK(recipientPrivateKey hpke.PrivateKey, envelope, aad []byte, expectedDeviceKID, expectedEnvelopeDigest string) ([]byte, error) {
	parsed, err := ParseHybridBFKW(envelope)
	if err != nil {
		return nil, err
	}
	if err := ValidateWrappedEnvelopeDigestForSuite(HybridWrapSuite, envelope, expectedEnvelopeDigest); err != nil {
		return nil, err
	}
	if recipientPrivateKey == nil || recipientPrivateKey.KEM().ID() != hpke.MLKEM768P256().ID() {
		return nil, fmt.Errorf("%w: missing or wrong hybrid recipient private key", errInvalidOfflinePackBytes)
	}
	publicBytes := recipientPrivateKey.PublicKey().Bytes()
	kid := hybridDeviceKIDBytesCanonical(publicBytes)
	fields, err := parseWrapAADForSuite(aad, HybridWrapSuite)
	if err != nil {
		return nil, err
	}
	claimKID, err := decodeDigestText(expectedDeviceKID)
	if err != nil || fields[4] != expectedDeviceKID ||
		!bytes.Equal(parsed.DeviceKID[:], claimKID) || !bytes.Equal(parsed.DeviceKID[:], kid[:]) {
		return nil, fmt.Errorf("%w: hybrid device_kid mismatch", errInvalidOfflinePackBytes)
	}
	info := hybridHPKEInfo(kid, aad)
	recipient, err := hpke.NewRecipient(parsed.Ciphertext[:HybridHPKEEncapsulationSize], recipientPrivateKey, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid hybrid encapsulated key", errInvalidOfflinePackBytes)
	}
	cek, err := recipient.Open(aad, parsed.Ciphertext[HybridHPKEEncapsulationSize:])
	if err != nil || len(cek) != sha256.Size {
		return nil, fmt.Errorf("%w: hybrid BFKW authentication failed", errInvalidOfflinePackBytes)
	}
	return cek, nil
}

func hybridHPKEInfo(kid [sha256.Size]byte, aad []byte) []byte {
	info := make([]byte, 0, len(HybridWrapSuite)+2+len(kid)+len(aad))
	info = append(info, HybridWrapSuite...)
	info = append(info, 0)
	info = append(info, kid[:]...)
	info = append(info, 0)
	info = append(info, aad...)
	return info
}

// ParseHybridBFKW strictly parses BFKW v2 and rejects mixed/trailing fields.
func ParseHybridBFKW(envelope []byte) (HybridBFKWEnvelope, error) {
	if len(envelope) != HybridEnvelopeSize {
		return HybridBFKWEnvelope{}, fmt.Errorf("%w: hybrid BFKW length must be %d", errInvalidOfflinePackBytes, HybridEnvelopeSize)
	}
	if !bytes.Equal(envelope[:8], hybridBFKWPrefix[:]) {
		return HybridBFKWEnvelope{}, fmt.Errorf("%w: invalid hybrid BFKW prefix", errInvalidOfflinePackBytes)
	}
	var parsed HybridBFKWEnvelope
	copy(parsed.DeviceKID[:], envelope[8:40])
	copy(parsed.Ciphertext[:], envelope[40:])
	return parsed, nil
}

func supportedWrapSuite(suite string) bool {
	return suite == WrapSuite || suite == HybridWrapSuite
}

// ValidateWrapCapability validates the unauthenticated capability shape before
// a build is admitted or queued. BuildPack separately binds the validated
// hybrid key to the attested classical device key.
func ValidateWrapCapability(suite string, hybridRecipientPublicKey []byte) error {
	switch suite {
	case "", WrapSuite:
		if len(hybridRecipientPublicKey) != 0 {
			return fmt.Errorf("%w: hybrid key supplied without hybrid suite capability", errInvalidOfflinePackBytes)
		}
		return nil
	case HybridWrapSuite:
		if len(hybridRecipientPublicKey) == 0 {
			return fmt.Errorf("%w: hybrid recipient public key is required", errInvalidOfflinePackBytes)
		}
		_, err := parseHybridRecipientPublicKey(hybridRecipientPublicKey)
		return err
	default:
		return fmt.Errorf("%w: unknown wrap suite %q", errInvalidOfflinePackBytes, suite)
	}
}

// DecodeWrappedEnvelopeForSuite rejects version confusion before decoding.
func DecodeWrappedEnvelopeForSuite(suite, encoded string) ([]byte, error) {
	wantLen := BFKWEncodedSize
	if suite == HybridWrapSuite {
		wantLen = HybridEnvelopeEncodedSize
	} else if suite != WrapSuite {
		return nil, fmt.Errorf("%w: unknown wrap suite", errInvalidOfflinePackBytes)
	}
	if len(encoded) != wantLen {
		return nil, fmt.Errorf("%w: encoded envelope length must be %d", errInvalidOfflinePackBytes, wantLen)
	}
	envelope, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid envelope base64url", errInvalidOfflinePackBytes)
	}
	if err := parseWrappedEnvelopeForSuite(suite, envelope); err != nil {
		return nil, err
	}
	return envelope, nil
}

func parseWrappedEnvelopeForSuite(suite string, envelope []byte) error {
	switch suite {
	case WrapSuite:
		_, err := ParseBFKW(envelope)
		return err
	case HybridWrapSuite:
		_, err := ParseHybridBFKW(envelope)
		return err
	default:
		return fmt.Errorf("%w: unknown wrap suite", errInvalidOfflinePackBytes)
	}
}

// validateStoredWrappedEnvelope accepts only a complete, recognized envelope.
// Dispatch is by the authenticated version prefix, never by length alone.
func validateStoredWrappedEnvelope(envelope []byte) error {
	if len(envelope) < len(bfkwPrefix) {
		return fmt.Errorf("%w: truncated BFKW envelope", errInvalidOfflinePackBytes)
	}
	switch {
	case bytes.Equal(envelope[:len(bfkwPrefix)], bfkwPrefix[:]):
		_, err := ParseBFKW(envelope)
		return err
	case bytes.Equal(envelope[:len(hybridBFKWPrefix)], hybridBFKWPrefix[:]):
		_, err := ParseHybridBFKW(envelope)
		return err
	default:
		return fmt.Errorf("%w: unknown BFKW version", errInvalidOfflinePackBytes)
	}
}

func wrappedEnvelopeSHA256ForSuite(suite string, envelope []byte) (string, error) {
	if err := parseWrappedEnvelopeForSuite(suite, envelope); err != nil {
		return "", err
	}
	digest := sha256.Sum256(envelope)
	return strictBase64URL.EncodeToString(digest[:]), nil
}

// ValidateWrappedEnvelopeDigestForSuite rejects both digest and suite confusion.
func ValidateWrappedEnvelopeDigestForSuite(suite string, envelope []byte, expected string) error {
	if err := parseWrappedEnvelopeForSuite(suite, envelope); err != nil {
		return err
	}
	want, err := decodeDigestText(expected)
	if err != nil {
		return err
	}
	got := sha256.Sum256(envelope)
	if !bytes.Equal(got[:], want) {
		return fmt.Errorf("%w: envelope digest mismatch", errInvalidOfflinePackBytes)
	}
	return nil
}
