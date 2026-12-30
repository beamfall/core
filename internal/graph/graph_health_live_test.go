package graph

import (
	"context"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store/storetest"
)

// TestLibraryHealthReportsLiveRefresh: a failed guide refresh surfaces on
// Library health as a stable code with the last success still dated, and a
// Library that never refreshed carries no liveRefresh.
func TestLibraryHealthReportsLiveRefresh(t *testing.T) {
	// Not parallel: admin password checks share two process-wide slots.
	st := storetest.OpenAt(t, storetest.MigratedDataDir(t))
	ctx := context.Background()
	if err := st.SetAdminPassword(ctx, "correct horse battery", time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	success := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
	failure := success.Add(6 * time.Hour)
	if err := st.RecordLiveRefresh(ctx, "library-local", success, ""); err != nil {
		t.Fatal(err)
	}
	if err := st.RecordLiveRefresh(ctx, "library-local", failure, "lineup-failed"); err != nil {
		t.Fatal(err)
	}
	handler := newTestHandlerWithStore(st)
	if _, errs := post(t, handler,
		`{"query":"mutation V($password:String!){ verifyAdminSession(password:$password){ active } }","variables":{"password":"correct horse battery"}}`,
		authorizeManager); len(errs) != 0 {
		t.Fatalf("admin re-auth errors = %#v", errs)
	}
	data, errs := post(t, handler, `{"query":"query { libraryHealth { libraryID liveRefresh { lastAttempt lastSuccess failure consecutiveFailures } } }"}`, authorizeManager)
	if len(errs) != 0 {
		t.Fatalf("libraryHealth errors = %#v", errs)
	}
	var health []LibraryHealthInfo
	mustUnmarshal(t, data["libraryHealth"], &health)
	var found bool
	for _, h := range health {
		if h.LibraryID != "library-local" {
			if h.LiveRefresh != nil {
				t.Fatalf("library %s reports liveRefresh %+v", h.LibraryID, h.LiveRefresh)
			}
			continue
		}
		found = true
		want := LiveRefreshInfo{
			LastAttempt:         "2026-11-30T12:00:00Z",
			LastSuccess:         "2026-11-30T06:00:00Z",
			Failure:             "lineup-failed",
			ConsecutiveFailures: 1,
		}
		if h.LiveRefresh == nil || *h.LiveRefresh != want {
			t.Fatalf("liveRefresh = %+v, want %+v", h.LiveRefresh, want)
		}
	}
	if !found {
		t.Fatal("library-local missing from libraryHealth")
	}
}
