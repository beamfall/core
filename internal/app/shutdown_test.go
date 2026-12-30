package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beamfall/core/internal/auth"
	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/playback"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/streamtoken"
)

func TestShutdownSequenceStopsClaimsBeforeCancelJoinCheckpointAndStoreClose(t *testing.T) {
	// Not parallel: its shutdown bounds run on the wall clock.
	var phases []string
	record := func(phase string) func() {
		return func() { phases = append(phases, phase) }
	}
	recordErr := func(phase string) func() error {
		return func() error {
			phases = append(phases, phase)
			return nil
		}
	}
	claimsDrained := make(chan struct{})
	close(claimsDrained)

	sequence := shutdownSequence{
		stopClaims:      record("stop-claims"),
		claimsDrained:   claimsDrained,
		gracePeriod:     time.Second,
		after:           time.After,
		cancelJobs:      record("cancel-jobs"),
		joinWorkers:     record("join-workers"),
		joinBound:       time.Second,
		joinAfter:       time.After,
		checkpoint:      recordErr("checkpoint-state"),
		checkpointBound: time.Second,
		checkpointAfter: time.After,
		closeStore:      recordErr("close-store"),
	}
	if err := sequence.run(); err != nil {
		t.Fatalf("run: %v", err)
	}

	want := []string{"stop-claims", "cancel-jobs", "join-workers", "checkpoint-state", "close-store"}
	if !reflect.DeepEqual(phases, want) {
		t.Fatalf("shutdown phases = %v, want %v", phases, want)
	}
}

func TestRunShutdownCancelsBlockingJobAtDrainBound(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	beamfall := newShutdownTestApp(t)
	bound := make(chan time.Time, 1)
	armed := make(chan time.Duration, 1)
	const gracePeriod = 123 * time.Millisecond
	beamfall.drainGrace = gracePeriod
	beamfall.drainAfter = func(got time.Duration) <-chan time.Time {
		armed <- got
		return bound
	}

	const kind store.JobKind = "shutdown-blocking-test"
	handlerStarted := make(chan struct{})
	handlerCanceled := make(chan struct{})
	beamfall.jobs.Register(kind, func(ctx context.Context, _ store.Job) (jobs.Result, error) {
		close(handlerStarted)
		<-ctx.Done()
		close(handlerCanceled)
		return jobs.Result{}, ctx.Err()
	})
	enqueueShutdownTestJob(t, beamfall, kind)

	cancel, runDone := startShutdownTestApp(t, beamfall)
	waitForShutdownSignal(t, handlerStarted, "job handler did not start")
	cancel()

	if got := waitForShutdownDuration(t, armed); got != gracePeriod {
		t.Fatalf("grace period = %v, want %v", got, gracePeriod)
	}
	select {
	case <-handlerCanceled:
		t.Fatal("job handler canceled before the graceful-drain bound")
	default:
	}
	bound <- time.Now()
	waitForShutdownSignal(t, handlerCanceled, "job handler did not receive cancellation at the bound")
	waitForShutdownRun(t, runDone)
	assertShutdownStoreClosed(t, beamfall)
}

func TestRunShutdownLetsFastJobDrainWithoutCancellation(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	beamfall := newShutdownTestApp(t)
	bound := make(chan time.Time)
	armed := make(chan time.Duration, 1)
	beamfall.drainAfter = func(got time.Duration) <-chan time.Time {
		armed <- got
		return bound
	}

	const kind store.JobKind = "shutdown-fast-test"
	handlerStarted := make(chan struct{})
	releaseHandler := make(chan struct{})
	handlerCompleted := make(chan struct{})
	beamfall.jobs.Register(kind, func(ctx context.Context, _ store.Job) (jobs.Result, error) {
		close(handlerStarted)
		select {
		case <-releaseHandler:
			close(handlerCompleted)
			return jobs.Result{}, nil
		case <-ctx.Done():
			return jobs.Result{}, ctx.Err()
		}
	})
	enqueueShutdownTestJob(t, beamfall, kind)

	cancel, runDone := startShutdownTestApp(t, beamfall)
	waitForShutdownSignal(t, handlerStarted, "job handler did not start")
	cancel()
	if got := waitForShutdownDuration(t, armed); got != defaultJobDrainGracePeriod {
		t.Fatalf("grace period = %v, want %v", got, defaultJobDrainGracePeriod)
	}
	close(releaseHandler)
	waitForShutdownSignal(t, handlerCompleted, "fast job did not drain")
	waitForShutdownRun(t, runDone)
	assertShutdownStoreClosed(t, beamfall)
}

