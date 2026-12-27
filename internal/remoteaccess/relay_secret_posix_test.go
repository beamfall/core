//go:build !windows

package remoteaccess

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// feature:self-hosted-relay — a group/other-readable token file is refused at
// dial time and the state is error with a token-free reason (invariant 5).
func TestRelayRefusesInsecureTokenFile(t *testing.T) {
	dir := t.TempDir()
	tokenPath := filepath.Join(dir, relayTokenFile)
	if err := os.WriteFile(tokenPath, []byte("carrier-secret\n"), 0o644); err != nil { // #nosec G306 -- test deliberately loosens the mode to exercise the permission refusal
		t.Fatal(err)
	}
	c := newConfiguredRelay(t, dir)
	_, err := c.Connect(context.Background())
	if err == nil {
		t.Fatal("Connect accepted a 0644 token file")
	}
	state, reason := c.Status()
	if state != RelayError {
		t.Fatalf("state = %q, want error", state)
	}
	if reason == "" {
		t.Fatal("error state with empty reason")
	}
	if !contains(reason, tokenPath) || !contains(reason, "0600") {
		t.Fatalf("error reason = %q, want expected path %q and mode 0600", reason, tokenPath)
	}
	if contains(reason, "carrier-secret") {
		t.Fatal("error reason leaked the token contents")
	}
}

func TestRelayTokenErrorsNamePathAndModeWithoutLeakingSecret(t *testing.T) {
	dir := t.TempDir()
	c := newConfiguredRelay(t, dir)
	_, err := c.Connect(context.Background())
	if err == nil {
		t.Fatal("Connect accepted missing relay token")
	}
	tokenPath := filepath.Join(dir, relayTokenFile)
	if !contains(err.Error(), tokenPath) || !contains(err.Error(), "0600") {
		t.Fatalf("missing-token error = %q, want expected path %q and mode 0600", err.Error(), tokenPath)
	}
	_, reason := c.Status()
	if !contains(reason, tokenPath) || !contains(reason, "0600") {
		t.Fatalf("missing-token reason = %q, want expected path %q and mode 0600", reason, tokenPath)
	}

	if err := os.WriteFile(tokenPath, []byte("  \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = c.Connect(context.Background())
	if err == nil {
		t.Fatal("Connect accepted empty relay token")
	}
	if !contains(err.Error(), tokenPath) || !contains(err.Error(), "0600") {
		t.Fatalf("empty-token error = %q, want expected path %q and mode 0600", err.Error(), tokenPath)
	}
	_, reason = c.Status()
	if !contains(reason, tokenPath) || !contains(reason, "0600") {
		t.Fatalf("empty-token reason = %q, want expected path %q and mode 0600", reason, tokenPath)
	}
}
