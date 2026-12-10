package nodehostd_test

import (
	"context"
	"crypto/tls"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/nodehost"
	"github.com/beamfall/core/internal/nodehostd"
)

// storeBackedAdmitter stands in for the store-backed nodehost registry: every
// admission reads the store, and a read after the store closed is the defect.
type storeBackedAdmitter struct {
	inner      nodehostd.SessionAdmitter
	entered    chan struct{}
	release    chan struct{}
	storeShut  atomic.Bool
	afterClose atomic.Int32
}

func (a *storeBackedAdmitter) OpenSession(req nodehost.SessionRequest, policy nodehost.CompatibilityPolicy) (nodehost.Admission, error) {
	a.entered <- struct{}{}
	<-a.release
	if a.storeShut.Load() {
		a.afterClose.Add(1)
	}
	return a.inner.OpenSession(req, policy)
}

// The app joins the session leg before it checkpoints and closes the store
// (shutdownSequence: cancel, join workers, checkpoint, close store). Shutdown
// must therefore not return while any handler is still inside an admission,
// or that admission reads a closed store (CORE-0699).
func TestShutdownWaitsForLiveAdmissionsBeforeStoreClose(t *testing.T) {
	mainCert, mainPin := genSelfSigned(t)
	nodeCert, _ := genSelfSigned(t)
	svc, nodeID := enrollNodeA(t, nodeCert, mainPin)
	const nodes = 4
	admitter := &storeBackedAdmitter{
		inner:   svc,
		entered: make(chan struct{}, nodes),
		release: make(chan struct{}),
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := nodehostd.NewServer(admitter, nodehostd.ProductionPolicy(), mtlsConfig(mainCert), nil)
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	var clients sync.WaitGroup
	for range nodes {
		clients.Add(1)
		go func() {
			defer clients.Done()
			_, _ = nodehostd.OpenSession(context.Background(),
				nodehostd.DialConfig{Addr: ln.Addr().String(), NodeCert: nodeCert, MainSPKIPin: mainPin}, nodeID, 1)
		}()
	}
	for i := range nodes {
		select {
		case <-admitter.entered:
		case <-time.After(5 * time.Second):
			t.Fatalf("only %d of %d admissions started", i, nodes)
		}
	}

	shutdownDone := make(chan struct{})
	go func() {
		_ = ln.Close()
		<-served
		srv.Shutdown()
		// The next shutdown phase: the store closes once the leg is joined.
		admitter.storeShut.Store(true)
		close(shutdownDone)
	}()
	select {
	case <-shutdownDone:
		t.Fatal("Shutdown returned while admissions were still reading the store")
	case <-time.After(100 * time.Millisecond):
	}
	close(admitter.release)
	select {
	case <-shutdownDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown never returned after the admissions finished")
	}
	clients.Wait()
	if got := admitter.afterClose.Load(); got != 0 {
		t.Fatalf("%d admissions read the store after it closed", got)
	}
}

func mtlsConfig(mainCert tls.Certificate) *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{mainCert},
		ClientAuth:   tls.RequireAnyClientCert,
		MinVersion:   tls.VersionTLS12,
	}
}
