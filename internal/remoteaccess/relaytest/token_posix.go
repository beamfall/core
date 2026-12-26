//go:build !windows

// Package relaytest provisions disposable relay carrier secrets for tests.
package relaytest

import (
	"os"
	"path/filepath"
)

func WriteToken(dir, token string) error {
	return os.WriteFile(filepath.Join(dir, "relay-token"), []byte(token), 0o600)
}
