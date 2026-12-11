package push

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testProxyAPNsToken = "a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90"
	testProxyFCMDevice = "fcm-token_ABCDEFGHIJKLMNOPQRSTUVWXYZ:0123456789"
	testProxyEventID   = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
)

// fakeProxy is an in-test ADR-0252 proxy: it issues keys, verifies signatures
// and nonces, and answers push requests with a scripted status.
type fakeProxy struct {
	mu          sync.Mutex
	master      []byte
	pushStatus  []int
	issueStatus int
	issued      int
	pushes      []recordedPush
	seenNonces  map[string]bool
	revoked     map[string]bool
	refuseAll   bool
}

type recordedPush struct {
	path string
	body []byte
}

func newFakeProxy(t *testing.T) (*fakeProxy, *ProxyClient) {
	t.Helper()
	fp := &fakeProxy{master: []byte(strings.Repeat("m", 32)), issueStatus: http.StatusCreated, seenNonces: map[string]bool{}, revoked: map[string]bool{}}
	srv := httptest.NewServer(fp)
	t.Cleanup(srv.Close)
	client, err := NewProxyClient(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	return fp, client
}

func (fp *fakeProxy) secretFor(keyID string) []byte {
	mac := hmac.New(sha256.New, fp.master)
	mac.Write([]byte("beamfall-push-key-v1\n" + keyID))
	return mac.Sum(nil)
}

func (fp *fakeProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if r.URL.Path == "/v1/keys" {
		if fp.issueStatus != http.StatusCreated {
			w.WriteHeader(fp.issueStatus)
			return
		}
		fp.issued++
		expires := time.Now().Add(24 * time.Hour).Unix()
		id := "bfpk1." + strconv.FormatInt(expires, 10) + ".key" + strconv.Itoa(fp.issued)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"keyId": id, "secret": base64.RawURLEncoding.EncodeToString(fp.secretFor(id)), "expiresAt": expires,
		})
		return
	}
	keyID := r.Header.Get("Beamfall-Push-Key")
	nonce := r.Header.Get("Beamfall-Push-Nonce")
	want := signProxyRequest(fp.secretFor(keyID), r.Method, r.URL.Path, r.Header.Get("Beamfall-Push-Timestamp"), nonce, body)
	if fp.refuseAll || keyID == "" || fp.revoked[keyID] || !hmac.Equal([]byte(want), []byte(r.Header.Get("Beamfall-Push-Signature"))) || fp.seenNonces[nonce] || len(nonce) < 22 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	fp.seenNonces[nonce] = true
	fp.pushes = append(fp.pushes, recordedPush{path: r.URL.Path, body: body})
	status := http.StatusAccepted
	if len(fp.pushes) <= len(fp.pushStatus) {
		status = fp.pushStatus[len(fp.pushes)-1]
	}
	w.WriteHeader(status)
}

func TestProxyClientSendsSignedMinimalBody(t *testing.T) {
	fp, client := newFakeProxy(t)
	d := NewDispatcher(map[PushPlatform]Backend{PlatformAPNs: client.Backend(PlatformAPNs), PlatformFCM: client.Backend(PlatformFCM)})
	err := d.Fanout(t.Context(), []Target{{Platform: PlatformAPNs, Token: testProxyAPNsToken}, {Platform: PlatformFCM, Token: testProxyFCMDevice}},
		Payload{Type: "access_request", EventID: testProxyEventID})
	if err != nil {
		t.Fatalf("Fanout: %v", err)
	}
	if fp.issued != 1 || len(fp.pushes) != 2 {
		t.Fatalf("issued=%d pushes=%d, want one key shared by two pushes", fp.issued, len(fp.pushes))
	}
	paths := map[string]bool{}
	for _, p := range fp.pushes {
		paths[p.path] = true
		var m map[string]string
		if err := json.Unmarshal(p.body, &m); err != nil {
			t.Fatal(err)
		}
		if len(m) != 3 || m["eventId"] != testProxyEventID || m["type"] != "access_request" || m["token"] == "" {
			t.Fatalf("body %s is not exactly {token, eventId, type}", p.body)
		}
	}
	if !paths["/v1/push/apns"] || !paths["/v1/push/fcm"] {
		t.Fatalf("paths = %v", paths)
	}
}

