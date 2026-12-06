package lanorigin

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"testing"
	"time"
)

func testScope() Scope {
	return Scope{ServerID: "server-1", PluginID: "plugin-live", LibraryID: "library-tv", DeviceID: "device-1"}
}

func testPolicy() Policy {
	return Policy{
		Routes:         []RouteRule{{Method: "GET", PathPrefix: "/auto/", AllowedQueryKeys: []string{"profile"}}},
		AllowedHeaders: []string{"Authorization", "X-Device-Ticket"}, MaxConcurrent: 2,
		MaxResponseBytes: 1024, ConnectTimeout: time.Second, HeaderTimeout: time.Second,
		VerifyTimeout: time.Second, IdleTimeout: time.Second, MaxHeaderBytes: 4096,
	}
}

func testIssue() IssueRequest {
	return IssueRequest{
		Scope: testScope(), Peer: netip.MustParseAddrPort("192.168.1.20:8443"),
		Transport: TransportTLS, Verifier: VerifierPolicy{ID: "spki-v1", Assurance: AssuranceCryptographic},
		Policy: testPolicy(), OperatorApproved: true, ExpiresAt: time.Now().Add(time.Hour), Epoch: 1,
	}
}

func TestRegistryIssuesOpaqueScopedImmutableBindings(t *testing.T) {
	random := bytes.NewReader(bytes.Repeat([]byte{0x42}, 128))
	r := newRegistry(random, time.Now)
	binding, err := r.Issue(testIssue())
	if err != nil {
		t.Fatal(err)
	}
	if !validOpaqueID(binding.ID) || len(binding.ID) < 32 {
		t.Fatalf("binding ID %q is not an unguessable opaque reference", binding.ID)
	}
	binding.Policy.Routes[0].PathPrefix = "/management/"
	binding.Policy.AllowedHeaders[0] = "Host"
	stored, err := r.Lookup(testScope(), binding.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Policy.Routes[0].PathPrefix != "/auto/" || stored.Policy.AllowedHeaders[0] != "Authorization" {
		t.Fatal("caller mutated the stored binding snapshot")
	}
	wrong := testScope()
	wrong.LibraryID = "other-library"
	if _, err := r.Lookup(wrong, binding.ID); !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("cross-library lookup error = %v", err)
	}
}

func TestRegistryRevokeIsCASAndCancelsActiveOpen(t *testing.T) {
	r := newRegistry(bytes.NewReader(bytes.Repeat([]byte{0x24}, 128)), time.Now)
	binding, err := r.Issue(testIssue())
	if err != nil {
		t.Fatal(err)
	}
	_, lease, release, err := r.Acquire(context.Background(), testScope(), binding.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := r.Revoke(testScope(), binding.ID, binding.Version+1); !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("wrong-version revoke = %v", err)
	}
	if err := r.Revoke(testScope(), binding.ID, binding.Version); err != nil {
		t.Fatal(err)
	}
	select {
	case <-lease.Done():
		if !errors.Is(context.Cause(lease), ErrBindingRevoked) {
			t.Fatalf("lease cause = %v", context.Cause(lease))
		}
	case <-time.After(time.Second):
		t.Fatal("revocation did not cancel active open")
	}
	if _, err := r.Lookup(testScope(), binding.ID); !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("revoked lookup = %v", err)
	}
}

func TestBindingExpiryCancelsActiveOpen(t *testing.T) {
	req := testIssue()
	req.ExpiresAt = time.Now().Add(25 * time.Millisecond)
	r := NewRegistry()
	binding, err := r.Issue(req)
	if err != nil {
		t.Fatal(err)
	}
	_, lease, release, err := r.Acquire(context.Background(), testScope(), binding.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	select {
	case <-lease.Done():
		if !errors.Is(context.Cause(lease), ErrBindingRefused) {
			t.Fatalf("expiry cause = %v", context.Cause(lease))
		}
	case <-time.After(time.Second):
		t.Fatal("expiry did not cancel active open")
	}
	if _, err := r.Lookup(testScope(), binding.ID); !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("expired lookup = %v", err)
	}
}

func TestHostEpochRotationRevokesOldBindings(t *testing.T) {
	r := NewRegistry()
	binding, err := r.Issue(testIssue())
	if err != nil {
		t.Fatal(err)
	}
	_, lease, release, err := r.Acquire(context.Background(), testScope(), binding.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := r.AdvanceEpoch(testScope(), 1, 2); err != nil {
		t.Fatal(err)
	}
	select {
	case <-lease.Done():
	case <-time.After(time.Second):
		t.Fatal("epoch rotation did not cancel active binding")
	}
	if _, err := r.Lookup(testScope(), binding.ID); !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("old binding after epoch rotation = %v", err)
	}
	old := testIssue()
	if _, err := r.Issue(old); !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("old epoch was reissued: %v", err)
	}
	current := testIssue()
	current.Epoch = 2
	if _, err := r.Issue(current); err != nil {
		t.Fatalf("current epoch issue = %v", err)
	}
}

