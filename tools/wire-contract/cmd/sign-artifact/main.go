// Command sign-artifact is the operator-run, release-time step that signs a
// producer-owned conformance artifact pinned in contracts/registry.json
// (CORE-0496). It reads the Ed25519 release key from the operator's keychain
// and writes the detached envelope beside the artifact. It never runs in the
// merge gate; the gate only verifies, with the public key in the registry.
//
//	go run ./tools/wire-contract/cmd/sign-artifact \
//	  -key keychain:beamfall-contract-release:release \
//	  -boundary offline-pack-wrap-vectors
package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/beamfall/core/tools/wire-contract/artifactsign"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout, artifactsign.ReadKeychain, os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "sign-artifact:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout io.Writer, keychain artifactsign.KeychainReader, getenv func(string) string) error {
	flags := flag.NewFlagSet("sign-artifact", flag.ContinueOnError)
	root := flags.String("root", ".", "core repository root")
	registryPath := flags.String("registry", "contracts/registry.json", "contract registry, relative to -root")
	boundaries := flags.String("boundary", "", "comma-separated registry boundaries to sign")
	keySource := flags.String("key", "", "release key source: keychain:<service>:<account> or env:<NAME>")
	printKey := flags.Bool("print-key", false, "print the releaseSigning registry block for the key and exit without signing")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *keySource == "" {
		return fmt.Errorf("-key is required")
	}
	private, err := artifactsign.LoadPrivateKey(ctx, *keySource, keychain, getenv)
	if err != nil {
		return err
	}
	key := artifactsign.SigningKeyFor(private)
	block, err := json.Marshal(map[string]artifactsign.SigningKey{"releaseSigning": key})
	if err != nil {
		return err
	}
	if *printKey {
		_, err := fmt.Fprintf(stdout, "%s\n", block)
		return err
	}
	if *boundaries == "" {
		return fmt.Errorf("-boundary is required")
	}
	//nolint:gosec // operator-supplied path to the repository's own registry.
	encoded, err := os.ReadFile(filepath.Join(*root, *registryPath))
	if err != nil {
		return err
	}
	rows, err := artifactsign.DecodeRegistry(encoded)
	if err != nil {
		return err
	}
	for _, name := range strings.Split(*boundaries, ",") {
		row, err := artifactsign.FindBoundary(rows, strings.TrimSpace(name))
		if err != nil {
			return err
		}
		if err := signOne(*root, row, private, stdout); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(stdout, "key %s\n", key.KeyID); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "registry rows without a key need: %s\n", block)
	return err
}

func signOne(root string, row artifactsign.Boundary, private ed25519.PrivateKey, stdout io.Writer) error {
	//nolint:gosec // artifact path comes from the repository's own registry.
	artifact, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(row.Artifact)))
	if err != nil {
		return err
	}
	envelope, err := artifactsign.Sign(row, artifact, private)
	if err != nil {
		return err
	}
	out := filepath.Join(root, filepath.FromSlash(row.EnvelopePath()))
	if err := os.WriteFile(out, envelope, 0o644); err != nil { //nolint:gosec // published, non-secret artifact.
		return err
	}
	_, err = fmt.Fprintf(stdout, "signed %s %s sha256=%s -> %s\n", row.Boundary, row.ActiveArtifactVersion, row.ArtifactSHA256, row.EnvelopePath())
	return err
}
