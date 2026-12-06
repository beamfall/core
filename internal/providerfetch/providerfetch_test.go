package providerfetch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeTransport struct {
	mu         sync.Mutex
	checkErr   error
	checkCalls int
	fetchErr   error
	response   []byte
	requests   []TransportRequest
	started    chan struct{}
	release    chan struct{}
	active     int
	maxActive  int
}

func (f *fakeTransport) CheckStructuredProviderOrigin(string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkCalls++
	return f.checkErr
}

func (f *fakeTransport) FetchStructuredProviderDocument(ctx context.Context, request TransportRequest) ([]byte, error) {
	f.mu.Lock()
	request.Query = cloneMap(request.Query)
	f.requests = append(f.requests, request)
	f.active++
	if f.active > f.maxActive {
		f.maxActive = f.active
	}
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.active--; f.mu.Unlock() }()
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if f.release != nil {
		select {
		case <-f.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if f.fetchErr != nil {
		return nil, f.fetchErr
	}
	if f.response != nil {
		return append([]byte(nil), f.response...), nil
	}
	return []byte(`{"ok":true}`), nil
}

type fakeSecrets struct {
	mu       sync.Mutex
	data     map[string]string
	calls    int
	err      error
	epoch    uint64
	epochErr error
}

type sharedSecrets struct {
	values map[string]string
}

type blockingSecrets struct {
	mu      sync.Mutex
	data    map[string]string
	started chan struct{}
	block   bool
	calls   int
}

func (s *blockingSecrets) ResolveSecrets(ctx context.Context, _ Binding, refs []string, expectedEpoch uint64) (map[string]string, error) {
	s.mu.Lock()
	s.calls++
	block := s.block
	s.mu.Unlock()
	if expectedEpoch != 7 {
		return nil, ErrStaleSecretEpoch
	}
	if block {
		select {
		case s.started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	values := make(map[string]string, len(refs))
	for _, ref := range refs {
		value, ok := s.data[ref]
		if !ok {
			return nil, errors.New("missing secret")
		}
		values[ref] = value
	}
	return values, nil
}

func (s *blockingSecrets) unblock() {
	s.mu.Lock()
	s.block = false
	s.mu.Unlock()
}

func (s *sharedSecrets) ResolveSecrets(_ context.Context, _ Binding, _ []string, expectedEpoch uint64) (map[string]string, error) {
	if expectedEpoch != 7 {
		return nil, ErrStaleSecretEpoch
	}
	return s.values, nil
}

func (s *fakeSecrets) ResolveSecrets(_ context.Context, _ Binding, refs []string, expectedEpoch uint64) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	epoch := s.epoch
	if epoch == 0 {
		epoch = 7
	}
	if s.epochErr != nil {
		return nil, s.epochErr
	}
	if epoch != expectedEpoch {
		return nil, ErrStaleSecretEpoch
	}
	values := make(map[string]string, len(refs))
	for _, ref := range refs {
		value, ok := s.data[ref]
		if !ok {
			return nil, errors.New("missing secret")
		}
		values[ref] = value
	}
	return values, nil
}

func validSpec(now time.Time) IssueSpec {
	return IssueSpec{
		Binding:   Binding{ServerID: "server-1", OwnerID: "owner-1", PluginID: "provider-plugin", LibraryID: "library-1", Origin: "https://provider.example", SecretEpoch: 7},
		ExpiresAt: now.Add(time.Hour),
		Purposes: map[Purpose]Schema{
			"catalog.read": {
				Path: "/api/catalog", StaticQuery: map[string]string{"action": "list"},
				Parameters:          map[string]ParameterRule{"category": {MaxBytes: 16}},
				SecretQuery:         map[string]string{"username": "provider-user", "password": "provider-password"},
				AllowedContentTypes: []string{"application/json"}, MaxResponseBytes: 1024,
				Timeout: time.Second, MaxConcurrent: 1,
			},
		},
	}
}

func newServiceAt(t *testing.T, now time.Time, transport *fakeTransport, secrets SecretSource) *Service {
	t.Helper()
	service, err := New(transport, secrets)
	if err != nil {
		t.Fatal(err)
	}
	service.now = func() time.Time { return now }
	return service
}

func assertBudgetsReleased(t *testing.T, service *Service) {
	t.Helper()
	service.mu.Lock()
	defer service.mu.Unlock()
	if service.activeTotal != 0 || len(service.activeOwners) != 0 || len(service.activeOrigins) != 0 {
		t.Fatalf("active budgets leaked: total=%d owners=%v origins=%v", service.activeTotal, service.activeOwners, service.activeOrigins)
	}
}

func setMaxSchemaConcurrency(spec IssueSpec) IssueSpec {
	schema := spec.Purposes["catalog.read"]
	schema.MaxConcurrent = maxConcurrent
	spec.Purposes["catalog.read"] = schema
	return spec
}

func startBlockedFetches(t *testing.T, transport *fakeTransport, client Client, count int) <-chan error {
	t.Helper()
	results := make(chan error, count)
	for range count {
		go func() {
			_, _, err := client.Fetch(context.Background(), "catalog.read", nil)
			results <- err
		}()
	}
	for range count {
		select {
		case <-transport.started:
		case <-time.After(2 * time.Second):
			t.Fatal("blocked fetch did not reach transport")
		}
	}
	return results
}

func awaitFetches(t *testing.T, results <-chan error, count int) {
	t.Helper()
	for range count {
		select {
		case err := <-results:
			if err != nil {
				t.Fatalf("blocked fetch = %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("blocked fetch did not finish")
		}
	}
}

func TestNewFailsClosedWithoutCommitmentEntropy(t *testing.T) {
	transport := &fakeTransport{}
	secrets := &fakeSecrets{}
	if _, err := New(nil, secrets); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("nil transport error = %v", err)
	}
	if _, err := New(transport, nil); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("nil secrets error = %v", err)
	}
	if _, err := newService(transport, secrets, bytes.NewReader(make([]byte, commitmentKeySize-1))); !errors.Is(err, ErrServiceUnavailable) {
		t.Fatalf("short randomness error = %v", err)
	}
}

func TestOriginCommitmentsAreKeyedStableAndServiceUnlinkable(t *testing.T) {
	now := time.Unix(9_000, 0)
	origin := validSpec(now).Binding.Origin
	transport := &fakeTransport{}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
	first := newServiceAt(t, now, transport, secrets)
	firstClient, err := first.Issue(validSpec(now))
	if err != nil {
		t.Fatal(err)
	}
	secondClient, err := first.Issue(validSpec(now))
	if err != nil {
		t.Fatal(err)
	}
	_, firstReceipt, err := firstClient.Fetch(context.Background(), "catalog.read", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, repeatedReceipt, err := secondClient.Fetch(context.Background(), "catalog.read", nil)
	if err != nil {
		t.Fatal(err)
	}
	if firstReceipt.OriginCommitment == "" || firstReceipt.OriginCommitment != repeatedReceipt.OriginCommitment {
		t.Fatalf("same-service commitments = %q / %q", firstReceipt.OriginCommitment, repeatedReceipt.OriginCommitment)
	}

	second := newServiceAt(t, now, &fakeTransport{}, secrets)
	thirdClient, err := second.Issue(validSpec(now))
	if err != nil {
		t.Fatal(err)
	}
	_, otherReceipt, err := thirdClient.Fetch(context.Background(), "catalog.read", nil)
	if err != nil {
		t.Fatal(err)
	}
	if otherReceipt.OriginCommitment == firstReceipt.OriginCommitment {
		t.Fatalf("different services linked origin as %q", firstReceipt.OriginCommitment)
	}
	for _, candidate := range []string{
		origin,
		"https://api.plex.tv",
		"https://api.jellyfin.org",
		"https://api.example.com",
	} {
		digest := sha256.Sum256([]byte(candidate))
		if firstReceipt.OriginCommitment == hex.EncodeToString(digest[:16]) {
			t.Fatalf("commitment matched enumerable unkeyed origin digest for %q", candidate)
		}
	}
}

func TestCapabilityFetchResolvesSecretsInsideTransport(t *testing.T) {
	now := time.Unix(10_000, 0)
	transport := &fakeTransport{}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "correct horse"}}
	service := newServiceAt(t, now, transport, secrets)
	client, err := service.Issue(validSpec(now))
	if err != nil {
		t.Fatal(err)
	}

	body, receipt, err := client.Fetch(context.Background(), "catalog.read", map[string]string{"category": "7"})
	if err != nil || string(body) != `{"ok":true}` {
		t.Fatalf("Fetch = %q, %v", body, err)
	}
	if receipt.Decision != "allowed" || receipt.ByteCount != int64(len(body)) || receipt.OriginCommitment == "" || strings.Contains(fmt.Sprint(receipt), "provider.example") {
		t.Fatalf("unsafe receipt: %+v", receipt)
	}
	if len(transport.requests) != 1 {
		t.Fatalf("requests = %d", len(transport.requests))
	}
	request := transport.requests[0]
	if request.Origin != "https://provider.example" || request.Path != "/api/catalog" || request.Query["action"] != "list" || request.Query["category"] != "7" || request.Query["username"] != "alice" || request.Query["password"] != "correct horse" {
		t.Fatalf("request mismatch: %+v", request)
	}
	if got := fmt.Sprintf("%+v %#v", client, client); strings.Contains(got, client.id) || strings.Contains(got, "provider.example") {
		t.Fatalf("client formatting leaked authority: %s", got)
	}
	encoded, _ := json.Marshal(client)
	if strings.Contains(string(encoded), client.id) {
		t.Fatalf("client JSON leaked ID: %s", encoded)
	}
}

func TestCapabilityRejectsSuccessfulSecretReflection(t *testing.T) {
	now := time.Unix(15_000, 0)
	for name, tc := range map[string]struct {
		password    string
		body        []byte
		contentType string
	}{
		"plain JSON echo": {
			password: "secret",
			body:     []byte(`{"user_info":{"username":"alice","password":"secret","auth":1}}`),
		},
		"escaped JSON echo": {
			password: `a"b<c`,
			body:     []byte(`{"user_info":{"password":"a\"b\u003cc","auth":1}}`),
		},
		"alternate Unicode escape": {
			password: "alice",
			body:     []byte(`{"user_info":{"username":"a\u006cice","auth":1}}`),
		},
		"top-level JSON string": {
			password: "secret",
			body:     []byte(`"secr\u0065t"`),
		},
		"URL path escape": {
			password: "secret with spaces",
			body:     []byte(`{"direct_source":"https://cdn.example/live/secret%20with%20spaces/channel"}`),
		},
		"URL query escape": {
			password: "secret with spaces",
			body:     []byte(`{"direct_source":"https://cdn.example/live?token=secret+with+spaces"}`),
		},
		"XML named entity": {
			password: "a&b", contentType: "application/xml",
			body: []byte(`<account password="a&amp;b"/>`),
		},
		"XML numeric entity": {
			password: "a&b", contentType: "application/xml",
			body: []byte(`<account password="a&#x26;b"/>`),
		},
		"BOM XML numeric entity": {
			password: "a&b", contentType: "application/xml",
			body: append([]byte{0xef, 0xbb, 0xbf}, []byte(`<account password="a&#x26;b"/>`)...),
		},
	} {
		t.Run(name, func(t *testing.T) {
			transport := &fakeTransport{response: tc.body}
			secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": tc.password}}
			spec := validSpec(now)
			if tc.contentType != "" {
				schema := spec.Purposes["catalog.read"]
				schema.AllowedContentTypes = []string{tc.contentType}
				spec.Purposes["catalog.read"] = schema
			}
			service := newServiceAt(t, now, transport, secrets)
			client, err := service.Issue(spec)
			if err != nil {
				t.Fatal(err)
			}
			body, receipt, fetchErr := client.Fetch(context.Background(), "catalog.read", nil)
			if body != nil || receipt != (Receipt{}) || !errors.Is(fetchErr, ErrRequestFailed) {
				t.Fatalf("Fetch = %q, %+v, %v", body, receipt, fetchErr)
			}
			if strings.Contains(fmt.Sprint(fetchErr), tc.password) {
				t.Fatalf("error reflected secret: %v", fetchErr)
			}
			assertBudgetsReleased(t, service)
		})
	}
}

func TestResponseReflectsAuthorityLargeEscapedNonMatch(t *testing.T) {
	const responseBytes = 4 << 20
	body := []byte(`{"value":"` + strings.Repeat(`\u0061`, responseBytes/6) + `"}`)
	if len(body) > maxResponseBytes {
		t.Fatalf("fixture exceeded response cap: %d", len(body))
	}
	resolved := map[string]string{"password": strings.Repeat("n", maxValueBytes)}
	if responseReflectsAuthority(body, resolved, "https://provider.example", []string{"application/json"}) {
		t.Fatal("large non-matching escaped response was rejected")
	}
}

func BenchmarkResponseReflectsAuthorityLargeEscapedNonMatch(b *testing.B) {
	const responseBytes = maxResponseBytes - 64
	body := []byte(`{"value":"` + strings.Repeat(`\u0061`, responseBytes/6) + `"}`)
	resolved := map[string]string{"password": strings.Repeat("n", maxValueBytes)}
	b.SetBytes(int64(len(body)))
	b.ReportAllocs()
	for b.Loop() {
		if responseReflectsAuthority(body, resolved, "https://provider.example", []string{"application/json"}) {
			b.Fatal("large non-matching escaped response was rejected")
		}
	}
}

func TestCapabilityRejectsSuccessfulOriginReflection(t *testing.T) {
	now := time.Unix(16_000, 0)
	for name, body := range map[string][]byte{
		"plain origin":        []byte(`{"server_info":{"url":"https://provider.example","port":"443"}}`),
		"mixed-case origin":   []byte(`{"server_info":{"url":"HTTPS://PROVIDER.EXAMPLE","port":"443"}}`),
		"slash escaped":       []byte(`{"server_info":{"url":"https:\/\/provider.example","port":"443"}}`),
		"JSON unicode escape": []byte(`{"server_info":{"url":"https:\/\/provider\u002eexample","port":"443"}}`),
	} {
		t.Run(name, func(t *testing.T) {
			transport := &fakeTransport{response: body}
			secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
			service := newServiceAt(t, now, transport, secrets)
			client, err := service.Issue(validSpec(now))
			if err != nil {
				t.Fatal(err)
			}
			data, receipt, fetchErr := client.Fetch(context.Background(), "catalog.read", nil)
			if data != nil || receipt != (Receipt{}) || !errors.Is(fetchErr, ErrRequestFailed) {
				t.Fatalf("Fetch = %q, %+v, %v", data, receipt, fetchErr)
			}
			if strings.Contains(fmt.Sprint(fetchErr), "provider.example") {
				t.Fatalf("error reflected origin: %v", fetchErr)
			}
			assertBudgetsReleased(t, service)
		})
	}
}

func TestCapabilityRejectsBeforeSecretResolution(t *testing.T) {
	now := time.Unix(20_000, 0)
	transport := &fakeTransport{}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
	service := newServiceAt(t, now, transport, secrets)
	client, err := service.Issue(validSpec(now))
	if err != nil {
		t.Fatal(err)
	}

	for name, call := range map[string]func() error{
		"unknown purpose": func() error { _, _, err := client.Fetch(context.Background(), "admin.delete", nil); return err },
		"unknown parameter": func() error {
			_, _, err := client.Fetch(context.Background(), "catalog.read", map[string]string{"extra": "x"})
			return err
		},
		"oversized parameter": func() error {
			_, _, err := client.Fetch(context.Background(), "catalog.read", map[string]string{"category": strings.Repeat("x", 17)})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := call(); !errors.Is(err, ErrRequestDenied) {
				t.Fatalf("error = %v", err)
			}
		})
	}
	if secrets.calls != 0 || len(transport.requests) != 0 {
		t.Fatalf("denied request touched secrets/transport: %d/%d", secrets.calls, len(transport.requests))
	}
	transport.checkErr = errors.New("origin policy changed")
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrRequestDenied) {
		t.Fatalf("origin-policy error = %v", err)
	}
	transport.checkErr = nil
	if secrets.calls != 0 {
		t.Fatalf("origin refusal resolved secrets: %d", secrets.calls)
	}
	assertBudgetsReleased(t, service)

	service.Revoke(client)
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("revoked error = %v", err)
	}
	if secrets.calls != 0 {
		t.Fatalf("revoked request resolved secrets: %d", secrets.calls)
	}
}

