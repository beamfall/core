package nodehostd

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/beamfall/core/internal/nodehost"
)

// shutdownPromptBound is the budget for retiring a session leg whose handler is
// parked on a quiet connection. It sits far below handshakeTimeout, because
// waiting out that timeout is the defect under test.
const shutdownPromptBound = 2 * time.Second

// A node that connects and then goes quiet pins its handler for the whole
// handshake timeout. Closing the listener stops accepts but does not touch that
// handler, so without Shutdown the connection — and the goroutine holding it —
// outlives the main's shutdown. Shutdown must retire both promptly.
func TestShutdownRetiresHandlersHoldingAQuietConnection(t *testing.T) {
	server, listener := startShutdownTestServer(t)
	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	waitForShutdownTestHandler(t, server)

	_ = listener.Close()
	start := time.Now()
	server.Shutdown()
	elapsed := time.Since(start)

	// Shutdown closes the connection out from under the handler, so it returns
	// promptly. Waiting for the handler's own deadline instead would take the
	// full handshakeTimeout, which is exactly the defect this guards.
	if elapsed >= shutdownPromptBound {
		t.Fatalf("Shutdown took %v, want under %v (the handshake timeout is %v)", elapsed, shutdownPromptBound, handshakeTimeout)
	}
	if live := shutdownTestLiveCount(server); live != 0 {
		t.Fatalf("live connections after Shutdown = %d, want 0", live)
	}
	assertShutdownTestConnClosed(t, conn)
}

// Shutdown is idempotent and safe without a preceding Serve, so a listener that
// never bound cannot make the caller's shutdown path panic or block.
func TestShutdownIsIdempotentAndSafeWithoutServe(t *testing.T) {
	server := NewServer(shutdownTestAdmitter{}, nodehost.CompatibilityPolicy{}, &tls.Config{MinVersion: tls.VersionTLS13}, slog.New(slog.DiscardHandler))
	server.Shutdown()
	server.Shutdown()
}

// A connection accepted after Shutdown must be refused outright rather than
// registered against a handler counter nobody will ever wait on again.
func TestServeRefusesConnectionsAfterShutdown(t *testing.T) {
	server, listener := startShutdownTestServer(t)
	server.Shutdown()

	conn, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	assertShutdownTestConnClosed(t, conn)
	if live := shutdownTestLiveCount(server); live != 0 {
		t.Fatalf("live connections after a refused accept = %d, want 0", live)
	}
	_ = listener.Close()
}

type shutdownTestAdmitter struct{}

func (shutdownTestAdmitter) OpenSession(nodehost.SessionRequest, nodehost.CompatibilityPolicy) (nodehost.Admission, error) {
	return "", errors.New("nodehostd shutdown test: no session admission")
}

func startShutdownTestServer(t *testing.T) (*Server, net.Listener) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := NewServer(shutdownTestAdmitter{}, nodehost.CompatibilityPolicy{}, &tls.Config{MinVersion: tls.VersionTLS13}, slog.New(slog.DiscardHandler))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		_ = listener.Close()
		server.Shutdown()
	})
	return server, listener
}

func shutdownTestLiveCount(server *Server) int {
	server.mu.Lock()
	defer server.mu.Unlock()
	return len(server.live)
}

func waitForShutdownTestHandler(t *testing.T, server *Server) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if shutdownTestLiveCount(server) == 1 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("connection was never registered against the session server")
}

func assertShutdownTestConnClosed(t *testing.T, conn net.Conn) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	buf := make([]byte, 1)
	if _, err := conn.Read(buf); !errors.Is(err, io.EOF) {
		t.Fatalf("read after close = %v, want %v", err, io.EOF)
	}
}

