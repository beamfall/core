package livetune

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/streamtoken"
)

type liveResolver struct {
	id string
	ok bool
}

func (r *liveResolver) Resolve(context.Context, string, streamtoken.DecisionWant) (string, bool, error) {
	return r.id, r.ok, nil
}

func TestHandlerRejectsInvalidatedCompatDecision(t *testing.T) {
	st := storetest.Open(t)
	authService := auth.NewService(st)
	now := time.Unix(100, 0).UTC()
	tokens := streamtoken.NewService([]byte("test-token-key"), func() time.Time { return now })
	resolver := &liveResolver{id: "decision-1", ok: true}
	tokens.SetCompatDecisionResolver(resolver)
	scope, err := authService.Scope(context.Background(), "session-default")
	if err != nil {
		t.Fatal(err)
	}
	grant := streamtoken.Grant{
		Target: streamtoken.TargetMediaLive, MediaID: "media-live",
		DeviceID: scope.DeviceID, SessionID: scope.SessionID, ProfileID: scope.ProfileID,
		ExpiresAt: now.Add(time.Minute),
	}.WithLiveRendition(string(RenditionRemux))
	token, err := tokens.Issue(context.Background(), grant)
	if err != nil {
		t.Fatal(err)
	}
	resolver.ok, resolver.id = false, ""
	// Manager and store are nil: rejection must happen before either is touched.
	h := NewHandler(nil, nil, authService, tokens)
	req := httptest.NewRequest(http.MethodGet, RoutePrefix+token+"/"+string(RenditionRemux)+"/index.m3u8", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 for an invalidated compat decision", rec.Code)
	}
}
