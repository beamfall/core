package store

import (
	"context"
	"testing"
	"time"
)

func TestRecordLiveRefreshTracksFailureStreakAndLastSuccess(t *testing.T) {
	t.Parallel()
	st := openLive(t)
	ctx := context.Background()
	if _, ok, err := st.LiveRefreshStatus(ctx, liveTestLibrary); err != nil || ok {
		t.Fatalf("status before any refresh = %v, %v", ok, err)
	}
	ok1 := liveTestNow
	fail1 := ok1.Add(6 * time.Hour)
	fail2 := fail1.Add(6 * time.Hour)
	for _, step := range []struct {
		at      time.Time
		failure string
	}{{ok1, ""}, {fail1, "lineup-failed"}, {fail2, "schedule-failed"}} {
		if err := st.RecordLiveRefresh(ctx, liveTestLibrary, step.at, step.failure); err != nil {
			t.Fatal(err)
		}
	}
	got, ok, err := st.LiveRefreshStatus(ctx, liveTestLibrary)
	if err != nil || !ok {
		t.Fatalf("status = %v, %v", ok, err)
	}
	want := LiveRefresh{LastAttempt: fail2, LastSuccess: ok1, Failure: "schedule-failed", ConsecutiveFailures: 2}
	if got != want {
		t.Fatalf("status = %+v, want %+v", got, want)
	}

	if err := st.RecordLiveRefresh(ctx, liveTestLibrary, fail2.Add(time.Hour), ""); err != nil {
		t.Fatal(err)
	}
	health, err := st.LibraryHealthCounts(ctx, allLibraries)
	if err != nil {
		t.Fatal(err)
	}
	var seen bool
	for _, h := range health {
		switch h.LibraryID {
		case liveTestLibrary:
			seen = true
			want := LiveRefresh{LastAttempt: fail2.Add(time.Hour), LastSuccess: fail2.Add(time.Hour)}
			if h.LiveRefresh == nil || *h.LiveRefresh != want {
				t.Fatalf("health live refresh = %+v, want %+v", h.LiveRefresh, want)
			}
		default:
			if h.LiveRefresh != nil {
				t.Fatalf("library %s reports a live refresh it never ran", h.LibraryID)
			}
		}
	}
	if !seen {
		t.Fatal("live Library missing from health")
	}
	if err := st.RecordLiveRefresh(ctx, "", liveTestNow, ""); err == nil {
		t.Fatal("empty library ID accepted")
	}
}