func TestProxyClientRefreshesKeyOnceAfter401(t *testing.T) {
	fp, client := newFakeProxy(t)
	send := func() error {
		return client.Backend(PlatformAPNs).Send(t.Context(), testProxyAPNsToken, Payload{Type: "extension_request", EventID: testProxyEventID})
	}
	if err := send(); err != nil {
		t.Fatal(err)
	}
	fp.mu.Lock()
	fp.revoked[client.key.id] = true
	fp.mu.Unlock()
	if err := send(); err != nil {
		t.Fatalf("send after revocation: %v", err)
	}
	if fp.issued != 2 {
		t.Fatalf("issued = %d, want a fresh key after the 401", fp.issued)
	}
	// A proxy that keeps refusing gets exactly one retry, then the inbox.
	fp.mu.Lock()
	fp.refuseAll = true
	fp.mu.Unlock()
	before := fp.issued
	var status ProxyStatusError
	if err := send(); !errors.As(err, &status) || status.Status != http.StatusUnauthorized {
		t.Fatalf("err = %v, want ProxyStatusError 401", err)
	}
	if fp.issued != before+1 {
		t.Fatalf("issued %d keys after a refused key, want 1", fp.issued-before)
	}
}

func TestProxyClientMapsAnswers(t *testing.T) {
	for _, tc := range []struct {
		status int
		want   error
	}{
		{http.StatusGone, ErrPushTokenGone},
		{http.StatusTooManyRequests, ProxyStatusError{Status: http.StatusTooManyRequests}},
		{http.StatusServiceUnavailable, ProxyStatusError{Status: http.StatusServiceUnavailable}},
		{http.StatusBadGateway, ProxyStatusError{Status: http.StatusBadGateway}},
		{http.StatusGatewayTimeout, ProxyStatusError{Status: http.StatusGatewayTimeout}},
	} {
		fp, client := newFakeProxy(t)
		fp.pushStatus = []int{tc.status}
		err := client.Backend(PlatformFCM).Send(t.Context(), testProxyFCMDevice, Payload{Type: "access_request", EventID: testProxyEventID})
		if !errors.Is(err, tc.want) {
			t.Fatalf("status %d: err = %v, want %v", tc.status, err, tc.want)
		}
		if len(fp.pushes) != 1 {
			t.Fatalf("status %d: %d attempts, want no retry", tc.status, len(fp.pushes))
		}
		if strings.Contains(err.Error(), testProxyFCMDevice) || strings.Contains(err.Error(), testProxyEventID) {
			t.Fatalf("error echoes the token or event: %v", err)
		}
	}
}

func TestProxyClientRefusesOutOfContractPayloadLocally(t *testing.T) {
	fp, client := newFakeProxy(t)
	for name, tc := range map[string]struct {
		route   PushPlatform
		token   string
		payload Payload
	}{
		"unknown type":       {PlatformAPNs, testProxyAPNsToken, Payload{Type: "new_movie", EventID: testProxyEventID}},
		"structured event":   {PlatformAPNs, testProxyAPNsToken, Payload{Type: "access_request", EventID: "acreq-profile-default"}},
		"long event":         {PlatformAPNs, testProxyAPNsToken, Payload{Type: "access_request", EventID: strings.Repeat("A", 65)}},
		"fcm token on apns":  {PlatformAPNs, testProxyFCMDevice, Payload{Type: "access_request", EventID: testProxyEventID}},
		"oversized token":    {PlatformFCM, strings.Repeat("a", 1001), Payload{Type: "access_request", EventID: testProxyEventID}},
		"webpush route":      {PlatformWebPush, testProxyAPNsToken, Payload{Type: "access_request", EventID: testProxyEventID}},
		"uppercase apns hex": {PlatformAPNs, strings.ToUpper(testProxyAPNsToken), Payload{Type: "access_request", EventID: testProxyEventID}},
	} {
		if err := client.Backend(tc.route).Send(t.Context(), tc.token, tc.payload); !errors.Is(err, ErrPushPayloadRefused) {
			t.Fatalf("%s: err = %v, want ErrPushPayloadRefused", name, err)
		}
	}
	if fp.issued != 0 || len(fp.pushes) != 0 {
		t.Fatalf("refused payloads reached the proxy: issued=%d pushes=%d", fp.issued, len(fp.pushes))
	}
}

