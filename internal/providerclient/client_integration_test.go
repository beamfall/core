package providerclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/providerfetch"
	"github.com/beamfall/core/internal/scrape"
)

const (
	accountPurpose    providerfetch.Purpose = "xtream.account.read"
	categoriesPurpose providerfetch.Purpose = "xtream.categories.read"
	catalogPurpose    providerfetch.Purpose = "xtream.catalog.read"
	guidePurpose      providerfetch.Purpose = "xtream.guide.read"
)

type integrationSecrets struct {
	epoch  uint64
	values map[string]string
}

func (s integrationSecrets) ResolveSecrets(ctx context.Context, _ providerfetch.Binding, refs []string, expectedEpoch uint64) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if expectedEpoch != s.epoch {
		return nil, providerfetch.ErrStaleSecretEpoch
	}
	resolved := make(map[string]string, len(refs))
	for _, ref := range refs {
		value, ok := s.values[ref]
		if !ok {
			return nil, errors.New("secret unavailable")
		}
		resolved[ref] = value
	}
	return resolved, nil
}

func integrationIssueSpec(origin string, epoch uint64, maxBytes int64) providerfetch.IssueSpec {
	jsonSchema := func(path string, static map[string]string) providerfetch.Schema {
		return providerfetch.Schema{
			Path: path, StaticQuery: static,
			SecretQuery:         map[string]string{"username": "username-ref", "password": "password-ref"},
			AllowedContentTypes: []string{"application/json"}, MaxResponseBytes: maxBytes,
			Timeout: time.Second, MaxConcurrent: 2,
		}
	}
	guide := jsonSchema("/base/xmltv.php", nil)
	guide.AllowedContentTypes = []string{"application/xml"}
	return providerfetch.IssueSpec{
		Binding: providerfetch.Binding{
			ServerID: "server", OwnerID: "owner", PluginID: "livetv", LibraryID: "library",
			Origin: origin, SecretEpoch: epoch,
		},
		ExpiresAt: time.Now().Add(time.Hour),
		Purposes: map[providerfetch.Purpose]providerfetch.Schema{
			accountPurpose:    jsonSchema("/base/player_api.php", nil),
			categoriesPurpose: jsonSchema("/base/player_api.php", map[string]string{"action": "get_live_categories"}),
			catalogPurpose:    jsonSchema("/base/player_api.php", map[string]string{"action": "get_live_streams"}),
			guidePurpose:      guide,
		},
	}
}

func integrationClient(t *testing.T, transport providerfetch.Transport, secrets providerfetch.SecretSource, spec providerfetch.IssueSpec) (*providerfetch.Service, providerfetch.Client, Client) {
	t.Helper()
	service, err := providerfetch.New(transport, secrets)
	if err != nil {
		t.Fatal(err)
	}
	capability, err := service.Issue(spec)
	if err != nil {
		t.Fatal(err)
	}
	return service, capability, New(capability)
}

