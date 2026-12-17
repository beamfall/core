package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestViewerReconnect(t *testing.T) {
	const challenge = `{"decision":"client-too-old","reasonCode":"unknown-build","errors":[{"extensions":{"code":"FORBIDDEN"}}]}`
	for _, tc := range []struct {
		name              string
		refusal           string
		decision          string
		profile           string
		want              bool
		reads, handshakes int32
	}{
		{"startup", challenge, "compatible", "bound", true, 2, 1},
		{"restart", challenge, "compatible", "bound", true, 2, 1},
		{"expired session", challenge, "degraded", "bound", true, 3, 1},
		{"wrong profile", challenge, "compatible", "other", false, 2, 1},
		{"incompatible", challenge, "client-too-old", "bound", false, 1, 1},
		{"still refused", challenge, "compatible", "bound", false, 2, 1},
		{"access denied", `{"errors":[{"extensions":{"code":"FORBIDDEN"}}]}`, "compatible", "bound", false, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reads, handshakes atomic.Int32
			// Keep the Viewer enrollment across a restart that loses Core's decision.
			o := owner{profile: "bound", cookies: map[string]string{"beamfall_session": "saved"}}
			start := func(restarted bool) *httptest.Server {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					cookie, err := r.Cookie("beamfall_session")
					if err != nil {
						t.Error("missing session")
						w.WriteHeader(401)
						return
					}
					switch r.URL.Path {
					case "/api/graphql":
						if r.Header.Get("X-Beamfall-Profile") != "bound" {
							t.Error("lost profile binding")
						}
						if restarted {
							reads.Add(1)
							if tc.name == "expired session" && cookie.Value != "renewed" {
								w.WriteHeader(401)
								return
							}
							if handshakes.Load() == 0 || tc.name == "still refused" {
								w.WriteHeader(403)
								if _, err := w.Write([]byte(tc.refusal)); err != nil {
									t.Error(err)
								}
								return
							}
						}
						profile := "bound"
						if restarted {
							profile = tc.profile
						}
						if err := json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"currentSession": map[string]string{"deviceRole": "viewer", "profileID": profile}}}); err != nil {
							t.Error(err)
						}
					case "/api/web/session/renew":
						if tc.name != "expired session" {
							t.Error("unexpected renewal")
						}
						http.SetCookie(w, &http.Cookie{Name: "beamfall_session", Value: "renewed", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
					case "/api/compat/handshake":
						var contract struct{ Surface, BuildID string }
						if json.NewDecoder(r.Body).Decode(&contract) != nil || contract.Surface != "core-web-ui" || contract.BuildID != "embedded-core-web-ui-v1" {
							t.Error("invalid contract")
						}
						handshakes.Add(1)
						if err := json.NewEncoder(w).Encode(map[string]string{"decision": tc.decision}); err != nil {
							t.Error(err)
						}
					default:
						t.Errorf("unexpected request %s", r.URL.Path)
						w.WriteHeader(404)
					}
				}))
				o.client, o.endpoint = srv.Client(), srv.URL
				return srv
			}
			first := start(false)
			ok := o.active(t.Context())
			first.Close()
			if !ok || handshakes.Load() != 0 {
				t.Fatal("initial session failed")
			}
			second := start(true)
			defer second.Close()
			if got := o.checkViewer(t.Context(), tc.name == "startup"); got != tc.want || reads.Load() != tc.reads || handshakes.Load() != tc.handshakes {
				t.Fatalf("active=%v reads=%d handshakes=%d", got, reads.Load(), handshakes.Load())
			}
			if tc.want && (!o.active(t.Context()) || handshakes.Load() != 1) {
				t.Fatal("healthy connection repeated handshake")
			}
		})
	}
}
