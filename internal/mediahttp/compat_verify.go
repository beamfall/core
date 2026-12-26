package mediahttp

import (
	"context"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/streamtoken"
)

// SetCompatDecisionResolver wires the server-owned compatibility resolver into
// the shared Stream Token service.
func (h *Handler) SetCompatDecisionResolver(resolver streamtoken.DecisionResolver) {
	if h.tokens != nil {
		h.tokens.SetCompatDecisionResolver(resolver)
	}
}

func (h *Handler) verifyCompatDecision(ctx context.Context, authenticated streamtoken.AuthenticatedGrant, scope auth.Scope) (streamtoken.Grant, error) {
	// VerifyAuthenticated already enforces the compat decision.
	return h.tokens.VerifyAuthenticated(ctx, authenticated, scope)
}
