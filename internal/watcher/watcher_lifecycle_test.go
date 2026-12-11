package watcher

import (
	"context"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/beamfall/core/internal/store"
)

// Removing a folder from a Library must leave nothing of its watch behind: a
// scan enqueue already in flight sees its context cancelled and is joined
// before SyncRoots returns, and no later event of that root raises a scan.
// Without the join the removed root could still enqueue a scan after the edit
// returned, and its event loop could outlive the root (CORE-0699).
func TestSyncRootsJoinsInFlightScanOfRemovedRoot(t *testing.T) {
	keptRoot, removedRoot := t.TempDir(), t.TempDir()
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	var scans atomic.Int32
	service := NewService(Options{
		Debounce:   5 * time.Millisecond,
		NewWatcher: func() (watchBackend, error) { return newCountingBackend(), nil },
		EnqueueScan: func(ctx context.Context, _ store.LibraryID, root string) {
			scans.Add(1)
			if root == removedRoot {
				entered <- ctx
				<-release
			}
		},
	})
	t.Cleanup(func() { _ = service.Close() })
	service.Observe("library-films", keptRoot)
	service.Observe("library-films", removedRoot)
	removed, ok := service.rootStateForTest("library-films", removedRoot)
	if !ok {
		t.Fatal("removed root was never watched")
	}
	removed.handleEvent(fsnotify.Event{Name: removedRoot + "/a.mkv", Op: fsnotify.Create})
	var scanCtx context.Context
	select {
	case scanCtx = <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("debounced scan never reached enqueue")
	}

	synced := make(chan error, 1)
	go func() {
		synced <- service.SyncRoots("library-films", func() ([]string, error) { return []string{keptRoot}, nil })
	}()
	select {
	case <-scanCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight scan of the removed root was not cancelled")
	}
	select {
	case err := <-synced:
		t.Fatalf("SyncRoots returned (%v) while the removed root's scan was still running", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-synced:
		if err != nil {
			t.Fatalf("SyncRoots: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SyncRoots never returned after the scan finished")
	}

	before := scans.Load()
	removed.handleEvent(fsnotify.Event{Name: removedRoot + "/b.mkv", Op: fsnotify.Create})
	removed.fire()
	time.Sleep(30 * time.Millisecond)
	if got := scans.Load(); got != before {
		t.Fatalf("removed root raised %d scans after SyncRoots returned", got-before)
	}
}

// Churning a Library's folders and then closing the service must not leak a
// root's event loop, restart or enqueue goroutine.
func TestRootChurnLeavesNoGoroutines(t *testing.T) {
	roots := []string{t.TempDir(), t.TempDir(), t.TempDir()}
	baseline := runtime.NumGoroutine()
	service := NewService(Options{
		Debounce:    time.Millisecond,
		NewWatcher:  func() (watchBackend, error) { return newCountingBackend(), nil },
		EnqueueScan: func(context.Context, store.LibraryID, string) {},
	})
	for i := 0; i < 20; i++ {
		set := []string{roots[i%3], roots[(i+1)%3]}
		if err := service.SyncRoots("library-films", func() ([]string, error) { return set, nil }); err != nil {
			t.Fatalf("SyncRoots: %v", err)
		}
		for _, root := range set {
			if state, ok := service.rootStateForTest("library-films", root); ok {
				state.handleEvent(fsnotify.Event{Name: root + "/x.mkv", Op: fsnotify.Write})
			}
		}
	}
	if err := service.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > baseline && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := runtime.NumGoroutine(); got > baseline {
		t.Fatalf("goroutines after churn and Close = %d, baseline %d", got, baseline)
	}
}
