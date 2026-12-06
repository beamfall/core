package scrape

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/providerfetch"
)

type providerSecrets map[string]string

func (s providerSecrets) ResolveSecrets(_ context.Context, _ providerfetch.Binding, refs []string, expectedEpoch uint64) (map[string]string, error) {
	if expectedEpoch != 1 {
		return nil, providerfetch.ErrStaleSecretEpoch
	}
	values := make(map[string]string, len(refs))
	for _, ref := range refs {
		value, ok := s[ref]
		if !ok {
			return nil, errors.New("missing secret")
		}
		values[ref] = value
	}
	return values, nil
}

func providerSpec(origin string, maxBytes int64) providerfetch.IssueSpec {
	now := time.Now()
	return providerfetch.IssueSpec{
		Binding:   providerfetch.Binding{ServerID: "server", OwnerID: "owner", PluginID: "provider", LibraryID: "library", Origin: origin, SecretEpoch: 1},
		ExpiresAt: now.Add(time.Hour),
		Purposes: map[providerfetch.Purpose]providerfetch.Schema{
			"catalog.read": {
				Path: "/base/provider_api.php", StaticQuery: map[string]string{"action": "catalog"},
				Parameters:          map[string]providerfetch.ParameterRule{"category": {MaxBytes: 16}},
				SecretQuery:         map[string]string{"username": "user-ref", "password": "password-ref"},
				AllowedContentTypes: []string{"application/json"}, MaxResponseBytes: maxBytes,
				Timeout: time.Second, MaxConcurrent: 2,
			},
		},
	}
}

func newProviderService(t *testing.T, transport providerfetch.Transport, secrets providerfetch.SecretSource) *providerfetch.Service {
	t.Helper()
	service, err := providerfetch.New(transport, secrets)
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func TestStructuredProviderRealTransport(t *testing.T) {
	const password = "secret with spaces"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/base/provider_api.php" || r.URL.Query().Get("action") != "catalog" || r.URL.Query().Get("category") != "7" || r.URL.Query().Get("username") != "alice" || r.URL.Query().Get("password") != password {
			t.Errorf("unexpected request path/query")
		}
		if r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("Accept-Encoding = %q", r.Header.Get("Accept-Encoding"))
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	engine := New(WithInsecureLoopback())
	service := newProviderService(t, engine, providerSecrets{"user-ref": "alice", "password-ref": password})
	client, err := service.Issue(providerSpec(server.URL, 1024))
	if err != nil {
		t.Fatal(err)
	}
	body, receipt, err := client.Fetch(context.Background(), "catalog.read", map[string]string{"category": "7"})
	if err != nil || string(body) != `{"ok":true}` || receipt.ByteCount != int64(len(body)) {
		t.Fatalf("Fetch = %q, %+v, %v", body, receipt, err)
	}

	raw, _ := url.Parse(server.URL + "/?password=" + url.QueryEscape(password))
	if err := engine.CheckDocumentURL(raw); err == nil {
		t.Fatal("public document URL accepted credential query")
	}
}

func TestStructuredProviderRefusesRedirectBeforeSecondCredentialSend(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { targetCalls.Add(1) }))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusFound)
	}))
	defer origin.Close()
	engine := New(WithInsecureLoopback())
	service := newProviderService(t, engine, providerSecrets{"user-ref": "alice", "password-ref": "must-not-leak"})
	client, err := service.Issue(providerSpec(origin.URL, 1024))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, providerfetch.ErrRequestFailed) {
		t.Fatalf("error = %v", err)
	}
	if targetCalls.Load() != 0 {
		t.Fatalf("redirect target received %d requests", targetCalls.Load())
	}
}

func TestStructuredProviderResponsePolicies(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"content type": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("no"))
		},
		"encoding": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write([]byte("not-gzip"))
		},
		"oversized": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(strings.Repeat("x", 33)))
		},
		"status": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "password=must-not-leak", http.StatusUnauthorized)
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(handler)
			defer server.Close()
			service := newProviderService(t, New(WithInsecureLoopback()), providerSecrets{"user-ref": "alice", "password-ref": "must-not-leak"})
			client, err := service.Issue(providerSpec(server.URL, 32))
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = client.Fetch(context.Background(), "catalog.read", nil)
			if !errors.Is(err, providerfetch.ErrRequestFailed) || strings.Contains(fmt.Sprint(err), "must-not-leak") {
				t.Fatalf("unsafe error: %v", err)
			}
		})
	}
}

func TestStructuredProviderTransportErrorIsSecretBlind(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "password=must-not-leak", http.StatusUnauthorized)
	}))
	defer server.Close()
	engine := New(WithInsecureLoopback())
	_, err := engine.FetchStructuredProviderDocument(context.Background(), providerfetch.TransportRequest{
		Origin: server.URL, Path: "/api", Query: map[string]string{"password": "must-not-leak"},
		AllowedContentTypes: []string{"application/json"}, MaxResponseBytes: 1024,
	})
	if !errors.Is(err, errStructuredProviderRequest) || strings.Contains(err.Error(), "must-not-leak") || strings.Contains(err.Error(), server.URL) {
		t.Fatalf("unsafe transport error: %v", err)
	}
}

func TestStructuredProviderCancellation(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer server.Close()
	service := newProviderService(t, New(WithInsecureLoopback()), providerSecrets{"user-ref": "alice", "password-ref": "secret"})
	client, err := service.Issue(providerSpec(server.URL, 1024))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, _, err := client.Fetch(ctx, "catalog.read", nil); result <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, providerfetch.ErrRequestFailed) {
			t.Fatalf("error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not stop request")
	}
}

func TestStructuredProviderProductionRejectsLoopbackAndPrivateOrigin(t *testing.T) {
	engine := New()
	for _, origin := range []string{"http://provider.example", "https://127.0.0.1", "https://[::1]"} {
		if err := engine.CheckStructuredProviderOrigin(origin); err == nil {
			t.Errorf("accepted %q", origin)
		}
	}
}

func TestStructuredProviderDialGateStopsPrivateResolvedPeer(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	origin := "https://localhost:" + parsed.Port()
	service := newProviderService(t, New(), providerSecrets{"user-ref": "alice", "password-ref": "must-not-leak"})
	client, err := service.Issue(providerSpec(origin, 1024))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, providerfetch.ErrRequestFailed) {
		t.Fatalf("error = %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("private peer received %d requests", calls.Load())
	}
}
