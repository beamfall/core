package graph

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store/storetest"
)

func TestProfilePINGridQuery(t *testing.T) {
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	const query = `{"query":"query G($profileID: ID!){ profilePinGrid(profileID:$profileID){ positions } }","variables":{"profileID":"profile-default"}}`

	data, errs := post(t, h, query, authorizeManaged)
	if len(errs) != 0 || string(data["profilePinGrid"]) != "null" {
		t.Fatalf("before a grid: %v, %#v", data, errs)
	}
	set := `{"query":"mutation U($profileID: String!, $entryPIN: String!){ updateProfile(profileID:$profileID, entryPIN:$entryPIN){ id } }","variables":{"profileID":"profile-default","entryPIN":"a7Bq29"}}`
	if _, errs := post(t, h, set, authorizeManager); len(errs) != 0 {
		t.Fatalf("set entry PIN errors = %#v", errs)
	}
	data, errs = post(t, h, query, authorizeManaged)
	var grid ProfilePinGrid
	if err := json.Unmarshal(data["profilePinGrid"], &grid); err != nil || len(errs) != 0 || len(grid.Positions) != 6 {
		t.Fatalf("grid = %s, %#v, %v", data["profilePinGrid"], errs, err)
	}
	// Without a paired Device session there is nothing to read.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/graphql", strings.NewReader(query)))
	if strings.Contains(rec.Body.String(), "positions\":[") {
		t.Fatalf("unauthenticated read = %s", rec.Body.String())
	}
	switchBody := `{"query":"mutation S($profileID: String!, $pin: String){ switchProfile(profileID:$profileID, pin:$pin){ profileID } }","variables":{"profileID":"profile-default","pin":"a7Bq29"}}`
	if _, errs := post(t, h, switchBody, authorizeManaged); len(errs) != 0 {
		t.Fatalf("switch errors = %#v", errs)
	}
}
