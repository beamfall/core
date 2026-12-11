package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestAgentAccessMatrix (CORE-4044): each agent access setting admits exactly
// the token tiers at or below it; a build without the agent API admits cli
// tokens only, whatever is configured.
func TestAgentAccessMatrix(t *testing.T) {
	st := storetest.Open(t)
	ctx := t.Context()
	now := time.Now().UTC()
	secrets := map[store.APITokenAccess]string{}
	for _, tier := range []store.APITokenAccess{store.APITokenAccessCLI, store.APITokenAccessDiagnostics, store.APITokenAccessAgent} {
		_, secret, err := st.CreateAPITokenWithAccess(ctx, string(tier), tier, now.Add(24*time.Hour), now)
		if err != nil {
			t.Fatal(err)
		}
		secrets[tier] = secret
	}
	want := map[AgentAccess]map[store.APITokenAccess]bool{
		AgentAccessOff:         {store.APITokenAccessCLI: true},
		AgentAccessDiagnostics: {store.APITokenAccessCLI: true, store.APITokenAccessDiagnostics: AgentAPICompiled},
		AgentAccessAgent:       {store.APITokenAccessCLI: true, store.APITokenAccessDiagnostics: AgentAPICompiled, store.APITokenAccessAgent: AgentAPICompiled},
	}
	for access, tiers := range want {
		service := NewService(st)
		service.SetAgentAccess(access)
		for tier, secret := range secrets {
			scope, err := service.ScopeFromAPIToken(ctx, secret)
			if tiers[tier] {
				if err != nil {
					t.Fatalf("access %s, %s token: %v", access, tier, err)
				}
				if scope.APITokenAccess != tier || scope.APITokenName != string(tier) {
					t.Fatalf("access %s, %s token scope access=%q name=%q", access, tier, scope.APITokenAccess, scope.APITokenName)
				}
				continue
			}
			if err == nil || !AgentAccessRefused(err) {
				t.Fatalf("access %s, %s token error = %v, want an agent access refusal", access, tier, err)
			}
			if strings.Contains(err.Error(), secret) || (AgentAPICompiled && !strings.Contains(err.Error(), AgentAccessEnv)) {
				t.Fatalf("refusal %q must name %s and never echo the secret", err, AgentAccessEnv)
			}
		}
	}
	// The zero-value service fails closed: off.
	if _, err := NewService(st).ScopeFromAPIToken(ctx, secrets[store.APITokenAccessAgent]); !AgentAccessRefused(err) {
		t.Fatalf("default service admitted an agent token: %v", err)
	}
}

func TestParseAgentAccess(t *testing.T) {
	for value, want := range map[string]AgentAccess{"": AgentAccessOff, "off": AgentAccessOff, " Agent ": AgentAccessAgent, "diagnostics": AgentAccessDiagnostics} {
		got, err := ParseAgentAccess(value)
		if !AgentAPICompiled && want != AgentAccessOff {
			if err == nil {
				t.Fatalf("ParseAgentAccess(%q) succeeded in a build without the agent API", value)
			}
			continue
		}
		if err != nil || got != want {
			t.Fatalf("ParseAgentAccess(%q) = %q, %v; want %q", value, got, err, want)
		}
	}
	if _, err := ParseAgentAccess("all"); err == nil {
		t.Fatal(`ParseAgentAccess("all") succeeded`)
	}
}
