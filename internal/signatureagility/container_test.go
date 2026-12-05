package signatureagility

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testDomain  = DomainReleaseManifest
	testKeyID   = "release-ed25519-2026"
	testPayload = `{"version":"1.2.3","channel":"stable","artifacts":[]}`
)

func TestContractVector(t *testing.T) {
	var vector struct {
		SigningInput struct {
			ProtocolDomain string `json:"protocolDomain"`
			Algorithm      string `json:"algorithm"`
			KeyID          string `json:"keyID"`
			Payload        string `json:"payloadUTF8"`
			InputHex       string `json:"inputHex"`
			InputSHA256    string `json:"inputSHA256"`
		} `json:"signingInput"`
		Ed25519 struct {
			SeedHex   string `json:"seedHex"`
			PublicKey string `json:"publicKeyBase64URL"`
			Signature string `json:"signatureBase64URL"`
		} `json:"ed25519"`
		CanonicalContainerJSON string `json:"canonicalContainerJSON"`
		StructuralNegatives    []struct {
			Name string `json:"name"`
			JSON string `json:"json"`
		} `json:"structuralNegatives"`
		MLDSA65Shape struct {
			SignatureBytes         int    `json:"signatureBytes"`
			AllZeroSignatureSHA256 string `json:"allZeroSignatureSHA256"`
		} `json:"mlDsa65Shape"`
		CoreProtocolDomains []string `json:"coreProtocolDomains"`
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "signature-agility", "v1", "vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &vector); err != nil {
		t.Fatal(err)
	}
	input, err := SigningInput(vector.SigningInput.ProtocolDomain, vector.SigningInput.Algorithm, vector.SigningInput.KeyID, []byte(vector.SigningInput.Payload))
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(input); got != vector.SigningInput.InputHex {
		t.Fatalf("signing input = %s, want %s", got, vector.SigningInput.InputHex)
	}
	digest := sha256.Sum256(input)
	if got := hex.EncodeToString(digest[:]); got != vector.SigningInput.InputSHA256 {
		t.Fatalf("signing input SHA-256 = %s, want %s", got, vector.SigningInput.InputSHA256)
	}
	seed, err := hex.DecodeString(vector.Ed25519.SeedHex)
	if err != nil {
		t.Fatal(err)
	}
	private := ed25519.NewKeyFromSeed(seed)
	public := private.Public().(ed25519.PublicKey)
	if got := base64.RawURLEncoding.EncodeToString(public); got != vector.Ed25519.PublicKey {
		t.Fatalf("public key = %s, want %s", got, vector.Ed25519.PublicKey)
	}
	signature := ed25519.Sign(private, input)
	if got := base64.RawURLEncoding.EncodeToString(signature); got != vector.Ed25519.Signature {
		t.Fatalf("signature = %s, want %s", got, vector.Ed25519.Signature)
	}
	entry := Entry{Algorithm: AlgorithmEd25519, KeyID: vector.SigningInput.KeyID, Signature: vector.Ed25519.Signature}
	if err := VerifyEd25519(vector.SigningInput.ProtocolDomain, []byte(vector.SigningInput.Payload), entry, public); err != nil {
		t.Fatal(err)
	}
	container := Container{Version: Version1, Signatures: []Entry{entry}}
	canonical, err := container.MarshalCanonical()
	if err != nil {
		t.Fatal(err)
	}
	if string(canonical) != vector.CanonicalContainerJSON {
		t.Fatalf("canonical container = %s, want %s", canonical, vector.CanonicalContainerJSON)
	}
	for _, negative := range vector.StructuralNegatives {
		if _, err := Parse([]byte(negative.JSON)); !errors.Is(err, ErrInvalidContainer) {
			t.Errorf("negative %q error = %v, want ErrInvalidContainer", negative.Name, err)
		}
	}
	if vector.MLDSA65Shape.SignatureBytes != mldsa.MLDSA65SignatureSize {
		t.Fatalf("ML-DSA signature budget = %d, want %d", vector.MLDSA65Shape.SignatureBytes, mldsa.MLDSA65SignatureSize)
	}
	zeroML := sha256.Sum256(make([]byte, mldsa.MLDSA65SignatureSize))
	if got := hex.EncodeToString(zeroML[:]); got != vector.MLDSA65Shape.AllZeroSignatureSHA256 {
		t.Fatalf("zero ML-DSA fixture SHA-256 = %s, want %s", got, vector.MLDSA65Shape.AllZeroSignatureSHA256)
	}
	wantDomains := []string{DomainReleaseManifest, DomainPluginArtifact, DomainIntegrationWorkerArtifact}
	if strings.Join(vector.CoreProtocolDomains, "\n") != strings.Join(wantDomains, "\n") {
		t.Fatalf("Core domain registry = %q, want %q", vector.CoreProtocolDomains, wantDomains)
	}
}