func TestProxyClientBacksOffFailedIssuance(t *testing.T) {
	fp, client := newFakeProxy(t)
	fp.issueStatus = http.StatusTooManyRequests
	now := time.Now()
	client.now = func() time.Time { return now }
	send := func() error {
		return client.Backend(PlatformAPNs).Send(t.Context(), testProxyAPNsToken, Payload{Type: "access_request", EventID: testProxyEventID})
	}
	if err := send(); err == nil {
		t.Fatal("send with no key succeeded")
	}
	if err := send(); err == nil || !strings.Contains(err.Error(), "backing off") {
		t.Fatalf("second send err = %v, want backoff", err)
	}
	fp.issueStatus = http.StatusCreated
	now = now.Add(proxyIssueBackoff)
	if err := send(); err != nil {
		t.Fatalf("send after backoff: %v", err)
	}
}

func TestProxyClientRejectsMalformedKey(t *testing.T) {
	for name, key := range map[string]map[string]any{
		"short secret":   {"keyId": "bfpk1.1.a", "secret": "c2hvcnQ", "expiresAt": time.Now().Add(time.Hour).Unix()},
		"wrong prefix":   {"keyId": "other.1.a", "secret": base64.RawURLEncoding.EncodeToString(make([]byte, 32)), "expiresAt": time.Now().Add(time.Hour).Unix()},
		"already stale":  {"keyId": "bfpk1.1.a", "secret": base64.RawURLEncoding.EncodeToString(make([]byte, 32)), "expiresAt": time.Now().Unix()},
		"too long-lived": {"keyId": "bfpk1.1.a", "secret": base64.RawURLEncoding.EncodeToString(make([]byte, 32)), "expiresAt": time.Now().Add(48 * time.Hour).Unix()},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(key)
		}))
		client, err := NewProxyClient(srv.URL, srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := client.currentKey(context.Background(), false); err == nil {
			t.Fatalf("%s: malformed key accepted", name)
		}
		srv.Close()
	}
}

func TestNewProxyClientURLPolicy(t *testing.T) {
	for _, ok := range []string{"", "https://push.example.test", "https://push.example.test/", "http://127.0.0.1:8080", "http://localhost:1"} {
		if _, err := NewProxyClient(ok, http.DefaultClient); err != nil {
			t.Fatalf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"http://push.example.test", "https://u:p@push.example.test", "https://push.example.test/x", "https://push.example.test?q=1", "ftp://push.example.test", "push.example.test"} {
		if _, err := NewProxyClient(bad, http.DefaultClient); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if _, err := NewProxyClient("", nil); err == nil {
		t.Fatal("nil HTTP client accepted")
	}
}

// TestProxyConformanceVectors checks the signer and the local payload policy
// against beamfall-cloud's ADR-0252 vectors, vendored byte for byte.
func TestProxyConformanceVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/push-proxy-vectors.v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Signatures []struct {
			Secret, Method, Path, Timestamp, Nonce, Body, Signature string
		}
		Bodies []struct {
			Route string
			Body  string
			Valid bool
		}
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Signatures) == 0 || len(vectors.Bodies) == 0 {
		t.Fatal("vectors file is empty")
	}
	for i, v := range vectors.Signatures {
		secret, err := base64.RawURLEncoding.DecodeString(v.Secret)
		if err != nil {
			t.Fatal(err)
		}
		if got := signProxyRequest(secret, v.Method, v.Path, v.Timestamp, v.Nonce, []byte(v.Body)); got != v.Signature {
			t.Fatalf("signature %d = %s, want %s", i, got, v.Signature)
		}
	}
	for i, v := range vectors.Bodies {
		var req map[string]string
		valid := json.Unmarshal([]byte(v.Body), &req) == nil && len(req) == 3
		if valid {
			_, err := proxyRequestBody(PushPlatform(v.Route), req["token"], Payload{Type: req["type"], EventID: req["eventId"]})
			valid = err == nil
		}
		if valid != v.Valid {
			t.Fatalf("body %d (%s): local policy valid=%v, vector says %v", i, v.Route, valid, v.Valid)
		}
	}
}