func TestCapabilityRateLimitIsPreSecret(t *testing.T) {
	clock := time.Unix(35_000, 0)
	transport := &fakeTransport{}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
	service := newServiceAt(t, clock, transport, secrets)
	service.now = func() time.Time { return clock }
	spec := validSpec(clock)
	schema := spec.Purposes["catalog.read"]
	schema.MinInterval = time.Minute
	spec.Purposes["catalog.read"] = schema
	client, err := service.Issue(spec)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrRequestDenied) {
		t.Fatalf("rate error = %v", err)
	}
	if secrets.calls != 1 {
		t.Fatalf("rate refusal resolved secrets: %d", secrets.calls)
	}
	clock = clock.Add(time.Minute)
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); err != nil {
		t.Fatal(err)
	}
	if secrets.calls != 2 {
		t.Fatalf("allowed calls = %d", secrets.calls)
	}
}

func TestCapabilityExpiryAndSecretEpochAreBound(t *testing.T) {
	now := time.Unix(30_000, 0)
	transport := &fakeTransport{}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
	service := newServiceAt(t, now, transport, secrets)
	client, err := service.Issue(validSpec(now))
	if err != nil {
		t.Fatal(err)
	}

	forged := client
	forged.binding.SecretEpoch++
	if _, _, err := forged.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("forged error = %v", err)
	}
	service.now = func() time.Time { return now.Add(2 * time.Hour) }
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("expired error = %v", err)
	}
	if secrets.calls != 0 {
		t.Fatalf("denied capability resolved secrets: %d", secrets.calls)
	}
	service.now = func() time.Time { return now }
	secrets.epoch = 8
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("stale epoch error = %v", err)
	}
	if secrets.calls != 1 {
		t.Fatalf("stale epoch resolved secrets: %d", secrets.calls)
	}
	assertBudgetsReleased(t, service)
}

