package artifactsign

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// KeychainReader reads one generic-password secret. The default runs the
// macOS `security find-generic-password -w` read; it never adds, changes or
// exports a keychain item.
type KeychainReader func(ctx context.Context, service, account string) ([]byte, error)

// ReadKeychain is the default KeychainReader.
func ReadKeychain(ctx context.Context, service, account string) ([]byte, error) {
	//nolint:gosec // fixed binary; service and account are operator flags, passed as argv.
	cmd := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", service, "-a", account, "-w")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("read keychain item %s/%s: %w: %s", service, account, err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// LoadPrivateKey resolves a key source to an Ed25519 private key. The secret
// is the standard base64 of the 32-byte seed.
//
//	keychain:<service>:<account>  operator release key in the login keychain
//	env:<NAME>                    seed in an environment variable (tests and
//	                              throwaway fixture keys only)
func LoadPrivateKey(ctx context.Context, source string, keychain KeychainReader, getenv func(string) string) (ed25519.PrivateKey, error) {
	kind, rest, _ := strings.Cut(source, ":")
	var secret []byte
	switch kind {
	case "keychain":
		service, account, ok := strings.Cut(rest, ":")
		if !ok || service == "" || account == "" {
			return nil, errors.New("key source keychain:<service>:<account> needs both a service and an account")
		}
		raw, err := keychain(ctx, service, account)
		if err != nil {
			return nil, err
		}
		secret = raw
	case "env":
		if rest == "" {
			return nil, errors.New("key source env:<NAME> needs a variable name")
		}
		secret = []byte(getenv(rest))
	default:
		return nil, fmt.Errorf("unknown key source %q: want keychain:<service>:<account> or env:<NAME>", source)
	}
	return seedToKey(secret)
}

func seedToKey(secret []byte) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.Strict().DecodeString(strings.TrimSpace(string(secret)))
	if err != nil {
		return nil, errors.New("release key secret is not standard base64")
	}
	if len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("release key seed is %d bytes, want %d", len(seed), ed25519.SeedSize)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
