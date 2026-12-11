package nodehostd

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"log/slog"
	"math/big"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/nodehost"
)

// countingAdmitter records whether the main ever ran admission. A transport
// version mismatch must be refused before admission, so a mismatched node
// never reaches the compatibility decision at all.
type countingAdmitter struct{ calls atomic.Int32 }

func (a *countingAdmitter) OpenSession(nodehost.SessionRequest, nodehost.CompatibilityPolicy) (nodehost.Admission, error) {
	a.calls.Add(1)
	return nodehost.AdmitServing, nil
}

// A node built against a different session-transport version than the main
// must be refused with an explicit error over the real mTLS leg, and must not
// be admitted or even evaluated. The contract-revision skew one layer up is
// covered by TestSessionRevisionSkewRefused and the nodehost compatibility
// table; this pins the transport layer below it (GCR-026-B).
func TestOpenSessionTransportVersionMismatchRefusedBeforeAdmission(t *testing.T) {
	for _, version := range []int{protoVersion - 1, protoVersion + 1} {
		admitter := &countingAdmitter{}
		addr := startVersionTestServer(t, admitter)
		resp := sendOpenSession(t, addr, openSessionRequest{Type: "open-session", Version: version, NodeID: "node-a", Revision: 1})
		if resp.Type != "open-session-result" {
			t.Fatalf("version %d: response type = %q, want open-session-result", version, resp.Type)
		}
		if resp.Error != "unsupported session transport version" {
			t.Fatalf("version %d: error = %q, want unsupported session transport version", version, resp.Error)
		}
		if resp.Admission != "" {
			t.Fatalf("version %d: admission = %q, want none on a version mismatch", version, resp.Admission)
		}
		if n := admitter.calls.Load(); n != 0 {
			t.Fatalf("version %d: admitter ran %d times, want 0 (mismatch must fail before admission)", version, n)
		}
	}

	// Control: the same leg at the matching version reaches admission, so the
	// refusal above is the version check and not a broken harness.
	admitter := &countingAdmitter{}
	addr := startVersionTestServer(t, admitter)
	resp := sendOpenSession(t, addr, openSessionRequest{Type: "open-session", Version: protoVersion, NodeID: "node-a", Revision: 1})
	if resp.Error != "" || resp.Admission != string(nodehost.AdmitServing) {
		t.Fatalf("matching version: response = %+v, want admission %q", resp, nodehost.AdmitServing)
	}
	if n := admitter.calls.Load(); n != 1 {
		t.Fatalf("matching version: admitter ran %d times, want 1", n)
	}
}

func startVersionTestServer(t *testing.T, admitter SessionAdmitter) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	mtls := &tls.Config{
		Certificates: []tls.Certificate{versionTestCert(t)},
		ClientAuth:   tls.RequireAnyClientCert,
		MinVersion:   tls.VersionTLS12,
	}
	server := NewServer(admitter, ProductionPolicy(), mtls, slog.New(slog.DiscardHandler))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		_ = listener.Close()
		server.Shutdown()
	})
	return listener.Addr().String()
}

func sendOpenSession(t *testing.T, addr string, req openSessionRequest) openSessionResponse {
	t.Helper()
	conn, err := tls.Dial("tcp", addr, &tls.Config{
		Certificates:       []tls.Certificate{versionTestCert(t)},
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, //nolint:gosec // G402: test client; main pinning is covered by the session tests
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	if err := writeFrame(conn, req); err != nil {
		t.Fatalf("write open-session: %v", err)
	}
	var resp openSessionResponse
	if err := readFrame(conn, &resp); err != nil {
		t.Fatalf("read open-session-result: %v", err)
	}
	return resp
}

func versionTestCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "beamfall-version-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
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