func TestCapabilityConcurrencyAndRevocationCancel(t *testing.T) {
	now := time.Unix(40_000, 0)
	transport := &fakeTransport{started: make(chan struct{}, 1), release: make(chan struct{})}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
	service := newServiceAt(t, now, transport, secrets)
	client, err := service.Issue(validSpec(now))
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, _, err := client.Fetch(context.Background(), "catalog.read", nil); result <- err }()
	select {
	case <-transport.started:
	case <-time.After(time.Second):
		t.Fatal("request did not start")
	}
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrRequestDenied) {
		t.Fatalf("concurrent error = %v", err)
	}
	service.Revoke(client)
	select {
	case err := <-result:
		if !errors.Is(err, ErrRequestFailed) {
			t.Fatalf("revoked in-flight error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("revocation did not cancel in-flight request")
	}
	if transport.maxActive != 1 {
		t.Fatalf("max active = %d", transport.maxActive)
	}
	assertBudgetsReleased(t, service)
}

func TestOwnerAndOriginBudgetsDenyBeforeSecretsAndRelease(t *testing.T) {
	for name, secondBinding := range map[string]func(*Binding){
		"owner":  func(binding *Binding) { binding.Origin = "https://other-provider.example" },
		"origin": func(binding *Binding) { binding.OwnerID = "owner-2" },
	} {
		t.Run(name, func(t *testing.T) {
			now := time.Unix(45_000, 0)
			transport := &fakeTransport{started: make(chan struct{}, maxOwnerActive), release: make(chan struct{})}
			secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
			service := newServiceAt(t, now, transport, secrets)
			firstSpec := setMaxSchemaConcurrency(validSpec(now))
			first, err := service.Issue(firstSpec)
			if err != nil {
				t.Fatal(err)
			}
			secondSpec := setMaxSchemaConcurrency(validSpec(now))
			secondBinding(&secondSpec.Binding)
			second, err := service.Issue(secondSpec)
			if err != nil {
				t.Fatal(err)
			}

			results := startBlockedFetches(t, transport, first, maxOwnerActive)
			if _, _, err := second.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrRequestDenied) {
				t.Fatalf("saturated %s error = %v", name, err)
			}
			secrets.mu.Lock()
			calls := secrets.calls
			secrets.mu.Unlock()
			if calls != maxOwnerActive {
				t.Fatalf("saturated %s request resolved secrets: %d", name, calls)
			}
			close(transport.release)
			awaitFetches(t, results, maxOwnerActive)
			if _, _, err := second.Fetch(context.Background(), "catalog.read", nil); err != nil {
				t.Fatalf("released %s budget = %v", name, err)
			}
			assertBudgetsReleased(t, service)
		})
	}
}

