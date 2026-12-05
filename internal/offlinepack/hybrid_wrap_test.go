package offlinepack

import (
	"bytes"
	"context"
	"crypto/hpke"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"testing"
)

func hybridTestKey(t testing.TB, seedByte byte) hpke.PrivateKey {
	t.Helper()
	key, err := hpke.MLKEM768P256().NewPrivateKey(bytes.Repeat([]byte{seedByte}, 32))
	if err != nil {
		t.Fatalf("NewPrivateKey: %v", err)
	}
	return key
}

func hybridTestAAD(t testing.TB, public []byte) []byte {
	t.Helper()
	kid, err := HybridDeviceKID(public)
	if err != nil {
		t.Fatalf("HybridDeviceKID: %v", err)
	}
	manifest := sha256.Sum256([]byte("CORE-3809 manifest"))
	aad, err := BuildWrapAADForSuite(WrapAADFields{
		Issuer:              "https://beamfall.example",
		PackID:              "018f0000-0000-7000-8000-000000000001",
		ProfileID:           "profile-1",
		DeviceEnrollmentID:  "device-1",
		DeviceKeyThumbprint: kid,
		ManifestSHA256:      base64.RawURLEncoding.EncodeToString(manifest[:]),
		ManifestRevision:    "7",
	}, HybridWrapSuite)
	if err != nil {
		t.Fatalf("BuildWrapAADForSuite: %v", err)
	}
	return aad
}

func TestHybridWrapRoundTripAndStrictBindings(t *testing.T) {
	private := hybridTestKey(t, 0x42)
	public := private.PublicKey().Bytes()
	kid, err := HybridDeviceKID(public)
	if err != nil {
		t.Fatal(err)
	}
	aad := hybridTestAAD(t, public)
	cek := bytes.Repeat([]byte{0xa5}, 32)
	envelope, err := WrapHybridCEK(public, aad, cek)
	if err != nil {
		t.Fatalf("WrapHybridCEK: %v", err)
	}
	if got := len(envelope); got != HybridEnvelopeSize {
		t.Fatalf("envelope length = %d, want %d", got, HybridEnvelopeSize)
	}
	if err := validateStoredWrappedEnvelope(envelope); err != nil {
		t.Fatalf("stored hybrid envelope: %v", err)
	}
	digest, err := wrappedEnvelopeSHA256ForSuite(HybridWrapSuite, envelope)
	if err != nil {
		t.Fatal(err)
	}
	got, err := UnwrapHybridCEK(private, envelope, aad, kid, digest)
	if err != nil {
		t.Fatalf("UnwrapHybridCEK: %v", err)
	}
	if !bytes.Equal(got, cek) {
		t.Fatal("unwrapped CEK differs")
	}

	t.Run("replay context", func(t *testing.T) {
		changed := append([]byte(nil), aad...)
		changed[len(changed)-1] = '8'
		if _, err := UnwrapHybridCEK(private, envelope, changed, kid, digest); err == nil {
			t.Fatal("accepted envelope in a different manifest revision context")
		}
	})
	t.Run("suite substitution", func(t *testing.T) {
		changed := append([]byte(nil), aad...)
		suiteOffset := len("BFOP-aad-v2\x00") + len(hybridBFKWPrefix) + 4
		changed[suiteOffset] ^= 1
		if _, err := UnwrapHybridCEK(private, envelope, changed, kid, digest); err == nil {
			t.Fatal("accepted substituted AAD suite")
		}
	})
	t.Run("substituted private key", func(t *testing.T) {
		if _, err := UnwrapHybridCEK(hybridTestKey(t, 0x43), envelope, aad, kid, digest); err == nil {
			t.Fatal("accepted substituted private key")
		}
	})
	t.Run("downgrade prefix", func(t *testing.T) {
		changed := append([]byte(nil), envelope...)
		copy(changed, bfkwPrefix[:])
		if _, err := UnwrapHybridCEK(private, changed, aad, kid, digest); err == nil {
			t.Fatal("accepted downgraded envelope prefix")
		}
	})
	t.Run("malformed sizes", func(t *testing.T) {
		for _, changed := range [][]byte{envelope[:len(envelope)-1], append(append([]byte(nil), envelope...), 0)} {
			if _, err := UnwrapHybridCEK(private, changed, aad, kid, digest); err == nil {
				t.Fatal("accepted malformed envelope size")
			}
		}
	})
	t.Run("digest substitution", func(t *testing.T) {
		wrong := sha256.Sum256([]byte("not this envelope"))
		if _, err := UnwrapHybridCEK(private, envelope, aad, kid, base64.RawURLEncoding.EncodeToString(wrong[:])); err == nil {
			t.Fatal("accepted substituted envelope digest")
		}
	})
}