func TestScopeRemovalCancelsEveryLibraryBinding(t *testing.T) {
	r := NewRegistry()
	first, err := r.Issue(testIssue())
	if err != nil {
		t.Fatal(err)
	}
	secondReq := testIssue()
	secondReq.Scope.DeviceID = "device-2"
	second, err := r.Issue(secondReq)
	if err != nil {
		t.Fatal(err)
	}
	_, firstLease, firstRelease, err := r.Acquire(context.Background(), first.Scope, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer firstRelease()
	_, secondLease, secondRelease, err := r.Acquire(context.Background(), second.Scope, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer secondRelease()
	count, err := r.RevokeScope(ScopeSelector{ServerID: first.Scope.ServerID, PluginID: first.Scope.PluginID, LibraryID: first.Scope.LibraryID})
	if err != nil || count != 2 {
		t.Fatalf("RevokeScope() = %d, %v", count, err)
	}
	for name, lease := range map[string]context.Context{"first": firstLease, "second": secondLease} {
		select {
		case <-lease.Done():
		case <-time.After(time.Second):
			t.Fatalf("%s lease remained active", name)
		}
	}
}

func TestWriteGateDoesNotBlockUnrelatedBindingsAndRechecksExpiry(t *testing.T) {
	now := time.Now()
	random := append(bytes.Repeat([]byte{0x61}, bindingRandomBytes), bytes.Repeat([]byte{0x62}, bindingRandomBytes)...)
	random = append(random, bytes.Repeat([]byte{0x63}, bindingRandomBytes)...)
	r := newRegistry(bytes.NewReader(random), func() time.Time { return now })
	first, err := r.Issue(testIssue())
	if err != nil {
		t.Fatal(err)
	}
	secondReq := testIssue()
	secondReq.Scope.LibraryID = "library-other"
	second, err := r.Issue(secondReq)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- r.writeIfCurrent(first, func() error {
			close(started)
			<-release
			return nil
		})
	}()
	<-started
	lookupDone := make(chan error, 1)
	go func() {
		_, lookupErr := r.Lookup(second.Scope, second.ID)
		lookupDone <- lookupErr
	}()
	select {
	case err := <-lookupDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(100 * time.Millisecond):
		t.Fatal("one binding write blocked an unrelated lookup")
	}
	if err := r.Revoke(second.Scope, second.ID, second.Version); err != nil {
		t.Fatalf("unrelated revoke blocked: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	expiringReq := testIssue()
	expiringReq.Scope.DeviceID = "expiring-device"
	expiringReq.ExpiresAt = now.Add(time.Minute)
	expiring, err := r.Issue(expiringReq)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	called := false
	if err := r.writeIfCurrent(expiring, func() error { called = true; return nil }); !errors.Is(err, ErrBindingRefused) || called {
		t.Fatalf("expired write error=%v called=%v", err, called)
	}
}

func TestIssueRejectsPlaintextWithoutStreamIdentity(t *testing.T) {
	for name, verifier := range map[string]VerifierPolicy{
		"none":       {},
		"discovered": {ID: "device-id-only"},
		"silent LAN": {ID: "lan", Assurance: AssuranceTrustedLAN},
	} {
		t.Run(name, func(t *testing.T) {
			req := testIssue()
			req.Transport = TransportHTTP
			req.Peer = netip.MustParseAddrPort("192.168.1.20:5004")
			req.Verifier = verifier
			if _, err := NewRegistry().Issue(req); !errors.Is(err, ErrInvalidBinding) {
				t.Fatalf("Issue() = %v", err)
			}
		})
	}
	req := testIssue()
	req.Transport = TransportHTTP
	req.Peer = netip.MustParseAddrPort("192.168.1.20:5004")
	req.Verifier = VerifierPolicy{ID: "explicit-lan-challenge", Assurance: AssuranceTrustedLAN, TrustedLANOptIn: true}
	if _, err := NewRegistry().Issue(req); err != nil {
		t.Fatalf("explicit verified trusted-LAN policy refused: %v", err)
	}
}

func TestIssueRejectsAmbiguousPeersAndInvalidPolicy(t *testing.T) {
	for _, peer := range []string{
		"[::ffff:192.168.1.20]:5004", "[fe80::1]:5004", "[ff02::1]:5004", "0.0.0.0:5004",
		"169.254.169.254:80", "[fd00:ec2::254]:80", "8.8.8.8:5004", "127.0.0.1:5004",
	} {
		req := testIssue()
		req.Peer = netip.MustParseAddrPort(peer)
		if _, err := NewRegistry().Issue(req); !errors.Is(err, ErrInvalidBinding) {
			t.Fatalf("peer %s accepted: %v", peer, err)
		}
	}
	req := testIssue()
	req.Policy.Routes[0].PathPrefix = "/auto/../management"
	if _, err := NewRegistry().Issue(req); !errors.Is(err, ErrInvalidBinding) {
		t.Fatalf("management traversal policy accepted: %v", err)
	}
	linkLocal := testIssue()
	linkLocal.Peer = netip.MustParseAddrPort("169.254.1.20:8443")
	if _, err := NewRegistry().Issue(linkLocal); err != nil {
		t.Fatalf("ordinary IPv4 link-local peer required an IPv6 zone: %v", err)
	}
	ipv6LinkLocal := testIssue()
	ipv6LinkLocal.Peer = netip.MustParseAddrPort("[fe80::1]:8443")
	ipv6LinkLocal.Zone = "eth0"
	if _, err := NewRegistry().Issue(ipv6LinkLocal); err != nil {
		t.Fatalf("scoped IPv6 link-local peer refused: %v", err)
	}
	ipv6LinkLocal.Zone = "eth0]:80"
	if _, err := NewRegistry().Issue(ipv6LinkLocal); !errors.Is(err, ErrInvalidBinding) {
		t.Fatalf("zone syntax injection accepted: %v", err)
	}
}
