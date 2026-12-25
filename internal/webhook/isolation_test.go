package webhook

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
)

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for: %s", timeout, desc)
}

func startEmitter(t *testing.T, em *Emitter) (context.CancelFunc, <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		em.Run(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		em.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("emitter Run did not exit cleanly within 5s")
		}
	})
	return cancel, done
}

func TestDeadEndpointDoesNotDelayHealthyEndpoint(t *testing.T) {
	deadEntered := make(chan struct{}, 1)
	releaseDead := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseDead) }) }
	var deadMu sync.Mutex
	var deadAttempts []string

	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		id := r.Header.Get(EventIDHeader)
		deadMu.Lock()
		deadAttempts = append(deadAttempts, id)
		deadMu.Unlock()
		select {
		case deadEntered <- struct{}{}:
		default:
		}
		select {
		case <-releaseDead:
		case <-r.Context().Done():
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	// Register Close before release/startEmitter cleanups (t.Cleanup runs LIFO),
	// so the emitter stops and the handler unblocks before Close waits.
	t.Cleanup(deadSrv.Close)
	t.Cleanup(release)

	var healthyMu sync.Mutex
	var healthyIDs []string
	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		healthyMu.Lock()
		healthyIDs = append(healthyIDs, r.Header.Get(EventIDHeader))
		healthyMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(healthySrv.Close)

	dl, err := OpenDeadLetter(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	events := &fixedEvents{events: []store.OutboxEvent{
		mediaEvent(1, store.MediaEventCreated),
		mediaEvent(2, store.MediaEventCreated),
		mediaEvent(3, store.MediaEventCreated),
	}}
	em := newEmitter(t, Config{
		Endpoints: []Endpoint{
			{ID: "dead", URL: deadSrv.URL, Secret: []byte("s1")},
			{ID: "healthy", URL: healthySrv.URL, Secret: []byte("s2")},
		},
		MaxAttempts:  2,
		PollInterval: 5 * time.Millisecond,
	}, events, http.DefaultClient, dl)

	_, done := startEmitter(t, em)

	select {
	case <-deadEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("dead endpoint never received attempt 1")
	}

	// Healthy endpoint must deliver all events in order while dead is still blocked on event 1.
	waitUntil(t, 5*time.Second, "healthy receives events 1, 2, 3", func() bool {
		healthyMu.Lock()
		defer healthyMu.Unlock()
		return len(healthyIDs) == 3
	})
	healthyMu.Lock()
	gotHealthy := append([]string(nil), healthyIDs...)
	healthyMu.Unlock()
	if !slices.Equal(gotHealthy, []string{"1", "2", "3"}) {
		t.Fatalf("healthy order = %v, want [1 2 3]", gotHealthy)
	}
	waitUntil(t, 2*time.Second, "healthy cursor advances to 3", func() bool {
		return dl.EndpointCursor("healthy") == 3
	})
	if got := dl.EndpointCursor("dead"); got != 0 {
		t.Fatalf("dead cursor = %d while blocked on event 1, want 0", got)
	}
	if got := dl.Cursor(); got != 0 {
		t.Fatalf("global cursor = %d while dead is blocked on event 1, want 0", got)
	}

	// Release dead: it must retry and dead-letter events 1, 2, 3 in strict FIFO order.
	release()
	waitUntil(t, 5*time.Second, "dead endpoint dead-letters all 3 events", func() bool {
		return len(dl.Entries()) == 3
	})
	waitUntil(t, 2*time.Second, "dead and global cursors advance to 3", func() bool {
		return dl.EndpointCursor("dead") == 3 && dl.Cursor() == 3
	})
	deadMu.Lock()
	gotDeadAttempts := append([]string(nil), deadAttempts...)
	deadMu.Unlock()
	if !slices.Equal(gotDeadAttempts, []string{"1", "1", "2", "2", "3", "3"}) {
		t.Fatalf("dead attempts order = %v, want [1 1 2 2 3 3]", gotDeadAttempts)
	}

	em.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit after Close")
	}
}

type syncFakeCatalog struct {
	mu          sync.Mutex
	sessions    []store.ActiveSession
	media       map[store.MediaID]store.Media
	primeOnce   sync.Once
	primed      chan struct{}
	sessionHook func()
}

func (c *syncFakeCatalog) Media(_ context.Context, id store.MediaID, _ store.LibraryFilter) (store.Media, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m, ok := c.media[id]
	if !ok {
		return store.Media{}, store.ValidationError("media not found")
	}
	return m, nil
}

func (c *syncFakeCatalog) ActiveSessions(context.Context, time.Time, store.LibraryFilter) ([]store.ActiveSession, error) {
	c.mu.Lock()
	rows := append([]store.ActiveSession(nil), c.sessions...)
	c.mu.Unlock()
	c.primeOnce.Do(func() {
		if c.primed != nil {
			close(c.primed)
		}
	})
	if c.sessionHook != nil {
		c.sessionHook()
	}
	return rows, nil
}

func (c *syncFakeCatalog) Profile(context.Context, store.ProfileID) (store.Profile, error) {
	return store.Profile{}, errors.New("not found")
}

func (c *syncFakeCatalog) Device(context.Context, store.DeviceID) (store.Device, error) {
	return store.Device{}, errors.New("not found")
}

func (c *syncFakeCatalog) ActivityEntriesAfter(context.Context, int64, []string, int) ([]store.ActivityEntry, error) {
	return nil, nil
}

func (c *syncFakeCatalog) LatestActivityID(context.Context) (int64, error) { return 0, nil }
func (c *syncFakeCatalog) LatestEventSeq(context.Context) (int64, error)   { return 0, nil }

type blockingByEndpointDoer struct {
	mu           sync.Mutex
	deadBlocked  bool
	deadEntered  chan struct{}
	releaseDead  chan struct{}
	deadKinds    []string
	healthyKinds []string
	healthyIDs   []string
}