func TestHybridCapabilitySelectionFailsClosed(t *testing.T) {
	private := hybridTestKey(t, 0x31)
	public := private.PublicKey().Bytes()
	classical := public[len(public)-65:]

	suite, kid, err := selectWrapRecipient(BuildPackRequest{
		DevicePublicKey: classical, WrapSuite: HybridWrapSuite, HybridDevicePublicKey: public,
	})
	if err != nil || suite != HybridWrapSuite || kid == "" {
		t.Fatalf("hybrid selection = %q, %q, %v", suite, kid, err)
	}

	tests := map[string]BuildPackRequest{
		"unknown suite":             {DevicePublicKey: classical, WrapSuite: "BFOP-future"},
		"non-exact suite":           {DevicePublicKey: classical, WrapSuite: " " + HybridWrapSuite},
		"missing hybrid key":        {DevicePublicKey: classical, WrapSuite: HybridWrapSuite},
		"malformed hybrid key size": {DevicePublicKey: classical, WrapSuite: HybridWrapSuite, HybridDevicePublicKey: public[:len(public)-1]},
		"malformed hybrid key bytes": {
			DevicePublicKey: classical, WrapSuite: HybridWrapSuite,
			HybridDevicePublicKey: make([]byte, HybridRecipientPublicKeySize),
		},
		"mixed implicit legacy fields": {DevicePublicKey: classical, HybridDevicePublicKey: public},
		"mixed explicit legacy fields": {DevicePublicKey: classical, WrapSuite: WrapSuite, HybridDevicePublicKey: public},
		"substituted classical component": {
			DevicePublicKey: hybridTestKey(t, 0x32).PublicKey().Bytes()[HybridRecipientPublicKeySize-65:],
			WrapSuite:       HybridWrapSuite, HybridDevicePublicKey: public,
		},
	}
	for name, req := range tests {
		t.Run(name, func(t *testing.T) {
			if _, _, err := selectWrapRecipient(req); err == nil {
				t.Fatal("capability selection did not fail closed")
			}
		})
	}
}

func TestHybridManifestDispatchRejectsSuiteConfusion(t *testing.T) {
	private := hybridTestKey(t, 0x61)
	public := private.PublicKey().Bytes()
	kid, err := HybridDeviceKID(public)
	if err != nil {
		t.Fatal(err)
	}
	item := ManifestItem{MediaID: "media-1", Size: 128, SHA256: digestText("media")}
	binding := ManifestBinding{
		V: 1, Iss: "spki-sha256(test)", Aud: OfflinePackAudience, PackID: "pack-1",
		ProfileID: "profile-1", LibraryIDs: []string{"library-1"},
		DeviceEnrollmentID: "device-1", DeviceKeyThumbprint: kid,
		ManifestRevision: 1, PackExpiresAt: 2_000_000_000, Items: []ManifestItem{item},
		WrapSuite: HybridWrapSuite,
	}
	manifestDigest, err := ManifestSHA256(binding)
	if err != nil {
		t.Fatal(err)
	}
	aad, err := BuildWrapAADForSuite(WrapAADFields{
		Issuer: binding.Iss, PackID: binding.PackID, ProfileID: binding.ProfileID,
		DeviceEnrollmentID: binding.DeviceEnrollmentID, DeviceKeyThumbprint: kid,
		ManifestSHA256: manifestDigest, ManifestRevision: "1",
	}, HybridWrapSuite)
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := WrapHybridCEK(public, aad, bytes.Repeat([]byte{0x62}, 32))
	if err != nil {
		t.Fatal(err)
	}
	envelopeDigest, err := wrappedEnvelopeSHA256ForSuite(HybridWrapSuite, envelope)
	if err != nil {
		t.Fatal(err)
	}
	claims := ManifestClaims{
		V: binding.V, Iss: binding.Iss, Aud: binding.Aud, PackID: binding.PackID,
		ProfileID: binding.ProfileID, LibraryIDs: binding.LibraryIDs,
		DeviceEnrollmentID: binding.DeviceEnrollmentID, DeviceKeyThumbprint: kid,
		ManifestRevision: binding.ManifestRevision, ManifestSHA256: manifestDigest,
		GrantScopeSHA256: digestText("grant"), PackExpiresAt: binding.PackExpiresAt,
		Items: binding.Items, Wrap: ManifestWrap{
			Suite: HybridWrapSuite, DeviceKID: kid,
			Envelope: base64.RawURLEncoding.EncodeToString(envelope), EnvelopeSHA256: envelopeDigest,
		},
	}
	if err := ValidateManifestClaims(claims); err != nil {
		t.Fatalf("ValidateManifestClaims: %v", err)
	}
	claims.Wrap.Suite = WrapSuite
	if err := ValidateManifestClaims(claims); err == nil {
		t.Fatal("accepted hybrid envelope labeled as the legacy suite")
	}
}