func TestServeBoundsConcurrentHandshakes(t *testing.T) {
	server, listener := startShutdownTestServer(t)
	addr := listener.Addr().String()

	conns := make([]net.Conn, 0, maxConcurrentHandshakes)
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for range maxConcurrentHandshakes {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		conns = append(conns, c)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && shutdownTestLiveCount(server) < maxConcurrentHandshakes {
		time.Sleep(5 * time.Millisecond)
	}
	if got := shutdownTestLiveCount(server); got != maxConcurrentHandshakes {
		t.Fatalf("live count = %d, want %d", got, maxConcurrentHandshakes)
	}

	extra, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial extra: %v", err)
	}
	defer func() { _ = extra.Close() }()
	assertShutdownTestConnClosed(t, extra)
}

type allowAllSessionAdmitter struct{}

func (allowAllSessionAdmitter) OpenSession(nodehost.SessionRequest, nodehost.CompatibilityPolicy) (nodehost.Admission, error) {
	return nodehost.AdmitServing, nil
}

func makeTestSelfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatalf("serial: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "nodehostd-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1)},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse cert: %v", err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}
}

func TestServeAdmittedSessionsDoNotStarveHandshakes(t *testing.T) {
	cert := makeTestSelfSignedCert(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	mtls := &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAnyClientCert,
		MinVersion:   tls.VersionTLS13,
	}
	hub := &Hub{
		Authorize: func(_ *x509.Certificate, build string) (string, error) {
			return build, nil
		},
	}
	server := NewServer(allowAllSessionAdmitter{}, ProductionPolicy(), mtls, slog.New(slog.DiscardHandler))
	server.Origins = hub
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() {
		_ = ln.Close()
		server.Shutdown()
	})

	roots := x509.NewCertPool()
	roots.AddCert(cert.Leaf)
	clientTLS := &tls.Config{
		Certificates: []tls.Certificate{cert},
		RootCAs:      roots,
		MinVersion:   tls.VersionTLS13,
	}
	addr := ln.Addr().String()
	enrolled := make([]*tls.Conn, 0, maxConcurrentHandshakes)
	defer func() {
		for _, c := range enrolled {
			_ = c.Close()
		}
	}()
	for i := range maxConcurrentHandshakes {
		c, err := tls.Dial("tcp", addr, clientTLS)
		if err != nil {
			t.Fatalf("dial enroll %d: %v", i, err)
		}
		if err := writeFrame(c, openSessionRequest{
			Type:     "node-enroll",
			Version:  protoVersion,
			NodeID:   fmt.Sprintf("node-%d", i),
			Revision: int(contractRevision),
		}); err != nil {
			_ = c.Close()
			t.Fatalf("write enroll %d: %v", i, err)
		}
		var status message
		if err := readFrame(c, &status); err != nil {
			_ = c.Close()
			t.Fatalf("read node-status %d: %v", i, err)
		}
		enrolled = append(enrolled, c)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		hub.mu.Lock()
		n := len(hub.peers)
		hub.mu.Unlock()
		if n == maxConcurrentHandshakes {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	hub.mu.Lock()
	peers := len(hub.peers)
	hub.mu.Unlock()
	if peers != maxConcurrentHandshakes {
		t.Fatalf("admitted peers = %d, want %d", peers, maxConcurrentHandshakes)
	}

	// A 65th handshake must succeed while all 64 admitted sessions stay open.
	extra, err := tls.Dial("tcp", addr, clientTLS)
	if err != nil {
		t.Fatalf("dial 65th handshake: %v", err)
	}
	defer func() { _ = extra.Close() }()
	_ = extra.SetDeadline(time.Now().Add(5 * time.Second))
	if err := writeFrame(extra, openSessionRequest{
		Type:     "open-session",
		Version:  protoVersion,
		NodeID:   "node-extra",
		Revision: int(contractRevision),
	}); err != nil {
		t.Fatalf("write 65th open-session: %v", err)
	}
	var resp openSessionResponse
	if err := readFrame(extra, &resp); err != nil {
		t.Fatalf("read 65th open-session response: %v", err)
	}
	if resp.Error != "" || resp.Admission != string(nodehost.AdmitServing) {
		t.Fatalf("65th open-session resp = %+v, want admission=%q", resp, nodehost.AdmitServing)
	}
}
