package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf8"
)

const (
	freshnessMagic         = "BFR1"
	freshnessFormatVersion = 1
	freshnessSigningDomain = "beamfall.backup-freshness-receipt.v1\x00"

	MaxFreshnessAuthorityBytes = 256
	MaxFreshnessKeyIDBytes     = 128
	MaxFreshnessBackupIDBytes  = 1024
	MaxFreshnessProofBytes     = 24 << 10
	MaxFreshnessReceiptBytes   = 26 << 10
)

var (
	ErrInvalidFreshnessReceipt = errors.New("backup: invalid freshness receipt")
	ErrInvalidFreshnessProof   = errors.New("backup: invalid freshness proof")
	ErrFreshnessStateRequired  = errors.New("backup: trusted freshness state is required")
	ErrBackupReplay            = errors.New("backup: freshness generation replay")
	ErrBackupEquivocation      = errors.New("backup: freshness generation equivocation")
	ErrBackupDowngrade         = errors.New("backup: freshness policy downgrade")
	ErrBackupIdentity          = errors.New("backup: freshness identity mismatch")
)

// FreshnessClaim is the complete claim authenticated by a BFR1 receipt.
//
// AuthorityID identifies the account or owner-controlled offline authority.
// AuthorityKeyEpoch and Generation are independent positive monotonic values:
// key rotation advances the former without resetting the latter. KeyID is
// interpreted only by the authority's closed proof policy.
type FreshnessClaim struct {
	AuthorityID            string
	AuthorityKeyEpoch      uint64
	KeyID                  string
	BackupID               string
	Generation             uint64
	MinimumEnvelopeVersion uint8
	EnvelopeSHA256         [sha256.Size]byte
}

// SigningBytes returns the one domain-separated canonical representation that
// a freshness authority signs. It is independent of the proof encoding.
func (claim FreshnessClaim) SigningBytes() ([]byte, error) {
	encoded, err := claim.marshalCanonical()
	if err != nil {
		return nil, err
	}
	result := make([]byte, 0, len(freshnessSigningDomain)+len(encoded))
	result = append(result, freshnessSigningDomain...)
	result = append(result, encoded...)
	return result, nil
}

func (claim FreshnessClaim) marshalCanonical() ([]byte, error) {
	if err := claim.validate(); err != nil {
		return nil, err
	}
	var encoded bytes.Buffer
	encoded.WriteString(freshnessMagic)
	encoded.WriteByte(freshnessFormatVersion)
	writeFreshnessString(&encoded, claim.AuthorityID)
	_ = binary.Write(&encoded, binary.BigEndian, claim.AuthorityKeyEpoch)
	writeFreshnessString(&encoded, claim.KeyID)
	writeFreshnessString(&encoded, claim.BackupID)
	_ = binary.Write(&encoded, binary.BigEndian, claim.Generation)
	encoded.WriteByte(claim.MinimumEnvelopeVersion)
	encoded.Write(claim.EnvelopeSHA256[:])
	return encoded.Bytes(), nil
}

func (claim FreshnessClaim) validate() error {
	if !validFreshnessText(claim.AuthorityID, MaxFreshnessAuthorityBytes) {
		return invalidFreshness("authority")
	}
	if claim.AuthorityKeyEpoch == 0 {
		return invalidFreshness("authority key epoch")
	}
	if !validFreshnessText(claim.KeyID, MaxFreshnessKeyIDBytes) {
		return invalidFreshness("key id")
	}
	if !validFreshnessText(claim.BackupID, MaxFreshnessBackupIDBytes) {
		return invalidFreshness("backup id")
	}
	if claim.Generation == 0 {
		return invalidFreshness("generation")
	}
	if claim.MinimumEnvelopeVersion < bbk1VersionV1 || claim.MinimumEnvelopeVersion > bbk1VersionV4 {
		return invalidFreshness("minimum envelope version")
	}
	return nil
}

// FreshnessReceipt carries an authority proof over Claim.SigningBytes. Proof is
// opaque to Core and is bounded before the configured verifier sees it.
type FreshnessReceipt struct {
	Claim FreshnessClaim
	Proof []byte
}

