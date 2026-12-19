package wrapvectors

// Hybrid (BFKW v2) conformance corpus for CORE-4781. Clients keep the attested
// hardware P-256 key and add a separate ML-KEM-768 key, so they cannot replay
// Go's 32-byte seed expansion. The corpus therefore publishes both expanded
// halves next to the seed and pins every reject case as a deterministic
// mutation of the frozen golden wrap in
// internal/offlinepack/testdata/hybrid_wrap_v2.json. Like the v1 corpus, it
// does not import internal/offlinepack.

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/mlkem"
	"crypto/sha256"
	"crypto/sha3"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

const (
	HybridArtifactName    = "beamfall.offline-pack-hybrid-wrap-vectors"
	HybridArtifactVersion = "2.0.0"
	HybridSuite           = "BFOP-HPKE-MLKEM768-P256-HKDF-SHA256-A256GCM-v2"
	HybridVectorCount     = 14
	HybridContract        = "ADR-0208 Amendment (CORE-3809 hybrid wrap, CORE-4781)"

	hybridKEMID  = "0x0050"
	hybridKDFID  = "0x0001"
	hybridAEADID = "0x0002"

	hybridPublicKeySize    = mlkem.EncapsulationKeySize768 + 65
	hybridEncapsulatedSize = mlkem.CiphertextSize768 + 65
	hybridEnvelopeSize     = 8 + 32 + hybridEncapsulatedSize + 32 + 16
)

var (
	hybridPrefix       = []byte{0x42, 0x46, 0x4b, 0x57, 0x02, 0x01, 0x00, 0x00}
	legacyPrefix       = []byte{0x42, 0x46, 0x4b, 0x57, 0x01, 0x01, 0x00, 0x00}
	hybridKIDLabel     = []byte("BFOP-devkey-v2\x00")
	hybridAADHeader    = []byte("BFOP-aad-v2\x00")
	legacyAADHeader    = []byte("BFOP-aad-v1\x00")
	hybridCrossKeySeed = bytes.Repeat([]byte{0x43}, 32)
)

// HybridCorpus is the published v2 artifact. Vectors carry only fields and
// lists: there is no ephemeral-key transcript because HPKE encapsulation is
// randomized and the golden wrap is frozen.
type HybridCorpus struct {
	SchemaVersion   int            `json:"schema_version"`
	Artifact        string         `json:"artifact"`
	ArtifactVersion string         `json:"artifact_version"`
	Contract        string         `json:"contract"`
	Suite           string         `json:"suite"`
	KEMID           string         `json:"kem_id"`
	KDFID           string         `json:"kdf_id"`
	AEADID          string         `json:"aead_id"`
	Vectors         []HybridVector `json:"vectors"`
}

type HybridVector struct {
	ID          string              `json:"id"`
	Description string              `json:"description"`
	Expected    string              `json:"expected"`
	Fields      map[string]string   `json:"fields,omitempty"`
	Lists       map[string][]string `json:"lists,omitempty"`
}

