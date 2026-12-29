package app

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestConfigureAgentAccessWarnsAboutRefusedTokens (CORE-4044): an upgraded
// server that still holds a live agent token but runs with agent access off
// logs a warning naming the token and the exact setting; revoked and expired
// tokens are not mentioned, and the setting reaches the auth service.
func TestConfigureAgentAccessWarnsAboutRefusedTokens(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Now().UTC()
	if _, _, err := st.CreateAPITokenWithAccess(ctx, "unraid-mcp", store.APITokenAccessAgent, now.Add(time.Hour), now); err != nil {
		t.Fatal(err)
	}
	revoked, _, err := st.CreateAPITokenWithAccess(ctx, "old-probe", store.APITokenAccessDiagnostics, time.Time{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.RevokeAPIToken(ctx, revoked.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CreateAPIToken(ctx, "ops-cli", now); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	service := auth.NewService(st)
	access, err := configureAgentAccess(ctx, st, service, config.Config{AgentAccess: "off"}, logger)
	if err != nil || access != auth.AgentAccessOff || service.AgentAccess() != auth.AgentAccessOff {
		t.Fatalf("configureAgentAccess = %q, %v", access, err)
	}
	text := logs.String()
	if !strings.Contains(text, "unraid-mcp") || !strings.Contains(text, "BEAMFALL_AGENT_ACCESS=agent") || !strings.Contains(text, "level=WARN") {
		t.Fatalf("warning = %s, want the agent token and the setting", text)
	}
	if strings.Contains(text, "old-probe") || strings.Contains(text, "ops-cli") {
		t.Fatalf("warning mentions a token the setting does not refuse: %s", text)
	}

	logs.Reset()
	if auth.AgentAPICompiled {
		if _, err := configureAgentAccess(ctx, st, service, config.Config{AgentAccess: "agent"}, logger); err != nil {
			t.Fatal(err)
		}
		if logs.Len() != 0 || service.AgentAccess() != auth.AgentAccessAgent {
			t.Fatalf("agent access agent: logs=%s access=%s", logs.String(), service.AgentAccess())
		}
	} else if _, err := configureAgentAccess(ctx, st, service, config.Config{AgentAccess: "agent"}, logger); err == nil {
		t.Fatal("a build without the agent API accepted agent access agent")
	}
}

// TestNeverExpiringAgentTokens (CORE-4044): a live agent token minted before
// expiries existed is flagged for rotation; expiring, revoked and lower-tier
// tokens are not.
func TestNeverExpiringAgentTokens(t *testing.T) {
	t.Parallel()
	later := time.Now().Add(time.Hour)
	tokens := []store.APIToken{
		{Name: "legacy-agent", Access: store.APITokenAccessAgent},
		{Name: "rotated-agent", Access: store.APITokenAccessAgent, ExpiresAt: later},
		{Name: "revoked-agent", Access: store.APITokenAccessAgent, Revoked: true},
		{Name: "diag", Access: store.APITokenAccessDiagnostics},
	}
	got := neverExpiringAgentTokens(tokens)
	if len(got) != 1 || got[0].Name != "legacy-agent" {
		t.Fatalf("neverExpiringAgentTokens = %+v, want only legacy-agent", got)
	}
}
