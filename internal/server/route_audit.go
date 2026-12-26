package server

import (
	"context"
	"log/slog"
	"net/http"
	"slices"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/observability"
)

// adminAuditedRoutes are the private-ui routes that act with, or grant, admin
// or manager authority (GCR-012-C). Each one writes a "privileged operation"
// audit record, as admin GraphQL operations do. Admin authority on the private
// surface is a property of the handler, not of the route's access class, so
// these routes are listed here; a route that demands an admin or manager
// credential joins this list in the change that mounts it.
// TestAuditedRoutesCoverAdminRoutes keeps the list in step with the routes the
// management registry marks admin or manager. createMediaArtworkRouteKey is not
// listed: its command already writes attempt and outcome records through the
// GraphQL handler's recorder (unmatched_artwork.go).
var adminAuditedRoutes = map[string]bool{
	// Privilege bootstrap, admin sign-in and sign-in policy.
	"POST /api/setup":                    true,
	"POST /api/web/promote":              true,
	"POST /api/web/admin-signin":         true,
	"POST /api/admin-signin":             true,
	"POST /api/web/signin-security":      true,
	"POST /api/web/oidc/links":           true,
	"DELETE /api/web/oidc/links":         true,
	"GET /api/guest-links":               true,
	"POST /api/guest-links":              true,
	"POST /api/guest-links/stop":         true,
	"POST /api/pairing-codes":            true,
	"GET /api/pairing-requests":          true,
	"POST /api/pairing-requests/approve": true,
	"POST /api/pairing-requests/deny":    true,
	// Console pre-warm policy.
	"GET " + serviceAdminPath:         true,
	"POST " + serviceAdminPath:        true,
	"GET /api/console/prewarm-config": true,
	"PUT /api/console/prewarm-config": true,
	// Manager data exports and library writes.
	"GET " + subscriptionExportPath:       true,
	"POST " + artworkUploadPattern:        true,
	"POST " + folderArtworkUploadPattern:  true,
	"POST " + mediaUploadsPattern:         true,
	"GET " + mediaUploadPattern:           true,
	"PUT " + mediaUploadPattern:           true,
	"DELETE " + mediaUploadPattern:        true,
	"POST " + mediaUploadPlanPattern:      true,
	"POST " + mediaUploadProposalsPattern: true,
	"POST " + mediaUploadTargetsPattern:   true,
	"POST " + mediaUploadCommitPattern:    true,
}

// routeAudited reports whether a mounted route writes privileged-operation
// audit records: every admin-automation route, every route in
// adminAuditedRoutes, and every /v1 automation mutation. /api/graphql is not
// listed because the GraphQL handler audits each admin field itself.
func routeAudited(method, pattern string) bool {
	if adminAuditedRoutes[method+" "+pattern] {
		return true
	}
	if routeAccessClass(method, pattern) == AccessAdminAutomation {
		return true
	}
	for _, contract := range v1RouteContracts {
		if contract.Method == method && contract.Pattern == pattern {
			return v1AutomationMutation(contract)
		}
	}
	return false
}

// v1AutomationMutation reports whether a /v1 route changes server state for an
// automation credential: any method but GET on a route that accepts a scoped
// developer key or an upload grant minted from one. Device-session routes are
// a client app's own playback and are not automation.
func v1AutomationMutation(contract V1RouteContract) bool {
	if contract.Method == http.MethodGet {
		return false
	}
	return slices.Contains(contract.Credentials, V1CredentialScopedKey) ||
		slices.Contains(contract.Credentials, V1CredentialNotificationService) ||
		slices.Contains(contract.Credentials, V1CredentialUploadGrant)
}

// auditRouteOperation is the audit operation name of a route: the same
// "http:METHOD PATTERN" form the unmatched-artwork command records.
func auditRouteOperation(method, pattern string) string {
	return "http:" + method + " " + pattern
}

// auditRoute wraps an audited route. It records an attempt before the handler
// runs and refuses the request with 503 when that record cannot be written, as
// admin GraphQL mutations do. After the handler it records the outcome, which
// names the actor whose credential the handler resolved; the attempt record
// cannot, because nothing has been resolved yet. The outcome follows the
// response status: below 400 success, 4xx refused, and 5xx or a panic error.
func (s *Server) auditRoute(operation string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := auth.WithResolvedScopeNote(r.Context())
		if r.URL.Path == "/v1/notifications" {
			ctx = context.WithValue(ctx, serviceActorKey{}, new(string))
		}
		r = r.WithContext(ctx)
		recorder := s.auditRecorder()
		if err := recorder.RecordAudit(ctx, observability.AuditRecord{
			Operation: operation,
			Outcome:   observability.AuditAttempt,
		}); err != nil {
			writeErrorCause(w, r, http.StatusServiceUnavailable, "privileged audit unavailable", err)
			return
		}
		tracked, tw := trackResponseWriter(w)
		completed := false
		defer func() {
			outcome := observability.AuditError
			if completed {
				outcome = auditOutcomeForStatus(tracked.statusCode())
			}
			if err := recorder.RecordAudit(ctx, observability.AuditRecord{
				Actor:     routeAuditActor(ctx),
				Operation: operation,
				Outcome:   outcome,
			}); err != nil {
				slog.ErrorContext(ctx, "privileged operation audit failed", "operation", operation, "error", err)
			}
		}()
		next(tw, r)
		completed = true
	}
}

// auditRecorder returns the injected recorder, or one bound to the current
// default logger, where the server's other audit records go.
func (s *Server) auditRecorder() observability.AuditRecorder {
	if s.audit != nil {
		return s.audit
	}
	return observability.NewAuditLogger(nil)
}

func auditOutcomeForStatus(status int) observability.AuditOutcome {
	switch {
	case status >= http.StatusInternalServerError:
		return observability.AuditError
	case status >= http.StatusBadRequest:
		return observability.AuditRefused
	default:
		return observability.AuditSuccess
	}
}

type serviceActorKey struct{}

// routeAuditActor names the credential the handler resolved: ids, the token
// name and tier, never a secret. A request that resolved none, such as a
// refused credential or a password sign-in, is recorded unauthenticated.
func routeAuditActor(ctx context.Context) observability.AuditActor {
	if actor, _ := ctx.Value(serviceActorKey{}).(*string); actor != nil && *actor != "" {
		return observability.AuditActor{Authenticated: true, APIKeyID: *actor}
	}
	scope, ok := auth.ResolvedScopeFromContext(ctx)
	if !ok {
		return observability.AuditActor{}
	}
	return observability.AuditActor{
		Authenticated:  true,
		SessionID:      string(scope.SessionID),
		DeviceID:       string(scope.DeviceID),
		ProfileID:      string(scope.ProfileID),
		APITokenID:     string(scope.APITokenID),
		APITokenName:   scope.APITokenName,
		APITokenAccess: string(scope.APITokenAccess),
		APIKeyID:       string(scope.APIKeyID),
	}
}
