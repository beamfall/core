package backup

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/libencrypt"
)

// Context-bound v3/v4 envelope tests: the payload stream
// is cryptographically bound to the caller-supplied backup ID + backup-payload
// class, and the authenticated envelope version declares the expected at-rest
// format — never sniffed from the payload, never derived from paths.

func mintTestKey(t *testing.T) BackupKey {
	t.Helper()
	key, err := MintBackupKey()
	if err != nil {
		t.Fatalf("MintBackupKey: %v", err)
	}
	return key
}

func TestBackupObjectWritesV4AndRestores(t *testing.T) {
	ctx := context.Background()
	bucket := newMemBucket()
	svc := NewService(bucket)
	key := mintTestKey(t)
	want := []byte("context-bound backup payload bytes")

	if err := svc.BackupObject(ctx, key, "lib1/snap-ctx", bytes.NewReader(want)); err != nil {
		t.Fatalf("BackupObject: %v", err)
	}
	stored := bucket.rawBytes("lib1/snap-ctx")
	if len(stored) < bbk1HeaderFixed || stored[4] != bbk1VersionV4 {
		t.Fatalf("stored envelope version = %d, want v4", stored[4])
	}
	// The v4 payload is a context-bound libencrypt v2 stream (BFE2).
	body := stored[bbk1HeaderFixed+wrappedDEKV4Len:]
	if !bytes.HasPrefix(body, []byte("BFE2")) {
		t.Fatalf("v4 payload magic = %q, want context-bound BFE2 stream", body[:4])
	}

	var got bytes.Buffer
	if err := svc.Restore(ctx, key, "lib1/snap-ctx", &got); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatal("v4 restore not byte-exact")
	}
}

// TestV3RestoreRejectsSwappedBackupID: the same ciphertext presented under a
// different backup ID (a whole-object swap between bucket keys) fails before
// any plaintext is written.
func TestV3RestoreRejectsSwappedBackupID(t *testing.T) {
	ctx := context.Background()
	bucket := newMemBucket()
	svc := NewService(bucket)
	key := mintTestKey(t)

	if err := svc.BackupObjectWithPublicKey(ctx, legacyPublicKey(t, key), "snap/original", strings.NewReader("payload A")); err != nil {
		t.Fatalf("BackupObject: %v", err)
	}
	// Swap: copy the ciphertext under a different backup ID's bucket key.
	swapped := bucket.rawBytes("snap/original")
	if err := bucket.Put(ctx, bucketKey("snap/other"), bytes.NewReader(swapped)); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := svc.Restore(ctx, key, "snap/other", &out)
	if err == nil {
		t.Fatal("restore under a swapped backup ID must fail")
	}
	if out.Len() != 0 {
		t.Fatalf("swapped restore wrote %d plaintext bytes before failing", out.Len())
	}
	// The genuine ID still restores.
	if err := svc.Restore(ctx, key, "snap/original", &out); err != nil {
		t.Fatalf("genuine restore: %v", err)
	}
}

