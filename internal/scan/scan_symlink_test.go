package scan

import (
	"errors"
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

	// Swapped directory (infoA vs dirB) is rejected and reports errScanDirChanged
	// so walk callbacks keep previously cataloged files present.
	f, _, ok, err = openVerifiedDir(dirA, dirB, infoA)
	if !errors.Is(err, errScanDirChanged) || ok || f != nil {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("openVerifiedDir swapped dir = (%v, %v, %v), want rejected (nil, false, %v)", f, ok, err, errScanDirChanged)
	}

	// Symlink at real is rejected even when pointing to the same inode.
	link := filepath.Join(base, "link-to-a")
	if err := os.Symlink(dirA, link); err != nil {
		t.Fatal(err)
	}
	f, _, ok, err = openVerifiedDir(link, link, infoA)
	if !errors.Is(err, errScanDirChanged) || ok || f != nil {
		if f != nil {
			_ = f.Close()
		}
		t.Fatalf("openVerifiedDir symlink real = (%v, %v, %v), want rejected (nil, false, %v)", f, ok, err, errScanDirChanged)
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

func TestWalkScanTreeDescendDirRejectsSymlinkSwap(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.mp4"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	swapped := filepath.Join(root, "shows")
	if err := os.Mkdir(swapped, 0o700); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(swapped)
	if err != nil {
		t.Fatal(err)
	}
	// Replace the directory with a symlink to outside AFTER Lstat returned a dir.
	if err := os.Remove(swapped); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, swapped); err != nil {
		t.Fatal(err)
	}

	dirRoot, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dirRoot.Close() }()
	rootInfo, err := dirRoot.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	held := &heldRoot{Root: dirRoot, path: root, real: root, info: rootInfo}

	var visited []string
	w := &symlinkWalk{
		fn: func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			visited = append(visited, rel)
			return nil
		},
		rootReal:       root,
		followExternal: false,
		seen:           map[dirIdentity]bool{},
	}
	if err := w.descendDir(held, swapped, "shows", fs.FileInfoToDirEntry(info)); err != nil {
		t.Fatalf("descendDir returned error: %v", err)
	}
	for _, p := range visited {
		if p != "shows" {
			t.Fatalf("descendDir followed swapped external symlink, visited = %v", visited)
		}
	}
}

func TestWalkScanTreeWithIgnoresReadsApprovedExternalIgnoreRules(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, ".beamfallignore"), []byte("ignored.mp4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "ignored.mp4"), []byte("skip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "kept.mp4"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(outside, "nested")
	if err := os.Mkdir(nested, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(t.TempDir(), "rules")
	if err := os.WriteFile(secret, []byte("nested-kept.mp4\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlinked .beamfallignore must still be rejected.
	if err := os.Symlink(secret, filepath.Join(nested, ".beamfallignore")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "nested-kept.mp4"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "ext")); err != nil {
		t.Fatal(err)
	}

	ignores := newScanIgnores(root)
	var visited []string
	err := walkScanTreeWithIgnores(root, true, &ignores, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if skip, skipErr := ignores.skip(path, entry); skip {
			return skipErr
		}
		if entry.Type().IsRegular() && filepath.Ext(path) == ".mp4" {
			rel, _ := filepath.Rel(root, path)
			visited = append(visited, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"ext/kept.mp4", "ext/nested/nested-kept.mp4"}
	if !slices.Equal(visited, want) {
		t.Fatalf("visited = %v, want %v", visited, want)
	}
}

func TestOpenRegularScanFileInRootRejectsEscapedParentSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.mp4"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "ok"), 0o700); err != nil {
		t.Fatal(err)
	}
	okFile := filepath.Join(root, "ok", "inside.mp4")
	if err := os.WriteFile(okFile, []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	approved := newApprovedScanDirs()
	f, err := openRegularScanFileInRoot(root, approved, okFile)
	if err != nil {
		t.Fatalf("expected in-root file to open: %v", err)
	}
	_ = f.Close()

	escapedFile := filepath.Join(root, "escape", "secret.mp4")
	if f, err := openRegularScanFileInRoot(root, approved, escapedFile); err == nil {
		_ = f.Close()
		t.Fatal("openRegularScanFileInRoot followed unapproved external parent symlink")
	}

	// Once approved by the walk, reading through the verified target succeeds.
	approved.allow(filepath.Join(root, "escape"), outside)
	f, err = openRegularScanFileInRoot(root, approved, escapedFile)
	if err != nil {
		t.Fatalf("expected approved external file to open: %v", err)
	}
	_ = f.Close()
}

// A walk goes on in the folder that another drive puts at its root meanwhile,
// and not in one that a link put there leads to.
func TestWalkScanTreeReopensItsRootOnlyInPlace(t *testing.T) {
	write := func(name string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		link bool
		want []string
	}{
		"another folder": {want: []string{"1.mp4", "sub/new.mp4"}},
		"a link":         {link: true, want: []string{"1.mp4"}},
	} {
		t.Run(name, func(t *testing.T) {
			base, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			root, other := filepath.Join(base, "parent", "root"), filepath.Join(base, "other")
			write(filepath.Join(root, "1.mp4"))
			write(filepath.Join(root, "sub", "old.mp4"))
			write(filepath.Join(other, "root", "sub", "new.mp4"))
			var files []string
			refused := false
			err = walkScanTree(root, func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					refused = true
					return nil
				}
				if entry.IsDir() {
					return nil
				}
				if _, err := entry.Info(); err != nil {
					return err
				}
				rel, _ := filepath.Rel(root, path)
				files = append(files, filepath.ToSlash(rel))
				if rel != "1.mp4" {
					return nil
				}
				if err := os.Rename(filepath.Dir(root), filepath.Join(base, "away")); err != nil {
					return err
				}
				if tc.link {
					return os.Symlink(other, filepath.Dir(root))
				}
				return os.Rename(other, filepath.Dir(root))
			})
			if err != nil || !slices.Equal(files, tc.want) || refused != tc.link {
				t.Fatalf("files = %v, refused %v, err %v; want %v, refused %v", files, refused, err, tc.want, tc.link)
			}
		})
	}
}
