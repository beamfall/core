package remoteaccess

import (
	"context"
	"io"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// yamuxStreamPair returns the client-side and server-side ends of one stream
// over a real in-memory yamux session pair.
func yamuxStreamPair(t *testing.T) (relaySide, coreSide *yamux.Stream) {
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
