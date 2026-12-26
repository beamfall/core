//go:build linux

package scan

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/beamfall/core/internal/jobs"
	"github.com/beamfall/core/internal/store"
	"github.com/beamfall/core/internal/store/storetest"
)

// TestScanMissingPassOnRealMounts covers CORE-5048 with filesystems the kernel
// mounts, unmounts and renumbers. An unprivileged process may do that in a user
// and mount namespace of its own, so the test reruns itself in one.
func TestScanMissingPassOnRealMounts(t *testing.T) {
	const inNamespace = "BEAMFALL_TEST_MOUNT_NAMESPACE"
	if os.Getenv(inNamespace) == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v") // #nosec G204 G702 -- this test binary.
		cmd.Env = append(os.Environ(), inNamespace+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNS,
			UidMappings: []syscall.SysProcIDMap{{HostID: os.Getuid(), Size: 1}},
			GidMappings: []syscall.SysProcIDMap{{HostID: os.Getgid(), Size: 1}},
		}
		out, err := cmd.CombinedOutput()
		if cmd.ProcessState == nil {
			t.Skipf("no unprivileged mount namespace: %v", err)
		}
		t.Logf("%s", out)
		if err != nil {
			t.Fatal(err)
		}
		return
	}

	t.Run("a sibling takes the absent drive's device number", func(t *testing.T) {
		l := newMountedLibrary(t)
		l.mount("nas")
		l.write("nas/a.mp4", "nas/b.mp4", "local/a.mp4", "local/b.mp4", "local/c.mp4", "local/d.mp4")
		l.scan()
		number := l.device("nas")
		l.unmount("nas")
		l.mount("usb")
		if l.device("usb") != number {
			t.Fatalf("the kernel gave usb device %d, not the freed %d", l.device("usb"), number)
		}
		l.write("usb/new.mp4")
		l.scan()
		l.scan()
		l.wantPresent("local/a.mp4", "local/b.mp4", "local/c.mp4", "local/d.mp4", "nas/a.mp4", "nas/b.mp4", "usb/new.mp4")
	})

	t.Run("a drive unmounts during the walk", func(t *testing.T) {
		l := newMountedLibrary(t)
		l.mount("nas")
		l.write("a/1.mp4", "a/2.mp4", "a/3.mp4", "nas/1.mp4", "nas/2/2.mp4", "nas/3/3.mp4", "nas/4/4.mp4", "z.mp4")
		l.scan()
		onceVisited(t, map[string]func(){"3": func() { l.unmount("nas") }})
		l.scan()
		l.wantPresent("a/1.mp4", "a/2.mp4", "a/3.mp4", "nas/1.mp4", "nas/2/2.mp4", "nas/3/3.mp4", "nas/4/4.mp4", "z.mp4")
	})

	t.Run("a drive is away only while the walk passes it", func(t *testing.T) {
		l := newMountedLibrary(t)
		l.mount("nas")
		l.write("a/1.mp4", "a/2.mp4", "a/3.mp4", "nas/1.mp4", "nas/2.mp4", "z.mp4")
		l.scan()
		nas, away := filepath.Join(l.root, "nas"), t.TempDir()
		move := func(from, to string) func() {
			return func() {
				if err := syscall.Mount(from, to, "", syscall.MS_MOVE, ""); err != nil {
					t.Fatalf("move mount: %v", err)
				}
			}
		}
		onceVisited(t, map[string]func(){"3.mp4": move(nas, away), "z.mp4": move(away, nas)})
		l.scan()
		l.wantPresent("a/1.mp4", "a/2.mp4", "a/3.mp4", "nas/1.mp4", "nas/2.mp4", "z.mp4")
	})

	t.Run("a drive unmounts between a yield and its resume", func(t *testing.T) {
		l := newMountedLibrary(t)
		l.mount("nas")
		l.write("a/1.mp4", "a/2.mp4", "nas/1.mp4", "nas/2.mp4", "nas/3.mp4", "z.mp4")
		l.scan()
		time.Sleep(5 * time.Millisecond)
		started := time.Now().UTC()
		var saved []byte
		_, err := scanFromCheckpoint(context.Background(), l.st, nil, nil, nil, nil, nil, nil, nil, nil, nil, l.req, jobCheckpoint{Version: 1, Stage: "scanning"}, started, func(checkpoint jobCheckpoint, _ store.JobProgress) error {
			if err := checkpoint.flushSeen(); err != nil {
				return err
			}
			if filepath.Base(filepath.Dir(checkpoint.LastPath)) != "nas" {
				return nil
			}
			var err error
			if saved, err = marshalScanCheckpoint(checkpoint); err != nil {
				return err
			}
			return jobs.ErrYielded
		})
		if !errors.Is(err, jobs.ErrYielded) {
			t.Fatalf("first run error = %v, want yield", err)
		}
		l.unmount("nas")
		checkpoint, err := checkpointFromJob(saved)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := scanFromCheckpoint(context.Background(), l.st, nil, nil, nil, nil, nil, nil, nil, nil, nil, l.req, checkpoint, started, nil); err != nil {
			t.Fatal(err)
		}
		l.wantPresent("a/1.mp4", "a/2.mp4", "nas/1.mp4", "nas/2.mp4", "nas/3.mp4", "z.mp4")
	})

	t.Run("the only file of a renumbered drive is deleted", func(t *testing.T) {
		l := newMountedLibrary(t)
		l.mount("nas")
		l.write("nas/only.mp4", "nas/notes.txt", "local/a.mp4", "local/b.mp4", "local/c.mp4")
		l.scan()
		number := l.device("nas")
		l.unmount("nas")
		l.mount("other")
		l.mount("nas")
		if l.device("nas") == number {
			t.Fatalf("nas kept device %d", number)
		}
		l.write("nas/notes.txt")
		l.remove("local/a.mp4")
		l.scan()
		l.wantPresent("local/b.mp4", "local/c.mp4")
	})

	renumbered := func(t *testing.T) *mountedLibrary {
		l := newMountedLibrary(t)
		l.mount("nas")
		l.write("local/a.mp4", "local/b.mp4", "local/c.mp4", "nas/1.mp4", "nas/2.mp4", "nas/3.mp4", "z.mp4")
		l.scan()
		number := l.device("nas")
		l.unmount("nas")
		l.mount("other")
		l.mount("nas")
		if l.device("nas") == number {
			t.Fatalf("nas kept device %d", number)
		}
		return l
	}
	t.Run("a scan is abandoned after a drive was renumbered", func(t *testing.T) {
		l := renumbered(t)
		l.write("nas/1.mp4", "nas/2.mp4")
		l.remove("local/a.mp4")
		_, err := scanFromCheckpoint(context.Background(), l.st, nil, nil, nil, nil, nil, nil, nil, nil, nil, l.req, jobCheckpoint{Version: 1, Stage: "scanning"}, time.Now().UTC(), func(checkpoint jobCheckpoint, _ store.JobProgress) error {
			if filepath.Base(checkpoint.LastPath) != "z.mp4" {
				return nil
			}
			return errors.Join(checkpoint.flushSeen(), context.Canceled)
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("abandoned scan error = %v", err)
		}
		l.scan()
		l.wantPresent("local/b.mp4", "local/c.mp4", "nas/1.mp4", "nas/2.mp4", "z.mp4")
	})

	t.Run("a file left with its drive's old number is deleted", func(t *testing.T) {
		l := renumbered(t)
		l.write("nas/1.mp4", "nas/2.mp4", "nas/3.mp4")
		stale, err := l.st.MediaFileFingerprintInLibrary(context.Background(), l.req.LibraryID, filepath.Join(l.root, "nas/3.mp4"))
		if err != nil {
			t.Fatal(err)
		}
		l.scan()
		if err := l.st.RecordMediaFileIdentity(context.Background(), l.req.LibraryID, filepath.Join(l.root, "nas/3.mp4"), stale.ContentFingerprint, stale.Identity); err != nil {
			t.Fatal(err)
		}
		l.remove("nas/3.mp4")
		l.remove("local/a.mp4")
		l.scan()
		l.wantPresent("local/b.mp4", "local/c.mp4", "nas/1.mp4", "nas/2.mp4", "z.mp4")
	})

	t.Run("a removed drive does not stop deletions elsewhere", func(t *testing.T) {
		l := newMountedLibrary(t)
		l.mount("nas")
		l.write("nas/a.mp4", "nas/b.mp4", "local/a.mp4", "local/b.mp4", "local/c.mp4", "local/d.mp4")
		l.scan()
		l.unmount("nas")
		l.remove("nas")
		l.remove("local/a.mp4")
		l.scan()
		l.wantPresent("local/b.mp4", "local/c.mp4", "local/d.mp4", "nas/a.mp4", "nas/b.mp4")
	})
}

