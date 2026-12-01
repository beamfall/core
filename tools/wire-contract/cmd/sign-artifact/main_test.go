package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/beamfall/core/tools/wire-contract/artifactsign"
)

func noKeychain(context.Context, string, string) ([]byte, error) {
	return nil, fmt.Errorf("keychain not available in tests")
}

func TestRunSignsPinnedArtifactAndEnvelopeVerifies(t *testing.T) {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	getenv := func(string) string { return base64.StdEncoding.EncodeToString(private.Seed()) }
	root := t.TempDir()
	artifactPath := "testdata/v1.0.0/vectors.json"
	artifact := []byte(`{"vectors":[]}` + "\n")
	if err := os.MkdirAll(filepath.Join(root, "testdata/v1.0.0"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, artifactPath), artifact, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(artifact)
	registry := fmt.Sprintf(`{"boundaries":[{"boundary":"w","artifact":%q,"artifactSHA256":%q,"version":"1.0.0","activeArtifactVersion":"1.0.0"}]}`,
		artifactPath, hex.EncodeToString(sum[:]))
	if err := os.MkdirAll(filepath.Join(root, "contracts"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "contracts/registry.json"), []byte(registry), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	args := []string{"-root", root, "-key", "env:SEED", "-boundary", "w"}
	if err := run(context.Background(), args, &out, noKeychain, getenv); err != nil {
		t.Fatal(err)
	}
	key := artifactsign.SigningKeyFor(private)
	if !strings.Contains(out.String(), key.KeyID) || !strings.Contains(out.String(), key.PublicKey) {
		t.Fatalf("output does not name the key for the registry row:\n%s", out.String())
	}
	envelope, err := os.ReadFile(filepath.Join(root, artifactPath+artifactsign.EnvelopeSuffix)) //nolint:gosec // t.TempDir path.
	if err != nil {
		t.Fatal(err)
	}
	rows, err := artifactsign.DecodeRegistry([]byte(registry))
	if err != nil {
		t.Fatal(err)
	}
	rows[0].ReleaseSigning = &key
	if status, err := artifactsign.CheckBoundary(rows[0], artifact, envelope); err != nil || status != artifactsign.StatusVerified {
		t.Fatalf("written envelope: %q, %v", status, err)
	}
	if err := run(context.Background(), []string{"-key", "keychain:s:a", "-print-key"}, &out, noKeychain, getenv); err == nil {
		t.Fatal("keychain read failure did not fail the signing step")
	}
}