// MarshalBinary returns the canonical BFR1 receipt encoding.
func (receipt FreshnessReceipt) MarshalBinary() ([]byte, error) {
	claim, err := receipt.Claim.marshalCanonical()
	if err != nil {
		return nil, err
	}
	if len(receipt.Proof) == 0 || len(receipt.Proof) > MaxFreshnessProofBytes {
		return nil, invalidFreshness("proof size")
	}
	encoded := make([]byte, 0, len(claim)+4+len(receipt.Proof))
	encoded = append(encoded, claim...)
	encoded = binary.BigEndian.AppendUint32(encoded, uint32(len(receipt.Proof)))
	encoded = append(encoded, receipt.Proof...)
	if len(encoded) > MaxFreshnessReceiptBytes {
		return nil, invalidFreshness("encoded size")
	}
	return encoded, nil
}

// ParseFreshnessReceipt rejects malformed, oversized and non-canonical BFR1
// receipts before any proof verifier is invoked.
func ParseFreshnessReceipt(raw []byte) (FreshnessReceipt, error) {
	if len(raw) == 0 || len(raw) > MaxFreshnessReceiptBytes {
		return FreshnessReceipt{}, invalidFreshness("encoded size")
	}
	reader := freshnessReader{raw: raw}
	if magic, ok := reader.take(len(freshnessMagic)); !ok || string(magic) != freshnessMagic {
		return FreshnessReceipt{}, invalidFreshness("magic")
	}
	version, ok := reader.byte()
	if !ok || version != freshnessFormatVersion {
		return FreshnessReceipt{}, invalidFreshness("format version")
	}
	authority, ok := reader.text(MaxFreshnessAuthorityBytes)
	if !ok {
		return FreshnessReceipt{}, invalidFreshness("authority")
	}
	keyEpoch, ok := reader.uint64()
	if !ok {
		return FreshnessReceipt{}, invalidFreshness("authority key epoch")
	}
	keyID, ok := reader.text(MaxFreshnessKeyIDBytes)
	if !ok {
		return FreshnessReceipt{}, invalidFreshness("key id")
	}
	backupID, ok := reader.text(MaxFreshnessBackupIDBytes)
	if !ok {
		return FreshnessReceipt{}, invalidFreshness("backup id")
	}
	generation, ok := reader.uint64()
	if !ok {
		return FreshnessReceipt{}, invalidFreshness("generation")
	}
	minimumVersion, ok := reader.byte()
	if !ok {
		return FreshnessReceipt{}, invalidFreshness("minimum envelope version")
	}
	digest, ok := reader.take(sha256.Size)
	if !ok {
		return FreshnessReceipt{}, invalidFreshness("envelope digest")
	}
	proofSize, ok := reader.uint32()
	if !ok || proofSize == 0 || proofSize > MaxFreshnessProofBytes {
		return FreshnessReceipt{}, invalidFreshness("proof size")
	}
	proof, ok := reader.take(int(proofSize))
	if !ok || reader.remaining() != 0 {
		return FreshnessReceipt{}, invalidFreshness("truncated or trailing data")
	}
	receipt := FreshnessReceipt{Claim: FreshnessClaim{
		AuthorityID:            authority,
		AuthorityKeyEpoch:      keyEpoch,
		KeyID:                  keyID,
		BackupID:               backupID,
		Generation:             generation,
		MinimumEnvelopeVersion: minimumVersion,
	}, Proof: append([]byte(nil), proof...)}
	copy(receipt.Claim.EnvelopeSHA256[:], digest)
	if err := receipt.Claim.validate(); err != nil {
		return FreshnessReceipt{}, err
	}
	canonical, err := receipt.MarshalBinary()
	if err != nil || !bytes.Equal(raw, canonical) {
		return FreshnessReceipt{}, invalidFreshness("non-canonical encoding")
	}
	return receipt, nil
}

// FreshnessProofVerifier owns the closed authority/key/algorithm trust policy.
// Implementations must bind Claim.KeyID to Claim.AuthorityID and the exact
// Claim.AuthorityKeyEpoch, enforce revocation/rotation, and verify proof over
// signingBytes. Merely accepting any cryptographically valid key is unsafe.
type FreshnessProofVerifier interface {
	VerifyBackupFreshness(ctx context.Context, claim FreshnessClaim, signingBytes, proof []byte) error
}

// VerifiedFreshnessReceipt can only be constructed by VerifyFreshnessReceipt.
// It prevents callers from accidentally passing an unverified bucket receipt
// into the restore policy.
type VerifiedFreshnessReceipt struct {
	receipt FreshnessReceipt
}

