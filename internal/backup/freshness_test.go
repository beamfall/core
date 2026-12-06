package backup

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"
)

type testFreshnessVerifier struct {
	authority string
	epoch     uint64
	keyID     string
	publicKey ed25519.PublicKey
	calls     int
}

type testFreshnessStore struct {
	receipt FreshnessReceipt
	err     error
	calls   *int
}

func (store testFreshnessStore) Load(context.Context, string, string) (FreshnessReceipt, error) {
	if store.calls != nil {
		(*store.calls)++
	}
	return store.receipt, store.err
}

func (testFreshnessStore) CompareAndAdvance(context.Context, *VerifiedFreshnessReceipt, VerifiedFreshnessReceipt) error {
	return nil
}

func (verifier *testFreshnessVerifier) VerifyBackupFreshness(_ context.Context, claim FreshnessClaim, signingBytes, proof []byte) error {
	verifier.calls++
	if claim.AuthorityID != verifier.authority || claim.AuthorityKeyEpoch != verifier.epoch || claim.KeyID != verifier.keyID {
		return errors.New("untrusted authority key")
	}
	if !ed25519.Verify(verifier.publicKey, signingBytes, proof) {
		return errors.New("bad signature")
	}
	return nil
}

func TestFreshnessReceiptRoundTripAndDeterministicEncoding(t *testing.T) {
	claim, privateKey, verifier := testFreshnessFixture(t, 7, 42, bbk1VersionV4, "payload-42")
	receipt := signFreshnessReceipt(t, claim, privateKey)
	encoded, err := receipt.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseFreshnessReceipt(encoded)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := VerifyFreshnessReceipt(context.Background(), parsed, verifier)
	if err != nil {
		t.Fatal(err)
	}
	if verified.Claim() != claim {
		t.Fatalf("verified claim = %#v, want %#v", verified.Claim(), claim)
	}
	if verifier.calls != 1 {
		t.Fatalf("proof verifier calls = %d, want 1", verifier.calls)
	}
	const wantSHA256 = "c83b811ed9024a6aabf64d5b719e36a5e4fcbacdad8275c3ebafb4fb727971c7"
	if got := fmt.Sprintf("%x", sha256.Sum256(encoded)); got != wantSHA256 {
		t.Fatalf("BFR1 deterministic SHA-256 = %s, want %s", got, wantSHA256)
	}
}

func TestFreshnessReceiptParserRejectsHostileInputBeforeVerification(t *testing.T) {
	claim, privateKey, verifier := testFreshnessFixture(t, 1, 1, bbk1VersionV4, "current")
	receipt := signFreshnessReceipt(t, claim, privateKey)
	encoded, err := receipt.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string][]byte{
		"empty":           nil,
		"oversized":       make([]byte, MaxFreshnessReceiptBytes+1),
		"bad magic":       append([]byte("NOPE"), encoded[4:]...),
		"truncated":       append([]byte(nil), encoded[:len(encoded)-1]...),
		"trailing":        append(append([]byte(nil), encoded...), 0),
		"unknown version": func() []byte { value := append([]byte(nil), encoded...); value[4]++; return value }(),
	}
	proofLengthOffset := len(encoded) - len(receipt.Proof) - 4
	oversizedProof := append([]byte(nil), encoded...)
	binary.BigEndian.PutUint32(oversizedProof[proofLengthOffset:], MaxFreshnessProofBytes+1)
	cases["oversized proof length"] = oversizedProof

	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseFreshnessReceipt(raw); !errors.Is(err, ErrInvalidFreshnessReceipt) {
				t.Fatalf("ParseFreshnessReceipt error = %v", err)
			}
		})
	}
	if verifier.calls != 0 {
		t.Fatalf("malformed parsing invoked verifier %d times", verifier.calls)
	}

	badText := claim
	badText.BackupID = "bad\x00id"
	if _, err := (FreshnessReceipt{Claim: badText, Proof: receipt.Proof}).MarshalBinary(); !errors.Is(err, ErrInvalidFreshnessReceipt) {
		t.Fatalf("control-character backup ID error = %v", err)
	}
}

