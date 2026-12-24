package scan

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOpenVerifiedDirRejectsSwappedIdentity(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "a")
	dirB := filepath.Join(base, "b")
	if err := os.Mkdir(dirA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dirB, 0o700); err != nil {
		t.Fatal(err)
	}
	infoA, err := os.Stat(dirA)
	if err != nil {
		t.Fatal(err)
	}

	// Matching identity succeeds.
	f, opened, ok, err := openVerifiedDir(dirA, dirA, infoA)
	if err != nil || !ok || f == nil {
		t.Fatalf("openVerifiedDir matching dir = (%v, %v, %v, %v), want open ok", f, opened, ok, err)
	}
	if !os.SameFile(infoA, opened) {
		t.Fatal("opened fd identity does not match dirA")
	}
	_ = f.Close()

	// Swapped directory (infoA vs dirB) is rejected.
	f, _, ok, err = openVerifiedDir(dirA, dirB, infoA)
	if err != nil || ok || f != nil {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("openVerifiedDir swapped dir = (%v, %v, %v), want rejected (nil, false, nil)", f, ok, err)
	}

	// Symlink at real is rejected even when pointing to the same inode.
	link := filepath.Join(base, "link-to-a")
	if err := os.Symlink(dirA, link); err != nil {
		t.Fatal(err)
	}
	f, _, ok, err = openVerifiedDir(link, link, infoA)
	if err != nil || ok || f != nil {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("openVerifiedDir symlink real = (%v, %v, %v), want rejected (nil, false, nil)", f, ok, err)
	}
}

func TestWalkScanTreeFollowsVerifiedSymlinkAndSkipsExternal(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	for _, name := range []string{"b.txt", "a.txt"} {
		if err := os.WriteFile(filepath.Join(outside, name), []byte("s"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "out-link")); err != nil {
		t.Fatal(err)
	}

	collect := func(followExternal bool) []string {
		t.Helper()
		var visited []string
		err := walkScanTreeWithOptions(root, followExternal, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			visited = append(visited, rel)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return visited
	}

	if got, want := collect(false), []string{"."}; !slices.Equal(got, want) {
		t.Fatalf("followExternal=false visited = %v, want %v", got, want)
	}
	if got, want := collect(true), []string{".", "out-link", "out-link/a.txt", "out-link/b.txt"}; !slices.Equal(got, want) {
		t.Fatalf("followExternal=true visited = %v, want %v", got, want)
	}
}