// Receipt returns a defensive copy suitable for trusted-state persistence or
// recovery export.
func (verified VerifiedFreshnessReceipt) Receipt() FreshnessReceipt {
	receipt := verified.receipt
	receipt.Proof = append([]byte(nil), receipt.Proof...)
	return receipt
}

// Claim returns the authenticated freshness claim.
func (verified VerifiedFreshnessReceipt) Claim() FreshnessClaim { return verified.receipt.Claim }

// VerifyFreshnessReceipt validates structure and verifies the authority proof.
func VerifyFreshnessReceipt(ctx context.Context, receipt FreshnessReceipt, verifier FreshnessProofVerifier) (VerifiedFreshnessReceipt, error) {
	if verifier == nil {
		return VerifiedFreshnessReceipt{}, fmt.Errorf("%w: verifier is required", ErrInvalidFreshnessProof)
	}
	canonical, err := receipt.MarshalBinary()
	if err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	parsed, err := ParseFreshnessReceipt(canonical)
	if err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	signingBytes, err := parsed.Claim.SigningBytes()
	if err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	if err := verifier.VerifyBackupFreshness(ctx, parsed.Claim, signingBytes, append([]byte(nil), parsed.Proof...)); err != nil {
		return VerifiedFreshnessReceipt{}, fmt.Errorf("%w: %v", ErrInvalidFreshnessProof, err)
	}
	return VerifiedFreshnessReceipt{receipt: parsed}, nil
}

// TrustedFreshnessStore is implemented by an account service or by an
// owner-controlled store outside both the restored data directory and the
// attacker-replaceable backup bucket. CompareAndAdvance must be serialized and
// accept equality only for the identical receipt, so concurrent publishers
// cannot reuse a generation or lower any floor. expected may be nil only for
// authenticated first creation of an admitted backup ID; nil is never inferred
// from a bucket listing or used to authorize restore.
//
// Implementations must authenticate admission, cap entries and update rate,
// and must not allocate rows from bucket listings. A missing record is not an
// instruction to trust a receipt obtained from that same bucket.
type TrustedFreshnessStore interface {
	Load(ctx context.Context, authorityID, backupID string) (FreshnessReceipt, error)
	CompareAndAdvance(ctx context.Context, expected *VerifiedFreshnessReceipt, next VerifiedFreshnessReceipt) error
}

// RestoreFreshnessMode distinguishes normal current-only restore from the
// deliberately selected historical/offline rollback path.
type RestoreFreshnessMode uint8

const (
	RestoreCurrentOnly RestoreFreshnessMode = iota
	RestoreHistoricalExplicit
)

// EnvelopeFreshness identifies the exact stored envelope being authorized.
// SHA256 covers every stored byte, including the BBK1 header and ciphertext.
type EnvelopeFreshness struct {
	BackupID string
	Version  uint8
	SHA256   [sha256.Size]byte
}

// AuthorizeUnanchoredHistoricalRestore is the explicit ADR-0115 continuity
// gate for a disaster in which neither a trusted high-water receipt nor its
// trust root survives. It provides no replay or downgrade protection: the
// caller must still authenticate the BBK1 envelope with the Backup Key, must
// report that freshness was unavailable, and must not establish trusted state
// from the bucket object. Normal restore must never call this function.
func AuthorizeUnanchoredHistoricalRestore(mode RestoreFreshnessMode) error {
	if mode != RestoreHistoricalExplicit {
		return ErrFreshnessStateRequired
	}
	return nil
}

// VerifyAndAuthorizeFreshRestore verifies both receipts under the same trust
// policy, then compares the candidate with the independently stored high-water
// receipt. Verifying both here prevents a caller from mixing receipts accepted
// under different authority policies. The returned candidate may be passed to
// TrustedFreshnessStore.CompareAndAdvance after restore is durably usable.
//
// In historical mode this may admit a lower generation/floor, but callers must
// never replace the high-water record with the returned historical receipt.
func VerifyAndAuthorizeFreshRestore(
	ctx context.Context,
	candidateReceipt, highWaterReceipt FreshnessReceipt,
	verifier FreshnessProofVerifier,
	envelope EnvelopeFreshness,
	mode RestoreFreshnessMode,
) (VerifiedFreshnessReceipt, error) {
	if len(highWaterReceipt.Proof) == 0 {
		return VerifiedFreshnessReceipt{}, ErrFreshnessStateRequired
	}
	highWater, err := VerifyFreshnessReceipt(ctx, highWaterReceipt, verifier)
	if err != nil {
		return VerifiedFreshnessReceipt{}, fmt.Errorf("%w: %v", ErrFreshnessStateRequired, err)
	}
	candidate, err := VerifyFreshnessReceipt(ctx, candidateReceipt, verifier)
	if err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	if err := authorizeFreshRestore(candidate, highWater, envelope, mode); err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	return candidate, nil
}

