package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/beamfall/core/internal/graph"
	"github.com/beamfall/core/internal/integrationhost"
	"github.com/beamfall/core/internal/plugin"
	"github.com/beamfall/core/internal/plugin/wasmrt"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
	"github.com/beamfall/core/internal/theme"
	sdk "github.com/beamfall/plugin-sdk"
)

type stubEventSubscribers struct {
	mu   sync.RWMutex
	subs map[string][]sdk.ID
}

func (s *stubEventSubscribers) EventSubscribers(event string) []sdk.ID {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]sdk.ID(nil), s.subs[event]...)
}

func (s *stubEventSubscribers) set(event string, ids ...sdk.ID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.subs == nil {
		s.subs = make(map[string][]sdk.ID)
	}
	if len(ids) == 0 {
		delete(s.subs, event)
		return
	}
	s.subs[event] = append([]sdk.ID(nil), ids...)
}

type fakeWASMEventCatalog struct {
	mu sync.Mutex

	latestSeq      int64
	outbox         []store.OutboxEvent
	media          map[store.MediaID]store.Media
	visible        map[store.LibraryID]bool
	sessions       []store.ActiveSession
	mediaErr       map[store.MediaID]error
	visibilityErrs []error

	latestCalls   int
	outboxCalls   int
	sessionsCalls int
}

func (f *fakeWASMEventCatalog) LatestEventSeq(_ context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.latestCalls++
	return f.latestSeq, nil
}

func (f *fakeWASMEventCatalog) ReadEventOutbox(_ context.Context, afterSeq int64, limit int) ([]store.OutboxEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.outboxCalls++
	var out []store.OutboxEvent
	for _, ev := range f.outbox {
		if ev.Seq > afterSeq {
			out = append(out, ev)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (f *fakeWASMEventCatalog) Media(_ context.Context, id store.MediaID, _ store.LibraryFilter) (store.Media, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.mediaErr[id]; ok {
		return store.Media{}, err
	}
	m, ok := f.media[id]
	if !ok {
		return store.Media{}, store.ValidationError("media not found")
	}
	return m, nil
}

func (f *fakeWASMEventCatalog) LibraryVisible(_ context.Context, id store.LibraryID, _ store.LibraryFilter) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.visibilityErrs) > 0 {
		err := f.visibilityErrs[0]
		f.visibilityErrs = f.visibilityErrs[1:]
		if err != nil {
			return false, err
		}
	}
	return f.visible[id], nil
}

func (f *fakeWASMEventCatalog) ActiveSessions(_ context.Context, _ time.Time, _ store.LibraryFilter) ([]store.ActiveSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessionsCalls++
	return append([]store.ActiveSession(nil), f.sessions...), nil
}

func TestWASMEventQueueBoundedDropAndShutdownDrain(t *testing.T) {
	var processed atomic.Int64
	release := make(chan struct{})
	q := newWASMEventQueueWithDispatch(2, nil, func(_ context.Context, _ wasmEventItem) {
		<-release
		processed.Add(1)
	}, slog.Default())

	if !q.Enqueue(wasmEventItem{Event: "media.added", MediaID: "m1"}) {
		t.Fatal("expected first enqueue to succeed")
	}
	if !q.Enqueue(wasmEventItem{Event: "media.added", MediaID: "m2"}) {
		t.Fatal("expected second enqueue to succeed")
	}
	if q.Enqueue(wasmEventItem{Event: "media.added", MediaID: "m3"}) {
		t.Fatal("expected third enqueue to drop when queue is full")
	}
	if q.Dropped() != 1 {
		t.Fatalf("Dropped() = %d, want 1", q.Dropped())
	}

	q.Start(context.Background())
	// Release workers shortly after Stop begins so shutdown must wait for drain.
	go func() {
		time.Sleep(25 * time.Millisecond)
		close(release)
	}()

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := q.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if processed.Load() != 2 {
		t.Fatalf("processed = %d, want 2 drained items", processed.Load())
	}
	if q.Enqueue(wasmEventItem{Event: "media.added", MediaID: "m4"}) {
		t.Fatal("expected enqueue after Stop to return false")
	}
}

func TestWASMEventQueueStopCancelsAndJoinsBeforeDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var dispatched atomic.Int64
		exited := make(chan struct{})
		q := newWASMEventQueueWithDispatch(2, nil, func(ctx context.Context, _ wasmEventItem) {
			if dispatched.Add(1) == 1 {
				<-ctx.Done()
				time.Sleep(time.Millisecond) // Simulate cleanup after cancellation.
				close(exited)
			}
		}, slog.Default())
		for i := range 2 {
			if !q.Enqueue(wasmEventItem{}) {
				t.Fatalf("failed to enqueue event %d", i+1)
			}
		}
		q.Start(t.Context())
		synctest.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := q.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Stop = %v, want drain timeout", err)
		}
		select {
		case <-exited:
		default:
			t.Fatal("Stop returned before dispatch exited")
		}
		if ctx.Err() != nil || dispatched.Load() != 1 {
			t.Fatalf("deadline error = %v, dispatched = %d, want nil and 1", ctx.Err(), dispatched.Load())
		}
	})
}