func TestRunShutdownRepeatedlyJoinsWorkers(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	for range 3 {
		beamfall := newShutdownTestApp(t)
		cancel, runDone := startShutdownTestApp(t, beamfall)
		cancel()
		waitForShutdownRun(t, runDone)
		assertShutdownStoreClosed(t, beamfall)
	}
}

// A controlled worker blocks after cancellation: the sequence must stay blocked
// until the worker exits, and checkpoint and store close may run only after that
// exit. Removing the join lets the sequence finish while the worker still runs
// (LCRES-11 / CORE-0714).
func TestShutdownSequenceBlocksOnControlledWorkerExitRepeatedly(t *testing.T) {
	for range 3 {
		var mu sync.Mutex
		var phases []string
		record := func(phase string) func() error {
			return func() error {
				mu.Lock()
				defer mu.Unlock()
				phases = append(phases, phase)
				return nil
			}
		}
		claimsDrained := make(chan struct{})
		close(claimsDrained)
		canceled := make(chan struct{})
		workerExit := make(chan struct{})
		var workers sync.WaitGroup
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-canceled
			<-workerExit
			_ = record("worker-exit")()
		}()
		sequence := shutdownSequence{
			stopClaims:      func() {},
			claimsDrained:   claimsDrained,
			gracePeriod:     time.Second,
			after:           time.After,
			cancelJobs:      func() { close(canceled) },
			joinWorkers:     workers.Wait,
			joinBound:       time.Minute,
			joinAfter:       time.After,
			checkpoint:      record("checkpoint-state"),
			checkpointBound: time.Second,
			checkpointAfter: time.After,
			closeStore:      record("close-store"),
		}
		done := make(chan error, 1)
		go func() { done <- sequence.run() }()
		select {
		case <-done:
			t.Fatal("shutdown finished while the controlled worker was still running")
		case <-time.After(50 * time.Millisecond):
		}
		mu.Lock()
		early := append([]string(nil), phases...)
		mu.Unlock()
		if len(early) != 0 {
			t.Fatalf("phases before worker exit = %v, want none", early)
		}
		close(workerExit)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("shutdown: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("shutdown did not finish after the worker exited")
		}
		want := []string{"worker-exit", "checkpoint-state", "close-store"}
		mu.Lock()
		defer mu.Unlock()
		if !reflect.DeepEqual(phases, want) {
			t.Fatalf("phases = %v, want %v", phases, want)
		}
	}
}

func TestRunShutdownWithIdleEventStreamExitsPromptly(t *testing.T) {
	cfg := migratedTestConfig(t)
	cfg.Addr = "127.0.0.1:0"
	cfg.Discovery.Enabled = false
	cfg.SeedDevelopmentData = true
	beamfall, err := New(context.Background(), cfg, discardLogger(), nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- beamfall.Run(ctx) }()
	addrCtx, stopWaiting := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopWaiting()
	addr := beamfall.Addr(addrCtx)
	if addr == "" {
		cancel()
		t.Fatal("server did not bind a listener")
	}

	req, err := http.NewRequest(http.MethodGet, "http://"+addr+"/api/events", nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	req.Header.Set("X-Beamfall-Session", "session-default")
	req.Header.Set("X-Beamfall-Device", "device-tv")
	req.Header.Set("X-Beamfall-Device-Secret", "dev-tv-secret")
	client := &http.Client{}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("GET /api/events: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		cancel()
		t.Fatalf("GET /api/events status = %d, want 200", resp.StatusCode)
	}

	started := time.Now()
	cancel()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatalf("Run did not exit promptly with an idle SSE stream (still blocked after %v)", time.Since(started))
	}
	if elapsed := time.Since(started); elapsed >= 3*time.Second {
		t.Fatalf("Run shutdown took %v with an idle SSE stream, want < 3s", elapsed)
	}
	assertShutdownStoreClosed(t, beamfall)
}