func authorizeFreshRestore(candidate, highWater VerifiedFreshnessReceipt, envelope EnvelopeFreshness, mode RestoreFreshnessMode) error {
	if mode != RestoreCurrentOnly && mode != RestoreHistoricalExplicit {
		return invalidFreshness("restore mode")
	}
	if err := candidate.receipt.Claim.validate(); err != nil {
		return err
	}
	if err := highWater.receipt.Claim.validate(); err != nil {
		return ErrFreshnessStateRequired
	}
	candidateClaim := candidate.receipt.Claim
	highWaterClaim := highWater.receipt.Claim
	if envelope.BackupID != candidateClaim.BackupID || envelope.SHA256 != candidateClaim.EnvelopeSHA256 {
		return ErrBackupIdentity
	}
	if envelope.Version < bbk1VersionV1 || envelope.Version > bbk1VersionV4 ||
		envelope.Version < candidateClaim.MinimumEnvelopeVersion {
		return ErrBackupDowngrade
	}
	if candidateClaim.AuthorityID != highWaterClaim.AuthorityID || candidateClaim.BackupID != highWaterClaim.BackupID {
		return ErrBackupIdentity
	}
	if candidateClaim.Generation == highWaterClaim.Generation && !equalFreshnessClaim(candidateClaim, highWaterClaim) {
		return ErrBackupEquivocation
	}
	if mode == RestoreHistoricalExplicit {
		return nil
	}
	if candidateClaim.Generation < highWaterClaim.Generation {
		return ErrBackupReplay
	}
	if candidateClaim.AuthorityKeyEpoch < highWaterClaim.AuthorityKeyEpoch ||
		candidateClaim.MinimumEnvelopeVersion < highWaterClaim.MinimumEnvelopeVersion ||
		envelope.Version < highWaterClaim.MinimumEnvelopeVersion {
		return ErrBackupDowngrade
	}
	return nil
}

func equalFreshnessClaim(left, right FreshnessClaim) bool {
	leftBytes, leftErr := left.marshalCanonical()
	rightBytes, rightErr := right.marshalCanonical()
	return leftErr == nil && rightErr == nil && bytes.Equal(leftBytes, rightBytes)
}

func validFreshnessText(value string, max int) bool {
	if value == "" || len(value) > max || !utf8.ValidString(value) {
		return false
	}
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return false
		}
	}
	return true
}

func writeFreshnessString(encoded *bytes.Buffer, value string) {
	var size [2]byte
	binary.BigEndian.PutUint16(size[:], uint16(len(value)))
	encoded.Write(size[:])
	encoded.WriteString(value)
}

func invalidFreshness(reason string) error {
	return fmt.Errorf("%w: %s", ErrInvalidFreshnessReceipt, reason)
}

type freshnessReader struct {
	raw    []byte
	offset int
}

func (reader *freshnessReader) take(size int) ([]byte, bool) {
	if size < 0 || size > len(reader.raw)-reader.offset {
		return nil, false
	}
	value := reader.raw[reader.offset : reader.offset+size]
	reader.offset += size
	return value, true
}

func (reader *freshnessReader) byte() (byte, bool) {
	value, ok := reader.take(1)
	if !ok {
		return 0, false
	}
	return value[0], true
}

func (reader *freshnessReader) uint32() (uint32, bool) {
	value, ok := reader.take(4)
	if !ok {
		return 0, false
	}
	return binary.BigEndian.Uint32(value), true
}

func (reader *freshnessReader) uint64() (uint64, bool) {
	value, ok := reader.take(8)
	if !ok {
		return 0, false
	}
	return binary.BigEndian.Uint64(value), true
}

func (reader *freshnessReader) text(max int) (string, bool) {
	sizeBytes, ok := reader.take(2)
	if !ok {
		return "", false
	}
	size := int(binary.BigEndian.Uint16(sizeBytes))
	value, ok := reader.take(size)
	if !ok || !validFreshnessText(string(value), max) {
		return "", false
	}
	return string(value), true
}

func (reader *freshnessReader) remaining() int { return len(reader.raw) - reader.offset }
