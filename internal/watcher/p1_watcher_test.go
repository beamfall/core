package watcher

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beamfall/core/internal/store"
	"github.com/fsnotify/fsnotify"
)

type recordingBackend struct {
	mu     sync.Mutex
	added  []string
	events chan fsnotify.Event
	errs   chan error
	closed atomic.Bool
}

func newRecordingBackend() *recordingBackend {
	return &recordingBackend{
		events: make(chan fsnotify.Event, 32),
		errs:   make(chan error, 8),
	}
}

func (b *recordingBackend) Add(path string) error {
	b.mu.Lock()
	b.added = append(b.added, filepath.Clean(path))
	b.mu.Unlock()
	return nil
}

func (b *recordingBackend) Close() error {
	if b.closed.CompareAndSwap(false, true) {
		close(b.events)
		close(b.errs)
	}
	return nil
}

func (b *recordingBackend) Events() <-chan fsnotify.Event { return b.events }
func (b *recordingBackend) Errors() <-chan error          { return b.errs }

func (b *recordingBackend) addedPaths() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.added)
}

func TestWatcherSkipsAddTreeOnNonDirectoryCreateAndRejectsExternalSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	regularFile := filepath.Join(root, "movie.mp4")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	extLink := filepath.Join(root, "escape")
	if err := os.Symlink(outside, extLink); err != nil {
		t.Fatal(err)
	}

	b := newRecordingBackend()
	var scans atomic.Int32
	svc := NewService(Options{
		Debounce:   10 * time.Millisecond,
		NewWatcher: func() (Backend, error) { return b, nil },
		EnqueueScan: func(context.Context, store.LibraryID, string) {
			scans.Add(1)
		},
	})
	defer svc.Close()

	st := svc.Observe("lib-1", root)
	if !st.Active {
		t.Fatalf("Observe status = %+v, want Active", st)
	}

	b.events <- fsnotify.Event{Name: regularFile, Op: fsnotify.Create}
	b.events <- fsnotify.Event{Name: extLink, Op: fsnotify.Create}
	time.Sleep(50 * time.Millisecond)

	added := b.addedPaths()
	if slices.Contains(added, filepath.Clean(regularFile)) {
		t.Fatalf("Add called on regular file %q: %v", regularFile, added)
	}
	resolvedOutside, _ := filepath.EvalSymlinks(outside)
	if slices.Contains(added, filepath.Clean(outside)) || (resolvedOutside != "" && slices.Contains(added, filepath.Clean(resolvedOutside))) {
		t.Fatalf("Add called on external symlink target %q: %v", outside, added)
	}
}

func TestWatcherIgnoresChmodStormOnWatchedPaths(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "movie.mp4")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	b := newRecordingBackend()
	var scans atomic.Int32
	svc := NewService(Options{
		Debounce:   10 * time.Millisecond,
		NewWatcher: func() (Backend, error) { return b, nil },
		EnqueueScan: func(context.Context, store.LibraryID, string) {
			scans.Add(1)
		},
	})
	defer svc.Close()

	svc.Observe("lib-1", root)
	b.events <- fsnotify.Event{Name: root, Op: fsnotify.Chmod}
	b.events <- fsnotify.Event{Name: file, Op: fsnotify.Chmod}
	time.Sleep(60 * time.Millisecond)

	if got := scans.Load(); got != 0 {
		t.Fatalf("scans = %d, want 0 for Chmod storm on already-watched dir and regular file", got)
	}
}

func TestWatcherStatusAggregatesMultiRootErrors(t *testing.T) {
	goodRoot := t.TempDir()
	badRoot := filepath.Join(t.TempDir(), "missing-root")
	svc := NewService(Options{
		Debounce:   10 * time.Millisecond,
		NewWatcher: func() (Backend, error) { return newRecordingBackend(), nil },
	})
	defer svc.Close()

	svc.Observe("lib-multi", goodRoot)
	svc.Observe("lib-multi", badRoot)

	st := svc.Status("lib-multi")
	if !st.Active {
		t.Fatalf("Status.Active = false, want true when one root is active")
	}
	if st.Error == "" {
		t.Fatalf("Status.Error = empty, want aggregated error from failing root")
	}
}

func TestWatcherRemoteFSDetectionAndClassification(t *testing.T) {
	for _, tc := range []struct {
		magic int64
		kind  string
		ok    bool
	}{
		{fsMagicNFS, "nfs", true},
		{fsMagicCIFS, "smb", true},
		{fsMagicSMB2, "smb", true},
		{fsMagicFUSE, "fuse", true},
		{0xef53, "", false},
	} {
		kind, ok := classifyLinuxFSType(tc.magic)
		if kind != tc.kind || ok != tc.ok {
			t.Fatalf("classifyLinuxFSType(0x%x) = (%q, %v), want (%q, %v)", tc.magic, kind, ok, tc.kind, tc.ok)
		}
	}

	svc := NewService(Options{
		DetectRemoteFS: func(string) (string, bool) { return "nfs", true },
		NewWatcher:     func() (Backend, error) { return newRecordingBackend(), nil },
	})
	defer svc.Close()

	st := svc.Observe("lib-nfs", t.TempDir())
	if st.Active || st.Available || !strings.Contains(st.Error, "nfs") || !strings.Contains(st.Error, "scheduled scans") {
		t.Fatalf("NFS Status = %+v, want degraded schedule-backed status", st)
	}
}

func TestWatcherRemoteRootStaysDegradedOnReobserve(t *testing.T) {
	svc := NewService(Options{
		DetectRemoteFS: func(string) (string, bool) { return "nfs", true },
		NewWatcher:     func() (Backend, error) { return newRecordingBackend(), nil },
	})
	defer svc.Close()

	root := t.TempDir()
	svc.Observe("lib-nfs", root)
	if st := svc.Observe("lib-nfs", root); st.Active || st.Available {
		t.Fatalf("second Observe = %+v, want degraded schedule-backed status", st)
	}
}

func TestClassifyDarwinFSType(t *testing.T) {
	for name, remote := range map[string]bool{"nfs": true, "smbfs": true, "macfuse": true, "apfs": false, "hfs": false} {
		if _, got := classifyDarwinFSType(name); got != remote {
			t.Errorf("classifyDarwinFSType(%q) remote = %v, want %v", name, got, remote)
		}
	}
}

func TestWatcherPostStabilityRescan(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "fresh.mp4")
	if err := os.WriteFile(file, []byte("part1"), 0o600); err != nil {
		t.Fatal(err)
	}

	b := newRecordingBackend()
	var scans atomic.Int32
	svc := NewService(Options{
		Debounce:        10 * time.Millisecond,
		StabilityWindow: 40 * time.Millisecond,
		NewWatcher:      func() (Backend, error) { return b, nil },
		EnqueueScan: func(context.Context, store.LibraryID, string) {
			scans.Add(1)
		},
	})
	defer svc.Close()

	svc.Observe("lib-stable", root)
	b.events <- fsnotify.Event{Name: file, Op: fsnotify.Create}

	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && scans.Load() < 2 {
		time.Sleep(15 * time.Millisecond)
	}
	if got := scans.Load(); got < 2 {
		t.Fatalf("scans = %d, want >= 2 (initial debounced scan + delayed post-stability re-scan)", got)
	}
}