// TestV3EnvelopeVersionIsAuthenticated: flipping the (header) version byte in
// either direction fails DEK unseal — the expected at-rest format travels with
// the envelope, authenticated by the sealed-box AAD, and is never sniffed.
func TestV3EnvelopeVersionIsAuthenticated(t *testing.T) {
	ctx := context.Background()
	bucket := newMemBucket()
	svc := NewService(bucket)
	key := mintTestKey(t)

	if err := svc.BackupObjectWithPublicKey(ctx, legacyPublicKey(t, key), "snap/v3", strings.NewReader("v3 payload")); err != nil {
		t.Fatalf("BackupObject: %v", err)
	}
	publicKey := legacyPublicKey(t, key)
	if err := svc.BackupWithPublicKey(ctx, publicKey, "snap/v2", strings.NewReader("v2 payload")); err != nil {
		t.Fatalf("BackupWithPublicKey: %v", err)
	}

	flip := func(id string, version byte) []byte {
		raw := append([]byte{}, bucket.rawBytes(id)...)
		raw[4] = version
		return raw
	}
	var out bytes.Buffer
	// v3 → v2 downgrade: sealed-box AAD mismatch (and a v2 decoder would face a
	// BFE2 stream). Must fail with no plaintext.
	if _, err := InspectEnvelope(key, bytes.NewReader(flip("snap/v3", bbk1VersionV2)), &out); err == nil || out.Len() != 0 {
		t.Fatalf("v3→v2 version flip accepted (err=%v, wrote %d bytes)", err, out.Len())
	}
	// v2 → v3 upgrade forgery.
	out.Reset()
	if _, err := InspectEnvelopeWithID(key, "snap/v2", bytes.NewReader(flip("snap/v2", bbk1VersionV3)), &out); err == nil || out.Len() != 0 {
		t.Fatalf("v2→v3 version flip accepted (err=%v, wrote %d bytes)", err, out.Len())
	}
}

func TestInspectEnvelopeV3RequiresBackupID(t *testing.T) {
	ctx := context.Background()
	bucket := newMemBucket()
	svc := NewService(bucket)
	key := mintTestKey(t)

	if err := svc.BackupObjectWithPublicKey(ctx, legacyPublicKey(t, key), "snap/needs-id", strings.NewReader("payload")); err != nil {
		t.Fatalf("BackupObject: %v", err)
	}
	raw := bucket.rawBytes("snap/needs-id")

	var out bytes.Buffer
	if _, err := InspectEnvelope(key, bytes.NewReader(raw), &out); err == nil {
		t.Fatal("ID-less InspectEnvelope must refuse a v3 envelope")
	}
	info, err := InspectEnvelopeWithID(key, "snap/needs-id", bytes.NewReader(raw), &out)
	if err != nil {
		t.Fatalf("InspectEnvelopeWithID: %v", err)
	}
	if info.Version != bbk1VersionV3 || out.String() != "payload" {
		t.Fatalf("inspect = version %d payload %q", info.Version, out.String())
	}
	// A wrong backup ID fails before plaintext.
	out.Reset()
	if _, err := InspectEnvelopeWithID(key, "snap/wrong-id", bytes.NewReader(raw), &out); err == nil || out.Len() != 0 {
		t.Fatalf("wrong backup ID accepted (err=%v, wrote %d bytes)", err, out.Len())
	}
}

// TestV3WrongKeyStillFailsClosed: the classic wrong-BackupKey failure mode is
// unchanged for v3 envelopes.
func TestV3WrongKeyStillFailsClosed(t *testing.T) {
	ctx := context.Background()
	bucket := newMemBucket()
	svc := NewService(bucket)
	rightKey := mintTestKey(t)
	wrongKey := mintTestKey(t)

	if err := svc.BackupObjectWithPublicKey(ctx, legacyPublicKey(t, rightKey), "snap/keyed", strings.NewReader("secret")); err != nil {
		t.Fatalf("BackupObject: %v", err)
	}
	var out bytes.Buffer
	err := svc.Restore(ctx, wrongKey, "snap/keyed", &out)
	if !errors.Is(err, libencrypt.ErrUnwrap) || out.Len() != 0 {
		t.Fatalf("wrong key: err = %v, wrote %d bytes; want ErrUnwrap and nothing", err, out.Len())
	}
}