func TestServiceBudgetBoundsCapabilitiesAndReleases(t *testing.T) {
	now := time.Unix(47_000, 0)
	transport := &fakeTransport{started: make(chan struct{}, maxServiceActive), release: make(chan struct{})}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
	service := newServiceAt(t, now, transport, secrets)
	var results []<-chan error
	for group := range maxServiceActive / maxOwnerActive {
		spec := setMaxSchemaConcurrency(validSpec(now))
		spec.Binding.OwnerID = fmt.Sprintf("owner-%d", group)
		spec.Binding.Origin = fmt.Sprintf("https://provider-%d.example", group)
		client, err := service.Issue(spec)
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, startBlockedFetches(t, transport, client, maxOwnerActive))
	}
	extraSpec := validSpec(now)
	extraSpec.Binding.OwnerID = "extra-owner"
	extraSpec.Binding.Origin = "https://extra-provider.example"
	extra, err := service.Issue(extraSpec)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := extra.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrRequestDenied) {
		t.Fatalf("saturated service error = %v", err)
	}
	secrets.mu.Lock()
	calls := secrets.calls
	secrets.mu.Unlock()
	if calls != maxServiceActive {
		t.Fatalf("service refusal resolved secrets: %d", calls)
	}
	close(transport.release)
	for _, groupResults := range results {
		awaitFetches(t, groupResults, maxOwnerActive)
	}
	if _, _, err := extra.Fetch(context.Background(), "catalog.read", nil); err != nil {
		t.Fatalf("released service budget = %v", err)
	}
	assertBudgetsReleased(t, service)
}

