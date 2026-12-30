package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
)

func TestNotificationServiceApprovalAndPublish(t *testing.T) {
	t.Parallel()
	srv, st := newTestServerWithStore(t)
	const signup = "/v1/notification-services"
	const send = "/v1/notifications"
	const request = `{"name":"Job service","eventType":"job.ready","profileID":"profile-default","deviceID":"device-mac"}`
	const body = `{"title":"Job ready","body":"Done","eventType":"job.ready","idempotencyKey":"run-1"}`
	token := "bfn_" + strings.Repeat("ab", 32)
	post := func(path, body string, status int) string {
		t.Helper()
		rec := v1Post(t, srv, "https://example.com"+path, token, body)
		if rec.Code != status || strings.Contains(rec.Body.String(), token) {
			t.Fatalf("%s: got %d %s, want %d", path, rec.Code, rec.Body, status)
		}
		if status != 202 {
			return ""
		}
		var result notificationServiceResult
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil || result.ID == "" {
			t.Fatal(err, rec.Body)
		}
		return result.ID
	}
	admin := func(action, id string, authorize func(*http.Request), csrf bool, status int) string {
		t.Helper()
		method := http.MethodPost
		if action == "" {
			method = http.MethodGet
		}
		req := newJSONRequest(method, "/api/console/notification-services", strings.NewReader(`{"action":"`+action+`","id":"`+id+`"}`))
		authorize(req)
		if csrf {
			req.Header.Set(auth.CSRFHeader, "1")
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != status || strings.Contains(rec.Body.String(), token) {
			t.Fatalf("%s got %d %s, want %d", action, rec.Code, rec.Body, status)
		}
		return rec.Body.String()
	}
	rejectLAN := func(path, payload string) {
		t.Helper()
		req := newJSONRequest(http.MethodPost, path, strings.NewReader(payload))
		req.RemoteAddr = "192.168.1.2:12345"
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), token) {
			t.Fatalf("cleartext %s status %d", path, rec.Code)
		}
	}
	rejectLAN(signup, request)
	id := post(signup, request, 202)
	if again := post(signup, request, 202); again != id {
		t.Fatal("duplicate application")
	}
	post(send, body, 403)
	if got := admin("", "", authorizeManager, false, 200); !strings.Contains(got, id) || !strings.Contains(got, "pending") {
		t.Fatal(got)
	}
	admin("approve", id, authorizeViewer, true, 403)
	admin("approve", id, authorizeManager, false, 403)
	// The fixture's auth clock is at the Unix epoch. Its admin window is
	// still valid at dispatch but expired on the store's real clock.
	admin("approve", id, authorizeManager, true, 403)
	if err := st.SetSessionAdminUntil(t.Context(), "session-manager", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	admin("approve", id, authorizeManager, true, 200)
	rejectLAN(send, body)
	post(send, strings.Replace(body, "job.ready", "other.type", 1), 403)
	post(send, strings.Replace(body, "{", `{"profileID":"profile-managed",`, 1), 400)
	post(send, body+"{}", 400)
	note := post(send, body, 202)
	if again := post(send, body, 202); again != note {
		t.Fatal("duplicate inbox item")
	}
	post(send, strings.Replace(body, "Done", "Changed", 1), 400)
	path := "/api/push/notifications/" + note
	for _, test := range []struct {
		authorize func(*http.Request)
		want      int
	}{{authorizeManager, 200}, {authorizeViewer, 404}} {
		req := newJSONRequest(http.MethodGet, path, nil)
		test.authorize(req)
		req.Header.Set("Accept-Language", "de")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != test.want || (test.want == 200 && !strings.Contains(rec.Body.String(), "Dienst · Job service · Job ready")) {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	for _, path := range []string{path, "/v1/libraries", serviceAdminPath} {
		if rec := v1Get(t, srv, "https://example.com"+path, token); rec.Code < 400 {
			t.Fatalf("service read %s", path)
		}
	}
	admin("revoke", id, authorizeManager, true, 200)
	post(send, body, 403)
	admin("approve", id, authorizeManager, true, 400)
	token = "bfn_" + strings.Repeat("cd", 32)
	unknown := post(signup, strings.Replace(request, "profile-default", "unknown", 1), 202)
	admin("approve", unknown, authorizeManager, true, 400)
	admin("deny", unknown, authorizeManager, true, 200)
	post(send, body, 403)
	post(signup, request, 429)
	post(signup, request, 429)
	token = "bfn_" + strings.Repeat("ef", 32)
	post(signup, request, 429)
}
