// Package testbinary builds a Go fixture lazily for one test process.
package testbinary

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

// Binary owns an immutable build output until TestMain closes it.
type Binary struct {
	once  sync.Once
	build func(context.Context) (string, error)
	path  string
	err   error
}

// New snapshots the toolchain, environment and working directory before tests
// can change them. A test that never requests the executable pays no build cost.
func New(dir, target, name string, env ...string) *Binary {
	cwd, dirErr := filepath.Abs(dir)
	tool, toolErr := exec.LookPath("go")
	environment := append(os.Environ(), env...)
	tmp := os.TempDir()
	return &Binary{build: func(ctx context.Context) (string, error) {
		if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
			return "", fmt.Errorf("invalid fixture filename %q", name)
		}
		if dirErr != nil {
			return "", dirErr
		}
		if toolErr != nil {
			return "", toolErr
		}
		out, err := os.MkdirTemp(tmp, "beamfall-fixture-")
		if err != nil {
			return "", err
		}
		path := filepath.Join(out, name)
		// #nosec G204 -- go and the fixture target are fixed at test startup.
		cmd := exec.CommandContext(ctx, tool, "build", "-o", path, target)
		cmd.Dir = cwd
		cmd.Env = environment
		if data, err := cmd.CombinedOutput(); err != nil {
			_ = os.RemoveAll(out)
			return "", fmt.Errorf("build %s: %w\n%s", target, err, data)
		}
		return path, nil
	}}
}

// Path returns the shared executable for read-only launches.
func (b *Binary) Path(t testing.TB) string {
	t.Helper()
	b.once.Do(func() { b.path, b.err = b.build(t.Context()) })
	if b.err != nil {
		t.Fatal(b.err)
	}
	return b.path
}

// Copy gives a test its own executable inode, for pinning or sandboxing.
func (b *Binary) Copy(t testing.TB, dest string) {
	t.Helper()
	src, err := os.Open(b.Path(t)) // #nosec G304 -- private build output.
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700) // #nosec G304 G302 -- executable in a test-owned temp directory.
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(dst, src)
	closeErr := dst.Close()
	if copyErr != nil {
		t.Fatal(copyErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
}

// Close removes the temporary build after all tests and child processes finish.
func (b *Binary) Close() {
	if b.path != "" {
		if err := os.RemoveAll(filepath.Dir(b.path)); err != nil {
			panic(err)
		}
	}
}