func TestClientRealStructuredPurposes(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("username") != "alice" || r.URL.Query().Get("password") != "secret with spaces" ||
			r.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("request escaped structured policy")
		}
		key := r.URL.Path + "?" + r.URL.Query().Get("action")
		mu.Lock()
		seen[key]++
		mu.Unlock()
		if r.URL.Path == "/base/xmltv.php" {
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<tv></tv>`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	_, _, client := integrationClient(t, scrape.New(scrape.WithInsecureLoopback()), integrationSecrets{
		epoch: 1, values: map[string]string{"username-ref": "alice", "password-ref": "secret with spaces"},
	}, integrationIssueSpec(server.URL, 1, 1024))

	for _, purpose := range []providerfetch.Purpose{accountPurpose, categoriesPurpose, catalogPurpose, guidePurpose} {
		body, err := client.FetchProviderDocument(t.Context(), string(purpose), nil)
		if err != nil || len(body) == 0 {
			t.Fatalf("%s = %q, %v", purpose, body, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, key := range []string{
		"/base/player_api.php?", "/base/player_api.php?get_live_categories",
		"/base/player_api.php?get_live_streams", "/base/xmltv.php?",
	} {
		if seen[key] != 1 {
			t.Errorf("request %q count = %d", key, seen[key])
		}
	}
}

func TestClientAuthorityFailuresDoNotDial(t *testing.T) {
	for name, configure := range map[string]func(*providerfetch.Service, providerfetch.Client, *integrationSecrets){
		"empty secret": func(_ *providerfetch.Service, _ providerfetch.Client, secrets *integrationSecrets) {
			secrets.values["password-ref"] = ""
		},
		"stale epoch": func(_ *providerfetch.Service, _ providerfetch.Client, secrets *integrationSecrets) {
			secrets.epoch = 2
		},
		"revoked": func(service *providerfetch.Service, capability providerfetch.Client, _ *integrationSecrets) {
			service.Revoke(capability)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
			defer server.Close()
			secrets := integrationSecrets{epoch: 1, values: map[string]string{"username-ref": "alice", "password-ref": "secret"}}
			service, capability, client := integrationClient(t, scrape.New(scrape.WithInsecureLoopback()), &secrets, integrationIssueSpec(server.URL, 1, 1024))
			configure(service, capability, &secrets)
			body, err := client.FetchProviderDocument(t.Context(), string(accountPurpose), nil)
			if body != nil || !errors.Is(err, ErrRequestFailed) || calls.Load() != 0 {
				t.Fatalf("FetchProviderDocument = %q, %v; calls = %d", body, err, calls.Load())
			}
		})
	}
}

func TestClientRedirectLeakAndLimitFailuresAreClosed(t *testing.T) {
	const secret = "must-not-leak"
	var redirected atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { redirected.Add(1) }))
	defer target.Close()

	for name, tc := range map[string]struct {
		handler  http.HandlerFunc
		maxBytes int64
	}{
		"redirect": {func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/steal", http.StatusFound)
		}, 1024},
		"leak": {func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "password="+secret, http.StatusUnauthorized)
		}, 1024},
		"successful JSON echo": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"user_info":{"username":"alice","password":"must-not-leak","auth":1}}`))
		}, 1024},
		"limit": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(strings.Repeat("x", 33)))
		}, 32},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(tc.handler)
			defer server.Close()
			_, _, client := integrationClient(t, scrape.New(scrape.WithInsecureLoopback()), integrationSecrets{
				epoch: 1, values: map[string]string{"username-ref": "alice", "password-ref": secret},
			}, integrationIssueSpec(server.URL, 1, tc.maxBytes))
			body, err := client.FetchProviderDocument(t.Context(), string(accountPurpose), nil)
			if body != nil || !errors.Is(err, ErrRequestFailed) || strings.Contains(fmt.Sprint(err), secret) || strings.Contains(fmt.Sprint(err), server.URL) {
				t.Fatalf("unsafe result %q, %v", body, err)
			}
		})
	}
	if redirected.Load() != 0 {
		t.Fatalf("redirect target received %d requests", redirected.Load())
	}
}

func TestClientSuccessfulOriginEchoFailsClosed(t *testing.T) {
	var origin string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		escapedOrigin := strings.ReplaceAll(origin, "/", `\/`)
		_, _ = fmt.Fprintf(w, `{"user_info":{"auth":1},"server_info":{"url":"%s","port":"443"}}`, escapedOrigin)
	}))
	defer server.Close()
	origin = server.URL

	_, _, client := integrationClient(t, scrape.New(scrape.WithInsecureLoopback()), integrationSecrets{
		epoch: 1, values: map[string]string{"username-ref": "alice", "password-ref": "secret"},
	}, integrationIssueSpec(origin, 1, 1024))
	body, err := client.FetchProviderDocument(t.Context(), string(accountPurpose), nil)
	if body != nil || !errors.Is(err, ErrRequestFailed) || strings.Contains(fmt.Sprint(err), origin) {
		t.Fatalf("unsafe origin-reflecting result %q, %v", body, err)
	}
}

