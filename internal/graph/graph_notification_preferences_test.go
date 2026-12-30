package graph

import (
	"testing"

	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

func TestNotificationPreferencesAreTheCallersOwn(t *testing.T) {
	t.Parallel()
	st := storetest.Open(t)
	handler := newTestHandlerWithStore(st)
	const matrix = `{ notificationPreferences { kind inbox push } }`
	cell := func(prefs []NotificationPreferenceInfo, kind store.NotificationKind) NotificationPreferenceInfo {
		t.Helper()
		for _, p := range prefs {
			if p.Kind == string(kind) {
				return p
			}
		}
		t.Fatalf("matrix %+v has no %s", prefs, kind)
		return NotificationPreferenceInfo{}
	}
	var prefs []NotificationPreferenceInfo
	execGraph(t, handler, authorizeViewer, matrix, nil, "notificationPreferences", &prefs)
	if len(prefs) != len(store.NotificationPreferenceKinds()) {
		t.Fatalf("default matrix = %+v", prefs)
	}
	for _, p := range prefs {
		if !p.Inbox || !p.Push {
			t.Fatalf("default preference %+v, want inbox and push on", p)
		}
	}

	const set = `mutation Set($kind: String!, $inbox: Boolean!, $push: Boolean!) {
		setNotificationPreference(kind: $kind, inbox: $inbox, push: $push) { kind inbox push } }`
	execGraph(t, handler, authorizeViewer, set,
		map[string]any{"kind": "watchlist-arrival", "inbox": true, "push": false}, "setNotificationPreference", &prefs)
	if got := cell(prefs, store.NotificationWatchlistArrival); !got.Inbox || got.Push {
		t.Fatalf("saved watchlist-arrival = %+v", got)
	}
	execGraph(t, handler, authorizeViewer, set,
		map[string]any{"kind": "access-request", "inbox": false, "push": true}, "setNotificationPreference", &prefs)
	if got := cell(prefs, store.NotificationAccessRequest); got.Inbox || got.Push {
		t.Fatalf("inbox off must turn push off, got %+v", got)
	}

	// Another Profile's matrix is untouched.
	var other []NotificationPreferenceInfo
	execGraph(t, handler, authorizeManagedProfile, matrix, nil, "notificationPreferences", &other)
	if got := cell(other, store.NotificationWatchlistArrival); !got.Inbox || !got.Push {
		t.Fatalf("another Profile's preference changed: %+v", got)
	}

	for name, body := range map[string]string{
		"unknown kind": `{"query":"mutation { setNotificationPreference(kind: \"nope\", inbox: true, push: true) { kind } }"}`,
		"other profile": `{"query":"mutation { setNotificationPreference(kind: \"system\", inbox: false, push: false, ` +
			`expectedProfileID: \"profile-other\") { kind } }"}`,
	} {
		if _, errs := graphErrorsOnWire(t, handler, body, authorizeViewer); len(errs) == 0 {
			t.Fatalf("%s: mutation accepted", name)
		}
	}
	if _, errs := graphErrorsOnWire(t, handler, `{"query":"{ notificationPreferences { kind } }"}`, nil); len(errs) == 0 {
		t.Fatal("anonymous caller read a preference matrix")
	}
	execGraph(t, handler, authorizeViewer, matrix, nil, "notificationPreferences", &prefs)
	if got := cell(prefs, store.NotificationSystem); !got.Inbox || !got.Push {
		t.Fatalf("refused mutation changed system preference: %+v", got)
	}
}
