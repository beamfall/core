package nodehostd

import (
	"errors"
	"log/slog"
	"net"
	"testing"
	"time"
)

type tempAcceptError struct{}

func (tempAcceptError) Error() string   { return "accept: too many open files" }
func (tempAcceptError) Timeout() bool   { return true }
func (tempAcceptError) Temporary() bool { return true }

// flakyListener returns one scripted error per Accept, then delegates.
type flakyListener struct {
	net.Listener
	errs chan error
}

func (l *flakyListener) Accept() (net.Conn, error) {
	select {
	case err := <-l.errs:
		return nil, err
	default:
		return l.Listener.Accept()
	}
}

// A temporary Accept error must not retire the listener; a permanent one must.
func TestServeRetriesTemporaryAcceptErrorsAndStopsOnPermanent(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = inner.Close() }()
	ln := &flakyListener{Listener: inner, errs: make(chan error, 2)}
	ln.errs <- tempAcceptError{}
	ln.errs <- tempAcceptError{}

	server := NewServer(nil, ProductionPolicy(), nil, slog.New(slog.DiscardHandler))
	done := make(chan error, 1)
	go func() { done <- server.Serve(ln) }()

	select {
	case err := <-done:
		t.Fatalf("Serve returned after temporary accept errors: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	conn, err := net.Dial("tcp", inner.Addr().String())
	if err != nil {
		t.Fatalf("dial after temporary errors: %v", err)
	}
	waitForShutdownTestHandler(t, server)
	_ = conn.Close()

	permanent := errors.New("accept: permanent failure")
	ln.errs <- permanent
	extra, err := net.Dial("tcp", inner.Addr().String())
	if err == nil {
		_ = extra.Close()
	}
	select {
	case err := <-done:
		if !errors.Is(err, permanent) {
			t.Fatalf("Serve error = %v, want permanent failure", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not return on a permanent accept error")
	}
	server.Shutdown()
}
