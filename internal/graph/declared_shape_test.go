package graph

import (
	"encoding/json"
	"testing"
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
		// CORE-4262: the shapes native clients bound before they repinned are refused like any other.
		{"retired native pluginSurfaceQuery cursor", `query { pluginSurfaceQuery(pluginID: "p", surfaceID: "s", cursor: "c") { title } }`, `undeclared argument "cursor" on field "pluginSurfaceQuery"`},
		{"retired native section filter id", `query { navigationManifest { layouts { sections { filters { id } } } } }`, `undeclared field "id" selected on "navigationManifest.layouts.sections.filters"`},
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
