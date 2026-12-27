//go:build unix

package testbinary

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// A stand-in records invocations and leaves partial output on failure without
// invoking a real compiler or accessing the module cache.
func TestBuildOncePrivateCopiesAndCleanup(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("PATH", dir)
	script := `#!/bin/sh
echo call >> calls
echo built > "$3"
if [ "$4" = fail ]; then exit 1; fi
`
	if err := os.WriteFile(filepath.Join(dir, "go"), []byte(script), 0o700); err != nil { // #nosec G306 -- test-owned executable
		t.Fatal(err)
	}
	b := New(dir, "fixture", "worker")
	bad := New(dir, "fail", "worker")
	t.Setenv("PATH", "")
	calls := filepath.Join(dir, "calls")
	if _, err := os.Stat(calls); !os.IsNotExist(err) {
		t.Fatal("built eagerly")
	}
	for range 2 {
		copyDir := t.TempDir()
		path := filepath.Join(copyDir, "worker")
		b.Copy(t, path)
		if data, err := fs.ReadFile(os.DirFS(copyDir), "worker"); err != nil || string(data) != "built\n" {
			t.Fatalf("private copy: %q, %v", data, err)
		}
		if err := os.Truncate(path, 0); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := fs.ReadFile(os.DirFS(dir), "calls"); err != nil || string(data) != "call\n" {
		t.Fatalf("calls: %q, %v", data, err)
	}
	b.Close()
	if _, err := bad.build(t.Context()); err == nil {
		t.Fatal("accepted failed build")
	}
	if dirs, err := filepath.Glob(filepath.Join(dir, "beamfall-fixture-*")); err != nil || len(dirs) != 0 {
		t.Fatalf("leaked builds: %v, %v", dirs, err)
	}
}
