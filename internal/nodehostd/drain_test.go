package nodehostd_test

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"sync"
	"testing"

	"github.com/beamfall/core/internal/nodehost"
	"github.com/beamfall/core/internal/nodehostd"
)

// closableStore stands in for the main's store: a session admission reads it,
// and the app closes it only after the node listener has shut down.
type closableStore struct {
	mu          sync.Mutex
	closed      bool
	afterClose  int
	admissions  int
	admitterOut bool
}

func (s *closableStore) read() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		s.afterClose++
	}
	s.admissions++
}

func (s *closableStore) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
}

// heldAdmitter parks inside OpenSession, where the real admitter touches the
// store, until the test lets it proceed.
type heldAdmitter struct {
	store   *closableStore
	entered chan struct{}
	proceed chan struct{}
}

func (a heldAdmitter) OpenSession(nodehost.SessionRequest, nodehost.CompatibilityPolicy) (nodehost.Admission, error) {
	close(a.entered)
	<-a.proceed
	a.store.read()
	a.store.mu.Lock()
	a.store.admitterOut = true
	a.store.mu.Unlock()
	return nodehost.AdmitServing, nil
}

// Shutdown must not return while a live node connection is still inside its
// session admission, so the app's store close that follows can never race a
// handler's store read (CORE-0699). Ordering is driven by channels only.
func TestShutdownWaitsForAdmissionBeforeStoreClose(t *testing.T) {
	mainCert, mainPin := genSelfSigned(t)
	nodeCert, _ := genSelfSigned(t)
	store := &closableStore{}
	admitter := heldAdmitter{store: store, entered: make(chan struct{}), proceed: make(chan struct{})}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := nodehostd.NewServer(admitter, nodehostd.ProductionPolicy(), &tls.Config{
		Certificates: []tls.Certificate{mainCert},
		ClientAuth:   tls.RequireAnyClientCert,
		MinVersion:   tls.VersionTLS12,
	}, nil)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	client := make(chan error, 1)
	go func() {
		_, err := nodehostd.OpenSession(context.Background(),
			nodehostd.DialConfig{Addr: ln.Addr().String(), NodeCert: nodeCert, MainSPKIPin: mainPin}, "node-a", 1)
		client <- err
	}()
	<-admitter.entered

	// The app's teardown: stop accepting, then retire the handlers.
	_ = ln.Close()
	if err := <-served; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Serve after listener close = %v, want %v", err, net.ErrClosed)
	}
	shutdown := make(chan struct{})
	go func() {
		defer close(shutdown)
		srv.Shutdown()
	}()
	// Shutdown closes the live connection before it joins the handlers, so
	// the node seeing its session cut means Shutdown has reached the join.
	if err := <-client; err == nil {
		t.Fatal("node session completed although shutdown cut its connection")
	}
	select {
	case <-shutdown:
		t.Fatal("Shutdown returned while a handler was still inside the admitter")
	default:
	}
	close(admitter.proceed)
	<-shutdown
	store.close()

	store.mu.Lock()
	defer store.mu.Unlock()
	if !store.admitterOut || store.admissions != 1 {
		t.Fatalf("admission did not finish before Shutdown returned: out=%v reads=%d", store.admitterOut, store.admissions)
	}
	if store.afterClose != 0 {
		t.Fatalf("store read after close %d time(s)", store.afterClose)
	}
}
