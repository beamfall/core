package conformance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/internal/offlinepack"
	"github.com/beamfall/core/tools/wire-contract/wrapvectors"
)

const (
	offlinePackHybridWrapVectorArtifact = "internal/conformance/testdata/offlinepack-wrap/v2.0.0/vectors.json"
	offlinePackHybridWrapGolden         = "internal/offlinepack/testdata/hybrid_wrap_v2.json"
	offlinePackHybridWrapBoundary       = "offline-pack-hybrid-wrap-vectors"
)

// TestOfflinePackHybridWrapVectorCorpusFreshness pins the CORE-4781 v2 corpus
// that Apple and Android vendor: it must regenerate byte-for-byte from the
// frozen golden wrap and match the registry SHA-256.
func TestOfflinePackHybridWrapVectorCorpusFreshness(t *testing.T) {
	root := repoRoot(t)
	//nolint:gosec // fixed repository path
	golden, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(offlinePackHybridWrapGolden)))
	if err != nil {
		t.Fatal(err)
	}
	generated, err := wrapvectors.GenerateHybrid(golden)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, filepath.FromSlash(offlinePackHybridWrapVectorArtifact))
	if os.Getenv("BEAMFALL_UPDATE_WRAP_VECTORS") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		//nolint:gosec // fixed repository path, written only on explicit regeneration
		if err := os.WriteFile(path, generated, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	committed, err := os.ReadFile(path) //nolint:gosec // fixed repository path
	if err != nil {
		t.Fatalf("read %s: %v", offlinePackHybridWrapVectorArtifact, err)
	}
	if string(committed) != string(generated) {
		t.Fatalf("%s is stale; regenerate with BEAMFALL_UPDATE_WRAP_VECTORS=1", offlinePackHybridWrapVectorArtifact)
	}
	corpus, err := wrapvectors.DecodeHybrid(committed)
	if err != nil {
		t.Fatal(err)
	}
	if err := wrapvectors.VerifyHybrid(corpus); err != nil {
		t.Fatal(err)
	}
	if err := checkHybridWrapRegistryPin(committed, filepath.Join(root, "contracts/registry.json")); err != nil {
		t.Fatal(err)
	}
}

// TestOfflinePackHybridWrapVectorsMatchProduction replays every v2 vector,
// accept and reject, through the server's own unwrap and recipient-binding
// check, so the corpus clients vendor cannot drift from production.
func TestOfflinePackHybridWrapVectorsMatchProduction(t *testing.T) {
	committed, err := os.ReadFile(filepath.Join(repoRoot(t), filepath.FromSlash(offlinePackHybridWrapVectorArtifact)))
	if err != nil {
		t.Fatal(err)
	}
	corpus, err := wrapvectors.DecodeHybrid(committed)
	if err != nil {
		t.Fatal(err)
	}
	production := wrapvectors.HybridImplementation{
		Unwrap: offlinepack.UnwrapHybridCEK,
		Bind:   offlinepack.ValidateHybridRecipientBinding,
	}
	if err := wrapvectors.VerifyHybridWith(corpus, production); err != nil {
		t.Fatal(err)
	}
}

func checkHybridWrapRegistryPin(artifact []byte, registryPath string) error {
	//nolint:gosec // fixed repository path
	encoded, err := os.ReadFile(registryPath)
	if err != nil {
		return err
	}
	var registry struct {
		Boundaries []struct {
			Boundary              string `json:"boundary"`
			Artifact              string `json:"artifact"`
			ArtifactSHA256        string `json:"artifactSHA256"`
			Version               string `json:"version"`
			ActiveArtifactVersion string `json:"activeArtifactVersion"`
		} `json:"boundaries"`
	}
	if err := json.Unmarshal(encoded, &registry); err != nil {
		return err
	}
	sum := sha256.Sum256(artifact)
	for _, boundary := range registry.Boundaries {
		if boundary.Boundary != offlinePackHybridWrapBoundary {
			continue
		}
		if boundary.Artifact != offlinePackHybridWrapVectorArtifact ||
			boundary.Version != wrapvectors.HybridArtifactVersion ||
			boundary.ActiveArtifactVersion != wrapvectors.HybridArtifactVersion {
			return fmt.Errorf("%s registry pin is stale", offlinePackHybridWrapBoundary)
		}
		if got := hex.EncodeToString(sum[:]); got != boundary.ArtifactSHA256 {
			return fmt.Errorf("%s sha256 = %s, registry pin = %s", offlinePackHybridWrapBoundary, got, boundary.ArtifactSHA256)
		}
		return nil
	}
	return fmt.Errorf("%s boundary missing from contract registry", offlinePackHybridWrapBoundary)
}
