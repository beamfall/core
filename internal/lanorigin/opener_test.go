package lanorigin

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type testDialer struct {
	remote  *net.TCPAddr
	servers chan net.Conn
	dials   atomic.Int32
	address string
	wrap    func(net.Conn) net.Conn
}

func (d *testDialer) DialContext(_ context.Context, _, address string) (net.Conn, error) {
	d.dials.Add(1)
	d.address = address
	client, server := net.Pipe()
	d.servers <- server
	var result net.Conn = &remoteConn{Conn: client, remote: d.remote}
	if d.wrap != nil {
		result = d.wrap(result)
	}
	return result, nil
}

type remoteConn struct {
	net.Conn
	remote net.Addr
}

func (c *remoteConn) RemoteAddr() net.Addr { return c.remote }

type passVerifier struct{ calls atomic.Int32 }

func (v *passVerifier) Verify(_ context.Context, conn net.Conn, _ Binding) (net.Conn, error) {
	v.calls.Add(1)
	return conn, nil
}

type blockingVerifier struct{ started chan struct{} }

func (v blockingVerifier) Verify(ctx context.Context, _ net.Conn, _ Binding) (net.Conn, error) {
	close(v.started)
	<-ctx.Done()
	return nil, context.Cause(ctx)
}

type gatedVerifier struct {
	started chan struct{}
	release chan struct{}
}

func (v gatedVerifier) Verify(_ context.Context, conn net.Conn, _ Binding) (net.Conn, error) {
	close(v.started)
	<-v.release
	return conn, nil
}

type bodyDeadlineConn struct {
	net.Conn
	calls atomic.Int32
}

func (c *bodyDeadlineConn) SetReadDeadline(deadline time.Time) error {
	if c.calls.Add(1) > 1 {
		return errors.New("test body deadline unsupported")
	}
	return c.Conn.SetReadDeadline(deadline)
}

func testRuntime(t *testing.T, verifier Verifier) (*Registry, Binding, *testDialer, *Opener) {
	t.Helper()
	req := testIssue()
	req.Peer = netip.MustParseAddrPort("192.168.1.20:8443")
	r := NewRegistry()
	binding, err := r.Issue(req)
	if err != nil {
		t.Fatal(err)
	}
	dialer := &testDialer{remote: &net.TCPAddr{IP: net.ParseIP("192.168.1.20").To4(), Port: 8443}, servers: make(chan net.Conn, 8)}
	opener, err := NewOpener(r, dialer, map[string]Verifier{"spki-v1": verifier}, 4)
	if err != nil {
		t.Fatal(err)
	}
	return r, binding, dialer, opener
}

