package watcher

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"

	"github.com/beamfall/core/internal/store"
)

// A change that a running scan may have passed asks for a later scan. A fresh
// file does so once, when it settles: a scan skips it until then.
func TestChangesAScanMayHavePassedAskForARescan(t *testing.T) {
	const window = 5 * time.Second
	for name, tc := range map[string]struct {
		op            fsnotify.Op
		age           time.Duration
		scans, rescan int
	}{
		"fresh file settles": {fsnotify.Create, 0, 1, 1},
		"settled file moved": {fsnotify.Create, time.Hour, 0, 1},
		"file removed":       {fsnotify.Remove, -1, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				var scans, rescans int
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				st := &rootState{
					ctx: ctx, cancel: cancel, debounce: 100 * time.Millisecond, stabilityWindow: window,
					watched: map[string]string{}, watchedReal: map[string]struct{}{},
					enqueue: func(context.Context, store.LibraryID, string) { scans++ },
					rescan:  func(context.Context, store.LibraryID, string) { rescans++ },
				}
				path := filepath.Join(root, "Film.mkv")
				if tc.age >= 0 {
					if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
						t.Fatal(err)
					}
					mtime := time.Now().Add(-tc.age)
					if err := os.Chtimes(path, mtime, mtime); err != nil {
						t.Fatal(err)
					}
				}
				st.handleEvent(fsnotify.Event{Name: path, Op: tc.op})
				time.Sleep(10 * window)
				synctest.Wait()
				if scans != tc.scans || rescans != tc.rescan {
					t.Fatalf("scans = %d, rescans = %d; want %d and %d", scans, rescans, tc.scans, tc.rescan)
				}
				if len(st.pendingStable) != 0 || st.needRescan {
					t.Fatal("a request is still pending")
				}
			})
		})
	}
}

// Closing a root drops the pending settle check and its rescan.
func TestCloseDropsPendingRescan(t *testing.T) {
	root := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		count := func(context.Context, store.LibraryID, string) { calls++ }
		st := &rootState{
			ctx: ctx, cancel: cancel, debounce: 100 * time.Millisecond, stabilityWindow: 5 * time.Second,
			watched: map[string]string{}, watchedReal: map[string]struct{}{}, enqueue: count, rescan: count,
		}
		path := filepath.Join(root, "Film.mkv")
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		now := time.Now()
		if err := os.Chtimes(path, now, now); err != nil {
			t.Fatal(err)
		}
		st.handleEvent(fsnotify.Event{Name: path, Op: fsnotify.Create})
		if err := st.close(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if calls != 0 {
			t.Fatalf("closed root asked for %d scans", calls)
		}
	})
}