func TestMLDSA65RoundTripAndDomainSeparation(t *testing.T) {
	private, err := mldsa.GenerateKey(mldsa.MLDSA65())
	if err != nil {
		t.Skipf("ML-DSA unavailable in selected Go cryptographic module: %v", err)
	}
	input, err := SigningInput(DomainIntegrationWorkerArtifact, AlgorithmMLDSA65, "worker-pq-1", []byte(testPayload))
	if err != nil {
		t.Fatal(err)
	}
	signature, err := private.SignDeterministic(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	entry := Entry{Algorithm: AlgorithmMLDSA65, KeyID: "worker-pq-1", Signature: base64.RawURLEncoding.EncodeToString(signature)}
	if err := VerifyMLDSA65(DomainIntegrationWorkerArtifact, []byte(testPayload), entry, private.PublicKey()); err != nil {
		t.Fatal(err)
	}
	if err := VerifyMLDSA65(DomainReleaseManifest, []byte(testPayload), entry, private.PublicKey()); err == nil {
		t.Fatal("cross-domain ML-DSA signature verified")
	}
}

func TestMLDSA65ContractVector(t *testing.T) {
	var vector struct {
		Version        int    `json:"version"`
		ProtocolDomain string `json:"protocolDomain"`
		Algorithm      string `json:"algorithm"`
		KeyID          string `json:"keyID"`
		PayloadUTF8    string `json:"payloadUTF8"`
		SeedHex        string `json:"seedHex"`
		PublicKey      string `json:"publicKeyBase64URL"`
		Signature      string `json:"signatureBase64URL"`
		InputSHA256    string `json:"inputSHA256"`
	}
	raw, err := os.ReadFile(filepath.Join("..", "..", "contracts", "signature-agility", "v1", "mldsa65-vector.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &vector); err != nil {
		t.Fatal(err)
	}
	if vector.Version != Version1 || vector.ProtocolDomain != DomainIntegrationWorkerArtifact ||
		vector.Algorithm != AlgorithmMLDSA65 {
		t.Fatalf("ML-DSA vector identity drift: %+v", vector)
	}
	seed, err := hex.DecodeString(vector.SeedHex)
	if err != nil {
		t.Fatal(err)
	}
	private, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), seed)
	if err != nil {
		t.Skipf("ML-DSA unavailable in selected Go cryptographic module: %v", err)
	}
	if got := base64.RawURLEncoding.EncodeToString(private.PublicKey().Bytes()); got != vector.PublicKey {
		t.Fatalf("ML-DSA public key drift: got SHA-256 %x", sha256.Sum256(private.PublicKey().Bytes()))
	}
	input, err := SigningInput(vector.ProtocolDomain, vector.Algorithm, vector.KeyID, []byte(vector.PayloadUTF8))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(input)
	if got := hex.EncodeToString(digest[:]); got != vector.InputSHA256 {
		t.Fatalf("ML-DSA input SHA-256 = %s, want %s", got, vector.InputSHA256)
	}
	signature, err := private.SignDeterministic(input, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := base64.RawURLEncoding.EncodeToString(signature); got != vector.Signature {
		t.Fatalf("ML-DSA deterministic signature drift: got SHA-256 %x", sha256.Sum256(signature))
	}
	entry := Entry{Algorithm: vector.Algorithm, KeyID: vector.KeyID, Signature: vector.Signature}
	if err := VerifyMLDSA65(vector.ProtocolDomain, []byte(vector.PayloadUTF8), entry, private.PublicKey()); err != nil {
		t.Fatal(err)
	}
}

func TestContainerCanonicalRoundTrip(t *testing.T) {
	container := Container{Version: Version1, Signatures: []Entry{
		{Algorithm: AlgorithmEd25519, KeyID: "classic", Signature: encodedZeros(ed25519.SignatureSize)},
		{Algorithm: AlgorithmMLDSA65, KeyID: "post-quantum", Signature: encodedZeros(mldsa.MLDSA65SignatureSize)},
	}}
	raw, err := container.MarshalCanonical()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.Signatures) != 2 {
		t.Fatalf("signature count = %d, want 2", len(parsed.Signatures))
	}

	for _, mutation := range [][]byte{
		append([]byte(" "), raw...),
		[]byte(`{"version":1,"version":1,"signatures":[]}`),
		[]byte(`{"version":1,"signatures":[],"extra":true}`),
	} {
		if _, err := Parse(mutation); !errors.Is(err, ErrInvalidContainer) {
			t.Fatalf("Parse(%q) error = %v, want ErrInvalidContainer", mutation, err)
		}
	}
}

