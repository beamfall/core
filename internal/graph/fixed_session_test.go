package graph

import (
	"net/http"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// A fixed session never changes Profile (CORE-3618, C3): switchProfile
// refuses it, while a session made by enrolment still switches in place.
const fixedSessionMessage = "fixed session cannot switch profiles"

func TestSwitchProfileRefusesFixedSession(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	h := newTestHandlerWithStore(st)
	other, err := st.CreateProfile(t.Context(), "Other", store.ProfileAdult, store.LibraryFilter{Revealed: true, AllLibraries: true})
	if err != nil {
		t.Fatal(err)
	}
	switchBody := `{"query":"mutation S($profileID: String!){ switchProfile(profileID:$profileID){ profileID } }","variables":{"profileID":"` + string(other.ID) + `"}}`

	// In-place switch for a session that is not fixed keeps working.
	if data, errs := post(t, h, switchBody, authorizeViewer); len(errs) != 0 || data["switchProfile"] == nil {
		t.Fatalf("in-place switch = %s, %#v", data["switchProfile"], errs)
	}

	issued, err := st.IssueDeviceSession(t.Context(), store.IssueDeviceSessionRequest{ //nolint:gosec // G101: the seeded test Device's secret.
		DeviceID: "device-tv", DeviceSecret: "dev-tv-secret", NewID: "session-fixed", ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	fixed := func(req *http.Request) {
		req.Header.Set("X-Beamfall-Session", string(issued.Session.ID))
		req.Header.Set("X-Beamfall-Device", "device-tv")
		req.Header.Set("X-Beamfall-Device-Secret", "dev-tv-secret")
	}
	back := `{"query":"mutation S($profileID: String!){ switchProfile(profileID:$profileID){ profileID } }","variables":{"profileID":"profile-default"}}`
	_, errs := post(t, h, back, fixed)
	if len(errs) != 1 || errs[0].Message != fixedSessionMessage || errs[0].Extensions.Code != ErrorCodeForbidden {
		t.Fatalf("fixed session switch errors = %#v, want FORBIDDEN %q", errs, fixedSessionMessage)
	}
	session, err := st.Session(t.Context(), issued.Session.ID)
	if err != nil || session.ProfileID != issued.Session.ProfileID {
		t.Fatalf("fixed session moved: %+v, %v", session, err)
	}
}