type mountedLibrary struct {
	t    *testing.T
	st   *store.Store
	req  Request
	root string
}

func newMountedLibrary(t *testing.T) *mountedLibrary {
	root := t.TempDir()
	return &mountedLibrary{t: t, st: storetest.Open(t), root: root, req: Request{LibraryID: "library-local", Root: root}}
}

func (l *mountedLibrary) mount(name string) {
	l.t.Helper()
	dir := filepath.Join(l.root, name)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		l.t.Fatal(err)
	}
	if err := syscall.Mount("tmpfs", dir, "tmpfs", 0, ""); err != nil {
		l.t.Skipf("mount tmpfs: %v", err)
	}
	l.t.Cleanup(func() { _ = syscall.Unmount(dir, syscall.MNT_DETACH) })
}

func (l *mountedLibrary) unmount(name string) {
	l.t.Helper()
	if err := syscall.Unmount(filepath.Join(l.root, name), syscall.MNT_DETACH); err != nil {
		l.t.Fatal(err)
	}
}

func (l *mountedLibrary) device(name string) uint64 {
	l.t.Helper()
	var stat syscall.Stat_t
	if err := syscall.Stat(filepath.Join(l.root, name), &stat); err != nil {
		l.t.Fatal(err)
	}
	return uint64(stat.Dev)
}

func (l *mountedLibrary) write(names ...string) {
	l.t.Helper()
	for _, name := range names {
		writeScanFile(l.t, l.root, name, []byte("bytes of "+name))
	}
}

func (l *mountedLibrary) remove(name string) {
	l.t.Helper()
	if err := os.RemoveAll(filepath.Join(l.root, name)); err != nil {
		l.t.Fatal(err)
	}
}

func (l *mountedLibrary) scan() {
	l.t.Helper()
	time.Sleep(5 * time.Millisecond) // the missing pass compares last_seen in milliseconds
	if _, err := Scan(context.Background(), l.st, nil, nil, nil, nil, nil, l.req); err != nil {
		l.t.Fatal(err)
	}
}

func (l *mountedLibrary) wantPresent(want ...string) {
	l.t.Helper()
	var got []string
	if err := l.st.ForEachMediaFileForLibrary(context.Background(), l.req.LibraryID, func(file store.MediaFile) error {
		rel, err := filepath.Rel(l.root, file.Path)
		got = append(got, rel)
		return err
	}); err != nil {
		l.t.Fatal(err)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		l.t.Errorf("present = %q, want %q", got, want)
	}
}