func TestDrainHTTPServerClosesIdleEventStreamWhileDrainingInFlightRequest(t *testing.T) {
	cfg := migratedTestConfig(t)
	cfg.Addr = "127.0.0.1:0"
	cfg.Discovery.Enabled = false
	cfg.SeedDevelopmentData = true
	beamfall, err := New(context.Background(), cfg, discardLogger(), nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = beamfall.Close() })

	inFlightStarted := make(chan struct{})
	releaseInFlight := make(chan struct{})
	inFlightCompleted := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-releaseInFlight:
		default:
			close(releaseInFlight)
		}
	})

	appHandler := beamfall.Handler()
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/slow-inflight" {
				close(inFlightStarted)
				<-releaseInFlight
				w.WriteHeader(http.StatusNoContent)
				close(inFlightCompleted)
				return
			}
			appHandler.ServeHTTP(w, r)
		}),
	}
	server.RegisterOnShutdown(beamfall.server.CloseEventStreams)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	serveErr := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()

	client := &http.Client{}
	defer client.CloseIdleConnections()

	sseReq, err := http.NewRequest(http.MethodGet, "http://"+listener.Addr().String()+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Header.Set("X-Beamfall-Session", "session-default")
	sseReq.Header.Set("X-Beamfall-Device", "device-tv")
	sseReq.Header.Set("X-Beamfall-Device-Secret", "dev-tv-secret")
	sseResp, err := client.Do(sseReq)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/events status = %d, want 200", sseResp.StatusCode)
	}

	slowErr := make(chan error, 1)
	slowStatus := make(chan int, 1)
	go func() {
		resp, err := client.Get("http://" + listener.Addr().String() + "/slow-inflight") //nolint:noctx // test controls handler completion via releaseInFlight
		if err != nil {
			slowErr <- err
			return
		}
		_ = resp.Body.Close()
		slowStatus <- resp.StatusCode
		slowErr <- nil
	}()
	waitForShutdownSignal(t, inFlightStarted, "in-flight request did not reach the handler")

	type drainResult struct {
		forced bool
		err    error
	}
	drained := make(chan drainResult, 1)
	go func() {
		forced, err := drainHTTPServer(server, serveErr, 5*time.Second)
		drained <- drainResult{forced: forced, err: err}
	}()

	// Shutdown must not wait out the 5s bound for the idle SSE stream, yet it
	// must still wait for the real in-flight request rather than cutting it off.
	assertShutdownBodyEnded(t, sseResp.Body)
	select {
	case res := <-drained:
		t.Fatalf("drainHTTPServer returned (%+v) before the real in-flight request finished", res)
	case <-time.After(50 * time.Millisecond):
	}

	close(releaseInFlight)
	waitForShutdownSignal(t, inFlightCompleted, "in-flight request did not finish during graceful drain")
	if err := <-slowErr; err != nil {
		t.Fatalf("in-flight request failed during graceful drain: %v", err)
	}
	if code := <-slowStatus; code != http.StatusNoContent {
		t.Fatalf("in-flight status = %d, want 204", code)
	}

	select {
	case res := <-drained:
		if res.err != nil {
			t.Fatalf("drainHTTPServer: %v", res.err)
		}
		if res.forced {
			t.Fatal("drainHTTPServer forced a close even though the SSE stream exited and the in-flight request finished")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("drainHTTPServer did not return promptly after in-flight request completed")
	}
	assertShutdownPortReleased(t, listener.Addr().String())
}