func TestFreshnessProofBindsEveryClaimFieldAndAuthorityEpoch(t *testing.T) {
	claim, privateKey, verifier := testFreshnessFixture(t, 3, 9, bbk1VersionV4, "current")
	receipt := signFreshnessReceipt(t, claim, privateKey)

	mutations := map[string]func(*FreshnessClaim){
		"authority":        func(value *FreshnessClaim) { value.AuthorityID = "account:other" },
		"authority epoch":  func(value *FreshnessClaim) { value.AuthorityKeyEpoch++ },
		"key ID":           func(value *FreshnessClaim) { value.KeyID = "other-key" },
		"backup ID":        func(value *FreshnessClaim) { value.BackupID = "backup:other" },
		"generation":       func(value *FreshnessClaim) { value.Generation++ },
		"minimum version":  func(value *FreshnessClaim) { value.MinimumEnvelopeVersion-- },
		"envelope SHA-256": func(value *FreshnessClaim) { value.EnvelopeSHA256[0] ^= 0x80 },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			changed := receipt
			mutate(&changed.Claim)
			if _, err := VerifyFreshnessReceipt(context.Background(), changed, verifier); !errors.Is(err, ErrInvalidFreshnessProof) {
				t.Fatalf("VerifyFreshnessReceipt error = %v", err)
			}
		})
	}
}

func TestAuthorizeFreshRestoreRejectsReplayEquivocationAndDowngrade(t *testing.T) {
	baseClaim, privateKey, verifier := testFreshnessFixture(t, 4, 10, bbk1VersionV4, "current")
	highWater := verifyTestReceipt(t, signFreshnessReceipt(t, baseClaim, privateKey), verifier)
	currentEnvelope := envelopeFreshness{BackupID: baseClaim.BackupID, Version: bbk1VersionV4, SHA256: baseClaim.EnvelopeSHA256}
	if err := authorizeFreshRestore(highWater, highWater, currentEnvelope, RestoreCurrentOnly); err != nil {
		t.Fatalf("identical retry rejected: %v", err)
	}

	older := baseClaim
	older.Generation--
	older.EnvelopeSHA256 = sha256.Sum256([]byte("older"))
	olderVerified := verifyTestReceipt(t, signFreshnessReceipt(t, older, privateKey), verifier)
	olderEnvelope := envelopeFreshness{BackupID: older.BackupID, Version: bbk1VersionV4, SHA256: older.EnvelopeSHA256}
	if err := authorizeFreshRestore(olderVerified, highWater, olderEnvelope, RestoreCurrentOnly); !errors.Is(err, ErrBackupReplay) {
		t.Fatalf("older generation error = %v", err)
	}
	if err := authorizeFreshRestore(olderVerified, highWater, olderEnvelope, RestoreHistoricalExplicit); err != nil {
		t.Fatalf("explicit historical restore rejected: %v", err)
	}

	equivocation := baseClaim
	equivocation.EnvelopeSHA256 = sha256.Sum256([]byte("equivocation"))
	equivocationVerified := verifyTestReceipt(t, signFreshnessReceipt(t, equivocation, privateKey), verifier)
	equivocationEnvelope := envelopeFreshness{BackupID: equivocation.BackupID, Version: bbk1VersionV4, SHA256: equivocation.EnvelopeSHA256}
	if err := authorizeFreshRestore(equivocationVerified, highWater, equivocationEnvelope, RestoreCurrentOnly); !errors.Is(err, ErrBackupEquivocation) {
		t.Fatalf("same-generation equivocation error = %v", err)
	}
	if err := authorizeFreshRestore(equivocationVerified, highWater, equivocationEnvelope, RestoreHistoricalExplicit); !errors.Is(err, ErrBackupEquivocation) {
		t.Fatalf("historical equivocation error = %v", err)
	}

	legacy := baseClaim
	legacy.Generation++
	legacy.MinimumEnvelopeVersion = bbk1VersionV3
	legacy.EnvelopeSHA256 = sha256.Sum256([]byte("legacy"))
	legacyVerified := verifyTestReceipt(t, signFreshnessReceipt(t, legacy, privateKey), verifier)
	legacyEnvelope := envelopeFreshness{BackupID: legacy.BackupID, Version: bbk1VersionV3, SHA256: legacy.EnvelopeSHA256}
	if err := authorizeFreshRestore(legacyVerified, highWater, legacyEnvelope, RestoreCurrentOnly); !errors.Is(err, ErrBackupDowngrade) {
		t.Fatalf("legacy downgrade error = %v", err)
	}
	if err := authorizeFreshRestore(legacyVerified, highWater, legacyEnvelope, RestoreHistoricalExplicit); err != nil {
		t.Fatalf("explicit legacy historical restore rejected: %v", err)
	}
}

