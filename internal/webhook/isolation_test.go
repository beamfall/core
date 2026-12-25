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
	t.Cleanup(release)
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
	defer deadSrv.Close()

	var healthyMu sync.Mutex
	var healthyIDs []string
	healthySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		healthyMu.Lock()
		healthyIDs = append(healthyIDs, r.Header.Get(EventIDHeader))
		healthyMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer healthySrv.Close()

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

	// Fill dead's bounded queue plus 5 overflow notifications; notify must not block.
	const overflow = 5
	extra := defaultEndpointQueueCap + overflow
	for i := 1; i <= extra; i++ {
		if err := em.notify(context.Background(), Notification{ID: fmt.Sprintf("n-%d", i), Kind: KindProfileSwitched}); err != nil {
			t.Fatalf("notify n-%d: %v", i, err)
		}
	}

	total := extra + 1
	waitUntil(t, 5*time.Second, "healthy receives all notifications", func() bool {
		doer.mu.Lock()
		defer doer.mu.Unlock()
		return len(doer.healthyIDs) == total
	})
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
