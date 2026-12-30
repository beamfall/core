package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStartupRefusesUndeletablePlaintextScratch proves startup fails closed
// while artwork import scratch or backup staging that may hold plaintext
// cannot be erased, and erases both once the operator repairs them
// (CORE-3740, CORE-3741).
func TestStartupRefusesUndeletablePlaintextScratch(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	for _, tc := range []struct {
		name    string
		scratch func(dataDir string) string
		message string
	}{
		{
			name:    "artwork import scratch",
			scratch: func(dataDir string) string { return filepath.Join(dataDir, "artwork", ".imports") },
			message: "artwork import scratch may hold plaintext uploads",
		},
		{
			name:    "backup staging",
			scratch: func(dataDir string) string { return filepath.Join(dataDir, ".backup-staging") },
			message: "backup staging may hold a plaintext snapshot",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			cfg := testConfig(t)
			scratch := tc.scratch(cfg.DataDir)
			locked := filepath.Join(scratch, "interrupted")
			if err := os.MkdirAll(locked, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(locked, "upload.jpg"), []byte("plaintext upload"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(locked, 0o500); err != nil { // #nosec G302 -- test directory made unwritable to block removal.
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(locked, 0o700) }) // #nosec G302 -- restores the test directory's default mode.

			app, err := New(ctx, cfg, discardLogger(), nil)
			if app != nil {
				_ = app.Close()
				t.Fatal("startup served with undeletable plaintext scratch")
			}
			if err == nil || !strings.Contains(err.Error(), "refusing to start") || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("startup error = %v, want a refusal naming %q", err, tc.message)
			}

			if err := os.Chmod(locked, 0o700); err != nil { // #nosec G302 -- restores the test directory's default mode.
				t.Fatal(err)
			}
			app, err = New(ctx, cfg, discardLogger(), nil)
			if err != nil {
				t.Fatalf("startup after the operator repaired the scratch: %v", err)
			}
			t.Cleanup(func() { _ = app.Close() })
			if _, err := os.Lstat(locked); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("plaintext scratch survived startup: %v", err)
			}
		})
	}
}