func TestOpenPinsDialAndVerifiesBeforeCredentials(t *testing.T) {
	verifier := &passVerifier{}
	_, binding, dialer, opener := testRuntime(t, verifier)
	result := make(chan error, 1)
	go func() {
		server := <-dialer.servers
		request, err := http.ReadRequest(bufio.NewReader(server))
		if err != nil {
			result <- err
			return
		}
		if request.URL.RequestURI() != "/auto/v7?profile=mobile" || request.Header.Get("Authorization") != "Bearer secret" {
			result <- errors.New("request lost its enrolled route or header")
			return
		}
		_, err = io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
		result <- err
	}()
	response, err := opener.Open(context.Background(), testScope(), binding.ID, Request{
		Method: "GET", Target: "/auto/v7?profile=mobile", Header: http.Header{"Authorization": {"Bearer secret"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "ok" || dialer.address != "192.168.1.20:8443" || verifier.calls.Load() != 1 {
		t.Fatalf("body=%q address=%q verifierCalls=%d", body, dialer.address, verifier.calls.Load())
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestOpenRefusesRouteAndScopeBeforeDial(t *testing.T) {
	_, binding, dialer, opener := testRuntime(t, &passVerifier{})
	if _, err := opener.Open(context.Background(), testScope(), binding.ID, Request{Method: "GET", Target: "/management/users"}); !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("management open = %v", err)
	}
	wrong := testScope()
	wrong.PluginID = "other-plugin"
	if _, err := opener.Open(context.Background(), wrong, binding.ID, Request{Method: "GET", Target: "/auto/v1"}); !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("cross-plugin open = %v", err)
	}
	if dialer.dials.Load() != 0 {
		t.Fatalf("refused requests dialed %d times", dialer.dials.Load())
	}
}

func TestOpenClosesSubstitutedPeerBeforeHeaders(t *testing.T) {
	verifier := &passVerifier{}
	_, binding, dialer, opener := testRuntime(t, verifier)
	dialer.remote = &net.TCPAddr{IP: net.ParseIP("169.254.169.254").To4(), Port: 80}
	_, err := opener.Open(context.Background(), testScope(), binding.ID, Request{
		Method: "GET", Target: "/auto/v1", Header: http.Header{"Authorization": {"Bearer secret"}},
	})
	if !errors.Is(err, ErrBindingRefused) || verifier.calls.Load() != 0 {
		t.Fatalf("substituted peer error=%v verifierCalls=%d", err, verifier.calls.Load())
	}
	server := <-dialer.servers
	_ = server.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	buffer := make([]byte, 1)
	n, _ := server.Read(buffer)
	if n != 0 {
		t.Fatal("credentials were sent to substituted peer")
	}
}

func TestRevocationCancelsVerificationBeforeRequest(t *testing.T) {
	started := make(chan struct{})
	r, binding, dialer, opener := testRuntime(t, blockingVerifier{started: started})
	result := make(chan error, 1)
	go func() {
		_, err := opener.Open(context.Background(), testScope(), binding.ID, Request{
			Method: "GET", Target: "/auto/v1", Header: http.Header{"Authorization": {"Bearer secret"}},
		})
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("verifier did not start")
	}
	if err := r.Revoke(testScope(), binding.ID, binding.Version); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("revoked open = %v", err)
	}
	server := <-dialer.servers
	_ = server.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	buffer := make([]byte, 1)
	n, _ := server.Read(buffer)
	if n != 0 {
		t.Fatal("request bytes were sent before revoked verification completed")
	}
}

func TestEpochRotationAtVerifierBoundaryCannotWriteCredentials(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	r, binding, dialer, opener := testRuntime(t, gatedVerifier{started: started, release: release})
	result := make(chan error, 1)
	go func() {
		_, err := opener.Open(context.Background(), testScope(), binding.ID, Request{
			Method: "GET", Target: "/auto/v1", Header: http.Header{"Authorization": {"Bearer secret"}},
		})
		result <- err
	}()
	<-started
	if err := r.AdvanceEpoch(testScope(), binding.Epoch, binding.Epoch+1); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-result; !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("rotated open = %v", err)
	}
	server := <-dialer.servers
	_ = server.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	buffer := make([]byte, 1)
	if n, _ := server.Read(buffer); n != 0 {
		t.Fatal("credentials crossed a completed epoch rotation")
	}
}

func TestVerifierTimeoutClosesWithoutWriting(t *testing.T) {
	req := testIssue()
	req.Policy.VerifyTimeout = 25 * time.Millisecond
	r := NewRegistry()
	binding, err := r.Issue(req)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	dialer := &testDialer{remote: &net.TCPAddr{IP: net.ParseIP("192.168.1.20").To4(), Port: 8443}, servers: make(chan net.Conn, 1)}
	opener, err := NewOpener(r, dialer, map[string]Verifier{"spki-v1": blockingVerifier{started: started}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	_, err = opener.Open(context.Background(), testScope(), binding.ID, Request{Method: "GET", Target: "/auto/v1"})
	if !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("verifier timeout = %v", err)
	}
}

func TestResponseBodyByteBoundReleasesAdmission(t *testing.T) {
	_, binding, dialer, opener := testRuntime(t, &passVerifier{})
	go func() {
		server := <-dialer.servers
		_, _ = http.ReadRequest(bufio.NewReader(server))
		_, _ = io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 1025\r\n\r\n"+string(bytes.Repeat([]byte{'x'}, 1025)))
	}()
	response, err := opener.Open(context.Background(), testScope(), binding.ID, Request{Method: "GET", Target: "/auto/v1"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(response.Body)
	if !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("oversized body error = %v", err)
	}
}

func TestOpenRefusesRedirectWithoutFollowingLocation(t *testing.T) {
	_, binding, dialer, opener := testRuntime(t, &passVerifier{})
	go func() {
		server := <-dialer.servers
		_, _ = http.ReadRequest(bufio.NewReader(server))
		_, _ = io.WriteString(server, "HTTP/1.1 302 Found\r\nLocation: http://169.254.169.254/latest\r\nContent-Length: 0\r\n\r\n")
	}()
	response, err := opener.Open(context.Background(), testScope(), binding.ID, Request{Method: "GET", Target: "/auto/v1"})
	if response != nil || !errors.Is(err, ErrBindingRefused) || dialer.dials.Load() != 1 {
		t.Fatalf("redirect response=%v error=%v dials=%d", response, err, dialer.dials.Load())
	}
}

func TestBodyDeadlineFailureClosesAndReleases(t *testing.T) {
	_, binding, dialer, opener := testRuntime(t, &passVerifier{})
	dialer.wrap = func(conn net.Conn) net.Conn { return &bodyDeadlineConn{Conn: conn} }
	go func() {
		server := <-dialer.servers
		_, _ = http.ReadRequest(bufio.NewReader(server))
		_, _ = io.WriteString(server, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
	}()
	response, err := opener.Open(context.Background(), testScope(), binding.ID, Request{Method: "GET", Target: "/auto/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(response.Body); !errors.Is(err, ErrBindingRefused) {
		t.Fatalf("body without enforceable deadline = %v", err)
	}
}

func TestOpenConcurrentAdmissionIsBounded(t *testing.T) {
	r := NewRegistry()
	req := testIssue()
	req.Policy.MaxConcurrent = 1
	binding, err := r.Issue(req)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	dialer := &testDialer{remote: &net.TCPAddr{IP: net.ParseIP("192.168.1.20").To4(), Port: 8443}, servers: make(chan net.Conn, 8)}
	opener, err := NewOpener(r, dialer, map[string]Verifier{"spki-v1": blockingVerifier{started: started}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = opener.Open(ctx, testScope(), binding.ID, Request{Method: "GET", Target: "/auto/v1"})
	}()
	<-started
	if _, err := opener.Open(context.Background(), testScope(), binding.ID, Request{Method: "GET", Target: "/auto/v1"}); !errors.Is(err, ErrBindingBusy) {
		t.Fatalf("second open = %v", err)
	}
	cancel()
	wg.Wait()
}