func (d *blockingByEndpointDoer) Do(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	kind := ""
	if strings.Contains(string(body), KindPlaybackStarted) {
		kind = KindPlaybackStarted
	} else if strings.Contains(string(body), KindPlaybackStopped) {
		kind = KindPlaybackStopped
	} else if strings.Contains(string(body), KindProfileSwitched) {
		kind = KindProfileSwitched
	}
	id := req.Header.Get(EventIDHeader)

	if strings.Contains(req.URL.Host, "dead.example") {
		d.mu.Lock()
		d.deadKinds = append(d.deadKinds, kind)
		shouldBlock := !d.deadBlocked
		if shouldBlock {
			d.deadBlocked = true
		}
		d.mu.Unlock()
		if shouldBlock {
			select {
			case d.deadEntered <- struct{}{}:
			default:
			}
			select {
			case <-d.releaseDead:
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(""))}, nil
	}

	d.mu.Lock()
	d.healthyKinds = append(d.healthyKinds, kind)
	d.healthyIDs = append(d.healthyIDs, id)
	d.mu.Unlock()
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func TestDeadEndpointDoesNotBlockPlaybackSnapshotLoop(t *testing.T) {
	doer := &blockingByEndpointDoer{
		deadEntered: make(chan struct{}, 1),
		releaseDead: make(chan struct{}),
	}
	catalog := &syncFakeCatalog{
		primed: make(chan struct{}),
		media:  map[store.MediaID]store.Media{"m1": {ID: "m1", Title: "Clip"}},
	}
	dl, err := OpenDeadLetter(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	em := newEmitter(t, Config{
		Endpoints: []Endpoint{
			{ID: "dead", URL: "https://dead.example/hook", Secret: []byte("s1"), EventKinds: []string{KindPlaybackStarted, KindPlaybackStopped}},
			{ID: "healthy", URL: "https://healthy.example/hook", Secret: []byte("s2"), EventKinds: []string{KindPlaybackStarted, KindPlaybackStopped}},
		},
		MaxAttempts:  1,
		PollInterval: 5 * time.Millisecond,
	}, &fixedEvents{}, doer, dl)
	em.EnableDerivation(DeriveOptions{Catalog: catalog})

	_, done := startEmitter(t, em)

	select {
	case <-catalog.primed:
	case <-time.After(5 * time.Second):
		t.Fatal("playback snapshot loop never primed")
	}

	// Start playback; dead endpoint blocks on playback.started.
	catalog.mu.Lock()
	catalog.sessions = []store.ActiveSession{{SessionID: "s1", MediaID: "m1", Title: "Clip"}}
	catalog.mu.Unlock()

	select {
	case <-doer.deadEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("dead endpoint never started playback.started delivery")
	}
	waitUntil(t, 5*time.Second, "healthy receives playback.started", func() bool {
		doer.mu.Lock()
		defer doer.mu.Unlock()
		return len(doer.healthyKinds) == 1
	})

	// Stop playback while dead is still blocked; the snapshot loop must still
	// run and healthy must receive playback.stopped.
	catalog.mu.Lock()
	catalog.sessions = nil
	catalog.mu.Unlock()

	waitUntil(t, 5*time.Second, "healthy receives playback.stopped while dead is blocked", func() bool {
		doer.mu.Lock()
		defer doer.mu.Unlock()
		return len(doer.healthyKinds) == 2
	})
	doer.mu.Lock()
	gotHealthy := append([]string(nil), doer.healthyKinds...)
	doer.mu.Unlock()
	if !slices.Equal(gotHealthy, []string{KindPlaybackStarted, KindPlaybackStopped}) {
		t.Fatalf("healthy kinds = %v, want [playback.started playback.stopped]", gotHealthy)
	}

	// Unblock dead; it must deliver both notifications in strict FIFO order.
	close(doer.releaseDead)
	waitUntil(t, 5*time.Second, "dead receives both playback events", func() bool {
		doer.mu.Lock()
		defer doer.mu.Unlock()
		return len(doer.deadKinds) == 2
	})
	doer.mu.Lock()
	gotDead := append([]string(nil), doer.deadKinds...)
	doer.mu.Unlock()
	if !slices.Equal(gotDead, []string{KindPlaybackStarted, KindPlaybackStopped}) {
		t.Fatalf("dead kinds = %v, want [playback.started playback.stopped]", gotDead)
	}

	em.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit after Close")
	}
}

func TestRestartResumesPerEndpointCursorsIndependently(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	dl, err := OpenDeadLetter(path)
	if err != nil {
		t.Fatal(err)
	}
	deadEntered := make(chan struct{}, 1)
	stopDead := make(chan struct{})
	var stopDeadOnce sync.Once
	stop := func() { stopDeadOnce.Do(func() { close(stopDead) }) }
	var deadCanceled atomic.Bool
	var deadHitsMu sync.Mutex
	var deadHits []string
	var healthyHitsMu sync.Mutex
	var healthyHits []string

	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		deadHitsMu.Lock()
		deadHits = append(deadHits, r.Header.Get(EventIDHeader))
		deadHitsMu.Unlock()
		select {
		case deadEntered <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
			deadCanceled.Store(true)
		case <-stopDead:
		}
	}))
	defer deadSrv.Close()
	defer stop()

	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		healthyHitsMu.Lock()
		healthyHits = append(healthyHits, r.Header.Get(EventIDHeader))
		healthyHitsMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer healthySrv.Close()

	events := &fixedEvents{events: []store.OutboxEvent{
		mediaEvent(1, store.MediaEventCreated),
		mediaEvent(2, store.MediaEventCreated),
	}}
	first := newEmitter(t, Config{
		Endpoints: []Endpoint{
			{ID: "dead", URL: deadSrv.URL, Secret: []byte("s1")},
			{ID: "healthy", URL: healthySrv.URL, Secret: []byte("s2")},
		},
		MaxAttempts:  3,
		PollInterval: 5 * time.Millisecond,
	}, events, http.DefaultClient, dl)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		first.Run(ctx)
	}()

	select {
	case <-deadEntered:
	case <-time.After(5 * time.Second):
		cancel()
		<-done
		t.Fatal("dead endpoint never received event 1")
	}
	waitUntil(t, 5*time.Second, "healthy finishes events 1 and 2", func() bool {
		return dl.EndpointCursor("healthy") == 2
	})
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("first emitter did not exit on ctx.Done")
	}
	waitUntil(t, 2*time.Second, "in-flight request to dead endpoint canceled on shutdown", deadCanceled.Load)
	if got := dl.EndpointCursor("dead"); got != 0 {
		t.Fatalf("dead cursor after canceled delivery = %d, want 0", got)
	}

	// Reopen persisted state and start a second emitter where both endpoints succeed.
	reopened, err := OpenDeadLetter(path)
	if err != nil {
		t.Fatal(err)
	}
	var recoveredDeadMu sync.Mutex
	var recoveredDead []string
	recoveredDeadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recoveredDeadMu.Lock()
		recoveredDead = append(recoveredDead, r.Header.Get(EventIDHeader))
		recoveredDeadMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer recoveredDeadSrv.Close()

	healthyHitsMu.Lock()
	healthyBeforeRestart := len(healthyHits)
	healthyHitsMu.Unlock()

	second := newEmitter(t, Config{
		Endpoints: []Endpoint{
			{ID: "dead", URL: recoveredDeadSrv.URL, Secret: []byte("s1")},
			{ID: "healthy", URL: healthySrv.URL, Secret: []byte("s2")},
		},
		MaxAttempts:  3,
		PollInterval: 5 * time.Millisecond,
	}, events, http.DefaultClient, reopened)
	_, done2 := startEmitter(t, second)

	waitUntil(t, 5*time.Second, "recovered dead receives events 1 and 2", func() bool {
		return reopened.EndpointCursor("dead") == 2 && reopened.Cursor() == 2
	})
	// Allow a couple ticks for any erroneous healthy redelivery to appear.
	time.Sleep(25 * time.Millisecond)

	recoveredDeadMu.Lock()
	gotDead := append([]string(nil), recoveredDead...)
	recoveredDeadMu.Unlock()
	if !slices.Equal(gotDead, []string{"1", "2"}) {
		t.Fatalf("recovered dead deliveries = %v, want [1 2]", gotDead)
	}
	healthyHitsMu.Lock()
	gotHealthyAfter := len(healthyHits) - healthyBeforeRestart
	healthyHitsMu.Unlock()
	if gotHealthyAfter != 0 {
		t.Fatalf("healthy received %d redeliveries after restart, want 0", gotHealthyAfter)
	}

	second.Close()
	select {
	case <-done2:
	case <-time.After(5 * time.Second):
		t.Fatal("second emitter did not exit after Close")
	}
}

