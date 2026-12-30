//go:build !beamfall_appstore

package graph

import (
	"context"
	"testing"

	"github.com/beamfall/core/internal/store/storetest"
)

// TestUndeclaredScopesArgumentRefusesCompatKeyMint is the CORE-2878 case: a
// request asking createJellyfinCompatKey for a narrower scope list must be
// refused, never answered with a key holding the default read and refresh
// scopes.
func TestUndeclaredScopesArgumentRefusesCompatKeyMint(t *testing.T) {
	t.Parallel()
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
