package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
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

type envelopeFreshness struct {
	BackupID string
	Version  uint8
	SHA256   [sha256.Size]byte
}

var (
	ErrInvalidFreshnessReceipt = errors.New("backup: invalid freshness receipt")
	ErrInvalidFreshnessProof   = errors.New("backup: invalid freshness proof")
	ErrFreshnessStateRequired  = errors.New("backup: trusted freshness state is required")
	ErrFreshnessRecordNotFound = errors.New("backup: trusted freshness record not found")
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
	// Proof was bounded by MaxFreshnessProofBytes above, well below uint32.
	encoded = binary.BigEndian.AppendUint32(encoded, uint32(len(receipt.Proof))) //nolint:gosec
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
	valid   bool
}

// Receipt returns a defensive copy suitable for trusted-state persistence or
// recovery export.
func (verified VerifiedFreshnessReceipt) Receipt() FreshnessReceipt {
	if !verified.valid {
		return FreshnessReceipt{}
	}
	receipt := verified.receipt
	receipt.Proof = append([]byte(nil), receipt.Proof...)
	return receipt
}

// Claim returns the authenticated freshness claim.
func (verified VerifiedFreshnessReceipt) Claim() FreshnessClaim {
	if !verified.valid {
		return FreshnessClaim{}
	}
	return verified.receipt.Claim
}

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
	return VerifiedFreshnessReceipt{receipt: parsed, valid: true}, nil
}

// TrustedFreshnessAnchor is provenance-bearing high-water state. It can only
// be constructed by loading an independently trusted store and verifying its
// receipt. A valid bucket receipt alone can therefore never self-anchor.
type TrustedFreshnessAnchor struct {
	verified VerifiedFreshnessReceipt
}

// LoadTrustedFreshnessAnchor loads and verifies the independent high-water.
// Stores must return ErrFreshnessRecordNotFound for absence; absence never
// authorizes bootstrap from an attacker-replaceable bucket.
func LoadTrustedFreshnessAnchor(ctx context.Context, store TrustedFreshnessStore, authorityID, backupID string, verifier FreshnessProofVerifier) (TrustedFreshnessAnchor, error) {
	if store == nil || verifier == nil || !validFreshnessText(authorityID, MaxFreshnessAuthorityBytes) || !validFreshnessText(backupID, MaxFreshnessBackupIDBytes) {
		return TrustedFreshnessAnchor{}, ErrFreshnessStateRequired
	}
	receipt, err := store.Load(ctx, authorityID, backupID)
	if err != nil {
		return TrustedFreshnessAnchor{}, fmt.Errorf("%w: %w", ErrFreshnessStateRequired, err)
	}
	verified, err := VerifyFreshnessReceipt(ctx, receipt, verifier)
	if err != nil || verified.Claim().AuthorityID != authorityID || verified.Claim().BackupID != backupID {
		return TrustedFreshnessAnchor{}, fmt.Errorf("%w: invalid trusted anchor", ErrFreshnessStateRequired)
	}
	return TrustedFreshnessAnchor{verified: verified}, nil
}

// TrustedFreshnessStore is implemented by an account service or by an
// owner-controlled store outside both the restored data directory and the
// attacker-replaceable backup bucket. CompareAndAdvance must be serialized and
// accept equality only for the identical canonical claim, so concurrent publishers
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

// SameFreshnessState defines idempotent CAS identity. Proof encodings may be
// randomized or refreshed, so equality is the canonical authenticated claim,
// never byte equality of the opaque proof.
func SameFreshnessState(left, right VerifiedFreshnessReceipt) bool {
	return left.valid && right.valid && equalFreshnessClaim(left.receipt.Claim, right.receipt.Claim)
}

// RestoreFreshnessMode distinguishes normal current-only restore from the
// deliberately selected historical/offline rollback path.
type RestoreFreshnessMode uint8

const (
	RestoreCurrentOnly RestoreFreshnessMode = iota
	RestoreHistoricalExplicit
)

// UnprotectedHistoricalAuthorization is an opaque acknowledgment for the
// ADR-0115 continuity path. Future restore wiring must require this token so an
// ordinary boolean or omitted trusted state cannot silently select that path.
type UnprotectedHistoricalAuthorization struct {
	acknowledged bool
}

// AcknowledgeUnprotectedHistoricalRestore deliberately acknowledges that no
// replay or downgrade protection is available. The caller must still
// authenticate BBK1 with the Backup Key and must not establish trusted state
// from the bucket object. Normal restore never accepts this token.
func AcknowledgeUnprotectedHistoricalRestore(mode RestoreFreshnessMode) (UnprotectedHistoricalAuthorization, error) {
	if mode != RestoreHistoricalExplicit {
		return UnprotectedHistoricalAuthorization{}, ErrFreshnessStateRequired
	}
	return UnprotectedHistoricalAuthorization{acknowledged: true}, nil
}

