package graph

import (
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
)

// allowAgentAccess raises a test handler's agent access to agent so
// diagnostics and agent tokens authenticate (CORE-4044); the server default,
// off, refuses them. A build without the agent API cannot admit those tiers,
// so the calling test is skipped there.
func allowAgentAccess(t *testing.T, h *Handler) {
	t.Helper()
	if !auth.AgentAPICompiled {
		t.Skip("this build has no agent API (beamfall_noagent or beamfall_appstore)")
	}
	h.auth.SetAgentAccess(auth.AgentAccessAgent)
	h.SetAgentAccess(auth.AgentAccessAgent, h.agentAllowProfiles)
}

// exposeAgentFields turns agent access on where the build has it, without
// skipping elsewhere, for tests that sweep every registered admin field: with
// access off the agent fields answer as unknown rather than reaching the gate
// under test. A build without the agent API never registers them.
func exposeAgentFields(h *Handler) {
	if !auth.AgentAPICompiled {
		return
	}
	if h.auth != nil {
		h.auth.SetAgentAccess(auth.AgentAccessAgent)
	}
	h.SetAgentAccess(auth.AgentAccessAgent, h.agentAllowProfiles)
}

// testTokenExpiry is a mint-time expiry every tier accepts, agent included.
func testTokenExpiry() time.Time {
	return time.Now().UTC().Add(24 * time.Hour)
}
