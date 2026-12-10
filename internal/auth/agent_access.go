package auth

import (
	"errors"
	"fmt"
	"strings"

	"github.com/beamfall/core/internal/store"
)

// AgentAccess is the server-wide ceiling on admin API token tiers (CORE-4044).
// It bounds which tokens authenticate at all, above whatever a token's own tier
// allows: a cli token always authenticates, a diagnostics token only when the
// ceiling is diagnostics or agent, and an agent token only when it is agent.
// The ceiling is set by the operator in configuration (BEAMFALL_AGENT_ACCESS or
// --agent-access) and never through the API, so no token can raise it.
type AgentAccess string

const (
	// AgentAccessOff refuses diagnostics and agent tokens and hides the agent
	// fields (agentCatalog, diagnosticsBundle). It is the default.
	AgentAccessOff AgentAccess = "off"
	// AgentAccessDiagnostics admits diagnostics tokens; agent tokens stay
	// refused.
	AgentAccessDiagnostics AgentAccess = "diagnostics"
	// AgentAccessAgent admits every tier.
	AgentAccessAgent AgentAccess = "agent"
)

// AgentAccessEnv and AgentAccessFlag name the setting in operator-facing
// messages, so a refusal and the startup warning say exactly what to change.
const (
	AgentAccessEnv  = "BEAMFALL_AGENT_ACCESS"
	AgentAccessFlag = "--agent-access"
)

// ParseAgentAccess validates a ceiling name; empty means off. A build compiled
// without the agent API (beamfall_noagent, implied by beamfall_appstore)
// accepts only off.
func ParseAgentAccess(value string) (AgentAccess, error) {
	access := AgentAccess(strings.ToLower(strings.TrimSpace(value)))
	switch access {
	case "":
		return AgentAccessOff, nil
	case AgentAccessOff:
		return access, nil
	case AgentAccessDiagnostics, AgentAccessAgent:
		if !AgentAPICompiled {
			return "", fmt.Errorf("agent access %q is not available: this build has no agent API", access)
		}
		return access, nil
	default:
		return "", fmt.Errorf("agent access must be off, diagnostics or agent, not %q", value)
	}
}

// Enabled reports whether any elevated tier is admitted, which is also whether
// the agent fields exist on this server.
func (a AgentAccess) Enabled() bool {
	return AgentAPICompiled && (a == AgentAccessDiagnostics || a == AgentAccessAgent)
}

// Permits reports whether a token of the given tier may authenticate under
// this ceiling. cli tokens always may; an unknown ceiling admits nothing above
// cli.
func (a AgentAccess) Permits(tier store.APITokenAccess) bool {
	switch tier {
	case store.APITokenAccessCLI:
		return true
	case store.APITokenAccessDiagnostics:
		return a.Enabled()
	case store.APITokenAccessAgent:
		return AgentAPICompiled && a == AgentAccessAgent
	default:
		return false
	}
}

// RequiredAgentAccess is the lowest ceiling that admits a token tier.
func RequiredAgentAccess(tier store.APITokenAccess) AgentAccess {
	switch tier {
	case store.APITokenAccessDiagnostics:
		return AgentAccessDiagnostics
	case store.APITokenAccessAgent:
		return AgentAccessAgent
	default:
		return AgentAccessOff
	}
}

// AgentAccessRefusedError is returned for a token whose secret verified but
// whose tier is above the server's ceiling. Only a caller holding a valid
// token secret can see it, so naming the setting leaks nothing an attacker
// without the secret could learn.
type AgentAccessRefusedError struct {
	Tier     store.APITokenAccess
	Required AgentAccess
	// TokenID and TokenName identify the verified token so a refusal can be
	// attributed in the audit log; neither is the secret.
	TokenID   string
	TokenName string
}

func (e *AgentAccessRefusedError) Error() string {
	if !AgentAPICompiled {
		return fmt.Sprintf("%s tokens are not accepted: this build has no agent API", e.Tier)
	}
	return fmt.Sprintf("%s tokens are refused: agent access is below %s on this server; the operator must set %s=%s (or %s %s)",
		e.Tier, e.Required, AgentAccessEnv, e.Required, AgentAccessFlag, e.Required)
}

// AgentAccessRefused reports whether err is a token-tier refusal under the
// server's agent access ceiling.
func AgentAccessRefused(err error) bool {
	var refused *AgentAccessRefusedError
	return errors.As(err, &refused)
}