func TestBudgetsReleaseOnSecretTransportAndCallerFailures(t *testing.T) {
	now := time.Unix(48_000, 0)
	transport := &fakeTransport{}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
	service := newServiceAt(t, now, transport, secrets)
	client, err := service.Issue(validSpec(now))
	if err != nil {
		t.Fatal(err)
	}

	secrets.err = errors.New("secret failure")
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("secret error = %v", err)
	}
	assertBudgetsReleased(t, service)
	secrets.err = nil

	transport.fetchErr = errors.New("transport failure")
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrRequestFailed) {
		t.Fatalf("transport error = %v", err)
	}
	assertBudgetsReleased(t, service)
	transport.fetchErr = nil

	transport.started = make(chan struct{}, 1)
	transport.release = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, _, fetchErr := client.Fetch(ctx, "catalog.read", nil)
		result <- fetchErr
	}()
	select {
	case <-transport.started:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel test did not reach transport")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, ErrRequestFailed) {
			t.Fatalf("caller cancellation error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("caller cancellation did not finish")
	}
	assertBudgetsReleased(t, service)
}

func TestBlockedSecretResolutionHonorsCancellationAndReusesBudgets(t *testing.T) {
	for _, test := range []struct {
		name       string
		mutateSpec func(*IssueSpec)
		stop       func(*Service, Client, context.CancelFunc)
	}{
		{
			name: "caller cancellation",
			stop: func(_ *Service, _ Client, cancel context.CancelFunc) {
				cancel()
			},
		},
		{
			name: "capability revocation",
			stop: func(service *Service, client Client, _ context.CancelFunc) {
				service.Revoke(client)
			},
		},
		{
			name: "schema timeout",
			mutateSpec: func(spec *IssueSpec) {
				schema := spec.Purposes["catalog.read"]
				schema.Timeout = 50 * time.Millisecond
				spec.Purposes["catalog.read"] = schema
			},
		},
		{
			name: "capability expiry",
			mutateSpec: func(spec *IssueSpec) {
				spec.ExpiresAt = spec.ExpiresAt.Add(-time.Hour + 50*time.Millisecond)
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			now := time.Unix(49_000, 0)
			transport := &fakeTransport{}
			secrets := &blockingSecrets{
				data:    map[string]string{"provider-user": "alice", "provider-password": "secret"},
				started: make(chan struct{}, 1),
				block:   true,
			}
			service := newServiceAt(t, now, transport, secrets)
			spec := validSpec(now)
			if test.mutateSpec != nil {
				test.mutateSpec(&spec)
			}
			client, err := service.Issue(spec)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() {
				_, _, fetchErr := client.Fetch(ctx, "catalog.read", nil)
				result <- fetchErr
			}()
			select {
			case <-secrets.started:
			case <-time.After(2 * time.Second):
				t.Fatal("request did not reach secret resolver")
			}
			if test.stop != nil {
				test.stop(service, client, cancel)
			}
			select {
			case err := <-result:
				if !errors.Is(err, ErrRequestFailed) {
					t.Fatalf("blocked resolution error = %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("blocked resolution did not stop")
			}
			if len(transport.requests) != 0 {
				t.Fatalf("cancelled resolution reached transport: %d requests", len(transport.requests))
			}
			assertBudgetsReleased(t, service)

			secrets.unblock()
			fresh, err := service.Issue(validSpec(now))
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := fresh.Fetch(context.Background(), "catalog.read", nil); err != nil {
				t.Fatalf("released budget was not immediately reusable: %v", err)
			}
			if len(transport.requests) != 1 {
				t.Fatalf("successful retry requests = %d", len(transport.requests))
			}
			assertBudgetsReleased(t, service)
		})
	}
}

func TestCapabilityErrorsNeverWrapSecretOrTransportDetail(t *testing.T) {
	now := time.Unix(50_000, 0)
	secret := "must-not-leak"
	transport := &fakeTransport{fetchErr: fmt.Errorf("upstream https://provider.example/?password=%s", secret)}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": secret}}
	service := newServiceAt(t, now, transport, secrets)
	client, err := service.Issue(validSpec(now))
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = client.Fetch(context.Background(), "catalog.read", nil)
	if !errors.Is(err, ErrRequestFailed) || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "provider.example") {
		t.Fatalf("unsafe error: %v", err)
	}

	transport.fetchErr = nil
	secrets.err = fmt.Errorf("read %s from /private/path", secret)
	_, _, err = client.Fetch(context.Background(), "catalog.read", nil)
	if !errors.Is(err, ErrSecretUnavailable) || strings.Contains(err.Error(), secret) {
		t.Fatalf("unsafe secret error: %v", err)
	}
}

func TestCapabilityEmptySecretFailsBeforeTransport(t *testing.T) {
	now := time.Unix(55_000, 0)
	transport := &fakeTransport{}
	secrets := &fakeSecrets{data: map[string]string{
		"provider-user":     "alice",
		"provider-password": "",
	}}
	service := newServiceAt(t, now, transport, secrets)
	client, err := service.Issue(validSpec(now))
	if err != nil {
		t.Fatal(err)
	}

	body, receipt, err := client.Fetch(context.Background(), "catalog.read", nil)
	if body != nil || receipt != (Receipt{}) || !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("Fetch = %q, %+v, %v", body, receipt, err)
	}
	if len(transport.requests) != 0 {
		t.Fatalf("empty credential reached transport: %d requests", len(transport.requests))
	}
	if strings.Contains(err.Error(), "provider-password") {
		t.Fatalf("error leaked secret reference: %v", err)
	}
	assertBudgetsReleased(t, service)
}

