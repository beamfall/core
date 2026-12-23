package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/beamfall/core/internal/app"
	"github.com/beamfall/core/internal/restorestage"
	"github.com/beamfall/core/internal/store"
)

var errRecoveryRefused = errors.New("offline recovery refused; verify the stopped source, credentials, quarantined catalog and unused output path")

func recoverLibrary(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if out == nil {
		out = io.Discard
	}
	flags := commandFlagSet("beamfall recover-library", io.Discard)
	source := flags.String("data-dir", "", "stopped data directory")
	output := flags.String("output", "", "new private directory (result in data/)")
	id := flags.String("library-id", "", "one quarantined library; pipe administrator password then recovery key on two lines")
	if helpArg(args) {
		flags.SetOutput(out)
		flags.PrintDefaults()
		return nil
	}
	if help, err := parseCommandFlags(flags, args); help || err != nil {
		if err != nil {
			return errRecoveryRefused
		}
		return nil
	}
	if flags.NArg() != 0 || *source == "" || *output == "" || *id == "" {
		return errRecoveryRefused
	}
	// Never accept secrets in argv or echo them to an interactive terminal.
	if f, ok := in.(*os.File); ok {
		info, err := f.Stat()
		if err != nil || info.Mode()&os.ModeCharDevice != 0 {
			return errRecoveryRefused
		}
	}
	lines := bufio.NewScanner(in)
	if !lines.Scan() {
		return errRecoveryRefused
	}
	password := lines.Text()
	if password == "" || !lines.Scan() || lines.Text() == "" {
		return errRecoveryRefused
	}
	key := lines.Text()
	if lines.Scan() || lines.Err() != nil {
		return errRecoveryRefused
	}
	err := recoverOffline(ctx, *source, *output, store.LibraryID(*id), password, key)
	if err != nil {
		fmt.Fprintln(out, "recover-library: failed")
		if errors.Is(err, errOfflineServerRunning) {
			return errOfflineServerRunning
		}
		return errRecoveryRefused
	}
	fmt.Fprintln(out, "recover-library: verified copy published in data/; original retained")
	return nil
}

func recoverOffline(ctx context.Context, source, output string, id store.LibraryID, password, key string) error {
	// Cleaning link/../name first could silently select a different volume.
	for _, name := range []string{source, output} {
		for _, part := range strings.Split(filepath.ToSlash(name), "/") {
			if part == ".." {
				return errRecoveryRefused
			}
		}
	}
	source, err := filepath.Abs(source)
	if err != nil {
		return err
	}
	output, err = filepath.Abs(output)
	if err != nil {
		return err
	}
	for _, p := range []string{source, filepath.Dir(output)} {
		resolved, e := filepath.EvalSymlinks(p)
		if e != nil || resolved != p {
			return errRecoveryRefused
		}
	}
	rel, err := filepath.Rel(source, output)
	if err != nil || filepath.IsLocal(rel) {
		return errRecoveryRefused
	}
	root, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer root.Close()
	if info, e := root.Lstat(serverLockName); e == nil && !info.Mode().IsRegular() || e != nil && !errors.Is(e, fs.ErrNotExist) {
		return errRecoveryRefused
	}
	if info, e := root.Lstat("db"); e != nil || !info.IsDir() {
		return errRecoveryRefused
	}
	if info, e := root.Lstat(filepath.Join("db", "catalog.db")); e != nil || !info.Mode().IsRegular() {
		return errRecoveryRefused
	}
	release, err := lockRecoverySource(root, source)
	if err != nil {
		return err
	}
	defer release()
	// Reject aliases on case-insensitive filesystems as well.
	srcInfo, err := os.Stat(source)
	if err != nil {
		return err
	}
	pinned, e := root.Stat(".")
	if e != nil || !os.SameFile(pinned, srcInfo) {
		return errRecoveryRefused
	}
	// Startup would apply a copied Console restore over the repaired catalog.
	// Refuse incomplete staging too, while holding the offline source lock.
	if _, e := root.Lstat(restorestage.DirName); !errors.Is(e, fs.ErrNotExist) {
		return errRecoveryRefused
	}
	if err = store.CheckLibraryRecoverySource(source); err != nil {
		return err
	}
	for p := filepath.Dir(output); ; p = filepath.Dir(p) {
		info, e := os.Stat(p)
		if e != nil || os.SameFile(srcInfo, info) {
			return errRecoveryRefused
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	if err = os.Mkdir(output, 0700); err != nil {
		return err
	}
	stage := filepath.Join(output, ".incomplete")
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stage)
			_ = os.Remove(output)
		}
	}()
	if err = os.Mkdir(stage, 0700); err != nil {
		return err
	}
	// Authenticate and repair the staged databases before copying large objects.
	if err = copyRecoverySource(ctx, root, stage, true); err != nil {
		return err
	}
	if err = app.RecoverOfflineLibrary(ctx, stage, id, password, key); err != nil {
		return err
	}
	if err = copyRecoverySource(ctx, root, stage, false); err != nil {
		return err
	}
	if err = store.SyncLibraryRecovery(stage); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	target := filepath.Join(output, "data")
	if err = os.Rename(stage, target); err != nil {
		return err
	}
	published = true
	return errors.Join(syncRestoreDataDirParent(target), syncRestoreDataDirParent(output))
}

