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
