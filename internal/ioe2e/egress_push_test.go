//go:build io

package ioe2e

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/push"
)

// Core's only push egress is the blind push proxy (ADR-0039 §2.5, ADR-0252):
// Core never talks to APNs or FCM itself. These tests drive the REAL proxy
// client against a loopback double, so no packet leaves the machine.

type proxyCall struct {
	path    string
	headers http.Header
	body    []byte
}

func loopbackPushProxy(t *testing.T) (*httptest.Server, func() []proxyCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []proxyCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, proxyCall{path: r.URL.Path, headers: r.Header.Clone(), body: body})
		mu.Unlock()
		if r.URL.Path == "/v1/keys" {
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keyId":     "bfpk1.1.egress",
				"secret":    base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
				"expiresAt": time.Now().Add(24 * time.Hour).Unix(),
			})
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []proxyCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]proxyCall(nil), calls...)
	}
}

func sendThroughProxy(t *testing.T, route push.PushPlatform, token string, payload push.Payload) []proxyCall {
	t.Helper()
	srv, calls := loopbackPushProxy(t)
	client, err := push.NewProxyClient(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Backend(route).Send(context.Background(), token, payload); err != nil {
		t.Fatalf("Send(%s): %v", route, err)
	}
	got := calls()
	if len(got) != 2 || got[0].path != "/v1/keys" || len(got[0].body) != 0 || got[1].path != "/v1/push/"+string(route) {
		t.Fatalf("proxy calls = %+v, want an empty key request then /v1/push/%s", got, route)
	}
	for _, h := range []string{"Beamfall-Push-Key", "Beamfall-Push-Timestamp", "Beamfall-Push-Nonce", "Beamfall-Push-Signature"} {
		if got[1].headers.Get(h) == "" {
			t.Fatalf("push request missing %s", h)
		}
	}
	if got[1].headers.Get("Authorization") != "" {
		t.Fatal("push request carries an Authorization header")
	}
	return got
}

func assertProxyBody(t *testing.T, body []byte, token, wantType, wantEvent string) {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("push body not JSON: %v", err)
	}
	if len(m) != 3 || m["token"] != token || m["type"] != wantType || m["eventId"] != wantEvent {
		t.Fatalf("push body %s is not exactly {token, eventId, type}", body)
	}
}

// TestEgress_push_apns sends an APNs-routed push through the proxy client.
//
// io:egress-push-apns
func TestEgress_push_apns(t *testing.T) {
	token := strings.Repeat("ab", 32)
	calls := sendThroughProxy(t, push.PlatformAPNs, token, push.Payload{Type: "extension_request", EventID: "ABCDEFGHIJKLMNOPQRSTUVWXYZ"})
	assertProxyBody(t, calls[1].body, token, "extension_request", "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
}

// TestEgress_push_fcm sends an FCM-routed push through the proxy client.
//
// io:egress-push-fcm
func TestEgress_push_fcm(t *testing.T) {
	registration := "fcm-reg_" + strings.Repeat("0123456789", 3)
	calls := sendThroughProxy(t, push.PlatformFCM, registration, push.Payload{Type: "watch_party_invite", EventID: "QRSTUVWXYZ234567ABCDEFGHIJ"})
	assertProxyBody(t, calls[1].body, registration, "watch_party_invite", "QRSTUVWXYZ234567ABCDEFGHIJ")
}
