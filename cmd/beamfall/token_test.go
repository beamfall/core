package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store"
)

// TestTokenCreateAccessTier (CORE-2095): `token create --access` mints the
// named tier offline and refuses an unknown tier before touching the store.
func TestTokenCreateAccessTier(t *testing.T) {
	if !auth.AgentAPICompiled {
		t.Skip("agent API compiled out; TestTokenCreateRefusesElevatedTierWithoutAgentAPI covers this build")
	}
	dir := t.TempDir()
	t.Setenv("BEAMFALL_DATA_DIR", dir)
	ctx := context.Background()

	err := tokenCreate(ctx, []string{"--name", "x", "--access", "root"}, &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "token access must be") {
		t.Fatalf("--access root error = %v, want tier validation", err)
	}
	var out strings.Builder
	if err := tokenCreate(ctx, []string{"--name", "probe", "--access", "diagnostics"}, &out); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, dir, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	verified, err := st.VerifyAPIToken(ctx, strings.TrimSpace(out.String()), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if verified.Access != store.APITokenAccessDiagnostics {
		t.Fatalf("access = %q, want diagnostics", verified.Access)
	}
}

// TestParseTokenExpiry (CORE-4044): --expires takes days, a Go duration, a
// date (midnight UTC) or an RFC 3339 time, and refuses anything else.
func TestParseTokenExpiry(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Time{
		"":                     {},
		"30d":                  now.Add(30 * 24 * time.Hour),
		"720h":                 now.Add(720 * time.Hour),
		"2027-03-01":           time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC),
		"2027-03-01T10:00:00Z": time.Date(2027, 3, 1, 10, 0, 0, 0, time.UTC),
	} {
		got, err := parseTokenExpiry(value, now)
		if err != nil || !got.Equal(want) {
			t.Fatalf("parseTokenExpiry(%q) = %v, %v; want %v", value, got, err, want)
		}
	}
	for _, value := range []string{"0d", "-1d", "xd", "-5h", "tomorrow", "3651d", "200000d"} {
		if _, err := parseTokenExpiry(value, now); err == nil {
			t.Fatalf("parseTokenExpiry(%q) succeeded, want an error", value)
		}
	}
}

// TestTokenCreateAgentNeedsExpiry (CORE-4044): an agent token needs --expires
// within 90 days; the store refuses a longer one.
func TestTokenCreateAgentNeedsExpiry(t *testing.T) {
	if !auth.AgentAPICompiled {
		t.Skip("agent API compiled out; TestTokenCreateRefusesElevatedTierWithoutAgentAPI covers this build")
	}
	t.Setenv("BEAMFALL_DATA_DIR", t.TempDir())
	ctx := context.Background()
	if err := tokenCreate(ctx, []string{"--name", "a", "--access", "agent"}, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "--expires is required") {
		t.Fatalf("agent without --expires error = %v", err)
	}
	if err := tokenCreate(ctx, []string{"--name", "a", "--access", "agent", "--expires", "120d"}, &strings.Builder{}); err == nil || !strings.Contains(err.Error(), "90 days") {
		t.Fatalf("agent --expires 120d error = %v", err)
	}
	var out strings.Builder
	if err := tokenCreate(ctx, []string{"--name", "a", "--access", "agent", "--expires", "30d"}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(strings.TrimSpace(out.String()), "bft_") {
		t.Fatalf("agent token output = %q", out.String())
	}
}

func TestTokenCreateRefusesElevatedTierWithoutAgentAPI(t *testing.T) {
	if auth.AgentAPICompiled {
		t.Skip("agent API compiled in")
	}
	t.Setenv("BEAMFALL_DATA_DIR", t.TempDir())
	for _, access := range []string{"diagnostics", "agent"} {
		err := tokenCreate(context.Background(), []string{"--name", "x", "--access", access, "--expires", "30d"}, &strings.Builder{})
		if err == nil || !strings.Contains(err.Error(), "only cli tokens") {
			t.Fatalf("--access %s error = %v", access, err)
		}
	}
}