func TestWASMEventQueueWatchedObserver(t *testing.T) {
	t.Parallel()
	subs := &stubEventSubscribers{}
	q := newWASMEventQueueWithDispatch(4, subs, nil, slog.Default())

	tr := graph.WatchedTransition{
		ProfileID: "p1",
		MediaID:   "m1",
		LibraryID: "lib1",
		Class:     store.MediaClassVideo,
		Title:     "Pilot",
		Year:      2025,
		WatchedAt: time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC),
	}
	q.Watched(tr)
	if q.Pending() != 0 {
		t.Fatalf("expected no enqueue without subscribers, got %d", q.Pending())
	}

	subs.set("playback.watched", "demo-plugin")
	q.Watched(tr)
	if q.Pending() != 1 {
		t.Fatalf("expected 1 enqueued watched event, got %d", q.Pending())
	}
}

func TestWASMOutboxEventSourceAllEventsAndTailSeed(t *testing.T) {
	ctx := context.Background()
	subs := &stubEventSubscribers{}
	cat := &fakeWASMEventCatalog{
		latestSeq: 5,
		outbox: []store.OutboxEvent{
			{Seq: 5, Kind: store.MediaEventCreated, AggregateID: "old-media", OccurredAt: time.Now().UTC()},
		},
		media: map[store.MediaID]store.Media{
			"old-media":        {ID: "old-media", LibraryID: "lib-open", Title: "Old", Class: store.MediaClassVideo},
			"m-open":           {ID: "m-open", LibraryID: "lib-open", Title: "Open Film", Year: 2024, Class: store.MediaClassVideo},
			"m-sealed":         {ID: "m-sealed", LibraryID: "lib-sealed", Title: "Secret Film", Class: store.MediaClassVideo},
			"m-restricted":     {ID: "m-restricted", LibraryID: "lib-restricted", Title: "Hidden Film", Class: store.MediaClassVideo},
			"m-play":           {ID: "m-play", LibraryID: "lib-open", Title: "Playing Film", Year: 2025, Class: store.MediaClassVideo},
			"m-play-to-sealed": {ID: "m-play-to-sealed", LibraryID: "lib-open", Title: "Later Sealed", Class: store.MediaClassVideo},
		},
		visible: map[store.LibraryID]bool{
			"lib-open":       true,
			"lib-sealed":     true,
			"lib-restricted": false,
		},
	}

	sealedMu := sync.RWMutex{}
	sealedLibs := map[store.LibraryID]bool{"lib-sealed": true}
	isSealed := func(id store.LibraryID) bool {
		sealedMu.RLock()
		defer sealedMu.RUnlock()
		return sealedLibs[id]
	}

	var gotMu sync.Mutex
	var got []wasmEventItem
	q := newWASMEventQueueWithDispatch(32, subs, func(_ context.Context, item wasmEventItem) {
		gotMu.Lock()
		got = append(got, item)
		gotMu.Unlock()
	}, slog.Default())
	q.Start(ctx)
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = q.Stop(stopCtx)
	}()

	src := newWASMOutboxEventSource(cat, subs, q, isSealed, slog.Default())

	// With zero subscribers, PollOnce performs zero store reads.
	if err := src.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce idle: %v", err)
	}
	if cat.latestCalls != 0 || cat.outboxCalls != 0 || cat.sessionsCalls != 0 {
		t.Fatalf("expected zero reads when idle, got latest=%d outbox=%d sessions=%d", cat.latestCalls, cat.outboxCalls, cat.sessionsCalls)
	}

	for _, ev := range []string{"media.added", "media.updated", "media.removed", "library.scanned", "playback.started", "playback.stopped"} {
		subs.set(ev, "watcher")
	}

	// Seed tail before adding new rows so seq 5 is never replayed.
	if err := src.SeedTail(ctx); err != nil {
		t.Fatalf("SeedTail: %v", err)
	}
	cat.sessions = []store.ActiveSession{
		{SessionID: "s-init", MediaID: "m-play", LibraryID: "lib-open", ProfileID: "profile-viewer-1", Title: "Playing Film"},
	}
	if err := src.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce prime: %v", err)
	}

	delOpen, _ := json.Marshal(store.MediaDeletedPayload{LibraryID: "lib-open"})
	delSealed, _ := json.Marshal(store.MediaDeletedPayload{LibraryID: "lib-sealed"})
	delRestricted, _ := json.Marshal(store.MediaDeletedPayload{LibraryID: "lib-restricted"})
	cat.outbox = append(cat.outbox,
		store.OutboxEvent{Seq: 6, Kind: store.MediaEventCreated, AggregateID: "m-open"},
		store.OutboxEvent{Seq: 7, Kind: store.MediaEventCreated, AggregateID: "m-sealed"},
		store.OutboxEvent{Seq: 8, Kind: store.MediaEventCreated, AggregateID: "m-restricted"},
		store.OutboxEvent{Seq: 9, Kind: store.MediaEventUpdated, AggregateID: "m-open"},
		store.OutboxEvent{Seq: 10, Kind: store.MediaEventDeleted, AggregateID: "m-del-open", Payload: delOpen},
		store.OutboxEvent{Seq: 11, Kind: store.MediaEventDeleted, AggregateID: "m-del-sealed", Payload: delSealed},
		store.OutboxEvent{Seq: 12, Kind: store.MediaEventDeleted, AggregateID: "m-del-restricted", Payload: delRestricted},
		store.OutboxEvent{Seq: 13, Kind: store.MediaEventDeleted, AggregateID: "m-del-missing-lib"},
		store.OutboxEvent{Seq: 14, Kind: "library.scanned", AggregateID: "lib-open"},
		store.OutboxEvent{Seq: 15, Kind: "library.scanned", AggregateID: "lib-sealed"},
	)

	// Start two sessions: one stays open, one becomes sealed before stopping.
	cat.sessions = append(cat.sessions,
		store.ActiveSession{SessionID: "s-new", MediaID: "m-play", LibraryID: "lib-open", ProfileID: "profile-viewer-1", Title: "Playing Film"},
		store.ActiveSession{SessionID: "s-secret", MediaID: "m-play-to-sealed", LibraryID: "lib-open", ProfileID: "profile-viewer-1", Title: "Later Sealed"},
	)
	if err := src.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce events+start: %v", err)
	}

	// Seal lib-open's copy by reassigning libraryID to sealed and stop both sessions.
	sealedMu.Lock()
	cat.media["m-play-to-sealed"] = store.Media{ID: "m-play-to-sealed", LibraryID: "lib-sealed", Title: "Later Sealed"}
	sealedMu.Unlock()
	cat.sessions = []store.ActiveSession{
		{SessionID: "s-init", MediaID: "m-play", LibraryID: "lib-open", ProfileID: "profile-viewer-1", Title: "Playing Film"},
	}
	if err := src.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce stop: %v", err)
	}

	if !src.NotifyLibraryScanned(ctx, "lib-open", map[string]any{"added": 2}) {
		t.Fatal("expected NotifyLibraryScanned for open library to enqueue")
	}
	if src.NotifyLibraryScanned(ctx, "lib-sealed", map[string]any{"added": 9}) {
		t.Fatal("expected NotifyLibraryScanned for sealed library to be rejected")
	}

	// Transient error on stop keeps session pending instead of dropping.
	cat.mediaErr = map[store.MediaID]error{"m-play": errors.New("db busy")}
	cat.sessions = nil
	if err := src.PollOnce(ctx); err == nil {
		t.Fatal("expected transient lookup error on stop")
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := q.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}

	gotMu.Lock()
	defer gotMu.Unlock()
	counts := map[string]int{}
	for _, item := range got {
		counts[item.Event]++
		if item.LibraryID == "lib-sealed" || item.LibraryID == "lib-restricted" {
			t.Fatalf("leaked restricted/sealed library event: %+v", item)
		}
		if item.MediaID == "old-media" {
			t.Fatalf("replayed pre-seed outbox event: %+v", item)
		}
		if (item.Event == "playback.started" || item.Event == "playback.stopped") && item.ProfileID != "profile-viewer-1" {
			t.Fatalf("event %s lost ProfileID: %+v", item.Event, item)
		}
	}
	want := map[string]int{
		"media.added":      1,
		"media.updated":    1,
		"media.removed":    1,
		"library.scanned":  2,
		"playback.started": 2,
		"playback.stopped": 1,
	}
	for k, w := range want {
		if counts[k] != w {
			t.Fatalf("event %s count = %d, want %d (all=%+v)", k, counts[k], w, counts)
		}
	}
}

