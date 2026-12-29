package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/observability"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestAgentAccessFieldMatrix (CORE-4044): setting × token tier × field. A
// tier above the setting is refused with a message naming the setting; with
// the setting off the agent fields do not exist; otherwise the dispatcher's
// tier rules apply (the catalog and bundle are admin reads a cli token cannot
// reach).
func TestAgentAccessFieldMatrix(t *testing.T) {
	t.Parallel()
	if !auth.AgentAPICompiled {
		t.Skip("this build has no agent API")
	}
	st := storetest.Open(t)
	authorizers := map[store.APITokenAccess]func(*http.Request){}
	for _, tier := range []store.APITokenAccess{store.APITokenAccessCLI, store.APITokenAccessDiagnostics, store.APITokenAccessAgent} {
		authorizers[tier] = tokenAuthorizer(t, st, tier)
	}
	fields := map[string]string{
		"agentCatalog":      `{"query":"query { agentCatalog { guide } }"}`,
		"diagnosticsBundle": `{"query":"query { diagnosticsBundle { goVersion } }"}`,
		"jobs":              `{"query":"query { jobs { id } }"}`,
	}
	const (
		ok       = "ok"
		refused  = "refused"
		unknown  = "unknown"
		adminReq = "admin"
	)
	agentField := map[string]bool{"agentCatalog": true, "diagnosticsBundle": true}
	expect := func(access auth.AgentAccess, tier store.APITokenAccess, field string) string {
		switch {
		case !access.Permits(tier):
			return refused
		case agentField[field] && !access.Enabled():
			return unknown
		case tier == store.APITokenAccessCLI:
			return adminReq
		default:
			return ok
		}
	}
	for _, access := range []auth.AgentAccess{auth.AgentAccessOff, auth.AgentAccessDiagnostics, auth.AgentAccessAgent} {
		h := newTestHandlerWithStore(st)
		h.auth.SetAgentAccess(access)
		h.SetAgentAccess(access, false)
		for tier, authorize := range authorizers {
			for field, body := range fields {
				want := expect(access, tier, field)
				data, errs := postAnyStatus(t, h, body, authorize)
				got := ok
				if len(errs) > 0 {
					msg := errs[0].Message
					switch {
					case strings.Contains(msg, auth.AgentAccessEnv) && strings.Contains(msg, "refused"):
						got = refused
					case strings.Contains(msg, "unknown top-level field"):
						got = unknown
					case msg == "admin session required":
						got = adminReq
					default:
						got = "error: " + msg
					}
				} else if len(data) == 0 {
					got = "no data"
				}
				if got != want {
					t.Errorf("access=%s tier=%s field=%s: got %s, want %s", access, tier, field, got, want)
				}
			}
		}
	}
}

// TestAgentFieldsHiddenFromSessionsWhenOff (CORE-4044): with agent access off
// even an admin session sees no agent fields.
func TestAgentFieldsHiddenFromSessionsWhenOff(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	openManagerAdminSession(t, st)
	h := newTestHandlerWithStore(st)
	for _, body := range []string{`{"query":"query { agentCatalog { guide } }"}`, `{"query":"query { diagnosticsBundle { goVersion } }"}`} {
		_, errs := post(t, h, body, authorizeManager)
		if len(errs) != 1 || !strings.Contains(errs[0].Message, "unknown top-level field") {
			t.Fatalf("%s with agent access off: errors = %#v, want unknown field", body, errs)
		}
	}
}

// TestDiagnosticsProfilesNeedOptIn (CORE-4044): the bundle carries logs and
// stats by default; profiles need agentAllowProfiles.
func TestDiagnosticsProfilesNeedOptIn(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	allowAgentAccess(t, h)
	authorize := tokenAuthorizer(t, st, store.APITokenAccessAgent)
	const plain = `{"query":"query { diagnosticsBundle { goVersion logs { available } } }"}`
	if data, errs := post(t, h, plain, authorize); len(errs) != 0 || len(data["diagnosticsBundle"]) == 0 {
		t.Fatalf("bundle without profiles: data=%v errors=%#v", data, errs)
	}
	const withProfiles = `{"query":"query { diagnosticsBundle(profiles:[\"heap\"]) { profiles { name } } }"}`
	_, errs := post(t, h, withProfiles, authorize)
	if len(errs) != 1 || !strings.Contains(errs[0].Message, "BEAMFALL_AGENT_ALLOW_PROFILES") {
		t.Fatalf("profiles while off: errors = %#v, want the opt-in refusal", errs)
	}
	h.SetAgentAccess(auth.AgentAccessAgent, true)
	if _, errs := post(t, h, withProfiles, authorize); len(errs) != 0 {
		t.Fatalf("profiles while on: errors = %#v", errs)
	}
}