// A worker that never returns must cost a bounded delay, not the whole
// shutdown: the durable checkpoint and the store close are what an operator
// loses when the join stalls, so both still run past the bound.
func TestShutdownSequenceCheckpointsAndClosesStorePastTheWorkerJoinBound(t *testing.T) {
	var phases []string
	recordErr := func(phase string) func() error {
		return func() error {
			phases = append(phases, phase)
			return nil
		}
	}
	claimsDrained := make(chan struct{})
	close(claimsDrained)
	releaseWorker := make(chan struct{})
	t.Cleanup(func() { close(releaseWorker) })
	joinBound := make(chan time.Time, 1)

	sequence := shutdownSequence{
		stopClaims:    func() {},
		claimsDrained: claimsDrained,
		gracePeriod:   time.Second,
		after:         time.After,
		cancelJobs:    func() {},
		joinWorkers:   func() { <-releaseWorker },
		joinBound:     42 * time.Second,
		joinAfter: func(got time.Duration) <-chan time.Time {
			if got != 42*time.Second {
				t.Errorf("join bound = %v, want %v", got, 42*time.Second)
			}
			return joinBound
		},
		checkpoint:      recordErr("checkpoint-state"),
		checkpointBound: time.Second,
		checkpointAfter: time.After,
		closeStore:      recordErr("close-store"),
	}

	done := make(chan error, 1)
	go func() { done <- sequence.run() }()
	select {
	case <-done:
		t.Fatal("shutdown abandoned the worker join before the bound elapsed")
	case <-time.After(50 * time.Millisecond):
	}
	joinBound <- time.Now()

	select {
	case err := <-done:
		if !errors.Is(err, errWorkerJoinTimedOut) {
			t.Fatalf("run past the join bound = %v, want %v", err, errWorkerJoinTimedOut)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not return after the worker join bound elapsed")
	}
	want := []string{"checkpoint-state", "close-store"}
	if !reflect.DeepEqual(phases, want) {
		t.Fatalf("phases past the join bound = %v, want %v", phases, want)
	}
}

// Faults compound at shutdown: a stalled worker, a failed checkpoint and a
// failed store close must each survive in the joined result, and the store must
// still close after the checkpoint fails.
func TestShutdownSequencePreservesJoinCheckpointAndCloseFaultsTogether(t *testing.T) {
	// Not parallel: its shutdown bounds run on the wall clock.
	checkpointFault := errors.New("checkpoint fault")
	closeFault := errors.New("close-store fault")
	var phases []string
	failWith := func(phase string, err error) func() error {
		return func() error {
			phases = append(phases, phase)
			return err
		}
	}
	claimsDrained := make(chan struct{})
	close(claimsDrained)
	releaseWorker := make(chan struct{})
	t.Cleanup(func() { close(releaseWorker) })
	joinBound := make(chan time.Time, 1)
	joinBound <- time.Now()

	sequence := shutdownSequence{
		stopClaims:      func() {},
		claimsDrained:   claimsDrained,
		gracePeriod:     time.Second,
		after:           time.After,
		cancelJobs:      func() {},
		joinWorkers:     func() { <-releaseWorker },
		joinBound:       time.Second,
		joinAfter:       func(time.Duration) <-chan time.Time { return joinBound },
		checkpoint:      failWith("checkpoint-state", checkpointFault),
		checkpointBound: time.Second,
		checkpointAfter: time.After,
		closeStore:      failWith("close-store", closeFault),
	}

	err := sequence.run()
	for _, want := range []error{errWorkerJoinTimedOut, checkpointFault, closeFault} {
		if !errors.Is(err, want) {
			t.Errorf("run with compounded faults = %v, missing %v", err, want)
		}
	}
	want := []string{"checkpoint-state", "close-store"}
	if !reflect.DeepEqual(phases, want) {
		t.Fatalf("phases with compounded faults = %v, want %v", phases, want)
	}
}

// A media byte route streams without a write deadline, so a live connection can
// outlast any graceful window. drainHTTPServer must close it outright at the
// bound rather than leave the connection and its handler goroutine alive.
func TestDrainHTTPServerClosesLiveConnectionsAtTheBound(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	requestArrived := make(chan struct{})
	releaseHandler := make(chan struct{})
	t.Cleanup(func() { close(releaseHandler) })
	server := &http.Server{
		ReadHeaderTimeout: 5 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			close(requestArrived)
			<-releaseHandler
		}),
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	serveErr := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()

	response, err := http.Get("http://" + listener.Addr().String() + "/stream") //nolint:noctx // the handler is released by the test, not by a deadline
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	waitForShutdownSignal(t, requestArrived, "streaming request did not reach the handler")

	forced, drainErr := drainHTTPServer(server, serveErr, 100*time.Millisecond)
	if drainErr != nil {
		t.Fatalf("drainHTTPServer: %v", drainErr)
	}
	if !forced {
		t.Fatal("drainHTTPServer reported a graceful drain while a connection was still streaming")
	}
	assertShutdownBodyEnded(t, response.Body)
	assertShutdownPortReleased(t, listener.Addr().String())
}