// VerifyAndAuthorizeFreshRestore verifies the candidate under the current
// policy, compares it with a provenance-bearing independently loaded anchor,
// and derives the digest and version from the exact BBK1 bytes. It has no
// historical-mode parameter, preventing normal callers from weakening policy.
// The integration must stage this stream once and pass that same immutable
// staged object to keyed restore; refetching by bucket key after authorization
// would introduce a check/use substitution window and is forbidden.
func VerifyAndAuthorizeFreshRestore(
	ctx context.Context,
	candidateReceipt FreshnessReceipt,
	store TrustedFreshnessStore,
	verifier FreshnessProofVerifier,
	authorityID string,
	backupID string,
	envelope io.Reader,
) (VerifiedFreshnessReceipt, error) {
	anchor, err := LoadTrustedFreshnessAnchor(ctx, store, authorityID, backupID, verifier)
	if err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	candidate, err := VerifyFreshnessReceipt(ctx, candidateReceipt, verifier)
	if err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	version, digest, err := inspectFreshnessEnvelope(ctx, envelope)
	if err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	if err := authorizeFreshRestore(candidate, anchor.verified, envelopeFreshness{BackupID: backupID, Version: version, SHA256: digest}, RestoreCurrentOnly); err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	return candidate, nil
}

// VerifyAndAuthorizeHistoricalRestore is the separate anchored recovery path.
// It still derives envelope facts from bytes and requires deliberate historical
// mode. Callers must never persist its result over the newer anchor.
func VerifyAndAuthorizeHistoricalRestore(ctx context.Context, candidateReceipt FreshnessReceipt, store TrustedFreshnessStore, verifier FreshnessProofVerifier, authorityID, backupID string, envelope io.Reader, authorization UnprotectedHistoricalAuthorization) (VerifiedFreshnessReceipt, error) {
	if !authorization.acknowledged {
		return VerifiedFreshnessReceipt{}, ErrFreshnessStateRequired
	}
	anchor, err := LoadTrustedFreshnessAnchor(ctx, store, authorityID, backupID, verifier)
	if err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	candidate, err := VerifyFreshnessReceipt(ctx, candidateReceipt, verifier)
	if err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	version, digest, err := inspectFreshnessEnvelope(ctx, envelope)
	if err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	if err := authorizeFreshRestore(candidate, anchor.verified, envelopeFreshness{BackupID: backupID, Version: version, SHA256: digest}, RestoreHistoricalExplicit); err != nil {
		return VerifiedFreshnessReceipt{}, err
	}
	return candidate, nil
}

func authorizeFreshRestore(candidate, highWater VerifiedFreshnessReceipt, envelope envelopeFreshness, mode RestoreFreshnessMode) error {
	if mode != RestoreCurrentOnly && mode != RestoreHistoricalExplicit {
		return invalidFreshness("restore mode")
	}
	if !candidate.valid || !highWater.valid {
		return ErrFreshnessStateRequired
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

func inspectFreshnessEnvelope(ctx context.Context, src io.Reader) (uint8, [sha256.Size]byte, error) {
	if src == nil {
		return 0, [sha256.Size]byte{}, ErrCorrupt
	}
	hasher := sha256.New()
	tee := io.TeeReader(contextFreshnessReader{ctx: ctx, reader: src}, hasher)
	info, err := VerifyEnvelopeStructure(tee)
	if err != nil {
		if contextErr := ctx.Err(); contextErr != nil {
			return 0, [sha256.Size]byte{}, contextErr
		}
		return 0, [sha256.Size]byte{}, err
	}
	version, err := validatedFreshnessEnvelopeVersion(info.Version)
	if err != nil {
		return 0, [sha256.Size]byte{}, err
	}
	if _, err := io.Copy(io.Discard, tee); err != nil {
		return 0, [sha256.Size]byte{}, err
	}
	var digest [sha256.Size]byte
	copy(digest[:], hasher.Sum(nil))
	return version, digest, nil
}

// validatedFreshnessEnvelopeVersion preserves VerifyEnvelopeStructure's
// closed-version invariant without narrowing an unchecked integer. Keep this
// explicit when new BBK1 versions are added so freshness policy cannot silently
// wrap or admit an unsupported envelope version.
func validatedFreshnessEnvelopeVersion(version int) (uint8, error) {
	switch version {
	case int(bbk1VersionV1):
		return bbk1VersionV1, nil
	case int(bbk1VersionV2):
		return bbk1VersionV2, nil
	case int(bbk1VersionV3):
		return bbk1VersionV3, nil
	case int(bbk1VersionV4):
		return bbk1VersionV4, nil
	default:
		return 0, ErrCorrupt
	}
}

type contextFreshnessReader struct {
	ctx    context.Context
	reader io.Reader
}

func (reader contextFreshnessReader) Read(buffer []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	count, err := reader.reader.Read(buffer)
	if contextErr := reader.ctx.Err(); contextErr != nil {
		return count, contextErr
	}
	return count, err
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
		if character < 0x21 || character > 0x7e {
			return false
		}
	}
	return true
}

func writeFreshnessString(encoded *bytes.Buffer, value string) {
	var size [2]byte
	// Every caller first applies a field cap no larger than 1024 bytes.
	binary.BigEndian.PutUint16(size[:], uint16(len(value))) //nolint:gosec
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