func TestFullEndpointQueueDoesNotBlockHealthyEndpoint(t *testing.T) {
	doer := &blockingByEndpointDoer{
		deadEntered: make(chan struct{}, 1),
		releaseDead: make(chan struct{}),
	}
	dl := &recordingDeadLetter{}
	em := newEmitter(t, Config{
		Endpoints: []Endpoint{
			{ID: "dead", URL: "https://dead.example/hook", Secret: []byte("s1"), EventKinds: []string{KindProfileSwitched}},
			{ID: "healthy", URL: "https://healthy.example/hook", Secret: []byte("s2"), EventKinds: []string{KindProfileSwitched}},
		},
		MaxAttempts:  1,
		PollInterval: 5 * time.Millisecond,
	}, &fixedEvents{}, doer, dl)

	_, done := startEmitter(t, em)

	waitUntil(t, 5*time.Second, "emitter enters running state", func() bool {
		em.mu.RLock()
		defer em.mu.RUnlock()
		return em.running && len(em.workers) == 2
	})

	// Send first notification and wait until dead's worker is blocked in Do.
	if err := em.notify(context.Background(), Notification{ID: "n-0", Kind: KindProfileSwitched}); err != nil {
		t.Fatalf("notify n-0: %v", err)
	}
	select {
	case <-doer.deadEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("dead worker never entered Do")
	}

	// Wait for healthy to receive n-0 before sending further notifications.
	waitUntil(t, 5*time.Second, "healthy receives n-0", func() bool {
		doer.mu.Lock()
		defer doer.mu.Unlock()
		return len(doer.healthyIDs) == 1
	})

	// Fill dead's bounded queue plus 5 overflow notifications; wait for healthy
	// after each send so the test never depends on healthy's scheduling speed.
	const overflow = 5
	extra := defaultEndpointQueueCap + overflow
	for i := 1; i <= extra; i++ {
		if err := em.notify(context.Background(), Notification{ID: fmt.Sprintf("n-%d", i), Kind: KindProfileSwitched}); err != nil {
			t.Fatalf("notify n-%d: %v", i, err)
		}
		wantCount := i + 1
		waitUntil(t, 5*time.Second, fmt.Sprintf("healthy receives n-%d", i), func() bool {
			doer.mu.Lock()
			defer doer.mu.Unlock()
			return len(doer.healthyIDs) == wantCount
		})
	}

	doer.mu.Lock()
	gotIDs := append([]string(nil), doer.healthyIDs...)
	doer.mu.Unlock()
	for i, id := range gotIDs {
		want := fmt.Sprintf("n-%d", i)
		if id != want {
			t.Fatalf("healthy[%d] = %q, want %q", i, id, want)
		}
	}

	dl.mu.Lock()
	entries := append([]DeadLetter(nil), dl.entries...)
	dl.mu.Unlock()
	if len(entries) != overflow {
		t.Fatalf("dead-letter overflow entries = %d, want %d", len(entries), overflow)
	}
	for _, entry := range entries {
		if entry.EndpointID != "dead" || entry.LastError != ErrQueueFullDiagnostic.Error() {
			t.Fatalf("unexpected overflow dead-letter entry: %+v", entry)
		}
	}

	close(doer.releaseDead)
	em.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit after Close")
	}
}

