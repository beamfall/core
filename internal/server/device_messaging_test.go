package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/beamfall/core/internal/store"
)

func TestDeviceMessageRoutes(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	call := func(path, body string, authorize func(*http.Request)) *httptest.ResponseRecorder {
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		r := newJSONRequest(method, path, strings.NewReader(body))
		if authorize != nil {
			authorize(r)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, r)
		return rec
	}
	const targets = "/api/notifications/targets"
	const send = "/api/notifications/send"
	if r := call(targets, "", authorizeViewer); r.Code != 200 || !strings.Contains(r.Body.String(), "device-mac") || strings.Contains(r.Body.String(), "device-revoked") {
		t.Fatalf("targets: %d %s", r.Code, r.Body)
	}
	for _, body := range []string{`{"profileId":"profile-managed","title":"test","idempotencyKey":"a"}`, `{"deviceId":"unknown","title":"test","idempotencyKey":"a"}`} {
		if r := call(send, body, authorizeViewer); r.Code != 400 {
			t.Fatal(r.Code, r.Body)
		}
	}
	const body = `{"title":"hello","deviceId":"device-mac","idempotencyKey":"a","eventType":"meeting.started","ttlSeconds":600}`
	if r := call(send, body, nil); r.Code < 400 {
		t.Fatal("anonymous send accepted")
	}
	r := call(send, body, authorizeViewer)
	var sent struct {
		ID string `json:"id"`
	}
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &sent) != nil || sent.ID == "" {
		t.Fatal(r.Code, r.Body)
	}
	path := "/api/push/notifications/" + sent.ID
	if r := call(path, "", authorizeViewer); r.Code != 404 {
		t.Fatal(r.Code, r.Body)
	}
	if r := call(path, "", authorizeManager); r.Code != 200 || !strings.Contains(r.Body.String(), "meeting.started") {
		t.Fatal(r.Code, r.Body)
	}
	rows, err := st.ReadEventOutbox(t.Context(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range rows {
		if e.Kind != store.NotificationEventKind {
			continue
		}
		found = true
		if strings.Contains(string(e.Payload), "meeting.started") || strings.Contains(string(e.Payload), "hello") {
			t.Fatal("private content in invalidation")
		}
		for _, d := range []store.DeviceID{"", "device-tv", "device-mac"} {
			if srv.eventPermitted(t.Context(), e, "profile-default", store.LibraryFilter{InboxDeviceID: d}) != (d == "device-mac") {
				t.Fatal("wrong live recipient", d)
			}
		}
	}
	if !found {
		t.Fatal("missing invalidation")
	}
	filtered, err := st.ReadEventOutboxFiltered(t.Context(), 0, 100, store.LibraryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range filtered {
		if e.Kind == store.NotificationEventKind {
			t.Fatal("worker saw private invalidation")
		}
	}
}
