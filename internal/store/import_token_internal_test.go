package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestImportTokenIsSessionBoundAndOneUse proves the import-token registry spends
// a token once, only for the session that minted it: a replay, another
// session's attempt and an empty session are all refused with the one
// "unknown import token" answer, and another session's attempt does not burn
// the owner's token.
func TestImportTokenIsSessionBoundAndOneUse(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	token, err := st.RegisterImportSource("session-a", "/outside/drag-in.mkv")
	if err != nil {
		t.Fatal(err)
	}
	for _, other := range []SessionID{"session-b", ""} {
		if _, err := st.consumeImportToken(other, token); !errors.Is(err, errUnknownImportToken) {
			t.Fatalf("consume as %q = %v, want unknown import token", other, err)
		}
	}
	path, err := st.consumeImportToken("session-a", token)
	if err != nil || path != "/outside/drag-in.mkv" {
		t.Fatalf("owner consume = %q, %v; want the registered path", path, err)
	}
	if _, err := st.consumeImportToken("session-a", token); !errors.Is(err, errUnknownImportToken) {
		t.Fatalf("replay = %v, want unknown import token", err)
	}
}

// TestImportTokenRequiresSession proves a token cannot be minted without a
// session to bind it to.
func TestImportTokenRequiresSession(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	if _, err := st.RegisterImportSource("", "/outside/drag-in.mkv"); err == nil {
		t.Fatal("RegisterImportSource with no session succeeded")
	}
}

// TestImportTokenExpires proves an unspent token is refused once importTokenTTL
// has elapsed, and that registration sweeps expired tokens from the registry.
func TestImportTokenExpires(t *testing.T) {
	t.Parallel()
	st := openSeeded(t)
	clock := time.Unix(1_800_000_000, 0).UTC()
	st.now = func() time.Time { return clock }
	stale, err := st.RegisterImportSource("session-a", "/outside/stale.mkv")
	if err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(importTokenTTL)
	fresh, err := st.RegisterImportSource("session-a", "/outside/fresh.mkv")
	if err != nil {
		t.Fatal(err)
	}
	st.importTokenMu.Lock()
	_, staleKept := st.importTokens[stale]
	st.importTokenMu.Unlock()
	if staleKept {
		t.Fatal("registration kept an expired token")
	}
	if _, err := st.consumeImportToken("session-a", stale); !errors.Is(err, errUnknownImportToken) {
		t.Fatalf("expired consume = %v, want unknown import token", err)
	}
	clock = clock.Add(importTokenTTL - time.Second)
	if _, err := st.consumeImportToken("session-a", fresh); err != nil {
		t.Fatalf("consume inside TTL = %v", err)
	}
}

// TestTerminateSessionPurgesImportTokens proves logout leaves the session
// nothing to spend, while another session's token survives.
func TestTerminateSessionPurgesImportTokens(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := openSeeded(t)
	expires := time.Now().UTC().Add(time.Hour)
	for _, id := range []string{"a", "b"} {
		if err := st.EnrollDevice(ctx,
			Device{ID: DeviceID("device-" + id), Name: "Browser", Role: DeviceRoleViewer, SecretHash: HashDeviceSecret("s")},
			Session{ID: SessionID("session-" + id), DeviceID: DeviceID("device-" + id), ProfileID: "profile-default", ExpiresAt: expires},
		); err != nil {
			t.Fatal(err)
		}
	}
	tokenA, err := st.RegisterImportSource("session-a", "/outside/a.mkv")
	if err != nil {
		t.Fatal(err)
	}
	tokenB, err := st.RegisterImportSource("session-b", "/outside/b.mkv")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.TerminateSession(ctx, "session-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.consumeImportToken("session-a", tokenA); !errors.Is(err, errUnknownImportToken) {
		t.Fatalf("use after logout = %v, want unknown import token", err)
	}
	if _, err := st.consumeImportToken("session-b", tokenB); err != nil {
		t.Fatalf("other session's token after logout = %v", err)
	}
}