func TestContainerRejectsStructuralAmbiguity(t *testing.T) {
	validEd := Entry{Algorithm: AlgorithmEd25519, KeyID: "a", Signature: encodedZeros(ed25519.SignatureSize)}
	validML := Entry{Algorithm: AlgorithmMLDSA65, KeyID: "b", Signature: encodedZeros(mldsa.MLDSA65SignatureSize)}
	tests := map[string]Container{
		"missing":            {Version: Version1},
		"unknown version":    {Version: 2, Signatures: []Entry{validEd}},
		"rollback version":   {Version: 0, Signatures: []Entry{validEd}},
		"unknown algorithm":  {Version: Version1, Signatures: []Entry{{Algorithm: "RSA", KeyID: "a", Signature: validEd.Signature}}},
		"duplicate":          {Version: Version1, Signatures: []Entry{validEd, validEd}},
		"unsorted":           {Version: Version1, Signatures: []Entry{validML, validEd}},
		"wrong Ed25519 size": {Version: Version1, Signatures: []Entry{{Algorithm: AlgorithmEd25519, KeyID: "a", Signature: encodedZeros(63)}}},
		"wrong ML-DSA size":  {Version: Version1, Signatures: []Entry{{Algorithm: AlgorithmMLDSA65, KeyID: "a", Signature: encodedZeros(mldsa.MLDSA65SignatureSize - 1)}}},
		"padded base64":      {Version: Version1, Signatures: []Entry{{Algorithm: AlgorithmEd25519, KeyID: "a", Signature: encodedZeros(ed25519.SignatureSize) + "="}}},
		"spaced key":         {Version: Version1, Signatures: []Entry{{Algorithm: AlgorithmEd25519, KeyID: " a", Signature: validEd.Signature}}},
		"unicode key":        {Version: Version1, Signatures: []Entry{{Algorithm: AlgorithmEd25519, KeyID: "key-π", Signature: validEd.Signature}}},
		"control key":        {Version: Version1, Signatures: []Entry{{Algorithm: AlgorithmEd25519, KeyID: "key\n", Signature: validEd.Signature}}},
	}
	for name, container := range tests {
		t.Run(name, func(t *testing.T) {
			if err := container.Validate(); !errors.Is(err, ErrInvalidContainer) {
				t.Fatalf("Validate() error = %v, want ErrInvalidContainer", err)
			}
		})
	}
}