func TestSetEndpointsLiveIsolationAndIdempotentClose(t *testing.T) {
	// Close before Run prevents Run from starting and is safe to call repeatedly.
	preClosed := newEmitter(t, Config{
		Endpoints: []Endpoint{{ID: "a", URL: "https://a.example/hook", Secret: []byte("s")}},
	}, &fixedEvents{}, &recordingDoer{}, nil)
	preClosed.Close()
	preClosed.Close()
	preClosed.Run(context.Background())

	deadEntered := make(chan struct{}, 1)
	oldDeadCanceled := make(chan struct{}, 1)
	stopDead := make(chan struct{})
	var stopDeadOnce sync.Once
	stop := func() { stopDeadOnce.Do(func() { close(stopDead) }) }
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case deadEntered <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
			select {
			case oldDeadCanceled <- struct{}{}:
			default:
			}
		case <-stopDead:
		}
	}))
	defer deadSrv.Close()
	defer stop()

	var fixedDeadMu sync.Mutex
	var fixedDeadIDs []string
	fixedDeadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixedDeadMu.Lock()
		fixedDeadIDs = append(fixedDeadIDs, r.Header.Get(EventIDHeader))
		fixedDeadMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer fixedDeadSrv.Close()

	var healthyMu sync.Mutex
	var healthyIDs []string
	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		healthyMu.Lock()
		healthyIDs = append(healthyIDs, r.Header.Get(EventIDHeader))
		healthyMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer healthySrv.Close()

	events := &fixedEvents{events: []store.OutboxEvent{mediaEvent(1, store.MediaEventCreated)}}
	em := newEmitter(t, Config{
		Endpoints: []Endpoint{
			{ID: "dead", URL: deadSrv.URL, Secret: []byte("s1")},
			{ID: "healthy", URL: healthySrv.URL, Secret: []byte("s2")},
		},
		MaxAttempts:  2,
		PollInterval: 5 * time.Millisecond,
	}, events, http.DefaultClient, nil)

	_, done := startEmitter(t, em)

	select {
	case <-deadEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("dead endpoint never entered handler")
	}
	waitUntil(t, 5*time.Second, "healthy receives event 1", func() bool {
		healthyMu.Lock()
		defer healthyMu.Unlock()
		return len(healthyIDs) == 1
	})

	// Replace only dead's URL; healthy's worker stays running untouched.
	em.mu.RLock()
	healthyWorkerBefore := em.workers["healthy"]
	em.mu.RUnlock()
	if err := em.SetEndpoints([]Endpoint{
		{ID: "dead", URL: fixedDeadSrv.URL, Secret: []byte("s1")},
		{ID: "healthy", URL: healthySrv.URL, Secret: []byte("s2")},
	}); err != nil {
		t.Fatalf("SetEndpoints: %v", err)
	}
	em.mu.RLock()
	healthyWorkerAfter := em.workers["healthy"]
	em.mu.RUnlock()
	if healthyWorkerBefore != healthyWorkerAfter {
		t.Fatal("editing dead endpoint unnecessarily restarted healthy worker")
	}

	select {
	case <-oldDeadCanceled:
	case <-time.After(5 * time.Second):
		t.Fatal("old dead worker was not canceled after endpoint replacement")
	}

	waitUntil(t, 5*time.Second, "replacement dead endpoint delivers event 1", func() bool {
		fixedDeadMu.Lock()
		defer fixedDeadMu.Unlock()
		return len(fixedDeadIDs) == 1
	})

	// Concurrent Close calls must all return cleanly without racing.
	var closeWG sync.WaitGroup
	for range 3 {
		closeWG.Add(1)
		go func() {
			defer closeWG.Done()
			em.Close()
		}()
	}
	closeWG.Wait()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not exit after concurrent Close calls")
	}
}

func TestNewEndpointPersistsTailCursorAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	dl, err := OpenDeadLetter(path)
	if err != nil {
		t.Fatal(err)
	}

	deadEntered := make(chan struct{}, 1)
	stopDead := make(chan struct{})
	var stopDeadOnce sync.Once
	stop := func() { stopDeadOnce.Do(func() { close(stopDead) }) }
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case deadEntered <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-stopDead:
		}
	}))
	t.Cleanup(deadSrv.Close)
	t.Cleanup(stop)

	var healthyMu sync.Mutex
	var healthyIDs []string
	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		healthyMu.Lock()
		healthyIDs = append(healthyIDs, r.Header.Get(EventIDHeader))
		healthyMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(healthySrv.Close)

	var lateMu sync.Mutex
	var lateIDs []string
	lateSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lateMu.Lock()
		lateIDs = append(lateIDs, r.Header.Get(EventIDHeader))
		lateMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(lateSrv.Close)

	events := &fixedEvents{events: []store.OutboxEvent{
		mediaEvent(1, store.MediaEventCreated),
		mediaEvent(2, store.MediaEventCreated),
		mediaEvent(3, store.MediaEventCreated),
	}}
	first := newEmitter(t, Config{
		Endpoints: []Endpoint{
			{ID: "dead", URL: deadSrv.URL, Secret: []byte("s1")},
			{ID: "healthy", URL: healthySrv.URL, Secret: []byte("s2")},
		},
		MaxAttempts:  3,
		PollInterval: 5 * time.Millisecond,
	}, events, http.DefaultClient, dl)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		first.Run(ctx)
	}()

	select {
	case <-deadEntered:
	case <-time.After(5 * time.Second):
		cancel()
		stop()
		<-done
		t.Fatal("dead endpoint never entered handler")
	}
	waitUntil(t, 5*time.Second, "healthy finishes events 1..3", func() bool {
		return dl.EndpointCursor("healthy") == 3
	})

	// Add a brand-new endpoint while dead is at 0 and healthy is at 3.
	if err := first.SetEndpoints([]Endpoint{
		{ID: "dead", URL: deadSrv.URL, Secret: []byte("s1")},
		{ID: "healthy", URL: healthySrv.URL, Secret: []byte("s2")},
		{ID: "late", URL: lateSrv.URL, Secret: []byte("s3")},
	}); err != nil {
		t.Fatalf("SetEndpoints: %v", err)
	}
	if got := dl.EndpointCursor("late"); got != 3 {
		t.Fatalf("late cursor immediately after SetEndpoints = %d, want 3", got)
	}
	if got := dl.Cursor(); got != 0 {
		t.Fatalf("global cursor = %d while dead is at 0, want 0", got)
	}

	// Restart before any new event arrives.
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("first emitter did not exit")
	}

	reopened, err := OpenDeadLetter(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.EndpointCursor("late"); got != 3 {
		t.Fatalf("reopened late cursor = %d, want 3", got)
	}
	if got := reopened.Cursor(); got != 0 {
		t.Fatalf("reopened global cursor = %d, want 0", got)
	}

	var recoveredDeadMu sync.Mutex
	var recoveredDeadIDs []string
	recoveredDeadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recoveredDeadMu.Lock()
		recoveredDeadIDs = append(recoveredDeadIDs, r.Header.Get(EventIDHeader))
		recoveredDeadMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(recoveredDeadSrv.Close)

	healthyMu.Lock()
	healthyBefore := len(healthyIDs)
	healthyMu.Unlock()

	second := newEmitter(t, Config{
		Endpoints: []Endpoint{
			{ID: "dead", URL: recoveredDeadSrv.URL, Secret: []byte("s1")},
			{ID: "healthy", URL: healthySrv.URL, Secret: []byte("s2")},
			{ID: "late", URL: lateSrv.URL, Secret: []byte("s3")},
		},
		MaxAttempts:  3,
		PollInterval: 5 * time.Millisecond,
	}, events, http.DefaultClient, reopened)
	_, done2 := startEmitter(t, second)

	waitUntil(t, 5*time.Second, "recovered dead catches up events 1..3", func() bool {
		return reopened.EndpointCursor("dead") == 3 && reopened.Cursor() == 3
	})
	time.Sleep(25 * time.Millisecond)

	lateMu.Lock()
	gotLateBefore := append([]string(nil), lateIDs...)
	lateMu.Unlock()
	if len(gotLateBefore) != 0 {
		t.Fatalf("late replayed old events after restart: %v", gotLateBefore)
	}
	healthyMu.Lock()
	gotHealthyRedeliver := len(healthyIDs) - healthyBefore
	healthyMu.Unlock()
	if gotHealthyRedeliver != 0 {
		t.Fatalf("healthy redelivered %d events after restart", gotHealthyRedeliver)
	}
	recoveredDeadMu.Lock()
	gotDead := append([]string(nil), recoveredDeadIDs...)
	recoveredDeadMu.Unlock()
	if !slices.Equal(gotDead, []string{"1", "2", "3"}) {
		t.Fatalf("recovered dead = %v, want [1 2 3]", gotDead)
	}

	// New event 4 must reach all three endpoints.
	events.mu.Lock()
	events.events = append(events.events, mediaEvent(4, store.MediaEventCreated))
	events.mu.Unlock()
	waitUntil(t, 5*time.Second, "late receives new event 4", func() bool {
		return reopened.EndpointCursor("late") == 4 && reopened.EndpointCursor("healthy") == 4 && reopened.EndpointCursor("dead") == 4
	})
	lateMu.Lock()
	gotLateAfter := append([]string(nil), lateIDs...)
	lateMu.Unlock()
	if !slices.Equal(gotLateAfter, []string{"4"}) {
		t.Fatalf("late after event 4 = %v, want [4]", gotLateAfter)
	}

	second.Close()
	select {
	case <-done2:
	case <-time.After(5 * time.Second):
		t.Fatal("second emitter did not exit")
	}
}

type activitySyncCatalog struct {
	syncFakeCatalog
	mu       sync.Mutex
	activity []store.ActivityEntry
	profiles map[store.ProfileID]store.Profile
}

func (c *activitySyncCatalog) Profile(_ context.Context, id store.ProfileID) (store.Profile, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, ok := c.profiles[id]
	if !ok {
		return store.Profile{}, errors.New("not found")
	}
	return p, nil
}

func (c *activitySyncCatalog) ActivityEntriesAfter(_ context.Context, afterID int64, _ []string, limit int) ([]store.ActivityEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []store.ActivityEntry
	for _, entry := range c.activity {
		if entry.ID > afterID && len(out) < limit {
			out = append(out, entry)
		}
	}
	return out, nil
}