// HybridGolden is the frozen producer vector (base64url fields).
type HybridGolden struct {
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

var hybridAADFieldOrder = []string{
	"issuer", "pack_id", "profile_id", "device_enrollment_id",
	"device_key_thumbprint", "manifest_sha256", "manifest_revision",
}

// hybridVectorSemantics pins each vector's meaning and, for list vectors,
// how many cases it carries, so a generator regression cannot silently drop
// rejection coverage.
var hybridVectorSemantics = []struct {
	description, expected string
	cases                 int
}{
	{"golden hybrid unwrap with split ML-KEM-768 and P-256 private keys", "accept", 0},
	{"hybrid device_kid preimage, label and suite binding", "accept", 0},
	{"AAD_wrap v2 golden bytes", "accept", 0},
	{"suite and each of the seven AAD_wrap v2 fields perturbed", "reject", 8},
	{"hybrid BFKW envelope wrong length", "reject", 2},
	{"hybrid BFKW version, suite, flags or magic altered", "reject", 5},
	{"hybrid wrapped CEK tag tamper", "reject", 2},
	{"ML-KEM-768 ciphertext tamper", "reject", 2},
	{"invalid or altered P-256 encapsulation point", "reject", 2},
	{"hybrid BFKW envelope digest mismatch", "reject", 0},
	{"hybrid envelope device_kid mismatch", "reject", 2},
	{"cross-device hybrid unwrap", "reject", 0},
	{"hybrid P-256 half differs from the attested device key", "reject", 0},
	{"legacy v1 AAD_wrap presented with a hybrid envelope", "reject", 0},
}

type hybridKeyHalves struct {
	seed, mlkemSeed, p256Scalar, public []byte
	private                             hpke.PrivateKey
}

// expandHybridSeed reproduces crypto/hpke's MLKEM768-P256 NewPrivateKey: the
// SHAKE256 stream yields the 64-byte ML-KEM seed, then 32-byte P-256 scalar
// candidates until one is valid. The halves are rebuilt through
// NewHybridPrivateKey, the split-key path clients use.
func expandHybridSeed(seed []byte) (hybridKeyHalves, error) {
	stream := sha3.NewSHAKE256()
	_, _ = stream.Write(seed)
	mlkemSeed := make([]byte, mlkem.SeedSize)
	_, _ = stream.Read(mlkemSeed)
	var scalar []byte
	var classical *ecdh.PrivateKey
	for range 64 {
		candidate := make([]byte, 32)
		_, _ = stream.Read(candidate)
		if key, err := ecdh.P256().NewPrivateKey(candidate); err == nil {
			scalar, classical = candidate, key
			break
		}
	}
	if classical == nil {
		return hybridKeyHalves{}, errors.New("no valid P-256 scalar in SHAKE256 stream")
	}
	pq, err := mlkem.NewDecapsulationKey768(mlkemSeed)
	if err != nil {
		return hybridKeyHalves{}, err
	}
	split, err := hpke.NewHybridPrivateKey(pq, classical)
	if err != nil {
		return hybridKeyHalves{}, err
	}
	reference, err := hpke.MLKEM768P256().NewPrivateKey(seed)
	if err != nil {
		return hybridKeyHalves{}, err
	}
	public := split.PublicKey().Bytes()
	if !bytes.Equal(public, reference.PublicKey().Bytes()) {
		return hybridKeyHalves{}, errors.New("split-key public key differs from seed-derived key")
	}
	return hybridKeyHalves{seed: seed, mlkemSeed: mlkemSeed, p256Scalar: scalar, public: public, private: split}, nil
}

func hybridKID(public []byte) []byte {
	h := sha256.New()
	_, _ = h.Write(hybridKIDLabel)
	_, _ = h.Write([]byte(HybridSuite))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(public)
	return h.Sum(nil)
}

func hybridAAD(header, prefix []byte, values []string) []byte {
	out := append(append([]byte{}, header...), prefix...)
	for _, value := range values {
		out = binary.BigEndian.AppendUint32(out, uint32(len(value))) //nolint:gosec // fixture values are short
		out = append(out, value...)
	}
	return out
}

func hybridAADValues(fields map[string]string) []string {
	values := []string{HybridSuite}
	for _, name := range hybridAADFieldOrder {
		values = append(values, fields[name])
	}
	return values
}

func hybridInfo(kid, aad []byte) []byte {
	info := append([]byte(HybridSuite), 0)
	info = append(info, kid...)
	info = append(info, 0)
	return append(info, aad...)
}

// hybridUnwrap is the reference verifier: strict layout, digest, KID binding,
// then HPKE base-mode open.
func hybridUnwrap(private hpke.PrivateKey, envelope, aad []byte, expectedKID, expectedDigest string) ([]byte, error) {
	if len(envelope) != hybridEnvelopeSize || !bytes.Equal(envelope[:8], hybridPrefix) {
		return nil, errors.New("invalid hybrid BFKW layout")
	}
	sum := sha256.Sum256(envelope)
	if base64.RawURLEncoding.EncodeToString(sum[:]) != expectedDigest {
		return nil, errors.New("hybrid BFKW digest mismatch")
	}
	if !bytes.HasPrefix(aad, append(append([]byte{}, hybridAADHeader...), hybridPrefix...)) {
		return nil, errors.New("hybrid AAD_wrap header mismatch")
	}
	values, err := parseHybridAADValues(aad)
	if err != nil {
		return nil, err
	}
	kid := hybridKID(private.PublicKey().Bytes())
	if values[0] != HybridSuite || values[5] != expectedKID ||
		base64.RawURLEncoding.EncodeToString(kid) != expectedKID || !bytes.Equal(envelope[8:40], kid) {
		return nil, errors.New("hybrid device_kid mismatch")
	}
	recipient, err := hpke.NewRecipient(envelope[40:40+hybridEncapsulatedSize], private, hpke.HKDFSHA256(), hpke.AES256GCM(), hybridInfo(kid, aad))
	if err != nil {
		return nil, err
	}
	cek, err := recipient.Open(aad, envelope[40+hybridEncapsulatedSize:])
	if err != nil || len(cek) != 32 {
		return nil, errors.New("hybrid BFKW authentication failed")
	}
	return cek, nil
}

func parseHybridAADValues(aad []byte) ([]string, error) {
	offset := len(hybridAADHeader) + len(hybridPrefix)
	values := make([]string, 0, 8)
	for range 8 {
		if offset+4 > len(aad) {
			return nil, errors.New("truncated hybrid AAD_wrap")
		}
		size := int(binary.BigEndian.Uint32(aad[offset:]))
		offset += 4
		if size == 0 || size > 4096 || offset+size > len(aad) {
			return nil, errors.New("invalid hybrid AAD_wrap field length")
		}
		values = append(values, string(aad[offset:offset+size]))
		offset += size
	}
	if offset != len(aad) {
		return nil, errors.New("trailing hybrid AAD_wrap bytes")
	}
	return values, nil
}

func decodeB64(name, encoded string) ([]byte, error) {
	value, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || base64.RawURLEncoding.EncodeToString(value) != encoded {
		return nil, fmt.Errorf("%s is not canonical base64url", name)
	}
	return value, nil
}

func digestB64(value []byte) string {
	sum := sha256.Sum256(value)
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func flipped(value []byte, index int) []byte {
	out := bytes.Clone(value)
	out[index] ^= 0x01
	return out
}

// GenerateHybrid derives the v2 corpus from the frozen golden vector.
func GenerateHybrid(goldenJSON []byte) ([]byte, error) {
	var golden HybridGolden
	decoder := json.NewDecoder(bytes.NewReader(goldenJSON))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&golden); err != nil {
		return nil, fmt.Errorf("decode golden: %w", err)
	}
	if golden.Suite != HybridSuite || golden.KEMID != hybridKEMID || golden.KDFID != hybridKDFID || golden.AEADID != hybridAEADID {
		return nil, errors.New("golden suite identifiers changed")
	}
	seed, err := decodeB64("private_seed", golden.PrivateSeed)
	if err != nil {
		return nil, err
	}
	primary, err := expandHybridSeed(seed)
	if err != nil {
		return nil, err
	}
	cross, err := expandHybridSeed(hybridCrossKeySeed)
	if err != nil {
		return nil, err
	}
	public, err := decodeB64("recipient_public_key", golden.RecipientPublicKey)
	if err != nil || !bytes.Equal(public, primary.public) {
		return nil, errors.New("golden recipient public key does not match seed")
	}
	kid := hybridKID(public)
	if base64.RawURLEncoding.EncodeToString(kid) != golden.DeviceKID || golden.AADFields["device_key_thumbprint"] != golden.DeviceKID {
		return nil, errors.New("golden device_kid mismatch")
	}
	aad := hybridAAD(hybridAADHeader, hybridPrefix, hybridAADValues(golden.AADFields))
	goldenAAD, err := decodeB64("aad", golden.AAD)
	if err != nil || !bytes.Equal(aad, goldenAAD) {
		return nil, errors.New("golden AAD mismatch")
	}
	envelope, err := decodeB64("envelope", golden.Envelope)
	if err != nil {
		return nil, err
	}
	cek, err := decodeB64("cek", golden.CEK)
	if err != nil {
		return nil, err
	}
	got, err := hybridUnwrap(primary.private, envelope, aad, golden.DeviceKID, golden.EnvelopeSHA256)
	if err != nil || !bytes.Equal(got, cek) {
		return nil, fmt.Errorf("golden unwrap failed: %v", err)
	}

	base := map[string]string{
		"recipient_mlkem768_seed_hex":       hex.EncodeToString(primary.mlkemSeed),
		"recipient_p256_private_scalar_hex": hex.EncodeToString(primary.p256Scalar),
		"recipient_public_key_hex":          hex.EncodeToString(public),
		"device_kid":                        golden.DeviceKID,
		"aad_wrap_hex":                      hex.EncodeToString(aad),
		"envelope_hex":                      hex.EncodeToString(envelope),
		"envelope_sha256_base64url":         golden.EnvelopeSHA256,
	}
	withBase := func(extra map[string]string) map[string]string {
		out := map[string]string{}
		for k, v := range base {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	tampered := func(mutate func([]byte) []byte) (string, string) {
		value := mutate(envelope)
		return hex.EncodeToString(value), digestB64(value)
	}
	mutations := func(mutators ...func([]byte) []byte) map[string][]string {
		lists := map[string][]string{}
		for _, mutate := range mutators {
			env, sum := tampered(mutate)
			lists["envelope_hex"] = append(lists["envelope_hex"], env)
			lists["envelope_sha256_base64url"] = append(lists["envelope_sha256_base64url"], sum)
		}
		return lists
	}
	byteAt := func(index int) func([]byte) []byte {
		return func(value []byte) []byte { return flipped(value, index) }
	}

	perturbedAADs := []string{}
	values := hybridAADValues(golden.AADFields)
	for index := range values {
		changed := append([]string{}, values...)
		changed[index] += "x"
		perturbedAADs = append(perturbedAADs, hex.EncodeToString(hybridAAD(hybridAADHeader, hybridPrefix, changed)))
	}
	pointOffset := 40 + mlkem.CiphertextSize768
	kidPreimage := append(append(append(append([]byte{}, hybridKIDLabel...), HybridSuite...), 0), public...)
	aadFields := map[string]string{"suite": HybridSuite, "aad_wrap_hex": hex.EncodeToString(aad)}
	for _, name := range hybridAADFieldOrder {
		aadFields[name] = golden.AADFields[name]
	}
	mismatchedBinding := append(bytes.Clone(public[:mlkem.EncapsulationKeySize768]), cross.public[mlkem.EncapsulationKeySize768:]...)

	vectors := []HybridVector{
		{Fields: withBase(map[string]string{"private_seed_hex": hex.EncodeToString(seed), "cek_hex": hex.EncodeToString(cek)})},
		{Fields: map[string]string{"recipient_public_key_hex": hex.EncodeToString(public), "kid_preimage_hex": hex.EncodeToString(kidPreimage), "device_kid": golden.DeviceKID}},
		{Fields: aadFields},
		{Fields: withBase(nil), Lists: map[string][]string{"aad_wrap_hex": perturbedAADs}},
		{Fields: withBase(nil), Lists: mutations(
			func(v []byte) []byte { return v[:len(v)-1] },
			func(v []byte) []byte { return append(bytes.Clone(v), 0) },
		)},
		{Fields: withBase(nil), Lists: mutations(
			func(v []byte) []byte { out := bytes.Clone(v); copy(out, legacyPrefix); return out },
			byteAt(0), byteAt(5), byteAt(6), byteAt(7),
		)},
		{Fields: withBase(nil), Lists: mutations(byteAt(hybridEnvelopeSize-1), byteAt(40+hybridEncapsulatedSize))},
		{Fields: withBase(nil), Lists: mutations(byteAt(40), byteAt(40+mlkem.CiphertextSize768-1))},
		{Fields: withBase(nil), Lists: mutations(byteAt(pointOffset), byteAt(pointOffset+64))},
		{Fields: withBase(map[string]string{"envelope_sha256_base64url": digestB64(append(bytes.Clone(envelope), 0))})},
		{Fields: withBase(nil), Lists: mutations(byteAt(8), byteAt(39))},
		{Fields: withBase(map[string]string{
			"recipient_mlkem768_seed_hex":       hex.EncodeToString(cross.mlkemSeed),
			"recipient_p256_private_scalar_hex": hex.EncodeToString(cross.p256Scalar),
			"recipient_public_key_hex":          hex.EncodeToString(cross.public),
		})},
		{Fields: map[string]string{
			"hybrid_public_key_hex":          hex.EncodeToString(mismatchedBinding),
			"attested_device_public_key_hex": hex.EncodeToString(public[mlkem.EncapsulationKeySize768:]),
		}},
		{Fields: withBase(map[string]string{"aad_wrap_hex": hex.EncodeToString(hybridAAD(legacyAADHeader, legacyPrefix, values[1:]))})},
	}
	corpus := HybridCorpus{
		SchemaVersion: 1, Artifact: HybridArtifactName, ArtifactVersion: HybridArtifactVersion,
		Contract: HybridContract, Suite: HybridSuite,
		KEMID: golden.KEMID, KDFID: golden.KDFID, AEADID: golden.AEADID, Vectors: vectors,
	}
	for index := range corpus.Vectors {
		corpus.Vectors[index].ID = fmt.Sprintf("H%02d", index+1)
		corpus.Vectors[index].Description = hybridVectorSemantics[index].description
		corpus.Vectors[index].Expected = hybridVectorSemantics[index].expected
	}
	if err := VerifyHybrid(corpus); err != nil {
		return nil, err
	}
	encoded, err := json.MarshalIndent(corpus, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}

// DecodeHybrid strictly decodes the v2 corpus.
func DecodeHybrid(encoded []byte) (HybridCorpus, error) {
	var corpus HybridCorpus
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&corpus); err != nil {
		return HybridCorpus{}, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return HybridCorpus{}, errors.New("decode hybrid wrap-vector corpus: trailing JSON")
	}
	return corpus, nil
}

func hexField(fields map[string]string, name string) ([]byte, error) {
	value, ok := fields[name]
	if !ok {
		return nil, fmt.Errorf("missing field %s", name)
	}
	return hex.DecodeString(value)
}

func vectorPrivateKey(fields map[string]string) (hpke.PrivateKey, error) {
	seed, err := hexField(fields, "recipient_mlkem768_seed_hex")
	if err != nil {
		return nil, err
	}
	scalar, err := hexField(fields, "recipient_p256_private_scalar_hex")
	if err != nil {
		return nil, err
	}
	pq, err := mlkem.NewDecapsulationKey768(seed)
	if err != nil {
		return nil, err
	}
	classical, err := ecdh.P256().NewPrivateKey(scalar)
	if err != nil {
		return nil, err
	}
	private, err := hpke.NewHybridPrivateKey(pq, classical)
	if err != nil {
		return nil, err
	}
	public, err := hexField(fields, "recipient_public_key_hex")
	if err != nil || !bytes.Equal(private.PublicKey().Bytes(), public) {
		return nil, errors.New("vector private key halves do not match recipient_public_key_hex")
	}
	return private, nil
}

// VerifyHybrid replays every vector with the reference verifier and requires
// each accept vector to succeed and each reject case to fail.
// HybridImplementation is the unwrap and recipient-binding check a corpus is
// replayed against. VerifyHybrid uses this package's reference; the conformance
// test replays the same corpus through internal/offlinepack, so the vectors
// cannot drift from production.
type HybridImplementation struct {
	Unwrap func(private hpke.PrivateKey, envelope, aad []byte, expectedKID, expectedDigest string) ([]byte, error)
	Bind   func(recipientPublicKey, attestedP256PublicKey []byte) error
}

var referenceHybrid = HybridImplementation{
	Unwrap: hybridUnwrap,
	Bind: func(recipient, attested []byte) error {
		if len(recipient) != hybridPublicKeySize || len(attested) != 65 ||
			!bytes.Equal(recipient[mlkem.EncapsulationKeySize768:], attested) {
			return errors.New("hybrid recipient P-256 half does not match the attested key")
		}
		return nil
	},
}

func VerifyHybrid(corpus HybridCorpus) error {
	return VerifyHybridWith(corpus, referenceHybrid)
}

// VerifyHybridWith is VerifyHybrid against another implementation.
func VerifyHybridWith(corpus HybridCorpus, impl HybridImplementation) error {
	if impl.Unwrap == nil || impl.Bind == nil {
		return errors.New("hybrid implementation is incomplete")
	}
	if corpus.SchemaVersion != 1 || corpus.Artifact != HybridArtifactName ||
		corpus.ArtifactVersion != HybridArtifactVersion || corpus.Contract != HybridContract ||
		corpus.Suite != HybridSuite || corpus.KEMID != hybridKEMID || corpus.KDFID != hybridKDFID ||
		corpus.AEADID != hybridAEADID || len(corpus.Vectors) != HybridVectorCount {
		return errors.New("hybrid corpus header or vector count changed")
	}
	for index, vector := range corpus.Vectors {
		want := hybridVectorSemantics[index]
		if vector.ID != fmt.Sprintf("H%02d", index+1) || vector.Description != want.description || vector.Expected != want.expected {
			return fmt.Errorf("vector %d semantics changed", index+1)
		}
		if err := verifyHybridCaseCount(vector, want.cases); err != nil {
			return fmt.Errorf("%s: %w", vector.ID, err)
		}
		if err := verifyHybridVector(vector, impl); err != nil {
			return fmt.Errorf("%s: %w", vector.ID, err)
		}
	}
	return nil
}

// verifyHybridCaseCount requires a list vector to carry exactly its pinned
// number of cases, and a single-case vector to carry no lists.
func verifyHybridCaseCount(vector HybridVector, want int) error {
	got := 0
	for name, values := range vector.Lists {
		if name == "envelope_sha256_base64url" {
			continue
		}
		got += len(values)
	}
	if got != want {
		return fmt.Errorf("carries %d cases, want %d", got, want)
	}
	return nil
}

func verifyHybridVector(vector HybridVector, impl HybridImplementation) error {
	fields := vector.Fields
	switch vector.ID {
	case "H02":
		public, err := hexField(fields, "recipient_public_key_hex")
		if err != nil {
			return err
		}
		preimage, err := hexField(fields, "kid_preimage_hex")
		if err != nil {
			return err
		}
		sum := sha256.Sum256(preimage)
		if !bytes.Equal(sum[:], hybridKID(public)) || base64.RawURLEncoding.EncodeToString(sum[:]) != fields["device_kid"] {
			return errors.New("device_kid preimage mismatch")
		}
		return nil
	case "H03":
		values := []string{fields["suite"]}
		for _, name := range hybridAADFieldOrder {
			values = append(values, fields[name])
		}
		if hex.EncodeToString(hybridAAD(hybridAADHeader, hybridPrefix, values)) != fields["aad_wrap_hex"] {
			return errors.New("AAD_wrap golden bytes mismatch")
		}
		return nil
	case "H13":
		key, err := hexField(fields, "hybrid_public_key_hex")
		if err != nil {
			return err
		}
		attested, err := hexField(fields, "attested_device_public_key_hex")
		if err != nil {
			return err
		}
		if len(key) != hybridPublicKeySize || len(attested) != 65 {
			return errors.New("binding vector sizes changed")
		}
		if impl.Bind(key, attested) == nil {
			return errors.New("binding vector must not bind")
		}
		// The paired accept: the key's own P-256 half binds, so a checker that
		// always refuses cannot pass.
		if err := impl.Bind(key, key[mlkem.EncapsulationKeySize768:]); err != nil {
			return fmt.Errorf("binding vector's own P-256 half must bind: %w", err)
		}
		return nil
	}
	private, err := vectorPrivateKey(fields)
	if err != nil {
		return err
	}
	envelope, err := hexField(fields, "envelope_hex")
	if err != nil {
		return err
	}
	aad, err := hexField(fields, "aad_wrap_hex")
	if err != nil {
		return err
	}
	type attempt struct {
		envelope, aad []byte
		digest        string
	}
	attempts := []attempt{}
	switch {
	case len(vector.Lists["aad_wrap_hex"]) > 0:
		for _, encoded := range vector.Lists["aad_wrap_hex"] {
			value, err := hex.DecodeString(encoded)
			if err != nil {
				return err
			}
			attempts = append(attempts, attempt{envelope, value, fields["envelope_sha256_base64url"]})
		}
	case len(vector.Lists["envelope_hex"]) > 0:
		digests := vector.Lists["envelope_sha256_base64url"]
		if len(digests) != len(vector.Lists["envelope_hex"]) {
			return errors.New("envelope and digest lists differ in length")
		}
		for index, encoded := range vector.Lists["envelope_hex"] {
			value, err := hex.DecodeString(encoded)
			if err != nil {
				return err
			}
			if digestB64(value) != digests[index] {
				return errors.New("mutated envelope digest is not self-consistent")
			}
			attempts = append(attempts, attempt{value, aad, digests[index]})
		}
	default:
		attempts = append(attempts, attempt{envelope, aad, fields["envelope_sha256_base64url"]})
	}
	for index, try := range attempts {
		cek, err := impl.Unwrap(private, try.envelope, try.aad, fields["device_kid"], try.digest)
		if vector.Expected == "accept" {
			want, decodeErr := hexField(fields, "cek_hex")
			if err != nil || decodeErr != nil || !bytes.Equal(cek, want) {
				return fmt.Errorf("case %d did not unwrap: %v", index, err)
			}
		} else if err == nil {
			return fmt.Errorf("case %d unexpectedly unwrapped", index)
		}
	}
	return nil
}