// assertShutdownBodyEnded proves the connection behind an in-flight response was
// closed by the server: the read ends rather than blocking on a handler that is
// still holding it. It is bounded, because the defect it guards leaves the read
// blocked forever.
func assertShutdownBodyEnded(t *testing.T, body io.Reader) {
	t.Helper()
	read := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(body)
		read <- err
	}()
	select {
	case <-read:
	case <-time.After(5 * time.Second):
		t.Fatal("connection outlived the drain bound instead of being closed")
	}
}

func TestDrainHTTPServerJoinsServeGoroutineOnTheGracefulPath(t *testing.T) {
	// Not parallel: its shutdown bounds run on the wall clock.
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.NewServeMux()}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	serveErr := make(chan error, 1)
	go func() {
		err := server.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()

	forced, drainErr := drainHTTPServer(server, serveErr, 5*time.Second)
	if drainErr != nil {
		t.Fatalf("drainHTTPServer: %v", drainErr)
	}
	if forced {
		t.Fatal("drainHTTPServer forced a close on an idle server")
	}
	if len(serveErr) != 0 {
		t.Fatal("drainHTTPServer left the Serve result unconsumed")
	}
	assertShutdownPortReleased(t, listener.Addr().String())
}

// Run owns single-ownership resources — the bound listener, the address latch,
// and the store's close. A second Run once panicked on the latch; it must be
// refused instead, both while the first is live and after it returned.
func TestRunRefusesASecondStart(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	beamfall := newShutdownTestApp(t)
	cancel, runDone := startShutdownTestApp(t, beamfall)
	if err := beamfall.Run(context.Background()); !errors.Is(err, errAlreadyRun) {
		t.Fatalf("Run while running = %v, want %v", err, errAlreadyRun)
	}
	cancel()
	waitForShutdownRun(t, runDone)
	if err := beamfall.Run(context.Background()); !errors.Is(err, errAlreadyRun) {
		t.Fatalf("Run after shutdown = %v, want %v", err, errAlreadyRun)
	}
}

func TestRunRecordsMigrationBootOnlyAfterListenerBinds(t *testing.T) {
	cfg := testConfig(t)
	cfg.Addr = "127.0.0.1:0"
	cfg.Discovery.Enabled = false
	ctx := t.Context()
	soakPath := filepath.Join(cfg.DataDir, ".pre-migration", ".soak.json")
	failed, err := New(ctx, cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	listenFailure := errors.New("injected listener bind failure")
	originalListen := listenTCP
	listenTCP = func(_, _ string) (net.Listener, error) { return nil, listenFailure }
	t.Cleanup(func() { listenTCP = originalListen })
	runErr := failed.Run(ctx)
	listenTCP = originalListen
	if !errors.Is(runErr, listenFailure) {
		t.Fatalf("failed startup returned %v", runErr)
	}
	if _, err := os.Stat(soakPath); !os.IsNotExist(err) {
		t.Fatalf("failed listener bind created soak state: %v", err)
	}

	ready, err := New(ctx, cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- ready.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("server run returned %v", err)
		}
	})
	addrCtx, stopWaiting := context.WithTimeout(ctx, 5*time.Second)
	defer stopWaiting()
	if ready.Addr(addrCtx) == "" {
		t.Fatal("server did not bind")
	}
	raw, err := os.ReadFile(soakPath) // #nosec G304 -- fixed path in the test's private data directory
	if err != nil {
		t.Fatal(err)
	}
	var state struct{ SuccessfulBoots int }
	if err := json.Unmarshal(raw, &state); err != nil || state.SuccessfulBoots != 1 {
		t.Fatalf("successful boot retention state = %s, err=%v", raw, err)
	}
}