func TestHybridBuildCapabilityAndIdempotency(t *testing.T) {
	svc, authService, _, _ := newFixture(t)
	scope := scopeFor(t, authService, "session-default")
	private := hybridTestKey(t, 0x71)
	public := private.PublicKey().Bytes()
	classical := public[len(public)-65:]
	request := BuildPackRequest{
		TargetKind: TargetKindMedia, TargetRef: "media-alpha",
		DevicePublicKey: classical, DeviceAttestation: []byte("attested"),
		WrapSuite: HybridWrapSuite, HybridDevicePublicKey: public,
	}
	pack, err := svc.BuildPack(context.Background(), scope, request)
	if err != nil {
		t.Fatalf("BuildPack: %v", err)
	}
	kid, err := HybridDeviceKID(public)
	if err != nil {
		t.Fatal(err)
	}
	if pack.DeviceKeyThumbprint != kid || len(pack.WrappedCEK) != HybridEnvelopeSize {
		t.Fatalf("hybrid pack binding = %q / %d bytes", pack.DeviceKeyThumbprint, len(pack.WrappedCEK))
	}
	aad, err := BuildWrapAADForSuite(WrapAADFields{
		Issuer: svc.authority.Issuer(), PackID: string(pack.ID), ProfileID: string(scope.ProfileID),
		DeviceEnrollmentID: string(scope.DeviceID), DeviceKeyThumbprint: kid,
		ManifestSHA256: pack.ManifestSHA256, ManifestRevision: "1",
	}, HybridWrapSuite)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := wrappedEnvelopeSHA256ForSuite(HybridWrapSuite, pack.WrappedCEK)
	if err != nil {
		t.Fatal(err)
	}
	if cek, err := UnwrapHybridCEK(private, pack.WrappedCEK, aad, kid, digest); err != nil || len(cek) != 32 {
		t.Fatalf("UnwrapHybridCEK = %d bytes, %v", len(cek), err)
	}

	request.PackID = pack.ID
	request.WrapSuite = WrapSuite
	request.HybridDevicePublicKey = nil
	if _, err := svc.BuildPack(context.Background(), scope, request); err == nil {
		t.Fatal("existing hybrid pack silently downgraded for an idempotent legacy request")
	}
}

func TestHybridWireBudgets(t *testing.T) {
	if HybridRecipientPublicKeySize != 1249 || HybridHPKEEncapsulationSize != 1153 || HybridHPKECiphertextSize != 1201 || HybridEnvelopeSize != 1241 {
		t.Fatal("hybrid wire size changed; update the cross-language protocol explicitly")
	}
	if HybridEnvelopeEncodedSize > 2048 {
		t.Fatalf("encoded hybrid envelope exceeds 2 KiB budget: %d", HybridEnvelopeEncodedSize)
	}
}

func TestHybridDecoderRejectsUnknownAlgorithmsAndMixedVersions(t *testing.T) {
	encoded := base64.RawURLEncoding.EncodeToString(make([]byte, HybridEnvelopeSize))
	if _, err := DecodeWrappedEnvelopeForSuite("BFOP-unknown", encoded); err == nil {
		t.Fatal("accepted unknown wrap algorithm")
	}
	legacy := append([]byte(nil), bfkwPrefix[:]...)
	legacy = append(legacy, make([]byte, WrappedEnvelopeSize-len(legacy))...)
	legacyEncoded := base64.RawURLEncoding.EncodeToString(legacy)
	if _, err := DecodeWrappedEnvelopeForSuite(HybridWrapSuite, legacyEncoded); err == nil {
		t.Fatal("accepted legacy envelope as hybrid")
	}
}

