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

// The budget follows the Device the server authenticated: a renewed session on
// the same Device gets no new guesses.
func TestPINGridGuessBudgetFollowsTheDeviceAcrossSessions(t *testing.T) {
	// The short entry backoff would refuse first; it is not under test here.
	backoff := profileEntryBackoff
	profileEntryBackoff.FreeAttempts = 100
	t.Cleanup(func() { profileEntryBackoff = backoff })
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	openManagerAdminSession(t, st)
	set := `{"query":"mutation U($profileID: String!, $entryPIN: String!){ updateProfile(profileID:$profileID, entryPIN:$entryPIN){ id } }","variables":{"profileID":"profile-default","entryPIN":"246813"}}`
	if _, errs := post(t, h, set, authorizeManager); len(errs) != 0 {
		t.Fatalf("set entry PIN errors = %#v", errs)
	}
	grid, err := st.ProfilePINGrid(t.Context(), "profile-default", "device-tv")
	if err != nil || grid == nil {
		t.Fatal(grid, err)
	}
	wrong := grid[0][0] + "46813"
	if grid[0][0] == "2" {
		wrong = grid[0][1] + "46813"
	}
	refusal := func(pin string, authorize func(*http.Request)) string {
		t.Helper()
		body := `{"query":"mutation S($profileID: String!, $pin: String){ switchProfile(profileID:$profileID, pin:$pin){ profileID } }","variables":{"profileID":"profile-default","pin":"` + pin + `"}}`
		_, errs := post(t, h, body, authorize)
		if len(errs) != 1 {
			t.Fatalf("errors = %#v", errs)
		}
		return errs[0].Message
	}
	for i := range 10 {
		if got := refusal(wrong, authorizeManaged); got != "profile PIN required" {
			t.Fatalf("guess %d = %q", i, got)
		}
	}
	renewed := renewTVSession(t, st, "session-renewed")
	if got := refusal("246813", renewed); got != "profile PIN guess limit throttled" {
		t.Fatalf("renewed session = %q", got)
	}
}
