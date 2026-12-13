//go:build !beamfall_appstore

package conformance

import (
	"os"
	"testing"

	"github.com/beamfall/core/tools/wire-contract/contract"
)

// TestWireContractCompatibilityMatrixWithPublishedHistory proves the live 3.50.0
// contract is an additive superset of published 3.x artifacts (3.48.0 and
// 3.49.0) while rejecting breaking mutations under a minor bump.
func TestWireContractCompatibilityMatrixWithPublishedHistory(t *testing.T) {
	drift := wireContractKnownDrift(t)
	live := contract.BuildWithKnownDrift("3.50.0", drift)
	var prev349 []byte
	for _, artifact := range []struct {
		name string
		read func() ([]byte, error)
	}{
		{"wire-contract-v3.48.0.json", func() ([]byte, error) { return os.ReadFile("wire-contract-v3.48.0.json") }},
		{"wire-contract-v3.49.0.json", func() ([]byte, error) { return os.ReadFile("wire-contract-v3.49.0.json") }},
	} {
		prev, err := artifact.read()
		if err != nil {
			t.Fatalf("read %s: %v", artifact.name, err)
		}
		if err := contract.ValidateVersionTransition(prev, live); err != nil {
			t.Fatalf("live 3.50.0 contract broke compatibility with %s: %v", artifact.name, err)
		}
		if artifact.name == "wire-contract-v3.49.0.json" {
			prev349 = prev
		}
	}

	breaking := contract.BuildWithKnownDrift("3.50.0", drift)
	breaking.Fields = breaking.Fields[1:]
	if err := contract.ValidateVersionTransition(prev349, breaking); err == nil {
		t.Fatal("breaking field removal passed minor transition 3.49.0 -> 3.50.0")
	}
	breaking.ContractVersion = "4.0.0"
	if err := contract.ValidateVersionTransition(prev349, breaking); err != nil {
		t.Fatalf("breaking field removal rejected on major bump 3.49.0 -> 4.0.0: %v", err)
	}
}