func TestAuthorizeFreshRestoreRejectsSubstitutionAndOldKeyEpoch(t *testing.T) {
	baseClaim, privateKey, verifier := testFreshnessFixture(t, 8, 20, bbk1VersionV4, "current")
	highWater := verifyTestReceipt(t, signFreshnessReceipt(t, baseClaim, privateKey), verifier)

	wrongDigest := envelopeFreshness{BackupID: baseClaim.BackupID, Version: bbk1VersionV4, SHA256: sha256.Sum256([]byte("wrong"))}
	if err := authorizeFreshRestore(highWater, highWater, wrongDigest, RestoreHistoricalExplicit); !errors.Is(err, ErrBackupIdentity) {
		t.Fatalf("historical digest substitution error = %v", err)
	}
	wrongID := envelopeFreshness{BackupID: "backup:other", Version: bbk1VersionV4, SHA256: baseClaim.EnvelopeSHA256}
	if err := authorizeFreshRestore(highWater, highWater, wrongID, RestoreCurrentOnly); !errors.Is(err, ErrBackupIdentity) {
		t.Fatalf("backup-ID substitution error = %v", err)
	}

	oldKeyClaim := baseClaim
	oldKeyClaim.Generation++
	oldKeyClaim.AuthorityKeyEpoch--
	oldKeyClaim.EnvelopeSHA256 = sha256.Sum256([]byte("newer-old-key"))
	oldKeyVerifier := *verifier
	oldKeyVerifier.epoch--
	oldKey := verifyTestReceipt(t, signFreshnessReceipt(t, oldKeyClaim, privateKey), &oldKeyVerifier)
	oldKeyEnvelope := envelopeFreshness{BackupID: oldKeyClaim.BackupID, Version: bbk1VersionV4, SHA256: oldKeyClaim.EnvelopeSHA256}
	if err := authorizeFreshRestore(oldKey, highWater, oldKeyEnvelope, RestoreCurrentOnly); !errors.Is(err, ErrBackupDowngrade) {
		t.Fatalf("old authority-key epoch error = %v", err)
	}

	otherAuthority := baseClaim
	otherAuthority.AuthorityID = "account:other"
	otherAuthorityVerifier := *verifier
	otherAuthorityVerifier.authority = otherAuthority.AuthorityID
	other := verifyTestReceipt(t, signFreshnessReceipt(t, otherAuthority, privateKey), &otherAuthorityVerifier)
	if err := authorizeFreshRestore(other, highWater, envelopeFreshness{BackupID: otherAuthority.BackupID, Version: bbk1VersionV4, SHA256: otherAuthority.EnvelopeSHA256}, RestoreHistoricalExplicit); !errors.Is(err, ErrBackupIdentity) {
		t.Fatalf("cross-authority historical error = %v", err)
	}
}

func TestAuthorizeFreshRestoreRequiresVerifiedHighWater(t *testing.T) {
	claim, privateKey, verifier := testFreshnessFixture(t, 1, 1, bbk1VersionV4, "current")
	if _, err := VerifyAndAuthorizeFreshRestore(context.Background(), signFreshnessReceipt(t, claim, privateKey), testFreshnessStore{err: ErrFreshnessRecordNotFound}, verifier, claim.AuthorityID, claim.BackupID, bytes.NewReader([]byte("bucket-controlled"))); !errors.Is(err, ErrFreshnessStateRequired) {
		t.Fatalf("missing high-water error = %v", err)
	}
}