func TestCapabilityTreatsResolvedSecretMapAsBorrowedReadOnly(t *testing.T) {
	now := time.Unix(57_000, 0)
	transport := &fakeTransport{}
	values := map[string]string{
		"provider-user":     "alice",
		"provider-password": "shared-secret",
	}
	service := newServiceAt(t, now, transport, &sharedSecrets{values: values})
	client, err := service.Issue(validSpec(now))
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); err != nil {
		t.Fatal(err)
	}
	if values["provider-user"] != "alice" || values["provider-password"] != "shared-secret" || len(values) != 2 {
		t.Fatalf("successful fetch mutated resolver map: %#v", values)
	}

	transport.fetchErr = errors.New("synthetic transport failure")
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrRequestFailed) {
		t.Fatalf("transport error = %v", err)
	}
	if values["provider-user"] != "alice" || values["provider-password"] != "shared-secret" || len(values) != 2 {
		t.Fatalf("failed fetch mutated resolver map: %#v", values)
	}

	service.Revoke(client)
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); !errors.Is(err, ErrCapabilityDenied) {
		t.Fatalf("revoked error = %v", err)
	}
	if values["provider-user"] != "alice" || values["provider-password"] != "shared-secret" || len(values) != 2 {
		t.Fatalf("revoked fetch mutated resolver map: %#v", values)
	}
	assertBudgetsReleased(t, service)
}