// Close after Run is the in-process harness pattern; it must stay quiet rather
// than re-report a resource it no longer owns.
func TestCloseAfterRunStaysQuiet(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	beamfall := newShutdownTestApp(t)
	cancel, runDone := startShutdownTestApp(t, beamfall)
	cancel()
	waitForShutdownRun(t, runDone)
	if err := beamfall.Close(); err != nil {
		t.Fatalf("Close after Run: %v", err)
	}
}

func TestRunReportsScratchCleanupError(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	if os.Geteuid() == 0 {
		t.Skip("the fixture needs directory permissions to prevent unlink")
	}
	beamfall, _, playlist := newShutdownHLSTestApp(t)
	dir := filepath.Dir(playlist)
	if err := os.Chmod(dir, 0o500); err != nil { //nolint:gosec // Keep the fixture directory traversable by its owner.
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // Restore the fixture's owner-only directory permissions.
			t.Error(err)
		}
	})

	cancel, runDone := startShutdownTestApp(t, beamfall)
	cancel()
	select {
	case err := <-runDone:
		if !errors.Is(err, os.ErrPermission) {
			t.Fatalf("Run returned %v, want scratch removal permission error", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after scratch cleanup failed")
	}
	if err := beamfall.Close(); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("Close returned %v, want the same scratch cleanup failure", err)
	}
}