func TestTrustedAnchorRequiresStoreProvenanceAndExactIdentity(t *testing.T) {
	claim, privateKey, verifier := testFreshnessFixture(t, 1, 1, bbk1VersionV4, "current")
	receipt := signFreshnessReceipt(t, claim, privateKey)
	anchor, err := LoadTrustedFreshnessAnchor(context.Background(), testFreshnessStore{receipt: receipt}, claim.AuthorityID, claim.BackupID, verifier)
	if err != nil || !anchor.verified.valid {
		t.Fatalf("load trusted anchor: %#v, %v", anchor, err)
	}
	if _, err := LoadTrustedFreshnessAnchor(context.Background(), testFreshnessStore{receipt: receipt}, "account:other", claim.BackupID, verifier); !errors.Is(err, ErrFreshnessStateRequired) {
		t.Fatalf("cross-authority anchor accepted: %v", err)
	}
	if _, err := LoadTrustedFreshnessAnchor(context.Background(), testFreshnessStore{err: ErrFreshnessRecordNotFound}, claim.AuthorityID, claim.BackupID, verifier); !errors.Is(err, ErrFreshnessStateRequired) {
		t.Fatalf("missing record self-anchored: %v", err)
	}
	if _, err := LoadTrustedFreshnessAnchor(context.Background(), testFreshnessStore{err: ErrFreshnessRecordNotFound}, claim.AuthorityID, claim.BackupID, verifier); !errors.Is(err, ErrFreshnessRecordNotFound) {
		t.Fatalf("missing-record sentinel was lost: %v", err)
	}
}

func TestTrustedAnchorRejectsHostileIdentityBeforeStore(t *testing.T) {
	calls := 0
	store := testFreshnessStore{calls: &calls}
	_, _, verifier := testFreshnessFixture(t, 1, 1, bbk1VersionV4, "current")
	if _, err := LoadTrustedFreshnessAnchor(context.Background(), store, string(bytes.Repeat([]byte{'a'}, MaxFreshnessAuthorityBytes+1)), "backup", verifier); !errors.Is(err, ErrFreshnessStateRequired) {
		t.Fatalf("oversized authority error: %v", err)
	}
	if _, err := LoadTrustedFreshnessAnchor(context.Background(), store, "authority", "backup", nil); !errors.Is(err, ErrFreshnessStateRequired) {
		t.Fatalf("nil verifier error: %v", err)
	}
	if calls != 0 {
		t.Fatalf("invalid input reached external store %d times", calls)
	}
}

type cancelingFreshnessReader struct {
	cancel context.CancelFunc
	raw    []byte
	read   bool
}

func (reader *cancelingFreshnessReader) Read(buffer []byte) (int, error) {
	if reader.read {
		return 0, nil
	}
	reader.read = true
	count := copy(buffer, reader.raw)
	reader.cancel()
	return count, nil
}

func TestFreshnessEnvelopeHashingIsContextCancellable(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	reader := &cancelingFreshnessReader{cancel: cancel, raw: append(testRawEnvelopeV1(), bytes.Repeat([]byte{0x42}, 1024)...)}
	if _, _, err := inspectFreshnessEnvelope(ctx, reader); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled envelope stream error = %v", err)
	}
}

func TestValidatedFreshnessEnvelopeVersionRejectsHostileBoundaries(t *testing.T) {
	for name, version := range map[string]int{
		"negative":       -1,
		"below minimum":  int(bbk1VersionV1) - 1,
		"above maximum":  int(bbk1VersionV4) + 1,
		"uint8 overflow": 1 << 8,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := validatedFreshnessEnvelopeVersion(version); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("validatedFreshnessEnvelopeVersion(%d) error = %v, want ErrCorrupt", version, err)
			}
		})
	}

	for _, version := range []uint8{bbk1VersionV1, bbk1VersionV2, bbk1VersionV3, bbk1VersionV4} {
		got, err := validatedFreshnessEnvelopeVersion(int(version))
		if err != nil || got != version {
			t.Fatalf("validatedFreshnessEnvelopeVersion(%d) = (%d, %v)", version, got, err)
		}
	}
}

