//go:build linux || darwin

package tagwrite

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// fileAttrs describes the owner, the group, the mode, the attributes and the
// access rules of a file.
func fileAttrs(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%v %d:%d %s", info.Mode(), st.Uid, st.Gid, testAttributes(t, path))
}

func openTestRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}

// TestReplacementKeepsAttributes: other programs may need the group or the access
// rules of a separate file, and a move must not fail over a hard link.
func TestReplacementKeepsAttributes(t *testing.T) {
	dir := t.TempDir()
	root, path := openTestRoot(t, dir), filepath.Join(dir, "a.nfo")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o664); err != nil { //nolint:gosec // G302: the test is about such modes.
		t.Fatal(err)
	}
	setTestAttributes(t, dir, path)
	if err := os.Link(path, filepath.Join(dir, "other name")); err != nil {
		t.Fatal(err)
	}
	uid, gids := -1, []int{5678}
	if os.Getuid() == 0 {
		uid = 1234
	} else {
		gids, _ = os.Getgroups()
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, gid := range gids {
		if gid != int(info.Sys().(*syscall.Stat_t).Gid) && os.Chown(path, uid, gid) == nil {
			break
		}
	}
	want := fileAttrs(t, path)
	t.Log(want)
	// The second write is an undo.
	for _, text := range []string{"new", "old"} {
		id, err := StatIdentity(root, "a.nfo")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := AtomicWriteFile(root, "a.nfo", []byte(text), &id, WriteOptions{PreserveTimestamps: true}); err != nil {
			t.Fatal(err)
		}
		if got := fileAttrs(t, path); got != want {
			t.Errorf("%s: %s", text, got)
		}
		if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(id.ModTime) {
			t.Errorf("%s: the time changed, %v", text, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != text { // #nosec G304 -- test fixture
			t.Errorf("content = %q, %v", got, err)
		}
	}
}

// TestNewFileIsLikeAnyOther: other programs can read a new file when they can read
// other new files in the folder.
func TestNewFileIsLikeAnyOther(t *testing.T) {
	for _, umask := range []int{0o022, 0o002, 0o077} {
		for _, rules := range []bool{false, true} {
			dir := t.TempDir()
			root := openTestRoot(t, dir)
			if rules {
				setTestAttributes(t, dir, dir)
			}
			old := syscall.Umask(umask)
			made, err := os.Create(filepath.Join(dir, "made")) // #nosec G304 -- test fixture
			_, writeErr := AtomicWriteFile(root, "a.nfo", []byte("new"), nil, WriteOptions{})
			syscall.Umask(old)
			if err != nil || writeErr != nil {
				t.Fatal(err, writeErr)
			}
			_ = made.Close()
			if got, want := fileAttrs(t, filepath.Join(dir, "a.nfo")), fileAttrs(t, made.Name()); got != want {
				t.Errorf("umask %o: %s, want %s", umask, got, want)
			}
		}
	}
}

// TestReplacementOfAForeignFile: a server that is not root can replace a file of
// somebody else in a folder that it may write to, but not give it back.
func TestReplacementOfAForeignFile(t *testing.T) {
	const name = "a.nfo"
	if dir := os.Getenv("BEAMFALL_TEST_FOREIGN_DIR"); dir != "" {
		root := openTestRoot(t, dir)
		id, err := StatIdentity(root, name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := AtomicWriteFile(root, name, []byte("new"), &id, WriteOptions{PreserveTimestamps: true}); err != nil {
			t.Fatal(err)
		}
		return
	}
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	for mode, want := range map[os.FileMode]os.FileMode{0o664: 0o644, 0o644: 0o644, 0o604: 0o600, 0o666: 0o666} {
		dir := t.TempDir()
		for path := dir; path != os.TempDir() && path != "/"; path = filepath.Dir(path) {
			if err := os.Chmod(path, 0o777); err != nil { //nolint:gosec // G302: another user writes there.
				t.Fatal(err)
			}
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(path, 1234, 5678); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/proc/self/exe", "-test.run=^TestReplacementOfAForeignFile$")
		cmd.Env = append(os.Environ(), "BEAMFALL_TEST_FOREIGN_DIR="+dir)
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: 4321, Gid: 4321}}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if got, wantAttrs := fileAttrs(t, path), fmt.Sprintf("%v 4321:4321 ", want); !strings.HasPrefix(got, wantAttrs) {
			t.Errorf("%o: %s, want %s", mode, got, wantAttrs)
		}
		if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, []byte("new")) { // #nosec G304 -- test fixture
			t.Errorf("content = %q, %v", data, err)
		}
	}
}