func TestClientSuccessfulTransformedSecretEchoFailsClosed(t *testing.T) {
	for name, tc := range map[string]struct {
		secret string
		body   string
	}{
		"URL path escaped direct source": {
			secret: "secret with spaces",
			body:   `{"user_info":{"auth":1},"direct_source":"https://cdn.example/live/secret%20with%20spaces/channel"}`,
		},
		"XML entity in structured field": {
			secret: "a&b",
			body:   `{"user_info":{"auth":1},"note":"a&#x26;b"}`,
		},
		"top-level JSON string": {
			secret: "secret",
			body:   `"secr\u0065t"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()

			_, _, client := integrationClient(t, scrape.New(scrape.WithInsecureLoopback()), integrationSecrets{
				epoch: 1, values: map[string]string{"username-ref": "alice", "password-ref": tc.secret},
			}, integrationIssueSpec(server.URL, 1, 1024))
			body, err := client.FetchProviderDocument(t.Context(), string(accountPurpose), nil)
			if body != nil || !errors.Is(err, ErrRequestFailed) || strings.Contains(fmt.Sprint(err), tc.secret) {
				t.Fatalf("unsafe transformed-secret result %q, %v", body, err)
			}
		})
	}
}

func TestClientTopLevelJSONOriginEchoFailsClosed(t *testing.T) {
	var origin string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		escapedOrigin := strings.ReplaceAll(origin, "/", `\/`)
		escapedOrigin = strings.ReplaceAll(escapedOrigin, ".", `\u002e`)
		_, _ = fmt.Fprintf(w, `"%s"`, escapedOrigin)
	}))
	defer server.Close()
	origin = server.URL

	_, _, client := integrationClient(t, scrape.New(scrape.WithInsecureLoopback()), integrationSecrets{
		epoch: 1, values: map[string]string{"username-ref": "alice", "password-ref": "secret"},
	}, integrationIssueSpec(origin, 1, 1024))
	body, err := client.FetchProviderDocument(t.Context(), string(accountPurpose), nil)
	if body != nil || !errors.Is(err, ErrRequestFailed) || strings.Contains(fmt.Sprint(err), origin) {
		t.Fatalf("unsafe top-level origin result %q, %v", body, err)
	}
}

func TestClientBOMXMLSecretEntityFailsClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write(append([]byte{0xef, 0xbb, 0xbf}, []byte(`<tv source="a&#x26;b"></tv>`)...))
	}))
	defer server.Close()

	_, _, client := integrationClient(t, scrape.New(scrape.WithInsecureLoopback()), integrationSecrets{
		epoch: 1, values: map[string]string{"username-ref": "alice", "password-ref": "a&b"},
	}, integrationIssueSpec(server.URL, 1, 1024))
	body, err := client.FetchProviderDocument(t.Context(), string(guidePurpose), nil)
	if body != nil || !errors.Is(err, ErrRequestFailed) || strings.Contains(fmt.Sprint(err), "a&b") {
		t.Fatalf("unsafe BOM XML result %q, %v", body, err)
	}
}

func TestClientCancellationStopsTransport(t *testing.T) {
	started := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(started)
		<-time.After(time.Second)
	}))
	defer server.Close()
	_, _, client := integrationClient(t, scrape.New(scrape.WithInsecureLoopback()), integrationSecrets{
		epoch: 1, values: map[string]string{"username-ref": "alice", "password-ref": "secret"},
	}, integrationIssueSpec(server.URL, 1, 1024))
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := client.FetchProviderDocument(ctx, string(accountPurpose), nil)
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, ErrRequestFailed) {
			t.Fatalf("error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not stop client")
	}
}

func TestClientProductionTransportRejectsPrivatePeer(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer server.Close()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	origin := "https://localhost:" + parsed.Port()
	_, _, client := integrationClient(t, scrape.New(), integrationSecrets{
		epoch: 1, values: map[string]string{"username-ref": "alice", "password-ref": "secret"},
	}, integrationIssueSpec(origin, 1, 1024))
	body, fetchErr := client.FetchProviderDocument(t.Context(), string(accountPurpose), nil)
	if body != nil || !errors.Is(fetchErr, ErrRequestFailed) || calls.Load() != 0 {
		t.Fatalf("FetchProviderDocument = %q, %v; private calls = %d", body, fetchErr, calls.Load())
	}
}
