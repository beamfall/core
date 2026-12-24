//go:build linux || darwin

package tagwrite

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

type otherGroupInfo struct{ fs.FileInfo }

func (i otherGroupInfo) Sys() any {
	st := *i.FileInfo.Sys().(*syscall.Stat_t)
	st.Uid, st.Gid = 54321, 54321
	return &st
}

// TestAnotherGroupGetsNoMoreRights: neither the server's group nor the old one,
// which is then among the others, may read what it could not.
func TestAnotherGroupGetsNoMoreRights(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can set any group")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "a")
	for mode, want := range map[fs.FileMode]fs.FileMode{0o640: 0o600, 0o664: 0o644, 0o604: 0o600, 0o444: 0o444, 0o666: 0o666} {
		for _, readable := range []bool{true, false} {
			_ = os.Remove(path)
			if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			from, err := os.Open(path) // #nosec G304 -- test fixture
			if err != nil {
				t.Fatal(err)
			}
			info, err := from.Stat()
			if err != nil {
				t.Fatal(err)
			}
			to, err := os.CreateTemp(dir, "")
			if err != nil {
				t.Fatal(err)
			}
			called, wanted := false, want
			original := from
			if !readable { // The original could have rules that nobody sees.
				original, wanted = nil, want&0o700
			}
			keepFileMeta(original, otherGroupInfo{info}, to, func() { called = true })
			if is, err := to.Stat(); err != nil || is.Mode() != wanted || !called {
				t.Errorf("%o became %v, want %o, %v", mode, is.Mode(), wanted, err)
			}
			_, _ = from.Close(), to.Close()
		}
	}
}
