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
	t.Parallel()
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
	t.Parallel()
	handler := newTestHandler(t)
	query := `query { items: sourceItems(kind: "recently-added", limit: 5) { __typename id label: title artwork { poster } } }`
	resp := decodeGraphResponse(t, postGraphQL(t, handler, authorizeViewer, query, nil).Body.Bytes())
	if len(resp.Errors) != 0 {
		t.Fatalf("errors = %#v; want declared selections accepted", resp.Errors)
	}
}

// TestUndeclaredMapAndRecursiveInputsAreRefused covers CORE-0691: map-valued
// inputs (fieldFilters), recursive input objects (SmartRuleGroup in
// saveHomeConfig/previewHomeShelf), and WireShaper-declared result types
// (plugins) all fail closed on undeclared keys while admitting valid inputs.
func TestUndeclaredMapAndRecursiveInputsAreRefused(t *testing.T) {
	t.Parallel()
	handler := newTestHandler(t)

	// Map of union: undeclared field in range object fails closed.
	badMapQuery := `query { sourceItems(kind: "all-items", fieldFilters: {score: {gte: 1, bogus: 2}}) { id } }`
	requireSingleInvalid(t,
		decodeGraphResponse(t, postGraphQL(t, handler, authorizeViewer, badMapQuery, nil).Body.Bytes()),
		`undeclared input field "bogus" in argument "fieldFilters.score" on field "sourceItems"`,
	)

	// Valid map of union passes validation.
	goodMapQuery := `query { sourceItems(kind: "all-items", fieldFilters: {phase: "flight", score: {gte: 4, lte: 5}}) { id } }`
	if resp := decodeGraphResponse(t, postGraphQL(t, handler, authorizeViewer, goodMapQuery, nil).Body.Bytes()); len(resp.Errors) != 0 {
		t.Fatalf("valid fieldFilters errors = %#v", resp.Errors)
	}

	// Recursive input (SmartRuleGroup): undeclared field at depth 2 inside group is refused.
	badRecursiveQuery := `mutation Save($config: HomeConfigInput!) { saveHomeConfig(config: $config) { customized } }`
	badRecursiveVars := map[string]any{
		"config": map[string]any{
			"version": 1,
			"hero":    map[string]any{"enabled": false, "mode": "auto"},
			"shelves": []any{
				map[string]any{
					"id":            "hs_1",
					"title":         "Nested",
					"hidden":        false,
					"hideWhenEmpty": false,
					"display":       map[string]any{"style": "grid", "artworkSlot": "poster", "limit": 10},
					"source": map[string]any{
						"type": "rules",
						"rules": map[string]any{
							"match": "all",
							"conditions": []any{
								map[string]any{
									"group": map[string]any{
										"match": "any",
										"conditions": []any{
											map[string]any{"field": "year", "op": "gte", "value": 2020, "bogusLeaf": true},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	requireSingleInvalid(t,
		decodeGraphResponse(t, postGraphQL(t, handler, authorizeViewer, badRecursiveQuery, badRecursiveVars).Body.Bytes()),
		`undeclared input field "bogusLeaf" in argument "config.shelves.source.rules.conditions.group.conditions" on field "saveHomeConfig"`,
	)

	// Valid recursive SmartRuleGroup passes strict validation.
	goodRecursiveVars := map[string]any{
		"config": map[string]any{
			"version": 1,
			"hero":    map[string]any{"enabled": false, "mode": "auto"},
			"shelves": []any{
				map[string]any{
					"id":            "hs_1",
					"title":         "Nested",
					"hidden":        false,
					"hideWhenEmpty": false,
					"display":       map[string]any{"style": "grid", "artworkSlot": "poster", "limit": 10},
					"source": map[string]any{
						"type": "rules",
						"rules": map[string]any{
							"match": "all",
							"conditions": []any{
								map[string]any{
									"group": map[string]any{
										"match": "any",
										"conditions": []any{
											map[string]any{"field": "watched", "op": "isFalse"},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}
	if resp := decodeGraphResponse(t, postGraphQL(t, handler, authorizeViewer, badRecursiveQuery, goodRecursiveVars).Body.Bytes()); len(resp.Errors) != 0 {
		t.Fatalf("valid recursive saveHomeConfig errors = %#v", resp.Errors)
	}

	// Marshaler-backed WireShaper result type (plugins): Open remains true so
	// existing case-insensitive / custom-marshaled selections continue to pass.
	if resp := decodeGraphResponse(t, postGraphQL(t, handler, authorizeViewer, `query { plugins { id libraryDefaults { Icon Restricted } } }`, nil).Body.Bytes()); len(resp.Errors) != 0 {
		t.Fatalf("valid plugins.libraryDefaults errors = %#v", resp.Errors)
	}
	if resp := decodeGraphResponse(t, postGraphQL(t, handler, authorizeViewer, `query { plugins { id libraryDefaults { restricted } } }`, nil).Body.Bytes()); len(resp.Errors) != 0 {
		t.Fatalf("open marshaler plugins.libraryDefaults errors = %#v", resp.Errors)
	}
}