// A restored copy may lack server.lock. Never unlink a pre-existing lock:
// another server may already have it open. For a new lock, remove our name
// while still holding the lock, after the last source read. Other openers
// recheck the locked inode before using it (lockDataDir).
func lockRecoverySource(root *os.Root, source string) (func(), error) {
	if err := refuseInterruptedRestore(source); err != nil {
		return nil, err
	}
	f, err := root.OpenFile(serverLockName, os.O_RDWR, 0)
	created := errors.Is(err, fs.ErrNotExist)
	if created && runtime.GOOS != "windows" {
		// Windows cannot unlink an open server lock safely.
		f, err = root.OpenFile(serverLockName, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	}
	if err != nil {
		return nil, err
	}
	if err := lockFileExclusive(f); err != nil {
		_ = f.Close()
		if errors.Is(err, errServerLockHeld) {
			return nil, errOfflineServerRunning
		}
		return nil, err
	}
	held, err := f.Stat()
	release := func() {
		if created && held != nil {
			if current, e := root.Lstat(serverLockName); e == nil && os.SameFile(held, current) {
				_ = root.Remove(serverLockName)
			}
		}
		_ = unlockFile(f)
		_ = f.Close()
	}
	if err != nil || !held.Mode().IsRegular() || refuseInterruptedRestore(source) != nil ||
		!lockStillAt(f, filepath.Join(source, serverLockName)) {
		release()
		return nil, errRecoveryRefused
	}
	return release, nil
}

func copyRecoverySource(ctx context.Context, source *os.Root, stage string, metadata bool) error {
	dest, err := os.OpenRoot(stage)
	if err != nil {
		return err
	}
	defer dest.Close()
	copyBuffer := make([]byte, 32*1024)
	return fs.WalkDir(source.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if path == "." || path == serverLockName {
			return nil
		}
		top, _, _ := strings.Cut(path, "/")
		if (top == "db" || top == "secrets" || top == ".pre-migration") != metadata {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return dest.MkdirAll(path, 0700)
		}
		if !d.Type().IsRegular() {
			return errRecoveryRefused
		}
		info, e := d.Info()
		if e != nil || !info.Mode().IsRegular() || (top == "secrets" && info.Mode().Perm()&0077 != 0) {
			return errRecoveryRefused
		}
		from, err := source.Open(path)
		if err != nil {
			return err
		}
		defer from.Close()
		mode := fs.FileMode(0600)
		// Installed workers are reused by digest. Retain the installer's
		// private executable mode only on owner-executable worker objects.
		if strings.HasPrefix(path, "integration-workers/sha256/") && info.Mode().Perm()&0100 != 0 {
			mode = 0500
		}
		to, err := dest.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			return err
		}
		n, err := io.CopyBuffer(to, recoveryContextReader{ctx: ctx, source: from}, copyBuffer)
		if n != info.Size() {
			err = errors.Join(err, io.ErrUnexpectedEOF)
		}
		return errors.Join(err, to.Close())
	})
}

type recoveryContextReader struct {
	ctx    context.Context
	source io.Reader
}

func (r recoveryContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.source.Read(p)
}
