package remoteaccess

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

func yamuxSessionPair(t *testing.T) (*yamux.Session, *yamux.Session) {
	t.Helper()
	a, b := net.Pipe()
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	relay, err := yamux.Client(a, cfg)
	if err != nil {
		t.Fatal(err)
	}
	core, err := yamux.Server(b, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = relay.Close(); _ = core.Close() })
	return relay, core
}

// yamuxStreamPair returns the client-side and server-side ends of one stream
// over a real in-memory yamux session pair.
func yamuxStreamPair(t *testing.T) (relaySide, coreSide *yamux.Stream) {
	t.Helper()
	relay, core := yamuxSessionPair(t)
	var err error
	accepted := make(chan *yamux.Stream, 1)
	go func() {
		s, err := core.AcceptStream()
		if err == nil {
			accepted <- s
		}
	}()
	relaySide, err = relay.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case coreSide = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("stream not accepted")
	}
	return relaySide, coreSide
}

func waitHandleStream(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatalf("handleStream did not join after %s: surviving read is parked", what)
	}
}

// A backend that resets the connection must release the handler even though the
// relay peer stays quiet (CORE-0765).
func TestHandleStreamJoinsPromptlyAfterBackendReset(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetLinger(0)
		}
		_ = conn.Close() // RST
	}()
	_, coreSide := yamuxStreamPair(t)
	client := &RelayClient{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		client.handleStream(context.Background(), coreSide, ln.Addr().String(), 0)
	}()
	waitHandleStream(t, done, "backend reset")
}

// Context cancellation must also join the handler without peer activity.
func TestHandleStreamJoinsPromptlyAfterContextCancel(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	held := make(chan net.Conn, 1)
	go func() {
		if conn, err := ln.Accept(); err == nil {
			held <- conn
		}
	}()
	_, coreSide := yamuxStreamPair(t)
	ctx, cancel := context.WithCancel(context.Background())
	client := &RelayClient{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		client.handleStream(ctx, coreSide, ln.Addr().String(), 0)
	}()
	select {
	case conn := <-held:
		t.Cleanup(func() { _ = conn.Close() })
	case <-time.After(5 * time.Second):
		t.Fatal("backend not dialed")
	}
	cancel()
	waitHandleStream(t, done, "context cancel")
}

// A backend that ignores a request FIN must not hold up reconnect after
// the entire carrier disappears.
func TestRelayCarryReturnsAfterCarrierLossWithSilentBackend(t *testing.T) {
	backend, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	relay, core := yamuxSessionPair(t)
	client := &RelayClient{}
	client.SetBackendAddr(backend.Addr().String())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Carry(ctx, core) }()
	stream, err := relay.OpenStream()
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	_ = backend.SetDeadline(deadline)
	conn, err := backend.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(deadline)
	if _, err := conn.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("backend expected FIN, got %v", err)
	}
	_ = relay.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("unexpected carrier loss reported as clean shutdown")
		}
	case <-time.After(time.Second):
		t.Fatal("silent backend prevented Carry returning after carrier loss")
	}
}