func TestIssueRejectsUnsafeSchemasAndOwnsInput(t *testing.T) {
	now := time.Unix(60_000, 0)
	transport := &fakeTransport{}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
	for name, mutate := range map[string]func(*IssueSpec){
		"origin path": func(s *IssueSpec) { s.Binding.Origin += "/api" },
		"path traversal": func(s *IssueSpec) {
			x := s.Purposes["catalog.read"]
			x.Path = "/api/../secret"
			s.Purposes["catalog.read"] = x
		},
		"query collision": func(s *IssueSpec) {
			x := s.Purposes["catalog.read"]
			x.StaticQuery["username"] = "x"
			s.Purposes["catalog.read"] = x
		},
		"credential in static query": func(s *IssueSpec) {
			x := s.Purposes["catalog.read"]
			x.StaticQuery["api_key"] = "x"
			s.Purposes["catalog.read"] = x
		},
		"duplicate secret ref": func(s *IssueSpec) {
			x := s.Purposes["catalog.read"]
			x.SecretQuery["password"] = "provider-user"
			s.Purposes["catalog.read"] = x
		},
		"no secret": func(s *IssueSpec) {
			x := s.Purposes["catalog.read"]
			x.SecretQuery = nil
			s.Purposes["catalog.read"] = x
		},
	} {
		t.Run(name, func(t *testing.T) {
			spec := validSpec(now)
			mutate(&spec)
			if _, err := newServiceAt(t, now, transport, secrets).Issue(spec); !errors.Is(err, ErrInvalidCapability) {
				t.Fatalf("Issue error = %v", err)
			}
		})
	}

	spec := validSpec(now)
	service := newServiceAt(t, now, transport, secrets)
	client, err := service.Issue(spec)
	if err != nil {
		t.Fatal(err)
	}
	schema := spec.Purposes["catalog.read"]
	schema.Path = "/changed"
	schema.SecretQuery["password"] = "changed-ref"
	spec.Purposes["catalog.read"] = schema
	if _, _, err := client.Fetch(context.Background(), "catalog.read", nil); err != nil {
		t.Fatal(err)
	}
	if got := transport.requests[0]; got.Path != "/api/catalog" || got.Query["password"] != "secret" {
		t.Fatalf("issued schema was mutable: %+v", got)
	}
}

