package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/beamfall/core/internal/observability"
	"github.com/beamfall/core/internal/store"
)

type capturedAuditRecords struct {
	mu      sync.Mutex
	records []observability.AuditRecord
}

func (c *capturedAuditRecords) RecordAudit(_ context.Context, record observability.AuditRecord) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, record)
	return nil
}

func (c *capturedAuditRecords) take() []observability.AuditRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	records := c.records
	c.records = nil
	return records
}

type failingRouteAuditRecorder struct{}

func (failingRouteAuditRecorder) RecordAudit(context.Context, observability.AuditRecord) error {
	return errors.New("injected audit failure")
}

// v1AutomationMutationRoutes pins the /v1 routes that change server state for
// an automation credential. A new one joins this list, and the audit, in the
// change that adds it.
var v1AutomationMutationRoutes = []string{
	"POST /v1/playback-control",
	"POST /v1/notification-services",
	"POST /v1/notifications",
	"POST /v1/scans",
	"POST /v1/backups/media",
	"POST /v1/backups/{libraryID}/uploads",
	"PUT /v1/backups/{libraryID}/uploads/{uploadID}",
	"POST /v1/backups/{libraryID}/uploads/{uploadID}/finalize",
	"DELETE /v1/backups/{libraryID}/uploads/{uploadID}",
}

// TestV1AutomationMutationsAreAudited pins the derived set of audited /v1
// routes (GCR-012-C) against v1AutomationMutationRoutes, so a credential or
// method change that drops a route from the audit fails here.
func TestV1AutomationMutationsAreAudited(t *testing.T) {
	t.Parallel()
	var audited []string
	for _, contract := range v1RouteContracts {
		if routeAudited(contract.Method, contract.Pattern) {
			audited = append(audited, contract.Method+" "+contract.Pattern)
		}
	}
	slices.Sort(audited)
	want := slices.Clone(v1AutomationMutationRoutes)
	slices.Sort(want)
	if !slices.Equal(audited, want) {
		t.Fatalf("audited /v1 routes = %v, want %v", audited, want)
	}
}

// TestAuditedRoutesCoverAdminRoutes ties the admin audit list to the routes
// the management registry documents as admin or manager only, and to the
// mounted route table.
func TestAuditedRoutesCoverAdminRoutes(t *testing.T) {
	t.Parallel()
	for _, contract := range managementRouteContracts {
		key := contract.Method + " " + contract.Pattern
		adminOnly := strings.Contains(contract.Note, "(admin)") || strings.Contains(contract.Authorization, "manager")
		if !adminOnly || key == createMediaArtworkRouteKey {
			continue
		}
		if !routeAudited(contract.Method, contract.Pattern) {
			t.Errorf("%s is admin or manager only but writes no audit record", key)
		}
	}
	mounted := map[string]bool{}
	for _, route := range newTestServer(t).Routes() {
		mounted[route.Method+" "+route.Pattern] = true
	}
	for key := range adminAuditedRoutes {
		if !mounted[key] {
			t.Errorf("adminAuditedRoutes lists %s, which is not mounted", key)
		}
	}
	if routeAudited(http.MethodPost, "/api/graphql") {
		t.Error("/api/graphql is audited per field by the GraphQL handler, not per request")
	}
}