// TestAPITokenMutationAuditNamesTokenNotSecret (CORE-4044): an admin mutation
// made with an API token is audited with the token's id, name and tier, the
// field and the outcome, and the record never carries the secret.
func TestAPITokenMutationAuditNamesTokenNotSecret(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	allowAgentAccess(t, h)
	created, secret, err := st.CreateAPITokenWithAccess(t.Context(), "ops-agent", store.APITokenAccessAgent, testTokenExpiry(), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	logged := observability.NewAuditLogger(slog.New(slog.NewJSONHandler(&output, nil)))
	audit := &recordingAudit{}
	h.SetAuditRecorder(teeAudit{audit, logged})

	authorize := func(req *http.Request) { req.Header.Set("Authorization", "Bearer "+secret) }
	_, _ = post(t, h, `{"query":"mutation { jobCancel(id: \"job-missing\") { id } }"}`, authorize)

	var mutation []observability.AuditRecord
	for _, record := range audit.records {
		if record.Operation == "graphql:jobcancel" {
			mutation = append(mutation, record)
		}
	}
	if len(mutation) == 0 {
		t.Fatalf("no jobCancel audit record in %+v", audit.records)
	}
	for _, record := range mutation {
		if record.Actor.APITokenID != string(created.ID) || record.Actor.APITokenName != "ops-agent" || record.Actor.APITokenAccess != "agent" || record.Outcome == "" {
			t.Fatalf("audit record = %+v, want the token's id, name, tier and an outcome", record)
		}
	}
	text := output.String()
	if !strings.Contains(text, `"api_token_name":"ops-agent"`) || !strings.Contains(text, `"operation":"graphql:jobcancel"`) || !strings.Contains(text, `"time":`) {
		t.Fatalf("audit log = %s, want operation, token name and time", text)
	}
	if strings.Contains(text, secret) || strings.Contains(text, "bft_") {
		t.Fatalf("audit log carries the token secret: %s", text)
	}
}

// TestRefusedTokenAuditNamesToken (CORE-4044): a token whose secret verified
// but whose tier agent access refuses is attributed in the refusal record.
func TestRefusedTokenAuditNamesToken(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	created, secret, err := st.CreateAPITokenWithAccess(t.Context(), "ops-diag", store.APITokenAccessDiagnostics, testTokenExpiry(), time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	audit := &recordingAudit{}
	h.SetAuditRecorder(audit)
	authorize := func(req *http.Request) { req.Header.Set("Authorization", "Bearer "+secret) }
	_, errs := postAnyStatus(t, h, `{"query":"mutation { jobCancel(id: \"job-missing\") { id } }"}`, authorize)
	if len(errs) == 0 {
		t.Fatal("a diagnostics token was accepted with agent access off")
	}
	if len(audit.records) == 0 {
		t.Fatal("no refusal audit record")
	}
	for _, record := range audit.records {
		if record.Outcome != observability.AuditRefused || record.Actor.APITokenID != created.ID || record.Actor.APITokenName != "ops-diag" || record.Actor.APITokenAccess != "diagnostics" {
			t.Fatalf("refusal record = %+v, want the refused token named", record)
		}
	}
}

type teeAudit []observability.AuditRecorder

func (t teeAudit) RecordAudit(ctx context.Context, record observability.AuditRecord) error {
	for _, recorder := range t {
		if err := recorder.RecordAudit(ctx, record); err != nil {
			return err
		}
	}
	return nil
}

// postAnyStatus is post without the 200 assertion: a token refusal is a 403.
func postAnyStatus(t *testing.T, handler *Handler, body string, authorize func(*http.Request)) (map[string]json.RawMessage, []graphError) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/graphql", strings.NewReader(body))
	authorize(req)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var resp struct {
		Data   map[string]json.RawMessage `json:"data"`
		Errors []graphError               `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v; body=%s", err, rec.Body.String())
	}
	return resp.Data, resp.Errors
}

// TestAgentCatalogNeedsAdminSession (CORE-4044): agentCatalog keeps its
// session tier in the wire contract but is gated at runtime, so a manager
// session without an Admin Session is refused.
func TestAgentCatalogNeedsAdminSession(t *testing.T) {
	t.Parallel()
	h := newTestHandler(t)
	allowAgentAccess(t, h)
	if !runtimeAdminFields["agentcatalog"] || fieldHandlerRegistry["agentcatalog"].roleGate&roleAdmin == 0 {
		t.Fatal("agentcatalog is not gated as a runtime admin field")
	}
	_, errs := post(t, h, `{"query":"query { agentCatalog { guide } }"}`, authorizeManager)
	if len(errs) == 0 || errs[0].Message != "admin session required" {
		t.Fatalf("manager session read agentCatalog: %#v", errs)
	}
}
