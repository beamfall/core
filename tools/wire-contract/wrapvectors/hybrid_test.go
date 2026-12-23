package wrapvectors

import (
	"os"
	"strings"
	"testing"
)

func loadHybridCorpus(t *testing.T) HybridCorpus {
	t.Helper()
	golden, err := os.ReadFile("../../../internal/offlinepack/testdata/hybrid_wrap_v2.json")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := GenerateHybrid(golden)
	if err != nil {
		t.Fatal(err)
	}
	corpus, err := DecodeHybrid(encoded)
	if err != nil {
		t.Fatal(err)
	}
	return corpus
}

// TestVerifyHybridRejectsCorruptedCorpus proves the reference verifier fails
// closed: a broken accept vector and a reject case that would unwrap must
// both be refused.
func TestVerifyHybridRejectsCorruptedCorpus(t *testing.T) {
	corpus := loadHybridCorpus(t)
	golden := corpus.Vectors[0].Fields["envelope_hex"]

	broken := loadHybridCorpus(t)
	env := []byte(broken.Vectors[0].Fields["envelope_hex"])
	env[len(env)-1] ^= 0x01
	broken.Vectors[0].Fields["envelope_hex"] = string(env)
	if err := VerifyHybrid(broken); err == nil || !strings.Contains(err.Error(), "H01") {
		t.Fatalf("tampered accept vector: %v", err)
	}

	unwrapping := loadHybridCorpus(t)
	unwrapping.Vectors[6].Lists["envelope_hex"][0] = golden
	unwrapping.Vectors[6].Lists["envelope_sha256_base64url"][0] = unwrapping.Vectors[0].Fields["envelope_sha256_base64url"]
	if err := VerifyHybrid(unwrapping); err == nil || !strings.Contains(err.Error(), "unexpectedly unwrapped") {
		t.Fatalf("reject case replaced by golden envelope: %v", err)
	}

	bound := loadHybridCorpus(t)
	key := bound.Vectors[12].Fields["hybrid_public_key_hex"]
	bound.Vectors[12].Fields["attested_device_public_key_hex"] = key[len(key)-130:]
	if err := VerifyHybrid(bound); err == nil || !strings.Contains(err.Error(), "must not bind") {
		t.Fatalf("binding vector that binds: %v", err)
	}
}

// TestVerifyHybridRejectsAlteredHeader proves clients cannot be handed a
// corpus whose format or algorithm identifiers differ from the pinned ones.
func TestVerifyHybridRejectsAlteredHeader(t *testing.T) {
	for name, alter := range map[string]func(*HybridCorpus){
		"schema_version": func(c *HybridCorpus) { c.SchemaVersion = 2 },
		"contract":       func(c *HybridCorpus) { c.Contract = "ADR-0208" },
		"kem_id":         func(c *HybridCorpus) { c.KEMID = "0x0051" },
		"kdf_id":         func(c *HybridCorpus) { c.KDFID = "0x0002" },
		"aead_id":        func(c *HybridCorpus) { c.AEADID = "0x0001" },
	} {
		corpus := loadHybridCorpus(t)
		alter(&corpus)
		if err := VerifyHybrid(corpus); err == nil || !strings.Contains(err.Error(), "header") {
			t.Errorf("%s altered: %v", name, err)
		}
	}
}

// TestVerifyHybridRejectsTruncatedCaseLists proves a reject vector cannot
// lose advertised cases and still pass.
func TestVerifyHybridRejectsTruncatedCaseLists(t *testing.T) {
	corpus := loadHybridCorpus(t)
	corpus.Vectors[3].Lists["aad_wrap_hex"] = corpus.Vectors[3].Lists["aad_wrap_hex"][:1]
	if err := VerifyHybrid(corpus); err == nil || !strings.Contains(err.Error(), "H04: carries 1 cases, want 8") {
		t.Fatalf("truncated H04: %v", err)
	}

	corpus = loadHybridCorpus(t)
	corpus.Vectors[5].Lists["envelope_hex"] = corpus.Vectors[5].Lists["envelope_hex"][:4]
	corpus.Vectors[5].Lists["envelope_sha256_base64url"] = corpus.Vectors[5].Lists["envelope_sha256_base64url"][:4]
	if err := VerifyHybrid(corpus); err == nil || !strings.Contains(err.Error(), "H06: carries 4 cases, want 5") {
		t.Fatalf("truncated H06: %v", err)
	}
}

// TestDecodeHybridRejectsTrailingData matches the strict v1 Decode.
func TestDecodeHybridRejectsTrailingData(t *testing.T) {
	golden, err := os.ReadFile("../../../internal/offlinepack/testdata/hybrid_wrap_v2.json")
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := GenerateHybrid(golden)
	if err != nil {
		t.Fatal(err)
	}
	for name, suffix := range map[string]string{"second value": "{}", "garbage": "]"} {
		if _, err := DecodeHybrid(append(append([]byte{}, encoded...), suffix...)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