func TestVerifyAndAuthorizeFreshRestoreUsesOneTrustPolicy(t *testing.T) {
	claim, privateKey, verifier := testFreshnessFixture(t, 2, 3, bbk1VersionV1, "current")
	envelope := testRawEnvelopeV1()
	claim.EnvelopeSHA256 = sha256.Sum256(envelope)
	receipt := signFreshnessReceipt(t, claim, privateKey)
	verified, err := VerifyAndAuthorizeFreshRestore(context.Background(), receipt, testFreshnessStore{receipt: receipt}, verifier, claim.AuthorityID, claim.BackupID, bytes.NewReader(envelope))
	if err != nil {
		t.Fatal(err)
	}
	if verified.Claim() != claim {
		t.Fatalf("authorized claim = %#v, want %#v", verified.Claim(), claim)
	}
	if verifier.calls != 2 {
		t.Fatalf("proof verifier calls = %d, want 2", verifier.calls)
	}

	if _, err := VerifyAndAuthorizeFreshRestore(context.Background(), receipt, testFreshnessStore{receipt: receipt}, verifier, claim.AuthorityID, claim.BackupID, bytes.NewReader(append(envelope, 0))); !errors.Is(err, ErrBackupIdentity) {
		t.Fatalf("caller could override envelope digest: %v", err)
	}
}

func testRawEnvelopeV1() []byte {
	return []byte{'B', 'B', 'K', '1', bbk1VersionV1, 0, 1, 0x42, 0x99}
}

func TestUnprotectedHistoricalRestoreRequiresExplicitAcknowledgment(t *testing.T) {
	if _, err := AcknowledgeUnprotectedHistoricalRestore(RestoreCurrentOnly); !errors.Is(err, ErrFreshnessStateRequired) {
		t.Fatalf("normal unanchored restore error = %v", err)
	}
	authorization, err := AcknowledgeUnprotectedHistoricalRestore(RestoreHistoricalExplicit)
	if err != nil || !authorization.acknowledged {
		t.Fatalf("explicit unanchored historical restore rejected: %v", err)
	}
	if _, err := AcknowledgeUnprotectedHistoricalRestore(RestoreFreshnessMode(99)); !errors.Is(err, ErrFreshnessStateRequired) {
		t.Fatalf("unknown unanchored restore mode error = %v", err)
	}
}