func TestWASMOutboxEventSourcePlaybackProfileSwitch(t *testing.T) {
	t.Parallel()
	const start, stop = "playback.started", "playback.stopped"
	for _, tc := range []struct {
		name   string
		events []string
	}{
		{"both", []string{stop, start}},
		{"start only", []string{start}},
		{"stop only", []string{stop}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			subs := &stubEventSubscribers{}
			for _, event := range tc.events {
				subs.set(event, "watcher")
			}
			cat := &fakeWASMEventCatalog{
				media:   map[store.MediaID]store.Media{"m": {ID: "m", LibraryID: "lib", Title: "Playing"}},
				visible: map[store.LibraryID]bool{"lib": true},
				sessions: []store.ActiveSession{{
					SessionID: "s", MediaID: "m", LibraryID: "lib", Title: "Playing",
					ProfileID: "a", ProfileName: "Alice",
				}},
			}
			// Inspect enqueue order before the dispatch worker can consume events.
			q := newWASMEventQueueWithDispatch(8, subs, nil, nil)
			src := newWASMOutboxEventSource(cat, subs, q, nil, nil)
			poll := func() {
				t.Helper()
				if err := src.PollOnce(ctx); err != nil {
					t.Fatal(err)
				}
			}
			poll()
			row := &cat.sessions[0]
			// A tie that resolves back to Alice must not announce Bob.
			row.ProfileTied, row.ProfileID, row.ProfileName = true, "b", "Bob"
			poll()
			row.ProfileTied, row.ProfileID, row.ProfileName = false, "a", "Alice"
			poll()
			if len(q.ch) != 0 {
				t.Fatal("tie resolving to the original profile emitted an event")
			}

			// An unknown Profile followed by a tie must preserve Alice until Bob wins.
			row.ProfileID, row.ProfileName = "", ""
			poll()
			row.ProfileTied, row.ProfileID, row.ProfileName = true, "b", "Bob"
			poll()
			if len(q.ch) != 0 {
				t.Fatal("ambiguous playback emitted an event")
			}
			row.ProfileTied = false
			busy := errors.New("visibility busy")
			for _, failures := range [][]error{{busy}, {nil, busy}} {
				cat.visibilityErrs = failures
				if err := src.PollOnce(ctx); !errors.Is(err, busy) || len(q.ch) != 0 {
					t.Fatalf("visibility check %d: got err=%v queued=%d, want retry", len(failures), err, len(q.ch))
				}
			}
			cat.mediaErr = map[store.MediaID]error{"m": errors.New("db busy")}
			if err := src.PollOnce(ctx); err == nil || len(q.ch) != 0 {
				t.Fatalf("expected a retry without events, got err=%v queued=%d", err, len(q.ch))
			}
			cat.mediaErr = nil
			poll()
			poll()
			if got := len(q.ch); got != len(tc.events) {
				t.Fatalf("queued %d events, want %v", got, tc.events)
			}
			for _, event := range tc.events {
				id, name := "a", "Alice"
				if event == start {
					id, name = "b", "Bob"
				}
				item := <-q.ch
				if item.Event != event || item.ProfileID != id || item.Payload["profileName"] != name {
					t.Fatalf("got %+v, want %s for %s (%s)", item, event, name, id)
				}
			}
			// A new item on the same session must follow the old item's stop.
			cat.media["next"] = store.Media{ID: "next", LibraryID: "lib", Title: "Next"}
			row.MediaID, row.Title = "next", "Next"
			if tc.name == "both" {
				cat.mediaErr = map[store.MediaID]error{"m": busy}
				if err := src.PollOnce(ctx); !errors.Is(err, busy) || len(q.ch) != 0 {
					t.Fatalf("new playback overtook a pending stop: err=%v queued=%d", err, len(q.ch))
				}
				cat.mediaErr = nil
			}
			poll()
			poll()
			if len(q.ch) != len(tc.events) {
				t.Fatalf("media change queued %d events, want %v", len(q.ch), tc.events)
			}
			for _, event := range tc.events {
				want := "m"
				if event == start {
					want = "next"
				}
				if item := <-q.ch; item.Event != event || item.MediaID != want || item.ProfileID != "b" {
					t.Fatalf("media change got %+v, want %s for %s", item, event, want)
				}
			}
			cat.sessions[0].ProfileID = "c"
			cat.visible["lib"] = false
			poll()
			if len(q.ch) != 0 {
				t.Fatal("profile switch in hidden library emitted an event")
			}
		})
	}
}