func TestHybridGoldenVector(t *testing.T) {
	var vector struct {
		Suite              string            `json:"suite"`
		KEMID              string            `json:"kem_id"`
		KDFID              string            `json:"kdf_id"`
		AEADID             string            `json:"aead_id"`
		PrivateSeed        string            `json:"private_seed"`
		RecipientPublicKey string            `json:"recipient_public_key"`
		DeviceKID          string            `json:"device_kid"`
		AADFields          map[string]string `json:"aad_fields"`
		AAD                string            `json:"aad"`
		CEK                string            `json:"cek"`
		Envelope           string            `json:"envelope"`
		EnvelopeSHA256     string            `json:"envelope_sha256"`
	}
	raw, err := os.ReadFile("testdata/hybrid_wrap_v2.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &vector); err != nil {
		t.Fatal(err)
	}
	if vector.Suite != HybridWrapSuite || vector.KEMID != "0x0050" || vector.KDFID != "0x0001" || vector.AEADID != "0x0002" {
		t.Fatalf("unexpected vector suite identifiers: %+v", vector)
	}
	decode := func(name, encoded string) []byte {
		t.Helper()
		value, err := strictBase64URL.DecodeString(encoded)
		if err != nil || strictBase64URL.EncodeToString(value) != encoded {
			t.Fatalf("%s is not canonical base64url", name)
		}
		return value
	}
	seed := decode("private_seed", vector.PrivateSeed)
	private, err := hpke.MLKEM768P256().NewPrivateKey(seed)
	if err != nil {
		t.Fatal(err)
	}
	public := decode("recipient_public_key", vector.RecipientPublicKey)
	if !bytes.Equal(private.PublicKey().Bytes(), public) {
		t.Fatal("golden recipient public key does not match private seed")
	}
	kid, err := HybridDeviceKID(public)
	if err != nil || kid != vector.DeviceKID {
		t.Fatalf("golden device KID = %q, %v", kid, err)
	}
	aad, err := BuildWrapAADForSuite(WrapAADFields{
		Issuer: vector.AADFields["issuer"], PackID: vector.AADFields["pack_id"],
		ProfileID: vector.AADFields["profile_id"], DeviceEnrollmentID: vector.AADFields["device_enrollment_id"],
		DeviceKeyThumbprint: vector.AADFields["device_key_thumbprint"],
		ManifestSHA256:      vector.AADFields["manifest_sha256"], ManifestRevision: vector.AADFields["manifest_revision"],
	}, vector.Suite)
	if err != nil || !bytes.Equal(aad, decode("aad", vector.AAD)) {
		t.Fatalf("golden AAD mismatch: %v", err)
	}
	envelope := decode("envelope", vector.Envelope)
	cek, err := UnwrapHybridCEK(private, envelope, aad, vector.DeviceKID, vector.EnvelopeSHA256)
	if err != nil {
		t.Fatalf("golden unwrap: %v", err)
	}
	if !bytes.Equal(cek, decode("cek", vector.CEK)) {
		t.Fatal("golden CEK mismatch")
	}
}

func BenchmarkHybridWrap(b *testing.B) {
	private := hybridTestKey(b, 0x55)
	public := private.PublicKey().Bytes()
	aad := hybridTestAAD(b, public)
	cek := bytes.Repeat([]byte{0x5a}, 32)
	b.ReportAllocs()
	b.SetBytes(int64(len(cek)))
	for b.Loop() {
		if _, err := WrapHybridCEK(public, aad, cek); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkHybridUnwrap(b *testing.B) {
	private := hybridTestKey(b, 0x56)
	public := private.PublicKey().Bytes()
	kid, err := HybridDeviceKID(public)
	if err != nil {
		b.Fatal(err)
	}
	aad := hybridTestAAD(b, public)
	envelope, err := WrapHybridCEK(public, aad, bytes.Repeat([]byte{0x5b}, 32))
	if err != nil {
		b.Fatal(err)
	}
	digest, err := wrappedEnvelopeSHA256ForSuite(HybridWrapSuite, envelope)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(32)
	for b.Loop() {
		if _, err := UnwrapHybridCEK(private, envelope, aad, kid, digest); err != nil {
			b.Fatal(err)
		}
	}
}