func TestActivityAlertsSurviveRestartAndLiveEdit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	dl, err := OpenDeadLetter(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := dl.SetSeeded(true); err != nil {
		t.Fatal(err)
	}

	catalog := &activitySyncCatalog{
		syncFakeCatalog: syncFakeCatalog{primed: make(chan struct{})},
		profiles:        map[store.ProfileID]store.Profile{"p1": {ID: "p1", Name: "Ada"}},
		activity: []store.ActivityEntry{
			{ID: 1, Action: store.ActivityProfileSwitch, TargetType: "profile", TargetID: "p1"},
			{ID: 2, Action: store.ActivityProfileSwitch, TargetType: "profile", TargetID: "p1"},
		},
	}

	deadEntered := make(chan struct{}, 1)
	stopDead := make(chan struct{})
	var stopDeadOnce sync.Once
	stop := func() { stopDeadOnce.Do(func() { close(stopDead) }) }
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case deadEntered <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-stopDead:
		}
	}))
	t.Cleanup(deadSrv.Close)
	t.Cleanup(stop)

	var healthyMu sync.Mutex
	var healthyIDs []string
	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		healthyMu.Lock()
		healthyIDs = append(healthyIDs, r.Header.Get(EventIDHeader))
		healthyMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(healthySrv.Close)

	first := newEmitter(t, Config{
		Endpoints: []Endpoint{
			{ID: "dead", URL: deadSrv.URL, Secret: []byte("s1"), EventKinds: []string{KindProfileSwitched}},
			{ID: "healthy", URL: healthySrv.URL, Secret: []byte("s2"), EventKinds: []string{KindProfileSwitched}},
		},
		MaxAttempts:  3,
		PollInterval: 5 * time.Millisecond,
	}, &fixedEvents{}, http.DefaultClient, dl)
	first.EnableDerivation(DeriveOptions{Catalog: catalog})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		first.Run(ctx)
	}()

	select {
	case <-deadEntered:
	case <-time.After(5 * time.Second):
		cancel()
		stop()
		<-done
		t.Fatal("dead endpoint never received activity-1")
	}
	waitUntil(t, 5*time.Second, "healthy finishes activity 1 and 2", func() bool {
		return dl.EndpointActivityCursor("healthy") == 2
	})
	if got := dl.EndpointActivityCursor("dead"); got != 0 {
		t.Fatalf("dead activity cursor = %d while blocked, want 0", got)
	}
	if got := dl.ActivityCursor(); got != 0 {
		t.Fatalf("shared activity cursor = %d while dead is blocked, want 0", got)
	}

	// Shut down and reopen before dead completes activity 1 and 2.
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("first emitter did not exit")
	}

	reopened, err := OpenDeadLetter(path)
	if err != nil {
		t.Fatal(err)
	}
	var recoveredDeadMu sync.Mutex
	var recoveredDeadIDs []string
	recoveredDeadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recoveredDeadMu.Lock()
		recoveredDeadIDs = append(recoveredDeadIDs, r.Header.Get(EventIDHeader))
		recoveredDeadMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(recoveredDeadSrv.Close)

	healthyMu.Lock()
	healthyBefore := len(healthyIDs)
	healthyMu.Unlock()

	second := newEmitter(t, Config{
		Endpoints: []Endpoint{
			{ID: "dead", URL: deadSrv.URL, Secret: []byte("s1"), EventKinds: []string{KindProfileSwitched}},
			{ID: "healthy", URL: healthySrv.URL, Secret: []byte("s2"), EventKinds: []string{KindProfileSwitched}},
		},
		MaxAttempts:  3,
		PollInterval: 5 * time.Millisecond,
	}, &fixedEvents{}, http.DefaultClient, reopened)
	second.EnableDerivation(DeriveOptions{Catalog: catalog})
	_, done2 := startEmitter(t, second)

	// Wait for dead to block on activity-1 again after restart, then live-edit
	// dead's URL to the healthy recovery server: neither row may be lost.
	select {
	case <-deadEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("dead endpoint did not retry activity-1 after restart")
	}
	if err := second.SetEndpoints([]Endpoint{
		{ID: "dead", URL: recoveredDeadSrv.URL, Secret: []byte("s1"), EventKinds: []string{KindProfileSwitched}},
		{ID: "healthy", URL: healthySrv.URL, Secret: []byte("s2"), EventKinds: []string{KindProfileSwitched}},
	}); err != nil {
		t.Fatalf("SetEndpoints: %v", err)
	}

	waitUntil(t, 5*time.Second, "recovered dead completes activity 1 and 2", func() bool {
		return reopened.EndpointActivityCursor("dead") == 2 && reopened.ActivityCursor() == 2
	})
	time.Sleep(25 * time.Millisecond)

	recoveredDeadMu.Lock()
	gotDead := append([]string(nil), recoveredDeadIDs...)
	recoveredDeadMu.Unlock()
	if !slices.Equal(gotDead, []string{"activity-1", "activity-2"}) {
		t.Fatalf("recovered dead activity ids = %v, want [activity-1 activity-2]", gotDead)
	}
	healthyMu.Lock()
	gotHealthyAfter := len(healthyIDs) - healthyBefore
	healthyMu.Unlock()
	if gotHealthyAfter != 0 {
		t.Fatalf("healthy received %d duplicate activity alerts after restart", gotHealthyAfter)
	}

	second.Close()
	select {
	case <-done2:
	case <-time.After(5 * time.Second):
		t.Fatal("second emitter did not exit")
	}
}