func TestIssueRejectsCredentialAliasesBeforeCreatingCapability(t *testing.T) {
	now := time.Unix(65_000, 0)
	credentialKeys := []string{
		"pass",
		"apiSecret",
		"accessKeyId",
		"sessionId",
		"sig",
		"signature",
		"jwt",
		"X-Amz-Credential",
		"x_amz.security_token",
		"x-goog-signature",
		"private.token",
		"OAuth_Token_Secret",
		"custom-password",
		"provider.credentials",
		"user",
		"username",
		"custom-token",
		"page_token",
	}
	for _, key := range credentialKeys {
		for _, location := range []string{"static", "parameter"} {
			t.Run(location+"/"+key, func(t *testing.T) {
				transport := &fakeTransport{}
				secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
				service := newServiceAt(t, now, transport, secrets)
				spec := validSpec(now)
				schema := spec.Purposes["catalog.read"]
				if location == "static" {
					schema.StaticQuery[key] = "attacker-controlled"
				} else {
					schema.Parameters[key] = ParameterRule{MaxBytes: 32}
				}
				spec.Purposes["catalog.read"] = schema

				if _, err := service.Issue(spec); !errors.Is(err, ErrInvalidCapability) {
					t.Fatalf("Issue error = %v", err)
				}
				service.mu.Lock()
				capabilities := len(service.capabilities)
				service.mu.Unlock()
				transport.mu.Lock()
				checkCalls, requests := transport.checkCalls, len(transport.requests)
				transport.mu.Unlock()
				secrets.mu.Lock()
				secretCalls := secrets.calls
				secrets.mu.Unlock()
				if capabilities != 0 || checkCalls != 0 || requests != 0 || secretCalls != 0 {
					t.Fatalf("invalid schema crossed issuance boundary: capabilities=%d checks=%d requests=%d secret calls=%d", capabilities, checkCalls, requests, secretCalls)
				}
			})
		}
	}

	transport := &fakeTransport{}
	service := newServiceAt(t, now, transport, &fakeSecrets{})
	spec := validSpec(now)
	schema := spec.Purposes["catalog.read"]
	schema.SecretQuery = make(map[string]string, len(credentialKeys))
	for index, key := range credentialKeys {
		schema.SecretQuery[key] = fmt.Sprintf("credential-ref-%d", index)
	}
	spec.Purposes["catalog.read"] = schema
	if _, err := service.Issue(spec); err != nil {
		t.Fatalf("credential aliases in SecretQuery rejected: %v", err)
	}
}

func TestCredentialQueryKeyPoliciesPreservePublicCompatibility(t *testing.T) {
	for _, key := range []string{"user", "username", "custom-token", "page_token"} {
		if IsPublicCredentialQueryKey(key) {
			t.Errorf("public classifier newly rejected legacy-compatible key %q", key)
		}
	}
	for _, key := range []string{
		"private_token", "feed-token", "X-API-Key", "my.custom.secret",
		"access.key_id", "X-Amz-Credential", "signature", "provider-password",
	} {
		if !IsPublicCredentialQueryKey(key) {
			t.Errorf("public classifier accepted credential key %q", key)
		}
	}
	for _, key := range []string{"user", "username", "custom-token", "page_token"} {
		if !IsStructuredCredentialQueryKey(key) {
			t.Errorf("structured non-secret classifier accepted credential-shaped key %q", key)
		}
	}
}