// TestEveryAuditedRouteRecordsAttemptAndOutcome drives every audited route
// through ServeHTTP and requires an attempt record before the handler and an
// outcome record after it, both named for the route. Routes outside the audit
// write none. The request carries an unusable credential so it passes the
// access-policy layer and reaches the handler, which refuses it.
func TestEveryAuditedRouteRecordsAttemptAndOutcome(t *testing.T) {
	t.Parallel()
	srv, _ := newTestServerWithStore(t)
	captured := &capturedAuditRecords{}
	srv.audit = captured

	serve := func(method, pattern string) []observability.AuditRecord {
		req := newJSONRequest(method, concreteRoutePath(pattern), strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer bfk_invalid")
		srv.ServeHTTP(httptest.NewRecorder(), req)
		return captured.take()
	}

	count := 0
	for _, route := range srv.Routes() {
		if !routeAudited(route.Method, route.Pattern) {
			continue
		}
		count++
		key := route.Method + " " + route.Pattern
		records := serve(route.Method, route.Pattern)
		if len(records) != 2 {
			t.Errorf("%s wrote %d audit records, want attempt and outcome: %+v", key, len(records), records)
			continue
		}
		operation := auditRouteOperation(route.Method, route.Pattern)
		if records[0].Operation != operation || records[0].Outcome != observability.AuditAttempt {
			t.Errorf("%s first record = %+v, want %s attempt", key, records[0], operation)
		}
		if records[1].Operation != operation || records[1].Outcome == observability.AuditAttempt {
			t.Errorf("%s second record = %+v, want %s outcome", key, records[1], operation)
		}
	}
	if want := len(adminAuditedRoutes) + len(v1AutomationMutationRoutes); count != want {
		t.Errorf("swept %d audited routes, want %d", count, want)
	}

	for _, route := range []Route{
		{Method: http.MethodGet, Pattern: "/health"},
		{Method: http.MethodGet, Pattern: "/v1/libraries"},
		{Method: http.MethodPost, Pattern: "/v1/media/{mediaID}/playback-info"},
	} {
		if records := serve(route.Method, route.Pattern); len(records) != 0 {
			t.Errorf("%s %s is not audited but wrote %+v", route.Method, route.Pattern, records)
		}
	}
}

// TestRouteAuditNamesTheResolvedActor proves the outcome record names the
// credential the handler resolved: an allowed scan names the ingest key, a
// key without the scope is refused under its own id, and an unknown key is
// refused unauthenticated.
func TestRouteAuditNamesTheResolvedActor(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	captured := &capturedAuditRecords{}
	srv.audit = captured
	scanRoot := t.TempDir()
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{scanRoot}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}
	ingestKey := mintKey(t, st, "ingest", "", store.ScopeIngest)
	catalogKey := mintKey(t, st, "catalog", "", store.ScopeReadCatalog)
	body := `{"libraryID":"library-local"}`

	for _, tc := range []struct {
		name    string
		key     string
		status  int
		outcome observability.AuditOutcome
		named   bool
	}{
		{"ingest key", ingestKey, http.StatusAccepted, observability.AuditSuccess, true},
		{"catalog key", catalogKey, http.StatusForbidden, observability.AuditRefused, true},
		{"unknown key", "bfk_unknown", http.StatusUnauthorized, observability.AuditRefused, false},
	} {
		rec := v1Post(t, srv, "/v1/scans", tc.key, body)
		if rec.Code != tc.status {
			t.Fatalf("%s POST /v1/scans = %d, want %d: %s", tc.name, rec.Code, tc.status, rec.Body.String())
		}
		records := captured.take()
		if len(records) != 2 {
			t.Fatalf("%s wrote %d audit records, want 2: %+v", tc.name, len(records), records)
		}
		outcome := records[1]
		if outcome.Outcome != tc.outcome {
			t.Errorf("%s outcome = %s, want %s", tc.name, outcome.Outcome, tc.outcome)
		}
		if tc.named && (!outcome.Actor.Authenticated || outcome.Actor.APIKeyID == "") {
			t.Errorf("%s outcome actor = %+v, want the key's id", tc.name, outcome.Actor)
		}
		if !tc.named && outcome.Actor != (observability.AuditActor{}) {
			t.Errorf("%s outcome actor = %+v, want unauthenticated", tc.name, outcome.Actor)
		}
		if strings.Contains(outcome.Actor.APIKeyID, "bfk_") || strings.Contains(outcome.Actor.APITokenName, "bfk_") {
			t.Errorf("%s outcome actor carries key material: %+v", tc.name, outcome.Actor)
		}
	}
}

// TestRouteAuditFailureRefusesTheOperation proves the audit is fail-closed:
// when the attempt record cannot be written the route answers 503 and its
// handler never runs.
func TestRouteAuditFailureRefusesTheOperation(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	srv.audit = failingRouteAuditRecorder{}
	if err := st.SetLibraryRoots(context.Background(), "library-local", []string{t.TempDir()}); err != nil {
		t.Fatalf("SetLibraryRoots: %v", err)
	}
	var enqueued atomic.Int32
	srv.SetV1ScanEnqueuer(func(context.Context, store.LibraryID, string) (store.JobID, error) {
		enqueued.Add(1)
		return "job-1", nil
	})
	rec := v1Post(t, srv, "/v1/scans", mintKey(t, st, "ingest", "", store.ScopeIngest), `{"libraryID":"library-local"}`)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "privileged audit unavailable") {
		t.Fatalf("POST /v1/scans with failing audit = %d %s, want 503", rec.Code, rec.Body.String())
	}
	if n := enqueued.Load(); n != 0 {
		t.Fatalf("scan enqueued %d times despite the failed audit", n)
	}
}