func TestAnchoredHistoricalRestoreRequiresOpaqueAuthorization(t *testing.T) {
	claim, privateKey, verifier := testFreshnessFixture(t, 2, 3, bbk1VersionV1, "current")
	envelope := testRawEnvelopeV1()
	claim.EnvelopeSHA256 = sha256.Sum256(envelope)
	receipt := signFreshnessReceipt(t, claim, privateKey)
	store := testFreshnessStore{receipt: receipt}
	if _, err := VerifyAndAuthorizeHistoricalRestore(context.Background(), receipt, store, verifier, claim.AuthorityID, claim.BackupID, bytes.NewReader(envelope), UnprotectedHistoricalAuthorization{}); !errors.Is(err, ErrFreshnessStateRequired) {
		t.Fatalf("zero historical authorization accepted: %v", err)
	}
	authorization, err := AcknowledgeUnprotectedHistoricalRestore(RestoreHistoricalExplicit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyAndAuthorizeHistoricalRestore(context.Background(), receipt, store, verifier, claim.AuthorityID, claim.BackupID, bytes.NewReader(envelope), authorization); err != nil {
		t.Fatalf("explicit historical authorization rejected: %v", err)
	}
}

func testFreshnessFixture(t *testing.T, epoch, generation uint64, minimumVersion uint8, envelope string) (FreshnessClaim, ed25519.PrivateKey, *testFreshnessVerifier) {
	t.Helper()
	seed := sha256.Sum256([]byte("beamfall-core-231 deterministic receipt test key"))
	privateKey := ed25519.NewKeyFromSeed(seed[:])
	publicKey := append(ed25519.PublicKey(nil), privateKey.Public().(ed25519.PublicKey)...)
	claim := FreshnessClaim{
		AuthorityID:            "account:acct_123/server:srv_456",
		AuthorityKeyEpoch:      epoch,
		KeyID:                  "backup-freshness-ed25519-2026-01",
		BackupID:               "library:lib_789/snapshot:nightly",
		Generation:             generation,
		MinimumEnvelopeVersion: minimumVersion,
		EnvelopeSHA256:         sha256.Sum256([]byte(envelope)),
	}
	return claim, privateKey, &testFreshnessVerifier{
		authority: claim.AuthorityID,
		epoch:     claim.AuthorityKeyEpoch,
		keyID:     claim.KeyID,
		publicKey: publicKey,
	}
}

func signFreshnessReceipt(t *testing.T, claim FreshnessClaim, privateKey ed25519.PrivateKey) FreshnessReceipt {
	t.Helper()
	signingBytes, err := claim.SigningBytes()
	if err != nil {
		t.Fatal(err)
	}
	return FreshnessReceipt{Claim: claim, Proof: ed25519.Sign(privateKey, signingBytes)}
}

func verifyTestReceipt(t *testing.T, receipt FreshnessReceipt, verifier FreshnessProofVerifier) VerifiedFreshnessReceipt {
	t.Helper()
	verified, err := VerifyFreshnessReceipt(context.Background(), receipt, verifier)
	if err != nil {
		t.Fatal(err)
	}
	return verified
}

func TestFreshnessReceiptDefensiveCopies(t *testing.T) {
	claim, privateKey, verifier := testFreshnessFixture(t, 1, 1, bbk1VersionV4, "current")
	receipt := signFreshnessReceipt(t, claim, privateKey)
	verified := verifyTestReceipt(t, receipt, verifier)
	copyOne := verified.Receipt()
	copyOne.Proof[0] ^= 0xff
	copyTwo := verified.Receipt()
	if bytes.Equal(copyOne.Proof, copyTwo.Proof) {
		t.Fatal("mutating returned receipt changed verified proof")
	}
}

func TestFreshnessStateIdentityIgnoresOpaqueProofButRejectsZeroValue(t *testing.T) {
	claim, privateKey, verifier := testFreshnessFixture(t, 1, 1, bbk1VersionV4, "current")
	verified := verifyTestReceipt(t, signFreshnessReceipt(t, claim, privateKey), verifier)
	refreshedProof := verified
	refreshedProof.receipt.Proof = append([]byte(nil), verified.receipt.Proof...)
	refreshedProof.receipt.Proof[0] ^= 0x80
	if !SameFreshnessState(verified, refreshedProof) {
		t.Fatal("identical claim with refreshed opaque proof was not idempotent")
	}
	if SameFreshnessState(verified, VerifiedFreshnessReceipt{}) || (VerifiedFreshnessReceipt{}).Claim() != (FreshnessClaim{}) {
		t.Fatal("zero verified receipt was treated as authenticated")
	}
}

func FuzzParseFreshnessReceipt(f *testing.F) {
	seed := sha256.Sum256([]byte("beamfall-core-231 deterministic receipt fuzz key"))
	privateKey := ed25519.NewKeyFromSeed(seed[:])
	claim := FreshnessClaim{
		AuthorityID:            "account:fuzz/server:fuzz",
		AuthorityKeyEpoch:      1,
		KeyID:                  "fuzz-key",
		BackupID:               "backup:fuzz",
		Generation:             1,
		MinimumEnvelopeVersion: bbk1VersionV4,
		EnvelopeSHA256:         sha256.Sum256([]byte("fuzz-envelope")),
	}
	signingBytes, err := claim.SigningBytes()
	if err != nil {
		f.Fatal(err)
	}
	receipt := FreshnessReceipt{Claim: claim, Proof: ed25519.Sign(privateKey, signingBytes)}
	valid, err := receipt.MarshalBinary()
	if err != nil {
		f.Fatal(err)
	}
	f.Add(valid)
	f.Add([]byte(freshnessMagic))
	f.Add(make([]byte, MaxFreshnessReceiptBytes+1))
	f.Fuzz(func(t *testing.T, raw []byte) {
		parsed, err := ParseFreshnessReceipt(raw)
		if err != nil {
			return
		}
		canonical, err := parsed.MarshalBinary()
		if err != nil {
			t.Fatalf("parsed receipt did not remarshal: %v", err)
		}
		if !bytes.Equal(raw, canonical) {
			t.Fatal("parser accepted a non-canonical receipt")
		}
	})
}