func TestBFPSkinToThemeDocumentAndActiveEntries(t *testing.T) {
	t.Parallel()
	skin := plugin.BFPManifestSkin{
		ID:   "midnight",
		Name: "Midnight Cinema With A Very Long Descriptive Name That Definitely Exceeds Sixty Four Runes",
		Mode: "dark",
		Tokens: map[string]string{
			"bgRoot":       "#0d1117",
			"bgSurface":    "#161b22",
			"text":         "#f0f6fc",
			"textMuted":    "#8b949e",
			"accent":       "#58a6ff",
			"stateDirect":  "#3fb950",
			"unknownToken": "#ff00ff",
		},
	}
	docJSON, err := bfpSkinToThemeDocument("demo.skin", skin)
	if err != nil {
		t.Fatalf("bfpSkinToThemeDocument: %v", err)
	}
	decoded, err := theme.Decode([]byte(docJSON))
	if err != nil {
		t.Fatalf("theme.Decode: %v", err)
	}
	if err := theme.Validate(decoded); err != nil {
		t.Fatalf("theme.Validate: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(docJSON), &parsed); err != nil {
		t.Fatal(err)
	}
	overrides := parsed["color_overrides"].(map[string]any)["dark"].(map[string]any)
	if overrides["bg-root"] != "#0d1117" || overrides["text-muted"] != "#8b949e" || overrides["state-direct"] != "#3fb950" {
		t.Fatalf("unexpected mapped overrides: %+v", overrides)
	}
	if _, exists := overrides["unknownToken"]; exists {
		t.Fatalf("unknown token should have been skipped: %+v", overrides)
	}

	// Build a real .bfp skin pack and verify activeBFPSkinEntries respects PluginActivations.
	bundle := sdk.Bundle{
		ID:           "demo-skin",
		Version:      "1.0.0",
		SDKFloor:     sdk.Version,
		SDKCeiling:   sdk.Version,
		DisplayName:  sdk.LocaleString{"en": "Demo Skin"},
		MediaLabel:   sdk.LocaleString{"en": "Entry"},
		MediaClasses: []string{"video"},
		Layouts:      []plugin.LayoutSpec{{ID: "home", Role: "browse"}},
	}
	artifact, err := plugin.BuildBFPWithOptions(bundle, nil, nil, plugin.BFPBuildOptions{
		Skins: []plugin.BFPManifestSkin{skin},
	})
	if err != nil {
		t.Fatalf("BuildBFPWithOptions: %v", err)
	}
	sum := sha256.Sum256(artifact)
	inv, err := plugin.OpenInventory(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("OpenInventory: %v", err)
	}
	if _, err := inv.Stage(plugin.StageBundleRequest{
		Artifact: artifact,
		Origin:   plugin.BundleOriginSideloaded,
		Confirmation: &plugin.StageConfirmation{
			Origin:         plugin.BundleOriginSideloaded,
			PluginID:       bundle.ID,
			Version:        bundle.Version,
			ArtifactSHA256: hex.EncodeToString(sum[:]),
		},
	}); err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if _, _, err := inv.Apply(); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	st := storetest.Open(t)
	ctx := context.Background()
	entries, err := activeBFPSkinEntries(ctx, inv, st)
	if err != nil {
		t.Fatalf("activeBFPSkinEntries: %v", err)
	}
	if len(entries) != 1 || entries[0].ID != "bfp:demo-skin:midnight" {
		t.Fatalf("entries = %+v, want [bfp:demo-skin:midnight]", entries)
	}

	// Disable the plugin and ensure its skin disappears.
	if err := st.SetPluginActivation(ctx, "demo-skin", false, time.Now().UTC()); err != nil {
		t.Fatalf("SetPluginActivation: %v", err)
	}
	entries, err = activeBFPSkinEntries(ctx, inv, st)
	if err != nil {
		t.Fatalf("activeBFPSkinEntries disabled: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected disabled plugin skins to be excluded, got %+v", entries)
	}
}

type cursorExpiredCatalog struct {
	fakeWASMEventCatalog
	expireOnce atomic.Bool
}

func (c *cursorExpiredCatalog) ReadEventOutbox(ctx context.Context, afterSeq int64, limit int) ([]store.OutboxEvent, error) {
	if c.expireOnce.CompareAndSwap(true, false) {
		return nil, store.ErrEventCursorTooOld
	}
	return c.fakeWASMEventCatalog.ReadEventOutbox(ctx, afterSeq, limit)
}

func TestWASMEventDispatcherSealGateAndOccurredAt(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Seal Lib", false, "demo", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	wasmBytes := compileBridgeGuestWASM(t)
	host := newEmptyWASMHost(t)
	manifest := plugin.BFPManifest{
		PluginID:           "ev-sub",
		Runtime:            plugin.BFPRuntimeWasmWASIV1,
		ABIVersion:         plugin.BFPABIVersion,
		Capabilities:       []string{"event"},
		EventSubscriptions: []string{"media.added"},
	}
	if err := host.LoadModule(ctx, "ev-sub", manifest, wasmBytes); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPluginGrant(ctx, store.PluginGrantRow{
		PluginID: "ev-sub", Kind: integrationhost.PermEventSubscribe, Approved: true, AllLibraries: true,
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	var sealed atomic.Bool
	dispatcher := &wasmEventDispatcher{
		host:   host,
		store:  st,
		sealed: func(id store.LibraryID) bool { return id == lib.ID && sealed.Load() },
	}
	q := newWASMEventQueue(dispatcher, slog.Default())
	occurred := time.Date(2025, 11, 2, 14, 30, 0, 0, time.UTC)

	// Enqueue while unsealed, then seal before delivery starts -> 0 plugin invocations.
	q.Enqueue(wasmEventItem{Event: "media.added", MediaID: "m1", LibraryID: lib.ID, OccurredAt: occurred})
	sealed.Store(true)
	q.Start(ctx)
	stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := q.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if diag, ok := host.Diagnostics("ev-sub"); ok && diag.TotalCalls != 0 {
		t.Fatalf("expected 0 invocations for library sealed before delivery, got %d", diag.TotalCalls)
	}

	// Unseal and dispatch directly with preserved OccurredAt -> 1 invocation.
	sealed.Store(false)
	m2 := wasmImportMedia(t, st, lib.ID, "Seal Test", "seal.mkv")
	dispatcher.DispatchEventAt(ctx, "media.added", occurred, string(m2.ID), lib.ID, "", map[string]any{"k": "v"})
	if diag, ok := host.Diagnostics("ev-sub"); !ok || diag.TotalCalls != 1 {
		t.Fatalf("expected 1 invocation after unsealing, got %+v (ok=%v)", diag, ok)
	}
}

func TestWASMOutboxEventSourceRecoversFromCursorTooOld(t *testing.T) {
	ctx := context.Background()
	subs := &stubEventSubscribers{}
	subs.set("media.added", "watcher")

	occurred := time.Date(2025, 12, 1, 9, 15, 0, 0, time.UTC)
	cat := &cursorExpiredCatalog{
		fakeWASMEventCatalog: fakeWASMEventCatalog{
			latestSeq: 10,
			media: map[store.MediaID]store.Media{
				"m-new": {ID: "m-new", LibraryID: "lib-open", Title: "Fresh", Class: store.MediaClassVideo},
			},
			visible: map[store.LibraryID]bool{"lib-open": true},
		},
	}
	cat.expireOnce.Store(true)

	var gotMu sync.Mutex
	var got []wasmEventItem
	q := newWASMEventQueueWithDispatch(16, subs, func(_ context.Context, item wasmEventItem) {
		gotMu.Lock()
		got = append(got, item)
		gotMu.Unlock()
	}, slog.Default())
	q.Start(ctx)
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = q.Stop(stopCtx)
	}()

	src := newWASMOutboxEventSource(cat, subs, q, nil, slog.Default())
	if err := src.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce should recover from ErrEventCursorTooOld, got %v", err)
	}

	// Next event after reseed is delivered with its original OccurredAt preserved.
	cat.mu.Lock()
	cat.latestSeq = 11
	cat.outbox = append(cat.outbox, store.OutboxEvent{
		Seq: 11, Kind: store.MediaEventCreated, AggregateID: "m-new", OccurredAt: occurred,
	})
	cat.mu.Unlock()

	if err := src.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce after reseed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		gotMu.Lock()
		n := len(got)
		gotMu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	gotMu.Lock()
	defer gotMu.Unlock()
	if len(got) != 1 || got[0].MediaID != "m-new" || !got[0].OccurredAt.Equal(occurred) {
		t.Fatalf("expected 1 event with preserved OccurredAt %v, got %+v", occurred, got)
	}
}

func TestWASMEventQueuePerSubscriberTimeout(t *testing.T) {
	ctx := context.Background()
	st := storetest.Open(t)
	lib, err := st.CreateLibrary(ctx, "Timeout Lib", false, "demo", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	wasmBytes := compileBridgeGuestWASM(t)
	var addonBDeadlineOK atomic.Bool
	host, err := wasmrt.NewHost(ctx, wasmrt.HostOptions{
		ConfigLookup: func(callCtx context.Context, pluginID sdk.ID, _ string) (map[string]string, error) {
			if pluginID == "addon-a" {
				<-callCtx.Done()
				return nil, callCtx.Err()
			}
			if dl, ok := callCtx.Deadline(); ok && callCtx.Err() == nil && time.Until(dl) > 20*time.Millisecond {
				addonBDeadlineOK.Store(true)
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatalf("NewHost: %v", err)
	}
	t.Cleanup(func() { _ = host.Close(context.Background()) })
	for _, id := range []sdk.ID{"addon-a", "addon-b"} {
		m := plugin.BFPManifest{
			PluginID:           string(id),
			Runtime:            plugin.BFPRuntimeWasmWASIV1,
			ABIVersion:         plugin.BFPABIVersion,
			Capabilities:       []string{"event"},
			EventSubscriptions: []string{"media.added"},
		}
		if err := host.LoadModule(ctx, id, m, wasmBytes); err != nil {
			t.Fatal(err)
		}
		if err := st.SetPluginGrant(ctx, store.PluginGrantRow{
			PluginID: string(id), Kind: integrationhost.PermEventSubscribe, Approved: true, AllLibraries: true,
		}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}

	dispatcher := &wasmEventDispatcher{
		host:           host,
		store:          st,
		perCallTimeout: 120 * time.Millisecond,
	}
	q := newWASMEventQueue(dispatcher, slog.Default())
	m1 := wasmImportMedia(t, st, lib.ID, "Timeout Test", "timeout.mkv")
	q.Start(ctx)
	if !q.Enqueue(wasmEventItem{Event: "media.added", MediaID: string(m1.ID), LibraryID: lib.ID, OccurredAt: time.Now().UTC()}) {
		t.Fatal("expected enqueue to succeed")
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := q.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	diagA, okA := host.Diagnostics("addon-a")
	if !okA || diagA.TotalCalls != 1 || diagA.ErrorCalls != 1 {
		t.Fatalf("addon-a expected 1 timed-out failure, got %+v (ok=%v)", diagA, okA)
	}
	if !addonBDeadlineOK.Load() {
		t.Fatal("addon-b did not receive a fresh non-expired per-subscriber deadline")
	}
	diagB, okB := host.Diagnostics("addon-b")
	if !okB || diagB.TotalCalls != 1 || diagB.ErrorCalls != 0 {
		t.Fatalf("addon-b should succeed with its own timeout budget, got %+v (ok=%v)", diagB, okB)
	}
}

func TestWASMEventDispatcherEnforcesApprovedEventGrantScope(t *testing.T) {
	// Not parallel: a plugin event call has a wall-clock limit that a loaded machine can miss.
	ctx := context.Background()
	st := storetest.Open(t)
	libA, err := st.CreateLibrary(ctx, "Lib A", false, "demo", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	libB, err := st.CreateLibrary(ctx, "Lib B", false, "demo", "profile-default")
	if err != nil {
		t.Fatal(err)
	}
	profA, err := st.CreateProfile(ctx, "Profile A", store.ProfileAdult, store.LibraryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	profA, err = st.SetProfileLibraries(ctx, profA.ID, []store.LibraryID{libA.ID})
	if err != nil {
		t.Fatal(err)
	}
	profB, err := st.CreateProfile(ctx, "Profile B", store.ProfileAdult, store.LibraryFilter{})
	if err != nil {
		t.Fatal(err)
	}
	profB, err = st.SetProfileLibraries(ctx, profB.ID, []store.LibraryID{libB.ID})
	if err != nil {
		t.Fatal(err)
	}

	wasmBytes := compileBridgeGuestWASM(t)
	host := newEmptyWASMHost(t)
	for _, id := range []sdk.ID{"ev-no-grant", "ev-bound-a"} {
		if err := host.LoadModule(ctx, id, plugin.BFPManifest{
			PluginID:           string(id),
			Runtime:            plugin.BFPRuntimeWasmWASIV1,
			ABIVersion:         plugin.BFPABIVersion,
			Capabilities:       []string{"event"},
			EventSubscriptions: []string{"library.scanned", "playback.started"},
		}, wasmBytes); err != nil {
			t.Fatal(err)
		}
	}
	// Only ev-bound-a holds an approved event-subscribe grant, bound to profA (Lib A only).
	if err := st.SetPluginGrant(ctx, store.PluginGrantRow{
		PluginID: "ev-bound-a", Kind: integrationhost.PermEventSubscribe, Approved: true, BoundProfileID: profA.ID,
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	dispatcher := &wasmEventDispatcher{host: host, store: st}
	// Lib B must reach neither ev-no-grant nor ev-bound-a.
	dispatcher.DispatchEvent(ctx, "library.scanned", "", libB.ID, "", map[string]any{"added": 1})
	// Playback under profB in Lib A must not reach ev-bound-a.
	dispatcher.DispatchEvent(ctx, "playback.started", "", libA.ID, string(profB.ID), map[string]any{"sessionID": "s1"})
	// Lib A under profA reaches only ev-bound-a.
	dispatcher.DispatchEvent(ctx, "library.scanned", "", libA.ID, string(profA.ID), map[string]any{"added": 2})

	if dNo, ok := host.Diagnostics("ev-no-grant"); !ok || dNo.TotalCalls != 0 {
		t.Fatalf("ev-no-grant should receive 0 events, got %+v", dNo)
	}
	if dBound, ok := host.Diagnostics("ev-bound-a"); !ok || dBound.TotalCalls != 1 {
		t.Fatalf("ev-bound-a should receive exactly 1 scoped event, got %+v", dBound)
	}
}

func TestWASMEventLoopGuardSuppressesSelfUpdateAndCapsChain(t *testing.T) {
	t.Parallel()
	f := newWASMCatalogFixture(t)
	ctx := t.Context()
	f.grant(t, integrationhost.PermWriteMetadata, true, "", true)
	deps := newWASMBridgeDeps(nil)
	adapter := &wasmCatalogAdapter{st: f.st, deps: deps}
	guard := deps.eventLoopGuard()

	// Seed a queued user edit outbox seq before the plugin writes.
	beforeUserSeq, err := f.st.LatestEventSeq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetMediaFields(ctx, f.media.ID, []store.MediaField{{Name: "tagline", Type: store.EntityFieldText, Text: "user-edit"}}); err != nil {
		t.Fatal(err)
	}
	userEvents, err := f.st.ReadEventOutbox(ctx, beforeUserSeq, 10)
	if err != nil || len(userEvents) == 0 {
		t.Fatalf("ReadEventOutbox user edit: len=%d err=%v", len(userEvents), err)
	}
	userSeq := userEvents[len(userEvents)-1].Seq

	// Plugin handles an event (depth 0) and writes metadata, emitting its own outbox seq.
	beforePluginSeq, err := f.st.LatestEventSeq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	eventCtx0 := withWASMEventOrigin(ctx, wasmTestPluginID, "media.updated", 0)
	if _, err := adapter.WriteMetadata(eventCtx0, wasmTestPluginID, "", []string{string(f.media.ID)}, []wasmrt.CatalogMetadataField{{Name: "tagline", Type: "text", Text: "plugin-v1"}}); err != nil {
		t.Fatalf("depth-0 event write: %v", err)
	}
	pluginEvents, err := f.st.ReadEventOutbox(ctx, beforePluginSeq, 10)
	if err != nil || len(pluginEvents) == 0 {
		t.Fatalf("ReadEventOutbox plugin edit: len=%d err=%v", len(pluginEvents), err)
	}
	pluginSeq1 := pluginEvents[len(pluginEvents)-1].Seq

	// The queued user edit seq must NOT be suppressed even after the plugin wrote.
	if writer, depth, ok := guard.claimSeqOrigin(userSeq, f.media.ID); ok || writer != "" || depth != 0 {
		t.Fatalf("queued user seq %d should not be suppressed, got writer=%q depth=%d ok=%v", userSeq, writer, depth, ok)
	}

	// The plugin's own seq suppresses only the writer and advances chainDepth to 1.
	writer, depth, ok := guard.claimSeqOrigin(pluginSeq1, f.media.ID)
	if !ok || writer != wasmTestPluginID || depth != 1 {
		t.Fatalf("claimSeqOrigin(pluginSeq1) = (%q, %d, %v), want (%q, 1, true)", writer, depth, ok, wasmTestPluginID)
	}

	// Another plugin reacts at chainDepth=1 -> succeeds and advances chainDepth to 2.
	eventCtx1 := withWASMEventOrigin(ctx, "other-plugin", "media.updated", depth)
	beforePluginSeq2, err := f.st.LatestEventSeq(ctx)
	if err != nil {
		t.Fatal(err)
	}
	grantPlugin := func(id sdk.ID) {
		if err := f.st.SetPluginGrant(ctx, store.PluginGrantRow{
			PluginID: string(id), Kind: integrationhost.PermWriteMetadata, Approved: true, AllLibraries: true,
		}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	grantPlugin("other-plugin")
	if _, err := adapter.WriteMetadata(eventCtx1, "other-plugin", "", []string{string(f.media.ID)}, []wasmrt.CatalogMetadataField{{Name: "tagline", Type: "text", Text: "plugin-v2"}}); err != nil {
		t.Fatalf("depth-1 event write: %v", err)
	}
	pluginEvents2, err := f.st.ReadEventOutbox(ctx, beforePluginSeq2, 10)
	if err != nil || len(pluginEvents2) == 0 {
		t.Fatalf("ReadEventOutbox plugin edit 2: len=%d err=%v", len(pluginEvents2), err)
	}
	_, depth2, ok2 := guard.claimSeqOrigin(pluginEvents2[len(pluginEvents2)-1].Seq, f.media.ID)
	if !ok2 || depth2 != 2 {
		t.Fatalf("claimSeqOrigin(pluginSeq2) = (depth=%d, ok=%v), want (2, true)", depth2, ok2)
	}

	// At chainDepth == 2 (wasmEventWriteChainLimit), further chained event writes are refused.
	eventCtx2 := withWASMEventOrigin(ctx, wasmTestPluginID, "media.updated", depth2)
	if _, err := adapter.WriteMetadata(eventCtx2, wasmTestPluginID, "", []string{string(f.media.ID)}, []wasmrt.CatalogMetadataField{{Name: "tagline", Type: "text", Text: "plugin-v3"}}); err == nil {
		t.Fatal("expected depth-2 chained event write to be refused by loop guard")
	}

	// A fresh user edit arrives with a new seq (depth=0) and is allowed to write again.
	_, freshDepth, freshOK := guard.claimSeqOrigin(pluginEvents2[len(pluginEvents2)-1].Seq+100, f.media.ID)
	if freshOK || freshDepth != 0 {
		t.Fatalf("fresh external seq should start at depth 0, got (%d, %v)", freshDepth, freshOK)
	}
}

func TestBFPSkinCatalogConcurrentRefreshAndRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	inv, err := plugin.OpenInventory(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	catalog := newBFPSkinCatalog(inv)

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				catalog.Refresh(inv)
			}
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				if _, err := catalog.ActiveEntries(ctx, st); err != nil {
					t.Errorf("ActiveEntries: %v", err)
				}
			}
		}()
	}
	wg.Wait()
}

func TestWASMEventQueuePreservesPlaybackDeliveryOrder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		delivered := make(chan string, 2)
		q := newWASMEventQueueWithDispatch(2, nil, func(_ context.Context, item wasmEventItem) {
			if item.Event == "playback.stopped" {
				<-release
			}
			delivered <- item.Event
		}, nil)
		if !q.Enqueue(wasmEventItem{Event: "playback.stopped"}) || !q.Enqueue(wasmEventItem{Event: "playback.started"}) {
			t.Fatal("failed to enqueue playback transition")
		}
		q.Start(t.Context())
		synctest.Wait()
		early := len(delivered)
		close(release)
		if err := q.Stop(t.Context()); err != nil {
			t.Fatal(err)
		}
		if early != 0 || len(delivered) != 2 || <-delivered != "playback.stopped" || <-delivered != "playback.started" {
			t.Fatalf("playback dispatch out of order, %d deliveries before stop completed", early)
		}
	})
}
