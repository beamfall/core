package graph

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store"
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

// Every check of the reveal PIN answers a spent grid budget with its ordinary
// throttle, for the right PIN too.
func TestRevealPINChecksShareTheGridGuessBudget(t *testing.T) {
	for _, backoff := range []*store.AuthBackoff{&revealBackoff, &myDataExportBackoff, &myDataDeleteBackoff} {
		saved := *backoff
		backoff.FreeAttempts = 100
		t.Cleanup(func() { *backoff = saved })
	}
	const pin = "246813"
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	if err := st.SetProfileEntryPIN(t.Context(), "profile-default", pin); err != nil {
		t.Fatal(err)
	}
	if err := st.SetProfileRevealPIN(t.Context(), "profile-default", pin); err != nil {
		t.Fatal(err)
	}
	grid, err := st.ProfilePINGrid(t.Context(), "profile-default", "device-tv")
	if err != nil || grid == nil {
		t.Fatal(grid, err)
	}
	wrong := grid[0][0] + pin[1:]
	if grid[0][0] == pin[:1] {
		wrong = grid[0][1] + pin[1:]
	}
	refusal := func(operation, pin string) string {
		t.Helper()
		_, errs := post(t, h, fmt.Sprintf(`{"query":%q,"variables":{"pin":%q}}`, operation, pin), authorizeViewer)
		if len(errs) != 1 {
			t.Fatalf("%s errors = %#v", operation, errs)
		}
		return errs[0].Message
	}
	const reveal = "mutation P($pin: String!){ reveal(pin: $pin) { revealed } }"
	for i := range 10 {
		if got := refusal(reveal, wrong); got != "reveal PIN mismatch" {
			t.Fatalf("guess %d = %q", i, got)
		}
	}
	for _, attempt := range []string{pin, wrong} {
		if got := refusal(reveal, attempt); got != "reveal attempts throttled" {
			t.Fatalf("over the budget = %q", got)
		}
		for _, operation := range []string{
			"query P($pin: String!){ myEngagement(pin: $pin) { exportedAt } }",
			`mutation P($pin: String!){ deleteMyEngagement(scope: "all", pin: $pin) { scope } }`,
		} {
			if got := refusal(operation, attempt); got != "reveal PIN attempts throttled" {
				t.Fatalf("%s over the budget = %q", operation, got)
			}
		}
	}
}