func TestRunClosesBlockedHLSResponseOnListenerFailure(t *testing.T) {
	beamfall, path, playlist := newShutdownHLSTestApp(t)
	// Keep the handler inside ServeContent when the connection stops accepting
	// bytes. A small playlist could fit in net/http's buffers and release early.
	body := "#EXTM3U\n" + strings.Repeat("# playlist comment\n", 4096)
	if err := os.WriteFile(playlist, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	serverConn, clientConn := net.Pipe()
	conn := &observedWriteConn{Conn: serverConn, writing: make(chan string, 1)}
	listener := newFailingListener()
	listener.firstConn = conn
	oldListenTCP := listenTCP
	listenTCP = func(_, _ string) (net.Listener, error) { return listener, nil }
	defer func() { listenTCP = oldListenTCP }()

	finished := make(chan struct{})
	var runErr error
	go func() {
		defer close(finished)
		runErr = beamfall.Run(t.Context())
	}()
	defer func() {
		_ = clientConn.Close()
		_ = serverConn.Close()
		listener.failNow()
		waitForShutdownSignal(t, finished, "Run did not retire after closing the test connection")
	}()
	if err := clientConn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(clientConn, "GET %s HTTP/1.1\r\nHost: localhost\r\n\r\n", path); err != nil {
		t.Fatal(err)
	}
	select {
	case status := <-conn.writing:
		if status != "HTTP/1.1 200 OK" {
			t.Fatalf("blocked response status = %q, want successful HLS", status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("HLS response did not reach its blocked write")
	}
	listener.failNow()
	waitForShutdownSignal(t, finished, "Run did not finish while the HLS client was stalled")
	if !errors.Is(runErr, errTestListenerFailed) {
		t.Fatalf("Run returned %v, want %v", runErr, errTestListenerFailed)
	}
	if _, err := os.Stat(playlist); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("HLS scratch artifact survives Run: %v", err)
	}
	root := filepath.Dir(filepath.Dir(playlist))
	next, err := playback.NewSessionsInDir(nil, root, nil)
	if err != nil {
		t.Fatalf("reopen scratch after Run: %v", err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}

type observedWriteConn struct {
	net.Conn
	once    sync.Once
	writing chan string
}

func (c *observedWriteConn) Write(p []byte) (int, error) {
	c.once.Do(func() {
		status, _, _ := strings.Cut(string(p), "\r\n")
		c.writing <- status
	})
	return c.Conn.Write(p)
}

func newShutdownHLSTestApp(t *testing.T) (*App, string, string) {
	t.Helper()
	cfg := migratedTestConfig(t)
	cfg.Addr = "127.0.0.1:0"
	cfg.Discovery.Enabled = false
	cfg.SeedDevelopmentData = true
	ctx := t.Context()
	beamfall, err := New(ctx, cfg, discardLogger(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = beamfall.Close() })
	const mediaID store.MediaID = "media-alpha"
	src := filepath.Join(t.TempDir(), "source.bin")
	if err := os.WriteFile(src, []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := beamfall.store.SetPrimaryMediaFile(ctx, mediaID, src); err != nil {
		t.Fatal(err)
	}
	scope, err := auth.NewService(beamfall.store).Scope(ctx, "session-default")
	if err != nil {
		t.Fatal(err)
	}
	token, err := streamtoken.NewService(cfg.StreamTokenKey, time.Now).Issue(ctx, streamtoken.Grant{
		Target:    streamtoken.TargetMediaHLS,
		MediaID:   mediaID,
		DeviceID:  scope.DeviceID,
		SessionID: scope.SessionID,
		ProfileID: scope.ProfileID,
		ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/media/hls/" + token + "/master.m3u8"
	rec := httptest.NewRecorder()
	beamfall.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("fixture HLS status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	playlists, err := filepath.Glob(filepath.Join(cfg.DataDir, "transcode", "session-*", "master.m3u8"))
	if err != nil || len(playlists) != 1 {
		t.Fatalf("fixture HLS playlists = %v, %v, want one live playlist", playlists, err)
	}
	return beamfall, path, playlists[0]
}

func assertShutdownPortReleased(t *testing.T, addr string) {
	t.Helper()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatalf("port %s still bound after shutdown: %v", addr, err)
	}
	_ = listener.Close()
}

func newShutdownTestApp(t *testing.T) *App {
	t.Helper()
	cfg := migratedTestConfig(t)
	cfg.Addr = "127.0.0.1:0"
	cfg.Discovery.Enabled = false
	beamfall, err := New(context.Background(), cfg, discardLogger(), nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return beamfall
}

func enqueueShutdownTestJob(t *testing.T, beamfall *App, kind store.JobKind) {
	t.Helper()
	now := time.Now().UTC()
	if _, err := beamfall.store.EnqueueJob(context.Background(), store.Job{
		Kind:      kind,
		Class:     store.JobClassBackground,
		Priority:  100,
		CreatedAt: now,
		RunAfter:  now,
	}); err != nil {
		t.Fatalf("EnqueueJob: %v", err)
	}
}

func startShutdownTestApp(t *testing.T, beamfall *App) (context.CancelFunc, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() { runDone <- beamfall.Run(ctx) }()
	addrCtx, stopWaiting := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopWaiting()
	if addr := beamfall.Addr(addrCtx); addr == "" {
		cancel()
		t.Fatal("server did not bind a listener")
	}
	return cancel, runDone
}

func waitForShutdownDuration(t *testing.T, signal <-chan time.Duration) time.Duration {
	t.Helper()
	select {
	case duration := <-signal:
		return duration
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not arm the graceful-drain bound")
		return 0
	}
}

func waitForShutdownSignal(t *testing.T, signal <-chan struct{}, message string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal(message)
	}
}

func waitForShutdownRun(t *testing.T, runDone <-chan error) {
	t.Helper()
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after shutdown")
	}
}

func assertShutdownStoreClosed(t *testing.T, beamfall *App) {
	t.Helper()
	_, err := beamfall.store.EnqueueJob(context.Background(), store.Job{Kind: "closed-store-probe"})
	if !errors.Is(err, store.ErrClosed) {
		t.Fatalf("EnqueueJob after Run = %v, want %v", err, store.ErrClosed)
	}
}

// A listener bind failure must release Addr waiters at once with "", not leave
// them blocked until their own deadline (CORE-0730).
func TestAddrReturnsEmptyPromptlyAfterListenFailure(t *testing.T) {
	cfg := migratedTestConfig(t)
	cfg.Addr = "127.0.0.1:0"
	cfg.Discovery.Enabled = false
	ctx := t.Context()
	failed, err := New(ctx, cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	listenFailure := errors.New("injected listener bind failure")
	originalListen := listenTCP
	listenTCP = func(_, _ string) (net.Listener, error) { return nil, listenFailure }
	t.Cleanup(func() { listenTCP = originalListen })
	if runErr := failed.Run(ctx); !errors.Is(runErr, listenFailure) {
		t.Fatalf("failed startup returned %v", runErr)
	}
	addrCtx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	start := time.Now()
	if addr := failed.Addr(addrCtx); addr != "" {
		t.Fatalf("Addr after listen failure = %q, want empty", addr)
	}
	if waited := time.Since(start); waited > 5*time.Second {
		t.Fatalf("Addr after listen failure blocked %v, want an immediate return", waited)
	}
}

// CORE-0559: a checkpoint that never returns must not hang Close; the store
// still closes and the timeout is reported.
func TestCloseBoundedReturnsWithinBoundWhenCheckpointHangs(t *testing.T) {
	// Not parallel: it has a wall-clock limit that a loaded machine can miss.
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	storeClosed := false
	result := make(chan error, 1)
	go func() {
		result <- closeBounded(
			func() error { <-release; return nil },
			func() error { storeClosed = true; return nil },
			20*time.Millisecond,
		)
	}()
	select {
	case err := <-result:
		if !errors.Is(err, errCheckpointTimedOut) {
			t.Fatalf("closeBounded error = %v, want errCheckpointTimedOut", err)
		}
		if !storeClosed {
			t.Fatal("store was not closed after the checkpoint timed out")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("closeBounded hung on a checkpoint that never returns")
	}
}

// A worker that outlived the join can still hold the lock the checkpoint needs
// (hls.Close waits on Sessions.mu). The checkpoint must give up at its bound
// and the store must still close (CORE-0730).
func TestShutdownSequenceClosesStoreWhenCheckpointNeverReturns(t *testing.T) {
	claimsDrained := make(chan struct{})
	close(claimsDrained)
	wedged := make(chan struct{})
	t.Cleanup(func() { close(wedged) })
	checkpointBoundHit := make(chan time.Time, 1)
	storeClosed := make(chan struct{})

	sequence := shutdownSequence{
		stopClaims:    func() {},
		claimsDrained: claimsDrained,
		gracePeriod:   time.Second,
		after:         time.After,
		cancelJobs:    func() {},
		joinWorkers:   func() {},
		joinBound:     time.Second,
		joinAfter:     time.After,
		checkpoint: func() error {
			<-wedged
			return nil
		},
		checkpointBound: 7 * time.Second,
		checkpointAfter: func(got time.Duration) <-chan time.Time {
			if got != 7*time.Second {
				t.Errorf("checkpoint bound = %v, want %v", got, 7*time.Second)
			}
			return checkpointBoundHit
		},
		closeStore: func() error {
			close(storeClosed)
			return nil
		},
	}

	done := make(chan error, 1)
	go func() { done <- sequence.run() }()
	select {
	case <-done:
		t.Fatal("shutdown abandoned the checkpoint before its bound elapsed")
	case <-time.After(50 * time.Millisecond):
	}
	checkpointBoundHit <- time.Now()

	select {
	case err := <-done:
		if !errors.Is(err, errCheckpointTimedOut) {
			t.Fatalf("run past the checkpoint bound = %v, want %v", err, errCheckpointTimedOut)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown hung on a checkpoint that never returns")
	}
	select {
	case <-storeClosed:
	default:
		t.Fatal("store was not closed after the checkpoint bound elapsed")
	}
}
