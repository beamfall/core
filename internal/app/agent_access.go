package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/store"
)

// configureAgentAccess applies the operator's agent API posture (CORE-4044)
// to the auth service and warns, loudly, about live tokens the posture now
// refuses: a server upgraded with diagnostics or agent tokens defaults to off,
// and its operator has to opt back in.
func configureAgentAccess(ctx context.Context, st *store.Store, authService *auth.Service, cfg config.Config, logger *slog.Logger) (auth.AgentAccess, error) {
	access, err := auth.ParseAgentAccess(cfg.AgentAccess)
	if err != nil {
		return "", fmt.Errorf("%s: %w", auth.AgentAccessEnv, err)
	}
	authService.SetAgentAccess(access)
	tokens, err := st.APITokens(ctx)
	if err != nil {
		logger.Warn("agent access: could not list API tokens to check for refused tiers", "error", err)
		return access, nil
	}
	now := time.Now()
	if access == auth.AgentAccessAgent {
		for _, token := range neverExpiringAgentTokens(tokens) {
			logger.Warn(fmt.Sprintf("AGENT ACCESS: agent token %q has no expiry (minted before expiries existed); replace it with one minted using --expires and revoke this one", token.Name),
				"api_token_id", token.ID, "api_token_name", token.Name)
		}
	}
	refused := refusedAPITokens(tokens, access, now)
	if len(refused) == 0 {
		return access, nil
	}
	for _, token := range refused {
		required := auth.RequiredAgentAccess(token.Access)
		logger.Warn(fmt.Sprintf("AGENT ACCESS: API token %q (%s tier) is refused because agent access is %s; to keep it working set %s=%s (or %s %s) and restart",
			token.Name, token.Access, access, auth.AgentAccessEnv, required, auth.AgentAccessFlag, required),
			"api_token_id", token.ID, "api_token_name", token.Name, "access", string(token.Access),
			"agent_access", string(access), "setting", auth.AgentAccessEnv)
	}
	return access, nil
}

// neverExpiringAgentTokens lists live agent tokens without an expiry. Only
// tokens minted before CORE-4044 can be in this state; they keep working, and
// the operator is told to rotate them.
func neverExpiringAgentTokens(tokens []store.APIToken) []store.APIToken {
	var out []store.APIToken
	for _, token := range tokens {
		if !token.Revoked && token.Access == store.APITokenAccessAgent && token.ExpiresAt.IsZero() {
			out = append(out, token)
		}
	}
	return out
}

// refusedAPITokens lists live tokens (not revoked, not expired) whose tier the
// agent access ceiling refuses.
func refusedAPITokens(tokens []store.APIToken, access auth.AgentAccess, now time.Time) []store.APIToken {
	var refused []store.APIToken
	for _, token := range tokens {
		if token.Revoked || (!token.ExpiresAt.IsZero() && !now.Before(token.ExpiresAt)) {
			continue
		}
		if !access.Permits(token.Access) {
			refused = append(refused, token)
		}
	}
	return refused
}
