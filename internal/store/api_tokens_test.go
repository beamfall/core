package store_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestAPITokenCreateVerifyRoundTrip(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)

	created, secret, err := st.CreateAPIToken(ctx, "ci", now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(secret, "bft_") {
		t.Fatalf("token %q lacks the bft_ prefix", secret)
	}
	if strings.Contains(secret, created.Name) {
		t.Fatal("token string must not embed the name")
	}

	verified, err := st.VerifyAPIToken(ctx, secret, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if verified.ID != created.ID {
		t.Fatalf("verified ID %q, want %q", verified.ID, created.ID)
	}
	if !verified.LastUsedAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("last used %s, want %s", verified.LastUsedAt, now.Add(time.Hour))
	}
}

func TestAPITokenVerifyRejectsBadTokens(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)
	_, secret, err := st.CreateAPIToken(ctx, "ci", now)
	if err != nil {
		t.Fatal(err)
	}

	wrongSecret := secret[:len(secret)-1] + map[bool]string{true: "0", false: "1"}[strings.HasSuffix(secret, "1")]
	bad := []struct {
		name  string
		token string
	}{
		{"empty", ""},
		{"no prefix", strings.TrimPrefix(secret, "bft_")},
		{"malformed", "bft_zz_zz"},
		{"unknown id", "bft_" + strings.Repeat("0", 16) + "_" + strings.Repeat("0", 64)},
		{"wrong secret", wrongSecret},
	}
	for _, tc := range bad {
		if _, err := st.VerifyAPIToken(ctx, tc.token, now); err == nil {
			t.Fatalf("%s: verify succeeded, want error", tc.name)
		} else if !strings.Contains(err.Error(), "invalid API token") {
			t.Fatalf("%s: error %q, want the generic invalid-token error", tc.name, err)
		}
	}
}

func TestAPITokenRevokeIsImmediateAndListed(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)
	created, secret, err := st.CreateAPIToken(ctx, "ci", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeAPIToken(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.VerifyAPIToken(ctx, secret, now); err == nil {
		t.Fatal("revoked token verified")
	} else if !strings.Contains(err.Error(), "invalid API token") {
		t.Fatalf("revoked verify error %q leaks revocation state", err)
	}
	tokens, err := st.APITokens(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 || !tokens[0].Revoked {
		t.Fatalf("list = %+v, want one revoked row", tokens)
	}
	if err := st.RevokeAPIToken(ctx, "missing"); err == nil {
		t.Fatal("revoking an unknown token must fail")
	}
}

func TestAPITokenActivityAttribution(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 6, 12, 12, 0, 0, 0, time.UTC)
	entry := store.ActivityEntry{
		OccurredAt: now,
		Action:     store.ActivityTokenCreate,
		TargetType: "token",
		TargetID:   "abc",
		TokenID:    "tok-1",
	}
	if err := st.AppendActivity(ctx, entry); err != nil {
		t.Fatal(err)
	}
	entries, err := st.ActivityEntries(ctx, store.ActivityQuery{Filter: store.LibraryFilter{Revealed: true, AllLibraries: true}, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 || entries[0].TokenID != "tok-1" {
		t.Fatalf("entries = %+v, want token attribution preserved", entries)
	}
}

// TestAPITokenAccessRoundTrip (CORE-2095): a token keeps the tier it was
// minted with, a plain CreateAPIToken mints a cli token, and an unknown tier is
// refused before anything is written.
func TestAPITokenAccessRoundTrip(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)

	plain, _, err := st.CreateAPIToken(ctx, "plain", now)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Access != store.APITokenAccessCLI {
		t.Fatalf("CreateAPIToken access = %q, want cli", plain.Access)
	}
	for _, access := range []store.APITokenAccess{store.APITokenAccessDiagnostics, store.APITokenAccessAgent} {
		created, secret, err := st.CreateAPITokenWithAccess(ctx, string(access), access, now.Add(24*time.Hour), now)
		if err != nil {
			t.Fatal(err)
		}
		verified, err := st.VerifyAPIToken(ctx, secret, now)
		if err != nil {
			t.Fatal(err)
		}
		if created.Access != access || verified.Access != access {
			t.Fatalf("access created=%q verified=%q, want %q", created.Access, verified.Access, access)
		}
	}
	if got, err := store.ParseAPITokenAccess(""); err != nil || got != store.APITokenAccessCLI {
		t.Fatalf(`ParseAPITokenAccess("") = %q, %v; want cli`, got, err)
	}
	if _, err := store.ParseAPITokenAccess("root"); err == nil {
		t.Fatal(`ParseAPITokenAccess("root") succeeded, want a validation error`)
	}
	if _, _, err := st.CreateAPITokenWithAccess(ctx, "bad", "root", time.Time{}, now); err == nil {
		t.Fatal("CreateAPITokenWithAccess accepted tier root")
	}
}

// TestAPITokenExpiry (CORE-4044): an agent token needs an expiry of at most 90
// days, other tiers may omit one, and a token stops verifying at its expiry.
func TestAPITokenExpiry(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	for name, expiresAt := range map[string]time.Time{
		"none":   {},
		"past":   now.Add(-time.Minute),
		"now":    now,
		"91days": now.Add(store.MaxAgentTokenLifetime + time.Hour),
	} {
		if _, _, err := st.CreateAPITokenWithAccess(ctx, "agent-"+name, store.APITokenAccessAgent, expiresAt, now); err == nil {
			t.Fatalf("agent token with expiry %s was accepted", name)
		}
	}
	if _, _, err := st.CreateAPITokenWithAccess(ctx, "cli-far", store.APITokenAccessCLI, now.AddDate(11, 0, 0), now); err == nil {
		t.Fatal("cli token with an expiry eleven years ahead was accepted")
	}
	if _, _, err := st.CreateAPITokenWithAccess(ctx, "diag-past", store.APITokenAccessDiagnostics, now.Add(-time.Minute), now); err == nil {
		t.Fatal("diagnostics token with a past expiry was accepted")
	}
	if _, _, err := st.CreateAPITokenWithAccess(ctx, "cli-never", store.APITokenAccessCLI, time.Time{}, now); err != nil {
		t.Fatalf("cli token without expiry: %v", err)
	}
	if _, _, err := st.CreateAPITokenWithAccess(ctx, "diag-long", store.APITokenAccessDiagnostics, now.Add(365*24*time.Hour), now); err != nil {
		t.Fatalf("diagnostics token with a one-year expiry: %v", err)
	}

	expiresAt := now.Add(store.MaxAgentTokenLifetime)
	created, secret, err := st.CreateAPITokenWithAccess(ctx, "agent", store.APITokenAccessAgent, expiresAt, now)
	if err != nil {
		t.Fatal(err)
	}
	if !created.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("created expiry = %v, want %v", created.ExpiresAt, expiresAt)
	}
	if _, err := st.VerifyAPIToken(ctx, secret, expiresAt.Add(-time.Millisecond)); err != nil {
		t.Fatalf("verify before expiry: %v", err)
	}
	if _, err := st.VerifyAPIToken(ctx, secret, expiresAt); err == nil {
		t.Fatal("token verified at its expiry")
	}
	tokens, err := st.APITokens(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range tokens {
		if token.ID == created.ID && !token.ExpiresAt.Equal(expiresAt) {
			t.Fatalf("listed expiry = %v, want %v", token.ExpiresAt, expiresAt)
		}
		if token.Name == "cli-never" && !token.ExpiresAt.IsZero() {
			t.Fatalf("cli-never listed expiry = %v, want none", token.ExpiresAt)
		}
	}
}