func TestV4RejectsAlgorithmConfusionTruncationTamperingAndSubstitution(t *testing.T) {
	ctx := context.Background()
	bucket := newMemBucket()
	svc := NewService(bucket)
	key := mintTestKey(t)
	const backupID = "snap/hybrid-adversarial"
	if err := svc.BackupObject(ctx, key, backupID, strings.NewReader("secret hybrid payload")); err != nil {
		t.Fatal(err)
	}
	original := append([]byte(nil), bucket.rawBytes(backupID)...)

	tests := []struct {
		name string
		edit func([]byte) []byte
	}{
		{name: "unknown_suite_version", edit: func(raw []byte) []byte { raw[4] = 0xff; return raw }},
		{name: "downgrade_to_v3", edit: func(raw []byte) []byte { raw[4] = bbk1VersionV3; return raw }},
		{name: "truncated_header", edit: func(raw []byte) []byte { return raw[:bbk1HeaderFixed-1] }},
		{name: "truncated_encapsulation", edit: func(raw []byte) []byte { return raw[:bbk1HeaderFixed+hybridHPKEEncLen-1] }},
		{name: "short_wrap_length", edit: func(raw []byte) []byte { raw[6]--; return raw }},
		{name: "long_wrap_length", edit: func(raw []byte) []byte { raw[6]++; return raw }},
		{name: "encapsulation_tamper", edit: func(raw []byte) []byte { raw[bbk1HeaderFixed+17] ^= 0x80; return raw }},
		{name: "wrapped_dek_tamper", edit: func(raw []byte) []byte { raw[bbk1HeaderFixed+hybridHPKEEncLen+3] ^= 0x80; return raw }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			raw := test.edit(append([]byte(nil), original...))
			if _, err := InspectEnvelopeWithID(key, backupID, bytes.NewReader(raw), &out); err == nil {
				t.Fatal("adversarial envelope was accepted")
			}
			if out.Len() != 0 {
				t.Fatalf("failed restore released %d plaintext bytes", out.Len())
			}
		})
	}

	for _, test := range []struct {
		name string
		key  BackupKey
		id   string
	}{
		{name: "recipient_substitution", key: mintTestKey(t), id: backupID},
		{name: "context_substitution", key: key, id: "snap/other"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var out bytes.Buffer
			if _, err := InspectEnvelopeWithID(test.key, test.id, bytes.NewReader(original), &out); err == nil {
				t.Fatal("substituted recipient or context was accepted")
			}
			if out.Len() != 0 {
				t.Fatalf("failed restore released %d plaintext bytes", out.Len())
			}
		})
	}
}

func TestV4EnvelopeReportsBoundSuiteAndRecipients(t *testing.T) {
	bucket := newMemBucket()
	key := mintTestKey(t)
	public := mustPublicKey(t, key)
	if err := NewService(bucket).BackupObject(context.Background(), key, "snap/metadata", strings.NewReader("payload")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	info, err := InspectEnvelopeWithID(key, "snap/metadata", bytes.NewReader(bucket.rawBytes("snap/metadata")), &out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != bbk1VersionV4 || info.WrapSuite != hybridWrapSuite ||
		info.RecipientKeyFingerprint != public.Fingerprint() ||
		info.HybridRecipientFingerprint != public.HybridFingerprint() {
		t.Fatalf("hybrid envelope metadata = %+v", info)
	}
}

func BenchmarkHybridBackupDEKWrap(b *testing.B) {
	key, err := MintBackupKey()
	if err != nil {
		b.Fatal(err)
	}
	public, err := key.PublicWrapKey()
	if err != nil {
		b.Fatal(err)
	}
	dek := bytes.Repeat([]byte{0x42}, 32)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := sealHybridDEK(public, "nas/performance-budget", dek, bbk1VersionV4); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHybridBackupRecipientDerivation(b *testing.B) {
	key, err := MintBackupKey()
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := key.PublicWrapKey(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHybridBackupDEKUnwrap(b *testing.B) {
	key, err := MintBackupKey()
	if err != nil {
		b.Fatal(err)
	}
	public, err := key.PublicWrapKey()
	if err != nil {
		b.Fatal(err)
	}
	wrapped, err := sealHybridDEK(public, "nas/performance-budget", bytes.Repeat([]byte{0x42}, 32), bbk1VersionV4)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dek, _, err := unsealHybridDEK(key, "nas/performance-budget", wrapped, bbk1VersionV4)
		if err != nil {
			b.Fatal(err)
		}
		zero(dek)
	}
}
