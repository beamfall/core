package backup

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/libencrypt"
)

// Context-bound v3/v4 envelope tests: the payload stream
// is cryptographically bound to the caller-supplied backup ID + backup-payload
// class, and the authenticated envelope version declares the expected at-rest
// format — never sniffed from the payload, never derived from paths.

func mintTestKey(t testing.TB) BackupKey {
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

func TestBackupEnvelopeGoldenVectors(t *testing.T) {
	rawKey := bytes.Repeat([]byte{0x38}, 32)
	recoveryKey, err := libencrypt.RecoveryKeyFromBytes(rawKey)
	if err != nil {
		t.Fatal(err)
	}
	key := BackupKey{rk: recoveryKey}
	const backupID = "golden/cross-version"
	plaintext := []byte("Beamfall BBK1 deterministic cross-version golden payload\n")
	vectors := []struct {
		version byte
		length  int
		encoded string
	}{
		{bbk1VersionV1, 165, "QkJLMQEAPAEBAQEBAQEBAQEBAdSgb1MwlGrJffe3YQKn2itSuYij4ymVC8cFo3EN0uv3mo1n/2kLgnmjEASRAqbTvEJGRTEBAAEAAAAAAFUBAQEBAQEBAQEBAQHwHNv3D5Zpn8rnTdafHCrMaVEcaTiRMhH5ZO9ey4DKX17ZoBxQ625jCr+JeeYs68iUWlwqOSq1Z2iBr7mHzS6J7hzVDwKRmd4O"},
		{bbk1VersionV2, 197, "QkJLMQIAXDBr6UdlNL90C15jO2T1+JqONfI7ac927tyVr+ZY3PNUAgICAgICAgICAgICh4eg1Iuv3/C7ZBvAilbNaxV4jf7mmxTMo/T835j6VT7H6rczXutRHLMMSXBwDHJbQkZFMQEAAQAAAAAAVQICAgICAgICAgICAiqhD+j0jBczlAB290Pxdb3qvAjfh4z8CWiht1h/xrBaiK5v3kpzL+WVnsBZ7+KNMltbWHmu2LkbRoJ1y/sC0QUHat0XRaS6e/Q="},
		{bbk1VersionV3, 217, "QkJLMQMAXALf8BfwzVV08F/7OVTMKMUt9zag6n2r7mZqoGdN2LNxAwMDAwMDAwMDAwMD2VpaRPtvQ932FqoP+grK+YlPYxMxRNfcvua0HXFbzK0P4LPDP2ImnyJYcnHEOeQfQkZFMgIAAQAAAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMDAwMAAABJVAmgcPMJ8Xadz1Quodx5EA9TZgWNJwtGhFlHUX/+S2AgtL52AzhSTBwHWRcADuVxRPKHN1MYWk2L5djOVc4BXWehquGjGf0Jdg=="},
		{bbk1VersionV4, 1293, "QkJLMQQEkKHME4td7cKoBZ09QkdRpkkQPErj8wP+HZqF7vU6m8sA40XyBON3fbgGVxeLpF2lZGnOD6gET+MivndYWK+PwCSXKZHRCAyYSN717szZqgwckOifS0CeF+10MZ7HDwiIqnAnRMflaGWmsjrG18uoaRqv8bYpi2otA/Ct+OeMenIW4p3fqOMAQHU4FvzeRwr/dzgOnGpZZYBp3dbtSCgX2lKBTWVPUz9yqDyVuTpWFGmAOICt0N8HllmiitoxN1l8k6VAoNjIPVan0WkmxIZBic83Zvd59i4hnPn2quO3KZuGDJXI59FgKjBVyIozygrbU0wPjcUYkVSDbTMBZskLibeff/InbAUj9jk/755UkzDyHs7wM6Mv5nMaycQncMctaOFdn09tc97FUgjVQbwFJ44JYgIKZ64LIjKr7ZEksK2XPcXScUFVMAh4HHdeOFLF3Gh99MJS/CcgxsW0yvMNrmQGNlLLgGNUBsNCbZcj/sO87UhW7daWBxYPYlcfcPxLKipGAOHRkcgTavJ8XJa/SIyaRjku+THbEuzPqqI0qMLgO2u+lA9jIuLWtlgvgaeE2LFGYiqo6X5zx3EpgBY3pOh5ve0zh80FSEBJK1+P94WaUMXBlAvSqUIsp8AJYiDdrhmHwVgCa9tOKeyeMOkeBU2DR2ftKxnBY3CVO9ArCHHE0cMTdxXRcmabghinDNLLoK1xJ1+5tJos53vHjp0Le3vtnYo1E5SVdVVs5PLVkxlIN4yyDk6x8HhljBvzbi7j126ib2WlT1s1V0guGiE117ghh5aec9hY8WIWfwwHiLKVmjLXMb+2SGOt0A9WdyQmmlHwbvtCNDqOXQ9h1X19hsZH31oj6mRxdrbOPiCEplUquyWlMKNZ+xwpIThVCLxdLaUCoaSeR1zEPzKykJZDx8nRUD5QD/2w7mrLje70iZn8zDFiUjWQLgkhSX86QB4SW/mw977MtHRMYtPF0yZRI0sr0mbtiWZBOp6D/947FVUrZyaTPe9grA7LLuTOOkGBouAPHpVLr/II2xdqd6EOOO7an8zTC7Opp9rWvJ/iQFE/D3bnOl6oZwEqzq/GMQbcDhzglmOLTbwOjesdY7kdBCunUUvSdlR6Eje+8QyIjh9w+ttRBxVurrDwzsVPU/k899avfCGZGz6wpwf33KkHVTwgMWFMRf1U7j9PbRx+xICOW2jFce5EJv+C2xRfyXT0e7dy5RWuzHDv+qpglFR76lKWZUypuiCeIBkKz2o7ALrXpL/y/jUZmnR3zUIDC/N9d2UYDgp1/tikYQc1/L6Xl6rnMOV8sEk4BqFVOxgCnVYlohzSq7SYv+Iau6L4JKIwHgmDwGu0O5SPT2/DOTcJsI3pXOpBbVuFceUPu3gc2gY0dD2tH/dZpQBieXWUwI0FXwJmbKX/LXGLONF5hJkwb6p06EV34w/urCZNHenXMSzvVkaMAj3Mh5KawibAtsml7BJI27t8445Fuycpo97oHQy4wq9La9OQz3r5+kYoKbh5v/I+epBfHn7/HvbYF7e87vVnF+zO/HUBoyBF6JQ2KY9CRkUyAgABAAAEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAAAAEnaC/szk+vQtltguxuSyDwfUfH7GkKr+f8ci/lZuvQ11gk8ph3oklbUE77QC6WE/y8jwkCTwlma/wjYrfLH2PXaLZPOvERlMN7S"},
	}

	for _, vector := range vectors {
		envelope, err := base64.StdEncoding.DecodeString(vector.encoded)
		if err != nil {
			t.Fatalf("decode v%d golden: %v", vector.version, err)
		}
		if len(envelope) != vector.length || len(envelope) < bbk1HeaderFixed || envelope[4] != vector.version {
			t.Fatalf("v%d golden framing = length %d header %x", vector.version, len(envelope), envelope[:min(len(envelope), bbk1HeaderFixed)])
		}
		var restored bytes.Buffer
		if vector.version <= bbk1VersionV2 {
			_, err = InspectEnvelope(key, bytes.NewReader(envelope), &restored)
		} else {
			_, err = InspectEnvelopeWithID(key, backupID, bytes.NewReader(envelope), &restored)
		}
		if err != nil || !bytes.Equal(restored.Bytes(), plaintext) {
			t.Fatalf("restore v%d golden: payload %q, err %v", vector.version, restored.Bytes(), err)
		}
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
