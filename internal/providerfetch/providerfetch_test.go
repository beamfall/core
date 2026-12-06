package providerfetch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeTransport struct {
	mu        sync.Mutex
	checkErr  error
	fetchErr  error
	requests  []TransportRequest
	started   chan struct{}
	release   chan struct{}
	active    int
	maxActive int
}

func (f *fakeTransport) CheckStructuredProviderOrigin(string) error { return f.checkErr }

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

func (s *sharedSecrets) ResolveSecrets(_ Binding, _ []string, expectedEpoch uint64) (map[string]string, error) {
	if expectedEpoch != 7 {
		return nil, ErrStaleSecretEpoch
	}
	return s.values, nil
}

func (s *fakeSecrets) ResolveSecrets(_ Binding, refs []string, expectedEpoch uint64) (map[string]string, error) {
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

func newServiceAt(now time.Time, transport *fakeTransport, secrets *fakeSecrets) *Service {
	service := New(transport, secrets)
	service.now = func() time.Time { return now }
	return service
}

func TestCapabilityFetchResolvesSecretsInsideTransport(t *testing.T) {
	now := time.Unix(10_000, 0)
	transport := &fakeTransport{}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "correct horse"}}
	service := newServiceAt(now, transport, secrets)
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

func TestCapabilityRejectsBeforeSecretResolution(t *testing.T) {
	now := time.Unix(20_000, 0)
	transport := &fakeTransport{}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
	service := newServiceAt(now, transport, secrets)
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
	service := New(transport, secrets)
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
	service := newServiceAt(now, transport, secrets)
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
}

func TestCapabilityConcurrencyAndRevocationCancel(t *testing.T) {
	now := time.Unix(40_000, 0)
	transport := &fakeTransport{started: make(chan struct{}, 1), release: make(chan struct{})}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": "secret"}}
	service := newServiceAt(now, transport, secrets)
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
}

func TestCapabilityErrorsNeverWrapSecretOrTransportDetail(t *testing.T) {
	now := time.Unix(50_000, 0)
	secret := "must-not-leak"
	transport := &fakeTransport{fetchErr: fmt.Errorf("upstream https://provider.example/?password=%s", secret)}
	secrets := &fakeSecrets{data: map[string]string{"provider-user": "alice", "provider-password": secret}}
	service := newServiceAt(now, transport, secrets)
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
	service := newServiceAt(now, transport, secrets)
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
}

func TestCapabilityTreatsResolvedSecretMapAsBorrowedReadOnly(t *testing.T) {
	now := time.Unix(57_000, 0)
	transport := &fakeTransport{}
	values := map[string]string{
		"provider-user":     "alice",
		"provider-password": "shared-secret",
	}
	service := New(transport, &sharedSecrets{values: values})
	service.now = func() time.Time { return now }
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
			if _, err := newServiceAt(now, transport, secrets).Issue(spec); !errors.Is(err, ErrInvalidCapability) {
				t.Fatalf("Issue error = %v", err)
			}
		})
	}

	spec := validSpec(now)
	service := newServiceAt(now, transport, secrets)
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
