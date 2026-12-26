package app

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAttestationKeyNotReplacedWhenUnreadable(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs enforced file permissions")
	}
	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if attestationStatusCacheKey(dir, logger) == nil {
		t.Fatal("no key")
	}
	path := filepath.Join(dir, "secrets", "attestation-status-cache.key")
	// Write-only: a replacement would succeed.
	if err := os.Chmod(path, 0o200); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if key := attestationStatusCacheKey(dir, logger); key != nil {
		t.Fatal("an unreadable key was replaced")
	}
	after, err := os.Stat(path)
	if err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("key file rewritten: %v", err)
	}
}