func TestEndpointEditPreservesInFlightPlaybackAlert(t *testing.T) {
	t.Run("canceled in-flight alert hands off to replacement", func(t *testing.T) {
		oldEntered := make(chan struct{}, 1)
		stopOld := make(chan struct{})
		var stopOldOnce sync.Once
		stop := func() { stopOldOnce.Do(func() { close(stopOld) }) }
		oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case oldEntered <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-stopOld:
			}
		}))
		t.Cleanup(oldSrv.Close)
		t.Cleanup(stop)

		var newMu sync.Mutex
		var newBodies []string
		newSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			newMu.Lock()
			newBodies = append(newBodies, string(body))
			newMu.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(newSrv.Close)

		catalog := &syncFakeCatalog{
			primed: make(chan struct{}),
			media:  map[store.MediaID]store.Media{"m1": {ID: "m1", Title: "Clip"}},
		}
		dl, err := OpenDeadLetter(filepath.Join(t.TempDir(), "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		em := newEmitter(t, Config{
			Endpoints: []Endpoint{
				{ID: "ep", URL: oldSrv.URL, Secret: []byte("s1"), EventKinds: []string{KindPlaybackStarted}},
			},
			MaxAttempts:  3,
			PollInterval: 5 * time.Millisecond,
		}, &fixedEvents{}, http.DefaultClient, dl)
		em.EnableDerivation(DeriveOptions{Catalog: catalog})

		_, done := startEmitter(t, em)
		select {
		case <-catalog.primed:
		case <-time.After(5 * time.Second):
			t.Fatal("playback loop never primed")
		}

		catalog.mu.Lock()
		catalog.sessions = []store.ActiveSession{{SessionID: "s1", MediaID: "m1", Title: "Clip"}}
		catalog.mu.Unlock()

		select {
		case <-oldEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("old endpoint never received in-flight playback.started")
		}

		// Edit endpoint URL while playback.started is actively in flight.
		if err := em.SetEndpoints([]Endpoint{
			{ID: "ep", URL: newSrv.URL, Secret: []byte("s1"), EventKinds: []string{KindPlaybackStarted}},
		}); err != nil {
			t.Fatalf("SetEndpoints: %v", err)
		}

		waitUntil(t, 5*time.Second, "replacement endpoint receives handed-off playback.started", func() bool {
			newMu.Lock()
			defer newMu.Unlock()
			return len(newBodies) == 1
		})
		newMu.Lock()
		got := newBodies[0]
		newMu.Unlock()
		if !strings.Contains(got, KindPlaybackStarted) {
			t.Fatalf("replacement received %q, want %s", got, KindPlaybackStarted)
		}

		em.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("emitter did not exit cleanly")
		}
	})

	t.Run("successful in-flight send is not double-delivered on edit", func(t *testing.T) {
		var oldHits atomic.Int32
		var newHits atomic.Int32
		oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			oldHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(oldSrv.Close)
		newSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			newHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(newSrv.Close)

		dl, err := OpenDeadLetter(filepath.Join(t.TempDir(), "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		em := newEmitter(t, Config{
			Endpoints: []Endpoint{
				{ID: "ep", URL: oldSrv.URL, Secret: []byte("s1"), EventKinds: []string{KindPlaybackStarted}},
			},
			MaxAttempts:  1,
			PollInterval: 5 * time.Millisecond,
		}, &fixedEvents{}, http.DefaultClient, dl)

		_, done := startEmitter(t, em)
		waitUntil(t, 5*time.Second, "emitter running", func() bool {
			em.mu.RLock()
			defer em.mu.RUnlock()
			return em.running && len(em.workers) == 1
		})

		if err := em.notify(context.Background(), Notification{ID: "n-1", Kind: KindPlaybackStarted}); err != nil {
			t.Fatalf("notify: %v", err)
		}
		waitUntil(t, 5*time.Second, "old endpoint succeeds", func() bool {
			return oldHits.Load() == 1
		})
		time.Sleep(15 * time.Millisecond)

		if err := em.SetEndpoints([]Endpoint{
			{ID: "ep", URL: newSrv.URL, Secret: []byte("s1"), EventKinds: []string{KindPlaybackStarted}},
		}); err != nil {
			t.Fatalf("SetEndpoints: %v", err)
		}
		time.Sleep(25 * time.Millisecond)

		if got := newHits.Load(); got != 0 {
			t.Fatalf("replacement endpoint got %d duplicate deliveries, want 0", got)
		}

		em.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("emitter did not exit cleanly")
		}
	})

	t.Run("live edit preserves started before stopped order while old worker finishes canceling", func(t *testing.T) {
		doer := &slowCancelOrderDoer{
			oldEntered:      make(chan struct{}, 1),
			finishOldCancel: make(chan struct{}),
		}
		var finishOnce sync.Once
		finish := func() { finishOnce.Do(func() { close(doer.finishOldCancel) }) }
		t.Cleanup(finish)

		dl, err := OpenDeadLetter(filepath.Join(t.TempDir(), "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		em := newEmitter(t, Config{
			Endpoints: []Endpoint{
				{ID: "ep", URL: "https://old.example/hook", Secret: []byte("s1"), EventKinds: []string{KindPlaybackStarted, KindPlaybackStopped}},
			},
			MaxAttempts:  3,
			PollInterval: 5 * time.Millisecond,
		}, &fixedEvents{}, doer, dl)

		_, done := startEmitter(t, em)
		waitUntil(t, 5*time.Second, "emitter running", func() bool {
			em.mu.RLock()
			defer em.mu.RUnlock()
			return em.running && len(em.workers) == 1
		})

		if err := em.notify(context.Background(), Notification{ID: "p-1", Kind: KindPlaybackStarted}); err != nil {
			t.Fatalf("notify started: %v", err)
		}
		select {
		case <-doer.oldEntered:
		case <-time.After(5 * time.Second):
			t.Fatal("old worker never entered playback.started")
		}
		// Queue playback.stopped behind the in-flight playback.started.
		if err := em.notify(context.Background(), Notification{ID: "p-2", Kind: KindPlaybackStopped}); err != nil {
			t.Fatalf("notify stopped: %v", err)
		}

		// Replace endpoint while old worker is blocked finishing cancellation.
		if err := em.SetEndpoints([]Endpoint{
			{ID: "ep", URL: "https://new.example/hook", Secret: []byte("s1"), EventKinds: []string{KindPlaybackStarted, KindPlaybackStopped}},
		}); err != nil {
			t.Fatalf("SetEndpoints: %v", err)
		}
		time.Sleep(25 * time.Millisecond)

		doer.mu.Lock()
		gotBeforeFinish := append([]string(nil), doer.newKinds...)
		doer.mu.Unlock()
		if len(gotBeforeFinish) != 0 {
			t.Fatalf("replacement sent %v before old worker finished handing off playback.started", gotBeforeFinish)
		}

		// Allow old worker to return canceled and hand off playback.started.
		finish()

		waitUntil(t, 5*time.Second, "replacement receives both playback alerts", func() bool {
			doer.mu.Lock()
			defer doer.mu.Unlock()
			return len(doer.newKinds) == 2
		})
		doer.mu.Lock()
		gotKinds := append([]string(nil), doer.newKinds...)
		doer.mu.Unlock()
		if !slices.Equal(gotKinds, []string{KindPlaybackStarted, KindPlaybackStopped}) {
			t.Fatalf("replacement order = %v, want [playback.started playback.stopped]", gotKinds)
		}

		em.Close()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("emitter did not exit cleanly")
		}
	})
}