func TestSigningInputBindsAlgorithmKeyAndPayload(t *testing.T) {
	baseline, err := SigningInput(testDomain, AlgorithmEd25519, testKeyID, []byte(testPayload))
	if err != nil {
		t.Fatal(err)
	}
	mutations := []struct {
		domain, algorithm, keyID, payload string
	}{
		{DomainPluginArtifact, AlgorithmEd25519, testKeyID, testPayload},
		{testDomain, AlgorithmMLDSA65, testKeyID, testPayload},
		{testDomain, AlgorithmEd25519, "another-key", testPayload},
		{testDomain, AlgorithmEd25519, testKeyID, testPayload + " "},
	}
	for _, mutation := range mutations {
		got, err := SigningInput(mutation.domain, mutation.algorithm, mutation.keyID, []byte(mutation.payload))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) == string(baseline) {
			t.Fatalf("mutation did not change signing input: %+v", mutation)
		}
	}
	if _, err := SigningInput("", AlgorithmEd25519, testKeyID, nil); !errors.Is(err, ErrInvalidContainer) {
		t.Fatalf("blank domain error = %v", err)
	}
	if _, err := SigningInput("example.unregistered.v1", AlgorithmEd25519, testKeyID, nil); !errors.Is(err, ErrInvalidContainer) {
		t.Fatalf("unregistered domain error = %v", err)
	}
	if _, err := SigningInput(testDomain, "RSA", testKeyID, nil); !errors.Is(err, ErrInvalidContainer) {
		t.Fatalf("unknown algorithm error = %v", err)
	}
	seed := make([]byte, ed25519.SeedSize)
	private := ed25519.NewKeyFromSeed(seed)
	signature := ed25519.Sign(private, baseline)
	entry := Entry{Algorithm: AlgorithmEd25519, KeyID: testKeyID, Signature: base64.RawURLEncoding.EncodeToString(signature)}
	public := private.Public().(ed25519.PublicKey)
	if err := VerifyEd25519(testDomain, []byte(testPayload), entry, public); err != nil {
		t.Fatalf("baseline signature: %v", err)
	}
	mutatedKey := entry
	mutatedKey.KeyID = "another-key"
	if err := VerifyEd25519(testDomain, []byte(testPayload), mutatedKey, public); err == nil {
		t.Fatal("key substitution verified")
	}
	if err := VerifyEd25519(DomainPluginArtifact, []byte(testPayload), entry, public); err == nil {
		t.Fatal("cross-protocol signature verified")
	}
	if err := VerifyEd25519(testDomain, []byte(testPayload+" "), entry, public); err == nil {
		t.Fatal("payload substitution verified")
	}
}

func TestBounds(t *testing.T) {
	entries := make([]Entry, MaxEntries+1)
	for i := range entries {
		entries[i] = Entry{Algorithm: AlgorithmEd25519, KeyID: strings.Repeat("a", i+1), Signature: encodedZeros(ed25519.SignatureSize)}
	}
	if err := (Container{Version: Version1, Signatures: entries}).Validate(); !errors.Is(err, ErrInvalidContainer) {
		t.Fatalf("entry bound error = %v", err)
	}
	if _, err := Parse(make([]byte, MaxEncodedSize+1)); !errors.Is(err, ErrInvalidContainer) {
		t.Fatalf("encoded bound error = %v", err)
	}
}

func encodedZeros(size int) string {
	return base64.RawURLEncoding.EncodeToString(make([]byte, size))
}

func BenchmarkValidateDualSignatureContainer(b *testing.B) {
	container := Container{Version: Version1, Signatures: []Entry{
		{Algorithm: AlgorithmEd25519, KeyID: "classic", Signature: encodedZeros(ed25519.SignatureSize)},
		{Algorithm: AlgorithmMLDSA65, KeyID: "post-quantum", Signature: encodedZeros(mldsa.MLDSA65SignatureSize)},
	}}
	b.ReportAllocs()
	for b.Loop() {
		if err := container.Validate(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerifyEd25519Extension(b *testing.B) {
	private := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	input, err := SigningInput(testDomain, AlgorithmEd25519, testKeyID, []byte(testPayload))
	if err != nil {
		b.Fatal(err)
	}
	entry := Entry{
		Algorithm: AlgorithmEd25519,
		KeyID:     testKeyID,
		Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(private, input)),
	}
	public := private.Public().(ed25519.PublicKey)
	b.ReportAllocs()
	for b.Loop() {
		if err := VerifyEd25519(testDomain, []byte(testPayload), entry, public); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerifyMLDSA65Extension(b *testing.B) {
	private, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), make([]byte, mldsa.PrivateKeySize))
	if err != nil {
		b.Skipf("ML-DSA unavailable in selected Go cryptographic module: %v", err)
	}
	input, err := SigningInput(testDomain, AlgorithmMLDSA65, "release-mldsa65-2026", []byte(testPayload))
	if err != nil {
		b.Fatal(err)
	}
	signature, err := private.SignDeterministic(input, nil)
	if err != nil {
		b.Fatal(err)
	}
	entry := Entry{
		Algorithm: AlgorithmMLDSA65,
		KeyID:     "release-mldsa65-2026",
		Signature: base64.RawURLEncoding.EncodeToString(signature),
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := VerifyMLDSA65(testDomain, []byte(testPayload), entry, private.PublicKey()); err != nil {
			b.Fatal(err)
		}
	}
}
