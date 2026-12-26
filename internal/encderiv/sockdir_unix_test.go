//go:build linux || darwin

package encderiv

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func mkOrphan(t *testing.T, parent, name string, age time.Duration, now time.Time) string {
	t.Helper()
	dir := filepath.Join(parent, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, socketDirMarker), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, unixPairSubdir), 0o700); err != nil {
		t.Fatal(err)
	}
	when := now.Add(-age)
	if err := os.Chtimes(dir, when, when); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSweepRequiresSocketIdentityAndPreservesForeignContents(t *testing.T) {
	parent := t.TempDir()
	now := time.Now()
	age := maxSocketDirAge + time.Hour
	unmarked := mkOrphan(t, parent, "bfo-9999-123", age, now)
	if err := os.Remove(filepath.Join(unmarked, socketDirMarker)); err != nil {
		t.Fatal(err)
	}
	mixed := mkOrphan(t, parent, "bfo-1111-123", age, now)
	file := filepath.Join(mixed, unixPairSubdir, liveInitName)
	if err := os.WriteFile(file, []byte("preserve"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n, err := sweepSocketDirs([]string{parent}, os.Geteuid(), func(int) bool { return false }, now); err != nil || n != 0 || !exists(unmarked) || !exists(file) {
		t.Fatalf("unrelated directory or file removed: n=%d err=%v", n, err)
	}
}

func TestRemoveLegacySocketDirectory(t *testing.T) {
	dir, err := unixSocketDir()
	if err != nil {
		t.Fatal(err)
	}
	defer liveSocketDirs.Delete(dir)
	defer os.RemoveAll(dir)
	if err := os.Remove(filepath.Join(dir, socketDirMarker)); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{liveInitName, livePlaylistName, segmentName(1)} {
		l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, name), Net: "unix"})
		if err != nil {
			t.Fatal(err)
		}
		l.SetUnlinkOnClose(false)
		_ = l.Close()
	}
	if removed, err := removeSocketDir(dir, os.Geteuid()); err != nil || !removed || exists(dir) {
		t.Fatalf("legacy socket directory removal: removed=%v err=%v", removed, err)
	}
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestSweepSocketDirs(t *testing.T) {
	parent := t.TempDir()
	now := time.Now()
	euid := os.Geteuid()
	alive := func(pid int) bool { return pid == 4242 }

	dead := mkOrphan(t, parent, "bfo-1111-abc", time.Minute, now)
	liveSibling := mkOrphan(t, parent, "bfo-4242-abc", time.Minute, now)
	reusedPid := mkOrphan(t, parent, "bfo-4242-old", maxSocketDirAge+time.Minute, now)
	legacyOld := mkOrphan(t, parent, "bfo-123456789", legacySocketDirGrace+time.Minute, now)
	legacyFresh := mkOrphan(t, parent, "bfo-987654321", time.Minute, now)
	mine := mkOrphan(t, parent, "bfo-"+strconv.Itoa(os.Getpid())+"-run", time.Minute, now)
	liveSocketDirs.Store(mine, struct{}{})
	t.Cleanup(func() { liveSocketDirs.Delete(mine) })
	ownPidOrphan := mkOrphan(t, parent, "bfo-"+strconv.Itoa(os.Getpid())+"-stale", time.Minute, now)
	// Not this sweep's business: other names, files, symlinks, loose modes.
	other := mkOrphan(t, parent, "keep-1111", time.Hour, now)
	file := filepath.Join(parent, "bfo-2222-file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := mkOrphan(t, t.TempDir(), "target", time.Hour, now)
	link := filepath.Join(parent, "bfo-3333-link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	loose := mkOrphan(t, parent, "bfo-5555-loose", time.Minute, now)
	if err := os.Chmod(loose, 0o777); err != nil { // #nosec G302 -- test intentionally sets 0777 to verify sweep skips loose perms
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(loose, 0o700) }) // #nosec G302 -- restoring 0700 for t.TempDir cleanup

	removed, err := sweepSocketDirs([]string{parent, filepath.Join(parent, "absent")}, euid, alive, now)
	if err != nil {
		t.Fatal(err)
	}
	if removed != 4 {
		t.Fatalf("removed %d directories, want 4", removed)
	}
	for name, path := range map[string]string{"dead pid": dead, "reused pid past any run's life": reusedPid, "old legacy": legacyOld, "own pid, not a live run": ownPidOrphan} {
		if exists(path) {
			t.Errorf("%s: %s survived the sweep", name, path)
		}
	}
	for name, path := range map[string]string{
		"live sibling": liveSibling, "fresh legacy": legacyFresh, "live run of this process": mine,
		"other name": other, "regular file": file, "symlink": link, "symlink target": target, "loose mode": loose,
	} {
		if !exists(path) {
			t.Errorf("%s: %s was removed", name, path)
		}
	}
}

// A restarted container reuses its pid (often 1), so the dead server's
// directories name a live process: this one.
func TestSweepSocketDirsRemovesPredecessorWithReusedPid(t *testing.T) {
	parent := t.TempDir()
	now := time.Now()
	prefix := "bfo-" + strconv.Itoa(os.Getpid()) + "-"
	stale := mkOrphan(t, parent, prefix+"stale", time.Minute, now)
	unmarked := mkOrphan(t, parent, prefix+"foreign", time.Minute, now)
	if err := os.Remove(filepath.Join(unmarked, socketDirMarker)); err != nil {
		t.Fatal(err)
	}
	removed, err := sweepSocketDirs([]string{parent}, os.Geteuid(), func(int) bool { return true }, now)
	if err != nil || removed != 1 || exists(stale) || !exists(unmarked) {
		t.Fatalf("removed %d, err %v, stale %v, unmarked %v", removed, err, exists(stale), exists(unmarked))
	}
}

// A sweep running while this process makes run directories must not take one
// that is not yet registered for a predecessor's.
func TestSweepSocketDirsDoesNotRaceDirCreation(t *testing.T) {
	tmp, err := os.MkdirTemp("/tmp", "bf-race-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	if tmp, err = filepath.EvalSymlinks(tmp); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", tmp)
	done := make(chan error)
	go func() {
		for range 200 {
			dir, err := unixSocketDir()
			if err == nil {
				_, err = os.Stat(filepath.Join(dir, socketDirMarker))
				(&unixOutput{dir: dir}).close()
			}
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
			if _, err := sweepSocketDirs([]string{tmp}, os.Geteuid(), func(int) bool { return true }, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestSweepSocketDirsSkipsDirsOfOtherUsers(t *testing.T) {
	parent := t.TempDir()
	now := time.Now()
	dir := mkOrphan(t, parent, "bfo-1111-abc", time.Minute, now)
	removed, err := sweepSocketDirs([]string{parent}, os.Geteuid()+1, func(int) bool { return false }, now)
	if err != nil || removed != 0 || !exists(dir) {
		t.Fatalf("removed %d, err %v, exists %v; another user's directory must stay", removed, err, exists(dir))
	}
}

// TestUnixSocketDirNamesItsServer: a live run's directory carries the pid of
// the process that made it and is registered, so the sweep can tell it from an
// orphan, and is deregistered once the run's directory is removed.
func TestUnixSocketDirNamesItsServer(t *testing.T) {
	t.Parallel()
	f := startUnixRun(t, nil)
	base := filepath.Base(f.dir)
	want := socketDirPrefix + strconv.Itoa(os.Getpid()) + "-"
	if len(base) <= len(want) || base[:len(want)] != want {
		t.Fatalf("socket directory %q does not start with %q", base, want)
	}
	if _, ok := liveSocketDirs.Load(f.dir); !ok {
		t.Fatalf("socket directory %q is not registered as live", f.dir)
	}
	f.run.Revoke()
	if _, ok := liveSocketDirs.Load(f.dir); ok {
		t.Fatal("a finished run's socket directory is still registered as live")
	}
}