type slowCancelOrderDoer struct {
	mu              sync.Mutex
	oldEntered      chan struct{}
	finishOldCancel chan struct{}
	newKinds        []string
}

func (d *slowCancelOrderDoer) Do(req *http.Request) (*http.Response, error) {
	body, _ := io.ReadAll(req.Body)
	kind := ""
	if strings.Contains(string(body), KindPlaybackStarted) {
		kind = KindPlaybackStarted
	} else if strings.Contains(string(body), KindPlaybackStopped) {
		kind = KindPlaybackStopped
	}
	if strings.Contains(req.URL.Host, "old.example") {
		select {
		case d.oldEntered <- struct{}{}:
		default:
		}
		<-req.Context().Done()
		<-d.finishOldCancel
		return nil, req.Context().Err()
	}
	d.mu.Lock()
	d.newKinds = append(d.newKinds, kind)
	d.mu.Unlock()
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(""))}, nil
}

type countingCursorStore struct {
	mu                sync.Mutex
	cursor            int64
	activityCursor    int64
	seeded            bool
	epCursors         map[string]int64
	epActivityCursors map[string]int64
	outboxWrites      int
	activityWrites    int
}

func (s *countingCursorStore) Record(DeadLetter) error { return nil }
func (s *countingCursorStore) Cursor() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursor
}
func (s *countingCursorStore) SetCursor(c int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c > s.cursor {
		s.cursor = c
	}
	return nil
}
func (s *countingCursorStore) EndpointCursor(id string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.epCursors[id]; ok {
		return v
	}
	return s.cursor
}
func (s *countingCursorStore) SetEndpointCursor(id string, cursor, globalMin int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epCursors == nil {
		s.epCursors = make(map[string]int64)
	}
	s.outboxWrites++
	s.epCursors[id] = cursor
	if globalMin > s.cursor {
		s.cursor = globalMin
	}
	return nil
}
func (s *countingCursorStore) ActivityCursor() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activityCursor
}
func (s *countingCursorStore) SetActivityCursor(c int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c > s.activityCursor {
		s.activityCursor = c
	}
	return nil
}
func (s *countingCursorStore) Seeded() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.seeded
}
func (s *countingCursorStore) SetSeeded(b bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seeded = b
	return nil
}
func (s *countingCursorStore) EndpointActivityCursor(id string) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.epActivityCursors[id]; ok {
		return v
	}
	return s.activityCursor
}
func (s *countingCursorStore) SetEndpointActivityCursor(id string, cursor, globalMin int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.epActivityCursors == nil {
		s.epActivityCursors = make(map[string]int64)
	}
	s.activityWrites++
	s.epActivityCursors[id] = cursor
	if globalMin > s.activityCursor {
		s.activityCursor = globalMin
	}
	return nil
}

func TestSkippedEventsCoalesceCursorWrites(t *testing.T) {
	storeState := &countingCursorStore{seeded: true}
	var outbox []store.OutboxEvent
	for seq := int64(1); seq <= 10; seq++ {
		outbox = append(outbox, mediaEvent(seq, store.MediaEventCreated))
	}
	catalog := &activitySyncCatalog{
		syncFakeCatalog: syncFakeCatalog{primed: make(chan struct{})},
		profiles:        map[store.ProfileID]store.Profile{"p1": {ID: "p1", Name: "Ada"}},
	}
	for id := int64(1); id <= 5; id++ {
		catalog.activity = append(catalog.activity, store.ActivityEntry{
			ID: id, Action: store.ActivityProfileSwitch, TargetType: "profile", TargetID: "p1",
		})
	}

	em := newEmitter(t, Config{
		Endpoints: []Endpoint{
			// Rejects every outbox event (only deleted) and every activity row (only device.revoked).
			{ID: "ep", URL: "https://example.invalid/hook", Secret: []byte("s"), EventKinds: []string{store.MediaEventDeleted, KindDeviceRevoked}},
		},
		PollInterval: 5 * time.Millisecond,
	}, &fixedEvents{events: outbox}, &recordingDoer{}, storeState)
	em.EnableDerivation(DeriveOptions{Catalog: catalog})

	_, done := startEmitter(t, em)

	waitUntil(t, 5*time.Second, "outbox and activity cursors advance past skipped runs", func() bool {
		return storeState.EndpointCursor("ep") == 10 && storeState.EndpointActivityCursor("ep") == 5
	})

	storeState.mu.Lock()
	gotOutboxWrites := storeState.outboxWrites
	gotActivityWrites := storeState.activityWrites
	storeState.mu.Unlock()
	if gotOutboxWrites != 1 {
		t.Fatalf("outbox cursor writes for 10 skipped events = %d, want 1", gotOutboxWrites)
	}
	if gotActivityWrites != 1 {
		t.Fatalf("activity cursor writes for 5 skipped rows = %d, want 1", gotActivityWrites)
	}

	em.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("emitter did not exit cleanly")
	}
}
