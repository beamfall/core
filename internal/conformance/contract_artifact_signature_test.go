package conformance

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/beamfall/core/tools/wire-contract/artifactsign"
)

// TestContractArtifactReleaseSignatures is the key-free merge-gate half of
// CORE-0496 (XCONTRACT-WRAPVEC-SIGN-1). Every registry row is checked: a row
// with no releaseSigning key and no envelope is skipped; once a row records a
// key the envelope is required and must verify against the pinned bytes.
// Signing itself is the operator's release-time step
// (tools/wire-contract/cmd/sign-artifact), never this test.
func TestContractArtifactReleaseSignatures(t *testing.T) {
	root := repoRoot(t)
	encoded, err := os.ReadFile(filepath.Join(root, "contracts", "registry.json")) //nolint:gosec // fixed repository path.
	if err != nil {
		t.Fatal(err)
	}
	rows, err := artifactsign.DecodeRegistry(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := artifactsign.FindBoundary(rows, offlinePackWrapBoundary); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		var envelope []byte
		if path := row.EnvelopePath(); path != "" {
			envelope, err = readOptional(filepath.Join(root, filepath.FromSlash(path)))
			if err != nil {
				t.Fatal(err)
			}
		}
		var artifact []byte
		if row.ReleaseSigning != nil || envelope != nil {
			//nolint:gosec // artifact path comes from the repository's own registry.
			artifact, err = os.ReadFile(filepath.Join(root, filepath.FromSlash(row.Artifact)))
			if err != nil {
				t.Fatalf("%s: %v", row.Boundary, err)
			}
		}
		status, err := artifactsign.CheckBoundary(row, artifact, envelope)
		if err != nil {
			t.Error(err)
			continue
		}
		t.Logf("%s: release signature %s", row.Boundary, status)
	}
}

func readOptional(path string) ([]byte, error) {
	//nolint:gosec // path is derived from the repository's own registry.
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}
