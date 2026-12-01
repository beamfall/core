package graph

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/beamfall/core/internal/store/storetest"
)

func decodeGraphResponse(t *testing.T, body []byte) response {
	t.Helper()
	var resp response
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode: %v; body = %s", err, body)
	}
	return resp
}

func requireSingleInvalid(t *testing.T, resp response, message string) {
	t.Helper()
	if len(resp.Errors) != 1 || resp.Errors[0].Message != message || resp.Errors[0].Extensions.Code != ErrorCodeInvalid {
		t.Fatalf("errors = %#v; want one INVALID %q", resp.Errors, message)
	}
	if len(resp.Data) != 0 {
		t.Fatalf("data = %#v; want the request refused before it runs", resp.Data)
	}
}

// TestUndeclaredScopesArgumentRefusesCompatKeyMint is the CORE-2878 case: a
// request asking createJellyfinCompatKey for a narrower scope list must be
// refused, never answered with a key holding the default read and refresh
// scopes.
func TestUndeclaredScopesArgumentRefusesCompatKeyMint(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	if _, err := st.SetProfileIntegrationSignIn(ctx, "profile-default", true); err != nil {
		t.Fatal(err)
	}
	const want = `undeclared argument "scopes" on field "createJellyfinCompatKey"`
	for _, tc := range []struct {
		name  string
		query string
		vars  map[string]any
	}{
		{"literal", `mutation { createJellyfinCompatKey(profileID: "profile-default", name: "Seerr", scopes: ["compat.read"]) { token key { scopes } } }`, nil},
		{"variable", `mutation M($scopes: [String!]) { createJellyfinCompatKey(profileID: "profile-default", name: "Seerr", scopes: $scopes) { token } }`, map[string]any{"scopes": []string{"compat.read"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireSingleInvalid(t, decodeGraphResponse(t, postGraphQL(t, handler, authorizeManager, tc.query, tc.vars).Body.Bytes()), want)
			if keys, err := st.CompatIntegrationKeys(ctx); err != nil || len(keys) != 0 {
				t.Fatalf("refused mint left keys %+v (err %v); want none minted", keys, err)
			}
		})
	}
}

// TestUndeclaredArgumentsAndFieldsAreRefused covers the CORE-2878 rule for
// queries and mutations: an undeclared argument, input-object field or nested
// field fails the whole request with an INVALID error naming it.
func TestUndeclaredArgumentsAndFieldsAreRefused(t *testing.T) {
	handler := newTestHandler(t)
	for _, tc := range []struct {
		name  string
		query string
		want  string
	}{
		{"query argument", `query { sourceItems(kind: "recently-added", bogus: 1) { id } }`, `undeclared argument "bogus" on field "sourceItems"`},
		{"argument on a field without arguments", `query { currentSession(bogus: true) { id } }`, `undeclared argument "bogus" on field "currentSession"`},
		{"mutation argument", `mutation { endPlayback(mediaId: "m", bogus: 1) }`, `undeclared argument "bogus" on field "endPlayback"`},
		{"input-object field", `query { sourceItems(kind: "recently-added", entityFilter: {kind: "person", name: "A", extra: 1}) { id } }`, `undeclared input field "extra" in argument "entityFilter" on field "sourceItems"`},
		{"nested field", `query { sourceItems(kind: "recently-added") { id phantomField } }`, `undeclared field "phantomField" selected on "sourceItems"`},
		{"deep nested field", `query { sourceItems(kind: "recently-added") { id artwork { poster phantom } } }`, `undeclared field "phantom" selected on "sourceItems.artwork"`},
		{"nested field through a fragment", `query { sourceItems(kind: "recently-added") { ...F } } fragment F on SourceItem { id phantomField }`, `undeclared field "phantomField" selected on "sourceItems"`},
		{"nested field skipped by a directive", `query { sourceItems(kind: "recently-added") { id phantomField @skip(if: true) } }`, `undeclared field "phantomField" selected on "sourceItems"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireSingleInvalid(t, decodeGraphResponse(t, postGraphQL(t, handler, authorizeViewer, tc.query, nil).Body.Bytes()), tc.want)
		})
	}
}

// TestDeclaredSelectionsStillRun pins what strict validation keeps: declared
// arguments and fields, __typename anywhere, and aliases.
func TestDeclaredSelectionsStillRun(t *testing.T) {
	handler := newTestHandler(t)
	query := `query { items: sourceItems(kind: "recently-added", limit: 5) { __typename id label: title artwork { poster } } }`
	resp := decodeGraphResponse(t, postGraphQL(t, handler, authorizeViewer, query, nil).Body.Bytes())
	if len(resp.Errors) != 0 {
		t.Fatalf("errors = %#v; want declared selections accepted", resp.Errors)
	}
}
